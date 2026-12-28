import test from 'node:test';
import assert from 'node:assert/strict';
import { build, createClock } from '../play/panel.mjs';
import { FLOW, STATES } from '../play/states.mjs';
import { tick } from '../play/world.mjs';
import { answerProblems } from './openapi.mjs';

const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;
const JUMPS = [['now', 0], ['an hour later', HOUR], ['a day later', DAY], ['33 days later', 33 * DAY]];
const WORLDS = [...Object.entries(STATES).flatMap(([screen, states]) => Object.keys(states).map((id) => ({ state: `${screen}.${id}`, step: null }))), ...FLOW.map((s) => ({ state: null, step: s.id }))];

const open = ({ state, step }) => build({ state, step, conn: 'live', as: null, banner: null, later: 0, hash: '' }, 'http://play.test').hub;
const ask = async (hub, path) => {
  const response = await hub.fetch(`/api/v1${path}`);
  const body = await response.json();
  assert.deepEqual(answerProblems('GET', `/api/v1${path.split('?')[0]}`, response.status, body), [], path);
  return body;
};

async function each(t, look) {
  for (const [when, jump] of JUMPS) {
    await t.test(when, async (t) => {
      const clock = createClock([Date]);
      t.after(() => clock.restore());
      for (const world of WORLDS) {
        const hub = open(world);
        Object.assign(hub, { signedIn: true, down: false });
        clock.jump(jump);
        if (jump) tick(hub);
        await look(hub, `${world.state ?? world.step} ${when}`, jump);
        clock.jump(-jump);
      }
    });
  }
}

function at(chart, time) {
  const last = Date.parse(chart.to) - chart.step_seconds * 1000;
  const x = Math.min(1, Math.max(0, (time - Date.parse(chart.from)) / (last - Date.parse(chart.from)))) * (chart.values.length - 1);
  const [a, b] = [chart.values[Math.floor(x)], chart.values[Math.ceil(x)]];
  return a === null || b === null ? null : a + (b - a) * (x - Math.floor(x));
}

test('AC ARY106 an incident chart is drawn from its incident: the coloured part starts past the line, at any time', async (t) => {
  let charts = 0;
  await each(t, async (hub, where) => {
    for (const i of hub.incidents) {
      const { incident, chart } = await ask(hub, `/incidents/${i.id}`);
      const name = `${where}: ${incident.title}`, breached = Date.parse(incident.reopened_at ?? incident.opened_at), now = Date.now();
      const old = now - breached > 7 * DAY;
      if (!['cpu', 'disk', 'mem_available', 'heartbeat', 'check_latency_ms'].includes(incident.metric_key)) {
        assert.equal(chart, null, name);
        continue;
      }
      if (!chart) {
        assert.ok(incident.metric_key === 'check_latency_ms' && old, `${name} has no chart`);
        continue;
      }
      charts += 1;
      assert.equal(Date.parse(chart.breached_at), breached, name);
      const step = chart.step_seconds * 1000, from = Date.parse(chart.from), to = Date.parse(chart.to);
      const until = Math.min(now, incident.resolved_at ? Date.parse(incident.resolved_at) + 30 * MIN : now);
      assert.ok(chart.buckets.length === 72 && chart.values.length === 72 && from + 72 * step === to && to > until && to - step <= until, `${name}: ${chart.from} to ${chart.to} does not end at ${new Date(until).toISOString()}`);
      assert.ok(from <= Math.max(breached, now - 3 * DAY), `${name}: starts after it opened`);
      const seen = breached > from ? at(chart, breached) : chart.values.find((v) => v !== null);
      if (incident.metric_key === 'check_latency_ms') {
        chart.buckets.forEach((b, n) => { if (Date.parse(b) >= breached && !incident.resolved_at) assert.equal(chart.values[n], null, `${name}: a failing check has a response time`); });
      } else if (incident.metric_key === 'heartbeat') {
        assert.ok(seen < 4, `${name}: ${seen} heartbeats where the colour starts`);
      } else {
        const line = incident.threshold ?? 70, below = incident.metric_key === 'mem_available';
        assert.ok(below ? seen < line : seen > line, `${name}: the colour starts at ${seen}%, the line is ${line}%`);
        if (breached > from && breached < to - 3 * step) assert.ok(Math.abs(seen - incident.observed_value) <= 1, `${name}: ${seen}% where it opened, the title says ${incident.observed_value}%`);
        if (incident.status !== 'resolved' && incident.current_value != null) assert.equal(chart.values.findLast((v) => v !== null), incident.current_value, `${name}: the line ends elsewhere than now`);
      }
    }
  });
  assert.ok(charts > 100, `${charts} charts looked at`);
});

