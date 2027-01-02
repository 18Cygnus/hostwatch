import { expect, test, type Browser, type BrowserContextOptions, type Page } from '@playwright/test';

async function wheels(browser: Browser, options: BrowserContextOptions, state = 'alerts.mwtimes') {
  const { serve } = await import('../play/serve.mjs');
  const server = await serve({ port: 0 });
  const context = await browser.newContext({ locale: 'en-US', timezoneId: 'Asia/Jakarta', ...options });
  const page = await context.newPage();
  await page.clock.setFixedTime(new Date('2026-12-29T07:10:00Z'));
  await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
  await page.goto(`http://127.0.0.1:${(server.address() as { port: number }).port}/app.html?state=${state}`);
  await page.locator(state === 'alerts.mwtimes' ? '.cal-pop[data-panel=time] .cal-long:text-is("1 h 45 min")' : '.cal-pop').waitFor();
  await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {}))));
  const rows = () => page.locator('.wheel-on .wheel-drum').evaluateAll((drums) => drums.map((d) => Number(/rotateX\((-?[\d.]+)deg/.exec((d as HTMLElement).style.transform)![1]) / 18));
  const rest = async () => {
    await expect(async () => {
      const before = await rows();
      await page.waitForTimeout(150);
      expect(await rows()).toEqual(before);
      expect(before.every((row) => Math.abs(row - Math.round(row)) < 1e-3)).toBe(true);
    }).toPass({ timeout: 8000 });
  };
  const times = () => page.locator('.cal-pop [data-time]').evaluateAll((inputs) => inputs.map((i) => (i as HTMLInputElement).value));
  const wheel = async (index: number) => {
    const box = (await page.locator('.wheel').nth(index).boundingBox())!;
    return { x: box.x + box.width / 2, y: box.y + box.height / 2, height: box.height };
  };
  const close = async () => { await context.close(); server.close(); };
  return { page, rows, rest, times, wheel, close };
}

const phone = { viewport: { width: 390, height: 664 }, hasTouch: true };

async function finger(page: Page) {
  const client = await page.context().newCDPSession(page);
  const send = (type: 'touchStart' | 'touchMove' | 'touchEnd', x = 0, y = 0) => client.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x, y }] });
  const swipe = async (x: number, y: number, dx: number, dy: number, hold = 0) => {
    await send('touchStart', x, y);
    for (let i = 1; i <= 6; i++) { await send('touchMove', x + (dx * i) / 6, y + (dy * i) / 6); await page.waitForTimeout(8); }
    if (hold) await page.waitForTimeout(hold);
    await send('touchEnd');
  };
  return swipe;
}

test('FR_ALERT_09 FR_UI_01 ARY158 a mouse drags, flings and catches a wheel, and presses a number above it', async ({ browser }) => {
  const a = await wheels(browser, { viewport: { width: 1440, height: 900 } });
  const hour = await a.wheel(0), minute = await a.wheel(1);
  await a.page.mouse.click(hour.x, hour.y - 31);
  await a.rest();
  expect(await a.times()).toEqual(['22:07', '23:52']);
  await a.page.mouse.move(minute.x, minute.y);
  await a.page.mouse.down();
  for (let i = 1; i <= 6; i++) { await a.page.mouse.move(minute.x, minute.y - 18 * i); await a.page.waitForTimeout(8); }
  await a.page.mouse.up();
  const released = (await a.rows())[1];
  await a.page.waitForTimeout(250);
  await a.page.mouse.down();
  const caught = (await a.rows())[1];
  expect(caught).toBeGreaterThan(released + 1);
  await a.page.waitForTimeout(150);
  expect((await a.rows())[1]).toBe(caught);
  await a.page.mouse.up();
  await a.rest();
  expect((await a.rows())[1]).toBe(Math.round(caught));
  await expect(a.page.locator('.cal-long')).toHaveText('1 h 45 min');
  await a.close();
});

test('FR_ALERT_09 FR_UI_01 ARY158 a mouse wheel over a wheel turns it and leaves the dialog where it is', async ({ browser }) => {
  const a = await wheels(browser, { viewport: { width: 1440, height: 400 } });
  const end = await a.wheel(2);
  await a.page.mouse.move(end.x, end.y);
  await a.page.mouse.wheel(0, 100);
  await a.rest();
  expect(await a.times()).toEqual(['23:07', '01:52']);
  await a.page.locator('.wheel').nth(2).evaluate(async (on) => {
    for (const deltaY of [-3, -12, -25, -18, -6]) { on.dispatchEvent(new WheelEvent('wheel', { deltaY, bubbles: true, cancelable: true })); await new Promise(requestAnimationFrame); }
  });
  await a.rest();
  expect(await a.times()).toEqual(['23:07', '23:52']);
  expect(await a.page.evaluate(() => [scrollY, ...[...document.querySelectorAll('.modal, .cal-pop')].map((e) => e.scrollTop)])).toEqual([0, 0, 0]);
  await a.close();
});

