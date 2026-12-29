import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { fakeHub, rule } from './fakehub.mjs';
import { open as openBackups } from './fakebackups.mjs';
import { read } from '../bundle.mjs';

const MORPH = { '--morph-min': '200', '--morph-max': '280', '--morph-per-px': '2', '--morph-out': '110', '--morph-in': '170', '--morph-in-delay': '50', '--morph-ease': 'ease' };

function layout(app) {
  const { window } = app;
  const shown = (box) => [...box.querySelectorAll('*')].filter((e) => !e.closest('[hidden]') && !e.closest('details:not([open]) > :not(summary)')).length;
  const real = window.getComputedStyle.bind(window);
  window.getComputedStyle = (el, pseudo) => {
    const style = real(el, pseudo);
    return new Proxy(style, {
      get(target, key) {
        if (key === 'height') return `${10 * shown(el)}px`;
        if (key === 'paddingTop') return '20px';
        if (key === 'getPropertyValue') return (name) => (el.isConnected ? MORPH[name] : '') ?? target.getPropertyValue(name);
        const value = Reflect.get(target, key);
        return typeof value === 'function' ? value.bind(target) : value;
      },
    });
  };
  const eased = [];
  window.Element.prototype.animate = function (frames, { duration }) {
    if (frames[0].height) eased.push({ box: this.dataset.grow ?? this.classList[0], from: parseFloat(frames[0].height), to: parseFloat(frames[1].height), duration });
    return { finished: new Promise(() => {}), cancel() {} };
  };
  const frame = () => new Promise((resolve) => window.requestAnimationFrame(() => window.requestAnimationFrame(resolve)));
  return {
    eased,
    async boxes() {
      await frame();
      return eased.splice(0).map((e) => e.box);
    },
    frame,
  };
}

async function page(t, { hash, rules = [rule('disk', { name: 'Disk almost full', urgency: 'wake' })], channels = [], motion = true } = {}) {
  const hub = fakeHub();
  Object.assign(hub, { rules, channels, silences: [], windows: [] });
  const app = await release(t, hub);
  app.window.Date = Date;
  if (!motion) app.window.matchMedia = (query) => ({ matches: query.includes('reduced-motion'), media: query, addEventListener() {}, removeEventListener() {} });
  await until(() => app.document.querySelector('tr.row, .empty-page'), 'the overview');
  if (hash) await app.go(hash);
  const $ = (selector) => app.document.querySelector(selector);
  const press = async (selector) => {
    await until(() => $(selector) && !$(selector).disabled, selector);
    app.window.dispatchEvent(new app.window.Event('pointerdown', { bubbles: true }));
    $(selector).click();
    await app.settle();
  };
  return { hub, app, $, press, ...layout(app) };
}

async function channelDialog(t, options) {
  const a = await page(t, { hash: '#/alerts', ...options });
  await a.press('[data-act=atab][data-arg=channels]');
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-name'), 'the form');
  await a.boxes();
  return a;
}
const pick = async (a, id, value) => {
  await a.press(`#${id} .msel-btn`);
  await a.press(`#hw-selmenu [data-v="${value}"]`);
};

test('FR_UI_09 ARY136_1 a choice of Service eases the Add channel dialog, and keeps its name, its focus and its top', async (t) => {
  const a = await channelDialog(t);
  a.$('#ch-name').value = 'Ops room';
  await pick(a, 'ch-type', 'slack');
  const button = a.$('#ch-type .msel-btn');
  assert.deepEqual(await a.boxes(), ['modal']);
  assert.equal(a.$('#ch-name').value, 'Ops room');
  assert.equal(a.app.document.activeElement, button);
  assert.equal(a.$('.modal').style.alignSelf, 'flex-start', 'the top is held');
  assert.ok(a.$('.modal').classList.contains('hw-sizing'));
});

test('FR_UI_09 ARY136_2 a second choice before the first has finished starts from where the dialog is', async (t) => {
  const a = await channelDialog(t);
  await pick(a, 'ch-type', 'slack');
  await a.frame();
  await pick(a, 'ch-type', 'telegram');
  await a.frame();
  const [first, second] = a.eased;
  assert.equal(a.eased.length, 2);
  assert.equal(second.from, first.to);
  assert.notEqual(second.to, second.from);
});

test('FR_UI_09 ARY136_3 the keyboard, reduced motion and typing change the height at once', async (t) => {
  const a = await channelDialog(t);
  const key = () => a.app.window.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Enter' }));
  await a.press('#ch-type .msel-btn');
  await a.boxes();
  key();
  a.$('#hw-selmenu [data-v=slack]').click();
  assert.deepEqual(await a.boxes(), []);
  a.$('#ch-name').dispatchEvent(new a.app.window.Event('input', { bubbles: true }));
  assert.deepEqual(await a.boxes(), []);
  const b = await channelDialog(t, { motion: false });
  await pick(b, 'ch-type', 'slack');
  assert.deepEqual(await b.boxes(), []);
});

