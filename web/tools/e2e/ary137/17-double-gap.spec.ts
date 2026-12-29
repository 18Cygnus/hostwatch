import { expect, open, test } from './app';

test('ARY137_17 Events today starts level with the card beside it', async ({ page, origin }) => {
  await open(page, origin, 'host.healthy');
  const starts = await page.locator('.two .panel').evaluateAll((all) => all.map((panel) => {
    const first = panel.querySelector('h3 + *')!;
    return Math.round((first.querySelector('.ev') ?? first).getBoundingClientRect().top - panel.getBoundingClientRect().top);
  }));
  expect(starts).toHaveLength(2);
  expect(starts[1]).toBe(starts[0]);
});

test('ARY137_17 Edit host has one gap where its empty notice is', async ({ page, origin }) => {
  await open(page, origin, 'host.healthy');
  await page.locator('.dhead [data-act=hostedit]').click();
  const leaving = page.locator('#he-leaving');
  await expect(leaving).toBeEmpty();
  const gap = await leaving.evaluate((e) => {
    let above = e.previousElementSibling!, below = e.nextElementSibling!;
    return below.getBoundingClientRect().top - above.getBoundingClientRect().bottom;
  });
  expect(gap).toBeCloseTo(14, 0);
  await expect(leaving).toHaveAttribute('role', 'status');
  expect(await leaving.evaluate((e) => getComputedStyle(e).display)).not.toBe('none');
});
