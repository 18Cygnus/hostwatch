import { expect, test, type Browser, type Locator, type Page } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, counted, errors, guard, startHub, withinTheLimit } from './app';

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

async function open(browser: Browser, width: number, height = 844, touch = width <= 640) {
  const context = await browser.newContext({ viewport: { width, height }, hasTouch: touch, isMobile: touch, baseURL: origin });
  counted(context);
  return context.newPage();
}

async function close(page: Page) {
  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await page.context().close();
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
const dead = (name: string) => host(name, { status: 'crit', status_reason: 'No heartbeat since 2 Jan 15:04', presence: { state: 'offline', last_seen_at: '2020-01-02T15:04:00Z', clock_skewed: false }, latest: null });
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
  await withinTheLimit();
  await page.goto('about:blank');
  await page.goto(`/?still#/${hash}`);
  await page.evaluate(() => document.fonts.ready);
  await expect(page.locator('#view > :not(.sk-page)').first()).toBeAttached();
}

const overflow = (page: Page, selector: string) => page.locator(selector).evaluate((e) => e.scrollWidth - e.clientWidth);
async function measured<T>(target: Locator, read: (e: Element) => T): Promise<T> {
  for (;;) {
    const e = await target.elementHandle();
    const got = await e!.evaluate(read);
    if (await e!.evaluate((x) => x.isConnected)) return got;
  }
}

const height = (target: Locator) => measured(target, (e) => Math.round(e.getBoundingClientRect().height));
const shortest = (page: Page, selector: string) =>
  page.locator(selector).evaluateAll((all) => Math.min(...all.filter((e) => e.getClientRects().length).map((e) => Math.round(e.getBoundingClientRect().height))));

test('FR_SETUP_03 X9 X15 X5 the wizard shows the whole public URL, and a browser without cookies ends on Sign in', async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, baseURL: freshOrigin });
  const page = await context.newPage();
  const own = mkdtempSync(path.join(dir, 'fresh-'));
  buildHub(own);
  const fresh = await startHub(own, freshAddress);
  const seen = errors(page);
  await page.goto('/');
  await page.getByLabel('Setup code').fill(fresh.code);
  expect.soft(await shortest(page, '#gate .m-inp')).toBeGreaterThanOrEqual(44);
  await page.getByRole('button', { name: 'Continue' }).click();
  const saved = page.locator('#gate .m-chk');
  await expect(saved).toBeVisible();
  expect.soft(await height(saved)).toBeGreaterThanOrEqual(44);
  await saved.click();
  await page.getByRole('button', { name: 'Continue' }).click();
  const url = page.getByLabel('Public URL of this hub');
  await expect(url).toBeVisible();
  const full = page.locator('#gate code', { hasText: 'ts.net' });
  const cut = () => url.evaluate((e: HTMLInputElement) => e.scrollWidth - e.clientWidth);
  for (const width of [390, 360]) {
    await page.setViewportSize({ width, height: 844 });
    await url.fill(publicURL);
    await url.blur();
    await expect.soft(full).toHaveText(publicURL, { timeout: 1000 });
    await expect.soft(full).toBeVisible({ timeout: 1000 });
  }
  await url.fill('https://hub.ts.net');
  await expect.soft(full).toBeHidden({ timeout: 1000 });
  await url.fill(publicURL);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => new Promise((painted) => requestAnimationFrame(() => requestAnimationFrame(painted))));
  await expect.soft(full).toHaveCount((await cut()) > 0 ? 1 : 0, { timeout: 1000 });
  await url.fill('https://hub.tail1a2b3c.ts.net');
  await expect.soft(full).toBeHidden({ timeout: 1000 });
  await page.setViewportSize({ width: 360, height: 844 });
  await expect.soft(full).toBeVisible({ timeout: 1000 });
  await page.setViewportSize({ width: 390, height: 844 });
  await url.fill(freshOrigin);
  await page.getByLabel('Email').fill(admin.email);
  await page.getByLabel('Display name').fill('Ada Lovelace');
  await page.getByLabel('Password', { exact: true }).fill(admin.password);
  await url.fill('nope');
  await page.getByRole('button', { name: 'Create admin and sign in' }).click();
  await expect(url).toHaveAttribute('aria-invalid', 'true');
  await expect.soft(page.getByText('The address your servers use')).toBeVisible();
  await url.fill(freshOrigin);
  await page.route('**/api/v1/setup/bootstrap', async (route) => {
    const headers = { ...route.request().headers(), origin: freshOrigin };
    const answer = await fetch(route.request().url(), { method: 'POST', headers, body: route.request().postData() });
    await route.fulfill({ status: answer.status, json: await answer.json() });
  });
  await page.getByRole('button', { name: 'Create admin and sign in' }).click();
  const signInHeading = page.getByRole('heading', { name: 'Sign in' });
  await expect.soft(signInHeading).toBeVisible();
  await expect.soft(page.locator('#gate [role=status]')).toHaveText('Your account is ready. Sign in.', { timeout: 1000 });
  expect.soft(seen.filter((line) => !/401|422/.test(line))).toEqual([]);
  await context.close();
  await fresh.stop();
});

test('FR_UI_11 X1 a phone has no dead Customize button in Settings', async ({ browser }) => {
  for (const width of [390, 360, 1440]) {
    const page = await open(browser, width);
    await signIn(page);
    await visit(page, 'settings/appearance');
    const buttons = page.locator('.set-head [data-act=tune]');
    const visible = await buttons.isVisible();
    let panel = false;
    if (visible) {
      await buttons.click();
      panel = await page.locator('#tune').isVisible();
    }
    const choices = await page.locator('#view').evaluate((view) => ['setmode', 'setscheme', 'sethint'].map((act) => view.querySelectorAll(`[data-act=${act}]`).length));
    expect.soft(visible && !panel, `dead button at ${width}`).toBe(false);
    expect.soft(visible, `button at ${width}`).toBe(width > 640);
    expect.soft(choices.every((n) => n > 0)).toBe(true);
    await close(page);
  }
});

test('FR_UI_08 X8 Sign out stays one line inside the screen with a long email, and answers a press', async ({ browser }) => {
  for (const width of [390, 360]) {
    for (const length of [27, 45, 62]) {
      const email = `${'n'.repeat(length - 12)}@example.com`;
      const page = await open(browser, width);
      await signIn(page);
      await asUser(page, { email });
      await visit(page, 'settings');
      await expect(page.locator('.set-lbl', { hasText: email })).toBeVisible();
      const button = page.locator('[data-act=signout]');
      await expect(async () => button.scrollIntoViewIfNeeded({ timeout: 2000 })).toPass();
      const box = (await button.boundingBox())!;
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await page.mouse.down();
      await page.waitForTimeout(300);
      const pressed = await button.evaluate((e) => [getComputedStyle(e).transform, getComputedStyle(e).opacity].join());
      await page.mouse.move(0, 0);
      await page.mouse.up();
      const lines = await button.evaluate((e) => { const range = document.createRange(); range.selectNodeContents(e); return new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size; });
      const got = { lines, height: Math.round(box.height), left: Math.round(box.x), right: Math.round(box.x + box.width), pressed, needs: await overflow(page, '[data-act=signout]'), page: await overflow(page, '#view') };
      expect.soft(got.lines).toBe(1);
      expect.soft(got.needs).toBeLessThanOrEqual(0);
      expect.soft(got.right).toBeLessThanOrEqual(width);
      expect.soft(got.page).toBe(0);
      expect.soft(got.pressed).toBe('none,0.85');
      await close(page);
    }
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
    expect.soft(extra).toBe(0);
    await close(page);
  }
});

test('FR_UI_08 X7 A3 a phone shows every host name whole, however much two names share', async ({ browser }) => {
  const names = [...Array.from({ length: 200 }, (_, i) => `gke-prod-cluster-pool-${String(i + 1).padStart(4, '0')}`), 'prod-eu-west-web-0001', 'prod-us-west-web-0001', 'web-jakarta-production', 'web-bandung-production', long];
  for (const width of [390, 360]) {
    const page = await open(browser, width);
    await signIn(page);
    await fleetOf(page, [...names.map((name) => host(name)), dead('proxmox-node-12'), waiting('zz-new')]);
    await visit(page, 'overview');
    await expect(page.locator('tr.row')).toHaveCount(names.length + 2);
    const got = await page.locator('tr.row .hn-t').evaluateAll((all) => ({
      distinct: new Set(all.map((e) => e.textContent)).size,
      cut: all.filter((e) => e.scrollWidth > e.clientWidth + 1 || e.scrollHeight > e.clientHeight + 1 || e.querySelector('[aria-hidden]')).length,
    }));
    expect.soft(got).toEqual({ distinct: names.length + 2, cut: 0 });
    expect.soft(await overflow(page, '.tablewrap')).toBe(0);
    await close(page);
  }
});

test('FR_UI_08 W1 a long list scrolls inside the page, never the page shell', async ({ browser }) => {
  for (const width of [390, 414]) {
    const page = await open(browser, width);
    await signIn(page);
    await fleetOf(page, Array.from({ length: 200 }, (_, i) => host(`gke-prod-cluster-pool-${String(i + 1).padStart(4, '0')}`)));
    await visit(page, 'overview');
    await expect(page.locator('tr.row')).toHaveCount(200);
    expect.soft(await page.locator('.main').evaluate((e) => e.scrollHeight - e.clientHeight)).toBe(0);
    await close(page);
  }
});

test('FR_UI_08 W2 a waiting host says its sentence without a gap in the middle', async ({ browser }) => {
  for (const width of [1440, 360]) {
    const page = await open(browser, width);
    await signIn(page);
    await fleetOf(page, [host('db-primary'), waiting('new-server')]);
    await visit(page, 'overview');
    const gap = await page.locator('.nohb').evaluate((pill) => {
      const walker = document.createTreeWalker(pill, NodeFilter.SHOW_TEXT);
      const boxes: DOMRect[] = [];
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        const range = document.createRange();
        range.selectNodeContents(node);
        if (node.textContent!.trim()) boxes.push(...range.getClientRects());
      }
      return Math.round(Math.max(0, ...boxes.slice(1).map((box, i) => box.left - boxes[i].right)));
    });
    expect.soft(gap, `${width}`).toBeLessThanOrEqual(1);
    expect.soft(await overflow(page, '.tablewrap')).toBe(0);
    await close(page);
  }
});

const sized = (mbps: number, more: object = {}) =>
  host('ip-10-120-34-217.ap-southeast-1.compute.internal', { id: 'hst_big', region: 'Frankfurt am Main', group: { id: 'grp_2', name: 'Disaster recovery' }, latest: { ...host('x').latest, load15: 12.34, net_rx_bps: 0, net_tx_bps: (mbps * 1e6) / 8, uptime_seconds: 86_400 * 400 }, ...more });
const unit = async (page: Page, key: string) => {
  await expect(page.locator(`[data-live=${key}]`)).toBeVisible();
  return page.evaluate((live) => {
    const value = document.querySelector(`[data-live=${live}]`)!;
    const small = value.nextElementSibling!;
    const [whole, tail] = [value.getBoundingClientRect(), small.getBoundingClientRect()];
    const range = document.createRange();
    range.selectNodeContents(small);
    const lines = new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size;
    return { text: `${value.textContent} ${small.textContent}`, wrapped: lines > 1 || tail.top > whole.bottom - 6 };
  }, key);
};

test('FR_UI_01 X10 X11 big rates and an old last report stay on one line', async ({ browser }) => {
  test.setTimeout(150_000);
  for (const width of [1024, 800]) {
    for (const mbps of [999, 1000, 1240, 9940, 9950, 12400, 99000]) {
      const page = await open(browser, width, 900, false);
      await signIn(page);
      await fleetOf(page, [sized(mbps), dead('db-old')]);
      await visit(page, 'overview');
      await expect(page.locator('tr.row')).toHaveCount(2);
      const egress = await unit(page, 'ov-egress');
      const cell = await page.locator('.netv').first().evaluate((e) => ({ text: e.textContent, height: Math.round(e.getBoundingClientRect().height) }));
      const extra = await overflow(page, '.tablewrap');
      await visit(page, 'overview/hst_big');
      const card = await unit(page, 'hd-net');
      expect.soft(egress.wrapped, `egress at ${width}`).toBe(false);
      expect.soft(card.wrapped, `card at ${width}`).toBe(false);
      expect.soft(cell.height).toBeLessThanOrEqual(22);
      expect.soft(extra).toBe(0);
      await close(page);
    }
  }
  for (const width of [1440, 1024, 800]) {
    const page = await open(browser, width, 900, false);
    await signIn(page);
    await fleetOf(page, [sized(1000), dead('db-old')]);
    await visit(page, 'overview');
    const got = { pill: await page.locator('.nohb').textContent(), extra: await overflow(page, '.tablewrap') };
    expect.soft(got.pill).toContain('2 Jan 2020 22:04:00');
    expect.soft(got.extra).toBe(0);
    await close(page);
  }
});

