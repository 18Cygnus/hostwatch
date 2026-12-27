import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { at } from './fakehub.mjs';
import { until } from './harness.mjs';
import { HOUR, open, pause, run } from './fakebackups.mjs';

const root = path.join(import.meta.dirname, '../../..');
const goSources = (dir) => readdirSync(path.join(root, dir)).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go')).map((f) => readFileSync(path.join(root, dir, f), 'utf8')).join('\n');

function copyCodes() {
  const own = goSources('internal/backup') + goSources('internal/backup/s3'), guard = goSources('internal/netguard');
  const netguard = new Map([...guard.matchAll(/(\w+)\s+Code = "(\w+)"/g)].map((m) => [m[1], m[2]]));
  assert.ok(netguard.size >= 8, `netguard codes: ${[...netguard.values()]}`);
  const codes = new Set(netguard.values());
  const named = (expr) => {
    if (/^(own\.Code|string\(guard\.Code\)|Code\(netguard\.StatusError\(.*\)\))$/.test(expr)) return;
    const code = /^"(\w+)"$/.exec(expr)?.[1] ?? netguard.get(/^string\(netguard\.(\w+)\)$/.exec(expr)?.[1]) ?? new RegExp(`\\b${expr.replace(/\W/g, '')}\\s*=\\s*"(\\w+)"`).exec(own)?.[1];
    assert.ok(code, `a code named in a way this test does not read: ${expr}`);
    codes.add(code);
  };
  for (const [, expr] of own.matchAll(/\bCode(?::| =) *([^,}\n]+)/g)) named(expr);
  for (const [, expr] of /func Code\(err error\) string \{([\s\S]*?)\n\}/.exec(own)[1].matchAll(/return (.+)/g)) named(expr);
  assert.ok(codes.size >= 20, `copy codes: ${[...codes]}`);
  return [...codes].sort();
}

const on = { s3_enabled: true, s3_endpoint: 'http://192.168.1.20:3900', s3_bucket: 'hostwatch-backups', s3_region: 'garage', s3_prefix: 'hub', s3_access_key: 'GKTESTTESTTEST', s3_secret_set: true };

test('FR_BACKUP_05 U8b_K1 with S3 off the page says nothing about copies, whatever is left from before', async (t) => {
  const left = { ...on, s3_enabled: false, last_error: 's3_access_denied', last_error_at: at(-HOUR), s3_needs_reentry: true };
  const a = await open(t, { settings: left, runs: [run('2', { s3_status: 'failed', error: 's3_access_denied' }), run('1', { s3_status: 'ok', started_at: at(-30 * HOUR), finished_at: at(-30 * HOUR) })] });
  assert.equal(a.text('#bk-s3'), '');
  assert.equal(a.all('.bk-state').length, 1);
  assert.doesNotMatch(a.said(), /S3|bucket/i);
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
  const a = await open(t, { settings: { ...on, s3_prefix: '', local_dir: '/mnt/usb' }, runs: [run('3', { started_at: at(-HOUR), finished_at: at(-HOUR) }), copied('2', 2), copied('1', 74)] });
  assert.match(copy(a), /backup made (today|yesterday) at \d\d:\d\d\./);
  assert.doesNotMatch(copy(a), /folder/);
  assert.doesNotMatch(a.said(), /losing the disk|same disk/);
});

const broke = (id, code, more = {}) => run(id, { s3_status: 'failed', error: `s3_${code}`, ...more });
const lastError = (code) => ({ ...on, last_error: code, last_error_at: at(-HOUR / 4) });
const machine = /s3_|http_|_|GKTEST/;

test('FR_BACKUP_05 U8b_K3 every code a copy can end with has a sentence of its own on the page, and no other', async (t) => {
  const a = await open(t, { settings: on });
  assert.deepEqual(a.app.run('Object.keys(S3_FAILURES).sort().join()').split(','), [...copyCodes(), 'verify_failed', 'delete_denied'].sort());
});

