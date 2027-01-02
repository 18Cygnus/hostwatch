const WHEEL_ROW_ANGLE = 18, WHEEL_SLOTS = 20, WHEEL_RADIUS = 3.18, WHEEL_COAST = -1 / Math.log(.998), WHEEL_TOP_SPEED = .085;
const wrapTo = (n, size) => (n % size + size) % size;
const twoDigits = n => String(n).padStart(2, '0');

const wheelDrum = html`<div class="wheel-drum">${Array.from({length: WHEEL_SLOTS}, (_, i) => html`<b style="transform:rotateX(${-i * WHEEL_ROW_ANGLE}deg)"></b>`)}</div>`;
const wheelHTML = (end, name, size) => html`<div class="wheel" role="spinbutton" tabindex="0" data-wheel="${end}" aria-label="${name}, ${size === 24 ? 'hour' : 'minute'}" aria-valuemin="0" aria-valuemax="${size - 1}"><div class="wheel-far" aria-hidden="true">${wheelDrum}</div><div class="wheel-on" aria-hidden="true">${wheelDrum}</div></div>`;
const wheelsHTML = html`<div class="wheels" inert>${[['s', 'Starts'], ['e', 'Ends']].map(([end, name]) => html`<div class="wheel-pair"><div class="wheel-band"></div>${wheelHTML(end, name, 24)}<i aria-hidden="true">:</i>${wheelHTML(end, name, 60)}</div>`)}<p class="wheel-hint">Tap the time again to type it.</p></div>`;

