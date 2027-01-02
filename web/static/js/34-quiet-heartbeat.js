const quietSettings = () => STORE.state.settings ?? {};
function quietSay({quiet_start: start, quiet_end: end, digest_time: digest}){
  return start === end ? 'The same start and end means no quiet hours.' : `From ${start} to ${end}, Wake me up still rings. Tell me today alerts arrive together in one summary at ${digest}.`;
}
function quietLength({quiet_start: start, quiet_end: end}){
  const [from, to] = [start, end].map(time => wallOf('1970-01-01', time) / 1000);
  return start === end ? 'No quiet hours' : `Quiet for ${spanText(wrapTo(to - from, 86400))}`;
}
function pushText(urgency){
  const {quiet_enabled, quiet_start: start, quiet_end: end, digest_time: digest} = DEMO ? {} : quietSettings();
  if (urgency === 'wake') return 'Pushes the moment it fires, day or night.';
  return quiet_enabled && start !== end ? `Pushes the moment it fires. From ${start} to ${end} it waits for the ${digest} summary.` : 'Pushes the moment it fires.';
}
function routeWhen(urgency){
  const {quiet_enabled, quiet_start: start, quiet_end: end, digest_time: digest} = quietSettings();
  if (!quiet_enabled || start === end) return `pushes ${urgency === 'wake' ? 'day or night' : 'right away'}`;
  return urgency === 'wake' ? 'pushes day or night, quiet hours too' : `${start}–${end} waits for the ${digest} summary`;
}
function hubQuietHTML(){
  const {quiet_start: start, quiet_end: end} = quietSettings(), hours = `${start}–${end}`;
  if (!CAN_WRITE) return html`<span class="as-i as-qv">Quiet hours <span class="as-v">${AL.quiet ? hours : 'off'}</span></span>`;
  return html`${quietSwitchHTML(hours)}<button class="as-qe chart-act btn" data-act="qedit" aria-label="Edit quiet hours and message timing">Edit</button>`;
}
async function saveSettings(patch){
  STORE.state.settings = (await STORE.request('PATCH', '/hub/settings', patch)).settings;
  await STORE.refresh(['settings']);
}
async function hubQuiet(){
  const sending = AL.quietWant != null;
  AL.quietWant = AL.quiet = !AL.quiet;
  patchQuietSwitch();
  if (sending) return;
  try {
    let sent;
    do {
      sent = AL.quietWant;
      await saveSettings({quiet_enabled: sent});
    } while (AL.quietWant !== sent);
    toast(sent ? quietSay(quietSettings()) : `Quiet hours off. Anything already waiting still comes with the ${quietSettings().digest_time} summary.`, {duration: 8000});
  } catch (error) { showError(error); }
  delete AL.quietWant;
  AL.quiet = !!quietSettings().quiet_enabled;
  patchQuietSwitch();
  render();
}
const TIMING = [['group_wait_seconds', 'Gather new alerts for', 30, 'A new alert waits this long, so alerts that start with it arrive in one message.'], ['group_interval_seconds', 'Wait between messages', 300, 'After a message, more alerts of the same server wait this long for the next one.']];
function openQuietHours(){
  const ui = sheet('Quiet hours and message timing', 'Wake me up still rings. The rest waits for one summary.'), {$, alive} = ui;
  const old = quietSettings(), keys = ['quiet_start', 'quiet_end', 'digest_time'];
  const time = (key, label) => html`<div class="m-sec"><label for="q-${key}">${label}</label>${clockField(`q-${key}`, old[key], label, key === 'digest_time' ? {} : {note: 'q-zone'})}</div>`;
  ui.paint(html`
    <label class="m-chk"><input type="checkbox" id="q-on" ${old.quiet_enabled ? html`checked` : ''}><span>Quiet hours on</span></label>
    <div class="m-grid" data-clocks>${time('quiet_start', 'From')}${time('quiet_end', 'To')}</div>
    ${time('digest_time', 'Summary at')}
    <p class="m-info" id="q-say"></p>
    <p class="m-note" id="q-zone"></p>
    ${TIMING.map(([key, label, usual, say]) => html`<div class="m-sec"><label for="q-${key}">${label}</label><span class="m-num"><input class="m-inp" id="q-${key}" inputmode="numeric" autocomplete="off" value="${old[key] ?? usual}"><span class="m-u">seconds</span></span><p class="m-note">${say}</p></div>`)}
    <div class="m-foot"><span class="sp"></span><button class="ghost btn" id="q-cancel">Cancel</button><button class="ghost primary btn" id="q-save">Save</button></div>`, '#q-on');
  const seconds = raw => /^\d+$/.test(raw.trim()) ? Number(raw) : NaN;
  const before = key => old[key] ?? TIMING.find(t => t[0] === key)?.[2];
  const values = () => ({quiet_enabled: $('#q-on').checked, ...Object.fromEntries(keys.map(key => [key, clockValue($(`#q-${key}`).value)])), ...Object.fromEntries(TIMING.map(([key]) => [key, seconds($(`#q-${key}`).value)]))});
  const sync = () => {
    const v = values(), filled = keys.every(key => v[key]), counted = TIMING.every(([key]) => !Number.isNaN(v[key]));
    $('#q-say').textContent = !filled ? 'Write all three times as HH:MM.' : !counted ? 'Write both waits as whole seconds.' : quietSay(v);
    setHTML($('#q-zone'), v.quiet_start && v.quiet_end ? html`<b>${quietLength(v)}</b> · in the hub’s time zone, ${hubZone()}.` : html`Times are in the hub’s time zone, ${hubZone()}.`);
    $('#q-save').disabled = !filled || !counted;
  };
  ui.body.oninput = sync;
  sync();
  $('#q-cancel').onclick = closeModal;
  $('#q-save').onclick = async e => {
    const button = e.currentTarget, changed = Object.fromEntries(Object.entries(values()).filter(([key, value]) => value !== before(key)));
    if (!Object.keys(changed).length) return closeModal();
    button.disabled = true;
    try { await saveSettings(changed); }
    catch (error) {
      button.disabled = false;
      return showError(error, {button, inputs: Object.fromEntries([...keys, ...TIMING.map(t => t[0])].map(key => [key, $(`#q-${key}`)]))});
    }
    if (alive()) closeModal();
    const now = quietSettings();
    toast(Object.keys(changed).every(key => key.startsWith('group_')) ? 'Saved' : now.quiet_enabled ? quietSay(now) : 'Saved. Quiet hours are off.', {duration: 8000});
  };
}

