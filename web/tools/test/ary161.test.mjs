import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { LIST, backupHub } from './fakebackups.mjs';
import { fakeHub, maintenance, rule } from './fakehub.mjs';

const later = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const settings = (more) => ({ timezone: 'Asia/Jakarta', quiet_enabled: true, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00', group_wait_seconds: 30, group_interval_seconds: 300, ...more });

async function start(t, hash, { windows = [], hub = fakeHub(), ...more } = {}) {
  hub.settings = { ...hub.settings, ...settings(more) };
  Object.assign(hub, { rules: [rule('disk')], windows, skew: Date.parse('2026-12-29T07:10:00Z') - Date.now() });
  const app = await release(t, hub);
  const { window, document } = app;
  const $ = (selector) => document.querySelector(selector);
  const all = (selector) => [...document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const press = async (selector) => { await until(() => $(selector), selector); $(selector).click(); await app.settle(); };
  const pointer = (on, type, pointerType = 'mouse') => on.dispatchEvent(new window.PointerEvent(type, { pointerType, pointerId: 1, bubbles: true, cancelable: true }));
  const tap = (selector, pointerType = 'touch') => {
    const on = $(selector);
    pointer(on, 'pointerdown', pointerType);
    pointer(on, 'pointerup', pointerType);
    const allowed = on.dispatchEvent(new window.MouseEvent('mousedown', { bubbles: true, cancelable: true }));
    if (allowed && on.matches('input')) on.focus();
    on.click();
    return allowed;
  };
  const key = (name, more = {}) => {
    const event = new window.KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...more });
    document.activeElement.dispatchEvent(event);
    return event;
  };
  const type = (selector, value) => { $(selector).value = value; $(selector).dispatchEvent(new window.Event('input', { bubbles: true })); };
  const wheel = (i) => all('.clock-pop .wheel')[i];
  const values = () => all('.clock-pop .wheel').map((w) => Number(w.getAttribute('aria-valuenow')));
  const scroll = (i, times, deltaY = 100) => { for (let n = 0; n < times; n++) wheel(i).dispatchEvent(new window.WheelEvent('wheel', { deltaY, bubbles: true, cancelable: true })); };
  const note = () => text('.clock-pop .cal-long');
  const active = () => document.activeElement.id || (document.activeElement.getAttribute('aria-label') ?? document.activeElement.textContent);
  const sent = async (method, path) => { await until(() => hub.calls.some((c) => c.key === `${method} /api/v1/${path}`), 'the request'); return hub.calls.find((c) => c.key === `${method} /api/v1/${path}`).body; };
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  return { hub, app, window, document, $, all, text, press, tap, key, type, wheel, values, scroll, note, active, sent };
}
async function quiet(t, more) {
  const a = await start(t, '#/alerts', more);
  await a.press('[data-act=qedit]');
  await until(() => a.$('#q-quiet_start'), 'the form');
  return a;
}
async function weekly(t, old) {
  const a = await start(t, '#/alerts', { windows: old ? [maintenance('old', { kind: 'weekly', starts_at: undefined, ends_at: undefined, weekdays: ['sun'], ...old })] : [] });
  await a.press('[data-act=atab][data-arg=maintenance]');
  await a.press(old ? '[data-act=winedit]' : '[data-act=newwin]');
  await until(() => a.$('#mw-start'), 'the form');
  if (!old) await a.press('#mw-kind [data-v=weekly]');
  return a;
}
async function nightly(t) {
  const a = await start(t, LIST, { hub: backupHub() });
  await until(() => a.$('#bk-schedule_time'), 'the form');
  return a;
}

test('FR_ALERT_10 ARY161 a touch on From opens two pairs of wheels, the next one types, and a touch on To goes to its wheels', async (t) => {
  const a = await quiet(t);
  assert.equal(a.tap('#q-quiet_start'), false);
  assert.deepEqual(a.values(), [23, 0, 7, 0]);
  assert.deepEqual(a.all('.clock-pop .wheel').map((w) => w.getAttribute('aria-label')), ['From, hour', 'From, minute', 'To, hour', 'To, minute']);
  assert.equal(a.active(), 'From, hour');
  assert.equal(a.$('.clock-pop').getAttribute('aria-label'), 'From and To');
  assert.deepEqual(['#q-quiet_start', '#q-quiet_end'].map((s) => a.$(s).getAttribute('aria-expanded')), ['true', 'false']);
  assert.equal(a.tap('#q-quiet_start'), true);
  assert.deepEqual([a.active(), a.$('#q-quiet_start').inputMode], ['q-quiet_start', 'numeric']);
  assert.equal(a.tap('#q-quiet_end'), false);
  assert.equal(a.active(), 'To, hour');
  assert.deepEqual(['#q-quiet_start', '#q-quiet_end'].map((s) => a.$(s).getAttribute('aria-expanded')), ['false', 'true']);
  assert.equal(a.all('.clock-pop').length, 1);
});

test('FR_ALERT_10 ARY161 a touch on To first opens on To, and a field pressed while the other turns keeps where that was going', async (t) => {
  const a = await quiet(t);
  a.tap('#q-quiet_end');
  assert.equal(a.active(), 'To, hour');
  a.scroll(3, 5);
  a.$('#q-quiet_start').focus();
  assert.equal(a.$('#q-quiet_end').value, '07:05');
  await a.press('.clock-pop [data-done]');
  assert.equal(a.active(), 'q-quiet_start');
  assert.deepEqual(['#q-quiet_start', '#q-quiet_end'].flatMap((s) => ['aria-expanded', 'aria-controls'].map((name) => a.$(s).getAttribute(name))), ['false', null, 'false', null]);
});

test('FR_ALERT_10 ARY161 From and To turn on their own, over midnight, and the form says for how long it is quiet', async (t) => {
  const a = await quiet(t);
  a.tap('#q-quiet_start', 'mouse');
  assert.equal(a.note(), 'Quiet for 8 h');
  a.wheel(0).focus();
  a.key('ArrowUp');
  assert.deepEqual([a.$('#q-quiet_start').value, a.$('#q-quiet_end').value, a.note()], ['00:00', '07:00', 'Quiet for 7 h']);
  a.key('PageUp');
  a.key('ArrowUp');
  assert.deepEqual([a.$('#q-quiet_start').value, a.note()], ['07:00', 'No quiet hours']);
  a.key('ArrowUp');
  a.wheel(3).focus();
  a.key('ArrowDown');
  assert.deepEqual([a.$('#q-quiet_start').value, a.$('#q-quiet_end').value, a.note()], ['08:00', '07:59', 'Quiet for 23 h 59 min']);
  assert.match(a.text('#q-zone'), /^Quiet for 23 h 59 min · in the hub’s time zone, Asia\/Jakarta\.$/);
  assert.match(a.text('#q-say'), /^From 08:00 to 07:59, /);
  await a.press('.clock-pop [data-done]');
  await a.press('#q-save');
  assert.deepEqual(await a.sent('PATCH', 'hub/settings'), { quiet_start: '08:00', quiet_end: '07:59' });
});

for (const [way, leave] of [['Done', (a) => a.press('.clock-pop [data-done]')], ['a press outside', (a) => a.press('.clock-cover')], ['Enter in the field', async (a) => { a.$('#q-quiet_start').focus(); a.key('Enter'); }], ['a press on another time', async (a) => a.tap('#q-digest_time')]]) {
  test(`FR_ALERT_10 ARY161 ${way} while a wheel turns keeps the number it is going to, and the form stays open`, async (t) => {
    const a = await quiet(t);
    a.tap('#q-quiet_start', 'mouse');
    a.scroll(1, 5);
    await until(() => a.values()[1] > 0 && a.values()[1] < 5, 'a wheel on its way');
    await leave(a);
    assert.equal(a.$('#q-quiet_start').value, '23:05');
    assert.equal(a.$('.clock-pop')?.getAttribute('aria-label'), way === 'a press on another time' ? 'Summary at' : undefined);
    await later(400);
    assert.equal(a.$('#q-quiet_start').value, '23:05');
    assert.ok(a.$('#q-save'));
    assert.equal(a.hub.calls.some((c) => c.key.startsWith('PATCH')), false);
  });
}

test('FR_ALERT_10 ARY161 Escape closes the wheels only and puts back what both fields said, also a half typed one', async (t) => {
  const a = await quiet(t);
  a.type('#q-quiet_end', '7');
  a.tap('#q-quiet_start', 'mouse');
  a.scroll(2, 2);
  a.scroll(0, 4);
  assert.equal(a.key('Escape').defaultPrevented, true);
  await later(400);
  assert.equal(a.$('.clock-pop'), null);
  assert.deepEqual([a.$('#q-quiet_start').value, a.$('#q-quiet_end').value], ['23:00', '7']);
  assert.ok(a.$('#q-save').disabled);
  assert.equal(a.active(), 'q-quiet_start');
  a.key('Escape');
  await later(0);
  assert.equal(a.document.querySelector('#modal-scrim:not([hidden]):not([data-leave]) #q-save'), null);
});

test('FR_ALERT_10 FR_UI_01 ARY161 the keyboard types as before, opens the wheels with an arrow, and Tab stays with them', async (t) => {
  const a = await quiet(t);
  const from = a.$('#q-quiet_start');
  from.focus();
  assert.equal(a.$('.clock-pop'), null);
  a.type('#q-quiet_start', '2130');
  assert.equal(from.value, '2130');
  assert.equal(a.key('ArrowDown').defaultPrevented, true);
  assert.equal(a.active(), 'From, hour');
  assert.ok(a.$('.clock-layer').classList.contains('keys'));
  const seen = [];
  for (let i = 0; i < 7; i++) { a.key('Tab'); seen.push(a.active()); }
  assert.deepEqual(seen, ['From, minute', 'To, hour', 'To, minute', 'Done', 'q-quiet_start', 'q-quiet_end', 'From, hour']);
  a.key('Tab', { shiftKey: true });
  assert.equal(a.active(), 'q-quiet_end');
  a.$('#q-quiet_end').setSelectionRange(0, 0);
  a.key('ArrowUp');
  assert.deepEqual([a.$('#q-quiet_end').value, a.values()], ['08:00', [21, 30, 8, 0]]);
  a.key('Enter');
  assert.equal(a.$('.clock-pop'), null);
  assert.equal(a.active(), 'q-quiet_end');
  assert.deepEqual([from.getAttribute('role'), from.getAttribute('aria-haspopup'), from.getAttribute('aria-expanded')], ['combobox', 'dialog', 'false']);
});

test('FR_ALERT_10 ARY161 four digits typed over open wheels turn them, fewer wait', async (t) => {
  const a = await quiet(t);
  a.tap('#q-quiet_start', 'mouse');
  assert.equal(a.active(), 'q-quiet_start');
  a.type('#q-quiet_start', '213');
  a.key('Shift');
  assert.deepEqual([a.values(), a.$('#q-quiet_start').value], [[23, 0, 7, 0], '213']);
  a.type('#q-quiet_start', '2130');
  assert.deepEqual([a.values(), a.$('#q-quiet_start').value, a.note()], [[21, 30, 7, 0], '21:30', 'Quiet for 9 h 30 min']);
  a.type('#q-quiet_start', '20:15');
  assert.equal(a.note(), 'Quiet for 10 h 45 min');
});

test('FR_ALERT_10 ARY161 after a touch the focus is back on the field without the keyboard of the phone', async (t) => {
  const a = await quiet(t);
  a.tap('#q-digest_time');
  assert.deepEqual(a.values(), [8, 0]);
  assert.equal(a.note(), '');
  a.tap('.clock-pop [data-done]');
  assert.deepEqual([a.active(), a.$('#q-digest_time').inputMode], ['q-digest_time', 'none']);
  assert.equal(a.tap('#q-digest_time'), false);
  assert.equal(a.active(), 'Summary at, hour');
  assert.equal(a.tap('#q-digest_time'), true);
  assert.deepEqual([a.active(), a.$('#q-digest_time').inputMode], ['q-digest_time', 'numeric']);
});

test('FR_ALERT_09 ARY161 Every week has one pair of wheels and says when the window ends', async (t) => {
  const a = await weekly(t);
  assert.match(a.text('#mw-when'), /^Ends at 03:00 · in the hub’s time zone, Asia\/Jakarta\.$/);
  a.tap('#mw-start');
  assert.equal(a.$('.clock-pop').getAttribute('aria-label'), 'Starts at');
  assert.deepEqual([a.values(), a.note()], [[2, 0], 'Ends at 03:00']);
  a.key('2'); a.key('3');
  a.key('ArrowRight');
  a.key('7');
  assert.deepEqual([a.$('#mw-start').value, a.note()], ['23:07', 'Ends at 00:07 the next day']);
  await a.press('.clock-cover');
  a.type('#mw-name', 'Updates');
  for (const [minutes, said] of [['53', 'Ends at 00:00 the next day'], ['52', 'Ends at 23:59'], ['1440', 'Ends at 23:07 the next day'], ['10080', 'Ends at 23:07, 7 days later'], ['10081', 'Times are'], ['', 'Times are'], ['90', 'Ends at 00:37 the next day']]) {
    a.type('#mw-mins', minutes);
    assert.ok(a.text('#mw-when').startsWith(said), `${minutes}: ${a.text('#mw-when')}`);
  }
  for (const day of a.all('#mw-days input')) day.checked = true;
  for (const [minutes, said] of [['1440', 'Never ends ·'], ['1439', 'Ends at 23:06 the next day']]) {
    a.type('#mw-mins', minutes);
    assert.ok(a.text('#mw-when').startsWith(said), `${minutes}: ${a.text('#mw-when')}`);
  }
  for (const day of a.all('#mw-days input')) day.checked = false;
  a.type('#mw-mins', '90');
  a.$('#mw-days input[value=sun]').checked = true;
  await a.press('#mw-save');
  const { start_time, duration_minutes } = await a.sent('POST', 'maintenance-windows');
  assert.deepEqual([start_time, duration_minutes], ['23:07', 90]);
});

test('FR_ALERT_09 ARY161 a weekly window that is edited opens its wheels on its own time', async (t) => {
  const a = await weekly(t, { start_time: '04:30', duration_minutes: 30 });
  a.tap('#mw-start');
  assert.deepEqual([a.values(), a.note()], [[4, 30], 'Ends at 05:00']);
});

test('FR_BACKUP_01 ARY161 the nightly backup has the same wheels, and turning them is an unsaved change', async (t) => {
  const a = await nightly(t);
  a.tap('#bk-schedule_time');
  assert.deepEqual(a.values(), [3, 0]);
  assert.equal(a.$('.clock-layer').parentElement, a.document.body);
  a.key('ArrowUp');
  assert.equal(a.$('#bk-schedule_time').value, '04:00');
  await a.press('.clock-pop [data-done]');
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), null);
  await a.press('#bk-save');
  assert.deepEqual(await a.sent('PATCH', 'backups/settings'), { schedule_time: '04:00' });
});

