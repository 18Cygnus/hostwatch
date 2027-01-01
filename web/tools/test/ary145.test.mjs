import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, check, fakeHub } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const LEFT = 40, WIDTH = 300;
const gap = (i) => i >= 40 && i < 50;
const hostSeries = (id, range) => Array.from({ length: { '1h': 60, '24h': 96, '7d': 84 }[range] }, (_, i) => (gap(i) ? null : i === 95 ? 7 : 20 + (i % 10)));

async function open(t, setup, hash, ready) {
  const hub = fakeHub();
  setup(hub);
  const app = await release(t, hub);
  app.window.Date = Date;
  app.window.Element.prototype.getBoundingClientRect = function () {
    const left = this.classList.contains('ch-x') ? LEFT + (parseFloat(this.style.left) / 100) * WIDTH : LEFT;
    return { left, top: 100, width: WIDTH, height: 140, right: left + WIDTH, bottom: 240 };
  };
  const $ = (selector) => app.document.querySelector(selector);
  await until(() => $('tr.row'), 'the overview');
  await app.go(hash);
  await until(() => $(ready), ready);
  const fire = (on, type, more = {}) => {
    const event = new app.window.Event(type, { bubbles: true, cancelable: true });
    for (const [key, value] of Object.entries({ clientX: 0, clientY: 150, pointerId: 1, pointerType: 'touch', isPrimary: (more.pointerId ?? 1) === 1, ...more })) Object.defineProperty(event, key, { value });
    on.dispatchEvent(event);
    return event;
  };
  const plot = () => $('[data-plot]');
  const x = (fraction) => LEFT + fraction * WIDTH;
  const down = (fraction, more) => fire(plot(), 'pointerdown', { clientX: x(fraction), ...more });
  const move = (fraction, more) => fire(plot(), 'pointermove', { clientX: x(fraction), ...more });
  const up = (fraction, more) => fire(plot(), 'pointerup', { clientX: x(fraction), ...more });
  const tap = (fraction) => { down(fraction); up(fraction); };
  const key = (name) => {
    const event = new app.window.KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true });
    plot().querySelector('svg').dispatchEvent(event);
    return event;
  };
  const reads = () => [...app.document.querySelectorAll('[data-read]')].map((e) => e.textContent);
  const crossing = () => {
    const line = $('.ch-x');
    return line && !line.hidden ? parseFloat(line.style.left) / 100 : null;
  };
  const viewBox = () => plot().querySelector('svg').getAttribute('viewBox').split(' ').map(Number);
  const wait = (ms) => new Promise((done) => setTimeout(done, ms));
  return { hub, app, $, fire, plot, x, down, move, up, tap, key, reads, crossing, viewBox, wait };
}

const hostChart = (t) => open(t, (hub) => { hub.series = hostSeries; }, '#/overview/hst_web-1', '[data-plot] .ch-over');

test('ARY145 FR_UI_09 the legend keeps one place for the values and never changes its width', async (t) => {
  const a = await hostChart(t);
  assert.deepEqual(a.reads(), ['7%', '7%']);
  const slot = a.$('.legend [data-read="0"]');
  assert.equal(slot.style.minWidth, '7ch');
  a.tap(0.45);
  assert.deepEqual(a.reads(), ['no data', 'no data'], 'a gap says so');
  a.tap(10 / 95);
  assert.deepEqual(a.reads(), ['20%', '20%']);
  assert.equal(a.$('.legend [data-read="0"]'), slot);
  assert.equal(slot.style.minWidth, '7ch');
});

test('ARY145 FR_UI_09 a tap snaps the crosshair to the nearest point, with a dot on each line and its time', async (t) => {
  const a = await hostChart(t);
  assert.equal(a.crossing(), null);
  a.tap(0.1053);
  assert.ok(Math.abs(a.crossing() - 10 / 95) < 1e-4, `${a.crossing()}`);
  assert.equal(a.plot().querySelectorAll('.ch-dot:not([hidden])').length, 2);
  assert.match(a.$('.ch-when').textContent, /^\d\d:\d\d$/);
  a.tap(0.45);
  assert.equal(a.plot().querySelectorAll('.ch-dot:not([hidden])').length, 0);
});

