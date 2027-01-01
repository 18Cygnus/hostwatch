import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, release, until } from './harness.mjs';
import { at, fakeHub, host, problem } from './fakehub.mjs';

const EVIL = '<img src=x onerror=alert(1)>';
const DEMO_TEXT = /db-primary|edge-sg|api-prod|tokokita|103\.28|Dimas|Ops team|on call|Biznet|v0\.4|WIB|healthchecks|hw_9f4a2c/;
const WRITES = '[data-act=addhost],[data-act=newrule],[data-act=newcheck],[data-act=newchan],[data-act=newwin],[data-act=move],[data-act=incmute],[data-act=check],[data-act=urun],[data-act=upause],[data-act=uedit],[data-act=atoggle],[data-act=amenu],[data-act=amute],[data-act=aunmute],[data-act=aurg],[data-act=aquiet],[data-act=atest],[data-act=apreset],[data-act=aedit],[data-act=adup],[data-act=chartalert],[data-act=restartpop],[data-act=restartgo],[data-act=lsrc],[data-act=lsrcall],[data-act=areset],[data-act=alogpick],#ah-sim,#nc-save,#re-save,#mw-save,#ch-save';

const rows = (app) => [...app.document.querySelectorAll('tr.row .hn-t')].map((e) => e.textContent);
const ready = (app) => until(() => app.document.querySelector('tr.row'), 'the host table');
const state = (app) => app.run('LIVE.state');
const palette = async (app, query = '') => {
  app.run('openCmdk()');
  const input = app.document.getElementById('cmdk-q');
  input.value = query;
  input.dispatchEvent(new app.window.Event('input'));
  await app.settle();
  return app.document.getElementById('cmdk-list').textContent;
};
const visibleStrings = (document) => {
  const body = document.body.cloneNode(true);
  body.querySelectorAll('script').forEach((e) => e.remove());
  return [body.textContent, ...[...body.querySelectorAll('*')].flatMap((e) => ['title', 'aria-label', 'data-tip', 'data-tip-sub', 'placeholder'].map((a) => e.getAttribute(a) ?? ''))].join('\n');
};

test('FR_UI_01 U2_8 a release build shows the hub and hides what has no backend yet', async (t) => {
  const hub = fakeHub({ events: [{ id: 1, ts: at(), kind: 'host_online', level: 'ok', host: { id: 'hst_web-1', name: 'web-1' }, text: 'web-1 is back' }] });
  const app = await release(t, hub, { storage: { 'hw-tune': '1' } });
  await ready(app);
  assert.deepEqual(rows(app), ['web-1']);
  assert.match(app.view(), /web-1 is back/);
  assert.match(app.document.getElementById('side').textContent, /v1\.0\.0.*Ada Lovelace.*admin/s);
  assert.doesNotMatch(app.document.body.textContent, /Data state|Pause live|State:/);
  assert.equal(app.document.querySelector('[data-act=setstate], [data-act=cyclestate]'), null);
  const commands = await palette(app);
  assert.doesNotMatch(commands, /Simulate|live metric/i);
  assert.match(commands, /Add host.*web-1/s);
  assert.match(commands, /Switch to/);
  app.run('closeCmdk(); openMobileSheet()');
  assert.equal(app.document.querySelector('#ms-st'), null);
  app.run('closeMobileSheet({instant: true})');
  for (const route of ['nothing', 'overview/web-1']) {
    await app.go(`#/${route}`);
    assert.equal(app.window.location.hash, '#/overview', route);
  }
  await app.go('#/settings');
  assert.match(app.view(), /Appearance/);
  for (const screen of ['#/overview', '#/settings']) {
    await app.go(screen);
    assert.doesNotMatch(visibleStrings(app.document), DEMO_TEXT, screen);
  }
  assert.deepEqual(app.errors, []);
});

test('FR_UI_01 O4 a release build with every page shown and nothing to show runs without a missing function', async (t) => {
  const app = await release(t, fakeHub({ hosts: [] }));
  await until(() => app.view().includes('No hosts yet'), 'the empty state');
  app.run('PENDING.clear(); render()');
  for (const [route, clicks] of [['incidents', []], ['uptime', []], ['logs', []], ['alerts', ['[data-act=atab][data-arg=maintenance]', '[data-act=atab][data-arg=channels]', '[data-act=newchan]', '#m-x', '[data-act=atab][data-arg=rules]', '[data-act=apreset]', '[data-act=newrule]', '#m-x']], ['overview', ['[data-act=addhost]']]]) {
    await app.go(`#/${route}`);
    if (route === 'alerts') await until(() => app.document.querySelector('.apage'), 'the alerts page');
    for (const selector of clicks) await app.click(selector);
  }
  await palette(app, 'add host');
  app.run("execCmdk(0); ACT.areset?.()");
  assert.deepEqual(app.errors, []);
});

