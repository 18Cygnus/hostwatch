import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { host, problem } from './fakehub.mjs';

function load(t, globals = {}) {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1_000_000 });
  const context = vm.createContext({ Date, Response, TextDecoder, AbortController, Intl, setTimeout, clearTimeout, queueMicrotask, ...globals });
  const dir = path.join(import.meta.dirname, '../../static/js/api');
  for (const file of ['adapters', 'client', 'html', 'store', 'stream']) vm.runInContext(readFileSync(path.join(dir, `${file}.js`), 'utf8'), context);
  return (code) => vm.runInContext(code, context);
}

const settle = async () => { for (let i = 0; i < 20; i++) await new Promise(setImmediate); };
const plain = (value) => JSON.parse(JSON.stringify(value));

function client(t, respond, extra = {}) {
  const run = load(t);
  const seen = { expired: 0, requests: [] };
  const made = run('createClient')({
    fetch: (url, init) => {
      seen.requests.push({ url, ...init });
      return respond(url, init);
    },
    onUnauthenticated: () => seen.expired++,
    ...extra,
  });
  return { made, seen, run };
}

const failure = (promise) => promise.then(() => assert.fail('the request succeeded'), (error) => error);

const tagged = (tag, body) => new Response(body === undefined ? null : JSON.stringify(body), { status: body === undefined ? 304 : 200, headers: { ETag: tag } });
const sent = (seen) => seen.requests.map((r) => r.headers['If-None-Match'] ?? null);

test('FR_HUB_07 R2A_9 the host list is asked for with its ETag, and a 304 answers with the list as it was', async (t) => {
  const answers = [tagged('W/"a"', { items: [{ name: 'one' }] }), tagged('W/"a"'), tagged('W/"a"'), tagged('W/"b"', { items: [] }), tagged('W/"b"')];
  const { made, seen } = client(t, async () => answers.shift());
  const first = await made.get('/hosts?limit=200');
  first.items[0].name = 'changed by the caller';
  assert.deepEqual(plain(await made.get('/hosts?limit=200')), { items: [{ name: 'one' }] });
  assert.deepEqual(plain(await made.get('/hosts?limit=200')), { items: [{ name: 'one' }] });
  assert.deepEqual(plain(await made.get('/hosts?limit=200')), { items: [] });
  assert.deepEqual(plain(await made.get('/hosts?limit=200')), { items: [] });
  assert.deepEqual(sent(seen), [null, 'W/"a"', 'W/"a"', 'W/"a"', 'W/"b"']);
});

test('FR_HUB_07 R2A_10 an ETag belongs to one GET of one address', async (t) => {
  const { made, seen } = client(t, async () => tagged('W/"a"', {}));
  await made.get('/hosts?limit=200');
  await made.get('/hosts?limit=200&cursor=x');
  await made.request('POST', '/hosts?limit=200', {});
  await made.request('POST', '/hosts?limit=200&cursor=y', {});
  await made.get('/hosts?limit=200&cursor=y');
  assert.deepEqual(sent(seen), [null, null, null, null, null]);
});

test('FR_UI_02 R2A_11 signing out, or losing the session, forgets every answer that was kept', async (t) => {
  let lost = false, hold;
  const { made, seen } = client(t, async (url) => {
    if (url.endsWith('/auth/logout')) return new Response(null, { status: 204 });
    if (url.endsWith('/auth/login')) return new Response('{"csrf_token":"tok"}');
    if (url.endsWith('/slow')) return new Promise((resolve) => (hold = () => resolve(tagged('W/"s"', {}))));
    return lost ? problem(401, 'unauthenticated') : tagged('W/"a"', {});
  });
  const etag = async (path = '/hosts') => {
    await made.get(path);
    return sent(seen).at(-1);
  };
  await etag();
  assert.equal(await etag(), 'W/"a"');
  await made.logout();
  await made.login('a@example.com', 'x');
  assert.equal(await etag(), null, 'after signing out');
  assert.equal(await etag(), 'W/"a"');
  lost = true;
  await failure(made.get('/me'));
  await failure(made.get('/me'));
  lost = false;
  assert.equal(await etag(), null, 'after the session was lost');
  lost = true;
  await failure(made.get('/me'));
  lost = false;
  assert.equal(await etag(), null, 'also when the page already knew it was signed out');
  const late = made.get('/slow');
  await made.logout();
  hold();
  await late;
  await made.login('a@example.com', 'x');
  const next = made.get('/slow');
  assert.equal(sent(seen).at(-1), null, 'an answer that arrives after signing out');
  hold();
  await next;
});

test('FR_UI_03 U2_1 every kind of broken answer becomes one readable message', async (t) => {
  const answers = {
    'problem with errors': () => problem(422, 'validation_failed', { errors: [{ field: 'name', code: 'too_long', message: 'Must be shorter.' }] }),
    'problem without errors': () => problem(409, 'conflict', { detail: 'That name is taken.' }),
    'internal error': () => problem(500, 'internal', { detail: 'sql: SELECT * FROM users' }),
    'json from a proxy': () => new Response('{"code": 1033, "detail": {}, "errors": "x"}', { status: 530 }),
    'html from a proxy': () => new Response('<html>502 Bad Gateway</html>', { status: 502 }),
    'empty body': () => new Response('', { status: 500 }),
    'truncated json': () => new Response('{"items": [', { status: 200 }),
    'dropped mid body': () => new Response(new ReadableStream({ start: (c) => c.error(new TypeError('terminated')) })),
    'no network': () => Promise.reject(new TypeError('fetch failed')),
  };
  let answer;
  const { made } = client(t, () => answers[answer]());
  const got = {};
  for (answer of Object.keys(answers)) got[answer] = await failure(made.get('/hosts'));
  assert.deepEqual(plain(Object.fromEntries(Object.entries(got).map(([k, e]) => [k, e.message]))), {
    'problem with errors': 'validation_failed',
    'problem without errors': 'That name is taken.',
    'internal error': 'The hub could not complete that (request req_TEST).',
    'json from a proxy': 'The hub did not answer properly (HTTP 530).',
    'html from a proxy': 'The hub did not answer properly (HTTP 502).',
    'empty body': 'The hub did not answer properly (HTTP 500).',
    'truncated json': 'The hub did not answer properly (HTTP 200).',
    'dropped mid body': 'Could not reach the hub. Check the connection and try again.',
    'no network': 'Could not reach the hub. Check the connection and try again.',
  });
  assert.equal(got['problem with errors'].fields[0].field, 'name');
  assert.deepEqual(plain(got['json from a proxy'].fields), []);
  for (const error of Object.values(got)) assert.doesNotMatch(error.message, /undefined|[{<]|SELECT/);
});

test('FR_CHECK_09 U5_4 a request that may take a minute is waited for that long, and no longer', async (t) => {
  const { made } = client(t, (url, init) => new Promise((resolve, reject) => init.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))));
  let error;
  made.request('POST', '/checks/chk_1/run', undefined, undefined, 80_000).catch((e) => (error = e));
  t.mock.timers.tick(79_999);
  await settle();
  assert.equal(error, undefined);
  t.mock.timers.tick(1);
  await settle();
  assert.equal(error.code, 'timeout');
});

