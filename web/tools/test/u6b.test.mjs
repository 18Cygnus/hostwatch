import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, channel, fakeHub, host, maintenance, problem, rule } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const HOUR = 3600000;
const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const calls = (hub, key) => hub.calls.filter((c) => c.key === key);
const skewTo = (iso) => Date.parse(iso) - Date.now();
const silence = (id, more = {}) => ({ id: `sil_${id}`, rule: null, host: null, incident_id: null, starts_at: at(-60000), ends_at: at(HOUR), reason: null, created_by: { id: 'usr_2', display_name: 'Grace' }, created_at: at(-60000), ended_at: null, active: true, ...more });
const disk = (more = {}) => rule('disk', { name: 'Disk almost full', urgency: 'wake', ...more });
const onWeb = { id: 'hst_web-1', name: 'web-1' };

async function open(t, { hash = '#/overview', incidents = [], rules = [], channels = [], silences = [], windows = [], status, hub: more, skew, ...options } = {}) {
  const hub = withIncidents(fakeHub(options), incidents);
  Object.assign(hub, { rules, channels, silences, windows, ...more });
  if (status) hub.status = status;
  if (skew !== undefined) hub.skew = skew;
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const press = async (selector) => {
    await until(() => $(selector) && !$(selector).disabled && $(selector).getAttribute('aria-disabled') !== 'true', selector);
    $(selector).click();
    await app.settle();
  };
  const type = (selector, value, event = 'input') => {
    const input = $(selector);
    input.value = value;
    input.dispatchEvent(new app.window.Event(event, { bubbles: true }));
  };
  const tick = (selector) => {
    $(selector).click();
  };
  await until(() => $('tr.row, .empty-page'), 'the overview');
  if (hash !== '#/overview') await app.go(hash);
  const modal = () => text('#modal-scrim:not([hidden]):not([data-leave]) .modal');
  const toasts = () => text('#toasts');
  return { hub, app, $, all, text, press, type, tick, modal, toasts };
}

const atIncident = (t, more = {}, options = {}) => open(t, { hash: '#/incidents/inc_disk', incidents: [incident('disk', more)], ...options });
const bar = (a) => a.all('.actbar .btns > .btn, .actbar .btns > .amute-wrap > .btn').map((e) => e.textContent.trim());
const night = skewTo('2026-12-28T15:05:00Z');

test('FR_ALERT_08 U6b_1 an incident is muted in two taps and the screen says until when and that the phone rings again', async (t) => {
  const a = await atIncident(t, {}, { skew: night });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the button');
  assert.deepEqual(bar(a), ['Acknowledge', 'Mute', 'Mark resolved']);
  assert.ok(a.$('.actbar [data-arg=ack]').classList.contains('pri-btn'));
  await a.press('.actbar [data-act=amenu]');
  const items = a.all('.actbar .amenu [role=menuitem]').map((e) => e.textContent.trim());
  assert.match(items[0], /^For 1 hour ?01:0\d$/);
  assert.match(items[1], /^For 4 hours ?04:0\d$/);
  assert.equal(items[2], 'Until Wed 08:00');
  assert.equal(items.length, 3);
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => a.text('.actbar .held'), 'the sentence');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/silences')[0].body, { incident_id: 'inc_disk', preset: '1h' });
  assert.match(a.text('.actbar .held'), /^Muted until 01:0\d GMT\+9 by Ada Lovelace\. Your phone rings again then if it is still broken\.$/);
  await pause(100);
  assert.equal(a.toasts(), '');
  assert.deepEqual(bar(a).map((t) => t.slice(0, 5)), ['Ackno', 'Muted', 'Mark ']);
  assert.match(a.text('.inc[aria-current] .inc-mute'), /^Muted until 01:0\d$/);
});

test('FR_ALERT_08 U6b_1 the Mute button keeps its place when the incident is acknowledged, and a resolved one has none', async (t) => {
  const a = await atIncident(t);
  await a.press('[data-act=move][data-arg=ack]');
  await until(() => !a.$('.actbar [data-arg=ack]'), 'acknowledged');
  assert.deepEqual(bar(a), ['Mute', 'Mark resolved']);
  await until(() => !a.$('.actbar [aria-busy]'), 'the buttons settle');
  await a.press('[data-act=move][data-arg=resolved]');
  await until(() => a.$('[data-arg=open]'), 'resolved');
  assert.equal(a.$('.actbar [data-act=amenu]'), null);
  assert.equal(a.$('.actbar .held'), null);
});

test('FR_ALERT_08 U6b_2 Unmute ends the silence and does not promise a message at once', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_disk' })] });
  await until(() => a.text('.actbar .held'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => !a.$('.actbar .held'), 'unmuted');
  assert.equal(calls(a.hub, 'DELETE /api/v1/silences/sil_a').length, 1);
  assert.match(a.toasts(), /Unmuted\. If it is still broken, the message can take up to 5 minutes\./);
});

