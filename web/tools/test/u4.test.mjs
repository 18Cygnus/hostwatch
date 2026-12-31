import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, check, fakeHub, host, problem } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const EVIL = '<img src=x onerror=alert(1)>';
const down = (name, more = {}) => host(name, { status: 'crit', presence: { state: 'offline', last_seen_at: at(-600000), clock_skewed: false }, latest: null, ...more });

async function open(t, { incidents = [], hosts = [host('web-1'), host('db-1')], hash = '#/incidents', details = {}, phone = false, before, ...more } = {}) {
  const hub = withIncidents(fakeHub({ hosts, ...more }), incidents);
  Object.assign(hub.details, details);
  before?.(hub);
  const app = await release(t, hub);
  app.window.Date = Date;
  if (phone) app.window.matchMedia = (query) => ({ matches: query === '(max-width: 640px)', addEventListener() {}, removeEventListener() {} });
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const press = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).click();
  };
  const type = (selector, value) => {
    const input = $(selector);
    input.value = value;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
  };
  await until(() => $('tr.row, .empty-page'), 'the overview');
  if (hash) await app.go(hash);
  const story = (title) => until(() => text('.story h1') === title, `the story of ${title}`);
  const rows = () => all('.inbox .inc').map((row) => row.querySelector('.ttl').textContent);
  const tab = (status) => text(`.ilist .tabs [data-arg=${status}] .c`);
  const badge = () => text('#side [data-arg=incidents] .badge');
  const buttons = () => all('.actbar [data-act=move]').map((b) => b.textContent);
  const calls = (key) => hub.calls.filter((c) => c.key === key);
  return { hub, app, $, all, text, press, type, story, rows, tab, badge, buttons, calls };
}

test('FR_INC_07 U4_1 the inbox, the badge and the story follow incidents as they open and recover, without a reload', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  assert.deepEqual(a.rows(), ['web-1 disk at 93%']);
  assert.equal(a.badge(), '1');
  assert.equal(a.text('#mnav .mbadge'), '1');
  assert.deepEqual([a.tab('open'), a.tab('ack'), a.tab('resolved')], ['1', '0', '0']);
  assert.match(a.text('.story .kicker'), /Critical.*Opened (\d{1,2} \w{3}( \d{4})?, )?\d\d:\d\d \S+ · 7 min ago/);
  assert.match(a.text('.story .lede'), /It was 93% when this opened/);
  assert.match(a.text('.story .facts'), /Host\s*web-1.*Address\s*10\.0\.0\.1.*Where\s*Jakarta · Acme.*Alert rule\s*Edit rule/);
  assert.match(a.text('.story .tl'), /above 90% used/);
  assert.equal(a.text('.inbox .inc .h'), 'web-1 · Jakarta');
  assert.equal(a.app.window.location.hash, '#/incidents/inc_disk');

  a.hub.open(incident('down', { title: 'db-1 stopped reporting', host: { id: 'hst_db-1', name: 'db-1' }, opened_at: at(-1000) }));
  await until(() => a.rows().length === 2 && a.badge() === '2', 'the new incident');
  assert.deepEqual(a.rows(), ['db-1 stopped reporting', 'web-1 disk at 93%']);
  assert.equal(a.text('.story h1'), 'web-1 disk at 93%', 'the story does not swap for the newer incident');
  assert.equal(a.$('.inbox [aria-current=true]').dataset.arg, 'inc_disk');

  a.hub.move(first, 'resolved', null, 'recovered');
  await until(() => a.text('.story .kicker').includes('Resolved') && a.badge() === '1' && a.tab('resolved') === '1', 'the recovery');
  assert.equal(a.text('.story h1'), 'web-1 disk at 93%');
  assert.deepEqual(a.rows(), ['db-1 stopped reporting']);
  assert.match(a.text('.actbar .who'), /Recovered: disk used came back within its limit/);
  assert.deepEqual(a.buttons(), ['Reopen']);
});

test('FR_INC_07 U4_1 an empty hub says so, then shows the first incident by itself', async (t) => {
  const a = await open(t);
  await until(() => a.$('.story .empty-card'), 'the empty story');
  assert.match(a.text('.story'), /Nothing here right now.*2 hosts are reporting/);
  assert.equal(a.text('.inbox'), 'No incidents yet. One appears here when an alert rule fires.');
  assert.equal(a.badge(), '');
  a.hub.open(incident('first', { title: 'web-1 CPU at 99%' }));
  await a.story('web-1 CPU at 99%');
  assert.equal(a.badge(), '1');
});

test('FR_INC_02 U4_2 Acknowledge keeps the incident on screen, stores the answer at once and moves the tab with it', async (t) => {
  const a = await open(t, { incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await a.story('web-1 disk at 93%');
  assert.deepEqual(a.buttons(), ['Acknowledge', 'Mark resolved']);
  for (const path of ['', '/inc_disk', '/summary']) a.hub.routes[`GET /api/v1/incidents${path}`] = () => new Promise(() => {});
  await a.press('.actbar [data-arg=ack]');
  await until(() => a.buttons().join() === 'Mark resolved', 'the answer on screen before anything is read again');
  assert.match(a.text('.story .kicker'), /Acknowledged/);
  assert.equal(a.$('.ilist .tabs [aria-pressed=true]').dataset.arg, 'ack');
  assert.equal(a.badge(), '');
  assert.equal(a.tab('open'), '0');
  assert.match(a.text('#toasts'), /Acknowledged: web-1 disk at 93%/);
  assert.deepEqual(a.calls('POST /api/v1/incidents/inc_disk/acknowledge').map((c) => c.body), [{}]);
  assert.equal(a.app.window.location.hash, '#/incidents/inc_disk');
});

test('FR_INC_02 U4_2 a second admin who loses the race is told who did it, not given an error', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  const quiet = a.hub.incidentChanged;
  a.hub.incidentChanged = () => {};
  a.hub.move(first, 'ack');
  await a.press('.actbar [data-arg=ack]');
  await until(() => a.text('#toasts').includes('Grace had already acknowledged it'), 'the explanation');
  await until(() => a.buttons().join() === 'Mark resolved', 'the state of the hub');
  await pause(650);
  a.hub.move(first, 'resolved');
  await a.press('.actbar [data-arg=resolved]');
  await until(() => a.text('#toasts').includes('Already resolved by Grace'), 'the explanation');
  await until(() => a.buttons().join() === 'Reopen', 'the state of the hub');
  assert.doesNotMatch(a.text('#toasts'), /invalid_transition|409|conflict/);
  a.hub.incidentChanged = quiet;
});

test('FR_INC_02 U4_2 two tabs agree after each action of the other', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  a.hub.move(first, 'ack');
  await until(() => a.buttons().join() === 'Mark resolved', 'acknowledged elsewhere');
  assert.match(a.text('.actbar .who'), /Acknowledged by Grace/);
  await until(() => a.badge() === '', 'the badge, which is read apart from the story');
  assert.equal(a.text('.story h1'), 'web-1 disk at 93%');
  a.hub.move(first, 'resolved');
  await until(() => a.buttons().join() === 'Reopen', 'resolved elsewhere');
  assert.match(a.text('.actbar .who'), /Resolved by Grace/);
  a.hub.move(first, 'open');
  await until(() => a.buttons().join() === 'Acknowledge,Mark resolved', 'reopened elsewhere');
  await until(() => a.badge() === '1', 'the badge');
});

