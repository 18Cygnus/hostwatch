let gateScreen = '', signInNote = '', wasSignedIn = false, onStepBack = null;
const GATE_TITLES = {setup: 'Set up', login: 'Sign in', invite: 'Invite', 404: 'Page not found', 410: 'Link'};
const ERROR_PAGES = {
  404: ['Page not found', 'There is nothing at this address.', 'Open hostwatch'],
  410: ['This link does not work', 'Open the whole link you were sent again. If that does not help, the invite has expired or was already used: ask the admin for a new link.', 'Go to sign-in'],
};
const SETUP_SAYS = {
  invalid_setup_code: 'That code did not work. It may be wrong, expired or cancelled. Copy the newest code from the hub log. For a new one, restart the hub.',
  origin_mismatch: 'The hub did not accept this address. Behind a proxy, add its address to the hub’s trusted_proxies setting, make it pass Host and X-Forwarded-Proto, then restart the hub.',
  rate_limited: 'Too many attempts from this address.',
};
const LOOPBACK_WARNING = html`Other machines cannot reach this address, it only works on the hub machine. Use one they can open, such as <code>https://hub.example.net</code> or <code>http://192.168.1.5:8080</code>.`;
const WRONG_ADDRESS = html`This is not the hub’s public URL, so the hub refuses sign-in and changes from here. Open hostwatch at its public URL.<br>Is that address wrong? On the hub machine, stop the hub and run:${commandBox(`sudo -u hostwatch hw public-url set ${location.origin}`)}Then start it again. For Docker, and for a way without a restart, see <a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#a-mistyped-public-url" target="_blank" rel="noopener noreferrer">A mistyped public URL</a>.`;
const LOGIN_SAYS = {
  invalid_credentials: 'Email or password is wrong.',
  origin_mismatch: WRONG_ADDRESS,
  rate_limited: 'Too many attempts. A correct password is also refused until the wait ends.',
};
const INVITE_SAYS = {
  email_taken: html`An account with this email already exists. <a href="/">Sign in</a>, or ask the admin for an invite to another address.`,
  origin_mismatch: 'This page is not at the address of this hub. Open the invite link exactly as it was sent to you.',
  rate_limited: 'Too many attempts from this address.',
};

const gateBox = () => document.getElementById('gate');
const gateCard = body => html`<div class="gate-card" data-grow="gate"><div class="brand">${markHTML()}<b>hostwatch</b></div>${body}</div>`;
const gateField = ({name, label, type = 'text', complete = 'off', value = '', hint = ''}) => html`<div class="m-sec">
  <label class="m-lbl" for="g-${name}">${label}</label>
  <input class="m-inp" id="g-${name}" name="${name}" type="${type}" value="${value}" autocomplete="${complete}">
  ${type === 'password' ? html`<button type="button" class="gate-show" data-show="g-${name}">Show</button>` : ''}
  ${type === 'url' ? html`<code hidden></code>` : ''}
  ${hint ? html`<p>${hint}</p>` : ''}</div>`;
const gateForm = (body, button) => html`<form method="post" novalidate>${body}<div class="gate-msg"></div><p class="gate-wait"></p><button type="submit" class="ghost primary gate-wide">${button}</button></form>`;
const say = (form, message, tone = 'err') => setHTML(form.querySelector('.gate-msg'), message ? html`<div class="m-${tone}" role="alert">${message}</div>` : '');

function onSubmit(form, label, says, work){
  form.addEventListener('submit', async e => {
    e.preventDefault();
    const button = form.querySelector('[type=submit]'); if (button.disabled) return;
    const text = button.textContent, inputs = form.querySelectorAll('input');
    say(form, '');
    button.disabled = true; button.textContent = label; inputs.forEach(i => i.readOnly = true);
    try { await work(); }
    catch (error) { refused(error, form, says); }
    finally { button.textContent = text; inputs.forEach(i => i.readOnly = false); button.disabled = Number(form.dataset.lockedUntil) > Date.now(); }
  });
}

