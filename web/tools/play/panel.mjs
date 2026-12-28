import { problem } from '../test/fakehub.mjs';
import { BANNERS, FLOW, SCREENS, STATES } from './states.mjs';
import { asTheHub, DAY, HOUR, MIN, ZONE_MS, emptyHub, enroll, history, lived, report, responses, tick, warnings } from './world.mjs';

const CONNECTIONS = { live: 'Live', loading: 'Loading', stale: 'Stale', polling: 'Polling', offline: 'Offline' };
const KEEP = ['state', 'step', 'conn', 'as', 'banner', 'later'];

export function readAddress(search, hash) {
  const q = new URLSearchParams(search);
  const at = { state: q.get('state'), step: q.get('step'), conn: CONNECTIONS[q.get('conn')] ? q.get('conn') : 'live', as: q.get('as'), banner: q.get('banner'), later: Number(q.get('later')) || 0, hash };
  if (!at.state && !at.step && !hash) at.step = FLOW[0].id;
  return at;
}

export function resume({ pathname, search, hash }, saved) {
  if (pathname === '/app.html' || !saved) return readAddress(search, hash);
  const url = new URL(saved, 'http://play.test');
  const at = readAddress(url.search, url.hash);
  if (entryOf(at.state)?.path === undefined) return at;
  return build(at, '').hub.signedIn ? { ...at, state: 'overview.mixed', hash: '#/overview' } : { ...at, state: 'login.start', hash: '' };
}

function writeAddress(at, search = '', hash = at.hash) {
  const q = new URLSearchParams(search);
  for (const key of KEEP) {
    if (at[key] && !(key === 'conn' && at[key] === 'live')) q.set(key, at[key]);
    else q.delete(key);
  }
  return `/app.html${q.size ? `?${q}` : ''}${hash}`;
}

export const SAVED = 'hw-play-at';

function holdAddress(win, at) {
  const { history, location, sessionStorage } = win;
  const remember = () => sessionStorage.setItem(SAVED, location.pathname + location.search + location.hash);
  for (const name of ['replaceState', 'pushState']) {
    const native = history[name].bind(history);
    history[name] = (state, title, url) => {
      const next = url === undefined || url === null ? null : new URL(url, location.href);
      native(state, title, next && next.pathname !== '/app.html' ? writeAddress(readAddress(location.search, '#'), next.search, next.hash) : url);
      remember();
    };
  }
  history.replaceState(history.state, '', writeAddress(at, location.search, location.hash));
  win.addEventListener('hashchange', remember);
}

const entryOf = (state) => {
  const [screen, id] = (state ?? '').split('.');
  return STATES[screen]?.[id];
};

export function build(at, origin) {
  const flowAt = FLOW.findIndex((s) => s.id === at.step);
  let hub, where;
  if (flowAt >= 0) {
    hub = Object.assign(emptyHub(), { needsSetup: true, signedIn: false, suggestedUrl: origin });
    FLOW.slice(0, flowAt).forEach((s) => s.finish(hub));
    where = FLOW[flowAt];
    where.prepare?.(hub);
  } else {
    hub = Object.assign(lived(), { suggestedUrl: origin });
    where = entryOf(at.state);
    where?.apply?.(hub, at.hash.split('/')[2]);
  }
  BANNERS[at.banner]?.apply(hub);
  asTheHub(hub);
  if (at.as) hub.role = at.as;
  history(hub);
  responses(hub);
  const { readStatus } = hub;
  hub.readStatus = () => ({ ...readStatus(), warnings: warnings(hub) });
  return { hub, entry: flowAt < 0 ? where : undefined, flowAt, path: where?.path ?? '/', hash: where?.path !== undefined ? where.hash : at.hash || where?.hash || '#/overview' };
}

const never = () => new Promise(() => {});

export function wire(world, at) {
  let mode = at.conn === 'loading' ? 'loading' : 'live';
  return {
    fetch(url, init) {
      const { pathname } = new URL(url, 'http://play.test');
      if (world.hub.calls.length > 200) world.hub.calls.splice(0, 100);
      if (mode === 'loading' && pathname !== '/api/v1/me' && pathname !== '/api/v1/setup/status') return never();
      if (mode === 'stale' || mode === 'polling' && pathname === '/api/v1/stream') return Promise.resolve(problem(503, 'busy'));
      return world.hub.fetch(url, init);
    },
    cut(conn) {
      mode = conn;
      world.hub.down = conn === 'offline';
      world.hub.cut();
    },
  };
}

