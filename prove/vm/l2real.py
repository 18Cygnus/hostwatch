#!/usr/bin/env python3
"""Real hub, real agents, real clock: the cases of the alert engine (L2-3, buffers, kill -9, a rule switched off while
pending, the hub clock going back). usage: real.py main|clock <hw> [<older hw>]; results as lines `PASS|FAIL name: detail`."""
import datetime, gzip, http.client, http.server, json, os, random, signal, sqlite3, subprocess, sys, threading, time, urllib.error, urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
T0 = time.monotonic()
bad = 0


def say(*a):
    print(f'{time.monotonic() - T0:7.1f}s', *a, flush=True)


def check(name, ok, detail=''):
    global bad
    bad += not ok
    say('PASS' if ok else 'FAIL', name + ':', detail)


class Hub:
    def __init__(self, hw):
        out = subprocess.run([HERE + '/hub.sh', 'start', hw], check=True, stdout=subprocess.PIPE, text=True).stdout
        self.__dict__.update(json.loads(out))
        self.port = int(self.url.rsplit(':', 1)[1])
        self.cmd = open(f'/proc/{self.pid}/cmdline').read().split('\0')[:-1]
        self.proc, self.seen = None, {}

    def kill(self):
        os.kill(self.pid, signal.SIGKILL)
        if self.proc:
            self.proc.wait()
        while os.path.exists(f'/proc/{self.pid}') and open(f'/proc/{self.pid}/stat').read().split(') ')[1][0] != 'Z':
            time.sleep(0.005)

    def start(self):
        self.proc = subprocess.Popen(self.cmd, stdout=open(self.dir + '/log', 'a'), stderr=subprocess.STDOUT, start_new_session=True)
        self.pid = self.proc.pid
        for _ in range(400):
            try:
                urllib.request.urlopen(self.url + '/healthz', timeout=1).read()
                return
            except OSError:
                time.sleep(0.02)
        raise SystemExit('hub did not come back')

    def api(self, method, path, body=None):
        req = urllib.request.Request(self.url + '/api/v1' + path, method=method, data=json.dumps(body).encode() if body is not None else None,
                                     headers={'Content-Type': 'application/json', 'Authorization': 'Bearer ' + self.token})
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                return json.loads(r.read() or b'null')
        except urllib.error.HTTPError as e:
            raise SystemExit(f'{method} {path} {e.code} {e.read()}')

    def rows(self, sql, *args):
        db = sqlite3.connect(f'file:{self.dir}/data/hostwatch.db?mode=ro', uri=True, timeout=10)
        try:
            return db.execute(sql, args).fetchall()
        finally:
            db.close()

    def incidents(self, host=None):
        return [dict(zip(('id', 'kind', 'host', 'status', 'reason', 'opened', 'events', 'title'), r)) for r in self.rows(
            """SELECT id, rule_kind, host_name, status, coalesce(resolve_reason, ''), opened_at,
               (SELECT group_concat(type) FROM (SELECT type FROM incident_events WHERE incident_id = i.id ORDER BY ts, id)), title
               FROM incidents i WHERE ?1 IS NULL OR host_name = ?1 ORDER BY opened_at, id""", host)]

    def watch(self):
        for i in self.incidents():
            now = (i['status'], i['reason'], i['events'])
            if self.seen.get(i['id']) != now:
                self.seen[i['id']] = now
                say('   incident', i['title'], *now)

    def rule(self, name):
        return next(r for r in self.api('GET', '/alert-rules')['items'] if r['name'] == name)

    def state(self, rule_id):
        return self.api('GET', '/alert-rules/' + rule_id)['status']['state']


