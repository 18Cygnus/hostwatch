import test from 'node:test';
import assert from 'node:assert/strict';
import { until } from './harness.mjs';
import { once, open } from './windowform.mjs';

const later = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function turning(t, { starts = '23:00', ends = '01:00', days = [], ...more } = {}) {
  const a = await open(t, more);
  const { window } = a.app;
  Object.defineProperty(window.HTMLElement.prototype, 'offsetHeight', { configurable: true, get() { return this.className === 'wheel-on' ? 40 : 0; } });
  await a.calendar();
  for (const day of days) await a.day(day);
  if (starts) a.time('s', starts);
  if (ends) a.time('e', ends);
  await a.press('.cal-pop [data-time=s]');
  const wheel = (end, part) => a.all(`.wheel[data-wheel=${end}]`)[part];
  const values = () => a.all('.wheel').map((w) => Number(w.getAttribute('aria-valuenow')));
  const times = () => a.all('.cal-pop [data-time]').map((i) => i.value);
  const dates = () => a.all('.cal-pop [data-step] b').map((b) => b.textContent);
  const long = () => a.text('.cal-long');
  const scroll = (w, deltaY, options = {}) => {
    const event = new window.WheelEvent('wheel', { deltaY, bubbles: true, cancelable: true, ...options });
    w.dispatchEvent(event);
    return event;
  };
  const touch = (w, type, clientY, pointerId = 1) => w.dispatchEvent(new window.PointerEvent(type, { pointerId, pointerType: 'touch', clientY, bubbles: true, cancelable: true }));
  const drag = async (w, rows, hold = 80) => {
    touch(w, 'pointerdown', 400);
    for (let i = 1; i <= 8; i++) touch(w, 'pointermove', 400 - (rows * 40 * i) / 8 - Math.sign(rows) * 5);
    await later(hold);
    touch(w, 'pointerup', 400 - rows * 40 - Math.sign(rows) * 5);
  };
  const angles = () => a.all('.wheel-on .wheel-drum').map((d) => Number(/rotateX\((-?[\d.]+)deg/.exec(d.style.transform)[1]) / 18);
  const still = async () => {
    for (let before = ''; before !== String(angles()) || !angles().every(Number.isInteger); await later(120)) before = String(angles());
  };
  const keys = (w, ...names) => { w.focus(); for (const name of names) a.key(name); };
  return { ...a, window, wheel, values, times, dates, long, scroll, touch, drag, angles, still, keys };
}

test('FR_ALERT_09 ARY158 a press on a time puts four wheels in the place of the calendar, and a press on a date brings it back', async (t) => {
  const a = await open(t);
  await a.calendar();
  const inert = () => ['.cal-months', '.wheels'].map((s) => a.$(s).inert);
  assert.equal(a.$('.wheels').hasAttribute('inert'), true);
  await a.press('.cal-pop [data-time=e]');
  assert.deepEqual(inert(), [true, false]);
  assert.equal(a.$('.cal-pop [data-step=e]').getAttribute('aria-pressed'), 'true');
  assert.equal(a.app.document.activeElement, a.$('.wheel[data-wheel=e]'));
  assert.deepEqual(a.all('.wheel').map((w) => w.getAttribute('aria-valuenow')), ['15', '0', '16', '0']);
  await a.press('.cal-pop [data-step=s]');
  assert.deepEqual(inert(), [false, true]);
  assert.equal(a.focused(), '2026-12-29');
});

test('FR_ALERT_09 ARY158 a touch on a time only opens the wheels, the next one types', async (t) => {
  const a = await open(t);
  await a.calendar();
  const input = a.$('.cal-pop [data-time=s]');
  const down = (pointerType) => {
    input.dispatchEvent(new a.app.window.PointerEvent('pointerdown', { pointerType, bubbles: true }));
    return !input.dispatchEvent(new a.app.window.MouseEvent('mousedown', { bubbles: true, cancelable: true }));
  };
  assert.equal(down('mouse'), false);
  assert.equal(down('touch'), true);
  input.click();
  assert.equal(down('touch'), false);
  a.$('.wheel[data-wheel=e]').focus();
  assert.equal(down('touch'), true);
  input.focus();
  assert.equal(a.app.document.activeElement, input);
});

test('FR_ALERT_09 FR_UI_01 ARY158 each wheel is a spinbutton with a name, its range and its value', async (t) => {
  const a = await turning(t, { starts: '23:07', ends: '00:52' });
  const said = a.all('.wheel').map((w) => ['role', 'aria-label', 'aria-valuemin', 'aria-valuemax', 'aria-valuenow', 'aria-valuetext', 'tabindex'].map((name) => w.getAttribute(name)).join(' '));
  assert.deepEqual(said, ['spinbutton Starts, hour 0 23 23 23 0', 'spinbutton Starts, minute 0 59 7 7 0', 'spinbutton Ends, hour 0 23 0 0 0', 'spinbutton Ends, minute 0 59 52 52 0']);
  assert.ok(a.all('.wheel > *').every((part) => part.getAttribute('aria-hidden') === 'true'));
});

test('FR_ALERT_09 ARY158 the keys of a spinbutton turn a wheel at once, around both ends', async (t) => {
  const a = await turning(t);
  const hour = a.wheel('s', 0), minute = a.wheel('s', 1);
  for (const [w, key, value] of [[hour, 'ArrowUp', 0], [hour, 'ArrowDown', 23], [hour, 'PageUp', 5], [hour, 'PageDown', 23], [hour, 'Home', 0], [hour, 'End', 23], [minute, 'ArrowDown', 59], [minute, 'ArrowUp', 0], [minute, 'PageDown', 50], [minute, 'End', 59], [minute, 'Home', 0]]) {
    w.focus();
    assert.equal(a.key(key).defaultPrevented, true, key);
    assert.equal(Number(w.getAttribute('aria-valuenow')), value, key);
    assert.ok(a.angles().every(Number.isInteger), key);
  }
  assert.equal(a.long(), '2 h');
  hour.focus();
  for (const expected of [1, 2, 3, 3]) {
    a.key('ArrowRight');
    assert.equal(a.all('.wheel').indexOf(a.app.document.activeElement), expected);
  }
  a.key('ArrowLeft');
  assert.equal(a.app.document.activeElement, a.wheel('e', 0));
  assert.equal(a.$('.cal-pop [data-step=e]').getAttribute('aria-pressed'), 'true');
  assert.equal(a.key('ArrowUp', { ctrlKey: true }).defaultPrevented, false);
  assert.equal(a.key('x').defaultPrevented, false);
});

test('FR_ALERT_09 ARY158 digits typed on a wheel make one number, and a third starts the next', async (t) => {
  const a = await turning(t);
  const typed = (w, text) => { a.keys(w, ...text); return Number(w.getAttribute('aria-valuenow')); };
  assert.equal(typed(a.wheel('s', 1), '07'), 7);
  assert.equal(typed(a.wheel('s', 1), '4'), 4);
  assert.equal(typed(a.wheel('s', 1), '5'), 45);
  assert.equal(typed(a.wheel('s', 0), '2'), 2);
  assert.equal(typed(a.wheel('s', 0), '2'), 22);
  assert.equal(typed(a.wheel('s', 0), '9'), 9);
  assert.equal(typed(a.wheel('s', 0), '9'), 9);
  assert.deepEqual(a.times(), ['09:45', '11:45']);
  assert.equal(typed(a.wheel('e', 1), '04'), 4);
  assert.equal(typed(a.wheel('e', 1), '5'), 5);
  await later(1250);
  assert.equal(typed(a.wheel('e', 1), '1'), 1);
});

test('FR_ALERT_09 ARY158 Ends turns along with Starts, 23 goes on to 00, and turning back gives the same days', async (t) => {
  const a = await turning(t, { days: ['2026-12-30'] });
  assert.deepEqual(a.dates(), ['Wed 30 Dec', 'Thu 31 Dec']);
  await a.drag(a.wheel('s', 0), 1);
  await a.still();
  assert.deepEqual([a.times(), a.dates(), a.long()], [['00:00', '02:00'], ['Wed 30 Dec', 'Wed 30 Dec'], '2 h']);
  await a.drag(a.wheel('s', 0), -1);
  await a.still();
  assert.deepEqual([a.times(), a.dates(), a.long()], [['23:00', '01:00'], ['Wed 30 Dec', 'Thu 31 Dec'], '2 h']);
  await a.drag(a.wheel('s', 1), -1);
  await a.still();
  assert.deepEqual([a.times(), a.values()], [['23:59', '01:59'], [23, 59, 1, 59]]);
});

test('FR_ALERT_09 ARY158 Ends moves with the finger on Starts, row by row, before it lets go', async (t) => {
  const a = await turning(t);
  const [hour, , end] = a.angles();
  a.touch(a.wheel('s', 0), 'pointerdown', 400);
  a.touch(a.wheel('s', 0), 'pointermove', 400 - 5 - 50);
  assert.deepEqual([a.angles()[0] - hour, a.angles()[2] - end], [1.25, 1.25]);
  assert.deepEqual(a.times(), ['00:00', '02:00']);
  a.touch(a.wheel('s', 0), 'pointermove', 400 - 5);
  assert.deepEqual(a.times(), ['23:00', '01:00']);
});

test('FR_ALERT_09 ARY158 a turn that passes midnight and comes back leaves the day of Ends where it was', async (t) => {
  const a = await turning(t, { ends: '23:30' });
  assert.deepEqual(a.dates(), ['Tue 29 Dec', 'Tue 29 Dec']);
  const hour = a.wheel('e', 0);
  a.touch(hour, 'pointerdown', 400);
  a.touch(hour, 'pointermove', 400 - 5 - 120);
  assert.deepEqual([a.times()[1], a.dates()[1]], ['02:30', 'Wed 30 Dec']);
  a.touch(hour, 'pointermove', 400 - 5);
  assert.deepEqual([a.times()[1], a.dates()[1]], ['23:30', 'Tue 29 Dec']);
});

test('FR_ALERT_09 ARY158 an end day that was pressed stays when Starts is turned', async (t) => {
  const a = await turning(t, { days: ['2026-12-30', '2026-12-31'] });
  a.keys(a.wheel('s', 0), 'ArrowDown', 'ArrowDown');
  assert.deepEqual([a.times(), a.dates(), a.long()], [['21:00', '01:00'], ['Wed 30 Dec', 'Thu 31 Dec'], '4 h']);
  await a.drag(a.wheel('s', 0), 3);
  await a.still();
  assert.deepEqual([a.times(), a.dates(), a.long()], [['00:00', '01:00'], ['Wed 30 Dec', 'Thu 31 Dec'], '1 d 1 h']);
});

test('FR_ALERT_09 ARY158 K3 the wheels of Ends never move the start of a running window', async (t) => {
  const a = await turning(t, { starts: '', ends: '', windows: once('2026-12-29T01:00:00Z', '2026-12-29T12:00:00Z') });
  await a.press('.cal-pop [data-step=e]');
  await a.press('.cal-pop [data-time=e]');
  await a.drag(a.wheel('e', 0), 4);
  await a.still();
  a.keys(a.wheel('e', 1), 'PageUp');
  assert.deepEqual([a.times(), a.dates()], [['08:00', '23:10'], ['Tue 29 Dec', 'Tue 29 Dec']]);
  await a.press('.cal-pop [data-step=e]');
  await a.day('2026-12-30');
  assert.deepEqual(a.dates(), ['Tue 29 Dec', 'Wed 30 Dec']);
});

for (const [way, leave] of [
  ['Done', (a) => a.press('.cal-pop [data-done]')],
  ['a press outside', (a) => a.press('.cal-layer')],
  ['a press on a date, then Done', async (a) => { await a.press('.cal-pop [data-step=s]'); await a.press('.cal-pop [data-done]'); }],
  ['a move to the field of a time, then Done', async (a) => { a.$('.cal-pop [data-time=e]').focus(); await a.press('.cal-pop [data-done]'); }],
]) {
  test(`FR_ALERT_09 ARY158 ${way} while a wheel turns keeps the number it is going to, not the one passing by`, async (t) => {
    const a = await turning(t);
    for (let i = 0; i < 5; i++) a.scroll(a.wheel('s', 1), 100);
    await until(() => a.angles()[1] % 1 && a.values()[1] < 5, 'a wheel on its way');
    await leave(a);
    assert.equal(a.$('.cal-pop'), null);
    assert.equal(a.button(), 'Tue 29 Dec 23:05 → Wed 30 Dec 01:05');
    await later(400);
    assert.equal(a.button(), 'Tue 29 Dec 23:05 → Wed 30 Dec 01:05');
  });
}

test('FR_ALERT_09 ARY158 a flung wheel goes on, slows down to a number, and Done keeps that number', async (t) => {
  const land = async (wait) => {
    const a = await turning(t);
    const { performance } = a.window;
    const start = performance.now();
    a.touch(a.wheel('s', 1), 'pointerdown', 400);
    let y = 400;
    while (performance.now() - start < 50) { await later(8); a.touch(a.wheel('s', 1), 'pointermove', (y -= 12)); }
    const let_go = a.values()[1];
    a.touch(a.wheel('s', 1), 'pointerup', y);
    await wait(a);
    return { a, let_go };
  };
  const { a, let_go } = await land(() => later(300));
  const passing = a.values()[1];
  assert.ok(passing > let_go, `${passing} after ${let_go}`);
  assert.equal(a.long(), '2 h');
  const seen = [passing];
  while (a.angles()[1] % 1) { seen.push(a.angles()[1]); await later(30); }
  const steps = seen.slice(2).map((row, i) => row - seen[i + 1]);
  assert.ok(steps.every((step) => step > -1e-3), `never back: ${steps}`);
  assert.ok(steps.at(-1) < steps[1], 'slower at the end');
  const target = a.values()[1];
  assert.ok(target > passing);
  await a.press('.cal-pop [data-done]');
  assert.equal(a.button(), `Tue 29 Dec 23:${String(target).padStart(2, '0')} → Wed 30 Dec 01:${String(target).padStart(2, '0')}`);
});

test('FR_ALERT_09 ARY158 a finger catches a turning wheel, and letting go leaves it on the nearest number', async (t) => {
  const a = await turning(t);
  for (let i = 0; i < 8; i++) a.scroll(a.wheel('s', 1), 100);
  await until(() => a.angles()[1] % 1 && a.angles()[1] < 6, 'a wheel on its way');
  a.touch(a.wheel('s', 1), 'pointerdown', 400);
  const caught = a.angles()[1];
  await later(120);
  assert.equal(a.angles()[1], caught);
  a.touch(a.wheel('s', 1), 'pointerup', 400);
  await a.still();
  assert.equal(a.values()[1], Math.round(caught));
  assert.equal(a.times()[0], `23:0${Math.round(caught)}`);
});

test('FR_ALERT_09 ARY158 the page does not scroll under a wheel: a notch is one number, a trackpad follows and lands', async (t) => {
  const a = await turning(t);
  const hour = a.wheel('s', 0);
  assert.equal(a.scroll(hour, 100).defaultPrevented, true);
  await a.still();
  assert.equal(a.times()[0], '00:00');
  a.scroll(hour, -3, { deltaMode: 1 });
  a.scroll(hour, -3, { deltaMode: 1 });
  await a.still();
  assert.equal(a.times()[0], '22:00');
  for (const delta of [4, 8, 20, 30, 20, 2]) a.scroll(hour, delta);
  assert.ok(a.angles()[0] % 1);
  await a.still();
  assert.equal(a.times()[0], '00:00');
  a.scroll(hour, 4);
  await a.still();
  assert.equal(a.times()[0], '01:00');
  a.scroll(hour, 1);
  await a.still();
  assert.equal(a.times()[0], '01:00');
  a.scroll(hour, 4);
  a.keys(hour, 'ArrowUp');
  await later(200);
  assert.equal(a.times()[0], '02:00');
  a.scroll(hour, 100);
  assert.equal(a.times()[0], '02:00');
  await a.still();
  assert.equal(a.times()[0], '03:00');
  assert.equal(a.scroll(hour, 100, { ctrlKey: true }).defaultPrevented, false);
  const start = new a.window.Event('touchstart', { bubbles: true, cancelable: true });
  hour.dispatchEvent(start);
  assert.equal(start.defaultPrevented, true);
});

test('FR_ALERT_09 ARY158 two fingers on one time turn hour and minute, and a finger on the other time is ignored', async (t) => {
  const a = await turning(t);
  a.touch(a.wheel('s', 0), 'pointerdown', 400, 1);
  a.touch(a.wheel('s', 1), 'pointerdown', 400, 2);
  a.touch(a.wheel('e', 0), 'pointerdown', 400, 3);
  a.touch(a.wheel('e', 0), 'pointermove', 200, 3);
  a.touch(a.wheel('s', 1), 'pointermove', 395 - 80, 2);
  a.touch(a.wheel('s', 0), 'pointermove', 395 - 40, 1);
  assert.deepEqual([a.times(), a.values(), a.long()], [['00:02', '02:02'], [0, 2, 2, 2], '2 h']);
});

test('FR_ALERT_09 ARY158 a second finger on a wheel does not move it, and a small slip is no turn', async (t) => {
  const a = await turning(t);
  const minute = a.wheel('e', 1), start = a.angles()[3];
  a.touch(minute, 'pointerdown', 400, 1);
  assert.equal(a.app.document.activeElement, minute);
  assert.equal(a.$('.cal-pop [data-step=e]').getAttribute('aria-pressed'), 'true');
  a.touch(minute, 'pointermove', 396, 1);
  assert.equal(a.angles()[3], start);
  a.touch(minute, 'pointermove', 395 - 50, 1);
  a.touch(minute, 'pointerdown', 300, 2);
  a.touch(minute, 'pointermove', 100, 2);
  assert.equal(a.angles()[3], start + 1.25);
  await later(120);
  assert.equal(a.angles()[3], start + 1.25);
});

test('FR_ALERT_09 ARY158 a finger that stops before it lifts does not fling, however fast it came', async (t) => {
  const a = await turning(t);
  const minute = a.wheel('s', 1);
  a.touch(minute, 'pointerdown', 400);
  a.touch(minute, 'pointermove', 395 - 200);
  for (let i = 1; i <= 5; i++) { await later(30); a.touch(minute, 'pointermove', 395 - 200 - (i % 2)); }
  a.touch(minute, 'pointerup', 394 - 200);
  await a.still();
  assert.equal(a.times()[0], '23:05');
});

test('FR_ALERT_09 ARY158 a tap on the number in the band types, a tap on another number only turns to it', async (t) => {
  const a = await turning(t);
  const hour = a.wheel('e', 0);
  const tap = (clientY) => {
    a.touch(hour, 'pointerdown', clientY);
    a.touch(hour, 'pointerup', clientY);
    hour.dispatchEvent(new a.window.Event('touchend', { bubbles: true }));
  };
  tap(40);
  await a.still();
  assert.equal(a.times()[1], '02:00');
  assert.equal(a.app.document.activeElement, hour);
  tap(0);
  assert.equal(a.app.document.activeElement, a.$('.cal-pop [data-time=e]'));
  assert.equal(a.times()[1], '02:00');
});

test('FR_ALERT_09 ARY158 the numbers around the middle follow on in both directions, past the end of the wheel', async (t) => {
  const a = await turning(t, { starts: '23:58', ends: '00:03' });
  const around = (w) => {
    const row = Number(/rotateX\((-?[\d.]+)deg/.exec(w.querySelector('.wheel-drum').style.transform)[1]) / 18;
    return ['.wheel-far', '.wheel-on'].map((part) => [-4, -1, 0, 1, 4].map((by) => w.querySelector(`${part} .wheel-drum`).children[(((row + by) % 20) + 20) % 20].textContent).join(' '));
  };
  assert.deepEqual(a.all('.wheel').map(around), [['19 22 23 00 03', '19 22 23 00 03'], ['54 57 58 59 02', '54 57 58 59 02'], ['20 23 00 01 04', '20 23 00 01 04'], ['59 02 03 04 07', '59 02 03 04 07']]);
  a.keys(a.wheel('s', 1), 'PageUp', 'PageUp');
  assert.deepEqual(around(a.wheel('s', 1)), ['14 17 18 19 22', '14 17 18 19 22']);
});

test('FR_ALERT_09 ARY158 a typed time turns the wheels the short way', async (t) => {
  const a = await turning(t);
  const before = a.angles();
  a.time('s', '00:59');
  await a.still();
  assert.deepEqual(a.angles().map((row, i) => row - before[i]), [1, -1, 1, -1]);
});

test('FR_ALERT_09 ARY158 Ends holds still under a pressed end day, and never jumps when a minute carries the hour', async (t) => {
  const held = await turning(t, { days: ['2026-12-30', '2026-12-31'] });
  const end = held.angles()[2];
  held.touch(held.wheel('s', 0), 'pointerdown', 400);
  held.touch(held.wheel('s', 0), 'pointermove', 395 - 10);
  assert.equal(held.angles()[2], end);

  const a = await turning(t, { starts: '23:59', ends: '00:20' });
  const minute = a.wheel('s', 1), hour = a.angles()[2];
  a.touch(minute, 'pointerdown', 400);
  a.touch(minute, 'pointermove', 395 - 40);
  assert.deepEqual([a.times(), a.angles()[2]], [['23:00', '23:21'], hour]);
  await later(700);
  assert.equal(a.angles()[2], hour - 1);
  a.touch(minute, 'pointermove', 395);
  assert.deepEqual([a.times(), a.angles()[2]], [['23:59', '00:20'], hour - 1]);
  await later(700);
  assert.equal(a.angles()[2], hour);
});

const steps = async (a, ms) => {
  const seen = [a.angles()];
  for (const start = Date.now(); Date.now() - start < ms; seen.push(a.angles())) await later(8);
  return Math.max(...seen.slice(1).flatMap((row, i) => row.map((at, w) => Math.abs(at - seen[i][w]))));
};

test('FR_ALERT_09 ARY158 a finger catches Ends where it is while Starts still turns, and Starts goes on to its number', async (t) => {
  const a = await turning(t);
  for (let i = 0; i < 12; i++) a.scroll(a.wheel('s', 1), 100);
  await until(() => a.angles()[1] > 2, 'a wheel on its way');
  const before = a.angles();
  a.touch(a.wheel('e', 1), 'pointerdown', 400);
  assert.deepEqual(a.angles(), before);
  assert.equal(a.times()[0], '23:12');
  assert.ok(await steps(a, 700) < 4);
  assert.deepEqual([a.angles()[1], a.angles()[3]], [12, before[3]]);
  a.touch(a.wheel('e', 1), 'pointerup', 400);
  await a.still();
  assert.deepEqual(a.times(), ['23:12', `01:${String(Math.round(before[3])).padStart(2, '0')}`]);
});

test('FR_ALERT_09 ARY158 a press on a time and a turn of Starts go on from where the wheels are', async (t) => {
  const a = await turning(t);
  for (let i = 0; i < 12; i++) a.scroll(a.wheel('e', 1), 100);
  await until(() => a.angles()[3] > 2, 'a wheel on its way');
  let before = a.angles();
  a.$('.cal-pop [data-time=e]').focus();
  assert.deepEqual([a.angles(), a.times()[1]], [before, '01:12']);
  await later(40);
  before = a.angles();
  assert.ok(before[3] < 11, String(before));
  a.touch(a.wheel('s', 1), 'pointerdown', 400);
  a.touch(a.wheel('s', 1), 'pointermove', 395 - 410);
  assert.ok(Math.abs(a.angles()[3] - before[3]) < 1, `${a.angles()} after ${before}`);
  const jump = await steps(a, 700);
  assert.ok(jump < 7, String(jump));
  assert.deepEqual([a.times(), a.angles()[3]], [['23:10', '01:22'], 22.25]);
});

test('FR_ALERT_09 ARY158 a wheel that turns to a typed time counts as that time when the other one is turned', async (t) => {
  const a = await turning(t);
  a.time('s', '11:00');
  a.scroll(a.wheel('s', 1), 100);
  assert.ok(a.angles()[0] % 12 !== 11, String(a.angles()));
  await later(50);
  assert.match(a.times()[0], /^11:/);
  await a.still();
  assert.equal(a.times()[0], '11:01');
});

test('FR_ALERT_09 ARY158 the calendar that comes back shows where a turning wheel was going', async (t) => {
  const a = await turning(t);
  for (let i = 0; i < 3; i++) a.scroll(a.wheel('e', 0), -100);
  await a.press('.cal-pop [data-step=e]');
  assert.deepEqual([a.times()[1], a.dates()[1]], ['22:00', 'Wed 30 Dec']);
});

test('FR_ALERT_09 ARY158 Escape while a wheel turns puts the range back, and nothing changes it afterwards', async (t) => {
  const a = await turning(t, { starts: '', ends: '' });
  for (let i = 0; i < 6; i++) a.scroll(a.wheel('s', 0), 100);
  a.key('Escape');
  await later(400);
  assert.equal(a.$('.cal-pop'), null);
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
});

test('FR_ALERT_09 ARY158 four digits move the wheels while they are typed, and the arrows step the part with the cursor', async (t) => {
  const a = await turning(t);
  const input = a.$('.cal-pop [data-time=s]');
  const type = (value) => { input.value = value; input.dispatchEvent(new a.window.Event('input', { bubbles: true })); };
  input.focus();
  type('230');
  assert.deepEqual([a.values(), input.value], [[23, 0, 1, 0], '230']);
  a.key('Shift');
  type('2307');
  assert.deepEqual([a.values(), input.value, a.long()], [[23, 7, 1, 7], '23:07', '2 h']);
  input.setSelectionRange(1, 1);
  assert.equal(a.key('ArrowUp').defaultPrevented, true);
  assert.deepEqual([input.value, input.selectionStart, input.selectionEnd, a.times()[1]], ['00:07', 0, 2, '02:07']);
  input.setSelectionRange(0, 5);
  a.key('ArrowDown');
  assert.deepEqual([input.value, input.selectionStart, input.selectionEnd], ['00:06', 3, 5]);
  assert.equal(a.app.document.activeElement, input);
});

test('FR_ALERT_09 ARY158 Ends turned past the start in steps is the same as in one turn', async (t) => {
  const a = await turning(t, { starts: '10:00', ends: '11:00' });
  assert.equal(a.long(), '1 h');
  a.keys(a.wheel('e', 0), 'ArrowDown');
  assert.deepEqual([a.times()[1], a.dates()[1], a.long()], ['10:00', 'Wed 30 Dec', '1 d']);
  a.keys(a.wheel('e', 0), 'ArrowUp', 'ArrowUp');
  assert.deepEqual([a.times()[1], a.dates()[1], a.long()], ['12:00', 'Tue 29 Dec', '2 h']);
});

test('FR_ALERT_09 ARY158 turning a wheel replaces a time that was typed wrong', async (t) => {
  const a = await turning(t);
  a.time('s', '25:00');
  assert.equal(a.long(), 'Set the time as HH:MM.');
  a.keys(a.wheel('s', 0), 'ArrowDown');
  assert.deepEqual([a.times()[0], a.long()], ['22:00', '2 h']);
  await a.press('.cal-pop [data-done]');
  assert.equal(a.button(), 'Tue 29 Dec 22:00 → Wed 30 Dec 00:00');
});

test('FR_ALERT_09 ARY158 a turned time is the typed time, over a change of the clock and in the zone of the hub', async (t) => {
  for (const [zone, now, from, to] of [['Europe/London', '2027-03-28T00:10:00Z', '00:30', '02:30'], ['Europe/London', '2027-10-30T23:10:00Z', '00:30', '02:30'], ['Pacific/Kiritimati', '2026-12-31T09:30:00Z', '23:07', '00:52']]) {
    const typed = await open(t, { zone, now }), turned = await turning(t, { zone, now, starts: '', ends: '' });
    await typed.calendar();
    for (const [end, time] of [['s', from], ['e', to]]) {
      typed.time(end, time);
      const [hour, minute] = time.split(':');
      turned.keys(turned.wheel(end, 0), ...hour);
      turned.keys(turned.wheel(end, 1), ...minute);
    }
    assert.equal(turned.long(), typed.text('.cal-long'), zone);
    for (const a of [typed, turned]) await a.press('.cal-pop [data-done]');
    assert.equal(turned.button(), typed.button(), zone);
  }
});

test('FR_ALERT_09 ARY158 with reduced motion a wheel follows the finger and stops on a number at once', async (t) => {
  const a = await turning(t);
  a.window.matchMedia = (query) => ({ matches: query === '(prefers-reduced-motion: reduce)', media: query, addEventListener() {}, removeEventListener() {} });
  const minute = a.wheel('s', 1);
  a.touch(minute, 'pointerdown', 400);
  for (const y of [390, 370, 340, 301]) a.touch(minute, 'pointermove', y);
  assert.ok(Math.abs(a.angles()[1] - 2.35) < 1e-3);
  a.touch(minute, 'pointerup', 301);
  assert.ok(a.angles().every(Number.isInteger), String(a.angles()));
  assert.equal(a.times()[0], '23:02');
});

test('FR_ALERT_09 FR_UI_01 ARY158 with reduced motion Ends is at its place at once when a minute carries an hour that is held', async (t) => {
  const a = await turning(t, { starts: '23:59', ends: '00:20' });
  a.window.matchMedia = (query) => ({ matches: query === '(prefers-reduced-motion: reduce)', media: query, addEventListener() {}, removeEventListener() {} });
  const hour = a.angles()[2], minute = a.wheel('s', 1);
  a.touch(a.wheel('s', 0), 'pointerdown', 400, 1);
  a.touch(minute, 'pointerdown', 400, 2);
  a.touch(minute, 'pointermove', 395 - 40, 2);
  assert.deepEqual([a.times()[1], a.angles()[2]], ['23:21', hour - 1]);
  a.touch(minute, 'pointermove', 395, 2);
  assert.deepEqual([a.times()[1], a.angles()[2]], ['00:20', hour]);
});

test('FR_ALERT_09 NFR_05 ARY158 wheels at rest ask for no frame, and the calendar leaves none behind', async (t) => {
  const a = await turning(t);
  let frames = 0;
  const ask = a.window.requestAnimationFrame;
  a.window.requestAnimationFrame = (run) => { frames++; return ask.call(a.window, run); };
  await a.drag(a.wheel('s', 1), 6, 0);
  await a.still();
  await later(300);
  assert.ok(frames > 5, String(frames));
  frames = 0;
  await later(300);
  assert.equal(frames, 0);
  a.scroll(a.wheel('s', 0), 100);
  await a.press('.cal-pop [data-done]');
  await later(100);
  frames = 0;
  await later(200);
  assert.equal(frames, 0);
});
