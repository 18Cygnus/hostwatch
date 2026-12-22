/* ───────── Overview ───────── */
/* Live values can be null (no data) or broken (NaN). They are guarded where they are formatted, never by bending the data. */
const fin = v => typeof v === 'number' && isFinite(v);
const fNum = (v, d = 0) => fin(v) ? (d ? v.toFixed(d) : String(Math.round(v))) : '—';
const fPct = v => fin(v) ? Math.round(v) + '%' : '—';
const memGB = h => fin(h.mem) ? (h.ram * h.mem / 100).toFixed(1) : '—';
const fMbps = v => fin(v) ? Math.round(v) + ' Mb/s' : '—';
const heatCls = (v, warnAt, critAt) => 'heat mono ' + (!fin(v) ? '' : v >= critAt ? 'h2' : v >= warnAt ? 'h1' : '');
const loadCls = h => 'heat mono ' + (fin(h.load) && h.load > h.cores * 0.75 ? 'h1' : '');
function heat(v, warnAt = 70, critAt = 85, liveKey = ''){ return `<span class="${heatCls(v, warnAt, critAt)}" ${liveKey ? `data-live="${esc(liveKey)}"` : ''}>${fPct(v)}</span>`; }
/* Fleet KPIs from the hosts that report a number; the Overview render and the live tick share this so they can't disagree. */
function fleetKpi(rows){ const c = rows.filter(h => fin(h.cpu)), n = rows.filter(h => fin(h.net)); return {avg: c.length ? Math.round(c.reduce((s, h) => s + h.cpu, 0) / c.length) : null, egress: n.length ? Math.round(n.reduce((s, h) => s + h.net, 0)) : null}; }
/* Default order is severity, then name: it never moves under live ticks. Sorting by a live column freezes the order at
   that moment (rows don't reshuffle under the pointer); the header says when, and sorting again uses fresh values. */
