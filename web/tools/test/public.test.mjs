import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { onIosHomeScreen, release, until } from './harness.mjs';
import { at, fakeHub, host, problem } from './fakehub.mjs';

const KEY = 'AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH-IIII-JJJJ-KKKK-LLLL-MMMM';
const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function freshHub({ delivery = 'shown', suggested = 'http://hub.test' } = {}) {
  const hub = fakeHub();
  hub.signedIn = false;
  hub.fresh = true;
  hub.sent = [];
  const record = (init) => hub.sent.push(JSON.parse(init.body));
  hub.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: hub.fresh, version: '1.0.0', suggested_public_url: suggested });
  hub.routes['POST /api/v1/setup/recovery-key'] = (init) => (record(init), json({ delivery, recovery_key: delivery === 'shown' ? KEY : null, key_id: '3f9a1c07' }));
  hub.routes['POST /api/v1/setup/bootstrap'] = (init) => {
    record(init);
    hub.fresh = false;
    hub.signedIn = true;
    return json({ csrf_token: 'csrf-TEST' }, 201);
  };
  return hub;
}

const signedOutHub = (login) => {
  const hub = fakeHub();
  hub.signedIn = false;
  if (login) hub.routes['POST /api/v1/auth/login'] = login;
  return hub;
};

const gate = (app) => app.document.getElementById('gate');
const step = (app) => app.document.querySelector('[data-step]:not([hidden])');
const shown = (app) => (step(app) ?? gate(app)).textContent.replace(/\s+/g, ' ');
const says = (app, text) => until(() => gate(app).textContent.includes(text), `"${text}"`);
const submitButton = (app) => (step(app) ?? gate(app)).querySelector('[type=submit]');
const field = (app, name) => (step(app) ?? gate(app)).querySelector(`[name=${name}]`);
const calls = (hub, key) => hub.calls.filter((c) => c.key === key).length;
const seenAgain = (app) => app.document.dispatchEvent(new app.window.Event('visibilitychange'));

async function type(app, name, value) {
  const input = field(app, name);
  input.value = value;
  input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
}

async function submit(app) {
  submitButton(app).click();
  await app.settle();
}

async function toKey(app, code = 'abcd efgh jkmn') {
  await says(app, 'Set up hostwatch');
  await type(app, 'setup_code', code);
  await submit(app);
  await until(() => step(app).dataset.step === '2', 'step 2');
}

async function toAdmin(app) {
  await toKey(app);
  step(app).querySelector('[type=checkbox]').click();
  await submit(app);
  await until(() => step(app).dataset.step === '3', 'step 3');
}

async function fillAdmin(app, more = {}) {
  const values = { email: 'ada@example.com', display_name: 'Ada', password: 'correct horse battery', ...more };
  for (const [name, value] of Object.entries(values)) await type(app, name, value);
}

test('FR_SETUP_03 U7_1 an empty hub goes through code, recovery key and admin to the Overview', async (t) => {
  const hub = freshHub();
  const app = await release(t, hub);
  await says(app, 'Set up hostwatch');
  assert.match(gate(app).textContent, /Step 1 of 3/);
  assert.match(shown(app), /hub log.*setup_code=.*sudo journalctl -u hostwatch-hub --no-pager.*docker compose logs hub.*sudo systemctl restart hostwatch-hub/);
  assert.equal(submitButton(app).disabled, true);
  assert.ok([...app.document.forms].every((form) => form.method === 'post'));
  await toKey(app);
  assert.deepEqual(hub.sent, [{ setup_code: 'abcd efgh jkmn' }]);
  assert.match(shown(app), new RegExp(KEY));
  assert.match(shown(app), /Key ID 3f9a1c07/);
  assert.equal(submitButton(app).disabled, true);
  step(app).querySelector('[type=checkbox]').click();
  await submit(app);
  await until(() => step(app).dataset.step === '3', 'step 3');
  assert.doesNotMatch(gate(app).innerHTML, new RegExp(KEY));
  assert.equal(field(app, 'public_url').value, 'http://hub.test');
  assert.equal(field(app, 'timezone').value, Intl.DateTimeFormat().resolvedOptions().timeZone);
  await fillAdmin(app, { timezone: 'Asia/Jakarta' });
  await submit(app);
  await until(() => app.document.querySelector('tr.row'), 'the Overview');
  assert.deepEqual(hub.sent[1], { setup_code: 'abcd efgh jkmn', recovery_key_saved: true, email: 'ada@example.com', display_name: 'Ada', password: 'correct horse battery', public_url: 'http://hub.test', timezone: 'Asia/Jakarta' });
  assert.equal(gate(app).hidden, true);
  assert.equal(gate(app).innerHTML, '');
  assert.equal(app.window.history.state, null);
  const stored = JSON.stringify([{ ...app.window.localStorage }, { ...app.window.sessionStorage }, app.window.document.cookie, app.window.history.state]);
  assert.doesNotMatch(stored, /AAAA-BBBB|correct horse|abcd efgh/);
  await app.run('STORE.logout()');
  await says(app, 'Sign in');
  assert.doesNotMatch(gate(app).textContent, /account is ready/);
});