const fiveTags = async (page: Page) => {
  if (tags.length) return;
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  const headers = { Origin: origin, 'X-CSRF-Token': csrf_token };
  for (const name of ['database', 'frontend', 'singapore', 'staging', 'critical']) tags.push(await (await page.request.post('/api/v1/tags', { headers, data: { name: `${name}-servers-of-team-alpha`.slice(0, 32) } })).json());
};

const SHEETS: Record<string, { open: (page: Page) => Promise<void>; primary: string }> = {
  'Edit host': { open: async (page) => { await page.evaluate(() => (window as any).openHostEdit('hst_db-primary')); }, primary: '#he-save' },
  'Add host': { open: async (page) => { await page.evaluate(() => (window as any).openAddHost()); }, primary: '#ah-create' },
  'Add host command': { open: async (page) => { await page.evaluate(() => (window as any).openAddHost()); await page.locator('#ah-create').click({ timeout: 3000 }); }, primary: '#ah-done' },
  'Add channel': { open: async (page) => { await page.evaluate(() => (window as any).openHubChannel()); }, primary: '#ch-save' },
  'New check': { open: async (page) => { await page.evaluate(() => (window as any).openHubCheck()); }, primary: '#nc-save' },
  'New check, more options': { open: async (page) => { await page.evaluate(() => (window as any).openHubCheck()); await page.locator('#nc-more summary').click({ timeout: 3000 }); }, primary: '#nc-save' },
  'New rule': { open: async (page) => { await page.evaluate(() => (window as any).openHubRule(null)); }, primary: '#re-save' },
};

const whole = (target: Locator) =>
  target.evaluate((e) => {
    const box = e.getBoundingClientRect();
    const hit = (y: number) => e.contains(document.elementFromPoint(box.x + box.width / 2, y));
    let seen = 0;
    for (let y = box.top + 0.5; y < box.bottom; y += 1) seen += Number(y >= 0 && y < innerHeight && hit(y));
    return { seen, of: Math.round(box.height) };
  });

const covered = (page: Page) =>
  page.evaluate(() => {
    const focused = document.activeElement as HTMLElement;
    const foot = document.querySelector('#modal-scrim .m-foot');
    if (!foot || foot.contains(focused) || !focused.closest('.modal')) return 0;
    const box = focused.getBoundingClientRect();
    if (box.height > 120) return 0;
    let hidden = 0;
    for (let y = box.top + 0.5; y < box.bottom; y += 1) hidden += Number(!focused.contains(document.elementFromPoint(box.x + Math.min(box.width / 2, 40), y)) && !focused.closest('label')?.contains(document.elementFromPoint(box.x + Math.min(box.width / 2, 40), y)));
    return hidden;
  });

for (const [name, sheet] of Object.entries(SHEETS)) {
  test(`FR_UI_08 X6 X15 ${name} keeps its main button and the focused field in view`, async ({ browser }) => {
    test.setTimeout(90_000);
    for (const [width, tall] of [...PHONES, [1440, 900] as const]) {
      const page = await open(browser, width, tall);
      await signIn(page);
      await fiveTags(page);
      await fleetOf(page, [host('db-primary', { tags })]);
      await visit(page, 'overview');
      await expect(page.locator('tr.row')).toHaveCount(1);
      const primary = page.locator(sheet.primary);
      await expect(async () => {
        await page.evaluate(() => (window as any).closeModal({ instant: true }));
        await sheet.open(page);
        await expect(primary).toBeAttached({ timeout: 3000 });
        await expect(page.locator('.toast')).toHaveCount(0, { timeout: 500 });
      }).toPass({ timeout: 40_000, intervals: [2000] });
      await page.waitForTimeout(400);
      const got: Record<string, unknown> = { primary: await whole(primary) };
      const count = await page.locator('#modal-scrim .modal').evaluate((m) => [...m.querySelectorAll('button,input,textarea,[tabindex]:not([tabindex="-1"])')].filter((e: any) => e.offsetParent).length);
      let worst = 0;
      for (const key of ['Tab', 'Shift+Tab']) {
        for (let i = 0; i < count + 1; i += 1) {
          await page.keyboard.press(key);
          worst = Math.max(worst, await covered(page));
        }
      }
      got.coveredPx = worst;
      const inputs = '#modal-scrim .m-inp, #modal-scrim .m-chk, #modal-scrim .msel-btn';
      got.shortest = (await page.locator(inputs).count()) ? await shortest(page, inputs) : null;
      if (width <= 640 && (await page.locator('#modal-scrim .msel-btn').count())) {
        await page.locator('#modal-scrim .msel-btn').first().click();
        got.option = await shortest(page, '.msel-opt');
        await page.keyboard.press('Escape');
        expect.soft(got.option as number, `option at ${width}x${tall}`).toBeGreaterThanOrEqual(44);
      }
      const band = async (top: number) => {
        await page.locator('#modal-scrim .modal').evaluate((m, y) => { (document.activeElement as HTMLElement)?.blur(); (m.querySelector('.m-scroll') ?? m).scrollTop = y; }, top);
        const [foot, modal] = [(await page.locator('#modal-scrim .m-foot').boundingBox())!, (await page.locator('#modal-scrim .modal').boundingBox())!];
        return (await page.screenshot({ clip: { x: modal.x + 24, y: foot.y + foot.height + 1, width: modal.width - 48, height: modal.y + modal.height - foot.y - foot.height - 3 } })).toString('base64');
      };
      if (width <= 640) expect.soft(new Set([await band(0), await band(40), await band(80)]).size, `below the footer at ${width}x${tall}`).toBe(1);
      const { seen: shown, of } = got.primary as { seen: number; of: number };
      expect.soft(shown, `primary at ${width}x${tall}`).toBeGreaterThanOrEqual(of - 2);
      expect.soft(worst, `covered at ${width}x${tall}`).toBeLessThanOrEqual(2);
      if (width <= 640 && got.shortest != null) expect.soft(got.shortest as number, `target at ${width}x${tall}`).toBeGreaterThanOrEqual(44);
      await close(page);
    }
  });
}

test('FR_UI_05 X12 the "is reporting" line of a 63 character name is one tidy block', async ({ browser }) => {
  for (const width of [390, 1440]) {
    const page = await open(browser, width, 900);
    await signIn(page);
    await page.route('**/api/v1/enrollment-tokens/*', async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const token = await (await route.fetch()).json();
      await route.fulfill({ json: { ...token, use_count: 1, hosts: [{ id: 'hst_long', name: long, first_seen_at: now() }] } });
    });
    await visit(page, 'overview');
    await page.evaluate(() => (window as any).openAddHost());
    await page.locator('#ah-create').click();
    const line = page.locator('.ah-host');
    await expect(line).toContainText('is reporting', { timeout: 10_000 });
    const got = await line.evaluate((e) => {
      const [icon, text, button] = [...e.children].map((child) => child.getBoundingClientRect());
      return { height: Math.round(e.getBoundingClientRect().height), iconBeside: icon.right <= text.left && icon.top < text.top + 20, buttonBeside: button.left >= text.right && button.top < text.top + 20 };
    });
    expect.soft(got.iconBeside && got.buttonBeside).toBe(true);
    await close(page);
  }
});

test('FR_UI_01 X14 a viewer reads a long role and region in full', async ({ browser }) => {
  const role = 'primary database of the payments platform and its read replicas '.repeat(2).slice(0, 100);
  const region = 'Asia Pacific (Jakarta) availability zone ap-southeast-3a and its twin';
  for (const width of [390, 800, 1024, 1440]) {
    const page = await open(browser, width, 900);
    await signIn(page);
    await asUser(page, { viewer: true });
    await fleetOf(page, [host('db-primary', { role, region }), host('web-1', { role: 'web', region: 'Jakarta' })]);
    const read = () => page.locator('.dhead .sub span').evaluateAll((all) => all.map((e) => [e.textContent, e.scrollWidth - e.clientWidth, Math.round(e.getBoundingClientRect().x), Math.round(e.getBoundingClientRect().y)] as const));
    await visit(page, 'overview/hst_db-primary');
    await expect(page.locator('.dhead .sub')).toContainText('primary database');
    const cut = Math.max(...(await read()).map((s) => s[1]));
    const sideways = await overflow(page, '.detail');
    expect.soft(cut).toBe(0);
    expect.soft(sideways).toBe(0);
    await close(page);
  }
});

test('FR_UI_01 the pages above run under the content security policy', async ({ browser }) => {
  const page = await open(browser, 390);
  const csp = await guard(page);
  await signIn(page);
  await visit(page, 'settings');
  await csp();
  await close(page);
});

