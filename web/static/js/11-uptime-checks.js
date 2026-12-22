/* ───────── Uptime checks ───────── */
/* A check probes one target from Jakarta and Singapore. It may belong to a host (it then follows that host's group
   and links to it) or stand alone, like a public URL. fail / part are days back from today (0 = today) with a full
   or partial outage; spike marks slow samples in the 24 h sparkline. */
const CHECKS = [
  {id:'api-health', name:'API health', type:'HTTP', target:'https://api.tokokita.id/health', host:'api-prod-01', group:'Production', every:'30 s', ms:142, sg:168, up:'99.98%', last:'12 s ago', st:'ok', fail:[], part:[41], spike:[30]},
  {id:'storefront', name:'Storefront', type:'HTTP', target:'https://tokokita.id', host:null, group:'Production', every:'60 s', ms:318, sg:352, up:'99.95%', last:'12 s ago', st:'ok', fail:[], part:[12, 63], spike:[]},
  {id:'pg-primary', name:'Postgres primary', type:'TCP', target:'db-primary:5432', host:'db-primary', group:'Production', every:'30 s', ms:4, sg:31, up:'100%', last:'30 s ago', st:'ok', fail:[], part:[], spike:[]},
  {id:'edge-sg-02', name:'edge-sg-02', type:'Ping', target:'152.69.211.9', host:'edge-sg-02', group:'Edge', every:'30 s', ms:null, sg:null, up:'97.21%', last:'7 min', st:'crit', fail:[0], part:[1], spike:[]},
  {id:'edge-sg-01', name:'edge-sg-01', type:'Ping', target:'152.69.211.4', host:'edge-sg-01', group:'Edge', every:'30 s', ms:44, sg:21, up:'99.99%', last:'30 s ago', st:'ok', fail:[], part:[], spike:[]},
  {id:'grafana', name:'Grafana', type:'HTTP', target:'https://grafana.home.lab', host:'monitoring', group:'Internal', every:'60 s', ms:88, sg:116, up:'99.90%', last:'1 min ago', st:'ok', fail:[], part:[5], spike:[]},
  {id:'nas-ssh', name:'backup-nas SSH', type:'TCP', target:'backup-nas:22', host:'backup-nas', group:'Internal', every:'60 s', ms:9, sg:37, up:'99.40%', last:'1 min ago', st:'warn', fail:[], part:[22, 23, 47], spike:[36, 37, 38]},
];
/* Dev only (break-ui): the same ?data= switch feeds worst-case checks. */
const DEV_DS = ['worst', 'one', 'empty', 'many'].includes(DATASET) ? DATASET : null;   // unknown ?data= values change nothing
(function applyCheckDataset(){
  if (!DEV_DS) return;
  const base = {type:'HTTP', host:null, group:'Production', every:'60 s', ms:120, sg:140, up:'99.95%', last:'12 s ago', st:'ok', fail:[], part:[], spike:[]};
  const mk = (o) => ({...base, ...o});
  let list = [];
  if (DATASET === 'worst') list = [
    mk({id:'portal', name:'Customer portal (Jakarta, behind Cloudflare)', target:'https://portal.northwind-industries-holdings.example.com/api/v2/health?deep=true&region=ap-southeast-3', group:'External', every:'30 s', ms:12480, sg:9310, up:'99.987%', st:'warn', part:[0,1,2,3,6,9,13,20,33,47,61,75,88], spike:[3,4,5,12,13,30,31,32,33,34]}),
    mk({id:'db', name:'db', type:'TCP', target:'db:5432', host:'db', ms:1, sg:23, up:'100%'}),
    mk({id:'k8s-node', name:'ip-10-120-34-217.ap-southeast-1.compute.internal', type:'Ping', target:'10.120.34.217', host:'ip-10-120-34-217.ap-southeast-1.compute.internal', group:'Kubernetes nodes · ap-southeast-1', every:'30 s', ms:null, sg:null, up:'0%', last:'never replied', st:'crit', fail:Array.from({length:90}, (_, i) => i)}),
    mk({id:'v6', name:'edge-sg-01 (IPv6)', type:'Ping', target:'2406:da18:77d:5c00:1c2b:8f9e:4d3a:91f7', host:'edge-sg-01', group:'Edge', every:'30 s', ms:18, sg:4, up:'99.99%'}),
    mk({id:'qris', name:'Pembayaran QRIS (Midtrans)', target:'https://api.midtrans.com/v2/ping', group:'External', ms:342, sg:288, up:'99.31%', st:'warn', part:[2,3,4,5,6,7,8]}),
    mk({id:'new', name:'Status page (added today)', target:'https://status.example.com', group:'External', ms:96, sg:110, up:'100%', last:'4 s ago', since:300}),   // since: minutes of history
    mk({id:'dr', name:'dr-postgres-standby-sin-01', type:'TCP', target:'10.140.2.17:5432', host:'dr-postgres-standby-sin-01', group:'Disaster recovery (Singapore)', ms:31, sg:2, up:'99.999%'}),
    mk({id:'gone', name:'Old Grafana (host removed)', target:'https://grafana-old.home.lab', host:'grafana-old', group:'Internal', ms:88, sg:91}),
  ];
  if (DATASET === 'one') list = [mk({id:'only', name:'db-primary', type:'TCP', target:'db-primary:5432', host:'db-primary', ms:4, sg:31, up:'100%'})];
  if (DATASET === 'many'){
    const types = ['HTTP', 'TCP', 'Ping'], groups = ['Production', 'Edge', 'Internal'];
    for (let n = 0; n < 240; n++){ const h = HOSTS[n % HOSTS.length]; list.push(mk({id:'c' + n, name:`${h.id} ${types[n % 3]}`, type:types[n % 3], target:types[n % 3] === 'HTTP' ? `https://${h.id}.internal/health` : `${h.id}:${n % 3 === 1 ? 22 : 0}`, host:h.id, group:groups[n % 3], st:n % 41 === 0 ? 'crit' : n % 17 === 0 ? 'warn' : 'ok', ms:n % 41 === 0 ? null : 20 + n % 200, sg:30 + n % 150, part:n % 9 ? [] : [n % 90]})); }
  }
  CHECKS.splice(0, CHECKS.length, ...list);
  S.check = CHECKS[0]?.id || null;
})();
const cById = id => CHECKS.find(c => c.id === id);
/* Narrow screens: the detail is a drawer over the list. It opens when a row is clicked and slides in from the
   right edge it lives on; opened or closed from the keyboard it just appears, like everything else here. */
