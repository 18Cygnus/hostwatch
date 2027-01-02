const ARCHIVES_SHOWN = 10;
const ARCHIVE_WAIT_MS = 600000;
const CLOCK_SLACK_MS = 3600000;
const BACKUP_STUCK_MS = 3600000;
const MADE = {scheduled: ['Scheduled', 'on schedule'], manual: ['Manual', 'by hand'], pre_upgrade: ['Before upgrade', 'before an upgrade']};
const BACKUP_FAILURES = {
  folder_missing: ['the backup folder is missing', 'Connect its disk, restart the hub, then press Back up now.'],
  folder_not_writable: ['the hub cannot write to the folder', 'Check the folder’s permissions, then press Back up now. With systemd the hub must also be allowed to write there: see “Backups on another disk” in docs/deploy/hub.md.'],
  disk_full: ['the disk is full', 'Free some space, then press Back up now.'],
  integrity_check_failed: ['the hub’s database is damaged', 'Keep a copy of the hub’s data folder and restore your newest good backup.'],
  database_too_large: ['the database is over 2 GB', 'That is more than a restore accepts: see the hub log.'],
  interrupted: ['the hub stopped while it was running', 'Press Back up now.'],
};
const S3_KEYS = 'See “Switch S3 on again, or send a new key” in docs/deploy/s3.md.';
const S3_SETUP = 'See “Tell the hub” in docs/deploy/s3.md.';
const S3_NO_ANSWER = ['the storage did not answer', `Check that the storage machine is on and that its address is right. ${S3_SETUP}`];
const S3_DAMAGED = ['the newest backup on the hub is damaged', 'Look at the hub’s disk, then press Back up now to make a new one.'];
const S3_FAILURES = {
  access_denied: ['the storage refused the key', `Check the key ID, the secret, what the key may do and the bucket name. ${S3_KEYS}`],
  archive_damaged: S3_DAMAGED,
  archive_unreadable: ['the hub could not read the backup file', 'Check the hub’s disk and who owns the file.'],
  bad_endpoint: ['the storage address cannot be used', `It must be http:// or https:// and a host, with no path. ${S3_SETUP}`],
  bad_response: ['the storage sent an answer the hub cannot read', 'Check that the address belongs to an S3 service.'],
  blocked_target: ['the hub does not connect to that address', `Storage on your own network needs private addresses allowed. The hub always refuses its own loopback address. ${S3_SETUP}`],
  bucket_not_found: ['the storage has no bucket of that name', `Check the bucket name, or create the bucket on the storage. ${S3_SETUP}`],
  clock_skew: ['the clock of the hub or of the storage is wrong', 'Set both clocks to the right time.'],
  connect_failed: S3_NO_ANSWER,
  delete_denied: ['the storage does not let this key delete', 'Let the key delete in this bucket.'],
  dns_failed: ['the name of the storage was not found', `Check the address, and that the hub machine can look the name up. ${S3_SETUP}`],
  failed: ['it did not go through', 'Read the hub log.'],
  folder_missing: ['the backup folder of the hub does not answer', 'Connect its disk or network share again.'],
  http_3xx: ['the storage address redirects elsewhere', `Use the address the storage itself answers on. ${S3_SETUP}`],
  http_4xx: ['the storage refused the request', `Check the address, whether it starts with http:// or https:// as the storage expects, the bucket and the region, then read the log of the storage. ${S3_SETUP}`],
  http_5xx: ['the storage had an error', 'Read the log of the storage and check its disk.'],
  incomplete: ['the transfer was cut off', 'Check the network between the hub and the storage.'],
  interrupted: ['the copy was stopped before it finished', 'If this stays, read the hub log.'],
  not_stored: ['the storage said yes and does not have the file', 'Check the disk of the storage.'],
  object_not_found: ['the storage did not find the file', 'Read the log of the storage.'],
  secret_needs_reentry: ['the S3 secret has to be entered again', S3_KEYS],
  timeout: S3_NO_ANSWER,
  tls_failed: ['the secure connection to the storage failed', 'Check the certificate of the storage and whether the address should start with http:// or https://.'],
  too_large: ['the storage sent more than expected', 'Check that the address belongs to an S3 service.'],
  verify_failed: S3_DAMAGED,
  wrong_region: ['the storage expects another region', `Change the region to the one your storage uses. ${S3_SETUP}`],
};
const BACKUP_LABELS = {enabled: 'Back up every night', schedule_time: 'Time', keep_count: 'Backups to keep', local_dir: 'Folder'};
const BK = {data: null, draft: {}, base: {}, errors: {}, starting: false, saving: false, all: false, ready: null, checking: new Set(), fetching: new Set(), awaited: new Set(), refused: new Map(), drawn: new WeakMap()};

