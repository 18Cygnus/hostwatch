import { expect, test, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import { networkInterfaces, tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, counted, errors, guard, startHub, withinTheLimit } from './app';

const address = '127.0.0.1:4193';
const origin = `http://${address}`;
const lan = Object.values(networkInterfaces()).flat().find((a) => a?.family === 'IPv4' && !a.internal && /^(10|192\.168|172\.(1[6-9]|2\d|3[01]))\./.test(a.address))!.address;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let agent: ChildProcess | undefined;
let service: Server | undefined;
let beats = 0;
const sent: string[] = [];
let api: (method: string, url: string, data?: object) => Promise<any>;
let incident = '';

test.describe.configure({ mode: 'serial' });
test.use({ baseURL: origin });
test.beforeEach(async ({ context }) => {
  counted(context);
  await withinTheLimit();
});

const signIn = async (page: Page) => expect((await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: admin })).status()).toBe(200);
const shot = async (page: Page, name: string) => {
  if (process.env.SHOTS) await page.screenshot({ path: path.join(process.env.SHOTS, `${name}.png`) });
};
const spilled = (page: Page) => page.evaluate(() => [...document.querySelectorAll('body, #view, #view .story, #view .ilist, #view .actbar, #view .a-page, #view .a-mrow, #view .astat, #view .mutes, .modal')].filter((e) => e.getClientRects().length && !e.matches('.astat') && e.scrollWidth > e.clientWidth + 1).map((e) => `${e.tagName}.${e.className} ${e.scrollWidth}>${e.clientWidth}`));
const boxes = (page: Page, selectors: string[]) => page.evaluate((list) => list.map((selector) => {
  const box = document.querySelector(selector)!.getBoundingClientRect();
  return [box.x, box.y, box.width, box.height].map(Math.round);
}), selectors);
const inside = async (page: Page, selector: string) => {
  const [[x, y, wide, high]] = await boxes(page, [selector]);
  const { width, height } = page.viewportSize()!;
  expect(wide, selector).toBeGreaterThan(0);
  expect(x, selector).toBeGreaterThanOrEqual(0);
  expect(x + wide, selector).toBeLessThanOrEqual(width);
  expect(y, selector).toBeGreaterThanOrEqual(0);
  expect(y + high, selector).toBeLessThanOrEqual(height);
};

test.beforeAll(async ({ browser }) => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-mute-'));
  buildHub(dir);
  hub = await startHub(dir, address);
  service = createServer((request, response) => {
    if (request.url === '/hook') {
      let body = '';
      request.on('data', (chunk) => (body += chunk));
      request.on('end', () => sent.push(body));
    } else beats++;
    response.end('ok');
  }).listen(4194, lan);
  const page = await (await browser.newContext({ baseURL: origin })).newPage();
  const setup = await page.request.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: hub.code, recovery_key_saved: true, email: admin.email, display_name: 'Ada Lovelace', password: admin.password, public_url: origin, timezone: 'Asia/Jakarta' },
  });
  expect(setup.status()).toBeLessThan(300);
  await signIn(page);
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  api = async (method, url, data) => {
    for (;;) {
      const answer = await page.request.fetch(`/api/v1${url}`, { method, headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data });
      if (answer.status() !== 429) {
        expect(answer.status(), `${method} ${url}`).toBeLessThan(300);
        return answer.status() === 204 ? null : answer.json();
      }
      await page.waitForTimeout(Number(answer.headers()['retry-after'] ?? 1) * 1000);
    }
  };
  await api('PATCH', '/hub/settings', { allow_private_targets: true });
  const rules = (await api('GET', '/alert-rules')).items as { id: string; kind: string; params: { metric?: string } }[];
  const memory = rules.find((r) => r.kind === 'metric_threshold' && r.params.metric === 'mem_available')!;
  await api('PATCH', `/alert-rules/${memory.id}`, { enabled: true, for_seconds: 0, params: { threshold: 99, clear_threshold: 99 } });
  const token = (await api('POST', '/enrollment-tokens', {})).secret;
  agent = spawn(path.join(dir, 'hw'), ['agent', 'run', '--allow-insecure-http', '--hub', origin, '--name', 'web-1', '--interval', '10', '--creds-file', path.join(dir, 'agent.json')], { env: { ...process.env, HW_TOKEN: token } });
  await expect.poll(async () => (await api('GET', '/incidents')).items.length, { timeout: 90_000 }).toBe(1);
  incident = (await api('GET', '/incidents')).items[0].id;
});

