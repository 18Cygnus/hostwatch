import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { apiToken, at, browserSession, fakeHub, invite, person, problem, withBackups } from './fakehub.mjs';
import { calls, json, pause } from './fakebackups.mjs';

const DAY = 86400000;
const AGENTS = {
  chrome: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36',
  iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1',
};
const ACCOUNT = '#/settings/account';
const USERS = '#/settings/users';
const token = (id, more) => apiToken(id, more);

async function open(t, { users, sessions, tokens = [], invites = [], commands = [], setup, stored, ...more } = {}, hash = ACCOUNT) {
  const hub = fakeHub(more);
  Object.assign(hub, {
    users: users ?? [person(1, 'Ada Lovelace', { role: hub.role }), person(2, 'Grace Hopper', { role: 'admin' }), person(3, 'Alan Turing')],
    sessions: sessions ?? [browserSession('here', { current: true, user_agent: AGENTS.chrome }), browserSession('phone', { user_agent: AGENTS.iphone, ip: '198.51.100.4' })],
    apiTokens: tokens, invites, tokens: commands,
  });
  setup?.(hub);
  const app = await release(t, hub, { session: stored });
  app.window.Date = Date;
  const logged = [];
  for (const level of ['log', 'info', 'warn', 'error', 'debug']) app.window.console[level] = (...args) => logged.push(args.join(' '));
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const clean = (element) => element?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const text = (selector) => clean($(selector));
  const texts = (selector) => all(selector).map(clean);
  const type = (selector, value) => {
    const input = $(selector);
    if (input.type === 'checkbox') input.checked = value;
    else input.value = value;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
    if (input.type === 'checkbox') input.dispatchEvent(new app.window.Event('change', { bubbles: true }));
  };
  const press = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).click();
    await app.settle();
  };
  const submit = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).dispatchEvent(new app.window.Event('submit', { bubbles: true, cancelable: true }));
    await app.settle();
  };
  const modal = () => ($('#modal-scrim').hidden ? '' : text('#modal-scrim'));
  const toasts = () => texts('.toast .t-msg').join(' | ');
  const sent = (key) => calls(hub, key).map((c) => c.body);
  const reread = async (key) => {
    const reads = calls(hub, key).length;
    app.run("STORE.pull(['all'])");
    await until(() => calls(hub, key).length > reads, 'read again');
    await pause(50);
  };
  const leaving = () => {
    const event = new app.window.Event('beforeunload', { cancelable: true });
    app.window.dispatchEvent(event);
    return event.defaultPrevented;
  };
  const everywhere = () => app.document.documentElement.outerHTML + app.window.location.href + JSON.stringify(app.window.history.state) + JSON.stringify({ ...app.window.localStorage }) + JSON.stringify({ ...app.window.sessionStorage }) + logged.join();
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  await until(() => $(hash === USERS && hub.role === 'admin' ? '#us-people .a-mrow' : '#ac-sessions .a-mrow'), 'the page');
  return { hub, app, $, all, text, texts, type, press, submit, modal, toasts, sent, reread, leaving, everywhere };
}

const tabs = (a) => a.texts('#view .set-nav button');
const held = (a, selector) => a.$(selector).getAttribute('aria-disabled') === 'true';
const names = (a, part) => a.texts(`#${part} .a-mrow b`);
const row = (a, part, name) => a.all(`#${part} .a-mrow`).find((r) => r.querySelector('b').textContent.includes(name));
const rowText = (a, part, name) => row(a, part, name)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
const pressIn = async (a, part, name) => {
  await until(() => row(a, part, name)?.querySelector('button'), `${part} ${name}`);
  row(a, part, name).querySelector('button').click();
  await a.app.settle();
};
const escape = (a) => a.app.document.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
const manage = async (a, name) => {
  await pressIn(a, 'us-people', name);
  await until(() => a.$('#pp-close'), 'the person');
};

test('FR_UI_06 U8c_7 an admin has Account and Users, each at its own address', async (t) => {
  const a = await open(t);
  assert.deepEqual(tabs(a), ['Account', 'Users', 'Hosts', 'Hub', 'Backups', 'Appearance']);
  assert.match(a.text('#ac-who'), /Signed in as a@example\.com, admin\./);
  await a.press('#view .set-nav [data-arg=users]');
  await until(() => a.$('#us-people .a-mrow'), 'the people');
  assert.equal(a.app.window.location.hash, USERS);
  assert.equal(a.app.document.title, 'Users · Settings · hostwatch');
  assert.equal(a.text('.set-head h1'), 'Users');
  await a.press('#view .set-nav [data-arg=account]');
  await until(() => a.$('#ac-sessions .a-mrow'), 'back');
  assert.equal(a.app.document.title, 'Account · Settings · hostwatch');
});

test('FR_UI_02 U8c_7 a viewer has Account only, can end a session and make a read token, and asks for nothing of an admin', async (t) => {
  const a = await open(t, { role: 'viewer', tokens: [token(1)] }, USERS);
  assert.deepEqual(tabs(a), ['Account', 'Appearance']);
  assert.equal(a.text('.set-head h1'), 'Account');
  assert.equal(a.$('#us-people'), null);
  assert.deepEqual(['users', 'invites', 'admin/api-tokens'].flatMap((path) => calls(a.hub, `GET /api/v1/${path}`)), []);
  assert.ok(row(a, 'ac-sessions', 'iPhone').querySelector('button'), 'the viewer keeps its own actions');
  assert.ok(row(a, 'ac-tokens', 'script 1').querySelector('button'));
  await pressIn(a, 'ac-tokens', 'script 1');
  assert.match(a.modal(), /Revoke “script 1”/);
  assert.doesNotMatch(a.modal(), /You are a viewer now/);
  await a.press('#pp-no');
  await a.press('#ac-tokens [data-act=tokennew]');
  assert.equal(a.$('#tk-scope'), null);
  assert.match(a.modal(), /A viewer’s token can only read/);
  assert.doesNotMatch(a.modal(), /You are a viewer now/);
  a.type('#tk-name', 'reader');
  await a.submit('#modal-scrim form');
  await until(() => a.$('#pp-secret'), 'the secret');
  assert.deepEqual(a.sent('POST /api/v1/me/tokens'), [{ name: 'reader', scope: 'read', expires_in_days: 90 }]);
});

