import { apiToken, at, browserSession, channel, check, fakeHub, host, invite, person, preset, result, rule, run, withBackups } from '../test/fakehub.mjs';
import { incident, withIncidents } from '../test/fakeincidents.mjs';
import { curve, incidentChart } from './chart.mjs';

export const MIN = 60_000;
export const HOUR = 60 * MIN;
export const DAY = 24 * HOUR;
export const ZONE_MS = 7 * HOUR;
const GB = 2 ** 30;

export const wall = (hour, daysAgo = 0) => {
  const midnight = Math.floor((Date.now() + ZONE_MS) / DAY) * DAY - ZONE_MS;
  const found = midnight - daysAgo * DAY + hour * HOUR;
  return new Date(found > Date.now() ? found - DAY : found).toISOString();
};

const DAYS = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'];
export function nextRun({ weekdays, start_time, duration_minutes }) {
  const [hours, minutes] = start_time.split(':').map(Number), today = Math.floor((Date.now() + ZONE_MS) / DAY);
  for (let n = 0; ; n++) {
    const start = (today + n) * DAY + hours * HOUR + minutes * MIN - ZONE_MS, end = start + duration_minutes * MIN;
    if (end > Date.now() && weekdays.includes(DAYS[new Date((today + n) * DAY).getUTCDay()])) return { starts_at: new Date(start).toISOString(), ends_at: new Date(end).toISOString() };
  }
}

const GROUPS = { ungrouped: ['grp_0', 'Ungrouped'], production: ['grp_1', 'Production'], edge: ['grp_2', 'Edge'], internal: ['grp_3', 'Internal'], external: ['grp_x', 'External'] };
const groupRef = (key) => ({ id: GROUPS[key][0], name: GROUPS[key][1] });
const group = (key) => ({ ...groupRef(key), is_system: key === 'ungrouped' || key === 'external', host_count: 0, check_count: 0, created_at: at(-90 * DAY) });

function reading({ cpu = 18, mem = 46, disk = 52, load = 0.4, rx = 2.4e5, tx = 6.1e5, ram = 8, size = 160, days = 41 } = {}) {
  const used = Math.round(size * GB * disk / 100);
  return {
    sampled_at: at(), cpu_pct: cpu, mem_used_pct: mem, mem_avail_pct: 100 - mem, mem_total_bytes: ram * GB, mem_available_bytes: Math.round(ram * GB * (100 - mem) / 100),
    load1: load, load5: load, load15: load, net_rx_bps: rx, net_tx_bps: tx, disk_used_pct: disk, disk_used_bytes: used, disk_total_bytes: size * GB, disk_worst_mount: '/',
    disks: [{ mount: '/', used_pct: disk, used_bytes: used, total_bytes: size * GB, full_in_seconds: null }], uptime_seconds: days * 86400 + 7200,
  };
}

export function server(name, { group = 'production', role = 'web', region = 'Jakarta', address = '203.0.113.10', cores = 4, ram = 8, ...values } = {}) {
  return host(name, {
    group: groupRef(group), role, region, address, cores, ram_total_bytes: ram * GB, os: 'Debian 12', arch: 'amd64', agent_version: '1.0.0', agent_outdated: false,
    status_reason: null, paused_at: null, disk_total_bytes: 160 * GB, notes: null, presence: { state: 'online', last_seen_at: at(), clock_skewed: false, reported_interval_seconds: 15 },
    latest: reading({ ram, ...values }), created_at: at(-60 * DAY),
  });
}

const silentSince = (seen, words = 'No heartbeat') => {
  const then = new Date(Date.parse(seen) + ZONE_MS);
  const day = Date.now() - Date.parse(seen) < DAY ? '' : `${then.getUTCDate()} ${then.toLocaleString('en-US', { month: 'short', timeZone: 'UTC' })} `;
  return `${words} since ${day}${then.toISOString().slice(11, 16)}`;
};
export function silent(h, minutes) {
  const seen = at(-minutes * MIN);
  return Object.assign(h, { status: 'crit', status_reason: silentSince(seen), latest: null, presence: { ...h.presence, state: 'offline', last_seen_at: seen, offline_since: seen } });
}
export const paused = (h) => Object.assign(h, { status: 'paused', paused: true, paused_at: at(-3 * HOUR) });
export const unseen = (h) => Object.assign(h, { status: 'pending', status_reason: 'Waiting for first heartbeat', latest: null, created_at: at(-2 * MIN), presence: { state: 'never_seen', clock_skewed: false, last_seen_at: null } });

const volume = (mount, pct, total, more) => ({ mount, used_pct: pct, used_bytes: Math.round(total * pct / 100), total_bytes: total, full_in_seconds: null, ...more });
const plugged = (name, pct, total) => volume(`/run/media/ada/${name}`, pct, total, { file_manager: true });
export const LAPTOP = () => [volume('/', 85.3, 370 * GB), volume('/boot/efi', 14, 300 * 2 ** 20), plugged('WD', 29, 932 * GB), plugged('WININSTALL', 99, 8 * GB)];
export const BOOT_FULLER = () => [volume('/', 48, 160 * GB), volume('/boot', 62, GB)];
export const NAS = () => [volume('/', 19, 118 * GB), ...[['backups', 92, 8], ['documents', 35, 4], ['downloads', 58, 4], ['media', 71, 14], ['music', 40, 2], ['photos', 63, 8], ['postgres-wal-archive', 52, 1], ['scratch', 8, 1], ['surveillance', 83, 4], ['timemachine', 65, 4], ['vm-images', 78, 4]].map(([name, pct, tb]) => volume(`/srv/${name}`, pct, tb * 1024 * GB))];
export function mount(h, disks) {
  const worst = disks.filter((d) => !d.file_manager).reduce((a, b) => (b.used_pct > a.used_pct ? b : a));
  Object.assign(h.latest, { disks, disk_used_pct: worst.used_pct, disk_used_bytes: worst.used_bytes, disk_total_bytes: worst.total_bytes, disk_worst_mount: worst.mount });
}

