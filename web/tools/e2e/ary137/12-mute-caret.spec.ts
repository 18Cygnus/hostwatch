import { expect, open, test } from './app';

test('ARY137_12 the arrow of Mute stands as far from the word in Incidents as on a host', async ({ page, origin }) => {
  const gap = () => page.locator('.amute-wrap[data-for] > .btn').first().evaluate((button) => {
    const words = document.createRange();
    words.selectNodeContents(button.firstChild!);
    return button.querySelector('svg')!.getBoundingClientRect().left - words.getBoundingClientRect().right;
  });
  await open(page, origin, 'host.healthy');
  const onHost = await gap();
  await open(page, origin, 'incidents.new');
  expect(await gap()).toBeCloseTo(onHost, 0);
});
