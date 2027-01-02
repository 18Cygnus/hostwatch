import { at, maintenance, person, run } from '../test/fakehub.mjs';
import { BOOT_FULLER, CHANNELS, DAY, FLEET, HOUR, LAPTOP, MIN, NAS, apiIncident, certIncident, days, diskIncident, failing, fillDisk, fire, log, mount, nextRun, nightly, offlineIncident, opening, paused, recoveredText, server, silent, tale, unseen, wall, web } from './world.mjs';

export const SCREENS = { setup: 'Setup', login: 'Sign in', invite: 'Invite', link: 'Links', overview: 'Overview', host: 'Host detail', addhost: 'Add host', incidents: 'Incidents', uptime: 'Uptime checks', logs: 'Logs', alerts: 'Alert rules', backups: 'Backups', settings: 'Settings: Account', users: 'Settings: Users', hosts: 'Settings: Hosts', hub: 'Settings: Hub' };

const CODE = [['type', '#g-setup_code', 'TEST-CODE-2345'], ['click', '[data-step="1"] [type=submit]']];
const RECOVERY = [...CODE, ['wait', '[data-step="2"] [type=checkbox]']];
const iphone = (share) => ['do', ({ doc }) => { for (const [name, value] of Object.entries({ standalone: true, maxTouchPoints: 5, share })) Object.defineProperty(doc.defaultView.navigator, name, { value, configurable: true }); }];
const ADMIN = [...RECOVERY, ['click', '[data-step="2"] [type=checkbox]'], ['click', '[data-step="2"] [type=submit]']];
const SIGN_IN = [['type', '#g-email', 'ada@example.com'], ['type', '#g-password', 'correct horse battery'], ['click', '.gate [type=submit]']];
const setup = (more) => (hub) => Object.assign(hub, { needsSetup: true, signedIn: false }, more);
const signedOut = (more) => (hub) => Object.assign(hub, { signedIn: false }, more);
const invite = (more = {}) => (hub) => Object.assign(hub, { signedIn: false, invite: { token: 'hwi_TEST', role: 'viewer', email: null, expires_at: at(6 * DAY), ...more } });
const invitePage = { path: '/invite', hash: '#token=hwi_TEST' };

function calm(hub) {
  Object.assign(hub, { incidents: [], episodes: {} });
  hub.rules.forEach((r) => Object.assign(r.status, { state: r.enabled ? 'ok' : 'off', firing: [], fired_slots_7d: [], last_fired_at: null }));
  hub.hosts = FLEET();
  hub.checks.forEach((c) => Object.assign(c, { status: 'ok', last_result: { ...c.last_result, ok: true, error: null, status_code: c.type === 'http' ? 200 : null }, uptime: { pct_24h: 100, pct_7d: 100, pct_90d: 100 } }));
  hub.checks.forEach((c) => { hub.history[c.id] = days('ok'); });
  hub.events = hub.events.filter((e) => e.level === 'info');
  return hub;
}

function fleet(hub, hosts) {
  calm(hub).hosts = hosts;
  hub.checks = hub.checks.filter((c) => !c.host || hosts.some((h) => h.id === c.host.id));
}

const many = (n) => Array.from({ length: n }, (_, i) => {
  const group = ['production', 'production', 'edge', 'internal'][i % 4];
  return server(`${{ production: 'app', edge: 'edge', internal: 'job' }[group]}-${String(i + 1).padStart(2, '0')}`, { group, cpu: 8 + (i * 13) % 71, mem: 30 + (i * 7) % 55, disk: 24 + (i * 11) % 60, load: ((i * 17) % 30) / 10, address: `203.0.113.${50 + i}` });
});

const warnOn = (h, reason) => Object.assign(h, { status: 'warn', status_reason: reason });

function alarm(hub) {
  hub.incidents = hub.hosts.filter((h) => h.status === 'warn' || h.status === 'crit').map((h, n) => {
    const offline = h.presence.state === 'offline', ago = offline ? Math.max(Date.now() - Date.parse(h.presence.last_seen_at) - 3 * MIN, 0) : (n + 1) * MIN;
    const mine = { id: `inc_${String(n + 1).padStart(2, '0')}`, host: { id: h.id, name: h.name } };
    const pct = h.latest?.disk_used_pct;
    const made = offline ? offlineIncident(h.name, ago / MIN + 3, mine) : diskIncident(h.name, { ...mine, title: h.status_reason, opened_at: at(-ago), observed_value: pct, current_value: pct });
    h.open_incident_count = 1;
    fire(hub, offline ? 'offline' : 'disk', { host: h.name }, ago, offline ? null : pct, made.id);
    return made;
  });
}

function openOn(hub, made) {
  hub.incidents = [made];
  const h = hub.hosts.find((x) => x.id === made.host?.id), over = made.status === 'resolved';
  if (h && !over) Object.assign(h, { status: made.severity, status_reason: h.presence.state === 'offline' ? h.status_reason : made.title, open_incident_count: 1 });
  const rule = made.rule.id.slice(4);
  fire(hub, rule, made.check ? { check: made.check.name } : { host: made.host.name }, Date.now() - Date.parse(made.opened_at), made.observed_value, made.id);
  if (over) {
    Object.assign(hub.rules.find((r) => r.id === made.rule.id).status, { state: 'ok', firing: [] });
    hub.episodes[made.rule.id][0].ended_at = made.resolved_at;
  }
  return made;
}
const story = (hub, more) => {
  calm(hub);
  const made = openOn(hub, diskIncident('db-1', more));
  if (made.status !== 'resolved') fillDisk(hub.hosts.find((h) => h.id === 'hst_db-1'), 92);
  tale(hub, made, ...opening(hub, made));
  return made;
};
const inc = (id) => `#/incidents/inc_${id}`;

const onHost = (change) => (hub, id = 'hst_web-1') => {
  calm(hub);
  change(hub, hub.hosts.find((h) => h.id === id) ?? hub.hosts[0]);
};

const disks = (make) => ({ hash: '#/overview/hst_web-1', apply: onHost((hub, h) => mount(h, make())) });
function unplug({ hub }) {
  const h = hub.hosts.find((x) => x.id === 'hst_web-1');
  mount(h, LAPTOP().filter((d) => !d.mount.endsWith('/WD')));
  hub.push('host.updated', { host_id: h.id, status: h.status, presence_state: 'online', latest: h.latest });
}

function addWait(more) {
  return { hash: '#/overview', then: [['click', '[data-act=addhost]'], ['wait', '#ah-create:not([disabled])'], ['click', '#ah-create'], ['wait', '#ah-wait'], ...more] };
}

const weekly = (id, more) => {
  const made = maintenance(id, { kind: 'weekly', starts_at: undefined, ends_at: undefined, ...more });
  const next = nextRun(made);
  return Object.assign(made, { next_runs: [next], active_now: Date.parse(next.starts_at) <= Date.now() });
};

const rulesAt = (id, change) => ({ hash: `#/alerts/rul_${id}`, apply: (hub) => { calm(hub); change(hub, hub.rules.find((r) => r.id === `rul_${id}`)); } });
const maintenanceTab = [['click', '[data-act=atab][data-arg=maintenance]']];
const channelsTab = [['click', '[data-act=atab][data-arg=channels]']];
const channelState = (change) => ({ hash: '#/alerts', then: channelsTab, apply: (hub) => { calm(hub); change(hub, hub.channels[0]); } });
const beat = (more) => (hub) => { hub.status.heartbeat = { last_ok_at: at(-40_000), ...more }; };

