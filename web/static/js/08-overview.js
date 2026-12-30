/* ───────── Overview ───────── */
/* Live values can be null (no data) or broken (NaN). They are guarded where they are formatted, never by bending the data. */
const fin = v => typeof v === 'number' && isFinite(v);
const fNum = (v, d = 0) => fin(v) ? (d ? v.toFixed(d) : String(Math.round(v))) : '—';
const fPct = v => fin(v) ? Math.round(v) + '%' : '—';
const memGB = h => fin(h.mem) && h.ram ? (h.memUsed ?? h.ram * h.mem / 100).toFixed(1) : '—';
const fMbps = v => fin(v) ? rate(v).join(' ') : '—';
const heatCls = (v, warnAt, critAt) => 'heat mono ' + (!fin(v) ? '' : v >= critAt ? 'h2' : v >= warnAt ? 'h1' : '');
const loadCls = h => 'heat mono ' + (fin(h.load) && h.load > h.cores * 0.75 ? 'h1' : '');
function heat(v, warnAt = 70, critAt = 85, liveKey = ''){ return html`<span class="${heatCls(v, warnAt, critAt)}" ${liveKey ? html`data-live="${liveKey}"` : ''}>${fPct(v)}</span>`; }
/* Fleet KPIs from the hosts that report a number; the Overview render and the live tick share this so they can't disagree. */
function fleetKpi(rows){ const c = rows.filter(h => fin(h.cpu)), sent = rows.map(h => h.egress === undefined ? h.net : h.egress).filter(fin); return {avg: c.length ? Math.round(c.reduce((s, h) => s + h.cpu, 0) / c.length) : null, egress: sent.length ? sent.reduce((s, v) => s + v, 0) : null}; }
const LIVE_SORT = ['cpu', 'mem', 'disk', 'load', 'net'];
let sortFrozen = null;
function sortHosts(list){
  const k = S.sort, dir = S.dir === 'asc' ? 1 : -1;
  if (k === 'sev') return list.sort((a, b) => SEV_RANK[a.status] - SEV_RANK[b.status] || a.name.localeCompare(b.name));
  if (k === 'name' || k === 'group') return list.sort((a, b) => dir * String(a[k]).localeCompare(String(b[k])));
  return list.sort((a, b) => dir * ((fin(a[k]) ? a[k] : -1) - (fin(b[k]) ? b[k] : -1)) || a.name.localeCompare(b.name));
}
function orderedHosts(){
  const key = S.sort + S.dir, fresh = sortHosts(HOSTS.filter(inScope));
  if (sortFrozen?.key !== key) sortFrozen = HOSTS.length ? {key, at: freshAt(), rank: new Map(sortHosts(HOSTS.slice()).map((h, i) => [h.id, i]))} : null;
  const rank = h => sortFrozen?.rank.get(h.id) ?? 1e9;
  const rows = fresh.slice().sort((a, b) => rank(a) - rank(b));
  return {rows, moved: rows.some((h, i) => h !== fresh[i])};
}
let hostSpark = h => spark(STORE.state.screen?.data?.hosts?.[h.id] ?? [], h.cpu >= 85 ? 'var(--warn)' : 'var(--c-cpu)', {w: 150, h: 22, fill: false, width: 1.5, cls: 'sp'});
const STEPS = [
  {done: o => o.host_added, title: 'Add your first host', sub: 'Run one command on a server. About two minutes.', act: 'addhost', label: 'Add host'},
  {need: 'alerts', done: o => o.channel_tested, title: 'Set up a channel and send a test', sub: 'Alerts need somewhere to go. Your phone first.', act: 'newchan', label: 'Add channel'},
  {need: 'heartbeat', done: o => o.heartbeat_configured, title: 'Add a heartbeat URL', sub: 'So you hear about it when the hub itself goes down.', act: 'hbopen', label: 'Add URL'},
  {need: 's3', done: o => o.s3_configured && o.backup_succeeded, title: 'Back up to S3 and run Back up now', sub: 'Keep a copy off this machine. Garage or MinIO on another one at home will do.', act: 'nav', arg: 'backups', label: 'Set up backup'},
];
let ONBOARDING = null, HIDDEN_STEPS = null, stepsSeen = false;
function stepsProgress(onboarding){
  const steps = STEPS.filter(s => !PENDING.has(s.need));
  return {steps, done: steps.filter(s => s.done(onboarding)).length};
}
function hiddenStepsSaid(){
  if (!HIDDEN_STEPS) return '';
  const {steps, done} = stepsProgress(HIDDEN_STEPS);
  return done < steps.length ? `${done} of ${steps.length} done` : '';
}
function syncStepsButton(){
  const button = document.getElementById('sb-steps'), said = hiddenStepsSaid();
  button.hidden = !said;
  if (!said) return;
  button.dataset.tip = `First steps, ${said}`;
  button.setAttribute('aria-label', button.dataset.tip);
  if (!button.firstElementChild) setHTML(button, I.todo);
}
function firstSteps(){
  if (!ONBOARDING) return '';
  const {steps, done} = stepsProgress(ONBOARDING), all = done === steps.length;
  stepsSeen ||= !all;
  if (!stepsSeen) return '';
  return html`<section class="card panel steps" id="first-steps" aria-label="First steps" tabindex="-1"><div class="hc-head"><h3 aria-level="2">${all ? 'All set' : 'First steps'}</h3><span class="mu">${done} of ${steps.length} done</span></div>
    ${steps.map(s => html`<div class="step-row"><span class="si" aria-hidden="true">${s.done(ONBOARDING) ? I.check : ''}</span><div><b>${s.title}</b><span class="mu">${s.sub}</span></div>${s.done(ONBOARDING) ? html`<span class="mu">Done</span>` : html`<button class="ghost btn" data-act="${s.act}" data-arg="${s.arg ?? ''}">${s.label}</button>`}</div>`)}
    <div class="step-foot"><span class="mu">Steps tick themselves when done.</span><button class="chart-act btn" data-act="dismisssteps">${all ? 'Close list' : 'Hide this list'}</button></div></section>`;
}
const plainHead = (label, right) => html`<span style="display:block;padding:12px 12px 10px${right ? ';text-align:right' : ''}">${label}</span>`;
function renderOverview(){
  const {rows, moved} = orderedHosts();
  const {avg, egress} = fleetKpi(rows), [sent, sentUnit] = egress == null ? ['—', ''] : rate(egress);
  const cnt = st => rows.filter(h => h.status === st).length;
  const paused = rows.filter(h => h.paused).length;
  const stats = [['Hosts', rows.length - paused, paused ? html`<span class="kpi-p" title="${paused} paused">${I.pause}${paused}<span class="kpi-w"> paused</span></span>` : '', '', ''], ['Healthy', cnt('ok'), '', '', ''], ['Warning', cnt('warn'), '', 'warn', ''], ['Down', cnt('crit'), '', 'crit', ''], ['Avg CPU', avg ?? '—', avg == null ? '' : '%', '', 'ov-avg'], ['Egress', sent, sentUnit, '', 'ov-egress']];
  /* A live sort keeps its row order from the moment it was made, so values can drift out of order: the header then says
     "other", and the caption says what the order is and as of when (A6, N12). */
  const held = !!sortFrozen && (LIVE_SORT.includes(S.sort) || moved);
  const col = (key, label, r, after = '') => html`<th class="${r ? 'r' : ''}" ${S.sort === key ? html`aria-sort="${held ? 'other' : S.dir === 'asc' ? 'ascending' : 'descending'}"` : ''}><button data-act="sort" data-arg="${key}">${label}${S.sort === key ? (S.dir === 'asc' ? I.caretUpSm : I.caretSm) : ''}</button>${after}</th>`;
  const sortAt = held ? fmtT(sortFrozen.at).slice(0, 8) : '';   // to the second: sorting again in the same minute still visibly changes it
  const SORT_NAME = {name: 'host name', group: 'group', cpu: 'CPU', mem: 'memory', disk: 'disk', load: 'load', net: 'network'};
  const text = S.sort === 'name' || S.sort === 'group';
  const caption = (S.sort === 'sev' ? 'Hosts by status: down first, then warning, then healthy' : `Hosts by ${SORT_NAME[S.sort]}, ${text === (S.dir === 'asc') ? (text ? 'A to Z' : 'highest first') : (text ? 'Z to A' : 'lowest first')}`) + (sortAt ? `, as of ${sortAt}` : '');
  const steps = firstSteps();
  if (!rows.length) return html`
    <div class="strip">${stats.map(s => html`<div class="stat"><div class="l">${s[3] ? ICON[s[3]] : ''}${s[0]}</div><div class="v mono">${s[1]}</div></div>`)}</div>
    ${mutesLineHTML()}${steps}<div class="empty-page${steps ? ' short' : ''}"><div class="empty-card"><div class="ic">${I.server}</div><h2>${HOSTS.length ? `No hosts in ${scopeName(S.scope)}` : 'No hosts yet'}</h2><p>${CAN_WRITE ? 'Install the lightweight agent on a VPS or home server with one command. It reports here by itself.' : 'An admin has not added a host yet. Ask them to open Add host.'}</p>${steps ? '' : html`<div style="margin-top:16px;display:flex;justify-content:center"><button class="ghost primary btn" data-act="addhost">${I.plus}Add host</button></div>`}</div></div>`;
  const evRows = RECENT.filter(l => l[2] ? inScope(byId(l[2])) : S.scope === 'All');
  return html`
    <div class="strip">${stats.map(s => html`<div class="stat"><div class="l">${s[3] ? ICON[s[3]] : ''}${s[0]}</div><div class="v mono ${s[3] && s[1] ? s[3] : ''}"><span class="dr" ${s[4] ? html`data-live="${s[4]}"` : ''}>${s[1]}</span>${s[2] ? html`<small>${s[2]}</small>` : ''}</div></div>`)}</div>
    ${mutesLineHTML()}${steps}<div class="tablewrap"><table class="grid"><caption class="sr">${caption}</caption>
      <thead><tr>${col('name','Host', '', sortAt ? html`<button class="sort-at" data-act="resort" title="Row order is from ${sortAt}${readOnly() ? ', the cached snapshot' : ''}, so rows don't move while values update. Click to sort again with current values."><span class="sa-w">sorted </span>at <span class="mono">${sortAt}</span></button>` : '')}${col('group','Group')}<th>${plainHead('Region')}</th>${col('cpu','CPU',1)}${col('mem','Memory',1)}${col('disk','Disk',1)}${col('load','Load 15m',1)}${col('net','Net',1)}<th class="r">${plainHead('Uptime', true)}</th><th>${plainHead('CPU · 24h')}</th></tr></thead>
      <tbody>${rows.map(h => html`<tr class="row ${h.id === HOVER ? 'is-hover' : ''}" data-act="open" data-arg="${h.id}" tabindex="-1">
        <td><span class="hn">${sicon(h.status)}<span class="hn-t" title="${h.name}">${shortHost(h.name)}</span>${hostMark(h.id)}</span></td>
        <td class="mu"><span class="cl" title="${h.group}">${h.group}</span></td><td class="mu"><span class="cl" title="${h.city ?? h.region}">${h.city ?? h.region.split(' · ')[0]}</span></td>
        ${h.noData ? html`<td colspan="6" class="downmsg${h.note ? ' quiet' : ''}"><span class="nohb${h.note ? ' quiet' : ''}">${I.pulse}${h.note === 'Waiting for first heartbeat' ? html`<span>Waiting<span class="sa-w"> for first heartbeat</span></span>` : h.note || `No heartbeat · ${h.silentFor}`}${h.lastReport ? html`<span class="sep"></span><span class="last">last report <span class="mono">${h.lastReport}</span></span>` : ''}</span></td>` : html`
        <td class="r">${heat(h.cpu, 70, 85, 'h-cpu-' + h.id)}</td><td class="r">${heat(h.mem, 75, 90, 'h-mem-' + h.id)}</td><td class="r">${heat(h.disk, 75, 85, 'h-disk-' + h.id)}</td>
        <td class="r"><span class="${loadCls(h)}" data-live="h-load-${h.id}">${fNum(h.load, 2)}</span></td>
        <td class="r mono"><span class="netv" data-live="h-net-${h.id}">${fMbps(h.net)}</span></td><td class="r mono mu" data-live="h-up-${h.id}">${h.uptime}</td>`}
        <td class="spark-cell">${hostSpark(h)}<span class="chev">${I.chev}</span></td>
      </tr>`)}</tbody></table></div>
    ${evRows.length ? html`<section class="logs"><header><b>Event stream</b><span>${RECENT_SPAN} · ${S.scope === 'All' ? 'all hosts' : S.scope}</span></header>
      ${evRows.map(l => html`<div class="log mono"><span class="t">${l[0]}</span><span class="lv-${l[1].toLowerCase()}">${l[1]}</span><span class="mu" title="${l[4] ?? l[2]}">${l[4] ?? l[2]}</span><span>${l[3]}</span></div>`)}
    </section>` : ''}`;
}

