import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { at, check, host, maintenance, problem, rule } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';
import { until } from './harness.mjs';
import { HOUR, calls, open, pause, run } from './fakebackups.mjs';

const root = path.join(import.meta.dirname, '../../..');
const HOSTS = '#/settings/hosts';
const edge = { id: 'grp_edge', name: 'Edge' };
const tag = (id, name) => ({ id, name, color: null });
const command = (n, more = {}) => ({
  id: `tok_${n}`, label: '', token_prefix: `hwe_TES${n}`, status: 'active', default_group: null, default_tags: [], auto_ping: false,
  created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-HOUR / 4), expires_at: at(HOUR), use_count: 0, hosts: [], ...more,
});

function fill(hub) {
  hub.groups.push({ ...edge, is_system: false });
  hub.tags = [tag('tag_1', 'db'), tag('tag_2', 'public')];
  hub.hosts = [host('web-1', { tags: [tag('tag_1', 'db')] }), host('web-2'), host('gate-1', { group: edge })];
  const web1 = { id: 'hst_web-1', name: 'web-1' };
  hub.checks = [
    check('health', { name: 'Web health', host: web1, group: { id: 'grp_1', name: 'Production' } }),
    check('port', { name: 'Postgres port', host: web1, group: { id: 'grp_1', name: 'Production' } }),
    check('site', { name: 'Website', host: null, group: { id: 'grp_x', name: 'External' } }),
  ];
}

async function hosts(t, setup = () => {}, options = {}) {
  const a = await open(t, { ...options, setup: (hub) => { fill(hub); setup(hub); } }, options.role === 'viewer' ? '#/overview' : HOSTS);
  if (options.role !== 'viewer') await until(() => a.$('#ho-groups .pp-row'), 'the hosts page');
  a.row = (part, name) => a.all(`#ho-${part} .pp-row`).find((r) => r.querySelector('b').textContent === name);
  a.button = (part, name, label) => [...a.row(part, name).querySelectorAll('button')].find((b) => b.textContent === label);
  a.click = async (element) => { element.click(); await a.app.settle(); };
  a.said = () => a.text('#modal-scrim .m-body');
  a.ready = () => until(() => a.$('#pp-no'), 'the dialog');
  a.name = async (value) => {
    a.type('#ho-name', value);
    a.$('#ho-form').dispatchEvent(new a.app.window.Event('submit', { bubbles: true, cancelable: true }));
    await a.app.settle();
  };
  a.writes = () => a.hub.calls.filter((c) => !c.key.startsWith('GET') && /groups|tags|tokens|hosts/.test(c.key));
  return a;
}

test('FR_UI_06 U8d_H1 an admin has Hosts in Settings, a viewer has not and asks for nothing', async (t) => {
  const a = await hosts(t);
  assert.match(a.text('.set-nav'), /Hosts/);
  assert.equal(a.$('.set-nav [data-arg=hosts]').getAttribute('aria-pressed'), 'true');
  const viewer = await hosts(t, () => {}, { role: 'viewer' });
  await viewer.app.go(HOSTS);
  await pause(50);
  assert.doesNotMatch(viewer.text('.set-nav') || viewer.app.view(), /Hosts/);
  assert.equal(calls(viewer.hub, 'GET /api/v1/enrollment-tokens').length, 0);
});

test('FR_HOST_01 U8d_H2 groups say what they hold, and the built-in ones cannot be changed', async (t) => {
  const a = await hosts(t);
  assert.match(a.row('groups', 'Production').textContent, /2 servers · 2 checks/);
  assert.match(a.row('groups', 'Edge').textContent, /1 server(?!s)/);
  assert.match(a.row('groups', 'External').textContent, /1 check(?!s)/);
  for (const system of ['Ungrouped', 'External']) assert.equal(a.row('groups', system).querySelector('button'), null, system);
});

test('FR_HOST_01 U8d_H2 a group is made and renamed, and a taken name is said under the field', async (t) => {
  const a = await hosts(t);
  await a.press('[data-act=groupnew]');
  await a.name('production');
  await until(() => /Another group has this name/.test(a.said()), 'the refusal');
  assert.equal(a.$('#ho-name').getAttribute('aria-invalid'), 'true');
  await a.name('Lab');
  await until(() => a.row('groups', 'Lab'), 'the new group');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/groups').at(-1).body, { name: 'Lab' });
  a.app.run("S.scope = 'Production'; render()");
  await a.click(a.button('groups', 'Production', 'Rename'));
  assert.equal(a.$('#ho-name').value, 'Production');
  await a.name('Prod');
  await until(() => a.row('groups', 'Prod'), 'the new name');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/groups/grp_1').at(-1).body, { name: 'Prod' });
  assert.equal(a.app.run('S.scope'), 'Prod', 'the sidebar scope follows the group');
});

test('FR_HOST_01 U8d_H3 a group that still holds something says what to move and offers no Delete', async (t) => {
  const a = await hosts(t);
  await a.click(a.button('groups', 'Production', 'Delete'));
  await a.ready();
  assert.match(a.said(), /Production still holds 2 servers and 2 checks\./);
  assert.match(a.said(), /web-1.*web-2.*Web health.*Postgres port/);
  assert.match(a.said(), /checks move with it/);
  assert.equal(a.$('#pp-yes'), null);
});

test('FR_HOST_01 U8d_H3 a group that holds only checks cannot be deleted either', async (t) => {
  const a = await hosts(t, (hub) => { hub.hosts = hub.hosts.filter((h) => h.group.id !== edge.id); hub.checks[2].group = edge; });
  await a.click(a.button('groups', 'Edge', 'Delete'));
  await a.ready();
  assert.match(a.said(), /Edge still holds 1 check\. .*Checks: Website/);
  assert.equal(a.$('#pp-yes'), null);
});

const used = (hub) => {
  hub.hosts = hub.hosts.filter((h) => h.group.id !== edge.id);
  const scope = { type: 'group', id: edge.id };
  hub.rules = [rule('cpu', { name: 'Edge CPU', scope }), rule('disk', { name: 'Disk everywhere' })];
  hub.windows = [
    maintenance('night', { name: 'Edge nights', affects: { rules: '*', hosts: [], groups: [edge.id] } }),
    maintenance('both', { name: 'Patch day', affects: { rules: '*', hosts: ['hst_web-1'], groups: [edge.id] } }),
    maintenance('all', { name: 'Everything', affects: { rules: '*', hosts: '*', groups: [edge.id] } }),
  ];
  const silence = (id, on, more) => ({ id, rule: on, host: null, incident_id: null, starts_at: at(-HOUR), ends_at: at(HOUR), reason: null, created_by: null, created_at: at(-HOUR), ended_at: null, active: true, ...more });
  hub.silences = [silence('sil_1', { id: 'rul_cpu', name: 'Edge CPU' }), silence('sil_2', { id: 'rul_disk', name: 'Disk everywhere' })];
  hub.tokens = [command(1, { default_group: edge })];
};

