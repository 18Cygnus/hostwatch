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

export const rule = (id, more = {}) => ({
  id: `rul_${id}`, kind: 'metric_threshold', name: id, urgency: 'today', enabled: true, is_system: false, safety: false, preset_key: null,
  scope: { type: 'all', id: null }, params: { metric: 'disk', operator: 'above', threshold: 90, clear_threshold: 80, recover_for_seconds: 120 },
  for_seconds: 120, remind_every_seconds: 14400, notify_on_clear: true, ignore_no_data: false, runbook: '', channels: [],
  status: { state: 'ok', health: 'ok', health_message: null, firing: [], muted_until: null, last_fired_at: null, fired_slots_7d: [], suppressed: [] },
  created_at: at(), updated_at: at(), ...more,
});

export const channel = (id, more = {}) => ({
  id: `chn_${id}`, name: id, type: 'ntfy', enabled: true, default_urgencies: [], needs_reentry: false, summary: 'ntfy.sh',
  config: { base_url: 'https://ntfy.sh' }, secret_hints: { topic: 'WXYZ' }, last_test_at: null, last_test_ok: null, last_success_at: null,
  last_error: null, last_error_at: null, rule_count: 0, created_at: at(), updated_at: at(), ...more,
});

const install = (url, version, token) => {
  const plain = url.startsWith('http://');
  return { hub_url: url, install_script_url: `${url}/install.sh`, one_liner: `curl -fsSL '${url}/install.sh' | sudo sh -s -- --token ${token}${plain ? ' --allow-insecure-http' : ''}`, docker_compose: `services:
  hostwatch-agent:
    image: 'ghcr.io/18cygnus/hostwatch-agent:${version}'
    network_mode: host
    restart: unless-stopped
    read_only: true
    cap_drop: ["ALL"]
    security_opt: ["no-new-privileges:true"]
    environment:
${plain ? "      HW_ALLOW_INSECURE_HTTP: '1'\n" : ''}      HW_HUB_URL: '${url}'
      HW_TOKEN: '${token}'
    volumes:
      - hostwatch-agent-data:/var/lib/hostwatch-agent
      - /proc:/host/proc:ro
      - /:/host/root:ro,rslave
volumes:
  hostwatch-agent-data:
` };
};

export const preset = (key, name, more = {}) => ({ key, name, description: 'Available memory under 10 % for 5 minutes, clears above 15 %.', default_enabled: false, available: true, unavailable_reason: null, installed_rule_id: null, rule: { kind: 'metric_threshold', urgency: 'today' }, ...more });

export const maintenance = (id, more = {}) => ({
  id: `mnt_${id}`, name: id, kind: 'once', starts_at: at(-600000), ends_at: at(3600000), affects: { rules: '*', hosts: '*' }, enabled: true,
  active_now: true, next_runs: [{ starts_at: at(-600000), ends_at: at(3600000) }], created_by: null, created_at: at(), updated_at: at(), ...more,
});

export const result = (more = {}) => ({ ts: at(-5000), probe: 'hub', ok: true, slow: false, latency_ms: 42, status_code: 200, error: null, tls_days_left: null, in_maintenance: false, trigger: 'scheduled', ...more });

export const check = (id, more = {}) => ({
  id: `chk_${id}`, name: id, type: 'http', target: `https://${id}.example.net/health`, host: null, removed_host_name: null, group: { id: 'grp_x', name: 'External' },
  interval_seconds: 60, timeout_seconds: 10, retries: 2, http_method: 'GET', expected_status: '200-399', keyword: null, max_redirects: 5, verify_tls: true, slow_ms: null,
  auto_created: false, status: 'ok', config_error: null, paused: false, paused_at: null, state_since: at(-420000), last_checked_at: at(-5000), last_result: result(),
  uptime: { pct_24h: 100, pct_7d: 99.5, pct_90d: 98.25 }, tls_days_left: null, created_at: at(-86400000), ...more,
});

export const RECOVERY_KEY = Array(13).fill('TEST').join('-');

export const run = (id, more = {}) => ({
  id: `bkp_${id}`, trigger: 'scheduled', status: 'ok', started_at: at(-2 * 3600000), finished_at: at(-2 * 3600000 + 4000), size_bytes: 421_888,
  sha256: 'a'.repeat(64), app_version: '1.0.0', schema_version: 1, master_key_id: '00112233aabbccdd', local_deleted_at: null, s3_status: 'none',
  s3_key: null, verified_at: null, requested_by: null, error: null, downloadable: true, ...more,
});

export const backupDefaults = () => ({
  enabled: true, schedule_time: '03:00', keep_count: 14, local_dir: 'backups', pre_upgrade_enabled: true, stale_after_hours: 36, s3_enabled: false,
  s3_endpoint: null, s3_bucket: null, s3_region: null, s3_prefix: '', s3_path_style: false, s3_access_key: null, s3_secret_set: false,
  s3_needs_reentry: false, timezone: 'Asia/Tokyo', last_success_at: at(-2 * 3600000), last_error: null, last_error_at: null, local_free_bytes: 1e10,
  bucket_warning: 'The bucket must be private: an archive holds password and token hashes.',
});