function timeWheels(box, {current, take, type}){
  const wheels = [...box.querySelectorAll('.wheel')].map((el, i) => ({el, end: el.dataset.wheel, part: i % 2, size: i % 2 ? 60 : 24, drums: [...el.querySelectorAll('.wheel-drum')], texts: [], pitch: 0, pos: 0, speed: 0, glide: null, to: 0, pointer: null, scrolling: 0}));
  let frame = 0, turn = null, buzzed = 0;
  const valueIn = (w, range) => Number(range[`${w.end}t`].split(':')[w.part]);
  const nearest = (w, value) => { const at = Math.round(w.pos); return at + wrapTo(value - at + w.size / 2, w.size) - w.size / 2; };
  const moving = w => w.glide || w.scrolling || w.pointer !== null;

  function draw(w){
    if (w.drawn === w.pos) return;
    w.drawn = w.pos;
    for (const drum of w.drums) drum.style.transform = `rotateX(${(w.pos * WHEEL_ROW_ANGLE).toFixed(3)}deg)`;
    const at = Math.round(w.pos);
    if (at === w.at) return;
    w.at = at;
    for (let row = at - 6; row <= at + 6; row++){
      const slot = wrapTo(row, WHEEL_SLOTS), text = twoDigits(wrapTo(row, w.size));
      if (w.texts[slot] !== text) for (const drum of w.drums) drum.children[slot].textContent = w.texts[slot] = text;
    }
    w.el.setAttribute('aria-valuenow', wrapTo(at, w.size));
    w.el.setAttribute('aria-valuetext', wrapTo(at, w.size));
  }

  const rest = (w, to) => { w.pos = to; w.speed = 0; w.glide = null; };
  function glide(w, to, step){
    const start = performance.now();
    w.to = to; w.glide = now => step(Math.max(0, now - start));
    frame ||= requestAnimationFrame(tick);
  }
  function settle(w, to, speed = 0, pull = .016){
    if (pillStill() || w.pos === to) return rest(w, to);
    const off = w.pos - to, push = speed + pull * off;
    glide(w, to, t => {
      const fade = Math.exp(-pull * t);
      w.speed = (push - pull * (off + push * t)) * fade;
      w.pos = to + (off + push * t) * fade;
      if (t > 60 && Math.abs(w.pos - to) < .003) rest(w, to);
    });
  }
  function fling(w, released){
    if (pillStill()) return rest(w, Math.round(w.pos));
    const speed = Math.max(-WHEEL_TOP_SPEED, Math.min(WHEEL_TOP_SPEED, released)), to = Math.round(w.pos + speed * WHEEL_COAST), way = to - w.pos;
    if (Math.abs(speed) < .0012) return settle(w, to, speed);
    const decay = way / speed;
    glide(w, to, t => {
      const left = way * Math.exp(-t / decay);
      w.speed = left / decay;
      w.pos = to - left;
      if (Math.abs(left) < .5) settle(w, to, w.speed, .011);
    });
  }

  function join(w, lead, gap, to){
    const off = w.pos - lead.pos - gap;
    glide(w, to, t => {
      const left = off * Math.exp(-t / 60);
      if (Math.abs(left) < .003) w.glide = null;
      w.pos = lead.pos + gap + left;
    });
  }
  function follow(range){
    const keepsLength = !pressedEnd(range);
    wheels.slice(2).forEach((w, i) => {
      const lead = wheels[i], gap = turn.from[i + 2] - turn.from[i], value = valueIn(w, range), to = nearest(w, value), tied = w.tied;
      w.tied = keepsLength && moving(lead) && wrapTo(Math.round(lead.pos) + gap, w.size) === value;
      if (w.tied && !tied && !pillStill()) join(w, lead, gap, to);
      else if (w.tied) w.glide || rest(w, lead.pos + gap);
      else if ((w.glide ? w.to : w.pos) !== to) settle(w, to, w.speed);
    });
  }
  function update(){
    if (turn){
      const time = wheels.filter(w => w.end === turn.end).map(w => twoDigits(wrapTo(w.glide && w.settled ? w.to : Math.round(w.pos), w.size))).join(':'), field = `${turn.end}t`;
      const range = typeTime(turn.base, turn.end, time);
      if (turn.end === 's') follow(range);
      if (range[field] !== current()[field]){
        take(range, turn.end);
        if (!pillStill() && performance.now() - buzzed > 24){ buzzed = performance.now(); navigator.vibrate?.(8); }
      }
    }
    wheels.forEach(draw);
  }
  function tick(now){
    frame = 0;
    for (const w of wheels) w.glide?.(now);
    update();
    if (wheels.some(w => w.glide)) frame ||= requestAnimationFrame(tick);
  }

  function show(instant){
    for (const w of wheels) (instant ? rest : settle)(w, nearest(w, valueIn(w, current())), w.speed);
    wheels.forEach(draw);
  }
  function drop(){
    cancelAnimationFrame(frame); frame = 0;
    for (const w of wheels){ if (w.glide) rest(w, w.to); clearTimeout(w.scrolling); w.scrolling = 0; w.pointer = null; }
  }
  const land = () => { drop(); update(); show(true); };
  function finish(){
    const before = wheels.map(w => [w.pos, w.speed]);
    land(); turn = null;
    wheels.forEach((w, i) => { const to = w.pos; [w.pos, w.speed] = before[i]; settle(w, to, w.speed); w.settled = true; draw(w); });
  }
  const stop = () => { turn = null; drop(); };
  function begin(w){
    if (turn?.end !== w.end) finish();
    if (turn) return;
    turn = {end: w.end, base: current(), from: wheels.map(x => x.glide ? x.to : x.pos)};
    for (const x of wheels) x.tied = !x.glide;
  }
  function grab(w){
    if (wheels.some(x => x.pointer !== null && x.end !== w.end)) return false;
    w.el.focus({preventScroll: true});
    w.pitch = w.el.querySelector('.wheel-on').offsetHeight;
    begin(w);
    w.settled = false;
    return true;
  }
  function step(w, rowsFrom){
    land(); begin(w);
    w.pos += rowsFrom(valueIn(w, current()));
    land();
  }

  wheels.forEach((w, i) => {
    const {el} = w;
    let trail = [], from = 0, dragging = false, caught = false, tapped = false, notched = false, swept = 0, typed = '', typedAt = 0;
    el.onpointerdown = e => {
      if (w.pointer !== null || e.button || !grab(w)) return;
      w.pointer = e.pointerId;
      el.setPointerCapture(e.pointerId);
      rest(w, w.pos);
      clearTimeout(w.scrolling); w.scrolling = 0;
      caught = !Number.isInteger(w.pos); dragging = tapped = false; from = w.pos; trail = [[e.timeStamp, e.clientY]];
    };
    el.onpointermove = e => {
      if (e.pointerId !== w.pointer) return;
      if (!dragging){
        const slack = e.pointerType === 'mouse' ? 3 : 5, way = e.clientY - trail[0][1];
        if (Math.abs(way) < slack) return;
        dragging = true;
        from += (trail[0][1] + Math.sign(way) * slack) / w.pitch;
      }
      trail.push([e.timeStamp, e.clientY]);
      while (trail.length > 2 && e.timeStamp - trail[0][0] > 90) trail.shift();
      w.pos = from - e.clientY / w.pitch;
      update();
    };
    el.onpointerup = el.onpointercancel = e => {
      if (e.pointerId !== w.pointer) return;
      w.pointer = null;
      const [[t0, y0], [t1, y1]] = [trail[0], trail.at(-1)], stopped = e.type === 'pointercancel' || e.timeStamp - t1 > 60 || t1 === t0;
      if (dragging) fling(w, stopped ? 0 : (y0 - y1) / (t1 - t0) / w.pitch);
      else if (caught || e.type === 'pointercancel') settle(w, Math.round(w.pos));
      else {
        const b = el.getBoundingClientRect(), off = (e.clientY - b.top - b.height / 2) / w.pitch / WHEEL_RADIUS;
        const rows = Math.round(Math.asin(Math.max(-1, Math.min(1, off))) * 180 / Math.PI / WHEEL_ROW_ANGLE);
        tapped = !rows;
        settle(w, Math.round(w.pos) + rows, 0, .018);
      }
      update();
    };
    el.ontouchend = () => { if (tapped) type(w.end); tapped = false; };
    el.addEventListener('wheel', e => {
      if (e.ctrlKey) return;
      e.preventDefault();
      if (!e.deltaY || w.pointer !== null) return;
      lastInput = 'pointer';
      if (!w.scrolling){ notched = e.deltaMode > 0 || Math.abs(e.deltaY) >= 40; swept = 0; }
      if (!grab(w)) return;
      const rows = notched ? Math.sign(e.deltaY) : e.deltaY / w.pitch;
      if (notched) settle(w, (w.glide ? w.to : Math.round(w.pos)) + rows, w.speed, .022);
      else { rest(w, w.pos + rows); swept += rows; }
      clearTimeout(w.scrolling);
      w.scrolling = setTimeout(() => {
        w.scrolling = 0;
        const nudged = Math.abs(swept) > .05 && Math.abs(swept) < .5;
        if (!notched) settle(w, nudged ? Math.round(w.pos - swept) + Math.sign(swept) : Math.round(w.pos));
        update();
      }, 90);
      update();
    }, {passive: false});
    el.onkeydown = e => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const side = {ArrowLeft: -1, ArrowRight: 1}[e.key], leap = w.part ? 10 : 6;
      if (/^\d$/.test(e.key)){
        const both = typed + e.key;
        typed = typed.length < 2 && both < w.size && e.timeStamp - typedAt < 1200 ? both : e.key;
        typedAt = e.timeStamp;
        step(w, value => typed - value);
      } else if (side) wheels[i + side]?.el.focus();
      else {
        const rowsFrom = {ArrowUp: () => 1, ArrowDown: () => -1, PageUp: () => leap, PageDown: () => -leap, Home: value => -value, End: value => w.size - 1 - value}[e.key];
        if (!rowsFrom) return;
        step(w, rowsFrom);
      }
      e.preventDefault();
    };
  });
  box.addEventListener('touchstart', e => e.preventDefault(), {passive: false});
  return {show, finish, stop, step: (end, part, rows) => step(wheels.find(w => w.end === end && w.part === part), () => rows), focus: end => wheels.find(w => w.end === end).el.focus({preventScroll: true})};
}
