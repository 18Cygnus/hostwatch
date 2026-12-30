/* ───────── Mobile More Sheet (Point 5) ───────── */
/* A modal bottom sheet: slides up on the drawer curve (260ms), leaves in 200ms, and the top strip (handle + title)
   drags it down 1:1. Released past 40% of its height or flicked down, it closes from where the finger left it;
   otherwise it snaps back. Keyboard, reduced motion and ?still open and close it instantly. */
const msheetScrim = document.getElementById('msheet-scrim');
let msheetPrevFocus = null, msheetLeaveT = 0, msDrag = null;
const msheetOpen = () => !msheetScrim.hidden && !msheetScrim.hasAttribute('data-leave');
function closeMobileSheet({instant = false} = {}){
  if (!msheetOpen()) return;
  const sh = msheetScrim.querySelector('.msheet');
  msDrag = null; msheetScrim.classList.remove('dragging'); msheetScrim.style.backgroundColor = ''; if (sh) sh.style.transform = '';
  document.querySelector('.app').inert = false;
  const done = () => { msheetScrim.hidden = true; setHTML(msheetScrim, ''); msheetScrim.removeAttribute('data-leave'); };
  if (instant || pillStill()) done();
  else { msheetScrim.setAttribute('data-leave', ''); msheetLeaveT = setTimeout(done, 200); }
  if (lastInput === 'key') msheetPrevFocus?.focus?.({preventScroll: true});
  msheetPrevFocus = null; placeToasts();
}
function openMobileSheet(){
  if (modalOpen() || cmdkOpen()) return;   // one layer at a time (the sheet sits under the modal layer)
  clearTimeout(msheetLeaveT);
  msheetPrevFocus = document.activeElement;
  if (msheetScrim.hasAttribute('data-leave')){   // reopened mid-exit: the same sheet turns around from where it is
    msheetScrim.removeAttribute('data-leave'); document.querySelector('.app').inert = true; placeToasts();
    if (lastInput === 'key') msheetScrim.querySelector('#ms-x')?.focus({preventScroll: true});
    return;
  }
  setHTML(msheetScrim, html`<div class="msheet"><div class="msheet-top"><div class="msheet-h" aria-hidden="true"></div>
    <div class="row"><b>More &amp; Controls</b><button class="tw-x btn" id="ms-x" aria-label="Close">${I.x}</button></div></div>
    ${hiddenStepsSaid() ? html`<button class="msheet-btn" id="ms-steps">${I.todo}First steps<span class="mu" style="margin-left:auto">${hiddenStepsSaid()}</span></button>` : ''}
    <div class="msheet-g">
      <button class="msheet-btn btn" data-ms-nav="logs">${I.logs}Logs${later('logs') ? html` <span class="hostchip" style="margin-left:auto">Soon</span>` : ''}</button>
      ${PENDING.has('alerts') ? '' : html`<button class="msheet-btn btn" data-ms-nav="alerts">${I.bell}Alert rules</button>`}
      <button class="msheet-btn btn" data-ms-nav="settings">${I.gear}Settings</button>
      ${offers('backups') ? html`<button class="msheet-btn btn" data-ms-nav="backups">${I.archive}Backups</button>` : ''}
      <button class="msheet-btn btn" id="ms-cmdk">${I.search}Commands</button>
    </div>
    <div class="m-lbl">Scope</div>
    <div class="msheet-g">${scopeGroups().map(([g, n]) => html`<button class="msheet-btn btn" data-ms-sc="${g}" aria-pressed="${S.scope === g}" style="${S.scope === g ? 'border-color:var(--accent);color:var(--accent)' : ''}">${scopeName(g)} <span class="mono mu" style="margin-left:auto">${scopeCount(n)}</span></button>`)}</div>
    ${DEMO ? html`<div class="m-lbl">Data state</div>
    <div class="seg" id="ms-st">${STATE_LIST.map(st => html`<button class="btn" data-st="${st}" aria-pressed="${LIVE.state === st}">${st[0].toUpperCase()+st.slice(1)}</button>`)}</div>` : ''}
    <button class="msheet-btn btn" id="ms-theme">${ROOT.dataset.theme === 'dark' ? I.sun : I.moon}Switch to ${ROOT.dataset.theme === 'dark' ? 'Light' : 'Dark'} mode</button>
  </div>`);
  const anim = !pillStill();
  msheetScrim.toggleAttribute('data-enter', anim);
  msheetScrim.hidden = false;
  document.querySelector('.app').inert = true;
  if (anim){ void msheetScrim.offsetWidth; msheetScrim.removeAttribute('data-enter'); }
  if (lastInput === 'key') msheetScrim.querySelector('#ms-x').focus({preventScroll: true});
  msheetScrim.querySelector('#ms-x').onclick = () => closeMobileSheet();
  msheetScrim.querySelector('#ms-steps')?.addEventListener('click', () => { closeMobileSheet(); ACT.showsteps(); });
  msheetScrim.querySelector('#ms-cmdk').onclick = () => openCmdk();   // openCmdk closes the sheet itself
  msheetScrim.querySelector('#ms-theme').onclick = () => { closeMobileSheet({instant: true}); toggleTheme(); };   // the theme crossfade snapshots the page: no sheet mid-slide in it
  msheetScrim.querySelectorAll('[data-ms-nav]').forEach(b => b.onclick = () => { closeMobileSheet(); navTo(b.dataset.msNav); });
  msheetScrim.querySelectorAll('[data-ms-sc]').forEach(b => b.onclick = () => { closeMobileSheet(); ACT.scope(b.dataset.msSc); });
  const st = msheetScrim.querySelector('#ms-st'); if (st) st.onclick = e => { const b = e.target.closest('button'); if (!b) return; closeMobileSheet(); setDataState(b.dataset.st); };
  const sh = msheetScrim.querySelector('.msheet');
  sh.onscroll = () => sh.classList.toggle('scrolled', sh.scrollTop > 0);   // at the top a downward drag is the sheet's, not a scroll
  placeToasts();
}
msheetScrim.addEventListener('click', e => { if (e.target === msheetScrim && !msDrag) closeMobileSheet(); });
/* Drag to dismiss. Track phase: transform written straight onto the sheet, scrim colour derived from the same offset.
   Upward drags rubber-band. Release phase: CSS transition from wherever the finger let go (interruptible: grabbing
   the sheet mid-entrance starts from its current position). */
