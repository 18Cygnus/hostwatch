import { expect, test } from '@playwright/test';

for (const width of [320, 360, 390, 768, 1440]) {
  test(`FR_ALERT_09 FR_UI_01 ARY140 at ${width} px the calendar lines up with its button, also when it opens while the drawer still slides`, async ({ browser }) => {
    const { serve } = await import('../play/serve.mjs');
    const server = await serve({ port: 0 });
    const context = await browser.newContext({ viewport: { width, height: 844 }, hasTouch: width < 1000 });
    const page = await context.newPage();
    await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
    await page.goto(`http://127.0.0.1:${(server.address() as { port: number }).port}/app.html?state=alerts.mwcalendar`);
    await page.locator('.cal-pop').waitFor();
    await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {}))));
    const [pop, button, day] = await page.evaluate(() => ['.cal-pop', '#mw-range', '.cal-grid td:has(.cal-day)'].map((s) => document.querySelector(s)!.getBoundingClientRect().toJSON()));
    expect(pop.width).toBeCloseTo(Math.min(width - 4, Math.max(328, button.width)), 0);
    expect(Math.abs(pop.left + pop.right - button.left - button.right) / 2).toBeLessThan(1);
    expect([pop.left >= 0, pop.right <= width, pop.bottom <= 844]).toEqual([true, true, true]);
    expect(day.height).toBeGreaterThanOrEqual(width < 1000 ? 44 : 32);
    expect(await page.locator('.cal-grid').count()).toBe(width < 1000 ? 1 : 2);
    if (width < 1000) expect(day.width).toBeGreaterThanOrEqual(43.9);
    await context.close();
    server.close();
  });
}