test('FR_INC_02 U4_2 Mark resolved and Reopen, and a refused Reopen says why', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const other = incident('newer', { title: 'web-1 disk at 95%', opened_at: at(-60000) });
  const a = await open(t, { incidents: [first], hash: '#/incidents/inc_disk' });
  await a.story('web-1 disk at 93%');
  await a.press('.actbar [data-arg=resolved]');
  await until(() => a.buttons().join() === 'Reopen', 'resolved');
  assert.equal(a.$('.ilist .tabs [aria-pressed=true]').dataset.arg, 'resolved');
  assert.match(a.text('.actbar .who'), /Resolved by Ada Lovelace/);
  await pause(650);
  a.hub.open(other);
  a.hub.details.inc_disk.refuse = { code: 'conflict', detail: 'Another incident for the same rule and subject is active.', incident_id: 'inc_newer' };
  await a.press('.actbar [data-arg=open]');
  await until(() => a.text('#toasts').includes('Another incident for the same rule and subject is active'), 'the reason');
  await a.press('#toasts .t-act');
  await a.story('web-1 disk at 95%');
  await a.app.go('#/incidents/inc_disk');
  await a.story('web-1 disk at 93%');
  await pause(650);
  a.hub.details.inc_disk.refuse = { code: 'subject_not_evaluated', detail: 'The host is paused.' };
  await a.press('.actbar [data-arg=open]');
  await until(() => a.text('#toasts').includes('The host is paused.'), 'the reason');
  assert.deepEqual(a.buttons(), ['Reopen']);
  delete a.hub.details.inc_disk.refuse;
  await pause(650);
  await a.press('.actbar [data-arg=open]');
  await until(() => a.buttons().join() === 'Acknowledge,Mark resolved', 'reopened');
  assert.equal(a.$('.ilist .tabs [aria-pressed=true]').dataset.arg, 'open');
});

test('FR_INC_02 U4_2 a double press sends one request', async (t) => {
  const a = await open(t, { incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await a.story('web-1 disk at 93%');
  a.$('.actbar [data-arg=ack]').click();
  a.$('.actbar [data-arg=ack]')?.click();
  a.$('.actbar [data-arg=resolved]')?.click();
  await until(() => a.buttons().join() === 'Mark resolved', 'acknowledged');
  assert.equal(a.hub.calls.filter((c) => c.key.startsWith('POST /api/v1/incidents/')).length, 1);
});

const RUNBOOK = `Check what filled it.\r\n- Run \`du -sh /var/*\`\r\n\n- Rotate old logs\n- ${EVIL}\n-not a step\nThen tell the team.`;

test('FR_INC_06 FR_UI_14 U4_3 the runbook keeps its prose, code and steps, and every tick is stored and seen', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first], details: { inc_disk: { runbook: RUNBOOK } } });
  await a.story('web-1 disk at 93%');
  const block = () => a.$('.story .block');
  assert.deepEqual([...block().querySelectorAll('.step, .rb-p')].map((e) => e.textContent.replace(/^\d+/, '').trim()), ['Check what filled it.', 'Run du -sh /var/*', 'Rotate old logs', EVIL, '-not a step', 'Then tell the team.']);
  assert.equal(block().querySelector('code').textContent, 'du -sh /var/*');
  assert.equal(a.app.document.querySelector('img'), null);
  assert.match(a.text('.actbar .who'), /0 of 3 steps done/);
  await a.press('[data-act=check][data-arg="1"]');
  assert.equal(a.$('[data-act=check][data-arg="1"]').getAttribute('aria-checked'), 'true', 'ticked before the hub answers');
  await until(() => a.calls('PUT /api/v1/incidents/inc_disk/runbook/1').length === 1, 'the write');
  assert.deepEqual(a.calls('PUT /api/v1/incidents/inc_disk/runbook/1')[0].body, { checked: true });
  await until(() => a.text('.actbar .who').includes('1 of 3 steps done'), 'the count');
  a.hub.details.inc_disk.checked_steps = [0, 1];
  a.hub.incidentChanged(first);
  await until(() => a.$('[data-act=check][data-arg="0"]').getAttribute('aria-checked') === 'true', 'a tick of another admin');
  assert.match(a.text('.actbar .who'), /2 of 3 steps done/);
});

test('FR_UI_13 FR_INC_06 ARY105 a redraw waits while Space is held down on a step, so the press is not lost', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  const step = (n) => a.$(`[data-act=check][data-arg="${n}"]`), pressed = step(0);
  const key = (type) => step(0).dispatchEvent(new a.app.window.KeyboardEvent(type, { key: ' ', bubbles: true }));
  pressed.focus();
  key('keydown');
  a.hub.details.inc_disk.checked_steps = [1];
  a.hub.incidentChanged(first);
  await pause(500);
  assert.equal(step(0), pressed);
  key('keyup');
  pressed.click();
  await until(() => step(0).getAttribute('aria-checked') === 'true' && step(1).getAttribute('aria-checked') === 'true', 'both ticks');
  key('keydown');
  a.hub.details.inc_disk.checked_steps = [0];
  a.hub.incidentChanged(first);
  key('keyup');
  await until(() => step(1).getAttribute('aria-checked') === 'false', 'a redraw after a press that clicks nothing');
});

