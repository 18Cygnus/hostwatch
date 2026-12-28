/* ───────── Sidebar collapse, scope flyout, rail tooltips ───────── */
const SIDE_MS = 260, SIDE_EASE = 'cubic-bezier(0.32, 0.72, 0, 1)';   // drawer curve: quick start, long soft landing
let sideGhost = null;
const translateXOf = el => { const t = getComputedStyle(el).transform; return t && t !== 'none' ? new DOMMatrixReadOnly(t).m41 : 0; };
function setCollapsed(c, {instant = false, persist = true} = {}){
  hideTip(); setFly(false);
  const side = document.getElementById('side'), main = document.querySelector('.main');
  const animate = !instant && !reduced() && !ROOT.classList.contains('still');
  // where the content edge is on screen right now (a toggle can land mid-slide)
  const shownEdge = side.getBoundingClientRect().width + translateXOf(main);
  main.getAnimations().forEach(a => a.cancel()); side.getAnimations().forEach(a => a.cancel());
  sideGhost?.remove(); sideGhost = null;
  // collapsing: keep a picture of the wide sidebar to cut away, since the rail replaces it at once
  if (animate && c){
    const r = side.getBoundingClientRect();
    sideGhost = side.cloneNode(true); sideGhost.removeAttribute('id'); sideGhost.classList.add('side-ghost'); sideGhost.inert = true;
    Object.assign(sideGhost.style, {position: 'fixed', left: r.left + 'px', top: r.top + 'px', width: r.width + 'px', height: r.height + 'px', margin: 0});
    document.body.append(sideGhost); sideGhost.scrollTop = side.scrollTop;
  }
  if (!c && animate){ ROOT.classList.add('side-expanding'); setTimeout(() => ROOT.classList.remove('side-expanding'), SIDE_MS + 120); }
  if (c) ROOT.dataset.side = 'collapsed'; else delete ROOT.dataset.side;
  if (persist && !MQ_RAIL.matches) lsSet('hw-side', c ? 'collapsed' : 'expanded');   // in the rail band a toggle is for now; the saved desktop choice stays (b7)
  renderSide(); syncTune();
  if (!animate){ ROOT.classList.remove('side-anim'); return; }   // keyboard, reduced motion, still: the snap is the whole change
  const to = side.getBoundingClientRect().width, dx = shownEdge - to;   // one layout happened above; from here only paint-free motion
  if (!dx){ sideGhost?.remove(); sideGhost = null; return; }
  ROOT.classList.add('side-anim');
  const opts = {duration: SIDE_MS, easing: SIDE_EASE};
  const slide = main.animate([{transform: `translateX(${dx}px)`}, {transform: 'translateX(0)'}], opts);
  if (!c) side.animate([{clipPath: `inset(0 ${Math.max(0, -dx)}px 0 0)`}, {clipPath: 'inset(0 0 0 0)'}], opts);
  else if (sideGhost){
    const gw = sideGhost.getBoundingClientRect().width, startCut = Math.max(0, gw - shownEdge);
    sideGhost.animate([{clipPath: `inset(0 ${startCut}px 0 0)`}, {clipPath: `inset(0 ${gw - to}px 0 0)`}], opts);
    sideGhost.animate([{opacity: 1}, {opacity: 0}], {duration: SIDE_MS * 0.35, delay: SIDE_MS * 0.65, easing: 'ease-out', fill: 'forwards'});
  }
  const ghost = sideGhost;
  slide.finished.then(() => { ROOT.classList.remove('side-anim'); ghost?.remove(); if (sideGhost === ghost) sideGhost = null; }, () => {});
}
const fly = document.createElement('div'); fly.className = 'flyout'; fly.setAttribute('role', 'dialog'); fly.setAttribute('aria-label', 'Scope'); fly.inert = true; document.body.append(fly);
const flyOpen = () => fly.hasAttribute('data-open');
function setFly(open){
  if (!open){ fly.removeAttribute('data-open'); fly.inert = true; document.querySelector('.scope-btn')?.setAttribute('aria-expanded', 'false'); return; }
  const b = document.querySelector('.scope-btn'); if (!b) return;
  const groups = scopeGroups();
  setHTML(fly, html`<h4 role="presentation">Scope</h4>${groups.map(g => html`<button class="scope-i btn" data-act="scope" data-arg="${g[0]}" aria-pressed="${S.scope === g[0]}" title="${scopeName(g[0])}"><span class="sl">${scopeName(g[0])}</span><span class="n num">${scopeCount(g[1])}</span></button>`)}`);
  const r = b.getBoundingClientRect();
  fly.style.left = r.right + 10 + 'px'; fly.style.top = Math.min(r.top - 6, innerHeight - 200) + 'px';
  fly.setAttribute('data-open', ''); fly.inert = false; b.setAttribute('aria-expanded', 'true'); hideTip();
}
document.addEventListener('pointerdown', e => { if (flyOpen() && !fly.contains(e.target) && !e.target.closest('.scope-btn')) setFly(false); });

