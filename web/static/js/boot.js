/* Breakpoints are re-read on resize and rotate, not only at load (C5, C25). Up to 640px is the phone layout; 641–900px
   (tablets, a phone on its side) gets the icon rail without touching the saved sidebar choice, which returns above 900px. */
const MQ_PHONE = matchMedia('(max-width: 640px)'), MQ_RAIL = matchMedia('(min-width: 641px) and (max-width: 900px), (min-width: 641px) and (max-height: 500px) and (pointer: coarse)');   // a phone on its side is short and coarse, whatever its width (C25)
MQ_PHONE.addEventListener('change', () => { closeMobileSheet({instant: true}); render(); syncFavicon(); });   // back button, inbox/story and the nav follow the new layout
MQ_RAIL.addEventListener('change', () => { const rail = MQ_RAIL.matches || lsGet('hw-side') === 'collapsed'; if (rail !== (ROOT.dataset.side === 'collapsed')) setCollapsed(rail, {instant: true, persist: false}); });
buildTune();
{ const c = lsGet('hw-tune-corner'); if (['tl','tr','bl','br'].includes(c)) tune.dataset.corner = c; }
const wantTune = (DEMO && new URLSearchParams(location.search).get('tune')) || lsGet('hw-tune');
if (wantTune === '1'){ tune.classList.add('instant'); tune.setAttribute('data-open', ''); tune.inert = false; void tune.offsetWidth; tune.classList.remove('instant'); }
{ const failed = document.querySelector('.boot-fail'); if (getComputedStyle(failed).position === 'fixed') failed.remove(); }
const STORE = DEMO ? null : createHub();
setInterval(() => { STORE?.tick(); if (!ROOT.classList.contains('still')){ syncStatusBar(); syncBanner(); } }, 1000);
if (!STORE) route();
else if (!openErrorPage()) {
  const seen = () => STORE.visibility(document.hidden);
  document.addEventListener('visibilitychange', seen);
  addEventListener('focus', seen);
  seen();
  addEventListener('online', () => STORE.stream.wake());
  reconnect = () => STORE.retry();
  pageShown = () => STORE.show(pageData());
  routable = () => STORE.state.phase === 'ready';
  STORE.load();
}