test.describe('the screens of alerts, checks and incidents on a phone', () => {
  test.describe.configure({ timeout: 90_000 });
  const failing = ['Shop', 'Blog'];
  const ruleName = 'A check of a public page is failing and somebody of the payment platform team should look at it now';

  test.beforeAll(async ({ playwright }) => {
    test.setTimeout(240_000);
    const api = await playwright.request.newContext({ baseURL: origin });
    const send = async (method: string, url: string, data?: object, csrf = '') => {
      for (;;) {
        const answer = await api.fetch(`/api/v1${url}`, { method, headers: { Origin: origin, 'X-CSRF-Token': csrf }, data });
        if (answer.status() !== 429) {
          expect(answer.status(), `${method} ${url} ${await answer.text()}`).toBeLessThan(300);
          return answer.status() === 204 ? null : answer.json();
        }
        await new Promise((done) => setTimeout(done, Number(answer.headers()['retry-after'] ?? 1) * 1000));
      }
    };
    await send('POST', '/auth/login', admin);
    const { csrf_token } = await send('GET', '/me');
    const channel = await send('POST', '/channels', { name: 'Phone', type: 'ntfy', config: { base_url: 'https://ntfy.invalid' }, default_urgencies: ['wake', 'today'] }, csrf_token);
    const rules = (await send('GET', '/alert-rules')).items as { id: string; kind: string }[];
    await send('PATCH', `/alert-rules/${rules.find((r) => r.kind === 'check_failing')!.id}`, { name: ruleName, params: { consecutive_failures: 1, recover_passes: 1 }, channel_ids: [channel.id], runbook: '- Open the page\n- Restart it' }, csrf_token);
    for (const [i, name] of failing.entries()) await send('POST', '/checks', { name, type: 'http', target: `https://page-${i}.invalid/health`, interval_seconds: 30, retries: 0 }, csrf_token);
    await expect.poll(async () => (await send('GET', '/incidents?status=open')).items.length, { timeout: 120_000, intervals: [2000] }).toBe(2);
  });

  const phonePage = async (browser: Browser, width = 390, tall = 844) => {
    const page = await open(browser, width, tall, true);
    await signIn(page);
    return page;
  };
  const drawer = (page: Page) => page.locator('.usplit[data-open] .udet');
  const redrawn = async (page: Page) => {
    await page.waitForTimeout(600);
    await page.evaluate(() => (window as any).render());
    await page.waitForTimeout(400);
  };
  const story = async (page: Page, name = failing[0]) => {
    await visit(page, 'incidents');
    await page.locator('.inbox .inc', { hasText: name }).click();
    await expect(page.locator('.story h1')).toContainText(name);
  };

  test('FR_UI_01 Y1 the check opened from its incident stays open, and Back, Forward and reload keep their word', async ({ browser }) => {
    const page = await phonePage(browser);
    await story(page);
    await page.locator('[data-act=inccheck]').click();
    await redrawn(page);
    await expect.soft(drawer(page)).toContainText(failing[0], { timeout: 1000 });
    await withinTheLimit();
    await page.reload();
    await expect.soft(drawer(page)).toContainText(failing[0], { timeout: 30_000 });
    await page.goBack();
    await expect.soft(page.locator('.story h1')).toContainText(failing[0], { timeout: 2000 });
    await page.goForward();
    await expect.soft(drawer(page)).toContainText(failing[0], { timeout: 2000 });
    await close(page);
  });

  test('FR_UI_01 Y2 Back closes the rule, Forward and reload bring it back, and after the close button Back is not dead', async ({ browser }) => {
    const page = await phonePage(browser);
    await visit(page, 'overview');
    for (const round of [1, 2]) {
      await page.locator('#mnav [data-act=mmore]').click();
      await page.locator('.msheet [data-ms-nav=alerts]').click();
      const row = page.locator('.arow', { hasText: ruleName });
      await row.click();
      await expect(drawer(page)).toBeVisible();
      await page.goBack();
      await page.waitForTimeout(500);
      const got = { drawer: await drawer(page).count(), hash: await page.evaluate(() => location.hash.split('/')[1]) };
      expect.soft(got).toEqual({ drawer: 0, hash: 'alerts' });
      await page.goForward();
      await expect.soft(drawer(page)).toBeVisible({ timeout: 2000 });
      await withinTheLimit();
      await page.reload();
      await expect.soft(drawer(page)).toBeVisible({ timeout: 30_000 });
      await page.locator('.u-close').click({ timeout: 3000 }).catch(() => {});
      await expect.soft(drawer(page)).toHaveCount(0, { timeout: 2000 });
      await page.goBack();
      await page.waitForTimeout(500);
      const after = await page.evaluate(() => location.hash.split('/')[1]);
      expect.soft(after).toBe('overview');
    }
    await close(page);
  });

  test('FR_UI_01 Y2 Y3 a wide screen keeps its two columns and its history', async ({ browser }) => {
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    await visit(page, 'alerts');
    const entries = () => page.evaluate(() => history.length);
    const before = await entries();
    await page.locator('.arow', { hasText: ruleName }).click();
    await expect(page.locator('.udet')).toContainText(ruleName, { timeout: 30_000 });
    expect(await page.evaluate(() => history.state)).toBeNull();
    expect((await entries()) - before).toBeLessThanOrEqual(1);
    await story(page);
    await page.locator('[data-act=incrule]').click();
    await expect(page.locator('.udet')).toContainText(ruleName, { timeout: 30_000 });
    expect(await page.evaluate(() => history.state)).toBeNull();
    await close(page);
  });

  test('FR_UI_01 Y3 Edit rule, Turn on and Create rule open the rule itself on a phone', async ({ browser }) => {
    const page = await phonePage(browser);
    await story(page);
    await page.locator('[data-act=incrule]').click();
    await redrawn(page);
    await expect.soft(drawer(page)).toContainText(ruleName, { timeout: 1000 });
    await page.goBack();
    await expect.soft(page.locator('.story h1')).toContainText(failing[0], { timeout: 2000 });
    await visit(page, 'alerts');
    await page.locator('.arow', { hasText: 'Disk almost full' }).click();
    await page.locator('.udet [data-act=adup]').click();
    await page.locator('#re-save').click();
    await expect.soft(drawer(page)).toContainText('(copy)', { timeout: 5000 });
    await page.goBack();
    await expect.soft(drawer(page)).toHaveCount(0, { timeout: 2000 });
    expect.soft(await page.evaluate(() => location.hash.split('/')[1])).toBe('alerts');
    await page.locator('[data-act=apreset]').first().click();
    await redrawn(page);
    await expect.soft(drawer(page)).toHaveCount(1, { timeout: 1000 });
    await close(page);
  });

  test('FR_UI_01 Y4 Back after Acknowledge returns to the tab it left', async ({ browser }) => {
    const page = await phonePage(browser);
    await story(page, failing[1]);
    await page.locator('.actbar [data-act=move]', { hasText: 'Acknowledge' }).click();
    await expect(page.locator('.actbar')).toContainText('Acknowledged');
    await page.goBack();
    const tab = page.locator('[data-act=tab][aria-pressed=true]');
    await page.waitForTimeout(500);
    await expect.soft(tab).toContainText('Open', { timeout: 1000 });
    await close(page);
  });

  test('FR_UI_08 Y5 Y6 the check detail has the height of the screen', async ({ browser }) => {
    for (const [width, tall, least] of [[414, 719, 560], [896, 370, 260]] as const) {
      const page = await phonePage(browser, width, tall);
      await visit(page, 'uptime');
      await page.locator('.urow', { hasText: failing[0] }).click();
      await expect(drawer(page)).toBeVisible();
      await page.waitForTimeout(500);
      const box = (await drawer(page).boundingBox())!;
      const got = { top: Math.round(box.y), height: Math.round(box.height) };
      expect.soft(got.height).toBeGreaterThanOrEqual(least);
      if (width === 414) {
        await visit(page, 'alerts');
        await page.locator('.arow', { hasText: ruleName }).click();
        await expect(drawer(page)).toBeVisible();
        await page.waitForTimeout(500);
        expect.soft((await drawer(page).boundingBox())!.y).toBeGreaterThan(120);
      }
      await close(page);
    }
  });

  test('FR_UI_04 Y7 a private address of a channel is refused with its reason', async ({ browser }) => {
    const page = await phonePage(browser);
    await visit(page, 'overview');
    for (const [url, privately] of [['http://100.101.102.103', true], ['http://127.0.0.1:9', false]] as const) {
      await expect(async () => {
        await page.evaluate(() => (window as any).closeModal({ instant: true }));
        await page.evaluate(() => (window as any).openHubChannel());
        await page.locator('#ch-base_url').fill(url, { timeout: 3000 });
      }).toPass({ timeout: 30_000 });
      await page.locator('#ch-save').click();
      const said = page.locator('#ch-base_url-err');
      await expect(said).toBeVisible();
      if (privately) await expect.soft(said).toContainText('It is on a private network. Private addresses', { timeout: 1000 });
      else await expect.soft(said).not.toContainText('private', { timeout: 1000 });
    }
    await close(page);
  });

  test('FR_UI_04 B4 the whole reason of a refused address is above the buttons when the keyboard is up', async ({ browser }) => {
    const page = await phonePage(browser, 390, 400);
    await visit(page, 'overview');
    await expect(async () => {
      await page.evaluate(() => (window as any).closeModal({ instant: true }));
      await page.evaluate(() => (window as any).openHubChannel());
      await page.locator('#ch-base_url').fill('http://100.101.102.103', { timeout: 3000 });
    }).toPass({ timeout: 30_000 });
    await page.locator('#ch-base_url').press('Enter');
    const said = page.locator('#ch-base_url-err');
    await expect(said).toContainText('private network');
    await page.waitForTimeout(500);
    const hidden = await said.evaluate((e) => {
      const box = e.getBoundingClientRect();
      let covered = 0;
      for (let y = box.top + 0.5; y < box.bottom; y += 1) covered += Number(document.elementFromPoint(box.x + 20, y) !== e);
      return covered;
    });
    expect.soft(hidden).toBeLessThanOrEqual(2);
    await close(page);
  });

  test('FR_UI_08 Y8 the rule list shows how long a rule has been firing', async ({ browser }) => {
    for (const width of [414, 360]) {
      const page = await phonePage(browser, width);
      await visit(page, 'alerts');
      const row = page.locator('.arow', { hasText: ruleName });
      await expect(row).toContainText('Firing', { timeout: 30_000 });
      const got = await row.evaluate((e) => {
        const last = e.querySelector('.a-last') as HTMLElement;
        return { row: Math.round(e.getBoundingClientRect().height), lastShown: !!last.offsetParent, cut: last.scrollWidth - last.clientWidth + Math.max(0, last.scrollHeight - last.clientHeight) };
      });
      if (width === 414) expect.soft(got.cut).toBeLessThanOrEqual(1);
      else expect.soft(got.lastShown).toBe(false);
      await close(page);
    }
  });

  test('FR_UI_08 Y8 on a tablet or desktop the rows of the rule list keep their height', async ({ browser }) => {
    for (const width of [1024, 1100]) {
      const page = await open(browser, width, 900, false);
      await signIn(page);
      await visit(page, 'alerts');
      const row = page.locator('.arow', { hasText: ruleName });
      await expect(row).toBeVisible({ timeout: 30_000 });
      expect.soft(await height(row), `${width}`).toBe(50);
      await close(page);
    }
  });

  const target = (locator: Locator) =>
    measured(locator, (e) => {
      const box = e.getBoundingClientRect();
      const y = box.y + box.height / 2;
      return Math.min(...[0.1, 0.5, 0.9].map((part) => {
        let reach = 0;
        for (let d = -30; d <= 30; d += 1) reach += Number(e.contains(document.elementFromPoint(box.x + box.width * part, y + d)));
        return reach;
      }));
    });

  test('FR_UI_08 Y9 Y12 the numbers and urgency of a rule are easy to tap', async ({ browser }) => {
    for (const width of [390, 360]) {
      const page = await phonePage(browser, width);
      await visit(page, 'alerts');
      await page.locator('.arow', { hasText: ruleName }).click();
      await expect(drawer(page)).toBeVisible();
      await page.waitForTimeout(500);
      const chips = await page.locator('.udet .ach.ed').all();
      const lines = await page.locator('.udet .a-urg .btn').evaluateAll((all) =>
        Math.max(...all.map((e) => {
          const range = document.createRange();
          range.selectNodeContents(e);
          return new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size;
        })),
      );
      const got = { chip: Math.min(...(await Promise.all(chips.map(target)))), urgencyLines: lines };
      expect.soft(got.chip).toBeGreaterThanOrEqual(44);
      expect.soft(got.urgencyLines).toBe(1);
      await close(page);
    }
  });

  test('FR_UI_08 A5 a tap puts the caret where it lands in a number of a rule', async ({ browser }) => {
    const page = await phonePage(browser);
    await visit(page, 'alerts');
    await page.locator('.arow', { hasText: ruleName }).click();
    await expect(drawer(page)).toBeVisible();
    await page.waitForTimeout(500);
    const input = page.locator('.udet .ach.ed input').first();
    await expect(async () => {
      const carets: number[] = [];
      for (const side of [0, 1]) {
        await input.evaluate((e: HTMLInputElement) => {
          e.blur();
          e.value = '8500';
          e.setSelectionRange(2, 2);
        });
        const box = (await input.boundingBox())!;
        await page.mouse.click(side ? box.x + box.width - 2 : box.x + 2, box.y + box.height / 2);
        await page.waitForTimeout(400);
        carets.push(await input.evaluate((e: HTMLInputElement) => e.selectionStart!));
      }
      expect(carets).toEqual([0, 4]);
    }).toPass({ timeout: 10_000 });
    await close(page);
  });

  test('FR_UI_01 B3 Back still closes a rule after the filter was changed with it closed', async ({ browser }) => {
    const page = await phonePage(browser);
    await visit(page, 'alerts');
    await page.locator('.arow', { hasText: ruleName }).click({ timeout: 30_000 });
    await expect(drawer(page)).toBeVisible();
    await page.locator('.u-close').click();
    await expect(drawer(page)).toHaveCount(0);
    await page.locator('[data-act=afilter][data-arg=off]').click();
    await page.locator('[data-act=afilter][data-arg=all]').click();
    await page.goForward();
    await expect(drawer(page)).toBeVisible();
    await page.goBack();
    await expect.soft(drawer(page)).toHaveCount(0, { timeout: 2000 });
    await close(page);
  });

  test('FR_UI_01 A7 closing a rule or a check with its button slides it out', async ({ browser }) => {
    for (const [hash, row] of [['alerts', '.arow'], ['uptime', '.urow']] as const) {
      const page = await phonePage(browser);
      await page.goto(`/#/${hash}`);
      await page.locator(row).first().click();
      await expect(drawer(page)).toBeVisible();
      await page.waitForTimeout(800);
      await page.evaluate(() => {
        const w = window as any;
        w.seen = [];
        const tick = () => {
          const pane = document.querySelector('.udet');
          if (pane) w.seen.push(Math.round(pane.getBoundingClientRect().x));
          if (w.seen.length < 40) requestAnimationFrame(tick);
        };
        requestAnimationFrame(tick);
      });
      await page.locator('.u-close').click();
      await page.waitForTimeout(900);
      const between = await page.evaluate(() => new Set((window as any).seen.filter((x: number) => x > 1 && x < innerWidth - 1)).size);
      expect.soft(between, hash).toBeGreaterThanOrEqual(3);
      await close(page);
    }
  });

  test('FR_UI_01 ARY108 data that arrives while the detail slides does not make it jump, and is drawn once it has stopped', async ({ browser }) => {
    for (const [hash, row] of [['alerts', '.arow'], ['uptime', '.urow']] as const) {
      const page = await phonePage(browser);
      await visit(page, hash);
      await page.evaluate(() => document.documentElement.classList.remove('still'));
      const slides = async (press: () => Promise<void>, before: number) => {
        await page.evaluate((early) => {
          const w = window as any;
          w.seen = [];
          const tick = () => {
            w.seen.push(Math.round(document.querySelector('.udet')!.getBoundingClientRect().x));
            w.frame = requestAnimationFrame(tick);
          };
          addEventListener('click', () => {
            tick();
            setTimeout(() => { w.old = document.querySelector('.udet'); w.render(); }, early);
          }, { capture: true, once: true });
        }, before);
        await press();
        await page.waitForTimeout(700);
        return page.evaluate(() => {
          const w = window as any;
          cancelAnimationFrame(w.frame);
          return { between: new Set(w.seen.filter((x: number) => x > 1 && x < innerWidth - 1)).size, drawn: !document.contains(w.old) };
        });
      };
      for (const early of [0, 20, 100]) {
        const opened = await slides(() => page.locator(row).first().click(), early);
        await expect(drawer(page)).toBeVisible();
        const closed = await slides(() => page.locator('.u-close').click(), early);
        await expect(drawer(page)).toHaveCount(0);
        expect.soft(opened.between, `${hash} opens, ${early} ms`).toBeGreaterThanOrEqual(3);
        expect.soft(closed.between, `${hash} closes, ${early} ms`).toBeGreaterThanOrEqual(3);
        expect.soft([opened.drawn, closed.drawn], `${hash} is drawn, ${early} ms`).toEqual([true, true]);
      }
      await page.locator(row).first().click();
      await expect(drawer(page)).toBeVisible();
      await page.waitForTimeout(500);
      await page.locator('.u-close').click();
      await page.evaluate(() => { location.hash = '#/incidents'; });
      await expect(page.locator('.ilist, .inbox').first()).toBeVisible({ timeout: 250 });
      await close(page);
    }
  });

  test('FR_UI_01 ARY108 no order of opening, closing, turning, leaving and hiding keeps the page from being drawn', async ({ browser }) => {
    test.setTimeout(90_000);
    for (const motion of ['no-preference', 'reduce'] as const) {
      const page = await phonePage(browser);
      await page.emulateMedia({ reducedMotion: motion });
      await visit(page, 'alerts');
      await page.evaluate(() => document.documentElement.classList.remove('still'));
      const stuck = await page.evaluate(async () => {
        const w = window as any, wrong: string[] = [];
        const wait = (ms: number) => new Promise((done) => setTimeout(done, ms));
        const press = (at: string) => {
          const el = document.querySelector(at);
          for (const type of ['pointerdown', 'pointerup', 'click']) el?.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true }));
        };
        const does: Record<string, () => void> = {
          open: () => press('.arow, .urow'), close: () => press('.u-close'), back: () => history.back(), draw: () => w.render(), hide: () => document.dispatchEvent(new Event('visibilitychange')),
          rules: () => { location.hash = '#/alerts'; }, checks: () => { location.hash = '#/uptime'; }, away: () => { location.hash = '#/overview'; }, turn: () => dispatchEvent(new Event('resize')), leave: () => dispatchEvent(new Event('blur')),
        };
        let state = 7;
        const below = (n: number) => (state = (state * 48271) % 2147483647) % n;
        for (let round = 0; round < 20; round++) {
          const done: string[] = [];
          for (let i = 0; i < 6; i++) {
            const name = Object.keys(does)[below(10)];
            done.push(name);
            does[name]();
            await wait([0, 5, 30, 120][below(4)]);
          }
          const old = document.querySelector('#view')!.firstElementChild;
          w.render();
          await wait(420);
          if (document.contains(old)) wrong.push(done.join(' '));
          if (!['#/alerts', '#/uptime'].some((page) => location.hash.startsWith(page))) location.hash = '#/alerts';
        }
        return wrong;
      });
      expect(stuck, motion).toEqual([]);
      await close(page);
    }
  });

  test('FR_UI_01 W3 the time of a result and what it found stay apart', async ({ browser }) => {
    for (const width of [1440, 1024, 414, 360]) {
      const page = await open(browser, width, 900, width <= 640);
      await signIn(page);
      await page.route(/\/api\/v1\/checks\/chk_[^/?]+$/, async (route) => {
        const answer = await route.fetch();
        if (!answer.ok()) return route.fulfill({ response: answer });
        const detail = await answer.json();
        detail.recent_results = [{ ts: now(), probe: 'hub', ok: false, slow: false, latency_ms: null, status_code: null, error: 'tls', tls_days_left: null, in_maintenance: false, trigger: 'scheduled' }];
        await route.fulfill({ json: detail });
      });
      await visit(page, 'uptime');
      await page.locator('.urow', { hasText: failing[0] }).click({ timeout: 30_000 });
      const row = page.locator('.udet table tbody tr', { hasText: 'certificate' });
      await expect(row).toBeVisible({ timeout: 30_000 });
      const gap = await row.evaluate((tr) => {
        const text = (cell: Element) => {
          const range = document.createRange();
          range.selectNodeContents(cell);
          return [...range.getClientRects()];
        };
        const [time, said] = [...tr.children];
        return Math.round(Math.min(...text(said).map((r) => r.left)) - Math.max(...text(time).map((r) => r.right)));
      });
      expect.soft(gap, `${width}`).toBeGreaterThanOrEqual(12);
      await close(page);
    }
  });

  test('FR_UI_08 Tab goes on into More options of a check', async ({ browser }) => {
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    await visit(page, 'uptime');
    await expect(async () => {
      await page.evaluate(() => (window as any).closeModal({ instant: true }));
      await page.evaluate(() => (window as any).openHubCheck());
      await page.locator('#nc-more summary').click({ timeout: 3000 });
    }).toPass({ timeout: 30_000 });
    await page.keyboard.press('Tab');
    await expect(page.locator('#nc-timeout')).toBeFocused();
    await close(page);
  });

  test('FR_UI_08 Y10 Y11 the toast buttons and More options are 44 px', async ({ browser }) => {
    const page = await phonePage(browser);
    await visit(page, 'uptime');
    await page.locator('.urow', { hasText: failing[0] }).click();
    await page.locator('.udet [data-act=upause]').click();
    await expect(page.locator('.toast .t-act')).toBeVisible();
    await page.waitForTimeout(600);
    const toast = { undo: await target(page.locator('.toast .t-act')), close: await target(page.locator('.toast .t-x')) };
    await page.locator('.toast .t-act').click();
    await expect(async () => {
      await page.evaluate(() => (window as any).closeModal({ instant: true }));
      await page.evaluate(() => (window as any).openHubCheck());
      await expect(page.locator('#nc-more summary')).toBeVisible({ timeout: 3000 });
    }).toPass({ timeout: 30_000 });
    await page.waitForTimeout(400);
    const got = { ...toast, more: await height(page.locator('#nc-more summary')) };
    for (const size of Object.values(got)) expect.soft(size).toBeGreaterThanOrEqual(44);
    await close(page);
  });

  test('FR_INC_02 Z2 the proof of a recovery wraps a 63 character name inside a 360 px screen', async ({ browser }) => {
    const page = await phonePage(browser, 360, 740);
    await page.route(/\/api\/v1\/incidents\/inc_[^/?]+$/, async (route) => {
      const answer = await route.fetch();
      if (!answer.ok()) return route.fulfill({ response: answer });
      const detail = await answer.json();
      Object.assign(detail.incident, { status: 'resolved', resolve_reason: 'recovered', resolved_at: now(), check: null, host: { id: 'hst_long', name: long }, rule: { ...detail.incident.rule, kind: 'host_offline' } });
      await route.fulfill({ json: detail });
    });
    await story(page);
    const said = page.locator('.actbar .who');
    await expect(said).toContainText(`Recovered: ${long} reported again.`);
    const got = { wider: await overflow(page, '.actbar .who'), page: await overflow(page, '#view'), height: await height(said) };
    expect.soft(got.wider).toBeLessThanOrEqual(0);
    expect.soft(got.page).toBe(0);
    await close(page);
  });

  test('FR_INC_07 Z3 quick switching between tabs seen before never draws a skeleton', async ({ browser }) => {
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    await visit(page, 'incidents');
    const tab = (status: string) => page.locator(`[data-act=tab][data-arg=${status}]`).click();
    for (const status of ['open', 'ack', 'resolved', 'open']) {
      await tab(status);
      await expect(page.locator('.inbox[inert], .view .sk-page')).toHaveCount(0, { timeout: 30_000 });
      await page.waitForTimeout(800);
    }
    await page.evaluate(() => {
      const w = window as any;
      w.drawn = 0;
      const tick = () => {
        w.drawn += Number(!!document.querySelector('#view .sk-page'));
        requestAnimationFrame(tick);
      };
      requestAnimationFrame(tick);
    });
    for (let i = 0; i < 12; i += 1) {
      await tab(['ack', 'resolved', 'open'][i % 3]);
      await page.waitForTimeout(100);
    }
    const drawn = await page.evaluate(() => (window as any).drawn);
    expect(drawn).toBe(0);
    await close(page);
  });

  test('FR_UI_01 C5 Back closes a dialog over an open rule or check, and the drawer with it', async ({ browser }) => {
    for (const [hash, row, edit] of [['alerts', '.arow', 'aedit'], ['uptime', '.urow', 'uedit']] as const) {
      const page = await phonePage(browser);
      await visit(page, hash);
      await page.locator(row).first().click({ timeout: 30_000 });
      await page.locator(`.udet [data-act=${edit}]`).click();
      await expect(page.locator('#modal-scrim .modal')).toBeVisible();
      await withinTheLimit();
      await page.goBack();
      await expect.soft(page.locator('#modal-scrim'), hash).toBeHidden({ timeout: 3000 });
      await expect.soft(drawer(page), hash).toHaveCount(0, { timeout: 3000 });
      await close(page);
    }
  });

  test('FR_INC_06 ARY_91 S3 the inbox gives way when the sidebar is opened on a narrow screen', async ({ browser }) => {
    for (const width of [641, 700]) {
      const page = await open(browser, width, 900, false);
      await signIn(page);
      await story(page);
      await page.locator('[data-act=side]').filter({ visible: true }).first().click();
      const list = () => page.locator('.ilist').evaluate((e) => Math.round(e.getBoundingClientRect().width));
      await expect.soft.poll(list, { message: `inbox at ${width}` }).toBe(300);
      if (width === 700) await expect.soft.poll(() => overflow(page, '.story'), { message: 'story at 700' }).toBe(0);
      await close(page);
    }
  });

  test('FR_INC_06 C4 a step can be ticked right after Acknowledge', async ({ browser }) => {
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    await story(page);
    await page.route(/\/api\/v1\/(?!stream)/, async (route) => {
      await new Promise((done) => setTimeout(done, 300));
      await route.continue();
    });
    const step = page.locator('.story .step-tick').first();
    await page.locator('.actbar [data-act=move]', { hasText: 'Acknowledge' }).click();
    await page.waitForFunction(() => document.querySelector('.ilist .tabs [data-arg=ack]')?.getAttribute('aria-pressed') === 'true', null, { polling: 'raf' });
    await page.waitForTimeout(60);
    const box = (await step.boundingBox())!;
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    await expect.soft(step).toHaveAttribute('aria-checked', 'true', { timeout: 4000 });
    await close(page);
  });

  const shop = async (page: Page) => {
    const asked = await Promise.all(['open', 'ack'].map(async (status) => (await (await page.request.get(`/api/v1/incidents?status=${status}`)).json()).items as { id: string; title: string }[]));
    await visit(page, `incidents/${asked.flat().find((i) => i.title.includes(failing[0]))!.id}`);
    await expect(page.locator('.story h1')).toContainText(failing[0]);
  };

  const commands = ['Check the disk: `df -h /var/lib/postgresql`', 'Find what grew: `du -sh /var/* | sort -h`', 'Clear it: `sudo journalctl --vacuum-size=200M`', 'Watch it for a day', 'Then `sudo systemctl restart postgresql`', ...Array.from({ length: 8 }, (_, i) => `Look at shard ${i + 1} with \`pg_lsclusters --shard ${i + 1}\``)];
  const covered = (page: Page) =>
    page.evaluate(() => {
      const scroller = [document.querySelector('.story')!, document.querySelector('#view')!].find((e) => e.scrollHeight > e.clientHeight + 1 && /auto|scroll/.test(getComputedStyle(e).overflowY))!;
      const buttons = [...document.querySelectorAll('.actbar button')].filter((e) => e.checkVisibility({ visibilityProperty: true }));
      const hits = new Set<string>();
      for (let y = 0; y <= scroller.scrollHeight - scroller.clientHeight; y += 4) {
        scroller.scrollTop = y;
        for (const button of buttons) {
          const box = button.getBoundingClientRect();
          for (const fx of [0.1, 0.5, 0.9])
            for (const fy of [0.1, 0.5, 0.9]) {
              const hit = document.elementFromPoint(box.left + box.width * fx, box.top + box.height * fy);
              if (!button.contains(hit)) hits.add(`${button.textContent} <- ${hit?.textContent?.slice(0, 30)}`);
            }
        }
      }
      return { buttons: buttons.length, hits: [...hits] };
    });

  test('FR_UI_08 ARY_111 A1 no runbook command is drawn over the action bar, on a phone held sideways', async ({ browser }) => {
    for (const [width, tall, touch] of [[844, 390, true], [1366, 700, false]] as const) {
      const page = await open(browser, width, tall, touch);
      await signIn(page);
      await served(page, /\/api\/v1\/incidents\/inc_[^/?]+$/, (body) => Object.assign(body, { runbook: commands.map((step) => `- ${step}`).join('\n'), incident: { ...body.incident, status: 'open' } }));
      await shop(page);
      await expect(page.locator('.story .cmd')).toHaveCount(12);
      const got = await covered(page);
      expect.soft(got.buttons, `${width}`).toBe(3);
      expect.soft(got.hits, `${width}`).toEqual([]);
      await close(page);
    }
  });

  const insets = async (page: Page, given: { top?: number; left?: number; right?: number; bottom?: number }) => (await page.context().newCDPSession(page)).send('Emulation.setSafeAreaInsetsOverride' as any, { insets: given });
  const within = (page: Page, selector: string, given: { top?: number; left?: number; right?: number; bottom?: number }) =>
    page.locator(selector).evaluateAll((all, inset) =>
      all.filter((e) => e.getClientRects().length).flatMap((e) => {
        const box = e.getBoundingClientRect();
        const out = [inset.left! - box.left, inset.top! - box.top, box.right - (innerWidth - inset.right!), box.bottom - (innerHeight - inset.bottom!)].map(Math.round);
        return out.some((by) => by > 0) ? [`${e.getAttribute('aria-label') || e.textContent!.trim().slice(0, 20)}: ${out}`] : [];
      }).concat(all.some((e) => e.getClientRects().length) ? [] : ['nothing to measure']), { top: 0, left: 0, right: 0, bottom: 0, ...given });

  test('FR_UI_08 ARY_111 A2 a phone held sideways keeps every control clear of the notch and the home bar', async ({ browser }) => {
    const notch = { left: 47, right: 47, bottom: 21 };
    for (const [width, tall] of [[844, 390], [667, 375]] as const) {
      const page = await open(browser, width, tall, true);
      await insets(page, notch);
      await signIn(page);
      await fleetOf(page, [sized(999), dead('db-old')]);
      await visit(page, 'overview');
      await expect(page.locator('.side [data-act=nav]').first()).toBeVisible();
      expect.soft((await page.locator('.statusbar').boundingBox())!.height, `${width} status bar`).toBeLessThanOrEqual(54);
      expect.soft((await unit(page, 'ov-egress')).wrapped, `${width} egress`).toBe(false);
      const nav = await page.locator('.side [data-act=nav]').evaluateAll((all) => all.map((e) => {
        const box = e.getBoundingClientRect();
        return { left: Math.round(box.left), width: Math.round(box.width), past: Math.round(box.right - document.querySelector('.main')!.getBoundingClientRect().left) };
      }));
      expect.soft(Math.min(...nav.map((n) => n.left)), `${width} sidebar clear of the notch`).toBeGreaterThanOrEqual(notch.left);
      expect.soft(Math.min(...nav.map((n) => n.width)), `${width} sidebar keeps its width`).toBeGreaterThanOrEqual(36);
      expect.soft(Math.max(...nav.map((n) => n.past)), `${width} sidebar beside the page`).toBeLessThanOrEqual(0);
      for (const part of ['.mark-btn', '#top [data-act=addhost]', '.sb-btn', '#sb-live']) expect.soft(await within(page, part, notch), `${width} ${part}`).toEqual([]);
      await page.evaluate(() => (window as any).toast('Saved', { duration: 60_000 }));
      await page.waitForTimeout(600);
      expect.soft(await within(page, '.toast', notch), `${width} toast`).toEqual([]);
      await page.evaluate(() => (window as any).setTune(true));
      await expect.soft.poll(() => within(page, '#tune', { left: notch.left, right: notch.right }), { message: `${width} Customize` }).toEqual([]);
      await page.evaluate(() => (window as any).setTune(false));
      await visit(page, 'alerts');
      await expect(async () => {
        await page.evaluate(() => (window as any).openHubRule(null));
        await expect(page.locator('#re-save')).toBeVisible({ timeout: 3000 });
      }).toPass({ timeout: 30_000 });
      await page.waitForTimeout(600);
      for (const part of ['#modal-scrim .m-head button', '#re-save']) expect.soft(await within(page, part, notch), `${width} ${part}`).toEqual([]);
      await page.evaluate(() => (window as any).closeModal({ instant: true }));
      await shop(page);
      expect.soft(await within(page, '.actbar button', notch), `${width} actbar`).toEqual([]);
      await close(page);
    }
    const upright = { top: 47, bottom: 34 };
    const page = await phonePage(browser);
    await insets(page, upright);
    await visit(page, 'alerts');
    await expect(async () => {
      await page.evaluate(() => (window as any).openHubRule(null));
      await expect(page.locator('#re-save')).toBeVisible({ timeout: 3000 });
    }).toPass({ timeout: 30_000 });
    await page.waitForTimeout(600);
    for (const part of ['#modal-scrim .m-head button', '#re-save']) expect.soft(await within(page, part, upright), `upright ${part}`).toEqual([]);
    await close(page);
  });

  test('FR_UI_08 ARY_111 A2 a phone held sideways can read the incident above its buttons, and reach every choice of Mute', async ({ browser }) => {
    const notch = { left: 44, right: 44, bottom: 21 };
    for (const [width, tall, given] of [[667, 375, {}], [780, 360, notch], [812, 375, notch], [667, 375, notch]] as const) {
      const page = await open(browser, width, tall, true);
      await insets(page, given);
      await signIn(page);
      await shop(page);
      const narrow = width === 667 && given === notch;
      const got = await page.locator('.actbar').evaluate((bar) => ({
        rows: new Set([...bar.querySelectorAll('.btns button')].filter((e) => e.getClientRects().length).map((e) => Math.round(e.getBoundingClientRect().top))).size,
        room: Math.round(bar.getBoundingClientRect().top - document.querySelector('.story')!.getBoundingClientRect().top),
      }));
      if (!narrow) expect.soft(got.rows, `${width} buttons side by side`).toBe(1);
      if (!narrow) expect.soft(got.room, `${width} room to read`).toBeGreaterThanOrEqual(100);
      await page.locator('.actbar [data-act=amenu]').tap();
      const choices = page.locator('.actbar .amenu [role=menuitem]');
      await expect(choices).toHaveCount(3);
      await page.waitForTimeout(300);
      expect.soft(await choices.evaluateAll((all) => all.filter((e) => {
        const box = e.getBoundingClientRect();
        return !e.contains(document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2));
      }).map((e) => e.textContent)), `${width} choices out of reach`).toEqual([]);
      await close(page);
    }
  });

  const wide = 'w'.repeat(63);
  const facts = async (page: Page, more: { name: string; address: string }) => {
    await fleetOf(page, [host(more.name, { id: 'hst_far', address: more.address, region: 'South East Asia, Jakarta, the second availability zone', provider: 'Example Cloud Infrastructure' })]);
    await served(page, /\/api\/v1\/incidents\/inc_[^/?]+$/, (body) => Object.assign(body.incident, { check: null, host: { id: 'hst_far', name: more.name }, rule: { ...body.incident.rule, kind: 'host_offline' } }));
    await shop(page);
    return page.locator('.story .facts').evaluate((all) => {
      const lines = (e: Element) => {
        const range = document.createRange();
        const tops = [...e.childNodes].filter((n) => n.nodeType === 3 && n.textContent!.trim()).flatMap((n) => (range.selectNodeContents(n), [...range.getClientRects()].map((r) => Math.round(r.top))));
        return new Set(tops).size;
      };
      return { host: lines(all.querySelector('[data-act=tohost]')!), rule: lines(all.querySelector('[data-act=incrule]')!), wider: all.scrollWidth - all.clientWidth };
    });
  };

  test('FR_UI_01 ARY_111 A4 long facts of an incident go to the next line, and no link breaks letter by letter', async ({ browser }) => {
    const address = '2001:0db8:85a3:0000:0000:8a2e:0370:7334';
    for (const [name, hostLines] of [['web-1', 1], [wide, 2]] as const) {
      const page = await open(browser, 1440, 900, false);
      await signIn(page);
      const got = await facts(page, { name, address });
      expect.soft(got.rule, name).toBe(1);
      expect.soft(got.host, name).toBeLessThanOrEqual(hostLines);
      expect.soft(got.wider, name).toBeLessThanOrEqual(0);
      await close(page);
    }
  });

  const muteFirst = (page: Page, hosts: { id: string; name: string }[], by = 'Grace') => {
    const ago = new Date(Date.now() - 3600_000).toISOString(), soon = new Date(Date.now() + 3600_000).toISOString();
    return served(page, /\/api\/v1\/silences(\?.*)?$/, (body) => (body.items = hosts.map((h, i) => ({ id: `sil_far${i}`, rule: null, host: h, incident_id: null, starts_at: ago, ends_at: soon, reason: null, created_by: { id: 'usr_1', display_name: by }, created_at: ago, ended_at: null, active: true }))));
  };
  const maintained = (page: Page, name: string, by = name) => {
    const ago = new Date(Date.now() - 3600_000).toISOString(), soon = new Date(Date.now() + 3600_000).toISOString();
    return served(page, /\/api\/v1\/maintenance-windows(\?.*)?$/, (body) => (body.items = [{ id: 'mnt_far', name, kind: 'once', starts_at: ago, ends_at: soon, affects: { rules: '*', hosts: '*' }, enabled: true, active_now: true, next_runs: [{ starts_at: ago, ends_at: soon }], created_by: { id: 'usr_1', display_name: by }, created_at: ago, updated_at: ago }]));
  };

  test('FR_UI_01 ARY_111 A5 the host table gives way to long names instead of scrolling sideways', async ({ browser }) => {
    const names = [`x${'abcdefghij'.repeat(6)}ab`, `postgres-primary-ap-southeast-1-customer-facing-${'z'.repeat(15)}`];
    const busy = (name: string) => host(name, { group: { id: 'grp_9', name: wide }, region: wide, latest: { ...host('x').latest, load15: 1234.56, net_rx_bps: 1e12, net_tx_bps: 9.99e11, uptime_seconds: 86_400 * 3650 } });
    for (const width of [641, 700, 768, 1024, 1280, 1366, 1440]) {
      const page = await open(browser, width, 900, false);
      await signIn(page);
      await fleetOf(page, [...names.map(busy), dead('proxmox-node-12')]);
      await muteFirst(page, [{ id: `hst_${names[0]}`, name: names[0] }]);
      await visit(page, 'overview');
      await expect(page.locator('tr.row .hmute')).toHaveCount(1);
      const rows = await page.locator('tr.row').evaluateAll((all) => Math.max(...all.map((e) => Math.round(e.getBoundingClientRect().height))));
      expect.soft(rows, `a long name stays on one line at ${width}`).toBeLessThanOrEqual(39);
      expect.soft(await overflow(page, '.tablewrap'), `table at ${width}`).toBe(0);
      expect.soft(await overflow(page, '#view'), `page at ${width}`).toBe(0);
      await close(page);
    }
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    await fleetOf(page, [host('db-primary'), host('edge-singapore-02')]);
    await muteFirst(page, [{ id: 'hst_db-primary', name: 'db-primary' }]);
    await visit(page, 'overview');
    await expect(page.locator('tr.row .hmute')).toHaveCount(1);
    const read = () => page.locator('tr.row', { hasText: 'db-primary' }).evaluate((row) => {
      const name = row.querySelector('.hn-t')!;
      return { cut: name.scrollWidth - name.clientWidth, lines: Math.round(name.getBoundingClientRect().height / name.parentElement!.getBoundingClientRect().height), gap: Math.round(row.querySelector('.hmute')!.getBoundingClientRect().left - name.getBoundingClientRect().right) };
    });
    await expect.soft.poll(read).toEqual({ cut: 0, lines: 1, gap: 16 });
    await close(page);
  });

  test('FR_UI_01 ARY_111 A6 a group name without a space does not push the lists sideways', async ({ browser }) => {
    for (const width of [390, 768, 1024, 1440]) {
      const page = await open(browser, width, 900, width <= 640);
      await signIn(page);
      await served(page, /\/api\/v1\/checks(\?.*)?$/, (body) => body.items.forEach((check: any) => (check.group = { ...check.group, name: wide })));
      await served(page, /\/api\/v1\/groups(\?.*)?$/, (body) => body.items.forEach((group: any) => (group.name = wide)));
      await visit(page, 'uptime');
      await expect(page.locator('.ugrp').first()).toContainText(wide);
      expect.soft(await overflow(page, '.ulist'), `uptime at ${width}`).toBe(0);
      if (width > 640) {
        await fleetOf(page, [host('web-1', { group: { id: 'grp_9', name: wide } })]);
        await visit(page, 'overview/hst_web-1');
        await expect(page.locator('.grp')).toContainText(wide);
        expect.soft(await overflow(page, '.hlist'), `hosts at ${width}`).toBe(0);
        expect.soft(await page.locator('.grp').evaluate((e) => Math.round(e.lastElementChild!.getBoundingClientRect().width)), `CPU in one piece at ${width}`).toBeGreaterThan(20);
      }
      await close(page);
    }
  });

  test('FR_UI_01 ARY_111 A7 a long server address or name stays inside Channels and Maintenance', async ({ browser }) => {
    for (const width of [360, 768, 1366]) {
      const page = await open(browser, width, 900, width <= 768);
      await signIn(page);
      await served(page, /\/api\/v1\/channels(\?.*)?$/, (body) => body.items.forEach((channel: any) => Object.assign(channel, { summary: `https://${'n'.repeat(120)}.example.com`, config: { base_url: `https://${'n'.repeat(120)}.example.com` }, last_test_at: new Date(Date.now() - 3600_000).toISOString(), updated_at: now(), last_test_ok: true, last_error: null, last_error_at: null })));
      await muteFirst(page, [{ id: 'hst_far', name: 'n'.repeat(100) }], 'g'.repeat(100));
      await maintained(page, 'm'.repeat(100), 'g'.repeat(100));
      await visit(page, 'alerts');
      for (const [tab, seen] of [['channels', 'nnnnnnnnnn'], ['maintenance', 'gggggggggg']] as const) {
        await page.locator(`#top [data-act=atab][data-arg=${tab}]`).click();
        await expect(page.locator('.a-page .a-mrow', { hasText: seen }).first()).toBeVisible();
        expect.soft(await overflow(page, '.a-page'), `${tab} at ${width}`).toBe(0);
        if (tab === 'channels') expect.soft(await page.locator('.a-r1 b', { hasText: 'Delivered' }).first().evaluate((e) => Math.round(e.getBoundingClientRect().height)), `Delivered in one piece at ${width}`).toBeLessThan(24);
        expect.soft(await overflow(page, '#view'), `${tab} page at ${width}`).toBe(0);
      }
      await close(page);
    }
  });

  test('FR_UI_08 ARY_111 A8 the More sheet keeps a long group name and its count inside its button', async ({ browser }) => {
    for (const width of [390, 360]) {
      const page = await phonePage(browser, width);
      await served(page, /\/api\/v1\/groups(\?.*)?$/, (body) => body.items.forEach((group: any) => (group.name = wide)));
      await fleetOf(page, Array.from({ length: 120 }, (_, i) => host(`web-${i}`, { group: { id: 'grp_9', name: wide } })));
      await visit(page, 'overview');
      await page.locator('#mnav [data-act=mmore]').click();
      await page.waitForTimeout(500);
      const got = await page.locator('.msheet [data-ms-sc]', { hasText: wide }).first().evaluate((button) => {
        const [edge, count] = [button.getBoundingClientRect(), button.querySelector('.mono')!.getBoundingClientRect()];
        return { countOutside: Math.max(0, Math.round(count.right - edge.right)), lines: Math.round(count.height / parseFloat(getComputedStyle(button).fontSize)), wider: button.scrollWidth - button.clientWidth };
      });
      expect.soft(got, `${width}`).toEqual({ countOutside: 0, lines: 1, wider: 0 });
      expect.soft(await overflow(page, '.msheet'), `${width}`).toBe(0);
      await close(page);
    }
  });

  test('FR_INC_02 ARY_111 A9 the maintenance sentence above the buttons wraps a name without a space', async ({ browser }) => {
    for (const width of [360, 390, 641]) {
      const page = await open(browser, width, 844, width <= 640);
      await signIn(page);
      await maintained(page, 'm'.repeat(100));
      await shop(page);
      const said = page.locator('.actbar .who');
      await expect(said).toContainText('holds notifications');
      expect.soft(await overflow(page, '.actbar .who'), `${width}`).toBe(0);
      expect.soft(await overflow(page, '#view'), `${width} page`).toBe(0);
      expect.soft(await overflow(page, '.story'), `${width} story`).toBe(0);
      await close(page);
    }
  });

  const short = async (page: Page, selector: string) => {
    const all = await page.locator(selector).filter({ visible: true }).all();
    expect(all.length, selector).toBeGreaterThan(0);
    const got: string[] = [];
    for (const one of all) {
      const reach = await target(one);
      if (reach < 43) got.push(`${await one.evaluate((e) => e.getAttribute('aria-label') || e.textContent!.trim())}: ${reach}`);
    }
    return got;
  };

  test('FR_UI_08 ARY_111 A10 the rail and the status bar of a tablet can be hit with a finger', async ({ browser }) => {
    for (const width of [641, 768, 900]) {
      const page = await open(browser, width, 1024, true);
      await signIn(page);
      await fleetOf(page, [host('web-1')]);
      await visit(page, 'overview/hst_web-1');
      for (const part of ['.side .nav-i', '.side .rail-host', '.side-foot button', '.sb-btn']) await expect.soft.poll(() => short(page, part), { message: `${width} ${part}` }).toEqual([]);
      await close(page);
    }
  });

  test('FR_UI_08 ARY_111 A11 the mute and maintenance lines can be hit with a finger', async ({ browser }) => {
    for (const width of [390, 768]) {
      const page = await open(browser, width, 900, true);
      await signIn(page);
      await fleetOf(page, [host('web-1'), host('web-2', { status: 'warn', status_reason: 'disk at 91%' }), dead('db-old')]);
      await muteFirst(page, [{ id: 'hst_web-1', name: 'web-1' }]);
      for (const [hash, line] of [['overview', '#view .mutes .btn'], ['incidents', '.ilist .mutes .btn'], ['incidents', '.ilist .lg button'], ['alerts', '#astat button.as-i']] as const) {
        await visit(page, hash);
        await expect(page.locator(line).first()).toBeVisible();
        await expect.soft.poll(() => short(page, line), { message: `${width} ${hash}` }).toEqual([]);
      }
      await close(page);
    }
  });

  const sixHours = (page: Page) =>
    served(page, /\/api\/v1\/incidents\/inc_[^/?]+$/, (body) => (body.chart = { metric_label: 'Heartbeats per minute', note: 'Expected 4 per minute', threshold: null, breached_at: null, from: new Date(Date.now() - 6 * 3600_000).toISOString(), to: now(), step_seconds: 300, values: Array.from({ length: 72 }, () => 4) }));

  test('FR_UI_08 ARY_111 A12 the time axis of an incident fits its story at 641 px', async ({ browser }) => {
    for (const width of [641, 700, 1024]) {
      const page = await open(browser, width, 900, false);
      await signIn(page);
      await sixHours(page);
      await shop(page);
      await expect(page.locator('.inc-chart .xaxis span').last()).toBeVisible();
      expect.soft(await overflow(page, '.story'), `${width}`).toBe(0);
      expect.soft(await overflow(page, '.inc-chart'), `${width} chart`).toBe(0);
      await expect.soft(page.locator('.inc-chart .xaxis span').filter({ visible: true }), `${width}`).toHaveCount(width < 700 ? 3 : 5);
      await close(page);
    }
  });

  test('FR_UI_09 ARY_111 A13 the knob of a switch does not slide when motion is reduced', async ({ browser }) => {
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    await page.goto('/#/alerts');
    const knob = page.locator('.arow .a-sw i').first();
    const slides = () => knob.evaluate((e) => getComputedStyle(e).transitionDuration);
    await expect(knob).toBeAttached();
    expect.soft(await slides()).toBe('0.18s');
    await page.emulateMedia({ reducedMotion: 'reduce' });
    expect.soft(await slides()).toBe('0s');
    await close(page);
  });

  test('FR_UI_01 ARY_111 A14 a muted host far down the table does not stretch the page', async ({ browser }) => {
    const page = await open(browser, 1440, 900, false);
    await signIn(page);
    const names = Array.from({ length: 60 }, (_, i) => `web-${String(i).padStart(2, '0')}`);
    await fleetOf(page, names.map((name) => host(name)));
    await muteFirst(page, [{ id: 'hst_web-59', name: 'web-59' }]);
    await visit(page, 'overview');
    await expect(page.locator('tr.row .hmute')).toHaveCount(1);
    expect(await page.locator('.main').evaluate((e) => e.scrollHeight - e.clientHeight)).toBe(0);
    await close(page);
  });

  test('FR_UI_08 ARY_111 A15 the range buttons are 44 px wide, and the token dialog fits 320 px', async ({ browser }) => {
    const page = await phonePage(browser);
    await fleetOf(page, [host('web-1')]);
    await visit(page, 'overview/hst_web-1');
    const ranges = page.locator('[data-act=range]').filter({ visible: true });
    await expect(ranges).toHaveCount(3);
    await expect.soft.poll(async () => Math.min(...(await ranges.evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().width)))))).toBeGreaterThanOrEqual(44);
    await page.setViewportSize({ width: 320, height: 640 });
    await visit(page, 'settings/account');
    await page.locator('[data-act=tokennew]').click();
    await expect(page.locator('#tk-days')).toBeVisible();
    await page.waitForTimeout(400);
    expect.soft(await overflow(page, '#modal-scrim .modal')).toBe(0);
    expect.soft(await overflow(page, '#tk-days')).toBe(0);
    expect.soft(await page.locator('#tk-days button').evaluateAll((all) => new Set(all.map((e) => Math.round(e.getBoundingClientRect().top))).size), 'one row').toBe(1);
    await close(page);
  });

  const reachesTheEnd = (page: Page, scroller: string, last: string) =>
    page.evaluate(async ([box, item]) => {
      document.querySelector('#view')!.classList.add('is-offline');
      const bar = document.querySelector<HTMLElement>('#dstate')!;
      bar.hidden = false;
      bar.className = 'state-bar offline';
      bar.textContent = 'Connection lost. The hub cannot be reached, so what you see may be old. Trying again.';
      (window as any).placeBanner();
      for (const e of [document.querySelector(box)!, document.querySelector('#view')!]) e.scrollTop = e.scrollHeight;
      const all = [...document.querySelectorAll(item)].filter((e) => e.getClientRects().length);
      return Math.round(all.at(-1)!.getBoundingClientRect().bottom - bar.getBoundingClientRect().top);
    }, [scroller, last] as const);

  test('FR_UI_03 ARY_111 A17 the connection banner never hides the last line of Settings or of the inbox', async ({ browser }) => {
    for (const [width, tall] of [[360, 640], [390, 664]] as const) {
      const page = await phonePage(browser, width, tall);
      for (const [hash, last] of [['settings/account', '#view .settings button'], ['settings/backups', '#view .settings :is(a, button)']] as const) {
        await visit(page, hash);
        await expect(page.locator(last).first()).toBeVisible();
        await page.waitForTimeout(500);
        expect.soft(await reachesTheEnd(page, '.settings', last), `${hash} at ${width}`).toBeLessThanOrEqual(0);
      }
      await close(page);
    }
    const page = await open(browser, 1440, 400, false);
    await signIn(page);
    await served(page, /\/api\/v1\/incidents(\?.*)?$/, (body) => body.items.length && (body.items = Array.from({ length: 8 }, (_, i) => ({ ...body.items[i % body.items.length], id: i < body.items.length ? body.items[i].id : `inc_more${i}` }))));
    await shop(page);
    await expect(page.locator('.inbox .inc')).toHaveCount(8);
    await expect(page.locator('.actbar')).toBeVisible();
    expect.soft(await reachesTheEnd(page, '.ilist', '.inbox .inc')).toBeLessThanOrEqual(0);
    await close(page);
  });
});

