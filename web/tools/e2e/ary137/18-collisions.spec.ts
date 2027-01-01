import { expect, open, test } from './app';

test('ARY137_18 at 768 px every label of the uptime figures is one line', async ({ page, origin }) => {
  await open(page, origin, 'uptime.healthy', 768);
  const heights = await page.locator('.ustrip .stat .l').evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().height)));
  expect(new Set(heights).size).toBe(1);
  expect(heights[0]).toBeLessThan(20);
});

for (let minute = 0; minute < 240; minute += 20) {
  const time = new Date(Date.parse('2026-12-21T09:00:00+07:00') + minute * 60_000);
  test(`ARY137_18 the last hour of a host chart keeps 16 px from now, ${minute} minutes after 09:00`, async ({ page, origin }) => {
    await page.clock.setFixedTime(time);
    await open(page, origin, 'host.healthy', 768);
    const room = () => page.locator('.xaxis.at').evaluate((axis) => {
      const now = axis.querySelector('.now')!.getBoundingClientRect();
      const shown = [...axis.querySelectorAll('span:not(.now)')].filter((e) => getComputedStyle(e).visibility === 'visible');
      return { ticks: shown.length, gap: now.left - Math.max(...shown.map((e) => e.getBoundingClientRect().right)) };
    });
    await expect.poll(async () => (await room()).gap).toBeGreaterThanOrEqual(16);
    expect((await room()).ticks).toBeGreaterThan(2);
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect.poll(async () => (await room()).gap).toBeGreaterThanOrEqual(16);
  });
}
