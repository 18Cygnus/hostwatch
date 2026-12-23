/** The hub's state as this tab knows it, and how good the connection to it is. */

/** @typedef {import('../../../tools/api').components['schemas']['Host']} StoredHost */
/** @typedef {import('../../../tools/api').components['schemas']['Me']} StoredMe */
/** @typedef {import('../../../tools/api').components['schemas']['HubStatus']} HubStatus */
/** @typedef {import('../../../tools/api').components['schemas']['HubSettings']} HubSettings */

const GRACE_MS = 3000;
const OFFLINE_AFTER_MS = 60000;
const POLL_MS = 5000;
const RENEW_MS = 30 * 60000;
const REPAINT_MS = 10000;

/**
 * FR-UI-03. A drop shorter than the grace period stays `live`; after it the data is `stale` for 60 s, then only
 * polling keeps it `live`.
 * @param {{reachable: boolean, downSince: number | null, freshAt: number, intervalMs: number, now: number}} at
 * @returns {'live' | 'stale' | 'offline'}
 */
function connectionState({reachable, downSince, freshAt, intervalMs, now}) {
  if (!reachable) return 'offline';
  if (downSince === null) return 'live';
  const aged = now - freshAt > 2 * intervalMs;
  if (now - downSince >= OFFLINE_AFTER_MS) return aged ? 'offline' : 'live';
  return aged || now - downSince >= GRACE_MS ? 'stale' : 'live';
}

/**
 * @param {{client: ReturnType<typeof createClient>, connect: (handlers: {onFrame: (frame: Frame) => void, onBeat: () => void, onDown: () => void}) => ReturnType<typeof createStream>, onChange: () => void, reload: () => void}} deps
 */
