/* ───────── Events ───────── */
/* Restart confirm: pops in from its trigger (pointer only), focus moves into it and comes back on close (B14, B15). */
function restartPop(open, refocus = true){
  const p = document.getElementById('restart-pop'), b = document.querySelector('[data-act=restartpop]');
  if (!p || p.hidden === !open) return;
  p.hidden = !open; b?.setAttribute('aria-expanded', String(!!open));
  if (open){
    if (!pillStill()) p.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
    p.querySelector('[data-act=restartcancel]')?.focus({preventScroll: true});
  } else if (refocus) b?.focus({preventScroll: true});
}
const ACT = {
  nav: navTo,
  scope: g => {
    setFly(false);
    if (S.host) HOST_BY_SCOPE[S.scope] = S.host;
    S.scope = g; S.q = '';
    if (S.route === 'overview' && S.host){
      const next = inScope(byId(S.host)) ? S.host : hostForScope(g);
      if (next !== S.host){ go('#/overview/' + next); return; }
      HOST_BY_SCOPE[g] = next;
    } else if (!S.route.startsWith('overview') && LAST.overview.split('/')[2] && !inScope(byId(LAST.overview.split('/')[2]))){
      const next = hostForScope(g); LAST.overview = next ? '#/overview/' + next : '#/overview';  // keep the remembered Overview state valid for the new scope
    }
    render();
  },
  theme: toggleTheme,
  tune: () => setTune(!tuneOpen()),
  side: () => setCollapsed(ROOT.dataset.side !== 'collapsed'),
  scopemenu: () => setFly(!flyOpen()),
  tunehost: v => setHostOpen(v === '1'),
  setlogocolour: setLogoColour,
  tunetab: t => { TUNETAB = t; lsSet('hw-tune-tab', t); if (t !== 'navigation') ROOT.classList.remove('tune-nav'); syncTune(); },
  setmode: setMode,
  setscheme: setScheme,
  sethint: n => setHint(+n),
  sort: k => {   // first click: natural direction, second: reversed, third: back to the default severity order
    const first = (k === 'id' || k === 'group') ? 'asc' : 'desc';
    if (S.sort !== k){ S.sort = k; S.dir = first; } else if (S.dir === first) S.dir = first === 'asc' ? 'desc' : 'asc'; else { S.sort = 'sev'; S.dir = 'asc'; }
    sortFrozen = null; render();
  },
  resort: () => { sortFrozen = null; render(); },
  open: id => go('#/overview/' + id),
  host: id => go('#/overview/' + id),
  close: () => go('#/overview'),
  range: r => { S.range = r; render(); },
  toinc: id => go('#/incidents/' + id),
  tohost: id => go('#/overview/' + id),
  tab: t => { S.tab = t; S.inc = null; render(); },
  inc: id => { S.backTab = null; go('#/incidents/' + id); },
  arule: id => { if (id === AL.rule && document.querySelector('.usplit[data-open]')) return; AL.menu = false; U.anim = !document.querySelector('.usplit[data-open]') && lastInput !== 'key' && !reduced() && !ROOT.classList.contains('still'); U.drawer = true; go('#/alerts/' + id); },
  atoggle: id => {
    const r = rById(id); if (!r) return;
    r.on = !r.on; ruleLog(r, r.on ? 'Turned on' : `Turned off${r.mute ? ' · mute cleared' : ''}`); if (!r.on) r.mute = null;
    saveAlerts(); paintRule(r);
    // Under Firing / Muted / Off the row stays where it is until the list is next drawn: nothing moves under the
    // pointer, and a mis-tap can be switched straight back (Motion C: it used to vanish 190ms later).
  },
  afilter: k => {
    if (AL.filter === 'all' && AL.rule) AL.lastRule = AL.rule;
    AL.filter = k;
    if (k === 'all' && AL.lastRule && rById(AL.lastRule)) AL.rule = AL.lastRule;
    render();
    if (AL.rule) history.replaceState(null, '', '#/alerts/' + AL.rule);
  },
  atab: k => { AL.tab = k; AL.menu = false; render(); },
  aurg: u => { const r = rById(AL.rule); if (!r || r.urg === u) return; r.urg = u; saveAlerts(); render(); },
  aquiet: () => {
    // No re-render: the button stays the same element, so its hover background never drops out. Only the lines that
    // quote quiet hours are rewritten in place; the switch and its word animate on their own (see .q-t).
    AL.quiet = !AL.quiet; lsSet('hw-quiet', AL.quiet ? '1' : '0');
    const b = document.querySelector('.as-q');
    if (b){
      const still = lastInput === 'key' || reduced() || ROOT.classList.contains('still');
      if (still) b.classList.add('instant');
      b.setAttribute('aria-pressed', String(AL.quiet)); b.title = AL.quiet ? 'Turn quiet hours off' : 'Turn quiet hours on'; syncQuietWidth();
      if (still){ void b.offsetWidth; b.classList.remove('instant'); }
    }
    document.querySelectorAll('.agrp[data-u]').forEach(g => { g.querySelector('span').innerHTML = routeLine(g.dataset.u); });
    const r = rById(AL.rule), dest = document.getElementById('adest'); if (r && dest) dest.innerHTML = destHTML(r);
  },
  amenu: () => aMenu(!AL.menu),
  amute: k => {   // the menu closes: focus goes back to its button
    const r = rById(AL.rule); if (!r) return;
    if (k === 'off'){ if (r.mute != null) endMute(r, true); }
    else { const end = k === 'tomorrow' ? next08() : appNow() + k * 60000; ruleLog(r, r.mute != null ? `Mute now ends ${clockLbl(end)}` : `Muted until ${clockLbl(end)}`); r.mute = end; }
    AL.menu = false; saveAlerts(); if (lastInput === 'key') pendingFocus = '[data-act=amenu]'; render();
  },
  aunmute: id => { const r = rById(id); if (!r || r.mute == null) return; endMute(r, true); saveAlerts(); render(); },
  apreset: id => { const p = PRESETS.find(x => x.id === id); RULES.push({id: p.id, name: p.name, urg: p.urg, on: true, scope: 'All hosts', st: 'ok', last: 'Never', fires: [], sent: p.sent, todo: p.todo}); saveAlerts(); AL.filter = 'all'; go('#/alerts/' + p.id); },
  atest: id => sendTest(id),
  asupp: () => { const l = document.querySelector('.asupp-list'), b = document.querySelector('.asupp .btn'); if (!l) return; l.hidden = !l.hidden; b.textContent = l.hidden ? 'Show' : 'Hide'; },
  ucheck: id => { U.anim = !document.querySelector('.usplit[data-open]') && lastInput !== 'key' && !reduced() && !ROOT.classList.contains('still'); U.drawer = true; go('#/uptime/' + id); },
  uclose: () => closeDrawer(),
  llevel: k => { S.llevel = k; render(); },
  lrange: r => setLogRange(r),
  llive: () => setLogPaused(!L.paused),
  lbrush: () => { L.brush = null; render(); },
  lqclear: () => { S.lq = ''; L.around = null; const inp = document.getElementById('lq'); if (inp){ inp.value = ''; inp.focus(); } refreshLogs(); syncHisto(); suggest(); },
  lsrcpop: () => srcPop(!L.srcOpen),
  lsrc: k => setLogSource(k, LOG_OFF.has(k)),
  lsrcall: () => setLogSource(null),
  utab: t => { S.utab = t; render(); },
  utype: t => { S.utype = S.utype === t ? null : t; render(); },
  urange: r => {
    if (r === S.urange || !URANGE[r]) return;
    // the strip's numbers roll to the new range on a click (digits only; a keyboard switch just swaps them)
    const was = [...document.querySelectorAll('.ustrip .dr')].map(e => e.dataset.val ?? e.textContent);
    S.urange = r; render();
    if (lastInput !== 'key') document.querySelectorAll('.ustrip .dr').forEach((e, i) => { const next = e.textContent; if (was[i] == null || was[i] === next) return; e.textContent = was[i]; e.dataset.val = was[i]; rollDigits(e, next); });
  },
  check: i => { i = +i; const c = S.checks[S.inc] ||= []; const at = c.indexOf(i); at < 0 ? c.push(i) : c.splice(at, 1); render(); },
  move: st => {
    const inc = INC.find(i => i.id === S.inc); if (!inc) return;
    const who = TEAM.oncall || 'Operator', now = hhmm(appNow());
    S.backTab ||= S.tab; inc.status = st; S.tab = st;   // the incident stays on screen and its tab follows it; it never swaps for the next one under the same hash (C3)
    if (st === 'ack'){ inc.tl.unshift([now, `Acknowledged by ${who}`, 1]); toast(`Acknowledged: ${inc.title}`); }
    if (st === 'resolved'){ inc.tl.unshift([now, `Resolved by ${who}`, 1]); inc.mutedUntil = null; toast(`Resolved: ${inc.title}`); }   // nothing notifies for a closed incident; a reopened one starts unmuted
    if (st === 'open'){ inc.tl.unshift([now, `Reopened by ${who}`, 1]); toast(`Reopened: ${inc.title}`); }
    pendingFocus = '#view .actbar [data-act=move]';   // the pressed button is gone: focus goes to the next step (Mark resolved, Reopen, Acknowledge), not to Mute
    render();
  },
  mincback: () => { mIncOpen = false; if (S.backTab){ S.tab = S.backTab; S.backTab = null; } go('#/incidents'); },   // back to the list you came from, not the tab the incident moved to (b6)
  mmore: () => openMobileSheet(),
  livepause: () => { LIVE.dataAt = freshAt(); LIVE.on = !LIVE.on; lsSet('hw-live', LIVE.on ? '1' : '0'); syncStatusBar(); toast(!LIVE.on ? 'Live metric simulation paused' : LIVE.state === 'live' ? 'Live metric simulation resumed' : 'Live resumes when the connection is back'); },
  cyclestate: () => { const i = (STATE_LIST.indexOf(LIVE.state) + 1) % STATE_LIST.length; setDataState(STATE_LIST[i]); },   // the status bar label and #dstate-say say it once; a toast made it twice (N10)
  setstate: st => setDataState(st),
  retryconn: () => setDataState('live'),   // the banner leaving is the feedback; #dstate-say tells screen readers
  cmdk: () => openCmdk(),
  addhost: () => openAddHost(),
  newcheck: hostId => openCheckModal(null, hostId || null),
  uedit: id => openCheckModal(cById(id)),
  urun: id => {
    /* A manual probe from both locations. Its latency comes from the check's recent history and state (a down check
       times out, a slow one mostly replies slowly); it takes about as long as the probe would, and lands as the newest
       result, the newest bar and the Checked time. Pausing meanwhile doesn't cancel it; losing the connection drops it. */
    const c = cById(id); if (!c || URUN.has(id)) return;
    const h = uHist(c), B = uBuckets(c, '24h'), down = cFails(c);
    const pick = p => { if (down) return null; const recent = B[p].slice(1, 9).filter(fin), v = (recent.length ? median(recent) : h.base[p]) * (.9 + Math.random() * .22);
      return Math.max(1, Math.round(c.st === 'warn' && Math.random() < .6 ? h.base[p] * (2.6 + Math.random()) : v)); };
    const j = pick('j'), s = pick('s');
    URUN.set(id, setTimeout(() => {
      URUN.delete(id);
      if (readOnly()){ toast(`${c.name}: no result. The connection dropped before Run now finished.`); render(); return; }
      const slow = uSlow(c, 'j', j) || uSlow(c, 's', s);
      h.runs.unshift({at: appNow(), j, s, slow}); h.runs.length = Math.min(h.runs.length, 3);
      if (fin(j)){ c.ms = j; c.sg = s; }
      c.lastAt = appNow(); render();
      toast(!fin(j) ? `${c.name}: timeout from Jakarta and Singapore` : `${c.name}: ${slow ? 'slow · ' : ''}${c.type === 'HTTP' ? '200 OK' : c.type === 'TCP' ? 'port open' : 'reply'} · ${fmtMs(j)} Jakarta, ${fmtMs(s)} Singapore`);
    }, down ? 3000 : 550 + Math.random() * 300 + Math.min(1500, Math.max(j, s))));
    render();
  },
  upause: id => {
    const c = cById(id); if (!c) return;
    const was = !!c.paused, tabWas = S.utab; c.paused = !was; uFollow(c); const tabNow = S.utab; render();
    UPT.get(id)?.hwClose?.();   // one pause toast per check: an older Undo can't undo a newer change
    toast(c.paused ? `Paused check "${c.name}"` : `Resumed check "${c.name}"`, {action: 'Undo', onAction: () => {
      if (!cById(id)) return;
      c.paused = was; if (S.check === id && S.utab === tabNow) S.utab = tabWas; uFollow(c); render();   // restores, never toggles (B16); back to the tab it was paused from
    }});
    UPT.set(id, document.querySelector('#toasts .toast:last-child'));
  },
  ssh: id => {
    const h = byId(id); if (!h) return;
    const cmd = `ssh ops@${h.ip}`;
    navigator.clipboard?.writeText(cmd).catch(() => {});
    toast(`Copied: ${cmd}`);
  },
  restartpop: () => restartPop(document.getElementById('restart-pop')?.hidden),
  restartcancel: () => restartPop(false),
  restartgo: id => {
    restartPop(false, false); pendingFocus = '[data-act=restartpop]';
    const h = byId(id); if (!h) return;
    const ev = EVENTS[h.id] ||= []; ev.unshift(['warn', fmtT(appNow()).slice(0, 5), 'Manual restart requested from hostwatch']);
    h.uptime = '0d 0h'; render();
    toast(`Restart signal sent to ${h.id}`);
  },
  chartalert: hostId => openRuleEditor(null, {host: hostId, metric: 'cpu', th: 85, clear: 75}),
  newrule: () => openRuleEditor(null),
  aedit: id => openRuleEditor(rById(id)),
  adup: id => {   // a draft: it joins RULES only on Save (B2); a copy has no history of its own
    const src = rById(id); if (!src) return;
    const copy = {...JSON.parse(JSON.stringify(src)), name: src.name + ' (copy)', fires: [], last: 'Never'};
    delete copy.mute; delete copy.badge; if (copy.st === 'pending') copy.st = 'ok';
    openRuleEditor(copy, null, true);
  },
  newwin: () => openWindowModal(),
  areset: () => resetAlerts(),
  alogpick: () => openLogPick(),
  newchan: () => openChannelModal(),
  incrule: id => {
    const inc = INC.find(i => i.id === id);
    const map = {'inc-1': 'host-offline', 'inc-2': 'disk-full', 'inc-3': 'cpu', 'inc-4': 'oom', 'inc-5': 'check-failing'};
    const rid = (inc && map[inc.id]) || 'host-offline';
    AL.tab = 'rules'; AL.filter = 'all'; go('#/alerts/' + rid);
  },
  incmute: id => {   // Mute 1h, or Unmute while a mute runs
    const inc = INC.find(i => i.id === id); if (!inc) return;
    const now = appNow(), who = TEAM.oncall || 'Operator';
    if (inc.mutedUntil){ inc.mutedUntil = null; inc.tl.unshift([hhmm(now), `Unmuted by ${who}, notifications are back on`, 0]); render(); toast(`Notifications back on for ${inc.host}`); return; }
    inc.mutedUntil = now + MUTE_MS; inc.tl.unshift([hhmm(now), `Muted until ${hhmm(inc.mutedUntil)} by ${who}`, 0]);
    render(); toast(`Muted alerts for ${inc.host} for 1 hour`);
  },
};
document.addEventListener('click', e => {
  if (!e.target.closest('.confirm-wrap')) restartPop(false, false);
  const t = e.target.closest('[data-act]'); if (!t || !ACT[t.dataset.act]) return;
  if (t.dataset.act === 'atoggle') e.stopPropagation();
  ACT[t.dataset.act](t.dataset.arg);
});
document.addEventListener('input', e => { if (e.target.id === 'hq'){ S.q = e.target.value; applySearch(); } });
document.addEventListener('keydown', e => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k'){ e.preventDefault(); if (!modalOpen()) cmdkOpen() ? closeCmdk() : openCmdk(); return; }   // over a modal it would act behind it and drop what was typed (B10)
  if (cmdkOpen()){ handleCmdkKey(e); return; }
  if (e.key === 'Escape' && document.querySelector('#modal-scrim[data-leave], #msheet-scrim[data-leave]')){ e.preventDefault(); return; }   // already closing: the same Esc must not also act on the page behind
  if (modalOpen()){
    if (activeSelect && e.key !== 'Tab'){ handleSelectKey(e); return; }
    closeSelectMenus(false);   // Tab leaves the menu like a native select (B20)
    if (e.key === 'Escape'){ e.preventDefault(); closeModal(); }
    if (e.key === 'Tab') trapTab(e);
    return;
  }
  if (msheetOpen()){ if (e.key === 'Escape'){ e.preventDefault(); closeMobileSheet(); } if (e.key === 'Tab') trapTab(e, msheetScrim); return; }   // Tab stays in the sheet (b9)
  if (e.key === 'Escape' && document.getElementById('restart-pop')?.hidden === false){ e.preventDefault(); restartPop(false); return; }
  if (AL.menu && S.route === 'alerts'){
    const items = [...document.querySelectorAll('.amenu [role=menuitem]')];
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp'){ e.preventDefault(); const idx = items.indexOf(document.activeElement); items[(idx + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length]?.focus(); return; }
  }
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
  if (S.route === 'logs' && !typing && e.key === '/'){ e.preventDefault(); document.getElementById('lq')?.focus(); return; }
  if (S.route === 'alerts' && e.key === 'Escape' && AL.menu){ aMenu(false); return; }
  if ((S.route === 'uptime' || S.route === 'alerts') && e.key === 'Escape' && !typing && document.querySelector('.usplit[data-open]') && getComputedStyle(document.querySelector('.udet')).position === 'absolute'){ closeDrawer(); return; }
  if (S.route === 'logs' && e.key === 'Escape' && !typing && L.around){ leaveAround(); return; }   // back to the filtered lines first
  if (S.route === 'logs' && e.key === 'Escape' && !typing && L.open){ document.querySelector('.lx')?.remove(); document.querySelector('.lrow.open')?.classList.remove('open'); document.querySelector('.lrow[aria-expanded=true]')?.setAttribute('aria-expanded', 'false'); L.open = null; return; }
  if (e.key === 'Escape'){ if (typing) e.target.blur(); else if (flyOpen()){ setFly(false); document.querySelector('.scope-btn')?.focus(); } else if (tuneOpen() && (tune.contains(document.activeElement) || !(S.route === 'overview' && S.host))) setTune(false, {instant: true}); else if (S.route === 'overview' && S.host) go('#/overview'); return; }
  if (typing) return;
  if ((e.key === 'o' || e.key === 'O') && S.route !== 'overview'){ navTo('overview'); return; }
  if (e.key === '['){ setCollapsed(ROOT.dataset.side !== 'collapsed', {instant: true}); return; }
  if (e.key === 'Enter' && e.target.matches('tr.row')) { go('#/overview/' + e.target.dataset.arg); return; }
  if ((e.key === 'Enter' || e.key === ' ') && e.target.matches('.arow')){ e.preventDefault(); ACT.arule(e.target.dataset.arg); return; }
  if ((e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'j' || e.key === 'k')){
    const down = e.key === 'ArrowDown' || e.key === 'j';
    if (S.route === 'overview' && S.host){ const ids = [...document.querySelectorAll('.hlist .host:not([hidden])')].map(b => b.dataset.arg); const i = ids.indexOf(S.host); const n = ids[Math.max(0, Math.min(ids.length - 1, i + (down ? 1 : -1)))]; if (n && n !== S.host){ e.preventDefault(); pendingFocus = followFocus(e.target, '.hlist .host', S.host, n); go('#/overview/' + n); } }
    if (S.route === 'alerts' && !typing){ const ids = [...document.querySelectorAll('.arow')].map(b => b.dataset.arg); const i = ids.indexOf(AL.rule); const n = ids[Math.max(0, Math.min(ids.length - 1, i + (down ? 1 : -1)))]; if (n && n !== AL.rule){ e.preventDefault(); pendingFocus = followFocus(e.target, '.arow', AL.rule, n); go('#/alerts/' + n); } return; }
    if (S.route === 'uptime'){ const ids = [...document.querySelectorAll('.urow')].map(b => b.dataset.arg); const i = ids.indexOf(S.check); const n = ids[Math.max(0, Math.min(ids.length - 1, i + (down ? 1 : -1)))]; if (n && n !== S.check){ e.preventDefault(); pendingFocus = followFocus(e.target, '.urow', S.check, n); go('#/uptime/' + n); } return; }
    if (S.route === 'incidents'){ const ids = [...document.querySelectorAll('.inbox .inc')].map(b => b.dataset.arg); const i = ids.indexOf(S.inc); const n = ids[Math.max(0, Math.min(ids.length - 1, i + (down ? 1 : -1)))]; if (n && n !== S.inc){ e.preventDefault(); pendingFocus = followFocus(e.target, '.inbox .inc', S.inc, n); go('#/incidents/' + n); } }   // focus moves with the selection, like the host list
  }
});
/* ↑/↓ moves the selection; focus moves with it, from a row to the next row or from a button of the shown item (Run now,
   Restart) to the same button of the next one, which render() would otherwise lose because its data-arg changed. */
function followFocus(t, rowSel, cur, n){
  if (t.matches(rowSel)) return `${rowSel}[data-arg="${CSS.escape(n)}"]`;
  return t.dataset?.act && t.dataset.arg === cur ? `[data-act="${t.dataset.act}"][data-arg="${CSS.escape(n)}"]` : null;
}
window.addEventListener('hashchange', route);

