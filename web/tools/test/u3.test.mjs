import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, fakeHub, host, problem } from './fakehub.mjs';

const EVIL = '<img src=x onerror=alert(1)>';
const rows = (app) => [...app.document.querySelectorAll('tr.row .hn-t')].map((e) => e.textContent);
const $ = (app, selector) => app.document.querySelector(selector);
const modal = (app) => $(app, '#modal-scrim:not([hidden]):not([data-leave]) .modal');
const modalText = (app) => modal(app)?.textContent ?? '';
const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const calls = (hub, key) => hub.calls.filter((c) => c.key === key);

async function open(t, more = {}, url) {
  const hub = fakeHub(more);
  Object.assign(hub.onboarding, more.onboarding);
  const app = await release(t, hub, url ? { url } : {});
  app.window.Date = Date;
  await until(() => $(app, 'tr.row, .empty-page'), 'the overview');
  return { hub, app };
}

test('FR_UI_01 rows and addresses use the host id, the name is what is shown', async (t) => {
  const { hub, app } = await open(t);
  const row = $(app, 'tr.row');
  assert.equal(row.dataset.arg, 'hst_web-1');
  row.click();
  await until(() => $(app, '.detail h1'), 'the detail');
  assert.equal(app.window.location.hash, '#/overview/hst_web-1');
  assert.equal($(app, '.detail h1').textContent, 'web-1');
  hub.hosts = [host('web-1', { name: 'renamed' })];
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', edited: true });
  await until(() => $(app, '.detail h1').textContent === 'renamed', 'the new name');
  assert.equal(app.window.location.hash, '#/overview/hst_web-1');
  assert.match($(app, '#top').textContent, /renamed/);
  assert.doesNotMatch(app.document.body.textContent, /hst_/);
});

test('FR_METRIC_07 the KPIs leave paused hosts out, as GET /hosts/summary does', async (t) => {
  const hosts = [host('a'), host('b', { status: 'warn' }), host('c', { status: 'paused', paused: true }), host('d', { status: 'pending', presence: { state: 'never_seen' }, latest: null })];
  const { app } = await open(t, { hosts });
  const values = () => [...app.document.querySelectorAll('.strip .stat .v')].map((v) => v.textContent);
  assert.deepEqual(values(), ['31 paused', '1', '1', '0', '12%', '16Mb/s']);
  assert.equal($(app, '.strip .stat .v small').textContent, '1 paused');
});

test('FR_UI_13 U3_5 the order never moves by itself, and a button sorts again', async (t) => {
  const hosts = [host('a'), host('b'), host('c')];
  const { hub, app } = await open(t, { hosts });
  assert.deepEqual(rows(app), ['a', 'b', 'c']);
  assert.equal($(app, '.sort-at'), null);
  const first = $(app, 'tr.row');
  first.focus();
  hub.push('host.updated', { host_id: 'hst_c', status: 'crit', status_reason: 'No heartbeat since 10:00', presence_state: 'offline', latest: null });
  await until(() => $(app, '.sort-at'), 'the re-sort button');
  assert.deepEqual(rows(app), ['a', 'b', 'c']);
  assert.equal(app.document.activeElement.dataset.arg, 'hst_a');
  $(app, '.sort-at').click();
  assert.deepEqual(rows(app), ['c', 'a', 'b']);
  assert.equal($(app, '.sort-at'), null);
});

test('FR_SETUP_06 U3_8 the first steps of a release show only what can be done, and dismissing is kept by the hub', async (t) => {
  const { hub, app } = await open(t, { hosts: [] });
  assert.match(app.view(), /No hosts yet/);
  assert.match(app.view(), /First steps0 of 4 done/);
  assert.match(app.view(), /Set up a channel and send a test.*Add a heartbeat URL/);
  assert.match(app.view(), /Back up to S3 and run Back up now/);
  assert.equal(app.document.querySelectorAll('[data-act=addhost]').length, 2);
  hub.hosts = [host('web-1')];
  hub.onboarding.host_added = true;
  hub.push('host.created', { host_id: 'hst_web-1', name: 'web-1', status: 'ok' });
  await until(() => app.view().includes('1 of 4 done'), 'the host ticked');
  hub.onboarding.channel_tested = true;
  hub.onboarding.heartbeat_configured = true;
  hub.onboarding.s3_configured = true;
  hub.onboarding.backup_succeeded = true;
  hub.push('hub.status_changed', {});
  await until(() => app.view().includes('All set'), 'all set');
  $(app, '[data-act=dismisssteps]').click();
  await until(() => !app.view().includes('All set'), 'the card gone');
  assert.deepEqual(calls(hub, 'PATCH /api/v1/me')[0].body, { onboarding_dismissed: true });
});

