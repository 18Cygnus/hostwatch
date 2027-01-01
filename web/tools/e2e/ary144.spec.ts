import { expect, test, type Page } from '@playwright/test';
import type { Server } from 'node:http';

const PHONES = [[414, 896], [390, 844], [375, 667]] as const;
const TABLETS = [[768, 1024], [1024, 768]] as const;
let server: Server;
let origin = '';

test.beforeAll(async () => {
  const { serve } = await import('../play/serve.mjs');
  server = await serve({ port: 0 });
  origin = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
});

test.afterAll(() => {
  server.closeAllConnections();
  server.close();
});

test.use({ hasTouch: true });

async function go(page: Page, [width, height]: readonly [number, number], hash: string, ready: string, scheme = 'hostwatch') {
  await page.setViewportSize({ width, height });
  await page.addInitScript((name) => {
    localStorage.setItem('hw-tune', '0');
    localStorage.setItem('hw-scheme', name);
  }, scheme);
  await page.goto(`${origin}/app.html${hash}`);
  await expect(page.locator(ready).first()).toBeVisible();
  await page.addStyleTag({ content: '.play-mark{display:none}' });
}

const looks = (page: Page, selector: string) => page.locator(selector).evaluateAll((all) => all.map((el) => {
  const s = getComputedStyle(el);
  return `${s.backgroundColor} ${s.boxShadow}`;
}));
const sides = (page: Page, selector: string) => page.evaluate((part) => {
  const box = document.querySelector(part)!.getBoundingClientRect();
  return [Math.round(box.left), Math.round(box.right)];
}, selector);

for (const size of PHONES) {
  test(`FR_INC_07 ARY144_5 ${size[0]}: every row is the same card with a way in, the title first, edges in one line`, async ({ page }) => {
    await go(page, size, '#/incidents', '.inbox .inc');
    expect(new Set(await looks(page, '.inbox .inc')).size).toBe(1);
    const row = await page.evaluate(() => {
      const el = document.querySelector('.inbox .inc')!;
      const top = (part: string) => el.querySelector(part)!.getBoundingClientRect().top;
      return { order: [top('.ttl'), top('.h'), top('.t1')], chevron: getComputedStyle(el, '::after').borderTopStyle, height: el.getBoundingClientRect().height };
    });
    expect(row.order).toEqual([...row.order].sort((a, b) => a - b));
    expect(row.chevron).toBe('solid');
    expect(row.height).toBeGreaterThanOrEqual(44);
    const edge = await sides(page, '.inbox .inc');
    expect(await sides(page, '.ilist .health')).toEqual(edge);
    expect(await sides(page, '.ilist .tabs')).toEqual(edge);
  });
}

for (const size of TABLETS) {
  test(`FR_INC_07 ARY144_6 ${size[0]}: beside its story the open row stays marked, edges in one line`, async ({ page }) => {
    await go(page, size, '#/incidents', '.inbox .inc[aria-current=true]');
    const [first, ...rest] = await looks(page, '.inbox .inc');
    expect(rest).not.toContain(first);
    const edge = await sides(page, '.inbox .inc');
    expect(await sides(page, '.ilist .health')).toEqual(edge);
    expect(await sides(page, '.ilist .tabs')).toEqual(edge);
  });
}

for (const [hash, selector] of [['#/incidents', '.inbox .inc'], ['#/uptime', '.urow'], ['#/alerts', '.arow .a-name'], ['#/overview', 'tr.row td >> nth=0'], ['#/overview/hst_db-1', '.hc-row']]) {
  test(`FR_UI_09 ARY144_7 ${hash}: a finger on a row tints it and it keeps its size`, async ({ page }) => {
    await go(page, PHONES[0], hash, selector);
    const target = page.locator(selector).first();
    await target.scrollIntoViewIfNeeded();
    const row = page.locator(selector === '.arow .a-name' ? '.arow' : selector).first();
    const read = () => row.evaluate((el) => ({ image: getComputedStyle(el).backgroundImage, width: el.getBoundingClientRect().width }));
    const rest = await read();
    expect(rest.image).toBe('none');
    await target.hover();
    await page.mouse.down();
    await expect.poll(async () => (await read()).image).toContain('linear-gradient');
    expect((await read()).width).toBe(rest.width);
    await page.mouse.move(0, 0);
    await page.mouse.up();
  });
}

