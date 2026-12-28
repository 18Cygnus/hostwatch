import { expect, test, type Page } from '@playwright/test';
import { prepare, visit } from './app';

const widths = [641, 700, 760, 761, 768, 820, 900, 960, 1024, 1100];
const fleet = [['100', '100 paused'], ['200'], ['200'], ['200'], ['100', '%'], ['999', 'Mb/s']];

const broken = (page: Page, figures: string[][]) =>
  page.evaluate((largest) => {
    const cells = [...document.querySelectorAll<HTMLElement>('.strip .stat')];
    cells.forEach((cell, i) => {
      const [figure, unit] = largest[i] ?? [];
      const value = cell.querySelector('.v')!;
      value.querySelector('.dr')!.textContent = figure;
      value.querySelector('small')?.remove();
      if (unit) value.append(Object.assign(document.createElement('small'), { textContent: unit }));
    });
    return cells.flatMap((cell) => {
      const value = cell.querySelector('.v')!, range = document.createRange();
      range.selectNodeContents(value);
      const lines = [...range.getClientRects()].filter((r) => r.width);
      const wrapped = Math.max(...lines.map((r) => r.bottom)) - Math.min(...lines.map((r) => r.bottom)) > 14;
      const over = Math.max(...lines.map((r) => r.right)) > cell.getBoundingClientRect().right;
      return wrapped || over ? [value.textContent] : [];
    });
  }, figures);

test('FR_UI_01 ARY119 the largest figure of every KPI stays on one line from 641 to 1100 px', async ({ page }) => {
  await prepare(page);
  for (const width of widths) {
    await page.setViewportSize({ width, height: 1024 });
    await visit(page);
    expect(await broken(page, fleet), `${width} px`).toEqual([]);
  }
});

test('FR_UI_04 ARY119 the loading shape has as many columns as the figures that replace it', async ({ page }) => {
  await prepare(page);
  const columns = (selector: string) => page.locator(selector).evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(' ').length);
  for (const width of [...widths, 1101]) {
    await page.setViewportSize({ width, height: 1024 });
    await visit(page);
    const loaded = await columns('.strip');
    await visit(page, 'overview', 'still&state=loading');
    expect(await columns('.sk-strip'), `${width} px`).toBe(loaded);
  }
});