test('FR_SETUP_03 ARY122_6 the iPhone Home Screen app copies the recovery key and never makes a file of it, a browser still offers one', async (t) => {
  const app = await release(t, freshHub());
  onIosHomeScreen(app, async () => assert.fail('the key was handed to the Share sheet'));
  await toKey(app);
  assert.ok(step(app).querySelector('[data-copy]'));
  assert.equal(step(app).querySelector('[data-save]'), null);
  assert.match(shown(app), /To save it as a file, open hostwatch in Safari\./);
  const browser = await release(t, freshHub()), saved = [];
  await toKey(browser);
  assert.doesNotMatch(shown(browser), /Safari/);
  Object.assign(browser.window.URL, { createObjectURL: () => 'blob:key', revokeObjectURL: (href) => saved.push(['revoked', href]) });
  browser.window.HTMLAnchorElement.prototype.click = function () { saved.push([this.href, this.download]); };
  step(browser).querySelector('[data-save]').click();
  assert.deepEqual(saved, [['blob:key', 'hostwatch-recovery-key.txt'], ['revoked', 'blob:key']]);
});

test('FR_SETUP_03 U7_1 plain HTTP names the CLI command and its docker exec form, and no key', async (t) => {
  const app = await release(t, freshHub({ delivery: 'cli' }));
  await toKey(app);
  assert.match(shown(app), /not on HTTPS/);
  assert.match(shown(app), /sudo -u hostwatch hw master-key show/);
  assert.match(shown(app), /docker compose exec hub \/hw master-key show/);
  assert.equal(step(app).querySelector('[data-copy], [data-save]'), null);
  assert.equal(submitButton(app).disabled, true);
});

test('FR_SETUP_02 U7_2 a refused code says how to get a new one, and a lock counts down', async (t) => {
  const hub = freshHub();
  hub.routes['POST /api/v1/setup/recovery-key'] = () => problem(401, 'invalid_setup_code');
  const app = await release(t, hub);
  await says(app, 'Set up hostwatch');
  await type(app, 'setup_code', 'WRONG');
  await submit(app);
  await says(app, 'That code did not work');
  assert.match(shown(app), /wrong, expired or cancelled.*newest code from the hub log.*restart the hub/);
  assert.equal(submitButton(app).disabled, false);

  hub.routes['POST /api/v1/setup/recovery-key'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '900' });
  await submit(app);
  await says(app, 'Too many attempts from this address.');
  assert.match(shown(app), /Try again in 15 min 0 s|Try again in 14 min 59 s/);
  assert.equal(submitButton(app).disabled, true);
  t.mock.method(app.window.Date, 'now', () => Date.now() + 901_000);
  await until(() => !submitButton(app).disabled, 'the lock to end', 3000);
});

test('FR_SETUP_03 U7_1 a proxy the hub does not trust is named with the setting that fixes it', async (t) => {
  const hub = freshHub();
  hub.routes['POST /api/v1/setup/recovery-key'] = () => problem(403, 'origin_mismatch');
  const app = await release(t, hub);
  await says(app, 'Set up hostwatch');
  await type(app, 'setup_code', 'abcd');
  await submit(app);
  await says(app, 'trusted_proxies');
});

test('FR_SETUP_03 U7_1 an empty hub that cannot say so yet is asked again, not shown as a sign-in page', async (t) => {
  const hub = freshHub();
  const answer = hub.routes['GET /api/v1/setup/status'];
  hub.routes['GET /api/v1/setup/status'] = () => {
    hub.routes['GET /api/v1/setup/status'] = answer;
    return problem(429, 'rate_limited', {}, { 'Retry-After': '6' });
  };
  const app = await release(t, hub);
  await until(() => calls(hub, 'GET /api/v1/setup/status') === 1, 'the first answer');
  await app.settle();
  assert.equal(gate(app).hidden, true);
  await until(() => step(app)?.dataset.step === '1', 'the setup page', 8000);
});

test('FR_SETUP_02 U7_2 a code that stops working at the last step returns to the code step', async (t) => {
  const hub = freshHub();
  hub.routes['POST /api/v1/setup/bootstrap'] = () => problem(401, 'invalid_setup_code');
  const app = await release(t, hub);
  await toAdmin(app);
  await fillAdmin(app);
  await submit(app);
  await until(() => step(app).dataset.step === '1', 'step 1');
  assert.match(shown(app), /That code did not work/);
});

