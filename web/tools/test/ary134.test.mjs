import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { JSDOM } from 'jsdom';
import { release, until } from './harness.mjs';
import { check, fakeHub, rule, withBackups } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const WIDTH = 100;
const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const xOf = (transform) => Number(/translate\((-?[\d.]+)px/.exec(transform)?.[1] ?? 0);

async function open(t, hub, hash) {
  const app = await release(t, hub);
  const { window, document } = app;
  app.clock = 1000;
  app.elapsed = (travel) => (travel.startTime === null ? 0 : app.clock - travel.startTime);
  const option = (el) => el.matches('.seg > button, .tabs > button');
  const at = (el) => [...el.parentElement.querySelectorAll(':scope > button')].indexOf(el) * WIDTH;
  Object.defineProperties(window.HTMLElement.prototype, {
    offsetWidth: { configurable: true, get() { return option(this) ? WIDTH : 0; } },
    offsetHeight: { configurable: true, get() { return option(this) ? 28 : 0; } },
    offsetLeft: { configurable: true, get() { return option(this) ? at(this) : 0; } },
    offsetTop: { configurable: true, get() { return 0; } },
  });
  const travels = [];
  const leftOf = (el) => {
    const travel = travels.findLast((a) => a.on === el && a.frames[0].transform);
    const done = travel && app.elapsed(travel) / 220;
    if (!travel || done >= 1) return xOf(el.style?.transform);
    return xOf(travel.frames[0].transform) + (xOf(travel.frames[1].transform) - xOf(travel.frames[0].transform)) * done;
  };
  window.Element.prototype.getBoundingClientRect = function () {
    const left = this.matches('.pill') ? leftOf(this) : 0;
    return { left, top: 0, right: left + WIDTH, bottom: 28, width: WIDTH, height: 28 };
  };
  window.Element.prototype.animate = function (frames) {
    const animation = { on: this, frames, startTime: app.slow ? null : app.clock, finished: new Promise(() => {}), cancel() {}, get playState() { return app.elapsed(this) < 220 ? 'running' : 'finished'; } };
    travels.push(animation);
    return animation;
  };
  app.$ = (selector) => document.querySelector(selector);
  app.travel = (group) => travels.findLast((a) => a.on === app.$(`${group} > .pill`));
  app.at = (group) => xOf(app.$(`${group} > .pill`).style.transform) / WIDTH;
  const pointer = (type, el) => el.dispatchEvent(new window.MouseEvent(type, { bubbles: true, button: 0 }));
  app.down = (selector) => pointer('pointerdown', app.$(selector));
  app.up = (selector) => { pointer('pointerup', app.$(selector)); app.$(selector).click(); };
  app.press = (selector) => { app.down(selector); app.up(selector); };
  app.key = (selector) => { app.$(selector).dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); app.$(selector).click(); };
  await app.go(hash);
  return app;
}

function travelling(app, group, from, to, elapsed) {
  const travel = app.travel(group);
  assert.ok(travel, `the pill of ${group} is not travelling: it sits at ${app.at(group)}`);
  assert.deepEqual([...travel.frames.map((frame) => xOf(frame.transform) / WIDTH), app.elapsed(travel)], [from, to, elapsed]);
}

async function uptime(t) {
  const hub = fakeHub();
  hub.checks = [check('1'), check('2')];
  const app = await open(t, hub, '#/uptime');
  await until(() => app.$('.utools .tabs > .pill'), 'the tabs');
  return app;
}

const FAILING = '.tabs [data-arg=failing]';

test('FR_UI_09 ARY134_2 a redraw while the pill travels carries it on from where it was', async (t) => {
  const app = await uptime(t);
  app.press(FAILING);
  travelling(app, '.tabs', 0, 1, 0);
  for (const elapsed of [80, 150]) {
    app.clock = 1000 + elapsed;
    app.run('render()');
    travelling(app, '.tabs', 0, 1, elapsed);
  }
});

test('FR_UI_09 ARY134_2 the travel is counted from the first frame that shows it, however late a slow device draws it', async (t) => {
  const app = await uptime(t);
  app.slow = true;
  app.press(FAILING);
  app.clock = 1100;
  app.run('render()');
  travelling(app, '.tabs', 0, 1, 0);
  app.travel('.tabs').startTime = 1110;
  app.clock = 1150;
  app.run('render()');
  travelling(app, '.tabs', 0, 1, 40);
});

test('FR_UI_09 ARY134_2 data that arrives while the button is down does not cancel the travel', async (t) => {
  const app = await uptime(t);
  app.down(FAILING);
  app.run('render()');
  app.up(FAILING);
  const before = app.$('.tabs');
  await until(() => app.$('.tabs') !== before, 'the drawing that was owed');
  travelling(app, '.tabs', 0, 1, 0);
});

test('FR_UI_09 ARY134_2 a redraw before the press or after the travel starts nothing again', async (t) => {
  const app = await uptime(t);
  app.run('render()');
  app.press(FAILING);
  travelling(app, '.tabs', 0, 1, 0);
  app.clock += 220;
  app.run('render()');
  assert.equal(app.travel('.tabs'), undefined);
  assert.equal(app.at('.tabs'), 1);
});

test('FR_UI_09 ARY134_2 a second press during the travel leaves from where the pill is', async (t) => {
  const app = await uptime(t);
  app.press(FAILING);
  app.clock += 55;
  app.press('.tabs [data-arg=paused]');
  travelling(app, '.tabs', 0.25, 3, 0);
});

