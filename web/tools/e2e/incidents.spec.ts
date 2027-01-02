import { expect, test, type Browser, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:net';
import { networkInterfaces, tmpdir } from 'node:os';
import path from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { buildHub, counted, errors, guard, ownStream, startHub, withinTheLimit } from './app';

const address = '127.0.0.1:4191';
const origin = `http://${address}`;
const lan = Object.values(networkInterfaces()).flat().find((a) => a?.family === 'IPv4' && !a.internal && /^(10|192\.168|172\.(1[6-9]|2\d|3[01]))\./.test(a.address))!.address;
const admin = { email: 'admin@example.com', password: 'correct horse battery' };
const viewer = 'viewer@example.com';
const host = `db-primary-${'0'.repeat(30)}-01.ap-southeast-1.compute.internal`.slice(0, 63);
const steps = Array.from({ length: 200 }, (_, i) => `- Step number ${i + 1}`).join('\n');
const runbook = `Find what filled the disk.\n- Run \`du -sh /var/*\`\n- <img src=x onerror=alert(1)>\n${steps}`;

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let agent: ChildProcess | undefined;
let service: Server | undefined;
let api: (method: string, url: string, data?: object) => Promise<any>;
let token = '';

test.describe.configure({ mode: 'serial' });
test.use({ baseURL: origin });

const runAgent = () => {
  agent = spawn(path.join(dir, 'hw'), ['agent', 'run', '--allow-insecure-http', '--hub', origin, '--name', host, '--interval', '10', '--creds-file', path.join(dir, 'agent.json')], { env: { ...process.env, HW_TOKEN: token } });
};
const listen = () => new Promise<void>((resolve) => {
  service = createServer((socket) => socket.end()).listen(4192, lan, resolve);
});
const signIn = async (page: Page, email = admin.email) => expect((await page.request.post('/api/v1/auth/login', { headers: { Origin: origin }, data: { ...admin, email } })).status()).toBe(200);
const incidents = async (query = '') => (await api('GET', `/incidents${query}`)).items as { id: string; title: string; status: string; subject_type: string }[];
const titled = async (title: string) => (await incidents('?limit=200')).find((i) => i.title.includes(title))!;
const row = (page: Page, title: string) => page.locator('.inbox .inc', { hasText: title });
const heading = (page: Page) => page.locator('.story h1');
const buttons = (page: Page) => page.locator('.actbar [data-act=move]');
const phone = async (browser: Browser) => {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, baseURL: origin });
  const page = await context.newPage();
  await signIn(page);
  return page;
};

test.beforeAll(async ({ browser }) => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-incidents-'));
  buildHub(dir);
  hub = await startHub(dir, address);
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
        return answer.json();
      }
      await page.waitForTimeout(Number(answer.headers()['retry-after'] ?? 1) * 1000);
    }
  };
  await api('PATCH', '/hub/settings', { allow_private_targets: true });
  const rules = (await api('GET', '/alert-rules')).items as { id: string; kind: string; params: { metric?: string } }[];
  const rule = (kind: string, metric?: string) => `/alert-rules/${rules.find((r) => r.kind === kind && r.params.metric === metric)!.id}`;
  await api('PATCH', rule('host_offline'), { for_seconds: 0 });
  await api('PATCH', rule('metric_threshold', 'disk'), { for_seconds: 0, params: { threshold: 1, clear_threshold: 1 }, runbook });
  await api('PATCH', rule('check_failing'), { params: { consecutive_failures: 1, recover_passes: 1 } });
  token = (await api('POST', '/enrollment-tokens', {})).secret;
  runAgent();
  await api('POST', '/checks', { name: 'Payments API port', type: 'tcp', target: `${lan}:4192`, interval_seconds: 30, retries: 0 });
  await expect.poll(async () => (await incidents()).length, { timeout: 90_000 }).toBe(2);
  const db = new DatabaseSync(path.join(dir, 'data', 'hostwatch.db'));
  db.exec('PRAGMA busy_timeout = 5000');
  db.prepare(`INSERT INTO users (id, email, display_name, role, password_hash, created_via)
    SELECT 'usr_' || '0123456789ABCDEFGHJKMNPQRS', ?, 'Vee Viewer', 'viewer', password_hash, 'cli' FROM users LIMIT 1`).run(viewer);
  db.close();
});