export function fillDisk(h, pct) {
  const { disk_total_bytes: total, disks: [first] } = h.latest, used = Math.round(total * pct / 100);
  Object.assign(h.latest, { disk_used_pct: pct, disk_used_bytes: used });
  Object.assign(first, { used_pct: pct, used_bytes: used });
}

export const FLEET = () => [
  server('web-1', { cpu: 23, mem: 48, disk: 61, load: 0.62, address: '203.0.113.11' }),
  server('web-2', { cpu: 31, mem: 57, disk: 58, load: 0.91, address: '203.0.113.12' }),
  server('db-1', { role: 'database', cpu: 44, mem: 71, disk: 58, load: 1.7, ram: 32, cores: 8, address: '203.0.113.20', size: 480 }),
  server('cache-1', { role: 'cache', cpu: 8, mem: 63, disk: 34, load: 0.12, address: '203.0.113.21' }),
  server('edge-sg-1', { group: 'edge', role: 'proxy', region: 'Singapore', cpu: 14, mem: 39, disk: 41, rx: 4.2e6, tx: 9.8e6, address: '198.51.100.7' }),
  server('edge-jk-1', { group: 'edge', role: 'proxy', address: '198.51.100.8' }),
  server('build-1', { group: 'internal', role: 'ci', cpu: 67, mem: 52, disk: 73, load: 3.2, cores: 8, ram: 16, address: '192.0.2.40' }),
];

const metric = (name, operator, threshold, clear) => ({ metric: name, operator, threshold, clear_threshold: clear, recover_for_seconds: 120 });
const made = (id, key, name, kind, urgency, params, more = {}, since = at(-60 * DAY)) => rule(id, {
  preset_key: key, name, kind, urgency, params, for_seconds: 0, remind_every_seconds: urgency === 'wake' ? 1800 : 14400, created_at: since, updated_at: since, ...more,
});

const RULES = () => [
  made('forecast', 'disk_will_fill', 'Disk will fill', 'disk_forecast', 'wake', { fills_within_hours: 4, only_above_pct: 70 }, { for_seconds: 300, safety: true }),
  made('offline', 'host_offline', 'Host offline', 'host_offline', 'wake', {}, { for_seconds: 180, runbook: '- Open the provider console and check the VM state\n- Ping the host address from another machine\n- Check that the agent service is running' }),
  made('checks', 'check_failing', 'Uptime check failing', 'check_failing', 'wake', { consecutive_failures: 2, recover_passes: 2 }),
  made('backup', 'backup_stale', 'Backup stale', 'backup_stale', 'today', { max_age_hours: 36 }, { is_system: true, safety: true, scope: { type: 'hub', id: null }, runbook: '- Open Settings, then Backups, and read the last error\n- Press Back up now and watch the result' }),
  made('disk', 'disk_almost_full', 'Disk almost full', 'metric_threshold', 'today', metric('disk', 'above', 90, 80), { for_seconds: 120 }),
  made('ram', 'ram_low', 'RAM running out', 'metric_threshold', 'today', metric('mem_available', 'below', 10, 15), { for_seconds: 300, enabled: false, status: { state: 'off', health: 'ok', health_message: null, firing: [], muted_until: null, last_fired_at: null, fired_slots_7d: [], suppressed: [] } }),
  made('cert', 'tls_expiring', 'TLS certificate expiring', 'cert_expiry', 'today', { days_below: 14 }, { safety: true }),
  made('cpu', 'cpu_busy', 'CPU busy', 'metric_threshold', 'log', metric('cpu', 'above', 85, 75), { for_seconds: 600 }),
  made('reboot', 'host_rebooted', 'Host rebooted', 'host_rebooted', 'log', { uptime_below_seconds: 180 }),
];

const PRESETS = () => [
  preset('ram_low', 'RAM running out', { installed_rule_id: 'rul_ram', rule: { name: 'RAM running out', kind: 'metric_threshold', urgency: 'today', params: metric('mem_available', 'below', 10, 15), for_seconds: 300 } }),
];

export const CHANNELS = (made = at(-60 * DAY)) => [
  channel('phone', { name: 'Phone', default_urgencies: ['wake', 'today'], created_at: made, updated_at: made, last_test_at: at(-3 * DAY), last_test_ok: true, last_success_at: at(-40 * MIN) }),
  channel('team', { name: 'Team chat', type: 'telegram', default_urgencies: ['today'], summary: 'Telegram', config: { chat_id: '-1000000000000' }, secret_hints: { bot_token: 'TEST' }, created_at: made, updated_at: made, last_test_at: at(-3 * DAY), last_test_ok: true, last_success_at: at(-40 * MIN) }),
];