test('FR_SETUP_06 a finished list is not shown on a later load, and a viewer never sees it', async (t) => {
  const done = await open(t, { tested: true, heartbeat: true, onboarding: { s3_configured: true, backup_succeeded: true } });
  assert.equal($(done.app, '.steps'), null);
  const viewer = await open(t, { hosts: [], role: 'viewer' });
  assert.equal($(viewer.app, '.steps, [data-act=addhost]'), null);
  assert.match(viewer.app.view(), /Ask them to open Add host/);
});

test('FR_UI_01 the table draws a 24 h CPU line per host from the sparklines endpoint', async (t) => {
  const { hub, app } = await open(t);
  await until(() => $(app, '.spark-cell path[d^="M"]'), 'the line');
  assert.match(calls(hub, 'GET /api/v1/metrics/sparklines')[0].search, /metric=cpu_pct&range=24h&points=40/);
});

test('FR_UI_13 O_9 a host that waits or is paused is not drawn as a dead one', async (t) => {
  const hosts = [host('p', { status: 'pending', presence: { state: 'never_seen' }, latest: null }), host('s', { status: 'paused', paused: true }), host('d', { status: 'crit', status_reason: 'No heartbeat since 10:00', presence: { state: 'offline', last_seen_at: at(-420_000) }, latest: null })];
  const { app } = await open(t, { hosts });
  assert.deepEqual([...app.document.querySelectorAll('.nohb')].map((e) => [e.classList.contains('quiet'), e.textContent.split('last report')[0]]), [[false, 'No heartbeat · 7 min'], [true, 'Waiting for first heartbeat'], [true, 'Paused']]);
});


async function openHost(t, more = {}) {
  const made = await open(t, more);
  $(made.app, 'tr.row').click();
  await until(() => $(made.app, '.detail path[data-m="cpu-line"][d^="M"]') || made.app.view().includes('No data'), 'the chart');
  return made;
}

test('FR_METRIC_06 U3_7 the chart shows what GET series answers, gaps as gaps, and each point says its value', async (t) => {
  const { hub, app } = await open(t);
  hub.series = (id, range) => Array.from({ length: { '1h': 60, '24h': 96, '7d': 84 }[range] }, (_, i) => (i > 20 && i < 40 ? null : 42.25));
  hub.noDataSince = at(-600_000);
  $(app, 'tr.row').click();
  await until(() => $(app, '.detail path[data-m="cpu-line"][d^="M"]'), 'the chart');
  assert.equal($(app, 'path[data-m="cpu-line"]').getAttribute('d').match(/M/g).length, 2);
  const tips = [...app.document.querySelectorAll('.tips i')].map((e) => e.dataset.tip);
  assert.equal(tips.length, 96);
  assert.deepEqual([tips[0], tips[30]], ['CPU 42.3% · Memory 42.3%', 'No data']);
  assert.match(app.view(), /No data since \d\d:\d\d/);
  assert.equal(calls(hub, 'GET /api/v1/hosts/hst_web-1/series').length, 1);
  $(app, '[data-act=range][data-arg="7d"]').click();
  await until(() => app.view().includes('last 7 days'), 'the week');
  assert.match(calls(hub, 'GET /api/v1/hosts/hst_web-1/series')[1].search, /range=7d/);
});

test('FR_METRIC_05 U3_7 a host that stopped after the last bucket has no empty band, one that stopped earlier has', async (t) => {
  const { hub, app } = await openHost(t);
  for (const [since, range, band] of [[at(60_000), '7d', false], [at(-600_000), '1h', true]]) {
    hub.noDataSince = since;
    $(app, `[data-act=range][data-arg="${range}"]`).click();
    await until(() => app.view().includes(range === '7d' ? 'last 7 days' : 'last hour'), range);
    assert.equal(!!$(app, '.lg-zone'), band, range);
  }
});

test('FR_METRIC_06 U3_7 gaps in either direction, the empty band and the midnight label sit where the hub says', async (t) => {
  const { app } = await openHost(t, { settings: { timezone: 'Asia/Tokyo' } });
  const from = Date.parse('2026-12-20T09:00:00Z'), iso = (ms) => new Date(ms).toISOString(), row = (...values) => [...Array(92).fill(null), ...values];
  const series = [['cpu_pct', row(1, 2, null, null)], ['mem_used_pct', row(1, 2, null, null)], ['net_rx_bps', row(1e6, null, null, null)], ['net_tx_bps', row(1e6, 1e6, null, null)]].map(([metric, avg]) => ({ metric, avg }));
  app.window.answer = { series: { range: '24h', from: iso(from), to: iso(from + 86400_000), buckets: Array.from({ length: 96 }, (_, i) => iso(from + i * 900_000)), no_data_since: iso(from + 64800_000), series } };
  const chart = JSON.parse(app.run('STORE.state.screen = {key: `host/${HOSTS[0].id}/24h`, data: answer, error: null}; JSON.stringify(hostHistory(HOSTS[0]))'));
  assert.deepEqual(chart.net.slice(92), [90, 45, null, null]);
  assert.deepEqual(chart.lost, { x: 0.75, at: '12:00' });
  assert.deepEqual(chart.ticks, [[2 / 24, '20:00'], [6 / 24, 'Mon'], [10 / 24, '04:00'], [14 / 24, '08:00'], [18 / 24, '12:00']]);
  assert.equal(chart.note, '');
});

