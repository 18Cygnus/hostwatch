import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { fakeHub, maintenance, rule } from './fakehub.mjs';

const settings = (timezone) => ({ timezone, quiet_enabled: false, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00', group_interval_seconds: 300 });

async function open(t, { now = '2026-12-29T07:10:00Z', zone = 'Asia/Jakarta', windows = [] } = {}) {
  const hub = fakeHub({ settings: settings(zone) });
  Object.assign(hub, { rules: [rule('disk')], windows, skew: Date.parse(now) - Date.now() });
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const press = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).click();
    await app.settle();
  };
  const time = (end, value) => {
    const input = $(`.cal-pop [data-time=${end}]`);
    input.value = value;
    input.dispatchEvent(new app.window.Event('change', { bubbles: true }));
  };
  const key = (name, more = {}) => {
    const event = new app.window.KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...more });
    (app.document.activeElement ?? app.document.body).dispatchEvent(event);
    return event;
  };
  const day = (iso) => press(`.cal-pop [data-day="${iso}"]`);
  const button = () => text('#mw-range');
  const calendar = async () => {
    await press('#mw-range');
    await until(() => $('.cal-pop'), 'the calendar');
  };
  const months = () => all('.cal-pop .cal-h b').map((b) => b.textContent);
  const focused = () => app.document.activeElement?.dataset?.day;
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go('#/alerts');
  await press('[data-act=atab][data-arg=maintenance]');
  await press(windows.length ? '[data-act=winedit]' : '[data-act=newwin]');
  await until(() => $('#mw-save'), 'the form');
  const sent = async (method = 'POST') => {
    await press('#mw-save');
    await until(() => hub.calls.some((c) => c.key.startsWith(`${method} /api/v1/maintenance-windows`)), 'the request');
    return hub.calls.find((c) => c.key.startsWith(`${method} /api/v1/maintenance-windows`)).body;
  };
  const named = (name = 'Patching') => { $('#mw-name').value = name; };
  return { hub, app, $, all, text, press, time, key, day, button, calendar, months, focused, sent, named };
}

const once = (starts_at, ends_at) => [maintenance('old', { name: 'Old', starts_at, ends_at })];

test('FR_ALERT_09 ARY140 the form has one button for the range, with the days in words, and no date field of the browser', async (t) => {
  const a = await open(t);
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
  assert.equal(a.$('#modal-scrim input[type=date]'), null);
  assert.equal(a.$('.cal-pop'), null);
  assert.equal(a.$('#mw-range').getAttribute('aria-haspopup'), 'dialog');
  assert.equal(a.$('#mw-range').getAttribute('aria-expanded'), 'false');
  assert.equal(a.text('#mw-when'), '1 h · in the hub’s time zone, Asia/Jakarta.');
});

test('FR_ALERT_09 ARY140 two months side by side start on Monday, six rows each, and today is marked', async (t) => {
  const a = await open(t);
  await a.calendar();
  assert.deepEqual(a.months(), ['December 2026', 'January 2027']);
  assert.deepEqual(a.all('.cal-pop thead')[0].textContent.match(/../g), ['Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa', 'Su']);
  assert.deepEqual(a.all('.cal-pop tbody').map((body) => body.rows.length), [6, 6]);
  assert.equal(a.$('.cal-pop [aria-current=date]').dataset.day, '2026-12-29');
  assert.equal(a.focused(), '2026-12-29');
  assert.equal(a.$('[data-day="2026-12-28"]').getAttribute('aria-disabled'), 'true');
  assert.equal(a.$('[data-day="2027-01-01"]').getAttribute('aria-disabled'), null);
  assert.equal(a.$('.cal-pop [data-go="-1"]').getAttribute('aria-disabled'), 'true');
  assert.equal(a.all('.cal-pop [data-go="1"]').length, 1);
  assert.equal(a.$('#mw-range').getAttribute('aria-expanded'), 'true');
  assert.equal(a.$('.cal-pop').getAttribute('aria-modal'), 'true');
  assert.equal(a.$('.modal').inert, true);
  assert.deepEqual(a.all('.cal-pop [data-day][tabindex="0"]').map((d) => d.dataset.day), ['2026-12-29']);
});

