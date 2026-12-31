const NO_NEWS_MS = 180000;
const SERVER_KINDS = ['metric_threshold', 'disk_forecast'];

function incidentReading(i, host, result){
  if (i.status === 'resolved') return {value: null, at: null};
  const read = {value: i.current_value ?? null, at: i.current_at ? Date.parse(i.current_at) : null};
  const newer = at => at && !(Date.parse(at) <= read.at);
  if (SERVER_KINDS.includes(i.rule.kind)){
    const latest = host?.latest;
    const value = i.mount ? latest?.disks?.find(d => d.mount === i.mount)?.used_pct
      : latest?.[{cpu: 'cpu_pct', mem_available: 'mem_avail_pct'}[i.metric_key]];
    if (value != null && newer(latest.sampled_at)) return {value, at: Date.parse(latest.sampled_at)};
  } else if (i.rule.kind === 'host_offline'){
    if (newer(host?.presence.last_seen_at)) return {value: null, at: Date.parse(host.presence.last_seen_at)};
  } else if (newer(result?.ts)){
    const value = i.rule.kind === 'cert_expiry' ? result.tls_days_left ?? read.value : result.ok ? result.latency_ms : null;
    return {value, at: Date.parse(result.ts)};
  }
  return read;
}
const heardNow = (i, host) => i.rule.kind === 'host_offline' && host?.presence.state === 'online';
const noNews = (i, host, read, now) => SERVER_KINDS.includes(i.rule.kind) && (read.value == null || host?.presence.state === 'offline' || now - read.at > NO_NEWS_MS);

const below = i => i.metric_key === 'mem_available';
function pctText(v, ...levels){
  let places = 1;
  while (places < 4 && !levels.includes(v) && levels.includes(Number(v.toFixed(places)))) places++;
  return `${Number(v.toFixed(places))}%`;
}
const readText = (i, v) => pctText(v, i.threshold, i.clear_threshold);
function lasted(ms){
  const minutes = Math.floor(ms / 60000), hours = Math.floor(minutes / 60), days = Math.floor(hours / 24);
  return minutes < 1 ? 'less than a minute' : hours < 1 ? `${minutes} min` : days < 1 ? [`${hours} h`, minutes % 60 && `${minutes % 60} min`].filter(Boolean).join(' ')
    : [`${days} d`, hours % 24 && `${hours % 24} h`].filter(Boolean).join(' ');
}
const counted = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;
const wordedFor = s => s % 3600 === 0 ? counted(s / 3600, 'hour') : s % 60 === 0 ? counted(s / 60, 'minute') : counted(s, 'second');
const daysText = n => n < 0 ? 'The certificate has expired' : `${counted(n, 'day')} left on the certificate`;
const whenText = at => hubWhen(new Date(at).toISOString());
const clearsAt = i => i.clear_threshold == null ? '' : `clears ${i.clear_for_seconds ? 'once it stays ' : ''}${below(i) ? 'above' : 'below'} ${i.clear_threshold}%${i.clear_for_seconds ? ` for ${wordedFor(i.clear_for_seconds)}` : ''}`;
const UNITS = {cpu: '', disk: ' used', mem_available: ' available'};
const recovered = (i, before, later = 'later') => i.resolve_reason === 'recovered' ? `${before} ${lasted(Date.parse(i.resolved_at) - Date.parse(i.reopened_at ?? i.opened_at))} ${i.reopened_at ? 'after it was reopened' : later}` : '';
const saysItself = i => i.status !== 'resolved' && i.lede?.endsWith('press Mark resolved.') || i.lede?.endsWith('If it comes back full, you get a new one.') || i.lede === NOT_ALERTED;

