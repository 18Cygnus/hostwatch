/* ───────── Host detail (Fleet, inside Overview) ───────── */
const DAY = 86400e3;
const DOW = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const RANGES = {'1h': {tick: 15 * 60e3, title: 'last hour'}, '24h': {tick: 4 * 3600e3, title: 'last 24 hours'}, '7d': {tick: DAY, title: 'last 7 days'}};
const clockOf = t => ((t % DAY) + DAY) % DAY;
/* Ticks on round times; the ones too close to an edge or to "now" are dropped so labels never collide. Midnight on
   the 24h axis says the day instead of 00:00. */
function timeTicks(range, t0, now, dayOf, place = t => (t - t0) / (now - t0)){
  const ticks = [], {tick} = RANGES[range];
  for (let t = Math.ceil(t0 / tick) * tick; t < now; t += tick){
    const x = place(t); if (x < .04 || x > .88) continue;
    ticks.push([x, range === '7d' || clockOf(t) === 0 ? dayOf(t) : fmtT(clockOf(t)).slice(0, 5)]);
  }
  return ticks;
}
const loaded = h => STORE.state.screen?.key.startsWith(`host/${h.id}/`) ? STORE.state.screen.data : undefined;
const pickedDisk = id => S.picked?.[id] ?? lsGet('hw-disk-' + id);
function shownDisk(h){
  const disks = h.disks ?? [], kept = pickedDisk(h.id), fullest = list => list.reduce((best, d) => !best || d.pct > best.pct ? d : best, undefined);
  return disks.find(d => d.mount === kept) ?? disks.find(d => d.mount === '/') ?? fullest(disks.filter(d => !d.quiet && !d.off)) ?? fullest(disks);
}
const LAST_DISK = new Map();
function diskMount(h){
  const mount = shownDisk(h)?.mount ?? null;
  if (!h.noData) LAST_DISK.set(h.id, mount);
  return mount ?? (!h.noData ? null : LAST_DISK.has(h.id) ? LAST_DISK.get(h.id) : pickedDisk(h.id));
}
let hostHistory = h => {
  const s = loaded(h)?.series; if (!s || s.range !== S.range && STORE.state.screen.error) return null;
  const zone = STORE.state.settings?.timezone ?? 'UTC', wall = iso => wallTime(Date.parse(iso), zone);
  const avg = metric => s.series.find(x => x.metric === metric)?.avg ?? [];
  const cpu = avg('cpu_pct'), mem = avg('mem_used_pct'), rx = avg('net_rx_bps'), tx = avg('net_tx_bps');
  const net = rx.map((v, i) => v == null && tx[i] == null ? null : (v ?? 0) + (tx[i] ?? 0)), peak = Math.max(1, ...net.filter(fin));
  const [start, end] = [s.from, s.to].map(iso => Date.parse(iso)), along = at => (at - start) / (end - start);
  const offset = at => wallTime(at, zone) - at, instant = t => t - offset(t - offset(t));
  const from = wall(s.from), to = wall(s.to), dayOf = t => DOW[new Date(t).getUTCDay()], hm = t => fmtT(clockOf(t)).slice(0, 5);
  const value = v => fin(v) ? `${+v.toFixed(1)}%` : '—';
  const tips = s.buckets.map((at, i) => [fin(cpu[i]) || fin(mem[i]) ? `CPU ${value(cpu[i])} · Memory ${value(mem[i])}` : 'No data', s.range === '7d' ? `${dayOf(wall(at))} ${hm(wall(at))}` : hm(wall(at))]);
  const since = s.no_data_since ? Date.parse(s.no_data_since) : null, points = cpu.filter(fin).length;
  const mount = diskMount(h), disk = s.mount === mount ? avg('disk_used_pct') : [], first = disk.findIndex(fin);
  const stamp = i => s.range === '7d' ? `${dayOf(wall(s.buckets[i]))} ${hm(wall(s.buckets[i]))}` : hm(wall(s.buckets[i]));
  const diskSince = !mount || !disk.length ? '' : first < 0 ? 'No history yet' : first > s.buckets.length * .02 ? `No data before ${stamp(first)}` : '';
  const note = STORE.state.screen.error && STORE.state.connection !== 'offline' ? 'Not up to date. Trying again.' : points > 1 ? '' : !h.noData && h.createdAt > Date.parse(s.from) ? `Collecting data since ${hm(wallTime(h.createdAt, zone))}.` : points ? '' : 'No data in this range.';
  return {times: s.buckets.map(at => Date.parse(at)), range: s.range, cpu, mem, disk, diskSince, net: net.map(v => v == null ? null : v / peak * 90), ticks: timeTicks(s.range, from, to, dayOf, t => along(instant(t))), tips, note,
    lost: since != null && since < end ? {x: Math.max(0, along(since)), at: `${end - since < DAY ? '' : `${dayText(since)} `}${hm(wallTime(since, zone))}`} : null};
};
let hostEvents = h => {
  const zone = STORE.state.settings?.timezone ?? 'UTC';
  return (loaded(h)?.events ?? []).map(e => [e.level, clockText(Date.parse(e.ts), zone).slice(0, 5), e.text]);
};
const hostSeries = history => [['CPU', 'cpu', 'var(--cpu-c)'], ['Memory', 'mem', 'var(--c-mem)']].map(([name, path, color]) => ({name, path, color, values: history[path], said: v => fin(v) ? `${+v.toFixed(1)}%` : 'no data'}));
const NO_HISTORY = {cpu: [], mem: [], disk: [], net: [], ticks: [], tips: [], lost: null};
function chartSaid({range, cpu, mem, lost, note}){
  const one = (name, values) => { const known = values.filter(fin); return known.length ? ` ${name} latest ${pct(known.at(-1))}, from ${pct(Math.min(...known))} to ${pct(Math.max(...known))}.` : ''; };
  const {title} = RANGES[range];
  return `${title[0].toUpperCase()}${title.slice(1)}.${one('CPU', cpu) + one('Memory', mem) || ` ${note || 'No data.'}`}${lost ? ` No data since ${lost.at}.` : ''}`;
}
function diskCard(h, d, history){
  const others = h.disks.filter(x => x.over && x !== d);
  const name = html`<span title="${d.mount}">${d.name}</span>`, size = html`<span data-live="hd-disk-size">${d.size}</span>`, full = html`<span data-live="hd-disk-full" title="${d.full}">${d.full}</span>`;
  return html`<div class="card dk-card has-bell">${diskBell(h, d)}<div class="lbl">Disk${others.length === 1 ? html`<span class="dk-other"><span title="${others[0].mount}">${others[0].name}</span><span class="mono" data-live="hd-disk-other">${others[0].pct}%</span></span>` : others.length ? html`<span class="dk-other"><span>${others.length} over 85%</span></span>` : ''}</div>
    <div class="val mono ${d.over ? 'warn' : ''}"><span class="dr" data-live="hd-disk">${d.pct}</span><span class="u-pct">%</span></div>
    <div class="hint dk-hint ${d.over ? 'warn' : ''}">${d.quiet || d.off || d.full ? html`<span class="dk-pair">${name}${size}</span>` : [name, size]}${d.quiet ? html`<span>${d.full ? html`${diskGuide('no alerts')} · ${full}` : html`no alerts · ${diskGuide('Get alerts')}`}</span>` : d.off ? html`<span>${ALERTS_OFF()}</span>` : d.full ? full : ''}</div>
    <div class="dk-since">${history.diskSince}</div>${spark(history.disk ?? [], d.over ? 'var(--warn)' : 'var(--c-mem)', {key: 'spark-Disk-' + d.mount})}</div>`;
}
const NO_ALERTS = 'Opened from the file manager. To get alerts, mount the disk under /mnt in /etc/fstab.';
const diskGuide = words => html`<a class="a-link" href="https://github.com/18Cygnus/hostwatch/blob/main/docs/deploy/hub.md#disks-opened-from-the-file-manager" target="_blank" rel="noopener noreferrer" title="${NO_ALERTS}">${words}</a>`;
const ALERTS_OFF = () => html`<span class="off-w">${I.belloff}alerts off</span>`;
let DISKS = {};
function diskOrder(h){
  if (DISKS.of !== h.id) DISKS = {of: h.id, order: []};
  DISKS.order.push(...h.disks.filter(d => !DISKS.order.includes(d.mount)).sort((a, b) => b.total - a.total).map(d => d.mount));
  return DISKS.order.map(mount => h.disks.find(d => d.mount === mount)).filter(Boolean);
}
const diskTitle = d => [d.mount, d.size, d.quiet && 'no alerts', d.off && 'alerts off'].filter(Boolean).join(' · ');
const diskLabel = d => [d.mount, `${d.pct}% used`, d.size, d.over && 'over 85%', d.quiet && 'no alerts', d.off && 'alerts off'].filter(Boolean).join(', ');
function diskRow(h, shown){
  const open = S.disksOpen === h.id;
  return html`<div class="dk${open ? ' open' : ''}" data-grow="dk-${h.id}"><div class="dk-list" role="radiogroup" aria-label="Disk shown in the card">${diskOrder(h).map(d => html`<button class="dk-box btn" role="radio" aria-checked="${d === shown}" tabindex="${d === shown ? 0 : -1}" data-act="pickdisk" data-arg="${d.mount}" data-live="dk-box-${d.mount}" title="${diskTitle(d)}" aria-label="${diskLabel(d)}" ${d.over || d === shown || d.mount === '/' ? html`data-keep` : ''} style="--g:${Math.max(1, Math.round((d.total / 1e6) ** .6))}"><i class="${d.over ? 'warn' : ''}" data-live="dk-bar-${d.mount}" style="width:${d.pct}%"></i><b>${d.name}</b>${d.off || d.quiet ? I.belloff : ''}<span class="mono ${d.over ? 'warn' : ''}" data-live="dk-pct-${d.mount}">${d.pct}%</span></button>`)}</div><button class="dk-more btn" data-act="diskfold" aria-expanded="${open}" hidden></button></div>`;
}
function foldDisks(){
  const row = document.querySelector('#view .dk'); if (!row) return;
  const boxes = [...row.firstElementChild.children], more = row.lastElementChild, open = row.classList.contains('open'), focused = document.activeElement === more;
  const lines = +getComputedStyle(row).getPropertyValue('--dk-lines') || 1, key = `${row.clientWidth} ${lines} ${open} ${boxes.map(b => b.dataset.arg)}`;
  const tall = () => new Set(boxes.filter(b => !b.hidden).map(b => b.offsetTop)).size;
  const show = (folded, extra) => {
    boxes.forEach(b => { b.hidden = folded.has(b.dataset.arg); });
    more.hidden = !extra;
    more.textContent = open ? 'Fewer' : `+${extra}`;
    more.setAttribute('aria-label', open ? 'Show fewer disks' : `Show ${extra} more disks`);
  };
  if (DISKS.key === key) show(DISKS.folded, DISKS.extra);
  if (DISKS.key !== key || boxes.some(b => b.hidden && b.hasAttribute('data-keep')) || tall() > DISKS.tall){
    const folded = new Set(), size = b => +b.style.getPropertyValue('--g');
    show(folded, 0);
    if (tall() > lines){
      if (open) show(folded, 1);
      else for (const b of boxes.filter(b => !b.hasAttribute('data-keep')).reverse().sort((a, b) => size(a) - size(b))){
        show(folded.add(b.dataset.arg), folded.size);
        if (tall() <= lines) break;
      }
    }
    Object.assign(DISKS, {key, folded, extra: open ? +!more.hidden : folded.size, tall: tall()});
  }
  row.classList.toggle('wrapped', tall() > 1);
  if (focused) (more.hidden ? row.querySelector('[aria-checked=true]') : more).focus({preventScroll: true});
}
const diskRoom = new ResizeObserver(foldDisks);
function fitDisks(view){
  diskRoom.disconnect();
  foldDisks();
  view.querySelectorAll('.detail:has(.dk), .dk-box[aria-checked=true] > :is(b, .mono)').forEach(e => diskRoom.observe(e));
}
const axisRoom = new ResizeObserver(all => all.forEach(({target}) => {
  const now = target.querySelector('.now'), last = now?.previousElementSibling; if (!last) return;
  last.style.visibility = '';
  if (now.getBoundingClientRect().left - last.getBoundingClientRect().right < 16) last.style.visibility = 'hidden';
}));
function fitAxis(view){ axisRoom.disconnect(); view.querySelectorAll('.xaxis.at').forEach(axis => axisRoom.observe(axis)); }
document.fonts?.ready.then(() => { DISKS.key = null; foldDisks(); fitAxis(document); });
document.addEventListener('keydown', e => {
  const row = e.target.closest?.('.dk-box'); if (!row || e.altKey || e.ctrlKey || e.metaKey) return;
  const rows = [...row.parentElement.querySelectorAll('.dk-box:not([hidden])')], i = rows.indexOf(row);
  const to = {ArrowDown: i + 1, ArrowRight: i + 1, ArrowUp: i - 1, ArrowLeft: i - 1, Home: 0, End: rows.length - 1}[e.key];
  if (to == null) return;
  e.preventDefault(); e.stopImmediatePropagation();
  const mount = rows[(to + rows.length) % rows.length].dataset.arg;
  ACT.pickdisk(mount);
  document.querySelector(`.dk-box[data-arg="${CSS.escape(mount)}"]`)?.focus();
}, true);
function renderHost(){
  const h = byId(S.host);
  const list = HOSTS.filter(inScope);
  const groups = groupsOf(list);
  const metaHTML = x => { const said = [x.role, x.city ?? x.region.split(' · ')[0]].filter(Boolean).join(' · '); return html`<div class="meta" title="${said}">${said}</div>`; };
  const listHtml = groups.map((g, gi) => [html`<div class="grp" data-group><span>${g}</span>${gi === 0 ? html`<span>CPU</span>` : ''}</div>`, list.filter(x => x.group === g).map(x => html`
    <button class="host btn" data-act="host" data-arg="${x.id}" data-name="${`${x.name} ${x.role} ${x.region} ${x.ip}`}" ${x.id === S.host ? html`aria-current="true"` : ''}>${sicon(x.status)}
      <span style="min-width:0"><div class="name" title="${x.name}">${x.name}</div>${metaHTML(x)}</span>
      <span class="mini">${x.noData ? html`<span class="offline${x.note ? ' quiet' : ''}">${x.note === 'Waiting for first heartbeat' ? 'Waiting' : x.note?.startsWith('Not judged') ? 'Not judged' : x.note || 'Offline'}</span>` : html`<span class="mono" data-live="hl-${x.id}">${fPct(x.cpu)}</span><span class="bar"><i class="${x.cpu >= 85 ? 'warn' : ''}" style="width:${fin(x.cpu) ? x.cpu : 0}%"></i></span>`}</span></button>`)]);
  const down = h.noData && !h.note;
  const history = hostHistory(h) ?? {...NO_HISTORY, range: S.range, note: STORE.state.screen?.error ? 'Could not load the history. Trying again.' : 'Loading history…'};
  const cpuC = 'var(--cpu-c)';   // amber only while CPU is over the line now; ticks flip .cpu-hot on the pane (N5)
  const card = (lbl, val, unit, hint, s, color, warn, liveKey = '', bell = '') => html`<div class="card${bell ? ' has-bell' : ''}">${bell}<div class="lbl">${lbl}</div><div class="val mono ${warn ? 'warn' : ''}"><span class="dr" ${liveKey ? html`data-live="${liveKey}"` : ''}>${val}</span>${unit === '%' && val !== '—' ? html`<span class="u-pct">%</span>` : unit && val !== '—' ? html`<small>${unit}</small>` : ''}</div><div class="hint ${warn ? 'warn' : ''}">${hint}</div>${spark(s, color, {key: 'spark-' + lbl})}</div>`;
  const inc = INC.find(i => i.host === h.id && i.status !== 'resolved');
  const hostChecks = CHECKS.filter(c => c.host === h.id);
  const events = hostEvents(h);
  const disk = h.noData ? undefined : shownDisk(h), listed = h.disks?.length > 1 && disk, used = disk ? disk.pct : h.disk, over = disk ? disk.over : h.disk >= 85;
  const passing = DEMO ? !PENDING.has('uptime') : hostChecks.some(c => !c.paused) && hostChecks.every(c => c.paused || c.st === 'ok');
  const facts = [h.role, h.os, h.region, [h.cores && `${h.cores} vCPU`, h.ram && `${h.ram} GB`].filter(Boolean).join(' · ')].filter(Boolean);
  const W = 800, H = 140;
  const model = {times: history.times, series: hostSeries(history), w: W, h: H, lo: 0, hi: 100, percent: true, tick: v => `${v}%`};
  const plot = plotModel(`host:${h.id}:${history.range}`, model);
  const reading = n => plot ? readSlot(n, model, model.series[n].said(model.series[n].values.at(-1))) : '';
  return html`<div class="split ${enterSplit && lastInput !== 'key' ? 'enter' : ''}">
    <div class="hlist">
      <label class="search">${I.search}<input id="hq" type="search" placeholder="Search hosts, IPs, roles" value="${S.q}" autocomplete="off" aria-label="Search hosts"></label>
      ${listHtml}
      <div class="listhint"><span class="kbd">↑</span><span class="kbd">↓</span> to switch</div>
    </div>
    <div class="detail${h.cpu >= 85 ? ' cpu-hot' : ''}">
      <div class="dhead">
        <div class="title"><h1>${hostHTML(h.name)}</h1>${h.alert ? html`<span class="alert ${h.status}">${ICON[h.status]}${hostAlertHTML(h)}</span>` : html`<span class="alert">${h.note || (passing ? 'All checks passing' : h.interval ? `Reporting every ${h.interval} s` : 'Reporting')}</span>`}</div>
          <div class="sub-clip"><div class="sub">${hostMutedHTML(h.id)}${h.ip ? html`<span class="mono">${h.ip}</span>` : ''}${facts.map(f => html`<span>${f}</span>`)}<span>up ${h.uptime}</span></div></div>
        <div class="actions"><div class="seg" role="group" aria-label="Time range">${Object.keys(RANGES).map(r => html`<button class="btn" data-act="range" data-arg="${r}" aria-pressed="${S.range === r}">${r}</button>`)}</div>
          ${h.ip ? html`<button class="ghost primary btn" data-act="ssh" data-arg="${h.id}">${I.term}SSH</button>` : ''}
          ${muteButtonHTML('host', h.id)}${CAN_WRITE && !DEMO ? html`<button class="ghost btn" data-act="hostpause" data-arg="${h.id}">${h.paused ? 'Resume' : 'Pause'}</button><button class="ghost btn" data-act="hostedit" data-arg="${h.id}">Edit</button>` : ''}</div>
      </div>
      ${h.skew ? html`<div class="m-warn ah-warn" style="margin-bottom:14px">${ICON.warn}<span>This server’s clock is <b>${h.skew.by} ${h.skew.ahead ? 'ahead of' : 'behind'}</b> the hub’s. ${h.skew.refused ? 'The hub refuses readings from that far ahead.' : 'Its readings are moved to the hub’s time.'} Turn on NTP there (systemd-timesyncd or chrony).</span></div>` : ''}
      ${down ? html`<div class="m-err" style="margin-bottom:14px"><b>Host unreachable</b> · The agent last reported at <span class="mono">${h.lastReport}</span> ${ZONE}. Showing the last known configuration. On the server, check <span class="mono">systemctl status hostwatch-agent</span>.</div>` : ''}
      ${inc ? html`<button class="inc-link ${inc.sev} btn" data-act="toinc" data-arg="${inc.id}">${ICON[inc.sev]}<span>${inc.status === 'ack' ? 'Acknowledged incident' : 'Open incident'}: ${inc.title}${nowSuffixHTML(inc)}</span><span class="go"><span class="go-l">Open in Incidents</span>${I.arrow}</span></button>` : ''}
      <div class="cards${listed ? ' dk-cards' : ''}">
        ${card('CPU', fNum(h.cpu), h.cpu == null ? '' : '%', h.load == null ? h.note || 'No data' : html`load <span class="dr" data-live="hd-load">${fNum(h.load, 2)}</span>${h.cores ? ` on ${h.cores} cores` : ''}`, history.cpu, cpuC, h.cpu >= 85, 'hd-cpu')}
        ${card('Memory', fNum(h.mem), h.mem == null ? '' : '%', h.mem == null ? h.note || 'No data' : h.ram ? html`<span class="dr" data-live="hd-memgb">${memGB(h)}</span> of ${h.ram} GB used` : '', history.mem, 'var(--c-mem)', h.mem >= 90, 'hd-mem')}
        ${listed ? diskCard(h, disk, history) : card('Disk', fNum(used), used == null ? '' : '%', used == null ? h.note || 'No data' : html`<span data-live="hd-disk-hint">${h.diskHint}</span>${disk?.off ? html`<div>${ALERTS_OFF()}</div>` : ''}${history.diskSince ? html`<div class="dk-since">${history.diskSince}</div>` : ''}`, history.disk, over ? 'var(--warn)' : 'var(--c-mem)', over, 'hd-disk', h.noData ? '' : diskBell(h, disk ?? h.allDisks?.find(d => d.mount === '/') ?? h.allDisks?.[0]))}
        ${card('Network', ...(h.net == null ? ['—', ''] : rate(h.net)), h.net == null ? h.note || 'No data' : html`<span data-live="hd-net-hint">${h.netHint}</span>`, history.net, 'var(--c-mem)', false, 'hd-net')}
      </div>
      ${listed ? diskRow(h, disk) : ''}
      <div class="card chart-card"><div class="chart-top"><h3 aria-level="2">CPU and memory · ${RANGES[history.range].title}</h3>
        <div class="legend"><span><i style="background:${cpuC}"></i>CPU${reading(0)}</span><span><i style="background:var(--c-mem)"></i>Memory${reading(1)}</span>${DEMO ? html`<span><i style="background:var(--crit);opacity:.6"></i>Alert at 85%</span>` : ''}${history.lost ? html`<span><i class="lg-zone"></i>No data since ${history.lost.at}</span>` : ''}<button class="chart-act btn" data-act="chartalert" data-arg="${h.id}">${I.bell}Create alert</button></div></div>
        ${history.note ? html`<p class="ch-note">${history.note}</p>` : ''}
        <div class="ch-plot" ${plot ? html`data-plot="${plot}"` : ''}><svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" role="img" tabindex="0" data-focus-key="chart" aria-label="${chartSaid(history)}">
          ${[25,50,75].map(y => html`<line x1="0" x2="${W}" y1="${H - y / 100 * H}" y2="${H - y / 100 * H}" style="stroke:var(--line)" vector-effect="non-scaling-stroke"/>`)}
          ${history.lost ? html`<rect data-m-fade x="${(history.lost.x * W).toFixed(1)}" y="0" width="${((1 - history.lost.x) * W).toFixed(1)}" height="${H}" style="fill:var(--crit);opacity:.08"/><line data-m-fade x1="${(history.lost.x * W).toFixed(1)}" x2="${(history.lost.x * W).toFixed(1)}" y1="0" y2="${H}" style="stroke:var(--crit)" stroke-opacity=".5" vector-effect="non-scaling-stroke"/>` : ''}
          ${DEMO ? html`<line x1="0" x2="${W}" y1="${(H * .15).toFixed(0)}" y2="${(H * .15).toFixed(0)}" style="stroke:var(--crit)" stroke-opacity=".55" stroke-dasharray="3 3" vector-effect="non-scaling-stroke"/>` : ''}
          <g class="draw"><path data-m="cpu-area" d="${areaPath(history.cpu, W, H)}" style="fill:${cpuC};opacity:.08"/>
          <path data-m="mem-line" d="${linePath(history.mem, W, H)}" fill="none" style="stroke:var(--c-mem)" stroke-width="1.5" stroke-dasharray="4 3" vector-effect="non-scaling-stroke" stroke-linecap="round"/>
          <path data-m="cpu-line" d="${linePath(history.cpu, W, H)}" fill="none" style="stroke:${cpuC}" stroke-width="2" vector-effect="non-scaling-stroke" stroke-linejoin="round" stroke-linecap="round"/></g>
        </svg>
        <div class="tips" aria-hidden="true">${history.tips.map(([value, at]) => html`<i data-tip="${value}" data-tip-sub="${at}" data-tip-always data-tip-pos="top"></i>`)}</div></div>
        <div class="xaxis at mono">${history.ticks.map(([x, l]) => html`<span style="left:${(x * 100).toFixed(2)}%">${l}</span>`)}<span class="now">now</span></div></div>
      ${PENDING.has('uptime') ? '' : html`<div class="card panel hc-card"><div class="hc-head"><h3 aria-level="2">Checks on this host</h3><button class="chart-act btn" data-act="newcheck" data-arg="${h.id}">${I.plus}Add check</button></div>
        ${hostChecks.length ? hostChecks.map(ck => html`<button class="hc-row btn" data-act="ucheck" data-arg="${ck.id}">${sicon(ck.paused ? 'ok' : ck.st)}<b>${ck.name}</b><span class="hc-t mono">${ck.type} · ${ck.target}</span><span class="hc-r"><span class="mono ${ck.st === 'crit' && !ck.paused ? 'crit-ink' : ''}" ${ck.paused || ck.ms == null ? '' : html`data-live="hc-ms-${ck.id}"`}>${ck.paused ? 'Paused' : ck.ms == null ? ck.word ?? 'timeout' : fmtMs(ck.ms)}</span>${I.arrow}</span></button>`) : html`<p class="mu" style="font-size:12.5px">${DEMO || STORE.state.screen?.data ? 'No external uptime checks attached to this host yet.' : 'Loading…'}</p>`}</div>`}
      <div class="two">
        <div class="card panel"><h3 aria-level="2">Top processes <span class="hostchip">Soon</span></h3><p class="mu p-soon">Needs the process collector, which comes in a later version.</p></div>
        <div class="card panel"><h3 aria-level="2">Events today</h3><div>${events.length ? events.map(e => html`<div class="ev"><time class="mono">${e[1]}</time>${sicon(e[0])}<span>${e[2]}</span></div>`) : html`<p class="mu p-soon">No events today.</p>`}</div></div>
      </div>
    </div>
  </div>`;
}