test('FR_AUTH_07 U8c_1 a token is chosen, shown once, and afterwards nowhere on the page, in history, storage or the log', async (t) => {
  const a = await open(t);
  await a.press('#ac-tokens [data-act=tokennew]');
  assert.equal(a.$('#tk-name').getAttribute('autocomplete'), 'off');
  await a.submit('#modal-scrim form');
  assert.match(a.text('#tk-name-err'), /Give it a name/);
  assert.equal(calls(a.hub, 'POST /api/v1/me/tokens').length, 0);
  a.type('#tk-name', ' deploy ');
  await a.press('#tk-scope [data-v=write]');
  await a.press('#tk-days [data-v=""]');
  await a.submit('#modal-scrim form');
  await until(() => a.$('#pp-secret'), 'the secret');
  assert.deepEqual(a.sent('POST /api/v1/me/tokens'), [{ name: 'deploy', scope: 'write' }]);
  assert.equal(a.text('#pp-secret'), 'hwt_TESTSECRET1');
  assert.match(a.modal(), /shown only this once/);
  assert.equal(a.leaving(), true, 'a reload would lose it');
  escape(a);
  a.$('#modal-scrim').click();
  await a.app.go('#/overview');
  await a.app.go(ACCOUNT);
  assert.equal(a.text('#pp-secret'), 'hwt_TESTSECRET1', 'it does not go by accident');
  await a.press('#pp-copy');
  assert.match(a.text('#pp-copy'), /Press Ctrl\+C/);
  assert.equal(a.leaving(), true, 'nothing was copied');
  let copied = '';
  a.app.window.navigator.clipboard = { writeText: async (value) => { copied = value; } };
  await a.press('#pp-copy');
  await until(() => a.text('#pp-copy') === 'Copied', 'copied');
  assert.equal(copied, 'hwt_TESTSECRET1');
  assert.equal(a.leaving(), false);
  await a.press('#pp-done');
  await until(() => a.$('#modal-scrim').hidden, 'closed');
  await until(() => rowText(a, 'ac-tokens', 'deploy'), 'the token in the list');
  assert.match(rowText(a, 'ac-tokens', 'deploy'), /hwt_ab12….*Read and change.*Never used · never expires/);
  assert.doesNotMatch(a.everywhere(), /TESTSECRET/);
  assert.equal(a.leaving(), false);
});

test('FR_AUTH_07 U8c_1 a token whose sheet was closed before the answer is revoked, and a refused one says why', async (t) => {
  let answer;
  const a = await open(t, { setup: (hub) => {
    hub.routes['POST /api/v1/me/tokens'] = () => new Promise((done) => { answer = () => done(json({ token: apiToken('new1'), secret: 'hwt_TESTSECRET1' }, 201)); });
  } });
  await a.press('#ac-tokens [data-act=tokennew]');
  a.type('#tk-name', 'lost');
  await a.submit('#modal-scrim form');
  await a.submit('#modal-scrim form');
  await a.press('#m-x');
  answer();
  await until(() => calls(a.hub, 'DELETE /api/v1/me/tokens/tok_new1').length, 'revoked');
  assert.equal(calls(a.hub, 'POST /api/v1/me/tokens').length, 1);
  assert.match(a.toasts(), /closed before it could be shown, so it is being revoked/);
  assert.doesNotMatch(a.everywhere(), /TESTSECRET/);
  a.hub.routes['POST /api/v1/me/tokens'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '360' });
  await a.press('#ac-tokens [data-act=tokennew]');
  a.type('#tk-name', 'again');
  await a.submit('#modal-scrim form');
  await until(() => /Too many requests/.test(a.toasts()), 'said');
  assert.equal(a.$('#tk-name').value, 'again');
});

test('FR_AUTH_07 U8c_1 tokens say their scope, use and expiry, revoked ones are gone, and revoking says what stops first', async (t) => {
  const a = await open(t, { tokens: [
    token(1, { scope: 'write', effective_scope: 'read', last_used_at: at(-2 * DAY) }),
    token(2, { created_at: at(-2 * DAY), expires_at: at(-DAY) }),
    token(3, { revoked_at: at() }),
  ] });
  assert.deepEqual(names(a, 'ac-tokens'), ['script 1', 'script 2']);
  assert.match(rowText(a, 'ac-tokens', 'script 1'), /Read only while its owner is a viewer.*Used 2 d ago · expires on/);
  assert.match(rowText(a, 'ac-tokens', 'script 2'), /Read only.*Never used · expired /);
  await pressIn(a, 'ac-tokens', 'script 1');
  assert.match(a.modal(), /Revoke “script 1”\?.*refused from its next request\. It cannot be brought back\./);
  await a.press('#pp-no');
  assert.equal(calls(a.hub, 'DELETE /api/v1/me/tokens/tok_1').length, 0);
  await pressIn(a, 'ac-tokens', 'script 1');
  await a.press('#pp-yes');
  await until(() => /Token revoked/.test(a.toasts()), 'said');
  assert.equal(calls(a.hub, 'DELETE /api/v1/me/tokens/tok_1').length, 1);
  await until(() => names(a, 'ac-tokens').join() === 'script 2', 'gone');
});

test('FR_AUTH_03 U8c_2 sessions say the device, this one has Sign out and no Revoke, and revoking another asks first', async (t) => {
  const a = await open(t, { sessions: [
    browserSession('old', { user_agent: null, ip: null, last_seen_at: at(-DAY) }),
    browserSession('here', { current: true, user_agent: AGENTS.chrome, last_seen_at: at(-2 * DAY) }),
    browserSession('phone', { user_agent: AGENTS.iphone, ip: '198.51.100.4', last_seen_at: at(-60000) }),
    browserSession('cli', { user_agent: 'curl/8.11.0', last_seen_at: at(-2 * DAY) }),
  ] });
  assert.deepEqual(names(a, 'ac-sessions'), ['Chrome on Linux', 'Safari on iPhone', 'Unknown device', 'curl/8.11.0']);
  assert.equal(row(a, 'ac-sessions', 'Chrome').querySelector('button'), null);
  assert.match(rowText(a, 'ac-sessions', 'Chrome'), /192\.0\.2\.7 · signed in .*This browser/);
  assert.match(rowText(a, 'ac-sessions', 'iPhone'), /198\.51\.100\.4.*Active in the last 5 minutes/);
  assert.match(rowText(a, 'ac-sessions', 'Unknown'), /Active 1 d ago/);
  assert.match(a.text('#ac-sessions'), /Revoking one signs that browser out at once/);
  await pressIn(a, 'ac-sessions', 'iPhone');
  assert.match(a.modal(), /Safari on iPhone at 198\.51\.100\.4 is signed out\..*change your password too/);
  assert.equal(calls(a.hub, 'DELETE /api/v1/me/sessions/ses_phone').length, 0);
  await a.press('#pp-yes');
  await until(() => !row(a, 'ac-sessions', 'iPhone'), 'gone');
  await a.press('#ac-sessions [data-act=sessionothers]');
  assert.match(a.modal(), /Every browser but this one has to sign in again\. API tokens keep working\./);
  await a.press('#pp-yes');
  await until(() => names(a, 'ac-sessions').length === 1, 'alone');
  assert.equal(a.$('[data-act=sessionothers]'), null);
  await a.press('#view [data-act=signout]');
  await until(() => a.$('#gate').textContent.includes('Sign in'), 'signed out');
  assert.equal(calls(a.hub, 'POST /api/v1/auth/logout').length, 1);
});