function noNewsText(i, host, read, unit, rest){
  const name = i.host?.name ?? 'this server', source = i.mount && host?.presence.state === 'online' ? `${i.mount === '/' ? 'the disk' : `disk ${i.mount}`} on ${name}` : name;
  return read.value == null ? [`No current reading from ${source}. ${rest}`]
    : [`No new data from ${source} since ${whenText(read.at)}. The last reading was `, `${readText(i, read.value)}${unit}`, `. ${rest}`];
}
const NOW_TEXT = {
  metric_threshold(i, host, read, now){
    const unit = UNITS[i.metric_key], opened = i.observed_value;
    if (unit === undefined || opened == null) return null;
    const first = readText(i, opened);
    if (i.status === 'resolved') return [`It was ${first}${unit} when this opened${recovered(i, ', and it recovered')}.`];
    const clears = clearsAt(i), rest = `It was ${first} when this opened${clears ? `, and it ${clears}` : ''}.`;
    if (noNews(i, host, read, now)) return noNewsText(i, host, read, unit, rest);
    const levels = [i.threshold, i.clear_threshold ?? i.threshold], value = readText(i, read.value);
    if (below(i) ? read.value < Math.min(...levels) : read.value > Math.max(...levels)) return [`Still ${below(i) ? 'below' : 'above'} ${i.threshold}%${below(i) ? ' available' : ''}: now `, value, `. ${rest}`];
    return [i.metric_key === 'cpu' ? 'CPU now ' : 'Now ', `${value}${unit}`, `. ${rest}`];
  },
  disk_forecast(i, host, read, now){
    if (i.observed_value == null) return null;
    const first = pctText(i.observed_value);
    if (i.status === 'resolved') return [`It was ${first} used when this opened${recovered(i, ', and it stopped filling up')}.`];
    const rest = `It was ${first} when this opened, and it clears once the disk is no longer filling up.`;
    if (noNews(i, host, read, now)) return noNewsText(i, host, read, ' used', rest);
    const left = host?.latest?.disks?.find(d => d.mount === i.mount)?.full_in_seconds;
    const full = left === 0 ? ', with almost no space left' : left != null ? `, full in ${timeLeft(left)} at this rate` : '';
    return ['Now ', `${pctText(read.value)} used`, `${full}. ${rest}`];
  },
  host_offline(i, host, read, now){
    const name = i.host?.name ?? 'The server', clears = i.clear_count ? ` It clears after ${counted(i.clear_count, 'report')}.` : '';
    if (i.status === 'resolved') return [`${name} stopped reporting${recovered(i, ', and was heard again', 'after this opened')}.`];
    if (heardNow(i, host)) return [`${name} `, 'is reporting again', `.${clears}`];
    if (read.at == null) return null;
    return ['Silent for ', lasted(now - read.at), `: last heard at ${whenText(read.at)}.${clears}`];
  },
  check_failing(i, host, read){
    if (i.status === 'resolved') return [`When this opened, ${i.lede}${recovered(i, ' It recovered')}${i.resolve_reason === 'recovered' ? '.' : ''}`];
    if (read.at == null) return null;
    const clears = i.clear_count ? ` It clears after ${counted(i.clear_count, 'check')} in a row ${i.clear_count === 1 ? 'passes' : 'pass'}.` : '';
    const opened = ` When this opened, ${i.lede}`;
    return read.value == null ? ['', 'Still failing', ` at ${whenText(read.at)}.${clears}${opened}`]
      : ['', 'The last check passed', ` in ${read.value} ms.${clears}${opened}`];
  },
  cert_expiry(i, host, read){
    const opened = i.observed_value == null ? '' : i.observed_value < 0 ? 'It had expired when this opened' : `It had ${counted(i.observed_value, 'day')} left when this opened`;
    if (i.status === 'resolved') return opened ? [`${opened}.`] : null;
    if (read.value == null) return null;
    const clears = i.clear_threshold == null ? '' : `it clears once more than ${counted(i.clear_threshold, 'day')} ${i.clear_threshold === 1 ? 'is' : 'are'} left`;
    const rest = opened && clears ? ` ${opened}, and ${clears}.` : opened ? ` ${opened}.` : '';
    return ['', daysText(read.value), `.${rest}`];
  },
};
function incidentSentence(i, host, result, now){
  if (saysItself(i)) return i.lede;
  const said = NOW_TEXT[i.rule.kind]?.(i, host, incidentReading(i, host, result), now);
  if (!said) return i.status === 'resolved' ? inPast(i.lede) : i.lede;
  const [lead, value, rest = ''] = said, end = rest.indexOf('. ') + 1 || rest.length;
  return value === undefined ? lead : html`${lead}<b class="num">${value}</b>${rest.slice(0, end)}<span class="then">${rest.slice(end)}</span>`;
}

