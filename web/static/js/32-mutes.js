const DAY_KEYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
const weekdayOf = at => new Intl.DateTimeFormat('en-GB', {timeZone: hubZone(), weekday: 'short'}).format(at);
function atText(at){
  const time = clockText(at, hubZone()).slice(0, 5), date = t => dayText(t, {year: 'numeric'});
  return date(at) === date(hubNow()) ? time : `${Math.abs(at - hubNow()) < 6 * DAY ? weekdayOf(at) : dayText(at)} ${time}`;
}
const untilWords = until => until === Infinity ? 'with no end' : `until ${atText(until)}`;

const endless = w => w.kind === 'weekly' && w.weekdays.map(d => DAY_KEYS.indexOf(d)).sort((a, b) => a - b)
  .every((day, i, days) => ((days[(i + 1) % days.length] - day + 7) % 7 || 7) * 1440 <= w.duration_minutes);
function spansOf(w){
  if (endless(w)) return [[0, Infinity]];
  const spans = w.next_runs.map(run => [Date.parse(run.starts_at), Date.parse(run.ends_at)]);
  while (w.kind === 'weekly' && spans.length){
    const [from] = spans.at(-1), day = DAY_KEYS.indexOf(weekdayOf(from).toLowerCase());
    const gap = [1, 2, 3, 4, 5, 6, 7].find(n => w.weekdays.includes(DAY_KEYS[(day + n) % 7]));
    if (gap * 1440 > w.duration_minutes) break;
    const date = new Date(Date.parse(toHubWall(from).slice(0, 10)) + gap * DAY).toISOString().slice(0, 10), next = Date.parse(fromHubWall(`${date}T${w.start_time}`));
    spans.push([next, next + w.duration_minutes * 60000]);
  }
  return spans;
}
function covers(){
  const {silences = [], windows = []} = STORE.state.mutes ?? {};
  return [...silences.map(silence => ({silence, spans: [[0, Date.parse(silence.ends_at)]]})),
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
const incidentOf = id => HUB_INC?.detail?.id === id ? HUB_INC.detail.incident : STORE.state.incidents?.items.find(i => i.id === id);
function aboutOf(kind, id){
  if (kind === 'rule') return {target: {rule: id}, urgency: rById(id)?.urg};
  if (kind === 'host') return {target: hostTarget(id)};
  const i = incidentOf(id);
  return i ? {target: incidentTarget(i), urgency: i.urgency, status: i.status} : {};
}

function quietAt(at){
  const {quiet_enabled, quiet_start: start, quiet_end: end} = STORE.state.settings ?? {}, time = clockText(at, hubZone()).slice(0, 5);
  return quiet_enabled && (start < end ? time >= start && time < end : start > end && (time >= start || time < end));
}
const summaryAt = () => `the ${STORE.state.settings.digest_time} summary`;
const ACKED = 'It is acknowledged, so nothing is sent when this ends.';
function ringText(urgency, until, status){
  if (urgency === 'log') return 'This is only logged, so nothing is sent either way.';
  if (status === 'ack') return ACKED;
  if (until === Infinity) return 'Nothing is sent about it, and this does not end on its own.';
  if (urgency === 'today' && quietAt(until)) return `If it is still broken then, it comes with ${summaryAt()}.`;
  return urgency ? 'Your phone rings again then if it is still broken.' : `Your phone rings again then for what is still broken and not acknowledged.${quietAt(until) ? ` Tell me today alerts wait for ${summaryAt()}.` : ''}`;
}

const heldMark = held => html`<span class="inc-mute" title="${causeText(held.main)}">${I.belloff}${held.main.window ? 'Maintenance' : 'Muted'} ${untilWords(held.until)}</span>`;
const hostHeld = id => !DEMO && heldFor(hostTarget(id));
function hostMark(id){
  const held = hostHeld(id);
  return held ? html`<span class="hmute" title="${causeText(held.main)}, ${untilWords(held.until)}">${I.belloff}<span class="sr">Muted ${untilWords(held.until)}</span></span>` : '';
}
function hostMutedHTML(id){
  const held = hostHeld(id);
  return held ? html`<span class="held">${I.belloff}${causeText(held.main)}, ${untilWords(held.until)}</span>` : '';
}

function silencedWhat({rule, host, incident_id}){
  if (incident_id) return STORE.state.incidents?.items.find(i => i.id === incident_id)?.title;
  return [rule?.name, host && (rule ? `on ${host.name}` : host.name)].filter(Boolean).join(' ');
}
function mutedNow(){
  const now = hubNow();
  return covers().map(c => ({...c, until: heldUntil([c], now), what: c.silence && silencedWhat(c.silence)}))
    .filter(c => c.until && (c.window || c.what)).sort((a, b) => !!b.window - !!a.window || b.until - a.until);
}
const mutesUnread = () => STORE.state.mutesFailed && !(hubNow() - STORE.state.mutes?.readAt < 60000);
const UNREAD = 'Could not read what is muted. Trying again.';
function mutesLineHTML(){
  if (DEMO) return '';
  const [first, ...more] = mutedNow();
  if (!first) return mutesUnread() ? html`<div class="mutes"><span class="btn">${ICON.warn}<span class="mutes-t">${UNREAD}</span></span></div>` : '';
  const said = first.window ? [`Maintenance “${first.window.name}”`, first.until === Infinity ? 'is always on' : untilWords(first.until)]
    : [first.what, `muted ${untilWords(first.until)}`, first.silence.created_by && `by ${first.silence.created_by.display_name}`];
  return html`<div class="mutes"><button class="btn" data-act="mutes" title="${said.filter(Boolean).join(' ')}">${I.belloff}<span class="mutes-t">${said[0]}</span> <span class="mutes-u">${said[1]}</span>${said[2] ? html` <span class="mutes-t mutes-by">${said[2]}</span>` : ''}${more.length ? html`<span class="mutes-n">+${more.length} more</span>` : ''}</button></div>`;
}

function unmuteLabel({rule, host, incident_id}, kind){
  if (incident_id ? kind === 'incident' : kind === 'rule' ? !host : kind === 'host' && !rule) return 'Unmute now';
  return `Unmute ${rule ? `rule “${rule.name}”${host ? ` on ${host.name}` : ''}` : host.name}`;
}
const ownSilences = (kind, target) => (target && heldFor(target)?.covers || []).flatMap(({silence}) => silence && unmuteLabel(silence, kind) === 'Unmute now' ? [silence] : []);
function muteMenuHTML(kind, id){
  const now = hubNow(), {target, urgency, status} = aboutOf(kind, id), covers = heldFor(target)?.covers ?? [];
  const tomorrow = DAY_KEYS[(new Date(wallTime(now, hubZone()) + DAY).getUTCDay() + 6) % 7];
  const choices = [['1h', 'For 1 hour', now + 3600000], ['4h', 'For 4 hours', now + 4 * 3600000], ['tomorrow_0800', `Until ${tomorrow[0].toUpperCase()}${tomorrow.slice(1)} 08:00`]];
  const mine = new Map();
  for (const {silence} of covers.filter(c => c.silence)) mine.set(unmuteLabel(silence, kind), [...mine.get(unmuteLabel(silence, kind)) ?? [], silence.id]);
  const [was] = ownSilences(kind, target).sort((a, b) => b.ends_at.localeCompare(a.ends_at));
  const item = (act, arg, label, time) => html`<button class="btn" role="menuitem" data-act="${act}" data-arg="${arg}">${label}${time ? html`<span class="mono">${atText(time)}</span>` : ''}</button>`;
  return html`${was ? html`<p class="amenu-was">${causeText({silence: was})} until ${atText(Date.parse(was.ends_at))}. A new time replaces it.</p>` : ''}
    ${choices.map(([preset, label, end]) => item('amute', `${kind} ${id} ${preset}`, label, end))}
    ${[...mine].map(([label, ids]) => item('aunmute', `${ids.join(',')} ${kind} ${id}`, label))}
    ${covers.filter(c => c.window).map(c => html`<p>${causeText(c)} also holds it. Unmute does not end that.</p>`)}
    <p>${status === 'ack' ? ACKED : urgency === 'log' ? 'Just log it never notifies, muted or not.' : 'Still firing when the mute ends? You get one notification then.'}</p>`;
}
let muting = null;
function muteButtonHTML(kind, id, {cls = 'ghost', off = false} = {}){
  if (DEMO || !CAN_WRITE) return '';
  const busy = muting?.key === `${kind} ${id}` && muting.label;
  return html`<span class="amute-wrap" data-for="${kind} ${id}"><button class="${cls} btn" data-act="amenu" aria-haspopup="menu" aria-expanded="${AL.menu}" ${off ? 'disabled' : ''} ${busy ? html`data-held="1" aria-disabled="true" aria-busy="true"` : ''}>${busy || (heldFor(aboutOf(kind, id).target) ? 'Muted' : 'Mute')}${I.chev}</button><div class="amenu" role="menu" ${AL.menu ? '' : 'hidden'}>${muteMenuHTML(kind, id)}</div></span>`;
}

function keepSilences(ended, made = []){
  const {mutes} = STORE.state;
  if (mutes) mutes.silences = [...mutes.silences.filter(s => !ended.includes(s.id)), ...made];
}
async function endSilence(id){
  await STORE.request('DELETE', `/silences/${id}`);
  keepSilences([id]);
}
async function muteAct(key, label, change){
  if (lastInput === 'key') pendingFocus = '#view [data-act=amenu]';
  muting = {key, label};
  aMenu(false);
  render();
  try {
    const said = await change();
    await STORE.readMutes();
    const text = said();
    if (text) toast(text, {duration: 8000});
  } catch (error) { showError(error); }
  muting = null;
  render();
  STORE.pull(['rules', 'history', 'detail']);
}
function hubMute(arg){
  const [kind, id, preset] = arg.split(' '), {target, urgency, status} = aboutOf(kind, id);
  return muteAct(`${kind} ${id}`, 'Muting…', async () => {
    const made = await STORE.request('POST', '/silences', {[`${kind}_id`]: id, preset}), until = Date.parse(made.ends_at);
    keepSilences([], [made]);
    await STORE.readMutes();
    for (const silence of ownSilences(kind, target)) if (silence.id !== made.id) await endSilence(silence.id);
    return () => {
      const held = heldFor(target);
      if (held?.until > until) return `Your mute ends ${atText(until)}, but this stays held ${untilWords(held.until)}: ${causeText(held.main)}.`;
      return kind === 'host' && `Muted until ${atText(until)}. ${ringText(urgency, until, status)}`;
    };
  });
}
function unmutedText(urgency, status){
  if (status === 'ack') return 'Unmuted. It is acknowledged, so no message is sent.';
  if (urgency === 'log') return `Unmuted. ${ringText(urgency)}`;
  const quiet = quietAt(hubNow()), minutes = Math.max(1, Math.ceil((STORE.state.settings?.group_interval_seconds ?? 300) / 60));
  if (quiet && urgency === 'today') return `Unmuted. If it is still broken, it comes with ${summaryAt()}.`;
  return `Unmuted. If it is still broken, the message can take up to ${minutes} ${minutes === 1 ? 'minute' : 'minutes'}.${quiet && !urgency ? ` Tell me today alerts wait for ${summaryAt()}.` : ''}`;
}
function hubUnmute(arg){
  const [ids, kind, id] = arg.split(' '), {target, urgency, status} = aboutOf(kind, id);
  return muteAct(`${kind} ${id}`, 'Unmuting…', async () => {
    for (const silence of ids.split(',')) await endSilence(silence);
    return () => {
      const held = target && heldFor(target);
      return held ? `Unmuted. Still held ${untilWords(held.until)}: ${causeText(held.main)}.` : unmutedText(urgency, status);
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
  if (!STORE.state.mutes) return mutesUnread() ? 'Could not read whether this is muted. Trying again.' : '';
  const told = detail.timeline.some(e => ['notified', 'repeated', 'notification_failed', 'note'].includes(e.type));
  const waits = i.urgency === 'today' && !told && quietAt(hubNow()) ? i.status === 'open' ? `Quiet hours: not sent yet, it comes with ${summaryAt()}.` : `Acknowledged: ${summaryAt()} lists it only if it has other news.` : '';
  const last = detail.timeline.filter(e => e.type === 'muted' || e.type === 'unmuted').sort((a, b) => a.ts.localeCompare(b.ts)).at(-1);
  if (!last || last.type === 'muted' && !(STORE.state.mutes.readAt > Date.parse(last.ts) + 1000)) return waits;
  return `The mute ended${last.type === 'unmuted' ? ` at ${hubWhen(last.ts)}` : ''}. The problem is still there.${waits && ` ${waits}`}`;
}
function openAlertsTab(tab){
  AL.tab = tab;
  S.route === 'alerts' ? render() : go('#/alerts');
}