test('FR_BACKUP_05 U8b_K3 a step looks where the guide says', async (t) => {
  const a = await open(t, { settings: on });
  for (const [code, look] of Object.entries({ access_denied: /key ID.*send a new key/, bucket_not_found: /bucket name/, wrong_region: /region/, clock_skew: /clocks/, connect_failed: /machine is on/, timeout: /machine is on/, dns_failed: /look the name up/, blocked_target: /private addresses/, archive_damaged: /Back up now/, archive_unreadable: /who owns/, not_stored: /disk of the storage/, tls_failed: /certificate/, folder_missing: /Connect its disk/ }))
    assert.match(a.app.run(`S3_FAILURES.${code}[1]`), look, code);
});

test('AC_SEC_22 U8b_K3 a failed copy says why and what to do, and the backup on the hub still reads as done', async (t) => {
  const a = await open(t, { settings: on });
  const seen = new Set();
  for (const code of copyCodes()) {
    const [why, step] = JSON.parse(a.app.run(`JSON.stringify(S3_FAILURES[${JSON.stringify(code)}])`));
    a.hub.runs = [broke('2', code), copied('1', 26)];
    a.hub.backup = { ...a.hub.backup, ...lastError(`s3_${code}`) };
    a.changed();
    const head = new RegExp(`^The copy to S3 failed: ${why}\\.`);
    await until(() => head.test(copy(a)) && copy(a).includes(step), `${code}: ${copy(a)}`);
    assert.doesNotMatch(`${why} ${step}`, machine, code);
    assert.doesNotMatch(copy(a).replace(/http:\/\/\S+/g, ''), machine, code);
    assert.ok(a.$('#bk-s3 .si.warn'), code);
    assert.match(copy(a), /Tried (today|yesterday) at \d\d:\d\d\. The last copy to reach S3 is the backup made /);
    assert.match(a.text('#bk-say'), /^Last backup finished (today|yesterday) at/);
    assert.equal(a.$('#bk-say .si.warn, .bk-row .si.warn, .bk-row .si.crit'), null);
    seen.add(step);
  }
  assert.ok(seen.size > 8);
});

test('AC_SEC_22 U8b_K3 old copies that could not be removed are said beside the copy that arrived', async (t) => {
  const a = await open(t, { settings: on, runs: [copied('1')] });
  for (const code of copyCodes()) {
    const why = a.app.run(`S3_FAILURES[${JSON.stringify(code === 'access_denied' ? 'delete_denied' : code)}][0]`);
    a.hub.backup = { ...a.hub.backup, ...lastError(`s3_retention_${code}`) };
    a.changed();
    await until(() => copy(a).includes(`Old copies could not be removed from S3: ${why}.`), `${code}: ${copy(a)}`);
    assert.match(copy(a), /^The last copy to reach S3 is the backup made .*The hub tries again after the next copy\./);
    assert.doesNotMatch(copy(a).replace(/http:\/\/\S+/g, ''), machine, code);
    assert.ok(a.$('#bk-s3 .si.warn'), code);
  }
});

test('AC_SEC_22 U8b_K3 a code this page does not know is not shown, and a first copy that failed says none arrived', async (t) => {
  const a = await open(t, { settings: lastError('s3_brand_new'), runs: [broke('1', 'brand_new')] });
  assert.match(copy(a), /^The copy to S3 failed: it did not go through\..*hub log.*The hub knows of no copy in S3 yet\. The hub tries again on its own\./);
  assert.doesNotMatch(copy(a), /brand/);
  assert.ok(copy(a).includes(`Tried ${a.app.run(`saidAt('${a.hub.backup.last_error_at}')`)}.`), 'the time of the try, not of the backup');
  assert.match(a.text('#bk-say'), /same disk as the hub/);
});

