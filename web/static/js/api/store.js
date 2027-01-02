/** @typedef {import('../../../tools/api').components['schemas']['Host']} StoredHost */
/** @typedef {import('../../../tools/api').components['schemas']['Me']} StoredMe */
/** @typedef {import('../../../tools/api').components['schemas']['HubStatus']} HubStatus */
/** @typedef {import('../../../tools/api').components['schemas']['HubSettings']} HubSettings */

const GRACE_MS = 3000;
const OFFLINE_AFTER_MS = 60000;
const POLL_MS = 5000;
const RENEW_MS = 30 * 60000;
const REPAINT_MS = 10000;
const GATHER_MS = 200;
const HIDDEN_MS = 5000;
const HIDDEN_SHARED_MS = 60000;
const UNANSWERED_MS = 10000;
const SILENCE_MS = 1000;
const HELLO_MS = 100;
const CROWDED_MS = 500;
const SEEN_MAX = 20;
const MUTES_MS = 15000;
const DRIFT_MS = 60000;

const EVERYTHING = ['me', 'hub', 'settings', 'hosts', 'events', 'incidents'];
/** @type {Record<string, string[]>} */
const CHANGED_BY = {
  'host.created': ['hub', 'hosts', 'events'],
  'hub.status_changed': ['me', 'hub', 'settings'],
  'incident.changed': ['hub', 'hosts', 'events', 'incidents'],
  'rule.state_changed': ['hub'],
};

/** @typedef {{key: string, keep?: string, own?: string[], everyMs?: number, gapMs?: number, stale?: (event: string, body: any) => boolean | string[] | undefined, load: (get: (path: string) => Promise<any>, had: any, due: Set<string>) => Promise<unknown>}} ScreenData */

/** @param {any} part */
const subjectOf = (part) => part?.id ?? part?.key ?? part?.base;
/** @param {unknown} error */
const asApiError = (error) => error instanceof ApiError ? error : new ApiError('bad_response', 'The hub did not answer properly.', {status: 200});

/** @param {{reachable: boolean, downSince: number | null, freshAt: number, intervalMs: number, now: number}} at @returns {'live' | 'stale' | 'offline'} */
function connectionState({reachable, downSince, freshAt, intervalMs, now}) {
  if (downSince === null) return 'live';
  if (!reachable && now - downSince >= GRACE_MS) return 'offline';
  const aged = now - freshAt > 2 * intervalMs;
  if (now - downSince >= OFFLINE_AFTER_MS) return aged ? 'offline' : 'live';
  return aged || now - downSince >= GRACE_MS ? 'stale' : 'live';
}

