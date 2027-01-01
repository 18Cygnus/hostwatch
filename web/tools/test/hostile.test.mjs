import test from 'node:test';
import assert from 'node:assert/strict';
import { attach, build, createClock, readAddress, wire } from '../play/panel.mjs';
import { BANNERS, STATES } from '../play/states.mjs';
import { apiToken, at, maintenance, problem } from './fakehub.mjs';
import { follow, operations, spec } from './openapi.mjs';
import { boot, fromAfternoon, until } from './harness.mjs';

const TAIL = `"' data-pwned=1 ><img src=x onerror=alert(1)>`;
const MARKED = /⟦([^⟦⟧]+)⟧"' data-pwned=1 ><img src=x onerror=alert\(1\)>/g;
const HARM = 'img, [data-pwned], [onerror], [onload], [onmouseover], [href^="javascript:" i]';
const mark = (key) => `⟦${key.replaceAll('.', '~')}⟧${TAIL}`;

const READ_AS_A_CODE = [
  'BackupRun.error', 'BackupSettings.last_error', 'BackupSettings.timezone', 'BackupTargetTestResult.error', 'BackupTargetTestResult.steps[].error',
  'Channel.last_error', 'Check.config_error', 'FieldError.code', 'FieldError.field', 'HubStatus.heartbeat.last_error',
  'MaintenanceWindow.start_time', 'Problem.code', 'RuleScope.id', 'RuleStatus.health_message', 'TestResult.error',
];
const TIME_ZONES = ['HubSettings.timezone'];
const THE_SAME_DISK = { 'Host.alerts_off_mounts[]': 'DiskUsage.mount' };
const isCode = (key) => READ_AS_A_CODE.includes(key) || key.endsWith('.?');

const NOT_DRAWN = [
  'AlertRule.preset_key', 'AlertRuleInput.name', 'AlertRuleInput.preset_key', 'AlertRuleInput.runbook', 'BackupVerifyResult.master_key_id',
  'HubSettings.on_call_label', 'HubStatus.secrets.key_id', 'Invite.token_prefix', 'RulePreset.unavailable_reason', 'AuditEvent.action', 'AuditEvent.actor_label', 'AuditEvent.ip', 'AuditEvent.target_id', 'AuditEvent.target_type',
  'BackupRun.app_version', 'BackupRun.s3_key', 'BackupRun.sha256', 'BackupSettings.s3_access_key', 'BackupVerifyResult.integrity_check', 'CheckResult.probe', 'CheckSeriesResponse.probes[].probe',
  'DiskAlerts.mount', 'Host.alerts_off_mounts[]', 'EnrollmentToken.label', 'EnrollmentTokenCreated.secret', 'FiringSubject.subject_id', 'Host.agent_version', 'Host.arch', 'HostLatest.disk_worst_mount',
  'HubStatus.commit', 'HubStatus.latest_agent_version', 'HubStatus.public_url', 'HubStatus.secrets.needs_reentry[].id', 'Incident.metric_key', 'Incident.metric_label',
  'Incident.mount', 'Incident.note', 'IncidentDetail.runbook_steps[]', 'InstallSnippets.group', 'InstallSnippets.install_script_url',
  'InviteCreated.secret', 'LoginResponse.csrf_token', 'Me.csrf_token', 'Problem.type', 'RulePreset.key', 'Session.user_agent', 'SetupStatus.version',
  'StreamHostCreated.name', 'Tag.color', 'TagRef.color',
];

const ABSENT_FROM_THE_FAKE = [
  'AlertRuleInput.name', 'AlertRuleInput.preset_key', 'AlertRuleInput.runbook', 'BackupRun.s3_key', 'Check.keyword', 'Host.notes', 'HubSettings.on_call_label',
  'HubStatus.commit', 'HubStatus.secrets.key_id', 'InstallSnippets.group', 'RulePreset.unavailable_reason', 'Silence.reason', 'Tag.color', 'TagRef.color', 'TestResult.error',
];

