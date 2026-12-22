import { expect, test, type Page } from '@playwright/test';
import { dom, errors, prepare, targets, visit, type Target } from './app';

const phone = { width: 390, height: 844 };
const frameDependent = /(color|box-shadow)$|^BUTTON\..*\bbtn\b.* transform$|^(SPAN\.chev|svg\.sp) (opacity|transform)$/;
const flows: { route: string; steps: string[]; viewport?: typeof phone }[] = [
  { route: 'overview', steps: ['key Control+k', 'type uptime', 'key Enter'] },
  { route: 'overview', steps: ['key Control+k', 'key Escape'] },
  { route: 'overview', steps: ['key Control+k', 'type logo colorway', 'key Enter'] },
  { route: 'overview', steps: ['[data-act=addhost]', '#ah-seg [data-m=docker]', '#ah-grp', 'key ArrowDown', 'key Enter', '#ah-sim'] },
  { route: 'overview', steps: ['[data-act=open][data-arg=db-primary], tr.row[data-arg=db-primary], [data-arg=db-primary]', '[data-act=range][data-arg="7d"]', '[data-act=close]'] },
  { route: 'overview', steps: ['[data-act=sort][data-arg=cpu]', '[data-act=scope][data-arg=Edge]', '[data-act=side]', '[data-act=scopemenu]'] },
  { route: 'overview', steps: ['[data-act=theme]', '[data-act=theme]', '[data-act=tune]', '[data-act=setscheme][data-arg=gruvbox]', '[data-act=tunetab][data-arg=navigation]', '[data-act=tunehost][data-arg="1"]', '[data-act=tunetab][data-arg=appearance]', '.tune [data-act=setlogocolour][data-arg=colorway]'] },
  { route: 'overview', steps: ['[data-act=cyclestate]', '[data-act=cyclestate]', '[data-act=cyclestate]', '[data-act=cyclestate]', '[data-act=livepause]'] },
  { route: 'overview/db-primary', steps: ['[data-act=restartpop]', '[data-act=restartcancel]', '[data-act=restartpop]', '[data-act=restartgo]'] },
  { route: 'overview/db-primary', steps: ['[data-act=ssh]', '[data-act=chartalert]', 'key Escape'] },
  { route: 'incidents', steps: ['[data-act=move][data-arg=ack]', '[data-act=incmute]', '[data-act=check]', '[data-act=incrule]'] },
  { route: 'uptime', steps: ['[data-act=newcheck]', 'key Escape', '[data-act=ucheck]', '[data-act=urun]', '[data-act=upause]', '[data-act=uedit]'] },
  { route: 'logs', steps: ['[data-act=llive]', '[data-act=lsrcpop]', '[data-act=lsrc]', 'key Escape', '[data-act=llevel][data-arg=error]', '[data-act=lrange][data-arg="24h"]'] },
  { route: 'alerts', steps: ['[data-act=newrule]', 'key Escape', '[data-act=aedit]', 'key Escape', '[data-act=adup]', 'key Escape', '[data-act=alogpick]'] },
  { route: 'alerts', steps: ['[data-act=amenu]', '[data-act=amute]', '[data-act=atab][data-arg=maintenance]', '[data-act=aunmute]', '[data-act=atab][data-arg=rules]', '[data-act=atoggle]', '[data-act=asupp]', '[data-act=aquiet]'] },
  { route: 'alerts', steps: ['[data-act=atab][data-arg=maintenance]', '[data-act=newwin]', 'key Escape', '[data-act=atab][data-arg=channels]', '[data-act=atest]', '[data-act=newchan]'] },
  { route: 'settings', steps: ['github', 'catppuccin', 'rosepine', 'tokyonight', 'gruvbox', 'solarized', 'hostwatch'].map((key) => `.settings [data-act=setscheme][data-arg=${key}]`) },
  { route: 'settings', steps: ['[data-act=setmode][data-arg=light]', '[data-act=setmode][data-arg=dark]', '[data-act=setmode][data-arg=system]', '[data-act=setlogocolour][data-arg=colorway]', '[data-act=setlogocolour][data-arg=accent]', '[data-act=sethint][data-arg="4"]'] },
  { route: 'overview', viewport: phone, steps: ['[data-act=mmore]', 'key Escape', '[data-act=nav][data-arg=incidents]', '[data-act=inc]', '[data-act=mincback]'] },
];

function record() {
  const seen: string[] = [];
  const name = (node: unknown) => (node instanceof Element ? `${node.tagName}.${node.getAttribute('class')}` : 'pseudo');
  Object.assign(window, { hwMotion: seen, hwViolations: [] as string[] });
  const interval = window.setInterval.bind(window);
  const timeout = window.setTimeout.bind(window);
  window.setInterval = ((run: TimerHandler, ms = 0) => (ms > 1000 ? 0 : interval(run, ms))) as typeof window.setInterval;
  window.setTimeout = ((run: TimerHandler, ms = 0) => (ms > 2000 ? 0 : timeout(run, ms))) as typeof window.setTimeout;
  addEventListener('securitypolicyviolation', (event) => (window as any).hwViolations.push(`${event.effectiveDirective} ${event.blockedURI}`));
  addEventListener('transitionrun', (event) => (event.target as Element).closest?.('.hostlink') || seen.push(`${name(event.target)} ${event.propertyName}`), true);
  addEventListener('animationstart', (event) => seen.push(`${name(event.target)} ${event.animationName}`), true);
  const animate = Element.prototype.animate;
  Element.prototype.animate = function (frames, options) {
    seen.push(`${name(this)} ${JSON.stringify(frames)} ${JSON.stringify(options)}`);
    return animate.call(this, frames, options);
  };
}