test('FR_UI_03 U2_1 thirty seconds without an answer ends the request', async (t) => {
  const { made } = client(t, (url, init) => new Promise((resolve, reject) => init.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))));
  let error;
  made.get('/hosts').catch((e) => (error = e));
  t.mock.timers.tick(29_999);
  await settle();
  assert.equal(error, undefined);
  t.mock.timers.tick(1);
  await settle();
  assert.equal(error.message, 'The hub took too long to answer.');
  assert.equal(error.unreachable, true);
});

test('FR_UI_03 ARY105 a read for a page that was already left is not sent', async (t) => {
  let answered = 0;
  const { made } = client(t, async (url, init) => {
    init.signal.throwIfAborted();
    answered++;
    return tagged('a', {});
  });
  const left = new AbortController();
  left.abort();
  assert.equal((await failure(made.get('/incidents', left.signal))).code, 'timeout');
  assert.equal(answered, 0);
});

test('FR_UI_02 U2_2 six requests that lose the session send one sign-out', async (t) => {
  const { made, seen } = client(t, async () => problem(401, 'unauthenticated'));
  await Promise.all(Array.from({ length: 6 }, () => failure(made.get('/hosts'))));
  assert.equal(seen.expired, 1);
});

test('FR_UI_02 K2_4 a save that lost its session says so in words', async (t) => {
  const { made } = client(t, async () => problem(401, 'unauthenticated', { title: 'Unauthorized' }));
  assert.equal((await failure(made.request('PATCH', '/me', {}))).message, 'Your session ended before this was saved.');
  assert.equal((await failure(made.get('/hosts'))).message, 'Your session ended.');
});

test('FR_UI_02 a page that loads with a session takes its CSRF token from /me, and a new session can be lost again', async (t) => {
  let signedIn = false;
  const { made, seen } = client(t, async () => (signedIn ? new Response('{"csrf_token":"tok"}') : problem(401, 'unauthenticated')));
  await failure(made.get('/hosts'));
  signedIn = true;
  await made.me();
  await made.request('PATCH', '/me', {});
  assert.equal(seen.requests.at(-1).headers['X-CSRF-Token'], 'tok');
  signedIn = false;
  await failure(made.get('/hosts'));
  assert.equal(seen.expired, 2);
});

test('FR_UI_14 the html tag escapes every character that ends text or an attribute', (t) => {
  assert.equal(String(load(t)('(value) => html`<i title="${value}">${[value]}</i>`')('<&>"\'')), '<i title="&lt;&amp;&gt;&quot;&#39;">&lt;&amp;&gt;&quot;&#39;</i>');
});

test('FR_UI_02 a wrong password is not a lost session', async (t) => {
  const { made, seen } = client(t, async () => problem(401, 'invalid_credentials', { detail: 'Wrong email or password.' }));
  const error = await failure(made.login('a@example.com', 'wrong'));
  assert.equal(error.message, 'Wrong email or password.');
  assert.equal(seen.expired, 0);
});

test('FR_UI_02 writes carry the CSRF token and reads do not', async (t) => {
  const { made, seen } = client(t, async (url) => new Response(url.endsWith('login') ? '{"csrf_token":"tok"}' : '{}'));
  await made.login('a@example.com', 'x');
  await made.get('/hosts');
  await made.request('PATCH', '/hub/settings', { quiet_enabled: true });
  assert.deepEqual(plain(seen.requests.map((r) => r.headers['X-CSRF-Token'] ?? null)), [null, null, 'tok']);
  assert.equal(seen.requests[2].headers['Content-Type'], 'application/json');
});

test('FR_UI_02 U2_3 403, 409, 429 and 503 follow the API error model', async (t) => {
  let answer;
  const { made } = client(t, async () => answer);
  const ask = async (response) => {
    answer = response;
    const e = await failure(made.request('POST', '/x', {}));
    return [e.status, e.message, e.retryAfter];
  };
  assert.deepEqual(plain(await ask(problem(403, 'forbidden'))), [403, 'You do not have permission to do that.', 0]);
  assert.deepEqual(plain(await ask(problem(403, 'csrf_failed'))), [403, 'This page is out of date or was opened from another address. Reload and try again.', 0]);
  assert.deepEqual(plain(await ask(problem(409, 'last_admin', { detail: 'There has to be one admin.' }))), [409, 'There has to be one admin.', 0]);
  assert.deepEqual(plain(await ask(problem(429, 'rate_limited', {}, { 'Retry-After': '7' }))), [429, 'Too many requests. Try again in 7 s.', 7]);
  assert.deepEqual(plain(await ask(problem(503, 'unavailable', { retry_after_seconds: 2 }))), [503, 'The hub is busy. Try again in a moment.', 2]);
  assert.equal((await ask(problem(503, 'unavailable', { detail: 'The backup folder does not answer.' })))[1], 'The backup folder does not answer.');
});

function frames(run, chunks) {
  const got = [], retries = [];
  const feed = run('createSSEParser')((frame) => got.push(frame), (ms) => retries.push(ms));
  chunks.forEach(feed);
  return plain({ got, retries });
}