const free = (node) => [node.type].flat().includes('string') && !node.enum && !node.const && !/^date(-time)?$/.test(node.format ?? '') && !/^\^[a-z]{3}_/.test(node.pattern ?? '');

function walk(schemas, name, value, text) {
  const parts = [];
  const open = (schema, at) => {
    if (schema.$ref) return open(follow(schema), schema.$ref.split('/').pop());
    parts.push([schema, at]);
    for (const part of [...schema.allOf ?? [], ...schema.oneOf ?? [], ...schema.anyOf ?? []]) open(part, at);
  };
  schemas.forEach((schema) => open(schema, name));
  const own = parts.find(([schema]) => free(schema))?.[1];
  if (value === undefined && own) return text(own);
  if (typeof value === 'string') return own ? text(own, value) : value;
  const items = parts.filter(([schema]) => schema.items);
  if (items.length && (value === undefined || Array.isArray(value))) {
    const each = (item) => walk(items.map(([schema]) => schema.items), `${items[0][1]}[]`, item, text);
    return value === undefined ? each() : value.map(each);
  }
  if (Array.isArray(value)) return value.map((item) => walk(schemas, name, item, text));
  const fields = new Map();
  for (const [schema, at] of parts) {
    for (const [key, sub] of Object.entries(schema.properties ?? {})) if (key !== 'next_cursor') fields.set(key, { at: `${at}.${key}`, subs: [...fields.get(key)?.subs ?? [], sub] });
    if (typeof schema.additionalProperties === 'object') fields.set('*', { at: `${at}.*`, subs: [schema.additionalProperties] });
    else if (value !== undefined && !schema.properties) fields.set('*', { at: `${at}.?`, subs: [{ type: 'string' }] });
  }
  if (value === undefined) return fields.forEach(({ at, subs }) => walk(subs, at, undefined, text));
  if (value === null || typeof value !== 'object') return value;
  const absent = [...fields].filter(([, field]) => ABSENT_FROM_THE_FAKE.includes(field.at)).map(([key]) => [key, null]);
  return Object.fromEntries(Object.entries({ ...Object.fromEntries(absent), ...value }).map(([key, child]) => {
    const field = fields.get(key) ?? fields.get('*');
    if (!field) return [key, child];
    return [key, walk(field.subs, field.at, child === null && ABSENT_FROM_THE_FAKE.includes(field.at) ? '' : child, text)];
  }));
}

const jsonSchema = (response) => Object.entries(follow(response)?.content ?? {}).find(([type]) => type.includes('json'))?.[1].schema;
const events = spec.paths['/api/v1/stream'].get['x-hw-events'];
const PROBLEM = { $ref: '#/components/schemas/Problem' };

function screenFields() {
  const fields = new Set(), add = (key) => fields.add(key);
  for (const { template, item } of operations.filter((o) => !o.template.startsWith('/agent/'))) {
    for (const [method, operation] of Object.entries(item)) {
      for (const [status, response] of Object.entries(operation.responses ?? {})) {
        const schema = status.startsWith('2') && jsonSchema(response);
        if (schema) walk([schema], `${method} ${template}`, undefined, add);
      }
    }
  }
  for (const schema of [PROBLEM, ...Object.values(events)]) walk([schema], 'event', undefined, add);
  return fields;
}

function poison(hub, chosen, sent) {
  const net = { pending: 0 };
  const hostile = (schema, name, body) => walk([schema], name, body, (key, value) => {
    if (!chosen(key)) return value;
    sent.add(key);
    return `${value}${mark(THE_SAME_DISK[key] ?? key)}`;
  });
  const answer = hub.fetch;
  hub.fetch = async (url, init = {}) => {
    net.pending += 1;
    try {
      const response = await answer(url, init);
      if (!response.headers.get('Content-Type')?.includes('json')) return response;
      const method = (init.method ?? 'GET').toLowerCase();
      const found = operations.find((o) => o.pattern.test(new URL(url, 'http://play.test').pathname) && o.item[method]);
      const schema = response.ok ? found && jsonSchema(found.item[method].responses[response.status]) : PROBLEM;
      if (!schema) return response;
      return new Response(JSON.stringify(hostile(schema, `${method} ${found?.template}`, await response.json())), { status: response.status, headers: response.headers });
    } finally {
      net.pending -= 1;
    }
  };
  const push = hub.push;
  hub.push = (event, data, as) => push(event, hostile(events[event], 'event', data), as);
  return net;
}