const backupRunning = () => BK.starting || !!BK.data?.runs.some(r => r.status === 'running');
const leaveBackups = () => { Object.assign(BK, {data: null, all: false, ready: null}); BK.refused.clear(); BK.awaited.clear(); leaveS3(); };
const cannotSaveFiles = () => onIosHomeScreen() && !navigator.share;
const backupSame = field => String(BK.data.settings[field]) === String(BK.draft[field]);
const backupMoved = field => field in BK.draft && BK.data.settings[field] !== BK.base[field] && !backupSame(field);
function backupsData(){
  return offers('backups') ? {key: 'backups', get everyMs(){ return backupRunning() ? 2000 : 5000; },
    stale: name => name === 'hub.status_changed',
    load: async get => {
      const [settings, runs] = await Promise.all([get('/backups/settings'), pages(get, '/backups')]);
      return {settings, runs};
    }} : null;
}
function paintBackups(s){
  if (!offers('backups')) forgetS3();
  if (!s.me){ leaveBackups(); Object.assign(BK, {draft: {}, base: {}, errors: {}}); }
  else if (s.screen?.key === 'backups' && s.screen.data && !s.screen.last){
    BK.data = s.screen.data;
    for (const field in BK.draft) if (BK.data.settings[field] !== BK.base[field] && backupSame(field)) delete BK.draft[field];
    dropSettledS3();
    for (const r of BK.data.runs){
      if (r.status === 'running') BK.awaited.add(r.id);
      else if (BK.awaited.delete(r.id)) toast(r.status === 'ok' ? 'Backup finished' : `Backup failed: ${BACKUP_FAILURES[r.error]?.[0] ?? 'see the hub log'}`);
    }
  }
}

function nearDay(iso){
  const at = Date.parse(iso), long = ms => dayText(ms, {year: 'numeric'}), now = hubNow(), day = long(at);
  const near = day === long(now) ? 'today' : day === long(now - DAY) ? 'yesterday' : '';
  return {near, date: day.slice(-4) === long(now).slice(-4) ? dayText(at) : day, time: clockText(at, hubZone()).slice(0, 5)};
}
const saidAt = iso => { const {near, date, time} = nearDay(iso); return `${near || `on ${date}`} at ${time}`; };
const stampText = iso => { const {near, date, time} = nearDay(iso); return `${near ? near[0].toUpperCase() + near.slice(1) : date} ${time}`; };
const sizeText = bytes => bytes >= 2 ** 30 ? `${(bytes / 2 ** 30).toFixed(1)} GB` : bytes >= 2 ** 20 ? `${(bytes / 2 ** 20).toFixed(1)} MB` : `${Math.max(1, Math.round(bytes / 1024))} KB`;

const calmIcon = (label, shape) => html`<svg class="si" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round" aria-label="${label}">${shape}</svg>`;
const safeIcon = calmIcon('Backed up', html`<circle cx="12" cy="12" r="9"/><path d="m8.5 12 2.5 2.5 5-5"/>`);
const waitIcon = calmIcon('Not finished yet', html`<circle cx="12" cy="12" r="9" stroke-dasharray="4 3.1"/>`);

const GUIDES = {
  'Backups on another disk': html`<a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#backups-on-another-disk" target="_blank" rel="noopener noreferrer">docs/deploy/hub.md</a>`,
  'Switch S3 on again, or send a new key': html`<a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md#switch-s3-on-again-or-send-a-new-key" target="_blank" rel="noopener noreferrer">docs/deploy/s3.md</a>`,
  'Tell the hub': html`<a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md#tell-the-hub" target="_blank" rel="noopener noreferrer">docs/deploy/s3.md</a>`,
};
const withGuide = text => {
  const [, before, heading, after] = /^(.*“([^”]+)” in )docs\/deploy\/\w+\.md(.*)$/s.exec(text) ?? [];
  return GUIDES[heading] ? html`${before}${GUIDES[heading]}${after}` : text;
};