test('FR_UI_03 release ignores ?state, ?data, ?hover and ?tune', async (t) => {
  const app = await release(t, fakeHub(), { url: 'http://hub.test/?state=offline&data=worst&hover=web-1&tune=1' });
  await ready(app);
  assert.equal(state(app), 'live');
  assert.deepEqual(rows(app), ['web-1']);
  assert.equal(app.document.querySelector('tr.is-hover, .tune[data-open], .dev-data'), null);
});

test('FR_UI_02 FR_AUTH_02 U2_2 U7_5 a lost session asks to sign in again and returns to the same page', async (t) => {
  const hub = fakeHub();
  hub.signedIn = false;
  const app = await release(t, hub, { url: 'http://hub.test/#/settings' });
  const gate = () => app.document.getElementById('gate');
  const signIn = async () => {
    gate().querySelector('[name=email]').value = 'a@example.com';
    gate().querySelector('[name=password]').value = 'correct horse battery';
    gate().querySelector('[type=submit]').click();
    await app.settle();
  };
  await until(() => gate().querySelector('[name=password]'), 'the sign-in page');
  assert.doesNotMatch(gate().textContent, /session ended/);
  assert.equal(app.window.location.hash, '#/settings');
  await signIn();
  await until(() => gate().hidden && app.view().includes('Appearance'), 'settings');
  assert.equal(app.window.location.hash, '#/settings');

  await app.go('#/overview');
  hub.signedIn = false;
  hub.push('resync', { reason: 'replay_unavailable' });
  await until(() => gate().textContent.includes('Your session ended. Sign in to continue.'), 'the sign-in page');
  assert.equal(app.document.querySelector('tr.row'), null);
  assert.equal(app.document.querySelector('.side-foot').textContent.includes('Ada'), false);
  assert.equal(hub.streams.filter((s) => s.open).length, 0);
  await signIn();
  await until(() => app.document.querySelector('tr.row'), 'the Overview again');
  assert.equal(app.window.location.hash, '#/overview');
});

test('FR_SETUP_03 a hub without a user opens the wizard and shows nothing else', async (t) => {
  const hub = fakeHub();
  hub.signedIn = false;
  hub.routes['GET /api/v1/setup/status'] = () => new Response('{"needs_setup":true,"version":"1"}');
  const app = await release(t, hub);
  await until(() => app.document.getElementById('gate').textContent.includes('Set up hostwatch'), 'the wizard');
  assert.equal(app.document.querySelector('.who').textContent.trim(), '');
  assert.equal(app.document.getElementById('sb-time').textContent, '--:--:--');
});

test('FR_UI_04 ARY119 a first answer of 502 has no clock and speaks of no snapshot', async (t) => {
  const hub = fakeHub();
  hub.routes['GET /api/v1/me'] = () => new Response('bad gateway', { status: 502 });
  const app = await release(t, hub);
  const banner = app.document.getElementById('dstate');
  await until(() => /Connection lost/.test(banner.textContent) && !banner.hidden, 'the offline bar');
  assert.match(banner.textContent, /Nothing has been loaded yet\./);
  assert.doesNotMatch(banner.textContent, /snapshot/i);
  assert.equal(app.document.getElementById('dstate-say').textContent, 'Connection lost. Nothing has been loaded yet.');
  assert.equal(app.document.getElementById('sb-time').textContent, '--:--:--');
  assert.equal(app.document.getElementById('sb-live').dataset.tipSub, 'Nothing has been loaded yet');
  assert.equal(app.document.querySelector('.scope-i .n').textContent, '', 'no count of servers that were never read');
});

test('FR_UI_09 ARY119 the clock waits for the time zone of the hub', async (t) => {
  const hub = fakeHub({ settings: { timezone: 'Asia/Jakarta' } });
  let answer;
  hub.routes['GET /api/v1/hub/settings'] = () => new Promise((resolve) => { answer = () => resolve(new Response(JSON.stringify(hub.settings))); });
  const app = await release(t, hub);
  await until(() => answer && hub.streams.length, 'the settings asked for and the stream open');
  await new Promise((resolve) => setTimeout(resolve, 50));
  const time = app.document.getElementById('sb-time'), live = app.document.getElementById('sb-live');
  assert.equal(time.textContent, '--:--:--');
  assert.equal(live.dataset.tipSub, 'Nothing has been loaded yet');
  delete hub.routes['GET /api/v1/hub/settings'];
  answer();
  await until(() => /^\d\d:\d\d:\d\d$/.test(time.textContent), 'the time');
  assert.match(live.dataset.tipSub, /^Last update \d\d:\d\d:\d\d WIB$/);
});