const incidentOf = (hub) => hub.incidents[0];
const by = { type: 'user', id: 'usr_1', display_name: 'Ada' };
const refuse = (route, status, code, more) => (hub) => { hub.routes[route] = () => problem(status, code, more); };

const confirmed = (button, box) => [['click', button], ['wait', box]];

const MORE = {
  'new check': { state: 'uptime.healthy', then: [['click', '[data-act=newcheck]'], ['wait', '#modal-scrim:not([hidden])']] },
  'edit a check': { state: 'uptime.healthy', hash: '#/uptime/chk_website', then: [['click', '[data-act=uedit]'], ['wait', '#modal-scrim:not([hidden])']], apply: (hub) => {
    hub.audit = [{ id: 'aud_1', ts: at(-60000), actor_label: 'Ada', action: 'check.update', target_type: 'check', target_id: 'chk_website', outcome: 'ok', ip: '192.0.2.7', meta: { fields: ['target'] } }];
  } },
  'add a channel and test it': { state: 'alerts.nochannel', then: [['click', '[data-act=atab][data-arg=channels]'], ['click', '[data-act=newchan]'], ['click', '#ch-save'], ['click', '#ch-test']] },
  'delete a channel': { state: 'alerts.topic', then: [['click', '[data-act=atab][data-arg=channels]'], ['click', '[data-act=chedit][data-arg=chn_phone]'], ['click', '#ch-delete'], ['click', '#ch-delete-yes']], apply: (hub) => { hub.rules.find((r) => r.id === 'rul_offline').channels.splice(1); } },
  'edit a rule': { state: 'alerts.firing', then: [['click', '[data-act=aedit]'], ['wait', '#modal-scrim:not([hidden])']] },
  'a suggested rule': { state: 'alerts.firing', hash: '#/alerts', then: [['click', '[data-act=apreset]']], apply: (hub) => {
    hub.rules = hub.rules.filter((r) => r.preset_key !== 'ram_low');
    hub.presets.push({ ...hub.presets[0], key: 'swap', available: false, installed_rule_id: null });
  } },
  'a suppressed rule': { state: 'alerts.firing', apply: (hub) => {
    hub.rules.find((r) => r.id === 'rul_disk').status.suppressed = [{ rule_id: 'rul_checks', rule_name: 'Uptime check failing', host: { id: 'hst_web-1', name: 'web-1' }, check: { id: 'chk_api', name: 'API health' }, reason: 'host_offline' }];
  } },
  'edit a window': { state: 'alerts.maintenance', then: [['click', '[data-act=atab][data-arg=maintenance]'], ['click', '[data-act=winedit]']] },
  'a mute with a reason': { state: 'alerts.maintenance', then: [['click', '[data-act=atab][data-arg=maintenance]']], apply: (hub) => {
    hub.silences = [{ id: 'sil_1', rule: { id: 'rul_disk', name: 'Disk almost full' }, host: null, incident_id: null, starts_at: at(-60000), ends_at: at(3600000), reason: 'Patching', created_by: by, created_at: at(-60000), ended_at: null, active: true }];
  } },
  'a removed incident rule': { state: 'incidents.new', apply: (hub) => { incidentOf(hub).rule.id = null; } },
  'ticked steps': { state: 'incidents.new', apply: (hub) => {
    const i = incidentOf(hub);
    hub.details[i.id].timeline = [1, 2].map((n) => ({ id: `iev_${n}`, incident_id: i.id, ts: at(-n * 1000), type: 'runbook_checked', text: `Step ${n} checked`, actor_label: 'Ada', actor: by, hot: false }));
  } },
  'mute an incident': { state: 'incidents.new', then: [['wait', '[data-act=amenu]'], ['click', '[data-act=amenu]']] },
  'verify a backup': { state: 'backups.healthy', then: [['click', '[data-act=bkverify]']] },
  'the compose file': { state: 'addhost.waiting', then: [['click', '[data-act=addhost]'], ['click', '#ah-create:not([disabled])'], ['click', '[data-m=docker_compose]']] },
  'an invite for one address': { state: 'users.team', apply: (hub) => { hub.invites[0].email = null; } },
  'the command palette': { state: 'overview.mixed', then: [['wait', 'tr.row'], ['do', ({ doc }) => doc.defaultView.openCmdk()]] },
  'a host changed by the stream': { state: 'host.healthy', hash: '#/overview/hst_web-1', shows: /busy/, then: [['wait', '[data-act=hostpause]'], ['do', ({ hub }) => {
    hub.push('host.updated', { host_id: 'hst_web-1', status: 'warn', status_reason: 'busy', presence_state: 'online', latest: hub.hosts[0].latest });
  }]] },
  'a refused page': { state: 'users.team', then: [], apply: refuse('GET /api/v1/users', 500, 'internal_error', { detail: 'Broken.' }) },
  'a refused page without detail': { state: 'backups.healthy', then: [], apply: refuse('GET /api/v1/backups', 503, 'busy') },
  'a refused field': { state: 'hub.advanced', then: [['wait', '#hub-agent_interval_seconds'], ['type', '#hub-agent_interval_seconds', '30'], ['click', '#hub-save-main']], apply: refuse('PATCH /api/v1/hub/settings', 422, 'validation_failed', { errors: [{ field: 'agent_interval_seconds', code: 'invalid', message: 'No.' }] }) },
  'a refusal with only a title': { state: 'backups.healthy', then: [['click', '[data-act=bkrun]']], apply: refuse('POST /api/v1/backups', 409, 'backup_running') },
  'a refused action': { state: 'backups.healthy', then: [['click', '[data-act=bkrun]']], apply: refuse('POST /api/v1/backups', 409, 'backup_running', { detail: 'One is running.' }) },
  'a token': { state: 'users.team', apply: (hub) => { hub.apiTokens.push(apiToken('mine', { name: 'Mine' })); } },
  'delete a server': { state: 'hosts.all', then: [...confirmed('#ho-servers [data-act=hostedit]', '#he-name'), ...confirmed('#he-delete', '#he-delete-yes')] },
  'delete a check': { state: 'uptime.healthy', hash: '#/uptime/chk_website', then: [['click', '[data-act=uedit]'], ...confirmed('#nc-delete', '#nc-delete-yes')] },
  'delete a rule': { state: 'alerts.firing', then: [['click', '[data-act=aedit]'], ...confirmed('#re-delete', '#re-delete-yes')], apply: (hub) => { hub.rules.forEach((r) => { r.is_system = false; }); } },
  'delete a window': { state: 'alerts.maintenance', then: [['click', '[data-act=atab][data-arg=maintenance]'], ['click', '[data-act=winedit]'], ...confirmed('#mw-delete', '#mw-delete-yes')] },
  'delete a tag': { state: 'hosts.all', then: confirmed('[data-act=tagdel]', '#pp-yes'), apply: (hub) => { hub.hosts[0].tags = [{ id: hub.tags[0].id, name: hub.tags[0].name, color: null }]; } },
  'delete a group with a muted rule': { state: 'hosts.spare', shows: /has nothing left to hold/, apply: (hub) => {
    const rule = hub.rules.find((r) => r.scope.id === 'grp_2');
    hub.silences = [{ id: 'sil_1', rule: { id: rule.id, name: rule.name }, host: null, incident_id: null, starts_at: at(-60000), ends_at: at(3600000), reason: null, created_by: by, created_at: at(-60000), ended_at: null, active: true }];
  } },
  'rename a group': { state: 'hosts.all', then: confirmed('[data-act=grouprename]', '#ho-name') },
  'revoke an invite': { state: 'users.team', then: confirmed('[data-act=inviterevoke]', '#pp-yes'), apply: (hub) => { hub.invites.forEach((i) => { i.email ??= 'sam@example.com'; }); } },
  'sign a person out': { state: 'users.team', then: [...confirmed('[data-act=person][data-arg=usr_2]', '#pp-out'), ...confirmed('#pp-out', '#pp-yes'), ['click', '#pp-yes'], ['wait', '#toasts bdi']] },
  'another time zone': { state: 'hub.defaults', apply: (hub) => { hub.windows = [maintenance('nightly', { kind: 'weekly', weekdays: ['mon'], start_time: '02:00', duration_minutes: 30, active_now: true })]; }, then: [['wait', '#hub-timezone'], ['do', ({ doc }) => {
    const zone = doc.getElementById('hub-timezone');
    zone.value = 'Europe/Berlin';
    for (const type of ['input', 'change']) zone.dispatchEvent(new doc.defaultView.Event(type, { bubbles: true }));
  }], ['click', '#hub-save-main'], ['wait', '#modal-scrim:not([hidden])']] },
  'the checks of a server': { state: 'host.healthy', hash: '#/overview/hst_web-1', then: [['wait', '.hc-row']], apply: (hub) => { hub.checks[0].host = { id: 'hst_web-1', name: 'web-1' }; } },
  'the server of a check': { state: 'uptime.healthy', hash: '#/uptime/chk_website', then: [['wait', '.hostlink']], apply: (hub) => { hub.checks.find((c) => c.id === 'chk_website').host = { id: 'hst_web-1', name: 'web-1' }; } },
  'a narrow sidebar': { state: 'host.healthy', hash: '#/overview/hst_web-1', then: [['wait', '[data-act=hostpause]'], ['do', ({ doc }) => doc.dispatchEvent(new doc.defaultView.KeyboardEvent('keydown', { key: '[', bubbles: true }))], ['wait', '.rail-host']] },
  'a server that enrolled': { state: 'addhost.waiting', shows: /enrolled\. Waiting/, then: [['click', '[data-act=addhost]'], ['click', '#ah-create:not([disabled])'], ['wait', '#ah-wait'], ['do', ({ hub, enroll }) => enroll(hub, hub.tokens.at(-1))]] },
  'S3 changed by another admin': { state: 'backups.healthy', shows: /was changed meanwhile to/, apply: (hub) => { Object.assign(hub.backup, { s3_enabled: true, s3_endpoint: 'https://s3.example.com', s3_bucket: 'copies' }); }, then: [['wait', '#s3-s3_region'], ['type', '#s3-s3_region', 'mine'], ['do', ({ hub }) => {
    hub.backup.s3_region = 'theirs';
    hub.push('hub.status_changed', {});
  }]] },
  'a weekly window': { state: 'alerts.maintenance', apply: (hub) => { hub.windows.push(maintenance('nightly', { kind: 'weekly', weekdays: ['mon'], start_time: '02:00', duration_minutes: 30 })); } },
};

