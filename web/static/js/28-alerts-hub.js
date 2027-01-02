let HUB_ALERTS = null, hubEditorGuards = null;
const CHANNEL_KINDS = {
  ntfy: {name: 'ntfy (phone app)', call: 'Phone', type: 'ntfy', fields: [['base_url', 'Server', 'https://ntfy.sh'], ['topic', 'Topic', 'Empty makes a secret one'], ['access_token', 'Access token (optional)', 'Only if the server asks']]},
  telegram: {name: 'Telegram', call: 'Telegram', type: 'telegram', fields: [['bot_token', 'Bot token', 'From @BotFather'], ['chat_id', 'Chat ID', '-100123456789 or @channel'], ['message_thread_id', 'Topic ID (optional)', 'Only for a group with topics']]},
  discord: {name: 'Discord', call: 'Discord', type: 'webhook', fields: [['url', 'Webhook URL', 'https://discord.com/api/…']]},
  slack: {name: 'Slack', call: 'Slack', type: 'webhook', fields: [['url', 'Webhook URL', 'https://hooks.slack.com/services/…']]},
  json: {name: 'Webhook (JSON)', call: 'Webhook', type: 'webhook', fields: [['url', 'URL', 'https://example.com/hook'], ['header_name', 'Header name (optional)', 'Authorization'], ['header_value', 'Header value (optional)', 'Bearer …']]},
};
const SHOWN_FIELDS = ['base_url', 'chat_id', 'message_thread_id', 'header_name'];
const TELEGRAM_LINK = /^(?:https?:\/\/)?t\.me\//i;
const MESSAGE_LINK = /^(?:https?:\/\/)?t\.me\/(?:c\/(\d{1,12})|([a-z]\w{3,31}))\/(?:(\d+)\/)?(\d+)(?:\?(.*))?$/i;
const HIDDEN_INPUTS = ['access_token', 'bot_token', 'header_value'];
const REMOVABLE = ['access_token', 'header_name', 'header_value'];
const METRICS = {cpu: 'CPU usage %', disk: 'Disk used %', mem_available: 'Available memory %'};

async function pages(get, path){
  const items = [];
  let cursor = '';
  do {
    const page = await get(`${path}${path.includes('?') ? '&' : '?'}limit=200${cursor}`);
    items.push(...page.items);
    cursor = page.next_cursor ? '&cursor=' + encodeURIComponent(page.next_cursor) : '';
  } while (cursor);
  return items;
}
const hubGet = path => STORE.request('GET', path);
const hubWrite = async (method, path, body) => {
  const answer = await STORE.submit(method, path, body);
  keepRow(path.startsWith('/channels') ? 'channels' : 'rules', answer);
  return answer;
};
function keepRow(list, row){
  const old = HUB_ALERTS?.[list].find(r => r.id === row?.id);
  if (!old) return;
  Object.assign(old, row);
  paintAlerts(STORE.state);
}
const hubNow = () => Date.now() + STORE.state.offset;
const hubZone = () => STORE.state.settings?.timezone ?? 'UTC';
const hostsByName = () => [...STORE.state.hosts.values()].sort((a, b) => a.name.localeCompare(b.name, undefined, {numeric: true}));
const mergedList = (now, before, after) => [...now.filter(x => after.includes(x) || !before.includes(x)), ...after.filter(x => !before.includes(x) && !now.includes(x))];
const agoOf = iso => `${durationText(hubNow() - Date.parse(iso))} ago`;
const dayText = (at, more) => new Intl.DateTimeFormat('en-GB', {timeZone: hubZone(), day: 'numeric', month: 'short', ...more}).format(at);

const ALERTS_CHANGED_BY = {'rule.state_changed': ['rules'], 'incident.changed': ['rules'], 'host.deleted': ['rules'], 'hub.status_changed': ['rules', 'channels']};
function alertsData(){
  return {key: `alerts/${AL.rule}`, keep: 'alerts', own: ['history'],
    stale: (name, body) => name === 'host.updated' && body.edited ? ['rules', 'groups'] : ALERTS_CHANGED_BY[name],
    load: async (get, had, due) => {
      const fresh = part => !had || due.has('all') || due.has(part);
      const read = (part, path) => fresh(part) ? pages(get, path) : had[part];
      const [rules, channels, groups, presets] = await Promise.all([read('rules', '/alert-rules'), read('channels', '/channels'), read('groups', '/groups'), had?.presets ?? get('/alert-rules/presets').then(list => list.items)]);
      const checks = !rules.some(r => r.scope.type === 'check') ? [] : fresh('rules') || !had.checks.length ? await pages(get, '/checks') : had.checks;
      const picked = rules.some(r => r.id === AL.rule && !untouched(r)) || AL.rule === AL.fresh ? AL.rule : rules.find(r => !untouched(r))?.id;
      const history = had?.history?.id === picked && !fresh('rules') && !fresh('history') ? had.history : picked ? {id: picked, episodes: (await get(`/alert-rules/${picked}/history`)).episodes} : null;
      return {rules, presets, channels, groups, checks, history};
    }};
}
function paintAlerts(s){
  if (!s.me){ HUB_ALERTS = null; delete AL.beat; }
  else if (s.screen?.key.startsWith('alerts/') && s.screen.data) HUB_ALERTS = s.screen.data;
  else if (HUB_ALERTS && s.screen?.key === 'hosts' && s.screen.data) HUB_ALERTS = {...HUB_ALERTS, groups: s.screen.data.groups};
  const data = HUB_ALERTS, context = {now: hubNow(), hosts: s.hosts, groups: data?.groups ?? [], checks: new Map((data?.checks ?? []).map(c => [c.id, c])), silent: new Set((data?.channels ?? []).filter(c => !c.enabled || c.needs_reentry).map(c => c.id))};
  const offered = (data?.rules ?? []).find(untouched);
  RULES.splice(0, RULES.length, ...(data?.rules ?? []).filter(r => !untouched(r)).map(r => {
    const row = ruleRow(r, context), muted = heldFor({rule: r.id});
    return {...row, muted, st: row.st !== 'muted' ? row.st : r.status.firing.length ? 'firing' : 'ok', ...(AL.busy.has(r.id) ? {on: AL.busy.get(r.id)} : {})};
  }));
  CHANNELS.splice(0, CHANNELS.length, ...(data?.channels ?? []).map(c => ({...c, kind: channelKind(c), rule_count: RULES.filter(r => r.api.channels.some(x => x.id === c.id)).length})));
  PRESETS.splice(0, PRESETS.length, ...(data?.presets ?? []).filter(p => p.available && (offered?.preset_key === p.key || !data.rules.some(r => r.preset_key === p.key)))
    .map(p => ({id: p.key, name: p.name, kind: p.rule.kind, sub: `${p.description.replace(/\.$/, '').replaceAll(' %', '%')} · ${URG[p.rule.urgency].name}`})));
}
const untouched = r => r.preset_key === 'ram_low' && !r.enabled && r.updated_at === r.created_at;
function hubWaitingHTML(){
  if (HUB_ALERTS) return '';
  const error = STORE.state.screen?.error;
  return error ? html`<p class="mu u-none">${error.message} Trying again.</p>` : renderSkeleton();
}

const hubRouteLine = u => {
  if (u === 'log') return 'Timeline and dashboard only · never pushes';
  const group = RULES.filter(r => r.urg === u), on = group.filter(r => r.on);
  const names = [...new Set((on.length ? on : group).flatMap(r => r.reached))];
  return names.length ? `${names.join(', ')} · ${routeWhen(u)}` : 'No working channel';
};
const hubHeldHTML = r => r.held?.length ? html`<div data-grow="asupp-${r.id}"><div class="asupp"><span>↳ ${r.held.length} ${r.held.length === 1 ? 'alert' : 'alerts'} held back while a host is down</span><button class="btn" data-act="asupp" data-arg="${r.id}">Show</button></div><div class="asupp-list" hidden>${joinHTML(r.held.map(h => html`<span class="mono">${h.host.name}</span> ${h.rule_name}${h.check ? ` (${h.check.name})` : ''}`), ' · ')}</div></div>` : '';