const LIST = '#/settings/backups';
const lastNight = () => wall(3);
const missed = (hub) => { hub.runs = hub.runs.slice(1); hub.backup.last_success_at = hub.runs[0].finished_at; };
const backups = (change) => ({ hash: LIST, apply: (hub) => change(hub) });
const hubPage = (change = () => {}, then = []) => ({ hash: '#/settings/hub', then: [['wait', '#hub-public_url'], ...then], apply: (hub) => { hub.settings.public_url = hub.suggestedUrl; change(hub); } });
const account = (then = [], change = () => {}) => ({ hash: '#/settings/account', then: [['wait', '#ac-sessions .a-mrow'], ...then], apply: (hub) => change(hub) });
const users = (then = [], change = () => {}) => ({ hash: '#/settings/users', then: [['wait', '#us-people .a-mrow'], ...then], apply: (hub) => change(hub) });
const manage = (id, key) => [['click', `[data-act=person][data-arg=${id}]`], ['wait', `#pp-${key}`], ['click', `#pp-${key}`]];
const refuse = (path, status, code) => (hub) => { hub.routes[path] = () => new Response(JSON.stringify({ type: 'about:blank', title: code, status, code, request_id: 'req_play' }), { status, headers: { 'Content-Type': 'application/problem+json' } }); };
const changePassword = [['type', '#ac-current', 'not the password'], ['type', '#ac-new', 'a long new passphrase'], ['click', '#ac-password-save']];
const s3 = { s3_enabled: true, s3_endpoint: 'https://s3.example.com', s3_bucket: 'hostwatch-backups', s3_region: 'auto', s3_prefix: 'hub', s3_access_key: 'GKTESTTESTTEST', s3_secret_set: true };

const command = (n, more = {}) => ({ id: `tok_play${n}`, label: '', token_prefix: `hwe_TES${n}`, status: 'active', default_group: null, default_tags: [], auto_ping: false, created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-20 * MIN), expires_at: at(40 * MIN), revoked_at: null, last_used_at: null, use_count: 0, hosts: [], ...more });
const enrolled = (name) => ({ id: `hst_${name}`, name, enrolled_at: at(-15 * MIN), first_seen_at: at(-15 * MIN), status: 'ok' });
const twoCommands = (hub) => {
  hub.tokens = [
    command(1, { default_group: { id: 'grp_2', name: 'Edge' }, default_tags: [{ id: 'tag_2', name: 'public', color: null }], use_count: 2, hosts: [enrolled('edge-jk-1'), enrolled('edge-sg-1')] }),
    command(2, { expires_at: at(23 * HOUR) }),
  ];
};
const hostsPage = (change = () => {}, then = []) => ({ hash: '#/settings/hosts', then: [['wait', '#ho-groups .pp-row'], ...then], apply: (hub) => { twoCommands(hub); change(hub); } });
const spareGroup = (hub) => {
  hub.hosts = hub.hosts.filter((h) => h.group.id !== 'grp_2');
  hub.checks = hub.checks.filter((c) => c.group.id !== 'grp_2');
  Object.assign(hub.rules.find((r) => r.id === 'rul_cpu') ?? hub.rules[0], { scope: { type: 'group', id: 'grp_2' } });
  hub.windows = [maintenance('nights', { name: 'Edge nights', affects: { rules: '*', hosts: [], groups: ['grp_2'] } })];
};
const atCopy = ['do', ({ doc }) => doc.getElementById('bk-offsite').scrollIntoView()];
const offsite = (change = () => {}, then = []) => ({ hash: LIST, then: [['wait', '#s3-form'], ...then, atCopy], apply: (hub) => { hub.settings.allow_private_targets = true; change(hub); } });
const athome = { ...s3, s3_endpoint: 'http://192.168.1.20:3900', s3_region: 'garage', s3_path_style: true };
const configured = (hub) => { Object.assign(hub.backup, athome); hub.runs.forEach((r) => { r.s3_status = 'ok'; }); };

