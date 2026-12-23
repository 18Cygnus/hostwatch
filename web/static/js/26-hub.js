/* ───────── The hub: state from the API into what the pages read ───────── */
function holdControl(el, seconds, why){
  const title = el.getAttribute('title');
  el.dataset.held = '1'; el.setAttribute('aria-disabled', 'true'); el.title = why;
  setTimeout(() => { delete el.dataset.held; el.removeAttribute('aria-disabled'); title == null ? el.removeAttribute('title') : el.title = title; syncReadOnly(); }, seconds * 1000);
}
/* A refused request: each field's message goes under its input, anything else is a toast, and Retry-After holds the button. */
function showError(error, {button, inputs = {}} = {}){
  const fields = error.fields ?? [], loose = fields.filter(f => { if (inputs[f.field]) fieldErr(inputs[f.field], f.message); return !inputs[f.field]; });
  if (loose.length) toast(`${loose[0].field}: ${loose[0].message}`);
  else if (!fields.length) toast(error.message);
  if (button && error.retryAfter) holdControl(button, error.retryAfter, error.message);
}
const NOTICES = {signedOut: 'You are not signed in.', needsSetup: 'This hub is not set up yet.'};
let dayStart = null, painted = '', paintedPhase = '';
function paintStore(){
  const s = STORE.state, zone = s.settings?.timezone ?? 'UTC', hubNow = () => Date.now() + s.offset;
  ZONE = zoneName(zone);
  dayStart ??= Math.floor(wallTime(hubNow(), zone) / DAY_MS) * DAY_MS;
  appNow = () => wallTime(hubNow(), zone) - dayStart;
  NOTICE = NOTICES[s.phase] ?? (s.phase === 'failed' || !s.hosts.size ? s.error?.message ?? '' : '');
  CAN_WRITE = s.me?.permissions.can_write ?? false;
  HUB_VERSION = s.hub?.version ?? '';
  AL.quiet = !!s.settings?.quiet_enabled;
  HOSTS.splice(0, HOSTS.length, ...[...s.hosts.values()].map(h => hostRow(h, {now: hubNow, zone})));
  RECENT.splice(0, RECENT.length, ...s.events.map(e => eventRow(e, zone)));
  Object.assign(TEAM, s.me ? teamOf(s.me.user) : {name: '', oncall: '', role: '', initials: ''});
  Object.assign(LIVE, {state: s.connection, attempt: STORE.stream.attempt, dataAt: s.freshAt && wallTime(s.freshAt + s.offset, zone) - dayStart, retryAt: STORE.stream.retryAt && appNow() + STORE.stream.retryAt - Date.now()});
  const frame = [s.phase, s.connection, NOTICE, CAN_WRITE, HUB_VERSION, TEAM.name, TEAM.role].join('|');
  if (frame === painted){ syncStatusBar(); paintLive(); return; }
  painted = frame;
  /* route() reads the address again and closes dialogs, so it runs only when the data first arrives. */
  s.phase === 'ready' && paintedPhase !== 'ready' ? route() : render();
  paintedPhase = s.phase;
}
function createHub(){
  const request = window.fetch.bind(window);
  const client = createClient({fetch: request, onUnauthenticated: () => STORE.signedOut()});
  return createStore({client, onChange: paintStore, reload: () => location.reload(),
    connect: handlers => createStream({fetch: request, onUnauthenticated: client.expire, ...handlers})});
}
