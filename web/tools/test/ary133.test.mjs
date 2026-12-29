import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, release, until } from './harness.mjs';
import { fakeHub, problem } from './fakehub.mjs';
import { read } from '../bundle.mjs';

const $ = (app, selector) => app.document.querySelector(selector);
const $$ = (app, selector) => [...app.document.querySelectorAll(selector)];
const css = read('static/css/app.css');
const KEY = Array(13).fill('TEST').join('-');
const json = (body) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });

async function setupPage(t) {
  const hub = fakeHub();
  Object.assign(hub, { signedIn: false, fresh: true, sent: [] });
  const record = (init) => hub.sent.push(JSON.parse(init.body));
  hub.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: hub.fresh, version: '1.0.0', suggested_public_url: 'http://hub.test' });
  hub.routes['POST /api/v1/setup/recovery-key'] = (init) => (record(init), json({ delivery: 'shown', recovery_key: KEY, key_id: '3f9a1c07' }));
  hub.routes['POST /api/v1/setup/bootstrap'] = (init) => {
    record(init);
    Object.assign(hub, { signedIn: true, fresh: false });
    return json({ csrf_token: 'csrf-TEST' });
  };
  const app = await release(t, hub);
  await until(() => $(app, '#g-setup_code'), 'the setup page');
  return { hub, app };
}

function clipboard(app, { fail = false } = {}) {
  const copied = [];
  Object.defineProperty(app.window.navigator, 'clipboard', { configurable: true, value: { writeText: (text) => (fail ? Promise.reject(new Error('denied')) : (copied.push(text), Promise.resolve())) } });
  return copied;
}