test('FR_ALERT_09 ARY140 two presses set the range, Done keeps it and it is sent in hub time', async (t) => {
  const a = await open(t);
  a.named();
  await a.calendar();
  await a.day('2026-12-30');
  assert.equal(a.$('.cal-pop [data-step=e]').getAttribute('aria-pressed'), 'true');
  await a.day('2027-01-02');
  assert.equal(a.button(), 'Wed 30 Dec 15:00 → Sat 2 Jan 16:00');
  assert.equal(a.$('[data-day="2026-12-31"]').parentElement.className, 'mid');
  assert.equal(a.$('[data-day="2027-01-02"]').parentElement.getAttribute('aria-selected'), 'true');
  assert.equal(a.text('.cal-long'), '3 d 1 h');
  await a.press('.cal-pop [data-done]');
  assert.equal(a.$('.cal-pop'), null);
  assert.equal(a.$('.modal').inert, false);
  assert.equal(a.app.document.activeElement.id, 'mw-range');
  const body = await a.sent();
  assert.deepEqual([body.starts_at, body.ends_at], ['2026-12-30T08:00:00.000Z', '2027-01-02T09:00:00.000Z']);
});

test('FR_ALERT_09 ARY140 Escape closes the calendar only, puts the range back and returns to its button', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.day('2026-12-30');
  a.time('s', '23:00');
  assert.notEqual(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
  const escape = a.key('Escape');
  assert.equal(escape.defaultPrevented, true);
  assert.equal(a.$('.cal-pop'), null);
  assert.ok(a.$('#mw-save'));
  assert.equal(a.$('#modal-scrim').hidden, false);
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
  assert.equal(a.app.document.activeElement.id, 'mw-range');
});

test('FR_ALERT_09 ARY140 a press outside keeps what was picked, and only the next press creates the window', async (t) => {
  const a = await open(t);
  a.named();
  await a.calendar();
  await a.day('2027-01-02');
  a.$('.cal-pop [data-time=s]').value = '10:00';
  await a.press('.cal-layer');
  assert.equal(a.$('.cal-pop'), null);
  assert.equal(a.button(), 'Sat 2 Jan 10:00 → Sat 2 Jan 11:00');
  assert.equal(a.app.document.activeElement.id, 'mw-range');
  assert.equal(a.hub.calls.filter((c) => c.key === 'POST /api/v1/maintenance-windows').length, 0);
  assert.equal((await a.sent()).starts_at, '2027-01-02T03:00:00.000Z');
});

test('FR_ALERT_09 ARY140 a press outside does not close over a time that is no time', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.time('e', '25:00');
  await a.press('.cal-layer');
  assert.ok(a.$('.cal-pop'));
  assert.equal(a.app.document.activeElement, a.$('.cal-pop [data-time=e]'));
  assert.equal(a.text('.cal-long'), 'Set the time as HH:MM.');
  a.key('Escape');
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
});

test('FR_ALERT_09 ARY140 moving the start keeps the length, and editing changes only what was picked', async (t) => {
  const a = await open(t, { windows: once('2026-12-30T03:00:00Z', '2027-01-01T03:00:00Z') });
  assert.equal(a.button(), 'Wed 30 Dec 10:00 → Fri 1 Jan 10:00');
  await a.calendar();
  await a.day('2027-01-05');
  assert.equal(a.button(), 'Tue 5 Jan 10:00 → Thu 7 Jan 10:00');
  a.time('s', '12:30');
  assert.equal(a.button(), 'Tue 5 Jan 12:30 → Thu 7 Jan 12:30');
  await a.press('.cal-pop [data-done]');
  const body = await a.sent('PATCH');
  assert.deepEqual(body, { starts_at: '2027-01-05T05:30:00.000Z', ends_at: '2027-01-07T05:30:00.000Z' });
});

