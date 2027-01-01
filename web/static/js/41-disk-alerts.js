const diskPop = document.createElement('div');
diskPop.className = 'dkm'; diskPop.tabIndex = -1; diskPop.hidden = true;
diskPop.setAttribute('role', 'dialog');
document.body.append(diskPop);
const DPOP = {host: null, order: [], busy: new Set()};
const diskBellNow = () => document.querySelector('#view [data-act=diskbell]');
function diskBell(h, d){
  if (DEMO || !d) return '';
  const off = d.off || d.quiet;
  return html`<button class="dk-bell btn${off ? ' off' : ''}" data-act="diskbell" aria-haspopup="dialog" aria-expanded="${DPOP.host === h.id}" aria-label="Disk alerts, ${off ? 'off' : 'on'} for ${h.allDisks.length > 1 ? d.name : 'this disk'}">${off ? I.belloff : I.bell}</button>`;
}
const diskAlertOpen = (host, mount) => (STORE.state.incidents?.items ?? []).find(i => i.host?.id === host && i.mount === mount && i.status !== 'resolved');
function popDisks(h){
  const gone = h.unwatched.filter(mount => !h.allDisks.some(d => d.mount === mount)).map(mount => ({mount, name: shortMount(mount), off: true, gone: true, total: 0}));
  return [...h.allDisks, ...gone];
}
function diskSaidNow(h, d){
  if (d.quiet) return 'From the file manager';
  if (d.gone) return 'Not reported now';
  const open = !d.off && diskAlertOpen(h.id, d.mount);
  return `${d.pct}% used${open ? ` · alert open for ${durationText(hubNow() - Date.parse(open.opened_at))}` : ''}`;
}
function diskConsequence(h, disks){
  if (!CAN_WRITE) return 'Only an admin can change this.';
  const open = disks.filter(d => !d.off && diskAlertOpen(h.id, d.mount)), many = disks.length > 1;
  if (open.length > 1) return 'Turning off a disk with an open alert also closes that alert, with no recovery message.';
  if (open.length) return `Turning it off for ${many ? open[0].name : 'this disk'} also closes the open alert, with no recovery message.`;
  return many ? 'Off: no disk rule watches that disk. The others stay watched.' : 'Off: no disk rule watches this disk. Other servers stay watched.';
}
function diskSwitchHTML(h, d){
  const said = diskSaidNow(h, d), who = html`<span><b title="${d.mount}">${d.name}</b><small>${said}</small></span>`;
  if (d.quiet) return html`<div class="sw-r" data-mount="${d.mount}">${who}${diskGuide('Get alerts')}</div>`;
  if (!CAN_WRITE) return html`<div class="sw-r" data-mount="${d.mount}">${who}<span class="word">${d.off ? 'Off' : 'On'}</span></div>`;
  return html`<button class="sw-r btn" role="switch" aria-checked="${!d.off}" data-act="diskswitch" data-arg="${d.mount}" data-mount="${d.mount}" aria-label="Alerts for ${d.name}, ${said}" aria-describedby="dkm-said">${who}<span class="a-sw" aria-hidden="true"><i></i></span></button>`;
}
function paintDiskPop(){
  const h = byId(DPOP.host), bell = h && S.route === 'overview' && S.host === h.id && diskBellNow();
  if (!bell) return closeDiskPop();
  const disks = popDisks(h);
  DPOP.order.push(...disks.map(d => d.mount).filter(mount => !DPOP.order.includes(mount)));
  disks.sort((a, b) => DPOP.order.indexOf(a.mount) - DPOP.order.indexOf(b.mount));
  const rows = `${CAN_WRITE} ${JSON.stringify(disks.map(d => d.mount))}`;
  const row = mount => diskPop.querySelector(`[data-mount="${CSS.escape(mount)}"]`);
  if (diskPop.dataset.rows !== rows){
    const focused = diskPop.contains(document.activeElement) && document.activeElement.dataset.mount;
    setHTML(diskPop, html`<h3>Disk alerts</h3><div class="sw-l">${disks.map(d => diskSwitchHTML(h, d))}</div><p id="dkm-said"></p>`);
    diskPop.dataset.rows = rows;
    if (focused) row(focused)?.focus({preventScroll: true});
  } else for (const d of disks){
    const el = row(d.mount), said = diskSaidNow(h, d), word = el.querySelector('.word');
    el.querySelector('small').textContent = said;
    if (word) word.textContent = d.off ? 'Off' : 'On';
    if (el.matches('[role=switch]')){ el.setAttribute('aria-checked', String(!d.off)); el.setAttribute('aria-label', `Alerts for ${d.name}, ${said}`); }
  }
  diskPop.setAttribute('aria-label', `Disk alerts on ${h.name}`);
  diskPop.querySelector('p').textContent = diskConsequence(h, disks);
  bell.setAttribute('aria-expanded', 'true');
  placeDiskPop(bell);
  syncReadOnly();
  placeToasts();
}
function placeDiskPop(bell){
  const at = bell.getBoundingClientRect(), end = innerHeight - (document.querySelector('.mnav')?.offsetHeight ?? 0);
  const left = Math.max(8, Math.min(at.left, innerWidth - diskPop.offsetWidth - 14));
  diskPop.style.left = `${left}px`;
  diskPop.style.top = `${Math.max(8, Math.min(at.bottom + 6, end - diskPop.offsetHeight - 8))}px`;
  diskPop.style.transformOrigin = `${at.left + at.width / 2 - left}px 0`;
}
function openDiskPop(){
  const h = byId(S.host), shown = shownDisk(h)?.mount;
  const first = d => d.mount === shown ? 2 : !d.off && diskAlertOpen(h.id, d.mount) ? 1 : 0;
  Object.assign(DPOP, {host: h.id, order: popDisks(h).sort((a, b) => first(b) - first(a) || b.total - a.total).map(d => d.mount)});
  diskPop.dataset.rows = '';
  diskPop.hidden = false;
  paintDiskPop();
  if (!pillStill()) diskPop.animate([{opacity: 0, transform: 'scale(.97)'}, {opacity: 1, transform: 'none'}], {duration: 150, easing: 'cubic-bezier(0.23, 1, 0.32, 1)'});
  (diskPop.querySelector('[role=switch]') ?? diskPop).focus({preventScroll: true});
}
function closeDiskPop(back = false){
  if (diskPop.hidden) return;
  diskPop.hidden = true;
  DPOP.host = null;
  const bell = diskBellNow();
  bell?.setAttribute('aria-expanded', 'false');
  placeToasts();
  if (back) bell?.focus({preventScroll: true});
}
function keepDiskPop(){ if (!diskPop.hidden) paintDiskPop(); }