test('FR_SETUP_03 U7_3 the back button returns one step, keeps what was typed and sends nothing twice', async (t) => {
  const hub = freshHub();
  let release_;
  const app = await release(t, hub);
  await toAdmin(app);
  await fillAdmin(app);
  app.window.history.back();
  await until(() => step(app).dataset.step === '2', 'back to the key');
  app.window.history.forward();
  await until(() => step(app).dataset.step === '3', 'forward again');
  assert.equal(field(app, 'email').value, 'ada@example.com');
  assert.equal(calls(hub, 'POST /api/v1/setup/recovery-key'), 1);

  const answer = new Promise((resolve) => (release_ = resolve));
  hub.routes['POST /api/v1/setup/bootstrap'] = () => answer;
  await submit(app);
  assert.equal(submitButton(app).disabled, true);
  assert.equal(submitButton(app).textContent, 'Creating account…');
  step(app).querySelector('form').requestSubmit();
  await app.settle();
  assert.equal(calls(hub, 'POST /api/v1/setup/bootstrap'), 1);
  release_(problem(422, 'validation_failed', { errors: [{ field: 'email', message: 'Must be an e-mail address.' }, { field: 'password', message: 'Must be 12 to 128 characters.' }] }));
  await says(app, 'Must be an e-mail address.');
  assert.equal(field(app, 'email').getAttribute('aria-invalid'), 'true');
  assert.equal(field(app, 'password').getAttribute('aria-invalid'), 'true');
  assert.equal(app.document.activeElement, field(app, 'email'));
  assert.equal(submitButton(app).disabled, false);
});

test('FR_SETUP_07 U7_4 only a public http:// address warns', async (t) => {
  const app = await release(t, freshHub());
  await toAdmin(app);
  const warned = async (url) => {
    await type(app, 'public_url', url);
    return !step(app).querySelector('.gate-http').hidden;
  };
  for (const url of ['http://hub.example.net', 'http://8.8.8.8:8080', 'http://hub.lan', 'http://127.example.com', 'http://100.128.0.1', 'http://172.32.0.1'])
    assert.equal(await warned(url), true, url);
  for (const url of ['https://hub.example.net', 'http://localhost:8080', 'http://127.0.0.1', 'http://192.168.1.5:8080', 'http://10.1.2.3', 'http://172.20.0.1', 'http://100.64.0.1', 'http://[::1]:8080', 'http://[fd00::1]', 'hub.example.net', ''])
    assert.equal(await warned(url), false, url);
});

test('FR_SETUP_03 U7_4 T_2 a loopback public URL says other machines cannot reach it, and can still be used', async (t) => {
  const hub = freshHub({ suggested: 'http://localhost:8090' });
  const app = await release(t, hub);
  await toAdmin(app);
  const note = () => step(app).querySelector('.gate-loopback');
  assert.equal(note().hidden, false);
  assert.match(note().textContent, /Other machines cannot reach.*https:\/\/hub\.example\.net.*http:\/\/192\.168\.1\.5:8080/);
  const warned = async (url) => (await type(app, 'public_url', url), !note().hidden);
  for (const url of ['http://127.0.0.1:8080', 'http://127.1', 'https://localhost', 'http://[::1]:8080'])
    assert.equal(await warned(url), true, url);
  for (const url of ['https://hub.example.net', 'http://192.168.1.5:8080', 'http://127.example.com', 'http://localhost.example.com', ''])
    assert.equal(await warned(url), false, url);
  await fillAdmin(app, { public_url: 'http://localhost:8090' });
  await submit(app);
  await until(() => calls(hub, 'POST /api/v1/setup/bootstrap') === 1, 'the admin');
});

test('FR_SETUP_03 U7_4 a public URL other than this page says which address to open', async (t) => {
  const hub = freshHub();
  const app = await release(t, hub);
  await toAdmin(app);
  await fillAdmin(app, { public_url: 'https://Hub.Example.net' });
  await submit(app);
  await says(app, 'Admin account created');
  const link = gate(app).querySelector('a');
  assert.equal(link.href, 'https://hub.example.net/');
  assert.match(gate(app).textContent, /https:\/\/hub\.example\.net/);
  seenAgain(app);
  await app.settle();
  assert.match(gate(app).textContent, /Admin account created/);
  assert.equal(calls(hub, 'GET /api/v1/me'), 1);
});

test('FR_SETUP_04 U7_7 the one who loses the race is told setup is done and gets the sign-in page', async (t) => {
  const hub = freshHub();
  const app = await release(t, hub);
  await toAdmin(app);
  await fillAdmin(app);
  hub.fresh = false;
  hub.routes['POST /api/v1/setup/bootstrap'] = () => problem(404, 'setup_completed');
  await submit(app);
  await says(app, 'This hub is already set up. Sign in.');
  assert.ok(field(app, 'email') && field(app, 'password'));
  assert.doesNotMatch(gate(app).innerHTML, /AAAA-BBBB/);
});