const PREVIEWS = new Map();
function previewOf(metric, {type, id}){
  const scope = id ? {type, id} : {type}, key = JSON.stringify([metric, scope]);
  if (!PREVIEWS.has(key)) PREVIEWS.set(key, {data: null, error: '', next: 0, busy: false});
  const p = PREVIEWS.get(key);
  if (!p.busy && Date.now() >= p.next){
    const below = metric === 'mem_available';
    p.busy = true;
    STORE.request('POST', '/alert-rules/preview', {kind: 'metric_threshold', scope, params: {metric, operator: below ? 'below' : 'above', threshold: below ? 100 : 1}})
      .then(data => {
        Object.assign(p, {data, error: '', next: Date.now() + 60000});
        setTimeout(() => { if (!document.hidden) paintGuards(); }, 60001);
      }, error => {
        if (error.status !== 429) Object.assign(p, {data: null, error: error.message});
        p.next = Date.now() + (error.retryAfter || 30) * 1000;
        setTimeout(paintGuards, p.next - Date.now());
      })
      .finally(() => { p.busy = false; paintGuards(); });
  }
  return p;
}
const nowVerb = minutes => minutes ? 'Over the line right now on' : 'Fires right now on';
function fireHTML(metric, scope, threshold, verb){
  const p = previewOf(metric, scope);
  if (!p.data) return {hot: false, text: p.error ? `Could not check what fires now. ${p.error}` : 'Checking what fires right now…'};
  if (p.data.no_hosts_in_scope) return {hot: false, text: 'No host in this scope yet.'};
  const hits = p.data.firing_now.filter(f => metric === 'mem_available' ? f.value < threshold : f.value > threshold);
  const named = hits.flatMap(f => {
    const disks = metric === 'disk' ? STORE.state.hosts.get(f.host.id)?.latest?.disks?.filter(d => !d.file_manager && !STORE.state.hosts.get(f.host.id).alerts_off_mounts?.includes(d.mount) && d.used_pct > threshold) : null;
    return disks?.length ? disks.map(d => ({name: d.mount === '/' ? f.host.name : `${f.host.name} ${shortMount(d.mount)}`, value: d.used_pct})) : [{name: f.host.name, value: f.value}];
  });
  return {hot: hits.length > 0, text: hits.length ? html`${verb} ${joinHTML(named.slice(0, 5).map(n => html`<b class="mono">${n.name}</b> (${nearText(n.value, threshold, metric === 'disk')}%)`), ', ')}${named.length > 5 ? ` and ${named.length - 5} more` : ''}.` : 'Nothing in scope is over the line right now.'};
}
const draftOf = (r, k) => AL.draft?.id === r.id && AL.draft.k === k ? AL.draft : null;
function hubGuardHTML(r){
  const {kind, params, scope} = r.api;
  if (kind !== 'metric_threshold' || !params.metric) return '';
  const draft = draftOf(r, 'threshold'), threshold = draft ? chipNum(draft.v) : params.threshold;
  if (!(threshold >= 1 && threshold <= 100)) return html`<p class="a-guard" id="aguard" hidden></p>`;
  const {hot, text} = fireHTML(params.metric, scope, threshold, r.on ? nowVerb(r.api.for_seconds) : 'Would be over the line right now on');
  return html`<p class="a-guard${hot ? ' warn' : ''}" id="aguard">${text}</p>`;
}
function paintGuards(){
  const r = rById(AL.rule), el = document.getElementById('aguard');
  if (r?.api && el) swapHTML(el, hubGuardHTML(r));
  hubEditorGuards?.();
}

