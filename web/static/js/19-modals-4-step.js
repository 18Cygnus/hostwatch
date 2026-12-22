/* ───────── Modals & 4-Step Alert Rule Editor (Point 2) ───────── */
/* One modal at a time. The rest of the app is inert while it is open and Tab wraps inside it (B12). Pointer opens and
   closes animate; keyboard, reduced motion and ?still are instant. data-enter is set before anything forces a style
   flush (the .seg pills do), so the entrance has a start state to leave from (Motion B). */
let modalPrevFocus = null, modalLeaveT = 0;
const modalOpen = () => { const s = document.getElementById('modal-scrim'); return !s.hidden && !s.hasAttribute('data-leave'); };
const focusKey = el => el?.dataset?.act ? `[data-act="${el.dataset.act}"]` + (el.dataset.arg != null ? `[data-arg="${CSS.escape(el.dataset.arg)}"]` : '') : null;
function openModal(html, {drawer = false, label = 'Dialog'} = {}){
  closeSelectMenus(false); closeMobileSheet({instant: true});   // one layer at a time
  const s = document.getElementById('modal-scrim');
  const leaving = s.hasAttribute('data-leave') && s.classList.contains('drawer-mode') === drawer;   // reopened mid-exit: keep the node so it turns around from where it is
  clearTimeout(modalLeaveT); s.removeAttribute('data-leave');
  if (!s.contains(document.activeElement)) modalPrevFocus = document.activeElement;
  const anim = !pillStill();
  s.classList.toggle('drawer-mode', drawer);
  s.setAttribute('aria-label', label);
  unwatchPin(s.querySelector('.modal'));
  if (leaving){ const m = s.querySelector('.modal'); m.hwA?.cancel(); m.removeAttribute('style'); m.innerHTML = html; } else s.innerHTML = `<div class="modal">${html}</div>`;
  s.toggleAttribute('data-enter', anim && !leaving);
  s.hidden = false;
  document.querySelector('.app').inert = true;
  wireModalControls(s); syncReadOnly(s);
  if (anim){ void s.offsetWidth; s.removeAttribute('data-enter'); }
  (s.querySelector('.modal :is(input:not([type=checkbox]),textarea,.msel-btn)') || s.querySelector('.modal .primary'))?.focus({preventScroll: true});   // the first field, never the × (B18)
  placeToasts();
}
function closeModal({instant = false, focus = null} = {}){
  closeSelectMenus(false);
  const s = document.getElementById('modal-scrim'); if (!modalOpen()) return;
  unwatchPin(s.querySelector('.modal'));
  document.querySelector('.app').inert = false;
  const back = modalPrevFocus; modalPrevFocus = null;
  const done = () => { s.hidden = true; s.innerHTML = ''; s.removeAttribute('data-leave'); placeToasts(); };
  if (instant || pillStill()) done();
  else { s.setAttribute('data-leave', ''); modalLeaveT = setTimeout(done, s.classList.contains('drawer-mode') ? 200 : 150); }
  back?.focus?.({preventScroll: true});
  if (s.contains(document.activeElement)) document.activeElement.blur();   // nothing to go back to: don't leave focus in a closing modal
  pendingFocus = focus || focusKey(back);   // a render right after Save rebuilds the trigger; focus lands on its new copy
  placeToasts();
}
function trapTab(e, root = document.querySelector('#modal-scrim .modal')){
  const f = [...root.querySelectorAll(':is(button,input,textarea,[tabindex]):not([tabindex="-1"]):not(:disabled)')].filter(x => x.offsetParent);
  if (!f.length) return;
  const i = f.indexOf(document.activeElement);
  if (e.shiftKey ? i <= 0 : i === f.length - 1 || i < 0){ e.preventDefault(); (e.shiftKey ? f.at(-1) : f[0]).focus(); }
}
document.getElementById('modal-scrim').addEventListener('click', e => { if (e.target.id === 'modal-scrim') closeModal(); });

/* Feedback for a control inside a modal stays in the modal (B5, c13): a copy button says "Copied" in place with its
   width held, and a missing or clashing field gets its own message under it. A toast there would cover the drawer body
   on a phone or tablet, and an error far from its field is easy to miss. */
