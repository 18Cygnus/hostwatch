import { expect, test, type Page, type Request } from '@playwright/test';
import { spawn } from 'node:child_process';
import { cpSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, counted, errors, guard, startHub, web, withinTheLimit } from './app';

const address = '127.0.0.1:4174';
const origin = `http://${address}`;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };
const evil = '<img src=x onerror=alert(1)>';
const demo = /db-primary|edge-sg|api-prod|tokokita|103\.28|Dimas|Ops team|on call|Biznet|v0\.4|WIB|healthchecks/;

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let setupCode = '';

async function start() {
  hub = await startHub(dir, address);
  setupCode = hub.code || setupCode;
}

const stop = () => hub?.stop();

test.describe.configure({ mode: 'serial' });
test.use({ baseURL: origin });
test.beforeEach(async ({ context }) => {
  counted(context);
  await withinTheLimit();
});

test.beforeAll(async () => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-release-'));
  buildHub(dir);
  await start();
});

test.afterAll(async () => {
  await stop();
  rmSync(dir, { recursive: true, force: true });
});

const signIn = async (page: Page) => expect((await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: admin })).status()).toBe(200);
const view = (page: Page) => page.locator('#view');

test('FR_UI_02 FR_SETUP_03 a fresh hub, a signed-out browser and a session signed in through the API', async ({ page }) => {
  const csp = await guard(page);
  await page.goto('/#/settings');
  await expect(page.getByRole('heading', { name: 'Set up hostwatch' })).toBeVisible();
  const setup = await page.request.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: setupCode, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Tokyo' },
  });
  expect(setup.status()).toBeLessThan(300);
  await page.context().clearCookies();
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await signIn(page);
  await page.reload();
  await expect(view(page)).toContainText('Appearance');
  expect(page.url()).toContain('#/settings');
  await csp();
});

test('FR_UI_01 U2_8 a release build shows the hub and no demo data', async ({ page }) => {
  const seen = errors(page);
  const refused: string[] = [];
  page.on('response', (response) => response.status() >= 400 && refused.push(new URL(response.url()).pathname));
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/?data=worst&state=offline#/overview');
  await expect(view(page)).toContainText('No hosts yet');
  await expect(view(page)).toContainText('0 of 4 done');
  await expect(page.locator('#sb-live')).toHaveClass('sb-live');
  await expect(page.locator('#side .nav-i')).toHaveText(['Overview', 'Incidents', 'Logs Soon', 'Uptime checks', 'Alert rules', 'Settings', 'Backups']);
  await expect(page.locator('#side .side-foot')).toContainText('Ada Lovelace');
  expect(await page.locator('body').innerText()).not.toMatch(demo);
  await page.keyboard.press('Control+k');
  await expect(page.locator('#cmdk-list')).not.toContainText(/Simulate/);
  expect(refused).toEqual([]);
  expect(seen).toEqual([]);
  await csp();
});

test('FR_UI_03 U2_4 a hub that stops is offline within 10 s and live again without a reload', async ({ page }) => {
  await signIn(page);
  await page.goto('/');
  await expect(page.locator('#sb-live')).toHaveAttribute('data-tip', 'Live');
  await page.evaluate(() => ((window as any).hwSameDocument = true));
  await stop();
  await expect(page.locator('#dstate')).toContainText('Connection lost', { timeout: 10_000 });
  await expect(page.locator('#sb-live')).toHaveClass(/offline/);
  await start();
  await expect(page.locator('#sb-live')).toHaveClass('sb-live', { timeout: 40_000 });
  await expect(page.locator('#dstate')).toBeHidden();
  expect(await page.evaluate(() => (window as any).hwSameDocument)).toBe(true);
});

const api = async (page: Page, method: string, url: string, data?: object) => {
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  return page.request.fetch(url, { method, headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data });
};
const listed = async (page: Page) => (await (await page.request.get('/api/v1/hosts')).json()).items as { id: string; name: string; status: string }[];

let agent: ChildProcess | undefined;
let load: (value: string) => void;
const run = (name: string, token: string) => {
  const proc = path.join(dir, 'proc');
  cpSync(path.join(web, '../internal/agent/collect/testdata/container/proc'), proc, { recursive: true });
  load = (value) => writeFileSync(path.join(proc, 'loadavg'), `${value} ${value} ${value} 1/100 1\n`);
  load('0.11');
  agent = spawn(path.join(dir, 'hw'), ['agent', 'run', '--allow-insecure-http', '--hub', origin, '--name', name, '--interval', '10', '--creds-file', path.join(dir, 'agent.json')], {
    env: { ...process.env, HW_TOKEN: token, HW_PROC_ROOT: proc },
  });
};
test.afterAll(() => void agent?.kill());

