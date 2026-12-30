import { expect, open, test } from './ary137/app';
import type { Page } from '@playwright/test';

const boxes = (page: Page, selector: string) => page.locator(selector).evaluateAll((all) => all.map((e) => {
  const box = e.getBoundingClientRect();
  return [Math.round(box.x * 10) / 10, Math.round(box.width * 10) / 10];
}));
const chip = (page: Page, type: string) => page.locator(`[data-act=utype][data-arg=${type}]`);

for (const width of [1440, 390, 320]) {
  test(`ARY138_1 at ${width} px a pressed type pill shows an X and no pill moves`, async ({ page, origin }) => {
    await open(page, origin, 'uptime.healthy', width);
    const rest = await boxes(page, '.chips .chip');
    expect(Math.max(...rest.map(([x, wide]) => x + wide))).toBeLessThanOrEqual(width);
    for (const type of ['HTTP', 'TCP', 'Ping']) {
      await chip(page, type).click();
      await expect(chip(page, type).locator('svg')).toBeVisible();
      expect(await boxes(page, '.chips .chip')).toEqual(rest);
      const [mark, words] = await chip(page, type).evaluate((button) => {
        const range = document.createRange();
        range.selectNodeContents([...button.childNodes].find((n) => n.nodeType === 3 && n.textContent!.trim())!);
        const pill = button.getBoundingClientRect();
        return [button.querySelector('path')!.getBoundingClientRect(), range.getBoundingClientRect()].map((r) => ({ left: r.left - pill.left, right: r.right - pill.left, after: pill.right - r.right }));
      });
      expect(mark.left).toBeGreaterThanOrEqual(9);
      expect(words.left - mark.right).toBeGreaterThanOrEqual(4.5);
      expect(words.after).toBeGreaterThanOrEqual(9);
      await expect(chip(page, type)).toHaveAccessibleName(type);
      await expect(page.getByRole('button', { name: type, exact: true, pressed: true })).toHaveCount(1);
      await expect(chip(page, type)).toHaveAttribute('title', 'Show every type');
      await chip(page, type).locator('svg').click();
      await expect(chip(page, type)).toHaveAttribute('aria-pressed', 'false');
      await expect(page.locator('.chips svg')).toHaveCount(0);
    }
  });
}

for (const theme of ['dark', 'light']) {
  test(`ARY138_1 the X reads at 3:1 or better in ${theme}`, async ({ page, origin }) => {
    await page.addInitScript((mode) => localStorage.setItem('hw-theme', mode), theme);
    await open(page, origin, 'uptime.healthy');
    await chip(page, 'HTTP').click();
    const ratio = await chip(page, 'HTTP').evaluate((button) => {
      const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
      const paint = (...colours: string[]) => {
        for (const colour of colours) { canvas.fillStyle = colour; canvas.fillRect(0, 0, 1, 1); }
        const [r, g, b] = [...canvas.getImageData(0, 0, 1, 1).data].map((v) => v / 255).map((v) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
        return 0.2126 * r + 0.7152 * g + 0.0722 * b + 0.05;
      };
      const ground = [getComputedStyle(document.body).backgroundColor, getComputedStyle(button).backgroundColor];
      const under = paint(...ground), over = paint(...ground, getComputedStyle(button.querySelector('svg')!).color);
      return Math.max(under, over) / Math.min(under, over);
    });
    expect(ratio).toBeGreaterThanOrEqual(3);
  });
}

for (const width of [1440, 390]) {
  test(`ARY138_2 at ${width} px the tab counts follow the pill, match the rows and keep their widths`, async ({ page, origin }) => {
    await open(page, origin, 'uptime.many', width);
    const tabs = page.locator('.utools .tabs button');
    const counts = () => page.locator('.utools .tabs .c').allTextContents();
    const rest = await boxes(page, '.utools .tabs button');
    const plain = await page.locator('.utools .tabs .c').evaluateAll((all) => all.map((e) => {
      const count = document.createRange();
      count.selectNodeContents(e);
      return Math.abs(e.getBoundingClientRect().width - count.getBoundingClientRect().width);
    }));
    expect(Math.max(...plain)).toBeLessThan(0.1);
    for (const type of ['HTTP', 'TCP', 'Ping', 'HTTP']) {
      if (await chip(page, type).getAttribute('aria-pressed') !== 'true') await chip(page, type).click();
      const said = await counts();
      for (let i = 0; i < 4; i++) {
        await tabs.nth(i).click();
        await expect(page.locator('.urow')).toHaveCount(Number(said[i]));
      }
      await tabs.first().click();
      expect(await counts()).toEqual(said);
      expect(await boxes(page, '.utools .tabs button')).toEqual(rest);
    }
  });
}

test('ARY138_3 a list emptied by the filters names them and one button lets go of them', async ({ page, origin }) => {
  await open(page, origin, 'uptime.healthy');
  const all = await page.locator('.urow').count();
  await page.locator('[data-act=utab][data-arg=paused]').click();
  await chip(page, 'TCP').click();
  await expect(page.locator('.ulist .u-none p')).toHaveText('No paused TCP checks.');
  await expect(page.locator('.ulist .u-none button')).toHaveCount(1);
  await page.locator('.ulist .u-none button').press('Enter');
  await expect(page.locator('.urow')).toHaveCount(all);
  await expect(page.locator('.chips [aria-pressed=true]')).toHaveCount(0);
  await expect(page.locator('[data-act=utab][data-arg=all]')).toBeFocused();
  await page.locator('[data-act=utab][data-arg=paused]').click();
  await expect(page.locator('.ulist .u-none p')).toHaveText('No paused checks.');
});
