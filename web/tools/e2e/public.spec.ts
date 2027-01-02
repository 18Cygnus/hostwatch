import { expect, test, type Page } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { networkInterfaces, tmpdir } from 'node:os';
import path from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { buildHub, errors, guard, startHub } from './app';

const lan = Object.values(networkInterfaces()).flat().find((i) => i?.family === 'IPv4' && /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(i.address))?.address ?? '127.0.0.1';
const password = 'correct horse battery';
const email = 'admin@example.com';

let built = '';
let hubs: Awaited<ReturnType<typeof startHub>>[] = [];
let dirs: string[] = [];

test.beforeAll(() => {
  test.setTimeout(240_000);
  built = mkdtempSync(path.join(tmpdir(), 'hw-public-bin-'));
  buildHub(built);
});

test.afterEach(async () => {
  await Promise.all(hubs.map((hub) => hub.stop()));
  dirs.forEach((dir) => rmSync(dir, { recursive: true, force: true }));
  hubs = [];
  dirs = [];
});

test.afterAll(() => rmSync(built, { recursive: true, force: true }));

async function fresh(listen: string, more: string[] = []) {
  const dir = mkdtempSync(path.join(tmpdir(), 'hw-public-'));
  dirs.push(dir);
  copyFileSync(path.join(built, 'hw'), path.join(dir, 'hw'));
  const hub = await startHub(dir, listen, more);
  hubs.push(hub);
  return { ...hub, dir };
}

const heading = (page: Page, name: string) => page.getByRole('heading', { name });
const stored = (page: Page) => page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, document.cookie, history.state]));

async function toAdmin(page: Page, code: string) {
  await page.getByLabel('Setup code').fill(code);
  await page.keyboard.press('Enter');
  await page.getByRole('checkbox').check();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(heading(page, 'Create the first admin')).toBeVisible();
}

async function createAdmin(page: Page, publicURL?: string) {
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Display name').fill('Ada Lovelace');
  await page.getByLabel('Password', { exact: true }).fill(password);
  if (publicURL !== undefined) await page.getByLabel('Public URL of this hub').fill(publicURL);
  await page.getByRole('button', { name: 'Create admin and sign in' }).click();
}

async function signIn(page: Page, secret = password) {
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Password', { exact: true }).fill(secret);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

async function overview(page: Page) {
  await expect(page.locator('#gate')).toBeHidden();
  await expect(page.locator('#view')).toContainText('No hosts yet');
}

test('FR_SETUP_03 U7_1 U7_2 U7_3 U7_8 an empty hub on a home network over HTTP, by keyboard only', async ({ page }) => {
  const origin = `http://${lan}:4175`;
  const { code } = await fresh(`${lan}:4175`);
  const csp = await guard(page);
  const seen = errors(page);
  await page.goto(origin);
  await expect(page.getByLabel('Setup code')).toBeFocused();
  await page.keyboard.type('WRONG-WRONG');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('alert')).toContainText('For a new one, restart the hub.');
  await page.getByLabel('Setup code').fill('');
  await page.keyboard.type(`  ${code.toLowerCase().replaceAll('-', ' ')} `);
  await page.keyboard.press('Enter');
  await expect(heading(page, 'Store your recovery key')).toBeFocused();
  await expect(page.locator('#gate')).toContainText('docker compose exec hub /hw master-key show');
  await page.goBack();
  await expect(heading(page, 'Set up hostwatch')).toBeVisible();
  await page.goForward();
  await expect(heading(page, 'Store your recovery key')).toBeVisible();
  await page.reload();
  await expect(page.getByLabel('Setup code')).toBeFocused();
  await page.keyboard.type(code);
  await page.keyboard.press('Enter');
  await expect(heading(page, 'Store your recovery key')).toBeFocused();
  for (const i of [0, 1]) {
    await page.keyboard.press('Tab');
    await expect(page.locator('#gate').getByRole('button', { name: 'master-key show' }).nth(i)).toBeFocused();
  }
  await page.keyboard.press('Tab');
  await page.keyboard.press('Space');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('Email')).toBeFocused();
  await page.keyboard.type(email);
  await page.keyboard.press('Tab');
  await page.keyboard.type('Ada Lovelace');
  await page.keyboard.press('Tab');
  await page.keyboard.type(password);
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Show' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(page.getByLabel('Public URL of this hub')).toHaveValue(origin);
  await expect(page.locator('.gate-http')).toBeHidden();
  await page.keyboard.press('Tab');
  await expect(page.getByLabel('Time zone')).toHaveText('Asia/Jakarta');
  await expect(page.getByLabel('Time zone')).toBeFocused();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await overview(page);
  await expect(page.locator('#gate')).toBeHidden();
  await expect(page.locator('#sysbar')).toBeEmpty();
  expect(await stored(page)).not.toContain(password);
  expect(seen.filter((line) => !line.includes('Failed to load resource'))).toEqual([]);
  await csp();
});

