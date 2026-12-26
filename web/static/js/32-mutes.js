const DAY_KEYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
const weekdayOf = at => new Intl.DateTimeFormat('en-GB', {timeZone: hubZone(), weekday: 'short'}).format(at);
function atText(at){
  const time = clockText(at, hubZone()).slice(0, 5), date = t => dayText(t, {year: 'numeric'});
  return date(at) === date(hubNow()) ? time : `${Math.abs(at - hubNow()) < 6 * DAY ? weekdayOf(at) : dayText(at)} ${time}`;
}
const untilWords = until => until === Infinity ? 'with no end' : `until ${atText(until)}`;

const endless = w => w.kind === 'weekly' && w.weekdays.map(d => DAY_KEYS.indexOf(d)).sort((a, b) => a - b)
  .every((day, i, days) => ((days[(i + 1) % days.length] - day + 7) % 7 || 7) * 1440 <= w.duration_minutes);
const spansOf = w => endless(w) ? [[0, Infinity]] : w.next_runs.map(run => [Date.parse(run.starts_at), Date.parse(run.ends_at)]);
function covers(){
  const {silences = [], windows = []} = STORE.state.mutes ?? {};
  return [...silences.filter(s => !s.ended_at).map(silence => ({silence, spans: [[Date.parse(silence.starts_at), Date.parse(silence.ends_at)]]})),
    ...windows.filter(w => w.enabled).map(window => ({window, spans: spansOf(window)}))];
}
function heldUntil(list, now){
  let end = now;
  for (const [from, to] of list.flatMap(c => c.spans).sort((a, b) => a[0] - b[0])) if (from <= end && to > end) end = to;
  return end > now ? end : 0;
}
function coversTarget({silence, window}, t){
  if (silence) return (!silence.rule || silence.rule.id === t.rule) && (!silence.host || silence.host.id === t.host) && (!silence.incident_id || silence.incident_id === t.incident);
  const {rules, hosts, groups = []} = window.affects;
  return (rules === '*' || rules.includes(t.rule)) && (hosts === '*' || hosts.includes(t.host) || groups.includes(t.group));
}
const causeText = ({silence, window}) => window ? `Maintenance “${window.name}”` : `Muted${silence.created_by ? ` by ${silence.created_by.display_name}` : ''}`;
function heldFor(target){
  const now = hubNow(), list = covers().filter(c => coversTarget(c, target)), until = heldUntil(list, now);
  if (!until) return null;
  const on = list.filter(c => c.spans.some(([from, to]) => from <= now && now < to));
  const main = on.reduce((a, b) => heldUntil([b], now) > heldUntil([a], now) ? b : a);
  return {until, covers: on, main};
}
function incidentTarget(i){
  const group = i.check ? STORE.state.mutes?.checks.find(c => c.id === i.check.id)?.group.id : STORE.state.hosts.get(i.host?.id)?.group.id;
  return {rule: i.rule.id, host: i.host?.id, incident: i.id, group};
}
const hostTarget = id => ({host: id, group: STORE.state.hosts.get(id)?.group.id});
const shownIncident = () => HUB_INC.detail.incident;
function targetOf(kind, id){
  if (kind === 'rule') return {rule: id};
  if (kind === 'host') return hostTarget(id);
  return incidentTarget(shownIncident());
}
const urgencyOf = (kind, id) => kind === 'rule' ? rById(id)?.urg : kind === 'incident' ? shownIncident().urgency : undefined;

function quietAt(at){
  const {quiet_enabled, quiet_start: start, quiet_end: end} = STORE.state.settings ?? {}, time = clockText(at, hubZone()).slice(0, 5);
  return quiet_enabled && (start < end ? time >= start && time < end : start > end && (time >= start || time < end));
}
function ringText(urgency, until, status){
  if (urgency === 'log') return 'This is only logged, so nothing is sent either way.';
  if (status === 'ack') return 'It is acknowledged, so nothing more is sent about it.';
  if (until === Infinity) return 'Nothing is sent about it, and this does not end on its own.';
  if (urgency === 'today' && quietAt(until)) return `If it is still broken then, it comes with the ${STORE.state.settings.digest_time} summary.`;
  return urgency ? 'Your phone rings again then if it is still broken.' : 'Your phone rings again then for what is still broken and not acknowledged.';
}

const heldMark = held => html`<span class="inc-mute" title="${causeText(held.main)}">${I.belloff}${held.main.window ? 'Maintenance' : 'Muted'} ${untilWords(held.until)}</span>`;
function hostMark(id){
  const held = !DEMO && heldFor(hostTarget(id));
  return held ? html`<span class="hmute" title="${causeText(held.main)}, ${untilWords(held.until)}">${I.belloff}<span class="sr">Muted ${untilWords(held.until)}</span></span>` : '';
}

function hostMutedHTML(id){
  const held = !DEMO && heldFor(hostTarget(id));
  return held ? html`<span class="held">${I.belloff}${causeText(held.main)}, ${untilWords(held.until)}</span>` : '';
}

function silencedWhat({rule, host, incident_id}){
  if (incident_id) return STORE.state.incidents?.items.find(i => i.id === incident_id)?.title;
  return [rule?.name, host && (rule ? `on ${host.name}` : host.name)].filter(Boolean).join(' ');
}
function mutedNow(){
  const now = hubNow();
  return covers().map(c => ({...c, until: heldUntil([c], now), what: c.silence && silencedWhat(c.silence)}))
    .filter(c => c.until && (c.window || c.what)).sort((a, b) => b.until - a.until);
}
function mutesLineHTML(){
  if (DEMO) return '';
  const [first, ...more] = mutedNow();
  const said = first && (first.window ? `Maintenance “${first.window.name}” ${first.until === Infinity ? 'is always on' : untilWords(first.until)}` : `${first.what} muted ${untilWords(first.until)}${first.silence.created_by ? ` by ${first.silence.created_by.display_name}` : ''}`);
  return html`<div class="mutes">${first ? html`<button class="btn" data-act="mutes">${I.belloff}<span class="mutes-t">${said}</span>${more.length ? html`<span class="mutes-n">+${more.length} more</span>` : ''}</button>` : ''}</div>`;
}

