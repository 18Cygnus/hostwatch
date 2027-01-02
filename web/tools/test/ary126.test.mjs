import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import { boot, release, until } from './harness.mjs';
import { fakeHub, host, problem } from './fakehub.mjs';
import { read } from '../bundle.mjs';

const wait = (ms) => new Promise((done) => setTimeout(done, ms));
const signedIn = (app) => app.run('STORE.state.phase') === 'ready';
const live = (app) => app.run('STORE.state.connection') === 'live';
const streams = (hub) => hub.streams.filter((one) => one.open).length;
const asked = (hub) => hub.calls.filter((call) => call.key === 'GET /api/v1/stream').length;

function worker(t, hub, clock = { ahead: 0 }) {
  const listeners = [];
  const context = vm.createContext({ fetch: (...ask) => hub.fetch(...ask), TextDecoder, AbortController, setTimeout, clearTimeout, Date: { now: () => Date.now() + clock.ahead }, addEventListener: (_, listen) => listeners.push(listen) });
  context.importScripts = (url) => vm.runInContext(read(`static${url}`), context);
  vm.runInContext(read('static/js/stream-worker.js'), context);
  const ports = [];
  const connect = () => {
    let closed = false;
    const page = { onmessage: null, postMessage: (data) => { if (!closed) queueMicrotask(() => inside.onmessage({ data })); } };
    const inside = { onmessage: null, postMessage: (data) => queueMicrotask(() => !closed && page.onmessage?.({ data: structuredClone(data) })) };
    listeners.forEach((listen) => listen({ ports: [inside] }));
    ports.push(page);
    return { port: page, close: () => { closed = true; } };
  };
  t.after(() => ports.forEach((port) => port.postMessage('stop')));
  return connect;
}

function browser(t, hub) {
  const connect = worker(t, hub);
  const urls = [];
  const SharedWorker = class {
    constructor(url) {
      urls.push(url);
      this.port = connect().port;
    }
  };
  return { urls, open: () => release(t, hub, { globals: { SharedWorker } }) };
}

function tab(connect, name, heard) {
  const { port, close } = connect();
  port.onmessage = ({ data }) => heard.push([name, data.type === 'frame' ? data.frame.event : data.type]);
  return { say: (what) => port.postMessage(what), close };
}

const of = (heard, name) => heard.filter(([who, what]) => who === name && what !== 'beat').map(([, what]) => what);

test('ARY126 FR_HUB_07 one stream serves every page of a browser, and one that joins later is greeted', async (t) => {
  const hub = fakeHub();
  const connect = worker(t, hub);
  const heard = [];
  const first = tab(connect, 'a', heard), second = tab(connect, 'b', heard);
  first.say('open');
  second.say('open');
  await until(() => of(heard, 'b').includes('hello'), 'the greeting');
  assert.equal(asked(hub), 1);
  const third = tab(connect, 'c', heard);
  third.say('open');
  await until(() => of(heard, 'c').includes('hello'), 'the late greeting');
  assert.equal(asked(hub), 1);
  assert.deepEqual(of(heard, 'a'), ['hello']);
  hub.push('host.deleted', { host_id: 'hst_web-1' });
  await until(() => ['a', 'b', 'c'].every((name) => of(heard, name).includes('host.deleted')), 'the event on every page');
});

test('ARY126 the stream stays while one page wants it, also when the first page is closed', async (t) => {
  const hub = fakeHub();
  const connect = worker(t, hub);
  const heard = [];
  const first = tab(connect, 'a', heard), second = tab(connect, 'b', heard);
  first.say('open');
  second.say('open');
  await until(() => of(heard, 'b').includes('hello'), 'the greeting');
  first.say('stop');
  first.close();
  await wait(20);
  assert.equal(streams(hub), 1);
  hub.push('host.deleted', { host_id: 'hst_web-1' });
  await until(() => of(heard, 'b').includes('host.deleted'), 'the event');
  second.say('stop');
  await until(() => streams(hub) === 0, 'no stream left');
  second.say('open');
  await until(() => streams(hub) === 1, 'a new stream');
  assert.equal(hub.streams.at(-1).headers['Last-Event-ID'], '101');
});

