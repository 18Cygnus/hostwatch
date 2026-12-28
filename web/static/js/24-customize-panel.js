/* ───────── Customize panel: the same controls as Settings, carried to any page ───────── */
const tune = document.getElementById('tune');
const SCHEME_KEYS = Object.keys(SCHEMES);
const tuneOpen = () => tune.hasAttribute('data-open');
let TUNETAB = lsGet('hw-tune-tab') === 'navigation' ? 'navigation' : 'appearance';
function buildTune(){
  setHTML(tune, html`
  <span class="tw-pill" aria-hidden="true">${I.sliders}Customize</span>
  <div class="tw-head" data-drag><span class="tw-grip">${I.grip}</span><b>Customize</b><button class="tw-x btn" data-act="tune" aria-label="Close customize">${I.x}</button></div>
  <p class="tw-note">Applies live on every page. Keep it open while you move around.</p>
  <div class="tw-tabs"><div class="seg" role="tablist" aria-label="Section"><button class="btn" role="tab" data-act="tunetab" data-arg="appearance">Appearance</button><button class="btn" role="tab" data-act="tunetab" data-arg="navigation">Navigation</button></div></div>
  <div class="tw-body">
    <section class="tw-sec" data-tab="appearance">
      <div class="tw-lbl">Mode</div>
      <div class="seg" role="group" aria-label="Mode">${[['system','System'],['light','Light'],['dark','Dark']].map(([k, l]) => html`<button class="btn" data-act="setmode" data-arg="${k}">${l}</button>`)}</div>
      <div class="tw-lbl">Colorway<small>1–7 · ← →</small></div>
      <div class="tw-list">${SCHEME_KEYS.map((k, i) => html`<button class="tw-sch btn" data-act="setscheme" data-arg="${k}"><span class="tw-sw" aria-hidden="true"></span><span class="nm">${SCHEMES[k].name}<small></small></span><span class="k" aria-hidden="true">${i + 1}</span></button>`)}</div>
      <div class="tw-lbl">Logo</div>
      ${logoPicker()}
      ${DEMO ? html`<div class="tw-lbl">Data state</div>
      <div class="seg" role="group" aria-label="Data state">${STATE_LIST.map(st => html`<button class="btn" data-act="setstate" data-arg="${st}">${st[0].toUpperCase()+st.slice(1)}</button>`)}</div>` : ''}
    </section>
    <section class="tw-sec tw-nav" data-tab="navigation">
      <div class="tw-lbl">Open host indicator</div>
      <div class="tw-hints">${HINTS.map(([n], i) => html`<button class="tw-hint btn" data-act="sethint" data-arg="${i + 1}">${n}</button>`)}</div>
      <p class="tw-desc"></p>
      ${PENDING.has('host') ? '' : html`<div class="tw-lbl">Host<small class="tw-hostname mono"></small></div>
      <div class="seg" role="group" aria-label="Host"><button class="btn" data-act="tunehost" data-arg="0">Closed</button><button class="btn" data-act="tunehost" data-arg="1">Open</button></div>
      <p class="tw-state"></p>`}
    </section>
  </div>
  <div class="tw-foot"><span>Saved in this browser · <span class="kbd">,</span> toggles</span><button class="btn" data-act="setpage" data-arg="appearance">All settings${I.chev}</button></div>`);
  const nav = tune.querySelector('.tw-nav'), on = () => ROOT.classList.add('tune-nav'), off = () => ROOT.classList.remove('tune-nav');
  nav.addEventListener('pointerenter', on); nav.addEventListener('pointerleave', off);
  nav.addEventListener('focusin', on); nav.addEventListener('focusout', e => { if (!nav.contains(e.relatedTarget)) off(); });
}
function syncTune(){
  if (!tune.firstChild) return;
  const mode = ROOT.dataset.mode || 'system', cur = ROOT.dataset.scheme, light = ROOT.dataset.theme === 'light';
  tune.querySelectorAll('[data-act=tunetab]').forEach(b => b.setAttribute('aria-selected', b.dataset.arg === TUNETAB));
  tune.querySelectorAll('.tw-sec').forEach(sec => sec.hidden = sec.dataset.tab !== TUNETAB);
  tune.querySelectorAll('[data-act=setmode]').forEach(b => b.setAttribute('aria-pressed', b.dataset.arg === mode));
  tune.querySelectorAll('[data-act=setlogocolour]').forEach(b => b.setAttribute('aria-pressed', b.dataset.arg === ROOT.dataset.logoColour));
  tune.querySelectorAll('[data-act=setstate]').forEach(b => b.setAttribute('aria-pressed', b.dataset.arg === LIVE.state));
  tune.querySelectorAll('.tw-sch').forEach(b => {
    const sc = SCHEMES[b.dataset.arg], pal = light ? sc.light : sc.dark;
    b.setAttribute('aria-pressed', b.dataset.arg === cur);
    b.querySelector('small').textContent = light ? sc.l : sc.d;  // the swatch and name follow the mode you are looking at
    setHTML(b.querySelector('.tw-sw'), [0, 2, 7, 9, 11].map(j => html`<i style="background:${pal[j]}"></i>`));
  });
  tune.querySelectorAll('.tw-hint').forEach(b => b.setAttribute('aria-pressed', +b.dataset.arg === HINT));
  tune.querySelector('.tw-desc').textContent = ROOT.dataset.side === 'collapsed' ? 'Sidebar is collapsed, so the host shows as a tile under Overview. Expand it to see this choice.' : HINTS[HINT - 1][1];
  const host = currentOpenHost(), hn = tune.querySelector('.tw-hostname');
  if (!hn) return placePills(tune);
  const canOpen = !!host || !!hostForScope(S.scope);
  tune.querySelectorAll('[data-act=tunehost]').forEach(b => { b.setAttribute('aria-pressed', (b.dataset.arg === '1') === !!host); if (b.dataset.arg === '1') b.disabled = !canOpen; });
  hn.textContent = host ? shortHost(nameOf(host)) : ''; hn.title = nameOf(host);
  setHTML(tune.querySelector('.tw-state'), unread() ? 'Nothing has been loaded yet, so there is no host to open.' : !canOpen ? `No hosts in ${scopeName(S.scope)} yet, so there is nothing to open.`
    : !host ? 'No host is open, so Overview looks plain. Set Host to Open to see the indicator.'
    : S.route === 'overview' ? html`Showing <b>On a host</b>. Go to another page to see how it looks from <b>Elsewhere</b>.`
    : html`Showing <b>Elsewhere</b>. Overview still has <span class="mono" title="${nameOf(host)}">${shortHost(nameOf(host))}</span> open; press O to return.`);
  document.querySelectorAll('.tune-btn').forEach(b => b.setAttribute('aria-expanded', tuneOpen()));
  placePills(tune);
}
function setTune(open, {instant = false} = {}){
  if (instant) tune.classList.add('instant');  // keyboard opens and closes are instant; mouse ones get the short scale and fade
  tune.toggleAttribute('data-open', open); tune.inert = !open;
  if (instant){ void tune.offsetWidth; tune.classList.remove('instant'); }
  lsSet('hw-tune', open ? '1' : '0');
  if (open){ syncTune(); if (instant) tune.focus({preventScroll: true}); }
  else { ROOT.classList.remove('tune-nav'); if (tune.contains(document.activeElement)) document.querySelector('.tune-btn')?.focus(); syncTune(); }
  if (S.route === 'settings') render();
  placeToasts();
}
/* Flip the open-host state from wherever you are, so both looks can be compared without walking back to Overview */
function setHostOpen(open){
  if (!!currentOpenHost() === open) return;
  const id = open ? hostForScope(S.scope) : null;
  if (open && !id) return;  // nothing in this scope to open
  if (S.route === 'overview'){ go(open ? '#/overview/' + id : '#/overview'); return; }
  LAST.overview = open ? '#/overview/' + id : '#/overview';
  if (open) HOST_BY_SCOPE[S.scope] = id;
  iconSwap = true; renderSide(); iconSwap = false; syncTune();
}
/* Drag by the header; on release it settles into the nearest corner, with the throw projected so a flick lands where it was aimed */
/* Hold and drag the header: the panel folds into a sidebar-sized "Customize" pill under the pointer, so it is easy to aim.
   On release it settles into the nearest corner (the throw is projected, so a flick lands where it was aimed) and unfolds there. */