test('FR_ALERT_09 ARY140 an earlier end time is the next day while the window is under 24 hours', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.day('2026-12-31');
  a.time('s', '2300');
  assert.equal(a.button(), 'Thu 31 Dec 23:00 → Fri 1 Jan 00:00');
  a.time('e', '01:00');
  assert.equal(a.button(), 'Thu 31 Dec 23:00 → Fri 1 Jan 01:00');
  a.time('e', '23:30');
  assert.equal(a.button(), 'Thu 31 Dec 23:00 → Thu 31 Dec 23:30');
  a.time('e', '23:00');
  assert.equal(a.button(), 'Thu 31 Dec 23:00 → Fri 1 Jan 23:00');
  a.time('e', '08:00');
  assert.equal(a.button(), 'Thu 31 Dec 23:00 → Fri 1 Jan 08:00');
  await a.press('.cal-pop [data-step=e]');
  await a.day('2027-01-02');
  a.time('e', '07:00');
  assert.equal(a.button(), 'Thu 31 Dec 23:00 → Sat 2 Jan 07:00');
});

test('FR_ALERT_09 ARY140 the same day picked for both, with an end time that is earlier, is an overnight window', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.time('s', '23:00');
  a.time('e', '01:00');
  await a.day('2026-12-30');
  await a.day('2026-12-30');
  assert.equal(a.button(), 'Wed 30 Dec 23:00 → Thu 31 Dec 01:00');
});

test('FR_ALERT_09 ARY140 a time that is no time keeps the calendar open and is not saved', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.time('e', '25:00');
  assert.equal(a.$('.cal-pop [data-time=e]').getAttribute('aria-invalid'), 'true');
  assert.equal(a.text('.cal-long'), 'Set the time as HH:MM.');
  await a.press('.cal-pop [data-done]');
  assert.ok(a.$('.cal-pop'));
  assert.equal(a.app.document.activeElement, a.$('.cal-pop [data-time=e]'));
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
  a.$('.cal-pop [data-time=e]').value = '18:00';
  await a.press('.cal-pop [data-done]');
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 18:00');
});

test('FR_ALERT_09 ARY140 past days follow the hub clock in the hub zone, not the browser', async (t) => {
  for (const [zone, today] of [['Pacific/Kiritimati', '2027-01-01'], ['Pacific/Honolulu', '2026-12-31']]) {
    await t.test(zone, async (t) => {
      const a = await open(t, { zone, now: '2026-12-31T20:00:00Z' });
      await a.calendar();
      assert.equal(a.$('.cal-pop [aria-current=date]').dataset.day, today);
      const before = a.all('.cal-pop [data-day]').filter((d) => d.dataset.day < today);
      assert.ok(before.every((d) => d.getAttribute('aria-disabled') === 'true'));
      await a.day(today);
      assert.equal(a.$('.cal-pop [data-step=e]').getAttribute('aria-pressed'), 'true');
    });
  }
});

test('FR_ALERT_09 ARY140 a start day that has passed stays shown in Edit and is not lost', async (t) => {
  const a = await open(t, { windows: once('2026-11-28T15:00:00Z', '2026-12-30T23:00:00Z') });
  assert.equal(a.button(), 'Sat 28 Nov 22:00 → Thu 31 Dec 06:00');
  await a.calendar();
  assert.deepEqual(a.months(), ['November 2026', 'December 2026']);
  assert.ok(a.$('[data-day="2026-11-28"]').classList.contains('on'));
  await a.press('.cal-pop [data-go="1"]');
  await a.press('.cal-pop [data-go="-1"]');
  assert.deepEqual(a.months(), ['November 2026', 'December 2026']);
  assert.equal(a.$('.cal-pop [data-go="-1"]').getAttribute('aria-disabled'), 'true');
  await a.press('.cal-pop [data-step=e]');
  assert.equal(a.$('[data-day="2026-12-28"]').getAttribute('aria-disabled'), 'true');
  await a.day('2027-01-03');
  await a.press('.cal-pop [data-done]');
  assert.deepEqual(await a.sent('PATCH'), { ends_at: '2027-01-02T23:00:00.000Z' });
});

