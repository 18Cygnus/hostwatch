/* ───────── Sonner-style Toasts (400ms ease, pause on hover/hidden, max 3) ───────── */
/* One clock for the stack: hovering any toast (mouse only) or hiding the tab pauses every timer (B21). The stack sits
   above whatever is pinned under it (status bar, mobile nav, data banner, Incidents action bar, an open modal's footer),
   and slides left of the rule drawer only where there is room beside it (B4, B5). It moves with transforms. */
const toastCtl = new Set(); let toastHover = false;
const toastsPaused = () => toastHover || document.hidden;
const syncToastTimers = () => toastCtl.forEach(c => toastsPaused() ? c.pause() : c.arm());
document.addEventListener('visibilitychange', syncToastTimers);
function placeToasts(snap = false){
  const box = document.getElementById('toasts');
  if (!box || !box.querySelector('.toast:not([data-leave])')) return;
  const s = document.getElementById('modal-scrim'), open = !s.hidden && !s.hasAttribute('data-leave');
  const drawer = open && s.classList.contains('drawer-mode') ? s.querySelector('.modal') : null;
  let tx = drawer && innerWidth >= 940 ? -drawer.offsetWidth : 0;
  const edge = innerWidth - parseFloat(getComputedStyle(box).right), tr = tuneOpen() && !open ? tune.getBoundingClientRect() : null;
  if (tr && tr.right > edge + tx - box.offsetWidth && tr.left < edge + tx && tr.left - 12 - box.offsetWidth >= 8) tx = tr.left - 12 - edge;   // beside the Customize panel, not under it (c6)
  const right = edge + tx, left = right - box.offsetWidth, H = innerHeight, h = box.offsetHeight;
  const rs = [...document.querySelectorAll('.statusbar, .mnav, #gate :is([type=submit], .m-chk), #dstate:not([hidden]), .actbar, .dkm:not([hidden]), #msheet-scrim:not([hidden]):not([data-leave]) .msheet' + (open ? ', #modal-scrim .m-foot' : '') + (tr ? ', #tune' : ''))]
    .map(e => e.getBoundingClientRect()).filter(r => r.height && r.right > left && r.left < right && r.top < H).sort((a, b) => b.bottom - a.bottom);
  let lift = 12;
  for (const r of rs) if (r.bottom > H - lift - h && r.top < H - lift) lift = H - r.top + 10;
  box.classList.toggle('snap', snap);
  box.style.setProperty('--tx', tx + 'px'); box.style.setProperty('--ty', Math.round(lift) + 'px');
  if (snap){ void box.offsetWidth; box.classList.remove('snap'); }
}
addEventListener('resize', () => placeToasts(true));
/* FLIP for the toasts that stay: measure where they are on screen, change the DOM, then slide them from there. */
function flipToasts(box){
  const was = new Map([...box.children].map(t => [t, t.getBoundingClientRect().top]));
  return () => {
    if (reduced() || ROOT.classList.contains('still')) return;
    was.forEach((y, t) => {
      if (!t.isConnected || t.hasAttribute('data-leave')) return;
      t.getAnimations().forEach(a => { if (a.id === 'flip') a.cancel(); });
      const dy = Math.round(y - t.getBoundingClientRect().top);
      if (dy) t.animate([{translate: `0 ${dy}px`}, {translate: '0 0'}], {duration: 400, easing: 'ease', id: 'flip'});
    });
  };
}
const toastBox = document.getElementById('toasts');
toastBox?.addEventListener('pointerenter', e => { if (e.pointerType === 'mouse'){ toastHover = true; syncToastTimers(); } });
toastBox?.addEventListener('pointerleave', () => { if (toastHover){ toastHover = false; syncToastTimers(); } });
function toast(msg, {action, onAction, duration = 3600, topic} = {}){
  const box = toastBox; if (!box) return;
  const same = topic && box.querySelector(`.toast[data-topic=${topic}]:not([data-leave])`);
  if (same) return same.hwAgain(msg, duration);
  const first = !box.querySelector('.toast:not([data-leave])');
  [...box.querySelectorAll('.toast:not([data-leave])')].slice(0, -2).forEach(t => t.hwClose());   // at most 3: the oldest leave
  const flip = flipToasts(box);
  const el = document.createElement('div');
  el.className = 'toast'; el.setAttribute('data-enter', ''); if (topic) el.dataset.topic = topic;
  setHTML(el, html`<span class="t-msg">${msg}</span>${action ? html`<button class="t-act btn">${action}</button>` : ''}<button class="t-x btn" aria-label="Dismiss">${I.x}</button>`);
  box.append(el); flip(); placeToasts(first);
  void el.offsetWidth; el.removeAttribute('data-enter');
  const c = {rem: duration, start: 0, timer: 0,
    arm(){ if (c.timer || toastsPaused()) return; c.start = performance.now(); c.timer = setTimeout(close, c.rem); },
    pause(){ if (!c.timer) return; clearTimeout(c.timer); c.timer = 0; c.rem = Math.max(400, c.rem - (performance.now() - c.start)); }};
  const close = el.hwClose = () => {
    if (el.hasAttribute('data-leave')) return;
    clearTimeout(c.timer); toastCtl.delete(c); el.setAttribute('data-leave', '');
    setTimeout(() => {
      const f = flipToasts(box); el.remove(); f();
      if (!box.children.length) toastHover = false;   // removed under a resting pointer: no pointerleave comes
      placeToasts();
    }, reduced() || ROOT.classList.contains('still') ? 0 : 200);
  };
  el.hwAgain = (text, ms) => { el.querySelector('.t-msg').textContent = text; c.pause(); c.rem = ms; c.arm(); placeToasts(); };
  el.querySelector('.t-x').addEventListener('click', close);
  if (action && onAction) el.querySelector('.t-act').addEventListener('click', () => { onAction(); close(); });
  toastCtl.add(c); c.arm();
}

