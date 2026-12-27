import { expect, test, type BrowserContext, type Page } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, counted, errors, guard, startHub, withinTheLimit } from './app';

const address = '127.0.0.1:4188';
declare const STORE: { refresh: () => Promise<unknown> };
const origin = `http://${address}`;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };
const next = 'another long passphrase';

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;

test.describe.configure({ mode: 'serial' });
test.use({ baseURL: origin });
test.beforeEach(async ({ context }) => {
  counted(context);
  await withinTheLimit();
});

test.beforeAll(async ({ playwright }) => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-people-'));
  buildHub(dir);
  hub = await startHub(dir, address);
  const request = await playwright.request.newContext({ baseURL: origin });
  const setup = await request.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: hub.code, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Jakarta' },
  });
  expect(setup.status()).toBeLessThan(300);
  const { csrf_token } = await setup.json();
  expect((await request.post('/api/v1/auth/logout', { headers: { Origin: origin, 'X-CSRF-Token': csrf_token } })).status()).toBe(204);
  await request.dispose();
});

test.afterAll(async () => {
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

const signIn = async (page: Page, email = admin.email, password = admin.password) =>
  (await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: { email, password } })).status();
const me = async (context: BrowserContext) => (await context.request.get(`${origin}/api/v1/me`)).status();
const row = (page: Page, part: string, name: string) => page.locator(`#${part} .a-mrow`).filter({ hasText: name });
const toast = (page: Page, text: string) => expect(page.locator('#toasts')).toContainText(text);
const everywhere = (page: Page) => page.evaluate(() => document.documentElement.outerHTML + location.href + JSON.stringify(history.state) + JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));

