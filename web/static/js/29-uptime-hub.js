let HUB_CHECKS = [], HUB_UPTIME = null, daysDue = 0, stay = '';
const DAYS = new Map(), RUNNING = new Set(), PAUSING = new Set(), HELD = new Map(), PAUSE_TOASTS = new Map();
const TYPE_NAMES = {http: 'HTTP', tcp: 'TCP', icmp: 'Ping'};
const CHECK_ERRORS = {
  timeout: ['timeout', 'no answer in time'],
  dns: ['DNS failed', 'the name was not found'],
  refused: ['refused', 'the connection was refused'],
  unreachable: ['unreachable', 'the address could not be reached'],
  tls: ['TLS failed', 'the secure connection failed'],
  cert_expired: ['certificate expired', 'the certificate has expired'],
  status: ['bad status', 'unexpected status'],
  keyword: ['no keyword', 'the keyword was not in the page'],
  blocked: ['blocked', 'the hub does not connect to this address'],
  internal: ['hub error', 'the hub could not run the check'],
};
const HUB_PROBLEMS = {icmp_not_permitted: 'not permitted', hub_offline: 'hub offline'}, NO_DNS = 'hub without DNS';
const INTERVALS = [[30, '30 s'], [60, '60 s'], [300, '5 min']];
const CERT_SOON_DAYS = 14;

