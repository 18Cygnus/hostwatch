const INC_PAGE = 50;
const INB = {q: '', typed: '', want: INC_PAGE, follow: null, timer: 0, scroll: 0, hash: ''};
const STEP_WANT = new Map(), MOVING = new Set(), SHIFTED = new Set(), SETTLE_MS = 600, SKELETON_MS = 250;
let HUB_INC = null;

const groupIdOf = name => name === 'All' ? '' : [...STORE.state.hosts.values()].find(h => h.group.name === name)?.group.id ?? '';
const listBase = () => `${S.tab}|${groupIdOf(S.scope)}|${INB.q}`;
function listOf(list){
  if (!list?.shared) return list;
  const {counts, items} = STORE.state.incidents;
  return {...list, counts, items: items.filter(i => i.status === 'open').slice(0, list.want), more: counts.open > list.want};
}

async function readList(get, base, want){
  const [status, group_id, q] = [S.tab, groupIdOf(S.scope), INB.q], scope = group_id && {group_id};
  const rows = async () => {
    const items = [];
    let cursor = '';
    do {
      const page = await get(`/incidents?${new URLSearchParams({status, limit: Math.min(200, want - items.length), ...scope, ...q && {q}, ...cursor && {cursor}})}`);
      items.push(...page.items);
      cursor = page.next_cursor;
    } while (cursor && items.length < want);
    return {items, more: !!cursor};
  };
  const [list, counts] = await Promise.all([rows(), get(`/incidents/summary?${new URLSearchParams(scope || {})}`)]);
  return {base, want, counts, ...list};
}
async function readDetail(get, id){
  if (!id.startsWith('inc_')) return {id, gone: true};
  try { return {...await get(`/incidents/${encodeURIComponent(id)}`), id}; }
  catch (error) {
    if (error.status === 404) return {id, gone: true};
    throw error;
  }
}
function incidentsData(){
  const id = S.inc, base = listBase(), want = INB.want;
  return {key: `incidents/${base}|${want}/${id}`, keep: 'incidents', own: HUB_INC?.list.base !== base ? undefined : HUB_INC.detail?.id === id ? [] : ['detail'], everyMs: 60000,
    stale: (name, body) => name === 'incident.changed' ? [...body.change === 'updated' && !body.check_id ? [] : ['list'], ...body.incident_id === id ? ['detail'] : []] : name === 'host.updated' && body.edited && ['list', 'detail'],
    load: async (get, had, due) => {
      const fresh = part => due.has('all') || due.has(part);
      const list = base === 'open||' && want <= 200 && STORE.state.incidents ? {base, want, shared: true}
        : had?.list.base === base && had.list.want === want && !fresh('list') ? had.list : await readList(get, base, want);
      const pick = id ?? listOf(list).items[0]?.id;
      const detail = !pick ? null : had?.detail?.id === pick && !fresh('detail') ? had.detail : await readDetail(get, pick).catch(error => { if (base === listBase()) HUB_INC = {list, detail: HUB_INC?.detail}; throw error; });
      return {list, detail};
    }};
}