test('FR_METRIC_06 the hour is read again every 30 seconds', async (t) => {
  const { hub, app } = await openHost(t);
  $(app, '[data-act=range][data-arg="1h"]').click();
  await until(() => app.view().includes('last hour'), 'the hour');
  const asked = () => calls(hub, 'GET /api/v1/hosts/hst_web-1/series').length;
  const before = asked();
  const now = Date.now();
  t.mock.timers.enable({ apis: ['Date'], now: now + 29_000 });
  app.window.Date = Date;
  app.run('STORE.tick()');
  assert.equal(asked(), before);
  t.mock.timers.setTime(now + 31_000);
  app.run('STORE.tick()');
  assert.equal(asked(), before + 1);
});

test('FR_METRIC_06 U3_7 a new host, a single point and an empty range say so instead of drawing a line', async (t) => {
  const { hub, app } = await open(t);
  hub.series = () => [...Array(95).fill(null), 7];
  $(app, 'tr.row').click();
  await until(() => app.view().includes('Collecting data since'), 'the note');
  assert.match($(app, 'path[data-m="cpu-line"]').getAttribute('d'), /^M[\d.,]+h0$/);
  hub.series = () => Array(84).fill(null);
  $(app, '[data-act=range][data-arg="7d"]').click();
  await until(() => app.view().includes('last 7 days'), 'the week');
  assert.match(app.view(), /Collecting data since/);
  hub.hosts = [host('web-1', { created_at: at(-9 * 86400_000) })];
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', edited: true });
  await until(() => app.view().includes('No data in this range'), 'the empty note');
  assert.doesNotMatch(app.view(), /NaN|null|undefined/);
});

test('FR_UI_01 O_5 host detail holds no sample text, no restart and nothing that M1 cannot do', async (t) => {
  const events = [{ id: 1, ts: at(), kind: 'host_online', level: 'ok', host: { id: 'hst_web-1', name: 'web-1' }, text: 'web-1 is back' }];
  const { hub, app } = await openHost(t, { events });
  await until(() => app.view().includes('web-1 is back'), 'the events');
  assert.match(calls(hub, 'GET /api/v1/events').at(-1).search, /host_id=hst_web-1&since=/);
  assert.match(app.view(), /Needs the process collector/);
  assert.doesNotMatch(app.view(), /13:55|WIB|a day · full|All checks passing|Restart|Alert at/);
  assert.equal($(app, '[data-act=restartpop]'), null);
  assert.match(app.view(), /No external uptime checks attached to this host yet/);
  assert.equal($(app, '[data-act=chartalert]').textContent, 'Create alert');
});

test('FR_UI_01 an offline host says since when, from its last report', async (t) => {
  const hosts = [host('web-1', { status: 'crit', status_reason: 'No heartbeat since 10:00', presence: { state: 'offline', last_seen_at: at(-420_000) }, latest: null, cores: null, ram_total_bytes: null, os: null, region: null, provider: null, role: null, address: null })];
  const { app } = await openHost(t, { hosts });
  assert.match(app.view(), /Host unreachable/);
  assert.match(app.view(), /On the server, check systemctl status hostwatch-agent\./);
  assert.match(app.view(), /No heartbeat since 10:00/);
  assert.doesNotMatch(app.view(), /NaN|null|undefined/);
  assert.equal($(app, '[data-act=ssh]'), null);
});

test('FR_UI_01 U3_4 SSH copies the address, or selects it when the page has no clipboard', async (t) => {
  const { app } = await openHost(t);
  const copied = [];
  app.window.navigator.clipboard = undefined;
  app.document.execCommand = () => false;
  $(app, '[data-act=ssh]').click();
  await until(() => $(app, '.toast'), 'the toast');
  assert.match($(app, '.toast').textContent, /ssh 10\.0\.0\.1/);
  assert.match($(app, '.toast').textContent, /by hand/i);
  Object.defineProperty(app.window.navigator, 'clipboard', { value: { writeText: async (text) => copied.push(text) }, configurable: true });
  $(app, '[data-act=ssh]').click();
  await until(() => copied.length, 'the copy');
  assert.deepEqual(copied, ['ssh 10.0.0.1']);
});