const tried = (more) => result({ ts: at(-20_000), ...more });
export const web = (id, name, target, more = {}) => check(id, { name, target, uptime: { pct_24h: 100, pct_7d: 100, pct_90d: 100 }, state_since: at(-9 * DAY), last_checked_at: at(-20_000), last_result: tried({ latency_ms: 118 }), created_at: at(-60 * DAY), ...more });
const CHECKS = () => [
  web('website', 'Website', 'https://www.example.com/', { tls_days_left: 61, last_result: tried({ latency_ms: 142, tls_days_left: 61 }) }),
  web('api', 'API health', 'https://api.example.com/health'),
  web('database', 'Database port', 'db-1.example.internal:5432', { type: 'tcp', http_method: null, expected_status: null, max_redirects: null, group: groupRef('production'), host: { id: 'hst_db-1', name: 'db-1' }, last_result: tried({ latency_ms: 3, status_code: null }) }),
  web('router', 'Office router', '192.0.2.1', { type: 'icmp', http_method: null, expected_status: null, max_redirects: null, last_result: tried({ latency_ms: 11, status_code: null }) }),
];

export const nightly = () => [0, 1, 2].map((n) => run(`${3 - n}`, { started_at: wall(3, n), finished_at: new Date(Date.parse(wall(3, n)) + 4200).toISOString(), size_bytes: 2_410_000 - n * 31_000, app_version: '1.0.0' }));

const BUCKET_WARNING = 'The bucket must be private: archives are not encrypted. They hold email addresses and names, password and token hashes, host names and IP addresses, channel names and the audit log. Stored channel secrets, the S3 secret and the heartbeat URL stay encrypted, and the master key is not in them.';

function settle(hub, i) {
  const over = i.status === 'resolved';
  for (const [ruleId, episodes] of Object.entries(hub.episodes)) {
    const mine = episodes.filter((x) => x.incident_id === i.id);
    const { status } = hub.rules.find((r) => r.id === ruleId) ?? {};
    if (!status || !mine.length) continue;
    for (const e of mine) e.ended_at = over ? at() : null;
    const open = episodes.filter((e) => !e.ended_at);
    status.firing = open.map((e) => status.firing.find((f) => f.incident_id === e.incident_id) ?? { subject_type: e.subject_type, subject_id: i.host?.id ?? null, subject_name: e.subject_name, since: e.started_at, value: i.observed_value, incident_id: e.incident_id });
    if (status.state !== 'muted' && status.state !== 'off') status.state = open.length ? 'firing' : 'ok';
  }
  const h = hub.hosts.find((x) => x.id === i.host?.id);
  if (!h || h.presence.state !== 'online') return;
  const open = hub.incidents.filter((x) => x.host?.id === h.id && x.status !== 'resolved');
  const worst = open.find((x) => x.severity === 'crit') ?? open[0];
  Object.assign(h, { status: worst?.severity ?? 'ok', status_reason: worst?.title ?? null, open_incident_count: open.length });
  send(hub, 'host.updated', { host_id: h.id, status: h.status, status_reason: h.status_reason, presence_state: h.presence.state, latest: h.latest, edited: true });
}

export function emptyHub() {
  const hub = withIncidents(withBackups(fakeHub({ hosts: [], name: 'Ada Lovelace', version: '1.0.0', settings: {
    public_url: 'https://hub.example.net', timezone: 'Asia/Jakarta', quiet_enabled: false, on_call_label: null, agent_interval_seconds: 15, enrollment_token_ttl_seconds: 3600,
    startup_grace_intervals: 4, restore_grace_seconds: 600, max_hosts: 200, session_idle_hours: 168, session_absolute_hours: 720, invite_ttl_hours: 168, group_wait_seconds: 30, group_interval_seconds: 300,
    heartbeat_url_set: false, heartbeat_needs_reentry: false, retention_samples_hours: 48, retention_disk_points_hours: 72, retention_rollup_1m_days: 14, retention_rollup_1h_days: 90,
    retention_check_results_days: 7, retention_check_rollups_days: 120, retention_events_days: 7, retention_audit_days: 365, retention_incident_days: 365, updated_at: at(-90 * DAY),
  } }), { runs: [], settings: { timezone: 'Asia/Jakarta', last_success_at: null, bucket_warning: BUCKET_WARNING } }), []);
  hub.groups = ['ungrouped', 'external'].map(group);
  hub.tags = [];
  hub.rules = RULES();
  hub.presets = PRESETS();
  hub.people.me = { id: 'usr_1', display_name: 'Ada Lovelace' };
  Object.assign(hub, { born: Date.now(), slotted: Date.now(), unread: {}, chartOf: (i) => incidentChart(hub, i), quietSince: (id) => hub.hosts.find((h) => h.id === id && h.presence.state === 'offline')?.presence.last_seen_at });
  const { move } = hub;
  hub.move = (i, status, by = hub.people.other, reason = 'manual') => {
    const [type, text] = status === 'ack' ? ['acknowledged', `Acknowledged by ${by.display_name}`] : status === 'open' ? ['reopened', `Reopened by ${by.display_name}`]
      : reason === 'out_of_scope' ? ['resolved', `${i.mount} has not been reported for 24 hours, so this alert is closed. If it comes back full, you get a new one.`]
      : reason === 'recovered' ? ['recovered', recoveredText(Date.now() - Date.parse(i.reopened_at ?? i.opened_at))] : ['resolved', `Resolved by ${by.display_name}`];
    tell(hub, i, type, text);
    if (reason === 'out_of_scope') i.lede = text;
    if (status === 'open') Object.assign(i, { reopened_at: at(), reopened_count: i.reopened_count + 1 });
    if (status !== 'ack') log(hub, status === 'open' ? 'incident_opened' : 'incident_resolved', status === 'open' ? i.severity : 'ok', i.host, `${status === 'open' ? 'Reopened' : 'Resolved'}: ${i.title}`);
    move(i, status, by, reason);
    if (status !== 'ack') settle(hub, i);
  };
  Object.defineProperty(hub, 'values', { get: () => {
    const now = (key) => hub.hosts.filter((h) => typeof h.latest?.[key] === 'number').map((h) => [h.name, h.latest[key]]);
    return { cpu: now('cpu_pct'), disk: now('disk_used_pct'), mem_available: now('mem_avail_pct'), load_per_core: hub.hosts.filter((h) => h.latest?.load15 && h.cores).map((h) => [h.name, h.latest.load15 / h.cores]) };
  }, set() {} });
  return hub;
}