const PILL_W = 132, PILL_H = 34;
tune.addEventListener('pointerdown', e => {
  const head = e.target.closest('[data-drag]');
  if (!head || e.button !== 0 || e.target.closest('button')) return;
  e.preventDefault(); head.setPointerCapture(e.pointerId);
  const now0 = getComputedStyle(tune).translate.split(' ').map(parseFloat);  // mid-settle: start from where it is on screen
  const bx = now0[0] || 0, by = now0[1] || 0;
  tune.style.translate = `${bx}px ${by}px`; tune.classList.remove('settle');
  const sx = e.clientX - bx, sy = e.clientY - by; let last = {x: e.clientX, y: e.clientY, t: performance.now()}, vx = 0, vy = 0, carrying = false;
  tune.classList.add('dragging');
  const startCarry = () => {
    carrying = true; hideTip?.();
    const r = tune.getBoundingClientRect(), W = r.width, H = r.height;
    const left = Math.max(0, Math.min(W - PILL_W, last.x - r.left - 26)), top = Math.max(0, Math.min(H - PILL_H, last.y - r.top - PILL_H / 2));
    const pill = tune.querySelector('.tw-pill'); pill.style.left = left + 'px'; pill.style.top = top + 'px';
    tune.style.setProperty('--ct', top + 'px'); tune.style.setProperty('--cl', left + 'px');
    tune.style.setProperty('--cr', W - left - PILL_W + 'px'); tune.style.setProperty('--cb', H - top - PILL_H + 'px');
    tune.classList.add('carry');
  };
  const move = ev => {
    if (!carrying && Math.hypot(ev.clientX - sx - bx, ev.clientY - sy - by) > 4) startCarry();  // a plain click on the header does nothing
    if (!carrying) return;
    const now = performance.now(), dt = Math.max(1, now - last.t);
    vx = (ev.clientX - last.x) / dt; vy = (ev.clientY - last.y) / dt; last = {x: ev.clientX, y: ev.clientY, t: now};
    tune.style.translate = `${ev.clientX - sx}px ${ev.clientY - sy}px`;
  };
  const up = () => {
    head.removeEventListener('pointermove', move); head.removeEventListener('pointerup', up); head.removeEventListener('pointercancel', up);
    if (!carrying){ tune.classList.remove('dragging'); if (bx || by){ tune.classList.add('settle'); tune.style.translate = '0px 0px'; } return; }
    if (performance.now() - last.t > 80) vx = vy = 0;  // a pause before letting go means place, not throw
    const px = last.x + vx * 160, py = last.y + vy * 160;  // aim with the pill under the pointer, not the hidden panel
    const corner = (py < innerHeight / 2 ? 't' : 'b') + (px < (document.getElementById('side').offsetWidth + innerWidth) / 2 ? 'l' : 'r');
    const r = tune.getBoundingClientRect();
    tune.style.translate = ''; tune.dataset.corner = corner; placeToasts();
    const a = tune.getBoundingClientRect();
    tune.style.translate = `${r.left - a.left}px ${r.top - a.top}px`;
    void tune.offsetWidth;
    tune.classList.remove('dragging'); tune.classList.add('settle'); tune.classList.remove('carry'); tune.style.translate = '0px 0px';
    lsSet('hw-tune-corner', corner);
  };
  head.addEventListener('pointermove', move); head.addEventListener('pointerup', up); head.addEventListener('pointercancel', up);
});
tune.addEventListener('transitionend', e => { if (e.propertyName === 'translate'){ tune.classList.remove('settle'); tune.style.translate = ''; } });
document.addEventListener('keydown', e => {
  if (/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName) || e.target.isContentEditable) return;
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  if (e.key === ','){ e.preventDefault(); setTune(!tuneOpen(), {instant: true}); return; }
  if (!tuneOpen()) return;  // colorway keys only work while the panel is open
  const num = parseInt(e.key, 10), i = SCHEME_KEYS.indexOf(wanted('scheme'));
  if (num >= 1 && num <= SCHEME_KEYS.length) setScheme(SCHEME_KEYS[num - 1]);
  else if (e.key === 'ArrowRight') setScheme(SCHEME_KEYS[(i + 1) % SCHEME_KEYS.length]);
  else if (e.key === 'ArrowLeft') setScheme(SCHEME_KEYS[(i - 1 + SCHEME_KEYS.length) % SCHEME_KEYS.length]);
});

