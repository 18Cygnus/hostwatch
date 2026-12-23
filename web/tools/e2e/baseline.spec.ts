import { expect, test } from '@playwright/test';
import { prepare, routes, themes, visit } from './app';

for (const route of routes) {
  for (const theme of themes) {
    test(`FR_UI_01 U2_13 ${route} ${theme} is pixel identical to the baseline`, async ({ page, browserName }) => {
      test.skip(browserName !== 'chromium', 'the baseline in git is Chromium only');
      await prepare(page);
      await visit(page, 'u1', route, `still&theme=${theme}`);
      await expect(page).toHaveScreenshot(`${route.replace('/', '-')}-${theme}.png`);
    });
  }
}
