import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { release, until } from './harness.mjs';
import { at, channel, check, fakeHub, maintenance, problem } from './fakehub.mjs';
import { calls, defaults, json, pause } from './fakebackups.mjs';

const HUB = '#/settings/hub';
const PATCH = 'PATCH /api/v1/hub/settings';
const spec = readFileSync(new URL('../../../spec/openapi.yaml', import.meta.url), 'utf8');
const patchSchema = /\n    HubSettingsPatch:\n([\s\S]*?)\n      additionalProperties: false/.exec(spec)[1];
const contract = Object.fromEntries(patchSchema.split(/\n(?=        \w+:\n)/).slice(1).map((block) => [
  /^ {8}(\w+):/.exec(block)[1],
  { min: Number(/\n          minimum: (\d+)/.exec(block)?.[1] ?? NaN), max: Number(/\n          maximum: (\d+)/.exec(block)?.[1] ?? NaN), block },
]));

const full = () => ({
  public_url: 'http://hub.test', timezone: 'Asia/Tokyo', on_call_label: null, agent_interval_seconds: 15, enrollment_token_ttl_seconds: 3600,
  startup_grace_intervals: 4, restore_grace_seconds: 600, max_hosts: 200, allow_private_targets: false, session_idle_hours: 168,
  session_absolute_hours: 720, invite_ttl_hours: 168, group_wait_seconds: 30, group_interval_seconds: 300, quiet_enabled: true,
  quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00', heartbeat_url_set: false, heartbeat_needs_reentry: false,
  retention_samples_hours: 48, retention_disk_points_hours: 72, retention_rollup_1m_days: 14, retention_rollup_1h_days: 90,
  retention_check_results_days: 7, retention_check_rollups_days: 120, retention_events_days: 7, retention_audit_days: 365,
  retention_incident_days: 365, updated_at: at(),
});

async function open(t, { settings = {}, hash = HUB, warnings = [], backup = {}, setup, url, ...more } = {}) {
  const hub = fakeHub(more);
  hub.settings = { ...full(), ...settings };
  hub.backup = { ...defaults(), ...backup };
  hub.routes['GET /api/v1/backups/settings'] = () => json(hub.backup);
  hub.routes['GET /api/v1/backups'] = () => json({ items: [], next_cursor: null });
  hub.routes[PATCH] = (init) => json({ settings: Object.assign(hub.settings, JSON.parse(init.body)), warnings });
  setup?.(hub);
  const app = await release(t, hub, url ? { url } : undefined);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const type = (selector, value) => {
    const input = $(selector);
    if (input.type === 'checkbox') input.checked = value;
    else input.value = value;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
  };
  const press = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).click();
    await app.settle();
  };
  const held = (key) => $(`#hub-save-${key}`).getAttribute('aria-disabled') === 'true';
  const save = async (key) => {
    $(`[data-hub=${key}]`).dispatchEvent(new app.window.Event('submit', { bubbles: true, cancelable: true }));
    await app.settle();
  };
  const sent = () => calls(hub, PATCH).map((c) => c.body);
  const modal = () => ($('#modal-scrim').hidden ? '' : text('#modal-scrim'));
  const asked = () => until(() => $('#hub-yes') && modal(), 'the question');
  const confirm = async () => {
    await asked();
    await press('#hub-yes');
  };
  const toasts = () => all('.toast .t-msg').map((e) => e.textContent).join(' | ');
  const reread = async () => {
    const reads = calls(hub, 'GET /api/v1/hub/settings').length;
    hub.push('hub.status_changed', {});
    await until(() => calls(hub, 'GET /api/v1/hub/settings').length > reads, 'read again');
    await pause(100);
  };
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  if (hash === HUB && more.role !== 'viewer') await until(() => $('#hub-public_url'), 'the hub page');
  return { hub, app, $, all, text, type, press, held, save, sent, modal, asked, confirm, toasts, reread };
}

const tabs = (a) => a.all('#view .set-nav button').map((b) => b.textContent);
const current = (a) => a.$('#view .set-nav [aria-current=page]')?.textContent;
const USERS = '#/settings/users';

test('FR_UI_06 U8b_1 an admin has the sections that exist, each at its own address', async (t) => {
  const a = await open(t, { hash: '#/settings' });
  await until(() => a.text('.set-head h1') === 'Account', 'the first section');
  assert.deepEqual(tabs(a), ['Account', 'Users', 'Hosts', 'Hub', 'Backups', 'Appearance']);
  assert.equal(current(a), 'Account');
  assert.ok(a.$('[data-act=signout]'));
  for (const [name, hash, title] of [['Hub', HUB, 'Hub · Settings · hostwatch'], ['Appearance', '#/settings/appearance', 'Appearance · Settings · hostwatch'], ['Backups', '#/settings/backups', 'Backups · hostwatch']]) {
    await a.press(`#view .set-nav [data-arg=${name.toLowerCase()}]`);
    await until(() => a.text('.set-head h1') === name, name);
    assert.equal(a.app.window.location.hash, hash);
    assert.equal(current(a), name);
    assert.deepEqual(tabs(a), ['Account', 'Users', 'Hosts', 'Hub', 'Backups', 'Appearance']);
    assert.match(a.text('#top .crumb'), new RegExp(`Settings ?/ ?${name}`));
    assert.equal(a.app.document.title, title);
  }
  assert.ok(a.$('#bk-form'), 'the backups screen is in the frame with its form');
  await a.app.go('#/overview');
  await a.app.go('#/settings/appearance');
  assert.match(a.text('.set-head p'), /saved in this browser, not on the hub/);
  assert.equal(a.text('.set-head h1'), 'Appearance');
  assert.ok(a.$('[data-act=setmode]') && a.$('[data-act=sethint]'));
  await a.app.go('#/overview');
  await a.press('#side .nav-i[data-arg=settings]');
  await until(() => a.app.window.location.hash === '#/settings/appearance', 'Settings remembers its section');
});