test('FR_BACKUP_05 U8b_K3 a damaged backup that was not sent is said as such, also once an older one arrived', async (t) => {
  const a = await open(t, { settings: on, runs: [run('2', { s3_status: 'failed', error: 'verify_failed' }), copied('1', 26)] });
  assert.match(copy(a), /^The copy to S3 failed: the newest backup on the hub is damaged\..*Back up now.*The last copy to reach S3 is the backup made /);
  assert.doesNotMatch(copy(a), /tries again/);
  assert.match(a.text('#bk-say'), /The newest backup cannot be used: it failed Verify\./);
});

test('FR_BACKUP_03 U8b_K3 a copy that failed is still said once Verify has cleared the reason from its backup', async (t) => {
  const a = await open(t, { settings: lastError('s3_archive_damaged'), runs: [run('2', { s3_status: 'failed', error: null }), copied('1', 26)] });
  assert.match(copy(a), /^The copy to S3 failed: it did not go through\..*The hub tries again on its own\./);
  assert.ok(a.$('#bk-restore h2'), 'the rest of the page is there');
});

test('FR_BACKUP_09 U8b_K3 the guide a step names is a link to its heading', async (t) => {
  const guide = readFileSync(path.join(root, 'docs/deploy/s3.md'), 'utf8');
  const a = await open(t, { settings: lastError('s3_access_denied'), runs: [broke('1', 'access_denied')] });
  for (const [code, heading, anchor] of [['access_denied', 'Switch S3 on again, or send a new key', 'switch-s3-on-again-or-send-a-new-key'], ['wrong_region', 'Tell the hub', 'tell-the-hub']]) {
    assert.match(guide, new RegExp(`^## ${heading}$`, 'm'));
    a.hub.runs = [broke('1', code)];
    a.hub.backup = { ...a.hub.backup, ...lastError(`s3_${code}`) };
    a.changed();
    await until(() => a.$('#bk-s3 a')?.getAttribute('href') === `https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md#${anchor}`, `${code}: ${copy(a)}`);
    assert.match(copy(a), new RegExp(`“${heading}” in docs/deploy/s3\\.md`));
  }
});

test('FR_BACKUP_05 U8b_K4 S3 just switched on, or pointed somewhere new, has no copy yet and nothing has failed', async (t) => {
  const a = await open(t, { settings: on, runs: [run('1')] });
  assert.match(copy(a), /^The hub knows of no copy in S3 yet\. ?The hub copies the newest backup, then each one after it\. Copies go to the bucket hostwatch-backups/);
  assert.equal(a.$('#bk-s3 .si.warn, #bk-s3 .si.crit'), null);
  assert.doesNotMatch(copy(a), /fail|reached/i);
  assert.match(a.said(), /same disk as the hub/, 'until a copy arrives, one disk holds everything');
});

test('FR_BACKUP_05 U8b_K4 with no backup to copy it says the first one is', async (t) => {
  const a = await open(t, { settings: on, runs: [] });
  assert.match(copy(a), /^The hub knows of no copy in S3 yet\. ?The next backup is copied after it is made\./);
});

test('FR_BACKUP_05 U8b_K4 with the newest file gone or damaged, it is the next backup that is copied', async (t) => {
  for (const more of [{ downloadable: false }, { error: 'verify_failed' }]) {
    const a = await open(t, { settings: on, runs: [run('1', more)] });
    assert.match(copy(a), /^The hub knows of no copy in S3 yet\. ?The next backup is copied after it is made\./);
  }
});

test('FR_BACKUP_05 U8b_K4 switched off and on again, what failed before is not a failure now, until the next try fails', async (t) => {
  const a = await open(t, { settings: on, runs: [broke('1', 'access_denied')] });
  assert.match(copy(a), /^The hub knows of no copy in S3 yet\./);
  assert.equal(a.$('#bk-s3 .si.warn'), null);
  a.hub.backup = { ...a.hub.backup, ...lastError('s3_access_denied') };
  a.changed();
  await until(() => /^The copy to S3 failed: the storage refused the key\./.test(copy(a)), () => copy(a));
});

