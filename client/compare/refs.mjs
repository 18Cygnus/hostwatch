import assert from 'node:assert/strict';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { chromium } from '../../web/tools/node_modules/@playwright/test/index.mjs';
import { serve } from '../../web/tools/play/serve.mjs';
import { STATES } from '../../web/tools/play/states.mjs';
import { repo } from './contract.mjs';
import { NOON, ORIGIN, SHOWN, ZONE, matching, seeded } from './shared.mjs';

const SIZES = [[641, 2400], [1024, 2400], [1440, 900]];
const THEMES = ['dark', 'light'];
const PLAYGROUND_TICK_MS = 5000;

function prepare({ theme, tick, random }) {
  localStorage.setItem('hw-tune', '0');
  localStorage.setItem('hw-mode', theme);
  Math.random = new Function(`return (${random})()`)();
  const later = window.setTimeout.bind(window);
  window.setTimeout = (run, ms, ...args) => (ms === tick ? 0 : later(run, ms, ...args));
}

function read() {
  document.querySelectorAll('.play-mark, #tune').forEach((e) => e.remove());
  const screen = { x: 0, y: 0, right: innerWidth, bottom: innerHeight };
  const cut = (a, b) => ({ x: Math.max(a.x, b.x), y: Math.max(a.y, b.y), right: Math.min(a.right, b.right), bottom: Math.min(a.bottom, b.bottom) });
  const window_ = (element) => {
    let clip = screen;
    for (let e = element; e && e !== document.body; e = e.parentElement) {
      const style = getComputedStyle(e);
      if (/hidden|clip|auto|scroll/.test(style.overflow)) clip = cut(clip, e.getBoundingClientRect());
      if (style.position === 'fixed') break;
    }
    return clip;
  };
  const shown = (e) => e.checkVisibility({ opacityProperty: true, visibilityProperty: true });
  const inside = (rect, clip) => {
    const { x, y, right, bottom } = cut(clip, rect);
    return right - x > 1 && bottom - y > 1 ? { x, y, w: right - x, h: bottom - y } : null;
  };

  const byte = (level) => Math.round(level).toString(16).padStart(2, '0');
  const heaviest = (family) => Math.max(...[...document.fonts].filter((f) => f.family.replaceAll('"', '') === family).map((f) => +f.weight.split(' ').at(-1)));
  const look = (element, style) => {
    const color = element instanceof SVGElement ? style.fill : style.color;
    const [red, green, blue, alpha = 1] = color.match(/-?[\d.]+(e-?\d+)?/g).map(Number), unit = color.startsWith('color(') ? 255 : 1;
    let opacity = alpha;
    for (let e = element; e; e = e.parentElement) opacity *= +getComputedStyle(e).opacity;
    const weight = Math.min(+style.fontWeight, heaviest(style.fontFamily.split(',')[0].replaceAll('"', '')));
    return { color: `#${[red * unit, green * unit, blue * unit, opacity * 255].map(byte).join('')}`, weight, size: parseFloat(style.fontSize) };
  };
  const lines = [];
  const say = (text, rect, element, style = getComputedStyle(element)) => {
    const box = text.trim() && inside(rect, window_(element));
    if (box) lines.push({ text: style.textTransform === 'uppercase' ? text.trim().toUpperCase() : text.trim(), ...box, looks: [look(element, style)] });
  };
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  for (let node; (node = walker.nextNode());) {
    const element = node.parentElement;
    if (!node.data.trim() || !shown(element) || element.closest('option')) continue;
    let line = null;
    for (let i = 0; i < node.data.length; i++) {
      range.setStart(node, i);
      range.setEnd(node, i + 1);
      const [r] = range.getClientRects();
      if (!r || !r.width) continue;
      if (line && Math.abs(r.top - line.y) > 2) {
        say(line.text, line, element);
        line = null;
      }
      line ??= { text: '', x: r.left, y: r.top, right: r.right, bottom: r.bottom };
      line.text += node.data[i];
      line.right = Math.max(line.right, r.right);
    }
    if (line) say(line.text, line, element);
  }
  for (const input of document.querySelectorAll('input:not([type=checkbox], [type=radio]), textarea, select')) {
    if (!shown(input)) continue;
    const style = getComputedStyle(input), r = input.getBoundingClientRect();
    const text = input.tagName === 'SELECT' ? input.selectedOptions[0]?.text ?? '' : input.type === 'password' ? '•'.repeat(input.value.length) : input.value;
    const x = r.left + parseFloat(style.paddingLeft) + parseFloat(style.borderLeftWidth), h = parseFloat(style.fontSize) * 1.25;
    const context = document.createElement('canvas').getContext('2d');
    context.font = style.font;
    const value = text || input.placeholder || '';
    say(value, { x, y: r.top + (r.height - h) / 2, right: Math.min(x + context.measureText(value).width, r.right), bottom: r.top + (r.height + h) / 2 }, input, text ? style : getComputedStyle(input, '::placeholder'));
  }

  const seen = new Map();
  window.hwKey = (e) => {
    if (e.dataset.act) return [e.dataset.act, e.dataset.arg].filter((p) => p !== undefined && p !== '').join(':');
    return e.id ? `#${e.id}` : `${e.tagName.toLowerCase()} ${(e.getAttribute('aria-label') || e.textContent).trim().replace(/\s+/g, ' ').slice(0, 60)}`;
  };
  const boxes = [];
  for (const e of document.querySelectorAll('[data-act], a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])')) {
    const box = shown(e) && inside(e.getBoundingClientRect(), window_(e.parentElement));
    if (!box) continue;
    const key = window.hwKey(e), n = (seen.get(key) ?? 0) + 1;
    seen.set(key, n);
    boxes.push({ key: n > 1 ? `${key} ${n}` : key, ...box });
  }
  const icons = [];
  for (const e of document.querySelectorAll('svg')) {
    const r = e.getBoundingClientRect(), box = shown(e) && inside(r, window_(e));
    if (box && Math.min(r.width, r.height) >= 8 && Math.max(r.width, r.height) <= 32 && box.w === r.width && box.h === r.height) icons.push(box);
  }
  return { boxes, lines, icons };
}