for (const name of ['silent', 'broken']) {
  test(`FR_UI_04 ARY119 while the hub is ${name} no screen, sheet, palette or panel counts what was never read, and all fill in once it answers`, async (t) => {
    const hub = fakeHub({ hosts: [host('web-1'), host('web-2')], settings: { timezone: 'Asia/Jakarta' } });
    const paths = [...name === 'broken' ? ['me'] : [], 'hub/status', 'hub/settings', 'hosts'].map((path) => `/api/v1/${path}`), held = [];
    for (const path of paths) hub.routes[`GET ${path}`] = () => name === 'broken' ? new Response('bad gateway', { status: 502 }) : new Promise((resolve) => held.push(() => resolve(hub.fetch(path))));
    const app = await release(t, hub, { storage: { 'hw-tune': '1', 'hw-tune-tab': 'navigation' } });
    const all = () => visibleStrings(app.document), text = (selector) => app.document.querySelector(selector).textContent;
    await until(() => name === 'silent' ? app.document.querySelector('.sk-page') : !app.document.getElementById('dstate').hidden, 'the first screen');
    for (const hash of ['#/overview', '#/incidents', '#/settings/hub', '#/logs']) {
      await app.go(hash);
      assert.doesNotMatch(all(), /\b\d\d:\d\d\b|\b0 |No (hosts|servers|checks|rules|incidents)|snapshot/i, hash);
      assert.equal(text('.scope-i .n'), '', hash);
    }
    assert.equal(text('.tw-state'), 'Nothing has been loaded yet, so there is no host to open.');
    app.run('openMobileSheet()');
    assert.equal(text('[data-ms-sc=All] .mono'), '');
    app.run('closeMobileSheet({instant: true}); setCollapsed(true, {instant: true}); setFly(true)');
    assert.equal(text('.flyout .n'), '');
    assert.match(await palette(app, 'scope'), /Not loaded yet/);
    assert.doesNotMatch(await palette(app), /undefined|Quiet hours/);
    assert.equal(await palette(app, 'web-2'), 'Hosts, checks and rules have not been loaded yet.');
    if (name === 'broken') app.run('closeCmdk(); openMobileSheet()');

    for (const path of paths) delete hub.routes[`GET ${path}`];
    held.forEach((answer) => answer());
    await until(() => text('.flyout .n') === '2', 'the count in the open scope menu');
    if (name === 'broken') assert.equal(text('[data-ms-sc=All] .mono'), '2', 'the count in the open sheet');
    else assert.match(text('#cmdk-list'), /web-2/, 'the search that is open finds the server');
    assert.match(text('.tw-state'), /No host is open/);
    assert.match(text('#sb-time'), /^\d\d:\d\d:\d\d$/);
  });
}