test('FR_INC_06 U4_3 two quick presses on one step end where the second left it', async (t) => {
  const a = await open(t, { incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await a.story('web-1 disk at 93%');
  a.$('[data-act=check][data-arg="0"]').click();
  await a.press('[data-act=check][data-arg="0"]');
  assert.equal(a.$('[data-act=check][data-arg="0"]').getAttribute('aria-checked'), 'false');
  await until(() => a.calls('PUT /api/v1/incidents/inc_disk/runbook/0').length === 2, 'both writes');
  await pause(300);
  assert.deepEqual(a.calls('PUT /api/v1/incidents/inc_disk/runbook/0').map((c) => c.body.checked), [true, false]);
  assert.equal(a.$('[data-act=check][data-arg="0"]').getAttribute('aria-checked'), 'false');
  assert.deepEqual(a.hub.details.inc_disk.checked_steps, []);
});

test('FR_INC_07 U4_6 a redraw between a click and the address change does not undo the click', async (t) => {
  const a = await open(t, { incidents: [incident('one', { title: 'one' }), incident('two', { title: 'two', opened_at: at(-9 * 60000) })] });
  await a.story('one');
  a.$('.inbox [data-arg=inc_two]').click();
  a.app.run('render()');
  await a.story('two');
  assert.equal(a.app.window.location.hash, '#/incidents/inc_two');
});

test('FR_INC_06 U4_3 200 steps keep their numbers, and no runbook is said plainly', async (t) => {
  const long = Array.from({ length: 200 }, (_, i) => `- step ${i}`).join('\n');
  const a = await open(t, { incidents: [incident('many', { title: 'many' }), incident('none', { title: 'none', opened_at: at(-9 * 60000) })], details: { inc_many: { runbook: long }, inc_none: { runbook: '' } } });
  await a.story('many');
  assert.equal(a.all('.story .step').length, 200);
  await a.press('[data-act=check][data-arg="199"]');
  await until(() => a.calls('PUT /api/v1/incidents/inc_many/runbook/199').length === 1, 'the last step');
  await a.press('.inbox [data-arg=inc_none]');
  await a.story('none');
  assert.match(a.text('.story .block'), /This rule has no runbook\./);
  assert.doesNotMatch(a.text('.actbar .who'), /steps/);
});

test('FR_INC_04 FR_INC_05 U4_4 an incident whose host, check and rule are gone reads whole', async (t) => {
  const gone = incident('gone', {
    title: 'shop is failing', status: 'resolved', resolve_reason: 'check_deleted', resolved_at: at(-1000), rule: { id: null, name: 'Check failing', kind: 'check_failing' },
    subject_type: 'check', host: { id: 'hst_old', name: 'old-host' }, check: { id: 'chk_1', name: 'shop' }, metric_key: 'check_latency_ms', metric_label: 'Response time (ms)', threshold: null,
  });
  const timeline = Array.from({ length: 200 }, (_, i) => ({ id: `iev_${i}`, incident_id: 'inc_gone', ts: at(-i * 60000), type: 'note', text: `event ${i}`, hot: false }));
  const a = await open(t, { incidents: [gone], hash: '#/incidents/inc_gone', details: { inc_gone: { chart: null, timeline, timeline_truncated: true } } });
  await a.story('shop is failing');
  assert.match(a.text('.story .facts'), /Host\s*old-host \(deleted\).*Check\s*shop \(deleted\).*Alert rule\s*Check failing \(deleted\)/);
  assert.doesNotMatch(a.text('.story .facts'), /Address|Where|Edit rule/);
  assert.equal(a.$('.story .chart'), null);
  assert.equal(a.all('.story .tli').length, 200);
  assert.match(a.text('.story'), /Some events between the opening and the latest ones are not shown/);
  assert.match(a.text('.actbar .who'), /Closed because the check was deleted/);
  await until(() => a.text('.inbox .inc .h') === 'shop', 'its row in the list, which is read after the story');
  assert.doesNotMatch(a.text('#view'), /undefined|null|NaN/);
});

test('FR_INC_05 L10_6 an alert of a disk that was gone for a day says why it closed', async (t) => {
  const said = '/data has not been reported for 24 hours, so this alert is closed. If it comes back full, you get a new one.';
  const disk = incident('disk', { title: 'web disk /data at 96%', status: 'resolved', resolve_reason: 'out_of_scope', resolved_at: at(-1000), lede: said });
  const a = await open(t, { incidents: [disk], hash: '#/incidents/inc_disk' });
  await a.story('web disk /data at 96%');
  assert.match(a.text('.story'), /\/data has not been reported for 24 hours/);
  assert.match(a.text('.actbar .who'), /Closed because the disk was not reported for 24 hours/);
});

test('FR_INC_05 L10_7 a disk that stopped filling is not said on screen to have recovered', async (t) => {
  const disk = incident('full', { title: 'web disk /data is filling up', status: 'resolved', resolve_reason: 'recovered', resolved_at: at(-1000),
    rule: { id: 'rul_1', name: 'Disk will fill', kind: 'disk_forecast' }, metric_key: 'disk' });
  const a = await open(t, { incidents: [disk], hash: '#/incidents/inc_full' });
  await a.story('web disk /data is filling up');
  assert.match(a.text('.actbar .who'), /Closed because the disk is no longer filling up/);
  assert.doesNotMatch(a.text('.actbar .who'), /Recovered/);
});

test('FR_INC_05 U4_4 a standalone check has no host, and a scope keeps it readable', async (t) => {
  const alone = incident('alone', { title: 'shop is failing', subject_type: 'check', host: null, check: { id: 'chk_1', name: 'shop' } });
  const a = await open(t, { incidents: [alone], hosts: [host('web-1'), host('edge-1', { group: { id: 'grp_2', name: 'Edge' } })] });
  await a.story('shop is failing');
  assert.doesNotMatch(a.text('.story .facts'), /Host/);
  assert.equal(a.text('.inbox .inc .h'), 'shop');
  await a.press('.inbox .inc');
  await pause(50);
  assert.equal(a.app.run('S.scope'), 'All');
});

test('FR_INC_05 U4_4 the chart is drawn from the hub window, with its own times and gaps', async (t) => {
  const from = Date.now() - 6 * 3600e3;
  const values = Array.from({ length: 72 }, (_, i) => (i < 60 ? 4 : i < 66 ? null : 0));
  const chart = { metric_label: 'Heartbeats per minute', note: 'Expected 4 per minute', threshold: null, breached_at: new Date(from + 66 * 300e3).toISOString(), from: new Date(from).toISOString(), to: new Date(from + 72 * 300e3).toISOString(), step_seconds: 300, buckets: values.map((_, i) => new Date(from + i * 300e3).toISOString()), values };
  const a = await open(t, { incidents: [incident('off', { title: 'web-1 stopped reporting', metric_key: 'heartbeat', threshold: null })], details: { inc_off: { chart } } });
  await a.story('web-1 stopped reporting');
  assert.match(a.text('.story .chart .row'), /Heartbeats per minute.*Expected 4 per minute/);
  assert.equal(a.all('.story .chart .xaxis span').length, 5);
  assert.equal(a.text('.story .chart .xaxis span:last-child'), 'now');
  assert.match(a.text('.story .chart .xaxis'), /\d\d:\d\d/);
  const line = a.$('.story .chart [data-m=inc-line]').getAttribute('d');
  assert.equal(line.split('M').length, 3, 'a gap splits the line');
  assert.doesNotMatch(a.$('.story .chart').innerHTML, /NaN|Infinity/);
  assert.equal(a.$('.story .chart svg').getAttribute('aria-label'), 'Heartbeats per minute');
  assert.ok(a.$('.story .chart rect'), 'the time since it broke is shaded');
  a.hub.move(a.hub.incidents[0], 'resolved', null, 'recovered');
  await until(() => a.text('.story .kicker').includes('Resolved'), 'the recovery');
  assert.equal(a.$('.story .chart rect'), null);
});

test('FR_INC_07 FR_METRIC_07 U4_5 fleet health matches Overview and its legend opens the right host', async (t) => {
  const hosts = [host('web-1'), host('warm', { status: 'warn' }), down('gone'), host('rest', { status: 'paused', paused: true })];
  const a = await open(t, { hosts, hash: '' });
  const overview = a.all('.strip .stat .v .dr').map((v) => v.textContent.trim()).slice(0, 4);
  await a.app.go('#/incidents');
  await until(() => a.$('.health'), 'the card');
  assert.equal(a.text('.health .row b'), `${overview[1]} of ${overview[0]} healthy`);
  assert.match(a.text('.health .lg'), new RegExp(`${overview[1]} healthy.*${overview[2]} warning.*${overview[3]} down`));
  await a.press('.health .lg [data-act=tohost][data-arg=hst_warm]');
  await until(() => a.app.window.location.hash === '#/overview/hst_warm', 'the warning host');
  await a.app.go('#/incidents');
  await a.press('.health .lg [data-arg=hst_gone]');
  await until(() => a.app.window.location.hash === '#/overview/hst_gone', 'the down host');
});

const fleet = (count, more = {}) => Array.from({ length: count }, (_, i) => incident(`n${String(i).padStart(4, '0')}`, { title: `incident ${i}`, opened_at: at(-(i + 1) * 60000), ...more }));

test('FR_INC_07 U4_6 older pages, new data and tabs never show an incident twice or move the selection', async (t) => {
  const a = await open(t, { incidents: fleet(130) });
  await until(() => a.rows().length === 50, 'the first page');
  assert.equal(a.tab('open'), '130');
  assert.equal(a.badge(), '130');
  await a.press('.inbox [data-arg=inc_n0030]');
  await a.story('incident 30');
  await a.press('[data-act=incmore]');
  await until(() => a.rows().length === 100, 'the second page');
  a.hub.open(incident('fresh', { title: 'fresh', opened_at: at() }));
  await until(() => a.rows()[0] === 'fresh', 'the new one on top');
  assert.equal(a.rows().length, 100);
  assert.equal(new Set(a.rows()).size, 100);
  assert.equal(a.text('.story h1'), 'incident 30');
  assert.equal(a.$('.inbox [aria-current=true]').dataset.arg, 'inc_n0030');
  await a.press('[data-act=incmore]');
  await until(() => a.rows().length === 131, 'all of them');
  assert.equal(new Set(a.rows()).size, 131);
  assert.equal(a.$('[data-act=incmore]'), null);
  await a.press('.ilist .tabs [data-arg=resolved]');
  await until(() => a.text('.inbox') === 'Nothing here. Pick another tab to see the rest.', 'the empty tab');
  await a.press('.ilist .tabs [data-arg=open]');
  await until(() => a.rows().length === 50, 'back on the first page');
});

test('FR_INC_07 U4_6 a search by title keeps what is typed while data arrives', async (t) => {
  const a = await open(t, { incidents: [...fleet(60), incident('odd', { title: 'Postgres is failing', opened_at: at(-999 * 60000) })] });
  await until(() => a.$('#iq'), 'the search');
  a.$('#iq').focus();
  a.type('#iq', 'postg');
  a.hub.open(incident('fresh', { title: 'fresh', opened_at: at() }));
  await until(() => a.badge() === '62', 'data arriving while typing');
  assert.equal(a.$('#iq').value, 'postg');
  await until(() => a.rows().join() === 'Postgres is failing', 'the match');
  assert.equal(a.app.document.activeElement.id, 'iq');
  assert.equal(a.$('#iq').value, 'postg');
  a.type('#iq', 'nothing like this');
  await until(() => a.text('.inbox') === 'No incident title matches.', 'no match');
  a.type('#iq', '');
  await until(() => a.rows().length === 50, 'the whole list');
});

test('FR_INC_07 U4_6 the sidebar scope asks the hub for its group', async (t) => {
  const edge = host('edge-1', { group: { id: 'grp_2', name: 'Edge' } });
  const a = await open(t, { hosts: [host('web-1'), edge], incidents: [incident('a', { title: 'web' }), incident('b', { title: 'edge', host: { id: 'hst_edge-1', name: 'edge-1' }, opened_at: at(-9 * 60000) })] });
  await a.story('web');
  await a.press('#side [data-act=scope][data-arg=Edge]');
  await a.story('edge');
  assert.deepEqual(a.rows(), ['edge']);
  assert.equal(a.tab('open'), '1');
  assert.equal(a.badge(), '2', 'the badge counts every scope');
  assert.ok(a.calls('GET /api/v1/incidents').some((c) => new URLSearchParams(c.search).get('group_id') === 'grp_2'));
});

test('FR_AUTH_02 U4_7 a link from a message reaches the incident after sign-in', async (t) => {
  const target = incident('late', { title: 'web-1 disk at 93%', status: 'resolved', resolve_reason: 'recovered', resolved_at: at() });
  const hub = withIncidents(fakeHub(), [target]);
  hub.signedIn = false;
  const app = await release(t, hub, { url: 'http://hub.test/#/incidents/inc_late' });
  app.window.Date = Date;
  const gate = () => app.document.getElementById('gate');
  await until(() => gate().textContent.includes('Sign in'), 'the sign-in page');
  for (const [name, value] of [['email', 'a@example.com'], ['password', 'correct horse battery']]) gate().querySelector(`[name=${name}]`).value = value;
  gate().querySelector('[type=submit]').click();
  await until(() => app.document.querySelector('.story h1')?.textContent === 'web-1 disk at 93%', 'the incident');
  assert.equal(app.window.location.hash, '#/incidents/inc_late');
  assert.match(app.window.document.title, /^web-1 disk at 93% · Incidents/);
  assert.equal(app.document.querySelector('.ilist .tabs [aria-pressed=true]').dataset.arg, 'resolved');
  assert.ok(app.document.querySelector('.split2').classList.contains('m-story'));
});

test('FR_INC_09 U4_7 a link to a removed incident explains itself', async (t) => {
  const a = await open(t, { incidents: [incident('here', { title: 'here' })], hash: '#/incidents/inc_removed' });
  await until(() => a.text('.story').includes('This incident is not here'), 'the explanation');
  assert.match(a.text('.story'), /removed after a while/);
  assert.equal(a.app.window.location.hash, '#/incidents/inc_removed');
  await a.press('.story [data-act=mincback]');
  await a.story('here');
});

test('FR_UI_02 U4_8 a viewer reads the runbook and its ticks, with nothing to change', async (t) => {
  const a = await open(t, { role: 'viewer', incidents: [incident('disk', { title: 'web-1 disk at 93%' })], details: { inc_disk: { checked_steps: [0] } } });
  await a.story('web-1 disk at 93%');
  assert.deepEqual(a.buttons(), []);
  assert.equal(a.all('.story [data-act=check], .story [data-act=move]').length, 0);
  assert.deepEqual(a.all('.story [role=checkbox]').map((s) => s.getAttribute('aria-checked')), ['true', 'false']);
  assert.match(a.text('.story .facts'), /View rule/);
  assert.match(a.text('.actbar .who'), /1 of 2 steps done/);
  a.hub.details.inc_disk.runbook = '';
  a.hub.incidentChanged(a.hub.incidents[0]);
  await until(() => a.text('.story .block').includes('no runbook'), 'the empty runbook');
  assert.equal(a.$('.actbar'), null);
});

test('FR_UI_03 U4_8 offline, nothing can be changed and it says why', async (t) => {
  const a = await open(t, { incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await a.story('web-1 disk at 93%');
  a.app.run("setDataState('offline')");
  assert.equal(a.$('.actbar [data-arg=ack]').getAttribute('aria-disabled'), 'true');
  assert.equal(a.$('[data-act=check]').getAttribute('aria-disabled'), 'true');
  a.$('.actbar [data-arg=ack]').click();
  a.$('[data-act=check]').click();
  await pause(100);
  assert.equal(a.hub.calls.filter((c) => /^(POST|PUT) \/api\/v1\/incidents/.test(c.key)).length, 0);
});

test('FR_UI_01 U4_9 the release screen has no On call or sample data, and links in from a host and the palette', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  assert.doesNotMatch(a.app.document.body.textContent, /on call|no one on call|db-primary|Dimas/i);
  assert.equal(a.$('[data-act=incmute]'), null);
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('.inc-link'), 'the banner');
  assert.match(a.text('.inc-link'), /Open incident: web-1 disk at 93%/);
  a.hub.move(first, 'ack');
  await until(() => a.text('.inc-link').includes('Acknowledged incident'), 'the acknowledged banner');
  first.host = { id: 'hst_web-1', name: 'renamed' };
  a.hub.hosts[0].name = 'renamed';
  a.hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', edited: true });
  await until(() => a.app.run('INC[0].subject') === 'renamed', 'the new name');
  a.hub.move(first, 'open');
  await until(() => a.text('.inc-link').includes('Open incident'), 'open again');
  await a.press('.inc-link');
  await a.story('web-1 disk at 93%');
  a.app.run('openCmdk()');
  assert.match(a.text('#cmdk-list'), /web-1 disk at 93%.*Open crit incident · renamed/);
  assert.doesNotMatch(a.text('#cmdk-list'), /hst_/);
});

test('FR_INC_07 U4_1 rule and host links go to their pages', async (t) => {
  const a = await open(t, { incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await a.story('web-1 disk at 93%');
  await a.press('.story .facts [data-act=incrule]');
  await until(() => a.app.window.location.hash === '#/alerts/rul_disk', 'the rule page');
  await a.app.go('#/incidents/inc_disk');
  await a.press('.story .facts [data-act=tohost]');
  await until(() => a.app.window.location.hash === '#/overview/hst_web-1', 'the host page');
});

test('FR_INC_07 U4_6 a quiet hub asks for the counts only, and a change asks for what it changed', async (t) => {
  const a = await open(t, { hash: '' });
  await pause(100);
  assert.deepEqual([...new Set(a.hub.calls.filter((c) => c.key.startsWith('GET /api/v1/incidents')).map((c) => c.key))], ['GET /api/v1/incidents/summary']);
});

test('FR_INC_07 U4_8 on a phone the list comes first and an incident opens over it', async (t) => {
  const a = await open(t, { phone: true, incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await until(() => a.rows().length === 1, 'the list');
  assert.ok(!a.$('.split2').classList.contains('m-story'));
  assert.equal(a.app.window.location.hash, '#/incidents');
  await a.press('.inbox .inc');
  await until(() => a.$('.split2').classList.contains('m-story'), 'the story');
  assert.doesNotMatch(a.text('#top'), /inc_disk/);
  assert.match(a.text('#top'), /web-1/);
  await a.press('#top [data-act=mincback]');
  await until(() => !a.$('.split2').classList.contains('m-story'), 'the list again');
});

test('FR_INC_07 U4_6 the All scope is not a group that happens to be named All', async (t) => {
  const odd = host('web-1', { group: { id: 'grp_2', name: 'All' } }), edge = host('edge-1', { group: { id: 'grp_3', name: 'Edge' } });
  const inOtherGroup = incident('check', { title: 'shop is failing', subject_type: 'check', check: { id: 'chk_1', name: 'shop' }, host: { id: 'hst_edge-1', name: 'edge-1' } });
  const a = await open(t, { hosts: [odd, edge], incidents: [inOtherGroup, incident('web', { title: 'web', opened_at: at(-9 * 60000) })] });
  await until(() => a.rows().length === 2, 'both groups');
  assert.ok(a.calls('GET /api/v1/incidents').every((c) => !new URLSearchParams(c.search).has('group_id')));
});

test('FR_AUTH_02 U4_7 a link to an incident outside the scope widens it', async (t) => {
  const edge = host('edge-1', { group: { id: 'grp_2', name: 'Edge' } });
  const a = await open(t, { hosts: [host('web-1'), edge], incidents: [incident('web', { title: 'web' })] });
  await a.story('web');
  await a.press('#side [data-act=scope][data-arg=Edge]');
  await until(() => a.text('.inbox') === 'No incidents in Edge. Choose All hosts to see the rest.', 'the empty scope');
  await a.app.go('#/incidents/inc_web');
  await a.story('web');
  await until(() => a.app.run('S.scope') === 'All', 'the wider scope');
});

test('FR_INC_07 U4_6 more than one page of the hub is read in turns, and the badge counts past 200', async (t) => {
  const a = await open(t, { incidents: fleet(230) });
  await until(() => a.rows().length === 50, 'the first page');
  assert.equal(a.badge(), '230');
  for (const count of [100, 150, 200, 230]) {
    await a.press('[data-act=incmore]');
    await until(() => a.rows().length === count, `${count} rows`);
  }
  assert.equal(new Set(a.rows()).size, 230);
});

test('FR_INC_07 U4_6 a row of the scoped list keeps the scope, whatever group its host is in', async (t) => {
  const edge = host('edge-1', { group: { id: 'grp_2', name: 'Edge' } });
  const shop = incident('shop', { title: 'shop is failing', group_id: 'grp_2', subject_type: 'check', check: { id: 'chk_1', name: 'shop' } });
  const a = await open(t, { hosts: [host('web-1'), edge], incidents: [shop], hash: '' });
  await a.press('#side [data-act=scope][data-arg=Edge]');
  await a.app.go('#/incidents');
  await a.story('shop is failing');
  await a.press('.inbox .inc');
  await until(() => a.$('.split2.m-story'), 'the click');
  a.hub.incidentChanged(shop);
  await pause(400);
  assert.equal(a.app.run('S.scope'), 'Edge');
});

test('FR_UI_03 U4_6 a story the hub cannot read again says it is not up to date', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  a.hub.routes['GET /api/v1/incidents/inc_disk'] = () => problem(500, 'internal');
  a.hub.incidentChanged(first);
  await until(() => a.text('#view').includes('Not up to date'), 'the notice');
  assert.equal(a.all('#view .u-none').length, 1);
  assert.equal(a.text('.story h1'), 'web-1 disk at 93%');
});

test('FR_AUTH_02 U4_8 a lost session forgets the incidents it had read', async (t) => {
  const a = await open(t, { incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await a.story('web-1 disk at 93%');
  a.hub.signedIn = false;
  a.hub.push('bye', {});
  await until(() => a.app.document.getElementById('gate').textContent.includes('Sign in'), 'the sign-in page');
  assert.equal(a.app.run('HUB_INC'), null);
  assert.equal(a.app.run('INC.length'), 0);
});

test('FR_INC_07 U4_6 coming back to an incident that changed meanwhile puts the tab where it is now', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  await a.app.go('#/overview');
  await pause(300);
  a.hub.move(first, 'ack');
  await until(() => a.app.run('INC[0].status') === 'ack', 'the news');
  await pause(300);
  let release_;
  a.hub.routes['GET /api/v1/incidents/inc_disk'] = () => new Promise((resolve) => { release_ = resolve; });
  await a.app.go('#/incidents/inc_disk');
  await until(() => release_, 'the read on return');
  a.app.run('paintStore()');
  delete a.hub.routes['GET /api/v1/incidents/inc_disk'];
  release_(new Response(JSON.stringify({ incident: first, runbook: '', runbook_steps: [], checked_steps: [], timeline: [], timeline_truncated: false, suppressed: [], chart: null })));
  await until(() => a.buttons().join() === 'Mark resolved', 'the fresh story');
  await until(() => a.$('.ilist .tabs [aria-pressed=true]').dataset.arg === 'ack', 'its tab');
});

test('FR_INC_07 U4_6 a change made elsewhere never moves the tab under a row that was clicked', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first] });
  await a.story('web-1 disk at 93%');
  await a.press('.inbox .inc');
  await until(() => a.$('.split2.m-story'), 'the click');
  a.hub.move(first, 'ack');
  await until(() => a.buttons().join() === 'Mark resolved', 'acknowledged elsewhere');
  assert.equal(a.$('.ilist .tabs [aria-pressed=true]').dataset.arg, 'open');
});

test('FR_UI_03 U4_6 the phone list says when it is not up to date, and a redraw does not move the story', async (t) => {
  const a = await open(t, { phone: true, incidents: [incident('disk', { title: 'web-1 disk at 93%' })] });
  await until(() => a.rows().length === 1, 'the list');
  a.hub.routes['GET /api/v1/incidents'] = () => problem(500, 'internal');
  a.hub.incidentChanged(a.hub.incidents[0], 'opened');
  await until(() => a.text('.ilist').includes('Not up to date'), 'the notice in the list');
  delete a.hub.routes['GET /api/v1/incidents'];
  const view = a.$('#view');
  view.scrollTop = 80;
  await a.press('.inbox .inc');
  await until(() => a.$('.split2.m-story') && view.scrollTop === 0, 'the top of the story');
  await a.story('web-1 disk at 93%');
  view.scrollTop = 120;
  a.app.run('route()');
  await pause(50);
  assert.equal(view.scrollTop, 120);
  a.hub.routes['GET /api/v1/incidents/inc_disk'] = () => problem(500, 'internal');
  a.hub.incidentChanged(a.hub.incidents[0]);
  await until(() => a.text('.story').includes('Not up to date'), 'the notice over the story');
  await a.press('#top [data-act=mincback]');
  await until(() => !a.$('.split2.m-story') && view.scrollTop === 80, 'the list where it was left');
});

test('FR_INC_02 U4_2 an answer for one incident leaves the next one free and does not take the focus', async (t) => {
  const first = incident('one'), second = incident('two', { opened_at: at(-900000) });
  const a = await open(t, { incidents: [first, second] });
  await a.story('one title');
  let answer;
  a.hub.routes['POST /api/v1/incidents/inc_one/acknowledge'] = () => new Promise((resolve) => { answer = resolve; });
  await a.press('.actbar [data-arg=ack]');
  await a.press('.inbox [data-arg=inc_two]');
  await a.story('two title');
  a.$('.inbox [data-arg=inc_two]').focus();
  a.hub.move(first, 'ack', a.hub.people.me);
  answer(new Response(JSON.stringify(first)));
  await until(() => a.text('#toasts').includes('Acknowledged: one title'), 'the answer');
  await pause(800);
  assert.equal(a.app.document.activeElement.dataset.arg, 'inc_two');
});

test('FR_INC_02 U4_2 while one incident waits for its answer, another can be acted on', async (t) => {
  const first = incident('one'), second = incident('two', { opened_at: at(-900000) });
  const a = await open(t, { incidents: [first, second] });
  await a.story('one title');
  a.hub.routes['POST /api/v1/incidents/inc_one/acknowledge'] = () => new Promise(() => {});
  await a.press('.actbar [data-arg=ack]');
  await a.press('.inbox [data-arg=inc_two]');
  await a.story('two title');
  assert.equal(a.$('.actbar [data-arg=ack]').getAttribute('aria-disabled'), null);
  await a.press('.actbar [data-arg=ack]');
  await until(() => a.calls('POST /api/v1/incidents/inc_two/acknowledge').length === 1, 'the second incident');
});

test('FR_INC_02 U4_2 a press that lands just after the answer does not press the button that took its place', async (t) => {
  const a = await open(t, { incidents: [incident('disk')] });
  await a.story('disk title');
  a.$('.actbar [data-arg=ack]').focus();
  await a.press('.actbar [data-arg=ack]');
  await until(() => a.buttons().join() === 'Mark resolved', 'acknowledged');
  a.$('.actbar [data-act=move]').click();
  const again = new a.app.window.KeyboardEvent('keydown', { key: 'Enter', repeat: true, bubbles: true, cancelable: true });
  a.$('.actbar [data-act=move]').dispatchEvent(again);
  assert.ok(again.defaultPrevented);
  await pause(300);
  assert.equal(a.calls('POST /api/v1/incidents/inc_disk/resolve').length, 0);
  await until(() => a.app.document.activeElement.dataset.arg === 'resolved', 'the focus on the next step');
  assert.deepEqual(a.buttons(), ['Mark resolved']);
  await a.press('.actbar [data-arg=resolved]');
  await until(() => a.buttons().join() === 'Reopen', 'a press of its own');
});

test('FR_INC_02 U4_2 Acknowledge is the main button until the incident is acknowledged, then Mark resolved', async (t) => {
  const a = await open(t, { incidents: [incident('disk')] });
  await a.story('disk title');
  const styles = () => a.all('.actbar [data-act=move]').map((b) => `${b.textContent}:${b.classList.contains('pri-btn') ? 'main' : b.classList.contains('sec-btn') ? 'second' : '?'}`);
  assert.deepEqual(styles(), ['Acknowledge:main', 'Mark resolved:second']);
  await a.press('.actbar [data-arg=ack]');
  await until(() => a.buttons().join() === 'Mark resolved', 'acknowledged');
  assert.deepEqual(styles(), ['Mark resolved:main']);
});

test('FR_UI_03 U4_2 a read that began before an action never brings the old state back', async (t) => {
  const first = incident('disk');
  const a = await open(t, { incidents: [first] });
  await a.story('disk title');
  a.hub.move(first, 'resolved');
  await until(() => a.buttons().join() === 'Reopen' && a.badge() === '', 'resolved elsewhere');
  await pause(400);
  const slow = (path, body) => {
    a.hub.routes[`GET /api/v1/incidents${path}`] = async () => {
      await pause(500);
      delete a.hub.routes[`GET /api/v1/incidents${path}`];
      return new Response(body);
    };
  };
  slow('/summary', JSON.stringify({ open: 0, ack: 0, resolved: 1 }));
  slow('/inc_disk', JSON.stringify({ incident: { ...first }, runbook: '', runbook_steps: [], checked_steps: [], timeline: [], timeline_truncated: false, suppressed: [], chart: null }));
  a.hub.incidentChanged(first, 'resolved');
  await pause(300);
  await a.press('.actbar [data-arg=open]');
  await until(() => a.badge() === '1' && a.buttons()[0] === 'Acknowledge', 'the answer');
  for (const end = Date.now() + 1200; Date.now() < end; await pause(10)) assert.deepEqual([a.badge(), a.buttons()[0]], ['1', 'Acknowledge']);
});

test('FR_INC_03 U4_1 an age counts from the last change of state, rounded down', async (t) => {
  const day = 86400000;
  const a = await open(t, { incidents: [incident('again', { opened_at: at(-90 * day), reopened_at: at(-5 * 60000), reopened_count: 1 }), incident('half', { opened_at: at(-100 * 60000) }), incident('over', { status: 'resolved', opened_at: at(-3 * day), resolved_at: at(-4 * 60000), resolve_reason: 'recovered' })], hash: '#/incidents/inc_again' });
  await a.story('again title');
  assert.deepEqual(a.all('.inbox [data-inc-ago]').map((x) => x.textContent), ['1 h ago', '5 min ago']);
  assert.match(a.text('.story .kicker'), /Reopened .* · 5 min ago/);
  await a.press('.ilist .tabs [data-arg=resolved]');
  await a.story('over title');
  assert.equal(a.text('.inbox [data-inc-opened]'), '3 d ago');
  assert.match(a.text('.story .kicker'), /Resolved .* · 4 min ago/);
  assert.doesNotMatch(a.all('.story .kicker > span').find((s) => s.textContent.startsWith('Opened')).textContent, /ago/);
});

test('FR_INC_05 U4_4 one reading is not drawn as an empty chart', async (t) => {
  const from = Date.now() - 6 * 3600e3;
  const values = Array.from({ length: 72 }, (_, i) => (i === 71 ? 12 : null));
  const chart = { metric_label: 'Response time (ms)', note: null, threshold: null, breached_at: new Date().toISOString(), from: new Date(from).toISOString(), to: at(), step_seconds: 300, buckets: values.map((_, i) => new Date(from + i * 300e3).toISOString()), values };
  const a = await open(t, { incidents: [incident('one')], details: { inc_one: { chart } } });
  await a.story('one title');
  assert.match(a.text('.story .chart'), /Response time \(ms\).*Too few results yet to draw a line\./);
  assert.equal(a.$('.story .chart svg'), null);
});

test('FR_UI_03 U4_3 a tick or a sent message reads the open story only, an acknowledgement only the incidents', async (t) => {
  const first = incident('disk');
  const a = await open(t, { incidents: [first, incident('two')], hash: '#/incidents/inc_disk' });
  await a.story('disk title');
  await pause(600);
  const since = async (change) => {
    const before = a.hub.calls.length;
    change();
    await pause(600);
    return a.hub.calls.slice(before).map((c) => c.key.replace('GET /api/v1/', '')).sort();
  };
  assert.deepEqual(await since(() => { a.hub.incidentChanged(first); a.hub.incidentChanged(a.hub.incidents[1]); }), ['incidents/inc_disk']);
  assert.deepEqual(await since(() => a.hub.move(a.hub.incidents[1], 'ack')), ['incidents', 'incidents', 'incidents/summary']);
});

test('FR_INC_07 U4_7 a story that cannot be read leaves the list on screen', async (t) => {
  const a = await open(t, { incidents: [incident('one'), incident('two')], hash: '', before: (hub) => { hub.routes['GET /api/v1/incidents/inc_one'] = () => problem(500, 'internal'); } });
  await a.app.go('#/incidents/inc_one');
  await until(() => a.text('.story').includes('Trying again'), 'the reason');
  assert.equal(a.rows().length, 2);
  assert.equal(a.tab('open'), '2');
});

test('FR_UI_13 U4_8 the list follows the selection when it moves, and only then', async (t) => {
  const a = await open(t, { incidents: fleet(30) });
  await until(() => a.rows().length === 30, 'the list');
  const scrolled = [];
  a.app.window.Element.prototype.scrollIntoView = function () { if (this.classList.contains('inc')) scrolled.push(this.dataset.arg); };
  a.app.document.body.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
  await a.story('incident 1');
  assert.deepEqual(scrolled, ['inc_n0001']);
  a.hub.open(incident('fresh', { title: 'fresh', opened_at: at() }));
  await until(() => a.rows()[0] === 'fresh', 'new data');
  assert.deepEqual(scrolled, ['inc_n0001']);
});

test('FR_INC_08 U4_4 the check of an incident opens, whatever the tab of the Uptime page was', async (t) => {
  const failing = incident('api', { title: 'api is failing', subject_type: 'check', host: null, check: { id: 'chk_api', name: 'api' } });
  const a = await open(t, { incidents: [failing], before: (hub) => { hub.checks = [check('shop'), check('api')]; } });
  await a.story('api is failing');
  a.app.run("Object.assign(S, {scope: 'All', utab: 'failing', utype: 'TCP'})");
  await a.press('.story .facts [data-arg=chk_api]');
  await until(() => a.text('.udet h2') === 'api', 'the check');
  assert.equal(a.app.window.location.hash, '#/uptime/chk_api');
});

test('FR_INC_09 U4_7 a wrong address that the API answers is explained, not an error', async (t) => {
  const a = await open(t, { incidents: [incident('one')] });
  await a.story('one title');
  await a.app.go('#/incidents/summary');
  await until(() => a.text('.story').includes('This incident is not here'), 'the explanation');
  assert.equal(a.rows().length, 1);
});

test('FR_INC_07 U4_6 a scope whose last host is deleted falls back to All', async (t) => {
  const edge = host('edge-1', { group: { id: 'grp_2', name: 'Edge' } });
  const a = await open(t, { hosts: [host('web-1'), edge], incidents: [incident('a', { title: 'web' }), incident('b', { title: 'edge', host: { id: 'hst_edge-1', name: 'edge-1' } })] });
  await a.press('#side [data-act=scope][data-arg=Edge]');
  await a.story('edge');
  a.hub.hosts = a.hub.hosts.filter((h) => h.id !== 'hst_edge-1');
  a.hub.push('host.deleted', { host_id: 'hst_edge-1' });
  await until(() => a.app.run('S.scope') === 'All', 'the whole fleet');
  await until(() => a.rows().length === 2, 'its incidents');
  assert.equal(a.tab('open'), '2');
});

test('FR_INC_07 U4_6 a search that finds nothing says so in the story too', async (t) => {
  const a = await open(t, { incidents: fleet(60) });
  await until(() => a.$('#iq'), 'the search');
  a.type('#iq', 'nothing like this');
  await until(() => a.text('.inbox') === 'No incident title matches.', 'no match');
  await a.press('.ilist .tabs [data-arg=resolved]');
  await until(() => a.$('.story .empty-card'), 'the empty story');
  assert.match(a.text('.story h2'), /No incident title matches/);
});

test('FR_INC_05 U4_4 the chart of an incident from days ago names the day it starts on', async (t) => {
  const from = Date.now() - 3 * 86400000;
  const values = Array.from({ length: 72 }, () => 4);
  const chart = { metric_label: 'CPU %', note: null, threshold: 85, breached_at: new Date(from + 3 * 3600e3).toISOString(), from: new Date(from).toISOString(), to: new Date(from + 72 * 300e3).toISOString(), step_seconds: 300, buckets: values.map((_, i) => new Date(from + i * 300e3).toISOString()), values };
  const a = await open(t, { incidents: [incident('old', { metric_key: 'cpu' })], details: { inc_old: { chart } } });
  await a.story('old title');
  const inHubZone = (at, parts) => new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Tokyo', ...parts }).format(at);
  const year = (at) => inHubZone(at, { year: 'numeric' });
  const day = inHubZone(from, { day: 'numeric', month: 'short', ...(year(from) === year(Date.now()) ? {} : { year: 'numeric' }) });
  const ticks = a.all('.story .chart .xaxis span').map((s) => s.textContent);
  assert.match(ticks[0], new RegExp(`^${day}, \\d\\d:\\d\\d$`));
  assert.match(ticks[4], /^\d\d:\d\d$/);
});

test('FR_AUTH_02 U4_7 a link left before it loaded moves nothing later', async (t) => {
  const a = await open(t, { incidents: [incident('here'), incident('far', { status: 'resolved', resolve_reason: 'manual', resolved_at: at() })] });
  await a.story('here title');
  a.hub.routes['GET /api/v1/incidents/inc_far'] = () => new Promise(() => {});
  await a.app.go('#/incidents/inc_far');
  await until(() => a.rows().length === 1, 'the open list');
  await a.press('.inbox [data-arg=inc_here]');
  await a.story('here title');
  await until(() => a.app.run('INB.follow') === null, 'the link forgotten');
});

test('FR_UI_01 U4_8 the top bar of a phone uses monospace for a host name only', async (t) => {
  const shop = incident('shop', { subject_type: 'check', host: null, check: { id: 'chk_1', name: 'shop' }, title: 'shop is failing', opened_at: at(-9 * 60000) });
  const a = await open(t, { phone: true, incidents: [incident('disk'), shop] });
  await until(() => a.rows().length === 2, 'the list');
  await a.press('.inbox [data-arg=inc_disk]');
  await until(() => a.text('#top .crumb').includes('web-1'), 'the host');
  assert.equal(a.$('#top .crumb .mono')?.textContent, 'web-1');
  await a.press('#top [data-act=mincback]');
  await a.press('.inbox [data-arg=inc_shop]');
  await until(() => a.text('#top .crumb').includes('shop'), 'the check');
  assert.equal(a.$('#top .crumb .mono'), null);
});

test('FR_UI_03 U4_6 the counts and the open list are read once for the badge and the screen', async (t) => {
  const a = await open(t, { incidents: [incident('disk')] });
  await a.story('disk title');
  await pause(600);
  const before = a.hub.calls.length;
  a.hub.open(incident('fresh', { title: 'fresh', opened_at: at() }));
  await until(() => a.rows().join() === 'fresh,disk title', 'the new one');
  await pause(400);
  assert.deepEqual(a.hub.calls.slice(before).map((c) => c.key.replace('GET /api/v1/', '')).filter((key) => key.startsWith('incidents')).sort(), ['incidents', 'incidents/summary']);
});

test('FR_UI_13 U4_6 a new incident does not push the rows under the finger down', async (t) => {
  const a = await open(t, { incidents: fleet(30) });
  await until(() => a.rows().length === 30, 'the list');
  const ilist = () => a.$('.ilist');
  a.app.window.Element.prototype.getBoundingClientRect = function () {
    const rows = [...a.app.document.querySelectorAll('.inbox .inc')], n = rows.indexOf(this);
    const top = n < 0 ? 0 : n * 100 - ilist().scrollTop;
    return { top, bottom: top + (n < 0 ? 600 : 100), left: 0, right: 300, width: 300, height: n < 0 ? 600 : 100 };
  };
  ilist().scrollTop = 1000;
  a.hub.open(incident('fresh', { title: 'fresh', opened_at: at() }));
  await until(() => a.rows()[0] === 'fresh', 'the new one');
  assert.equal(ilist().scrollTop, 1100);
  ilist().scrollTop = 0;
  a.hub.open(incident('newer', { title: 'newer', opened_at: at(1000) }));
  await until(() => a.rows()[0] === 'newer', 'the newest');
  assert.equal(ilist().scrollTop, 0, 'at the top the new one comes into view');
});

test('FR_INC_07 U4_6 coming back through the menu after the incident resolved puts its tab and row on screen', async (t) => {
  const first = incident('disk');
  const a = await open(t, { incidents: [first] });
  await a.story('disk title');
  await a.press('.inbox .inc');
  await a.press('#side [data-arg=overview]');
  await until(() => a.$('tr.row'), 'the overview');
  a.hub.move(first, 'resolved', null, 'recovered');
  await until(() => a.badge() === '', 'the news');
  await pause(300);
  await a.press('#side [data-arg=incidents]');
  await until(() => a.$('.ilist .tabs [aria-pressed=true]')?.dataset.arg === 'resolved', 'its tab');
  await until(() => a.rows().join() === 'disk title', 'its row');
  assert.equal(a.text('.story h1'), 'disk title');
});

test('FR_INC_05 U4_4 every time on the screen is the hub zone, not the browser one', async (t) => {
  const zone = 'Pacific/Chatham';
  const opened = Date.now() - 7 * 60000;
  const from = opened - 5 * 3600e3;
  const values = Array.from({ length: 72 }, () => 4);
  const chart = { metric_label: 'CPU %', note: null, threshold: 85, breached_at: new Date(opened).toISOString(), from: new Date(from).toISOString(), to: new Date(from + 72 * 300e3).toISOString(), step_seconds: 300, buckets: values.map((_, i) => new Date(from + i * 300e3).toISOString()), values };
  const first = incident('disk', { metric_key: 'cpu', opened_at: new Date(opened).toISOString() });
  const a = await open(t, { incidents: [first], details: { inc_disk: { chart } }, settings: { timezone: zone } });
  await a.story('disk title');
  const clock = (at) => new Intl.DateTimeFormat('en-GB', { timeZone: zone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(at);
  assert.ok(a.text('.story .kicker').includes(clock(opened)), a.text('.story .kicker'));
  assert.ok(a.text('.story .tl time').includes(clock(opened)), a.text('.story .tl time'));
  assert.equal(a.text('.story .chart .xaxis span:nth-child(2)'), clock(from + (71 * 300e3) / 4));
});

test('FR_INC_07 U4_2 the badge follows the answer of an action at once', async (t) => {
  const a = await open(t, { incidents: [incident('disk'), incident('two')], hash: '#/incidents/inc_disk' });
  await a.story('disk title');
  assert.equal(a.badge(), '2');
  for (const path of ['', '/inc_disk', '/summary']) a.hub.routes[`GET /api/v1/incidents${path}`] = () => new Promise(() => {});
  await a.press('.actbar [data-arg=ack]');
  await until(() => a.buttons().join() === 'Mark resolved', 'the answer');
  assert.equal(a.badge(), '1');
  assert.equal(a.tab('ack'), '1');
});

test('FR_INC_06 U4_3 a command in a step is copied by a tap, and the step stays unticked', async (t) => {
  for (const role of ['admin', 'viewer']) {
    const a = await open(t, { role, incidents: [incident('disk')] });
    await a.story('disk title');
    const copied = [];
    a.app.window.document.execCommand = () => copied.push(a.app.window.getSelection().toString()) > 0;
    const command = a.$('.story .step .cmd');
    assert.deepEqual([command.getAttribute('role'), command.tabIndex], ['button', 0]);
    assert.equal(command.textContent, 'df -h');
    assert.equal(a.$('.story .step [role=checkbox] .cmd'), null, 'the command is not inside the tick');
    command.click();
    await until(() => a.text('#toasts').includes('Copied: df -h'), 'the feedback');
    assert.deepEqual(copied, ['df -h']);
    await pause(100);
    assert.equal(a.calls('PUT /api/v1/incidents/inc_disk/runbook/0').length, 0);
    assert.equal(a.$('.story .step [role=checkbox]').getAttribute('aria-checked'), 'false');
  }
});

test('FR_INC_02 U4_2 buttons that another admin moved are dimmed for 600 ms, so a press aimed at the old one does nothing', async (t) => {
  const first = incident('disk', { title: 'web-1 disk at 93%' });
  const a = await open(t, { incidents: [first], phone: true, hash: '#/incidents/inc_disk' });
  await a.story('web-1 disk at 93%');
  a.hub.move(first, 'ack');
  await until(() => a.buttons().join() === 'Mark resolved', 'the change of the other admin');
  await a.press('.actbar [data-arg=resolved]');
  await pause(100);
  assert.deepEqual(a.calls('POST /api/v1/incidents/inc_disk/resolve'), []);
  await until(() => !a.$('.actbar [data-arg=resolved]').hasAttribute('aria-disabled'), 'the button is live again');
  await a.press('.actbar [data-arg=resolved]');
  await until(() => a.buttons().join() === 'Reopen', 'a press on purpose still resolves');
});

const certificate = (more) => incident('cert', { check: { id: 'chk_1', name: 'shop' }, host: { id: 'hst_web-1', name: 'web-1' }, title: 'shop certificate expires 5 Jan', ...more });
const renewed = 'shop certificate expires 9 Jan';

for (const status of ['open', 'ack']) {
  test(`FR_INC_07 U4_1 a new certificate title reaches the list as well as the story, ${status}`, async (t) => {
    const cert = certificate({ status, acked_at: status === 'ack' ? at() : null });
    const a = await open(t, { incidents: [cert], hash: '#/incidents/inc_cert' });
    await until(() => a.text('.story h1') === cert.title && a.rows()[0] === cert.title, 'the certificate incident');
    cert.title = renewed;
    a.hub.incidentChanged(cert);
    await until(() => a.text('.story h1') === renewed, 'the story');
    await until(() => a.rows()[0] === renewed, 'the list', 3000);
  });
}

test('FR_INC_07 U4_1 a new certificate title reaches the list also when the list answers after the story', async (t) => {
  const cert = certificate();
  let late = 0;
  const slowList = (hub) => {
    const answer = hub.fetch;
    hub.fetch = async (url, init) => {
      if (new URL(url, 'http://hub.test').pathname === '/api/v1/incidents') await pause(late);
      return answer(url, init);
    };
  };
  const a = await open(t, { incidents: [cert], hash: '#/incidents/inc_cert', before: slowList });
  await until(() => a.text('.story h1') === cert.title && a.rows()[0] === cert.title, 'the certificate incident');
  late = 600;
  cert.title = renewed;
  a.hub.incidentChanged(cert);
  await until(() => a.text('.story h1') === renewed, 'the story');
  assert.notEqual(a.rows()[0], renewed, 'the list has not answered yet');
  await until(() => a.rows()[0] === renewed, 'the list', 3000);
});

test('FR_INC_07 U4_1 a new certificate title reaches the host page', async (t) => {
  const cert = certificate();
  const a = await open(t, { incidents: [cert], hash: '#/overview/hst_web-1' });
  await until(() => a.text('.inc-link').includes(cert.title), 'the link to the incident');
  cert.title = renewed;
  a.hub.incidentChanged(cert);
  await until(() => a.text('.inc-link').includes(renewed), 'the new title', 3000);
});

test('FR_INC_07 U4_6 an update of an incident without a check does not read the list again', async (t) => {
  const disk = incident('disk', { status: 'ack', acked_at: at() });
  const a = await open(t, { incidents: [disk], hash: '#/incidents/inc_disk' });
  await a.story(disk.title);
  await pause(1500);
  a.hub.calls.length = 0;
  a.hub.incidentChanged(disk);
  await until(() => a.calls('GET /api/v1/incidents/{id}').length || a.hub.calls.some((c) => c.key.startsWith('GET /api/v1/incidents/')), 'the story read again');
  await pause(1500);
  assert.equal(a.calls('GET /api/v1/incidents').length, 0);
});