test('FR_UI_05 U3_1 U3_11 from an empty hub, with the keyboard only, Add host turns green within 5 s of the first push', async ({ page }) => {
  test.setTimeout(90_000);
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/#/overview');
  const trigger = page.locator('#top [data-act=addhost]');
  await trigger.focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('#ah-grp .msel-btn')).toBeFocused();
  for (let i = 0; i < 20 && !(await page.locator('#ah-create').evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(page.locator('#ah-copy')).toBeFocused();
  await expect(page.locator('#modal-scrim .m-warn')).toContainText(['runs as root', 'Other machines cannot reach this address']);
  const command = await page.locator('#ah-code').innerText();
  expect(command).toContain(`curl -fsSL '${origin}/install.sh' | sudo sh -s -- --token hwe_`);
  expect(command).toContain('--allow-insecure-http');
  await expect(page.getByRole('status').filter({ hasText: 'Waiting for agent heartbeat' })).toBeVisible();
  run('e2e-agent', /--token (\S+)/.exec(command)![1]);
  await expect.poll(async () => (await listed(page))[0]?.status, { timeout: 40_000, intervals: [250] }).toBe('ok');
  await expect(page.locator('#ah-wait')).toContainText('e2e-agent is reporting', { timeout: 5_000 });
  await expect(page.locator('tr.row')).toContainText('e2e-agent', { timeout: 5_000 });
  await page.keyboard.press('Escape');
  await expect(page.locator('#modal-scrim')).toBeHidden();
  await expect(trigger).toBeFocused();
  await expect(view(page)).toContainText('1 of 4 done');
  expect(seen).toEqual([]);
  await csp();
});

test('FR_HUB_07 FR_UI_13 the stream updates the row of a real agent without a list request', async ({ page }) => {
  test.setTimeout(90_000);
  const seen = errors(page);
  await signIn(page);
  await page.goto('/#/overview');
  const row = page.locator('tr.row');
  await expect(row).toContainText('0.11', { timeout: 30_000 });
  await expect(row).toContainText('0 Mb/s', { timeout: 30_000 });
  await page.waitForTimeout(1000);
  const asked: string[] = [];
  page.on('request', (request) => new URL(request.url()).pathname === '/api/v1/hosts' && asked.push(request.url()));
  const element = await row.elementHandle();
  load('0.22');
  await expect(row).toContainText('0.22', { timeout: 30_000 });
  expect(await row.evaluate((now, before) => now === before, element)).toBe(true);
  expect(asked).toEqual([]);
  expect(seen).toEqual([]);
});

test('FR_METRIC_06 U3_7 the chart of the real host says what GET series answers', async ({ page }) => {
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/#/overview');
  await page.locator('tr.row').click();
  const [host] = await listed(page);
  await expect(page).toHaveURL(new RegExp(`#/overview/${host.id}$`));
  for (const [range, points] of [['1h', 60], ['24h', 96], ['7d', 84]] as const) {
    const answer = page.waitForResponse((r) => r.url().includes(`/series?`) && r.url().includes(`range=${range}`));
    if (range === '24h') await page.locator('[data-act=range][data-arg="1h"]').click();
    await page.locator(`[data-act=range][data-arg="${range}"]`).click();
    const body = await (await answer).json();
    const cpu = body.series.find((s: any) => s.metric === 'cpu_pct').avg as (number | null)[];
    const mem = body.series.find((s: any) => s.metric === 'mem_used_pct').avg as (number | null)[];
    const value = (v: number | null) => (v == null ? '—' : `${+v.toFixed(1)}%`);
    await expect(page.locator('.tips i')).toHaveCount(points);
    expect(await page.locator('.tips i').evaluateAll((all) => all.map((e) => (e as HTMLElement).dataset.tip))).toEqual(cpu.map((v, i) => (v == null && mem[i] == null ? 'No data' : `CPU ${value(v)} · Memory ${value(mem[i])}`)));
    await expect(view(page)).not.toContainText(/NaN|null|undefined/);
  }
  await page.locator('[data-act=range][data-arg="1h"]').click();
  await page.locator('.tips i').last().hover();
  await expect(page.locator('.tip')).toBeVisible();
  await page.setViewportSize({ width: 1440, height: 500 });
  await page.locator('.detail').evaluate((pane) => (pane.scrollTop = 120));
  await page.locator('[data-act=range][data-arg="7d"]').evaluate((button: HTMLElement) => button.click());
  await expect(view(page)).toContainText('last 7 days');
  expect(await page.locator('.detail').evaluate((pane) => pane.scrollTop)).toBe(120);
  expect(seen).toEqual([]);
  await csp();
});

test('FR_METRIC_07 U3_8 the KPIs and the first steps match GET /hosts/summary and GET /hub/status', async ({ page }) => {
  await signIn(page);
  await page.goto('/#/overview');
  const summary = await (await page.request.get('/api/v1/hosts/summary')).json();
  const { onboarding } = await (await page.request.get('/api/v1/hub/status')).json();
  await expect(page.locator('.strip .stat .v')).toHaveText([`${summary.total}`, `${summary.healthy}`, `${summary.warning}`, `${summary.down}`, summary.avg_cpu_pct == null ? '—' : `${Math.round(summary.avg_cpu_pct)}%`, `${Math.round((summary.egress_bps * 8) / 1e6)}Mb/s`]);
  expect(onboarding.host_added).toBe(true);
  await expect(page.locator('.steps')).toContainText('1 of 4 done');
});

test('FR_AGENT_12 N_1 a real push from a clock 400 s behind is marked on host detail', async ({ page }) => {
  await signIn(page);
  const { secret } = await (await api(page, 'POST', '/api/v1/enrollment-tokens', {})).json();
  const info = { hostname: 'slow-clock', cores: 2, ram_total_bytes: 2 ** 31 };
  const version = { protocol_version: 1, agent_version: '0.1.0', host: info };
  const enrolled = await (await page.request.post('/agent/v1/enroll', { headers: { Authorization: `Bearer ${secret}` }, data: version })).json();
  const late = new Date(Date.now() - 400_000).toISOString();
  const pushed = await page.request.post('/agent/v1/push', { headers: { Authorization: `Bearer ${enrolled.agent_secret}` }, data: { ...version, sent_at: late, interval_seconds: 15, samples: [{ ts: late }] } });
  expect(pushed.status()).toBe(200);
  await page.goto(`/#/overview/${enrolled.host_id}`);
  await expect(page.locator('.detail .m-warn')).toContainText('This server’s clock is 6 min behind the hub’s.');
  expect((await api(page, 'DELETE', `/api/v1/hosts/${enrolled.host_id}`)).status()).toBe(204);
});

test('FR_UI_01 U3_4 without the clipboard API the command is copied by selection or left selected', async ({ page }) => {
  await signIn(page);
  await page.addInitScript(() => Object.defineProperty(navigator, 'clipboard', { value: undefined }));
  await page.goto('/#/overview');
  await page.locator('#top [data-act=addhost]').click();
  await page.locator('#ah-create').click();
  await page.locator('#ah-copy').click();
  await expect(page.locator('#ah-copy')).toHaveText(/Copied|Press/);
  expect(await page.evaluate(() => getSelection()!.toString())).toBe(await page.locator('#ah-code').innerText());
  await page.locator('#ah-seg [data-m=docker_compose]').click();
  const bottom = (selector: string) => page.locator(selector).evaluate((e) => e.getBoundingClientRect().bottom);
  await page.waitForTimeout(600);
  expect((await bottom('#ah-done')) - (await bottom('#modal-scrim .modal'))).toBeLessThan(0);
});

test('FR_HOST_06 U3_9 pause, rename and delete show in a second tab', async ({ page, context }) => {
  const seen = errors(page);
  await signIn(page);
  await page.goto('/#/overview');
  const other = await context.newPage();
  await other.goto('/#/overview');
  await expect(other.locator('tr.row')).toContainText('e2e-agent');
  await page.locator('tr.row').click();
  await page.locator('[data-act=hostpause]').click();
  await expect(page.locator('[data-act=hostpause]')).toHaveText('Resume');
  await expect(other.locator('tr.row')).toContainText('Paused');
  await page.locator('[data-act=hostpause]').click();
  await expect(other.locator('tr.row')).not.toContainText('Paused');
  await page.locator('[data-act=hostedit]').click();
  await page.locator('#he-name').fill('renamed-agent');
  await page.locator('#he-role').fill('Test host');
  await page.locator('#he-save').click();
  await expect(page.locator('.dhead h1')).toHaveText('renamed-agent');
  await expect(other.locator('tr.row')).toContainText('renamed-agent');
  agent?.kill();
  await page.locator('[data-act=hostedit]').click();
  await page.locator('#he-delete').click();
  await expect(page.locator('#modal-scrim')).toContainText('metrics and events are removed');
  await page.locator('#he-delete-yes').click();
  await expect(view(page)).toContainText('No hosts yet');
  await expect(other.locator('#view')).toContainText('No hosts yet');
  expect(seen).toEqual([]);
});

test('FR_UI_03 FR_HUB_07 O3 seven tabs over plain HTTP: tabs hidden for a minute give their connection back', async ({ page, context }) => {
  await signIn(page);
  await page.close();
  await context.addInitScript(() => Object.defineProperty(document, 'hidden', { configurable: true, get: () => !!(window as any).hwHidden }));
  const turn = (tab: Page, hidden: boolean) =>
    tab.evaluate((to) => {
      (window as any).hwHidden = to;
      document.dispatchEvent(new Event('visibilitychange'));
    }, hidden);
  const live = (tab: Page) => expect(tab.locator('#sb-live')).toHaveAttribute('data-tip', 'Live');
  const connected = (tab: Page) => tab.waitForResponse((response) => response.url().endsWith('/api/v1/stream') && response.ok());
  const open = async (tab: Page) => {
    await Promise.all([connected(tab), tab.goto('/', { timeout: 10_000 })]);
    await live(tab);
  };
  const streams = new Set<Request>();
  context.on('request', (request) => request.url().endsWith('/api/v1/stream') && streams.add(request));
  context.on('requestfinished', (request) => streams.delete(request));
  context.on('requestfailed', (request) => streams.delete(request));
  const tabs: Page[] = [];
  for (let i = 0; i < 6; i += 1) {
    const tab = await context.newPage();
    await tab.clock.install();
    await open(tab);
    await turn(tab, true);
    tabs.push(tab);
  }
  const hung = await context.newPage();
  await expect(hung.goto('/', { timeout: 3000 })).rejects.toThrow(/Timeout/);
  await hung.close();
  expect(streams.size).toBe(6);
  await context.clock.fastForward(61_000);
  await expect.poll(() => streams.size).toBe(0);
  const seventh = await context.newPage();
  await open(seventh);
  await expect.poll(() => streams.size).toBe(1);
  const read = tabs[0].waitForResponse((response) => response.url().includes('/api/v1/hosts') && [200, 304].includes(response.status()));
  const streamed = connected(tabs[0]);
  await turn(tabs[0], false);
  await Promise.all([read, streamed]);
  await live(tabs[0]);
  await expect.poll(() => tabs[1].evaluate('STORE.state.error === null'), { message: 'a read refused for its rate is read again', timeout: 30_000 }).toBe(true);
  await turn(tabs[1], true);
  await tabs[1].clock.fastForward(61_000);
  await tabs[1].route('**/api/v1/stream', () => {});
  await turn(tabs[1], false);
  await expect(tabs[1].locator('#sb-live')).toHaveAttribute('data-tip', 'Stale');
  await expect(tabs[1].locator('#dstate')).toContainText('Reconnecting…');
});

test('AC_SEC_05 FR_UI_14 hostile strings from the hub are text in a real browser', async ({ page }) => {
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  expect((await page.request.patch('/api/v1/me', { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: { display_name: evil } })).status()).toBe(200);
  const host = { id: 'hst_1', name: evil, group: { id: 'grp_1', name: evil }, tags: [], status: 'crit', status_reason: evil, paused: false, region: evil, os: evil, presence: { state: 'offline', last_seen_at: new Date().toISOString(), clock_skewed: false }, latest: null, open_incident_count: 0, created_at: new Date().toISOString() };
  await page.route('**/api/v1/hosts?*', (route) => route.fulfill({ json: { items: [host], next_cursor: null } }));
  await page.route('**/api/v1/events?*', (route) => route.fulfill({ json: { items: [{ id: 1, ts: new Date().toISOString(), kind: 'host_offline', level: 'crit', host: { id: 'hst_1', name: evil }, text: evil }], next_cursor: null } }));
  await page.goto('/');
  await expect(page.locator('tr.row')).toContainText(evil);
  await expect(page.locator('#side .side-foot')).toContainText(evil);
  await page.keyboard.press('Control+k');
  await page.keyboard.type('img');
  await expect(page.locator('#cmdk-list')).toContainText(evil);
  await expect(page.locator('img')).toHaveCount(0);
  expect(seen.filter((line) => !line.includes('429'))).toEqual([]);
  await csp();
});

test('FR_UI_13 U2_9 eight hours of updates for thirty hosts leave nodes, listeners and heap flat', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'reads the Chromium performance counters');
  test.setTimeout(180_000);
  await signIn(page);
  const now = new Date().toISOString();
  const hosts = Array.from({ length: 30 }, (_, i) => ({ id: `hst_${i}`, name: `node-${i}`, group: { id: 'grp_1', name: 'Fleet' }, tags: [], status: 'ok', paused: false, presence: { state: 'online', last_seen_at: now, clock_skewed: false }, latest: { sampled_at: now, cpu_pct: 10, mem_used_pct: 20, disk_used_pct: 30, load15: 0.5 }, open_incident_count: 0, created_at: now }));
  await page.route('**/api/v1/hosts?*', (route) => route.fulfill({ json: { items: hosts, next_cursor: null } }));
  await page.addInitScript(() => {
    const real = window.fetch;
    window.fetch = async (input, init) => {
      if (!String(input).endsWith('/stream')) return real(input, init);
      const body = new ReadableStream({ start: (control) => Object.assign(window, { hwPush: (text: string) => control.enqueue(new TextEncoder().encode(text)) }) });
      return new Response(body, { headers: { 'Content-Type': 'text/event-stream' } });
    };
  });
  await page.goto('/');
  await expect(page.locator('tr.row')).toHaveCount(30);
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('Performance.enable');
  const counters = async () => {
    await page.waitForTimeout(500);
    await cdp.send('HeapProfiler.collectGarbage');
    const { metrics } = await cdp.send('Performance.getMetrics');
    return Object.fromEntries(metrics.map((m) => [m.name, m.value]));
  };
  const run = (first: number, rounds: number) =>
    page.evaluate(
      async ([list, from, count]) => {
        let id = from * list.length;
        for (let round = 0; round < count; round += 1) {
          const text = list.map((h) => `id: ${++id}\nevent: host.updated\ndata: ${JSON.stringify({ host_id: h.id, status: 'ok', presence_state: 'online', latest: { ...h.latest, cpu_pct: 10 + (round % 7) } })}\n\n`).join('');
          (window as any).hwPush(text);
          await new Promise((done) => setTimeout(done));
        }
      },
      [hosts, first, rounds] as const,
    );
  await run(0, 100);
  const before = await counters();
  await run(100, 1920);
  await expect(page.locator('[data-live="h-cpu-hst_0"]')).toHaveText(`${10 + (1919 % 7)}%`);
  const after = await counters();
  expect(Math.abs(after.Nodes - before.Nodes)).toBeLessThan(100);
  expect(after.JSEventListeners - before.JSEventListeners).toBeLessThan(10);
  expect(after.JSHeapUsedSize - before.JSHeapUsedSize).toBeLessThan(3_000_000);
});