test('FR_UI_06 U8b_1 a viewer has Account and Appearance, and the hub page is not shown by its address', async (t) => {
  const a = await open(t, { role: 'viewer', settings: {}, hash: HUB });
  await until(() => a.text('.set-head h1') === 'Account', 'the account page');
  assert.deepEqual(tabs(a), ['Account', 'Appearance']);
  assert.equal(a.$('#hub-public_url'), null);
  assert.equal(a.$('[data-hub]'), null);
});

test('FR_HUB_06 U8b_2 every setting the contract lets an admin change has a control, here or in Alert rules', async (t) => {
  const a = await open(t);
  const sheet = { quiet_enabled: '#q-on', quiet_start: '#q-quiet_start', quiet_end: '#q-quiet_end', digest_time: '#q-digest_time', group_wait_seconds: '#q-group_wait_seconds', group_interval_seconds: '#q-group_interval_seconds' };
  const names = Object.keys(contract);
  assert.ok(names.length >= 28, names.join(' '));
  const said = (name) => {
    assert.ok(a.$(`#view [data-hub-f=${name}]`), name);
    assert.ok(a.$(`#hub-${name}-say`).textContent.length > 20, `${name} says what it does`);
  };
  names.filter((n) => !(n in sheet) && !['heartbeat_url', 'on_call_label', 'enrollment_token_ttl_seconds', 'invite_ttl_hours'].includes(n)).forEach(said);
  await a.app.go(USERS);
  said('invite_ttl_hours');
  await a.app.go(HUB);
  assert.deepEqual(a.all('[data-act=hubttl]').map((b) => Number(b.dataset.arg)), [900, 3600, 86400]);
  assert.equal(a.$('[data-hub-f=on_call_label]'), null);
  assert.doesNotMatch(a.app.view(), /on call/i);
  await a.press('#view [data-act=qedit]');
  for (const [name, selector] of Object.entries(sheet)) await until(() => a.$(selector), name);
  a.app.run('closeModal({instant: true})');
  await a.press('#view [data-act=hbopen]');
  await until(() => a.$('#hb-url'), 'the heartbeat field');
});

test('FR_HUB_06 U8b_2 what is seen at once is four fields, and the rest is folded with its defaults said', async (t) => {
  const a = await open(t);
  const advanced = a.$('#hub-adv');
  assert.equal(advanced.open, false);
  assert.deepEqual(a.all('#hub-main [data-hub-f]').map((e) => e.dataset.hubF), ['public_url', 'timezone', 'agent_interval_seconds', 'allow_private_targets']);
  assert.equal(a.all('[data-hub-save]').length, 2);
  assert.ok(!advanced.contains(a.$('#view [data-act=qedit]')) && !advanced.contains(a.$('#view [data-act=hbopen]')));
  assert.match(a.text('#hub-summary'), /^Advanced ?The defaults suit almost every hub\.$/);
  const defaulted = Object.entries(contract).filter(([name]) => a.$(`#hub-advanced [data-hub-f=${name}]`) || name === 'enrollment_token_ttl_seconds');
  assert.equal(defaulted.length, 15);
  for (const [name, { block }] of defaulted) a.hub.settings[name] = Number(/default: (\d+)/.exec(block)[1]);
  await a.reread();
  assert.doesNotMatch(a.text('#hub-summary'), /changed/);
  a.hub.settings.max_hosts = 50;
  await a.reread();
  assert.match(a.text('#hub-summary'), /1 changed from the default/);
  Object.assign(a.hub.settings, { retention_events_days: 30, enrollment_token_ttl_seconds: 900 });
  await a.reread();
  assert.match(a.text('#hub-summary'), /3 changed from the default/);
  assert.equal(a.$('#hub-adv').open, false, 'a change of another admin does not open it');
});

test('FR_HUB_06 U8b_2 the fold opens for an error, a field changed meanwhile or something unsaved, and stays shut once closed', async (t) => {
  const a = await open(t);
  const advanced = () => a.$('#hub-adv');
  a.type('#hub-max_hosts', '300');
  await a.app.go('#/settings/appearance');
  await a.app.go(HUB);
  assert.equal(advanced().open, true, 'something unsaved is inside');
  advanced().open = false;
  a.hub.settings.group_wait_seconds = 45;
  await a.reread();
  assert.equal(advanced().open, false);
  a.hub.settings.max_hosts = 20;
  await a.reread();
  assert.equal(advanced().open, true, 'changed meanwhile');
  advanced().open = false;
  a.hub.settings.session_absolute_hours = 5;
  await a.reread();
  assert.equal(advanced().open, false, 'the same reason does not open it again');
  a.hub.routes[PATCH] = () => problem(422, 'validation_failed', { errors: [{ field: 'session_idle_hours', code: 'out_of_range', message: 'Must be 1 to 2.' }] });
  a.type('#hub-session_idle_hours', '9');
  await a.save('advanced');
  await a.confirm();
  await until(() => a.$('#hub-session_idle_hours-err'), 'refused');
  assert.equal(advanced().open, true);
});

test('FR_HUB_03 FR_HOST_02 U8b_1 the banner about the host limit opens the fold at Most servers', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.status = { warnings: ['max_hosts_reached'] }; } });
  await a.app.go('#/overview');
  const link = await until(() => a.$('#sysbar a[href="#/settings/hub/max_hosts"]'), 'the link');
  await a.app.go(link.getAttribute('href'));
  await until(() => a.app.document.activeElement.id === 'hub-max_hosts', 'at the field');
  assert.equal(a.$('#hub-adv').open, true);
  assert.equal(a.app.window.location.hash, '#/settings/hub');
  await a.app.go('#/overview');
  await a.press('#side .nav-i[data-arg=settings]');
  await until(() => a.$('#hub-adv'), 'back');
  assert.equal(a.$('#hub-adv').open, false, 'the link does its work once');
});

test('FR_HUB_03 U8b_1 the banner about plain HTTP has no link to the page it is on', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.status = { warnings: ['public_url_not_https'] }; } });
  await until(() => a.text('#sysbar').includes('plain HTTP'), 'the banner');
  assert.equal(a.$('#sysbar a'), null);
  await a.app.go('#/overview');
  await until(() => a.$('#sysbar a[href="#/settings/hub"]'), 'the link elsewhere');
});