function refused(error, form, says){
  if (error.code === 'setup_completed') return alreadySetUp();
  if (error.code === 'invalid_setup_code' && onStepBack) return onStepBack(1, says.invalid_setup_code);
  if (error.code === 'rate_limited') return lockOut(form, says.rate_limited, error.retryAfter || 60);
  const loose = error.fields.filter(f => !form.elements.namedItem(f.field));
  [...error.fields].reverse().forEach(f => { const named = form.elements.namedItem(f.field), input = named?.type === 'hidden' ? named.parentElement.querySelector('.msel-btn') : named; if (input) fieldErr(input, f.message); });
  if (loose.length) say(form, loose[0].message);
  else if (!error.fields.length) say(form, says[error.code] ?? (error.status >= 500 && error.status !== 503 ? `${error.message} Try again, or check the hub log.` : error.message));
}

function lockOut(form, message, seconds){
  const until = Date.now() + seconds * 1000, button = form.querySelector('[type=submit]'), wait = form.querySelector('.gate-wait');
  form.dataset.lockedUntil = until;
  say(form, message, 'warn');
  const email = form.elements.namedItem('email');
  const unlock = () => { clearInterval(timer); email?.removeEventListener('input', unlock); delete form.dataset.lockedUntil; button.disabled = false; wait.textContent = ''; say(form, ''); };
  const tick = () => {
    const left = Math.ceil((until - Date.now()) / 1000);
    if (left > 0 && wait.isConnected) wait.textContent = `Try again in ${left < 60 ? `${left} s` : `${Math.floor(left / 60)} min ${left % 60} s`}.`;
    else unlock();
  };
  email?.addEventListener('input', unlock);
  const timer = setInterval(tick, 1000); tick();
}

function alreadySetUp(){
  signInNote = 'This hub is already set up. Sign in.';
  STORE.signedOut();
}

function addressRisks(text){
  let url; try { url = new URL(text); } catch { return {insecure: false, loopback: false}; }
  const host = url.hostname.replace(/^\[|\]$/g, ''), ipv4 = /^\d+(\.\d+){3}$/.test(host);
  const loopback = host === 'localhost' || host === '::1' || ipv4 && host.startsWith('127.');
  const local = loopback || /^f[cd][0-9a-f]{2}:/.test(host)
    || ipv4 && /^(10|192\.168|172\.(1[6-9]|2\d|3[01])|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7]))\./.test(host);
  return {insecure: url.protocol === 'http:' && !local, loopback};
}

function recoveryStep({delivery, recovery_key: key, key_id: id}){
  const shown = delivery === 'shown';
  return html`<h1 tabindex="-1">${shown ? 'Save your recovery key' : 'Store your recovery key'}</h1>
    <p>hostwatch encrypts the secrets it stores with this key. The key is not stored in the database, and a hub on a new machine needs it to read them.</p>
    ${shown ? html`${copyBox(html`<code class="m-code gate-key">${key}</code>`)}
      <div class="gate-row"><button type="button" class="ghost" data-copy>Copy key</button>${onIosHomeScreen() ? '' : html`<button type="button" class="ghost" data-save>Download</button>`}</div>
      <p>Put it in a password manager now. ${onIosHomeScreen() ? 'To save it as a file, open hostwatch in Safari. ' : ''}${commandsHTML('Later, `sudo -u hostwatch hw master-key show` on the hub machine prints it again.')}</p>`
    : html`<p class="m-warn">This page is not on HTTPS, so the key is not sent to the browser.</p>
      <p>${commandsHTML('Run `sudo -u hostwatch hw master-key show` on the hub machine and store what it prints in a password manager. If the hub runs in Docker, run `docker compose exec hub /hw master-key show` instead.')}</p>`}
    <p>Key ID <code>${id}</code></p>
    ${gateForm(html`<label class="m-chk"><input type="checkbox">${shown ? 'I saved the recovery key in a password manager.' : 'I stored the recovery key from the hub machine.'}</label>`, 'Continue')}`;
}