const U = {drawer: false, anim: false};
function closeDrawer(){
  const sp = document.querySelector('.usplit'); U.drawer = false; if (!sp) return;
  const instant = lastInput === 'key' || reduced() || ROOT.classList.contains('still');
  const back = !sp.querySelector('.udet')?.contains(document.activeElement) && document.activeElement !== document.body ? null : sp.querySelector('.urow[aria-current=true], .arow[aria-current=true]');
  sp.classList.toggle('instant', instant); sp.removeAttribute('data-open');
  back?.focus({preventScroll: true});   // focus was in the drawer: it returns to the row that opened it
}
function openDrawerNextFrame(){
  requestAnimationFrame(() => requestAnimationFrame(() => { document.querySelector('.usplit')?.setAttribute('data-open', ''); U.anim = false; }));
}
const cInScope = c => S.scope === 'All' || c.group === S.scope;
const cFails = c => c.st === 'crit';   // "Failing" means down; a slow check is shown as slow, not failing (owner, D8)
/* Simulated history. Each check keeps a short list of events counted in minutes before the app's "now" (14:09:32):
   outages (down) and slow spells, seeded from its id and its fixture (fail / part / spike / up). Every number the page
   shows for a range (uptime, downtime, the period bars, the response line and its median and p95, Recent results) is
   read from those events and a seeded latency curve, so the list, the strip and the detail agree in 24h, 7d and 90d.
   Memory per check is the event list, one bucket array per range (built on first use) and the last three manual runs. */
