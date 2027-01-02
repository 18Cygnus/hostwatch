import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const web = new URL('../../../../web/', import.meta.url);
const { chromium } = createRequire(new URL('tools/package.json', web))('playwright');
const { serve } = await import(new URL('tools/play/serve.mjs', web));
const [out = 'parts', ...only] = process.argv.slice(2);
const MARGIN = 16;
const DESKTOP_DRAWING = ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--enable-gpu-rasterization', '--ignore-gpu-blocklist', '--in-process-gpu'];
const LOOK = ['rest', 'hover', 'press', 'focus'];
const off = (e) => { e.disabled = true; };
const held = (e) => e.setAttribute('aria-disabled', 'true');
const blank = (selector) => `${selector}{visibility:hidden!important}`;

const shortSentences = () => document.querySelectorAll('.a-sent').forEach((sentence) => { sentence.textContent = 'Any disk above 90%'; });

function emptyCells() {
  const heads = [...document.querySelectorAll('.grid th')], widths = heads.map((head) => head.getBoundingClientRect().width);
  heads.forEach((head, i) => { head.style.width = `${widths[i]}px`; });
  document.querySelector('table.grid').style.tableLayout = 'fixed';
  document.querySelectorAll('.grid td:not(.downmsg)').forEach((cell) => cell.replaceChildren(...cell.querySelectorAll('.chev')));
}

function banner([tone, mark, words, kind, action]) {
  const bar = document.getElementById('dstate');
  bar.hidden = false;
  bar.className = `state-bar ${tone}`;
  bar.innerHTML = `${document.querySelector(`.strip .si.${mark}`).outerHTML}<span class="sb-m">${words}</span><button class="${kind} btn">${action}</button>`;
}

