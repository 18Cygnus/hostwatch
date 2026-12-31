/* ───────── Incidents ───────── */
function incSeries(inc){
  const n = 72, d = inc.data;
  if (d.drop){ const s = []; for (let i = 0; i < n; i++){ s.push(60 + Math.sin(i) * 1.5); if (i >= 64) s[i] = 0; if (i >= 61 && i <= 63) s[i] = [41, 22, 8][i - 61]; } return s; }
  if (d.resolved){ const s = []; for (let i = 0; i < n; i++) s.push(i > 40 && i < 52 ? 12 + Math.sin(i) * 3 : 1.5 + Math.sin(i * 1.7)); return s; }
  return series(inc.id, n, d.end, d.spread, {rise: d.rise, waves: 1});
}
const sevOf = i => i.status === 'resolved' ? ['ok','Resolved'] : i.status === 'ack' ? ['ack','Acknowledged'] : i.sev === 'crit' ? ['crit','Critical'] : ['warn','Warning'];
const sevIcon = i => i.status === 'resolved' ? ICON.ok : ICON[i.sev];
const openIncidents = () => DEMO ? INC.filter(i => i.status === 'open').length : STORE.state.incidents?.counts.open ?? 0;
const incRows = () => DEMO ? INC : hubRows();
const incLabel = () => DEMO ? html`<span class="mono">${S.inc || ''}</span>` : hubLabel();
/* Incidents live in memory on the app clock. "7 min ago" is worked out from the opening time, so it moves with the
   clock, and Mute 1h ends by itself: the story and the inbox count it down, and when it runs out the timeline says so.
   Copies made by ?data= share one timeline array, so each gets its own (acting on one wrote into all of them). */
const MUTE_MS = 3600e3;
const clockAt = s => { const m = /^(\d\d):(\d\d)/.exec(s || ''); return m ? (m[1] * 3600 + m[2] * 60) * 1000 : null; };
const sinceText = ms => { const m = Math.floor(ms / 60000); return m < 1 ? 'just now' : m < 60 ? `${m} min ago` : m < 1440 ? `${Math.round(m / 60)} h ago` : `${Math.round(m / 1440)} d ago`; };
const incMuteLeft = i => { const m = Math.ceil((i.mutedUntil - appNow()) / 60000); return m >= 60 ? '1 h' : `${Math.max(1, m)} min`; };
const hhmm = ms => fmtT(ms).slice(0, 5);
function adoptIncident(i){
  i.tl = i.tl.slice(); i.openedAt = clockAt(i.at); i.mutedUntil = null;
  Object.defineProperty(i, 'ago', {enumerable: true, get: () => i.openedAt == null ? '' : sinceText(appNow() - i.openedAt)});
}
const muteHTML = (i, short) => i.mutedUntil && i.status !== 'resolved' ? html`<span class="inc-mute" title="Notifications muted until ${hhmm(i.mutedUntil)}">${I.belloff}${short ? html`<span class="sr">Muted, </span>` : 'Muted · '}<span class="num" data-inc-left="${i.id}">${incMuteLeft(i)}</span> left</span>` : '';
/* Once a second: a mute that ran out is written to the timeline and the page redraws; otherwise only the countdown and
   "ago" texts on screen change, in place, so nothing moves. */