test('FR_HUB_07 the parser reads frames however the network cuts them', async (t) => {
  const run = load(t);
  const text = 'retry: 1000\r\n\r\n:keepalive\r\n\r\nid: 7\r\nevent: host.updated\r\ndata: {"name":\r\ndata: "kopi ☕"}\r\n\r\nid: 8\ndata: x\n\n';
  const want = { got: [{ event: 'host.updated', data: '{"name":\n"kopi ☕"}', id: '7' }, { event: 'message', data: 'x', id: '8' }], retries: [1000] };
  assert.deepEqual(frames(run, [text]), want);
  for (let cut = 1; cut < text.length; cut++) assert.deepEqual(frames(run, [text.slice(0, cut), text.slice(cut)]), want, `cut at ${cut}`);
  assert.deepEqual(frames(run, [...text]), want);
  assert.deepEqual(frames(run, [':keepalive\n\n', 'data\n\n', 'event: bye\ndata: {}\r\r']).got.map((f) => f.event), ['message']);
});

function sse(t) {
  const connections = [];
  let live = 0, most = 0;
  const seen = { frames: [], downs: 0, expired: 0 };
  const fetch = async (url, init) => {
    let control;
    const body = new ReadableStream({ start: (c) => { control = c; } });
    const connection = { headers: init.headers, cache: init.cache, send: (bytes) => control.enqueue(typeof bytes === 'string' ? new TextEncoder().encode(bytes) : bytes), end: () => { live--; control.close(); } };
    init.signal.addEventListener('abort', () => { try { control.error(new Error('aborted')); live--; } catch {} });
    connections.push(connection);
    most = Math.max(most, ++live);
    return connection.response?.() ?? new Response(body);
  };
  const run = load(t);
  const stream = run('createStream')({ fetch, onFrame: (f) => seen.frames.push(f), onBeat() {}, onDown: () => seen.downs++, onUnauthenticated: () => seen.expired++ });
  const tick = async (ms) => { t.mock.timers.tick(ms); await settle(); };
  return { stream, connections, seen, tick, most: () => most };
}

test('FR_HUB_07 U3_9 the stream stays out of the HTTP cache, where Firefox holds a second tab for 20 s', async (t) => {
  const { stream, connections, tick } = sse(t);
  stream.open();
  await tick(0);
  assert.equal(connections[0].cache, 'no-store');
});

test('FR_HUB_07 U2_4 a split UTF-8 character survives and the reconnect sends Last-Event-ID', async (t) => {
  const { stream, connections, seen, tick, most } = sse(t);
  stream.open();
  await tick(0);
  const bytes = new TextEncoder().encode('retry: 1000\n\nid: 5\nevent: x\ndata: ☕\n\n');
  const cut = bytes.indexOf(0xe2) + 1;
  connections[0].send(bytes.slice(0, cut));
  connections[0].send(bytes.slice(cut));
  await tick(0);
  assert.equal(seen.frames[0].data, '☕');
  connections[0].end();
  await tick(0);
  await tick(999);
  assert.equal(connections.length, 1);
  await tick(1);
  assert.equal(connections[1].headers['Last-Event-ID'], '5');
  assert.equal(most(), 1);
});

test('FR_HUB_07 U2_4 failures back off from 1 to 30 seconds with never two connections', async (t) => {
  const { stream, connections, tick, most } = sse(t);
  stream.open();
  await tick(0);
  const delays = [];
  for (let i = 0; i < 7; i++) {
    connections.at(-1).end();
    await tick(0);
    delays.push(Math.round((stream.retryAt - Date.now()) / 1000));
    await tick(stream.retryAt - Date.now());
  }
  assert.deepEqual(plain(delays), [1, 2, 4, 8, 16, 30, 30]);
  connections.at(-1).send('id: 1\nevent: hello\ndata: {}\n\n');
  await tick(0);
  connections.at(-1).end();
  await tick(0);
  assert.equal(stream.retryAt - Date.now(), 1000);
  stream.open();
  stream.open();
  await tick(0);
  assert.equal(most(), 1);
});

test('FR_UI_03 U2_4 45 seconds without a byte reconnects, keepalive comments count as life', async (t) => {
  const { stream, connections, seen, tick } = sse(t);
  stream.open();
  await tick(0);
  for (let i = 0; i < 8; i++) {
    await tick(15_000);
    connections[0].send(':keepalive\n\n');
    await tick(0);
  }
  assert.equal(seen.downs, 0);
  await tick(45_000);
  assert.equal(seen.downs, 1);
  await tick(1000);
  assert.equal(connections.length, 2);
});

test('FR_UI_03 U2_4 waking from ten minutes of sleep reconnects at once', async (t) => {
  const { stream, connections, tick, most } = sse(t);
  stream.open();
  await tick(0);
  stream.wake();
  assert.equal(connections.length, 1);
  t.mock.timers.setTime(Date.now() + 600_000);
  await settle();
  stream.wake();
  await tick(0);
  assert.equal(connections.length >= 2, true);
  assert.equal(most(), 1);
});

test('FR_HUB_07 a refused stream waits as long as the hub asks, and 401 signs out', async (t) => {
  const run = load(t);
  const answers = [() => problem(429, 'rate_limited', {}, { 'Retry-After': '10' }), () => problem(401, 'unauthenticated')];
  const seen = { expired: 0, calls: 0 };
  const stream = run('createStream')({ fetch: async () => answers[seen.calls++](), onFrame() {}, onBeat() {}, onDown() {}, onUnauthenticated: () => seen.expired++ });
  stream.open();
  await settle();
  assert.equal(stream.retryAt - Date.now(), 10_000);
  t.mock.timers.tick(10_000);
  await settle();
  assert.equal(seen.expired, 1);
  t.mock.timers.tick(120_000);
  await settle();
  assert.equal(seen.calls, 2);
});

test('FR_UI_03 U2_5 the five states at each boundary', async (t) => {
  const state = load(t)('connectionState');
  const now = 1_000_000, base = { reachable: true, downSince: null, freshAt: now, intervalMs: 15_000, now };
  const at = (more) => state({ ...base, ...more });
  assert.equal(at({}), 'live');
  assert.equal(at({ freshAt: now - 600_000 }), 'live');
  assert.equal(at({ reachable: false }), 'live');
  assert.equal(at({ reachable: false, downSince: now - 2999 }), 'live');
  assert.equal(at({ reachable: false, downSince: now - 3000 }), 'offline');
  assert.equal(at({ downSince: now - 2999 }), 'live');
  assert.equal(at({ downSince: now - 3000 }), 'stale');
  assert.equal(at({ downSince: now - 1000, freshAt: now - 30_000 }), 'live');
  assert.equal(at({ downSince: now - 1000, freshAt: now - 30_001 }), 'stale');
  assert.equal(at({ downSince: now - 59_999, freshAt: now - 59_999 }), 'stale');
  assert.equal(at({ downSince: now - 60_000, freshAt: now - 5000 }), 'live');
  assert.equal(at({ downSince: now - 60_000, freshAt: now - 30_001 }), 'offline');
});