test('FR_AUTH_01 FR_AUTH_04 U7_5 sign-in errors name the next step and never the account', async (t) => {
  let answer = () => problem(401, 'invalid_credentials', { detail: 'no such user' });
  const hub = signedOutHub(() => answer());
  const app = await release(t, hub);
  await says(app, 'Sign in');
  assert.equal(app.document.activeElement, field(app, 'email'));
  assert.equal(field(app, 'email').autocomplete, 'username');
  assert.equal(field(app, 'password').autocomplete, 'current-password');
  assert.equal(gate(app).querySelector('.brand').textContent.trim(), 'hostwatch');
  await type(app, 'email', 'a@example.com');
  await type(app, 'password', 'wrong');
  await submit(app);
  await says(app, 'Email or password is wrong.');
  assert.doesNotMatch(gate(app).textContent, /no such user|1\.0\.0|reset-password/);

  answer = () => problem(503, 'unavailable', {}, { 'Retry-After': '1' });
  await submit(app);
  await says(app, 'The hub is busy. Try again in a moment.');
  answer = () => problem(403, 'origin_mismatch');
  await submit(app);
  await says(app, 'not the hub’s public URL');
  assert.match(shown(app), /address wrong\?.*hub machine.*stop the hub.*hw public-url set http:\/\/hub\.test.*Then start it again\..*Docker.*A mistyped public URL/);
  answer = () => problem(429, 'rate_limited', {}, { 'Retry-After': '75' });
  await submit(app);
  await says(app, 'Too many attempts');
  assert.match(shown(app), /Try again in 1 min 1[45] s\./);
  assert.equal(submitButton(app).disabled, true);

  gate(app).querySelector('[data-show]').click();
  assert.equal(field(app, 'password').type, 'text');
});

test('FR_AUTH_04 U7_5 T_4 a lock belongs to one e-mail: typing another enables the button', async (t) => {
  const app = await release(t, signedOutHub(() => problem(429, 'rate_limited', {}, { 'Retry-After': '900' })));
  await says(app, 'Sign in');
  await type(app, 'email', 'a@example.com');
  await type(app, 'password', 'wrong');
  await submit(app);
  await says(app, 'Too many attempts');
  assert.equal(submitButton(app).disabled, true);
  await type(app, 'email', 'b@example.com');
  assert.equal(submitButton(app).disabled, false);
  assert.doesNotMatch(gate(app).textContent, /Too many attempts|Try again in/);
});

test('FR_AUTH_01 U7_5 T_7 an empty sign-in field asks for it without asking the hub', async (t) => {
  const hub = signedOutHub();
  const app = await release(t, hub);
  await says(app, 'Sign in');
  await submit(app);
  await says(app, 'Enter your email.');
  assert.match(gate(app).textContent, /Enter your password\./);
  assert.equal(app.document.activeElement, field(app, 'email'));
  assert.equal(calls(hub, 'POST /api/v1/auth/login'), 0);
});

test('FR_UI_02 FR_UI_03 U7_5 T_5 the app shell waits for /me, so a signed-out visitor never sees it', async (t) => {
  const hub = signedOutHub();
  let answer;
  hub.routes['GET /api/v1/me'] = () => new Promise((resolve) => (answer = resolve));
  const app = await release(t, hub);
  const shell = () => app.document.querySelector('.app').style.visibility;
  await until(() => answer, 'the request');
  assert.equal(shell(), 'hidden');
  answer(problem(401, 'unauthenticated'));
  await says(app, 'Sign in');
  assert.equal(shell(), 'hidden');
});

test('FR_UI_03 T_5 the app shell shows its loading state once /me answers, and its message when the hub is down', async (t) => {
  const slow = fakeHub();
  slow.routes['GET /api/v1/hosts'] = () => new Promise(() => {});
  const down = fakeHub();
  down.down = true;
  for (const [hub, text] of [[slow, ''], [down, 'Could not reach the hub']]) {
    const app = await release(t, hub);
    await until(() => app.document.querySelector('.app').style.visibility === '' && app.view().includes(text), 'the shell');
  }
});

test('FR_AUTH_02 U7_5 a session the browser does not keep is explained, not looped', async (t) => {
  const hub = signedOutHub(() => json({ csrf_token: 'x' }));
  const app = await release(t, hub);
  await says(app, 'Sign in');
  await type(app, 'email', 'a@example.com');
  await type(app, 'password', 'correct horse battery');
  await submit(app);
  await says(app, 'did not keep the session');
});

test('FR_UI_03 FR_AUTH_02 O_10 a signed-out tab never says live and reads the session again when seen', async (t) => {
  const hub = signedOutHub();
  const app = await release(t, hub, { url: 'http://hub.test/#/settings' });
  await says(app, 'Sign in');
  const status = () => [app.run('LIVE.state'), app.document.getElementById('sb-live').dataset.tip];
  assert.deepEqual(status(), ['loading', 'Loading']);
  await type(app, 'email', 'a@example.com');
  seenAgain(app);
  await until(() => calls(hub, 'GET /api/v1/me') === 2, 'the check');
  await app.settle();
  assert.equal(field(app, 'email').value, 'a@example.com');
  hub.signedIn = true;
  seenAgain(app);
  await until(() => gate(app).hidden && app.view().includes('Appearance'), 'settings');
  assert.equal(app.window.location.hash, '#/settings');
  await until(() => status()[0] === 'live', 'live');
});

const waitLine = (app) => app.document.querySelector('.hub-wait');