const BROKEN_WHY = {
  'scope host deleted': 'Its host was deleted. Edit the rule to pick a new scope.',
  'scope group deleted': 'Its group was deleted. Edit the rule to pick a new scope.',
  'scope check deleted': 'Its check was deleted. Edit the rule to pick a new scope.',
};
const namesText = names => names.length > 2 ? `${names.slice(0, 2).join(', ')} and ${names.length - 2} more` : names.join(' and ');
const NO_VALUE = {disk_forecast: 'Not enough history yet for', check_failing: 'No result yet from', cert_expiry: 'No certificate read yet for'};
function silentText({kind, status}){
  const by = reason => (status.no_data ?? []).filter(s => s.reason === reason).map(s => s.subject_name);
  const quiet = by('not_reporting'), offline = by('offline'), empty = by('no_value');
  return [
    quiet.length && `No data from ${namesText(quiet)}.`,
    offline.length && `${namesText(offline)} ${offline.length === 1 ? 'is offline and already has its own alert' : 'are offline and already have their own alerts'}.`,
    empty.length && `${NO_VALUE[kind] ?? 'No reading for this rule from'} ${namesText(empty)}.`,
  ].filter(Boolean).join(' ');
}
const OVER = {disk_forecast: ['is filling up', 'are filling up', 'it stays that way'], check_failing: ['is failing', 'are failing', 'it keeps failing'], cert_expiry: ['has a certificate about to expire', 'have certificates about to expire', 'it is not renewed']};
function pendingText({kind, status}){
  const [first, ...more] = status.pending ?? [];
  if (!first) return 'Over the line. It alerts if it stays there.';
  const [is, are, stays] = OVER[kind] ?? ['is over the line', 'are over the line', 'it stays there'];
  const who = more.length ? `${first.subject_name} and ${more.length} more ${are}` : `${first.subject_name} ${is}`;
  const whom = more.length ? ` for ${first.subject_name}` : '';
  return first.alerts_at ? `${who}. Alerts${whom} at ${clockText(Date.parse(first.alerts_at), hubZone()).slice(0, 5)} if ${stays}.` : `${who}. It alerts when the server reports again, if ${stays}.`;
}
function hubKickHTML(r){
  const silent = silentText(r.api);
  return html`${hubStateHTML(r)}${silent ? html`<span>${silent}</span>` : ''}`;
}
function hubStateHTML(r){
  const st = ruleState(r), {status, urgency} = r.api;
  if (st === 'muted') return html`<span class="sevline ack">${ruleIcon(r, st)}${lastText(r, st)}</span><span>${causeText(r.muted.main)}.${r.subjects.length ? ` Still firing: ${r.subjects.join(', ')}.` : ''} ${r.noChannel ? `${r.noChannel}, so nothing is sent either way.` : ringText(r.urg, r.muted.until)}</span>`;
  if (st === 'firing') return html`<span class="sevline ${urgency === 'wake' ? 'crit' : urgency === 'today' ? 'warn' : 'ack'}">${ruleIcon(r, st)}Firing</span><span>${r.subjects.join(', ')} · started ${agoOf(status.firing[0]?.since ?? status.last_fired_at)}</span>${status.firing.map(f => {
    const incident = STORE.state.incidents?.items.find(i => i.id === f.incident_id), held = heldFor(incident ? incidentTarget(incident) : {...hostTarget(f.subject_id), rule: r.id});
    return held ? html`<span>${f.subject_name} muted ${untilWords(held.until)}</span>` : '';
  })}`;
  if (status.health === 'broken') return html`<span class="sevline warn">${ruleIcon(r, st)}Broken</span><span>${BROKEN_WHY[status.health_message] ?? 'Its saved settings cannot be read. Edit the rule to set them again.'}</span>`;
  if (st === 'off') return html`<span class="u-okline">Off</span><span>not checked</span>`;
  if (status.health === 'no_data') return html`<span class="sevline ack">${ruleIcon(r, st)}No data</span><span>Nothing in scope reports what this rule watches.</span>`;
  if (st === 'pending') return html`<span class="sevline warn">${ruleIcon(r, st)}Pending</span><span>${pendingText(r.api)}</span>`;
  return html`<span class="u-okline">Quiet</span><span>${status.last_fired_at ? `last fired ${r.last}` : 'never fired'}</span>`;
}
function hubHistoryHTML(r){
  const episodes = HUB_ALERTS?.history?.id === r.id ? HUB_ALERTS.history.episodes : null, n = episodes?.length;
  const when = iso => `${dayText(Date.parse(iso))} ${clockText(Date.parse(iso), hubZone()).slice(0, 5)}`;
  return html`<div class="a-card a-hist" id="abt"><div class="a-ch"><b>${episodes == null ? 'Loading the last 7 days…' : n ? `Fired ${n} ${n === 1 ? 'time' : 'times'} in the last 7 days` : 'Has not fired in the last 7 days'}</b></div>${strip7(r, ruleState(r), ' big')}<div class="xaxis mono">${[7, 14 / 3, 7 / 3].map(days => html`<span>${dayText(hubNow() - days * 86400000)}</span>`)}<span>now</span></div>${(episodes ?? []).slice(0, 8).map(e => html`<div class="a-ll a-ep"><span class="mono">${when(e.started_at)}</span><span class="mono" title="${e.subject_name}">${e.subject_name}</span><span>${e.ended_at ? durationText(Date.parse(e.ended_at) - Date.parse(e.started_at)) : 'still firing'}</span></div>`)}</div>`;
}
const spanText = seconds => [[seconds / 3600 | 0, 'h'], [seconds / 60 % 60 | 0, 'min'], [seconds % 60, 's']].filter(([n]) => n).map(([n, unit]) => `${n} ${unit}`).join(' ');
const remindText = seconds => seconds ? `Every ${spanText(seconds)}` : 'Don’t repeat';
const remindFor = urgency => urgency === 'wake' ? 1800 : 14400;
const remindAfter = (seconds, from, to) => seconds === remindFor(from) ? remindFor(to) : seconds;
const remindsText = seconds => `Reminds at least every ${spanText(seconds)} until acknowledged`;
const remindOptions = (...also) => [...[...new Set([900, 1800, 3600, 14400, 43200, 86400, ...also])].filter(Boolean).sort((a, b) => a - b), 0].map(seconds => ({value: String(seconds), label: remindText(seconds)}));
function hubWhoHTML(r){
  const {urgency, remind_every_seconds, notify_on_clear} = r.api;
  const seg = CAN_WRITE ? html`<div class="seg a-urg" role="group" aria-label="Urgency">${URG_ORDER.map(u => html`<button class="btn" data-act="aurg" data-arg="${u}" aria-pressed="${urgency === u}">${URG[u].name}</button>`)}</div>` : html`<p class="a-dest">${URG[urgency].name}</p>`;
  const where = urgency === 'log' ? html`<span>Timeline only</span><span class="mu">Shows on the dashboard and in the host’s timeline. Never pushes.</span>`
    : r.reached.length ? html`<span>${r.reached.join(', ')}</span><span class="mu">${pushText(urgency)}</span>`
    : html`<span class="warn-ink">${r.noChannel}: nobody is told when this fires.</span>${CAN_WRITE ? CHANNELS.length ? html`<span><button class="chart-act btn" data-act="aedit" data-arg="${r.id}">Choose channels</button></span>` : html`<span><button class="chart-act btn" data-act="newchan">Add channel</button></span>` : ''}`;
  return html`<div class="u-sec"><h3>Who hears about it</h3>${seg}<div id="adest" class="a-dest">${where}</div>
    ${urgency === 'log' ? '' : html`<div class="a-opts"><span>${remind_every_seconds ? remindsText(remind_every_seconds) : 'No reminders'}</span><span>${notify_on_clear ? 'Tells you when it clears' : 'Says nothing when it clears'}</span></div>`}</div>`;
}
const ruleCovers = (scope, h) => scope.type === 'all' || scope.id === (scope.type === 'group' ? h.group.id : h.id);
function unwatchedHTML({kind, params, scope}){
  if (kind !== 'disk_forecast' && params.metric !== 'disk') return '';
  const off = [...STORE.state.hosts.values()].filter(h => ruleCovers(scope, h))
    .flatMap(h => (h.alerts_off_mounts ?? []).map(mount => `${shortMount(mount)} on ${h.name}`)).sort();
  return off.length ? html`<p class="a-off">${I.belloff}<span>Not watched: ${off.join(', ')}</span></p>` : '';
}
function hubDetHTML(r){
  if (!r) return emptyHTML('No rules here', RULES.length ? 'Try another filter.' : CAN_WRITE ? 'New rule adds the first one.' : 'An admin can add one.');
  const draft = AL.draft?.id === r.id ? AL.draft : null;
  const sent = r.sent.map(t => AL.draft && t.k === AL.draft.k && r.id === AL.draft.id ? {...t, v: AL.draft.v} : t), error = AL.draft?.id === r.id ? AL.draft.error : '';
  return html`<button class="u-close btn" data-act="uclose" aria-label="Close detail">${I.x}</button><div class="udet-in adet">
    <div class="u-kick" id="akick">${hubKickHTML(r)}</div>
    <h2>${r.name}</h2>
    ${CAN_WRITE ? html`<div class="u-acts">${muteButtonHTML('rule', r.id, {off: !r.on})}<button class="ghost btn" data-act="aedit" data-arg="${r.id}">Edit</button>${r.api.is_system ? '' : html`<button class="ghost btn" data-act="adup" data-arg="${r.id}">Duplicate</button>`}<span class="sp"></span><button class="a-sw btn" data-act="atoggle" data-arg="${r.id}" role="switch" aria-checked="${r.on}" aria-label="${r.on ? 'Turn off' : 'Turn on'} this rule"><i></i></button></div>` : ''}
    <div class="a-sent-ed" id="asent">${sentHTML(sent)}</div>
    <p class="a-err" id="aerr" ${error ? '' : html`hidden`}>${error}</p>
    ${unwatchedHTML(r.api)}
    ${hubGuardHTML(r)}
    ${hubHistoryHTML(r)}
    ${hubWhoHTML(r)}
    <div class="u-sec"><h3>What to do when it fires <span class="mu">sent with the alert</span></h3><div class="a-todo">${todoHTML(r.todo)}</div>${r.api.kind === 'backup_stale' && offers('backups') ? html`<p class="a-dest"><a class="hostlink" href="#/settings/backups">Open Backups${I.arrow}</a></p>` : ''}</div>
  </div>`;
}
const hubChipErr = (r, t, value) => r.api.kind === 'host_offline' && !(chipNum(value) >= 1 && chipNum(value) <= 120) ? 'Enter a number from 1 to 120 min.' : chipErr(t, value);
function hubChipInput(input, r){
  const t = r.sent.find(x => x.k === input.dataset.chip); if (!t) return;
  const error = hubChipErr(r, t, input.value), message = document.getElementById('aerr');
  AL.draft = {id: r.id, k: t.k, v: input.value, error};
  input.closest('.ach').classList.toggle('bad', !!error);
  input.setAttribute('aria-invalid', String(!!error));
  message.hidden = !error; message.textContent = error;
  paintGuards();
}
function hubChipSave(input){
  const r = rById(AL.rule), t = r?.sent.find(x => x.k === input.dataset.chip); if (!t || hubChipErr(r, t, input.value)) return;
  const n = chipNum(input.value), k = t.k;
  if (n === t.v){ AL.draft = null; return; }
  const patch = k === 'for' ? {for_seconds: Math.round(n * 60)} : {params: k === 'uptime_below_minutes' ? {uptime_below_seconds: Math.round(n * 60)} : {[k]: n}};
  const draft = AL.draft = {id: r.id, k, v: input.value, error: ''};
  hubWrite('PATCH', `/alert-rules/${r.id}`, patch).then(() => {
    if (AL.draft !== draft) return;
    AL.draft = null;
    render();
  }, error => {
    if (AL.draft !== draft) return;
    draft.error = error.fields?.some(f => f.field === 'params.clear_threshold') ? 'The clear level has to stay on the safe side of the line. Change it too.' : error.fields?.[0]?.message ?? error.message;
    render();
  });
}
document.addEventListener('change', e => {
  const input = e.target.closest?.('input[data-chip]');
  if (input && !DEMO && S.route === 'alerts') hubChipSave(input);
});