test('FR_HOST_06 U3_9 pause, edit and delete go to the hub and show at once; delete asks first', async (t) => {
  const { hub, app } = await openHost(t, { settings: { public_url: 'https://hub.example.net' } });
  $(app, '[data-act=hostpause]').click();
  await until(() => $(app, '[data-act=hostpause]').textContent === 'Resume', 'paused');
  assert.deepEqual(calls(hub, 'PATCH /api/v1/hosts/hst_web-1')[0].body, { paused: true });
  await until(() => /Paused web-1\. Its agent keeps reporting; values are hidden meanwhile\./.test($(app, '#toasts').textContent), 'what pausing does');
  $(app, '[data-act=hostedit]').click();
  await until(() => $(app, '#he-name'), 'the form');
  $(app, '#he-name').value = 'db-9';
  $(app, '#he-role').value = '';
  $(app, '#he-save').click();
  await until(() => !modal(app) && $(app, '.detail h1').textContent === 'db-9', 'the saved name');
  assert.deepEqual(calls(hub, 'PATCH /api/v1/hosts/hst_web-1')[1].body, { name: 'db-9', role: null });
  $(app, '[data-act=hostedit]').click();
  await until(() => $(app, '#he-delete'), 'delete');
  $(app, '#he-delete').click();
  assert.match(modalText(app), /Delete db-9\?.*metrics.*events/s);
  assert.match(modalText(app), /curl -fsSL 'https:\/\/hub\.example\.net\/install\.sh' \| sudo sh -s -- --uninstall --purge/);
  assert.equal(calls(hub, 'DELETE /api/v1/hosts/hst_web-1').length, 0);
  $(app, '#he-delete-yes').click();
  await until(() => app.window.location.hash === '#/overview' && app.view().includes('No hosts yet'), 'gone');
});

test('FR_HOST_04 U3_9 Edit host sends the group and the tags only when they change, and never offers External', async (t) => {
  const { hub, app } = await openHost(t);
  const edit = async () => {
    $(app, '[data-act=hostedit]').click();
    await until(() => $(app, '#he-tags input'), 'the form');
  };
  await edit();
  assert.deepEqual(JSON.parse($(app, '#he-group').dataset.opts).map((o) => o.value), ['grp_0', 'grp_1']);
  $(app, '#he-save').click();
  await until(() => !modal(app), 'closed');
  assert.equal(calls(hub, 'PATCH /api/v1/hosts/hst_web-1').length, 0);
  await edit();
  $(app, '#he-group').dataset.value = 'grp_0';
  $(app, '#he-tags input').checked = true;
  $(app, '#he-save').click();
  await until(() => !modal(app), 'saved');
  assert.deepEqual(calls(hub, 'PATCH /api/v1/hosts/hst_web-1')[0].body, { group_id: 'grp_0', tag_ids: ['tag_1'] });
});

test('FR_HOST_04 a taken name is said under the field and the form stays', async (t) => {
  const { hub, app } = await openHost(t);
  hub.routes['PATCH /api/v1/hosts/hst_web-1'] = () => problem(409, 'host_name_taken', { detail: 'Another host has that name.' });
  $(app, '[data-act=hostedit]').click();
  await until(() => $(app, '#he-name'), 'the form');
  $(app, '#he-name').value = 'other';
  $(app, '#he-save').click();
  await until(() => $(app, '#he-name-err'), 'the message');
  assert.equal($(app, '#he-name-err').textContent, 'Another host has that name.');
});

test('FR_HOST_07 U3_9 a host deleted elsewhere leaves this tab with a word about it', async (t) => {
  const { hub, app } = await openHost(t);
  hub.hosts = [];
  hub.push('host.deleted', { host_id: 'hst_web-1' });
  await until(() => app.window.location.hash === '#/overview', 'back to the list');
  assert.match($(app, '#toasts').textContent, /web-1 was deleted/);
  assert.deepEqual(app.errors, []);
});

test('FR_HOST_07 U3_9 a host deleted while another page is open is said once, by its name', async (t) => {
  const { hub, app } = await openHost(t, { hosts: [host('web-1'), host('z')] });
  await app.go('#/settings');
  hub.hosts = [host('z')];
  hub.push('host.deleted', { host_id: 'hst_web-1' });
  await until(() => $(app, '.toast'), 'the toast');
  for (let i = 0; i < 3; i++) {
    hub.push('host.updated', { host_id: 'hst_z', status: 'ok', presence_state: 'online', latest: host('z').latest });
    await pause(50);
  }
  assert.deepEqual([...app.document.querySelectorAll('.t-msg')].map((e) => e.textContent), ['web-1 was deleted']);
  assert.equal(app.window.location.hash, '#/settings');
  assert.doesNotMatch($(app, '#side').innerHTML, /hst_web-1/);
});

