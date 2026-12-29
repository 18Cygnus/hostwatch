import { expect, test, type Page } from '@playwright/test';
import { prepare, visit } from './app';

const SHRUNK = 'matrix(0.97, 0, 0, 0.97, 0, 0)';
const controls = [
  { route: 'overview', selector: '.nav-i[data-arg=settings]', touch: SHRUNK },
  { route: 'alerts', selector: '.top-acts .ghost.primary', touch: SHRUNK },
  { route: 'overview/db-primary', selector: '.hlist .host:not([aria-current=true])', touch: 'none' },
  { route: 'incidents', selector: '.tabs [data-arg=ack]', touch: 'none' },
];

async function press(page: Page, route: string, selector: string) {
  await prepare(page);
  await visit(page, route);
  const target = page.locator(selector).filter({ visible: true }).first();
  const look = () => target.evaluate((el) => ({ width: (el as HTMLElement).offsetWidth, box: JSON.stringify(el.getBoundingClientRect()), transform: getComputedStyle(el).transform, image: getComputedStyle(el).backgroundImage }));
  await target.hover();
  const rest = await look();
  await page.mouse.down();
  const held = await look();
  await page.mouse.move(0, 0);
  await page.mouse.up();
  return { rest, held };
}

test.describe('mouse, also in a narrow window', () => {
  for (const { route, selector } of [...controls, { route: 'alerts', selector: '.top-acts .primary', width: 390 }]) {
    test(`FR_UI_09 ARY135_2 ${route} ${selector} changes colour and keeps its size`, async ({ page }, info) => {
      if (info.title.includes('.top-acts .primary ')) await page.setViewportSize({ width: 390, height: 844 });
      const { rest, held } = await press(page, route, selector);
      expect(rest.image).toBe('none');
      expect(held.image).toContain('linear-gradient');
      expect(held.box).toBe(rest.box);
      expect(held.transform).toBe('none');
    });
  }
});

test.describe('touch tablet', () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 1024, height: 768 } });
  test.skip(({ browserName }) => browserName !== 'chromium', 'only Chromium emulates a coarse pointer here');
  for (const { route, selector, touch } of controls) {
    test(`FR_UI_09 ARY135_2 ${route} ${selector} is pressed as before`, async ({ page }) => {
      const { held } = await press(page, route, selector);
      expect(await page.evaluate(() => matchMedia('(hover:none) and (pointer:coarse)').matches)).toBe(true);
      expect(held.image).toBe('none');
      expect(held.transform).toBe(touch);
    });
  }
});
