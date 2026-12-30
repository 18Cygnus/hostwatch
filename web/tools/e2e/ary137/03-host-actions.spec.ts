import { expect, open, test } from './app';

for (const width of [1024, 768, 390, 360]) {
  test(`ARY137_3 at ${width} px the range stands alone and the four host buttons share one row`, async ({ page, origin }) => {
    await open(page, origin, 'host.healthy', width);
    const row = page.locator('.dhead .actions > .btn, .dhead .amute-wrap > .btn');
    await expect(row).toHaveCount(4);
    expect(new Set(await row.evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().top)))).size).toBe(1);
    const range = (await page.locator('.dhead .actions > .seg').boundingBox())!;
    const mute = page.locator('.dhead .amute-wrap > .btn');
    const button = (await mute.boundingBox())!;
    expect(button.y - range.y - range.height).toBeCloseTo(8, 0);
    await mute.click();
    const menu = (await page.locator('.dhead .amenu').boundingBox())!;
    expect(menu.y - button.y - button.height).toBeLessThan(7);
    expect(await page.locator('#view .detail').evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(0);
  });
}