const span = (ms) => [[HOUR, 'h'], [MIN, 'm'], [1000, 's']].reduce(([left, text], [size, unit]) => (left >= size ? [left % size, `${text}${Math.floor(left / size)}${unit}`] : [left, text]), [Math.max(ms, 1000), ''])[1];
export const recoveredText = (ms) => `Recovered. The alert was open for ${span(ms)}`;
const QUIET = ['recovered', 'notified', 'note', 'muted'];
const line = (i, n, ago, type, text) => ({ id: `iev_${n}`, incident_id: i.id, ts: at(-ago), type, text, hot: !QUIET.includes(type) });
export function tale(hub, i, ...steps) {
  hub.details[i.id] = { ...hub.details[i.id], timeline: steps.map(([ago, type, text], n) => line(i, steps.length - n, ago, type, text)) };
}
export const opening = (hub, i) => {
  const ago = Date.now() - Date.parse(i.opened_at);
  const sent = (hub.rules.find((r) => r.id === i.rule.id)?.channels ?? []).slice(0, i.notify_count).map((c) => [Math.max(ago - 31_000, 0), 'notified', `Alert sent to ${c.name}`]);
  return [...sent, [ago, 'opened', i.lede]];
};
export function tell(hub, i, type, text) {
  if (!hub.details[i.id]?.timeline) tale(hub, i, ...opening(hub, i));
  const { timeline } = hub.details[i.id];
  hub.details[i.id].timeline = [line(i, timeline.length + 1, 0, type, text), ...timeline];
}
export const log = (hub, kind, level, host, text) => hub.events.unshift({ id: hub.events.length + 1, ts: at(), kind, level, host: host ? { id: host.id, name: host.name } : null, text });

export function warnings(hub) {
  const works = (id) => hub.channels.some((c) => c.id === id && c.enabled && !c.last_error && !c.needs_reentry);
  const deaf = hub.hosts.length && hub.rules.some((r) => r.enabled && r.urgency === 'wake' && !r.channels.some((c) => works(c.id)));
  const beat = hub.status.heartbeat ?? {};
  const unreadable = hub.channels.some((c) => c.needs_reentry) || hub.backup?.s3_needs_reentry || hub.settings.heartbeat_needs_reentry;
  return [hub.https === false && 'public_url_not_https', unreadable && 'secrets_need_reentry', deaf && 'wake_channels_failing', hub.stale && 'backup_stale',
    hub.settings.heartbeat_url_set && beat.last_error && 'heartbeat_failing', hub.hosts.length >= hub.settings.max_hosts && 'max_hosts_reached', hub.stalling && 'hub_stalling'].filter(Boolean);
}

const event = (id, ago, kind, level, name, text) => ({ id, ts: at(-ago), kind, level, host: name ? { id: `hst_${name}`, name } : null, text });

export function asTheHub(hub) {
  const open = hub.incidents.filter((i) => i.status !== 'resolved');
  for (const i of open) {
    const offline = i.rule.kind === 'host_offline', failed = i.rule.kind === 'check_failing', words = failed ? `${i.check.name} is failing: unexpected status ${hub.checks.find((c) => c.id === i.check.id).last_result.status_code}` : i.title;
    if (!hub.events.some((e) => e.text.startsWith(words))) hub.events.push({ id: hub.events.length + 1, ts: i.opened_at, kind: offline ? 'host_offline' : failed ? 'check_state' : 'incident_opened', level: offline || failed ? 'crit' : i.severity, host: i.host, text: words });
  }
  hub.events.sort((a, b) => Date.parse(b.ts) - Date.parse(a.ts));
  for (const h of hub.hosts) {
    if (!hub.status.offline_since || h.paused || h.presence.state !== 'offline') continue;
    const mine = open.find((i) => i.host?.id === h.id);
    Object.assign(h, mine ? { status: mine.severity, status_reason: mine.title } : { status: 'pending', status_reason: silentSince(hub.status.offline_since, 'Not judged') });
  }
  const online = (id) => hub.hosts.find((h) => h.id === id && h.presence.state === 'online');
  for (const token of hub.tokens) {
    token.hosts = token.hosts.filter((x) => online(x.id));
    token.use_count = token.hosts.length;
    for (const x of token.hosts) online(x.id).created_at = x.enrolled_at;
  }
  for (const e of hub.events.filter((x) => x.kind === 'host_enrolled')) {
    const h = hub.hosts.find((x) => x.id === e.host?.id);
    if (h) h.created_at = e.ts;
  }
}

