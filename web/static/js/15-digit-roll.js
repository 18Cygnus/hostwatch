/* ───────── Digit Roll (Item #37) + Live Simulation Tick (3.5s) ───────── */
const isDigit = c => c >= '0' && c <= '9';
function rollDigits(el, nextText){
  if (!el) return;
  const next = String(nextText), prev = el.dataset.val ?? el.textContent;
  if (prev === next) return;
  el.dataset.val = next;
  const gen = Number(el.dataset.drg || 0) + 1;
  el.dataset.drg = String(gen);
  /* Right-aligned, so 9 → 10 rolls the new leading digit in instead of snapping. A change of shape (980 → 1.01, a number
     → "—") has no digit-for-digit meaning: it swaps. So does a second change inside a running roll: keyframes can't
     retarget, and restarting from the top reads as a stutter. */
  const n = Math.max(prev.length, next.length), p = prev.padStart(n), q = next.padStart(n);
  const sameShape = [...q].every((c, i) => c === p[i] || (isDigit(c) || c === ' ') && (isDigit(p[i]) || p[i] === ' '));
  const t0 = Number(el.dataset.drt), busy = t0 > 0 && performance.now() - t0 < 200;
  if (!sameShape || busy || reduced() || ROOT.classList.contains('still') || !el.isConnected){ el.textContent = next; el.dataset.drt = ''; return; }
  el.dataset.drt = String(performance.now());
  const pNum = parseFloat(prev), nNum = parseFloat(next), up = isNaN(pNum) || isNaN(nNum) || nNum >= pNum;
  el.innerHTML = [...q].map((c, i) => c === p[i] ? `<span class="dr-c"><i>${esc(c)}</i></span>` : `<span class="dr-c ${up ? 'o-up' : 'o-dn'}" data-o="${esc(p[i])}"><i class="${up ? 'dr-in-up' : 'dr-in-dn'}">${esc(c)}</i></span>`).join('');
  setTimeout(() => { if (el.isConnected && el.dataset.drg === String(gen)){ el.textContent = next; el.dataset.drt = ''; } }, 200);
}
/* [data-live] targets of the current render, collected once: one querySelector per value was quadratic on ?data=many (A16). */
let liveEls = null, renderedSig = '';
function liveEl(k){
  if (!liveEls) liveEls = new Map([...document.querySelectorAll('[data-live]')].map(e => [e.dataset.live, e]));
  const el = liveEls.get(k);
  if (el && !el.isConnected){ liveEls = null; return liveEl(k); }
  return el;
}
/* What decides the markup rather than a number in it: status, which metrics exist, check state. A change re-renders. */
const dataSig = () => HOSTS.map(h => h.id + h.status + [h.cpu, h.mem, h.disk, h.load, h.net].map(v => v == null ? 0 : 1).join('')).join() + '|' + CHECKS.map(c => c.id + c.st + (c.ms == null) + !!c.paused).join();
/* Ticks write only host rows near the screen (A16): a row scrolling into view is brought up to date as it arrives. At
   homelab scale that is every row; at 1,000 hosts it is ~40 text swaps per tick instead of ~3,700. */