function press(app, target, key) {
  target.dispatchEvent(new app.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
}

function type(app, input, value) {
  input.value = value;
  input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
}

async function toAdmin(app) {
  type(app, $(app, '#g-setup_code'), 'abcd efgh jkmn');
  $(app, '[data-step="1"] [type=submit]').click();
  await until(() => $(app, '[data-step="2"] [type=checkbox]'), 'step 2');
  $(app, '[data-step="2"] [type=checkbox]').click();
  $(app, '[data-step="2"] [type=submit]').click();
  await until(() => !$(app, '[data-step="3"]').hidden, 'step 3');
}

test('FR_SETUP_03 ARY133_1 a command to run has a line of its own, a short name stays in the sentence', async (t) => {
  const { app } = await setupPage(t);
  const info = $(app, '[data-step="1"] .m-info');
  assert.deepEqual([...info.querySelectorAll('.cp>code.m-code')].map((c) => c.textContent), ['sudo journalctl -u hostwatch-hub --no-pager', 'docker compose logs hub', 'sudo systemctl restart hostwatch-hub']);
  assert.deepEqual([...info.querySelectorAll('code:not([class])')].map((c) => c.textContent), ['setup_code=']);
  await toAdmin(app);
  assert.equal($(app, '.gate-loopback code').className, '');
  assert.match(css, /code:not\(\[class\]\)\{[^}]*background:/);
  assert.match(css, /code:not\(\[class\]\)\{[^}]*box-decoration-break:clone/);
});

test('FR_SETUP_03 ARY133_2 each box with a value to copy has its own button, which copies exactly the box', async (t) => {
  const { app } = await setupPage(t);
  const copied = clipboard(app);
  const [journal] = $$(app, '[data-step="1"] .cp');
  const button = journal.querySelector('button.cp-btn');
  assert.equal(button.getAttribute('aria-label'), 'Copy');
  assert.equal(button.type, 'button');
  assert.equal(button.classList.contains('btn'), false);
  button.click();
  await until(() => button.textContent === 'Copied', 'said');
  assert.deepEqual(copied, ['sudo journalctl -u hostwatch-hub --no-pager']);
  type(app, $(app, '#g-setup_code'), 'abcd efgh jkmn');
  $(app, '[data-step="1"] [type=submit]').click();
  await until(() => $(app, '[data-step="2"] [type=checkbox]'), 'step 2');
  const key = $(app, '.gate-key');
  key.parentElement.querySelector('.cp-btn').click();
  await app.settle();
  assert.equal(copied[1], key.textContent);
  assert.ok($(app, '[data-step="2"] [data-copy]'), 'Copy key stays');
  for (const box of $$(app, '.m-code')) assert.ok(box.parentElement.matches('.cp'), box.textContent);
});

test('FR_SETUP_03 ARY133_2 without a clipboard the text is selected and the keys to press are named', async (t) => {
  const { app } = await setupPage(t);
  clipboard(app, { fail: true });
  app.document.execCommand = () => false;
  const button = $(app, '[data-step="1"] .cp-btn');
  let taken = 0;
  button.previousElementSibling.addEventListener('hwcopied', () => taken++);
  button.click();
  await until(() => button.textContent === 'Press Ctrl+C', 'said');
  assert.equal(app.window.getSelection().toString(), 'sudo journalctl -u hostwatch-hub --no-pager');
  assert.equal(taken, 0, 'a copy that failed is not a value taken');
  assert.equal(button.classList.contains('failed'), true, 'the keys to press are shown, not only read out');
  clipboard(app);
  button.click();
  await until(() => button.textContent === 'Copied', 'said');
  assert.equal(taken, 1);
  assert.equal(button.classList.contains('failed'), false);
});

test('ARY133_2 a command breaks between its words only, and is copied without the pieces', async (t) => {
  const { app } = await setupPage(t);
  const copied = clipboard(app);
  const box = $(app, '[data-step="1"] .m-code');
  assert.deepEqual([...box.children].map((w) => w.textContent), ['sudo', 'journalctl', '-u', 'hostwatch-hub', '--no-pager']);
  assert.match(css, /\.m-code \.w\{display:inline-block;max-width:100%\}/);
  box.nextElementSibling.click();
  assert.deepEqual(copied, ['sudo journalctl -u hostwatch-hub --no-pager']);
});

test('ARY133_2 the button shows on hover and on keyboard focus, and always where nothing can hover', () => {
  assert.match(css, /@media \(hover:hover\) and \(pointer:fine\)\{\.cp-btn\{opacity:0/);
  assert.match(css, /\.cp:hover>\.cp-btn,\.cp:focus-within>\.cp-btn/);
  assert.match(css, /\.cp>:first-child\{[^}]*padding-right:40px/);
  assert.match(css, /\.cp-btn\{position:absolute;top:6px;right:6px;[^}]*min-width:28px;height:28px/);
  assert.match(css, /@media \(pointer:coarse\)\{\.cp-btn::after\{content:"";position:absolute;inset:-8px\}\}/);
  assert.doesNotMatch(css, /\.cp-btn:active[^{]*\{[^}]*transform/);
});

test('FR_SETUP_03 ARY133_3 the timezone of the first admin is searched, picked by keyboard and sent as before', async (t) => {
  const { hub, app } = await setupPage(t);
  await toAdmin(app);
  assert.equal($$(app, 'select').length, 0);
  const button = $(app, '#g-timezone');
  assert.equal(button.getAttribute('role'), 'combobox');
  assert.equal(button.getAttribute('aria-expanded'), 'false');
  button.click();
  const search = $(app, '.msel-q');
  assert.equal(button.getAttribute('aria-expanded'), 'true');
  assert.equal(search.getAttribute('role'), 'combobox');
  assert.equal(search.getAttribute('aria-label'), 'Search timezones');
  assert.equal(app.document.activeElement, search);
  assert.ok($(app, `#${search.getAttribute('aria-controls')}[role=listbox]`));
  const shown = () => $$(app, '.msel-opt:not([hidden])').map((o) => o.dataset.v);
  assert.ok(shown().length > 300);
  type(app, search, 'new york');
  assert.deepEqual(shown(), ['America/New_York']);
  type(app, search, 'zzzz');
  assert.deepEqual(shown(), []);
  assert.equal($(app, '.msel-none').textContent, 'Nothing matches');
  assert.equal(search.getAttribute('aria-activedescendant'), null);
  type(app, search, 'asia ja');
  assert.deepEqual(shown(), ['Asia/Jakarta', 'Asia/Jayapura']);
  press(app, search, 'ArrowDown');
  assert.equal(app.document.getElementById(search.getAttribute('aria-activedescendant')).dataset.v, 'Asia/Jayapura');
  press(app, search, 'ArrowUp');
  press(app, search, 'Enter');
  assert.equal(button.getAttribute('aria-expanded'), 'false');
  assert.equal(app.document.activeElement, button);
  assert.match(button.textContent, /Asia\/Jakarta/);
  for (const [name, value] of Object.entries({ email: 'ada@example.com', display_name: 'Ada', password: 'correct horse battery' })) type(app, $(app, `#g-${name}`), value);
  $(app, '[data-step="3"] [type=submit]').click();
  await until(() => $(app, 'tr.row'), 'the Overview');
  assert.equal(hub.sent.at(-1).timezone, 'Asia/Jakarta');
});

test('ARY133_3 Escape closes the list and keeps the value, Tab leaves it', async (t) => {
  const { app } = await setupPage(t);
  await toAdmin(app);
  const button = $(app, '#g-timezone'), before = button.value;
  button.focus();
  press(app, button, 'ArrowDown');
  press(app, $(app, '.msel-q'), 'ArrowDown');
  press(app, $(app, '.msel-q'), 'Escape');
  assert.equal(button.value, before);
  assert.equal($(app, '.msel-menu').hidden, true);
  assert.equal(app.document.activeElement, button);
  press(app, button, 'ArrowDown');
  press(app, $(app, '.msel-q'), 'Tab');
  assert.equal($(app, '.msel-menu').hidden, true);
  assert.equal(app.document.activeElement, button);
  assert.match(css, /body:has\(>\.gate:not\(\[hidden\]\)\)>:not\(\.gate,\.msel-menu\)/);
});

test('ARY133_2 a second press while it still says copied does not leave the word behind', async (t) => {
  const { app } = await setupPage(t);
  clipboard(app);
  const button = $(app, '.cp-btn');
  button.click();
  await until(() => button.textContent === 'Copied', 'said');
  button.click();
  await app.settle();
  await until(() => button.textContent === '', 'gone again');
});

test('ARY133_3 a refused timezone is said under its list, which takes the focus', async (t) => {
  const { hub, app } = await setupPage(t);
  await toAdmin(app);
  for (const [name, value] of Object.entries({ email: 'ada@example.com', display_name: 'Ada', password: 'correct horse battery' })) type(app, $(app, `#g-${name}`), value);
  hub.routes['POST /api/v1/setup/bootstrap'] = () => problem(422, 'invalid_request', { errors: [{ field: 'timezone', code: 'invalid_format', message: 'Must be an IANA time zone name.' }] });
  $(app, '[data-step="3"] [type=submit]').click();
  await until(() => $(app, '#g-timezone-err'), 'the refusal');
  assert.equal($(app, '#g-timezone-err').textContent, 'Must be an IANA time zone name.');
  assert.equal($(app, '#g-timezone').getAttribute('aria-invalid'), 'true');
  assert.equal(app.document.activeElement.id, 'g-timezone');
});

test('ARY133_3 no page of the app has a select of the browser', () => {
  for (const file of ['27-public-pages', '36-settings']) assert.doesNotMatch(read(`static/js/${file}.js`), /<select/);
});

async function overview(t, more = {}) {
  const hub = fakeHub(more);
  Object.assign(hub.onboarding, { host_added: true, channel_tested: false, heartbeat_configured: false });
  hub.dismissed = 'dismissed' in more ? more.dismissed : '2027-01-01T00:00:00Z';
  const app = await release(t, hub);
  app.window.Date = Date;
  await until(() => $(app, 'tr.row, .empty-page'), 'the overview');
  return { hub, app };
}

test('FR_SETUP_06 ARY133_4 a hidden list leaves an icon by the clock that brings it back', async (t) => {
  const { hub, app } = await overview(t);
  assert.equal($(app, '.steps'), null);
  const icon = $(app, '.statusbar .sb-r #sb-steps');
  assert.equal(icon.hidden, false);
  assert.equal(icon.getAttribute('aria-label'), 'First steps, 1 of 4 done');
  assert.equal(icon.dataset.tip, 'First steps, 1 of 4 done');
  assert.equal(icon.classList.contains('btn'), false);
  assert.equal(icon.nextElementSibling.id, 'sb-live');
  assert.ok(icon.querySelector('svg'));
  assert.match(css, /#sb-steps svg\{width:13px;height:13px/);
  icon.click();
  await until(() => $(app, '.steps'), 'the list');
  assert.deepEqual(hub.calls.find((c) => c.key === 'PATCH /api/v1/me').body, { onboarding_dismissed: false });
  await until(() => icon.hidden, 'the icon gone');
  assert.equal(app.document.activeElement, $(app, '.steps'));
});

test('FR_SETUP_06 ARY133_4 on a phone the row is in the More sheet', async (t) => {
  const { app } = await overview(t);
  app.run('openMobileSheet()');
  const row = $(app, '#ms-steps');
  assert.match(row.textContent, /First steps\s*1 of 4 done/);
  row.click();
  await until(() => $(app, '.steps'), 'the list');
});

test('FR_SETUP_06 ARY133_4 no icon while the list shows, when every step is done, or for a viewer', async (t) => {
  const shown = await overview(t, { dismissed: null });
  assert.equal($(shown.app, '#sb-steps').hidden, true);
  const viewer = await overview(t, { role: 'viewer' });
  assert.equal($(viewer.app, '#sb-steps').hidden, true);
  const { hub, app } = await overview(t);
  Object.assign(hub.onboarding, { channel_tested: true, heartbeat_configured: true, s3_configured: true, backup_succeeded: true });
  hub.push('hub.status_changed', {});
  await until(() => $(app, '#sb-steps').hidden, 'all done');
});
