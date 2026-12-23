import { expect, test, type Page, type Request } from '@playwright/test';
import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { cpSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { errors, web } from './app';

const address = '127.0.0.1:4174';
const origin = `http://${address}`;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };
const evil = '<img src=x onerror=alert(1)>';
const demo = /db-primary|edge-sg|api-prod|tokokita|103\.28|Dimas|Ops team|on call|Biznet|v0\.4|WIB|healthchecks/;

let dir = '';
let hub: ChildProcess;
let setupCode = '';

function start() {
  return new Promise<void>((resolve, reject) => {
    hub = spawn(path.join(dir, 'hw'), ['hub', '--listen', address, '--data-dir', path.join(dir, 'data'), '--config-dir', path.join(dir, 'config')]);
    let log = '';
    hub.stderr!.on('data', (chunk) => {
      log += chunk;
      setupCode = /setup_code=(\S+)/.exec(log)?.[1] ?? setupCode;
      if (log.includes('msg=ready')) resolve();
    });
    hub.on('exit', (code) => reject(new Error(`hub exited ${code}: ${log}`)));
  });
}

const stop = () => new Promise<void>((resolve) => {
  if (!hub || hub.exitCode !== null || hub.signalCode !== null) return resolve();
  hub.once('exit', () => resolve());
  hub.kill();
});

test.describe.configure({ mode: 'serial' });
test.use({ baseURL: origin });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-release-'));
  execFileSync('go', ['build', '-buildvcs=false', '-o', path.join(dir, 'hw'), './cmd/hw'], { cwd: path.join(web, '..') });
  await start();
});

test.afterAll(async () => {
  await stop();
  rmSync(dir, { recursive: true, force: true });
});

async function guard(page: Page) {
  await page.addInitScript(() => {
    Object.assign(window, { hwViolations: [] as string[] });
    addEventListener('securitypolicyviolation', (event) => (window as any).hwViolations.push(`${event.effectiveDirective} ${event.blockedURI}`));
  });
  return async () => expect(await page.evaluate(() => (window as any).hwViolations)).toEqual([]);
}

const signIn = async (page: Page) => expect((await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: admin })).status()).toBe(200);
const view = (page: Page) => page.locator('#view');

test('FR_UI_02 FR_SETUP_03 a fresh hub, a signed-out browser and a session signed in through the API', async ({ page }) => {
  const csp = await guard(page);
  await page.goto('/#/settings');
  await expect(view(page)).toContainText('This hub is not set up yet.');
  const setup = await page.request.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: setupCode, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Tokyo' },
  });
  expect(setup.status()).toBeLessThan(300);
  await page.context().clearCookies();
  await page.reload();
  await expect(view(page)).toContainText('You are not signed in.');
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
  await expect(view(page)).toContainText('No hosts in All hosts');
  await expect(page.locator('#sb-live')).toHaveClass('sb-live');
  await expect(page.locator('#side .nav-i')).toHaveText(['Overview', 'Settings']);
  await expect(page.locator('#side .side-foot')).toContainText('Ada Lovelace');
  expect(await page.locator('body').innerText()).not.toMatch(demo);
  await page.keyboard.press('Control+k');
  await expect(page.locator('#cmdk-list')).not.toContainText(/Add host|alert rule|uptime check|Simulate/);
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

test('FR_HUB_07 FR_UI_13 a real agent enrolled with a new token gets a row that the stream updates', async ({ page }) => {
  test.setTimeout(90_000);
  const seen = errors(page);
  await signIn(page);
  await page.goto('/#/overview');
  await expect(view(page)).toContainText('No hosts in All hosts');
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  const created = await page.request.post('/api/v1/enrollment-tokens', { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: {} });
  expect(created.status()).toBe(201);
  const proc = path.join(dir, 'proc');
  cpSync(path.join(web, '../internal/agent/collect/testdata/container/proc'), proc, { recursive: true });
  const load = (value: string) => writeFileSync(path.join(proc, 'loadavg'), `${value} ${value} ${value} 1/100 1\n`);
  load('0.11');
  const agent = spawn(path.join(dir, 'hw'), ['agent', 'run', '--allow-insecure-http', '--hub', origin, '--name', 'e2e-agent', '--interval', '10', '--creds-file', path.join(dir, 'agent.json')], {
    env: { ...process.env, HW_TOKEN: (await created.json()).secret, HW_PROC_ROOT: proc },
  });
  try {
    const row = page.locator('tr.row[data-arg="e2e-agent"]');
    await expect(row).toContainText('0.11', { timeout: 30_000 });
    await expect(row).toContainText('0 Mb/s', { timeout: 30_000 });
    await page.waitForTimeout(1000);
    const listed: string[] = [];
    page.on('request', (request) => new URL(request.url()).pathname.startsWith('/api/v1/hosts') && listed.push(request.url()));
    const element = await row.elementHandle();
    load('0.22');
    await expect(row).toContainText('0.22', { timeout: 30_000 });
    expect(await row.evaluate((now, before) => now === before, element)).toBe(true);
    expect(listed).toEqual([]);
    expect(seen).toEqual([]);
  } finally {
    agent.kill();
  }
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
  const streams = new Set<Request>();
  context.on('request', (request) => request.url().endsWith('/api/v1/stream') && streams.add(request));
  context.on('requestfinished', (request) => streams.delete(request));
  context.on('requestfailed', (request) => streams.delete(request));
  const tabs: Page[] = [];
  for (let i = 0; i < 6; i += 1) {
    const tab = await context.newPage();
    await tab.clock.install();
    await tab.goto('/');
    await live(tab);
    await turn(tab, true);
    tabs.push(tab);
  }
  const hung = await context.newPage();
  await expect(hung.goto('/', { timeout: 3000 })).rejects.toThrow(/Timeout/);
  await hung.close();
  expect(streams.size).toBe(6);
  for (const tab of tabs) await tab.clock.setSystemTime(Date.now() + 61_000);
  await expect.poll(() => streams.size).toBe(0);
  const seventh = await context.newPage();
  await seventh.goto('/', { timeout: 10_000 });
  await live(seventh);
  await expect.poll(() => streams.size).toBe(1);
  const read = tabs[0].waitForResponse((response) => response.url().includes('/api/v1/hosts') && response.ok());
  const streamed = tabs[0].waitForResponse((response) => response.url().endsWith('/api/v1/stream') && response.ok());
  await turn(tabs[0], false);
  await Promise.all([read, streamed]);
  await live(tabs[0]);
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
  expect(seen).toEqual([]);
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
  await expect(page.locator('[data-live="h-cpu-node-0"]')).toHaveText(`${10 + (1919 % 7)}%`);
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
