const dayMs = day => Date.parse(`${day}T00:00Z`);
const addDays = (day, n) => new Date(dayMs(day) + n * DAY).toISOString().slice(0, 10);
const daysBetween = (from, to) => Math.round((dayMs(to) - dayMs(from)) / DAY);
const monthOf = day => day.slice(0, 7);
const addMonths = (month, n) => { const d = new Date(dayMs(`${month}-01`)); d.setUTCMonth(d.getUTCMonth() + n); return d.toISOString().slice(0, 7); };
const sameDayIn = (day, n) => {
  const month = addMonths(monthOf(day), n), last = addDays(`${addMonths(month, 1)}-01`, -1).slice(8);
  return `${month}-${day.slice(8) < last ? day.slice(8) : last}`;
};
const weekday = day => (new Date(dayMs(day)).getUTCDay() + 6) % 7;
const dayFormats = new Map();
const utcText = (day, options) => {
  const key = JSON.stringify(options);
  if (!dayFormats.has(key)) dayFormats.set(key, new Intl.DateTimeFormat('en-GB', {timeZone: 'UTC', ...options}));
  return dayFormats.get(key).format(dayMs(day));
};
const hubToday = () => toHubWall(hubNow()).slice(0, 10);
const dayLabel = day => `${utcText(day, {weekday: 'short'})} ${utcText(day, {day: 'numeric', month: 'short', ...(Math.abs(daysBetween(hubToday(), day)) > 183 ? {year: 'numeric'} : {})})}`;
const spokenDay = day => `${utcText(day, {weekday: 'long'})} ${utcText(day, {day: 'numeric', month: 'long', year: 'numeric'})}`;
const monthTitle = month => utcText(`${month}-01`, {month: 'long', year: 'numeric'});
const retext = (el, text) => { if (el.textContent !== text) el.textContent = text; };
const WEEK = Array.from({length: 7}, (_, i) => addDays('2024-01-01', i));

const wallOf = (day, time) => Date.parse(`${day}T${time}Z`);
const wallLength = r => wallOf(r.e, r.et) - wallOf(r.s, r.st);
const rangeInstants = r => [fromHubWall(`${r.s}T${r.st}`), fromHubWall(`${r.e}T${r.et}`)];
const rangeEnds = r => { const [from, to] = rangeInstants(r); return to > from; };
const lengthText = r => {
  const [from, to] = rangeInstants(r).map(Date.parse), minutes = (to - from) / 60000;
  return [[minutes / 1440 | 0, 'd'], [minutes / 60 % 24 | 0, 'h'], [minutes % 60, 'min']].filter(([n]) => n).map(([n, unit]) => `${n} ${unit}`).join(' ');
};
const pressedEnd = r => [r.pressed, r.e].find(e => r.pressed && wallOf(e, r.et) > wallOf(r.s, r.st));
const moveStart = (r, day) => {
  const held = {...r, s: day}, e = pressedEnd(held);
  return e ? {...held, e} : {...held, e: addDays(r.e, daysBetween(r.s, day)), pressed: null};
};
const pickEnd = (r, day) => ({...r, e: day === r.s && r.et <= r.st ? addDays(day, 1) : day, pressed: day});
function typeStart(r, time){
  const held = {...r, st: time}, length = wallLength(r), e = pressedEnd(held);
  if (e || length <= 0) return {...held, e: e ?? r.e};
  const end = new Date(wallOf(r.s, time) + length).toISOString();
  return {...held, e: end.slice(0, 10), et: end.slice(11, 16)};
}
function typeEnd(r, time){
  const held = {...r, et: time};
  return {...held, e: pressedEnd(held) ?? (wallLength(r) < DAY ? addDays(r.s, time > r.st ? 0 : 1) : r.e)};
}

const typeTime = (r, end, time) => (end === 's' ? typeStart : typeEnd)(r, time);

const selectSoon = input => requestAnimationFrame(() => document.activeElement === input && input.select());
function stepTyped(input, key, step){
  const part = input.selectionStart > 2 || input.selectionEnd > 4 ? 1 : 0;
  step(part, key === 'ArrowUp' ? 1 : -1);
  input.setSelectionRange(part * 3, part * 3 + 2);
}

let calendar = null;
const closeCalendar = () => calendar?.close();