test('FR_UI_04 a failed load shows one message with the request id and recovers', async (t) => {
  const hub = fakeHub();
  hub.routes['GET /api/v1/hosts'] = () => problem(500, 'internal');
  const app = await release(t, hub);
  await until(() => app.view().includes('req_TEST'), 'the error line');
  assert.doesNotMatch(app.view(), /undefined|\{|No hosts/);
  delete hub.routes['GET /api/v1/hosts'];
  await ready(app);
});

test('FR_UI_02 U2_7 a viewer of a release build sees no write control', async (t) => {
  const app = await release(t, fakeHub({ role: 'viewer', hosts: [] }));
  await until(() => app.view().includes('No hosts yet'), 'the empty state');
  assert.equal(app.document.querySelector(WRITES), null);
});

test('FR_UI_02 U2_7 a viewer sees no write control on any screen, menu, palette or shortcut', async (t) => {
  const app = await boot(t, { build: 'dev' });
  app.run('CAN_WRITE = false; render()');
  const none = (where) => assert.deepEqual([...app.document.querySelectorAll(WRITES)].map((e) => e.outerHTML.slice(0, 80)), [], where);
  for (const route of ['overview', 'overview/db-primary', 'incidents/inc-1', 'incidents/inc-4', 'uptime/storefront', 'logs', 'alerts/disk-full', 'settings']) {
    await app.go(`#/${route}`);
    none(route);
  }
  await app.go('#/alerts/disk-full');
  for (const tab of ['maintenance', 'channels']) {
    await app.click(`[data-act=atab][data-arg=${tab}]`);
    none(tab);
  }
  await app.go('#/logs');
  await app.click('.lsrc-btn');
  none('log sources');
  assert.doesNotMatch(await palette(app), /Add host|New alert rule|New uptime check|Quiet hours/);
  for (const query of ['add host', 'new rule', 'quiet']) assert.doesNotMatch(await palette(app, query), /Add host \(|New alert rule|Quiet hours:/);
  app.run('closeCmdk()');
  for (const key of ['n', 'a', 'e', 'm', 'r', 'Enter', ' ']) app.document.body.dispatchEvent(new app.window.KeyboardEvent('keydown', { key, bubbles: true }));
  assert.equal(app.document.getElementById('modal-scrim').hidden, true);
  none('shortcuts');
});

test('FR_UI_10 FR_UI_14 AC_SEC_05 every string the hub sends is shown as text', async (t) => {
  const hub = fakeHub({
    name: EVIL,
    version: EVIL,
    hosts: [
      host(EVIL, { group: { id: 'grp_1', name: EVIL }, role: EVIL, region: EVIL, provider: EVIL, address: EVIL, os: EVIL, notes: EVIL, agent_version: EVIL, arch: EVIL, tags: [{ id: 't', name: EVIL }], status: 'crit', status_reason: EVIL, presence: { state: 'offline', last_seen_at: at() } }),
      host(`${EVIL}2`, { group: { id: 'grp_1', name: EVIL }, region: `${EVIL} · ${EVIL}`, status: 'warn', status_reason: EVIL }),
    ],
    events: [{ id: 1, ts: at(), kind: 'check_state', level: 'crit', host: { id: 'x', name: EVIL }, text: EVIL }],
  });
  const app = await release(t, hub);
  await ready(app);
  const clean = (where) => {
    assert.equal(app.document.querySelector('img'), null, where);
    assert.deepEqual([...app.document.querySelectorAll('*')].flatMap((e) => [...e.attributes]).filter((a) => /^on/.test(a.name)).map((a) => a.name), [], where);
  };
  assert.ok(app.view().includes(EVIL));
  clean('overview');
  for (const element of app.document.querySelectorAll('[data-tip], .scope-i, .who')) element.dispatchEvent(new app.window.Event('pointerover', { bubbles: true }));
  app.run("setCollapsed(true, {instant: true}); setFly(true)");
  clean('rail and scope menu');
  assert.ok((await palette(app, 'img')).includes(EVIL));
  clean('palette');
  app.run('closeCmdk(); setFly(false); openMobileSheet()');
  clean('phone sheet');
  app.run(`closeMobileSheet({instant: true}); showError(new ApiError('x', ${JSON.stringify(EVIL)}, {status: 409})); toast(${JSON.stringify(EVIL)}, {action: ${JSON.stringify(EVIL)}, onAction() {}})`);
  clean('toasts');
  await app.go('#/settings');
  clean('settings');
});

test('FR_UI_10 FR_UI_14 AC_SEC_05 every screen of the UI shows hostile data as text', async (t) => {
  const app = await boot(t, { build: 'dev' });
  app.run(`{
    const evil = ${JSON.stringify(EVIL)}, ids = new Map(HOSTS.map(h => [h.id, h.id + evil]));
    const poison = (list, keys) => list.forEach(o => { for (const k of keys) if (typeof o[k] === 'string') o[k] += evil; });
    for (const list of [INC, CHECKS]) list.forEach(o => { o.host = ids.get(o.host) ?? o.host; });
    HOSTS.forEach(h => { h.id = ids.get(h.id); });
    poison(HOSTS, ['group', 'role', 'region', 'ip', 'os', 'alert', 'uptime']);
    poison(INC, ['title', 'lede', 'metric', 'note', 'at']);
    INC.forEach(i => { i.steps = i.steps.map(s => s + evil + ' \`' + evil + '\`'); i.tl.forEach(line => { line[0] += evil; line[1] += evil; }); });
    poison(CHECKS, ['name', 'target', 'group', 'every', 'last']);
    poison(RULES, ['name', 'todo', 'since', 'last', 'scope', 'badge']);
    poison(CHANNELS, ['name', 'desc']);
    poison(MAINT_WINS, ['name', 'when', 'rules', 'hosts', 'next']);
    poison(LOGS, ['msg', 'src', 'host', 'lvl', 'more']);
    RECENT.forEach(r => r.forEach((v, i) => { r[i] = v + evil; }));
    Object.assign(TEAM, {name: evil, oncall: evil, initials: evil});
    render();
  }`);
  const id = `db-primary${EVIL}`;
  const clean = (where) => assert.equal(app.document.querySelector('img'), null, where);
  const tour = [
    ['overview', []],
    [`overview/${id}`, ['[data-act=chartalert]', '#m-x']],
    ['incidents/inc-1', ['[data-act=move][data-arg=ack]', '[data-act=incmute]', '[data-act=check]']],
    ['uptime/storefront', ['[data-act=newcheck]', '#m-x', '[data-act=uedit]', '.msel-btn', '#m-x', '[data-act=upause]']],
    ['logs', ['.lrow', '.lsrc-btn', '[data-act=lrange][data-arg="7d"]']],
    ['alerts/disk-full', ['[data-act=amenu]', '[data-act=amute]', '[data-act=atab][data-arg=maintenance]', '[data-act=newwin]', '#m-x', '[data-act=atab][data-arg=channels]', '[data-act=atest]', '[data-act=newchan]', '#m-x', '[data-act=atab][data-arg=rules]', '[data-act=aedit]', '#re-yaml-btn', '#m-x', '[data-act=adup]', '#m-x', '[data-act=newrule]', '#re-scope .msel-btn', '#m-x', '[data-act=alogpick]', '.ll-row', '#m-x']],
    ['settings', ['[data-act=tune]', '[data-act=tunetab][data-arg=navigation]']],
  ];
  for (const [route, clicks] of tour) {
    if (route.startsWith('overview/')) app.run(`S.route = 'overview'; S.host = ${JSON.stringify(id)}; render()`);
    else await app.go(`#/${route}`);
    clean(route);
    for (const selector of clicks) {
      await app.click(selector);
      clean(`${route} ${selector}`);
    }
  }
  await palette(app, 'img');
  clean('palette');
  app.run('closeCmdk(); openAddHost()');
  clean('add host');
  assert.ok(app.document.body.textContent.includes(EVIL));
  assert.deepEqual(app.errors, []);
});

test('FR_UI_12 U2_12 server settings come from the hub and never go to localStorage', async (t) => {
  const app = await release(t, fakeHub({ settings: { quiet_enabled: true } }), { storage: { 'hw-quiet': '0', 'hw-scheme': 'gruvbox' } });
  await ready(app);
  assert.equal(app.run('AL.quiet'), true);
  app.run("setMode('light'); setScheme('github'); setCollapsed(true, {instant: true})");
  const keys = Object.keys(app.window.localStorage).sort();
  assert.deepEqual(keys.filter((k) => !['hw-mode', 'hw-quiet', 'hw-scheme', 'hw-side', 'hw-tune'].includes(k)), []);
  assert.equal(app.window.localStorage.getItem('hw-quiet'), '0');
});

test('FR_UI_03 U2_4 a brief cut shows nothing; a hub that is gone is offline and read-only within 10 s, then live again', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  const banner = app.document.getElementById('dstate');
  const states = new Set();
  const watch = setInterval(() => states.add(state(app)), 20);
  t.after(() => clearInterval(watch));
  hub.cut();
  await until(() => hub.streams.length === 2, 'the reconnect');
  assert.equal(hub.streams[1].headers['Last-Event-ID'], '1');
  assert.deepEqual([...states], ['live']);
  assert.equal(banner.hidden, true);

  hub.down = true;
  hub.cut();
  const started = Date.now();
  await until(() => state(app) === 'offline', 'offline', 10_000);
  assert.ok(Date.now() - started < 10_000);
  assert.match(banner.textContent, /Connection lost.*Cached snapshot.*Reconnect/s);
  assert.deepEqual(rows(app), ['web-1']);
  app.run("CAN_WRITE = true; document.getElementById('view').insertAdjacentHTML('beforeend', '<button data-act=aquiet>q</button>'); syncReadOnly()");
  const write = app.document.querySelector('[data-act=aquiet]');
  assert.equal(write.getAttribute('aria-disabled'), 'true');
  assert.equal(write.title, 'Needs a connection. Reconnect first.');

  hub.down = false;
  hub.hosts = [host('web-1'), host('web-2')];
  await app.click('[data-act=retryconn]');
  await until(() => state(app) === 'live' && rows(app).length === 2, 'live again');
  assert.equal(banner.hidden, true);
  assert.equal(hub.streams.filter((s) => s.open).length, 1);
});

test('FR_HUB_07 U2_4 events update the page; duplicates and late ones do nothing; resync and create refetch', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  const cpu = () => app.document.querySelector('[data-live="h-cpu-hst_web-1"]').textContent;
  const row = app.document.querySelector('tr.row');
  const update = (cpu_pct) => ({ host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest: { ...hub.hosts[0].latest, sampled_at: at(cpu_pct * 1000), cpu_pct } });
  hub.push('host.updated', update(57), 500);
  await until(() => cpu() === '57%', 'the new value');
  assert.equal(app.document.querySelector('tr.row'), row);
  hub.push('host.updated', update(1), 500);
  hub.push('host.updated', update(2), 499);
  hub.push('host.updated', update(58), 501);
  await until(() => cpu() === '58%', 'the newer value');
  hub.push('host.updated', update(3), 501);
  hub.push('host.updated', update(4), 499);
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(cpu(), '58%');
  const loads = () => hub.calls.filter((c) => c.key === 'GET /api/v1/hosts').length;
  const before = loads();
  hub.hosts = [host('web-1'), host('web-3')];
  hub.push('host.created', { host_id: 'hst_web-3', name: 'web-3', status: 'ok' }, 502);
  await until(() => rows(app).length === 2, 'the new host');
  hub.push('host.deleted', { host_id: 'hst_web-3' }, 503);
  await until(() => rows(app).length === 1, 'the host gone');
  hub.hosts = [host('web-9')];
  hub.push('resync', { reason: 'server_restart' }, 0);
  await until(() => rows(app)[0] === 'web-9', 'the refetch');
  assert.ok(loads() > before);
  hub.push('host.updated', { ...update(61), host_id: 'hst_web-9' }, 7);
  await until(() => app.view().includes('61%'), 'an event of a hub whose ids start lower');
});