test('FR_ALERT_08 U6b_2 Unmute of one cover says that another still holds the incident', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_disk' }), silence('b', { host: onWeb, ends_at: at(3 * HOUR) })] });
  await until(() => a.text('.actbar .held'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  assert.deepEqual(a.all('.amenu [data-act=aunmute]').map((e) => e.textContent.trim()), ['Unmute now', 'Unmute web-1']);
  await a.press('.amenu [data-act=aunmute][data-arg="sil_a incident inc_disk"]');
  await until(() => a.toasts().includes('Still held until'), 'the toast');
  assert.ok(a.$('.actbar .held'));
});

test('FR_ALERT_08 U6b_2 a mute made in another tab shows, and one that ends is gone without a reload', async (t) => {
  const a = await atIncident(t, {}, { skew: 0 });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  assert.equal(a.$('.actbar .held'), null);
  a.hub.silences.push(silence('a', { incident_id: 'inc_disk', ends_at: at(2500) }));
  a.hub.changedMutes();
  await until(() => a.$('.actbar .held'), 'muted');
  await until(() => !a.$('.actbar .held'), 'the end', 20000);
});

test('FR_ALERT_08 U6b_2 a mute with no event is read again within 15 seconds', async (t) => {
  const a = await atIncident(t);
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  a.hub.silences.push(silence('a', { incident_id: 'inc_disk' }));
  await until(() => a.$('.actbar .held'), 'muted', 20000);
});

test('FR_ALERT_08 U6b_1 the sentence says when the message waits for the morning summary, and when nothing is sent', async (t) => {
  const quiet = { timezone: 'Asia/Tokyo', quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00' };
  const a = await atIncident(t, { urgency: 'today', severity: 'warn' }, { settings: quiet, skew: night, silences: [silence('a', { incident_id: 'inc_disk', ends_at: at(night + HOUR) })] });
  await until(() => a.text('.actbar .held'), 'muted');
  assert.match(a.text('.actbar .held'), /it comes with the 08:00 summary/);
  assert.doesNotMatch(a.text('.actbar .held'), /rings/);
});

test('FR_ALERT_08 U6b_1 once a mute has ended the incident says the problem is still there', async (t) => {
  const a = await atIncident(t);
  a.hub.details.inc_disk = {
    timeline: [
      { id: 'iev_1', incident_id: 'inc_disk', ts: at(-3 * HOUR), type: 'opened', text: 'Opened', hot: true },
      { id: 'iev_3', incident_id: 'inc_disk', ts: at(-60000), type: 'unmuted', text: 'Mute ended', hot: false },
      { id: 'iev_2', incident_id: 'inc_disk', ts: at(-HOUR), type: 'muted', text: 'Notifications muted', hot: false },
    ],
  };
  a.hub.push('incident.changed', { incident_id: 'inc_disk', change: 'updated', status: 'open', severity: 'crit', host_id: 'hst_web-1', check_id: null });
  await until(() => a.text('.actbar .held').startsWith('The mute ended at '), 'the sentence');
  assert.match(a.text('.actbar .held'), /The problem is still there\.$/);
});

test('FR_ALERT_09 U6b_3 an incident under a maintenance window says which one and until when', async (t) => {
  const a = await atIncident(t, {}, { windows: [maintenance('Weekly updates')] });
  await until(() => a.text('.actbar .held'), 'held');
  assert.match(a.text('.actbar .held'), /^Maintenance “Weekly updates” holds notifications until (\S+ )?\S+ GMT\+9\. Your phone rings again/);
  assert.match(a.text('.inc[aria-current] .inc-mute'), /^Maintenance until /);
  await a.press('.actbar [data-act=amenu]');
  assert.match(a.text('.amenu'), /Maintenance “Weekly updates” also holds it/);
  assert.equal(a.$('.amenu [data-act=aunmute]'), null);
});

test('FR_ALERT_09 U6b_3 a window covers by rule and by host or group, as the hub does', async (t) => {
  const covers = async (affects, expected, more = {}) => {
    const a = await atIncident(t, more, { windows: [maintenance('w', { affects })], hub: { checks: [] } });
    await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
    await pause(50);
    assert.equal(!!a.$('.actbar .held'), expected, JSON.stringify(affects));
    a.app.run('STORE.stream.stop()');
  };
  await covers({ rules: ['rul_disk'], hosts: ['hst_web-1'] }, true);
  await covers({ rules: ['rul_other'], hosts: '*' }, false);
  await covers({ rules: '*', hosts: ['hst_db-1'] }, false);
  await covers({ rules: '*', hosts: [], groups: ['grp_1'] }, true);
  await covers({ rules: '*', hosts: [], groups: ['grp_2'] }, false);
});

test('FR_ALERT_09 U6b_3 a group does not cover a check that is filed in another group', async (t) => {
  const check = { id: 'chk_api', name: 'api', group: { id: 'grp_x', name: 'External' }, host: onWeb };
  const a = await atIncident(t, { check: { id: 'chk_api', name: 'api' } }, { windows: [maintenance('w', { affects: { rules: '*', hosts: [], groups: ['grp_1'] } })], hub: { checks: [check] } });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  await pause(50);
  assert.equal(a.$('.actbar .held'), null);
  a.hub.windows[0].affects.groups = ['grp_x'];
  a.hub.changedMutes();
  await until(() => a.$('.actbar .held'), 'the check’s own group');
});

test('FR_ALERT_08 U6b_7 what is muted shows on Overview, Incidents and Alerts with its cause and end', async (t) => {
  const a = await open(t, { rules: [disk()], silences: [silence('a', { host: onWeb, ends_at: at(2 * HOUR) })] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.match(a.text('.mutes'), /^web-1 muted until \S+( \S+)? by Grace$/);
  assert.match(a.$('tr.row .hmute').getAttribute('title'), /^Muted by Grace, until /);
  await a.app.go('#/incidents');
  assert.match(a.text('.mutes'), /^web-1 muted until /);
  a.hub.silences.push(silence('b', { rule: { id: 'rul_disk', name: 'Disk almost full' }, ends_at: at(30 * HOUR) }));
  a.hub.changedMutes();
  await until(() => a.text('.mutes').includes('+1 more'), 'the second');
  assert.match(a.text('.mutes'), /^Disk almost full muted until \S+ \S+ by Grace ?\+1 more$/);
  await a.press('.mutes button');
  await until(() => a.$('.a-muted'), 'the list');
  assert.equal(a.all('.a-muted').length, 2);
  assert.match(a.text('.a-muted'), /Disk almost full.*until .*Muted by Grace/);
  assert.match(a.text('#astat'), /2 mutes/);
});

test('FR_ALERT_08 FR_ALERT_09 ARY101_N1 windows and mutes are counted apart, and the end is written when there is one thing', async (t) => {
  const forever = { kind: 'weekly', weekdays: ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'], start_time: '00:00', duration_minutes: 1440 };
  const mute = (id) => silence(id, { host: onWeb });
  const a = await open(t, { hash: '#/alerts', rules: [disk()], silences: [mute('a'), mute('b'), mute('c')], windows: [maintenance('w')] });
  const counted = () => a.text('#astat [data-act=mutes]');
  for (const [silences, windows, expected] of [
    [3, [maintenance('w')], /^1 window on · 3 mutes$/],
    [1, [maintenance('w'), maintenance('x')], /^2 windows on · 1 mute$/],
    [0, [maintenance('w'), maintenance('x')], /^2 windows on$/],
    [2, [], /^2 mutes$/],
    [1, [], /^1 mute ?until (\w{3} )?\d\d:\d\d$/],
    [0, [maintenance('w')], /^1 window on ?until (\w{3} )?\d\d:\d\d$/],
    [0, [maintenance('w', forever)], /^1 window on ?with no end$/],
  ]) {
    Object.assign(a.hub, { silences: [mute('a'), mute('b'), mute('c')].slice(0, silences), windows });
    a.hub.changedMutes();
    await until(() => expected.test(counted()), `${expected}`);
  }
  Object.assign(a.hub, { windows: [] });
  a.hub.changedMutes();
  await until(() => !a.$('#astat [data-act=mutes]'), 'nothing muted');
});

test('FR_ALERT_08 U6b_7 a hub with nothing muted has no line and no space kept for one, on Overview or Incidents', async (t) => {
  const a = await open(t);
  assert.equal(a.$('.mutes'), null);
  await a.app.go('#/incidents');
  await until(() => a.$('.ilist'), 'the inbox');
  assert.equal(a.$('.mutes'), null);
});

test('FR_ALERT_08 U6b_7 a muted incident of a resolved alert is not listed', async (t) => {
  const a = await open(t, { silences: [silence('a', { incident_id: 'inc_gone' })] });
  await pause(100);
  assert.equal(a.text('.mutes'), '');
});

test('FR_ALERT_09 U6b_7 a window that is always on is listed without an end', async (t) => {
  const run = { starts_at: at(-HOUR), ends_at: at(23 * HOUR) };
  const always = maintenance('Freeze', { kind: 'weekly', weekdays: ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'], start_time: '00:00', duration_minutes: 1440, next_runs: [run] });
  const a = await open(t, { windows: [always] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.equal(a.text('.mutes'), 'Maintenance “Freeze” is always on');
  assert.match(a.$('tr.row .hmute').getAttribute('title'), /Freeze.*with no end/);
});

test('FR_ALERT_09 U6b_7 a window with gaps ends, and back-to-back runs are one', async (t) => {
  const joint = at(23 * HOUR);
  const runs = [{ starts_at: at(-HOUR), ends_at: joint }, { starts_at: joint, ends_at: at(47 * HOUR) }, { starts_at: at(7 * 24 * HOUR), ends_at: at(8 * 24 * HOUR) }];
  const a = await open(t, { windows: [maintenance('Weekend', { kind: 'weekly', weekdays: ['sat', 'sun'], start_time: '00:00', duration_minutes: 1440, next_runs: runs })] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.equal(a.text('.mutes'), `Maintenance “Weekend” until ${a.app.run(`atText(${Date.parse(runs[1].ends_at)})`)}`);
});

test('FR_ALERT_08 U6b_2 a host is muted and unmuted from its page', async (t) => {
  const a = await open(t, { hash: '#/overview/hst_web-1' });
  await a.press('.dhead [data-act=amenu]');
  await a.press('.amenu [data-arg="host hst_web-1 4h"]');
  await until(() => a.text('.dhead .held'), 'muted');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/silences')[0].body, { host_id: 'hst_web-1', preset: '4h' });
  assert.match(a.text('.dhead .held'), /^Muted by Ada Lovelace, until /);
  assert.match(a.toasts(), /Your phone rings again then for what is still broken and not acknowledged\./);
  assert.equal(a.text('.dhead .amute-wrap > .btn'), 'Muted');
  await a.press('.dhead [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => !a.$('.dhead .held'), 'unmuted');
});

test('FR_ALERT_08 U6b_2 a muted rule says so in its row and detail, with who is still firing', async (t) => {
  const firing = [{ subject_type: 'host', subject_id: 'hst_web-1', subject_name: 'web-1', value: 95, since: at(-HOUR) }];
  const phone = [{ id: 'chn_p', name: 'Phone', type: 'ntfy' }];
  const a = await open(t, { hash: '#/alerts', rules: [disk({ channels: phone, status: { ...rule('x').status, state: 'firing', firing } })], channels: [channel('p', { name: 'Phone' })] });
  await a.press('.udet [data-act=amenu]');
  await a.press('.amenu [data-arg="rule rul_disk tomorrow_0800"]');
  await until(() => a.text('.arow .a-last').startsWith('Muted until'), 'the row');
  assert.match(a.text('#akick'), /^Muted until \S+ 08:00 ?Muted by Ada Lovelace\. Still firing: web-1 \(95%\)\. Your phone rings again then/);
  await a.press('[data-act=afilter][data-arg=muted]');
  assert.equal(a.all('.arow').length, 1);
  await a.press('.udet [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => a.text('.apage').includes('No rules match'), 'gone from Muted');
  await a.press('[data-act=afilter][data-arg=all]');
  await until(() => a.text('#akick').startsWith('Firing'), 'unmuted');
});

test('FR_ALERT_08 U6b_2 a firing rule names the hosts that are muted', async (t) => {
  const firing = [{ subject_type: 'host', subject_id: 'hst_web-1', subject_name: 'web-1', value: 95, since: at(-HOUR) }];
  const a = await open(t, { hash: '#/alerts', rules: [disk({ status: { ...rule('x').status, state: 'firing', firing } })], silences: [silence('a', { host: onWeb })] });
  await until(() => a.$('#akick'), 'the detail');
  assert.match(a.text('#akick'), /^Firing.*web-1 muted until /);
});

test('FR_UI_02 U6b_6 a viewer sees what is muted and has no control for it', async (t) => {
  const a = await atIncident(t, {}, { role: 'viewer', silences: [silence('a', { incident_id: 'inc_disk' })] });
  await until(() => a.text('.actbar .held'), 'muted');
  assert.equal(a.$('[data-act=amenu], [data-act=amute], [data-act=aunmute]'), null);
  await a.press('.mutes button');
  await until(() => a.$('.a-muted'), 'the list');
  assert.equal(a.$('[data-act=aunmute], [data-act=newwin], [data-act=winedit]'), null);
});

test('FR_ALERT_08 U6b_6 Escape closes the mute menu and the arrows move in it', async (t) => {
  const a = await atIncident(t);
  await a.press('.actbar [data-act=amenu]');
  const menu = a.$('.actbar .amenu');
  assert.equal(menu.hidden, false);
  const key = (name) => a.app.document.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: name, bubbles: true }));
  key('ArrowDown');
  assert.equal(a.app.document.activeElement.dataset.arg, 'incident inc_disk 1h');
  key('Escape');
  assert.equal(menu.hidden, true);
});

test('FR_ALERT_08 U6b_2 a refused mute is said, and the incident is not shown as muted', async (t) => {
  const a = await atIncident(t);
  a.hub.routes['POST /api/v1/silences'] = () => problem(503, 'busy');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=amute]');
  await until(() => a.toasts().includes('busy'), 'the refusal');
  assert.equal(a.$('.actbar .held'), null);
});

const win = (a) => a.all('.a-win').map((row) => row.textContent.replace(/\s+/g, ' ').trim());
const tokyo = (more = {}) => ({ timezone: 'Asia/Tokyo', quiet_enabled: false, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00', group_interval_seconds: 300, ...more });
const maintenanceTab = async (t, options = {}) => {
  const a = await open(t, { hash: '#/alerts', settings: tokyo(), rules: [disk(), rule('site', { name: 'Check failing', kind: 'check_failing' })], ...options });
  await a.press('[data-act=atab][data-arg=maintenance]');
  await until(() => a.$('.a-pagehead'), 'the tab');
  return a;
};
const form = async (a) => {
  await a.press('[data-act=newwin]');
  await until(() => a.$('#mw-save'), 'the form');
};

test('FR_ALERT_09 FR_ALERT_03 FR_CHECK_01 ARY101_N6 the forms list the hosts by name, and a change of status does not move them', async (t) => {
  const hosts = [host('web-10', { status: 'crit' }), host('db-primary', { status: 'warn' }), host('web-2'), host('API-prod')];
  const named = ['API-prod', 'db-primary', 'web-2', 'web-10'];
  const a = await maintenanceTab(t, { hosts });
  const turned = async () => {
    a.hub.hosts.reverse();
    a.hub.hosts.forEach((h) => (h.status = h.status === 'ok' ? 'crit' : 'ok'));
    a.hub.push('host.created', { host_id: 'hst_web-2' });
    await pause(1200);
  };
  const choices = (select) => JSON.parse(a.$(select).dataset.opts).filter((o) => String(o.value).includes('hst_')).map((o) => o.label);
  const ticks = () => a.all('#mw-hosts label').map((e) => e.textContent.trim());
  await form(a);
  assert.deepEqual(ticks(), named);
  await turned();
  assert.deepEqual(ticks(), named);
  await a.press('#mw-cancel');
  await a.press('[data-act=atab][data-arg=rules]');
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-scope'), 'the rule editor');
  assert.deepEqual(choices('#re-scope'), named);
  await turned();
  assert.deepEqual(choices('#re-scope'), named);
  await a.press('#re-cancel');
  await a.app.go('#/uptime');
  await a.press('[data-act=newcheck]');
  await until(() => a.$('#nc-host'), 'the check editor');
  assert.deepEqual(choices('#nc-host'), named);
});

const pickDay = async (a, day) => {
  while (!a.$(`.cal-pop [data-day="${day}"]`)) await a.press('.cal-pop [data-go="1"]');
  await a.press(`.cal-pop [data-day="${day}"]`);
};
const pickWindow = async (a, from, to) => {
  const [[start, startTime], [end, endTime]] = [from.split(' '), to.split(' ')];
  await a.press('#mw-range');
  await until(() => a.$('.cal-pop'), 'the calendar');
  await pickDay(a, start);
  a.type('.cal-pop [data-time=s]', startTime, 'change');
  await pickDay(a, end);
  a.type('.cal-pop [data-time=e]', endTime, 'change');
  await a.press('.cal-pop [data-done]');
};

test('FR_ALERT_09 ARY101_N7 the form says the dates of a one-off window in words, in the hub time zone, across midnight and a clock change', async (t) => {
  const a = await maintenanceTab(t, { skew: night, settings: tokyo({ timezone: 'Europe/London' }) });
  await form(a);
  assert.equal(a.$('#mw-range').getAttribute('aria-describedby'), 'mw-when');
  const said = () => a.text('#mw-when');
  assert.equal(said(), '1 h · in the hub’s time zone, Europe/London.');
  for (const [from, to, dates] of [
    ['2027-03-04 02:00', '2027-03-04 03:00', '1 h · Thu 4 Mar 02:00 to Thu 4 Mar 03:00'],
    ['2027-03-04 23:30', '2027-03-05 0030', '1 h · Thu 4 Mar 23:30 to Fri 5 Mar 00:30'],
    ['2027-03-28 00:30', '2027-03-28 02:30', '1 h · Sun 28 Mar 00:30 to Sun 28 Mar 02:30'],
    ['2027-10-31 00:30', '2027-10-31 03:00', '3 h 30 min · Sun 31 Oct 2027 00:30 to Sun 31 Oct 2027 03:00'],
  ]) {
    await pickWindow(a, from, to);
    const [length, chosen] = dates.split(' · ');
    assert.equal(said(), `${length} · in the hub’s time zone, Europe/London.`, `${from} to ${to}`);
    assert.equal(a.text('#mw-range').replace(' → ', ' to '), chosen, `${from} to ${to}`);
  }
  await a.press('#mw-kind [data-v=weekly]');
  assert.equal(said(), 'Ends at 03:00 · in the hub’s time zone, Europe/London.');
});

test('FR_ALERT_09 U6b_3 a one-off window is made in the hub time zone and listed with its run', async (t) => {
  const a = await maintenanceTab(t, { skew: night });
  await form(a);
  assert.match(a.modal(), /in the hub’s time zone, Asia\/Tokyo\./);
  a.type('#mw-name', 'Patching');
  await pickWindow(a, '2027-01-02 23:30', '2027-01-03 0030');
  await a.press('#mw-save');
  await until(() => a.all('.a-win').length === 1, 'the row');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/maintenance-windows')[0].body, {
    name: 'Patching', kind: 'once', starts_at: '2027-01-02T14:30:00.000Z', ends_at: '2027-01-02T15:30:00.000Z', affects: { rules: '*', hosts: '*' },
  });
});

test('FR_ALERT_09 U6b_3 a weekly window says its days, time, length and next three runs', async (t) => {
  const a = await maintenanceTab(t);
  await form(a);
  a.type('#mw-name', 'Weekly updates');
  await a.press('#mw-kind [data-v=weekly]');
  await a.press('#mw-save');
  assert.equal(a.text('#mw-err'), 'Tick at least one day.');
  a.tick('#mw-days input[value=sun]');
  a.type('#mw-mins', '90');
  await a.press('#mw-save');
  await until(() => a.all('.a-win').length === 1, 'the row');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/maintenance-windows')[0].body, { name: 'Weekly updates', kind: 'weekly', weekdays: ['sun'], start_time: '02:00', duration_minutes: 90, affects: { rules: '*', hosts: '*' } });
  a.hub.windows[0].next_runs = [7, 14, 21].map((days) => ({ starts_at: at(days * 24 * HOUR), ends_at: at(days * 24 * HOUR + 1.5 * HOUR) }));
  a.hub.windows[0].active_now = false;
  a.hub.changedMutes();
  await until(() => win(a)[0]?.includes('Next'), 'the runs');
  assert.match(win(a)[0], /Weekly updates ?Every Sun · 02:00–03:30/);
  assert.match(win(a)[0], /Affects all rules ?on all hosts/);
  assert.equal((win(a)[0].match(/ to /g) ?? []).length, 3);
});

test('FR_ALERT_09 U6b_3 the form says what a group does not cover and whether uptime counts', async (t) => {
  const a = await maintenanceTab(t);
  await form(a);
  assert.equal(a.text('#mw-uptime'), 'Checks it covers are not counted against uptime while it is on.');
  await a.press('#mw-where [data-v=some]');
  assert.match(a.text('#mw-where-some'), /A group covers its hosts and the checks filed in that group\. A check on one of these hosts that sits in another group, or in none, is not covered/);
  await a.press('#mw-what [data-v=some]');
  a.tick('#mw-rules input[value=rul_disk]');
  a.$('#mw-rules input').dispatchEvent(new a.app.window.Event('change', { bubbles: true }));
  assert.match(a.text('#mw-uptime'), /^Uptime still counts them/);
  a.tick('#mw-rules input[value=rul_site]');
  a.$('#mw-rules input').dispatchEvent(new a.app.window.Event('change', { bubbles: true }));
  assert.equal(a.text('#mw-uptime'), 'Checks it covers are not counted against uptime while it is on.');
});

test('FR_ALERT_09 U6b_3 a window for chosen groups, hosts and rules sends them, and an empty choice is refused', async (t) => {
  const a = await maintenanceTab(t);
  await form(a);
  a.type('#mw-name', 'w');
  await a.press('#mw-where [data-v=some]');
  await a.press('#mw-save');
  assert.match(a.text('#mw-err'), /Tick a group or a host/);
  a.tick('#mw-groups input[value=grp_1]');
  await a.press('#mw-what [data-v=some]');
  await a.press('#mw-save');
  assert.match(a.text('#mw-err'), /Tick a rule/);
  a.tick('#mw-rules input[value=rul_disk]');
  await a.press('#mw-save');
  await until(() => calls(a.hub, 'POST /api/v1/maintenance-windows').length, 'sent');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/maintenance-windows')[0].body.affects, { rules: ['rul_disk'], hosts: [], groups: ['grp_1'] });
  await until(() => win(a)[0]?.includes('group Production'), 'the row');
  assert.match(win(a)[0], /Affects Disk almost full ?on group Production/);
});

test('FR_ALERT_09 U6b_3 a window is edited with only what changed, and deleted after a question', async (t) => {
  const a = await maintenanceTab(t, { windows: [maintenance('Patching', { starts_at: at(HOUR), ends_at: at(2 * HOUR), active_now: false, next_runs: [{ starts_at: at(HOUR), ends_at: at(2 * HOUR) }] })] });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-save'), 'the form');
  assert.equal(a.$('#mw-name').value, 'Patching');
  a.type('#mw-name', 'Kernel');
  await a.press('#mw-save');
  await until(() => win(a)[0]?.startsWith('Kernel'), 'renamed');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_Patching')[0].body, { name: 'Kernel' });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-delete'), 'the form');
  await a.press('#mw-delete');
  await a.press('#mw-delete-yes');
  await until(() => a.text('.apage').includes('No maintenance window'), 'gone');
});

test('FR_ALERT_09 U6b_3 a refused schedule is said under its field', async (t) => {
  const a = await maintenanceTab(t, { skew: night });
  a.hub.routes['POST /api/v1/maintenance-windows'] = () => problem(422, 'invalid_schedule', { errors: [{ field: 'starts_at', code: 'out_of_range', message: 'Must be in the future.' }] });
  await form(a);
  a.type('#mw-name', 'w');
  await a.press('#mw-save');
  await until(() => a.text('#mw-range-err') === 'Must be in the future.', 'the error');
  await pickWindow(a, '2027-01-02 23:30', '2027-01-03 00:30');
  assert.equal(a.$('#mw-range-err'), null);
  assert.equal(a.$('#mw-range').getAttribute('aria-describedby'), 'mw-when');
});

test('FR_ALERT_09 U6b_3 the window that is on says until when, and a switched off one says so', async (t) => {
  const a = await maintenanceTab(t, { windows: [maintenance('on'), maintenance('off', { enabled: false, active_now: false })] });
  assert.match(win(a)[0], /On now ?until /);
  assert.match(win(a)[1], /Switched off/);
});

const quiet = async (t, settings = {}, options = {}) => open(t, { hash: '#/alerts', settings: tokyo(settings), rules: [disk({ channels: [{ id: 'chn_p', name: 'Phone', type: 'ntfy' }] }), rule('ram', { urgency: 'today', channels: [{ id: 'chn_p', name: 'Phone', type: 'ntfy' }] })], channels: [channel('p', { name: 'Phone' })], ...options });
const groups = (a) => a.all('.agrp').map((g) => g.textContent.replace(/\s+/g, ' ').trim());

test('FR_ALERT_10 U6b_4 quiet hours are switched on and say that Wake me up still rings and when the summary comes', async (t) => {
  const a = await quiet(t);
  await until(() => a.$('.as-q'), 'the switch');
  assert.equal(a.$('.as-q').getAttribute('aria-pressed'), 'false');
  await a.press('.as-q');
  await until(() => a.toasts().includes('Wake me up'), 'the toast');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/hub/settings')[0].body, { quiet_enabled: true });
  assert.match(a.toasts(), /From 23:00 to 07:00, Wake me up still rings\. Tell me today alerts arrive together in one summary at 08:00\./);
  assert.equal(a.$('.as-q').getAttribute('aria-pressed'), 'true');
  assert.match(groups(a)[0], /Wake me up ?Phone · pushes day or night, quiet hours too/);
  assert.match(groups(a)[1], /Tell me today ?Phone · 23:00–07:00 waits for the 08:00 summary/);
});

test('FR_ALERT_10 U6b_4 the hours and the summary time are changed, and only what changed is sent', async (t) => {
  const a = await quiet(t, { quiet_enabled: true });
  await a.press('[data-act=qedit]');
  await until(() => a.$('#q-save'), 'the dialog');
  assert.equal(a.text('#q-say'), 'From 23:00 to 07:00, Wake me up still rings. Tell me today alerts arrive together in one summary at 08:00.');
  a.type('#q-quiet_start', '22:00');
  a.type('#q-digest_time', '07:30');
  assert.match(a.text('#q-say'), /From 22:00 to 07:00.*at 07:30/);
  await a.press('#q-save');
  await until(() => a.text('.as-q').includes('2') && !a.$('#q-save'), 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/hub/settings')[0].body, { quiet_start: '22:00', digest_time: '07:30' });
  assert.match(groups(a)[1], /22:00–07:00 waits for the 07:30 summary/);
});

test('FR_ALERT_10 U6b_4 a quiet switch that is refused goes back', async (t) => {
  const a = await quiet(t);
  a.hub.routes['PATCH /api/v1/hub/settings'] = () => problem(503, 'busy');
  await a.press('.as-q');
  await until(() => a.toasts().includes('busy'), 'refused');
  assert.equal(a.$('.as-q').getAttribute('aria-pressed'), 'false');
});

test('FR_UI_02 U6b_6 a viewer reads the quiet hours and cannot switch them', async (t) => {
  const a = await quiet(t, { quiet_enabled: true }, { role: 'viewer' });
  await until(() => a.text('#astat').includes('Quiet hours'), 'the line');
  assert.match(a.text('#astat'), /Quiet hours 23:00–07:00/);
  assert.equal(a.$('.as-q, [data-act=qedit]'), null);
});

const beat = async (t, { settings = {}, status = {}, ...options } = {}) => {
  const a = await open(t, { hash: '#/alerts', settings: tokyo({ heartbeat_url_set: false, ...settings }), status: { heartbeat: status }, rules: [disk()], ...options });
  await a.press('[data-act=atab][data-arg=channels]');
  await until(() => a.$('.a-hb'), 'the row');
  return a;
};

test('FR_HUB_05 U6b_5 a heartbeat URL is saved, tested and never shown again', async (t) => {
  const a = await beat(t);
  assert.match(a.text('.a-hb'), /Tells you when this hub itself is down/);
  assert.match(a.text('.a-hb'), /nobody is told if this hub dies/);
  assert.equal(a.$('[data-act=hbtest]'), null);
  await a.press('[data-act=hbedit]');
  await a.press('#hb-save');
  assert.match(a.text('#hb-url-err'), /Paste the URL/);
  a.type('#hb-url', 'https://hc-ping.com/TESTTESTTEST');
  await a.press('#hb-save');
  await until(() => a.$('[data-act=hbtest]'), 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/hub/settings')[0].body, { heartbeat_url: 'https://hc-ping.com/TESTTESTTEST' });
  assert.doesNotMatch(a.app.document.body.innerHTML, /hc-ping\.com\/TEST/);
  await a.press('[data-act=hbtest]');
  await until(() => a.text('.a-hb').includes('Delivered'), 'the test');
  assert.match(a.text('.a-hb'), /The service took the call/);
  await a.press('[data-act=hbedit]');
  assert.equal(a.$('#hb-url').value, '');
});

test('FR_HUB_05 U6b_5 a failed test and a failed call say why', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true }, status: { last_error: 'http_4xx (404)', last_error_at: at(-60000) } });
  assert.match(a.text('.a-hb'), /The last call failed, 1 min ago\. The service refused the call \(HTTP 404\)\. Copy its URL again\./);
  a.hub.beat = { ok: false, latency_ms: 1, http_status: null, error: 'dns_failed' };
  await a.press('[data-act=hbtest]');
  await until(() => a.text('.a-hb').includes('Failed'), 'the test');
  assert.match(a.text('.a-hb'), /The server name could not be looked up/);
  assert.match(a.text('#astat'), /Heartbeat · failing/);
});

test('FR_HUB_05 ARY101_N4 a test that fails like the last call does writes the cause once', async (t) => {
  const failed = { last_error: 'http_4xx (404)', last_error_at: at(-60000) };
  const a = await beat(t, { settings: { heartbeat_url_set: true }, status: failed });
  a.hub.beat = { ok: false, latency_ms: 1, http_status: 404, error: 'http_4xx (404)' };
  await a.press('[data-act=hbtest]');
  await until(() => a.text('.a-hb').includes('Failed'), 'the test');
  assert.match(a.text('.a-hb'), /The last call failed, 1 min ago\. ?Failed ?test <1 min ago ?The service refused the call \(HTTP 404\)\. Copy its URL again\./);
  assert.equal(a.text('.a-hb').match(/refused/g).length, 1);
  a.hub.status.heartbeat = { ...failed, configured: true, last_error: 'timeout' };
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.a-hb').includes('No answer within 10 seconds'), 'another cause is said again');
  a.hub.status.heartbeat = { ...failed, configured: true };
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.a-hb').match(/refused/g)?.length === 1 && !a.text('.a-hb').includes('No answer'), 'and once again');
  a.hub.settings.updated_at = at();
  a.hub.push('hub.status_changed', {});
  await until(() => !a.text('.a-hb').includes('Failed'), 'the test of the settings before is gone');
  assert.equal(a.text('.a-hb').match(/refused/g)?.length, 1, 'the cause stays');
});

test('FR_HUB_14 U6b_5 a call the hub holds back says why', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true }, status: { skipped_reason: 'database_failing' } });
  assert.match(a.text('.a-hb'), /The hub is holding it back\. The hub cannot write or read its database/);
  a.hub.status.heartbeat = { skipped_reason: null, last_ok_at: at(-1000) };
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.a-hb').includes('Last call <1 min ago'), 'working again');
});

test('FR_HUB_05 U6b_5 a refused URL is said under the field, and removing asks first', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true } });
  a.hub.routes['PATCH /api/v1/hub/settings'] = () => problem(422, 'target_blocked', { errors: [{ field: 'heartbeat_url', code: 'invalid_format', message: 'This address is not allowed.' }] });
  await a.press('[data-act=hbedit]');
  a.type('#hb-url', 'http://192.168.1.10/ping');
  await a.press('#hb-save');
  await until(() => a.text('#hb-url-err').includes('This address is not allowed'), 'refused');
  assert.match(a.text('#hb-url-err'), /private network/);
  delete a.hub.routes['PATCH /api/v1/hub/settings'];
  await a.press('#hb-remove');
  assert.match(a.modal(), /Remove the heartbeat URL\?/);
  await a.press('#hb-remove-yes');
  await until(() => a.text('.a-hb').includes('No URL saved'), 'removed');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/hub/settings').at(-1).body, { heartbeat_url: null });
});

