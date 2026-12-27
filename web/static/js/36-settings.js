const SETTINGS = {account: 'Account', hub: 'Hub', backups: 'Backups', appearance: 'Appearance'};
const settingsShown = () => Object.keys(SETTINGS).filter(k => k === 'appearance' || (k === 'account' ? !!STORE?.state.me : offers(k)));
function settingsSection(){
  if (S.route === 'backups') return 'backups';
  const shown = settingsShown();
  return shown.includes(S.section) ? S.section : shown[0];
}
const settingsName = () => settingsShown().length > 1 ? SETTINGS[settingsSection()] : '';
function settingsTabsHTML(){
  const shown = settingsShown(), on = settingsSection();
  return shown.length < 2 ? '' : html`<nav class="set-nav seg" aria-label="Settings sections">${shown.map(k => html`<button class="btn" data-act="setpage" data-arg="${k}" aria-pressed="${k === on}" ${k === on ? html`aria-current="page"` : ''}>${SETTINGS[k]}</button>`)}</nav>`;
}
function drawSettings(view){
  const section = settingsSection();
  if (section === 'hub') return drawHub(view);
  setHTML(view, html`<div class="settings"><div class="set-wrap">${settingsTabsHTML()}${section === 'account' ? accountSection() : renderSettings()}</div></div>`);
}

const whole = (label, unit, min, max, say, forever) => ({label, unit, min, max, say, forever});
const DAYS_AT_MOST = 2147483647;
const HUB_FIELDS = {
  public_url: {label: 'Public URL', say: 'Agents and links in messages use this address, and a browser can sign in and change things only from it.'},
  timezone: {label: 'Time zone', say: 'Nightly backups, quiet hours, weekly maintenance and the daily summary run by this clock, and times on screen are shown in it.'},
  agent_interval_seconds: whole('Report every', 's', 10, 60, html`Agents change to this pace with their next report; one started with <span class="mono">--interval</span> keeps its own.`),
  max_hosts: whole('Most servers', 'servers', 1, 10000, 'Once this many are enrolled, new ones are refused and those already here keep working.'),
  enrollment_token_ttl_seconds: {label: 'Add host command works for', say: 'Add host offers this lifetime first; commands already made keep theirs.'},
  startup_grace_intervals: whole('Wait after a hub start', 'intervals', 0, 20, 'No server is called silent for this many report intervals after the hub starts, and never for less than 60 seconds.'),
  restore_grace_seconds: whole('Wait after a restore', 'seconds', 0, 86400, 'After a restore on the hub machine, offline alerts stay paused this long.'),
  allow_private_targets: {label: 'Allow addresses on your own network', say: 'Checks, channels, S3 backups and the heartbeat may then reach machines such as 192.168.1.10 or a Tailscale address; loopback, link-local and cloud metadata addresses stay refused.'},
  retention_samples_hours: whole('Full readings', 'hours', 6, 336, 'Every report of every server, drawn in the 1 hour chart.'),
  retention_disk_points_hours: whole('Disk readings', 'hours', 6, 336, 'Every disk reading, behind the disk charts and the disk forecast.'),
  retention_rollup_1m_days: whole('One-minute averages', 'days', 1, 90, 'One value a minute for each server, drawn in the 24 hour chart.'),
  retention_rollup_1h_days: whole('Hourly averages', 'days', 7, 730, 'One value an hour for each server, drawn in the 7 day chart.'),
  retention_check_results_days: whole('Check results', 'days', 1, 30, 'Every single answer of every uptime check.'),
  retention_check_rollups_days: whole('Check history', 'days', 30, 730, 'The summaries behind the 90-day bar, which stays empty further back than this.'),
  retention_events_days: whole('Events', 'days', 1, 90, 'The event lists on Overview and on each server.'),
  retention_audit_days: whole('Audit log', 'days', 90, DAYS_AT_MOST, 'Who changed what on this hub; 0 keeps it forever.', true),
  retention_incident_days: whole('Resolved incidents', 'days', 30, DAYS_AT_MOST, 'Closed incidents and their timelines; 0 keeps them forever.', true),
  on_call_label: {label: 'On call', say: 'A name for who is on call: the hub keeps it, and no screen shows it yet.'},
  group_wait_seconds: whole('Gather new alerts for', 'seconds', 0, 600, 'A new alert waits this long, so alerts that start with it arrive in one message.'),
  group_interval_seconds: whole('Wait between messages', 'seconds', 0, 86400, 'After a message, more alerts of the same group wait this long for the next one.'),
  session_idle_hours: whole('Sign out an unused browser after', 'hours', 1, 8760, 'A browser without hostwatch open this long has to sign in again, also one signed in now.'),
  session_absolute_hours: whole('A sign-in lasts at most', 'hours', 1, 8760, 'New sign-ins end after this long, used or not; those open now keep their time.'),
  invite_ttl_hours: whole('Invite links work for', 'hours', 1, 8760, 'New invite links expire after this long; links already sent keep their time.'),
};
const HUB_SECTIONS = [
  {key: 'here', title: 'This hub', fields: ['public_url', 'timezone']},
  {key: 'agents', title: 'Agents and servers', fields: ['agent_interval_seconds', 'max_hosts', 'enrollment_token_ttl_seconds', 'startup_grace_intervals', 'restore_grace_seconds']},
  {key: 'network', title: 'Your own network', fields: ['allow_private_targets']},
  {key: 'kept', title: 'How long data is kept', note: 'The hub deletes what is older, for good, at its next cleanup: within a day.', fields: ['retention_samples_hours', 'retention_disk_points_hours', 'retention_rollup_1m_days', 'retention_rollup_1h_days', 'retention_check_results_days', 'retention_check_rollups_days', 'retention_events_days', 'retention_audit_days', 'retention_incident_days']},
  {key: 'alerts', title: 'Alert messages', fields: ['group_wait_seconds', 'group_interval_seconds', 'on_call_label']},
  {key: 'signin', title: 'Signing in', fields: ['session_idle_hours', 'session_absolute_hours', 'invite_ttl_hours']},
];
const PACES = [[10, '10 s'], [15, '15 s (suggested)'], [30, '30 s'], [60, '60 s']];
const URL_RULE = 'Must be an http or https origin with no path, such as https://hub.example.net. Write a non-ASCII name in its xn-- form.';
const recoveryLink = text => html`<a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#a-mistyped-public-url" target="_blank" rel="noopener noreferrer">${text}</a>`;
const ZONES = [...new Set(['UTC', ...Intl.supportedValuesOf('timeZone')])];
const LISTED = 8;