function saidIn(btn, text, ms = 1600){
  if (!btn.dataset.l0){ btn.dataset.l0 = btn.textContent; btn.style.minWidth = btn.offsetWidth + 'px'; }
  btn.textContent = text; clearTimeout(btn.hwT);
  btn.hwT = setTimeout(() => { btn.textContent = btn.dataset.l0; delete btn.dataset.l0; btn.style.minWidth = ''; }, ms);
}
function fieldErr(inp, msg){
  let p = document.getElementById(inp.id + '-err');
  if (!p){ p = document.createElement('p'); p.className = 'm-ferr'; p.id = inp.id + '-err'; inp.after(p); inp.setAttribute('aria-describedby', p.id); inp.addEventListener('input', () => { p.hidden = true; inp.setAttribute('aria-invalid', 'false'); }); }
  p.textContent = msg; p.hidden = false; inp.setAttribute('aria-invalid', 'true'); inp.focus();
}
/* Height morph: a box and what is inside it change as one object. mutate() swaps the content. The box animates its height
   from where it is now (a click mid-flight retargets, no snap) to the new natural height. The old content leaves layout at
   once and fades out, the new content fades in a beat later. No transform, no blur. Timing lives in the --morph-* tokens.
   `anchor` (a flex-centred box, such as .modal) is pinned at its current top so nothing above `el` moves. It stays pinned
   until it is back at its centred spot or the window resizes. instant (keyboard, reduced motion, ?still) only mutates. */