test('FR_HUB_07 hosts edited in one round are fetched again once, not once per host', async (t) => {
  const names = ['web-1', 'web-2', 'web-3'];
  const hub = fakeHub({ hosts: names.map((name) => host(name)) });
  const app = await release(t, hub);
  await ready(app);
  await new Promise((resolve) => setTimeout(resolve, 500));
  const loads = () => hub.calls.filter((c) => c.key === 'GET /api/v1/hosts').length;
  const before = loads();
  hub.hosts = names.map((name) => host(name, { id: `hst_${name}`, group: { id: 'grp_2', name: 'Edge' } }));
  for (const h of hub.hosts) {
    hub.push('host.updated', { host_id: h.id, status: 'ok', presence_state: 'online', latest: h.latest, edited: true });
    await app.settle();
  }
  await until(() => app.view().includes('Edge'), 'the new group');
  await new Promise((resolve) => setTimeout(resolve, 500));
  assert.equal(loads(), before + 1);
});

test('FR_HUB_07 bye for a session that is gone signs out, a stream that just closes reconnects', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  hub.cut();
  await until(() => hub.streams.length === 2, 'the reconnect');
  assert.equal(app.document.getElementById('gate').hidden, true);
  hub.signedIn = false;
  hub.push('bye', {});
  await until(() => !app.document.getElementById('gate').hidden, 'signed out');
  await new Promise((resolve) => setTimeout(resolve, 1500));
  assert.equal(hub.streams.filter((s) => s.open).length, 0);
  assert.equal(hub.streams.length, 2);
});

