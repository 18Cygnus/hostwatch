import { expect, open, test } from './app';
import type { Locator } from '@playwright/test';

const look = (box: Locator) => box.evaluate((e) => {
  const style = getComputedStyle(e), probe = document.createElement('i');
  probe.style.background = 'var(--accent)';
  document.body.append(probe);
  const accent = getComputedStyle(probe).backgroundColor;
  probe.remove();
  return { appearance: style.appearance, width: style.width, height: style.height, radius: style.borderTopLeftRadius, accented: style.backgroundColor === accent };
});

const drawn = { appearance: 'none', width: '16px', height: '16px', radius: '5px' };

test('ARY137_2 one checkbox in the app and in setup, in the accent colour', async ({ page, origin }) => {
  await open(page, origin, 'alerts.maintenance');
  await page.locator('[data-act=winedit]').first().click();
  const box = page.getByRole('checkbox', { name: 'Switched on' });
  await box.check();
  expect(await look(box)).toEqual({ ...drawn, accented: true });
  await box.focus();
  await page.keyboard.press('Space');
  await expect(box).not.toBeChecked();
  expect(await look(box)).toEqual({ ...drawn, accented: false });
  expect(await box.evaluate((e) => getComputedStyle(e).outlineStyle)).toBe('solid');
  await box.evaluate((e: HTMLInputElement) => { e.disabled = true; });
  expect(Number(await box.evaluate((e) => getComputedStyle(e).opacity))).toBeLessThan(1);
  await page.emulateMedia({ forcedColors: 'active' });
  expect((await look(box)).appearance).toBe('auto');
  await page.emulateMedia({ forcedColors: 'none' });
  await open(page, origin, 'setup.recovery');
  const saved = page.locator('.gate [type=checkbox]');
  await page.locator('.gate .m-chk').hover();
  await page.mouse.down();
  expect(await saved.evaluate((e) => getComputedStyle(e).backgroundImage)).toContain('linear-gradient');
  await page.mouse.up();
  await saved.check();
  expect(await look(saved)).toEqual({ ...drawn, accented: true });
});

test.describe('on touch', () => {
  test.use({ hasTouch: true, isMobile: true });

  test('ARY137_2 the label around a checkbox is still 44 px', async ({ page, origin }) => {
    await open(page, origin, 'setup.recovery', 390, 844);
    expect((await page.locator('.gate .m-chk').boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await page.locator('.gate .m-chk').tap();
    await expect(page.locator('.gate [type=checkbox]')).toBeChecked();
  });
});
