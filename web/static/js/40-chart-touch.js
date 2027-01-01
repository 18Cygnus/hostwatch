const PLOTS = new Map(), VIEWS = new Map();
const HOLD_MS = 200, SLOP = 8, DOUBLE_MS = 300, MIN_STEPS = 7, GLIDE_TAU = 325, BOUNCE_TAU = 90, SCALE_TAU = 60, MAX_FLING = 4, IOS_EDGE = 20;
const AXIS_STEPS = [1, 2, 5, 10, 15, 30, 60, 120, 180, 240, 360, 720, 1440, 2880].map(m => m * 60e3);
let touch = null, glide = 0, rescale = 0, tapped = null, pointerKind = 'mouse';

function plotModel(key, model){
  if (!(model.times?.length > 1) || !model.times.every(fin)) return null;
  PLOTS.set(key, model);
  return key;
}
const readSlot = (n, model, text) => html`<b class="mono ch-read" data-read="${n}" style="min-width:${Math.max(7, ...model.series[n].values.map(v => model.series[n].said(v).length))}ch">${text}</b>`;

const viewOf = key => VIEWS.get(key) ?? VIEWS.set(key, {span: null, at: null}).get(key);
const endsOf = m => [m.times[0], m.times.at(-1)];
function windowOf(key){
  const m = PLOTS.get(key), v = viewOf(key), [from, to] = endsOf(m);
  if (!v.span) return [from, to];
  const size = v.span[1] - v.span[0];
  return v.live ? [to - size, to] : v.span;
}
const widest = m => m.times.at(-1) - m.times[0];
const narrowest = m => Math.min(widest(m), MIN_STEPS * (m.times[1] - m.times[0]));
function setWindow(key, t0, t1){
  const m = PLOTS.get(key), v = viewOf(key), [from, to] = endsOf(m);
  if (t1 - t0 >= widest(m) - 1){ v.span = null; return; }
  v.span = [t0, t1]; v.live = Math.abs(t1 - to) <= 1;
}
function inBounds(m, t0, t1){
  const size = Math.min(widest(m), Math.max(narrowest(m), t1 - t0)), [from, to] = endsOf(m);
  const start = Math.min(to - size, Math.max(from, (t0 + t1) / 2 - size / 2));
  return [start, start + size];
}
const rubber = (over, room) => over * .55 * room / (Math.abs(over) * .55 + room), unrubber = (shown, room) => shown * room / (room - Math.min(Math.abs(shown), .9 * room)) / .55;
function stretched(m, t0, t1, give){
  const [from, to] = endsOf(m), size = Math.min(widest(m), Math.max(narrowest(m), t1 - t0)), wide = size + give(t1 - t0 - size, size / 2);
  const mid = (t0 + t1) / 2, held = Math.min(to - size / 2, Math.max(from + size / 2, mid)), at = held + give(mid - held, size);
  return [at - wide / 2, at + wide / 2];
}
const indexAt = (m, t) => Math.min(m.times.length - 1, Math.max(0, Math.round((t - m.times[0]) / (m.times[1] - m.times[0]))));
const wallIn = t => wallTime(t, hubZone());
const dayName = t => DOW[new Date(wallIn(t)).getUTCDay()];
const hmAt = t => clockText(t, hubZone()).slice(0, 5);
const momentText = (m, t) => widest(m) > 1.5 * DAY ? `${dayName(t)} ${hmAt(t)}` : hmAt(t);
function axisTicks(t0, t1){
  const step = AXIS_STEPS.find(s => (t1 - t0) / s <= 4) ?? DAY, shift = wallIn(t0) - t0, ticks = [];
  for (let wall = Math.ceil((t0 + shift) / step) * step; wall - shift <= t1; wall += step){
    const near = wall - shift, t = wall - (wallIn(near) - near), x = (t - t0) / (t1 - t0);
    if (x >= .06 && x <= .94) ticks.push([x, clockOf(wall) === 0 || step >= DAY ? dayName(t) : hmAt(t)]);
  }
  return ticks;
}
const percentOf = x => `${(x * 100).toFixed(3)}%`;
function clearOfPill(axis, pill){
  const box = pill.hidden ? null : pill.getBoundingClientRect();
  for (const label of axis.children){
    const r = box && label.getBoundingClientRect();
    label.classList.toggle('ch-under', !!r && r.right > box.left - 4 && r.left < box.right + 4);
  }
}

