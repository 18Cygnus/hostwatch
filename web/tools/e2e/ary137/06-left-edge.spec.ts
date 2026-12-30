import { expect, open, test } from './app';
import type { Page } from '@playwright/test';

const edges = (page: Page, parts: string[]) => page.evaluate((selectors) => Object.fromEntries(selectors.map((selector) => {
  const part = [...document.querySelectorAll(selector)].find((e) => e.getClientRects().length);
  if (!part) return [selector, null];
  const content = part.getBoundingClientRect().left + parseFloat(getComputedStyle(part).paddingLeft) - document.getElementById('view')!.getBoundingClientRect().left;
  return [selector, Math.round(content)];
})), parts);

const same = (parts: string[], edge: number) => Object.fromEntries(parts.map((part) => [part, edge]));

for (const [width, edge] of [[1440, 28], [1024, 28], [768, 20], [390, 14], [360, 14]]) {
  test(`ARY137_6 at ${width} px Uptime checks and Alert rules start ${edge} px from the left`, async ({ page, origin }) => {
    await open(page, origin, 'uptime.healthy', width);
    expect(await page.locator('.top').evaluate((e) => parseFloat(getComputedStyle(e).paddingLeft))).toBe(edge);
    const uptime = ['.utools', '.ugrp', '.urow', ...(width > 760 ? ['.uhead'] : [])];
    expect(await edges(page, uptime)).toEqual(same(uptime, edge));
    if (width !== 1440 && width !== 390) return;
    expect(Math.round((await page.locator('.strip.ustrip').boundingBox())!.x - (await page.locator('#view').boundingBox())!.x)).toBe(edge);
    await open(page, origin, 'alerts.firing', width);
    const rules = ['.astat', '.agrp', '.arow', '.apre'];
    expect(await edges(page, rules)).toEqual(same(rules, edge));
    await open(page, origin, 'alerts.heartbeat', width);
    expect(await edges(page, ['.a-page'])).toEqual(same(['.a-page'], edge));
  });

  test(`ARY137_6 at ${width} px the loading shape starts where the page does`, async ({ page, origin }) => {
    await open(page, origin, 'uptime.healthy', width);
    const shape = (route: string) => page.evaluate(`S.route = '${route}'; setHTML(document.getElementById('view'), renderSkeleton())`);
    await shape('uptime');
    expect(await edges(page, ['.sk-wrap'])).toEqual({ '.sk-wrap': edge });
    await shape('alerts');
    const parts = ['.sk-astat', ...(width > 640 ? ['.sk-chips', '.sk-alist .sk-tr'] : ['.sk-chips'])];
    expect(await edges(page, parts)).toEqual(same(parts, edge));
  });
}
