import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, check, fakeHub, host, rule } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

async function open(t, { rules = [], silences = [], setup, ...more } = {}, hash = '#/overview') {
  const hub = fakeHub(more);
  Object.assign(hub, { rules, silences });
  setup?.(hub);
  const app = await release(t, hub);
  app.window.Date = Date;
  Object.defineProperty(app.window.HTMLElement.prototype, 'offsetParent', { get() { return this.closest('[hidden]') ? null : app.document.body; }, configurable: true });
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const clean = (element) => element?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const text = (selector) => clean($(selector));
  const texts = (selector) => all(selector).map(clean);
  const key = (name, more = {}, on = app.document.activeElement) => {
    const event = new app.window.KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...more });
    on.dispatchEvent(event);
    return event;
  };
  const point = (element) => {
    element.dispatchEvent(new app.window.Event('pointerdown', { bubbles: true }));
    element.click();
  };
  const enter = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).focus();
    assert.equal(app.document.activeElement, $(selector), `${selector} takes focus`);
    const event = key('Enter');
    if (!event.defaultPrevented && $(selector)?.tagName === 'BUTTON') $(selector).click();
    await app.settle();
  };
  const palette = async (query) => {
    app.run('if (!cmdkOpen()) openCmdk()');
    const input = $('#cmdk-q');
    input.value = query;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
    await app.settle();
    return all('#cmdk-list .cmdk-r');
  };
  const found = async (query) => (await palette(query)).map((row) => clean(row.querySelector('.cm-t')));
  await until(() => $('tr.row, .empty-page'), 'the overview');
  if (hash !== '#/overview') await app.go(hash);
  return { hub, app, $, all, text, texts, key, point, enter, palette, found };
}

const later = 'Logs are not here yet. They come in a later version.';

test('FR_UI_01 FR_UI_11 U9_B1 Logs is in the sidebar and the More sheet as something that comes later', async (t) => {
  for (const role of ['admin', 'viewer']) {
    const a = await open(t, { role });
    const item = () => a.$('#side [data-arg=logs]');
    assert.equal(a.text('#side [data-arg=logs]'), 'Logs Soon', role);
    assert.equal(item().getAttribute('aria-label'), 'Logs, soon');
    a.app.run('openMobileSheet()');
    assert.equal(a.text('[data-ms-nav=logs]'), 'Logs Soon', role);
    a.app.run('closeMobileSheet({instant: true}); ROOT.dataset.side = "collapsed"; renderSide()');
    assert.equal(a.text('#side [data-arg=logs]'), 'Logs');
    assert.equal(item().dataset.tipSub, 'Soon');
    a.app.run('delete ROOT.dataset.side');
  }
});

test('FR_UI_01 FR_UI_11 U9_B1 the Logs page is one sentence, loads nothing and offers no control', async (t) => {
  const a = await open(t);
  const before = a.hub.calls.length;
  a.$('#side [data-arg=logs]').click();
  await until(() => a.app.window.location.hash === '#/logs' && a.text('#view').includes(later), 'the page');
  assert.match(a.text('#view'), /Soon/);
  assert.equal(a.all('#view :is(button, a, input, select, textarea, [tabindex])').length, 0);
  assert.equal(a.text('#top .crumb'), 'Logs');
  assert.equal(a.$('#top :is([data-act=llive], [data-act=lrange])'), null);
  assert.equal(a.app.document.title, 'Logs · hostwatch');
  assert.equal(a.$('#side [data-arg=logs]').getAttribute('aria-current'), 'page');
  assert.equal(a.key('/', {}, a.app.document.body).defaultPrevented, false);
  assert.deepEqual(a.hub.calls.slice(before).filter((c) => /log(?!in|out)/i.test(c.key)), []);
});

test('FR_UI_07 U9_B1 the palette lists Logs as coming later and does not open it', async (t) => {
  const a = await open(t);
  const [first] = await a.palette('logs');
  assert.match(first.textContent, /Go to Logs.*Coming later/);
  assert.equal(first.getAttribute('aria-disabled'), 'true');
  a.key('Enter', {}, a.$('#cmdk-q'));
  await a.app.settle();
  assert.equal(a.app.window.location.hash, '');
  assert.equal(a.$('#cmdk-scrim').hidden, false);
});

test('FR_UI_07 U9_B2 the palette finds every settings page and alert tab by the words people use', async (t) => {
  const a = await open(t);
  for (const [query, title] of [['account', 'Settings: Account'], ['users', 'Settings: Users'], ['invite', 'Settings: Users'], ['token', 'Settings: Account'], ['password', 'Settings: Account'], ['hub', 'Settings: Hub'], ['time zone', 'Settings: Hub'], ['retention', 'Settings: Hub'], ['groups', 'Settings: Hosts'], ['tags', 'Settings: Hosts'], ['appearance', 'Settings: Appearance'], ['s3', 'Go to Backups'], ['channels', 'Alert rules: Channels'], ['ntfy', 'Alert rules: Channels'], ['maintenance', 'Alert rules: Maintenance']]) {
    assert.equal((await a.found(query))[0], title, query);
  }
  assert.equal((await a.found('backups')).filter((title) => /Backups/.test(title)).length, 1);
  await a.palette('channels');
  a.key('Enter', {}, a.$('#cmdk-q'));
  await until(() => a.$('[data-act=atab][data-arg=channels][aria-pressed=true]'), 'the channels tab');
  await a.palette('maintenance');
  a.key('Enter', {}, a.$('#cmdk-q'));
  await until(() => a.$('[data-act=atab][data-arg=maintenance][aria-pressed=true]'), 'the maintenance tab from the alerts page');
  await a.palette('users');
  a.key('Enter', {}, a.$('#cmdk-q'));
  await until(() => a.app.window.location.hash === '#/settings/users', 'users');
});