test('FR_UI_03 U2_11 times and ages follow the hub clock and the hub zone', async (t) => {
  const run = load(t);
  const now = Date.parse('2026-03-01T12:00:00Z');
  const clock = { now: () => now, zone: 'Asia/Jakarta' };
  const row = run('hostRow')(host('db', { status: 'crit', status_reason: 'No heartbeat since 18:53', presence: { state: 'offline', last_seen_at: '2026-03-01T11:53:00Z' } }), clock);
  assert.deepEqual(plain([row.silentFor, row.lastReport, row.cpu, row.alert]), ['7 min', '18:53:00', null, 'No heartbeat since 18:53']);
  assert.equal(run('zoneName')('Asia/Jakarta'), 'WIB');
  assert.deepEqual(plain(run('eventRow')({ ts: '2026-03-01T23:30:00Z', level: 'crit', host: { name: 'db' }, text: 'down' }, 'Asia/Tokyo')), ['08:30:00', 'CRIT', '', 'down', 'db']);
});

test('FR_HOST_05 ARY110_V5 a server not judged says since when, without the down look', async (t) => {
  const run = load(t);
  const row = run('hostRow')(host('db', { status: 'pending', status_reason: 'Not judged since 18:53', presence: { state: 'offline', last_seen_at: '2026-03-01T11:53:00Z' } }),
    { now: () => Date.parse('2026-03-01T12:00:00Z'), zone: 'Asia/Jakarta' });
  assert.deepEqual(plain([row.note, row.alert ?? null, row.noData, row.cpu, row.lastReport]), ['Not judged since 18:53', null, true, null, '18:53:00']);
});

test('FR_METRIC_07 a host row keeps unknown values unknown', async (t) => {
  const run = load(t);
  const clock = { now: () => Date.now(), zone: 'UTC' };
  const row = (more) => run('hostRow')(host('h', more), clock);
  assert.deepEqual(plain([row({}).net, row({}).egress, row({}).ram, row({}).uptime, row({}).region]), [16, 8, 8, '1d 1h', 'Jakarta · Acme']);
  const first = row({ latest: { sampled_at: new Date().toISOString(), cpu_pct: null, net_rx_bps: null, net_tx_bps: null } });
  assert.deepEqual(plain([first.noData, first.net, first.egress]), [false, null, null]);
  for (const [more, note] of [[{ status: 'pending', presence: { state: 'never_seen' }, latest: null }, 'Waiting for first heartbeat'], [{ status: 'paused', paused: true }, 'Paused']])
    assert.deepEqual(plain([row(more).note, row(more).cpu, row(more).net]), [note, null, null]);
});

test('FR_METRIC_01 L10_5 a whole disk percent is rounded up as df does, and other percents are not', (t) => {
  const run = load(t);
  const shown = (disk, mem) => {
    const row = run('hostRow')(host('h', { latest: { sampled_at: new Date().toISOString(), disk_used_pct: disk, mem_used_pct: mem } }), { now: () => Date.now(), zone: 'UTC' });
    return [row.disk, row.mem];
  };
  assert.deepEqual(plain(shown(100 * 315 / (315 + 37), 40.4)), [90, 40.4]);
  assert.deepEqual(plain(shown(95.001, 40)), [96, 40]);
  assert.deepEqual(plain(shown(90, 40)), [90, 40]);
  assert.deepEqual(plain(shown(100 * 9 / 10, 40)), [90, 40]);
  assert.deepEqual(plain(shown(100 * 7 / (7 + 93), 40)), [7, 40]);
  assert.deepEqual(plain(shown(0.0025, 40)), [1, 40]);
  assert.deepEqual(plain(shown(0, 40)), [0, 40]);
});

test('FR_METRIC_08 L8_7 the Disk card says when the first mount will be full, or nothing', async (t) => {
  const run = load(t);
  const GB = 2 ** 30;
  const hint = (...full) => run('hostRow')(host('h', { latest: { sampled_at: new Date().toISOString(), disk_used_pct: 80, disk_used_bytes: 80 * GB,
    disk_total_bytes: 100 * GB, disk_worst_mount: '/', disks: full.map(([mount, seconds]) => ({ mount, full_in_seconds: seconds })) } }), { now: () => Date.now(), zone: 'UTC' }).diskHint;
  const card = '/ · 80 of 100 GB';
  assert.equal(hint(['/', null]), card);
  assert.equal(hint(), card);
  assert.equal(hint(['/', 0]), `${card} · almost no space left`);
  assert.equal(hint(['/', 1]), `${card} · full in under 10 minutes`);
  assert.equal(hint(['/', 599]), `${card} · full in under 10 minutes`);
  assert.equal(hint(['/', 600]), `${card} · full in ~10 minutes`);
  assert.equal(hint(['/', 5400]), `${card} · full in ~90 minutes`);
  assert.equal(hint(['/', 7199]), `${card} · full in ~120 minutes`);
  assert.equal(hint(['/', 7200]), `${card} · full in ~2 hours`);
  assert.equal(hint(['/', 3.6 * 3600]), `${card} · full in ~4 hours`);
  assert.equal(hint(['/', 47 * 3600]), `${card} · full in ~47 hours`);
  assert.equal(hint(['/', 48 * 3600]), `${card} · full in ~2 days`);
  assert.equal(hint(['/', 30 * 86400]), `${card} · full in ~30 days`);
  assert.equal(hint(['/', 30 * 86400 + 1]), card);
  assert.equal(hint(['/', 9 * 86400], ['/data', 7200], ['/srv', null]), `${card} · /data full in ~2 hours`);
  assert.equal(hint([`/var/lib/${'x'.repeat(40)}`, 7200]), `${card} · …${'x'.repeat(23)} full in ~2 hours`);
});