const PARTS = [
  ['button-primary', 'overview.mixed', '.ghost.primary', { looks: LOOK, disabled: off }],
  ['button', 'settings.account', '.set-row .ghost', { looks: LOOK, disabled: held }],
  ['button-danger', 'settings.revoke', '.ghost.danger', { looks: LOOK }],
  ['button-busy', 'uptime.failing', '.u-run', { looks: ['rest'], busy: (e) => { e.setAttribute('aria-busy', 'true'); e.children[0].setAttribute('aria-hidden', 'true'); e.children[1].setAttribute('aria-hidden', 'false'); } }],
  ['icon-back', 'host.healthy', '.back', { looks: LOOK }],
  ['icon-tool', 'overview.mixed', '.theme-btn', { looks: LOOK }],
  ['icon-close', 'settings.token', '.m-head .tw-x', { looks: LOOK }],
  ['pill', 'host.healthy', '.seg', { looks: LOOK, at: 'button:first-of-type' }],
  ['pill-chosen', 'host.healthy', '.seg', { looks: LOOK, at: 'button[aria-pressed=true]' }],
  ['tabs', 'incidents.new', '.tabs', { looks: LOOK, at: 'button:nth-of-type(2)' }],
  ['chip', 'alerts.firing', '.chip[aria-pressed=false]', { looks: LOOK }],
  ['chip-on', 'alerts.firing', '.chip[aria-pressed=true]', { looks: LOOK }],
  ['switch-on', 'alerts.firing', '.a-sw[aria-checked=true]', { looks: LOOK, disabled: held }],
  ['switch-off', 'alerts.off', '.a-sw[aria-checked=false]', { looks: LOOK, disabled: held }],
  ['checkbox-off', 'hosts.move', '.m-chk', { looks: LOOK, at: 'input', disabled: off, on: false }],
  ['checkbox-on', 'hosts.move', '.m-chk', { looks: LOOK, at: 'input', disabled: off, on: true }],
  ['badge', 'overview.mixed', '.nav-i .badge', {}],
  ['tag', 'logs.soon', 'h2 .hostchip', {}],
  ['key-cap', 'host.healthy', '.listhint .kbd', {}],
  ['field', 'settings.account', '#ac-name', { looks: LOOK, error: (e) => e.setAttribute('aria-invalid', 'true') }],
  ['password', 'settings.password', 'input[type=password]:not([aria-invalid=true])', { looks: ['rest', 'focus'] }],
  ['card', 'host.healthy', '.card', { make: () => { const hint = document.querySelector('.card .hint'); hint.textContent = hint.textContent; }, css: blank('.card>svg,.card>svg *') }],
  ['raised', 'incidents.new', '.health', { css: blank('.health *') }],
  ['number-strip', 'overview.mixed', '.strip', {}],
  ['table', 'overview.mixed', 'table.grid', { looks: ['rest', 'hover', 'press'], at: 'tbody tr:nth-child(3)', make: emptyCells }],
  ['table-head', 'overview.mixed', '.grid th:nth-child(4)', { looks: ['rest', 'press', 'focus'], at: 'button' }],
  ['list-row', 'alerts.firing', '.arow:not([aria-current])', { make: shortSentences, looks: ['rest', 'hover', 'press'] }],
  ['list-row-current', 'alerts.firing', '.arow[aria-current]', { make: shortSentences, looks: ['rest', 'press'] }],
  ['section-head', 'overview.mixed', '.side .sec', {}],
  ['group-head', 'alerts.firing', '.agrp', {}],
  ['page-head', 'settings.account', '.set-head', {}],
  ['empty', 'overview.none', '.empty-card', {}],
  ['notice-crit', 'host.silent', '.m-err', { html: '<b>Host unreachable</b> · The agent last reported at 15:12.' }],
  ['notice-warn', 'host.silent', '.m-err', { make: () => { document.querySelector('.m-err').className = 'm-warn'; }, drawn: '.m-warn', html: '<b>Runbook empty:</b> Adding a short first step helps.' }],
  ['notice-info', 'host.silent', '.m-err', { make: () => { document.querySelector('.m-err').className = 'm-info'; }, drawn: '.m-info', html: '<b>Preview:</b> Affects all 12 rules.' }],
  ['banner-stale', 'overview.mixed', '.strip', { make: banner, with: ['stale', 'warn', '<b>Data last updated 48s ago</b> · Read-only until then.', 'ghost', 'Retry now'], drawn: '.state-bar' }],
  ['banner-offline', 'overview.mixed', '.strip', { make: banner, with: ['offline', 'crit', '<b>Connection lost</b> · Read-only until reconnected.', 'ghost primary', 'Reconnect'], drawn: '.state-bar' }],
  ['skeleton-strip', 'overview.mixed&conn=loading', '.sk-strip', {}],
  ['skeleton-table', 'overview.mixed&conn=loading', '.sk-tbl', {}],
  ['copy-box', 'addhost.waiting', '.cp', { looks: ['rest', 'hover', 'press', 'focus'], at: '.cp-btn' }],
  ['meter', 'host.healthy', '.host .bar', { make: () => document.querySelector('.host[aria-current]').removeAttribute('aria-current') }],
  ['logo', 'overview.mixed', '.brand .mark', {}],
];