test('ARY145 FR_UI_09 the crosshair stays after the finger lifts, and a tap outside the chart takes it away', async (t) => {
  const a = await hostChart(t);
  a.tap(0.2);
  assert.notEqual(a.crossing(), null);
  const outside = a.$('.detail h1');
  a.fire(outside, 'pointerdown', { clientX: 200, clientY: 300 });
  a.fire(outside, 'pointerup', { clientX: 200, clientY: 380 });
  assert.notEqual(a.crossing(), null, 'a scroll elsewhere is not a tap');
  a.fire(outside, 'pointerdown', { clientX: 200, clientY: 300 });
  a.fire(outside, 'pointerup', { clientX: 201, clientY: 301 });
  assert.equal(a.crossing(), null);
});

test('ARY145 FR_UI_09 hold then drag moves the crosshair with the finger, a vertical swipe leaves the chart alone', async (t) => {
  const a = await hostChart(t);
  a.down(0.3);
  assert.equal(a.crossing(), null, 'nothing before the hold');
  await a.wait(260);
  assert.notEqual(a.crossing(), null);
  for (const fraction of [0.5, 0.75]) {
    a.move(fraction, { clientY: 60 });
    assert.ok(Math.abs(a.crossing() - fraction) < 0.01, `${a.crossing()} at ${fraction}`);
  }
  a.up(0.75);
  assert.ok(Math.abs(a.crossing() - 0.75) < 0.01);
  a.down(0.2);
  a.move(0.2, { clientY: 100 });
  await a.wait(260);
  a.fire(a.plot(), 'pointercancel');
  assert.ok(Math.abs(a.crossing() - 0.75) < 0.01, 'the page scrolled, the line did not move');
});

test('ARY145 FR_UI_09 the left edge of the screen is left to the back gesture', async (t) => {
  const a = await hostChart(t);
  a.fire(a.plot(), 'pointerdown', { clientX: 6 });
  a.fire(a.plot(), 'pointerup', { clientX: 6 });
  assert.equal(a.crossing(), null);
});

async function pinch(a, apart = [0.45, 0.55], to = [0.3, 0.7]) {
  a.down(apart[0]);
  a.down(apart[1], { pointerId: 2 });
  a.move(to[0]);
  a.move(to[1], { pointerId: 2 });
  a.up(to[1], { pointerId: 2 });
  a.up(to[0]);
  await a.wait(700);
}

test('ARY145 FR_UI_09 a pinch zooms time around the fingers, fits the axes and offers the way back', async (t) => {
  const a = await hostChart(t);
  const whole = a.viewBox();
  const ticks = a.$('.chart-card .xaxis').textContent;
  assert.equal(a.$('.ch-reset').hidden, true);
  await pinch(a);
  const [left, top, width, height] = a.viewBox();
  assert.ok(Math.abs(width - whole[2] / 4) < 2, `${width}`);
  assert.ok(Math.abs(left + width / 2 - whole[2] / 2) < 2, 'the middle stays in the middle');
  assert.ok(top > 0 && height < whole[3], `the value axis fits what is shown: ${top} ${height}`);
  assert.notEqual(a.$('.chart-card .xaxis').textContent, ticks);
  assert.match(a.$('.ch-grid').textContent, /%/);
  assert.equal(a.$('.ch-reset').hidden, false);
  a.$('.ch-reset').click();
  assert.deepEqual(a.viewBox(), whole);
  assert.equal(a.$('.chart-card .xaxis').textContent, ticks);
  assert.equal(a.$('.ch-grid').textContent, '');
});

test('ARY145 FR_UI_09 the zoom stops at a few points and never leaves the data', async (t) => {
  const a = await hostChart(t);
  await pinch(a, [0.49, 0.51], [0, 1]);
  await pinch(a, [0.49, 0.51], [0, 1]);
  assert.ok(Math.abs(a.viewBox()[2] - (800 * 7) / 95) < 1, `${a.viewBox()[2]}`);
  await pinch(a, [0, 1], [0.49, 0.51]);
  await pinch(a, [0, 1], [0.49, 0.51]);
  assert.deepEqual(a.viewBox(), [0, 0, 800, 140]);
});

