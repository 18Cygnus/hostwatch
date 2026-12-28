/* ───────── Instant Command Palette (Point 3: Ctrl+K, 0ms open/close, fuzzy + aliases) ───────── */
const cmdkScrim = document.getElementById('cmdk-scrim');
let cmdkPrevFocus = null, cmdkItems = [], cmdkIdx = 0, cmdkRecent = [];
const cmdkOpen = () => !cmdkScrim.hidden;
/* Ranking (C4). Every word of the query has to match. Per word: a whole word beats a word start, which beats a run
   inside a word (3+ letters), which beats letters in order; letters-in-order must begin at a word start, gain for
   consecutive letters and lose for gaps. The title and the aliases count in full, the subtitle at half, so "add check"
   finds New uptime check (aliases: add) before Add host (only its subtitle says check). */
const fold = t => String(t ?? '').normalize('NFD').replace(/[̀-ͯ]/g, '').toLowerCase();
const wordCh = c => !!c && /[\p{L}\p{N}]/u.test(c);
function tokenScore(tok, text, letters){
  let best = 0;
  for (let i = text.indexOf(tok); i >= 0 && best < 100; i = text.indexOf(tok, i + 1)){
    const start = !wordCh(text[i - 1]), end = !wordCh(text[i + tok.length]);
    best = Math.max(best, start && end ? 100 : start ? 80 : tok.length >= 3 ? 40 : 0);
  }
  if (best || !letters || tok.length < 3) return best;   // two letters must appear together; a scattered pair matches everything
  for (let st = text.indexOf(tok[0]); st >= 0; st = text.indexOf(tok[0], st + 1)){
    if (wordCh(text[st - 1])) continue;
    let prev = st, sc = 6;
    for (let k = 1; k < tok.length && sc > 0; k++){
      const j = text.indexOf(tok[k], prev + 1); if (j < 0){ sc = 0; break; }
      sc += (j === prev + 1 ? 5 : !wordCh(text[j - 1]) ? 3 : 1) - Math.min(j - prev - 1, 8); prev = j;
    }
    best = Math.max(best, Math.min(sc, 30));
  }
  return tok.length <= 4 && best < 8 ? 0 : best;   // a short word scattered thinly ("help" → API health) is not a match (C4)
}
function cmdkScore(q, it){
  const ql = fold(q).trim(), toks = ql.split(/\s+/).filter(Boolean); if (!toks.length) return 1;
  const title = fold(it.title), kw = fold(it.kw), sub = fold(it.sub);
  let total = 0;
  for (const t of toks){
    const s = Math.max(tokenScore(t, title, true), tokenScore(t, kw, true) * 0.85, tokenScore(t, sub, false) * 0.5);
    if (!s) return 0;
    total += s;
  }
  if (title === ql) total += 60; else if (title.startsWith(ql)) total += 25; else if (toks.length > 1 && title.includes(ql)) total += 15;
  if (it.group === 'Pages') total += 30;   // "uptime" goes to the page before a rule that happens to start with the word
  /* Between equals, the shorter title is the closer match, then the one where the words come earlier (every word counts,
     not only the first). Equal on both, catalog order decides (the sort is stable). */
  const at = toks.reduce((a, t) => { const i = title.indexOf(t); return a + (i < 0 ? title.length : i); }, 0) / toks.length;
  return total - title.length * 0.05 - at * 0.02;
}
const SETTINGS_WORDS = {account: 'profile password sessions sign out log out logout api token', users: 'people invite role admin viewer', hosts: 'groups tags enroll', hub: 'public url time zone retention', appearance: 'colorway navigation'};
function buildCmdkCatalog(){
  const items = [];
  INC.filter(i => i.status === 'open').forEach(i => items.push({need:'incidents', id:'inc:'+i.id, group:'Triage & Incidents', title:i.title, sub:`Open ${i.sev} incident · ${i.subject ?? i.host} · ${i.ago}`, tag:'Incident', icon:sevIcon(i), kw:`incident triage ack acknowledge resolve ${i.subject ?? i.host} ${i.sev}`, run:() => go('#/incidents/' + i.id)}));
  items.push(
    {need:'addhost', id:'act:addhost', srv:true, group:'Quick Actions', title:'Add host (agent one-liner)', sub:'Get the command that installs the agent', tag:'Action', kw:'new server install agent docker', run:() => openAddHost()},
    {need:'alerts', id:'act:newrule', srv:true, group:'Quick Actions', title:'New alert rule', sub:'Open the rule editor', tag:'Action', kw:'create alert threshold rule', run:() => ACT.newrule()},
    {need:'uptime', id:'act:newcheck', srv:true, group:'Quick Actions', title:'New uptime check', sub:'HTTP(S), TCP, or Ping monitor', tag:'Action', kw:'add monitor probe uptime', run:() => openCheckModal(null)},
    {need:'backups', id:'act:backup', srv:true, group:'Quick Actions', title:'Back up now', sub:'Copy the hub’s database', tag:'Action', kw:'backup archive copy save', run:() => { go('#/settings/backups'); ACT.bkrun(); }},
    {id:'act:theme', group:'Quick Actions', title:`Switch to ${ROOT.dataset.theme === 'dark' ? 'Light' : 'Dark'} mode`, sub:'Toggle color theme', tag:'Theme', kw:`${ROOT.dataset.theme === 'dark' ? 'light' : 'dark'} mode appearance theme`, run:() => toggleTheme()},
    ...Object.entries(LOGO_COLOURS).map(([k, l]) => ({id:'logoc:'+k, group:'Logo colour', title:`Logo: ${l}`, sub:ROOT.dataset.logoColour === k ? 'Current colour' : k === 'accent' ? 'Tile in the colorway accent' : 'Panel tile, accent in the mark', tag:'Logo', kw:'logo colour color brand favicon tile mark icon', run:() => setLogoColour(k)})),
    {need:'demo', id:'act:live', group:'Quick Actions', title:LIVE.on ? 'Pause live metric simulation' : 'Resume live metric simulation', sub:'Toggle 3.5s metric ticks & digit roll', tag:'Live', kw:'pause resume stream live digit roll', run:() => ACT.livepause()},
    {need:'quiet', id:'act:quiet', srv:true, group:'Quick Actions', title:`Quiet hours: turn ${AL.quiet ? 'off' : 'on'} (${DEMO ? '23:00–07:00' : `${quietSettings().quiet_start}–${quietSettings().quiet_end}`})`, sub:`Hold Tell me today alerts for ${DEMO ? '08:00' : quietSettings().digest_time} summary`, tag:'Alerts', kw:'quiet hours sleep dnd night mute silence', run:() => { if (!DEMO) return ACT.aquiet(); AL.quiet = !AL.quiet; render(); toast(`Quiet hours ${AL.quiet ? 'on (23:00–07:00)' : 'off'}`); }},
    {id:'act:side', group:'Quick Actions', title:ROOT.dataset.side === 'collapsed' ? 'Expand sidebar' : 'Collapse sidebar to rail', sub:'Shortcut: [', tag:'View', kw:'sidebar rail collapse expand', run:() => setCollapsed(ROOT.dataset.side !== 'collapsed', {instant: true})},
    ...STATE_LIST.map(st => ({need:'demo', id:'st:'+st, group:'Data States', title:`Simulate state: ${st[0].toUpperCase()+st.slice(1)}`, sub:st === 'live' ? 'Healthy live telemetry' : st === 'loading' ? 'Skeleton in the page’s layout' : st === 'stale' ? 'Retained snapshot + amber banner' : 'Connection lost + cached snapshot', tag:'State', kw:`state simulate ${st} disconnected error skeleton`, run:() => setDataState(st)})),
    ...[['overview','Overview'],['incidents','Incidents'],['uptime','Uptime checks'],['logs','Logs'],['alerts','Alert rules'],['settings','Settings'],['backups','Backups']].map(([k, l]) => ({need:k, id:'pg:'+k, group:'Pages', title:`Go to ${l}`, sub:later(k) ? 'Coming later' : `Navigate to ${l}`, tag:later(k) ? 'Soon' : 'Page', later:later(k), kw:`page nav ${k} ${l} ${k === 'backups' ? 's3 restore' : ''}`, run:() => navTo(k)})),
    ...[['maintenance','Maintenance','window planned silence'], ['channels','Channels','notification ntfy telegram webhook heartbeat']].map(([k, l, kw]) => ({need:'alerts', id:'tab:'+k, group:'Pages', title:`Alert rules: ${l}`, sub:`Open the ${l} tab`, tag:'Page', kw, run:() => openAlertsTab(k)})),
    ...settingsShown().filter(k => k !== 'backups').map(k => ({need:'settings', id:'set:'+k, group:'Pages', title:`Settings: ${SETTINGS[k]}`, sub:`Open ${SETTINGS[k]} in Settings`, tag:'Page', kw:SETTINGS_WORDS[k], run:() => go('#/settings/' + k)})),
    ...scopeGroups().map(([g, n]) => ({id:'sc:'+g, group:'Scopes', title:`Scope: ${scopeName(g)}`, sub:unread() ? 'Not loaded yet' : `${fmtN(n)} hosts`, tag:'Scope', kw:`scope filter group ${g}`, run:() => ACT.scope(g)})),
    ...HOSTS.map(h => ({id:'h:'+h.id, group:'Hosts', title:h.name, sub:[h.ip, h.group, h.role].filter(Boolean).join(' · '), tag:'Host', icon:sicon(h.status), monoSub:true, kw:`host server ${h.name} ${h.ip} ${h.group} ${h.role} ${h.region}`, run:() => go('#/overview/' + h.id)})),
    ...CHECKS.map(c => ({need:'uptime', id:'ck:'+c.id, group:'Uptime checks', title:c.name, sub:`${c.type} · ${c.target} · ${c.paused ? 'Paused' : c.ms == null ? c.word ?? 'timeout' : fmtMs(c.ms)}`, tag:'Check', icon:sicon(c.paused ? 'ok' : c.st), monoSub:true, kw:`uptime check ${c.name} ${c.target} ${c.type} ${c.group}`, run:() => go('#/uptime/' + c.id)})),
    ...RULES.map(r => ({need:'alerts', id:'rl:'+r.id, group:'Alert rules', title:r.name, sub:`${URG[r.urg].name} · ${sentText(r)}`, tag:'Rule', icon:ruleIcon(r, ruleState(r)), kw:`alert rule ${r.name} ${r.scope} ${URG[r.urg].name}${r.mute ? ' muted' : ''}`, run:() => { AL.tab = 'rules'; go('#/alerts/' + r.id); }}))
  );
  return items.filter(x => (x.need === 'demo' ? DEMO : offers(x.need) && !(x.need === 'quiet' && unread())) && (CAN_WRITE || !x.srv));
}
const TRIAGE = 'Triage & Incidents', TRIAGE_CAP = 5;
/* Triage shows at most five incidents; the rest are one row away in the Incidents inbox (C13). */
function capTriage(items){
  const tri = items.filter(x => x.group === TRIAGE); if (tri.length <= TRIAGE_CAP) return items;
  const keep = new Set(tri.slice(0, TRIAGE_CAP)), n = tri.length - TRIAGE_CAP;
  const more = {id:'more:inc', group:TRIAGE, title:`${fmtN(n)} more in Incidents`, sub:'', tag:'', more:true, run:() => { S.tab = 'open'; go('#/incidents'); }};
  const out = items.filter(x => x.group !== TRIAGE || keep.has(x));
  out.splice(out.indexOf(tri[TRIAGE_CAP - 1]) + 1, 0, more);
  return out;
}
/* Rows come out grouped: groups in the order of their best match, rows by score inside a group, so a header never
   repeats and the first row is still the best match overall (C12). */