function store(t, hub = {}) {
  const run = load(t);
  const seen = { reloads: 0, stream: null, opens: 0, wakes: 0, stops: 0, asked: 0, paths: [], signals: [] };
  const api = {
    me: async () => {
      seen.asked++;
      await hub.hang;
      return hub.me ?? { user: {}, permissions: { can_write: true } };
    },
    get: async (path, signal) => {
      seen.paths.push(path);
      if (path.startsWith('/screen')) {
        seen.signals.push(signal);
        return hub.screen(path);
      }
      if (path !== '/hub/settings') await hub.crowded;
      await hub.slow;
      if (hub.fail) throw new (run('ApiError'))('internal', 'boom', { status: 500 });
      if (path.startsWith('/hub/status')) return { now: new Date().toISOString(), version: hub.version ?? '1' };
      return path.startsWith('/hub/settings') ? {} : { items: [] };
    },
  };
  const made = run('createStore')({
    client: api,
    connect: (handlers) => {
      seen.stream = handlers;
      return { open: () => { if (!seen.opens++) { handlers.onBeat(); handlers.onFrame({ event: 'hello', data: '{}', id: '0' }); } }, stop: () => seen.stops++, wake: () => seen.wakes++, shared: hub.shared ?? true };
    },
    onChange() {},
    reload: () => seen.reloads++,
  });
  const tick = async (ms) => {
    t.mock.timers.tick(ms);
    made.tick();
    await settle();
  };
  return { made, seen, tick };
}

test('FR_UI_03 U2_4 a cut on a quiet hub that only sends keepalives stays live', async (t) => {
  const { made, seen, tick } = store(t);
  await made.load();
  for (let i = 0; i < 40; i++) {
    seen.stream.onBeat();
    await tick(15_000);
  }
  seen.stream.onDown();
  await tick(1000);
  assert.equal(made.state.connection, 'live');
});

test('FR_HUB_07 U2_4 a hub that comes back with a new version reloads the page', async (t) => {
  const hub = {};
  const { made, seen } = store(t, hub);
  await made.load();
  hub.version = '2';
  seen.stream.onFrame({ event: 'resync', data: '{"reason":"server_restart"}', id: '0' });
  await settle();
  assert.equal(seen.reloads, 1);
});

test('FR_UI_03 a hub that answers 500 on the first load is not offline, and is asked again', async (t) => {
  const hub = { fail: true };
  const { made, tick } = store(t, hub);
  await made.load();
  assert.deepEqual(plain([made.state.phase, made.state.connection]), ['failed', 'loading']);
  hub.fail = false;
  await tick(5000);
  await settle();
  assert.equal(made.state.phase, 'ready');
});

test('FR_HUB_07 U5_9 a stream that never speaks ends in polling, not in an empty page or Live', async (t) => {
  const { made, seen, tick } = store(t, { screen: () => Promise.resolve('x') });
  seen.opens = 1;
  const loading = made.load();
  await settle();
  await tick(1000);
  await loading;
  made.show(screen('a'));
  assert.equal(made.state.connection, 'loading');
  const states = [];
  for (let second = 1; second <= 70; second++) {
    await tick(1000);
    if (states.at(-1) !== made.state.connection) states.push(made.state.connection);
  }
  assert.deepEqual(states, ['loading', 'stale', 'polling']);
  const before = asked(seen, '/screen/a');
  for (let second = 1; second <= 20; second++) await tick(1000);
  assert.equal(asked(seen, '/screen/a') - before, 4);
});

test('FR_HUB_07 a first load that keeps failing asks one round at a time and opens no stream', async (t) => {
  let release;
  const hub = { fail: true, hang: new Promise((resolve) => { release = resolve; }) };
  const { made, seen, tick } = store(t, hub);
  const first = made.load();
  release();
  await first;
  assert.deepEqual([seen.opens, seen.stops], [1, 1]);
  hub.hang = new Promise((resolve) => { release = resolve; });
  for (let i = 0; i < 6; i++) await tick(5000);
  assert.deepEqual([seen.asked, seen.opens], [2, 1]);
  hub.fail = false;
  release();
  await settle();
  assert.deepEqual([made.state.phase, seen.opens], ['ready', 2]);
});

test('FR_UI_03 U2_4 a visible tab whose laptop slept wakes the stream on its first tick', async (t) => {
  const { made, seen, tick } = store(t);
  await made.load();
  for (let i = 0; i < 60; i++) await tick(1000);
  assert.equal(seen.wakes, 0);
  await tick(600_000);
  assert.equal(seen.wakes, 1);
});

test('FR_HUB_07 ARY108 a page asks for each part once, and only after the stream has greeted it', async (t) => {
  const { made, seen } = store(t);
  await made.load();
  assert.equal(seen.asked, 1);
  assert.equal(asked(seen, '/hub/status'), 1);
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '0' });
  await settle();
  assert.equal(asked(seen, '/hub/status'), 2, 'a later hello is a new connection, and everything is read again');
});

test('FR_HUB_07 ARY108 the data waits for the greeting no longer than a tenth of a second, and a greeting that comes later reads it again', async (t) => {
  const { made, seen, tick } = store(t);
  seen.opens = 1;
  const loading = made.load();
  await settle();
  assert.equal(asked(seen, '/hub/status'), 0);
  await tick(99);
  assert.equal(asked(seen, '/hub/status'), 0);
  await tick(1);
  await loading;
  assert.deepEqual([asked(seen, '/hub/status'), made.state.phase], [1, 'ready']);
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '0' });
  await settle();
  assert.equal(asked(seen, '/hub/status'), 2);
});

test('FR_HUB_07 ARY108 a stream that fails at once does not hold the data back', async (t) => {
  const { made, seen } = store(t);
  seen.opens = 1;
  const loading = made.load();
  await settle();
  seen.stream.onDown();
  await loading;
  assert.equal(made.state.phase, 'ready');
});

test('FR_HUB_07 ARY108 the screen chosen while the page loads is asked as soon as the load ends', async (t) => {
  const { made, seen } = store(t, { screen: () => Promise.resolve('x') });
  const loading = made.load();
  made.show(screen('a'));
  await loading;
  await settle();
  assert.equal(asked(seen, '/screen/a'), 1);
});

