/* ───────── Alert rules: saved in this browser ───────── */
/* Rules, maintenance windows and channels live in one versioned key, hw-alerts, written on every change and read once
   before the first render. Stored data is parsed here and nowhere else: a wrong version or any off-shape entry means
   the whole set is unreadable, so the demo set shows (and says so) rather than half a rule list. Mute ends are kept as
   wall-clock time: the app clock restarts at 14:09 on every load, wall time doesn't, so a mute keeps the time it has
   left across a reload. Dev datasets (?data=) are a sandbox: they never read or write it. */
const AL_KEY = 'hw-alerts', AL_V = 1, AL_SANDBOX = !!DEV_DS;
let alUnread = false;   // a saved set was there but could not be read; the demo set shows until the next change
const AL_DEMO = JSON.stringify({rules: RULES, wins: MAINT_WINS, chans: CHANNELS});
const alClockGap = () => Date.now() - appNow();   // app clock → wall clock
function saveAlerts(){
  if (AL_SANDBOX) return;
  alUnread = false;
  const gap = alClockGap();
  lsSet(AL_KEY, JSON.stringify({v: AL_V, rules: RULES.map(r => r.mute == null ? r : {...r, mute: r.mute + gap}), wins: MAINT_WINS, chans: CHANNELS}));
}
function parseAlerts(raw){
  let d; try { d = JSON.parse(raw); } catch (e) { return null; }
  const str = v => typeof v === 'string', tok = t => str(t) || (t && typeof t === 'object' && (str(t.t) || (str(t.k) && Number.isFinite(t.v) && str(t.u))));
  const rule = r => r && str(r.id) && str(r.name) && URG[r.urg] && typeof r.on === 'boolean' && Array.isArray(r.sent) && r.sent.every(tok)
    && Array.isArray(r.fires) && (r.mute == null || Number.isFinite(r.mute)) && (r.hist == null || Array.isArray(r.hist))
    && (r.logq == null || ['host', 'src', 'lvl', 'pat'].every(k => str(r.logq[k])));
  const win = w => w && ['name', 'when', 'rules', 'hosts', 'next'].every(k => str(w[k]));
  const chan = c => c && str(c.id) && str(c.name) && str(c.desc) && (c.hist == null || Array.isArray(c.hist));
  if (!d || d.v !== AL_V || !Array.isArray(d.rules) || !Array.isArray(d.wins) || !Array.isArray(d.chans)) return null;
  if (!d.rules.every(rule) || !d.wins.every(win) || !d.chans.every(chan) || new Set(d.rules.map(r => r.id)).size !== d.rules.length) return null;
  const gap = alClockGap();
  d.rules.forEach(r => { if (r.mute != null) r.mute -= gap; });
  return d;
}
function applyAlerts(d){ RULES.splice(0, RULES.length, ...d.rules); MAINT_WINS.splice(0, MAINT_WINS.length, ...d.wins); CHANNELS.splice(0, CHANNELS.length, ...d.chans); }
if (!AL_SANDBOX){
  const raw = lsGet(AL_KEY), d = raw == null ? null : parseAlerts(raw);
  if (d) applyAlerts(d);
  else if (raw != null){ alUnread = true; setTimeout(() => toast('Saved alert rules could not be read, so the demo set is showing. Your next change replaces them.', {duration: 7000}), 600); }
}
/* Reset puts the demo set back the way a fresh load shows it (the OOM mute again has its hour left) and offers Undo. */
function resetAlerts(){
  const before = lsGet(AL_KEY); if (before == null) return;
  const demo = JSON.parse(AL_DEMO), shift = appNow() - APP_T0;
  demo.rules.forEach(r => { if (r.mute != null) r.mute += shift; });
  applyAlerts(demo); AL.send = {}; AL.menu = false;
  try { localStorage.removeItem(AL_KEY); } catch (e) {}
  alUnread = false; pendingFocus = '#view .a-saved';   // the Reset link is gone; focus stays where it was, on the line that says what happened
  render();
  toast('Alert rules, windows and channels are back to the demo set', {action: 'Undo', onAction: () => { const d = parseAlerts(before); if (!d) return; applyAlerts(d); lsSet(AL_KEY, before); render(); }});
}
const aSavedHTML = () => html`<p class="a-saved mu" tabindex="-1">${AL_SANDBOX ? 'Dev dataset: changes here are not saved.' : alUnread ? 'Saved rules could not be read, so the demo set is showing. Your next change replaces them.' : lsGet(AL_KEY) == null ? 'Changes to rules, windows and channels are saved in this browser.' : html`Your rules, windows and channels are saved in this browser. <button class="a-link btn" data-act="areset">Reset to the demo set</button>`}</p>`;