test('FR_UI_02 U9_B2 a viewer is offered only the settings a viewer has', async (t) => {
  const a = await open(t, { role: 'viewer' });
  assert.equal((await a.found('account'))[0], 'Settings: Account');
  assert.equal((await a.found('channels'))[0], 'Alert rules: Channels');
  for (const query of ['users', 'invite', 'hub', 's3', 'backup', 'groups']) assert.deepEqual((await a.found(query)).filter((title) => /Users|Hosts|Hub|Backups/.test(title)), [], query);
});

test('FR_UI_09 U9_B3 Tab goes on from a link inside a dialog', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.publicUrl = 'http://localhost:8080'; } });
  a.$('#top [data-act=addhost]').click();
  await until(() => a.$('#ah-create:not([disabled])'), 'the options');
  a.$('#ah-create').click();
  await until(() => a.$('#ah-code'), 'the command');
  const link = a.$('#modal-scrim .m-warn a');
  assert.equal(link.textContent, 'Settings, Hub');
  for (const shiftKey of [false, true]) {
    link.focus();
    assert.equal(a.key('Tab', { shiftKey }).defaultPrevented, false, `shift ${shiftKey}`);
    assert.equal(a.app.document.activeElement, link);
  }
  a.$('#ah-done').focus();
  a.key('Tab');
  assert.equal(a.app.document.activeElement, a.$('#m-x'));
});

const rules = () => [rule('one', { name: 'One' }), rule('two', { name: 'Two' })];
const NESTED = 'button button, button a, a button, [role=button] :is(button, a, input), [role=switch] :is(button, a, input)';

test('FR_UI_09 U9_B4 a rule is opened with its name, and no control holds another', async (t) => {
  const a = await open(t, { rules: rules() }, '#/alerts');
  await until(() => a.$('.arow'), 'the rules');
  assert.deepEqual(a.all(NESTED), []);
  assert.equal(a.$('.arow').getAttribute('role'), null);
  assert.equal(a.$('.arow').getAttribute('tabindex'), null);
  const name = (id) => a.$(`.arow[data-arg=rul_${id}] button.a-nm`);
  assert.equal(name('one').textContent, 'One');
  assert.equal(name('one').getAttribute('aria-current'), 'true');
  await a.enter('.arow[data-arg=rul_two] button.a-nm');
  await until(() => a.app.window.location.hash === '#/alerts/rul_two', 'the second rule');
  await until(() => a.app.document.activeElement === name('two'), 'focus stays on the name');
  assert.equal(name('two').getAttribute('aria-current'), 'true');
  assert.equal(name('one').getAttribute('aria-current'), null);
  a.key('ArrowUp');
  await until(() => a.app.document.activeElement === name('one') && a.app.window.location.hash === '#/alerts/rul_one', 'focus follows the arrow');
  a.$('.arow[data-arg=rul_two] .a-scope').click();
  await until(() => a.app.window.location.hash === '#/alerts/rul_two', 'the rest of the row still opens it');
});

test('FR_UI_09 U9_B4 switching a rule off keeps focus on the name that has it', async (t) => {
  const a = await open(t, { rules: rules() }, '#/alerts');
  await until(() => a.$('.arow button.a-nm'), 'the rules');
  const name = () => a.$('.arow[data-arg=rul_one] button.a-nm');
  name().focus();
  a.$('.arow[data-arg=rul_one] .a-sw').click();
  await until(() => a.text('.arow[data-arg=rul_one] .a-last') === 'Off', 'off');
  assert.equal(a.app.document.activeElement, name());
});

const focused = (a) => a.app.document.activeElement?.id || a.app.document.activeElement?.tagName;

test('FR_UI_09 U9_B5 opening a page from the keyboard leaves focus in the page', async (t) => {
  const silence = { id: 'sil_1', rule: null, host: { id: 'hst_web-1', name: 'web-1' }, incident_id: null, starts_at: at(-60000), ends_at: at(3600000), reason: null, created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-60000), ended_at: null, active: true };
  const a = await open(t, { silences: [silence] });
  await a.enter('tr.row');
  await until(() => a.$('.detail h1'), 'the host');
  assert.equal(focused(a), 'view');
  a.key('Escape');
  await until(() => a.$('tr.row'), 'back');
  assert.equal(focused(a), 'view');
  await a.enter('[data-act=mutes]');
  await until(() => a.$('.apage'), 'maintenance');
  assert.equal(focused(a), 'view');
});

test('FR_UI_09 U9_B5 a first step taken from the keyboard leaves focus in the page', async (t) => {
  const a = await open(t);
  await a.enter('.steps [data-act=hbopen]');
  await until(() => a.$('#hb-url'), 'the heartbeat dialog');
  a.key('Escape');
  await a.app.settle();
  assert.equal(a.app.window.location.hash, '#/alerts');
  assert.equal(focused(a), 'view');
});

test('FR_UI_09 U9_B5 the sidebar keeps the focus it has when the page changes', async (t) => {
  const a = await open(t);
  await a.enter('#side [data-arg=incidents]');
  await until(() => a.app.window.location.hash === '#/incidents', 'incidents');
  assert.equal(a.app.document.activeElement, a.$('#side [data-arg=incidents]'));
});

const unnamed = ':is(span, div, i, p)[aria-label]:not([role])';