test('FR_SETUP_06 U6b_5 the first steps lead to the heartbeat dialog', async (t) => {
  const a = await open(t, { settings: tokyo({ heartbeat_url_set: false }), tested: true });
  await a.press('[data-act=hbopen]');
  await until(() => a.$('#hb-url'), 'the dialog');
});

test('FR_UI_02 U6b_6 a viewer sees the heartbeat state without controls', async (t) => {
  const a = await beat(t, { role: 'viewer', settings: { heartbeat_url_set: true }, status: { last_ok_at: at(-120000) } });
  assert.match(a.text('.a-hb'), /Last call 2 min ago/);
  assert.equal(a.$('[data-act=hbedit], [data-act=hbtest]'), null);
});

const channelsTab = async (t, options) => {
  const a = await open(t, { hash: '#/alerts', ...options });
  await a.press('[data-act=atab][data-arg=channels]');
  await until(() => a.$('.a-pagehead'), 'the channels tab');
  return a;
};

test('FR_ALERT_15 U6b_6 a check rule for the External group can be saved again', async (t) => {
  const stored = rule('site', { name: 'Check failing', kind: 'check_failing', scope: { type: 'group', id: 'grp_x' }, params: { consecutive_failures: 3, recover_passes: 2 } });
  const a = await open(t, { hash: '#/alerts', rules: [stored] });
  await a.press('.udet [data-act=aedit]');
  await until(() => a.$('#re-save'), 'the editor');
  assert.equal(a.text('#re-scope .msel-v'), 'Group: External');
  assert.equal(a.$('#re-save').disabled, false);
});

