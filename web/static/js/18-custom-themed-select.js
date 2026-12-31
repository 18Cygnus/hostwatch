/* ───────── Custom Themed Select Popover (replaces native OS <select>) ───────── */
const selMenuEl = document.createElement('div');
selMenuEl.className = 'msel-menu'; selMenuEl.id = 'hw-selmenu'; selMenuEl.setAttribute('role', 'listbox'); selMenuEl.hidden = true;
document.body.append(selMenuEl);
let activeSelect = null, selHi = 0;

function hwSelectHTML(id, options, value, name = '', {search, input, attrs} = {}){   // name: its own word when two selects share one section label (B20)
  /* A value the list doesn't offer (a host that stopped reporting, a "3 hosts" scope) stays selected as its own option
     instead of silently becoming the first one, which Save would then write back (B8, B9). */
  if (value && !options.some(o => !o.group && o.value === value)) options = [...options, {value, label: value, sub: 'current'}];
  const flat = options.filter(o => !o.group);
  const cur = flat.find(o => o.value === value) || flat[0] || {value: '', label: ''};
  return html`<div class="msel" id="${id}" data-value="${cur.value}" data-opts="${JSON.stringify(options)}" ${search ? html`data-search="${search}"` : ''}>${name ? html`<span class="sr" id="${id}-n">${name}</span>` : ''}
    <button type="button" class="msel-btn btn" role="combobox" aria-haspopup="listbox" aria-controls="hw-selmenu" aria-expanded="false" value="${cur.value}" ${attrs ?? ''}><span class="msel-v" id="${id}-v">${cur.label}</span>${I.caret}</button>${input ? html`<input type="hidden" name="${input}" value="${cur.value}">` : ''}
  </div>`;
}
function getSelectVal(root, id){ return root.querySelector('#' + id)?.dataset.value ?? ''; }
function closeSelectMenus(restoreFocus = false){
  if (!activeSelect) return;
  const btn = activeSelect.querySelector('.msel-btn');
  btn?.classList.toggle('kb', pillStill()); btn?.setAttribute('aria-expanded', 'false'); btn?.removeAttribute('aria-activedescendant');
  selMenuEl.hidden = true; setHTML(selMenuEl, '');
  const prev = activeSelect; activeSelect = null;
  if (restoreFocus) prev.querySelector('.msel-btn')?.focus();
}
function openSelectMenu(wrap){
  if (activeSelect === wrap){ closeSelectMenus(true); return; }
  closeSelectMenus(false);
  const btn = wrap.querySelector('.msel-btn');
  const opts = JSON.parse(wrap.dataset.opts || '[]');
  const cur = wrap.dataset.value;
  let idx = 0, curIdx = 0;
  const rows = opts.map(o => {
    if (o.group) return html`<div class="msel-grp">${o.group}</div>`;
    const i = idx++; if (o.value === cur) curIdx = i;
    return html`<button type="button" class="msel-opt btn" role="option" id="hw-opt-${i}" tabindex="-1" data-v="${o.value}" data-l="${o.label}" data-oi="${i}" aria-selected="${o.value === cur}"><span class="msel-l">${o.label}</span>${o.sub ? html`<span class="msel-sub">${o.sub}</span>` : ''}<span class="msel-ck">${I.check}</span></button>`;
  });
  const {search} = wrap.dataset, label = document.getElementById(btn.getAttribute('aria-labelledby')?.split(' ')[0])?.textContent || 'Options';
  setHTML(selMenuEl, search ? html`<input class="m-inp msel-q" type="text" role="combobox" aria-expanded="true" aria-autocomplete="list" aria-controls="hw-sellist" aria-label="${search}" placeholder="${search}" autocomplete="off" ${AS_TYPED}><div class="msel-list" id="hw-sellist" role="listbox" aria-label="${label}">${rows}</div><p class="msel-none" role="status"></p>` : rows);
  selMenuEl.setAttribute('role', search ? 'dialog' : 'listbox');
  btn.setAttribute('aria-haspopup', search ? 'dialog' : 'listbox');
  selMenuEl.toggleAttribute('data-search', !!search);
  selMenuEl.hidden = false;
  selMenuEl.setAttribute('aria-label', label);
  activeSelect = wrap; placeSelectMenu();
  btn.classList.toggle('kb', pillStill()); btn.setAttribute('aria-expanded', 'true');
  selHi = curIdx; syncSelectHi();
  if (search && !matchMedia('(pointer:coarse)').matches) selMenuEl.querySelector('.msel-q').focus({preventScroll: true});
  if (!pillStill()){
    selMenuEl.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
  }
}
/* Anchored to its button: re-placed on scroll and resize (an on-screen keyboard resizes the page), closed once the
   button scrolls out of the modal (B19). */