test.afterAll(async () => {
  agent?.kill();
  service?.close();
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

test.beforeEach(async ({ context }) => {
  counted(context);
  await withinTheLimit();
});

test('FR_INC_07 FR_AUTH_02 U4_7 a link from a message leads to the incident after sign-in, and a removed one is explained', async ({ page }) => {
  const seen = errors(page);
  const csp = await guard(page);
  const disk = await titled(' disk ');
  await page.goto(`/#/incidents/${disk.id}`);
  await page.getByRole('heading', { name: 'Sign in' }).waitFor();
  await page.locator('[name=email]').fill(admin.email);
  await page.locator('[name=password]').fill(admin.password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(heading(page)).toHaveText(disk.title);
  expect(page.url()).toContain(`#/incidents/${disk.id}`);
  await page.goto('/#/incidents/inc_00000000000000000000000000');
  await expect(page.locator('.story')).toContainText('This incident is not here');
  await page.locator('.story [data-act=mincback]').click();
  await expect(heading(page)).not.toHaveCount(0);
  expect(seen.filter((line) => !/401|404/.test(line))).toEqual([]);
  await csp();
});

test('FR_INC_02 FR_INC_06 FR_INC_07 U4_1 U4_2 U4_3 a host that stops and a failing check show without a reload, and two screens agree', async ({ page, browser }) => {
  test.setTimeout(360_000);
  const seen = errors(page);
  const csp = await guard(page);
  await signIn(page);
  await page.goto('/#/incidents');
  await expect(row(page, 'Payments API port is failing')).toBeVisible();
  await page.evaluate(() => ((window as any).hwSameDocument = true));
  agent!.kill();
  await expect(row(page, 'stopped reporting')).toBeVisible({ timeout: 200_000 });
  await expect(page.locator('#side [data-arg=incidents] .badge')).toHaveText('3');
  await expect(page.locator('.health')).toContainText('1 down');
  await row(page, 'stopped reporting').click();
  await expect(heading(page)).toContainText('stopped reporting');
  await expect(page.locator('.story .tl')).toContainText('No data from');

  const other = await phone(browser);
  await other.goto(page.url());
  await expect(heading(other)).toContainText('stopped reporting');
  for (const locator of [heading(other), other.locator('.kicker'), other.locator('.step').first(), other.locator('.actbar [data-arg=ack]')]) {
    const box = (await locator.boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.y + box.height).toBeLessThanOrEqual(844 - (await other.locator('#mnav').boundingBox())!.height);
  }
  await other.locator('.actbar [data-arg=ack]').tap();
  await expect(buttons(other)).toHaveText(['Mark resolved']);
  await expect(page.locator('.actbar .who')).toContainText('Acknowledged by Ada Lovelace');
  await expect(buttons(page)).toHaveText(['Mark resolved']);
  await expect(page.locator('#side [data-arg=incidents] .badge')).toHaveText('2');

  await page.locator('[data-act=check]').first().click();
  await expect(other.locator('[data-act=check][aria-checked=true]')).toHaveCount(1);
  await expect(page.locator('.actbar [data-arg=resolved]')).not.toHaveAttribute('aria-disabled', 'true');
  await expect(other.locator('.actbar [data-arg=resolved]')).not.toHaveAttribute('aria-disabled', 'true');
  await Promise.all([page.locator('.actbar [data-arg=resolved]').click(), other.locator('.actbar [data-arg=resolved]').tap({ timeout: 5000 }).catch(() => {})]);
  await expect(buttons(page)).toHaveText(['Reopen']);
  await expect(buttons(other)).toHaveText(['Reopen']);
  await expect(page.locator('#toasts')).toContainText(/Resolved: |Already resolved by Ada Lovelace/);
  await page.locator('.actbar [data-arg=open]').click();
  await expect(buttons(other)).toHaveText(['Acknowledge', 'Mark resolved']);

  runAgent();
  await expect(page.locator('.story .actbar .who')).toContainText(`Recovered: ${host} reported again.`, { timeout: 60_000 });
  await expect(other.locator('.story .kicker')).toContainText('Resolved');
  await expect(row(page, 'stopped reporting')).toHaveCount(0);
  await listen();
  await expect(row(page, 'Payments API port')).toHaveCount(0, { timeout: 90_000 });
  await page.locator('.ilist .tabs [data-arg=resolved]').click();
  await row(page, 'Payments API port').click();
  await expect(page.locator('.story .facts')).toContainText('Payments API port');
  await expect(page.locator('.story .tl')).toContainText('Recovered after');
  await expect(page.locator('#view')).not.toContainText(/NaN|null|undefined|On call|Mute/);
  expect(await page.evaluate(() => (window as any).hwSameDocument)).toBe(true);
  await other.context().close();
  expect(seen.filter((line) => !line.includes('409'))).toEqual([]);
  await csp();
});

for (const [width, scheme] of [[390, 'light'], [390, 'dark'], [768, 'light'], [1440, 'dark']] as const) {
  test(`FR_INC_06 FR_UI_14 U4_3 U4_8 a long name, 200 steps and raw HTML fit at ${width} px ${scheme}`, async ({ page }) => {
    const seen = errors(page);
    const csp = await guard(page);
    await page.setViewportSize({ width, height: 844 });
    await page.addInitScript((theme) => localStorage.setItem('hw-theme', theme), scheme);
    await signIn(page);
    const disk = await titled(' disk ');
    await page.goto(`/#/incidents/${disk.id}`);
    await expect(page.locator('.step')).toHaveCount(202);
    await expect(page.locator('.story .rb-p')).toHaveText('Find what filled the disk.');
    await expect(page.locator('.step').nth(1)).toContainText('<img src=x onerror=alert(1)>');
    await expect(page.locator('img')).toHaveCount(0);
    const spilled = () => page.evaluate(() => [...document.querySelectorAll('#view, #view .story, #view .doc, #view .ilist, #view .actbar, .inbox .inc')].filter((e) => e.getClientRects().length && e.scrollWidth > e.clientWidth + 1).map((e) => `${e.className} ${e.scrollWidth}>${e.clientWidth}`));
    expect(await spilled()).toEqual([]);
    const ack = page.locator('.actbar [data-arg=ack]');
    await expect(ack).toBeInViewport({ ratio: 1 });
    await page.locator('.step').nth(150).evaluate((step) => step.scrollIntoView({ block: 'center' }));
    await expect(ack).toBeInViewport({ ratio: 1 });
    if (width === 390) {
      await page.locator('#top [data-act=mincback]').click();
      await expect(page.locator('.inbox .inc').first()).toBeVisible();
      expect(await spilled()).toEqual([]);
      await page.setViewportSize({ width, height: 420 });
      const scrolled = () => page.locator('#view').evaluate((view) => Math.round(view.scrollTop));
      await page.locator('#view').evaluate((view) => (view.scrollTop = view.scrollHeight));
      const left = await scrolled();
      expect(left).toBeGreaterThan(0);
      await page.locator('.inbox .inc').last().click();
      await expect.poll(scrolled).toBe(0);
      await page.locator('#top [data-act=mincback]').click();
      await expect.poll(scrolled).toBe(left);
    }
    expect(seen).toEqual([]);
    await csp();
  });
}

for (const width of [300, 360]) {
  test(`FR_INC_05 ARY103_1 what holds now wraps as one piece after names of any length at ${width} px`, async ({ page }) => {
    await signIn(page);
    const real = (await incidents('?limit=1'))[0] as any;
    const ago = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString();
    const items = Array.from({ length: 50 }, (_, n) => ({
      ...real, id: `inc_${String(n).padStart(26, '0')}`, status: 'open', title: `${host.slice(0, n + 14)} stopped reporting`, resolved_at: null, resolve_reason: null,
      host: { id: 'hst_gone', name: host }, check: null, current_at: ago(400.97),
      ...n % 2 ? { rule: { ...real.rule, kind: 'host_offline' }, current_value: null } : { rule: { ...real.rule, kind: 'metric_threshold' }, metric_key: 'cpu', mount: null, threshold: 90, current_value: 99.9999, observed_value: 100 },
    }));
    await page.route('**/api/v1/incidents?*', (route) => route.fulfill({ json: { items, next_cursor: null } }));
    await page.route('**/api/v1/incidents/inc_0*', (route) => route.fulfill({ json: { incident: items[0], runbook: '', runbook_steps: [], checked_steps: [], timeline: [], timeline_truncated: false, suppressed: [], chart: null } }));
    await page.setViewportSize({ width, height: 844 });
    await page.goto('/#/incidents');
    await expect(page.locator('.inbox .inc .inc-now')).toHaveCount(50);
    const wrong = await page.locator('.inbox .inc .ttl').evaluateAll((titles) => titles.flatMap((title) => {
      const now = title.querySelector('.inc-now')!;
      const whole = now.getClientRects().length === 1 && now.getBoundingClientRect().height < 1.5 * parseFloat(getComputedStyle(title).lineHeight);
      return whole && title.scrollWidth <= title.clientWidth + 1 ? [] : [`${title.textContent} ${now.getClientRects().length} ${title.scrollWidth}>${title.clientWidth}`];
    }));
    expect(wrong).toEqual([]);
  });
}

test('FR_INC_05 ARY103_6 the incident of a server with a long name wraps inside its page at 300 px', async ({ page }) => {
  await signIn(page);
  await page.setViewportSize({ width: 300, height: 844 });
  const disk = (await titled(' disk ')) as any;
  await page.goto(`/#/hosts/${disk.host.id}`);
  await expect(page.locator('.inc-link')).toContainText('when it opened');
  const spilled = await page.locator('.inc-link, .dhead .title .alert').evaluateAll((all) => all.filter((e) => e.scrollWidth > e.clientWidth + 1 || e.getBoundingClientRect().right > e.parentElement!.getBoundingClientRect().right + 0.5).map((e) => `${e.className} ${e.scrollWidth}>${e.clientWidth}`));
  expect(spilled).toEqual([]);
});

for (const width of [300, 390, 1440]) {
  test(`FR_INC_05 ARY103_5 a number under a mark of a memory alert stays off the times at ${width} px`, async ({ page }) => {
    await signIn(page);
    const real = (await incidents('?limit=1'))[0] as any;
    const incident = { ...real, id: `inc_${'0'.repeat(26)}`, status: 'open', resolved_at: null, resolve_reason: null, host: null, check: null, metric_key: 'mem_available', threshold: 10, clear_threshold: 15, current_value: 2, current_at: new Date().toISOString(), observed_value: 2, rule: { ...real.rule, kind: 'metric_threshold' } };
    const step = 300_000, from = Math.floor(Date.now() / step) * step - 71 * step;
    const chart = { metric_label: 'Available memory %', note: '', threshold: 10, breached_at: incident.opened_at, from: new Date(from).toISOString(), to: new Date(from + 72 * step).toISOString(), step_seconds: 300, buckets: [], values: Array(72).fill(40) };
    await page.route('**/api/v1/incidents?*', (route) => route.fulfill({ json: { items: [incident], next_cursor: null } }));
    await page.route('**/api/v1/incidents/inc_0*', (route) => route.fulfill({ json: { incident, runbook: '', runbook_steps: [], checked_steps: [], timeline: [], timeline_truncated: false, suppressed: [], chart } }));
    await page.setViewportSize({ width, height: 844 });
    await page.goto(`/#/incidents/${incident.id}`);
    await expect(page.locator('.inc-chart svg')).toBeVisible();
    const wrong = await page.evaluate(([incident, chart]) => {
      const out: string[] = [];
      for (const [opened, value] of [[2, 2], [8, 8.2], [2, 9], [0, 0]]) {
        for (let minutes = 0; minutes <= 350; minutes += 3) {
          const now = hubNow();
          repaint(document.querySelector('.inc-chart')!, incidentChartHTML(chart, { ...incident, observed_value: opened, opened_at: new Date(now - minutes * 60_000).toISOString() }, { value, at: now }));
          const times = [...document.querySelectorAll('.inc-chart .xaxis span')].map((e) => e.getBoundingClientRect());
          for (const a of [...document.querySelectorAll('.inc-chart .mark > span')].map((e) => e.getBoundingClientRect())) {
            if (times.some((b) => a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5)) out.push(`${opened} ${value} ${minutes} min`);
          }
        }
      }
      return out;
    }, [incident, chart] as const);
    expect(wrong).toEqual([]);
  });
}

declare const hubNow: () => number, incidentChartHTML: (...args: unknown[]) => unknown, repaint: (el: Element, value: unknown) => void;

for (const width of [390, 700, 1024, 1440]) {
  test(`FR_INC_05 ARY103_2 one mark while the value is the one at opening and close to it, never two numbers over each other at ${width} px`, async ({ page }) => {
    await signIn(page);
    const real = (await incidents('?limit=1'))[0] as any;
    const incident = { ...real, id: `inc_${'0'.repeat(26)}`, status: 'open', resolved_at: null, resolve_reason: null, host: null, check: null, metric_key: 'cpu', threshold: 90, clear_threshold: 80, current_value: 91, current_at: new Date().toISOString(), observed_value: 91, rule: { ...real.rule, kind: 'metric_threshold' } };
    const step = 300_000, from = Math.floor(Date.now() / step) * step - 71 * step;
    const chart = { metric_label: 'CPU %', note: '', threshold: 90, breached_at: incident.opened_at, from: new Date(from).toISOString(), to: new Date(from + 72 * step).toISOString(), step_seconds: 300, buckets: [], values: Array(72).fill(85) };
    await page.route('**/api/v1/incidents?*', (route) => route.fulfill({ json: { items: [incident], next_cursor: null } }));
    await page.route('**/api/v1/incidents/inc_0*', (route) => route.fulfill({ json: { incident, runbook: '', runbook_steps: [], checked_steps: [], timeline: [], timeline_truncated: false, suppressed: [], chart } }));
    await page.setViewportSize({ width, height: 844 });
    await page.goto(`/#/incidents/${incident.id}`);
    await expect(page.locator('.inc-chart svg')).toBeVisible();
    const wrong = await page.evaluate(([incident, chart]) => {
      const out: string[] = [];
      for (const [opened, value] of [[91, 91], [91, 91.2], [91.2, 91], [89.96, 90.04], [99.4, 99.6], [100, 100], [100, 99.4], [91, 97], [97, 91]]) {
        let alone = 0;
        for (let minutes = 0; minutes <= 350; minutes++) {
          const now = hubNow();
          const made = incidentChartHTML(chart, { ...incident, observed_value: opened, opened_at: new Date(now - minutes * 60_000).toISOString() }, { value, at: now });
          repaint(document.querySelector('.inc-chart'), made);
          const [a, b] = [...document.querySelectorAll('.inc-chart .mark > span')].map((e) => e.getBoundingClientRect());
          const covered = b && a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5;
          if (covered) out.push(`${opened} ${value} ${minutes} min: covered`);
          if (!b) alone = minutes;
          if (!b && (opened !== value || minutes > 60)) out.push(`${opened} ${value} ${minutes} min: one mark`);
          if (b && opened === value && minutes < 5) out.push(`${opened} ${value} ${minutes} min: two marks`);
        }
        if (opened === value && !alone) out.push(`${opened} ${value}: never one mark`);
      }
      return out;
    }, [incident, chart] as const);
    expect(wrong).toEqual([]);
  });
}

test('FR_UI_02 U4_8 the keyboard alone reads, moves between incidents, ticks a step and acknowledges', async ({ page }) => {
  const seen = errors(page);
  await signIn(page);
  const open = await incidents('?status=open');
  expect(open.length).toBeGreaterThanOrEqual(1);
  const titles = (await incidents('?status=resolved')).map((i) => i.title);
  expect(titles.length).toBeGreaterThanOrEqual(2);
  await page.goto('/#/incidents');
  await page.locator('.ilist .tabs [data-arg=resolved]').click();
  await expect(page.locator('.inbox .ttl')).toHaveText(titles);
  await expect(heading(page)).toHaveText(titles[0]);
  await page.locator('.inbox .inc').first().focus();
  await page.keyboard.press('ArrowDown');
  await expect(heading(page)).toHaveText(titles[1]);
  await expect(page.locator('.inbox .inc').nth(1)).toBeFocused();
  await page.keyboard.press('ArrowUp');
  await expect(heading(page)).toHaveText(titles[0]);
  await page.locator('.ilist .tabs [data-arg=open]').click();
  await expect(heading(page)).toHaveText(open[0].title);
  const step = page.locator('[data-act=check]').first();
  await step.focus();
  await page.keyboard.press('Space');
  await expect(step).toHaveAttribute('aria-checked', 'true');
  await expect(step).toBeFocused();
  await page.keyboard.press('Space');
  await expect(step).toHaveAttribute('aria-checked', 'false');
  await page.locator('.actbar [data-arg=ack]').focus();
  await page.keyboard.press('Enter');
  await expect(buttons(page)).toHaveText(['Mark resolved']);
  await expect(page.locator('.actbar [data-arg=resolved]')).toBeFocused();
  expect(seen).toEqual([]);
});

test('FR_UI_02 U4_8 a viewer reads everything and can change nothing', async ({ page }) => {
  const seen = errors(page);
  await signIn(page, viewer);
  const disk = await titled(' disk ');
  await page.goto(`/#/incidents/${disk.id}`);
  await expect(heading(page)).toHaveText(disk.title);
  await expect(page.locator('.story [role=checkbox]')).toHaveCount(202);
  await expect(page.locator('.story [data-act=check], .story [data-act=move]')).toHaveCount(0);
  await expect(page.locator('.story .facts')).toContainText('View rule');
  const { csrf_token } = await (await page.request.get('/api/v1/me')).json();
  const refused = await page.request.post(`/api/v1/incidents/${disk.id}/resolve`, { headers: { Origin: origin, 'X-CSRF-Token': csrf_token }, data: {} });
  expect(refused.status()).toBe(403);
  expect(seen).toEqual([]);
});

test('FR_UI_03 a hub whose stream is held says how often it updates, on a phone too', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);
  await ownStream(page);
  await page.clock.install();
  await page.route('**/api/v1/stream', () => {});
  await page.setViewportSize({ width: 390, height: 844 });
  const disk = await titled(' disk ');
  await page.goto(`/#/incidents/${disk.id}`);
  await expect(heading(page)).toHaveText(disk.title);
  await page.waitForTimeout(3000);
  await page.clock.fastForward(65_000);
  await expect(page.locator('#sysbar .sys.poll')).toBeVisible({ timeout: 30_000 });
  await expect(page.locator('#sysbar .sys.poll')).toHaveText('Updating every 5 s');
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.locator('#sysbar .sys.poll')).toBeHidden();
  await expect(page.locator('#sb-note')).toBeVisible();
});

