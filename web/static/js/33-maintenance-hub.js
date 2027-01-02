const DAY_NAMES = {mon: 'Mon', tue: 'Tue', wed: 'Wed', thu: 'Thu', fri: 'Fri', sat: 'Sat', sun: 'Sun'};
const fromHubWall = text => {
  const wall = Date.parse(`${text}:00Z`), readings = [wall - DAY, wall + DAY].map(aside => wall - wallTime(aside, hubZone()) + aside);
  return new Date(readings.find(at => wallTime(at, hubZone()) === wall) ?? readings[0]).toISOString();
};
const toHubWall = at => new Date(wallTime(at, hubZone())).toISOString().slice(0, 16);
const clockValue = text => {
  const [, hour, minute] = /^(\d{1,2}):?([0-5]\d)$/.exec(text.trim()) ?? [];
  return hour < 24 ? `${hour.padStart(2, '0')}:${minute}` : '';
};
const clockField = (id, value, name, {note = '', attrs} = {}) => html`<input class="m-inp mono" id="${id}" value="${value}" data-clock="${name}" data-note="${note}" role="combobox" aria-haspopup="dialog" aria-expanded="false" inputmode="numeric" placeholder="HH:MM" autocomplete="off" ${attrs ?? ''}>`;
const timeOfMinutes = minutes => new Date(minutes * 60000).toISOString().slice(11, 16);
const endMinute = w => wallOf('1970-01-01', w.start_time) / 60000 + w.duration_minutes;
function weeklyEndText(w){
  if (w.weekdays.length && endless(w)) return 'Never ends';
  const end = endMinute(w), days = end / 1440 | 0;
  return `Ends at ${timeOfMinutes(end)}${['', ' the next day'][days] ?? `, ${days} days later`}`;
}
const validMinutes = minutes => Number.isInteger(minutes) && minutes >= 1 && minutes <= 10080;
const dayTime = at => `${weekdayOf(at)} ${dayText(at, Math.abs(at - hubNow()) > 183 * DAY ? {year: 'numeric'} : {})} ${clockText(at, hubZone()).slice(0, 5)}`;
function runText({starts_at, ends_at}){
  const from = Date.parse(starts_at), to = Date.parse(ends_at), sameDay = dayText(from, {year: 'numeric'}) === dayText(to, {year: 'numeric'});
  return `${dayTime(from)} to ${sameDay ? clockText(to, hubZone()).slice(0, 5) : dayTime(to)}`;
}
function scheduleText(w){
  if (w.kind === 'once') return `Once · ${runText(w)}`;
  if (endless(w)) return 'Every week, without a break';
  const days = w.weekdays.length === 7 ? 'Every day' : `Every ${w.weekdays.map(d => DAY_NAMES[d]).join(', ')}`;
  if (w.duration_minutes >= 1440) return `${days} from ${w.start_time} for ${spanText(w.duration_minutes * 60)}`;
  return `${days} · ${w.start_time}–${timeOfMinutes(endMinute(w))}`;
}
function named(picked, all, what, known){
  if (picked === '*') return all;
  const names = picked.map(known).filter(Boolean), gone = picked.length - names.length;
  return [...names.slice(0, 3), names.length > 3 && `${names.length - 3} more`, gone && `${gone} deleted ${what}${gone > 1 ? 's' : ''}`].filter(Boolean).join(', ');
}
function affectsText({rules, hosts, groups = []}){
  const group = id => { const g = HUB_ALERTS.groups.find(x => x.id === id); return g && `group ${g.name}`; };
  const where = hosts === '*' ? 'all hosts' : [named(groups, '', 'group', group), named(hosts, '', 'host', id => STORE.state.hosts.get(id)?.name)].filter(Boolean).join(', ');
  return {rules: named(rules, 'all rules', 'rule', id => HUB_ALERTS.rules.find(r => r.id === id)?.name), where};
}
function windowState(w){
  if (!w.enabled) return html`<span class="mu">Switched off</span>`;
  const now = hubNow(), spans = spansOf(w);
  if (spans.some(([from, to]) => from <= now && now < to)){
    const then = endless(w) ? [] : w.next_runs.filter(run => Date.parse(run.starts_at) > now);
    return html`<b>On now</b><span class="mu">${untilWords(heldUntil([{spans}], now))}</span>${then.length ? html`<span class="mu">Then ${then.map(runText).join(', ')}</span>` : ''}`;
  }
  const next = w.next_runs.filter(run => Date.parse(run.ends_at) > now);
  return next.length ? html`<span class="mu">Next</span>${next.map(run => html`<span>${runText(run)}</span>`)}` : html`<span class="mu">Finished</span>`;
}
function windowRowHTML(w){
  const {rules, where} = affectsText(w.affects);
  return html`<div class="a-mrow a-win" data-win="${w.id}"><div><b>${w.name}</b><span class="mu">${scheduleText(w)}</span></div><div><span>Affects ${rules}</span><span class="mu">on ${where}</span><div class="a-when">${windowState(w)}</div></div><div>${CAN_WRITE ? html`<span class="u-acts"><button class="ghost btn" data-act="winedit" data-arg="${w.id}" aria-label="Edit ${w.name}">Edit</button></span>` : ''}</div></div>`;
}
const aboutSilence = ({incident_id, host, rule}) => incident_id ? `incident ${incident_id}` : host ? `host ${host.id}` : `rule ${rule.id}`;
function hubMaintHTML(){
  const windows = STORE.state.mutes?.windows ?? [], silences = mutedNow().filter(c => c.silence);
  return html`<div class="a-page"><div class="a-pagehead"><div><h2>Maintenance</h2><p class="mu">Alerts keep evaluating while a window is on; only notifications wait. If a rule is still firing when the window ends, you get one notification.</p></div></div>
    ${mutesUnread() ? html`<p class="a-none warn-ink">${UNREAD}</p>` : ''}
    ${windows.length ? windows.map(windowRowHTML) : STORE.state.mutes ? html`<p class="mu a-none">No maintenance window.</p>` : ''}
    <h3 class="a-sub">Muted now</h3>
    ${silences.length ? silences.map(c => html`<div class="a-mrow a-muted"><div><b>${c.what}</b><span class="mu">until ${atText(c.until)}</span></div><div><span class="mu">${causeText(c)}${c.silence.reason ? `: ${c.silence.reason}` : ''}</span></div><div>${CAN_WRITE ? html`<button class="ghost btn" data-act="aunmute" data-arg="${c.silence.id} ${aboutSilence(c.silence)}" aria-label="Unmute ${c.what}">Unmute</button>` : ''}</div></div>`) : STORE.state.mutes ? html`<p class="mu a-none">Nothing is muted.</p>` : ''}</div>`;
}
function hubMutedCountHTML(){
  if (mutesUnread()) return html`<span class="as-i">${ICON.warn}Mutes not read. Trying again.</span>`;
  const muted = mutedNow(), windows = muted.filter(c => c.window).length, mutes = muted.length - windows;
  const said = [windows && `${windows} window${windows > 1 ? 's' : ''} on`, mutes && `${mutes} mute${mutes > 1 ? 's' : ''}`].filter(Boolean).join(' · ');
  return muted.length ? html`<button class="as-i btn" data-act="mutes"><span class="si a-mute">${I.belloff}</span>${said}${muted.length === 1 ? html`<span class="mu">${untilWords(muted[0].until)}</span>` : ''}</button>` : '';
}