const BEAT_LATE_MS = 5 * 60000;
function heartbeatState(){
  const beat = STORE.state.hub?.heartbeat ?? {}, settings = STORE.state.settings ?? {};
  const set = !!beat.configured;
  if (!set) return {set, short: 'not set up', text: 'No URL saved yet, so nobody is told if this hub dies.'};
  if (settings.heartbeat_needs_reentry) return {set, bad: true, short: 'URL cannot be read', text: 'The saved URL cannot be read. Add it again.'};
  if (WITHHELD[beat.skipped_reason]) return {set, bad: true, short: 'held back', text: `The hub is holding it back. ${WITHHELD[beat.skipped_reason]} The hub log says more.`};
  if (beat.last_error){
    const tested = AL.beat?.error === beat.last_error && AL.beat.of === settings.updated_at;
    return {set, bad: true, short: 'failing', text: `The last call failed, ${agoOf(beat.last_error_at)}.${tested ? '' : ` ${sendProblem(beat.last_error, 'heartbeat')}`}`};
  }
  if (!beat.last_ok_at) return {set, short: 'waiting', text: 'The first call goes out within a minute.'};
  if (hubNow() - Date.parse(beat.last_ok_at) > BEAT_LATE_MS) return {set, bad: true, short: 'no recent call', text: `The last call went out ${agoOf(beat.last_ok_at)}. It should go out every minute.`};
  return {set, short: clockText(Date.parse(beat.last_ok_at), hubZone()).slice(0, 5), text: `Last call ${agoOf(beat.last_ok_at)}`};
}
function hubHeartbeatLineHTML(){
  const {bad, short} = heartbeatState();
  return html`<button class="as-hb btn${bad ? ' warn-ink' : ' mu'}" data-act="hbopen">${bad ? ICON.warn : ''}<span data-live="hb-short">Heartbeat · ${short}</span></button>`;
}
function paintBeat(){
  const {short, text} = heartbeatState();
  livePut('hb-short', `Heartbeat · ${short}`);
  livePut('hb-text', text);
}
function beatTestHTML(){
  const test = AL.beat;
  if (!test || 'of' in test && test.of !== STORE.state.settings?.updated_at) return '';
  if (test.busy) return html`<span class="mu">Sending a test…</span>`;
  if (test.refused) return html`<span class="warn-ink">${test.refused}</span>`;
  return resultHTML(test.ok, `test ${agoOf(test.tested_at)}`, test.ok ? 'The service took the call.' : sendProblem(test.error ?? 'unknown', 'heartbeat'));
}
function hubBeatRowHTML(){
  const {set, bad, text} = heartbeatState();
  return html`<h3 class="a-sub">hostwatch itself</h3>
    <div class="a-mrow a-hb"><div><b>Heartbeat</b><span class="mu">Tells you when this hub itself is down: it calls your URL every minute, and that service warns you when the calls stop.</span></div>
    <div class="a-res" role="status"><span class="${bad ? 'warn-ink' : 'mu'}" data-live="hb-text" aria-live="off">${text}</span>${beatTestHTML()}</div>
    <div>${CAN_WRITE ? html`<span class="u-acts"><button class="ghost btn" data-act="hbedit">${set ? 'Change URL' : 'Add URL'}</button>${set ? html`<button class="ghost btn a-test" data-act="hbtest"${AL.beat?.busy ? html` data-busy aria-busy="true"` : ''}>${AL.beat?.busy ? 'Sending…' : 'Send test'}</button>` : ''}</span>` : ''}</div></div>`;
}
async function hubBeatTest(){
  if (AL.beat?.busy) return;
  AL.beat = {busy: true};
  render();
  try { AL.beat = {...await STORE.request('POST', '/hub/heartbeat/test'), of: STORE.state.settings?.updated_at}; }
  catch (error) {
    const why = {heartbeat_not_configured: 'No URL is saved.', secret_needs_reentry: 'The saved URL cannot be read. Add it again.'};
    AL.beat = {refused: why[error.code] ?? error.message};
  }
  render();
}
function openHeartbeat(){
  const ui = sheet('Heartbeat URL', 'From a service outside, such as healthchecks.io, that expects a call every minute and warns you when the calls stop.'), {$, alive} = ui;
  const {set} = heartbeatState();
  ui.paint(html`
    <div class="m-sec"><label for="hb-url">URL to call</label><input class="m-inp mono" id="hb-url" type="url" placeholder="https://hc-ping.com/your-code" autocomplete="off" ${AS_TYPED}></div>
    <p class="m-note">Saved encrypted. hostwatch never shows it again.</p>
    <div class="m-foot">${set ? html`<button class="ghost danger btn" id="hb-remove">Remove URL</button>` : ''}<span class="sp"></span><button class="ghost btn" id="hb-cancel">Cancel</button><button class="ghost primary btn" id="hb-save">Save</button></div>`, '#hb-url');
  const save = async url => {
    await STORE.request('PATCH', '/hub/settings', {heartbeat_url: url});
    delete AL.beat;
    await STORE.refresh(['hub', 'settings']);
    render();
    if (alive()) closeModal();
  };
  $('#hb-cancel').onclick = closeModal;
  $('#hb-save').onclick = async e => {
    const button = e.currentTarget, input = $('#hb-url'), url = input.value.trim();
    if (!url) return fieldErr(input, 'Paste the URL the service gave you.');
    button.disabled = true;
    try { await save(url); }
    catch (error) {
      button.disabled = false;
      if (error.code === 'target_blocked' && STORE.state.settings?.allow_private_targets === false && refusedAs('http', url) === 'private') error.fields?.forEach(f => { f.message += ` ${REFUSALS.private} ${PRIVATE_NOTE}`; });
      return showError(error, {button, inputs: {heartbeat_url: input}});
    }
    toast('Saved. Press Send test to check it.');
  };
  if (set) $('#hb-remove').onclick = () => confirmIn(ui, {id: 'hb-remove', keep: 'Keep URL', remove: 'Remove URL',
    text: html`<b>Remove the heartbeat URL?</b> Nobody is told if this hub dies. The service will report it as down until you remove the check there.`,
    run: async () => { await save(null); toast('Removed the heartbeat URL'); }});
}
function openBeat(){
  AL.tab = 'channels';
  if (S.route === 'alerts') return render();
  if (!heartbeatState().set && CAN_WRITE) addEventListener('hashchange', openHeartbeat, {once: true});
  go('#/alerts');
}
