/* ───────── 5-State Resilience (Live / Loading / Stale / Offline) & Mobile Nav ───────── */
/* Loading draws the shape of the page being loaded (not always the Overview), from a few shared blocks. */
function renderSkeleton(){
  const b = (h, w) => html`<i class="sk-b" style="height:${h}px;width:${w}%"></i>`;
  const strip = n => html`<div class="sk-strip ${n === 4 ? 'u' : ''}" style="--n:${n}">${Array.from({length: n}, () => html`<div class="sk-cell">${b(10, 48)}${b(24, 62)}</div>`)}</div>`;
  const rows = (n, ws, cols) => html`<div class="sk-tbl">${Array.from({length: n}, () => html`<div class="sk-tr" style="grid-template-columns:${cols}">${ws.map(w => b(14, w))}</div>`)}</div>`;
  const list = n => html`<div class="sk-side">${Array.from({length: n}, (_, i) => html`<div class="sk-li">${b(13, 58 + i * 7 % 30)}${b(10, 40)}</div>`)}</div>`;
  const card = h => html`<div class="sk-card" style="height:${h}px">${b(10, 30)}${b(24, 40)}</div>`;
  const body = S.route === 'overview' && S.host ? html`<div class="sk-split sk-host">${list(9)}<div class="sk-main">${b(22, 30)}<div class="sk-cards">${Array(4).fill(card(150))}</div>${card(220)}</div></div>`
    : S.route === 'overview' ? html`<div class="sk-wrap">${strip(6)}${rows(7, [72, 54, 60, 44, 44, 88], '1.5fr 1fr 1fr .8fr .8fr 1.2fr')}</div>`
    : S.route === 'incidents' && isMobile() && mIncOpen ? html`<div class="sk-mstory">${b(12, 30)}${b(26, 80)}${b(14, 92)}${b(14, 84)}${b(14, 60)}${card(230)}<div class="sk-actbar">${b(11, 46)}<div>${b(44, 100)}${b(44, 100)}${b(44, 100)}</div></div></div>`
    : S.route === 'incidents' ? html`<div class="sk-split sk-inc">${list(6)}<div class="sk-main">${b(12, 18)}${b(24, 52)}${b(14, 86)}${b(14, 70)}${card(200)}</div></div>`
    : S.route === 'uptime' ? html`<div class="sk-wrap">${strip(4)}<div class="sk-usplit">${rows(8, [64, 50, 80, 50, 50], 'minmax(0,1fr) 132px 186px 58px 70px')}${card(320)}</div></div>`
    : S.route === 'logs' ? html`<div class="sk-wrap sk-logs"><div class="sk-tools">${b(36, 100)}<i class="sk-b sk-seg"></i></div><div class="sk-card sk-hist">${b(12, 22)}${b(64, 100)}</div><div class="sk-tbl sk-lt">${Array.from({length: 18}, () => html`<div class="sk-tr sk-lr">${[80, 60, 70, 60, 84].map(w => b(12, w))}</div>`)}</div></div>`
    : S.route === 'alerts' ? html`<div class="sk-al"><div class="sk-astat">${b(12, 9)}${b(12, 10)}${b(12, 11)}</div><div class="sk-split sk-asplit"><div class="sk-alist"><div class="sk-chips">${b(24, 12)}${b(24, 12)}${b(24, 12)}${b(24, 10)}</div>${rows(9, [62, 46, 50, 52, 30], 'minmax(0,1.6fr) 1fr 1fr 1fr 36px')}</div><div class="sk-main">${b(12, 40)}${b(24, 60)}${b(28, 52)}${b(14, 90)}${card(220)}</div></div></div>`
    : html`<div class="sk-set"><div class="sk-shead"><div>${b(26, 26)}${b(12, 44)}</div><i class="sk-b" style="width:214px;height:34px"></i></div>${b(10, 12)}<div class="sk-srow"><div>${b(13, 20)}${b(11, 46)}</div><i class="sk-b" style="width:118px;height:30px"></i></div><div class="sk-sgrid">${Array(7).fill(html`<div class="sk-card" style="height:62px"></div>`)}</div><div class="sk-srow"><div>${b(13, 24)}${b(11, 60)}</div><i class="sk-b" style="width:84px;height:30px"></i></div></div>`;
  return html`<div class="sk-page" role="progressbar" aria-busy="true" aria-label="Loading">${body}</div>`;
}
/* Data freshness on the app clock: while live and unpaused the data is as new as "now"; otherwise it is as old as the
   moment it stopped (the clock in the status bar and the snapshot time freeze there). */
const freshAt = () => DEMO && LIVE.state === 'live' && LIVE.on ? appNow() : LIVE.dataAt;
const hms = t => fmtT(t).slice(0, 8);
const fmtAgo = sec => sec < 1 ? 'just now' : sec < 60 ? `${sec}s ago` : sec < 3600 ? `${sec / 60 | 0}m ${String(sec % 60).padStart(2, '0')}s ago` : `${sec / 3600 | 0}h ${String(sec % 3600 / 60 | 0).padStart(2, '0')}m ago`;
/* The banner lives outside #view and floats over the bottom of the page (see .state-bar), so it moves nothing and re-renders never rebuild it.
   Screen readers hear one sentence per state change through #dstate-say; the ticking counters are not a live region. */