class Agent:
    def __init__(self, hub, hw, name):
        self.hub, self.hw, self.name, self.shift = hub, hw, name, 0
        self.dir = f'{hub.dir}/{name}'
        self.up, self.last, self.replies = True, None, []
        for d in ('proc', 'root/etc'):
            os.makedirs(f'{self.dir}/{d}')
        for f in os.listdir('/proc'):
            if not f.isdigit() and f not in ('meminfo', 'uptime'):
                os.symlink('/proc/' + f, f'{self.dir}/proc/{f}')
        open(self.dir + '/root/etc/machine-id', 'w').write('%032x\n' % random.getrandbits(128))
        self.mem(50)
        self.uptime(500000)
        a = self

        class H(http.server.BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'

            def log_message(self, *_):
                pass

            def do_POST(self):
                body = self.rfile.read(int(self.headers['Content-Length']))
                a.handle(self, body)

        self.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), H)
        self.server.daemon_threads = True
        self.server.handle_error = lambda *_: None
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.run()

    def write(self, f, text):
        open(f'{self.dir}/{f}.new', 'w').write(text)
        os.replace(f'{self.dir}/{f}.new', f'{self.dir}/proc/{f}')

    def mem(self, pct):
        self.write('meminfo', f'MemTotal: 1000000 kB\nMemFree: {pct * 10000} kB\nMemAvailable: {pct * 10000} kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n')

    def uptime(self, s):
        self.write('uptime', f'{s}.00 1.00\n')

    def run(self):
        env = dict(os.environ, HW_HUB_URL='http://127.0.0.1:%d' % self.server.server_port, HW_TOKEN=self.hub.enroll_token, HW_NAME=self.name,
                   HW_ALLOW_INSECURE_HTTP='1', HW_CREDS_FILE=self.dir + '/creds.json', HW_PROC_ROOT=self.dir + '/proc', HW_ROOT_FS=self.dir + '/root', HW_LOG_LEVEL='debug')
        self.proc = subprocess.Popen([self.hw, 'agent', 'run'], env=env, stdout=open(self.dir + '/log', 'a'), stderr=subprocess.STDOUT)

    def handle(self, h, body):
        if not self.up:
            h.close_connection = True
            return
        headers = {k: v for k, v in h.headers.items() if k.lower() not in ('host', 'connection', 'content-length')}
        try:
            packed = headers.get('Content-Encoding') == 'gzip'
            r = json.loads(gzip.decompress(body) if packed else body)
        except ValueError:
            r = None
        if r and self.shift:
            def move(s):
                t = datetime.datetime.fromisoformat(s.replace('Z', '+00:00')) + datetime.timedelta(seconds=self.shift)
                return t.isoformat().replace('+00:00', 'Z')
            if 'sent_at' in r:
                r['sent_at'] = move(r['sent_at'])
            for s in r.get('samples') or []:
                s['ts'] = move(s['ts'])
            body = json.dumps(r).encode()
            body = gzip.compress(body) if packed else body
        c = http.client.HTTPConnection('127.0.0.1', self.hub.port, timeout=30)
        try:
            c.request('POST', h.path, body, headers)
            res = c.getresponse()
            status, data, retry = res.status, res.read(), res.headers.get('Retry-After')
        except (OSError, http.client.HTTPException):
            h.close_connection = True
            return
        if h.path.endswith('push') and status != 502:
            samples = (r or {}).get('samples') or []
            newest = max((s['ts'] for s in samples), default='')
            self.last = time.time()
            self.replies.append((status, len(samples), newest, (r or {}).get('sent_at', '')))
        h.send_response(status)
        if retry:
            h.send_header('Retry-After', retry)
        h.send_header('Content-Type', 'application/json')
        h.send_header('Content-Length', str(len(data)))
        h.end_headers()
        h.wfile.write(data)


def until(what, test, limit, hubs):
    end = time.monotonic() + limit
    while time.monotonic() < end:
        for h in hubs:
            h.watch()
        if test():
            return True
        time.sleep(0.5)
    return False


def wait(seconds, hubs):
    until('', lambda: False, seconds, hubs)