test('FR_AUTH_10 U8c_5 the password form is what a password manager expects, and typing survives a reread', async (t) => {
  const a = await open(t);
  const form = a.$('#ac-password');
  assert.deepEqual([...form.querySelectorAll('input:not([type=checkbox])')].map((i) => [i.type, i.autocomplete, i.hidden]), [['email', 'username', true], ['password', 'current-password', false], ['password', 'new-password', false]]);
  assert.equal(form.querySelector('[autocomplete=username]').value, 'a@example.com');
  assert.equal(a.$('#ac-name').autocomplete, 'name');
  assert.equal(form.contains(a.$('#ac-name')), false);
  assert.match(a.text('#ac-pass'), /signs you out everywhere else\. API tokens keep working/);
  a.type('#ac-current', 'correct horse battery');
  a.type('#ac-new', 'another long passphrase');
  a.type('#ac-show', true);
  assert.equal(a.$('#ac-new').type, 'text');
  a.hub.sessions = [a.hub.sessions[0]];
  await a.reread('GET /api/v1/me/sessions');
  await until(() => names(a, 'ac-sessions').length === 1, 'drawn again');
  assert.deepEqual([a.$('#ac-current').value, a.$('#ac-new').value], ['correct horse battery', 'another long passphrase']);
});

test('FR_AUTH_10 U8c_5 a password change sends both, empties the fields, and each refusal is said at its field', async (t) => {
  const a = await open(t);
  const key = 'POST /api/v1/me/password';
  const change = async (current, next) => {
    a.type('#ac-current', current);
    a.type('#ac-new', next);
    await a.submit('#ac-password');
  };
  await change('', 'another long passphrase');
  assert.equal(a.text('#ac-current-err'), 'Enter your current password.');
  await change('old password here', 'x'.repeat(11));
  assert.equal(a.text('#ac-new-err'), 'Use 12 to 128 characters.');
  await change('old password here', 'x'.repeat(129));
  assert.equal(calls(a.hub, key).length, 0);
  a.hub.routes[key] = () => problem(401, 'invalid_credentials');
  await change('wrong password here', 'x'.repeat(12));
  await until(() => a.text('#ac-current-err') === 'That is not your current password.', 'refused');
  assert.ok(a.$('#ac-password'), 'still signed in');
  a.hub.routes[key] = () => new Response(null, { status: 204 });
  a.type('#ac-show', true);
  await change('correct horse battery', 'another long passphrase');
  await until(() => /Password changed\. Your other sessions are signed out\./.test(a.toasts()), 'said');
  assert.deepEqual(a.sent(key).at(-1), { current_password: 'correct horse battery', new_password: 'another long passphrase' });
  assert.deepEqual([a.$('#ac-current').value, a.$('#ac-new').value, a.$('#ac-new').type, a.text('#ac-password-save')], ['', '', 'password', 'Change password']);
  assert.doesNotMatch(a.everywhere(), /passphrase|horse/);
});

test('FR_AUTH_10 U8c the name is saved on its own, a draft is kept, said, and guards a reload', async (t) => {
  const a = await open(t);
  a.hub.routes['PATCH /api/v1/me'] = (init) => {
    a.hub.name = JSON.parse(init.body).display_name;
    return json({});
  };
  assert.equal(held(a, '#ac-name-save'), true);
  assert.equal(a.leaving(), false);
  a.type('#ac-name', 'Ada K');
  assert.equal(held(a, '#ac-name-save'), false);
  assert.match(a.text('#ac-head'), /Not saved yet/);
  assert.equal(a.leaving(), true);
  await a.app.go('#/overview');
  a.hub.name = 'Changed Elsewhere';
  a.hub.push('hub.status_changed', {});
  await a.app.go(ACCOUNT);
  await until(() => a.text('#ac-who').includes('Changed Elsewhere'), 'read again');
  assert.equal(a.$('#ac-name').value, 'Ada K', 'the draft is not overwritten');
  a.type('#ac-name', '   ');
  await a.submit('#ac-profile');
  assert.equal(a.text('#ac-name-err'), 'Enter a name of 1 to 100 characters.');
  a.type('#ac-name', 'x'.repeat(101));
  await a.submit('#ac-profile');
  assert.equal(a.sent('PATCH /api/v1/me').length, 0);
  a.type('#ac-name', ' Ada King ');
  await a.submit('#ac-profile');
  await until(() => /Saved/.test(a.toasts()), 'saved');
  assert.deepEqual(a.sent('PATCH /api/v1/me'), [{ display_name: 'Ada King' }]);
  await until(() => a.text('#side .side-foot').includes('Ada King'), 'the sidebar follows');
  assert.equal(a.leaving(), false);
  assert.doesNotMatch(a.text('#ac-head'), /Not saved/);
});

test('FR_USER_03 U8c people have a role, a state and a last sign-in', async (t) => {
  const noon = Date.parse(new Date().toISOString().slice(0, 10) + 'T03:00:00Z') - Date.now();
  const a = await open(t, { setup: (hub) => { hub.skew = noon; }, users: [
    person(3, 'Alan Turing', { last_login_at: null }),
    person(4, 'Barbara Liskov', { disabled_at: at(-DAY) }),
    person(1, 'Ada Lovelace', { role: 'admin', last_login_at: at(noon - 60000) }),
  ] }, USERS);
  assert.deepEqual(names(a, 'us-people'), ['Ada Lovelace (you)', 'Alan Turing', 'Barbara Liskov']);
  assert.match(rowText(a, 'us-people', 'Ada'), /a@example\.com.*Admin · signed in today at/);
  assert.match(rowText(a, 'us-people', 'Alan'), /Viewer · never signed in/);
  assert.match(rowText(a, 'us-people', 'Barbara'), /Viewer · Disabled/);
});

test('FR_USER_03 U8c everyone is listed when the hub answers in pages', async (t) => {
  let asked = 0;
  const a = await open(t, { setup: (hub) => {
    hub.routes['GET /api/v1/users'] = () => json(asked++ % 2 ? { items: [person(4, 'Barbara Liskov')], next_cursor: null } : { items: [person(1, 'Ada Lovelace', { role: 'admin' })], next_cursor: 'two' });
  } }, USERS);
  assert.deepEqual(names(a, 'us-people'), ['Ada Lovelace (you)', 'Barbara Liskov']);
});