test('FR_BACKUP_05 U8b_K4 a later backup that failed on the hub does not hide the copy that failed before it', async (t) => {
  const a = await open(t, { settings: lastError('disk_full'), runs: [run('2', { status: 'failed', error: 'disk_full', downloadable: false }), broke('1', 'access_denied', { started_at: at(-30 * HOUR), finished_at: at(-30 * HOUR) })] });
  assert.match(copy(a), /^The copy to S3 failed: the storage refused the key\./);
  assert.doesNotMatch(copy(a), /Tried/, 'the time of the last error is the hub’s own');
});

test('FR_BACKUP_05 U8b_K5 a secret that has to be entered again is said with the way to do it, and there is no form', async (t) => {
  const a = await open(t, { settings: { ...on, s3_needs_reentry: true }, runs: [copied('1')] });
  assert.match(copy(a), /^The S3 secret has to be entered again\. ?See “Switch S3 on again, or send a new key” in docs\/deploy\/s3\.md\./);
  assert.match(copy(a), /Until then nothing is copied\. The last copy to reach S3 is the backup made /);
  assert.equal(a.$('#bk-s3 a').getAttribute('href'), 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md#switch-s3-on-again-or-send-a-new-key');
  assert.ok(a.$('#bk-s3 .si.warn'));
  assert.equal(a.$('#bk-s3 input, #bk-s3 button, #bk-form [data-bk^=s3]'), null);
  assert.doesNotMatch(copy(a), /tries again|GKTEST/);
  a.hub.runs = [run('1')];
  a.changed();
  await until(() => /Until then nothing is copied\. The hub knows of no copy in S3 yet\./.test(copy(a)), () => copy(a));
});

test('FR_BACKUP_05 U8b_K5 the bucket warning of the hub is on the page while S3 is on', async (t) => {
  const a = await open(t, { settings: on, runs: [copied('1')] });
  const said = a.hub.backup.bucket_warning;
  assert.ok(said.length > 20);
  assert.equal(a.all('#bk-s3 p.mu').at(-1).textContent, said);
  assert.equal(a.$('#bk-s3 .si.warn'), null, 'advice, not a fault');
});

const alertText = readFileSync(path.join(root, 'internal/alert/text.go'), 'utf8');

test('FR_ALERT_13 U8b_K6 the page names a cause in the words of the alert', async (t) => {
  const a = await open(t, { settings: on });
  const block = /var s3Failures = map\[string\]string\{([\s\S]*?)\n\}/.exec(alertText)[1];
  const said = Object.fromEntries([...block.matchAll(/"(\w+)":\s+"([^"]+)"/g)].map(([, code, words]) => [code.replace(/^s3_/, ''), words]));
  const { delete_denied: _, ...shown } = JSON.parse(a.app.run('JSON.stringify(Object.fromEntries(Object.entries(S3_FAILURES).map(([code, [why]]) => [code, why])))'));
  assert.deepEqual(said, shown);
});

function staleHub(options) {
  return { stale: true, settings: { ...on, ...lastError('s3_access_denied') }, runs: [run('2'), broke('1', 'access_denied', { started_at: at(-50 * HOUR), finished_at: at(-50 * HOUR) }), copied('0', 74)], ...options };
}
const lede = (words) => `No backup has reached S3 for more than 36 hours: ${words}.`;

test('FR_ALERT_13 U8b_K6 a copy that is stale is said on the page in the words of the incident, once', async (t) => {
  assert.match(alertText, /"Backups to S3 are stale"/);
  assert.match(alertText, /"No backup has reached S3 for more than %d hours%s\."/);
  const a = await open(t, staleHub());
  await until(() => copy(a).startsWith(lede('the storage refused the key')), () => copy(a));
  assert.ok(a.$('#bk-s3 .si.warn'));
  assert.match(a.text('#bk-say'), /^Last backup finished (today|yesterday)/);
  assert.equal(a.$('#bk-say .si.warn'), null);
  assert.equal(a.text('#sysbar'), '', 'the page says it, so no banner repeats it');
  await a.app.go('#/settings');
  assert.equal(a.text('#sysbar'), 'Backups to S3 are stale. No backup has reached S3 for more than 36 hours. Open Backups');
  assert.equal(a.$('#sysbar a').getAttribute('href'), '#/settings/backups');
});

test('FR_ALERT_13 U8b_K6 stale with no copy at all, or with nothing said about why, is still said', async (t) => {
  const a = await open(t, staleHub({ settings: on, runs: [run('1')] }));
  await until(() => /^No backup has reached S3 for more than 36 hours\. ?Press Back up now\. If no copy follows, read the hub log\./.test(copy(a)), () => copy(a));
  assert.ok(a.$('#bk-s3 .si.warn'));
  a.hub.backup.s3_needs_reentry = true;
  a.changed();
  await until(() => copy(a).startsWith(lede('the S3 secret has to be entered again')) && /Switch S3 on again/.test(copy(a)), () => copy(a));
});

test('FR_ALERT_13 U8b_K6 the copy is not called stale while the hub does not, or when only the backup on the hub is old', async (t) => {
  const old = (hours) => [copied('1', hours)];
  const a = await open(t, { settings: on, runs: old(74) });
  assert.match(copy(a), /^The last copy to reach S3 is the backup made on /);
  assert.equal(a.$('#bk-s3 .si.warn'), null, 'S3 was switched on or moved not long ago');
  a.hub.stale = true;
  a.hub.runs = [run('2', { status: 'failed', error: 'disk_full', downloadable: false }), copied('1', 2)];
  a.changed();
  await until(() => a.app.run('STORE.state.hub.backup.stale') && /Last backup failed/.test(a.said()) && /backup made (today|yesterday)/.test(copy(a)), () => a.said());
  await pause(200);
  assert.equal(a.$('#bk-s3 .si.warn'), null);
});

test('FR_ALERT_13 U8b_K6 when the backup on the hub is old too, a missing copy is not blamed on S3', async (t) => {
  const a = await open(t, { settings: on, stale: true, runs: [run('1', { started_at: at(-72 * HOUR), finished_at: at(-72 * HOUR) })] });
  await until(() => a.app.run('STORE.state.hub.backup.stale') && /No backup for more than 36 hours/.test(a.said()), () => a.said());
  assert.match(copy(a), /^The hub knows of no copy in S3 yet\./);
  await a.app.go('#/settings');
  assert.match(a.text('#sysbar'), /^Backups are stale\./);
});

test('FR_UI_01 U8b_K7 an upload that ends or fails shows on the open page through the stream', async (t) => {
  const a = await open(t, { settings: on, runs: [run('1')] });
  const before = a.$('#bk-settings input');
  assert.match(copy(a), /^The hub knows of no copy in S3 yet/);
  a.hub.runs = [copied('1')];
  a.changed();
  await until(() => /^The last copy to reach S3/.test(copy(a)), () => copy(a), 3000);
  assert.doesNotMatch(a.said(), /same disk/);
  a.hub.runs = [broke('2', 'timeout'), copied('1')];
  a.hub.backup = { ...a.hub.backup, ...lastError('s3_timeout') };
  a.changed();
  await until(() => /^The copy to S3 failed/.test(copy(a)), () => copy(a), 3000);
  assert.equal(a.$('#bk-settings input'), before, 'only the part that changed is built again');
  a.hub.backup.s3_enabled = false;
  a.changed();
  await until(() => copy(a) === '', () => copy(a), 3000);
});

test('FR_UI_08 U8b_K7 long names are wrapped as text, and markup in them stays text', async (t) => {
  const bucket = `${'b'.repeat(30)}.${'c'.repeat(32)}`, endpoint = `https://${'storage-'.repeat(12)}example.net:65535`, prefix = `/${'folder<img src=x>/'.repeat(5)}`;
  const a = await open(t, { settings: { ...on, s3_bucket: bucket, s3_endpoint: endpoint, s3_prefix: prefix }, runs: [copied('1')] });
  assert.deepEqual(a.all('#bk-s3 .mono').map((e) => e.textContent), [bucket, endpoint, prefix.slice(1, -1)]);
  assert.equal(a.$('#bk-s3 img'), null);
  assert.ok(a.$('#bk-s3 > .bk-state'), 'the block that wraps anywhere');
});

test('FR_UI_02 U8b_K7 a viewer is told nothing about copies and asks for none', async (t) => {
  const a = await open(t, { role: 'viewer', settings: on, stale: true });
  await until(() => a.app.view().includes('Only an admin can see backups'), 'the explanation');
  assert.doesNotMatch(a.app.view() + a.text('#sysbar'), /S3|bucket/);
  assert.equal(a.hub.calls.filter((c) => c.key.includes('/backups')).length, 0);
});

test('FR_ALERT_13 U8b_K7 the page follows a hub status that arrives after its own reading', async (t) => {
  const a = await open(t, { settings: on, runs: [run('2'), copied('1', 74)] });
  const status = a.hub.routes['GET /api/v1/hub/status'];
  a.hub.routes['GET /api/v1/hub/status'] = async (init) => { await pause(300); return status(init); };
  a.hub.stale = true;
  a.changed();
  await until(() => /^No backup has reached S3 for more than 36 hours\./.test(copy(a)), () => copy(a), 2000);
});

const ago = (hours) => ({ started_at: at(-hours * HOUR), finished_at: at(-hours * HOUR) });

test('FR_BACKUP_09 U8b_K3 a backup whose copy failed is still a good one on the hub', async (t) => {
  const good = ago(26);
  const a = await open(t, { settings: lastError('disk_full'), runs: [run('3', { status: 'failed', error: 'disk_full', downloadable: false }), broke('2', 'timeout', good), copied('1', 98)] });
  assert.equal(a.app.run('backupState().more').split('. ')[1], `The last good one finished ${a.app.run(`saidAt(${JSON.stringify(good.finished_at)})`)}.`);
});

test('FR_BACKUP_05 U8b_K2 with every file gone from the hub, the copy in S3 is not said to be unusable', async (t) => {
  const a = await open(t, { settings: on, runs: [copied('1', 2, { downloadable: false })] });
  assert.match(a.text('#bk-say'), /No earlier backup on this hub can be used now\./);
  assert.match(copy(a), /^The last copy to reach S3 is the backup made /);
});

test('FR_ALERT_13 U8b_K6 an old backup that just reached S3 is not said to have missed it', async (t) => {
  const a = await open(t, { settings: on, stale: true, runs: [copied('1', 50)] });
  await until(() => a.$('#bk-s3 .si.warn'), () => copy(a));
  assert.match(copy(a), /^The last copy to reach S3 is the backup made on /);
  assert.doesNotMatch(copy(a), /No backup has reached/);
});

test('FR_BACKUP_05 U8b_K3 once a new backup is made, the newest one is not called damaged', async (t) => {
  const a = await open(t, { settings: lastError('s3_archive_damaged'), runs: [run('3', ago(0.1)), broke('2', 'x', { ...ago(4), error: 'verify_failed' }), copied('1', 28)] });
  assert.match(copy(a), /^The last copy to reach S3 is the backup made /);
  assert.equal(a.$('#bk-s3 .si.warn'), null);
});

test('FR_BACKUP_05 U8b_K5 that archives are not encrypted is in sight, the rest one press away and kept open', async (t) => {
  const go = readFileSync(path.join(root, 'internal/api/backups.go'), 'utf8');
  const warning = [.../const bucketWarning = ([\s\S]*?)\n\n/.exec(go)[1].matchAll(/"([^"]*)"/g)].map((m) => m[1]).join('');
  const a = await open(t, { settings: { ...on, bucket_warning: warning }, runs: [copied('1')] });
  assert.equal(a.text('#bk-s3 summary'), 'The bucket must be private: archives are not encrypted.');
  assert.equal(a.text('#bk-s3 summary') + ' ' + a.text('#bk-s3 details p'), warning);
  const box = a.$('#bk-s3 details');
  assert.equal(box.open, false);
  box.open = true;
  a.hub.backup.last_success_at = at();
  a.changed();
  await pause(200);
  assert.equal(a.$('#bk-s3 details').open, true);
});

test('FR_BACKUP_05 U8b_K3 a backup whose file is gone is not said to be tried again', async (t) => {
  const a = await open(t, { settings: lastError('s3_timeout'), runs: [broke('1', 'timeout', { downloadable: false })] });
  assert.match(copy(a), /^The copy to S3 failed: the storage did not answer\./);
  assert.doesNotMatch(copy(a), /tries again/);
});

test('FR_BACKUP_05 U8b_K3 a delete the storage refuses is not answered with a new key', async (t) => {
  const a = await open(t, { settings: lastError('s3_retention_access_denied'), runs: [copied('1')] });
  assert.match(copy(a), /Old copies could not be removed from S3: the storage does not let this key delete\. Let the key delete in this bucket\./);
  assert.doesNotMatch(copy(a), /key ID|Switch S3 on again/);
});

test('FR_BACKUP_05 U8b_K3 Press Back up now is not said while a backup runs', async (t) => {
  const a = await open(t, { settings: on, stale: true, runs: [run('1')] });
  await until(() => /Press Back up now\./.test(copy(a)), () => copy(a));
  a.hub.runs = [run('2', { status: 'running', started_at: at(-1000), finished_at: null, downloadable: false }), run('1')];
  a.changed();
  await until(() => /Backing up now\./.test(a.said()) && !/Back up now/i.test(copy(a)), () => copy(a));
  assert.match(copy(a), /^No backup has reached S3 for more than 36 hours\./);
  a.hub.stale = false;
  a.hub.backup = { ...a.hub.backup, ...lastError('s3_archive_damaged') };
  a.hub.runs = [a.hub.runs[0], run('1', { s3_status: 'failed', error: 'verify_failed' })];
  a.changed();
  await until(() => /newest backup on the hub is damaged/.test(copy(a)), () => copy(a));
  assert.doesNotMatch(copy(a), /Back up now/i);
  a.hub.runs = a.hub.runs.slice(1);
  a.changed();
  await until(() => /then press Back up now to make a new one\./.test(copy(a)), () => copy(a));
});

test('FR_BACKUP_05 U8b_K3 a cause that a wrong address or bucket can bring about links to where they are set', async (t) => {
  const a = await open(t, { settings: on });
  for (const code of ['bucket_not_found', 'dns_failed', 'connect_failed', 'http_4xx']) {
    a.hub.runs = [broke('1', code)];
    a.hub.backup = { ...a.hub.backup, ...lastError(`s3_${code}`) };
    a.changed();
    const why = a.app.run(`S3_FAILURES[${JSON.stringify(code)}][0]`);
    await until(() => copy(a).includes(why), () => copy(a));
    assert.equal(a.$('#bk-s3 a')?.getAttribute('href'), 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md#tell-the-hub', code);
  }
});

test('FR_UI_09 U8b_K7 focus and what was opened stay when the block about S3 is built again', async (t) => {
  const a = await open(t, { settings: { ...lastError('s3_timeout'), bucket_warning: 'Keep the bucket private. Archives are not encrypted.' }, runs: [broke('1', 'timeout')] });
  const summary = () => a.$('#bk-s3 summary'), box = () => a.$('#bk-s3 details');
  for (const [opened, hours] of [[true, 26], [false, 50]]) {
    box().open = opened;
    summary().focus();
    const before = summary();
    a.hub.backup.last_error_at = at(-hours * HOUR);
    a.changed();
    await until(() => summary() !== before, () => copy(a));
    assert.equal(a.app.document.activeElement, summary(), `focus, opened ${opened}`);
    assert.equal(box().open, opened);
  }
});