let bannerState = 'live';
function syncBanner(){
  const box = document.getElementById('dstate'); if (!box) return;
  const st = LIVE.state;
  if (st !== bannerState){
    const was = bannerState; bannerState = st;
    const show = st === 'stale' || st === 'offline';
    if (!show && box.contains(document.activeElement)) document.getElementById('view').focus({preventScroll: true});   // its button leaves with it: focus goes to the page, not to body
    box.hidden = !show; box.className = 'state-bar ' + (show ? st : '');
    setHTML(box, st === 'stale' ? html`${ICON.warn}<span class="sb-m"><b>Data last updated <span class="ds-ago"></span></b><span class="ds-sub"><i class="ds-dot"> · </i><span class="ds-next"></span> Read-only until then.</span></span><button class="ghost btn" data-act="retryconn">Retry now</button>`
      : st === 'offline' ? html`${ICON.crit}<span class="sb-m"><b>Connection lost</b><span class="ds-sub"><i class="ds-dot"> · </i>${LIVE.dataAt ? html`Cached snapshot from <span class="mono">${hms(LIVE.dataAt)}</span>. Read-only until reconnected.` : 'Nothing has been loaded yet.'}</span></span><button class="ghost primary btn" data-act="retryconn">Reconnect</button>` : '');
    const say = document.getElementById('dstate-say');
    if (say) say.textContent = st === 'stale' ? `Data is stale. Last update ${hms(LIVE.dataAt)}. Reconnecting automatically. Read-only until then.` : st === 'offline' ? `Connection lost. ${LIVE.dataAt ? `Showing cached snapshot from ${hms(LIVE.dataAt)}. Read-only until reconnected.` : 'Nothing has been loaded yet.'}` : st === 'loading' ? 'Loading data.' : st === 'polling' ? 'Updating every 5 s.' : was === 'loading' ? 'Data loaded.' : 'Live data restored.';
  }
  if (st === 'stale'){
    const now = appNow();
    while (DEMO && LIVE.retryAt <= now){ LIVE.retryAt += 8000; LIVE.attempt++; }   // catches up after a hidden tab instead of counting visible ticks
    const put = (sel, v) => { const el = box.querySelector(sel); if (el && el.textContent !== String(v)) el.textContent = v; };
    put('.ds-ago', fmtAgo(Math.floor((now - LIVE.dataAt) / 1000))); put('.ds-next', LIVE.retryAt ? `Reconnecting in ${Math.max(0, Math.ceil((LIVE.retryAt - now) / 1000))}s (attempt ${LIVE.attempt})…` : 'Reconnecting…');
  }
}
/* Read-only while the connection is down (stale = reconnecting, offline = lost). Anything that would change something
   on the server is disabled with its reason instead of pretending to succeed or queueing for later: a restart or an
   acknowledge replayed minutes later, after someone else already acted, would be worse than a clear "not now" (c1).
   One list, one attribute, one click gate; the banner says "read-only" so the reason is on screen, not only on hover. */
const readOnly = () => LIVE.state === 'stale' || LIVE.state === 'offline';
const RO_SEL = ['hostpause', 'hostedit', 'diskswitch', 'dismisssteps', 'urun', 'upause', 'move', 'incmute', 'atoggle', 'amenu', 'amute', 'aunmute', 'aurg', 'aquiet', 'atest', 'apreset', 'bkrun', 'bkverify', 'addhost', 'newcheck', 'uedit', 'newrule', 'aedit', 'adup', 'chartalert', 'newwin', 'winedit', 'qedit', 'hbedit', 'hbtest', 'newchan', 'chedit', 'lsrc', 'lsrcall', 'areset', 'alogpick']
  .map(a => `[data-act="${a}"]`).concat('#ah-create', '#ah-change', '#he-save', '#he-delete', '#he-delete-yes', '#nc-save', '#nc-delete', '#nc-delete-yes', '#nc-allow', '#re-save', '#re-delete', '#re-delete-yes', '#mw-save', '#mw-delete', '#mw-delete-yes', '#q-save', '#hb-save', '#hb-remove', '#hb-remove-yes', '#ch-save', '#ch-delete', '#ch-delete-yes', '#ch-test', '#bk-save', '[data-hub-save]', '#hub-yes', '[data-admin]').join(',');