test('FR_HUB_07 what changed between the first fetch and the stream is fetched on hello', async (t) => {
  const hub = fakeHub({ hosts: [host('web-1')] });
  const stream = hub.fetch;
  hub.fetch = async (url, init) => {
    if (String(url).endsWith('/stream')) {
      await new Promise((resolve) => setTimeout(resolve, 100));
      hub.hosts = [host('web-1'), host('web-2')];
    }
    return stream(url, init);
  };
  const app = await release(t, hub);
  await until(() => rows(app).length === 2, 'the host enrolled in between');
});

test('FR_AUTH_02 a screen left open for days still asks something every hour, so the session stays', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  await new Promise((resolve) => setTimeout(resolve, 100));
  const asked = () => hub.calls.filter((c) => c.key === 'GET /api/v1/hub/status').length;
  app.window.Date = Date;
  for (let hour = 1; hour <= 72; hour += 1) {
    const before = asked();
    t.mock.timers.setTime(Date.now() + 3_600_000);
    app.run('STORE.tick()');
    await app.settle();
    assert.ok(asked() > before, `hour ${hour}`);
  }
});

test('FR_UI_02 U2_1 U2_3 field errors go under their inputs, others to a toast, and 429 holds the button', async (t) => {
  const app = await release(t, fakeHub());
  await ready(app);
  t.mock.timers.enable({ apis: ['setTimeout'] });
  app.window.setTimeout = setTimeout;
  app.document.body.insertAdjacentHTML('beforeend', '<div><input id="f-name"><button id="b" title="Save it">Save</button></div>');
  const toasts = () => [...app.document.querySelectorAll('.toast .t-msg')].map((e) => e.textContent);
  const button = app.document.getElementById('b');
  app.run("showError(new ApiError('validation_failed', 'Validation failed', {status: 422, fields: [{field: 'name', message: 'Too long.'}]}), {inputs: {name: document.getElementById('f-name')}})");
  assert.equal(app.document.getElementById('f-name-err').textContent, 'Too long.');
  assert.deepEqual(toasts(), []);
  app.run("showError(new ApiError('validation_failed', 'Validation failed', {status: 422, fields: [{field: 'role', message: 'Unknown role.'}]}))");
  assert.deepEqual(toasts(), ['role: Unknown role.']);
  app.run("showError(new ApiError('rate_limited', 'Too many requests. Try again in 7 s.', {status: 429, retryAfter: 7}), {button: document.getElementById('b')})");
  assert.equal(button.getAttribute('aria-disabled'), 'true');
  assert.equal(button.title, 'Too many requests. Try again in 7 s.');
  app.run('syncReadOnly()');
  t.mock.timers.tick(6999);
  assert.equal(button.getAttribute('aria-disabled'), 'true');
  t.mock.timers.tick(1);
  assert.equal(button.getAttribute('aria-disabled'), null);
  assert.equal(button.title, 'Save it');
});