function wireRecovery(section, key){
  const box = section.querySelector('[type=checkbox]'), next = section.querySelector('[type=submit]');
  next.disabled = true;
  box.addEventListener('change', () => next.disabled = !box.checked);
  section.querySelector('[data-copy]')?.addEventListener('click', e => {
    const button = e.currentTarget, select = () => getSelection().selectAllChildren(section.querySelector('.gate-key'));
    if (!navigator.clipboard) return select();
    navigator.clipboard.writeText(key).then(() => saidIn(button, 'Copied', 2000), select);
  });
  section.querySelector('[data-save]')?.addEventListener('click', () => {
    const link = document.createElement('a');
    link.href = URL.createObjectURL(new Blob([key + '\n'], {type: 'text/plain'}));
    link.download = 'hostwatch-recovery-key.txt';
    link.click();
    URL.revokeObjectURL(link.href);
  });
}

function setupPage(el){
  const suggested = STORE.state.setup?.suggested_public_url ?? '', zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const zones = [...new Set([zone, 'UTC', ...Intl.supportedValuesOf('timeZone')])];
  let code = '', reached = 1, recovery;
  setHTML(el, gateCard(html`<div><div class="gate-steps" aria-hidden="true"><b></b><b></b><b></b></div><p class="gate-step"></p></div>
    <section data-step="1">
      <h1>Set up hostwatch</h1>
      <p>Enter the setup code from the hub log. It proves you control the machine this hub runs on.</p>
      ${gateForm(html`${gateField({name: 'setup_code', label: 'Setup code', hint: '12 characters, valid for 60 minutes.'})}
        <div class="m-info">It is in the hub log, on the line with <code>setup_code=</code>. ${commandsHTML('With systemd, run `sudo journalctl -u hostwatch-hub --no-pager`; with Docker, `docker compose logs hub`. For a new code, run `sudo systemctl restart hostwatch-hub`.')}</div>`, 'Continue')}
    </section>
    <section data-step="2" hidden></section>
    <section data-step="3" hidden>
      <h1>Create the first admin</h1>
      <p>This account can change everything.</p>
      ${gateForm(html`${gateField({name: 'email', label: 'Email', type: 'email', complete: 'username'})}
        ${gateField({name: 'display_name', label: 'Display name', complete: 'name'})}
        ${gateField({name: 'password', label: 'Password', type: 'password', complete: 'new-password', hint: '12 to 128 characters.'})}
        ${gateField({name: 'public_url', label: 'Public URL of this hub', type: 'url', value: suggested, hint: 'The address your servers use to reach this hub. Every agent stores it, so choose one that will not change. No domain? Tailscale HTTPS, Cloudflare Tunnel, dynamic DNS or your provider’s URL work.'})}
        <p class="m-warn gate-loopback" hidden>${LOOPBACK_WARNING}</p>
        <p class="m-warn gate-http" hidden>This address uses http://. Passwords and agent tokens would travel unencrypted. Put the hub behind HTTPS, or continue if this is a trial on a network you trust.</p>
        <div class="m-sec"><label class="m-lbl" id="g-timezone-lbl" for="g-timezone">Time zone</label>${hwSelectHTML('g-timezone-box', zones.map(z => ({value: z, label: z})), zone, '', {search: 'Search time zones', input: 'timezone', attrs: html`id="g-timezone" aria-labelledby="g-timezone-lbl g-timezone-box-v"`})}<p>hostwatch shows times in this time zone.</p></div>`, 'Create admin and sign in')}
    </section>`));
  const [first, second, third] = el.querySelectorAll('[data-step]');
  const show = (wanted, message) => {
    const n = Math.min(wanted, reached);
    easeBox(el.querySelector('.gate-card'));
    [first, second, third].forEach((section, i) => section.hidden = i !== n - 1);
    setHTML(second, n === 2 ? recoveryStep(recovery) : '');
    if (n === 2){
      wireRecovery(second, recovery.recovery_key);
      onSubmit(second.querySelector('form'), 'Continue', SETUP_SAYS, async () => advance(3));
    }
    el.querySelectorAll('.gate-steps b').forEach((bar, i) => bar.className = i < n ? 'on' : '');
    el.querySelector('.gate-step').textContent = `Step ${n} of 3 · ${['Setup code', 'Recovery key', 'Admin account'][n - 1]}`;
    if (message) say(first.querySelector('form'), message);
    [first.querySelector('input'), second.querySelector('h1'), third.querySelector('input')][n - 1].focus({preventScroll: true});
  };
  const advance = n => { reached = n; history.pushState({step: n}, ''); show(n); };
  onStepBack = (n, message) => { if (message) reached = n; show(n, message); };
  history.replaceState({step: 1}, '');

  const codeInput = first.querySelector('input'), codeButton = first.querySelector('[type=submit]');
  codeInput.placeholder = 'XXXX-XXXX-XXXX'; codeInput.classList.add('mono'); codeInput.spellcheck = false; codeInput.autocapitalize = 'characters'; codeInput.setAttribute('autocorrect', 'off'); codeInput.setAttribute('enterkeyhint', 'go');
  codeButton.disabled = true;
  codeInput.addEventListener('input', () => codeButton.disabled = !codeInput.value.trim() || Number(first.querySelector('form').dataset.lockedUntil) > Date.now());
  onSubmit(first.querySelector('form'), 'Checking…', SETUP_SAYS, async () => {
    code = codeInput.value;
    recovery = await STORE.client.request('POST', '/setup/recovery-key', {setup_code: code});
    advance(2);
  });

  const admin = third.querySelector('form'), url = admin.elements.namedItem('public_url');
  url.classList.add('mono');
  const warn = () => {
    const full = url.parentElement.querySelector('code');
    full.textContent = url.value;
    full.hidden = url.scrollWidth <= url.clientWidth;
    const {insecure, loopback} = addressRisks(url.value);
    admin.querySelector('.gate-http').hidden = !insecure;
    admin.querySelector('.gate-loopback').hidden = !loopback;
  };
  url.addEventListener('input', warn); new ResizeObserver(warn).observe(url); warn();
  onSubmit(admin, 'Creating account…', SETUP_SAYS, async () => {
    const body = {setup_code: code, recovery_key_saved: true, ...Object.fromEntries(new FormData(admin))};
    await STORE.client.bootstrap(body);
    signedUp(el, new URL(body.public_url).origin);
  });
  show(1);
}