test('FR_NOTIF_01 U6b_6 Back does not close the topic that is shown once', async (t) => {
  const a = await channelsTab(t);
  await a.press('[data-act=newchan]');
  await a.press('#ch-save');
  await until(() => a.$('#ch-topic-shown'), 'the topic');
  await a.app.go('#/overview');
  assert.equal(a.text('#modal-scrim:not([hidden]) #ch-topic-shown'), 'TESTTESTTESTTEST');
  await a.press('#ch-done');
  await until(() => a.$('#modal-scrim').hidden || a.$('#modal-scrim').hasAttribute('data-leave'), 'closed');
});

test('FR_NOTIF_01 U6b_6 a new webhook address does not drop the header unasked', async (t) => {
  const hook = channel('hook', { type: 'webhook', summary: 'JSON', config: { url_host: 'old.example.net', header_name: 'Authorization' }, secret_hints: { url: 'abcd', header_value: 'wxyz' } });
  const a = await channelsTab(t, { channels: [hook] });
  await a.press('[data-act=chedit]');
  await until(() => a.$('#ch-save'), 'the form');
  a.type('#ch-url', 'https://new.example.net/hook');
  await a.press('#ch-save');
  assert.match(a.text('#ch-header_value-err'), /Type the value of the header again, the address changed\. Or tick Remove the header\./);
  assert.equal(calls(a.hub, 'PATCH /api/v1/channels/chn_hook').length, 0);
  a.tick('#ch-drop');
  await a.press('#ch-save');
  await until(() => calls(a.hub, 'PATCH /api/v1/channels/chn_hook').length, 'sent');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_hook')[0].body.config, { url: 'https://new.example.net/hook', header_name: '', header_value: '', format: 'json' });
});