const pastRuns = () => BK.data.runs.filter(r => Date.parse(r.started_at) <= hubNow() + CLOCK_SLACK_MS);
const newestCopy = () => pastRuns().find(r => r.s3_status === 'ok');
function backupState(){
  const {settings} = BK.data, runs = pastRuns(), ahead = runs.length < BK.data.runs.length;
  const [latest] = runs, good = runs.find(r => r.status === 'ok'), usable = runs.find(r => r.downloadable && r.error !== 'verify_failed');
  const last = good ? `Last backup finished ${saidAt(good.finished_at)}.` : '';
  const had = usable ? `The last good one finished ${saidAt(usable.finished_at)}.` : good ? 'No earlier backup on this hub can be used now.' : ahead ? 'The earlier ones are dated in the future.' : 'There is no earlier backup.';
  const wrong = (say, step, more) => ({icon: ICON.warn, say, step, more}), running = runs.find(r => r.status === 'running');
  if (running && hubNow() - Date.parse(running.started_at) > BACKUP_STUCK_MS) return wrong(`A backup started ${saidAt(running.started_at)} and has not finished.`,
    'Does the disk or network share of the backup folder answer? Connect it again. If this stays, restart the hub.', had);
  if (backupRunning()) return {icon: waitIcon, say: 'Backing up now.', more: good || ahead ? had : 'This is the first backup.'};
  if (latest?.status === 'failed'){
    const [why, step] = BACKUP_FAILURES[latest.error] ?? ['', 'Press Back up now. If it fails again, read the hub log.'];
    return wrong(why ? `Last backup failed: ${why}.` : 'Last backup failed.', step,
      `Tried ${saidAt(latest.started_at)}. ${had}`);
  }
  if (good?.error === 'verify_failed') return wrong('The newest backup cannot be used: it failed Verify.', 'Press Back up now to make a new one.', had);
  if (good && !good.downloadable) return wrong('The file of the newest backup is missing.', 'Is the backup folder’s disk connected? If the file is gone, press Back up now.', had);
  if (!good && ahead) return wrong('Every backup is dated in the future.', 'Check the clock of the hub machine, then press Back up now.');
  const overdue = good ? hubNow() - Date.parse(good.finished_at) > settings.stale_after_hours * 3600000 : STORE.state.hub?.backup?.stale;
  if (overdue) return wrong(good ? `No backup for more than ${settings.stale_after_hours} hours.` : 'No backup has been made yet.',
    !settings.enabled ? 'The nightly backup is off: tick Back up every night below, then press Back up now.' : good ? 'Press Back up now and watch the result.' : 'Press Back up now.',
    good ? `Last one finished ${saidAt(good.finished_at)}.` : '');
  if (!good) return settings.enabled ? {icon: waitIcon, say: 'No backup has been made yet.', more: `Press Back up now. The first nightly one runs at ${settings.schedule_time}.`}
    : wrong('No backup has been made yet.', 'Press Back up now.', 'The nightly backup is off.');
  if (!settings.enabled) return wrong('The nightly backup is off.', 'Tick Back up every night below.', last);
  return {icon: safeIcon, say: last, more: `${sizeText(good.size_bytes)}, made ${MADE[good.trigger][1]}.`};
}
function backupStateHTML(){
  const {icon, say, step, more} = backupState(), dir = BK.data.settings.local_dir;
  const inside = !dir.startsWith('/') && !dir.split('/').includes('..'), error = STORE.state.screen?.error;
  const offsite = BK.data.settings.s3_enabled && newestCopy();
  return html`<div class="bk-state">${icon}<div>${error ? html`<p class="warn-ink">This may be out of date. ${error.message}</p>` : ''}<p><b>${say}</b></p>${step ? html`<p>${withGuide(step)}</p>` : ''}${more ? html`<p class="mu">${more}</p>` : ''}
    <p class="mu">New backups go to the folder <bdi class="mono">${dir}</bdi>${inside ? ' inside the hub’s data folder' : ''}.</p>
    ${offsite ? '' : html`<p class="mu">${inside ? 'That is the same disk as the hub: if this machine is lost, the backups are lost with it.' : 'If that folder is on this machine’s own disk, losing the disk loses the backups too.'}</p>`}</div></div>`;
}