test('FR_UI_03 U2_11 the age of a silent host moves on without any event', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  const hub = fakeHub({ hosts: [host('web-1', { status: 'crit', presence: { state: 'offline', last_seen_at: new Date(Date.now() - 7 * 60_000).toISOString() } })] });
  const app = await release(t, hub);
  app.window.Date = Date;
  await ready(app);
  assert.match(app.view(), /No heartbeat · 7 min/);
  t.mock.timers.setTime(Date.now() + 5 * 60_000);
  app.run('STORE.tick()');
  await until(() => app.view().includes('No heartbeat · 12 min'), 'the new age');
});

test('FR_UI_03 O3 FR_HUB_07 O6 a hidden tab lets its stream go and reads everything again once seen', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  const hub = fakeHub();
  const app = await release(t, hub);
  app.window.Date = Date;
  await ready(app);
  await until(() => hub.streams.length === 1, 'the stream');
  let hidden = false;
  Object.defineProperty(app.document, 'hidden', { configurable: true, get: () => hidden });
  const turn = (to) => {
    hidden = to;
    app.document.dispatchEvent(new app.window.Event('visibilitychange'));
  };
  const timeout = app.window.setTimeout.bind(app.window);
  app.window.setTimeout = (run, ms) => timeout(run, ms === 60_000 ? 100 : ms);
  turn(true);
  t.mock.timers.setTime(Date.now() + 61_000);
  await until(() => hub.streams.every((s) => !s.open), 'every stream to close', 3000);
  await new Promise((resolve) => setTimeout(resolve, 1500));
  assert.deepEqual([hub.streams.length, hub.streams.filter((s) => s.open).length], [1, 0]);
  hub.hosts = [host('web-2')];
  hub.name = 'Grace Hopper';
  turn(false);
  await until(() => rows(app)[0] === 'web-2', 'the hosts read again');
  assert.equal(hub.streams.filter((s) => s.open).length, 1);
  assert.match(app.document.querySelector('.side-foot').textContent, /Grace Hopper/);
  assert.equal(state(app), 'live');

  hub.name = 'Ada Byron';
  hub.push('hub.status_changed', {});
  await until(() => app.document.querySelector('.side-foot').textContent.includes('Ada Byron'), 'the new name');
});

test('FR_UI_03 a connection change leaves an open dialog alone', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  app.run("openModal(html`<div class=\"m-foot\"><button id=\"kept\">x</button></div>`)");
  hub.down = true;
  hub.cut();
  await until(() => state(app) === 'offline', 'offline', 10_000);
  assert.ok(app.document.getElementById('kept'));
});

test('FR_METRIC_05 a host that reports without a CPU value yet is not shown as silent, and its row still updates', async (t) => {
  const first = host('web-1');
  const hub = fakeHub({ hosts: [{ ...first, latest: { ...first.latest, cpu_pct: null } }] });
  const app = await release(t, hub);
  await ready(app);
  const row = () => app.document.querySelector('tr.row').textContent;
  assert.doesNotMatch(row(), /No heartbeat|Waiting/);
  assert.match(row(), /—.*40%.*0\.50/s);
  hub.push('host.updated', { host_id: first.id, status: 'ok', presence_state: 'online', latest: { ...first.latest, cpu_pct: null, load15: 0.75 } });
  await until(() => row().includes('0.75'), 'the new load');
});

test('FR_UI_13 U2_9 thirty hosts updated over and over keep the same rows and node count', async (t) => {
  const hosts = Array.from({ length: 30 }, (_, i) => host(`node-${String(i).padStart(2, '0')}`));
  const hub = fakeHub({ hosts });
  const app = await release(t, hub);
  await ready(app);
  const count = () => app.document.getElementsByTagName('*').length;
  const round = async (r) => {
    for (const h of hosts) hub.push('host.updated', { host_id: h.id, status: 'ok', presence_state: 'online', latest: { ...h.latest, cpu_pct: 10 + (r % 3) } });
    await until(() => app.document.querySelector('[data-live="h-cpu-hst_node-29"]').textContent === `${10 + (r % 3)}%`, `round ${r}`);
  };
  await round(1);
  await new Promise((resolve) => setTimeout(resolve, 300));
  const nodes = count(), first = app.document.querySelector('tr.row');
  for (let r = 2; r <= 60; r++) await round(r);
  await new Promise((resolve) => setTimeout(resolve, 300));
  assert.equal(count(), nodes);
  assert.equal(app.document.querySelector('tr.row'), first);
});