async function step(page: Page, action: string) {
  if (action.startsWith('key ')) await page.keyboard.press(action.slice(4));
  else if (action.startsWith('type ')) await page.keyboard.type(action.slice(5));
  else await page.locator(action).filter({ visible: true }).first().click();
  await page.mouse.move(page.viewportSize()!.width - 1, page.viewportSize()!.height / 2);
  await page.waitForTimeout(action.includes('urun') || action.includes('atest') ? 2000 : 450);
}

async function play(page: Page, target: Target, flow: (typeof flows)[number]) {
  await visit(page, target, flow.route, '');
  await page.waitForTimeout(500);
  await page.evaluate(() => (window as any).hwMotion.splice(0));
  const states = [];
  for (const action of flow.steps) {
    await step(page, action);
    states.push({ action, ...(await dom(page)) });
  }
  const motion: string[] = await page.evaluate(() => (window as any).hwMotion);
  return { states, motion: [...new Set(motion)].filter((entry) => !frameDependent.test(entry)).sort(), violations: await page.evaluate(() => (window as any).hwViolations as string[]) };
}

for (const [index, flow] of flows.entries()) {
  test(`FR_HUB_11 NFR_15 FR_HUB_09 flow ${index} ${flow.route} ${flow.steps[0]}`, async ({ page, baseURL }) => {
    if (flow.viewport) await page.setViewportSize(flow.viewport);
    await prepare(page, { 'hw-live': '0' });
    await page.addInitScript(record);
    const before = await play(page, 'prototype', flow);
    await page.evaluate(() => localStorage.clear());
    const seen = errors(page);
    const foreign: string[] = [];
    page.on('request', (request) => !request.url().startsWith(baseURL!) && !request.url().startsWith('data:') && foreign.push(request.url()));
    const after = await play(page, 'u1', flow);
    expect(after.states).toEqual(before.states);
    expect(after.motion).toEqual(before.motion);
    expect({ errors: seen, violations: after.violations, foreign }).toEqual({ errors: [], violations: [], foreign: [] });
  });
}

test('NFR_15 enforced CSP blocks an injected inline script and reports it', async ({ page }) => {
  expect((await page.request.get(targets.u1)).headers()['content-security-policy']).toContain("script-src 'self'");
  await prepare(page);
  await page.addInitScript(record);
  await visit(page, 'u1');
  await page.evaluate(() => document.body.insertAdjacentHTML('beforeend', '<img src="/none" onerror="window.pwned = true">'));
  await expect.poll(() => page.evaluate(() => (window as any).hwViolations.join())).toContain('script-src');
  expect(await page.evaluate(() => (window as any).pwned)).toBeUndefined();
});

for (const target of Object.keys(targets) as Target[]) {
  test(`FR_HUB_11 ${target}: keyboard opens and closes the palette without animation`, async ({ page }) => {
    await prepare(page);
    await visit(page, target, 'overview', '');
    await page.waitForTimeout(1500);
    for (const key of ['Control+k', 'Escape']) {
      await page.keyboard.press(key);
      expect(await page.evaluate(() => document.getAnimations().filter((a) => a.playState === 'running' && (a as any).effect.target?.closest('#cmdk-scrim')).length)).toBe(0);
    }
  });

  test(`FR_HUB_11 ${target}: the Add host height morph can be interrupted`, async ({ page }) => {
    await prepare(page, { 'hw-live': '0' });
    await visit(page, target, 'overview', '');
    await page.locator('[data-act=addhost]').click();
    await page.waitForTimeout(400);
    const code = page.locator('#ah-code');
    const height = () => code.evaluate((el) => el.getBoundingClientRect().height);
    const short = await height();
    await page.locator('#ah-seg [data-m=docker]').click();
    const [running, mid, turned] = await page.locator('#ah-seg [data-m=curl]').evaluate(
      (button, start) =>
        new Promise<number[]>((resolve) => {
          const box = document.querySelector('#ah-code')!;
          const measure = () => box.getBoundingClientRect().height;
          const tick = () => {
            const before = [box.getAnimations().length, measure()];
            if (before[1] <= start + 1) return requestAnimationFrame(tick);
            (button as HTMLElement).click();
            resolve([...before, measure()]);
          };
          tick();
        }),
      short,
    );
    expect(running).toBeGreaterThan(0);
    expect(mid).toBeGreaterThan(short + 1);
    expect(Math.abs(turned - mid)).toBeLessThan(2);
    await expect.poll(height).toBe(short);
  });
}