export const STATES = {
  setup: {
    start: { label: 'First visit', shows: /Set up hostwatch/, apply: setup() },
    badcode: { label: 'Wrong or expired code', shows: /That code did not work/, apply: setup({ setupRefusal: 'invalid_setup_code' }), then: CODE },
    locked: { label: 'Too many attempts', shows: /Too many attempts/, apply: setup({ setupRefusal: 'rate_limited' }), then: CODE },
    nohttps: { label: 'Without HTTPS', shows: /not on HTTPS, so the key is not sent/, apply: setup({ https: false, suggestedUrl: 'http://hub.example.net:8080' }), then: RECOVERY },
    recovery: { label: 'Recovery key', shows: /Save your recovery key/, apply: setup(), then: RECOVERY },
    recoveryiphone: { label: 'Recovery key, iPhone Home Screen', shows: /To save it as a file, open hostwatch in Safari/, apply: setup(), then: [iphone(), ...RECOVERY] },
    admin: { label: 'Create the admin', shows: /Create the first admin/, apply: setup(), then: ADMIN },
    timezones: { label: 'Timezone list open', shows: /America\/New_York/, apply: setup(), then: [...ADMIN, ['click', '#g-timezone']] },
  },
  login: {
    start: { label: 'Sign in', shows: /Sign in/, apply: signedOut() },
    wrong: { label: 'Wrong password', shows: /Email or password is wrong/, apply: signedOut({ loginRefusal: 'invalid_credentials' }), then: SIGN_IN },
    locked: { label: 'Too many attempts', shows: /A correct password is also refused/, apply: signedOut({ loginRefusal: 'rate_limited' }), then: SIGN_IN },
    nohttps: { label: 'Without HTTPS', shows: /did not keep the session/, apply: signedOut({ dropsCookie: true }), then: SIGN_IN },
    address: { label: 'Wrong address', shows: /Is that address wrong/, apply: signedOut({ loginRefusal: 'origin_mismatch' }), then: SIGN_IN },
    ended: { label: 'Session ended', shows: /Your session ended/, then: [['wait', 'tr.row'], ['do', ({ hub }) => { hub.signedIn = false; hub.cut(); }]] },
  },
  invite: {
    new: { label: 'New invite', shows: /You are invited.*Role: viewer/s, apply: invite(), ...invitePage },
    bound: { label: 'For one email', shows: /Your account: grace@example\.com/, apply: invite({ email: 'grace@example.com', role: 'admin' }), ...invitePage },
    taken: { label: 'Email already used', shows: /already exists/, apply: invite({ taken: true }), ...invitePage, then: [['type', '#g-display_name', 'Grace Hopper'], ['type', '#g-email', 'grace@example.com'], ['type', '#g-password', 'correct horse battery'], ['click', '.gate [type=submit]']] },
  },
  link: {
    notfound: { label: 'Page not found', shows: /There is nothing at this address/, path: '/nothing-here', hash: '' },
    gone: { label: 'Dead invite link', shows: /This link does not work/, apply: signedOut(), path: '/invite', hash: '#token=hwi_USED' },
  },
  overview: {
    mixed: { label: '7 servers, one down', shows: /edge-jk-1/ },
    none: { label: 'No servers', shows: /No hosts yet/, apply: (hub) => fleet(hub, []) },
    one: { label: '1 server', shows: /web-1/, apply: (hub) => fleet(hub, FLEET().slice(0, 1)) },
    healthy: { label: 'All healthy', shows: /Healthy7/, apply: (hub) => fleet(hub, FLEET()) },
    warning: { label: 'Warnings', shows: /Warning3/, apply: (hub) => {
      fleet(hub, FLEET());
      const [web1, web2, db] = hub.hosts;
      fillDisk(warnOn(web1, 'web-1 disk at 93%'), 93);
      fillDisk(warnOn(web2, 'web-2 disk at 91%'), 91);
      fillDisk(warnOn(db, 'db-1 disk at 92%'), 92);
      alarm(hub);
    } },
    down: { label: 'Several down', shows: /Down3/, apply: (hub) => {
      fleet(hub, FLEET());
      [[0, 4], [2, 47], [5, 26 * 60]].forEach(([i, minutes]) => silent(hub.hosts[i], minutes));
      alarm(hub);
    } },
    fifty: { label: '50 servers', shows: /app-49/, apply: (hub) => {
      fleet(hub, many(50));
      fillDisk(warnOn(hub.hosts[4], 'app-05 disk at 91%'), 91);
      silent(hub.hosts[18], 12);
      alarm(hub);
    } },
    long: { label: 'Very long names', shows: /ip-10-120-34-217/, apply: (hub) => {
      fleet(hub, FLEET());
      const names = ['ip-10-120-34-217.ap-southeast-1.compute.internal', 'ip-10-120-35-9.ap-southeast-1.compute.internal', 'postgres-primary-with-a-very-long-descriptive-name.internal.example.com', 'k8s-worker-pool-b-preemptible-7f9c4d5b8-x2lqv'];
      names.forEach((name, i) => Object.assign(hub.hosts[i], { name, role: 'customer-facing-application-server-with-sidecars' }));
      silent(hub.hosts[3], 9);
      hub.checks.forEach((c) => { if (c.host) c.host.name = hub.hosts.find((h) => h.id === c.host.id).name; });
      alarm(hub);
    } },
    waiting: { label: 'Just installed', shows: /Waiting/, apply: (hub) => { fleet(hub, FLEET().slice(0, 3)); unseen(hub.hosts[2]); } },
    steps: { label: 'First steps', shows: /First steps/, apply: (hub) => {
      fleet(hub, FLEET().slice(0, 1));
      hub.dismissed = null;
      hub.onboarding = { host_added: true, channel_tested: false, heartbeat_configured: false, s3_configured: false, backup_succeeded: false };
    } },
    stepshidden: { label: 'First steps hidden', shows: /web-1/, apply: (hub) => {
      fleet(hub, FLEET().slice(0, 1));
      hub.dismissed = at(-DAY);
      hub.onboarding = { host_added: true, channel_tested: false, heartbeat_configured: false, s3_configured: false, backup_succeeded: false };
    } },
    muted: { label: 'Muted and maintenance', shows: /muted|Maintenance/i, apply: (hub) => {
      hub.windows = [maintenance('patching', { name: 'Kernel patching', affects: { rules: '*', hosts: ['hst_web-2'] } })];
      hub.silences = [{ id: 'sil_1', rule: null, host: { id: 'hst_db-1', name: 'db-1' }, incident_id: null, starts_at: at(-10 * MIN), ends_at: at(50 * MIN), reason: null, created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-10 * MIN), ended_at: null, active: true }];
    } },
  },
  host: {
    healthy: { label: 'Healthy', hash: '#/overview/hst_web-1', shows: /All checks passing|Reporting every/, apply: onHost(() => {}) },
    onedisk: { label: 'One disk', ...disks(() => LAPTOP().slice(0, 1)), shows: /· [\d.]+ of 370 GB/ },
    bootfuller: { label: 'One disk, /boot fuller', ...disks(BOOT_FULLER), shows: /^(?!.*\/boot).*(76\.8 of 160 GB|>48%)/s },
    fourdisks: { label: 'Four disks', ...disks(LAPTOP), shows: /29%.*86%.*99%.*14%/s },
    nas: { label: 'Twelve disks', hash: '#/overview/hst_web-1', apply: onHost((hub, h) => {
      openOn(hub, diskIncident(h.name, { mount: '/srv/backups', title: `${h.name} disk /srv/backups at 92%`, lede: `/srv/backups on ${h.name} is above 90% used.` }));
      mount(h, NAS());
    }), shows: /71%.*92%.*63%.*19%/s },
    pickgone: { label: 'Chosen disk gone', ...disks(LAPTOP), then: [['click', '[data-arg*="/WD"]'], ['do', unplug]], shows: /^(?!.*29%).*86%.*99%.*14%/s },
    diskbell: { label: 'Disk alerts list', ...disks(LAPTOP), then: [['click', '[data-act=diskbell]']], shows: /Disk alerts.*From the file manager.*Off: no disk rule/s },
    diskoff: { label: 'One disk off', hash: '#/overview/hst_web-1', shows: /alerts off/, apply: onHost((hub, h) => { mount(h, LAPTOP()); h.alerts_off_mounts = ['/']; }), then: [['click', '[data-act=pickdisk][aria-label$="alerts off"]']] },
    nasoff: { label: 'Twelve disks, two off', hash: '#/overview/hst_web-1', shows: /71%.*92%/s, apply: onHost((hub, h) => {
      openOn(hub, diskIncident(h.name, { mount: '/srv/backups', title: `${h.name} disk /srv/backups at 92%`, lede: `/srv/backups on ${h.name} is above 90% used.` }));
      mount(h, NAS());
      h.alerts_off_mounts = ['/srv/surveillance', '/srv/timemachine'];
    }) },
    loneoff: { label: 'The only disk off', hash: '#/overview/hst_web-1', shows: /alerts off/, apply: onHost((hub, h) => { mount(h, LAPTOP().slice(0, 1)); h.alerts_off_mounts = ['/']; }) },
    diskviewer: { label: 'Disk alerts, viewer', hash: '#/overview/hst_web-1', shows: /Only an admin can change this/, apply: onHost((hub, h) => { mount(h, LAPTOP()); h.alerts_off_mounts = ['/']; hub.role = 'viewer'; }), then: [['click', '[data-act=diskbell]']] },
    diskclosed: { label: 'Open alert, switched off', hash: '#/overview/hst_web-1', shows: /Alerts off for/, apply: onHost((hub, h) => {
      openOn(hub, diskIncident(h.name, { mount: '/', title: `${h.name} disk at 92%` }));
      fillDisk(h, 92);
    }), then: [['click', '[data-act=diskbell]'], ['click', '[data-act=diskswitch]']] },
    disk90: { label: 'Disk 92%', hash: '#/overview/hst_web-1', shows: /web-1 disk at 92%|disk 92%/, apply: onHost((hub, h) => {
      openOn(hub, diskIncident(h.name));
      fillDisk(h, 92);
    }) },
    diskgone: { label: 'Disk gone', hash: '#/overview/hst_web-1', shows: /no longer reported|not reported/, apply: onHost((hub, h) => {
      const made = openOn(hub, diskIncident(h.name, { mount: '/data', title: `${h.name} disk /data at 92%`, lede: `/data on ${h.name} is above 90% used.`, opened_at: at(-3 * HOUR), current_value: undefined, current_at: undefined }));
      hub.unread[made.id] = at(-50 * MIN);
      hub.events = [{ id: 9, ts: at(-50 * MIN), kind: 'incident_opened', level: 'warn', host: { id: h.id, name: h.name }, text: `/data is no longer reported by ${h.name}` }];
    }) },
    silent: { label: 'Silent', hash: '#/overview/hst_web-1', shows: /Host unreachable/, apply: onHost((hub, h) => { silent(h, 18); openOn(hub, offlineIncident(h.name)); }) },
    unjudged: { label: 'Not judged, hub offline', hash: '#/overview/hst_web-1', shows: /Not judged since \d\d:\d\d/, apply: onHost((hub, h) => {
      silent(h, 18);
      Object.assign(h, { status: 'pending', status_reason: h.status_reason.replace('No heartbeat', 'Not judged') });
      hub.status.offline_since = at(-18 * MIN);
    }) },
    paused: { label: 'Paused', hash: '#/overview/hst_web-1', shows: /Paused/, apply: onHost((hub, h) => paused(h)) },
    fresh: { label: 'Just installed', hash: '#/overview/hst_web-1', shows: /Waiting for first heartbeat/, apply: onHost((hub, h) => unseen(h)) },
    old: { label: 'Old agent', hash: '#/overview/hst_web-1', shows: /web-1/, apply: onHost((hub, h) => {
      Object.assign(h, { agent_version: '0.0.9', agent_outdated: true, os: 'Debian 10' });
      Object.assign(h.latest, { load1: null, load5: null, load15: null, net_rx_bps: null, net_tx_bps: null, disks: [], disk_used_pct: null, disk_used_bytes: null, disk_total_bytes: null, disk_worst_mount: null, mem_used_pct: null, mem_available_bytes: null, mem_avail_pct: null });
    }) },
    skew: { label: 'Clock is off', hash: '#/overview/hst_web-1', shows: /clock is/, apply: onHost((hub, h) => Object.assign(h.presence, { clock_skewed: true, clock_skew_ms: 7 * MIN })) },
    chartgap: { label: 'Chart with a gap, to touch', hash: '#/overview/hst_web-1', shows: /CPU and memory/, apply: onHost((hub) => { hub.gap = [0.55, 0.65]; }) },
    muted: { label: 'Muted', hash: '#/overview/hst_web-1', shows: /Unmute|Muted/, apply: onHost((hub, h) => {
      hub.silences = [{ id: 'sil_1', rule: null, host: { id: h.id, name: h.name }, incident_id: null, starts_at: at(-10 * MIN), ends_at: at(50 * MIN), reason: null, created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-10 * MIN), ended_at: null, active: true }];
    }) },
  },
  addhost: {
    waiting: { label: 'Waiting', shows: /Waiting for agent heartbeat/, ...addWait([]) },
    connected: { label: 'Connected', shows: /is reporting/, ...addWait([['do', ({ hub, enroll, report }) => { const token = hub.tokens.at(-1); report(hub, token, enroll(hub, token)); }]]) },
    expired: { label: 'Command expired', shows: /expired at/, ...addWait([['do', ({ hub }) => Object.assign(hub.tokens.at(-1), { status: 'expired', expires_at: at(-MIN) })]]) },
    never: { label: 'Never connects', shows: /Nothing has connected yet/, ...addWait([['do', ({ jump }) => jump(61_000)]]) },
  },
  incidents: {
    none: { label: 'None', hash: '#/incidents', shows: /Nothing here right now/, apply: (hub) => calm(hub) },
    new: { label: 'Just opened', hash: inc('disk'), shows: /db-1 disk at 92%/, apply: (hub) => { story(hub, { opened_at: at(-20_000), notify_count: 0 }); } },
    acked: { label: 'Acknowledged', hash: inc('disk'), shows: /Grace Hopper/, apply: (hub) => {
      const i = story(hub, { status: 'ack', acked_at: at(-6 * MIN), acked_by: { id: 'usr_2', display_name: 'Grace Hopper' } });
      tale(hub, i, [6 * MIN, 'acknowledged', 'Acknowledged by Grace Hopper'], ...opening(hub, i));
    } },
    muted: { label: 'Muted', hash: inc('disk'), shows: /Unmute|Muted/, apply: (hub) => {
      const i = story(hub, { muted_until: at(52 * MIN) });
      tale(hub, i, [8 * MIN, 'muted', 'Notifications muted'], ...opening(hub, i));
      hub.silences = [{ id: 'sil_1', rule: { id: 'rul_disk', name: 'Disk almost full' }, host: { id: 'hst_db-1', name: 'db-1' }, incident_id: i.id, starts_at: at(-8 * MIN), ends_at: at(52 * MIN), reason: null, created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-8 * MIN), ended_at: null, active: true }];
    } },
    maintenance: { label: 'In maintenance', hash: inc('disk'), shows: /maintenance/i, apply: (hub) => {
      story(hub, { in_maintenance: true, notify_count: 0 });
      hub.windows = [maintenance('patching', { name: 'Kernel patching', affects: { rules: '*', hosts: ['hst_db-1'] } })];
    } },
    resolved: { label: 'Recovered', hash: inc('disk'), shows: /Recovered/, apply: (hub) => {
      const i = story(hub, { status: 'resolved', resolved_at: at(-4 * MIN), resolve_reason: 'recovered', current_value: undefined, current_at: undefined });
      tale(hub, i, [4 * MIN, 'recovered', recoveredText(38 * MIN)], ...opening(hub, i));
    } },
    reopened: { label: 'Opened again', hash: inc('disk'), shows: /again|Reopened/i, apply: (hub) => {
      const i = story(hub, { opened_at: at(-5 * HOUR), reopened_at: at(-9 * MIN), reopened_count: 1 });
      tale(hub, i, [9 * MIN, 'reopened', 'Reopened by Grace Hopper'], [3 * HOUR, 'recovered', recoveredText(2 * HOUR)], ...opening(hub, i));
    } },
    flood: { label: '30 at once', hash: '#/incidents', shows: /app-29/, apply: (hub) => {
      fleet(hub, many(30));
      hub.hosts.forEach((h, i) => {
        if (i % 3 === 0) silent(h, 4 + i);
        else fillDisk(warnOn(h, `${h.name} disk at ${91 + (i % 8)}%`), 91 + (i % 8));
      });
      alarm(hub);
      hub.incidents.filter((made) => made.metric_key === 'disk').forEach((made, n) => { if (n % 5 === 1) Object.assign(made, { status: 'ack', acked_at: at(-(Date.now() - Date.parse(made.opened_at)) / 2), acked_by: { id: 'usr_2', display_name: 'Grace Hopper' } }); });
    } },
    checks: { label: 'A check fails', hash: inc('api'), shows: /API health is failing/, apply: (hub) => {
      calm(hub);
      const made = openOn(hub, apiIncident());
      failing(hub.checks[1]);
      hub.history.chk_api = days('down', 31);
      tale(hub, made, ...opening(hub, made));
    } },
    forecast: { label: 'Disk will fill', hash: inc('forecast'), shows: /db-1 disk is filling up/, apply: (hub) => {
      calm(hub);
      const db = hub.hosts.find((h) => h.id === 'hst_db-1');
      fillDisk(db, 84);
      db.latest.disks[0].full_in_seconds = 3 * 3600;
      const made = openOn(hub, diskIncident('db-1', { id: 'inc_forecast', rule: { id: 'rul_forecast', name: 'Disk will fill', kind: 'disk_forecast' }, urgency: 'wake', severity: 'crit', title: 'db-1 disk is filling up', lede: 'The disk on db-1 is 84% used, and will be full in about 3 hours at the current rate.', observed_value: 84, current_value: 84, threshold: null, clear_threshold: undefined, clear_for_seconds: undefined }));
      tale(hub, made, ...opening(hub, made));
    } },
    behind: { label: 'Changed by someone else', hash: inc('disk'), shows: /Already resolved by Grace Hopper/, apply: (hub) => { story(hub); }, then: [['wait', '[data-act=move][data-arg=ack]'], ['do', ({ hub }) => {
      hub.move(hub.incidents[0], 'resolved', { id: 'usr_2', display_name: 'Grace Hopper' });
    }], ['click', '[data-act=move][data-arg=ack]']] },
    removed: { label: 'Link to a removed one', hash: inc('gone'), shows: /This incident is not here/, apply: (hub) => { story(hub); } },
  },
  uptime: {
    empty: { label: 'No checks', hash: '#/uptime', shows: /No checks|New check/, apply: (hub) => { calm(hub); hub.checks = []; } },
    healthy: { label: 'All passing', hash: '#/uptime', shows: /API health/, apply: (hub) => calm(hub) },
    failing: { label: 'One failing', hash: '#/uptime/chk_api', shows: /503/, apply: () => {} },
    slow: { label: 'Slow', hash: '#/uptime/chk_website', shows: /slow/i, apply: (hub) => {
      calm(hub);
      Object.assign(hub.checks[0], { slow_ms: 500, status: 'warn' });
      Object.assign(hub.checks[0].last_result, { slow: true, latency_ms: 1840 });
    } },
    cert: { label: 'Certificate expiring', hash: '#/uptime/chk_website', shows: /6 days/, apply: (hub) => {
      calm(hub);
      hub.checks[0].tls_days_left = 6;
      hub.checks[0].last_result.tls_days_left = 6;
      const made = openOn(hub, certIncident(Date.now() + 6 * DAY, { opened_at: at(-8 * DAY) }));
      tale(hub, made, ...opening(hub, made));
    } },
    offline: { label: 'Hub without internet', hash: '#/uptime/chk_website', shows: /The hub has no internet/, apply: (hub) => {
      calm(hub);
      hub.checks.filter((c) => c.type !== 'ping' && !c.host).forEach((c) => Object.assign(c, { config_error: 'hub_offline', status: 'pending' }));
      hub.status.offline_since = at(-12 * MIN);
      hub.status.warnings = ['heartbeat_failing'];
    } },
    noping: { label: 'Ping not permitted', hash: '#/uptime/chk_router', shows: /Ping is not allowed/, apply: (hub) => {
      calm(hub);
      Object.assign(hub.checks[3], { config_error: 'icmp_not_permitted', status: 'pending', last_result: null, last_checked_at: null });
    } },
    paused: { label: 'Paused', hash: '#/uptime/chk_website', shows: /Paused/, apply: (hub) => {
      calm(hub);
      Object.assign(hub.checks[0], { paused: true, paused_at: at(-HOUR), status: 'paused' });
    } },
    hostgone: { label: 'Server was deleted', hash: '#/uptime/chk_database', shows: /db-old · host removed/, apply: (hub) => {
      calm(hub);
      Object.assign(hub.checks[2], { host: null, removed_host_name: 'db-old', name: 'Old database port', target: 'db-old.example.internal:5432' });
    } },
    many: { label: '40 checks', hash: '#/uptime', shows: /service-40/, apply: (hub) => {
      calm(hub);
      hub.checks = Array.from({ length: 40 }, (_, i) => web(`s${i + 1}`, `service-${i + 1}`, `https://service-${i + 1}.example.com/health`, i % 9 === 4 ? { status: 'crit' } : {}));
      hub.checks.filter((c) => c.status === 'crit').forEach((c) => failing(c));
      hub.checks.forEach((c) => { hub.history[c.id] = days(c.status === 'crit' ? 'down' : 'ok'); });
    } },
  },
  logs: {
    soon: { label: 'Coming later', hash: '#/logs', shows: /They come in a later version/ },
  },
  alerts: {
    firing: { label: 'Firing', hash: '#/alerts/rul_disk', shows: /Firing/ },
    pending: { label: 'Pending', ...rulesAt('cpu', (hub, r) => { Object.assign(r.status, { state: 'pending', pending: [{ subject_name: hub.hosts[0].name, alerts_at: at(4 * MIN) }] }); }), shows: /is over the line\. Alerts at \d\d:\d\d if it stays there/ },
    pendingmany: { label: 'Pending on several', ...rulesAt('cpu', (hub, r) => { Object.assign(r.status, { state: 'pending', pending: hub.hosts.slice(0, 3).map((h, i) => ({ subject_name: h.name, alerts_at: at((i + 4) * MIN) })) }); }), shows: /and 2 more are over the line\. Alerts for .* at \d\d:\d\d/ },
    muted: { label: 'Muted', ...rulesAt('disk', (hub, r) => {
      Object.assign(r.status, { state: 'muted', muted_until: at(50 * MIN) });
      hub.silences = [{ id: 'sil_1', rule: { id: r.id, name: r.name }, host: null, incident_id: null, starts_at: at(-10 * MIN), ends_at: at(50 * MIN), reason: null, created_by: { id: 'usr_1', display_name: 'Ada Lovelace' }, created_at: at(-10 * MIN), ended_at: null, active: true }];
    }), shows: /Muted/ },
    notwatched: { label: 'A disk not watched', ...rulesAt('disk', (hub) => { mount(hub.hosts[0], LAPTOP()); hub.hosts[0].alerts_off_mounts = ['/']; }), shows: /Not watched: .+ on web-1/ },
    off: { label: 'Switched off', ...rulesAt('cpu', (hub, r) => Object.assign(r, { enabled: false }) && (r.status.state = 'off')), shows: /Off/ },
    broken: { label: 'Broken', ...rulesAt('cpu', (hub, r) => {
      r.scope = { type: 'host', id: 'hst_gone' };
      r.enabled = false;
      Object.assign(r.status, { state: 'off', health: 'broken', health_message: 'scope host deleted' });
    }), shows: /Its host was deleted/ },
    nodata: { label: 'No data', ...rulesAt('cpu', (hub, r) => { r.status.health = 'no_data'; }), shows: /Nothing in scope reports/ },
    somedata: { label: 'No data from some servers', ...rulesAt('cpu', (hub, r) => { silent(hub.hosts[5], 18); alarm(hub); r.status.no_data = [{ subject_name: hub.hosts[0].name, reason: 'not_reporting' }, { subject_name: hub.hosts[5].name, reason: 'offline' }]; }), shows: /No data from .* is offline and already has its own alert/ },
    held: { label: 'Held back', ...rulesAt('disk', (hub, r) => {
      silent(hub.hosts[5], 18);
      alarm(hub);
      r.status.suppressed = [{ rule_id: r.id, rule_name: r.name, host: { id: 'hst_edge-jk-1', name: 'edge-jk-1' }, check: null, reason: 'host_offline' }];
    }), shows: /edge-jk-1/ },
    badchannel: { label: 'Channel failing', ...channelState((hub, c) => Object.assign(c, { last_test_ok: false, last_test_at: at(-2 * MIN), last_error: 'http_4xx (403)', last_error_at: at(-2 * MIN) })), shows: /ntfy refused it/ },
    topic: { label: 'Telegram channel with a topic', hash: '#/alerts', then: [...channelsTab, ['click', '[data-act=chedit][data-arg=chn_team]'], ['wait', '#ch-message_thread_id']], shows: /Topic ID \(optional\).*Copy Link/s, apply: (hub) => { calm(hub); hub.channels[1].config.message_thread_id = '45'; } },
    reentry: { label: 'Channel needs re-entry', ...channelState((hub, c) => {
      c.needs_reentry = true;
      hub.status.secrets = { state: 'mismatch', needs_reentry: [{ kind: 'channel', id: c.id, label: c.name }] };
    }), shows: /again/ },
    nochannel: { label: 'No channel', hash: '#/alerts', then: channelsTab, shows: /No channel yet/, apply: (hub) => {
      calm(hub);
      hub.channels = [];
      hub.rules.forEach((r) => { r.channels = []; });
      hub.onboarding.channel_tested = false;
    } },
    quiet: { label: 'Quiet hours now', hash: '#/alerts', shows: /Quiet|quiet/, apply: (hub) => {
      const clock = (ms) => new Date(Date.now() + 7 * HOUR + ms).toISOString().slice(11, 16);
      Object.assign(hub.settings, { quiet_enabled: true, quiet_start: clock(-HOUR), quiet_end: clock(3 * HOUR) });
    } },
    maintenance: { label: 'Maintenance windows', hash: '#/alerts', then: maintenanceTab, shows: /Kernel patching/, apply: (hub) => {
      hub.windows = [maintenance('patching', { name: 'Kernel patching', affects: { rules: '*', hosts: ['hst_web-2'] } }),
        weekly('weekly', { name: 'Weekly reboot', weekdays: ['sun'], start_time: '04:00', duration_minutes: 30 })];
    } },
    mwcalendar: { label: 'Maintenance calendar', hash: '#/alerts', then: [...maintenanceTab, ['click', '[data-act=newwin]'], ['wait', '#mw-range'], ['click', '#mw-range']], shows: /Starts.*Ends.*Done/s, apply: calm },
    mwtimes: { label: 'Time wheels of a window', hash: '#/alerts', then: [...maintenanceTab, ['click', '[data-act=newwin]'], ['wait', '#mw-range'], ['click', '#mw-range'], ['type', '#mw-starts-time', '2307'], ['type', '#mw-ends-time', '0052'], ['click', '#mw-starts-time']], shows: /Starts.*Ends.*1 h 45 min.*Done/s, apply: calm },
    mwweekly: { label: 'Time wheels of every week', hash: '#/alerts', then: [...maintenanceTab, ['click', '[data-act=newwin]'], ['wait', '#mw-range'], ['click', '#mw-kind [data-v=weekly]'], ['type', '#mw-start', '23:07'], ['type', '#mw-mins', '105'], ['click', '#mw-start']], shows: /Ends at 00:52 the next day.*Done/s, apply: calm },
    quiethours: { label: 'Time wheels of quiet hours', hash: '#/alerts', then: [['click', '[data-act=qedit]'], ['wait', '#q-quiet_start'], ['type', '#q-quiet_start', '23:07'], ['type', '#q-quiet_end', '07:00'], ['click', '#q-quiet_start']], shows: /Quiet for 7 h 53 min.*Done/s, apply: calm },
    mwrunning: { label: 'Calendar of a running window', hash: '#/alerts', then: [...maintenanceTab, ['click', '[data-act=winedit]'], ['wait', '#mw-range'], ['click', '#mw-range']], shows: /Starts.*Ends.*Done/s, apply: (hub) => {
      calm(hub);
      hub.windows = [maintenance('move', { name: 'Move to the new disk', starts_at: at(-2 * DAY), ends_at: at(DAY) })];
    } },
    heartbeat: { label: 'Heartbeat healthy', hash: '#/alerts', then: channelsTab, shows: /Heartbeat/, apply: beat() },
    beatfail: { label: 'Heartbeat failing', hash: '#/alerts', then: channelsTab, shows: /The last call failed/, apply: beat({ last_error: 'timeout', last_error_at: at(-2 * MIN), last_ok_at: at(-HOUR) }) },
    beatheld: { label: 'Heartbeat held back', hash: '#/alerts', then: channelsTab, shows: /holding it back/, apply: beat({ skipped_reason: 'database_failing' }) },
    noheartbeat: { label: 'No heartbeat URL', hash: '#/alerts', then: channelsTab, shows: /Heartbeat/, apply: (hub) => {
      hub.settings.heartbeat_url_set = false;
      hub.status.heartbeat = {};
      hub.onboarding.heartbeat_configured = false;
    } },
  },
  backups: {
    healthy: { label: 'Healthy', ...backups(() => {}), shows: /Last backup finished/ },
    time: { label: 'Time wheels of the nightly backup', ...backups(() => {}), then: [['wait', '#bk-schedule_time'], ['click', '#bk-schedule_time']], shows: /Back up every night/ },
    never: { label: 'Never run', ...backups((hub) => { hub.runs = []; hub.backup.last_success_at = null; }), shows: /No backup has been made yet/ },
    running: { label: 'Running', ...backups((hub) => {
      const made = run('now', { trigger: 'manual', status: 'running', started_at: at(-3000), finished_at: null, size_bytes: null, sha256: null, downloadable: false });
      Object.defineProperty(made, 'stuck', { value: true });
      hub.runs.unshift(made);
    }), shows: /Backing up now/ },
    failed: { label: 'Failed', ...backups((hub) => { missed(hub); hub.runs.unshift(run('bad', { status: 'failed', error: 'disk_full', started_at: lastNight(), finished_at: lastNight(), size_bytes: null, sha256: null, downloadable: false })); }), shows: /the disk is full/ },
    unplugged: { label: 'Disk unplugged', ...backups((hub) => {
      missed(hub);
      hub.backup.local_dir = '/mnt/usb/hostwatch';
      hub.runs.forEach((r) => { r.downloadable = false; });
      hub.runs.unshift(run('bad', { status: 'failed', error: 'folder_missing', started_at: lastNight(), finished_at: lastNight(), size_bytes: null, sha256: null, downloadable: false }));
    }), shows: /the backup folder is missing/ },
    s3ok: { label: 'S3 healthy', ...backups((hub) => { Object.assign(hub.backup, s3); hub.runs.forEach((r) => { r.s3_status = 'ok'; }); }), shows: /last copy to reach S3/ },
    s3failed: { label: 'S3 failing', ...backups((hub) => {
      Object.assign(hub.backup, s3, { last_error: 's3_access_denied', last_error_at: at(-HOUR) });
      Object.assign(hub.runs[0], { s3_status: 'failed', error: 's3_access_denied' });
      hub.runs.slice(1).forEach((r) => { r.s3_status = 'ok'; });
    }), shows: /refused the key/ },
    s3reentry: { label: 'S3 secret needed again', ...backups((hub) => {
      Object.assign(hub.backup, s3, { s3_needs_reentry: true });
      hub.runs.slice(1).forEach((r) => { r.s3_status = 'ok'; });
      hub.status.secrets = { state: 'mismatch', needs_reentry: [{ kind: 'backup_s3', id: null, label: 'S3 secret key' }] };
    }), shows: /The S3 secret has to be entered again/ },
    stale: { label: 'Out of date', ...backups((hub) => {
      hub.stale = true;
      hub.runs = [run('old', { started_at: wall(3, 4), finished_at: wall(3, 4), size_bytes: 2_400_000 })];
      hub.backup.last_success_at = wall(3, 4);
    }), shows: /No backup for more than/ },
    s3off: { label: 'S3 off', ...offsite(), shows: /Garage or MinIO/ },
    s3setup: { label: 'S3 being set up', ...offsite((hub) => { hub.settings.allow_private_targets = false; }, [['click', '#s3-s3_enabled']]), shows: /first allow addresses on your own network/ },
    s3moved: { label: 'S3 address changed', ...offsite(configured, [['type', '#s3-s3_endpoint', 'http://192.168.1.30:3900'], ['click', '#s3-save']]), shows: /needs the secret key again.*|Type it again/ },
    s3testok: { label: 'S3 test passed', ...offsite(configured, [['click', '[data-act=s3test]']]), shows: /The test passed/ },
    s3testfail: { label: 'S3 test failed', ...offsite((hub) => { configured(hub); hub.probe = { write: 'access_denied' }; }, [['click', '[data-act=s3test]']]), shows: /could not write a test file: the storage refused the key/ },
    iphoneready: { label: 'iPhone Home Screen, second tap', ...backups((hub) => {
      hub.runs.forEach((r) => { hub.routes[`GET /api/v1/backups/${r.id}/download`] = () => new Response('gz', { headers: { 'Content-Type': 'application/gzip', 'Content-Disposition': 'attachment; filename="backup.tar.gz"' } }); });
    }), then: [['wait', '.bk-row'], iphone(async () => { throw Object.assign(new Error('the tap is too old'), { name: 'NotAllowedError' }); }), ['click', '[data-act=bkget]'], ['wait', '[data-act=bkget][aria-label^="Save file"]']], shows: /Save file/ },
    iphonehttp: { label: 'iPhone Home Screen, no HTTPS', ...backups(() => {}), then: [['wait', '.bk-row'], iphone(), ['do', ({ hub }) => hub.push('hub.status_changed', {})]], shows: /without HTTPS this Home Screen app cannot save files/ },
    many: { label: '14 archives', ...backups((hub) => { hub.runs = Array.from({ length: 14 }, (_, i) => run(`${14 - i}`, { started_at: wall(3, i), finished_at: wall(3, i), size_bytes: 2_400_000 - i * 9000 })); }), shows: /Show all 14|14/ },
  },
  hosts: {
    all: { label: 'Groups, servers and commands', ...hostsPage(), shows: /Add host commands/ },
    none: { label: 'No servers, no commands', ...hostsPage((hub) => { fleet(hub, []); hub.tags = []; hub.tokens = []; }), shows: /No Add host command works right now/ },
    many: { label: '30 servers', ...hostsPage((hub) => fleet(hub, many(30))), shows: /Show all 30/ },
    move: { label: 'Moving a server with checks', ...hostsPage(undefined, [['click', '#ho-servers [data-act=hostedit][data-arg=hst_db-1]']]), shows: /moves its check with it/ },
    leaving: { label: 'Moving a server with an open alert', ...hostsPage((hub) => {
      story(hub);
      hub.rules.find((r) => r.id === 'rul_disk').scope = { type: 'group', id: 'grp_1' };
    }, [['click', '#ho-servers [data-act=hostedit][data-arg=hst_db-1]'], ['click', '#he-group .msel-btn'], ['click', '.msel-opt[data-v=grp_2]'], ['do', ({ doc }) => doc.getElementById('he-leaving').scrollIntoView({ block: 'center' })]]), shows: /In Edge these rules stop watching it: Disk almost full.*Saving closes these open alerts/ },
    held: { label: 'Deleting a group in use', ...hostsPage(undefined, [['click', '[data-act=groupdel][data-arg=grp_1]']]), shows: /Production still holds/ },
    spare: { label: 'Deleting a spare group', ...hostsPage(spareGroup, [['click', '[data-act=groupdel][data-arg=grp_2]']]), shows: /Edge nights then covers nothing/ },
    revoke: { label: 'Revoking a command', ...hostsPage(undefined, [['click', '[data-act=commandrevoke]']]), shows: /Servers already added with it keep reporting/ },
  },
  hub: {
    defaults: { label: 'Defaults', ...hubPage(), shows: /These apply to the hub/ },
    advanced: { label: 'Changed in Advanced', ...hubPage((hub) => { Object.assign(hub.settings, { max_hosts: 50, retention_samples_hours: 96 }); }, [['click', '#hub-summary'], ['do', ({ doc }) => doc.getElementById('hub-adv').scrollIntoView()]]), shows: /2 changed from the default/ },
    behind: { label: 'Changed by another admin', ...hubPage(undefined, [['type', '#hub-agent_interval_seconds', '30'], ['do', ({ hub }) => { hub.settings.agent_interval_seconds = 60; hub.push('hub.status_changed', {}); }]]), shows: /Changed meanwhile to 60/ },
    timezones: { label: 'Timezone list open', ...hubPage(undefined, [['click', '#hub-timezone']]), shows: /America\/New_York/ },
    badurl: { label: 'Wrong address', ...hubPage(undefined, [['type', '#hub-public_url', 'hub.example.net/hostwatch'], ['click', '#hub-save-main']]), shows: /xn-- form\..*xn-- form\./ },
    home: { label: 'Home network, checks would stop', ...hubPage((hub) => {
      hub.settings.allow_private_targets = true;
      hub.checks.push(web('nas', 'NAS', 'http://192.168.1.10:5000/', { last_result: { ts: at(-20_000), probe: 'hub', ok: true, slow: false, latency_ms: 4, status_code: 200, error: null, tls_days_left: null, in_maintenance: false, trigger: 'scheduled' } }));
    }, [['click', '#hub-allow_private_targets'], ['click', '#hub-save-main']]), shows: /These stop working/ },
  },
  settings: {
    account: { label: 'Account', hash: '#/settings', shows: /Signed in as ada@example\.com/, apply: (hub) => { hub.email = 'ada@example.com'; } },
    long: { label: 'Long name', hash: '#/settings', shows: /Wolfeschlegelstein/, apply: (hub) => {
      hub.name = 'Adelheid Wolfeschlegelsteinhausenbergerdorff-Featherstonehaugh';
      hub.email = 'adelheid.wolfeschlegelsteinhausenbergerdorff.featherstonehaugh@infrastructure.example.com';
    } },
    alone: { label: 'Only this browser, no tokens', ...account([], (hub) => { hub.sessions = hub.sessions.filter((s) => s.current); hub.apiTokens = []; }), shows: /No tokens\./ },
    revoke: { label: 'Revoking a session', ...account([['click', '[data-act=sessionrevoke]']]), shows: /is signed out\. If you do not recognise it/ },
    token: { label: 'A new token, shown once', ...account([['click', '[data-act=tokennew]'], ['type', '#tk-name', 'Backup script'], ['click', '#pp-create']]), shows: /shown only this once/ },
    password: { label: 'Wrong current password', ...account(changePassword, refuse('POST /api/v1/me/password', 401, 'invalid_credentials')), shows: /That is not your current password/ },
    renaming: { label: 'Name not saved yet', ...account([['type', '#ac-name', 'Ada King']]), shows: /Not saved yet/ },
  },
  users: {
    team: { label: 'A team', ...users(), shows: /Grace Hopper/ },
    alone: { label: 'Only you', ...users([], (hub) => { hub.users = hub.users.slice(0, 1); hub.invites = []; hub.apiTokens = []; }), shows: /No invite is waiting/ },
    only: { label: 'The only active admin', ...users([['click', '[data-act=person][data-arg=usr_1]'], ['wait', '#pp-close']], (hub) => { hub.users = [hub.users[0], person(3, 'Alan Turing')]; }), shows: /only active admin/ },
    demote: { label: 'Demoting an admin', ...users(manage('usr_2', 'role')), shows: /can look but not change anything/ },
    disable: { label: 'Disabling a person', ...users(manage('usr_3', 'access')), shows: /signed out everywhere and cannot sign in/ },
    link: { label: 'A new invite link, shown once', ...users([['click', '[data-act=invite]'], ['type', '#in-email', 'sam@example.com'], ['click', '#pp-create']]), shows: /shown only this once/ },
    taken: { label: 'Invite for an address with an account', ...users([['click', '[data-act=invite]'], ['type', '#in-email', 'grace@example.com'], ['click', '#pp-create']], refuse('POST /api/v1/invites', 409, 'email_taken')), shows: /already has an account/ },
  },
};

