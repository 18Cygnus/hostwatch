export const at = (ms = 0) => new Date(Date.now() + ms).toISOString();

export const host = (name, more = {}) => ({
  id: `hst_${name}`, name, group: { id: 'grp_1', name: 'Production' }, tags: [], status: 'ok', paused: false,
  role: 'web', region: 'Jakarta', provider: 'Acme', address: '10.0.0.1', os: 'Debian 12', cores: 4, ram_total_bytes: 8 * 2 ** 30,
  presence: { state: 'online', last_seen_at: at(), clock_skewed: false },
  latest: { sampled_at: at(), cpu_pct: 12, mem_used_pct: 40, disk_used_pct: 50, load15: 0.5, net_rx_bps: 1e6, net_tx_bps: 1e6, uptime_seconds: 90000 },
  open_incident_count: 0, created_at: at(), ...more,
});

export const problem = (status, code, more = {}, headers = {}) =>
  new Response(JSON.stringify({ type: 'about:blank', title: code, status, code, request_id: 'req_TEST', ...more }), { status, headers: { 'Content-Type': 'application/problem+json', ...headers } });

export function fakeHub({ hosts = [host('web-1')], events = [], role = 'admin', name = 'Ada Lovelace', settings = {}, version = '1.0.0' } = {}) {
  const hub = { down: false, signedIn: true, hosts, events, role, name, settings: { timezone: 'Asia/Tokyo', quiet_enabled: true, ...settings }, version, calls: [], streams: [], routes: {} };
  const json = (body) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  const me = () => ({ user: { id: 'usr_1', email: 'a@example.com', display_name: hub.name, role: hub.role, created_via: 'bootstrap', created_at: at() }, permissions: { role: hub.role, can_write: hub.role === 'admin' }, csrf_token: 'csrf-TEST' });
  const routes = {
    'GET /api/v1/me': () => json(me()),
    'POST /api/v1/auth/login': () => {
      hub.signedIn = true;
      return json({ user: me().user, csrf_token: 'csrf-TEST', session: {} });
    },
    'POST /api/v1/auth/logout': () => {
      hub.signedIn = false;
      return new Response(null, { status: 204 });
    },
    'GET /api/v1/setup/status': () => json({ needs_setup: false, version: hub.version }),
    'GET /api/v1/hub/status': () => json({ now: at(hub.skew ?? 0), version: hub.version }),
    'GET /api/v1/hub/settings': () => json(hub.settings),
    'GET /api/v1/hosts': () => json({ items: hub.hosts, next_cursor: null }),
    'GET /api/v1/events': () => json({ items: hub.events, next_cursor: null }),
  };
  const stream = (init) => {
    const encoder = new TextEncoder();
    let control;
    const body = new ReadableStream({ start: (c) => { control = c; } });
    const connection = {
      headers: init.headers ?? {},
      open: true,
      write: (text) => connection.open && control.enqueue(typeof text === 'string' ? encoder.encode(text) : text),
      end() {
        if (connection.open) control.close();
        connection.open = false;
      },
    };
    init.signal?.addEventListener('abort', () => {
      if (connection.open) control.error(new DOMException('aborted', 'AbortError'));
      connection.open = false;
    });
    hub.streams.push(connection);
    connection.write(`retry: 1000\n\nid: ${hub.streams.length}\nevent: hello\ndata: {"server_time":"${at(hub.skew ?? 0)}"}\n\n`);
    return new Response(body, { headers: { 'Content-Type': 'text/event-stream' } });
  };
  let id = 100;
  hub.push = (event, data, as = ++id) => hub.streams.at(-1).write(`id: ${as}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`);
  hub.cut = () => hub.streams.forEach((s) => s.end());
  hub.fetch = async (url, init = {}) => {
    const { pathname } = new URL(url, 'http://hub.test');
    const key = `${init.method ?? 'GET'} ${pathname}`;
    hub.calls.push({ key, headers: init.headers ?? {} });
    if (hub.down) throw new TypeError('fetch failed');
    if (hub.routes[key]) return hub.routes[key](init);
    if (!hub.signedIn && !key.includes('/auth/') && !key.includes('/setup/')) return problem(401, 'unauthenticated');
    if (pathname === '/api/v1/stream') return stream(init);
    return routes[key] ? routes[key]() : problem(404, 'not_found');
  };
  return hub;
}
