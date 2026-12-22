/* ───────── Dev only: worst-case data for the sidebar and Customize panel (break-ui). Active only with ?data=… in the URL. ───────── */
const DATASET = new URLSearchParams(location.search).get('data');
(function applyDataset(){
  if (!DATASET || DATASET === 'demo') return;
  const base = HOSTS[0], mk = (id, group, status, extra = {}) => ({...base, id, group, status, role:'Kubernetes node', region:'Singapore · AWS', ...extra});
  const swapHosts = list => { const old = HOSTS.map(h => h.id); HOSTS.splice(0, HOSTS.length, ...list); INC.forEach((i, n) => { i.host = HOSTS[n % Math.max(1, HOSTS.length)]?.id; }); return old; };
  if (DATASET === 'worst'){
    swapHosts([
      mk('ip-10-120-34-217.ap-southeast-1.compute.internal', 'Kubernetes nodes · ap-southeast-1', 'crit', {cpu:null, mem:null, disk:null, load:null, net:null, alert:'No heartbeat since 13:55 WIB'}),  // AWS private DNS, 48 chars
      mk('db', 'Production', 'warn', {role:'PostgreSQL 16', region:'Jakarta · Biznet Gio', alert:'Disk at 91%'}),                                              // two letters
      mk('pg-analytics-replica-03-jkt', 'Production', 'warn', {role:'PostgreSQL 16 · replica', region:'Jakarta · Biznet Gio', alert:'Replication lag 4 min'}),
      mk('redis-sessions-01', 'Production', 'ok'),
      mk('dr-postgres-standby-sin-01', 'Disaster recovery (Singapore)', 'ok'),
      mk('ip-10-120-35-9.ap-southeast-1.compute.internal', 'Kubernetes nodes · ap-southeast-1', 'ok'),
      mk('edge-sg-01', 'Edge', 'ok'),
    ]);
    const open = INC.find(i => i.status === 'open');
    for (let n = 0; n < 125; n++) INC.push({...open, id:'inc-x' + n, status:'open', host:HOSTS[n % HOSTS.length].id});  // an alert storm: 128 open
    Object.assign(TEAM, {name:'Platform Reliability Engineering', oncall:'Aleksandra Wiśniewska-Kowalczyk', initials:'PR'});
  }
  if (DATASET === 'one'){
    swapHosts([mk('db-primary', 'Production', 'warn', {role:'PostgreSQL 16', region:'Jakarta · Biznet Gio', alert:'Disk at 91%'})]);
    INC.splice(1); INC[0].status = 'open';
    Object.assign(TEAM, {name:'Ops', oncall:'Jo', initials:'O'});
  }
  if (DATASET === 'empty'){
    swapHosts([]); INC.splice(0);
    Object.assign(TEAM, {name:'Ops team', oncall:'', initials:'OP'});  // nobody on call
  }
  if (DATASET === 'many'){
    const groups = ['Production','Edge','Internal'], list = [];
    for (let n = 0; n < 1284; n++) list.push(mk(`node-${String(n + 1).padStart(4, '0')}`, groups[n % 3], n % 97 === 0 ? 'crit' : n % 13 === 0 ? 'warn' : 'ok'));
    swapHosts(list);
    const open = INC.find(i => i.status === 'open');
    for (let n = 0; n < 1281; n++) INC.push({...open, id:'inc-m' + n, status:'open', host:HOSTS[n].id});
  }
})();

