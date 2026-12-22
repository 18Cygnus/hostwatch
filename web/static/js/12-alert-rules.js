/* ───────── Alert rules ───────── */
/* A short, curated set of rules, grouped by who gets woken. Every rule is one sentence whose values are chips you can
   type into; the backtest under it replays the last 7 days with the new values as you type (no animation: it follows
   typing). Built on reports/Riset desain alert rules.md: few alerts, each one asking for an action. Decided with the
   owner on 2026-12-12: group by urgency; a mute that ends while the rule still fires sends one notification; CPU may
   wake someone if you choose so. Quiet hours are still open, so they ship off with a switch in the status line. */
const URG = {
  wake: {name: 'Wake me up', icon: 'crit', dest: 'ntfy · hostwatch-urgent', pri: 'priority 5'},
  today: {name: 'Tell me today', icon: 'warn', dest: 'ntfy · hostwatch-daily', pri: 'priority 3'},
  log: {name: 'Just log it', icon: null, dest: 'Timeline only', pri: ''},
};
const URG_ORDER = ['wake', 'today', 'log'];
/* Hourly samples for the 7-day backtest, shaped like the story: db-primary's disk crossed 90 % once on Monday (a dump
   job), dropped after a clean-up and is past 90 again now; worker-queue's CPU runs hot a few afternoons and is above 85 %
   right now. Seeded, so screenshots stay the same. */
function btSeries(kind){
  const r = rng('bt-' + kind), n = 168, keys = kind === 'disk'
    ? [[0, 71], [40, 74], [44, 84], [50, 92.5], [58, 91], [61, 76], [100, 80], [140, 85], [152, 88.5], [158, 91.6], [167, 91]]
    : [[0, 48], [30, 52], [38, 88], [41, 55], [70, 50], [86, 89], [90, 60], [120, 58], [134, 92], [137, 57], [160, 70], [164, 90], [167, 91]];
  const at = i => { for (let k = 0; k < keys.length - 1; k++){ const [a, va] = keys[k], [b, vb] = keys[k + 1]; if (i >= a && i <= b) return va + (vb - va) * (i - a) / (b - a); } return keys.at(-1)[1]; };
  return Array.from({length: n}, (_, i) => Math.max(0, Math.min(100, at(i) + (r() - .5) * (kind === 'disk' ? 1.2 : 6))));
}
const BT = {disk: btSeries('disk'), cpu: btSeries('cpu')};
const chipV = (rule, k) => rule.sent.find(t => typeof t === 'object' && t.k === k)?.v;
const RULES = [
  {id: 'host-offline', name: 'Host offline', urg: 'wake', on: true, scope: 'All hosts', st: 'firing', since: 'edge-sg-02 · 7 min', last: '7 min ago', fires: [27],
    sent: ['No data from the agent for', {k: 'for', v: 3, u: 'min'}, 'on', {t: 'any host'}], todo: 'Check whether the host itself is up (provider console, ping). If it is, the agent stopped: `systemctl status hostwatch-agent`.'},
  {id: 'check-failing', name: 'Uptime check failing', urg: 'wake', on: true, scope: 'All checks', st: 'ok', last: '7 min ago', fires: [9, 27],
    sent: [{k: 'fails', v: 2, u: 'failed checks'}, 'in a row · recovers after', {k: 'passes', v: 2, u: 'passes'}], todo: 'Open the check in Uptime checks: the probe results say whether it is DNS, TLS, a timeout or the app answering an error.'},
  {id: 'disk-fill', name: 'Disk will fill', urg: 'wake', on: true, scope: 'All hosts', st: 'ok', last: 'Never', fires: [], safety: true,
    sent: ['Full within', {k: 'within', v: 4, u: 'h'}, 'at the current rate, only once it is above', {k: 'floor', v: 70, u: '%'}], todo: 'Something is writing fast. Find it with `du -xh / --max-depth=2 | sort -h | tail`; runaway logs and dumps are the usual cause.'},
  {id: 'drive', name: 'Drive or RAID failing', urg: 'wake', on: true, scope: '3 hosts', st: 'ok', last: 'Never', fires: [], safety: true,
    sent: [{t: 'SMART failed'}, ',', {t: 'media errors'}, 'or', {t: 'array degraded'}], todo: 'Do not reboot. Check `smartctl -a` or `zpool status`, make sure the last backup is good, then replace the drive.'},
  {id: 'backup', name: 'Backup missed twice', urg: 'wake', on: true, scope: 'backup-nas', st: 'ok', last: '18 days ago', fires: [], safety: true,
    sent: ['No ping from', {t: 'nightly-restic'}, 'for', {k: 'runs', v: 2, u: 'runs'}], todo: 'Run the job by hand and read its output: `systemctl start restic-backup && journalctl -u restic-backup -n 50`.'},
  {id: 'disk-full', name: 'Disk almost full', urg: 'today', on: true, scope: 'All hosts', last: '12 min ago', fires: [8, 9, 26, 27], bt: 'disk', field: 'disk', mins: 12,
    sent: ['When', {t: 'disk used'}, 'is above', {k: 'th', v: 90, u: '%'}, 'for', {k: 'for', v: 2, u: 'min'}, 'on', {t: 'any host'}, '.', '\n', 'Clears below', {k: 'clear', v: 80, u: '%'}, '.'],
    todo: 'Find what grew: `du -xh /var | sort -h | tail`. Old Postgres WAL and container logs are the usual cause.'},
  {id: 'tls', name: 'TLS certificate expiring', urg: 'today', on: true, scope: '5 HTTPS checks', st: 'ok', last: '41 days ago', fires: [], safety: true,
    sent: ['Under', {k: 'days', v: 14, u: 'days'}, 'left on any checked certificate'], todo: 'Renewal is usually automatic. If it is not happening, check the ACME client log (Caddy, certbot) on the host that serves it.'},
  {id: 'restarts', name: 'Container restart loop', urg: 'today', on: true, scope: 'All hosts', st: 'pending', badge: 'Flapping', last: '2 h ago', fires: [2, 5, 6, 9, 13, 14, 17, 21, 25],
    sent: [{k: 'n', v: 3, u: 'restarts'}, 'in', {k: 'win', v: 10, u: 'min'}, '· clears after', {k: 'quiet', v: 10, u: 'quiet min'}], todo: 'Read the container’s last lines in Logs before it restarts again: `docker logs --tail 50 <name>`.'},
  {id: 'oom', name: 'Out-of-memory kill', urg: 'today', on: true, scope: 'All hosts', st: 'ok', mute: (15 * 3600 + 9 * 60) * 1000, last: '1 h ago', fires: [24],
    sent: ['Any OOM kill in the last', {k: 'win', v: 30, u: 'min'}], todo: 'See which process was killed with `journalctl -k | grep -i oom`, then give it a memory limit or the host more RAM.'},
  {id: 'cpu', name: 'CPU busy', urg: 'log', on: true, scope: 'All hosts', last: '18 min ago', fires: [6, 14, 22, 27], bt: 'cpu', field: 'cpu', mins: 18,
    sent: ['When', {t: 'CPU'}, 'is above', {k: 'th', v: 85, u: '%'}, 'for', {k: 'for', v: 10, u: 'min'}, 'on', {t: 'any host'}, '.', '\n', 'Clears below', {k: 'clear', v: 75, u: '%'}, '.'],
    todo: 'High CPU alone is often normal (builds, backups). Look at what users feel first: slow checks or errors in Logs.'},
  {id: 'reboot', name: 'Host rebooted', urg: 'log', on: true, scope: 'All hosts', st: 'ok', last: '3 days ago', fires: [8, 22],
    sent: ['Uptime under', {k: 'up', v: 3, u: 'min'}], todo: 'Nothing to do if you rebooted it. If not, check the provider’s status page and the kernel log.'},
];
if (DEV_DS === 'worst') RULES.find(r => r.id === 'restarts').name = 'Container restart loop on payments-api, checkout-worker and notification-dispatcher (prod)';   // a long name next to the Flapping badge (C6)
const PRESETS = [
  {id: 'ram', name: 'RAM running out', urg: 'today', sub: 'Available under 10 % · Tell me today', sent: ['Available memory under', {k: 'th', v: 10, u: '%'}, 'for', {k: 'for', v: 5, u: 'min'}], todo: 'Find the biggest process with `ps aux --sort=-rss | head`. Page cache does not count: this rule watches available memory.'},
  {id: 'hot', name: 'Too hot', urg: 'log', sub: 'Above the sensor’s own limit · Just log it', sent: ['Above the sensor’s own limit for', {k: 'for', v: 5, u: 'min'}], todo: 'Check fans and airflow. Sustained heat shortens drive life.'},
];
const AL = {rule: 'disk-full', filter: 'all', tab: 'rules', menu: false, quiet: lsGet('hw-quiet') === '1', send: {}};   // send: channel ids with a test on its way
const rById = id => RULES.find(r => r.id === id);
/* Metric rules decide their own state from the hosts in scope, so editing the threshold changes the row live. */
/* A rule's own scope (all hosts, a group or one host) narrows the hosts it watches, on top of the page scope (C7). */
const inRuleScope = (scope, h) => !scope || scope === 'All hosts' || h.group === scope || h.id === scope;
function ruleHits(r){
  if (!r.field) return [];
  const th = chipV(r, 'th');
  return HOSTS.filter(h => inScope(h) && inRuleScope(r.scope, h) && h[r.field] != null && h[r.field] > th).map(h => h.id);
}
function ruleState(r){
  if (!r.on) return 'off';
  const st = r.field ? (ruleHits(r).length ? 'firing' : 'ok') : r.logq ? (lineCount(logNow(r)) >= chipV(r, 'n') ? 'firing' : 'ok') : r.st;
  return r.mute && st !== 'off' ? 'muted' : st;
}
/* Log rules match lines in Logs: an optional host, source and lowest level, plus a pattern where * stands for any text
   (anywhere in the message, any case). They fire when at least n matching lines arrived in the last win minutes. */
