import { expect, test, type Browser, type BrowserContextOptions } from '@playwright/test';

async function field(browser: Browser, options: BrowserContextOptions, state: string) {
  const { serve } = await import('../play/serve.mjs');
  const server = await serve({ port: 0 });
  const context = await browser.newContext({ locale: 'en-US', timezoneId: 'Asia/Jakarta', ...options });
  const page = await context.newPage();
  await page.clock.setFixedTime(new Date('2026-12-29T07:10:00Z'));
  await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
  await page.goto(`http://127.0.0.1:${(server.address() as { port: number }).port}/app.html?state=${state}`);
  await page.locator('.clock-pop').waitFor();
  await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {}))));
  const active = () => page.evaluate(() => document.activeElement!.id || document.activeElement!.getAttribute('aria-label'));
  return { page, active, close: async () => { await context.close(); server.close(); } };
}

const phone = { viewport: { width: 390, height: 664 }, hasTouch: true };
const PLACES = ['alerts.mwweekly', 'alerts.quiethours', 'backups.time'];

for (const [width, height, touch] of [[320, 568, true], [360, 740, true], [390, 664, true], [390, 844, true], [768, 1024, true], [844, 390, true], [720, 450, false], [1440, 900, false]] as const) {
  test(`FR_ALERT_09 FR_ALERT_10 FR_BACKUP_01 FR_UI_01 ARY161 at ${width} x ${height} the wheels stand beside their field and hide neither it nor Done`, async ({ browser }) => {
    for (const place of PLACES) {
      const a = await field(browser, { viewport: { width, height }, hasTouch: touch }, place);
      const seen = await a.page.evaluate(() => {
        const pop = document.querySelector('.clock-pop')!, box = (e: Element) => e.getBoundingClientRect(), own = document.querySelector<HTMLInputElement>('[data-clock][aria-controls]')!;
        const { left, right, top, bottom } = box(pop), label = box(own.labels![0]), at = box(own);
        return { left, right, top, bottom, label: label.top, field: [at.left, at.bottom], up: pop.hasAttribute('data-up'), hidden: pop.scrollHeight - pop.clientHeight, widths: [...pop.querySelectorAll('.wheel')].map((w) => box(w).width), done: box(pop.querySelector('[data-done]')!).bottom };
      });
      const where = `${place} ${JSON.stringify(seen)}`;
      expect(seen.left, where).toBeGreaterThanOrEqual(0);
      expect(seen.right, where).toBeLessThanOrEqual(width);
      expect(seen.top, where).toBeGreaterThanOrEqual(0);
      expect(seen.bottom, where).toBeLessThanOrEqual(height);
      if (seen.up) expect(seen.bottom, where).toBeLessThanOrEqual(seen.label);
      else expect(seen.top, where).toBeGreaterThan(seen.field[1]);
      expect(seen.hidden, where).toBe(0);
      expect(seen.done, where).toBeLessThan(seen.bottom);
      if (touch) expect(Math.min(...seen.widths), where).toBeGreaterThanOrEqual(44);
      await a.close();
    }
  });
}

test('FR_ALERT_10 FR_UI_01 ARY161 a finger taps between From, To and typing, and a tap outside only closes the wheels', async ({ browser, browserName }) => {
  test.skip(browserName === 'firefox', 'Playwright gives Firefox no touch screen');
  const a = await field(browser, phone, 'alerts.quiethours');
  await a.page.locator('.clock-pop [data-done]').tap();
  for (const [tapped, found] of [['start', 'From, hour'], ['start', 'q-quiet_start'], ['end', 'To, hour'], ['end', 'q-quiet_end'], ['start', 'From, hour']]) {
    await a.page.locator(`#q-quiet_${tapped}`).tap();
    expect(await a.active()).toBe(found);
  }
  const wheel = (await a.page.locator('.clock-pop .wheel').nth(2).boundingBox())!;
  await a.page.touchscreen.tap(wheel.x + wheel.width / 2, wheel.y + wheel.height / 2 + 44);
  await expect(a.page.locator('#q-quiet_end')).toHaveValue('08:00');
  const on = (await a.page.locator('#q-on').boundingBox())!;
  await a.page.touchscreen.tap(on.x + on.width / 2, on.y + on.height / 2);
  await expect(a.page.locator('.clock-pop')).toHaveCount(0);
  await expect(a.page.locator('#q-on')).toBeChecked();
  await expect(a.page.locator('#q-quiet_end')).toHaveValue('08:00');
  await a.page.touchscreen.tap(on.x + on.width / 2, on.y + on.height / 2);
  await expect(a.page.locator('#q-on')).not.toBeChecked();
  await a.close();
});

test('FR_ALERT_10 FR_UI_01 ARY161 a tap on a button under the wheels never presses it, also where a time field lies behind it', async ({ browser, browserName }) => {
  test.skip(browserName === 'firefox', 'Playwright gives Firefox no touch screen');
  const a = await field(browser, { viewport: { width: 844, height: 390 }, hasTouch: true }, 'alerts.quiethours');
  const cancel = (await a.page.locator('#q-cancel').boundingBox())!, digest = (await a.page.locator('#q-digest_time').boundingBox())!;
  expect(digest.y + digest.height).toBeGreaterThan(cancel.y + 1);
  await a.page.touchscreen.tap(cancel.x + cancel.width / 2, cancel.y + 1);
  await expect(a.page.locator('.clock-pop')).toHaveCount(0);
  await a.page.waitForTimeout(400);
  await expect(a.page.locator('#q-cancel')).toBeVisible();
  await a.close();
});

test('FR_ALERT_10 FR_UI_01 ARY161 a mouse press selects the time for typing, and a second one puts the cursor', async ({ browser }) => {
  const a = await field(browser, { viewport: { width: 1440, height: 900 } }, 'alerts.quiethours');
  await a.page.locator('#q-quiet_end').click();
  await a.page.waitForTimeout(60);
  await a.page.keyboard.type('0630');
  await expect(a.page.locator('#q-quiet_end')).toHaveValue('06:30');
  await expect(a.page.locator('.clock-pop .cal-long')).toHaveText('Quiet for 7 h 23 min');
  await a.page.locator('#q-quiet_end').click();
  expect(await a.page.evaluate(() => { const { selectionStart, selectionEnd } = document.activeElement as HTMLInputElement; return selectionEnd! - selectionStart!; })).toBe(0);
  await a.page.locator('#q-digest_time').evaluate((e) => e.scrollIntoView({ block: 'nearest' }));
  await a.page.keyboard.press('Escape');
  await expect(a.page.locator('#q-quiet_end')).toHaveValue('07:00');
  await expect(a.page.locator('#q-save')).toBeVisible();
  await a.close();
});

test('FR_ALERT_09 FR_UI_01 ARY161 the wheels follow their field when the phone is turned', async ({ browser }) => {
  const a = await field(browser, phone, 'alerts.mwweekly');
  await a.page.setViewportSize({ width: 844, height: 390 });
  const gap = () => a.page.evaluate(() => {
    const own = document.querySelector<HTMLInputElement>('#mw-start')!, at = own.getBoundingClientRect(), pop = document.querySelector('.clock-pop')!.getBoundingClientRect();
    return [Math.abs(pop.left - at.left), Math.min(Math.abs(pop.top - at.bottom), Math.abs(own.labels![0].getBoundingClientRect().top - pop.bottom))];
  });
  await expect.poll(async () => Math.max(...(await gap()))).toBeLessThan(8);
  await a.close();
});
