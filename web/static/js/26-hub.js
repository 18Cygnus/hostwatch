function holdControl(el, seconds, why){
  const title = el.getAttribute('title');
  el.dataset.held = '1'; el.setAttribute('aria-disabled', 'true'); el.title = why;
  setTimeout(() => { delete el.dataset.held; el.removeAttribute('aria-disabled'); title == null ? el.removeAttribute('title') : el.title = title; syncReadOnly(); }, seconds * 1000);
}
function showError(error, {button, inputs = {}} = {}){
  const fields = error.fields ?? [], loose = fields.filter(f => { if (inputs[f.field]) fieldErr(inputs[f.field], f.message); return !inputs[f.field]; });
  if (loose.length) toast(`${loose[0].field}: ${loose[0].message}`);
  else if (!fields.length) error.code === 'origin_mismatch' ? toast(WRONG_ADDRESS, {duration: 30000}) : toast(error.message);
  if (button && error.retryAfter) holdControl(button, error.retryAfter, error.message);
}
const HOST_METRICS = 'cpu_pct,mem_used_pct,disk_used_pct,net_rx_bps,net_tx_bps';
const MET = new Set();
const unmet = ({check_id, last_result}) => !last_result && !HUB_CHECKS.some(c => c.id === check_id) && !MET.has(check_id) && !!MET.add(check_id);
function pageData(){
  if (S.route === 'incidents') return incidentsData();
  if (S.route === 'alerts') return alertsData();
  if (S.route === 'uptime') return uptimeData();
  if (S.route === 'backups') return backupsData();
  if (S.route === 'settings') return settingsData();
  if (S.route !== 'overview') return null;
  const id = S.host, range = S.range, open = id && byId(id), mount = open ? diskMount(open) : null;
  if (!id) return {key: 'overview', everyMs: 300000, stale: name => name === 'host.created', load: get => get('/metrics/sparklines?metric=cpu_pct&range=24h&points=40')};
  return {key: `host/${id}/${range}/${mount ?? ''}`, keep: id, everyMs: range === '1h' ? 30000 : 60000, gapMs: 2000,
    stale: (name, body) => name === 'check.updated' ? (HUB_CHECKS.some(c => c.id === body.check_id && c.host?.id === id) || unmet(body)) && ['checks']
      : name === 'host.updated' && body.host_id === id && body.status !== STORE.state.hosts.get(id)?.status,
    load: async (get, had, due) => {
      const key = `${range}/${mount}`, now = Date.now() + STORE.state.offset, today = new Date(now - wallTime(now, STORE.state.settings?.timezone ?? 'UTC') % DAY).toISOString();
      const kept = due.size === 1 && due.has('checks') && had?.series.key === key ? had : null;
      const [series, events, checks] = await Promise.all([kept?.series ?? get(`/hosts/${id}/series?metric=${HOST_METRICS}&range=${range}${mount ? `&mount=${encodeURIComponent(mount)}` : ''}`), kept?.events ?? get(`/events?host_id=${id}&since=${today}&limit=50`).then(page => page.items), get(`/checks?host_id=${id}&limit=200`).then(page => page.items)]);
      return {series: {...series, key, mount}, events, checks};
    }};
}
const alertsShown = () => S.route === 'alerts' ? JSON.stringify([STORE.state.screen?.data, STORE.state.screen?.error?.message]) : '';
const picksText = () => { const s = getSelection(); return !s.isCollapsed && document.getElementById('view').contains(s.anchorNode); };
let mustReload = false, reloading = 0, painted = '', paintedPhase = '', paintedScreen = null, paintedData = '';
function paintStore(){
  const s = STORE.state, zone = s.settings?.timezone ?? 'UTC', hubNow = () => Date.now() + s.offset;
  ZONE = zoneName(zone);
  appNow = () => wallTime(hubNow(), zone);
  NOTICE = s.phase === 'failed' || !s.hosts.size && !['alerts', 'uptime', 'backups', 'settings'].includes(S.route) ? s.error?.message ?? '' : '';
  CAN_WRITE = s.me?.permissions.can_write ?? false;
  HUB_VERSION = s.hub?.version ?? '';
  AL.quiet = AL.quietWant ?? !!s.settings?.quiet_enabled;
  const hidden = !!s.me?.user.onboarding_dismissed_at, onboarding = CAN_WRITE ? s.hub?.onboarding ?? null : null;
  ONBOARDING = hidden ? null : onboarding;
  HIDDEN_STEPS = hidden ? onboarding : null;
  syncStepsButton();
  stepsSeen &&= !!s.me;
  if (!s.me && TEAM.name){ closeModal({instant: true}); closeCmdk(false); closeMobileSheet({instant: true}); AL.draft = null; S.q = ''; }
  const openHost = currentOpenHost(), deleted = openHost && s.phase === 'ready' && !s.hosts.has(openHost) ? nameOf(openHost) : '';
  HOSTS.splice(0, HOSTS.length, ...[...s.hosts.values()].map(h => hostRow(h, {now: hubNow, zone})));
  RECENT.splice(0, RECENT.length, ...s.events.map(e => eventRow(e, zone)));
  paintIncidents(s);
  paintAlerts(s);
  paintUptime(s);
  if (s.me) restoreDrafts(s.me.user.id);
  else if (s.phase === 'signedOut') keptDrafts = null;
  paintBackups(s);
  if (s.settings) dropSettled();
  if (!s.me){ leaveHub(); PP.name = null; }
  if (TEAM.role === 'admin' && s.me?.user.role === 'viewer' && S.route === 'settings' && ['hub', 'users'].includes(S.section)) toast(ROLE_WHY);
  Object.assign(TEAM, s.me ? teamOf(s.me.user) : {name: '', oncall: '', role: '', initials: ''});
  Object.assign(LIVE, {state: s.connection, attempt: STORE.stream.attempt, dataAt: s.settings ? wallTime(s.freshAt + s.offset, zone) : 0, retryAt: STORE.stream.retryAt && appNow() + STORE.stream.retryAt - Date.now()});
  const frame = [s.phase, s.connection, NOTICE, CAN_WRITE, HUB_VERSION, TEAM.name, TEAM.role, JSON.stringify(ONBOARDING), openIncidents(), s.hub?.backup?.stale, JSON.stringify([...INC, ...s.incidents?.items ?? []].map(i => [i.id, i.status, i.title, i.subject, i.held?.until])), s.error?.message,
    JSON.stringify([mutedNow().map(c => [c.silence?.id ?? c.window.id, c.until, c.what]), s.mutes?.windows, s.settings, S.route === 'alerts' && [heartbeatState().set, heartbeatState().bad, s.hub?.heartbeat?.skipped_reason, s.hub?.heartbeat?.last_error], mutesUnread(), S.route === 'incidents' && HUB_INC?.detail?.incident && incidentHeldText(HUB_INC.detail)]), JSON.stringify([...s.hosts.values()].flatMap(h => h.alerts_off_mounts ? [h.id, h.alerts_off_mounts] : []))].join('|');
  const same = frame === painted && !deleted;
  if (same && s.screen !== paintedScreen && paintedData && paintedData === alertsShown()){ paintedScreen = s.screen; paintGuards(); }
  if (same && (s.screen === paintedScreen || picksText())){ syncStatusBar(); paintLive(); return; }
  if (same && !held && patchBackups()){ paintedScreen = s.screen; syncStatusBar(); return; }
  painted = frame;
  if (deleted){ LAST.overview = '#/overview'; toast(`${deleted} was deleted`); }
  deleted && S.route === 'overview' || s.phase === 'ready' && paintedPhase !== 'ready' ? route(!deleted) : render();
  if (s.phase === 'ready' && paintedPhase !== 'ready'){
    document.querySelectorAll('.flyout [data-arg=All] .n, [data-ms-sc=All] .mono').forEach(n => n.textContent = fmtN(HOSTS.length));
    refreshCmdk();
  }
  paintedPhase = s.phase;
  paintedScreen = s.screen;
  paintedData = alertsShown();
}
function reloadWhenClosed(now){
  clearTimeout(reloading);
  if (now) closeModal({instant: true});
  if (modalOpen()) return void (reloading = setTimeout(reloadWhenClosed, 1000));
  if (!now) keepDrafts();
  mustReload = true;
  location.reload();
}
function createHub(){
  const request = window.fetch.bind(window);
  const client = createClient({fetch: request, onUnauthenticated: () => STORE.signedOut()});
  return createStore({client, onChange: () => { paintStore(); syncPublic(); }, reload: reloadWhenClosed,
    connect: handlers => {
      const options = {fetch: client.fetch, onUnauthenticated: client.expire, ...handlers};
      if (typeof SharedWorker !== 'function') return createStream(options);
      const stream = createSharedStream(STREAM_WORKER, options, () => client.me().catch(error => { if (error.status === 401) throw error; }).then(() => setTimeout(() => stream.open(), 1000), () => {}));
      return stream;
    }});
}