const LVL_SAY = {'': 'any level', INF: 'info level or worse', WRN: 'warning level or worse', ERR: 'error level'};
const globRe = p => new RegExp(p.split('*').map(x => x.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('.*?'), 'i');
function logHits(q, since = logClock - 3600000){   // by default the last hour, even when Logs holds the week
  const re = globRe(q.pat), min = q.lvl ? LVL_RANK[q.lvl] : -1, out = [];
  for (const l of LOGS){   // newest first, so the window ends at the first older line
    if (l.t < since) break;
    if ((!q.host || l.host === q.host) && (!q.src || l.src === q.src) && LVL_RANK[lvlOf(l)] >= min && re.test(plain(l.msg))) out.push(l);
  }
  return out;
}
const lineCount = ls => ls.reduce((a, l) => a + (l.n || 1), 0);
const logNow = r => logHits(r.logq, appNow() - chipV(r, 'win') * 60000);
const logSent = (q, n, win) => ['Lines from', {t: q.src || 'any source'}, 'on', {t: q.host || 'any host'}, 'at', {t: LVL_SAY[q.lvl] || 'any level'}, 'matching', {t: q.pat, m: 1}, '\n', 'At least', {k: 'n', v: n, u: 'line|lines'}, 'in', {k: 'win', v: win, u: 'min'}];
/* A chip unit written "line|lines" follows its value. */
const unitOf = (t, v = t.v) => t.u.includes('|') ? t.u.split('|')[v === 1 ? 0 : 1] : t.u;
/* Mutes run on the app clock (the status bar's): r.mute is the end time in app-clock ms, counted from midnight of the
   first day, so 08:00 tomorrow is 32 h. A once-a-second tick ends them on time (see muteTick). */
const hm = t => fmtT(((t % DAY) + DAY) % DAY).slice(0, 5);
const clockLbl = t => hm(t) + (Math.floor(t / DAY) > Math.floor(appNow() / DAY) ? ' tomorrow' : '');
const next08 = () => { const n = appNow(), t = Math.floor(n / DAY) * DAY + 8 * 3600000; return t > n ? t : t + DAY; };
function muteLeft(r){
  const m = Math.ceil((r.mute - appNow()) / 60000);
  return m <= 0 ? 'ending now' : m < 60 ? `${m} min left` : `${Math.floor(m / 60)} h${m % 60 ? ` ${m % 60} min` : ''} left`;
}
const mleftHTML = r => `<span class="a-left" data-mleft="${esc(r.id)}">${muteLeft(r)}</span>`;
/* What happened to a rule in this browser, newest first: mutes, unmutes, the notification a mute end sent, on/off. */
function ruleLog(r, text, t = appNow()){ (r.hist ||= []).unshift({at: hm(t), text}); if (r.hist.length > 12) r.hist.length = 12; }
const histHTML = r => r.hist?.length ? `<div class="u-sec" id="ahist"><h3>History</h3><ul class="a-hl">${r.hist.slice(0, 8).map(h => `<li><span class="mono">${esc(h.at)}</span><span>${esc(h.text)}</span></li>`).join('')}</ul></div>` : '<div id="ahist" hidden></div>';
/* A mute that ends while the rule still fires sends exactly one notification (owner, 2026-12-12), routed like any alert
   of that urgency: Wake me up pushes day or night, Tell me today waits for the 08:00 summary inside quiet hours, Just
   log it only writes the timeline. Unmuting early is a mute ending too. r.mute is cleared first, so nothing sends twice. */
function muteRoute(r, t){
  if (r.urg === 'log') return 'written to the timeline; Just log it never pushes';
  if (!CHANNELS.length) return 'nobody notified: no channel is set up';
  const h = Math.floor((((t % DAY) + DAY) % DAY) / 3600000), quiet = AL.quiet && (h >= 23 || h < 7);
  if (r.urg === 'today' && quiet) return `held for the 08:00 summary on ${URG.today.dest}`;
  return `one notification sent to ${URG[r.urg].dest}${quiet ? ', breaking quiet hours' : ''}`;
}
function endMute(r, early){
  const t = early ? appNow() : r.mute, what = early ? 'Unmuted' : 'Mute ended';
  r.mute = null;
  if (ruleState(r) !== 'firing'){ ruleLog(r, `${what} · not firing, nothing sent`, t); return; }
  const route = muteRoute(r, t);
  ruleLog(r, `${what} while firing · ${route}`, t);
  toast(`${r.name} is still firing · ${route}`);
}
function backtest(r){
  const v = BT[r.bt], th = chipV(r, 'th'), clear = Math.min(th, chipV(r, 'clear') ?? th), runs = []; let on = -1;
  v.forEach((x, i) => { if (on < 0 && x > th) on = i; else if (on >= 0 && x < clear){ runs.push([on, i]); on = -1; } });
  if (on >= 0) runs.push([on, v.length - 1, true]);
  return {v, th, clear, runs};
}
const sentText = r => r.sent.filter(t => t !== '.').map(t => t === '\n' ? '·' : typeof t === 'string' ? t : t.t ? t.t : `${t.v} ${unitOf(t)}`).join(' ').replace(' ,', ',').replace('· Clears', '· clears').replace('· At least', '· at least');
function ruleIcon(r, st){
  if (st === 'firing') return URG[r.urg].icon ? ICON[URG[r.urg].icon] : '<span class="si a-fire" aria-label="Firing"></span>';
  if (st === 'pending') return '<span class="si a-pend" aria-label="Flapping"></span>';
  if (st === 'muted') return `<span class="si a-mute" aria-label="Muted">${I.belloff}</span>`;
  return '<span class="si" aria-hidden="true"></span>';
}
function lastText(r, st){
  if (st === 'off') return 'Off';
  if (st === 'muted') return `Muted until ${clockLbl(r.mute)}`;
  if (st === 'firing' && r.logq){ const ls = logNow(r), n = lineCount(ls); return `Firing · ${ls[0].host} · ${n} ${n === 1 ? 'line' : 'lines'}`; }
  if (st === 'firing'){ const hits = r.field ? ruleHits(r) : [r.since]; return r.field ? `Firing · ${hits[0]}${hits.length > 1 ? ` +${hits.length - 1}` : ''} · ${r.mins} min` : `Firing · ${r.since}`; }
  return r.field ? (fireSlots(r).length ? 'Earlier this week' : 'Never') : r.last;
}
/* "Fired N times" counts firings, not six-hour slots (AR12). A metric rule's firings are the same 7-day replay as its
   backtest, so typing a threshold moves the row's ticks too; a log rule replays the hour Logs holds; an event rule keeps
   its recorded firings, one entry each, by slot (two in one slot share a tick). */
function fireSlots(r){
  if (r.bt) return HOSTS.some(h => inScope(h) && inRuleScope(r.scope, h) && h[r.field] != null) ? backtest(r).runs.map(q => Math.min(27, Math.floor(q[0] / 6))) : [];
  if (r.logq) return lineCount(logHits(r.logq)) >= chipV(r, 'n') ? [27] : [];
  return r.fires;
}
const strip7 = (r, st) => { const f = fireSlots(r); return `<span class="a7${st === 'muted' || st === 'off' ? ' q' : ''}" aria-label="Fired ${f.length} ${f.length === 1 ? 'time' : 'times'} in the last 7 days">${[...new Set(f)].map(i => `<i style="left:${(i * 100 / 28).toFixed(1)}%"></i>`).join('')}</span>`; };
const AL_RANK = {firing: 0, pending: 1, muted: 2, ok: 3, off: 4};
const MAINT_WINS = [
  {name:'Nightly backup', when:'Every day · 01:00–02:00', rules:'Backup missed twice, Disk will fill', hosts:'backup-nas', next:'Sun 01:00 · Mon 01:00 · Tue 01:00'},
  {name:'Weekly updates', when:'Sundays · 03:00–04:00', rules:'*', hosts:'*', next:'Dec 13 · Dec 20 · Dec 27'},   // * = everything, counted when drawn (C24)
];
const CHANNELS = [
  {id:'urgent', name:'ntfy · hostwatch-urgent', desc:'Wake me up · priority 5, breaks Do Not Disturb on Android'},
  {id:'daily', name:'ntfy · hostwatch-daily', desc:'Tell me today · priority 3'},
  {id:'mail', name:'Email · you@home.lab', desc:'Second channel for Wake me up, in case the phone is the problem'},
];
/* The name truncates before the badge, Last fired or the switch give way; the full name is in the tooltip (C6). */
const aNameHTML = (r, st) => `${ruleIcon(r, st)}<span><b><span class="a-nm" title="${esc(r.name)}">${esc(r.name)}</span>${r.badge && st !== 'off' ? `<span class="a-badge">${esc(r.badge)}</span>` : ''}</b><span class="a-sent">${esc(sentText(r))}</span></span>`;
function aRowHTML(r){
  const st = ruleState(r);
  return `<div class="arow${st === 'off' ? ' off' : ''}" data-act="arule" data-arg="${esc(r.id)}" role="button" tabindex="0" ${r.id === AL.rule ? 'aria-current="true"' : ''}>
    <span class="a-name">${aNameHTML(r, st)}</span>
    <span class="a-scope">${esc(r.scope)}</span><span class="a-7c">${strip7(r, st)}</span>
    <span class="a-last${st === 'firing' ? ' hot' : ''}">${esc(lastText(r, st))}</span>
    <button class="a-sw btn" data-act="atoggle" data-arg="${esc(r.id)}" role="switch" aria-checked="${r.on}" aria-label="${r.on ? 'Turn off' : 'Turn on'} ${esc(r.name)}"><i></i></button></div>`;
}
function routeLine(u){
  if (u === 'wake') return `${URG.wake.dest} · ${URG.wake.pri} · ${AL.quiet ? 'breaks quiet hours' : 'pushes day or night'}`;
  if (u === 'today') return `${URG.today.dest} · ${AL.quiet ? 'held for the 08:00 summary during quiet hours' : 'pushes right away'}`;
  return 'Timeline and dashboard only · never pushes';
}
/* One <i> per letter so the word can roll in as a wave; the gaps shrink so the tail catches up with the head */
const Q_GAPS = [0, 16, 13, 11, 9, 8, 7, 6, 5, 5, 4];
function qChars(word){ let d = 0; return [...word].map((c, i) => `<i style="--d:${d += Q_GAPS[Math.min(i, Q_GAPS.length - 1)]}ms">${c}</i>`).join(''); }
function aStatHTML(){
  const live = RULES.filter(r => ruleState(r) === 'firing'), muted = RULES.filter(r => ruleState(r) === 'muted');
  const pushes = live.filter(r => r.urg !== 'log').length, allOff = RULES.length > 0 && RULES.every(r => !r.on);
  // "Nothing firing" in green would be a false all-clear when nothing is being evaluated (C19)
  return `<div class="astat" id="astat">
    <span class="as-i">${live.length ? ICON.crit : allOff ? ICON.warn : '<span class="si a-okdot"></span>'}<b>${live.length ? `${live.length} firing` : allOff ? `All ${RULES.length} rules off` : 'Nothing firing'}</b>${allOff ? '<span class="mu">· nothing is watched</span>' : ''}${live.length && pushes < live.length ? `<span class="mu">· ${live.length - pushes} log only</span>` : ''}</span>
    ${muted.length ? `<span class="as-i"><span class="si a-mute">${I.belloff}</span>${muted.length} muted${muted.length === 1 ? ` until ${clockLbl(muted[0].mute)}` : ''}</span>` : ''}
    <button class="as-q btn" data-act="aquiet" aria-pressed="${AL.quiet}" title="${AL.quiet ? 'Turn quiet hours off' : 'Turn quiet hours on'}"><span class="a-sw sm" aria-hidden="true"><i></i></span>Quiet hours<span class="q-t"><span class="q-on">${qChars('23:00–07:00')}</span><span class="q-off">${qChars('off')}</span></span></button>
    <span class="as-hb mu" title="hostwatch pings healthchecks.io every 5 min. If the pings stop, healthchecks.io emails you: that is how you hear about hostwatch itself going down.">Heartbeat to healthchecks.io · <span class="mono">14:09</span></span>
  </div>`;
}
function chipHTML(t){
  if (t === '\n') return '<br>';
  if (typeof t === 'string') return `<span class="s-w">${esc(t)}</span>`;
  if (t.t) return `<span class="ach${t.m ? ' mono' : ''}">${esc(t.t)}</span>`;
  return `<label class="ach ed"><input data-chip="${t.k}" type="text" inputmode="decimal" value="${t.v}" size="${String(t.v).length}" aria-label="${unitOf(t, 2)}" spellcheck="false" autocomplete="off"${readOnly() ? ' readonly' : ''}><span>${unitOf(t)}</span></label>`;
}
function btHTML(r){
  if (r.logq){
    const ls = logHits(r.logq), n = lineCount(ls);
    return `<div class="a-card a-hist" id="abt"><div class="a-ch"><b>${n ? `Matched ${n} ${n === 1 ? 'line' : 'lines'} in the last hour` : 'No line matched in the last hour'}</b><span class="mu">Replayed on Logs</span></div>${ls.slice(0, 3).map(l => `<div class="a-ll"><span class="mono">${lineTime(l.t).replace(/\.\d+$/, '')}</span><span class="mono">${esc(l.host)}</span><span class="mono">${esc(plain(l.msg))}</span></div>`).join('')}</div>`;
  }
  if (!r.bt) return `<div class="a-card a-hist" id="abt"><div class="a-ch"><b>${r.fires.length ? `Fired ${r.fires.length} ${r.fires.length === 1 ? 'time' : 'times'} in the last 7 days` : 'Has not fired in the last 7 days'}</b><span class="mu">${r.safety && !r.fires.length ? 'Quiet is what a safety rule should be' : 'Event rule · no metric to replay'}</span></div>${strip7(r, ruleState(r)).replace('class="a7', 'class="a7 big')}<div class="xaxis mono"><span>Dec 5</span><span>Dec 7</span><span>Dec 10</span><span>now</span></div></div>`;
  const scopedHosts = HOSTS.filter(h => inScope(h) && inRuleScope(r.scope, h) && h[r.field] != null);
  if (!scopedHosts.length) return `<div class="a-card bt" id="abt"><div class="a-ch"><b>No metric history in ${esc(scopeName(S.scope))}</b><span class="mu">0 reporting hosts</span></div><p class="mu" style="margin-top:6px;font-size:12.5px">Switch scope or wait for a host to report ${esc(r.field)} metrics to preview a 7-day backtest.</p></div>`;
  const topHost = scopedHosts.slice().sort((a, b) => (b[r.field] || 0) - (a[r.field] || 0))[0];
  const {v, th, clear, runs} = backtest(r), W = 400, H = 120, lo = r.bt === 'disk' ? 50 : 0;
  const y = p => (H - (p - lo) / (100 - lo) * H).toFixed(1), x = i => (i / (v.length - 1) * W).toFixed(1);
  const line = v.reduce((d, p, i) => Number.isFinite(p) ? d + (i && Number.isFinite(v[i - 1]) ? 'L' : 'M') + x(i) + ',' + y(p) : d, '');   // a gap, never NaN (A21)
  const tone = r.urg === 'wake' ? 'var(--crit)' : r.urg === 'today' ? 'var(--warn)' : 'var(--text)';
  const n = runs.length, now = ruleHits(r).length > 0;
  return `<div class="a-card bt" id="abt"><div class="a-ch"><b>Would have fired ${n} ${n === 1 ? 'time' : 'times'} in the last 7 days</b><span class="mu">${now ? 'firing now' : 'quiet now'}</span></div>
    <div class="a-lg mu">${r.field === 'disk' ? 'Disk used' : r.field === 'mem' ? 'Memory used' : 'CPU'} on <span class="mono">${esc(topHost.id)}</span>, the host closest to the line</div>
    <svg viewBox="0 0 ${W} ${H}" width="100%" height="${H}" preserveAspectRatio="none" aria-label="Backtest over the last 7 days">
      ${runs.map(q => `<rect data-m-fade x="${x(q[0])}" y="0" width="${(q[1] - q[0]) / (v.length - 1) * W}" height="${H}" style="fill:${tone};opacity:${q[2] ? .16 : .1}"/>`).join('')}
      <line data-m-fade x1="0" x2="${W}" y1="${y(th)}" y2="${y(th)}" style="stroke:${tone}" vector-effect="non-scaling-stroke"/>
      ${clear < th ? `<line data-m-fade x1="0" x2="${W}" y1="${y(clear)}" y2="${y(clear)}" style="stroke:var(--faint)" stroke-dasharray="4 3" vector-effect="non-scaling-stroke"/>` : ''}
      <g class="draw"><path data-m="bt-line" d="${line}" fill="none" style="stroke:var(--text)" stroke-width="1.5" vector-effect="non-scaling-stroke" stroke-linejoin="round"/></g>
    </svg>
    <div class="xaxis mono"><span>Dec 5</span><span>Dec 7</span><span>Dec 10</span><span>now</span></div>
    <div class="a-key mu"><span><i class="k-th" style="background:${tone}"></i>fires above ${th} %</span>${clear < th ? `<span><i class="k-cl"></i>clears below ${clear} %</span>` : chipV(r, 'clear') != null ? `<span>clears at ${th} % too: the clear level has to sit below the trigger to stop flapping</span>` : ''}</div></div>`;
}
function guardHTML(r){
  if (!r.field) return '';
  const hits = ruleHits(r);
  return `<p class="a-guard${hits.length > 1 ? ' warn' : ''}" id="aguard">${hits.length ? `Fires right now on ${hits.length === 1 ? `<b class="mono">${esc(hits[0])}</b>` : `<b>${hits.length} hosts</b> (${hits.map(h => `<span class="mono">${esc(h)}</span>`).join(', ')})`}.` : 'Nothing in scope is over the line right now.'}</p>`;
}
function kickHTML(r){
  const st = ruleState(r);
  if (st === 'firing') return `<span class="sevline ${r.urg === 'wake' ? 'crit' : r.urg === 'today' ? 'warn' : 'ack'}">${ruleIcon(r, st)}${esc(lastText(r, st))}</span>`;
  if (st === 'muted') return `<span class="sevline ack">${ruleIcon(r, st)}Muted until ${clockLbl(r.mute)}</span><span>${mleftHTML(r)} · still evaluating; one notification if it is firing when the mute ends</span>`;
  if (st === 'off') return '<span class="u-okline">Off</span><span>not evaluated</span>';
  if (st === 'pending') return `<span class="sevline warn">${ruleIcon(r, st)}Flapping</span><span>fired ${r.fires.length} times this week; try a longer quiet period</span>`;
  return `<span class="u-okline">Quiet</span><span>last fired ${esc(r.last.toLowerCase())}</span>`;
}
function destHTML(r){
  if (r.urg === 'log') return `<div class="a-dest"><span>Timeline only</span><span class="mu">Shows on the dashboard and in the host’s timeline. Never pushes.</span></div>`;
  const u = URG[r.urg];
  return `<div class="a-dest"><span>${u.dest.replace(' · ', ' · <span class="mono">') + '</span>'} <span class="mu">· ${u.pri}</span></span><span class="mu">${r.urg === 'wake' ? (AL.quiet ? 'Breaks quiet hours: this is the one that may wake you.' : 'Pushes the moment it fires, day or night.') : (AL.quiet ? 'Held for the 08:00 summary between 23:00 and 07:00.' : 'Pushes the moment it fires.')}</span></div>
    <div class="a-opts"><span>Remind every <span class="ach">4 h</span> while firing</span><span>Tell me when it clears</span></div>`;
}
/* Runbooks are plain text, escaped once here; `backticks` mark commands (machine values, so mono) (B3). */
const todoHTML = t => t?.trim() ? esc(t).replace(/`([^`]+)`/g, '<span class="mono">$1</span>') : '<span class="mu">No runbook yet. Edit the rule to add a first step.</span>';
const amenuItems = r => `${[['60', 'For 1 hour', appNow() + 3600000], ['240', 'For 4 hours', appNow() + 4 * 3600000], ['tomorrow', `Until ${clockLbl(next08())}`]].map(([k, t, end]) => `<button class="btn" role="menuitem" data-act="amute" data-arg="${k}">${t}${end ? `<span class="mono">${hm(end)}</span>` : ''}</button>`).join('')}${r.mute ? '<button class="btn" role="menuitem" data-act="amute" data-arg="off">Unmute now</button>' : ''}<p>Still firing when the mute ends? You get one notification then.</p>`;
function aDetHTML(r){
  if (!r) return `<div class="empty-page"><div class="empty-card"><h2>No rules here</h2><p>Try another filter.</p></div></div>`;
  return `<button class="u-close btn" data-act="uclose" aria-label="Close detail">${I.x}</button><div class="udet-in adet">
    <div class="u-kick" id="akick">${kickHTML(r)}</div>
    <h2>${esc(r.name)}</h2>
    <div class="u-acts"><span class="amute-wrap"><button class="ghost btn" data-act="amenu" aria-expanded="${AL.menu}" ${r.on ? '' : 'disabled'}>${r.mute ? 'Muted' : 'Mute'}${I.chev}</button>
      <div class="amenu" role="menu" ${AL.menu ? '' : 'hidden'}>${amenuItems(r)}</div></span>
      <button class="ghost btn" data-act="aedit" data-arg="${esc(r.id)}">Edit</button>
      <button class="ghost btn" data-act="adup" data-arg="${esc(r.id)}">Duplicate</button><span class="sp"></span><button class="a-sw btn" data-act="atoggle" data-arg="${esc(r.id)}" role="switch" aria-checked="${r.on}" aria-label="${r.on ? 'Turn off' : 'Turn on'} this rule"><i></i></button></div>
    <div class="a-sent-ed" id="asent">${r.sent.map((t, i) => (i && !/^[.,\n]$/.test(t) && r.sent[i - 1] !== '\n' ? ' ' : '') + chipHTML(t)).join('')}</div>
    <p class="a-err" id="aerr" hidden></p>
    ${guardHTML(r)}
    ${btHTML(r)}
    <div class="u-sec"><h3>Who hears about it</h3>
      <div class="seg a-urg" role="group" aria-label="Urgency">${URG_ORDER.map(u => `<button class="btn" data-act="aurg" data-arg="${u}" aria-pressed="${r.urg === u}">${URG[u].name}</button>`).join('')}</div>
      <div id="adest">${destHTML(r)}</div></div>
    <div class="u-sec"><h3>What to do when it fires <span class="mu">sent with the alert</span></h3><div class="a-todo">${todoHTML(r.todo)}</div></div>
    ${histHTML(r)}
  </div>`;
}
const allOf = (n, w) => n === 0 ? `no ${w}s yet` : n === 1 ? `the only ${w}` : `all ${fmtN(n)} ${w}s`;
function aMaintHTML(){
  return `<div class="a-page"><div class="a-pagehead"><div><h2>Maintenance</h2><p class="mu">Alerts keep evaluating while a window is on; only notifications wait. If a rule is still firing when the window ends, you get one notification.</p></div><button class="ghost btn" data-act="newwin">${I.plus}New window</button></div>
    ${MAINT_WINS.map(w => `<div class="a-mrow"><div><b>${esc(w.name)}</b><span class="mu">${esc(w.when)}</span></div><div><span>Affects ${esc(w.rules === '*' ? allOf(RULES.length, 'rule') : w.rules)}</span><span class="mu">on ${esc(w.hosts === '*' ? allOf(HOSTS.length, 'host') : w.hosts)}</span></div><div><span class="mu">Next</span><span class="mono">${esc(w.next)}</span></div></div>`).join('')}
    <h3 class="a-sub">Muted now</h3>
    ${RULES.filter(r => r.mute).map(r => `<div class="a-mrow"><div><b>${esc(r.name)}</b><span class="mu">until ${clockLbl(r.mute)} · ${mleftHTML(r)}</span></div><div><span class="mu">One-off mute from the rule</span></div><div><button class="ghost btn" data-act="aunmute" data-arg="${esc(r.id)}">Unmute</button></div></div>`).join('') || '<p class="mu a-none">Nothing is muted.</p>'}${aSavedHTML()}</div>`;
}
/* Send test goes the way an alert would: a short wait for the provider, then its answer with the time, kept in the
   channel's history (newest first, saved). A target the provider would refuse fails with its reason, checked per
   provider; losing the connection before the answer fails too. Offline, the button is disabled like every write. */
const msgId = () => (Math.random() * 0xffffff | 0).toString(16).padStart(6, '0');   // not rid(): that draws from the seeded Logs stream
const CH_TEST = {
  ntfy: [t => /^[\w-]{1,64}$/.test(t), 250, 700, () => `ntfy.sh answered 200 · message ${msgId()}`, 'ntfy.sh answered 400: a topic is letters, digits, - and _, up to 64'],
  Pushover: [t => /^[A-Za-z0-9]{30}$/.test(t), 400, 900, () => 'Pushover answered 200 · delivered to 1 device', 'Pushover answered 400: a user key is 30 letters and digits'],
  Telegram: [t => /^(-?\d{5,}|@\w{5,})$/.test(t), 300, 800, () => `Bot API ok · message ${parseInt(msgId(), 16) % 90000 + 10000}`, 'Bot API answered 400: chat not found. Use the numeric chat id or @channel'],
  'Discord webhook': [t => /^https:\/\/(?:ptb\.|canary\.)?discord(?:app)?\.com\/api\/webhooks\/\d+\/[\w-]+$/.test(t), 300, 800, () => 'Discord answered 204 · posted to the channel', 'Not a Discord webhook URL. Copy it from Server settings → Integrations → Webhooks'],
  Gotify: [t => /^https?:\/\/\S+[?&]token=[\w.-]+$/.test(t), 200, 600, () => `Gotify answered 200 · message ${parseInt(msgId(), 16) % 9000 + 1000}`, 'Gotify answered 401: add the app token, as https://…/message?token=…'],
  Email: [t => /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(t), 900, 1800, () => `SMTP 250 · queued as ${msgId().toUpperCase()}`, 'SMTP 553: recipient address rejected'],
};
const chanParts = c => { const [type, ...rest] = c.name.split(' · '); return {type, target: rest.join(' · ').trim()}; };
const chanBtnHTML = c => `<button class="ghost btn a-test" data-act="atest" data-arg="${esc(c.id)}"${AL.send[c.id] ? ' data-busy aria-busy="true"' : ''}>${AL.send[c.id] ? 'Sending…' : 'Send test'}</button>`;
function chanResHTML(c){
  if (AL.send[c.id]) return `<span class="mu">Sending to ${esc(chanParts(c).type)}…</span>`;
  const h = c.hist?.[0];
  if (!h) return '<span class="mu">No test sent yet</span>';
  return `<span class="a-r1${h.ok ? '' : ' bad'}">${h.ok ? ICON.ok : ICON.crit}<b>${h.ok ? 'Delivered' : 'Failed'}</b><span class="mono">${esc(h.at)}</span></span><span class="mu" title="${esc(h.text)}">${esc(h.text)}</span>`;
}
const chanHistHTML = c => c.hist?.length > 1 ? `<ul class="a-chl">${c.hist.slice(1, 4).map(h => `<li><span class="mono">${esc(h.at)}</span><span>${h.ok ? 'Delivered' : 'Failed'} · ${esc(h.text)}</span></li>`).join('')}</ul>` : '';
/* The button stays the same element (focus holds); only its words, the result and the history list change. */
function paintChan(id){
  const c = CHANNELS.find(x => x.id === id), row = document.querySelector(`.a-chan[data-ch="${CSS.escape(id)}"]`); if (!c || !row) return;
  const b = row.querySelector('.a-test'); b.textContent = AL.send[id] ? 'Sending…' : 'Send test'; b.toggleAttribute('data-busy', !!AL.send[id]); AL.send[id] ? b.setAttribute('aria-busy', 'true') : b.removeAttribute('aria-busy');
  row.querySelector('.a-res').innerHTML = chanResHTML(c);
  row.querySelector('.a-chl')?.remove(); row.insertAdjacentHTML('beforeend', chanHistHTML(c));
}
function sendTest(id){
  const c = CHANNELS.find(x => x.id === id); if (!c || AL.send[id]) return;
  const {type, target} = chanParts(c), [valid, lo, hi, yes, no] = CH_TEST[type] || [() => true, 300, 800, () => 'answered 200', ''];
  const tok = AL.send[id] = {}; paintChan(id);
  setTimeout(() => {
    if (AL.send[id] !== tok) return;   // Reset to demo while sending: the answer belongs to a set that is gone
    delete AL.send[id];
    const ch = CHANNELS.find(x => x.id === id); if (!ch) return;
    const lost = readOnly(), ok = !lost && valid(target);
    (ch.hist ||= []).unshift({at: hms(appNow()), ok, text: lost ? 'Lost the connection to hostwatch before the provider answered' : ok ? yes() : no});
    if (ch.hist.length > 10) ch.hist.length = 10;
    saveAlerts(); paintChan(id);
  }, lo + Math.random() * (hi - lo));
}
function aChanHTML(){
  return `<div class="a-page"><div class="a-pagehead"><div><h2>Channels</h2><p class="mu">Where alerts go. Each urgency has a default channel; a rule that would notify no one cannot be saved.</p></div><button class="ghost btn" data-act="newchan">${I.plus}Add channel</button></div>
    ${CHANNELS.map(c => `<div class="a-mrow a-chan" data-ch="${esc(c.id)}"><div><b>${esc(c.name)}</b><span class="mu">${esc(c.desc)}</span></div><div class="a-res">${chanResHTML(c)}</div><div>${chanBtnHTML(c)}</div>${chanHistHTML(c)}</div>`).join('')}
    <h3 class="a-sub">hostwatch itself</h3>
    <div class="a-mrow"><div><b>Heartbeat to healthchecks.io</b><span class="mu">Every 5 min. If it stops, healthchecks.io emails you, so a dead hostwatch is never silent.</span></div><div><span class="mu">Last ping</span><span class="mono">14:09:00</span></div><div></div></div>${aSavedHTML()}</div>`;
}
function renderAlerts(){
  const counts = {all: RULES.length, firing: 0, muted: 0, off: 0};
  RULES.forEach(r => { const st = ruleState(r); if (st === 'firing') counts.firing++; if (st === 'muted') counts.muted++; if (st === 'off') counts.off++; });
  const pass = r => AL.filter === 'all' || ruleState(r) === AL.filter;
  const list = RULES.filter(pass);
  if (!list.find(r => r.id === AL.rule)) AL.rule = list[0]?.id || null;
  const r = rById(AL.rule);
  if (AL.tab !== 'rules') return `<div class="upage apage">${aStatHTML()}${AL.tab === 'maintenance' ? aMaintHTML() : aChanHTML()}</div>`;
  const groups = URG_ORDER.map(u => {
    const rs = list.filter(x => x.urg === u).slice().sort((a, b) => AL_RANK[ruleState(a)] - AL_RANK[ruleState(b)]);
    if (!rs.length) return '';
    return `<div class="agrp" data-u="${u}"><b>${URG[u].name}</b><span>${routeLine(u)}</span></div>` + rs.map(x => aRowHTML(x) + (x.id === 'host-offline' && ruleState(x) === 'firing' ? `<div class="asupp"><span>↳ 3 alerts on <span class="mono">edge-sg-02</span> held back while it is down</span><button class="btn" data-act="asupp">Show</button></div><div class="asupp-list" hidden><span class="mono">edge-sg-02</span> · Uptime check failing · Disk almost full: no data · CPU busy: no data</div>` : '')).join('');
  }).join('');
  const off = PRESETS.filter(p => !rById(p.id));
  if (U.anim && r) openDrawerNextFrame();
  return `<div class="upage apage">${aStatHTML()}
    <div class="usplit" ${U.drawer && r && !U.anim ? 'data-open' : ''}>
      <div class="ulist alist">
        <div class="utools"><div class="chips" id="achips">${[['all', 'All'], ['firing', 'Firing'], ['muted', 'Muted'], ['off', 'Off']].map(([k, t]) => `<button class="chip btn" data-act="afilter" data-arg="${k}" aria-pressed="${AL.filter === k}">${t}<span class="c num">${counts[k]}</span></button>`).join('')}</div></div>
        <div class="ahead"><span>Rule</span><span>Scope</span><span class="a-7h">Last 7 days</span><span>Last fired</span><span></span></div>
        ${groups || '<p class="mu u-none">No rules match.</p>'}
        ${off.length || AL.filter === 'all' ? `<div class="apre"><span class="apre-h">Suggested, off</span>${off.map(p => `<div class="apc"><span><b>${esc(p.name)}</b><span class="mu">${esc(p.sub)}</span></span><button class="ghost btn" data-act="apreset" data-arg="${esc(p.id)}">Turn on</button></div>`).join('')}<div class="apc soon"><span><b>From a log line</b><span class="mu">Pick or paste a line; it becomes a rule</span></span><button class="ghost btn" data-act="alogpick">Pick a line</button></div></div>` : ''}
        ${aSavedHTML()}
      </div>
      <div class="udet" role="region" aria-label="Rule detail">${aDetHTML(r)}</div>
    </div></div>`;
}
/* Chip values are plain numbers in a range (C9): "9O", "1e2" or "90%" are refused instead of half-read, and each kind
   of value has a ceiling. "For" matches the rule editor (0–120 min). */
const CHIP_LIM = {th: [1, 100], clear: [0, 100], floor: [0, 100], for: [0, 120], within: [1, 168], days: [1, 90], up: [1, 1440], win: [1, 1440], quiet: [1, 1440], runs: [1, 50, 1], fails: [1, 50, 1], passes: [1, 50, 1], n: [1, 50, 1]};
const chipNum = raw => /^\d+(?:[.,]\d+)?$/.test(String(raw).trim()) ? parseFloat(String(raw).trim().replace(',', '.')) : NaN;
function chipErr(t, raw){
  const [lo, hi, whole] = CHIP_LIM[t.k] || [0, 1e6], n = chipNum(raw);
  return Number.isFinite(n) && n >= lo && n <= hi && (!whole || Number.isInteger(n)) ? '' : `Enter ${whole ? 'a whole number' : 'a number'} from ${lo} to ${hi} ${unitOf(t, 2)}.`;
}
/* Typing into a chip validates range (AR7), replays the backtest and updates the row, guard and status line in place. */
document.addEventListener('input', e => {
  const inp = e.target.closest('input[data-chip]'); if (!inp || S.route !== 'alerts') return;
  const r = rById(AL.rule); if (!r) return;
  inp.size = Math.max(1, inp.value.length);
  const lbl = inp.closest('.ach'), err = document.getElementById('aerr');
  const t = r.sent.find(x => typeof x === 'object' && x.k === inp.dataset.chip), n = chipNum(inp.value);
  const bad = !t || chipErr(t, inp.value) !== '';
  if (lbl) lbl.classList.toggle('bad', bad);
  inp.setAttribute('aria-invalid', String(bad));
  // The message speaks for the first chip that is still wrong, not only the one just typed in (C22)
  const msgs = [...document.querySelectorAll('#asent input[data-chip]')].map(i => { const c = r.sent.find(x => typeof x === 'object' && x.k === i.dataset.chip); return c ? chipErr(c, i.value) : ''; }).filter(Boolean);
  if (err){ err.hidden = !msgs.length; err.textContent = msgs[0] || ''; }
  if (bad) return;
  t.v = n; saveAlerts();
  if (lbl && t.u.includes('|')) lbl.querySelector('span').textContent = unitOf(t);
  const sw = (id, html) => { const el = document.getElementById(id); if (el) el.outerHTML = html; };
  sw('abt', btHTML(r)); sw('aguard', guardHTML(r)); sw('astat', aStatHTML()); syncQuietWidth();
  document.getElementById('akick').innerHTML = kickHTML(r);
  const row = document.querySelector(`.arow[data-arg="${r.id}"]`); if (row) row.outerHTML = aRowHTML(r);
});
/* A rule changed under the page (switch, a mute ending): rewrite its row, the status line, the filter counts and its
   detail in place, never render(): hover, focus and a caret in a chip stay where they are (AR15, C21). */
function paintRule(r){
  const id = r.id, st = ruleState(r);
  document.querySelectorAll(`.a-sw[data-arg="${id}"]`).forEach(b => { b.setAttribute('aria-checked', String(r.on)); b.setAttribute('aria-label', `${r.on ? 'Turn off' : 'Turn on'} ${b.closest('.arow') ? r.name : 'this rule'}`); });
  const row = document.querySelector(`.arow[data-arg="${id}"]`);
  if (row){
    row.classList.toggle('off', st === 'off');
    row.querySelector('.a-name').innerHTML = aNameHTML(r, st);   // icon, name and the Flapping badge together; the row itself stays, so :hover holds (C21)
    const lt = row.querySelector('.a-last'); if (lt){ lt.textContent = lastText(r, st); lt.classList.toggle('hot', st === 'firing'); }
    const s7 = row.querySelector('.a7'); if (s7) s7.classList.toggle('q', st === 'muted' || st === 'off');
  }
  const stat = document.getElementById('astat'); if (stat){ stat.outerHTML = aStatHTML(); syncQuietWidth(); }
  const chips = document.getElementById('achips');
  if (chips){
    const counts = {all: RULES.length, firing: 0, muted: 0, off: 0};
    RULES.forEach(x => { const sx = ruleState(x); if (sx === 'firing') counts.firing++; if (sx === 'muted') counts.muted++; if (sx === 'off') counts.off++; });
    chips.querySelectorAll('.chip').forEach(b => { const c = b.querySelector('.c'); if (c) c.textContent = counts[b.dataset.arg]; });
  }
  if (AL.rule === id){
    const k = document.getElementById('akick'); if (k) k.innerHTML = kickHTML(r);
    const mb = document.querySelector('[data-act=amenu]'); if (mb){ mb.disabled = !r.on; mb.innerHTML = (r.mute ? 'Muted' : 'Mute') + I.chev; }
    const mm = document.querySelector('.amenu'); if (mm) mm.innerHTML = amenuItems(r);
    const h = document.getElementById('ahist'); if (h) h.outerHTML = histHTML(r);
  }
}
/* Once a second: end the mutes that are due, then move the "N min left" labels on. The alert engine keeps time on the
   server, so while the connection is down nothing ends here; on reconnect the due mutes end with their own end time. */
function muteTick(){
  if (LIVE.state !== 'live') return;
  const due = RULES.filter(r => r.mute != null && r.mute <= appNow());
  if (due.length){
    due.forEach(r => endMute(r));
    saveAlerts();
    if (S.route === 'alerts'){ if (AL.tab === 'rules' || modalOpen() || document.activeElement?.matches('input,textarea')) due.forEach(paintRule); else render(); }
  }
  document.querySelectorAll('[data-mleft]').forEach(el => { const r = rById(el.dataset.mleft); if (r?.mute != null){ const t = muteLeft(r); if (el.textContent !== t) el.textContent = t; } });
}
setInterval(muteTick, 1000);
function aMenu(open){
  AL.menu = open;
  const m = document.querySelector('.amenu'), b = document.querySelector('[data-act=amenu]'); if (!m) return;
  b?.setAttribute('aria-expanded', String(open));
  if (open){
    const r = rById(AL.rule); if (r) m.innerHTML = amenuItems(r);   // the end times next to each choice are from now
    m.hidden = false;
    if (lastInput !== 'key' && !reduced() && !ROOT.classList.contains('still')) m.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
    if (lastInput === 'key') m.querySelector('[role=menuitem]')?.focus();
  } else {
    m.hidden = true;
    if (m.contains(document.activeElement)) b?.focus();
  }
}
document.addEventListener('click', e => { if (AL.menu && !e.target.closest('.amute-wrap')) aMenu(false); }, true);