test('FR_AUTH_03 FR_AUTH_07 FR_AUTH_10 U8c the account page against the real hub: a token once, a session revoked, a password changed', async ({ page, browser, playwright }) => {
  const csp = await guard(page);
  const logged: string[] = [];
  page.on('console', (message) => logged.push(message.text()));
  const other = await browser.newContext({ baseURL: origin, userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1' });
  const phone = await other.newPage();
  expect(await signIn(page)).toBe(200);
  expect(await signIn(phone)).toBe(200);
  await page.goto('/#/settings/account');
  await expect(page.locator('#ac-sessions .a-mrow')).toHaveCount(2);
  await expect(row(page, 'ac-sessions', 'This browser').getByRole('button')).toHaveCount(0);

  await page.getByRole('button', { name: 'New token' }).click();
  await expect(page.locator('#tk-name')).toBeFocused();
  await expect(page.locator('#modal-scrim input[type=password]')).toHaveCount(0);
  await page.locator('#tk-name').fill('deploy');
  await page.getByRole('button', { name: 'Create token' }).click();
  const secret = (await page.locator('#pp-secret').textContent())!;
  expect(secret).toMatch(/^hwt_/);
  const script = await playwright.request.newContext({ baseURL: origin, extraHTTPHeaders: { Authorization: `Bearer ${secret}` } });
  expect((await script.get('/api/v1/hosts')).status()).toBe(200);
  await page.keyboard.press('Escape');
  await expect(page.locator('#pp-secret')).toBeVisible();
  await page.getByRole('button', { name: 'Done' }).click();
  await expect(page.locator('#modal-scrim')).toBeHidden();
  await expect(row(page, 'ac-tokens', 'deploy')).toContainText('Used in the last 5 minutes');
  expect(await everywhere(page)).not.toContain(secret);
  expect(logged.join()).not.toContain(secret);
  await row(page, 'ac-tokens', 'deploy').getByRole('button').click();
  await page.getByRole('button', { name: 'Revoke token' }).click();
  await toast(page, 'Token revoked.');
  expect((await script.get('/api/v1/hosts')).status()).toBe(401);
  await script.dispose();

  await row(page, 'ac-sessions', 'Safari on iPhone').getByRole('button').click();
  expect(await me(other)).toBe(200);
  await page.getByRole('button', { name: 'Revoke session' }).click();
  await expect(page.locator('#ac-sessions .a-mrow')).toHaveCount(1);
  expect(await me(other)).toBe(401);

  expect(await signIn(phone)).toBe(200);
  const seen = errors(page);
  await page.getByLabel('Current password').fill('not the password');
  await page.getByLabel('New password').fill(next);
  await page.getByRole('button', { name: 'Change password' }).click();
  await expect(page.locator('#ac-current-err')).toHaveText('That is not your current password.');
  await page.getByLabel('Current password').fill(admin.password);
  await page.getByRole('button', { name: 'Change password' }).click();
  await toast(page, 'Password changed. Your other sessions are signed out.');
  await expect(page.getByLabel('Current password')).toHaveValue('');
  await expect(page.locator('#gate')).toBeHidden();
  await expect(page.locator('#sb-live')).toHaveAttribute('data-tip', 'Live');
  await expect(page.locator('#ac-sessions .a-mrow')).toHaveCount(1);
  expect(await me(other)).toBe(401);
  expect(await signIn(phone, admin.email, next)).toBe(200);
  admin.password = next;
  expect(seen.filter((line) => !line.includes('401'))).toEqual([]);
  await csp();
  await other.close();
});

test('FR_USER_01 FR_USER_02 FR_USER_03 FR_USER_04 U8c people against the real hub: invite, join, promote, demote, disable, enable', async ({ page, browser }) => {
  const csp = await guard(page);
  expect(await signIn(page)).toBe(200);
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Manage Ada Lovelace' }).click();
  await expect(page.locator('.modal')).toContainText('You are the only active admin');
  await page.getByRole('button', { name: 'Close', exact: true }).last().click();

  await page.getByRole('button', { name: 'Invite someone' }).click();
  await page.getByLabel('Email (optional)').fill('grace@example.com');
  await page.getByRole('button', { name: 'Create link' }).click();
  const link = (await page.locator('#pp-secret').textContent())!;
  expect(link).toContain(`${origin}/invite#token=hwi_`);
  await page.getByRole('button', { name: 'Done' }).click();
  await expect(page.locator('#modal-scrim')).toBeHidden();
  await expect(row(page, 'us-invites', 'grace@example.com')).toContainText('Waiting');
  expect(await everywhere(page)).not.toContain('hwi_');

  const context = await browser.newContext({ baseURL: origin });
  const guest = await context.newPage();
  await guest.goto(link);
  await guest.getByLabel('Display name').fill('Grace Hopper');
  await guest.getByLabel('Password', { exact: true }).fill(admin.password);
  await guest.getByRole('button', { name: 'Create account' }).click();
  await expect(guest.locator('#view')).toContainText('No hosts yet');
  await expect(row(page, 'us-people', 'Grace Hopper')).toContainText('Viewer', { timeout: 15_000 });
  await expect(page.locator('#us-invites')).toContainText('No invite is waiting');
  await guest.goto('/#/settings/users');
  await expect(guest.getByRole('heading', { name: 'Account' })).toBeVisible();
  await expect(guest.locator('#view .set-nav button')).toHaveText(['Account', 'Appearance']);

  const manage = async (action: string, confirm: string) => {
    await page.getByRole('button', { name: 'Manage Grace Hopper' }).click();
    await page.getByRole('button', { name: action, exact: true }).click();
    await page.getByRole('button', { name: confirm, exact: true }).last().click();
    await expect(page.locator('#modal-scrim')).toBeHidden();
  };
  await manage('Make admin', 'Make admin');
  await expect(row(page, 'us-people', 'Grace Hopper')).toContainText('Admin');
  const { csrf_token } = await (await context.request.get('/api/v1/me')).json();
  expect((await context.request.post('/api/v1/invites', { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: { role: 'viewer' } })).status()).toBe(201);
  await page.getByRole('button', { name: 'Manage Grace Hopper' }).click();
  await page.getByRole('button', { name: 'Make viewer' }).click();
  await expect(page.locator('.modal')).toContainText('The 1 unused invite link they made stops');
  await page.getByRole('button', { name: 'Make viewer' }).click();
  await toast(page, 'Revoked: 1 invite link.');

  await manage('Disable', 'Disable');
  await expect(row(page, 'us-people', 'Grace Hopper')).toContainText('Disabled');
  expect(await me(context)).toBe(401);
  await expect(guest.locator('#gate')).toContainText('Sign in');
  await manage('Enable', 'Enable');
  expect(await signIn(guest, 'grace@example.com')).toBe(200);
  await csp();
  await context.close();
});

test('FR_UI_06 FR_UI_09 U8c Account and Users fit a phone with a long name and a long address', async ({ browser }) => {
  const context = await browser.newContext({ baseURL: origin, viewport: { width: 360, height: 780 }, hasTouch: true, isMobile: browser.browserType().name() === 'chromium' });
  const page = await context.newPage();
  expect(await signIn(page)).toBe(200);
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  const headers = { Origin: origin, 'X-CSRF-Token': csrf_token };
  expect((await page.request.post('/api/v1/invites', { headers, data: { role: 'viewer', email: `${'a'.repeat(64)}@${'b'.repeat(60)}.example.com` } })).status()).toBe(201);
  expect((await page.request.post('/api/v1/me/tokens', { headers, data: { name: 'n'.repeat(100), scope: 'read' } })).status()).toBe(201);
  const fits = () => expect.poll(() => page.evaluate(() => [document.documentElement.scrollWidth - innerWidth, ...[...document.querySelectorAll('#view, #view .a-mrow, .modal')].map((e) => e.scrollWidth - e.clientWidth)].filter((over) => over > 1))).toEqual([]);
  const { secret } = await (await page.request.post('/api/v1/invites', { headers, data: { role: 'viewer' } })).json();
  const long = { email: `${'l'.repeat(64)}@${'m'.repeat(60)}.example.com`, display_name: 'Adelheid Wolfeschlegelsteinhausenbergerdorff-Featherstonehaugh' };
  expect((await context.request.post('/api/v1/invites/accept', { headers: { Origin: origin }, data: { token: secret, password: admin.password, ...long } })).status()).toBe(201);
  expect(await signIn(page)).toBe(200);
  await page.goto('/#/settings/account');
  await expect(row(page, 'ac-tokens', 'nnnn')).toBeVisible();
  await fits();
  await page.goto('/#/settings/users');
  await expect(row(page, 'us-invites', 'aaaa')).toBeVisible();
  await fits();
  const named = (await row(page, 'us-people', 'Grace Hopper').locator('b').boundingBox())!;
  const manage = (await row(page, 'us-people', 'Grace Hopper').getByRole('button').boundingBox())!;
  expect(manage.x).toBeGreaterThanOrEqual(named.x + named.width);
  expect(manage.y).toBeLessThan(named.y + 3 * named.height);
  await page.getByRole('button', { name: 'Manage Grace Hopper' }).click();
  await expect(page.locator('#pp-role')).toBeVisible();
  await fits();
  await page.locator('#m-x').click();
  await page.getByRole('button', { name: 'Manage Adelheid' }).click();
  await page.getByRole('button', { name: 'Make admin' }).click();
  await expect(page.getByRole('button', { name: 'Cancel' })).toBeInViewport({ ratio: 1 });
  await fits();
  await context.close();
});

test('FR_UI_06 U8c a hub upgrade reloads a page with a draft without a dialog, and the draft is there afterwards', async ({ page }) => {
  expect(await signIn(page)).toBe(200);
  let version = '';
  const dialogs: string[] = [];
  page.on('dialog', (dialog) => { dialogs.push(dialog.type()); void dialog.dismiss(); });
  await page.route('**/api/v1/hub/status', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: version ? { ...body, version } : body });
  });
  await page.goto('/#/settings/account');
  await page.getByLabel('Display name').fill('Ada Draft');
  await page.getByLabel('New password').fill('typed but not sent');
  await page.evaluate(() => Object.assign(window, { hwBefore: true }));
  version = '9.9.9';
  await page.evaluate(() => void STORE.refresh());
  await expect.poll(() => page.evaluate(() => 'hwBefore' in window).catch(() => true)).toBe(false);
  await expect(page.getByLabel('Display name')).toHaveValue('Ada Draft');
  await expect(page.getByLabel('New password')).toHaveValue('');
  await expect(page.locator('#ac-head')).toContainText('Not saved yet');
  expect(dialogs).toEqual([]);
});
