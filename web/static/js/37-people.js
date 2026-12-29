const PP = {name: null, saving: false, changing: false, disabling: false};
const [READ, WRITE] = 'read write'.split(' ');
const markOf = mine => mine ? html`data-mine` : html`data-admin`;
const INVITE_FORM = () => HUB_FORMS.find(f => f.key === 'invites');
const myself = () => STORE?.state.me?.user;
const screenRows = key => STORE.state.screen?.key === key ? STORE.state.screen.data : null;

function accountData(){
  return {key: 'account', everyMs: 15000, load: async get => {
    const [sessions, tokens] = await Promise.all([get('/me/sessions'), get('/me/tokens')]);
    return {sessions: sessions.items, tokens: tokens.items};
  }};
}
function usersData(){
  return {key: 'users', everyMs: 10000, load: async get => {
    const [users, invites, tokens] = await Promise.all(['/users', '/invites', '/admin/api-tokens'].map(path => pages(get, path)));
    return {users, invites, tokens};
  }};
}
const settingsData = () => ({account: myself() ? accountData : null, users: usersData, hosts: hostsData})[settingsSection()]?.() ?? null;

const several = (n, one) => `${n} ${one}${n === 1 ? '' : 's'}`;
const recently = (iso, verb) => hubNow() - Date.parse(iso) < 5 * 60000 ? `${verb} in the last 5 minutes` : `${verb} ${agoOf(iso)}`;
const ROLES = {admin: 'Admin', viewer: 'Viewer'};
const readsOnly = t => t.scope !== t.effective_scope;
const scopeSaid = t => readsOnly(t) ? 'Read only while its owner is a viewer' : t.scope === WRITE ? 'Read and change' : 'Read only';
const expired = t => !!t.expires_at && Date.parse(t.expires_at) <= hubNow();
const usable = t => !t.revoked_at && !expired(t);