const livePut = (k, text, cls) => { const el = liveEl(k); if (!el) return; if (el.textContent !== text) el.textContent = text; if (cls != null && el.className !== cls) el.className = cls; };
function paintHost(h){
  if (!h || h.cpu == null) return;
  if (liveEl('h-cpu-' + h.id)){ livePut('h-cpu-' + h.id, fPct(h.cpu), heatCls(h.cpu, 70, 85)); livePut('h-mem-' + h.id, fPct(h.mem), heatCls(h.mem, 75, 90)); livePut('h-load-' + h.id, fNum(h.load, 2), loadCls(h)); livePut('h-net-' + h.id, fMbps(h.net)); }
  const el = liveEl('hl-' + h.id); if (!el) return;
  livePut('hl-' + h.id, fPct(h.cpu));
  const bar = el.nextElementSibling?.firstElementChild;
  if (bar){ bar.style.width = (fin(h.cpu) ? h.cpu : 0) + '%'; bar.classList.toggle('warn', h.cpu >= 85); }
}
const onScreen = new Set();
const rowIO = new IntersectionObserver(es => es.forEach(e => { const id = e.target.dataset.arg; if (e.isIntersecting){ onScreen.add(id); paintHost(byId(id)); } else onScreen.delete(id); }), {rootMargin: '300px 0px'});
function watchRows(v){ rowIO.disconnect(); onScreen.clear(); v.querySelectorAll('tr.row, .hlist .host').forEach(r => rowIO.observe(r)); }
function liveTick(){
  if (!LIVE.on || LIVE.state !== 'live' || ROOT.classList.contains('still') || document.hidden) return;
  // a random walk that only moves real numbers and never drags a value into the band it starts outside of
  const walk = (v, d, lo, hi) => fin(v) ? Math.max(Math.min(lo, v), Math.min(Math.max(hi, v), v + d)) : v;
  HOSTS.forEach(h => {
    h.cpu = walk(h.cpu, Math.round((Math.random() - 0.48) * 4), 4, 97);
    h.mem = walk(h.mem, Math.random() < 0.35 ? (Math.random() < 0.5 ? 1 : -1) : 0, 15, 96);
    h.net = walk(h.net, Math.round((Math.random() - 0.5) * 8), 1, Infinity);
    if (fin(h.peak) && h.net > h.peak) h.peak = h.net;   // today's peak can only rise
    if (fin(h.load)) h.load = +walk(h.load, (Math.random() - 0.5) * 0.14, 0.08, Infinity).toFixed(2);
  });
  CHECKS.forEach(c => {
    if (c.paused) return;
    c.ms = walk(c.ms, Math.round((Math.random() - 0.5) * 10), 2, Infinity);
    c.sg = walk(c.sg, Math.round((Math.random() - 0.5) * 10), 2, Infinity);
  });
  if (dataSig() !== renderedSig){ render(); return; }   // e.g. the open host went down: show the unreachable notice
  // In place, never a re-render (scroll, focus and hover stay). Only the KPI strips and the host cards roll (D-B);
  // table rows, the host list and response cells swap, in fixed-width boxes.
  const roll = (k, v) => rollDigits(liveEl(k), v);
  const put = livePut;
  if (S.route === 'overview' && !S.host){
    const {avg, egress} = fleetKpi(HOSTS.filter(inScope));
    roll('ov-avg', avg ?? '—'); roll('ov-egress', egress ?? '—');
    onScreen.forEach(id => paintHost(byId(id)));
  } else if (S.route === 'overview' && S.host){
    const h = byId(S.host);
    if (h && h.cpu != null){
      roll('hd-cpu', fNum(h.cpu)); roll('hd-mem', fNum(h.mem)); roll('hd-load', fNum(h.load, 2)); roll('hd-net', fNum(h.net)); roll('hd-memgb', memGB(h)); roll('hd-peak', fNum(h.peak));
      [['hd-cpu', h.cpu >= 85], ['hd-mem', h.mem >= 90]].forEach(([k, w]) => { const c = liveEl(k)?.closest('.card'); c?.querySelectorAll('.val, .hint').forEach(e => e.classList.toggle('warn', w)); });
      liveEl('hd-cpu')?.closest('.detail')?.classList.toggle('cpu-hot', h.cpu >= 85);
    }
    onScreen.forEach(id => paintHost(byId(id)));
    CHECKS.forEach(c => { if (c.host === S.host && !c.paused && fin(c.ms)) put('hc-ms-' + c.id, fmtMs(c.ms)); });
  } else if (S.route === 'uptime'){
    // the newest sample of each check is its live value, so the range's median can move; it is computed exactly as
    // the render computes it, so strip, list and detail keep agreeing
    const act = CHECKS.filter(c => cInScope(c) && !c.paused), ST = new Map(act.map(c => [c.id, uStats(c, S.urange)]));
    const med = uStrip(act, ST).med;
    if (med !== '—'){ roll('u-med', med); const u = liveEl('u-med')?.nextElementSibling; if (u && u.textContent !== 'ms') u.textContent = 'ms'; }   // from a "—" render
    act.forEach(c => { if (fin(c.ms)){ put('uc-ms-' + c.id, fmtMs(c.ms)); put('uc-j-' + c.id, fmtMs(c.ms)); } if (fin(c.sg)) put('uc-s-' + c.id, fmtMs(c.sg)); if (c.lastAt != null) put('uc-last-' + c.id, uLast(c)); });
    const d = cById(S.check), st = d && (ST.get(d.id) || uStats(d, S.urange));
    if (st){ put('uc-med-' + d.id, fmtMs(st.med)); put('uc-p95-' + d.id, fmtMs(st.p95)); }
  }
}
setInterval(liveTick, 3500);