test('AC ARY106 a moved clock takes the hosts, the backups and the histories with it', async (t) => {
  await each(t, async (hub, where, jump) => {
    const now = Date.now(), recent = (iso, ms, what) => assert.ok(Math.abs(now - Date.parse(iso)) < ms, `${where}: ${what} is at ${iso}, now is ${new Date(now).toISOString()}`);
    for (const h of (await ask(hub, '/hosts')).items.filter((x) => x.presence.state === 'online')) {
      recent(h.presence.last_seen_at, MIN, `${h.name} last seen`);
      if (h.latest) {
        recent(h.latest.sampled_at, MIN, `${h.name} sampled`);
        assert.ok(h.latest.uptime_seconds * 1000 >= jump, `${where}: ${h.name} is up ${h.latest.uptime_seconds} s after ${jump} ms`);
      }
    }
    for (const h of hub.hosts.filter((x) => x.presence.state === 'offline')) {
      if (now - Date.parse(h.presence.last_seen_at) >= DAY) assert.match(h.status_reason, /^(No heartbeat|Not judged) since \d+ [A-Z][a-z]+ \d\d:\d\d$/, `${where}: ${h.name}`);
    }
    for (const c of hub.checks.filter((x) => x.last_result && !x.paused && !x.config_error)) recent(c.last_checked_at, 2 * MIN, `${c.name} checked`);
    for (const days of Object.values(hub.history)) if (jump) assert.equal(days.at(-1).day, new Date(now).toISOString().slice(0, 10), `${where}: the 90-day bar ends early`);
    const scheduled = hub.runs?.filter((r) => r.status !== 'running') ?? [];
    if (jump >= DAY && hub.backup?.enabled && !hub.stale && !hub.runs.some((r) => r.status === 'running')) recent(scheduled[0]?.started_at, 26 * HOUR, 'the newest backup');
    assert.ok((hub.runs?.length ?? 0) <= hub.backup.keep_count, `${where}: ${hub.runs.length} archives`);
    for (const r of hub.rules) {
      assert.ok(!r.status.muted_until || Date.parse(r.status.muted_until) > now, `${where}: ${r.name} is muted until the past`);
      if (jump > 7 * DAY) assert.deepEqual(r.status.fired_slots_7d, [], `${where}: ${r.name} fired in the last 7 days`);
    }
    for (const w of hub.windows ?? []) assert.equal(w.active_now, w.next_runs.some((r) => Date.parse(r.starts_at) <= now && Date.parse(r.ends_at) > now), `${where}: ${w.name}`);
    for (const i of hub.incidents) {
      assert.ok(!i.muted_until || Date.parse(i.muted_until) > now, `${where}: ${i.title} is muted until the past`);
      if (i.status !== 'resolved' && i.current_value != null) recent(i.current_at, 2 * MIN, `${i.title} read`);
      if (i.in_maintenance) assert.ok(hub.windows.some((w) => w.active_now), `${where}: ${i.title} is in a maintenance that ended`);
    }
  });
});

