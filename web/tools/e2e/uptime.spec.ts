import { expect, test, type APIResponse, type Page } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { networkInterfaces, tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, errors, guard, startHub } from './app';

const address = '127.0.0.1:4183';
const origin = `http://${address}`;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };
const lan = Object.values(networkInterfaces()).flat().find((a) => a?.family === 'IPv4' && !a.internal && /^(10|192\.168|172\.(1[6-9]|2\d|3[01]))\./.test(a.address))!.address;
const target = `http://${lan}:4184`;

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let status = 200;
const server = createServer((request, response) => {
  response.statusCode = status;
  response.end('Welcome');
});

function missing(page: Page) {
  const paths: string[] = [];
  page.on('response', (response) => response.status() === 404 && paths.push(new URL(response.url()).pathname));
  return () => paths;
}

test.use({ baseURL: origin });
test.describe.configure({ mode: 'serial' });

async function patient(page: Page, send: () => Promise<APIResponse>, status = 200) {
  for (;;) {
    const answer = await send();
    if (answer.status() !== 429) {
      expect(answer.status()).toBe(status);
      return answer.json();
    }
    await page.waitForTimeout(Number(answer.headers()['retry-after'] ?? 1) * 1000);
  }
}

async function signIn(page: Page, settings: object = { allow_private_targets: true }) {
  await patient(page, () => page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: admin }));
  const { csrf_token } = await patient(page, () => page.request.get('/api/v1/me'));
  const headers = { Origin: origin, 'X-CSRF-Token': csrf_token };
  await patient(page, () => page.request.patch('/api/v1/hub/settings', { headers, data: settings }));
  return headers;
}

const makeCheck = (page: Page, headers: Record<string, string>, data: object) => patient(page, () => page.request.post('/api/v1/checks', { headers, data }), 201);

test.beforeAll(async ({ playwright }) => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-uptime-'));
  buildHub(dir);
  hub = await startHub(dir, address);
  const api = await playwright.request.newContext({ baseURL: origin });
  const setup = await api.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: hub.code, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Jakarta' },
  });
  expect(setup.status()).toBeLessThan(300);
  await api.dispose();
  await new Promise<void>((resolve) => server.listen(4184, lan, resolve));
});