test('FR_UI_09 U9_B10 what has a spoken name has a role that carries it', async (t) => {
  const states = [
    rule('wait', { name: 'Waits', status: { ...rule('x').status, state: 'pending' } }),
    rule('quiet', { name: 'Quiet', status: { ...rule('x').status, state: 'muted', muted_until: at(3600000), fired_slots_7d: [3] } }),
    rule('fire', { name: 'Fires', urgency: 'log', status: { ...rule('x').status, state: 'firing', firing: [] } }),
  ];
  const silence = { id: 'sil_1', rule: { id: 'rul_quiet', name: 'Quiet' }, host: null, incident_id: null, starts_at: at(-60000), ends_at: at(3600000), reason: null, created_by: null, created_at: at(-60000), ended_at: null, active: true };
  const a = await open(t, { rules: states, silences: [silence] }, '#/alerts');
  await until(() => a.$('.arow .a-mute'), 'the rules');
  assert.deepEqual(a.all(unnamed).map((e) => e.outerHTML), []);
  assert.equal(a.$('.arow[data-arg=rul_wait] .a-pend').getAttribute('role'), 'img');
  assert.equal(a.$('.arow[data-arg=rul_quiet] .a-mute').getAttribute('role'), 'img');
  assert.equal(a.$('.arow .a7').getAttribute('role'), 'img');
});

test('FR_UI_09 U9_B10 the loading page says that it is loading', async (t) => {
  const a = await open(t);
  a.app.run('LIVE.state = "loading"; STORE.state.phase = "loading"; render()');
  const page = a.$('.sk-page');
  assert.deepEqual([page.getAttribute('role'), page.getAttribute('aria-label')], ['progressbar', 'Loading']);
  assert.deepEqual(a.all(unnamed), []);
});

test('FR_UI_09 U9_B10 an empty tooltip and an empty palette claim no role that needs content', async (t) => {
  const a = await open(t);
  assert.equal(a.$('[role=tooltip]:empty'), null);
  await a.palette('zzzzzz');
  assert.equal(a.$('#cmdk-list').getAttribute('role'), 'status');
  assert.match(a.text('#cmdk-list'), /No matches/);
  await a.palette('web');
  assert.equal(a.$('#cmdk-list').getAttribute('role'), 'listbox');
  a.app.run('closeCmdk(); showTip(document.getElementById("sb-live"))');
  assert.ok(a.text('[role=tooltip]'));
  assert.equal(a.$('[role=tooltip]').getAttribute('aria-hidden'), null);
  a.app.run('hideTip()');
  assert.equal(a.$('[role=tooltip]').getAttribute('aria-hidden'), 'true', 'a closed tooltip is not read');
});

test('FR_UI_01 FR_UI_11 U9_B12 Top processes says what it waits for', async (t) => {
  const a = await open(t, {}, '#/overview/hst_web-1');
  await until(() => a.$('.detail .two'), 'the host');
  const card = a.all('.detail .two .card')[0];
  assert.equal(card.querySelector('h3').textContent.replace(/\s+/g, ' '), 'Top processes Soon');
  assert.equal(card.querySelector('p').textContent, 'Needs the process collector, which comes in a later version.');
});

async function chart(t) {
  const a = await open(t, { setup: (hub) => { hub.series = (id, range) => Array.from({ length: { '1h': 60, '24h': 96, '7d': 84 }[range] }, (_, i) => (i === 10 ? 80 : i === 11 ? 3 : 42)); } }, '#/overview/hst_web-1');
  await until(() => a.$('.tips i'), 'the chart');
  return a;
}

test('FR_UI_09 U9_B13 a tap on the chart shows the values of that moment', async (t) => {
  const a = await chart(t);
  a.point(a.all('.tips i')[10]);
  assert.match(a.text('.tip[data-open]'), /CPU 80% · Memory 80%/);
  a.point(a.$('.detail h1'));
  assert.equal(a.$('.tip[data-open]'), null);
});

test('FR_UI_09 U9_B13 the chart says in one sentence what it shows, and the arrows read it point by point', async (t) => {
  const a = await chart(t);
  const svg = a.$('.chart-card svg[viewBox="0 0 800 140"]');
  assert.equal(svg.getAttribute('role'), 'img');
  assert.equal(svg.getAttribute('aria-label'), 'Last 24 hours. CPU latest 42%, from 3% to 80%. Memory latest 42%, from 3% to 80%.');
  assert.equal(svg.getAttribute('tabindex'), '0');
  svg.focus();
  a.key('ArrowLeft');
  assert.match(a.text('.ch-said'), /CPU 42%, Memory 42%/);
  for (let i = 0; i < 85; i++) a.key('ArrowLeft');
  assert.match(a.text('.ch-said'), /CPU 80%, Memory 80%/);
  a.key('ArrowRight');
  assert.match(a.text('.ch-said'), /CPU 3%, Memory 3%/);
  assert.equal(a.app.window.location.hash, '#/overview/hst_web-1');
});

test('FR_UI_09 U9_B14 a host opened from the keyboard appears without the entrance', async (t) => {
  const keyboard = await open(t);
  await keyboard.enter('tr.row');
  await until(() => keyboard.$('.split'), 'the host');
  assert.equal(keyboard.$('.split').classList.contains('enter'), false);
  const mouse = await open(t);
  mouse.point(mouse.$('tr.row'));
  await until(() => mouse.$('.split'), 'the host');
  assert.equal(mouse.$('.split').classList.contains('enter'), true);
});

