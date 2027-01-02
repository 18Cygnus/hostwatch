import { devices, expect, test, type BrowserContext, type Page } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, errors, startHub, withinTheLimit, counted } from './app';

const address = '127.0.0.1:4176';
const origin = `http://${address}`;
const ada = { email: 'ada@example.com', password: 'correct horse battery' };
const bob = { email: 'bob@example.com', password: 'correct horse battery' };
const post = { headers: { Origin: origin } };

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let csrf = '';

test.describe.configure({ mode: 'serial' });
test.use({ baseURL: origin });

test.beforeAll(async ({ playwright }) => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-tabs-'));
  buildHub(dir);
  hub = await startHub(dir, address);
  const api = await playwright.request.newContext({ baseURL: origin });
  const setup = await api.post('/api/v1/setup/bootstrap', { ...post, data: { setup_code: hub.code, recovery_key_saved: true, email: ada.email, display_name: 'Ada', password: ada.password, public_url: origin, timezone: 'Asia/Tokyo' } });
  expect(setup.status()).toBeLessThan(300);
  const token = (await setup.json()).csrf_token;
  const invite = await (await api.post('/api/v1/invites', { headers: { Origin: origin, 'X-CSRF-Token': token }, data: { role: 'viewer' } })).json();
  expect((await api.post('/api/v1/invites/accept', { ...post, data: { token: invite.secret, email: bob.email, display_name: 'Bob', password: bob.password } })).status()).toBeLessThan(300);
  await api.dispose();
});

test.afterAll(async () => {
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

test.beforeEach(async ({ context }) => {
  counted(context);
  await withinTheLimit();
});

async function signIn(context: BrowserContext, who = ada) {
  const answer = await context.request.post('/api/v1/auth/login', { ...post, data: who });
  expect(answer.status()).toBe(200);
  csrf = (await answer.json()).csrf_token;
}

const rename = async (context: BrowserContext, name: string) =>
  expect((await context.request.patch('/api/v1/me', { headers: { Origin: origin, 'X-CSRF-Token': csrf }, data: { display_name: name } })).status()).toBe(200);

const says = (page: Page) => page.evaluate('typeof STORE === "undefined" ? "reloading" : [STORE.state.connection, STORE.state.me?.user.display_name ?? STORE.state.phase].join(" ")').catch(() => 'reloading');

const all = async (pages: Page[], what: string, timeout = 15_000) => {
  for (const page of pages) await expect.poll(() => says(page), { timeout }).toBe(what);
};

async function open(context: BrowserContext, count: number) {
  const pages: Page[] = [];
  for (let n = 0; n < count; n++) {
    const page = await context.newPage();
    await page.goto('/#/overview', { timeout: 10_000 });
    pages.push(page);
  }
  return pages;
}

test('ARY126 ARY127 FR_HUB_07 fifteen tabs over plain HTTP all stay live, also without the first one', async ({ context }) => {
  test.setTimeout(120_000);
  await signIn(context);
  const pages = await open(context, 15);
  const seen = pages.map(errors);
  await all(pages, 'live Ada');
  await rename(context, 'Ada Two');
  await all(pages, 'live Ada Two', 2_000);
  await pages.shift()!.close();
  await rename(context, 'Ada Three');
  await all(pages, 'live Ada Three', 2_000);
  await withinTheLimit();
  await pages[3].reload({ timeout: 10_000 });
  await all(pages, 'live Ada Three');
  expect(seen.flat()).toEqual([]);
});

test('ARY126 FR_UI_03 a hub that stops answering, and one that restarts, are never shown as live', async ({ context }) => {
  test.setTimeout(240_000);
  await signIn(context);
  const pages = await open(context, 4);
  await all(pages, 'live Ada Three');
  process.kill(hub!.pid, 'SIGSTOP');
  try {
    for (const page of pages) await expect.poll(() => page.evaluate('STORE.state.connection'), { timeout: 40_000 }).not.toBe('live');
  } finally {
    process.kill(hub!.pid, 'SIGCONT');
  }
  await all(pages, 'live Ada Three', 60_000);
  await hub!.stop();
  for (const page of pages) await expect.poll(() => page.evaluate('STORE.state.connection'), { timeout: 20_000 }).toBe('offline');
  hub = await startHub(dir, address);
  await all(pages, 'live Ada Three', 60_000);
  await signIn(context);
  await rename(context, 'Ada Four');
  await all(pages, 'live Ada Four', 2_000);
});

test('ARY126 FR_AUTH_02 signing out in one tab signs out all, and a second account takes them all over', async ({ context }) => {
  test.setTimeout(120_000);
  await signIn(context);
  const pages = await open(context, 5);
  await all(pages, 'live Ada Four');
  await pages[2].evaluate('STORE.logout()');
  for (const page of pages) await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible({ timeout: 15_000 });
  await signIn(context);
  for (const page of pages) await page.reload();
  await all(pages, 'live Ada Four');
  await signIn(context, bob);
  await rename(context, 'Bob Two');
  await all(pages, 'live Bob Two', 30_000);
});

test('ARY126 an iPhone shares one stream between its tabs', async ({ browser, browserName }) => {
  test.skip(browserName !== 'webkit', 'iPhone runs on WebKit');
  const context = await browser.newContext({ ...devices['iPhone 13'], baseURL: origin });
  await signIn(context);
  await rename(context, 'Ada Four');
  const pages = await open(context, 12);
  await all(pages, 'live Ada Four');
  await rename(context, 'Ada Phone');
  await all(pages, 'live Ada Phone', 5_000);
  await context.close();
});