function incidentRow(i){
  return {id: i.id, status: i.status, sev: i.severity, title: i.title, host: i.host?.id, subject: i.check?.name || i.host?.name || 'This hub', isHost: !i.check && !!i.host, held: i.status !== 'resolved' && heldFor(incidentTarget(i)),
    city: STORE.state.hosts.get(i.host?.id)?.region ?? '', get ago(){ return agoOf(i.resolved_at ?? i.reopened_at ?? i.opened_at); }};
}
function holdMoved({id, status}){
  const seen = `${id} ${status}`, moved = INB.seen !== seen && INB.seen?.startsWith(`${id} `);
  INB.seen = seen;
  if (!moved) return;
  SHIFTED.add(id);
  setTimeout(() => { SHIFTED.delete(id); render(); }, SETTLE_MS);
}
function paintIncidents(s){
  if (!s.me){ HUB_INC = null; STEP_WANT.clear(); Object.assign(INB, {q: '', typed: '', want: INC_PAGE, guess: null}); }
  else if (s.screen?.key.startsWith('incidents/') && s.screen.data) HUB_INC = s.screen.data;
  const detail = HUB_INC?.detail;
  if (detail?.incident && detail.id === S.inc) holdMoved(detail.incident);
  if (s.screen?.data && !s.screen.last && detail && INB.follow === detail.id){
    INB.follow = null;
    if (detail.incident){
      S.backTab ||= S.tab; S.tab = detail.incident.status;
      const group = STORE.state.hosts.get(detail.incident.host?.id)?.group.name;
      if (group && S.scope !== 'All' && group !== S.scope) S.scope = 'All';
    }
  }
  if (S.route === 'incidents' && s.phase === 'ready' && S.scope !== 'All' && !groupIdOf(S.scope)) S.scope = 'All';
  if (INB.guess && s.screen?.data && !s.screen.error && s.screen.last === undefined){
    if (S.inc === INB.guess && !listOf(HUB_INC.list).items.some(i => i.id === S.inc)) S.inc = null;
    INB.guess = null;
  }
  if (S.route === 'incidents' && !S.inc && HUB_INC?.list.base === listBase()){
    S.inc = listOf(HUB_INC.list).items[0]?.id ?? null;
    INB.guess = s.screen?.last ? S.inc : null;
  }
  const shown = new Map((s.incidents?.items ?? []).map(i => [i.id, i]));
  if (S.route === 'incidents' && detail?.incident) shown.set(detail.id, detail.incident);
  INC.splice(0, INC.length, ...[...shown.values()].map(incidentRow));
}
const hubRows = () => [...(listOf(HUB_INC?.list)?.items ?? []).map(incidentRow), ...INC];
function hubLabel(){
  const row = INC.find(i => i.id === S.inc);
  return html`<span class="${row?.isHost ? 'mono' : ''}">${row?.subject ?? ''}</span>`;
}

function holdRows(){
  const view = document.getElementById('view'), scroller = () => isMobile() ? view : view.querySelector('.ilist');
  const rows = () => [...view.querySelectorAll('.inbox .inc')], of = () => view.querySelector('.ilist')?.dataset.of, shown = of();
  if (!scroller()?.scrollTop) return null;
  const edge = scroller().getBoundingClientRect().top;
  const seen = rows().map(row => [row.dataset.arg, row.getBoundingClientRect()]).filter(([, box]) => box.height && box.bottom > edge);
  return () => {
    if (of() !== shown) return;
    for (const [id, box] of seen){
      const row = rows().find(r => r.dataset.arg === id);
      if (row){ scroller().scrollTop += row.getBoundingClientRect().top - box.top; return; }
    }
  };
}
function hubRouteIncident(id){
  if (id) INB.guess = null;
  if (!id && S.backTab){ S.tab = S.backTab; S.backTab = null; }
  const view = document.getElementById('view');
  if (id && (id !== S.inc || !mIncOpen || enterInc)){
    INB.follow = view.querySelector(`.inbox [data-arg="${CSS.escape(id)}"]`) ? null : id;
    if (isMobile()){ if (view.querySelector('.split2:not(.m-story)')) INB.scroll = view.scrollTop; queueMicrotask(() => view.scrollTop = 0); }
    S.inc = id; mIncOpen = true;
  } else if (!id && view.querySelector('.split2.m-story')) queueMicrotask(() => view.scrollTop = INB.scroll);
  LAST.incidents = '#/incidents' + (S.inc ? '/' + S.inc : '');
  INB.hash = location.hash;
}