test('FR_ALERT_09 ARY140 29 February is reached with the keys and with the arrows', async (t) => {
  const a = await open(t, { now: '2028-02-27T07:00:00Z' });
  await a.calendar();
  a.key('ArrowDown');
  assert.equal(a.focused(), '2028-03-05');
  a.key('ArrowUp');
  a.key('ArrowRight');
  a.key('ArrowRight');
  assert.equal(a.focused(), '2028-02-29');
  a.key('PageDown', { shiftKey: true });
  assert.equal(a.focused(), '2029-02-28');
  a.key('PageUp', { shiftKey: true });
  assert.equal(a.focused(), '2028-02-28');
});

test('FR_ALERT_09 ARY140 the keys of a date picker dialog move the day, over the new year, and never before today', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.key('ArrowLeft');
  assert.equal(a.focused(), '2026-12-29');
  a.key('ArrowRight');
  assert.equal(a.focused(), '2026-12-30');
  a.key('End');
  assert.equal(a.focused(), '2027-01-03');
  a.key('Home');
  assert.equal(a.focused(), '2026-12-29');
  a.key('PageDown');
  assert.equal(a.focused(), '2027-01-29');
  a.key('PageDown');
  assert.equal(a.focused(), '2027-02-28');
  assert.deepEqual(a.months(), ['January 2027', 'February 2027']);
  a.key('PageUp', { shiftKey: true });
  assert.equal(a.focused(), '2026-12-29');
  assert.deepEqual(a.all('.cal-pop [data-day][tabindex="0"]').length, 1);
});

test('FR_ALERT_09 ARY140 40 days, with start and end months apart', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.day('2027-01-20');
  await a.press('.cal-pop [data-go="1"]');
  await a.press('.cal-pop [data-go="1"]');
  await a.day('2027-03-01');
  assert.equal(a.button(), 'Wed 20 Jan 15:00 → Mon 1 Mar 16:00');
  assert.equal(a.text('.cal-long'), '40 d 1 h');
  await a.press('.cal-pop [data-step=s]');
  assert.deepEqual(a.months(), ['January 2027', 'February 2027']);
  await a.press('.cal-pop [data-step=e]');
  assert.deepEqual(a.months(), ['March 2027', 'April 2027']);
});

test('FR_ALERT_09 ARY140 a day more than half a year off says its year', async (t) => {
  const a = await open(t, { windows: once('2027-08-02T03:00:00Z', '2027-08-02T04:00:00Z') });
  assert.equal(a.button(), 'Mon 2 Aug 2027 10:00 → Mon 2 Aug 2027 11:00');
});

test('FR_ALERT_09 ARY140 a clock change in the hub zone shows the real length and refuses a window that ends before it starts', async (t) => {
  const a = await open(t, { zone: 'Europe/London', now: '2027-03-27T12:00:00Z' });
  await a.calendar();
  a.time('s', '00:30');
  await a.day('2027-03-28');
  a.time('e', '02:30');
  assert.equal(a.text('.cal-long'), '1 h');
  a.time('s', '01:30');
  a.time('e', '02:00');
  assert.equal(a.text('.cal-long'), 'It has to end after it starts.');
  await a.press('.cal-pop [data-done]');
  assert.ok(a.$('#mw-when').classList.contains('bad'));
  a.named();
  await a.press('#mw-save');
  assert.equal(a.text('#mw-err'), 'It has to end after it starts.');
});

test('FR_ALERT_09 ARY140 the calendar stays and still works when the hub is gone', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.hub.cut();
  a.app.run("Object.defineProperty(STORE.state, 'connection', { get: () => 'offline', configurable: true }); render(); syncReadOnly()");
  await a.app.settle();
  assert.ok(a.$('.cal-pop'));
  await a.day('2027-01-02');
  await a.press('.cal-pop [data-done]');
  assert.match(a.button(), /^Sat 2 Jan/);
});