for (const [asset, shown] of [['app.js', 'hostwatch could not start'], ['theme-boot.js', 'hostwatch could not start'], ['app.css', 'hostwatch could not start']] as const) {
  test(`FR_UI_04 U2_10 a ${asset} that fails to load leaves a readable message`, async ({ page }) => {
    await page.route(`**/${asset}`, (route) => route.abort());
    await page.goto('/');
    await expect(page.getByRole('alert')).toContainText(shown);
  });
}

const long = `${'a'.repeat(30)}-${'b'.repeat(33)}`;
for (const width of [390, 768, 1440]) {
  test(`FR_UI_01 U3_6 every state, long and non-Latin names and extreme numbers fit at ${width} px`, async ({ page }) => {
    const seen = errors(page);
    await page.setViewportSize({ width, height: 900 });
    await signIn(page);
    const now = new Date().toISOString();
    const base = (id: string, name: string, more: object = {}) => ({ id, name, group: { id: 'grp_1', name: 'Disaster recovery (Singapore) and other long group names' }, tags: [], status: 'ok', paused: false, role: 'ロール'.repeat(30), provider: 'P'.repeat(60), region: 'Jakarta', address: '2001:0db8:85a3:0000:0000:8a2e:0370:7334', os: 'Oracle Linux Server 9.4 (Plow) with a very long name', cores: 512, ram_total_bytes: 8 * 2 ** 50, open_incident_count: 0, created_at: now, presence: { state: 'online', last_seen_at: now, clock_skewed: false }, latest: { sampled_at: now, cpu_pct: 100, mem_used_pct: 100, disk_used_pct: 100, disk_used_bytes: 9e18, disk_total_bytes: 9.2e18, disk_worst_mount: `/var/lib/${'x'.repeat(200)}`, load15: 1000, net_rx_bps: 1.25e11, net_tx_bps: 1.25e11, uptime_seconds: 3e9 }, ...more });
    const none = { sampled_at: now, cpu_pct: null, mem_used_pct: null, disk_used_pct: null, load15: null, net_rx_bps: null, net_tx_bps: null, uptime_seconds: null };
    const hosts = [base('hst_long', long, { region: 'W'.repeat(60) }), base('hst_cjk', 'サーバー-数据库-сервер-خادم', { region: '区'.repeat(60) }), base('hst_none', 'no-values', { latest: none, role: null, provider: null, region: null, address: null, os: null, cores: null, ram_total_bytes: null }), base('hst_warn', 'warn', { status: 'warn', status_reason: 'CPU above 85% for 18 minutes on the busiest of all the cores' }), base('hst_crit', 'crit', { status: 'crit', status_reason: 'No heartbeat since 2 Jan 15:04', presence: { state: 'offline', last_seen_at: '2026-01-02T15:04:00Z', clock_skewed: false }, latest: null }), base('hst_pend', 'pending', { status: 'pending', status_reason: 'Waiting for first heartbeat', presence: { state: 'never_seen', clock_skewed: false }, latest: null }), base('hst_paus', 'paused', { status: 'paused', paused: true })];
    await page.route('**/api/v1/hosts?*', (route) => route.fulfill({ json: { items: hosts, next_cursor: null } }));
    await page.route('**/api/v1/metrics/sparklines?*', (route) => route.fulfill({ json: { hosts: {} } }));
    await page.route('**/api/v1/hosts/*/series?*', (route) => {
      const values = Array.from({ length: 96 }, (_, i) => (i > 20 && i < 30 ? null : i % 2 ? 100 : 0));
      return route.fulfill({ json: { range: '24h', from: new Date(Date.now() - 86_400_000).toISOString(), to: now, buckets: values.map((_, i) => new Date(Date.now() - (96 - i) * 900_000).toISOString()), no_data_since: null, series: ['cpu_pct', 'mem_used_pct', 'disk_used_pct', 'net_rx_bps', 'net_tx_bps'].map((metric) => ({ metric, avg: values, max: values })) } });
    });
    await page.route('**/api/v1/events?*', (route) => route.fulfill({ json: { items: [{ id: 1, ts: now, kind: 'check_state', level: 'crit', host: { id: 'hst_long', name: long }, text: 'x'.repeat(200) }], next_cursor: null } }));
    const overflow = () => page.evaluate(() => [...document.querySelectorAll('#view, #view .detail, #view .tablewrap, .modal, #view .hlist')].filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => `${e.className} ${e.scrollWidth}>${e.clientWidth}`));
    await page.goto('/#/overview');
    await expect(page.locator('tr.row')).toHaveCount(hosts.length);
    await expect(view(page)).not.toContainText(/NaN|null|undefined|Infinity/);
    expect.soft(await overflow(), 'overview').toEqual([]);
    const rows = await page.locator('tr.row').evaluateAll((all) => all.map((r) => {
      const name = r.querySelector('.hn-t')!;
      return { name: name.textContent!, height: Math.round(r.getBoundingClientRect().height), cut: name.scrollWidth > name.clientWidth + 1 || name.scrollHeight > name.clientHeight + 1 };
    }));
    const level = width === 390 ? rows.filter((r) => r.name.length <= 13) : rows;
    expect(new Set(level.map((r) => r.height)).size).toBe(1);
    if (width === 390) expect(rows.filter((r) => r.cut)).toEqual([]);
    if (process.env.HW_SHOTS) await page.screenshot({ path: `${process.env.HW_SHOTS}/overview-${width}.png` });
    for (const host of hosts) {
      await page.goto(`/#/overview/${host.id}`);
      await expect(page.locator('.dhead h1')).toHaveText(host.name);
      await expect(view(page)).not.toContainText(/NaN|null|undefined|Infinity/);
      expect.soft(await overflow(), host.name).toEqual([]);
      if (process.env.HW_SHOTS && ['hst_long', 'hst_none', 'hst_crit'].includes(host.id)) await page.screenshot({ path: `${process.env.HW_SHOTS}/${host.id}-${width}.png` });
    }
    expect(seen.filter((line) => !line.includes('429'))).toEqual([]);
  });
}

