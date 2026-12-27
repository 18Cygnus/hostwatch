import { expect, test } from '@playwright/test';

const WIDTHS = [390, 1440];
const WAITING_FOR_U9A = ['color-contrast'];
const AT_ONCE = 4;

test('@axe FR_UI_09 every state of the playground at 390 and 1440 px', async ({ browser }) => {
  test.setTimeout(9 * 60_000);
  const { STATES, BANNERS } = await import('../play/states.mjs');
  const { serve } = await import('../play/serve.mjs');
  const server = await serve({ port: 0 });
  const origin = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  const states = Object.entries(STATES).flatMap(([screen, entries]) =>
    Object.entries(entries as Record<string, { shows: RegExp }>).map(([id, entry]) => ({ name: `${screen}.${id}`, query: `state=${screen}.${id}`, hash: '', shows: entry.shows })));
  const banners = Object.entries(BANNERS as Record<string, { shows: RegExp }>).map(([id, entry]) => ({ name: `banner.${id}`, query: `banner=${id}`, hash: '#/overview', shows: entry.shows }));
  const queue = [...states, ...banners].flatMap((state) => WIDTHS.map((width) => ({ ...state, width })));
  const found: string[] = [];

  const look = async () => {
    for (let next = queue.shift(); next; next = queue.shift()) {
      const context = await browser.newContext({ baseURL: origin, viewport: { width: next.width, height: 900 }, locale: 'en-US', timezoneId: 'Asia/Jakarta', reducedMotion: 'reduce' });
      const page = await context.newPage();
      const where = `${next.name} ${next.width}px`;
      page.on('pageerror', (error) => found.push(`${where}: pageerror ${error.message}`));
      await page.clock.setSystemTime(new Date(`${new Date().toISOString().slice(0, 10)}T07:00:00Z`));
      await page.addInitScript(() => localStorage.setItem('hw-tune', '0'));
      await page.goto(`/app.html?still&${next.query}${next.hash}`);
      try {
        await page.waitForFunction(([source, flags]) => new RegExp(source, flags).test(
          ['#gate:not([hidden])', '.app:not([style*=hidden]) #view', '#sysbar', '#modal-scrim:not([hidden])', '#dstate:not([hidden])', '#toasts'].map((s) => document.querySelector(s)?.textContent ?? '').join(' ').replace(/\s+/g, ' '),
        ), [next.shows.source, next.shows.flags], { timeout: 20_000 });
        await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
        const violations = await page.evaluate(async () => (await (window as any).axe.run({ exclude: ['.play', '.play-mark'] }, { resultTypes: ['violations'] })).violations
          .map((v: any) => ({ id: v.id, impact: v.impact, targets: v.nodes.slice(0, 3).map((n: any) => n.target.join(' ')).join(', ') })));
        for (const v of violations) if (!WAITING_FOR_U9A.includes(v.id)) found.push(`${where}: ${v.id} (${v.impact}) ${v.targets}`);
      } catch (error) {
        found.push(`${where}: ${(error as Error).message.split('\n')[0]}`);
      }
      await context.close();
    }
  };
  await Promise.all(Array.from({ length: AT_ONCE }, look));
  server.close();
  expect(found.sort()).toEqual([]);
});