const HS = {draft: {}, base: {}, errors: {}, saving: new Set(), drawn: new WeakMap()};
const leaveHub = () => Object.assign(HS, {draft: {}, base: {}, errors: {}});
const hubSettings = () => STORE.state.settings ?? {};
const stored = field => hubSettings()[field] ?? (field === 'on_call_label' ? null : '');
const shown = field => field in HS.draft ? HS.draft[field] : stored(field) ?? '';

function originOf(value){
  if (!/^https?:\/\/[\x21-\x7e]+$/i.test(value)) return '';
  try {
    const url = new URL(value);
    return !url.username && !url.password && url.pathname === '/' && !url.search && !url.hash ? url.origin : '';
  } catch { return ''; }
}
function hubValue(field, raw){
  if (typeof raw !== 'string') return raw;
  const text = raw.trim();
  if (HUB_FIELDS[field].unit) return /^\d+$/.test(text) ? Number(text) : text;
  if (field === 'on_call_label') return text || null;
  return text;
}
const sameAsStored = field => {
  const value = hubValue(field, HS.draft[field]), old = stored(field);
  return value === old || field === 'public_url' && !!originOf(value) && originOf(value) === old;
};
const hubChanges = fields => Object.fromEntries(fields.filter(f => f in HS.draft && !sameAsStored(f)).map(f => [f, hubValue(f, HS.draft[f])]));
const movedUnder = field => field in HS.draft && stored(field) !== HS.base[field] && !sameAsStored(field);
function hubProblem(field, value){
  const {unit, min, max, forever} = HUB_FIELDS[field];
  if (field === 'public_url') return originOf(value) ? '' : URL_RULE;
  if (!unit || forever && value === 0 || Number.isInteger(value) && value >= min && value <= max) return '';
  return forever ? `Enter 0, or a whole number from ${min} to ${max}.` : `Enter a whole number from ${min} to ${max}.`;
}
function hubSaid(field, value){
  if (field === 'allow_private_targets') return value ? 'on' : 'off';
  if (field === 'enrollment_token_ttl_seconds') return LIFETIMES.find(([seconds]) => seconds === value)?.[1] ?? `${value} seconds`;
  return value === null || value === '' ? 'empty' : String(value);
}