test('FR_UI_09 ARY134_2 a tab chosen from the keyboard does not travel, also after a redraw', async (t) => {
  const app = await uptime(t);
  app.key(FAILING);
  app.run('render()');
  assert.equal(app.travel('.tabs'), undefined);
  assert.equal(app.at('.tabs'), 1);
});

test('FR_UI_09 ARY134_1 the Incidents tabs travel although the list is read and drawn at once', async (t) => {
  const hub = withIncidents(fakeHub(), [incident('1'), incident('2', { status: 'ack', title: 'web-1 disk' })]);
  const app = await open(t, hub, '#/incidents');
  await until(() => app.$('.ilist .tabs > .pill') && app.$('.inbox .inc'), 'the list');
  app.press('.tabs [data-arg=ack]');
  await until(() => app.$('.inbox').textContent.includes('web-1 disk'), 'the acknowledged list');
  travelling(app, '.tabs', 0, 1, 0);
});

test('FR_UI_09 ARY134_4 Quiet hours plays to its end before the saved answer is drawn', async (t) => {
  const hub = fakeHub({ settings: { quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00' } });
  hub.rules = [rule('rul_offline')];
  const app = await open(t, hub, '#/alerts');
  await until(() => app.$('.as-q'), 'the switch');
  for (const pressed of ['false', 'true']) {
    const drawn = app.$('.as-q');
    app.press('.as-q');
    await pause(300);
    assert.ok(hub.calls.some((call) => call.key === 'PATCH /api/v1/hub/settings'), 'nothing was saved');
    assert.equal(app.$('.as-q') === drawn, true, 'the switch was drawn again in the middle of its animation');
    assert.equal(drawn.getAttribute('aria-pressed'), pressed);
    await until(() => app.$('.as-q') !== drawn, 'the drawing that was owed');
    assert.equal(app.$('.as-q').getAttribute('aria-pressed'), pressed);
  }
});

test('FR_UI_09 ARY134_4 going to another rule does not wait for the Quiet hours switch', async (t) => {
  const hub = fakeHub({ settings: { quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00' } });
  hub.rules = [rule('offline'), rule('disk')];
  const app = await open(t, hub, '#/alerts/rul_offline');
  await until(() => app.$('.as-q'), 'the switch');
  const drawn = app.$('.as-q');
  app.press('.as-q');
  app.run("go('#/alerts/rul_disk')");
  await pause(100);
  assert.notEqual(app.$('.as-q'), drawn);
  assert.equal(app.$('.arow[aria-current=true]').dataset.arg, 'rul_disk');
});

test('FR_UI_09 ARY134_4 Quiet hours from the keyboard is drawn as soon as it is saved', async (t) => {
  const hub = fakeHub({ settings: { quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00' } });
  hub.rules = [rule('rul_offline')];
  const app = await open(t, hub, '#/alerts');
  await until(() => app.$('.as-q'), 'the switch');
  const drawn = app.$('.as-q');
  app.key('.as-q');
  await pause(100);
  assert.notEqual(app.$('.as-q'), drawn);
});

const css = readFileSync(new URL('../../static/css/app.css', import.meta.url), 'utf8');

test('FR_UI_09 ARY134_3 every button, tab and segment has one edge of one strength on all four sides', (t) => {
  const flat = /^([^{}\n]+)\{--card-shadow:inset 0 0 0 1px var\(--line-2\)\}$/m.exec(css);
  assert.ok(flat, 'no rule gives buttons a flat edge');
  const covered = flat[1].split(',');
  for (const kind of ['.ghost', '.sec-btn', '.chart-act', '.seg button', '.tabs button', '.has-pill>.pill', '.inc', '.scheme', '.hintopt', '.lsrc-btn']) assert.ok(covered.includes(kind), `${kind} keeps the card edge with its lighter top`);
  const { window } = new JSDOM(`<style>${css}</style><button class="ghost primary btn">New rule</button><button class="pri-btn btn">Mark resolved</button><button class="nav-i btn" aria-current="page">Overview</button>`);
  t.after(() => window.close());
  for (const button of window.document.querySelectorAll('button')) assert.doesNotMatch(window.getComputedStyle(button).boxShadow, /(?<!0px )0px 1px( 0px)? inset|inset 0 1px/, `${button.textContent} has a lighter top edge`);
});

const shown = (name) => `.set-nav [data-arg=${name}]`;

async function settings(t) {
  const app = await open(t, withBackups(fakeHub()), '#/settings/account');
  await until(() => app.$('.set-nav > .pill') && app.$('#ac-sessions'), 'the Account page');
  return app;
}

for (const [name, at, landed] of [['hosts', 2, '.ho'], ['backups', 4, '.bk']]) {
  test(`FR_UI_09 ARY135_1 the first press on the ${name} tab of Settings travels, although its data is not read yet`, async (t) => {
    const app = await settings(t);
    app.press(shown(name));
    await until(() => app.$(landed), `the ${name} page with its data`);
    travelling(app, '.set-nav', 0, at, 0);
  });
}

test('FR_UI_09 ARY135_1 tabs that were scrolled sideways stay there when another one is chosen', async (t) => {
  const app = await settings(t);
  const scrolled = new WeakMap();
  Object.defineProperty(app.window.Element.prototype, 'scrollLeft', { configurable: true, get() { return scrolled.get(this) ?? 0; }, set(value) { scrolled.set(this, value); } });
  app.$('.set-nav').scrollLeft = 56;
  const before = app.$('.set-nav');
  app.press(shown('appearance'));
  await until(() => app.$('.set-nav') !== before && app.$('.set-nav > .pill'), 'the Appearance page');
  assert.equal(app.$('.set-nav').scrollLeft, 56);
});
