import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const read = (file) => readFileSync(new URL(`../../static/${file}`, import.meta.url), 'utf8');
const window = {};
vm.runInNewContext(read('js/theme-boot.js').split('(function')[0], { window });
const css = read('css/app.css');

const MIX = /--([\w-]+):color-mix\(in srgb,var\(--([\w-]+)\) (\d+)%,(transparent|var\(--[\w-]+\))\)/g;
const mixesOf = (selector) => css.split('\n').filter((line) => line.startsWith(`${selector}{`))
  .flatMap((line) => [...line.split('}')[0].matchAll(MIX)].map(([, name, of, percent, under]) => [name, { of, part: percent / 100, under: under === 'transparent' ? null : under.slice(6, -1) }]));
const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
const blend = (top, under, part) => top.map((value, i) => value * part + under[i] * (1 - part));
const luminance = (color) => color.map((value) => Math.round(value) / 255).map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
const contrast = (a, b) => {
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (high + 0.05) / (low + 0.05);
};

function themeOf(scheme, mode) {
  const palette = Object.fromEntries(window.TOKEN_KEYS.map((key, i) => [key, rgb(window.SCHEMES[scheme][mode][i])]));
  const mixes = Object.fromEntries([...mixesOf(':root'), ...mixesOf(`:root[data-scheme=${scheme}][data-theme=${mode}]`)]);
  const color = (name, under) => {
    if (name === 'white') return [255, 255, 255];
    const mix = mixes[name];
    if (!mix) return assert.ok(palette[name], `no colour --${name}`), palette[name];
    return blend(palette[mix.of], mix.under ? palette[mix.under] : under, mix.part);
  };
  const surface = (layers) => layers.split(' on ').reverse().reduce((under, name) => color(name, under), undefined);
  return (text, layers) => contrast(color(text), surface(layers));
}

const SOLID = ['bg', 'side', 'panel', 'panel-2'];
const on = (texts, surfaces) => texts.flatMap((text) => surfaces.map((layers) => [text, layers]));
const PRESSED = css.match(/--faint:var\(--(\w+)\);--muted:var\(--\1\);background-image:linear-gradient\(var\(--press\)/)?.[1];
const PAIRS = [
  ...on(['text', 'body', 'muted', 'faint'], SOLID),
  ...on(['text', 'muted', 'faint'], ['hover on bg', 'hover on panel', 'hover on side', 'raise on bg', 'raise on panel', 'raise on side']),
  ...on(['text', 'muted', 'faint', 'accent'], ['accent-soft on bg', 'accent-soft on panel', 'accent-soft on side']),
  ...on(['accent', 'ok', 'warn-ink', 'crit-ink'], ['bg', 'side', 'panel']),
  ...on(['crit-ink'], ['crit-soft on bg', 'crit-soft on panel', 'pill-bg']),
  ...on(['text', 'body', 'muted'], ['warn-soft on bg', 'warn-soft on panel', 'crit-soft on bg', 'crit-soft on panel', 'pill-bg']),
  ...on(['warn-ink'], ['hover on bg', 'raise on bg', 'raise on panel', 'warn-soft on bg', 'warn-soft on panel', 'accent-soft on bg', 'accent-soft on panel']),
  ...on(['text', PRESSED], ['press on hover on bg', 'press on hover on side', 'press on raise on bg', 'press on raise on side', 'press on accent-soft on bg', 'press on pill-bg']),
  ['info', 'bg'],
  ['on-accent', 'accent'],
  ['bg', 'text'],
];
const EXCEPTIONS = {
  'light: an orange tint on a hovered row': ['warn-ink', 'warn-soft on hover on bg', 4.3],
  'light: orange figures and log levels': ['warn', 'bg', 2.7],
  'light: red figures and red text': ['crit', 'bg', 3.6],
  'light: red text on a selected row': ['crit', 'accent-soft on bg', 3.2],
  'light: accent text while it is pressed': ['accent', 'press on accent-soft on bg', 3.7],
  'light: orange text while it is pressed': ['warn-ink', 'press on hover on bg', 3.7],
  'light: red text while it is pressed': ['crit-ink', 'press on hover on bg', 3.7],
};

for (const mode of ['light', 'dark']) {
  test(`FR_UI_09 ARY_111 A3 every text colour of hostwatch ${mode} reads at 4.5:1 on every surface it sits on`, () => {
    const ratio = themeOf('hostwatch', mode);
    const short = PAIRS.filter(([text, layers]) => ratio(text, layers) < 4.5).map(([text, layers]) => `${text} on ${layers}: ${ratio(text, layers).toFixed(2)}`);
    assert.deepEqual(short, []);
  });
}

test('FR_UI_09 ARY_111 A3 the named exceptions are still short of 4.5:1, and no shorter than recorded', () => {
  const ratio = themeOf('hostwatch', 'light');
  for (const [name, [text, layers, floor]] of Object.entries(EXCEPTIONS)) {
    const got = ratio(text, layers);
    assert.ok(got >= floor && got < 4.5, `${name}: ${got.toFixed(2)}`);
  }
});

test('FR_UI_09 ARY_111 A3 the number in the red badge of a dark phone is dark, and the count of a pressed chip is not faded', () => {
  assert.match(css, /:root\[data-scheme=hostwatch\]\[data-theme=dark\] \.mnav \.mbadge\{color:var\(--bg\)\}/);
  for (const text of ['bg', 'side']) assert.ok(themeOf('hostwatch', 'dark')(text, 'crit') >= 4.5, text);
  assert.match(css, /:root\[data-scheme=hostwatch\] \.chip\[aria-pressed=true\] \.c\{opacity:1\}/);
});

test('FR_UI_09 ARY_111 A3 in hostwatch light the red badges of the phone navigation and the rail, and the orange incident link, read at 4.5:1', () => {
  const light = ':root\\[data-scheme=hostwatch\\]\\[data-theme=light\\]';
  const rail = `${light}\\[data-side=collapsed\\] \\.nav-i:not\\(\\[aria-current=page\\]\\) \\.badge`;
  const badge = new RegExp(`${light} \\.mnav \\.mbadge,${rail}\\{background:(#[0-9a-f]{6})\\}`).exec(css)?.[1];
  assert.ok(badge && contrast(rgb('#ffffff'), rgb(badge)) >= 4.5, `badge ${badge}`);
  assert.match(css, new RegExp(`${light} \\.inc-link\\.warn \\.go\\{opacity:1\\}`));
});

test('FR_UI_09 ARY_111 A3 the main text of every colorway reads at 4.5:1', () => {
  const short = [];
  for (const scheme of Object.keys(window.SCHEMES)) {
    for (const mode of ['light', 'dark']) {
      const ratio = themeOf(scheme, mode);
      for (const [text, layers] of on(['text', 'body'], ['bg', 'side', 'panel'])) {
        if (ratio(text, layers) < 4.5) short.push(`${scheme} ${mode} ${text} on ${layers}: ${ratio(text, layers).toFixed(2)}`);
      }
    }
  }
  assert.deepEqual(short, []);
});
