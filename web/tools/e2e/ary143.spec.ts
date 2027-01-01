import { expect, test, type Browser, type Page } from '@playwright/test';

const PHONES = [[414, 896], [390, 844], [375, 667]] as const;
const TABLETS = [[768, 1024], [1024, 768]] as const;
const SAFE = { top: '48px', bottom: '34px', left: '0px', right: '0px' };

const DIALOGS: [name: string, hash: string, open: string, ready: string][] = [
  ['add host', 'overview', 'openAddHost()', '#ah-create:enabled'],
  ['edit host', 'overview', "openHostEdit('hst_web-1')", '#he-name'],
  ['add channel', 'alerts', 'openHubChannel()', '#ch-cancel'],
  ['edit channel', 'alerts', "openHubChannel('chn_phone')", '#ch-cancel'],
  ['new rule', 'alerts', 'openHubRule()', '#re-cancel'],
  ['new check', 'uptime', 'openHubCheck()', '#nc-cancel'],
  ['edit check', 'uptime', "openHubCheck('chk_api')", '#nc-cancel'],
  ['maintenance window', 'alerts', 'openHubWindow()', '#mw-save'],
  ['quiet hours', 'alerts', 'openQuietHours()', '#q-cancel'],
  ['heartbeat', 'alerts', 'openHeartbeat()', '#hb-cancel'],
  ['new token', 'settings/account', 'openNewToken()', '#pp-no'],
  ['invite', 'settings/users', 'openInvite()', '#pp-no'],
  ['person', 'settings/users', "openPerson('usr_2')", '#pp-close'],
  ['new group', 'settings/hosts', "document.querySelector('[data-act=groupnew]').click()", '#ho-cancel'],
];

let server: import('node:http').Server;
let base = '';

test.beforeAll(async () => {
  const { serve } = await import('../play/serve.mjs');
  server = await serve({ port: 0 });
  base = `http://127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`;
});
test.afterAll(() => new Promise((done) => { server.closeAllConnections(); server.close(done); }));
test.skip(({ browserName }) => browserName === 'firefox', 'phones run WebKit or Chromium');

async function phone(browser: Browser, width: number, height: number, { hash = 'alerts', touch = true, inset = touch, theme = 'dark' } = {}) {
  const context = await browser.newContext({ viewport: { width, height }, hasTouch: touch, isMobile: touch, baseURL: base, reducedMotion: 'reduce' });
  const page = await context.newPage();
  await page.route('**/css/app.css', async (route) => {
    const answer = await route.fetch();
    const css = await answer.text();
    await route.fulfill({ response: answer, body: inset ? css.replace(/env\(safe-area-inset-(\w+)(,[^)]*)?\)/g, (_, side: keyof typeof SAFE) => SAFE[side]) : css });
  });
  await page.addInitScript((theme) => { localStorage.setItem('hw-tune', '0'); localStorage.setItem('hw-mode', theme); }, theme);
  await page.goto(`/index.html#/${hash}`);
  await expect(page.locator('#view > *').first()).toBeAttached();
  await page.addStyleTag({ content: '.play-mark,.play-panel,#toasts{display:none!important}' });
  return page;
}

async function show(page: Page, hash: string, open: string, ready: string) {
  await page.evaluate((hash) => { location.hash = `#/${hash}`; }, hash);
  await expect(page.locator(hash.startsWith('settings') ? '#view .settings' : '#view > :not(.sk-page)').first()).toBeAttached();
  if (open === "openHubCheck('chk_api')") await page.waitForFunction("HUB_CHECKS.some((c) => c.id === 'chk_api')");
  if (open.includes('querySelector')) await page.locator('[data-act=groupnew]').waitFor();
  if (open.startsWith('openPerson')) await page.locator('[data-act=person]').first().waitFor();
  await page.evaluate(open);
  await page.locator(`#modal-scrim ${ready}`).waitFor();
}

const shut = (page: Page) => page.evaluate('closeModal({instant: true})');