const SCREENS = [
  ...Object.entries(STATES).flatMap(([screen, states]) => Object.entries(states).map(([id, entry]) => ({ name: `${screen}.${id}`, search: `?state=${screen}.${id}`, shows: entry.shows }))),
  ...Object.keys(BANNERS).map((id) => ({ name: `banner.${id}`, search: `?banner=${id}`, hash: '#/overview', shows: BANNERS[id].shows })),
  ...Object.entries(MORE).map(([name, { state, hash, ...more }]) => ({ name, search: `?state=${state}`, hash, ...more })),
];

const textOf = (document) => [
  document.body.textContent,
  ...[...document.querySelectorAll('input, textarea')].map((e) => e.value),
  ...[...document.querySelectorAll('[title], [aria-label], [placeholder]')].map((e) => `${e.title} ${e.getAttribute('aria-label')} ${e.getAttribute('placeholder')}`),
].join('\n');

async function visit(t, screen, { chosen, exact }, { sent, drawn }) {
  const address = readAddress(screen.search, screen.hash ?? '');
  const world = build(address, 'http://play.test');
  screen.apply?.(world.hub);
  if (screen.then) world.entry = { then: screen.then };
  const net = poison(world.hub, chosen, sent);
  const network = wire(world, address);
  const app = await boot(t, { build: 'release', url: `http://play.test${world.path}${screen.search}${screen.hash ?? world.hash}`, globals: { fetch: network.fetch, TextDecoder, Response } });
  const clock = createClock([app.window.Date, Date]);
  const control = attach(app.window, { world, network, at: address, clock, go: () => {}, tickMs: 0 });
  const harmed = new Set();
  const read = (text) => {
    for (const [, key] of text.matchAll(MARKED)) drawn.add(key.replaceAll('~', '.'));
  };
  const look = () => {
    const harm = app.document.querySelector(HARM);
    if (harm) harmed.add(harm.outerHTML);
  };
  const watch = new app.window.MutationObserver((changes) => {
    look();
    for (const change of changes) change.addedNodes.forEach((node) => read(node.textContent));
  });
  watch.observe(app.document, { subtree: true, childList: true, attributes: true });
  t.after(() => {
    watch.disconnect();
    control.stop();
    app.run('STORE.stream.stop()');
    world.hub.cut();
    clock.restore();
  });
  const idle = async () => {
    for (let quiet = 0; quiet < 3;) {
      await new Promise((resolve) => setTimeout(resolve, 5));
      quiet = net.pending ? 0 : quiet + 1;
    }
  };
  const said = () => ['#gate:not([hidden])', '.app:not([style*=hidden]) #view', '#sysbar', '#modal-scrim:not([hidden])', '#dstate:not([hidden])', '#toasts', '#hw-selmenu:not([hidden])', '.dkm:not([hidden])'].map((s) => app.document.querySelector(s)?.textContent ?? '').join(' ').replace(MARKED, '').replace(/\s+/g, ' ');
  const ready = control.ready.then(() => exact && screen.shows && until(() => screen.shows.test(said()), `${screen.shows} in: ${said().slice(0, 900)}`, 4000));
  if (exact) await ready;
  else await Promise.race([ready.catch(() => {}), new Promise((resolve) => setTimeout(resolve, 1000).unref())]);
  await idle();
  look();
  read(textOf(app.document));
  assert.deepEqual([...harmed], [], 'data became markup');
  if (!exact) app.errors.length = 0;
}