function groupRows(items){
  const order = [], by = new Map();
  items.forEach(x => { if (!by.has(x.group)){ by.set(x.group, []); order.push(x.group); } by.get(x.group).push(x); });
  return order.flatMap(g => by.get(g));
}
function renderCmdkList(q){
  const all = buildCmdkCatalog();
  if (!q.trim()){
    const rec = cmdkRecent.map(id => all.find(x => x.id === id)).filter(Boolean).map(x => ({...x, group:'Recent'}));
    const defaults = [...rec, ...capTriage(all.filter(x => x.group === TRIAGE)), ...all.filter(x => x.group === 'Quick Actions').slice(0, 6), ...all.filter(x => x.group === 'Hosts').slice(0, 4)];
    const seen = new Set(); cmdkItems = defaults.filter(x => !seen.has(x.id) && seen.add(x.id));
  } else {
    const hits = all.map(x => ({...x, sc: cmdkScore(q, x)})).filter(x => x.sc > 0).sort((a, b) => b.sc - a.sc);
    cmdkItems = groupRows(capTriage(hits).slice(0, 14 + (hits.filter(x => x.group === TRIAGE).length > TRIAGE_CAP ? 1 : 0)));
  }
  if (readOnly()) cmdkItems = cmdkItems.map(x => x.srv ? {...x, sub: RO_WHY, monoSub: false, ro: true} : x);
  cmdkIdx = 0;
  const list = document.getElementById('cmdk-list'), inp = document.getElementById('cmdk-q'); if (!list) return;
  inp?.setAttribute('aria-expanded', String(!!cmdkItems.length));   // nothing listed: the listbox is not "expanded" (C23)
  list.setAttribute('role', cmdkItems.length ? 'listbox' : 'status');
  const cnt = document.getElementById('cmdk-cnt'), n = cmdkItems.filter(x => !x.more).length;
  if (cnt) setHTML(cnt, html`${n} ${n === 1 ? 'result' : 'results'}<span class="ms"> · 0ms</span>`);
  if (!cmdkItems.length){ setHTML(list, html`<div class="cmdk-empty">${unread() ? 'Hosts, checks and rules have not been loaded yet.' : `No matches for “${q}”. Try a host name, or an action like “dark”.`}</div>`); inp?.removeAttribute('aria-activedescendant'); return; }
  const parts = [];
  cmdkItems.forEach((it, i) => {
    if (it.group !== cmdkItems[i - 1]?.group) parts.push(html`${i ? html`</div>` : ''}<div role="group" aria-label="${it.group}"><div class="cmdk-g" aria-hidden="true">${it.group}</div>`);
    parts.push(html`<button class="cmdk-r btn${it.more ? ' cmdk-more' : ''}" role="option" id="cmdk-o${i}" tabindex="-1" data-ci="${i}" aria-selected="${i === 0}"${it.ro || it.later ? html` aria-disabled="true"` : ''}>${it.icon || html`<span class="si" aria-hidden="true"></span>`}<span class="cm-m"><span class="cm-t">${it.title}</span>${it.sub ? html`<span class="cm-s${it.monoSub ? ' mono' : ''}">${it.sub}</span>` : ''}</span>${it.tag ? html`<span class="cm-tag">${it.tag}</span>` : ''}</button>`);
  });
  setHTML(list, [parts, html`</div>`]);
  inp?.setAttribute('aria-activedescendant', 'cmdk-o0');
}
function execCmdk(i){
  const it = cmdkItems[i]; if (!it || it.later || (it.srv && readOnly())) return;
  if (!it.more) cmdkRecent = [it.id, ...cmdkRecent.filter(x => x !== it.id)].slice(0, 4);
  closeCmdk(true); it.run();   // focus goes back first, so a modal the command opens returns it there on close
}
function refreshCmdk(){
  const input = document.getElementById('cmdk-q'), id = cmdkItems[cmdkIdx]?.id; if (!input) return;
  renderCmdkList(input.value);
  cmdkIdx = Math.max(0, cmdkItems.findIndex(x => x.id === id));
  if (cmdkItems.length) syncCmdkSel();
}
function openCmdk(){
  closeSelectMenus(false);   // the menu (z 95) would sit over the palette (B11)
  closeMobileSheet({instant: true});   // one layer at a time: the palette replaces the More sheet
  cmdkPrevFocus = document.activeElement;
  // Combobox pattern: focus never leaves the input; ↑/↓ move aria-activedescendant over the options (C23).
  setHTML(cmdkScrim, html`<div class="cmdk"><div class="cmdk-in">${I.search}<input id="cmdk-q" type="text" role="combobox" aria-expanded="true" aria-controls="cmdk-list" aria-autocomplete="list" aria-label="Search commands" placeholder="Jump to a host or a command…" autocomplete="off" spellcheck="false" enterkeyhint="go"><span class="kbd">Esc</span></div><div class="cmdk-list" id="cmdk-list" role="listbox" aria-label="Commands"></div><div class="cmdk-ft"><span class="hint"><span class="kbd">↑↓</span> move</span><span class="hint"><span class="kbd">↵</span> run</span><span class="hint"><span class="kbd">Ctrl+K</span> close</span><span class="sp"></span><span id="cmdk-cnt"></span></div></div>`);
  cmdkScrim.hidden = false;
  renderCmdkList('');
  if (!DEMO && !PENDING.has('uptime')) hubPaletteChecks();
  const inp = document.getElementById('cmdk-q'); inp.focus();
  inp.addEventListener('input', () => renderCmdkList(inp.value));
}
function closeCmdk(restore = true){
  if (cmdkScrim.hidden) return;
  cmdkScrim.hidden = true; setHTML(cmdkScrim, '');
  if (restore) cmdkPrevFocus?.focus?.();
  cmdkPrevFocus = null;
}
/* Ctrl+N / Ctrl+P are not offered: Chrome on Linux and Windows keeps Ctrl+N (new window) for itself, so the page never
   sees it, and Ctrl+P alone would be half a pair. ↑/↓ are the keys. */