test('FR_METRIC_05 a host that reports without a CPU value yet is not listed as offline', async (t) => {
  const { app } = await open(t, { hosts: [host('web-1', { latest: { ...host('x').latest, cpu_pct: null } })] });
  $(app, 'tr.row').click();
  await until(() => $(app, '.host .mini'), 'the list');
  assert.equal($(app, '.host .mini').textContent, '—');
});

test('FR_UI_04 U3_7 a range that cannot be loaded says so instead of showing the last one', async (t) => {
  const { hub, app } = await openHost(t);
  hub.series = () => { throw new Error('down'); };
  $(app, '[data-act=range][data-arg="7d"]').click();
  await until(() => app.view().includes('Could not load the history'), 'the message');
  assert.match(app.view(), /last 7 days/);
});

test('FR_UI_01 typed changes survive Delete host followed by Keep host', async (t) => {
  const { app } = await openHost(t);
  $(app, '[data-act=hostedit]').click();
  await until(() => $(app, '#he-role'), 'the form');
  $(app, '#he-role').value = 'typed';
  $(app, '#he-delete').click();
  $(app, '#he-keep').click();
  assert.equal($(app, '#he-role').value, 'typed');
  assert.equal(app.document.activeElement.id, 'he-name');
});

test('FR_UI_02 U3_9 a viewer of a host sees no way to change it', async (t) => {
  const { app } = await openHost(t, { role: 'viewer' });
  assert.equal($(app, '[data-act=hostpause], [data-act=hostedit], [data-act=addhost]'), null);
});

async function addHost(t, more = {}) {
  const made = await open(t, { hosts: [], ...more });
  const trigger = $(made.app, '#top [data-act=addhost]');
  trigger.focus();
  trigger.click();
  await until(() => $(made.app, '#ah-create:not([disabled])'), 'the options');
  return { ...made, trigger };
}
const create = async (app) => {
  $(app, '#ah-create').click();
  await until(() => $(app, '#ah-code'), 'the command');
};

test('FR_UI_05 U3_1 options first, then one command; nothing is asked of the hub before Create', async (t) => {
  const { hub, app } = await addHost(t);
  assert.equal(calls(hub, 'POST /api/v1/enrollment-tokens').length, 0);
  assert.doesNotMatch(modalText(app), /Hostname|Simulate|External/);
  assert.equal($(app, '#ah-ping').checked, false);
  assert.equal($(app, '#ah-grp').dataset.value, 'grp_0');
  $(app, '#ah-ttl [data-v="86400"]').click();
  $(app, '#ah-tags input').checked = true;
  await create(app);
  assert.deepEqual(calls(hub, 'POST /api/v1/enrollment-tokens')[0].body, { default_group_id: 'grp_0', default_tag_ids: ['tag_1'], ttl_seconds: 86400 });
  assert.match($(app, '#ah-code').textContent, /--token hwe_TESTTESTTEST1/);
  assert.equal(app.document.activeElement.id, 'ah-copy');
  assert.match(modalText(app), /shown only once/);
  assert.match($(app, '#ah-wait [role=status]').textContent, /Waiting for agent heartbeat/);
  $(app, '#ah-seg [data-m=docker_compose]').click();
  assert.match($(app, '#ah-code').textContent, /HW_TOKEN: 'hwe_TESTTESTTEST1'/);
});

test('FR_UI_05 AC_SEC_18 U3_3 every http public URL warns, https does not', async (t) => {
  for (const [url, warns] of [['http://192.168.1.5:8080', true], ['http://hub.example.net', true], ['https://hub.example.net', false]]) {
    const { hub, app } = await addHost(t);
    hub.publicUrl = url;
    await create(app);
    assert.equal(/as root/.test(modal(app).querySelector('.m-warn')?.textContent ?? ''), warns, url);
  }
});

test('FR_HOST_03 U3_3 an empty public URL points to Settings, too many commands say when to try again', async (t) => {
  const { hub, app } = await addHost(t);
  hub.routes['POST /api/v1/enrollment-tokens'] = () => problem(422, 'invalid_config', { detail: 'Set public_url in Settings before you add a host.' });
  $(app, '#ah-create').click();
  await until(() => modal(app).querySelector('.m-err a[href="#/settings/hub"]'), 'the way to Settings');
  assert.match(modalText(app), /public URL/);
  hub.routes['POST /api/v1/enrollment-tokens'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '600' });
  $(app, '#ah-create').click();
  await until(() => /10 min/.test(modalText(app)), 'the wait');
});

test('FR_UI_05 U3_2 it says who enrolled, then turns green when the host reports', async (t) => {
  const { hub, app } = await addHost(t);
  await create(app);
  Object.assign(hub.tokens[0], { use_count: 1, hosts: [{ id: 'hst_a', name: 'app-1', status: 'pending', first_seen_at: null }] });
  await until(() => /app-1 enrolled. Waiting for first heartbeat/.test(modalText(app)), 'enrolled');
  Object.assign(hub.tokens[0], { use_count: 2, hosts: [{ id: 'hst_b', name: 'app-2', status: 'pending', first_seen_at: null }, { id: 'hst_a', name: 'app-1', status: 'ok', first_seen_at: at() }] });
  await until(() => /app-1 is reporting/.test(modalText(app)), 'connected');
  assert.match(modalText(app), /app-2 enrolled. Waiting for first heartbeat/);
  assert.ok(modal(app).querySelector('#ah-wait .si.ok'));
});