function openRangeCalendar(button, value, onChange, saved){
  closeSelectMenus(false);
  const scrim = document.getElementById('modal-scrim'), modal = scrim.querySelector('.modal');
  const narrow = () => matchMedia('(pointer:coarse),(max-width:600px)').matches;
  const [begun, over] = rangeInstants(value).map(at => Date.parse(at) <= hubNow()), running = saved && begun && !over;
  let range = value, step = running ? 'e' : 's', focus = value[step], month = monthOf(value.s), hover = null, painted = '', away = true, showsTime = false, touched = false, fresh = false;
  const layer = document.createElement('div');
  layer.className = 'cal-layer';
  const end = (k, name) => html`<div class="cal-end"><button type="button" class="btn" data-step="${k}"><small>${name}</small><b></b></button><input class="mono" id="${k === 's' ? 'mw-starts-time' : 'mw-ends-time'}" data-time="${k}" aria-label="${name}, time" aria-describedby="cal-long" inputmode="numeric" placeholder="HH:MM" maxlength="5" autocomplete="off"></div>`;
  setHTML(layer, html`<div class="cal-pop" role="dialog" aria-modal="true" aria-label="Choose start and end" tabindex="-1"><div class="cal-ends">${end('s', 'Starts')}${end('e', 'Ends')}</div><div class="cal-face"><div class="cal-months"></div>${wheelsHTML([['s', 'Starts'], ['e', 'Ends']])}</div><div class="cal-foot"><span class="cal-long" id="cal-long" role="status"></span><button type="button" class="ghost primary btn" data-done>Done</button></div><span class="sr cal-said" role="status"></span></div>`);
  const pop = layer.firstElementChild, $ = selector => pop.querySelector(selector), all = selector => [...pop.querySelectorAll(selector)];
  const wheels = timeWheels($('.wheels'), {
    current: () => range,
    take: (next, end) => { $(`[data-time=${end}]`).setAttribute('aria-invalid', 'false'); take(next); paintEnds(); },
    type: end => $(`[data-time=${end}]`).focus({preventScroll: true}),
  });
  const today = hubToday, floor = () => monthOf(range.s < today() ? range.s : today());
  const lowest = () => step === 'e' && range.s > today() ? range.s : today();
  const shown = () => narrow() ? [month] : [month, addMonths(month, 1)];
  const reveal = day => {
    const months = shown();
    if (monthOf(day) < month) month = monthOf(day);
    else if (monthOf(day) > months.at(-1)) month = addMonths(monthOf(day), 1 - months.length);
  };

  const monthHTML = (m, i, months) => {
    const first = `${m}-01`, start = addDays(first, -weekday(first));
    const arrow = (go, name, icon) => html`<button type="button" class="cal-nav btn" data-go="${go}" aria-label="${name}">${icon}</button>`;
    return html`<div><div class="cal-h"><b id="cal-title-${i}">${monthTitle(m)}</b>${i === 0 ? arrow(-1, 'Previous month', I.back) : ''}${i === months - 1 ? arrow(1, 'Next month', I.chev) : ''}</div><table class="cal-grid" role="grid" aria-labelledby="cal-title-${i}"><thead><tr>${WEEK.map(d => html`<th scope="col" abbr="${utcText(d, {weekday: 'long'})}">${utcText(d, {weekday: 'short'}).slice(0, narrow() ? 3 : 2)}</th>`)}</tr></thead><tbody>${Array.from({length: 6}, (_, row) => html`<tr>${WEEK.map((_, column) => {
      const day = addDays(start, row * 7 + column);
      return monthOf(day) === m ? html`<td role="gridcell"><button type="button" class="cal-day btn" data-day="${day}">${Number(day.slice(8))}</button></td>` : html`<td></td>`;
    })}</tr>`)}</tbody></table></div>`;
  };

  function paint(){
    const months = shown(), key = months.join();
    layer.classList.toggle('kb', pillStill());
    if (key !== painted){
      painted = key;
      setHTML($('.cal-months'), months.map((m, i) => monthHTML(m, i, months.length)));
    }
    const to = step === 'e' && hover && hover >= range.s ? hover : range.e, now = today(), lo = lowest();
    for (const b of all('[data-day]')){
      const day = b.dataset.day, edge = day === range.s || day === to;
      b.parentElement.className = range.s >= to ? '' : day === range.s ? 'from' : day === to ? 'to' : day > range.s && day < to ? 'mid' : '';
      b.parentElement.setAttribute('aria-selected', String(day === range.s || day === range.e));
      b.classList.toggle('on', edge);
      b.tabIndex = day === focus ? 0 : -1;
      day < lo && day !== range[step] ? b.setAttribute('aria-disabled', 'true') : b.removeAttribute('aria-disabled');
      day === now ? b.setAttribute('aria-current', 'date') : b.removeAttribute('aria-current');
      b.setAttribute('aria-label', `${spokenDay(day)}${day === range.s ? ', starts' : ''}${day === range.e ? ', ends' : ''}`);
    }
    $('[data-go="-1"]').setAttribute('aria-disabled', String(month <= floor()));
    paintEnds();
  }
  function paintEnds(){
    for (const k of ['s', 'e']){
      const pick = $(`[data-step=${k}]`), input = $(`[data-time=${k}]`);
      pick.parentElement.toggleAttribute('data-on', step === k);
      pick.setAttribute('aria-pressed', String(step === k));
      retext(pick.querySelector('b'), dayLabel(range[k]));
      input.toggleAttribute('data-open', showsTime && step === k);
      if (input !== document.activeElement && input.getAttribute('aria-invalid') !== 'true') input.value = range[`${k}t`];
    }
    const wrong = all('[data-time][aria-invalid=true]').length ? 'Set the time as HH:MM.' : rangeEnds(range) ? '' : 'It has to end after it starts.';
    const long = $('.cal-long');
    long.classList.toggle('bad', !!wrong);
    retext(long, wrong || lengthText(range));
  }
  const focusDay = () => $(`[data-day="${focus}"]`)?.focus({preventScroll: true});
  const take = next => { range = next; onChange(range); };

  function showFace(time){
    showsTime = time;
    pop.dataset.panel = time ? 'time' : 'days';
    $('.cal-months').inert = time;
    $('.wheels').inert = !time;
    paint(); place();
  }
  function showTime(k){
    step = k; hover = null;
    if (!showsTime) wheels.show(true);
    showFace(true);
  }

  function commit(input){
    wheels.finish();
    const time = clockValue(input.value), k = input.dataset.time;
    input.setAttribute('aria-invalid', String(!time));
    if (time){
      input.value = time;
      if (time !== range[`${k}t`]) take(typeTime(range, k, time));
      wheels.show();
    }
    paint();
    return !!time;
  }
  function choose(day){
    const starting = step === 's';
    take(starting ? moveStart(range, day) : pickEnd(range, day));
    step = starting || running ? 'e' : 's';
    hover = null; focus = day;
    paint(); place(); focusDay();
    $('.cal-said').textContent = starting ? `Starts ${dayLabel(range.s)}. Now choose the end day.` : `Ends ${dayLabel(range.e)}.`;
  }
  function turn(go){
    month = addMonths(month, go);
    if (!shown().includes(monthOf(focus))) focus = monthOf(lowest()) === month ? lowest() : `${month}-01`;
    paint(); place();
    $(`[data-go="${go}"]`).focus({preventScroll: true});
    $('.cal-said').textContent = shown().map(monthTitle).join(' and ');
  }
  function place(){
    const frame = layer.getBoundingClientRect(), anchor = button.getBoundingClientRect();
    pop.style.width = narrow() ? `${Math.max(328, anchor.width)}px` : '';
    pop.style.left = `${modal.offsetLeft + anchor.left - modal.getBoundingClientRect().left + Math.min(0, (anchor.width - pop.offsetWidth) / 2)}px`;
    const top = Math.max(8, Math.min(anchor.bottom - frame.top + 6, frame.height - pop.offsetHeight - 10));
    pop.style.top = `${top}px`;
    button.toggleAttribute('data-under', top < anchor.bottom - frame.top);
  }
  const resized = () => {
    const held = pop.contains(document.activeElement);
    paint(); place();
    if (held && !pop.contains(document.activeElement)) focusDay();
  };

  function close(){
    wheels.stop();
    calendar = null;
    removeEventListener('resize', resized);
    layer.remove();
    modal.inert = false;
    button.setAttribute('aria-expanded', 'false');
    button.removeAttribute('data-under');
  }
  const leave = () => { close(); button.focus({preventScroll: true}); };
  const cancel = () => { leave(); onChange(value); };
  function done(){
    for (const input of all('[data-time]')) if (!commit(input)){ input.focus(); return $('.cal-long').scrollIntoView({block: 'nearest'}); }
    leave();
  }

  layer.onpointerdown = e => { away = e.target === layer; touched = e.pointerType !== 'mouse'; layer.classList.remove('kb', 'keys'); };
  layer.onmousedown = e => { const k = e.target.dataset.time; if (k && touched && !(showsTime && step === k)) e.preventDefault(); };
  layer.onclick = e => {
    if (e.target === layer) return away && done();
    if (e.target.dataset.time) return pressTime(e.target);
    const t = e.target.closest('button'); if (!t) return;
    if (t.dataset.day) return choose(t.dataset.day);
    if (t.dataset.go) return turn(Number(t.dataset.go));
    if (t.dataset.step){
      wheels.finish();
      step = t.dataset.step; focus = range[step]; month = monthOf(focus); hover = null;
      showFace(false);
      return focusDay();
    }
    done();
  };
  function pressTime(input){
    if (document.activeElement !== input){ showTime(input.dataset.time); return wheels.focus(step); }
    if (fresh) selectSoon(input);
    fresh = false;
  }
  layer.addEventListener('focusin', ({target}) => {
    const {time, wheel} = target.dataset;
    if (time){
      wheels.finish();
      if (target.getAttribute('aria-invalid') !== 'true') target.value = range[`${time}t`];
      showTime(time); target.select(); fresh = true;
    }
    if (wheel && wheel !== step){ step = wheel; paintEnds(); }
  });
  layer.addEventListener('input', ({target}) => { if (target.value.replace(':', '').length === 4 && clockValue(target.value)) commit(target); });
  layer.addEventListener('change', e => { if (e.target.dataset.time) commit(e.target); });
  layer.addEventListener('pointerover', e => {
    const day = e.target.closest('[data-day]');
    if (step !== 'e' || e.pointerType !== 'mouse' || !day || day.dataset.day === hover || day.getAttribute('aria-disabled')) return;
    hover = day.dataset.day; paint();
  });
  layer.addEventListener('pointerout', e => { if (hover && !e.relatedTarget?.closest?.('.cal-months')){ hover = null; paint(); } });
  layer.onkeydown = e => {
    layer.classList.add('keys');
    if (e.key === 'Escape'){ e.preventDefault(); e.stopPropagation(); return cancel(); }
    if (e.key === 'Tab'){ e.stopPropagation(); hover = null; paint(); return trapTab(e, pop); }
    if (e.key === 'Enter' && e.target.dataset.time){ e.preventDefault(); return commit(e.target); }
    if (e.target.dataset.time && (e.key === 'ArrowUp' || e.key === 'ArrowDown')){
      const input = e.target, end = input.dataset.time;
      e.preventDefault();
      return stepTyped(input, e.key, (part, rows) => { wheels.step(end, part, rows); input.value = range[`${end}t`]; });
    }
    const day = e.target.dataset.day; if (!day || e.metaKey || e.ctrlKey || e.altKey) return;
    const months = e.shiftKey ? 12 : 1;
    const to = {ArrowLeft: () => addDays(day, -1), ArrowRight: () => addDays(day, 1), ArrowUp: () => addDays(day, -7), ArrowDown: () => addDays(day, 7), Home: () => addDays(day, -weekday(day)), End: () => addDays(day, 6 - weekday(day)), PageUp: () => sameDayIn(day, -months), PageDown: () => sameDayIn(day, months)}[e.key]?.();
    if (!to) return;
    e.preventDefault();
    focus = to < lowest() ? lowest() : to;
    if (step === 'e') hover = focus;
    reveal(focus); paint(); place(); focusDay();
  };

  scrim.append(layer);
  button.setAttribute('aria-expanded', 'true');
  calendar = {close, place};
  addEventListener('resize', resized);
  reveal(focus); paint(); place(); focusDay();
  modal.inert = true;
  if (!pillStill()) pop.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
}