function signedUp(el, origin){
  onStepBack = null;
  history.replaceState(null, '', '/' + location.hash);
  if (origin === location.origin){
    signInNote = 'Your account is ready. Sign in.';
    return STORE.load();
  }
  setHTML(el, gateCard(html`<h1 tabindex="-1">Admin account created</h1>
    <p>Open hostwatch at its public URL and sign in there.</p>
    ${copyBox(html`<code class="m-code">${origin}</code>`)}
    <a class="ghost primary gate-wide">Open hostwatch</a>
    <p>If it does not open, check that the address reaches this hub.</p>`));
  el.querySelector('a').href = origin;
  el.querySelector('h1').focus();
}

function loginPage(el){
  setHTML(el, gateCard(html`<h1>Sign in</h1>
    ${signInNote ? html`<p role="status">${signInNote}</p>` : ''}
    ${gateForm(html`${gateField({name: 'email', label: 'Email', type: 'email', complete: 'username'})}${gateField({name: 'password', label: 'Password', type: 'password', complete: 'current-password'})}`, 'Sign in')}`));
  const form = el.querySelector('form');
  onSubmit(form, 'Signing in…', LOGIN_SAYS, async () => {
    const {email, password} = Object.fromEntries(new FormData(form));
    const missing = ['email', 'password'].filter(f => !form.elements.namedItem(f).value).map(field => ({field, message: `Enter your ${field}.`}));
    if (missing.length) throw {fields: missing};
    await STORE.login(email, password);
    if (!STORE.state.me && STORE.state.phase !== 'failed') say(form, 'Signed in, but this browser did not keep the session. Open hostwatch at its https:// address.');
  });
  form.elements.namedItem('email').focus();
}

