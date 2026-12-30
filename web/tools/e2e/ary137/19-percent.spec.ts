import { expect, open, test } from './app';

const spaced = /\d %/;

test('ARY137_19 Alert rules writes 92% like every other screen', async ({ page, origin }) => {
  await open(page, origin, 'alerts.firing');
  await expect(page.locator('#view .arow').first()).toBeVisible();
  const said = () => page.locator('#view').innerText();
  expect(await said()).not.toMatch(spaced);
  expect(await said()).toMatch(/\d%/);
  await page.locator('[data-act=newrule]').first().click();
  await page.locator('#re-th').fill('500');
  await expect(page.locator('.modal .m-ferr').filter({ visible: true }).first()).toContainText('%');
  expect(await page.locator('.modal').innerText()).not.toMatch(spaced);
});