RAM = {'metric': 'mem_available', 'operator': 'below', 'threshold': 10, 'clear_threshold': 15, 'recover_for_seconds': 0}


def ram_rule(hub, seconds=0):
    r = hub.rule('RAM running out')
    hub.api('PATCH', '/alert-rules/' + r['id'], {'enabled': True, 'for_seconds': seconds, 'params': RAM})
    return r['id']


def drained(a, n):
    return [x for x in a.replies[n:]]


def main(hw, old):
    H, O, K = Hub(hw), Hub(old), Hub(hw)
    hubs = [H, O, K]
    try:
        ram_rule(H), ram_rule(O), ram_rule(K)
        gone = Agent(H, hw, 'gone')
        steady = Agent(H, hw, 'steady')
        quiet = Agent(H, hw, 'buffer-now-fine')
        sick = Agent(H, hw, 'buffer-now-bad')
        frozen = [Agent(H, hw, f'frozen-{n}') for n in range(5)]
        frozen_old = [Agent(O, hw, f'old-frozen-{n}') for n in range(5)]
        k_dead, k_sick, k_fine = Agent(K, hw, 'k-dead'), Agent(K, hw, 'k-sick'), Agent(K, hw, 'k-fine')
        pend = Agent(H, hw, 'pending')
        # A rule of its own for the pending case.
        host = {h['name']: h['id'] for h in H.api('GET', '/hosts')['items']} if until('', lambda: len(H.api('GET', '/hosts')['items']) == 10, 30, hubs) else {}
        wait(100, hubs)
        ids = {h['name']: h['id'] for h in H.api('GET', '/hosts')['items']}
        own = H.api('POST', '/alert-rules', {'name': 'pending test', 'kind': 'metric_threshold', 'urgency': 'log', 'enabled': True, 'for_seconds': 120,
                                           'scope': {'type': 'host', 'id': ids['pending']}, 'params': {**RAM, 'threshold': 30, 'clear_threshold': 35}, 'channel_ids': []})
        rid = own['id']
        check('nothing open before the cases', not H.incidents() and not O.incidents() and not K.incidents())

        # Outage begins for the buffered agents; bad memory during it.
        for a in [quiet, sick] + frozen + frozen_old:
            a.up = False
        outage = time.monotonic()
        gone.proc.kill()
        dead_at = gone.last
        k_dead.proc.kill()
        k_sick.mem(4)
        pend.mem(20)
        until('pending', lambda: H.state(rid) == 'pending', 40, hubs)
        since = time.monotonic()
        check('the rule is pending', H.state(rid) == 'pending')
        wait(60, hubs)
        for a in [quiet] + frozen + frozen_old:
            a.mem(4)
        H.api('PATCH', '/alert-rules/' + rid, {'enabled': False})
        check('switched off while pending says off', H.state(rid) == 'off', H.state(rid))

        # K: kill -9 with incidents open.
        until('k-sick open', lambda: any(i['host'] == 'k-sick' for i in K.incidents()), 60, hubs)
        for n in range(6):
            time.sleep(random.uniform(0, 1))
            K.kill()
            K.start()
            wait(random.uniform(1, 20), hubs)
        got = K.incidents('k-sick')
        check('kill -9 with an open metric incident', len(got) == 1 and got[0]['status'] == 'open' and got[0]['events'] == 'opened', got)
        check('a dead host is not reported while the hub keeps restarting (E11)', not K.incidents('k-dead'), K.incidents('k-dead'))
        started = time.time()

        until('gone open', lambda: H.incidents('gone'), 240, hubs)
        got = H.incidents('gone')
        late = got[0]['opened'] - dead_at if got else None
        check('L2-3 a dead agent opens an incident within 195 s of its last report', got and 180 <= late <= 196, f'{late and round(late, 1)} s {got}')
        wait(max(0, 195 - (time.monotonic() - since)), hubs)
        check('no incident of a rule switched off while pending', not H.incidents('pending'), H.incidents('pending'))
        H.api('PATCH', '/alert-rules/' + rid, {'enabled': True})
        again = time.time()
        until('open', lambda: H.incidents('pending'), 200, hubs)
        got = H.incidents('pending')
        check('switched on again the full for passes first', got and 119 <= got[0]['opened'] - again <= 140, got and round(got[0]['opened'] - again, 1))
        H.api('PATCH', '/alert-rules/' + rid, {'enabled': False})
        got = H.incidents('pending')
        check('switched off closes it', got[0]['status'] == 'resolved' and got[0]['reason'] == 'rule_disabled', got)
        until('k-dead', lambda: K.incidents('k-dead'), 330, hubs)
        got = K.incidents('k-dead')
        late = got[0]['opened'] - started if got else None
        check('E11 the dead host is reported after grace and threshold', got and 230 <= late <= 260, late and round(late, 1))
        K.kill()
        K.start()
        gone.run()
        k_dead.run()
        k_sick.mem(50)
        until('back', lambda: H.incidents('gone')[0]['status'] == 'resolved' and all(i['status'] == 'resolved' for i in K.incidents()), 90, hubs)
        check('the dead host came back', H.incidents('gone')[0]['events'] == 'opened,recovered', H.incidents('gone'))
        check('kill -9 left one incident each, opened and recovered once', [(i['host'], i['events']) for i in K.incidents()] == [('k-sick', 'opened,recovered'), ('k-dead', 'opened,recovered')], K.incidents())

        # Freeze: the buffer holds three to five minutes of bad memory.
        for a in frozen + frozen_old:
            a.proc.send_signal(signal.SIGSTOP)
        say('frozen with bad samples in the buffer')
        wait(max(0, 28 * 60 - (time.monotonic() - outage)), hubs)
        sick.mem(4)
        wait(90, hubs)
        quiet.mem(50)
        for a in frozen + frozen_old:
            a.mem(50)
        wait(31 * 60 - (time.monotonic() - outage), hubs)
        marks = {a.name: len(a.replies) for a in [quiet, sick] + frozen + frozen_old}
        for a in [quiet, sick] + frozen + frozen_old:
            a.up = True
        for a in frozen + frozen_old:
            a.proc.send_signal(signal.SIGCONT)
        say('reachable again')
        wait(150, hubs)
        for a in [quiet, sick] + frozen + frozen_old:
            say('  ', a.name, [(s, n, new[11:19], at[11:19]) for s, n, new, at in a.replies[marks[a.name]:][:3]])
        metric = lambda h, name: [i for i in h.incidents(name) if i['kind'] == 'metric_threshold']
        check('30 minutes of buffer, fine now: no metric incident', not metric(H, quiet.name), metric(H, quiet.name))
        got = metric(H, sick.name)
        check('30 minutes of buffer, bad now: opens', len(got) == 1 and got[0]['status'] == 'open', got)
        check('a buffer from before a freeze opens nothing', not any(metric(H, a.name) for a in frozen), [metric(H, a.name) for a in frozen])
        opened = sum(bool(metric(O, a.name)) for a in frozen_old)
        say('NOTE the hub before the change opened', opened, 'of', len(frozen_old), 'from a buffer of before the freeze')
        for h in (H, O):
            check('every buffered host is back', all(i['status'] == 'resolved' for i in h.incidents() if i['kind'] == 'host_offline'))
        check('the healthy host never opened anything', not H.incidents('steady') and not K.incidents('k-fine'))
        keys = [i['id'] for h in hubs for i in h.incidents() if i['events'].count('opened') != 1 or i['events'].count('recovered') > 1]
        check('one opened event each', not keys, keys)
        for h in hubs:
            errors = [l for l in open(h.dir + '/log') if 'level=ERROR' in l or '"level":"ERROR"' in l]
            check('no errors in the hub log', not errors, errors[:3])
        say(json.dumps([[i['title'], i['status'], i['reason'], i['events']] for h in hubs for i in h.incidents()], indent=1))
    finally:
        stop(hubs, [gone, steady, quiet, sick, pend, k_dead, k_sick, k_fine] + frozen + frozen_old)


