import { expect, open, test } from './app';

test('ARY137_7 a highlighted number has the same room on both sides and its column keeps its width', async ({ page, origin }) => {
  await open(page, origin, 'overview.mixed');
  const marked = page.locator('.grid .heat:is(.h1,.h2)');
  await expect(marked.first()).toBeVisible();
  const spare = await marked.evaluateAll((all) => all.map((cell) => {
    const words = document.createRange();
    words.selectNodeContents(cell);
    return cell.getBoundingClientRect().width - words.getBoundingClientRect().width;
  }));
  for (const room of spare) expect(room).toBeCloseTo(14, 0);
  const columns = () => page.locator('.grid thead th').evaluateAll((all) => all.map((th) => th.getBoundingClientRect().width));
  const before = await columns();
  await page.locator('.grid .heat').evaluateAll((all) => all.forEach((cell) => { cell.textContent = '7%'; }));
  expect(await columns()).toEqual(before);
});