test('FR_UI_05 U3_2 after 60 seconds it names the causes, different ones once enrolled', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  const { hub, app } = await addHost(t);
  await create(app);
  t.mock.timers.tick(61_000);
  await until(() => /firewall/i.test(modalText(app)), 'the causes');
  assert.match(modalText(app), /healthz/);
  assert.match(modalText(app), /x86_64/);
  Object.assign(hub.tokens[0], { use_count: 1, hosts: [{ id: 'hst_a', name: 'app-1', status: 'pending', first_seen_at: null }] });
  await until(() => /hw agent status/.test(modalText(app)), 'the other causes');
  assert.doesNotMatch(modalText(app), /healthz/);
});

test('FR_UI_05 U3_2 an expired or revoked command says so and offers a new one', async (t) => {
  for (const [status, words] of [['expired', /This command expired at \d\d:\d\d/], ['revoked', /This command was revoked/]]) {
    const { hub, app } = await addHost(t);
    await create(app);
    hub.tokens[0].status = status;
    await until(() => words.test(modalText(app)), status);
    for (const gone of ['#ah-code', '#ah-seg', '#ah-secret', '#ah-copy']) assert.ok($(app, gone).closest('[hidden]'), gone);
    assert.ok($(app, '#ah-done').classList.contains('primary'));
    $(app, '#ah-again').click();
    await until(() => $(app, '#ah-create'), 'the options again');
  }
});

test('FR_UI_05 U3_2 a host that enrolled in time still turns green after the command expired', async (t) => {
  const { hub, app } = await addHost(t);
  await create(app);
  Object.assign(hub.tokens[0], { status: 'expired', use_count: 1, hosts: [{ id: 'hst_a', name: 'app-1', status: 'pending', first_seen_at: null }] });
  await until(() => /app-1 enrolled. Waiting for first heartbeat/.test(modalText(app)), 'enrolled');
  hub.tokens[0].hosts[0].first_seen_at = at();
  await until(() => /app-1 is reporting/.test(modalText(app)), 'connected');
  $(app, '#ah-change').click();
  $(app, '#ah-cancel').click();
  assert.match(modalText(app), /app-1 is reporting/);
});

test('FR_UI_05 U3_2 a command that arrives after the dialog was closed is revoked, because nobody saw it', async (t) => {
  const { hub, app } = await addHost(t);
  $(app, '#ah-create').click();
  app.run('closeModal({instant: true})');
  await until(() => hub.tokens[0]?.status === 'revoked', 'the unseen command revoked');
  assert.equal(modal(app), null);
});

test('FR_UI_05 Change options makes a new command and then revokes the old one', async (t) => {
  const { hub, app } = await addHost(t);
  await create(app);
  $(app, '#ah-change').click();
  assert.match(modalText(app), /stops working/);
  assert.equal(app.document.activeElement, $(app, '.msel-btn'));
  assert.equal(hub.tokens[0].status, 'active');
  await create(app);
  await until(() => hub.tokens[0].status === 'revoked', 'the old one revoked');
  assert.match($(app, '#ah-code').textContent, /hwe_TESTTESTTEST2/);
});