function handleCmdkKey(e){
  if (e.isComposing || e.keyCode === 229) return;   // an IME is composing: Enter and the arrows belong to it (C11)
  if (e.key === 'Escape'){ e.preventDefault(); closeCmdk(true); return; }
  if (e.key === 'Tab'){ e.preventDefault(); return; }   // focus stays in the input; the rows are options, not tab stops (C23)
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp'){ e.preventDefault(); if (cmdkItems.length){ cmdkIdx = (cmdkIdx + (e.key === 'ArrowDown' ? 1 : -1) + cmdkItems.length) % cmdkItems.length; syncCmdkSel(); } return; }
  if (e.key === 'Enter'){ e.preventDefault(); execCmdk(cmdkIdx); }
}
function syncCmdkSel(scroll = true){
  const rows = cmdkScrim.querySelectorAll('.cmdk-r');
  rows.forEach((r, i) => r.setAttribute('aria-selected', String(i === cmdkIdx)));
  document.getElementById('cmdk-q')?.setAttribute('aria-activedescendant', 'cmdk-o' + cmdkIdx);
  if (scroll) rows[cmdkIdx]?.scrollIntoView({block: 'nearest'});
}
cmdkScrim.addEventListener('click', e => {
  if (e.target === cmdkScrim){ closeCmdk(true); return; }
  const b = e.target.closest('[data-ci]'); if (b) execCmdk(+b.dataset.ci);
});
/* The highlight follows a moving mouse, so hover and Enter always agree. Only real movement counts: a list that
   re-renders under a still pointer keeps the keyboard's choice. */
cmdkScrim.addEventListener('pointermove', e => {
  if (e.pointerType !== 'mouse') return;
  const b = e.target.closest('[data-ci]'); if (b && +b.dataset.ci !== cmdkIdx){ cmdkIdx = +b.dataset.ci; syncCmdkSel(false); }
});
cmdkScrim.addEventListener('mousedown', e => { if (e.target.closest('[data-ci]')) e.preventDefault(); });   // a click runs the row without pulling focus off the input first