test('FR_HUB_07 ARY108 a hub that restarted greets and asks to resync, and everything is read once', async (t) => {
  const { made, seen } = store(t, { screen: () => Promise.resolve('x') });
  await made.load();
  made.show(screen('a'));
  await settle();
  const before = { hub: asked(seen, '/hub/status'), mutes: asked(seen, '/silences?limit=200'), screen: asked(seen, '/screen/a') };
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '0' });
  seen.stream.onFrame({ event: 'resync', data: '{"reason":"server_restart"}', id: '9' });
  await settle();
  assert.deepEqual({ hub: asked(seen, '/hub/status') - before.hub, mutes: asked(seen, '/silences?limit=200') - before.mutes, screen: asked(seen, '/screen/a') - before.screen }, { hub: 1, mutes: 1, screen: 1 });
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '9' });
  await settle();
  assert.deepEqual([asked(seen, '/hub/status') - before.hub, asked(seen, '/silences?limit=200') - before.mutes], [2, 1], 'mutes read a moment ago are not read for a plain hello');
});

test('FR_HUB_07 ARY108 a session that ends before the stream greets leaves the sign-in page alone', async (t) => {
  const { made, seen, tick } = store(t);
  seen.opens = 1;
  const loading = made.load();
  await settle();
  await made.signedOut();
  const before = seen.paths.length;
  await tick(1000);
  await loading;
  await settle();
  assert.deepEqual([seen.paths.slice(before), made.state.answered, made.state.phase], [[], false, 'signedOut']);
});

test('FR_UI_03 U5_9 ARY108 a stream that greeted a load that failed does not make the next one Live', async (t) => {
  const hub = { fail: true };
  const { made, seen, tick } = store(t, hub);
  await made.load();
  assert.equal(made.state.phase, 'failed');
  hub.fail = false;
  await tick(5000);
  assert.deepEqual([made.state.phase, made.state.connection, seen.opens], ['ready', 'loading', 2]);
  seen.stream.onBeat();
  await tick(1000);
  assert.equal(made.state.connection, 'live');
});

test('FR_HUB_07 O3 ARY108 a browser with no connection left for the data gives up the stream until the data is in', async (t) => {
  let free;
  const hub = {};
  const { made, seen, tick } = store(t, hub);
  hub.slow = new Promise((resolve) => { free = resolve; });
  const loading = made.load();
  await settle();
  assert.equal(asked(seen, '/hub/status'), 1);
  await tick(499);
  assert.deepEqual([seen.opens, seen.stops], [1, 0]);
  await tick(1);
  assert.deepEqual([seen.opens, seen.stops], [1, 1]);
  free();
  await loading;
  assert.deepEqual([made.state.phase, made.state.connection, seen.opens], ['ready', 'loading', 2]);
});

test('FR_HUB_07 ARY108 the stream is asked for together with who is signed in, and a greeting that comes while the data is on its way makes nobody wait for a second round', async (t) => {
  let known, free;
  const hub = { hang: new Promise((resolve) => { known = resolve; }) };
  const { made, seen, tick } = store(t, hub);
  hub.crowded = new Promise((resolve) => { free = resolve; });
  seen.opens = 1;
  const loading = made.load();
  assert.deepEqual([seen.asked, seen.opens], [1, 2]);
  known();
  await settle();
  await tick(100);
  assert.equal(asked(seen, '/hub/status'), 1);
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '0' });
  await settle();
  assert.equal(asked(seen, '/hub/status'), 1);
  free();
  await loading;
  assert.deepEqual([asked(seen, '/hub/status'), made.state.phase], [1, 'ready'], 'shown after one round');
  await settle();
  assert.equal(asked(seen, '/hub/status'), 2, 'what the page may have missed is read behind it');
});

test('FR_HUB_07 ARY108 what changes while the first load waits for the mutes is read once it has ended', async (t) => {
  let free;
  const hub = {};
  const { made, seen, tick } = store(t, hub);
  const get = made.client.get;
  made.client.get = async (path) => {
    if (path.startsWith('/silences')) await new Promise((resolve) => { free = resolve; });
    return get(path);
  };
  const loading = made.load();
  await settle();
  seen.stream.onFrame({ event: 'host.created', data: '{"host_id":"hst_1"}', id: '1' });
  await tick(1000);
  assert.deepEqual([made.state.phase, asked(seen, '/hosts?limit=200')], ['loading', 1]);
  free();
  await loading;
  await tick(200);
  assert.deepEqual([made.state.phase, asked(seen, '/hosts?limit=200')], ['ready', 2]);
  await tick(1000);
  assert.equal(asked(seen, '/hosts?limit=200'), 2);
});

test('FR_HUB_07 FR_UI_02 ARY108 somebody else who signs in before the data is read is noticed', async (t) => {
  for (const end of [({ onFrame }) => onFrame({ event: 'bye', data: '{}', id: '1' }), ({ onDown }) => onDown()]) {
    const { made, seen } = store(t);
    const people = ['ann', 'bob'];
    made.client.me = async () => ({ user: { id: people.shift() }, permissions: {} });
    const loading = made.load();
    end(seen.stream);
    seen.stream.onFrame({ event: 'hello', data: '{}', id: '1' });
    await loading;
    await settle();
    assert.equal(seen.reloads, 1);
    t.mock.timers.reset();
  }
});

test('FR_HUB_07 ARY108 a first load that is tried again asks for each part once', async (t) => {
  const hub = { fail: true };
  const { made, seen, tick } = store(t, hub);
  await made.load();
  assert.equal(asked(seen, '/hosts?limit=200'), 1);
  await tick(5000);
  assert.deepEqual([made.state.phase, asked(seen, '/hosts?limit=200')], ['failed', 2]);
  const { me } = made.client;
  let refused = 0;
  made.client.me = async () => { throw new Error(`refused ${++refused}`); };
  await tick(5000);
  assert.deepEqual([made.state.phase, refused, asked(seen, '/hosts?limit=200')], ['failed', 1, 2]);
  made.client.me = me;
  hub.fail = false;
  await tick(5000);
  assert.deepEqual([made.state.phase, asked(seen, '/hosts?limit=200')], ['ready', 3]);
});

test('FR_UI_03 ARY108 a stream that broke while the first load failed is not held against the next one', async (t) => {
  const hub = { fail: true };
  const { made, seen, tick } = store(t, hub);
  const loading = made.load();
  seen.stream.onDown();
  await loading;
  hub.fail = false;
  await tick(10_000);
  assert.deepEqual([made.state.phase, made.state.connection], ['ready', 'loading']);
});

