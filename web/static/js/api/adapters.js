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
const rate = (mbps) => mbps >= 999.5 ? [+(mbps / 1000).toFixed(mbps < 9950 ? 1 : 0), 'Gb/s'] : mbps > 0 && mbps < 0.9995 ? [Math.round(mbps * 1000), 'kb/s'] : [Math.round(mbps), 'Mb/s'];

/** @param {number} bytes */
const gigabytes = (bytes) => +(bytes / 2 ** 30).toFixed(1);

/** @param {number} pct */
const asDf = (pct) => Math.ceil(pct - 1e-9);

/** @param {string} mount */
const shortMount = (mount) => mount.length > 24 ? '…' + mount.slice(-23) : mount;

/** @param {number} seconds */
function timeLeft(seconds) {
  if (seconds < 600) return 'under 10 minutes';
  if (seconds < 7200) return `~${10 * Math.round(seconds / 600)} minutes`;
  return seconds < 48 * 3600 ? `~${Math.round(seconds / 3600)} hours` : `~${Math.round(seconds / 86400)} days`;
}

/** @param {Host['latest']} latest @param {string} shown @param {string[]} off */
function fullSaid(latest, shown, off) {
  let first = null;
  for (const disk of latest?.disks ?? []) {
    if ((disk.file_manager || off.includes(disk.mount)) && disk.mount !== shown) continue;
    if (disk.full_in_seconds != null && disk.full_in_seconds <= 30 * 86400 && disk.full_in_seconds < (first?.full_in_seconds ?? Infinity)) first = disk;
  }
  if (first?.full_in_seconds == null) return '';
  const left = first.full_in_seconds === 0 ? 'almost no space left' : `full in ${timeLeft(first.full_in_seconds)}`;
  return `${first.mount === shown ? '' : `${shortMount(first.mount)} `}${left}`;
}

const DISK_LIMIT = 85;
const BOOT_MOUNTS = ['/boot', '/boot/efi'];

/** @param {number} used @param {number} total */
function usedOf(used, total) {
  const [unit, name] = total >= 2 ** 40 ? [2 ** 40, 'TB'] : total >= 2 ** 30 ? [2 ** 30, 'GB'] : [2 ** 20, 'MB'];
  const [a, b] = [used, total].map((bytes) => +(bytes / unit).toFixed(name === 'MB' ? 0 : 1));
  return `${a} of ${b} ${name}`;
}

/** @param {Host['latest']} latest @param {string[]} unwatched */
function diskList(latest, unwatched) {
  return (latest?.disks ?? []).map((disk) => {
    const quiet = !!disk.file_manager, off = !quiet && unwatched.includes(disk.mount), pct = asDf(disk.used_pct);
    return {mount: disk.mount, total: disk.total_bytes, name: shortMount(quiet ? disk.mount.slice(disk.mount.lastIndexOf('/') + 1) : disk.mount), pct, quiet, off,
      over: !quiet && !off && pct >= DISK_LIMIT, size: usedOf(disk.used_bytes, disk.total_bytes), full: fullSaid(latest, disk.mount, unwatched)};
  });
}

/** @param {ReturnType<typeof diskList>} disks @param {string} worst */
function diskRows(disks, worst) {
  const counted = disks.filter((disk) => disk.over || !BOOT_MOUNTS.includes(disk.mount));
  return counted.length > 1 ? disks : BOOT_MOUNTS.includes(worst) || disks.some((disk) => disk.off) ? counted : [];
}