async function foldClosedAlert(host, mount){
  const open = diskAlertOpen(host, mount), link = open && document.querySelector(`#view .inc-link[data-arg="${open.id}"]`);
  const {incidents} = STORE.state;
  if (incidents) incidents.items = incidents.items.filter(i => i.host?.id !== host || i.mount !== mount);
  if (link && !pillStill()){
    holdDrawing(220);
    link.animate([{height: `${link.offsetHeight}px`, opacity: 1}, {height: 0, minHeight: 0, paddingBlock: 0, marginBottom: 0, opacity: 0}],
      {duration: 200, easing: 'cubic-bezier(0.23, 1, 0.32, 1)', fill: 'forwards'});
    await new Promise(done => setTimeout(done, 200));
  }
}
async function diskTurnedOn(host, mount, word){
  const h = STORE.state.hosts.get(host), used = h.latest?.disks?.find(d => d.mount === mount)?.used_pct;
  const rules = await pages(hubGet, '/alert-rules').catch(() => []);
  const over = rules.some(r => r.enabled && r.urgency !== 'log' && r.kind === 'metric_threshold' && r.params.metric === 'disk' && ruleCovers(r.scope, h) && used > r.params.threshold);
  return `Alerts on for ${word}.${over ? ` It is ${asDf(used)}% full, so a new alert will open.` : ''}`;
}
async function setDiskAlerts(host, mount, alerts){
  const key = `${host} ${mount}`, h = byId(host);
  if (readOnly() || DPOP.busy.has(key) || !h) return;
  DPOP.busy.add(key);
  const word = popDisks(h).length > 1 ? popDisks(h).find(d => d.mount === mount)?.name ?? shortMount(mount) : 'this disk';
  const keep = on => {
    const now = STORE.state.hosts.get(host); if (!now) return;
    const others = (now.alerts_off_mounts ?? []).filter(m => m !== mount);
    STORE.state.hosts.set(host, {...now, alerts_off_mounts: on ? others : [...others, mount]}); paintStore();
  };
  keep(alerts);
  try {
    const made = await STORE.request('PUT', `/hosts/${host}/disk-alerts`, {mount, alerts});
    if (made.closed_incidents) await foldClosedAlert(host, mount);
    paintStore(); render();
    STORE.refresh(['hosts', 'events', 'incidents']).then(() => STORE.pull(['all']));
    if (alerts) toast(await diskTurnedOn(host, mount, word), {duration: 8000});
    else toast(`Alerts off for ${word}.${made.closed_incidents ? ' Its open alert is closed, with no recovery message.' : ''}`,
      {duration: 8000, action: 'Undo', onAction: () => setDiskAlerts(host, mount, true)});
  } catch (error) {
    keep(!alerts);
    showError(error);
  }
  DPOP.busy.delete(key);
}

Object.assign(ACT, {
  diskbell: () => diskPop.hidden ? openDiskPop() : closeDiskPop(true),
  diskswitch: mount => setDiskAlerts(DPOP.host, mount, diskPop.querySelector(`[data-mount="${CSS.escape(mount)}"]`).getAttribute('aria-checked') !== 'true'),
});
document.addEventListener('pointerdown', e => { if (!diskPop.hidden && !diskPop.contains(e.target) && !e.target.closest?.('[data-act=diskbell], #toasts')) closeDiskPop(); });
addEventListener('hashchange', () => closeDiskPop());
addEventListener('resize', keepDiskPop);
addEventListener('scroll', e => { if (!diskPop.hidden && !diskPop.contains(e.target)) paintDiskPop(); }, true);
document.addEventListener('keydown', e => {
  if (diskPop.hidden) return;
  if (e.key === 'Escape'){ e.preventDefault(); e.stopImmediatePropagation(); closeDiskPop(true); return; }
  if (!diskPop.contains(e.target) || e.metaKey || e.ctrlKey) return;
  e.stopImmediatePropagation();
  if (!['Tab', 'ArrowDown', 'ArrowUp'].includes(e.key)) return;
  e.preventDefault();
  const stops = [...diskPop.querySelectorAll('button, a')];
  if (!stops.length) return closeDiskPop(true);
  const step = e.key === 'ArrowUp' || e.shiftKey ? -1 : 1;
  stops.at((stops.indexOf(document.activeElement) + step) % stops.length).focus();
}, true);