function copyState(){
  const {settings} = BK.data, hub = STORE.state.hub, tried = pastRuns().find(r => r.s3_status !== 'none'), copy = newestCopy(), said = settings.last_error ?? '';
  const last = copy ? `The last copy to reach S3 is the backup made ${saidAt(copy.finished_at)}.` : '';
  const retention = said.startsWith('s3_retention_') ? said.slice(13) : '', waits = settings.s3_needs_reentry;
  const failed = waits ? 'secret_needs_reentry' : tried?.s3_status === 'failed' && (tried.error === 'verify_failed' ? tried === pastRuns().find(r => r.status === 'ok') : said) ? (tried.error ?? 'failed').replace(/^s3_/, '') : '';
  const old = hub?.backup?.stale && (!copy || hubNow() - Date.parse(copy.finished_at) > settings.stale_after_hours * 3600000), stale = old && onlyS3Stale(hub);
  const [why, step] = S3_FAILURES[failed || retention.replace('access_denied', 'delete_denied')] ?? S3_FAILURES.failed;
  if (failed || stale){
    const advice = failed ? step : 'Press Back up now. If no copy follows, read the hub log.';
    const when = failed && said.startsWith('s3_') && !retention ? `Tried ${saidAt(settings.last_error_at)}. ` : '';
    const next = waits || !failed || !tried.downloadable || S3_FAILURES[failed] === S3_DAMAGED ? '' : ' The hub tries again on its own.';
    return {icon: ICON.warn, more: `${waits ? 'Until then nothing is copied. ' : ''}${when}${last || 'The hub knows of no copy in S3 yet.'}${next}`,
      say: stale ? `No backup has reached S3 for more than ${settings.stale_after_hours} hours${failed ? `: ${why}` : ''}.` : waits ? 'The S3 secret has to be entered again.' : `The copy to S3 failed: ${why}.`,
      step: backupRunning() && /back up now/i.test(advice) ? '' : advice};
  }
  if (!copy) return {icon: waitIcon, say: 'The hub knows of no copy in S3 yet.', more: pastRuns().find(r => r.status === 'ok' && r.error !== 'verify_failed' && !r.local_deleted_at)?.downloadable ? 'The hub copies the newest backup, then each one after it.' : 'The next backup is copied after it is made.'};
  if (retention) return {icon: ICON.warn, say: last, step: `Old copies could not be removed from S3: ${why}. ${step}`, more: 'The hub tries again after the next copy.'};
  return {icon: old ? ICON.warn : safeIcon, say: last};
}
function backupCopyHTML(){
  const {settings} = BK.data, folder = settings.s3_prefix.replace(/^\/+|\/+$/g, '');
  if (!settings.s3_enabled) return '';
  const {icon, say, step, more} = copyState(), [, rule, detail] = /^(.+?\.) (.+)$/s.exec(settings.bucket_warning) ?? [, settings.bucket_warning];
  return html`<div class="bk-state">${icon}<div><p><b>${say}</b></p>${step ? html`<p>${withGuide(step)}</p>` : ''}${more ? html`<p class="mu">${more}</p>` : ''}
    <p class="mu">Copies go to the bucket <bdi class="mono">${settings.s3_bucket}</bdi> at <bdi class="mono">${settings.s3_endpoint}</bdi>${folder ? html`, folder <bdi class="mono">${folder}</bdi>` : ''}.</p>${detail ? html`<details class="mu"><summary id="bk-rule">${rule}</summary><p>${detail}</p></details>` : html`<p class="mu">${rule}</p>`}</div></div>`;
}