const URANGE = {
  '24h': {min: 1440, n: 96, label: 'Last 24 hours', span: '24 hours'},     // 15-minute bars
  '7d': {min: 10080, n: 84, label: 'Last 7 days', span: '7 days'},          // 2-hour bars
  '90d': {min: 129600, n: 90, label: 'Last 90 days', span: '90 days'},      // one bar a day
};
const MIN_DAY = 1440, UH = new WeakMap();
function uHist(c){
  let h = UH.get(c); if (h) return h;
  const r = rng(c.id + ':hist'), ev = [], fail = c.fail || [], part = c.part || [], upv = parseFloat(c.up);
  const base = {j: fin(c.ms) ? c.ms : Math.round(18 + r() * 40), s: fin(c.sg) ? c.sg : Math.round(24 + r() * 50)};
  // a check that is down now has been down since the run of failed days that ends today began (7 min if only today)
  let run = 0; if (cFails(c)){ while (fail.includes(run)) run++; ev.push({a: run > 1 ? Math.min(run, 90) * MIN_DAY : 7, b: 0, k: 'down'}); }
  const at = (d, dur) => { const lo = d ? 0 : 20, off = lo + r() * Math.max(0, MIN_DAY - dur - lo); return {a: d * MIN_DAY + off + dur, b: d * MIN_DAY + off}; };
  fail.filter(d => d >= run).forEach(d => ev.push({...at(d, 900 + r() * 500), k: 'down'}));
  // partial days share what is left of the downtime the fixture's 90-day uptime implies, each under half a day
  const left = (100 - (isNaN(upv) ? 100 : upv)) / 100 * 90 * MIN_DAY - ev.reduce((s, e) => s + Math.min(e.a, 90 * MIN_DAY) - e.b, 0);
  const days = part.filter(d => !fail.includes(d)), w = days.map(() => .4 + r()), ws = w.reduce((s, v) => s + v, 0);
  days.forEach((d, i) => ev.push({...at(d, Math.max(3, Math.min(620, left > 0 ? left * w[i] / ws : 4 + r() * 16))), k: 'down'}));
  (c.spike || []).forEach(i => ev.push({a: (40 - i) * 36, b: (39 - i) * 36, k: 'slow'}));   // spike = slow sample i of 40 across 24 h
  if (c.st === 'warn') ev.push({a: 3 * uEvery(c) / 60, b: 0, k: 'slow'});                 // "3 slow replies in the last hour"
  UH.set(c, h = {ev, base, b: {}, runs: []});
  return h;
}
const uEvery = c => (parseFloat(c.every) || 60) * (/min/.test(c.every) ? 60 : 1);   // seconds
const uSpan = c => c.bornAt != null ? Math.max(0, (appNow() - c.bornAt) / 60000) : c.since ?? Infinity;   // minutes of history
const uTod = m => ((APP_T0 / 60000 - m) % MIN_DAY + MIN_DAY) % MIN_DAY;
const uDiurnal = m => 1 + .1 * Math.sin((uTod(m) - 420) / MIN_DAY * 2 * Math.PI);   // a little slower around 13:00
function uBuckets(c, rk){
  const h = uHist(c); if (h.b[rk]) return h.b[rk];
  const R = URANGE[rk], L = R.min / R.n, down = new Array(R.n).fill(0), slow = new Array(R.n).fill(0);
  h.ev.forEach(e => {
    const a = Math.min(e.a, R.min);
    for (let i = Math.floor(e.b / L); i < R.n && i * L < a; i++){ const ov = Math.min(a, (i + 1) * L) - Math.max(e.b, i * L); if (ov > 0) (e.k === 'down' ? down : slow)[i] += ov; }
  });
  const r = rng(c.id + rk), lat = (v, i) => Math.max(1, Math.round(v * uDiurnal((i + .5) * L) * (1 + (r() - .5) * .18) * (1 + 2.2 * Math.min(1, slow[i] / L))));
  const j = [], s = [];
  for (let i = 0; i < R.n; i++){ const gone = down[i] >= L / 2, vj = lat(h.base.j, i), vs = lat(h.base.s, i); j.push(gone ? null : vj); s.push(gone ? null : vs); }
  return h.b[rk] = {L, down, slow, j, s};
}
/* One probe sample at m minutes ago: what a scheduled result or a manual run reads. */
function uLatAt(c, p, m, salt){
  const h = uHist(c), r = rng(`${c.id}${p}${salt}`);
  let v = h.base[p] * uDiurnal(m) * (1 + (r() - .5) * .16);
  if (h.ev.some(e => e.k === 'slow' && e.b <= m && m < e.a)) v *= 2.6 + r();
  return Math.max(1, Math.round(v));
}
const uDownAt = (c, m) => uHist(c).ev.some(e => e.k === 'down' && e.b <= m && m < e.a);
const uSlow = (c, p, v) => fin(v) && v > 2 * uHist(c).base[p];
/* Everything one check shows for a range. Index 0 is the newest bar; its response is the live value. */
function uStats(c, rk){
  const h = uHist(c), R = URANGE[rk], B = uBuckets(c, rk), cover = Math.min(R.min, uSpan(c));
  const nb = Math.min(R.n, Math.max(1, Math.ceil(cover / B.L)));
  const down = h.ev.reduce((s, e) => e.k !== 'down' ? s : s + Math.max(0, Math.min(e.a, cover) - e.b), 0);
  const ongoing = h.ev.some(e => e.k === 'down' && e.b === 0), runSlow = h.runs.some(x => x.slow);
  const j = B.j.map((v, i) => i < nb ? v : null), s = B.s.map((v, i) => i < nb ? v : null);
  j[0] = fin(c.ms) ? c.ms : null; s[0] = fin(c.sg) ? c.sg : null;
  const bars = B.down.map((d, i) => i >= nb ? 0 : d >= B.L / 2 || (i === 0 && ongoing) ? 3 : d > 0 || B.slow[i] > 0 || (i === 0 && runSlow) ? 2 : 1);
  const all = [...j, ...s].filter(fin).sort((a, b) => a - b);
  return {up: cover > 0 ? Math.max(0, 100 * (1 - down / cover)) : 100, down, nb, bars, j, s,
    med: all.length ? Math.round(median(all)) : null, p95: all.length ? all[Math.ceil(all.length * .95) - 1] : null};
}
const fmtUp = v => v == null ? '—' : v >= 100 ? '100%' : (Math.floor(v * 100) / 100).toFixed(2).replace(/\.00$/, '') + '%';   // floored: any downtime stays under 100%
const fmtDown = m => m < .5 ? 'none' : m < 1 ? '<1 min' : m < 60 ? `${Math.round(m)} min` : m < MIN_DAY ? `${m / 60 | 0} h${Math.round(m % 60) ? ` ${Math.round(m % 60)} min` : ''}` : `${m / MIN_DAY | 0} d${Math.round(m % MIN_DAY / 60) ? ` ${Math.round(m % MIN_DAY / 60)} h` : ''}`;
const uAgo = ms => { const s = Math.max(0, ms / 1000 | 0); return s < 10 ? 'just now' : s < 60 ? `${s} s ago` : `${s / 60 | 0} min ago`; };
const uLast = c => URUN.has(c.id) ? 'checking…' : c.lastAt != null ? uAgo(appNow() - c.lastAt) : c.last;
/* Incidents keep matching by host (U5 is open); the range only decides how far back they count. */
const incAgeMin = i => { const m = /(\d{1,2}):(\d{2})/.exec(i.at || ''); if (!m) return 0; const d = APP_T0 / 60000 - (+m[1] * 60 + +m[2]); return d < 0 ? d + MIN_DAY : d; };
function bar90(c, st, rk){
  /* One tick per bar, oldest on the left, in the same groove as the fleet bar. Normal bars come from a repeating
     pattern that starts where the check's history starts; only bars with an outage or a slow spell are drawn on top. */
  const n = st.bars.length, W = n * 3 - 1, H = 16, x0 = (n - st.nb) * 3, pid = `tk-${esc(c.id)}-${rk}`;
  const marks = st.bars.map((b, i) => b < 2 ? '' : `<rect class="${b === 3 ? 'd-crit' : 'd-warn'}" x="${(n - 1 - i) * 3}" y="${b === 3 ? 0 : H / 2}" width="2" height="${b === 3 ? H : H / 2}" rx="1"/>`).join('');
  return `<span class="b90"><svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" role="img" aria-label="${URANGE[rk].label}: ${fmtUp(st.up)} up"><defs><pattern id="${pid}" width="3" height="${H}" patternUnits="userSpaceOnUse"><rect width="2" height="${H}" rx="1" class="d-ok"/></pattern></defs><rect x="${x0}" width="${Math.max(0, W - x0)}" height="${H}" fill="url(#${pid})"/>${marks}</svg></span>`;
}
/* Response by probe across the range, oldest first, in % of the chart's height. Bars that were mostly down are gaps
   in the lines and red zones under them. */