test('FR_HUB_07 ARY108 two retries of a failed first load open one stream', async (t) => {
  const hub = { fail: true };
  const { made, seen, tick } = store(t, hub);
  await made.load();
  hub.fail = false;
  await Promise.all([made.retry(), made.retry(), tick(0)]);
  await settle();
  assert.deepEqual([made.state.phase, seen.opens], ['ready', 2]);
});

test('FR_UI_03 ARY108 a tab seen again before its first load ends does not call a silent stream live', async (t) => {
  let free;
  const hub = {};
  const { made, seen, tick } = store(t, hub);
  hub.crowded = new Promise((resolve) => { free = resolve; });
  const loading = made.load();
  await settle();
  made.visibility(true);
  await tick(60_000);
  made.visibility(false);
  await tick(2000);
  free();
  await loading;
  for (let second = 0; second < 5; second++) await tick(1000);
  assert.deepEqual([made.state.phase, made.state.connection], ['ready', 'stale']);
});

test('FR_HUB_07 ARY108 a slow hub that has answered one part keeps the stream', async (t) => {
  let free;
  const hub = {};
  const { made, seen, tick } = store(t, hub);
  hub.crowded = new Promise((resolve) => { free = resolve; });
  const loading = made.load();
  await settle();
  await tick(5000);
  free();
  await loading;
  assert.deepEqual([made.state.phase, seen.opens, seen.stops], ['ready', 1, 0]);
});

test('FR_UI_02 a new hello brings the current user and role', async (t) => {
  const hub = {};
  const { made, seen } = store(t, hub);
  await made.load();
  hub.me = { user: {}, permissions: { can_write: false } };
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '1' });
  await settle();
  assert.equal(made.state.me.permissions.can_write, false);
});

const asked = (seen, path) => seen.paths.filter((p) => p === path).length;
const screen = (key, more = {}) => ({ key, load: (get) => get(`/screen/${key}`), ...more });

test('FR_UI_03 a screen gets its own data once, and it is dropped when the screen is left', async (t) => {
  let release;
  const hub = { screen: (path) => path === '/screen/a' ? new Promise((resolve) => { release = () => resolve('late'); }) : Promise.resolve('b') };
  const { made, seen, tick } = store(t, hub);
  await made.load();
  made.show(screen('a'));
  made.show(screen('a'));
  await settle();
  assert.equal(asked(seen, '/screen/a'), 1);
  made.show(screen('b'));
  assert.equal(seen.signals[0].aborted, true);
  await tick(200);
  release();
  await settle();
  assert.deepEqual(plain([made.state.screen.key, made.state.screen.data]), ['b', 'b']);
  made.show(null);
  assert.equal(made.state.screen, null);
});

test('FR_UI_03 screens passed in a hurry, such as a held arrow key, ask the hub only for the first and the last', async (t) => {
  const { made, seen, tick } = store(t, { screen: () => Promise.resolve('x') });
  await made.load();
  for (let i = 0; i < 30; i++) {
    made.show(screen(`h${i}`));
    await tick(30);
  }
  await tick(200);
  assert.deepEqual(seen.paths.filter((p) => p.startsWith('/screen/')), ['/screen/h0', '/screen/h29']);
  assert.equal(made.state.screen.data, 'x');
});

test('FR_UI_03 a screen keeps the data of the same subject while the next view of it loads, not of another', async (t) => {
  const hub = { screen: (path) => path === '/screen/h1-1h' ? Promise.resolve('hour') : new Promise(() => {}) };
  const { made } = store(t, hub);
  await made.load();
  made.show(screen('h1-1h', { keep: 'h1' }));
  await settle();
  made.show(screen('h1-7d', { keep: 'h1' }));
  assert.equal(made.state.screen.data, 'hour');
  made.show(screen('h2-7d', { keep: 'h2' }));
  assert.equal(made.state.screen.data, undefined);
});

test('FR_UI_04 a screen whose data fails says why and asks again', async (t) => {
  const hub = { fail: false, screen: () => hub.down ? Promise.reject(new TypeError('boom')) : Promise.resolve('ok'), down: true };
  const { made, seen, tick } = store(t, hub);
  await made.load();
  made.show(screen('a'));
  await settle();
  assert.equal(made.state.screen.error.message, 'The hub did not answer properly.');
  hub.down = false;
  await tick(1000);
  assert.equal(asked(seen, '/screen/a'), 1);
  await tick(5000);
  assert.deepEqual(plain([made.state.screen.data, made.state.screen.error]), ['ok', null]);
});

test('FR_HUB_07 a screen asks again for an event that concerns it, on a new hello, and when its data is old', async (t) => {
  const hub = { screen: () => Promise.resolve('x') };
  const { made, seen, tick } = store(t, hub);
  await made.load();
  made.show(screen('a', { everyMs: 60_000, stale: (name, body) => name === 'host.updated' && body.host_id === 'mine' }));
  await settle();
  const count = () => asked(seen, '/screen/a');
  const push = async (id, host) => {
    seen.stream.onFrame({ event: 'host.updated', data: JSON.stringify({ host_id: host }), id: String(id) });
    await tick(500);
  };
  await push(1, 'other');
  assert.equal(count(), 1);
  await push(2, 'mine');
  assert.equal(count(), 2);
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '3' });
  await settle();
  assert.equal(count(), 3);
  await tick(59_000);
  assert.equal(count(), 3);
  await tick(1000);
  assert.equal(count(), 4);
});

test('FR_UI_02 signing out drops the data of the screen', async (t) => {
  const hub = { screen: () => Promise.resolve('secret') };
  const { made } = store(t, hub);
  await made.load();
  made.show(screen('a'));
  await settle();
  hub.fail = true;
  await made.signedOut();
  assert.equal(made.state.screen, null);
});

