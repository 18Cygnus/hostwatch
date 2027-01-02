import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { check, fakeHub, rule } from './fakehub.mjs';

const onWeb1 = { host: { id: 'hst_web-1', name: 'web-1' } };

async function open(t, hash) {
  const hub = fakeHub();
  hub.checks = [check('web', { ...onWeb1, group: { id: 'grp_1', name: 'Production' } })];
  hub.rules = [
    rule('group', { name: 'Group rule', scope: { type: 'group', id: 'grp_1' } }),
    rule('check', { name: 'Check rule', kind: 'check_failing', params: { consecutive_failures: 3 }, scope: { type: 'check', id: 'chk_web' } }),
  ];
  const app = await release(t, hub);
  app.window.Date = Date;
  const view = () => app.view();
  const see = async (to, shown) => {
    await app.go(to);
    await until(() => shown.test(view()), `${to} showing ${shown}`);
  };
  const hold = (...paths) => paths.forEach((path) => { hub.routes[`GET /api/v1/${path}`] = () => new Promise(() => {}); });
  const renameGroup = async (name) => {
    app.run('ACT.grouprename("grp_1")');
    app.document.getElementById('ho-name').value = name;
    app.document.getElementById('ho-save').click();
    await until(() => app.document.getElementById('ho-groups').textContent.includes(name), 'the new name in Settings');
  };
  await app.go(hash);
  return { hub, app, view, see, hold, renameGroup };
}

test('FR_UI_01 ARY130 a check paused in Uptime is paused on the server page before the hub answers', async (t) => {
  const { hub, app, view, see, hold } = await open(t, '#/overview/hst_web-1');
  await until(() => /Checks on this host.*web.example.net/s.test(view()), 'the check on the server page');
  await see('#/uptime', /web\.example\.net/);
  Object.assign(hub.checks[0], { paused: true, paused_at: new Date().toISOString() });
  hub.push('check.updated', { check_id: 'chk_web', status: 'ok' });
  await until(() => app.run('CHECKS[0].paused'), 'Uptime knows');
  hold('checks', 'hosts/hst_web-1/series');
  await app.go('#/overview/hst_web-1');
  assert.match(app.document.querySelector('.hc-row').textContent, /Paused/);
});

test('FR_UI_01 ARY130 a group renamed in Settings has its new name in Alerts before the hub answers', async (t) => {
  const { app, view, see, hold, renameGroup } = await open(t, '#/alerts');
  await until(() => /group Production/.test(view()), 'the rule names the group');
  await see('#/settings/hosts', /Production/);
  await renameGroup('Live');
  hold('groups', 'alert-rules');
  await app.go('#/alerts');
  assert.match(view(), /group Live/);
  assert.doesNotMatch(view(), /group Production/);
});

test('FR_UI_01 ARY130 a group renamed by someone else and seen in Alerts is renamed in Settings too', async (t) => {
  const { hub, app, view, see, hold } = await open(t, '#/settings/hosts');
  await until(() => /Production/.test(view()), 'the group in Settings');
  await see('#/uptime', /web\.example\.net/);
  hub.groups[1].name = 'Live';
  await see('#/alerts', /group Live/);
  hold('groups', 'tags', 'enrollment-tokens');
  await app.go('#/settings/hosts');
  assert.match(app.document.getElementById('ho-groups').textContent, /Live/);
});

test('FR_UI_01 ARY130 a group renamed in Settings has its new name on every page before the hub answers', async (t) => {
  const { app, view, see, hold, renameGroup } = await open(t, '#/uptime');
  await until(() => /Production/.test(view()), 'the group in Uptime');
  await see('#/overview', /Production/);
  await see('#/settings/hosts', /Production/);
  hold('hosts', 'checks');
  await renameGroup('Live');
  assert.match(app.document.getElementById('ho-servers').textContent, /Live/);
  for (const page of ['#/overview', '#/uptime']) {
    await app.go(page);
    assert.match(view(), /Live/, page);
    assert.doesNotMatch(view(), /Production/, page);
  }
});

test('FR_UI_01 ARY130 a check renamed in Uptime has its new name in Alerts before the hub answers, whatever was open or changed before', async (t) => {
  const { app, view, see, hold } = await open(t, '#/alerts');
  const rename = async (name) => {
    await app.run(`STORE.send("PATCH", "/checks/chk_web", {name: "${name}"}).then(keepCheck)`);
    await app.run('STORE.pull(["list"])');
    await until(() => app.run('CHECKS[0].name') === name, 'the new name in Uptime');
  };
  await until(() => /Check rule/.test(view()) && /\bweb\b/.test(view()), 'the rule names the check');
  await see('#/settings/hosts', /Production/);
  await see('#/uptime/chk_web', /web\.example\.net/);
  await rename('store');
  await rename('shop');
  hold('checks', 'alert-rules');
  await app.go('#/alerts');
  assert.match(view(), /shop/);
  assert.doesNotMatch(view(), /store/);
});

test('FR_UI_01 ARY130 a check renamed by someone else and seen in Alerts is renamed in Uptime too', async (t) => {
  const { hub, app, view, see, hold } = await open(t, '#/uptime');
  await until(() => /web\.example\.net/.test(view()), 'the check in Uptime');
  hub.checks[0].name = 'shop';
  await see('#/alerts', /shop/);
  hold('checks');
  await app.go('#/uptime');
  assert.match(view(), /shop/);
});

test('FR_UI_01 ARY130 a check someone else added or deleted is on both pages or on neither', async (t) => {
  const { hub, app, view, see, hold } = await open(t, '#/uptime/chk_web');
  await until(() => /web\.example\.net/.test(view()), 'the check in Uptime');
  hub.checks.push(check('extra', onWeb1));
  await see('#/overview/hst_web-1', /extra\.example\.net/);
  const answer = hub.routes['GET /api/v1/checks'];
  hold('checks');
  await app.go('#/uptime/chk_web');
  assert.match(view(), /extra\.example\.net/);
  hub.routes['GET /api/v1/checks'] = answer;
  hub.checks.pop();
  await app.go('#/overview');
  await app.go('#/uptime/chk_web');
  await until(() => !/extra\.example\.net/.test(view()), 'gone from Uptime');
  hold('checks', 'hosts/hst_web-1/series');
  await app.go('#/overview/hst_web-1');
  assert.match(view(), /web\.example\.net/);
  assert.doesNotMatch(view(), /extra\.example\.net/);
});