test('FR_SETUP_04 U7_7 two people set up at once and the loser is sent to sign in', async ({ page, browser }) => {
  const origin = `http://${lan}:4175`;
  const { code } = await fresh(`${lan}:4175`);
  const other = await (await browser.newContext()).newPage();
  for (const each of [page, other]) {
    await each.goto(origin);
    await toAdmin(each, code);
  }
  await createAdmin(page);
  await overview(page);
  await createAdmin(other);
  await expect(other.getByRole('status')).toHaveText('This hub is already set up. Sign in.');
  await signIn(other);
  await overview(other);
  await other.context().close();
});

test('FR_AUTH_01 FR_AUTH_02 FR_AUTH_04 U7_5 sign in, lose the session mid-work, return to the same page, get locked', async ({ page, browser }) => {
  const origin = `http://${lan}:4175`;
  const { code } = await fresh(`${lan}:4175`);
  await page.goto(origin);
  await toAdmin(page, code);
  await createAdmin(page);
  await overview(page);
  await page.goto(`${origin}/#/settings`);
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(heading(page, 'Sign in')).toBeVisible();
  await expect(page.getByRole('status')).toHaveCount(0);
  await signIn(page, 'not the password');
  await expect(page.getByRole('alert')).toHaveText('Email or password is wrong.');
  await expect(page.locator('#sb-live')).toHaveAttribute('data-tip', 'Loading');
  const tab = await page.context().newPage();
  await tab.goto(origin);
  await signIn(tab);
  await overview(tab);
  await tab.close();
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(page.locator('#gate')).toBeHidden();
  await expect(page.locator('#view')).toContainText('Signed in as admin@example.com');
  await expect(page.locator('#sb-live')).toHaveAttribute('data-tip', 'Live');
  expect(page.url()).toBe(`${origin}/#/settings`);

  const other = await (await browser.newContext()).newPage();
  await other.goto(origin);
  await signIn(other);
  await overview(other);
  const { csrf_token } = await (await other.request.get(`${origin}/api/v1/me`)).json();
  expect((await other.request.delete(`${origin}/api/v1/me/sessions`, { headers: { Origin: origin, 'X-CSRF-Token': csrf_token } })).ok()).toBe(true);
  await expect(page.getByRole('status').filter({ hasText: 'Your session ended' })).toBeVisible({ timeout: 40_000 });
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.keyboard.press('Enter');
  await expect(page.locator('#view')).toContainText('Appearance');
  expect(page.url()).toBe(`${origin}/#/settings`);
  await other.context().close();

  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  for (let i = 0; i < 6; i++) {
    await signIn(page, 'not the password');
    await expect(page.getByRole('alert')).not.toBeEmpty();
    if ((await page.getByRole('button', { name: 'Sign in' }).isDisabled())) break;
  }
  await expect(page.getByRole('alert')).toContainText('Too many attempts.');
  await expect(page.locator('.gate-wait')).toHaveText(/^Try again in (\d+ min )?\d+ s\.$/);
});

