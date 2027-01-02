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

function worker(t, hub) {
  const listeners = [];
  const context = vm.createContext({ fetch: (...ask) => hub.fetch(...ask), TextDecoder, AbortController, setTimeout, clearTimeout, Date: { now: () => Date.now() }, addEventListener: (_, listen) => listeners.push(listen) });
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

test('ARY126 FR_UI_03 two pages share a stream, both stay live, and signing out of one signs out both', async (t) => {
  const hub = fakeHub();
  const { open, urls } = browser(t, hub);
  const first = await open(), second = await open();
  await until(() => signedIn(first) && signedIn(second) && live(first) && live(second), 'both live');
  assert.deepEqual(urls, ['/js/stream-worker.js', '/js/stream-worker.js']);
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
  await until(() => refused === 1 && streams(hub) === 1, 'the stream again');
  assert.equal(app.run('STORE.state.phase'), 'ready');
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

test('ARY127 without a shared worker a hidden page lets its stream go after 5 s, not 60', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await until(() => signedIn(app) && live(app), 'live');
  Object.defineProperty(app.document, 'hidden', { value: true, configurable: true });
  app.document.dispatchEvent(new app.window.Event('visibilitychange'));
  await wait(4000);
  assert.equal(streams(hub), 1);
  await until(() => streams(hub) === 0, 'the stream let go', 2500);
});
