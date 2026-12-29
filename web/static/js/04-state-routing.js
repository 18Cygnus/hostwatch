/* ───────── State & routing: each section remembers where you were ───────── */
const S = {route:'overview', host:null, inc:null, scope:'All', sort:'sev', dir:'asc', tab:'open', checks:{}, range:'24h', q:'', check:null, utab:'all', utype:null, urange:'7d', lq:'', llevel:'all', lrange:'1h'};
const LAST = {overview:'#/overview', incidents:'#/incidents', uptime:'#/uptime', backups:'#/settings/backups'};
const PENDING = new Set([
  'logrule',
]);
const offers = k => !PENDING.has(k) && (!['users', 'hosts', 'hub', 'backups'].includes(k) || CAN_WRITE && !DEMO);
const later = k => k === 'logs' && !DEMO;
let DEMO = false, NOTICE = '', CAN_WRITE = true, HUB_VERSION = '', SAMPLE_HOST = 'my-server', RECENT_SPAN = 'latest', ZONE = 'UTC', HOVER = null;
let saveAlerts = () => {}, resetAlerts = () => {}, aSavedHTML = () => '';
let APP_T0 = 0, appNow = () => 0, routable = () => true, reconnect = () => {}, pageShown = () => {};
const lsGet = k => { try { return localStorage.getItem(k); } catch (e) { return null; } };
const lsSet = (k, v) => { try { localStorage.setItem(k, v); } catch (e) {} };
let HINT = Math.min(7, Math.max(1, parseInt(new URLSearchParams(location.search).get('hint') || lsGet('hw-hint') || '1', 10) || 1));
const HINTS = [
  ['Icon', 'The grid icon turns into a corner arrow.'],
  ['Child row', 'The open host shows as a row under Overview.'],
  ['Host chip', 'The host’s name sits inside the button.'],
  ['Soft pill', 'The button switches to an outlined tint.'],
  ['Keycap', 'Shows the key that gets you there: Esc back, O to return.'],
  ['Label', 'The label says where a click takes you.'],
  ['Chevron', 'A breadcrumb chevron at the end of the button.'],
];
/* Each scope remembers the host you last opened in it, so flipping Production → Edge → Production lands you back where you were. */
const HOST_BY_SCOPE = {};
const SEV_RANK = {crit:0, warn:1, ok:2, pending:3, paused:4};
const ORDER = ['Production','Edge','Internal'];
/* In tight spots show the first DNS label: ip-10-120-34-217.ap-southeast-1.compute.internal → ip-10-120-34-217. The suffix is shared, the label is what differs (#6). */
const shortHost = id => String(id ?? '').split('.')[0];
/* Long hostnames break only at dots, never at a hyphen inside a label (ap-southeast-|1 read as two words). Copying still gives the real name. */
const hostHTML = name => joinHTML(String(name ?? '').split('.').map(l => html`<span class="nb">${l}</span>`), html`.<wbr>`);
/* The chip has room for ~12 characters; cut the middle so ip-10-120-34-217 and ip-10-120-35-9 still differ (ip-1…34-217 vs ip-1…0-35-9). */
const midCut = (t, n = 11) => t.length <= n ? t : t.slice(0, 4) + '…' + t.slice(-(n - 5));
/* Groups come from the hosts themselves: the known ones first in their usual order, anything else after, A to Z, empty ones left out (#1). */
const groupRank = g => { const i = ORDER.indexOf(g); return i < 0 ? ORDER.length : i; };
const groupsOf = (list = HOSTS) => [...new Set(list.map(h => h.group))].sort((a, b) => groupRank(a) - groupRank(b) || a.localeCompare(b));
const scopeGroups = () => [['All', HOSTS.length], ...groupsOf().map(g => [g, HOSTS.filter(h => h.group === g).length])];
const scopeName = g => g === 'All' ? 'All hosts' : g;
const fmtN = n => new Intl.NumberFormat('en-US').format(n);
const unread = () => !!STORE && !STORE.state.settings;
const scopeCount = n => unread() ? '' : fmtN(n);
/* When the open host falls outside the new scope, stay in the detail view and open the scope's most urgent host instead of dropping back to the grid. */
function hostForScope(g){
  const remembered = HOST_BY_SCOPE[g];
  if (remembered && inScope(byId(remembered))) return remembered;
  return HOSTS.filter(inScope).slice().sort((a, b) => SEV_RANK[a.status] - SEV_RANK[b.status] || groupRank(a.group) - groupRank(b.group) || a.group.localeCompare(b.group) || HOSTS.indexOf(a) - HOSTS.indexOf(b))[0]?.id;
}
const SECTIONS = {
  observe:[['overview','Overview',I.grid],['incidents','Incidents',I.siren],['logs','Logs',I.logs],['uptime','Uptime checks',I.pulse]],
  configure:[['alerts','Alert rules',I.bell],['settings','Settings',I.gear], ['backups','Backups',I.archive]],
};
let enterSplit = false, enterInc = false, enterUp = false, enterLogs = false, enterAl = false;
let iconSwap = false;  // true only on the render that enters or leaves a host, never while ↑/↓ switch hosts
const inScope = h => !!h && (S.scope === 'All' || h.group === S.scope);
const STATE_LIST = ['live', 'loading', 'stale', 'offline'];
const LIVE = {on: true, state: 'loading', dataAt: 0, retryAt: 0, attempt: 0};   // dataAt: when data was last fresh (app clock)
let mIncOpen = false;
const isMobile = () => matchMedia('(max-width: 640px)').matches;
function go(hash){ if (location.hash === hash) route(); else location.hash = hash; }
let routedHash = '';
function route(arrived){
  if (!routable()){ closeForNavigation(); render(); return; }
  routedHash = location.hash;
  const parts = location.hash.replace(/^#\/?/, '').split('/');
  const r = parts[0] === 'settings' && parts[1] === 'backups' && !DEMO ? 'backups' : parts[0] || 'overview';
  S.section = parts[0] === 'settings' ? parts[1] : '';
  S.field = S.section === 'hub' ? parts[2] : '';
  const prevHost = S.host, prevRoute = S.route;
  if (!arrived) closeForNavigation();
  AL.menu = false;
  S.route = ['overview','incidents','logs','uptime','alerts','settings','backups'].includes(r) && !PENDING.has(r) ? r : 'overview';
  if (S.route !== 'uptime' || prevRoute !== 'uptime'){ clearTimeout(sliding); sliding = 0; }
  if (prevRoute === 'backups' && S.route !== 'backups') leaveBackups();
  if (S.route === 'settings') LAST.settings = S.section ? '#/settings/' + S.section : '#/settings';
  if (S.route === 'overview'){
    S.host = parts[1] && byId(parts[1]) ? parts[1] : null;
    if (!S.host && (prevRoute !== 'overview' || prevHost) && S.sort === 'sev') sortFrozen = null;
    /* A typed, shared or cross-page link can name a host outside the scope: the link wins, so the scope moves to that
       host's group (the list then holds it and ↑/↓ count from it). #/foo and gone hosts are rewritten to what is shown (B10). */
    if (S.host && !inScope(byId(S.host))){ S.scope = byId(S.host).group; S.q = ''; }
    const shown = S.host ? '#/overview/' + S.host : '#/overview';
    if (location.hash && location.hash !== shown) history.replaceState(null, '', shown);
    LAST.overview = shown; enterSplit = !!S.host && (!prevHost || prevRoute !== 'overview'); if (S.host) HOST_BY_SCOPE[S.scope] = S.host; }
  if (S.route !== prevRoute || S.host !== prevHost) DISKS.of = null;
  iconSwap = S.route === 'overview' && prevRoute === 'overview' && !!S.host !== !!prevHost;  // entering or leaving a host, not switching sections
  enterInc = S.route === 'incidents' && prevRoute !== 'incidents';
  if (S.route === 'incidents' && !parts[1]) mIncOpen = false;   // #/incidents is the inbox (phone); an id opens the story
  enterUp = S.route === 'uptime' && prevRoute !== 'uptime';
  if (enterUp) U.drawer = !!history.state?.drawer;
  enterLogs = S.route === 'logs' && prevRoute !== 'logs';
  enterAl = S.route === 'alerts' && prevRoute !== 'alerts';
  if (enterAl) U.drawer = !!history.state?.drawer;
  if (S.route === 'uptime'){ if (parts[1] && (!DEMO || cById(parts[1]))) S.check = parts[1]; LAST.uptime = '#/uptime' + (S.check ? '/' + S.check : ''); }
  if (S.route === 'alerts'){ if (parts[1] && (!DEMO || rById(parts[1]))){ if (!enterAl) AL.lastRule = null; AL.rule = parts[1]; } LAST.alerts = '#/alerts/' + AL.rule; }   // a rule picked under a filter is the one All comes back to (C20)
  if (S.route === 'incidents' && !DEMO) hubRouteIncident(parts[1]);
  else if (S.route === 'incidents'){ if (parts[1] && INC.find(i => i.id === parts[1])){ S.inc = parts[1]; mIncOpen = true; if (!inScope(byId(INC.find(i => i.id === parts[1]).host))) S.scope = 'All'; } const inc = INC.find(i => i.id === S.inc); if (inc && (parts[1] || !isMobile())) S.tab = inc.status; LAST.incidents = '#/incidents/' + S.inc; }   // the phone inbox keeps the tab it was left on (b6)
  render();
}
function navTo(sec){
  // On a phone, Incidents opens the inbox first: triage starts from the list, not from whichever incident was open (C14).
  if (sec === 'incidents' && isMobile()){ if (S.route !== 'incidents' || mIncOpen) go('#/incidents'); return; }
  if (S.route === sec){ if (sec === 'overview' && S.host) go('#/overview'); return; }  // second click on the active section returns to its root
  go(LAST[sec] || '#/' + sec);
}

