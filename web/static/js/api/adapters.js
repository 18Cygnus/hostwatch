/** @typedef {import('../../../tools/api').components['schemas']['Host']} Host */
/** @typedef {import('../../../tools/api').components['schemas']['HubEvent']} HubEvent */
/** @typedef {import('../../../tools/api').components['schemas']['User']} User */

/** @type {Map<string, Intl.DateTimeFormat>} */
const wallFormats = new Map();

/** @param {number} at @param {string} zone */
function wallTime(at, zone) {
  const format = wallFormats.get(zone) ?? new Intl.DateTimeFormat('en-US', {timeZone: zone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric'});
  wallFormats.set(zone, format);
  const parts = Object.fromEntries(format.formatToParts(at).map((p) => [p.type, Number(p.value)]));
  return Date.UTC(parts.year, parts.month - 1, parts.day, parts.hour, parts.minute, parts.second) + (at % 1000);
}

/** @param {string} zone */
function zoneName(zone) {
  return new Intl.DateTimeFormat('en-ID', {timeZone: zone, timeZoneName: 'short'}).formatToParts(0).find((p) => p.type === 'timeZoneName')?.value ?? zone;
}

/** @param {number} at @param {string} zone */
const clockText = (at, zone) => new Date(wallTime(at, zone)).toISOString().slice(11, 19);

/** @param {number} ms */
function durationText(ms) {
  const minutes = Math.floor(ms / 60000);
  return minutes < 1 ? '<1 min' : minutes < 60 ? `${minutes} min` : minutes < 1440 ? `${Math.floor(minutes / 60)} h` : `${Math.floor(minutes / 1440)} d`;
}

/** @param {number | null | undefined} seconds */
const uptimeText = (seconds) => seconds == null ? '—' : `${Math.floor(seconds / 86400)}d ${Math.floor(seconds % 86400 / 3600)}h`;

/** @param {number} bytes */
const megabits = (bytes) => bytes * 8 / 1e6;

/** @param {number} mbps @returns {[number, string]} */
const rate = (mbps) => mbps > 0 && mbps < 0.9995 ? [Math.round(mbps * 1000), 'kb/s'] : [Math.round(mbps), 'Mb/s'];

/** @param {number} bytes */
const gigabytes = (bytes) => +(bytes / 2 ** 30).toFixed(1);

/** @param {Host} host @param {{now: () => number, zone: string}} clock */
function hostRow(host, {now, zone}) {
  const {presence} = host;
  const waiting = host.paused ? 'Paused' : presence.state === 'never_seen' ? 'Waiting for first heartbeat' : '';
  const latest = waiting || presence.state === 'offline' ? null : host.latest;
  const silent = waiting || (presence.state === 'online' && !latest ? 'No data' : '');
  const mount = latest?.disk_worst_mount ?? 'Disk', used = latest?.disk_used_bytes, total = latest?.disk_total_bytes, rx = latest?.net_rx_bps, tx = latest?.net_tx_bps;
  const seen = presence.last_seen_at ? Date.parse(presence.last_seen_at) : null;
  return {
    id: host.id,
    name: host.name,
    interval: presence.reported_interval_seconds ?? null,
    paused: host.paused,
    createdAt: Date.parse(host.created_at),
    group: host.group.name,
    role: host.role ?? '',
    region: [host.region, host.provider].filter(Boolean).join(' · '),
    city: host.region ?? '',
    ip: host.address ?? '',
    os: host.os ?? '',
    cores: host.cores ?? null,
    ram: host.ram_total_bytes ? gigabytes(host.ram_total_bytes) : null,
    cpu: latest?.cpu_pct ?? null,
    mem: latest?.mem_used_pct ?? null,
    memUsed: latest?.mem_total_bytes != null && latest.mem_available_bytes != null ? (latest.mem_total_bytes - latest.mem_available_bytes) / 2 ** 30 : null,
    disk: latest?.disk_used_pct ?? null,
    load: latest?.load15 ?? null,
    net: rx == null && tx == null ? null : megabits((rx ?? 0) + (tx ?? 0)),
    egress: tx == null ? null : megabits(tx),
    netHint: rx == null && tx == null ? '' : `in ${rate(megabits(rx ?? 0)).join(' ')} · out ${rate(megabits(tx ?? 0)).join(' ')}`,
    diskHint: used == null || !total ? '' : `${mount.length > 24 ? '…' + mount.slice(-23) : mount} · ${gigabytes(used)} of ${gigabytes(total)} GB`,
    uptime: uptimeText(latest?.uptime_seconds),
    status: host.status,
    alert: host.status_reason ?? undefined,
    noData: !latest,
    note: silent,
    get silentFor() { return seen == null ? '' : durationText(now() - seen); },
    lastReport: seen == null ? '' : clockText(seen, zone),
    skew: presence.clock_skewed && presence.clock_skew_ms ? {ahead: presence.clock_skew_ms > 0, by: durationText(Math.abs(presence.clock_skew_ms)), refused: presence.clock_skew_ms > 600000} : null,
  };
}

/** @param {HubEvent} event @param {string} zone */
const eventRow = (event, zone) => [clockText(Date.parse(event.ts), zone), event.level.toUpperCase(), event.host?.id ?? '', event.text, event.host?.name ?? ''];

/** @param {User} user */
const teamOf = (user) => ({name: user.display_name, oncall: '', role: user.role, initials: user.display_name.split(/\s+/).filter(Boolean).slice(0, 2).map((w) => [...w][0]).join('').toUpperCase()});