const served = (page: Page, url: string | RegExp, change: (body: any) => void) =>
  page.route(url, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    const answer = await route.fetch();
    if (!answer.ok()) return route.fulfill({ response: answer });
    const body = await answer.json();
    change(body);
    await route.fulfill({ json: body });
  });

const PARAMS = { host_offline: {}, check_failing: { consecutive_failures: 2, recover_passes: 2 }, metric_threshold: { metric: 'disk', operator: 'above', threshold: 90, clear_threshold: 80 }, disk_forecast: { fills_within_hours: 24, only_above_pct: 70 }, cert_expiry: { days_below: 14 }, host_rebooted: { uptime_below_seconds: 600 } };
const SCOPES = [['all', null], ['group', 'grp_1'], ['group', 'grp_gone'], ['host', 'hst_long'], ['host', 'hst_gone'], ['check', 'chk_gone']] as const;

const parted = () => {
  const atoms: { text: string; box?: DOMRect; chip?: boolean }[] = [];
  const walk = (node: Node) => {
    if (node instanceof Element && node.classList.contains('ach')) atoms.push({ text: node.textContent!, box: node.getBoundingClientRect(), chip: true });
    else if (node.nodeName === 'BR') atoms.push({ text: '' });
    else if (node.nodeType === 1) node.childNodes.forEach(walk);
    else
      for (const word of node.textContent!.matchAll(/\S+/g)) {
        const range = document.createRange();
        range.setStart(node, word.index);
        range.setEnd(node, word.index + word[0].length);
        atoms.push({ text: word[0], box: range.getBoundingClientRect() });
      }
  };
  walk(document.querySelector('#asent')!);
  const apart = (a: (typeof atoms)[number], b: (typeof atoms)[number]) => Math.min(a.box!.bottom, b.box!.bottom) - Math.max(a.box!.top, b.box!.top) < 4;
  const pane = document.querySelector('.udet')!;
  return {
    split: atoms.flatMap((atom, i) => {
      if (!atom.chip) return [];
      const [before, after] = [atoms[i - 1], atoms[i + 1]];
      return [...(before?.box && !before.chip && apart(before, atom) ? [`${before.text} | ${atom.text}`] : []), ...(after && /^[.,]$/.test(after.text) && (apart(atom, after) || atom.box!.bottom - after.box!.bottom > 8) ? [`${atom.text} | ${after.text}`] : [])];
    }),
    wider: pane.scrollWidth - pane.clientWidth,
  };
};