test('FR_HOST_01 U8d_H4 deleting a group says which rules, windows, mutes and commands use it', async (t) => {
  const a = await hosts(t, used);
  await a.click(a.button('groups', 'Edge', 'Delete'));
  await a.ready();
  const said = a.said();
  assert.match(said, /Alert rule Edge CPU is switched off and marked broken/);
  assert.match(said, /Maintenance Edge nights then covers nothing/);
  assert.match(said, /Maintenance Patch day no longer covers this group/);
  assert.match(said, /mute on Edge CPU/);
  assert.match(said, /Add host command hwe_TES1… then adds servers to Ungrouped/);
  assert.doesNotMatch(said, /Disk everywhere|Everything/);
  await a.press('#pp-no');
  assert.deepEqual(a.writes(), []);
  await a.click(a.button('groups', 'Edge', 'Delete'));
  await a.press('#pp-yes');
  await until(() => !a.row('groups', 'Edge'), 'the group gone');
  assert.deepEqual(a.writes().map((c) => c.key), ['DELETE /api/v1/groups/grp_edge']);
});

test('FR_HOST_01 U8d_H4 a group nothing uses says so', async (t) => {
  const a = await hosts(t, (hub) => { hub.hosts = hub.hosts.filter((h) => h.group.id !== edge.id); });
  await a.click(a.button('groups', 'Edge', 'Delete'));
  await a.ready();
  assert.match(a.said(), /No alert rule, maintenance window, mute or Add host command uses it\./);
});

test('FR_HOST_04 U8d_H5 moving a server says before Save that its checks move with it', async (t) => {
  const a = await hosts(t);
  assert.match(a.row('servers', 'web-1').textContent, /db.*Production/);
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  assert.match(a.said(), /Changing the group moves its 2 checks with it: Web health, Postgres port\./);
  assert.deepEqual(a.writes(), []);
  a.$('#he-group').dataset.value = edge.id;
  await a.press('#he-save');
  await until(() => /Edge/.test(a.row('servers', 'web-1').textContent), 'the move');
  assert.deepEqual(a.writes().map((c) => [c.key, c.body]), [['PATCH /api/v1/hosts/hst_web-1', { group_id: edge.id }]]);
  await until(() => /2 servers · 2 checks/.test(a.row('groups', 'Edge').textContent), 'the checks counted in Edge');
});