test('FR_USER_03 U8c demoting an admin names what is revoked before it is done, then says what was', async (t) => {
  const a = await open(t, {
    invites: [invite(1, { created_by: { id: 'usr_2', display_name: 'Grace Hopper' } }), invite(2, { created_by: { id: 'usr_2', display_name: 'Grace Hopper' } }), invite(3, { status: 'used', used_at: at(), created_by: { id: 'usr_2', display_name: 'Grace Hopper' } }), invite(4)],
    commands: [{ id: 'tok_c1', status: 'active', created_by: { id: 'usr_2' } }, { id: 'tok_c2', status: 'expired', created_by: { id: 'usr_2' } }, { id: 'tok_c3', status: 'active', created_by: { id: 'usr_1' } }],
    tokens: [token(1, { user_id: 'usr_2', scope: 'write', effective_scope: 'write' }), token(2, { user_id: 'usr_2' }), token(3, { user_id: 'usr_2', revoked_at: at() }), token(4, { user_id: 'usr_2', scope: 'write', effective_scope: 'write', expires_at: at(-DAY) })],
  }, USERS);
  await manage(a, 'Grace');
  await a.press('#pp-role');
  assert.match(a.modal(), /Grace Hopper can look but not change anything, from the next request\. The 2 unused invite links and 1 Add host command they made stop working\. Their 1 API token that could change things can then only read\. Servers already added keep working\./);
  assert.equal(calls(a.hub, 'PATCH /api/v1/users/usr_2').length, 0);
  await a.press('#pp-no');
  await a.press('#pp-access');
  assert.match(a.modal(), /Grace Hopper is signed out everywhere and cannot sign in until an admin enables the account\. 2 API tokens are revoked for good\. The 2 unused invite links and 1 Add host command they made stop working\./);
  await a.press('#pp-no');
  await a.press('#pp-role');
  await a.press('#pp-yes');
  await until(() => /Saved\. Revoked: 2 invite links, 1 Add host command\./.test(a.toasts()), 'said');
  assert.deepEqual(a.sent('PATCH /api/v1/users/usr_2'), [{ role: 'viewer' }]);
  await until(() => /Viewer/.test(rowText(a, 'us-people', 'Grace')), 'the list follows');
});

test('FR_USER_03 U8c a viewer is made admin, disabled, enabled and signed out, each after a sentence', async (t) => {
  const a = await open(t, { tokens: [token(1, { user_id: 'usr_3' })] }, USERS);
  const patch = 'PATCH /api/v1/users/usr_3';
  const act = async (key, said) => {
    await manage(a, 'Alan');
    await a.press(`#pp-${key}`);
    assert.match(a.modal(), said);
    const before = calls(a.hub, patch).length;
    await a.press('#pp-yes');
    await until(() => a.$('#modal-scrim').hidden, 'closed');
    return before;
  };
  await manage(a, 'Alan');
  assert.match(a.modal(), /Role: viewer.*Account: active.*Sessions/);
  await a.press('#pp-close');
  await act('out', /Every browser where Alan Turing is signed in has to sign in again\. Their password and API tokens keep working\./);
  assert.equal(calls(a.hub, 'DELETE /api/v1/users/usr_3/sessions').length, 1);
  assert.match(a.toasts(), /Alan Turing is signed out\./);
  await act('access', /signed out everywhere and cannot sign in.*1 API token is revoked for good\./);
  await until(() => /Disabled/.test(rowText(a, 'us-people', 'Alan')), 'disabled');
  await manage(a, 'Alan');
  assert.equal(a.$('#pp-out'), null, 'nobody to sign out');
  await a.press('#pp-close');
  await act('access', /Alan Turing can sign in again with the same password\. Tokens, invite links and Add host commands revoked before stay revoked\./);
  await act('role', /can then change everything, including your account/);
  assert.deepEqual(a.sent(patch), [{ disabled: true }, { disabled: false }, { role: 'admin' }]);
});

test('FR_USER_04 U8c_3 the only active admin keeps its role and account, and a race is answered in words', async (t) => {
  const a = await open(t, { users: [person(1, 'Ada Lovelace', { role: 'admin' }), person(2, 'Grace Hopper', { role: 'admin', disabled_at: at(-DAY) })] }, USERS);
  await manage(a, 'Ada');
  assert.match(a.modal(), /You are the only active admin, so the role and the account stay as they are\. Make someone else admin first\./);
  assert.deepEqual([a.$('#pp-role'), a.$('#pp-access'), a.$('#pp-out')], [null, null, null]);
  await a.press('#pp-close');
  a.hub.users[1].disabled_at = null;
  await a.reread('GET /api/v1/users');
  await manage(a, 'Grace');
  a.hub.users[0].disabled_at = at();
  await a.press('#pp-role');
  await a.press('#pp-yes');
  await until(() => /The hub needs at least one active admin\./.test(a.toasts()), 'said');
  await until(() => /This is the only active admin/.test(a.modal()), 'the person is read again');
});

test('FR_USER_03 U8c_4 demoting yourself says what leaves, and the page goes to Account', async (t) => {
  const a = await open(t, { invites: [invite(1)] }, USERS);
  await manage(a, 'Ada');
  assert.equal(a.$('#pp-out'), null, 'your own sessions are on Account');
  await a.press('#pp-role');
  assert.match(a.modal(), /You become a viewer at once\. Users, Hub and Backups leave your screen, and only another admin can make you admin again\. The 1 unused invite link you made stops working\./);
  await a.press('#pp-yes');
  await until(() => a.app.window.location.hash === ACCOUNT && a.$('#ac-sessions .a-mrow'), 'account');
  assert.deepEqual(tabs(a), ['Account', 'Appearance']);
  assert.doesNotMatch(a.app.document.body.textContent, /Your session ended/);
});

test('FR_USER_03 U8c_4 disabling yourself ends on the sign-in page and says why', async (t) => {
  const a = await open(t, {}, USERS);
  a.hub.routes['PATCH /api/v1/users/usr_1'] = () => {
    a.hub.signedIn = false;
    return json({});
  };
  await manage(a, 'Ada');
  await a.press('#pp-access');
  assert.match(a.modal(), /You are signed out everywhere and cannot sign in until another admin enables the account\./);
  await a.press('#pp-yes');
  await until(() => a.$('#gate').textContent.includes('Your account is now disabled. Another admin can enable it.'), 'the reason');
});

test('FR_USER_01 U8c_1 an invite link is made, shown once, and afterwards nowhere', async (t) => {
  const a = await open(t, {}, USERS);
  a.hub.settings.invite_ttl_hours = 48;
  a.hub.push('hub.status_changed', {});
  await until(() => a.$('#hub-invite_ttl_hours')?.value === '48', 'the setting');
  await a.press('#us-invites [data-act=invite]');
  assert.equal(a.$('#in-hours').value, '48', 'what the hub offers');
  assert.equal(a.$('#in-role [aria-pressed=true]').textContent, 'Viewer');
  await a.press('#in-role [data-v=admin]');
  assert.match(a.text('#in-says'), /Changes everything/);
  assert.equal(a.$('#in-email').getAttribute('autocomplete'), 'off');
  a.type('#in-email', ' new@example.com ');
  for (const bad of ['0', '8761', '1.5', '']) {
    a.type('#in-hours', bad);
    await a.submit('#modal-scrim form');
    assert.equal(a.text('#in-hours-err'), 'Enter a whole number of hours from 1 to 8760.', bad);
  }
  a.type('#in-hours', '5');
  await a.submit('#modal-scrim form');
  await until(() => a.$('#pp-secret'), 'the link');
  assert.deepEqual(a.sent('POST /api/v1/invites'), [{ role: 'admin', email: 'new@example.com', ttl_hours: 5 }]);
  assert.equal(a.text('#pp-secret'), 'https://hub.example.net/invite#token=hwi_TESTSECRET1');
  assert.match(a.modal(), /shown only this once.*makes one admin account/);
  escape(a);
  assert.ok(a.$('#pp-secret'));
  await a.press('#pp-done');
  await until(() => a.$('#modal-scrim').hidden, 'closed');
  await until(() => rowText(a, 'us-invites', 'new@example.com'), 'listed');
  assert.doesNotMatch(a.everywhere(), /TESTSECRET/);
});