const measure = (page: Page) => page.evaluate(() => {
  const modal = document.querySelector<HTMLElement>('#modal-scrim .modal')!;
  const head = modal.querySelector<HTMLElement>('.m-head')!, foot = modal.querySelector<HTMLElement>('.m-foot')!;
  const scrolls = (el: Element) => el.scrollHeight > el.clientHeight + 1 && /auto|scroll/.test(getComputedStyle(el).overflowY);
  const inScroller = (el: Element) => { for (let at = el.parentElement; at && at !== modal.parentElement; at = at.parentElement) if (scrolls(at)) return true; return false; };
  const box = (el: Element) => { const { top, bottom } = el.getBoundingClientRect(); return [Math.round(top), Math.round(bottom)]; };
  const buttons = [...foot.querySelectorAll('button')].filter((b) => b.offsetParent);
  const low = Math.max(...buttons.map((b) => b.getBoundingClientRect().bottom));
  const bottom = modal.getBoundingClientRect().bottom;
  const below: string[] = [];
  for (let y = low + 2; y < bottom - 1; y += 3) for (let x = 30; x < innerWidth - 30; x += 40) {
    const hit = document.elementFromPoint(x, y);
    if (hit && hit !== modal && hit !== foot && !foot.contains(hit) && hit.id !== 'modal-scrim') below.push(hit.tagName + '.' + hit.className);
  }
  return { fixed: !inScroller(head) && !inScroller(foot), head: box(head), foot: box(foot), low: Math.round(low), bottom: Math.round(bottom), below, height: innerHeight };
});

const toEnd = (page: Page) => page.evaluate(() => {
  for (const el of document.querySelectorAll('#modal-scrim .modal, #modal-scrim .modal *')) el.scrollTop = el.scrollHeight;
});

for (const [width, height] of [...PHONES, [667, 375]]) {
  test(`FR_UI_08 ARY143_1 every dialog keeps its head and buttons still, with nothing under the buttons, at ${width}x${height}`, async ({ browser }) => {
    test.setTimeout(240_000);
    const page = await phone(browser, width, height);
    for (const [name, hash, open, ready] of DIALOGS) {
      await show(page, hash, open, ready);
      const before = await measure(page);
      await toEnd(page);
      const after = await measure(page);
      expect.soft(before.fixed, `${name}: the head and the buttons are outside what scrolls`).toBe(true);
      expect.soft([after.head, after.foot], `${name}: scrolling moves neither`).toEqual([before.head, before.foot]);
      expect.soft(after.below, `${name}: nothing shows under the buttons`).toEqual([]);
      expect.soft(before.low, `${name}: the buttons are above the home indicator`).toBeLessThanOrEqual(height - 34);
      await shut(page);
    }
    await page.context().close();
  });
}

test('FR_UI_08 ARY143_2 a pull on a dialog moves only its content', async ({ browser }) => {
  const page = await phone(browser, 375, 667);
  await show(page, 'alerts', 'openHubChannel()', '#ch-cancel');
  const seen = await page.evaluate(() => {
    const style = (s: string) => getComputedStyle(document.querySelector(`#modal-scrim ${s}`)!);
    const modal = document.querySelector('#modal-scrim .modal')!;
    return { outer: modal.scrollHeight - modal.clientHeight, inner: style('.m-scroll').overscrollBehaviorY, head: style('.m-head').touchAction, foot: style('.m-foot').touchAction };
  });
  expect(seen).toEqual({ outer: 0, inner: 'contain', head: 'pinch-zoom', foot: 'pinch-zoom' });
  await page.context().close();
});

test('FR_UI_08 ARY143_3 a drawer that fills the screen has square corners, one that does not keeps them round', async ({ browser }) => {
  for (const [width, height, radius] of [...PHONES.map(([w, h]) => [w, h, '0px']), ...TABLETS.map(([w, h]) => [w, h, '16px'])] as [number, number, string][]) {
    const page = await phone(browser, width, height);
    for (const [open, ready] of [['openHubRule()', '#re-cancel'], ['openHubWindow()', '#mw-save']]) {
      await show(page, 'alerts', open, ready);
      await expect.soft(page.locator('.modal'), `${width}: ${open}`).toHaveCSS('border-top-left-radius', radius);
      await expect.soft(page.locator('.modal'), `${width}: ${open}`).toHaveCSS('border-bottom-left-radius', radius);
      await shut(page);
    }
    await page.context().close();
  }
});

