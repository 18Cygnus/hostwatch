import test from 'node:test';
import assert from 'node:assert/strict';
import { onIosHomeScreen, release, until } from './harness.mjs';
import { at, problem, rule } from './fakehub.mjs';
import { HOUR, LIST, backupHub, calls, defaults, failed, json, open, pause, reread, run } from './fakebackups.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

test('FR_BACKUP_09 U8a_1 a good state says when, how large, where, and that one disk holds everything', async (t) => {
  const a = await open(t);
  assert.match(a.said(), /Last backup finished (today|yesterday) at \d\d:\d\d\./);
  assert.match(a.said(), /412 KB, made on schedule\./);
  assert.match(a.said(), /New backups go to the folder backups inside the hub’s data folder\./);
  assert.match(a.said(), /same disk as the hub: if this machine is lost, the backups are lost with it/);
  assert.equal(a.$('.bk-state .si.warn, .bk-state .si.crit, .bk-state .si.ok'), null, 'no colour when nothing is wrong');
  assert.equal(a.$('.bk-state .mono').textContent, 'backups');
  assert.equal(a.text('.set-head h1'), 'Backups');
  assert.doesNotMatch(a.said(), /S3|bucket/i);
  assert.equal(a.$('#side .nav-i[data-arg=backups]').getAttribute('aria-current'), 'page');
  assert.equal(a.$('#side .nav-i[data-arg=settings]').getAttribute('aria-current'), null);
  assert.equal(a.app.document.title, 'Backups · hostwatch');
});

test('FR_BACKUP_01 U8a_1 a folder outside the data folder is not called the same disk', async (t) => {
  const a = await open(t, { settings: { local_dir: '/mnt/usb/hostwatch' } });
  assert.match(a.said(), /New backups go to the folder \/mnt\/usb\/hostwatch\..*own disk, losing the disk loses the backups too\./);
  assert.doesNotMatch(a.said(), /same disk/);
});

test('FR_BACKUP_09 U8a_2 each thing that is wrong is named with one step to fix it', async (t) => {
  const a = await open(t);
  const cases = [
    [[failed('2', 'folder_missing'), run('1')], {}, false, /Last backup failed: the backup folder is missing\..*Connect its disk, restart the hub, then press Back up now\..*last good one finished/i],
    [[failed('2', 'folder_not_writable')], {}, false, /hub cannot write to the folder\..*systemd.*Backups on another disk.*docs\/deploy\/hub\.md.*no earlier backup/i],
    [[failed('2', 'disk_full')], {}, false, /the disk is full\..*Free some space, then press Back up now\./],
    [[failed('2', 'integrity_check_failed'), run('1')], {}, false, /the hub’s database is damaged\..*restore your newest good backup/],
    [[failed('2', 'database_too_large')], {}, false, /database is over 2 GB\..*hub log/],
    [[failed('2', 'interrupted')], {}, false, /the hub stopped while it was running\..*Press Back up now\./],
    [[failed('2', 'backup_failed')], {}, false, /Last backup failed\..*Press Back up now\. If it fails again, read the hub log\./],
    [[run('2', { error: 'verify_failed' })], {}, false, /newest backup cannot be used: it failed Verify\..*Press Back up now/],
    [[run('2', { downloadable: false })], {}, false, /file of the newest backup is missing\..*disk connected\?.*Back up now/],
    [[run('2', { started_at: at(-72 * HOUR), finished_at: at(-72 * HOUR) })], {}, true, /No backup for more than 36 hours\..*Press Back up now and watch the result\..*Last one finished/],
    [[run('2', { started_at: at(-72 * HOUR), finished_at: at(-72 * HOUR) })], { enabled: false }, true, /No backup for more than 36 hours\..*nightly backup is off: tick Back up every night below, then press Back up now/],
    [[run('2')], { enabled: false }, false, /The nightly backup is off\..*Tick Back up every night below\./],
    [[], { last_success_at: null }, true, /No backup has been made yet\..*Press Back up now\./],
    [[], { last_success_at: null, enabled: false }, false, /No backup has been made yet\..*Press Back up now\..*The nightly backup is off\./],
  ];
  for (const [runs, settings, stale, expected] of cases) {
    Object.assign(a.hub, { runs, stale });
    a.hub.backup = { ...defaults(), ...settings };
    a.changed();
    await until(() => expected.test(a.said()) && a.$('.bk-state .si.warn, .bk-state .si.crit'), `${expected}, said: ${a.said()}`);
  }
});

test('FR_BACKUP_03 U8a_2 a hub that has had no night yet is not coloured as a fault', async (t) => {
  const a = await open(t, { runs: [], settings: { last_success_at: null } });
  assert.match(a.said(), /No backup has been made yet\..*The first nightly one runs at 03:00\./);
  assert.equal(a.$('.bk-state .si.warn, .bk-state .si.crit'), null);
});

test('FR_ALERT_13 U8a_2 a backup just made is not called old while the hub status lags', async (t) => {
  const a = await open(t, { stale: true });
  assert.match(a.said(), /Last backup finished (today|yesterday) at/);
  assert.equal(a.$('.bk-state .si.warn'), null);
});

test('FR_UI_04 U8a_10 a page that could not be read again says it may be out of date', async (t) => {
  const a = await open(t);
  a.hub.routes['GET /api/v1/backups'] = () => problem(500, 'internal');
  a.changed();
  await until(() => /This may be out of date.*req_TEST/.test(a.said()), 'the warning');
  assert.match(a.said(), /Last backup finished/);
});

test('FR_BACKUP_06 U8a_3 Back up now shows that a backup runs, until it is done', async (t) => {
  const a = await open(t);
  const button = () => a.$('[data-act=bkrun]');
  assert.equal(button().getAttribute('aria-busy'), 'false');
  await a.press('[data-act=bkrun]');
  await until(() => button().getAttribute('aria-busy') === 'true' && /Backing up now\./.test(a.said()), 'running');
  assert.match(a.said(), /The last good one finished (today|yesterday)/);
  assert.equal(a.$('.bk-row[data-id=bkp_n2]'), null, 'the list does not grow until the backup is done');
  await a.press('[data-act=bkrun]');
  assert.equal(calls(a.hub, 'POST /api/v1/backups').length, 1);
  const reads = calls(a.hub, 'GET /api/v1/backups').length;
  Object.assign(a.hub.runs[0], { status: 'ok', size_bytes: 2_500_000, finished_at: at(), downloadable: true });
  await until(() => button().getAttribute('aria-busy') === 'false' && a.row('n2'), 'done without any event', 6000);
  assert.ok(calls(a.hub, 'GET /api/v1/backups').length > reads);
  assert.match(a.row('n2'), /Manual · 2\.4 MB/);
});