test('AC ARY106 two places of one screen never disagree', async (t) => {
  await each(t, async (hub, where) => {
    const hosts = (await ask(hub, '/hosts')).items;
    for (const h of hosts) {
      const { series: [disk], buckets } = await ask(hub, `/hosts/${h.id}/series?metric=disk_used_pct&range=24h`);
      const [mine] = hub.incidents.filter((i) => i.host?.id === h.id && i.status !== 'resolved' && i.metric_key === 'disk' && i.mount === '/');
      const read = disk.avg.findLast((v) => v !== null);
      if (h.latest?.disk_used_pct != null) assert.equal(read, h.latest.disk_used_pct, `${where}: ${h.name} card ${h.latest.disk_used_pct}%, its line ends at ${read}%`);
      if (h.presence.state === 'offline') assert.ok(buckets.every((b, n) => disk.avg[n] === null || Date.parse(b) <= Date.parse(h.presence.last_seen_at)), `${where}: ${h.name} has readings after it went silent`);
      if (mine && h.presence.state === 'online' && Date.now() - Date.parse(mine.opened_at) < 20 * HOUR) assert.ok(disk.avg.findLast((_, n) => Date.parse(buckets[n]) >= Date.parse(mine.opened_at) - 900_000) > mine.threshold, `${where}: ${h.name} line under ${mine.threshold}% while its alert is open`);
    }
    const down = hosts.filter((h) => h.presence.state === 'offline' && !h.paused && h.status !== 'pending');
    const active = hub.incidents.filter((i) => i.status !== 'resolved');
    if (!hub.needsSetup) {
      for (const h of down) assert.ok(active.some((i) => i.host?.id === h.id && i.metric_key === 'heartbeat'), `${where}: ${h.name} is down with no alert`);
      for (const h of hosts.filter((x) => x.status === 'warn')) assert.ok(active.some((i) => i.host?.id === h.id), `${where}: ${h.name} warns with no alert: ${h.status_reason}`);
    }
    for (const c of hub.checks) {
      const bar = hub.history[c.id];
      if (bar && bar.every((d) => d.state === 'ok' || d.state === 'no_data')) assert.deepEqual([c.uptime.pct_24h, c.uptime.pct_90d].filter((v) => v !== null && v < 100), [], `${where}: ${c.name} has a clean bar and ${c.uptime.pct_90d}%`);
    }
    for (const r of hub.rules) {
      for (const i of hub.incidents.filter((x) => x.rule.id === r.id && !hub.needsSetup)) assert.ok(r.status.last_fired_at, `${where}: ${r.name} says it never fired, and there is ${i.title}`);
      if (!r.status.firing.length) assert.ok(!(hub.episodes[r.id] ?? []).some((e) => !e.ended_at), `${where}: ${r.name} fires nothing and its history says it does`);
    }
  });
});

test('AC ARY106 resolving and reopening by hand moves the rule and the server with the incident', async () => {
  const hub = open({ state: 'incidents.new', step: null });
  const [{ id }] = hub.incidents;
  const read = async () => ({ db: (await ask(hub, '/hosts')).items.find((h) => h.id === 'hst_db-1'), rule: (await ask(hub, '/alert-rules')).items.find((r) => r.id === 'rul_disk'), past: (await ask(hub, '/alert-rules/rul_disk/history')).episodes });
  const press = (verb) => hub.fetch(`/api/v1/incidents/${id}/${verb}`, { method: 'POST', body: '{}' });
  await press('resolve');
  let now = await read();
  assert.deepEqual([now.db.status, now.rule.status.state, now.rule.status.firing.length, now.past.filter((e) => !e.ended_at).length], ['ok', 'ok', 0, 0]);
  await press('reopen');
  now = await read();
  assert.deepEqual([now.db.status, now.rule.status.state, now.rule.status.firing.map((f) => f.subject_name), now.past.filter((e) => !e.ended_at).length], ['warn', 'firing', ['db-1'], 1]);
});