def stop(hubs, agents):
    for a in agents:
        a.proc.send_signal(signal.SIGCONT)
        a.proc.kill()
        a.proc.wait()
    for h in hubs:
        subprocess.run(['cp', h.dir + '/log', f'{HERE}/hub-{h.port}.log'])
        try:
            h.kill()
        except OSError:
            pass
        subprocess.run(['find', h.dir, '-delete'])


def clock(hw, _):
    """Same machine as the hub: `local`, whose clock moves with the hub's. Correct clocks: the others, shifted by the proxy."""
    H = Hub(hw)
    root = lambda *a: subprocess.run(['sudo', '-n', *a], check=True)
    agents = [Agent(H, hw, n) for n in ('local', 'right-1', 'right-2', 'dies', 'full')]
    local, r1, r2, dies, full = agents
    moved = 0

    def jump(d):
        nonlocal moved
        moved += d
        root('date', '-s', '@%f' % (time.time() + d))
        for a in agents[1:]:
            a.shift = -moved
        say(f'hub clock {d:+} s, now {-moved} s behind the agents')
    try:
        root('timedatectl', 'set-ntp', 'false')
        ram_rule(H)
        wait(60, [H])
        full.mem(4)
        until('open', lambda: H.incidents('full'), 60, [H])
        check('open before the jump', len(H.incidents('full')) == 1)
        jump(-7200)
        n = {a.name: len(a.replies) for a in agents}
        wait(75, [H])
        for a in agents:
            say('  ', a.name, 'replies', sorted({r[0] for r in a.replies[n[a.name]:]}))
        check('the open incident is not closed by the jump', [i['status'] for i in H.incidents('full')] == ['open'], H.incidents())
        mark, last = time.time(), None
        dies.proc.kill()
        last = dies.last
        local.mem(4)
        until('open', lambda: any(i['host'] == 'local' for i in H.incidents()), 60, [H])
        got = [i for i in H.incidents('local') if i['kind'] == 'metric_threshold']
        check('a metric that goes bad after the jump opens at once', len(got) == 1 and got[0]['opened'] - mark < 40, got and round(got[0]['opened'] - mark, 1))
        full.mem(50)
        local.mem(50)
        until('closed', lambda: H.incidents('local')[0]['status'] == 'resolved', 60, [H])
        check('and recovers on the new values, not on old samples', H.incidents('local')[0]['events'] == 'opened,recovered', H.incidents('local'))
        until('dies', lambda: H.incidents('dies'), 420, [H])
        got = H.incidents('dies')
        late = got[0]['opened'] - last if got else None
        check('a host that dies after the jump opens in time', got and 180 <= late <= 196, late and round(late, 1))
        say('   full, whose clock is right, now fine:', H.incidents('full'))
        n = {a.name: len(a.replies) for a in agents}
        jump(7200)
        wait(100, [H])
        check('after the clock is put right the incident follows the new values', H.incidents('full')[0]['status'] == 'resolved', H.incidents('full'))
        got = H.incidents('dies')
        check('the dead host stays open over the second jump', len(got) == 1 and got[0]['status'] == 'open', got)
        full.mem(4)
        mark = time.time()
        until('open', lambda: len(H.incidents('full')) == 2, 60, [H])
        check('and opens again at once', len(H.incidents('full')) == 2, H.incidents('full'))
        healthy = [i for a in (r1, r2) for i in H.incidents(a.name)] + [i for i in H.incidents('local') if i['kind'] == 'host_offline']
        check('no healthy host was called offline', not healthy, healthy)
    finally:
        if moved:
            jump(-moved)
        root('timedatectl', 'set-ntp', 'true')
        stop([H], agents)