test('FR_UI_03 FR_UI_04 U7 Q_2 a hub that does not answer /setup/status says so instead of a blank page', async (t) => {
  const hub = signedOutHub();
  let answer;
  hub.routes['GET /api/v1/setup/status'] = () => new Promise((resolve) => (answer = resolve));
  const app = await release(t, hub);
  await until(() => answer, 'the request');
  assert.equal(waitLine(app).hidden, false);
  assert.match(waitLine(app).textContent, /Waiting for the hub…/);
  delete hub.routes['GET /api/v1/setup/status'];
  answer(problem(500, 'internal'));
  await app.settle();
  assert.equal(waitLine(app).hidden, false);
  assert.equal(gate(app).hidden, true);
  await says(app, 'Sign in');
});

test('FR_UI_02 FR_UI_03 U7_5 Q_5 a session that ends hides the app until the hub says what to show', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  await until(() => app.document.querySelector('tr.row'), 'the Overview');
  assert.equal(waitLine(app).hidden, true);
  let answer;
  hub.routes['GET /api/v1/setup/status'] = () => new Promise((resolve) => (answer = resolve));
  hub.signedIn = false;
  hub.push('bye', {});
  await until(() => answer, 'the request');
  assert.equal(app.document.querySelector('.app').style.visibility, 'hidden');
  assert.equal(waitLine(app).hidden, false);
  answer(json({ needs_setup: false, version: '1.0.0' }));
  await says(app, 'Your session ended');
});

test('FR_AUTH_01 FR_HUB_03 U7_5 Q_3 a change refused for its address gets the same way out as sign-in', async (t) => {
  const hub = fakeHub();
  hub.routes['POST /api/v1/auth/logout'] = () => problem(403, 'origin_mismatch');
  const app = await release(t, hub, { url: 'http://hub.test/#/settings' });
  await until(() => app.view().includes('Sign out'), 'settings');
  await app.click('[data-act=signout]');
  await until(() => app.document.querySelector('.toast'), 'the message');
  const toast = app.document.querySelector('.toast').textContent.replace(/\s+/g, ' ');
  assert.match(toast, /not the hub’s public URL.*hw public-url set http:\/\/hub\.test.*A mistyped public URL/);
  assert.doesNotMatch(toast, /out of date|Reload/);
  assert.equal(gate(app).hidden, true);
});

test('FR_UI_02 U7_5 public pages show no data, ignore app shortcuts, and sign out leads back to them', async (t) => {
  const hub = fakeHub({ hosts: [host('secret-db')] });
  const app = await release(t, hub, { url: 'http://hub.test/#/settings' });
  await until(() => app.view().includes('Appearance'), 'settings');
  assert.match(app.view(), /Signed in as|Ada Lovelace/);
  await app.click('[data-act=signout]');
  await says(app, 'Sign in');
  assert.equal(calls(hub, 'POST /api/v1/auth/logout'), 1);
  assert.doesNotMatch(app.document.body.textContent, /secret-db|Ada Lovelace/);
  assert.doesNotMatch(gate(app).textContent, /session ended/);
  for (const init of [{ key: 'k', ctrlKey: true }, { key: ',' }, { key: '[' }])
    app.document.body.dispatchEvent(new app.window.KeyboardEvent('keydown', { ...init, bubbles: true }));
  assert.equal(app.document.getElementById('cmdk-scrim').hidden, true);
  assert.equal(app.document.querySelector('.tune[data-open]'), null);
  assert.equal(app.window.location.hash, '#/settings');
});

test('FR_ALERT_13 FR_BACKUP_05 the stale banner speaks of S3 when the backups on the hub are fresh', async (t) => {
  const hub = fakeHub();
  const status = { now: at(), version: '1.0.0', warnings: ['backup_stale'], backup: { stale: true, stale_after_hours: 36, last_success_at: at(-3600_000) } };
  hub.routes['GET /api/v1/hub/status'] = () => json(status);
  const app = await release(t, hub);
  const bar = () => app.document.querySelector('#sysbar .sys')?.textContent.replace(/\s+/g, ' ') ?? '';
  await until(() => /Backups to S3 are stale\. ?No backup has reached S3 for more than 36 hours\./.test(bar()), 'the copy is what is old');
  for (const last of [at(-37 * 3600_000), at(2 * 3600_000), null]) {
    status.backup.last_success_at = last;
    hub.push('hub.status_changed', {});
    await until(() => /No successful backup for more than 36 hours/.test(bar()), `the backup itself is what is old: ${last}`);
    status.backup.last_success_at = at(-3600_000);
    hub.push('hub.status_changed', {});
    await until(() => /reached S3/.test(bar()), 'and back');
  }
});