function incidentNow(i, host, result, now){
  if (i.status === 'resolved' || !i.rule) return null;
  const read = incidentReading(i, host, result);
  switch (i.rule.kind){
    case 'metric_threshold':
    case 'disk_forecast': {
      if (read.value == null) return null;
      const said = noNews(i, host, read, now) ? 'last read' : 'now';
      const value = `${readText(i, read.value)}${i.rule.kind === 'disk_forecast' ? ' used' : ''}`;
      return i.rule.kind === 'disk_forecast' ? [',', `${said} `, value] : ['', `when it opened, ${said} `, value];
    }
    case 'host_offline': return heardNow(i, host) ? [',', 'now ', 'reporting again'] : read.at == null ? null : [',', 'silent for ', lasted(now - read.at)];
    case 'check_failing': return read.value == null ? null : [',', 'now ', 'passing again'];
    case 'cert_expiry': return read.value == null || read.value < 0 && / certificate (has )?expired\b/.test(i.title) ? null : [',', '', read.value < 0 ? 'expired' : `${counted(read.value, 'day')} left`];
  }
  return null;
}
function incidentShort(i, host, result, now){
  if (i.status === 'resolved') return null;
  const read = incidentReading(i, host, result);
  if (SERVER_KINDS.includes(i.rule.kind)){
    const name = i.metric_key === 'disk' ? `disk${i.mount && i.mount !== '/' ? ` ${shortMount(i.mount)}` : ''}` : {cpu: 'CPU', mem_available: 'memory'}[i.metric_key];
    if (!name) return null;
    if (read.value == null) return `no ${name} reading`;
    const value = readText(i, read.value), said = noNews(i, host, read, now) ? 'last read ' : '';
    return below(i) ? `${said}${value} memory available` : `${name} ${said}${value}`;
  }
  if (heardNow(i, host)) return 'reporting again';
  return i.rule.kind === 'check_failing' && read.value != null ? `${i.check.name} passing again` : null;
}

const suffixHTML = said => said ? html`${said[0]} <span class="inc-now">${said[1]}<span class="num">${said[2]}</span></span>` : '';
const nowSuffixHTML = i => i.said === undefined ? '' : html`<span data-inc-now="${i.id}">${suffixHTML(i.said)}</span>`;
const shortHTML = i => html`<span data-inc-short="${i.id}">${i.short ? `${i.short}, ${i.status === 'ack' ? 'acknowledged' : 'alert still open'}` : i.title}</span>`;
function hostAlertHTML(h){
  const i = INC.find(i => i.host === h.id && i.status !== 'resolved' && i.title === h.alert);
  return i?.short === undefined ? h.alert : shortHTML(i);
}

function repaint(el, value){
  const next = document.createElement('template');
  setHTML(next, value);
  const made = next.content.firstElementChild;
  if (!made || made.isEqualNode(el) || el.hwMade?.isEqualNode(made)) return;
  made.hwMade = made.cloneNode(true);
  el.replaceWith(made);
}
function paintIncidentNow(){
  if (DEMO || picksText()) return;
  const rows = new Map(incRows().map(i => [i.id, i]));
  document.querySelectorAll('#view [data-inc-now]').forEach(el => { const i = rows.get(el.dataset.incNow); if (i) repaint(el, nowSuffixHTML(i)); });
  document.querySelectorAll('#view [data-inc-short]').forEach(el => { const i = rows.get(el.dataset.incShort); if (i) repaint(el, shortHTML(i)); });
  const detail = HUB_INC?.detail, story = document.querySelector('#view .story .inc-live');
  if (S.route !== 'incidents' || !story || !detail?.incident || detail.id !== S.inc) return;
  const i = detail.incident, host = STORE.state.hosts.get(i.host?.id), result = STORE.state.results.get(i.check?.id);
  repaint(story.querySelector('.lede'), ledeHTML(i, host, result));
  const chart = story.querySelector('[data-inc-chart]');
  if (!chart || plotBusy()) return;
  const focused = chart.contains(document.activeElement);
  repaint(chart, incidentChartHTML(detail.chart, i, incidentReading(i, host, result)));
  syncPlots(story);
  if (focused) story.querySelector('[data-inc-chart] svg[tabindex]')?.focus({preventScroll: true});
}
const ledeHTML = (i, host, result) => html`<p class="lede">${incidentSentence(i, host, result, hubNow())}</p>`;