let paneHost = null, rowSeen = '', placeSeen = '';
/* A selector to focus after the next render, when the element that had focus was rebuilt by it (focus after Save, B22). */
let pendingFocus = null;
/* render() rebuilds #side, #top, #mnav and #view. Whatever had focus there gets it back on its new copy, found by a
   stable key (id, data-act + data-arg, or data-focus-key) inside the same region, with the caret and selection of a
   text field kept. One place for every re-render (c4); pendingFocus is only for moving focus somewhere else. */
function focusSnap(){
  const a = document.activeElement, region = a?.closest?.('#side, #top, #mnav, #view'); if (!region) return null;
  const sel = a.id ? '#' + CSS.escape(a.id) : focusKey(a) || (a.dataset.focusKey != null ? `[data-focus-key="${CSS.escape(a.dataset.focusKey)}"]` : null);
  const grp = a.closest('.actbar, .tabs, .seg, .dk-list');   // if the control itself is gone (Acknowledge after acknowledging), its group keeps focus
  return sel && {region: region.id, sel, grp: grp && '.' + grp.classList[0], s: a.selectionStart ?? null, e: a.selectionEnd ?? null, d: a.selectionDirection};
}
function focusRestore(f){
  if (!f || (document.activeElement && document.activeElement !== document.body)) return;
  const reg = document.getElementById(f.region), el = reg?.querySelector(f.sel) || (f.grp && (reg?.querySelector(f.grp + ' [aria-checked=true]') || reg?.querySelector(f.grp + ' button:not([aria-disabled=true])'))) || (f.grp === '.dk-list' && reg?.querySelector('[data-act=diskbell]')); if (!el) return;
  el.focus({preventScroll: true});
  if (f.s != null && el.setSelectionRange) try { el.setSelectionRange(f.s, f.e, f.d); } catch (e) {}
}
let held = 0, owed = false;
const letGo = () => { clearTimeout(held); clearTimeout(sliding); held = sliding = 0; if (owed) setTimeout(render); };
const hold = (ms = 5000) => { clearTimeout(held); held = setTimeout(letGo, ms); }, release = () => { if (held) hold(50); };
addEventListener('pointerdown', e => { if (!e.button) hold(); }, true);
addEventListener('pointermove', e => { if (held && e.buttons) hold(); }, true);
addEventListener('pointerup', release, true);
addEventListener('keydown', e => { if (e.key === ' ' && !e.metaKey && !e.ctrlKey && !e.altKey) hold(); }, true);
addEventListener('keyup', e => { if (e.key === ' ') release(); }, true);
for (const type of ['click', 'pointercancel', 'contextmenu']) addEventListener(type, letGo, true);
addEventListener('blur', letGo);
function render(){
  owed = !!held || !!sliding; if (owed) return;
  pageShown();
  const prevPills = snapPills(), prevFocus = focusSnap(), hadFocus = !!document.activeElement?.closest?.('#side, #top, #mnav, #view');
  const paneKey = e => e.classList[0] + (e.dataset.rule ?? e.dataset.of ?? '');
  const panes = new Map([...document.querySelectorAll(paneHost === S.host ? '#view :is(.hlist, .detail, .ulist, .udet, .a-page, .ilist, .story)' : '#view :is(.hlist, .ilist, .story)')].map(e => [paneKey(e), e.scrollTop]));
  paneHost = S.host;
  const holdStill = !DEMO && S.route === 'incidents' && holdRows();
  renderSide(); renderTop(); renderMobileNav(); syncStatusBar(); syncBanner();
  if (STORE) syncBanners();
  const v = document.getElementById('view'), skeleton = LIVE.state === 'loading' && STORE?.state.phase !== 'ready' && !later(S.route);
  const prevCharts = snapMorph(v);
  v.classList.toggle('is-stale', LIVE.state === 'stale');
  v.classList.toggle('is-offline', LIVE.state === 'offline');
  if (NOTICE){
    setHTML(v, html`<p class="mu u-none">${NOTICE}</p>`);
  } else if (skeleton){
    setHTML(v, renderSkeleton());
  } else if (S.route === 'backups'){
    drawBackups(v);
  } else if (S.route === 'settings'){
    drawSettings(v);
  } else {
    const body = S.route === 'overview' ? (S.host ? renderHost() : renderOverview()) : S.route === 'incidents' ? renderIncidents() : S.route === 'uptime' ? renderUptime() : S.route === 'logs' ? renderLogs() : renderAlerts();
    setHTML(v, body);
  }
  /* Every page has a name: the tab title says where you are, and a page without a visible heading gets a hidden h1 so
     headings navigation has a top (c8). */
  const sec = {overview: 'Overview', incidents: 'Incidents', uptime: 'Uptime checks', logs: 'Logs', alerts: 'Alert rules', settings: 'Settings', backups: 'Backups'}[S.route] || 'hostwatch';
  const sub = S.route === 'overview' ? (S.host && nameOf(S.host)) : S.route === 'incidents' ? INC.find(i => i.id === S.inc && (mIncOpen || !isMobile()))?.title : S.route === 'uptime' ? cById(S.check)?.name : S.route === 'alerts' ? rById(AL.rule)?.name : '';
  const part = S.route === 'settings' ? settingsName() : sub;
  document.title = `${part ? part + ' · ' : ''}${sec} · hostwatch`;
  if (!enterSplit) v.querySelectorAll('.hlist, .detail, .ulist, .udet, .a-page, .ilist, .story').forEach(pane => { if (panes.has(paneKey(pane))) pane.scrollTop = panes.get(paneKey(pane)); });
  if (holdStill) holdStill();
  if (![...v.querySelectorAll('h1')].some(h => h.offsetParent)) addHTML(v, 'afterbegin', html`<h1 class="sr">${sec}</h1>`);
  fitDisks(v); fitAxis(v); syncPlots(v);
  liveEls = null; renderedSig = dataSig();
  if (!skeleton && S.route === 'logs' && DEMO){ logsAfterRender(v); syncLiveWidth(); }
  if (!skeleton && S.route === 'alerts') syncQuietWidth();
  if (!skeleton){ playMorph(prevCharts, v); playEntrance(v); }
  enterSplit &&= !!S.host && STORE?.state.screen?.data === undefined; enterInc = false; enterUp = false; enterLogs = false; enterAl = false; iconSwap = false;
  applySearch(); syncTune(); placePills(document.getElementById('top'), prevPills); placePills(v, prevPills);
  const cur = v.querySelector('.host[aria-current=true], .urow[aria-current=true], .arow[aria-current=true], .inc[aria-current=true]'), row = `${S.route}/${cur?.dataset.arg}`;
  if (row !== rowSeen || !panes.size) cur?.scrollIntoView({block:'nearest'});
  rowSeen = row;
  if (pendingFocus){ const el = document.querySelector(pendingFocus); pendingFocus = null; if (el && document.activeElement === document.body) el.focus({preventScroll: true}); }
  focusRestore(prevFocus);
  const place = [S.route, S.host, S.section, mIncOpen && S.inc, S.route === 'alerts' && AL.tab].join();
  if (placeSeen && place !== placeSeen && (hadFocus || lastInput === 'key') && document.activeElement === document.body) v.focus({preventScroll: true});
  if (tipFor && !tipFor.isConnected) hideTip();
  coverList();
  placeSeen = place;
  watchRows(v); syncRove(v); syncReadOnly(); placeBanner(); placeToasts(); keepSelect(); keepDiskPop();
  AL.menu &&= !!v.querySelector('.amute-wrap');
}
const ROVE = 'tr.row, .hlist .host, #lrows > .lrow, .inbox .inc, .alist .a-nm';
function syncRove(root = document){
  root.querySelectorAll('.alist .a-sw').forEach(x => { x.tabIndex = -1; });
  root.querySelectorAll('.grid tbody, .hlist, #lrows, .inbox, .alist').forEach(list => {
    const items = [...list.querySelectorAll(ROVE)], vis = items.filter(x => !x.hidden);
    const keep = vis.find(x => x === document.activeElement) || vis.find(x => x.getAttribute('aria-current') === 'true') || vis.find(x => x.tabIndex === 0) || vis[0];
    items.forEach(x => { x.tabIndex = x === keep ? 0 : -1; });
  });
}
document.addEventListener('keydown', e => {
  const t = e.target, wide = t.closest?.('#lrows > .lrow, .alist .arow'), row = t.closest?.(ROVE); if (!(row || wide) || e.altKey || e.ctrlKey || e.metaKey) return;
  if (wide && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')){
    const stops = wide.matches('.arow') ? [...wide.querySelectorAll('.a-nm, .a-sw')] : [wide, ...wide.querySelectorAll(':scope > button')], i = stops.indexOf(t), n = stops[i + (e.key === 'ArrowRight' ? 1 : -1)];
    if (n){ e.preventDefault(); n.focus(); } return;
  }
  if (!row || row.matches('.hlist .host, .inc, .a-nm') || t !== row || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
  const items = [...row.parentElement.querySelectorAll(ROVE)].filter(x => !x.hidden), i = items.indexOf(row);
  const n = items[e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : i + (e.key === 'ArrowDown' ? 1 : -1)];
  e.preventDefault(); e.stopImmediatePropagation();
  if (!n) return;
  row.tabIndex = -1; n.tabIndex = 0; n.focus({preventScroll: true}); n.scrollIntoView({block: 'nearest'});
}, true);
function applySearch(){
  const list = document.querySelector('.hlist'); if (!list) return;
  const q = S.q.trim().toLowerCase();
  list.querySelectorAll('.host').forEach(el => el.hidden = !!q && !el.dataset.name.toLowerCase().includes(q));
  list.querySelectorAll('[data-group]').forEach(g => { let n = g.nextElementSibling, vis = false; while (n && n.classList.contains('host')){ vis ||= !n.hidden; n = n.nextElementSibling; } g.hidden = !vis; });
  syncRove(list.parentElement);
}