test('FR_UI_08 ARY143_4 the date field is drawn like the time field beside it on a touch screen', async ({ browser }) => {
  for (const [width, height] of [...PHONES, ...TABLETS]) {
    const page = await phone(browser, width, height);
    await show(page, 'alerts', 'openHubWindow()', '#mw-save');
    for (const id of ['mw-starts', 'mw-ends']) {
      const [date, time] = await Promise.all(['date', 'time'].map((part) => page.locator(`#${id}-${part}`).evaluate((el) => {
        const style = getComputedStyle(el), box = el.getBoundingClientRect();
        return { top: box.top, height: box.height, right: box.right, left: box.left, shadow: style.boxShadow, look: style.appearance, min: style.minWidth };
      })));
      expect.soft([date.look, date.min], `${width}: ${id} is not drawn by the system`).toEqual(['none', '0px']);
      expect.soft([date.top, date.height, date.shadow], `${width}: ${id} lines up`).toEqual([time.top, time.height, time.shadow]);
      expect.soft(date.right, `${width}: ${id} does not reach under the time`).toBeLessThan(time.left);
    }
    await page.context().close();
  }
});

test('FR_UI_08 ARY143_5 under the buttons of a drawer there is only the safe area', async ({ browser }) => {
  for (const [inset, room] of [[true, 34], [false, 14]] as const) {
    const page = await phone(browser, 414, 896, { inset });
    await show(page, 'alerts', 'openHubWindow()', '#mw-save');
    const { low, height } = await measure(page);
    expect.soft(height - low, inset ? 'with a home indicator' : 'without one').toBe(room);
    await page.context().close();
  }
});

async function keyboard(page: Page, covered: number, { scale = 1, type = 'resize' } = {}) {
  await page.evaluate(({ covered, scale, type }) => {
    Object.defineProperty(visualViewport!, 'height', { configurable: true, get: () => (innerHeight - covered) / scale });
    Object.defineProperty(visualViewport!, 'scale', { configurable: true, get: () => scale });
    visualViewport!.dispatchEvent(new Event(type));
  }, { covered, scale, type });
}

for (const [width, height] of [...PHONES, TABLETS[0]]) {
  test(`FR_UI_08 ARY143_6 with the keyboard up the buttons and the field being typed in stay visible, at ${width}x${height}`, async ({ browser }) => {
    test.setTimeout(90_000);
    const page = await phone(browser, width, height);
    const covered = Math.round(height * .38);
    for (const [name, hash, open, ready, field] of [
      ['add channel', 'alerts', 'openHubChannel()', '#ch-cancel', '.m-scroll input.m-inp >> nth=-1'],
      ['new rule', 'alerts', 'openHubRule()', '#re-cancel', '.m-scroll textarea'],
      ['maintenance window', 'alerts', 'openHubWindow()', '#mw-save', '#mw-name'],
      ['new token', 'settings/account', 'openNewToken()', '#pp-no', '#tk-name'],
      ['invite', 'settings/users', 'openInvite()', '#pp-no', '#in-hours'],
    ]) {
      await show(page, hash, open, ready);
      await page.locator(`#modal-scrim ${field}`).focus();
      await keyboard(page, covered);
      const { low } = await measure(page);
      const at = (await page.locator(`#modal-scrim ${field}`).boundingBox())!;
      const scroll = (await page.locator('#modal-scrim .m-scroll').boundingBox())!;
      expect.soft(low, `${name}: the buttons are above the keyboard`).toBeLessThanOrEqual(height - covered);
      expect.soft(at.y, `${name}: the field starts in view`).toBeGreaterThanOrEqual(scroll.y - 1);
      expect.soft(at.y + Math.min(at.height, scroll.height), `${name}: the field ends in view`).toBeLessThanOrEqual(scroll.y + scroll.height + 1);
      await keyboard(page, 0);
      expect.soft(await page.locator('#modal-scrim').getAttribute('style') || '', `${name}: the screen is whole again`).toBe('');
      await shut(page);
    }
    await keyboard(page, covered);
    await page.evaluate('openCmdk()');
    const palette = (await page.locator('.cmdk').boundingBox())!;
    expect(palette.y + palette.height, 'the command palette ends above the keyboard').toBeLessThanOrEqual(height - covered);
    await page.context().close();
  });
}