const LIVE_SORT = ['cpu', 'mem', 'load', 'net'];
let sortFrozen = null;   // {at, rank: Map id → position} while a live column is the sort key
function sortHosts(list){
  const k = S.sort, dir = S.dir === 'asc' ? 1 : -1;
  if (k === 'sev') return list.sort((a, b) => SEV_RANK[a.status] - SEV_RANK[b.status] || a.id.localeCompare(b.id));
  if (k === 'id' || k === 'group') return list.sort((a, b) => dir * String(a[k]).localeCompare(String(b[k])));
  return list.sort((a, b) => dir * ((fin(a[k]) ? a[k] : -1) - (fin(b[k]) ? b[k] : -1)) || a.id.localeCompare(b.id));
}
function renderOverview(){
  if (LIVE_SORT.includes(S.sort) && !sortFrozen) sortFrozen = {at: freshAt(), rank: new Map(sortHosts(HOSTS.slice()).map((h, i) => [h.id, i]))};
  const rows = sortFrozen ? HOSTS.filter(inScope).sort((a, b) => (sortFrozen.rank.get(a.id) ?? 1e9) - (sortFrozen.rank.get(b.id) ?? 1e9)) : sortHosts(HOSTS.filter(inScope));
  const {avg, egress} = fleetKpi(rows);
  const cnt = st => rows.filter(h => h.status === st).length;
  const stats = [['Hosts', rows.length, '', '', ''], ['Healthy', cnt('ok'), '', '', ''], ['Warning', cnt('warn'), '', 'warn', ''], ['Down', cnt('crit'), '', 'crit', ''], ['Avg CPU', avg ?? '—', avg == null ? '' : '%', '', 'ov-avg'], ['Egress', egress ?? '—', egress == null ? '' : 'Mb/s', '', 'ov-egress']];
  /* A live sort keeps its row order from the moment it was made, so values can drift out of order: the header then says
     "other", and the caption says what the order is and as of when (A6, N12). */
  const col = (key, label, r) => `<th class="${r ? 'r' : ''}" ${S.sort === key ? `aria-sort="${sortFrozen ? 'other' : S.dir === 'asc' ? 'ascending' : 'descending'}"` : ''}><button data-act="sort" data-arg="${key}">${label}${S.sort === key ? (S.dir === 'asc' ? I.caretUp : I.caret).replace('<svg', '<svg width="10" height="10"') : ''}</button></th>`;
  const sortAt = sortFrozen ? fmtT(sortFrozen.at).slice(0, 8) : '';   // to the second: sorting again in the same minute still visibly changes it
  const SORT_NAME = {id: 'host name', group: 'group', cpu: 'CPU', mem: 'memory', disk: 'disk', load: 'load', net: 'network'};
  const caption = S.sort === 'sev' ? 'Hosts by status: down first, then warning, then healthy' : `Hosts by ${SORT_NAME[S.sort]}, ${(S.sort === 'id' || S.sort === 'group') === (S.dir === 'asc') ? (S.sort === 'id' || S.sort === 'group' ? 'A to Z' : 'highest first') : (S.sort === 'id' || S.sort === 'group' ? 'Z to A' : 'lowest first')}${sortFrozen ? `, as of ${sortAt}` : ''}`;
  const hoverId = new URLSearchParams(location.search).get('hover');
  if (!rows.length) return `
    <div class="strip">${stats.map(s => `<div class="stat"><div class="l">${s[3] ? ICON[s[3]] : ''}${s[0]}</div><div class="v mono">${s[1]}</div></div>`).join('')}</div>
    <div class="empty-page"><div class="empty-card"><div class="ic">${I.server}</div><h2>No hosts in ${esc(scopeName(S.scope))}</h2><p>Install the lightweight agent on a VPS or home server with one command. It reports here automatically and creates an external ping check.</p><div style="margin-top:16px;display:flex;justify-content:center"><button class="ghost primary btn" data-act="addhost">${I.plus}Add host</button></div></div></div>`;
  const evRows = RECENT.filter(l => inScope(byId(l[2])));
  return `
    <div class="strip">${stats.map(s => `<div class="stat"><div class="l">${s[3] ? ICON[s[3]] : ''}${s[0]}</div><div class="v mono ${s[3] && s[1] ? s[3] : ''}"><span class="dr" ${s[4] ? `data-live="${s[4]}"` : ''}>${s[1]}</span>${s[2] ? `<small>${s[2]}</small>` : ''}</div></div>`).join('')}</div>
    <div class="tablewrap"><table class="grid"><caption class="sr">${caption}</caption>
      <thead><tr>${col('id','Host').replace('</button></th>', `</button>${sortAt ? `<button class="sort-at" data-act="resort" title="Row order is from ${sortAt}${readOnly() ? ', the cached snapshot' : ''}, so rows don't move while values update. Click to sort again with current values."><span class="sa-w">sorted </span>at <span class="mono">${sortAt}</span></button>` : ''}</th>`)}${col('group','Group')}<th><button tabindex="-1">Region</button></th>${col('cpu','CPU',1)}${col('mem','Memory',1)}${col('disk','Disk',1)}${col('load','Load 15m',1)}${col('net','Net',1)}<th class="r"><button tabindex="-1">Uptime</button></th><th><button tabindex="-1">CPU · 24h</button></th></tr></thead>
      <tbody>${rows.map(h => `<tr class="row ${h.id === hoverId ? 'is-hover' : ''}" data-act="open" data-arg="${esc(h.id)}" tabindex="-1">
        <td><span class="hn">${sicon(h.status)}<span class="hn-t" title="${esc(h.id)}">${esc(shortHost(h.id))}</span></span></td>
        <td class="mu"><span class="cl" title="${esc(h.group)}">${esc(h.group)}</span></td><td class="mu">${esc(h.region.split(' · ')[0])}</td>
        ${h.cpu == null ? `<td colspan="6" class="downmsg"><span class="nohb">${I.pulse}No heartbeat · 7 min<span class="sep"></span><span class="last">last report <span class="mono">13:55:02</span></span></span></td>` : `
        <td class="r">${heat(h.cpu, 70, 85, 'h-cpu-' + h.id)}</td><td class="r">${heat(h.mem, 75, 90, 'h-mem-' + h.id)}</td><td class="r">${heat(h.disk, 75, 85)}</td>
        <td class="r"><span class="${loadCls(h)}" data-live="h-load-${esc(h.id)}">${fNum(h.load, 2)}</span></td>
        <td class="r mono"><span class="netv" data-live="h-net-${esc(h.id)}">${fMbps(h.net)}</span></td><td class="r mono mu">${esc(h.uptime)}</td>`}
        <td class="spark-cell">${h.cpu == null ? `<svg class="sp" viewBox="0 0 150 22" width="150" height="22" aria-hidden="true"><path d="M0,14L104,14" style="stroke:var(--accent)" stroke-opacity=".35" stroke-width="1.5" fill="none"/><path d="M104,14L150,14" style="stroke:var(--crit)" stroke-width="1.5" stroke-dasharray="2 3" fill="none"/></svg>` : spark(series(h.id + 'g', 40, h.cpu, 10, {rise: h.status === 'warn' ? 16 : 3}), h.cpu >= 85 ? 'var(--warn)' : 'var(--c-cpu)', {w: 150, h: 22, fill: false, width: 1.5, cls: 'sp'})}<span class="chev">${I.chev}</span></td>
      </tr>`).join('')}</tbody></table></div>
    ${evRows.length ? `<section class="logs"><header><b>Event stream</b><span>last 2 minutes · ${esc(S.scope === 'All' ? 'all hosts' : S.scope)}</span></header>
      ${evRows.map(l => `<div class="log mono"><span class="t">${esc(l[0])}</span><span class="lv-${esc(l[1].toLowerCase())}">${esc(l[1])}</span><span class="mu">${esc(l[2])}</span><span>${esc(l[3])}</span></div>`).join('')}
    </section>` : ''}`;
}

