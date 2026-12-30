import { expect, open, test } from './app';

for (const width of [1440, 1024, 768]) {
  test(`ARY137_13 at ${width} px the two numbers under More options stand level`, async ({ page, origin }) => {
    await open(page, origin, 'uptime.healthy', width);
    await page.locator('[data-act=newcheck]').first().click();
    await page.locator('#nc-more summary').click();
    await expect(page.locator('label[for=nc-retries]')).toHaveText('Extra tries before failing');
    const [timeout, retries] = await Promise.all(['#nc-timeout', '#nc-retries'].map(async (field) => (await page.locator(field).boundingBox())!));
    expect(retries.y).toBe(timeout.y);
  });
}
