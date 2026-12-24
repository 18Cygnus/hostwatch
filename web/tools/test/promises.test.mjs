import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { fakeHub, host, problem } from './fakehub.mjs';

const ABSENT = /invit|back ?ups?\b|quiet hours|maintenance|\bS3\b|\bphase \d|\balerts?\b|incident|notif|channel|heartbeat url|uptime check/i;
const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function words(app) {
  const attributes = ['title', 'aria-label', 'placeholder', 'data-tip', 'data-tip-sub'];
  const spoken = [...app.document.querySelectorAll('*')].flatMap((el) => attributes.map((name) => el.getAttribute(name) ?? ''));
  return [app.document.title, app.document.body.textContent, ...spoken].join('\n');
}

function promisesNothingAbsent(app, where) {
  const found = words(app).split('\n').filter((line) => ABSENT.test(line)).map((line) => line.replace(/\s+/g, ' ').trim().slice(0, 200));
  assert.deepEqual(found, [], where);
}

const gate = (app) => app.document.getElementById('gate');

test('FR_UI_01 R0_Q1 the pages before sign-in name nothing this build does not have', async (t) => {
  for (const delivery of ['shown', 'cli']) {
    const hub = fakeHub();
    hub.signedIn = false;
    let fresh = true;
    hub.routes['GET /api/v1/setup/status'] = () => json({ needs_setup: fresh, version: '1.0.0', suggested_public_url: 'http://hub.test' });
    hub.routes['POST /api/v1/setup/recovery-key'] = () => json({ delivery, recovery_key: delivery === 'shown' ? 'AAAA-BBBB' : null, key_id: '3f9a1c07' });
    const app = await release(t, hub);
    await until(() => gate(app).textContent.includes('Set up hostwatch'), 'the wizard');
    promisesNothingAbsent(app, 'setup code');
    const step = () => gate(app).querySelector('[data-step]:not([hidden])');
    const code = step().querySelector('input');
    code.value = 'abcd efgh jkmn';
    code.dispatchEvent(new app.window.Event('input', { bubbles: true }));
    step().querySelector('[type=submit]').click();
    await until(() => step().dataset.step === '2', 'step 2');
    promisesNothingAbsent(app, `recovery key, ${delivery}`);
    step().querySelector('[type=checkbox]').click();
    step().querySelector('[type=submit]').click();
    await until(() => step().dataset.step === '3', 'step 3');
    promisesNothingAbsent(app, 'first admin');
  }
  for (const [url, heading] of [['http://hub.test/', 'Sign in'], ['http://hub.test/invite/abc', 'does not work'], ['http://hub.test/nothing', 'Page not found']]) {
    const hub = fakeHub();
    hub.signedIn = false;
    const app = await release(t, hub, { url });
    await until(() => gate(app).textContent.includes(heading), heading);
    promisesNothingAbsent(app, url);
  }
});

test('FR_UI_01 R0_Q1 no screen, dialog or menu of a signed-in release build names what it does not have', async (t) => {
  const events = [];
  const hub = fakeHub({ hosts: [host('web-1'), host('db-1', { status: 'crit', presence: { state: 'offline', last_seen_at: new Date(Date.now() - 600_000).toISOString(), clock_skewed: false }, latest: null })], events, settings: { public_url: 'https://hub.example.net' } });
  hub.routes['GET /api/v1/enrollment-tokens/ent_1'] = () => json(hub.tokens[0]);
  const app = await release(t, hub);
  const $ = (selector) => app.document.querySelector(selector);
  const seen = async (where, ready) => {
    await until(ready, where);
    promisesNothingAbsent(app, where);
  };
  await seen('overview', () => $('tr.row'));
  await app.go('#/overview/hst_web-1');
  await seen('a host', () => $('.detail [data-act=hostpause]'));
  await app.go('#/overview/hst_db-1');
  await seen('a silent host', () => $('.detail .m-err'));
  await app.go('#/overview/hst_web-1');
  $('[data-act=hostpause]').click();
  await seen('the pause toast', () => $('#toasts').textContent.includes('Paused web-1'));
  $('[data-act=hostedit]').click();
  await seen('edit host', () => $('#he-delete'));
  $('#he-delete').click();
  await seen('delete host', () => $('#he-delete-yes'));
  app.run('closeModal({instant: true})');
  await app.go('#/settings');
  await seen('settings', () => $('.settings'));
  app.run("ACT.tune()");
  await seen('customize', () => $('.tw-note'));
  app.run('openCmdk()');
  await seen('commands', () => $('#cmdk-q'));
  const query = $('#cmdk-q');
  query.value = 'zzzz';
  query.dispatchEvent(new app.window.Event('input', { bubbles: true }));
  await seen('commands without a match', () => $('.cmdk-empty'));
  app.run('closeCmdk(); openMobileSheet()');
  await seen('the More sheet', () => $('.msheet'));
  app.run('closeMobileSheet({instant: true}); openAddHost()');
  await seen('add host', () => $('#ah-create:not([disabled])'));
  $('#ah-create').click();
  await seen('the command', () => $('#ah-code'));
  $('#ah-seg [data-m=docker_compose]').click();
  await seen('the Compose tab', () => $('#ah-code'));
});

test('FR_UI_01 R0_Q1 a release build with no hosts names nothing it does not have', async (t) => {
  const app = await release(t, fakeHub({ hosts: [] }));
  await until(() => app.document.querySelector('.empty-card'), 'the empty Overview');
  promisesNothingAbsent(app, 'no hosts');
});
