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