const resultOf = c => c.last_checked_at ? c.last_result : null;
const isBlocked = c => !c.paused && resultOf(c)?.error === 'blocked';
const errorWord = r => r.error === 'status' && r.status_code ? `status ${r.status_code}` : CHECK_ERRORS[r.error]?.[0] ?? 'failed';
const errorSentence = r => r.error === 'status' && r.status_code ? `unexpected status ${r.status_code}` : r.error === 'tls' ? `${CHECK_ERRORS.tls[1]}, check the certificate` : CHECK_ERRORS[r.error]?.[1] ?? 'it failed';
const replyText = (type, r) => `${type === 'http' ? r.status_code : type === 'tcp' ? 'connected' : 'reply'} · ${fmtMs(r.latency_ms)}`;
const manualFailure = c => resultOf(c)?.ok === false && resultOf(c).trigger === 'manual';
const isAddress = target => /^(\w+:\/\/)?(\[|\d+(\.\d+){3}(?![\w.-])|[\da-f]*:[\da-f]*:)/i.test(target);
const nameless = c => c.config_error === 'hub_offline' && !!STORE.state.hub?.dns_failing_since && !isAddress(c.target);
const wordOf = c => nameless(c) ? NO_DNS : HUB_PROBLEMS[c.config_error] ?? (resultOf(c) ? resultOf(c).ok ? null : errorWord(resultOf(c)) + (manualFailure(c) ? ' on Run now' : '') : 'waiting');
function checkRow(c){
  const word = wordOf(c);
  return {id: c.id, name: c.name, type: TYPE_NAMES[c.type] ?? c.type, target: c.target, host: c.host?.id ?? null, group: c.group.name, st: c.config_error && !c.paused ? 'pending' : c.status, paused: c.paused, word, ms: word ? null : resultOf(c).latency_ms, api: c};
}
const inTab = (c, tab = S.utab) => tab === 'failing' ? !c.paused && cFails(c) : tab === 'slow' ? c.st === 'warn' : tab === 'paused' ? c.paused : true;
const filterOf = id => [id, S.scope, S.utab, S.utype].join();
function shownRows(rows){
  const list = rows.filter(c => cInScope(c) && (inTab(c) && ofType(c) || c.id === S.check && stay === filterOf(c.id)));
  return groupsOf(list).flatMap(g => list.filter(c => c.group === g));
}
function pickedRow(rows){
  const list = shownRows(rows);
  return list.find(c => c.id === S.check) ?? list[0] ?? null;
}
const summaryKey = rows => {
  const group = S.scope === 'All' ? '' : rows.find(cInScope)?.api.group.id;
  return group == null ? null : `range=${S.urange}${group && `&group_id=${group}`}`;
};
const orNull = promise => promise.catch(error => { if (error.status === 404) return null; throw error; });

function uptimeData(){
  return {key: `uptime/${S.urange}/${S.scope}/${S.check}`, keep: 'uptime', own: ['summary', 'detail', 'series', 'incidents', 'updates'], everyMs: 60000, gapMs: 2000,
    stale: (name, body) => {
      if (name === 'check.updated') return ['list', ...(body.check_id === S.check ? ['detail'] : []), ...(HUB_CHECKS.find(c => c.id === body.check_id)?.status === body.status ? [] : ['summary'])];
      if (name === 'incident.changed') return ['incidents', 'summary'];
      return name === 'host.deleted' || name === 'host.updated' && body.edited ? ['list', 'detail'] : false;
    },
    load: async (get, had, due) => {
      const fresh = part => !had || due.has('all') || due.has(part);
      const list = fresh('list') ? await pages(get, '/checks') : had.list;
      const rows = list.map(checkRow), id = pickedRow(rows)?.id, key = summaryKey(rows);
      const own = (part, held, ask) => id ? !fresh(part) && held?.id === id ? held : ask().then(body => body && {id, ...body}) : null;
      const [sparks, summary, detail, series, incidents, updates] = await Promise.all([
        fresh('sparks') ? get('/checks/sparklines?points=40') : had.sparks,
        !key ? null : !fresh('summary') && had.summary?.key === key ? had.summary : get(`/checks/summary?${key}`).then(body => ({key, ...body})),
        own('detail', had?.detail, () => orNull(get(`/checks/${id}`))),
        own('detail', had?.series, () => orNull(get(`/checks/${id}/series?range=24h`))),
        own('incidents', had?.incidents, () => get(`/incidents?check_id=${id}&limit=20`)),
        CAN_WRITE ? own('detail', had?.updates, () => get(`/audit-events?target_type=check&target_id=${id}&action=check.update&limit=100`)) : null,
      ]);
      if (detail) keepDays(detail.check, detail.history_90d);
      return {list, sparks, summary, detail, series, incidents, updates};
    }};
}
function paintUptime(s){
  if (!s.me){ HUB_CHECKS = []; HUB_UPTIME = null; DAYS.clear(); HELD.clear(); daysDue = 0; }
  else if (s.screen?.data && s.screen.key.startsWith('uptime/')){ HUB_UPTIME = s.screen.data; if (!s.screen.last) HUB_CHECKS = HUB_UPTIME.list; }
  else if (s.screen?.data && !s.screen.last && s.screen.key.startsWith('host/')) HUB_CHECKS = [...HUB_CHECKS.filter(c => c.host?.id !== s.screen.key.split('/')[1]), ...s.screen.data.checks];
  listRows();
  if (s.phase === 'ready') fillDays();
}
const listRows = () => CHECKS.splice(0, CHECKS.length, ...HUB_CHECKS.map(checkRow));
function keepCheck(saved){
  const old = HUB_CHECKS.find(c => c.id === saved.id);
  old ? Object.assign(old, saved) : HUB_CHECKS.push(saved);
  listRows();
}
const readChecksAgain = () => STORE.pull(['list', 'detail', 'summary']);
async function hubPaletteChecks(){
  const list = await pages(hubGet, '/checks').catch(() => null);
  if (!list || list.map(c => c.id + c.status).join() === CHECKS.map(c => c.id + c.st).join()) return;
  HUB_CHECKS = list;
  listRows();
  const input = document.getElementById('cmdk-q');
  if (input) renderCmdkList(input.value);
}

const failedNow = c => resultOf(c)?.ok === false && resultOf(c).trigger === 'scheduled';
const keepDays = (c, days) => DAYS.set(c.id, {at: Date.now(), status: c.status, failed: failedNow(c), days});
function daysAreOld(c){
  const known = DAYS.get(c.id);
  return !known || Date.now() - known.at > 600000 || known.status !== c.status || !known.failed && failedNow(c) && known.days?.at(-1)?.state === 'ok';
}
async function fillDays(){
  if (Date.now() < daysDue || S.route !== 'uptime' || STORE.state.connection === 'offline' || !CHECKS.some(c => cInScope(c) && daysAreOld(c.api))) return;
  daysDue = Infinity;
  let next = 10000;
  try {
    for (const c of await pages(hubGet, '/checks?include=history_90d')) keepDays(c, c.history_90d);
    for (const cell of document.querySelectorAll('.urow .u-90')) setHTML(cell, dayBar(cell.parentElement.dataset.arg));
  } catch (error) {
    next = error.status === 429 ? (error.retryAfter || 60) * 1000 : 30000;
  }
  daysDue = Date.now() + next;
}
function dayBar(id, at = ''){
  const days = DAYS.get(id)?.days ?? [], x0 = (90 - days.length) * 3, runs = [];
  days.forEach(({state}, i) => {
    const last = runs.at(-1);
    state === 'ok' && last?.state === 'ok' ? last.n++ : runs.push({state, x: x0 + i * 3, n: 1});
  });
  const count = state => days.filter(d => d.state === state).length;
  const down = count('down'), partial = count('partial'), blank = count('no_data');
  const said = !days.length ? 'not loaded yet' : [down && `${down} ${down === 1 ? 'day' : 'days'} down`, partial && `${partial} with some failures`, blank && `${blank} without data`].filter(Boolean).join(', ') || 'no failures';
  const mark = ({state, x, n}) => state === 'ok' ? html`<rect class="d-run" x="${x}" width="${n * 3}" height="16" fill="url(#tk${at}-${id})"/>`
    : state === 'down' ? html`<rect class="d-crit" x="${x}" width="2" height="16" rx="1"/>`
    : state === 'partial' ? html`<rect class="d-warn" x="${x}" y="8" width="2" height="8" rx="1"/>`
    : html`<rect class="d-none" x="${x}" y="13" width="2" height="3" rx="1" style="fill:var(--line-2)"/>`;
  return html`<span class="b90"><svg viewBox="0 0 269 16" preserveAspectRatio="none" role="img" aria-label="Last 90 days: ${said}"><defs><pattern id="tk${at}-${id}" width="3" height="16" patternUnits="userSpaceOnUse"><rect width="2" height="16" rx="1" class="d-ok"/></pattern></defs>${runs.map(mark)}</svg></span>`;
}

function checkedText(c){
  if (c.paused) return 'Paused';
  if (!c.last_checked_at) return 'not yet';
  const seconds = Math.max(0, (hubNow() - Date.parse(c.last_checked_at)) / 1000);
  return seconds < 10 ? 'just now' : seconds < 60 ? `${Math.floor(seconds)} s ago` : agoOf(c.last_checked_at);
}
function resultTime(iso){
  const at = Date.parse(iso), day = dayText(at);
  return `${day === dayText(hubNow()) ? '' : `${day} `}${clockText(at, hubZone())}`;
}
const unsetIcon = html`<svg class="si warn" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" aria-label="Not checked"><circle cx="12" cy="12" r="9" stroke-dasharray="4 3.1"/><path d="M12 8v5M12 16h.01"/></svg>`;
const warnIcon = label => html`<svg class="si warn" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round" aria-label="${label}"><path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"/><path d="M12 9.5v4M12 17h.01"/></svg>`;
function checkIcon(c){
  if (c.paused) return html`<span class="si a-mute" aria-label="Paused">${I.pause}</span>`;
  if (c.api.config_error) return unsetIcon;
  if (isBlocked(c.api)) return warnIcon('Not allowed');
  if (c.st === 'crit') return ICON.crit;
  if (c.st === 'warn') return warnIcon('Slow');
  return html`<span class="si"><span class="sr">${c.st === 'ok' ? 'Up' : 'Waiting'}</span></span>`;
}
function responseHTML(c){
  if (c.paused) return html`<span class="u-flat">paused</span>`;
  if (c.word){
    const tone = c.api.config_error || isBlocked(c.api) ? 'warn-ink' : c.word === 'waiting' || manualFailure(c.api) ? 'mu' : 'crit-ink';
    return html`<span class="u-flat">—</span><span class="${tone}">${c.word}</span>`;
  }
  const values = HUB_UPTIME.sparks?.checks[c.id] ?? [], known = values.filter(fin), top = Math.max(Math.max(...known) * 1.1, (median(known) || 1) * 2.5);
  return html`${known.length ? spark(values.map(v => fin(v) ? v / top * 100 : null), c.st === 'warn' ? 'var(--warn)' : 'var(--faint)', {w: 76, h: 22, fill: false, width: 1.5, cls: 'u-sp'}) : html`<span class="u-flat">—</span>`}<span class="mono u-ms">${fmtMs(c.ms)}</span>`;
}
function checkRowHTML(c){
  const current = c.id === S.check, failing = cFails(c) && !c.paused && !isBlocked(c.api);
  return html`<button class="urow btn" data-act="ucheck" data-arg="${c.id}" ${current ? html`aria-current="true"` : ''} tabindex="${current ? 0 : -1}" style="${c.paused ? 'opacity:.65' : ''}">
    <span class="u-name">${checkIcon(c)}<span><b title="${c.name}">${c.name}</b><span class="mono" title="${c.type} · ${c.target}">${c.type} · ${c.target.replace(/^http:\/\//, '')}</span></span></span>
    <span class="u-resp">${responseHTML(c)}</span>
    <span class="u-90">${dayBar(c.id)}</span>
    <span class="u-up mono ${failing ? 'crit-ink' : ''}">${fmtUp(c.api.uptime[`pct_${S.urange}`])}</span>
    <span class="u-last ${failing ? 'crit-ink' : ''}" data-live="uc-last-${c.id}">${checkedText(c.api)}</span>
  </button>`;
}

const PING_STEPS = html`<div class="m-info">With systemd, run on the hub’s machine:${commandBox(`echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-hostwatch-ping.conf
sudo sysctl --system`)}With Docker Compose, add this to the hub service in compose.yaml:${commandBox(`sysctls:
  net.ipv4.ping_group_range: "0 2147483647"`)}Then run:${commandBox('docker compose up -d')}</div>`;
const certExpired = c => resultOf(c)?.error === 'cert_expired' || c.tls_days_left < 0;
function certNotice(c){
  if (certExpired(c)) return html`<div class="m-warn">The certificate has expired. Renew it on the server that answers this address.</div>`;
  const days = c.tls_days_left;
  if (days == null || days > CERT_SOON_DAYS) return '';
  return html`<div class="m-warn">The certificate expires ${days === 0 ? 'today' : `in ${days} ${days === 1 ? 'day' : 'days'}`}. Renew it on the server that answers this address.</div>`;
}
function noticesHTML(c){
  if (c.config_error === 'icmp_not_permitted') return [html`<div class="m-warn"><b>Ping is not allowed on the hub’s machine.</b> The target may well be up: the hub cannot send the ping that would tell.</div>`, PING_STEPS];
  if (nameless(c)) return html`<div class="m-warn"><b>The hub cannot look up names,</b> so this check is not judged and the target is not counted as down. Check the DNS of the machine the hub runs on.</div>`;
  if (c.config_error === 'hub_offline') return html`<div class="m-warn"><b>The hub has no internet,</b> so this check is not judged and the target is not counted as down. Check the hub’s network and its internet line.</div>`;
  if (isBlocked(c)) return html`<div class="m-warn"><b>The hub does not connect to the address this target points to.</b> Point the check at an address the hub may reach. ${REFUSALS.never}${STORE.state.settings?.allow_private_targets === false ? ` ${PRIVATE_NOTE}` : ''}</div>`;
  return certNotice(c);
}
function kickHTMLOf(c){
  const api = c.api;
  const state = api.paused ? html`<span class="sevline ack">Paused</span>`
    : api.config_error ? html`<span class="sevline warn">${unsetIcon}Not checked</span>`
    : isBlocked(api) ? html`<span class="sevline warn">${warnIcon('Not allowed')}Not allowed</span>`
    : api.status === 'crit' ? html`<span class="sevline crit">${ICON.crit}Down${api.state_since ? ` · ${durationText(hubNow() - Date.parse(api.state_since))}` : ''}</span>`
    : api.status === 'warn' ? html`<span class="sevline warn">${warnIcon('Slow')}Slow${api.slow_ms ? ` · the last 3 checks took over ${fmtMs(api.slow_ms)}` : ''}</span>`
    : api.status === 'pending' ? html`<span class="u-okline">Waiting for the first result</span>`
    : html`<span class="u-okline">Up</span>`;
  return html`<div class="u-kick" style="flex-wrap:wrap;row-gap:2px">${state}<span>every ${INTERVALS.find(([s]) => s === api.interval_seconds)?.[1] ?? `${api.interval_seconds} s`} from the hub</span></div>`;
}
function actionsHTML(c){
  const api = c.api, held = (HELD.get(c.id)?.until ?? 0) > Date.now() ? HELD.get(c.id) : null;
  const host = api.host ? html`<button class="hostlink btn" data-act="tohost" data-arg="${api.host.id}">${api.host.name}${I.arrow}</button>` : api.removed_host_name ? html`<span class="hostgone" title="${api.removed_host_name} is no longer in hostwatch. The check still runs against its target.">${api.removed_host_name} · host removed</span>` : '';
  const run = api.paused ? '' : html`<button class="ghost btn u-run" data-act="urun" data-arg="${c.id}" aria-busy="${RUNNING.has(c.id)}" ${held ? html`data-held="1" aria-disabled="true" title="${held.why}"` : ''}><span>Run now</span><span aria-hidden="${!RUNNING.has(c.id)}">Running…</span></button>`;
  const buttons = html`${run}<button class="ghost btn" data-act="upause" data-arg="${c.id}">${api.paused ? 'Resume' : 'Pause'}</button><button class="ghost btn" data-act="uedit" data-arg="${c.id}">Edit</button>`;
  return html`${CAN_WRITE || host ? html`<div class="u-acts">${buttons}${host}</div>` : ''}${CAN_WRITE && !api.paused ? html`<p class="mu" style="font-size:12px;margin-top:-10px">Run now tries once. It does not change the status and does not count toward uptime.</p>` : ''}`;
}
function factsHTML(c, series){
  const known = key => (series?.probes[0]?.[key] ?? []).filter(fin), avg = known('avg_ms'), max = known('max_ms'), days = c.api.tls_days_left;
  const fact = (label, value, tone = '') => html`<div class="fact"><div class="l">${label}</div><div class="v mono ${tone}">${value}</div></div>`;
  return html`<div class="facts u-facts">
    ${fact(`Uptime · ${S.urange}`, fmtUp(c.api.uptime[`pct_${S.urange}`]), cFails(c) && !c.paused ? 'crit-ink' : '')}
    ${fact('Median · 24h', avg.length ? fmtMs(Math.round(median(avg))) : '—')}
    ${fact('Slowest · 24h', max.length ? fmtMs(Math.round(Math.max(...max))) : '—')}
    ${c.api.type === 'http' && (days != null || certExpired(c.api)) ? fact('Certificate', certExpired(c.api) ? 'Expired' : `${days} ${days === 1 ? 'day' : 'days'}`, certExpired(c.api) ? 'crit-ink' : days <= CERT_SOON_DAYS ? 'warn-ink' : '') : ''}
  </div>`;
}
function chartHTML(c, series){
  const values = series?.probes[0]?.avg_ms ?? [], known = values.filter(fin), W = 400, H = 120;
  const top = Math.max(1, ...known) * 1.15, line = values.map(v => fin(v) ? Math.max(2, v / top * 100) : null);
  const [from, to] = series ? [series.from, series.to].map(iso => Date.parse(iso)) : [0, 0];
  const lost = series?.down_since ? Math.min(W - 2, Math.max(0, (Date.parse(series.down_since) - from) / (to - from) * W)) : null;
  const latest = c.ms == null ? '' : html` <b class="mono">${fmtMs(c.ms)}</b>`;
  const model = {times: values.map((_, n) => from + n * (series?.step_seconds ?? 0) * 1000), w: W, h: H, lo: 0, hi: top, tick: v => fmtMs(v),
    series: [{name: 'Response time', path: 'probe', color: 'var(--c-cpu)', values, drawn: values.map(v => fin(v) ? Math.max(.02 * top, v) : null), said: v => fin(v) ? fmtMs(Math.round(v)) : 'no data'}]};
  const plot = known.length > 1 ? plotModel(`check:${c.id}`, model) : null;
  return html`<div class="chart u-chart"><div class="row"><h3>Response time · last 24 hours</h3><span class="legend"><span><i style="background:var(--c-cpu)"></i>From the hub${plot ? readSlot(0, model, c.ms == null ? '' : fmtMs(c.ms)) : latest}</span></span></div>
    ${!series ? html`<p class="mu">Loading…</p>` : known.length < 2 ? html`<p class="mu">${known.length ? 'Too few results yet to draw a line.' : 'No answer in the last 24 hours to draw.'}</p>` : html`<div class="ch-plot" ${plot ? html`data-plot="${plot}"` : ''}><svg viewBox="0 0 ${W} ${H}" width="100%" height="${H}" preserveAspectRatio="none" role="img" tabindex="0" data-focus-key="chart" aria-label="Response time, last 24 hours">
      ${[30, 60, 90].map(y => html`<line x1="0" x2="${W}" y1="${y}" y2="${y}" style="stroke:var(--line)" vector-effect="non-scaling-stroke"/>`)}
      ${lost == null ? '' : html`<rect data-m-fade x="${lost.toFixed(1)}" y="0" width="${(W - lost).toFixed(1)}" height="${H}" style="fill:var(--crit);opacity:.08"/>`}
      <g class="draw"><path data-m="probe-area" d="${areaPath(line, W, H)}" style="fill:var(--c-cpu);opacity:.08"/><path data-m="probe-line" d="${linePath(line, W, H)}" fill="none" style="stroke:var(--c-cpu)" stroke-width="2" vector-effect="non-scaling-stroke" stroke-linejoin="round"/></g>
    </svg></div><div class="xaxis mono">${[from, from + (to - from) / 3, from + (to - from) * 2 / 3].map(at => html`<span>${clockText(at, hubZone()).slice(0, 5)}</span>`)}<span>now</span></div>`}</div>`;
}
function incidentsHTML(c){
  const items = HUB_UPTIME.incidents?.id === c.id ? HUB_UPTIME.incidents.items : null;
  if (!items) return '';
  const said = i => `${{open: 'Open', ack: 'Acknowledged', resolved: 'Resolved'}[i.status]} · ${i.resolved_at ? `${agoOf(i.resolved_at)}, opened ` : ''}${agoOf(i.opened_at)}`;
  const inner = i => html`${i.status === 'resolved' ? ICON.ok : ICON[i.severity] ?? ICON.warn}<span><b>${i.title}</b><span>${said(i)}</span></span>`;
  return html`<div class="u-sec"><h3>Incidents from this check</h3>${items.length ? items.map(i => PENDING.has('incidents') ? html`<div class="u-inc">${inner(i)}</div>` : html`<button class="u-inc btn" data-act="toinc" data-arg="${i.id}">${inner(i)}${I.arrow}</button>`) : html`<p class="mu">None so far.</p>`}</div>`;
}
function resultsHTML(c, detail){
  const results = detail?.recent_results, api = c.api;
  const cell = r => !r.ok ? html`<td class="crit-ink">${errorSentence(r)}</td>` : html`<td class="mono ${r.slow ? 'warn-ink' : 'mu'}">${replyText(api.type, r)}${r.slow ? ' · slow' : ''}</td>`;
  return html`<div class="u-sec"><h3>Recent results</h3>${!results ? html`<p class="mu">Loading…</p>` : !results.length ? html`<p class="mu u-none-yet">No result yet.</p>` : html`${api.status === 'pending' && !api.last_checked_at ? html`<p class="mu">From before the last change.</p>` : ''}<table class="plain"><thead><tr><th>Time</th><th>Result</th><th class="r">Run by</th></tr></thead><tbody>${results.map(r => html`<tr><td class="mono" style="padding-right:12px">${resultTime(r.ts)}</td>${cell(r)}<td class="r mu">${r.trigger === 'manual' ? 'Run now' : 'Schedule'}</td></tr>`)}</tbody></table>`}</div>`;
}
const emptyHTML = (title, text, action = '') => html`<div class="empty-page"><div class="empty-card"><h2>${title}</h2><p>${text}</p>${action}</div></div>`;
function retargetedHTML(c){
  const updates = HUB_UPTIME.updates?.id === c.id ? HUB_UPTIME.updates.items : [], moved = updates.find(e => e.outcome === 'ok' && e.meta?.fields?.includes('target'));
  return moved ? html`<p class="mu" style="font-size:12px;margin-top:-10px">The target was changed ${agoOf(moved.ts)}. Earlier results and uptime belong to the old one.</p>` : '';
}
function hubDetailHTML(c, gone){
  if (gone) return emptyHTML('This check was deleted', 'It is no longer in the hub. Pick another check from the list.');
  if (!c) return !CHECKS.length
    ? emptyHTML('No checks yet', 'A check asks a website, a port or a server from the hub, again and again, and keeps the answers.', CAN_WRITE ? html`<div style="display:flex;justify-content:center;margin-top:16px"><button class="ghost primary btn" data-act="newcheck">${I.plus}New check</button></div>` : '')
    : emptyHTML('No checks here', S.utab === 'paused' ? 'Nothing is paused.' : 'Try another filter or scope.');
  const detail = HUB_UPTIME.detail?.id === c.id ? HUB_UPTIME.detail : null, series = HUB_UPTIME.series?.id === c.id ? HUB_UPTIME.series : null;
  return html`<div class="udet-in">
    ${kickHTMLOf(c)}
    <h2>${c.name}</h2>
    <div class="u-target mono" style="overflow-wrap:anywhere">${c.type} · ${c.target}</div>
    ${retargetedHTML(c)}
    ${actionsHTML(c)}
    ${noticesHTML(c.api)}
    <div class="u-narrow"><div class="seg" role="group" aria-label="Range">${['24h', '7d', '90d'].map(r => html`<button class="btn" data-act="urange" data-arg="${r}" aria-pressed="${S.urange === r}">${r}</button>`)}</div><span class="mu">Last 90 days</span>${dayBar(c.id, '-detail')}</div>
    ${factsHTML(c, series)}
    ${chartHTML(c, series)}
    ${incidentsHTML(c)}
    ${resultsHTML(c, detail)}
  </div>`;
}
function hubUptimeHTML(){
  if (!HUB_UPTIME){
    const error = STORE.state.screen?.error;
    return error ? html`<p class="mu u-none">${error.message} Trying again.</p>` : renderSkeleton();
  }
  const scoped = CHECKS.filter(cInScope), list = shownRows(CHECKS), active = scoped.filter(c => !c.paused);
  const missing = !!S.check && !cById(S.check), gone = missing && STORE.state.screen?.data != null;
  const c = missing ? null : pickedRow(CHECKS);
  if (!missing) S.check = c?.id ?? null;
  stay = filterOf(S.check);
  const want = '#/uptime' + (S.check ? '/' + S.check : '');
  if (location.hash !== want && location.hash === routedHash){ history.replaceState(history.state, '', want); LAST.uptime = routedHash = want; }
  const failing = active.filter(cFails).length;
  const summary = HUB_UPTIME.summary?.key === summaryKey(CHECKS) ? HUB_UPTIME.summary : null;
  const value = read => !scoped.length ? '—' : summary ? read(summary) : '…';
  const [median_, unit] = value(s => s.median_response_ms == null ? '—' : fmtMs(Math.round(s.median_response_ms))).split(' ');
  const stats = [[`Uptime · ${S.urange}`, value(s => fmtUp(s.uptime_pct))], [`Median response · ${S.urange}`, median_, unit], ['Failing now', active.length ? failing : '—', '', failing ? 'crit' : ''], [`Incidents · ${S.urange}`, value(s => s.incidents)]];
  const tabs = [['all', 'All'], ['failing', 'Failing'], ['slow', 'Slow'], ['paused', 'Paused']];
  if (U.anim && c) openDrawerNextFrame();
  return html`<div class="upage">
    <div class="strip ustrip">${stats.map(([label, v, small, st]) => html`<div class="stat"><div class="l">${st ? ICON[st] : ''}${label}</div><div class="v mono ${st ?? ''}"><span class="dr">${v}</span>${small ? html`<small>${small}</small>` : ''}</div></div>`)}</div>
    <div class="usplit" ${U.drawer && c && !U.anim ? 'data-open' : ''}>
      <div class="ulist">
        <div class="utools"><div class="tabs">${tabs.map(([key, label]) => html`<button class="btn" data-act="utab" data-arg="${key}" aria-pressed="${S.utab === key}">${label}${tabCountHTML(scoped.filter(x => inTab(x, key)))}</button>`)}</div>
          <div class="chips">${typeChipsHTML()}</div>${STORE.state.screen?.error ? html`<span class="as-i mu" style="font-size:12px">${ICON.warn}Not up to date. Trying again.</span>` : ''}</div>
        <div class="uhead"><span>Check</span><span>Response<span class="u-h24"> · 24h</span></span><span>Last 90 days</span><span class="r">Uptime</span><span>Checked</span></div>
        ${list.length ? groupsOf(list).map(g => [html`<div class="ugrp">${g}</div>`, list.filter(x => x.group === g).map(checkRowHTML)]) : CHECKS.length && scoped.length ? noneShownHTML() : html`<p class="mu u-none">${CHECKS.length ? `No checks in ${scopeName(S.scope)}. Choose All hosts to see the rest.` : CAN_WRITE ? 'No checks yet. New check asks a website, a port or a server from the hub.' : 'No checks yet. An admin can add one.'}</p>`}
      </div>
      <div class="udet" role="region" aria-label="Check detail">${c || gone ? html`<button class="u-close btn" data-act="uclose" aria-label="Close detail">${I.x}</button>` : ''}${missing && !gone ? html`<p class="mu u-none">Loading…</p>` : hubDetailHTML(c, gone)}</div>
    </div></div>`;
}

async function runCheck(id){
  const c = HUB_CHECKS.find(x => x.id === id);
  if (!c || RUNNING.has(id)) return;
  RUNNING.add(id);
  render();
  try {
    const r = await STORE.request('POST', `/checks/${id}/run`, undefined, undefined, (c.timeout_seconds + 20) * 1000);
    const now = HUB_CHECKS.find(x => x.id === id);
    if (now) keepCheck({...now, config_error: null, last_result: r, last_checked_at: r.ts});
    if (HUB_UPTIME?.detail?.id === id) HUB_UPTIME.detail.recent_results.unshift(r);
    toast(`Run now, ${c.name}: ${r.ok ? `${replyText(c.type, r)}${r.slow ? ', slow' : ''}` : errorSentence(r)}. Status and uptime are unchanged.`, {duration: 8000});
  } catch (error) {
    if (error.retryAfter){
      HELD.set(id, {until: Date.now() + error.retryAfter * 1000, why: error.message});
      setTimeout(() => { if (S.route === 'uptime') render(); }, error.retryAfter * 1000 + 50);
    }
    toast(error.status === 404 ? 'That check was deleted meanwhile.' : error.status ? `${c.name}: ${error.message}` : `Lost the connection to hostwatch before the result of ${c.name} came. Look at Recent results.`, {duration: 8000});
  }
  RUNNING.delete(id);
  render();
  readChecksAgain();
}
async function pauseCheck(id, paused, undone){
  const c = HUB_CHECKS.find(x => x.id === id);
  if (!c || PAUSING.has(id)) return;
  PAUSING.add(id);
  const tab = S.utab;
  try {
    const saved = await STORE.request('PATCH', `/checks/${id}`, {paused});
    keepCheck(saved);
    if (id === S.check){
      S.utab = undone ?? S.utab;
      if (!inTab(checkRow(saved))) S.utab = saved.paused ? 'paused' : 'all';
    }
    render();
    PAUSE_TOASTS.get(id)?.hwClose?.();
    toast(`${paused ? 'Paused' : 'Resumed'} check “${saved.name}”`, undone ? {} : {action: 'Undo', onAction: () => pauseCheck(id, !paused, tab)});
    PAUSE_TOASTS.set(id, document.querySelector('#toasts .toast:last-child'));
  } catch (error) { showError(error); }
  PAUSING.delete(id);
  readChecksAgain();
}
for (const [name, hub] of Object.entries({urun: runCheck, upause: id => pauseCheck(id, !HUB_CHECKS.find(c => c.id === id)?.paused)})){
  const demo = ACT[name];
  ACT[name] = arg => (DEMO ? demo : hub)(arg);
}
const narrow = () => { const width = document.getElementById('view').clientWidth; return width > 0 && width <= 760; };
function openDetail(page, id){
  const hash = `#/${page}/${id}`;
  if (!history.state?.drawer){
    history.replaceState({list: true}, '', S.route === page ? hash : location.hash);
    history.pushState({drawer: true}, '', hash);
  } else history.replaceState({drawer: true}, '', hash);
  U.anim = !document.querySelector('.usplit[data-open]') && lastInput !== 'key' && !reduced() && !ROOT.classList.contains('still');
  U.drawer = true;
  route();
}
for (const [name, page] of [['ucheck', 'uptime'], ['arule', 'alerts']]){
  const openRow = ACT[name];
  ACT[name] = id => DEMO || !narrow() ? openRow(id) : openDetail(page, id);
}
addEventListener('popstate', e => {
  if (DEMO || !['uptime', 'alerts'].includes(S.route)) return;
  closeForNavigation();
  if (e.state?.list && U.drawer) closeDrawer();
  else if (e.state?.drawer && !U.drawer){ U.drawer = true; render(); }
});

function refusedAs(type, target){
  let host = type === 'tcp' ? target.slice(0, target.lastIndexOf(':')) : target;
  if (type === 'http') try { host = new URL(target).hostname; } catch { return 'never'; }
  host = host.replace(/^\[|\]$/g, '').toLowerCase();
  if (/^(localhost$|::1?$|fe80:|fd00:ec2::254$|127\.|0\.|169\.254\.|100\.100\.100\.200$|168\.63\.129\.16$)/.test(host)) return 'never';
  if (/^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.|f[cd][0-9a-f]{2}:)/.test(host)) return 'private';
  return /^[\d.]+$|:/.test(host) ? 'never' : 'name';
}
const REFUSALS = {private: 'It is on a private network.', name: 'If it points into your own network, that has to be allowed first.', never: 'Loopback, link-local and metadata addresses are always refused.'};
const PRIVATE_NOTE = 'Private addresses, such as 192.168.1.10, are refused until an admin allows them in Settings, Hub.';
const TARGET_HINTS = {http: 'https://example.com/health', tcp: 'db.example.com:5432', icmp: 'server.example.com or 192.0.2.10'};
function openHubCheck(id, preHost){
  const old = id ? {...HUB_CHECKS.find(c => c.id === id)} : null;
  const ui = sheet(old ? 'Edit check' : 'New check', 'The hub asks the target on a schedule and keeps each answer.'), {$, alive} = ui;
  let groups = [], start, type = old?.type ?? 'http';
  loadInto(ui, async () => { groups = await pages(hubGet, '/groups'); }, form);

  function form(){
    const external = groups.find(g => g.is_system && g.name === 'External')?.id ?? '';
    start = {
      name: old?.name ?? '', target: old?.target ?? '', host_id: old ? old.host?.id ?? '' : preHost ?? '', group_id: old?.group.id ?? external,
      interval_seconds: String(old?.interval_seconds ?? 60), timeout_seconds: String(old?.timeout_seconds ?? 10), retries: String(old?.retries ?? 2), slow_ms: String(old?.slow_ms ?? ''),
      http_method: old?.http_method ?? 'GET', expected_status: old?.expected_status ?? '200-399', keyword: old?.keyword ?? '', max_redirects: String(old?.max_redirects ?? 5), verify_tls: old?.verify_tls ?? true,
    };
    const text = (key, label, field, hint = '', more = '') => html`<div class="m-sec"><label for="${key}">${label}</label><input class="m-inp ${more}" id="${key}" value="${start[field]}" placeholder="${hint}" autocomplete="off" ${key === 'nc-name' ? html`spellcheck="false"` : AS_TYPED} ${key === 'nc-target' ? html`inputmode="url"` : ['nc-timeout', 'nc-retries', 'nc-slow', 'nc-redirects'].includes(key) ? html`inputmode="numeric"` : ''}></div>`;
    const hosts = [{value: '', label: 'No host'}, {group: 'Hosts'}, ...hostsByName().map(h => ({value: h.id, label: h.name}))];
    ui.paint(html`
      <div class="m-sec"><label>Protocol</label>${old ? html`<span>${TYPE_NAMES[type]}</span>` : html`<div class="seg" id="nc-type" role="group" aria-label="Protocol">${Object.entries(TYPE_NAMES).map(([key, name]) => html`<button class="btn" data-t="${key}" aria-pressed="${type === key}">${name}</button>`)}</div>`}</div>
      ${text('nc-name', 'Check name', 'name', 'Billing API')}
      ${text('nc-target', 'Target', 'target', TARGET_HINTS[type], 'mono')}
      <div class="m-warn" id="nc-private" hidden></div>
      <p class="m-note" id="nc-moved" hidden>Earlier results and uptime stay with this check, also those of the old target.</p>
      <div class="m-grid">
        <div class="m-sec"><label>Attach to host</label>${hwSelectHTML('nc-host', hosts, start.host_id)}</div>
        <div class="m-sec"><label>Check every</label>${hwSelectHTML('nc-every', INTERVALS.map(([value, label]) => ({value: String(value), label})), start.interval_seconds)}</div>
      </div>
      <div class="m-sec" id="nc-group-row"><label>Group</label>${hwSelectHTML('nc-group', groups.map(g => ({value: g.id, label: g.name})), start.group_id)}</div>
      <details id="nc-more"><summary class="mu">More options</summary><div style="display:flex;flex-direction:column;gap:14px;margin-top:12px">
        <div class="m-grid">${text('nc-timeout', 'Give up after (seconds)', 'timeout_seconds', '', 'mono')}${text('nc-retries', 'Extra tries before failing', 'retries', '', 'mono')}</div>
        ${text('nc-slow', 'Slow above (ms, optional)', 'slow_ms', '', 'mono')}
        <div id="nc-http" style="display:flex;flex-direction:column;gap:14px">
          <div class="m-grid"><div class="m-sec"><label>Method</label>${hwSelectHTML('nc-method', ['GET', 'HEAD'].map(value => ({value, label: value})), start.http_method)}</div>${text('nc-status', 'Expected status codes', 'expected_status', '', 'mono')}</div>
          <div class="m-grid">${text('nc-keyword', 'Keyword in the page (optional)', 'keyword')}${text('nc-redirects', 'Redirects to follow', 'max_redirects', '', 'mono')}</div>
          <label class="m-chk" id="nc-verify-row"><input type="checkbox" id="nc-verify" ${start.verify_tls ? html`checked` : ''}><span>Check the certificate</span></label>
        </div>
      </div></details>
      <div class="m-foot">${old ? html`<button class="ghost danger btn" id="nc-delete">Delete check</button>` : ''}<span class="sp"></span><button class="ghost btn" id="nc-cancel">Cancel</button><button class="ghost primary btn" id="nc-save">${old ? 'Save check' : 'Create check'}</button></div>`, '#nc-name');
    const sync = () => {
      $('#nc-http').hidden = type !== 'http';
      $('#nc-target').placeholder = TARGET_HINTS[type];
      $('#nc-group-row').hidden = !!getSelectVal(ui.body, 'nc-host');
      $('#nc-moved').hidden = !old || $('#nc-target').value.trim() === old.target;
    };
    if ($('#nc-type')) $('#nc-type').onclick = e => {
      const b = e.target.closest('button'); if (!b) return;
      type = b.dataset.t;
      ui.body.querySelectorAll('#nc-type button').forEach(x => x.setAttribute('aria-pressed', String(x === b)));
      placePill($('#nc-type'), pillStill() ? 'snap' : 'live');
      sync();
    };
    $('#nc-host').addEventListener('change', sync);
    $('#nc-target').addEventListener('input', () => { $('#nc-private').hidden = true; sync(); });
    $('#nc-cancel').onclick = closeModal;
    $('#nc-save').onclick = e => save(e.currentTarget);
    if (old) $('#nc-delete').onclick = remove;
    sync();
  }
  const inputs = () => ({name: $('#nc-name'), target: $('#nc-target'), host_id: $('#nc-host'), group_id: $('#nc-group'), interval_seconds: $('#nc-every'), timeout_seconds: $('#nc-timeout'), retries: $('#nc-retries'), slow_ms: $('#nc-slow'), http_method: $('#nc-method'), expected_status: $('#nc-status'), keyword: $('#nc-keyword'), max_redirects: $('#nc-redirects')});
  const unfold = fields => { if (fields.some(f => $('#nc-more').contains(inputs()[f]))) $('#nc-more').open = true; };
  function request(){
    const typed = key => $(`#nc-${key}`).value.trim();
    const now = {name: typed('name'), target: typed('target'), host_id: getSelectVal(ui.body, 'nc-host'), group_id: getSelectVal(ui.body, 'nc-group'),
      interval_seconds: getSelectVal(ui.body, 'nc-every'), timeout_seconds: typed('timeout'), retries: typed('retries'), slow_ms: typed('slow'),
      ...(type === 'http' ? {http_method: getSelectVal(ui.body, 'nc-method'), expected_status: typed('status'), keyword: typed('keyword'), max_redirects: typed('redirects'), verify_tls: $('#nc-verify').checked} : {})};
    const wrong = [];
    if (!now.name) wrong.push(['name', 'Give the check a name.']);
    if (!now.target) wrong.push(['target', 'Enter what to check: a web address, host:port or a server.']);
    for (const key of ['timeout_seconds', 'retries', 'slow_ms', 'max_redirects']) if (key in now && !/^\d{1,9}$/.test(now[key]) && !(key === 'slow_ms' && !now[key])) wrong.push([key, 'Enter a whole number.']);
    const sent = (key, value) => ['interval_seconds', 'timeout_seconds', 'retries', 'slow_ms', 'max_redirects'].includes(key) ? value === '' ? null : Number(value) : ['host_id', 'keyword'].includes(key) ? value || null : value;
    const body = old ? {} : {type}, detached = !!old && !!start.host_id;
    for (const [key, value] of Object.entries(now)){
      if (key === 'group_id'){ if (!now.host_id && (value !== start.group_id || detached)) body.group_id = value; }
      else if (old ? value !== start[key] : value !== '') body[key] = sent(key, value);
    }
    return {wrong, body};
  }
  const gone = error => {
    if (error.status !== 404) return false;
    closeModal(); toast('That check was deleted meanwhile.');
    readChecksAgain();
    return true;
  };
  async function save(button){
    const {wrong, body} = request();
    if (wrong.length){
      unfold(wrong.map(([key]) => key));
      wrong.reverse().forEach(([key, message]) => fieldErr(inputs()[key], message));
      return;
    }
    if (old && !Object.keys(body).length) return closeModal();
    button.disabled = true;
    let saved;
    try { saved = await STORE.request(old ? 'PATCH' : 'POST', old ? `/checks/${id}` : '/checks', body); }
    catch (error) {
      if (!alive() || old && gone(error)) return;
      button.disabled = false;
      const fields = error.fields ?? [];
      fields.forEach(f => { f.message = f.message.replace('below interval_seconds', 'shorter than the time under Check every'); });
      if (error.code === 'invalid_target') fields.forEach(f => { f.message += ` Write it like ${TARGET_HINTS[type]}.`; });
      const as = error.code === 'target_blocked' && refusedAs(type, $('#nc-target').value.trim());
      const offer = as && as !== 'never' && STORE.state.settings?.allow_private_targets === false;
      if (as) fields.forEach(f => { f.message += ` ${REFUSALS[offer ? as : 'never']}`; });
      if (offer) offerPrivate();
      unfold(fields.map(f => f.field));
      return showError(error, {button, inputs: inputs()});
    }
    keepCheck(saved);
    if (alive()) closeModal(old ? {} : {focus: `.urow[data-arg="${CSS.escape(saved.id)}"]`});
    if (old){ toast('Saved'); render(); }
    else {
      S.utab = 'all'; S.utype = null;
      if (S.scope !== 'All' && saved.group.name !== S.scope) S.scope = 'All';
      if (S.route === 'uptime') ACT.ucheck(saved.id);
      else {
        addEventListener('hashchange', () => ACT.ucheck(saved.id), {once: true});
        go('#/uptime/' + saved.id);
      }
      toast(`Created check “${saved.name}”. The first result can take a minute when the target does not answer.`);
    }
    readChecksAgain();
  }
  function offerPrivate(){
    const box = $('#nc-private');
    setHTML(box, html`Checks and channels may then reach machines on your own network. <button class="ghost btn" id="nc-allow">Allow private addresses</button>`);
    box.hidden = false;
    $('#nc-allow').onclick = async e => {
      const button = e.currentTarget;
      button.disabled = true;
      try { await STORE.request('PATCH', '/hub/settings', {allow_private_targets: true}); }
      catch (error) { button.disabled = false; return showError(error); }
      if (!alive()) return;
      box.textContent = `Private addresses are allowed now. ${old ? 'Save' : 'Create'} the check again.`;
      $('#nc-target-err').hidden = true;
      $('#nc-target').setAttribute('aria-invalid', 'false');
      $('#nc-save').focus();
    };
  }
  function remove(){
    confirmIn(ui, {id: 'nc-delete', keep: 'Keep check', remove: 'Delete check', text: html`<b>Delete ${old.name}?</b> The hub stops checking it, closes what it is alerting about and removes its results.`,
      run: async () => {
        try { await STORE.request('DELETE', `/checks/${id}`); }
        catch (error) { if (gone(error)) return; throw error; }
        HUB_CHECKS.splice(0, HUB_CHECKS.length, ...HUB_CHECKS.filter(c => c.id !== id));
        listRows();
        if (S.check === id) S.check = null;
        closeModal({focus: '#top [data-act=newcheck]'});
        toast(`Deleted check “${old.name}”`);
        render();
        readChecksAgain();
      }});
  }
}