const unwatchPin = m => { if (m?.hwR) removeEventListener('resize', m.hwR); if (m) m.hwR = null; };   // a pinned box is released on resize; the one listener goes with the pin
function morphHeight(el, mutate, {instant = false, anchor = null} = {}){
  const st = el.hwMorph ||= {}, cs = getComputedStyle(el), tok = st.tok = {}, num = n => parseFloat(cs.getPropertyValue(n));
  const sc = anchor?.parentElement, pad = sc ? parseFloat(getComputedStyle(sc).paddingTop) : 0;
  const from = parseFloat(cs.height);
  const tidy = () => {   // back to the plain DOM
    el.querySelectorAll(':scope > .hw-ghost').forEach(g => g.remove());
    const f = el.querySelector(':scope > .hw-in'); f?.replaceWith(...f.childNodes);
    el.classList.remove('hw-morph'); el.normalize();
  };
  const unpin = () => {
    if (!anchor?.style.marginTop) return;
    unwatchPin(anchor); anchor.hwA?.cancel(); anchor.style.alignSelf = anchor.style.marginTop = ''; if (!anchor.getAttribute('style')) anchor.removeAttribute('style');
  };
  const fit = (ms, release) => {   // after the swap: keep the pinned box on screen (back at its first top once there is room), and once settled let go if centring would put it there anyway
    if (!anchor?.style.marginTop) return;
    const t = parseFloat(anchor.style.marginTop) + pad, to = Math.min(anchor.hwTop, Math.max(pad, sc.clientHeight - pad - anchor.offsetHeight));
    if (release && Math.abs(to - (sc.clientHeight - anchor.offsetHeight) / 2) < .5) return unpin();
    if (Math.abs(to - t) > .5){
      const now = getComputedStyle(anchor).marginTop; anchor.hwA?.cancel(); anchor.style.marginTop = to - pad + 'px';
      if (ms) anchor.hwA = anchor.animate([{marginTop: now}, {marginTop: to - pad + 'px'}], {duration: ms, easing: cs.getPropertyValue('--morph-ease').trim()});
    }
  };
  st.h?.cancel(); st.h = null;
  if (instant){ tidy(); mutate(); fit(0, true); return; }
  if (anchor && !anchor.style.marginTop && !sc.classList.contains('drawer-mode')){   // hold the top before anything changes size
    const top = (sc.clientHeight - parseFloat(getComputedStyle(anchor).height)) / 2; anchor.style.alignSelf = 'flex-start'; anchor.style.marginTop = top - pad + 'px'; anchor.hwTop = top;
    addEventListener('resize', anchor.hwR = unpin, {once: true});
  }
  /* What is on screen now becomes a ghost. A new text still fading in keeps its opacity and fades out from there. */
  const ghosts = [...el.querySelectorAll(':scope > .hw-ghost')], live = el.querySelector(':scope > .hw-in');
  let out = live, op = 1;
  if (live){ op = +getComputedStyle(live).opacity; live.getAnimations().forEach(a => a.cancel()); live.className = 'hw-ghost'; live.style.opacity = op; }
  else { out = document.createElement('span'); out.className = 'hw-ghost'; out.append(...el.childNodes); }
  out.setAttribute('aria-hidden', 'true'); ghosts.push(out); ghosts.forEach(g => g.remove());
  mutate();
  const to = parseFloat(cs.height);
  if (Math.abs(to - from) < 1){ tidy(); fit(0, true); return; }   // same height: only the new text, as before
  const d = Math.min(Math.max(Math.abs(to - from) * num('--morph-per-px'), num('--morph-min')), num('--morph-max')), ease = cs.getPropertyValue('--morph-ease').trim();
  fit(d);
  const fresh = document.createElement('span'); fresh.className = 'hw-in'; fresh.append(...el.childNodes);
  el.classList.add('hw-morph'); el.append(...ghosts, fresh);
  out.animate([{opacity: op}, {opacity: 0}], {duration: num('--morph-out'), easing: ease, fill: 'forwards'}).finished.then(() => out.remove(), () => {});
  const inA = fresh.animate([{opacity: 0}, {opacity: 1}], {duration: num('--morph-in'), delay: num('--morph-in-delay'), easing: ease, fill: 'backwards'});
  st.h = el.animate([{height: from + 'px'}, {height: to + 'px'}], {duration: d, easing: ease});
  Promise.all([st.h.finished, inA.finished]).then(() => { if (st.tok !== tok) return; st.h = null; tidy(); fit(0, true); }, () => {});
}
function openAddHost(){
  let mode = 'curl', grp = S.scope === 'All' ? 'Production' : S.scope, autoPing = true, hostName = 'app-jkt-03';
  const cmd = () => mode === 'curl'
    ? `curl -sSL https://hostwatch.local/install.sh | sh -s -- --token hw_9f4a2c --group ${grp}`
    : `services:\n  hostwatch-agent:\n    image: ghcr.io/hostwatch/agent:latest\n    network_mode: host\n    restart: unless-stopped\n    environment:\n      HW_TOKEN: hw_9f4a2c\n      HW_GROUP: ${grp}`;
  const grpOpts = ['Production','Edge','Internal'].map(g => ({value: g, label: g}));
  openModal(`
    <div class="m-head"><div><h2>Add host</h2><p>Run one command on your server. It appears in Overview automatically.</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    <div class="m-grid">
      <div class="m-sec"><label for="ah-name">Hostname (for simulation)</label><input class="m-inp mono" id="ah-name" value="${esc(hostName)}" autocomplete="off"></div>
      <div class="m-sec"><label>Group</label>${hwSelectHTML('ah-grp', grpOpts, grp)}</div>
    </div>
    <div class="m-sec"><label>Install method</label><div class="seg" id="ah-seg"><button class="btn" data-m="curl" aria-pressed="${mode === 'curl'}">One-liner</button><button class="btn" data-m="docker" aria-pressed="${mode === 'docker'}">Docker Compose</button></div></div>
    <div class="m-sec"><label>Command</label><pre class="m-code" id="ah-code">${esc(cmd())}</pre></div>
    <label class="m-chk"><input type="checkbox" id="ah-ping" ${autoPing ? 'checked' : ''}><span>Create external ping check automatically (Jakarta &amp; Singapore)</span></label>
    <div class="m-foot"><span class="mu" style="font-size:12px">Waiting for agent heartbeat…</span><span class="sp"></span><button class="ghost btn" id="ah-copy">Copy command</button><button class="ghost primary btn" id="ah-sim">Simulate check-in</button></div>
  `, {label: 'Add host'});
  const s = document.getElementById('modal-scrim');
  s.querySelector('#m-x').onclick = closeModal;
  s.querySelector('#ah-name').oninput = e => { hostName = e.target.value; };
  const code = s.querySelector('#ah-code'), setCmd = () => morphHeight(code, () => { code.textContent = cmd(); }, {instant: pillStill(), anchor: s.querySelector('.modal')});
  s.querySelector('#ah-grp').addEventListener('change', e => { grp = e.detail.value; setCmd(); });
  s.querySelector('#ah-seg').onclick = e => { const b = e.target.closest('button'); if (!b || b.dataset.m === mode) return; mode = b.dataset.m; s.querySelectorAll('#ah-seg button').forEach(x => x.setAttribute('aria-pressed', String(x.dataset.m === mode))); placePill(s.querySelector('#ah-seg'), pillStill() ? 'snap' : 'live'); setCmd(); };
  s.querySelector('#ah-ping').onchange = e => { autoPing = e.target.checked; };
  s.querySelector('#ah-copy').onclick = e => { navigator.clipboard?.writeText(cmd()).catch(() => {}); saidIn(e.currentTarget, 'Copied'); };
  s.querySelector('#ah-sim').onclick = () => {
    const id = (hostName.trim() || 'node-' + (HOSTS.length + 1)).toLowerCase().replace(/[^a-z0-9.-]/g, '-');
    if (byId(id)){ fieldErr(s.querySelector('#ah-name'), `"${id}" is already in Overview. Pick another name.`); return; }
    const ip = `103.28.14.${70 + HOSTS.length}`;
    HOSTS.push({id, group: grp, role: 'Linux server', region: 'Jakarta · Biznet Gio', ip, os: 'Ubuntu 24.04', cores: 4, ram: 8, cpu: 14, mem: 28, disk: 19, load: 0.32, net: 6, uptime: '0d 1h', status: 'ok', added: appNow()});   // added: its charts start here
    if (autoPing) CHECKS.push({id: id + '-ping', name: id + ' ping', type: 'Ping', target: ip, host: id, group: grp, every: '30 s', ms: 18, sg: 34, up: '100%', last: 'just now', lastAt: appNow(), bornAt: appNow(), st: 'ok', fail: [], part: [], spike: []});
    closeModal({focus: `.hlist .host[data-arg="${CSS.escape(id)}"]`}); go('#/overview/' + id);   // focus lands on the new host, not back on Add host (c13)
    toast(autoPing ? `Host "${id}" connected + external ping check created` : `Host "${id}" connected`);
  };
}