test('FR_SETUP_03 U7_1 behind an HTTPS proxy the key is shown, copied and saved, never stored', async ({ browser, browserName }) => {
  const front = 'https://127.0.0.1:4443';
  const cert = mkdtempSync(path.join(tmpdir(), 'hw-cert-'));
  execFileSync('openssl', ['req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:prime256v1', '-nodes', '-days', '1', '-subj', '/CN=127.0.0.1', '-addext', 'subjectAltName=IP:127.0.0.1', '-keyout', path.join(cert, 'key'), '-out', path.join(cert, 'crt')], { stdio: 'ignore' });
  const { code, dir } = await fresh('127.0.0.1:4176', ['--trusted-proxies', '127.0.0.1/32']);
  const proxy = https.createServer({ key: readFileSync(path.join(cert, 'key')), cert: readFileSync(path.join(cert, 'crt')) }, (request, response) => {
    const upstream = http.request({ host: '127.0.0.1', port: 4176, path: request.url, method: request.method, headers: { ...request.headers, 'x-forwarded-proto': 'https' } }, (answer) => {
      response.writeHead(answer.statusCode!, answer.headers);
      answer.pipe(response);
    });
    upstream.on('error', () => response.destroy());
    response.on('close', () => upstream.destroy());
    request.pipe(upstream);
  });
  await new Promise<void>((resolve) => proxy.listen(4443, '127.0.0.1', resolve));
  const context = await browser.newContext({ ignoreHTTPSErrors: true, acceptDownloads: true, permissions: browserName === 'chromium' ? ['clipboard-read', 'clipboard-write'] : [] });
  try {
    const page = await context.newPage();
    const csp = await guard(page);
    await page.goto(front);
    await page.getByLabel('Setup code').fill(code);
    await page.keyboard.press('Enter');
    await expect(heading(page, 'Save your recovery key')).toBeVisible();
    const key = (await page.locator('.gate-key').innerText()).trim();
    expect(execFileSync(path.join(dir, 'hw'), ['master-key', 'show', '--config-dir', path.join(dir, 'config')]).toString()).toContain(key);
    if (browserName === 'chromium') {
      await page.getByRole('button', { name: 'Copy key' }).click();
      await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible();
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(key);
    }
    const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'Download' }).click()]);
    expect(readFileSync(await download.path(), 'utf8')).toBe(`${key}\n`);
    await page.reload();
    await toAdmin(page, code);
    await expect(page.getByLabel('Public URL of this hub')).toHaveValue(front);
    await createAdmin(page);
    await overview(page);
    expect(await stored(page)).not.toContain(key);
    expect(await page.content()).not.toContain(key);
    await expect(page.locator('#sysbar')).toBeEmpty();
    expect((await context.cookies())[0].name).toBe('__Host-hw_session');
    await csp();
  } finally {
    await context.close();
    proxy.closeAllConnections();
    proxy.close();
    rmSync(cert, { recursive: true, force: true });
  }
});

test('FR_SETUP_03 FR_SETUP_07 U7_4 an https public URL filled in over LAN HTTP says where to go', async ({ page }) => {
  const { code } = await fresh(`${lan}:4175`);
  await page.goto(`http://${lan}:4175`);
  await toAdmin(page, code);
  await page.getByLabel('Public URL of this hub').fill('http://hub.example.test');
  await expect(page.locator('.gate-http')).toContainText('This address uses http://.');
  await createAdmin(page, 'https://hub.example.test');
  await expect(heading(page, 'Admin account created')).toBeFocused();
  await expect(page.getByRole('link', { name: 'Open hostwatch' })).toHaveAttribute('href', 'https://hub.example.test');
  await page.context().clearCookies();
  await page.reload();
  await signIn(page);
  await expect(page.getByRole('alert')).toContainText('hw public-url set');
});