export function fire(hub, ruleId, subject, since, value, incidentId) {
  const found = hub.rules.find((r) => r.id === `rul_${ruleId}`);
  const [type, name] = subject.check ? ['check', subject.check] : ['host', subject.host];
  Object.assign(found.status, { state: 'firing', last_fired_at: at(-since), fired_slots_7d: [...new Set([...found.status.fired_slots_7d, 27])] });
  found.status.firing.push({ subject_type: type, subject_id: type === 'host' ? `hst_${name}` : null, subject_name: name, since: at(-since), value: value ?? null, incident_id: incidentId });
  hub.episodes[found.id] = [{ subject_type: type, subject_name: name, started_at: at(-since), ended_at: null, incident_id: incidentId }, ...hub.episodes[found.id] ?? []];
}

const ref = (id) => { const { name, kind } = RULES().find((r) => r.id === `rul_${id}`); return { id: `rul_${id}`, name, kind }; };
const about = (name) => ({ id: `hst_${name}`, name });

export const diskIncident = (name = 'db-1', more = {}) => incident('disk', {
  rule: ref('disk'), urgency: 'today', severity: 'warn', host: about(name), title: `${name} disk at 92%`,
  lede: `The disk on ${name} is above 90% used.`, observed_value: 92, current_value: 92, current_at: at(), mount: '/', note: `Mount: ${more.mount ?? '/'}`, clear_threshold: 80, clear_for_seconds: 120, opened_at: at(-42 * MIN), notify_count: 1, ...more,
});
export const offlineIncident = (name = 'edge-jk-1', minutes = 18, more = {}) => incident('offline', {
  rule: ref('offline'), host: about(name), title: `${name} stopped reporting`, lede: `No data from ${name} for 3m, so its metrics are unknown.`,
  metric_key: 'heartbeat', metric_label: 'Heartbeats per minute', threshold: null, observed_value: null, note: 'Expected 4 per minute', clear_count: 2, current_at: at(-minutes * MIN), opened_at: at(-(minutes - 3) * MIN), notify_count: 1, ...more,
});
export const apiIncident = (more = {}) => incident('api', {
  rule: ref('checks'), subject_type: 'check', host: null, check: { id: 'chk_api', name: 'API health' }, title: 'API health is failing', lede: 'https://api.example.com/health: unexpected status 503, 2 checks in a row.',
  metric_key: 'check_latency_ms', metric_label: 'Response time (ms)', clear_count: 2, current_at: at(-20_000), threshold: null, observed_value: null, opened_at: at(-25 * MIN), notify_count: 1, ...more,
});

export function certIncident(expires, more = {}) {
  const day = new Date(expires + ZONE_MS), named = `${day.getUTCDate()} ${day.toLocaleString('en-US', { month: 'short', timeZone: 'UTC' })}`;
  return incident('cert', { rule: ref('cert'), urgency: 'today', severity: 'warn', subject_type: 'check', host: null, check: { id: 'chk_website', name: 'Website' }, title: `Website certificate expires ${named}`, lede: 'The TLS certificate of Website has fewer than 14 days left.', metric_key: null, metric_label: null, threshold: null, observed_value: null, ...more });
}

export function failing(c, more = {}) {
  return Object.assign(c, { status: 'crit', state_since: at(-25 * MIN), last_result: tried({ ok: false, error: 'status', status_code: 503, latency_ms: 61 }), uptime: { pct_24h: 98.2, pct_7d: 99.1, pct_90d: 98.9 }, ...more });
}

export const days = (today, partial = Infinity) => Array.from({ length: 90 }, (_, i) => ({ day: at((i - 89) * DAY).slice(0, 10), state: i < 30 ? 'no_data' : i === 89 ? today : i % partial === 7 ? 'partial' : 'ok' }));