test('FR_ALERT_13 FR_BACKUP_05 ARY101_N5 a stale backup whose last run failed is one banner, and a stale S3 copy beside a failed run is two', async (t) => {
  const old = 'Backups are stale. No successful backup for more than 36 hours';
  const failed = 'The last backup failed. Check the backup folder and the hub log. Open Backups';
  const plain = `${old}. Check the backup folder and the hub log. Open Backups`;
  const s3 = 'Backups to S3 are stale. No backup has reached S3 for more than 36 hours. Open Backups';
  const fresh = at(-3600_000), stale = ['backup_stale'];
  const cases = [
    ['admin', stale, 'failed', null, [`${old}, and the last one failed. Open Backups`]],
    ['admin', stale, 'failed', at(-40 * 3600_000), [`${old}, and the last one failed. Open Backups`]],
    ['admin', stale, 'failed', fresh, [s3, failed]],
    ['admin', stale, 'ok', null, [plain]],
    ['admin', stale, 'running', null, [plain]],
    ['admin', [], 'failed', null, [failed]],
    ['viewer', stale, 'failed', null, [plain]],
  ];
  for (const [role, warnings, last_status, last_success_at, expected] of cases) {
    const hub = fakeHub({ role });
    hub.routes['GET /api/v1/hub/status'] = () => json({ now: at(), version: '1.0.0', warnings, backup: { stale: warnings.length > 0, stale_after_hours: 36, last_status, last_success_at } });
    const app = await release(t, hub);
    const bars = () => [...app.document.querySelectorAll('#sysbar .sys')].map((e) => e.textContent.replace(/\s+/g, ' ').trim());
    await until(() => bars().length, 'a banner');
    assert.deepEqual(bars(), expected, `${role} ${last_status} ${last_success_at}`);
  }
});

test('FR_UI_04 FR_HUB_05 ARY110 a hub without internet says since when, calmly, to every role, and reads the event list again', async (t) => {
  for (const role of ['admin', 'viewer']) {
    const hub = fakeHub({ role });
    const status = { now: at(), version: '1.0.0', warnings: [], backup: { stale: false, stale_after_hours: 36 } };
    hub.routes['GET /api/v1/hub/status'] = () => json(status);
    const app = await release(t, hub);
    const bars = () => [...app.document.querySelectorAll('#sysbar .sys')];
    const said = () => bars().map((e) => e.textContent.replace(/\s+/g, ' ')).join('\n');
    const reads = () => hub.calls.filter((c) => c.key === 'GET /api/v1/events' && String(c.search).includes('limit=6')).length;
    await until(() => reads() > 0, 'the first read');
    const before = reads();
    Object.assign(status, { offline_since: at(-600_000), warnings: ['heartbeat_failing'] });
    hub.push('hub.status_changed', {});
    await until(() => /^The hub has no internet\. Nothing outside your network has answered since \d\d:\d\d \S+\. Until something does, servers and checks there are not judged and raise no alert\.$/.test(said()), said());
    assert.equal(bars()[0].classList.contains('crit'), false, 'calm, not red');
    await until(() => reads() > before, 'the event list is read again');
    status.offline_since = at(-49 * 3600_000);
    hub.push('hub.status_changed', {});
    await until(() => /since \d{1,2} \S+ \d\d:\d\d/.test(said()), 'an old one names the day');
    Object.assign(status, { offline_since: null, dns_failing_since: at(-600_000) });
    hub.push('hub.status_changed', {});
    await until(() => /^The hub cannot look up names\. This has failed since \d\d:\d\d \S+\. Until it works, checks of a name outside your network are not judged and raise no alert; servers and checks of an IP address still are\. Check the DNS of the machine the hub runs on\.$/.test(said()), said());
    Object.assign(status, { dns_failing_since: null, warnings: [] });
    hub.push('hub.status_changed', {});
    await until(() => bars().length === 0, 'gone once it is back');
  }
});

