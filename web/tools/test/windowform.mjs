import { release, until } from './harness.mjs';
import { fakeHub, maintenance, rule } from './fakehub.mjs';

const settings = (timezone) => ({ timezone, quiet_enabled: false, quiet_start: '23:00', quiet_end: '07:00', digest_time: '08:00', group_interval_seconds: 300 });

export async function open(t, { now = '2026-12-29T07:10:00Z', zone = 'Asia/Jakarta', windows = [] } = {}) {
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

export const once = (starts_at, ends_at) => [maintenance('old', { name: 'Old', starts_at, ends_at })];
