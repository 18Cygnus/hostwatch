import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, fakeHub, host, rule } from './fakehub.mjs';
import { withIncidents } from './fakeincidents.mjs';

const GB = 2 ** 30;
const disk = (mount, pct, more = {}) => ({ mount, total_bytes: 100 * GB, used_bytes: pct * GB, used_pct: pct, full_in_seconds: null, ...more });
const DISKS = () => [disk('/', 48), disk('/backup', 96), disk('/run/media/ada/WIN', 99, { file_manager: true })];
const nas = (more = {}) => host('nas', { latest: { ...host('x').latest, sampled_at: at(), disk_used_pct: 96, disk_used_bytes: 96 * GB, disk_total_bytes: 100 * GB, disk_worst_mount: '/backup', disks: DISKS() }, ...more });

async function open(t, { role = 'admin', hosts = [nas()], hash = '#/overview/hst_nas', incidents = [] } = {}) {
  const hub = withIncidents(fakeHub({ hosts, role }), incidents);
  hub.rules = [rule('disk', { name: 'Disk almost full' })];
  const app = await release(t, hub, { url: `http://hub.test/${hash}` });
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const pop = () => $('.dkm:not([hidden])');
  const switches = () => [...app.document.querySelectorAll('.dkm .sw-r')];
  const row = (mount) => switches().find((r) => r.dataset.mount === mount);
  const toasts = () => $('#toasts').textContent;
  const box = (mount) => [...app.document.querySelectorAll('.dk-box')].find((b) => b.dataset.arg === mount);
  const sent = () => hub.calls.filter((c) => c.key.endsWith('/disk-alerts'));
  const key = (name) => app.document.activeElement.dispatchEvent(new app.window.KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true }));
  return { hub, app, $, pop, switches, row, toasts, box, sent, key };
}

test('FR_ALERT_16 ARY125 the bell lists the disks, switches one off with an undo, and the disk loses its amber', async (t) => {
  const a = await open(t);
  await until(() => a.$('[data-act=diskbell]'), 'the bell');
  assert.equal(a.$('.dk-other').textContent, '/backup96%');
  a.$('[data-act=diskbell]').click();
  await until(() => a.pop(), 'the list');
  assert.deepEqual(a.switches().map((r) => r.querySelector('b').textContent), ['/', '/backup', 'WIN']);
  assert.equal(a.row('/run/media/ada/WIN').getAttribute('role'), null);
  assert.equal(a.row('/run/media/ada/WIN').querySelector('a').textContent, 'Get alerts');
  assert.equal(a.pop().querySelector('p').textContent, 'Off: no disk rule watches that disk. The others stay watched.');
  assert.equal(a.app.document.activeElement, a.row('/'));
  a.key('ArrowDown');
  assert.equal(a.app.document.activeElement, a.row('/backup'));
  a.row('/backup').click();
  await until(() => /Alerts off for \/backup\./.test(a.toasts()), 'the toast');
  assert.equal(a.row('/backup').getAttribute('aria-checked'), 'false');
  assert.equal(a.$('.dk-other'), null);
  assert.ok(a.box('/backup').querySelector('svg') && !a.box('/backup').querySelector('.warn'));
  assert.match(a.box('/backup').getAttribute('aria-label'), /alerts off$/);
  assert.equal(a.hub.hosts[0].alerts_off_mounts.join(), '/backup');
  a.$('#toasts .t-act').click();
  await until(() => /Alerts on for \/backup\. It is 96% full, so a new alert will open\./.test(a.toasts()), 'the undo');
  assert.equal(a.sent().length, 2);
  assert.equal(a.hub.hosts[0].alerts_off_mounts, undefined);
  await until(() => a.row('/backup').getAttribute('aria-checked') === 'true', 'the switch back on');
  a.key('Escape');
  assert.equal(a.pop(), null);
  assert.equal(a.app.document.activeElement, a.$('[data-act=diskbell]'));
  assert.equal(a.app.window.location.hash, '#/overview/hst_nas');
});

test('FR_ALERT_16 ARY125 switching off a disk with an open alert says the alert is closed and takes its line away', async (t) => {
  const incident = { id: 'inc_1', host: { id: 'hst_nas', name: 'nas' }, mount: '/backup', status: 'open', severity: 'warn', title: 'nas disk /backup at 96%', opened_at: at(-7200000), rule: { id: 'rul_disk', name: 'Disk almost full', kind: 'metric_threshold' }, urgency: 'today' };
  const a = await open(t, { incidents: [incident] });
  await until(() => a.$('.inc-link'), 'the open alert');
  a.$('[data-act=diskbell]').click();
  await until(() => a.row('/backup'), 'the list');
  assert.equal(a.row('/backup').querySelector('small').textContent, '96% used · alert open for 2 h');
  assert.equal(a.pop().querySelector('p').textContent, 'Turning it off for /backup also closes the open alert, with no recovery message.');
  a.row('/backup').click();
  await until(() => /Its open alert is closed, with no recovery message\./.test(a.toasts()), 'the toast');
  await until(() => !a.$('.inc-link'), 'the line gone');
});

test('FR_ALERT_16 ARY125 a change made elsewhere reaches an open list through the stream', async (t) => {
  const a = await open(t);
  await until(() => a.$('[data-act=diskbell]'), 'the bell');
  a.$('[data-act=diskbell]').click();
  await until(() => a.row('/'), 'the list');
  a.hub.hosts = [{ ...a.hub.hosts[0], alerts_off_mounts: ['/', '/gone'] }];
  a.hub.push('host.updated', { host_id: 'hst_nas', status: 'ok', presence_state: 'online', latest: a.hub.hosts[0].latest, edited: true });
  await until(() => a.row('/')?.getAttribute('aria-checked') === 'false', 'the switch');
  assert.equal(a.$('.card .off-w').textContent, 'alerts off');
  assert.equal(a.$('[data-act=diskbell]').getAttribute('aria-label'), 'Disk alerts, off for /');
  assert.equal(a.row('/gone').querySelector('small').textContent, 'Not reported now');
});

test('FR_UI_02 ARY125 a viewer reads On or Off and can change nothing', async (t) => {
  const a = await open(t, { role: 'viewer', hosts: [nas({ alerts_off_mounts: ['/backup'] })] });
  await until(() => a.$('[data-act=diskbell]'), 'the bell');
  a.$('[data-act=diskbell]').click();
  await until(() => a.pop(), 'the list');
  assert.equal(a.pop().querySelector('[role=switch]'), null);
  assert.equal(a.row('/backup').querySelector('.word').textContent, 'Off');
  assert.equal(a.row('/').querySelector('.word').textContent, 'On');
  assert.equal(a.pop().querySelector('p').textContent, 'Only an admin can change this.');
});

test('FR_ALERT_05 ARY125 a disk rule names what is not watched', async (t) => {
  const a = await open(t, { hosts: [nas({ alerts_off_mounts: ['/backup'] })], hash: '#/alerts/rul_disk' });
  await until(() => a.$('.a-off'), 'the line');
  assert.equal(a.$('.a-off').textContent, 'Not watched: /backup on nas');
});