test('FR_BACKUP_06 FR_BACKUP_09 U8a_11 against the real hub: back up, verify, download and a refused folder', async ({ page }) => {
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/#/settings/backups');
  await expect(page.locator('.bk-state')).toContainText('No backup has been made yet.');
  await page.locator('[data-act=bkrun]').click();
  await expect(page.locator('.bk-state')).toContainText('Last backup finished today at');
  const row = page.locator('.bk-row').first();
  await expect(row).toContainText('Manual');
  await row.locator('[data-act=bkverify]').click();
  await expect(row).toContainText('Verified today at');
  const [download] = await Promise.all([page.waitForEvent('download'), row.locator('[data-act=bkget]').click()]);
  expect(download.suggestedFilename()).toMatch(/^backup-\d{8}T\d{6}Z-[0-9a-f]{8}\.tar\.gz$/);
  expect(await download.failure()).toBeNull();
  await page.locator('#bk-keep_count').fill('15');
  await page.locator('#bk-save').focus();
  await page.keyboard.press('Space');
  await expect(page.locator('#bk-save')).toHaveAttribute('aria-disabled', 'true');
  await expect(page.locator('#bk-save')).toBeFocused();
  await expect(page.locator('#bk-save')).toHaveAttribute('aria-busy', 'false');
  await page.locator('#bk-local_dir').fill(path.join(dir, 'no-such-folder'));
  await page.locator('#bk-save').click();
  await expect(page.locator('#bk-local_dir-err')).toHaveText('The folder does not exist.');
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.locator('#view').evaluate((v) => v.scrollWidth - v.clientWidth)).toBeLessThanOrEqual(0);
  expect(seen.filter((line) => !line.includes('422'))).toEqual([]);
  await csp();
});