test.afterAll(async () => {
  agent?.kill();
  service?.close();
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

test('FR_ALERT_08 U6b_1 a shorter mute replaces a longer one at the hub, which stays silent until the unmute', async ({ page }) => {
  test.setTimeout(240_000);
  await signIn(page);
  await api('PATCH', '/hub/settings', { group_wait_seconds: 0, group_interval_seconds: 0, quiet_enabled: false });
  await api('POST', '/channels', { name: 'Hook', type: 'webhook', default_urgencies: ['wake', 'today'], config: { url: `http://${lan}:4194/hook`, format: 'json' } });
  for (const window of (await api('GET', '/maintenance-windows')).items) await api('DELETE', `/maintenance-windows/${window.id}`);
  for (const silence of (await api('GET', '/silences')).items) await api('DELETE', `/silences/${silence.id}`);
  const open = (await api('GET', '/incidents')).items[0];
  await api('POST', '/silences', { incident_id: open.id, preset: 'tomorrow_0800' });
  await page.goto(`/#/incidents/${open.id}`);
  await expect(page.locator('.actbar .held')).toContainText(/Muted until \w{3} 08:00/);
  await page.locator('.actbar .amute-wrap > .btn').click();
  await expect(page.locator('.amenu-was')).toContainText(/Muted by Ada Lovelace until \w{3} 08:00\. A new time replaces it\./);
  await shot(page, '1440-replace');
  const before = sent.length;
  await page.locator(`.amenu [data-arg="incident ${open.id} 1h"]`).click();
  await expect.poll(async () => (await api('GET', '/silences')).items.map((s: { ends_at: string }) => Math.abs(Date.parse(s.ends_at) - Date.now() - 3_600_000) < 60_000)).toEqual([true]);
  await expect(page.locator('.actbar .held')).not.toContainText('08:00 WIB');
  const until = Date.parse((await api('GET', `/incidents/${open.id}`)).incident.muted_until);
  expect(Math.abs(until - Date.now() - 3_600_000)).toBeLessThan(60_000);
  await page.waitForTimeout(20_000);
  expect(sent.slice(before)).toEqual([]);
  await page.locator('.actbar .amute-wrap > .btn').click();
  await page.locator('.amenu [data-act=aunmute]').click();
  await expect.poll(() => sent.length - before, { timeout: 120_000 }).toBe(1);
  expect(sent.at(-1)).toContain(open.id);
});

test('FR_ALERT_08 FR_UI_08 U6b_1 at 390 px an incident is muted in two taps, the buttons keep their places, and Unmute says it can take a while', async ({ browser }) => {
  test.setTimeout(120_000);
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, baseURL: origin });
  counted(context);
  const page = await context.newPage();
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto(`/#/incidents/${incident}`);
  const mute = '.actbar .amute-wrap > .btn';
  const resolve = '.actbar [data-arg=resolved]';
  await expect(page.locator(mute)).toHaveText('Mute');
  await expect(page.locator('.actbar [data-arg=ack]')).toHaveClass(/pri-btn/);
  const before = await boxes(page, [mute, resolve]);
  await shot(page, '390-incident');
  await page.locator(mute).tap();
  await expect(page.locator('.actbar .amenu')).toBeVisible();
  await inside(page, '.actbar .amenu');
  await shot(page, '390-menu');
  await page.locator('.amenu [role=menuitem]').first().tap();
  await expect(page.locator('.actbar .held')).toContainText(/Muted until (\w{3} )?\d\d:\d\d WIB by Ada Lovelace\. Your phone rings again then if it is still broken\./);
  await expect(page.locator(mute)).toHaveText('Muted');
  expect(await boxes(page, [mute, resolve])).toEqual(before);
  await expect(page.locator('#mnav')).toBeVisible();
  await shot(page, '390-muted');
  await page.locator('.actbar [data-arg=ack]').tap();
  await expect(page.locator('.actbar [data-arg=ack]')).toHaveCount(0);
  expect(await boxes(page, [mute, resolve])).toEqual(before);
  await expect(page.locator('.actbar [data-arg=resolved]')).not.toHaveAttribute('aria-disabled', 'true');
  await shot(page, '390-acked');
  expect(await spilled(page)).toEqual([]);
  await page.locator(mute).tap();
  await expect(page.locator('.amenu')).toContainText(/Until (Mon|Tue|Wed|Thu|Fri|Sat|Sun) 08:00/);
  await page.locator('.amenu [data-act=aunmute]').tap();
  await expect(page.locator('#toasts')).toContainText('Unmuted. It is acknowledged, so no message is sent.');
  await expect(page.locator(mute)).toHaveText('Mute');
  await expect(page.locator('.actbar .held')).toContainText(/The mute ended.*The problem is still there\./, { timeout: 30_000 });
  expect(await boxes(page, [mute, resolve])).toEqual(before);
  await shot(page, '390-ended');
  await page.locator('#toasts').evaluate((box) => box.querySelectorAll('.toast').forEach((toast) => (toast as HTMLElement & { hwClose(): void }).hwClose()));
  await expect(page.locator('#toasts .toast')).toHaveCount(0);
  await page.locator(mute).tap();
  await page.locator('.amenu [role=menuitem]').last().tap();
  await expect(page.locator('.actbar .held')).toContainText(/Muted until (Mon|Tue|Wed|Thu|Fri|Sat|Sun) 08:00 WIB/);
  await page.locator('#top [data-act=mincback]').tap();
  await page.locator('.ilist .tabs [data-arg=ack]').tap();
  await expect(page.locator('.inbox .inc .inc-mute')).toBeVisible();
  await expect(page.locator('.inbox .inc .inc-mute')).toContainText(/Muted until \w{3} 08:00/);
  await expect(page.locator('.ilist .mutes')).toBeVisible();
  await expect(page.locator('.ilist .mutes')).toContainText(/muted until/);
  expect(await spilled(page)).toEqual([]);
  await shot(page, '390-inbox');
  expect(seen).toEqual([]);
  await csp();
  await context.close();
});