test('FR_USER_01 U8c_1 an invite without an address, and each refusal is said', async (t) => {
  const a = await open(t, {}, USERS);
  await a.press('#us-invites [data-act=invite]');
  a.hub.routes['POST /api/v1/invites'] = () => problem(409, 'email_taken');
  await a.submit('#modal-scrim form');
  await until(() => a.text('#in-email-err') === 'This address already has an account.', 'taken');
  a.hub.routes['POST /api/v1/invites'] = () => problem(422, 'invalid_config');
  await a.submit('#modal-scrim form');
  await until(() => /no public URL/.test(a.modal()), 'no address to link to');
  assert.equal(a.$('#modal-scrim .m-err a').getAttribute('href'), '#/settings/hub');
  delete a.hub.routes['POST /api/v1/invites'];
  await a.submit('#modal-scrim form');
  await until(() => a.$('#pp-secret'), 'made');
  assert.deepEqual(a.sent('POST /api/v1/invites').at(-1), { role: 'viewer' });
});

test('FR_USER_01 U8c_6 waiting, used, expired and revoked invites say so, and only a waiting one is revoked', async (t) => {
  const gone = { id: 'usr_9', display_name: 'Gone Admin' };
  const a = await open(t, {
    users: [person(1, 'Ada Lovelace', { role: 'admin' }), person(9, 'Gone Admin', { role: 'admin', disabled_at: at(-DAY) })],
    invites: [
      invite(1, { email: 'wait@example.com' }),
      invite(2, { email: 'used@example.com', status: 'used', used_at: at(-DAY), used_by: { id: 'usr_3', display_name: 'Alan Turing' } }),
      invite(3, { email: 'late@example.com', status: 'expired', expires_at: at(-DAY) }),
      invite(4, { email: 'gone@example.com', status: 'revoked', created_by: gone }),
    ],
  }, USERS);
  assert.match(rowText(a, 'us-invites', 'wait@'), /Viewer · made by Ada Lovelace.*Waiting, expires on/);
  assert.match(rowText(a, 'us-invites', 'used@'), /Used by Alan Turing yesterday at/);
  assert.match(rowText(a, 'us-invites', 'late@'), /Expired yesterday at/);
  assert.match(rowText(a, 'us-invites', 'gone@'), /made by Gone Admin \(disabled\).*Revoked/);
  assert.deepEqual(a.all('#us-invites .a-mrow button').length, 1);
  assert.equal(a.text('#us-invites summary'), '3 old invites: used, expired or revoked');
  a.$('#us-invites details').open = true;
  a.hub.invites[0].email = 'other@example.com';
  await a.reread('GET /api/v1/invites');
  await until(() => rowText(a, 'us-invites', 'other@'), 'drawn again');
  assert.equal(a.$('#us-invites details').open, true);
  await pressIn(a, 'us-invites', 'other@');
  assert.match(a.modal(), /The link for other@example\.com stops working\. Whoever has it cannot make an account with it\./);
  assert.equal(calls(a.hub, 'DELETE /api/v1/invites/inv_1').length, 0);
  await a.press('#pp-yes');
  await until(() => /No invite is waiting/.test(a.text('#us-invites')), 'gone');
});

test('FR_AUTH_07 FR_AUTH_11 U8c an admin sees everyone\'s tokens and revokes one', async (t) => {
  const a = await open(t, { tokens: [token(1), token(2, { user_id: 'usr_2', name: 'grafana' }), token(3, { user_id: 'usr_2', revoked_at: at() })] }, USERS);
  assert.deepEqual(names(a, 'us-tokens'), ['script 1', 'grafana']);
  assert.match(rowText(a, 'us-tokens', 'grafana'), /Grace Hopper · Read only/);
  await pressIn(a, 'us-tokens', 'grafana');
  await a.press('#pp-yes');
  await until(() => names(a, 'us-tokens').join() === 'script 1', 'gone');
  assert.equal(calls(a.hub, 'DELETE /api/v1/admin/api-tokens/tok_2').length, 1);
});

test('FR_USER_01 FR_HUB_06 U8c how long invite links work is set on Users, not under Hub', async (t) => {
  const a = await open(t, {}, USERS);
  Object.assign(a.hub.settings, { invite_ttl_hours: 168, agent_interval_seconds: 15 });
  a.hub.push('hub.status_changed', {});
  await until(() => a.$('#hub-invite_ttl_hours')?.value === '168', 'the setting');
  assert.equal(held(a, '#hub-save-invites'), true);
  a.type('#hub-invite_ttl_hours', '0');
  await a.submit('[data-hub=invites]');
  assert.equal(a.text('#hub-invite_ttl_hours-err'), 'Enter a whole number from 1 to 8760.');
  a.type('#hub-invite_ttl_hours', '24');
  assert.match(a.text('#us-head'), /Not saved yet/);
  assert.equal(a.leaving(), true);
  await a.app.go('#/settings/hub');
  await until(() => a.$('#hub-adv'), 'the hub page');
  assert.equal(a.$('#view [data-hub-f=invite_ttl_hours]'), null);
  assert.doesNotMatch(a.text('#hub-head'), /Not saved/);
  await a.app.go(USERS);
  await until(() => a.$('#hub-invite_ttl_hours')?.value === '24', 'the draft is kept');
  await a.submit('[data-hub=invites]');
  await until(() => /Saved/.test(a.toasts()), 'saved');
  assert.deepEqual(a.sent('PATCH /api/v1/hub/settings'), [{ invite_ttl_hours: 24 }]);
  assert.equal(a.leaving(), false);
  a.type('#hub-invite_ttl_hours', '72');
  a.hub.settings.invite_ttl_hours = 72;
  a.hub.push('hub.status_changed', {});
  await until(() => !a.leaving(), 'what another admin saved is no longer a change');
  assert.doesNotMatch(a.text('#us-life'), /Changed meanwhile/);
});

