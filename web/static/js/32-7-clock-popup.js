const clockBoxes = box => [...(box.closest('[data-clocks]') ?? box.parentElement).querySelectorAll('[data-clock]')];
let clock = null, byTouch = false;

function openClock(pressed, keyed = false){
  closeSelectMenus(false); closeCalendar();
  const ids = clockBoxes(pressed).map(b => b.id), ends = ['s', 'e'].slice(0, ids.length);
  const boxFor = end => document.getElementById(ids[ends.indexOf(end)]), boxes = () => ends.map(boxFor).filter(Boolean), endOf = b => ends[ids.indexOf(b.id)];
  const names = boxes().map(b => b.dataset.clock), before = boxes().map(b => b.value), [st, et] = boxes().map(b => clockValue(b.value) || clockValue(b.defaultValue) || '00:00');
  const note = document.getElementById(pressed.dataset.note), scrim = pressed.closest('.modal-scrim');
  let range = {s: '2000-01-01', e: '2000-01-02', pressed: '2000-01-02', st, et: et ?? '00:00'}, active = endOf(pressed), fresh = true;
  const listening = new AbortController(), {signal} = listening, layer = document.createElement('div');
  layer.className = 'cal-layer clock-layer';
  setHTML(layer, html`<div class="clock-cover"></div><div class="cal-pop clock-pop" id="clock-pop" role="dialog" aria-label="${names.join(' and ')}" tabindex="-1">${wheelsHTML(ends.map((end, i) => [end, names[i]]))}<div class="cal-foot"><span class="cal-long" role="status"></span><button type="button" class="ghost primary btn" data-done>Done</button></div></div>`);
  const [cover, pop] = layer.children, $ = selector => pop.querySelector(selector);
  const wheels = timeWheels($('.wheels'), {current: () => range, take: (next, end) => { range = next; put(end, next[`${end}t`]); }, type: end => boxFor(end).focus({preventScroll: true})});

  function put(end, text){
    const box = boxFor(end);
    if (!box || box.value === text) return;
    box.value = text;
    box.dispatchEvent(new Event('input', {bubbles: true}));
  }
  function paint(){
    for (const box of boxes()){
      box.setAttribute('aria-expanded', String(endOf(box) === active));
      box.setAttribute('aria-controls', 'clock-pop');
    }
    retext($('.cal-long'), note?.querySelector('b')?.textContent ?? '');
  }
  function choose(end){ active = end; paint(); }

  const inSight = (box, x, y) => document.elementsFromPoint(x, y).find(el => !layer.contains(el)) === box;
  function place(){
    if (!boxes().length) return close();
    const frame = layer.getBoundingClientRect(), rects = boxes().map(b => b.getBoundingClientRect());
    const left = Math.min(...rects.map(r => r.left)), right = Math.max(...rects.map(r => r.right)), {bottom} = rects[0], {top} = boxes()[0].labels[0].getBoundingClientRect();
    let up = false;
    pop.style.width = `${right - left}px`;
    for (const [fit, over] of [['tall', false], ['low', false], ['tall', true], ['low', true], ['flat', false], ['flat', true]]){
      pop.dataset.fit = fit; up = over;
      if (pop.offsetHeight + 14 <= (up ? top - frame.top : frame.bottom - bottom)) break;
    }
    const height = pop.offsetHeight;
    pop.toggleAttribute('data-up', up);
    pop.style.left = `${Math.max(8, Math.min(left - frame.left, frame.width - pop.offsetWidth - 8))}px`;
    pop.style.top = `${Math.max(8, Math.min((up ? top - height - 6 : bottom + 6) - frame.top, frame.height - height - 8))}px`;
    const holes = [...document.querySelectorAll('[data-clock]')].map(b => [b, b.getBoundingClientRect()]).filter(([b, r]) => [r.top + 1, r.bottom - 1].every(y => inSight(b, r.left + r.width / 2, y))).map(([, r]) => `M${r.left - frame.left} ${r.top - frame.top}h${r.width}v${r.height}h${-r.width}z`);
    cover.style.clipPath = `path(evenodd, "M0 0h${frame.width}v${frame.height}h${-frame.width}z${holes.join('')}")`;
  }

  function close(){
    wheels.finish(); wheels.stop();
    calendar = clock = null;
    listening.abort();
    layer.remove();
    for (const box of boxes()){ box.setAttribute('aria-expanded', 'false'); box.removeAttribute('aria-controls'); }
  }
  function done(){
    close();
    const box = boxFor(active);
    if (!box) return;
    if (byTouch) box.inputMode = 'none';
    box.focus({preventScroll: true});
    box.addEventListener('blur', () => { box.inputMode = 'numeric'; }, {once: true});
  }
  function cancel(){
    wheels.stop();
    ends.forEach((end, i) => put(end, before[i]));
    done();
  }
  function onKey(e){
    const box = boxes().includes(e.target) && e.target;
    if (e.key === 'Escape') cancel();
    else if (e.key === 'Enter' && box) done();
    else if (e.key === 'Tab'){
      const stops = [...boxes(), ...pop.querySelectorAll('.wheel, button')], at = stops.indexOf(document.activeElement);
      layer.classList.add('keys');
      stops.at((at + (e.shiftKey ? -1 : 1)) % stops.length).focus();
    } else if (box && (e.key === 'ArrowUp' || e.key === 'ArrowDown')) stepTyped(box, e.key, (part, rows) => wheels.step(endOf(box), part, rows));
    else return layer.classList.add('keys');
    e.preventDefault();
    e.stopPropagation();
  }

  cover.onmousedown = e => e.preventDefault();
  cover.onclick = done;
  pop.onpointerdown = () => layer.classList.remove('keys');
  pop.onclick = e => { if (e.target.closest('[data-done]')) done(); };
  pop.addEventListener('focusin', ({target}) => { if (target.dataset.wheel) choose(target.dataset.wheel); });

  (scrim ?? document.body).append(layer);
  calendar = {close, place};
  clock = {
    isActive: box => endOf(box) === active,
    has: box => ids.includes(box.id),
    press(box){
      if (document.activeElement !== box) return wheels.focus(endOf(box));
      if (fresh) selectSoon(box);
      fresh = false;
    },
    focus(box){ wheels.finish(); choose(endOf(box)); box.select(); fresh = true; },
    typed(box){
      paint();
      const time = clockValue(box.value), end = endOf(box);
      if (!time || box.value.replace(':', '').length < 4 || time === range[`${end}t`]) return;
      wheels.finish();
      range = typeTime(range, end, time);
      put(end, time);
      wheels.show();
    },
  };
  addEventListener('resize', place, {signal});
  addEventListener('scroll', place, {signal, capture: true});
  addEventListener('keydown', onKey, {signal, capture: true});
  scrim?.addEventListener('transitionend', place, {signal});
  pressed.scrollIntoView({block: 'nearest'});
  $('.wheels').removeAttribute('inert');
  wheels.show(true); paint(); place();
  layer.classList.toggle('keys', keyed);
  if (keyed || byTouch) wheels.focus(active);
  if (!pillStill()) pop.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
}

const clockFrom = e => e.target.matches?.('[data-clock]') ? e.target : null;
document.addEventListener('pointerdown', e => { byTouch = e.pointerType !== 'mouse'; }, true);
document.addEventListener('mousedown', e => {
  const box = clockFrom(e);
  if (box && byTouch && !(clock?.has(box) && clock.isActive(box))) e.preventDefault();
});
document.addEventListener('click', e => {
  const box = clockFrom(e);
  if (!box) return;
  if (!clock?.has(box)) openClock(box);
  clock.press(box);
});
document.addEventListener('focusin', e => { const box = clockFrom(e); if (box && clock?.has(box)) clock.focus(box); });
document.addEventListener('input', e => { const box = clockFrom(e); if (box && clock?.has(box)) clock.typed(box); });
document.addEventListener('keydown', e => {
  const box = clockFrom(e);
  if (!box || e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
  e.preventDefault();
  openClock(box, true);
});
