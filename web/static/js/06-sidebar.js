/* ───────── Sidebar ───────── */
/* state: root (Overview, no host) · active (Overview with a host open) · idle (another page, a host still open in Overview) · none */
function overviewBtn(h, state, host, {anim = '', interactive = true} = {}){
  let icon = I.grid, text = html`<span class="lbl">Overview</span>`, tail = '', cls = '', after = '';
  const name = nameOf(host);
  if (state === 'active' || state === 'idle'){
    const here = state === 'active';
    if (h === 1) icon = here ? I.upLevel : I.downIn;
    if (h === 2) { const box = interactive ? 'div' : 'span'; after = html`<${box} class="subnav${here ? '' : ' idle'}${anim}" aria-hidden="true"><span class="mono">${shortHost(name)}</span></${box}>`; }
    if (h === 3) tail = html`<span class="hostchip mono tail">${midCut(shortHost(name))}</span>`;
    if (h === 4) cls = ' soft';
    if (h === 5) tail = html`<span class="esc-key tail">${here ? 'Esc' : 'O'}</span>`;
    if (h === 6){ icon = here ? I.back : I.downIn; text = here ? html`<span class="lbl lbl-swap">All hosts</span>` : html`<span class="lbl lbl-swap lbl-host mono">${shortHost(name)}</span>`; }
    if (h === 7) tail = html`<span class="chev-tail tail">${I.chev}</span>`;
  }
  const title = state === 'active' ? `Viewing ${name}. Back to all hosts (Esc)` : state === 'idle' ? `Return to ${name} (O)` : '';
  const attrs = interactive ? html`data-act="nav" data-arg="overview"` : html`tabindex="-1" aria-hidden="true"`;
  const current = state === 'active' || state === 'root';
  const tag = interactive ? 'button' : 'span';  // previews sit inside a <button>, and a button inside a button breaks the page
  return html`<${tag} class="nav-i btn${cls}${anim}" ${attrs} ${current ? html`aria-current="page"` : ''} ${title && interactive ? html`title="${title}" aria-label="Overview, ${title}"` : ''}><span class="ico ${anim && (h === 1 || h === 6) ? 'swap' : ''}">${icon}</span>${text}${tail}</${tag}>${after}`;
}
const currentOpenHost = () => S.route === 'overview' ? S.host : (LAST.overview.split('/')[2] || null);
/* Collapsed rail: Overview stays an icon, and an open host hangs under it as its own tile. */
function overviewRail(state, host, anim){
  const here = state === 'active';
  const tip = here ? html`data-tip="All hosts" data-tip-sub="Esc"` : html`data-tip="Overview"`;
  const btn = html`<button class="nav-i btn${here ? ' parent' : ''}" data-act="${here ? 'close' : 'nav'}" data-arg="overview" ${state === 'root' ? html`aria-current="page"` : ''} ${tip} aria-label="${here ? 'Back to all hosts (Esc)' : 'Overview'}">${I.grid}<span class="lbl">Overview</span></button>`;
  if (!host) return btn;
  const h = byId(host), st = h && h.status === 'warn' ? html`<svg class="st warn" viewBox="0 0 16 16" aria-hidden="true"><path class="bg" d="M8 2 14.5 13.5h-13z"/><path class="gl" d="M8 6.6v2.9M8 11.4v.01"/></svg>`
    : h && h.status === 'crit' ? html`<svg class="st crit" viewBox="0 0 16 16" aria-hidden="true"><circle class="bg" cx="8" cy="8" r="6.2"/><path class="gl" d="m5.9 5.9 4.2 4.2m0-4.2-4.2 4.2"/></svg>` : '';
  return [btn, html`<button class="rail-host btn${anim.includes('nest-in') ? ' nest-in' : ''}" data-act="host" data-arg="${host}" ${here ? html`aria-current="page"` : ''} data-tip="${nameOf(host)}" data-tip-mono data-tip-sub="${here ? 'Open now' : 'Return · O'}" aria-label="${nameOf(host)}${h && h.status !== 'ok' ? (h.status === 'crit' ? ', critical' : ', warning') : ''}${here ? ', open' : ', return (O)'}">${I.server}${st}</button>`];
}
const railGoesOn = side => side.classList.toggle('goes-on', side.scrollHeight - side.scrollTop - side.clientHeight > 8);
document.getElementById('side').addEventListener('scroll', e => railGoesOn(e.currentTarget), {passive: true});
addEventListener('resize', () => railGoesOn(document.getElementById('side')));
function renderSide(){   // also called on its own (sidebar toggle): it keeps focus the same way render() does
  const f = focusSnap(), open = openIncidents();
  const openHost = currentOpenHost();
  const state = S.route === 'overview' ? (S.host ? 'active' : 'root') : (openHost ? 'idle' : 'none');
  const anim = iconSwap ? (openHost ? ' nest-in' : HINT === 4 ? ' nest-out' : '') : '';
  const side = document.getElementById('side'), collapsed = ROOT.dataset.side === 'collapsed', rail = collapsed && !side.classList.contains('closing');
  side.classList.toggle('rail', rail);
  const item = ([key, label, ic]) => key === 'overview' ? (rail ? overviewRail(state, openHost, anim) : overviewBtn(HINT, state, openHost, {anim})) :
    html`<button class="nav-i btn" data-act="nav" data-arg="${key}" data-tip="${label}" aria-label="${label}${key === 'incidents' && open ? `, ${fmtN(open)} open` : ''}${later(key) ? ', soon' : ''}" ${key === 'incidents' && open ? html`data-tip-sub="${fmtN(open)} open"` : ''} ${later(key) ? html`data-tip-sub="Soon"` : ''} ${S.route === key ? html`aria-current="page"` : ''}>${ic}<span class="lbl">${label}</span> ${later(key) && !rail ? html`<span class="hostchip tail">Soon</span>` : ''}${key === 'incidents' && open ? html`<span class="badge num" aria-hidden="true">${rail && open > 99 ? '99+' : fmtN(open)}</span>` : ''}</button>`;
  const groups = scopeGroups();
  setHTML(side, html`
    <div class="brand">${collapsed ? html`<button class="mark-btn btn" data-act="side" data-tip="Expand sidebar" data-tip-sub="[" aria-label="Expand sidebar ([)">${markHTML()}<span class="exp">${I.panel}</span></button>` : markHTML()}<div><b>hostwatch</b><small>Ops panel${HUB_VERSION ? ` · ${/^\d/.test(HUB_VERSION) ? 'v' : ''}${HUB_VERSION}` : ''}</small></div><button class="side-tog btn" data-act="side" data-tip="Collapse sidebar" data-tip-sub="[" data-tip-always aria-label="Collapse sidebar ([)">${I.panel}</button></div>
    <div class="sec">Observe</div><nav class="nav" aria-label="Observe">${SECTIONS.observe.filter(([k]) => offers(k)).map(item)}</nav>
    <div class="sec">Configure</div><nav class="nav" aria-label="Configure">${SECTIONS.configure.filter(([k]) => offers(k) || k === 'backups' && unread()).map(item)}</nav>
    <div class="sec">Scope</div><nav class="nav" aria-label="Scope">${rail ? html`<button class="nav-i btn scope-btn" data-act="scopemenu" aria-haspopup="dialog" aria-expanded="${flyOpen()}" ${S.scope !== 'All' ? 'data-filtered' : ''} data-tip="Scope" data-tip-sub="${[scopeName(S.scope), scopeCount(groups.find(g => g[0] === S.scope)?.[1] ?? 0)].filter(Boolean).join(' · ')}" aria-label="Scope: ${scopeName(S.scope)}">${I.layers}<span class="lbl">Scope</span></button>` : groups.map(g => html`<button class="scope-i btn" data-act="scope" data-arg="${g[0]}" aria-pressed="${S.scope === g[0]}" title="${scopeName(g[0])}"><span class="sl">${scopeName(g[0])}</span><span class="n num">${scopeCount(g[1])}</span></button>`)}</nav>
    <div class="side-foot"><span class="av" aria-hidden="true">${TEAM.initials}</span><div class="who" title="${TEAM.name}${TEAM.oncall ? ` · on call: ${TEAM.oncall}` : TEAM.role ? ` · ${TEAM.role}` : TEAM.name ? ' · no one on call' : ''}"><b class="team">${TEAM.name}</b>${TEAM.oncall ? html`<span>on call: ${TEAM.oncall}</span>` : TEAM.role ? html`<span>${TEAM.role}</span>` : TEAM.name ? html`<span class="nobody">No on-call</span>` : ''}</div>
      <button class="theme-btn tune-btn btn" data-act="tune" aria-expanded="${tuneOpen()}" aria-controls="tune" aria-label="Customize (,)" title="Customize (,)">${I.sliders}</button>
      <button class="theme-btn btn" data-act="theme" aria-label="Switch theme" title="Switch theme"><span class="i-sun">${I.sun}</span><span class="i-moon">${I.moon}</span></button></div>`);
  railGoesOn(side);
  focusRestore(f);
}