test.afterAll(async () => {
  server.close();
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

test('FR_UI_01 FR_CHECK_09 FR_CHECK_10 U5_1 U5_4 U5_5 a first check from an empty hub, run, paused and deleted, seen in two tabs', async ({ page, context }) => {
  test.setTimeout(180_000);
  const seen = errors(page);
  const lost = missing(page);
  const csp = await guard(page);
  await signIn(page, { allow_private_targets: false });

  await page.goto('/#/uptime');
  await expect(page.locator('.udet')).toContainText('No checks yet');
  const middle = async (selector: string) => { const box = (await page.locator(selector).boundingBox())!; return box.x + box.width / 2; };
  expect(Math.abs((await middle('.udet [data-act=newcheck]')) - (await middle('.udet .empty-card')))).toBeLessThan(1);
  const started = Date.now();
  await page.locator('.udet [data-act=newcheck]').click();
  await page.locator('#nc-name').fill('Shop');
  await page.locator('#nc-target').fill('http://127.0.0.1:4184');
  await page.locator('#nc-save').click();
  await expect(page.locator('#nc-target-err')).toContainText('Loopback');
  await page.locator('#nc-target').fill(target);
  await page.locator('#nc-save').click();
  await expect(page.locator('#nc-private')).toContainText('Checks and channels may then reach machines on your own network.');
  await page.locator('#nc-allow').click();
  await expect(page.locator('#nc-private')).toContainText('allowed now');
  await expect(page.locator('#nc-target')).toHaveValue(target);
  await page.locator('#nc-save').click();
  const row = page.locator('.urow', { hasText: 'Shop' });
  await expect(row).toBeVisible();
  await expect(row.locator('.u-ms')).toContainText('ms', { timeout: 30_000 });
  expect(Date.now() - started).toBeLessThan(60_000);
  await expect(page.locator('.u-kick')).toContainText('Up');
  await expect(page.locator('.udet table')).toContainText('200 ·');
  await expect(row.locator('.b90 .d-run')).toHaveCount(1);
  await expect(page.locator('.udet')).not.toContainText(/NaN|null|undefined/);

  const other = await context.newPage();
  await other.goto('/#/uptime');
  await expect(other.locator('.urow', { hasText: 'Shop' })).toBeVisible();
  status = 500;
  await page.locator('[data-act=urun]').click();
  await expect(page.locator('#toasts')).toContainText('unexpected status 500. Status and uptime are unchanged.');
  await expect(page.locator('.u-kick')).toContainText('Up');
  await expect(page.locator('.udet table')).toContainText('Run now');
  status = 200;

  await page.locator('[data-act=upause]').click();
  await expect(page.locator('.u-kick')).toContainText('Paused');
  await expect(other.locator('.urow', { hasText: 'Shop' })).toContainText('paused');
  await page.locator('.toast .t-act').click();
  await expect(page.locator('.u-kick')).toContainText('Up');
  await expect(other.locator('.urow', { hasText: 'Shop' })).not.toContainText('paused');

  await page.locator('#top [data-act=newcheck]').click();
  await page.locator('#nc-type [data-t=tcp]').click();
  await page.locator('#nc-name').fill('Database port');
  await page.locator('#nc-target').fill(`${lan}:4184`);
  await page.locator('#nc-save').click();
  await expect(other.locator('.urow', { hasText: 'Database port' }).locator('.u-ms')).toContainText('ms', { timeout: 30_000 });
  await page.locator('#top [data-act=newcheck]').click();
  await page.locator('#nc-type [data-t=icmp]').click();
  await page.locator('#nc-name').fill('Router');
  await page.locator('#nc-target').fill(lan);
  await page.locator('#nc-save').click();
  await expect(page.locator('.urow', { hasText: 'Router' })).toContainText(/ms|not permitted/, { timeout: 30_000 });

  await row.click();
  await expect(page.locator('.udet h2')).toHaveText('Shop');
  await other.locator('.urow', { hasText: 'Shop' }).click();
  await page.locator('[data-act=uedit]').click();
  await page.locator('#nc-delete').click();
  await page.locator('#nc-delete-yes').click();
  await expect(page.locator('.urow', { hasText: 'Shop' })).toHaveCount(0);
  await expect(other.locator('.udet')).toContainText('This check was deleted');
  await other.close();
  expect(seen.filter((line) => !/422|429|404/.test(line))).toEqual([]);
  expect(lost().filter((url) => !url.startsWith('/api/v1/checks/'))).toEqual([]);
  await csp();
});

test('FR_UI_01 U5_10 long names and addresses stay inside their boxes at every width', async ({ page }, info) => {
  test.setTimeout(180_000);
  const seen = errors(page);
  const lost = missing(page);
  const headers = await signIn(page);
  const made = await makeCheck(page, headers, { name: 'N'.repeat(100), type: 'http', target: `${target}/${'p'.repeat(300)}`, keyword: 'absent', retries: 0 });
  const spilled = (box: string) =>
    page.locator(box).evaluate((root) => {
      const edge = root.getBoundingClientRect().right;
      const clipped = (e: Element) => { for (let p = e.parentElement; p && p !== root; p = p.parentElement) if (['hidden', 'auto', 'scroll'].includes(getComputedStyle(p).overflowX)) return true; return false; };
      return [...root.querySelectorAll('*')].filter((e) => e.getClientRects().length && !clipped(e) && e.getBoundingClientRect().right > edge + 1).map((e) => `${e.tagName}.${e.getAttribute('class')}`);
    });
  for (const [width, scheme] of [[390, 'light'], [768, 'dark'], [1440, 'light'], [1440, 'dark']] as const) {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto('about:blank');
    await page.goto(`/?still#/uptime/${made.id}`);
    await expect(page.locator('.urow').first()).toBeAttached();
    const row = page.locator(`.urow[data-arg="${made.id}"]`);
    await expect(row).toContainText('no keyword', { timeout: 30_000 });
    await page.screenshot({ path: info.outputPath(`list-${width}-${scheme}.png`) });
    if (width < 1000) await row.click();
    await expect(page.locator('.udet h2')).toBeVisible();
    await expect(page.locator('.udet table')).toContainText('keyword');
    await page.screenshot({ path: info.outputPath(`detail-${width}-${scheme}.png`) });
    expect.soft(await spilled('.udet'), `detail ${width}`).toEqual([]);
    expect.soft(await page.locator('.udet').evaluate((e) => e.scrollWidth - e.clientWidth), `detail text ${width}`).toBeLessThanOrEqual(0);
    expect.soft(await spilled('.ulist'), `list ${width}`).toEqual([]);
    expect.soft(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), `page ${width}`).toBeLessThanOrEqual(0);
    await page.locator('[data-act=uedit]').click();
    await page.locator('#nc-more summary').click();
    await page.screenshot({ path: info.outputPath(`edit-${width}-${scheme}.png`) });
    expect.soft(await spilled('#modal-scrim .modal'), `editor ${width}`).toEqual([]);
    await page.locator('#nc-delete').click();
    expect.soft(await spilled('#modal-scrim .modal'), `delete ${width}`).toEqual([]);
    await page.keyboard.press('Escape');
    await expect(page.locator('#modal-scrim')).toBeHidden();
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('about:blank');
  await page.goto('/#/uptime');
  await page.locator('.urow[aria-current=true]').focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.locator('.urow[aria-current=true]')).toBeFocused();
  await page.keyboard.press('Tab');
  expect(seen.filter((line) => !line.includes('429'))).toEqual([]);
  expect(lost()).toEqual([]);
});

test('FR_INC_08 U5_11 an outage of a real check is listed on that check and counted', async ({ page }) => {
  test.setTimeout(180_000);
  const seen = errors(page);
  const headers = await signIn(page);
  const down = await makeCheck(page, headers, { name: 'Closed port', type: 'tcp', target: `${lan}:4185`, interval_seconds: 30, retries: 0 });
  const up = await makeCheck(page, headers, { name: 'Open port', type: 'tcp', target: `${lan}:4184` });
  await page.goto(`/#/uptime/${down.id}`);
  await expect(page.locator('.udet .u-inc')).toContainText(/Open · /, { timeout: 90_000 });
  await expect(page.locator('.udet .u-inc')).toContainText('Closed port');
  await expect(page.locator('.ustrip .stat', { hasText: 'Incidents' }).locator('.v')).toHaveText('1');
  await page.locator(`.urow[data-arg="${up.id}"]`).click();
  await expect(page.locator('.udet')).toContainText('None so far.');
  expect(seen.filter((line) => !line.includes('429'))).toEqual([]);
});

test('FR_UI_13 U5_8 a long list stays where it was scrolled while results come in', async ({ page }) => {
  test.setTimeout(120_000);
  const headers = await signIn(page);
  let last = '';
  for (let i = 10; i < 26; i++) last = (await makeCheck(page, headers, { name: `Many ${i}`, type: 'http', target, paused: true })).id;
  await page.setViewportSize({ width: 1440, height: 520 });
  await page.goto('/#/uptime');
  const list = page.locator('.ulist');
  await expect(page.locator(`.urow[data-arg="${last}"]`)).toBeAttached({ timeout: 20_000 });
  await expect.poll(() => list.evaluate((e) => { e.scrollTop = e.scrollHeight; return e.scrollTop; })).toBeGreaterThan(200);
  const at = await list.evaluate((e) => e.scrollTop);
  await page.request.patch(`/api/v1/checks/${last}`, { headers, data: { name: 'Many renamed' } });
  await expect(page.locator(`.urow[data-arg="${last}"]`)).toContainText('Many renamed');
  expect(await list.evaluate((e) => e.scrollTop)).toBe(at);
  for (const { id, name } of (await (await page.request.get('/api/v1/checks?limit=200')).json()).items) {
    if (name.startsWith('Many')) await page.request.delete(`/api/v1/checks/${id}`, { headers });
  }
});

test('FR_UI_13 U5_8 text marked in the detail stays marked while results come in', async ({ page }) => {
  const headers = await signIn(page);
  const made = await makeCheck(page, headers, { name: 'Marked', type: 'http', target, paused: true });
  await page.goto(`/#/uptime/${made.id}`);
  await page.locator('.udet .u-target').selectText();
  const marked = await page.evaluate(() => getSelection()!.toString());
  expect(marked).toContain('4184');
  await page.request.patch(`/api/v1/checks/${made.id}`, { headers, data: { name: 'Marked again' } });
  await page.waitForTimeout(3000);
  expect(await page.evaluate(() => getSelection()!.toString())).toBe(marked);
});

async function onPhone(page: Page) {
  test.setTimeout(150_000);
  const headers = await signIn(page);
  const left = async () => Number((await page.request.get('/api/v1/me')).headers()['ratelimit-remaining']);
  await expect.poll(left, { message: 'the rate budget of the tests before is back', timeout: 90_000, intervals: [3000] }).toBeGreaterThanOrEqual(50);
  await page.setViewportSize({ width: 390, height: 844 });
  return headers;
}

test('FR_UI_01 U5_10 on a phone a name takes two lines, the time leaves the row and the address says no http', async ({ page }) => {
  const headers = await onPhone(page);
  const made = await makeCheck(page, headers, { name: 'From the phone to the shop front', type: 'http', target });
  await page.goto('/#/uptime');
  const row = page.locator(`.urow[data-arg="${made.id}"]`);
  const name = await row.locator('.u-name b').boundingBox();
  expect(name!.width).toBeGreaterThan(140);
  expect(name!.height).toBeGreaterThan(24);
  expect(await row.locator('.u-name b').evaluate((e) => e.scrollHeight - e.clientHeight)).toBeLessThanOrEqual(1);
  await expect(row.locator('.u-last')).toBeHidden();
  await expect(row).not.toContainText('http://');
  await expect(row.locator('.u-name .mono')).toContainText(`${lan}:4184`);
});

test('FR_UI_01 U5_10 on a phone the four numbers stand two by two', async ({ page }) => {
  await onPhone(page);
  await page.goto('/#/uptime');
  const stats = page.locator('.ustrip .stat');
  await expect(stats).toHaveCount(4);
  const [first, second, third] = await Promise.all([0, 1, 2].map((i) => stats.nth(i).boundingBox()));
  expect(second!.y).toBe(first!.y);
  expect(third!.y).toBeGreaterThanOrEqual(first!.y + first!.height);
  expect(third!.x).toBe(first!.x);
});

test('FR_UI_01 U5_1 on a phone a new check opens its detail, and Back closes it instead of going to another check', async ({ page }) => {
  const headers = await onPhone(page);
  await makeCheck(page, headers, { name: 'Already there', type: 'http', target, paused: true });
  await page.goto('/#/uptime');
  const sheet = page.locator('.usplit');
  await page.locator('#top [data-act=newcheck]').click();
  await page.locator('#nc-name').fill('Made on the phone');
  await page.locator('#nc-target').fill(target);
  await page.locator('#nc-save').click();
  await expect(sheet).toHaveAttribute('data-open', '');
  await expect(page.locator('.udet h2')).toHaveText('Made on the phone');
  await page.goBack();
  await expect(sheet).not.toHaveAttribute('data-open', '');
  await expect(page).toHaveURL(/#\/uptime\/chk_/);
  const other = page.locator('.urow').filter({ hasNotText: 'Made on the phone' }).first();
  await other.click();
  await expect(sheet).toHaveAttribute('data-open', '');
  const opened = await page.locator('.udet h2').innerText();
  await page.goBack();
  await expect(sheet).not.toHaveAttribute('data-open', '');
  await other.click();
  await expect(page.locator('.udet h2')).toHaveText(opened);
  await page.locator('.udet [data-act=uclose]').click();
  await expect(sheet).not.toHaveAttribute('data-open', '');
  await other.click();
  await page.keyboard.press('Escape');
  await expect(sheet).not.toHaveAttribute('data-open', '');
  await page.goForward();
  await expect(sheet).toHaveAttribute('data-open', '');
  await page.goBack();
  await expect(sheet).not.toHaveAttribute('data-open', '');
});

test('FR_CHECK_08 U5_3 on a phone the detail holds the 90 days and the ranges', async ({ page }) => {
  const headers = await onPhone(page);
  const made = await makeCheck(page, headers, { name: 'Ninety days', type: 'http', target, paused: true });
  await page.goto('/#/uptime');
  await page.locator(`.urow[data-arg="${made.id}"]`).click();
  await expect(page.locator('.udet .u-narrow .b90')).toBeVisible();
  await expect(page.locator('.udet .u-facts .l').first()).toHaveText('Uptime · 7d');
  await page.locator('.udet .u-narrow [data-arg="24h"]').click();
  await expect(page.locator('.udet .u-facts .l').first()).toHaveText('Uptime · 24h');
  await expect(page.locator('.udet .u-narrow [data-arg="24h"]')).toHaveAttribute('aria-pressed', 'true');
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.locator('.udet .u-narrow')).toBeHidden();
});
