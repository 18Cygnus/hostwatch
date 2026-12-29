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
const BT = {};
const chipV = (rule, k) => rule.sent.find(t => typeof t === 'object' && t.k === k)?.v;
const RULES = [];
const PRESETS = [
  {id: 'ram', name: 'RAM running out', urg: 'today', sub: 'Available under 10% · Tell me today', sent: ['Available memory under', {k: 'th', v: 10, u: '%'}, 'for', {k: 'for', v: 5, u: 'min'}], todo: 'Find the biggest process with `ps aux --sort=-rss | head`. Page cache does not count: this rule watches available memory.'},
  {id: 'hot', name: 'Too hot', urg: 'log', sub: 'Above the sensor’s own limit · Just log it', sent: ['Above the sensor’s own limit for', {k: 'for', v: 5, u: 'min'}], todo: 'Check fans and airflow. Sustained heat shortens drive life.'},
];
const AL = {rule: 'disk-full', filter: 'all', tab: 'rules', menu: false, quiet: false, send: {}, note: {}, busy: new Map(), draft: null, fresh: undefined};   // send: channel ids with a test on its way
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
  return (r.mute || r.muted) && st !== 'off' ? 'muted' : st;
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
const mleftHTML = r => html`<span class="a-left" data-mleft="${r.id}">${muteLeft(r)}</span>`;
/* What happened to a rule in this browser, newest first: mutes, unmutes, the notification a mute end sent, on/off. */
function ruleLog(r, text, t = appNow()){ (r.hist ||= []).unshift({at: hm(t), text}); if (r.hist.length > 12) r.hist.length = 12; }
const histHTML = r => r.hist?.length ? html`<div class="u-sec" id="ahist"><h3>History</h3><ul class="a-hl">${r.hist.slice(0, 8).map(h => html`<li><span class="mono">${h.at}</span><span>${h.text}</span></li>`)}</ul></div>` : html`<div id="ahist" hidden></div>`;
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
const sentText = r => r.sent.filter(t => t !== '.').map(t => t === '\n' ? '·' : typeof t === 'string' ? t : t.t ? t.t : `${t.v}${t.u === '%' ? '' : ' '}${unitOf(t)}`).join(' ').replace(' ,', ',').replace('· Clears', '· clears').replace('· At least', '· at least');
function ruleIcon(r, st){
  if (r.sick && st !== 'firing') return r.sick === 'Broken' ? ICON.warn : html`<span class="si a-mute" role="img" aria-label="${r.sick}">${I.pulse}</span>`;
  if (st === 'firing') return URG[r.urg].icon ? ICON[URG[r.urg].icon] : html`<span class="si a-fire" role="img" aria-label="Firing"></span>`;
  if (st === 'pending') return html`<span class="si a-pend" role="img" aria-label="${r.badge || 'Pending'}"></span>`;
  if (st === 'muted') return html`<span class="si a-mute" role="img" aria-label="Muted">${I.belloff}</span>`;
  return html`<span class="si" aria-hidden="true"></span>`;
}
function lastText(r, st){
  if (r.sick && st !== 'firing') return r.sick;
  if (st === 'off') return 'Off';
  if (st === 'pending' && !r.badge) return 'Pending';
  if (st === 'muted') return r.muted ? `${r.muted.main.window ? 'Maintenance' : 'Muted'} ${untilWords(r.muted.until)}` : `Muted until ${clockLbl(r.mute)}`;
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
const strip7 = (r, st, big = '') => { const f = fireSlots(r); return html`<span class="a7${big}${st === 'muted' || st === 'off' ? ' q' : ''}" role="img" aria-label="${DEMO ? `Fired ${f.length} ${f.length === 1 ? 'time' : 'times'}` : f.length ? 'Fired' : 'Not fired'} in the last 7 days">${[...new Set(f)].map(i => html`<i style="left:${(i * 100 / 28).toFixed(1)}%"></i>`)}</span>`; };
const AL_RANK = {firing: 0, pending: 1, muted: 2, ok: 3, off: 4};
const MAINT_WINS = [];
const CHANNELS = [];
/* The name truncates before the badge, Last fired or the switch give way; the full name is in the tooltip (C6). */
const aNameHTML = (r, st) => html`${ruleIcon(r, st)}<span><b><button class="a-nm" style="letter-spacing:inherit" id="an-${r.id}" data-arg="${r.id}" title="${r.name}" aria-describedby="al-${r.id}" ${r.id === AL.rule ? html`aria-current="true"` : ''}>${r.name}</button>${r.badge && st !== 'off' ? html`<span class="a-badge">${r.badge}</span>` : ''}</b><span class="a-sent" title="${[r.noChannel, sentText(r)].filter(Boolean).join(' · ')}">${r.noChannel ? html`<span class="warn-ink">${r.noChannel}</span> · ` : ''}${sentText(r)}</span></span>`;
function aRowHTML(r){
  const st = ruleState(r);
  return html`<div class="arow${st === 'off' ? ' off' : ''}" data-act="arule" data-arg="${r.id}" ${r.id === AL.rule ? html`aria-current="true"` : ''}>
    <span class="a-name">${aNameHTML(r, st)}</span>
    <span class="a-scope" title="${r.scope}">${r.scope}</span><span class="a-7c">${strip7(r, st)}</span>
    <span class="a-last${st === 'firing' ? ' hot' : ''}" id="al-${r.id}">${lastText(r, st)}</span>
    <button class="a-sw btn" data-act="atoggle" data-arg="${r.id}" role="switch" aria-checked="${r.on}" aria-label="${r.on ? 'Turn off' : 'Turn on'} ${r.name}"><i></i></button></div>`;
}
function routeLine(u){
  if (!DEMO) return hubRouteLine(u);
  if (u === 'wake') return `${URG.wake.dest} · ${URG.wake.pri} · ${AL.quiet ? 'breaks quiet hours' : 'pushes day or night'}`;
  if (u === 'today') return `${URG.today.dest} · ${AL.quiet ? 'held for the 08:00 summary during quiet hours' : 'pushes right away'}`;
  return 'Timeline and dashboard only · never pushes';
}
/* One <i> per letter so the word can roll in as a wave; the gaps shrink so the tail catches up with the head */
const Q_GAPS = [0, 16, 13, 11, 9, 8, 7, 6, 5, 5, 4];
function qChars(word){ let d = 0; return [...word].map((c, i) => html`<i style="--d:${d += Q_GAPS[Math.min(i, Q_GAPS.length - 1)]}ms">${c}</i>`); }
const quietSwitchHTML = hours => html`<button class="as-q btn" data-act="aquiet" aria-pressed="${AL.quiet}" title="${AL.quiet ? 'Turn quiet hours off' : 'Turn quiet hours on'}"><span class="a-sw sm" aria-hidden="true"><i></i></span>Quiet hours<span class="q-t"><span class="q-on">${qChars(hours)}</span><span class="q-off">${qChars('off')}</span></span></button>`;
function aStatHTML(){
  const live = RULES.filter(r => ruleState(r) === 'firing'), muted = RULES.filter(r => ruleState(r) === 'muted');
  const pushes = live.filter(r => r.urg !== 'log').length, allOff = RULES.length > 0 && RULES.every(r => !r.on);
  const troubles = [[r => r.on && r.noChannel, 'with no working channel'], [r => r.sick === 'Broken', 'broken']].map(([is, say]) => [RULES.filter(is).length, say]).filter(([n]) => n);
  // "Nothing firing" in green would be a false all-clear when nothing is being evaluated (C19)
  return html`<div class="astat" id="astat">
    <span class="as-i">${live.length ? ICON.crit : allOff ? ICON.warn : html`<span class="si a-okdot"></span>`}<b>${live.length ? `${live.length} firing` : allOff ? `All ${RULES.length} rules off` : 'Nothing firing'}</b>${allOff ? html`<span class="mu">· nothing is watched</span>` : ''}${live.length && pushes < live.length ? html`<span class="mu">· ${live.length - pushes} log only</span>` : ''}</span>
    ${troubles.map(([n, say]) => html`<span class="as-i">${ICON.warn}${n} ${n === 1 ? 'rule' : 'rules'} ${say}</span>`)}
    ${!DEMO && STORE.state.screen?.error ? html`<span class="as-i">${ICON.warn}Not up to date. Trying again.</span>` : ''}
    ${DEMO ? muted.length ? html`<span class="as-i"><span class="si a-mute">${I.belloff}</span>${muted.length} muted${muted.length === 1 ? ` until ${clockLbl(muted[0].mute)}` : ''}</span>` : '' : hubMutedCountHTML()}
    ${PENDING.has('quiet') ? '' : DEMO ? quietSwitchHTML('23:00–07:00') : hubQuietHTML()}
    ${PENDING.has('heartbeat') ? '' : DEMO ? html`<span class="as-hb mu" title="hostwatch pings healthchecks.io every 5 min. If the pings stop, healthchecks.io emails you: that is how you hear about hostwatch itself going down.">Heartbeat to healthchecks.io · <span class="mono">14:09</span></span>` : hubHeartbeatLineHTML()}
  </div>`;
}
const CHIP_SAY = {threshold: 'Trigger level, percent', clear_threshold: 'Clear level, percent', th: 'Trigger level, percent', clear: 'Clear level, percent', for: 'How long, minutes', consecutive_failures: 'Failed checks in a row', recover_passes: 'Passes to recover', fills_within_hours: 'Full within, hours', only_above_pct: 'Only above, percent', days_below: 'Days left on the certificate', uptime_below_minutes: 'Uptime under, minutes'};
function chipHTML(t){
  if (t === '\n') return html`<br>`;
  if (typeof t === 'string') return html`<span class="s-w">${t}</span>`;
  if (t.t) return html`<span class="ach${t.m ? ' mono' : ''}">${t.t}</span>`;
  return html`<label class="ach ed"><input data-chip="${t.k}" id="chip-${t.k}" type="text" inputmode="decimal" value="${t.v}" size="${String(t.v).length}" aria-label="${CHIP_SAY[t.k] ?? unitOf(t, 2)}" spellcheck="false" autocomplete="off"${readOnly() || !CAN_WRITE ? ' readonly' : ''}><span>${unitOf(t)}</span></label>`;
}
function sentHTML(sent){
  const end = /^[.,]$/, last = t => typeof t === 'string' && !/^[.,\n]$/.test(t) ? t.split(' ').at(-1) : '';
  return sent.map((t, i) => {
    if (typeof t !== 'string'){
      const lead = last(sent[i - 1]);
      return html` <span class="a-unit">${lead ? html`<span class="s-w">${lead} </span>` : ''}${chipHTML(t)}${end.test(sent[i + 1]) ? chipHTML(sent[i + 1]) : ''}</span>`;
    }
    const rest = typeof sent[i + 1] === 'object' && last(t) ? t.slice(0, -last(t).length).trimEnd() : t;
    return end.test(t) || !rest ? '' : [i && t !== '\n' && sent[i - 1] !== '\n' ? ' ' : '', chipHTML(rest)];
  });
}
function btHTML(r){
  if (r.logq){
    const ls = logHits(r.logq), n = lineCount(ls);
    return html`<div class="a-card a-hist" id="abt"><div class="a-ch"><b>${n ? `Matched ${n} ${n === 1 ? 'line' : 'lines'} in the last hour` : 'No line matched in the last hour'}</b><span class="mu">Replayed on Logs</span></div>${ls.slice(0, 3).map(l => html`<div class="a-ll"><span class="mono">${lineTime(l.t).replace(/\.\d+$/, '')}</span><span class="mono">${l.host}</span><span class="mono">${plain(l.msg)}</span></div>`)}</div>`;
  }
  if (!r.bt) return html`<div class="a-card a-hist" id="abt"><div class="a-ch"><b>${r.fires.length ? `Fired ${r.fires.length} ${r.fires.length === 1 ? 'time' : 'times'} in the last 7 days` : 'Has not fired in the last 7 days'}</b><span class="mu">${r.safety && !r.fires.length ? 'Quiet is what a safety rule should be' : 'Event rule · no metric to replay'}</span></div>${strip7(r, ruleState(r), ' big')}<div class="xaxis mono"><span>Dec 5</span><span>Dec 7</span><span>Dec 10</span><span>now</span></div></div>`;
  const scopedHosts = HOSTS.filter(h => inScope(h) && inRuleScope(r.scope, h) && h[r.field] != null);
  if (!scopedHosts.length) return html`<div class="a-card bt" id="abt"><div class="a-ch"><b>No metric history in ${scopeName(S.scope)}</b><span class="mu">0 reporting hosts</span></div><p class="mu" style="margin-top:6px;font-size:12.5px">Switch scope or wait for a host to report ${r.field} metrics to preview a 7-day backtest.</p></div>`;
  const topHost = scopedHosts.slice().sort((a, b) => (b[r.field] || 0) - (a[r.field] || 0))[0];
  const {v, th, clear, runs} = backtest(r), W = 400, H = 120, lo = r.bt === 'disk' ? 50 : 0;
  const y = p => (H - (p - lo) / (100 - lo) * H).toFixed(1), x = i => (i / (v.length - 1) * W).toFixed(1);
  const line = v.reduce((d, p, i) => Number.isFinite(p) ? d + (i && Number.isFinite(v[i - 1]) ? 'L' : 'M') + x(i) + ',' + y(p) : d, '');   // a gap, never NaN (A21)
  const tone = r.urg === 'wake' ? 'var(--crit)' : r.urg === 'today' ? 'var(--warn)' : 'var(--text)';
  const n = runs.length, now = ruleHits(r).length > 0;
  return html`<div class="a-card bt" id="abt"><div class="a-ch"><b>Would have fired ${n} ${n === 1 ? 'time' : 'times'} in the last 7 days</b><span class="mu">${now ? 'firing now' : 'quiet now'}</span></div>
    <div class="a-lg mu">${r.field === 'disk' ? 'Disk used' : r.field === 'mem' ? 'Memory used' : 'CPU'} on <span class="mono">${topHost.id}</span>, the host closest to the line</div>
    <svg viewBox="0 0 ${W} ${H}" width="100%" height="${H}" preserveAspectRatio="none" aria-label="Backtest over the last 7 days">
      ${runs.map(q => html`<rect data-m-fade x="${x(q[0])}" y="0" width="${(q[1] - q[0]) / (v.length - 1) * W}" height="${H}" style="fill:${tone};opacity:${q[2] ? .16 : .1}"/>`)}
      <line data-m-fade x1="0" x2="${W}" y1="${y(th)}" y2="${y(th)}" style="stroke:${tone}" vector-effect="non-scaling-stroke"/>
      ${clear < th ? html`<line data-m-fade x1="0" x2="${W}" y1="${y(clear)}" y2="${y(clear)}" style="stroke:var(--faint)" stroke-dasharray="4 3" vector-effect="non-scaling-stroke"/>` : ''}
      <g class="draw"><path data-m="bt-line" d="${line}" fill="none" style="stroke:var(--text)" stroke-width="1.5" vector-effect="non-scaling-stroke" stroke-linejoin="round"/></g>
    </svg>
    <div class="xaxis mono"><span>Dec 5</span><span>Dec 7</span><span>Dec 10</span><span>now</span></div>
    <div class="a-key mu"><span><i class="k-th" style="background:${tone}"></i>fires above ${th}%</span>${clear < th ? html`<span><i class="k-cl"></i>clears below ${clear}%</span>` : chipV(r, 'clear') != null ? html`<span>clears at ${th}% too: the clear level has to sit below the trigger to stop flapping</span>` : ''}</div></div>`;
}
function guardHTML(r){
  if (!r.field) return '';
  const hits = ruleHits(r);
  return html`<p class="a-guard${hits.length > 1 ? ' warn' : ''}" id="aguard">${hits.length ? html`Fires right now on ${hits.length === 1 ? html`<b class="mono">${hits[0]}</b>` : html`<b>${hits.length} hosts</b> (${joinHTML(hits.map(h => html`<span class="mono">${h}</span>`), ', ')})`}.` : 'Nothing in scope is over the line right now.'}</p>`;
}
function kickHTML(r){
  const st = ruleState(r);
  if (st === 'firing') return html`<span class="sevline ${r.urg === 'wake' ? 'crit' : r.urg === 'today' ? 'warn' : 'ack'}">${ruleIcon(r, st)}${lastText(r, st)}</span>`;
  if (st === 'muted') return html`<span class="sevline ack">${ruleIcon(r, st)}Muted until ${clockLbl(r.mute)}</span><span>${mleftHTML(r)} · still evaluating; one notification if it is firing when the mute ends</span>`;
  if (st === 'off') return html`<span class="u-okline">Off</span><span>not evaluated</span>`;
  if (st === 'pending') return html`<span class="sevline warn">${ruleIcon(r, st)}Flapping</span><span>fired ${r.fires.length} times this week; try a longer quiet period</span>`;
  return html`<span class="u-okline">Quiet</span><span>last fired ${r.last.toLowerCase()}</span>`;
}
function destHTML(r){
  if (r.urg === 'log') return html`<div class="a-dest"><span>Timeline only</span><span class="mu">Shows on the dashboard and in the host’s timeline. Never pushes.</span></div>`;
  const u = URG[r.urg];
  return html`<div class="a-dest"><span>${u.dest.split(' · ')[0]} · <span class="mono">${u.dest.split(' · ')[1]}</span> <span class="mu">· ${u.pri}</span></span><span class="mu">${r.urg === 'wake' ? (AL.quiet ? 'Breaks quiet hours: this is the one that may wake you.' : 'Pushes the moment it fires, day or night.') : (AL.quiet ? 'Held for the 08:00 summary between 23:00 and 07:00.' : 'Pushes the moment it fires.')}</span></div>
    <div class="a-opts"><span>Remind every <span class="ach">4 h</span> while firing</span><span>Tell me when it clears</span></div>`;
}
/* Runbooks are plain text, escaped once here; `backticks` mark commands (machine values, so mono) (B3). */
const todoHTML = t => t?.trim() ? t.split(/`([^`]+)`/).map((x, i) => i % 2 ? html`<code>${x}</code>` : x) : html`<span class="mu">No runbook yet. Edit the rule to add a first step.</span>`;
const amenuItems = r => html`${[['60', 'For 1 hour', appNow() + 3600000], ['240', 'For 4 hours', appNow() + 4 * 3600000], ['tomorrow', `Until ${clockLbl(next08())}`]].map(([k, t, end]) => html`<button class="btn" role="menuitem" data-act="amute" data-arg="${k}">${t}${end ? html`<span class="mono">${hm(end)}</span>` : ''}</button>`)}${r.mute ? html`<button class="btn" role="menuitem" data-act="amute" data-arg="off">Unmute now</button>` : ''}<p>Still firing when the mute ends? You get one notification then.</p>`;
function aDetHTML(r){
  if (!r) return html`<div class="empty-page"><div class="empty-card"><h2>No rules here</h2><p>Try another filter.</p></div></div>`;
  return html`<button class="u-close btn" data-act="uclose" aria-label="Close detail">${I.x}</button><div class="udet-in adet">
    <div class="u-kick" id="akick">${kickHTML(r)}</div>
    <h2>${r.name}</h2>
    <div class="u-acts"><span class="amute-wrap"><button class="ghost btn" data-act="amenu" aria-expanded="${AL.menu}" ${r.on ? '' : 'disabled'}>${r.mute ? 'Muted' : 'Mute'}${I.chev}</button>
      <div class="amenu" role="menu" ${AL.menu ? '' : 'hidden'}>${amenuItems(r)}</div></span>
      <button class="ghost btn" data-act="aedit" data-arg="${r.id}">Edit</button>
      <button class="ghost btn" data-act="adup" data-arg="${r.id}">Duplicate</button><span class="sp"></span><button class="a-sw btn" data-act="atoggle" data-arg="${r.id}" role="switch" aria-checked="${r.on}" aria-label="${r.on ? 'Turn off' : 'Turn on'} this rule"><i></i></button></div>
    <div class="a-sent-ed" id="asent">${sentHTML(r.sent)}</div>
    <p class="a-err" id="aerr" hidden></p>
    ${guardHTML(r)}
    ${btHTML(r)}
    <div class="u-sec"><h3>Who hears about it</h3>
      <div class="seg a-urg" role="group" aria-label="Urgency">${URG_ORDER.map(u => html`<button class="btn" data-act="aurg" data-arg="${u}" aria-pressed="${r.urg === u}">${URG[u].name}</button>`)}</div>
      <div id="adest">${destHTML(r)}</div></div>
    <div class="u-sec"><h3>What to do when it fires <span class="mu">sent with the alert</span></h3><div class="a-todo">${todoHTML(r.todo)}</div></div>
    ${histHTML(r)}
  </div>`;
}
const allOf = (n, w) => n === 0 ? `no ${w}s yet` : n === 1 ? `the only ${w}` : `all ${fmtN(n)} ${w}s`;
function aMaintHTML(){
  return html`<div class="a-page"><div class="a-pagehead"><div><h2>Maintenance</h2><p class="mu">Alerts keep evaluating while a window is on; only notifications wait. If a rule is still firing when the window ends, you get one notification.</p></div><button class="ghost btn" data-act="newwin">${I.plus}New window</button></div>
    ${MAINT_WINS.map(w => html`<div class="a-mrow"><div><b>${w.name}</b><span class="mu">${w.when}</span></div><div><span>Affects ${w.rules === '*' ? allOf(RULES.length, 'rule') : w.rules}</span><span class="mu">on ${w.hosts === '*' ? allOf(HOSTS.length, 'host') : w.hosts}</span></div><div><span class="mu">Next</span><span class="mono">${w.next}</span></div></div>`)}
    <h3 class="a-sub">Muted now</h3>
    ${RULES.some(r => r.mute) ? RULES.filter(r => r.mute).map(r => html`<div class="a-mrow"><div><b>${r.name}</b><span class="mu">until ${clockLbl(r.mute)} · ${mleftHTML(r)}</span></div><div><span class="mu">One-off mute from the rule</span></div><div><button class="ghost btn" data-act="aunmute" data-arg="${r.id}">Unmute</button></div></div>`) : html`<p class="mu a-none">Nothing is muted.</p>`}${aSavedHTML()}</div>`;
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
const chanBtnHTML = c => html`<button class="ghost btn a-test" data-act="atest" data-arg="${c.id}"${AL.send[c.id] ? html` data-busy aria-busy="true"` : ''}>${AL.send[c.id] ? 'Sending…' : 'Send test'}</button>`;
function chanResHTML(c){
  if (AL.send[c.id]) return html`<span class="mu">Sending to ${chanParts(c).type}…</span>`;
  const h = c.hist?.[0];
  if (!h) return html`<span class="mu">No test sent yet</span>`;
  return html`<span class="a-r1${h.ok ? '' : ' bad'}">${h.ok ? ICON.ok : ICON.crit}<b>${h.ok ? 'Delivered' : 'Failed'}</b><span class="mono">${h.at}</span></span><span class="mu" title="${h.text}">${h.text}</span>`;
}
const chanHistHTML = c => c.hist?.length > 1 ? html`<ul class="a-chl">${c.hist.slice(1, 4).map(h => html`<li><span class="mono">${h.at}</span><span>${h.ok ? 'Delivered' : 'Failed'} · ${h.text}</span></li>`)}</ul>` : '';
/* The button stays the same element (focus holds); only its words, the result and the history list change. */
function paintChan(id){
  const c = CHANNELS.find(x => x.id === id), row = document.querySelector(`.a-chan[data-ch="${CSS.escape(id)}"]`); if (!c || !row) return;
  const b = row.querySelector('.a-test'); b.textContent = AL.send[id] ? 'Sending…' : 'Send test'; b.toggleAttribute('data-busy', !!AL.send[id]); AL.send[id] ? b.setAttribute('aria-busy', 'true') : b.removeAttribute('aria-busy');
  setHTML(row.querySelector('.a-res'), chanResHTML(c));
  row.querySelector('.a-chl')?.remove(); addHTML(row, 'beforeend', chanHistHTML(c));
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
  return html`<div class="a-page"><div class="a-pagehead"><div><h2>Channels</h2><p class="mu">Where alerts go. Each urgency has a default channel; a rule that would notify no one cannot be saved.</p></div></div>
    ${CHANNELS.map(c => html`<div class="a-mrow a-chan" data-ch="${c.id}"><div><b>${c.name}</b><span class="mu">${c.desc}</span></div><div class="a-res">${chanResHTML(c)}</div><div>${chanBtnHTML(c)}</div>${chanHistHTML(c)}</div>`)}
    <h3 class="a-sub">hostwatch itself</h3>
    <div class="a-mrow"><div><b>Heartbeat to healthchecks.io</b><span class="mu">Every 5 min. If it stops, healthchecks.io emails you, so a dead hostwatch is never silent.</span></div><div><span class="mu">Last ping</span><span class="mono">14:09:00</span></div><div></div></div>${aSavedHTML()}</div>`;
}
function renderAlerts(){
  if (!DEMO && !HUB_ALERTS) return hubWaitingHTML();
  const counts = {all: RULES.length, firing: 0, muted: 0, off: 0};
  RULES.forEach(r => { const st = ruleState(r); if (st === 'firing') counts.firing++; if (st === 'muted') counts.muted++; if (st === 'off') counts.off++; });
  const pass = r => AL.filter === 'all' || ruleState(r) === AL.filter;
  const list = RULES.filter(pass);
  if (rById(AL.fresh)) AL.fresh = undefined;
  if (!list.find(r => r.id === AL.rule) && AL.rule !== AL.fresh) AL.rule = list[0]?.id || null;
  const r = rById(AL.rule);
  if (AL.tab !== 'rules') return html`<div class="upage apage">${aStatHTML()}${AL.tab === 'maintenance' ? DEMO ? aMaintHTML() : hubMaintHTML() : DEMO ? aChanHTML() : hubChanHTML()}</div>`;
  const groups = URG_ORDER.map(u => {
    const rs = list.filter(x => x.urg === u).slice().sort((a, b) => AL_RANK[ruleState(a)] - AL_RANK[ruleState(b)]);
    if (!rs.length) return '';
    return [html`<div class="agrp" data-u="${u}"><b>${URG[u].name}</b><span>${routeLine(u)}</span></div>`, rs.map(x => [aRowHTML(x), !DEMO ? hubHeldHTML(x) : x.id === 'host-offline' && ruleState(x) === 'firing' ? html`<div data-grow="asupp-demo"><div class="asupp"><span>↳ 3 alerts on <span class="mono">edge-sg-02</span> held back while it is down</span><button class="btn" data-act="asupp" data-arg="demo">Show</button></div><div class="asupp-list" hidden><span class="mono">edge-sg-02</span> · Uptime check failing · Disk almost full: no data · CPU busy: no data</div></div>` : ''])];
  });
  const off = PRESETS.filter(p => !rById(p.id));
  if (U.anim && r) openDrawerNextFrame();
  return html`<div class="upage apage">${aStatHTML()}
    <div class="usplit" ${U.drawer && r && !U.anim ? 'data-open' : ''}>
      <div class="ulist alist">
        <div class="utools"><div class="chips" id="achips">${[['all', 'All'], ['firing', 'Firing'], ...(PENDING.has('mute') ? [] : [['muted', 'Muted']]), ['off', 'Off']].map(([k, t]) => html`<button class="chip btn" data-act="afilter" data-arg="${k}" aria-pressed="${AL.filter === k}">${t}<span class="c num">${counts[k]}</span></button>`)}</div></div>
        <div class="ahead"><span>Rule</span><span>Scope</span><span class="a-7h">Last 7 days</span><span>Last fired</span><span></span></div>
        ${list.length ? groups : html`<p class="mu u-none">${RULES.length ? 'No rules match. Choose All to see every rule.' : CAN_WRITE ? 'No rules yet. New rule watches a disk, a server or a check.' : 'No rules yet. An admin can add one.'}</p>`}
        ${CAN_WRITE && (off.length || AL.filter === 'all' && !PENDING.has('logrule')) ? html`<div class="apre"><span class="apre-h">Suggested, off</span>${off.map(p => html`<div class="apc"><span><b>${p.name}</b><span class="mu">${p.sub}</span></span><button class="ghost btn" data-act="apreset" data-arg="${p.id}">Turn on</button></div>`)}${PENDING.has('logrule') ? '' : html`<div class="apc soon"><span><b>From a log line</b><span class="mu">Pick or paste a line; it becomes a rule</span></span><button class="ghost btn" data-act="alogpick">Pick a line</button></div>`}</div>` : ''}
        ${aSavedHTML()}
      </div>
      <div class="udet" data-rule="${AL.rule}" role="region" aria-label="Rule detail">${DEMO ? aDetHTML(r) : hubDetHTML(r)}</div>
    </div></div>`;
}
/* Chip values are plain numbers in a range (C9): "9O", "1e2" or "90%" are refused instead of half-read, and each kind
   of value has a ceiling. "For" matches the rule editor (0–120 min). */
const CHIP_LIM = {threshold: [1, 100], clear_threshold: [1, 100], consecutive_failures: [1, 10, 1], recover_passes: [1, 10, 1], fills_within_hours: [1, 720, 1], only_above_pct: [1, 99, 1], days_below: [1, 90, 1], uptime_below_minutes: [0.5, 60], th: [1, 100], clear: [0, 100], floor: [0, 100], for: [0, 120], within: [1, 168], days: [1, 90], up: [1, 1440], win: [1, 1440], quiet: [1, 1440], runs: [1, 50, 1], fails: [1, 50, 1], passes: [1, 50, 1], n: [1, 50, 1]};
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
  if (!DEMO) return hubChipInput(inp, r);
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
  const sw = (id, content) => { const el = document.getElementById(id); if (el) swapHTML(el, content); };
  sw('abt', btHTML(r)); sw('aguard', guardHTML(r)); sw('astat', aStatHTML()); syncQuietWidth();
  setHTML(document.getElementById('akick'), kickHTML(r));
  const row = document.querySelector(`.arow[data-arg="${r.id}"]`); if (row) swapHTML(row, aRowHTML(r));
});
/* A rule changed under the page (switch, a mute ending): rewrite its row, the status line, the filter counts and its
   detail in place, never render(): hover, focus and a caret in a chip stay where they are (AR15, C21). */
function paintRule(r){
  const id = r.id, st = ruleState(r);
  document.querySelectorAll(`.a-sw[data-arg="${id}"]`).forEach(b => { b.setAttribute('aria-checked', String(r.on)); b.setAttribute('aria-label', `${r.on ? 'Turn off' : 'Turn on'} ${b.closest('.arow') ? r.name : 'this rule'}`); });
  const row = document.querySelector(`.arow[data-arg="${id}"]`);
  if (row){
    row.classList.toggle('off', st === 'off');
    const named = document.activeElement === row.querySelector('.a-nm');
    setHTML(row.querySelector('.a-name'), aNameHTML(r, st));   // icon, name and the Flapping badge together; the row itself stays, so :hover holds (C21)
    syncRove(row.parentElement.parentElement);
    if (named) row.querySelector('.a-nm').focus({preventScroll: true});
    const lt = row.querySelector('.a-last'); if (lt){ lt.textContent = lastText(r, st); lt.classList.toggle('hot', st === 'firing'); }
    const s7 = row.querySelector('.a7'); if (s7) s7.classList.toggle('q', st === 'muted' || st === 'off');
  }
  const stat = document.getElementById('astat'); if (stat){ swapHTML(stat, aStatHTML()); syncQuietWidth(); }
  const chips = document.getElementById('achips');
  if (chips){
    const counts = {all: RULES.length, firing: 0, muted: 0, off: 0};
    RULES.forEach(x => { const sx = ruleState(x); if (sx === 'firing') counts.firing++; if (sx === 'muted') counts.muted++; if (sx === 'off') counts.off++; });
    chips.querySelectorAll('.chip').forEach(b => { const c = b.querySelector('.c'); if (c) c.textContent = counts[b.dataset.arg]; });
  }
  if (AL.rule === id){
    const k = document.getElementById('akick'); if (k) setHTML(k, DEMO ? kickHTML(r) : hubKickHTML(r));
    const mb = document.querySelector('[data-act=amenu]'); if (mb){ mb.disabled = !r.on; setHTML(mb, html`${r.mute || r.muted ? 'Muted' : 'Mute'}${I.chev}`); }
    const mm = document.querySelector('.amenu'); if (mm && DEMO) setHTML(mm, amenuItems(r));
    const h = document.getElementById('ahist'); if (h) swapHTML(h, histHTML(r));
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
    const r = rById(AL.rule);
    if (!DEMO) setHTML(m, muteMenuHTML(...m.closest('.amute-wrap').dataset.for.split(' ')));
    else if (r) setHTML(m, amenuItems(r));
    m.hidden = false;
    if (lastInput !== 'key' && !reduced() && !ROOT.classList.contains('still')) m.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
    if (lastInput === 'key') m.querySelector('[role=menuitem]')?.focus();
  } else {
    m.hidden = true;
    if (m.contains(document.activeElement)) b?.focus();
  }
}
document.addEventListener('click', e => { if (AL.menu && !e.target.closest('.amute-wrap')) aMenu(false); }, true);
document.addEventListener('focusout', e => { if (AL.menu && e.relatedTarget && !e.relatedTarget.closest('.amute-wrap')) aMenu(false); });

