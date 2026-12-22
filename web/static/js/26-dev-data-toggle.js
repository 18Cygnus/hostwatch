/* ───────── Dev only: data toggle (break-ui). Rendered only when ?data= is in the URL. ───────── */
if (DATASET !== null){
  const bar = document.createElement('div'); bar.className = 'dev-data';
  bar.innerHTML = [['demo','Demo'],['worst','Worst case'],['one','One'],['empty','Empty'],['many','1,284 hosts']].map(([k, l]) => `<button aria-pressed="${(DATASET || 'demo') === k}" data-k="${k}">${l}</button>`).join('');
  bar.addEventListener('click', e => { const b = e.target.closest('button'); if (!b) return; const u = new URL(location); u.searchParams.set('data', b.dataset.k); location.href = u; });
  document.body.append(bar);
}
/* Breakpoints are re-read on resize and rotate, not only at load (C5, C25). Up to 640px is the phone layout; 641–900px
   (tablets, a phone on its side) gets the icon rail without touching the saved sidebar choice, which returns above 900px. */
const MQ_PHONE = matchMedia('(max-width: 640px)'), MQ_RAIL = matchMedia('(min-width: 641px) and (max-width: 900px), (min-width: 641px) and (max-height: 500px) and (pointer: coarse)');   // a phone on its side is short and coarse, whatever its width (C25)
MQ_PHONE.addEventListener('change', () => { closeMobileSheet({instant: true}); render(); syncFavicon(); });   // back button, inbox/story and the nav follow the new layout
MQ_RAIL.addEventListener('change', () => { const rail = MQ_RAIL.matches || lsGet('hw-side') === 'collapsed'; if (rail !== (ROOT.dataset.side === 'collapsed')) setCollapsed(rail, {instant: true, persist: false}); });
buildTune();
{ const c = lsGet('hw-tune-corner'); if (['tl','tr','bl','br'].includes(c)) tune.dataset.corner = c; }
const wantTune = new URLSearchParams(location.search).get('tune') || lsGet('hw-tune');
if (wantTune === '1'){ tune.classList.add('instant'); tune.setAttribute('data-open', ''); tune.inert = false; void tune.offsetWidth; tune.classList.remove('instant'); }
route();