function scaleOf(key, m, a, b){
  const v = viewOf(key), seen = m.series.flatMap(s => s.values.slice(Math.max(0, Math.floor(a)), Math.ceil(b) + 1)).filter(fin);
  const was = v.scale ?? m, goal = seen.length ? chartScale(seen, m.levels ?? [], m.percent) : was.goal ?? was, now = performance.now();
  const part = reduced() ? 1 : 1 - Math.exp(-Math.min(64, now - (v.scaledAt ?? now - 16)) / SCALE_TAU), lo = was.lo + (goal.lo - was.lo) * part, hi = was.hi + (goal.hi - was.hi) * part;
  v.scaledAt = now;
  cancelAnimationFrame(rescale);
  if (Math.abs(lo - goal.lo) + Math.abs(hi - goal.hi) < (goal.hi - goal.lo) / 300) return v.scale = goal;
  rescale = requestAnimationFrame(() => paintKey(key));
  return v.scale = {lo, hi, goal};
}
function precise(el, m){
  if (el.hwPrecise) return;
  el.hwPrecise = true;
  const dx = m.w / (m.times.length - 1), y = v => m.h * (m.hi - v) / (m.hi - m.lo);
  m.series.forEach(s => {
    const runs = [];
    (s.drawn ?? s.values).forEach((v, i, all) => { if (!fin(v)) return; if (!fin(all[i - 1])) runs.push([]); runs.at(-1).push([+(i * dx).toFixed(2), +y(v).toFixed(2)]); });
    const line = el.querySelector(`path[data-m="${s.path}-line"]`), area = el.querySelector(`path[data-m="${s.path}-area"]`);
    line?.setAttribute('d', runs.map(segD).join(''));
    area?.setAttribute('d', runs.map(r => segD(r) + `L${r.at(-1)[0]},${m.h}L${r[0][0]},${m.h}Z`).join(''));
  });
}
const keepOriginal = el => el && (el.hwWas ??= {html: [...el.childNodes].map(n => n.cloneNode(true)), at: el.classList.contains('at')});
function putBack(el){
  if (!el?.hwWas) return;
  el.replaceChildren(...el.hwWas.html.map(n => n.cloneNode(true)));
  el.classList.toggle('at', el.hwWas.at);
}

function overlayOf(el, m){
  if (el.querySelector(':scope > .ch-over')) return;
  addHTML(el, 'beforeend', html`<div class="ch-over" aria-hidden="true"><div class="ch-grid"></div><i class="ch-x" hidden></i>${m.series.map(s => html`<i class="ch-dot" style="background:${s.color}" hidden></i>`)}<b class="ch-when mono" hidden></b></div><button class="ch-reset chart-act btn" aria-label="Show the full time range" hidden>Reset</button>`);
  el.addEventListener('touchmove', e => { if (touch && touch.mode !== 'wait' && touch.mode !== 'scroll' || e.touches.length > 1) e.preventDefault(); }, {passive: false});
  for (const type of ['gesturestart', 'contextmenu']) el.addEventListener(type, e => { if (type !== 'contextmenu' || pointerKind !== 'mouse') e.preventDefault(); }, {passive: false});
}