test('FR_ALERT_09 ARY140 closing the dialog takes the calendar with it', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.app.run('closeModal()');
  assert.equal(a.$('.cal-layer'), null);
  assert.equal(a.$('.modal')?.inert ?? false, false);
});

test('FR_ALERT_09 ARY140 a phone shows one month with both arrows', async (t) => {
  const a = await open(t);
  a.app.window.matchMedia = (query) => ({ matches: query === '(pointer:coarse),(max-width:600px)', media: query, addEventListener() {}, removeEventListener() {} });
  await a.calendar();
  assert.deepEqual(a.months(), ['December 2026']);
  assert.equal(a.all('.cal-pop [data-go]').length, 2);
  assert.match(a.text('.cal-pop thead'), /^MonTueWed/);
});

test('FR_ALERT_09 ARY140 a time still being typed is not overwritten by the calendar drawing itself again', async (t) => {
  const a = await open(t);
  await a.calendar();
  const input = a.$('.cal-pop [data-time=s]');
  input.focus();
  input.value = '23:00';
  await a.day('2026-12-30');
  assert.equal(input.value, '23:00');
});

test('FR_ALERT_09 ARY140 a cancel wins over the change the removed field still sends', async (t) => {
  const a = await open(t);
  await a.calendar();
  const input = a.$('.cal-pop [data-time=s]');
  const remove = a.app.window.Element.prototype.remove;
  a.$('.cal-layer').remove = function () {
    input.value = '23:00';
    input.dispatchEvent(new a.app.window.Event('change', { bubbles: true }));
    remove.call(this);
  };
  a.key('Escape');
  assert.equal(a.button(), 'Tue 29 Dec 15:00 → Tue 29 Dec 16:00');
});

test('FR_ALERT_09 ARY140 turning a phone keeps the focus in the calendar, and Tab drops the preview of the keys', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.day('2026-12-30');
  a.key('ArrowRight');
  assert.equal(a.$('[data-day="2026-12-30"]').parentElement.className, 'from');
  assert.equal(a.$('[data-day="2026-12-31"]').parentElement.getAttribute('aria-selected'), 'false');
  a.key('Tab');
  assert.equal(a.$('[data-day="2026-12-30"]').parentElement.className, '');
  a.app.window.matchMedia = (query) => ({ matches: query === '(pointer:coarse),(max-width:600px)', media: query, addEventListener() {}, removeEventListener() {} });
  a.$('.cal-pop [data-day][tabindex="0"]').focus();
  a.app.window.dispatchEvent(new a.app.window.Event('resize'));
  assert.deepEqual(a.months(), ['December 2026']);
  assert.equal(a.focused(), '2026-12-31');
});

test('FR_ALERT_09 ARY140 equal times make a day long window on the same day picked twice, and none without it', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.time('s', '10:00');
  a.time('s', '11:00');
  a.time('e', '11:00');
  assert.equal(a.button(), 'Tue 29 Dec 11:00 → Wed 30 Dec 11:00');
  await a.day('2027-01-02');
  await a.day('2027-01-02');
  assert.equal(a.button(), 'Sat 2 Jan 11:00 → Sun 3 Jan 11:00');
});

test('FR_ALERT_09 ARY140 a window of no length is refused', async (t) => {
  const a = await open(t, { windows: once('2026-12-30T03:00:00Z', '2026-12-30T03:00:00Z') });
  assert.ok(a.$('#mw-when').classList.contains('bad'));
});

test('FR_ALERT_09 ARY140 the two presses take turns, and the end cannot be picked before the start', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.day('2027-01-05');
  assert.equal(a.$('[data-day="2027-01-04"]').getAttribute('aria-disabled'), 'true');
  await a.day('2027-01-07');
  assert.equal(a.$('.cal-pop [data-step=s]').getAttribute('aria-pressed'), 'true');
  assert.equal(a.$('[data-day="2027-01-04"]').getAttribute('aria-disabled'), null);
  assert.match(a.$('[data-day="2027-01-07"]').getAttribute('aria-label'), /^Thursday 7 January 2027, ends$/);
  assert.match(a.$('[data-day="2027-01-05"]').getAttribute('aria-label'), /^Tuesday 5 January 2027, starts$/);
});