const jumps = (a) => {
  const levels = a.all('#view :is(h1, h2, h3, h4, [role=heading])').map((h) => [Number(h.getAttribute('aria-level') ?? h.tagName[1]), h.textContent]);
  return levels.filter(([level], i) => level > (levels[i - 1]?.[0] ?? 0) + 1);
};

test('FR_UI_09 U9_B15 navigations are named, the top bar is a landmark and headings do not skip', async (t) => {
  const a = await open(t);
  assert.deepEqual(a.all('#side nav').map((n) => n.getAttribute('aria-label')), ['Observe', 'Configure', 'Scope']);
  assert.ok(a.all('nav').every((n) => n.getAttribute('aria-label')));
  assert.equal(a.$('#top').getAttribute('role'), 'banner');
  assert.deepEqual(jumps(a), [], 'overview with first steps');
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('.detail h1'), 'the host');
  assert.deepEqual(jumps(a), [], 'host');
});

test('FR_UI_09 U9_B16 a column that does not sort is not offered as a button', async (t) => {
  const a = await open(t);
  assert.deepEqual(a.all('.grid thead button:not([data-act])'), []);
  assert.deepEqual(a.texts('.grid thead th').filter((text) => /Region|Uptime|CPU · 24h/.test(text)), ['Region', 'Uptime', 'CPU · 24h']);
});

test('FR_UI_04 U9_B18 the wait for a slow hub does not say it cannot be reached', async (t) => {
  const a = await open(t);
  assert.equal(a.text('.hub-wait'), 'Waiting for the hub…');
});

const stops = (a, list) => a.all(`${list} button`).filter((b) => b.tabIndex >= 0).map((b) => b.id || b.dataset.arg);

test('FR_UI_09 U9_B6 the list of rules is one Tab stop, with arrows inside it', async (t) => {
  const a = await open(t, { rules: [...rules(), rule('three', { name: 'Three', urgency: 'wake' })] }, '#/alerts');
  await until(() => a.$('.arow button.a-nm'), 'the rules');
  assert.deepEqual(stops(a, '.arow'), ['an-rul_one']);
  a.$('#an-rul_one').focus();
  a.key('ArrowRight');
  assert.equal(a.app.document.activeElement, a.$('.arow[data-arg=rul_one] .a-sw'));
  a.key('ArrowLeft');
  assert.equal(a.app.document.activeElement, a.$('#an-rul_one'));
  a.key('ArrowDown');
  await until(() => a.app.document.activeElement === a.$('#an-rul_two'), 'the next rule');
  assert.deepEqual(stops(a, '.arow'), ['an-rul_two']);
  a.$('.arow[data-arg=rul_three] .a-sw').click();
  await until(() => a.text('.arow[data-arg=rul_three] .a-last') === 'Off', 'off');
  assert.deepEqual(stops(a, '.arow'), ['an-rul_two']);
});

test('FR_UI_09 U9_B6 the incident inbox is one Tab stop, with arrows inside it', async (t) => {
  const a = await open(t, { setup: (hub) => withIncidents(hub, [incident('a', { opened_at: at(-60000) }), incident('b', { opened_at: at(-120000) }), incident('c', { opened_at: at(-180000) })]) }, '#/incidents');
  await until(() => a.all('.inbox .inc').length === 3 && a.$('.inbox .inc[aria-current=true]'), 'the inbox');
  assert.deepEqual(stops(a, '.inbox'), ['inc_a']);
  a.$('.inbox .inc').focus();
  a.key('ArrowDown');
  await until(() => a.app.document.activeElement === a.$('.inc[data-arg=inc_b]'), 'the next incident');
  assert.deepEqual(stops(a, '.inbox'), ['inc_b']);
});

const inbox = async (t, list, more = {}) => {
  const a = await open(t, { ...more, setup: (hub) => withIncidents(hub, list) }, '#/incidents');
  await until(() => a.$('.inbox .none'), 'the empty list');
  return a;
};

test('FR_UI_04 U9_B9 an empty inbox says in the list what happens next', async (t) => {
  const fresh = await inbox(t, []);
  assert.equal(fresh.text('.inbox'), 'No incidents yet. One appears here when an alert rule fires.');
  assert.doesNotMatch(fresh.text('.story'), /Pick another tab/);
  const bare = await inbox(t, [], { hosts: [] });
  assert.equal(bare.text('.inbox'), 'No incidents yet. Add a server in Overview, so there is something to watch.');
  const acked = await inbox(t, [incident('a', { status: 'ack', acked_at: at() })]);
  assert.equal(acked.text('.inbox'), 'Nothing here. Pick another tab to see the rest.');
});

test('FR_UI_04 U9_B9 an inbox empty because of the scope says so', async (t) => {
  const a = await open(t, { hosts: [host('web-1'), host('edge-1', { group: { id: 'grp_2', name: 'Edge' } })], setup: (hub) => { hub.groups.push({ id: 'grp_2', name: 'Edge', is_system: false }); withIncidents(hub, [incident('a')]); } });
  a.app.run("ACT.scope('Edge')");
  await a.app.go('#/incidents');
  await until(() => a.$('.inbox .none'), 'the empty list');
  assert.equal(a.text('.inbox'), 'No incidents in Edge. Choose All hosts to see the rest.');
});