function paintPlot(el){
  const key = el.dataset.plot, m = PLOTS.get(key); if (!m) return;
  overlayOf(el, m);
  const v = viewOf(key), card = el.closest('.chart-card, .chart'), svg = el.querySelector(':scope > svg'), axis = card.querySelector('.xaxis'), yaxis = card.querySelector('.yaxis');
  const [t0, t1] = windowOf(key), step = m.times[1] - m.times[0], a = (t0 - m.times[0]) / step, b = (t1 - m.times[0]) / step;
  const zoomed = !!v.span, scale = zoomed ? scaleOf(key, m, a, b) : m;
  if (!zoomed) v.scale = v.scaledAt = null;
  const yOf = value => m.h * (m.hi - value) / (m.hi - m.lo), top = yOf(scale.hi), tall = yOf(scale.lo) - top;
  const down = value => (yOf(value) - top) / tall;
  const i = v.at == null ? -1 : indexAt(m, v.at), crossed = i >= 0 && i >= a - .001 && i <= b + .001;
  card.classList.toggle('zoomed', zoomed);
  card.classList.toggle('scrubbing', crossed);
  const framed = `${a} ${b} ${scale.lo} ${scale.hi}`;
  if (zoomed || el.hwFramed){
    if (el.hwFramed !== framed){
      precise(el, m);
      svg.setAttribute('viewBox', zoomed ? `${a * m.w / (m.times.length - 1)} ${top} ${(b - a) * m.w / (m.times.length - 1)} ${tall}` : `0 0 ${m.w} ${m.h}`);
      const grid = el.querySelector('.ch-grid'), marks = el.querySelectorAll('.mark');
      if (zoomed){
        keepOriginal(axis); keepOriginal(yaxis);
        const ticks = chartTicks(scale.goal ?? scale, m.levels ?? []).filter(value => value >= scale.lo && value <= scale.hi);
        setHTML(grid, yaxis ? ticks.filter(value => !m.levels?.includes(value)).map(value => html`<i style="top:${percentOf(down(value))}"></i>`) : ticks.map(value => html`<i style="top:${percentOf(down(value))}">${value > scale.lo ? html`<span class="mono">${m.tick(value)}</span>` : ''}</i>`));
        if (yaxis) setHTML(yaxis, ticks.map(value => html`<span class="${m.levels?.includes(value) ? 'level' : ''}" style="top:${percentOf(down(value))}">${m.tick(value)}</span>`));
        axis.classList.add('at');
        setHTML(axis, axisTicks(t0, t1).map(([x, label]) => html`<span style="left:${percentOf(x)}">${label}</span>`));
      } else {
        grid.replaceChildren(); putBack(axis); putBack(yaxis);
        if (axis.classList.contains('at')) fitAxis(document.getElementById('view'));
      }
      marks.forEach(mark => {
        mark.hwAt ??= [parseFloat(mark.style.left) / 100, parseFloat(mark.style.top) / 100];
        const [x0, y0] = mark.hwAt, x = (x0 * (m.times.length - 1) - a) / (b - a), y = (y0 * m.h - top) / tall;
        mark.hidden = x < 0 || x > 1 || y < 0 || y > 1;
        mark.style.left = percentOf(x); mark.style.top = percentOf(y);
        mark.classList.toggle('end', x > .8); mark.classList.toggle('start', x < .12);
      });
      el.hwFramed = zoomed ? framed : '';
    }
  }
  el.querySelector('.ch-reset').hidden = !zoomed;
  const line = el.querySelector('.ch-x'), pill = el.querySelector('.ch-when'), dots = el.querySelectorAll('.ch-dot'), slots = card.querySelectorAll('[data-read]');
  slots.forEach(slot => { slot.hwRest ??= slot.textContent; });
  if (!crossed){
    for (const e of [line, pill, ...dots]) e.hidden = true;
    slots.forEach(slot => { slot.textContent = slot.hwRest; });
    return clearOfPill(axis, pill);
  }
  const x = (i - a) / (b - a);
  line.hidden = pill.hidden = false;
  line.style.left = pill.style.left = percentOf(x);
  pill.style.transform = `translateX(${-x * 100}%)`;
  pill.textContent = momentText(m, m.times[i]);
  clearOfPill(axis, pill);
  dots.forEach((dot, n) => {
    const value = (m.series[n].drawn ?? m.series[n].values)[i];
    dot.hidden = !fin(value);
    if (fin(value)){ dot.style.left = percentOf(x); dot.style.top = percentOf(down(value)); }
  });
  slots.forEach(slot => { const s = m.series[slot.dataset.read], text = s.said(s.values[i]); if (slot.textContent !== text) slot.textContent = text; });
}
const plotsIn = root => root.querySelectorAll('[data-plot]');
const plotOf = key => document.querySelector(`[data-plot="${CSS.escape(key)}"]`);
const paintKey = key => { const el = plotOf(key); if (el) paintPlot(el); };
function syncPlots(root){
  for (const key of PLOTS.keys()) if (!plotOf(key)){ PLOTS.delete(key); VIEWS.delete(key); }
  if (touch && !PLOTS.has(touch.key)) endTouch();
  plotsIn(root).forEach(el => {
    const key = el.dataset.plot, m = PLOTS.get(key), v = viewOf(key); if (!m) return;
    if (v.span && !touch && !glide){
      const [t0, t1] = windowOf(key);
      setWindow(key, ...inBounds(m, t0, t1));
    }
    if (v.at != null && v.at < m.times[0]) v.at = m.times[0];
    paintPlot(el);
  });
}
const clearCrosshairs = () => VIEWS.forEach((v, key) => { if (v.at != null){ v.at = null; paintKey(key); } });