test('FR_UI_13 U8a_23 nothing on the Backups screen moves when a backup starts or while it runs', async ({ page }) => {
  await signIn(page);
  const ago = (hours: number) => new Date(Date.now() - hours * 3_600_000).toISOString();
  const run = (id: string, more: object = {}) => ({ id: `bkp_${id}`, trigger: 'manual', status: 'ok', started_at: ago(2), finished_at: ago(2), size_bytes: 22_000, app_version: 'dev', schema_version: 1, s3_status: 'none', verified_at: null, local_deleted_at: null, error: null, downloadable: true, ...more });
  const unfinished = { finished_at: null, size_bytes: null, downloadable: false };
  let runs: object[] = [];
  await page.route('**/api/v1/backups?*', (route) => route.fulfill({ json: { items: runs, next_cursor: null } }));
  await page.route('**/api/v1/backups', (route) => {
    const made = run('now', { ...unfinished, status: 'running', started_at: ago(0) });
    runs = [made, ...runs];
    return route.fulfill({ status: 202, json: made });
  });
  const places = () => page.evaluate(() => ['[data-act=bkrun]', '#bk-say', '#bk-archives', '.bk-row', '#bk-form'].map((s) => {
    const r = document.querySelector(s)!.getBoundingClientRect();
    return [s, Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height)].join(' ');
  }));
  for (const width of [390, 768, 1440]) {
    await page.setViewportSize({ width, height: 844 });
    for (const before of [[run('good')], [run('failed', { ...unfinished, status: 'failed', error: 'folder_not_writable', started_at: ago(1) }), run('good')]]) {
      runs = before;
      await withinTheLimit();
      await page.goto('about:blank');
      await page.goto('/#/settings/backups');
      await expect(page.locator('.bk-row')).toHaveCount(before.length);
      await page.evaluate(() => document.fonts.ready);
      const idle = await places();
      await page.locator('[data-act=bkrun]').click();
      await expect(page.locator('.bk-state')).toContainText('Backing up now.');
      expect(await places(), `${width} at the start`).toEqual(idle);
      await page.waitForResponse('**/api/v1/backups?*');
      await page.waitForResponse('**/api/v1/backups?*');
      expect(await places(), `${width} while it runs`).toEqual(idle);
      const row = page.locator('.bk-row', { has: page.locator('[data-act=bkverify]') });
      const [time, download] = await Promise.all([row.locator('b').boundingBox(), row.locator('[data-act=bkget]').boundingBox()]);
      expect(download!.y, `${width}: the buttons stand beside the time`).toBeLessThan(time!.y + time!.height);
      expect((await row.boundingBox())!.height).toBeLessThan(80);
    }
  }
});

