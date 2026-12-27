const S3_TYPED_ONLY = ['s3_access_key', 's3_secret_key'];
const S3_LABELS = {s3_enabled: 'Copy every backup to S3', s3_endpoint: 'Address', s3_bucket: 'Bucket', s3_region: 'Region', s3_prefix: 'Folder', s3_path_style: 'Address style'};
const S3_TRIED = new Map('resolve,connect,write,read,delete'.split(',').map((name, i) => [name, ['find the address', 'connect', 'write a test file', 'read it back', 'delete it'][i]]));
const OFF = {draft: {}, base: {}, errors: {}, saving: false, testing: false, asked: null, result: null};

const s3Stored = field => field === 's3_path_style' && !BK.data.settings.s3_endpoint ? true : S3_TYPED_ONLY.includes(field) ? '' : BK.data.settings[field] ?? '';
const s3Shown = field => field in OFF.draft ? OFF.draft[field] : s3Stored(field);
const s3Value = field => {
  const value = s3Shown(field);
  return typeof value === 'string' ? value.trim() : value;
};
const s3Same = field => s3Value(field) === s3Stored(field);
const s3Dirty = () => Object.keys(OFF.draft).some(field => !s3Same(field));
function s3Changes(){
  const changes = Object.fromEntries(Object.keys(OFF.draft).filter(f => !s3Same(f)).map(f => [f, s3Value(f) === '' && f !== 's3_prefix' ? null : s3Value(f)]));
  if (Object.keys(changes).length && !BK.data.settings.s3_endpoint) changes.s3_path_style = s3Value('s3_path_style');
  if (changes.s3_endpoint === null) Object.assign(changes, {s3_access_key: null, s3_secret_key: null});
  return changes;
}
const s3Moved = () => BK.data.settings.s3_secret_set && ['s3_endpoint', 's3_bucket'].some(f => !s3Same(f));
function s3Hint(field){
  const {s3_access_key: id, s3_secret_set: saved, s3_needs_reentry: lost} = BK.data.settings;
  if (field === 's3_access_key') return id ? `Saved, ends ${id.slice(-4)}` : '';
  return lost || s3Moved() ? 'Type it again' : saved ? 'Saved' : '';
}
const s3KeyNote = () => OFF.errors.s3_secret_key ? '' : BK.data.settings.s3_needs_reentry ? 'The saved secret key cannot be read any more. Type it again.' : s3Moved() ? 'A new address or bucket needs the secret key again.' : BK.data.settings.s3_secret_set ? 'The saved keys are never shown. Leave both empty to keep them.' : '';
const S3_TEST_WAIT_MS = 60000;
const S3_PLACE = ['s3_endpoint', 's3_bucket', 's3_prefix'];
const s3Leaves = () => BK.data.settings.s3_endpoint && S3_PLACE.some(f => !s3Same(f)) ? 'Copies in the old place stay there, and the hub no longer removes them. They hold password hashes, so delete them yourself.'
  : BK.data.settings.s3_enabled && !s3Value('s3_enabled') ? 'Copies already in S3 stay there until you delete them.' : '';
const s3Notes = () => [s3KeyNote(), s3Leaves()].filter(Boolean).join(' ');
const s3Said = (field, value) => field === 's3_enabled' ? value ? 'on' : 'off' : field === 's3_path_style' ? value ? 'path' : 'bucket in host name' : value || 'empty';
const s3Aimed = () => S3_TYPED_ONLY.some(f => s3Shown(f)) ? ['s3_endpoint', 's3_bucket'].filter(f => !(f in OFF.draft)) : [];
const s3Overtaken = () => [...Object.keys(OFF.draft).filter(f => !s3Same(f)), ...s3Aimed()].filter(f => s3Stored(f) !== OFF.base[f])
  .map(f => html`${S3_LABELS[f]} was changed meanwhile to <bdi>${s3Said(f, s3Stored(f))}</bdi>. ${f in OFF.draft ? 'Saving replaces it.' : 'Your key would be saved for it.'} `);
const dropSettledS3 = () => { for (const field in OFF.draft) if (s3Stored(field) !== OFF.base[field] && s3Same(field)) delete OFF.draft[field]; };
const leaveS3 = () => Object.assign(OFF, {asked: null, result: null});
const forgetS3 = () => Object.assign(OFF, {draft: {}, base: {}, errors: {}});