for (const [hash, selector] of [['#/uptime', '.urow'], ['#/alerts', '.arow']]) {
  for (const size of [PHONES[0], TABLETS[0]]) {
    test(`FR_UI_09 ARY144_8 ${hash} ${size[0]}: no row looks chosen while its detail is not on screen`, async ({ page }) => {
      await go(page, size, hash, `${selector}[aria-current=true]`);
      expect(new Set(await looks(page, selector)).size).toBe(1);
      await page.locator(selector).first().click({ position: { x: 40, y: 20 } });
      await expect(page.locator('.usplit[data-open]')).toBeVisible();
      await expect.poll(async () => new Set(await looks(page, selector)).size).toBe(2);
    });
  }

  test(`FR_UI_09 ARY144_8 ${hash} 1024: beside its detail the chosen row stays marked`, async ({ page }) => {
    await go(page, TABLETS[1], hash, `${selector}[aria-current=true]`);
    expect(new Set(await looks(page, selector)).size).toBe(2);
  });
}

for (const [scheme, mode] of [['hostwatch', 'light'], ['hostwatch', 'dark'], ['solarized', 'light'], ['solarized', 'dark']] as const) {
  test(`FR_INC_07 ARY144_9 ${scheme} ${mode}: a resolved row is quiet and its small text can be read`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: mode });
    await go(page, PHONES[0], '#/incidents', '.inbox .inc', scheme);
    await page.locator('.tabs [data-arg=resolved]').click();
    await expect(page.locator('.inbox .sev.ok').first()).toBeVisible();
    const read = await page.evaluate(() => {
      const el = document.querySelector('.inbox .inc')!;
      const paint = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
      const rgb = (color: string) => {
        paint.fillStyle = color;
        paint.fillRect(0, 0, 1, 1);
        return [...paint.getImageData(0, 0, 1, 1).data].slice(0, 3);
      };
      const light = (color: string) => rgb(color).map((v) => v / 255).map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
      const under = light(getComputedStyle(el).backgroundColor);
      const ratio = (part: string) => {
        const [low, high] = [light(getComputedStyle(el.querySelector(part)!).color), under].sort((a, b) => a - b);
        return (high + 0.05) / (low + 0.05);
      };
      const body = getComputedStyle(document.documentElement).getPropertyValue('--body');
      return { said: rgb(getComputedStyle(el.querySelector('.sev')!).color), body: rgb(body), ratios: ['.ttl', '.h', '.t1', '.sev'].map(ratio) };
    });
    expect(read.said).toEqual(read.body);
    for (const ratio of read.ratios) expect(ratio).toBeGreaterThanOrEqual(4.5);
  });
}

test('FR_INC_07 ARY144_10 back from an incident the list is where it was and the row is pointed out', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await go(page, [375, 420], '#/incidents', '.inbox .inc');
  await page.locator('.tabs [data-arg=resolved]').click();
  await expect(page.locator('.inbox .sev.ok')).toHaveCount(2);
  const last = page.locator('.inbox .inc').last();
  await last.scrollIntoViewIfNeeded();
  const where = () => page.locator('#view').evaluate((view) => view.scrollTop);
  const before = await where();
  expect(before).toBeGreaterThan(0);
  const id = await last.getAttribute('data-arg');
  await last.click();
  await expect(page.locator('.story h1')).toBeVisible();
  await page.locator('.back').click();
  await expect(page.locator(`.inbox .inc.was-open[data-arg="${id}"]`)).toHaveCSS('animation-name', 'wasOpen');
  expect(await where()).toBe(before);
  await expect(page.locator(`.inbox .inc[data-arg="${id}"]`)).toHaveCSS('transform', 'none');
});

test('FR_INC_07 ARY144_11 an incident that arrives while another is read does not move the row it was opened from', async ({ page }) => {
  await page.route('**/tools/play/play.mjs', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, body: `${await response.text()}\nwindow.hub = world.hub;` });
  });
  await go(page, [375, 420], '#/incidents', '.inbox .inc');
  const last = page.locator('.inbox .inc').last();
  await last.scrollIntoViewIfNeeded();
  const id = await last.getAttribute('data-arg');
  const row = page.locator(`.inbox .inc[data-arg="${id}"]`);
  const y = (await row.boundingBox())!.y;
  await last.click();
  await expect(page.locator('.story h1')).toBeVisible();
  await page.evaluate(() => {
    const { hub } = window as unknown as { hub: { incidents: { id: string }[]; open(incident: object): void } };
    hub.open({ ...hub.incidents.find((i) => (i as { status?: string }).status === 'open'), id: 'inc_newer', title: 'newer', opened_at: new Date().toISOString() });
  });
  await expect(page.locator('.inbox [data-arg=inc_newer]')).toBeAttached();
  await page.locator('.back').click();
  await expect(row).toBeVisible();
  expect(Math.abs((await row.boundingBox())!.y - y)).toBeLessThanOrEqual(1);
});
