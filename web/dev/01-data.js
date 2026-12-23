DEMO = new URLSearchParams(location.search).get('data') !== 'hub';
PENDING.clear();
APP_T0 = (14 * 3600 + 9 * 60 + 32) * 1000;
const REAL_T0 = Date.now();
appNow = () => ROOT.classList.contains('still') ? APP_T0 : APP_T0 + (Date.now() - REAL_T0);
if (DEMO){
  HOSTS.push(...[
  {id:'api-prod-01', group:'Production', role:'API · Node 22', region:'Jakarta · Biznet Gio', ip:'103.28.14.21', os:'Ubuntu 24.04', cores:8, ram:16, cpu:42, mem:61, disk:48, load:1.84, net:38, uptime:'41d 6h', status:'ok'},
  {id:'api-prod-02', group:'Production', role:'API · Node 22', region:'Jakarta · Biznet Gio', ip:'103.28.14.22', os:'Ubuntu 24.04', cores:8, ram:16, cpu:38, mem:58, disk:47, load:1.52, net:35, uptime:'41d 6h', status:'ok'},
  {id:'db-primary', group:'Production', role:'PostgreSQL 16', region:'Jakarta · Biznet Gio', ip:'103.28.14.40', os:'Ubuntu 24.04', cores:16, ram:64, cpu:67, mem:82, disk:91, load:5.10, net:64, uptime:'88d 2h', status:'warn', alert:'Disk at 91%, full in about 7 days'},
  {id:'db-replica', group:'Production', role:'PostgreSQL 16 · replica', region:'Jakarta · Biznet Gio', ip:'103.28.14.41', os:'Ubuntu 24.04', cores:16, ram:64, cpu:24, mem:64, disk:74, load:0.92, net:22, uptime:'88d 2h', status:'ok'},
  {id:'worker-queue', group:'Production', role:'BullMQ workers', region:'Jakarta · Biznet Gio', ip:'103.28.14.55', os:'Ubuntu 24.04', cores:8, ram:16, cpu:91, mem:71, disk:33, load:7.62, net:18, uptime:'12d 19h', status:'warn', alert:'CPU above 85% for 18 minutes'},
  {id:'redis-cache', group:'Production', role:'Redis 7', region:'Jakarta · Biznet Gio', ip:'103.28.14.60', os:'Ubuntu 24.04', cores:4, ram:32, cpu:12, mem:76, disk:21, load:0.31, net:41, uptime:'120d 4h', status:'ok'},
  {id:'edge-sg-01', group:'Edge', role:'Caddy edge proxy', region:'Singapore · Oracle', ip:'152.69.211.4', os:'Oracle Linux 9', cores:4, ram:24, cpu:29, mem:40, disk:26, load:0.88, net:156, uptime:'23d 11h', status:'ok'},
  {id:'edge-sg-02', group:'Edge', role:'Caddy edge proxy', region:'Singapore · Oracle', ip:'152.69.211.9', os:'Oracle Linux 9', cores:4, ram:24, cpu:null, mem:null, disk:null, load:null, net:null, uptime:'—', status:'crit', alert:'No heartbeat since 13:55 WIB'},
  {id:'ci-runner', group:'Internal', role:'GitHub Actions runner', region:'Jakarta · IDCloudHost', ip:'103.56.148.12', os:'Debian 12', cores:8, ram:16, cpu:55, mem:49, disk:67, load:2.40, net:12, uptime:'6d 3h', status:'ok'},
  {id:'monitoring', group:'Internal', role:'Prometheus + Loki', region:'Jakarta · IDCloudHost', ip:'103.56.148.15', os:'Debian 12', cores:4, ram:8, cpu:18, mem:53, disk:62, load:0.74, net:9, uptime:'64d 8h', status:'ok'},
  {id:'staging', group:'Internal', role:'Staging stack', region:'Jakarta · IDCloudHost', ip:'103.56.148.20', os:'Ubuntu 24.04', cores:4, ram:8, cpu:9, mem:37, disk:44, load:0.22, net:3, uptime:'2d 21h', status:'ok'},
  {id:'backup-nas', group:'Internal', role:'Restic backup target', region:'Bandung · On-prem', ip:'10.20.0.8', os:'TrueNAS SCALE', cores:4, ram:32, cpu:6, mem:31, disk:78, load:0.18, net:2, uptime:'203d 1h', status:'ok'},
]);
  Object.assign(HOSTS.find(h => h.cpu == null), {noData: true, silentFor: '7 min', lastReport: '13:55:02'});
  Object.assign(PROCS, {
  'PostgreSQL 16':[['postgres: autovacuum worker','postgres',21.4,'1.2 GB'],['postgres: checkpointer','postgres',9.8,'3.1 GB'],['postgres: app_rw SELECT','postgres',8.1,'412 MB'],['pgbouncer','pgbouncer',3.2,'96 MB'],['node_exporter','prometheus',0.4,'22 MB']],
  'BullMQ workers':[['node worker.js --q=email','app',38.2,'812 MB'],['node worker.js --q=export','app',31.7,'1.4 GB'],['node worker.js --q=webhook','app',14.9,'544 MB'],['dockerd','root',2.1,'188 MB'],['node_exporter','prometheus',0.3,'21 MB']],
});
  DEFAULT_PROCS.push(...[['node dist/server.js','app',18.6,'684 MB'],['nginx: worker process','www-data',6.2,'48 MB'],['dockerd','root',3.4,'172 MB'],['systemd-journald','root',0.9,'64 MB'],['node_exporter','prometheus',0.4,'22 MB']]);
  Object.assign(EVENTS, {
  'db-primary':[['crit','14:02','Disk /var/lib/postgresql crossed 90%'],['warn','11:40','Autovacuum on orders ran 38 min'],['ok','09:15','WAL archive to backup-nas succeeded'],['ok','03:00','Nightly pg_dump finished · 18.4 GB']],
  'worker-queue':[['warn','13:51','CPU above 85% for 18 min'],['warn','13:47','Queue export depth 4,210 jobs'],['ok','08:30','Deploy v2.31.0 by Dimas P.']],
  'edge-sg-02':[['crit','13:55','No heartbeat · last seen 13:55 WIB'],['warn','13:53','Packet loss 34% from Jakarta probe'],['ok','02:10','Certificate renewed for api.tokokita.id']],
});
  DEFAULT_EVENTS.push(...[['ok','12:20','Deploy v2.31.0 rolled out'],['ok','08:30','Package updates applied · 14 packages'],['ok','03:00','Restic snapshot uploaded']]);
  RECENT.push(...[
  ['14:09:31','CRIT','edge-sg-02','heartbeat missed 14 times (7m 00s) · probe jkt-1 timeout'],
  ['14:09:12','WARN','worker-queue','load15 7.62 > 6.00 on 8 cores'],
  ['14:08:58','INFO','api-prod-01','GET /v1/orders p95 182ms (baseline 160ms)'],
  ['14:08:40','WARN','db-primary','/var/lib/postgresql 91.2% used · 18.1 GB free'],
  ['14:08:02','OK','ci-runner','job build-web #4821 finished in 3m 12s'],
  ['14:07:44','INFO','redis-cache','evicted_keys +312 in 60s (maxmemory-policy allkeys-lru)'],
]);
  INC.push(...[
  {id:'inc-1', sev:'crit', status:'open', host:'edge-sg-02', title:'edge-sg-02 stopped reporting', ago:'7 min ago', at:'14:02 WIB',
   lede:'No heartbeat from edge-sg-02 for 7 minutes. Traffic for api.tokokita.id is now served by edge-sg-01 alone, which sits at 29% CPU and can absorb it for now.',
   metric:'Heartbeats per minute', threshold:null, data:{drop:true}, note:'Expected 60 / min',
   steps:['Open the Oracle Cloud console and check the instance state','Ping `152.69.211.9` from edge-sg-01 to rule out the Jakarta probe','If the instance is stopped, start it; if it runs, reboot from the console','Confirm Caddy is serving and the probe turns green'],
   tl:[['14:09','Paged Dimas P. (on call)',1],['14:02','Incident opened: 3 missed heartbeats',1],['13:53','Packet loss 34% from probe jkt-1'],['13:40','Last config push: Caddy 2.9.1 reload']]},
  {id:'inc-2', sev:'warn', status:'open', host:'db-primary', title:'Database disk at 91% and rising', ago:'1 h ago', at:'13:04 WIB',
   lede:'The data volume on db-primary crossed 90%. It grows about 1.2% a day, so it fills in roughly 7 days. Most of the growth is WAL archives waiting to ship to backup-nas.',
   metric:'Disk used · /var/lib/postgresql', threshold:85, data:{end:91.2, spread:0.6, rise:9}, note:'Alert at 85%',
   steps:['Check WAL archive lag with `pg_stat_archiver`','Confirm backup-nas has room (78% used)','Remove archived WAL older than 7 days','Plan a volume resize from 500 GB to 750 GB'],
   tl:[['13:04','Crossed 90% (critical line at 95%)',1],['11:40','Autovacuum on orders ran 38 min'],['Mon','Crossed 85% alert line']]},
  {id:'inc-3', sev:'warn', status:'open', host:'worker-queue', title:'Workers pegged above 85% CPU', ago:'18 min ago', at:'13:51 WIB',
   lede:'worker-queue has run above 85% CPU for 18 minutes. The export queue holds 4,210 jobs, about 3× a normal afternoon, after the 08:30 deploy of v2.31.0.',
   metric:'CPU · worker-queue', threshold:85, data:{end:91, spread:5, rise:30}, note:'Alert at 85%',
   steps:['Look at the export queue in Bull Board for one large tenant','Scale the export workers from 2 to 4','If it keeps climbing, roll back to v2.30.4'],
   tl:[['13:51','Incident opened',1],['13:47','Export queue depth 4,210'],['08:30','Deploy v2.31.0 by Dimas P.']]},
  {id:'inc-4', sev:'warn', status:'ack', host:'redis-cache', title:'Redis evicting keys under memory pressure', ago:'2 h ago', at:'12:10 WIB',
   lede:'redis-cache is at 76% memory and evicting about 300 keys a minute. Sari acknowledged it and is watching the hit rate, which still sits at 97%.',
   metric:'Memory · redis-cache', threshold:85, data:{end:76, spread:2, rise:8}, note:'Alert at 85%',
   steps:['Check the hit rate stays above 95%','Find the biggest keys with `redis-cli --bigkeys`'],
   tl:[['12:24','Acknowledged by Sari W.',1],['12:10','Incident opened']]},
  {id:'inc-5', sev:'ok', status:'resolved', host:'api-prod-02', title:'API 5xx rate reached 3.4%', ago:'2 h ago', at:'11:52 WIB',
   lede:'api-prod-02 returned 3.4% errors for 6 minutes while a connection pool drained. A restart of the service cleared it and the rate is back under 0.1%.',
   metric:'5xx rate · api-prod-02', threshold:null, data:{resolved:true}, note:'Back under 0.1%',
   steps:['Restart the API service','Confirm the error rate is back to baseline'],
   tl:[['12:04','Resolved by Dimas P.',1],['11:58','Service restarted'],['11:52','Incident opened',1]]},
]);
  Object.assign(TEAM, {name:'Ops team', oncall:'Dimas P.', initials:'OP'});
  Object.assign(S, {inc: 'inc-1', check: 'edge-sg-02'});
  Object.assign(LAST, {incidents: '#/incidents/inc-1', uptime: '#/uptime/edge-sg-02'});
  HUB_VERSION = '0.4';
  SAMPLE_HOST = 'db-primary';
  RECENT_SPAN = 'last 2 minutes';
  ZONE = 'WIB';
  HOVER = new URLSearchParams(location.search).get('hover');
}