test('ARY145 FR_UI_09 a sideways drag pans a zoomed chart, stops at the end, and two taps show it whole', async (t) => {
  const a = await hostChart(t);
  await pinch(a);
  const [before, , width] = a.viewBox();
  a.down(0.5);
  a.move(0.6);
  a.move(0.7);
  const dragged = a.viewBox()[0];
  assert.ok(Math.abs(before - dragged - width * 0.2) < 2, `${before} to ${dragged}`);
  a.up(0.7);
  await a.wait(900);
  for (let i = 0; i < 4; i++) {
    a.down(0.1);
    a.move(0.9);
    a.move(1.4);
    a.up(1.4);
    await a.wait(900);
  }
  assert.ok(Math.abs(a.viewBox()[0]) < 1, `the start is the limit: ${a.viewBox()[0]}`);
  a.tap(0.5);
  a.tap(0.5);
  assert.deepEqual(a.viewBox(), [0, 0, 800, 140]);
  assert.equal(a.crossing(), null);
});

test('ARY145 FR_UI_09 both ends give under the finger, and a touch during the spring back never leaves the chart outside its data', async (t) => {
  const a = await hostChart(t);
  await pinch(a);
  const [, top, width, height] = a.viewBox();
  const pull = async (from, to) => { a.down(from); a.move((from + to) / 2); a.move(to); a.up(to); await a.wait(900); };
  for (let i = 0; i < 4; i++) await pull(0.9, -0.9);
  assert.ok(Math.abs(a.viewBox()[0] + width - 800) < 1, `the last point is the limit: ${a.viewBox()}`);
  a.down(0.9);
  a.move(0.5);
  a.move(0.1);
  assert.ok(a.viewBox()[0] + width > 810, `now gives too: ${a.viewBox()}`);
  a.up(0.1);
  await a.wait(900);
  for (let i = 0; i < 6; i++) await pull(0.1, 1.9);
  const resting = a.viewBox();
  assert.ok(Math.abs(resting[0]) < 1, `${resting}`);
  a.down(0.1);
  a.move(0.5);
  a.move(0.9);
  await a.wait(200);
  a.move(0.91);
  assert.ok(a.viewBox()[0] < -10, `${a.viewBox()}`);
  assert.deepEqual(a.viewBox().filter((_, i) => i % 2), resting.filter((_, i) => i % 2), 'the value axis fits the points that are left');
  a.up(0.91);
  await a.wait(20);
  a.tap(0.5);
  await a.wait(900);
  assert.ok(Math.abs(a.viewBox()[0]) < 1, `a tap stopped the spring: ${a.viewBox()}`);
  assert.ok(top > 0 && height < 140);
});

test('ARY145 FR_UI_09 fingers that lift one after the other from a pinch past the limit leave the chart where it was', async (t) => {
  const a = await hostChart(t);
  a.down(0.48);
  a.down(0.52, { pointerId: 2 });
  a.move(0);
  a.move(1, { pointerId: 2 });
  const held = a.viewBox();
  assert.ok(held[2] < (800 * 7) / 95 - 5, `${held}`);
  a.up(1, { pointerId: 2 });
  const same = () => [0, 2].every((i) => Math.abs(a.viewBox()[i] - held[i]) < 1);
  assert.ok(same(), `${a.viewBox()} after ${held}`);
  a.move(0.001);
  assert.ok(same(), `${a.viewBox()} after ${held}`);
  a.up(0.001);
  await a.wait(900);
  assert.ok(Math.abs(a.viewBox()[2] - (800 * 7) / 95) < 1, `${a.viewBox()}`);
});

test('ARY145 FR_UI_09 a chart that was left opens whole and without a line', async (t) => {
  const a = await hostChart(t);
  await pinch(a);
  a.tap(0.3);
  await a.wait(80);
  await a.app.go('#/overview');
  await until(() => a.$('tr.row'), 'the overview');
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('[data-plot] .ch-over'), 'the chart');
  assert.deepEqual(a.viewBox(), [0, 0, 800, 140]);
  assert.equal(a.crossing(), null);
});

test('ARY145 FR_UI_09 with reduced motion a zoomed chart neither glides nor springs', async (t) => {
  const a = await hostChart(t);
  await pinch(a);
  a.app.window.matchMedia = (query) => ({ matches: query.includes('reduced-motion'), media: query, addEventListener() {}, removeEventListener() {} });
  a.down(0.1);
  a.move(0.6);
  a.move(2);
  assert.ok(a.viewBox()[0] < 0, 'the edge still gives under the finger');
  a.up(2);
  assert.ok(Math.abs(a.viewBox()[0]) < 1, `${a.viewBox()[0]}`);
});

