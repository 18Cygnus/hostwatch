import { release, until } from './harness.mjs';
import { at, fakeHub } from './fakehub.mjs';

export const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
export const calls = (hub, key) => hub.calls.filter((c) => c.key === key);
export const HOUR = 3600_000;
export const LIST = '#/settings/backups';
export const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

export const run = (id, more = {}) => ({
  id: `bkp_${id}`, trigger: 'scheduled', status: 'ok', started_at: at(-2 * HOUR), finished_at: at(-2 * HOUR + 4000), size_bytes: 421_888,
  sha256: 'a'.repeat(64), app_version: '1.0.0', schema_version: 1, master_key_id: '00112233aabbccdd', local_deleted_at: null, s3_status: 'none',
  s3_key: null, verified_at: null, requested_by: null, error: null, downloadable: true, ...more,
});
export const failed = (id, error, more = {}) => run(id, { status: 'failed', error, size_bytes: null, sha256: null, downloadable: false, ...more });

export const defaults = () => ({
  enabled: true, schedule_time: '03:00', keep_count: 14, local_dir: 'backups', pre_upgrade_enabled: true, stale_after_hours: 36, s3_enabled: false,
  s3_endpoint: null, s3_bucket: null, s3_region: null, s3_prefix: '', s3_path_style: false, s3_access_key: null, s3_secret_set: false,
  s3_needs_reentry: false, timezone: 'Asia/Tokyo', last_success_at: at(-2 * HOUR), last_error: null, last_error_at: null, local_free_bytes: 1e10,
  bucket_warning: 'The bucket must be private: an archive holds password and token hashes.',
});

export function backupHub({ runs = [run('1')], settings = {}, stale = false, ...more } = {}) {
  const hub = fakeHub(more);
  Object.assign(hub, { runs, backup: { ...defaults(), ...settings }, stale });
  hub.routes['GET /api/v1/backups'] = () => json({ items: hub.runs, next_cursor: null });
  hub.routes['GET /api/v1/backups/settings'] = () => json(hub.backup);
  hub.routes['PATCH /api/v1/backups/settings'] = (init) => json(Object.assign(hub.backup, JSON.parse(init.body)));
  hub.routes['POST /api/v1/backups'] = () => {
    const made = run(`n${hub.runs.length + 1}`, { trigger: 'manual', status: 'running', started_at: at(), finished_at: null, size_bytes: null, sha256: null, downloadable: false });
    hub.runs.unshift(made);
    return json(made, 202);
  };
  hub.routes['GET /api/v1/hub/status'] = () => json({ now: at(), version: '1.0.0', onboarding: hub.onboarding, warnings: hub.stale ? ['backup_stale'] : [], backup: { stale: hub.stale, stale_after_hours: 36, last_status: hub.runs[0]?.status ?? null, last_success_at: hub.runs.find((r) => r.status === 'ok')?.finished_at ?? null } });
  return hub;
}

export async function open(t, options = {}, hash = LIST) {
  const hub = backupHub(options);
  options.setup?.(hub);
  const app = await release(t, hub);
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
