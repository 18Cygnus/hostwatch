import test from 'node:test';
import assert from 'node:assert/strict';
import { at } from './fakehub.mjs';
import { HOUR, failed, open, run } from './fakebackups.mjs';

const on = { s3_enabled: true, s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hostwatch-backups', s3_region: 'garage', s3_prefix: 'hub', s3_access_key: 'GKTESTTESTTEST', s3_secret_set: true };

test('FR_BACKUP_05 U8b_K1 with S3 off the page says nothing about copies, whatever is left from before', async (t) => {
  const left = { ...on, s3_enabled: false, last_error: 's3_access_denied', last_error_at: at(-HOUR), s3_needs_reentry: true };
  const a = await open(t, { settings: left, runs: [run('2', { s3_status: 'failed', error: 's3_access_denied' }), run('1', { s3_status: 'ok', started_at: at(-30 * HOUR), finished_at: at(-30 * HOUR) })] });
  assert.equal(a.text('#bk-s3'), '');
  assert.equal(a.all('.bk-state').length, 1);
  assert.doesNotMatch(a.app.view(), /S3|bucket/i);
  assert.match(a.said(), /Last backup finished (today|yesterday) at.*That is the same disk as the hub: if this machine is lost, the backups are lost with it\./);
});

const copied = (id, hours = 2, more = {}) => run(id, { s3_status: 'ok', started_at: at(-hours * HOUR), finished_at: at(-hours * HOUR), ...more });
const copy = (a) => a.text('#bk-s3');

test('FR_BACKUP_05 U8b_K2 a copy that arrived is said with its time, and the same disk warning is gone', async (t) => {
  const a = await open(t, { settings: on, runs: [copied('1')] });
  assert.match(copy(a), /^The last copy to reach S3 is the backup made (today|yesterday) at \d\d:\d\d\./);
  assert.match(copy(a), /Copies go to the bucket hostwatch-backups at http:\/\/192\.168\.1\.20:3900, folder hub\./);
  assert.deepEqual(a.all('#bk-s3 .mono').map((e) => e.textContent), ['hostwatch-backups', 'http://192.168.1.20:3900', 'hub']);
  assert.equal(a.$('#bk-s3 .si.warn, #bk-s3 .si.crit, #bk-s3 .si.ok'), null);
  assert.doesNotMatch(a.app.view(), /same disk|losing the disk|GKTEST/);
  assert.match(a.text('#bk-say'), /New backups go to the folder backups inside the hub’s data folder\./);
});

test('FR_BACKUP_05 U8b_K2 the copy named is the newest that arrived, and a folder outside the data folder gets no disk warning either', async (t) => {
  const a = await open(t, { settings: { ...on, s3_prefix: '', local_dir: '/mnt/usb' }, runs: [run('3', { started_at: at(-HOUR), finished_at: at(-HOUR) }), copied('2', 50), copied('1', 74)] });
  assert.match(copy(a), /backup made on \d+ \w+ at \d\d:\d\d\./);
  assert.doesNotMatch(copy(a), /folder/);
  assert.doesNotMatch(a.said(), /losing the disk|same disk/);
});