function probeSeries(c, st){
  const h = uHist(c), j = [...st.j].reverse(), s = [...st.s].reverse(), n = j.length;
  const top = Math.max(Math.max(1, ...j.filter(fin), ...s.filter(fin)) * 1.15, Math.max(h.base.j, h.base.s) * 1.9);
  const pc = v => fin(v) ? Math.max(2, v / top * 100) : null, zones = [];
  [...st.bars].reverse().forEach((b, k) => { if (b !== 3) return; const z = zones.at(-1); if (z && z[1] === k - 1) z[1] = k; else zones.push([k, k]); });
  return {j: j.map(pc), s: s.map(pc), n, zones};
}
const UMON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
function uAxis(rk){
  const R = URANGE[rk], now = Date.UTC(2026, 11, 12) + APP_T0;   // the app's today: Saturday 12 Dec 2026
  return [0, 1, 2].map(k => { const d = new Date(now - R.min * 60000 * (1 - k / 3)); return rk === '24h' ? String(d.getUTCHours()).padStart(2, '0') + ':00' : `${UMON[d.getUTCMonth()]} ${d.getUTCDate()}`; }).concat('now');
}
const fmtMs = ms => !fin(ms) ? '—' : ms >= 1000 ? `${(ms / 1000).toFixed(ms >= 10000 ? 1 : 2).replace(/\.?0+$/, '')} s` : `${ms} ms`;
const median = a => { const v = [...a].sort((x, y) => x - y), m = v.length >> 1; return v.length % 2 ? v[m] : (v[m - 1] + v[m]) / 2; };
const uReply = (c, v) => !fin(v) ? 'timeout' : `${c.type === 'HTTP' ? '200 · ' : 'reply '}${fmtMs(v)}`;
/* Six rows, newest first: manual runs, then the scheduled results before them. A check that is down shows two rounds
   of timeouts and then the last reply before the outage began. */