test('FR_BACKUP_03 U8a_3 a backup started elsewhere is shown as running, after a reload and in another tab', async (t) => {
  const a = await open(t, { runs: [run('2', { status: 'running', started_at: at(-1000), finished_at: null, downloadable: false }), run('1')] });
  assert.equal(a.$('[data-act=bkrun]').getAttribute('aria-busy'), 'true');
  assert.match(a.said(), /Backing up now\./);
  a.hub.runs = [run('1')];
  a.changed();
  await until(() => a.$('[data-act=bkrun]').getAttribute('aria-busy') === 'false', 'idle again');
  a.hub.runs = [run('3', { status: 'running', started_at: at(-1000), finished_at: null, downloadable: false }), run('1')];
  await until(() => a.$('[data-act=bkrun]').getAttribute('aria-busy') === 'true', 'found by polling, no event', 8000);
});

test('AC_API_25 U8a_3 a second Back up now says one is already running', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.routes['POST /api/v1/backups'] = () => problem(409, 'backup_in_progress', { detail: 'A backup is already running.' }); } });
  await a.press('[data-act=bkrun]');
  await until(() => a.toasts().includes('A backup is already running.'), 'the toast');
});

test('FR_BACKUP_09 U8a_4 the list shows time, size, cause and what became of each archive', async (t) => {
  const a = await open(t, {
    runs: [
      run('ok', { trigger: 'manual' }),
      failed('bad', 'disk_full', { started_at: at(-3 * HOUR) }),
      run('gone', { downloadable: false, started_at: at(-4 * HOUR) }),
      run('rot', { error: 'verify_failed', started_at: at(-5 * HOUR) }),
      run('up', { trigger: 'pre_upgrade', verified_at: at(-HOUR), started_at: at(-6 * HOUR) }),
      run('pruned', { downloadable: false, local_deleted_at: at(-HOUR), started_at: at(-7 * HOUR) }),
    ],
  });
  assert.deepEqual(a.all('.bk-row').map((r) => r.dataset.id), ['bkp_ok', 'bkp_bad', 'bkp_gone', 'bkp_rot', 'bkp_up']);
  assert.match(a.row('ok'), /(Today|Yesterday) \d\d:\d\d ?Manual · 412 KB/);
  assert.match(a.row('bad'), /Scheduled.*Failed: the disk is full/);
  assert.ok(a.$('.bk-row[data-id=bkp_bad] .si.crit'));
  assert.match(a.row('gone'), /File is missing/);
  assert.match(a.row('rot'), /Cannot be used: it failed Verify/);
  assert.match(a.row('up'), /Before upgrade.*Verified (today|yesterday) at/);
  const actions = (id) => a.all(`.bk-row[data-id=bkp_${id}] [data-act=bkverify], .bk-row[data-id=bkp_${id}] [data-act=bkget]`).length;
  assert.deepEqual(['ok', 'bad', 'gone', 'rot', 'up'].map(actions), [2, 0, 0, 2, 2]);
  assert.equal(a.$('.bk-row .si.ok'), null);
  assert.equal((a.app.view().match(/password hashes/g) ?? []).length, 1);
});

test('FR_BACKUP_09 U8a_4 a long list shows ten and the rest on request', async (t) => {
  const a = await open(t, { runs: Array.from({ length: 14 }, (_, i) => run(`r${i}`, { started_at: at(-(i + 2) * HOUR) })) });
  assert.equal(a.all('.bk-row').length, 10);
  await a.press('[data-act=bkall]');
  assert.equal(a.all('.bk-row').length, 14);
  assert.equal(a.$('[data-act=bkall]'), null);
});

test('FR_BACKUP_09 U8a_4 Verify says what it found', async (t) => {
  let answer = { ok: true, integrity_check: 'ok' };
  const a = await open(t, {
    setup: (hub) => {
      hub.routes['POST /api/v1/backups/bkp_1/verify'] = () => {
        if (answer.ok) hub.runs[0].verified_at = at();
        return json({ backup_id: 'bkp_1', verified_at: at(), ...answer });
      };
    },
  });
  await a.press('[data-act=bkverify]');
  await until(() => /Verified today at/.test(a.row('1')), 'verified');
  assert.match(a.toasts(), /can be restored/);
  answer = { ok: false, integrity_check: 'not checked: the archive could not be read or unpacked on this machine' };
  a.hub.runs[0].verified_at = null;
  await a.press('[data-act=bkverify]');
  await until(() => /Not checked: the archive could not be read/.test(a.row('1')), 'the reason');
  a.hub.routes['POST /api/v1/backups/bkp_1/verify'] = () => problem(404, 'backup_not_local', { detail: 'There is no local archive of this backup.' });
  await a.press('[data-act=bkverify]');
  await until(() => a.toasts().includes('There is no local archive'), 'the refusal');
  assert.equal(a.$('[data-act=bkverify]').dataset.busy, undefined);
});

test('FR_BACKUP_01 U8a_5 only what was changed is saved', async (t) => {
  const a = await open(t);
  assert.deepEqual([a.$('#bk-enabled').checked, a.$('#bk-schedule_time').value, a.$('#bk-keep_count').value, a.$('#bk-local_dir').value], [true, '03:00', '14', 'backups']);
  assert.match(a.text('label[for=bk-schedule_time]'), /Time \(GMT\+9\)/);
  assert.match(a.text('#bk-form'), /Connect the disk before you save/);
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), 'true');
  a.type('#bk-keep_count', '30');
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), null);
  a.type('#bk-enabled', false);
  await a.save();
  await until(() => a.toasts().includes('Saved'), 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/backups/settings').map((c) => c.body), [{ enabled: false, keep_count: 30 }]);
  assert.deepEqual([a.$('#bk-enabled').checked, a.$('#bk-keep_count').value], [false, '30']);
  await a.save();
  assert.equal(calls(a.hub, 'PATCH /api/v1/backups/settings').length, 1, 'nothing left to save');
});