function unmuteLabel({rule, host, incident_id}, kind){
  if (incident_id ? kind === 'incident' : kind === 'rule' ? !host : kind === 'host' && !rule) return 'Unmute now';
  return `Unmute ${rule ? `rule “${rule.name}”${host ? ` on ${host.name}` : ''}` : host.name}`;
}
function muteMenuHTML(kind, id){
  const now = hubNow(), held = heldFor(targetOf(kind, id)), urgency = urgencyOf(kind, id);
  const tomorrow = DAY_KEYS[(new Date(wallTime(now, hubZone()) + DAY).getUTCDay() + 6) % 7];
  const choices = [['1h', 'For 1 hour', now + 3600000], ['4h', 'For 4 hours', now + 4 * 3600000], ['tomorrow_0800', `Until ${tomorrow[0].toUpperCase()}${tomorrow.slice(1)} 08:00`]];
  const mine = new Map();
  for (const {silence} of held?.covers.filter(c => c.silence) ?? []) mine.set(unmuteLabel(silence, kind), [...mine.get(unmuteLabel(silence, kind)) ?? [], silence.id]);
  const item = (act, arg, label, time) => html`<button class="btn" role="menuitem" data-act="${act}" data-arg="${arg}">${label}${time ? html`<span class="mono">${atText(time)}</span>` : ''}</button>`;
  return html`${choices.map(([preset, label, end]) => item('amute', `${kind} ${id} ${preset}`, label, end))}
    ${[...mine].map(([label, ids]) => item('aunmute', `${ids.join(',')} ${kind} ${id}`, label))}
    ${(held?.covers ?? []).filter(c => c.window).map(c => html`<p>${causeText(c)} also holds it. Unmute does not end that.</p>`)}
    <p>${urgency === 'log' ? 'Just log it never notifies, muted or not.' : 'Still firing when the mute ends? You get one notification then.'}</p>`;
}
function muteButtonHTML(kind, id, {cls = 'ghost', off = false} = {}){
  if (DEMO || !CAN_WRITE) return '';
  return html`<span class="amute-wrap" data-for="${kind} ${id}"><button class="${cls} btn" data-act="amenu" aria-haspopup="menu" aria-expanded="${AL.menu}" ${off ? 'disabled' : ''}>${heldFor(targetOf(kind, id)) ? 'Muted' : 'Mute'}${I.chev}</button><div class="amenu" role="menu" ${AL.menu ? '' : 'hidden'}>${muteMenuHTML(kind, id)}</div></span>`;
}

async function muteAct(change){
  if (lastInput === 'key') pendingFocus = '#view [data-act=amenu]';
  aMenu(false);
  try {
    const said = await change();
    await STORE.readMutes();
    toast(said(), {duration: 8000});
  } catch (error) { showError(error); }
  STORE.pull(['rules', 'history', 'detail']);
}
function hubMute(arg){
  const [kind, id, preset] = arg.split(' '), urgency = urgencyOf(kind, id), status = kind === 'incident' ? shownIncident().status : '';
  return muteAct(async () => {
    const until = Date.parse((await STORE.request('POST', '/silences', {[`${kind}_id`]: id, preset})).ends_at);
    return () => `Muted until ${atText(until)}. ${ringText(urgency, until, status)}`;
  });
}
function hubUnmute(arg){
  const [ids, kind, id] = arg.split(' '), target = kind && targetOf(kind, id), acked = kind === 'incident' && shownIncident().status === 'ack';
  return muteAct(async () => {
    for (const silence of ids.split(',')) await STORE.request('DELETE', `/silences/${silence}`);
    return () => {
      const held = target && heldFor(target), minutes = Math.max(1, Math.ceil((STORE.state.settings?.group_interval_seconds ?? 300) / 60));
      if (held) return `Unmuted. Still held ${untilWords(held.until)}: ${causeText(held.main)}.`;
      return acked ? 'Unmuted. It is acknowledged, so no message is sent.' : `Unmuted. If it is still broken, the message can take up to ${minutes} ${minutes === 1 ? 'minute' : 'minutes'}.`;
    };
  });
}
function incidentHeldText(detail){
  const i = detail.incident;
  if (i.status === 'resolved') return '';
  const held = heldFor(incidentTarget(i));
  if (held){
    const {window, silence} = held.main, by = silence?.created_by ? ` by ${silence.created_by.display_name}` : '';
    const said = window ? `Maintenance “${window.name}” holds notifications ${held.until === Infinity ? 'and never ends' : `until ${atText(held.until)} ${ZONE}`}.`
      : `Muted until ${atText(held.until)} ${ZONE}${by}.`;
    return `${said} ${ringText(i.urgency, held.until, i.status)}`;
  }
  const last = detail.timeline.filter(e => e.type === 'muted' || e.type === 'unmuted').sort((a, b) => a.ts.localeCompare(b.ts)).at(-1);
  if (!last || last.type === 'muted' && !(STORE.state.mutes?.readAt > Date.parse(last.ts) + 1000)) return '';
  return `The mute ended${last.type === 'unmuted' ? ` at ${hubWhen(last.ts)}` : ''}. The problem is still there.`;
}
function openMuted(){
  AL.tab = 'maintenance';
  S.route === 'alerts' ? render() : go('#/alerts');
}