function incClockTick(){
  const now = appNow(); let ended = false;
  INC.forEach(i => {
    if (i.mutedUntil == null || now < i.mutedUntil) return;
    i.tl.unshift([hhmm(i.mutedUntil), 'Mute ended, notifications are back on', 0]); i.mutedUntil = null; ended = true;
    toast(`Mute ended: ${i.title}`);
  });
  if (S.route !== 'incidents' || LIVE.state === 'loading') return;
  if (ended){ render(); return; }
  const by = new Map(incRows().map(i => [i.id, i])), put = (el, t) => { if (el.textContent !== t) el.textContent = t; };
  document.querySelectorAll('#view [data-inc-left]').forEach(el => { const i = by.get(el.dataset.incLeft); if (i?.mutedUntil) put(el, incMuteLeft(i)); });
  document.querySelectorAll('#view [data-inc-ago]').forEach(el => { const i = by.get(el.dataset.incAgo); if (i) put(el, i.ago); });
  document.querySelectorAll('#view [data-inc-opened]').forEach(el => { const i = by.get(el.dataset.incOpened); if (i) put(el, i.opened); });
}
setInterval(incClockTick, 1000);
const stepHTML = st => st.split(/`([^`]+)`/).map((t, i) => i % 2 ? html`<code>${t}</code>` : t);
function healthHTML(){
  const hs = HOSTS.filter(inScope), ok = hs.filter(h => h.status === 'ok').length, w = hs.filter(h => h.status === 'warn').length, c = hs.filter(h => h.status === 'crit').length;
  return html`<div class="health"><div class="row"><span>Fleet health</span><b class="num">${ok} of ${hs.filter(h => !h.paused).length} healthy</b></div>
    <div class="segbar"><div class="segs">${ok ? html`<i data-m="seg-ok" class="s-ok" style="flex:${ok}"></i>` : ''}${w ? html`<i data-m="seg-warn" class="s-warn" style="flex:${w}"></i>` : ''}${c ? html`<i data-m="seg-crit" class="s-crit" style="flex:${c}"></i>` : ''}</div></div>
    <div class="lg num"><span style="display:flex;align-items:center;gap:6px"><i class="sw s-ok"></i>${ok} healthy</span>${w ? html`<button data-act="tohost" data-arg="${hs.find(h => h.status === 'warn').id}"><i class="sw s-warn"></i>${w} warning</button>` : ''}${c ? html`<button data-act="tohost" data-arg="${hs.find(h => h.status === 'crit').id}"><i class="sw s-crit"></i>${c} down</button>` : ''}</div></div>`;
}
function incTabsHTML(count){
  const tabs = [['open','Open'],['ack','Acknowledged'],['resolved','Resolved']];
  return html`<div class="tabs">${tabs.map(t => html`<button class="btn" data-act="tab" data-arg="${t[0]}" aria-pressed="${S.tab === t[0]}">${t[1]}<span class="c num">${count(t[0])}</span></button>`)}</div>`;
}
function inboxRowHTML(i, where){
  const [cls, label] = sevOf(i);
  const back = i.back, when = i.opened == null ? html`<span data-inc-ago="${i.id}">${i.ago}</span>` : html`opened <span data-inc-opened="${i.id}">${i.opened}</span>`;
  return html`<button class="inc btn${back == null ? '' : ' was-open'}" data-act="inc" data-arg="${i.id}" ${i.id === S.inc && !isMobile() ? html`aria-current="true"` : ''} ${back == null ? '' : html`style="animation-delay:-${back}ms"`}><div class="t1">${sevIcon(i)}<span class="sev ${cls}">${label}</span><span>· ${when}</span>${i.held ? heldMark(i.held) : muteHTML(i, true)}</div><div class="ttl">${i.title}${nowSuffixHTML(i)}</div><div class="h">${where}</div></button>`;
}
function renderIncidents(){
  if (!DEMO) return hubIncidentsHTML();
  const scoped = INC.filter(i => inScope(byId(i.host)));
  const inTab = scoped.filter(i => i.status === S.tab);
  if (!inTab.find(i => i.id === S.inc)) S.inc = inTab[0]?.id || null;
  /* The URL names the incident on screen (B5): when a tab click or a scope change picks another one, the hash is
     rewritten in place, so reload, coming back to the section and a copied link open what you were looking at. */
  LAST.incidents = '#/incidents' + (S.inc ? '/' + S.inc : '');
  const want = mIncOpen || !isMobile() ? LAST.incidents : '#/incidents';
  if (location.hash !== want) history.replaceState(null, '', want);
  const inc = INC.find(i => i.id === S.inc);
  const hs = HOSTS.filter(inScope);
  let body;
  if (!inc) body = html`<div class="empty-page"><div class="empty-card"><h2>Nothing here right now</h2><p>${hs.length} hosts are reporting. Pick another tab to see the rest.</p></div></div>`;
  else {
    const h = byId(inc.host), W = 760, H = 130, s = incSeries(inc);
    const max = inc.data.drop ? 70 : inc.data.resolved ? 20 : 100, th = inc.threshold;
    const breachX = (() => { if (!th) return inc.data.drop ? 61 : null; const i = s.findIndex(v => v >= th); return i < 0 ? null : i; })();
    const [cls, label] = sevOf(inc), zone = inc.sev === 'crit' ? 'var(--crit)' : 'var(--warn)', checks = S.checks[inc.id] || [];
    body = html`<div class="doc">
      <div class="kicker"><span class="sevline ${cls}">${sevIcon(inc)}${label}</span><span>Opened ${inc.at} · <span data-inc-ago="${inc.id}">${inc.ago}</span></span>${muteHTML(inc)}</div>
      <h1>${inc.title}</h1><p class="lede">${inc.lede}</p>
      <div class="facts">
        <div class="fact"><div class="l">Host</div><div class="v"><button class="hostlink" data-act="tohost" data-arg="${h.id}">${h.id}${I.arrow}</button></div></div>
        <div class="fact"><div class="l">Address</div><div class="v mono">${h.ip}</div></div>
        <div class="fact"><div class="l">Where</div><div class="v">${h.region}</div></div>
        <div class="fact"><div class="l">Alert rule</div><div class="v"><button class="hostlink" data-act="incrule" data-arg="${inc.id}">Edit rule${I.arrow}</button></div></div></div>
      <div class="chart"><div class="row"><h3>${inc.metric}</h3><span class="note">${inc.note} · last 6 hours</span></div>
        <svg viewBox="0 0 ${W} ${H}" width="100%" height="${H}" preserveAspectRatio="none" aria-label="${inc.metric}">
          ${breachX != null && inc.status !== 'resolved' ? html`<rect data-m-fade x="${(breachX / (s.length - 1) * W).toFixed(0)}" y="0" width="${(W - breachX / (s.length - 1) * W).toFixed(0)}" height="${H}" style="fill:${zone};opacity:.08"/>` : ''}
          ${th ? html`<line data-m-fade x1="0" x2="${W}" y1="${(H - th / max * H).toFixed(0)}" y2="${(H - th / max * H).toFixed(0)}" style="stroke:${zone}" stroke-dasharray="4 4" vector-effect="non-scaling-stroke" opacity=".7"/>` : ''}
          <g class="draw"><path data-m="inc-area" d="${areaPath(s, W, H, max)}" style="fill:var(--text);opacity:.04"/>
          <path data-m="inc-line" d="${linePath(s, W, H, max)}" fill="none" style="stroke:var(--text)" stroke-width="1.75" vector-effect="non-scaling-stroke" stroke-linejoin="round"/></g></svg>
        <div class="xaxis mono"><span>08:00</span><span>09:30</span><span>11:00</span><span>12:30</span><span>now</span></div></div>
      <div class="cols">
        <div class="block"><h3>Runbook</h3>${inc.steps.map((st, i) => html`<button class="step btn" role="checkbox" aria-checked="${checks.includes(i)}" data-act="check" data-arg="${i}"><span class="box"><span class="n num">${i + 1}</span>${I.check}</span><span class="s">${stepHTML(st)}</span></button>`)}</div>
        <div class="block"><h3>Timeline</h3><div class="tl">${inc.tl.map(t => html`<div class="tli ${t[2] ? 'hot' : ''}"><time class="mono">${t[0]}</time>${t[1]}</div>`)}</div></div>
      </div></div>
      <div class="actbar"><span class="who">${inc.status === 'resolved' ? 'Closed. Kept for the weekly review.' : html`On call: <b>${TEAM.oncall || 'Unassigned'}</b> · ${checks.length} of ${inc.steps.length} steps done`}</span>
        <div class="btns">${inc.status !== 'resolved' ? html`<button class="sec-btn btn" data-act="incmute" data-arg="${inc.id}">${inc.mutedUntil ? 'Unmute' : 'Mute 1h'}</button>` : ''}${inc.status === 'open' ? html`<button class="sec-btn btn" data-act="move" data-arg="ack">Acknowledge</button>` : ''}${inc.status !== 'resolved' ? html`<button class="pri-btn btn" data-act="move" data-arg="resolved">Mark resolved</button>` : html`<button class="sec-btn btn" data-act="move" data-arg="open">Reopen</button>`}</div></div>`;
  }
  return html`<div class="split2${mIncOpen ? ' m-story' : ''}"><div class="ilist">${healthHTML()}
    ${incTabsHTML(status => scoped.filter(i => i.status === status).length)}
    <div class="inbox">${inTab.length ? inTab.map(i => inboxRowHTML(i, `${i.host} · ${byId(i.host)?.region.split(' · ')[0] || ''}`)) : html`<div class="none">Nothing here.</div>`}</div>
  </div><div class="story">${body}</div></div>`;
}

