import { release, until } from './harness.mjs';
import { backupDefaults, fakeHub, run, withBackups } from './fakehub.mjs';

export const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
export const calls = (hub, key) => hub.calls.filter((c) => c.key === key);
export const HOUR = 3600_000;
export const LIST = '#/settings/backups';
export const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

export { run };
export const failed = (id, error, more = {}) => run(id, { status: 'failed', error, size_bytes: null, sha256: null, downloadable: false, ...more });
export const defaults = backupDefaults;

export function backupHub({ runs, settings, stale, ...more } = {}) {
  return withBackups(fakeHub(more), { runs, settings, stale });
}

export async function open(t, options = {}, hash = LIST) {
  const hub = backupHub(options);
  options.setup?.(hub);
  const app = await release(t, hub, { session: options.session });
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
  const save = async () => {
    $('#bk-form').dispatchEvent(new app.window.Event('submit', { bubbles: true, cancelable: true }));
    await app.settle();
  };
  const changed = () => hub.push('hub.status_changed', {});
  const toasts = () => all('.toast .t-msg').map((e) => e.textContent).join(' | ');
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  if (hash === LIST && options.role !== 'viewer') await until(() => $('.bk-state'), 'the backups page');
  const said = () => text('.bk-state');
  const row = (id) => text(`.bk-row[data-id="bkp_${id}"]`);
  return { hub, app, $, all, text, type, press, save, changed, toasts, said, row };
}

export const reread = async (a) => {
  const reads = calls(a.hub, 'GET /api/v1/backups').length;
  a.changed();
  await until(() => calls(a.hub, 'GET /api/v1/backups').length > reads, 'read again');
  await pause(100);
};