test('FR_AUTH_01 FR_HUB_03 U7_5 Q_2 Q_3 a mistyped public URL explains itself on sign out, and a silent hub says so', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const origin = `http://${lan}:4175`;
  const { code } = await fresh(`${lan}:4175`);
  await page.goto(origin);
  await toAdmin(page, code);
  await createAdmin(page, 'http://hub.exmaple.test');
  await expect(heading(page, 'Admin account created')).toBeVisible();
  await page.goto(`${origin}/#/settings`);
  await page.reload();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.locator('.toast')).toContainText('hw public-url set');
  await expect(page.locator('.toast')).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);

  await page.context().clearCookies();
  await page.route('**/api/v1/setup/status', (route) => route.fulfill({ status: 500, body: '' }));
  await page.reload();
  await expect(page.getByText('Waiting for the hub…')).toBeVisible();
  await page.unroute('**/api/v1/setup/status');
  await expect(heading(page, 'Sign in')).toBeVisible({ timeout: 10_000 });
});

test('FR_HUB_03 FR_HUB_04 FR_ALERT_13 U7_6 banners from a real hub push the page down at 390 px, for an admin and a viewer', async ({ page }) => {
  const origin = 'http://127.0.0.1:4177';
  const first = await fresh('127.0.0.1:4177');
  await page.goto(origin);
  await toAdmin(page, first.code);
  await expect(page.locator('.gate-loopback')).toContainText('Other machines cannot reach this address');
  await createAdmin(page);
  await overview(page);
  const { csrf_token } = await (await page.request.get(`${origin}/api/v1/me`)).json();
  expect((await page.request.patch(`${origin}/api/v1/hub/settings`, { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: { heartbeat_url: 'https://hc.example.test/ping' } })).status()).toBe(200);
  await first.stop();
  rmSync(path.join(first.dir, 'config', 'master.key'));
  const db = new DatabaseSync(path.join(first.dir, 'data', 'hostwatch.db'));
  db.exec("UPDATE hub_settings SET public_url = 'http://hub.example.net', restored_at = unixepoch(), created_at = unixepoch() - 200000");
  db.close();
  hubs.push(await startHub(first.dir, '127.0.0.1:4177'));

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(origin);
  const banners = page.locator('#sysbar .sys');
  await expect(banners).toHaveText([/Saved secrets cannot be read.*Heartbeat URL/, /plain HTTP/, /Backups are stale/, /Restored from a backup/, /Offline alerts are paused/]);
  const [bar, view] = await Promise.all([page.locator('#sysbar').boundingBox(), page.locator('#view').boundingBox()]);
  expect(bar!.y + bar!.height).toBeLessThanOrEqual(view!.y);
  expect(view!.height).toBeGreaterThan(300);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);

  const users = new DatabaseSync(path.join(first.dir, 'data', 'hostwatch.db'));
  users.exec('PRAGMA busy_timeout = 5000');
  users.exec("UPDATE users SET role = 'viewer' WHERE 0; INSERT INTO users (id, email, display_name, role, password_hash, created_via) SELECT substr(id, 1, 29) || iif(substr(id, 30) = 'A', 'B', 'A'), 'viewer@example.com', 'Vic', 'viewer', password_hash, 'cli' FROM users");
  users.close();
  await page.context().clearCookies();
  await page.goto(origin);
  await page.getByLabel('Email').fill('viewer@example.com');
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(banners).toHaveText([/Offline alerts are paused/]);
});

for (const [size, viewport] of [['390 px', { width: 390, height: 844 }], ['200% zoom', { width: 720, height: 450 }]] as const) {
  test(`FR_UI_09 U7_8 the public pages fit at ${size}`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const { code } = await fresh(`${lan}:4175`);
    const fits = async (title: string) => {
      await expect(heading(page, title)).toBeVisible();
      expect(await page.locator('#gate').evaluate((gate) => [gate.scrollWidth - gate.clientWidth, document.documentElement.scrollWidth - innerWidth])).toEqual([0, 0]);
      const button = page.locator('#gate [type=submit]:visible, #gate a:visible').last();
      await expect(async () => {
        await button.scrollIntoViewIfNeeded();
        await expect(button).toBeInViewport({ timeout: 300 });
      }).toPass();
    };
    await page.goto(`http://${lan}:4175`);
    await fits('Set up hostwatch');
    await page.getByLabel('Setup code').fill(code);
    await page.keyboard.press('Enter');
    await fits('Store your recovery key');
    await page.getByRole('checkbox').check();
    await page.getByRole('button', { name: 'Continue' }).click();
    await fits('Create the first admin');
    await createAdmin(page);
    await overview(page);
    await page.context().clearCookies();
    await page.reload();
    await fits('Sign in');
    await page.goto(`http://${lan}:4175/invite`);
    await fits('This link does not work');
    await page.goto(`http://${lan}:4175/nowhere`);
    await fits('Page not found');
  });
}

