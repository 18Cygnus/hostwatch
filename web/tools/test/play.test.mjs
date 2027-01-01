import test from 'node:test';
import assert from 'node:assert/strict';
import { request } from 'node:http';
import path from 'node:path';
import { bundle, read } from '../bundle.mjs';
import { attach, build, createClock, readAddress, resume, wire } from '../play/panel.mjs';
import { serve } from '../play/serve.mjs';
import { BANNERS, FLOW, STATES } from '../play/states.mjs';
import { certIncident, tick, wall } from '../play/world.mjs';
import { answerProblems, eventProblems, propertiesOf } from './openapi.mjs';
import { boot, fromAfternoon, until } from './harness.mjs';

const problems = new Set();

async function play(t, search = '', hash = '', { tickMs = 0 } = {}) {
  const at = readAddress(search, hash);
  const world = build(at, 'http://play.test');
  const network = wire(world, at);
  const push = world.hub.push;
  world.hub.push = (event, data, as) => {
    eventProblems(event, data).forEach((p) => problems.add(p));
    return push(event, data, as);
  };
  const answer = world.hub.fetch;
  world.hub.fetch = async (url, init = {}) => {
    const response = await answer(url, init);
    const { pathname } = new URL(url, 'http://play.test');
    if (pathname !== '/api/v1/stream') {
      const body = await response.clone().json().catch(() => undefined);
      answerProblems(init.method ?? 'GET', pathname, response.status, body).forEach((p) => problems.add(p));
    }
    return response;
  };
  const gone = [];
  const app = await boot(t, { build: 'release', url: `http://play.test${world.path}${search}${world.hash}`, globals: { fetch: network.fetch, TextDecoder, Response } });
  const clock = createClock([app.window.Date, Date]);
  const control = attach(app.window, { world, network, at, clock, go: (url) => gone.push(url), tickMs });
  t.after(() => {
    control.stop();
    app.run('STORE.stream.stop()');
    world.hub.cut();
    clock.restore();
  });
  const $ = (selector) => app.document.querySelector(selector);
  const seen = () => ['#gate:not([hidden])', '.app:not([style*=hidden]) #view', '.dkm:not([hidden])', '#sysbar', '#modal-scrim:not([hidden])', '#dstate:not([hidden])', '#toasts', '#hw-selmenu:not([hidden])'].map((s) => $(s)?.textContent ?? '').join(' ').replace(/\s+/g, ' ');
  const shows = (pattern) => until(() => pattern.test(seen()), `${pattern} in: ${seen().slice(0, 900)}`, 4000);
  await control.ready;
  return { at, world, hub: world.hub, app, control, gone, $, seen, shows, window: app.window, document: app.document };
}

test('FR_UI_01 ARY106 each state shows what its name says, from the real app', async (t) => {
  fromAfternoon(t);
  for (const [screen, states] of Object.entries(STATES)) {
    for (const [id, entry] of Object.entries(states)) {
      await t.test(`${screen}.${id}`, async (t) => {
        const a = await play(t, `?state=${screen}.${id}`);
        await a.shows(entry.shows);
        await until(() => a.$(`.play [data-arg="${screen}.${id}"][aria-pressed=true]`), 'the state marked in the panel');
      });
    }
  }
});

test('FR_UI_01 ARY106 each system banner can be shown by itself', async (t) => {
  for (const [id, banner] of Object.entries(BANNERS)) {
    await t.test(id, async (t) => {
      const a = await play(t, `?banner=${id}`, '#/overview');
      await a.shows(banner.shows);
      assert.equal(a.document.querySelectorAll('#sysbar .sys').length, banner.banners ?? 1, a.$('#sysbar').textContent);
    });
  }
});

test('FR_UI_01 ARY106 every screen of the app has a state of its own', async (t) => {
  const a = await play(t, '', '#/overview');
  const sections = a.app.run('Object.values(SECTIONS).flat().map(([k]) => k)');
  const routed = /S\.route = \[([^\]]+)\]\.includes/.exec(read('static/js/04-state-routing.js'))[1].match(/\w+/g);
  const pending = a.app.run('[...PENDING]');
  const gates = a.app.run('Object.keys(GATE_TITLES)').map((k) => ({ 404: 'link', 410: 'link' })[k] ?? k);
  const parts = a.app.run('Object.keys(SETTINGS)').map((k) => ({ account: 'settings', appearance: 'settings' })[k] ?? k);
  for (const screen of new Set([...sections, ...routed, ...gates, ...parts, 'host', 'addhost'])) {
    if (!pending.includes(screen)) assert.ok(Object.keys(STATES[screen] ?? {}).length, `${screen} has no state in web/tools/play/states.mjs`);
  }
});