test('FR_UI_05 U3_2 U3_11 closing gives focus back, stops asking and forgets the token', async (t) => {
  const { hub, app, trigger } = await addHost(t);
  await create(app);
  hub.hosts = [host('web-1')];
  hub.push('host.created', { host_id: 'hst_web-1', name: 'web-1', status: 'ok' });
  await until(() => !trigger.isConnected, 'the page under the dialog drawn again');
  app.document.dispatchEvent(new app.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert.equal(modal(app), null);
  assert.equal(app.document.activeElement, $(app, '#top [data-act=addhost]'));
  await pause(400);
  const asked = () => calls(hub, 'GET /api/v1/enrollment-tokens/tok_1').length;
  const before = asked();
  await pause(2500);
  assert.equal(asked(), before);
  $(app, '#top [data-act=addhost]').click();
  await until(() => $(app, '#ah-create'), 'the options');
  assert.doesNotMatch(app.document.body.innerHTML, /hwe_/);
});

test('FR_UI_14 AC_SEC_05 names of groups, tags and hosts are text in Add host and in the edit form', async (t) => {
  const groups = [{ id: 'grp_0', name: EVIL, is_system: true }];
  const { hub, app } = await openHost(t);
  hub.groups = groups;
  hub.tags = [{ id: 't', name: EVIL }];
  $(app, '[data-act=hostedit]').click();
  await until(() => modalText(app).includes(EVIL), 'the form');
  app.run('closeModal({instant: true}); openAddHost()');
  await until(() => modalText(app).includes(EVIL), 'add host');
  await create(app);
  Object.assign(hub.tokens[0], { use_count: 1, hosts: [{ id: 'h', name: EVIL, status: 'ok', first_seen_at: at() }] });
  await until(() => modalText(app).includes(EVIL), 'the host');
  assert.equal(app.document.querySelector('img'), null);
});

test('FR_UI_05 L_3 Copy command is the main button until the command is copied, then Done is, and neither moves', async (t) => {
  const { app } = await addHost(t);
  await create(app);
  const main = () => [...modal(app).querySelectorAll('.m-foot button')].map((b) => [b.id, b.classList.contains('primary')]);
  const before = [['ah-change', false], ['ah-copy', true], ['ah-done', false]];
  const after = [['ah-change', false], ['ah-copy', false], ['ah-done', true]];
  app.document.execCommand = () => false;
  $(app, '#ah-copy').click();
  await until(() => /Press/.test($(app, '#ah-copy').textContent), 'the hint');
  assert.deepEqual(main(), before);
  Object.defineProperty(app.window.navigator, 'clipboard', { value: { writeText: async () => {} }, configurable: true });
  $(app, '#ah-copy').click();
  await until(() => $(app, '#ah-done').classList.contains('primary'), 'Done as the main button');
  assert.deepEqual(main(), after);
  $(app, '#ah-change').click();
  $(app, '#ah-cancel').click();
  assert.deepEqual(main(), after);
  $(app, '#ah-change').click();
  await create(app);
  assert.deepEqual(main(), before);
  $(app, '#ah-code').dispatchEvent(new app.window.Event('copy', { bubbles: true }));
  assert.deepEqual(main(), after);
  $(app, '#ah-seg [data-m=docker_compose]').click();
  assert.deepEqual(main(), before);
  $(app, '#ah-seg [data-m=one_liner]').click();
  assert.deepEqual(main(), after);
});

test('FR_UI_05 L_4 a command with a loopback hub address says that other machines cannot reach it, in the words of setup', async (t) => {
  for (const [url, warns] of [['http://127.0.0.1:8080', true], ['http://localhost:8080', true], ['https://[::1]:8443', true], ['http://192.168.1.5:8080', false], ['https://hub.example.net', false]]) {
    const { hub, app } = await addHost(t);
    hub.publicUrl = url;
    await create(app);
    assert.equal(/Other machines cannot reach this address, it only works on the hub machine\./.test(modalText(app)), warns, url);
    assert.equal(modalText(app).includes(`The hub’s public URL is ${url}. To change it, open Settings, Hub.`), warns, url);
  }
});

test('FR_METRIC_07 the Hosts card says nothing about paused hosts when there is none', async (t) => {
  const { app } = await open(t);
  assert.equal($(app, '.strip .stat .v').textContent, '1');
});

test('FR_METRIC_07 L_5 traffic under 1 Mb/s is shown in kb/s, not as nothing', async (t) => {
  const quiet = host('web-1');
  quiet.latest = { ...quiet.latest, net_rx_bps: 25_000, net_tx_bps: 12_500 };
  const { hub, app } = await open(t, { hosts: [quiet] });
  const egress = () => [...app.document.querySelectorAll('.strip .stat .v')].at(-1).textContent;
  const cell = () => $(app, '[data-live="h-net-hst_web-1"]').textContent;
  assert.deepEqual([cell(), egress()], ['300 kb/s', '100kb/s']);
  $(app, 'tr.row').click();
  await until(() => $(app, '[data-live=hd-net]'), 'the detail');
  const card = () => $(app, '[data-live=hd-net]').closest('.card');
  assert.match(card().textContent, /300kb\/sin 200 kb\/s · out 100 kb\/s/);
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest: { ...quiet.latest, sampled_at: at(1000), net_rx_bps: 250_000, net_tx_bps: 250_000 } });
  await until(() => /4Mb\/sin 2 Mb\/s · out 2 Mb\/s/.test(card().textContent), 'the other unit');
});

test('FR_METRIC_06 L_8 axis labels stand at their real time when the hub zone changes its clock inside the range', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.parse('2026-11-01T20:00:00Z') });
  const { app } = await openHost(t, { settings: { timezone: 'America/New_York' } });
  const label = [...app.document.querySelectorAll('.xaxis span')].find((s) => s.textContent === '04:00');
  assert.equal(label.style.left, '54.17%');
});