test('ARY126 after a bye every page asks to reconnect and one stream is opened, and a 401 is told to each', async (t) => {
  const hub = fakeHub();
  const connect = worker(t, hub);
  const heard = [];
  const first = tab(connect, 'a', heard), second = tab(connect, 'b', heard);
  first.say('open');
  second.say('open');
  await until(() => of(heard, 'b').includes('hello'), 'the greeting');
  hub.push('bye', {});
  await until(() => of(heard, 'b').includes('bye'), 'the bye');
  first.say('open');
  second.say('open');
  await until(() => of(heard, 'a').filter((what) => what === 'hello').length === 2, 'the second greeting');
  await wait(50);
  assert.equal(asked(hub), 2);
  hub.signedIn = false;
  hub.push('bye', {});
  await until(() => of(heard, 'a').includes('unauthenticated') && of(heard, 'b').includes('unauthenticated'), 'both told');
  hub.signedIn = true;
  first.say('wake');
  await until(() => asked(hub) === 4 && streams(hub) === 1, 'a stream after signing in');
});

test('ARY126 when the hub goes away every page hears it, and one stream comes back', async (t) => {
  const hub = fakeHub();
  const connect = worker(t, hub);
  const heard = [];
  const first = tab(connect, 'a', heard), second = tab(connect, 'b', heard);
  first.say('open');
  second.say('open');
  await until(() => of(heard, 'b').includes('hello'), 'the greeting');
  hub.cut();
  await until(() => of(heard, 'a').includes('down') && of(heard, 'b').includes('down'), 'both hear it');
  first.say('wake');
  await until(() => asked(hub) === 2 && streams(hub) === 1, 'the stream again');
});

test('ARY126 a page that joins is greeted only by a stream that is open and heard, and wakes a quiet one', async (t) => {
  const hub = fakeHub(), clock = { ahead: 0 };
  const connect = worker(t, hub, clock);
  const heard = [];
  const first = tab(connect, 'a', heard);
  first.say('open');
  await until(() => of(heard, 'a').includes('hello'), 'the greeting');
  const late = tab(connect, 'b', heard);
  late.say('open');
  await until(() => of(heard, 'b').includes('hello'), 'the late greeting');
  assert.ok(heard.some(([name, what]) => name === 'b' && what === 'beat'), 'a joining page hears that the stream is alive');
  first.say('wake');
  await wait(30);
  assert.equal(of(heard, 'a').filter((what) => what === 'hello').length, 1, 'waking a healthy stream reads nothing again');
  hub.cut();
  await until(() => of(heard, 'a').includes('down'), 'the cut');
  tab(connect, 'c', heard).say('open');
  await until(() => streams(hub) === 1, 'a joining page does not wait for the retry', 500);
  hub.routes['GET /api/v1/stream'] = () => new Promise(() => {});
  hub.cut();
  await until(() => of(heard, 'a').filter((what) => what === 'down').length === 2, 'the second cut');
  await until(() => asked(hub) === 3, 'the retry being opened', 3000);
  tab(connect, 'd', heard).say('open');
  await wait(30);
  assert.deepEqual([of(heard, 'd'), asked(hub)], [[], 3]);
  clock.ahead = 21000;
  tab(connect, 'e', heard).say('open');
  await until(() => asked(hub) === 4, 'a stream quiet for 20 s is opened again for a new page');
  clock.ahead += 46000;
  first.say('wake');
  await until(() => asked(hub) === 5, 'a woken page opens a stream quiet for 45 s');
});

test('ARY126 a page that left hears nothing, leaves when hidden for good and comes back from the back button', async (t) => {
  const said = [], listeners = {}, heard = [];
  let shared;
  const context = vm.createContext({
    setTimeout: () => 0,
    clearTimeout: () => {},
    addEventListener: (type, listen) => { listeners[type] = listen; },
    SharedWorker: class { constructor() { shared = this; this.port = { postMessage: (data) => said.push(data) }; } },
  });
  vm.runInContext(read('static/js/api/stream.js'), context);
  const handlers = { onFrame: () => heard.push('frame'), onBeat: () => heard.push('beat'), onDown: () => heard.push('down') };
  const stream = context.createSharedStream('/worker.js', handlers, () => heard.push('refused'));
  const tell = (type) => shared.port.onmessage({ data: { type, retryAt: 7, attempt: 2, frame: {} } });
  stream.wake();
  listeners.pageshow({ persisted: true });
  assert.deepEqual(said, []);
  await stream.open();
  for (const type of ['frame', 'beat', 'down', 'unauthenticated']) tell(type);
  assert.deepEqual(heard, ['frame', 'beat', 'down', 'down', 'refused']);
  assert.deepEqual([stream.retryAt, stream.attempt], [7, 2]);
  stream.wake();
  listeners.pagehide();
  listeners.pageshow({ persisted: false });
  listeners.pageshow({ persisted: true });
  stream.stop();
  stream.wake();
  assert.deepEqual(said, ['open', 'wake', 'ping', 'stop', 'open', 'ping', 'stop']);
  tell('down');
  assert.equal(heard.length, 5);
});