test('FR_UI_02 FR_UI_03 U8c an admin demoted while a sheet is open cannot press it, and offline holds own actions too', async (t) => {
  const a = await open(t, { tokens: [token(1)] }, USERS);
  await manage(a, 'Grace');
  await a.press('#pp-role');
  a.hub.role = 'viewer';
  a.hub.push('hub.status_changed', {});
  await until(() => held(a, '#pp-yes'), 'held');
  assert.match(a.modal(), /You are a viewer now/);
  await a.press('#pp-yes');
  assert.equal(calls(a.hub, 'PATCH /api/v1/users/usr_2').length, 0);
  a.app.run('closeModal({instant: true})');
  await a.app.go(ACCOUNT);
  await until(() => row(a, 'ac-tokens', 'script 1'), 'account');
  a.app.run("LIVE.state = 'offline'; syncReadOnly()");
  assert.equal(row(a, 'ac-tokens', 'script 1').querySelector('button').getAttribute('aria-disabled'), 'true');
  assert.equal(held(a, '#ac-password-save'), true);
  a.type('#ac-current', 'correct horse battery');
  a.type('#ac-new', 'another long passphrase');
  a.app.run("LIVE.state = 'offline'");
  await a.submit('#ac-password');
  await pause(20);
  assert.equal(calls(a.hub, 'POST /api/v1/me/password').length, 0);
});

test('FR_UI_06 U8c what was typed and not saved guards a reload on Hub and Backups, and signing out drops it', async (t) => {
  const a = await open(t);
  Object.assign(a.hub.settings, { public_url: 'http://hub.test', agent_interval_seconds: 15 });
  a.hub.push('hub.status_changed', {});
  await a.app.go('#/settings/hub');
  await until(() => a.$('#hub-public_url')?.value === 'http://hub.test', 'the hub page');
  assert.equal(a.leaving(), false);
  a.type('#hub-public_url', 'http://other.test');
  assert.equal(a.leaving(), true);
  a.type('#hub-public_url', 'http://hub.test');
  assert.equal(a.leaving(), false);
  a.app.run("BK.draft.keep_count = '3'; BK.base.keep_count = 14");
  assert.equal(a.leaving(), true);
  a.app.run('BK.draft = {}');
  a.type('#hub-public_url', 'http://other.test');
  await a.app.go(ACCOUNT);
  await until(() => a.$('#ac-name'), 'account');
  a.type('#ac-name', 'Draft');
  await a.app.run('STORE.logout()');
  await until(() => a.$('#gate').textContent.includes('Sign in'), 'signed out');
  assert.equal(a.leaving(), false);
  await a.app.run("STORE.login('a@example.com', 'correct horse battery')");
  await until(() => a.$('#ac-name'), 'signed in again');
  assert.equal(a.$('#ac-name').value, 'Ada Lovelace', 'the draft went with the sign out');
});

test('FR_AUTH_03 U8c a window that was signed out while beside another comes back when it gets focus', async (t) => {
  const a = await open(t);
  a.hub.signedIn = false;
  a.hub.cut();
  a.app.run('STORE.signedOut()');
  await until(() => a.$('#gate').textContent.includes('Sign in'), 'signed out');
  a.hub.signedIn = true;
  await pause(50);
  assert.ok(a.$('#gate:not([hidden])'), 'nothing asks by itself');
  a.app.window.dispatchEvent(new a.app.window.Event('focus'));
  await until(() => a.$('#gate').hidden && a.$('#ac-sessions .a-mrow'), 'back on the same page');
  assert.equal(a.app.window.location.hash, ACCOUNT);
});

const reloadsSeen = (t) => {
  const seen = [];
  t.mock.method(console, 'error', (error) => seen.push(String(error?.message ?? error)));
  return () => seen.filter((text) => /navigation/.test(text)).length;
};
const upgrade = (a) => {
  a.hub.version = '2.0.0';
  a.hub.push('hub.status_changed', {});
};
const kept = (a) => ({ ...a.app.window.sessionStorage });
const withSettings = (hub) => Object.assign(hub.settings, { public_url: 'http://hub.test', agent_interval_seconds: 15, max_hosts: 200, invite_ttl_hours: 168 });
const withBackupScreen = (hub) => {
  withSettings(hub);
  withBackups(hub);
};

test('FR_UI_06 U8c an upgraded hub reloads by itself without a question, and what was typed is there afterwards', async (t) => {
  const reloads = reloadsSeen(t);
  const a = await open(t, { setup: withBackupScreen });
  a.type('#ac-current', 'correct horse battery');
  a.type('#ac-new', 'another long passphrase');
  a.type('#ac-name', 'Draft Name');
  await a.app.go('#/settings/hub');
  await until(() => a.$('#hub-max_hosts'), 'the hub page');
  a.type('#hub-max_hosts', '300');
  await a.app.go('#/settings/backups');
  await until(() => a.$('#bk-keep_count'), 'backups');
  a.type('#bk-keep_count', '7');
  await a.app.go(USERS);
  await until(() => a.$('#hub-invite_ttl_hours'), 'users');
  a.type('#hub-invite_ttl_hours', '24');
  assert.equal(a.leaving(), true, 'a reload by hand still asks');
  upgrade(a);
  await until(() => reloads() > 0, 'the reload');
  assert.equal(a.leaving(), false, 'the reload of the app never does');
  assert.doesNotMatch(JSON.stringify(kept(a)), /horse|passphrase/);

  const b = await open(t, { setup: withBackupScreen, stored: kept(a) });
  assert.equal(b.$('#ac-name').value, 'Draft Name');
  assert.match(b.text('#ac-head'), /Not saved yet/);
  assert.equal(b.$('#ac-current').value, '');
  assert.deepEqual(kept(b), {}, 'read once');
  await b.app.go('#/settings/hub');
  await until(() => b.$('#hub-max_hosts')?.value === '300', 'the hub draft');
  assert.equal(b.$('#hub-adv').open, true);
  await b.app.go(USERS);
  await until(() => b.$('#hub-invite_ttl_hours')?.value === '24', 'the lifetime draft');
  await b.app.go('#/settings/backups');
  await until(() => b.$('#bk-keep_count')?.value === '7', 'the backups draft');
});

test('FR_UI_06 U8c drafts kept across a reload are only for the person who typed them, and drop what the page no longer has', async (t) => {
  const drafts = (user, more = {}) => ({ 'hw-drafts': JSON.stringify({ user, name: 'Draft Name', hub: [{ gone_field: 'x', max_hosts: '300' }, { max_hosts: 200 }], backups: [{ gone: 'y' }, {}], ...more }) });
  const other = await open(t, { setup: withSettings, stored: drafts('usr_9') });
  assert.equal(other.$('#ac-name').value, 'Ada Lovelace');
  assert.equal(other.leaving(), false);
  const same = await open(t, { setup: withSettings, stored: drafts('usr_1') });
  assert.equal(same.$('#ac-name').value, 'Draft Name');
  await same.app.go('#/settings/hub');
  await until(() => same.$('#hub-max_hosts')?.value === '300', 'the field that still exists');
  assert.doesNotMatch(same.text('#hub-advanced'), /Changed meanwhile/, 'nobody else changed it');
  assert.equal(same.app.run('Object.keys(HS.draft).join()'), 'max_hosts');
  assert.equal(same.app.run('Object.keys(BK.draft).join()'), '');
});