test('FR_BACKUP_01 U8a_5 a refused folder is explained in full beside the field, and the typed value stays', async (t) => {
  const message = 'Cannot be used, the folder is not marked for this hub: is its disk mounted? If the disk is back, restart the hub. If this is the right folder, make an empty file named .hostwatch-01234567 in it.';
  const a = await open(t, { setup: (hub) => { hub.routes['PATCH /api/v1/backups/settings'] = () => problem(422, 'validation_failed', { errors: [{ field: 'local_dir', code: 'invalid_format', message }] }); } });
  a.type('#bk-local_dir', '/mnt/usb/hostwatch');
  await a.save();
  await until(() => a.text('#bk-local_dir-err') === message, 'the message');
  assert.equal(a.$('#bk-local_dir').getAttribute('aria-invalid'), 'true');
  assert.equal(a.$('#bk-local_dir').value, '/mnt/usb/hostwatch');
  assert.match(a.said(), /New backups go to the folder backups/);
  a.changed();
  await until(() => calls(a.hub, 'GET /api/v1/backups/settings').length > 1, 'read again');
  await a.app.settle();
  assert.equal(a.text('#bk-local_dir-err'), message);
  assert.equal(a.$('#bk-local_dir').value, '/mnt/usb/hostwatch');
  a.type('#bk-local_dir', '/mnt/usb/other');
  assert.equal(a.$('#bk-local_dir-err'), null);
  a.app.run('render()');
  assert.equal(a.$('#bk-local_dir-err'), null);
  assert.equal(a.$('#bk-local_dir').getAttribute('aria-invalid'), null);
  await a.app.go('#/overview');
  await a.app.go(LIST);
  await until(() => a.$('#bk-local_dir'), 'the form again');
  assert.equal(a.$('#bk-local_dir').value, '/mnt/usb/other', 'an unsaved edit waits until it is saved');
});

test('FR_BACKUP_01 U8a_5 a number of backups that is not a number is not sent', async (t) => {
  const a = await open(t);
  a.type('#bk-keep_count', '');
  await a.save();
  await until(() => a.text('#bk-keep_count-err') === 'Enter a number from 1 to 90.', 'the message');
  assert.equal(calls(a.hub, 'PATCH /api/v1/backups/settings').length, 0);
});

test('FR_UI_04 U8a_5 a save that fails without a field says why and keeps the edit', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.routes['PATCH /api/v1/backups/settings'] = () => problem(500, 'internal'); } });
  a.type('#bk-keep_count', '30');
  await a.save();
  await until(() => a.toasts().includes('req_TEST'), 'the toast');
  assert.equal(a.$('#bk-keep_count').value, '30');
});

