import { type Page } from '@playwright/test';
import { expect, open, test } from './ary137/app';

const SCREENS = [[414, 896], [390, 844], [375, 667], [768, 1024], [1024, 768]] as const;

test.use({ hasTouch: true });
test.skip(({ browserName }) => browserName === 'firefox', 'Playwright gives Firefox no touch screen');

async function finger(page: Page, chromium: boolean) {
  const session = chromium ? await page.context().newCDPSession(page) : null;
  return async (type: 'Start' | 'Move' | 'End', points: [number, number][] = []) => {
    if (session) return void (await session.send('Input.dispatchTouchEvent', { type: `touch${type}`, touchPoints: points.map(([x, y], id) => ({ x, y, id })) }));
    await page.evaluate(([type, points]) => {
      const held: Map<number, [Element, number, number]> = ((window as any).held ??= new Map());
      const send = (name: string, id: number) => {
        const [on, x, y] = held.get(id)!;
        on.dispatchEvent(new PointerEvent(name, { bubbles: true, cancelable: true, composed: true, pointerId: id + 1, pointerType: 'touch', isPrimary: id === 0, clientX: x, clientY: y }));
      };
      if (type === 'End') for (const id of [...held.keys()].reverse()) { send('pointerup', id); held.delete(id); }
      else (points as [number, number][]).forEach(([x, y], id) => {
        held.set(id, [held.get(id)?.[0] ?? document.elementFromPoint(x, y)!, x, y]);
        send(type === 'Start' ? 'pointerdown' : 'pointermove', id);
      });
    }, [type, points] as const);
  };
}

async function chart(page: Page) {
  const plot = page.locator('[data-plot]');
  await plot.locator('.ch-over').waitFor({ state: 'attached' });
  await plot.evaluate((e) => e.scrollIntoView({ block: 'center' }));
  return (await plot.boundingBox())!;
}

for (const [width, height] of SCREENS) {
  test(`ARY145 the four cards of a server with several disks are one height at ${width}`, async ({ page, origin }) => {
    await open(page, origin, 'host.fourdisks', width, height);
    const heights = await page.locator('.cards .card').evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().height)));
    expect(heights).toHaveLength(4);
    expect(new Set(heights).size, `${heights}`).toBe(1);
    expect(await page.evaluate(() => document.scrollingElement!.scrollHeight - innerHeight), 'the page itself does not scroll').toBe(0);
    const clipped = await page.locator('.dk-hint > span').evaluateAll((all) => all.filter((e) => e.getBoundingClientRect().bottom > e.parentElement!.getBoundingClientRect().bottom + 0.5).map((e) => e.textContent));
    expect(clipped).toEqual([]);
  });

  test(`ARY145 the values are read above the chart, away from the finger and the button, and nothing moves at ${width}`, async ({ page, origin, browserName }) => {
    await open(page, origin, 'host.chartgap', width, height);
    const box = await chart(page);
    const touch = await finger(page, browserName === 'chromium');
    const places = () => page.locator('.chart-top, .chart-top [data-read], .chart-top .chart-act').evaluateAll((all) => all.map((e) => JSON.stringify(e.getBoundingClientRect())));
    const resting = await places();
    if (width < 1024) expect(await page.locator('.chart-top').evaluate((e) => e.querySelector('.chart-act')!.getBoundingClientRect().bottom - e.querySelector('[data-read]')!.getBoundingClientRect().top)).toBeLessThan(1);
    const y = box.y + box.height / 2;
    await touch('Start', [[box.x + box.width * 0.3, y]]);
    await page.waitForTimeout(300);
    for (const at of [0.45, 0.6, 0.8]) {
      await touch('Move', [[box.x + box.width * at, y]]);
      const line = (await page.locator('.ch-x').boundingBox())!;
      expect(Math.abs(line.x - (box.x + box.width * at))).toBeLessThan(box.width / 60);
      expect(await places()).toEqual(resting);
    }
    await expect(page.locator('.chart-top [data-read]').first()).toHaveText(/%|no data/);
    const bottom = await page.locator('.chart-top').evaluate((e) => e.getBoundingClientRect().bottom);
    expect(bottom).toBeLessThan(box.y + 1);
    await expect(page.locator('.tip[data-open]')).toHaveCount(0);
    await touch('End');
    await expect(page.locator('.ch-x')).toBeVisible();
    await touch('Start', [[box.x + box.width * 0.3, y], [box.x + box.width * 0.5, y]]);
    for (const spread of [0.05, 0.1, 0.2]) await touch('Move', [[box.x + box.width * (0.3 - spread), y], [box.x + box.width * (0.5 + spread), y]]);
    await touch('End');
    const reset = page.locator('.ch-reset');
    await expect(reset).toBeVisible();
    const hit = await reset.evaluate((e) => [getComputedStyle(e, '::after').width, getComputedStyle(e, '::after').height].map(parseFloat));
    expect(Math.min(...hit)).toBeGreaterThanOrEqual(44);
    expect(await page.evaluate(() => document.querySelector('#view .detail')!.scrollWidth - document.querySelector('#view .detail')!.clientWidth)).toBe(0);
  });
}

test('ARY145 a vertical swipe over the chart scrolls the page, and a hold then a move does not', async ({ page, origin, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium can put a real finger on the glass');
  await open(page, origin, 'host.chartgap', 414, 896);
  const box = await chart(page);
  const touch = await finger(page, true);
  const scrolled = () => page.locator('#view .detail').evaluate((e) => e.scrollTop);
  const x = box.x + box.width / 2, y = box.y + box.height / 2;
  const swipe = async (hold: number) => {
    const before = await scrolled();
    await touch('Start', [[x, y]]);
    await page.waitForTimeout(hold);
    for (let i = 1; i <= 10; i++) { await touch('Move', [[x, y + i * 14]]); await page.waitForTimeout(16); }
    await touch('End');
    await page.waitForTimeout(500);
    return before - (await scrolled());
  };
  expect(await swipe(300)).toBe(0);
  await expect(page.locator('.ch-x')).toBeVisible();
  expect(await swipe(0)).toBeGreaterThan(50);
});

test('ARY145 a zoomed incident chart stays inside its frame', async ({ page, origin, browserName }) => {
  await open(page, origin, 'incidents.new', 414, 896);
  const box = await chart(page);
  const touch = await finger(page, browserName === 'chromium');
  const y = box.y + box.height / 2, at = (spread: number): [number, number][] => [[box.x + box.width * (0.5 - spread), y], [box.x + box.width * (0.5 + spread), y]];
  await touch('Start', at(0.1));
  for (const spread of [0.2, 0.3, 0.4]) await touch('Move', at(spread));
  await touch('End');
  await expect(page.locator('.ch-reset')).toBeVisible();
  await expect(page.locator('.inc-chart .area > svg')).toHaveCSS('overflow', 'hidden');
});

test.describe('with a mouse', () => {
  test.use({ hasTouch: false });
  test('ARY145 the last response time stays beside the name, and a click draws no focus ring', async ({ page, origin }) => {
    await open(page, origin, 'uptime.slow');
    await page.locator('.urow').first().click();
    await expect(page.locator('.u-chart [data-read]')).toBeVisible();
    await expect(page.locator('.u-chart [data-read]')).toHaveText(/ms|s$/);
    await page.locator('[data-plot]').click();
    await expect(page.locator('[data-plot] > svg')).not.toBeFocused();
    await expect(page.locator('.ch-x')).toBeHidden();
  });
});