const stopGliding = () => { cancelAnimationFrame(glide); glide = 0; };
function settle(key, speed = 0){
  stopGliding();
  if (reduced()){
    const m = PLOTS.get(key);
    setWindow(key, ...inBounds(m, ...windowOf(key)));
    return paintKey(key);
  }
  let last = performance.now(), v = speed;
  const step = now => {
    if (!PLOTS.has(key)) return stopGliding();
    const m = PLOTS.get(key), dt = Math.min(64, Math.max(1, now - last)); last = now;
    let [t0, t1] = windowOf(key);
    const [b0, b1] = inBounds(m, t0, t1), pull = 1 - Math.exp(-dt / BOUNCE_TAU), size = t1 - t0, over = Math.abs(t0 - b0) + Math.abs(t1 - b1);
    if (over > size / 500){
      v *= Math.exp(-dt / BOUNCE_TAU);
      t0 += v * dt + (b0 - t0) * pull; t1 += v * dt + (b1 - t1) * pull;
    } else {
      v *= Math.exp(-dt / GLIDE_TAU);
      [t0, t1] = [t0 + v * dt, t1 + v * dt];
      if (Math.abs(v) < size / 20000){ setWindow(key, ...inBounds(m, t0, t1)); glide = 0; return paintKey(key); }
    }
    setWindow(key, t0, t1); paintKey(key);
    glide = requestAnimationFrame(step);
  };
  glide = requestAnimationFrame(step);
}

const xIn = (el, clientX) => { const r = el.getBoundingClientRect(); return (clientX - r.left) / (r.width || 1); };
function scrubTo(clientX){
  const el = plotOf(touch.key), [t0, t1] = windowOf(touch.key);
  viewOf(touch.key).at = t0 + Math.min(1, Math.max(0, xIn(el, clientX))) * (t1 - t0);
  paintPlot(el);
}
const slackWindow = key => stretched(PLOTS.get(key), ...windowOf(key), unrubber);
function startPan(point){ Object.assign(touch, {mode: 'pan', from: point.x, span: slackWindow(touch.key), trail: [[performance.now(), windowOf(touch.key)[0]]]}); }
function startPinch(){
  const el = plotOf(touch.key), [p, q] = [...touch.points.values()], [t0, t1] = slackWindow(touch.key);
  clearTimeout(touch.timer);
  Object.assign(touch, {mode: 'pinch', apart: Math.hypot(p.x - q.x, p.y - q.y) || 1, size: t1 - t0, anchor: t0 + xIn(el, (p.x + q.x) / 2) * (t1 - t0)});
}
function endTouch(speed = 0){
  const {key, timer} = touch;
  clearTimeout(timer);
  touch = null;
  release();
  if (VIEWS.get(key)?.span) settle(key, speed);
}
const plotBusy = () => !!touch;

document.addEventListener('pointerdown', e => {
  pointerKind = e.pointerType || 'mouse';
  if (touch && e.isPrimary) endTouch();
  const el = e.target.closest?.('[data-plot]');
  if (!el || pointerKind === 'mouse' || e.target.closest('button') || e.clientX < IOS_EDGE) return;
  const key = el.dataset.plot;
  if (touch && touch.key !== key) endTouch();
  stopGliding();
  touch ??= {key, points: new Map()};
  if (touch.points.size > 1) return;
  touch.points.set(e.pointerId, {x: e.clientX, y: e.clientY});
  hold(60000);
  if (touch.points.size === 2) return startPinch();
  const v = viewOf(key), line = el.querySelector('.ch-x');
  Object.assign(touch, {mode: 'wait', x: e.clientX, y: e.clientY, near: v.at != null && !!line && Math.abs(line.getBoundingClientRect().left - e.clientX) <= 22});
  touch.timer = setTimeout(() => { if (touch?.mode === 'wait'){ touch.mode = 'scrub'; scrubTo(touch.x); } }, HOLD_MS);
});
document.addEventListener('pointermove', e => {
  const point = touch?.points.get(e.pointerId); if (!point) return;
  Object.assign(point, {x: e.clientX, y: e.clientY});
  if (touch.mode === 'wait'){
    const dx = e.clientX - touch.x, dy = e.clientY - touch.y;
    if (Math.hypot(dx, dy) < SLOP) return;
    clearTimeout(touch.timer);
    if (Math.abs(dy) > Math.abs(dx)) touch.mode = 'scroll';
    else if (viewOf(touch.key).span && !touch.near) startPan({x: touch.x});
    else touch.mode = 'scrub';
  }
  if (touch.mode === 'scroll') return;
  hold(60000);
  const key = touch.key, m = PLOTS.get(key), el = plotOf(key);
  if (touch.mode === 'scrub') return scrubTo(e.clientX);
  if (touch.mode === 'pan'){
    const size = touch.span[1] - touch.span[0], shift = -(e.clientX - touch.from) / (el.getBoundingClientRect().width || 1) * size;
    setWindow(key, ...stretched(m, touch.span[0] + shift, touch.span[1] + shift, rubber));
    touch.trail.push([performance.now(), windowOf(key)[0]]);
  } else if (touch.points.size === 2){
    const [p, q] = [...touch.points.values()], size = touch.size * touch.apart / (Math.hypot(p.x - q.x, p.y - q.y) || 1), t0 = touch.anchor - xIn(el, (p.x + q.x) / 2) * size;
    setWindow(key, ...stretched(m, t0, t0 + size, rubber));
  }
  paintPlot(el);
});
function lifted(e){
  if (!touch?.points.delete(e.pointerId)) return;
  const key = touch.key, mode = touch.mode, el = plotOf(key);
  if (touch.points.size){
    hold(60000);
    if (mode === 'pinch') startPan([...touch.points.values()][0]);
    return;
  }
  let speed = 0;
  if (mode === 'wait' && e.type === 'pointerup' && el){
    const now = performance.now(), v = viewOf(key);
    if (tapped && tapped.key === key && now - tapped.at < DOUBLE_MS && Math.abs(tapped.x - e.clientX) < 30){ v.span = null; v.at = null; tapped = null; paintPlot(el); }
    else { tapped = {key, at: now, x: e.clientX}; scrubTo(e.clientX); }
  }
  if (mode === 'pan' && el){
    const now = performance.now(), recent = touch.trail.filter(([t]) => now - t < 100), [first] = recent, last = recent.at(-1), [t0, t1] = windowOf(key), most = MAX_FLING * (t1 - t0) / (el.getBoundingClientRect().width || 1);
    if (recent.length > 1 && now - last[0] < 60) speed = Math.max(-most, Math.min(most, (last[1] - first[1]) / Math.max(16, last[0] - first[0])));
  }
  endTouch(speed);
}
document.addEventListener('pointerup', lifted);
document.addEventListener('pointercancel', lifted);