/* Readable, unique ids from a name. A name with no Latin letters or digits (ディスク) falls back to the kind, never "--81" (B22). */
function slugId(name, taken, fallback){
  const base = name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || fallback;
  let id = base, n = 2;
  while (taken(id)) id = `${base}-${n++}`;
  return id;
}
function openCheckModal(existing, preHost){
  const isEdit = !!existing;
  const f = existing ? {...existing} : {type:'HTTP', name:'', target:'', every:'60 s', retries:2, host: preHost || '', group: preHost ? (byId(preHost)?.group || 'Production') : 'External'};
  const hostOpts = [{value: '', label: 'Standalone (External)'}, {group: 'Fleet hosts'}, ...HOSTS.map(h => ({value: h.id, label: h.id, sub: h.group}))];
  const everyOpts = ['30 s','60 s','5 min'].map(x => ({value: x, label: `Every ${x} · 2 retries`}));
  openModal(`
    <div class="m-head"><div><h2>${isEdit ? 'Edit uptime check' : 'New uptime check'}</h2><p>Probed from Jakarta and Singapore. Standalone checks group under External.</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    <div class="m-sec"><label>Protocol</label><div class="seg" id="nc-type">${['HTTP','TCP','Ping'].map(t => `<button class="btn" data-t="${t}" aria-pressed="${f.type === t}">${t === 'HTTP' ? 'HTTP(S)' : t}</button>`).join('')}</div></div>
    <div class="m-grid">
      <div class="m-sec"><label for="nc-name">Check name</label><input class="m-inp" id="nc-name" placeholder="Billing API" value="${esc(f.name)}"></div>
      <div class="m-sec"><label for="nc-target">Target URL or host:port</label><input class="m-inp mono" id="nc-target" placeholder="https://pay.tokokita.id/health" value="${esc(f.target)}"></div>
    </div>
    <div class="m-grid">
      <div class="m-sec"><label>Attach to host</label>${hwSelectHTML('nc-host', hostOpts, f.host || '')}</div>
      <div class="m-sec"><label>Interval · Retries</label>${hwSelectHTML('nc-every', everyOpts, f.every)}</div>
    </div>
    <div class="m-foot"><span class="mu" style="font-size:12px">2 failed checks trigger alert</span><span class="sp"></span><button class="ghost btn" id="nc-cancel">Cancel</button><button class="ghost primary btn" id="nc-save">${isEdit ? 'Save check' : 'Create check'}</button></div>
  `, {label: isEdit ? 'Edit check' : 'New check'});
  const s = document.getElementById('modal-scrim');
  s.querySelector('#m-x').onclick = closeModal; s.querySelector('#nc-cancel').onclick = closeModal;
  s.querySelector('#nc-type').onclick = e => { const b = e.target.closest('button'); if (!b) return; f.type = b.dataset.t; s.querySelectorAll('#nc-type button').forEach(x => x.setAttribute('aria-pressed', String(x.dataset.t === f.type))); placePill(s.querySelector('#nc-type'), pillStill() ? 'snap' : 'live'); };
  s.querySelector('#nc-save').onclick = () => {
    const name = s.querySelector('#nc-name').value.trim(), target = s.querySelector('#nc-target').value.trim(), host = getSelectVal(s, 'nc-host') || null, every = getSelectVal(s, 'nc-every');
    if (!name || !target){ fieldErr(s.querySelector(name ? '#nc-target' : '#nc-name'), name ? 'Enter what to check: a URL, host:port or IP.' : 'Give the check a name.'); return; }
    const group = host ? (byId(host)?.group || (isEdit && host === existing.host ? existing.group : 'Production')) : 'External';   // a host that stopped reporting keeps its group (B8)
    if (isEdit){ Object.assign(existing, {name, target, type: f.type, host, group, every}); closeModal(); render(); toast(`Updated "${name}"`); }
    else {
      const id = slugId(name, cById, 'check');
      CHECKS.push({id, name, type: f.type, target, host, group, every, ms: 46, sg: 72, up: '100%', last: 'just now', lastAt: appNow(), bornAt: appNow(), st: 'ok', fail: [], part: [], spike: []});
      closeModal({focus: `.urow[data-arg="${CSS.escape(id)}"]`}); go('#/uptime/' + id); toast(`Created check "${name}" (${group})`);
    }
  };
}

