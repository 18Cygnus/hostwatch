import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { JSDOM } from 'jsdom';
import { boot } from './harness.mjs';

const css = readFileSync(new URL('../../static/css/app.css', import.meta.url), 'utf8');
const TOUCH = '(hover: none) and (pointer: coarse)';

function pressRules(t) {
  const { window } = new JSDOM(`<style>${css}</style>`);
  t.after(() => window.close());
  const walk = (rules, media) => [...rules].flatMap((rule) => {
    if (rule.media) return walk(rule.cssRules, rule.media.mediaText);
    if (!rule.selectorText?.includes(':active')) return [];
    return [{ selector: rule.selectorText, media, set: Object.fromEntries([...rule.style].map((name) => [name, rule.style.getPropertyValue(name)])) }];
  });
  return walk(window.document.styleSheets[0].cssRules, '');
}

test('FR_UI_09 ARY135_2 with a mouse a press changes colour and nothing moves or changes size', (t) => {
  const mouse = pressRules(t).filter((rule) => rule.media !== TOUCH);
  for (const { selector, set } of mouse) {
    for (const [name, value] of Object.entries(set)) {
      assert.ok(/^(background|filter$|--faint$)/.test(name) || (name === 'transform' && value === 'none'), `${selector} sets ${name}: ${value}`);
    }
  }
  const pressed = mouse.find((rule) => rule.set['background-image']);
  assert.ok(pressed, 'no rule gives a pressed control a colour');
  assert.equal(pressed.media, `not all and ${TOUCH}`);
  for (const kind of ['button', 'summary', 'a.ghost', 'tr.row']) assert.ok(pressed.selector.includes(kind), `${kind} shows no press`);
});

test('FR_UI_09 ARY135_2 a touch screen keeps the press it had', (t) => {
  const touch = pressRules(t).filter((rule) => rule.media === TOUCH);
  assert.deepEqual(touch.find((rule) => rule.selector === '.btn:active')?.set, { transform: 'scale(0.97)' });
});

test('FR_UI_09 ARY135_3 the Fleet health bar draws no part for a state no server is in, so both ends have the same space', async (t) => {
  const app = await boot(t);
  for (const states of [['warn'], ['crit'], ['ok', 'ok'], ['ok', 'warn', 'crit'], ['warn', 'crit']]) {
    app.run(`HOSTS.splice(0, HOSTS.length, ...${JSON.stringify(states)}.map((status, i) => ({id: 'h' + i, status, group: 'Edge', paused: false})))`);
    const bar = app.document.createElement('div');
    bar.innerHTML = app.run('String(healthHTML())');
    assert.deepEqual([...bar.querySelectorAll('.segs > i')].map((part) => part.className), ['ok', 'warn', 'crit'].filter((kind) => states.includes(kind)).map((kind) => `s-${kind}`), states.join());
  }
});