function placeSelectMenu(){
  const btn = activeSelect?.querySelector('.msel-btn'); if (!btn) return;
  const r = btn.getBoundingClientRect(), box = btn.closest('.m-scroll, .modal')?.getBoundingClientRect();
  if (box && (r.bottom < box.top || r.top > box.bottom)){ closeSelectMenus(false); return; }
  selMenuEl.style.left = Math.max(8, Math.min(r.left, innerWidth - Math.max(r.width, 180) - 8)) + 'px';
  selMenuEl.style.width = Math.max(r.width, 180) + 'px';
  selMenuEl.style.maxHeight = '';
  const end = btn.closest('.modal-scrim')?.getBoundingClientRect().bottom ?? innerHeight;
  const full = selMenuEl.offsetHeight, top = Math.min(r.top, end), bottom = Math.max(r.bottom, 0), below = end - bottom - 14, above = top - 14;
  const flipUp = full > below && above > below, room = flipUp ? above : below, over = full > room && room < 220;
  selMenuEl.dataset.flip = flipUp ? 'up' : 'down';
  selMenuEl.style.maxHeight = Math.min(full, over ? end - 16 : room) + 'px';
  selMenuEl.style.top = over ? '8px' : flipUp ? 'auto' : bottom + 6 + 'px';
  selMenuEl.style.bottom = flipUp && !over ? innerHeight - top + 6 + 'px' : 'auto';
}
const selectItems = () => [...selMenuEl.querySelectorAll('.msel-opt:not([hidden])')];
function filterSelect(query){
  const words = query.toLowerCase().split(/[\s_/]+/).filter(Boolean);
  selMenuEl.querySelectorAll('.msel-opt').forEach(b => { const text = b.dataset.l.toLowerCase(); b.hidden = !words.every(w => text.includes(w)); });
  selMenuEl.querySelector('.msel-none').textContent = selectItems().length ? '' : 'Nothing matches';
  selHi = words.length ? 0 : Math.max(0, selectItems().findIndex(b => b.getAttribute('aria-selected') === 'true'));
  syncSelectHi();
}
selMenuEl.addEventListener('input', e => filterSelect(e.target.value));
function keepSelect(){
  if (!activeSelect || activeSelect.isConnected) return;
  activeSelect = document.getElementById(activeSelect.id);
  if (!activeSelect){ selMenuEl.hidden = true; setHTML(selMenuEl, ''); return; }
  activeSelect.querySelector('.msel-btn').setAttribute('aria-expanded', 'true');
  placeSelectMenu();
}
addEventListener('scroll', e => { if (activeSelect && !selMenuEl.contains(e.target)) placeSelectMenu(); }, true);
addEventListener('resize', () => { if (activeSelect) placeSelectMenu(); });
function syncSelectHi(){
  const items = selectItems(), owner = selMenuEl.querySelector('.msel-q') ?? activeSelect?.querySelector('.msel-btn');
  selMenuEl.querySelectorAll('.msel-opt').forEach(b => b.classList.toggle('is-hi', b === items[selHi]));
  items[selHi]?.scrollIntoView({block: 'nearest'});
  if (items[selHi]) owner?.setAttribute('aria-activedescendant', items[selHi].id);
  else owner?.removeAttribute('aria-activedescendant');
}
function pickSelectOption(optBtn){
  if (!activeSelect || !optBtn) return;
  const wrap = activeSelect;
  const value = optBtn.dataset.v, btn = wrap.querySelector('.msel-btn'), input = wrap.querySelector('input[type=hidden]');
  wrap.dataset.value = btn.value = value;
  if (input) input.value = value;
  const lbl = wrap.querySelector('.msel-v'); if (lbl) lbl.textContent = optBtn.dataset.l;
  closeSelectMenus(true);
  btn.dispatchEvent(new Event('input', {bubbles: true}));
  wrap.dispatchEvent(new CustomEvent('change', {bubbles: true, detail: {value: wrap.dataset.value}}));
}
function handleSelectKey(e){
  const items = selectItems();
  if (e.key === 'Escape'){ e.preventDefault(); e.stopPropagation(); closeSelectMenus(true); return; }
  if (!items.length){ if (e.key === 'Enter') e.preventDefault(); return; }
  if (e.key === 'ArrowDown'){ e.preventDefault(); selHi = (selHi + 1) % items.length; syncSelectHi(); return; }
  if (e.key === 'ArrowUp'){ e.preventDefault(); selHi = (selHi - 1 + items.length) % items.length; syncSelectHi(); return; }
  if (e.key === 'Home'){ e.preventDefault(); selHi = 0; syncSelectHi(); return; }
  if (e.key === 'End'){ e.preventDefault(); selHi = items.length - 1; syncSelectHi(); return; }
  if (e.key === 'Enter' || e.key === ' '){ e.preventDefault(); pickSelectOption(items[selHi]); }
}
selMenuEl.addEventListener('click', e => { const b = e.target.closest('.msel-opt'); if (b) pickSelectOption(b); });
document.addEventListener('click', e => {
  const button = e.target.closest?.('.msel[data-search] .msel-btn');
  if (button) openSelectMenu(button.closest('.msel'));
});
addEventListener('keydown', e => {
  const button = e.target.closest?.('.msel[data-search] .msel-btn');
  if (activeSelect?.dataset.search && (button || selMenuEl.contains(e.target))){
    if (e.key === 'Tab') return closeSelectMenus(true);
    if (button || !['Home', 'End', ' '].includes(e.key)) handleSelectKey(e);
  } else if (button && (e.key === 'ArrowDown' || e.key === 'ArrowUp')){
    e.preventDefault();
    openSelectMenu(button.closest('.msel'));
  } else return;
  e.stopImmediatePropagation();
}, true);
document.addEventListener('pointerdown', e => {
  if (activeSelect && !selMenuEl.contains(e.target) && !activeSelect.contains(e.target)) closeSelectMenus(false);
});
function wireModalControls(root){
  root.querySelectorAll('.msel').forEach(w => {   // name = the field's label + the current value (B20)
    const lbl = w.closest('.m-sec')?.querySelector(':scope > label'); if (!lbl) return;
    lbl.id ||= 'lbl-' + w.id;
    w.querySelector('.msel-btn').setAttribute('aria-labelledby', `${lbl.id} ${w.querySelector(`#${w.id}-n`) ? w.id + '-n ' : ''}${w.id}-v`);
  });
  root.querySelectorAll('.msel:not([data-search]) .msel-btn').forEach(b => {
    b.addEventListener('click', e => { e.stopPropagation(); openSelectMenu(b.closest('.msel')); });
    b.addEventListener('keydown', e => { if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && activeSelect !== b.closest('.msel')){ e.preventDefault(); e.stopPropagation(); openSelectMenu(b.closest('.msel')); } });
  });
  root.querySelectorAll('.seg').forEach(g => {
    if (!g.querySelector(':scope > .pill')){
      const p = document.createElement('i'); p.className = 'pill'; p.setAttribute('aria-hidden', 'true');
      g.prepend(p); g.classList.add('has-pill', 'pill-init'); void g.offsetWidth; g.classList.remove('pill-init');
      placePill(g, 'snap');
      pillSize.set(g, boxOf(g)); pillRO.observe(g);
    }
  });
}

