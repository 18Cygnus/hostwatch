/* ───────── Top bar ───────── */
function renderTop(){
  const scope = S.scope === 'All' ? 'All hosts' : S.scope;
  let left;
  if (S.route === 'overview' && S.host) left = html`<button class="back btn" data-act="close" aria-label="Back to all hosts (Esc)">${I.back}</button><button data-act="close">Overview</button><span class="sep">/</span><b title="${nameOf(S.host)}">${nameOf(S.host)}</b>`;
  else if (S.route === 'overview') left = html`<span>Overview</span><span class="sep">/</span><b>${scope}</b>`;
  else if (S.route === 'incidents' && mIncOpen && isMobile()) left = html`<button class="back btn" data-act="mincback" aria-label="Back to incidents">${I.back}</button><b>Incidents</b><span class="sep">/</span>${incLabel()}`;
  else if (S.route === 'incidents') left = html`<b>Incidents</b><span class="sep">/</span><span>${scope}</span>`;
  else if (S.route === 'logs') left = later('logs') ? html`<b>Logs</b>` : html`<b>Logs</b><span class="sep">/</span><span>${scope}</span>`;
  else if (S.route === 'uptime') left = html`<b>Uptime checks</b><span class="sep">/</span><span>${scope}</span>`;
  else if (S.route === 'alerts') left = html`<b>Alert rules</b><span class="sep">/</span><span>${scope}</span>`;
  else if (S.route === 'backups') left = html`<button data-act="nav" data-arg="settings">Settings</button><span class="sep">/</span><b>Backups</b>`;
  else left = settingsName() ? html`<span>Settings</span><span class="sep">/</span><b>${settingsName()}</b>` : html`<b>Settings</b>`;
  const seg = (act, cur, vals) => html`<div class="seg" role="group" aria-label="Range">${vals.map(r => html`<button class="btn" data-act="${act}" data-arg="${r}" aria-pressed="${cur === r}">${r}</button>`)}</div>`;
  const mCmd = html`<button class="ghost btn m-only" data-act="cmdk" aria-label="Search commands" style="padding:0 9px;height:32px">${I.search}</button>`;
  const right = S.route === 'overview' && S.host ? html`<div class="top-acts"><span class="live"><span class="kbd">↑</span><span class="kbd">↓</span> switch host <span class="kbd">Esc</span> back</span>${mCmd}</div>`
    : S.route === 'overview' ? html`<div class="top-acts">${mCmd}${PENDING.has('addhost') ? '' : html`<button class="ghost primary btn" data-act="addhost">${I.plus}Add host</button>`}</div>`
    : S.route === 'uptime' ? html`<div class="top-acts">${seg('urange', S.urange, ['24h', '7d', '90d'])}${mCmd}<button class="ghost primary btn new-check" data-act="newcheck">${I.plus}New check</button></div>`
    : S.route === 'alerts' ? html`<div class="top-acts"><div class="seg atabs" role="group" aria-label="Section">${[['rules', 'Rules'], ...(PENDING.has('maintenance') ? [] : [['maintenance', 'Maintenance']]), ['channels', 'Channels']].map(([k, t]) => html`<button class="btn" data-act="atab" data-arg="${k}" aria-pressed="${AL.tab === k}">${t}</button>`)}</div>${mCmd}<button class="ghost primary btn" data-act="${AL.tab === 'channels' ? 'newchan' : AL.tab === 'maintenance' && !DEMO ? 'newwin' : 'newrule'}">${I.plus}${AL.tab === 'channels' ? 'Add channel' : AL.tab === 'maintenance' && !DEMO ? 'New window' : 'New rule'}</button></div>`
    : S.route === 'logs' && DEMO ? html`<div class="top-acts"><button class="live-btn btn" data-act="llive" aria-pressed="${!L.paused}" ${LIVE.state === 'live' ? liveBtnAttrs(L.paused) : html`disabled title="The live tail resumes when the connection is back"`}>${liveBtnInner(L.paused)}</button>${seg('lrange', S.lrange, ['15m', '1h', '24h', '7d'])}${mCmd}</div>`
    : html`<div class="top-acts">${mCmd}</div>`;
  setHTML(document.getElementById('top'), html`<div class="crumb">${left}</div>${right}`);
}

