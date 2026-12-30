import { expect, open, test } from './app';

test('ARY137_10 the bold word at the top of Overview is the name of the page', async ({ page, origin }) => {
  await open(page, origin, 'overview.mixed');
  await expect(page.locator('#top .crumb b')).toHaveText('Overview');
  await expect(page.locator('#top .crumb')).toContainText('All hosts');
});