test('FR_UI_08 ARY_91 S1 S4 a word, its value and the dot after it stay on one line', async ({ browser }) => {
  test.setTimeout(120_000);
  for (const width of [1440, 1024, 390, 360]) {
    const page = await open(browser, width, 900);
    await signIn(page);
    await fleetOf(page, [host(long, { id: 'hst_long' })]);
    await served(page, '**/api/v1/groups?*', (body) => (body.items = [{ id: 'grp_1', name: 'Disaster recovery' }]));
    let shapes: any[] = [];
    await served(page, '**/api/v1/alert-rules?*', (body) => {
      shapes = Object.entries(PARAMS).flatMap(([kind, params]) => SCOPES.filter(([type]) => type !== 'check' || kind === 'check_failing' || kind === 'cert_expiry')
        .map(([type, id]) => ({ ...body.items[0], id: `rul_${kind}_${type}_${id}`, name: `${kind} ${type} ${id}`, preset_key: null, kind, scope: { type, id }, params, for_seconds: 300, enabled: true, channels: [] })));
      body.items = shapes;
    });
    await page.route(/\/alert-rules\/rul_[^/?]+\/history/, (route) => route.fulfill({ json: { episodes: [] } }));
    await visit(page, 'alerts');
    await expect(page.locator('.arow').first()).toBeVisible();
    const split: string[] = [];
    let wider = 0;
    for (const { id, name } of shapes) {
      await page.evaluate((rule) => (innerWidth <= 760 ? (window as any).openDetail('alerts', rule) : (document.querySelector(`.arow[data-arg="${rule}"]`) as HTMLElement).click()), id);
      await expect(page.locator('.udet h2')).toHaveText(name);
      if (id === 'rul_metric_threshold_all_null') await expect.soft(page.locator('#asent')).toHaveText('When disk used is above % for min on any host.Clears below %.');
      const got = await page.evaluate(parted);
      split.push(...got.split.map((pair) => `${name}: ${pair}`));
      wider = Math.max(wider, got.wider);
    }
    expect.soft(split, `${width}`).toEqual([]);
    expect.soft(wider, `${width}`).toBe(0);
    await close(page);
  }
});