function screenOf(win) {
  const doc = win.document;
  if (!doc.getElementById('gate').hidden) return { 'Set up': 'setup', 'Sign in': 'login', Invite: 'invite' }[doc.title.split(' · ')[0]] ?? 'link';
  if (doc.querySelector('#modal-scrim:not([hidden]):not([data-leave]) h2')?.textContent === 'Add host') return 'addhost';
  const [, route = 'overview', id] = win.location.hash.split('/');
  if (route === 'overview') return id ? 'host' : 'overview';
  if (route === 'settings') return STATES[id] ? id : 'settings';
  return STATES[route] ? route : 'overview';
}

function choose(at, state, hash) {
  const [screen, id] = state.split('.');
  const entry = STATES[screen][id];
  const keep = screen === 'host' && /^#\/overview\/./.test(hash);
  return { ...at, step: null, state, hash: entry.path === undefined ? (keep ? hash : entry.hash ?? '#/overview') : entry.hash };
}

const toStep = (at, i) => ({ ...at, step: FLOW[i].id, state: null, banner: null, as: null, conn: 'live', later: 0, hash: FLOW[i].hash });

const nextMorning = () => {
  const now = Date.now() + ZONE_MS;
  const eight = Math.floor(now / DAY) * DAY + 8 * HOUR;
  return (eight > now + HOUR ? eight : eight + DAY) - now;
};
const JUMPS = [['+5 min', () => 5 * MIN], ['+1 h', () => HOUR], ['Next morning', nextMorning]];

export function createClock(realms) {
  let offset = 0;
  const undo = [...new Set(realms)].map((realm) => {
    const real = realm.now;
    realm.now = () => real() + offset;
    return () => { realm.now = real; };
  });
  return { jump(ms) { offset += ms; }, get offset() { return offset; }, restore: () => undo.forEach((f) => f()) };
}