function createStore({client, connect, onChange, reload}) {
  const state = {
    /** @type {'loading' | 'ready' | 'failed' | 'signedOut' | 'needsSetup'} */
    phase: 'loading',
    /** @type {'loading' | 'live' | 'stale' | 'offline'} */
    connection: 'loading',
    /** @type {StoredMe | null} */
    me: null,
    /** @type {HubStatus | null} */
    hub: null,
    /** @type {Partial<HubSettings> | null} */
    settings: null,
    /** @type {Map<string, StoredHost>} */
    hosts: new Map(),
    /** @type {import('../../../tools/api').components['schemas']['HubEvent'][]} */
    events: [],
    /** @type {ApiError | null} */
    error: null,
    offset: 0,
    freshAt: 0,
  };
  /** @type {number | null} */
  let downSince = null;
  let reachable = true, polledAt = 0, askedAt = 0, paintedAt = 0, heardAt = 0, session = 0, again = false;
  /** @type {Promise<unknown> | null} */
  let running = null;
  /** @type {[string, any, string][] | null} */
  let buffered = null;
  /** @type {Map<string, number>} */
  const applied = new Map();

  const connection = () => state.phase === 'ready'
    ? connectionState({reachable, downSince, freshAt: Math.max(state.freshAt, heardAt), intervalMs: (state.settings?.agent_interval_seconds ?? 15) * 1000, now: Date.now()})
    : state.phase === 'loading' ? 'loading' : reachable ? 'live' : 'offline';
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
    },
    onDown() {
      downSince ??= Date.now();
    },
  });

  async function allHosts() {
    /** @type {StoredHost[]} */
    const hosts = [];
    let cursor = '';
    try {
      do {
        const page = await client.get('/hosts?limit=200' + cursor);
        hosts.push(...page.items);
        cursor = page.next_cursor ? '&cursor=' + encodeURIComponent(page.next_cursor) : '';
      } while (cursor);
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 404)) throw error;
    }
    return hosts;
  }

  /** One fetch of everything. Events that arrive meanwhile are applied on top of it. */
  async function snapshot() {
    const mine = session;
    askedAt = Date.now();
    buffered = [];
    try {
      const [hub, settings, hosts, events] = await Promise.all([client.get('/hub/status'), client.get('/hub/settings'), allHosts(), client.get('/events?limit=6')]);
      if (mine !== session) return;
      if (state.hub && state.hub.version !== hub.version) return reload();
      Object.assign(state, {hub, settings, events: events.items, error: null, offset: Date.parse(hub.now) - Date.now(), freshAt: Date.now()});
      state.hosts = new Map(hosts.map((host) => [host.id, host]));
      reachable = true;
    } catch (error) {
      if (mine !== session) return;
      state.error = /** @type {ApiError} */ (error);
      reachable = !state.error.unreachable;
    } finally {
      const queued = buffered;
      buffered = null;
      if (mine === session) queued?.forEach((frame) => apply(...frame));
    }
  }

  /** Never two fetches at once: asking during one runs one more after it, and both callers wait for that. */
  function refresh() {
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

  async function load() {
    const mine = session;
    if (state.phase !== 'failed') state.phase = 'loading';
    update();
    try {
      state.me = await client.me();
    } catch (error) {
      if (mine !== session) return;
      state.phase = 'failed';
      state.error = /** @type {ApiError} */ (error);
      reachable = !state.error.unreachable;
      return update();
    }
    const first = refresh();
    stream.open();
    await first;
    if (mine !== session) return;
    state.phase = state.hub ? 'ready' : 'failed';
    update();
  }

  /** @param {Frame} frame */
  function receive({event, data, id}) {
    downSince = null;
    reachable = true;
    state.freshAt = Date.now();
    if (event === 'bye') return client.expire();
    if (event === 'hello' || event === 'resync') {
      if (event === 'resync') applied.clear();
      refresh();
    } else if (buffered) buffered.push([event, JSON.parse(data), id]);
    else apply(event, JSON.parse(data), id);
    update();
  }

  /** @param {string} name @param {any} body @param {string} id */
  function apply(name, body, id) {
    const key = name + (body.host_id ?? '');
    if (Number(id) <= (applied.get(key) ?? -1)) return;
    applied.set(key, Number(id));
    const host = state.hosts.get(body.host_id);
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
      if (!changed) return update();
      refresh();
    } else if (['host.updated', 'host.created', 'hub.status_changed', 'incident.changed'].includes(name)) refresh();
    update();
  }

  const signedOut = async () => {
    const mine = ++session;
    stream.stop();
    buffered = null;
    downSince = null;
    applied.clear();
    Object.assign(state, {phase: 'signedOut', me: null, hub: null, settings: null, events: [], error: null, freshAt: 0, hosts: new Map()});
    update();
    const setup = await client.get('/setup/status').catch(() => null);
    if (mine === session && setup?.needs_setup) {
      state.phase = 'needsSetup';
      update();
    }
  };

  return {
    state,
    stream,
    load,
    signedOut,
    /** @param {string} email @param {string} password */
    async login(email, password) {
      await client.login(email, password);
      session++;
      state.phase = 'loading';
      await load();
    },
    logout: () => client.logout(),
    retry() {
      if (state.phase === 'failed') return load();
      if (state.phase !== 'ready') return;
      stream.open();
      return refresh();
    },
    /**
     * Called once a second: polls while the stream is down and notices when the data ages. The stream does not renew
     * the session, so an ordinary request goes out at least every half hour.
     */
    tick() {
      const now = Date.now();
      const due = now - polledAt >= POLL_MS;
      if (state.phase === 'failed' && due) {
        polledAt = now;
        load();
      }
      if (state.phase !== 'ready') return;
      if (due && (state.error || (downSince !== null && now - downSince >= GRACE_MS) || now - askedAt >= RENEW_MS)) {
        polledAt = now;
        const gone = !reachable;
        refresh().then(() => {
          if (gone && reachable) stream.open();
        });
      }
      if (connection() !== state.connection || now - paintedAt >= REPAINT_MS) update();
    },
  };
}
