/* ───────── Logs ───────── */
/* One stream for every host. Lines are simulated: the last hour is generated once, then a new line arrives every
   couple of seconds while the page is open. Nothing on this page animates per line: lines arrive dozens of times a
   minute, so they simply appear. Scrolling down (or pressing Pause) holds the stream still and counts what arrives;
   Back to live puts those lines on top in one go. */
const LOG_UNIT = {caddy:'caddy.service', api:'api@prod.service', postgres:'postgresql@16-main', bullmq:'worker.service', redis:'redis-server.service', docker:'docker.service', prometheus:'prometheus.service', restic:'restic-backup.service', nginx:'nginx.service', systemd:'systemd'};
const LOG_GEN = [
  // weight, host, source, level, message (r = random request id, n = random number)
  [9, 'api-prod-01', 'api', 'INF', () => `GET /v1/orders 200 ${20 + LR() * 60 | 0}ms req=${rid()}`],
  [7, 'api-prod-02', 'api', 'INF', () => `GET /v1/cart 200 ${12 + LR() * 30 | 0}ms req=${rid()}`],
  [4, 'api-prod-01', 'api', 'INF', () => `POST /v1/checkout 201 ${150 + LR() * 120 | 0}ms req=${rid()}`],
  [6, 'edge-sg-01', 'caddy', 'INF', () => `GET / 200 ${8 + LR() * 20 | 0}ms upstream=api-prod-0${LR() > .5 ? 1 : 2}`],
  [4, 'worker-queue', 'bullmq', 'INF', () => `job email.send#${88000 + LR() * 900 | 0} completed in ${(0.6 + LR() * 1.4).toFixed(1)}s`],
  [2, 'worker-queue', 'bullmq', 'WRN', () => `queue lag ${30 + LR() * 30 | 0}s on "images" (8 workers busy)`],
  [3, 'redis-cache', 'redis', 'INF', () => `evicted ${(800 + LR() * 900 | 0).toLocaleString('en')} keys (maxmemory-policy allkeys-lru)`],
  [2, 'db-primary', 'postgres', 'INF', () => `checkpoint complete: wrote ${1200 + LR() * 900 | 0} buffers`],
  [2, 'ci-runner', 'docker', 'INF', () => `container runner-${1 + LR() * 8 | 0} exited 0 after ${1 + LR() * 4 | 0}m${10 + LR() * 49 | 0}s`],
  [2, 'monitoring', 'prometheus', 'DBG', () => `scrape target node_exporter@backup-nas took ${(1 + LR() * 1.6).toFixed(1)}s`],
  [1, 'backup-nas', 'restic', 'INF', () => `snapshot ${rid()} saved, ${(LR() * 900 | 0)} MiB added`],
  [2, 'staging', 'nginx', 'INF', () => `GET /health 200 ${2 + LR() * 6 | 0}ms`],
  [3, 'edge-sg-01', 'caddy', 'ERR', () => 'upstream edge-sg-02:443 dial tcp 152.69.211.9:443: i/o timeout'],
];
let LR = rng('logs');
const rid = () => (LR() * 0xffffff | 0).toString(16).padStart(6, '0');
const LOG_T0 = (14 * 3600 + 9 * 60 + 31) * 1000;        // newest generated line, 14:09:31 WIB
const fmtT = ms => { const s = ms / 1000, h = s / 3600 | 0, m = s % 3600 / 60 | 0, sec = s % 60; return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${sec.toFixed(3).padStart(6, '0')}`; };
let LOG_ID = 0;
function pickGen(t){
  const outage = t > LOG_T0 - 7.5 * 60000;                 // edge-sg-02 has been down for 7 minutes
  const pool = LOG_GEN.filter(g => outage || g[3] !== 'ERR');
  let w = pool.reduce((a, g) => a + g[0], 0) * LR();
  for (const g of pool){ w -= g[0]; if (w <= 0) return g; }
  return pool[0];
}
function mkLine(t, g){ return {id: ++LOG_ID, t, host: g[1], src: g[2], lvl: g[3], msg: g[4](), n: 1}; }
function buildLogs(){
  const out = [];
  const story = [   // the lines the incidents point at, newest first
    [0, 'edge-sg-01', 'caddy', 'ERR', 'upstream edge-sg-02:443 dial tcp 152.69.211.9:443: i/o timeout', 14],
    [324, 'edge-sg-01', 'caddy', 'WRN', 'health check failed for upstream edge-sg-02 (3/3), marking unhealthy'],
    [2213, 'db-primary', 'postgres', 'ERR', 'could not extend file "base/16384/2619": No space left on device', 1, 'HINT: Check free disk space.\nCONTEXT: COPY orders_archive, line 48211'],
    [2894, 'db-primary', 'systemd', 'WRN', 'disk /var/lib/postgresql at 91% (threshold 90%)'],
    [420000, 'edge-sg-02', 'caddy', 'WRN', 'heartbeat to monitoring delayed 12s'],
    [433000, 'edge-sg-02', 'caddy', 'INF', 'GET / 200 14ms upstream=api-prod-01'],
  ];
  let t = LOG_T0 - 400;
  while (t > LOG_T0 - 3600000){
    out.push(mkLine(t, pickGen(t)));
    t -= 700 + LR() * (t > LOG_T0 - 600000 ? 4000 : 36000);
  }
  story.forEach(([back, host, src, lvl, msg, n = 1, more]) => out.push({id: ++LOG_ID, t: LOG_T0 - back, host, src, lvl, msg, n, more}));
  out.sort((a, b) => b.t - a.t);
  // fold bursts: the same host + message repeating within a minute shows once with ×N
  const folded = [];
  for (const l of out){
    const prev = folded[folded.length - 1];
    if (prev && prev.host === l.host && prev.msg === l.msg && prev.t - l.t < 60000) prev.n += l.n; else folded.push(l);
  }
  return folded;
}
const LOGS = buildLogs();
/* Dev only (break-ui): worst-case log lines through the same boundary, and live lines from the dataset's own hosts. */
(function applyLogDataset(){
  if (!DEV_DS) return;
  if (DATASET === 'empty'){ LOGS.length = 0; return; }
  const ids = HOSTS.map(h => h.id), remap = {}; let k = 0;
  const host = h => ids.length ? (remap[h] ??= ids[k++ % ids.length]) : h;
  LOGS.forEach(l => { l.host = host(l.host); });
  LOG_GEN.forEach(g => { g[1] = host(g[1]); });
  if (DATASET === 'one'){ LOGS.splice(1); return; }
  if (DATASET === 'many'){
    const extra = [];
    for (let n = 0; n < 5000; n++){ const t = LOG_T0 - 400 - n * 700; const g = LOG_GEN[n % LOG_GEN.length]; extra.push({...mkLine(t, g), host: ids[n % ids.length]}); }
    LOGS.splice(0, LOGS.length, ...extra); return;
  }
  const t = LOG_T0 - 100, aws = ids[0] || 'ip-10-120-34-217.ap-southeast-1.compute.internal';
  const worst = [
    {lvl:'ERR', host:aws, src:'kube-system/coredns-7db6d8ff4d-x2v9k', msg:'[ERROR] plugin/errors: 2 api.northwind-industries-holdings.example.com. A: read udp 10.120.34.217:41022->10.120.0.2:53: i/o timeout', n:1284},
    {lvl:'INF', host:'pg-analytics-replica-03-jkt', src:'api', msg:'{"level":"info","ts":"2026-12-12T07:09:31.204Z","msg":"request completed","method":"POST","path":"/v1/orders/9f1c2a7e-4b3d-4c8e-9a1f-2b7c6d5e4f3a/items","status":201,"duration_ms":212.48,"user_id":"usr_01HZX9K3QW8E5R7T2Y4U6I8O0P","request_id":"req_7f3a9c2b1d4e","ip":"2406:da18:77d:5c00:1c2b:8f9e:4d3a:91f7","ua":"Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1"}'},
    {lvl:'WRN', host:'redis-sessions-01', src:'nginx', msg:'GET /search?q=%3Cscript%3Ealert(document.cookie)%3C%2Fscript%3E&utm_source=newsletter&utm_medium=email&utm_campaign=december_2026_flash_sale_jakarta_bandung_surabaya HTTP/1.1 403 0 "-" "sqlmap/1.8.11#stable (https://sqlmap.org)"'},
    {lvl:'ERR', host:'db', src:'api', msg:"TypeError: Cannot read properties of undefined (reading 'items')", more:'    at OrderService.total (/srv/api/dist/orders/service.js:214:31)\n    at async Promise.all (index 3)\n    at async CheckoutController.create (/srv/api/dist/checkout/controller.js:88:19)\n    at async /srv/api/node_modules/@nestjs/core/router/router-execution-context.js:46:28\n    at async /srv/api/node_modules/@nestjs/core/router/router-proxy.js:9:17'},
    {lvl:'CRT', host:'dr-postgres-standby-sin-01', src:'postgres', msg:'PANIC:  could not write to file "pg_wal/xlogtemp.31337": No space left on device'},
    {lvl:'INF', host:'edge-sg-01', src:'docker', msg:'\u001b[32minfo\u001b[39m: Server listening on http://0.0.0.0:3000 \u001b[90m(pid 1)\u001b[39m'},
    {lvl:'NTC', host:'redis-sessions-01', src:'systemd', msg:'Started session-4821.scope - Session 4821 of User arya.'},
    {lvl:'INF', host:'pg-analytics-replica-03-jkt', src:'api', msg:'Pesanan #INV/2026/12/000481 dibuat oleh Aleksandra Wiśniewska-Kowalczyk · 東京倉庫から発送予定'},
    {lvl:'DBG', host:'db', src:'api', msg:''},
    {lvl:'WRN', host:'db', src:'api', msg:'تم رفض الطلب: الرصيد غير كافٍ (order 48211) · הזמנה נדחתה'},
    {lvl:'INF', host:'edge-sg-01', src:'docker', msg:'🚀 deploy finished ✅ 3/3 replicas healthy 👍🏽 · build 👨‍👩‍👧 #4821'},
    {lvl:'ERR', host:'db', src:'api', msg:'payload rejected: ' + 'eyJvcmRlcklkIjoiOWYxYzJhN2UiLCJpdGVtcyI6W3sic2t1IjoiQTEiLCJxdHkiOjJ9XX0'.repeat(28).slice(0, 1990)},
  ];
  worst.forEach((w, i) => LOGS.unshift({id: ++LOG_ID, t: t - i * 900, n: 1, ...w}));
  LOGS.sort((a, b) => b.t - a.t);
})();
const L = {paused: false, buffer: [], brush: null, open: null, around: null, srcOpen: false, drag: false};
/* Four levels get a look (ERR, WRN, INF, DBG). Anything else a log source sends keeps its own word on screen but
   sorts, filters and colours as the nearest of the four: syslog CRIT/ALERT/EMERG and FATAL/PANIC are errors, NOTICE is
   info, TRACE is debug. Unknown words count as info rather than vanishing from every filter. */
const LVL_RANK = {DBG: 0, INF: 1, WRN: 2, ERR: 3};
const LVL_ALIAS = {CRT: 'ERR', CRIT: 'ERR', CRITICAL: 'ERR', ALERT: 'ERR', EMERG: 'ERR', FATAL: 'ERR', PANIC: 'ERR', ERROR: 'ERR', WARN: 'WRN', WARNING: 'WRN', NTC: 'INF', NOTICE: 'INF', INFO: 'INF', DEBUG: 'DBG', TRC: 'DBG', TRACE: 'DBG'};
function lvlOf(l){ const v = (l.lvl || '').toUpperCase(); return LVL_RANK[v] != null ? v : LVL_ALIAS[v] || 'INF'; }
/* Days. A line's time is ms since midnight of the app's today, Sat 12 Dec 2026 WIB, so the week behind it is negative.
   Lines from another day show their weekday instead of milliseconds, in the same 12 characters. */
const LOG_DAY = 86400000, LOG_DATE0 = Date.UTC(2026, 11, 12);
const WDAY = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'], MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const dayT = t => ((t % LOG_DAY) + LOG_DAY) % LOG_DAY;
const dateOf = t => new Date(LOG_DATE0 + Math.floor(t / LOG_DAY) * LOG_DAY);
const lineTime = t => t >= 0 && t < LOG_DAY ? fmtT(t) : `${WDAY[dateOf(t).getUTCDay()]} ${fmtT(dayT(t)).slice(0, 8)}`;
const recvTime = t => { const d = dateOf(t); return `${t >= 0 && t < LOG_DAY ? '' : `${WDAY[d.getUTCDay()]} ${d.getUTCDate()} ${MON[d.getUTCMonth()]} · `}${fmtT(dayT(t))} WIB`; };
/* The week behind the story hour, built on first use (a 24h or 7d range) from its own seed: the same week on every load,
   and the live tail's sequence never depends on whether it was built. The day has a shape: quiet nights, busier
   evenings, CI only in weekday office hours, the 02:00 backup, Sunday's update window, a staging deploy that went wrong
   on Wednesday, and what the other pages describe this morning (api-prod-02 5xx from 11:44, Redis memory from 12:10, the
   database disk crossing 90% at 13:04). About 25,000 lines: the store holds 7 days and drops what falls out of them. */
const LOG_KEEP = 7 * LOG_DAY;
let logHistory = false;
function buildHistory(){
  const keep = LR; LR = rng('logs-week');
  const out = [], top = LOG_T0 - 3600000, bottom = LOG_T0 - LOG_KEEP;
  const at = (d, h, m) => d * LOG_DAY + (h * 60 + m) * 60000;   // d: days from today (0, -1, ...)
  const ev = (t, host, src, lvl, msg) => { if (t < top && t >= bottom) out.push({id: ++LOG_ID, t, host, src, lvl, msg, n: 1}); };
  const hr = t => dayT(t) / 3600000, weekend = t => dateOf(t).getUTCDay() % 6 === 0;
  const load = t => { const h = hr(t); return (h < 6 ? .35 : h < 8 ? .6 : h < 12 ? 1 : h < 14 ? 1.1 : h < 18 ? 1 : h < 22 ? 1.2 : .6) * (weekend(t) ? .8 : 1); };
  const office = t => !weekend(t) && hr(t) >= 9 && hr(t) < 19 ? 2.5 : 0, flat = () => 1, never = () => 0;
  const busy = t => load(t) > 1.1 ? .25 : 0;   // the queue only lags at the evening peak; today's lag is the 13:51 incident
  const R = 3.2 / 44;   // lines a minute per weight point: the story hour's quiet rate, a line every ~19 s at midday
  const gen = [
    ...LOG_GEN.filter(g => g[3] !== 'ERR').map(g => [...g, g[3] === 'WRN' ? busy : g[2] === 'docker' ? office : g[2] === 'restic' ? never : /prometheus|nginx|postgres/.test(g[2]) ? flat : load]),
    [3, 'edge-sg-02', 'caddy', 'INF', () => `GET / 200 ${8 + LR() * 20 | 0}ms upstream=api-prod-0${LR() > .5 ? 1 : 2}`, load],
    [.4, 'db-primary', 'postgres', 'INF', () => `automatic vacuum of table "shop.public.orders": index scans: 1, pages: ${LR() * 900 | 0} removed`, flat],
  ];
  for (let m = top - 60000; m >= bottom; m -= 60000)   // minute by minute: each template's expected count, dithered
    for (const g of gen){ let n = Math.floor(g[0] * R * g[5](m) + LR()); while (n-- > 0) out.push(mkLine(m + LR() * 60000, g)); }
  for (let d = -6; d <= 0; d++){   // the nightly backup
    const s = at(d, 2, 0) + LR() * 20000;
    ev(s, 'backup-nas', 'restic', 'INF', 'backup started: 6 hosts, repository /mnt/tank/restic');
    ['api-prod-01', 'api-prod-02', 'db-primary', 'redis-cache', 'monitoring', 'staging'].forEach((h, i) => ev(s + 60000 + i * 100000 + LR() * 30000, 'backup-nas', 'restic', 'INF', `snapshot ${rid()} saved for ${h}, ${20 + LR() * 900 | 0} MiB added`));
    ev(s + 700000, 'backup-nas', 'restic', 'INF', `forget: removed ${1 + LR() * 3 | 0} snapshots (keep-daily 7, keep-weekly 4)`);
    ev(s + 720000, 'backup-nas', 'restic', 'INF', `backup finished in ${11 + LR() * 3 | 0}m${10 + LR() * 49 | 0}s`);
  }
  ['api-prod-01', 'api-prod-02', 'worker-queue', 'ci-runner', 'staging'].forEach((h, i) => {   // Sunday's update window, 03:00-04:00
    const k = h === 'ci-runner' ? '6.1.0-28-amd64' : '6.8.0-51-generic'; let s = at(-6, 3, 2 + i * 7) + LR() * 30000;
    ev(s, h, 'systemd', 'INF', 'Starting apt-daily-upgrade.service - Daily apt upgrade and clean activities...');
    ev(s += 40000, h, 'systemd', 'INF', `unattended-upgrades: Packages that will be upgraded: libssl3 openssl linux-image-${k}`);
    ev(s += 95000 + LR() * 40000, h, 'systemd', 'INF', 'Finished apt-daily-upgrade.service - Daily apt upgrade and clean activities.');
    ev(s + 2000, h, 'systemd', 'WRN', `*** System restart required *** (linux-image-${k})`);
  });
  const reboot = (h, s, k) => {   // ci-runner after the updates (up 6d 3h), staging after its deploy (up 2d 21h)
    ev(s, h, 'systemd', 'INF', 'Stopping docker.service - Docker Application Container Engine...');
    ev(s + 4000, h, 'systemd', 'INF', 'systemd-shutdown: Syncing filesystems and block devices.');
    ev(s + 52000, h, 'systemd', 'INF', `Booting Linux ${k}`);
    ev(s + 61000, h, 'systemd', 'INF', 'Started docker.service - Docker Application Container Engine.');
  };
  reboot('ci-runner', at(-6, 11, 6), '6.1.0-28-amd64');
  for (let k = 0; k < 26; k++) ev(at(-3, 16, 51) + k * 38000 + LR() * 20000, 'staging', 'nginx', k % 4 ? 'ERR' : 'WRN', k % 4 ? `GET /api/health 502 ${2 + LR() * 3 | 0}ms upstream prematurely closed connection` : 'connect() failed (111: Connection refused) while connecting to upstream app:3000');
  reboot('staging', at(-3, 17, 8), '6.8.0-51-generic');
  for (let t = at(0, 11, 44); t < at(0, 12, 2); t += 20000 + LR() * 40000) ev(t, 'api-prod-02', 'api', 'ERR', `GET /v1/cart 502 ${2000 + LR() * 1100 | 0}ms req=${rid()} upstream redis-cache:6379 timeout`);
  ev(at(0, 11, 45) + 12000, 'edge-sg-01', 'caddy', 'WRN', 'upstream api-prod-02:8080 returned 502 (5 in 60s)');
  ev(at(0, 12, 2) + 31000, 'api-prod-02', 'api', 'INF', 'redis reconnected after 1094 ms, pool 32/32');
  for (let t = at(0, 12, 10) + 15000; t < top; t += 200000 + LR() * 100000) ev(t, 'redis-cache', 'redis', 'WRN', `used_memory ${(30.6 + LR() * .8).toFixed(1)}G of 32G, evicting under maxmemory-policy allkeys-lru`);
  ev(at(0, 13, 4) + 12000, 'db-primary', 'systemd', 'WRN', 'disk /var/lib/postgresql at 90% (threshold 90%)');
  LR = keep;
  out.sort((a, b) => b.t - a.t);
  const folded = [];
  for (const l of out){ const prev = folded[folded.length - 1]; if (prev && prev.host === l.host && prev.msg === l.msg && prev.t - l.t < 60000) prev.n += l.n; else folded.push(l); }
  return folded;
}
function ensureHistory(){
  if (logHistory || DEV_DS) return;   // a dev dataset is exactly the lines it lists
  logHistory = true;
  for (const l of buildHistory()) LOGS.push(l);   // all older than the story hour and the tail, so it goes on the end
}
/* Ranges. Sixty bins whatever the range (15 s, 1 min, 24 min, 2.8 h), the last one holding now; the axis rolls forward as
   the tail passes the end of the last bin. A zoom is kept as times, not bins, so it stays on the same minutes when the
   axis rolls; a zoom that reaches the last bin stays open-ended, so the tail keeps arriving into it. */
const LOG_SPAN = {'15m': 900000, '1h': 3600000, '24h': LOG_DAY, '7d': 7 * LOG_DAY};
const LOG_WORD = {'15m': 'last 15 minutes', '1h': 'last hour', '24h': 'last 24 hours', '7d': 'last 7 days'};
function logAxis(){ const span = LOG_SPAN[S.lrange] || 3600000, bin = span / 60, end = (Math.floor(logClock / bin) + 1) * bin; return {span, bin, end, from: end - span}; }
function tLabel(t, ax, tick){
  const d = dateOf(t), hm = fmtT(dayT(t)).slice(0, !tick && ax.span <= 900000 ? 8 : 5);
  if (ax.span > LOG_DAY) return `${MON[d.getUTCMonth()]} ${d.getUTCDate()}${tick ? '' : ' ' + hm}`;
  return !tick && Math.floor(t / LOG_DAY) !== Math.floor(logClock / LOG_DAY) ? `${WDAY[d.getUTCDay()]} ${hm}` : hm;
}
const brushBins = ax => L.brush && [Math.max(0, Math.floor((L.brush[0] - ax.from) / ax.bin)), L.brush[2] ? 59 : Math.min(59, Math.ceil((L.brush[1] - ax.from) / ax.bin) - 1)];
/* Sources: what each host's agent ships (journald units, Docker containers, files). Off stops that source shipping, so
   the tail drops its new lines, and hides what it already sent until it is back on. Kept in this browser. */
const LOG_OFF = new Set((() => { try { return JSON.parse(lsGet('hw-logsrc-off')) || []; } catch (e) { return []; } })());
const srcKey = (host, src) => `${host} · ${src}`;
const srcKind = s => s === 'docker' ? ['docker', 'runner-*'] : s === 'prometheus' ? ['docker', 'prometheus'] : s === 'nginx' ? ['file', '/var/log/nginx/access.log'] : ['journald', LOG_UNIT[s] || s];
const LOG_SOURCES = DEV_DS ? [] : [['api-prod-01', 'api'], ['api-prod-01', 'systemd'], ['api-prod-02', 'api'], ['api-prod-02', 'systemd'], ['db-primary', 'postgres'], ['db-primary', 'systemd'], ['db-replica', 'postgres'], ['worker-queue', 'bullmq'], ['worker-queue', 'systemd'], ['redis-cache', 'redis'], ['edge-sg-01', 'caddy'], ['edge-sg-02', 'caddy'], ['ci-runner', 'docker'], ['ci-runner', 'systemd'], ['monitoring', 'prometheus'], ['staging', 'nginx'], ['staging', 'systemd'], ['backup-nas', 'restic']];
function logSources(){   // the agent config, plus anything a dataset sends that the config doesn't list
  const seen = new Map(LOG_SOURCES.map(([h, s]) => [srcKey(h, s), [h, s]]));
  for (const l of LOGS) if (!seen.has(srcKey(l.host, l.src))) seen.set(srcKey(l.host, l.src), [l.host, l.src]);
  return [...seen].map(([key, [host, src]]) => ({key, host, src}));
}
/* What the stream shows: query, level, scope, sources that are on, and the time window (the range, narrowed by a zoom).
   noZoom is the histogram's own view, which keeps the whole range and only marks the zoom. */
function logFilter(noZoom){
  const f = parseQ(S.lq), ax = logAxis(); f.from = ax.from; f.to = Infinity;
  if (L.brush && !noZoom){ f.from = Math.max(f.from, L.brush[0]); if (!L.brush[2]) f.to = L.brush[1]; }
  return f;
}
/* LOGS is newest first, so a window is one run from the top: stop at the first line older than it. */
function logScan(f, fn){ for (const l of LOGS){ if (l.t < f.from) break; if (logMatch(l, f) && fn(l) === false) break; } }
function logBins(ax){
  const out = Array.from({length: 60}, () => ({inf: 0, wrn: 0, err: 0}));
  logScan(logFilter(true), l => { if (l.t >= ax.end) return; const k = lvlOf(l); out[Math.floor((l.t - ax.from) / ax.bin)][k === 'ERR' ? 'err' : k === 'WRN' ? 'wrn' : 'inf'] += l.n || 1; });
  return out;
}
let LH = null;   // the histogram on screen: {ax, bins}, so a tail line can bump one bin instead of recounting the range
/* Info, warn and err stacked per bin, to scale: the bars count the same lines the stream lists. A bin with any warning or
   error shows at least 2px of it; an empty layer draws nothing, since a sliver of colour would claim one that never happened. */
function histPaths(bins){
  const W = 1000, H = 64, bw = W / 60, max = Math.max(...bins.map(v => v.inf + v.wrn + v.err)), p = {inf: '', wrn: '', err: ''};
  bins.forEach((v, i) => {
    let y = H; const x = Math.round(i * bw + 1), w = Math.round(bw - 2);
    for (const k of ['inf', 'wrn', 'err']){ if (!v[k]) continue; const h = Math.max(k === 'inf' ? 1 : 2, Math.round(v[k] / max * (H - 4))); y -= h; p[k] += `M${x} ${y}h${w}v${h}h-${w}z`; }
  });
  return `<path class="v-inf" d="${p.inf}"/><path class="v-wrn" d="${p.wrn}"/><path class="v-err" d="${p.err}"/>`;
}
function brushRect(ax){ const b = brushBins(ax); return b && b[1] >= b[0] ? `<rect class="lbrush" x="${(b[0] * 1000 / 60).toFixed(1)}" y="0" width="${((b[1] - b[0] + 1) * 1000 / 60).toFixed(1)}" height="64" rx="3"/>` : ''; }
function logHisto(ax, bins){
  if (!bins.some(v => v.inf + v.wrn + v.err)) return `<div class="lhist lhist-none">${S.lq.trim() || S.llevel !== 'all' || LOG_OFF.size ? 'No matching lines' : 'No lines'} in the ${LOG_WORD[S.lrange]}</div>`;
  return `<svg class="lhist" viewBox="0 0 1000 64" preserveAspectRatio="none" aria-label="Log volume, ${LOG_WORD[S.lrange]}"><g class="draw">${histPaths(bins)}</g>${brushRect(ax)}</svg>`;
}
const sumBins = (bins, lo, hi) => bins.slice(lo, hi + 1).reduce((a, v) => ({inf: a.inf + v.inf, wrn: a.wrn + v.wrn, err: a.err + v.err}), {inf: 0, wrn: 0, err: 0});
const winHTML = (lo, hi) => { const v = sumBins(LH.bins, lo, hi); return `${v.wrn.toLocaleString('en')} warnings · ${v.err.toLocaleString('en')} errors · `; };
function histTopHTML(ax, bins){
  const b = brushBins(ax), [lo, hi] = b || [0, 59], v = sumBins(bins, lo, hi), tot = v.inf + v.wrn + v.err;
  const win = b ? `${tLabel(ax.from + lo * ax.bin, ax)}–${L.brush[2] ? 'now' : tLabel(ax.from + (hi + 1) * ax.bin, ax)}` : `${tLabel(ax.from, ax)}–now`;
  return `<b class="num">${tot.toLocaleString('en')} ${tot === 1 ? 'line' : 'lines'}</b><span class="lwin">${v.wrn.toLocaleString('en')} warnings · ${v.err.toLocaleString('en')} errors · ${b ? `<b class="lwin-t mono">${win}</b>` : win}</span>${b ? `<button class="lclear btn" data-act="lbrush">Clear window ${I.x}</button>` : tot ? '<span class="lhint">Drag across to zoom</span>' : ''}`;
}
const axisHTML = ax => `${[0, 15, 30, 45].map(i => `<span>${tLabel(ax.from + i * ax.bin, ax, true)}</span>`).join('')}<span>now</span>`;
const histCardHTML = (ax, bins) => `<div class="lhist-top">${histTopHTML(ax, bins)}</div>${logHisto(ax, bins)}<div class="xaxis mono">${axisHTML(ax)}</div>`;
/* Redraw the histogram card from LOGS: after a filter change, a source toggle, or when the tail rolls the axis. A drag in
   progress keeps the card it started on; it lands on the next sync. */
function syncHisto(){
  const card = document.querySelector('.lhist-card'); if (!card || L.drag) return;
  const ax = logAxis(); LH = {ax, bins: logBins(ax)};
  if (L.brush && !L.brush[2] && L.brush[1] <= ax.from){ L.brush = null; refreshLogs(); }   // the zoomed minutes scrolled out of the range
  card.innerHTML = histCardHTML(ax, LH.bins); bindBrush(card);
}
function parseQ(q){
  const f = {host: [], level: [], source: [], text: []};
  for (const tok of q.trim().split(/\s+/).filter(Boolean)){
    const m = tok.match(/^(host|level|source):(.*)$/i);
    if (m){ if (m[2]) f[m[1].toLowerCase()].push(m[2].toLowerCase()); }   // a bare "host:" is still being typed: no filter yet
    else f.text.push(tok.replace(/^"|"$/g, '').toLowerCase());
  }
  return f;
}
const LVL_WORD = {err: 'ERR', error: 'ERR', wrn: 'WRN', warn: 'WRN', warning: 'WRN', inf: 'INF', info: 'INF', dbg: 'DBG', debug: 'DBG'};
function logMatch(l, f){
  if (f.from != null && (l.t < f.from || l.t >= f.to)) return false;
  if (LOG_OFF.size && LOG_OFF.has(srcKey(l.host, l.src))) return false;
  const h = byId(l.host);
  if (h && !inScope(h)) return false;
  const lv = lvlOf(l);
  if (S.llevel === 'warn' && LVL_RANK[lv] < 2) return false;
  if (S.llevel === 'error' && lv !== 'ERR') return false;
  if (f.host.length && !f.host.some(x => l.host.toLowerCase().includes(x))) return false;
  if (f.source.length && !f.source.some(x => l.src.toLowerCase().includes(x))) return false;
  if (f.level.length && !f.level.some(x => { const w = LVL_WORD[x] || x.toUpperCase(); return w === l.lvl || w === lv; })) return false;
  if (!f.text.length) return true;
  const hay = `${plain(l.msg)} ${l.more || ''} ${l.host} ${l.src} ${l.lvl}`.toLowerCase();   // free text looks in every column
  return f.text.every(x => hay.includes(x));
}
const LVL_CLS = {ERR: 'err', WRN: 'wrn', INF: 'inf', DBG: 'dbg'};
/* Colour codes some apps print (\x1b[32m…) are noise once they leave a terminal: drop them before showing or searching. */
const plain = s => String(s ?? '').replace(/\x1b\[[0-9;?]*[A-Za-z]/g, '');
/* Host names in a 120px column: the first label of a qualified name (ip-10-120-34-217, not the shared
   .ap-southeast-1.compute.internal tail), cut in the middle when still long, because sibling hosts usually differ at
   the end (pg-a…lica-03-jkt vs …lica-04-jkt). Same helpers as the sidebar chip. The full name is in the tooltip. */
const logHost = h => midCut(shortHost(h), 16);
const burstHTML = n => n > 1 ? `<span class="l-burst num">×${n.toLocaleString('en')}</span>` : '';
const msgHTML = l => l.msg ? `<span class="l-mt">${esc(plain(l.msg))}</span>` : '<span class="l-mt l-none">(empty message)</span>';
const lrowHTML = l => `<div class="lrow ${LVL_CLS[lvlOf(l)]}" data-id="${l.id}" data-focus-key="l${l.id}" role="button" tabindex="-1" aria-expanded="${L.open === l.id}"><span class="l-t mono">${lineTime(l.t)}</span><span class="l-lv mono" title="${esc(l.lvl)}">${esc(l.lvl)}</span><button class="l-h mono" tabindex="-1" data-lq="host:${esc(l.host)}" title="Filter to ${esc(l.host)}">${esc(logHost(l.host))}</button><button class="l-s mono" tabindex="-1" data-lq="source:${esc(l.src)}" title="Filter to ${esc(l.src)}">${esc(l.src)}</button><span class="l-m mono">${msgHTML(l)}${burstHTML(l.n)}</span></div>`;
const lineText = l => `${lineTime(l.t)} ${l.lvl} ${l.host} ${l.src} ${plain(l.msg)}${l.more ? '\n' + l.more : ''}`;
function lexpandHTML(l){
  const inc = INC.find(i => i.host === l.host && i.status !== 'resolved');
  const pid = 1000 + (l.id * 7919 % 60000), [kind, name] = srcKind(l.src);
  return `<div class="lx" data-for="${l.id}">
    <div class="lx-msg mono">${l.msg ? esc(plain(l.msg)) : '<span class="l-none">(empty message)</span>'}${l.more ? '<br>' + esc(l.more).replace(/\n/g, '<br>') : ''}</div>
    <div class="lx-f"><span><i>host</i><b class="mono">${esc(l.host)}</b></span><span><i>${kind === 'docker' ? 'container' : kind === 'file' ? 'file' : 'unit'}</i><b class="mono">${esc(name)}</b></span><span><i>pid</i><b class="mono">${pid}</b></span><span><i>level</i><b class="mono">${esc(l.lvl)}${lvlOf(l) !== l.lvl ? ` <span class="l-alias">shown as ${lvlOf(l)}</span>` : ''}</b></span><span><i>received</i><b class="mono">${recvTime(l.t)}</b></span>${l.n > 1 ? `<span><i>repeated</i><b class="mono">${l.n}× in the last minute</b></span>` : ''}</div>
    <div class="lx-a">${L.around === l.id ? '' : `<button class="ghost btn" data-around="${l.id}">Show 50 lines around</button>`}<button class="ghost btn" data-lq="host:${esc(l.host)}">Only ${esc(logHost(l.host))}</button>${byId(l.host) ? `<button class="ghost btn" data-act="tohost" data-arg="${esc(l.host)}">Open ${esc(logHost(l.host))}${I.arrow}</button>` : ''}${inc ? `<button class="ghost btn" data-act="toinc" data-arg="${inc.id}">Open incident: ${esc(inc.title)}</button>` : ''}<button class="ghost btn lx-copy" data-copy="${l.id}">Copy line</button></div></div>`;
}
/* Why the stream is empty decides what it says: nothing has ever arrived, a filter hides everything, or the scope does. */
function lemptyText(){
  if (!LOGS.length) return '<b>No log lines yet.</b> Lines show up here as soon as a host\'s agent starts sending them.';
  const when = L.brush ? 'this window' : `the ${LOG_WORD[S.lrange]}`;
  if (S.lq.trim() || S.llevel !== 'all' || L.brush || LOG_OFF.size) return `No lines match in ${when}. Clear the search, widen the window, or turn a source back on.`;
  return `No lines from hosts in this scope in ${when}.`;
}
const LOG_CAP = 2000;   // the stream draws the newest 2,000 lines of its window; a zoom or a search reaches the rest
const lcapHTML = r => r.count > LOG_CAP ? `Showing the newest ${r.shown.toLocaleString('en')} of ${r.lines.toLocaleString('en')} lines. Zoom into the histogram or search to reach older ones.` : '';   // lines, like the header: a burst row is n lines
/* The lines to draw: the newest LOG_CAP in the window, how many rows match in all, and how many log lines those rows
   stand for (a burst row is n lines). "Show 50 lines around" sets the filters aside for the 25 lines either side. */
function logRows(){
  if (L.around){
    const i = LOGS.findIndex(l => l.id === L.around), out = [];
    const ok = l => { const h = byId(l.host); return !(LOG_OFF.size && LOG_OFF.has(srcKey(l.host, l.src))) && !(h && !inScope(h)); };
    if (i >= 0){ for (let k = i, n = 0; k >= 0 && n < 26; k--) if (ok(LOGS[k])){ out.unshift(LOGS[k]); n++; } for (let k = i + 1; k < LOGS.length && out.length < 50; k++) if (ok(LOGS[k])) out.push(LOGS[k]); }   // near the top, older lines make up the 50
    const lines = out.reduce((a, l) => a + (l.n || 1), 0);
    return {rows: out, count: out.length, lines, shown: lines};
  }
  const rows = []; let count = 0, lines = 0, shown = 0;
  logScan(logFilter(), l => { if (rows.length < LOG_CAP){ rows.push(l); shown += l.n || 1; } count++; lines += l.n || 1; });
  return {rows, count, lines, shown};
}
function renderLogs(){
  if (LOG_SPAN[S.lrange] > 3600000) ensureHistory();
  const ax = logAxis(); LH = {ax, bins: logBins(ax)};
  const r = logRows();
  return `<div class="lpage">
    <div class="ltools">
      <div class="lq-wrap"><label class="search lq ${S.lq.trim() ? 'has-q' : ''}">${I.search}<input id="lq" type="text" placeholder="Search logs, or type host: source: level:" value="${esc(S.lq)}" autocomplete="off" spellcheck="false" aria-label="Search logs" role="combobox" aria-expanded="false" aria-autocomplete="list" aria-controls="lsug"><span class="kbd lq-k">/</span><button class="lq-x btn" data-act="lqclear" aria-label="Clear search">${I.x}</button></label>
        <div class="lsug" id="lsug" role="listbox" aria-label="Suggestions" hidden></div></div>
      <div class="seg" role="group" aria-label="Level">${[['all', 'All'], ['warn', 'Warn +'], ['error', 'Error']].map(([k, t]) => `<button class="btn" data-act="llevel" data-arg="${k}" aria-pressed="${S.llevel === k}">${t}</button>`).join('')}</div>
      <div class="lsrc-wrap">${srcBtnHTML()}<div class="lsrc-pop" id="lsrc-pop" role="dialog" aria-label="Log sources" ${L.srcOpen ? '' : 'hidden'}>${L.srcOpen ? srcPopHTML() : ''}</div></div>
    </div>
    <div class="lfilters" ${activeFilters().length || L.around ? '' : 'hidden'}>${filtersHTML(r)}</div>
    <div class="lhist-card">${histCardHTML(ax, LH.bins)}</div>
    <div class="lwrap">
      <div class="lstream" id="lstream">
        <div class="lhead"><span>Time</span><span>Lvl</span><span>Host</span><span>Source</span><span>Message</span></div>
        <div id="lrows">${r.rows.map(lrowHTML).join('')}</div>
        <p class="lempty mu" ${r.rows.length ? 'hidden' : ''}>${lemptyText()}</p><p class="lcap mu" ${r.count > LOG_CAP ? '' : 'hidden'}>${lcapHTML(r)}</p>
      </div>
      <div class="lpaused" ${L.paused ? '' : 'hidden'}><span id="lpending-t">${pendingHTML(L.buffer.length)}</span><button class="pri-btn btn" data-act="llive">Back to live${I.up}</button></div>
    </div>
  </div>`;
}
function logsAfterRender(root){
  const st = root.querySelector('#lstream'); if (!st) return;
  if (L.open){ const r = st.querySelector(`.lrow[data-id="${L.open}"]`); const l = LOGS.find(x => x.id === L.open); if (r && l){ r.classList.add('open'); r.insertAdjacentHTML('afterend', lexpandHTML(l)); } else L.open = null; }
  st.addEventListener('scroll', () => { if (!LG && !L.paused && LIVE.state === 'live' && st.scrollTop > 24) setLogPaused(true); }, {passive: true});   // the glide's own scrolling isn't the reader's
  for (const t of ['wheel', 'touchstart', 'pointerdown', 'keydown']) st.addEventListener(t, stopGlide, {passive: true});
  bindBrush(root.querySelector('.lhist-card'));
  if (L.srcOpen) syncReadOnly(root.querySelector('#lsrc-pop'));
}
/* Drag across the histogram to zoom; a click with no drag clears an existing zoom (kept behaviour, B4). */
function bindBrush(card){
  const svg = card?.querySelector('svg.lhist'); if (!svg) return;   // no lines: nothing to brush
  svg.addEventListener('pointerdown', e => {
    const ax = LH.ax, box = svg.getBoundingClientRect(), at = x => Math.max(0, Math.min(59, Math.floor((x - box.left) / box.width * 60)));
    const a = at(e.clientX); let b = a, moved = false;
    svg.setPointerCapture(e.pointerId); L.drag = true;
    const ghost = document.createElementNS('http://www.w3.org/2000/svg', 'rect'); ghost.setAttribute('class', 'lbrush'); ghost.setAttribute('y', 0); ghost.setAttribute('height', 64); ghost.setAttribute('rx', 3); svg.appendChild(ghost);
    const label = card.querySelector('.lwin'), was = label.innerHTML;
    const draw = () => {
      const lo = Math.min(a, b), hi = Math.max(a, b);
      ghost.setAttribute('x', (lo * 1000 / 60).toFixed(1)); ghost.setAttribute('width', ((hi - lo + 1) * 1000 / 60).toFixed(1));
      label.innerHTML = `${winHTML(lo, hi)}<b class="lwin-t mono">${tLabel(ax.from + lo * ax.bin, ax)}–${hi === 59 ? 'now' : tLabel(ax.from + (hi + 1) * ax.bin, ax)}</b>`;
    };
    draw();
    const mv = ev => { const n = at(ev.clientX); if (n !== b){ b = n; moved = true; draw(); } };
    const up = () => {
      svg.removeEventListener('pointermove', mv); L.drag = false;
      if (!moved && !L.brush){ ghost.remove(); label.innerHTML = was; return; }
      const lo = Math.min(a, b), hi = Math.max(a, b);
      L.brush = moved ? [ax.from + lo * ax.bin, ax.from + (hi + 1) * ax.bin, hi === 59] : null; L.around = null; render();
    };
    svg.addEventListener('pointermove', mv); svg.addEventListener('pointerup', up, {once: true}); svg.addEventListener('pointercancel', up, {once: true});
  });
}
function setLogRange(r){
  if (!LOG_SPAN[r] || r === S.lrange) return;
  S.lrange = r; L.brush = null; L.open = null; L.around = null;   // a zoom belongs to the range it was drawn on
  render();
}
/* Live button: the icon is the action a click takes (pause while live, play while paused), the word is the state. */
/* Both states live in the markup; aria-pressed picks one and CSS animates the switch: the two pause bars fold into
   the two halves of a play triangle (and back), then the new word rolls in letter by letter, crisp. Nothing is re-rendered, so a
   second click mid-switch simply reverses it. */
const liveBtnInner = () => `<svg class="lb-ico" viewBox="0 0 24 24" aria-hidden="true"><path class="lb-a" d="M6 5L10 5L10 19L6 19Z"/><path class="lb-b" d="M14 5L18 5L18 19L14 19Z"/></svg><span class="lb-lbl"><span class="lb-live">${qChars('Live')}</span><span class="lb-paused">${qChars('Paused')}</span></span>`;
const liveBtnAttrs = paused => `aria-label="${paused ? 'Resume live tail' : 'Pause live tail'}" title="${paused ? 'Resume live tail' : 'Pause live tail'}"`;
const pendingHTML = n => n ? `<b class="num">${n.toLocaleString('en')}</b> new ${n === 1 ? 'line' : 'lines'}` : 'Paused · no new lines yet';
/* The button hugs its current word: the label box takes the shown word's width, so "Live" is not padded out to the
   width of "Paused". Animated with the icon morph; it only resizes this one small button. */
function syncLiveWidth(){
  const lbl = document.querySelector('.live-btn .lb-lbl'); if (!lbl) return;
  const word = lbl.querySelector(L.paused ? '.lb-paused' : '.lb-live');
  lbl.style.width = word.getBoundingClientRect().width + 'px';
}
document.fonts?.ready.then(syncLiveWidth);
function syncQuietWidth(){
  const t = document.querySelector('.as-q .q-t'); if (!t) return;
  const w = t.querySelector(AL.quiet ? '.q-on' : '.q-off').getBoundingClientRect().width;
  t.style.width = w ? w + 'px' : '';   // hidden at narrow widths measures 0: leave it unset rather than pin it shut
}
document.fonts?.ready.then(syncQuietWidth);
addEventListener('resize', () => { if (S.route === 'alerts') syncQuietWidth(); });   // the word comes back when the page widens
function setLogPaused(p){
  L.paused = p;
  const btn = document.querySelector('.live-btn'), pill = document.querySelector('.lpaused');
  const still = lastInput === 'key' || reduced() || ROOT.classList.contains('still');
  if (btn && still) btn.classList.add('instant');   // keyboard and reduced motion flip it with no roll
  if (btn){ btn.setAttribute('aria-pressed', String(!p)); btn.setAttribute('aria-label', p ? 'Resume live tail' : 'Pause live tail'); btn.title = btn.getAttribute('aria-label'); syncLiveWidth(); }
  if (btn && still){ void btn.offsetWidth; btn.classList.remove('instant'); }
  if (pill){ pill.hidden = !p; const t = pill.querySelector('#lpending-t'); if (t) t.innerHTML = pendingHTML(L.buffer.length); }
  if (!p){
    // back to live: buffered lines go on top in one go, folded like tail lines (B2), and the reader lands on the newest
    for (let i = L.buffer.length - 1; i >= 0; i--) logIngest(L.buffer[i]);   // the buffer is newest first: oldest goes in first
    L.buffer = []; L.around = null;
    const lost = document.activeElement?.closest('.lpaused, #lrows');   // the pill hides and the rows are rebuilt
    refreshLogs(); syncHisto(); document.getElementById('lstream')?.scrollTo(0, 0);
    if (lost) document.querySelector('.live-btn')?.focus({preventScroll: true});
  }
}
/* One line into the store. A repeat of the newest line the reader can see (same host and message, within a minute)
   folds into it as ×N and moves up with its new time; it is never folded into a line the filters hide (B3). A line the
   filters hide folds the same way against the newest stored line. Returns the row that changed and how. */
function logIngest(l){
  const f = logFilter(), shows = logMatch(l, f);
  let near = LOGS[0];
  if (shows){ near = null; for (const x of LOGS){ if (x.t < f.from) break; if (logMatch(x, f)){ near = x; break; } } }
  if (near && near.host === l.host && near.msg === l.msg && l.t - near.t < 60000){
    near.n += l.n || 1; near.t = l.t;
    if (near !== LOGS[0]){ LOGS.splice(LOGS.indexOf(near), 1); LOGS.unshift(near); }   // keeps LOGS newest first
    return {line: near, fold: true, shows};
  }
  LOGS.unshift(l);
  while (LOGS.length && LOGS[LOGS.length - 1].t < l.t - LOG_KEEP) LOGS.pop();   // the store holds 7 days
  return {line: l, fold: false, shows};
}
/* A tail line enters at the top without a jump (b5). In the same frame as the insert the stream scrolls down by the
   line's height, so nothing on screen moves; then it eases back up over 180ms and the new line slides into view. The
   reader sees a short glide instead of every line leaping a row at once, and the page has no layout shift. A second
   line mid-glide retargets from where the first one is. Any touch, wheel or key on the stream hands it back to the
   reader at once. Reduced motion and ?still get the plain insert. */
let LG = null;   // the glide in flight: {raf, to}
function glideIn(st, h){
  if (!h || reduced() || ROOT.classList.contains('still')) return;
  const to = LG ? LG.to : st.scrollTop; cancelAnimationFrame(LG?.raf);
  st.scrollTop += h;   // this frame only compensates; moving in the same frame would count as a shift
  LG = {to, st, raf: requestAnimationFrame(t0 => {
    const from = st.scrollTop;
    const step = now => { if (!LG) return; const p = Math.min(1, (now - t0) / 180); st.scrollTop = from + (to - from) * (1 - Math.pow(1 - p, 4)); if (p < 1) LG.raf = requestAnimationFrame(step); else LG = null; };
    LG.raf = requestAnimationFrame(step);
  })};
}
/* A wheel or touch hands the scroll to the reader where it is; a press or a key (a click on a row, the header) lands the
   glide at once, so the stream is never left a few px down with every later line under the sticky header. */
const stopGlide = e => { if (!LG) return; cancelAnimationFrame(LG.raf); if ((e?.type === 'pointerdown' && e.pointerType !== 'touch') || e?.type === 'keydown') LG.st.scrollTop = LG.to; LG = null; };
let logClock = LOG_T0;
/* The app's "now" starts at 14:09:32 and runs on real elapsed time, so a hidden tab or a late timer can't make the clock
   or the stale counters fall behind (review A12). ?still pins it for screenshots. */
const APP_T0 = LOG_T0 + 1000, REAL_T0 = Date.now();
const appNow = () => ROOT.classList.contains('still') ? APP_T0 : APP_T0 + (Date.now() - REAL_T0);
LIVE.dataAt = LIVE.state === 'stale' ? APP_T0 - 134000 : APP_T0; LIVE.retryAt = APP_T0 + 6000;
setInterval(() => { if (!ROOT.classList.contains('still')){ syncStatusBar(); syncBanner(); } }, 1000);
setInterval(() => {
  if (S.route !== 'logs' || LIVE.state !== 'live' || ROOT.classList.contains('still') || document.hidden || DEV_DS === 'empty') return;   // no tail without a connection
  logClock += 900 + LR() * 2600;
  const l = mkLine(logClock, pickGen(logClock));
  if (LOG_OFF.has(srcKey(l.host, l.src))) return;   // a source that is off doesn't ship
  if (L.paused){ L.buffer.unshift(l); const n = document.getElementById('lpending-t'); if (n) n.innerHTML = pendingHTML(L.buffer.length); return; }
  if (L.around){ L.buffer.unshift(l); return; }   // reading the lines around one line holds the tail like a pause
  const {line, fold, shows} = logIngest(l), rows = document.getElementById('lrows');
  if (LH && l.t >= LH.ax.end) syncHisto();   // past the last bin: the axis rolls forward
  else if (LH && logMatch(l, logFilter(true))){   // one bin up; the header follows
    const k = lvlOf(l); LH.bins[Math.floor((l.t - LH.ax.from) / LH.ax.bin)][k === 'ERR' ? 'err' : k === 'WRN' ? 'wrn' : 'inf']++;
    const g = document.querySelector('.lhist .draw'), top = document.querySelector('.lhist-top');
    if (g && !L.drag){ g.innerHTML = histPaths(LH.bins); top.innerHTML = histTopHTML(LH.ax, LH.bins); } else syncHisto();
  }
  if (!rows || !shows) return;
  syncMatchCount();
  if (fold){
    const row = rows.querySelector(`.lrow[data-id="${line.id}"]`);
    if (row){ row.querySelector('.l-t').textContent = lineTime(line.t); row.querySelector('.l-m').innerHTML = msgHTML(line) + burstHTML(line.n); }
    return;
  }
  rows.insertAdjacentHTML('afterbegin', lrowHTML(line).replace('class="lrow ', 'class="lrow cv-on '));   // drawn at its real height at once, never a placeholder first (b5)
  glideIn(rows.parentElement, rows.firstElementChild.getBoundingClientRect().height);
  if (rows.children.length > LOG_CAP){ const last = rows.lastElementChild; if (+last.dataset.id !== L.open) last.remove(); }
  document.querySelector('.lempty')?.setAttribute('hidden', '');
}, 1400);
/* Open or close a line in place. Opening holds the stream (new lines would push the line away) and scrolls just enough
   for all of it to show; from the keyboard that scroll is instant and focus stays on the line. */
function toggleLogRow(row, kb){
  const id = +row.dataset.id, was = L.open;
  document.querySelector('.lx')?.remove(); document.querySelector('.lrow.open')?.classList.remove('open'); document.querySelector('.lrow[aria-expanded=true]')?.setAttribute('aria-expanded', 'false');
  L.open = was === id ? null : id;
  if (!L.open) return;
  const l = LOGS.find(x => x.id === id); if (!l){ L.open = null; return; }
  row.classList.add('open'); row.setAttribute('aria-expanded', 'true'); row.insertAdjacentHTML('afterend', lexpandHTML(l));
  if (!L.paused && LIVE.state === 'live') setLogPaused(true);   // offline nothing arrives, so nothing to hold
  scrollLogRow(row, kb);
}
function scrollLogRow(row, kb){
  const lx = row.nextElementSibling, st = document.getElementById('lstream'); if (!lx || !st) return;
  const rb = row.getBoundingClientRect(), xb = lx.getBoundingClientRect(), sb = st.getBoundingClientRect();
  const below = xb.bottom - (sb.bottom - 72), above = (sb.top + 40) - rb.top;   // 72 = room for the pill, 40 = sticky header
  const dy = above > 0 ? -above : below > 0 ? Math.min(below, rb.top - (sb.top + 40)) : 0;
  if (dy) st.scrollBy({top: dy, behavior: kb || reduced() ? 'auto' : 'smooth'});
}
/* "Show 50 lines around": the filters step aside for the 25 lines either side of this one, everything the agents sent
   around it, with the line still open. The chip (or Esc, or Back to live) returns to the filtered stream. */
function showAround(id, kb){
  L.around = id; L.open = id;
  if (!L.paused && LIVE.state === 'live') setLogPaused(true);
  refreshLogs(true);
  const row = document.querySelector(`.lrow[data-id="${id}"]`); if (!row) return;
  row.classList.add('open'); row.setAttribute('aria-expanded', 'true'); row.insertAdjacentHTML('afterend', lexpandHTML(LOGS.find(x => x.id === id)));
  const st = document.getElementById('lstream'); st.scrollTop += row.getBoundingClientRect().top - st.getBoundingClientRect().top - 40 - 3 * row.offsetHeight;
  if (kb){ row.tabIndex = 0; row.focus({preventScroll: true}); }
}
function leaveAround(){
  const id = L.around, had = !!document.activeElement?.closest('#lstream, .lfilters'); L.around = null; refreshLogs();
  const row = id && document.querySelector(`.lrow[data-id="${id}"]`); if (row) row.scrollIntoView({block: 'nearest'});
  if (had && row){ row.tabIndex = 0; row.focus({preventScroll: true}); } else if (had) document.getElementById('lq')?.focus({preventScroll: true});   // the rows were rebuilt: focus stays on the line it was about
}
document.addEventListener('click', e => {
  if (S.route !== 'logs') return;
  const rm = e.target.closest('[data-lrm]');
  if (rm){ e.stopPropagation(); S.lq = S.lq.split(/\s+/).filter(t => t && t !== rm.dataset.lrm).join(' '); const inp = document.getElementById('lq'); if (inp) inp.value = S.lq; L.around = null; refreshLogs(); syncHisto(); return; }
  if (e.target.closest('[data-lround]')){ e.stopPropagation(); leaveAround(); return; }
  const ar = e.target.closest('[data-around]');
  if (ar){ e.stopPropagation(); showAround(+ar.dataset.around, e.detail === 0); return; }
  const q = e.target.closest('[data-lq]');
  if (q){
    e.stopPropagation();
    const tok = q.dataset.lq; if (!S.lq.split(/\s+/).includes(tok)) S.lq = (S.lq.trim() + ' ' + tok).trim();
    const inp = document.getElementById('lq'); if (inp) inp.value = S.lq; L.around = null; refreshLogs(); syncHisto(); return;
  }
  const cp = e.target.closest('[data-copy]');
  if (cp){ const l = LOGS.find(x => x.id === +cp.dataset.copy); try { navigator.clipboard.writeText(lineText(l)); cp.textContent = 'Copied'; setTimeout(() => { cp.textContent = 'Copy line'; }, 1500); } catch (err) {} return; }
  if (L.srcOpen && !e.target.closest('.lsrc-wrap')) srcPop(false, false);   // a click elsewhere closes the sources panel
  const row = e.target.closest('.lrow');
  if (row) toggleLogRow(row, false);
}, true);
/* Enter or Space on a focused line opens it (and closes it again), the keyboard path of a click: instant, no smooth scroll. */
document.addEventListener('keydown', e => {
  if (S.route !== 'logs' || (e.key !== 'Enter' && e.key !== ' ') || !e.target.matches?.('#lrows > .lrow')) return;
  e.preventDefault(); toggleLogRow(e.target, true);
});
/* Search. Free text matches any column. host:, source: and level: narrow by field; while one is half typed it does
   nothing yet and the list below offers its values with how many lines each has. Arrow keys move through the
   offers, Enter or Tab takes one, Esc closes them. Nothing here animates: it follows typing. */
function activeFilters(){
  const out = [];
  for (const tok of S.lq.trim().split(/\s+/).filter(Boolean)){
    const m = tok.match(/^(host|level|source):(.+)$/i);
    if (m) out.push({tok, key: m[1].toLowerCase(), val: m[2]}); else if (!/^(host|level|source):$/i.test(tok)) out.push({tok, key: 'text', val: tok});
  }
  return out;
}
const matchHTML = n => `<b class="num">${n.toLocaleString('en')}</b> matching ${n === 1 ? 'line' : 'lines'}`;
function filtersHTML(r = logRows()){
  if (L.around){ const l = LOGS.find(x => x.id === L.around); return `<span class="lf-lbl">Context</span><span class="lf-chip" title="Lines around this one, filters set aside"><i>around</i><b class="mono">${l ? `${lineTime(l.t)} ${esc(logHost(l.host))}` : ''}</b><button class="btn" data-lround aria-label="Back to the filtered lines">${I.x}</button></span><span class="lf-end"><span class="lf-n">${r.count} lines, filters set aside</span></span>`; }
  const f = activeFilters(); if (!f.length) return '';
  return `<span class="lf-lbl">Filtered</span>${f.map(x => `<span class="lf-chip" title="${esc(x.tok)}"><i>${x.key === 'text' ? 'text' : x.key}</i><b class="mono">${esc(x.val)}</b><button class="btn" data-lrm="${esc(x.tok)}" aria-label="Remove ${esc(x.tok)}">${I.x}</button></span>`).join('')}<span class="lf-end"><span class="lf-n">${matchHTML(r.lines)}</span><button class="lf-clear btn" data-act="lqclear">Clear all</button></span>`;
}
function syncMatchCount(){   // the filter bar's count and the cap note follow the tail
  const n = document.querySelector('.lfilters:not([hidden]) .lf-n'), cap = document.querySelector('.lcap:not([hidden])');
  if ((!n && !cap) || L.around) return;
  let count = 0, lines = 0, shown = 0; logScan(logFilter(), l => { if (count++ < LOG_CAP) shown += l.n || 1; lines += l.n || 1; });
  if (n) n.innerHTML = matchHTML(lines); if (cap) cap.textContent = lcapHTML({count, lines, shown});
}
function refreshLogs(keepOpen){
  const rows = document.getElementById('lrows'); if (!rows) return;
  const r = logRows();
  stopGlide();
  rows.innerHTML = r.rows.map(lrowHTML).join('');
  const empty = document.querySelector('.lempty'); empty.hidden = !!r.rows.length; empty.innerHTML = lemptyText();
  const cap = document.querySelector('.lcap'); cap.hidden = r.count <= LOG_CAP; cap.textContent = lcapHTML(r);
  const bar = document.querySelector('.lfilters'); bar.innerHTML = filtersHTML(r); bar.hidden = !activeFilters().length && !L.around;
  document.querySelector('.search.lq')?.classList.toggle('has-q', !!S.lq.trim());
  if (!keepOpen) L.open = null;
  syncRove(rows.parentElement);
}
/* ── Sources panel: a small dialog under its button, one switch per source grouped by host, with each source's rate
   over the last hour. Opens from its trigger in 150ms (instant from the keyboard), Esc or a click outside closes it,
   arrows move between switches. Switches are agent config, so they wait for a connection like every server setting. ── */
function srcStats(){
  const since = logClock - 3600000, n = new Map(), last = new Map();
  for (const l of LOGS){ if (l.t < since) break; const k = srcKey(l.host, l.src); n.set(k, (n.get(k) || 0) + (l.n || 1)); if (!last.has(k)) last.set(k, l.t); }
  return {n, last};
}
function rateHTML(key, st){
  if (LOG_OFF.has(key)) return 'off';
  const n = st.n.get(key) || 0, last = st.last.get(key);
  if (!n) return 'none in 1 h';
  if (logClock - last > 300000) return `quiet since ${fmtT(dayT(last)).slice(0, 5)}`;
  const r = n / 60; return `${r >= 10 ? Math.round(r) : r >= .1 ? r.toFixed(1) : '<0.1'}/min`;
}
function srcBtnHTML(){
  const list = logSources(), all = list.length, on = list.filter(s => !LOG_OFF.has(s.key)).length;
  return `<button class="ghost btn lsrc-btn${on < all ? ' some-off' : ''}" data-act="lsrcpop" aria-haspopup="dialog" aria-expanded="${L.srcOpen}" aria-controls="lsrc-pop" title="${on < all ? `${all - on} of ${all} sources off` : 'Log sources the agents ship'}">${I.layers}Sources<b class="num">${on < all ? `${on}/${all}` : all}</b></button>`;
}
function srcPopHTML(){
  const st = srcStats(), list = logSources(), off = list.filter(s => LOG_OFF.has(s.key)).length, hosts = [...new Set(list.map(s => s.host))];
  return `<div class="lsrc-hd"><b>Log sources</b><span class="num">${list.length - off} of ${list.length} shipping</span><p>What each host's agent sends, with its rate over the last hour. Off stops that source shipping and hides the lines it already sent until it's back on.</p></div>
    <div class="lsrc-list">${list.length ? '' : '<p class="lsrc-none">No sources yet. Each host\'s agent lists what it ships here once it starts sending logs.</p>'}${hosts.map(h => `<div class="lsrc-g" role="group" aria-label="${esc(h)}"><span class="lsrc-h mono">${esc(h)}</span>${list.filter(s => s.host === h).map(s => { const [kind, name] = srcKind(s.src), on = !LOG_OFF.has(s.key); return `<button class="lsrc-r btn" role="switch" aria-checked="${on}" data-act="lsrc" data-arg="${esc(s.key)}" aria-label="${esc(name)} on ${esc(h)}, ${kind}"><span class="lsrc-k">${kind}</span><span class="lsrc-n mono" title="${esc(name)}">${esc(name)}</span><span class="lsrc-rt num">${rateHTML(s.key, st)}</span><span class="a-sw" aria-hidden="true"><i></i></span></button>`; }).join('')}</div>`).join('')}</div>
    ${off ? `<div class="lsrc-ft"><span>${off} off</span><button class="lsrc-all btn" data-act="lsrcall">Turn all on</button></div>` : ''}`;
}
function srcPop(open, refocus = true){
  L.srcOpen = open;
  const p = document.getElementById('lsrc-pop'), b = document.querySelector('.lsrc-btn'); if (!p) return;
  b?.setAttribute('aria-expanded', String(open));
  if (open){
    p.innerHTML = srcPopHTML(); p.hidden = false; syncReadOnly(p);
    if (lastInput === 'key') p.querySelector('.lsrc-r')?.focus();
    else if (!reduced() && !ROOT.classList.contains('still')) p.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
  } else {
    const had = p.contains(document.activeElement);
    p.hidden = true; p.innerHTML = '';
    if (had && refocus) b?.focus();
  }
}
function setLogSource(key, on){   // key null: every source back on
  if (key == null) LOG_OFF.clear(); else if (on) LOG_OFF.delete(key); else LOG_OFF.add(key);
  lsSet('hw-logsrc-off', JSON.stringify([...LOG_OFF]));
  const p = document.getElementById('lsrc-pop'), had = document.activeElement?.dataset?.arg;
  if (p && !p.hidden){
    const kb = lastInput === 'key' || reduced() || ROOT.classList.contains('still'), st = srcStats();
    p.querySelectorAll('.lsrc-r').forEach(r => { const k = r.dataset.arg, was = r.getAttribute('aria-checked') === 'true', now = !LOG_OFF.has(k); if (was !== now){ if (kb) r.classList.add('instant'); r.setAttribute('aria-checked', String(now)); if (kb){ void r.offsetWidth; r.classList.remove('instant'); } } r.querySelector('.lsrc-rt').textContent = rateHTML(k, st); });
    const list = logSources(), off = list.filter(s => LOG_OFF.has(s.key)).length, all = list.length;
    p.querySelector('.lsrc-hd .num').textContent = `${all - off} of ${all} shipping`;
    const ft = p.querySelector('.lsrc-ft');
    if (off && !ft) p.insertAdjacentHTML('beforeend', `<div class="lsrc-ft"><span>${off} off</span><button class="lsrc-all btn" data-act="lsrcall">Turn all on</button></div>`);
    else if (off) ft.firstElementChild.textContent = `${off} off`;
    else if (ft){ const f = ft.contains(document.activeElement); ft.remove(); if (f) p.querySelector('.lsrc-r')?.focus(); }
    if (had) p.querySelector(`.lsrc-r[data-arg="${CSS.escape(had)}"]`)?.focus({preventScroll: true});
  }
  const b = document.querySelector('.lsrc-btn'); if (b) b.outerHTML = srcBtnHTML();
  L.around = null; refreshLogs(); syncHisto();
}
document.addEventListener('keydown', e => {
  if (!L.srcOpen || S.route !== 'logs') return;
  const p = document.getElementById('lsrc-pop'); if (!p || p.hidden) return;
  if (e.key === 'Escape'){ e.preventDefault(); e.stopImmediatePropagation(); srcPop(false); document.querySelector('.lsrc-btn')?.focus(); return; }
  const items = [...p.querySelectorAll('.lsrc-r')], i = items.indexOf(document.activeElement);
  if (i < 0 || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
  e.preventDefault(); e.stopImmediatePropagation();
  items[e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : Math.max(0, Math.min(items.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))].focus();
}, true);
document.addEventListener('focusout', e => { if (L.srcOpen && e.target.closest?.('.lsrc-wrap')) setTimeout(() => { const w = document.querySelector('.lsrc-wrap'); if (L.srcOpen && w && document.activeElement !== document.body && !w.contains(document.activeElement)) srcPop(false, false); }, 0); });   // tabbing out closes it
const LOG_KEYS = [['host:', 'a host'], ['source:', 'a service or app'], ['level:', 'error, warn, info, debug']];
let SUG = [], SUGI = 0;
/* Suggestion counts come from the lines in the current window (range and zoom), whatever the query says. */
function suggest(){
  const box = document.getElementById('lsug'), inp = document.getElementById('lq'); if (!box || !inp) return;
  const before = inp.value.slice(0, inp.selectionStart ?? inp.value.length), last = (before.match(/(\S*)$/) || ['', ''])[1];
  const win = []; logScan({...logFilter(), host: [], level: [], source: [], text: []}, l => { win.push(l); });
  const count = pred => win.reduce((a, l) => a + (pred(l) ? 1 : 0), 0);
  const uniq = k => [...new Set(win.map(l => k === 'host' ? l.host : l.src))];
  const m = last.match(/^(host|source|level):(.*)$/i);
  if (m){
    const key = m[1].toLowerCase(), v = m[2].toLowerCase();
    const vals = key === 'level' ? [['error', 'ERR'], ['warn', 'WRN'], ['info', 'INF'], ['debug', 'DBG']].map(([w, c]) => ({tok: `level:${w}`, label: w, n: count(l => lvlOf(l) === c)}))
      : uniq(key).map(x => ({tok: `${key}:${x}`, label: x, n: count(l => (key === 'host' ? l.host : l.src) === x)}));
    const hit = vals.filter(x => x.label.toLowerCase().includes(v));
    if (key !== 'level') hit.sort((a, b) => (b.label.toLowerCase().startsWith(v)) - (a.label.toLowerCase().startsWith(v)) || b.n - a.n);   // levels keep severity order
    SUG = hit.slice(0, 8).map(x => ({...x, key}));
  } else if (last){
    const v = last.toLowerCase();
    SUG = [
      ...LOG_KEYS.filter(([k]) => k.startsWith(v)).map(([k, d]) => ({tok: k, label: k, hint: d, key: 'key', open: true})),
      ...uniq('host').filter(x => x.toLowerCase().includes(v)).map(x => ({tok: `host:${x}`, label: x, key: 'host', n: count(l => l.host === x)})),
      ...uniq('src').filter(x => x.toLowerCase().includes(v)).map(x => ({tok: `source:${x}`, label: x, key: 'source', n: count(l => l.src === x)})),
    ].slice(0, 8);
  } else SUG = document.activeElement === inp ? LOG_KEYS.map(([k, d]) => ({tok: k, label: k, hint: d, key: 'key', open: true})) : [];
  SUGI = 0;
  box.hidden = !SUG.length || document.activeElement !== inp;
  box.innerHTML = SUG.map((x, i) => `<button class="lsug-i btn" id="lsug-${i}" tabindex="-1" role="option" data-sug="${i}" aria-selected="${i === SUGI}">${x.key === 'key' ? `<b class="mono">${x.label}</b><span>${x.hint}</span>` : `<i>${x.key}</i><b class="mono">${esc(x.label)}</b><span class="num">${x.n.toLocaleString('en')}</span>`}</button>`).join('') + (m || !last ? '' : `<div class="lsug-foot">Enter searches “${esc(last)}” in every column</div>`);
  syncSugAria();
}
/* The input is a combobox: screen readers hear the highlighted offer through aria-activedescendant (4.5). */
function syncSugAria(){
  const box = document.getElementById('lsug'), inp = document.getElementById('lq'); if (!box || !inp) return;
  const open = !box.hidden && SUG.length > 0;
  inp.setAttribute('aria-expanded', String(open));
  open ? inp.setAttribute('aria-activedescendant', 'lsug-' + SUGI) : inp.removeAttribute('aria-activedescendant');
}
function takeSug(i){
  const x = SUG[i], inp = document.getElementById('lq'); if (!x || !inp) return;
  const pos = inp.selectionStart ?? inp.value.length, before = inp.value.slice(0, pos).replace(/\S*$/, ''), after = inp.value.slice(pos).replace(/^\S*/, '');
  inp.value = (before + x.tok + (x.open ? '' : ' ') + after.trimStart()).replace(/\s{2,}/g, ' ');
  const caret = (before + x.tok + (x.open ? '' : ' ')).length; inp.setSelectionRange(caret, caret);
  S.lq = inp.value; L.around = null; refreshLogs(); syncHisto(); suggest();
}
document.addEventListener('input', e => {
  if (e.target.id !== 'lq') return;
  S.lq = e.target.value; L.around = null; refreshLogs(); syncHisto(); suggest();
});
document.addEventListener('focusin', e => { if (e.target.id === 'lq') suggest(); });
document.addEventListener('focusout', e => { if (e.target.id === 'lq') setTimeout(() => { const b = document.getElementById('lsug'); if (b && !b.contains(document.activeElement)){ b.hidden = true; syncSugAria(); } }, 0); });
document.addEventListener('keydown', e => {
  if (e.target.id !== 'lq') return;
  const box = document.getElementById('lsug'), open = box && !box.hidden && SUG.length;
  if (open && (e.key === 'ArrowDown' || e.key === 'ArrowUp')){ e.preventDefault(); SUGI = (SUGI + (e.key === 'ArrowDown' ? 1 : -1) + SUG.length) % SUG.length; box.querySelectorAll('.lsug-i').forEach((b, i) => b.setAttribute('aria-selected', String(i === SUGI))); syncSugAria(); return; }
  const last = (e.target.value.slice(0, e.target.selectionStart ?? e.target.value.length).match(/(\S*)$/) || ['', ''])[1];
  // Tab always takes the offer. Enter takes it while a field is being filled (host:api…); after plain words it just
  // closes the list, because plain words already search every column.
  if (open && (e.key === 'Tab' || (e.key === 'Enter' && (/^(host|source|level):/i.test(last) || !last)))){ e.preventDefault(); takeSug(SUGI); return; }
  if (e.key === 'Escape' && open){ e.stopPropagation(); box.hidden = true; syncSugAria(); }
  if (e.key === 'Enter' && box){ box.hidden = true; syncSugAria(); }
}, true);
document.addEventListener('mousedown', e => { const b = e.target.closest('[data-sug]'); if (b){ e.preventDefault(); takeSug(+b.dataset.sug); } });

function renderSettings(){
  const mode = ROOT.dataset.mode || 'system', cur = ROOT.dataset.scheme;
  const mini = (pal) => `<span class="mini-ui" style="--b:${pal[0]};--s:${pal[1]};--p:${pal[2]};--t:${pal[3]};--a:${pal[7]};--w:${pal[9]};--c:${pal[11]}"><i class="m-side"></i><i class="m-pill"></i><i class="m-card"></i><i class="m-line"></i><i class="m-w"></i><i class="m-c"></i><i class="m-k"></i></span>`;
  const schemes = Object.entries(SCHEMES).map(([k, sc]) => `<button class="scheme btn" data-act="setscheme" data-arg="${k}" aria-pressed="${cur === k}"><span class="sw-pair">${mini(sc.light)}${mini(sc.dark)}</span><span class="nm">${sc.name}<small>${sc.l} · ${sc.d}</small></span></button>`).join('');
  const hints = HINTS.map(([n, d], i) => `<button class="hintopt btn" data-act="sethint" data-arg="${i + 1}" aria-pressed="${HINT === i + 1}"><span class="radio"></span><span class="tx"><b>${n}</b><span>${d}</span></span>
    <span class="hint-prev"><span class="cap">On a host</span>${overviewBtn(i + 1, 'active', 'db-primary', {interactive: false})}<span class="cap">Elsewhere</span>${overviewBtn(i + 1, 'idle', 'db-primary', {interactive: false})}</span></button>`).join('');
  return `<div class="settings"><div class="set-wrap">
    <header class="set-head"><div><h1>Settings</h1><p>Preferences are saved in this browser.</p></div><button class="ghost btn" data-act="tune">${I.sliders}${tuneOpen() ? 'Customize is open' : 'Customize on any page'}<span class="kbd">,</span></button></header>
    <section class="set-sec"><h2>Appearance</h2>
      <div class="set-row"><div class="set-lbl"><b>Mode</b><span>System follows your OS and switches when it does.</span></div>
        <div class="seg" role="group" aria-label="Mode">${[['system','System'],['light','Light'],['dark','Dark']].map(([k, l]) => `<button class="btn" data-act="setmode" data-arg="${k}" aria-pressed="${mode === k}">${l}</button>`).join('')}</div></div>
      <div class="set-row col"><div class="set-lbl"><b>Colorway</b><span>Each colorway has its own light and dark variant. Light uses deeper accents for contrast, dark uses softer ones.</span></div>
        <div class="schemes">${schemes}</div></div>
      <div class="set-row col"><div class="set-lbl"><b>Logo</b><span>The colour of the mark in the sidebar and the favicon. Accent tile fills the tile with the colorway’s accent; Colorway keeps a panel tile and puts the accent in the mark.</span></div>
        ${logoPicker()}</div>
    </section>
    <section class="set-sec"><h2>Navigation</h2>
      <div class="set-row col"><div class="set-lbl"><b>Open host indicator</b><span>How the Overview button shows that a host is open, on every page until you close it. A collapsed sidebar always shows the host as a tile under Overview.</span></div>
        <div class="hints">${hints}</div></div>
    </section>
  </div></div>`;
}

/* Data morph. When a chart redraws with other data (another host, another range, another incident, another scope),
   its lines, fills and the fleet bar travel from the old values to the new ones instead of jumping. Everything moves
   together on one curve and one duration, so the page reads as one change; nothing is staggered, because switching
   hosts is something people do dozens of times a day. Accents that only make sense once the line has landed (the
   breach zone, the threshold) fade in as it lands. Keyboard switching and reduced motion get the plain swap. */
const MORPH_MS = 260, MORPH_EASE = 'cubic-bezier(0.77, 0, 0.175, 1)';
let lastInput = 'pointer';
addEventListener('pointerdown', () => { lastInput = 'pointer'; pendingFocus = null; }, true);
addEventListener('keydown', () => { lastInput = 'key'; pendingFocus = null; }, true);
const ptsOf = d => { const n = (String(d).match(/-?\d*\.?\d+(?:e-?\d+)?/gi) || []).map(Number), out = []; for (let i = 0; i + 1 < n.length; i += 2) out.push([n[i], n[i + 1]]); return out; };
const resample = (p, m) => p.length === m ? p : Array.from({length: m}, (_, i) => { const t = i * (p.length - 1) / (m - 1), a = Math.floor(t), b = Math.min(p.length - 1, a + 1), f = t - a; return [p[a][0] + (p[b][0] - p[a][0]) * f, p[a][1] + (p[b][1] - p[a][1]) * f]; });
const dOf = (p, closed) => p.map((q, i) => (i ? 'L' : 'M') + q[0].toFixed(1) + ',' + q[1].toFixed(1)).join('') + (closed ? 'Z' : '');
function snapMorph(root){
  const m = new Map();
  root.querySelectorAll('[data-m]').forEach(el => { const cs = getComputedStyle(el); m.set(el.dataset.m, el.tagName === 'path' ? cs.d : cs.flexGrow); });
  return m;
}
function playMorph(prev, root){
  if (!prev.size || lastInput === 'key' || reduced() || ROOT.classList.contains('still')) return;
  let moved = false;
  root.querySelectorAll('path[data-m]').forEach(el => {
    const was = prev.get(el.dataset.m); if (!was || was === 'none' || /M.*M/.test(was) || /M.*M/.test(el.getAttribute('d'))) return;   // a line with a gap is not morphed point by point
    const area = el.dataset.m.endsWith('area'), now = ptsOf(el.getAttribute('d')), tail = area ? now.slice(-2) : [];
    const a0 = ptsOf(was), a = area ? a0.slice(0, -2) : a0, b = area ? now.slice(0, -2) : now;
    if (a.length < 2 || b.length < 2) return;
    const from = dOf([...resample(a, b.length), ...tail], area), to = dOf([...b, ...tail], area);
    if (from === to) return;
    moved = true;
    el.animate([{d: `path("${from}")`}, {d: `path("${to}")`}], {duration: MORPH_MS, easing: MORPH_EASE});
  });
  const hadBar = [...prev.keys()].some(k => k.startsWith('seg-'));  // only morph the bar it replaces, never on arrival
  if (hadBar) root.querySelectorAll('.segbar i[data-m]').forEach(el => {
    const from = +(prev.get(el.dataset.m) || 0), to = +getComputedStyle(el).flexGrow; if (from === to) return;
    el.animate([{flexGrow: from}, {flexGrow: to}], {duration: MORPH_MS, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
  });
  if (moved) root.querySelectorAll('[data-m-fade]').forEach(el => el.animate([{opacity: 0}, {opacity: getComputedStyle(el).opacity}], {duration: 160, delay: MORPH_MS * 0.6, easing: 'ease-out', fill: 'backwards'}));
}

/* Entrance. The first time a host detail or the Incidents page opens, the data draws itself in from the left, the
   way time runs on the x-axis. One wipe per chart, all charts on the same beat (no stagger): the host's main chart and
   its four sparklines start together, 80ms into the pane's slide. On Incidents the fleet bar and the story chart wipe
   together; the breach zone and threshold fade in only as the line reaches them, so the drop lands with its context.
   Text, numbers and lists never move. Opening by keyboard, reduced motion and still renders skip it. */
const WIPE = [{clipPath: 'inset(-4px 100% -4px -4px)'}, {clipPath: 'inset(-4px -4px -4px -4px)'}];
const DRAW_EASE = 'cubic-bezier(0.33, 1, 0.68, 1)';
function playEntrance(root){
  if (!(enterSplit || enterInc || enterUp || enterLogs || enterAl) || lastInput === 'key' || reduced() || ROOT.classList.contains('still')) return;
  const wipe = (el, delay, duration) => el && el.animate(WIPE, {delay, duration, easing: DRAW_EASE, fill: 'backwards'});
  if (enterSplit){
    wipe(root.querySelector('.chart-card .draw'), 80, 420);
    root.querySelectorAll('.cards .card > svg').forEach(el => wipe(el, 80, 420));
    root.querySelectorAll('.chart-card [data-m-fade]').forEach(el => el.animate([{opacity: 0}, {opacity: getComputedStyle(el).opacity}], {delay: 420, duration: 180, easing: 'ease-out', fill: 'backwards'}));   // the outage lands as the line reaches it
  }
  if (enterInc){
    wipe(root.querySelector('.segbar .segs'), 0, 420);  // the groove stays, the fill runs along it
    wipe(root.querySelector('.story .chart .draw'), 0, 480);
    root.querySelectorAll('.story [data-m-fade]').forEach(el => el.animate([{opacity: 0}, {opacity: getComputedStyle(el).opacity}], {delay: 360, duration: 180, easing: 'ease-out', fill: 'backwards'}));
  }
  if (enterLogs) wipe(root.querySelector('.lhist .draw'), 0, 480);
  if (enterAl){
    /* Alert rules: the 7-day ticks run in down the list with the same shrinking wave as Uptime's bars, and the
       backtest draws once; its firing zones and threshold lines fade in as the line reaches them. */
    let t = 0, step = 28;
    root.querySelectorAll('.arow .a7').forEach(el => { wipe(el, t, 420); t += step; step = Math.max(0, Math.round(step * 0.72)); });
    wipe(root.querySelector('.adet .draw'), 0, 480);
    root.querySelectorAll('.adet [data-m-fade]').forEach(el => el.animate([{opacity: 0}, {opacity: getComputedStyle(el).opacity}], {delay: 380, duration: 180, easing: 'ease-out', fill: 'backwards'}));
  }   // the only motion on Logs: the volume chart draws in once
  if (enterUp){
    /* Uptime: the period bars run in as a wave down the list, each row's sparkline riding with its bar. Gaps shrink
       (0, 28, 48, 62, 72, 79, 84, 87, 89, 90) and stop at 90ms, so a long list never waits on its last row (M7).
       The probe chart on the right draws with the first row; its outage zones land as the line reaches them. */
    let t = 0, step = 28;
    root.querySelectorAll('.urow').forEach(r => {
      r.querySelectorAll('.b90 svg, .u-sp').forEach(el => wipe(el, t, 420));
      t += step; step = Math.floor(step * 0.72);
    });
    wipe(root.querySelector('.udet .draw'), 0, 480);
    root.querySelectorAll('.udet [data-m-fade]').forEach(el => el.animate([{opacity: 0}, {opacity: getComputedStyle(el).opacity}], {delay: 380, duration: 180, easing: 'ease-out', fill: 'backwards'}));
  }
}

/* Segmented-control pills. render() replaces the controls, so before it does, snapPills() notes where each pill
   sits (mid-flight too); afterwards placePills() starts the new pill there and lets it travel to the pressed option,
   and the two labels trade colour on the same beat. Only the control you just pressed moves: a pill that changes
   because something else re-rendered (another rule's urgency) just appears. Keyboard, reduced motion and still
   renders snap. A ResizeObserver re-places pills when a control changes size (counts, fonts, a panel opening). */
const PILL_ON = ':scope > [aria-pressed=true], :scope > [aria-selected=true]';
let pillAct = null;
addEventListener('pointerdown', e => { const b = e.target.closest?.('.has-pill > [data-act]'); pillAct = b ? b.dataset.act : null; }, true);
const pillKey = g => { const b = g.querySelector(':scope > [data-act]'); return b ? b.dataset.act + (g.closest('.tune') ? '|t' : '|v') : null; };
const pillSize = new WeakMap();
const boxOf = g => Math.round(g.offsetWidth) + 'x' + Math.round(g.offsetHeight);
const pillRO = new ResizeObserver(es => es.forEach(e => {
  const g = e.target, w = boxOf(g);
  if (pillSize.get(g) === w) return; pillSize.set(g, w); placePill(g);
}));
const PILL_SEL = '[aria-pressed=true],[aria-selected=true]';
const pillStill = () => lastInput === 'key' || reduced() || ROOT.classList.contains('still');
document.fonts?.ready.then(() => document.querySelectorAll('.has-pill').forEach(g => placePill(g)));  // labels change width when the font lands
function snapPills(){
  const m = new Map();
  document.querySelectorAll('.has-pill').forEach(g => {
    const k = pillKey(g), p = g.querySelector(':scope > .pill'); if (!k || !p) return;
    const gr = g.getBoundingClientRect(), r = p.getBoundingClientRect(), btns = [...g.querySelectorAll(':scope > button')];
    m.set(k, {x: r.left - gr.left - g.clientLeft, y: r.top - gr.top - g.clientTop, w: r.width, h: r.height, i: btns.findIndex(b => b.matches(PILL_SEL)), c: btns.map(b => getComputedStyle(b).color)});
  });
  return m;
}
function setPill(p, x, y, w, h){ p.style.transform = `translate(${x}px,${y}px)`; p.style.width = w + 'px'; p.style.height = h + 'px'; }
/* how: 'snap' (default) jumps; 'live' lets the CSS transition carry an in-place change; {x,y,w,h} starts from there. */
function placePill(g, how = 'snap'){
  const p = g.querySelector(':scope > .pill'), b = g.querySelector(PILL_ON); if (!p) return;
  if (!b || !b.offsetWidth){ p.style.opacity = '0'; return; }
  p.style.opacity = '';
  if (how === 'snap' || typeof how === 'object'){ p.classList.add('snap'); if (typeof how === 'object') setPill(p, how.x, how.y, how.w, how.h); void p.offsetWidth; }
  if (typeof how === 'object') p.classList.remove('snap');
  setPill(p, b.offsetLeft, b.offsetTop, b.offsetWidth, b.offsetHeight);
  if (how === 'snap'){ void p.offsetWidth; p.classList.remove('snap'); }
}
function placePills(root, prev){
  if (!root) return;
  const still = pillStill();
  root.querySelectorAll('.seg, .tabs').forEach(g => {
    if (!g.querySelector(':scope > button[data-act]')) return;
    if (g.querySelector(':scope > .pill')){ placePill(g, still ? 'snap' : 'live'); return; }
    const p = document.createElement('i'); p.className = 'pill'; p.setAttribute('aria-hidden', 'true'); g.prepend(p); g.classList.add('has-pill', 'pill-init'); void g.offsetWidth; g.classList.remove('pill-init');
    pillSize.set(g, boxOf(g)); pillRO.observe(g);
    const k = pillKey(g), was = prev && prev.get(k), btns = [...g.querySelectorAll(':scope > button')], now = btns.findIndex(b => b.matches(PILL_SEL));
    if (!was || still || was.i < 0 || now < 0 || was.i === now || k.split('|')[0] !== pillAct){ placePill(g); return; }
    placePill(g, was);
    [now, was.i].forEach(j => { const el = btns[j], c = was.c[j], to = el && getComputedStyle(el).color; if (c && to && c !== to) el.animate([{color: c}, {color: to}], {duration: 220, easing: 'ease'}); });
  });
}
