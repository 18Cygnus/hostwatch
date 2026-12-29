import { expect, open, test } from './app';
import type { Locator } from '@playwright/test';

const paint = (chip: Locator) => chip.evaluate((e) => [getComputedStyle(e).color, getComputedStyle(e).backgroundColor]);

test('ARY137_15 Soon looks the same beside a title and in the sidebar', async ({ page, origin }) => {
  await open(page, origin, 'host.healthy');
  const sidebar = await paint(page.locator('.side .nav-i[data-arg=logs] .hostchip'));
  const title = page.locator('h3 .hostchip');
  expect(await paint(title)).toEqual(sidebar);
  expect(await title.evaluate((e) => getComputedStyle(e).marginLeft)).toBe('4px');
  await open(page, origin, 'overview.mixed', 390, 844);
  await page.locator('[data-act=mmore]').click();
  expect(await paint(page.locator('.msheet .hostchip'))).toEqual(sidebar);
});