const refusedRule = error => {
  if (error.code !== 'no_destination') showError(error);
  else if (CHANNELS.length) toast('No channel is the default for that level. Edit a channel and tick the level under Default for.', {duration: 8000});
  else toast('No channel yet. Add one first.', {action: 'Add channel', onAction: () => openHubChannel()});
};
const goRule = id => { AL.tab = 'rules'; AL.filter = 'all'; AL.rule = AL.fresh = id; narrow() ? openDetail('alerts', id) : go('#/alerts/' + id); };
const HUB_ACTS = {
  atoggle: async id => {
    const r = rById(id); if (!r) return;
    const pending = AL.busy.has(id), on = !(AL.busy.get(id) ?? r.on);
    AL.busy.set(id, on); r.on = on; paintRule(r);
    if (pending) return;
    try {
      let sent;
      do { sent = AL.busy.get(id); await hubWrite('PATCH', `/alert-rules/${id}`, {enabled: sent}); } while (AL.busy.get(id) !== sent);
    } catch (error) { showError(error); }
    AL.busy.delete(id);
    paintAlerts(STORE.state);
    if (rById(id)) paintRule(rById(id));
  },
  aurg: urgency => {
    const r = rById(AL.rule); if (!r || r.urg === urgency) return;
    const ids = urgency === 'log' || r.api.channels.length ? [] : CHANNELS.filter(c => c.default_urgencies.includes(urgency)).map(c => c.id);
    const was = r.api.remind_every_seconds, remind = remindAfter(was, r.urg, urgency);
    hubWrite('PATCH', `/alert-rules/${r.id}`, {urgency, ...(remind === was ? {} : {remind_every_seconds: remind}), ...(ids.length ? {channel_ids: ids} : {})})
      .then(() => { if (remind !== was && urgency !== 'log') toast(remindsText(remind)); }, refusedRule);
  },
  apreset: key => {
    const preset = PRESETS.find(p => p.id === key); if (!preset) return;
    const seeded = HUB_ALERTS.rules.find(r => untouched(r) && r.preset_key === key);
    (seeded ? hubWrite('PATCH', `/alert-rules/${seeded.id}`, {enabled: true}) : hubWrite('POST', '/alert-rules', {preset_key: key, kind: preset.kind, name: preset.name}))
      .then(rule => goRule(rule.id), refusedRule);
  },
  aedit: id => openHubRule(rById(id).api),
  adup: id => openHubRule(rById(id).api, {}, true),
  newrule: () => openHubRule(null),
  chartalert: host => openHubRule(null, {host}),
  atest: id => hubTest(id),
  amute: arg => hubMute(arg),
  aunmute: arg => hubUnmute(arg),
  mutes: () => openAlertsTab('maintenance'),
  newwin: () => openHubWindow(),
  winedit: id => openHubWindow(id),
  aquiet: () => hubQuiet(),
  qedit: () => openQuietHours(),
  hbopen: () => openBeat(),
  hbedit: () => openHeartbeat(),
  hbtest: () => hubBeatTest(),
  newchan: () => openHubChannel(),
  chedit: id => openHubChannel(id),
};
for (const [name, hub] of Object.entries(HUB_ACTS)){
  const demo = ACT[name];
  ACT[name] = arg => (DEMO ? demo : hub)(arg);
}

async function hubTest(id){
  if (AL.send[id]) return;
  const seen = CHANNELS.find(c => c.id === id)?.last_test_at;
  AL.send[id] = true; delete AL.note[id];
  if (S.route === 'alerts') render();
  let outcome;
  try {
    const result = await hubWrite('POST', `/channels/${id}/test`);
    const at = result.tested_at;
    keepRow('channels', {id, last_test_at: at, last_test_ok: result.ok, last_error: result.ok ? null : result.error, ...(result.ok ? {last_success_at: at} : {last_error_at: at})});
    outcome = {ok: result.ok, error: result.error};
  } catch (error) {
    const why = {channel_disabled: 'This channel is off. Switch it on in Edit first.', secret_needs_reentry: 'Its secrets cannot be read. Open Edit and type them again.'};
    const text = why[error.code] ?? (error.unreachable ? 'Lost the connection to hostwatch before the provider answered. Reload to see the result.' : error.message);
    AL.note[id] = {text, seen};
    outcome = {refused: text};
  }
  delete AL.send[id];
  if (S.route === 'alerts') render();
  return outcome;
}
const resultHTML = (ok, when, text) => html`<span class="a-r1${ok ? '' : ' bad'}">${ok ? ICON.ok : ICON.crit}<b>${ok ? 'Delivered' : 'Failed'}</b><span class="mu">${when}</span></span><span class="mu">${text}</span>`;
const deliveredText = type => type === 'ntfy' ? 'The server took it. If your phone stays quiet, check the topic you subscribed to.' : 'The service took it. Check that it arrived.';
function hubChanResHTML(c){
  if (AL.send[c.id]) return html`<span class="mu">Sending a test…</span>`;
  if (AL.note[c.id]?.seen === c.last_test_at) return html`<span class="warn-ink">${AL.note[c.id].text}</span>`;
  if (c.last_error) return resultHTML(false, agoOf(c.last_error_at ?? c.last_test_at), sendProblem(c.last_error, c.kind));
  const sent = Math.max(Date.parse(c.last_success_at) || 0, c.last_test_ok ? Date.parse(c.last_test_at) : 0);
  if (!sent) return html`<span class="mu">No test sent yet</span>`;
  return resultHTML(true, agoOf(new Date(sent).toISOString()) + (Date.parse(c.updated_at) > sent ? ', before the last edit' : ''), deliveredText(c.type));
}
function hubChanRowHTML(c){
  const level = URG_ORDER.filter(u => c.default_urgencies.includes(u)).map(u => URG[u].name).join(', ');
  const trouble = c.needs_reentry ? 'Its saved secrets cannot be read. Edit it and type them again.' : c.enabled ? '' : 'Switched off';
  return html`<div class="a-mrow a-chan" data-ch="${c.id}"><div><b>${c.name}</b><span class="mu">${CHANNEL_KINDS[c.kind]?.name ?? c.type}${c.type === 'ntfy' && c.summary ? html` · <span class="mono">${c.summary}</span>` : ''}</span><span class="mu">${level ? `Default for ${level}` : 'No default'} · ${c.rule_count} ${c.rule_count === 1 ? 'rule' : 'rules'}</span>${trouble ? html`<span class="warn-ink">${trouble}</span>` : ''}</div><div class="a-res" role="status">${hubChanResHTML(c)}</div><div>${CAN_WRITE ? html`<span class="u-acts">${CHANNEL_KINDS[c.kind] ? html`<button class="ghost btn" data-act="chedit" data-arg="${c.id}" aria-label="Edit ${c.name}">Edit</button>` : ''}<button class="ghost btn a-test" data-act="atest" data-arg="${c.id}" aria-label="Send test to ${c.name}"${AL.send[c.id] ? html` data-busy aria-busy="true"` : ''}>${AL.send[c.id] ? 'Sending…' : 'Send test'}</button></span>` : ''}</div></div>`;
}
function hubChanHTML(){
  return html`<div class="a-page"><div class="a-pagehead"><div><h2>Channels</h2><p class="mu">Where alerts go. A channel that is the default for a level is connected to the rules of that level.</p></div></div>
    ${CHANNELS.length ? CHANNELS.map(hubChanRowHTML) : html`<p class="mu a-none">No channel yet, so nobody is told when a rule fires.${CAN_WRITE ? ' Start with ntfy on your phone.' : ''}</p>`}
    ${hubBeatRowHTML()}</div>`;
}

const checks = (id, label, items, on) => html`<div class="m-sec"><label>${label}</label><div class="m-tags" id="${id}">${items.map(([value, text]) => html`<label class="m-chk"><input type="checkbox" value="${value}" ${on.includes(value) ? html`checked` : ''}><span>${text}</span></label>`)}</div></div>`;
const loadInto = (ui, load, form) => {
  const run = async () => {
    ui.paint(html`<i class="sk-b" style="height:220px;width:100%"></i>`);
    try { await load(); }
    catch (error) {
      if (!ui.alive()) return;
      ui.paint(html`<div class="m-err" role="alert">${error.message}</div><div class="m-foot"><span class="sp"></span><button class="ghost primary btn" id="m-again">Try again</button></div>`);
      ui.$('#m-again').onclick = run;
      return;
    }
    if (ui.alive()) form();
  };
  return run();
};
function confirmIn(ui, {text, keep, remove, id, run}){
  const typed = [...ui.body.childNodes], back = () => { ui.body.replaceChildren(...typed); syncReadOnly(ui.scrim); };
  ui.paint(html`<div class="m-err" role="alert">${text}</div><div class="m-foot"><span class="sp"></span><button class="ghost btn" id="${id}-keep">${keep}</button><button class="ghost danger btn" id="${id}-yes">${remove}</button></div>`, `#${id}-keep`);
  ui.$(`#${id}-keep`).onclick = back;
  ui.$(`#${id}-yes`).onclick = e => { e.currentTarget.disabled = true; run().catch(error => { showError(error); if (ui.alive()) back(); }); };
}

