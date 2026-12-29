let hubRequest = (method, path, body) => STORE.request(method, path, body);
const hubSend = (method, path, body) => STORE.send(method, path, body);
const LIFETIMES = [[900, '15 minutes'], [3600, '1 hour'], [86400, '24 hours']];
const INSTALL = {
  one_liner: ['One-liner', 'Sign in to the server with SSH and paste this there. It needs Linux with systemd on amd64 or arm64; otherwise use Docker Compose. If the server has no sudo, sign in as root and leave that word out.'],
  docker_compose: ['Docker Compose', html`Save this as compose.yaml on the server, then run <code>docker compose up -d</code>.`],
};
const CAUSES = {
  unreached: hub => [
    html`<b>The server cannot reach the hub.</b> On it, this should answer ok:${commandBox(`curl -fsS ${hub}/healthz`)}`,
    html`<b>A firewall is in the way.</b> The server must be allowed to connect out to the hub.`,
    html`<b>The binary does not fit the CPU.</b> This must print x86_64 or aarch64, or else use Docker Compose:${commandBox('uname -m')}`,
  ],
  silent: () => [
    html`<b>The server’s clock is off.</b> More than 5 minutes is flagged, and samples far ahead of the hub are refused.`,
    html`<b>A reverse proxy in front of the hub</b> blocks or trims POST requests.`,
    html`<b>The agent stopped.</b> Run these on the server:${commandBox('hw agent status')}${commandBox('journalctl -u hostwatch-agent -n 50')}`,
  ],
};
const hubClock = iso => clockText(Date.parse(iso), STORE?.state.settings?.timezone ?? 'UTC').slice(0, 5);
function sheet(title, lead, options = {}){
  openModal(html`<div class="m-head"><div><h2>${title}</h2><p>${lead}</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div><div class="m-body"></div>`, {label: title, ...options});
  const scrim = document.getElementById('modal-scrim'), body = scrim.querySelector('.m-body'), $ = sel => body.querySelector(sel);
  scrim.querySelector('#m-x').onclick = closeModal;
  body.onkeydown = e => {
    if (e.key !== 'Enter' || e.repeat || e.isComposing || e.keyCode === 229 || e.target.form || !e.target.matches('input:not([type=checkbox])')) return;
    e.preventDefault();
    body.querySelector('.m-foot .primary')?.click();
  };
  return {scrim, body, $, alive: () => body.isConnected && modalOpen(),
    paint(content, focus){ if (body.firstElementChild && !body.querySelector('.sk-b')) easeBox(scrim.querySelector('.modal')); setHTML(body, content); wireModalControls(scrim); syncReadOnly(scrim); if (focus) $(focus)?.focus({preventScroll: true}); }};
}
const groupsAndTags = () => Promise.all(['/groups', '/tags'].map(path => pages(at => hubRequest('GET', at), path)));
const tagBoxes = (id, tags, on) => tags.length ? html`<div class="m-sec"><label>Tags</label><div class="m-tags" id="${id}">${tags.map(t => html`<label class="m-chk"><input type="checkbox" value="${t.id}" ${on.includes(t.id) ? html`checked` : ''}><span>${t.name}</span></label>`)}</div></div>` : '';
const ticked = (body, id) => [...body.querySelectorAll(`#${id} input:checked`)].map(box => box.value);

