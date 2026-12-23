
const DATASET = new URLSearchParams(location.search).get('data');
const DEV_DS = ['worst', 'one', 'empty', 'many'].includes(DATASET) ? DATASET : null;
(function applyDataset(){
  if (!DEMO || !DATASET || DATASET === 'demo') return;
  const base = HOSTS[0], mk = (id, group, status, extra = {}) => ({...base, id, group, status, role:'Kubernetes node', region:'Singapore · AWS', ...extra});
  const swapHosts = list => { const old = HOSTS.map(h => h.id); HOSTS.splice(0, HOSTS.length, ...list); INC.forEach((i, n) => { i.host = HOSTS[n % Math.max(1, HOSTS.length)]?.id; }); return old; };
  if (DATASET === 'worst'){
    swapHosts([
      mk('ip-10-120-34-217.ap-southeast-1.compute.internal', 'Kubernetes nodes · ap-southeast-1', 'crit', {cpu:null, mem:null, disk:null, load:null, net:null, alert:'No heartbeat since 13:55 WIB'}),
      mk('db', 'Production', 'warn', {role:'PostgreSQL 16', region:'Jakarta · Biznet Gio', alert:'Disk at 91%'}),
      mk('pg-analytics-replica-03-jkt', 'Production', 'warn', {role:'PostgreSQL 16 · replica', region:'Jakarta · Biznet Gio', alert:'Replication lag 4 min'}),
      mk('redis-sessions-01', 'Production', 'ok'),
      mk('dr-postgres-standby-sin-01', 'Disaster recovery (Singapore)', 'ok'),
      mk('ip-10-120-35-9.ap-southeast-1.compute.internal', 'Kubernetes nodes · ap-southeast-1', 'ok'),
      mk('edge-sg-01', 'Edge', 'ok'),
    ]);
    const open = INC.find(i => i.status === 'open');
    for (let n = 0; n < 125; n++) INC.push({...open, id:'inc-x' + n, status:'open', host:HOSTS[n % HOSTS.length].id});
    Object.assign(TEAM, {name:'Platform Reliability Engineering', oncall:'Aleksandra Wiśniewska-Kowalczyk', initials:'PR'});
  }
  if (DATASET === 'one'){
    swapHosts([mk('db-primary', 'Production', 'warn', {role:'PostgreSQL 16', region:'Jakarta · Biznet Gio', alert:'Disk at 91%'})]);
    INC.splice(1); INC[0].status = 'open';
    Object.assign(TEAM, {name:'Ops', oncall:'Jo', initials:'O'});
  }
  if (DATASET === 'empty'){
    swapHosts([]); INC.splice(0);
    Object.assign(TEAM, {name:'Ops team', oncall:'', initials:'OP'});
  }
  if (DATASET === 'many'){
    const groups = ['Production','Edge','Internal'], list = [];
    for (let n = 0; n < 1284; n++) list.push(mk(`node-${String(n + 1).padStart(4, '0')}`, groups[n % 3], n % 97 === 0 ? 'crit' : n % 13 === 0 ? 'warn' : 'ok'));
    swapHosts(list);
    const open = INC.find(i => i.status === 'open');
    for (let n = 0; n < 1281; n++) INC.push({...open, id:'inc-m' + n, status:'open', host:HOSTS[n].id});
  }
  HOSTS.forEach(h => { if (h.cpu == null) Object.assign(h, {noData: true, silentFor: '7 min', lastReport: '13:55:02'}); });
})();
if (DEMO) HOSTS.forEach(h => Object.assign(h, {name: h.id,
  diskHint: h.disk >= 85 ? '+1.2% a day · full in ~7 days' : h.disk >= 70 ? 'Steady' : 'Plenty of room',
  netHint: `peak ${fNum(h.peak ??= Math.round(h.net * 1.9))} Mb/s today`}));