const tipEl = document.createElement('div'); tipEl.className = 'tip'; document.body.append(tipEl);
let tipTimer = 0, tipShownAt = 0, tipFor = null;
function showTip(el){
  const r = el.getBoundingClientRect(), sub = el.dataset.tipSub;
  tipEl.textContent = '';  // text, never markup: names come from data
  tipEl.setAttribute('role', 'tooltip'); tipEl.removeAttribute('aria-hidden');
  const main = document.createElement('span'); main.textContent = el.dataset.tip; if (el.hasAttribute('data-tip-mono')) main.className = 'mono'; tipEl.append(main);
  if (sub){ const sm = document.createElement('small'); sm.textContent = sub; tipEl.append(sm); }
  tipEl.dataset.pos = el.dataset.tipPos || 'right';   // scale from the side that points at the anchor
  if (el.dataset.tipPos === 'top'){ tipEl.style.left = Math.max(8, r.right - tipEl.offsetWidth) + 'px'; tipEl.style.top = r.top - tipEl.offsetHeight - 8 + 'px'; }
  else { tipEl.style.left = r.right + 10 + 'px'; tipEl.style.top = r.top + r.height / 2 - tipEl.offsetHeight / 2 + 'px'; }
  const warm = performance.now() - tipShownAt < 400;  // moving along the rail: no delay, no animation
  tipEl.toggleAttribute('data-instant', warm); tipEl.setAttribute('data-open', ''); tipFor = el;
}
function hideTip(){ clearTimeout(tipTimer); if (tipEl.hasAttribute('data-open')) tipShownAt = performance.now(); tipEl.removeAttribute('data-open'); tipEl.setAttribute('aria-hidden', 'true'); tipFor = null; }
const tipTarget = el => { const t = el?.closest?.('[data-tip]'); return t && (ROOT.dataset.side === 'collapsed' || t.hasAttribute('data-tip-always')) && !flyOpen() ? t : null; };
document.addEventListener('pointerover', e => {
  if (e.pointerType !== 'mouse') return;
  const t = tipTarget(e.target); if (t === tipFor) return;
  hideTip(); if (!t) return;
  if (performance.now() - tipShownAt < 400) showTip(t); else tipTimer = setTimeout(() => showTip(t), 500);
});
document.addEventListener('focusin', e => { const t = tipTarget(e.target); if (t && e.target.matches(':focus-visible')) showTip(t); });
document.addEventListener('focusout', () => hideTip());
document.addEventListener('pointerdown', () => { clearTimeout(tipTimer); if (tipFor) hideTip(); }, true);
document.addEventListener('click', e => { const point = e.target.closest?.('.tips i'); if (point) showTip(point); });
let chartAt = '';
document.addEventListener('keydown', e => {
  const chart = e.target.closest?.('.chart-card svg[tabindex]'), step = {ArrowLeft: -1, ArrowRight: 1}[e.key];
  if (!chart || !step) return;
  const points = [...chart.parentElement.querySelectorAll('.tips i')];
  if (!points.length) return;
  e.preventDefault();
  const at = points.includes(tipFor) ? points.indexOf(tipFor) : points.findIndex(x => x.dataset.tipSub === chartAt);
  const point = points[at < 0 ? points.length - 1 : Math.max(0, Math.min(points.length - 1, at + step))];
  chartAt = point.dataset.tipSub;
  showTip(point);
});