test('FR_UI_08 ARY143_7 the height of a dialog still eases when it paints again', async ({ browser }) => {
  const page = await phone(browser, 414, 896, { hash: 'overview' });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await show(page, 'overview', 'openAddHost()', '#ah-create:enabled');
  const eased = await page.evaluate(async () => {
    const modal = document.querySelector('#modal-scrim .modal')!;
    await Promise.all(modal.getAnimations().map((a) => a.finished));
    (document.querySelector('#ah-create') as HTMLElement).click();
    for (let i = 0; i < 120; i++) {
      await new Promise(requestAnimationFrame);
      if (modal.getAnimations().some((a) => (a.effect as KeyframeEffect).getKeyframes().some((k) => 'height' in k))) return !!modal.querySelector('.m-scroll');
    }
    return false;
  });
  expect(eased).toBe(true);
  await page.context().close();
});

test('FR_UI_08 ARY143_9 with the keyboard up a dialog that changed height ends above it, and scrolling or zooming the page leaves it alone', async ({ browser }) => {
  const page = await phone(browser, 390, 844, { hash: 'uptime' });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await show(page, 'uptime', 'openHubCheck()', '#nc-cancel');
  await page.locator('#nc-more summary').click();
  await expect(page.locator('.modal')).toHaveAttribute('style', /margin-top/);
  await expect(page.locator('.modal')).not.toHaveClass(/hw-sizing/);
  await page.locator('#nc-name').focus();
  await keyboard(page, 336);
  const typing = await measure(page);
  expect(typing.low).toBeLessThanOrEqual(844 - 336);

  await toEnd(page);
  const scroll = page.locator('#modal-scrim .m-scroll');
  const end = await scroll.evaluate((el) => el.scrollTop);
  await keyboard(page, 336, { type: 'scroll' });
  expect(await scroll.evaluate((el) => el.scrollTop), 'what was scrolled to stays').toBe(end);
  await keyboard(page, 336, { scale: 1.5 });
  expect((await measure(page)).foot, 'a zoom does not move the buttons').toEqual(typing.foot);
  await keyboard(page, 336);

  const button = page.locator('#nc-group .msel-btn'), menu = page.locator('#hw-selmenu');
  await button.click();
  const list = (await menu.boundingBox())!;
  expect(list.y + list.height, 'a list of choices ends above the keyboard').toBeLessThanOrEqual(844 - 336);
  await keyboard(page, 0);
  await expect.poll(async () => {
    const [at, moved] = [(await button.boundingBox())!, (await menu.boundingBox())!];
    return Math.min(Math.abs(moved.y - at.y - at.height), Math.abs(at.y - moved.y - moved.height));
  }, 'and follows its button').toBeLessThanOrEqual(7);
  await page.context().close();
});

test('FR_UI_08 ARY143_8 with a mouse the dialogs look as they did', async ({ browser }) => {
  const page = await phone(browser, 1440, 900, { touch: false });
  await show(page, 'alerts', 'openHubWindow()', '#mw-save');
  await expect(page.locator('.modal')).toHaveCSS('border-top-left-radius', '16px');
  await expect(page.locator('.modal')).toHaveCSS('padding-bottom', '22px');
  await expect(page.locator('.m-head')).toHaveCSS('touch-action', 'auto');
  const { low, height, head } = await measure(page);
  expect([height - low, head[0]]).toEqual([22, 22]);
  await page.context().close();
});