const span = seconds => seconds < 60 ? `${seconds} s` : `${Math.floor(seconds / 60)} min${seconds % 60 ? ` ${seconds % 60} s` : ''}`;
function paceFacts(raw){
  const pace = hubValue('agent_interval_seconds', raw);
  if (hubProblem('agent_interval_seconds', pace)) return ['—', '—', '—'];
  return [span(3 * pace), fmtN(Math.round(86400 / pace)), span(20 * pace)];
}

function hubUnderHTML(field){
  const error = HS.errors[field];
  return html`${error ? html`<p class="m-ferr" role="alert" id="hub-${field}-err">${error}</p>` : ''}${movedUnder(field) ? html`<p class="warn-ink hub-under">Changed meanwhile to <bdi>${hubSaid(field, stored(field))}</bdi>. Saving replaces it.</p>` : ''}`;
}
const hubAria = field => html`aria-describedby="hub-${field}-say${HS.errors[field] ? ` hub-${field}-err` : ''}" ${HS.errors[field] ? html`aria-invalid="true"` : ''}`;
const hubLabelHTML = field => html`<div class="set-lbl"><label for="hub-${field}"><b>${HUB_FIELDS[field].label}</b></label><span id="hub-${field}-say">${HUB_FIELDS[field].say}</span>${hubUnderHTML(field)}</div>`;
function hubNumberHTML(field){
  return html`<div class="hub-row">${hubLabelHTML(field)}<span class="m-num"><input class="m-inp" id="hub-${field}" data-hub-f="${field}" inputmode="numeric" autocomplete="off" value="${shown(field)}" ${hubAria(field)}><span class="m-u">${HUB_FIELDS[field].unit}</span></span></div>`;
}
const HUB_CONTROLS = {
  public_url(){
    const saved = stored('public_url'), here = location.origin;
    return html`<div class="hub-row col">${hubLabelHTML('public_url')}
      <input class="m-inp mono" id="hub-public_url" data-hub-f="public_url" type="url" value="${shown('public_url')}" autocomplete="off" ${AS_TYPED} ${hubAria('public_url')}>
      ${!saved ? html`<p class="warn-ink hub-under">Not set: Add host cannot make a command.</p>` : saved !== here ? html`<p class="warn-ink hub-under">This page is at <bdi class="mono">${here}</bdi>, not at the public URL, so the hub may refuse to save from here.</p>` : ''}
      <p class="m-note">A mistyped address can be put right on the hub machine: ${recoveryLink('how')}.</p></div>`;
  },
  timezone(){
    const value = shown('timezone');
    return html`<div class="hub-row col">${hubLabelHTML('timezone')}
      <select class="m-inp mono" id="hub-timezone" data-hub-f="timezone" ${hubAria('timezone')}>${(ZONES.includes(value) ? ZONES : [value, ...ZONES]).map(z => html`<option ${z === value ? html`selected` : ''}>${z}</option>`)}</select></div>`;
  },
  agent_interval_seconds(){
    const value = shown('agent_interval_seconds'), [silent, rows, outage] = paceFacts(value);
    return html`<div class="hub-row col">${hubLabelHTML('agent_interval_seconds')}
      <div class="hub-pace"><div class="seg" role="group" aria-label="Suggested paces">${PACES.map(([pace, name]) => html`<button type="button" class="btn" data-act="hubpace" data-arg="${pace}" aria-pressed="${String(value) === String(pace)}">${name}</button>`)}</div>
      <span class="m-num"><input class="m-inp" id="hub-agent_interval_seconds" data-hub-f="agent_interval_seconds" inputmode="numeric" autocomplete="off" value="${value}" ${hubAria('agent_interval_seconds')}><span class="m-u">s</span></span></div>
      <dl class="hub-facts"><div><dt>A server is shown silent after</dt><dd id="hub-silent">${silent}</dd></div><div><dt>Rows per server per day</dt><dd id="hub-rows">${rows}</dd></div><div><dt>Hub outage an agent holds</dt><dd id="hub-outage">${outage}</dd></div></dl></div>`;
  },
  enrollment_token_ttl_seconds(){
    const value = shown('enrollment_token_ttl_seconds');
    return html`<div class="hub-row col"><div class="set-lbl"><b id="hub-ttl-label">${HUB_FIELDS.enrollment_token_ttl_seconds.label}</b><span>${HUB_FIELDS.enrollment_token_ttl_seconds.say}</span>${hubUnderHTML('enrollment_token_ttl_seconds')}</div>
      <div class="seg" role="group" aria-labelledby="hub-ttl-label">${LIFETIMES.map(([seconds, name]) => html`<button type="button" class="btn" data-act="hubttl" data-arg="${seconds}" aria-pressed="${value === seconds}">${name}</button>`)}</div></div>`;
  },
  allow_private_targets(){
    return html`<div class="hub-row col"><label class="m-chk"><input type="checkbox" id="hub-allow_private_targets" data-hub-f="allow_private_targets" ${shown('allow_private_targets') ? html`checked` : ''} ${hubAria('allow_private_targets')}><span>${HUB_FIELDS.allow_private_targets.label}</span></label>
      <div class="set-lbl"><span id="hub-allow_private_targets-say">${HUB_FIELDS.allow_private_targets.say}</span>${hubUnderHTML('allow_private_targets')}</div></div>`;
  },
  on_call_label(){
    return html`<div class="hub-row col">${hubLabelHTML('on_call_label')}<input class="m-inp" id="hub-on_call_label" data-hub-f="on_call_label" value="${shown('on_call_label')}" maxlength="100" autocomplete="off" ${hubAria('on_call_label')}></div>`;
  },
};
const sectionDirty = section => !!Object.keys(hubChanges(section.fields)).length && !HS.saving.has(section.key);
function hubSectionHTML(section){
  const busy = HS.saving.has(section.key);
  return html`<section class="set-sec"><h2>${section.title}</h2>${section.note ? html`<p class="mu bk-note">${section.note}</p>` : ''}<form class="hub-form" data-hub="${section.key}" novalidate>
    ${section.fields.map(f => (HUB_CONTROLS[f] ?? (() => hubNumberHTML(f)))())}
    <button type="submit" class="ghost primary btn u-run" id="hub-save-${section.key}" data-hub-save aria-label="Save ${section.title.toLowerCase()}" aria-busy="${busy}" ${sectionDirty(section) ? '' : html`data-held="1" aria-disabled="true"`}><span aria-hidden="${busy}">Save</span><span aria-hidden="${!busy}">Saving…</span></button></form></section>`;
}
function hubElsewhereHTML(){
  const {quiet_enabled, quiet_start: start, quiet_end: end, digest_time: digest, heartbeat_url_set: beat, heartbeat_needs_reentry: lost} = hubSettings();
  return html`<section class="set-sec"><h2>Set in Alert rules</h2>
    <div class="set-row"><div class="set-lbl"><b>Quiet hours and daily summary</b><span>${quiet_enabled && start !== end ? `Quiet from ${start} to ${end}, summary at ${digest}.` : 'Quiet hours are off.'}</span></div><button class="ghost btn" data-act="qedit" aria-label="Edit quiet hours and daily summary">Edit</button></div>
    <div class="set-row"><div class="set-lbl"><b>Heartbeat</b><span>${lost ? html`<span class="warn-ink">The saved URL cannot be read.</span>` : beat ? 'A URL is saved.' : 'No URL saved, so nobody is told if this hub dies.'}</span></div><button class="ghost btn" data-act="hbopen" aria-label="Open the heartbeat">Open</button></div></section>`;
}
const hubHeadHTML = () => html`<header class="set-head"><div><h1>Hub</h1><p>These apply to the hub and to everyone who uses it.</p></div></header>`;
const hubParts = () => [['hub-tabs', settingsTabsHTML], ['hub-head', hubHeadHTML], ...HUB_SECTIONS.map(s => [`hub-${s.key}`, () => hubSectionHTML(s)]), ['hub-elsewhere', hubElsewhereHTML]];
function drawHub(view){
  if (hubSettings().agent_interval_seconds === undefined) return setHTML(view, html`<div class="settings"><div class="set-wrap">${settingsTabsHTML()}${hubHeadHTML()}<p class="mu">${STORE.state.error?.message ?? 'Loading…'}</p></div></div>`);
  for (const field in HS.draft) if (stored(field) !== HS.base[field] && sameAsStored(field)) delete HS.draft[field];
  if (!view.querySelector('.hubset')) setHTML(view, html`<div class="settings hubset"><div class="set-wrap">${hubParts().map(([id]) => html`<div id="${id}"></div>`)}</div></div>`);
  for (const [id, part] of hubParts()){
    const box = document.getElementById(id), next = part();
    if (HS.drawn.get(box) === String(next)) continue;
    HS.drawn.set(box, String(next));
    setHTML(box, next);
  }
}