function archiveNoteHTML(r){
  const trouble = (icon, text, tone = '') => html`<span class="a-r1 ${tone}">${icon}<b>${text}</b></span>`;
  if (r.status === 'failed') return trouble(ICON.crit, `Failed${r.times > 1 ? ` ${r.times} times in a row` : ''}: ${BACKUP_FAILURES[r.error]?.[0] ?? 'see the hub log'}`, 'bad');
  if (!r.downloadable) return trouble(ICON.warn, 'File is missing');
  if (r.error === 'verify_failed') return trouble(ICON.crit, 'Cannot be used: it failed Verify', 'bad');
  const refused = BK.refused.get(r.id);
  if (refused) return trouble(ICON.warn, refused[0].toUpperCase() + refused.slice(1));
  return r.verified_at ? html`<span class="mu">Verified ${saidAt(r.verified_at)}</span>` : '';
}
function archiveHTML(r){
  const at = stampText(r.started_at), checking = BK.checking.has(r.id), ready = BK.ready?.id === r.id, busy = on => on ? html`data-busy aria-busy="true"` : '';
  return html`<div class="a-mrow bk-row" data-id="${r.id}" data-focus-key="${r.id}" tabindex="-1"><div><b>${at}</b><span class="mu">${MADE[r.trigger][0]}${r.size_bytes == null ? '' : ` · ${sizeText(r.size_bytes)}`}</span></div>
    <div>${archiveNoteHTML(r)}</div>
    <div>${r.status === 'ok' && r.downloadable ? html`<button class="ghost btn a-test" data-act="bkverify" data-arg="${r.id}" aria-label="Verify the backup of ${at}" ${busy(checking)}>${checking ? 'Checking…' : 'Verify'}</button>${cannotSaveFiles() ? '' : html`<button class="ghost btn a-test" data-act="bkget" data-arg="${r.id}" aria-label="${ready ? 'Save file:' : 'Download'} the backup of ${at}" ${busy(BK.fetching.has(r.id))}>${ready ? 'Save file' : 'Download'}</button>`}` : ''}</div></div>`;
}
async function shareArchive(archive){
  const again = BK.ready === archive;
  try {
    await navigator.share({files: [new File([archive.file], archive.name, {type: archive.file.type})]});
    if (BK.ready === archive) BK.ready = null;
  } catch (error) {
    if (!BK.data) return;
    BK.ready = archive;
    if (error.name === 'AbortError') return;
    toast(error.name === 'NotAllowedError' && !again ? 'The backup is ready. Press Save file.' : 'This device did not take the file. Open hostwatch in Safari to download it.');
  }
}
function archivesHTML(){
  const list = [];
  let streak;
  for (const r of BK.data.runs){
    if (r.status === 'running') continue;
    if (r.status === 'failed' && streak?.error === r.error){ streak.times++; continue; }
    const row = {...r, times: 1};
    streak = r.status === 'failed' ? row : undefined;
    if (!r.local_deleted_at) list.push(row);
  }
  return html`<section class="set-sec"><h2>Archives</h2>
    <p class="mu bk-note">An archive holds email addresses and password hashes, so keep downloads private. ${cannotSaveFiles() ? 'To download one, open hostwatch in Safari: without HTTPS this Home Screen app cannot save files.' : 'The hub allows 5 downloads an hour.'}</p>
    ${list.length ? list.slice(0, BK.all ? list.length : ARCHIVES_SHOWN).map(archiveHTML) : html`<p class="mu a-none">No archives yet.</p>`}
    ${!BK.all && list.length > ARCHIVES_SHOWN ? html`<button class="chart-act btn" data-act="bkall">Show all ${list.length}</button>` : ''}</section>`;
}