test('FR_BACKUP_01 FR_UI_01 ARY161 the keys of the page and the palette wait until the wheels are closed', async (t) => {
  const a = await nightly(t);
  a.tap('#bk-schedule_time');
  for (const [name, more] of [['o'], ['['], ['k', { ctrlKey: true }]]) a.key(name, more);
  await a.app.settle();
  assert.deepEqual([a.app.run('S.route'), a.document.documentElement.dataset.side, a.$('#cmdk-scrim').hidden, a.active()], ['backups', undefined, true, 'Time, hour']);
  a.key('Escape');
  a.key('k', { ctrlKey: true });
  assert.equal(a.$('#cmdk-scrim').hidden, false);
});

test('FR_BACKUP_01 ARY161 the wheels stay when the page under them is read again, and go when the page is left', async (t) => {
  const a = await nightly(t);
  const before = a.$('#bk-schedule_time');
  a.tap('#bk-schedule_time');
  a.app.run('BK.data.settings = {...BK.data.settings, keep_count: 9}; render()');
  assert.notEqual(a.$('#bk-schedule_time'), before);
  a.key('ArrowUp');
  assert.deepEqual([a.$('#bk-schedule_time').value, a.$('#bk-schedule_time').getAttribute('aria-expanded')], ['04:00', 'true']);
  await a.app.go('#/alerts');
  assert.equal(a.$('.clock-layer'), null);
});

test('FR_ALERT_10 NFR_05 ARY161 closed wheels ask for no frame and leave no listener', async (t) => {
  const a = await quiet(t);
  const { window } = a;
  const signals = [], listen = window.addEventListener;
  window.addEventListener = (type, run, options) => { if (options?.signal) signals.push([type, options.signal]); listen.call(window, type, run, options); };
  a.tap('#q-quiet_start', 'mouse');
  a.scroll(0, 3);
  await a.press('.clock-pop [data-done]');
  assert.deepEqual(signals.map(([type, signal]) => [type, signal.aborted]), [['resize', true], ['scroll', true], ['keydown', true]]);
  await later(150);
  let frames = 0;
  const ask = window.requestAnimationFrame;
  window.requestAnimationFrame = (run) => { frames++; return ask.call(window, run); };
  await later(200);
  assert.equal(frames, 0);
});