test('FR_BACKUP_10 U8a_6 restoring is one link, with the key the newest backup needs', async (t) => {
  const a = await open(t);
  const links = a.all('#view a[href*="restore.md"]');
  assert.equal(links.length, 1);
  assert.equal(links[0].getAttribute('href'), 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/restore.md');
  assert.equal(links[0].getAttribute('rel'), 'noopener noreferrer');
  assert.match(a.app.view(), /recovery key.*00112233aabbccdd/s);
});

test('FR_UI_02 U8a_7 a viewer gets an explanation and no request for backups', async (t) => {
  const a = await open(t, { role: 'viewer' });
  await until(() => a.app.view().includes('Only an admin can see backups'), 'the explanation');
  await new Promise((resolve) => setTimeout(resolve, 600));
  assert.equal(a.$('#side .nav-i[data-arg=backups]'), null);
  assert.equal(a.$('[data-act=bkrun]'), null);
  assert.equal(a.hub.calls.filter((c) => c.key.includes('/backups')).length, 0);
  await a.press('[data-act=cmdk]');
  assert.doesNotMatch(a.text('#cmdk-list'), /Back up now|Go to Backups/);
});

test('FR_UI_06 FR_UI_07 U8a_7 an admin reaches Backups from the sidebar, the phone menu, Settings and the palette', async (t) => {
  const a = await open(t, {}, '#/overview');
  await a.press('#side .nav-i[data-arg=backups]');
  await until(() => a.$('.bk-state'), 'from the sidebar');
  assert.equal(a.app.window.location.hash, LIST);
  assert.match(a.text('#top .crumb'), /Settings ?\/ ?Backups/);
  await a.press('#top .crumb [data-act=nav]');
  await until(() => a.text('.set-head h1') === 'Account', 'back to Settings');
  await a.press('#view .set-nav [data-arg=backups]');
  await until(() => a.$('.bk-state'), 'from Settings');
  await a.app.go('#/overview');
  await a.press('#mnav [data-act=mmore]');
  await a.press('[data-ms-nav=backups]');
  await until(() => a.$('.bk-state'), 'from the phone menu');
  assert.equal(a.$('#mnav [data-act=mmore]').getAttribute('aria-current'), 'page');
  await a.app.go('#/overview');
  await a.press('[data-act=cmdk]');
  const item = () => a.all('#cmdk-list .cmdk-r').find((r) => r.textContent.includes('Back up now'));
  await until(item, 'the action');
  item().click();
  await until(() => calls(a.hub, 'POST /api/v1/backups').length === 1 && a.app.window.location.hash === LIST, 'started');
});

test('FR_ALERT_13 U8a_8 the stale banner and the rule lead to this screen', async (t) => {
  const backup = rule('backup', { name: 'Backup stale', kind: 'backup_stale', preset_key: 'backup_stale', is_system: true, scope: { type: 'hub', id: null }, params: { max_age_hours: 36 }, runbook: '- Open Settings, then Backups, and read the last error' });
  const a = await open(t, { stale: true, runs: [run('1', { started_at: at(-72 * HOUR), finished_at: at(-72 * HOUR) })], setup: (hub) => { hub.rules = [backup]; } }, '#/alerts/rul_backup');
  await until(() => a.text('.udet h2') === 'Backup stale', 'the rule');
  assert.equal(a.$('.udet a[href="#/settings/backups"]').textContent.trim(), 'Open Backups');
  await until(() => a.$('#sysbar a[href="#/settings/backups"]'), 'the banner link');
  assert.match(a.text('#sysbar'), /Backups are stale\..*Open Backups/);
});

test('FR_UI_03 U8a_9 nothing on this screen writes while the connection is down', async (t) => {
  const a = await open(t);
  a.app.run("setDataState('offline')");
  await a.app.settle();
  for (const selector of ['[data-act=bkrun]', '[data-act=bkverify]', '#bk-save']) assert.equal(a.$(selector).getAttribute('aria-disabled'), 'true', selector);
  a.type('#bk-keep_count', '30');
  await a.save();
  assert.equal(a.hub.calls.filter((c) => !c.key.startsWith('GET')).length, 0);
});

test('FR_UI_04 U8a_10 a list that cannot be read says why and tries again', async (t) => {
  const hub = backupHub();
  hub.routes['GET /api/v1/backups'] = () => problem(500, 'internal');
  const app = await release(t, hub, { url: `http://hub.test/${LIST}` });
  await until(() => app.view().includes('req_TEST'), 'the error');
  assert.match(app.view(), /Trying again/);
  hub.routes['GET /api/v1/backups'] = () => json({ items: hub.runs, next_cursor: null });
  await until(() => app.document.querySelector('.bk-state'), 'recovered', 9000);
});

test('FR_UI_13 U8a_12 reading the page again builds nothing when nothing changed', async (t) => {
  const a = await open(t);
  const before = ['[data-act=bkrun]', '.bk-row', '#bk-keep_count', '#side .nav-i[data-arg=backups]'].map((s) => a.$(s));
  a.$('[data-act=bkverify]').focus();
  const focused = a.app.document.activeElement;
  let focuses = 0;
  a.app.document.addEventListener('focusin', () => focuses++);
  await reread(a);
  await reread(a);
  assert.deepEqual(['[data-act=bkrun]', '.bk-row', '#bk-keep_count', '#side .nav-i[data-arg=backups]'].map((s, i) => a.$(s) === before[i]), [true, true, true, true]);
  assert.equal(a.app.document.activeElement, focused);
  assert.equal(focuses, 0);
  a.hub.runs.unshift(run('2', { started_at: at(-HOUR), finished_at: at(-HOUR) }));
  await reread(a);
  assert.equal(a.all('.bk-row').length, 2);
  assert.equal(a.$('#bk-keep_count'), before[2], 'the form is not rebuilt for a new archive');
});

test('FR_BACKUP_01 U8a_12 what is being typed survives a read, also one that changes another field', async (t) => {
  const a = await open(t);
  const field = a.$('#bk-keep_count');
  assert.deepEqual([field.type, field.inputMode || field.getAttribute('inputmode')], ['text', 'numeric']);
  field.focus();
  a.type('#bk-keep_count', '3');
  await reread(a);
  assert.equal(a.$('#bk-keep_count'), field, 'the same element, with its caret');
  field.setSelectionRange(1, 1);
  a.hub.backup.schedule_time = '04:00';
  a.changed();
  await until(() => a.$('#bk-schedule_time').value === '04:00', 'what another admin saved');
  assert.equal(a.$('#bk-keep_count').value, '3');
  assert.equal(a.app.document.activeElement, a.$('#bk-keep_count'));
  assert.equal(a.$('#bk-keep_count').selectionStart, 1);
  a.type('#bk-keep_count', '03');
  await a.save();
  await until(() => a.text('#bk-keep_count-err') === 'Enter a number from 1 to 90.', 'a leading zero is not a number here');
  assert.equal(calls(a.hub, 'PATCH /api/v1/backups/settings').length, 0);
});

test('FR_BACKUP_01 U8a_13 after the folder moved, nothing says the old archives are in the new one', async (t) => {
  const a = await open(t);
  assert.match(a.text('#bk-form'), /Archives already made stay in the old folder\./);
  a.type('#bk-local_dir', '/mnt/usb');
  await a.save();
  await until(() => a.toasts().includes('Saved. Press Back up now to put a backup there.'), 'what to do next');
  assert.doesNotMatch(a.said(), /Kept in/);
  assert.match(a.said(), /New backups go to the folder \/mnt\/usb\./);
});

test('FR_BACKUP_09 U8a_14 a backup dated in the future, from a clock that ran ahead, does not hide what happened since', async (t) => {
  const ahead = (id) => run(id, { started_at: at(400 * 24 * HOUR), finished_at: at(400 * 24 * HOUR) });
  const a = await open(t, { stale: true, runs: [ahead('3'), failed('2', 'disk_full')] });
  assert.match(a.said(), /Last backup failed: the disk is full\..*The earlier ones are dated in the future\./);
  a.hub.runs = [ahead('3')];
  a.changed();
  await until(() => /Every backup is dated in the future\..*Check the clock of the hub machine/.test(a.said()) && a.$('.bk-state .si.warn'), a.said);
  a.hub.runs = [run('4', { started_at: at(HOUR / 2), finished_at: at(HOUR / 2) })];
  a.changed();
  await until(() => /Last backup finished/.test(a.said()), 'under an hour ahead is the hub and this browser disagreeing');
});

test('FR_BACKUP_03 U8a_15 a backup that has run for over an hour is a warning with a step', async (t) => {
  const stuck = run('2', { status: 'running', started_at: at(-72 * HOUR), finished_at: null, downloadable: false });
  const a = await open(t, { runs: [stuck, run('1', { started_at: at(-96 * HOUR), finished_at: at(-96 * HOUR) })] });
  assert.match(a.said(), /A backup started on .* and has not finished\..*disk or network share of the backup folder.*restart the hub\..*The last good one finished on/);
  assert.ok(a.$('.bk-state .si.warn'));
  a.hub.runs[0].started_at = at(-HOUR / 2);
  a.changed();
  await until(() => /Backing up now\./.test(a.said()), 'half an hour is still running');
});

test('FR_BACKUP_06 U8a_16 Back up now from the palette is not swallowed by a run seen on an earlier visit', async (t) => {
  const a = await open(t);
  await a.press('[data-act=bkrun]');
  await until(() => a.$('[data-act=bkrun]').getAttribute('aria-busy') === 'true', 'running');
  await a.app.go('#/overview');
  Object.assign(a.hub.runs[0], { status: 'ok', size_bytes: 1, finished_at: at(), downloadable: true });
  a.app.run('ACT.bkrun()');
  await until(() => calls(a.hub, 'POST /api/v1/backups').length === 2, 'asked again');
});

test('FR_BACKUP_01 U8a_17 what is typed while a save runs is not lost with it', async (t) => {
  const a = await open(t);
  let answer;
  a.hub.routes['PATCH /api/v1/backups/settings'] = () => new Promise((resolve) => { answer = () => resolve(json(Object.assign(a.hub.backup, { keep_count: 3 }))); });
  a.type('#bk-keep_count', '3');
  await a.save();
  a.type('#bk-local_dir', '/mnt/usb');
  answer();
  await until(() => a.toasts().includes('Saved'), 'saved');
  assert.equal(a.$('#bk-local_dir').value, '/mnt/usb');
  assert.equal(a.$('#bk-keep_count').value, '3');
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), null);
  assert.equal(a.$('#bk-save').disabled, false);
});