function hubEdit(field, value){
  if (!(field in HS.draft)) HS.base[field] = stored(field);
  HS.draft[field] = value;
  delete HS.errors[field];
}
function hubTyped(input){
  const field = input.dataset.hubF, was = movedUnder(field);
  hubEdit(field, input.type === 'checkbox' ? input.checked : input.value);
  if (movedUnder(field) !== was) return render();
  document.getElementById(`hub-${field}-err`)?.remove();
  input.removeAttribute('aria-invalid');
  input.setAttribute('aria-describedby', `hub-${field}-say`);
  if (field === 'agent_interval_seconds'){
    paceFacts(input.value).forEach((fact, i) => document.getElementById(['hub-silent', 'hub-rows', 'hub-outage'][i]).textContent = fact);
    const paces = input.closest('.hub-pace').querySelector('.seg');
    paces.querySelectorAll('button').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.arg === input.value.trim())));
    placePill(paces, 'live');
  }
  const section = HUB_SECTIONS.find(s => s.fields.includes(field)), save = document.getElementById(`hub-save-${section.key}`);
  if (sectionDirty(section) === !!save.dataset.held){
    if (save.dataset.held){ delete save.dataset.held; save.removeAttribute('aria-disabled'); }
    else { save.dataset.held = '1'; save.setAttribute('aria-disabled', 'true'); }
    delete save.dataset.why;
    syncReadOnly();
  }
  HS.drawn.set(document.getElementById(`hub-${section.key}`), String(hubSectionHTML(section)));
}