function checkResults(c){
  const h = uHist(c), sec = uEvery(c), t0 = APP_T0 - 2000, rows = [];
  const pair = (t, j, s) => rows.push([fmtT(t).slice(0, 8), 'Jakarta', j, uSlow(c, 'j', j)], [fmtT(t).slice(0, 8), 'Singapore', s, uSlow(c, 's', s)]);
  h.runs.forEach(x => pair(x.at, x.j, x.s));
  const out = h.ev.find(e => e.k === 'down' && e.b === 0), sched = c.bornAt != null ? [c.bornAt] : [t0, t0 - sec * 1000, t0 - 2 * sec * 1000];   // a new check has run once, when it was created
  if (out && out.a < 90 * MIN_DAY && out.a * 60 > 2 * sec) sched[2] = t0 - Math.ceil((out.a * 60 - 2) / sec) * sec * 1000;
  sched.forEach((t, k) => { const m = Math.max(0, (APP_T0 - t) / 60000); if (m > uSpan(c) && k) return; const dn = uDownAt(c, m); pair(t, dn ? null : uLatAt(c, 'j', m, t), dn ? null : uLatAt(c, 's', m, t)); });
  return rows.slice(0, 6).map(r => [r[0], r[1], uReply(c, r[2]), r[3]]);
}
const URUN = new Map();   // check id → timer of a manual run in flight
const UPT = new Map();    // check id → its open Pause/Resume toast
/* Strip numbers for the checks in scope, for the range: uptime is the mean of the rows' uptime, median response the
   median of their medians (what each detail shows), incidents the host-matched ones opened inside the range. */