function openHubChannel(id, back = closeModal){
  const ui = sheet(id ? 'Edit channel' : 'Add channel', id ? 'Secrets stay as they are unless you type new ones.' : 'Where alerts go. Your phone first.'), {$, alive} = ui;
  let channels = [], old = null, kind = 'ntfy';
  ui.scrim.querySelector('#m-x').onclick = back;
  loadInto(ui, async () => {
    channels = await pages(hubGet, '/channels');
    old = channels.find(c => c.id === id) ?? null;
    if (id && !old) throw new ApiError('not_found', 'This channel was deleted meanwhile.');
  }, () => { if (old) kind = channelKind(old); form(); });

  const fieldsOf = () => CHANNEL_KINDS[old?.secret_hints?.header_value != null && CHANNEL_KINDS[kind].type === 'webhook' ? 'json' : kind].fields;
  const address = () => ({ntfy: 'base_url', webhook: 'url'})[CHANNEL_KINDS[kind].type];
  const moved = () => !!old && !!address() && (old.needs_reentry || !!$(`#ch-${address()}`) && $(`#ch-${address()}`).value.trim() !== (old.config?.[address()] ?? ''));
  const placeholderOf = (key, hint) => {
    const kept = old?.secret_hints?.[key];
    if (old?.needs_reentry) return REMOVABLE.includes(key) ? 'Empty removes it' : 'Type it again';
    if (kept == null) return hint;
    if (moved()) return REMOVABLE.includes(key) ? 'Empty removes it' : 'Type it again';
    return key === 'url' && old.config?.url_host ? `Unchanged, on ${old.config.url_host}` : kept ? `Unchanged, ends ${kept}` : 'Unchanged';
  };
  const dropOf = () => CHANNEL_KINDS[kind].type === 'ntfy' ? ['access_token', 'Remove the access token'] : ['header_value', 'Remove the header'];
  const fieldsHTML = () => [...fieldsOf().map(([key, label, hint]) => {
    const value = SHOWN_FIELDS.includes(key) ? old?.config?.[key] ?? (key === 'base_url' && !old ? 'https://ntfy.sh' : '') : '';
    return html`<div class="m-sec"><label for="ch-${key}">${label}</label><input class="m-inp mono${HIDDEN_INPUTS.includes(key) ? ' m-secret' : ''}" id="ch-${key}" type="text" value="${value}" placeholder="${old?.needs_reentry || old?.secret_hints?.[key] != null ? '' : hint}" autocomplete="off" ${AS_TYPED}>${key === 'chat_id' ? html`<p class="m-note" id="ch-link" role="status" hidden></p>` : ''}</div>`;
  }), old && !old.needs_reentry && old.secret_hints?.[dropOf()[0]] != null ? html`<label class="m-chk"><input type="checkbox" id="ch-drop"><span>${dropOf()[1]}</span></label>` : '',
  CHANNEL_KINDS[kind].type === 'telegram' ? html`<p class="m-note">To find both, open the group, tap a message and choose <b>Copy Link</b>. In <code>https://t.me/c/1234567890/45/678</code> the Chat ID is <code>-1001234567890</code> and the Topic ID is <code>45</code>. Paste the link into Chat ID to fill in both. Leave Topic ID empty for General.</p>` : ''];
  const linkSaid = text => { $('#ch-link').textContent = text; $('#ch-link').hidden = !text; };
  const fromLink = input => {
    const value = input.value.trim();
    if (input.id !== 'ch-chat_id' || !TELEGRAM_LINK.test(value)) return;
    const [link, id, name, inPath, last, query] = MESSAGE_LINK.exec(value) ?? [], params = new URLSearchParams(query);
    if (!link || params.has('comment')) return linkSaid('That is not the link of a message. Open the group, tap a message and choose Copy Link.');
    const topic = inPath ?? params.get('thread');
    input.value = name ? `@${name}` : -1e12 - id;
    if (topic !== null && topic !== undefined) $('#ch-message_thread_id').value = topic === '1' ? '' : topic;
    linkSaid(topic ? '' : `That link names no topic, so Topic ID is as it was. If ${last} is a topic and not a message, type it there.`);
  };
  const relabel = () => fieldsOf().forEach(([key, , hint]) => { $(`#ch-${key}`).placeholder = placeholderOf(key, hint); });
  function form(){
    const levels = old ? old.default_urgencies : channels.length ? [] : ['wake', 'today'];
    ui.paint(html`
      ${old ? '' : html`<div class="m-sec"><label>Service</label>${hwSelectHTML('ch-type', Object.entries(CHANNEL_KINDS).map(([value, k]) => ({value, label: k.name})), kind)}</div>`}
      <div class="m-sec"><label for="ch-name">Name</label><input class="m-inp" id="ch-name" maxlength="100" value="${old?.name ?? CHANNEL_KINDS[kind].call}" autocomplete="off"></div>
      ${old?.type === 'webhook' ? html`<div class="m-sec"><label>Format</label>${hwSelectHTML('ch-format', ['discord', 'slack', 'json'].map(value => ({value, label: CHANNEL_KINDS[value].name})), kind)}</div>` : ''}
      <div id="ch-fields" style="display:contents">${fieldsHTML()}</div>
      ${checks('ch-def', 'Default for', [['wake', URG.wake.name], ['today', URG.today.name]], levels)}
      <p class="m-note">Connects it to the rules of that level, now and new ones. Unticking does not remove it from a rule.</p>
      ${old ? html`<label class="m-chk"><input type="checkbox" id="ch-enabled" ${old.enabled ? html`checked` : ''}><span>Switched on</span></label>` : ''}
      <div class="m-foot">${old ? html`<button class="ghost danger btn" id="ch-delete">Delete channel</button>` : ''}<span class="sp"></span><button class="ghost btn" id="ch-cancel">Cancel</button><button class="ghost primary btn" id="ch-save">${old ? 'Save' : 'Add channel'}</button></div>`, '#ch-name');
    const swap = () => { setHTML($('#ch-fields'), fieldsHTML()); relabel(); };
    relabel();
    $('#ch-fields').oninput = e => { if (/^ch-(chat_id|message_thread_id)$/.test(e.target.id)) linkSaid(''); if (!/^(insertText|insertComposition|delete)/.test(e.inputType)) fromLink(e.target); relabel(); };
    $('#ch-fields').onchange = e => fromLink(e.target);
    $('#ch-type')?.addEventListener('change', () => {
      const name = $('#ch-name'), was = CHANNEL_KINDS[kind].call;
      kind = getSelectVal(ui.body, 'ch-type');
      if (name.value === was) name.value = CHANNEL_KINDS[kind].call;
      swap();
    });
    $('#ch-format')?.addEventListener('change', () => { kind = getSelectVal(ui.body, 'ch-format'); swap(); });
    $('#ch-cancel').onclick = back;
    $('#ch-save').onclick = e => save(e.currentTarget);
    if (old) $('#ch-delete').onclick = remove;
  }
  function changes(){
    const {type} = CHANNEL_KINDS[kind], fields = fieldsOf();
    if (type === 'telegram') fromLink($('#ch-chat_id'));
    const typed = Object.fromEntries(fields.map(([key]) => [key, $(`#ch-${key}`).value.trim()]));
    const name = $('#ch-name').value.trim(), levels = ticked(ui.body, 'ch-def'), missing = [];
    if (!name) missing.push(['name', 'Give the channel a name.']);
    const config = Object.fromEntries(Object.entries(typed).filter(([key, value]) => old && SHOWN_FIELDS.includes(key) && !old.needs_reentry ? value !== (old.config?.[key] ?? '') : value !== ''));
    if (!old){
      for (const key of {telegram: ['bot_token', 'chat_id'], webhook: ['url']}[type] ?? []) if (!typed[key]) missing.push([key, 'Required.']);
      if (type === 'webhook') config.format = kind;
      return {missing, body: {name, type, default_urgencies: levels, config}};
    }
    if (address() && (old.needs_reentry || address() in config)){
      const again = [address(), ...Object.keys(old.secret_hints ?? {}), ...(old.needs_reentry && old.secret_hints?.header_value != null ? ['header_name'] : [])];
      for (const key of new Set(again)) if (typed[key]) config[key] = typed[key]; else if (REMOVABLE.includes(key)) config[key] = ''; else missing.push([key, old.needs_reentry ? 'Type it again: the saved one cannot be read.' : 'Type it again: the address changed.']);
    } else if (old.needs_reentry && Object.keys(config).length)
      for (const [key] of fields) if (!typed[key] && key !== 'message_thread_id') missing.push([key, 'Type it again: the saved one cannot be read.']);
    if (config.header_name === '' && typed.header_value) missing.push(['header_name', 'Name the header too, or leave both empty.']);
    else if (config.header_value === '' && typed.header_name && !$('#ch-drop')?.checked) missing.push(['header_value', moved() ? 'Type the value of the header again, the address changed. Or tick Remove the header.' : 'Type the value of the header, or leave both empty.']);
    else if (config.header_name === '' || config.header_value === '') config.header_name = config.header_value = '';
    if ($('#ch-drop')?.checked) for (const key of type === 'ntfy' ? ['access_token'] : ['header_name', 'header_value']) config[key] = '';
    if (type === 'ntfy' && ('topic' in config || 'access_token' in config)) config.base_url = typed.base_url;
    if (type === 'webhook' && (Object.keys(config).length || kind !== channelKind(old))) config.format = kind;
    const body = {};
    if (name !== old.name) body.name = name;
    if (String([...levels].sort()) !== String([...old.default_urgencies].sort())) body.default_urgencies = mergedList(CHANNELS.find(c => c.id === id)?.default_urgencies ?? old.default_urgencies, old.default_urgencies, levels);
    if ($('#ch-enabled').checked !== old.enabled) body.enabled = $('#ch-enabled').checked;
    if (Object.keys(config).length) body.config = config;
    return {missing, body};
  }
  async function save(button){
    const {missing, body} = changes();
    if (missing.length){
      missing.reverse().forEach(([key, message]) => fieldErr($(`#ch-${key}`), message));
      return;
    }
    if (old && !Object.keys(body).length) return closeModal();
    button.disabled = true;
    let saved;
    try { saved = await hubWrite(old ? 'PATCH' : 'POST', old ? `/channels/${id}` : '/channels', body); }
    catch (error) {
      button.disabled = false;
      if (old && error.status === 404){ if (alive()) closeModal(); return toast('That channel was deleted meanwhile.'); }
      if (error.code === 'channel_name_taken') return fieldErr($('#ch-name'), error.message);
      if (error.code === 'target_blocked' && STORE.state.settings?.allow_private_targets === false && refusedAs('http', $(`#ch-${address()}`)?.value.trim() ?? '') === 'private') error.fields?.forEach(f => { f.message += ` ${REFUSALS.private} ${PRIVATE_NOTE}`; });
      return showError(error, {button, inputs: Object.fromEntries(fieldsOf().map(([key]) => [`config.${key}`, $(`#ch-${key}`)]).filter(([, input]) => input))});
    }
    if (!alive()) return toast(saved.revealed_topic ? `Saved ${saved.name}. To see its topic again, edit the channel and set a new one.` : `Saved ${saved.name}`);
    if (old && !saved.revealed_topic){ closeModal(); toast('Saved'); return; }
    subscribeStep(saved);
  }
  function subscribeStep(channel){
    const topic = channel.revealed_topic, server = channel.config?.base_url;
    ui.paint(html`
      ${topic ? html`<p class="m-note">On your phone:</p>
      <ol class="ah-causes"><li>Install the <b>ntfy</b> app from Google Play, F-Droid or the App Store.</li><li>In the app, tap <b>+</b> and subscribe to this topic, exactly as written${server && server !== 'https://ntfy.sh' ? html`, with <b>Use another server</b> set to <code>${server}</code>` : ''}:${copyBox(html`<pre class="m-code" id="ch-topic-shown" tabindex="0">${topic}</pre>`)}</li><li>Press <b>Send test</b> below. The message should arrive on the phone.</li></ol>
      <p class="m-info">The topic works like a password: anyone who knows it can read your alerts. It is shown only now.</p>`
      : html`<p class="m-note">Send a test and look for it in ${CHANNEL_KINDS[channelKind(channel)].call}.</p>`}
      <div class="a-dest" id="ch-result" role="status"></div>
      <p class="m-note" id="ch-bound"></p>
      <div class="m-foot">${topic ? html`<button class="ghost btn" id="ch-copy">Copy topic</button>` : ''}<span class="sp"></span><button class="ghost btn" id="ch-done">Done</button><button class="ghost primary btn" id="ch-test">Send test</button></div>`, topic ? '#ch-copy' : '#ch-test');
    $('#ch-done').onclick = back;
    if (topic) ui.scrim.dataset.hold = '1';
    $('#ch-topic-shown')?.addEventListener('hwcopied', () => delete ui.scrim.dataset.hold);
    const bound = $('#ch-bound');
    pages(hubGet, '/alert-rules').then(rules => {
      const n = rules.filter(r => r.enabled && !untouched(r) && r.channels.some(c => c.id === channel.id)).length;
      bound.textContent = n ? `${n} ${n === 1 ? 'rule sends' : 'rules send'} to it.` : 'No rule sends to it yet.';
    }, () => {});
    if (topic) $('#ch-copy').onclick = e => { const b = e.currentTarget; copyText(topic, $('#ch-topic-shown')).then(copied => { if (copied) delete ui.scrim.dataset.hold; saidIn(b, copySaid(copied)); }); };
    $('#ch-test').onclick = async e => {
      const button = e.currentTarget, result = $('#ch-result');
      if (button.dataset.busy) return;
      button.dataset.busy = '1'; button.setAttribute('aria-busy', 'true'); button.textContent = 'Sending…';
      setHTML(result, html`<span class="mu">Sending a test…</span>`);
      const outcome = await hubTest(channel.id);
      if (!alive() || !button.isConnected || !outcome) return;
      delete button.dataset.busy; button.removeAttribute('aria-busy'); button.textContent = 'Send test';
      setHTML(result, outcome.refused ? html`<span class="warn-ink">${outcome.refused}</span>` : resultHTML(outcome.ok, 'just now', outcome.ok ? deliveredText(channel.type) : sendProblem(outcome.error ?? 'unknown', channelKind(channel))));
    };
  }
  function remove(){
    const alone = RULES.filter(r => r.urg !== 'log' && r.api.channels.length === 1 && r.api.channels[0].id === id).sort((a, b) => URG_ORDER.indexOf(a.urg) - URG_ORDER.indexOf(b.urg));
    confirmIn(ui, {id: 'ch-delete', keep: 'Keep channel', remove: 'Delete channel',
      text: html`<b>Delete ${old.name}?</b> ${alone.length ? html`These rules send only to it and will tell nobody: ${joinHTML(alone.map(r => html`<b>${r.name}</b> (${URG[r.urg].name})`), ', ')}.` : 'No rule is left without a destination.'}`,
      run: async () => {
        const {affected_rules} = await hubWrite('DELETE', `/channels/${id}`);
        const lost = affected_rules.filter(r => r.left_without_channel && alone.some(a => a.id === r.id));
        closeModal({focus: '#top [data-act=newchan]'});
        toast(lost.length ? `Deleted ${old.name}. No channel now: ${lost.map(r => r.name).join(', ')}` : `Deleted ${old.name}`, {duration: lost.length ? 12000 : 3600});
      }});
  }
}