test('FR_HUB_03 FR_HUB_04 FR_NOTIF_09 FR_ALERT_13 U7_6 an admin sees every system banner with its next step', async (t) => {
  const hub = fakeHub();
  const status = {
    now: at(), version: '1.0.0', restored_at: at(-3600_000), restored_backup_at: '2026-03-01T03:04:05Z', restore_grace_until: at(600_000),
    warnings: ['public_url_not_https', 'secrets_need_reentry', 'wake_channels_failing', 'backup_stale', 'heartbeat_failing', 'max_hosts_reached'],
    secrets: { state: 'mismatch', needs_reentry: [{ kind: 'channel', id: 'chn_1', label: 'Phone <b>' }, { kind: 'heartbeat', id: null, label: 'Heartbeat URL' }] },
    backup: { stale: true, stale_after_hours: 36, last_status: 'failed' },
    heartbeat: { configured: true, last_error: 'http_4xx (404)' },
  };
  hub.routes['GET /api/v1/hub/status'] = () => json(status);
  const app = await release(t, hub);
  const bars = () => [...app.document.querySelectorAll('#sysbar .sys')].map((e) => e.textContent.replace(/\s+/g, ' '));
  await until(() => bars().length === 8, 'the banners');
  assert.doesNotMatch(bars().join('\n'), /run a backup|Back up now/, 'the banner links to the screen and starts nothing');
  const all = bars().join('\n');
  assert.deepEqual([...app.document.querySelectorAll('#sysbar .sys')].map((e) => e.classList.contains('crit')).slice(0, 3), [true, true, false]);
  for (const text of [/plain HTTP.*behind HTTPS/, /master\.key.*Phone <b>, Heartbeat URL/, /Wake alerts cannot be delivered.*send a test/, /heartbeat URL is not answering.*the service refused it \(HTTP 404\).*Check/, /host limit.*Delete a host/i, /Restored from a backup.*Credentials revoked after 1 Mar \d\d:04 \S+ may be active again\. Review users, API tokens and hosts/, /Offline alerts are paused.*until/, /36 hours, and the last one failed/])
    assert.match(all, text);
  status.heartbeat.last_error = 'blocked_target';
  hub.push('hub.status_changed', {});
  await until(() => /does not connect to this address.*private addresses/.test(bars().join('\n')), 'what to do about a blocked address');
  const spec = readFileSync(new URL('../../../spec/openapi.yaml', import.meta.url), 'utf8');
  const codes = [...spec.match(/skipped_reason:[\s\S]*?- null/)[0].matchAll(/- (\w+_\w+)/g)].map((m) => m[1]);
  assert.ok(codes.length > 1, 'the contract lists no codes');
  const said = new Set();
  for (const code of codes) {
    status.heartbeat.skipped_reason = code;
    hub.push('hub.status_changed', {});
    await until(() => bars().some((b) => b.startsWith('The hub is holding back its heartbeat.') && !said.has(b)), `a reason for ${code}`);
    const bar = bars().find((b) => b.startsWith('The hub is holding back its heartbeat.'));
    assert.doesNotMatch(bar, /undefined|_/);
    assert.match(bar, code === 'restarted_repeatedly' ? /restarted or stalled several times.*until it has run for 5 to 7 minutes without a restart or a stall/
      : code === 'hub_stalling' ? /stalled or restarted several times.*until it has run for 5 to 7 minutes without a stall or a restart/ : /until this is fixed/);
    said.add(bar);
  }
  assert.equal(app.document.querySelector('#sysbar .sys.crit') !== null, true);
  status.heartbeat.skipped_reason = null;
  hub.push('hub.status_changed', {});
  await until(() => !bars().some((b) => b.includes('holding back')), 'nothing is held');
  const stalls = () => bars().filter((b) => /stall/.test(b));
  status.warnings = ['hub_stalling'];
  hub.push('hub.status_changed', {});
  await until(() => stalls().length === 1, 'the stalls are said without a heartbeat URL');
  assert.match(stalls()[0], /^The hub keeps stalling or restarting\./);
  for (const code of ['hub_stalling', 'restarted_repeatedly']) {
    status.heartbeat.skipped_reason = code;
    hub.push('hub.status_changed', {});
    await until(() => stalls().some((b) => b.startsWith(`The hub is holding back its heartbeat. The hub has ${code === 'hub_stalling' ? 'stalled' : 'restarted'}`)), 'the heartbeat says why');
    assert.equal(stalls().length, 1, 'one banner for one cause');
  }
  status.heartbeat.skipped_reason = null;
  status.warnings = [];
  status.secrets = { state: 'ok', needs_reentry: [] };
  delete status.restored_at;
  delete status.restore_grace_until;
  status.backup.last_status = 'ok';
  hub.push('hub.status_changed', {});
  await until(() => bars().length === 0, 'no banners');
});

test('FR_HUB_03 U7_6 a viewer sees only what a viewer can act on', async (t) => {
  const hub = fakeHub({ role: 'viewer' });
  hub.routes['GET /api/v1/hub/status'] = () => json({ now: at(), version: '1.0.0', warnings: [], restored_at: at(-3600_000), restore_grace_until: at(600_000), secrets: { state: 'mismatch', needs_reentry: [] } });
  const app = await release(t, hub);
  await until(() => app.document.querySelector('tr.row') && app.document.querySelector('#sysbar .sys'), 'the page');
  assert.equal(app.document.querySelectorAll('#sysbar .sys').length, 1);
  assert.match(app.document.getElementById('sysbar').textContent, /Offline alerts are paused/);
});

for (const [path, text] of [['/nowhere', 'Page not found'], ['/invite', 'This link does not work']]) {
  test(`FR_UI_04 U7 ${path} is an error page that loads nothing`, async (t) => {
    const hub = fakeHub();
    const app = await release(t, hub, { url: `http://hub.test${path}` });
    await says(app, text);
    assert.equal(gate(app).querySelector('a').getAttribute('href'), '/');
    assert.deepEqual(hub.calls, []);
  });
}

const invitation = { role: 'viewer', email: null, expires_at: '2027-01-27T08:42:00Z' };

function inviteHub({ preview = () => json(invitation), accept = () => json({ csrf_token: 'csrf-TEST' }, 201) } = {}) {
  const hub = fakeHub();
  hub.signedIn = false;
  hub.sent = [];
  const record = (answer) => (init) => (hub.sent.push(JSON.parse(init.body)), answer());
  hub.routes['POST /api/v1/invites/preview'] = record(preview);
  hub.routes['POST /api/v1/invites/accept'] = record(accept);
  return hub;
}