function stand({ selector, margin, css, html }) {
  const element = [...document.querySelectorAll(selector)].find((e) => e.getClientRects().length);
  if (!element) return null;
  document.querySelectorAll('.play-mark, #tune').forEach((e) => e.remove());
  const { width } = element.getBoundingClientRect();
  if (html) element.innerHTML = html;
  const { height } = element.getBoundingClientRect();
  const colour = [...(function* up() { for (let e = element.parentElement; e; e = e.parentElement) yield getComputedStyle(e).backgroundColor; })()].find((c) => /^rgb\(|^color\([^/]*\)$/.test(c));
  element.dataset.part = '';
  const style = document.head.appendChild(document.createElement('style'));
  style.textContent = `body *{visibility:hidden}
    html,body{background:${colour}!important}[data-part],[data-part] *{visibility:visible}
    [data-part]{position:fixed!important;margin:0!important;left:0;top:0;right:auto!important;bottom:auto!important;width:${width}px!important;height:${height}px!important;box-sizing:border-box;z-index:99999}${css ?? ''}`;
  for (let e = element.parentElement; e; e = e.parentElement) Object.assign(e.style, { overflow: 'visible', contain: 'none', contentVisibility: 'visible', clipPath: 'none', transform: 'none', filter: 'none', backdropFilter: 'none', opacity: '1' });
  const now = element.getBoundingClientRect();
  element.style.left = `${margin - now.x}px`;
  element.style.top = `${margin - now.y}px`;
  const { x, y, width: w, height: h } = element.getBoundingClientRect();
  return { x, y, w, h, colour, html: element.outerHTML.replace(/<svg.*?<\/svg>/gs, '').slice(0, 700) };
}

const refs = readFileSync(process.env.REFS ?? new URL('../../../compare/refs.mjs', import.meta.url), 'utf8');
const read = new Function(`return ${refs.slice(refs.indexOf('function read() {'), refs.indexOf('async function tree('))}`)();

mkdirSync(out, { recursive: true });
const server = await serve({ port: 0 });
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM, args: ['--font-render-hinting=none', ...DESKTOP_DRAWING] });
const missing = [];
await Promise.all(['dark', 'light'].map(async (theme) => {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, timezoneId: 'Asia/Jakarta', locale: 'en-US', reducedMotion: 'reduce' });
  await context.addInitScript((mode) => { localStorage.setItem('hw-tune', '0'); localStorage.setItem('hw-mode', mode); }, theme);
  const queue = PARTS.filter(([name]) => !only.length || only.includes(name));
  await Promise.all([0, 1].map(async () => { for (let next; (next = queue.shift());) {
    const [name, state, selector, { looks = ['rest'], at, css, html, make, with: given, drawn = selector, on, disabled, error, busy }] = next;
    const page = await context.newPage();
    await page.clock.setFixedTime(Date.parse('2027-01-02T15:30:00+07:00'));
    await page.goto(`http://127.0.0.1:${server.address().port}/app.html?still&state=${state}`);
    await page.waitForFunction((s) => [...document.querySelectorAll(s)].some((e) => e.getClientRects().length), selector, { timeout: 6000 }).catch(() => {});
    await page.evaluate(() => document.fonts.ready.then(() => {}));
    await page.waitForTimeout(500);
    if (make) await page.evaluate(make, given);
    const found = await page.evaluate(stand, { selector: drawn, margin: MARGIN, css, html });
    if (!found) { missing.push(`${name}: ${selector} in ${state}`); await page.close(); continue; }
    const part = page.locator('[data-part]'), target = at ? part.locator(at).first() : part;
    if (on !== undefined) await part.evaluate((e, value) => { const box = e.querySelector('input'); box.disabled = false; box.checked = value; }, on);
    const width = Math.ceil(found.w) + 2 * MARGIN, height = Math.ceil(found.h) + 2 * MARGIN;
    const shoot = async (look) => {
      const file = path.join(out, `${name}.${look}@${theme}`);
      await page.waitForTimeout(60);
      await page.screenshot({ path: `${file}.png`, clip: { x: 0, y: 0, width, height }, animations: 'disabled', caret: 'initial' });
      const box = { key: name, x: found.x, y: found.y, w: found.w, h: found.h };
      writeFileSync(`${file}.json`, `${JSON.stringify({ width, height, scale: 1, colour: found.colour, ...await page.evaluate(read), boxes: [box] }, null, 1)}\n`);
    };
    const press = async (act) => { const box = await target.boundingBox(); await page.mouse.move(box.x + Math.min(box.width / 2, 140), box.y + box.height / 2); if (act) await page.mouse.down(); };
    for (const look of looks) {
      if (look === 'hover') await press(false);
      if (look === 'press') await press(true);
      if (look === 'focus') { await page.keyboard.press('Shift'); await target.evaluate((e) => e.focus({ focusVisible: true })); }
      await shoot(look);
      if (look === 'press') { await page.mouse.move(1200, 780); await page.evaluate(() => addEventListener('click', (e) => { e.stopImmediatePropagation(); e.preventDefault(); }, true)); await page.mouse.up(); }
      await page.mouse.move(1200, 780);
      await page.evaluate(() => document.activeElement?.blur());
    }
    for (const [look, set] of Object.entries({ disabled, error, busy })) {
      if (set) { await target.evaluate(set); await shoot(look); }
    }
    if (theme === 'dark') writeFileSync(path.join(out, `${name}.html`), found.html);
    await page.close();
  } }));
  await context.close();
}));
await browser.close();
server.close();
if (missing.length) { console.log(missing.join('\n')); process.exitCode = 1; }