const listed = items => html`<ul class="hub-list">${items.slice(0, LISTED).map(i => html`<li>${i}</li>`)}${items.length > LISTED ? html`<li>and ${items.length - LISTED} more</li>` : ''}</ul>`;
const url = value => html`<bdi class="mono">${value}</bdi>`;
function addressNotice(next){
  const old = stored('public_url'), to = originOf(next), here = location.origin, back = old || here;
  const scheme = !!old && old.split(':')[0] !== to.split(':')[0];
  return html`${listed([
    html`Browsers can then sign in and change things only from ${url(to)}.`,
    ...old ? [html`Servers already enrolled keep reporting to ${url(old)}. If that stops working, change hub_url on each of them.`] : [],
    ...scheme ? ['Everyone is signed out, you included.'] : [],
  ])}
    ${to === here ? '' : html`<p class="m-warn">This page is at ${url(here)}, so it stops saving as soon as you confirm. Open ${url(to)} afterwards.</p>`}
    ${to.startsWith('http:') ? html`<p class="m-warn">Over plain http, passwords and agent tokens travel unencrypted.</p>` : ''}
    <p class="m-note">If the new address turns out wrong, run this on the hub machine to go back.</p>
    <pre class="m-code">sudo systemctl stop hostwatch-hub
sudo -u hostwatch hw public-url set ${back}
sudo systemctl start hostwatch-hub</pre>
    <p class="m-note">With Docker, in the folder of compose.yaml:</p>
    <pre class="m-code">docker compose stop hub
docker compose run --rm --no-deps hub public-url set ${back}
docker compose start hub</pre>
    <p class="m-note">${recoveryLink('Other ways back')}</p>`;
}
const hoursSaid = minutes => [[Math.floor(minutes / 60), 'hour'], [minutes % 60, 'minute']].filter(([n]) => n).map(([n, unit]) => `${n} ${unit}${n === 1 ? '' : 's'}`).join(' ');
async function zoneNotice(next){
  const [backup, windows] = await Promise.all([hubGet('/backups/settings'), pages(hubGet, '/maintenance-windows')]);
  const {quiet_enabled, quiet_start: start, quiet_end: end, digest_time: digest} = hubSettings();
  const on = windows.filter(w => w.enabled), quiet = quiet_enabled && start !== end;
  const moving = [
    ...backup.enabled ? [`Nightly backup at ${backup.schedule_time}`] : [],
    ...quiet ? [`Quiet hours from ${start} to ${end}`, `Daily summary at ${digest}`] : [],
    ...on.filter(w => w.kind === 'weekly').map(w => `Maintenance “${w.name}”, ${w.weekdays.map(d => DAY_NAMES[d]).join(', ')} at ${w.start_time}`),
  ];
  const now = hubNow(), later = Math.round((wallTime(now, stored('timezone')) - wallTime(now, next)) / 60000);
  return html`${moving.length ? html`<p>These keep their clock time and are read in ${url(next)}:</p>${listed(moving)}
    <p class="m-info">${later ? `Each then happens ${hoursSaid(Math.abs(later))} ${later > 0 ? 'later' : 'earlier'} than it would today.` : 'Both zones show the same time today, so nothing moves now; summer time can differ later.'}</p>`
    : html`<p>No nightly backup, quiet hours or weekly maintenance window is on, so only the times on screen change.</p>`}
    ${on.some(w => w.kind === 'once') ? html`<p class="m-note">One-off maintenance windows stay at the same moment.</p>` : ''}`;
}
const privateAddress = address => !!address && refusedAs('http', address.includes('://') ? address : `http://${address.includes(':') ? `[${address}]` : address}`) === 'private';
async function privateNotice(){
  const [checks, channels, backup] = await Promise.all([pages(hubGet, '/checks'), pages(hubGet, '/channels'), hubGet('/backups/settings')]);
  const named = (kind, name, address) => html`${kind} <b><bdi>${name}</bdi></b> ${url(address)}`;
  const stops = [
    ...checks.filter(c => refusedAs(c.type, c.target) === 'private').map(c => named(c.paused ? 'Paused check' : 'Check', c.name, c.target)),
    ...channels.filter(c => c.enabled).map(c => [c, c.config?.base_url ?? c.config?.url_host]).filter(([, address]) => privateAddress(address)).map(([c, address]) => named('Channel', c.name, address)),
    ...backup.s3_enabled && privateAddress(backup.s3_endpoint) ? [named('Backup copies to', backup.s3_bucket, backup.s3_endpoint)] : [],
  ];
  return html`${stops.length ? html`<div class="m-warn"><b>These stop working:</b>${listed(stops)}</div>` : html`<p>No check, channel or S3 target with a private address was found.</p>`}
    <p class="m-note">A name that points into your network cannot be told from here: what uses one stops too.${hubSettings().heartbeat_url_set ? ' The hub never shows the heartbeat URL: if it is on your network, those calls stop.' : ''}</p>`;
}
const loweredFields = changes => Object.keys(changes).filter(f => f.startsWith('retention_') && changes[f] !== 0 && (stored(f) === 0 || changes[f] < stored(f)));
function hubNotices(changes){
  const lowered = loweredFields(changes), moved = Object.keys(changes).filter(movedUnder);
  return [
    ...'public_url' in changes ? [() => addressNotice(changes.public_url)] : [],
    ...'timezone' in changes ? [() => zoneNotice(changes.timezone)] : [],
    ...changes.allow_private_targets === false ? [privateNotice] : [],
    ...lowered.length ? [() => html`<div class="m-warn"><b>This deletes data for good, at the next cleanup:</b>${listed(lowered.map(f => `${HUB_FIELDS[f].label} older than ${changes[f]} ${HUB_FIELDS[f].unit}. Kept ${stored(f) === 0 ? 'forever' : `${stored(f)} ${HUB_FIELDS[f].unit}`} now.`))}</div>`] : [],
    ...moved.length ? [() => listed(moved.map(f => html`${HUB_FIELDS[f].label} was changed meanwhile to <bdi>${hubSaid(f, stored(f))}</bdi>. Saving replaces it.`))] : [],
  ];
}
function hubConfirm(section, changes, notices){
  const ui = sheet('Save these changes?', `${section.title}: this is what happens.`);
  let blocks = [];
  loadInto(ui, async () => { blocks = await Promise.all(notices.map(notice => notice())); }, () => {
    ui.paint(html`${blocks}<div class="m-foot"><span class="sp"></span><button class="ghost btn" id="hub-no">Cancel</button><button class="ghost primary btn" id="hub-yes">Save</button></div>`, '#hub-no');
    ui.$('#hub-no').onclick = closeModal;
    ui.$('#hub-yes').onclick = () => { closeModal(); sendHubChanges(section, changes); };
  });
}