function openHubRule(rule, preset = {}, copy = false, typed = {}){
  const edit = !!rule && !copy, kind = rule?.kind ?? 'metric_threshold', metric = kind === 'metric_threshold', system = !!rule?.is_system;
  const perCheck = kind === 'check_failing' || kind === 'cert_expiry';
  const scoped = metric || perCheck || edit && rule.status.health === 'broken' && !system;
  const title = edit ? 'Edit alert rule' : copy ? 'Duplicate alert rule' : 'New alert rule';
  const ui = sheet(title, metric ? 'What to watch, when to alert, who to tell.' : 'The values are edited in the sentence on the rule page.', {drawer: true}), {$, alive} = ui;
  let channels = [], groups = [], targets = [], start, urgency, orphan = '', touched = false, saving = false, picked = 'remind' in typed;
  const scopeValue = scope => scope.id ? `${scope.type}:${scope.id}` : scope.type;
  const scopeOf = value => { const [type, id] = value.split(':'); return id ? {type, id} : {type}; };
  const byDefault = level => channels.filter(c => c.default_urgencies.includes(level)).map(c => c.id);
  loadInto(ui, async () => { [channels, groups, targets] = await Promise.all([pages(hubGet, '/channels'), pages(hubGet, '/groups'), perCheck ? pages(hubGet, '/checks') : []]); }, form);

  function form(){
    const p = rule?.params ?? {}, host = preset.host ? STORE.state.hosts.get(preset.host) : null;
    urgency = rule?.urgency ?? 'today';
    start = {
      name: rule ? rule.name + (copy ? ' (copy)' : '') : host ? `High CPU on ${host.name}` : 'New metric rule',
      urgency,
      remind: rule?.remind_every_seconds ?? remindFor(urgency),
      runbook: rule?.runbook ?? '',
      channel_ids: rule ? rule.channels.map(c => c.id) : byDefault(urgency),
      scope: rule ? scopeValue(rule.scope) : host ? `host:${host.id}` : 'all',
      metric: p.metric ?? (host ? 'cpu' : 'disk'),
      threshold: p.threshold ?? (host ? 85 : 90),
      clear: rule ? p.clear_threshold ?? '' : host ? 75 : 80,
      minutes: rule ? minutesOf(rule.for_seconds) : 2,
    };
    const shown = {...start, ...typed};
    urgency = shown.urgency;
    const followed = level => remindAfter(start.remind, start.urgency, level);
    const remind = typed.remind ?? followed(urgency);
    const everything = {check_failing: 'All checks', cert_expiry: 'All HTTPS checks'}[kind] ?? 'All hosts';
    const options = [{value: 'all', label: everything}, {group: 'Groups'}, ...groups.filter(g => perCheck || !(g.is_system && g.name === 'External')).map(g => ({value: `group:${g.id}`, label: `Group: ${g.name}`})),
      {group: 'Hosts'}, ...hostsByName().map(h => ({value: `host:${h.id}`, label: h.name})),
      ...(perCheck ? [{group: 'One check'}, ...targets.filter(c => kind === 'check_failing' || /^https:/i.test(c.target)).map(c => ({value: `check:${c.id}`, label: c.name}))] : [])];
    orphan = options.some(o => o.value === start.scope) ? '' : start.scope;
    if (orphan) options.push({value: orphan, label: `A deleted ${orphan.split(':')[0]}`});
    const number = (id, label, value, unit, min, max) => html`<div><label class="mu" for="${id}" style="display:block;font-size:11.5px;margin-bottom:5px">${label}</label><div class="m-num"><input class="m-inp mono" id="${id}" type="number" min="${min}" max="${max}" step="any" value="${value}" aria-describedby="re-err"><span class="m-u">${unit}</span></div></div>`;
    ui.paint(html`
      ${metric ? html`<div class="m-sec"><label>1. What to watch</label><div class="m-grid">${hwSelectHTML('re-metric', Object.entries(METRICS).map(([value, label]) => ({value, label})), shown.metric, 'Metric')}${hwSelectHTML('re-scope', options, shown.scope, 'Scope')}</div><p class="m-ferr" id="re-serr" hidden>Pick a new scope.</p></div>
      <div class="m-sec"><label>2. When to alert</label><div class="m-grid" style="grid-template-columns:repeat(3,minmax(0,1fr))">${number('re-th', 'Above', shown.threshold, '%', 1, 100)}${number('re-dur', 'For', shown.minutes, 'min', 0, 120)}${number('re-cl', 'Clears below', shown.clear, '%', 1, 100)}</div><p class="m-ferr" id="re-err" hidden></p></div>`
      : scoped ? html`<div class="m-sec"><label>Scope</label>${hwSelectHTML('re-scope', options, shown.scope)}<p class="m-ferr" id="re-serr" hidden>Pick a new scope.</p></div>` : ''}
      <div class="m-sec"><label>${metric ? '3. ' : ''}Who to notify</label><div class="seg" id="re-urg" role="group" aria-label="Urgency">${URG_ORDER.map(u => html`<button class="btn" data-u="${u}" aria-pressed="${urgency === u}">${URG[u].name}</button>`)}</div>
        <span class="mu" id="re-route" style="font-size:12px"></span></div>
      <div class="m-stack" data-grow="rule-who"><div id="re-channels">${channels.length ? checks('re-ch', 'Send to', channels.map(c => [c.id, c.enabled ? c.name : `${c.name} (switched off)`]), rule ? start.channel_ids : byDefault(urgency)) : ''}</div>
      <p class="m-ferr" id="re-cherr" role="alert" hidden></p>
      <div class="m-sec" id="re-remind-sec"><label>Remind again</label>${hwSelectHTML('re-remind', remindOptions(start.remind, remind), String(remind))}<span class="mu" style="font-size:12px">Reminders stop when you acknowledge the alert. A reminder also names the server’s other open alerts at this level.</span></div>
      <div id="re-guards" style="display:flex;flex-direction:column;gap:8px"></div></div>
      <div class="m-sec"><label for="re-name">${metric ? '4. ' : ''}Name and runbook</label>
        <input class="m-inp" id="re-name" maxlength="100" value="${shown.name}" ${system ? html`disabled` : ''} autocomplete="off">
        <p class="m-ferr" id="re-nerr" hidden>Give the rule a name: it is the title of the alert.</p>
        <textarea class="m-ta" id="re-todo" maxlength="4000" aria-label="Runbook" ${system ? html`disabled` : ''} placeholder="What should you do when this fires? Put commands in \`backticks\`.">${shown.runbook}</textarea></div>
      <div class="m-foot">${edit && !system ? html`<button class="ghost danger btn" id="re-delete">Delete rule</button>` : ''}<span class="sp"></span><button class="ghost btn" id="re-cancel">Cancel</button><button class="ghost primary btn" id="re-save">${edit ? 'Save rule' : 'Create rule'}</button></div>`, system ? '#re-cancel' : metric ? '#re-metric .msel-btn' : '#re-name');
    hubEditorGuards = () => { if (alive() && $('#re-guards')) sync(); };
    ['#re-metric', '#re-scope', '#re-ch', '#re-remind'].forEach(sel => $(sel)?.addEventListener('change', () => { touched ||= sel === '#re-ch'; picked ||= sel === '#re-remind'; sync(); }));
    ['#re-th', '#re-dur', '#re-cl', '#re-name', '#re-todo'].forEach(sel => $(sel)?.addEventListener('input', sync));
    $('#re-urg').onclick = e => {
      const b = e.target.closest('button'); if (!b) return;
      urgency = b.dataset.u;
      ui.body.querySelectorAll('#re-urg button').forEach(x => x.setAttribute('aria-pressed', String(x === b)));
      placePill($('#re-urg'), pillStill() ? 'snap' : 'live');
      if (!touched && urgency !== 'log' && (!edit || !start.channel_ids.length)) ui.body.querySelectorAll('#re-ch input').forEach(box => { box.checked = byDefault(urgency).includes(box.value); });
      if (!picked){
        $('#re-remind').dataset.value = followed(urgency);
        $('#re-remind .msel-v').textContent = remindText(followed(urgency));
      }
      sync();
    };
    $('#re-guards').onclick = e => { if (e.target.id === 're-newchan'){ const {channel_ids, remind, ...kept} = values(); openHubChannel(null, () => openHubRule(rule, preset, copy, picked ? {...kept, remind} : kept)); } };
    $('#re-cancel').onclick = closeModal;
    $('#re-save').onclick = e => save(e.currentTarget);
    if ($('#re-delete')) $('#re-delete').onclick = remove;
    sync();
  }
  const values = () => ({
    name: $('#re-name').value.trim(), urgency, runbook: $('#re-todo').value,
    channel_ids: channels.length ? ticked(ui.body, 're-ch') : start.channel_ids,
    scope: $('#re-scope') ? getSelectVal(ui.body, 're-scope') : start.scope,
    remind: Number(getSelectVal(ui.body, 're-remind')),
    ...(metric ? {metric: getSelectVal(ui.body, 're-metric'), threshold: chipNum($('#re-th').value), minutes: chipNum($('#re-dur').value), clear: $('#re-cl').value === '' ? '' : chipNum($('#re-cl').value)} : {}),
  });
  function numberProblems(v){
    if (!metric) return [];
    const below = v.metric === 'mem_available', most = below ? 100 : 99, within = (n, lo, hi) => n >= lo && n <= hi;
    return [
      within(v.threshold, 1, most) || ['#re-th', `${below ? 'Under' : 'Above'} must be 1–${most}%.`],
      within(v.minutes, 0, 120) || ['#re-dur', 'For must be 0–120 min.'],
      v.clear === '' || within(v.clear, 1, 100) && (below ? v.clear >= v.threshold : v.clear <= v.threshold) || ['#re-cl', `Clears ${below ? 'above' : 'below'} must be ${below ? `${v.threshold}–100` : `1–${v.threshold}`}%, or empty.`],
    ].filter(x => x !== true);
  }
  function sync(){
    const v = values(), bad = numberProblems(v), below = v.metric === 'mem_available';
    const unrouted = v.urgency !== 'log' && !v.channel_ids.length && (!edit || start.channel_ids.length > 0 || start.urgency === 'log');
    if (metric){
      $('label[for=re-th]').textContent = below ? 'Under' : 'Above';
      $('label[for=re-cl]').textContent = below ? 'Clears above' : 'Clears below';
      ['#re-th', '#re-dur', '#re-cl'].forEach(sel => $(sel).setAttribute('aria-invalid', String(bad.some(([id]) => id === sel))));
      $('#re-err').hidden = !bad.length; $('#re-err').textContent = bad.map(([, text]) => text).join(' ');
    }
    $('#re-nerr').hidden = !!v.name; $('#re-name').setAttribute('aria-invalid', String(!v.name));
    const lost = !!orphan && v.scope === orphan;
    if ($('#re-serr')) $('#re-serr').hidden = !lost;
    $('#re-channels').hidden = $('#re-remind-sec').hidden = v.urgency === 'log';
    $('#re-route').textContent = v.urgency === 'log' ? 'Timeline and dashboard only. Never pushes.' : pushText(v.urgency);
    $('#re-cherr').hidden = !(unrouted && channels.length); $('#re-cherr').textContent = 'Pick at least one channel, or choose Just log it.';
    const notes = [];
    if (metric && !bad.length){
      const {hot, text} = fireHTML(v.metric, scopeOf(v.scope), v.threshold, nowVerb(v.minutes));
      notes.push(html`<div class="${hot ? 'm-warn' : 'm-info'}">${text}</div>`);
      if (v.urgency === 'wake' && v.minutes === 0) notes.push(html`<div class="m-warn">With 0 min a single spike wakes you. 2 to 5 min is usual.</div>`);
      if (v.clear === '' || v.clear === v.threshold) notes.push(html`<div class="m-warn">No gap between firing and clearing, so the alert may switch on and off.</div>`);
    }
    if (v.urgency === 'wake' && !v.runbook.trim()) notes.push(html`<div class="m-warn">No runbook yet. A short first step helps at 3 AM.</div>`);
    if (v.urgency !== 'log' && !channels.length) notes.push(html`<div class="m-err">No channel yet, so nobody would be told. <button class="chart-act btn" id="re-newchan">Add channel</button></div>`);
    setHTML($('#re-guards'), notes);
    $('#re-save').disabled = saving || lost || !!bad.length || !v.name || unrouted;
  }
  function request(){
    const v = values(), sameChannels = String([...v.channel_ids].sort()) === String([...start.channel_ids].sort());
    const params = metric ? {metric: v.metric, operator: v.metric === 'mem_available' ? 'below' : 'above', threshold: v.threshold, clear_threshold: v.clear === '' ? null : v.clear} : null;
    if (!edit){
      const copied = rule ? {params: rule.params, for_seconds: rule.for_seconds, remind_every_seconds: picked ? rule.remind_every_seconds : v.remind, notify_on_clear: rule.notify_on_clear, ignore_no_data: rule.ignore_no_data} : {};
      return {kind, ...copied, name: v.name, urgency: v.urgency, runbook: v.runbook, scope: scopeOf(v.scope),
        ...(metric ? {params: {...rule?.params, ...params}, for_seconds: Math.round(v.minutes * 60)} : {}),
        ...(v.urgency === 'log' ? {} : {channel_ids: v.channel_ids, remind_every_seconds: v.remind})};
    }
    const body = {};
    for (const key of ['name', 'urgency', 'runbook']) if (v[key] !== start[key]) body[key] = v[key];
    if (!sameChannels) body.channel_ids = mergedList((rById(rule.id)?.api ?? rule).channels.map(c => c.id), start.channel_ids, v.channel_ids);
    if (v.scope !== start.scope) body.scope = scopeOf(v.scope);
    if ((v.urgency !== 'log' || !picked) && v.remind !== start.remind) body.remind_every_seconds = v.remind;
    if (metric){
      const all = v.metric !== start.metric || !rule.params.metric;
      const changed = Object.fromEntries(Object.entries(params).filter(([key]) => all || key === 'threshold' && v.threshold !== start.threshold || key === 'clear_threshold' && v.clear !== start.clear));
      if (Object.keys(changed).length) body.params = changed;
      if (v.minutes !== start.minutes) body.for_seconds = Math.round(v.minutes * 60);
    }
    return body;
  }
  const gone = error => {
    if (error.status !== 404) return false;
    closeModal(); toast('That rule was deleted meanwhile.');
    return true;
  };
  async function save(button){
    const body = request();
    if (edit && !Object.keys(body).length) return closeModal();
    button.disabled = saving = true;
    let saved;
    try { saved = await hubWrite(edit ? 'PATCH' : 'POST', edit ? `/alert-rules/${rule.id}` : '/alert-rules', body); }
    catch (error) {
      if (!alive() || edit && gone(error)) return;
      button.disabled = saving = false;
      if (error.code === 'no_destination'){ $('#re-cherr').hidden = false; $('#re-cherr').textContent = 'Pick at least one channel, or choose Just log it.'; return; }
      const numbers = (error.fields ?? []).filter(f => /^(params\.|for_seconds)/.test(f.field));
      if (metric && numbers.length){ $('#re-err').hidden = false; $('#re-err').textContent = numbers.map(f => f.message).join(' '); return; }
      return showError(error, {button, inputs: {name: $('#re-name'), runbook: $('#re-todo')}});
    }
    if (alive()) closeModal();
    toast(`${edit ? 'Saved' : 'Created'} rule "${saved.name}"`);
    if (!edit) goRule(saved.id);
  }
  function remove(){
    confirmIn(ui, {id: 're-delete', keep: 'Keep rule', remove: 'Delete rule', text: html`<b>Delete ${rule.name}?</b> What it is alerting about now is closed. A rule that came with hostwatch is not added again.`,
      run: async () => {
        try { await hubWrite('DELETE', `/alert-rules/${rule.id}`); }
        catch (error) { if (gone(error)) return; throw error; }
        closeModal({focus: '#top [data-act=newrule]'}); toast(`Deleted rule "${rule.name}"`);
      }});
  }
}