export function withBackups(hub, { runs = [run('1')], settings = {}, stale = false } = {}) {
  Object.assign(hub, { runs, backup: { ...backupDefaults(), ...settings }, stale });
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  hub.routes['GET /api/v1/hub/status'] = () => json(hub.readStatus());
  hub.routes['GET /api/v1/backups'] = () => json({ items: hub.runs, next_cursor: null });
  hub.routes['GET /api/v1/backups/settings'] = () => json(hub.backup);
  const needsSecret = (sent) => hub.backup.s3_secret_set && sent.s3_secret_key === undefined && ['s3_endpoint', 's3_bucket'].some((f) => sent[f] !== undefined && sent[f] !== hub.backup[f]);
  const secretRequired = () => problem(422, 'secret_required', { errors: [{ field: 's3_secret_key', code: 'required', message: 'Send it again: the endpoint or the bucket changed.' }] });
  hub.routes['PATCH /api/v1/backups/settings'] = (init) => {
    const sent = JSON.parse(init.body);
    if (needsSecret(sent)) return secretRequired();
    const { s3_secret_key, ...rest } = sent;
    return json(Object.assign(hub.backup, rest, s3_secret_key === undefined ? {} : { s3_secret_set: !!s3_secret_key, s3_needs_reentry: false }));
  };
  hub.probe = {};
  hub.routes['POST /api/v1/backups/test-target'] = (init) => {
    if (needsSecret(JSON.parse(init.body).s3 ?? {})) return secretRequired();
    const steps = [];
    for (const name of ['resolve', 'connect', 'write', 'read', 'delete']) {
      steps.push({ name, ok: !hub.probe[name], error: hub.probe[name] ?? null });
      if (hub.probe[name] && name !== 'read') break;
    }
    const error = steps.find((s) => !s.ok)?.error ?? null;
    return json({ target: 's3', ok: !error, latency_ms: 42, steps, error, tested_at: at() });
  };
  hub.routes['POST /api/v1/backups'] = () => {
    const made = run(`n${hub.runs.length + 1}`, { trigger: 'manual', status: 'running', started_at: at(), finished_at: null, size_bytes: null, sha256: null, downloadable: false });
    hub.runs.unshift(made);
    return json(made, 202);
  };
  return hub;
}

const DAY = 86400000;
export const person = (id, name, more = {}) => ({
  id: `usr_${id}`, email: `${name.split(' ')[0].toLowerCase()}@example.com`, display_name: name, role: 'viewer', created_via: 'invite',
  has_password: true, created_at: at(-30 * DAY), last_login_at: at(-60000), disabled_at: null, onboarding_dismissed_at: null, ...more,
});
export const browserSession = (id, more = {}) => ({
  id: `ses_${id}`, created_at: at(-DAY), last_seen_at: at(-3600000), expires_at: at(20 * DAY), ip: '192.0.2.7',
  user_agent: 'Mozilla/5.0 (Windows NT 10.0; rv:145.0) Gecko/20100101 Firefox/145.0', current: false, ...more,
});
export const apiToken = (id, more = {}) => ({
  id: `tok_${id}`, user_id: 'usr_1', name: `script ${id}`, scope: 'read', effective_scope: 'read', token_prefix: 'hwt_ab12', created_at: at(-DAY),
  expires_at: at(60 * DAY), last_used_at: null, revoked_at: null, ...more,
});
export const invite = (id, more = {}) => ({
  id: `inv_${id}`, token_prefix: 'hwi_cd34', role: 'viewer', email: null, status: 'pending', created_by: { id: 'usr_1', display_name: 'Ada Lovelace' },
  created_at: at(-DAY), expires_at: at(6 * DAY), used_at: null, used_by: null, ...more,
});

