import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const SOURCES = ['adapters', 'client', 'html', 'store', 'stream'].map((file) => new vm.Script(readFileSync(path.join(import.meta.dirname, `../../static/js/api/${file}.js`), 'utf8')));
const SEEDS = process.env.ORDER_SEED ? [Number(process.env.ORDER_SEED)] : Array.from({ length: 500 }, (_, seed) => seed);
const drained = () => new Promise(setImmediate);

function random(seed) {
  let state = seed * 2654435761 + 1;
  const next = () => {
    state = (state + 0x6d2b79f5) | 0;
    let mixed = Math.imul(state ^ (state >>> 15), 1 | state);
    mixed = (mixed + Math.imul(mixed ^ (mixed >>> 7), 61 | mixed)) ^ mixed;
    return ((mixed ^ (mixed >>> 14)) >>> 0) / 4294967296;
  };
  return { chance: (share) => next() < share, below: (n) => Math.floor(next() * n), pick: (list) => list[Math.floor(next() * list.length)] };
}

function hubOf(dice, slowest) {
  const hub = { failing: false, silent: false, marks: { hub: 1, settings: 1, mutes: 1, screen: 1 }, hosts: new Map([['h1', 'ok'], ['h2', 'ok']]), open: 0, events: [], ring: [], lastId: 100, forgotten: 100,
    sessions: new Map([['s1', 'ann']]), cookie: 's1', streams: new Set(), asked: {}, changedAt: 0, most: 0 };
  let made = 2;
  const later = (ms) => new Promise((done) => setTimeout(done, ms));
  const frame = (id, event, data) => `id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
  const answers = (url) => {
    const page = (items) => ({ items, next_cursor: null });
    if (url === '/hub/status') return { version: '1', now: new Date().toISOString(), mark: hub.marks.hub };
    if (url === '/hub/settings') return { mark: hub.marks.settings };
    if (url.startsWith('/hosts')) return page([...hub.hosts].map(([id, status]) => ({ id, status, group: { id: 'grp_1', name: 'Production' }, presence: { state: 'online' } })));
    if (url.startsWith('/events')) return page(hub.events.slice(-6).map((id) => ({ id })));
    if (url === '/incidents/summary') return { open: hub.open, ack: 0 };
    if (url.startsWith('/incidents')) return page(Array.from({ length: hub.open }, (_, id) => ({ id })));
    if (url.startsWith('/silences')) return page([{ mark: hub.marks.mutes }]);
    if (url === '/screen') return { mark: hub.marks.screen };
    return page([]);
  };
  const problem = (status, code) => new Response(JSON.stringify({ code, request_id: 'req' }), { status });
  hub.page = () => {
    const page = { gone: false };
    page.fetch = async (url, { method = 'GET', headers = {}, signal, body }) => {
      const route = url.slice('/api/v1'.length), sid = hub.cookie;
      if (page.gone) return new Promise(() => {});
      hub.asked[route] = (hub.asked[route] ?? 0) + 1;
      const cut = new Promise((_, refuse) => signal?.addEventListener('abort', () => refuse(new Error('aborted'))));
      cut.catch(() => {});
      const wait = (ms) => Promise.race([later(ms), cut]);
      await wait(dice.below(slowest));
      if (route === '/auth/login') hub.signIn(JSON.parse(body).email);
      const who = hub.sessions.get(sid), failing = hub.failing;
      let answer;
      if (route === '/auth/login') answer = Response.json({ csrf_token: 't' });
      else if (route === '/setup/status') answer = Response.json({ needs_setup: false });
      else if (failing) answer = problem(500, 'internal');
      else if (!who) answer = problem(401, 'unauthenticated');
      else if (route === '/auth/logout') {
        hub.signOut();
        answer = new Response(null, { status: 204 });
      } else if (route === '/me') answer = Response.json({ user: { id: who, role: 'admin' }, permissions: { can_write: true } });
      else if (route === '/stream') return hub.connect(sid, headers['Last-Event-ID'], signal, wait);
      else answer = Response.json(answers(route));
      await wait(dice.below(slowest));
      return answer;
    };
    return page;
  };
  hub.connect = async (sid, from, signal, wait) => {
    const waiting = [];
    let wake = () => {}, over = false;
    const mute = hub.silent;
    const stream = {
      sid,
      say(text) {
        if (mute) return;
        waiting.push(text);
        wake();
      },
      end() {
        over = true;
        hub.streams.delete(stream);
        wake();
      },
    };
    const known = !from || Number(from) >= hub.forgotten;
    if (signal.aborted) throw new Error('aborted');
    stream.say('retry: 1000\n\n' + frame(from && known ? from : hub.lastId, 'hello', {}) + (known ? '' : frame(hub.lastId, 'resync', { reason: 'gap' }))
      + (from && known ? hub.ring.filter(([id]) => id > Number(from)).map((one) => frame(...one)).join('') : ''));
    hub.streams.add(stream);
    hub.changedAt = mute ? Infinity : Date.now();
    hub.most = Math.max(hub.most, hub.streams.size);
    signal.addEventListener('abort', stream.end);
    await wait(dice.below(slowest));
    const read = async () => {
      while (!waiting.length && !over) await new Promise((done) => { wake = done; });
      if (signal.aborted) throw new Error('aborted');
      return waiting.length ? { done: false, value: new TextEncoder().encode(waiting.shift()) } : { done: true };
    };
    return { ok: true, status: 200, headers: new Headers(), body: { getReader: () => ({ read }) } };
  };
  hub.tell = (event, data) => {
    const one = [++hub.lastId, event, data];
    hub.ring.push(one);
    hub.changedAt = Math.max(hub.changedAt, Date.now());
    for (const stream of hub.streams) stream.say(frame(...one));
  };
  hub.change = () => {
    const kind = dice.below(7), id = dice.pick([...hub.hosts.keys()]);
    if (kind === 0 && id) {
      hub.hosts.set(id, dice.pick(['ok', 'warn', 'crit'].filter((status) => status !== hub.hosts.get(id))));
      hub.events.push(hub.lastId);
      hub.tell('host.updated', { host_id: id, status: hub.hosts.get(id), presence_state: 'online' });
    } else if (kind === 1) {
      hub.hosts.set(`h${++made}`, 'ok');
      hub.marks.hub++;
      hub.events.push(hub.lastId);
      hub.tell('host.created', { host_id: `h${made}` });
    } else if (kind === 2 && id) {
      hub.hosts.delete(id);
      hub.tell('host.deleted', { host_id: id });
    } else if (kind === 3) {
      hub.open++;
      hub.marks.hub++;
      hub.events.push(hub.lastId);
      hub.tell('incident.changed', { change: 'opened' });
    } else if (kind === 4) {
      hub.marks.hub++;
      hub.marks.settings++;
      hub.tell('hub.status_changed', {});
    } else if (kind === 5) {
      hub.marks.hub++;
      hub.marks.mutes++;
      hub.tell('rule.state_changed', {});
    } else {
      hub.marks.screen++;
      hub.tell('check.updated', { check_id: 'c1' });
    }
  };
  hub.forget = () => {
    hub.forgotten = ++hub.lastId;
    hub.ring = [];
  };
  hub.beat = () => hub.streams.forEach((stream) => stream.say(':keepalive\n\n'));
  hub.cut = () => [...hub.streams].forEach((stream) => stream.end());
  hub.signOut = () => {
    hub.sessions.delete(hub.cookie);
    for (const stream of [...hub.streams]) {
      if (hub.sessions.has(stream.sid)) continue;
      stream.say(frame(hub.lastId, 'bye', {}));
      stream.end();
    }
  };
  hub.signIn = (who) => {
    hub.cookie = `s${++made}`;
    hub.sessions.set(hub.cookie, who);
    hub.changedAt = Math.max(hub.changedAt, Date.now());
  };
  hub.truth = () => ({ me: hub.sessions.get(hub.cookie), hub: hub.marks.hub, settings: hub.marks.settings, hosts: Object.fromEntries([...hub.hosts].sort()), events: hub.events.slice(-6), open: [hub.open, hub.open], screen: hub.marks.screen, mutes: hub.marks.mutes });
  return hub;
}

const shownBy = ({ me, hub, settings, hosts, events, incidents, screen, mutes }) => structuredClone({
  me: me?.user.id, hub: hub?.mark, settings: settings?.mark, hosts: Object.fromEntries([...hosts].map(([id, host]) => [id, host.status]).sort()),
  events: events.map((event) => event.id), open: [incidents?.counts.open, incidents?.items.length], screen: screen?.data?.mark, mutes: mutes?.silences[0]?.mark });

async function play(t, seed) {
  t.mock.timers.reset();
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1_000_000 });
  const dice = random(seed), hub = hubOf(dice, dice.pick([20, 150, 600, 1500])), quiet = dice.chance(0.3), log = [];
  let store, page, hidden = false, tickAt = Date.now() + 1000, reloads = 0, ticks = 0;
  const look = () => store.show(store.state.phase === 'signedOut' ? null : { key: 'screen', stale: (name) => name === 'check.updated', load: (get) => get('/screen') });
  const open = () => {
    const context = vm.createContext({ Date, Response, TextDecoder, AbortController, Intl, setTimeout, clearTimeout, queueMicrotask });
    SOURCES.forEach((source) => source.runInContext(context));
    const mine = page = hub.page();
    const client = vm.runInContext('createClient', context)({ fetch: mine.fetch, onUnauthenticated: () => store.signedOut() });
    store = vm.runInContext('createStore', context)({
      client,
      onChange: () => mine.gone || look(),
      reload() {
        if (mine.gone) return;
        mine.gone = true;
        reloads++;
        log.push(`${Date.now()} reload`);
        store.stream.stop();
        queueMicrotask(open);
      },
      connect: (handlers) => vm.runInContext('createStream', context)({ fetch: client.fetch, onUnauthenticated: client.expire, ...handlers }),
    });
    look();
    if (hidden) store.visibility(true);
    store.load();
  };
  const pass = async (ms) => {
    for (const until = Date.now() + ms; Date.now() < until;) {
      const step = Math.min(until - Date.now(), 20 + dice.below(60));
      t.mock.timers.tick(step);
      await drained();
      if (Date.now() < tickAt) continue;
      tickAt = Date.now() + 1000;
      if (++ticks % 15 === 0) hub.beat();
      store.tick();
      await drained();
    }
  };
  const does = {
    change: () => quiet || hub.change(),
    burst: () => { for (let i = 0; !quiet && i < 3; i++) hub.change(); },
    cut: hub.cut,
    forget: hub.forget,
    fail: () => { hub.failing = !hub.failing; },
    silent: () => { hub.silent = !hub.silent; },
    hide: () => store.visibility(hidden = !hidden),
    away: async () => {
      store.visibility(hidden = true);
      await pass(61_000);
    },
    another: () => {
      hub.signOut();
      hub.signIn(dice.pick(['ann', 'bob']));
    },
    logout: () => void store.client.logout().catch(() => {}),
    login: () => store.state.phase === 'signedOut' && void store.login('bob', 'x').catch(() => {}),
    retry: () => void store.retry(),
  };
  const often = ['change', 'change', 'change', 'burst', 'burst', 'cut', 'hide', 'login', 'login', ...Object.keys(does)];
  open();
  await drained();
  for (let i = 4 + dice.below(12); i--;) {
    await pass(dice.pick([0, 10, 50, 100, 300, 1000, 4000]));
    const name = dice.pick(often);
    log.push(`${Date.now()} ${store.state.phase} ${name}`);
    await does[name]();
    await drained();
  }
  hub.failing = hub.silent = false;
  if (hidden) store.visibility(hidden = false);
  hub.changedAt = Math.max(hub.changedAt, Date.now());
  const told = (what) => `seed ${seed}: ${what}\n${log.join('\n')}`;
  for (let second = 0; second < 90; second++) {
    await pass(1000);
    if (!hub.sessions.has(hub.cookie) && store.state.phase !== 'signedOut') continue;
    if (store.state.phase === 'signedOut') void store.login('bob', 'x').catch(() => {});
    if (store.state.connection !== 'live' || Date.now() - hub.changedAt < 25_000) continue;
    assert.deepEqual(shownBy(store.state), hub.truth(), told(`old data under "live", second ${second}`));
  }
  assert.deepEqual([store.state.phase, store.state.connection, hub.streams.size], ['ready', 'live', 1], told('the end'));
  assert.deepEqual(shownBy(store.state), hub.truth(), told('the end'));
  assert.ok(hub.most <= 1, told(`${hub.most} streams at once`));
  if (quiet) assert.ok(hub.asked['/hub/status'] <= hub.asked['/me'], told(`the data was read ${hub.asked['/hub/status']} times for ${hub.asked['/me']} rounds`));
  return { reloads, streams: hub.asked['/stream'], quiet };
}

test('FR_HUB_07 FR_UI_03 ARY108 whatever order the page, the stream and the person come in, it ends live on one stream with what the hub has', async (t) => {
  const wrong = [];
  for (const seed of SEEDS) await play(t, seed).catch((error) => wrong.push(process.env.ORDER_SEED ? error : error.message.split('\n')[0]));
  assert.deepEqual(wrong, []);
});