test('FR_UI_01 U4_8 the status tabs stay inside their frame at 390 px with five-digit counts', async ({ page }) => {
  await signIn(page);
  await page.route('**/api/v1/incidents/summary*', (route) => route.fulfill({ json: { open: 10000, ack: 10000, resolved: 10000 } }));
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#/incidents');
  await expect(page.locator('.ilist .tabs .c').first()).toHaveText('10000');
  const spill = await page.locator('.ilist .tabs').evaluate((tabs) => [...tabs.querySelectorAll('button')].at(-1)!.getBoundingClientRect().right - (tabs.getBoundingClientRect().right - parseFloat(getComputedStyle(tabs).paddingRight)));
  expect(spill).toBeLessThanOrEqual(0.5);
});

for (const [width, height] of [[390, 700], [1440, 700]] as const) {
  test(`FR_UI_13 U4_6 new incidents do not push the rows of a scrolled inbox at ${width} px`, async ({ page }) => {
    await signIn(page);
    const real = (await incidents('?limit=1'))[0] as any;
    const made = (n: number) => ({ ...real, id: `inc_${String(n).padStart(26, '0')}`, status: 'open', title: `incident ${n}`, opened_at: new Date(Date.now() - n * 60_000).toISOString(), resolved_at: null, resolve_reason: null });
    let items = Array.from({ length: 30 }, (_, i) => made(i + 10));
    await page.route('**/api/v1/incidents/summary*', (route) => route.fulfill({ json: { open: items.length, ack: 0, resolved: 0 } }));
    await page.route('**/api/v1/incidents?*', (route) => route.fulfill({ json: { items, next_cursor: null } }));
    await page.route('**/api/v1/incidents/inc_0*', (route) => route.fulfill({ json: { incident: items[0], runbook: '', runbook_steps: [], checked_steps: [], timeline: [], timeline_truncated: false, suppressed: [], chart: null } }));
    await page.setViewportSize({ width, height });
    await page.goto('/#/incidents');
    await expect(page.locator('.inbox .inc')).toHaveCount(30);
    const row = page.locator('.inbox .inc', { hasText: 'incident 25' });
    await row.evaluate((e) => e.scrollIntoView({ block: 'center' }));
    const before = (await row.boundingBox())!.y;
    items = [made(1), made(2), ...items];
    await page.evaluate('STORE.retry()');
    await expect(page.locator('.inbox .inc')).toHaveCount(32);
    await expect.poll(async () => Math.abs(((await row.boundingBox())?.y ?? Infinity) - before)).toBeLessThan(1);
  });
}

