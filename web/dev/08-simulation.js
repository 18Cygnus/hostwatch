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
    if (fin(h.peak) && h.net > h.peak){ h.peak = h.net; h.netHint = `peak ${h.peak} Mb/s today`; }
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
/* Host history per range, sampled back from "now" (app clock): 1h every minute, 24h every 15 minutes, 7d every 2 hours.
   It is a function of time, not of the sample index, so the same host shows the same past in every range: a coarse
   range keeps only the slow wiggles, the way averaged samples would. The shape follows what the host is doing now:
   a daily rhythm (quietest 03:00, busiest mid-afternoon WIB), a nightly 03:00 snapshot, the current value as the last
   sample, a CPU alert's onset where its text says it began, a reboot where the uptime says, and nothing after a down
   host's last report (13:55:02, the time the rest of the demo uses). */
const HB_LOST = (13 * 3600 + 55 * 60 + 2) * 1000, TODAY_DOW = 6;   // the demo's today is a Saturday (backups next Sun 01:00)
const SPANS = {'1h': {span: 3600e3, n: 61}, '24h': {span: DAY, n: 97}, '7d': {span: 7 * DAY, n: 85}};
const demoDay = t => DOW[(((TODAY_DOW + Math.floor(t / DAY)) % 7) + 7) % 7];
const upMs = u => { const m = /(\d+)d\s*(\d+)h/.exec(u || ''); return m ? (+m[1] * 24 + +m[2]) * 3600e3 : Infinity; };
function wobble(seed, t, step){   // smooth noise in [-~3, ~3]; octaves faster than the sample step average out
  let v = 0;
  for (const [p, a] of [[4 * 60e3, 1], [25 * 60e3, 1], [3 * 3600e3, 1.1], [DAY, .7]]){
    const w = Math.min(1, Math.max(0, (p / step - 1) / 3)); if (!w) continue;
    const x = t / p, i = Math.floor(x), f = x - i, s = f * f * (3 - 2 * f), k = j => rng(seed + p + ':' + j)() * 2 - 1;
    v += w * a * (k(i) + (k(i + 1) - k(i)) * s);
  }
  return v;
}
function demoHistory(h, range, at){
  /* "now" is the latest whole sample, so a re-render between samples draws the same chart (no stray morph). */
  const R = SPANS[range], step = R.span / (R.n - 1), now = Math.floor(at / step) * step, t0 = now - R.span, clamp = v => Math.max(1, Math.min(99, v));
  const cpuNow = fin(h.cpu) ? h.cpu : 30, memNow = fin(h.mem) ? h.mem : 40;   // a down host has no current value: a typical level up to its last report
  const lost = h.status === 'crit' ? HB_LOST : Infinity, boot = now - upMs(h.uptime);
  /* Days differ: each day's swing is 70–130% of the usual one, and weekends run lighter (today is one). */
  const dayAmp = t => { const d = Math.floor(t / DAY), wd = (((TODAY_DOW + d) % 7) + 7) % 7; return (.7 + .6 * rng(h.id + 'day' + d)()) * (wd === 0 || wd === 6 ? .75 : 1); };
  const A = h.group === 'Internal' ? .15 : .35, fac = t => 1 + A * dayAmp(t) * -Math.cos(2 * Math.PI * (clockOf(t) / 3600e3 - 3) / 24);
  const jit = (k, t) => (rng(h.id + k + Math.round(t / step))() - .5) * Math.min(5, 60e3 * 5 / step + .6);   // sample-to-sample jitter, rough at 1 min, faint at 2 h
  const onset = h.status === 'warn' && cpuNow >= 85 ? now - (+(/for (\d+) min/.exec(h.alert || '')?.[1] || 20)) * 60e3 : null;
  const base = (onset != null ? cpuNow * .72 : cpuNow) / fac(now);
  const snap = t => { const c = clockOf(t); return c >= 3 * 3600e3 && c < 3 * 3600e3 + 20 * 60e3 ? 9 : 0; };   // restic snapshot, 03:00
  const calm = t => base * fac(t) + snap(t) * Math.min(1, 20 * 60e3 / step) + wobble(h.id + 'c', t, step) * (1.5 + base * .07) + jit('c', t) * (1 + base / 40);
  const hot = t => cpuNow + wobble(h.id + 'p', t, step) * 1.4 + jit('p', t) * .8;   // pegged: high and tight
  const cpuAt = t => onset == null || t < onset - 120e3 ? calm(t) : t >= onset ? hot(t) : calm(t) + (hot(t) - calm(t)) * (t - onset + 120e3) / 120e3;
  const memAt = t => {
    const creep = (memNow >= 75 ? 1.2 : .3) * (now - t) / DAY;   // memory creeps up a little each day, a busy cache more
    const v = memNow - creep + wobble(h.id + 'm', t, step) * .9 + jit('m', t) * .25 + A * 2.5 * -Math.cos(2 * Math.PI * (clockOf(t) / 3600e3 - 3) / 24);
    return t < boot ? v + 3 : v - memNow * .3 * Math.exp(-(t - boot) / (5 * 3600e3));   // after a reboot the caches refill over a few hours
  };
  const ts = Array.from({length: R.n}, (_, i) => t0 + i * step);
  const fix = (vals, end) => { const d = end - vals.at(-1), k = Math.max(3, Math.round(R.n * .1)); return vals.map((v, i) => clamp(v + d * Math.max(0, (i - (R.n - 1 - k)) / k))); };
  const gap = (vals) => vals.map((v, i) => ts[i] > lost ? null : v);
  const cpu = gap(fix(ts.map(cpuAt), cpuNow)), mem = gap(fix(ts.map(memAt), memNow));
  if (h.status !== 'crit'){ cpu[R.n - 1] = cpuNow; mem[R.n - 1] = memNow; }
  return {range, cpu, mem, disk: series(h.id + 'd', 40, h.disk ?? 30, 1, {rise: h.disk >= 85 ? 6 : 1, waves: 0.5}), net: series(h.id + 'n', 40, h.net ? Math.min(90, h.net / 2) : 10, 14),
    ticks: timeTicks(range, t0, now, demoDay), tips: [], note: '', lost: lost < now ? {x: Math.max(0, (lost - t0) / R.span), at: fmtT(HB_LOST).slice(0, 5)} : null};
}
if (DEMO){
  hostHistory = h => demoHistory(h, S.range, appNow());
  hostEvents = h => (EVENTS[h.id] || DEFAULT_EVENTS).map(e => [e[0], e[1], e[2]]);
}