export function fakeHub({ hosts = [host('web-1')], events = [], role = 'admin', name = 'Ada Lovelace', settings = {}, version = '1.0.0', tested = false, heartbeat = false } = {}) {
  const hub = { down: false, signedIn: true, hosts, events, role, name, settings: { timezone: 'Asia/Tokyo', quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00', allow_private_targets: false, ...settings }, version, calls: [], streams: [], routes: {}, groups: [{ id: 'grp_0', name: 'Ungrouped', is_system: true }, { id: 'grp_1', name: 'Production', is_system: false }, { id: 'grp_x', name: 'External', is_system: true }], tags: [{ id: 'tag_1', name: 'db' }], tokens: [], onboarding: { host_added: hosts.length > 0, channel_tested: tested, heartbeat_configured: heartbeat, s3_configured: false, backup_succeeded: false }, dismissed: null };
  Object.assign(hub, { checks: [], history: {}, recent: {}, series: null, incidents: [], runResult: result({ trigger: 'manual' }) });
  Object.assign(hub, { users: [person(1, name, { role })], sessions: [browserSession('1', { current: true })], apiTokens: [], invites: [] });
  Object.assign(hub, { rules: [], channels: [], presets: [preset('ram_low', 'RAM running out')], episodes: {}, values: {}, testResult: { ok: true, latency_ms: 42, http_status: 200, error: null } });
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  const none = () => new Response(null, { status: 204 });
  const page = (items) => json({ items, next_cursor: null });
  const refs = (ids) => hub.channels.filter((c) => ids.includes(c.id)).map(({ id, name, type }) => ({ id, name, type }));
  const defaults = (urgency) => hub.channels.filter((c) => c.default_urgencies.includes(urgency)).map((c) => c.id);
  const view = (c) => (hub.role === 'admin' ? c : Object.fromEntries(Object.entries(c).filter(([k]) => !['config', 'secret_hints'].includes(k))));
  const bind = (c, urgencies) => hub.rules.filter((r) => urgencies.includes(r.urgency) && !r.channels.some((x) => x.id === c.id)).forEach((r) => r.channels.push({ id: c.id, name: c.name, type: c.type }));
  const count = () => hub.channels.forEach((c) => { c.rule_count = hub.rules.filter((r) => r.channels.some((x) => x.id === c.id)).length; });
  Object.assign(hub, { silences: [], windows: [], status: {}, beat: { ok: true, latency_ms: 42, http_status: 200, error: null } });
  let made = 0;
  const hubNow = () => Date.now() + (hub.skew ?? 0);
  const lasts = { '1h': 3600000, '4h': 4 * 3600000 };
  const covered = (method, pathname, body) => {
    const [, , , kind, id] = pathname.split('/');
    if (kind === 'silences') {
      if (method === 'GET') return page(hub.silences.filter((s) => !s.ended_at && Date.parse(s.ends_at) > hubNow()));
      if (method === 'DELETE') {
        const found = hub.silences.find((s) => s.id === id);
        found.ended_at = at(hub.skew ?? 0);
        hub.changedMutes();
        return none();
      }
      const start = hubNow();
      const tomorrow = new Date(start + 9 * 3600000);
      tomorrow.setUTCHours(8 + 24, 0, 0, 0);
      const found = hub.hosts.find((h) => h.id === body.host_id);
      const by = hub.rules.find((r) => r.id === body.rule_id);
      const silence = {
        id: `sil_${++made}`, rule: body.rule_id ? { id: body.rule_id, name: by?.name ?? body.rule_id } : null, host: found ? { id: found.id, name: found.name } : null,
        incident_id: body.incident_id ?? null, starts_at: new Date(start).toISOString(), ends_at: new Date(lasts[body.preset] ? start + lasts[body.preset] : tomorrow.getTime() - 9 * 3600000).toISOString(),
        reason: null, created_by: { id: 'usr_1', display_name: hub.name }, created_at: new Date(start).toISOString(), ended_at: null, active: true,
      };
      hub.silences.push(silence);
      hub.changedMutes();
      return json(silence, 201);
    }
    if (kind === 'maintenance-windows') {
      if (method === 'GET' && !id) return page(hub.windows);
      const found = hub.windows.find((w) => w.id === id);
      if (method === 'DELETE') {
        hub.windows = hub.windows.filter((w) => w !== found);
        return none();
      }
      if (method === 'POST') {
        const made = maintenance(`new${hub.windows.length + 1}`, { starts_at: undefined, ends_at: undefined, ...body });
        hub.windows.push(made);
        return json(made, 201);
      }
      return json(Object.assign(found, body));
    }
    if (kind === 'hub' && pathname.endsWith('/heartbeat/test')) return json({ ...hub.beat, tested_at: at(hub.skew ?? 0) });
  };
  hub.changedMutes = () => hub.streams.at(-1)?.open && hub.push('rule.state_changed', { rule_id: 'rul_x', state: 'muted' });
  const alerts = (method, pathname, body) => {
    const [, , , kind, id, leaf] = pathname.split('/');
    if (kind === 'alert-rules') {
      const found = hub.rules.find((r) => r.id === id);
      if (method === 'GET' && !id) return page(hub.rules);
      if (id === 'presets') return json({ items: hub.presets });
      if (id === 'preview') {
        const { metric, operator, threshold } = body.params;
        const hits = (hub.values[metric] ?? []).filter(([, v]) => (operator === 'below' ? v < threshold : v > threshold));
        return json({ firing_now: hits.map(([name, value]) => ({ host: { id: `hst_${name}`, name }, value })), no_hosts_in_scope: false });
      }
      if (method === 'POST') {
        const channel_ids = body.channel_ids ?? (body.urgency === 'log' ? [] : defaults(body.urgency ?? 'today'));
        if ((body.urgency ?? 'today') !== 'log' && !channel_ids.length) return problem(422, 'no_destination');
        const made = rule(`new${hub.rules.length + 1}`, { ...body, params: body.params ?? rule('x').params, channels: refs(channel_ids) });
        delete made.channel_ids;
        hub.rules.push(made);
        hub.presets = hub.presets.map((p) => (p.key === body.preset_key ? { ...p, installed_rule_id: made.id } : p));
        return json(made, 201);
      }
      if (!found) return problem(404, 'not_found');
      if (leaf === 'history') return json({ episodes: hub.episodes[id] ?? [], fired_slots_7d: found.status.fired_slots_7d });
      if (method === 'DELETE') {
        hub.rules = hub.rules.filter((r) => r !== found);
        return none();
      }
      const { params, channel_ids, ...rest } = body;
      if ((rest.urgency ?? found.urgency) !== 'log' && !(channel_ids ?? found.channels).length && (found.urgency === 'log' || channel_ids)) return problem(422, 'no_destination');
      Object.assign(found, rest, params ? { params: { ...found.params, ...params } } : {}, channel_ids ? { channels: refs(channel_ids) } : {});
      if (rest.enabled !== undefined) found.status.state = rest.enabled ? 'ok' : 'off';
      return json(found);
    }
    if (kind === 'channels') {
      const found = hub.channels.find((c) => c.id === id);
      count();
      if (method === 'GET' && !id) return page(hub.channels.map(view));
      if (method === 'POST' && !id) {
        const { config, type, ...rest } = body;
        if (hub.channels.some((c) => c.name === rest.name)) return problem(409, 'channel_name_taken', { detail: 'Another channel has this name.' });
        const topic = config.topic ?? 'TESTTESTTESTTEST';
        const made = channel(`new${hub.channels.length + 1}`, { ...rest, type, summary: type === 'ntfy' ? new URL(config.base_url).host : type, config: type === 'ntfy' ? { base_url: config.base_url } : {} });
        hub.channels.push(made);
        bind(made, rest.default_urgencies);
        count();
        return json({ ...made, ...(type === 'ntfy' ? { revealed_topic: topic } : {}) }, 201);
      }
      if (!found) return problem(404, 'not_found');
      if (leaf === 'test') {
        const when = at(-1000);
        Object.assign(found, { last_test_at: when, last_test_ok: hub.testResult.ok, last_error: hub.testResult.error, ...(hub.testResult.ok ? { last_success_at: when } : { last_error_at: when }) });
        hub.onboarding.channel_tested ||= hub.testResult.ok;
        return json({ ...hub.testResult, tested_at: when });
      }
      if (method === 'DELETE') {
        const affected = hub.rules.filter((r) => r.channels.some((c) => c.id === id));
        affected.forEach((r) => { r.channels = r.channels.filter((c) => c.id !== id); });
        hub.channels = hub.channels.filter((c) => c !== found);
        return json({ affected_rules: affected.map((r) => ({ id: r.id, name: r.name, urgency: r.urgency, left_without_channel: !r.channels.length })) });
      }
      const { config, ...rest } = body;
      bind(found, rest.default_urgencies ?? []);
      Object.assign(found, rest);
      return json({ ...found, ...(config?.topic ? { revealed_topic: config.topic } : {}) });
    }
  };
  const me = () => ({ user: { id: 'usr_1', email: hub.email ?? 'a@example.com', display_name: hub.name, role: hub.role, created_via: hub.createdVia ?? 'bootstrap', created_at: at(), onboarding_dismissed_at: hub.dismissed }, permissions: { role: hub.role, can_write: hub.role === 'admin' }, csrf_token: 'csrf-TEST' });
  const session = () => ({ id: 'ses_1', created_at: at(), last_seen_at: at(), expires_at: at(30 * 86400000), current: true });
  const refusal = (code) => (code === 'rate_limited' ? problem(429, code, {}, { 'Retry-After': '900' }) : problem(401, code));
  const loggedIn = () => {
    hub.signedIn = !hub.dropsCookie;
    return json({ user: me().user, csrf_token: 'csrf-TEST', session: session() });
  };
  hub.readStatus = () => {
    const backups = hub.runs ?? [];
    return {
      now: at(hub.skew ?? 0), version: hub.version, started_at: at(-86400000), uptime_seconds: 86400, public_url: hub.settings.public_url ?? 'https://hub.example.net', https: hub.https ?? true,
      secrets: { state: 'ok', needs_reentry: [] }, storage: { config_db_bytes: 2 ** 20, metrics_db_bytes: 2 ** 24 }, latest_agent_version: hub.version,
      counts: { hosts: hub.hosts.length, checks: hub.checks.length, rules_enabled: hub.rules.filter((r) => r.enabled).length },
      onboarding: hub.onboarding, warnings: hub.stale ? ['backup_stale'] : [],
      backup: { stale: !!hub.stale, stale_after_hours: hub.backup?.stale_after_hours ?? 36, last_status: backups[0]?.status ?? null, last_success_at: backups.find((r) => r.status === 'ok')?.finished_at ?? null },
      ...hub.status, heartbeat: { configured: !!hub.settings.heartbeat_url_set, ...hub.status.heartbeat },
    };
  };
  const routes = {
    'GET /api/v1/me': () => json(me()),
    'POST /api/v1/auth/login': () => (hub.loginRefusal ? refusal(hub.loginRefusal) : loggedIn()),
    'POST /api/v1/auth/logout': () => {
      hub.signedIn = false;
      return new Response(null, { status: 204 });
    },
    'GET /api/v1/setup/status': () => json({ needs_setup: !!hub.needsSetup, version: hub.version, https: hub.https ?? true, suggested_public_url: hub.suggestedUrl ?? null }),
    'POST /api/v1/setup/recovery-key': () => (hub.setupRefusal ? refusal(hub.setupRefusal) : json({ delivery: hub.https === false ? 'cli' : 'shown', recovery_key: hub.https === false ? null : RECOVERY_KEY, key_id: '00112233aabbccdd' })),
    'POST /api/v1/setup/bootstrap': (body) => {
      Object.assign(hub, { needsSetup: false, name: body.display_name, email: body.email, role: 'admin' });
      Object.assign(hub.settings, { public_url: body.public_url, timezone: body.timezone });
      return json({ user: me().user, csrf_token: 'csrf-TEST', session: session() }, 201);
    },
    'POST /api/v1/invites/preview': (body) => (hub.invite?.token === body.token ? json({ role: hub.invite.role, email: hub.invite.email, expires_at: hub.invite.expires_at }) : problem(410, 'invite_gone')),
    'POST /api/v1/invites/accept': (body) => {
      if (hub.invite?.token !== body.token) return problem(410, 'invite_gone');
      if (hub.invite.taken) return problem(409, 'email_taken');
      Object.assign(hub, { name: body.display_name, email: body.email ?? hub.invite.email, role: hub.invite.role, createdVia: 'invite', signedIn: true, invite: null });
      hub.joined?.();
      return json({ user: me().user, csrf_token: 'csrf-TEST', session: session() }, 201);
    },
    'GET /api/v1/hub/status': () => json(hub.readStatus()),
    'PATCH /api/v1/me': (body) => {
      if ('onboarding_dismissed' in body) hub.dismissed = body.onboarding_dismissed ? at() : null;
      hub.name = body.display_name ?? hub.name;
      return json(me().user);
    },
    'GET /api/v1/groups': () => page(hub.groups.map(groupView)),
    'GET /api/v1/tags': () => page(hub.tags.map(tagView)),
    'POST /api/v1/groups': ({ name }) => {
      if (takenGroup(name)) return problem(409, 'group_name_taken', { detail: 'Another group has this name.' });
      const made = { id: `grp_new${hub.groups.length + 1}`, name, is_system: false };
      hub.groups.push(made);
      return json(groupView(made), 201);
    },
    'POST /api/v1/tags': ({ name }) => {
      if (!/^[a-z0-9-]{1,32}$/.test(name)) return problem(422, 'validation_failed', { errors: [{ field: 'name', code: 'invalid_format', message: 'Must be 1 to 32 characters of a-z, 0-9 or hyphen.' }] });
      if (hub.tags.some((t) => t.name === name)) return problem(409, 'tag_name_taken', { detail: 'Another tag has this name.' });
      const made = { id: `tag_new${hub.tags.length + 1}`, name };
      hub.tags.push(made);
      return json(tagView(made), 201);
    },
    'GET /api/v1/enrollment-tokens': (body, url) => page(hub.tokens.filter((t) => !url.searchParams.get('status') || t.status === url.searchParams.get('status'))),
    'GET /api/v1/metrics/sparklines': () => json({ metric: 'cpu_pct', range: '24h', from: at(-86400000), to: at(), points: 40, step_seconds: 2160, hosts: Object.fromEntries(hub.hosts.map((h) => [h.id, hub.metricSeries?.(h.id, 'cpu_pct', 40, 2160_000) ?? [null, 10, 20, null, 30]])) }),
    'POST /api/v1/enrollment-tokens': (body) => {
      const id = `tok_${hub.tokens.length + 1}`;
      const secret = `hwe_TESTTESTTEST${hub.tokens.length + 1}`;
      const token = { id, label: '', token_prefix: 'hwe_TEST', default_group: hub.groups.filter((g) => g.id === body.default_group_id).map(({ id, name }) => ({ id, name }))[0] ?? null, default_tags: [], auto_ping: !!body.auto_ping, status: 'active', created_at: at(), expires_at: at(body.ttl_seconds * 1000), use_count: 0, hosts: [] };
      Object.defineProperty(token, 'asked', { value: body });
      hub.tokens.push(token);
      const url = hub.publicUrl ?? hub.settings.public_url ?? 'https://hub.example.net';
      return json({ token, secret, install: install(url, hub.version, secret) }, 201);
    },
    'GET /api/v1/hub/settings': () => json(hub.settings),
    'PATCH /api/v1/hub/settings': (body) => {
      const { heartbeat_url, ...rest } = body;
      Object.assign(hub.settings, rest, heartbeat_url === undefined ? {} : { heartbeat_url_set: !!heartbeat_url });
      if (heartbeat_url !== undefined) hub.onboarding.heartbeat_configured = !!heartbeat_url;
      return json({ settings: hub.settings, warnings: [] });
    },
    'GET /api/v1/hosts': () => json({ items: hub.hosts, next_cursor: null }),
    'GET /api/v1/events': (body, url) => page(hub.events.filter((e) => (!url.searchParams.get('host_id') || e.host?.id === url.searchParams.get('host_id')) && !(e.ts < url.searchParams.get('since')))),
    'GET /api/v1/incidents/summary': () => json({ open: 0, ack: 0, resolved: 0 }),
  };
  const series = (id, url) => {
    const range = url.searchParams.get('range');
    const [points, step] = { '1h': [60, 60], '24h': [96, 900], '7d': [84, 7200] }[range];
    const from = Date.now() - points * step * 1000;
    const values = hub.series?.(id, range) ?? Array.from({ length: points }, (_, i) => i);
    const of = (metric) => hub.metricSeries?.(id, metric, points, step * 1000, url.searchParams.get('mount')) ?? (metric.startsWith('net') ? values.map((v) => (v == null ? null : 1e6)) : values);
    return json({ host_id: id, range, step_seconds: step, points, source: 'samples', from: new Date(from).toISOString(), to: at(), buckets: Array.from({ length: points }, (_, i) => new Date(from + i * step * 1000).toISOString()), no_data_since: hub.quietSince?.(id) ?? hub.noDataSince ?? null, series: url.searchParams.get('metric').split(',').map((metric) => ({ metric, unit: metric.startsWith('net') ? 'bytes_per_second' : 'percent', avg: of(metric), max: of(metric) })) });
  };
  const groupView = (g) => ({ ...g, created_at: g.created_at ?? at(), host_count: hub.hosts.filter((h) => h.group.id === g.id).length, check_count: hub.checks.filter((c) => c.group.id === g.id).length });
  const tagView = (t) => ({ ...t, created_at: t.created_at ?? at(), host_count: hub.hosts.filter((h) => h.tags.some((x) => x.id === t.id)).length });
  const takenGroup = (name, except) => hub.groups.some((g) => g.id !== except && g.name.toLowerCase() === name.toLowerCase());
  const byPath = (method, pathname, body, url) => {
    const [, , , kind, id, leaf] = pathname.split('/');
    if (kind === 'groups' && id) {
      const found = hub.groups.find((g) => g.id === id);
      if (!found) return problem(404, 'not_found');
      if (found.is_system) return problem(409, 'system_group', { detail: 'A built-in group cannot be renamed or deleted.' });
      if (method === 'DELETE') {
        if (groupView(found).host_count || groupView(found).check_count) return problem(409, 'group_not_empty', { detail: 'Move its hosts and checks to another group first.' });
        hub.groups = hub.groups.filter((g) => g !== found);
        return none();
      }
      if (takenGroup(body.name, id)) return problem(409, 'group_name_taken', { detail: 'Another group has this name.' });
      found.name = body.name;
      hub.hosts.filter((h) => h.group.id === id).forEach((h) => { h.group = { id, name: body.name }; });
      return json(groupView(found));
    }
    if (kind === 'tags' && id && method === 'DELETE') {
      if (!hub.tags.some((t) => t.id === id)) return problem(404, 'not_found');
      hub.tags = hub.tags.filter((t) => t.id !== id);
      hub.hosts.forEach((h) => { h.tags = h.tags.filter((t) => t.id !== id); });
      return none();
    }
    if (kind === 'hosts' && leaf === 'series') return series(id, url);
    if (kind === 'backups' && hub.runs && leaf) {
      const found = hub.runs.find((r) => r.id === id);
      if (!found) return problem(404, 'not_found');
      if (leaf === 'download') return new Response('hostwatch playground archive\n', { headers: { 'Content-Type': 'application/octet-stream', 'Content-Disposition': 'attachment; filename="backup-20260101T030000Z-0badc0de.tar.gz"' } });
      found.verified_at = at();
      return json({ backup_id: id, ok: true, integrity_check: 'ok', master_key_id: found.master_key_id, sha256_matches_manifest: true, verified_at: found.verified_at });
    }
    if (kind === 'hosts' && leaf === 'disk-alerts') {
      const found = hub.hosts.find((h) => h.id === id), { mount, alerts } = body;
      const others = (found.alerts_off_mounts ?? []).filter((m) => m !== mount);
      found.alerts_off_mounts = alerts ? others : [...others, mount];
      if (!found.alerts_off_mounts.length) delete found.alerts_off_mounts;
      const closed = alerts ? [] : hub.incidents.filter((i) => i.host?.id === id && i.mount === mount && i.status !== 'resolved');
      for (const i of closed) {
        Object.assign(i, { status: 'resolved', resolved_at: at(), resolve_reason: 'out_of_scope' });
        hub.events.unshift({ id: 900 + hub.events.length, ts: at(), kind: 'incident_resolved', level: 'ok', host: { id, name: found.name }, text: `${i.title} closed. ${hub.name} turned off alerts for this disk.` });
        Object.assign(found, { status: 'ok', status_reason: null, open_incident_count: 0 });
      }
      return json({ mount, alerts, closed_incidents: closed.length });
    }
    if (kind === 'hosts' && id) {
      const found = hub.hosts.find((h) => h.id === id);
      if (!found) return problem(404, 'not_found');
      if (method === 'DELETE') {
        hub.hosts = hub.hosts.filter((h) => h !== found);
        return new Response(null, { status: 204 });
      }
      const { group_id, tag_ids, ...rest } = body;
      Object.assign(found, rest);
      if (group_id && group_id !== found.group.id) {
        const { id: to, name } = hub.groups.find((g) => g.id === group_id);
        found.group = { id: to, name };
        hub.checks.filter((c) => c.host?.id === found.id).forEach((c) => { c.group = { id: to, name }; });
      }
      if (tag_ids) found.tags = hub.tags.filter((t) => tag_ids.includes(t.id)).map(({ id: tag, name, color }) => ({ id: tag, name, color: color ?? null }));
      if (body.paused !== undefined) found.status = body.paused ? 'paused' : 'ok';
      return json(found);
    }
    if (kind === 'enrollment-tokens' && id) {
      const token = hub.tokens.find((t) => t.id === id);
      if (method === 'DELETE') {
        token.status = 'revoked';
        return new Response(null, { status: 204 });
      }
      if (token.status === 'active' && Date.parse(token.expires_at) <= Date.now()) token.status = 'expired';
      return json(token);
    }
  };
  const everyone = () => hub.users.map((u) => (u.id === 'usr_1' ? { ...u, display_name: hub.name, email: me().user.email, role: hub.role } : u));
  const revoke = (tokens) => tokens.forEach((t) => { t.revoked_at ??= at(); });
  let secrets = 0;
  const accounts = (method, pathname, body, url) => {
    const [, , , kind, id, leaf] = pathname.split('/');
    const last = pathname.split('/').at(-1);
    if (kind === 'me' && id === 'sessions') {
      if (method === 'GET') return json({ items: hub.sessions });
      hub.sessions = hub.sessions.filter((s) => (leaf ? s.id !== leaf : s.current));
      return none();
    }
    if (kind === 'me' && id === 'password') return none();
    if (kind === 'me' && id === 'tokens' || kind === 'admin' && id === 'api-tokens') {
      const own = kind === 'me';
      if (method === 'GET') return own ? json({ items: hub.apiTokens.filter((t) => t.user_id === 'usr_1') }) : page(hub.apiTokens.filter((t) => !url.searchParams.get('user_id') || t.user_id === url.searchParams.get('user_id')));
      if (method === 'DELETE') {
        revoke(hub.apiTokens.filter((t) => t.id === last));
        return none();
      }
      const made = apiToken(`new${++secrets}`, { name: body.name, scope: body.scope, effective_scope: body.scope, created_at: at(), expires_at: body.expires_in_days ? at(body.expires_in_days * DAY) : null });
      hub.apiTokens.push(made);
      return json({ token: made, secret: `hwt_TESTSECRET${secrets}` }, 201);
    }
    if (kind === 'enrollment-tokens' && !id && method === 'GET') return page(hub.tokens);
    if (kind === 'invites' && method === 'GET') return page(hub.invites);
    if (kind === 'invites' && method === 'POST' && !id) {
      const made = invite(`new${++secrets}`, { role: body.role, email: body.email ?? null, created_by: { id: 'usr_1', display_name: hub.name }, created_at: at(), expires_at: at((body.ttl_hours ?? hub.settings.invite_ttl_hours ?? 168) * 3600000) });
      hub.invites.unshift(made);
      return json({ invite: made, secret: `hwi_TESTSECRET${secrets}`, url: `${hub.settings.public_url ?? 'https://hub.example.net'}/invite#token=hwi_TESTSECRET${secrets}` }, 201);
    }
    if (kind === 'invites' && method === 'DELETE') {
      hub.invites.filter((i) => i.id === id).forEach((i) => { i.status = 'revoked'; });
      return none();
    }
    if (kind !== 'users') return;
    if (method === 'GET' && !id) return page(everyone());
    const found = everyone().find((u) => u.id === id);
    if (!found) return problem(404, 'not_found');
    if (leaf === 'sessions') return none();
    const next = { ...found, ...(body.role ? { role: body.role } : {}), ...('disabled' in body ? { disabled_at: body.disabled ? at() : null } : {}) };
    const admin = (u) => u.role === 'admin' && !u.disabled_at;
    if (admin(found) && !admin(next) && !everyone().some((u) => u.id !== id && admin(u))) return problem(409, 'last_admin', { detail: 'The hub needs at least one active admin.' });
    Object.assign(hub.users.find((u) => u.id === id), next);
    if (id === 'usr_1') hub.role = next.role;
    const invites = admin(next) ? [] : hub.invites.filter((i) => i.status === 'pending' && i.created_by?.id === id);
    const commands = admin(next) ? [] : hub.tokens.filter((c) => c.status === 'active' && c.created_by?.id === id);
    const tokens = next.disabled_at ? hub.apiTokens.filter((t) => t.user_id === id && !t.revoked_at) : [];
    invites.forEach((i) => { i.status = 'revoked'; });
    commands.forEach((c) => { c.status = 'revoked'; });
    revoke(tokens);
    return json({ ...next, revoked_invites: invites.length, revoked_enrollment_tokens: commands.length, revoked_api_tokens: tokens.length });
  };
  const checks = (method, pathname, body, url) => {
    const [, , , kind, id, leaf] = pathname.split('/');
    if (kind === 'audit-events') return page((hub.audit ?? []).filter((e) => e.target_id === url.searchParams.get('target_id')));
    if (kind === 'incidents' && !id) return page(hub.incidents.filter((i) => i.check?.id === url.searchParams.get('check_id')));
    if (kind !== 'checks') return;
    const found = hub.checks.find((c) => c.id === id);
    const scoped = () => hub.checks.filter((c) => !url.searchParams.get('group_id') || c.group.id === url.searchParams.get('group_id'));
    const times = (n, step) => Array.from({ length: n }, (_, i) => at((i - n + 1) * step * 1000));
    const days = (c) => hub.history[c.id] ?? [{ day: at().slice(0, 10), state: 'ok' }];
    if (method === 'GET' && !id) {
      const listed = scoped().filter((c) => !url.searchParams.get('host_id') || c.host?.id === url.searchParams.get('host_id'));
      return page(url.searchParams.get('include') === 'history_90d' ? listed.map((c) => ({ ...c, history_90d: days(c) })) : listed);
    }
    if (id === 'summary') {
      const range = url.searchParams.get('range');
      return json(hub.checkSummary?.(scoped(), range) ?? { range, checks: scoped().length, uptime_pct: { '24h': 99.9, '7d': 99.5, '90d': 98.25 }[range], median_response_ms: { '24h': 40, '7d': 55, '90d': 70 }[range], failing_now: scoped().filter((c) => c.status === 'crit').length, incidents: { '24h': 0, '7d': 1, '90d': 4 }[range] });
    }
    if (id === 'sparklines') return json({ from: at(-86400000), to: at(), points: 40, step_seconds: 2160, checks: Object.fromEntries(scoped().map((c) => [c.id, hub.checkSeries?.(c, 40) ?? [null, 30, 40, 35]])) });
    if (method === 'POST' && !id) {
      const made = check(`new${hub.checks.length + 1}`, { ...body, status: 'pending', last_checked_at: null, last_result: null, uptime: { pct_24h: null, pct_7d: null, pct_90d: null }, host: body.host_id ? { id: body.host_id, name: hub.hosts.find((h) => h.id === body.host_id).name } : null, group: hub.groups.find((g) => g.id === body.group_id) ?? { id: 'grp_x', name: 'External' }, created_at: at() });
      delete made.host_id;
      delete made.group_id;
      hub.checks.push(made);
      return json(made, 201);
    }
    if (!found) return problem(404, 'not_found');
    if (leaf === 'series') return json({ check_id: id, range: url.searchParams.get('range'), from: at(-86400000), to: at(), step_seconds: 900, buckets: times(96, 900), probes: [{ probe: 'hub', avg_ms: hub.series?.[id] ?? hub.checkSeries?.(found, 96) ?? Array.from({ length: 96 }, (_, i) => 20 + (i % 7)), max_ms: hub.series?.[id] ?? hub.checkSeries?.(found, 96) ?? Array.from({ length: 96 }, (_, i) => 30 + (i % 7)) }], down_since: found.status === 'crit' ? found.state_since : null });
    if (leaf === 'run') {
      if (hub.runResult.latency_ms !== undefined) hub.recent[id] = [hub.runResult, ...(hub.recent[id] ?? [])];
      return json(hub.runResult);
    }
    if (method === 'DELETE') {
      hub.checks = hub.checks.filter((c) => c !== found);
      return none();
    }
    if (method === 'PATCH') {
      const { host_id, group_id, ...rest } = body;
      Object.assign(found, rest);
      if (rest.paused !== undefined) Object.assign(found, { status: rest.paused ? 'paused' : 'ok', paused_at: rest.paused ? at() : null });
      if (host_id !== undefined) found.host = host_id ? { id: host_id, name: hub.hosts.find((h) => h.id === host_id).name } : null;
      if (group_id) found.group = hub.groups.find((g) => g.id === group_id);
      if (rest.target) Object.assign(found, { status: 'pending', last_checked_at: null });
      return json(found);
    }
    return json({ check: found, history_90d: days(found), recent_results: hub.recent[id] ?? (found.last_result ? [found.last_result] : []) });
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
    if (hub.routes[key]) return hub.routes[key](init, parsed);
    if (!hub.signedIn && !key.includes('/auth/') && !key.includes('/setup/') && !key.includes('/invites/')) return problem(401, 'unauthenticated');
    if (pathname === '/api/v1/stream') return stream(init);
    const answer = routes[key]?.(body, parsed) ?? covered(method, pathname, body) ?? alerts(method, pathname, body) ?? checks(method, pathname, body, parsed) ?? accounts(method, pathname, body, parsed);
    const changed = method !== 'GET' && answer?.ok && !pathname.endsWith('/preview') && { 'alert-rules': ['rule.state_changed', { rule_id: 'rul_x', state: 'ok' }], channels: ['hub.status_changed', {}], checks: ['check.updated', { check_id: pathname.split('/')[4] ?? 'chk_new', status: 'ok' }] }[pathname.split('/')[3]];
    if (changed && hub.streams.at(-1)?.open) hub.push(...changed);
    return answer ?? byPath(method, pathname, body, parsed) ?? problem(404, 'not_found');
  };
  return hub;
}