test('FR_INC_02 FR_INC_06 U4_2 U4_3 on a phone a double tap only acknowledges, a tapped command is copied and the rest of its row ticks', async ({ browser }) => {
  const disk = await titled(' disk ');
  if ((await incidents('?status=resolved&limit=200')).every((i) => i.id !== disk.id)) await api('POST', `/incidents/${disk.id}/resolve`, {});
  await api('POST', `/incidents/${disk.id}/reopen`, {});
  const page = await phone(browser);
  const seen = errors(page);
  await page.goto(`/#/incidents/${disk.id}`);
  const first = page.locator('.step').first();
  const tick = first.locator('[data-act=check]');
  await expect(tick).toHaveAttribute('aria-checked', /true|false/);
  const was = await tick.getAttribute('aria-checked');
  await first.locator('.cmd').tap();
  await expect(page.locator('#toasts')).toContainText('du -sh /var/*');
  await page.waitForTimeout(500);
  await expect(tick).toHaveAttribute('aria-checked', was!);
  const text = (await first.boundingBox())!;
  await page.touchscreen.tap(text.x + text.width - 12, text.y + text.height / 2);
  await expect(tick).toHaveAttribute('aria-checked', was === 'true' ? 'false' : 'true');
  await expect(page.locator('#toasts .toast')).toHaveCount(0, { timeout: 10_000 });
  const ack = (await page.locator('.actbar [data-arg=ack]').boundingBox())!;
  if (process.env.HW_SHOTS) await page.screenshot({ path: `${process.env.HW_SHOTS}/open-390.png` });
  await page.touchscreen.tap(ack.x + ack.width / 2, ack.y + ack.height / 2);
  await page.waitForTimeout(250);
  await page.touchscreen.tap(ack.x + ack.width / 2, ack.y + ack.height / 2);
  await expect(buttons(page)).toHaveText(['Mark resolved']);
  await page.waitForTimeout(1000);
  if (process.env.HW_SHOTS) await page.screenshot({ path: `${process.env.HW_SHOTS}/ack-390.png` });
  expect((await api('GET', `/incidents/${disk.id}`)).incident.status).toBe('ack');
  expect(seen.filter((line) => !line.includes('429'))).toEqual([]);
  await page.context().close();
});