test('FR_HUB_06 FR_UI_06 U8b_12 against the real hub: the hub page saves, asks, refuses and does not move', async ({ page }) => {
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/#/settings/hub');
  const saved = () => page.request.get('/api/v1/hub/settings').then((r) => r.json());
  const before = await saved();
  const save = (form: string) => page.locator(`#hub-save-${form}`).click();
  const pickZone = async (zone: string) => {
    await page.locator('#hub-timezone').click();
    await page.locator('.msel-q').fill(zone);
    await page.keyboard.press('Enter');
  };
  await expect(page.locator('#hub-adv')).not.toHaveAttribute('open', '');
  await expect(page.locator('#hub-summary')).not.toContainText('changed from the default');
  await page.locator('[data-act=hubpace][data-arg="30"]').click();
  await expect(page.locator('#hub-silent')).toHaveText('1 min 30 s');
  await expect(page.locator('#hub-outage')).toHaveText('9 min');
  await save('main');
  await expect.poll(async () => (await saved()).agent_interval_seconds).toBe(30);
  const places = () => page.evaluate(() => ['#hub-public_url', '#hub-timezone', '#hub-agent_interval_seconds', '#hub-allow_private_targets', '#hub-save-main', '#hub-adv'].map((s) => {
    const r = document.querySelector(s)!.getBoundingClientRect();
    return [s, Math.round(r.x), Math.round(r.y + document.querySelector('#view')!.scrollTop), Math.round(r.height)].join(' ');
  }));
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 844 });
    const still = await places();
    await page.locator('#hub-public_url').fill('https://hub.example.net/path');
    await page.locator('#hub-agent_interval_seconds').fill('99');
    await save('main');
    await expect(page.locator('#hub-public_url-err')).toContainText('no path');
    await expect(page.locator('#hub-agent_interval_seconds-err')).toContainText('from 10 to 60');
    await expect.poll(places, `${width}: an error takes the room kept for it`).toEqual(still);
    await page.locator('#hub-public_url').fill(before.public_url);
    await page.locator('#hub-agent_interval_seconds').fill('30');
    expect(await page.locator('#view').evaluate((v) => v.scrollWidth - v.clientWidth)).toBeLessThanOrEqual(0);
  }
  await pickZone('Europe/London');
  await save('main');
  await expect(page.locator('#modal-scrim')).toContainText('Nightly backup at 03:00');
  await page.locator('#hub-yes').click();
  await expect.poll(async () => (await saved()).timezone).toBe('Europe/London');
  await page.locator('#hub-summary').click();
  await page.locator('#hub-retention_samples_hours').fill('24');
  await save('advanced');
  await expect(page.locator('#modal-scrim')).toContainText('Full readings older than 24 hours');
  await page.locator('#hub-yes').click();
  await expect.poll(async () => (await saved()).retention_samples_hours).toBe(24);
  await expect(page.locator('#hub-summary')).toContainText('1 changed from the default');
  await page.goto('/#/settings/hub/max_hosts');
  await expect(page.locator('#hub-max_hosts')).toBeFocused();
  await expect(page.locator('#hub-max_hosts')).toBeInViewport();
  expect(page.url()).toMatch(/#\/settings\/hub$/);
  await page.locator('#hub-retention_samples_hours').fill(String(before.retention_samples_hours));
  await save('advanced');
  await pickZone(before.timezone);
  await page.locator('[data-act=hubpace][data-arg="15"]').click();
  await save('main');
  await page.locator('#hub-yes').click();
  await expect.poll(async () => { const s = await saved(); return [s.timezone, s.retention_samples_hours, s.agent_interval_seconds]; }).toEqual([before.timezone, before.retention_samples_hours, 15]);
  expect(seen.filter((line) => !line.includes('429'))).toEqual([]);
  await csp();
});
