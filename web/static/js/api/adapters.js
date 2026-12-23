/** Turns API objects into the shapes the render functions read. */

/** @typedef {import('../../../tools/api').components['schemas']['Host']} Host */
/** @typedef {import('../../../tools/api').components['schemas']['HubEvent']} HubEvent */
/** @typedef {import('../../../tools/api').components['schemas']['User']} User */

const DAY_MS = 86400000;

/** @type {Map<string, Intl.DateTimeFormat>} */
const wallFormats = new Map();

/** The wall-clock time in a zone, as milliseconds since the epoch read as if it were UTC. @param {number} at @param {string} zone */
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

/**
 * `id` is the host's unique name, which is what the render functions show and put in the address.
 * @param {Host} host @param {{now: () => number, zone: string}} clock
 */
function hostRow(host, {now, zone}) {
  const {presence} = host;
  const silent = host.paused ? 'Paused' : presence.state === 'never_seen' ? 'Waiting for first heartbeat' : '';
  const latest = silent || presence.state === 'offline' ? null : host.latest;
  const seen = presence.last_seen_at ? Date.parse(presence.last_seen_at) : null;
  const rate = latest ? (latest.net_rx_bps ?? 0) + (latest.net_tx_bps ?? 0) : null;
  return {
    id: host.name,
    group: host.group.name,
    role: host.role ?? '',
    region: [host.region, host.provider].filter(Boolean).join(' · '),
    ip: host.address ?? '',
    os: host.os ?? '',
    cores: host.cores ?? null,
    ram: host.ram_total_bytes ? Math.round(host.ram_total_bytes / 2 ** 30) : null,
    cpu: latest?.cpu_pct ?? null,
    mem: latest?.mem_used_pct ?? null,
    disk: latest?.disk_used_pct ?? null,
    load: latest?.load15 ?? null,
    net: rate == null ? null : Math.round(rate * 8 / 1e6),
    uptime: uptimeText(latest?.uptime_seconds),
    status: host.status,
    alert: host.status_reason ?? undefined,
    note: silent,
    get silentFor() { return seen == null ? '' : durationText(now() - seen); },
    lastReport: seen == null ? '' : clockText(seen, zone),
  };
}

/** @param {HubEvent} event @param {string} zone */
const eventRow = (event, zone) => [clockText(Date.parse(event.ts), zone), event.level.toUpperCase(), event.host?.name ?? '', event.text];

/** @param {User} user */
const teamOf = (user) => ({name: user.display_name, oncall: '', role: user.role, initials: user.display_name.split(/\s+/).filter(Boolean).slice(0, 2).map((w) => [...w][0]).join('').toUpperCase()});
