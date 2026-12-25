#!/usr/bin/env python3
"""Real ext4 and xfs volumes on loop devices, real agents, two hubs side by side (old and new hw), a real receiver.
sudo unshare -nm python3 disks.py <hw old> <hw new>. The hour before the start is written into metrics.db on the same
line the volume is filled on; everything after it is real."""
import email.header, http.server, json, os, sqlite3, subprocess, sys, threading, time, urllib.error, urllib.request
os.environ.setdefault('HOME', '/root')
import l2real
from l2real import Hub, Agent, say, check
RX = '93.184.216.34'
def sh(c, ok=True): return subprocess.run(c, shell=True, check=ok, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout.strip()
sh(f'mount --make-rprivate /; ip link set lo up; ip addr add {RX}/32 dev lo')
log = []
class Phone(http.server.BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.1'
    def log_message(self, *_): pass
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get('Content-Length') or 0)).decode()
        title = str(email.header.make_header(email.header.decode_header(self.headers.get('Title', ''))))
        log.append((time.time(), self.path.strip('/'), title, body))
        say(f'   PHONE {self.path.strip("/")} p{self.headers.get("Priority")} | {title} | {body!r}')
        self.send_response(200); self.send_header('Content-Length', '0'); self.end_headers()
class Server(http.server.ThreadingHTTPServer): daemon_threads = True
threading.Thread(target=Server((RX, 9000), Phone).serve_forever, daemon=True).start()
FAKE = os.environ.get('FAKE')
SIZE = 40 << 20 if FAKE else 4 << 30
LAB = sh('mktemp -d /var/tmp/l8.XXXXXX')
class Vol:
    def __init__(self, name, fs, pct, perMin, opts=''):
        self.name, self.img, self.root = name, f'{LAB}/{name}.img', f'{LAB}/{name}'
        self.dir, self.rate, self.n, self.on = self.root + '/data', perMin / 100 * SIZE / 60, 0, True
        os.makedirs(self.dir); os.makedirs(self.root + '/etc'); open(self.root + '/etc/machine-id', 'w').write(os.urandom(16).hex() + '\n')
        sh(f'truncate -s {SIZE} {self.img}')
        if not FAKE: sh(f'mkfs.{fs} {opts} -q {self.img}')
        self.mnt = f'mount -t tmpfs -o size={SIZE} none {self.dir}' if FAKE else f'mount -o loop {self.img} {self.dir}'
        sh(self.mnt)
        s = self.df(); self.write(int(pct / 100 * s['size'] - s['used']))
    def df(self):
        size, used, avail = map(int, sh(f'df -B1 --output=size,used,avail {self.dir} | tail -1').split())
        return dict(size=size, used=used, avail=avail, pct=100 * used / size)
    def write(self, n):
        self.n += 1
        return subprocess.run(['fallocate', '-l', str(n), f'{self.dir}/f{self.n}'], stderr=subprocess.PIPE, text=True).stderr
    def clean(self, left):
        for f in sorted(os.listdir(self.dir)):
            if f.startswith('f') and self.df()['pct'] > left: os.unlink(f'{self.dir}/{f}')
        sh(f'sync -f {self.dir}')
        if self.df()['pct'] < left - 3: self.write(int((left - self.df()['pct']) / 100 * SIZE))
    def umount(self): sh(f'umount {self.dir}'); say('  ', self.name, 'unmounted')
    def mount(self): sh(self.mnt); say('  ', self.name, 'mounted', self.df())
class Real(Agent):
    def __init__(self, hub, hw, vol):
        self.hub, self.hw, self.name, self.up, self.shift, self.last, self.replies = hub, hw, vol.name, True, 0, None, []
        self.dir = f'{hub.dir}/{vol.name}'; os.makedirs(self.dir)
        env = dict(os.environ, HW_HUB_URL=hub.url, HW_TOKEN=hub.enroll_token, HW_NAME=vol.name, HW_ALLOW_INSECURE_HTTP='1',
                   HW_CREDS_FILE=self.dir + '/creds.json', HW_ROOT_FS=vol.root)
        self.proc = subprocess.Popen([hw, 'agent', 'run'], env=env, stdout=open(self.dir + '/log', 'a'), stderr=subprocess.STDOUT)
vols = {v.name: v for v in [Vol('ext4-steady', 'ext4', 82, 1.2), Vol('xfs-steady', 'xfs', 82, 1.2), Vol('xfs-slow', 'xfs', 80, 20 / 180),
                            Vol('ext4-slow', 'ext4', 80, 15 / 210), Vol('ext4-quiet', 'ext4', 88, 0), Vol('ext4-gone', 'ext4', 82, 1.2)]}
def session(h, path, body):
    r = urllib.request.Request(h.url + '/api/v1' + path, method='POST', data=json.dumps(body).encode(),
                               headers={'Content-Type': 'application/json', 'Cookie': h.cookie, 'X-CSRF-Token': h.csrf, 'Origin': h.url})
    try: return json.loads(urllib.request.urlopen(r, timeout=20).read())
    except urllib.error.HTTPError as e: raise SystemExit(f'{path} {e.code} {e.read()}')