test('FR_UI_06 U8c a password on the screen is not kept when the hub is upgraded, and what another admin saved meanwhile is still said', async (t) => {
  const reloads = reloadsSeen(t);
  const a = await open(t, { setup: withSettings });
  a.type('#ac-name', 'Draft Name');
  a.type('#ac-current', 'correct horse battery');
  a.type('#ac-new', 'another long passphrase');
  upgrade(a);
  await until(() => reloads() > 0, 'the reload');
  assert.match(JSON.stringify(kept(a)), /Draft Name/);
  assert.doesNotMatch(JSON.stringify(kept(a)), /horse|passphrase/);

  const stored = { 'hw-drafts': JSON.stringify({ user: 'usr_1', name: null, hub: [{ max_hosts: '300' }, { max_hosts: 200 }], backups: [{}, {}] }) };
  const b = await open(t, { setup: (hub) => { withSettings(hub); hub.settings.max_hosts = 500; }, stored });
  await b.app.go('#/settings/hub');
  await until(() => b.$('#hub-max_hosts')?.value === '300', 'the draft');
  assert.match(b.text('#hub-advanced'), /Changed meanwhile to 500/);
});

test('FR_UI_01 U8c somebody else signing in reloads at once, keeping nothing and asking nothing', async (t) => {
  const reloads = reloadsSeen(t);
  const a = await open(t);
  a.type('#ac-name', 'Draft Name');
  a.app.run('reloadWhenClosed(true)');
  assert.equal(reloads(), 1);
  assert.equal(a.leaving(), false);
  assert.deepEqual(kept(a), {});
});

const later = () => {
  let answer;
  const reply = new Promise((done) => { answer = done; });
  return { reply, answer };
};

test('FR_AUTH_07 U8c_1 a slow revoke leaves alone the token that is shown meanwhile', async (t) => {
  const { reply, answer } = later();
  const a = await open(t, { tokens: [token(1)], setup: (hub) => { hub.routes['DELETE /api/v1/me/tokens/tok_1'] = () => reply; } });
  await pressIn(a, 'ac-tokens', 'script 1');
  await a.press('#pp-yes');
  await a.press('#m-x');
  await until(() => a.$('#modal-scrim').hidden, 'closed');
  await a.press('#ac-tokens [data-act=tokennew]');
  a.type('#tk-name', 'fresh');
  await a.submit('#modal-scrim form');
  await until(() => a.$('#pp-secret'), 'the secret');
  answer(new Response(null, { status: 204 }));
  await until(() => /Token revoked/.test(a.toasts()), 'said');
  await pause(200);
  assert.equal(a.text('#pp-secret'), 'hwt_TESTSECRET1');
});

test('FR_USER_03 U8c_4 what is on its way cannot be cancelled, and a late answer about yourself does not pull you off another page', async (t) => {
  const { reply, answer } = later();
  const a = await open(t, {}, USERS);
  a.hub.routes['PATCH /api/v1/users/usr_1'] = () => reply;
  await manage(a, 'Ada');
  await a.press('#pp-role');
  await a.press('#pp-yes');
  assert.equal(a.$('#pp-no').disabled, true, 'Cancel would not stop it');
  await a.press('#pp-no');
  assert.match(a.modal(), /You become a viewer at once/);
  await a.press('#m-x');
  await a.app.go('#/overview');
  a.hub.role = 'viewer';
  answer(json({}));
  await until(() => /Saved/.test(a.toasts()), 'said');
  await pause(100);
  assert.equal(a.app.window.location.hash, '#/overview');
});

test('FR_AUTH_10 U8c_5 a refused password is said on the page you went to', async (t) => {
  const { reply, answer } = later();
  const a = await open(t, { setup: (hub) => { hub.routes['POST /api/v1/me/password'] = () => reply; } });
  a.type('#ac-current', 'not the password');
  a.type('#ac-new', 'another long passphrase');
  await a.submit('#ac-password');
  await a.app.go('#/overview');
  await until(() => !a.$('#ac-password'), 'left');
  answer(problem(401, 'invalid_credentials'));
  await until(() => /Password not changed\. That is not your current password\./.test(a.toasts()), 'said');
});

test('FR_USER_03 U8c a name cannot turn the sentence about its owner around, and no other line either', async (t) => {
  const evil = 'Grace \u202eHopper';
  const a = await open(t, {
    users: [person(1, 'Ada Lovelace', { role: 'admin' }), person(2, evil)],
    tokens: [token(1, { user_id: 'usr_2' })],
    invites: [invite(1, { email: 'x@example.com', status: 'used', used_at: at(), used_by: { id: 'usr_2', display_name: evil } }), invite(2, { email: 'w\u202e@example.com' })],
    sessions: [browserSession('here', { current: true }), browserSession('odd', { user_agent: '\u202eodd/1' })],
  }, USERS);
  const isolated = (selector, text) => assert.ok(a.all(`${selector} bdi`).some((b) => b.textContent === text), `${selector} isolates ${JSON.stringify(text)}`);
  isolated('#us-tokens .mu', evil);
  isolated('#us-invites', evil);
  await pressIn(a, 'us-invites', 'w\u202e');
  isolated('#modal-scrim [role=alert]', 'w\u202e@example.com');
  a.app.run('closeModal({instant: true})');
  for (const key of ['role', 'access', 'out']) {
    await manage(a, 'Grace');
    await a.press(`#pp-${key}`);
    isolated('#modal-scrim [role=alert]', evil);
    if (key !== 'out') a.app.run('closeModal({instant: true})');
  }
  await a.press('#pp-yes');
  await until(() => a.$('.toast .t-msg bdi')?.textContent === evil, 'the toast');
  await a.app.go(ACCOUNT);
  await until(() => row(a, 'ac-sessions', 'odd'), 'sessions');
  await pressIn(a, 'ac-sessions', 'odd');
  isolated('#modal-scrim [role=alert]', '\u202eodd/1');
});

test('FR_USER_01 U8c_6 revoking a link somebody just used says that they have an account', async (t) => {
  const a = await open(t, { invites: [invite(1)] }, USERS);
  a.hub.routes['DELETE /api/v1/invites/inv_1'] = () => problem(409, 'invite_already_used');
  await pressIn(a, 'us-invites', 'Anyone');
  await a.press('#pp-yes');
  await until(() => /Too late: somebody already made an account with it\. Look under People\./.test(a.toasts()), 'said');
});

test('FR_USER_03 U8c a disabled person is not said to look or change anything now, and enabling an admin says admin', async (t) => {
  const off = { disabled_at: at(-DAY) };
  const a = await open(t, { users: [person(1, 'Ada Lovelace', { role: 'admin' }), person(2, 'Grace Hopper', { role: 'admin', ...off }), person(3, 'Alan Turing', off)] }, USERS);
  for (const [name, key, said] of [
    ['Grace', 'role', /Grace Hopper is a viewer once the account is enabled\./],
    ['Grace', 'access', /Grace Hopper can sign in again with the same password and change everything, as an admin\./],
    ['Alan', 'role', /Alan Turing can change everything once the account is enabled, including your account/],
    ['Alan', 'access', /Alan Turing can sign in again with the same password\. /],
  ]) {
    await manage(a, name);
    await a.press(`#pp-${key}`);
    assert.match(a.modal(), said);
    a.app.run('closeModal({instant: true})');
  }
});