const PAST = [
  [/ is (above|below) ([\d.]+%(?: used)?)\.$/, ' went $1 $2.'],
  [/ is ([\d.]+%) used, and will be full in (.+) at the current rate\.$/, ' was $1 used, and on course to be full in $2.'],
  [/ has almost no space left \(/, ' had almost no space left ('],
  [/, so its metrics are unknown\.$/, ', so its metrics were unknown.'],
  [/ has fewer than (\d+) days left\.$/, ' had fewer than $1 days left.'],
  [/ has expired\.$/, ' had expired.'],
  [/^There has been /, 'There had been '],
  [/^No backup has reached /, 'No backup had reached '],
  [/ is no longer reported\.$/, ' was no longer reported.'],
  [/ is reported again\.$/, ' was reported again.'],
];
const inPast = said => PAST.reduce((text, [now, then]) => text.replace(now, then), said);
const pastText = event => event.type === 'opened' || event.type === 'note' ? inPast(event.text) : event.text;

const CHART_W = 760, CHART_H = 150;
const PERCENT = ['cpu', 'disk', 'mem_available'];
const niceStep = v => [1, 2, 5, 10, 20, 25].find(s => s >= v) ?? 10 ** Math.floor(Math.log10(v)) * [1, 2, 5, 10].find(s => s * 10 ** Math.floor(Math.log10(v)) >= v);
function chartScale(values, levels, percent){
  const seen = [...values, ...levels].filter(fin);
  if (!percent){
    const step = niceStep(Math.max(1, ...seen) * 1.1 / 4);
    return {lo: 0, hi: Math.ceil(Math.max(1, ...seen) * 1.1 / step) * step, step};
  }
  const low = Math.min(...seen), high = Math.max(...seen), span = Math.max(30, (high - low) * 1.3);
  const from = Math.max(0, Math.min(100 - span, (low + high - span) / 2));
  const step = niceStep(span / 3);
  return {lo: Math.floor(from / step) * step, hi: Math.min(100, Math.ceil((from + span) / step) * step), step};
}
function chartTicks({lo, hi, step}, levels){
  const marked = levels.filter(fin);
  const plain = [];
  for (let v = lo; v <= hi; v += step) if (!marked.some(l => Math.abs(l - v) < (hi - lo) * .09)) plain.push(v);
  return [...new Set([...plain, ...marked])];
}

function incidentChartHTML(chart, incident, read){
  if (!chart) return '';
  const percent = PERCENT.includes(incident.metric_key), threshold = chart.threshold, clear = percent ? incident.clear_threshold ?? null : null;
  const step = chart.step_seconds * 1000, from = Date.parse(chart.from), last = Date.parse(chart.to) - step;
  const xOf = at => Math.min(1, Math.max(0, (at - from) / (last - from)));
  const open = incident.status !== 'resolved', zoneInk = incident.severity === 'crit' ? 'var(--crit)' : 'var(--warn)';
  const levels = percent && threshold != null ? `Alert ${below(incident) ? 'under' : 'above'} ${threshold}%${clear != null && clear !== threshold ? `, clears ${below(incident) ? 'above' : 'below'} ${clear}%` : ''}` : '';
  const head = html`<div class="row"><h3 aria-level="2">${chart.metric_label}</h3><span class="note">${[chart.note, levels].filter(Boolean).join(' · ')}</span></div>`;
  const opened = percent && incident.observed_value != null ? {at: Date.parse(incident.opened_at), value: incident.observed_value, said: 'when opened'} : null;
  const current = percent && open && read.value != null ? {at: read.at, value: read.value, said: hubNow() - read.at > NO_NEWS_MS ? 'last read' : 'now'} : null;
  if (chart.values.filter(fin).length < 2) return html`<div class="chart" data-inc-chart>${head}<p class="mu">Too few results yet to draw a line.</p></div>`;
  const scale = chartScale([...chart.values, opened?.value, current?.value], [threshold, clear], percent);
  const yOf = v => (scale.hi - v) / (scale.hi - scale.lo), APART = .09;
  const labelY = v => v === clear && Math.abs(yOf(clear) - yOf(threshold)) < APART ? yOf(threshold) + (clear < threshold ? APART : -APART) : yOf(v);
  const shifted = chart.values.map(v => fin(v) ? v - scale.lo : v), span = scale.hi - scale.lo;
  const marks = [opened && opened.at >= from && {...opened, name: 'opened'}, current && current.at >= from && {...current, name: 'now'}].filter(Boolean)
    .map(m => ({...m, x: xOf(m.at), y: yOf(m.value), text: pctText(m.value, threshold, clear)}));
  const apart = marks.length === 2 ? marks[1].x - marks[0].x : 1;
  if (apart < .14 && marks[0].text === marks[1].text) marks.shift();
  const close = marks.length === 2 && apart < .4 && Math.abs(marks[1].y - marks[0].y) < .2;
  const lower = close && marks[0].y > marks[1].y ? 0 : 1;
  const at = v => `${(v * 100).toFixed(2)}%`;
  const unit = percent ? '%' : incident.metric_key === 'check_latency_ms' ? ' ms' : '';
  const model = {times: chart.values.map((_, n) => from + n * step), w: CHART_W, h: CHART_H, ...scale, percent, levels: [threshold, clear].filter(fin), tick: v => percent ? `${v}%` : `${v}`,
    series: [{name: chart.metric_label, path: 'inc', color: 'var(--text)', values: chart.values, said: v => fin(v) ? `${+v.toFixed(1)}${unit}` : 'no data'}]};
  const plot = plotModel(`inc:${incident.id}`, model);
  const level = (v, ink, dash) => v == null ? '' : html`<line data-m-fade x1="0" x2="${CHART_W}" y1="${(yOf(v) * CHART_H).toFixed(1)}" y2="${(yOf(v) * CHART_H).toFixed(1)}" style="stroke:${ink}" stroke-dasharray="${dash}" vector-effect="non-scaling-stroke" opacity=".75"/>`;
  const days = last - from > 20 * 3600e3, tick = n => n === 1 && open && Date.parse(chart.to) >= hubNow() - step ? 'now' : days || !n ? whenText(from + (last - from) * n) : clockText(from + (last - from) * n, hubZone()).slice(0, 5);
  const ticks = (days ? [0, .5, 1] : [0, .25, .5, .75, 1]).map(tick);
  return html`<div class="chart inc-chart${below(incident) ? ' low' : ''}" data-inc-chart>${head}
    <div class="plot">${plot ? readSlot(0, model, '') : ''}
      <div class="yaxis mono" aria-hidden="true">${chartTicks(scale, [threshold, clear]).map(v => html`<span class="${v === threshold || v === clear ? 'level' : ''}" style="top:${at(v === threshold ? yOf(v) : labelY(v))}">${percent ? `${v}%` : v}</span>`)}</div>
      <div class="area" ${plot ? html`data-plot="${plot}"` : ''}>
        <svg viewBox="0 0 ${CHART_W} ${CHART_H}" preserveAspectRatio="none" role="img" tabindex="0" data-focus-key="chart" aria-label="${chart.metric_label}">
          ${open ? html`<rect data-m-fade x="${(xOf(Date.parse(chart.breached_at)) * CHART_W).toFixed(0)}" y="0" width="${((1 - xOf(Date.parse(chart.breached_at))) * CHART_W).toFixed(0)}" height="${CHART_H}" style="fill:${zoneInk};opacity:.07"/>` : ''}
          ${chartTicks(scale, [threshold, clear]).filter(v => v !== threshold && v !== clear).map(v => html`<line x1="0" x2="${CHART_W}" y1="${(yOf(v) * CHART_H).toFixed(1)}" y2="${(yOf(v) * CHART_H).toFixed(1)}" style="stroke:var(--line)" vector-effect="non-scaling-stroke"/>`)}
          ${level(threshold, zoneInk, '4 4')}${level(clear !== threshold ? clear : null, 'var(--ok)', '2 4')}
          <g class="draw"><path data-m="inc-area" d="${areaPath(shifted, CHART_W, CHART_H, span)}" style="fill:var(--text);opacity:.04"/>
          <path data-m="inc-line" d="${linePath(shifted, CHART_W, CHART_H, span)}" fill="none" style="stroke:var(--text)" stroke-width="1.75" vector-effect="non-scaling-stroke" stroke-linejoin="round" stroke-linecap="round"/></g></svg>
        ${marks.map((m, n) => html`<div class="mark ${m.name}${m.x > .8 ? ' end' : m.x < .12 ? ' start' : ''}${close && n === lower ? ' under' : ''}" style="left:${at(m.x)};top:${at(m.y)}"><i></i><span class="num">${m.text}<span class="sr"> ${m.said}</span></span></div>`)}
      </div>
    </div>
    <div class="xaxis mono">${ticks.map(t => html`<span>${t}</span>`)}</div></div>`;
}