export function lived() {
  const hub = emptyHub();
  hub.settings.quiet_enabled = true;
  hub.groups = Object.keys(GROUPS).map(group);
  hub.tags = [{ id: 'tag_1', name: 'db', host_count: 0, created_at: at(-90 * DAY) }, { id: 'tag_2', name: 'public', host_count: 0, created_at: at(-90 * DAY) }];
  hub.hosts = FLEET();
  const [, , db, , , edge] = hub.hosts;
  fillDisk(db, 92);
  silent(edge, 18);
  Object.assign(db, { status: 'warn', status_reason: 'db-1 disk at 92%', open_incident_count: 1 });
  edge.open_incident_count = 1;
  hub.channels = CHANNELS();
  const refs = hub.channels.map(({ id, name, type }) => ({ id, name, type }));
  hub.rules.forEach((r) => { r.channels = { wake: refs.slice(0, 1), today: [...refs], log: [] }[r.urgency]; });
  hub.rules.find((r) => r.id === 'rul_disk').runbook = '- Run `df -h`\n- Run `du -sh /var/* | sort -h`\n- Rotate or delete old logs';
  hub.checks = CHECKS();
  failing(hub.checks[1]);
  hub.checks.forEach((c) => { hub.history[c.id] = days('ok'); });
  hub.history.chk_api = days('down', 31);
  hub.incidents = [
    diskIncident(),
    offlineIncident(),
    apiIncident({ status: 'ack', acked_at: at(-6 * MIN), acked_by: { id: 'usr_2', display_name: 'Grace Hopper' } }),
    diskIncident('build-1', { id: 'inc_build', status: 'resolved', title: 'build-1 disk at 93%', observed_value: 93, current_value: undefined, current_at: undefined, opened_at: at(-26 * HOUR), resolved_at: at(-25 * HOUR), resolve_reason: 'recovered' }),
    certIncident(Date.now() + 9 * DAY, { status: 'resolved', opened_at: at(-4 * DAY), resolved_at: at(-3 * DAY), resolved_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, resolve_reason: 'manual' }),
  ];
  hub.incidents.slice(0, 2).forEach((i) => tale(hub, i, ...opening(hub, i)));
  tale(hub, hub.incidents[2], [6 * MIN, 'acknowledged', 'Acknowledged by Grace Hopper'], ...opening(hub, hub.incidents[2]));
  tale(hub, hub.incidents[3], [25 * HOUR, 'recovered', recoveredText(HOUR)], ...opening(hub, hub.incidents[3]));
  tale(hub, hub.incidents[4], [3 * DAY, 'resolved', 'Resolved by Ada Lovelace'], ...opening(hub, hub.incidents[4]));
  for (const [ruleId, subject_type, subject_name, started, ended, incident_id] of [['disk', 'host', 'build-1', 26 * HOUR, 25 * HOUR, 'inc_build'], ['cert', 'check', 'Website', 4 * DAY, 3 * DAY, 'inc_cert']]) {
    hub.episodes[`rul_${ruleId}`] = [{ subject_type, subject_name, started_at: at(-started), ended_at: at(-ended), incident_id }];
    Object.assign(hub.rules.find((r) => r.id === `rul_${ruleId}`).status, { last_fired_at: at(-started), fired_slots_7d: [27 - Math.floor(started / (6 * HOUR))] });
  }
  fire(hub, 'disk', { host: 'db-1' }, 40 * MIN, 92, 'inc_disk');
  fire(hub, 'offline', { host: 'edge-jk-1' }, 15 * MIN, null, 'inc_offline');
  fire(hub, 'checks', { check: 'API health' }, 25 * MIN, null, 'inc_api');
  hub.events = [
    event(5, 15 * MIN, 'host_offline', 'crit', 'edge-jk-1', 'edge-jk-1 stopped reporting'),
    event(4, 25 * MIN, 'check_state', 'crit', null, 'API health is failing: unexpected status 503'),
    event(3, 42 * MIN, 'incident_opened', 'warn', 'db-1', 'db-1 disk at 92%'),
    event(2, 25 * HOUR, 'incident_resolved', 'ok', 'build-1', 'Resolved: build-1 disk at 93%'),
    event(1, 5 * DAY, 'host_enrolled', 'info', 'build-1', 'build-1 enrolled'),
  ];
  hub.runs = nightly();
  hub.backup.last_success_at = hub.runs[0].finished_at;
  hub.settings.heartbeat_url_set = true;
  hub.settings.updated_at = at(-60 * DAY);
  hub.status.heartbeat = { last_ok_at: at(-40_000) };
  accounts(hub);
  hub.onboarding = { host_added: true, channel_tested: true, heartbeat_configured: true, s3_configured: false, backup_succeeded: true };
  hub.dismissed = at(-50 * DAY);
  return hub;
}

const AGENTS = {
  mac: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36',
  iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1',
};
const by = (n, name) => ({ id: `usr_${n}`, display_name: name });
function accounts(hub) {
  hub.email = 'ada@example.com';
  hub.users = [
    person(1, 'Ada Lovelace', { role: 'admin', created_via: 'bootstrap', created_at: at(-90 * DAY) }),
    person(2, 'Grace Hopper', { role: 'admin', last_login_at: at(-3 * HOUR) }),
    person(3, 'Alan Turing', { last_login_at: at(-6 * DAY) }),
    person(4, 'Barbara Liskov', { disabled_at: at(-9 * DAY), last_login_at: at(-12 * DAY) }),
  ];
  hub.sessions = [
    browserSession('here', { current: true, user_agent: AGENTS.mac, ip: '203.0.113.5', created_at: at(-2 * DAY) }),
    browserSession('phone', { user_agent: AGENTS.iphone, ip: '198.51.100.4', last_seen_at: at(-3 * MIN) }),
    browserSession('office', { last_seen_at: at(-3 * DAY), created_at: at(-12 * DAY) }),
  ];
  hub.apiTokens = [
    apiToken('grafana', { name: 'Grafana', last_used_at: at(-2 * MIN), expires_at: null }),
    apiToken('deploy', { name: 'Deploy script', scope: 'write', effective_scope: 'write', last_used_at: at(-2 * DAY), expires_at: at(20 * DAY) }),
    apiToken('old', { name: 'Laptop', expires_at: at(-4 * DAY), created_at: at(-40 * DAY) }),
    apiToken('grace', { name: 'Status page', user_id: 'usr_2', last_used_at: at(-HOUR) }),
  ];
  hub.invites = [
    invite('sam', { email: 'sam@example.com' }),
    invite('open', { role: 'admin', created_by: by(2, 'Grace Hopper') }),
    invite('alan', { status: 'used', used_at: at(-30 * DAY), used_by: by(3, 'Alan Turing'), created_at: at(-31 * DAY) }),
    invite('late', { email: 'linus@example.com', status: 'expired', created_at: at(-20 * DAY), expires_at: at(-13 * DAY) }),
    invite('gone', { email: 'edsger@example.com', status: 'revoked', created_by: by(4, 'Barbara Liskov'), created_at: at(-15 * DAY) }),
  ];
}