export const BANNERS = {
  http: { label: 'Plain HTTP', shows: /This hub is on plain HTTP/, apply: (hub) => { hub.https = false; } },
  wake: { label: 'Wake channels failing', shows: /Wake alerts cannot be delivered/, apply: (hub) => { Object.assign(hub.channels[0], { last_error: 'timeout', last_error_at: at(-2 * MIN) }); } },
  stale: { label: 'Backups stale', shows: /Backups are stale/, apply: (hub) => { hub.stale = true; hub.runs = [run('old', { started_at: wall(3, 4), finished_at: wall(3, 4), size_bytes: 2_400_000 })]; } },
  s3stale: { label: 'S3 copies stale', shows: /Backups to S3 are stale/, apply: (hub) => {
    hub.stale = true;
    Object.assign(hub.backup, s3, { last_error: 's3_connect_failed', last_error_at: at(-HOUR) });
    hub.runs = [...nightly().map((r) => ({ ...r, s3_status: 'failed', error: 's3_connect_failed' })), run('old', { started_at: wall(3, 4), finished_at: wall(3, 4), s3_status: 'ok' })];
  } },
  failed: { label: 'Last backup failed', shows: /The last backup failed/, apply: (hub) => { hub.runs.unshift(run('bad', { status: 'failed', error: 'disk_full', size_bytes: null, sha256: null, downloadable: false })); } },
  heartbeat: { label: 'Heartbeat not answering', shows: /heartbeat URL is not answering/, apply: (hub) => { beat({ last_error: 'timeout', last_error_at: at(-2 * MIN), last_ok_at: at(-HOUR) })(hub); } },
  ...Object.fromEntries([
    ['alert_engine_stalled', 'alert engine', /alert engine has not finished/], ['check_scheduler_stalled', 'uptime checks', /Uptime checks have not run/],
    ['alert_dispatch_stalled', 'alert dispatch', /not been prepared for sending/], ['notification_sender_stalled', 'notification sender', /Notifications have not been sent/],
    ['database_failing', 'database', /cannot write or read its database/], ['data_folder_not_writable', 'data folder', /cannot write its data folder/], ['restarted_repeatedly', 'restarts', /restarted or stalled several times/],
    ['hub_stalling', 'stalls', /stalled or restarted several times/],
  ].map(([reason, name, shows]) => [`held_${reason}`, { label: `Heartbeat held back: ${name}`, shows, apply: beat({ skipped_reason: reason, last_ok_at: at(-HOUR) }) }])),
  held_channels_need_reentry: { label: 'Heartbeat held back: channels', shows: /needs its settings entered again, so no alert/, banners: 3, apply: (hub) => {
    hub.channels.forEach((c) => { c.needs_reentry = true; });
    hub.status.secrets = { state: 'mismatch', needs_reentry: hub.channels.map((c) => ({ kind: 'channel', id: c.id, label: c.name })) };
    beat({ skipped_reason: 'channels_need_reentry', last_ok_at: at(-HOUR) })(hub);
  } },
  stalling: { label: 'Hub keeps stalling', shows: /The hub keeps stalling/, apply: (hub) => { hub.stalling = true; } },
  hosts: { label: 'Host limit reached', shows: /The host limit is reached/, apply: (hub) => { hub.settings.max_hosts = hub.hosts.length; } },
  secrets: { label: 'Secrets unreadable', shows: /Saved secrets cannot be read/, apply: (hub) => {
    hub.status.secrets = { state: 'mismatch', needs_reentry: [{ kind: 'channel', id: 'chn_phone', label: 'Phone' }, { kind: 'backup_s3', id: null, label: 'S3 secret key' }] };
  } },
  restored: { label: 'Restored from backup', shows: /Restored from a backup on/, apply: (hub) => { Object.assign(hub.status, { restored_at: at(-HOUR), restored_backup_at: at(-9 * HOUR) }); } },
  grace: { label: 'Alerts paused after restore', shows: /Offline alerts are paused/, apply: (hub) => { hub.status.restore_grace_until = at(9 * MIN); } },
  internet: { label: 'Hub without internet', shows: /The hub has no internet\. Nothing outside your network has answered since \d\d:\d\d/, apply: (hub) => { hub.status.offline_since = at(-12 * MIN); } },
  names: { label: 'Hub without DNS', shows: /The hub cannot look up names\. This has failed since \d\d:\d\d/, apply: (hub) => { hub.status.dns_failing_since = at(-12 * MIN); } },
};