const invite = (t, hub, hash = '#token=hwi_TESTTESTTEST') => release(t, hub, { url: `http://hub.test/invite${hash}` });

test('FR_USER_02 the invite token leaves the address at once and travels in the body only', async (t) => {
  const hub = inviteHub();
  const app = await invite(t, hub);
  assert.equal(app.window.location.href, 'http://hub.test/invite');
  await says(app, 'Role: viewer. Valid until');
  assert.equal(app.document.title, 'Invite · hostwatch');
  assert.equal(app.window.history.state, null);
  assert.deepEqual(hub.sent, [{ token: 'hwi_TESTTESTTEST' }]);
  assert.doesNotMatch(app.document.documentElement.outerHTML + JSON.stringify([{ ...app.window.localStorage }, { ...app.window.sessionStorage }]), /hwi_/);
  assert.deepEqual(hub.calls.map((c) => c.key), ['POST /api/v1/invites/preview']);
  assert.equal(app.document.activeElement, field(app, 'display_name'));
});

test('FR_USER_02 FR_AUTH_05 a password manager saves the new password under the email', async (t) => {
  const hub = inviteHub();
  const app = await invite(t, hub);
  await says(app, 'Create account');
  const inputs = [...gate(app).querySelectorAll('input')];
  assert.deepEqual(inputs.map((i) => [i.name, i.type, i.autocomplete]), [['display_name', 'text', 'name'], ['email', 'email', 'username'], ['password', 'password', 'new-password']]);
  assert.equal(gate(app).querySelector('form').method, 'post');
  await type(app, 'display_name', 'Grace');
  await type(app, 'email', 'grace@example.com');
  await type(app, 'password', 'correct horse battery');
  await submit(app);
  assert.deepEqual(hub.sent[1], { token: 'hwi_TESTTESTTEST', display_name: 'Grace', email: 'grace@example.com', password: 'correct horse battery' });
});

test('FR_USER_02 an invite made for an address shows it, keeps it for the password manager and does not send it back', async (t) => {
  const hub = inviteHub({ preview: () => json({ ...invitation, role: 'admin', email: 'lin@example.com' }) });
  const app = await invite(t, hub);
  await says(app, 'Your account: lin@example.com');
  const username = gate(app).querySelector('[autocomplete=username]');
  assert.deepEqual([username.hidden, username.readOnly, username.value, gate(app).querySelector('[name=email]')], [true, true, 'lin@example.com', null]);
  await type(app, 'display_name', 'Lin');
  await type(app, 'password', 'correct horse battery');
  await submit(app);
  assert.deepEqual(hub.sent[1], { token: 'hwi_TESTTESTTEST', display_name: 'Lin', password: 'correct horse battery' });
});

test('FR_USER_02_2 every dead or missing token shows the same page without a form', async (t) => {
  for (const [hash, preview, asked] of [
    ['#token=hwi_USED', () => problem(410, 'invite_gone'), 1],
    ['', () => json(invitation), 0],
    ['#token=', () => json(invitation), 0],
  ]) {
    const hub = inviteHub({ preview });
    const app = await invite(t, hub, hash);
    await says(app, 'This link does not work');
    assert.match(shown(app), /expired or was already used.*new link/);
    assert.equal(gate(app).querySelector('input'), null);
    assert.equal(app.document.title, 'Link · hostwatch');
    assert.equal(hub.sent.length, asked);
  }
});

test('FR_USER_02 refused fields stay on the form, an email with an account says to sign in, and a used invite ends it', async (t) => {
  let answer = () => problem(422, 'validation_failed', { errors: [{ field: 'password', code: 'out_of_range', message: 'Must be 12 to 128 characters.' }] });
  const app = await invite(t, inviteHub({ accept: () => answer() }));
  await says(app, 'Create account');
  await submit(app);
  await says(app, 'Must be 12 to 128 characters.');
  assert.equal(field(app, 'password').getAttribute('aria-invalid'), 'true');
  answer = () => problem(409, 'email_taken');
  await submit(app);
  await says(app, 'already exists');
  assert.equal(gate(app).querySelector('.gate-msg a').getAttribute('href'), '/');
  assert.equal(submitButton(app).disabled, false);
  answer = () => problem(410, 'invite_gone');
  await submit(app);
  await says(app, 'This link does not work');
});

test('FR_USER_02 a preview that fails can be tried again, and a second link pasted in the same tab is read', async (t) => {
  let answer = () => problem(429, 'rate_limited', {}, { 'Retry-After': '6' });
  const hub = inviteHub({ preview: () => answer() });
  const app = await invite(t, hub);
  await says(app, 'Too many attempts from this address.');
  answer = () => json(invitation);
  gate(app).querySelector('button').click();
  await says(app, 'Create account');
  answer = () => json({ ...invitation, role: 'admin' });
  app.window.location.hash = '#token=hwi_SECOND';
  await says(app, 'Role: admin.');
  assert.equal(app.window.location.href, 'http://hub.test/invite');
  assert.deepEqual(hub.sent.at(-1), { token: 'hwi_SECOND' });
});