function openAddHost(){
  const ui = sheet('Add host', 'Run one command on your server. It appears in Overview by itself.'), {$, alive} = ui;
  const picked = {group: null, tags: [], ttl: STORE?.state.settings?.enrollment_token_ttl_seconds ?? 3600, ping: false};
  let groups = null, tags = [], made = null, mode = 'one_liner', timer = 0;
  const revoke = old => hubRequest('DELETE', `/enrollment-tokens/${old.token.id}`).catch(showError);
  const why = e => e.code === 'invalid_config' ? html`This hub has no public URL, so there is no command to give. Set the public URL in <a href="#/settings/hub">Settings</a>.`
    : e.fields?.some(f => f.field === 'default_group_id') || e.code === 'group_not_found' ? 'That group no longer exists. Pick another.' : e.message;

  function options(error){
    clearInterval(timer);
    ui.paint(html`
      ${made ? html`<p class="m-note">The command you copied stops working once you create a new one.</p>` : ''}
      <div class="m-sec"><label>Group</label>${groups ? hwSelectHTML('ah-grp', groups.map(g => ({value: g.id, label: g.name})), picked.group) : html`<i class="sk-b" style="height:36px;width:100%"></i>`}</div>
      ${tagBoxes('ah-tags', tags, picked.tags)}
      <div class="m-sec"><label>Command works for</label><div class="seg" id="ah-ttl" role="group" aria-label="Command works for">${LIFETIMES.map(([seconds, name]) => html`<button class="btn" data-v="${seconds}" aria-pressed="${picked.ttl === seconds}">${name}</button>`)}</div></div>
      <p class="m-note">The same command can enroll several servers until it expires. It can only create hosts.</p>
      ${PENDING.has('uptime') ? '' : html`<label class="m-chk"><input type="checkbox" id="ah-ping" ${picked.ping ? html`checked` : ''}><span>Ping this host from the hub</span></label>`}
      ${error ? html`<div class="m-err" role="alert">${why(error)}</div>` : ''}
      <div class="m-foot"><span class="sp"></span><button class="ghost btn" id="ah-cancel">${made ? 'Keep this command' : 'Cancel'}</button><button class="ghost primary btn" id="ah-create" ${groups ? '' : html`disabled`}>Create command</button></div>`);
    $('#ah-cancel').onclick = () => made ? command() : closeModal();
    $('#ah-create').onclick = e => groups && create(e.currentTarget);
    $('#ah-ttl').onclick = e => { const b = e.target.closest('button'); if (!b) return; picked.ttl = +b.dataset.v; ui.body.querySelectorAll('#ah-ttl button').forEach(x => x.setAttribute('aria-pressed', String(x === b))); placePill($('#ah-ttl'), pillStill() ? 'snap' : 'live'); };
  }
  async function load(){
    try { [groups, tags] = await groupsAndTags(); }
    catch (e) { if (alive()){ options(e); $('#ah-create').disabled = false; $('#ah-create').textContent = 'Try again'; $('#ah-create').onclick = load; } return; }
    groups = groups.filter(g => !(g.is_system && g.name === 'External'));
    picked.group ??= (groups.find(g => g.name === S.scope) ?? groups.find(g => g.name === 'Ungrouped') ?? groups[0])?.id;
    if (alive()){ options(); $('.msel-btn')?.focus({preventScroll: true}); }
  }
  async function create(button){
    Object.assign(picked, {group: getSelectVal(ui.body, 'ah-grp'), tags: ticked(ui.body, 'ah-tags'), ping: !!$('#ah-ping')?.checked});
    button.disabled = true; button.textContent = 'Creating…';
    const old = made;
    let next;
    try { next = await hubRequest('POST', '/enrollment-tokens', {default_group_id: picked.group, default_tag_ids: picked.tags, ttl_seconds: picked.ttl, ...(picked.ping ? {auto_ping: true} : {})}); }
    catch (e) {
      if (!alive()) return;
      if (e.fields?.some(f => f.field === 'default_group_id')){ picked.group = null; await load(); }
      options(e); return;
    }
    if (!alive()) return revoke(next);
    made = {...next, shownAt: Date.now()};
    if (old) revoke(old);
    command();
  }
  function command(){
    const {install} = made, main = done => done === (made.copied === mode) ? 'ghost primary btn' : 'ghost btn';
    const mark = () => { $('#ah-copy').classList.toggle('primary', made.copied !== mode); $('#ah-done').classList.toggle('primary', made.copied === mode); };
    ui.paint(html`
      ${install.hub_url.startsWith('http://') ? html`<div class="m-warn ah-warn">${ICON.warn}<span>This hub uses plain HTTP. Anyone on the network path can replace the install script, which runs as root on your server.</span></div>` : ''}
      ${addressRisks(install.hub_url).loopback ? html`<div class="m-warn ah-warn">${ICON.warn}<span>${LOOPBACK_WARNING} The hub’s public URL is <code>${install.hub_url}</code>. To change it, open <a href="#/settings/hub">Settings, Hub</a>.</span></div>` : ''}
      <div class="m-sec ah-live"><label>Install method</label><div class="seg" id="ah-seg" role="group" aria-label="Install method">${Object.entries(INSTALL).map(([key, [name]]) => html`<button class="btn" data-m="${key}" aria-pressed="${mode === key}">${name}</button>`)}</div></div>
      <div class="m-sec ah-live"><label>Command</label>${copyBox(html`<pre class="m-code" id="ah-code" tabindex="0">${unbroken(install[mode])}</pre>`)}</div>
      <p class="m-note ah-live" id="ah-help">${INSTALL[mode][1]}</p>
      <p class="m-note ah-live" id="ah-secret">This command holds a secret token and is shown only once. It works until <span class="mono">${hubClock(made.token.expires_at)}</span>, on more than one server. Closing this window does not cancel it.</p>
      <div id="ah-wait"><div role="status"></div><span class="mono" id="ah-elapsed" aria-hidden="true"></span></div>
      <div class="m-foot"><button class="ghost btn" id="ah-change">Change options</button><span class="sp"></span><button class="${main(false)} ah-live" id="ah-copy">Copy command</button><button class="${main(true)}" id="ah-done">Done</button></div>`, '#ah-copy');
    const code = $('#ah-code'), seg = $('#ah-seg');
    seg.onclick = e => {
      const b = e.target.closest('button'); if (!b || b.dataset.m === mode) return;
      mode = b.dataset.m; seg.querySelectorAll('button').forEach(x => x.setAttribute('aria-pressed', String(x === b)));
      placePill(seg, pillStill() ? 'snap' : 'live'); setHTML($('#ah-help'), INSTALL[mode][1]); mark();
      morphHeight(code, () => { setHTML(code, unbroken(install[mode])); }, {instant: pillStill(), anchor: ui.scrim.querySelector('.modal')});
    };
    const used = () => { made.copied = mode; mark(); };
    code.oncopy = used;
    code.addEventListener('hwcopied', used);
    $('#ah-copy').onclick = e => { const b = e.currentTarget; copyText(install[mode], code.querySelector('.hw-in') ?? code).then(copied => { if (copied) used(); saidIn(b, copySaid(copied)); }); };
    $('#ah-change').onclick = () => options();
    $('#ah-done').onclick = closeModal;
    wait();
  }
  function wait(){
    const {token: {id}} = made;
    let drawn = '', beat = 0;
    const pinged = new Map();
    const lookForPings = () => {
      for (const h of made.token.auto_ping ? made.token.hosts : []) if (!pinged.has(h.id)){
        pinged.set(h.id, true);
        hubRequest('GET', `/checks?host_id=${h.id}`).then(list => { pinged.set(h.id, list.items.length > 0); }, () => pinged.delete(h.id));
      }
    };
    const status = $('#ah-wait [role=status]'), elapsed = $('#ah-elapsed');
    const draw = () => {
      const {token} = made, seconds = Math.floor((Date.now() - made.shownAt) / 1000), up = token.hosts.filter(h => h.first_seen_at), silent = token.hosts.filter(h => !h.first_seen_at);
      const dead = token.status !== 'active' && !token.hosts.length, late = seconds >= 60 && !up.length && !dead;
      elapsed.textContent = up.length || dead ? '' : `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
      lookForPings();
      const unpinged = token.hosts.filter(h => pinged.get(h.id) === false);
      const key = JSON.stringify([token.status, token.use_count, token.hosts, late, unpinged]);
      if (key === drawn) return;
      drawn = key;
      const lost = token.status !== 'active' && ui.body.contains(document.activeElement) && document.activeElement.closest('.ah-live, #ah-wait');
      if (token.status !== 'active'){
        ui.body.querySelectorAll('.ah-live').forEach(part => { part.hidden = true; });
        $('#ah-done').classList.add('primary');
      }
      setHTML(status, html`
        ${up.map(h => html`<p class="ah-host"><span aria-hidden="true">${ICON.ok}</span><span><b>${h.name}</b> is reporting</span><button class="chart-act btn" data-open="${h.id}">Open host</button></p>`)}
        ${dead ? html`<p>${token.status === 'expired' ? `This command expired at ${hubClock(token.expires_at)}` : 'This command was revoked'} before any server used it.</p>`
          : silent.map(h => html`<p class="ah-host"><span><b>${h.name}</b> enrolled. Waiting for first heartbeat</span></p>`)}
        ${unpinged.map(h => html`<p>No ping check was made for <b>${h.name}</b>: it reports no public address, and the automatic ping only goes to one. Add one with Add check on its page.</p>`)}
        ${token.status !== 'active' && !dead ? html`<p>This command no longer works.</p>` : ''}
        ${token.status !== 'active' ? html`<button class="ghost btn" id="ah-again">Create a new command</button>` : ''}
        ${!token.hosts.length && !dead ? html`<p>${late ? 'Nothing has connected yet. Still listening. The installer says what went wrong on its last lines. The usual causes:' : 'Waiting for agent heartbeat'}</p>` : ''}
        ${late ? html`<ol class="ah-causes">${(token.use_count || silent.length ? CAUSES.silent : CAUSES.unreached)(made.install.hub_url).map(c => html`<li>${c}</li>`)}</ol>` : ''}`);
      status.querySelectorAll('[data-open]').forEach(b => { b.onclick = () => { closeModal(); go('#/overview/' + b.dataset.open); }; });
      const again = status.querySelector('#ah-again'); if (again) again.onclick = () => { made = null; options(); };
      if (lost) $('#ah-done').focus({preventScroll: true});
    };
    clearInterval(timer);
    draw();
    timer = setInterval(async () => {
      if (!alive() || made?.token.id !== id) return clearInterval(timer);
      const {status: state, hosts} = made.token;
      if (++beat % 2 === 0 && (state === 'active' || hosts.some(h => !h.first_seen_at))) try { const token = await hubRequest('GET', `/enrollment-tokens/${id}`); if (made?.token.id === id) made.token = token; } catch (e) { if (e.status === 403) made.token = {...made.token, status: 'revoked'}; }
      if (alive() && status.isConnected) draw();
    }, 1000);
  }
  options();
  load();
}

function setPaused(id){
  const h = byId(id); if (!h) return;
  hubSend('PATCH', `/hosts/${id}`, {paused: !h.paused}).then(() => toast(h.paused ? `Resumed ${h.name}` : `Paused ${h.name}. Its agent keeps reporting; values are hidden meanwhile.`), showError);
}
async function openHostEdit(id){
  const host = STORE.state.hosts.get(id); if (!host) return;
  const ui = sheet('Edit host', 'The agent keeps reporting while you change these.'), {$, alive} = ui;
  ui.paint(html`<i class="sk-b" style="height:240px;width:100%"></i>`);
  const [[groups, tags], checks, rules, alerts] = await Promise.all([groupsAndTags().catch(e => { showError(e); return [[host.group], host.tags]; }), pages(hubGet, `/checks?host_id=${id}`).catch(() => null), pages(hubGet, '/alert-rules').catch(() => null),
    Promise.all(['open', 'ack'].map(status => pages(hubGet, `/incidents?host_id=${id}&status=${status}`))).then(lists => lists.flat(), () => null)]);
  if (!alive()) return;
  const moves = !checks ? 'Checks bound to this server move with it when you change its group.'
    : checks.length ? `Changing the group moves its ${checks.length === 1 ? 'check' : `${checks.length} checks`} with it: ${checks.slice(0, 3).map(c => c.name).join(', ')}${checks.length > 3 ? ` and ${checks.length - 3} more` : ''}.` : '';
  const leaving = to => {
    if (to === host.group.id) return '';
    const unread = html`<p class="m-warn">Rules that watch only the old group stop watching it. An alert of theirs that is open is closed, with no recovery message.</p>`;
    if (!rules || !checks) return unread;
    const left = rules.filter(r => r.enabled && r.scope.type === 'group' && r.scope.id !== to
      && (['check_failing', 'cert_expiry'].includes(r.kind) ? checks.some(c => c.group.id === r.scope.id) : r.scope.id === host.group.id));
    if (!left.length) return '';
    const closing = alerts?.filter(i => left.some(r => r.id === i.rule.id));
    return html`<div class="m-warn"><p>In <bdi>${groups.find(g => g.id === to)?.name}</bdi> these rules stop watching it: <bdi>${someNames(left)}</bdi>.</p>
      <p>${!closing ? 'An alert of theirs that is open is closed, with no recovery message.' : closing.length ? html`Saving closes these open alerts, with no recovery message: <bdi>${someNames(closing.map(i => ({name: i.title})))}</bdi>.` : 'None of them has an open alert.'}</p></div>`;
  };
  const TEXTS = ['role', 'provider', 'region', 'address'];
  const field = (key, label) => html`<div class="m-sec"><label for="he-${key}">${label}</label><input class="m-inp" id="he-${key}" value="${host[key] ?? ''}" autocomplete="off" ${['name', 'address'].includes(key) ? AS_TYPED : ''}></div>`;
  function form(){
    ui.paint(html`
      <div class="m-grid">${field('name', 'Name')}${field('role', 'Role')}${field('provider', 'Provider')}${field('region', 'Region')}${field('address', 'Address')}
        <div class="m-sec"><label>Group</label>${hwSelectHTML('he-group', groups.filter(g => !(g.is_system && g.name === 'External')).map(g => ({value: g.id, label: g.name})), host.group.id)}</div></div>
      ${moves ? html`<p class="m-note">${moves}</p>` : ''}<div id="he-leaving" role="status"></div>
      ${tagBoxes('he-tags', tags, host.tags.map(t => t.id))}
      <div class="m-sec"><label for="he-notes">Notes</label><textarea class="m-ta" id="he-notes">${host.notes ?? ''}</textarea></div>
      <div class="m-foot"><button class="ghost danger btn" id="he-delete">Delete host</button><span class="sp"></span><button class="ghost btn" id="he-cancel">Cancel</button><button class="ghost primary btn" id="he-save">Save</button></div>`, '#he-name');
    $('#he-cancel').onclick = closeModal;
    $('#he-save').onclick = e => save(e.currentTarget);
    $('#he-delete').onclick = confirmDelete;
    $('#he-group').addEventListener('change', () => setHTML($('#he-leaving'), leaving(getSelectVal(ui.body, 'he-group'))));
  }
  async function save(button){
    const value = key => $(`#he-${key}`).value.trim(), patch = {};
    if (value('name') !== host.name) patch.name = value('name');
    for (const key of [...TEXTS, 'notes']) if (value(key) !== (host[key] ?? '')) patch[key] = value(key) || null;
    const group = getSelectVal(ui.body, 'he-group'), wanted = ticked(ui.body, 'he-tags'), drawn = host.tags.map(t => t.id).filter(tag => tags.some(t => t.id === tag));
    if (group !== host.group.id) patch.group_id = group;
    if (String([...wanted].sort()) !== String([...drawn].sort())) patch.tag_ids = mergedList((STORE.state.hosts.get(id) ?? host).tags.map(t => t.id), drawn, wanted);
    if (!Object.keys(patch).length) return closeModal();
    button.disabled = true;
    try { await hubSend('PATCH', `/hosts/${id}`, patch); closeModal(); toast('Saved'); }
    catch (e) {
      button.disabled = false;
      if (e.code === 'host_name_taken') fieldErr($('#he-name'), e.message);
      else showError(e, {button, inputs: Object.fromEntries(['name', ...TEXTS, 'notes'].map(key => [key, $(`#he-${key}`)]))});
    }
  }
  function confirmDelete(){
    const typed = [...ui.body.childNodes], back = () => { ui.body.replaceChildren(...typed); syncReadOnly(ui.scrim); $('#he-name').focus({preventScroll: true}); };
    ui.paint(html`<div class="m-err" role="alert"><b>Delete ${host.name}?</b> Its metrics and events are removed for good, and its agent can no longer report. The agent stays installed on the server; to remove it, run there:</div>
      ${commandBox(`curl -fsSL '${String(STORE.state.settings?.public_url).replaceAll("'", `'\\''`)}/install.sh' | sudo sh -s -- --uninstall --purge`)}
      <p class="m-note">With Docker Compose, run this in the folder of its compose.yaml instead:</p>${commandBox('docker compose down -v')}
      <div class="m-foot"><span class="sp"></span><button class="ghost btn" id="he-keep">Keep host</button><button class="ghost danger btn" id="he-delete-yes">Delete host</button></div>`, '#he-keep');
    $('#he-keep').onclick = back;
    $('#he-delete-yes').onclick = e => { e.currentTarget.disabled = true; hubSend('DELETE', `/hosts/${id}`).catch(error => { showError(error); back(); }); };
  }
  form();
}
