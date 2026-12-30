import { expect, open, test } from './app';

test('ARY137_5 the words of the tabs in Customize stand in the middle', async ({ page, origin }) => {
  await open(page, origin, 'overview.mixed');
  await page.locator('.tune-btn').click();
  const sides = await page.locator('.tune .tw-tabs button, .tune [data-act=setmode]').evaluateAll((all) => all.map((button) => {
    const words = document.createRange();
    words.selectNodeContents(button);
    const text = words.getBoundingClientRect(), box = button.getBoundingClientRect();
    return Math.abs((text.left - box.left) - (box.right - text.right));
  }));
  expect(sides.length).toBeGreaterThan(4);
  expect(Math.max(...sides)).toBeLessThan(1.5);
});
