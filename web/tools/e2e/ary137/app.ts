import { expect, test as base, type Page } from '@playwright/test';

export { expect };

export const test = base.extend<{}, { origin: string }>({
  origin: [async ({}, use) => {
    const { serve } = await import('../../play/serve.mjs');
    const server = await serve({ port: 0 });
    await use(`http://127.0.0.1:${(server.address() as { port: number }).port}`);
    server.closeAllConnections();
    server.close();
  }, { scope: 'worker' }],
});

export async function open(page: Page, origin: string, state: string, width = 1440, height = 900) {
  await page.setViewportSize({ width, height });
  await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
  await page.goto(`${origin}/app.html?still&state=${state}`);
  await expect(page.locator('#view > *, #gate .gate-card').filter({ visible: true }).first()).toBeAttached();
  await page.addStyleTag({ content: '.play-mark{display:none!important}' });
  await page.evaluate(() => document.fonts.ready);
}
