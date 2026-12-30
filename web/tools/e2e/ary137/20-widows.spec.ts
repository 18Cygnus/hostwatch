import { expect, open, test } from './app';

test('ARY137_20 running text avoids a last line of one word and nowrap text stays on one line', async ({ page, origin }) => {
  await open(page, origin, 'alerts.heartbeat', 390, 844);
  const wraps = await page.locator('#view p').evaluateAll((all) => all.map((p) => getComputedStyle(p).textWrapStyle));
  expect(wraps.length).toBeGreaterThan(0);
  expect(new Set(wraps)).toEqual(new Set(['pretty']));
  const kept = await page.evaluate(() => {
    const line = document.createElement('p');
    line.className = 'mu';
    line.style.whiteSpace = 'nowrap';
    const sheet = new CSSStyleSheet();
    sheet.replaceSync('.ary137-keep{white-space:nowrap}');
    document.adoptedStyleSheets = [sheet];
    const other = document.createElement('p');
    other.className = 'mu ary137-keep';
    document.getElementById('view')!.append(line, other);
    return getComputedStyle(other).textWrapMode;
  });
  expect(kept).toBe('nowrap');
});
