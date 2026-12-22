/* ───────── A rule from a log line ───────── */
/* What changes between two occurrences of the same line becomes *: uuids, addresses, hex ids, numbers standing on their
   own (with a unit). Numbers inside names stay: edge-sg-02 is the point of the line, its port is not. */
function patternOf(msg){
  return plain(msg).replace(/\s+/g, ' ').trim()
    .replace(/\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, '*')
    .replace(/\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b/g, '*')
    .replace(/\b(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{6,}\b/gi, '*')
    .replace(/(?<![\w-])\d+(?:[.,]\d+)?(?:ms|s|m|h|d|[KMGT]i?B)?(?![\w-])/g, '*')
    .replace(/\*(?:[.:,\/-]?\*)+/g, '*').slice(0, 160);
}
/* A pasted line: Copy line in Logs ("14:09:31.000 ERR edge-sg-01 caddy …"), journald or syslog ("Dec 12 14:09:31
   edge-sg-01 caddy[812]: …"), or a bare message. A timestamp goes, then up to four words that are a level, a known host
   or a source; the rest is the message. With no level word, error-ish words make it an error. */
function parseLogLine(raw){
  const s = plain(raw).replace(/\s+/g, ' ').trim()
    .replace(/^\[?(?:\d{4}-\d\d-\d\d[T ]\d\d:\d\d(?::\d\d(?:[.,]\d+)?)?(?:Z|[+-]\d\d:?\d\d)?|[A-Z][a-z]{2} +\d{1,2} \d\d:\d\d:\d\d|(?:[A-Z][a-z]{2} )?\d\d:\d\d:\d\d(?:[.,]\d+)?)\]?\s*/, '');
  const hosts = new Set([...HOSTS.map(h => h.id), ...LOGS.map(l => l.host)]), srcs = new Set([...Object.keys(LOG_UNIT), ...LOGS.map(l => l.src)]);
  const units = Object.fromEntries(Object.entries(LOG_UNIT).map(([k, u]) => [u, k])), w = s.split(' ');
  let host = '', src = '', lvl = '';
  for (let i = 0; i < 4 && w.length > 1; i++){
    const bare = w[0].replace(/^[[(<]+|[\])>:,]+$/g, ''), up = bare.toUpperCase(), unit = w[0].replace(/[:,]+$/, '').replace(/\[\d+\]$/, '');
    if (!lvl && (LVL_RANK[up] != null || LVL_ALIAS[up])) lvl = LVL_RANK[up] != null ? up : LVL_ALIAS[up];
    else if (!host && hosts.has(bare)) host = bare;
    else if (!src && (srcs.has(unit) || units[unit] || /\[\d+\]:?$/.test(w[0]))) src = units[unit] || unit;
    else if (!host && !src && /^[\w.@-]+\[\d+\]:$/.test(w[1] || '')) host = bare;   // journald: host, then unit[pid]:
    else break;
    w.shift();
  }
  const msg = w.join(' ');
  if (!msg || (!host && !src && !lvl && msg.length < 3)) return null;
  if (!lvl) lvl = /\b(error|fail(?:ed|ure)?|fatal|panic|refused|timed? ?out|denied)\b/i.test(msg) ? 'ERR' : /\bwarn(?:ing)?\b/i.test(msg) ? 'WRN' : '';
  return {host, src, lvl, pat: patternOf(msg)};
}
const lineQuery = l => ({host: l.host, src: l.src, lvl: lvlOf(l) === 'DBG' ? '' : lvlOf(l), pat: patternOf(l.msg)});
function logRuleName(q){   // "(* workers busy)" names the rule "(workers busy)", never "( workers busy)"
  const words = q.pat.replace(/[\s:=#,]*\*[\s:=#,.]*/g, ' ').replace(/\s+/g, ' ').replace(/([(\[{]) /g, '$1').replace(/ ([)\]}])/g, '$1').replace(/\(\)|\[\]|\{\}/g, '').replace(/\s+/g, ' ').trim(), cut = words.length > 44 ? words.slice(0, 44).replace(/\s+\S*$/, '') + '…' : words;
  return `${q.src || 'Log'} ${q.lvl === 'ERR' ? 'error' : q.lvl === 'WRN' ? 'warning' : 'line'}: ${cut}`;
}
/* Pick one of the latest warnings and errors in Logs (one per distinct pattern), or paste any line. Either way the rule
   editor opens prefilled, where every part of the derived rule can still be changed before it is saved. */
function openLogPick(){
  const seen = new Set(), recent = [];
  for (const l of LOGS){
    if (LVL_RANK[lvlOf(l)] < 2) continue;
    const k = l.host + '|' + l.src + '|' + patternOf(l.msg); if (seen.has(k)) continue;
    seen.add(k); recent.push(l); if (recent.length === 8) break;
  }
  openModal(`
    <div class="m-head"><div><h2>Rule from a log line</h2><p>Numbers, ids and addresses in the line become *, so the rule also catches the next one.</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    <div class="m-sec"><label for="ll-paste">Paste a line</label>
      <div class="ll-paste"><input class="m-inp mono" id="ll-paste" placeholder="14:09:31.000 ERR edge-sg-01 caddy upstream … i/o timeout" spellcheck="false" autocomplete="off"><button class="ghost btn" id="ll-use">Use line</button></div>
      <span class="mu ll-hint">Copy line in Logs gives this format. journald and syslog lines work too.</span></div>
    <div class="m-sec"><label>Or pick a recent warning or error</label>
      ${recent.length ? `<div class="ll-list">${recent.map(l => `<button class="ll-row btn" data-id="${l.id}"><span class="mono ll-t">${lineTime(l.t).replace(/\.\d+$/, '')}</span><span class="mono ll-lv ${lvlOf(l).toLowerCase()}">${esc(l.lvl)}</span><span class="ll-m"><span class="mono">${esc(plain(l.msg))}</span><span class="mu">${esc(l.host)} · ${esc(l.src)}${l.n > 1 ? ` · ×${l.n}` : ''}</span></span></button>`).join('')}</div>` : '<p class="mu a-none">No warnings or errors in Logs right now. Paste a line instead.</p>'}
    </div>
  `, {label: 'Rule from a log line'});
  const s = document.getElementById('modal-scrim'), inp = s.querySelector('#ll-paste');
  s.querySelector('#m-x').onclick = closeModal;
  const use = () => { const q = parseLogLine(inp.value); if (!q){ fieldErr(inp, inp.value.trim() ? 'No message found in that line. Paste the whole line, message included.' : 'Paste a log line first.'); return; } openRuleEditor(null, {log: q}); };
  s.querySelector('#ll-use').onclick = use;
  inp.addEventListener('keydown', e => { if (e.key === 'Enter'){ e.preventDefault(); use(); } });
  s.querySelectorAll('.ll-row').forEach(b => b.onclick = () => { const l = LOGS.find(x => x.id === +b.dataset.id); if (l) openRuleEditor(null, {log: lineQuery(l)}); });
}

function openWindowModal(){
  const schedOpts = [
    {value:'Sundays · 02:00–03:00', label:'Sundays · 02:00–03:00'},
    {value:'Every day · 01:00–02:00', label:'Every day · 01:00–02:00'},
    {value:'Once · Tonight 23:00–00:00', label:'Once · Tonight 23:00–00:00'},
  ];
  const hostOpts = [
    {value:`all ${HOSTS.length} hosts`, label:`All ${HOSTS.length} hosts`},
    {group:'Groups'},
    ...['Production','Edge','Internal'].map(g => ({value:g, label:g, sub:`${HOSTS.filter(h => h.group === g).length} hosts`})),
  ];
  const nextFor = w => w.startsWith('Every') ? 'Thu 01:00 · Fri 01:00 · Sat 01:00' : w.startsWith('Once') ? 'Tonight 23:00 (one-off)' : 'Sun 02:00 · Dec 27 02:00 · Jan 3 02:00';
  openModal(`
    <div class="m-head"><div><h2>New maintenance window</h2><p>Notifications pause during the window; rules keep evaluating.</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    <div class="m-sec"><label for="mw-name">Window name</label><input class="m-inp" id="mw-name" placeholder="Monthly kernel patching"></div>
    <div class="m-grid">
      <div class="m-sec"><label>Schedule</label>${hwSelectHTML('mw-when', schedOpts, schedOpts[0].value)}</div>
      <div class="m-sec"><label>Scope</label>${hwSelectHTML('mw-hosts', hostOpts, hostOpts[0].value)}</div>
    </div>
    <div class="m-info" id="mw-prev"><b>Preview:</b> Affects all ${RULES.length} rules on all ${HOSTS.length} hosts · Next runs: <span class="mono">${nextFor(schedOpts[0].value)}</span></div>
    <div class="m-foot"><span class="sp"></span><button class="ghost btn" id="mw-cancel">Cancel</button><button class="ghost primary btn" id="mw-save">Create window</button></div>
  `, {label: 'New maintenance window'});
  const s = document.getElementById('modal-scrim');
  s.querySelector('#m-x').onclick = closeModal; s.querySelector('#mw-cancel').onclick = closeModal;
  const syncPrev = () => {
    const w = getSelectVal(s, 'mw-when'), h = getSelectVal(s, 'mw-hosts');
    s.querySelector('#mw-prev').innerHTML = `<b>Preview:</b> Affects all ${RULES.length} rules on ${esc(h)} · Next runs: <span class="mono">${esc(nextFor(w))}</span>`;
  };
  s.querySelector('#mw-when').addEventListener('change', syncPrev);
  s.querySelector('#mw-hosts').addEventListener('change', syncPrev);
  s.querySelector('#mw-save').onclick = () => {
    const name = s.querySelector('#mw-name').value.trim(); if (!name){ fieldErr(s.querySelector('#mw-name'), 'Give the window a name.'); return; }
    const w = getSelectVal(s, 'mw-when'), h = getSelectVal(s, 'mw-hosts');
    MAINT_WINS.push({name, when: w, rules: `all ${RULES.length} rules`, hosts: h, next: nextFor(w)}); saveAlerts();
    closeModal(); render(); toast(`Added maintenance window "${name}"`);
  };
}

function openChannelModal(){
  const provOpts = ['ntfy','Pushover','Telegram','Discord webhook','Gotify','Email'].map(p => ({value: p, label: p}));
  const urgOpts = [
    {value:'Wake me up · priority 5', label:'Wake me up', sub:'priority 5'},
    {value:'Tell me today · priority 3', label:'Tell me today', sub:'priority 3'},
  ];
  openModal(`
    <div class="m-head"><div><h2>Add notification channel</h2><p>Push apps (ntfy, Pushover, Telegram) avoid email rate-limits during outages.</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    <div class="m-grid">
      <div class="m-sec"><label>Provider</label>${hwSelectHTML('ch-type', provOpts, 'ntfy')}</div>
      <div class="m-sec"><label>Default for</label>${hwSelectHTML('ch-urg', urgOpts, urgOpts[0].value)}</div>
    </div>
    <div class="m-sec"><label for="ch-target">Topic, webhook URL, or address</label><input class="m-inp mono" id="ch-target" placeholder="hostwatch-backup"></div>
    <div class="m-foot"><span class="sp"></span><button class="ghost btn" id="ch-cancel">Cancel</button><button class="ghost primary btn" id="ch-save">Add channel</button></div>
  `, {label: 'Add notification channel'});
  const s = document.getElementById('modal-scrim');
  s.querySelector('#m-x').onclick = closeModal; s.querySelector('#ch-cancel').onclick = closeModal;
  s.querySelector('#ch-save').onclick = () => {
    const type = getSelectVal(s, 'ch-type'), target = s.querySelector('#ch-target').value.trim();
    if (!target){ fieldErr(s.querySelector('#ch-target'), 'Enter where to send alerts.'); return; }
    CHANNELS.push({id: 'ch-' + Date.now(), name: `${type} · ${target}`, desc: getSelectVal(s, 'ch-urg')}); saveAlerts();
    closeModal(); render(); toast(`Added channel "${type} · ${target}"`);
  };
}

