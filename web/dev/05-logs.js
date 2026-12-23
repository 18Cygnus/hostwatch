const LOG_GEN = [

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
const LOG_T0 = (14 * 3600 + 9 * 60 + 31) * 1000;
function pickGen(t){
  const outage = t > LOG_T0 - 7.5 * 60000;
  const pool = LOG_GEN.filter(g => outage || g[3] !== 'ERR');
  let w = pool.reduce((a, g) => a + g[0], 0) * LR();
  for (const g of pool){ w -= g[0]; if (w <= 0) return g; }
  return pool[0];
}
function mkLine(t, g){ return {id: ++LOG_ID, t, host: g[1], src: g[2], lvl: g[3], msg: g[4](), n: 1}; }
function buildLogs(){
  const out = [];
  const story = [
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

  const folded = [];
  for (const l of out){
    const prev = folded[folded.length - 1];
    if (prev && prev.host === l.host && prev.msg === l.msg && prev.t - l.t < 60000) prev.n += l.n; else folded.push(l);
  }
  return folded;
}
if (DEMO){ LOGS.push(...buildLogs()); logClock = LOG_T0; if (!DEV_DS) LOG_SOURCES.push(...[['api-prod-01', 'api'], ['api-prod-01', 'systemd'], ['api-prod-02', 'api'], ['api-prod-02', 'systemd'], ['db-primary', 'postgres'], ['db-primary', 'systemd'], ['db-replica', 'postgres'], ['worker-queue', 'bullmq'], ['worker-queue', 'systemd'], ['redis-cache', 'redis'], ['edge-sg-01', 'caddy'], ['edge-sg-02', 'caddy'], ['ci-runner', 'docker'], ['ci-runner', 'systemd'], ['monitoring', 'prometheus'], ['staging', 'nginx'], ['staging', 'systemd'], ['backup-nas', 'restic']]); }

(function applyLogDataset(){
  if (!DEMO || !DEV_DS) return;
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
function buildHistory(){
  const keep = LR; LR = rng('logs-week');
  const out = [], top = LOG_T0 - 3600000, bottom = LOG_T0 - LOG_KEEP;
  const at = (d, h, m) => d * LOG_DAY + (h * 60 + m) * 60000;
  const ev = (t, host, src, lvl, msg) => { if (t < top && t >= bottom) out.push({id: ++LOG_ID, t, host, src, lvl, msg, n: 1}); };
  const hr = t => dayT(t) / 3600000, weekend = t => dateOf(t).getUTCDay() % 6 === 0;
  const load = t => { const h = hr(t); return (h < 6 ? .35 : h < 8 ? .6 : h < 12 ? 1 : h < 14 ? 1.1 : h < 18 ? 1 : h < 22 ? 1.2 : .6) * (weekend(t) ? .8 : 1); };
  const office = t => !weekend(t) && hr(t) >= 9 && hr(t) < 19 ? 2.5 : 0, flat = () => 1, never = () => 0;
  const busy = t => load(t) > 1.1 ? .25 : 0;
  const R = 3.2 / 44;
  const gen = [
    ...LOG_GEN.filter(g => g[3] !== 'ERR').map(g => [...g, g[3] === 'WRN' ? busy : g[2] === 'docker' ? office : g[2] === 'restic' ? never : /prometheus|nginx|postgres/.test(g[2]) ? flat : load]),
    [3, 'edge-sg-02', 'caddy', 'INF', () => `GET / 200 ${8 + LR() * 20 | 0}ms upstream=api-prod-0${LR() > .5 ? 1 : 2}`, load],
    [.4, 'db-primary', 'postgres', 'INF', () => `automatic vacuum of table "shop.public.orders": index scans: 1, pages: ${LR() * 900 | 0} removed`, flat],
  ];
  for (let m = top - 60000; m >= bottom; m -= 60000)
    for (const g of gen){ let n = Math.floor(g[0] * R * g[5](m) + LR()); while (n-- > 0) out.push(mkLine(m + LR() * 60000, g)); }
  for (let d = -6; d <= 0; d++){
    const s = at(d, 2, 0) + LR() * 20000;
    ev(s, 'backup-nas', 'restic', 'INF', 'backup started: 6 hosts, repository /mnt/tank/restic');
    ['api-prod-01', 'api-prod-02', 'db-primary', 'redis-cache', 'monitoring', 'staging'].forEach((h, i) => ev(s + 60000 + i * 100000 + LR() * 30000, 'backup-nas', 'restic', 'INF', `snapshot ${rid()} saved for ${h}, ${20 + LR() * 900 | 0} MiB added`));
    ev(s + 700000, 'backup-nas', 'restic', 'INF', `forget: removed ${1 + LR() * 3 | 0} snapshots (keep-daily 7, keep-weekly 4)`);
    ev(s + 720000, 'backup-nas', 'restic', 'INF', `backup finished in ${11 + LR() * 3 | 0}m${10 + LR() * 49 | 0}s`);
  }
  ['api-prod-01', 'api-prod-02', 'worker-queue', 'ci-runner', 'staging'].forEach((h, i) => {
    const k = h === 'ci-runner' ? '6.1.0-28-amd64' : '6.8.0-51-generic'; let s = at(-6, 3, 2 + i * 7) + LR() * 30000;
    ev(s, h, 'systemd', 'INF', 'Starting apt-daily-upgrade.service - Daily apt upgrade and clean activities...');
    ev(s += 40000, h, 'systemd', 'INF', `unattended-upgrades: Packages that will be upgraded: libssl3 openssl linux-image-${k}`);
    ev(s += 95000 + LR() * 40000, h, 'systemd', 'INF', 'Finished apt-daily-upgrade.service - Daily apt upgrade and clean activities.');
    ev(s + 2000, h, 'systemd', 'WRN', `*** System restart required *** (linux-image-${k})`);
  });
  const reboot = (h, s, k) => {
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
ensureHistory = () => {
  if (logHistory || DEV_DS || !DEMO) return;
  logHistory = true;
  for (const l of buildHistory()) LOGS.push(l);
};
setInterval(() => {
  if (S.route !== 'logs' || LIVE.state !== 'live' || ROOT.classList.contains('still') || document.hidden || !DEMO || DEV_DS === 'empty') return;
  logClock += 900 + LR() * 2600;
  const l = mkLine(logClock, pickGen(logClock));
  if (LOG_OFF.has(srcKey(l.host, l.src))) return;
  if (L.paused){ L.buffer.unshift(l); const n = document.getElementById('lpending-t'); if (n) setHTML(n, pendingHTML(L.buffer.length)); return; }
  if (L.around){ L.buffer.unshift(l); return; }
  const {line, fold, shows} = logIngest(l), rows = document.getElementById('lrows');
  if (LH && l.t >= LH.ax.end) syncHisto();
  else if (LH && logMatch(l, logFilter(true))){
    const k = lvlOf(l); LH.bins[Math.floor((l.t - LH.ax.from) / LH.ax.bin)][k === 'ERR' ? 'err' : k === 'WRN' ? 'wrn' : 'inf']++;
    const g = document.querySelector('.lhist .draw'), top = document.querySelector('.lhist-top');
    if (g && !L.drag){ setHTML(g, histPaths(LH.bins)); setHTML(top, histTopHTML(LH.ax, LH.bins)); } else syncHisto();
  }
  if (!rows || !shows) return;
  syncMatchCount();
  if (fold){
    const row = rows.querySelector(`.lrow[data-id="${line.id}"]`);
    if (row){ row.querySelector('.l-t').textContent = lineTime(line.t); setHTML(row.querySelector('.l-m'), [msgHTML(line), burstHTML(line.n)]); }
    return;
  }
  addHTML(rows, 'afterbegin', lrowHTML(line, 'cv-on '));
  glideIn(rows.parentElement, rows.firstElementChild.getBoundingClientRect().height);
  if (rows.children.length > LOG_CAP){ const last = rows.lastElementChild; if (+last.dataset.id !== L.open) last.remove(); }
  document.querySelector('.lempty')?.setAttribute('hidden', '');
}, 1400);
