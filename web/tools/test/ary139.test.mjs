import assert from 'node:assert/strict';
import test from 'node:test';
import { read } from '../bundle.mjs';
import { boot, release, until } from './harness.mjs';
import { fakeHub } from './fakehub.mjs';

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
  const width = () => played.findLast((a) => a.target === side && a.keyframes.width);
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
  assert.equal(width().keyframes.width[0], '150px');
  assert.ok(!side.classList.contains('closing'));
});

test('ARY139 FR_UI_09 the rows below Overview move to their place in the rail while the width changes', async (t) => {
  const { width, toggle } = await sidebar(t);
  await toggle();
  assert.deepEqual([...width().keyframes['--side-rail']], [0, 1]);
  await toggle();
  assert.equal(width().keyframes['--side-rail'].at(-1), 0);
  assert.match(css, /\.side\.moving:not\(\.rail\) \.nav-i\[title\]\{margin-bottom:calc\(var\(--side-rail\)\*var\(--tile\)\)\}/);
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

async function setup(t, delivery) {
  const hub = fakeHub();
  Object.assign(hub, { signedIn: false });
  const json = (body) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  hub.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: true, version: '1.0.0', suggested_public_url: 'http://hub.test' });
  hub.routes['POST /api/v1/setup/recovery-key'] = () => json({ delivery, recovery_key: delivery === 'shown' ? Array(13).fill('TEST').join('-') : null, key_id: '3f9a1c07' });
  const app = await release(t, hub);
  const find = (selector) => app.document.querySelector(selector);
  await until(() => find('#g-setup_code'), 'the setup page');
  const commands = (step) => [...app.document.querySelectorAll(`[data-step="${step}"] p .cmd[role=button][data-act=copycmd]>code, [data-step="${step}"] .m-info .cmd[role=button][data-act=copycmd]>code`)].map((c) => c.textContent);
  const next = async () => {
    find('#g-setup_code').value = 'abcd efgh jkmn';
    find('#g-setup_code').dispatchEvent(new app.window.Event('input', { bubbles: true }));
    find('[data-step="1"] [type=submit]').click();
    await until(() => find('[data-step="2"] [type=checkbox]'), 'step 2');
  };
  return { app, find, commands, next };
}

test('FR_SETUP_03 ARY139 step 1 has its commands in the sentence, as in a runbook, and copies exactly the command', async (t) => {
  const { app, find, commands } = await setup(t, 'shown');
  assert.deepEqual(commands(1), ['sudo journalctl -u hostwatch-hub --no-pager', 'docker compose logs hub', 'sudo systemctl restart hostwatch-hub']);
  assert.match(find('[data-step="1"] .m-info').textContent, /setup_code=\. With systemd, run sudo journalctl -u hostwatch-hub --no-pager; with Docker, docker compose logs hub\. For a new code, run sudo systemctl restart hostwatch-hub\./);
  assert.equal(find('[data-step="1"] .cp'), null);
  assert.equal(find('[data-step="1"] .m-info>code').closest('button'), null);
  const copied = [];
  Object.defineProperty(app.window.navigator, 'clipboard', { configurable: true, value: { writeText: async (text) => { copied.push(text); } } });
  find('[data-step="1"] .cmd[role=button]').click();
  await until(() => find('#toasts .t-msg'), 'the toast');
  assert.deepEqual(copied, ['sudo journalctl -u hostwatch-hub --no-pager']);
  assert.equal(find('#toasts .t-msg').textContent, 'Copied: sudo journalctl -u hostwatch-hub --no-pager');
});

test('FR_SETUP_03 ARY139 one message says what was copied last', async (t) => {
  const { app, find } = await setup(t, 'shown');
  Object.defineProperty(app.window.navigator, 'clipboard', { configurable: true, value: { writeText: async () => {} } });
  for (const command of [0, 0, 1]) {
    app.document.querySelectorAll('[data-step="1"] .cmd')[command].click();
    await until(() => find('#toasts .t-msg')?.textContent.includes(command ? 'compose' : 'journalctl'), 'the toast');
  }
  assert.equal(app.document.querySelectorAll('#toasts .toast').length, 1);
});

test('FR_SETUP_03 ARY139 a command of the setup page is copied without HTTPS too', async (t) => {
  const { app, find } = await setup(t, 'shown');
  let selected = '';
  app.document.execCommand = () => { selected = app.window.getSelection().toString(); return true; };
  find('[data-step="1"] .cmd[role=button]').click();
  await until(() => find('#toasts .t-msg'), 'the toast');
  assert.equal(selected, 'sudo journalctl -u hostwatch-hub --no-pager');
});

for (const [delivery, expected] of [['shown', ['sudo -u hostwatch hw master-key show']], ['cli', ['sudo -u hostwatch hw master-key show', 'docker compose exec hub /hw master-key show']]]) {
  test(`FR_SETUP_03 ARY139 step 2 has its commands in the sentence when the key is ${delivery}`, async (t) => {
    const { find, commands, next } = await setup(t, delivery);
    await next();
    assert.deepEqual(commands(2), expected);
    assert.equal(find('[data-step="2"] .m-code:not(.gate-key)'), null);
    assert.equal(Boolean(find('[data-step="2"] .cp>.gate-key + .cp-btn')), delivery === 'shown');
    assert.equal(Boolean(find('[data-step="2"] [data-copy]') && find('[data-step="2"] [data-save]')), delivery === 'shown');
  });
}

test('FR_SETUP_03 ARY139 the toast of a copied command shows on the setup page and on no other public page', async (t) => {
  const { app } = await setup(t, 'cli');
  assert.equal(app.document.body.dataset.gate, 'setup');
  assert.match(css, /body\[data-gate=setup\]>\.toasts\{display:flex!important\}/);
  assert.doesNotMatch(css, /body:has\(>\.gate/, 'a rule that looks for the gate from body makes the browser style the whole page again on each change');
});

test('FR_SETUP_03 ARY139 a command is part of its paragraph, and Enter and Space press it like a button', async (t) => {
  const { app, find, commands, next } = await setup(t, 'cli');
  const copied = [];
  Object.defineProperty(app.window.navigator, 'clipboard', { configurable: true, value: { writeText: async (text) => { copied.push(text); } } });
  const command = find('[data-step="1"] .cmd');
  assert.equal(command.tagName, 'SPAN');
  assert.equal(command.tabIndex, 0);
  for (const key of ['Enter', ' ']) command.dispatchEvent(new app.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  command.dispatchEvent(new app.window.KeyboardEvent('keydown', { key: 'Enter', repeat: true, bubbles: true, cancelable: true }));
  await app.settle();
  assert.deepEqual(copied, Array(2).fill('sudo journalctl -u hostwatch-hub --no-pager'));
  await next();
  assert.equal(commands(2).length, 2);
  assert.equal(new Set([...app.document.querySelectorAll('[data-step="2"] .cmd')].map((c) => c.closest('p'))).size, 1);
  assert.match(css, /\.cmd\{[^}]*box-decoration-break:clone/);
});