const fill = (a, selector, value) => {
  const input = a.$(selector);
  input.value = value;
  input.dispatchEvent(new a.window.Event('input', { bubbles: true }));
};
const press = async (a, selector) => {
  await until(() => a.$(selector) && !a.$(selector).disabled && !a.$(selector).getAttribute('aria-disabled'), `${selector} in: ${a.seen().slice(0, 600)}`);
  a.$(selector).click();
};
const reaches = (a, step) => until(() => a.window.location.search.includes(`step=${step}`), `the step ${step}, still ${a.window.location.search} in: ${a.seen().slice(0, 600)}`, 15000);

test('FR_SETUP_06 ARY106 the whole first run works by hand, from the setup code to the invited viewer', async (t) => {
  const a = await play(t, '', '', { tickMs: 200 });
  await a.shows(/Set up hostwatch/);
  fill(a, '#g-setup_code', 'PLAY-GRND-2345');
  await press(a, '[data-step="1"] [type=submit]');
  await press(a, '[data-step="2"] [type=checkbox]');
  await press(a, '[data-step="2"] [type=submit]');
  await until(() => !a.$('[data-step="3"]').hidden, 'the admin step');
  fill(a, '#g-email', 'ada@example.com');
  fill(a, '#g-display_name', 'Ada Lovelace');
  fill(a, '#g-password', 'correct horse battery');
  await press(a, '[data-step="3"] [type=submit]');
  await reaches(a, 'login');
  await a.shows(/Your account is ready/);
  fill(a, '#g-email', 'ada@example.com');
  fill(a, '#g-password', 'correct horse battery');
  await press(a, '.gate [type=submit]');
  await reaches(a, 'host');
  await a.shows(/No hosts yet.*|First steps/);
  await press(a, '[data-act=addhost]');
  await press(a, '#ah-create');
  await press(a, '#ah-copy');
  await until(() => /web-1 is reporting/.test(a.seen()), 'the first host', 9000);
  await reaches(a, 'channel');
  await press(a, '#ah-done');
  await press(a, '.steps [data-act=newchan]');
  await press(a, '#ch-save');
  await press(a, '#ch-test');
  await reaches(a, 'alert');
  assert.equal(a.hub.onboarding.channel_tested, true);
  await press(a, '#ch-done');
  await until(() => a.hub.incidents.length === 1, 'the alert arrives', 9000);
  await a.app.go('#/incidents');
  await a.shows(/web-1 disk at 93%/);
  await reaches(a, 'ack');
  await press(a, '[data-act=move][data-arg=ack]');
  await reaches(a, 'recover');
  await reaches(a, 'backup');
  assert.equal(a.hub.incidents[0].status, 'resolved');
  await a.app.go('#/settings/backups');
  await press(a, '[data-act=bkrun]');
  await reaches(a, 'invite');
  await press(a, '.play [data-play=step][data-arg="8"]');
  const next = new URL(a.gone.at(-1), 'http://play.test');
  const b = await play(t, next.search, next.hash);
  await b.shows(/You are invited.*Role: viewer/);
  fill(b, '#g-display_name', 'Sam Rivera');
  fill(b, '#g-email', 'sam@example.com');
  fill(b, '#g-password', 'correct horse battery');
  await press(b, '.gate [type=submit]');
  await until(() => b.window.sessionStorage.getItem('hw-play-at')?.includes('step=done'), 'the playground remembers where the invited person lands');
  const c = await play(t, new URL(b.window.sessionStorage.getItem('hw-play-at'), 'http://play.test').search, '#/overview');
  await c.shows(/web-1/);
  assert.equal(c.app.run('TEAM.role'), 'viewer');
  assert.equal(c.$('[data-act=addhost]'), null);
});

const choose = (a, act, arg) => a.$(`.play [data-play="${act}"][data-arg="${arg}"]`).click();
const gone = (a) => new URL(a.gone.at(-1), 'http://play.test');