test('FR_UI_04 U9_B9 a hub without rules and a filter that matches none are told apart', async (t) => {
  const none = await open(t, {}, '#/alerts');
  await until(() => none.$('.alist'), 'the list');
  assert.match(none.text('.alist .u-none'), /^No rules yet\. New rule watches a disk, a server or a check\.$/);
  const viewer = await open(t, { role: 'viewer' }, '#/alerts');
  await until(() => viewer.$('.alist'), 'the list');
  assert.equal(viewer.text('.alist .u-none'), 'No rules yet. An admin can add one.');
  const some = await open(t, { rules: rules() }, '#/alerts');
  await until(() => some.$('.arow'), 'the rules');
  some.$('[data-act=afilter][data-arg=off]').click();
  await until(() => some.$('.alist .u-none'), 'the empty filter');
  assert.equal(some.text('.alist .u-none'), 'No rules match. Choose All to see every rule.');
});

test('FR_UI_04 U9_B9 a hub without checks and a filter that matches none are told apart', async (t) => {
  const none = await open(t, {}, '#/uptime');
  await until(() => none.$('.ulist .u-none'), 'the list');
  assert.equal(none.text('.ulist .u-none'), 'No checks yet. New check asks a website, a port or a server from the hub.');
  const viewer = await open(t, { role: 'viewer' }, '#/uptime');
  await until(() => viewer.$('.ulist .u-none'), 'the list');
  assert.equal(viewer.text('.ulist .u-none'), 'No checks yet. An admin can add one.');
  const some = await open(t, { setup: (hub) => { hub.checks = [check('api')]; } }, '#/uptime');
  await until(() => some.$('.urow'), 'the check');
  some.$('[data-act=utab][data-arg=paused]').click();
  await until(() => some.$('.ulist .u-none'), 'the empty tab');
  assert.equal(some.text('.ulist .u-none'), 'No paused checks.Show all checks');
});

const LONG = 'postgres-primary-with-a-very-long-descriptive-name.internal.example.com';

test('FR_UI_01 U9_B8 a name cut short can be read whole', async (t) => {
  const events = [{ id: 1, ts: at(), kind: 'host_online', level: 'ok', host: { id: 'hst_long', name: LONG }, text: 'back' }];
  const silence = { id: 'sil_1', rule: null, host: { id: 'hst_long', name: LONG }, incident_id: null, starts_at: at(-60000), ends_at: at(3600000), reason: null, created_by: null, created_at: at(-60000), ended_at: null, active: true };
  const a = await open(t, { events, silences: [silence], hosts: [host('long', { name: LONG, group: { id: 'grp_2', name: LONG } })], setup: (hub) => { hub.checks = [check('api', { name: LONG })]; hub.rules = [rule('one', { scope: { type: 'host', id: 'hst_long' } })]; } });
  await until(() => a.$('.mutes button') && a.$('.logs .log'), 'the overview');
  assert.ok(a.$('.mutes button').getAttribute('title').includes(LONG), 'the mute line');
  assert.equal(a.$('.log .mu').getAttribute('title'), LONG, 'the event stream');
  await a.app.go('#/overview/hst_long');
  await until(() => a.$('.hlist .name'), 'the host list');
  assert.equal(a.$('.hlist .name').getAttribute('title'), LONG, 'the host list');
  assert.equal(a.$('#top .crumb b').getAttribute('title'), LONG, 'the top bar');
  await a.app.go('#/alerts');
  await until(() => a.$('.arow .a-scope')?.textContent === LONG, 'the rules');
  assert.equal(a.$('.arow .a-scope').getAttribute('title'), LONG, 'the scope of a rule');
  await a.app.go('#/uptime');
  await until(() => a.$('.urow'), 'the checks');
  assert.equal(a.$('.urow b').getAttribute('title'), LONG, 'a check');
  assert.equal(a.$('.urow .u-name .mono').getAttribute('title'), 'HTTP · https://api.example.net/health', 'its target');
});

const writes = (a) => a.hub.calls.filter((c) => !c.key.startsWith('GET') && !c.key.endsWith('/preview')).map((c) => c.key);
const enterSaves = async (a, field, call) => {
  await until(() => a.$(field), field);
  const before = writes(a).filter((k) => k === call).length;
  a.$(field).focus();
  assert.equal(a.key('Enter').defaultPrevented, true, field);
  await until(() => writes(a).filter((k) => k === call).length === before + 1, call);
  await until(() => a.$('#modal-scrim').hidden || a.$('#modal-scrim').hasAttribute('data-leave'), 'closed');
};

test('FR_UI_09 U9_B7 Enter saves in every dialog, once', async (t) => {
  const a = await open(t, { rules: rules() }, '#/overview/hst_web-1');
  await until(() => a.$('[data-act=hostedit]'), 'the host');
  a.$('[data-act=hostedit]').click();
  await until(() => a.$('#he-role'), 'edit host');
  a.$('#he-role').value = 'database';
  await enterSaves(a, '#he-role', 'PATCH /api/v1/hosts/hst_web-1');
  await a.app.go('#/alerts/rul_one');
  await until(() => a.$('.udet [data-act=aedit]'), 'the rule');
  a.$('.udet [data-act=aedit]').click();
  await until(() => a.$('#re-name'), 'edit rule');
  a.$('#re-name').value = 'Renamed';
  await enterSaves(a, '#re-name', 'PATCH /api/v1/alert-rules/rul_one');
  a.$('[data-act=qedit]').click();
  await until(() => a.$('#q-digest_time'), 'quiet hours');
  a.$('#q-digest_time').value = '09:00';
  a.$('#q-digest_time').dispatchEvent(new a.app.window.Event('input', { bubbles: true }));
  await enterSaves(a, '#q-digest_time', 'PATCH /api/v1/hub/settings');
  a.$('[data-act=atab][data-arg=maintenance]').click();
  await until(() => a.$('[data-act=newwin]'), 'maintenance');
  a.$('[data-act=newwin]').click();
  await until(() => a.$('#mw-name'), 'new window');
  a.$('#mw-name').value = 'Patching';
  await enterSaves(a, '#mw-name', 'POST /api/v1/maintenance-windows');
  a.$('[data-act=atab][data-arg=channels]').click();
  await until(() => a.$('[data-act=newchan]'), 'channels');
  a.$('[data-act=newchan]').click();
  await until(() => a.$('#ch-name'), 'add channel');
  const before = writes(a).length;
  a.$('#ch-name').focus();
  a.key('Enter', { repeat: true });
  a.key('Enter', { isComposing: true });
  await a.app.settle();
  assert.equal(writes(a).length, before, 'a held or composing Enter saves nothing');
  a.key('Enter');
  await until(() => writes(a).length === before + 1 && a.$('#ch-topic-shown'), 'the channel');
});