const PASSES = [
  { says: 'hostile text in the contract is text on every screen', exact: true, chosen: (key) => !isCode(key) && !TIME_ZONES.includes(key) },
  { says: 'hostile text in a field the UI reads as a code never becomes markup', chosen: isCode },
  { says: 'a hostile time zone never becomes markup', chosen: (key) => TIME_ZONES.includes(key), on: /^(overview|hub|backups|settings)\./ },
];
const sent = new Set(), drawn = new Set();

for (const pass of PASSES) {
  test(`FR_UI_14 AC_SEC_05 ${pass.says}`, async (t) => {
    fromAfternoon(t);
    const seen = pass.exact ? drawn : new Set();
    for (const screen of SCREENS.filter((s) => !pass.on || pass.on.test(s.name))) await t.test(screen.name, (t) => visit(t, screen, pass, { sent, drawn: seen }));
  });
}

test('FR_UI_14 AC_SEC_05 every string field of the contract is tried and drawn as text', () => {
  const fields = screenFields();
  const missing = (list, from) => [...list].filter((key) => !from.has(key)).sort();
  const unread = [...READ_AS_A_CODE, ...TIME_ZONES, ...NOT_DRAWN];
  assert.deepEqual(missing([...unread, ...ABSENT_FROM_THE_FAKE], fields), [], 'listed here and not in openapi.yaml');
  assert.deepEqual(missing(fields, sent), [], 'in openapi.yaml and never sent to the UI: add a screen to MORE');
  assert.deepEqual(missing(fields, new Set([...drawn, ...unread])), [], 'sent to the UI and not seen as text on any screen');
  assert.deepEqual(NOT_DRAWN.filter((key) => drawn.has(key)), [], 'listed as not drawn, and drawn');
});