test('FR_ALERT_09 ARY140 a past start can be pressed while the start is being picked', async (t) => {
  const a = await open(t, { windows: once('2026-12-28T03:00:00Z', '2026-12-30T03:00:00Z') });
  await a.calendar();
  await a.press('.cal-pop [data-step=s]');
  assert.equal(a.$('[data-day="2026-12-28"]').getAttribute('aria-disabled'), null);
  assert.equal(a.$('[data-day="2026-12-27"]').getAttribute('aria-disabled'), 'true');
});

test('FR_ALERT_09 ARY140 the arrow keys on the button open the calendar and do not scroll', async (t) => {
  const a = await open(t);
  a.$('#mw-range').focus();
  assert.equal(a.key('ArrowDown').defaultPrevented, true);
  assert.equal(a.focused(), '2026-12-29');
});

test('FR_ALERT_09 ARY140 a window made over the API with no real end still opens in Edit, and its end is not sent back', async (t) => {
  const a = await open(t, { windows: once('2026-12-30T03:00:00Z', '9999-12-31T23:59:59Z') });
  assert.match(a.button(), /^Wed 30 Dec 10:00 → .* 9999 /);
  await a.calendar();
  await a.press('.cal-pop [data-step=e]');
  assert.deepEqual(a.months(), ['November 9999', 'December 9999']);
  await a.press('.cal-pop [data-done]');
  a.named('Forever');
  assert.deepEqual(await a.sent('PATCH'), { name: 'Forever' });
});

test('FR_ALERT_09 ARY140 turning the month says which months are shown, and a wrong time is told with its field', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.press('.cal-pop [data-go="1"]');
  assert.equal(a.text('.cal-said'), 'January 2027 and February 2027');
  a.time('e', '25:00');
  assert.equal(a.text(`#${a.$('.cal-pop [data-time=e]').getAttribute('aria-describedby')}`), 'Set the time as HH:MM.');
});

test('FR_ALERT_09 ARY140 K2 an end day that was pressed stays while the times are typed, in either order', async (t) => {
  for (const order of [['s', 'e'], ['e', 's']]) {
    await t.test(order.join(' then '), async (t) => {
      const a = await open(t);
      await a.calendar();
      await a.day('2026-12-30');
      await a.day('2026-12-31');
      for (const end of order) a.time(end, end === 's' ? '23:30' : '00:30');
      assert.equal(a.button(), 'Wed 30 Dec 23:30 → Thu 31 Dec 00:30');
      assert.equal(a.text('.cal-long'), '1 h');
      a.time('e', '23:45');
      assert.equal(a.button(), 'Wed 30 Dec 23:30 → Thu 31 Dec 23:45');
    });
  }
});

test('FR_ALERT_09 ARY140 K2 a pressed end day stays over Done and a new start, and gives way only when the window would not end after it starts', async (t) => {
  const a = await open(t);
  await a.calendar();
  await a.day('2026-12-30');
  await a.day('2027-01-02');
  await a.press('.cal-pop [data-done]');
  await a.calendar();
  a.time('s', '10:00');
  assert.equal(a.button(), 'Wed 30 Dec 10:00 → Sat 2 Jan 16:00');
  await a.day('2026-12-31');
  assert.equal(a.button(), 'Thu 31 Dec 10:00 → Sat 2 Jan 16:00');
  await a.press('.cal-pop [data-step=s]');
  await a.day('2027-01-05');
  assert.equal(a.button(), 'Tue 5 Jan 10:00 → Thu 7 Jan 16:00');
  await a.press('.cal-pop [data-step=s]');
  await a.day('2027-01-04');
  assert.equal(a.button(), 'Mon 4 Jan 10:00 → Wed 6 Jan 16:00');
});