const first = (hub) => hub.hosts[0];
const joinFirst = (hub) => {
  hub.hosts = [server('web-1', { group: 'ungrouped', role: null, region: null, disk: 58, address: '203.0.113.30' })];
  hub.onboarding.host_added = true;
};
const addPhone = (hub) => {
  hub.channels = CHANNELS().slice(0, 1);
  const [{ id, name, type }] = hub.channels;
  hub.rules.forEach((r) => { r.channels = r.urgency === 'log' ? [] : [{ id, name, type }]; });
  hub.onboarding.channel_tested = true;
};
function alertFirst(hub) {
  if (hub.incidents.length) return;
  const h = first(hub) ?? (joinFirst(hub), first(hub));
  const made = diskIncident(h.name, { title: `${h.name} disk at 93%`, opened_at: at(), observed_value: 93, current_value: 93 });
  fillDisk(h, 93);
  Object.assign(h, { status: 'warn', status_reason: made.title, open_incident_count: 1 });
  log(hub, 'incident_opened', 'warn', h, made.title);
  tale(hub, made, ...opening(hub, made));
  fire(hub, 'disk', { host: h.name }, 0, 93, made.id);
  hub.open(made);
}
function recoverFirst(hub) {
  const made = hub.incidents.find((i) => i.status !== 'resolved');
  if (!made) return;
  const h = first(hub);
  fillDisk(h, 61);
  Object.assign(made, { current_value: undefined, current_at: undefined });
  hub.move(made, 'resolved', null, 'recovered');
}
const incidentNow = (hub) => hub.incidents[0];