test('AC ARY106 every choice of the panel is written in the address', async (t) => {
  const a = await play(t, '?state=overview.mixed&theme=dark', '#/overview');
  choose(a, 'state', 'overview.fifty');
  assert.deepEqual([gone(a).searchParams.get('state'), gone(a).searchParams.get('theme'), gone(a).hash], ['overview.fifty', 'dark', '#/overview']);
  choose(a, 'conn', 'offline');
  assert.equal(gone(a).searchParams.get('conn'), 'offline');
  choose(a, 'as', 'viewer');
  assert.equal(gone(a).searchParams.get('as'), 'viewer');
  const banner = a.$('.play select');
  banner.value = 'heartbeat';
  banner.dispatchEvent(new a.window.Event('change', { bubbles: true }));
  assert.equal(gone(a).searchParams.get('banner'), 'heartbeat');
  choose(a, 'start', '');
  assert.deepEqual([gone(a).searchParams.get('step'), gone(a).searchParams.get('state'), gone(a).searchParams.get('theme')], ['setup', null, 'dark']);
});

test('AC ARY106 the copy button gives an address that opens the same state', async (t) => {
  const a = await play(t, '?state=host.paused', '#/overview/hst_web-2');
  let copied = '';
  a.window.navigator.clipboard = { writeText: async (text) => { copied = text; } };
  choose(a, 'copy', '');
  await until(() => a.document.querySelector('.toast .t-msg')?.textContent === 'Link copied', 'the toast');
  const link = new URL(copied);
  assert.deepEqual([link.pathname, link.searchParams.get('state'), link.hash], ['/app.html', 'host.paused', '#/overview/hst_web-2']);
  const b = await play(t, link.search, link.hash);
  await b.shows(/web-2.*Paused/);
});

test('AC ARY106 a host state is applied to the host that is open', async (t) => {
  const a = await play(t, '?state=host.healthy', '#/overview/hst_db-1');
  choose(a, 'state', 'host.disk90');
  assert.equal(gone(a).hash, '#/overview/hst_db-1');
});

test('AC ARY106 the app cannot take the address away from the playground', async (t) => {
  const a = await play(t, '?state=overview.one', '#/overview');
  assert.equal(a.window.location.pathname, '/app.html');
  a.window.history.replaceState(null, '', '/invite');
  assert.deepEqual([a.window.location.pathname, a.window.location.search], ['/app.html', '?state=overview.one']);
  a.window.history.pushState(null, '', '/#/incidents');
  assert.deepEqual([a.window.location.pathname, a.window.location.search, a.window.location.hash], ['/app.html', '?state=overview.one', '#/incidents']);
});

test('AC ARY106 each step of the first run can be skipped to, and taken back', async (t) => {
  const looks = { setup: /Set up hostwatch/, login: /Sign in/, host: /No hosts yet/, channel: /web-1/, alert: /web-1/, ack: /web-1 disk at 93%.*Acknowledge/, recover: /Acknowledged by Ada Lovelace/, backup: /web-1/, invite: /You are invited/, done: /web-1/ };
  for (const [i, step] of FLOW.entries()) {
    await t.test(step.id, async (t) => {
      const a = await play(t, `?step=${step.id}`);
      await a.shows(looks[step.id]);
      assert.ok(a.$('.play').textContent.includes(`${step.title}. ${step.hint}`), a.$('.play').textContent);
      assert.match(a.$('.play').textContent, new RegExp(`${i + 1} of ${FLOW.length}`));
      if (i < FLOW.length - 1) {
        choose(a, 'step', i + 1);
        assert.equal(gone(a).searchParams.get('step'), FLOW[i + 1].id);
      }
      if (i > 0) {
        choose(a, 'step', i - 1);
        assert.equal(gone(a).searchParams.get('step'), FLOW[i - 1].id);
      }
    });
  }
});

test('AC ARY106 a step of the first run starts clean, whatever was changed on the one before', async (t) => {
  const a = await play(t, '?step=backup&later=5&theme=dark', '#/settings/backups');
  choose(a, 'step', 8);
  assert.deepEqual([gone(a).search, gone(a).hash], ['?step=invite&theme=dark', '#token=hwi_TEST']);
});

test('AC ARY106 after an invite state is accepted the reload lands on the hub as the new viewer', async (t) => {
  const a = await play(t, '?state=invite.new');
  fill(a, '#g-display_name', 'Sam Rivera');
  fill(a, '#g-email', 'sam@example.com');
  fill(a, '#g-password', 'correct horse battery');
  await press(a, '.gate [type=submit]');
  await until(() => a.window.sessionStorage.getItem('hw-play-at')?.includes('step=done'), 'where the reload will go');
  assert.equal(a.hub.role, 'viewer');
});

