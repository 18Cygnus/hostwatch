
if (DATASET !== null && DEMO){
  const bar = document.createElement('div'); bar.className = 'dev-data';
  setHTML(bar, [['demo','Demo'],['worst','Worst case'],['one','One'],['empty','Empty'],['many','1,284 hosts']].map(([k, l]) => html`<button aria-pressed="${(DATASET || 'demo') === k}" data-k="${k}">${l}</button>`));
  bar.addEventListener('click', e => { const b = e.target.closest('button'); if (!b) return; const u = new URL(location); u.searchParams.set('data', b.dataset.k); location.href = u; });
  document.body.append(bar);
}
