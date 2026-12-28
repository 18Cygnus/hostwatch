import { expect, test, type Page } from '@playwright/test';
import { prepare, visit } from './app';

const widths = [641, 700, 768, 820, 841, 900, 901, 960, 1024, 1100, 1101, 1280];
const pauseOne = (page: Page) => page.evaluate(() => { (0, eval)('HOSTS[0].paused = true; render()'); });
const fill = async (page: Page) => {
  await pauseOne(page);
  await page.evaluate(() => {
    document.querySelectorAll('.strip .dr').forEach((figure, i) => { figure.textContent = ['200', '200', '200', '200', '100', '999'][i]; });
    document.querySelector('.strip .kpi-w')!.previousSibling!.textContent = '200';
  });
};

const strip = (page: Page) =>
  page.evaluate(() => {
    const cells = [...document.querySelectorAll('.strip .stat')], drawn = (el: Node) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return [...range.getClientRects()].filter((r) => r.width);
    };
    const tight = cells.filter((cell) => {
      const edge = cell.getBoundingClientRect().right, word = cell.querySelector('.kpi-w');
      const clipped = word && getComputedStyle(word).position === 'absolute' ? word.getBoundingClientRect().left : Infinity;
      return [...drawn(cell.querySelector('.l')!), ...drawn(cell.querySelector('.v')!)].some((r) => r.left < clipped && r.right > edge - 2);
    });
    const { top, height } = document.querySelector('.strip')!.getBoundingClientRect();
    return { rows: new Set(cells.map((cell) => cell.getBoundingClientRect().top)).size, tight: tight.map((cell) => cell.textContent), top, height };
  });

test('FR_UI_01 ARY119 from 641 px the six figures are one row in which the largest fit, as high as their loading shape', async ({ page }) => {
  await prepare(page);
  for (const width of widths) {
    await page.setViewportSize({ width, height: 1024 });
    await visit(page, 'overview', 'still&state=loading');
    const { y: top, height } = (await page.locator('.sk-strip').boundingBox())!;
    await visit(page);
    await fill(page);
    expect(await strip(page), `${width} px`).toEqual({ rows: 1, tight: [], top, height });
  }
});

test('FR_UI_01 ARY119 paused servers keep their word where it fits and in the title where it does not', async ({ page }) => {
  await prepare(page);
  for (const [width, word] of [[1440, true], [1024, true], [768, false], [390, true]] as const) {
    await page.setViewportSize({ width, height: 1024 });
    await visit(page);
    const hosts = page.locator('.strip .stat').first();
    await pauseOne(page);
    await expect(hosts.locator('.kpi-p')).toHaveText('1 paused');
    await expect(hosts.locator('.kpi-p')).toHaveAttribute('title', '1 paused');
    expect(await hosts.locator('.kpi-w').evaluate((el) => getComputedStyle(el).position === 'static'), `${width} px`).toBe(word);
    expect(await hosts.locator('svg').isVisible(), `${width} px`).toBe(!word);
  }
});

test('FR_UI_01 ARY119 a sidebar opened by hand on a narrow window leaves two rows of three, not six cut figures', async ({ page }) => {
  await prepare(page);
  await page.setViewportSize({ width: 700, height: 1024 });
  await visit(page);
  await page.evaluate(() => { (0, eval)('setCollapsed(false, {instant: true})'); });
  await fill(page);
  expect(await strip(page)).toMatchObject({ rows: 2, tight: [] });
});
