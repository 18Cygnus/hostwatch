import { expect, test } from '@playwright/test';

test.describe('ARY133', () => {
  let origin: string, close: () => void;
  test.beforeAll(async () => {
    const { serve } = await import('../play/serve.mjs');
    const server = await serve({ port: 0 });
    origin = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    close = () => server.close();
  });
  test.afterAll(() => close());

  for (const width of [390, 1440]) {
    test(`ARY133_2 at ${width} px the copy button keeps one distance to the edges and commands break between words`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(`${origin}/app.html?still&state=setup.start`);
      await expect(page.locator('.gate-card')).toBeVisible();
      await page.evaluate("for (const command of ['docker compose logs hub', 'sudo journalctl -u hostwatch-hub --no-pager --since yesterday --lines 200']) addHTML(document.querySelector('.gate-card'), 'beforeend', commandBox(command))");
      const boxes = await page.locator('.cp').evaluateAll((all) => all.map((cp) => {
        const [box, button] = [...cp.children].map((e) => e.getBoundingClientRect());
        const words = [...cp.querySelectorAll('.w')].map((w) => w.getBoundingClientRect());
        return { lines: new Set(words.map((w) => w.top)).size, torn: words.some((w) => w.height > 20), top: button.top - box.top, right: box.right - button.right, bottom: box.bottom - button.bottom };
      }));
      expect(boxes.map((b) => b.lines > 1)).toEqual([false, true]);
      for (const { lines, torn, top, right, bottom } of boxes) {
        expect(torn).toBe(false);
        expect(top).toBeCloseTo(right, 1);
        if (lines === 1) expect(Math.abs(top - bottom)).toBeLessThan(1);
      }
    });
  }

  test('ARY133_3 the timezone list stays on screen when a keyboard takes half of it', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 600 });
    await page.goto(`${origin}/app.html?still&state=setup.admin`);
    await page.locator('#g-timezone').click();
    await page.setViewportSize({ width: 390, height: 300 });
    await expect.poll(() => page.locator('#hw-selmenu').evaluate((menu) => { const { top, bottom } = menu.getBoundingClientRect(); return top >= 0 && bottom <= innerHeight; })).toBe(true);
    await page.locator('.msel-q').fill('lond');
    await page.locator('.msel-opt:visible').click();
    await expect(page.locator('#g-timezone')).toHaveText('Europe/London');
  });
});
