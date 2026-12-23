function btSeries(kind){
  const r = rng('bt-' + kind), n = 168, keys = kind === 'disk'
    ? [[0, 71], [40, 74], [44, 84], [50, 92.5], [58, 91], [61, 76], [100, 80], [140, 85], [152, 88.5], [158, 91.6], [167, 91]]
    : [[0, 48], [30, 52], [38, 88], [41, 55], [70, 50], [86, 89], [90, 60], [120, 58], [134, 92], [137, 57], [160, 70], [164, 90], [167, 91]];
  const at = i => { for (let k = 0; k < keys.length - 1; k++){ const [a, va] = keys[k], [b, vb] = keys[k + 1]; if (i >= a && i <= b) return va + (vb - va) * (i - a) / (b - a); } return keys.at(-1)[1]; };
  return Array.from({length: n}, (_, i) => Math.max(0, Math.min(100, at(i) + (r() - .5) * (kind === 'disk' ? 1.2 : 6))));
}
if (DEMO){
  Object.assign(BT, {disk: btSeries('disk'), cpu: btSeries('cpu')});
  RULES.push(...[
  {id: 'host-offline', name: 'Host offline', urg: 'wake', on: true, scope: 'All hosts', st: 'firing', since: 'edge-sg-02 · 7 min', last: '7 min ago', fires: [27],
    sent: ['No data from the agent for', {k: 'for', v: 3, u: 'min'}, 'on', {t: 'any host'}], todo: 'Check whether the host itself is up (provider console, ping). If it is, the agent stopped: `systemctl status hostwatch-agent`.'},
  {id: 'check-failing', name: 'Uptime check failing', urg: 'wake', on: true, scope: 'All checks', st: 'ok', last: '7 min ago', fires: [9, 27],
    sent: [{k: 'fails', v: 2, u: 'failed checks'}, 'in a row · recovers after', {k: 'passes', v: 2, u: 'passes'}], todo: 'Open the check in Uptime checks: the probe results say whether it is DNS, TLS, a timeout or the app answering an error.'},
  {id: 'disk-fill', name: 'Disk will fill', urg: 'wake', on: true, scope: 'All hosts', st: 'ok', last: 'Never', fires: [], safety: true,
    sent: ['Full within', {k: 'within', v: 4, u: 'h'}, 'at the current rate, only once it is above', {k: 'floor', v: 70, u: '%'}], todo: 'Something is writing fast. Find it with `du -xh / --max-depth=2 | sort -h | tail`; runaway logs and dumps are the usual cause.'},
  {id: 'drive', name: 'Drive or RAID failing', urg: 'wake', on: true, scope: '3 hosts', st: 'ok', last: 'Never', fires: [], safety: true,
    sent: [{t: 'SMART failed'}, ',', {t: 'media errors'}, 'or', {t: 'array degraded'}], todo: 'Do not reboot. Check `smartctl -a` or `zpool status`, make sure the last backup is good, then replace the drive.'},
  {id: 'backup', name: 'Backup missed twice', urg: 'wake', on: true, scope: 'backup-nas', st: 'ok', last: '18 days ago', fires: [], safety: true,
    sent: ['No ping from', {t: 'nightly-restic'}, 'for', {k: 'runs', v: 2, u: 'runs'}], todo: 'Run the job by hand and read its output: `systemctl start restic-backup && journalctl -u restic-backup -n 50`.'},
  {id: 'disk-full', name: 'Disk almost full', urg: 'today', on: true, scope: 'All hosts', last: '12 min ago', fires: [8, 9, 26, 27], bt: 'disk', field: 'disk', mins: 12,
    sent: ['When', {t: 'disk used'}, 'is above', {k: 'th', v: 90, u: '%'}, 'for', {k: 'for', v: 2, u: 'min'}, 'on', {t: 'any host'}, '.', '\n', 'Clears below', {k: 'clear', v: 80, u: '%'}, '.'],
    todo: 'Find what grew: `du -xh /var | sort -h | tail`. Old Postgres WAL and container logs are the usual cause.'},
  {id: 'tls', name: 'TLS certificate expiring', urg: 'today', on: true, scope: '5 HTTPS checks', st: 'ok', last: '41 days ago', fires: [], safety: true,
    sent: ['Under', {k: 'days', v: 14, u: 'days'}, 'left on any checked certificate'], todo: 'Renewal is usually automatic. If it is not happening, check the ACME client log (Caddy, certbot) on the host that serves it.'},
  {id: 'restarts', name: 'Container restart loop', urg: 'today', on: true, scope: 'All hosts', st: 'pending', badge: 'Flapping', last: '2 h ago', fires: [2, 5, 6, 9, 13, 14, 17, 21, 25],
    sent: [{k: 'n', v: 3, u: 'restarts'}, 'in', {k: 'win', v: 10, u: 'min'}, '· clears after', {k: 'quiet', v: 10, u: 'quiet min'}], todo: 'Read the container’s last lines in Logs before it restarts again: `docker logs --tail 50 <name>`.'},
  {id: 'oom', name: 'Out-of-memory kill', urg: 'today', on: true, scope: 'All hosts', st: 'ok', mute: (15 * 3600 + 9 * 60) * 1000, last: '1 h ago', fires: [24],
    sent: ['Any OOM kill in the last', {k: 'win', v: 30, u: 'min'}], todo: 'See which process was killed with `journalctl -k | grep -i oom`, then give it a memory limit or the host more RAM.'},
  {id: 'cpu', name: 'CPU busy', urg: 'log', on: true, scope: 'All hosts', last: '18 min ago', fires: [6, 14, 22, 27], bt: 'cpu', field: 'cpu', mins: 18,
    sent: ['When', {t: 'CPU'}, 'is above', {k: 'th', v: 85, u: '%'}, 'for', {k: 'for', v: 10, u: 'min'}, 'on', {t: 'any host'}, '.', '\n', 'Clears below', {k: 'clear', v: 75, u: '%'}, '.'],
    todo: 'High CPU alone is often normal (builds, backups). Look at what users feel first: slow checks or errors in Logs.'},
  {id: 'reboot', name: 'Host rebooted', urg: 'log', on: true, scope: 'All hosts', st: 'ok', last: '3 days ago', fires: [8, 22],
    sent: ['Uptime under', {k: 'up', v: 3, u: 'min'}], todo: 'Nothing to do if you rebooted it. If not, check the provider’s status page and the kernel log.'},
]);
  MAINT_WINS.push(...[
  {name:'Nightly backup', when:'Every day · 01:00–02:00', rules:'Backup missed twice, Disk will fill', hosts:'backup-nas', next:'Sun 01:00 · Mon 01:00 · Tue 01:00'},
  {name:'Weekly updates', when:'Sundays · 03:00–04:00', rules:'*', hosts:'*', next:'Dec 13 · Dec 20 · Dec 27'},
]);
  CHANNELS.push(...[
  {id:'urgent', name:'ntfy · hostwatch-urgent', desc:'Wake me up · priority 5, breaks Do Not Disturb on Android'},
  {id:'daily', name:'ntfy · hostwatch-daily', desc:'Tell me today · priority 3'},
  {id:'mail', name:'Email · you@home.lab', desc:'Second channel for Wake me up, in case the phone is the problem'},
]);
  AL.rule = 'disk-full';
}
if (DEV_DS === 'worst') RULES.find(r => r.id === 'restarts').name = 'Container restart loop on payments-api, checkout-worker and notification-dispatcher (prod)';