function uStrip(active, ST){
  const R = URANGE[S.urange], ups = active.map(x => ST.get(x.id).up), meds = active.map(x => ST.get(x.id).med).filter(fin);
  const hosts = new Set(active.map(x => x.host).filter(Boolean));
  return {up: ups.length ? fmtUp(ups.reduce((a, v) => a + v, 0) / ups.length) : '—', med: meds.length ? String(Math.round(median(meds))) : '—',
    inc: active.length ? INC.filter(i => hosts.has(i.host) && incAgeMin(i) < R.min).length : '—'};
}
/* Keep the check you acted on in view: pausing it on Failing moves the tab to Paused, resuming it there moves to All,
   the way an incident's tab follows it (C3). Only for the selected check; another one's Undo leaves your view alone. */
function uFollow(c){
  if (c.id !== S.check) return;
  const fits = S.utab === 'paused' ? c.paused : S.utab === 'failing' ? !c.paused && cFails(c) : true;
  if (!fits) S.utab = c.paused ? 'paused' : 'all';
}
function renderUptime(){
  const rk = S.urange, R = URANGE[rk];
  const scoped = CHECKS.filter(cInScope);
  const pausedList = scoped.filter(c => c.paused);
  const activeScoped = scoped.filter(c => !c.paused);
  const byTab = S.utab === 'failing' ? activeScoped.filter(cFails) : S.utab === 'paused' ? pausedList : scoped;
  const list = byTab.filter(c => !S.utype || c.type === S.utype);
  if (!list.find(c => c.id === S.check)) S.check = list[0]?.id || null;
  // the URL follows the check on screen (a filter that drops it, an id that no longer exists), so a reload or a shared
  // link opens what you were looking at (B5)
  const want = '#/uptime' + (S.check ? '/' + S.check : '');
  if (S.route === 'uptime' && location.hash !== want){ history.replaceState(null, '', want); LAST.uptime = want; }
  const c = cById(S.check);
  const ST = new Map(scoped.map(x => [x.id, uStats(x, rk)]));
  const failing = activeScoped.filter(cFails).length;
  const k = uStrip(activeScoped, ST);
  const stats = [[`Uptime · ${rk}`, k.up, '', '', ''], [`Median response · ${rk}`, k.med, k.med === '—' ? '' : 'ms', '', 'u-med'], ['Failing now', activeScoped.length ? failing : '—', '', failing ? 'crit' : '', ''], [`Incidents · ${rk}`, k.inc, '', '', '']];
  const groups = [...new Set(list.map(x => x.group))];
  const sparkOf = (x, st) => {
    const v = [...st.j].reverse(), f = v.filter(fin), top = Math.max(Math.max(...f) * 1.1, (median(f) || 1) * 2.5);
    return spark(v.map(y => fin(y) ? y / top * 100 : null), x.st === 'warn' ? 'var(--warn)' : 'var(--faint)', {w: 76, h: 22, fill: false, width: 1.5, cls: 'u-sp'});
  };
  const rows = groups.map(g => `<div class="ugrp">${esc(g)}</div>` + list.filter(x => x.group === g).map(x => { const st = ST.get(x.id), cur = x.id === S.check; return `
    <button class="urow btn" data-act="ucheck" data-arg="${esc(x.id)}" ${cur ? 'aria-current="true"' : ''} tabindex="${cur ? 0 : -1}" style="${x.paused ? 'opacity:.65' : ''}">
      <span class="u-name">${x.paused ? '<span class="si a-mute" aria-label="Paused">' + I.pause + '</span>' : sicon(x.st)}<span><b>${esc(x.name)}${x.paused ? ' <span class="a-badge">Paused</span>' : ''}</b><span class="mono">${esc(x.type)} · ${esc(x.target)}</span></span></span>
      <span class="u-resp">${x.paused ? '<span class="u-flat">paused</span>' : !fin(x.ms) ? '<span class="u-flat">—</span><span class="mono crit-ink">timeout</span>' : `${sparkOf(x, st)}<span class="mono u-ms" data-live="uc-ms-${esc(x.id)}">${fmtMs(x.ms)}</span>`}</span>
      <span class="u-90">${bar90(x, st, rk)}</span>
      <span class="u-up mono ${cFails(x) && !x.paused ? 'crit-ink' : ''}">${fmtUp(st.up)}</span>
      <span class="u-last ${cFails(x) && !x.paused ? 'crit-ink' : ''}" data-live="uc-last-${esc(x.id)}">${x.paused ? 'Paused' : uLast(x)}</span>
    </button>`; }).join('')).join('');
  const none = !CHECKS.length;
  let det = none ? `<div class="empty-page"><div class="empty-card"><h2>No checks yet</h2><p>A check watches a URL, port or host from Jakarta and Singapore. Add one with New check.</p></div></div>`
    : `<div class="empty-page"><div class="empty-card"><h2>No checks here</h2><p>${S.utab === 'paused' ? 'Nothing is paused.' : 'Try another filter or scope.'}</p></div></div>`;
  if (c){
    const st = ST.get(c.id) || uStats(c, rk), {j, s, n, zones} = probeSeries(c, st), W = 400, H = 120, X = k => n > 1 ? k * W / (n - 1) : 0;
    const incs = INC.filter(i => c.host && i.host === c.host && incAgeMin(i) < R.min), busy = URUN.has(c.id);
    det = `<div class="udet-in">
      <div class="u-kick">${c.paused ? '<span class="sevline ack">Paused</span>' : c.st === 'ok' ? '<span class="u-okline">Up</span>' : `<span class="sevline ${c.st}">${ICON[c.st]}${c.st === 'crit' ? 'Down · 7 min' : 'Slow · 3 slow replies in the last hour'}</span>`}<span>every ${esc(c.every)} from Jakarta and Singapore</span></div>
      <h2>${esc(c.name)}</h2>
      <div class="u-target mono">${esc(c.type)} · ${esc(c.target)}</div>
      <div class="u-acts"><button class="ghost btn u-run" data-act="urun" data-arg="${esc(c.id)}" aria-busy="${busy}"><span>Run now</span><span aria-hidden="${!busy}">Running…</span></button><button class="ghost btn" data-act="upause" data-arg="${esc(c.id)}">${c.paused ? 'Resume' : 'Pause'}</button><button class="ghost btn" data-act="uedit" data-arg="${esc(c.id)}">Edit</button>${!c.host ? '' : byId(c.host) ? `<button class="hostlink btn" data-act="tohost" data-arg="${esc(c.host)}">${esc(c.host)}${I.arrow}</button>` : `<span class="hostgone" title="${esc(c.host)} is no longer in hostwatch. The check still runs against its target.">${esc(c.host)} · host removed</span>`}</div>
      <div class="facts u-facts">
        <div class="fact"><div class="l">Uptime · ${rk}</div><div class="v mono ${cFails(c) && !c.paused ? 'crit-ink' : ''}">${fmtUp(st.up)}</div></div>
        <div class="fact"><div class="l">Downtime</div><div class="v mono">${fmtDown(st.down)}</div></div>
        <div class="fact"><div class="l">Median</div><div class="v mono" data-live="uc-med-${esc(c.id)}">${fmtMs(st.med)}</div></div>
        <div class="fact"><div class="l">p95</div><div class="v mono" data-live="uc-p95-${esc(c.id)}">${fmtMs(st.p95)}</div></div>
      </div>
      <div class="chart u-chart"><div class="row"><h3>Response time by probe</h3><span class="legend"><span><i style="background:var(--c-cpu)"></i>Jakarta${fin(c.ms) ? ` <b class="mono" data-live="uc-j-${esc(c.id)}">${fmtMs(c.ms)}</b>` : ''}</span><span><i class="dash"></i>Singapore${fin(c.sg) ? ` <b class="mono" data-live="uc-s-${esc(c.id)}">${fmtMs(c.sg)}</b>` : ''}</span></span></div>
        <svg viewBox="0 0 ${W} ${H}" width="100%" height="${H}" preserveAspectRatio="none" aria-label="Response time by probe, ${R.label.toLowerCase()}">
          ${[30, 60, 90].map(y => `<line x1="0" x2="${W}" y1="${y}" y2="${y}" style="stroke:var(--line)" vector-effect="non-scaling-stroke"/>`).join('')}
          ${zones.map(([a, b]) => { const x0 = Math.max(0, X(a - .5)), x1 = Math.min(W, X(b + .5)); return `<rect data-m-fade x="${x0.toFixed(1)}" y="0" width="${Math.max(2, x1 - x0).toFixed(1)}" height="${H}" style="fill:var(--crit);opacity:.08"/>`; }).join('')}
          <g class="draw"><path data-m="probe-j-area" d="${areaPath(j, W, H)}" style="fill:var(--c-cpu);opacity:.08"/>
          <path data-m="probe-s-line" d="${linePath(s, W, H)}" fill="none" style="stroke:var(--c-mem)" stroke-width="1.5" stroke-dasharray="4 3" vector-effect="non-scaling-stroke"/>
          <path data-m="probe-j-line" d="${linePath(j, W, H)}" fill="none" style="stroke:var(--c-cpu)" stroke-width="2" vector-effect="non-scaling-stroke" stroke-linejoin="round"/></g>
        </svg>
        <div class="xaxis mono">${uAxis(rk).map(x => `<span>${x}</span>`).join('')}</div></div>
      <div class="u-sec"><h3>Incidents from this check</h3>${incs.length ? incs.map(i => `<button class="u-inc btn" data-act="toinc" data-arg="${i.id}">${sevIcon(i)}<span><b>${esc(i.title)}</b><span>${sevOf(i)[1]} · ${esc(i.ago)}</span></span>${I.arrow}</button>`).join('') : `<p class="mu">None in the last ${R.span}.</p>`}</div>
      <div class="u-sec"><h3>Recent results</h3><table class="plain"><thead><tr><th>Time</th><th>Probe</th><th class="r">Result</th></tr></thead><tbody>${checkResults(c).map(r => `<tr><td class="mono">${r[0]}</td><td>${r[1]}</td><td class="r mono ${r[2] === 'timeout' ? 'crit-ink' : r[3] ? 'warn-ink' : 'mu'}">${r[2]}</td></tr>`).join('')}</tbody></table></div>
    </div>`;
  }
  if (U.anim && c) openDrawerNextFrame();
  const tabs = [['all', 'All', scoped.length], ['failing', 'Failing', failing], ['paused', 'Paused', pausedList.length]];
  return `<div class="upage">
    <div class="strip ustrip">${stats.map(s => `<div class="stat"><div class="l">${s[3] ? ICON[s[3]] : ''}${s[0]}</div><div class="v mono ${s[3] && s[1] ? s[3] : ''}"><span class="dr" ${s[4] ? `data-live="${s[4]}"` : ''}>${s[1]}</span>${s[2] ? `<small>${s[2]}</small>` : ''}</div></div>`).join('')}</div>
    <div class="usplit" ${U.drawer && c && !U.anim ? 'data-open' : ''}>
      <div class="ulist">
        <div class="utools"><div class="tabs">${tabs.map(t => `<button class="btn" data-act="utab" data-arg="${t[0]}" aria-pressed="${S.utab === t[0]}">${t[1]}<span class="c num">${t[2]}</span></button>`).join('')}</div>
          <div class="chips">${['HTTP', 'TCP', 'Ping'].map(t => `<button class="chip btn" data-act="utype" data-arg="${t}" aria-pressed="${S.utype === t}">${t}</button>`).join('')}</div></div>
        <div class="uhead"><span>Check</span><span>Response<span class="u-h24"> · ${rk}</span></span><span>${R.label}</span><span class="r">Uptime</span><span>Checked</span></div>
        ${rows || `<p class="mu u-none">${none ? 'No checks yet.' : 'No checks match.'}</p>`}
      </div>
      <div class="udet" role="region" aria-label="Check detail">${c ? `<button class="u-close btn" data-act="uclose" aria-label="Close detail">${I.x}</button>` : ''}${det}</div>
    </div></div>`;
}

