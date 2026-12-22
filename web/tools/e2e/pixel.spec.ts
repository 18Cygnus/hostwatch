import { expect, test, type Page, type TestInfo } from '@playwright/test';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { prepare, routes, themes, visit } from './app';

async function settled(page: Page) {
  let previous = await page.screenshot({ animations: 'disabled', caret: 'hide' });
  await expect.poll(async () => previous.equals((previous = await page.screenshot({ animations: 'disabled', caret: 'hide' })))).toBe(true);
  return previous;
}

async function baseline(page: Page, info: TestInfo, name: string) {
  const file = info.snapshotPath(name);
  await mkdir(path.dirname(file), { recursive: true });
  await writeFile(file, await settled(page));
}

for (const route of routes) {
  for (const theme of themes) {
    test(`FR_HUB_11 ${route} ${theme} is pixel identical to the prototype`, async ({ page }, info) => {
      const name = `${route.replace('/', '-')}-${theme}.png`;
      await prepare(page);
      await visit(page, 'prototype', route, `still&theme=${theme}`);
      await baseline(page, info, name);
      await visit(page, 'u1', route, `still&theme=${theme}`);
      await expect(page).toHaveScreenshot(name);
    });
  }
}
