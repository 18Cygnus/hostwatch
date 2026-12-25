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

test('FR_SETUP_03 X5 a browser that refuses the session cookie ends on Sign in with the account ready', async (t) => {
  const { app, hub } = await open(t, {}, {
    prepare: (made) => {
      made.signedIn = false;
      made.fresh = true;
      made.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: made.fresh, version: '1.0.0', suggested_public_url: 'http://hub.test' });
      made.routes['POST /api/v1/setup/recovery-key'] = () => json({ delivery: 'shown', recovery_key: 'AAAA', key_id: 'f' });
      made.routes['POST /api/v1/setup/bootstrap'] = () => {
        made.fresh = false;
        return json({ csrf_token: 'csrf-TEST' }, 201);
      };
    },
  });
  const gate = app.$('#gate');
  const step = () => gate.querySelector('[data-step]:not([hidden])');
  const type = (name, value) => {
    const input = step().querySelector(`[name=${name}]`);
    input.value = value;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
  };
  const next = () => step().querySelector('[type=submit]').click();
  await until(() => step()?.dataset.step === '1', 'step 1');
  type('setup_code', 'abcd efgh jkmn');
  next();
  await until(() => step().dataset.step === '2', 'step 2');
  step().querySelector('[type=checkbox]').click();
  next();
  await until(() => step().dataset.step === '3', 'step 3');
  type('email', 'ada@example.com');
  type('display_name', 'Ada');
  type('password', 'correct horse battery');
  next();
  await until(() => gate.querySelector('h1')?.textContent === 'Sign in' || app.run('STORE.state.phase') === 'failed', 'the answer');
  assert.equal(gate.querySelector('h1')?.textContent, 'Sign in');
  assert.equal(gate.querySelector('[role=status]')?.textContent, 'Your account is ready. Sign in.');
  assert.equal(hub.signedIn, false);
});

const fleet = (n) => Array.from({ length: n }, (_, i) => host(`gke-prod-cluster-pool-${String(i + 1).padStart(4, '0')}`));
const visible = (cell) => [...cell.childNodes].filter((node) => !node.classList?.contains('sr')).map((node) => node.textContent).join('');

test('FR_UI_08 X7 on a phone 200 hosts with one prefix read as 200 different names, and a screen reader hears them whole', async (t) => {
  const short = ['web-1', 'db-primary', 'edge-sg-0001'];
  const { app } = await open(t, { hosts: [...fleet(200), ...short.map((name) => host(name))] }, { globals: phone });
  await until(() => app.document.querySelectorAll('tr.row').length === 203, 'the rows');
  const cells = [...app.document.querySelectorAll('tr.row .hn-t')];
  assert.equal(new Set(cells.map(visible)).size, 203);
  assert.ok(cells.every((cell) => visible(cell).length <= 13));
  for (const cell of cells) {
    const name = cell.title;
    const read = [...cell.childNodes].filter((node) => node.getAttribute?.('aria-hidden') !== 'true').map((node) => node.textContent).join('');
    assert.equal(read, name);
    if (short.includes(name)) assert.equal(cell.textContent, name);
  }
});

test('FR_UI_08 X7 a wide screen shows the whole first label', async (t) => {
  const { app } = await open(t, { hosts: fleet(2) });
  assert.equal(app.$('tr.row .hn-t').textContent, 'gke-prod-cluster-pool-0001');
});

test('FR_UI_01 X10 a host silent for a day or more says which day it stopped', () => {
  const row = api()('hostRow');
  const now = Date.parse('2026-12-23T09:00:00Z');
  const said = (lastSeen, zone = 'Asia/Jakarta') => row(host('db', { presence: { state: 'offline', last_seen_at: lastSeen }, latest: null }), { now: () => now, zone }).lastReport;
  assert.equal(said('2026-12-22T09:00:01Z'), '16:00:01');
  assert.equal(said('2026-12-22T09:00:00Z'), '22 Dec 16:00:00');
  assert.equal(said('2026-12-20T20:10:00Z'), '21 Dec 03:10:00');
  assert.equal(said('2026-12-20T20:10:00Z', 'UTC'), '20 Dec 20:10:00');
});

test('FR_UI_01 X11 rates from 1000 Mb/s are said in Gb/s, one decimal under 10', () => {
  const rate = api()('rate');
  assert.deepEqual(plain([0.5, 0, 999, 999.4, 999.5, 1000, 1240, 9940, 9949.9, 9950, 12400, 99000].map((mbps) => rate(mbps).join(' '))), [
    '500 kb/s', '0 Mb/s', '999 Mb/s', '999 Mb/s', '1 Gb/s', '1 Gb/s', '1.2 Gb/s', '9.9 Gb/s', '9.9 Gb/s', '10 Gb/s', '12 Gb/s', '99 Gb/s',
  ]);
});

const attributes = (input, names) => Object.fromEntries(names.map((name) => [name, input.getAttribute(name)]));
const RAW = { autocapitalize: 'none', autocorrect: 'off', spellcheck: 'false' };
const assertRaw = (app, ...ids) => {
  for (const id of ids) {
    const input = app.$(id);
    assert.ok(input, id);
    assert.deepEqual(attributes(input, Object.keys(RAW)), RAW, id);
  }
};

test('FR_UI_08 X13 fields that hold machine values are left as typed by a phone keyboard', async (t) => {
  const { app } = await open(t, {}, { prepare: (hub) => { hub.channels = [channel('phone')]; } });
  app.run("openHostEdit('hst_web-1')");
  await until(() => app.$('#he-name'), 'the host form');
  assertRaw(app, '#he-name', '#he-address');
  app.run('closeModal({instant: true})');
  app.run('openHubCheck()');
  await until(() => app.$('#nc-target'), 'the check form');
  assertRaw(app, '#nc-target');
  assert.equal(app.$('#nc-target').getAttribute('inputmode'), 'url');
  for (const id of ['#nc-timeout', '#nc-retries', '#nc-slow', '#nc-redirects']) assert.equal(app.$(id).getAttribute('inputmode'), 'numeric', id);
  assert.equal(app.$('#nc-status').getAttribute('inputmode'), null);
  app.run('closeModal({instant: true})');
  for (const kind of ['ntfy', 'telegram', 'json', 'discord', 'slack']) {
    app.run(`openHubChannel(null, {kind: '${kind}'})`);
    await until(() => app.$('[id^=ch-][type=text].mono, [id^=ch-][type=password].mono'), `the ${kind} form`);
    assertRaw(app, ...[...app.document.querySelectorAll('.m-body input.mono')].map((input) => `#${input.id}`));
    app.run('closeModal({instant: true})');
  }
});

test('FR_SETUP_03 X13 the setup code is not corrected and Enter says Go', async (t) => {
  const { app } = await open(t, {}, {
    prepare: (hub) => {
      hub.signedIn = false;
      hub.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: true, version: '1.0.0' });
    },
  });
  await until(() => app.$('#g-setup_code'), 'step 1');
  assert.deepEqual(attributes(app.$('#g-setup_code'), ['autocorrect', 'enterkeyhint']), { autocorrect: 'off', enterkeyhint: 'go' });
});
