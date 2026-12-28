import { expect, test } from '@playwright/test';
import { errors, prepare, themes, visit } from './app';

const phone = { width: 390, height: 844 };
const tablet = { width: 800, height: 900 };
const loads: { hash?: string; query?: string; storage?: Record<string, string>; viewport?: typeof phone }[] = [
  ...['worst', 'one', 'empty', 'many'].flatMap((data) => ['overview', 'uptime', 'logs'].map((hash) => ({ hash, query: `still&data=${data}` }))),
  ...['loading', 'stale', 'offline'].map((state) => ({ query: `still&state=${state}` })),
  { query: 'still&tune=1' },
  { query: 'still&hover=db-primary&hint=4' },
  { query: 'still&logo=orbit&logo-colour=teal&scheme=gruvbox&theme=light' },
  { storage: { 'hw-logo-colour': 'colorway', 'hw-scheme': 'rosepine' } },
  { storage: { 'hw-tune': '1', 'hw-side': 'collapsed', 'hw-mode': 'light', 'hw-scheme': 'solarized', 'hw-live': '0', 'hw-logo': 'tall-w', 'hw-tune-corner': 'tl' } },
  { hash: 'alerts/disk' },
  { hash: 'uptime/storefront' },
  { hash: 'incidents/inc-2' },
  { hash: 'nowhere' },
  { viewport: phone },
  { hash: 'incidents/inc-1', viewport: phone },
  { viewport: tablet },
];

for (const { hash = 'overview', query = 'still', storage = {}, viewport } of loads) {
  test(`FR_HUB_11 ${hash} ?${query} ${JSON.stringify(storage)} ${viewport?.width ?? ''} loads without errors`, async ({ page }) => {
    if (viewport) await page.setViewportSize(viewport);
    await prepare(page, storage);
    const seen = errors(page);
    await visit(page, hash, query);
    await page.waitForTimeout(300);
    expect(seen).toEqual([]);
  });
}

function sampleTheme() {
  const frames: string[] = ((window as any).hwFrames = []);
  const tick = () => {
    const root = document.documentElement;
    frames.push(`${root.dataset.theme} ${getComputedStyle(root).getPropertyValue('--bg').trim()}`);
    if (frames.length < 90) requestAnimationFrame(tick);
  };
  requestAnimationFrame(tick);
}

for (const [mode, other, expected] of [['light', 'dark', 'light #f6f6f7'], ['dark', 'light', 'dark #0b0d10']] as const) {
  test(`NFR_15 saved ${mode} theme has no flash on a slow network`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: other });
    await prepare(page, { 'hw-mode': mode });
    await page.route(/\.(css|js|woff2)$/, async (route) => {
      await new Promise((resolve) => setTimeout(resolve, 300));
      await route.fallback();
    });
    await page.addInitScript(sampleTheme);
    await visit(page, 'overview', '');
    await page.waitForFunction(() => (window as any).hwFrames.length === 90);
    const frames: string[] = await page.evaluate(() => (window as any).hwFrames);
    expect(frames.filter((frame) => !frame.startsWith('undefined') && !frame.endsWith(' ') && frame !== expected)).toEqual([]);
    expect(frames).toContain(expected);
  });
}

test('NFR_15 the flash probe catches a theme script that runs late', async ({ page }) => {
  await prepare(page, { 'hw-mode': 'light' });
  await page.route('**/js/theme-boot.js', (route) => route.fulfill({ contentType: 'text/javascript', body: '' }));
  await page.addInitScript(sampleTheme);
  await page.goto('/index.html');
  await page.waitForFunction(() => (window as any).hwFrames.length === 90);
  expect(await page.evaluate(() => (window as any).hwFrames as string[])).toContain('dark #0b0d10');
});

const chosen: Record<string, Record<string, string>> = { 'hostwatch light': { '#8b8d98': '#666872', '#0d9488': '#0f766e', '#b9530a': '#a94c09' }, 'hostwatch dark': { '#646a73': '#848b95' }, 'solarized light': { '#586e75': '#566c73' } };

test('NFR_15 the seven colorways compute to the prototype values, but for the chosen text colours, in both modes', async ({ page }) => {
  await prepare(page);
  const read = () =>
    page.evaluate((modes) => {
      const root = document.documentElement;
      return Object.keys((window as any).SCHEMES).flatMap((scheme) =>
        modes.map((mode) => {
          Object.assign(root.dataset, { scheme, theme: mode });
          const style = getComputedStyle(root);
          const tokens = (window as any).TOKEN_KEYS.map((key: string) => style.getPropertyValue(`--${key}`).trim());
          return [scheme, mode, ...tokens, getComputedStyle(document.body).backgroundColor, getComputedStyle(document.querySelector('.side')!).backgroundColor];
        }),
      );
    }, themes);
  await page.goto('/prototype/app.html?still');
  await page.evaluate(() => document.fonts.ready);
  const prototype = await read();
  await visit(page);
  expect(prototype).toHaveLength(14);
  expect(await read()).toEqual(prototype.map((row) => row.map((value) => chosen[`${row[0]} ${row[1]}`]?.[value] ?? value)));
});

for (const preload of [true, false]) {
  const title = preload ? 'layout stays within 2px once rows show on a slow network' : 'the layout probe catches missing font preloads';
  test(`FR_HUB_11 ${title}`, async ({ page }) => {
    await prepare(page);
    if (!preload)
      await page.route(/\/index\.html/, async (route) => {
        const response = await route.fetch();
        await route.fulfill({ response, body: (await response.text()).replace(/<link rel="preload".*\n/g, '') });
      });
    await page.route(/\.(css|woff2)$/, async (route) => {
      await new Promise((resolve) => setTimeout(resolve, route.request().url().endsWith('.css') ? 1500 : 1000));
      await route.fallback();
    });
    await page.addInitScript(() => {
      const frames: number[][] = [];
      let shown = 0;
      const tick = () => {
        if (document.querySelector('tr.row')) {
          shown ||= performance.now();
          const boxes = [...document.querySelectorAll('aside.side, main, tr.row, th, .side button')].flatMap((el) => {
            const box = el.getBoundingClientRect();
            return [box.x, box.y, box.width, box.height].map(Math.round);
          });
          if (performance.now() - shown > 200) frames.push(boxes);
          if (performance.now() - shown > 2000) return Object.assign(window, { hwFrames: frames });
        }
        requestAnimationFrame(tick);
      };
      requestAnimationFrame(tick);
    });
    await visit(page);
    await page.waitForFunction(() => (window as any).hwFrames);
    const frames: number[][] = await page.evaluate(() => (window as any).hwFrames);
    const moved = Math.max(...frames.slice(1).flatMap((boxes, i) => boxes.map((value, j) => Math.abs(value - (frames[i][j] ?? value)))));
    if (preload) expect(moved).toBeLessThanOrEqual(2);
    else expect(moved).toBeGreaterThan(2);
  });
}