test('FR_BACKUP_06 U8a_18 a download is saved under the name of the archive, and a refused one says why', async (t) => {
  const a = await open(t, { runs: [run('1', { started_at: '2026-12-26T03:00:05Z', finished_at: '2026-12-26T03:00:06Z' })] });
  const saved = [], asked = () => calls(a.hub, 'GET /api/v1/backups/bkp_1/download').length;
  Object.assign(a.app.window.URL, { createObjectURL: () => 'blob:x', revokeObjectURL: () => {} });
  a.app.window.HTMLAnchorElement.prototype.click = function () { saved.push([this.getAttribute('href'), this.download]); };
  let answer;
  a.hub.routes['GET /api/v1/backups/bkp_1/download'] = () => new Promise((resolve) => { answer = () => resolve(new Response('gz', { headers: { 'Content-Disposition': 'attachment; filename="backup-20261226T030005Z-0badc0de-2.tar.gz"' } })); });
  await a.press('[data-act=bkget]');
  assert.equal(a.$('[data-act=bkget]').getAttribute('aria-busy'), 'true');
  await a.press('[data-act=bkget]');
  assert.equal(asked(), 1, 'one download at a time');
  answer();
  await until(() => saved.length, 'the file');
  assert.deepEqual(saved, [['blob:x', 'backup-20261226T030005Z-0badc0de-2.tar.gz']]);
  await until(() => a.$('[data-act=bkget]').getAttribute('aria-busy') === null, 'idle again');
  a.hub.routes['GET /api/v1/backups/bkp_1/download'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '700' });
  await a.press('[data-act=bkget]');
  await until(() => a.toasts().includes('Try again in 12 min.'), 'the reason');
  assert.equal(saved.length, 1);
});

const ARCHIVE = 'backup-20261226T030005Z-0badc0de-2.tar.gz';
async function openOnPhone(t, share) {
  const a = await open(t, { runs: [run('2'), run('1')] });
  a.app.window.File = File;
  const links = [];
  a.app.window.HTMLAnchorElement.prototype.click = function () { links.push(this.href); };
  for (const id of ['1', '2']) a.hub.routes[`GET /api/v1/backups/bkp_${id}/download`] = () => new Response(`gz${id}`, { headers: { 'Content-Type': 'application/gzip', 'Content-Disposition': `attachment; filename="${ARCHIVE}"` } });
  onIosHomeScreen(a.app, share);
  a.changed();
  return { ...a, links, asked: () => a.hub.calls.filter((c) => c.key.endsWith('/download')).length, button: (id) => a.$(`.bk-row[data-id=bkp_${id}] [data-act=bkget]`), idle: (id) => until(() => a.$(`.bk-row[data-id=bkp_${id}] [data-act=bkget]`)?.getAttribute('aria-busy') === null, 'idle again') };
}
const refusal = (name) => Object.assign(new Error(name), { name });

test('FR_BACKUP_06 ARY122_1 the iPhone Home Screen app hands the archive to the Share sheet and follows no link', async (t) => {
  const shared = [];
  const a = await openOnPhone(t, async (data) => { shared.push(data); });
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
  await until(() => shared.length, 'the Share sheet');
  await a.idle('1');
  assert.deepEqual(Object.keys(shared[0]), ['files'], 'a title or text would be saved as a second file');
  const [file] = shared[0].files;
  assert.deepEqual([file.name, file.type, await file.text()], [ARCHIVE, 'application/gzip', 'gz1']);
  assert.deepEqual(a.links, []);
  assert.equal(a.button('1').textContent, 'Download');
  assert.equal(a.toasts(), '');
});

test('FR_BACKUP_06 ARY122_2 an archive that took longer than the tap lasts is saved by a second tap without a second download', async (t) => {
  const shared = [];
  const a = await openOnPhone(t, async ({ files }) => { shared.push(files[0].name); if (shared.length === 1) throw refusal('NotAllowedError'); });
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
  await until(() => a.button('1').textContent === 'Save file', 'the second tap');
  assert.match(a.button('1').getAttribute('aria-label'), /^Save file/);
  assert.equal(a.button('2').textContent, 'Download');
  assert.match(a.toasts(), /The backup is ready\. Press Save file\./);
  await a.press('.bk-row[data-id=bkp_2] [data-act=bkget]');
  await until(() => shared.length === 2, 'the other archive');
  await a.idle('2');
  assert.equal(a.button('1').textContent, 'Save file');
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
  await until(() => a.button('1').textContent === 'Download', 'saved');
  assert.deepEqual([shared, a.asked(), a.links], [[ARCHIVE, ARCHIVE, ARCHIVE], 2, []]);
});

test('FR_BACKUP_06 ARY122_3 closing the Share sheet says nothing and costs no second download, and a phone that refuses again is sent to Safari', async (t) => {
  let why = 'AbortError';
  const a = await openOnPhone(t, async () => { if (why) throw refusal(why); });
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
  await until(() => a.button('1').textContent === 'Save file', 'the archive is kept');
  await a.idle('1');
  assert.equal(a.toasts(), '');
  why = 'NotAllowedError';
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
  await until(() => /open hostwatch in Safari/i.test(a.toasts()), 'the way out');
  await a.idle('1');
  why = '';
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
  await until(() => a.button('1').textContent === 'Download', 'saved');
  assert.deepEqual([a.asked(), a.links], [1, []]);
});

test('FR_BACKUP_06 ARY122_4 an archive waiting for its second tap is dropped when the page closes or the person signs out', async (t) => {
  const a = await openOnPhone(t, async () => { throw refusal('NotAllowedError'); });
  const wait = async () => {
    await a.press('.bk-row[data-id=bkp_1] [data-act=bkget]');
    await until(() => a.button('1').textContent === 'Save file', 'the second tap');
    assert.equal(a.app.run('BK.ready.id'), 'bkp_1');
  };
  await wait();
  await a.app.go('#/settings');
  assert.equal(a.app.run('BK.ready'), null);
  await a.app.go(LIST);
  await until(() => a.button('1'), 'the page again');
  await wait();
  await a.app.run('STORE.logout()');
  await until(() => a.app.run('BK.ready') === null, 'dropped');
});

test('FR_BACKUP_06 ARY122_5 without HTTPS the iPhone Home Screen app names Safari and offers no download, a browser keeps its button', async (t) => {
  const a = await openOnPhone(t, undefined);
  await until(() => !a.button('1'), 'no button');
  assert.match(a.text('#bk-archives'), /To download one, open hostwatch in Safari/);
  assert.ok(a.$('.bk-row[data-id=bkp_1] [data-act=bkverify]'));
  const b = await open(t, { runs: [run('1')] });
  assert.ok(b.$('[data-act=bkget]'));
  assert.doesNotMatch(b.text('#bk-archives'), /Safari/);
});

