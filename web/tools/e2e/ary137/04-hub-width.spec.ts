import { expect, open, test } from './app';

test('ARY137_4 Public URL and Time zone are both 520 px in Settings, Hub', async ({ page, origin }) => {
  await open(page, origin, 'hub.defaults');
  const widths = await Promise.all(['#hub-public_url', '#hub-timezone'].map(async (field) => (await page.locator(field).boundingBox())!.width));
  expect(widths).toEqual([520, 520]);
});