test('FR_USER_02 an invited person joins in the browser and the token stays out of the address', async ({ page, browser }) => {
  const origin = `http://${lan}:4175`;
  const { code } = await fresh(`${lan}:4175`);
  const headers = { Origin: origin };
  const setup = await page.request.post(`${origin}/api/v1/setup/bootstrap`, {
    headers,
    data: { setup_code: code, recovery_key_saved: true, email, display_name: 'Ada Lovelace', password, public_url: origin, timezone: 'UTC' },
  });
  const { csrf_token } = await setup.json();
  const made = await page.request.post(`${origin}/api/v1/invites`, { headers: { ...headers, 'X-CSRF-Token': csrf_token }, data: { role: 'viewer' } });
  const { url, secret } = await made.json();
  expect(url).toBe(`${origin}/invite#token=${secret}`);

  const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const guest = await context.newPage();
  const csp = await guard(guest);
  const seen = errors(guest);
  const sent: string[] = [];
  guest.on('request', (request) => sent.push(request.url() + JSON.stringify(request.headers())));
  await guest.goto(url);
  await expect(heading(guest, 'You are invited to hostwatch')).toBeVisible();
  await expect(guest.getByLabel('Display name')).toBeFocused();
  expect(guest.url()).toBe(`${origin}/invite`);
  expect(sent.join('\n')).not.toContain(secret);
  expect(await guest.locator('#gate').evaluate((gate) => [gate.scrollWidth - gate.clientWidth, document.documentElement.scrollWidth - innerWidth])).toEqual([0, 0]);
  await guest.getByLabel('Display name').fill('Grace');
  await guest.getByLabel('Email').fill('grace@example.com');
  await guest.getByLabel('Password', { exact: true }).fill('short');
  await guest.getByRole('button', { name: 'Create account' }).click();
  await expect(guest.locator('#g-password-err')).toHaveText('Must be 12 to 128 characters.');
  await expect(guest.getByLabel('Password', { exact: true })).toHaveAttribute('aria-describedby', 'g-password-err');
  await expect(guest.getByText('12 to 128 characters.', { exact: true })).toBeHidden({ timeout: 1000 });
  await guest.getByLabel('Password', { exact: true }).fill('s');
  await expect(guest.getByText('12 to 128 characters.', { exact: true })).toBeVisible();
  await guest.getByLabel('Password', { exact: true }).fill(password);
  await guest.getByRole('button', { name: 'Create account' }).click();
  await overview(guest);
  await expect(guest).toHaveURL(new RegExp(`^${origin}/(#/overview)?$`));
  await expect(guest.getByRole('button', { name: 'Add host' })).toHaveCount(0);
  expect(await stored(guest)).not.toContain(secret);
  expect(await stored(guest)).not.toContain(password);
  await guest.goBack();
  expect(guest.url()).not.toContain(secret);

  await guest.goto(url);
  await expect(heading(guest, 'This link does not work')).toBeVisible();
  expect(guest.url()).toBe(`${origin}/invite`);
  const again = await page.request.post(`${origin}/api/v1/invites`, { headers: { ...headers, 'X-CSRF-Token': csrf_token }, data: { role: 'admin', email: 'lin@example.com' } });
  await guest.goto((await again.json()).url);
  await expect(guest.getByText('lin@example.com')).toBeVisible();
  expect(guest.url()).toBe(`${origin}/invite`);
  expect(seen.filter((line) => !line.includes('Failed to load resource'))).toEqual([]);
  await csp();
  await context.close();
});
