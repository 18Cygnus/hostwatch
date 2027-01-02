import { writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';

const web = new URL('../../../../web/', import.meta.url);
const { chromium } = createRequire(new URL('tools/package.json', web))('playwright');
const { STATES } = await import(new URL('tools/play/states.mjs', web));
const PLAY = process.env.PLAY ?? 'http://127.0.0.1:5173';
const save = (name, lines) => writeFileSync(new URL(name, import.meta.url), lines.join('\n') + '\n');

const STYLES = {
  CAPS: '.sec', CAPS_STRONG: '.agrp b', FIELD_CAPS: '.m-lbl', GROUP_CAPS: '.msel-grp', KEY: '.kbd',
  TINY: '.brand small', TINY_MEDIUM: 'span.hostchip', TINY_STRONG: '.av', 'control TINY_STRONG': '.nav-i .badge',
  META: '.listhint', META_MEDIUM: '.tabs .c', CODE: 'code.m-code',
  SMALL: '.top-acts .live', 'control SMALL': '.scope-i .n', SMALL_MEDIUM: '.chart-act', 'flowing SMALL_MEDIUM': '.downmsg .nohb',
  SMALL_STRONG: '.u-kick .sevline', HINT: '.m-note', ALERT: '.m-warn',
  CONTROL: '.mutes-t', CONTROL_MEDIUM: '.seg button', CONTROL_STRONG: '.as-i b',
  BODY: '.crumb .sep', 'control BODY': 'input.m-inp:not(.mono)', BODY_MEDIUM: 'button.ghost', 'flowing BODY_MEDIUM': 'button.a-nm',
  BODY_STRONG: '.crumb b', ROW_NAME: '.hn .hn-t',
  LEAD: '.empty-card p', LEAD_MEDIUM: '.fact button.hostlink', HEADING: '.card h3',
  SENTENCE: '.a-unit .s-w', SETTING: '.set-lbl b', INCIDENT: '.inc .ttl', BRAND: '.brand b',
  LARGE: '.doc .lede', LARGE_MEDIUM: '.bk-state b', LARGE_STRONG: '.lede b.num',
  DIALOG_TITLE: '.m-head h2', SECTION_TITLE: '.hub-facts dd', EMPTY_TITLE: '.empty-card h2', DETAIL_TITLE: '.udet h2',
  PAGE_TITLE: '.set-head h1', HOST_TITLE: '.title h1', RULE_TITLE: '.doc h1',
  PERCENT: '.card .val .u-pct', STAT: '.stat .v', READING: '.card .val',
  'code SMALL': '.m-note code', 'code BODY': '.a-todo code',
};

function readText(styles) {
  const probe = document.documentElement.appendChild(document.createElement('span'));
  const normal = (style) => {
    probe.style.cssText = `position:absolute;display:inline-block;line-height:normal;font:${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
    probe.textContent = 'x';
    return probe.getBoundingClientRect().height;
  };
  const read = (element) => {
    const style = getComputedStyle(element);
    return [
      /Mono/.test(style.fontFamily.split(',')[0]) ? 'mono' : 'sans', parseFloat(style.fontSize), style.fontWeight,
      parseFloat(style.letterSpacing) || 0, style.lineHeight === 'normal' ? normal(style) : parseFloat(style.lineHeight),
      /tabular/.test(style.fontVariantNumeric) ? 'tnum' : '-', style.textTransform === 'uppercase' ? 'upper' : '-',
    ];
  };
  const shown = (element) => element.getClientRects().length && getComputedStyle(element).visibility !== 'hidden' && !element.closest('.sr,.tune,.play-mark');
  const named = Object.entries(styles).flatMap(([name, selector]) =>
    [...document.querySelectorAll(selector)].filter(shown).map((element) => [name, read(element).join(' ')]));
  const ownText = (element) => element.matches('input,textarea') || [...element.childNodes].some((node) => node.nodeType === 3 && node.data.trim());
  const sizes = [...document.querySelectorAll('body *')].filter((element) => ownText(element) && shown(element)).map((element) => read(element).slice(0, 3).join(' '));
  probe.remove();
  return { named, sizes };
}

const COLOURS = 'bg side panel text body muted faint accent on-accent warn warn-ink crit crit-ink ok seg-ok info panel-2 hover raise line line-2 accent-soft press warn-soft warn-edge crit-soft crit-edge hatch pill-bg neu-hi neu-lo neu-edge'.split(' ');
const SHADOWS = { card: 'card-shadow', raised: 'neu-raise-sm', groove: 'neu-groove', popover: 'pop-shadow', logo: 'logo-shadow' };

async function readTheme({ COLOURS, SHADOWS }) {
  const probe = document.body.appendChild(document.createElement('div'));
  const computed = (property, value) => { probe.style[property] = ''; probe.style[property] = value; return getComputedStyle(probe)[property]; };
  const numbers = (colour) => {
    const [r, g, b, a = 1] = colour.match(/-?[\d.]+(?:e-?\d+)?/g).map(Number);
    return (/^rgb/.test(colour) ? [r / 255, g / 255, b / 255, a] : [r, g, b, a]).map((x) => +x.toFixed(5)).join(' ');
  };
  const lines = COLOURS.map((name) => `colour ${name} ${numbers(computed('backgroundColor', `var(--${name})`))}`);
  for (const mark of ['ok', 'warn', 'crit']) { probe.className = `si ${mark}`; lines.push(`severity ${mark} ${numbers(getComputedStyle(probe).color)}`); }
  probe.className = '';
  for (const [name, variable] of Object.entries(SHADOWS)) {
    for (const layer of computed('boxShadow', `var(--${variable})`).split(/,(?![^(]*\))/)) {
      const colour = layer.match(/(rgba?|color)\([^)]*\)/)[0];
      lines.push(`shadow ${name} ${layer.replace(colour, '').match(/-?[\d.]+(?=px)/g).join(' ')} ${/inset/.test(layer) ? 'inset' : 'outset'} ${numbers(colour)}`);
    }
  }
  const gradient = computed('backgroundImage', 'var(--logo-bg)');
  lines.push(`logo angle ${parseFloat(gradient.match(/\((-?[\d.]+)deg/)[1])}`);
  probe.style.cssText = `position:fixed;left:0;top:0;z-index:999;width:101px;height:4px;background-image:${gradient.replace(/-?[\d.]+deg/, '90deg')}`;
  return lines;
}

const browser = await chromium.launch(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {});
const counts = new Map();
const add = (kind, key) => counts.set(`${kind}|${key}`, (counts.get(`${kind}|${key}`) ?? 0) + 1);
const queue = Object.entries(STATES).flatMap(([screen, states]) => Object.keys(states).map((state) => `${screen}.${state}`));
await Promise.all([0, 1, 2].map(async () => {
  for (let state; (state = queue.shift());) {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    await context.addInitScript(() => localStorage.setItem('hw-tune', '0'));
    const page = await context.newPage();
    await page.goto(`${PLAY}/app.html?still&state=${state}`);
    await page.waitForTimeout(900);
    const { named, sizes } = await page.evaluate(readText, STYLES);
    named.forEach((entry) => add('style', entry.join('|')));
    sizes.forEach((size) => add('size', size));
    await context.close();
  }
}));
const of = (kind) => [...counts].filter(([key]) => key.startsWith(`${kind}|`)).map(([key, count]) => [key.slice(kind.length + 1), count]);
const PARTS = {
  GROUP_CAPS: '<div class="msel-grp">x</div>',
};
const sample = await browser.newPage();
await sample.route('**/parts.html', (route) => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html data-scheme="hostwatch" data-theme="dark">${['fonts', 'schemes', 'app'].map((name) => `<link rel="stylesheet" href="/css/${name}.css">`).join('')}<body>${Object.values(PARTS).join('')}` }));
await sample.goto(`${PLAY}/parts.html`);
await sample.evaluate(() => document.fonts.ready);
for (const entry of (await sample.evaluate(readText, STYLES)).named) {
  if (entry[0] in PARTS) add('style', entry.join('|'));
}
const unseen = Object.keys(STYLES).filter((name) => !of('style').some(([key]) => key.startsWith(`${name}|`)));
if (unseen.length) throw new Error(`never seen: ${unseen.join(', ')}`);
save('text.txt', Object.keys(STYLES).map((name) => {
  const seen = of('style').filter(([key]) => key.startsWith(`${name}|`)).sort((a, b) => b[1] - a[1]);
  return `${name}|${STYLES[name]}|${seen[0][0].slice(name.length + 1)}`;
}));
save('sizes.txt', of('size').map(([key, count]) => `${key} ${count}`).sort());

const themes = [];
for (const scheme of ['hostwatch', 'github', 'catppuccin', 'rosepine', 'tokyonight', 'gruvbox', 'solarized']) {
  for (const mode of ['light', 'dark']) {
    const page = await browser.newPage({ viewport: { width: 200, height: 100 } });
    const sheets = ['schemes', 'app'].map((name) => `<link rel="stylesheet" href="/css/${name}.css">`).join('');
    await page.route('**/theme.html', (route) => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html data-scheme="${scheme}" data-theme="${mode}">${sheets}<body>` }));
    await page.goto(`${PLAY}/theme.html`);
    themes.push(`theme ${scheme} ${mode}`, ...await page.evaluate(readTheme, { COLOURS, SHADOWS }));
    const picture = (await page.screenshot({ clip: { x: 0, y: 0, width: 101, height: 4 } })).toString('base64');
    themes.push(...await page.evaluate(async (data) => {
      const image = new Image(); image.src = `data:image/png;base64,${data}`; await image.decode();
      const canvas = Object.assign(document.createElement('canvas'), { width: 101, height: 4 }).getContext('2d');
      canvas.drawImage(image, 0, 0);
      return [10, 30, 50, 70, 90].map((x) => `logo ${x} ${[...canvas.getImageData(x, 1, 1, 1).data].slice(0, 3).join(' ')}`);
    }, picture));
    await page.close();
  }
}
save('themes.txt', themes);
await browser.close();