test('FR_UI_08 ARY_91 S3 the tabs say Acknowledged at every width, and 999 fits in each', async ({ browser }) => {
  test.setTimeout(120_000);
  for (const [width, counts] of [[1440, 999], [1024, 999], [641, 999], [390, 999], [360, 999], [360, 9999]]) {
    const page = await open(browser, width, 900);
    await signIn(page);
    await served(page, /\/api\/v1\/incidents\/summary/, (body) => (body.open = body.ack = body.resolved = counts));
    await visit(page, 'incidents');
    const tabs = page.locator('.ilist .tabs');
    await expect(tabs.locator('.c').first()).toHaveText(String(counts));
    const got = await tabs.evaluate((e) => ({
      words: [...e.querySelectorAll('button')].map((button) => (button as HTMLElement).innerText.split(/\s/)[0]),
      wider: e.scrollWidth - e.clientWidth,
      list: Math.round(e.parentElement!.getBoundingClientRect().width),
    }));
    expect.soft(got.words, `${width} ${counts}`).toEqual(['Open', 'Acknowledged', 'Resolved']);
    expect.soft(got.wider, `${width} ${counts}`).toBe(0);
    if (width > 640) expect.soft(got.list, `${width}`).toBeGreaterThanOrEqual(340);
    await close(page);
  }
});