test('ARY126 FR_UI_03 a page asks a quiet worker, stays with one that answers and leaves one that does not', async () => {
  const said = [], heard = [], timers = new Map();
  let shared, asked = 0;
  const context = vm.createContext({
    AbortController,
    fetch: () => new Promise(() => {}),
    setTimeout: (run, ms) => { timers.set(timers.size + 1, { run, ms }); return timers.size; },
    clearTimeout: (id) => { if (timers.has(id)) timers.get(id).run = null; },
    addEventListener: () => {},
    SharedWorker: class { constructor() { shared = this; this.port = { postMessage: (data) => said.push(data) }; } },
  });
  vm.runInContext(read('static/js/api/stream.js'), context);
  const stream = context.createSharedStream('/worker.js', { fetch: () => { asked++; return new Promise(() => {}); }, onFrame: () => heard.push('frame'), onBeat: () => heard.push('beat'), onDown: () => heard.push('down') }, () => {});
  const tell = (type) => shared.port.onmessage({ data: { type, retryAt: 0, attempt: 0 } });
  const pass = () => {
    const due = [...timers.values()].filter((timer) => timer.run);
    assert.equal(due.length, 1);
    const [{ run, ms }] = due;
    due[0].run = null;
    run();
    return ms;
  };
  await stream.open();
  tell('beat');
  assert.equal(pass(), 20000);
  tell('pong');
  assert.equal(pass(), 20000);
  assert.deepEqual([said, heard, asked], [['open', 'ping', 'ping'], ['beat'], 0]);
  assert.equal(stream.shared, true);
  assert.equal(pass(), 5000);
  assert.equal(stream.shared, false);
  assert.deepEqual([said.at(-1), heard, asked], ['stop', ['beat', 'down'], 1]);
  tell('beat');
  shared.onerror();
  assert.deepEqual([heard, asked], [['beat', 'down'], 1]);
  stream.stop();
});

test('ARY126 the worker answers the page that asks, and no other', async (t) => {
  const connect = worker(t, fakeHub());
  const heard = [];
  const first = tab(connect, 'a', heard), second = tab(connect, 'b', heard);
  first.say('open');
  second.say('open');
  await until(() => of(heard, 'b').includes('hello'), 'the greeting');
  second.say('ping');
  await until(() => of(heard, 'b').includes('pong'), 'the answer');
  assert.deepEqual(of(heard, 'a'), ['hello']);
});

test('ARY126 a page whose shared worker does not load keeps a stream of its own', async (t) => {
  const hub = fakeHub();
  let shared;
  const app = await release(t, hub, { globals: { SharedWorker: class { constructor() { shared = this; this.port = { postMessage: () => {} }; } } } });
  await until(() => signedIn(app), 'signed in');
  assert.equal(asked(hub), 0);
  shared.onerror();
  await until(() => streams(hub) === 1 && live(app), 'its own stream');
});

test('ARY127 reads refused or given up are told apart from reads answered', async (t) => {
  let now = 1000, answer;
  const context = vm.createContext({ AbortController, setTimeout, clearTimeout, Date: { now: () => now } });
  vm.runInContext(read('static/js/api/client.js'), context);
  const client = vm.runInContext('createClient', context)({ fetch: (url, init) => answer(init), onUnauthenticated: () => {} });
  const status = (code) => async () => new Response('{}', { status: code });
  const silent = (init) => new Promise((_, fail) => init.signal.addEventListener('abort', () => fail(new Error('aborted'))));
  for (const code of [429, 502, 503]) {
    answer = status(code);
    await client.get('/hosts').catch(() => {});
    now += 1000;
    assert.equal(client.unansweredSince, 1000, `${code} is no answer`);
  }
  answer = status(404);
  await client.get('/hosts').catch(() => {});
  assert.equal(client.unansweredSince, 0);
  answer = async () => { throw new Error('no network'); };
  await client.get('/hosts').catch(() => {});
  assert.equal(client.unansweredSince, now);
  answer = status(200);
  await client.get('/hosts');
  answer = silent;
  const left = new AbortController();
  const given = client.get('/series', left.signal).catch(() => {});
  left.abort();
  await given;
  assert.equal(client.unansweredSince, 0, 'a read the page gave up on says nothing about the hub');
});