const s3Error = field => OFF.errors[field] ? html`<p class="m-ferr" role="alert" id="s3-${field}-err">${withGuide(OFF.errors[field])}</p>` : '';
const s3Aria = field => OFF.errors[field] ? html`aria-invalid="true" aria-describedby="s3-${field}-err"` : '';
function s3InputHTML(field, label, placeholder = '', secret = false){
  return html`<div class="m-sec"><label for="s3-${field}">${label}</label><input class="m-inp mono${secret ? ' m-secret' : ''}" id="s3-${field}" data-s3="${field}" type="text" value="${s3Shown(field)}" placeholder="${placeholder}" autocomplete="off" ${AS_TYPED} ${s3Aria(field)}>${s3Error(field)}</div>`;
}
const passedIcon = calmIcon('Test passed', html`<circle cx="12" cy="12" r="9"/><path d="m8.5 12 2.5 2.5 5-5"/>`);
function s3ResultHTML(){
  const {result} = OFF;
  if (!result) return '';
  const said = (icon, body) => html`<div class="bk-state">${icon}<div>${body}</div></div>`;
  if (result.ok) return said(passedIcon, html`<p><b>The test passed.</b></p><p class="mu">A test file was written, read back and deleted in ${result.latency_ms} ms.${s3Dirty() ? ' Not saved yet: press Save to use these settings.' : ''}</p>`);
  const left = [...S3_TRIED].filter(([name]) => !result.steps.some(s => s.name === name));
  return said(ICON.warn, html`${result.steps.filter(s => !s.ok).map(s => {
    const [why, step] = S3_FAILURES[s.name === 'delete' && s.error === 'access_denied' ? 'delete_denied' : s.error] ?? S3_FAILURES.failed;
    return html`<p><b>The test could not ${S3_TRIED.get(s.name)}: ${why}.</b></p><p>${withGuide(step)}</p>`;
  })}${left.length ? html`<p class="mu">Not tried: ${left.map(([, said]) => said).join(', ')}.</p>` : ''}`);
}
function s3FieldsHTML(){
  const path = s3Value('s3_path_style');
  return html`${STORE.state.settings?.allow_private_targets === false ? html`<p class="m-note">For storage at home, first <a class="a-link" href="#/settings/hub/allow_private_targets">allow addresses on your own network</a>.</p>` : ''}
    ${s3InputHTML('s3_endpoint', 'Address', 'http://192.168.1.20:3900')}
    <div class="m-grid">${s3InputHTML('s3_bucket', 'Bucket', 'hostwatch-backups')}${s3InputHTML('s3_region', 'Region', 'garage')}</div>
    ${s3InputHTML('s3_prefix', 'Folder in the bucket (optional)')}
    <div class="m-sec"><span class="m-lbl" id="s3-style">Address style</span><div class="seg s3-seg" role="group" aria-labelledby="s3-style">${[['path', 'Path'], ['host', 'Bucket in host name']].map(([kind, name]) => html`<button type="button" class="btn" data-act="s3style" data-arg="${kind}" aria-pressed="${path === (kind === 'path')}">${name}</button>`)}</div>
      <p class="m-note">Path suits Garage, MinIO and any IP address. Some cloud services want the bucket in the host name.</p>${s3Error('s3_path_style')}</div>
    <div class="m-grid">${s3InputHTML('s3_access_key', 'Key ID', s3Hint('s3_access_key'))}${s3InputHTML('s3_secret_key', 'Secret key', s3Hint('s3_secret_key'), true)}</div>
    <p class="m-note" id="s3-keynote">${s3Notes()}</p>
    <div class="bk-foot"><button type="submit" class="ghost primary btn u-run" id="s3-save" data-admin aria-label="Save the S3 settings" aria-busy="${OFF.saving}" ${s3Dirty() && !OFF.saving ? '' : html`data-held="1" aria-disabled="true"`}><span aria-hidden="${OFF.saving}">Save</span><span aria-hidden="${!OFF.saving}">Saving…</span></button><button type="button" class="ghost btn a-test" data-admin data-act="s3test" ${OFF.testing ? html`data-busy aria-busy="true"` : ''}>${OFF.testing ? 'Testing…' : 'Test target'}</button><p class="warn-ink" role="status">${s3Overtaken()}</p></div>`;
}
function offsiteHTML(){
  const {settings} = BK.data, on = !!s3Value('s3_enabled');
  return html`<section class="set-sec"><h2>Copy to S3</h2>
    <p class="mu bk-note">A copy on another machine is still there when this one is lost. S3 storage can be Garage or MinIO on a machine at home, with no account and no payment card. <a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/s3.md" target="_blank" rel="noopener noreferrer">How to set it up</a></p>
    ${settings.s3_enabled ? '' : html`<p class="m-warn">${settings.bucket_warning}</p>`}
    <form class="bk-form" id="s3-form" novalidate>
      <label class="m-chk"><input type="checkbox" id="s3-s3_enabled" data-s3="s3_enabled" ${on ? 'checked' : ''} ${s3Aria('s3_enabled')}> ${S3_LABELS.s3_enabled}</label>${s3Error('s3_enabled')}
      ${on || settings.s3_endpoint || s3Dirty() ? s3FieldsHTML() : ''}
    </form><div id="s3-result" role="status">${s3ResultHTML()}</div></section>`;
}