test('FR_METRIC_05 L_9 an online host without recent samples reads the same in the table and in the list', async (t) => {
  const { app } = await open(t, { hosts: [host('a', { latest: null })] });
  assert.equal($(app, '.nohb').textContent.split('last report')[0], 'No data');
  $(app, 'tr.row').click();
  await until(() => $(app, '.hlist .offline'), 'the list');
  assert.equal($(app, '.hlist .offline').textContent, 'No data');
});

test('FR_UI_01 L_6 the Region column does not show the provider as a region', async (t) => {
  const { app } = await open(t, { hosts: [host('a', { region: null }), host('b', { provider: null })] });
  assert.deepEqual([...app.document.querySelectorAll('tr.row')].map((r) => r.children[2].textContent), ['', 'Jakarta']);
  $(app, 'tr.row').click();
  await until(() => $(app, '.hlist .meta'), 'the list');
  assert.equal($(app, '.hlist .meta').textContent, 'web');
});

test('FR_AGENT_12 N_1 host detail says how far the agent clock is off and to turn on NTP', async (t) => {
  for (const [skew, skewed, words] of [
    [-400_000, true, /This server’s clock is 6 min behind the hub’s\. Its readings are moved to the hub’s time\. Turn on NTP there \(systemd-timesyncd or chrony\)\./],
    [900_000, true, /15 min ahead of the hub’s\. The hub refuses readings from that far ahead\. Turn on NTP/],
    [400_000, true, /6 min ahead of the hub’s\. Its readings are moved/],
    [100_000, false, null],
  ]) {
    const hosts = [host('web-1', { presence: { state: 'online', last_seen_at: at(), clock_skewed: skewed, clock_skew_ms: skew } })];
    const { app } = await openHost(t, { hosts });
    const note = $(app, '.detail .m-warn');
    if (words) assert.match(note.textContent, words, String(skew));
    else assert.equal(note, null);
    assert.equal($(app, '.detail .badge'), null);
  }
});

test('FR_METRIC_05 N_3 the memory card counts used bytes from the sample, not from a rounded total', async (t) => {
  const web = host('web-1', { ram_total_bytes: Math.round(15.34 * 2 ** 30) });
  web.latest = { ...web.latest, mem_used_pct: 66.3, mem_total_bytes: Math.round(15.34 * 2 ** 30), mem_available_bytes: Math.round(5.17 * 2 ** 30) };
  const { hub, app } = await openHost(t, { hosts: [web] });
  const card = () => $(app, '[data-live=hd-memgb]').closest('.card').textContent;
  assert.match(card(), /10\.2 of 15\.3 GB used/);
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest: { ...web.latest, sampled_at: at(1000), mem_available_bytes: Math.round(3.34 * 2 ** 30), mem_used_pct: 78.2 } });
  await until(() => /12\.0 of 15\.3 GB used/.test(card()), 'the next sample');
});

test('FR_UI_05 N_8 a command that stopped working after a server used it is gone too', async (t) => {
  const { hub, app } = await addHost(t);
  await create(app);
  assert.equal($(app, '#ah-code').closest('[hidden]'), null);
  Object.assign(hub.tokens[0], { status: 'expired', use_count: 1, hosts: [{ id: 'h', name: 'app-1', status: 'ok', first_seen_at: at() }] });
  await until(() => $(app, '#ah-code').closest('[hidden]'), 'the command gone');
  assert.match(modalText(app), /app-1 is reporting/);
  assert.match(modalText(app), /This command no longer works/);
});

test('FR_UI_05 N_9 the pills of a dialog are watched for a new size, as the pills of a page are', async (t) => {
  const { app } = await open(t, { hosts: [] });
  app.run('window.watched = []; pillRO.observe = (group) => window.watched.push(group.id)');
  $(app, '#top [data-act=addhost]').click();
  await until(() => $(app, '#ah-create:not([disabled])'), 'the options');
  await create(app);
  assert.deepEqual(['ah-ttl', 'ah-seg'].filter((id) => app.window.watched.includes(id)), ['ah-ttl', 'ah-seg']);
});

test('FR_METRIC_07 traffic a hair under 1 Mb/s reads as 1 Mb/s, not as 1000 kb/s', async (t) => {
  const web = host('web-1');
  web.latest = { ...web.latest, net_rx_bps: 124_990, net_tx_bps: 0 };
  const { app } = await open(t, { hosts: [web] });
  assert.equal($(app, '[data-live="h-net-hst_web-1"]').textContent, '1 Mb/s');
});

test('FR_UI_05 ARY133_2 the copy button in the box of the command makes Done the main button too', async (t) => {
  const { app } = await addHost(t);
  await create(app);
  Object.defineProperty(app.window.navigator, 'clipboard', { value: { writeText: async () => {} }, configurable: true });
  modal(app).querySelector('.cp-btn').click();
  await until(() => $(app, '#ah-done').classList.contains('primary'), 'Done as the main button');
});