test('FR_UI_09 U9_B7 a form in a dialog submits on its own, not twice', async (t) => {
  const a = await open(t, {}, '#/settings/hosts');
  await until(() => a.$('[data-act=groupnew]'), 'the hosts page');
  a.$('[data-act=groupnew]').click();
  await until(() => a.$('#ho-name'), 'the dialog');
  a.$('#ho-name').value = 'Lab';
  a.$('#ho-name').focus();
  assert.equal(a.key('Enter').defaultPrevented, false);
  await a.app.settle();
  assert.deepEqual(writes(a), []);
});

async function command(t) {
  const a = await open(t);
  a.$('#top [data-act=addhost]').click();
  await until(() => a.$('#ah-create:not([disabled])'), 'the options');
  a.$('#ah-create').click();
  await until(() => a.$('#ah-copy'), 'the command');
  assert.equal(a.app.document.activeElement, a.$('#ah-copy'));
  return a;
}

test('FR_UI_05 U9_B11 a command that dies leaves focus on Done and offers a new one', async (t) => {
  for (const hosts of [[], [{ id: 'hst_web-1', name: 'web-1', first_seen_at: at() }]]) {
    const a = await command(t);
    Object.assign(a.hub.tokens[0], { status: 'revoked', hosts, use_count: hosts.length });
    await until(() => a.$('#ah-again'), 'the offer');
    assert.equal(a.app.document.activeElement, a.$('#ah-done'), `${hosts.length} hosts`);
    assert.equal(a.text('#ah-again'), 'Create a new command');
    a.$('#ah-again').click();
    await until(() => a.$('#ah-create'), 'the options again');
  }
});

test('FR_UI_01 U9_B17 the removal command quotes its address and names Docker', async (t) => {
  const a = await open(t, { settings: { public_url: 'https://hub.example.net' } }, '#/overview/hst_web-1');
  await until(() => a.$('[data-act=hostedit]'), 'the host');
  a.$('[data-act=hostedit]').click();
  await until(() => a.$('#he-delete'), 'edit host');
  a.$('#he-delete').click();
  assert.equal(a.text('#modal-scrim .m-code'), "curl -fsSL 'https://hub.example.net/install.sh' | sudo sh -s -- --uninstall --purge");
  assert.match(a.text('#modal-scrim .m-body'), /With Docker Compose, run this in the folder of its compose\.yaml instead:\s*docker compose down -v/);
});

test('FR_UI_09 U9_B7 the Enter that ends a word in Safari saves nothing', async (t) => {
  const a = await open(t, {}, '#/overview/hst_web-1');
  await until(() => a.$('[data-act=hostedit]'), 'the host');
  a.$('[data-act=hostedit]').click();
  await until(() => a.$('#he-role'), 'edit host');
  a.$('#he-role').value = 'データ';
  a.$('#he-role').focus();
  a.key('Enter', { keyCode: 229 });
  await a.app.settle();
  assert.deepEqual(writes(a), []);
  assert.equal(a.$('#modal-scrim').hidden, false);
});

test('FR_UI_09 U9_B13 the value of a chart leaves with the chart', async (t) => {
  const a = await chart(t);
  const svg = () => a.$('.chart-card svg[tabindex]');
  svg().focus();
  a.key('ArrowLeft');
  assert.equal(a.$('.ch-x').hidden, false);
  a.app.run('render()');
  assert.equal(a.$('.ch-x').hidden, false);
  assert.equal(a.app.document.activeElement, svg());
  a.$('[data-act=range][data-arg="7d"]').click();
  await until(() => /7 days/.test(a.text('.chart-top h3')) && a.$('.ch-over'), 'the other range');
  assert.equal(a.$('.ch-x').hidden, true);
});

test('FR_UI_04 U9_B9 the way out of an empty list is one that works', async (t) => {
  const a = await open(t, { hosts: [host('web-1'), host('edge-1', { group: { id: 'grp_2', name: 'Edge' } })], setup: (hub) => { hub.checks = [check('api')]; } }, '#/uptime');
  await until(() => a.$('.urow'), 'the check');
  a.$('[data-act=utype][data-arg=Ping]').click();
  await until(() => a.$('.ulist .u-none'), 'no Ping checks');
  assert.equal(a.text('.ulist .u-none'), 'No Ping checks.Show all checks');
  a.$('[data-act=utype][data-arg=Ping]').click();
  a.$('[data-act=scope][data-arg=Edge]').click();
  await until(() => a.$('.ulist .u-none'), 'no checks in Edge');
  assert.equal(a.text('.ulist .u-none'), 'No checks in Edge. Choose All hosts to see the rest.');
  const viewer = await open(t, { role: 'viewer', hosts: [], setup: (hub) => withIncidents(hub, []) }, '#/incidents');
  await until(() => viewer.$('.inbox .none'), 'the empty list');
  assert.equal(viewer.text('.inbox .none'), 'No incidents yet. An admin can add a server to watch.');
});