test('FR_ALERT_13 U8a_19 the page does not repeat itself in a banner, other pages keep it and lead here', async (t) => {
  const a = await open(t, { stale: true, runs: [failed('1', 'disk_full')] });
  await until(() => a.said().includes('the disk is full'), 'the page');
  assert.equal(a.text('#sysbar'), '');
  await a.app.go('#/settings');
  const bars = () => a.all('#sysbar .sys');
  assert.deepEqual(bars().map((bar) => [bar.querySelector('b').textContent, bar.querySelector('a[href="#/settings/backups"]')?.textContent]), [['Backups are stale.', 'Open Backups']]);
  await a.app.go(LIST);
  assert.equal(a.text('#sysbar'), '');
});

test('FR_BACKUP_09 U8a_20 the last good one is one that can still be used', async (t) => {
  const older = (more) => run('1', { started_at: at(-50 * HOUR), finished_at: at(-50 * HOUR), ...more });
  const a = await open(t, { runs: [failed('2', 'disk_full'), older({ error: 'verify_failed' })] });
  assert.match(a.said(), /No earlier backup on this hub can be used now\./);
  a.hub.runs = [failed('2', 'disk_full'), run('1', { downloadable: false }), older()];
  a.changed();
  await until(() => /The last good one finished on /.test(a.said()), a.said);
  a.hub.runs = [run('3', { downloadable: false }), older()];
  a.changed();
  await until(() => /newest backup is missing\..*The last good one finished on /.test(a.said()), a.said);
});

test('FR_BACKUP_09 U8a_21 nights of the same failure are one row, so the good archives stay in sight', async (t) => {
  const nights = Array.from({ length: 12 }, (_, i) => failed(`f${i}`, 'disk_full', { started_at: at(-(i + 1) * HOUR) }));
  const a = await open(t, { runs: [...nights, failed('other', 'interrupted', { started_at: at(-20 * HOUR) }), run('1', { started_at: at(-30 * HOUR), finished_at: at(-30 * HOUR) })] });
  assert.deepEqual(a.all('.bk-row').map((r) => r.dataset.id), ['bkp_f0', 'bkp_other', 'bkp_1']);
  assert.match(a.row('f0'), /Failed 12 times in a row: the disk is full/);
  assert.match(a.row('other'), /Failed: the hub stopped/);
  a.hub.runs = [failed('new', 'disk_full', { started_at: at(-HOUR) }), run('gone', { downloadable: false, local_deleted_at: at(), started_at: at(-30 * HOUR) }), failed('old', 'disk_full', { started_at: at(-60 * HOUR) })];
  a.changed();
  await until(() => a.$('.bk-row[data-id=bkp_new]'), 'the new list');
  assert.deepEqual(a.all('.bk-row').map((r) => r.dataset.id), ['bkp_new', 'bkp_old'], 'a removed success between them ends the row of failures');
  assert.doesNotMatch(a.row('new'), /times in a row/);
});

test('FR_BACKUP_01 U8a_22 the guide named in a step or a refusal is a link, and a folder name cannot turn the sentence around', async (t) => {
  const message = 'The hub cannot write to this folder. See “Backups on another disk” in docs/deploy/hub.md.';
  const guide = 'https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#backups-on-another-disk';
  const a = await open(t, { runs: [failed('1', 'folder_not_writable')], settings: { local_dir: '/mnt/\u202eabc' }, setup: (hub) => { hub.routes['PATCH /api/v1/backups/settings'] = () => problem(422, 'validation_failed', { errors: [{ field: 'local_dir', code: 'invalid_format', message }] }); } });
  assert.equal(a.$('.bk-state a').getAttribute('href'), guide);
  assert.equal(a.$('.bk-state a').getAttribute('rel'), 'noopener noreferrer');
  assert.equal(a.$('.bk-state bdi').textContent, '/mnt/\u202eabc');
  a.type('#bk-local_dir', '/x');
  await a.save();
  await until(() => a.text('#bk-local_dir-err') === message, 'the whole message');
  assert.equal(a.$('#bk-local_dir-err a').getAttribute('href'), guide);
});

test('FR_UI_09 U8a_24 focus stays where the work was after Save and after Show all', async (t) => {
  const a = await open(t, { runs: Array.from({ length: 14 }, (_, i) => run(`r${i}`, { started_at: at(-(i + 2) * HOUR) })) });
  const focused = () => a.app.document.activeElement;
  assert.deepEqual([a.$('#bk-save').disabled, a.$('#bk-save').getAttribute('aria-disabled')], [false, 'true']);
  a.$('#bk-save').click();
  await a.app.settle();
  assert.equal(calls(a.hub, 'PATCH /api/v1/backups/settings').length, 0);
  a.type('#bk-keep_count', '30');
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), null);
  a.$('#bk-save').focus();
  a.$('#bk-save').click();
  await until(() => a.toasts().includes('Saved'), 'saved');
  await a.app.settle();
  assert.equal(focused(), a.$('#bk-save'));
  assert.deepEqual([a.$('#bk-save').disabled, a.$('#bk-save').getAttribute('aria-disabled')], [false, 'true']);
  a.$('[data-act=bkall]').focus();
  a.$('[data-act=bkall]').click();
  assert.equal(focused().dataset.id, 'bkp_r10');
  await reread(a);
  assert.equal(focused().dataset.id, 'bkp_r10');
});

test('FR_UI_09 U8a_25 a backup that finishes and a Verify that does not pass are said aloud', async (t) => {
  const a = await open(t);
  const spoken = () => a.all('#toasts .t-msg').map((e) => e.textContent);
  assert.equal(a.$('#toasts').getAttribute('aria-live'), 'polite');
  assert.deepEqual(spoken(), [], 'history is not news');
  await a.press('[data-act=bkrun]');
  Object.assign(a.hub.runs[0], { status: 'ok', size_bytes: 1, finished_at: at(), downloadable: true });
  await until(() => spoken().includes('Backup finished'), 'done');
  await reread(a);
  assert.equal(spoken().filter((s) => s === 'Backup finished').length, 1);
  a.hub.runs.unshift(run('s', { status: 'running', started_at: at(), finished_at: null, downloadable: false }));
  a.changed();
  await until(() => a.$('[data-act=bkrun]').getAttribute('aria-busy') === 'true', 'one started elsewhere');
  Object.assign(a.hub.runs[0], { status: 'failed', error: 'disk_full', finished_at: at() });
  await until(() => spoken().includes('Backup failed: the disk is full'), 'failed', 6000);
  a.hub.routes['POST /api/v1/backups/bkp_1/verify'] = () => json({ backup_id: 'bkp_1', verified_at: at(), ok: false, integrity_check: 'not checked: the archive is damaged or cut short; this backup cannot be used' });
  await a.press('.bk-row[data-id=bkp_1] [data-act=bkverify]');
  await until(() => spoken().includes('The archive is damaged or cut short; this backup cannot be used'), 'a verdict that does not contradict itself');
});