test('FR_NOTIF_03 U6b_6 a slow read of the channels that began before a test never brings the old result back', async (t) => {
  const a = await channelsTab(t, { channels: [channel('phone', { name: 'Phone', last_test_at: at(-HOUR), last_test_ok: true })] });
  await pause(400);
  const stale = JSON.stringify({ items: a.hub.channels, next_cursor: null });
  let answer;
  a.hub.routes['GET /api/v1/channels'] = () => new Promise((resolve) => { answer ??= () => resolve(new Response(stale)); });
  a.hub.push('hub.status_changed', {});
  await until(() => answer, 'the read');
  delete a.hub.routes['GET /api/v1/channels'];
  a.hub.testResult = { ok: false, latency_ms: 5, http_status: 500, error: 'http_5xx (500)' };
  const seen = [];
  new a.app.window.MutationObserver(() => seen.push(a.text('.a-res'))).observe(a.$('#view'), { childList: true, subtree: true });
  await a.press('[data-act=atest]');
  await until(() => a.text('.a-chan .a-res').includes('Failed'), 'the failure');
  const from = seen.length;
  answer();
  await pause(600);
  assert.match(a.text('.a-chan .a-res'), /Failed/);
  assert.deepEqual(seen.slice(from).filter((text) => text.includes('Delivered')), []);
});

test('FR_ALERT_10 U6b_4 the palette switches the quiet hours of the hub', async (t) => {
  const a = await quiet(t);
  await until(() => a.$('.as-q'), 'the switch');
  a.app.run("openCmdk()");
  const item = () => [...a.app.document.querySelectorAll('#cmdk-scrim [role=option]')].find((e) => e.textContent.includes('Quiet hours: turn on'));
  await until(() => { const input = a.$('#cmdk-scrim input'); input.value = 'quiet'; input.dispatchEvent(new a.app.window.Event('input', { bubbles: true })); return item(); }, 'the action');
  assert.match(item().textContent, /23:00–07:00/);
  item().click();
  await until(() => calls(a.hub, 'PATCH /api/v1/hub/settings').length, 'sent');
});

test('FR_ALERT_08 U6b_1 an acknowledged incident promises no further message', async (t) => {
  const a = await atIncident(t, { status: 'ack', acked_at: at() });
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => a.text('.actbar .held'), 'muted');
  assert.match(a.text('.actbar .held'), /It is acknowledged, so nothing is sent when this ends\.$/);
  assert.doesNotMatch(a.toasts(), /rings/);
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => a.toasts().includes('Unmuted. It is acknowledged, so no message is sent.'), 'the toast');
});

test('FR_ALERT_08 U6b_1 a mute that ran out is said before the hub has written it, but never for a newer mute not yet read', async (t) => {
  const a = await atIncident(t);
  const events = (ts) => ({ timeline: [{ id: 'iev_2', incident_id: 'inc_disk', ts, type: 'muted', text: 'Notifications muted', hot: false }] });
  const reread = () => a.hub.push('incident.changed', { incident_id: 'inc_disk', change: 'updated', status: 'open', severity: 'crit', host_id: 'hst_web-1', check_id: null });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  a.hub.details.inc_disk = events(at(60000));
  reread();
  await pause(600);
  assert.equal(a.$('.actbar .held'), null);
  a.hub.details.inc_disk = events(at(-HOUR));
  reread();
  await until(() => a.text('.actbar .held') === 'The mute ended. The problem is still there.', 'the sentence');
});

test('FR_UI_03 U6b_6 with the connection lost, the new writes are read-only and say why', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_disk' })] });
  await until(() => a.text('.actbar .held'), 'muted');
  await a.app.go('#/alerts');
  await a.press('[data-act=atab][data-arg=maintenance]');
  await until(() => a.$('.a-muted [data-act=aunmute]'), 'the list');
  a.hub.down = true;
  a.hub.cut();
  await until(() => a.$('.a-muted [data-act=aunmute]')?.getAttribute('aria-disabled') === 'true', 'read-only', 20000);
  for (const selector of ['[data-act=newwin]', '.as-q', '[data-act=qedit]']) assert.equal(a.$(selector).getAttribute('aria-disabled'), 'true', selector);
  assert.match(a.text('.apage'), /web-1|disk/);
});

test('FR_HUB_05 U6b_5 a test result is not shown to the next user of the tab', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true } });
  await a.press('[data-act=hbtest]');
  await until(() => a.text('.a-hb').includes('Delivered'), 'the test');
  await a.app.run('STORE.signedOut()');
  assert.equal(a.app.run('AL.beat'), undefined);
});

test('FR_ALERT_08 U6b_2 a mute of another incident does not hold this one, and a resolved incident says nothing about mutes', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_other' })] });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  await pause(100);
  assert.equal(a.$('.actbar .held'), null);
  a.hub.silences.push(silence('b', { rule: { id: 'rul_disk', name: 'Disk almost full' } }));
  a.hub.changedMutes();
  await until(() => a.$('.actbar .held'), 'muted by the rule');
  a.hub.move(a.hub.incidents[0], 'resolved');
  await until(() => a.$('.actbar [data-arg=open]'), 'resolved');
  assert.equal(a.$('.actbar .held'), null);
});

test('FR_ALERT_09 U6b_3 a switched off window holds nothing', async (t) => {
  const a = await atIncident(t, {}, { windows: [maintenance('off', { enabled: false })] });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  await pause(100);
  assert.equal(a.$('.actbar .held'), null);
  assert.equal(a.text('.mutes'), '');
});

test('FR_UI_02 U6b_6 a viewer has no empty mute control either', async (t) => {
  const a = await open(t, { hash: '#/overview/hst_web-1', role: 'viewer' });
  await until(() => a.$('.dhead h1'), 'the host');
  assert.equal(a.$('.amute-wrap'), null);
});

test('FR_ALERT_08 U6b_2 a slow read of the mutes never replaces a newer one', async (t) => {
  const a = await atIncident(t);
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  let answer;
  a.hub.routes['GET /api/v1/silences'] = () => new Promise((resolve) => { answer = () => resolve(new Response('{"items":[],"next_cursor":null}')); });
  a.hub.changedMutes();
  await until(() => answer, 'the slow read');
  delete a.hub.routes['GET /api/v1/silences'];
  a.hub.silences.push(silence('a', { incident_id: 'inc_disk' }));
  a.hub.changedMutes();
  await until(() => a.$('.actbar .held'), 'muted');
  answer();
  await pause(300);
  assert.ok(a.$('.actbar .held'));
});

test('FR_ALERT_08 U6b_7 the Overview line follows a mute that no event announces', async (t) => {
  const a = await open(t);
  a.hub.silences.push(silence('a', { host: onWeb }));
  await until(() => a.text('.mutes').startsWith('web-1 muted'), 'the line', 20000);
});

test('FR_ALERT_10 U6b_4 the same start and end is said to be no quiet hours, and a wake rule rings day or night', async (t) => {
  const a = await quiet(t, { quiet_enabled: true });
  await a.press('[data-act=qedit]');
  await until(() => a.$('#q-save'), 'the dialog');
  a.type('#q-quiet_end', '23:00');
  assert.equal(a.text('#q-say'), 'The same start and end means no quiet hours.');
  a.app.run('closeModal()');
  await a.app.go('#/alerts/rul_disk');
  await until(() => a.text('.udet h2') === 'Disk almost full', 'the wake rule');
  assert.equal(a.text('#adest .mu'), 'Pushes the moment it fires, day or night.');
  await a.app.go('#/alerts/rul_ram');
  await until(() => a.text('.udet h2') === 'ram', 'the other rule');
  assert.match(a.text('#adest .mu'), /From 23:00 to 07:00 it waits for the 08:00 summary\./);
});

test('FR_HUB_05 U6b_5 a test the hub refuses says why', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true } });
  for (const [code, said] of [['heartbeat_not_configured', /No URL is saved\./], ['secret_needs_reentry', /cannot be read\. Add it again\./]]) {
    a.hub.routes['POST /api/v1/hub/heartbeat/test'] = () => problem(409, code);
    await a.press('[data-act=hbtest]');
    await until(() => said.test(a.text('.a-hb')), code);
  }
});

test('FR_ALERT_08 U6b_2 a rule the hub still calls muted is not shown as muted once nothing covers it', async (t) => {
  const a = await open(t, { hash: '#/alerts', rules: [disk({ status: { ...rule('x').status, state: 'muted', muted_until: at(-1000) } })] });
  await until(() => a.$('#akick'), 'the detail');
  assert.match(a.text('#akick'), /^Quiet/);
  assert.doesNotMatch(a.text('.arow'), /Muted/);
});

test('FR_ALERT_08 U6b_1 a mute taken back within a second is still said to have ended, with nothing else changing', async (t) => {
  const a = await atIncident(t);
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  a.hub.details.inc_disk = { timeline: [{ id: 'iev_2', incident_id: 'inc_disk', ts: at(500), type: 'muted', text: 'Notifications muted', hot: false }] };
  a.hub.push('incident.changed', { incident_id: 'inc_disk', change: 'updated', status: 'open', severity: 'crit', host_id: 'hst_web-1', check_id: null });
  await pause(600);
  assert.equal(a.$('.actbar .held'), null);
  await until(() => a.text('.actbar .held') === 'The mute ended. The problem is still there.', 'the sentence', 20000);
});

const evening = skewTo('2026-12-28T18:05:00Z');
const weekday = skewTo('2026-12-28T01:00:00Z');

test('FR_ALERT_08 U6b_1 a shorter mute chosen after a longer one is the one that counts, and the toast says the real end', async (t) => {
  const a = await atIncident(t, {}, { skew: evening });
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-arg="incident inc_disk tomorrow_0800"]');
  await until(() => a.text('.actbar .held').startsWith('Muted until Wed 08:00'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => /^Muted until 04:0\d /.test(a.text('.actbar .held')), 'the shorter mute');
  assert.equal(calls(a.hub, 'DELETE /api/v1/silences/sil_1').length, 1);
  await pause(100);
  assert.equal(a.toasts(), '');
});