test('FR_ALERT_09 FR_UI_01 ARY158 a mouse press on a time selects it for typing and shows the wheels', async ({ browser }) => {
  const a = await wheels(browser, { viewport: { width: 1440, height: 900 } }, 'alerts.mwcalendar');
  await a.page.locator('#mw-ends-time').click();
  await expect(a.page.locator('.wheels')).toBeVisible();
  await expect(a.page.locator('.cal-months')).toBeHidden();
  await a.page.waitForTimeout(60);
  await a.page.keyboard.type('1745');
  expect(await a.times()).toEqual(['15:00', '17:45']);
  await a.page.locator('.cal-pop [data-step=s]').click();
  await expect(a.page.locator('.wheels')).toBeHidden();
  await expect(a.page.locator('.cal-months')).toBeVisible();
  await a.close();
});

test('FR_ALERT_09 FR_UI_01 ARY158 with reduced motion a wheel stops where the finger lets go', async ({ browser }) => {
  const a = await wheels(browser, { viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' });
  const minute = await a.wheel(1);
  await a.page.mouse.move(minute.x, minute.y);
  await a.page.mouse.down();
  for (let i = 1; i <= 6; i++) await a.page.mouse.move(minute.x, minute.y - 15 * i);
  const held = (await a.rows())[1];
  await a.page.mouse.up();
  expect((await a.rows())[1]).toBe(Math.round(held));
  await a.close();
});

test('FR_ALERT_09 FR_UI_01 ARY158 a finger flings a wheel, and the page stays', async ({ browser, browserName }) => {
  test.skip(browserName !== 'chromium', 'touch events are sent through the protocol of Chromium');
  const a = await wheels(browser, { ...phone, isMobile: true });
  const swipe = await finger(a.page);
  const minute = await a.wheel(1), hour = await a.wheel(0), end = await a.wheel(2);
  const places = () => a.page.evaluate(() => [scrollY, visualViewport!.offsetTop, ...[...document.querySelectorAll('.modal, .m-scroll, .cal-pop')].map((e) => e.scrollTop)]);
  const before = await places();
  await swipe(minute.x, minute.y, 0, -90);
  const released = (await a.rows())[1];
  await a.page.waitForTimeout(200);
  expect((await a.rows())[1]).toBeGreaterThan(released + 1);
  await a.rest();
  await expect(a.page.locator('.cal-long')).toHaveText('1 h 45 min');
  await swipe(hour.x, hour.y, 60, 88, 120);
  await a.rest();
  expect((await a.times())[0]).toMatch(/^21:/);
  await swipe(end.x, end.y, 0, 300);
  await a.page.waitForTimeout(100);
  await a.page.locator('[data-done]').tap();
  await expect(a.page.locator('.cal-pop')).toHaveCount(0);
  expect(await places()).toEqual(before.slice(0, 4));
  await a.close();
});

test('FR_ALERT_09 FR_UI_01 ARY158 the first tap on a time opens the wheels, the second types, and so does a tap on the number in the band', async ({ browser, browserName }) => {
  test.skip(browserName === 'firefox', 'Playwright gives Firefox no touch screen');
  const a = await wheels(browser, phone, 'alerts.mwcalendar');
  const active = () => a.page.evaluate(() => document.activeElement!.id || document.activeElement!.getAttribute('aria-label'));
  for (const [tapped, found] of [['starts', 'Starts, hour'], ['starts', 'mw-starts-time'], ['ends', 'Ends, hour'], ['ends', 'mw-ends-time'], ['starts', 'Starts, hour']]) {
    await a.page.locator(`#mw-${tapped}-time`).tap();
    expect(await active()).toBe(found);
  }
  const { x, y } = await a.wheel(3);
  await a.page.touchscreen.tap(x, y + 44);
  await a.rest();
  expect(await active()).toBe('Ends, minute');
  expect(await a.times()).toEqual(['15:00', '16:01']);
  await a.page.touchscreen.tap(x, y);
  expect(await active()).toBe('mw-ends-time');
  await a.close();
});

for (const [width, height, touch] of [[320, 568, true], [360, 740, true], [390, 664, true], [768, 1024, true], [844, 390, true], [720, 450, false], [1440, 900, false]] as const) {
  test(`FR_ALERT_09 FR_UI_01 ARY158 at ${width} x ${height} the wheels and Done fit without scrolling`, async ({ browser }) => {
    const a = await wheels(browser, { viewport: { width, height }, hasTouch: touch });
    const seen = await a.page.evaluate(() => {
      const pop = document.querySelector('.cal-pop')!, box = (e: Element) => e.getBoundingClientRect(), { left, right, top, bottom } = box(pop);
      const touched = [...pop.querySelectorAll('.wheel, .cal-end > *, [data-done]')].map(box);
      return { left, right, top, bottom, hidden: pop.scrollHeight - pop.clientHeight, sides: document.documentElement.scrollWidth - innerWidth, least: Math.min(...touched.flatMap((b) => [b.width, b.height])), low: Math.max(...touched.map((b) => b.bottom)), covers: top < box(document.querySelector('#mw-range')!).bottom, quiet: document.querySelector('#mw-range')!.hasAttribute('data-under') };
    });
    expect(seen.left).toBeGreaterThanOrEqual(0);
    expect(seen.right).toBeLessThanOrEqual(width);
    expect(seen.top).toBeGreaterThanOrEqual(0);
    expect(seen.bottom).toBeLessThanOrEqual(height);
    expect([seen.hidden, seen.sides]).toEqual([0, 0]);
    expect(seen.low).toBeLessThan(height);
    expect(seen.quiet).toBe(seen.covers);
    if (touch) expect(seen.least).toBeGreaterThanOrEqual(44);
    await a.close();
  });
}
