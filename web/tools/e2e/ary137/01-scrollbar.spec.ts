import { expect, open, test } from './app';

const scrollers = () => [...document.querySelectorAll('*')].filter((e) => {
  const style = getComputedStyle(e);
  return (/auto|scroll/.test(style.overflowY) && e.scrollHeight > e.clientHeight + 1) || (/auto|scroll/.test(style.overflowX) && e.scrollWidth > e.clientWidth + 1);
}).map((e) => `${e.tagName}.${e.className} ${getComputedStyle(e).scrollbarWidth}`);

test('ARY137_1 every box that scrolls has a thin scrollbar on a clear track', async ({ page, origin }) => {
  await open(page, origin, 'uptime.healthy', 1440, 600);
  await page.locator('[data-act=newcheck]').first().click();
  await page.locator('#nc-more summary').click();
  const found = await page.evaluate(scrollers);
  expect(found.length).toBeGreaterThan(1);
  expect(found.filter((line) => !/ (thin|none)$/.test(line))).toEqual([]);
  const colour = await page.locator('.modal').evaluate((e) => getComputedStyle(e).scrollbarColor);
  expect(colour).toMatch(/(rgba\(0, 0, 0, 0\)|transparent)$/);
  await open(page, origin, 'settings.account', 390);
  expect(await page.locator('.set-nav').evaluate((e) => getComputedStyle(e).scrollbarWidth)).toBe('none');
});
