import { expect, test } from '@playwright/test';

const WIDTHS = [390, 1440];
const DIMMED = ['is-stale', 'is-offline'].map((state) => `.view.${state} :is(.strip .v,.card .val,.grid td.r,.hlist .mini,.u-resp,.hc-r .mono)`).concat('.urow[style*=opacity]').join();
const SHORT_OF_CONTRAST: { name: string; matches: string; tokens?: string[]; on?: 'bgColor'; floor: number }[] = [
  { name: 'red figures and red text', matches: '*', tokens: ['--crit'], floor: 3.2 },
  { name: 'orange text, figures and log levels', matches: '*', tokens: ['--warn', '--warn-ink'], floor: 2.7 },
  { name: 'the white number in the red badge of the phone navigation', matches: '.mnav .mbadge', tokens: ['--crit'], on: 'bgColor', floor: 3.9 },
  { name: 'a stale or offline value, and the row of a paused check', matches: `:is(${DIMMED}), :is(${DIMMED}) *`, floor: 2.2 },
  { name: 'the orange words of the incident link that only a screen reader gets', matches: '.inc-link .go-l', floor: 3.4 },
];
const AT_ONCE = 4;
const LAYERS = [
  { name: 'palette', state: 'overview.mixed', width: 1440, press: ['Control+k'], shows: /Quick Actions/ },
  { name: 'palette, nothing found', state: 'overview.mixed', width: 390, press: ['Control+k', 'z', 'z', 'z', 'z'], shows: /No matches/ },
  { name: 'More', state: 'overview.mixed', width: 390, click: ['#mnav button:last-child'], shows: /More & Controls/ },
  { name: 'scope in the rail', state: 'overview.mixed', width: 1440, press: ['['], click: ['.scope-btn'], shows: /Scope/ },
  { name: 'New check', state: 'uptime.healthy', width: 1440, click: ['#top [data-act=newcheck]'], shows: /Create check/ },
  { name: 'New rule', state: 'alerts.firing', width: 1440, click: ['#top [data-act=newrule]'], shows: /Create rule/ },
  { name: 'Edit host', state: 'host.healthy', width: 1440, click: ['[data-act=hostedit]'], shows: /Delete host/ },
  { name: 'Quiet hours', state: 'alerts.quiet', width: 390, click: ['[data-act=qedit]'], shows: /Summary at/ },
  ...[390, 1440].flatMap((width) => [['offline', /Connection lost/], ['stale', /Data last updated/]].map(([conn, shows]) => ({ name: conn as string, state: 'overview.mixed', query: `state=overview.mixed&conn=${conn}`, width, shows: shows as RegExp }))),
];

test('@axe FR_UI_09 every state of the playground at 390 and 1440 px', async ({ browser }) => {
  test.setTimeout(9 * 60_000);
  const { STATES, BANNERS } = await import('../play/states.mjs');
  const { serve } = await import('../play/serve.mjs');
  const server = await serve({ port: 0 });
  const origin = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  const states = Object.entries(STATES).flatMap(([screen, entries]) =>
    Object.entries(entries as Record<string, { shows: RegExp }>).map(([id, entry]) => ({ name: `${screen}.${id}`, query: `state=${screen}.${id}`, hash: '', shows: entry.shows })));
  const banners = Object.entries(BANNERS as Record<string, { shows: RegExp }>).map(([id, entry]) => ({ name: `banner.${id}`, query: `banner=${id}`, hash: '#/overview', shows: entry.shows }));
  const layers = LAYERS.map((layer) => ({ hash: '', query: `state=${layer.state}`, ...layer }));
  const queue: { name: string; query: string; hash: string; width: number; shows: RegExp; press?: string[]; click?: string[] }[] =
    [...[...states, ...banners].flatMap((state) => WIDTHS.map((width) => ({ ...state, width }))), ...layers];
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
        if (next.press || next.click) await page.waitForFunction(() => document.querySelector('.app:not([style*=hidden]) #view > :not(.sk-page)'));
        for (const key of next.press ?? []) await page.keyboard.press(key);
        for (const target of next.click ?? []) await page.locator(target).first().click();
        await page.waitForFunction(([source, flags]) => new RegExp(source, flags).test(
          ['#gate:not([hidden])', '.app:not([style*=hidden]) #view', '#sysbar', '#modal-scrim:not([hidden])', '#dstate:not([hidden])', '#toasts', '#cmdk-scrim', '#msheet-scrim', '.flyout[data-open]'].map((s) => document.querySelector(s)?.textContent ?? '').join(' ').replace(/\s+/g, ' '),
        ), [next.shows.source, next.shows.flags], { timeout: 20_000 });
        await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
        const violations = await page.evaluate(async (named) => {
          const root = getComputedStyle(document.documentElement);
          const excused = (node: any) => named.some(({ matches, tokens, on, floor }) => {
            const { [on ?? 'fgColor']: colour, contrastRatio } = node.any[0].data;
            return document.querySelector(node.target[0]).matches(matches) && contrastRatio >= floor
              && (!tokens || tokens.some((token) => root.getPropertyValue(token).trim().toLowerCase() === colour));
          });
          return (await (window as any).axe.run({ exclude: ['.play', '.play-mark'] }, { resultTypes: ['violations'] })).violations
            .map((v: any) => ({ id: v.id, impact: v.impact, nodes: v.id === 'color-contrast' ? v.nodes.filter((n: any) => !excused(n)) : v.nodes }))
            .filter((v: any) => v.nodes.length)
            .map((v: any) => ({ id: v.id, impact: v.impact, targets: v.nodes.slice(0, 3).map((n: any) => `${n.target.join(' ')} ${n.any[0]?.data?.fgColor ?? ''}`).join(', ') }));
        }, SHORT_OF_CONTRAST);
        for (const v of violations) found.push(`${where}: ${v.id} (${v.impact}) ${v.targets}`);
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