hubs = {k: Hub(os.path.abspath(p)) for k, p in zip(('old', 'new'), sys.argv[1:3])}
for k, h in hubs.items():
    h.kind = k
    session(h, '/channels', dict(name=k, type='ntfy', default_urgencies=['wake', 'today'], config=dict(base_url=f'http://{RX}:9000', topic=k)))
    h.agents = [Real(h, os.path.abspath(sys.argv[1 if k == 'old' else 2]), v) for v in vols.values()]
time.sleep(20)
for h in hubs.values():
    hosts = {x['name']: x['id'] for x in h.api('GET', '/hosts')['items']}
    db = sqlite3.connect(f'{h.dir}/data/metrics.db', timeout=20); now = int(time.time()) // 60 * 60
    for n, v in vols.items():
        d = v.df()
        for i in range(1, 63):
            db.execute('INSERT OR IGNORE INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES (?, ?, ?, ?, ?)',
                       (hosts[n], '/data', now - i * 60, max(0, int(d['used'] - v.rate * 60 * i)), d['size']))
    db.commit(); db.close()
start = time.time(); last = start; out = open('samples.jsonl', 'w'); seen = {}; at = {}; steps = {}
def minute(): return (time.time() - start) / 60
def incidents(h):
    return h.rows("SELECT host_name, status, coalesce(resolve_reason, ''), lede, coalesce(note, ''), id FROM incidents WHERE rule_kind = 'disk_forecast' ORDER BY opened_at, id")
def once(name, when):
    if name not in steps and when: steps[name] = time.time(); say('  STEP', name, f'{minute():.1f} min'); return True
    return False
def since(name): return (time.time() - steps[name]) / 60 if name in steps else -1
END = float(os.environ.get('MINUTES', '44')); nextLook = 0
while minute() < END:
    time.sleep(5 - (time.time() - start) % 5)
    span, last = time.time() - last, time.time()
    for v in vols.values():
        if v.rate and v.on and v.write(int(v.rate * span)): v.on = False; say('  ', v.name, 'no space left on device', v.df()); at[v.name] = minute()
    for n in ('ext4-steady', 'ext4-gone', 'xfs-steady'):
        if n in at and once(n + ' unmounted', minute() > at[n] + 2): vols[n].umount()
    for n in ('ext4-steady', 'xfs-steady'):
        if once(n + ' mounted', since(n + ' unmounted') > 11): vols[n].mount()
        if once(n + ' cleaned', since(n + ' mounted') > 2): vols[n].clean(50); say('  ', n, vols[n].df())
    if once('xfs-slow filled', minute() > 11):
        v = vols['xfs-slow']; v.on = False; v.write(v.df()['avail'] - (2 << 20)); say('  ', v.name, v.df())
    if once('xfs-slow cleaned', since('xfs-slow filled') > 5): vols['xfs-slow'].clean(50); say('  ', vols['xfs-slow'].df())
    for h in hubs.values():
        for host, status, reason, lede, note, id in incidents(h):
            if seen.get((h.kind, id)) != (status, reason):
                seen[h.kind, id] = (status, reason); d = vols[host].df() if os.path.ismount(vols[host].dir) else 'NOT MOUNTED'
                say(f'  {h.kind} {host}: {status} {reason} | {lede} | {note} | df {d}')
                if os.path.ismount(vols[host].dir) and vols[host].rate and vols[host].on: say(f'     df says full in {d["avail"] / vols[host].rate / 3600:.2f} h')
    if time.time() > nextLook:
        nextLook = time.time() + 60
        for h in hubs.values():
            for x in h.api('GET', '/hosts')['items']:
                v = vols[x['name']]; disks = (x.get('latest') or {}).get('disks') or []; d = v.df() if os.path.ismount(v.dir) else None
                out.write(json.dumps(dict(min=round(minute(), 1), hub=h.kind, host=x['name'], df=d, rate=v.rate if v.on else 0, disks=disks, latest=x.get('latest'))) + '\n'); out.flush()
                if d and disks:
                    f = disks[0].get('full_in_seconds'); truth = d['avail'] / v.rate if v.rate and v.on else None
                    if f is not None or truth: say(f'     {h.kind} {x["name"]:12} df {d["pct"]:.1f}% avail {d["avail"] >> 20} MiB | card {disks[0]["used_pct"]:.1f}% full in {f} s, df line {truth and round(truth)} s')
for h in hubs.values():
    for i in incidents(h): say('END', h.kind, *i)
    for row in h.rows("SELECT e.type, e.text FROM incident_events e JOIN incidents i ON i.id = e.incident_id WHERE i.host_name = 'ext4-gone' ORDER BY e.ts, e.id"): say('   timeline ext4-gone', h.kind, *row)
    one = [i[5] for i in incidents(h) if i[0] == 'ext4-gone'][:1]
    if one: json.dump(h.api('GET', '/incidents/' + one[0]), open(f'incident-{h.kind}.json', 'w'), indent=1)
    json.dump(h.api('GET', '/alert-rules'), open(f'rules-{h.kind}.json', 'w'), indent=1)
    subprocess.run(['cp', h.dir + '/log', f'hub-{h.kind}.log'])
    for a in h.agents: a.proc.kill()
    h.kill(); sh(f'find {h.dir} -delete', False)
for v in vols.values(): sh(f'umount {v.dir}', False)
sh(f'find {LAB} -delete', False)