for (const [whose, shared, limit] of [['the shared', true, 60], ['its own', false, 5]]) {
  test(`FR_UI_03 O3 a tab hidden for ${limit} s closes ${whose} stream and opens it again once seen`, async (t) => {
    const { made, seen, tick } = store(t, { shared });
    await made.load();
    made.visibility(true);
    for (let i = 0; i < limit - 1; i++) await tick(1000);
    assert.deepEqual([seen.stops, seen.opens], [0, 1]);
    await tick(1000);
    for (let i = 0; i < 120; i++) await tick(1000);
    assert.deepEqual([seen.stops, seen.opens, made.state.connection], [1, 1, 'live']);
    made.visibility(false);
    assert.equal(seen.opens, 2);
    for (let i = 0; i < 120; i++) await tick(1000);
    assert.deepEqual([seen.stops, seen.opens], [1, 2]);
  });

  test(`FR_UI_03 O3 a tab hidden for less than ${limit} s keeps ${whose} stream`, async (t) => {
    const { made, seen, tick } = store(t, { shared });
    await made.load();
    for (let round = 0; round < 3; round++) {
      made.visibility(true);
      for (let i = 0; i < limit - 1; i++) await tick(1000);
      made.visibility(false);
    }
    assert.deepEqual([seen.stops, seen.opens], [0, 1]);
  });

  test(`FR_UI_03 Q_2 ${whose} stream is let go after ${limit} s even if the hidden tab runs no interval`, async (t) => {
    const { made, seen } = store(t, { shared });
    await made.load();
    made.visibility(true);
    t.mock.timers.tick(limit * 1000 - 1);
    assert.equal(seen.stops, 0);
    t.mock.timers.tick(1);
    assert.equal(seen.stops, 1);
  });
}

test('FR_UI_03 O3 a tab whose first load ends after it was put away opens no stream until seen', async (t) => {
  let release;
  const hub = { hang: new Promise((resolve) => { release = resolve; }) };
  const { made, seen, tick } = store(t, hub);
  made.visibility(true);
  const first = made.load();
  await tick(60_000);
  release();
  await first;
  assert.deepEqual([made.state.phase, seen.opens, seen.stops], ['ready', 1, 1]);
  made.visibility(false);
  assert.equal(seen.opens, 2);
});

test('FR_UI_03 O3 ARY108 a tab put away and seen again before its first load ends has a stream', async (t) => {
  let release;
  const hub = { hang: new Promise((resolve) => { release = resolve; }) };
  const { made, seen, tick } = store(t, hub);
  made.visibility(true);
  const first = made.load();
  await tick(60_000);
  made.visibility(false);
  release();
  await settle();
  await tick(100);
  await first;
  assert.deepEqual([made.state.phase, seen.opens, seen.stops], ['ready', 2, 1]);
});

test('FR_AUTH_02 O3 a tab put away for days still asks every half hour, so the session stays', async (t) => {
  const { made, seen, tick } = store(t);
  await made.load();
  made.visibility(true);
  const before = seen.asked;
  for (let hour = 0; hour < 48; hour++) await tick(30 * 60_000);
  assert.equal(seen.asked - before, 48);
});

test('FR_UI_03 Q_1 a tab seen again is reconnecting until new data arrives, when the network says nothing', async (t) => {
  const { made, seen, tick } = store(t);
  await made.load();
  made.visibility(true);
  for (let i = 0; i < 120; i++) await tick(1000);
  made.visibility(false);
  assert.equal(made.state.connection, 'live');
  await tick(1000);
  assert.equal(made.state.connection, 'stale');
  seen.stream.onFrame({ event: 'hello', data: '{}', id: '1' });
  await settle();
  assert.equal(made.state.connection, 'live');
});

test('FR_UI_03 Q_1 a tab seen again whose data arrives at once never says it is reconnecting', async (t) => {
  const { made, seen, tick } = store(t);
  await made.load();
  made.visibility(true);
  for (let i = 0; i < 120; i++) await tick(1000);
  made.visibility(false);
  await tick(200);
  seen.stream.onBeat();
  await tick(800);
  assert.equal(made.state.connection, 'live');
});

test('FR_UI_03 Q_1 a laptop that wakes to a silent network says it is reconnecting', async (t) => {
  const { made, tick } = store(t);
  await made.load();
  await tick(600_000);
  await tick(1000);
  assert.equal(made.state.connection, 'stale');
});

function changing(t) {
  let cookie = 'old', answer;
  const made = client(t, (url) => {
    if (url === '/api/v1/me/password') return new Promise((resolve, reject) => { answer = { resolve, reject }; });
    return cookie === 'new' ? new Response('{"items": []}') : problem(401, 'unauthenticated');
  });
  const change = made.made.request('POST', '/me/password', { current_password: 'a', new_password: 'b' });
  return { ...made, change, arrives: () => { cookie = 'new'; answer.resolve(new Response(null, { status: 204 })); }, fails: (with_) => answer.resolve(with_) };
}

test('FR_AUTH_03_3 S4 P2-1 a 401 while the password is being changed waits for the new cookie and asks again', async (t) => {
  const { made, seen, change, arrives } = changing(t);
  const read = made.get('/hosts');
  const stream = made.fetch('/api/v1/stream', { headers: {} });
  await settle();
  assert.equal(seen.expired, 0);
  arrives();
  await change;
  assert.deepEqual(plain(await read), { items: [] });
  assert.equal((await stream).status, 200);
  assert.equal(seen.expired, 0);
  assert.deepEqual(seen.requests.map((r) => r.url), ['/api/v1/me/password', '/api/v1/hosts', '/api/v1/stream', '/api/v1/hosts', '/api/v1/stream']);
});

test('FR_AUTH_03_3 S4 P2-1 a session that ended for another reason is still signed out', async (t) => {
  const { made, seen, change, fails } = changing(t);
  const read = failure(made.get('/hosts'));
  await settle();
  fails(problem(401, 'unauthenticated'));
  assert.equal((await failure(change)).code, 'unauthenticated');
  assert.equal((await read).code, 'unauthenticated');
  assert.equal(seen.expired, 1);
  assert.equal(seen.requests.filter((r) => r.url === '/api/v1/me/password').length, 1);
});

test('FR_AUTH_03_3 S4 P2-1 a wrong current password is asked once and signs nobody out', async (t) => {
  const { seen, change, fails } = changing(t);
  fails(problem(401, 'invalid_credentials'));
  assert.equal((await failure(change)).code, 'invalid_credentials');
  assert.deepEqual([seen.expired, seen.requests.length], [0, 1]);
});

test('FR_AUTH_03_3 S4 P2-1 a 401 with no password change around signs out at once and asks once', async (t) => {
  const { made, seen } = client(t, () => problem(401, 'unauthenticated'));
  await failure(made.get('/hosts'));
  assert.deepEqual([seen.expired, seen.requests.length], [1, 1]);
});
