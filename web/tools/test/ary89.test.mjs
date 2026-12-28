import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { boot, release, until } from './harness.mjs';
import { at, channel, check, fakeHub, host, problem, result, rule } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const plain = (value) => JSON.parse(JSON.stringify(value));

function api(globals = {}) {
  const context = vm.createContext({ Date, Response, TextDecoder, AbortController, Intl, setTimeout, clearTimeout, queueMicrotask, ...globals });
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
  const clock = { at: 1_000_000 };
  const run = api({ Date: class extends Date { static now() { return clock.at; } } });
  let gateway = false, handlers;
  const client = run('createClient')({
    fetch: async (url) => {
      if (gateway) return new Response('<html>', { status: 502 });
      if (url.endsWith('/me')) return json({ csrf_token: 'x', user: {} });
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

test('FR_UI_08 X7 A3 a phone keeps the whole first label of every host, so names that differ anywhere stay different', async (t) => {
  const names = ['prod-eu-west-web-0001', 'prod-us-west-web-0001', 'prod-ap-south-web-0001', 'web-jakarta-production', 'web-bandung-production', `${'a'.repeat(30)}-${'b'.repeat(32)}`, 'db'];
  const { app } = await open(t, { hosts: names.map((name) => host(name)) }, { globals: phone });
  await until(() => app.document.querySelectorAll('tr.row').length === names.length, 'the rows');
  assert.deepEqual([...app.document.querySelectorAll('tr.row .hn-t')].map((cell) => cell.textContent).sort(), [...names].sort());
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
  assert.equal(app.$('#nc-name').getAttribute('spellcheck'), 'false');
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

const ada = { id: 'usr_1', display_name: 'Ada' };
const grace = { id: 'usr_2', display_name: 'Grace' };
let events = 0;
const event = (type, text, actor = ada) => ({ id: `iev_${(events += 1)}`, ts: at(events * 1000), type, text, actor, actor_label: actor?.display_name ?? null, hot: false });
const tick = (step, on = true, actor = ada) => event(on ? 'runbook_checked' : 'runbook_unchecked', `Step ${step} ${on ? 'checked' : 'unchecked'} by ${actor.display_name}`, actor);
const newestFirst = (...oldestFirst) => oldestFirst.reverse();
const said = (rows) => plain(rows.map((row) => row.text));

test('FR_INC_06 Z1 one person ticking runbook steps in a row is one line with where it ended', () => {
  const rows = api()('timelineRows');
  const flapping = (times) => newestFirst(...Array.from({ length: times }, (_, i) => tick(1, i % 2 === 0)));
  assert.deepEqual(said(rows(flapping(45))), ['Step 1 checked by Ada']);
  assert.deepEqual(said(rows(flapping(44))), []);
  const one = newestFirst(tick(2));
  assert.equal(rows(one)[0], one[0]);
  assert.deepEqual(said(rows(newestFirst(tick(1), tick(3), tick(2), tick(1, false)))), ['Steps 2, 3 checked by Ada']);
  assert.deepEqual(said(rows(newestFirst(tick(1, false), tick(2), tick(3)))), ['Steps 2, 3 checked, step 1 unchecked by Ada']);
  const last = newestFirst(tick(1), tick(2));
  assert.equal(rows(last)[0].ts, last[0].ts);
});

test('FR_INC_06 Z1 another person or another event ends the run', () => {
  const rows = api()('timelineRows');
  assert.deepEqual(said(rows(newestFirst(tick(1), tick(2), tick(3, true, grace), tick(4, true, grace), tick(5)))),
    ['Step 5 checked by Ada', 'Steps 3, 4 checked by Grace', 'Steps 1, 2 checked by Ada']);
  const mixed = newestFirst(event('opened', 'Disk is full', null), event('notified', 'Alert sent to Phone', null), tick(1), event('acknowledged', 'Acknowledged by Ada'), tick(2), tick(2, false));
  assert.deepEqual(said(rows(mixed)), ['Acknowledged by Ada', 'Step 1 checked by Ada', 'Alert sent to Phone', 'Disk is full']);
  const tokens = newestFirst(...[1, 2].map((step) => ({ ...tick(step), actor: null, actor_label: 'token ci' })), { ...tick(3), actor: null, actor_label: 'token backup' });
  assert.deepEqual(said(rows(tokens)), ['Step 3 checked by Ada', 'Steps 1, 2 checked by token ci']);
});

async function story(t, more, detail = {}) {
  const i = incident('x', more);
  const hub = withIncidents(fakeHub(), [i]);
  hub.details[i.id] = detail;
  const app = await release(t, hub);
  app.window.Date = Date;
  await until(() => app.document.querySelector('tr.row'), 'the overview');
  await app.go(`#/incidents/${i.id}`);
  await until(() => app.document.querySelector('.story h1'), 'the story');
  return app;
}

test('FR_INC_06 Z1 the story shows the merged line', async (t) => {
  const timeline = newestFirst(event('opened', 'Disk is full', null), ...Array.from({ length: 45 }, (_, n) => tick(1, n % 2 === 0)));
  const app = await story(t, {}, { timeline });
  assert.deepEqual([...app.document.querySelectorAll('.story .tli')].map((line) => line.lastChild.textContent), ['Step 1 checked by Ada', 'Disk is full']);
});

const closed = { status: 'resolved', resolve_reason: 'recovered', resolved_at: at() };
const long = `${'a'.repeat(30)}-${'b'.repeat(32)}`;
for (const [kind, more, text] of [
  ['host_offline', { host: { id: 'hst_web-1', name: 'tuf' } }, 'Recovered: tuf reported again.'],
  ['check_failing', { subject_type: 'check', host: null, check: { id: 'chk_1', name: long } }, `Recovered: ${long} passed again.`],
  ['metric_threshold', { metric_key: 'disk' }, 'Recovered: disk used came back within its limit.'],
  ['metric_threshold', { metric_key: 'mem_available' }, 'Recovered: available memory came back within its limit.'],
  ['metric_threshold', { metric_key: 'cpu' }, 'Recovered: CPU came back within its limit.'],
  ['metric_threshold', { metric_key: null }, 'Recovered: the alert condition no longer held.'],
  ['cert_expiry', { metric_key: null }, 'Recovered: the alert condition no longer held.'],
  ['disk_forecast', { metric_key: 'disk' }, 'Closed because the disk is no longer filling up.'],
  ['something_new', {}, 'Recovered: the alert condition no longer held.'],
]) {
  test(`FR_INC_02 Z2 A2 a recovered ${kind} incident says what shows it (${text.slice(0, 40)})`, async (t) => {
    const app = await story(t, { ...closed, rule: { id: 'rul_x', name: 'x', kind }, ...more });
    assert.equal(app.document.querySelector('.actbar .who').textContent, text);
  });
}

test('FR_INC_02 Z2 the other ways of closing keep their words', async (t) => {
  const manual = await story(t, { ...closed, resolve_reason: 'manual', resolved_by: ada });
  assert.equal(manual.document.querySelector('.actbar .who').textContent, 'Resolved by Ada.');
});

test('FR_UI_04 Y13 a failed TLS check keeps the words of its incident and says what to look at', async (t) => {
  const failed = result({ ok: false, error: 'tls', status_code: null, latency_ms: null });
  const hub = fakeHub();
  hub.checks = [check('shop', { status: 'crit', last_result: failed })];
  const app = await release(t, hub);
  app.window.Date = Date;
  await until(() => app.document.querySelector('tr.row'), 'the overview');
  await app.go('#/uptime/chk_shop');
  await until(() => app.document.querySelector('.udet td.crit-ink'), 'the result');
  assert.equal(app.document.querySelector('.udet td.crit-ink').textContent, 'the secure connection failed, check the certificate');
});

const flush = async () => { for (let i = 0; i < 20; i += 1) await new Promise(setImmediate); };

async function screens(t) {
  const run = api();
  const answers = new Map(), seen = { changes: 0, due: [] };
  const client = {
    me: async () => ({ user: { id: 'usr_1' } }),
    get: async (url) => (url.startsWith('/screen/') ? answers.get(url.slice(8)) : url.startsWith('/hub/status') ? { now: new Date().toISOString(), version: '1' } : url.startsWith('/hub/settings') ? {} : url.startsWith('/setup') ? { needs_setup: false } : { items: [] }),
    request: async () => ({}),
  };
  const store = run('createStore')({ client, reload: () => {}, onChange: () => { seen.changes += 1; }, connect: () => ({ open() {}, stop() {}, wake() {} }) });
  await store.load();
  const view = (key, more = {}) => ({ key, load: async (get, had, due) => { seen.due.push([...due]); return get(`/screen/${key}`); }, ...more });
  const show = async (key, more) => {
    store.show(view(key, more));
    await new Promise((resolve) => setTimeout(resolve, 250));
    await flush();
  };
  const data = () => plain(store.state.screen.data ?? null);
  return { store, answers, seen, view, show, data };
}

test('FR_UI_01 Z3 a view shown before has its last data at once and reads it again', async (t) => {
  const a = await screens(t);
  a.answers.set('a', 'a1').set('b', 'b1');
  await a.show('a');
  await a.show('b');
  let release;
  a.answers.set('a', new Promise((resolve) => { release = resolve; }));
  const painted = a.seen.changes;
  a.store.show(a.view('a'));
  assert.equal(a.data(), 'a1');
  await new Promise((resolve) => setTimeout(resolve, 250));
  assert.ok(a.seen.changes > painted, 'the page is told to draw it');
  release('a2');
  await flush();
  assert.equal(a.data(), 'a2');
  assert.deepEqual(a.seen.due.at(-1), ['all']);
});

test('FR_UI_01 Z3 a view keeps the current lists and brings back only what belongs to its subject', async (t) => {
  const a = await screens(t);
  const more = { keep: 'alerts', own: ['history'] };
  a.answers.set('a', { rules: 1, history: { id: 'A' } }).set('b', { rules: 2, history: { id: 'B' } });
  await a.show('a', more);
  await a.show('b', more);
  a.answers.set('a', new Promise(() => {}));
  a.store.show(a.view('a', more));
  assert.deepEqual(a.data(), { rules: 2, history: { id: 'A' } });
  await new Promise((resolve) => setTimeout(resolve, 250));
  assert.deepEqual(a.seen.due.at(-1), ['history']);
});

test('FR_UI_01 Z3 an answer for a view that was left is not kept, and a write or a sign-out forgets every view', async (t) => {
  const a = await screens(t);
  let release;
  a.answers.set('a', new Promise((resolve) => { release = resolve; })).set('b', 'b1');
  await a.show('a');
  await a.show('b');
  release('late');
  await flush();
  assert.equal(a.data(), 'b1');
  a.answers.set('a', new Promise(() => {}));
  a.store.show(a.view('a'));
  assert.equal(a.data(), null);
  a.answers.set('a', 'a1');
  await a.show('c');
  for (const forget of [() => a.store.request('POST', '/x'), async () => { await a.store.signedOut(); await a.store.load(); }]) {
    await a.show('a');
    await a.show('b');
    await forget();
    a.answers.set('a', new Promise(() => {}));
    a.store.show(a.view('a'));
    assert.equal(a.data(), null);
    a.answers.set('a', 'a1');
    await a.show('c');
  }
});

const BOARD = [
  incident('new', { title: 'open one' }),
  incident('mine', { title: 'acknowledged one', status: 'ack', acked_by: ada, acked_at: at() }),
  incident('old', { title: 'resolved one', status: 'resolved', resolve_reason: 'manual', resolved_by: ada, resolved_at: at() }),
];

async function inbox(t, list = BOARD) {
  const hub = withIncidents(fakeHub(), list.map((i) => ({ ...i })));
  const app = await release(t, hub);
  app.window.Date = Date;
  await until(() => app.document.querySelector('tr.row'), 'the overview');
  await app.go('#/incidents');
  const $ = (selector) => app.document.querySelector(selector);
  const titles = () => [...app.document.querySelectorAll('.inbox .inc .ttl')].map((e) => e.textContent);
  const skeleton = () => app.document.querySelectorAll('#view .sk-page').length;
  const tab = (status) => $(`.ilist .tabs [data-arg=${status}]`).click();
  const shows = (title) => until(() => $('.story h1')?.textContent === title, title);
  const hang = () => {
    for (const path of ['/api/v1/incidents', '/api/v1/incidents/summary', ...list.map((i) => `/api/v1/incidents/${i.id}`)]) hub.routes[`GET ${path}`] = () => new Promise(() => {});
  };
  await shows('open one');
  return { app, hub, $, titles, skeleton, tab, shows, hang };
}

test('FR_INC_07 Z3 a tab seen before comes back at once, with no skeleton', async (t) => {
  const a = await inbox(t);
  a.tab('ack');
  await a.shows('acknowledged one');
  a.tab('resolved');
  await a.shows('resolved one');
  a.hang();
  for (const [status, title] of [['open', 'open one'], ['ack', 'acknowledged one'], ['resolved', 'resolved one'], ['open', 'open one']]) {
    a.tab(status);
    await flush();
    assert.deepEqual([a.titles(), a.$('.story h1')?.textContent, a.skeleton()], [[title], title, 0], status);
    assert.equal(a.$('.inbox[inert], .story[inert]'), null);
  }
});

test('FR_INC_07 Z3 a tab never seen with a count of zero says so at once', async (t) => {
  const a = await inbox(t, [BOARD[0]]);
  a.hang();
  a.tab('ack');
  assert.deepEqual([a.$('.inbox').textContent, a.skeleton()], ['Nothing here. Pick another tab to see the rest.', 0]);
  assert.match(a.$('.story').textContent, /Nothing here right now/);
});

test('FR_INC_07 Z3 a tab never seen holds the old view out of reach for a moment, then draws the skeleton', async (t) => {
  const a = await inbox(t);
  a.hang();
  a.tab('ack');
  await flush();
  assert.deepEqual([a.titles(), a.skeleton()], [['open one'], 0]);
  assert.ok(a.$('.inbox').hasAttribute('inert') && a.$('.story').hasAttribute('inert'));
  assert.equal(a.$('.ilist .tabs [data-arg=ack]').getAttribute('aria-pressed'), 'true');
  await until(() => a.skeleton() === 2, 'the skeleton', 1000);
  assert.deepEqual([a.titles(), a.$('.inbox[inert], .story[inert]')], [[], null]);
});

test('FR_INC_07 Z3 a tab seen before an action does not bring the old list back', async (t) => {
  const a = await inbox(t, [BOARD[0]]);
  a.tab('ack');
  await until(() => a.app.run('STORE.state.screen.data.list.base').startsWith('ack'), 'the empty tab read');
  a.tab('open');
  await a.shows('open one');
  await until(() => a.$('.actbar [data-arg=ack]:not([aria-disabled])'), 'the button');
  a.hang();
  a.$('.actbar [data-arg=ack]').click();
  await until(() => a.$('.ilist .tabs [data-arg=ack] .c')?.textContent === '1', 'the count');
  a.tab('open');
  await flush();
  a.tab('ack');
  await new Promise((resolve) => setTimeout(resolve, 400));
  assert.deepEqual([a.skeleton() > 0, a.$('.inbox').textContent.includes('Nothing here')], [true, false]);
});

test('FR_INC_07 Z3 a refused read of a tab seen before keeps its rows and says why', async (t) => {
  const a = await inbox(t);
  a.tab('ack');
  await a.shows('acknowledged one');
  a.tab('open');
  await a.shows('open one');
  a.hub.routes['GET /api/v1/incidents'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '1' });
  a.tab('ack');
  await until(() => /Too many requests/.test(a.app.view()), 'the refusal');
  assert.deepEqual([a.titles(), a.$('.story h1').textContent, a.skeleton(), a.$('.inbox[inert]')], [['acknowledged one'], 'acknowledged one', 0, null]);
});

test('FR_INC_06 A1 ticks of a token are never written as ticks of its owner', () => {
  const rows = api()('timelineRows');
  const byToken = (step) => ({ ...event('runbook_checked', `Step ${step} checked by token:hwt_TEST`), actor: ada, actor_label: 'token:hwt_TEST' });
  assert.deepEqual(said(rows(newestFirst(tick(1), byToken(2), byToken(3)))), ['Steps 2, 3 checked by token:hwt_TEST', 'Step 1 checked by Ada']);
});

test('FR_UI_04 A4 a gateway error on the incident while the stream stays open says the story is not up to date', async (t) => {
  const a = await inbox(t);
  a.hub.routes['GET /api/v1/incidents/inc_new'] = () => new Response('<html>504</html>', { status: 504 });
  a.hub.push('incident.changed', { incident_id: 'inc_new', change: 'updated', status: 'open', severity: 'crit', host_id: 'hst_web-1', check_id: null });
  await until(() => /Not up to date.*HTTP 504/.test(a.app.view()), 'the note', 3000);
  assert.equal(a.$('#dstate').hidden, true);
  assert.equal(a.$('.story h1').textContent, 'open one');
});

test('FR_INC_02 A6 a tab picked after Acknowledge is still the tab on return', async (t) => {
  const a = await inbox(t, [BOARD[0]]);
  await until(() => a.$('.actbar [data-arg=ack]:not([aria-disabled])'), 'the button');
  a.$('.actbar [data-arg=ack]').click();
  await until(() => a.$('.ilist .tabs [aria-pressed=true]').dataset.arg === 'ack', 'acknowledged');
  a.tab('resolved');
  await until(() => a.$('.inbox').textContent === 'Nothing here. Pick another tab to see the rest.', 'the empty tab');
  a.$('#side [data-arg=overview]').click();
  await until(() => a.$('tr.row'), 'the overview');
  a.$('#side [data-arg=incidents]').click();
  await until(() => a.$('.ilist .tabs'), 'the inbox');
  await new Promise((resolve) => setTimeout(resolve, 100));
  assert.equal(a.$('.ilist .tabs [aria-pressed=true]').dataset.arg, 'resolved');
});

test('FR_INC_07 B1 on a phone Back after Acknowledge returns to the same tab however often one goes forth and back', async (t) => {
  const a = await inbox(t);
  a.app.window.matchMedia = (query) => ({ matches: query === '(max-width: 640px)', addEventListener() {}, removeEventListener() {} });
  await a.app.go('#/overview');
  await a.app.go('#/incidents');
  const pressed = () => a.$('.ilist .tabs [aria-pressed=true]')?.dataset.arg;
  const story = () => a.$('.split2.m-story') && a.$('.story h1')?.textContent === 'open one';
  const listed = () => a.$('.split2:not(.m-story)');
  const pause = () => new Promise((resolve) => setTimeout(resolve, 100));
  await until(() => a.$('.inbox .inc'), 'the inbox');
  a.$('.inbox .inc').click();
  await until(story, 'the story');
  await until(() => a.$('.actbar [data-arg=ack]:not([aria-disabled])'), 'the button');
  a.$('.actbar [data-arg=ack]').click();
  await until(() => pressed() === 'ack', 'acknowledged');
  const seen = [];
  for (let round = 0; round < 3; round += 1) {
    a.app.window.history.back();
    await until(listed, 'the list');
    await pause();
    seen.push(pressed());
    a.app.window.history.forward();
    await until(() => a.$('.split2.m-story'), 'the story again');
    await pause();
  }
  assert.deepEqual(seen, ['open', 'open', 'open']);
});

test('FR_UI_01 B2 the chart of a host silent for days says which day it stopped', async (t) => {
  const { app, hub } = await open(t);
  const since = Date.now() - 3 * 86_400_000;
  hub.noDataSince = new Date(since).toISOString();
  app.$('tr.row').click();
  await until(() => app.$('.legend .lg-zone'), 'the chart');
  app.$('[data-act=range][data-arg="7d"]').click();
  await until(() => app.document.querySelector('#view').textContent.includes('last 7 days'), 'the week');
  const day = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Tokyo', day: 'numeric', month: 'short' }).format(since);
  assert.match(app.$('.legend').textContent, new RegExp(`No data since ${day} \\d\\d:\\d\\d`));
  hub.noDataSince = new Date(Date.now() - 600_000).toISOString();
  app.$('[data-act=range][data-arg="1h"]').click();
  await until(() => app.document.querySelector('#view').textContent.includes('last hour'), 'the hour');
  assert.match(app.$('.legend').textContent, /No data since \d\d:\d\d/);
});

test('FR_UI_01 B5 a host silent for more than a year says which year it stopped', () => {
  const row = api()('hostRow');
  const now = Date.parse('2026-12-23T09:00:00Z');
  const said = (lastSeen) => row(host('db', { presence: { state: 'offline', last_seen_at: lastSeen }, latest: null }), { now: () => now, zone: 'UTC' }).lastReport;
  assert.equal(said('2025-12-23T09:00:00Z'), '23 Dec 09:00:00');
  assert.equal(said('2025-01-02T15:04:00Z'), '2 Jan 2025 15:04:00');
});

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

test('FR_UI_03 C1 a host chart kept from before says when it could not be read again', async (t) => {
  const { app, hub } = await open(t);
  app.$('tr.row').click();
  await until(() => app.$('.detail path[data-m="cpu-line"][d^="M"]'), 'the chart');
  await app.go('#/overview');
  await sleep(300);
  hub.routes['GET /api/v1/hosts/hst_web-1/series'] = () => new Response('<html>504</html>', { status: 504 });
  app.$('tr.row').click();
  await until(() => app.$('.detail .ch-note')?.textContent === 'Not up to date. Trying again.', 'the note', 3000);
  assert.ok(app.$('.detail path[data-m="cpu-line"]').getAttribute('d').startsWith('M'));
});

const two = () => [
  BOARD[0],
  incident('a', { title: 'first ack', status: 'ack', acked_by: ada, acked_at: at(), opened_at: at(-60_000) }),
  incident('b', { title: 'second ack', status: 'ack', acked_by: ada, acked_at: at(), opened_at: at(-120_000) }),
];

test('FR_INC_07 C2 a row picked from kept data gives way when the fresh list no longer has it', async (t) => {
  const a = await inbox(t, two());
  a.tab('ack');
  await a.shows('first ack');
  await sleep(200);
  a.tab('open');
  await a.shows('open one');
  a.hub.move(a.hub.incidents[1], 'resolved', ada);
  await sleep(400);
  a.tab('ack');
  await until(() => a.titles().join() === 'second ack', 'the fresh list');
  await until(() => a.$('.story h1')?.textContent === 'second ack', 'its story', 3000);
  assert.equal(a.$('.inbox [aria-current=true] .ttl').textContent, 'second ack');
});

test('FR_INC_07 C3 opening a row again does not bring back the list kept with it', async (t) => {
  const resolved = (id, minutes) => incident(id, { title: `${id} done`, status: 'resolved', resolve_reason: 'manual', resolved_by: ada, resolved_at: at(), opened_at: at(-minutes * 60_000) });
  const a = await inbox(t, [BOARD[0], resolved('one', 3), resolved('two', 2)]);
  a.tab('resolved');
  await a.shows('two done');
  a.$('.inbox [data-arg=inc_one]').click();
  await a.shows('one done');
  a.hub.open(resolved('three', 1));
  await until(() => a.titles().length === 3, 'the third');
  for (const path of ['/api/v1/incidents', '/api/v1/incidents/summary', '/api/v1/incidents/inc_two']) a.hub.routes[`GET ${path}`] = () => new Promise(() => {});
  a.$('.inbox [data-arg=inc_two]').click();
  await flush();
  assert.deepEqual(a.titles(), ['three done', 'two done', 'one done']);
  assert.equal(a.$('.story h1').textContent, 'two done');
});

test('FR_INC_07 ARY105 a tab seen before comes back with the newest list and story that were on screen', async (t) => {
  const a = await inbox(t, two());
  a.tab('ack');
  await a.shows('first ack');
  a.hub.details.inc_a.checked_steps = [0];
  a.hub.incidentChanged(a.hub.incidents[1]);
  a.hub.move(a.hub.incidents[2], 'resolved', ada);
  const seen = () => [a.titles().join(), a.$('.story .step-tick').getAttribute('aria-checked')];
  await until(() => seen().join() === 'first ack,true', 'the fresh list and story');
  a.tab('open');
  await a.shows('open one');
  a.hang();
  a.tab('ack');
  await flush();
  assert.deepEqual(seen(), ['first ack', 'true']);
});

test('FR_INC_07 ARY105 a read given up for another row does not show its list and then take it back', async (t) => {
  const a = await inbox(t, two());
  a.tab('ack');
  await a.shows('first ack');
  await sleep(200);
  a.tab('open');
  await a.shows('open one');
  a.hub.move(a.hub.incidents[2], 'resolved', ada);
  await sleep(400);
  const held = (init) => new Promise((_, reject) => init.signal.addEventListener('abort', () => reject(new Error('aborted'))));
  for (const id of ['inc_a', 'inc_b']) a.hub.routes[`GET /api/v1/incidents/${id}`] = held;
  a.tab('ack');
  await sleep(300);
  a.$('.inbox [data-arg=inc_b]').click();
  await sleep(300);
  const shown = a.titles();
  a.app.run('paintStore(); render()');
  assert.deepEqual(a.titles(), shown);
});

const never = () => new Promise(() => {});

test('FR_INC_07 ARY105 a story that cannot be read does not hold back the newest list', async (t) => {
  const a = await inbox(t, two());
  a.tab('ack');
  await a.shows('first ack');
  await sleep(200);
  a.tab('open');
  await a.shows('open one');
  a.hub.move(a.hub.incidents[2], 'resolved', ada);
  await sleep(400);
  a.hub.routes['GET /api/v1/incidents/inc_a'] = () => new Response('<html>504</html>', { status: 504 });
  a.tab('ack');
  await until(() => /Not up to date.*HTTP 504/.test(a.app.view()), 'the refusal', 4000);
  assert.deepEqual([a.titles(), a.$('.story h1').textContent], [['first ack'], 'first ack']);
  a.tab('open');
  await a.shows('open one');
  a.hang();
  a.tab('ack');
  await flush();
  assert.deepEqual(a.titles(), ['first ack']);
});

test('FR_INC_07 ARY105 a story on screen stays when a write forgot what was kept and it cannot be read again', async (t) => {
  const a = await inbox(t, two());
  a.tab('ack');
  await a.shows('first ack');
  await a.app.go('#/overview');
  await a.app.run("STORE.request('POST', '/silences', {host_id: 'hst_web-1', duration: '1h'})");
  await sleep(300);
  a.hub.routes['GET /api/v1/incidents/inc_a'] = () => new Response('<html>504</html>', { status: 504 });
  await a.app.go('#/incidents');
  await until(() => /Not up to date.*HTTP 504/.test(a.app.view()), 'the refusal', 4000);
  assert.deepEqual([a.titles(), a.$('.story h1')?.textContent], [['first ack', 'second ack'], 'first ack']);
});

test('FR_UI_01 ARY105 a link to another check shows the newest list of checks that was on screen', async (t) => {
  const { app, hub } = await open(t, {}, { prepare: (made) => { made.checks = [check('one'), check('two')]; } });
  const named = () => ['one', 'two', 'three'].filter((name) => app.$(`#view [data-arg=chk_${name}]`));
  await app.go('#/uptime/chk_one');
  await until(() => app.run("HUB_UPTIME?.detail?.id === 'chk_one'"), 'the first check');
  await app.go('#/uptime/chk_two');
  await until(() => app.run("HUB_UPTIME.detail?.id === 'chk_two'"), 'the second check');
  hub.checks.push(check('three'));
  hub.push('check.updated', { check_id: 'chk_two', status: 'ok', last_result: hub.checks[1].last_result });
  await until(() => named().includes('three'), 'the third check', 4000);
  await app.go('#/overview');
  hub.routes['GET /api/v1/checks'] = never;
  await app.go('#/uptime/chk_one');
  await flush();
  assert.deepEqual([named(), app.run('HUB_UPTIME.detail.id')], [['one', 'two', 'three'], 'chk_one']);
});

test('FR_UI_01 ARY105 a link to another rule shows the newest list of rules that was on screen', async (t) => {
  const { app, hub } = await open(t, {}, { prepare: (made) => { made.rules = [rule('one'), rule('two')]; } });
  await app.go('#/alerts/rul_one');
  await until(() => app.run("HUB_ALERTS?.history?.id === 'rul_one'"), 'the first rule');
  await app.go('#/alerts/rul_two');
  await until(() => app.run("HUB_ALERTS.history?.id === 'rul_two'"), 'the second rule');
  hub.rules.push(rule('three'));
  hub.push('rule.state_changed', { rule_id: 'rul_two', state: 'ok' });
  const named = () => ['one', 'two', 'three'].filter((name) => app.$(`#view [data-arg=rul_${name}]`));
  await until(() => named().includes('three'), 'the third rule', 4000);
  await app.go('#/overview');
  hub.routes['GET /api/v1/alert-rules'] = never;
  await app.go('#/alerts/rul_one');
  await flush();
  assert.deepEqual([named(), app.run('HUB_ALERTS.history.id')], [['one', 'two', 'three'], 'rul_one']);
});

test('FR_UI_01 ARY105 a range of a server picked again keeps its chart and shows the newest checks that were on screen', async (t) => {
  const mine = { host: { id: 'hst_web-1', name: 'web-1' } };
  const { app, hub } = await open(t, {}, { prepare: (made) => { made.checks = [check('one', mine)]; } });
  const range = (name) => app.$(`[data-act=range][data-arg="${name}"]`).click();
  const drawn = (name) => until(() => app.run(`STORE.state.screen.data?.series.range === '${name}'`), name);
  await app.go('#/overview/hst_web-1');
  await until(() => app.$('.hc-row'), 'the check of the server');
  range('7d');
  await drawn('7d');
  hub.checks.push(check('two', mine));
  hub.push('check.updated', { check_id: 'chk_one', status: 'ok', last_result: hub.checks[0].last_result });
  await until(() => app.$('.hc-row[data-arg=chk_two]'), 'the second check', 4000);
  hub.routes['GET /api/v1/checks'] = never;
  range('24h');
  await flush();
  assert.deepEqual([!!app.$('.hc-row[data-arg=chk_two]'), app.run('STORE.state.screen.data.series.range')], [true, '24h']);
});

test('FR_METRIC_06 ARY105 a range picked while only the checks are due reads its own chart', async (t) => {
  const mine = { host: { id: 'hst_web-1', name: 'web-1' } };
  const { app, hub } = await open(t, {}, { prepare: (made) => { made.checks = [check('one', mine)]; } });
  await app.go('#/overview/hst_web-1');
  await until(() => app.$('.hc-row'), 'the check of the server');
  hub.routes['GET /api/v1/checks'] = () => new Response('<html>504</html>', { status: 504 });
  hub.push('check.updated', { check_id: 'chk_one', status: 'ok', last_result: hub.checks[0].last_result });
  await until(() => app.run('!!STORE.state.screen.error'), 'the refusal', 4000);
  delete hub.routes['GET /api/v1/checks'];
  app.$('[data-act=range][data-arg="7d"]').click();
  await until(() => app.run("STORE.state.screen.key.includes('/7d/') && !STORE.state.screen.error && STORE.state.screen.data.series.range === '7d'"), 'the chart of 7 days', 3000);
});

test('FR_UI_03 C6 only the last twenty views are kept', async (t) => {
  const a = await screens(t);
  for (let i = 0; i < 22; i += 1) a.answers.set(`v${i}`, `data ${i}`);
  for (let i = 0; i < 22; i += 1) await a.show(`v${i}`);
  const kept = (key) => {
    a.answers.set(key, new Promise(() => {}));
    a.store.show(a.view(key));
    return a.data() !== null;
  };
  assert.deepEqual([kept('v0'), kept('v1'), kept('v2'), kept('v20')], [false, false, true, true]);
});

test('FR_AUTH_04 D1 another account on the same page reloads it', async () => {
  const run = api();
  let id = 'usr_1', reloads = 0;
  const client = { me: async () => ({ user: { id } }), get: async (url) => (url === '/hub/status' ? { now: new Date().toISOString(), version: '1' } : { items: [] }) };
  const store = run('createStore')({ client, reload: () => { reloads += 1; }, onChange: () => {}, connect: () => ({ open() {}, stop() {}, wake() {} }) });
  await store.load();
  await store.retry();
  assert.equal(reloads, 0);
  id = 'usr_2';
  await store.retry();
  assert.equal(reloads, 1);
});

test('FR_ALERT_04 D2 asking for a preview keeps the views shown before', async (t) => {
  const a = await screens(t);
  a.answers.set('a', 'a1').set('b', 'b1');
  await a.show('a');
  await a.show('b');
  await a.store.request('POST', '/alert-rules/preview', {});
  a.answers.set('a', new Promise(() => {}));
  a.store.show(a.view('a'));
  assert.equal(a.data(), 'a1');
});

test('FR_UI_13 D3 the arrow keys do not pick a row of the tab that was just left', async (t) => {
  const a = await inbox(t);
  a.hang();
  a.tab('ack');
  await flush();
  assert.ok(a.$('.inbox[inert]'));
  a.app.document.body.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
  await flush();
  assert.equal(a.app.window.location.hash.includes('inc_new'), false);
  assert.equal(a.app.run('S.inc'), null);
});

test('FR_INC_07 Z3 a row never opened holds the story shown before on a desktop, and draws the skeleton at once on a phone', async (t) => {
  const open2 = [BOARD[0], incident('next', { title: 'next open', opened_at: at(-600_000) })];
  for (const narrow of [false, true]) {
    const a = await inbox(t, open2);
    if (narrow) a.app.window.matchMedia = (query) => ({ matches: query === '(max-width: 640px)', addEventListener() {}, removeEventListener() {} });
    a.hang();
    a.$('.inbox [data-arg=inc_next]').click();
    await flush();
    assert.deepEqual([a.$('.story h1')?.textContent ?? null, !!a.$('.story .sk-page'), a.$('.inbox[inert]')], narrow ? [null, true, null] : ['open one', false, null], `narrow ${narrow}`);
    if (!narrow) assert.ok(a.$('.story[inert]'));
    await until(() => a.$('.story .sk-page') && !a.$('.story[inert]'), 'the skeleton', 1000);
  }
});

for (const status of [429, 504]) {
  test(`FR_INC_07 Q1 a ${status} on the fresh read does not leave the guessed row on screen for good`, async (t) => {
    const a = await inbox(t, two());
    a.tab('ack');
    await a.shows('first ack');
    await sleep(200);
    a.tab('open');
    await a.shows('open one');
    a.hub.move(a.hub.incidents[1], 'resolved', ada);
    await sleep(400);
    a.hub.routes['GET /api/v1/incidents/summary'] = () => (status === 429 ? problem(429, 'rate_limited', {}, { 'Retry-After': '1' }) : new Response('<html>504</html>', { status }));
    a.tab('ack');
    await until(() => a.app.run('!!STORE.state.screen.error'), 'the refusal', 4000);
    delete a.hub.routes['GET /api/v1/incidents/summary'];
    await until(() => a.titles().join() === 'second ack' && a.$('.story h1')?.textContent === 'second ack', 'the fresh list and its story', 9000);
    assert.equal(a.$('.inbox [aria-current=true] .ttl').textContent, 'second ack');
  });
}

test('FR_INC_07 Q2 a row tapped on a phone before the fresh list arrives stays on screen', async (t) => {
  const a = await inbox(t, two());
  a.app.window.matchMedia = (query) => ({ matches: query === '(max-width: 640px)', addEventListener() {}, removeEventListener() {} });
  await a.app.go('#/overview');
  await a.app.go('#/incidents');
  await sleep(200);
  a.tab('ack');
  await until(() => a.titles().join() === 'first ack,second ack', 'the acknowledged tab');
  await sleep(200);
  a.tab('open');
  await until(() => a.titles().join() === 'open one', 'the open tab');
  await sleep(200);
  a.hub.move(a.hub.incidents[1], 'resolved', ada);
  await sleep(400);
  let release_;
  const gate = new Promise((resolve) => { release_ = resolve; });
  a.hub.routes['GET /api/v1/incidents'] = async (init) => {
    await gate;
    delete a.hub.routes['GET /api/v1/incidents'];
    return a.hub.fetch('/api/v1/incidents?status=ack&limit=50', init);
  };
  a.tab('ack');
  await flush();
  a.$('.inbox [data-arg=inc_a]').click();
  await flush();
  assert.equal(a.$('.story h1').textContent, 'first ack');
  release_();
  await until(() => a.titles().join() === 'second ack', 'the fresh list');
  await sleep(300);
  assert.equal(a.$('.story h1').textContent, 'first ack');
  assert.equal(a.app.window.location.hash, '#/incidents/inc_a');
});

test('FR_INC_07 Q3 a read given up for a tab already left does not overwrite the list on screen', async (t) => {
  const a = await inbox(t);
  a.tab('ack');
  await a.shows('acknowledged one');
  a.tab('resolved');
  await a.shows('resolved one');
  a.tab('open');
  await a.shows('open one');
  let asked = 0;
  const held = (init) => {
    asked += 1;
    return new Promise((_, reject) => init.signal.addEventListener('abort', () => reject(new Error('aborted'))));
  };
  for (const id of ['inc_new', 'inc_mine', 'inc_old']) a.hub.routes[`GET /api/v1/incidents/${id}`] = held;
  a.tab('ack');
  await until(() => asked, 'the story of the tab');
  a.tab('resolved');
  await until(() => a.titles().join() === 'resolved one' && !a.skeleton(), 'the list of the tab on screen');
  await sleep(600);
  assert.deepEqual([a.titles(), a.skeleton()], [['resolved one'], 0]);
});

test('FR_UI_03 SHOULD a row still guessed at sign-out does not stop the page after signing in again', async (t) => {
  const a = await inbox(t, two());
  a.tab('ack');
  await a.shows('first ack');
  await sleep(200);
  a.tab('open');
  await a.shows('open one');
  await sleep(200);
  a.hang();
  a.tab('ack');
  await flush();
  await a.app.go('#/settings');
  await sleep(200);
  await a.app.run('STORE.signedOut()');
  for (const path of Object.keys(a.hub.routes)) if (path.includes('incidents')) delete a.hub.routes[path];
  a.hub.signedIn = true;
  await a.app.run('STORE.load()');
  await a.app.go('#/alerts');
  await sleep(300);
  a.app.run('paintStore()');
});