test('FR_HUB_06 FR_METRIC_04 U8b_3 each number takes the range of the contract and nothing outside it is sent', async (t) => {
  const a = await open(t);
  const numbers = Object.entries(contract).filter(([name, c]) => /type: integer/.test(c.block) && !c.block.includes('enum:') && !name.startsWith('group_'));
  assert.equal(numbers.length, 16);
  for (const [name, { min, max }] of numbers) {
    const forever = /0 = keep forever/.test(contract[name].block);
    const least = forever ? Number(/else at least (\d+)/.exec(contract[name].block)[1]) : min;
    await a.app.go(name === 'invite_ttl_hours' ? USERS : HUB);
    const key = a.$(`#hub-${name}`).closest('form').dataset.hub;
    for (const bad of [String(least - 1), String(max + 1), '1.5', 'ten', '', '-5', '1e1', '0x1e']) {
      a.type(`#hub-${name}`, bad);
      await a.save(key);
      assert.equal(a.text(`#hub-${name}-err`), forever ? `Enter 0, or a whole number from ${least} to ${max}.` : `Enter a whole number from ${least} to ${max}.`, `${name} ${bad}`);
      assert.equal(a.$(`#hub-${name}`).getAttribute('aria-invalid'), 'true');
      assert.equal(a.app.document.activeElement.id, `hub-${name}`);
    }
    for (const good of [least, max, ...forever ? [0] : []]) {
      const before = a.sent().length;
      a.hub.settings[name] = good === least ? max : least;
      a.app.run('leaveHub()');
      await a.reread();
      assert.equal(a.$(`#hub-${name}`).value, String(a.hub.settings[name]));
      a.type(`#hub-${name}`, String(good));
      assert.equal(a.$(`#hub-${name}-err`), null, `${name}: the error leaves when the field is typed in`);
      await a.save(key);
      if (name.startsWith('retention_') && good !== 0 && good < a.hub.settings[name]) await a.confirm();
      await until(() => a.sent().length > before && !a.$('[aria-busy=true]'), `${name} ${good} is sent`);
      assert.deepEqual(a.sent().at(-1), { [name]: good });
    }
  }
});

test('FR_HUB_03 U8b_K1 a new public URL is explained with the way back, and only then sent', async (t) => {
  const a = await open(t, { warnings: ['public_url_changed_agents_keep_old_url', 'public_url_differs_from_this_page', 'public_url_not_https'] });
  assert.equal(a.held('main'), true);
  assert.equal(a.$('#hub-main .warn-ink'), null, 'nothing is coloured while the address is this page');
  a.type('#hub-public_url', ' HTTP://HUB.TEST/ ');
  assert.equal(a.held('main'), true, 'the same address written another way is no change');
  a.type('#hub-public_url', 'http://hub.exmaple.net:8080/');
  assert.equal(a.held('main'), false);
  await a.save('main');
  const said = await a.asked();
  assert.match(said, /sign in and change things only from http:\/\/hub\.exmaple\.net:8080\./);
  assert.match(said, /keep reporting to http:\/\/hub\.test\./);
  assert.match(said, /This page is at http:\/\/hub\.test, so it stops saving as soon as you confirm\./);
  assert.match(said, /plain http.*unencrypted/);
  assert.doesNotMatch(said, /signed out/);
  assert.deepEqual(a.all('#modal-scrim .m-code').map((c) => c.textContent.split('\n')[1]), ['sudo -u hostwatch hw public-url set http://hub.test', 'docker compose run --rm --no-deps hub public-url set http://hub.test']);
  assert.ok(a.$('#modal-scrim a[href$="#a-mistyped-public-url"]'));
  assert.equal(a.sent().length, 0);
  await a.press('#hub-no');
  assert.equal(a.sent().length, 0);
  assert.equal(a.$('#hub-public_url').value, 'http://hub.exmaple.net:8080/', 'Cancel keeps what was typed');
  await a.save('main');
  await a.confirm();
  assert.deepEqual(a.sent(), [{ public_url: 'http://hub.exmaple.net:8080/' }]);
  await until(() => /This page can no longer save\. If .* does not open hostwatch, see Public URL to put it right\./.test(a.toasts()), 'told where to go');
  assert.match(a.text('#hub-main'), /This page is at http:\/\/hub\.test, not at the public URL.*If http:\/\/hub\.exmaple\.net:8080\/? does not open hostwatch, it is wrong: put it right on the hub machine\./);
  assert.doesNotMatch(a.text('#hub-main') + a.toasts(), /Open hostwatch at|Open http/);
  assert.equal(a.$('#hub-main .warn-ink a').getAttribute('href'), 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#a-mistyped-public-url');
});

test('FR_HUB_03 U8b_K1 an address the hub would refuse is refused on the page, with nothing sent and no question', async (t) => {
  const a = await open(t);
  for (const bad of ['hub.example.net', 'https:hub', 'ftp://hub.example.net', 'https://hub.example.net/hw', 'https://me@hub.example.net', 'https://hub.example.net?a=1', 'https://hüb.example.net', '']) {
    a.type('#hub-public_url', bad);
    await a.save('main');
    assert.match(a.text('#hub-public_url-err'), /^Must be an http or https origin with no path/, bad);
    assert.equal(a.modal(), '', bad);
  }
  assert.equal(a.sent().length, 0);
});

test('FR_HUB_03 U8b_K1 a change between http and https says everyone is signed out, and signs this page out with the new address', async (t) => {
  const a = await open(t, { warnings: ['sessions_revoked_log_in_again', 'public_url_changed_agents_keep_old_url'] });
  a.hub.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: false, version: a.hub.version });
  a.type('#hub-public_url', 'https://hub.example.net');
  await a.save('main');
  assert.match(await a.asked(), /Everyone is signed out, you included\./);
  assert.match(a.modal(), /keep reporting to http:\/\/hub\.test\. If that stops working, on each of them change hub_url in \/var\/lib\/hostwatch-agent\/credentials\.json and restart the agent\./);
  assert.doesNotMatch(a.modal(), /local address/);
  assert.doesNotMatch(a.modal(), /plain http/);
  await a.confirm();
  await until(() => /everyone has to sign in again, at https:\/\/hub\.example\.net\. If that does not open hostwatch, put the address right on the hub machine\./.test(a.text('#gate')), 'the sign-in page');
  assert.equal(a.$('#gate a.a-link').getAttribute('href'), 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#a-mistyped-public-url');
  assert.ok(a.$('#g-password'));
});