function invitePage(el){
  const token = new URLSearchParams(location.hash.slice(1)).get('token');
  history.replaceState(null, '', '/invite');
  if (!token) return openGate(410);
  const title = html`<h1>You are invited to hostwatch</h1>`;
  const check = async () => {
    setHTML(el, gateCard(html`${title}<div class="gate-checking" role="status" aria-label="Checking the invite"><span class="sk-b"></span><span class="sk-b"></span></div>`));
    const card = el.firstElementChild;
    try {
      const invite = await STORE.client.request('POST', '/invites/preview', {token});
      if (card.isConnected) inviteForm(el, title, token, invite);
    } catch (error) {
      if (!card.isConnected) return;
      if (error.code === 'invite_gone') return openGate(410);
      setHTML(el, gateCard(html`${title}<p class="m-err" role="alert">${INVITE_SAYS[error.code] ?? error.message}</p><button type="button" class="ghost primary gate-wide">Try again</button>`));
      el.querySelector('button').addEventListener('click', check);
    }
  };
  check();
}

function inviteForm(el, title, token, {role, email, expires_at: expires}){
  const until = new Intl.DateTimeFormat('en-GB', {day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit'}).format(Date.parse(expires));
  setHTML(el, gateCard(html`${title}<p>Role: ${role}. Valid until ${until}.${email ? html`<br>Your account: <code>${email}</code>` : ''}</p>
    ${gateForm(html`${gateField({name: 'display_name', label: 'Display name', complete: 'name'})}
      ${email ? html`<input type="email" name="username" autocomplete="username" value="${email}" readonly hidden>`
        : gateField({name: 'email', label: 'Email', type: 'email', complete: 'username'})}
      ${gateField({name: 'password', label: 'Password', type: 'password', complete: 'new-password', hint: '12 to 128 characters.'})}`, 'Create account')}`));
  const form = el.querySelector('form');
  onSubmit(form, 'Creating account…', INVITE_SAYS, async () => {
    const {username, ...fields} = Object.fromEntries(new FormData(form));
    try { await STORE.client.request('POST', '/invites/accept', {token, ...fields}); }
    catch (error) {
      if (error.code === 'invite_gone') return openGate(410);
      throw error;
    }
    await new Promise(() => location.replace('/'));
  });
  form.querySelector('input').focus();
}

function errorPage(el, status){
  const [title, text, action] = ERROR_PAGES[status];
  setHTML(el, gateCard(html`<h1>${title}</h1><p>${text}</p><a class="ghost primary gate-wide" href="/">${action}</a>`));
}

function openGate(screen){
  const el = gateBox(), was = gateScreen;
  gateScreen = screen; onStepBack = null;
  closeSelectMenus();
  el.hidden = !screen;
  if (screen) document.body.dataset.gate = screen; else delete document.body.dataset.gate;
  setHTML(el, '');
  if (!screen){
    if (['/setup', '/login'].includes(location.pathname)) history.replaceState(null, '', '/' + location.hash);
    if (was) document.getElementById('view').focus({preventScroll: true});
    return;
  }
  closeModal({instant: true});
  if (screen === 'setup') setupPage(el);
  else if (screen === 'login') loginPage(el);
  else if (screen === 'invite') invitePage(el);
  else errorPage(el, screen);
  document.title = `${GATE_TITLES[gateScreen]} · hostwatch`;
}

function openErrorPage(){
  const path = location.pathname;
  if (['/', '/index.html', '/setup', '/login'].includes(path)) return false;
  openGate(path === '/invite' ? 'invite' : path.startsWith('/invite/') ? 410 : 404);
  return true;
}

function syncPublic(){
  const {phase, answered} = STORE.state;
  const shown = answered || phase === 'failed';
  document.querySelector('.app').style.visibility = shown ? '' : 'hidden';
  document.querySelector('.hub-wait').hidden = shown;
  const screen = phase === 'needsSetup' ? 'setup' : phase === 'signedOut' ? 'login' : phase === 'loading' ? gateScreen : '';
  if (screen === 'login' && screen !== gateScreen && !signInNote){
    if (wasSignedIn) signInNote = PP.disabling ? 'Your account is now disabled. Another admin can enable it.' : 'Your session ended. Sign in to continue.';
    else if (location.pathname === '/setup') signInNote = 'This hub is already set up. Sign in.';
    PP.disabling = false;
  }
  if (phase === 'ready'){ wasSignedIn = true; signInNote = ''; }
  if (screen !== gateScreen) openGate(screen);
  if (gateScreen) document.title = `${GATE_TITLES[gateScreen]} · hostwatch`;
  syncBanners();
}

const BACKUPS_LINK = html`<a class="a-link" href="#/settings/backups">Open Backups</a>`;
const HUB_LINK = html`<a class="a-link" href="#/settings/hub">Open Hub settings</a>`;
const LIMIT_LINK = html`<a class="a-link" href="#/settings/hub/max_hosts">Raise the limit</a>`;
const onlyS3Stale = hub => {
  const age = Date.parse(hub.now) - Date.parse(hub.backup?.last_success_at);
  return age >= -3600000 && age <= hub.backup.stale_after_hours * 3600000;
};
const WARNINGS = {
  public_url_not_https: (hub, failed, admin) => ['warn', 'This hub is on plain HTTP.', html`Passwords and agent tokens travel unencrypted. Put it behind HTTPS, then change the public URL to https://. ${admin && !(S.route === 'settings' && settingsSection() === 'hub') ? HUB_LINK : ''}`],
  wake_channels_failing: () => ['crit', 'Wake alerts cannot be delivered.', 'At least one Wake me up rule has no working channel. In Alert rules, add or fix a channel, then send a test.'],
  backup_stale: (hub, failed) => onlyS3Stale(hub)
    ? ['warn', 'Backups to S3 are stale.', html`No backup has reached S3 for more than ${hub.backup.stale_after_hours} hours. ${BACKUPS_LINK}`]
    : ['warn', 'Backups are stale.', html`No successful backup for more than ${hub.backup?.stale_after_hours} hours${failed ? ', and the last one failed.' : '. Check the backup folder and the hub log.'} ${BACKUPS_LINK}`],
  heartbeat_failing: hub => ['warn', 'The heartbeat URL is not answering.', heartbeatProblem(hub.heartbeat?.last_error ?? '')],
  max_hosts_reached: (hub, failed, admin) => ['warn', 'The host limit is reached.', html`New hosts are refused. Delete a host you no longer use, or raise the limit. ${admin ? LIMIT_LINK : ''}`],
  hub_stalling: () => ['warn', 'The hub keeps stalling or restarting.', 'A server that goes down may not be reported until the hub has run for a few minutes without either. Check the memory, load and clock of its machine; the hub log says more.'],
};

const WITHHELD = {
  alert_engine_stalled: 'The alert engine has not finished its work for 2 minutes, so alerts may not be raised.',
  check_scheduler_stalled: 'Uptime checks have not run for 2 minutes.',
  alert_dispatch_stalled: 'Alerts have not been prepared for sending for 2 minutes.',
  notification_sender_stalled: 'Notifications have not been sent for 2 minutes.',
  channels_need_reentry: 'Every notification channel that is turned on needs its settings entered again, so no alert can be delivered.',
  database_failing: 'The hub cannot write or read its database. The disk may be full.',
  data_folder_not_writable: 'The hub cannot write its data folder. The disk may be full or read-only.',
  restarted_repeatedly: 'The hub has restarted or stalled several times in a row, so a server that goes down may not be reported.',
  hub_stalling: 'The hub has stalled or restarted several times in a row, or its clock has jumped, so a server that goes down may not be reported.',
};
const UNTIL = {
  restarted_repeatedly: 'it has run for 5 to 7 minutes without a restart or a stall',
  hub_stalling: 'it has run for 5 to 7 minutes without a stall or a restart',
};

function systemBanners({phase, hub, me, settings, offset, connection}){
  if (phase !== 'ready' || !hub) return [];
  const zone = settings?.timezone ?? 'UTC', now = Date.now() + offset, admin = me.user.role === 'admin';
  const here = S.route === 'backups';
  const channels = S.route === 'alerts' && AL.tab === 'channels';
  const failed = admin && hub.backup?.last_status === 'failed';
  const cut = Date.parse(hub.offline_since), nameless = Date.parse(hub.dns_failing_since);
  const held = WITHHELD[hub.heartbeat?.skipped_reason];
  const banners = (hub.warnings ?? []).filter(w => !(here && w === 'backup_stale' || (channels || cut || nameless) && w === 'heartbeat_failing' || !channels && w === 'hub_stalling' && UNTIL[hub.heartbeat?.skipped_reason])).map(w => WARNINGS[w]?.(hub, failed, admin)).filter(Boolean);
  const day = iso => new Intl.DateTimeFormat('en-GB', {timeZone: zone, day: 'numeric', month: 'short'}).format(Date.parse(iso));
  const time = ms => `${clockText(ms, zone).slice(0, 5)} ${zoneName(zone)}`;
  const since = iso => `since ${now - Date.parse(iso) < 86400000 ? '' : `${day(iso)} `}${time(Date.parse(iso))}`;
  if (cut) banners.unshift(['warn', 'The hub has no internet.', `Nothing outside your network has answered ${since(hub.offline_since)}. Until something does, servers and checks there are not judged and raise no alert.`]);
  else if (nameless) banners.unshift(['warn', 'The hub cannot look up names.', `This has failed ${since(hub.dns_failing_since)}. Until it works, checks of a name outside your network are not judged and raise no alert; servers and checks of an IP address still are. Check the DNS of the machine the hub runs on.`]);
  const unreadable = admin ? hub.secrets?.needs_reentry ?? [] : [];
  if (failed && !here && (!hub.warnings?.includes('backup_stale') || onlyS3Stale(hub))) banners.push(['warn', 'The last backup failed.', html`Check the backup folder and the hub log. ${BACKUPS_LINK}`]);
  const until = UNTIL[hub.heartbeat?.skipped_reason] ?? 'this is fixed';
  if (held && !channels) banners.push(['crit', 'The hub is holding back its heartbeat.', `${held} The heartbeat service may report the hub as down until ${until}; the hub log says more.`]);
  if (unreadable.length) banners.unshift(['crit', 'Saved secrets cannot be read.', `The encryption key is missing or changed. Restore the old master.key and restart the hub, or enter these again: ${unreadable.map(s => s.label).join(', ')}.`]);
  if (admin && now - Date.parse(hub.restored_at) < 7 * 86400000){
    const made = hub.restored_backup_at;
    banners.push(['warn', `Restored from a backup on ${day(hub.restored_at)}.`, `Credentials revoked after ${made ? `${day(made)} ${time(Date.parse(made))}` : 'that backup'} may be active again. Review users, API tokens and hosts.`]);
  }
  const grace = Date.parse(hub.restore_grace_until);
  if (grace > now) banners.push(['warn', 'Offline alerts are paused', `after a restore, until ${time(grace)}.`]);
  banners.sort(([a], [b]) => (b === 'crit') - (a === 'crit'));
  return connection === 'polling' ? [['poll', 'Updating every 5 s'], ...banners] : banners;
}

let bannersShown = '';
function syncBanners(){
  const next = html`${systemBanners(STORE.state).map(([tone, title, text]) => html`<p class="sys ${tone}"><b>${title}</b> ${text}</p>`)}`;
  if (next.markup === bannersShown) return;
  bannersShown = next.markup;
  setHTML(document.getElementById('sysbar'), next);
}

ACT.signout = async () => {
  wasSignedIn = false;
  try { await STORE.logout(); } catch (error) { showError(error); }
};
addEventListener('popstate', e => onStepBack?.(e.state?.step ?? 1));
addEventListener('hashchange', () => {
  if (location.pathname === '/invite' && location.hash.startsWith('#token=')) openGate('invite');
});
addEventListener('keydown', e => { if (gateScreen) e.stopImmediatePropagation(); }, true);
gateBox().addEventListener('click', e => {
  const button = e.target.closest('[data-show]'); if (!button) return;
  const input = document.getElementById(button.dataset.show), hidden = input.type === 'password';
  input.type = hidden ? 'text' : 'password';
  button.textContent = hidden ? 'Hide' : 'Show';
});
