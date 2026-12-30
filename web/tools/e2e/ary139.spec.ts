import { expect, open, test } from './ary137/app';

for (const state of ['setup.start', 'setup.nohttps']) {
  test(`ARY139 without HTTPS a press on any piece of a command in ${state} copies the whole command`, async ({ page, origin }) => {
    await page.addInitScript(() => {
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
      Object.assign(window, { copied: [] });
      addEventListener('DOMContentLoaded', () => { document.execCommand = () => (window as any).copied.push(getSelection()!.toString()) > 0; });
    });
    await open(page, origin, state, 390, 844);
    for (const command of await page.locator('.cmd').filter({ visible: true }).all()) {
      const pieces = await command.evaluate((e) => [...e.getClientRects()].map((r) => [r.right - 4, r.top + r.height / 2]));
      for (const [x, y] of pieces) {
        await page.mouse.click(x, y);
        expect(await page.evaluate(() => (window as any).copied.pop())).toBe(await command.getAttribute('data-arg'));
      }
    }
  });
}

test('ARY139 a folding sidebar moves no icon by a jump, on a server page and on a touch screen', async ({ browser, origin }) => {
  for (const touch of [false, true]) {
    const context = await browser.newContext({ hasTouch: touch, isMobile: touch, viewport: { width: 1024, height: 900 } });
    const page = await context.newPage();
    await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
    await page.goto(`${origin}/app.html?state=host.healthy`);
    const icon = page.locator('#side .nav-i[data-arg=settings] svg');
    await icon.waitFor();
    const top = () => icon.evaluate((e) => e.getBoundingClientRect().top);
    const wide = await top();
    await page.evaluate(() => {
      (document.querySelector('#side .side-tog') as HTMLElement).click();
      for (const a of document.getAnimations()) if ((a.effect as KeyframeEffect).target === document.getElementById('side')) { a.pause(); a.currentTime = 259; }
    });
    const last = await top();
    await page.evaluate(() => document.getAnimations().forEach((a) => a.finish()));
    await page.locator('#side .rail-host').waitFor();
    const rail = await top();
    expect(rail - wide).toBeGreaterThan(40);
    expect(Math.abs(rail - last)).toBeLessThan(1);
    await context.close();
  }
});