const BROWSERS = [[/Edg(e|A|iOS)?\//, 'Edge'], [/OPR\//, 'Opera'], [/Firefox\/|FxiOS\//, 'Firefox'], [/Chrome\/|CriOS\//, 'Chrome'], [/Safari\//, 'Safari']];
const SYSTEMS = [[/iPhone/, 'iPhone'], [/iPad/, 'iPad'], [/Android/, 'Android'], [/Windows/, 'Windows'], [/Mac OS X|Macintosh/, 'macOS'], [/Linux|X11/, 'Linux']];
function deviceName(agent){
  if (!agent) return 'Unknown device';
  const [browser, system] = [BROWSERS, SYSTEMS].map(table => table.find(([sign]) => sign.test(agent))?.[1]);
  return browser ? system ? `${browser} on ${system}` : browser : agent.split(' ')[0];
}

const rowHTML = (name, about, state, action = '') => html`<div class="a-mrow pp-row"><div><b>${name}</b><span class="mu">${about}</span></div><div><span class="mu">${state}</span></div><div>${action}</div></div>`;
function listHTML(key, title, lead, body){
  const data = screenRows(key), error = STORE.state.screen?.error;
  return html`<section class="set-sec"><h2>${title}</h2><p class="mu bk-note">${lead}</p>
    ${data ? body(data) : error ? '' : html`<p class="mu a-none">Loading…</p>`}</section>`;
}
function readErrorHTML(key){
  const error = STORE.state.screen?.error;
  return error ? html`<p class="warn-ink">${screenRows(key) ? 'This may be out of date. ' : ''}${error.message}</p>` : '';
}

function paintPart(id, next){
  const box = document.getElementById(id);
  if (!box || HS.drawn.get(box) === String(next)) return;
  HS.drawn.set(box, String(next));
  const opened = box.querySelector('details')?.open;
  setHTML(box, next);
  if (opened) box.querySelector('details')?.toggleAttribute('open', true);
}
function drawPeople(view, page){
  const parts = page === 'users' ? USERS_PARTS : ACCOUNT_PARTS;
  if (!view.querySelector(`[data-page=${page}]`)) setHTML(view, html`<div class="settings pp" data-page="${page}"><div class="set-wrap">${Object.keys(parts).map(id => html`<div id="${id}"></div>`)}</div></div>`);
  for (const [id, part] of Object.entries(parts)) paintPart(id, part());
}

const nameShown = () => PP.name ?? myself().display_name;
const nameDirty = () => PP.name !== null && PP.name !== myself()?.display_name;
const accountHeadHTML = () => html`<header class="set-head"><div><div class="set-title"><h1>Account</h1>${unsavedHTML(nameDirty())}</div><p>Your sign-in on this hub.</p></div></header>${readErrorHTML('account')}`;
function profileHTML(){
  const user = myself();
  return html`<section class="set-sec"><div class="set-row"><div class="set-lbl"><b>${user.display_name}</b><span>Signed in as ${user.email}, ${user.role}.</span></div><button class="ghost btn" data-act="signout">Sign out</button></div>
    <form class="bk-form" id="ac-profile" novalidate><div class="m-sec"><label for="ac-name">Display name</label><input class="m-inp" id="ac-name" autocomplete="name" value="${nameShown()}"></div>
    <button type="submit" class="ghost primary btn" id="ac-name-save" data-mine ${nameDirty() && !PP.saving ? '' : html`data-held="1" aria-disabled="true"`}>${PP.saving ? 'Saving…' : 'Save name'}</button></form></section>`;
}
function passwordHTML(){
  const field = (id, label, autocomplete) => html`<div class="m-sec"><label for="${id}">${label}</label><input class="m-inp" id="${id}" type="password" autocomplete="${autocomplete}"></div>`;
  return html`<section class="set-sec"><h2>Password</h2><p class="mu bk-note">Changing it signs you out everywhere else. API tokens keep working.</p>
    <form class="bk-form" id="ac-password" method="post" novalidate><input type="email" name="username" autocomplete="username" value="${myself().email}" readonly hidden>
    ${field('ac-current', 'Current password', 'current-password')}${field('ac-new', 'New password, 12 to 128 characters', 'new-password')}
    <label class="m-chk"><input type="checkbox" id="ac-show">Show passwords</label>
    <button type="submit" class="ghost primary btn" id="ac-password-save" data-mine>Change password</button></form></section>`;
}
function sessionsHTML(){
  return listHTML('account', 'Sessions', 'Where you are signed in. Revoking one signs that browser out at once.', ({sessions}) => {
    const sorted = sessions.toSorted((a, b) => b.current - a.current || Date.parse(b.last_seen_at) - Date.parse(a.last_seen_at));
    return html`${sorted.map(s => rowHTML(deviceName(s.user_agent), html`${s.ip ? html`<span class="mono">${s.ip}</span> · ` : ''}signed in ${saidAt(s.created_at)}`,
      s.current ? 'This browser' : recently(s.last_seen_at, 'Active'),
      s.current ? '' : html`<button class="ghost btn" data-mine data-act="sessionrevoke" data-arg="${s.id}" aria-label="Revoke ${deviceName(s.user_agent)}, signed in ${saidAt(s.created_at)}">Revoke</button>`))}
      ${sorted.length > 1 ? html`<button class="ghost btn pp-more" data-mine data-act="sessionothers">Sign out all other sessions</button>` : ''}`;
  });
}
const tokenState = t => `${t.last_used_at ? recently(t.last_used_at, 'Used') : 'Never used'} · ${!t.expires_at ? 'never expires' : `${expired(t) ? 'expired' : 'expires'} ${saidAt(t.expires_at)}`}`;
const tokenRow = (t, owner, act, mine) => rowHTML(t.name, html`<span class="mono">${t.token_prefix}…</span> · ${owner ? html`<bdi>${owner}</bdi> · ` : ''}${scopeSaid(t)}`, tokenState(t),
  html`<button class="ghost btn" ${markOf(mine)} data-act="${act}" data-arg="${t.id}" aria-label="Revoke the token ${t.name}">Revoke</button>`);
function myTokensHTML(){
  return listHTML('account', 'API tokens', 'For scripts that use this hub as you. A token works until you revoke it or it expires.', ({tokens}) => {
    const live = tokens.filter(t => !t.revoked_at).sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
    return html`${live.length ? live.map(t => tokenRow(t, '', 'tokenrevoke', true)) : html`<p class="mu a-none">No tokens.</p>`}
      <button class="ghost btn pp-more" data-mine data-act="tokennew">New token</button>`;
  });
}
const ACCOUNT_PARTS = {'ac-tabs': () => settingsTabsHTML(), 'ac-head': accountHeadHTML, 'ac-who': profileHTML, 'ac-pass': passwordHTML, 'ac-sessions': sessionsHTML, 'ac-tokens': myTokensHTML};

const usersHeadHTML = () => html`<header class="set-head"><div><div class="set-title"><h1>Users</h1>${unsavedHTML(formDirty(INVITE_FORM()))}</div><p>Who can sign in to this hub, and what they can do.</p></div></header>${readErrorHTML('users')}`;
function peopleHTML(){
  return listHTML('users', 'People', 'An admin changes everything. A viewer looks and changes nothing.', ({users}) =>
    users.toSorted((a, b) => !!a.disabled_at - !!b.disabled_at || a.display_name.localeCompare(b.display_name)).map(u =>
      rowHTML(html`<bdi>${u.display_name}</bdi>${u.id === myself().id ? ' (you)' : ''}`, u.email,
        html`${ROLES[u.role]} · ${u.disabled_at ? html`<span class="warn-ink">Disabled</span>` : u.last_login_at ? `signed in ${saidAt(u.last_login_at)}` : 'never signed in'}`,
        html`<button class="ghost btn" data-admin data-act="person" data-arg="${u.id}" aria-label="Manage ${u.display_name}">Manage</button>`)));
}
function inviteState(i){
  if (i.status === 'used') return html`Used by <bdi>${i.used_by?.display_name ?? 'someone'}</bdi> ${saidAt(i.used_at)}`;
  if (i.status === 'revoked') return 'Revoked';
  return `${i.status === 'expired' ? 'Expired' : 'Waiting, expires'} ${saidAt(i.expires_at)}`;
}
function invitesHTML(){
  return listHTML('users', 'Invites', 'One link makes one account. Nothing is mailed: you send the link.', ({users, invites}) => {
    const disabled = new Set(users.filter(u => u.disabled_at).map(u => u.id));
    const row = i => rowHTML(html`<bdi>${i.email ?? 'Anyone with the link'}</bdi>`, html`${ROLES[i.role]}${i.created_by ? html` · made by <bdi>${i.created_by.display_name}</bdi>${disabled.has(i.created_by.id) ? ' (disabled)' : ''}` : ''}`, inviteState(i),
      i.status === 'pending' ? html`<button class="ghost btn" data-admin data-act="inviterevoke" data-arg="${i.id}" aria-label="Revoke the invite for ${i.email ?? 'anyone with the link'}">Revoke</button>` : '');
    const waiting = invites.filter(i => i.status === 'pending'), past = invites.filter(i => i.status !== 'pending');
    return html`<button class="ghost primary btn pp-more" data-admin data-act="invite">Invite someone</button>
      ${waiting.length ? waiting.map(row) : html`<p class="mu a-none">No invite is waiting.</p>`}
      ${past.length ? html`<details class="pp-past"><summary>${several(past.length, 'old invite')}: used, expired or revoked</summary>${past.map(row)}</details>` : ''}`;
  });
}
const inviteLifeHTML = () => STORE.state.settings?.invite_ttl_hours === undefined ? '' : hubFormHTML(INVITE_FORM());
function allTokensHTML(){
  return listHTML('users', 'API tokens of everyone', 'Every token on this hub that has not been revoked.', ({users, tokens}) => {
    const owners = new Map(users.map(u => [u.id, u.display_name])), live = tokens.filter(t => !t.revoked_at);
    return live.length ? live.map(t => tokenRow(t, owners.get(t.user_id), 'anytokenrevoke', false)) : html`<p class="mu a-none">No tokens.</p>`;
  });
}
const USERS_PARTS = {'us-tabs': () => settingsTabsHTML(), 'us-head': usersHeadHTML, 'us-people': peopleHTML, 'us-invites': invitesHTML, 'us-life': inviteLifeHTML, 'us-tokens': allTokensHTML};

function confirmStep(ui, {say, label, mine, calm, back, failed = back, run}){
  ui.paint(html`<div class="${calm ? 'm-info' : 'm-err'}" role="alert">${say}</div><div class="m-foot"><span class="sp"></span><button class="ghost btn" id="pp-no">Cancel</button><button class="ghost ${calm ? 'primary' : 'danger'} btn" id="pp-yes" ${markOf(mine)}>${label}</button></div>`, '#pp-no');
  ui.$('#pp-no').onclick = back;
  ui.$('#pp-yes').onclick = async e => {
    e.currentTarget.disabled = ui.$('#pp-no').disabled = true;
    try { await run(); if (ui.alive()) closeModal(); }
    catch (error) {
      error.code === 'invite_already_used' ? toast('Too late: somebody already made an account with it. Look under People.', {duration: 8000}) : showError(error);
      STORE.pull(['all']);
      if (ui.alive()) failed();
    }
  };
}
function askToRevoke({title, say, label, mine, path, done}){
  const ui = sheet(title, 'This takes effect at once.');
  if (mine) ui.body.dataset.own = '';
  confirmStep(ui, {say, label, mine, back: closeModal, run: async () => {
    await STORE.send('DELETE', path);
    toast(done);
  }});
}

function copyOnce(ui, {title, lead, secret, note, copy}){
  ui.scrim.querySelector('h2').textContent = title;
  ui.scrim.querySelector('.m-head p').textContent = lead;
  ui.scrim.setAttribute('aria-label', title);
  ui.scrim.dataset.hold = '1';
  ui.paint(html`${copyBox(html`<code class="m-code" id="pp-secret">${secret}</code>`)}<p class="m-note">${note}</p><div class="m-foot"><span class="sp"></span><button class="ghost primary btn" id="pp-copy">${copy}</button><button class="ghost btn" id="pp-done">Done</button></div>`, '#pp-copy');
  ui.$('#pp-done').onclick = closeModal;
  const taken = () => {
    delete ui.scrim.dataset.hold;
    ui.$('#pp-copy').classList.remove('primary');
    ui.$('#pp-done').classList.add('primary');
  };
  ui.$('#pp-secret').addEventListener('hwcopied', taken);
  ui.$('#pp-copy').onclick = e => {
    const button = e.currentTarget;
    copyText(secret, ui.$('#pp-secret')).then(copied => {
      saidIn(button, copied ? 'Copied' : /Mac|iP/.test(navigator.platform) ? 'Press ⌘C' : 'Press Ctrl+C');
      if (copied) taken();
    });
  };
}
const segHTML = (id, label, options, on) => html`<div class="m-sec"><label id="${id}-label">${label}</label><div class="seg" id="${id}" role="group" aria-labelledby="${id}-label">${options.map(([value, text]) => html`<button type="button" class="btn" data-v="${value}" aria-pressed="${value === on}">${text}</button>`)}</div></div>`;
function wireSeg(ui, id, picked){
  const group = ui.$(`#${id}`);
  if (group) group.onclick = e => {
    const chosen = e.target.closest('button');
    if (!chosen) return;
    group.querySelectorAll('button').forEach(b => b.setAttribute('aria-pressed', String(b === chosen)));
    placePill(group, pillStill() ? 'snap' : 'live');
    picked(chosen.dataset.v);
  };
}
function oneTimeForm(ui, {make, path, shown, fields = {}, refusals = {}}){
  const button = ui.$('#pp-create'), form = ui.$('form'), idle = button.textContent;
  form.onsubmit = async e => {
    e.preventDefault();
    if (button.disabled || button.dataset.held || readOnly()) return;
    const body = make();
    if (!body) return;
    button.disabled = true; button.textContent = 'Creating…';
    ui.scrim.dataset.hold = '1';
    ui.$('.m-err')?.remove();
    let made;
    try { made = await STORE.request('POST', path, body); }
    catch (error) {
      if (!ui.alive()) return showError(error);
      delete ui.scrim.dataset.hold;
      button.disabled = false; button.textContent = idle;
      const known = refusals[error.code];
      if (known) return known(error);
      if (error.unreachable){
        STORE.pull(['all']);
        return toast('No answer from the hub. It may have been made anyway: look at the list before you try again.', {duration: 8000});
      }
      return showError(error, {button, inputs: fields});
    }
    STORE.pull(['all']);
    if (ui.alive()) return copyOnce(ui, shown(made));
    STORE.request('DELETE', `${path}/${(made.token ?? made.invite).id}`).then(() => STORE.pull(['all']), showError);
    toast('It was closed before it could be shown, so it is being revoked.', {duration: 8000});
  };
}

const EXPIRIES = [['30', '30 days'], ['90', '90 days'], ['365', '1 year'], ['', 'Never']];
function openNewToken(){
  const ui = sheet('New API token', 'For a script that talks to this hub.'), picked = {scope: READ, days: '90'}, admin = myself().role === 'admin';
  ui.body.dataset.own = '';
  ui.paint(html`<form class="pp-form" novalidate><div class="m-sec"><label for="tk-name">Name</label><input class="m-inp" id="tk-name" autocomplete="off" data-1p-ignore data-lpignore="true" placeholder="Backup script"></div>
    ${admin ? segHTML('tk-scope', 'It may', [[READ, 'Read only'], [WRITE, 'Read and change']], picked.scope) : html`<p class="m-note">A viewer’s token can only read.</p>`}
    ${segHTML('tk-days', 'Expires after', EXPIRIES, picked.days)}
    <p class="m-note">The token acts as you, and can never make tokens, invite people or download backups.</p>
    <div class="m-foot"><span class="sp"></span><button type="button" class="ghost btn" id="pp-no">Cancel</button><button type="submit" class="ghost primary btn" id="pp-create" data-mine>Create token</button></div></form>`, '#tk-name');
  ui.$('#pp-no').onclick = closeModal;
  wireSeg(ui, 'tk-scope', v => picked.scope = v);
  wireSeg(ui, 'tk-days', v => picked.days = v);
  const name = ui.$('#tk-name');
  oneTimeForm(ui, {path: '/me/tokens', fields: {name},
    make: () => {
      if (!name.value.trim()) return fieldErr(name, 'Give it a name, so you know it later.');
      return {name: name.value.trim(), scope: picked.scope, ...picked.days ? {expires_in_days: Number(picked.days)} : {}};
    },
    shown: made => ({title: 'Copy your token now', lead: 'It is shown only this once.', secret: made.secret, copy: 'Copy token',
      note: html`Send it as <code>Authorization: Bearer</code> and the token. If you lose it, revoke it and make another.`})});
}

const INVITE_ROLES = {viewer: 'Looks at what is on screen and changes nothing.', admin: 'Changes everything, including other people’s access.'};
function openInvite(){
  const ui = sheet('Invite someone', 'The link makes one account. Nothing is mailed: you send it.');
  const hours = STORE.state.settings?.invite_ttl_hours;
  let role = 'viewer';
  ui.paint(html`<form class="pp-form" novalidate>${segHTML('in-role', 'Role', Object.entries(ROLES).reverse(), role)}<p class="m-note" id="in-says">${INVITE_ROLES[role]}</p>
    <div class="m-sec"><label for="in-email">Email (optional)</label><input class="m-inp" id="in-email" type="email" autocomplete="off" data-1p-ignore data-lpignore="true" ${AS_TYPED}>
    <p class="m-note">With an address, only that address can use the link.</p></div>
    ${hours ? html`<div class="m-sec"><label for="in-hours">Link works for, in hours</label><input class="m-inp" id="in-hours" inputmode="numeric" autocomplete="off" value="${hours}"></div>` : ''}
    <div class="m-foot"><span class="sp"></span><button type="button" class="ghost btn" id="pp-no">Cancel</button><button type="submit" class="ghost primary btn" id="pp-create" data-admin>Create link</button></div></form>`, '#in-email');
  ui.$('#pp-no').onclick = closeModal;
  wireSeg(ui, 'in-role', v => { role = v; ui.$('#in-says').textContent = INVITE_ROLES[v]; });
  const email = ui.$('#in-email'), life = ui.$('#in-hours');
  oneTimeForm(ui, {path: '/invites', fields: {email, ttl_hours: life},
    make: () => {
      const ttl = life?.value.trim();
      if (life && !(/^\d+$/.test(ttl) && ttl >= 1 && ttl <= 8760)) return fieldErr(life, 'Enter a whole number of hours from 1 to 8760.');
      return {role, ...email.value.trim() ? {email: email.value.trim()} : {}, ...life ? {ttl_hours: Number(ttl)} : {}};
    },
    refusals: {
      email_taken: () => fieldErr(email, 'This address already has an account.'),
      invalid_config: () => addHTML(ui.$('.m-foot'), 'beforebegin', html`<p class="m-err" role="alert">The hub has no public URL to put in the link. Set it in <a href="#/settings/hub">Hub settings</a>.</p>`),
    },
    shown: made => ({title: 'Copy the invite link now', lead: 'It is shown only this once.', secret: made.url, copy: 'Copy link',
      note: `Send it yourself. It makes one ${ROLES[made.invite.role].toLowerCase()} account and stops working ${saidAt(made.invite.expires_at)}.`})});
}

function personActions({user, self, lastAdmin, invites, commands, tokens}){
  const name = html`<bdi>${user.display_name}</bdi>`, admin = user.role === 'admin', off = !!user.disabled_at;
  const made = [invites && several(invites, 'unused invite link'), commands && several(commands, 'Add host command')].filter(Boolean).join(' and ');
  const writers = tokens.filter(t => t.effective_scope === WRITE).length;
  const stop = invites + commands === 1 ? 'stops' : 'stop';
  const kept = commands ? ' Servers already added keep working.' : '';
  const actions = [];
  if (!lastAdmin) actions.push(admin
    ? {key: 'role', title: 'Role: admin', about: 'Changes everything.', label: 'Make viewer', change: {role: 'viewer'},
      say: self
        ? `You become a viewer at once. Users, Hub and Backups leave your screen, and only another admin can make you admin again.${made ? ` The ${made} you made ${stop} working.` : ''}${writers ? ' Your API tokens can then only read.' : ''}${kept}`
        : html`${name} ${off ? 'is a viewer once the account is enabled' : 'can look but not change anything, from the next request'}.${made ? ` The ${made} they made ${stop} working.` : ' They have no unused invite link or Add host command.'}${writers ? ` Their ${several(writers, 'API token')} that could change things can then only read.` : ''}${kept}`}
    : {key: 'role', title: 'Role: viewer', about: 'Looks, and changes nothing.', label: 'Make admin', change: {role: 'admin'}, calm: true,
      say: html`${name} can ${off ? 'change everything once the account is enabled' : 'then change everything'}, including your account and other people’s access.`});
  if (off) actions.push({key: 'access', title: 'Account: disabled', about: 'Cannot sign in.', label: 'Enable', change: {disabled: false}, calm: true,
    say: html`${name} can sign in again with the same password${admin ? ' and change everything, as an admin' : ''}. Tokens, invite links and Add host commands revoked before stay revoked.`});
  else if (!lastAdmin) actions.push({key: 'access', title: 'Account: active', about: 'Can sign in.', label: 'Disable', change: {disabled: true},
    say: html`${self ? 'You are' : html`${name} is`} signed out everywhere and cannot sign in until ${self ? 'another' : 'an'} admin enables the account.${tokens.length ? ` ${several(tokens.length, 'API token')} ${tokens.length === 1 ? 'is' : 'are'} revoked for good.` : ''}${made ? ` The ${made} ${self ? 'you' : 'they'} made ${stop} working.` : ''}${kept}`});
  if (!off && !self) actions.push({key: 'out', title: 'Sessions', about: 'Where they are signed in.', label: 'Sign out everywhere',
    say: html`Every browser where ${name} is signed in has to sign in again. Their password and API tokens keep working.`});
  return actions;
}
async function applyAccess(ui, facts, action){
  const {user, self} = facts, path = `/users/${user.id}`;
  if (action.key === 'out') await STORE.send('DELETE', `${path}/sessions`);
  else if (self && action.change.disabled){
    PP.disabling = true;
    try { await STORE.request('PATCH', path, action.change); }
    catch (error) { PP.disabling = false; throw error; }
    closeModal({instant: true});
    return STORE.signedOut();
  } else {
    const {revoked_invites: invites = 0, revoked_enrollment_tokens: commands = 0, revoked_api_tokens: tokens = 0} = await STORE.send('PATCH', path, action.change);
    const gone = [invites && several(invites, 'invite link'), commands && several(commands, 'Add host command'), tokens && several(tokens, 'API token')].filter(Boolean);
    if (ui.alive() && self && action.change.role === 'viewer') go('#/settings/account');
    return toast(`Saved.${gone.length ? ` Revoked: ${gone.join(', ')}.` : ''}`, {duration: gone.length ? 8000 : 3600});
  }
  toast(html`<bdi>${user.display_name}</bdi> is signed out.`);
}
function openPerson(id){
  const known = screenRow('users', 'users', id);
  if (!known) return;
  const ui = sheet(known.display_name, known.email);
  let facts;
  const menu = () => {
    const actions = personActions(facts);
    ui.paint(html`${actions.map(a => html`<div class="set-row"><div class="set-lbl"><b>${a.title}</b><span>${a.about}</span></div><button class="ghost btn" data-admin id="pp-${a.key}">${a.label}</button></div>`)}
      ${facts.lastAdmin ? html`<p class="m-info">${facts.self ? 'You are' : 'This is'} the only active admin, so the role and the account stay as they are. Make someone else admin first.</p>` : ''}
      <div class="m-foot"><span class="sp"></span><button class="ghost btn" id="pp-close">Close</button></div>`, '#pp-close');
    ui.$('#pp-close').onclick = closeModal;
    for (const action of actions) ui.$(`#pp-${action.key}`).onclick = () =>
      confirmStep(ui, {...action, back: menu, failed: load, run: () => applyAccess(ui, facts, action)});
  };
  const load = () => loadInto(ui, async () => {
    const [users, invites, tokens, commands] = await Promise.all(['/users', '/invites', '/admin/api-tokens', '/enrollment-tokens'].map(path => pages(hubGet, path)));
    const user = users.find(u => u.id === id), theirs = x => x.created_by?.id === id;
    facts = {user, self: id === myself().id,
      lastAdmin: user.role === 'admin' && !user.disabled_at && !users.some(u => u.id !== id && u.role === 'admin' && !u.disabled_at),
      invites: invites.filter(i => i.status === 'pending' && theirs(i)).length,
      commands: commands.filter(c => c.status === 'active' && theirs(c)).length,
      tokens: tokens.filter(t => t.user_id === id && usable(t))};
  }, menu);
  load();
}

async function saveName(){
  const name = PP.name?.trim();
  if (PP.saving || readOnly() || !nameDirty()) return;
  const input = document.getElementById('ac-name');
  if (!name || [...name].length > 100) return fieldErr(input, 'Enter a name of 1 to 100 characters.');
  const sent = PP.name;
  PP.saving = true;
  render();
  try {
    await STORE.send('PATCH', '/me', {display_name: name});
    if (PP.name === sent) PP.name = null;
    toast('Saved.');
  } catch (error) { showError(error, {inputs: {display_name: document.getElementById('ac-name')}}); }
  PP.saving = false;
  render();
}
async function changePassword(form){
  const current = form.querySelector('#ac-current'), next = form.querySelector('#ac-new'), button = form.querySelector('[type=submit]');
  if (PP.changing || readOnly()) return;
  if (!current.value) return fieldErr(current, 'Enter your current password.');
  const length = [...next.value].length;
  if (length < 12 || length > 128) return fieldErr(next, 'Use 12 to 128 characters.');
  PP.changing = true;
  button.textContent = 'Changing…';
  try {
    await STORE.send('POST', '/me/password', {current_password: current.value, new_password: next.value});
    form.reset();
    for (const input of [current, next]) input.type = 'password';
    toast('Password changed. Your other sessions are signed out.', {duration: 8000});
  } catch (error) {
    const wrong = error.code === 'invalid_credentials' && 'That is not your current password.';
    if (!form.isConnected) toast(`Password not changed. ${wrong || error.message}`, {duration: 8000});
    else if (wrong) fieldErr(current, wrong);
    else showError(error, {inputs: {new_password: next, current_password: current}});
  }
  PP.changing = false;
  button.textContent = 'Change password';
}

const screenRow = (key, list, id) => screenRows(key)?.[list].find(x => x.id === id);
const revokeToken = (key, path, id, mine) => {
  const token = screenRow(key, 'tokens', id);
  if (token) askToRevoke({title: `Revoke “${token.name}”?`, say: 'Whatever uses this token is refused from its next request. It cannot be brought back.', label: 'Revoke token', mine, path: `${path}/${id}`, done: 'Token revoked.'});
};
Object.assign(ACT, {
  sessionrevoke: id => {
    const session = screenRow('account', 'sessions', id);
    if (session) askToRevoke({title: 'Revoke this session?', say: html`<bdi>${deviceName(session.user_agent)}</bdi>${session.ip ? ` at ${session.ip}` : ''} is signed out. If you do not recognise it, change your password too.`, label: 'Revoke session', mine: true, path: `/me/sessions/${id}`, done: 'Session revoked.'});
  },
  sessionothers: () => askToRevoke({title: 'Sign out all other sessions?', say: 'Every browser but this one has to sign in again. API tokens keep working.', label: 'Sign them out', mine: true, path: '/me/sessions', done: 'Your other sessions are signed out.'}),
  tokennew: openNewToken,
  tokenrevoke: id => revokeToken('account', '/me/tokens', id, true),
  anytokenrevoke: id => revokeToken('users', '/admin/api-tokens', id, false),
  invite: openInvite,
  inviterevoke: id => {
    const invite = screenRow('users', 'invites', id);
    if (invite) askToRevoke({title: 'Revoke this invite?', say: html`${invite.email ? html`The link for <bdi>${invite.email}</bdi>` : 'This link'} stops working. Whoever has it cannot make an account with it.`, label: 'Revoke invite', mine: false, path: `/invites/${id}`, done: 'Invite revoked.'});
  },
  person: openPerson,
});

document.addEventListener('input', e => {
  if (e.target.id !== 'ac-name') return;
  PP.name = e.target.value;
  const save = document.getElementById('ac-name-save');
  if (nameDirty() === !!save.dataset.held){
    if (save.dataset.held){ delete save.dataset.held; save.removeAttribute('aria-disabled'); }
    else { save.dataset.held = '1'; save.setAttribute('aria-disabled', 'true'); }
    delete save.dataset.why;
    syncReadOnly();
  }
  HS.drawn.set(document.getElementById('ac-who'), String(profileHTML()));
  paintPart('ac-head', accountHeadHTML());
});
document.addEventListener('change', e => {
  if (e.target.id !== 'ac-show') return;
  for (const id of ['ac-current', 'ac-new']) document.getElementById(id).type = e.target.checked ? 'text' : 'password';
});
document.addEventListener('submit', e => {
  if (e.target.id !== 'ac-profile' && e.target.id !== 'ac-password') return;
  e.preventDefault();
  e.target.id === 'ac-profile' ? saveName() : changePassword(e.target);
});

const unsavedInput = () => !!STORE?.state.me && (nameDirty()
  || Object.keys(BK.draft).some(f => String(BK.draft[f]) !== String(BK.base[f]))
  || HUB_FORMS.some(f => Object.keys(hubChanges(f.fields)).length)
  || Object.keys(OFF.draft).some(f => String(OFF.draft[f]) !== String(OFF.base[f]))
  || modalOpen() && !!document.getElementById('modal-scrim').dataset.hold);
addEventListener('beforeunload', e => { if (!mustReload && unsavedInput()) e.preventDefault(); });

const DRAFTS_KEY = 'hw-drafts';
let keptDrafts = null;
try {
  keptDrafts = JSON.parse(sessionStorage.getItem(DRAFTS_KEY));
  sessionStorage.removeItem(DRAFTS_KEY);
} catch {}
function keepDrafts(){
  try { sessionStorage.setItem(DRAFTS_KEY, JSON.stringify({user: myself().id, name: PP.name, hub: [HS.draft, HS.base], backups: [BK.draft, BK.base], s3: [OFF.draft, OFF.base].map(kept => Object.fromEntries(Object.entries(kept).filter(([field]) => field in S3_LABELS)))})); } catch {}
}
function restoreDrafts(user){
  if (keptDrafts?.user === user){
    PP.name = keptDrafts.name;
    for (const [kept, state, fields] of [[keptDrafts.hub, HS, HUB_FIELDS], [keptDrafts.backups, BK, BACKUP_LABELS], [keptDrafts.s3, OFF, S3_LABELS]])
      for (const field in kept?.[0]) if (field in fields){ state.draft[field] = kept[0][field]; state.base[field] = kept[1][field]; }
  }
  keptDrafts = null;
}