/** @param {{client: ReturnType<typeof createClient>, connect: (handlers: {onFrame: (frame: Frame) => void, onBeat: () => void, onDown: () => void}) => ReturnType<typeof createStream>, onChange: () => void, reload: (now?: boolean) => void}} deps */
function createStore({client, connect, onChange, reload}) {
  const state = {
    /** @type {import('../../../tools/api').components['schemas']['SetupStatus'] | null} */
    setup: null,
    answered: false,
    /** @type {'loading' | 'ready' | 'failed' | 'signedOut' | 'needsSetup'} */
    phase: 'loading',
    /** @type {'loading' | 'live' | 'polling' | 'stale' | 'offline'} */
    connection: 'loading',
    /** @type {StoredMe | null} */
    me: null,
    /** @type {HubStatus | null} */
    hub: null,
    /** @type {Partial<HubSettings> | null} */
    settings: null,
    /** @type {Map<string, StoredHost>} */
    hosts: new Map(),
    /** @type {Map<string, import('../../../tools/api').components['schemas']['CheckResult'] | null | undefined>} */
    results: new Map(),
    /** @type {import('../../../tools/api').components['schemas']['HubEvent'][]} */
    events: [],
    /** @type {{counts: import('../../../tools/api').components['schemas']['IncidentCounts'], items: import('../../../tools/api').components['schemas']['Incident'][]} | null} */
    incidents: null,
    /** @type {{silences: import('../../../tools/api').components['schemas']['Silence'][], windows: import('../../../tools/api').components['schemas']['MaintenanceWindow'][], checks: import('../../../tools/api').components['schemas']['Check'][], readAt: number} | null} */
    mutes: null,
    mutesFailed: false,
    /** @type {ApiError | null} */
    error: null,
    /** @type {{key: string, data: any, error: ApiError | null, last?: boolean} | null} */
    screen: null,
    offset: 0,
    freshAt: 0,
  };
  /** @type {number | null} */
  let downSince = null;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let parking;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let silence;
  let parked = false;
  let streamed = false;
  /** @type {(() => void) | undefined} */
  let greeted;
  /** @type {(() => void) | undefined} */
  let served;
  let catching = false, resynced = false, reading = false, missed = false, linked = false;
  let reachable = true, polledAt = 0, askedAt = 0, mutedAt = 0, muteRead = 0, paintedAt = 0, heardAt = 0, tickedAt = Date.now(), session = 0, applied = 0, again = false;
  /** @type {Promise<unknown> | null} */
  let running = null;
  /** @type {Promise<unknown> | undefined} */
  let firstMutes;
  let writes = 0;
  let driftAt = 0;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let gathering;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let muting;
  /** @type {[string, any, string][] | null} */
  let buffered = null;
  /** @type {Set<string>} */
  const wanted = new Set();
  /** @type {Map<string, {keep?: string, data: any}>} */
  const seen = new Map();
  /** @type {Map<string, {id: string}>} */
  const records = new Map();
  /** @type {{spec: ScreenData, abort: AbortController, askedAt: number, busy: boolean, again: boolean, due: Set<string>, taken: Set<string>} | null} */
  let shown = null;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let screenGathering;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let opening;
  let openedAt = 0;

  const connection = () => {
    if (state.phase !== 'ready') return state.phase === 'failed' && !reachable ? 'offline' : 'loading';
    const seen = connectionState({reachable, downSince, freshAt: Math.max(state.freshAt, heardAt), intervalMs: (state.settings?.agent_interval_seconds ?? 15) * 1000, now: Date.now()});
    if (seen !== 'live') return seen;
    if (client.unansweredSince && Date.now() - client.unansweredSince >= UNANSWERED_MS) return 'stale';
    if (downSince !== null && Date.now() - downSince >= OFFLINE_AFTER_MS) return 'polling';
    return streamed ? 'live' : 'loading';
  };
  let painting = false;
  const update = () => {
    state.connection = connection();
    if (painting) return;
    painting = true;
    paintedAt = Date.now();
    queueMicrotask(() => {
      painting = false;
      onChange();
    });
  };
  const stream = connect({
    onFrame: receive,
    onBeat() {
      heardAt = Date.now();
      streamed = true;
    },
    onDown() {
      downSince ??= Date.now();
      reading = true;
      greeted?.();
    },
  });

  /** @param {Parameters<typeof client.request>} ask */
  async function request(...ask) {
    const answer = await client.request(...ask);
    if (ask[0] !== 'GET' && !ask[1].endsWith('/preview')) {
      writes++;
      seen.clear();
    }
    return answer;
  }

  /** @param {string} path @returns {Promise<any[]>} */
  async function all(path) {
    /** @type {any[]} */
    const items = [];
    let cursor = '';
    do {
      const page = await client.get(path + '?limit=200' + cursor);
      items.push(...page.items);
      cursor = page.next_cursor ? '&cursor=' + encodeURIComponent(page.next_cursor) : '';
    } while (cursor);
    return items;
  }

  async function readMutes() {
    const mine = ++muteRead, signedIn = session;
    mutedAt = Date.now();
    const next = await Promise.all([all('/silences'), all('/maintenance-windows')]).then(async ([silences, windows]) => {
      const grouped = windows.some((window) => window.enabled && window.affects.groups?.length);
      return {silences, windows, checks: grouped ? await all('/checks') : []};
    }).catch(() => null);
    if (mine !== muteRead || signedIn !== session) return;
    if (next) state.mutes = {...next, readAt: mutedAt + state.offset};
    state.mutesFailed = !next;
    update();
  }
  function mutesSoon() {
    muting ??= setTimeout(() => {
      muting = undefined;
      if (state.phase === 'ready') readMutes();
    }, GATHER_MS);
  }

  async function activeIncidents() {
    const counts = await client.get('/incidents/summary');
    const pages = await Promise.all(['open', 'ack'].filter((status) => counts[status]).map((status) => client.get(`/incidents?status=${status}&limit=200`)));
    return {counts, items: pages.flatMap((page) => page.items)};
  }

  async function snapshot() {
    const mine = session, written = writes, parts = new Set(wanted);
    const read = (/** @type {string} */ part, /** @type {() => Promise<any>} */ ask, /** @type {any} */ had) => parts.has(part) ? ask().finally(() => served?.()) : had;
    wanted.clear();
    askedAt = Date.now();
    buffered = [];
    try {
      const me = await read('me', client.me, state.me);
      if (mine !== session) return;
      if (state.me && state.me.user.id !== me.user.id) return reload(true);
      if (!state.answered) {
        state.answered = true;
        firstMutes = readMutes();
        update();
      }
      const [hub, settings, hosts, events, incidents] = await Promise.all([
        read('hub', () => client.get('/hub/status'), state.hub),
        read('settings', () => client.get('/hub/settings'), state.settings),
        read('hosts', () => all('/hosts'), null),
        read('events', () => client.get('/events?limit=6'), {items: state.events}),
        read('incidents', activeIncidents, state.incidents),
      ]);
      if (mine !== session) return;
      if (state.hub && state.hub.version !== hub.version) {
        state.me = me;
        return reload();
      }
      if (written !== writes) {
        parts.forEach((part) => wanted.add(part));
        again = true;
        return;
      }
      if (state.me && state.me.user.role !== me.user.role) {
        seen.clear();
        pullSoon(['all']);
      }
      if (state.hub && (state.hub.offline_since !== hub.offline_since || state.hub.dns_failing_since !== hub.dns_failing_since)) refreshSoon(['events', 'hosts']);
      Object.assign(state, {me, hub, settings, events: events.items, incidents, error: null, freshAt: Date.now()});
      if (parts.has('hub')) state.offset = Date.parse(hub.now) - Date.now();
      if (hosts) state.hosts = new Map(hosts.map((/** @type {StoredHost} */ host) => [host.id, {...host, group: shared(host.group)}]));
      reachable = true;
    } catch (error) {
      if (mine !== session) return;
      parts.forEach((part) => wanted.add(part));
      state.error = asApiError(error);
      reachable = !state.error.unreachable;
    } finally {
      const queued = buffered;
      buffered = null;
      if (mine === session) queued?.forEach((frame) => apply(...frame));
    }
  }

  function refresh(parts = EVERYTHING) {
    parts.forEach((part) => wanted.add(part));
    if (running) again = true;
    running ??= (async () => {
      do {
        again = false;
        await snapshot();
      } while (again);
      running = null;
      update();
    })();
    return running;
  }

  /** @param {string[]} parts */
  function refreshSoon(parts) {
    parts.forEach((part) => wanted.add(part));
    gathering ??= setTimeout(() => {
      gathering = undefined;
      if (state.phase === 'ready') refresh([]);
    }, GATHER_MS);
  }

  /** @param {string[]} parts */
  function pullSoon(parts) {
    parts.forEach((part) => shown?.due.add(part));
    screenGathering ??= setTimeout(() => {
      screenGathering = undefined;
      pull([]);
    }, Math.max(GATHER_MS, (shown?.askedAt ?? 0) + (shown?.spec.gapMs ?? 0) - Date.now()));
  }

  async function load() {
    const mine = session, first = !parked && state.phase !== 'failed';
    if (state.phase !== 'failed') state.phase = 'loading';
    update();
    reading = missed = false;
    wanted.clear();
    const known = refresh(['me']);
    const hello = new Promise((done) => {
      greeted = () => done(undefined);
    });
    linked = first;
    if (first) stream.open();
    await known;
    if (mine !== session) return;
    if (!state.error) {
      if (first) await Promise.race([hello, new Promise((done) => setTimeout(done, HELLO_MS))]);
      if (mine !== session) return;
      reading = true;
      const crowded = first ? setTimeout(() => {
        stream.stop();
        linked = streamed = false;
      }, CROWDED_MS) : undefined;
      served = () => clearTimeout(crowded);
      await refresh(EVERYTHING.filter((part) => part !== 'me'));
      await firstMutes;
    }
    if (mine !== session) return;
    state.phase = state.hub ? 'ready' : 'failed';
    update();
    if (missed && state.hub) catchUp();
    else if (state.hub && wanted.size) refreshSoon([]);
    queueMicrotask(() => {
      if (!shown || shown.askedAt) return;
      clearTimeout(opening);
      pull([]);
    });
    if (!state.hub) {
      stream.stop();
      streamed = false;
      downSince = null;
    } else if (!parked) {
      if (!linked) stream.open();
      if (!linked || !streamed) expectData();
      linked = true;
    }
  }

  /** @param {{id: string, group?: any}} read @returns {any} */
  function shared(read) {
    if (read.group) read.group = shared(read.group);
    const one = Object.assign(records.get(read.id) ?? read, read);
    records.set(read.id, one);
    return one;
  }

  /** @param {ScreenData} spec @param {any} data */
  function remember({key, keep}, data) {
    seen.delete(key);
    seen.set(key, {keep, data});
    if (seen.size > SEEN_MAX) seen.delete([...seen.keys()][0]);
    for (const part of ['list', 'checks', 'groups']) if (Array.isArray(data?.[part])) data[part] = data[part].map(shared);
    for (const old of seen.values()) {
      for (const part in data) if (keep && old.keep === keep && subjectOf(old.data[part]) === subjectOf(data[part])) old.data[part] = data[part];
    }
  }

  async function pull(parts = ['all']) {
    const view = shown;
    if (!view || state.phase !== 'ready') return;
    parts.forEach((part) => view.due.add(part));
    if (view.busy) {
      view.again = true;
      return;
    }
    view.busy = true;
    do {
      view.again = false;
      view.askedAt = Date.now();
      const {key} = view.spec;
      view.taken = view.due;
      view.due = new Set();
      const written = writes;
      let next;
      try {
        next = {key, data: await view.spec.load((path) => client.get(path, view.abort.signal), state.screen?.data, view.taken), error: null};
      } catch (error) {
        view.taken.forEach((part) => view.due.add(part));
        const refused = asApiError(error);
        next = {key, data: refused.read ?? state.screen?.data, error: refused};
      }
      if (view !== shown) return;
      if (written !== writes) {
        view.taken.forEach((part) => view.due.add(part));
        view.again = true;
        continue;
      }
      view.taken = new Set();
      state.screen = next;
      if (!next.error || next.error.read) remember(view.spec, next.data);
      update();
    } while (view.again);
    view.busy = false;
  }

  /** @param {ScreenData | null} spec */
  function show(spec) {
    if (spec?.key === shown?.spec.key) return;
    shown?.abort.abort();
    const kept = spec?.keep && spec.keep === shown?.spec.keep ? shown : null, had = kept ? state.screen?.data : undefined;
    const last = spec && seen.get(spec.key)?.data;
    shown = spec && {spec, abort: new AbortController(), askedAt: 0, busy: false, again: false, due: new Set(kept ? [...kept.due, ...kept.taken, ...last ? spec.own ?? ['all'] : []] : ['all']), taken: new Set()};
    state.screen = spec && {key: spec.key, data: last ?? had, error: null, last: !!last};
    if (last) update();
    clearTimeout(opening);
    if (Date.now() - openedAt < GATHER_MS) opening = setTimeout(pull, GATHER_MS, []);
    else pull([]);
    openedAt = Date.now();
  }

  /** @param {Frame} frame */
  function receive({event, data, id}) {
    downSince = null;
    reachable = true;
    streamed = true;
    state.freshAt = Date.now();
    if (event === 'bye') {
      reading = true;
      return stream.open();
    }
    if (event === 'hello' || event === 'resync') {
      if (event === 'resync') applied = 0;
      if (state.phase === 'loading') {
        missed ||= reading;
        greeted?.();
      } else {
        resynced ||= event === 'resync';
        if (!catching) queueMicrotask(catchUp);
        catching = true;
      }
    } else if (buffered) buffered.push([event, JSON.parse(data), id]);
    else apply(event, JSON.parse(data), id);
    update();
  }

  function catchUp() {
    catching = missed = false;
    refresh();
    if (resynced || Date.now() - mutedAt >= POLL_MS) readMutes();
    resynced = false;
    pull();
  }

  /** @param {string} name @param {any} body @param {string} id */
  function apply(name, body, id) {
    if (Number(id) <= applied) return;
    applied = Number(id);
    const host = state.hosts.get(body.host_id);
    if (name === 'check.updated') state.results.set(body.check_id, body.last_result);
    const due = shown?.spec.stale?.(name, body);
    if (due) pullSoon(due === true ? ['all'] : due);
    const parts = /** @type {Record<string, string[]>} */ ({updated: body.check_id ? ['incidents'] : [], acknowledged: ['incidents']})[body.change] ?? CHANGED_BY[name];
    if (parts?.length) refreshSoon(parts);
    if (name === 'rule.state_changed') mutesSoon();
    if (name === 'host.deleted') state.hosts.delete(body.host_id);
    else if (name === 'host.updated' && host) {
      const changed = host.status !== body.status || host.presence.state !== body.presence_state;
      state.hosts.set(host.id, {
        ...host,
        status: body.status,
        status_reason: body.status_reason ?? null,
        presence: {...host.presence, state: body.presence_state, last_seen_at: body.latest?.sampled_at ?? host.presence.last_seen_at},
        latest: body.latest ?? host.latest,
      });
      if (changed || body.edited) refreshSoon(body.edited ? ['hosts', 'events', 'incidents'] : ['events']);
    } else if (name === 'host.updated') refreshSoon(['hosts']);
    update();
  }

  const signedOut = async () => {
    const mine = ++session;
    stream.stop();
    show(null);
    seen.clear();
    records.clear();
    buffered = null;
    downSince = null;
    streamed = false;
    applied = 0;
    Object.assign(state, {phase: 'loading', answered: false, me: null, hub: null, settings: null, events: [], incidents: null, mutes: null, mutesFailed: false, error: null, freshAt: 0, hosts: new Map(), results: new Map()});
    update();
    const setup = await client.get('/setup/status').catch(() => null);
    if (mine !== session) return;
    if (!setup) return void setTimeout(() => mine === session && signedOut(), POLL_MS);
    state.setup = setup;
    state.phase = setup.needs_setup ? 'needsSetup' : 'signedOut';
    update();
  };

  const park = () => {
    parked = true;
    linked = false;
    stream.stop();
    downSince = null;
  };
  const expectData = () => {
    const since = Date.now();
    clearTimeout(silence);
    silence = setTimeout(() => {
      if (parked || state.phase !== 'ready' || heardAt >= since) return;
      downSince ??= since;
      update();
    }, SILENCE_MS);
  };

  return {
    state,
    client,
    stream,
    load,
    signedOut,
    show,
    request,
    /** @param {string} method @param {string} path @param {unknown} [body] */
    async send(method, path, body) {
      const answer = await request(method, path, body);
      await refresh();
      pull();
      return answer;
    },
    pull: pullSoon,
    refresh,
    readMutes,
    /** @param {string} method @param {string} path @param {unknown} [body] */
    async submit(method, path, body) {
      const answer = await request(method, path, body);
      pullSoon(['rules', 'channels']);
      return answer;
    },
    /** @param {string} email @param {string} password */
    async login(email, password) {
      await client.login(email, password);
      session++;
      state.phase = 'loading';
      await load();
    },
    logout: () => client.logout(),
    /** @param {boolean} hidden */
    visibility(hidden) {
      if (hidden) {
        parking ??= setTimeout(park, stream.shared ? HIDDEN_SHARED_MS : HIDDEN_MS);
        return;
      }
      clearTimeout(parking);
      parking = undefined;
      if (parked) {
        parked = false;
        if (state.phase === 'ready') stream.open();
        expectData();
      } else stream.wake();
      if (state.phase === 'signedOut') client.me().then(() => { if (state.phase === 'signedOut') load(); }, () => {});
      this.tick();
    },
    retry() {
      if (state.phase === 'failed') return load();
      if (state.phase !== 'ready') return;
      stream.open();
      pull();
      return refresh();
    },
    
    tick() {
      const now = Date.now();
      const due = now - polledAt >= POLL_MS;
      if (now - tickedAt >= STREAM_IDLE_MS) {
        stream.wake();
        if (now - heardAt >= STREAM_IDLE_MS) expectData();
      }
      tickedAt = now;
      if (state.phase === 'failed' && due) {
        polledAt = Infinity;
        load().finally(() => { polledAt = Date.now(); });
      }
      if (state.phase !== 'ready') return;
      if (!parked && now - mutedAt >= MUTES_MS) readMutes();
      if (!parked && now - driftAt >= DRIFT_MS && state.hosts.get(shown?.spec.keep ?? '')?.presence.clock_skewed) {
        driftAt = now;
        refreshSoon(['hosts']);
      }
      if (shown && !parked && now - shown.askedAt >= (state.screen?.error || state.connection === 'polling' ? POLL_MS : shown.spec.everyMs ?? Infinity)) pull(state.screen?.error ? [] : undefined);
      if (due && (state.error || (downSince !== null && now - downSince >= GRACE_MS) || now - askedAt >= RENEW_MS)) {
        polledAt = now;
        const gone = !reachable;
        refresh().then(() => {
          if (gone && reachable) stream.wake();
        });
      }
      if (connection() !== state.connection || now - paintedAt >= REPAINT_MS) update();
    },
  };
}