function s3Edit(field, value){
  const aimed = S3_TYPED_ONLY.includes(field) && !S3_TYPED_ONLY.some(f => f in OFF.draft) ? ['s3_endpoint', 's3_bucket'] : [];
  for (const f of [field, ...aimed]) if (!(f in OFF.draft)) OFF.base[f] = s3Stored(f);
  OFF.draft[field] = value;
  delete OFF.errors[field];
  leaveS3();
}
function s3Typed(input){
  const field = input.dataset.s3, overtaken = String(s3Overtaken());
  s3Edit(field, input.type === 'checkbox' ? input.checked : input.value);
  if (input.type === 'checkbox' || String(s3Overtaken()) !== overtaken) return render();
  document.getElementById(`s3-${field}-err`)?.remove();
  input.removeAttribute('aria-invalid');
  document.getElementById('s3-s3_secret_key').placeholder = s3Hint('s3_secret_key');
  document.getElementById('s3-keynote').textContent = s3Notes();
  document.getElementById('s3-result').textContent = '';
  const save = document.getElementById('s3-save');
  if (s3Dirty() === !!save.dataset.held){
    if (save.dataset.held){ delete save.dataset.held; save.removeAttribute('aria-disabled'); }
    else { save.dataset.held = '1'; save.setAttribute('aria-disabled', 'true'); }
    delete save.dataset.why;
    syncReadOnly();
  }
  BK.drawn.set(document.getElementById('bk-offsite'), String(offsiteHTML()));
  paintBackupHead();
}
function s3Refused(error, what){
  const again = {secret_needs_reentry: 'The S3 secret has to be entered again.', secret_required: 'Type it again: the address or the bucket changed.'}[error.code];
  OFF.errors = again ? {s3_secret_key: again} : Object.fromEntries((error.fields ?? []).filter(f => f.field.startsWith('s3_'))
    .map(f => [f.field, f.field === 's3_path_style' ? 'Choose Path: an IP address cannot carry the bucket in its name.' : f.message]));
  if (!Object.keys(OFF.errors).length) showError(error);
  else if (S.route !== 'backups') toast(`${what} ${Object.values(OFF.errors).join(' ')}`, {duration: 8000});
}
async function saveS3(){
  const sent = {...OFF.draft}, body = s3Changes(), newest = BK.data.runs.find(r => r.status === 'ok' && r.error !== 'verify_failed' && !r.local_deleted_at);
  if (OFF.saving || readOnly() || !Object.keys(body).length) return;
  OFF.errors = {};
  OFF.saving = true;
  render();
  try {
    const settings = await STORE.request('PATCH', '/backups/settings', body);
    if (BK.data) BK.data.settings = settings;
    for (const field in sent){
      if (OFF.draft[field] === sent[field]) delete OFF.draft[field];
      else OFF.base[field] = S3_TYPED_ONLY.includes(field) ? '' : settings[field] ?? '';
    }
    toast(body.s3_enabled === false ? 'Saved. Backups are no longer copied to S3.' : settings.s3_enabled && newest && (newest.s3_status !== 'ok' || S3_PLACE.some(f => f in body)) ? 'Saved. The newest backup is copied now.' : 'Saved');
    STORE.pull(['all']);
  } catch (error) { s3Refused(error, 'S3 settings not saved.'); }
  OFF.saving = false;
  render();
  document.querySelector('#s3-form [aria-invalid=true]')?.focus();
}
async function testS3(){
  if (OFF.testing || readOnly()) return;
  const {s3_enabled, ...draft} = s3Changes(), asked = {};
  Object.assign(OFF, {errors: {}, result: null, testing: true, asked});
  render();
  try {
    const result = await STORE.request('POST', '/backups/test-target', {target: 's3', s3: draft}, undefined, S3_TEST_WAIT_MS);
    if (OFF.asked === asked) OFF.result = result;
    STORE.pull(['all']);
  } catch (error) { if (OFF.asked === asked) s3Refused(error, 'S3 not tested.'); }
  OFF.testing = false;
  render();
  if (OFF.asked === asked) document.querySelector('#s3-form [aria-invalid=true]')?.focus();
}

Object.assign(ACT, {
  s3test: testS3,
  s3style: kind => { s3Edit('s3_path_style', kind === 'path'); render(); },
});
document.addEventListener('input', e => { if (e.target.dataset?.s3) s3Typed(e.target); });
document.addEventListener('submit', e => {
  if (e.target.id !== 's3-form') return;
  e.preventDefault();
  saveS3();
});