test('FR_UI_09 U9_B5 a page opened from the palette has the focus', async (t) => {
  const a = await open(t);
  await until(() => a.$('tr.row'), 'the hosts');
  a.key('k', { ctrlKey: true });
  await a.palette('channels');
  a.key('Enter');
  await until(() => a.text('#view h2') === 'Channels', 'the tab');
  assert.equal(a.app.document.activeElement, a.$('#view'));
  a.app.run('openCmdk()');
  await a.palette('maintenance');
  a.key('Enter');
  await until(() => a.text('#view h2') === 'Maintenance', 'the other tab');
  assert.equal(a.app.document.activeElement, a.$('#view'));
});

test('FR_UI_09 U9_B4 a rule says its last state with its name', async (t) => {
  const a = await open(t, { rules: rules() }, '#/alerts');
  await until(() => a.$('.arow button.a-nm'), 'the rules');
  for (const id of ['one', 'two']) {
    const said = a.$(`#an-rul_${id}`).getAttribute('aria-describedby');
    assert.equal(a.$(`#${said}`), a.$(`.arow[data-arg=rul_${id}] .a-last`), id);
  }
});

test('FR_UI_09 U9_B6 End and Home go to the last and the first of the rules, the inbox, the hosts and the checks', async (t) => {
  const three = () => ['a', 'b', 'c'].map((id, i) => incident(id, { opened_at: at(-60000 * (i + 1)) }));
  const lists = [
    ['#/alerts', '.alist .a-nm', { rules: [...rules(), rule('three', { name: 'Three', urgency: 'log' })] }],
    ['#/incidents', '.inbox .inc', { setup: (hub) => withIncidents(hub, three()) }],
    ['#/overview/hst_web-2', '.hlist .host', { hosts: [host('web-1'), host('web-2'), host('web-3')] }],
    ['#/uptime', '.urow', { setup: (hub) => { hub.checks = [check('api'), check('shop'), check('www')]; } }],
  ];
  for (const [hash, row, more] of lists) {
    const a = await open(t, more, hash);
    await until(() => a.all(row).length === 3 && a.$(`${row}[aria-current=true]`), row);
    const ids = a.all(row).map((x) => x.dataset.arg);
    a.all(row)[1].focus();
    a.key('End');
    await until(() => a.app.document.activeElement.dataset.arg === ids.at(-1), `${row} last`);
    a.key('Home');
    await until(() => a.app.document.activeElement.dataset.arg === ids[0], `${row} first`);
  }
});

test('FR_UI_09 U9_B13 the arrows go on from the same moment after the chart is drawn again, or from the point last touched', async (t) => {
  const a = await chart(t);
  a.$('.chart-card svg[tabindex]').focus();
  for (let i = 0; i < 86; i++) a.key('ArrowLeft');
  assert.match(a.text('.ch-said'), /CPU 80%/);
  a.app.run('render()');
  a.key('ArrowRight');
  assert.match(a.text('.ch-said'), /CPU 3%/);
  a.key('Escape');
  a.point(a.all('.tips i')[9]);
  a.$('.chart-card svg[tabindex]').focus();
  a.key('ArrowRight');
  assert.match(a.text('.ch-said'), /CPU 80%/);
});

test('FR_UI_07 U9_B2 the words for signing out lead to Account', async (t) => {
  const a = await open(t);
  for (const query of ['sign out', 'logout', 'log out']) assert.equal((await a.found(query))[0], 'Settings: Account', query);
});

const drifting = (ms) => ({ state: 'online', last_seen_at: at(), clock_skewed: ms !== 0, clock_skew_ms: ms });

async function minutesPass(t, a, seconds) {
  const real = Date.now;
  let jump = 0;
  t.after(() => { Date.now = real; });
  Date.now = () => real() + jump;
  for (let passed = 0; passed < seconds; passed += 5) {
    jump += 5000;
    a.hub.streams.at(-1).write(': keepalive\n\n');
    await new Promise((resolve) => setTimeout(resolve, 20));
    a.app.run('STORE.tick()');
    await new Promise((resolve) => setTimeout(resolve, 260));
  }
}
const hostReads = (a) => a.hub.calls.filter((c) => c.key === 'GET /api/v1/hosts').length;

test('FR_UI_05 U9_B19 the drift of a clock is read again while its page is open, once a minute', async (t) => {
  const a = await open(t, { hosts: [host('web-1', { presence: drifting(400_000) })] }, '#/overview/hst_web-1');
  await until(() => a.$('.ah-warn')?.textContent.includes('6 min ahead'), 'the drift');
  a.hub.hosts = [host('web-1', { presence: drifting(3_600_000) })];
  const before = hostReads(a);
  await minutesPass(t, a, 75);
  await until(() => a.$('.ah-warn').textContent.includes('1 h ahead'), 'the new drift');
  const reads = hostReads(a) - before;
  assert.ok(reads >= 1 && reads <= 2, `${reads} reads in 75 s`);
});

test('FR_UI_05 U9_B19 a clock that is right and a page without a host read nothing more', async (t) => {
  for (const [presence, hash] of [[drifting(0), '#/overview/hst_web-1'], [drifting(400_000), '#/overview']]) {
    const a = await open(t, { hosts: [host('web-1', { presence })] }, hash);
    await until(() => a.$('.detail h1, tr.row'), hash);
    const before = hostReads(a);
    await minutesPass(t, a, 75);
    assert.equal(hostReads(a), before, hash);
  }
});