test('FR_ALERT_08 U6b_2 U6b_7 the Overview keeps its place when something is muted elsewhere, and a host is muted from its page', async ({ page }) => {
  test.setTimeout(90_000);
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  for (const silence of (await api('GET', '/silences')).items) await api('DELETE', `/silences/${silence.id}`);
  await page.goto('/#/overview');
  await expect(page.locator('tr.row')).toContainText('web-1');
  await expect(page.locator('.mutes')).toHaveCount(0);
  const [host] = (await api('GET', '/hosts')).items;
  await api('POST', '/silences', { host_id: host.id, preset: '4h' });
  await expect(page.locator('.mutes button')).toContainText(/web-1 muted until/, { timeout: 20_000 });
  await expect(page.locator('tr.row .hmute')).toBeVisible();
  await shot(page, '1440-overview');
  await page.locator('tr.row').click();
  await expect(page.locator('.dhead .held')).toContainText(/Muted by Ada Lovelace, until/);
  await page.locator('.dhead .amute-wrap > .btn').click();
  await inside(page, '.dhead .amenu');
  await shot(page, '1440-host-menu');
  await page.locator('.dhead .amenu [data-act=aunmute]').click();
  await expect(page.locator('.dhead .held')).toHaveCount(0);
  for (const width of [390, 768]) {
    await page.setViewportSize({ width, height: 844 });
    await page.locator('.dhead .amute-wrap > .btn').click();
    await inside(page, '.dhead .amenu');
    await shot(page, `${width}-host-menu`);
    await page.keyboard.press('Escape');
    await expect(page.locator('.dhead .amenu')).toBeHidden();
  }
  expect(seen).toEqual([]);
  await csp();
});