const channelNamed = (name: string, i: number) => ({ id: `chn_${i}`, name, type: 'ntfy', enabled: true, needs_reentry: false, default_urgencies: [], config: {}, secret_hints: {}, created_at: now(), updated_at: now() });

test('FR_UI_08 ARY_91 S5 a phone lists the channels of a rule one to a row', async ({ browser }) => {
  for (const width of [480, 390, 360]) {
    const page = await open(browser, width);
    await signIn(page);
    await served(page, '**/api/v1/channels?*', (body) => (body.items = ['Phone', 'Old pager', 'n'.repeat(100), 'Ops'].map(channelNamed)));
    await visit(page, 'alerts');
    const boxes = page.locator('#re-ch label');
    await expect(async () => {
      await page.evaluate(() => (window as any).openHubRule(null));
      await expect(boxes).toHaveCount(4, { timeout: 3000 });
    }).toPass({ timeout: 30_000 });
    const got = await boxes.evaluateAll((all) => ({
      rows: new Set(all.map((e) => Math.round(e.getBoundingClientRect().top))).size,
      shortest: Math.min(...all.map((e) => Math.round(e.getBoundingClientRect().height))),
      wider: Math.max(...[...all, all[0].closest('.modal')!].map((e) => e.scrollWidth - e.clientWidth)),
    }));
    expect.soft(got.rows, `${width}`).toBe(4);
    expect.soft(got.shortest, `${width}`).toBeGreaterThanOrEqual(44);
    expect.soft(got.wider, `${width}`).toBe(0);
    await close(page);
  }
});

test('FR_UI_01 ARY_91 S6 the account name is whole, a longer one is read in its title, and the buttons keep their size', async ({ browser }) => {
  for (const [touch, tune, theme] of [[false, 32, 32], [true, 42, 44]] as const) {
    for (const [name, whole] of [['Dimas Pratama', true], ['Muhammad Rizky Ananda', false]] as const) {
      const page = await open(browser, 1024, 900, touch);
      await signIn(page);
      await served(page, '**/api/v1/me', (body) => (body.user.display_name = name));
      await visit(page, 'overview');
      const team = page.locator('.side-foot .team');
      await expect(team).toHaveText(name);
      await expect(team).toBeVisible();
      const got = await page.evaluate(() => {
        const element = (selector: string) => document.querySelector<HTMLElement>(`.side-foot ${selector}`)!;
        const reach = (selector: string) => {
          const target = element(selector), box = target.getBoundingClientRect();
          let wide = 0;
          for (let d = -30; d <= 30; d += 1) wide += Number(target.contains(document.elementFromPoint(box.x + box.width / 2 + d, box.y + box.height / 2)));
          return wide;
        };
        const team = element('.team');
        return { whole: team.scrollWidth <= team.clientWidth, cut: getComputedStyle(team).textOverflow, title: element('.who').title, buttons: [reach('.tune-btn'), reach('[data-act=theme]')] };
      });
      expect.soft(got, name).toEqual({ whole, cut: 'ellipsis', title: `${name} · admin`, buttons: [tune, theme] });
      await page.locator('.side-tog').click();
      await expect(page.locator('.side-foot .who')).toBeHidden();
      const middles = await page.locator('.side-foot > .av, .side-foot > button').evaluateAll((all) => all.map((e) => e.getBoundingClientRect()).map((box) => box.x + box.width / 2));
      expect.soft(new Set(middles).size, 'one line down the collapsed sidebar').toBe(1);
      await close(page);
    }
  }
});

test('FR_NOTIF_03 ARY_91 S7 no empty room is left for a test result that is not there yet', async ({ browser }) => {
  for (const width of [1440, 390]) {
    const page = await open(browser, width);
    await signIn(page);
    await page.route(/\/api\/v1\/channels$/, (route) => route.request().method() === 'POST' ? route.fulfill({ status: 201, json: { ...channelNamed('Phone', 1), revealed_topic: 'a'.repeat(16) } }) : route.fallback());
    await page.route('**/api/v1/channels/chn_1/test', (route) => route.fulfill({ json: { ok: true, error: null, tested_at: now() } }));
    await visit(page, 'alerts');
    await expect(async () => {
      await page.evaluate(() => (window as any).closeModal({ instant: true }));
      await page.evaluate(() => (window as any).openHubChannel());
      await page.locator('#ch-save').click({ timeout: 3000 });
    }).toPass({ timeout: 30_000 });
    await expect(page.locator('#ch-bound')).not.toBeEmpty();
    await page.waitForTimeout(400);
    const gaps = () => page.locator('#modal-scrim .m-body').evaluate((body) => {
      const [info, result, bound] = ['.m-info', '#ch-result', '#ch-bound'].map((part) => body.querySelector(part)!.getBoundingClientRect());
      return { above: Math.round(result.top - info.bottom), between: Math.round(bound.top - info.bottom) };
    });
    expect.soft((await gaps()).between, `${width}`).toBe(14);
    await expect.soft(page.getByRole('status').and(page.locator('#ch-result'))).toBeAttached();
    await page.locator('#ch-test').click();
    await expect(page.locator('#ch-result')).toContainText('Delivered');
    expect.soft((await gaps()).above, `${width}`).toBe(24);
    await close(page);
  }
});

test('FR_ALERT_11 ARY_91 S8 the button at the top follows the tab, and nothing beside it moves', async ({ browser }) => {
  for (const [width, viewer] of [[1440, false], [1024, false], [390, false], [360, false], [390, true]] as const) {
    const page = await open(browser, width);
    await signIn(page);
    await asUser(page, { viewer });
    await served(page, '**/api/v1/channels?*', (body) => (body.items = []));
    await visit(page, 'alerts');
    const tab = (name: string) => page.locator(`#top [data-act=atab][data-arg=${name}]`);
    const read = () => page.evaluate(() => ({
      top: [...document.querySelectorAll('#top .top-acts .primary')].map((e) => e.textContent!.trim()),
      inPage: document.querySelectorAll('#view .a-pagehead button').length,
      places: [...document.querySelectorAll('#top .atabs button, #top .top-acts .primary')].map((e) => [Math.round(e.getBoundingClientRect().x), Math.round(e.getBoundingClientRect().width)]),
    }));
    await expect(tab('rules')).toBeVisible();
    const rules = await read();
    await tab('channels').press('Enter');
    await expect(page.locator('#view h2')).toHaveText('Channels');
    const channels = await read();
    expect.soft([rules.top, channels.top, channels.inPage], `${width} ${viewer}`).toEqual(viewer ? [[], [], 0] : [['New rule'], ['Add channel'], 0]);
    expect.soft(channels.places, `${width}`).toEqual(rules.places);
    await expect.soft(tab('channels')).toBeFocused({ timeout: 1000 });
    if (width === 1440 && !viewer) {
      await page.evaluate(() => (location.hash = '#/overview'));
      await expect(page.locator('#view .apage')).toHaveCount(0);
      await page.keyboard.press('Control+k');
      await page.keyboard.type('Go to Alert rules');
      await page.keyboard.press('Enter');
      await expect.soft(page.locator('#top .top-acts .primary')).toHaveText('Add channel', { timeout: 2000 });
      await page.locator('#top .top-acts .primary').click();
      await expect.soft(page.locator('#ch-save')).toBeVisible();
      await page.keyboard.press('Escape');
      await expect.soft(page.locator('#top .top-acts .primary')).toBeFocused();
    }
    await close(page);
  }
  const page = await open(browser, 360);
  await signIn(page);
  await fleetOf(page, [host('db-primary')]);
  await visit(page, 'alerts');
  await page.evaluate("S.scope = 'Production'; render()");
  for (const name of ['rules', 'channels']) {
    await page.locator(`#top [data-act=atab][data-arg=${name}]`).click();
    await expect(page.locator('#top .crumb')).toContainText('Production');
    const [crumb, button] = await page.locator('#top .crumb, #top .top-acts .primary').evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().y + e.getBoundingClientRect().height / 2)));
    expect.soft(Math.abs(button - crumb), `${name} beside the title`).toBeLessThanOrEqual(2);
  }
  await close(page);
});

test('FR_UI_08 ARY_91 S9 the four numbers of a check stand two by two on a phone', async ({ browser }) => {
  for (const [width, days, rows] of [[1440, 89, [4]], [1024, 89, [4]], [481, 89, [4]], [480, 89, [2, 2]], [390, 89, [2, 2]], [360, 89, [2, 2]], [360, null, [3]]] as const) {
    const page = await open(browser, width, 900);
    await signIn(page);
    const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
    await page.request.post('/api/v1/checks', { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: { name: 'Certificate check', type: 'http', target: 'https://cert.invalid/', interval_seconds: 300 } });
    await served(page, /\/api\/v1\/checks(\/chk_[^/?]+)?(\?.*)?$/, (body) => (body.items ?? [body.check ?? body]).forEach((check: any) => (check.tls_days_left = days)));
    await visit(page, 'uptime');
    await page.locator('.urow', { hasText: 'Certificate check' }).first().click();
    const facts = page.locator('.udet .u-facts .fact');
    await expect(facts).toHaveCount(days === null ? 3 : 4);
    const tops = await facts.evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().y)));
    expect.soft([...new Set(tops)].map((top) => tops.filter((t) => t === top).length), `${width} ${days}`).toEqual(rows);
    if (rows.length === 2) expect.soft(tops[2] - tops[0] - (await height(facts.first())), `${width}`).toBe(14);
    await close(page);
  }
});