const hubWhen = iso => {
  const at = Date.parse(iso), date = dayText(at, {year: 'numeric'}), today = dayText(hubNow(), {year: 'numeric'});
  return `${date === today ? '' : `${date.slice(-4) === today.slice(-4) ? date.slice(0, -5) : date}, `}${clockText(at, hubZone()).slice(0, 5)}`;
};
const stamp = iso => `${hubWhen(iso)} ${ZONE}`;
const CLOSED_BY = {
  host_deleted: 'the host was deleted', check_deleted: 'the check was deleted', host_paused: 'the host was paused', check_paused: 'the check was paused',
  rule_disabled: 'the alert rule was switched off', rule_deleted: 'the alert rule was deleted', out_of_scope: 'the alert rule no longer covers it',
};
const RECOVERED = {
  host_offline: i => i.host && `${i.host.name} reported again`,
  check_failing: i => i.check && `${i.check.name} passed again`,
  metric_threshold: i => METRIC_WORDS[i.metric_key] && `${METRIC_WORDS[i.metric_key]} came back within its limit`,
};
const closedText = i => i.resolve_reason === 'recovered' && i.rule.kind === 'disk_forecast' ? 'Closed because the disk is no longer filling up.'
  : i.resolve_reason === 'recovered' ? `Recovered: ${RECOVERED[i.rule.kind]?.(i) || 'the alert condition no longer held'}.`
  : i.resolve_reason === 'manual' ? `Resolved by ${i.resolved_by?.display_name ?? 'hand'}.`
  : i.resolve_reason === 'out_of_scope' && i.lede?.endsWith('so this alert is closed. If it comes back full, you get a new one.') ? 'Closed because the disk was not reported for 24 hours.'
  : CLOSED_BY[i.resolve_reason] ? `Closed because ${CLOSED_BY[i.resolve_reason]}.` : 'Closed.';