const seg = (id, label, options, value) => html`<div class="seg" id="${id}" role="group" aria-label="${label}">${options.map(([v, text]) => html`<button type="button" class="btn" data-v="${v}" aria-pressed="${value === v}">${text}</button>`)}</div>`;
const segValue = (ui, id) => ui.$(`#${id} [aria-pressed=true]`).dataset.v;

function openHubWindow(id){
  const old = STORE.state.mutes?.windows.find(w => w.id === id);
  const ui = sheet(old ? 'Edit maintenance window' : 'New maintenance window', 'Nothing is sent about what it covers while it is on.', {drawer: true}), {$, alive} = ui;
  let rules = [], groups = [], start, range;
  loadInto(ui, async () => { [rules, groups] = await Promise.all([pages(hubGet, '/alert-rules'), pages(hubGet, '/groups')]); }, form);

  function form(){
    const affects = old?.affects ?? {rules: '*', hosts: '*'};
    const all = {hosts: affects.hosts === '*', rules: affects.rules === '*'};
    const soon = Math.ceil(hubNow() / 3600000) * 3600000;
    const startsAt = old?.starts_at ? Date.parse(old.starts_at) : soon;
    const [from, to] = [startsAt, old?.ends_at ? Date.parse(old.ends_at) : soon + 3600000].map(at => toHubWall(Math.min(at, Date.UTC(9999, 10))));
    range = {s: from.slice(0, 10), st: from.slice(11), e: to.slice(0, 10), et: to.slice(11)};
    const box = (name, items, on) => checks(name, {'mw-groups': 'Groups', 'mw-hosts': 'Hosts', 'mw-rules': 'Rules'}[name], items.map(x => [x.id, x.name]), on === '*' ? [] : on);
    ui.paint(html`
      <div class="m-sec"><label for="mw-name">Window name</label><input class="m-inp" id="mw-name" maxlength="100" placeholder="Monthly kernel patching" value="${old?.name ?? ''}" autocomplete="off"></div>
      <div class="m-stack" data-grow="mw-when-box"><div class="m-sec"><label>Schedule</label>${seg('mw-kind', 'Schedule', [['once', 'Once'], ['weekly', 'Every week']], old?.kind ?? 'once')}</div>
      <div id="mw-once" class="m-sec"><span class="m-lbl" id="mw-range-l">Starts and ends</span><button type="button" class="msel-btn mw-range btn" id="mw-range" aria-haspopup="dialog" aria-expanded="false" aria-labelledby="mw-range-l mw-range-v" aria-describedby="mw-when"><span class="msel-v" id="mw-range-v"></span>${I.caret}</button></div>
      <div id="mw-weekly" class="m-stack">${checks('mw-days', 'Days', Object.entries(DAY_NAMES), old?.weekdays ?? [])}
        <div class="m-grid"><div class="m-sec"><label for="mw-start">Starts at</label>${clockField('mw-start', old?.start_time ?? '02:00', 'Starts at', {note: 'mw-when'})}</div><div class="m-sec"><label for="mw-mins">Lasts</label><div class="m-num"><input class="m-inp mono" id="mw-mins" type="number" min="1" max="10080" value="${old?.duration_minutes ?? 60}" inputmode="numeric"><span class="m-u">min</span></div></div></div></div>
      <p class="m-note" id="mw-when"></p></div>
      <div class="m-stack" data-grow="mw-hosts-box"><div class="m-sec"><label>Hosts</label>${seg('mw-where', 'Hosts', [['all', 'All hosts'], ['some', 'Chosen']], all.hosts ? 'all' : 'some')}</div>
      <div id="mw-where-some" class="m-stack">${box('mw-groups', groups, affects.groups ?? [])}${box('mw-hosts', hostsByName(), affects.hosts)}
        <p class="m-note">A group covers its hosts and the checks filed in that group. A check on one of these hosts that sits in another group, or in none, is not covered: tick the host itself to cover it.</p></div></div>
      <div class="m-stack" data-grow="mw-rules-box"><div class="m-sec"><label>Alert rules</label>${seg('mw-what', 'Alert rules', [['all', 'All rules'], ['some', 'Chosen']], all.rules ? 'all' : 'some')}</div>
      <div id="mw-what-some">${box('mw-rules', rules.filter(r => !untouched(r) || affects.rules.includes(r.id)), affects.rules)}</div></div>
      <p class="m-info" id="mw-uptime"></p>
      ${old ? html`<label class="m-chk"><input type="checkbox" id="mw-enabled" ${old.enabled ? html`checked` : ''}><span>Switched on</span></label>` : ''}
      <p class="m-ferr" id="mw-err" role="alert" hidden></p>
      <div class="m-foot">${old ? html`<button class="ghost danger btn" id="mw-delete">Delete window</button>` : ''}<span class="sp"></span><button class="ghost btn" id="mw-cancel">Cancel</button><button class="ghost primary btn" id="mw-save">${old ? 'Save window' : 'Create window'}</button></div>`, '#mw-name');
    for (const group of ui.body.querySelectorAll('.seg')) group.onclick = e => {
      const picked = e.target.closest('button'); if (!picked) return;
      group.querySelectorAll('button').forEach(b => b.setAttribute('aria-pressed', String(b === picked)));
      placePill(group, pillStill() ? 'snap' : 'live');
      sync();
    };
    ui.body.oninput = sync;
    const trigger = $('#mw-range');
    const pick = () => openRangeCalendar(trigger, range, next => { range = next; sync(); }, !!old);
    trigger.onclick = pick;
    trigger.onkeydown = e => { if (e.key === 'ArrowDown' || e.key === 'ArrowUp'){ e.preventDefault(); pick(); } };
    $('#mw-cancel').onclick = closeModal;
    $('#mw-save').onclick = e => save(e.currentTarget);
    if (old) $('#mw-delete').onclick = remove;
    sync();
    start = values();
  }
  function values(){
    const kind = segValue(ui, 'mw-kind'), where = segValue(ui, 'mw-where'), mins = $('#mw-mins').value.trim();
    const when = kind === 'once' ? {starts_at: `${range.s}T${range.st}`, ends_at: `${range.e}T${range.et}`}
      : {weekdays: ticked(ui.body, 'mw-days'), start_time: clockValue($('#mw-start').value), duration_minutes: mins === '' ? NaN : Number(mins)};
    const affects = {rules: segValue(ui, 'mw-what') === 'all' ? '*' : ticked(ui.body, 'mw-rules'), hosts: where === 'all' ? '*' : ticked(ui.body, 'mw-hosts')};
    if (where === 'some' && ui.body.querySelector('#mw-groups input:checked')) affects.groups = ticked(ui.body, 'mw-groups');
    return {name: $('#mw-name').value.trim(), kind, ...when, affects, ...(old ? {enabled: $('#mw-enabled').checked} : {})};
  }
  function sync(){
    const v = values();
    $('#mw-once').hidden = v.kind !== 'once';
    $('#mw-weekly').hidden = v.kind !== 'weekly';
    $('#mw-where-some').hidden = v.affects.hosts === '*';
    $('#mw-what-some').hidden = v.affects.rules === '*';
    const counted = v.affects.rules === '*' || rules.some(r => r.kind === 'check_failing' && v.affects.rules.includes(r.id));
    $('#mw-uptime').textContent = counted ? 'Checks it covers are not counted against uptime while it is on.' : 'Uptime still counts them: no rule about a failing check is chosen.';
    const once = v.kind === 'once', backwards = once && !rangeEnds(range), zone = `the hub’s time zone, ${hubZone()}`;
    setHTML($('#mw-range-v'), html`<span>${dayLabel(range.s)} ${range.st} →</span> <span>${dayLabel(range.e)} ${range.et}</span>`);
    $('#mw-range').removeAttribute('aria-invalid');
    $('#mw-range').setAttribute('aria-describedby', 'mw-when');
    $('#mw-range-err')?.remove();
    const said = $('#mw-when');
    said.classList.toggle('bad', backwards);
    setHTML(said, !once ? v.start_time && validMinutes(v.duration_minutes) ? html`<b>${weeklyEndText(v)}</b> · in ${zone}.` : html`Times are in ${zone}.` : backwards ? html`It has to end after it starts.` : html`<b>${lengthText(range)}</b> · in ${zone}.`);
    $('#mw-err').hidden = true;
  }
  function problem(v){
    if (!v.name) return ['#mw-name', 'Give the window a name.'];
    if (v.kind === 'once' && !rangeEnds(range)) return [null, 'It has to end after it starts.'];
    if (v.kind === 'weekly' && !v.weekdays.length) return [null, 'Tick at least one day.'];
    if (v.kind === 'weekly' && !v.start_time) return ['#mw-start', 'Set when it starts, as HH:MM.'];
    if (v.kind === 'weekly' && !validMinutes(v.duration_minutes)) return ['#mw-mins', 'Lasts must be 1 to 10080 min.'];
    if (old && v.kind === start.kind && JSON.stringify(v.affects) === JSON.stringify(start.affects)) return;
    if (v.affects.hosts !== '*' && !v.affects.hosts.length && !v.affects.groups) return [null, 'Tick a group or a host, or choose All hosts.'];
    if (v.affects.rules !== '*' && !v.affects.rules.length) return [null, 'Tick a rule, or choose All rules.'];
  }
  async function save(button){
    const v = values(), wrong = problem(v);
    if (wrong){
      const [field, message] = wrong;
      if (field) return fieldErr($(field), message);
      $('#mw-err').textContent = message; $('#mw-err').hidden = false;
      return;
    }
    const changed = Object.fromEntries(Object.entries(v).filter(([key, value]) => !old || JSON.stringify(value) !== JSON.stringify(start[key])));
    for (const key of ['starts_at', 'ends_at']) if (changed[key]) changed[key] = fromHubWall(changed[key]);
    if (old && !Object.keys(changed).length) return closeModal();
    button.disabled = true;
    try { await STORE.request(old ? 'PATCH' : 'POST', old ? `/maintenance-windows/${id}` : '/maintenance-windows', changed); }
    catch (error) {
      if (old && error.status === 404) return gone();
      button.disabled = false;
      const inputs = {name: '#mw-name', starts_at: '#mw-range', ends_at: '#mw-range', start_time: '#mw-start', duration_minutes: '#mw-mins'};
      return showError(error, {button, inputs: Object.fromEntries(Object.entries(inputs).map(([field, selector]) => [field, $(selector)]))});
    }
    await STORE.readMutes();
    if (alive()) closeModal();
    toast(`${old ? 'Saved' : 'Added'} maintenance window “${v.name}”`);
  }
  async function gone(said = 'That window was deleted meanwhile.'){
    await STORE.readMutes();
    if (alive()){
      closeModal();
      document.querySelector('#top [data-act=newwin]')?.focus({preventScroll: true});
    }
    toast(said);
  }
  function remove(){
    confirmIn(ui, {id: 'mw-delete', keep: 'Keep window', remove: 'Delete window', text: html`<b>Delete ${old.name}?</b> If it is on now, what is still broken is sent once.`,
      run: async () => {
        try { await STORE.request('DELETE', `/maintenance-windows/${id}`); }
        catch (error) { if (error.status === 404) return gone(); throw error; }
        await gone(`Deleted maintenance window “${old.name}”`);
      }});
  }
}
