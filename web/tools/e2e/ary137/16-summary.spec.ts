import { expect, open, test } from './app';
import type { Locator } from '@playwright/test';

const arrow = (summary: Locator) => summary.evaluate((e) => {
  const before = getComputedStyle(e, '::before');
  return { native: getComputedStyle(e).listStyleType, drawn: before.maskImage !== 'none' && before.width === '14px', turn: before.rotate };
});

test('ARY137_16 every summary opens with the arrow of the dropdowns', async ({ page, origin }) => {
  await open(page, origin, 'uptime.healthy');
  await page.locator('[data-act=newcheck]').first().click();
  const more = page.locator('#nc-more summary');
  expect(await arrow(more)).toEqual({ native: 'none', drawn: true, turn: '-90deg' });
  await more.press('Enter');
  expect(await arrow(more)).toEqual({ native: 'none', drawn: true, turn: '0deg' });
  await page.emulateMedia({ forcedColors: 'active' });
  expect(await more.evaluate((e) => getComputedStyle(e, '::before').backgroundColor)).not.toBe(await more.evaluate((e) => getComputedStyle(e.closest('.modal')!).backgroundColor));
  await page.emulateMedia({ forcedColors: 'none' });
  await open(page, origin, 'hub.defaults');
  const advanced = page.locator('.hub-adv > summary');
  expect((await arrow(advanced)).drawn).toBe(true);
  const lefts = await advanced.evaluate((e) => [...e.querySelectorAll('b, :scope > span:not(.hub-changed)')].map((line) => Math.round(line.getBoundingClientRect().left + parseFloat(getComputedStyle(line).paddingLeft))));
  expect(new Set(lefts).size).toBe(1);
  await open(page, origin, 'backups.s3ok', 390, 844);
  const hung = await page.locator('#bk-rule').evaluate((e) => {
    const words = document.createRange();
    words.selectNodeContents(e);
    return { start: words.getClientRects()[0].left - e.parentElement!.getBoundingClientRect().left, lines: words.getClientRects().length };
  });
  expect(hung).toEqual({ start: 0, lines: 1 });
  for (const [state, name] of [['uptime.healthy', '#nc-more summary'], ['hub.defaults', '#hub-summary'], ['users.team', '.pp-past > summary'], ['backups.s3ok', '#bk-rule']]) {
    await open(page, origin, state);
    if (state === 'uptime.healthy') await page.locator('[data-act=newcheck]').first().click();
    const ground = await page.locator(name).evaluate((e) => {
      const before = getComputedStyle(e, '::before'), style = getComputedStyle(e);
      return { inside: parseFloat(style.paddingLeft) + parseFloat(before.marginLeft), round: style.borderTopLeftRadius };
    });
    expect(ground.inside, name).toBeGreaterThan(0);
    expect(ground.round, name).toBe('6px');
  }
});
