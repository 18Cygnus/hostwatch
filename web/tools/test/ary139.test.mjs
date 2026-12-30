import assert from 'node:assert/strict';
import test from 'node:test';
import { read } from '../bundle.mjs';
import { boot } from './harness.mjs';

const css = read('static/css/app.css');

async function sidebar(t, hash = '#/alerts') {
  const app = await boot(t, { url: `http://hub.test/${hash}` });
  const played = [];
  app.window.Element.prototype.animate = function animate(keyframes, options) {
    let finish;
    const finished = new Promise((resolve) => { finish = resolve; });
    played.push({ target: this, keyframes, options, finish });
    return { finished, cancel: () => {} };
  };
  const side = app.document.getElementById('side');
  const width = () => played.findLast((a) => a.target === side && a.keyframes[0]?.width);
  return { ...app, side, played, width, toggle: () => app.click('#side [data-act=side]') };
}

for (const hash of ['#/alerts', '#/overview/@']) {
  test(`ARY139 FR_UI_09 every word of the wide sidebar fades on one value on ${hash}`, async (t) => {
    const { document, side, run, go } = await sidebar(t);
    if (hash.endsWith('@')) await go(`#/overview/${run('HOSTS[0].id')}`);
    const faded = /\.side\.moving :is\(([^)]*)\)\{filter:opacity\(var\(--side-ink\)\)\}/.exec(css)?.[1].split(',');
    assert.ok(faded, 'no rule fades the sidebar text');
    const walker = document.createTreeWalker(side, 4);
    const left = [];
    for (let node; (node = walker.nextNode());) {
      if (node.textContent.trim() && !faded.some((s) => node.parentElement.closest(`#side ${s}`))) left.push(node.textContent.trim());
    }
    assert.deepEqual(left, []);
  });
}

test('ARY139 FR_UI_09 a collapsing sidebar stays one wide sidebar, data that arrives included, then becomes the rail', async (t) => {
  const { document, side, run, width, toggle, settle } = await sidebar(t);
  await toggle();
  run('render()');
  assert.equal(document.querySelectorAll('.side').length, 1);
  assert.ok(!side.classList.contains('rail'));
  assert.ok(side.querySelector('.scope-i') && side.querySelector('.brand small'));
  width().finish();
  await settle();
  assert.ok(side.classList.contains('rail'));
  assert.ok(side.querySelector('.scope-btn'));
});

test('ARY139 FR_UI_09 a toggle back in the middle starts from the width on screen', async (t) => {
  const { side, width, toggle } = await sidebar(t);
  await toggle();
  side.getBoundingClientRect = () => ({ width: 150 });
  await toggle();
  assert.equal(width().keyframes[0].width, '150px');
  assert.ok(!side.classList.contains('closing'));
});

test('ARY139 FR_UI_09 the sidebar button pressed with a key moves nothing', async (t) => {
  const { window, side, played, toggle } = await sidebar(t);
  window.document.body.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  await toggle();
  assert.deepEqual(played.filter((a) => a.target === side || a.target.classList.contains('main')), []);
  assert.ok(side.classList.contains('rail'));
});

test('ARY139 FR_UI_09 no rail style reaches a sidebar that is still drawn wide', () => {
  assert.deepEqual(css.match(/\[data-side=collapsed\][^,{}]*\.(nav-i|brand|sec|side-foot)\b[^,{}]*/g) ?? [], []);
});
