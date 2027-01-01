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

test('FR_ALERT_16 ARY125 with several open alerts the list says that each switch closes its own, without naming every disk, and each switch is described by it', async (t) => {
  const incident = (id, mount) => ({ id, host: { id: 'hst_nas', name: 'nas' }, mount, status: 'open', severity: 'warn', title: `nas disk ${mount} at 96%`, opened_at: at(-7200000), rule: { id: 'rul_disk', name: 'Disk almost full', kind: 'metric_threshold' }, urgency: 'today' });
  const a = await open(t, { incidents: [incident('inc_1', '/backup'), incident('inc_2', '/')] });
  await until(() => a.$('.inc-link'), 'the open alerts');
  a.$('[data-act=diskbell]').click();
  await until(() => a.row('/backup'), 'the list');
  assert.equal(a.pop().querySelector('p').textContent, 'Turning off a disk with an open alert also closes that alert, with no recovery message.');
  const described = a.row('/backup').getAttribute('aria-describedby');
  assert.equal(a.app.document.getElementById(described), a.pop().querySelector('p'));
});

const answer = (status, body) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': status < 300 ? 'application/json' : 'application/problem+json' } });
const refusedWith = (status, code) => answer(status, { type: 'about:blank', title: code, status, code, detail: `refused: ${code}`, request_id: 'req_TEST' });

test('FR_ALERT_16 ARY125 a request that fails puts back its own disk and no other', async (t) => {
  const a = await open(t);
  await until(() => a.$('[data-act=diskbell]'), 'the bell');
  a.$('[data-act=diskbell]').click();
  await until(() => a.row('/'), 'the list');
  a.hub.routes['PUT /api/v1/hosts/hst_nas/disk-alerts'] = () => refusedWith(503, 'busy');
  a.row('/').click();
  await until(() => /refused: busy/.test(a.toasts()), 'the refusal said');
  assert.equal(a.row('/').getAttribute('aria-checked'), 'true');
  let fail;
  a.hub.routes['PUT /api/v1/hosts/hst_nas/disk-alerts'] = (init) => {
    const { mount, alerts } = JSON.parse(init.body);
    if (mount === '/') return new Promise((done) => { fail = () => done(refusedWith(409, 'conflict')); });
    a.hub.hosts = [{ ...a.hub.hosts[0], alerts_off_mounts: [mount] }];
    return answer(200, { mount, alerts, closed_incidents: 0 });
  };
  a.row('/').click();
  await until(() => fail, 'the first request');
  a.row('/backup').click();
  await until(() => /Alerts off for \/backup\./.test(a.toasts()), 'the second answer');
  await until(() => a.app.run('DPOP.busy.size') === 1, 'only the first one still on its way');
  fail();
  await until(() => /refused: conflict/.test(a.toasts()), 'the failure said');
  assert.equal(a.row('/backup').getAttribute('aria-checked'), 'false');
  assert.equal(a.row('/').getAttribute('aria-checked'), 'true');
});

test('FR_ALERT_16 ARY125 a server deleted while the request is on its way leaves no ghost behind', async (t) => {
  const a = await open(t, { hosts: [nas(), nas({ id: 'hst_other', name: 'other' })] });
  await until(() => a.$('[data-act=diskbell]'), 'the bell');
  a.$('[data-act=diskbell]').click();
  await until(() => a.row('/'), 'the list');
  let fail;
  a.hub.routes['PUT /api/v1/hosts/hst_nas/disk-alerts'] = () => new Promise((done) => { fail = () => done(refusedWith(404, 'not_found')); });
  a.row('/').click();
  await until(() => fail, 'the request');
  a.hub.hosts = a.hub.hosts.filter((h) => h.id !== 'hst_nas');
  a.hub.push('host.deleted', { host_id: 'hst_nas' });
  await until(() => !a.app.run("STORE.state.hosts.has('hst_nas')"), 'the server gone');
  fail();
  await until(() => /refused: not_found/.test(a.toasts()), 'the error said');
  assert.equal(a.app.run("STORE.state.hosts.has('hst_nas')"), false);
  assert.equal(a.app.run('DPOP.busy.size'), 0);
  a.app.run('paintStore()');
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