/** @param {Host} host @param {{now: () => number, zone: string}} clock */
function hostRow(host, {now, zone}) {
  const {presence} = host;
  const unjudged = presence.state === 'offline' && host.status === 'pending' ? host.status_reason ?? '' : '';
  const waiting = host.paused ? 'Paused' : presence.state === 'never_seen' ? 'Waiting for first heartbeat' : unjudged;
  const latest = waiting || presence.state === 'offline' ? null : host.latest;
  const silent = waiting || (presence.state === 'online' && !latest ? 'No data' : '');
  const mount = latest?.disk_worst_mount ?? 'Disk', used = latest?.disk_used_bytes, total = latest?.disk_total_bytes, rx = latest?.net_rx_bps, tx = latest?.net_tx_bps;
  const seen = presence.last_seen_at ? Date.parse(presence.last_seen_at) : null;
  const unwatched = host.alerts_off_mounts ?? [];
  const full = fullSaid(latest, mount, unwatched), all = diskList(host.latest, unwatched), disks = diskRows(all, host.latest?.disk_worst_mount ?? ''), hint = disks.length === 1 && disks[0];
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
    disk: latest?.disk_used_pct == null ? null : asDf(latest.disk_used_pct),
    load: latest?.load15 ?? null,
    net: rx == null && tx == null ? null : megabits((rx ?? 0) + (tx ?? 0)),
    egress: tx == null ? null : megabits(tx),
    netHint: rx == null && tx == null ? '' : `in ${rate(megabits(rx ?? 0)).join(' ')} · out ${rate(megabits(tx ?? 0)).join(' ')}`,
    diskHint: hint ? `${hint.name} · ${hint.size}${hint.full && ` · ${hint.full}`}` : used == null || !total ? '' : `${shortMount(mount)} · ${gigabytes(used)} of ${gigabytes(total)} GB${full && ` · ${full}`}`,
    disks,
    allDisks: all,
    unwatched,
    uptime: uptimeText(latest?.uptime_seconds),
    status: host.status,
    alert: unjudged ? undefined : host.status_reason ?? undefined,
    noData: !latest,
    note: silent,
    get silentFor() { return seen == null ? '' : durationText(now() - seen); },
    lastReport: seen == null ? '' : `${now() - seen < 86_400_000 ? '' : `${new Intl.DateTimeFormat('en-GB', {timeZone: zone, day: 'numeric', month: 'short', ...now() - seen > 365 * 86_400_000 && {year: 'numeric'}}).format(seen)} `}${clockText(seen, zone)}`,
    skew: presence.clock_skewed && presence.clock_skew_ms ? {ahead: presence.clock_skew_ms > 0, by: durationText(Math.abs(presence.clock_skew_ms)), refused: presence.clock_skew_ms > 600000} : null,
  };
}

/** @param {HubEvent} event @param {string} zone */
const eventRow = (event, zone) => [clockText(Date.parse(event.ts), zone), event.level.toUpperCase(), event.host?.id ?? '', event.text, event.host?.name ?? ''];

/** @param {User} user */
const teamOf = (user) => ({name: user.display_name, oncall: '', role: user.role, initials: user.display_name.split(/\s+/).filter(Boolean).slice(0, 2).map((w) => [...w][0]).join('').toUpperCase()});

/** @typedef {import('../../../tools/api').components['schemas']['IncidentEvent']} IncidentEvent */

const TICKS = {runbook_checked: 'checked', runbook_unchecked: 'unchecked'};

/** @param {IncidentEvent[]} run @returns {IncidentEvent[]} */
function tickedLine(run) {
  if (run.length === 1) return run;
  const newest = new Map(), oldest = new Map();
  for (const event of run) {
    const step = Number(/\d+/.exec(event.text ?? '')?.[0]);
    if (!newest.has(step)) newest.set(step, event.type);
    oldest.set(step, event.type);
  }
  const said = Object.entries(TICKS).flatMap(([type, word]) => {
    const steps = [...newest.keys()].filter((step) => newest.get(step) === type && oldest.get(step) === type).sort((a, b) => a - b);
    return steps.length ? [`step${steps.length > 1 ? 's' : ''} ${steps.join(', ')} ${word}`] : [];
  }).join(', ');
  return said ? [{...run[0], text: `S${said.slice(1)} by ${run[0].actor_label}`}] : [];
}

/** @param {IncidentEvent[]} events */
function timelineRows(events) {
  /** @type {{by: string | null | undefined, run: IncidentEvent[]}[]} */
  const runs = [];
  for (const event of events) {
    const by = event.type && event.type in TICKS ? `${event.actor?.id} ${event.actor_label}` : null;
    const last = runs.at(-1);
    if (by && last?.by === by) last.run.push(event);
    else runs.push({by, run: [event]});
  }
  return runs.flatMap(({run}) => tickedLine(run));
}

/** @typedef {import('../../../tools/api').components['schemas']['AlertRule']} AlertRule */
/** @typedef {import('../../../tools/api').components['schemas']['Channel']} Channel */
/** @typedef {string | {t: string} | {k: string, v: number, u: string}} Token */
/** @typedef {{now: number, hosts: Map<string, {name: string}>, checks: Map<string, {name: string}>, groups: {id: string, name: string}[], silent: Set<string>}} RuleContext */