function hubChartHTML(chart, incident){
  if (!chart) return '';
  const W = 760, H = 130, percent = ['cpu', 'disk', 'mem_available'].includes(incident.metric_key), threshold = chart.threshold;
  const max = percent ? 100 : Math.max(1, ...chart.values.filter(fin), threshold ?? 0) * 1.15;
  const from = Date.parse(chart.from), to = Date.parse(chart.to), zone = hubZone();
  const breach = Math.min(W, Math.max(0, (Date.parse(chart.breached_at) - from) / (chart.step_seconds * 1000) / (chart.values.length - 1) * W));
  const zoneInk = incident.severity === 'crit' ? 'var(--crit)' : 'var(--warn)';
  const note = [chart.note, percent && threshold != null ? `Alert ${incident.metric_key === 'mem_available' ? 'under' : 'above'} ${threshold}%` : ''].filter(Boolean).join(' · ');
  const ticks = [0, 1, 2, 3, 4].map(n => n === 4 && to >= hubNow() - chart.step_seconds * 1000 ? 'now' : !n ? hubWhen(chart.from) : clockText(from + (to - from) * n / 4, zone).slice(0, 5));
  const head = html`<div class="row"><h3>${chart.metric_label}</h3><span class="note">${note}</span></div>`;
  if (chart.values.filter(fin).length < 2) return html`<div class="chart">${head}<p class="mu">Too few results yet to draw a line.</p></div>`;
  return html`<div class="chart">${head}
    <svg viewBox="0 0 ${W} ${H}" width="100%" height="${H}" preserveAspectRatio="none" aria-label="${chart.metric_label}">
      ${incident.status !== 'resolved' ? html`<rect data-m-fade x="${breach.toFixed(0)}" y="0" width="${(W - breach).toFixed(0)}" height="${H}" style="fill:${zoneInk};opacity:.08"/>` : ''}
      ${threshold != null ? html`<line data-m-fade x1="0" x2="${W}" y1="${(H - threshold / max * H).toFixed(0)}" y2="${(H - threshold / max * H).toFixed(0)}" style="stroke:${zoneInk}" stroke-dasharray="4 4" vector-effect="non-scaling-stroke" opacity=".7"/>` : ''}
      <g class="draw"><path data-m="inc-area" d="${areaPath(chart.values, W, H, max)}" style="fill:var(--text);opacity:.04"/>
      <path data-m="inc-line" d="${linePath(chart.values, W, H, max)}" fill="none" style="stroke:var(--text)" stroke-width="1.75" vector-effect="non-scaling-stroke" stroke-linejoin="round" stroke-linecap="round"/></g></svg>
    <div class="xaxis mono">${ticks.map(t => html`<span>${t}</span>`)}</div></div>`;
}
const tickedSteps = detail => detail.runbook_steps.map((_, n) => STEP_WANT.get(`${detail.id}/${n}`) ?? detail.checked_steps.includes(n));
const commandsHTML = text => text.split(/`([^`]+)`/).map((t, i) => i % 2 ? html`<button class="cmd" data-act="copycmd" data-arg="${t}" title="Copy"><code>${t}</code></button>` : t);
function runbookHTML(detail){
  const ticked = tickedSteps(detail), held = readOnly() ? html`aria-disabled="true" title="${RO_WHY}"` : '';
  let n = 0;
  const lines = detail.runbook.split('\n').map(line => {
    if (!line.startsWith('- ')) return line.trim() ? html`<p class="rb-p">${stepHTML(line)}</p>` : '';
    const at = n++, box = html`<span class="box"><span class="n num">${at + 1}</span>${I.check}</span>`;
    const tick = CAN_WRITE ? html`<button class="step-tick" role="checkbox" aria-checked="${ticked[at]}" aria-labelledby="step-${at}" data-act="check" data-arg="${at}" ${held}>${box}</button>`
      : html`<span class="step-tick" role="checkbox" aria-readonly="true" aria-checked="${ticked[at]}" aria-labelledby="step-${at}">${box}</span>`;
    return html`<div class="step">${tick}<span class="s" id="step-${at}">${commandsHTML(line.slice(2))}</span></div>`;
  });
  return detail.runbook.trim() ? lines : html`<p class="mu p-soon">This rule has no runbook.</p>`;
}
const fact = (label, value, mono) => html`<div class="fact"><div class="l">${label}</div><div class="v${mono ? ' mono' : ''}">${value}</div></div>`;
const factLink = (act, arg, text) => html`<button class="hostlink" data-act="${act}" data-arg="${arg}">${text}${I.arrow}</button>`;
function incidentActionsHTML(detail){
  const i = detail.incident, steps = detail.runbook_steps.length;
  const done = steps ? `${tickedSteps(detail).filter(Boolean).length} of ${steps} steps done` : '';
  const who = i.status === 'resolved' ? closedText(i) : [i.status === 'ack' && `Acknowledged by ${i.acked_by?.display_name ?? 'an admin'}`, done].filter(Boolean).join(' · ');
  const button = (to, kind, label) => html`<button class="${kind} btn" data-act="move" data-arg="${to}" ${MOVING.has(i.id) || SHIFTED.has(i.id) ? html`data-held="1" aria-disabled="true" aria-busy="true"` : ''}>${label}</button>`;
  const mute = muteButtonHTML('incident', i.id, {cls: 'sec-btn'}), muted = incidentHeldText(detail);
  const buttons = !CAN_WRITE ? '' : i.status === 'resolved' ? button('open', 'sec-btn', 'Reopen')
    : i.status === 'open' ? [button('ack', 'pri-btn', 'Acknowledge'), mute, button('resolved', 'sec-btn', 'Mark resolved')] : [mute, button('resolved', 'pri-btn', 'Mark resolved')];
  return who || muted || buttons ? html`<div class="actbar"><span class="who">${muted ? html`<span class="held">${muted}</span>` : ''}${who}</span><div class="btns steady">${buttons}</div></div>` : '';
}
function detailHTML(detail){
  const i = detail.incident, row = incidentRow(i), [cls, label] = sevOf(row);
  const host = i.host && STORE.state.hosts.get(i.host.id), where = host && [host.region, host.provider].filter(Boolean).join(' · ');
  return html`<div class="doc inc-live">
      <div class="kicker"><span class="sevline ${cls}">${sevIcon(row)}${label}</span>${[['Opened', i.opened_at], ['Reopened', i.reopened_at], ['Resolved', i.resolved_at]].filter(([, at]) => at).map(([word, at], n, all) => html`<span>${word} ${stamp(at)}${n === all.length - 1 ? html` · <span data-inc-ago="${i.id}">${row.ago}</span>` : ''}</span>`)}${i.in_maintenance ? html`<span>During maintenance</span>` : ''}</div>
      <h1>${i.title}</h1><p class="lede">${i.lede}</p>
      <div class="facts">
        ${i.host ? fact('Host', host ? factLink('tohost', i.host.id, i.host.name) : `${i.host.name} (deleted)`) : ''}
        ${i.check ? fact('Check', i.resolve_reason === 'check_deleted' ? `${i.check.name} (deleted)` : PENDING.has('uptime') ? i.check.name : factLink('inccheck', i.check.id, i.check.name)) : ''}
        ${host?.address ? fact('Address', host.address, true) : ''}
        ${where ? fact('Where', where) : ''}
        ${fact('Alert rule', i.rule.id ? factLink('incrule', i.rule.id, CAN_WRITE ? 'Edit rule' : 'View rule') : `${i.rule.name} (deleted)`)}</div>
      ${hubChartHTML(detail.chart, i)}
      <div class="cols">
        <div class="block"><h3>Runbook</h3>${runbookHTML(detail)}${i.rule.kind === 'backup_stale' && offers('backups') ? html`<p class="a-dest">${factLink('nav', 'backups', 'Open Backups')}</p>` : ''}</div>
        <div class="block"><h3>Timeline</h3><div class="tl">${timelineRows(detail.timeline).map(e => html`<div class="tli ${e.hot ? 'hot' : ''}"><time class="mono">${hubWhen(e.ts)}</time>${e.text}</div>`)}</div>${detail.timeline_truncated ? html`<p class="mu">Some events between the opening and the latest ones are not shown.</p>` : ''}</div>
      </div></div>${incidentActionsHTML(detail)}`;
}
const incBars = (...sizes) => sizes.map(([height, width]) => html`<i class="sk-b" style="height:${height}px;width:${width}%"></i>`);
function staleHTML(){
  const error = STORE.state.screen?.error ?? (HUB_INC?.list.shared ? STORE.state.error : null);
  return error && STORE.state.connection !== 'offline' ? html`<p class="mu u-none">Not up to date. ${error.message} Trying again.</p>` : '';
}
function switching(){
  const want = `${listBase()}/${S.inc}`;
  if (INB.shows !== want){ INB.shows = want; INB.since = Date.now(); setTimeout(render, SKELETON_MS); }
  return !STORE.state.screen?.error && Date.now() - INB.since < SKELETON_MS;
}
function hubStoryHTML(waits, none){
  const error = STORE.state.screen?.error, detail = HUB_INC?.detail;
  const waiting = () => error ? html`<p class="mu u-none">${error.message} Trying again.</p>` : html`<div class="doc sk-page" aria-busy="true" aria-label="Loading">${incBars([12, 18], [24, 52], [14, 86], [14, 70], [160, 100])}</div>`;
  const old = () => waits && detail?.incident && !isMobile() ? detailHTML(detail) : waiting();
  if (!S.inc){
    if (HUB_INC?.list.base !== listBase() && !none) return old();
    const reporting = HOSTS.filter(h => inScope(h) && !h.noData).length;
    return emptyHTML(INB.q ? 'No incident title matches' : 'Nothing here right now', `${reporting} ${reporting === 1 ? 'host is' : 'hosts are'} reporting. Pick another tab to see the rest.`);
  }
  if (detail?.id !== S.inc) return old();
  if (detail.gone) return emptyHTML('This incident is not here', 'Resolved incidents are removed after a while. The link may also be wrong.', html`<p><button class="chart-act btn" data-act="mincback">Show incidents</button></p>`);
  return html`${mIncOpen ? staleHTML() : ''}${detailHTML(detail)}`;
}
function hubInboxHTML(waits, none){
  const list = none ? {items: []} : listOf(HUB_INC?.list);
  if (!list || !none && !waits && list.base !== listBase()) return html`<div class="sk-page" aria-busy="true" aria-label="Loading">${Array.from({length: 3}, () => html`<div class="sk-li">${incBars([13, 62], [10, 40])}</div>`)}</div>`;
  if (!list.items.length) return html`<div class="none">${INB.q ? 'No incident title matches.' : 'Nothing here.'}</div>`;
  return [list.items.map(incidentRow).map(i => inboxRowHTML(i, [i.subject, i.city].filter(Boolean).join(' · '))),
    list.more ? html`<button class="ghost btn inc-more" data-act="incmore">Show older</button>` : ''];
}
function hubIncidentsHTML(){
  LAST.incidents = '#/incidents' + (S.inc ? '/' + S.inc : '');
  const want = mIncOpen || !isMobile() ? LAST.incidents : '#/incidents';
  if (location.hash === INB.hash && want !== INB.hash) history.replaceState(null, '', INB.hash = want);
  const list = listOf(HUB_INC?.list), group = groupIdOf(S.scope), counts = list?.base.split('|')[1] === group ? list.counts : null;
  const searchable = INB.q || INB.typed || counts?.[S.tab] > INC_PAGE;
  const waits = switching(), away = list?.base !== listBase(), none = away && !INB.q && counts?.[S.tab] === 0, held = waits && !none ? html`inert` : '';
  return html`<div class="split2${mIncOpen ? ' m-story' : ''}"><div class="ilist" data-of="${listBase()}">${healthHTML()}${mutesLineHTML()}
    ${incTabsHTML(status => counts?.[status] ?? '')}
    ${searchable ? html`<label class="search inc-search">${I.search}<input id="iq" type="search" placeholder="Search incident titles" value="${INB.typed}" autocomplete="off" aria-label="Search incident titles"></label>` : ''}
    ${mIncOpen ? '' : staleHTML()}<div class="inbox" ${away ? held : ''}>${hubInboxHTML(waits, none)}</div>
  </div><div class="story" data-of="${S.inc ?? ''}" ${HUB_INC?.detail?.id === S.inc ? '' : held}>${hubStoryHTML(waits, none)}</div></div>`;
}

function keepIncident(incident){
  const s = STORE.state, {detail, list} = HUB_INC ?? {};
  const had = detail?.id === incident.id ? detail.incident : listOf(list)?.items.find(i => i.id === incident.id) ?? s.incidents?.items.find(i => i.id === incident.id);
  const replace = items => items.map(i => i.id === incident.id ? incident : i);
  const recount = counts => { if (had && had.status !== incident.status){ counts[had.status]--; counts[incident.status]++; } };
  if (detail?.id === incident.id) detail.incident = incident;
  if (list && !list.shared){ list.items = replace(list.items); recount(list.counts); }
  if (s.incidents){ s.incidents.items = replace(s.incidents.items); recount(s.incidents.counts); }
  paintIncidents(s);
}
const readIncident = id => STORE.request('GET', `/incidents/${id}`).then(detail => detail.incident, () => null);
const alreadyText = i => i.status === 'ack' ? `Already acknowledged by ${i.acked_by?.display_name ?? 'an admin'}.`
  : i.status === 'open' ? 'Already reopened.'
  : i.resolve_reason === 'manual' ? `Already resolved by ${i.resolved_by?.display_name ?? 'hand'}.` : `Already closed. ${closedText(i)}`;
const MOVES = {ack: ['acknowledge', 'Acknowledged'], resolved: ['resolve', 'Resolved'], open: ['reopen', 'Reopened']};

async function hubMove(to){
  const id = S.inc;
  if (HUB_INC?.detail?.id !== id) return;
  const [verb, done] = MOVES[to];
  MOVING.add(id); render();
  try {
    const answer = await STORE.request('POST', `/incidents/${id}/${verb}`, {});
    STORE.pull(['detail']);
    if (S.inc === id){ S.backTab ||= S.tab; S.tab = answer.status; }
    keepIncident(answer);
    const other = to === 'ack' && answer.acked_by && answer.acked_by.id !== STORE.state.me.user.id;
    toast(other ? `${answer.acked_by.display_name} had already acknowledged it.` : `${done}: ${answer.title}`);
  } catch (error) {
    const now = error.code === 'invalid_transition' ? await readIncident(id) : null;
    if (now){
      if (S.inc === id) S.tab = now.status;
      keepIncident(now);
      toast(alreadyText(now));
    } else if (error.incidentId) toast(error.message, {action: 'Open it', onAction: () => go('#/incidents/' + error.incidentId), duration: 12000});
    else toast(error.status === 404 ? 'This incident was removed.' : error.message);
  }
  const focused = document.activeElement?.closest('.actbar');
  render();
  setTimeout(() => {
    MOVING.delete(id);
    if (focused && S.inc === id) pendingFocus = '#view .actbar [data-act=move]';
    render();
  }, SETTLE_MS);
}
async function hubStep(n){
  const detail = HUB_INC?.detail;
  if (detail?.id !== S.inc) return;
  const key = `${detail.id}/${n}`, sending = STEP_WANT.has(key);
  STEP_WANT.set(key, !tickedSteps(detail)[n]);
  render();
  if (sending) return;
  try {
    let sent, answer;
    do {
      sent = STEP_WANT.get(key);
      answer = await STORE.request('PUT', `/incidents/${detail.id}/runbook/${n}`, {checked: sent});
    } while (STEP_WANT.get(key) !== sent);
    const kept = HUB_INC?.detail;
    STORE.pull(['detail']);
    if (kept?.id === detail.id) kept.checked_steps = [...kept.checked_steps.filter(x => x !== n), ...answer.checked_steps.includes(n) ? [n] : []];
  } catch (error) { showError(error); }
  STEP_WANT.delete(key);
  render();
}

const HUB_INC_ACTS = {
  move: hubMove,
  check: n => hubStep(+n),
  incrule: goRule,
  inccheck: id => { Object.assign(S, {scope: 'All', utab: 'all', utype: null}); ACT.ucheck(id); },
  incmore: () => { INB.want += INC_PAGE; render(); },
  mincback: () => {
    if (HUB_INC?.detail?.gone && HUB_INC.detail.id === S.inc) S.inc = null;
    DEMO_INC_ACTS.mincback();
  },
  tab: tab => { S.tab = tab; S.inc = S.backTab = null; INB.want = INC_PAGE; render(); },
  scope: group => {
    if (S.route === 'incidents' && group !== S.scope){ S.inc = null; mIncOpen = false; INB.want = INC_PAGE; }
    DEMO_INC_ACTS.scope(group);
  },
};
const DEMO_INC_ACTS = {};
for (const [name, hub] of Object.entries(HUB_INC_ACTS)){
  const demo = DEMO_INC_ACTS[name] = ACT[name];
  ACT[name] = arg => (DEMO ? demo : hub)(arg);
}
document.addEventListener('keydown', e => { if (!DEMO && e.repeat && e.target.dataset?.act === 'move') e.preventDefault(); }, true);
document.addEventListener('input', e => {
  if (e.target.id !== 'iq') return;
  INB.typed = e.target.value;
  clearTimeout(INB.timer);
  INB.timer = setTimeout(() => { INB.q = INB.typed.trim(); INB.want = INC_PAGE; render(); }, 300);
});
