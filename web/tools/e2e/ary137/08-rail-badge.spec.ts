import { expect, open, test } from './app';

test('ARY137_8 the Incidents count of the folded sidebar sits on its own button', async ({ page, origin }) => {
  await open(page, origin, 'overview.mixed', 768);
  const item = (await page.locator('.nav-i[data-arg=incidents]').boundingBox())!;
  const badge = (await page.locator('.nav-i[data-arg=incidents] .badge').boundingBox())!;
  expect(badge.y).toBeGreaterThanOrEqual(item.y);
  expect(badge.x + badge.width).toBeLessThanOrEqual(item.x + item.width);
});
