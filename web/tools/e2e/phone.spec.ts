import { expect, test, type Browser, type Locator, type Page } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, errors, guard, startHub } from './app';

const address = '127.0.0.1:4195';
const origin = `http://${address}`;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };
const freshAddress = '127.0.0.1:4196';
const freshOrigin = `http://${freshAddress}`;
const long = `${'a'.repeat(30)}-${'b'.repeat(32)}`;
const publicURL = 'https://hostwatch-hub.tail1a2b3c4d5e.ts.net';
const PHONES = [[390, 844], [390, 664], [360, 640], [320, 640]] as const;

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let tags: { id: string; name: string }[] = [];

test.use({ baseURL: origin });
test.skip(({ browserName }) => browserName !== 'chromium', 'measures a touch phone, which only Chromium emulates');

test.beforeAll(async ({ playwright }) => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-phone-'));
  buildHub(dir);
  hub = await startHub(dir, address);
  const api = await playwright.request.newContext({ baseURL: origin });
  const setup = await api.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: hub.code, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Jakarta' },
  });
  expect(setup.status()).toBeLessThan(300);
});

test.afterAll(async () => {
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

const measured = (name: string, value: unknown) => console.log(name, JSON.stringify(value));

async function open(browser: Browser, width: number, height = 844, touch = width <= 640) {
  const context = await browser.newContext({ viewport: { width, height }, hasTouch: touch, isMobile: touch, baseURL: origin });
  return context.newPage();
}

async function signIn(page: Page) {
  for (;;) {
    const answer = await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: admin });
    if (answer.status() !== 429) return expect(answer.status()).toBe(200);
    await page.waitForTimeout(Number(answer.headers()['retry-after'] ?? 1) * 1000);
  }
}

const now = () => new Date().toISOString();
const host = (name: string, more: object = {}) => ({
  id: `hst_${name}`, name, group: { id: 'grp_1', name: 'Production' }, tags: [], status: 'ok', paused: false, role: 'web', region: 'Jakarta', provider: 'Acme', address: '10.0.0.1', os: 'Debian 12', cores: 4, ram_total_bytes: 8 * 2 ** 30,
  presence: { state: 'online', last_seen_at: now(), clock_skewed: false },
  latest: { sampled_at: now(), cpu_pct: 12, mem_used_pct: 40, disk_used_pct: 50, load15: 0.5, net_rx_bps: 1e6, net_tx_bps: 1e6, uptime_seconds: 90000 },
  open_incident_count: 0, created_at: now(), ...more,
});
const waiting = (name: string) => host(name, { status: 'pending', presence: { state: 'never_seen', clock_skewed: false }, latest: null });
const dead = (name: string) => host(name, { status: 'crit', status_reason: 'No heartbeat since 2 Jan 15:04', presence: { state: 'offline', last_seen_at: '2026-01-02T15:04:00Z', clock_skewed: false }, latest: null });
const fleetOf = (page: Page, hosts: object[]) => page.route('**/api/v1/hosts?*', (route) => route.fulfill({ json: { items: hosts, next_cursor: null } }));
const asUser = (page: Page, more: { email?: string; viewer?: boolean }) =>
  page.route('**/api/v1/me', async (route) => {
    const answer = await route.fetch();
    if (!answer.ok()) return route.fulfill({ response: answer });
    const me = await answer.json();
    if (more.email) me.user.email = more.email;
    if (more.viewer) Object.assign(me, { permissions: { role: 'viewer', can_write: false } }), (me.user.role = 'viewer');
    await route.fulfill({ json: me });
  });

async function visit(page: Page, hash: string) {
  await page.goto('about:blank');
  await page.goto(`/?still#/${hash}`);
  await page.evaluate(() => document.fonts.ready);
  await expect(page.locator('#view > :not(.sk-page)').first()).toBeAttached();
}

const overflow = (page: Page, selector: string) => page.locator(selector).evaluate((e) => e.scrollWidth - e.clientWidth);
const height = (target: Locator) => target.evaluate((e) => Math.round(e.getBoundingClientRect().height));
const shortest = (page: Page, selector: string) =>
  page.locator(selector).evaluateAll((all) => Math.min(...all.filter((e) => e.getClientRects().length).map((e) => Math.round(e.getBoundingClientRect().height))));

test('FR_UI_11 X1 a phone has no dead Customize button in Settings', async ({ browser }) => {
  for (const width of [390, 360, 1440]) {
    const page = await open(browser, width);
    await signIn(page);
    await visit(page, 'settings');
    const buttons = page.locator('.set-head [data-act=tune]');
    const visible = await buttons.isVisible();
    let panel = false;
    if (visible) {
      await buttons.click();
      panel = await page.locator('#tune').isVisible();
    }
    const choices = await page.locator('#view').evaluate((view) => ['setmode', 'setscheme', 'sethint'].map((act) => view.querySelectorAll(`[data-act=${act}]`).length));
    measured(`X1 ${width}`, { button: visible, opensPanel: panel, modeSchemeHint: choices });
    expect.soft(visible && !panel, `dead button at ${width}`).toBe(false);
    expect.soft(visible, `button at ${width}`).toBe(width > 640);
    expect.soft(choices.every((n) => n > 0)).toBe(true);
    await page.context().close();
  }
});

test('FR_UI_08 X4 one waiting host does not widen the table at 360 px', async ({ browser }) => {
  for (const width of [390, 360]) {
    const page = await open(browser, width);
    await signIn(page);
    await fleetOf(page, [host('db-primary'), host('edge-sg-01'), waiting('new-server')]);
    await visit(page, 'overview');
    await expect(page.locator('tr.row')).toHaveCount(3);
    const extra = await overflow(page, '.tablewrap');
    measured(`X4 ${width}`, { extra });
    expect.soft(extra).toBe(0);
    await page.context().close();
  }
});