test('FR_UI_09 U8a_25 a backup that was done before the answer came is still announced', async (t) => {
  const a = await open(t, { setup: (hub) => {
    hub.routes['POST /api/v1/backups'] = () => {
      const made = run('quick', { trigger: 'manual', started_at: at() });
      hub.runs.unshift(made);
      return json({ ...made, status: 'running', finished_at: null, downloadable: false }, 202);
    };
  } });
  await a.press('[data-act=bkrun]');
  await until(() => a.toasts().includes('Backup finished'), 'done');
});

test('FR_UI_03 U8a_26 Save shows that it is working, at one width', async (t) => {
  const a = await open(t);
  let answer;
  a.hub.routes['PATCH /api/v1/backups/settings'] = () => new Promise((resolve) => { answer = () => resolve(json(Object.assign(a.hub.backup, { keep_count: 3 }))); });
  const shown = () => a.all('#bk-save span').filter((s) => s.getAttribute('aria-hidden') === 'false').map((s) => s.textContent);
  assert.deepEqual([shown(), a.$('#bk-save').getAttribute('aria-busy')], [['Save'], 'false']);
  a.type('#bk-keep_count', '3');
  await a.save();
  assert.deepEqual([shown(), a.$('#bk-save').getAttribute('aria-busy'), a.$('#bk-save').getAttribute('aria-disabled')], [['Saving…'], 'true', 'true']);
  a.type('#bk-schedule_time', '04:30');
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), 'true', 'typing while it saves must not offer a second Save');
  answer();
  await until(() => a.toasts().includes('Saved'), 'saved');
  await a.app.settle();
  assert.deepEqual(shown(), ['Save']);
  assert.equal(a.$('#bk-save').getAttribute('aria-disabled'), null, 'what was typed meanwhile can be saved now');
});

test('FR_BACKUP_04 U8a_27 the number to keep says what is really kept, and what a lower one removes', async (t) => {
  const a = await open(t);
  assert.match(a.text('#bk-form'), /Backups to keep.*That many nightly backups are kept, and as many made by hand or before an upgrade\. A lower number removes the oldest at the next backup\./);
});

test('FR_BACKUP_09 U8a_28 a bad verdict looks the same before and after a reload, and one from an earlier visit is gone', async (t) => {
  let answer = { ok: false, integrity_check: 'failed; this backup cannot be used' };
  const a = await open(t, { setup: (hub) => {
    hub.routes['POST /api/v1/backups/bkp_1/verify'] = () => {
      if (answer.integrity_check.startsWith('failed')) hub.runs[0].error = 'verify_failed';
      return json({ backup_id: 'bkp_1', verified_at: at(), ...answer });
    };
  } });
  await a.press('[data-act=bkverify]');
  await until(() => /Cannot be used: it failed Verify/.test(a.row('1')), 'the same words as after a reload');
  assert.ok(a.$('.bk-row .si.crit'));
  answer = { ok: false, integrity_check: 'not checked: the archive could not be read' };
  a.hub.runs[0].error = null;
  await a.press('[data-act=bkverify]');
  await until(() => /Not checked: the archive could not be read/.test(a.row('1')), 'the reason');
  await a.app.go('#/overview');
  await a.app.go(LIST);
  await until(() => a.$('.bk-row'), 'the list again');
  assert.doesNotMatch(a.row('1'), /Not checked/);
});

test('FR_BACKUP_09 U8a_28 a verdict that arrives after the page was left is not kept for the next visit', async (t) => {
  let answer;
  const a = await open(t, { setup: (hub) => { hub.routes['POST /api/v1/backups/bkp_1/verify'] = () => new Promise((resolve) => { answer = () => resolve(json({ backup_id: 'bkp_1', verified_at: at(), ok: false, integrity_check: 'not checked: the archive could not be read' })); }); } });
  await a.press('[data-act=bkverify]');
  await a.app.go('#/overview');
  answer();
  await until(() => a.toasts().includes('Not checked'), 'still said');
  await a.app.go(LIST);
  await until(() => a.$('.bk-row'), 'the list again');
  await a.app.settle();
  assert.doesNotMatch(a.row('1'), /Not checked/);
});

for (const role of ['admin', 'viewer']) {
  test(`FR_ALERT_13 U8a_29 the Backup stale incident leads an admin to this screen (${role})`, async (t) => {
    const stale = incident('stale', { rule: { id: 'rul_backup', name: 'Backup stale', kind: 'backup_stale' }, host: null, subject_type: 'hub', title: 'Backups are stale', metric_key: null, metric_label: null, threshold: null, observed_value: null });
    const other = incident('disk');
    const a = await open(t, { role, setup: (hub) => { withIncidents(hub, [stale, other]); hub.details[stale.id] = { runbook: '- Open Settings, then Backups, and read the last error', checked_steps: [] }; } }, '#/incidents/inc_stale');
    await until(() => a.text('.story h1') === 'Backups are stale', 'the story');
    const link = () => a.$('.story .block [data-act=nav][data-arg=backups]');
    if (role === 'viewer') return assert.equal(link(), null);
    assert.equal(link().textContent.trim(), 'Open Backups');
    await a.app.go('#/incidents/inc_disk');
    await until(() => a.text('.story h1') === 'disk title', 'another story');
    assert.equal(link(), null);
    await a.app.go('#/incidents/inc_stale');
    await until(() => link(), 'back');
    await a.press('.story .block [data-act=nav][data-arg=backups]');
    await until(() => a.$('.bk-state'), 'the screen');
    assert.equal(a.app.window.location.hash, LIST);
  });
}

test('FR_BACKUP_06 U8a_30 a Back up now that the hub refuses leaves the button ready again', async (t) => {
  const a = await open(t, { setup: (hub) => { hub.routes['POST /api/v1/backups'] = () => problem(500, 'internal'); } });
  await a.press('[data-act=bkrun]');
  await until(() => a.toasts().includes('req_TEST'), 'the toast');
  assert.equal(a.$('[data-act=bkrun]').getAttribute('aria-busy'), 'false');
  assert.match(a.said(), /Last backup finished/);
});

