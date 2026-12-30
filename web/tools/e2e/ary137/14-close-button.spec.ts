import { expect, open, test } from './app';

for (const [state, opener] of [['alerts.heartbeat', '[data-act=hbedit]'], ['overview.mixed', '[data-act=addhost]'], ['alerts.quiet', '[data-act=qedit]'], ['users.team', '[data-act=invite]']]) {
  test(`ARY137_14 the close button of ${opener} keeps its 26 px and ends at the right edge`, async ({ page, origin }) => {
    await open(page, origin, state, 390, 844);
    await page.locator(opener).filter({ visible: true }).first().click();
    const close = page.locator('.modal .m-head .tw-x');
    expect((await close.boundingBox())!.width).toBe(26);
    const off = await close.evaluate((button) => {
      const lines = button.querySelector('path')!.getBoundingClientRect(), head = button.closest('.m-head')!.getBoundingClientRect();
      return Math.abs(head.right - lines.right);
    });
    expect(off).toBeLessThanOrEqual(1);
  });
}