const METRIC_WORDS = {cpu: 'CPU', disk: 'disk used', mem_available: 'available memory'};

/** @param {number} seconds */
const minutesOf = (seconds) => +(seconds / 60).toFixed(2);

/** @param {number} value @param {number | null | undefined} threshold @param {boolean} disk */
function nearText(value, threshold, disk) {
  if (threshold == null || Math.abs(value - threshold) >= 1) return String(disk ? asDf(value) : Math.round(value));
  if (value === threshold) return String(value);
  let places = 1;
  while (places < 6 && Number(value.toFixed(places)) === threshold) places++;
  return value.toFixed(places);
}

/** @param {AlertRule['scope']} scope @param {string} kind @param {RuleContext} context */
function scopeText(scope, kind, {hosts, groups, checks}) {
  const everything = kind === 'check_failing' ? ['All checks', 'any check'] : kind === 'cert_expiry' ? ['All HTTPS checks', 'any HTTPS check'] : ['All hosts', 'any host'];
  if (scope.type === 'all') return {label: everything[0], said: everything[1]};
  if (scope.type === 'group') {
    const name = groups.find((g) => g.id === scope.id)?.name ?? 'A deleted group';
    return {label: name, said: `group ${name}`};
  }
  const named = scope.type === 'check' ? checks.get(scope.id ?? '')?.name : undefined;
  const label = scope.type === 'host' ? hosts.get(scope.id ?? '')?.name ?? 'A deleted host' : scope.type === 'check' ? named ?? 'A deleted check' : 'This hub';
  return {label, said: scope.type === 'host' || named ? label : label.toLowerCase()};
}

/** @param {AlertRule} rule @param {string} scope @returns {Token[]} */
function ruleSentence(rule, scope) {
  const p = /** @type {any} */ (rule.params), minutes = minutesOf(rule.for_seconds);
  if (rule.kind !== 'host_offline' && !Object.keys(p).length) return ['The saved settings of this rule cannot be read. Edit it to set them again.'];
  switch (rule.kind) {
    case 'host_offline':
      return ['No data from the agent for', {k: 'for', v: minutes, u: 'min'}, 'on', {t: scope}];
    case 'check_failing':
      return [{k: 'consecutive_failures', v: p.consecutive_failures, u: 'failed check|failed checks'}, 'in a row on', {t: scope}, '· recovers after', {k: 'recover_passes', v: p.recover_passes, u: 'pass|passes'}];
    case 'metric_threshold': {
      const below = p.operator === 'below';
      /** @type {Token[]} */
      const clears = p.clear_threshold == null ? ['Clears as soon as it is back.'] : [below ? 'Clears above' : 'Clears below', {k: 'clear_threshold', v: p.clear_threshold, u: '%'}, '.'];
      return ['When', {t: METRIC_WORDS[/** @type {keyof typeof METRIC_WORDS} */ (p.metric)]}, below ? 'is under' : 'is above', {k: 'threshold', v: p.threshold, u: '%'}, 'for', {k: 'for', v: minutes, u: 'min'}, 'on', {t: scope}, '.', '\n', ...clears];
    }
    case 'disk_forecast':
      return ['A disk is full within', {k: 'fills_within_hours', v: p.fills_within_hours, u: 'h'}, 'at the current rate, only once it is above', {k: 'only_above_pct', v: p.only_above_pct, u: '%'}, 'on', {t: scope}];
    case 'cert_expiry':
      return ['Under', {k: 'days_below', v: p.days_below, u: 'day|days'}, 'left on a certificate of', {t: scope}];
    case 'host_rebooted':
      return ['Uptime under', {k: 'uptime_below_minutes', v: minutesOf(p.uptime_below_seconds), u: 'min'}, 'on', {t: scope}];
    default:
      return ['No successful backup for', {t: `${p.max_age_hours} h`}];
  }
}