function backupFootHTML(){
  return Object.keys(BK.draft).filter(backupMoved).map(f => html`${BACKUP_LABELS[f]} was changed meanwhile to <bdi>${typeof BK.data.settings[f] === 'boolean' ? BK.data.settings[f] ? 'on' : 'off' : BK.data.settings[f]}</bdi>. Saving replaces it. `);
}
function backupFormHTML(){
  const {settings} = BK.data, shown = field => BK.draft[field] ?? settings[field];
  const invalid = field => BK.errors[field] ? html`aria-invalid="true" aria-describedby="bk-${field}-err"` : '';
  const error = field => BK.errors[field] ? html`<p class="m-ferr" role="alert" id="bk-${field}-err">${withGuide(BK.errors[field])}</p>` : '';
  return html`<section class="set-sec"><h2>Settings</h2><form class="bk-form" id="bk-form" novalidate>
    <label class="m-chk"><input type="checkbox" id="bk-enabled" data-bk="enabled" ${shown('enabled') ? 'checked' : ''}> Back up every night</label>
    <div class="m-grid">
      <div class="m-sec"><label for="bk-schedule_time">Time (${ZONE})</label><input class="m-inp" id="bk-schedule_time" data-bk="schedule_time" value="${shown('schedule_time')}" inputmode="numeric" placeholder="HH:MM" autocomplete="off" ${invalid('schedule_time')}>${error('schedule_time')}</div>
      <div class="m-sec"><label for="bk-keep_count">Backups to keep</label><input class="m-inp" id="bk-keep_count" data-bk="keep_count" inputmode="numeric" autocomplete="off" value="${shown('keep_count')}" ${invalid('keep_count')}>${error('keep_count')}</div>
    </div>
    <p class="m-note">That many nightly backups are kept, and as many made by hand or before an upgrade. A lower number removes the oldest at the next backup.</p>
    <div class="m-sec"><label for="bk-local_dir">Folder</label><input class="m-inp mono" id="bk-local_dir" data-bk="local_dir" value="${shown('local_dir')}" ${AS_TYPED} ${invalid('local_dir')}>${error('local_dir')}
      <p class="m-note">Connect the disk before you save: the hub leaves a small file there to recognise it. A name without a leading / is a folder inside the hub’s data folder. Archives already made stay in the old folder.</p></div>
    <div class="bk-foot"><button type="submit" class="ghost primary btn u-run" id="bk-save" aria-busy="${BK.saving}" ${Object.keys(BK.draft).length && !BK.saving ? '' : html`data-held="1" aria-disabled="true"`}><span aria-hidden="${BK.saving}">Save</span><span aria-hidden="${!BK.saving}">Saving…</span></button><p class="warn-ink" role="status">${backupFootHTML()}</p></div></form></section>`;
}
function restoreHTML(){
  const key = BK.data.runs.find(r => r.status === 'ok')?.master_key_id;
  return html`<section class="set-sec"><h2>Restore</h2><p class="mu bk-note">A backup is restored on the hub machine, with your recovery key${key ? html` (ID <span class="mono">${key}</span>)` : ''}. <a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/restore.md" target="_blank" rel="noopener noreferrer">How to restore</a></p></section>`;
}
const BACKUP_PARTS = {'bk-tabs': () => settingsTabsHTML(), 'bk-head': backupHeadHTML, 'bk-say': backupStateHTML, 'bk-s3': backupCopyHTML, 'bk-archives': archivesHTML, 'bk-settings': backupFormHTML, 'bk-offsite': () => offsiteHTML(), 'bk-restore': restoreHTML};
function backupsInsteadHTML(){
  if (!offers('backups')) return html`<div class="empty-page"><div class="empty-card"><h2>Only an admin can see backups</h2><p>Ask an admin of this hub to make or download one.</p></div></div>`;
  const error = STORE.state.screen?.error;
  return html`<div class="settings"><div class="set-wrap">${settingsTabsHTML()}${error ? html`<p class="mu">${error.message} Trying again.</p>` : renderSkeleton()}</div></div>`;
}
function backupHeadHTML(){
  const busy = backupRunning();
  return html`<header class="set-head"><div class="set-title"><h1>Backups</h1>${unsavedHTML(Object.keys(BK.draft).some(f => !backupSame(f)) || s3Dirty())}</div><button class="ghost primary btn u-run" data-act="bkrun" aria-busy="${busy}"><span aria-hidden="${busy}">Back up now</span><span aria-hidden="${!busy}">Backing up…</span></button></header>`;
}
function paintBackupHead(){
  const head = document.getElementById('bk-head'), next = backupHeadHTML();
  if (BK.drawn.get(head) !== String(next)){ BK.drawn.set(head, String(next)); setHTML(head, next); }
}
function drawBackups(view){
  if (!offers('backups') || !BK.data) return setHTML(view, backupsInsteadHTML());
  if (!view.querySelector('.bk')) setHTML(view, html`<div class="settings bk"><div class="set-wrap">${Object.keys(BACKUP_PARTS).map(id => html`<div id="${id}" data-grow="${id}"></div>`)}</div></div>`);
  const held = ['bk-say', 'bk-s3'].map(id => document.getElementById(id)).map(box => [box, backupRunning() ? box.getBoundingClientRect().height : 0]);
  for (const [id, part] of Object.entries(BACKUP_PARTS)){
    const box = document.getElementById(id), next = part();
    if (BK.drawn.get(box) === String(next)) continue;
    BK.drawn.set(box, String(next));
    const opened = box.querySelector('details')?.open;
    setHTML(box, next);
    if (opened) box.querySelector('details')?.toggleAttribute('open', true);
  }
  for (const [box, kept] of held) box.style.minHeight = kept ? `${kept}px` : '';
}
function patchBackups(){
  const view = document.getElementById('view');
  if (S.route !== 'backups' || !BK.data || !view.querySelector('.bk')) return false;
  const focus = focusSnap();
  drawBackups(view);
  focusRestore(focus);
  syncReadOnly(view);
  return true;
}