test('FR_ALERT_08 U6b_1 a mute that ends inside a longer cover says how long it is still held', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('r', { rule: { id: 'rul_disk', name: 'Disk almost full' }, ends_at: at(9 * HOUR) })] });
  await until(() => a.text('.actbar .held'), 'muted by the rule');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => a.toasts(), 'the toast');
  assert.match(a.toasts(), /^Your mute ends \S+( \S+)?, but this stays held until .+: Muted by Grace\.$/);
  assert.equal(a.hub.calls.filter((c) => c.key.startsWith('DELETE')).length, 0);
});

test('FR_ALERT_08 U6b_7 when the mutes cannot be read, no screen says that nothing is muted', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_disk' })], windows: [maintenance('Freeze')], hub: { routes: { 'GET /api/v1/silences': () => problem(429, 'rate_limited') } } });
  a.hub.details.inc_disk = { timeline: [{ id: 'iev_2', incident_id: 'inc_disk', ts: at(-HOUR), type: 'muted', text: 'Notifications muted', hot: false }] };
  a.hub.incidentChanged(a.hub.incidents[0]);
  await until(() => a.text('.actbar .held') === 'Could not read whether this is muted. Trying again.', 'the incident');
  assert.equal(a.text('.mutes'), 'Could not read what is muted. Trying again.');
  await a.app.go('#/alerts');
  await a.press('[data-act=atab][data-arg=maintenance]');
  await until(() => a.$('.a-pagehead'), 'the tab');
  assert.match(a.text('.a-page'), /Could not read what is muted/);
  assert.doesNotMatch(a.text('.a-page'), /Nothing is muted|No maintenance window/);
  assert.match(a.text('#astat'), /Mutes not read/);
  delete a.hub.routes['GET /api/v1/silences'];
  a.hub.changedMutes();
  await until(() => a.$('.a-win') && a.$('.a-muted'), 'read again');
  assert.doesNotMatch(a.text('.apage'), /not read/);
});

test('FR_ALERT_08 U6b_2 a mute and an unmute the hub took show even when the next read fails', async (t) => {
  const a = await atIncident(t);
  await a.press('.actbar [data-act=amenu]');
  a.hub.routes['GET /api/v1/silences'] = () => problem(429, 'rate_limited');
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => a.text('.actbar .held').startsWith('Muted until'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => a.toasts().includes('Unmuted.'), 'the toast');
  assert.doesNotMatch(a.toasts(), /Still held/);
  assert.equal(a.$('.actbar .held'), null);
});

test('FR_ALERT_10 ARY142 an alert acknowledged in quiet hours says what the summary will do with it', async (t) => {
  const a = await atIncident(t, { urgency: 'today', severity: 'warn' }, { skew: evening });
  await until(() => a.text('.actbar .held') === 'Quiet hours: not sent yet, it comes with the 08:00 summary.', 'waiting');
  await a.press('[data-act=move][data-arg=ack]');
  await until(() => a.text('.actbar .held') === 'Acknowledged: the 08:00 summary lists it only if it has other news.', 'acknowledged');
});

test('FR_ALERT_10 U6b_4 in quiet hours an unmuted alert is promised with the summary, not in minutes', async (t) => {
  const today = { urgency: 'today', severity: 'warn' }, mine = silence('a', { incident_id: 'inc_disk', starts_at: at(evening - HOUR), ends_at: at(evening + HOUR) });
  const a = await atIncident(t, today, { skew: evening, silences: [mine] });
  await until(() => a.text('.actbar .held'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => a.toasts().includes('Unmuted'), 'the toast');
  assert.match(a.toasts(), /^Unmuted\. If it is still broken, it comes with the 08:00 summary\./);
  await until(() => a.text('.actbar .held') === 'Quiet hours: not sent yet, it comes with the 08:00 summary.', 'the reason nothing rang');
  await a.app.go('#/overview/hst_web-1');
  await a.press('.dhead [data-act=amenu]');
  await a.press('.amenu [data-arg="host hst_web-1 1h"]');
  await until(() => a.toasts().includes('not acknowledged. Tell me today alerts wait for the 08:00 summary.'), 'the host');
});

test('FR_ALERT_09 U6b_3 a window on more than three days in a row says its real end', async (t) => {
  const midnight = Date.parse('2026-12-27T15:00:00Z'), runs = [0, 1, 2].map((d) => ({ starts_at: new Date(midnight + d * 24 * HOUR).toISOString(), ends_at: new Date(midnight + (d + 1) * 24 * HOUR).toISOString() }));
  const a = await open(t, { skew: weekday, windows: [maintenance('Move', { kind: 'weekly', weekdays: ['mon', 'tue', 'wed', 'thu', 'fri'], start_time: '00:00', duration_minutes: 1440, next_runs: runs })] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.equal(a.text('.mutes'), 'Maintenance “Move” until Sat 00:00');
});

test('FR_ALERT_09 U6b_3 an hour the clock skips is read as the hub reads it', async (t) => {
  const a = await open(t, { settings: { timezone: 'America/New_York' } });
  const utc = (wall) => a.app.run(`fromHubWall('${wall}')`);
  assert.equal(utc('2027-03-14T02:30'), '2027-03-14T07:30:00.000Z');
  assert.equal(utc('2027-03-14T03:30'), '2027-03-14T07:30:00.000Z');
  assert.equal(utc('2027-11-07T01:30'), '2027-11-07T05:30:00.000Z');
});

test('FR_ALERT_08 U6b_2 a firing rule names the check that is muted by its host, and the incident that is', async (t) => {
  const check = { id: 'chk_api', name: 'api' }, mine = incident('api', { check, subject_type: 'check', rule: { id: 'rul_site', name: 'Check failing', kind: 'check_failing' } });
  const firing = [{ subject_type: 'check', subject_id: 'chk_api', subject_name: 'api', value: null, since: at(-HOUR), incident_id: 'inc_api' }];
  const site = rule('site', { name: 'Check failing', kind: 'check_failing', params: { consecutive_failures: 3, recover_passes: 2 }, status: { ...rule('x').status, state: 'firing', firing } });
  const a = await open(t, { hash: '#/alerts', incidents: [mine], rules: [site], silences: [silence('a', { host: onWeb })] });
  await until(() => a.text('#akick').includes('api muted until'), 'by the host');
  a.hub.silences = [silence('b', { incident_id: 'inc_api' })];
  a.hub.changedMutes();
  await until(() => a.app.run('STORE.state.mutes.silences[0].id') === 'sil_b', 'the other mute');
  assert.match(a.text('#akick'), /api muted until/);
});

test('FR_HUB_05 U6b_5 a heartbeat that stopped going out is not shown as fine, to a viewer either', async (t) => {
  const a = await beat(t, { role: 'viewer', settings: { heartbeat_url_set: true }, status: { last_ok_at: at(-7 * HOUR) } });
  assert.match(a.text('.a-hb'), /The last call went out 7 h ago\. It should go out every minute\./);
  assert.match(a.text('.as-hb'), /Heartbeat · no recent call/);
  assert.ok(a.$('.as-hb').classList.contains('warn-ink'));
});

test('FR_HUB_05 U6b_5 the call of every minute changes its time and leaves the page alone', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true }, status: { last_ok_at: at(-120000) } });
  await a.press('[data-act=atab][data-arg=rules]');
  await until(() => a.$('.adet h2'), 'the rule');
  await pause(400);
  a.app.window.getSelection().selectAllChildren(a.$('.adet h2'));
  const line = a.text('.as-hb'), heading = a.$('.adet h2');
  a.hub.status = { heartbeat: { last_ok_at: at() } };
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.as-hb') !== line, 'the new time');
  await pause(300);
  assert.equal(a.$('.adet h2'), heading);
  assert.equal(String(a.app.window.getSelection()), 'Disk almost full');
});

const long = (hours, more = {}) => silence('far', { host: onWeb, ends_at: at(hours * HOUR), ...more });
const later = { starts_at: at(2 * HOUR), ends_at: at(5 * HOUR) };
const now = { starts_at: at(-HOUR), ends_at: at(2 * HOUR) };

test('FR_ALERT_08 U6b_2 an end more than six days away is said with its date', async (t) => {
  const a = await open(t, { silences: [long(7 * 24)] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.match(a.text('.mutes'), /muted until \d{1,2} \w{3} \d\d:\d\d/);
});

test('FR_ALERT_09 U6b_3 a window that follows another is counted however they are listed', async (t) => {
  const a = await atIncident(t, {}, { windows: [maintenance('second', { active_now: false, ...later, next_runs: [later] }), maintenance('first', { ...now, next_runs: [now] })] });
  await until(() => a.text('.actbar .held'), 'held');
  assert.match(a.text('.actbar .held'), new RegExp(`until ${a.app.run(`atText(${Date.parse(later.ends_at)})`)} `));
});

test('FR_ALERT_08 U6b_2 a mute of a rule on one server does not cover another server', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { rule: { id: 'rul_disk', name: 'Disk almost full' }, host: { id: 'hst_db-1', name: 'db-1' } })] });
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  await pause(100);
  assert.equal(a.$('.actbar .held'), null);
});

test('FR_ALERT_08 U6b_1 a mute of a rule that only logs promises no ring', async (t) => {
  const a = await atIncident(t, { urgency: 'log' }, { silences: [silence('a', { incident_id: 'inc_disk' })] });
  await until(() => a.text('.actbar .held'), 'muted');
  assert.match(a.text('.actbar .held'), /This is only logged, so nothing is sent either way\./);
  await a.press('.actbar [data-act=amenu]');
  assert.match(a.text('.actbar .amenu'), /Just log it never notifies/);
});

test('FR_ALERT_08 U6b_2 Unmute now ends every mute on the incident itself', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_disk' }), silence('b', { incident_id: 'inc_disk', ends_at: at(3 * HOUR) })] });
  await until(() => a.text('.actbar .held'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => !a.$('.actbar .held'), 'unmuted');
  assert.equal(a.hub.calls.filter((c) => c.key.startsWith('DELETE /api/v1/silences/')).length, 2);
});

test('FR_ALERT_08 U6b_1 the menu names who muted and until when, and the new time replaces that mute however long it was', async (t) => {
  for (const [hours, preset] of [[9, '1h'], [0.5, '4h']]) {
    const a = await atIncident(t, {}, { silences: [silence('grace', { incident_id: 'inc_disk', ends_at: at(hours * HOUR) })] });
    await until(() => a.text('.actbar .held'), 'muted');
    await a.press('.actbar [data-act=amenu]');
    assert.match(a.text('.actbar .amenu-was'), /^Muted by Grace until .+\. A new time replaces it\.$/);
    await a.press(`.amenu [data-arg="incident inc_disk ${preset}"]`);
    await until(() => calls(a.hub, 'DELETE /api/v1/silences/sil_grace').length, `the old ${hours} h one`);
    await until(() => /by Ada Lovelace/.test(a.text('.actbar .held')), 'mine');
    assert.equal(a.hub.silences.filter((s) => !s.ended_at).length, 1);
    a.app.run('STORE.stream.stop()');
  }
});