let msPend = null, msEatClick = false;
function msGrab(e, sh){
  const y = new DOMMatrixReadOnly(getComputedStyle(sh).transform).m42;
  msDrag = {id: e.pointerId, y0: e.clientY - y, sy: e.clientY, h: sh.offsetHeight, dy: y, py: e.clientY, pt: e.timeStamp, v: 0, moved: false};
  sh.setPointerCapture(e.pointerId);
  msheetScrim.classList.add('dragging'); msheetScrim.removeAttribute('data-enter');
  sh.style.transition = ''; sh.style.transform = `translateY(${y}px)`;
}
msheetScrim.addEventListener('pointerdown', e => {
  const sh = e.target.closest('.msheet');
  msEatClick = false;
  if (!sh || msDrag || !e.isPrimary || !msheetOpen()) return;
  if (e.target.closest('.msheet-top') && !e.target.closest('button')) msGrab(e, sh);
  else if (sh.scrollTop <= 0) msPend = {id: e.pointerId, x: e.clientX, y: e.clientY};
});
msheetScrim.addEventListener('click', e => { if (msEatClick){ msEatClick = false; e.stopPropagation(); e.preventDefault(); } }, true);   // the press that became a drag is not a tap
msheetScrim.addEventListener('pointermove', e => {
  if (msPend && e.pointerId === msPend.id){
    const dx = e.clientX - msPend.x, dy = e.clientY - msPend.y;
    if (dy > 8 && dy > Math.abs(dx)){ msPend = null; msEatClick = true; msGrab(e, msheetScrim.querySelector('.msheet')); msDrag.y0 -= dy; msDrag.sy -= dy; }
    else if (dy < -4 || Math.abs(dx) > 8) msPend = null;
  }
  if (!msDrag || e.pointerId !== msDrag.id) return;
  const raw = e.clientY - msDrag.y0, dy = raw < 0 ? -Math.pow(-raw, 0.74) : raw;   // past the top: resistance (~50px at 200px), not a wall
  const dt = e.timeStamp - msDrag.pt; if (dt > 0) msDrag.v = 0.8 * ((e.clientY - msDrag.py) / dt) + 0.2 * msDrag.v;
  msDrag.py = e.clientY; msDrag.pt = e.timeStamp; msDrag.dy = dy; msDrag.moved ||= Math.abs(raw) > 3;
  msheetScrim.querySelector('.msheet').style.transform = `translateY(${dy}px)`;
  msheetScrim.style.backgroundColor = `rgba(0,0,0,${(0.46 * (1 - Math.max(0, dy) / msDrag.h)).toFixed(3)})`;
});
function msRelease(e){
  if (msPend?.id === e.pointerId) msPend = null;
  if (!msDrag || e.pointerId !== msDrag.id) return;
  const {dy, h} = msDrag, travel = e.clientY - msDrag.sy, sh = msheetScrim.querySelector('.msheet'), v = e.timeStamp - msDrag.pt > 100 ? 0 : msDrag.v;   // a finger that stopped before lifting is not a flick
  if (e.type !== 'pointercancel' && (dy > h * 0.4 || (v > 0.11 && travel > 8))) { closeMobileSheet(); return; }   // far enough, or a flick down (the finger's own travel, not where the sheet was grabbed)
  msDrag = null; msheetScrim.classList.remove('dragging');
  sh.style.transition = 'transform 260ms var(--ease-drawer)'; msheetScrim.style.backgroundColor = '';   // snap back on the sheet's own curve
  sh.style.transform = '';
  setTimeout(() => { if (!msDrag) sh.style.transition = ''; }, 280);
}
msheetScrim.addEventListener('pointerup', msRelease);
msheetScrim.addEventListener('pointercancel', msRelease);