test('FR_AGENT_01 U8b_K2 the pace has four choices or a number, and three figures follow what is in the field', async (t) => {
  const a = await open(t);
  const figures = () => ['#hub-silent', '#hub-rows', '#hub-outage'].map((s) => a.text(s));
  const pressed = () => a.all('[data-act=hubpace][aria-pressed=true]').map((b) => b.dataset.arg);
  assert.deepEqual(figures(), ['45 s', '5,760', '4 min']);
  assert.match(a.text('.hub-facts'), /Full readings per server per day.*Hub downtime that loses no readings, at least/);
  assert.deepEqual(pressed(), ['15']);
  assert.match(a.text('[data-act=hubpace][data-arg="15"]'), /suggested/);
  assert.match(a.text('#hub-agent_interval_seconds-say'), /next report.*--interval keeps its own/);
  for (const [pace, shown] of [['10', ['30 s', '8,640', '2 min 20 s']], ['30', ['1 min 30 s', '2,880', '9 min']], ['60', ['3 min', '1,440', '19 min']]]) {
    await a.press(`[data-act=hubpace][data-arg="${pace}"]`);
    assert.deepEqual(figures(), shown, pace);
    assert.equal(a.$('#hub-agent_interval_seconds').value, pace);
    assert.deepEqual(pressed(), [pace]);
  }
  const input = a.$('#hub-agent_interval_seconds');
  for (const [value, shown] of [['13', ['39 s', '6,646', '3 min 20 s']], ['45', ['2 min 15 s', '1,920', '14 min']], ['47', ['2 min 21 s', '1,838', '14 min 40 s']], ['9', ['—', '—', '—']], ['61', ['—', '—', '—']]]) {
    a.type('#hub-agent_interval_seconds', value);
    assert.deepEqual(figures(), shown, value);
    assert.deepEqual(pressed(), [], value);
    assert.equal(a.$('#hub-agent_interval_seconds'), input, 'typing does not rebuild the field');
  }
  a.type('#hub-agent_interval_seconds', '15');
  assert.deepEqual(pressed(), ['15']);
  assert.equal(a.held('main'), true, 'back to the stored pace is no change');
  await a.press('[data-act=hubpace][data-arg="30"]');
  await a.save('main');
  assert.equal(a.modal(), '', 'a pace needs no question');
  assert.deepEqual(a.sent(), [{ agent_interval_seconds: 30 }]);
  await until(() => a.held('main') && a.toasts().includes('Saved.'), 'saved');
});

test('FR_HOST_03 U8b_2 the lifetime Add host offers first is chosen and saved as seconds', async (t) => {
  const a = await open(t);
  await a.press('[data-act=hubttl][data-arg="86400"]');
  await a.save('advanced');
  assert.deepEqual(a.sent(), [{ enrollment_token_ttl_seconds: 86400 }]);
});

test('FR_HUB_13 U8b_K3 a new time zone lists what runs by the clock and how far it moves', async (t) => {
  const weekly = maintenance('wk', { name: 'Patch night', kind: 'weekly', weekdays: ['mon', 'fri'], start_time: '02:00', duration_minutes: 60 });
  const a = await open(t, { warnings: ['timezone_changed_schedules_shift'], setup: (hub) => { hub.windows = [weekly, maintenance('one', { name: 'Move' }), maintenance('off', { ...weekly, id: 'mnt_off', name: 'Old', enabled: false })]; } });
  a.type('#hub-timezone', 'UTC');
  await a.save('main');
  const said = await a.asked();
  assert.match(said, /Nightly backup at 03:00/);
  assert.match(said, /Quiet hours from 23:00 to 07:00/);
  assert.match(said, /Daily summary at 08:00/);
  assert.match(said, /Maintenance “Patch night”, Mon, Fri at 02:00/);
  assert.doesNotMatch(said, /Old/);
  assert.match(said, /Each then happens 9 hours later than it would today\./);
  assert.match(said, /One-off maintenance windows stay at the same moment\./);
  assert.equal(a.sent().length, 0);
  await a.confirm();
  assert.deepEqual(a.sent(), [{ timezone: 'UTC' }]);
  await until(() => a.toasts().includes('Schedules now run by the new zone.'), 'the warning of the hub');
});

test('FR_HUB_13 U8b_K3 the move is counted the other way, in part hours, and nothing is listed when nothing is on', async (t) => {
  const a = await open(t, { settings: { timezone: 'UTC' } });
  a.type('#hub-timezone', 'Asia/Calcutta');
  await a.save('main');
  assert.match(await a.asked(), /5 hours 30 minutes earlier/);
  await a.press('#hub-no');
  a.hub.settings.quiet_enabled = false;
  a.hub.backup.enabled = false;
  await a.reread();
  a.type('#hub-timezone', 'Asia/Jakarta');
  await a.save('main');
  assert.match(await a.asked(), /No nightly backup, quiet hours or weekly maintenance window is on/);
  assert.deepEqual(lines(a), []);
  assert.doesNotMatch(a.modal(), /Nightly backup at|Daily summary|One-off/);
});

const net = (hub) => {
  hub.checks = [check('nas', { target: 'http://192.168.1.10/health' }), check('db', { type: 'tcp', target: '10.0.0.5:5432', paused: true }), check('site', { target: 'https://example.com' }), check('box', { type: 'icmp', target: 'fd00::7' })];
  hub.channels = [channel('phone', { config: { base_url: 'http://100.64.1.2:8080' } }), channel('hook', { type: 'webhook', config: { url_host: 'fd12::1' } }), channel('pub'), channel('quiet', { enabled: false, config: { base_url: 'http://192.168.1.3' } })];
};