test('ARY126 FR_UI_03 every page says so when the shared stream is lost', async (t) => {
  const hub = fakeHub();
  const { open } = browser(t, hub);
  const app = await open();
  await until(() => signedIn(app) && live(app), 'live');
  hub.routes['GET /api/v1/stream'] = () => problem(429, 'rate_limited');
  hub.cut();
  await until(() => !live(app), 'not live', 6000);
});

test('ARY126 FR_UI_03 two pages share a stream, both stay live, and signing out of one signs out both', async (t) => {
  const hub = fakeHub();
  const { open, urls } = browser(t, hub);
  const first = await open(), second = await open();
  await until(() => signedIn(first) && signedIn(second) && live(first) && live(second), 'both live');
  assert.match(urls[0], /^\/js\/stream-worker\.js\?[0-9a-f]{16}$/);
  assert.deepEqual(urls, [urls[0], urls[0]]);
  assert.equal(streams(hub), 1);
  hub.hosts.push(host('db-9'));
  hub.push('host.created', { host_id: 'hst_db-9', name: 'db-9', status: 'ok' });
  await until(() => first.view().includes('db-9') && second.view().includes('db-9'), 'the new host on both');
  hub.signedIn = false;
  hub.push('bye', {});
  await until(() => first.run('STORE.state.phase') === 'signedOut' && second.run('STORE.state.phase') === 'signedOut', 'both signed out');
  assert.equal(streams(hub), 0);
});

test('ARY126 a 401 on the shared stream signs nobody out while the session still answers', async (t) => {
  const hub = fakeHub();
  const { open } = browser(t, hub);
  const app = await open();
  await until(() => signedIn(app) && live(app), 'live');
  let refused = 0;
  hub.routes['GET /api/v1/stream'] = () => {
    delete hub.routes['GET /api/v1/stream'];
    refused++;
    return problem(401, 'unauthenticated');
  };
  hub.push('bye', {});
  let unread = 0;
  hub.routes['GET /api/v1/me'] = () => {
    delete hub.routes['GET /api/v1/me'];
    unread++;
    return problem(503, 'unavailable');
  };
  await until(() => refused === 1 && unread === 1 && streams(hub) === 1, 'the stream again');
  assert.equal(app.run('STORE.state.phase'), 'ready');
});

test('ARY126 FR_UI_03 a shared stream that is held is not shown as live', async (t) => {
  const hub = fakeHub();
  const { open } = browser(t, hub);
  hub.routes['GET /api/v1/stream'] = () => new Promise(() => {});
  const app = await open();
  await until(() => signedIn(app) && app.run('STORE.state.connection') === 'stale', 'stale');
});

test('ARY127 FR_UI_03 a page whose reads are not answered stops saying live, and says it again once they are', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await until(() => signedIn(app) && live(app), 'live');
  const answers = [];
  const held = () => new Promise((done) => answers.push(done));
  for (const path of ['/api/v1/silences', '/api/v1/maintenance-windows']) hub.routes[`GET ${path}`] = held;
  app.run('STORE.readMutes()');
  await until(() => answers.length === 2, 'the reads');
  assert.equal(app.run('STORE.state.connection'), 'live');
  app.run('Date.now = ((now) => () => now() + 11000)(Date.now); STORE.tick()');
  assert.equal(app.run('STORE.state.connection'), 'stale');
  await until(() => app.document.getElementById('dstate').classList.contains('stale'), 'the banner', 2000);
  hub.routes = {};
  app.run('STORE.readMutes()');
  await until(() => app.run('STORE.state.connection') === 'live', 'live again');
});

for (const [how, broken] of [['without a shared worker', false], ['whose shared worker failed', true]]) test(`ARY127 a page ${how} lets its stream go 5 s after it is hidden, not 60`, async (t) => {
  const hub = fakeHub();
  const SharedWorker = class { constructor() { this.port = { postMessage: () => {} }; setTimeout(() => this.onerror()); } };
  const app = await release(t, hub, broken ? { globals: { SharedWorker } } : {});
  await until(() => signedIn(app) && live(app), 'live');
  Object.defineProperty(app.document, 'hidden', { value: true, configurable: true });
  app.document.dispatchEvent(new app.window.Event('visibilitychange'));
  await wait(4000);
  assert.equal(streams(hub), 1);
  await until(() => streams(hub) === 0, 'the stream let go', 2500);
});
