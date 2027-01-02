import { expect, open, test } from './app';

for (const width of [390, 320]) {
  test(`ARY137_11 at ${width} px the open Settings tab is scrolled into view and the page stays`, async ({ page, origin }) => {
    await open(page, origin, 'settings.account', width);
    const tabs = page.locator('.set-nav');
    const hidden = () => tabs.evaluate((nav) => {
      const box = nav.getBoundingClientRect(), tab = nav.querySelector('[aria-pressed=true]')!.getBoundingClientRect();
      return Math.max(0, box.left - tab.left, tab.right - box.right);
    });
    await tabs.getByRole('button', { name: 'Appearance' }).evaluate((e: HTMLElement) => e.click());
    await expect(tabs.locator('[aria-pressed=true]')).toHaveText('Appearance');
    expect(await hidden()).toBeLessThan(1);
    expect(await page.evaluate(() => [scrollX, scrollY, document.getElementById('view')!.scrollLeft, document.getElementById('view')!.scrollTop])).toEqual([0, 0, 0, 0]);
    const pill = await tabs.evaluate((nav) => nav.querySelector('.pill')!.getBoundingClientRect().left - nav.querySelector('[aria-pressed=true]')!.getBoundingClientRect().left);
    expect(Math.abs(pill)).toBeLessThan(1);
    await tabs.getByRole('button', { name: 'Account' }).evaluate((e: HTMLElement) => e.click());
    expect(await hidden()).toBeLessThan(1);
  });
}

for (const [width, least] of [[390, 8], [360, 5]]) {
  test(`ARY129 at ${width} px all six Settings tabs show, with at least ${least} px at both sides of each name`, async ({ page, origin }) => {
    await open(page, origin, 'settings.account', width);
    const room = await page.locator('.set-nav').evaluate((nav) => [...nav.querySelectorAll('button')].flatMap((tab) => {
      const name = document.createRange(), box = tab.getBoundingClientRect();
      name.selectNodeContents(tab);
      return [name.getBoundingClientRect().left - box.left, box.right - name.getBoundingClientRect().right];
    }));
    expect(room).toHaveLength(12);
    expect(Math.min(...room)).toBeGreaterThanOrEqual(least);
    await expect(page.locator('.set-nav')).not.toHaveClass(/goes-/);
    expect(await page.locator('.set-nav').evaluate((nav) => nav.scrollWidth - nav.clientWidth)).toBe(0);
  });
}

test('ARY129 at 320 px the Settings tabs fade out where they go on, and never over the open one', async ({ page, origin }) => {
  await open(page, origin, 'settings.account', 320);
  const tabs = page.locator('.set-nav');
  await expect(tabs).toHaveClass(/goes-on/);
  await expect(tabs).not.toHaveClass(/goes-back/);
  expect(await tabs.evaluate((nav) => getComputedStyle(nav).maskImage)).toContain('linear-gradient');
  for (const name of ['Hub', 'Backups', 'Appearance']) {
    await tabs.getByRole('button', { name }).evaluate((e: HTMLElement) => e.click());
    await expect(tabs.locator('[aria-pressed=true]')).toHaveText(name);
    expect(await tabs.evaluate((nav) => {
      const box = nav.getBoundingClientRect(), tab = nav.querySelector('[aria-pressed=true]')!.getBoundingClientRect();
      const fade = (side: string) => nav.classList.contains(side) ? 24 : 0;
      return tab.left >= box.left + fade('goes-back') && tab.right <= box.right - fade('goes-on');
    })).toBe(true);
  }
  await expect(tabs).toHaveClass(/goes-back/);
  await expect(tabs).not.toHaveClass(/goes-on/);
});

test('ARY137_11 the highlight of a scrolled tab row leaves from the tab it was on', async ({ page, origin }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
  await page.goto(`${origin}/app.html?state=settings.account`);
  await page.locator('.set-nav').getByRole('button', { name: 'Appearance' }).click();
  await expect(page.locator('.set-nav [aria-pressed=true]')).toHaveText('Appearance');
  await page.waitForTimeout(400);
  const left = await page.locator('.set-nav').evaluate((nav) => (nav.querySelector('[aria-pressed=true]') as HTMLElement).offsetLeft);
  expect(await page.locator('.set-nav').evaluate((nav) => nav.scrollLeft)).toBeGreaterThan(0);
  await page.locator('.set-nav').getByRole('button', { name: 'Hub' }).click();
  const start = await (await page.waitForFunction(() => {
    const travel = document.querySelector('.set-nav .pill')?.getAnimations().find((a) => (a.effect as KeyframeEffect).getKeyframes()[0].transform);
    return travel && { x: new DOMMatrix((travel.effect as KeyframeEffect).getKeyframes()[0].transform as string).m41 };
  })).jsonValue().then((found) => (found as { x: number }).x);
  expect(Math.abs(start - left)).toBeLessThan(1);
});

for (const [redraw, how] of [['the same page', 'render()'], ['a changed tab row', "HS.drawn.delete(document.querySelector('.set-nav').parentElement); render()"]]) {
  test(`ARY137_11 a tab row scrolled by hand stays there when ${redraw} is drawn again`, async ({ page, origin }) => {
    await open(page, origin, 'settings.account', 320);
    const tabs = page.locator('.set-nav');
    const at = await tabs.evaluate((nav) => { nav.scrollLeft = nav.scrollWidth; return nav.scrollLeft; });
    expect(at).toBeGreaterThan(50);
    await page.evaluate(how);
    expect(await tabs.evaluate((nav) => nav.scrollLeft)).toBe(at);
  });
}