const HUB_SAVED = {
  public_url_differs_from_this_page: next => `Open ${next} now: this page can no longer save.`,
  public_url_changed_agents_keep_old_url: () => 'Servers already enrolled keep the old address.',
  public_url_not_https: () => 'It is plain http, so passwords and tokens travel unencrypted.',
  timezone_changed_schedules_shift: () => 'Schedules now run by the new zone.',
};
async function sendHubChanges(section, changes){
  if (HS.saving.has(section.key) || readOnly()) return;
  const sent = Object.fromEntries(Object.keys(changes).map(f => [f, HS.draft[f]]));
  HS.saving.add(section.key);
  render();
  try {
    const {settings, warnings} = await STORE.request('PATCH', '/hub/settings', changes);
    STORE.state.settings = settings;
    for (const field in sent){
      if (HS.draft[field] === sent[field]) delete HS.draft[field];
      else HS.base[field] = stored(field);
    }
    HS.saving.delete(section.key);
    if (warnings.includes('sessions_revoked_log_in_again')){
      signInNote = `The public URL moved between http and https, so everyone has to sign in again, at ${settings.public_url}.`;
      return STORE.signedOut();
    }
    const said = Object.keys(HUB_SAVED).filter(w => warnings.includes(w)).map(w => HUB_SAVED[w](settings.public_url));
    toast(['Saved.', ...said].join(' '), {duration: warnings.includes('public_url_differs_from_this_page') ? 30000 : said.length ? 8000 : 3600});
    STORE.refresh(['settings', 'hub']);
  } catch (error) {
    HS.saving.delete(section.key);
    const fields = (error.fields ?? []).filter(f => f.field in changes);
    for (const f of fields) HS.errors[f.field] = f.message;
    if (!fields.length) showError(error);
  }
  render();
  document.querySelector(`[data-hub="${section.key}"] [aria-invalid=true]`)?.focus();
}
function hubSave(section){
  const changes = hubChanges(section.fields);
  if (HS.saving.has(section.key) || readOnly() || !Object.keys(changes).length) return;
  for (const [field, value] of Object.entries(changes)){
    const problem = hubProblem(field, value);
    if (problem) HS.errors[field] = problem;
  }
  if (section.fields.some(f => HS.errors[f])){
    render();
    return document.querySelector(`[data-hub="${section.key}"] [aria-invalid=true]`)?.focus();
  }
  const notices = hubNotices(changes);
  return notices.length ? hubConfirm(section, changes, notices) : sendHubChanges(section, changes);
}

Object.assign(ACT, {
  setpage: section => go('#/settings/' + section),
  hubpace: pace => { hubEdit('agent_interval_seconds', pace); render(); },
  hubttl: seconds => { hubEdit('enrollment_token_ttl_seconds', Number(seconds)); render(); },
});
document.addEventListener('input', e => { if (e.target.dataset?.hubF) hubTyped(e.target); });
document.addEventListener('submit', e => {
  const section = HUB_SECTIONS.find(s => s.key === e.target.dataset?.hub);
  if (!section) return;
  e.preventDefault();
  hubSave(section);
});