export const FLOW = [
  { id: 'setup', title: 'Set up the hub', hint: 'Any 12-character code works. Then any email and a password of 12 characters or more.', hash: '#/overview', done: (hub) => !hub.needsSetup, finish: (hub) => Object.assign(hub, { needsSetup: false }) },
  { id: 'login', title: 'Sign in', hint: 'Use any email and password.', hash: '#/overview', done: (hub) => hub.signedIn, finish: (hub) => Object.assign(hub, { signedIn: true }) },
  { id: 'host', title: 'Add the first server', hint: 'Press Add host, create the command and copy it. The server appears a few seconds later.', hash: '#/overview', done: (hub) => hub.hosts.some((h) => h.latest), finish: joinFirst },
  { id: 'channel', title: 'Add a channel', hint: 'Add ntfy from the first steps, then send a test.', hash: '#/overview', done: (hub) => hub.channels.some((c) => c.last_test_ok), finish: addPhone },
  { id: 'alert', title: 'The first alert', hint: 'A disk fills up. Open the incident when it arrives.', hash: '#/overview', link: '#/incidents', after: 3000, arrive: alertFirst, done: (hub, hash) => !!incidentNow(hub) && hash.startsWith(`#/incidents/${incidentNow(hub).id}`), finish: alertFirst },
  { id: 'ack', title: 'Acknowledge it', hint: 'Press Acknowledge on the incident.', hash: '#/incidents/inc_disk', done: (hub) => !!incidentNow(hub) && incidentNow(hub).status !== 'open', finish: (hub) => hub.move(incidentNow(hub), 'ack', hub.people.me) },
  { id: 'recover', title: 'It recovers', hint: 'Old logs are rotated away. The hub notices and closes the incident.', hash: '#/incidents/inc_disk', after: 5000, arrive: recoverFirst, done: (hub) => incidentNow(hub)?.status === 'resolved', finish: recoverFirst },
  { id: 'backup', title: 'Back up the hub', hint: 'Open Backups and press Back up now.', hash: '#/overview', link: LIST, done: (hub) => hub.runs.some((r) => r.status === 'ok'), finish: (hub) => {
    hub.runs = [run('1', { trigger: 'manual', started_at: at(-MIN), finished_at: at(-MIN) })];
    hub.backup.last_success_at = hub.runs[0].finished_at;
    hub.onboarding.backup_succeeded = true;
  } },
  { id: 'invite', title: 'Invite someone', hint: 'Open the invite link as the new person and create the account.', ...invitePage, prepare: invite({ expires_at: at(6 * DAY) }), done: (hub) => hub.createdVia === 'invite', finish: (hub) => Object.assign(hub, { signedIn: true, invite: null, name: 'Sam Rivera', email: 'sam@example.com', role: 'viewer', createdVia: 'invite' }) },
  { id: 'done', title: 'Done', hint: 'You are signed in as the invited viewer. Start over to run it again.', hash: '#/overview', done: () => false, finish: () => {} },
];