function drawer(a, width = 0) {
  const real = a.app.window.getComputedStyle.bind(a.app.window);
  a.app.window.getComputedStyle = (element, pseudo) => element.matches('.udet') ? { position: 'absolute' } : real(element, pseudo);
  Object.defineProperty(a.app.window.HTMLElement.prototype, 'clientWidth', { get() { return this.matches('.usplit') ? width : 0; }, configurable: true });
}

test('FR_UI_09 U9_B4 a panel over the rules takes the focus, and the list under it is out of reach until it closes', async (t) => {
  const a = await open(t, { rules: rules() }, '#/alerts');
  await until(() => a.$('.arow button.a-nm'), 'the rules');
  drawer(a);
  await a.enter('#an-rul_two');
  await until(() => a.app.document.activeElement === a.$('.udet .u-close'), 'the close button');
  assert.equal(a.$('.ulist').inert, true);
  a.key('Escape');
  await a.app.settle();
  assert.equal(a.$('.usplit[data-open]'), null);
  assert.equal(a.$('.ulist').inert, false);
  assert.equal(a.app.document.activeElement, a.$('#an-rul_two'), 'focus returns to the name that opened it');
  a.point(a.$('#an-rul_one'));
  await until(() => a.app.document.activeElement === a.$('.udet .u-close'), 'a tap on a phone also goes into the panel');
});

test('FR_UI_09 U9_B4 a panel beside the rest of the list leaves it in reach, and a click moves no focus', async (t) => {
  const a = await open(t, { rules: rules() }, '#/alerts');
  await until(() => a.$('.arow button.a-nm'), 'the rules');
  drawer(a, 600);
  await a.enter('#an-rul_two');
  await until(() => a.app.document.activeElement === a.$('.udet .u-close'), 'the close button');
  assert.equal(Boolean(a.$('.ulist').inert), false);
  a.key('Escape');
  await a.app.settle();
  a.point(a.$('#an-rul_one'));
  await until(() => a.$('.usplit[data-open]'), 'open again');
  assert.notEqual(a.app.document.activeElement, a.$('.udet .u-close'));
});

test('FR_UI_09 U9_B10 the connection bar is a named region', async (t) => {
  const a = await open(t);
  assert.deepEqual([a.$('#dstate').getAttribute('role'), a.$('#dstate').getAttribute('aria-label')], ['region', 'Connection']);
});

test('FR_UI_01 U9_B8 the second line of a row can be read whole', async (t) => {
  const a = await open(t, { rules: rules(), hosts: [host('web-1', { role: 'customer-facing-application-server' })] }, '#/alerts');
  await until(() => a.$('.a-sent'), 'the rules');
  assert.equal(a.$('.a-sent').getAttribute('title'), a.$('.a-sent').textContent);
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('.hlist .meta'), 'the host list');
  assert.equal(a.$('.hlist .meta').getAttribute('title'), 'customer-facing-application-server · Jakarta');
});

test('FR_UI_09 U9_B13 the latest value of a chart is the last one', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.series = () => Array.from({ length: 96 }, (_, i) => (i === 0 ? 20 : i === 95 ? 60 : 42)); } }, '#/overview/hst_web-1');
  await until(() => a.$('.tips i'), 'the chart');
  assert.match(a.$('.chart-card svg[tabindex]').getAttribute('aria-label'), /CPU latest 60%, from 20% to 60%\./);
});

test('FR_UI_05 U9_B11 a command that dies leaves focus alone when it is elsewhere', async (t) => {
  const a = await command(t);
  a.$('#ah-change').focus();
  a.hub.tokens[0].status = 'revoked';
  await until(() => a.$('#ah-again'), 'the offer');
  assert.equal(a.app.document.activeElement, a.$('#ah-change'));
});

test('FR_UI_09 U9_B5 a page that is only drawn again takes no focus', async (t) => {
  const a = await open(t);
  a.key('Shift', {}, a.app.document.body);
  a.app.run('render()');
  assert.equal(a.app.document.activeElement, a.app.document.body);
});

test('FR_UI_09 U9_B3 the Tab trap knows a select', async (t) => {
  const a = await open(t);
  a.app.run('openModal(html`<button id="first">First</button><select id="last"><option>one</option></select>`)');
  a.$('#first').focus();
  a.key('Tab', { shiftKey: true });
  assert.equal(a.app.document.activeElement, a.$('#last'));
});

test('FR_UI_01 FR_UI_11 U9_B1 Logs shows its page while the hub is being read again', async (t) => {
  const a = await open(t, {}, '#/logs');
  a.app.run('LIVE.state = "loading"; STORE.state.phase = "loading"; render()');
  assert.equal(a.$('.sk-page'), null);
  assert.ok(a.text('#view').includes(later));
});

test('FR_UI_01 ARY129 a rail that goes on below the screen says so, until it is at the end', async (t) => {
  const a = await open(t, { setup: () => {} }, '#/overview');
  const side = a.$('#side'), view = a.app.document.defaultView;
  let top = 0;
  Object.defineProperties(side, { scrollHeight: { get: () => 637 }, clientHeight: { get: () => 345 }, scrollTop: { get: () => top } });
  view.dispatchEvent(new view.Event('resize'));
  assert.ok(side.classList.contains('goes-on'));
  top = 292;
  side.dispatchEvent(new view.Event('scroll'));
  assert.ok(!side.classList.contains('goes-on'));
});
