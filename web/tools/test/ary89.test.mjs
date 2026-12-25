import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { boot, release, until } from './harness.mjs';
import { at, channel, fakeHub, host, problem } from './fakehub.mjs';

const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const plain = (value) => JSON.parse(JSON.stringify(value));

function api() {
  const context = vm.createContext({ Date, Response, TextDecoder, AbortController, Intl, setTimeout, clearTimeout, queueMicrotask });
  const dir = path.join(import.meta.dirname, '../../static/js/api');
  for (const file of ['adapters', 'client', 'html', 'store', 'stream']) vm.runInContext(readFileSync(path.join(dir, `${file}.js`), 'utf8'), context);
  return (code) => vm.runInContext(code, context);
}

const phone = { matchMedia: (query) => ({ matches: query.includes('max-width: 640px'), media: query, addEventListener() {}, removeEventListener() {} }) };

async function open(t, more = {}, { globals = {}, prepare } = {}) {
  const hub = fakeHub(more);
  prepare?.(hub);
  const app = await boot(t, { build: 'release', url: 'http://hub.test/', globals: { fetch: hub.fetch, TextDecoder, Response, ...globals } });
  t.after(() => {
    app.run('STORE.stream.stop()');
    hub.cut();
  });
  app.$ = (selector) => app.document.querySelector(selector);
  app.window.Date = Date;
  await until(() => app.$('tr.row, .empty-page, #gate:not([hidden]) h1, #dstate:not([hidden])'), 'the first screen');
  return { hub, app };
}

test('FR_UI_04 X3 a gateway answer with no body from the hub is a lost connection, the hub own 503 is not', async () => {
  const run = api();
  let answer;
  const client = run('createClient')({ fetch: async () => answer(), onUnauthenticated: () => {} });
  const got = {};
  for (const [name, make] of Object.entries({
    500: () => new Response('<html>', { status: 500 }),
    502: () => new Response('<html>502 Bad Gateway</html>', { status: 502 }),
    503: () => new Response('<html>503</html>', { status: 503 }),
    504: () => new Response('', { status: 504 }),
    busy: () => problem(503, 'unavailable'),
    upstream: () => problem(502, 'upstream'),
  })) {
    answer = make;
    const error = await client.get('/hosts').then(() => assert.fail(), (e) => e);
    got[name] = [error.unreachable, error.message];
  }
  assert.deepEqual(plain(got), {
    500: [false, 'The hub did not answer properly (HTTP 500).'],
    502: [true, 'The hub did not answer properly (HTTP 502).'],
    503: [true, 'The hub did not answer properly (HTTP 503).'],
    504: [true, 'The hub did not answer properly (HTTP 504).'],
    busy: [false, 'The hub is busy. Try again in a moment.'],
    upstream: [false, 'The hub could not complete that (request req_TEST).'],
  });
});

for (const status of [502, 503, 504]) {
  test(`FR_UI_04 X3 a proxy answering ${status} on the first load shows Reconnect and no green dot`, async (t) => {
    const gateway = () => new Response(`<html>${status}</html>`, { status });
    const { app } = await open(t, {}, { prepare: (hub) => { hub.routes['GET /api/v1/me'] = gateway; } });
    await until(() => app.$('#dstate:not([hidden]) [data-act=retryconn]'), 'the bar');
    assert.match(app.$('#dstate').textContent, /Connection lost.*Reconnect/s);
    assert.ok(app.$('#sb-live').classList.contains('offline'));
  });
}

test('FR_UI_04 X3 a proxy that starts answering 502 while the page runs ends in Reconnect, not in a green dot', async (t) => {
  const run = api();
  const clock = { at: 1_000_000 };
  run('Date').now = () => clock.at;
  let gateway = false, handlers;
  const client = run('createClient')({
    fetch: async (url) => {
      if (gateway) return new Response('<html>', { status: 502 });
      if (url.endsWith('/me')) return json({ csrf_token: 'x' });
      if (url.includes('/incidents/summary')) return json({ open: 0, ack: 0 });
      return json({ items: [], version: '1', now: new Date(clock.at).toISOString() });
    },
    onUnauthenticated: () => {},
  });
  const store = run('createStore')({ client, onChange: () => {}, reload: () => {}, connect: (h) => ((handlers = h), { open() {}, stop() {}, wake() {} }) });
  await store.load();
  handlers.onBeat();
  store.tick();
  assert.equal(store.state.connection, 'live');
  gateway = true;
  handlers.onDown();
  const states = [];
  for (let second = 0; second < 90; second += 1) {
    clock.at += 1000;
    store.tick();
    for (let i = 0; i < 20; i += 1) await new Promise(setImmediate);
    if (states.at(-1) !== store.state.connection) states.push(store.state.connection);
  }
  assert.equal(states.at(-1), 'offline', states.join(' '));
  assert.ok(!states.slice(1).includes('live'), states.join(' '));
});

test('FR_UI_08 X4 a waiting host says one word on a phone and the sentence elsewhere', async (t) => {
  const { app } = await open(t, { hosts: [host('p', { status: 'pending', presence: { state: 'never_seen' }, latest: null })] });
  assert.equal(app.$('.nohb').textContent, 'Waiting for first heartbeat');
  assert.equal(app.$('.nohb .sa-w')?.textContent, ' for first heartbeat');
});