/** @param {AlertRule} rule @param {RuleContext} context */
function ruleRow(rule, context) {
  const {state, health, firing, fired_slots_7d, last_fired_at, suppressed} = rule.status;
  const ago = (/** @type {string} */ at) => durationText(context.now - Date.parse(at));
  const scope = scopeText(rule.scope, rule.kind, context);
  const threshold = /** @type {any} */ (rule.params).threshold;
  const reached = rule.channels.filter((c) => !context.silent.has(c.id)).map((c) => c.name);
  return {
    id: rule.id,
    name: rule.name,
    urg: rule.urgency,
    on: rule.enabled,
    st: state,
    scope: scope.label,
    sent: ruleSentence(rule, scope.said),
    fires: fired_slots_7d,
    last: last_fired_at ? `${ago(last_fired_at)} ago` : 'Never',
    since: firing.length ? `${firing[0].subject_name}${firing.length > 1 ? ` +${firing.length - 1}` : ''} · ${ago(firing[0].since)}` : '',
    subjects: firing.map((f) => f.value == null || rule.kind !== 'metric_threshold' ? f.subject_name : `${f.subject_name} (${nearText(f.value, threshold, /** @type {any} */ (rule.params).metric === 'disk')}%)`),
    todo: rule.runbook,
    sick: health === 'broken' ? 'Broken' : health === 'no_data' ? 'No data' : '',
    reached,
    noChannel: rule.urgency === 'log' || reached.length ? '' : rule.channels.length ? 'No working channel' : 'No channel',
    held: suppressed,
    api: rule,
  };
}

/** @param {Channel} channel */
const channelKind = (channel) => channel.type !== 'webhook' ? channel.type : channel.summary === 'Discord' ? 'discord' : channel.summary === 'Slack' ? 'slack' : 'json';

/** @param {string} error @param {string} kind */
function sendProblem(error, kind) {
  const [, code = error, status] = /^(\w+)(?: \((\d+)\))?$/.exec(error) ?? [];
  const refused = {
    ntfy: 'ntfy refused it. Check the access token, and that the topic may be written to.',
    telegram: 'Telegram refused it. Check the bot token and chat ID, and send your bot one message first.',
    json: 'The receiver refused it. Check the URL and the header.',
    discord: 'Discord refused it. Check the webhook URL.',
    slack: 'Slack refused it. Check the webhook URL.',
    heartbeat: 'The service refused the call. Copy its URL again.',
  };
  const said = {
    dns_failed: 'The server name could not be looked up. Check the address, and that the hub is online.',
    connect_failed: status ? 'The answer made no sense. Check the address.' : 'Could not connect. Check the address and that the server is up.',
    timeout: 'No answer within 10 seconds. Check the server, then test again.',
    tls_failed: 'The secure connection failed. Check the server’s certificate.',
    blocked_target: 'The hub does not connect to this address. Use one it is allowed to reach.',
    http_3xx: 'The address redirects elsewhere. Use the final address.',
    http_4xx: status === '429' ? 'The service is getting too many messages. Wait a minute, then test again.'
      : status === '408' ? 'The service timed out. Test again later.' : refused[/** @type {keyof typeof refused} */ (kind)],
    http_5xx: 'The service had an error. Test again later.',
    telegram_no_topic: 'The topic does not exist, check the Topic ID. Until then, messages go to the group without a topic.',
    telegram_topic_closed: 'The topic is closed, reopen it or change the Topic ID.',
    telegram_chat_restricted: 'This chat is restricted, so the bot cannot post in it.',
    telegram_no_text: 'This chat does not allow text messages, allow them for the bot.',
    telegram_banned: 'The bot is banned from this chat, unban it and add it again.',
    telegram_not_in_chat: 'The bot is not in this chat, check the Chat ID or add the bot to it.',
    telegram_no_rights: 'The bot may not send here, allow it to send messages in this chat.',
  }[code] ?? 'The message was not sent.';
  return status ? said.replace('.', ` (HTTP ${status}).`) : said;
}

/** @param {string} error */
function heartbeatProblem(error) {
  const [, code = error, status] = /^(\w+)(?: \((\d+)\))?$/.exec(error) ?? [];
  if (code === 'blocked_target') return 'The hub does not connect to this address. Save a public URL, or allow private addresses in the hub settings.';
  /** @type {Record<string, string>} */
  const said = {
    dns_failed: 'the server name could not be looked up',
    connect_failed: status ? 'the answer made no sense' : 'could not connect',
    timeout: 'no answer within 10 seconds',
    tls_failed: 'the secure connection failed',
    http_3xx: 'the address redirects elsewhere',
    http_4xx: status === '429' ? 'the service is getting too many calls' : status === '408' ? 'the service timed out' : 'the service refused it',
    http_5xx: 'the service had an error',
  };
  return `The last call failed: ${said[code] ?? 'it did not go through'}${status ? ` (HTTP ${status})` : ''}. Check the URL and the outbound network of the hub.`;
}