let outside = null;
document.addEventListener('pointerdown', e => { outside = touch || e.target.closest?.('[data-plot]') ? null : {x: e.clientX, y: e.clientY}; }, true);
document.addEventListener('pointerup', e => { if (outside && Math.hypot(e.clientX - outside.x, e.clientY - outside.y) < 10) clearCrosshairs(); outside = null; }, true);
document.addEventListener('pointercancel', () => { outside = null; }, true);
addEventListener('resize', () => plotsIn(document).forEach(paintPlot));

document.addEventListener('click', e => {
  const el = e.target.closest?.('[data-plot]'); if (!el) return;
  const key = el.dataset.plot;
  if (e.target.closest('.ch-reset')){ stopGliding(); viewOf(key).span = null; paintPlot(el); return; }
  const point = e.target.closest('.tips i');
  if (point && pointerKind === 'mouse') viewOf(key).from = PLOTS.get(key).times[[...point.parentElement.children].indexOf(point)];
});

const said = document.createElement('span'); said.className = 'sr ch-said'; said.setAttribute('role', 'status'); document.body.append(said);
document.addEventListener('keydown', e => {
  const el = e.target.closest?.('[data-plot]'); if (!el || e.altKey || e.ctrlKey || e.metaKey) return;
  const key = el.dataset.plot, m = PLOTS.get(key), v = viewOf(key), move = {ArrowLeft: -1, ArrowRight: 1}[e.key];
  if (e.key === 'Escape' && v.at != null){ e.preventDefault(); e.stopImmediatePropagation(); v.at = null; said.textContent = ''; return paintPlot(el); }
  if (!move) return;
  e.preventDefault();
  hideTip(); stopGliding();
  const [t0, t1] = windowOf(key), from = v.at ?? v.from, i = from == null ? indexAt(m, t1) : indexAt(m, Math.min(m.times.length - 1, Math.max(0, indexAt(m, from) + move)) * (m.times[1] - m.times[0]) + m.times[0]);
  v.at = m.times[i]; v.from = null;
  if (v.span && (v.at < t0 || v.at > t1)) setWindow(key, ...inBounds(m, t0 + (v.at < t0 ? v.at - t0 : v.at - t1), t1 + (v.at < t0 ? v.at - t0 : v.at - t1)));
  paintPlot(el);
  const at = indexAt(m, v.at);
  said.textContent = [momentText(m, m.times[at]), ...m.series.map(s => `${s.name} ${s.said(s.values[at])}`)].join(', ');
}, true);