test('FR_UI_13 every number in a host row and the KPIs follow the stream, and an edit shows without a reload', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  const row = () => [...app.document.querySelectorAll('tr.row td')].map((cell) => cell.textContent.trim());
  const latest = { ...hub.hosts[0].latest, cpu_pct: 61, mem_used_pct: 62, disk_used_pct: 93, load15: 2.5, net_rx_bps: 3e6, net_tx_bps: 2e6, uptime_seconds: 500_000 };
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest });
  await until(() => row()[3] === '61%', 'the new values');
  assert.deepEqual(row().slice(3, 9), ['61%', '62%', '93%', '2.50', '40 Mb/s', '5d 18h']);
  assert.ok(app.document.querySelector('[data-live="h-disk-hst_web-1"]').classList.contains('h2'));
  await until(() => app.document.querySelector('[data-live=ov-egress]').textContent === '16', 'what the host sends');
  hub.hosts = [host('web-1', { region: 'Singapore', latest })];
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest, edited: true });
  await until(() => row()[2] === 'Singapore', 'the new region');
  const shown = app.document.querySelector('tr.row');
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest: { ...latest, sampled_at: at(60_000), cpu_pct: 12, uptime_seconds: 600_000 } });
  await until(() => row()[3] === '12%', 'the next push');
  assert.equal(app.document.querySelector('tr.row'), shown);
});

test('FR_UI_13 hosts that wait or are paused do not break the order by status', async (t) => {
  const statuses = ['crit', 'pending', 'ok', 'paused', 'crit', 'warn', 'pending', 'ok', 'crit'];
  const app = await release(t, fakeHub({ hosts: statuses.map((status, i) => host(`h${i}`, { status, paused: status === 'paused' })) }));
  await ready(app);
  assert.deepEqual(rows(app), ['h0', 'h4', 'h8', 'h5', 'h2', 'h7', 'h1', 'h6', 'h3']);
});

test('FR_UI_03 U2_11 the clock is right where the local date is behind UTC', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.parse('2026-12-23T02:30:15.500Z') });
  const app = await release(t, fakeHub({ settings: { timezone: 'America/New_York' } }));
  app.window.Date = Date;
  await ready(app);
  assert.equal(app.document.getElementById('sb-time').textContent, '21:30:15');
});

test('FR_HUB_07 an event that arrives while the hosts are fetched wins over the answer', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  await new Promise((resolve) => setTimeout(resolve, 100));
  let answer;
  hub.routes['GET /api/v1/hosts'] = () => new Promise((resolve) => { answer = () => resolve(new Response(JSON.stringify({ items: [host('web-1')], next_cursor: null }))); });
  hub.push('incident.changed', {});
  await until(() => answer, 'the request');
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', latest: { ...hub.hosts[0].latest, cpu_pct: 66 } });
  await app.settle();
  answer();
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.match(app.view(), /66%/);
});

test('FR_UI_02 an answer that arrives after the sign-out shows nothing', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await ready(app);
  await new Promise((resolve) => setTimeout(resolve, 100));
  let answer;
  hub.routes['GET /api/v1/hosts'] = () => new Promise((resolve) => { answer = () => resolve(new Response(JSON.stringify({ items: hub.hosts, next_cursor: null }))); });
  app.run('STORE.retry()');
  await until(() => answer, 'the request');
  hub.signedIn = false;
  hub.push('bye', {});
  await until(() => !app.document.getElementById('gate').hidden, 'signed out');
  answer();
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.deepEqual([app.run('STORE.state.hosts.size'), app.run('STORE.state.me')], [0, null]);
});

test('FR_HUB_07 a host that changes status brings its event line, and more than one page of hosts is read', async (t) => {
  const hub = fakeHub();
  const pages = { '': [host('web-1')], next: [host('web-2')] };
  const answer = hub.fetch;
  hub.fetch = async (url, init) => {
    const { pathname, searchParams } = new URL(url, 'http://hub.test');
    if (pathname !== '/api/v1/hosts') return answer(url, init);
    const cursor = searchParams.get('cursor') ?? '';
    return new Response(JSON.stringify({ items: pages[cursor], next_cursor: cursor ? null : 'next' }));
  };
  const app = await release(t, hub);
  await until(() => rows(app).length === 2, 'both pages');
  await new Promise((resolve) => setTimeout(resolve, 100));
  hub.events = [{ id: 1, ts: at(), kind: 'host_offline', level: 'crit', host: { id: 'hst_web-1', name: 'web-1' }, text: 'web-1 stopped reporting' }];
  hub.push('host.updated', { host_id: 'hst_web-1', status: 'crit', status_reason: 'No heartbeat', presence_state: 'offline', latest: null });
  await until(() => app.view().includes('web-1 stopped reporting'), 'the event line');
});

test('FR_UI_03 Q_1 a reconnect under way is not announced as due in zero seconds', async (t) => {
  const app = await release(t, fakeHub());
  await ready(app);
  app.run("Object.assign(LIVE, {state: 'stale', retryAt: 0, attempt: 0}); syncBanner()");
  assert.match(app.document.getElementById('dstate').textContent, /Reconnecting… Read-only until then\./);
  app.run('LIVE.retryAt = appNow() + 6000; LIVE.attempt = 2; syncBanner()');
  assert.match(app.document.getElementById('dstate').textContent, /Reconnecting in 6s \(attempt 2\)… Read-only until then\./);
});