const wave = (seed, i) => Math.sin(i / 6 + seed) * 6 + Math.sin(i / 2.3 + seed * 3) * 3;
export function history(hub) {
  hub.metricSeries = (id, name, points, step, mounted) => {
    const h = hub.hosts.find((x) => x.id === id), end = Date.now();
    const last = h?.latest ?? reading();
    const one = name.startsWith('disk') && mounted != null ? last.disks.find((d) => d.mount === mounted) : null;
    const now = one ? one.used_pct : { cpu_pct: last.cpu_pct, mem_used_pct: last.mem_used_pct, disk_used_pct: last.disk_used_pct, net_rx_bps: last.net_rx_bps, net_tx_bps: last.net_tx_bps }[name];
    const seed = [...id].reduce((sum, c) => sum + c.charCodeAt(0), name.length);
    const scale = name.startsWith('net') ? now / 40 : 1;
    const until = h?.presence.state === 'offline' ? Date.parse(h.presence.last_seen_at) : h?.presence.state === 'never_seen' ? 0 : end;
    const born = Math.max(h ? Date.parse(h.created_at) : 0, one ? end - 72 * HOUR : 0);
    const raised = name === 'disk_used_pct' && hub.incidents.find((i) => i.host?.id === id && i.metric_key === 'disk' && i.mount === (mounted ?? '/') && i.status !== 'resolved' && i.current_value != null);
    const usual = (i) => Math.max(0, Math.round((now + (wave(seed, i) - wave(seed, points - 1)) * (name === 'disk_used_pct' ? scale / 20 : scale)) * 10) / 10);
    const line = raised && curve(hub, raised);
    const [from, to] = hub.gap ?? [1, 1];
    return Array.from({ length: points }, (_, i) => {
      const t = end - (points - i) * step;
      if (t > until || t + step < born || i >= from * points && i < to * points) return null;
      return i === points - 1 ? now : line ? line(t) : usual(i);
    });
  };
}

export function responses(hub) {
  hub.checkSeries = (c, points) => {
    const usual = c.last_result?.ok ? c.last_result.latency_ms : 60;
    return Array.from({ length: points }, (_, i) => (c.last_result ? Math.max(1, Math.round(usual * (0.9 + (wave(c.id.length, i) + 9) / 90))) : null));
  };
  hub.checkSummary = (checks, range) => {
    const mean = (values) => (values.length ? Math.round(values.reduce((a, b) => a + b, 0) / values.length * 100) / 100 : null);
    const times = checks.filter((c) => c.last_result?.ok).map((c) => c.last_result.latency_ms).sort((a, b) => a - b);
    const since = Date.now() - { '24h': DAY, '7d': 7 * DAY, '90d': 90 * DAY }[range];
    return { range, checks: checks.length, uptime_pct: mean(checks.map((c) => c.uptime[`pct_${range}`]).filter((v) => v !== null)), median_response_ms: times[Math.floor(times.length / 2)] ?? null, failing_now: checks.filter((c) => c.status === 'crit').length,
      incidents: hub.incidents.filter((i) => checks.some((c) => c.id === i.check?.id) && Date.parse(i.opened_at) > since).length };
  };
}

const anchors = new WeakMap();
function near(thing, values) {
  if (!anchors.has(thing)) anchors.set(thing, values);
  return Object.fromEntries(Object.entries(anchors.get(thing)).map(([key, value]) => [key, Math.round(value * (0.92 + Math.random() * 0.16))]));
}
const send = (hub, event, data) => hub.streams.at(-1)?.open && hub.push(event, data);

const WEEK = 7 * DAY, SLOT = 6 * HOUR;
function nights(hub) {
  const [latest] = hub.runs;
  if (!hub.backup.enabled || latest?.status === 'running' || hub.stale && latest && hub.born - Date.parse(latest.started_at) > 36 * HOUR) return;
  const since = Math.max(hub.born, latest ? Date.parse(latest.started_at) : 0);
  const missed = Array.from({ length: hub.backup.keep_count }, (_, n) => wall(3, hub.backup.keep_count - 1 - n)).filter((night) => Date.parse(night) > since);
  if (!missed.length) return;
  const { status = 'ok', error = null, size_bytes = 2_430_000, sha256 = 'b'.repeat(64), downloadable = true, s3_status = 'none' } = latest ?? {};
  for (const night of missed) hub.runs.unshift(run(`night${Date.parse(night)}`, { status, error, size_bytes, sha256, downloadable, s3_status, started_at: night, finished_at: night }));
  hub.runs.length = Math.min(hub.runs.length, hub.backup.keep_count);
  if (status === 'ok') {
    hub.backup.last_success_at = missed.at(-1);
    hub.onboarding.backup_succeeded = true;
  }
  send(hub, 'hub.status_changed', {});
}

