const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;
const STEP = 5 * MIN, POINTS = 72, LEAD = HOUR, TAIL = 30 * MIN;
const DISK_KEPT = 3 * DAY, MINUTES_KEPT = 14 * DAY, CHECKS_KEPT = 7 * DAY;
const RISE = 2 * HOUR;

const lerp = (a, b, x) => a + (b - a) * Math.min(1, Math.max(0, x));
const round = (v) => Math.round(Math.min(100, Math.max(0, v)) * 10) / 10;
export const wave = (seed, t) => Math.sin(t / (31 * MIN) + seed) * 0.6 + Math.sin(t / (11 * MIN) + seed * 3) * 0.4;

function spells(hub, i) {
  const turns = (hub.details[i.id]?.timeline ?? []).filter((e) => e.type === 'recovered' || e.type === 'reopened').map((e) => [Date.parse(e.ts), e.type]).sort(([a], [b]) => a - b);
  const found = [[Date.parse(i.opened_at), Infinity]];
  for (const [ts, type] of turns) {
    if (type === 'recovered') found.at(-1)[1] = ts;
    else if (found.at(-1)[1] < ts) found.push([ts, Infinity]);
  }
  if (i.resolve_reason === 'recovered') found.at(-1)[1] = Math.min(found.at(-1)[1], Date.parse(i.resolved_at));
  return found;
}

export function curve(hub, i) {
  const rule = hub.rules.find((r) => r.id === i.rule.id);
  const held = (rule?.for_seconds || 120) * 1000, sign = i.metric_key === 'mem_available' ? -1 : 1;
  const seen = i.observed_value, line = i.threshold ?? rule?.params.only_above_pct;
  const latest = hub.hosts.find((h) => h.id === i.host?.id)?.latest;
  const current = i.current_value ?? latest?.disk_used_pct ?? seen;
  const calm = line - sign * 19, cleared = (i.clear_threshold ?? line) - sign * 4;
  const all = spells(hub, i), noise = Math.min(1, Math.abs(seen - line) / 3);
  const after = i.metric_key === 'disk' ? latest?.disk_used_pct ?? cleared : cleared;
  return (t) => {
    const now = Date.now();
    const n = all.findIndex(([, end]) => t < end);
    if (n < 0) return round(after + wave(1, t));
    const [from] = all[n], crossed = from - held;
    if (t >= from) return round(lerp(seen, current, (t - from) / (now - from || 1)) + wave(2, t) * noise);
    if (t >= crossed) return round(lerp(line + sign * 0.3, seen, (t - crossed) / held));
    const before = n ? cleared : calm;
    return round(lerp(before, line, (t - (crossed - RISE)) / RISE) + wave(3, t));
  };
}

function span(start, until, unit) {
  const step = Math.max(1, Math.floor((until - start + LEAD + (POINTS - 1) * unit - 1) / ((POINTS - 1) * unit))) * unit;
  return [Math.floor(until / step) * step + step - POINTS * step, step];
}

function pointsOf(hub, i, from, step, kept) {
  const now = Date.now(), times = Array.from({ length: POINTS }, (_, n) => from + n * step);
  if (i.metric_key === 'heartbeat') {
    const silent = Date.parse(i.current_at), back = i.resolve_reason === 'recovered' ? Date.parse(i.resolved_at) : Infinity;
    return times.map((t) => {
      const elapsed = Math.min(step, now - t);
      if (elapsed < MIN) return null;
      const heard = Math.max(0, Math.min(t + elapsed, silent) - t) + Math.max(0, t + elapsed - Math.max(t, back));
      return Math.round(40 * heard / elapsed) / 10;
    });
  }
  if (i.metric_key === 'check_latency_ms') {
    const check = hub.checks.find((c) => c.id === i.check.id);
    const failed = Date.parse(i.opened_at) - 2 * MIN, passed = i.resolved_at ? Date.parse(i.resolved_at) : Infinity;
    const usual = check?.last_result?.ok ? check.last_result.latency_ms : 120;
    return times.map((t) => (t < now - CHECKS_KEPT || t > now || t >= failed && t < passed ? null : Math.round(usual * (1 + wave(4, t) / 10))));
  }
  const at = curve(hub, i);
  const unread = Date.parse(hub.unread[i.id] ?? '') || Infinity;
  const values = times.map((t) => (t > now || t > unread || kept && t + step <= kept ? null : at(t)));
  for (const [opened] of spells(hub, i)) {
    const n = Math.floor((opened - from) / step);
    for (const k of [n, n + 1]) if (values[k] != null) values[k] = i.observed_value;
  }
  if (i.status !== 'resolved' && i.current_value != null) values[values.findLastIndex((v) => v !== null)] = i.current_value;
  return values;
}

export function incidentChart(hub, i) {
  if (!['cpu', 'disk', 'mem_available', 'heartbeat', 'check_latency_ms'].includes(i.metric_key)) return null;
  const now = Date.now(), since = Date.parse(i.reopened_at ?? i.opened_at);
  const until = Math.min(now, i.resolved_at ? Date.parse(i.resolved_at) + TAIL : now);
  const oldest = now - DISK_KEPT, mount = i.metric_key === 'disk' && i.mount;
  const start = mount && until > oldest ? Math.max(since, oldest + LEAD) : since;
  let [from, step] = span(start, until, STEP);
  if (from < now - MINUTES_KEPT) [from, step] = span(start, until, HOUR);
  const byMount = mount && until > oldest;
  const values = pointsOf(hub, i, from, step, byMount ? oldest : 0);
  if (values.every((v) => v === null)) return null;
  const iso = (t) => new Date(t).toISOString();
  return {
    metric_label: mount && !byMount ? 'Fullest disk used %' : i.metric_label, note: i.note, threshold: i.threshold, breached_at: iso(since),
    from: iso(from), to: iso(from + POINTS * step), step_seconds: step / 1000, buckets: values.map((_, n) => iso(from + n * step)), values,
  };
}