async function busyAlerts(page: Page) {
  const seen = { beat: {} as object, settings: {} as object, off: false, unsent: false, broken: false, calm: false };
  const soon = new Date(Date.now() + 3600_000).toISOString(), ago = new Date(Date.now() - 3600_000).toISOString();
  await fleetOf(page, [host('web-1')]);
  await served(page, /\/api\/v1\/hub\/status$/, (body) => (body.heartbeat = { configured: true, ...seen.beat }));
  await served(page, /\/api\/v1\/hub\/settings$/, (body) => Object.assign(body, { quiet_enabled: true, heartbeat_url_set: true, heartbeat_needs_reentry: false, ...seen.settings }));
  await served(page, /\/api\/v1\/alert-rules(\?.*)?$/, (body) => {
    body.items.forEach((rule: any) => Object.assign(rule, { channels: [{ id: 'chn_ok', name: 'Phone', type: 'ntfy' }], status: { ...rule.status, state: 'ok', firing: [] } }));
    const metric = body.items.filter((rule: any) => rule.kind === 'metric_threshold');
    metric.slice(0, seen.calm ? 0 : 3).forEach((rule: any) => Object.assign(rule, { urgency: 'today', enabled: true, status: { ...rule.status, state: 'firing', firing: [{ subject_type: 'host', subject_name: 'web-1', since: ago }] } }));
    if (seen.unsent) Object.assign(metric[0], { channels: [] });
    if (seen.broken) body.items.find((rule: any) => rule.kind === 'check_failing').status.health = 'broken';
    if (seen.off) body.items.forEach((rule: any) => (rule.enabled = false));
  });
  await served(page, /\/api\/v1\/silences(\?.*)?$/, (body) => (body.items = [1, 2, 3].map((n) => ({ id: `sil_${n}`, rule: null, host: { id: 'hst_web-1', name: 'web-1' }, incident_id: null, starts_at: ago, ends_at: soon, reason: null, created_by: { id: 'usr_1', display_name: 'Grace' }, created_at: ago, ended_at: null, active: true }))));
  await served(page, /\/api\/v1\/maintenance-windows(\?.*)?$/, (body) => (body.items = [{ id: 'mnt_w', name: 'w', kind: 'once', starts_at: ago, ends_at: soon, affects: { rules: '*', hosts: ['hst_web-1'] }, enabled: true, active_now: true, next_runs: [{ starts_at: ago, ends_at: soon }], created_by: null, created_at: ago, updated_at: ago }]));
  return { seen, ago };
}

test('FR_UI_08 FR_HUB_05 ARY101_N8 a phone shows a heartbeat in trouble whole beside the firing count, and a healthy one takes no room', async ({ browser }) => {
  const page = await open(browser, 360);
  await signIn(page);
  const { seen, ago } = await busyAlerts(page);
  const states = [
    ['failing', { last_error: 'http_4xx (404)', last_error_at: ago }, {}, '3 firing'],
    ['URL cannot be read', {}, { heartbeat_needs_reentry: true }, '3 firing'],
    ['URL cannot be read', {}, { heartbeat_needs_reentry: true }, 'rules off'],
    ['held back', { skipped_reason: 'database_failing' }, {}, '3 firing'],
    ['no recent call', { last_ok_at: ago }, {}, '3 firing'],
    ['healthy', { last_ok_at: new Date().toISOString() }, {}, '3 firing'],
  ] as const;
  for (const [name, beat, settings, count] of states) {
    Object.assign(seen, { beat, settings, off: count === 'rules off' });
    await page.setViewportSize({ width: 360, height: 844 });
    await visit(page, 'alerts');
    const chip = page.locator('#astat .as-hb');
    await expect(page.locator('#astat .a-mute')).toBeVisible();
    await expect(page.locator('#astat > .as-i:first-child')).toContainText(count);
    await expect(page.locator('#astat .as-qe')).toBeAttached();
    await expect(chip).toContainText(name === 'healthy' ? /Heartbeat · \d\d:\d\d/ : `Heartbeat · ${name}`);
    for (const width of [360, 390, 414, 760]) {
      await page.setViewportSize({ width, height: 844 });
      if (name === 'healthy') {
        await expect(chip).toBeHidden();
        continue;
      }
      const [said, shown] = await page.evaluate(() => [...document.querySelectorAll('#astat > .as-i:first-child, #astat > .as-hb')].map((e) => e.getBoundingClientRect().toJSON()));
      expect.soft(shown.left - said.right, `${width} ${name}: beside the count`).toBeGreaterThanOrEqual(0);
      expect.soft(shown.left - said.right, `${width} ${name}: beside the count`).toBeLessThanOrEqual(12);
      expect.soft(shown.right, `${width} ${name}: inside the screen`).toBeLessThanOrEqual(width);
      expect.soft(shown.height, `${width} ${name}: big enough to tap`).toBeGreaterThanOrEqual(43);
      expect.soft(await overflow(page, '#astat > .as-hb'), `${width} ${name}: whole`).toBeLessThanOrEqual(0);
      expect.soft(await page.locator('#astat').evaluate((e) => e.scrollLeft), `${width} ${name}: unscrolled`).toBe(0);
    }
  }
  await close(page);
});

test('FR_ALERT_12 FR_UI_08 ARY101_N9 the history of a rule keeps the time and the state whole, and cuts the name', async ({ browser }) => {
  const names = ['db-primary /var/lib/postgresql/16/main/pg_wal', 'web-1'];
  for (const width of [360, 390, 414, 1440]) {
    const page = await open(browser, width);
    await signIn(page);
    await served(page, /\/api\/v1\/alert-rules\/[^/?]+\/history$/, (body) => (body.episodes = [
      { started_at: '2026-01-02T15:04:00Z', ended_at: null, subject_name: names[0] },
      { started_at: '2026-01-01T10:00:00Z', ended_at: '2026-01-03T12:00:00Z', subject_name: names[1] },
    ]));
    await visit(page, 'alerts');
    await page.locator('.arow', { hasText: 'Disk almost full', hasNotText: '(copy)' }).click();
    await expect(page.locator('.udet h2')).toHaveText('Disk almost full');
    const rows = page.locator('#abt .a-ll');
    await expect(rows).toHaveCount(2);
    await expect(rows.first()).toContainText(names[0]);
    for (const [row, name] of names.entries()) {
      const cells = await rows.nth(row).locator('span').evaluateAll((all) => all.map((e) => ({ cut: e.scrollWidth - e.clientWidth, lines: Math.round(e.getBoundingClientRect().height / parseFloat(getComputedStyle(e).fontSize)), title: e.title })));
      expect.soft(cells[0].cut, `${width} ${name}: time whole`).toBeLessThanOrEqual(0);
      expect.soft(cells[2].cut, `${width} ${name}: state whole`).toBeLessThanOrEqual(0);
      expect.soft(cells.map((cell) => cell.lines), `${width} ${name}: one line`).toEqual([1, 1, 1]);
      expect.soft(cells[1].title, `${width} ${name}: title`).toBe(name);
    }
    expect.soft(await overflow(page, '#abt'), `${width}`).toBeLessThanOrEqual(0);
    await close(page);
  }
});

test('FR_UI_08 FR_ALERT_08 ARY101_N1 from 993 to 1280 px a heartbeat in trouble stays whole and the page does not scroll sideways, with the sidebar open or closed', async ({ browser }) => {
  test.setTimeout(120_000);
  for (const side of ['expanded', 'collapsed']) {
    const page = await open(browser, 1024, 768);
    await page.addInitScript((saved) => localStorage.setItem('hw-side', saved), side);
    await signIn(page);
    const { seen, ago } = await busyAlerts(page);
    for (const [state, more, warnings] of [
      ['failing', { beat: { last_error: 'http_4xx (404)', last_error_at: ago }, unsent: true }, 1],
      ['failing', { beat: { last_error: 'http_4xx (404)', last_error_at: ago }, unsent: true, calm: true }, 1],
      ['the longest', { settings: { heartbeat_needs_reentry: true }, unsent: true, broken: true }, 2],
      ['healthy', { beat: { last_ok_at: new Date().toISOString() } }, 0],
    ] as const) {
      Object.assign(seen, { beat: {}, settings: {}, unsent: false, broken: false, calm: false }, more);
      await page.setViewportSize({ width: 1024, height: 768 });
      await visit(page, 'alerts');
      await expect(page.locator('#astat')).toContainText('1 window on · 3 mutes');
      await expect(page.locator('#astat > .as-i:first-child')).toContainText('calm' in more ? 'Nothing firing' : '3 firing');
      await expect(page.locator('#astat > span.as-i')).toHaveCount(1 + warnings);
      await expect(page.locator('#astat > .as-hb')).toContainText(state === 'failing' ? 'Heartbeat · failing' : state === 'healthy' ? /Heartbeat · \d\d:\d\d/ : 'Heartbeat · URL cannot be read');
      for (const width of [993, 1024, 1060, 1100, 1194, 1280]) {
        await page.setViewportSize({ width, height: 768 });
        const at = `${width} ${side} ${state}${'calm' in more ? ', nothing firing' : ''}`;
        if (state === 'healthy') {
          await expect.soft(page.locator('#astat .q-on'), at).toBeVisible();
          continue;
        }
        const seenAt = await page.evaluate(() => {
          const bar = document.querySelector('#astat')!, box = bar.getBoundingClientRect(), first = bar.querySelector(':scope > .as-i')!.getBoundingClientRect(), beat = bar.querySelector(':scope > .as-hb')!.getBoundingClientRect();
          return {
            line: bar.clientWidth,
            shown: Math.round(Math.min(beat.right, box.right, innerWidth) - Math.max(beat.left, box.left)),
            whole: Math.round(beat.width),
            gap: Math.round(beat.left - first.right),
            sideways: Math.max(...[document.scrollingElement!, document.querySelector('#view')!, bar.closest('.upage')!].map((e) => e.scrollWidth - e.clientWidth)),
          };
        });
        expect.soft(seenAt.shown, `${at}: whole ${JSON.stringify(seenAt)}`).toBe(seenAt.whole);
        expect.soft(seenAt.sideways, `${at}: the page ${JSON.stringify(seenAt)}`).toBeLessThanOrEqual(0);
        if (seenAt.line <= 1100) expect.soft(seenAt.gap, `${at}: beside the count`).toBeLessThanOrEqual(18);
      }
    }
    await close(page);
  }
});

test('FR_UI_08 FR_ALERT_09 ARY101_N7 the form of a window does not move under the finger while its dates are written', async ({ browser }) => {
  for (const [width, zone] of [[360, 'Asia/Jakarta'], [360, 'America/Argentina/ComodRivadavia'], [390, 'Asia/Jakarta'], [390, 'America/Argentina/ComodRivadavia'], [414, 'Asia/Jakarta']] as const) {
    const page = await open(browser, width);
    await signIn(page);
    await served(page, /\/api\/v1\/hub\/settings$/, (body) => (body.timezone = zone));
    await served(page, /\/api\/v1\/hub\/status$/, (body) => (body.now = '2026-12-21T02:00:00Z'));
    await visit(page, 'alerts');
    await page.locator('#top [data-act=atab][data-arg=maintenance]').click();
    await page.locator('[data-act=newwin]').click();
    const places: number[] = [], heights: number[] = [];
    for (const [from, until] of [['02:00', '03:00'], ['23:30', '00:30']]) {
      await page.locator('#mw-range').click();
      for (let press = 0; press < 2; press++) await page.locator('[data-day="2026-12-30"]').click();
      for (const [end, time] of [['starts', from], ['ends', until]]) {
        await page.locator(`#mw-${end}-time`).fill(time);
        await page.locator(`#mw-${end}-time`).press('Enter');
      }
      await page.locator('[data-done]').click();
      await expect(page.locator('#mw-range')).toContainText(`Wed 30 Dec ${from} → ${from < until ? 'Wed 30' : 'Thu 31'} Dec ${until}`);
      await expect(page.locator('#mw-when')).toContainText('1 h · in the hub’s time zone');
      places.push(await page.locator('#mw-where').evaluate((e) => Math.round(e.getBoundingClientRect().y + e.closest('.m-scroll, .modal')!.scrollTop)));
      heights.push(await height(page.locator('#mw-when')));
    }
    console.log(width, zone, heights, places);
    expect.soft(new Set(places).size, `${width} ${zone}: ${places} with heights ${heights}`).toBe(1);
    await close(page);
  }
});