test('FR_ALERT_08 U6b_2 a mute set elsewhere a moment before is replaced too, and one of the whole server is left', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('host', { host: onWeb, ends_at: at(0.2 * HOUR) })] });
  await until(() => a.text('.actbar .held'), 'muted');
  await a.press('.actbar [data-act=amenu]');
  assert.equal(a.$('.actbar .amenu-was'), null);
  a.hub.silences.push(silence('new', { incident_id: 'inc_disk', ends_at: at(9 * HOUR) }));
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => calls(a.hub, 'DELETE /api/v1/silences/sil_new').length, 'replaced');
  assert.equal(calls(a.hub, 'DELETE /api/v1/silences/sil_host').length, 0);
});

test('FR_ALERT_08 U6b_1 the button says it is working until the hub answers, and a second tap does nothing', async (t) => {
  const a = await atIncident(t);
  let answer;
  a.hub.routes['POST /api/v1/silences'] = () => new Promise((resolve) => { answer = () => resolve(problem(503, 'busy')); });
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-arg="incident inc_disk 1h"]');
  await until(() => a.text('.actbar .amute-wrap > .btn') === 'Muting…', 'working');
  a.$('.actbar .amute-wrap > .btn').click();
  assert.equal(a.$('.actbar .amenu').hidden, true);
  answer();
  await until(() => a.text('.actbar .amute-wrap > .btn') === 'Mute', 'back');
});

test('FR_ALERT_08 U6b_2 the menu closes when the focus leaves it, and does not come back by itself', async (t) => {
  const a = await atIncident(t);
  await a.press('.actbar [data-act=amenu]');
  a.$('.amenu [role=menuitem]').focus();
  a.$('[data-act=move]').focus();
  assert.equal(a.$('.actbar .amenu').hidden, true);
  await a.press('.actbar [data-act=amenu]');
  a.hub.move(a.hub.incidents[0], 'resolved');
  await until(() => a.$('.actbar [data-arg=open]'), 'resolved');
  a.hub.move(a.hub.incidents[0], 'open');
  await until(() => a.$('.actbar [data-act=amenu]'), 'open again');
  assert.equal(a.$('.actbar .amenu').hidden, true);
});

test('FR_ALERT_08 U6b_7 a window is named before the mutes that end later than it', async (t) => {
  const a = await open(t, { silences: [long(30)], windows: [maintenance('Patching')] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.match(a.text('.mutes'), /^Maintenance “Patching” until .*\+1 more$/);
});

test('FR_ALERT_08 U6b_1 a warning held by quiet hours says so, but not one that was tried already', async (t) => {
  const settings = { timezone: 'Asia/Tokyo', quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00' };
  const timeline = (type) => [{ id: 'iev_2', incident_id: 'inc_disk', ts: at(evening), type, text: 'x', hot: false }];
  const a = await atIncident(t, { urgency: 'today', severity: 'warn' }, { settings, skew: evening });
  await until(() => a.text('.actbar .held') === 'Quiet hours: not sent yet, it comes with the 08:00 summary.', 'held');
  for (const type of ['notified', 'notification_failed', 'note']) {
    a.hub.details.inc_disk.timeline = timeline(type);
    a.hub.incidentChanged(a.hub.incidents[0]);
    await until(() => !a.$('.actbar .held'), type);
    a.hub.details.inc_disk.timeline = timeline('opened');
    a.hub.incidentChanged(a.hub.incidents[0]);
    await until(() => a.$('.actbar .held'), 'back');
  }
});

test('FR_AUTH_01 U6b_6 nothing about mutes is asked before the sign-in, and nothing is kept after a sign-out', async (t) => {
  const a = await open(t, { silences: [long(1)] });
  assert.ok(a.app.run('STORE.state.mutes.silences.length'));
  a.hub.signedIn = false;
  const before = a.hub.calls.length;
  await a.app.run('STORE.signedOut()');
  assert.equal(a.app.run('STORE.state.mutes'), null);
  await pause(200);
  assert.deepEqual(a.hub.calls.slice(before).filter((c) => /silences|maintenance/.test(c.key)), []);
});

test('FR_ALERT_09 U6b_3 a day and night window names its length, and a removed server is said', async (t) => {
  const run = { starts_at: at(24 * HOUR), ends_at: at(48 * HOUR) };
  const a = await maintenanceTab(t, { windows: [maintenance('day', { kind: 'weekly', weekdays: ['sun'], start_time: '03:00', duration_minutes: 1440, active_now: false, next_runs: [run], affects: { rules: '*', hosts: ['hst_gone'] } })] });
  assert.match(win(a)[0], /Every Sun from 03:00 for 24 h/);
  assert.match(win(a)[0], /on 1 deleted host/);
});

test('FR_ALERT_09 U6b_3 a once window made weekly sends the whole schedule, and one switched off says so to the hub', async (t) => {
  const soon = { starts_at: at(HOUR), ends_at: at(2 * HOUR) };
  const a = await maintenanceTab(t, { windows: [maintenance('w', { ...soon, active_now: false, next_runs: [soon] })] });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-save'), 'the form');
  await a.press('#mw-kind [data-v=weekly]');
  a.tick('#mw-days input[value=mon]');
  await a.press('#mw-save');
  await until(() => !a.$('#mw-save'), 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_w')[0].body, { kind: 'weekly', weekdays: ['mon'], start_time: '02:00', duration_minutes: 60 });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-enabled'), 'the form');
  a.tick('#mw-enabled');
  await a.press('#mw-save');
  await until(() => calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_w').length === 2, 'sent');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_w')[1].body, { enabled: false });
});

test('FR_ALERT_09 U6b_3 the Maintenance tab has its button at the top, and Edit stands where a channel has it', async (t) => {
  const a = await maintenanceTab(t, { windows: [maintenance('w')] });
  assert.equal(a.text('#top .primary'), 'New window');
  assert.equal(a.$('.a-page [data-act=newwin]'), null);
  assert.ok(a.$('.a-win > div:last-child > .u-acts > [data-act=winedit]'));
  await a.press('[data-act=atab][data-arg=rules]');
  assert.equal(a.text('#top .primary'), 'New rule');
});

test('FR_ALERT_09 U6b_3 times are written on a 24 hour clock, and a wrong one is refused under its field', async (t) => {
  const a = await maintenanceTab(t);
  await form(a);
  await a.press('#mw-range');
  assert.deepEqual(['#mw-starts-time', '#mw-start'].map((s) => [a.$(s).type, a.$(s).placeholder]), [['text', 'HH:MM'], ['text', 'HH:MM']]);
  a.type('#mw-name', 'w');
  a.type('#mw-ends-time', '25:00', 'change');
  await a.press('.cal-pop [data-done]');
  assert.match(a.text('.cal-long'), /HH:MM/);
  a.$('.cal-pop [data-time=e]').dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  await a.press('#mw-kind [data-v=weekly]');
  a.tick('#mw-days input[value=mon]');
  a.type('#mw-start', '7:5');
  await a.press('#mw-save');
  assert.match(a.text('#mw-start-err'), /HH:MM/);
  a.type('#mw-start', '930');
  await a.press('#mw-save');
  await until(() => calls(a.hub, 'POST /api/v1/maintenance-windows').length, 'sent');
  assert.equal(calls(a.hub, 'POST /api/v1/maintenance-windows')[0].body.start_time, '09:30');
});

test('FR_ALERT_09 U6b_3 a window whose servers are all gone can still be renamed, and one deleted elsewhere closes its form', async (t) => {
  const soon = { starts_at: at(HOUR), ends_at: at(2 * HOUR) };
  const a = await maintenanceTab(t, { windows: [maintenance('w', { ...soon, active_now: false, next_runs: [soon], affects: { rules: '*', hosts: ['hst_gone'] } })] });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-save'), 'the form');
  a.type('#mw-name', 'kept');
  await a.press('#mw-save');
  await until(() => !a.$('#mw-save'), 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_w')[0].body, { name: 'kept' });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-save'), 'the form');
  a.hub.windows = [];
  a.hub.routes['PATCH /api/v1/maintenance-windows/mnt_w'] = () => problem(404, 'not_found');
  a.type('#mw-name', 'again');
  await a.press('#mw-save');
  await until(() => a.toasts().includes('That window was deleted meanwhile.'), 'said');
  assert.match(a.text('.a-page'), /No maintenance window/);
});

test('FR_UI_03 U6b_3 a late word that the window is gone leaves the next dialog alone', async (t) => {
  const a = await maintenanceTab(t, { windows: [maintenance('w')] });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-save'), 'the form');
  let answer;
  a.hub.routes['PATCH /api/v1/maintenance-windows/mnt_w'] = () => new Promise((resolve) => { answer = () => resolve(problem(404, 'not_found')); });
  a.type('#mw-name', 'again');
  await a.press('#mw-save');
  await until(() => answer, 'sent');
  await a.press('#mw-cancel');
  await a.press('[data-act=newwin]');
  await until(() => a.$('#mw-save')?.textContent === 'Create window', 'the next form');
  a.type('#mw-name', 'half typed');
  answer();
  await until(() => a.toasts().includes('That window was deleted meanwhile.'), 'said');
  assert.equal(a.$('#modal-scrim:not([hidden]):not([data-leave]) #mw-name')?.value, 'half typed');
});

test('FR_UI_07 U6b_6 after a window is deleted the focus is on New window', async (t) => {
  const a = await maintenanceTab(t, { windows: [maintenance('w')] });
  await a.press('[data-act=winedit]');
  await until(() => a.$('#mw-delete'), 'the form');
  await a.press('#mw-delete');
  await a.press('#mw-delete-yes');
  await until(() => a.text('.a-page').includes('No maintenance window'), 'gone');
  await until(() => a.app.document.activeElement?.dataset.act === 'newwin', 'the focus');
});