test('FR_ALERT_09 FR_ALERT_10 FR_HUB_05 U6b_3 U6b_4 U6b_5 maintenance, quiet hours and the heartbeat against a real hub', async ({ page }) => {
  test.setTimeout(120_000);
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/#/alerts');
  await page.locator('[data-act=atab][data-arg=maintenance]').click();
  await expect(page.locator('#top .primary')).toHaveText('New window');
  await page.locator('[data-act=newwin]').click();
  await page.locator('#mw-name').fill('Nightly freeze');
  await page.locator('#mw-kind [data-v=weekly]').click();
  for (const day of ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']) await page.locator(`#mw-days input[value=${day}]`).check();
  await page.locator('#mw-mins').fill('1440');
  await shot(page, '1440-window-form');
  await page.locator('#mw-save').click();
  await expect(page.locator('.a-win')).toContainText(/Nightly freeze.*Every week, without a break.*On now.*with no end/);
  await expect(page.locator('#astat')).toContainText(/1 window on/);
  await page.goto(`/#/incidents/${incident}`);
  await expect(page.locator('.actbar .held')).toContainText('Maintenance “Nightly freeze” holds notifications and never ends.');
  await page.goto('/#/alerts');
  await page.locator('[data-act=winedit]').click();
  await page.locator('#mw-where [data-v=some]').click();
  await page.locator('#mw-groups input').first().check();
  await expect(page.locator('.modal')).toContainText('A group covers its hosts and the checks filed in that group.');
  await shot(page, '1440-window-edit');
  await page.locator('#mw-where [data-v=all]').click();
  await page.locator('#mw-days input[value=mon]').uncheck();
  await page.locator('#mw-mins').fill('30');
  const far = String((Number(new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Jakarta', hour: '2-digit', hourCycle: 'h23' }).format()) + 12) % 24).padStart(2, '0');
  await page.locator('#mw-start').fill(`${far}:00`);
  await page.locator('#mw-save').click();
  await expect(page.locator('.a-win')).toContainText(new RegExp(`Every Tue, Wed, Thu, Fri, Sat, Sun · ${far}:00–${far}:30.*Next${`.*${far}:00 to ${far}:30`.repeat(3)}`));
  await shot(page, '1440-maintenance');

  await page.locator('[data-act=newwin]').click();
  await page.locator('#mw-name').fill('Patching');
  await page.locator('#mw-range').click();
  await page.locator('.cal-day[tabindex="0"]').focus();
  for (let year = new Date().getUTCFullYear(); year < 2087; year++) await page.keyboard.press('Shift+PageDown');
  while (!(await page.locator('[data-day="2087-01-02"]').count())) await page.keyboard.press('PageUp');
  await page.locator('[data-day="2087-01-02"]').click();
  await page.locator('#mw-starts-time').fill('23:30');
  await page.locator('#mw-ends-time').fill('00:30');
  await page.locator('[data-done]').click();
  await page.locator('#mw-save').click();
  await expect(page.locator('.a-win', { hasText: 'Patching' })).toContainText('Once · Thu 2 Jan 2087 23:30 to Fri 3 Jan 2087 00:30');
  const [once] = (await api('GET', '/maintenance-windows')).items.filter((w: any) => w.name === 'Patching');
  expect(once.starts_at).toBe('2087-01-02T16:30:00Z');

  await page.locator('[data-act=atab][data-arg=rules]').click();
  await page.locator('.as-q').click();
  await expect(page.locator('#toasts')).toContainText('From 23:00 to 07:00, Wake me up still rings. Tell me today alerts arrive together in one summary at 08:00.');
  await expect(page.locator('.as-q')).toHaveAttribute('aria-pressed', 'true');
  await page.locator('[data-act=qedit]').click();
  await page.locator('#q-quiet_start').fill('22:00');
  await shot(page, '1440-quiet');
  await page.locator('#q-save').click();
  await expect(page.locator('.as-q')).toContainText('22:00–07:00');
  expect((await api('GET', '/hub/settings')).quiet_start).toBe('22:00');
  await shot(page, '1440-rules');

  await page.locator('[data-act=atab][data-arg=channels]').click();
  await page.locator('[data-act=hbedit]').click();
  await page.locator('#hb-url').fill(`http://${lan}:4194/ping/TESTTESTTEST`);
  await shot(page, '1440-heartbeat-dialog');
  await page.locator('#hb-save').click();
  await expect(page.locator('[data-act=hbtest]')).toBeVisible();
  await page.locator('[data-act=hbtest]').click();
  await expect(page.locator('.a-hb')).toContainText('Delivered');
  expect(beats).toBeGreaterThan(0);
  expect(await page.content()).not.toContain('TESTTESTTEST');
  await shot(page, '1440-channels');
  expect(seen).toEqual([]);
  await csp();
});

test('FR_UI_08 U6b_1 the bar keeps its buttons whole and in place from 390 to 1440 px, with the sidebar open and closed', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);
  const open = (await api('GET', '/incidents')).items[0];
  const buttons = '.actbar .btns > .btn, .actbar .btns > .amute-wrap > .btn';
  const measure = () => page.evaluate((selector) => [...document.querySelectorAll<HTMLElement>(selector)].map((b) => {
    const r = b.getBoundingClientRect();
    return { at: [r.x, r.y, r.width, r.height].map(Math.round), clipped: b.scrollWidth > b.clientWidth + 1 || r.right > innerWidth || r.height > 46 };
  }), buttons);
  for (const [width, side] of [[390, 'open'], [700, 'open'], [700, 'collapsed'], [1280, 'open'], [1280, 'collapsed'], [1440, 'open'], [1440, 'collapsed']] as const) {
    for (const silence of (await api('GET', '/silences')).items) await api('DELETE', `/silences/${silence.id}`);
    await withinTheLimit();
    await page.setViewportSize({ width, height: 844 });
    await page.goto('about:blank');
    await page.goto(`/#/incidents/${open.id}`);
    await expect(page.locator('.actbar [data-act=amenu]')).toHaveText('Mute');
    if (width > 640 && (await page.evaluate(() => document.documentElement.dataset.side === 'collapsed')) !== (side === 'collapsed')) await page.locator('[data-act=side]').filter({ visible: true }).first().click();
    await page.waitForTimeout(500);
    const before = await measure();
    expect(before.filter((b) => b.clipped), `${width} ${side} before`).toEqual([]);
    await page.locator('.actbar [data-act=amenu]').click();
    await inside(page, '.actbar .amenu');
    await page.locator('.amenu [role=menuitem]').first().click();
    await expect(page.locator('.actbar .held')).toBeVisible();
    await page.waitForTimeout(300);
    const after = await measure();
    expect(after.filter((b) => b.clipped), `${width} ${side} muted`).toEqual([]);
    expect(after.map((b) => b.at), `${width} ${side}`).toEqual(before.map((b) => b.at));
    await shot(page, `bar-${width}-${side}`);
    expect(await page.locator('.actbar').evaluate((bar) => bar.scrollWidth - bar.clientWidth), `${width} ${side}`).toBeLessThanOrEqual(0);
  }
});

for (const [width, scheme] of [[390, 'light'], [390, 'dark'], [768, 'light'], [1440, 'dark']] as const) {
  test(`FR_UI_08 FR_UI_14 U6b_6 at ${width} px ${scheme} nothing spills and the keyboard mutes`, async ({ page }) => {
    const seen = errors(page);
    await page.setViewportSize({ width, height: 844 });
    await page.addInitScript((theme) => localStorage.setItem('hw-mode', theme), scheme);
    await signIn(page);
    for (const tab of ['rules', 'maintenance', 'channels']) {
      await withinTheLimit();
      await page.goto('/#/alerts');
      await page.locator(`[data-act=atab][data-arg=${tab}]`).click();
      await expect(page.locator(tab === 'rules' ? '.agrp' : '.a-pagehead').first()).toBeVisible();
      expect(await spilled(page), tab).toEqual([]);
      await expect(page.locator('.as-q')).toBeInViewport({ ratio: 1 });
      await expect(page.locator('[data-act=qedit]')).toBeInViewport({ ratio: 1 });
      await shot(page, `${width}-${scheme}-${tab}`);
    }
    for (const silence of (await api('GET', '/silences')).items) await api('DELETE', `/silences/${silence.id}`);
    for (const hash of ['overview', `incidents/${incident}`]) {
      await withinTheLimit();
      await page.goto(`/#/${hash}`);
      await expect(page.locator(hash === 'overview' ? 'tr.row' : '.actbar')).toBeVisible();
      expect(await spilled(page), hash).toEqual([]);
      await shot(page, `${width}-${scheme}-${hash.split('/')[0]}`);
    }
    const mute = page.locator('.actbar .amute-wrap > .btn');
    await mute.focus();
    await page.keyboard.press('Enter');
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Enter');
    await expect(page.locator('.actbar .held')).toBeVisible();
    await shot(page, `${width}-${scheme}-kept`);
  });
}
