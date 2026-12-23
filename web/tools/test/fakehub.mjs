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
  const hub = { down: false, signedIn: true, hosts, events, role, name, settings: { timezone: 'Asia/Tokyo', quiet_enabled: true, ...settings }, version, calls: [], streams: [], routes: {}, groups: [{ id: 'grp_0', name: 'Ungrouped', is_system: true }, { id: 'grp_1', name: 'Production', is_system: false }, { id: 'grp_x', name: 'External', is_system: true }], tags: [{ id: 'tag_1', name: 'db' }], tokens: [], onboarding: { host_added: hosts.length > 0, channel_tested: false, heartbeat_configured: false, s3_configured: false, backup_succeeded: false }, dismissed: null };
  const json = (body) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  const me = () => ({ user: { id: 'usr_1', email: 'a@example.com', display_name: hub.name, role: hub.role, created_via: 'bootstrap', created_at: at(), onboarding_dismissed_at: hub.dismissed }, permissions: { role: hub.role, can_write: hub.role === 'admin' }, csrf_token: 'csrf-TEST' });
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
    'GET /api/v1/hub/status': () => json({ now: at(hub.skew ?? 0), version: hub.version, onboarding: hub.onboarding }),
    'PATCH /api/v1/me': (body) => {
      if (body.onboarding_dismissed) hub.dismissed = at();
      return json(me().user);
    },
    'GET /api/v1/groups': () => json({ items: hub.groups, next_cursor: null }),
    'GET /api/v1/tags': () => json({ items: hub.tags, next_cursor: null }),
    'GET /api/v1/metrics/sparklines': () => json({ hosts: Object.fromEntries(hub.hosts.map((h) => [h.id, [null, 10, 20, null, 30]])) }),
    'POST /api/v1/enrollment-tokens': (body) => {
      const id = `ent_${hub.tokens.length + 1}`;
      const secret = `hwe_TESTTESTTEST${hub.tokens.length + 1}`;
      const token = { id, status: 'active', expires_at: at(body.ttl_seconds * 1000), use_count: 0, hosts: [], asked: body };
      hub.tokens.push(token);
      const url = hub.publicUrl ?? 'https://hub.example.net';
      return json({ token, secret, install: { hub_url: url, install_script_url: `${url}/install.sh`, one_liner: `curl -fsSL ${url}/install.sh | sudo sh -s -- --token ${secret}`, docker_compose: `services:\n  agent:\n    environment:\n      HW_TOKEN: ${secret}\n` } });
    },
    'GET /api/v1/hub/settings': () => json(hub.settings),
    'GET /api/v1/hosts': () => json({ items: hub.hosts, next_cursor: null }),
    'GET /api/v1/events': () => json({ items: hub.events, next_cursor: null }),
  };
  const series = (id, url) => {
    const range = url.searchParams.get('range');
    const [points, step] = { '1h': [60, 60], '24h': [96, 900], '7d': [84, 7200] }[range];
    const from = Date.now() - points * step * 1000;
    const values = hub.series?.(id, range) ?? Array.from({ length: points }, (_, i) => i);
    return json({ host_id: id, range, step_seconds: step, points, source: 'samples', from: new Date(from).toISOString(), to: at(), buckets: Array.from({ length: points }, (_, i) => new Date(from + i * step * 1000).toISOString()), no_data_since: hub.noDataSince ?? null, series: url.searchParams.get('metric').split(',').map((metric) => ({ metric, unit: 'percent', avg: metric.startsWith('net') ? values.map((v) => (v == null ? null : 1e6)) : values, max: values })) });
  };
  const byPath = (method, pathname, body, url) => {
    const [, , , kind, id, leaf] = pathname.split('/');
    if (kind === 'hosts' && leaf === 'series') return series(id, url);
    if (kind === 'hosts' && id) {
      const found = hub.hosts.find((h) => h.id === id);
      if (!found) return problem(404, 'not_found');
      if (method === 'DELETE') {
        hub.hosts = hub.hosts.filter((h) => h !== found);
        return new Response(null, { status: 204 });
      }
      const { group_id, tag_ids, ...rest } = body;
      Object.assign(found, rest);
      if (group_id) found.group = hub.groups.find((g) => g.id === group_id);
      if (body.paused !== undefined) found.status = body.paused ? 'paused' : 'ok';
      return json(found);
    }
    if (kind === 'enrollment-tokens' && id) {
      const token = hub.tokens.find((t) => t.id === id);
      if (method === 'DELETE') {
        token.status = 'revoked';
        return new Response(null, { status: 204 });
      }
      return json(token);
    }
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
    const parsed = new URL(url, 'http://hub.test');
    const { pathname } = parsed;
    const method = init.method ?? 'GET';
    const key = `${method} ${pathname}`;
    const body = init.body ? JSON.parse(init.body) : undefined;
    hub.calls.push({ key, headers: init.headers ?? {}, body, search: parsed.search });
    if (hub.down) throw new TypeError('fetch failed');
    if (hub.routes[key]) return hub.routes[key](init);
    if (!hub.signedIn && !key.includes('/auth/') && !key.includes('/setup/')) return problem(401, 'unauthenticated');
    if (pathname === '/api/v1/stream') return stream(init);
    return routes[key]?.(body) ?? byPath(method, pathname, body, parsed) ?? problem(404, 'not_found');
  };
  return hub;
}