test('FR_HOST_04 U8d_H5 a server without checks says nothing about checks', async (t) => {
  const a = await hosts(t);
  await a.click(a.button('servers', 'web-2', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  assert.doesNotMatch(a.said(), /checks? with it/);
});

test('FR_HOST_04 U8d_H5 checks that cannot be read are still said to move', async (t) => {
  const a = await hosts(t, (hub) => { hub.routes['GET /api/v1/checks'] = () => problem(500, 'internal'); });
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  assert.match(a.said(), /Checks bound to this server move with it/);
});

test('FR_HOST_02 U8d_H6 tags are made and deleted, and the servers that lose one are named', async (t) => {
  const a = await hosts(t, (hub) => { hub.tokens = [command(1, { default_tags: [tag('tag_1', 'db')] })]; });
  assert.match(a.row('tags', 'db').textContent, /1 server/);
  await a.press('[data-act=tagnew]');
  await a.name('Web Servers');
  await until(() => /a-z, 0-9 or hyphen/.test(a.said()), 'the refusal');
  await a.name('cache');
  await until(() => a.row('tags', 'cache'), 'the new tag');
  await a.click(a.button('tags', 'db', 'Delete'));
  await a.ready();
  assert.match(a.said(), /It is taken off 1 server: web-1/);
  assert.match(a.said(), /Add host command hwe_TES1… no longer adds it/);
  await a.press('#pp-yes');
  await until(() => !a.row('tags', 'db'), 'the tag gone');
  assert.equal(calls(a.hub, 'DELETE /api/v1/tags/tag_1').length, 1);
});

test('FR_HOST_03 U8d_H7 the commands that still work are listed and can be revoked, without their secret', async (t) => {
  const a = await hosts(t, (hub) => {
    hub.tokens = [
      command(1, { default_group: edge, default_tags: [tag('tag_1', 'db')], use_count: 2, hosts: [{ id: 'hst_web-1', name: 'web-1' }, { id: 'hst_web-2', name: 'web-2' }] }),
      command(2, { status: 'revoked', revoked_at: at() }),
    ];
  });
  assert.equal(calls(a.hub, 'GET /api/v1/enrollment-tokens').at(-1).search, '?status=active&limit=200');
  assert.equal(a.all('#ho-commands .pp-row').length, 1);
  const said = a.row('commands', 'hwe_TES1…').textContent;
  assert.match(said, /Works until (\w{3} )?\d\d:\d\d, made by/);
  assert.match(said, /made by Ada Lovelace/);
  assert.match(said, /Adds to Edge · db/);
  assert.match(said, /Used by web-1, web-2/);
  await a.click(a.button('commands', 'hwe_TES1…', 'Revoke'));
  await a.ready();
  assert.match(a.said(), /hwe_TES1… stops working\. Servers already added with it keep reporting\./);
  assert.match(a.text('#modal-scrim .m-head'), /This takes effect at once\./);
  await a.press('#pp-no');
  assert.deepEqual(a.writes(), []);
  await a.click(a.button('commands', 'hwe_TES1…', 'Revoke'));
  await a.press('#pp-yes');
  await until(() => /No Add host command works right now/.test(a.text('#ho-commands')), 'the command gone');
  assert.deepEqual(a.writes().map((c) => c.key), ['DELETE /api/v1/enrollment-tokens/tok_1']);
});

test('FR_UI_13 U8d_H8 a long list of servers shows ten and the rest on request', async (t) => {
  const a = await hosts(t, (hub) => { hub.hosts = Array.from({ length: 14 }, (_, i) => host(`app-${String(i + 1).padStart(2, '0')}`)); });
  assert.equal(a.all('#ho-servers .pp-row').length, 10);
  await a.press('[data-act=hostsall]');
  assert.equal(a.all('#ho-servers .pp-row').length, 14);
});

test('FR_UI_03 U8d_H9 nothing on the hosts page writes while the connection is down', async (t) => {
  const a = await hosts(t, (hub) => { hub.tokens = [command(1)]; });
  a.app.run("LIVE.state = 'offline'; syncReadOnly()");
  const buttons = a.all('#view .ho button[data-act]:not([data-act=setpage])');
  assert.deepEqual([...new Set(buttons.map((b) => b.dataset.act))].sort(), ['addhost', 'commandrevoke', 'groupdel', 'groupnew', 'grouprename', 'hostedit', 'tagdel', 'tagnew']);
  for (const button of buttons) assert.equal(button.getAttribute('aria-disabled'), 'true', button.outerHTML);
});

test('FR_UI_02 U8d_H10 an admin made a viewer while on Hosts is left with what a viewer may see, and an open dialog cannot write', async (t) => {
  const a = await hosts(t);
  await a.click(a.button('groups', 'Edge', 'Rename'));
  a.hub.role = 'viewer';
  a.hub.push('hub.status_changed', {});
  await until(() => a.$('#ho-save').getAttribute('aria-disabled') === 'true', 'the dialog held');
  await until(() => !a.$('#ho-groups'), 'the page gone');
  assert.equal(a.app.document.querySelector('#view .set-nav [data-arg=hosts]'), null);
  await a.press('#ho-save');
  assert.deepEqual(a.writes(), []);
});

test('FR_UI_04 U8d_H11 a page that cannot be read says why and tries again', async (t) => {
  const a = await open(t, { setup: (hub) => { fill(hub); hub.routes['GET /api/v1/tags'] = () => problem(500, 'internal'); } }, HOSTS);
  await until(() => /could not complete that.*Trying again\./.test(a.app.view()), a.app.view());
  delete a.hub.routes['GET /api/v1/tags'];
  await until(() => a.$('#ho-groups .pp-row'), 'the page', 12000);
});

const LIST = '#/settings/backups';
const on = { s3_enabled: true, s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hostwatch-backups', s3_region: 'garage', s3_prefix: 'hub', s3_path_style: true, s3_access_key: 'GKTESTTESTTEST77ab', s3_secret_set: true };

async function s3(t, settings = {}, options = {}) {
  const a = await open(t, { settings, ...options });
  a.patches = () => calls(a.hub, 'PATCH /api/v1/backups/settings').map((c) => c.body);
  a.tests = () => calls(a.hub, 'POST /api/v1/backups/test-target').map((c) => c.body);
  a.tick = async () => { a.$('#s3-s3_enabled').click(); await a.app.settle(); };
  a.saveS3 = async () => {
    a.$('#s3-form').dispatchEvent(new a.app.window.Event('submit', { bubbles: true, cancelable: true }));
    await a.app.settle();
  };
  a.put = (field, value) => a.type(`#s3-${field}`, value);
  a.held = () => a.$('#s3-save').getAttribute('aria-disabled') === 'true';
  return a;
}
const typed = async (a) => {
  await a.tick();
  for (const [field, value] of [['s3_endpoint', ' http://192.168.1.20:3900 '], ['s3_bucket', 'hostwatch-backups'], ['s3_region', 'garage'], ['s3_access_key', 'GKTESTTESTTEST77ab'], ['s3_secret_key', 'TESTSECRETTESTSECRET']]) a.put(field, value);
};

test('FR_BACKUP_05 U8d_S1 before it is on, the page says where S3 can live and that the copies are not encrypted', async (t) => {
  const a = await s3(t);
  const said = a.text('#bk-offsite');
  assert.match(said, /Garage or MinIO on a machine at home/);
  assert.match(said, /no account and no payment card/);
  assert.match(said, /archive holds password and token hashes/);
  assert.equal(a.$('#bk-offsite a.a-link').getAttribute('href'), 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md');
  assert.match(readFileSync(path.join(root, 'docs/deploy/s3.md'), 'utf8'), /Garage/);
  assert.equal(a.$('#s3-s3_endpoint'), null);
  await a.tick();
  assert.ok(a.$('#s3-s3_endpoint'));
  assert.match(a.text('#bk-offsite'), /archive holds password and token hashes/);
  assert.match(a.text('#bk-offsite'), /allow addresses on your own network/);
  assert.equal(a.$('#bk-offsite a[href="#/settings/hub/allow_private_targets"]') !== null, true);
});

test('FR_BACKUP_05 U8d_S2 switching it on sends what was typed with the path style, and the secret is then gone from the page', async (t) => {
  const a = await s3(t);
  assert.equal(a.$('#bk-offsite [data-act=s3style][data-arg=path]'), null);
  await typed(a);
  assert.equal(a.$('[data-act=s3style][data-arg=path]').getAttribute('aria-pressed'), 'true');
  assert.equal(a.$('#s3-s3_secret_key').type, 'text');
  await a.saveS3();
  await until(() => a.patches().length === 1 && /Saved/.test(a.toasts()), 'saved');
  assert.deepEqual(a.patches()[0], { s3_enabled: true, s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hostwatch-backups', s3_region: 'garage', s3_access_key: 'GKTESTTESTTEST77ab', s3_secret_key: 'TESTSECRETTESTSECRET', s3_path_style: true });
  await until(() => a.$('#s3-s3_secret_key').value === '', 'the secret cleared');
  assert.equal(a.$('#s3-s3_access_key').value, '');
  assert.doesNotMatch(a.app.document.body.innerHTML, /TESTSECRET|GKTESTTESTTEST/);
  assert.equal(a.$('#s3-s3_secret_key').placeholder, 'Saved');
  assert.equal(a.$('#s3-s3_access_key').placeholder, 'Saved, ends 77ab');
  assert.equal(a.held(), true);
});

test('FR_BACKUP_05 U8d_S2 the stored keys never show, only that they are saved and the last four of the key id', async (t) => {
  const a = await s3(t, on);
  assert.equal(a.$('#s3-s3_secret_key').value, '');
  assert.equal(a.$('#s3-s3_access_key').value, '');
  assert.doesNotMatch(a.app.document.body.innerHTML, /GKTESTTESTTEST/);
  assert.equal(a.$('#s3-s3_access_key').placeholder, 'Saved, ends 77ab');
  assert.equal(a.$('#s3-s3_endpoint').value, on.s3_endpoint);
});

test('FR_BACKUP_01 U8d_S3 a new endpoint or bucket asks for the secret before and after Save', async (t) => {
  const a = await s3(t, on);
  assert.doesNotMatch(a.text('#s3-keynote'), /needs the secret key again/);
  a.put('s3_endpoint', 'http://192.168.1.30:3900');
  assert.match(a.text('#s3-keynote'), /A new address or bucket needs the secret key again\./);
  assert.equal(a.$('#s3-s3_secret_key').placeholder, 'Type it again');
  assert.equal(a.held(), false);
  await a.saveS3();
  await until(() => a.$('#s3-s3_secret_key-err'), 'the refusal');
  assert.match(a.text('#s3-s3_secret_key-err'), /^Type it again: the address or the bucket changed\.$/);
  assert.equal(a.$('#s3-s3_secret_key').getAttribute('aria-invalid'), 'true');
  assert.equal(a.app.document.activeElement.id, 's3-s3_secret_key');
  assert.equal(a.$('#s3-s3_endpoint').value, 'http://192.168.1.30:3900');
  assert.equal(a.hub.backup.s3_endpoint, on.s3_endpoint);
  a.put('s3_secret_key', 'TESTSECRETTESTSECRET');
  assert.equal(a.$('#s3-s3_secret_key-err'), null);
  await a.saveS3();
  await until(() => a.hub.backup.s3_endpoint === 'http://192.168.1.30:3900', 'saved');
  a.put('s3_endpoint', 'http://192.168.1.30:3900');
  a.put('s3_bucket', 'other-bucket');
  assert.match(a.text('#s3-keynote'), /needs the secret key again/);
});

test('FR_BACKUP_05 U8d_S3 switching it off sends only that', async (t) => {
  const a = await s3(t, on);
  await a.tick();
  await a.saveS3();
  await until(() => a.patches().length, 'saved');
  assert.deepEqual(a.patches()[0], { s3_enabled: false });
  await until(() => /no longer copied/.test(a.toasts()), 'said');
  assert.equal(a.$('#s3-s3_endpoint').value, on.s3_endpoint, 'the settings stay on the page');
  assert.match(a.text('#bk-offsite'), /archive holds password and token hashes/);
});

test('FR_BACKUP_05 U8d_S3 an empty region is cleared, and an empty folder is sent as empty', async (t) => {
  const a = await s3(t, on);
  a.put('s3_region', '');
  a.put('s3_prefix', '');
  await a.press('[data-act=s3style][data-arg=host]');
  await a.saveS3();
  await until(() => a.patches().length, 'saved');
  assert.deepEqual(a.patches()[0], { s3_region: null, s3_prefix: '', s3_path_style: false });
});

test('FR_BACKUP_05 U8d_S4 Test target says each cause in the words of the state of S3', async (t) => {
  const a = await s3(t, on);
  const said = () => a.text('#s3-result');
  await a.press('[data-act=s3test]');
  await until(() => /The test passed\./.test(said()), 'the pass');
  assert.match(said(), /written, read back and deleted in 42 ms/);
  assert.deepEqual(a.tests()[0], { target: 's3', s3: {} });
  const codes = Object.keys(JSON.parse(a.app.run('JSON.stringify(S3_FAILURES)')));
  assert.ok(codes.length > 20);
  for (const [i, code] of codes.entries()) {
    const step = ['resolve', 'connect', 'write', 'read', 'delete'][i % 5];
    const [why, fix] = JSON.parse(a.app.run(`JSON.stringify(S3_FAILURES[${JSON.stringify(step === 'delete' && code === 'access_denied' ? 'delete_denied' : code)}])`));
    a.hub.probe = { [step]: code };
    a.app.run('OFF.result = null');
    a.app.run('testS3()');
    await until(() => said().includes(`: ${why}.`), `${code} at ${step}: ${said()}`);
    assert.ok(said().includes(fix.replace(/docs\/deploy\/\w+\.md/, 'docs/deploy/s3.md')), `${code}: ${said()}`);
    assert.match(said(), /The test could not (find the address|connect|write a test file|read it back|delete it):/);
    assert.doesNotMatch(said().replace(/docs\/deploy/g, ''), /s3_|_denied|_failed/);
  }
});

test('FR_BACKUP_05 U8d_S4 a refused delete and an unknown code are said too, and what was not tried', async (t) => {
  const a = await s3(t, on);
  const said = () => a.text('#s3-result');
  a.hub.probe = { delete: 'access_denied' };
  await a.press('[data-act=s3test]');
  await until(() => /The test could not delete it: the storage does not let this key delete\./.test(said()), said());
  a.hub.probe = { read: 'brand_new', delete: 'timeout' };
  await a.press('[data-act=s3test]');
  await until(() => /could not read it back: it did not go through\./.test(said()), said());
  assert.match(said(), /could not delete it: the storage did not answer\./);
  assert.doesNotMatch(said(), /brand/);
  a.hub.probe = { connect: 'connect_failed' };
  await a.press('[data-act=s3test]');
  await until(() => /Not tried: write a test file, read it back, delete it\./.test(said()), said());
});

test('FR_BACKUP_05 U8d_S5 Test target takes what is not saved yet, and an edit drops the old answer', async (t) => {
  const a = await s3(t);
  await typed(a);
  await a.press('[data-act=s3test]');
  await until(() => /The test passed\./.test(a.text('#s3-result')), 'the pass');
  assert.deepEqual(a.tests()[0].s3, { s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hostwatch-backups', s3_region: 'garage', s3_access_key: 'GKTESTTESTTEST77ab', s3_secret_key: 'TESTSECRETTESTSECRET', s3_path_style: true });
  assert.match(a.text('#s3-result'), /Not saved yet/);
  assert.equal(a.patches().length, 0);
  a.put('s3_region', 'us-east-1');
  assert.equal(a.text('#s3-result'), '');
  a.hub.runs = [run('2'), ...a.hub.runs];
  a.changed();
  await until(() => a.all('.bk-row').length === 2, 'the read');
  assert.equal(a.text('#s3-result'), '', 'the old answer does not come back');
});

test('FR_BACKUP_05 U8d_S5 an answer to what was on the page before an edit is not shown', async (t) => {
  let answer;
  const a = await s3(t, on, { setup: (hub) => { hub.routes['POST /api/v1/backups/test-target'] = () => new Promise((resolve) => { answer = resolve; }); } });
  await a.press('[data-act=s3test]');
  assert.equal(a.$('[data-act=s3test]').textContent, 'Testing…');
  await a.press('[data-act=s3test]');
  assert.equal(a.tests().length, 1, 'one test at a time');
  a.put('s3_region', 'us-east-1');
  answer(new Response(JSON.stringify({ target: 's3', ok: true, latency_ms: 1, steps: [], error: null, tested_at: at() }), { headers: { 'Content-Type': 'application/json' } }));
  await until(() => a.$('[data-act=s3test]').textContent === 'Test target', 'done');
  assert.equal(a.text('#s3-result'), '');
});

test('FR_BACKUP_05 U8d_S5 an IP address with the bucket in the host name is refused in the words of the form', async (t) => {
  const a = await s3(t, on, { setup: (hub) => { hub.routes['POST /api/v1/backups/test-target'] = () => problem(422, 'validation_failed', { errors: [{ field: 's3_path_style', code: 'invalid_format', message: 'Switch path style on: an endpoint that is an IP address cannot carry the bucket in its name.' }] }); } });
  await a.press('[data-act=s3test]');
  await until(() => a.$('#s3-s3_path_style-err'), 'the refusal');
  assert.equal(a.text('#s3-s3_path_style-err'), 'Choose Path: an IP address cannot carry the bucket in its name.');
});

test('FR_BACKUP_05 U8d_S5 a test the hub refuses puts the reason under its field', async (t) => {
  const a = await s3(t, on, { setup: (hub) => { hub.routes['POST /api/v1/backups/test-target'] = () => problem(422, 'target_blocked', { errors: [{ field: 's3_endpoint', code: 'invalid_format', message: 'The hub does not connect to this address.' }] }); } });
  await a.press('[data-act=s3test]');
  await until(() => a.$('#s3-s3_endpoint-err'), 'the refusal');
  assert.match(a.text('#s3-s3_endpoint-err'), /does not connect/);
  a.hub.routes['POST /api/v1/backups/test-target'] = () => problem(409, 'secret_needs_reentry');
  await a.press('[data-act=s3test]');
  await until(() => /secret has to be entered again/i.test(a.text('#s3-s3_secret_key-err')), 'the reentry');
  a.hub.routes['POST /api/v1/backups/test-target'] = () => problem(429, 'rate_limited', { detail: 'This target was just tested several times. Wait before the next test.' });
  await a.press('[data-act=s3test]');
  await until(() => /Too many requests/.test(a.toasts()), 'the limit');
});

test('FR_BACKUP_01 U8d_S6 what is typed survives a read and is kept nowhere outside the page', async (t) => {
  const a = await s3(t, on);
  a.put('s3_secret_key', 'TESTSECRETTESTSECRET');
  a.put('s3_region', 'us-east-1');
  a.hub.backup = { ...a.hub.backup, s3_prefix: 'moved' };
  a.hub.runs = [run('2'), ...a.hub.runs];
  a.changed();
  await until(() => a.$('#s3-s3_prefix').value === 'moved', 'the read');
  assert.equal(a.$('#s3-s3_secret_key').value, 'TESTSECRETTESTSECRET');
  assert.equal(a.$('#s3-s3_region').value, 'us-east-1');
  assert.match(a.text('.set-head'), /Not saved yet/);
  a.app.window.dispatchEvent(new a.app.window.Event('beforeunload'));
  for (const store of [a.app.window.localStorage, a.app.window.sessionStorage]) assert.doesNotMatch(JSON.stringify(Object.entries(store)), /TESTSECRET/);
  await a.app.go('#/overview');
  await a.app.go(LIST);
  await until(() => a.$('#s3-s3_secret_key'), 'back');
  assert.equal(a.$('#s3-s3_secret_key').value, 'TESTSECRETTESTSECRET');
});

const reloadsSeen = (t) => {
  const seen = [];
  t.mock.method(console, 'error', (error) => seen.push(String(error?.message ?? error)));
  return () => seen.filter((text) => /navigation/.test(text)).length;
};
const leaving = (a) => {
  const event = new a.app.window.Event('beforeunload', { cancelable: true });
  a.app.window.dispatchEvent(event);
  return event.defaultPrevented;
};

test('FR_UI_06 U8d_S8 what was typed for S3 is there after an upgrade reloads the page, and the keys are not kept', async (t) => {
  const reloads = reloadsSeen(t);
  const a = await s3(t, on);
  assert.equal(leaving(a), false);
  a.put('s3_secret_key', 'TESTSECRETTESTSECRET');
  assert.equal(leaving(a), true, 'closing the tab would lose it');
  a.put('s3_access_key', 'GKTESTTYPEDKEY');
  a.put('s3_endpoint', 'http://192.168.1.30:3900');
  await a.app.go('#/overview');
  assert.equal(leaving(a), true, 'also from another page');
  a.hub.version = '2.0.0';
  a.hub.push('hub.status_changed', {});
  await until(() => reloads() > 0, 'the reload');
  const stored = { ...a.app.window.sessionStorage };
  assert.match(stored['hw-drafts'], /192\.168\.1\.30/);
  assert.doesNotMatch(JSON.stringify(stored), /TESTSECRET|GKTEST|s3_secret_key|s3_access_key/);

  const b = await s3(t, on, { session: stored });
  assert.equal(b.$('#s3-s3_endpoint').value, 'http://192.168.1.30:3900');
  assert.equal(b.$('#s3-s3_secret_key').value, '');
  assert.equal(b.$('#s3-s3_secret_key').placeholder, 'Type it again');
  assert.equal(b.held(), false);
  assert.doesNotMatch(b.text('#bk-offsite'), /changed meanwhile/);
});

test('FR_BACKUP_01 U8d_S6 an edit that another admin saved too is no longer unsaved', async (t) => {
  const a = await s3(t, on);
  a.put('s3_region', 'us-east-1');
  a.hub.backup = { ...a.hub.backup, s3_region: 'us-east-1' };
  a.changed();
  await until(() => a.held(), 'nothing left to save');
  a.hub.backup = { ...a.hub.backup, s3_region: 'eu-west-1' };
  a.changed();
  await until(() => a.$('#s3-s3_region').value === 'eu-west-1', 'the field follows the hub again');
});

test('FR_BACKUP_01 U8d_S6 a setting another admin changed is named before it is replaced', async (t) => {
  const a = await s3(t, on);
  a.put('s3_region', 'us-east-1');
  a.hub.backup = { ...a.hub.backup, s3_region: 'eu-west-1' };
  a.changed();
  await until(() => /Region was changed meanwhile to eu-west-1\. Saving replaces it\./.test(a.text('#bk-offsite')), a.text('#bk-offsite'));
});

test('FR_BACKUP_05 U8d_S6 signing out forgets the secret that was typed', async (t) => {
  const a = await s3(t, on);
  a.put('s3_secret_key', 'TESTSECRETTESTSECRET');
  assert.equal(a.app.run('OFF.draft.s3_secret_key'), 'TESTSECRETTESTSECRET');
  a.hub.signedIn = false;
  a.changed();
  await until(() => a.app.run('STORE.state.phase') === 'signedOut', 'signed out');
  assert.equal(a.app.run('JSON.stringify(OFF.draft)'), '{}');
  assert.doesNotMatch(a.app.document.body.innerHTML, /TESTSECRET/);
});

test('FR_UI_03 U8d_S7 Save and Test target are off while the connection is down', async (t) => {
  const a = await s3(t, on);
  a.put('s3_region', 'us-east-1');
  a.app.run("LIVE.state = 'offline'; syncReadOnly()");
  for (const selector of ['#s3-save', '[data-act=s3test]']) assert.equal(a.$(selector).getAttribute('aria-disabled'), 'true', selector);
});

test('FR_SETUP_06 U8d_F1 the first steps ask for a copy elsewhere and lead to Backups', async (t) => {
  const a = await open(t, {}, '#/overview');
  await until(() => /Back up to S3 and run Back up now/.test(a.app.view()), 'the step');
  assert.match(a.app.view(), /Garage or MinIO/);
  await a.press('.step-row [data-act=nav][data-arg=backups]');
  await until(() => a.$('#s3-form'), 'the Backups page');
});

const tagPages = (hub, tags) => () => {
  const from = Number(new URLSearchParams(hub.calls.at(-1).search).get('cursor') ?? 0);
  const items = tags.slice(from, from + 200).map((x) => ({ ...x, host_count: 0, created_at: at() }));
  return new Response(JSON.stringify({ items, next_cursor: from + 200 < tags.length ? String(from + 200) : null }), { headers: { 'Content-Type': 'application/json' } });
};
const many = () => Array.from({ length: 300 }, (_, i) => tag(`tag_${i}`, `t-${String(i).padStart(3, '0')}`));

test('FR_HOST_02 U8d_H12 changing a server keeps its tags past the first 200, and offers all of them', async (t) => {
  const tags = many();
  const a = await hosts(t, (hub) => {
    hub.hosts = [host('web-1', { tags: [tags[3], tags[250]] })];
    hub.routes['GET /api/v1/tags'] = tagPages(hub, tags);
  });
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-role'), 'the form');
  assert.equal(a.all('#he-tags input').length, 300);
  a.type('#he-role', 'db');
  await a.press('#he-save');
  await until(() => a.writes().length, 'the change');
  assert.deepEqual(a.writes()[0].body, { role: 'db' });
});

test('FR_HOST_02 U8d_H12 a tag another admin gave the server while the dialog was open stays on it', async (t) => {
  const a = await hosts(t);
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  a.hub.hosts[0].tags = [...a.hub.hosts[0].tags, tag('tag_9', 'late')];
  a.hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest: null, edited: true });
  await until(() => a.app.run("STORE.state.hosts.get('hst_web-1').tags.length") === 2, 'the other change');
  a.$('#he-tags input[value=tag_2]').checked = true;
  await a.press('#he-save');
  await until(() => a.writes().length, 'the change');
  assert.deepEqual([...a.writes()[0].body.tag_ids].sort(), ['tag_1', 'tag_2', 'tag_9']);
});

test('FR_ALERT_09 U8d_H12 editing a window keeps a rule the form does not list on its own', async (t) => {
  const born = at(-HOUR);
  const ram = rule('ram', { name: 'RAM running out', preset_key: 'ram_low', enabled: false, created_at: born, updated_at: born });
  const a = await open(t, { setup: (hub) => {
    hub.rules = [ram, rule('disk', { name: 'Disk almost full' })];
    hub.windows = [maintenance('patch', { affects: { rules: ['rul_ram', 'rul_disk'], hosts: '*' } })];
  } }, '#/alerts');
  await until(() => a.app.run('!!STORE.state.mutes'), 'the windows');
  a.app.run("openHubWindow('mnt_patch')");
  await until(() => a.$('#mw-rules'), 'the form');
  a.$('#mw-where [data-v=some]').click();
  a.$('#mw-hosts input').click();
  a.$('#mw-hosts input').dispatchEvent(new a.app.window.Event('input', { bubbles: true }));
  await a.press('#mw-save');
  await until(() => calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_patch').length, 'the change');
  assert.deepEqual([...calls(a.hub, 'PATCH /api/v1/maintenance-windows/mnt_patch')[0].body.affects.rules].sort(), ['rul_disk', 'rul_ram']);
});

const scoped = (id, name, kind, group, more = {}) => rule(id, { name, kind, scope: { type: 'group', id: group }, ...more });
const of = (id, kind, more) => incident(id, { rule: { id: `rul_${id}`, name: id, kind }, ...more });
function watched(hub) {
  hub.rules = [scoped('down', 'Production offline', 'host_offline', 'grp_1'), scoped('checks', 'Production checks', 'check_failing', 'grp_1'), scoped('certs', 'Production certificates', 'cert_expiry', 'grp_1'),
    scoped('edge', 'Edge offline', 'host_offline', edge.id), scoped('off', 'Production disk', 'metric_threshold', 'grp_1', { enabled: false }),
    rule('disk', { name: 'Disk everywhere' })];
  withIncidents(hub, [
    of('down', 'host_offline', { title: 'web-1 stopped reporting' }),
    of('checks', 'check_failing', { status: 'ack', title: 'Web health is failing', check: { id: 'chk_health', name: 'Web health' } }),
    of('disk', 'metric_threshold', { title: 'web-1 disk at 93%' }),
    of('edge', 'host_offline', { title: 'gate-1 stopped reporting', host: { id: 'hst_gate-1', name: 'gate-1' } }),
  ]);
}
const pick = async (a, group) => {
  a.$('#he-group').dataset.value = group;
  a.$('#he-group').dispatchEvent(new a.app.window.CustomEvent('change', { bubbles: true }));
  await a.app.settle();
};

test('FR_HOST_04 U8d_H13 picking another group says which alerts close and which rules stop, before Save', async (t) => {
  const a = await hosts(t, watched);
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  const said = () => a.text('#he-leaving');
  assert.equal(said(), '');
  await pick(a, edge.id);
  assert.match(said(), /In Edge these rules stop watching it: Production offline, Production checks, Production certificates\./);
  assert.match(said(), /Saving closes these open alerts, with no recovery message: web-1 stopped reporting, Web health is failing\./);
  assert.doesNotMatch(said(), /Production disk|Disk everywhere|Edge offline|disk at|gate-1/);
  assert.deepEqual(a.writes(), []);
  await pick(a, 'grp_1');
  assert.equal(said(), '');
});

test('FR_HOST_04 U8d_H13 rules without an open alert are named, and nothing is promised to close', async (t) => {
  const a = await hosts(t, (hub) => { watched(hub); hub.incidents = []; });
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  await pick(a, edge.id);
  assert.match(a.text('#he-leaving'), /stop watching it: Production offline, Production checks, Production certificates\. None of them has an open alert\./);
  await a.press('#he-cancel');
  await a.click(a.button('servers', 'web-2', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  await pick(a, edge.id);
  assert.match(a.text('#he-leaving'), /stop watching it: Production offline\./, 'a server without checks leaves the check rule as it is');
});

test('FR_HOST_04 U8d_H13 rules of a group only the checks are in stop too', async (t) => {
  const a = await hosts(t, (hub) => { watched(hub); hub.groups.push({ id: 'grp_lab', name: 'Lab', is_system: false }); hub.checks[0].group = { id: 'grp_lab', name: 'Lab' }; hub.rules.push(scoped('lab', 'Lab checks', 'check_failing', 'grp_lab')); hub.incidents = []; });
  await a.click(a.button('servers', 'web-1', 'Change'));
  await until(() => a.$('#he-group'), 'the form');
  await pick(a, edge.id);
  assert.match(a.text('#he-leaving'), /Lab checks/);
});

test('FR_HOST_04 U8d_H13 what cannot be read is still warned about', async (t) => {
  for (const broken of ['GET /api/v1/alert-rules', 'GET /api/v1/incidents', 'GET /api/v1/checks']) {
    const a = await hosts(t, watched);
    a.hub.routes[broken] = () => problem(500, 'internal');
    await a.click(a.button('servers', 'web-1', 'Change'));
    await until(() => a.$('#he-group'), 'the form');
    await pick(a, edge.id);
    assert.match(a.text('#he-leaving'), /closed, with no recovery message/, broken);
  }
});

test('FR_BACKUP_05 U8d_S9 a new place and switching off say that the old copies stay', async (t) => {
  const a = await s3(t, on);
  assert.doesNotMatch(a.text('#s3-keynote'), /stay/);
  for (const [field, value] of [['s3_prefix', 'other'], ['s3_bucket', 'other-bucket'], ['s3_endpoint', 'http://192.168.1.30:3900']]) {
    a.put(field, value);
    assert.match(a.text('#s3-keynote'), /Copies in the old place stay there, and the hub no longer removes them\. They hold password hashes, so delete them yourself\./, field);
    a.put(field, on[field]);
    assert.doesNotMatch(a.text('#s3-keynote'), /stay/, field);
  }
  a.put('s3_region', 'us-east-1');
  assert.doesNotMatch(a.text('#s3-keynote'), /stay/);
  await a.tick();
  assert.match(a.text('#s3-keynote'), /Copies already in S3 stay there until you delete them\./);
});

test('FR_BACKUP_05 U8d_S9 a secret the hub can no longer read is not said to be kept', async (t) => {
  const a = await s3(t, { ...on, s3_needs_reentry: true });
  assert.equal(a.$('#s3-s3_secret_key').placeholder, 'Type it again');
  assert.equal(a.text('#s3-keynote'), 'The saved secret key cannot be read any more. Type it again.');
});

test('FR_BACKUP_05 U8d_S9 only a save that makes the hub copy says that it copies', async (t) => {
  for (const [name, runs, field, value, says] of [
    ['the newest is there', [run('1', { s3_status: 'ok' })], 's3_region', 'us-east-1', false],
    ['no backup yet', [], 's3_region', 'us-east-1', false],
    ['none that can be used', [run('1', { error: 'verify_failed' })], 's3_region', 'us-east-1', false],
    ['the newest usable one is there', [run('2', { error: 'verify_failed' }), run('1', { s3_status: 'ok' })], 's3_region', 'us-east-1', false],
    ['the newest failed', [run('1', { s3_status: 'failed' })], 's3_region', 'us-east-1', true],
    ['another folder', [run('1', { s3_status: 'ok' })], 's3_prefix', 'other', true],
  ]) {
    const a = await s3(t, on, { runs });
    a.put(field, value);
    await a.saveS3();
    await until(() => /Saved/.test(a.toasts()), name);
    assert.equal(/copied now/.test(a.toasts()), says, name);
  }
});

const submitS3 = (a) => a.$('#s3-form').dispatchEvent(new a.app.window.Event('submit', { bubbles: true, cancelable: true }));

test('FR_BACKUP_01 U8d_S9 a key typed on while a save is on its way was not changed by anyone', async (t) => {
  let answer;
  const a = await s3(t, on);
  const save = a.hub.routes['PATCH /api/v1/backups/settings'];
  a.hub.routes['PATCH /api/v1/backups/settings'] = (init) => new Promise((resolve) => { answer = () => resolve(save(init)); });
  a.put('s3_access_key', 'GKTESTNEW');
  submitS3(a);
  await until(() => answer, 'the save on its way');
  a.put('s3_access_key', 'GKTESTNEW2');
  answer();
  await until(() => /Saved/.test(a.toasts()) && !a.held(), 'saved');
  assert.doesNotMatch(a.text('#bk-offsite'), /changed meanwhile/);
});

test('FR_BACKUP_05 U8d_S9 a refusal of what was on the page before an edit is not put under the new value', async (t) => {
  let answer;
  const a = await s3(t, on, { setup: (hub) => { hub.routes['POST /api/v1/backups/test-target'] = () => new Promise((resolve) => { answer = resolve; }); } });
  a.put('s3_endpoint', 'http://127.0.0.1:3900');
  await a.press('[data-act=s3test]');
  a.put('s3_endpoint', 'http://192.168.1.30:3900');
  a.$('#s3-s3_bucket').focus();
  answer(problem(422, 'target_blocked', { errors: [{ field: 's3_endpoint', code: 'invalid_format', message: 'The hub does not connect to this address.' }] }));
  await until(() => a.$('[data-act=s3test]').textContent === 'Test target', 'done');
  assert.equal(a.$('#s3-s3_endpoint-err'), null);
  assert.equal(a.app.document.activeElement.id, 's3-s3_bucket');
});

test('FR_BACKUP_01 U8d_S9 what is typed and then switched off can still be saved', async (t) => {
  const a = await s3(t);
  await typed(a);
  await a.tick();
  assert.match(a.text('.set-head'), /Not saved yet/);
  assert.ok(a.$('#s3-save'), 'a Save beside what is not saved');
  await a.press('#s3-save');
  await until(() => a.patches().length, 'saved');
  assert.equal(a.patches()[0].s3_enabled, undefined);
});

test('FR_HOST_03 U8d_H14 a command used on many servers names a few and counts the rest', async (t) => {
  const a = await hosts(t, (hub) => { hub.tokens = [command(1, { use_count: 200, hosts: Array.from({ length: 50 }, (_, i) => ({ id: `hst_${i}`, name: `app-${i}` })) })]; });
  assert.match(a.row('commands', 'hwe_TES1…').textContent, /Used by app-0, app-1, app-2, app-3, app-4 and 195 more/);
});

test('FR_HOST_01 U8d_H14 a dialog names a few servers and checks and counts the rest', async (t) => {
  const a = await hosts(t, (hub) => {
    hub.hosts = Array.from({ length: 30 }, (_, i) => host(`app-${i}`, { tags: [tag('tag_1', 'db')] }));
    hub.checks = Array.from({ length: 9 }, (_, i) => check(`c${i}`, { name: `Check ${i}`, host: null, group: { id: 'grp_1', name: 'Production' } }));
  });
  await a.click(a.button('groups', 'Production', 'Delete'));
  await a.ready();
  assert.match(a.said(), /Servers: app-0, app-1, app-2, app-3, app-4 and 25 more.*Checks: Check 0, Check 1, Check 2, Check 3, Check 4 and 4 more/);
  await a.press('#pp-no');
  await a.click(a.button('tags', 'db', 'Delete'));
  await a.ready();
  assert.match(a.said(), /It is taken off 30 servers: app-0, app-1, app-2, app-3, app-4 and 25 more/);
});

test('FR_BACKUP_05 U8d_V1 the page waits longer for a test than the hub may take over it', async (t) => {
  const seconds = (file, pattern) => Number(pattern.exec(readFileSync(path.join(root, file), 'utf8'))[1]);
  const probe = seconds('internal/backup/remote.go', /probeBudget = (\d+) \* time\.Second/);
  const resolve = seconds('internal/api/channels.go', /resolveTimeout = (\d+) \* time\.Second/);
  const a = await s3(t, on);
  a.app.run('const sent = STORE.request; STORE.request = (...ask) => { window.waited = ask[4]; return sent(...ask); };');
  await a.press('[data-act=s3test]');
  await until(() => /The test passed/.test(a.text('#s3-result')), 'the answer');
  assert.ok(a.app.window.waited > (resolve + probe + probe / 2) * 1000, String(a.app.window.waited));
});

const masked = (input, where) => {
  assert.deepEqual([input.type, input.classList.contains('m-secret'), input.getAttribute('autocomplete'), input.getAttribute('spellcheck')], ['text', true, 'off', 'false'], where);
};

test('FR_BACKUP_05 U8d_V2 no secret of a form is a password field a browser would offer to save as the sign-in', async (t) => {
  assert.match(readFileSync(path.join(root, 'web/static/css/app.css'), 'utf8'), /\.m-secret\{-webkit-text-security:disc\}/);
  const a = await s3(t, on);
  masked(a.$('#s3-s3_secret_key'), 'S3');
  assert.equal(a.all('#s3-form input[type=password]').length, 0);
  for (const [type, ids] of [['ntfy', ['access_token']], ['telegram', ['bot_token']], ['json', ['header_value']]]) {
    a.app.run('closeModal({instant: true}); openHubChannel(null)');
    await until(() => a.$('#ch-type'), 'the channel form');
    a.$('#ch-type').dataset.value = type;
    a.$('#ch-type').dispatchEvent(new a.app.window.CustomEvent('change', { bubbles: true }));
    await a.app.settle();
    for (const id of ids) masked(a.$(`#ch-${id}`), type);
    assert.equal(a.all('#modal-scrim input[type=password]').length, 0, type);
  }
});

test('FR_BACKUP_01 U8d_V4 a key typed for one address is not saved for another without a word', async (t) => {
  const a = await s3(t, on);
  a.put('s3_access_key', 'GKTESTFORTHEOLDPLACE');
  a.put('s3_secret_key', 'TESTSECRETTESTSECRET');
  assert.doesNotMatch(a.text('#bk-offsite'), /changed meanwhile/);
  a.hub.backup = { ...a.hub.backup, s3_endpoint: 'http://192.168.1.99:3900' };
  a.changed();
  await until(() => /Address was changed meanwhile to http:\/\/192\.168\.1\.99:3900\. Your key would be saved for it\./.test(a.text('#bk-offsite')), a.text('#bk-offsite'));
  a.hub.backup = { ...a.hub.backup, s3_bucket: 'another' };
  a.changed();
  await until(() => /Bucket was changed meanwhile to another\./.test(a.text('#bk-offsite')), a.text('#bk-offsite'));
  a.put('s3_access_key', '');
  a.put('s3_secret_key', '');
  a.changed();
  await until(() => !/changed meanwhile/.test(a.text('#bk-offsite')), 'no key left to save');
});

test('FR_BACKUP_01 U8d_V5 clearing the address and switching off takes S3 off the hub, keys and all', async (t) => {
  const a = await s3(t, on);
  await a.tick();
  a.put('s3_endpoint', '');
  a.put('s3_bucket', '');
  await a.saveS3();
  await until(() => a.patches().length, 'saved');
  assert.deepEqual(a.patches()[0], { s3_enabled: false, s3_endpoint: null, s3_bucket: null, s3_access_key: null, s3_secret_key: null });
  await until(() => /Saved/.test(a.toasts()), 'said');
});

test('FR_BACKUP_01 U8d_V6 a secret pasted with a space at its end is sent without it', async (t) => {
  const a = await s3(t, on);
  a.put('s3_secret_key', ' TESTSECRETTESTSECRET ');
  await a.saveS3();
  await until(() => a.patches().length, 'saved');
  assert.deepEqual(a.patches()[0], { s3_secret_key: 'TESTSECRETTESTSECRET' });
  await until(() => a.$('#s3-s3_secret_key').value === '', 'cleared');
});

test('FR_HOST_01 U8d_V7 renaming a group another admin deleted says so', async (t) => {
  const a = await hosts(t);
  await a.click(a.button('groups', 'Edge', 'Rename'));
  a.hub.groups = a.hub.groups.filter((g) => g.id !== edge.id);
  await a.name('Lab');
  await until(() => /That group was deleted meanwhile\./.test(a.text('#toasts')), a.text('#toasts'));
  await until(() => !a.row('groups', 'Edge'), 'the list read again');
  assert.equal(a.$('#ho-name'), null);
});

test('FR_BACKUP_09 U8d_V8 a refused request says to look at https, and a refused key at the bucket name', async (t) => {
  const a = await s3(t, on);
  assert.match(a.app.run('S3_FAILURES.http_4xx[1]'), /whether it starts with http:\/\/ or https:\/\/ as the storage expects/);
  assert.match(a.app.run('S3_FAILURES.access_denied[1]'), /and the bucket name\./);
});

test('FR_BACKUP_05 U8d_S10 an admin made a viewer keeps no typed S3 key in the page', async (t) => {
  const a = await s3(t, on);
  a.put('s3_secret_key', 'TESTSECRETTESTSECRET');
  a.hub.role = 'viewer';
  a.changed();
  await until(() => a.app.run('!CAN_WRITE'), 'the new role');
  assert.equal(a.app.run('JSON.stringify(OFF.draft)'), '{}');
  assert.doesNotMatch(a.app.document.body.innerHTML, /TESTSECRET/);
});