test('FR_UI_06 U8c a failed read on a hub without hosts keeps the page and what was typed', async (t) => {
  const a = await open(t);
  a.type('#ac-new', 'another long passphrase');
  a.hub.hosts.length = 0;
  a.hub.push('host.created', {});
  await until(() => a.app.run('STORE.state.hosts.size') === 0, 'no hosts');
  a.hub.routes['GET /api/v1/hub/status'] = () => problem(503, 'unavailable');
  a.hub.push('hub.status_changed', {});
  await until(() => a.app.run('!!STORE.state.error'), 'failed');
  await pause(50);
  assert.equal(a.$('#ac-new')?.value, 'another long passphrase');
});

test('FR_USER_01 U8c_6 a link without an address is not called yours when another admin made it', async (t) => {
  const a = await open(t, { invites: [invite(1, { created_by: { id: 'usr_2', display_name: 'Grace Hopper' } })] }, USERS);
  await pressIn(a, 'us-invites', 'Anyone');
  assert.match(a.modal(), /This link stops working\./);
});

test('FR_AUTH_07 U8c_1 past the hourly limit the create button stays held, also against Enter', async (t) => {
  const a = await open(t);
  a.hub.routes['POST /api/v1/me/tokens'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '360' });
  await a.press('#ac-tokens [data-act=tokennew]');
  a.type('#tk-name', 'again');
  await a.submit('#modal-scrim form');
  await until(() => held(a, '#pp-create'), 'held');
  await a.submit('#modal-scrim form');
  await pause(100);
  assert.equal(calls(a.hub, 'POST /api/v1/me/tokens').length, 1);
});

test('FR_AUTH_07 U8c_1 an answer lost on the way says that the token may exist, and reads the list', async (t) => {
  const a = await open(t);
  a.hub.routes['POST /api/v1/me/tokens'] = () => {
    a.hub.apiTokens.push(apiToken('ghost', { name: 'ghost' }));
    return Promise.reject(new TypeError('gone'));
  };
  await a.press('#ac-tokens [data-act=tokennew]');
  a.type('#tk-name', 'ghost');
  await a.submit('#modal-scrim form');
  await until(() => /It may have been made anyway: look at the list before you try again\./.test(a.toasts()), 'said');
  await until(() => row(a, 'ac-tokens', 'ghost'), 'listed');
  assert.equal(a.$('#tk-name').value, 'ghost');
});

test('FR_UI_04 U8c one failed read is said once on a page, above what was read last', async (t) => {
  const a = await open(t, {}, USERS);
  a.hub.routes['GET /api/v1/invites'] = () => problem(503, 'unavailable');
  a.app.run("STORE.pull(['all'])");
  await until(() => /This may be out of date/.test(a.app.view()), 'said');
  assert.equal(a.app.view().match(/This may be out of date/g).length, 1);
  assert.ok(a.$('#us-people .a-mrow'), 'what was read stays');
  await a.app.go(ACCOUNT);
  a.hub.routes['GET /api/v1/me/tokens'] = () => problem(503, 'unavailable');
  a.hub.routes['GET /api/v1/me/sessions'] = () => problem(503, 'unavailable');
  a.app.run("STORE.pull(['all'])");
  await until(() => /The hub is busy/.test(a.app.view()), 'said on account');
  assert.equal(a.app.view().match(/The hub is busy/g).length, 1);
});

test('FR_USER_03 U8c_4 disabling yourself says why on the sign-in page even when the stream ends before the answer', async (t) => {
  const { reply, answer } = later();
  const a = await open(t, {}, USERS);
  a.hub.routes['PATCH /api/v1/users/usr_1'] = () => {
    a.hub.signedIn = false;
    a.hub.cut();
    a.app.run('STORE.signedOut()');
    return reply;
  };
  await manage(a, 'Ada');
  await a.press('#pp-access');
  await a.press('#pp-yes');
  await until(() => /Your account is now disabled\. Another admin can enable it\./.test(a.text('#gate')), 'the reason');
  answer(json({}));
  await pause(100);
  a.hub.signedIn = true;
  await a.app.run("STORE.login('a@example.com', 'correct horse battery')");
  await until(() => a.$('#gate').hidden, 'back');
  a.hub.signedIn = false;
  a.app.run('STORE.signedOut()');
  await until(() => /Your session ended/.test(a.text('#gate')), 'the usual words again');
});

test('FR_USER_03 U8c_4 a refused try to disable yourself does not colour how a later session ends', async (t) => {
  const a = await open(t, {}, USERS);
  a.hub.routes['PATCH /api/v1/users/usr_1'] = () => problem(409, 'last_admin', { detail: 'There has to be one admin.' });
  await manage(a, 'Ada');
  await a.press('#pp-access');
  await a.press('#pp-yes');
  await until(() => /one admin/.test(a.toasts()), 'the refusal');
  a.hub.signedIn = false;
  a.app.run('STORE.signedOut()');
  await until(() => /Your session ended/.test(a.text('#gate')), 'the usual words');
});

test('FR_USER_03 K2_4 an admin demoted on Hub or Users is moved to Account and told why, once', async (t) => {
  const a = await open(t, {}, USERS);
  a.hub.role = 'viewer';
  a.hub.push('hub.status_changed', {});
  await until(() => a.$('#ac-sessions .a-mrow'), 'account');
  a.hub.push('hub.status_changed', {});
  await pause(100);
  assert.equal(a.toasts().match(/You are a viewer now\. Only an admin can change this\./g).length, 1);
});

test('FR_USER_03 K2_4 a viewer who opens a page of an admin is not told anything changed', async (t) => {
  const a = await open(t, { role: 'viewer' }, USERS);
  await until(() => a.$('#ac-sessions .a-mrow'), 'account');
  assert.doesNotMatch(a.toasts(), /viewer now/);
});

test('FR_AUTH_07 ARY133_2 the copy button in the box of a new token takes it as Copy token does', async (t) => {
  const a = await open(t);
  await a.press('#ac-tokens [data-act=tokennew]');
  a.type('#tk-name', 'deploy');
  await a.submit('#modal-scrim form');
  await until(() => a.$('#pp-secret'), 'the secret');
  assert.equal(a.leaving(), true);
  a.app.window.navigator.clipboard = { writeText: async () => {} };
  await a.press('#modal-scrim .cp-btn');
  await until(() => !a.leaving(), 'taken');
  assert.equal(a.$('#pp-done').classList.contains('primary'), true);
  assert.equal(a.$('#pp-copy').classList.contains('primary'), false);
});