test('AC ARY106 the fake hub does what the screens ask: events of one host, a verified backup, a command that runs out', async (t) => {
  const a = await play(t, '?state=backups.healthy', '#/settings/backups');
  const events = async (query) => (await (await a.hub.fetch(`/api/v1/events${query}`)).json()).items.map((e) => e.host?.name);
  assert.deepEqual(await events('?host_id=hst_db-1'), ['db-1']);
  assert.ok((await events('')).length > 1);
  await press(a, '[data-act=bkverify]');
  await until(() => a.hub.runs[0].verified_at, 'the verification');

  const b = await play(t, '?state=addhost.waiting', '#/overview');
  choose(b, 'jump', 1);
  choose(b, 'jump', 1);
  await b.shows(/This command expired at/);
});

test('AC ARY106 a time of day that has not come yet today is yesterday', (t) => {
  const real = Date.now;
  t.after(() => { Date.now = real; });
  Date.now = () => Date.parse('2026-03-10T18:00:00Z');
  assert.equal(wall(3), '2026-03-09T20:00:00.000Z');
  assert.equal(wall(0), '2026-03-10T17:00:00.000Z');
});

test('AC ARY106 the clock moves forward and the address remembers how far', async (t) => {
  const a = await play(t, '?state=incidents.new', '#/incidents/inc_disk');
  await a.shows(/<1 min ago/);
  choose(a, 'jump', 0);
  await a.shows(/5 min ago/);
  assert.equal(new URL(a.window.location.href).searchParams.get('later'), '5');
  choose(a, 'jump', 1);
  await a.shows(/1 h.* ago/);
  assert.equal(new URL(a.window.location.href).searchParams.get('later'), '65');
  choose(a, 'jump', 2);
  await until(() => /Clock.*08:00 WIB/.test(a.$('.play').textContent), 'the next morning');
});

test('AC ARY106 an address with a moved clock opens that far ahead', async (t) => {
  const a = await play(t, '?state=incidents.new&later=65', '#/incidents/inc_disk');
  await a.shows(/1 h.* ago/);
});

test('AC ARY106 the next morning has the backup of the night', async (t) => {
  fromAfternoon(t);
  const a = await play(t, '?state=backups.healthy', '#/settings/backups', { tickMs: 100 });
  await a.shows(/Last backup finished/);
  const before = a.hub.runs.length;
  choose(a, 'jump', 2);
  await until(() => a.hub.runs.length === before + 1, 'one more backup');
  await a.shows(/Last backup finished today at 03:00/);
});

test('AC ARY106 loading, stale and offline look as they do against a hub', async (t) => {
  await t.test('loading', async (t) => {
    const a = await play(t, '?state=overview.mixed&conn=loading', '#/overview');
    await new Promise((resolve) => setTimeout(resolve, 600));
    assert.equal(a.$('.app').style.visibility, '', 'the skeleton is shown, not the wait for the hub');
    assert.ok(a.$('#view .sk-page'), a.seen().slice(0, 300));
    assert.equal(a.$('tr.row'), null);
  });
  await t.test('polling', async (t) => {
    const a = await play(t, '?state=overview.mixed&conn=polling', '#/overview');
    await new Promise((resolve) => setTimeout(resolve, 2500));
    await until(() => a.app.run('LIVE.state') === 'polling', 'polling', 9000);
    assert.equal(a.$('#sb-note').textContent, 'Updating every 5 s');
    assert.ok(a.$('tr.row'));
  });
  for (const [conn, says] of [['stale', /Data last updated/], ['offline', /Connection lost/]]) {
    await t.test(conn, async (t) => {
      const a = await play(t, `?state=overview.mixed&conn=${conn}`, '#/overview');
      await until(() => says.test(a.$('#dstate').textContent), `the ${conn} bar`, 9000);
      assert.ok(a.$('tr.row'), 'the last known hosts stay on screen');
    });
  }
});

test('AC ARY106 a viewer is offered nothing to change', async (t) => {
  const a = await play(t, '?state=overview.mixed&as=viewer', '#/overview');
  await a.shows(/edge-jk-1/);
  assert.equal(a.$('[data-act=addhost]'), null);
});

test('AC ARY106 the sign that this is no real hub is on every screen and is not a banner', async (t) => {
  for (const state of ['setup.start', 'overview.mixed', 'link.notfound']) {
    const a = await play(t, `?state=${state}`);
    const mark = a.$('.play-mark');
    assert.equal(mark.textContent, 'Playground');
    assert.equal(mark.parentElement, a.document.body);
    assert.equal(a.$('#sysbar').textContent, '');
  }
});