const RO_WHY = 'Needs a connection. Reconnect first.';
const ROLE_WHY = 'You are a viewer now. Only an admin can change this.';
const WRITE_SEL = RO_SEL + ',[data-act=check]';
function syncReadOnly(root = document){
  if (!CAN_WRITE) root.querySelectorAll(WRITE_SEL).forEach(b => { if (!b.closest('#modal-scrim')) b.remove(); });
  const offline = readOnly() ? RO_WHY : '', admin = CAN_WRITE ? offline : ROLE_WHY, said = CAN_WRITE ? '' : ROLE_WHY, sp = document.querySelector('#modal-scrim .m-foot .sp');
  if (sp && !sp.closest('[data-own]') && sp.textContent !== said) setHTML(sp, said && html`<span class="warn-ink" role="alert">${said}</span>`);
  root.querySelectorAll(RO_SEL + ',[data-mine]').forEach(b => {
    const why = b.matches('[data-mine]') ? offline : admin;
    if (b.dataset.held || why === (b.getAttribute('aria-disabled') ? b.dataset.why : '')) return;
    b.dataset.title0 ??= b.getAttribute('title') ?? ''; b.dataset.why = why;
    b.title = why || b.dataset.title0; if (!b.title) b.removeAttribute('title');
    why ? b.setAttribute('aria-disabled', 'true') : b.removeAttribute('aria-disabled');
  });
}
document.addEventListener('click', e => {
  const off = e.target.closest?.('[aria-disabled=true]'); if (!off) return;
  e.preventDefault(); e.stopImmediatePropagation();
  const said = [...document.querySelectorAll('#toasts .toast:not([data-leave]) .t-msg')].some(m => m.textContent === off.title);
  if (off.title && !said && off.closest('#modal-scrim')) toast(off.title);
}, true);
function placeBanner(){
  const box = document.getElementById('dstate'), main = box?.parentElement; if (!main) return;
  const ab = !box.hidden && document.querySelector('#view .actbar');
  main.style.setProperty('--ds-lift', ab && ab.offsetParent ? ab.offsetHeight + 'px' : '0px');
  main.style.setProperty('--ds-h', box.hidden ? '0px' : box.offsetHeight + 'px');
}
addEventListener('resize', () => placeBanner());
function syncStatusBar(){
  const liveEl = document.getElementById('sb-live'), lbl = document.getElementById('sb-state-lbl'), pb = document.getElementById('sb-pause-btn');
  if (lbl) lbl.textContent = LIVE.state[0].toUpperCase() + LIVE.state.slice(1);
  if (pb) pb.textContent = LIVE.on ? 'Pause live' : 'Resume live';
  const note = document.getElementById('sb-note'), polling = LIVE.state === 'polling';
  if (note) note.hidden = !polling;
  if (liveEl){
    liveEl.classList.remove('paused', 'stale', 'offline', 'loading');
    if (LIVE.state !== 'live') liveEl.classList.add(polling ? 'paused' : LIVE.state);
    else if (!LIVE.on) liveEl.classList.add('paused');
    const t = freshAt() ? hms(freshAt()) : '--:--:--', el = document.getElementById('sb-time');
    if (el && el.textContent !== t) el.textContent = t;
    liveEl.dataset.tip = LIVE.state === 'live' ? (LIVE.on ? 'Live' : 'Paused') : polling ? note.textContent : LIVE.state[0].toUpperCase() + LIVE.state.slice(1);
    liveEl.dataset.tipSub = !freshAt() ? 'Nothing has been loaded yet' : LIVE.state === 'offline' ? `Cached snapshot ${t} ${ZONE}` : `Last update ${t} ${ZONE}`;
  }
}
function setDataState(st){
  if (!STATE_LIST.includes(st)) return;
  LIVE.dataAt = freshAt();   // stamped before the state changes: the moment the data stopped being fresh
  if (st === 'stale' && LIVE.state !== 'stale'){ LIVE.retryAt = appNow() + 6000; LIVE.attempt = 1; }
  LIVE.state = st;
  if (DEMO){
    const u = new URL(location);
    if (st === 'live') u.searchParams.delete('state'); else u.searchParams.set('state', st);
    history.replaceState(null, '', u);
  }
  render();
}
function renderMobileNav(){
  const nav = document.getElementById('mnav'); if (!nav) return;
  const open = openIncidents();
  const moreActive = ['logs','alerts','settings','backups'].includes(S.route);
  setHTML(nav, html`
    <button class="btn" data-act="nav" data-arg="overview" ${S.route === 'overview' ? html`aria-current="page"` : ''}>${I.grid}<span>Overview</span></button>
    ${PENDING.has('incidents') ? '' : html`<button class="btn" data-act="nav" data-arg="incidents" ${S.route === 'incidents' ? html`aria-current="page"` : ''}>${I.siren}<span>Incidents</span>${open ? html`<span class="mbadge num">${open > 99 ? '99+' : open}</span>` : ''}</button>`}
    ${PENDING.has('uptime') ? '' : html`<button class="btn" data-act="nav" data-arg="uptime" ${S.route === 'uptime' ? html`aria-current="page"` : ''}>${I.pulse}<span>Uptime</span></button>`}
    <button class="btn" data-act="mmore" ${moreActive ? html`aria-current="page"` : ''}>${I.sliders}<span>More</span></button>`);
  if (PENDING.size) nav.style.gridTemplateColumns = `repeat(${nav.children.length},1fr)`;
}

