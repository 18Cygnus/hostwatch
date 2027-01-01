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
  setHTML(el, [...q].map((c, i) => c === p[i] ? html`<span class="dr-c"><i>${c}</i></span>` : html`<span class="dr-c ${up ? 'o-up' : 'o-dn'}" data-o="${p[i]}"><i class="${up ? 'dr-in-up' : 'dr-in-dn'}">${c}</i></span>`));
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
const hostSig = ({cpu, mem, memUsed, disk, load, net, egress, peak, uptime, silentFor, lastReport, diskHint, netHint, disks, allDisks, ...fixed}) => JSON.stringify([fixed, [cpu, mem, disk, load, net].map(fin), disks?.map(d => [d.mount, d.quiet, d.off, d.over, !!d.full]), allDisks?.map(d => [d.mount, d.off]), disks?.length && shownDisk({id: fixed.id, disks}).mount, fixed.noData && [silentFor, lastReport]]);
const dataSig = () => RECENT.join() + '|' + HOSTS.map(hostSig).join() + '|' + CHECKS.map(c => c.id + c.st + (c.ms == null) + !!c.paused).join();
/* Ticks write only host rows near the screen (A16): a row scrolling into view is brought up to date as it arrives. At
   homelab scale that is every row; at 1,000 hosts it is ~40 text swaps per tick instead of ~3,700. */
const livePut = (k, text, cls) => { const el = liveEl(k); if (!el) return; if (el.textContent !== text) el.textContent = text; if (cls != null && el.className !== cls) el.className = cls; };
function paintHost(h){
  if (!h || h.noData) return;
  if (liveEl('h-cpu-' + h.id)){ livePut('h-cpu-' + h.id, fPct(h.cpu), heatCls(h.cpu, 70, 85)); livePut('h-mem-' + h.id, fPct(h.mem), heatCls(h.mem, 75, 90)); livePut('h-disk-' + h.id, fPct(h.disk), heatCls(h.disk, 75, 85)); livePut('h-up-' + h.id, h.uptime); livePut('h-load-' + h.id, fNum(h.load, 2), loadCls(h)); livePut('h-net-' + h.id, fMbps(h.net)); }
  const el = liveEl('hl-' + h.id); if (!el) return;
  livePut('hl-' + h.id, fPct(h.cpu));
  const bar = el.nextElementSibling?.firstElementChild;
  if (bar){ bar.style.width = (fin(h.cpu) ? h.cpu : 0) + '%'; bar.classList.toggle('warn', h.cpu >= 85); }
}
const onScreen = new Set();
const rowIO = new IntersectionObserver(es => es.forEach(e => { const id = e.target.dataset.arg; if (e.isIntersecting){ onScreen.add(id); paintHost(byId(id)); } else onScreen.delete(id); }), {rootMargin: '300px 0px'});
function watchRows(v){ rowIO.disconnect(); onScreen.clear(); v.querySelectorAll('tr.row, .hlist .host').forEach(r => rowIO.observe(r)); }
function paintLive(){
  if (dataSig() !== renderedSig){ render(); return; }   // e.g. the open host went down: show the unreachable notice
  paintIncidentNow();
  keepDiskPop();
  // In place, never a re-render (scroll, focus and hover stay). Only the KPI strips and the host cards roll (D-B);
  // table rows, the host list and response cells swap, in fixed-width boxes.
  const roll = (k, v) => rollDigits(liveEl(k), v);
  const rollRate = (k, mbps) => {
    const [value, unit] = fin(mbps) ? rate(mbps) : ['—', ''];
    roll(k, value);
    const small = liveEl(k)?.nextElementSibling; if (small && small.textContent !== unit) small.textContent = unit;
  };
  const put = livePut;
  if (S.route === 'overview' && !S.host){
    const {avg, egress} = fleetKpi(HOSTS.filter(inScope));
    roll('ov-avg', avg ?? '—'); rollRate('ov-egress', egress);
    onScreen.forEach(id => paintHost(byId(id)));
  } else if (S.route === 'overview' && S.host){
    const h = byId(S.host);
    if (h && h.cpu != null){
      const disk = shownDisk(h);
      roll('hd-cpu', fNum(h.cpu)); roll('hd-mem', fNum(h.mem)); roll('hd-load', fNum(h.load, 2)); roll('hd-memgb', memGB(h)); roll('hd-disk', fNum(disk ? disk.pct : h.disk));
      if (disk){ const other = h.disks.find(d => d.over && d !== disk); put('hd-disk-size', disk.size); put('hd-disk-full', disk.full); if (other) put('hd-disk-other', other.pct + '%'); }
      h.disks?.forEach(d => { put('dk-pct-' + d.mount, d.pct + '%'); const bar = liveEl('dk-bar-' + d.mount), box = liveEl('dk-box-' + d.mount); if (bar) bar.style.width = d.pct + '%'; if (box){ box.title = diskTitle(d); box.setAttribute('aria-label', diskLabel(d)); } });
      rollRate('hd-net', h.net);
      put('hd-disk-hint', h.diskHint); put('hd-net-hint', h.netHint);
      [['hd-cpu', h.cpu >= 85], ['hd-mem', h.mem >= 90], ['hd-disk', disk ? disk.over : h.disk >= 85]].forEach(([k, w]) => { const c = liveEl(k)?.closest('.card'); c?.querySelectorAll('.val, .hint').forEach(e => e.classList.toggle('warn', w)); });
      liveEl('hd-cpu')?.closest('.detail')?.classList.toggle('cpu-hot', h.cpu >= 85);
    }
    onScreen.forEach(id => paintHost(byId(id)));
    CHECKS.forEach(c => { if (c.host === S.host && !c.paused && fin(c.ms)) put('hc-ms-' + c.id, fmtMs(c.ms)); });
  } else if (S.route === 'alerts' && !DEMO){
    paintBeat();
  } else if (S.route === 'uptime' && !DEMO){
    HUB_CHECKS.forEach(c => put('uc-last-' + c.id, checkedText(c)));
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