/* existing: edit it. draft: a copy that joins RULES only on Save (Duplicate, B2). Event rules (Host offline, Drive or RAID
   failing, Host rebooted, Backup missed…) watch no metric: their values live in the sentence on the rule page, so here
   they get name, urgency and runbook only and are never rewritten into a metric rule (B1). */
function openRuleEditor(existing, preset, draft = false){
  const isEdit = !!existing && !draft, logk = existing ? !!existing.logq : !!preset?.log, metric = !logk && (!existing || !!existing.field);
  const f = existing ? {
    name: existing.name, metric: existing.field || 'disk', scope: existing.scope || 'All hosts',
    th: chipV(existing, 'th') ?? 90, dur: chipV(existing, 'for') ?? 2, clear: chipV(existing, 'clear') ?? 80,
    urg: existing.urg || 'today', todo: existing.todo || ''
  } : {
    name: preset?.host ? `High CPU on ${preset.host}` : 'New metric rule',
    metric: preset?.metric || 'disk', scope: preset?.host || (S.scope === 'All' ? 'All hosts' : S.scope),
    th: preset?.th ?? 85, dur: 2, clear: preset?.clear ?? 75, urg: 'today',
    todo: 'Check top processes and recent deploys on this host.'
  };
  if (logk){   // a log rule: who wrote it, how bad, and the words to match (opened from a log line, or editing one)
    const q = {...(existing?.logq || preset.log)};
    Object.assign(f, {q, n: existing ? chipV(existing, 'n') ?? 1 : 1, win: existing ? chipV(existing, 'win') ?? 5 : 5});
    if (!existing) Object.assign(f, {name: logRuleName(q), scope: q.host || 'All hosts', todo: `Open Logs${q.host ? ` on ${q.host}` : ''} and read the lines around the match.`});
  }
  const srcOpts = [{value: '', label: 'Any source'}, ...[...new Set([...Object.keys(LOG_UNIT), ...LOGS.map(l => l.src)])].sort().map(v => ({value: v, label: v}))];
  const lhostOpts = [{value: '', label: 'Any host'}, ...[...new Set([...HOSTS.map(h => h.id), ...LOGS.map(l => l.host)])].map(v => ({value: v, label: v}))];
  const lvlOpts = [{value: 'ERR', label: 'Error'}, {value: 'WRN', label: 'Warning or worse'}, {value: 'INF', label: 'Info or worse'}, {value: '', label: 'Any level'}];
  const metricOpts = [{value:'disk', label:'Disk used %'}, {value:'cpu', label:'CPU usage %'}, {value:'mem', label:'Memory used %'}];
  const scopeOpts = [{value:'All hosts', label:'All hosts'}, {group:'Groups'}, ...['Production','Edge','Internal'].map(g => ({value:g, label:`Group: ${g}`})), {group:'Hosts'}, ...HOSTS.map(h => ({value:h.id, label:h.id, sub:h.group}))];
  const metricLabel = m => m === 'disk' ? 'disk used' : m === 'mem' ? 'memory used' : 'CPU';
  const buildYaml = () => `rule:\n  name: ${JSON.stringify(f.name)}\n` + (metric
    ? `  metric: ${f.metric}_pct\n  scope: ${JSON.stringify(f.scope)}\n  condition: "> ${f.th}% for ${f.dur}m"\n  recovery: "< ${f.clear}%"\n`
    : logk ? `  logs:\n    source: ${JSON.stringify(f.q.src || 'any')}\n    host: ${JSON.stringify(f.q.host || 'any')}\n    level: ${JSON.stringify(f.q.lvl ? f.q.lvl + ' or worse' : 'any')}\n    match: ${JSON.stringify(f.q.pat)}\n  condition: ">= ${f.n} lines in ${f.win}m"\n`
    : `  condition: ${JSON.stringify(sentText(existing))}\n  scope: ${JSON.stringify(existing.scope)}\n`) + `  urgency: ${f.urg}\n  channel: ${URG[f.urg].dest}`;
  let numsOk = true;   // value guards wait for valid numbers: -5 must not read as "fires on 11 hosts"
  const updateGuards = s => {
    const gEl = s.querySelector('#re-guards'), yBox = s.querySelector('#re-yaml-box'), yEl = s.querySelector('#re-yaml');
    const msgs = [];
    if (metric && numsOk){
      const hits = HOSTS.filter(h => inRuleScope(f.scope, h) && h[f.metric] != null && h[f.metric] > f.th).map(h => h.id);
      if (hits.length) msgs.push(`<div class="m-warn"><b>Immediate fire guard:</b> Fires right now on ${hits.length === 1 ? `<span class="mono">${esc(hits[0])}</span>` : `${hits.length} hosts (${hits.slice(0,3).map(esc).join(', ')})`}.</div>`);
      if (f.urg === 'wake' && Number(f.dur) === 0) msgs.push(`<div class="m-warn"><b>Pending period is 0 min:</b> Single metric spikes often trigger false wake-ups. Recommended: 2–5 min.</div>`);
      if (Number(f.clear) >= Number(f.th)) msgs.push(`<div class="m-warn"><b>Hysteresis:</b> Clear threshold (${f.clear}%) should sit below trigger (${f.th}%) to avoid flapping.</div>`);
    }
    if (logk && numsOk && patOk()){
      const hour = lineCount(logHits(f.q)), now = lineCount(logHits(f.q, appNow() - f.win * 60000));
      s.querySelector('#re-pinfo').textContent = `* stands for any text · matched ${hour} ${hour === 1 ? 'line' : 'lines'} in the last hour of Logs`;
      if (now >= f.n) msgs.push(`<div class="m-warn"><b>Immediate fire guard:</b> ${now} matching ${now === 1 ? 'line' : 'lines'} in the last ${f.win} min, so it fires as soon as it is saved.</div>`);
      if (f.urg === 'wake' && hour >= 30) msgs.push(`<div class="m-warn"><b>Noisy for Wake me up:</b> ${hour} lines matched in the last hour. Try a tighter pattern, a higher count or Tell me today.</div>`);
    }
    if (f.urg === 'wake' && !f.todo.trim()) msgs.push(`<div class="m-warn"><b>Runbook empty:</b> Adding a short first step helps when waking up at 3 AM.</div>`);
    if (!CHANNELS.length && f.urg !== 'log') msgs.push(`<div class="m-err"><b>No one will be notified:</b> Add a channel first before saving a push rule.</div>`);
    gEl.innerHTML = msgs.join('');
    if (yBox && !yBox.hidden && yEl) yEl.textContent = buildYaml();
  };
  const patOk = () => f.q.pat.replace(/\*/g, '').trim().length >= 2;
  const n = metric || logk ? 1 : 0;
  openModal(`
    <div class="m-head"><div><h2>${isEdit ? 'Edit alert rule' : draft ? 'Duplicate alert rule' : 'New alert rule'}</h2><p>${metric ? '4-step curated editor · live guardrails and read-only YAML export.' : logk ? 'A rule that watches Logs · live guardrails and read-only YAML export.' : 'Name, urgency and runbook. Values are edited in the sentence on the rule page.'}</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    ${metric ? `<div class="m-sec"><label>1. What to watch</label><div class="m-grid">
      ${hwSelectHTML('re-metric', metricOpts, f.metric, 'Metric')}
      ${hwSelectHTML('re-scope', scopeOpts, f.scope, 'Scope')}
    </div></div>
    <div class="m-sec"><label>2. When to alert</label>
      <div class="m-grid" style="grid-template-columns:repeat(3,minmax(0,1fr))">
        <div><span class="mu" style="display:block;font-size:11.5px;margin-bottom:5px">Above</span><div class="m-num"><input class="m-inp mono" id="re-th" type="number" min="1" max="100" value="${f.th}" aria-label="Above, percent" aria-describedby="re-err"><span class="m-u">%</span></div></div>
        <div><span class="mu" style="display:block;font-size:11.5px;margin-bottom:5px">For</span><div class="m-num"><input class="m-inp mono" id="re-dur" type="number" min="0" max="120" value="${f.dur}" aria-label="For, minutes" aria-describedby="re-err"><span class="m-u">min</span></div></div>
        <div><span class="mu" style="display:block;font-size:11.5px;margin-bottom:5px">Clears below</span><div class="m-num"><input class="m-inp mono" id="re-cl" type="number" min="0" max="100" value="${f.clear}" aria-label="Clears below, percent" aria-describedby="re-err"><span class="m-u">%</span></div></div>
      </div>
      <p class="m-ferr" id="re-err" hidden></p>
    </div>` : logk ? `<div class="m-sec"><label>1. What to watch</label>
      <div class="m-grid" style="grid-template-columns:repeat(3,minmax(0,1fr))">${hwSelectHTML('re-src', srcOpts, f.q.src, 'Source')}${hwSelectHTML('re-host', lhostOpts, f.q.host, 'Host')}${hwSelectHTML('re-lvl', lvlOpts, f.q.lvl, 'Level')}</div>
      <input class="m-inp mono" id="re-pat" value="${esc(f.q.pat)}" aria-label="Message matches" aria-describedby="re-perr re-pinfo" spellcheck="false" autocomplete="off">
      <p class="m-ferr" id="re-perr" hidden>Type at least two characters of the message to match.</p>
      <p class="mu" id="re-pinfo" style="font-size:12px">* stands for any text</p>
    </div>
    <div class="m-sec"><label>2. When to alert</label>
      <div class="m-grid">
        <div><span class="mu" style="display:block;font-size:11.5px;margin-bottom:5px">At least</span><div class="m-num"><input class="m-inp mono" id="re-n" type="number" min="1" max="50" value="${f.n}" aria-label="At least, lines" aria-describedby="re-err"><span class="m-u">lines</span></div></div>
        <div><span class="mu" style="display:block;font-size:11.5px;margin-bottom:5px">Within</span><div class="m-num"><input class="m-inp mono" id="re-win" type="number" min="1" max="1440" value="${f.win}" aria-label="Within, minutes" aria-describedby="re-err"><span class="m-u">min</span></div></div>
      </div>
      <p class="m-ferr" id="re-err" hidden></p>
    </div>` : `<div class="m-sec"><label>1. What it watches</label><div class="m-info">${esc(sentText(existing))}<span class="mu" style="display:block;margin-top:3px">Scope: ${esc(existing.scope)}</span></div></div>`}
    <div class="m-sec"><label>${n + 2}. Who to notify</label>
      <div class="seg" id="re-urg">${URG_ORDER.map(u => `<button class="btn" data-u="${u}" aria-pressed="${f.urg === u}">${URG[u].name}</button>`).join('')}</div>
      <span class="mu" id="re-route" style="font-size:12px">${esc(routeLine(f.urg))}</span>
    </div>
    <div id="re-guards" style="display:flex;flex-direction:column;gap:8px"></div>
    <div class="m-sec"><label>${n + 3}. Message &amp; Runbook</label>
      <input class="m-inp" id="re-name" placeholder="Rule name" value="${esc(f.name)}" aria-label="Rule name" aria-describedby="re-nerr">
      <p class="m-ferr" id="re-nerr" hidden>Give the rule a name: it is the title of the alert.</p>
      <textarea class="m-ta" id="re-todo" placeholder="What should I do when this fires? Put commands in \`backticks\`." aria-label="Runbook">${esc(f.todo)}</textarea>
    </div>
    <div class="yaml-box" id="re-yaml-box" hidden><div class="yaml-top"><span>Read-only YAML</span><button type="button" class="sb-btn btn" id="re-yaml-cp">Copy</button></div><pre class="yaml-pre" id="re-yaml"></pre></div>
    <div class="m-foot"><button class="ghost btn" id="re-yaml-btn">View as YAML</button><span class="sp"></span><button class="ghost btn" id="re-cancel">Cancel</button><button class="ghost primary btn" id="re-save">${isEdit ? 'Save rule' : 'Create rule'}</button></div>
  `, {drawer: true, label: isEdit ? 'Edit alert rule' : draft ? 'Duplicate alert rule' : 'New alert rule'});
  const s = document.getElementById('modal-scrim'), $ = sel => s.querySelector(sel);
  $('#m-x').onclick = closeModal; $('#re-cancel').onclick = closeModal;
  /* Inline errors and a disabled Save instead of toasts: empty, -5 and 100000 never reach the rule (B6). */
  const validate = () => {
    const bad = metric || logk ? (logk ? [['#re-n', 'n', 'At least must be a whole number, 1–50 lines.'], ['#re-win', 'win', 'Within must be 1–1440 min.']] : [['#re-th', 'th', 'Above must be 1–100 %.'], ['#re-dur', 'for', 'For must be 0–120 min.'], ['#re-cl', 'clear', 'Clears below must be 0–100 %.']]).filter(([sel, k]) => {
      const el = $(sel), [lo, hi, whole] = CHIP_LIM[k], n = chipNum(el.value), ok = n >= lo && n <= hi && (!whole || Number.isInteger(n));   // the chips' own parser: digits and one decimal point, so 1e2 and 0x10 are refused (b11)
      el.setAttribute('aria-invalid', String(!ok)); return !ok;
    }).map(x => x[3]) : [];
    if (metric || logk){ $('#re-err').hidden = !bad.length; $('#re-err').textContent = bad.join(' '); }
    numsOk = !bad.length;
    const named = !!f.name.trim(), patGood = !logk || patOk();
    $('#re-name').setAttribute('aria-invalid', String(!named)); $('#re-nerr').hidden = named;
    if (logk){ $('#re-pat').setAttribute('aria-invalid', String(!patGood)); $('#re-perr').hidden = patGood; }
    const ok = !bad.length && named && patGood && (CHANNELS.length > 0 || f.urg === 'log');
    $('#re-save').disabled = !ok;
    return ok;
  };
  const sync = () => {
    if (metric){
      f.metric = getSelectVal(s, 're-metric'); f.scope = getSelectVal(s, 're-scope');
      f.th = chipNum($('#re-th').value); f.dur = chipNum($('#re-dur').value); f.clear = chipNum($('#re-cl').value);
    }
    if (logk){
      f.q = {host: getSelectVal(s, 're-host'), src: getSelectVal(s, 're-src'), lvl: getSelectVal(s, 're-lvl'), pat: $('#re-pat').value.trim()};
      f.n = chipNum($('#re-n').value); f.win = chipNum($('#re-win').value);
    }
    f.name = $('#re-name').value; f.todo = $('#re-todo').value;
    $('#re-route').textContent = routeLine(f.urg);
    validate(); updateGuards(s);
  };
  if (metric){
    ['#re-metric','#re-scope'].forEach(sel => $(sel).addEventListener('change', sync));
    ['#re-th','#re-dur','#re-cl'].forEach(sel => $(sel).addEventListener('input', sync));
  }
  if (logk){
    ['#re-src','#re-host','#re-lvl'].forEach(sel => $(sel).addEventListener('change', sync));
    ['#re-pat','#re-n','#re-win'].forEach(sel => $(sel).addEventListener('input', sync));
  }
  ['#re-name','#re-todo'].forEach(sel => $(sel).addEventListener('input', sync));
  $('#re-urg').onclick = e => { const b = e.target.closest('button'); if (!b) return; f.urg = b.dataset.u; s.querySelectorAll('#re-urg button').forEach(x => x.setAttribute('aria-pressed', String(x.dataset.u === f.urg))); placePill($('#re-urg'), pillStill() ? 'snap' : 'live'); sync(); };
  $('#re-yaml-btn').onclick = () => {
    const box = $('#re-yaml-box'), y = $('#re-yaml'), btn = $('#re-yaml-btn');
    box.hidden = !box.hidden;
    btn.textContent = box.hidden ? 'View as YAML' : 'Hide YAML';
    if (!box.hidden) y.textContent = buildYaml();
  };
  $('#re-yaml-cp').onclick = e => { navigator.clipboard?.writeText(buildYaml()).catch(() => {}); saidIn(e.currentTarget, 'Copied'); };
  $('#re-save').onclick = () => {
    if (!validate()) return;
    const name = f.name.trim(), todo = f.todo.trim();   // plain text; escaped once, at render (B3)
    const fields = metric ? {scope: f.scope, field: f.metric, bt: f.metric === 'disk' ? 'disk' : 'cpu',
      sent: ['When', {t: metricLabel(f.metric)}, 'is above', {k: 'th', v: f.th, u: '%'}, 'for', {k: 'for', v: f.dur, u: 'min'}, 'on', {t: f.scope === 'All hosts' ? 'any host' : f.scope}, '.', '\n', 'Clears below', {k: 'clear', v: f.clear, u: '%'}, '.']}
      : logk ? {scope: f.q.host || 'All hosts', logq: {...f.q}, sent: logSent(f.q, f.n, f.win)} : {};
    if (isEdit){ Object.assign(existing, {name, urg: f.urg, todo, ...fields}); saveAlerts(); closeModal(); render(); toast(`Saved rule "${name}"`); return; }
    const id = slugId(name, rById, 'rule');
    RULES.push(draft ? {...existing, id, name, urg: f.urg, todo, ...fields} : {id, name, urg: f.urg, on: true, last: 'Never', fires: [], mins: 1, todo: todo || 'Inspect host metrics and recent logs.', ...fields});
    saveAlerts();
    closeModal({focus: `.arow[data-arg="${CSS.escape(id)}"]`}); AL.tab = 'rules'; AL.filter = 'all'; go('#/alerts/' + id); toast(`Created rule "${name}"`);
  };
  validate(); updateGuards(s);
}