const lines = (a) => a.all('#modal-scrim .hub-list li').map((li) => li.textContent);
const block = (a, heading) => [...(a.all('#modal-scrim div').find((d) => d.firstElementChild?.textContent === heading)?.querySelectorAll('li') ?? [])].map((li) => li.textContent);
const STOPS = 'These stop working:';
const MAY = 'These use a name, and may stop too if it points into your network:';

test('FR_CHECK_12 U8b_K4 switching private addresses off names what stops and what may stop, with the alerts it raises', async (t) => {
  const a = await open(t, { settings: { allow_private_targets: true, heartbeat_url_set: true }, backup: { s3_enabled: true, s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hw' }, setup: net });
  a.type('#hub-allow_private_targets', false);
  await a.save('main');
  const said = await a.asked();
  assert.deepEqual(block(a, STOPS), [
    'Channel phone http://100.64.1.2:8080', 'Channel hook fd12::1', 'Backup copies to hw http://192.168.1.20:3900',
    'Check nas http://192.168.1.10/health', 'Check box fd00::7',
  ]);
  assert.deepEqual(block(a, MAY), ['Channel pub https://ntfy.sh', 'Check site https://example.com']);
  assert.equal(lines(a).length, 7);
  assert.match(said, /Each running check that stops opens an incident, which can wake someone\. Pause it first.*These stop working/);
  assert.match(said, /1 paused check is affected too, once resumed\./);
  assert.doesNotMatch(said, /was found/);
  assert.match(said, /heartbeat URL: if it is on your network, those calls stop/);
  assert.equal(a.sent().length, 0);
  await a.confirm();
  assert.deepEqual(a.sent(), [{ allow_private_targets: false }]);
});

test('FR_CHECK_12 U8b_K4 every running check and channel is named however many there are, from every page of them', async (t) => {
  const many = (prefix, n, more = {}) => Array.from({ length: n }, (_, i) => check(`${prefix}${i}`, { target: `http://10.0.0.${i + 1}/`, ...more }));
  const setup = (hub) => {
    const pages = [many('idle', 9, { paused: true }), [...many('live', 12), check('last', { target: 'http://10.9.9.9/' })]];
    hub.routes['GET /api/v1/checks'] = () => {
      const second = hub.calls.at(-1).search.includes('cursor=p2');
      return json({ items: pages[Number(second)], next_cursor: second ? null : 'p2' });
    };
    hub.channels = [channel('phone', { config: { base_url: 'http://10.1.1.1' } })];
  };
  const a = await open(t, { settings: { allow_private_targets: true }, setup });
  a.type('#hub-allow_private_targets', false);
  await a.save('main');
  const said = await a.asked();
  assert.equal(block(a, STOPS).length, 14);
  assert.ok(block(a, STOPS).some((line) => line.startsWith('Check last ')), 'the second page');
  assert.doesNotMatch(said, /idle0|and \d+ more/);
  assert.match(said, /9 paused checks are affected too/);
});

test('FR_CHECK_12 U8b_K4 allowing them asks nothing, and a list that cannot be read saves nothing', async (t) => {
  const a = await open(t, { backup: { s3_enabled: false, s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hw' } });
  a.type('#hub-allow_private_targets', true);
  await a.save('main');
  assert.equal(a.modal(), '');
  assert.deepEqual(a.sent(), [{ allow_private_targets: true }]);
  await until(() => a.held('main'), 'saved');
  a.hub.routes['GET /api/v1/backups/settings'] = () => problem(500, 'internal');
  a.type('#hub-allow_private_targets', false);
  await a.save('main');
  await until(() => a.$('#modal-scrim #m-again'), 'a second try');
  assert.equal(a.$('#hub-yes'), null);
  assert.equal(a.sent().length, 1);
  a.hub.routes['GET /api/v1/backups/settings'] = () => json(a.hub.backup);
  await a.press('#m-again');
  const said = await a.asked();
  assert.match(said, /No check, channel or S3 target that could be on your own network was found\./);
  assert.doesNotMatch(said, /heartbeat|Backup copies|wake|paused/);
});

test('FR_METRIC_04 U8b_2 keeping less asks first and says what goes, keeping more does not', async (t) => {
  const a = await open(t, { settings: { retention_audit_days: 0 } });
  a.type('#hub-retention_events_days', '30');
  await a.save('advanced');
  assert.equal(a.modal(), '');
  await until(() => a.held('advanced'), 'saved');
  a.type('#hub-retention_samples_hours', '24');
  a.type('#hub-retention_audit_days', '90');
  a.type('#hub-retention_incident_days', '0');
  await a.save('advanced');
  const said = await a.asked();
  assert.match(said, /deletes data for good/);
  assert.match(said, /Full readings older than 24 hours\. Kept 48 hours now\./);
  assert.match(said, /Audit log older than 90 days\. Kept forever now\./);
  assert.doesNotMatch(said, /Resolved incidents/);
  await a.confirm();
  assert.deepEqual(a.sent().at(-1), { retention_samples_hours: 24, retention_audit_days: 90, retention_incident_days: 0 });
});

test('FR_HUB_06 U8b_K5 two admins: other fields are left alone, the same field is said before it is replaced', async (t) => {
  const a = await open(t);
  a.type('#hub-max_hosts', '300');
  a.hub.settings.session_idle_hours = 24;
  a.hub.settings.session_absolute_hours = 1;
  await a.reread();
  assert.equal(a.$('#hub-session_idle_hours').value, '24', 'an untouched field follows the hub');
  assert.equal(a.$('#hub-max_hosts').value, '300');
  assert.equal(a.$('#hub-advanced .hub-moved'), null);
  a.hub.settings.max_hosts = 50;
  await a.reread();
  assert.equal(a.$('#hub-max_hosts').value, '300');
  assert.match(a.text('#hub-advanced .hub-moved'), /Changed meanwhile to 50\. Saving replaces it\./);
  await a.save('advanced');
  assert.match(await a.asked(), /Most servers was changed meanwhile to 50\. Saving replaces it\./);
  await a.confirm();
  assert.deepEqual(a.sent(), [{ max_hosts: 300 }]);
});

test('FR_HUB_06 U8b_K5 what another admin saved first and matches is no longer a change', async (t) => {
  const a = await open(t);
  a.type('#hub-max_hosts', '300');
  a.hub.settings.max_hosts = 300;
  await a.reread();
  assert.equal(a.$('#hub-advanced .hub-moved'), null);
  assert.equal(a.held('advanced'), true);
  a.hub.settings.max_hosts = 20;
  await a.reread();
  assert.equal(a.$('#hub-max_hosts').value, '20', 'the draft is gone, so the field follows the hub again');
});

test('FR_HUB_06 U8b_K6 a read of the hub does not take what is being typed, nor the caret, and builds nothing again', async (t) => {
  const a = await open(t);
  const input = a.$('#hub-public_url');
  input.focus();
  a.type('#hub-public_url', 'http://hub.exa');
  input.setSelectionRange(2, 2);
  await a.reread();
  assert.equal(a.$('#hub-public_url'), input);
  assert.equal(input.value, 'http://hub.exa');
  assert.equal(a.app.document.activeElement, input);
  assert.equal(input.selectionStart, 2);
  a.hub.settings.agent_interval_seconds = 30;
  await a.reread();
  const rebuilt = a.$('#hub-public_url');
  assert.notEqual(rebuilt, input);
  assert.equal(rebuilt.value, 'http://hub.exa');
  assert.equal(a.app.document.activeElement, rebuilt);
  assert.equal(rebuilt.selectionStart, 2);
  assert.equal(a.$('#hub-agent_interval_seconds').value, '30');
});

test('FR_HUB_06 U8b_2 a refusal of the hub stands by its field and keeps the draft, and one save is in flight at a time', async (t) => {
  const a = await open(t);
  let answer;
  a.hub.routes[PATCH] = () => new Promise((resolve) => { answer = resolve; });
  a.type('#hub-timezone', 'UTC');
  await a.save('main');
  await a.confirm();
  await until(() => a.$('#hub-save-main').getAttribute('aria-busy') === 'true', 'saving');
  await a.save('main');
  await a.press('#hub-save-main');
  assert.equal(a.sent().length, 1);
  await until(() => a.modal() === '', 'no second question');
  answer(problem(422, 'invalid_timezone', { errors: [{ field: 'timezone', code: 'invalid_format', message: 'Must be an IANA time zone name.' }] }));
  await until(() => a.$('#hub-timezone-err'), 'the refusal');
  assert.equal(a.text('#hub-timezone-err'), 'Must be an IANA time zone name.');
  assert.equal(a.$('#hub-timezone').value, 'UTC');
  assert.equal(a.app.document.activeElement.id, 'hub-timezone');
  assert.equal(a.held('main'), false);
  a.hub.routes[PATCH] = () => problem(500, 'internal', { detail: 'the disk is full' });
  a.type('#hub-timezone', 'Europe/London');
  await a.save('main');
  await a.confirm();
  await until(() => a.toasts() !== '', 'told of the failure');
  assert.equal(a.$('#hub-timezone').value, 'Europe/London');
  assert.equal(a.$('#hub-timezone-err'), null);
});

test('FR_HUB_06 U8b_K6 what is typed while a save is on its way stays, and is not called changed by another', async (t) => {
  const a = await open(t);
  let answer;
  a.hub.routes[PATCH] = (init) => new Promise((resolve) => { answer = () => resolve(json({ settings: Object.assign(a.hub.settings, JSON.parse(init.body)), warnings: [] })); });
  a.type('#hub-max_hosts', '300');
  await a.save('advanced');
  a.type('#hub-max_hosts', '400');
  answer();
  await until(() => a.$('#hub-save-advanced').getAttribute('aria-busy') === 'false', 'answered');
  assert.equal(a.$('#hub-max_hosts').value, '400');
  assert.equal(a.$('#hub-advanced .hub-moved'), null);
  assert.equal(a.held('advanced'), false);
});

test('FR_UI_03 U8b_2 without a connection nothing is saved', async (t) => {
  const a = await open(t);
  a.type('#hub-max_hosts', '300');
  a.app.run("LIVE.state = 'offline'; syncReadOnly()");
  assert.equal(a.$('#hub-save-advanced').getAttribute('aria-disabled'), 'true');
  await a.save('advanced');
  a.type('#hub-public_url', 'http://other.example.net');
  await a.save('main');
  assert.equal(a.modal(), '', 'no question that cannot be answered');
  assert.equal(a.sent().length, 0);
});

test('FR_AUTH_08 U8b_2 an admin who is made a viewer with the question open cannot save', async (t) => {
  const a = await open(t);
  a.type('#hub-public_url', 'http://other.example.net');
  await a.save('main');
  await a.asked();
  a.hub.role = 'viewer';
  await a.reread();
  await until(() => !a.$('#hub-yes') || a.$('#hub-yes').getAttribute('aria-disabled') === 'true', 'held');
  a.$('#hub-yes')?.click();
  await a.app.settle();
  assert.equal(a.sent().length, 0);
  await until(() => a.text('.set-head h1') === 'Account', 'the page is gone for a viewer');
});

test('FR_HUB_06 U8b_K6 what was typed is still there after another page, also when the hub refused it meanwhile', async (t) => {
  const a = await open(t);
  a.type('#hub-max_hosts', '300');
  await a.app.go('#/settings/appearance');
  await a.app.go(HUB);
  assert.equal(a.$('#hub-max_hosts').value, '300');
  assert.equal(a.held('advanced'), false);
  let answer;
  a.hub.routes[PATCH] = () => new Promise((resolve) => { answer = resolve; });
  await a.save('advanced');
  await a.app.go('#/overview');
  answer(problem(422, 'validation_failed', { errors: [{ field: 'max_hosts', code: 'out_of_range', message: 'Must be 1 to 200.' }] }));
  await until(() => /Must be 1 to 200/.test(a.toasts()), 'told on another page');
  await a.app.go(HUB);
  assert.equal(a.text('#hub-max_hosts-err'), 'Must be 1 to 200.');
});

test('FR_HUB_05 U8b_2 quiet hours and the heartbeat are stated as the hub holds them', async (t) => {
  const a = await open(t);
  assert.match(a.text('#hub-elsewhere'), /Quiet from 23:00 to 07:00, summary at 08:00\..*No URL saved/);
  Object.assign(a.hub.settings, { quiet_enabled: false, heartbeat_url_set: true });
  await a.reread();
  assert.match(a.text('#hub-elsewhere'), /Quiet hours are off\..*A URL is saved\./);
  a.hub.settings.heartbeat_needs_reentry = true;
  await a.reread();
  assert.match(a.text('#hub-elsewhere .warn-ink'), /cannot be read/);
});

test('FR_HUB_06 U8b_K5 a change by another admin while the question is open asks again, and two presses save once', async (t) => {
  const a = await open(t);
  a.type('#hub-retention_events_days', '3');
  await a.save('advanced');
  await a.asked();
  a.hub.settings.retention_events_days = 90;
  await a.reread();
  await a.press('#hub-yes');
  assert.match(await a.asked(), /Events was changed meanwhile to 90\./);
  assert.equal(a.sent().length, 0);
  const yes = a.$('#hub-yes');
  yes.click();
  await until(() => a.sent().length === 1 && !a.$('[aria-busy=true]'), 'saved');
  yes.click();
  await pause(50);
  assert.equal(a.sent().length, 1);
});

test('FR_CHECK_12 U8b_K4 a name is never taken for safe, so nothing is called absent while one is in use', async (t) => {
  const setup = (hub) => {
    hub.checks = [check('nas', { target: 'https://nas.lan:5001/health' }), check('router', { type: 'icmp', target: 'router', paused: true }), check('db', { type: 'tcp', target: 'pg.tail1.ts.net:5432' }), check('wan', { target: 'https://203.0.113.9/' })];
    hub.channels = [channel('hook', { type: 'webhook', config: { url_host: 'hooks.example.com' } }), channel('tg', { type: 'telegram', config: { chat_id: '1' } })];
  };
  const a = await open(t, { settings: { allow_private_targets: true }, backup: { s3_enabled: true, s3_endpoint: 'http://garage:3900', s3_bucket: 'hw' }, setup });
  a.type('#hub-allow_private_targets', false);
  await a.save('main');
  const said = await a.asked();
  assert.deepEqual(block(a, STOPS), []);
  assert.deepEqual(a.all('#modal-scrim .hub-list b').map((b) => b.textContent), ['hook', 'hw', 'nas', 'db']);
  assert.match(said, /wake someone.*1 paused check is affected too/);
  assert.doesNotMatch(said, /was found/);
});

test('FR_HUB_03 U8b_K1 the way back is the address of this page, and the other costs of a new address are said', async (t) => {
  const a = await open(t, { settings: { public_url: 'https://hub.exmaple.net' } });
  a.type('#hub-public_url', 'http://hub.exmaple.net');
  await a.save('main');
  const said = await a.asked();
  assert.match(said, /Invite links already sent stop working/);
  assert.match(said, /keep using https for a year/);
  assert.match(said, /does not test the new address: open http:\/\/hub\.exmaple\.net in another tab first/);
  for (const code of a.all('#modal-scrim .m-code')) assert.match(code.textContent, /public-url set http:\/\/hub\.test\n/);
  await a.press('#hub-no');
  a.type('#hub-public_url', 'http://other.example.net');
  await a.save('main');
  assert.doesNotMatch(await a.asked(), /keep using https/);
});

test('FR_HUB_13 U8b_K3 a new zone says what starts or ends at once', async (t) => {
  const hour = (at, zone) => new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', timeZone: zone }).format(at);
  const weekly = maintenance('wk', { name: 'Patch night', kind: 'weekly', weekdays: ['mon'], start_time: '02:00', duration_minutes: 60, active_now: true });
  const now = Date.now(), quiet = { quiet_start: hour(now - 3600000, 'UTC'), quiet_end: hour(now + 3600000, 'UTC') };
  const a = await open(t, { settings: quiet, setup: (hub) => { hub.windows = [weekly]; } });
  a.type('#hub-timezone', 'UTC');
  await a.save('main');
  assert.match(await a.asked(), /It is \d\d:\d\d there now\. Quiet hours start as soon as you save\. Maintenance “Patch night” is on now and can end as soon as you save\./);
  await a.press('#hub-no');
  a.hub.settings.timezone = 'UTC';
  await a.reread();
  a.type('#hub-timezone', 'Asia/Tokyo');
  await a.save('main');
  assert.match(await a.asked(), /Quiet hours end as soon as you save\./);
});

test('FR_UI_06 U8b_1 an address below Backups is Backups', async (t) => {
  const a = await open(t);
  await a.app.go('#/settings/backups/older');
  await until(() => a.$('#bk-form'), 'the backups screen');
});

test('FR_HUB_06 U8b_K5 typing on after another admin keeps the warning and the question', async (t) => {
  const a = await open(t);
  a.type('#hub-max_hosts', '300');
  a.hub.settings.max_hosts = 50;
  await a.reread();
  a.type('#hub-max_hosts', '301');
  assert.match(a.text('#hub-advanced .hub-moved'), /Changed meanwhile to 50\./);
  await a.save('advanced');
  assert.match(await a.asked(), /Most servers was changed meanwhile to 50\./);
});

test('FR_UI_07 U8b_2 an error is announced, and every question starts at Cancel', async (t) => {
  const a = await open(t);
  a.type('#hub-max_hosts', '0');
  await a.save('advanced');
  assert.equal(a.$('#hub-max_hosts-err').getAttribute('role'), 'alert');
  assert.match(a.$('#hub-max_hosts').getAttribute('aria-describedby'), /hub-max_hosts-err/);
  a.type('#hub-public_url', 'http://other.example.net');
  await a.save('main');
  await a.asked();
  assert.equal(a.app.document.activeElement.id, 'hub-no');
});

test('FR_HUB_06 U8b_2 each Save sends its own fields only, and the page says what is not saved yet', async (t) => {
  const a = await open(t);
  assert.equal(a.$('.unsaved'), null);
  a.type('#hub-max_hosts', '300');
  assert.equal(a.text('#hub-head .unsaved'), 'Not saved yet');
  a.type('#hub-agent_interval_seconds', '30');
  await a.save('main');
  assert.deepEqual(a.sent(), [{ agent_interval_seconds: 30 }]);
  await until(() => a.held('main'), 'saved');
  assert.equal(a.text('#hub-head .unsaved'), 'Not saved yet', 'the advanced field still waits');
  assert.equal(a.held('advanced'), false);
  await a.save('advanced');
  await until(() => a.held('advanced'), 'saved too');
  assert.equal(a.$('.unsaved'), null);
  assert.deepEqual(a.sent().at(-1), { max_hosts: 300 });
  a.type('#hub-max_hosts', '300');
  assert.equal(a.$('.unsaved'), null, 'the stored value is nothing to save');
});

test('FR_HUB_05 U8b_2 the message timing is set beside quiet hours, and only what changed is sent', async (t) => {
  const a = await open(t);
  await a.press('#view [data-act=qedit]');
  await until(() => a.$('#q-save'), 'the sheet');
  assert.equal(a.$('#q-group_wait_seconds').value, '30');
  assert.equal(a.$('#q-group_interval_seconds').value, '300');
  for (const bad of ['', 'ten', '1.5', '-1']) {
    a.type('#q-group_wait_seconds', bad);
    assert.equal(a.$('#q-save').disabled, true, bad);
    assert.match(a.text('#q-say'), /whole seconds/);
  }
  a.type('#q-group_wait_seconds', '45');
  await a.press('#q-save');
  await until(() => a.sent().length === 1, 'sent');
  assert.deepEqual(a.sent(), [{ group_wait_seconds: 45 }]);
  await until(() => a.toasts().includes('Saved'), 'said');
  assert.doesNotMatch(a.toasts(), /Wake me up/);
  await until(() => /gather for 45 s, with 5 min between messages/.test(a.text('#hub-elsewhere')), 'shown on the hub page');
});

test('FR_HUB_03 U8b_K1 on this machine itself the page may stop saving, not must', async (t) => {
  const a = await open(t, { url: 'http://127.0.0.1:8080/', settings: { public_url: 'http://127.0.0.1:8080' }, warnings: ['public_url_differs_from_this_page'] });
  a.type('#hub-public_url', 'http://localhost:8080');
  await a.save('main');
  assert.match(await a.asked(), /so it may stop saving as soon as you confirm/);
  assert.match(await a.asked(), /These commands put this local address into invite links and Add host commands too\. Once you are back in, set the public URL to the address your servers can reach\./);
  await a.confirm();
  await until(() => /This page may no longer save/.test(a.toasts()), 'said');
});

const BACKUPS = '#/settings/backups';
const opened = async (t, options = {}) => {
  const a = await open(t, { hash: BACKUPS, ...options });
  await until(() => a.$('#bk-form'), 'the backups form');
  return a;
};
const submit = async (a) => {
  a.$('#bk-form').dispatchEvent(new a.app.window.Event('submit', { bubbles: true, cancelable: true }));
  await a.app.settle();
};
const away = async (a, hash = '#/overview') => {
  await a.app.go(hash);
  await a.app.go(BACKUPS);
  await until(() => a.$('#bk-form'), 'the form again');
};

test('FR_BACKUP_01 U8b_K6 what was typed on Backups is kept across pages, is said, and goes with sign out', async (t) => {
  const a = await opened(t);
  assert.equal(a.$('.unsaved'), null);
  a.type('#bk-keep_count', '20');
  assert.equal(a.text('#bk-head .unsaved'), 'Not saved yet');
  await away(a, '#/settings/hub');
  assert.equal(a.$('#bk-keep_count').value, '20');
  assert.equal(a.text('#bk-head .unsaved'), 'Not saved yet');
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), null);
  a.type('#bk-keep_count', '14');
  assert.equal(a.$('.unsaved'), null, 'the stored value is nothing to save');
  a.type('#bk-keep_count', '20');
  a.app.run('STORE.signedOut()');
  await until(() => a.app.run('Object.keys(BK.draft).length') === 0, 'gone with the session');
});

test('FR_BACKUP_01 U8b_K5 Backups says what another admin changed under an unsaved field', async (t) => {
  const a = await opened(t);
  a.type('#bk-keep_count', '20');
  const form = a.$('#bk-keep_count');
  assert.equal(a.text('.bk-foot p'), '');
  a.hub.backup.keep_count = 5;
  await away(a);
  await until(() => /Backups to keep was changed meanwhile to 5\. Saving replaces it\./.test(a.text('.bk-foot p')), 'said');
  assert.equal(a.$('#bk-keep_count').value, '20');
  assert.notEqual(a.$('#bk-keep_count'), form);
  a.hub.backup.keep_count = 20;
  await away(a);
  await until(() => a.text('.bk-foot p') === '' && !a.$('.unsaved'), 'the same value is no longer a change');
});

test('FR_BACKUP_01 U8b_K6 a refusal that arrives on another page is said there', async (t) => {
  const a = await opened(t);
  let answer;
  a.hub.routes['PATCH /api/v1/backups/settings'] = () => new Promise((resolve) => { answer = resolve; });
  a.type('#bk-local_dir', '/mnt/none');
  await submit(a);
  await a.app.go('#/overview');
  answer(problem(422, 'validation_failed', { errors: [{ field: 'local_dir', code: 'invalid_format', message: 'The folder does not exist.' }] }));
  await until(() => /Backup settings not saved\. The folder does not exist\./.test(a.toasts()), 'told');
  await a.app.go(BACKUPS);
  await until(() => a.$('#bk-local_dir-err'), 'still beside the field');
});

test('ARY133_3 a timezone picked in the searched list is what Save sends', async (t) => {
  const a = await open(t);
  a.$('#hub-timezone').click();
  const search = a.$('.msel-q');
  a.type('.msel-q', 'asia jakarta');
  search.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  assert.equal(a.$('#hub-timezone').value, 'Asia/Jakarta');
  await a.save('main');
  await a.asked();
  await a.confirm();
  assert.deepEqual(a.sent(), [{ timezone: 'Asia/Jakarta' }]);
});
