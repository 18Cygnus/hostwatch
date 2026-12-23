reconnect = () => setDataState('live');
Object.assign(ACT, {
  livepause: () => { LIVE.dataAt = freshAt(); LIVE.on = !LIVE.on; lsSet('hw-live', LIVE.on ? '1' : '0'); syncStatusBar(); toast(!LIVE.on ? 'Live metric simulation paused' : LIVE.state === 'live' ? 'Live metric simulation resumed' : 'Live resumes when the connection is back'); },
  cyclestate: () => { const i = (STATE_LIST.indexOf(LIVE.state) + 1) % STATE_LIST.length; setDataState(STATE_LIST[i]); },
  setstate: st => setDataState(st),
});
function liveTick(){
  if (!DEMO || !LIVE.on || LIVE.state !== 'live' || ROOT.classList.contains('still') || document.hidden) return;
  const walk = (v, d, lo, hi) => fin(v) ? Math.max(Math.min(lo, v), Math.min(Math.max(hi, v), v + d)) : v;
  HOSTS.forEach(h => {
    h.cpu = walk(h.cpu, Math.round((Math.random() - 0.48) * 4), 4, 97);
    h.mem = walk(h.mem, Math.random() < 0.35 ? (Math.random() < 0.5 ? 1 : -1) : 0, 15, 96);
    h.net = walk(h.net, Math.round((Math.random() - 0.5) * 8), 1, Infinity);
    if (fin(h.peak) && h.net > h.peak) h.peak = h.net;
    if (fin(h.load)) h.load = +walk(h.load, (Math.random() - 0.5) * 0.14, 0.08, Infinity).toFixed(2);
  });
  CHECKS.forEach(c => {
    if (c.paused) return;
    c.ms = walk(c.ms, Math.round((Math.random() - 0.5) * 10), 2, Infinity);
    c.sg = walk(c.sg, Math.round((Math.random() - 0.5) * 10), 2, Infinity);
  });
  paintLive();
}
if (DEMO){
  const wanted = new URLSearchParams(location.search).get('state');
  Object.assign(LIVE, {on: lsGet('hw-live') !== '0', state: STATE_LIST.includes(wanted) ? wanted : 'live', attempt: 2, retryAt: APP_T0 + 6000});
  LIVE.dataAt = LIVE.state === 'stale' ? APP_T0 - 134000 : APP_T0;
  addHTML(document.querySelector('.sb-l'), 'beforeend', html`<button class="sb-btn btn" id="sb-state-btn" data-act="cyclestate" title="Cycle data state (Live / Loading / Stale / Offline)">State: <b id="sb-state-lbl">Live</b></button>`);
  addHTML(document.getElementById('sb-live'), 'beforebegin', html`<button class="sb-btn btn" id="sb-pause-btn" data-act="livepause" title="Pause or resume live metric simulation">Pause live</button>`);
  hostSpark = h => h.cpu == null ? html`<svg class="sp" viewBox="0 0 150 22" width="150" height="22" aria-hidden="true"><path d="M0,14L104,14" style="stroke:var(--accent)" stroke-opacity=".35" stroke-width="1.5" fill="none"/><path d="M104,14L150,14" style="stroke:var(--crit)" stroke-width="1.5" stroke-dasharray="2 3" fill="none"/></svg>` : spark(series(h.id + 'g', 40, h.cpu, 10, {rise: h.status === 'warn' ? 16 : 3}), h.cpu >= 85 ? 'var(--warn)' : 'var(--c-cpu)', {w: 150, h: 22, fill: false, width: 1.5, cls: 'sp'});
  setInterval(liveTick, 3500);
}
