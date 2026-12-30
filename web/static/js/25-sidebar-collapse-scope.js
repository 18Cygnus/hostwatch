/* ───────── Sidebar collapse, scope flyout, rail tooltips ───────── */
const SIDE_MS = 260, SIDE_OUT = 'cubic-bezier(0.77, 0, 0.175, 1)', SIDE_IN = 'cubic-bezier(0.32, 0.72, 0, 1)';
function setCollapsed(c, {instant = false, persist = true} = {}){
  hideTip(); setFly(false);
  const side = document.getElementById('side'), main = document.querySelector('.main');
  const animate = !instant && lastInput !== 'key' && !reduced() && !ROOT.classList.contains('still');
  const from = side.getBoundingClientRect().width, now = getComputedStyle(side), [ink, folded] = side.classList.contains('rail') ? [0, 1] : [now.getPropertyValue('--side-ink') || 1, now.getPropertyValue('--side-rail') || 0];
  [side, main].forEach(el => el.getAnimations().forEach(a => a.cancel()));
  if (c) ROOT.dataset.side = 'collapsed'; else delete ROOT.dataset.side;
  if (persist && !MQ_RAIL.matches) lsSet('hw-side', c ? 'collapsed' : 'expanded');   // in the rail band a toggle is for now; the saved desktop choice stays (b7)
  side.classList.toggle('moving', animate);
  side.classList.toggle('closing', animate && c);
  renderSide(); syncTune();
  if (!animate) return;
  const to = side.getBoundingClientRect().width, opts = {duration: SIDE_MS, easing: c ? SIDE_OUT : SIDE_IN};
  const fade = side.animate({'--side-ink': [ink, c ? 0 : 1]}, {duration: c ? 100 : 140, delay: c ? 0 : 90, easing: 'ease-out', fill: 'both'});
  main.animate([{transform: `translateX(${from - to}px)`}, {transform: 'translateX(0)'}], opts);
  side.animate({width: [`${from}px`, `${to}px`], '--side-rail': [folded, c ? 1 : 0]}, opts).finished.then(() => {
    fade.cancel();
    side.classList.remove('closing');
    if (!c) return side.classList.remove('moving');
    renderSide();
    side.animate({'--side-ink': [0, 1]}, {duration: 120, easing: 'ease-out'}).finished.then(() => side.classList.remove('moving'), () => {});
  }, () => {});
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