async function saveBackupSettings(){
  const sent = {...BK.draft}, body = {...sent};
  if (BK.saving || readOnly() || !Object.keys(body).length) return;
  BK.errors = {};
  if ('keep_count' in body){
    if (/^[1-9]\d?$/.test(body.keep_count)) body.keep_count = Number(body.keep_count);
    else BK.errors.keep_count = 'Enter a number from 1 to 90.';
  }
  if (!BK.errors.keep_count){
    BK.saving = true;
    render();
    try {
      const settings = await STORE.request('PATCH', '/backups/settings', body);
      if (BK.data) BK.data.settings = settings;
      for (const field in sent){
        if (BK.draft[field] === sent[field]) delete BK.draft[field];
        else BK.base[field] = settings[field];
      }
      toast('local_dir' in body ? 'Saved. Press Back up now to put a backup there.' : 'Saved');
      STORE.pull(['all']);
    } catch (error) {
      BK.errors = Object.fromEntries((error.fields ?? []).filter(f => ['schedule_time', 'keep_count', 'local_dir'].includes(f.field)).map(f => [f.field, f.message]));
      if (!Object.keys(BK.errors).length) showError(error);
      else if (S.route !== 'backups') toast(`Backup settings not saved. ${Object.values(BK.errors).join(' ')}`, {duration: 8000});
    }
    BK.saving = false;
  }
  render();
  document.querySelector('#bk-form [aria-invalid=true]')?.focus();
}
Object.assign(ACT, {
  async bkrun(){
    if (backupRunning()) return;
    BK.starting = true;
    render();
    try {
      const run = await STORE.request('POST', '/backups');
      BK.awaited.add(run.id);
      BK.data?.runs.unshift(run);
    } catch (error) { showError(error); }
    BK.starting = false;
    render();
    STORE.pull(['all']);
  },
  async bkverify(id){
    if (BK.checking.has(id)) return;
    BK.checking.add(id);
    BK.refused.delete(id);
    render();
    try {
      const result = await STORE.request('POST', `/backups/${id}/verify`, undefined, undefined, ARCHIVE_WAIT_MS);
      if (result.ok) toast('Backup verified: it can be restored');
      else {
        const said = result.integrity_check ?? 'not verified', why = said.endsWith('cannot be used') ? said.replace(/^not checked: /, '') : said;
        if (S.route === 'backups') BK.refused.set(id, why);
        toast(why[0].toUpperCase() + why.slice(1));
      }
    } catch (error) { showError(error); }
    BK.checking.delete(id);
    render();
    STORE.pull(['all']);
  },
  async bkget(id){
    if (BK.fetching.has(id)) return;
    BK.fetching.add(id);
    render();
    try {
      const archive = BK.ready?.id === id ? BK.ready : {id, ...await STORE.client.request('GET', `/backups/${id}/download`, undefined, undefined, ARCHIVE_WAIT_MS, 'blob')};
      if (onIosHomeScreen()) await shareArchive(archive);
      else {
        const href = URL.createObjectURL(archive.file);
        Object.assign(document.createElement('a'), {href, download: archive.name}).click();
        setTimeout(() => URL.revokeObjectURL(href), 60000);
      }
    } catch (error) { showError(error); STORE.pull(['all']); }
    BK.fetching.delete(id);
    render();
  },
  bkall: () => {
    BK.all = true;
    render();
    document.querySelectorAll('.bk-row')[ARCHIVES_SHOWN].focus();
  },
});
document.addEventListener('input', e => {
  const field = e.target.dataset?.bk;
  if (!field) return;
  const was = backupMoved(field);
  if (!(field in BK.draft)) BK.base[field] = BK.data.settings[field];
  BK.draft[field] = e.target.type === 'checkbox' ? e.target.checked : e.target.value;
  delete BK.errors[field];
  if (backupMoved(field) !== was) return render();
  document.getElementById(`bk-${field}-err`)?.remove();
  e.target.removeAttribute('aria-invalid');
  const save = document.getElementById('bk-save');
  if (save.dataset.held && !BK.saving){
    delete save.dataset.held;
    save.removeAttribute('aria-disabled');
    syncReadOnly();
  }
  BK.drawn.set(document.getElementById('bk-settings'), String(backupFormHTML()));
  paintBackupHead();
});
document.addEventListener('submit', e => {
  if (e.target.id !== 'bk-form') return;
  e.preventDefault();
  saveBackupSettings();
});