async function tree(page) {
  const session = await page.context().newCDPSession(page);
  const { nodes } = await session.send('Accessibility.getFullAXTree');
  const byId = new Map(nodes.map((n) => [n.nodeId, n]));
  const found = [];
  (function visit(node) {
    if (!node) return;
    if (!node.ignored) {
      const state = (node.properties ?? []).filter((p) => ['checked', 'disabled', 'expanded', 'pressed', 'selected'].includes(p.name)).map((p) => `${p.name}=${p.value.value}`).sort().join(' ');
      found.push({ role: node.role?.value ?? '', name: node.name?.value ?? '', state });
    }
    node.childIds?.forEach((id) => visit(byId.get(id)));
  })(nodes[0]);
  await session.detach();
  return found;
}

async function tabs(page) {
  await page.evaluate(() => { document.activeElement?.blur(); window.hwTabbed = new Set(); });
  const order = [];
  for (let i = 0; i < 400; i++) {
    await page.keyboard.press('Tab');
    const key = await page.evaluate(() => {
      const e = document.activeElement;
      if (!e || e === document.body || window.hwTabbed.has(e)) return null;
      window.hwTabbed.add(e);
      return window.hwKey(e);
    });
    if (key === null) break;
    order.push(key);
  }
  return order;
}

async function shoot(browser, served, state, entry, [width, height], theme, out) {
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, timezoneId: ZONE, locale: 'en-US', reducedMotion: 'reduce' });
  await context.route(`${ORIGIN}/**`, async (route) => route.fulfill({ response: await route.fetch({ url: route.request().url().replace(ORIGIN, served) }) }));
  const page = await context.newPage();
  await page.clock.setFixedTime(NOON);
  await page.addInitScript(prepare, { theme, tick: PLAYGROUND_TICK_MS, random: `() => (${seeded})()` });
  await page.goto(`${ORIGIN}/app.html?still&state=${state}`);
  if (entry.shows) {
    await page.waitForFunction(([selectors, source, flags]) => new RegExp(source, flags).test(selectors.map((s) => document.querySelector(s)?.textContent ?? '').join(' ').replace(/\s+/g, ' ')), [SHOWN, entry.shows.source, entry.shows.flags], { timeout: 15000 });
  }
  await page.waitForLoadState('networkidle');
  await page.evaluate(() => document.fonts.ready.then(() => {}));
  await page.waitForTimeout(700);
  const found = await page.evaluate(read);
  const name = path.join(out, `${state}@${width}-${theme}`);
  await page.screenshot({ path: `${name}.png`, animations: 'disabled', caret: 'hide' });
  const made = { width, height, scale: 1, ...found, tree: await tree(page), tabs: await tabs(page) };
  writeFileSync(`${name}.json`, `${JSON.stringify(made, null, 1)}\n`);
  await context.close();
}

const out = process.argv[3] ?? path.join(repo, 'client/target/refs');
mkdirSync(out, { recursive: true });
const wanted = matching(process.argv[2]);
const states = Object.entries(STATES).flatMap(([screen, entries]) => Object.entries(entries).map(([id, entry]) => [`${screen}.${id}`, entry])).filter(([state]) => wanted.test(state));
assert.ok(states.length, `no state matches ${process.argv[2]}`);
const server = await serve({ port: 0 });
const browser = await chromium.launch({ args: ['--font-render-hinting=none'] });
const failed = [];
for (const [state, entry] of states) {
  for (const size of SIZES) {
    for (const theme of THEMES) {
      await shoot(browser, `http://127.0.0.1:${server.address().port}`, state, entry, size, theme, out).catch((error) => failed.push(`${state}@${size[0]}-${theme}: ${error.message.split('\n')[0]}`));
    }
  }
  console.log(state);
}
await browser.close();
server.close();
if (failed.length) console.log(failed.join('\n'));
console.log(`${states.length * SIZES.length * THEMES.length - failed.length} pictures in ${out}, ${failed.length} failed`);
process.exit(failed.length ? 1 : 0);