test('FR_UI_09 ARY136_4 the drawers ease the part a choice changes', async (t) => {
  const a = await page(t, { hash: '#/alerts' });
  await a.press('[data-act=atab][data-arg=maintenance]');
  await a.press('[data-act=newwin]');
  await until(() => a.$('#mw-save'), 'the form');
  await a.boxes();
  const parts = async () => (await a.boxes()).filter((box) => box !== 'modal');
  await a.press('#mw-where [data-v=some]');
  assert.deepEqual(await parts(), ['mw-hosts-box']);
  await a.press('#mw-what [data-v=some]');
  assert.deepEqual(await parts(), ['mw-rules-box']);
  await a.press('#mw-kind [data-v=weekly]');
  assert.deepEqual(await parts(), ['mw-when-box']);
});

test('FR_UI_09 ARY136_5 the urgency of a rule eases what follows it', async (t) => {
  const a = await page(t, { hash: '#/alerts' });
  await a.press('.udet [data-act=aedit]');
  await until(() => a.$('#re-save'), 'the editor');
  await a.boxes();
  await a.press('#re-urg [data-u=log]');
  assert.deepEqual((await a.boxes()).filter((box) => box !== 'modal'), ['rule-who']);
});

test('FR_UI_09 ARY136_6 Add host eases to the command after Create, and a form that arrives from the hub does not', async (t) => {
  const a = await page(t);
  await a.press('[data-act=addhost]');
  await until(() => a.$('#ah-create') && !a.$('#ah-create').disabled, 'the groups');
  assert.deepEqual(await a.boxes(), []);
  await a.press('#ah-create');
  await until(() => a.$('#ah-code'), 'the command');
  assert.deepEqual(await a.boxes(), ['modal']);
});

test('FR_UI_09 ARY136_12 Docker Compose picked while the dialog still moves takes the dialog along to its end', async (t) => {
  const a = await page(t);
  await a.press('[data-act=addhost]');
  await until(() => a.$('#ah-create') && !a.$('#ah-create').disabled, 'the groups');
  await a.press('#ah-create');
  await until(() => a.$('#ah-code'), 'the command');
  await a.boxes();
  await a.press('#ah-seg [data-m=docker_compose]');
  assert.deepEqual(await a.boxes(), ['m-code', 'modal']);
});

test('FR_UI_09 ARY136_7 the S3 switch eases its card, and a fresh read of the backups does not', async (t) => {
  const a = await openBackups(t);
  const box = layout(a.app);
  await until(() => a.app.document.querySelector('#s3-s3_enabled'), 'the card');
  a.app.window.dispatchEvent(new a.app.window.Event('pointerdown', { bubbles: true }));
  a.app.document.querySelector('#s3-s3_enabled').click();
  await a.app.settle();
  assert.ok((await box.boxes()).includes('bk-offsite'));
  a.app.run('render()');
  assert.deepEqual(await box.boxes(), []);
});

test('FR_UI_09 ARY136_8 a box of a page holds back a redraw from the hub until it has its height', async (t) => {
  const a = await openBackups(t);
  layout(a.app);
  await until(() => a.app.document.querySelector('#s3-s3_enabled'), 'the card');
  a.app.window.dispatchEvent(new a.app.window.Event('pointerdown', { bubbles: true }));
  a.app.document.querySelector('#s3-s3_enabled').click();
  await new Promise((resolve) => a.app.window.requestAnimationFrame(() => a.app.window.requestAnimationFrame(resolve)));
  assert.equal(a.app.run('!!sliding'), true);
  await until(() => !a.app.run('!!sliding'), 'let go');
});

test('FR_UI_09 ARY136_11 a box that the click draws again eases on its new copy', async (t) => {
  const a = await page(t);
  const { document } = a.app.window;
  document.getElementById('view').insertAdjacentHTML('beforeend', '<div data-grow="probe"><button id="redraw">more</button></div>');
  document.getElementById('redraw').onclick = () => { document.querySelector('[data-grow=probe]').outerHTML = '<div data-grow="probe"><i></i><i></i><i></i></div>'; };
  await a.press('#redraw');
  await a.frame();
  assert.deepEqual(a.eased, [{ box: 'probe', from: 10, to: 30, duration: 200 }]);
});

test('FR_UI_09 ARY136_10 a box that eases does not become its own formatting context, so a section keeps its margin, nor gives way in a drawer that scrolls', () => {
  const css = read('static/css/app.css');
  assert.match(css, /^\.hw-sizing\{overflow:clip;flex:none\}\.modal\.hw-sizing\{overflow:hidden\}$/m);
});

test('FR_UI_09 ARY136_9 every box whose height a choice changes is marked for the one rule', () => {
  for (const [file, grow] of [['09-host-detail', 'dk-'], ['12-alert-rules', 'asupp-demo'], ['28-alerts-hub', 'asupp-'], ['27-public-pages', 'gate'], ['31-backups', '${id}'], ['36-settings', 'hub-adv'], ['37-people', 'pp-past']])
    assert.ok(read(`static/js/${file}.js`).includes(`data-grow="${grow}`), `${file} ${grow}`);
  assert.ok(read('static/js/27-public-pages.js').includes("easeBox(el.querySelector('.gate-card'))"));
});
