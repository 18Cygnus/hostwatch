INC.forEach(adoptIncident);
if (DEMO) CHECKS.push(...[
  {id:'api-health', name:'API health', type:'HTTP', target:'https://api.tokokita.id/health', host:'api-prod-01', group:'Production', every:'30 s', ms:142, sg:168, up:'99.98%', last:'12 s ago', st:'ok', fail:[], part:[41], spike:[30]},
  {id:'storefront', name:'Storefront', type:'HTTP', target:'https://tokokita.id', host:null, group:'Production', every:'60 s', ms:318, sg:352, up:'99.95%', last:'12 s ago', st:'ok', fail:[], part:[12, 63], spike:[]},
  {id:'pg-primary', name:'Postgres primary', type:'TCP', target:'db-primary:5432', host:'db-primary', group:'Production', every:'30 s', ms:4, sg:31, up:'100%', last:'30 s ago', st:'ok', fail:[], part:[], spike:[]},
  {id:'edge-sg-02', name:'edge-sg-02', type:'Ping', target:'152.69.211.9', host:'edge-sg-02', group:'Edge', every:'30 s', ms:null, sg:null, up:'97.21%', last:'7 min', st:'crit', fail:[0], part:[1], spike:[]},
  {id:'edge-sg-01', name:'edge-sg-01', type:'Ping', target:'152.69.211.4', host:'edge-sg-01', group:'Edge', every:'30 s', ms:44, sg:21, up:'99.99%', last:'30 s ago', st:'ok', fail:[], part:[], spike:[]},
  {id:'grafana', name:'Grafana', type:'HTTP', target:'https://grafana.home.lab', host:'monitoring', group:'Internal', every:'60 s', ms:88, sg:116, up:'99.90%', last:'1 min ago', st:'ok', fail:[], part:[5], spike:[]},
  {id:'nas-ssh', name:'backup-nas SSH', type:'TCP', target:'backup-nas:22', host:'backup-nas', group:'Internal', every:'60 s', ms:9, sg:37, up:'99.40%', last:'1 min ago', st:'warn', fail:[], part:[22, 23, 47], spike:[36, 37, 38]},
]);


(function applyCheckDataset(){
  if (!DEMO || !DEV_DS) return;
  const base = {type:'HTTP', host:null, group:'Production', every:'60 s', ms:120, sg:140, up:'99.95%', last:'12 s ago', st:'ok', fail:[], part:[], spike:[]};
  const mk = (o) => ({...base, ...o});
  let list = [];
  if (DATASET === 'worst') list = [
    mk({id:'portal', name:'Customer portal (Jakarta, behind Cloudflare)', target:'https://portal.northwind-industries-holdings.example.com/api/v2/health?deep=true&region=ap-southeast-3', group:'External', every:'30 s', ms:12480, sg:9310, up:'99.987%', st:'warn', part:[0,1,2,3,6,9,13,20,33,47,61,75,88], spike:[3,4,5,12,13,30,31,32,33,34]}),
    mk({id:'db', name:'db', type:'TCP', target:'db:5432', host:'db', ms:1, sg:23, up:'100%'}),
    mk({id:'k8s-node', name:'ip-10-120-34-217.ap-southeast-1.compute.internal', type:'Ping', target:'10.120.34.217', host:'ip-10-120-34-217.ap-southeast-1.compute.internal', group:'Kubernetes nodes · ap-southeast-1', every:'30 s', ms:null, sg:null, up:'0%', last:'never replied', st:'crit', fail:Array.from({length:90}, (_, i) => i)}),
    mk({id:'v6', name:'edge-sg-01 (IPv6)', type:'Ping', target:'2406:da18:77d:5c00:1c2b:8f9e:4d3a:91f7', host:'edge-sg-01', group:'Edge', every:'30 s', ms:18, sg:4, up:'99.99%'}),
    mk({id:'qris', name:'Pembayaran QRIS (Midtrans)', target:'https://api.midtrans.com/v2/ping', group:'External', ms:342, sg:288, up:'99.31%', st:'warn', part:[2,3,4,5,6,7,8]}),
    mk({id:'new', name:'Status page (added today)', target:'https://status.example.com', group:'External', ms:96, sg:110, up:'100%', last:'4 s ago', since:300}),
    mk({id:'dr', name:'dr-postgres-standby-sin-01', type:'TCP', target:'10.140.2.17:5432', host:'dr-postgres-standby-sin-01', group:'Disaster recovery (Singapore)', ms:31, sg:2, up:'99.999%'}),
    mk({id:'gone', name:'Old Grafana (host removed)', target:'https://grafana-old.home.lab', host:'grafana-old', group:'Internal', ms:88, sg:91}),
  ];
  if (DATASET === 'one') list = [mk({id:'only', name:'db-primary', type:'TCP', target:'db-primary:5432', host:'db-primary', ms:4, sg:31, up:'100%'})];
  if (DATASET === 'many'){
    const types = ['HTTP', 'TCP', 'Ping'], groups = ['Production', 'Edge', 'Internal'];
    for (let n = 0; n < 240; n++){ const h = HOSTS[n % HOSTS.length]; list.push(mk({id:'c' + n, name:`${h.id} ${types[n % 3]}`, type:types[n % 3], target:types[n % 3] === 'HTTP' ? `https://${h.id}.internal/health` : `${h.id}:${n % 3 === 1 ? 22 : 0}`, host:h.id, group:groups[n % 3], st:n % 41 === 0 ? 'crit' : n % 17 === 0 ? 'warn' : 'ok', ms:n % 41 === 0 ? null : 20 + n % 200, sg:30 + n % 150, part:n % 9 ? [] : [n % 90]})); }
  }
  CHECKS.splice(0, CHECKS.length, ...list);
  S.check = CHECKS[0]?.id || null;
})();