test('FR_BACKUP_01 U8a_30 the refused field takes the focus, and one press is one request', async (t) => {
  let save, verify;
  const a = await open(t, { setup: (hub) => {
    hub.routes['PATCH /api/v1/backups/settings'] = () => new Promise((resolve) => { save = () => resolve(problem(422, 'validation_failed', { errors: [{ field: 'local_dir', code: 'invalid_format', message: 'No.' }] })); });
    hub.routes['POST /api/v1/backups/bkp_1/verify'] = () => new Promise((resolve) => { verify = () => resolve(json({ backup_id: 'bkp_1', ok: true, verified_at: at() })); });
  } });
  a.type('#bk-local_dir', '/x');
  await a.save();
  await a.save();
  save();
  await until(() => a.text('#bk-local_dir-err') === 'No.', 'the refusal');
  assert.equal(a.app.document.activeElement, a.$('#bk-local_dir'));
  assert.equal(calls(a.hub, 'PATCH /api/v1/backups/settings').length, 1);
  a.app.run('window.asked = []; const ask = STORE.request; STORE.request = (...all) => { asked.push(all); return ask(...all); };');
  await a.press('[data-act=bkverify]');
  await a.press('[data-act=bkverify]');
  verify();
  await until(() => a.toasts().includes('can be restored'), 'verified');
  assert.equal(calls(a.hub, 'POST /api/v1/backups/bkp_1/verify').length, 1);
  assert.equal(a.app.window.asked.find((all) => all[1].endsWith('/verify'))[4], 600000, 'a large archive takes longer than an ordinary request may');
});

test('FR_BACKUP_10 U8a_30 the key named for restoring is the one of the newest backup that worked, and the limit is the one set', async (t) => {
  const a = await open(t, { runs: [failed('2', 'disk_full', { master_key_id: 'ffffffffffffffff' }), run('1')] });
  assert.match(a.text('#bk-restore'), /00112233aabbccdd/);
  assert.doesNotMatch(a.text('#bk-restore'), /ffff/);
  const old = (hours) => run('1', { started_at: at(-hours * HOUR), finished_at: at(-hours * HOUR) });
  Object.assign(a.hub, { runs: [old(48)] });
  a.hub.backup.stale_after_hours = 72;
  a.changed();
  await until(() => /Last backup finished on /.test(a.said()), a.said);
  assert.equal(a.$('.bk-state .si.warn'), null);
  a.hub.runs = [old(12)];
  a.hub.backup.stale_after_hours = 6;
  a.changed();
  await until(() => /No backup for more than 6 hours\./.test(a.said()), a.said);
});

test('FR_BACKUP_09 U8a_30 days, years, sizes and folders are named as they are', async (t) => {
  const noonUtc = (daysAgo) => { const d = new Date(Date.now() - daysAgo * 24 * HOUR); d.setUTCHours(3, 0, 0, 0); return d.toISOString(); };
  const on = (id, started_at, more) => run(id, { started_at, finished_at: started_at, ...more });
  const a = await open(t, { settings: { local_dir: '../elsewhere', stale_after_hours: 720 }, runs: [on('two', noonUtc(2), { size_bytes: 1.5 * 2 ** 30 }), on('old', '2025-03-01T03:00:00Z')] });
  assert.doesNotMatch(a.row('two'), /Yesterday|Today/);
  assert.match(a.row('two'), /1\.5 GB/);
  assert.match(a.row('old'), /1 Mar 2025 /);
  assert.doesNotMatch(a.said(), /inside the hub’s data folder|same disk as the hub/);
});

test('FR_BACKUP_09 U8a_30 ten archives need no Show all, and signing out forgets the list', async (t) => {
  const a = await open(t, { runs: Array.from({ length: 10 }, (_, i) => run(`r${i}`, { started_at: at(-(i + 2) * HOUR) })) });
  assert.equal(a.all('.bk-row').length, 10);
  assert.equal(a.$('[data-act=bkall]'), null);
  a.hub.signedIn = false;
  await a.app.run('STORE.logout()');
  await until(() => a.app.run('STORE.state.phase') === 'signedOut', 'signed out');
  await until(() => a.app.run('BK.data') === null, 'nothing kept');
});

test('FR_UI_02 U8a_30 a viewer sees the Backup stale rule without a way to a screen that refuses', async (t) => {
  const backup = rule('backup', { name: 'Backup stale', kind: 'backup_stale', preset_key: 'backup_stale', is_system: true, scope: { type: 'hub', id: null }, params: { max_age_hours: 36 } });
  const a = await open(t, { role: 'viewer', setup: (hub) => { hub.rules = [backup]; } }, '#/alerts/rul_backup');
  await until(() => a.text('.udet h2') === 'Backup stale', 'the rule');
  assert.equal(a.$('.udet a[href="#/settings/backups"]'), null);
});

test('FR_UI_03 U8a_31 what is built again while the connection is down stays read-only', async (t) => {
  const a = await open(t);
  a.app.run("setDataState('offline')");
  a.app.run("BK.data.runs.unshift({ ...BK.data.runs[0], id: 'bkp_more' }); patchBackups();");
  assert.ok(a.$('.bk-row[data-id=bkp_more]'));
  assert.deepEqual(a.all('[data-act=bkverify], [data-act=bkrun]').map((b) => b.getAttribute('aria-disabled')), ['true', 'true', 'true']);
});

test('FR_UI_09 U8a_32 a run seen on an earlier visit is not announced again on the way back', async (t) => {
  const a = await open(t);
  const make = a.hub.routes['POST /api/v1/backups'];
  await a.press('[data-act=bkrun]');
  await until(() => a.$('[data-act=bkrun]').getAttribute('aria-busy') === 'true', 'running');
  await reread(a);
  await a.app.go('#/overview');
  Object.assign(a.hub.runs[0], { status: 'ok', size_bytes: 1, finished_at: at(), downloadable: true });
  a.hub.routes['POST /api/v1/backups'] = async () => { await pause(300); return make(); };
  a.app.run("go('#/settings/backups'); ACT.bkrun();");
  await until(() => calls(a.hub, 'POST /api/v1/backups').length === 2 && a.hub.runs[0].status === 'running' && a.$('.bk-state'), 'asked again');
  await pause(500);
  Object.assign(a.hub.runs[0], { status: 'ok', size_bytes: 1, finished_at: at(), downloadable: true });
  await until(() => a.toasts().includes('Backup finished'), 'done', 6000);
  await reread(a);
  assert.equal(a.all('.toast .t-msg').filter((e) => e.textContent === 'Backup finished').length, 1);
});