export function attach(win, { world, network, at: first, clock, go, tickMs = 5000 }) {
  const doc = win.document, { hub } = world;
  let at = { ...first }, flowAt = world.flowAt, painted = '', stopped = false;
  holdAddress(win, at);
  const timers = new Set();
  const later = (fn, ms) => {
    const id = win.setTimeout(() => { timers.delete(id); if (!stopped) fn(); }, ms);
    timers.add(id);
  };
  const address = () => writeAddress(at, win.location.search, win.location.hash);
  const save = () => win.history.replaceState(win.history.state, '', address());
  const travel = (next) => {
    go(writeAddress(next, win.location.search));
  };
  const jump = (ms) => {
    clock.jump(ms);
    if (!hub.down) tick(hub);
    painted = '';
  };

  const tab = doc.createElement('button');
  Object.assign(tab, { className: 'btn', type: 'button', textContent: 'Playground' });
  Object.assign(tab.dataset, { act: 'tunetab', arg: 'play' });
  tab.setAttribute('role', 'tab');
  doc.querySelector('.tw-tabs .seg').prepend(tab);
  const panel = doc.createElement('section');
  Object.assign(panel, { className: 'tw-sec play' });
  panel.dataset.tab = 'play';
  doc.querySelector('.tw-body').prepend(panel);
  const mark = doc.createElement('button');
  Object.assign(mark, { className: 'play-mark btn', type: 'button', textContent: 'Playground', title: 'Not a real hub. Everything here is made up.' });
  mark.dataset.act = 'tune';
  doc.body.append(mark);

  const { html, setHTML } = win;
  const press = (act, arg, label, on, more = '') => html`<button type="button" class="btn ${more}" data-play="${act}" data-arg="${arg}" aria-pressed="${on}">${label}</button>`;
  const label = (text, note = '') => html`<div class="tw-lbl">${text}<small>${note}</small></div>`;

  function flowHTML() {
    if (flowAt < 0) return html`${label('First run', 'setup to invite')}<div class="play-row">${press('start', '', 'Start over', false, 'ghost')}</div>`;
    const step = FLOW[flowAt];
    return html`${label('First run', `${flowAt + 1} of ${FLOW.length}`)}
      <p class="play-hint"><b>${step.title}.</b> ${step.hint}</p>
      <div class="play-row">
        ${flowAt > 0 ? press('step', flowAt - 1, 'Back', false, 'ghost') : ''}
        ${flowAt < FLOW.length - 1 ? press('step', flowAt + 1, 'Skip', false, 'ghost') : ''}
        ${step.path && !doc.getElementById('gate').textContent ? press('step', flowAt, 'Open the invite link', false, 'ghost primary') : ''}
        ${step.link ? html`<a class="ghost primary btn" href="${step.link}">Show me</a>` : ''}
        ${flowAt > 0 ? press('start', '', 'Start over', false, 'ghost') : ''}
      </div>`;
  }

  function paint() {
    const screen = screenOf(win), gated = !doc.getElementById('gate').hidden;
    const clockText = new Date(Date.now() + ZONE_MS).toUTCString().replace(/^(\w+), (\d+ \w+) \d+ (\d\d:\d\d).*/, '$1 $2, $3');
    const key = JSON.stringify([screen, at, flowAt, gated, clockText]);
    if (key === painted && panel.firstChild) return;
    painted = key;
    const focused = doc.activeElement?.closest?.('.play') && [doc.activeElement.dataset.play, doc.activeElement.dataset.arg];
    setHTML(panel, html`
      ${label(SCREENS[screen], 'this screen')}
      <div class="play-states" role="group" aria-label="${SCREENS[screen]} state">${Object.entries(STATES[screen]).map(([id, entry]) => press('state', `${screen}.${id}`, entry.label, at.state === `${screen}.${id}`, 'play-state'))}</div>
      ${flowHTML()}
      ${gated ? '' : html`${label('System banner')}<select class="m-inp" data-play="banner" aria-label="System banner"><option value="">None</option>${Object.entries(BANNERS).map(([id, b]) => html`<option value="${id}">${b.label}</option>`)}</select>
      ${label('Connection', at.conn === 'stale' ? 'turns offline after a minute' : '')}<div class="seg" role="group" aria-label="Connection">${Object.entries(CONNECTIONS).map(([id, name]) => press('conn', id, name, at.conn === id))}</div>
      ${label('View as')}<div class="seg" role="group" aria-label="View as">${[['admin', 'Admin'], ['viewer', 'Viewer']].map(([id, name]) => press('as', id, name, hub.role === id))}</div>`}
      ${label('Clock', `${clockText} WIB`)}<div class="seg" role="group" aria-label="Move the clock forward">${JUMPS.map(([name], i) => press('jump', i, name, false))}</div>
      <button type="button" class="ghost btn play-copy" data-play="copy" data-arg="">Copy link to this state</button>`);
    const select = panel.querySelector('select');
    if (select) select.value = at.banner ?? '';
    if (focused) [...panel.querySelectorAll('[data-play]')].find((b) => b.dataset.play === focused[0] && b.dataset.arg === focused[1])?.focus({ preventScroll: true });
  }

  const tune = doc.getElementById('tune');
  const size = doc.createElement('button');
  Object.assign(size, { type: 'button', className: 'tw-x btn play-size' });
  size.dataset.play = 'size';
  tune.querySelector('.tw-x').before(size);
  const resize = (tall) => {
    const label = tall ? 'Make the panel shorter' : 'Make the panel taller';
    tune.toggleAttribute('data-tall', tall);
    size.setAttribute('aria-label', label);
    size.title = label;
    setHTML(size, html`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${tall ? 'm7 4 5 5 5-5M7 20l5-5 5 5' : 'm7 9 5-5 5 5M7 15l5 5 5-5'}"/></svg>`);
  };
  resize(win.localStorage.getItem('hw-play-tall') === '1');

  const ACTIONS = {
    size: () => {
      const tall = !tune.hasAttribute('data-tall');
      win.localStorage.setItem('hw-play-tall', tall ? '1' : '0');
      resize(tall);
    },
    state: (value) => travel(choose(at, value, win.location.hash)),
    banner: (value) => travel({ ...at, banner: value || null, hash: win.location.hash }),
    conn: (value) => travel({ ...at, conn: value, hash: win.location.hash }),
    as: (value) => travel({ ...at, as: value, hash: win.location.hash }),
    step: (value) => travel(toStep(at, Number(value))),
    start: () => travel(toStep(at, 0)),
    jump: (value) => {
      const ms = JUMPS[value][1]();
      jump(ms);
      at.later += Math.round(ms / MIN);
      save();
      paint();
    },
    copy: () => win.copyText(win.location.href).then((copied) => win.toast(copied ? 'Link copied' : 'Could not copy. Copy the address bar.')),
  };
  const onPlay = (event) => {
    const target = event.target.closest?.('[data-play]');
    if (!target || event.type === 'change' !== (target.tagName === 'SELECT')) return;
    ACTIONS[target.dataset.play](target.tagName === 'SELECT' ? target.value : target.dataset.arg);
  };
  doc.addEventListener('click', onPlay);
  doc.addEventListener('change', onPlay);

  tab.click();

  const arrive = () => {
    const step = FLOW[flowAt];
    if (step?.arrive) later(() => step.arrive(hub), step.after);
  };
  function progress() {
    if (flowAt < 0 || !FLOW[flowAt].done(hub, win.location.hash)) return;
    flowAt += 1;
    at = { ...at, step: FLOW[flowAt].id };
    save();
    arrive();
  }
  hub.joined = () => win.sessionStorage.setItem(SAVED, writeAddress(toStep(at, FLOW.length - 1), win.location.search));

  const token = () => hub.tokens.findLast((t) => t.status === 'active' && !t.hosts.length);
  const copied = (event) => {
    if (!event.target.closest?.('#ah-copy, #ah-code') || at.state?.startsWith('addhost.')) return;
    const wanted = token();
    if (!wanted) return;
    later(() => {
      if (wanted.hosts.length) return;
      const made = enroll(hub, wanted);
      later(() => report(hub, wanted, made), 2500);
    }, 2500);
  };
  doc.addEventListener('click', copied);
  doc.addEventListener('copy', copied);

  const found = (selector) => new Promise((resolve, reject) => {
    const end = performance.now() + 8000;
    (function look() {
      const element = doc.querySelector(selector);
      if (element && !element.disabled) return resolve(element);
      if (stopped || performance.now() > end) return reject(new Error(`playground: no ${selector}`));
      win.setTimeout(look, 20);
    })();
  });
  const settled = () => found('.app:not([style*=hidden]) #view > :not(.sk-page), #gate:not([hidden]) .gate-card');

  async function perform() {
    for (const [kind, what, value] of world.entry?.then ?? []) {
      if (kind === 'do') what({ doc, hub, jump, enroll, report });
      else {
        const element = await found(what);
        if (kind === 'type') {
          element.value = value;
          element.dispatchEvent(new win.Event('input', { bubbles: true }));
        } else if (kind === 'click') element.click();
      }
    }
    if (['stale', 'polling', 'offline'].includes(at.conn)) {
      await settled();
      await new Promise((resolve) => later(resolve, 600));
      network.cut(at.conn);
      if (at.conn === 'polling') later(() => jump(61_000), 1500);
    }
  }

  const loop = (fn, ms) => later(() => { fn(); loop(fn, ms); }, ms);
  loop(() => { progress(); paint(); }, 250);
  if (tickMs && ['live', 'polling'].includes(at.conn)) loop(() => tick(hub), tickMs);
  win.addEventListener('hashchange', () => { at.hash = win.location.hash; save(); paint(); });
  win.addEventListener('popstate', () => {
    const to = readAddress(win.location.search, win.location.hash);
    if (KEEP.every((key) => (to[key] || null) === (at[key] || null))) return;
    if (to.step && at.step) win.dispatchEvent(new win.Event('hashchange'));
    else go(win.location.pathname + win.location.search + win.location.hash);
  });
  arrive();
  paint();
  if (at.later) jump(at.later * MIN);
  doc.querySelector('.tw-body').scrollTop = Number(win.sessionStorage.getItem('hw-play-scroll'));
  win.addEventListener('pagehide', () => win.sessionStorage.setItem('hw-play-scroll', doc.querySelector('.tw-body').scrollTop));
  const ready = perform();
  return {
    ready,
    paint,
    progress,
    stop() {
      stopped = true;
      timers.forEach((id) => win.clearTimeout(id));
    },
  };
}
