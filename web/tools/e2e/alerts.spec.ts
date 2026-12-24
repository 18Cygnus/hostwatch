import { expect, test, type Page } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { networkInterfaces, tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, errors, guard, startHub } from './app';

const address = '127.0.0.1:4176';
const origin = `http://${address}`;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;

test.use({ baseURL: origin });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-alerts-'));
  buildHub(dir);
  hub = await startHub(dir, address);
});

test.afterAll(async () => {
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

const view = (page: Page) => page.locator('#view');
const refill = (page: Page) => page.waitForTimeout(3000);
test('FR_ALERT_11 FR_NOTIF_03 FR_UI_01 U6a_1 ntfy from nothing to a delivered test, then a rule and the delete warning, seen in two tabs', async ({ page, context }) => {
  test.setTimeout(180_000);
  const seen = errors(page);
  const csp = await guard(page);
  const lan = Object.values(networkInterfaces()).flat().find((a) => a?.family === 'IPv4' && !a.internal && /^(10|192\.168|172\.(1[6-9]|2\d|3[01]))\./.test(a.address))!.address;
  const received: { url: string; title: string; priority: string }[] = [];
  const ntfy = createServer((request, response) => {
    received.push({ url: request.url!, title: String(request.headers.title), priority: String(request.headers.priority) });
    request.resume().on('end', () => response.end('{}'));
  });
  await new Promise<void>((resolve) => ntfy.listen(4175, lan, resolve));
  try {
    const setup = await page.request.post('/api/v1/setup/bootstrap', {
      headers: { Origin: origin },
      data: { setup_code: hub!.code, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Jakarta' },
    });
    expect(setup.status()).toBeLessThan(300);
    expect((await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: admin })).status()).toBe(200);
    const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
    expect((await page.request.patch('/api/v1/hub/settings', { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: { allow_private_targets: true } })).status()).toBe(200);

    await page.goto('/#/overview');
    await page.locator('#view [data-act=newchan]').click();
    await expect(page.locator('#ch-base_url')).toHaveValue('https://ntfy.sh');
    await page.locator('#ch-cancel').click();
    await page.goto('/#/alerts');
    const offline = page.locator('.arow', { hasText: 'Host offline' });
    await expect(offline).toContainText('No channel');
    await expect(page.locator('.apre')).toContainText('RAM running out');
    await expect(page.locator('.arow', { hasText: 'RAM running out' })).toHaveCount(0);
    await expect(view(page)).not.toContainText(/Mute|Quiet hours|Maintenance|Heartbeat|backtest|YAML|Too hot|log line/i);
    const other = await context.newPage();
    await other.goto('/#/alerts');
    await expect(other.locator('.arow', { hasText: 'Host offline' })).toContainText('No channel');

    await page.locator('[data-act=atab][data-arg=channels]').click();
    await page.locator('#view [data-act=newchan]').click();
    await page.locator('#ch-base_url').fill(`http://${lan}:4175`);
    await page.locator('#ch-save').click();
    const topic = (await page.locator('#ch-topic-shown').innerText()).trim();
    expect(topic).toMatch(/^[A-Za-z0-9_-]{16}$/);
    await page.locator('#ch-test').click();
    await expect(page.locator('#ch-result')).toContainText('Delivered');
    expect(received).toEqual([{ url: `/${topic}`, title: expect.stringContaining('hostwatch test: Phone'), priority: '5' }]);
    await page.locator('#ch-done').click();
    await expect(page.locator('#modal-scrim')).toBeHidden();
    await expect(view(page)).toContainText('Delivered');
    await expect(page.locator('body')).not.toContainText(topic);
    await expect(other.locator('.arow', { hasText: 'Host offline' })).not.toContainText('No channel');
    await page.locator('[data-act=chedit]').click();
    await expect(page.locator('#ch-topic')).toHaveValue('');
    await page.locator('#ch-cancel').click();

    await refill(page);
    await page.locator('[data-act=atab][data-arg=rules]').click();
    await page.locator('[data-act=apreset]').click();
    await expect(page.locator('.udet h2')).toHaveText('RAM running out');
    await expect(other.locator('.arow', { hasText: 'RAM running out' })).toContainText('Never');
    await refill(page);
    await page.locator('[data-act=newrule]').click();
    await page.locator('#re-name').fill('E2E memory');
    await page.locator('#re-metric .msel-btn').click();
    await page.locator('.msel-opt[data-v=mem_available]').click();
    await page.locator('#re-th').fill('10');
    await page.locator('#re-cl').fill('15');
    await page.locator('#re-save').click();
    await expect(page.locator('.udet h2')).toHaveText('E2E memory');
    await expect(page.locator('#asent')).toContainText('available memory');
    await expect(page.locator('#aguard')).toContainText(/No host in this scope|Nothing in scope|Fires right now/);
    await expect(other.locator('.arow', { hasText: 'E2E memory' })).toBeVisible();
    await page.locator('#chip-threshold').fill('12');
    await page.locator('#chip-threshold').press('Enter');
    await expect(other.locator('.arow', { hasText: 'E2E memory' })).toContainText('is under 12 %');
    await page.locator('.arow', { hasText: 'E2E memory' }).locator('.a-sw').click();
    await expect(other.locator('.arow', { hasText: 'E2E memory' }).locator('.a-last')).toHaveText('Off');
    await refill(page);
    await page.locator('[data-act=aedit]').click();
    await page.locator('#re-delete').click();
    await page.locator('#re-delete-yes').click();
    await expect(other.locator('.arow', { hasText: 'E2E memory' })).toHaveCount(0);

    await refill(page);
    await page.locator('[data-act=atab][data-arg=channels]').click();
    await page.locator('[data-act=chedit]').click();
    await page.locator('#ch-delete').click();
    await expect(page.locator('#modal-scrim .m-err')).toContainText('Host offline (Wake me up)');
    await page.locator('#ch-delete-yes').click();
    await expect(view(page)).toContainText('No channel yet');
    await page.locator('[data-act=atab][data-arg=rules]').click();
    await expect(offline).toContainText('No channel');
    await expect(view(page)).not.toContainText(/NaN|null|undefined/);
    await other.close();
  } finally {
    ntfy.close();
  }
  expect(seen).toEqual([]);
  await csp();
});
