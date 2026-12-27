import { at, problem } from './fakehub.mjs';

export const incident = (id, more = {}) => ({
  id: `inc_${id}`, rule: { id: 'rul_disk', name: 'Disk almost full', kind: 'metric_threshold' }, urgency: 'wake', severity: 'crit', status: 'open', subject_type: 'host',
  host: { id: 'hst_web-1', name: 'web-1' }, check: null, title: `${id} title`, lede: `The fullest disk on web-1 is above 90% used.`, metric_key: 'disk', metric_label: 'Disk used %', threshold: 90, observed_value: 93,
  note: null, in_maintenance: false, opened_at: at(-7 * 60000), reopened_at: null, acked_at: null, acked_by: null, resolved_at: null, resolved_by: null, resolve_reason: null,
  muted_until: null, suppressed_count: 0, reopened_count: 0, notify_count: 0, ...more,
});

export const stepsOf = (runbook) => runbook.split('\n').map((l) => l.replace(/\r+$/, '')).filter((l) => l.startsWith('- ')).map((l) => l.slice(2));

export function withIncidents(hub, list = []) {
  hub.incidents = list;
  hub.details = {};
  hub.people = { me: { id: 'usr_1', display_name: hub.name }, other: { id: 'usr_2', display_name: 'Grace' } };
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  const groupOf = (i) => i.group_id ?? hub.hosts.find((h) => h.id === i.host?.id)?.group.id;
  const scoped = (query) => hub.incidents.filter((i) => i.urgency !== 'log' && (!query.get('group_id') || groupOf(i) === query.get('group_id')));
  hub.incidentChanged = (i, change = 'updated') => hub.streams.at(-1)?.open && hub.push('incident.changed', { incident_id: i.id, change, status: i.status, severity: i.severity, host_id: i.host?.id ?? null, check_id: i.check?.id ?? null });
  hub.open = (i) => {
    hub.incidents.push(i);
    hub.incidentChanged(i, 'opened');
  };
  hub.move = (i, status, by = hub.people.other, reason = 'manual') => {
    Object.assign(i, {
      status, acked_at: status === 'ack' ? at() : i.acked_at, acked_by: status === 'ack' ? by : status === 'open' ? null : i.acked_by,
      resolved_at: status === 'resolved' ? at() : null, resolved_by: status === 'resolved' && reason === 'manual' ? by : null, resolve_reason: status === 'resolved' ? reason : null,
    });
    hub.incidentChanged(i, status === 'ack' ? 'acknowledged' : status === 'open' ? 'reopened' : 'resolved');
  };
  const detail = (i) => {
    const more = hub.details[i.id] ??= {};
    more.runbook ??= hub.rules.find((r) => r.id === i.rule.id)?.runbook ?? '- Run `df -h`\n- Rotate old logs';
    more.checked_steps ??= [];
    return { incident: i, runbook_steps: stepsOf(more.runbook), timeline: [{ id: 'iev_1', incident_id: i.id, ts: i.opened_at, type: 'opened', text: i.lede, hot: true }], timeline_truncated: false, suppressed: [], chart: hub.chartOf?.(i) ?? null, ...more };
  };
  const answer = (method, url, body) => {
    const [, , , , id, verb, step] = url.pathname.split('/');
    const query = url.searchParams;
    if (id === 'summary') {
      const count = (status) => scoped(query).filter((i) => i.status === status).length;
      return json({ open: count('open'), ack: count('ack'), resolved: count('resolved') });
    }
    if (!id) {
      const found = scoped(query)
        .filter((i) => (!query.get('status') || i.status === query.get('status')) && (!query.get('check_id') || i.check?.id === query.get('check_id')) && (!query.get('host_id') || i.host?.id === query.get('host_id')) && (!query.get('q') || i.title.toLowerCase().includes(query.get('q').toLowerCase())))
        .sort((a, b) => b.opened_at.localeCompare(a.opened_at) || b.id.localeCompare(a.id));
      const from = Number(query.get('cursor') ?? 0), limit = Number(query.get('limit') ?? 50);
      return json({ items: found.slice(from, from + limit), next_cursor: from + limit < found.length ? String(from + limit) : null });
    }
    const i = hub.incidents.find((x) => x.id === decodeURIComponent(id));
    if (!i) return problem(404, 'not_found', { detail: 'No such incident.' });
    if (!verb) return json(detail(i));
    if (verb === 'runbook') {
      const more = detail(i), n = Number(step);
      const rest = more.checked_steps.filter((x) => x !== n);
      hub.details[i.id].checked_steps = body.checked ? [...rest, n].sort((a, b) => a - b) : rest;
      hub.incidentChanged(i);
      return json({ checked_steps: hub.details[i.id].checked_steps });
    }
    const refusal = hub.details[i.id]?.refuse;
    if (refusal) return problem(409, refusal.code, refusal);
    if (verb === 'acknowledge') {
      if (i.status === 'resolved') return problem(409, 'invalid_transition');
      if (i.status === 'open') hub.move(i, 'ack', hub.people.me);
    } else if (verb === 'resolve') {
      if (i.status === 'resolved') return problem(409, 'invalid_transition');
      hub.move(i, 'resolved', hub.people.me);
    } else {
      if (i.status !== 'resolved') return problem(409, 'invalid_transition');
      hub.move(i, 'open', hub.people.me);
    }
    return json(i);
  };
  const inner = hub.fetch;
  hub.fetch = async (url, init = {}) => {
    const parsed = new URL(url, 'http://hub.test'), method = init.method ?? 'GET';
    if (!parsed.pathname.startsWith('/api/v1/incidents') || hub.down || !hub.signedIn || hub.routes[`${method} ${parsed.pathname}`]) return inner(url, init);
    const body = init.body ? JSON.parse(init.body) : undefined;
    hub.calls.push({ key: `${method} ${parsed.pathname}`, headers: init.headers ?? {}, body, search: parsed.search });
    return answer(method, parsed, body);
  };
  return hub;
}