test('AC ARY106 make play serves the app of this checkout and the old prototype', async (t) => {
  const server = await serve({ port: 0 });
  t.after(() => server.close());
  const base = `http://127.0.0.1:${server.address().port}`;
  const get = async (path) => {
    const response = await fetch(base + path);
    return [response.status, await response.text()];
  };
  for (const path of ['/app.html', '/', '/login', '/invite', '/nothing-here']) {
    const [status, body] = await get(path);
    assert.equal(status, 200, path);
    assert.match(body, /<script type="module" src="\/tools\/play\/play\.mjs"><\/script>/, path);
    assert.doesNotMatch(body, /src="\/js\/app\.js"/, path);
  }
  assert.deepEqual(await get('/js/app.js'), [200, bundle('release')]);
  assert.deepEqual(await get('/js/api/store.js'), [200, read('static/js/api/store.js')]);
  assert.deepEqual(await get('/css/app.css'), [200, read('static/css/app.css')]);
  assert.deepEqual(await get('/lama.html'), [200, read('app.html')]);
  assert.equal((await get('/tools/play/play.mjs'))[0], 200);
  assert.equal((await get('/tools/test/fakehub.mjs'))[0], 200);
  for (const path of ['/tools/node_modules/jsdom/package.json', '/tools/package.json', '/tools/bundle.mjs', '/missing.js']) assert.equal((await get(path))[0], 404, path);
  const raw = (path) => new Promise((resolve) => request({ host: '127.0.0.1', port: server.address().port, path }, (response) => resolve(response.resume().statusCode)).end());
  for (const path of ['/../embed.go', '/js/../../embed.go', '/%2e%2e/%2e%2e/go.mod', '/js/..%2f..%2fembed.go', '/..\\embed.go']) assert.equal(await raw(path), 404, path);
});