test('ARY145 FR_UI_09 new data neither resets the zoom nor takes the crosshair away', async (t) => {
  const a = await hostChart(t);
  await pinch(a);
  a.tap(0.3);
  const seen = [a.viewBox()[2], a.crossing(), a.$('.ch-when').textContent, a.reads()];
  const svg = a.plot().querySelector('svg');
  await a.wait(80);
  a.app.run('render()');
  assert.notEqual(a.plot().querySelector('svg'), svg, 'the chart was drawn again');
  assert.deepEqual([a.viewBox()[2], a.crossing(), a.$('.ch-when').textContent, a.reads()], seen);
});

test('ARY145 FR_UI_09 a moment that is zoomed out of sight keeps its line for when it comes back', async (t) => {
  const a = await hostChart(t);
  a.tap(1);
  await pinch(a);
  assert.equal(a.crossing(), null);
  assert.deepEqual(a.reads(), ['7%', '7%']);
  a.$('.ch-reset').click();
  assert.equal(a.crossing(), 1);
});

test('ARY145 FR_UI_09 the page is not redrawn under a finger that is on a chart', async (t) => {
  const a = await hostChart(t);
  const svg = a.plot().querySelector('svg');
  a.down(0.3);
  a.app.run('render()');
  assert.equal(a.plot().querySelector('svg'), svg);
  a.up(0.3);
  await until(() => a.plot().querySelector('svg') !== svg, 'the drawing that was owed');
});

test('ARY145 FR_UI_09 the arrows move the crosshair on a focused chart, and Escape puts it away', async (t) => {
  const a = await hostChart(t);
  assert.equal(a.key('ArrowLeft').defaultPrevented, true);
  assert.equal(a.crossing(), 1);
  assert.deepEqual(a.reads(), ['7%', '7%']);
  a.key('ArrowLeft');
  assert.deepEqual(a.reads(), ['24%', '24%']);
  assert.match(a.$('.ch-said').textContent, /^\d\d:\d\d, CPU 24%, Memory 24%$/);
  assert.equal(a.key('Escape').defaultPrevented, true);
  assert.equal(a.crossing(), null);
  assert.deepEqual(a.reads(), ['7%', '7%']);
});

test('ARY145 FR_UI_09 the incident chart answers the same finger and keys', async (t) => {
  const step = 300_000, from = Date.now() - 72 * step;
  const a = await open(t, (hub) => {
    const one = incident('1', { observed_value: 93, current_value: 85 });
    withIncidents(hub, [one]);
    hub.details.inc_1 = { chart: { metric_label: 'Disk used %', note: 'Mount: /', threshold: 90, breached_at: at(-7 * 60_000), from: new Date(from).toISOString(), to: new Date(from + 72 * step).toISOString(), step_seconds: 300,
      values: Array.from({ length: 72 }, (_, i) => (gap(i) ? null : i === 71 ? 85 : 70)) } };
  }, '#/incidents/inc_1', '.inc-chart [data-plot] .ch-over');
  assert.equal(a.$('.inc-chart [data-read]').textContent, '');
  a.tap(1);
  assert.equal(a.$('.inc-chart [data-read]').textContent, '85%');
  a.tap(45 / 71);
  assert.equal(a.$('.inc-chart [data-read]').textContent, 'no data');
  a.key('Escape');
  await pinch(a);
  assert.ok(a.viewBox()[2] < 760 / 3);
  assert.ok([...a.app.document.querySelectorAll('.inc-chart .yaxis .level')].some((e) => e.textContent === '90%'), 'the alert line stays on the axis');
  a.$('.ch-reset').click();
  assert.deepEqual(a.viewBox(), [0, 0, 760, 150]);
});

test('ARY145 FR_UI_09 the response time chart of a check answers the same finger and keys', async (t) => {
  const a = await open(t, (hub) => {
    hub.checks = [check('a')];
    hub.series = { chk_a: Array.from({ length: 96 }, (_, i) => (gap(i) ? null : i === 10 ? 1500 : 40)) };
  }, '#/uptime/chk_a', '.u-chart [data-plot] .ch-over');
  a.tap(10 / 95);
  assert.equal(a.$('.u-chart [data-read]').textContent, '1.5 s');
  a.key('ArrowRight');
  assert.equal(a.$('.u-chart [data-read]').textContent, '40 ms');
  a.tap(45 / 95);
  assert.equal(a.$('.u-chart [data-read]').textContent, 'no data');
});