test('FR_ALERT_10 U6b_4 two quick presses of the switch are both sent, and the last one holds', async (t) => {
  const a = await quiet(t);
  let answer;
  a.hub.routes['PATCH /api/v1/hub/settings'] = () => new Promise((resolve) => {
    answer = () => {
      delete a.hub.routes['PATCH /api/v1/hub/settings'];
      Object.assign(a.hub.settings, { quiet_enabled: true });
      resolve(new Response(JSON.stringify({ settings: a.hub.settings, warnings: [] })));
    };
  });
  await a.press('.as-q');
  await a.press('.as-q');
  answer();
  await until(() => calls(a.hub, 'PATCH /api/v1/hub/settings').length === 2, 'both');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/hub/settings')[1].body, { quiet_enabled: false });
  await until(() => a.$('.as-q').getAttribute('aria-pressed') === 'false' && a.hub.settings.quiet_enabled === false, 'off');
});

test('FR_ALERT_10 U6b_4 what the hub saved is shown even when it cannot be read back', async (t) => {
  const a = await quiet(t);
  a.hub.routes['GET /api/v1/hub/settings'] = () => problem(429, 'rate_limited');
  await a.press('.as-q');
  await until(() => a.toasts().includes('Wake me up'), 'saved');
  assert.equal(a.$('.as-q').getAttribute('aria-pressed'), 'true');
  await a.press('[data-act=qedit]');
  await until(() => a.$('#q-save'), 'the dialog');
  a.type('#q-quiet_start', '2130');
  assert.match(a.text('#q-say'), /From 21:30/);
  a.type('#q-quiet_start', '26:00');
  assert.equal(a.$('#q-save').disabled, true);
});

test('FR_HUB_05 U6b_5 the result of a test leaves with the URL it was about', async (t) => {
  const a = await beat(t, { settings: { heartbeat_url_set: true, updated_at: at(-HOUR) } });
  const tested = async () => {
    await a.press('[data-act=hbtest]');
    await until(() => a.text('.a-hb').includes('Delivered'), 'the test');
  };
  await tested();
  await a.press('[data-act=hbedit]');
  a.type('#hb-url', 'https://hc-ping.com/TESTTESTTEST');
  await a.press('#hb-save');
  await until(() => !a.$('#hb-save'), 'saved');
  assert.doesNotMatch(a.text('.a-hb'), /Delivered/);
  await tested();
  Object.assign(a.hub.settings, { updated_at: at() });
  a.hub.push('hub.status_changed', {});
  await until(() => !a.text('.a-hb').includes('Delivered'), 'changed by another admin');
});

test('FR_HUB_05 U6b_5 on the Channels tab the failure is said once, in the row and not in a banner too', async (t) => {
  const status = { heartbeat: { configured: true, last_error: 'http_4xx (404)', last_error_at: at(-60000) }, warnings: ['heartbeat_failing'] };
  const a = await open(t, { hash: '#/alerts', settings: tokyo({ heartbeat_url_set: true }), status, rules: [disk()] });
  await until(() => a.text('#sysbar').includes('heartbeat URL is not answering'), 'the banner elsewhere');
  await a.press('[data-act=atab][data-arg=channels]');
  await until(() => a.$('.a-hb'), 'the row');
  assert.equal(a.text('#sysbar'), '');
  assert.match(a.text('.a-hb'), /The last call failed/);
});

test('FR_UI_02 U6b_6 a viewer on a narrow screen is told whether quiet hours are on', async (t) => {
  const a = await quiet(t, {}, { role: 'viewer' });
  await until(() => a.$('.as-qv'), 'the value');
  assert.equal(a.text('.as-qv .as-v'), 'off');
  assert.equal(a.$('.as-qv .mu'), null);
});

test('FR_ALERT_08 U6b_2 one failed read after a good one is not shouted about', async (t) => {
  const a = await open(t, { hash: '#/alerts', rules: [disk()] });
  await until(() => a.app.run('STORE.state.mutes'), 'the first read');
  a.hub.routes['GET /api/v1/silences'] = () => problem(429, 'rate_limited');
  a.hub.changedMutes();
  await until(() => a.app.run('STORE.state.mutesFailed'), 'the failure');
  await a.press('[data-act=atab][data-arg=maintenance]');
  await until(() => a.$('.a-pagehead'), 'the tab');
  assert.match(a.text('.a-page'), /Nothing is muted/);
  assert.doesNotMatch(a.text('.apage'), /not read|Could not read/);
});

test('FR_ALERT_09 U6b_3 a long weekend across a clock change ends where the hub ends it', async (t) => {
  const starts = ['2027-03-11T05:00:00Z', '2027-03-12T05:00:00Z', '2027-03-13T05:00:00Z'];
  const runs = starts.map((s) => ({ starts_at: s, ends_at: new Date(Date.parse(s) + 24 * HOUR).toISOString() }));
  const a = await open(t, { settings: { timezone: 'America/New_York' }, skew: skewTo('2027-03-11T17:00:00Z'), windows: [maintenance('Move', { kind: 'weekly', weekdays: ['mon', 'thu', 'fri', 'sat', 'sun'], start_time: '00:00', duration_minutes: 1440, next_runs: runs })] });
  await until(() => a.$('.mutes button'), 'the line');
  assert.equal(a.text('.mutes'), 'Maintenance “Move” until Tue 00:00');
});

test('FR_HUB_05 U6b_5 the call of every minute leaves an opened list open', async (t) => {
  const held = [{ host: { id: 'hst_web-1', name: 'web-1' }, rule_name: 'CPU busy', check: null }];
  const offline = rule('offline', { name: 'Host offline', kind: 'host_offline', urgency: 'wake', params: {}, status: { ...rule('x').status, suppressed: held } });
  const a = await open(t, { hash: '#/alerts', settings: tokyo({ heartbeat_url_set: true }), status: { heartbeat: { last_ok_at: at(-120000) } }, rules: [offline] });
  await a.press('.asupp [data-act=asupp]');
  assert.equal(a.$('.asupp-list').hidden, false);
  const line = a.text('.as-hb');
  a.hub.status = { heartbeat: { last_ok_at: at() } };
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.as-hb') !== line, 'the new time');
  await pause(500);
  assert.equal(a.$('.asupp-list').hidden, false);
});

test('FR_UI_01 U6b_2 the action bar is never drawn before it is known whether the incident is muted', async (t) => {
  const hub = withIncidents(fakeHub(), [incident('disk')]);
  hub.silences = [silence('a', { incident_id: 'inc_disk' })];
  const answer = hub.fetch;
  hub.fetch = async (url, init) => {
    if (String(url).includes('/silences')) await pause(1500);
    return answer(url, init);
  };
  const app = await release(t, hub, { url: 'http://hub.test/#/incidents/inc_disk' });
  const bars = [];
  const look = () => {
    const bar = app.document.querySelector('.actbar');
    if (bar) bars.push(!!bar.querySelector('.held'));
  };
  new app.window.MutationObserver(look).observe(app.document.getElementById('view'), { childList: true, subtree: true });
  await until(() => bars.at(-1), 'the bar with the sentence');
  assert.deepEqual([...new Set(bars)], [true]);
});

test('FR_ALERT_08 U6b_1 after an Unmute the incident says at once that the problem is still there', async (t) => {
  const a = await atIncident(t, {}, { silences: [silence('a', { incident_id: 'inc_disk' })] });
  await until(() => a.text('.actbar .held').startsWith('Muted'), 'muted');
  a.hub.changedMutes = () => {};
  a.hub.details.inc_disk.timeline = [{ id: 'iev_2', incident_id: 'inc_disk', ts: at(), type: 'muted', text: 'Notifications muted', hot: false }];
  a.hub.incidentChanged(a.hub.incidents[0]);
  await pause(1300);
  await a.press('.actbar [data-act=amenu]');
  await a.press('.amenu [data-act=aunmute]');
  await until(() => a.text('.actbar .held') === 'The mute ended. The problem is still there.', 'the sentence', 4000);
});

test('FR_ALERT_08 U6b_1 the menu of an acknowledged incident promises no message either', async (t) => {
  const a = await atIncident(t, { status: 'ack', acked_at: at() });
  await a.press('.actbar [data-act=amenu]');
  assert.match(a.text('.actbar .amenu'), /It is acknowledged, so nothing is sent when this ends\./);
  assert.doesNotMatch(a.text('.actbar .amenu'), /You get one notification then/);
});

test('FR_ALERT_08 U6b_2 unmuting a rule that only logs promises no message', async (t) => {
  const a = await maintenanceTab(t, { rules: [rule('cpu', { name: 'CPU busy', urgency: 'log' })], silences: [silence('a', { rule: { id: 'rul_cpu', name: 'CPU busy' } })] });
  await a.press('.a-muted [data-act=aunmute]');
  await until(() => a.toasts().includes('Unmuted'), 'the toast');
  assert.match(a.toasts(), /^Unmuted\. This is only logged, so nothing is sent either way\./);
});

test('FR_HUB_07 NFR_01 U6b_2 a page that opens reads the mutes once, not again for the hello of its stream', async (t) => {
  const a = await atIncident(t);
  await until(() => a.$('.actbar [data-act=amenu]'), 'the page');
  await pause(500);
  assert.equal(calls(a.hub, 'GET /api/v1/silences').length, 1);
  assert.equal(calls(a.hub, 'GET /api/v1/maintenance-windows').length, 1);
});

test('FR_ALERT_08 U6b_1 on a slow network a new mute shows as soon as the hub has it', async (t) => {
  const hub = withIncidents(fakeHub(), [incident('disk')]);
  const answer = hub.fetch;
  hub.fetch = async (url, init) => {
    const reply = await answer(url, init);
    if (String(url).includes('/hub/status')) await pause(4000);
    return reply;
  };
  const app = await release(t, hub, { url: 'http://hub.test/#/incidents/inc_disk' });
  const find = (sel) => app.document.querySelector(sel);
  await until(() => find('.actbar [data-act=amenu]'), 'the incident', 20000);
  find('.actbar [data-act=amenu]').click();
  await until(() => find('.actbar .amenu [role=menuitem]'), 'the menu');
  find('.actbar .amenu [role=menuitem]').click();
  await until(() => calls(hub, 'GET /api/v1/silences').length > 1, 'the read after the mute');
  await pause(200);
  assert.match(find('.actbar .held')?.textContent ?? '', /^Muted until/);
  assert.equal(find('.actbar .amute-wrap > .btn').textContent.trim(), 'Muted');
});
