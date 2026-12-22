/* ───────── Host detail (Fleet, inside Overview) ───────── */
/* Host history per range, sampled back from "now" (app clock): 1h every minute, 24h every 15 minutes, 7d every 2 hours.
   It is a function of time, not of the sample index, so the same host shows the same past in every range: a coarse
   range keeps only the slow wiggles, the way averaged samples would. The shape follows what the host is doing now:
   a daily rhythm (quietest 03:00, busiest mid-afternoon WIB), a nightly 03:00 snapshot, the current value as the last
   sample, a CPU alert's onset where its text says it began, a reboot where the uptime says, nothing before the agent
   was added, and nothing after a down host's last report (13:55:02, the time the rest of the demo uses). */
const DAY = 86400e3, HB_LOST = (13 * 3600 + 55 * 60 + 2) * 1000, TODAY_DOW = 6;   // the demo's today is a Saturday (backups next Sun 01:00)
const RANGES = {'1h': {span: 3600e3, n: 61, tick: 15 * 60e3, title: 'last hour'}, '24h': {span: DAY, n: 97, tick: 4 * 3600e3, title: 'last 24 hours'}, '7d': {span: 7 * DAY, n: 85, tick: DAY, title: 'last 7 days'}};
const DOW = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const clockOf = t => ((t % DAY) + DAY) % DAY;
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
function hostHistory(h, range, at){
  /* "now" is the latest whole sample, so a re-render between samples draws the same chart (no stray morph). */
  const R = RANGES[range], step = R.span / (R.n - 1), now = Math.floor(at / step) * step, t0 = now - R.span, clamp = v => Math.max(1, Math.min(99, v));
  const cpuNow = fin(h.cpu) ? h.cpu : 30, memNow = fin(h.mem) ? h.mem : 40;   // a down host has no current value: a typical level up to its last report
  const lost = h.status === 'crit' ? HB_LOST : Infinity, born = h.added ?? -Infinity, boot = now - upMs(h.uptime);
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
  const gap = (vals) => vals.map((v, i) => ts[i] > lost || ts[i] < born ? null : v);
  const cpu = gap(fix(ts.map(cpuAt), cpuNow)), mem = gap(fix(ts.map(memAt), memNow));
  if (h.status !== 'crit'){ cpu[R.n - 1] = cpuNow; mem[R.n - 1] = memNow; }
  /* Ticks on round times; the ones too close to an edge or to "now" are dropped so labels never collide. Midnight on
     the 24h axis says the day instead of 00:00. */
  const ticks = [];
  for (let t = Math.ceil(t0 / R.tick) * R.tick; t < now; t += R.tick){
    const x = (t - t0) / R.span; if (x < .04 || x > .9) continue;
    const day = DOW[(((TODAY_DOW + Math.floor(t / DAY)) % 7) + 7) % 7];
    ticks.push([x, range === '7d' || clockOf(t) === 0 ? day : fmtT(clockOf(t)).slice(0, 5)]);
  }
  return {cpu, mem, ticks, lostX: lost < now ? Math.max(0, (lost - t0) / R.span) : null};
}
function renderHost(){
  const h = byId(S.host);
  const list = HOSTS.filter(inScope);
  const groups = groupsOf(list);
  const listHtml = groups.map((g, gi) => `<div class="grp" data-group><span>${esc(g)}</span>${gi === 0 ? '<span>CPU</span>' : ''}</div>` + list.filter(x => x.group === g).map(x => `
    <button class="host btn" data-act="host" data-arg="${esc(x.id)}" data-name="${esc(`${x.id} ${x.role} ${x.region} ${x.ip}`)}" ${x.id === S.host ? 'aria-current="true"' : ''}>${sicon(x.status)}
      <span style="min-width:0"><div class="name">${esc(x.id)}</div><div class="meta">${esc(x.role)} · ${esc(x.region.split(' · ')[0])}</div></span>
      <span class="mini">${x.cpu == null ? '<span class="offline">Offline</span>' : `<span class="mono" data-live="hl-${esc(x.id)}">${fPct(x.cpu)}</span><span class="bar"><i class="${x.cpu >= 85 ? 'warn' : ''}" style="width:${fin(x.cpu) ? x.cpu : 0}%"></i></span>`}</span></button>`).join('')).join('');
  const down = h.status === 'crit';
  const {cpu: cpuS, mem: memS, ticks, lostX} = hostHistory(h, S.range, appNow());
  const cpuC = 'var(--cpu-c)';   // amber only while CPU is over the line now; ticks flip .cpu-hot on the pane (N5)
  const card = (lbl, val, unit, hint, s, color, warn, liveKey = '') => `<div class="card"><div class="lbl">${lbl}</div><div class="val mono ${warn ? 'warn' : ''}"><span class="dr" ${liveKey ? `data-live="${liveKey}"` : ''}>${val}</span>${unit === '%' && val !== '—' ? '<span class="u-pct">%</span>' : unit && val !== '—' ? `<small>${unit}</small>` : ''}</div><div class="hint ${warn ? 'warn' : ''}">${hint}</div>${spark(s, color, {key: 'spark-' + lbl})}</div>`;
  const inc = INC.find(i => i.host === h.id && i.status !== 'resolved');
  const hostChecks = CHECKS.filter(c => c.host === h.id);
  const procs = PROCS[h.role.replace(' · replica','')] || DEFAULT_PROCS;
  const events = EVENTS[h.id] || DEFAULT_EVENTS;
  const W = 800, H = 140;
  return `<div class="split ${enterSplit ? 'enter' : ''}">
    <div class="hlist">
      <label class="search">${I.search}<input id="hq" type="search" placeholder="Search hosts, IPs, roles" value="${esc(S.q)}" autocomplete="off" aria-label="Search hosts"></label>
      ${listHtml}
      <div class="listhint"><span class="kbd">↑</span><span class="kbd">↓</span> to switch</div>
    </div>
    <div class="detail${h.cpu >= 85 ? ' cpu-hot' : ''}">
      <div class="dhead">
        <div class="title"><h1>${hostHTML(h.id)}</h1>${h.alert ? `<span class="alert ${h.status}">${ICON[h.status]}${esc(h.alert)}</span>` : `<span class="alert">All checks passing</span>`}</div>
          <div class="sub-clip"><div class="sub"><span class="mono">${esc(h.ip)}</span><span>${esc(h.role)}</span><span>${esc(h.os)}</span><span>${esc(h.region)}</span><span>${h.cores} vCPU · ${h.ram} GB</span><span>up ${esc(h.uptime)}</span></div></div>
        <div class="actions"><div class="seg" role="group" aria-label="Time range">${['1h','24h','7d'].map(r => `<button class="btn" data-act="range" data-arg="${r}" aria-pressed="${S.range === r}">${r}</button>`).join('')}</div>
          <button class="ghost primary btn" data-act="ssh" data-arg="${esc(h.id)}">${I.term}SSH</button>
          <span class="confirm-wrap"><button class="ghost btn" data-act="restartpop" data-arg="${esc(h.id)}" aria-expanded="false">${I.restart}Restart</button><div class="confirm-pop" id="restart-pop" hidden><p>Restart <b class="mono">${esc(h.id)}</b>? Active connections on this server will drop briefly.</p><div class="cp-b"><button class="ghost btn" data-act="restartcancel">Cancel</button><button class="ghost danger btn" data-act="restartgo" data-arg="${esc(h.id)}">Restart now</button></div></div></span></div>
      </div>
      ${down ? `<div class="m-err" style="margin-bottom:14px"><b>Host unreachable</b> · Agent stopped reporting at 13:55:02 WIB. Showing last known configuration while external probes verify availability.</div>` : ''}
      ${inc ? `<button class="inc-link ${inc.sev} btn" data-act="toinc" data-arg="${esc(inc.id)}">${ICON[inc.sev]}${inc.status === 'ack' ? 'Acknowledged incident' : 'Open incident'}: ${esc(inc.title)}<span class="go"><span class="go-l">Open in Incidents</span>${I.arrow}</span></button>` : ''}
      <div class="cards">
        ${card('CPU', fNum(h.cpu), h.cpu == null ? '' : '%', h.load == null ? 'No data' : `load <span class="dr" data-live="hd-load">${fNum(h.load, 2)}</span> on ${h.cores} cores`, cpuS, cpuC, h.cpu >= 85, 'hd-cpu')}
        ${card('Memory', fNum(h.mem), h.mem == null ? '' : '%', h.mem == null ? 'No data' : `<span class="dr" data-live="hd-memgb">${memGB(h)}</span> of ${h.ram} GB used`, memS, 'var(--c-mem)', h.mem >= 90, 'hd-mem')}
        ${card('Disk', h.disk == null ? '—' : Math.round(h.disk), h.disk == null ? '' : '%', h.disk == null ? 'No data' : h.disk >= 85 ? '+1.2% a day · full in ~7 days' : h.disk >= 70 ? 'Steady' : 'Plenty of room', series(h.id + 'd', 40, h.disk ?? 30, 1, {rise: h.disk >= 85 ? 6 : 1, waves: 0.5}), h.disk >= 85 ? 'var(--warn)' : 'var(--c-mem)', h.disk >= 85, 'hd-disk')}
        ${card('Network', fNum(h.net), 'Mb/s', h.net == null ? 'No data' : `peak <span class="dr" data-live="hd-peak">${fNum(h.peak ??= Math.round(h.net * 1.9))}</span> Mb/s today`, series(h.id + 'n', 40, h.net ? Math.min(90, h.net / 2) : 10, 14), 'var(--c-mem)', false, 'hd-net')}
      </div>
      <div class="card chart-card"><div class="chart-top"><h3>CPU and memory · ${RANGES[S.range].title}</h3>
        <div class="legend"><span><i style="background:${cpuC}"></i>CPU</span><span><i style="background:var(--c-mem)"></i>Memory</span><span><i style="background:var(--crit);opacity:.6"></i>Alert at 85%</span>${lostX != null ? `<span><i class="lg-zone"></i>No data since ${fmtT(HB_LOST).slice(0, 5)}</span>` : ''}<button class="chart-act btn" data-act="chartalert" data-arg="${esc(h.id)}">${I.bell}Create alert</button></div></div>
        ${h.added != null && cpuS.filter(fin).length < 2 ? `<p class="ch-note">Collecting data since ${fmtT(clockOf(h.added)).slice(0, 5)}. Samples arrive every minute.</p>` : ''}
        <svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" aria-label="CPU and memory chart">
          ${[25,50,75].map(y => `<line x1="0" x2="${W}" y1="${H - y / 100 * H}" y2="${H - y / 100 * H}" style="stroke:var(--line)" vector-effect="non-scaling-stroke"/>`).join('')}
          ${lostX != null ? `<rect data-m-fade x="${(lostX * W).toFixed(1)}" y="0" width="${((1 - lostX) * W).toFixed(1)}" height="${H}" style="fill:var(--crit);opacity:.08"/><line data-m-fade x1="${(lostX * W).toFixed(1)}" x2="${(lostX * W).toFixed(1)}" y1="0" y2="${H}" style="stroke:var(--crit)" stroke-opacity=".5" vector-effect="non-scaling-stroke"/>` : ''}
          <line x1="0" x2="${W}" y1="${(H * .15).toFixed(0)}" y2="${(H * .15).toFixed(0)}" style="stroke:var(--crit)" stroke-opacity=".55" stroke-dasharray="3 3" vector-effect="non-scaling-stroke"/>
          <g class="draw"><path data-m="cpu-area" d="${areaPath(cpuS, W, H)}" style="fill:${cpuC};opacity:.08"/>
          <path data-m="mem-line" d="${linePath(memS, W, H)}" fill="none" style="stroke:var(--c-mem)" stroke-width="1.5" stroke-dasharray="4 3" vector-effect="non-scaling-stroke"/>
          <path data-m="cpu-line" d="${linePath(cpuS, W, H)}" fill="none" style="stroke:${cpuC}" stroke-width="2" vector-effect="non-scaling-stroke" stroke-linejoin="round"/></g>
        </svg>
        <div class="xaxis at mono">${ticks.map(([x, l]) => `<span style="left:${(x * 100).toFixed(2)}%">${l}</span>`).join('')}<span class="now">now</span></div></div>
      <div class="card panel hc-card"><div class="hc-head"><h3>Checks on this host</h3><button class="chart-act btn" data-act="newcheck" data-arg="${esc(h.id)}">${I.plus}Add check</button></div>
        ${hostChecks.length ? hostChecks.map(ck => `<button class="hc-row btn" data-act="ucheck" data-arg="${esc(ck.id)}">${sicon(ck.paused ? 'ok' : ck.st)}<b>${esc(ck.name)}</b><span class="hc-t mono">${esc(ck.type)} · ${esc(ck.target)}</span><span class="hc-r"><span class="mono ${ck.st === 'crit' && !ck.paused ? 'crit-ink' : ''}" ${ck.paused || ck.ms == null ? '' : `data-live="hc-ms-${esc(ck.id)}"`}>${ck.paused ? 'Paused' : ck.ms == null ? 'timeout' : fmtMs(ck.ms)}</span>${I.arrow}</span></button>`).join('') : '<p class="mu" style="font-size:12.5px">No external uptime checks attached to this host yet.</p>'}</div>
      <div class="two">
        <div class="card panel"><h3>Top processes</h3><table class="plain"><thead><tr><th>Process</th><th>User</th><th class="r">CPU</th><th class="r">Memory</th></tr></thead>
          <tbody>${down ? `<tr><td colspan="4" class="mu">Unavailable while the host is unreachable.</td></tr>` : procs.map(p => `<tr><td class="mono">${esc(p[0])}</td><td class="mu">${esc(p[1])}</td><td class="r mono">${p[2].toFixed(1)}%</td><td class="r mono mu">${esc(p[3])}</td></tr>`).join('')}</tbody></table></div>
        <div class="card panel"><h3>Events today</h3><div style="margin-top:8px">${events.map(e => `<div class="ev"><time class="mono">${esc(e[1])}</time>${sicon(e[0])}<span>${esc(e[2])}</span></div>`).join('')}</div></div>
      </div>
    </div>
  </div>`;
}

