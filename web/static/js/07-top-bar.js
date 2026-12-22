/* ───────── Top bar ───────── */
function renderTop(){
  const scope = S.scope === 'All' ? 'All hosts' : S.scope;
  let left;
  if (S.route === 'overview' && S.host) left = `<button class="back btn" data-act="close" aria-label="Back to all hosts (Esc)">${I.back}</button><button data-act="close">Overview</button><span class="sep">/</span><b>${esc(S.host)}</b>`;
  else if (S.route === 'overview') left = `<span>Overview</span><span class="sep">/</span><b>${esc(scope)}</b>`;
  else if (S.route === 'incidents' && mIncOpen && isMobile()) left = `<button class="back btn" data-act="mincback" aria-label="Back to incidents">${I.back}</button><b>Incidents</b><span class="sep">/</span><span class="mono">${esc(S.inc || '')}</span>`;
  else if (S.route === 'incidents') left = `<b>Incidents</b><span class="sep">/</span><span>${esc(scope)}</span>`;
  else if (S.route === 'logs') left = `<b>Logs</b><span class="sep">/</span><span>${esc(scope)}</span>`;
  else if (S.route === 'uptime') left = `<b>Uptime checks</b><span class="sep">/</span><span>${esc(scope)}</span>`;
  else if (S.route === 'alerts') left = `<b>Alert rules</b><span class="sep">/</span><span>${esc(scope)}</span>`;
  else left = `<b>Settings</b>`;
  const seg = (act, cur, vals) => `<div class="seg" role="group" aria-label="Range">${vals.map(r => `<button class="btn" data-act="${act}" data-arg="${r}" aria-pressed="${cur === r}">${r}</button>`).join('')}</div>`;
  const mCmd = `<button class="ghost btn m-only" data-act="cmdk" aria-label="Search commands" style="padding:0 9px;height:32px">${I.search}</button>`;
  const right = S.route === 'overview' && S.host ? `<div class="top-acts"><span class="live"><span class="kbd">↑</span><span class="kbd">↓</span> switch host <span class="kbd">Esc</span> back</span>${mCmd}</div>`
    : S.route === 'overview' ? `<div class="top-acts">${mCmd}<button class="ghost primary btn" data-act="addhost">${I.plus}Add host</button></div>`
    : S.route === 'uptime' ? `<div class="top-acts">${seg('urange', S.urange, ['24h', '7d', '90d'])}${mCmd}<button class="ghost primary btn new-check" data-act="newcheck">${I.plus}New check</button></div>`
    : S.route === 'alerts' ? `<div class="top-acts"><div class="seg atabs" role="group" aria-label="Section">${[['rules', 'Rules'], ['maintenance', 'Maintenance'], ['channels', 'Channels']].map(([k, t]) => `<button class="btn" data-act="atab" data-arg="${k}" aria-pressed="${AL.tab === k}">${t}</button>`).join('')}</div>${mCmd}<button class="ghost primary btn" data-act="newrule">${I.plus}New rule</button></div>`
    : S.route === 'logs' ? `<div class="top-acts"><button class="live-btn btn" data-act="llive" aria-pressed="${!L.paused}" ${LIVE.state === 'live' ? liveBtnAttrs(L.paused) : 'disabled title="The live tail resumes when the connection is back"'}>${liveBtnInner(L.paused)}</button>${seg('lrange', S.lrange, ['15m', '1h', '24h', '7d'])}${mCmd}</div>`
    : `<div class="top-acts">${mCmd}</div>`;
  document.getElementById('top').innerHTML = `<div class="crumb">${left}</div>${right}`;
}