function pass(hub) {
  const now = Date.now(), today = at().slice(0, 10);
  for (const h of hub.hosts) {
    const [, words] = h.status_reason?.match(/^(No heartbeat|Not judged) since /) ?? [];
    if (h.presence.state === 'offline' && words) h.status_reason = silentSince(words === 'Not judged' ? hub.status.offline_since ?? h.presence.last_seen_at : h.presence.last_seen_at, words);
  }
  for (const [id, bar] of Object.entries(hub.history)) {
    const c = hub.checks.find((x) => `${x.id}` === id);
    while (bar.at(-1).day < today) bar.push({ day: new Date(Date.parse(bar.at(-1).day) + DAY).toISOString().slice(0, 10), state: c?.paused ? 'no_data' : c?.status === 'crit' ? 'down' : 'ok' });
    bar.splice(0, bar.length - 90);
  }
  const slots = Math.floor((now - hub.slotted) / SLOT);
  hub.slotted += slots * SLOT;
  for (const { status } of hub.rules) {
    status.fired_slots_7d = status.fired_slots_7d.map((slot) => slot - slots).filter((slot) => slot >= 0);
    if (status.muted_until && Date.parse(status.muted_until) <= now) Object.assign(status, { muted_until: null, state: status.firing.length ? 'firing' : 'ok' });
  }
  for (const w of hub.windows) {
    while (w.kind === 'weekly' && w.next_runs.every((r) => Date.parse(r.ends_at) <= now)) w.next_runs = w.next_runs.map((r) => ({ starts_at: new Date(Date.parse(r.starts_at) + WEEK).toISOString(), ends_at: new Date(Date.parse(r.ends_at) + WEEK).toISOString() }));
    w.active_now = w.enabled && w.next_runs.some((r) => Date.parse(r.starts_at) <= now && Date.parse(r.ends_at) > now);
  }
  for (const i of hub.incidents) {
    if (i.muted_until && Date.parse(i.muted_until) <= now) i.muted_until = null;
    i.in_maintenance &&= hub.windows.some((w) => w.active_now);
    if (i.status === 'resolved') continue;
    const unread = Date.parse(hub.unread[i.id]);
    if (now - unread >= DAY) {
      const closed = new Date(unread + DAY).toISOString();
      hub.move(i, 'resolved', null, 'out_of_scope');
      i.resolved_at = hub.details[i.id].timeline[0].ts = hub.events[0].ts = closed;
      continue;
    }
    if (i.check) i.current_at = hub.checks.find((c) => c.id === i.check.id)?.last_checked_at ?? i.current_at;
    else if (i.current_value != null && hub.hosts.find((h) => h.id === i.host?.id)?.presence.state === 'online') i.current_at = at();
  }
  if (hub.status.heartbeat?.last_error) hub.status.heartbeat.last_error_at = at(-20_000);
}

export function tick(hub) {
  const now = at();
  if (hub.streams.at(-1)?.open) hub.streams.at(-1).write(': ping\n\n');
  for (const h of hub.hosts) {
    if (h.presence.state !== 'online') continue;
    h.presence.last_seen_at = now;
    if (!h.latest) continue;
    const { cpu_pct, net_rx_bps, net_tx_bps, sampled_at } = h.latest;
    h.latest.uptime_seconds += Math.round((Date.parse(now) - Date.parse(sampled_at)) / 1000);
    h.latest.sampled_at = now;
    if (h.paused) continue;
    Object.assign(h.latest, cpu_pct === null || net_rx_bps === null ? {} : near(h.latest, { cpu_pct, net_rx_bps, net_tx_bps }));
    send(hub, 'host.updated', { host_id: h.id, status: h.status, status_reason: h.status_reason, presence_state: h.presence.state, latest: h.latest });
  }
  for (const c of hub.checks) {
    if (c.paused || !c.last_result || c.config_error || Date.now() - Date.parse(c.last_checked_at) < c.interval_seconds * 1000) continue;
    Object.assign(c, { last_checked_at: now, last_result: { ...c.last_result, ts: now, ...(c.last_result.ok ? near(c, { latency_ms: c.last_result.latency_ms }) : {}) } });
    send(hub, 'check.updated', { check_id: c.id, status: c.status, last_result: c.last_result });
  }
  const running = hub.runs.find((r) => r.status === 'running' && !r.stuck && Date.now() - Date.parse(r.started_at) > 4000);
  if (running) {
    Object.assign(running, { status: 'ok', finished_at: now, size_bytes: 2_430_000, sha256: 'b'.repeat(64), downloadable: true });
    Object.assign(hub.backup, { last_success_at: now, last_error: null, last_error_at: null });
    Object.assign(hub.onboarding, { backup_succeeded: true });
    hub.stale = false;
    send(hub, 'hub.status_changed', {});
  }
  nights(hub);
  pass(hub);
  if (hub.status.heartbeat?.last_ok_at && !hub.status.heartbeat.last_error && !hub.status.heartbeat.skipped_reason) hub.status.heartbeat.last_ok_at = now;
}

export function enroll(hub, token, name) {
  const taken = new Set(hub.hosts.map((h) => h.name));
  for (let n = 1; !name || taken.has(name); n++) name = `web-${n}`;
  const h = unseen(server(name, { group: 'ungrouped', role: null, address: '203.0.113.30', region: null }));
  if (token.default_group) h.group = { id: token.default_group.id, name: token.default_group.name };
  hub.hosts.push(h);
  token.hosts.push({ id: h.id, name, enrolled_at: at(), first_seen_at: null, status: 'pending' });
  token.use_count += 1;
  token.last_used_at = at();
  hub.onboarding.host_added = true;
  send(hub, 'host.created', { host_id: h.id, name });
  return h;
}

export function report(hub, token, h) {
  Object.assign(h, server(h.name, { role: null, region: null, address: h.address, cpu: 6, mem: 22, disk: 18, load: 0.08, days: 0 }), { group: h.group, created_at: h.created_at });
  Object.assign(token.hosts.find((x) => x.id === h.id), { first_seen_at: at(), status: 'ok' });
  send(hub, 'host.updated', { host_id: h.id, status: h.status, status_reason: null, presence_state: 'online', latest: h.latest, edited: true });
}