test('FR_ALERT_09 ARY140 K2 one day pressed twice for an overnight window leaves the end day free', async (t) => {
  const a = await open(t);
  await a.calendar();
  a.time('s', '23:00');
  a.time('e', '01:00');
  await a.day('2026-12-30');
  await a.day('2026-12-30');
  a.time('e', '23:45');
  assert.equal(a.button(), 'Wed 30 Dec 23:00 → Wed 30 Dec 23:45');
});

test('FR_ALERT_09 ARY140 K3 a running window opens on Ends, one that has not begun or is over on Starts', async (t) => {
  for (const [name, from, to, step] of [['running', '2026-12-28T03:00:00Z', '2027-03-01T03:00:00Z', 'e'], ['begun today', '2026-12-29T02:00:00Z', '2026-12-29T09:00:00Z', 'e'], ['ahead', '2026-12-30T03:00:00Z', '2026-12-30T04:00:00Z', 's'], ['over', '2026-12-20T03:00:00Z', '2026-12-20T04:00:00Z', 's']]) {
    await t.test(name, async (t) => {
      const a = await open(t, { windows: once(from, to) });
      await a.calendar();
      assert.equal(a.$(`.cal-pop [data-step=${step}]`).getAttribute('aria-pressed'), 'true');
      assert.ok(a.focused());
    });
  }
});

test('FR_ALERT_09 ARY140 K3 the first press on a running window moves its end, not its start', async (t) => {
  const a = await open(t, { windows: once('2026-12-28T03:00:00Z', '2026-12-30T03:00:00Z') });
  await a.calendar();
  await a.day('2027-01-07');
  await a.press('.cal-pop [data-done]');
  assert.deepEqual(await a.sent('PATCH'), { ends_at: '2027-01-07T03:00:00.000Z' });
});

test('FR_ALERT_09 ARY140 K4 a wide touch screen shows one month', async (t) => {
  const a = await open(t);
  a.app.window.matchMedia = (query) => ({ matches: query.includes('(pointer:coarse)'), media: query, addEventListener() {}, removeEventListener() {} });
  await a.calendar();
  assert.deepEqual(a.months(), ['December 2026']);
});

test('FR_ALERT_09 ARY140 K2 two pressed days and two typed times are the window, whatever was typed first', async (t) => {
  const a = await open(t);
  for (const [from, to, start, end, ends] of [['2026-12-30', '2026-12-31', '23:30', '00:30', 'Thu 31 Dec'], ['2026-12-30', '2026-12-30', '23:30', '00:30', 'Thu 31 Dec'], ['2026-12-30', '2026-12-30', '05:00', '13:30', 'Wed 30 Dec'], ['2026-12-30', '2026-12-30', '17:00', '18:00', 'Wed 30 Dec']]) {
    for (const order of ['se', 'es']) {
      await a.calendar();
      await a.day(from);
      await a.day(to);
      for (const k of order) a.time(k, k === 's' ? start : end);
      assert.equal(a.button(), `Wed 30 Dec ${start} → ${ends} ${end}`, `${order} ${to}`);
      a.key('Escape');
    }
  }
});

test('FR_ALERT_09 ARY140 K3 a press in the calendar never moves the start of a running window, unless Starts was pressed', async (t) => {
  const a = await open(t, { windows: once('2026-12-28T03:00:00Z', '2026-12-30T03:00:00Z') });
  await a.calendar();
  for (const day of ['2027-01-07', '2027-01-05', '2026-12-31']) await a.day(day);
  assert.equal(a.button(), 'Mon 28 Dec 10:00 → Thu 31 Dec 10:00');
  await a.press('.cal-pop [data-step=s]');
  for (const day of ['2026-12-30', '2027-01-02', '2027-01-03']) await a.day(day);
  assert.equal(a.button(), 'Wed 30 Dec 10:00 → Sun 3 Jan 10:00');
});

test('FR_ALERT_09 ARY140 K3 a new window whose start passed while the form was open still opens on Starts', async (t) => {
  const a = await open(t);
  a.app.run('STORE.state.offset += 4200000');
  await a.calendar();
  assert.equal(a.$('.cal-pop [data-step=s]').getAttribute('aria-pressed'), 'true');
});