test('AC ARY106 the files the browser loads import nothing that only Node has', () => {
  const seen = new Set();
  const walk = (file) => {
    if (seen.has(file)) return;
    seen.add(file);
    for (const [, from] of read(file).matchAll(/^import [^']*'([^']+)';$/gm)) {
      assert.ok(from.startsWith('.'), `${file} imports ${from}`);
      walk(path.join(path.dirname(file), from));
    }
  };
  walk('tools/play/play.mjs');
  assert.ok(seen.size >= 6, [...seen].join());
});

test('AC ARY106 the data runs by itself and stays near the state it was set to', async (t) => {
  const a = await play(t, '?state=overview.mixed', '#/overview');
  const [web] = a.hub.hosts;
  const start = web.latest.cpu_pct;
  const first = web.latest.sampled_at;
  await new Promise((resolve) => setTimeout(resolve, 20));
  const seen = [];
  for (let i = 0; i < 400; i++) {
    tick(a.hub);
    seen.push(web.latest.cpu_pct);
  }
  assert.notEqual(web.latest.sampled_at, first);
  assert.ok(new Set(seen).size > 1 && Math.min(...seen) >= start * 0.9 && Math.max(...seen) <= start * 1.1, `${start}: ${Math.min(...seen)} to ${Math.max(...seen)}`);
  await until(() => a.$(`[data-live="h-cpu-hst_web-1"]`)?.textContent === `${web.latest.cpu_pct}%`, 'the screen follows');
});

test('AC ARY106 a bare address starts at the setup, and a page the app loads itself comes back to the last state', () => {
  assert.equal(resume({ pathname: '/app.html', search: '', hash: '' }, '/app.html?state=host.paused').step, 'setup');
  assert.equal(resume({ pathname: '/app.html', search: '', hash: '#/incidents' }, null).step, null);
  const back = resume({ pathname: '/', search: '', hash: '' }, '/app.html?step=done&conn=stale&later=5#/overview');
  assert.deepEqual([back.step, back.conn, back.later, back.hash], ['done', 'stale', 5, '#/overview']);
  assert.equal(resume({ pathname: '/', search: '', hash: '' }, null).step, 'setup');
  const out = (state) => resume({ pathname: '/', search: '', hash: '' }, `/app.html?state=${state}`).state;
  assert.deepEqual(['link.notfound', 'link.gone', 'invite.taken'].map(out), ['overview.mixed', 'login.start', 'login.start'], 'the way out of a page outside the app leads out');
  assert.equal(readAddress('?state=overview.one&conn=sideways', '').conn, 'live');
});

test('AC ARY106 the runbook of the rule can be ticked on its incident', async (t) => {
  const a = await play(t, '?state=incidents.new', '#/incidents/inc_disk');
  await a.shows(/Run df -h.*Rotate or delete old logs/);
  await press(a, '.step-tick');
  await until(() => a.$('.step-tick[aria-checked=true]'), 'the tick');
  assert.deepEqual(a.hub.details.inc_disk.checked_steps, [0]);
});

test('AC ARY106 going back in the browser shows the state of the address it lands on', async (t) => {
  const land = (a, url) => {
    a.window.history.pushState(null, '', url);
    a.window.dispatchEvent(new a.window.Event('popstate'));
  };
  const a = await play(t, '?state=overview.one', '#/overview');
  land(a, '/app.html?state=overview.one#/incidents');
  assert.deepEqual(a.gone, []);
  land(a, '/app.html?state=overview.fifty#/overview');
  assert.deepEqual(a.gone, ['/app.html?state=overview.fifty#/overview']);
  const b = await play(t, '?step=ack', '#/incidents/inc_disk');
  land(b, '/app.html?step=alert#/overview');
  assert.deepEqual([b.gone, b.window.location.search], [[], '?step=ack']);
  await b.shows(/Avg CPU/i);
});

test('AC ARY106 the panel starts small, can be made taller, and stays so', async (t) => {
  const a = await play(t, '?state=overview.one', '#/overview');
  const tall = () => a.$('#tune').hasAttribute('data-tall');
  assert.deepEqual([tall(), a.$('.play-size').getAttribute('aria-label')], [false, 'Make the panel taller']);
  a.$('.play-size svg').dispatchEvent(new a.window.MouseEvent('click', { bubbles: true }));
  assert.deepEqual([tall(), a.window.localStorage.getItem('hw-play-tall'), a.$('.play-size').getAttribute('aria-label')], [true, '1', 'Make the panel shorter']);
  const b = await boot(t, { build: 'release', storage: { 'hw-play-tall': '1' }, globals: { fetch: a.hub.fetch, TextDecoder, Response } });
  const world = build(a.at, 'http://play.test');
  attach(b.window, { world, network: { cut() {} }, at: a.at, clock: { jump() {} }, go() {}, tickMs: 0 }).stop();
  b.run('STORE.stream.stop()');
  assert.ok(b.document.getElementById('tune').hasAttribute('data-tall'));
});

test('AC ARY106 the panel comes back where it was scrolled to', async (t) => {
  const a = await play(t, '?state=alerts.firing', '#/alerts/rul_disk');
  a.$('.tw-body').scrollTop = 140;
  a.window.dispatchEvent(new a.window.Event('pagehide'));
  assert.equal(a.window.sessionStorage.getItem('hw-play-scroll'), '140');
  a.$('.tw-body').scrollTop = 0;
  a.control.stop();
  attach(a.window, { world: a.world, network: { cut() {} }, at: a.at, clock: { jump() {} }, go() {}, tickMs: 0 }).stop();
  assert.equal(a.$('.tw-body').scrollTop, 140);
});

const hubOf = (state, step = null) => build({ state, step, conn: 'live', as: null, banner: null, later: 0, hash: '' }, 'http://play.test').hub;
const ask = async (hub, path) => (await hub.fetch(`/api/v1${path}`)).json();

test('AC ARY106 the fake hub never says what a hub would not', async (t) => {
  await t.test('a host over the limit of the disk rule is not healthy, and the numbers of a host agree', async () => {
    for (const [screen, states] of Object.entries(STATES)) {
      for (const id of Object.keys(states)) {
        for (const h of hubOf(`${screen}.${id}`).hosts.filter((x) => x.latest)) {
          const { disk_used_pct: pct, disk_used_bytes: used, disk_total_bytes: total, disks } = h.latest;
          assert.ok(h.status !== 'ok' || !(pct > 90), `${screen}.${id}: ${h.name} is ok with its disk at ${pct}%`);
          if (pct !== null) assert.ok(Math.abs(used / total * 100 - pct) < 0.1 && Math.max(...disks.filter((d) => !d.file_manager).map((d) => d.used_pct)) === pct, `${screen}.${id}: ${h.name} says ${pct}%, ${used} of ${total}`);
          else assert.deepEqual(disks, []);
        }
      }
    }
  });
  await t.test('a check lists its own incidents only', async () => {
    const hub = hubOf('uptime.failing');
    assert.deepEqual((await ask(hub, '/incidents?check_id=chk_api')).items.map((i) => i.title), ['API health is failing']);
  });
  await t.test('a rule whose host was deleted is switched off', async () => {
    const [found] = (await ask(hubOf('alerts.broken'), '/alert-rules')).items.filter((r) => r.status.health === 'broken');
    assert.deepEqual([found.enabled, found.status.state], [false, 'off']);
  });
  await t.test('rules are listed by urgency and then by name', async () => {
    const rank = { wake: 0, today: 1, log: 2 };
    const listed = (await ask(hubOf('alerts.firing'), '/alert-rules')).items.map((r) => `${rank[r.urgency]} ${r.name.toLowerCase()}`);
    assert.deepEqual(listed, [...listed].sort());
  });
  await t.test('wake rules without a working channel raise the banner', async () => {
    const said = async (...where) => (await ask(hubOf(...where), '/hub/status')).warnings;
    for (const state of ['alerts.nochannel', 'alerts.badchannel']) assert.deepEqual(await said(state), ['wake_channels_failing'], state);
    assert.deepEqual(await said('alerts.reentry'), ['secrets_need_reentry', 'wake_channels_failing']);
    assert.deepEqual(await said('alerts.beatfail'), ['heartbeat_failing']);
    assert.deepEqual(await said('backups.s3reentry'), ['secrets_need_reentry']);
    assert.deepEqual(await said('overview.mixed'), []);
    assert.deepEqual([await said(null, 'host'), await said(null, 'channel'), await said(null, 'alert')], [[], ['wake_channels_failing'], []]);
  });
  await t.test('a new hub has the groups and the quiet hours of a new hub, and every setting', async () => {
    const hub = hubOf(null, 'host');
    assert.deepEqual((await ask(hub, '/groups')).items.map((g) => g.name), ['Ungrouped', 'External']);
    const settings = await ask(hub, '/hub/settings');
    assert.equal(settings.quiet_enabled, false);
    assert.deepEqual(propertiesOf('HubSettings').filter((key) => settings[key] === undefined), []);
  });
  await t.test('what happens to an incident is on its timeline', async () => {
    const hub = hubOf('incidents.new');
    const [i] = hub.incidents;
    for (const verb of ['acknowledge', 'resolve', 'reopen']) await hub.fetch(`/api/v1/incidents/${i.id}/${verb}`, { method: 'POST', body: '{}' });
    assert.deepEqual((await ask(hub, `/incidents/${i.id}`)).timeline.map((e) => e.text), ['Reopened by Ada Lovelace', 'Resolved by Ada Lovelace', 'Acknowledged by Ada Lovelace', i.lede]);
    assert.equal(i.reopened_count, 1);
  });
});

test('AC ARY106 every answer and event of the hub follows the contract', () => {
  assert.deepEqual([...problems].sort(), []);
});

const everyState = () => Object.entries(STATES).flatMap(([screen, states]) => Object.keys(states).map((id) => [`${screen}.${id}`, hubOf(`${screen}.${id}`)]));
const inZone = (iso) => new Date(Date.parse(iso) + 7 * 3600_000);

test('AC ARY106 ARY119 in every state the fake hub keeps to what the hub writes', async (t) => {
  const states = everyState();
  await t.test('only a slow check warns, a certificate opens an incident', () => {
    for (const [name, hub] of states) for (const c of hub.checks) assert.ok(c.status !== 'warn' || c.last_result?.slow, `${name}: ${c.name} warns without being slow`);
    const cert = hubOf('uptime.cert');
    assert.ok(cert.incidents.some((i) => i.rule.kind === 'cert_expiry' && i.status === 'open' && i.check.id === cert.checks[0].id));
  });
  await t.test('a server a rule calls offline is offline', () => {
    for (const [name, hub] of states) for (const rule of hub.rules) for (const gap of rule.status.no_data ?? []) {
      if (gap.reason === 'offline') assert.equal(hub.hosts.find((h) => h.name === gap.subject_name).presence.state, 'offline', `${name}: ${gap.subject_name}`);
    }
  });
  await t.test('a weekly window runs next on its day at its time', () => {
    for (const [name, hub] of states) for (const w of hub.windows.filter((x) => x.kind === 'weekly')) for (const run of w.next_runs) {
      const start = inZone(run.starts_at);
      assert.deepEqual([['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'][start.getUTCDay()], start.toISOString().slice(11, 16)], [w.weekdays[0], w.start_time], name);
      assert.ok(Date.parse(run.ends_at) > Date.now() && Date.parse(run.starts_at) - Date.now() <= 7 * 86_400_000, `${name}: ${run.starts_at} is the next one`);
    }
  });
  await t.test('a certificate incident names the date', () => {
    assert.equal(certIncident(Date.UTC(2027, 8, 9)).title, 'Website certificate expires 9 Sep');
    for (const [name, hub] of states) for (const i of hub.incidents.filter((x) => x.rule.kind === 'cert_expiry')) assert.match(i.title, /^.+ certificate expires \d{1,2} [A-Z][a-z]{2}$/, name);
  });
  await t.test('an open incident has its event', () => {
    for (const [name, hub] of states) for (const i of hub.incidents.filter((x) => x.status !== 'resolved')) {
      assert.ok(hub.events.some((e) => i.rule.kind === 'check_failing' ? new RegExp(`^${i.check.name} is failing: unexpected status \\d+$`).test(e.text) : e.text.startsWith(i.title)), `${name}: nothing was written about ${i.title}`);
      if (i.host) assert.ok(hub.events.some((e) => e.host?.id === i.host.id), `${name}: ${i.host.name} has no event`);
    }
  });
  await t.test('a command lists servers that it added and that report', () => {
    for (const [name, hub] of states) for (const k of hub.tokens) {
      assert.equal(k.use_count, k.hosts.length, name);
      for (const x of k.hosts) {
        const h = hub.hosts.find((y) => y.id === x.id);
        assert.deepEqual([h?.presence.state, h?.created_at], ['online', x.enrolled_at], `${name}: ${x.name}`);
      }
    }
  });
  await t.test('a channel nobody edited was last changed when it was made', () => {
    for (const [name, hub] of states) for (const c of hub.channels) assert.equal(c.updated_at, c.created_at, `${name}: ${c.name}`);
  });
  await t.test('a server is as old as its enrollment', () => {
    for (const [name, hub] of states) for (const e of hub.events.filter((x) => x.kind === 'host_enrolled')) {
      const h = hub.hosts.find((x) => x.id === e.host?.id);
      if (h) assert.equal(h.created_at, e.ts, `${name}: ${h.name}`);
    }
  });
});

test('AC ARY106 ARY119 the install snippets are the ones the hub writes', async () => {
  const hub = hubOf('addhost.waiting');
  const template = read('../deploy/docker/compose.agent.yaml');
  for (const url of ['https://hub.example.net', 'http://192.168.1.10:8080']) {
    hub.publicUrl = url;
    const { secret, install } = await (await hub.fetch('/api/v1/enrollment-tokens', { method: 'POST', body: JSON.stringify({ ttl_seconds: 3600 }) })).json();
    const plain = url.startsWith('http://');
    const compose = template.replace('__HOSTWATCH_HUB_URL__', url).replace('__HOSTWATCH_VERSION__', hub.version).replace('__HOSTWATCH_TOKEN__', secret);
    assert.equal(install.one_liner, `curl -fsSL '${url}/install.sh' | sudo sh -s -- --token ${secret}${plain ? ' --allow-insecure-http' : ''}`);
    assert.equal(install.docker_compose, plain ? compose.replace('environment:\n', "environment:\n      HW_ALLOW_INSECURE_HTTP: '1'\n") : compose);
  }
});

test('AC ARY106 ARY119 while the hub has no internet an offline server is not called silent', () => {
  const clock = (iso) => inZone(iso).toISOString().slice(11, 16);
  for (const state of ['overview.mixed', 'overview.down', 'host.unjudged']) {
    const hub = build({ state, step: null, conn: 'live', as: null, banner: 'internet', later: 0, hash: '' }, 'http://play.test').hub;
    tick(hub);
    const offline = hub.hosts.filter((h) => h.presence.state === 'offline');
    assert.ok(offline.length, state);
    for (const h of offline) {
      const open = hub.incidents.find((i) => i.host?.id === h.id && i.status !== 'resolved');
      assert.deepEqual([h.status, h.status_reason], open ? [open.severity, open.title] : ['pending', `Not judged since ${clock(hub.status.offline_since)}`], `${state}: ${h.name}`);
    }
  }
});

test('AC ARY106 ARY119 the graph of a disk that recovered ends where the server reads', async () => {
  const hub = hubOf('incidents.resolved');
  const { chart } = await (await hub.fetch('/api/v1/incidents/inc_disk')).json();
  const read = hub.hosts.find((h) => h.id === 'hst_db-1').latest.disk_used_pct;
  const last = chart.values.findLast((v) => v !== null);
  assert.ok(Math.abs(last - read) <= 1, `the graph ends at ${last}, the server reads ${read}`);
});
