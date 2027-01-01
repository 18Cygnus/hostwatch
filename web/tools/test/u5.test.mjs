import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, check, fakeHub, host, problem, result, rule } from './fakehub.mjs';

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const calls = (hub, key) => hub.calls.filter((c) => c.key === key);
const writes = (hub) => hub.calls.filter((c) => !c.key.startsWith('GET'));
const EVIL = '<img src=x onerror=alert(1)>';

async function open(t, { checks = [], hash = '#/uptime', setup, ...more } = {}) {
  const hub = fakeHub(more);
  hub.checks = checks;
  setup?.(hub);
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const type = (selector, value, event = 'input') => {
    const input = $(selector);
    input.value = value;
    input.dispatchEvent(new app.window.Event(event, { bubbles: true }));
  };
  const pick = (selector, value) => {
    $(`${selector} .msel-btn`).click();
    app.document.querySelector(`.msel-opt[data-v="${value}"]`).click();
  };
  const press = async (selector) => {
    await until(() => $(selector) && !$(selector).disabled, selector);
    $(selector).click();
  };
  const row = (id) => text(`.urow[data-arg="chk_${id}"]`);
  const names = () => all('.urow .u-name b').map((e) => e.firstChild.textContent);
  const toasts = () => all('.toast .t-msg').map((e) => e.textContent).join(' | ');
  const modal = () => text('#modal-scrim:not([hidden]):not([data-leave]) .modal');
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  if (hash.startsWith('#/uptime')) await until(() => $('.upage'), 'the uptime page');
  return { hub, app, $, all, text, type, pick, press, row, names, toasts, modal };
}

const paneReady = (a, id) => until(() => a.$('.udet-in') && a.$('.udet h2')?.textContent === id && a.$('.udet table, .udet .u-none-yet'), `the detail of ${id}`);

test('FR_UI_03 U5_9 a first load that fails is never called Live, on any screen', async (t) => {
  for (const [name, answer] of [['500', () => problem(500, 'internal')], ['429', () => problem(429, 'rate_limited', {}, { 'Retry-After': '30' })]]) {
    for (const hash of ['#/overview', '#/uptime', '#/alerts']) {
      const hub = fakeHub();
      hub.routes['GET /api/v1/hosts'] = answer;
      const app = await release(t, hub, { url: `http://hub.test/${hash}` });
      await until(() => app.view().includes(name === '500' ? 'req_TEST' : 'Too many requests'), `the ${name} line`);
      assert.notEqual(app.run('LIVE.state'), 'live', `${name} ${hash}`);
      assert.notEqual(app.document.getElementById('sb-live').dataset.tip, 'Live', `${name} ${hash}`);
      assert.equal(hub.streams.filter((s) => s.open).length, 0);
    }
  }
});

test('FR_UI_03 U5_9 loaded data is not Live until the stream has said something', async (t) => {
  const hub = fakeHub();
  hub.routes['GET /api/v1/stream'] = () => new Promise(() => {});
  const app = await release(t, hub);
  await until(() => app.run('STORE.state.phase') === 'ready', 'the load');
  await app.settle();
  assert.equal(app.run('LIVE.state'), 'loading');
  assert.ok(app.document.querySelector('tr.row'), 'what was read is on screen');
  await until(() => app.run('LIVE.state') === 'stale', 'the silent stream', 8000);
  assert.match(app.document.getElementById('dstate').textContent, /Data last updated/);
});

test('FR_UI_03 U5_9 a minute without the stream shows what is read, says how often and never says Live', async (t) => {
  const hub = fakeHub();
  hub.routes['GET /api/v1/stream'] = () => new Promise(() => {});
  const app = await release(t, hub);
  app.window.Date = Date;
  await until(() => app.run('LIVE.state') === 'stale', 'the silent stream', 8000);
  assert.equal(app.document.getElementById('sb-note').hidden, true);
  app.window.Date = class extends Date { static now() { return Date.now() + 61_000; } };
  await until(() => app.run('LIVE.state') === 'polling', 'polling', 9000);
  assert.ok(app.document.querySelector('tr.row'));
  assert.equal(app.document.getElementById('sb-note').hidden, false);
  assert.equal(app.document.getElementById('sb-note').textContent, 'Updating every 5 s');
  assert.equal(app.document.getElementById('sb-live').dataset.tip, 'Updating every 5 s');
  assert.doesNotMatch(app.document.getElementById('dstate-say').textContent, /Live/);
  assert.equal(app.document.getElementById('dstate').hidden, true);
  await until(() => app.document.querySelector('#sysbar .sys.poll')?.textContent.trim() === 'Updating every 5 s', 'the line for a phone');
});

test('FR_UI_01 U5_1 the first check of an empty hub is made from the empty page and says it has no result yet', async (t) => {
  const a = await open(t);
  await until(() => /No checks yet/.test(a.text('.udet')), 'the empty state');
  assert.deepEqual(a.all('.ustrip .v').map((e) => e.textContent), ['—', '—', '—', '—']);
  a.$('.udet [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.$('#nc-save').click();
  assert.match(a.text('#nc-name-err'), /name/);
  a.type('#nc-name', 'Shop');
  a.$('#nc-save').click();
  assert.match(a.text('#nc-target-err'), /what to check/i);
  assert.equal(writes(a.hub).length, 0);
  a.type('#nc-target', 'https://shop.example.net');
  a.$('#nc-save').click();
  await until(() => a.$('#modal-scrim').hidden && a.$('.urow'), 'the row');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/checks')[0].body, { name: 'Shop', type: 'http', target: 'https://shop.example.net', interval_seconds: 60, timeout_seconds: 10, retries: 2, http_method: 'GET', expected_status: '200-399', max_redirects: 5, verify_tls: true });
  assert.equal(a.app.window.location.hash, '#/uptime/chk_new1');
  assert.match(a.row('new1'), /Shop.*waiting.*not yet/);
  assert.match(a.text('.u-kick'), /Waiting for the first result/);
  await until(() => a.$('.udet .u-none-yet'), 'no results');
  assert.doesNotMatch(a.text('.udet'), /Down|100%/);
  assert.match(a.toasts(), /Created check “Shop”/);
  Object.assign(a.hub.checks[0], { status: 'ok', last_checked_at: at(), last_result: result({ latency_ms: 123 }) });
  a.hub.push('check.updated', { check_id: 'chk_new1', status: 'ok' });
  await until(() => /123 ms/.test(a.row('new1')), 'the first result');
  await until(() => /200 · 123 ms/.test(a.text('.udet table')), 'the result in the detail');
  assert.match(a.text('.u-kick'), /^Up.*every 60 s from the hub/);
});

test('FR_CHECK_01 U5_2 TCP and Ping ask only for what they need and send it', async (t) => {
  const a = await open(t, { hosts: [host('web-1')] });
  const make = async (kind, fill) => {
    a.$('#top [data-act=newcheck]').click();
    await until(() => a.$('#nc-type'), 'the form');
    a.$(`#nc-type [data-t=${kind}]`).click();
    a.type('#nc-name', kind);
    fill();
    const before = calls(a.hub, 'POST /api/v1/checks').length;
    a.$('#nc-save').click();
    await until(() => calls(a.hub, 'POST /api/v1/checks').length > before && a.$('#modal-scrim').hidden, 'created');
    return calls(a.hub, 'POST /api/v1/checks').at(-1).body;
  };
  assert.deepEqual(await make('tcp', () => {
    assert.ok(a.$('#nc-http').hidden);
    a.type('#nc-target', 'db.example.net:5432');
    a.type('#nc-slow', '250');
    a.type('#nc-timeout', '5');
    a.type('#nc-retries', '0');
    a.pick('#nc-every', '30');
  }), { name: 'tcp', type: 'tcp', target: 'db.example.net:5432', interval_seconds: 30, timeout_seconds: 5, retries: 0, slow_ms: 250 });
  assert.deepEqual(await make('icmp', () => {
    a.type('#nc-target', 'nas.example.net');
    a.pick('#nc-host', 'hst_web-1');
    assert.ok(a.$('#nc-group-row').hidden);
  }), { name: 'icmp', type: 'icmp', target: 'nas.example.net', host_id: 'hst_web-1', interval_seconds: 60, timeout_seconds: 10, retries: 2 });
  assert.deepEqual(await make('http', () => {
    a.type('#nc-target', 'https://a.example.net');
    a.pick('#nc-group', 'grp_1');
    a.pick('#nc-method', 'HEAD');
    a.type('#nc-status', '200,204');
    a.type('#nc-redirects', '0');
    a.$('#nc-verify').click();
  }), { name: 'http', type: 'http', target: 'https://a.example.net', group_id: 'grp_1', interval_seconds: 60, timeout_seconds: 10, retries: 2, http_method: 'HEAD', expected_status: '200,204', max_redirects: 0, verify_tls: false });
});

test('FR_CHECK_10 U5_2 an edit sends only what changed, and a number that is not one never leaves', async (t) => {
  const a = await open(t, { checks: [check('shop', { keyword: 'Welcome', slow_ms: 800 })] });
  const edit = async (fill) => {
    await a.press('[data-act=uedit]');
    await until(() => a.$('#nc-save'), 'the form');
    fill();
    const before = calls(a.hub, 'PATCH /api/v1/checks/chk_shop').length;
    a.$('#nc-save').click();
    await pause(30);
    return calls(a.hub, 'PATCH /api/v1/checks/chk_shop').slice(before).map((c) => c.body);
  };
  await a.press('[data-act=uedit]');
  await until(() => a.$('#nc-save'), 'the form');
  assert.equal(a.$('#nc-type'), null);
  assert.equal(a.$('#nc-keyword').value, 'Welcome');
  assert.equal(a.$('#nc-slow').value, '800');
  a.$('#nc-cancel').click();
  assert.deepEqual(await edit(() => {}), []);
  assert.deepEqual(await edit(() => a.type('#nc-name', 'Store')), [{ name: 'Store' }]);
  assert.deepEqual(await edit(() => a.type('#nc-keyword', '')), [{ keyword: null }]);
  assert.deepEqual(await edit(() => a.type('#nc-slow', '')), [{ slow_ms: null }]);
  assert.deepEqual(await edit(() => a.type('#nc-timeout', 'ten')), []);
  assert.match(a.text('#nc-timeout-err'), /whole number/);
  a.$('#nc-cancel').click();
  assert.deepEqual(await edit(() => a.type('#nc-timeout', '2.5')), []);
  a.$('#nc-cancel').click();
  await a.press('[data-act=uedit]');
  await until(() => a.$('#nc-save'), 'the form');
  assert.equal(a.$('#nc-moved').hidden, true);
  a.type('#nc-target', 'https://other.example.net');
  assert.equal(a.$('#nc-moved').hidden, false);
  assert.match(a.modal(), /Earlier results and uptime stay with this check, also those of the old target/);
});

test('FR_CHECK_12 U5_2 what the hub refuses is shown beside its field, also a folded one', async (t) => {
  const a = await open(t);
  a.$('#top [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'Meta');
  a.type('#nc-target', 'http://169.254.169.254');
  const refuse = (code, field, message) => {
    a.hub.routes['POST /api/v1/checks'] = () => problem(422, code, { errors: [{ field, code: 'invalid_format', message }] });
  };
  for (const [code, field, message, input, said] of [
    ['target_blocked', 'target', 'The hub does not connect to this address.', '#nc-target', /does not connect.*Loopback, link-local and metadata addresses are always refused/],
    ['target_has_credentials', 'target', 'Remove the user name and password from the URL.', '#nc-target', /Remove the user name/],
    ['invalid_target', 'target', 'Not a valid target for this type of check.', '#nc-target', /Not a valid target/],
    ['validation_failed', 'timeout_seconds', 'Must be below interval_seconds.', '#nc-timeout', /shorter than the time under Check every/],
    ['validation_failed', 'retries', 'Must be a whole number from 0 to 5.', '#nc-retries', /0 to 5/],
    ['validation_failed', 'expected_status', 'Must be codes.', '#nc-status', /codes/],
    ['validation_failed', 'keyword', 'Needs GET: a HEAD answer has no body.', '#nc-keyword', /Needs GET/],
    ['validation_failed', 'slow_ms', 'At least 1.', '#nc-slow', /At least/],
    ['validation_failed', 'interval_seconds', 'Must be 30, 60 or 300.', '#nc-every', /30, 60/],
  ]) {
    refuse(code, field, message);
    a.$('#nc-more').open = false;
    await until(() => !a.$('#nc-save').disabled, 'ready');
    a.$('#nc-save').click();
    await until(() => said.test(a.text(`${input}-err`)), `${field}: ${a.text(`${input}-err`)}`);
    if (a.$(input).closest('details')) assert.equal(a.$('#nc-more').open, true, field);
  }
});

test('FR_CHECK_08 U5_3 the bar draws each day as it was, and a day without data is not drawn as fine', async (t) => {
  const days = [{ day: '2026-01-01', state: 'ok' }, { day: '2026-01-02', state: 'no_data' }, { day: '2026-01-03', state: 'no_data' }, { day: '2026-01-04', state: 'partial' }, { day: '2026-01-05', state: 'down' }];
  const a = await open(t, { checks: [check('shop'), check('new', { uptime: { pct_24h: null, pct_7d: null, pct_90d: null } })], setup: (hub) => Object.assign(hub, { history: { chk_shop: days, chk_new: [] } }) });
  const marks = (id) => [...a.$(`.urow[data-arg="chk_${id}"] .b90 svg`)?.querySelectorAll(':scope > rect') ?? []].map((r) => `${r.getAttribute('class')} ${r.getAttribute('x')}`);
  await until(() => marks('shop').length === 5, 'the bar');
  assert.deepEqual(marks('shop'), ['d-run 255', 'd-none 258', 'd-none 261', 'd-warn 264', 'd-crit 267']);
  assert.match(a.$('.urow[data-arg="chk_shop"] .b90 svg').getAttribute('aria-label'), /Last 90 days: 1 day down, 1 with some failures, 2 without data/);
  assert.equal(marks('new').length, 0);
  assert.equal(a.text('.urow[data-arg="chk_new"] .u-up'), '—');
  assert.match(a.text('.uhead'), /Last 90 days/);
});

test('FR_CHECK_08 U5_3 the range changes every uptime number, and the strip asks for the scope', async (t) => {
  const grp = { id: 'grp_1', name: 'Production' };
  const a = await open(t, { checks: [check('shop', { group: grp }), check('out')], hash: '#/uptime/chk_shop' });
  const numbers = () => [a.all('.ustrip .stat .l').map((e) => e.textContent.trim()), a.all('.ustrip .v').map((e) => e.textContent), a.text('.urow[data-arg=chk_shop] .u-up'), a.text('.u-facts .fact .v')];
  await until(() => a.all('.ustrip .v')[0].textContent === '99.50%', 'the strip');
  assert.deepEqual(numbers(), [['Uptime · 7d', 'Median response · 7d', 'Failing now', 'Incidents · 7d'], ['99.50%', '55ms', '0', '1'], '99.50%', '99.50%']);
  for (const [range, uptime, median, incidents, row] of [['24h', '99.90%', '40ms', '0', '100%'], ['90d', '98.25%', '70ms', '4', '98.25%']]) {
    a.$(`#top [data-act=urange][data-arg="${range}"]`).click();
    await until(() => a.all('.ustrip .v')[0].textContent === uptime, `the strip for ${range}`);
    assert.deepEqual(numbers().slice(1), [[uptime, median, '0', incidents], row, row]);
  }
  a.app.run("ACT.scope('Production')");
  await until(() => calls(a.hub, 'GET /api/v1/checks/summary').some((c) => c.search.includes('group_id=grp_1') && c.search.includes('range=90d')), 'the scoped summary');
  assert.deepEqual(a.names(), ['shop']);
});

test('FR_CHECK_09 U5_4 Run now says what one try found and that nothing else changed', async (t) => {
  const a = await open(t, { checks: [check('shop')] });
  await paneReady(a, 'shop');
  assert.match(a.text('.udet'), /Run now tries once\. It does not change the status and does not count toward uptime\./);
  for (const [sent, said] of [
    [result({ latency_ms: 87, trigger: 'manual' }), /Run now, shop: 200 · 87 ms/],
    [result({ ok: false, latency_ms: null, status_code: null, error: 'timeout', trigger: 'manual' }), /Run now, shop: no answer in time/],
    [result({ ok: false, status_code: 500, error: 'status', trigger: 'manual' }), /Run now, shop: unexpected status 500/],
    [result({ slow: true, latency_ms: 2100, trigger: 'manual' }), /200 · 2\.1 s, slow/],
  ]) {
    a.hub.runResult = sent;
    a.app.run("document.querySelector('#toasts').textContent = ''");
    await a.press('[data-act=urun]');
    await until(() => said.test(a.toasts()), a.toasts());
  }
  await until(() => a.all('.udet tbody tr').filter((r) => /Run now/.test(r.textContent)).length >= 1, 'marked as manual');
  assert.match(a.text('.u-kick'), /^Up/);
  Object.assign(a.hub.checks[0], { last_result: result({ ok: false, error: 'refused', latency_ms: null, status_code: null, trigger: 'manual' }) });
  a.hub.push('check.updated', { check_id: 'chk_shop', status: 'ok' });
  await until(() => /refused on Run now/.test(a.row('shop')), 'a failed try is named as one', 5000);
  assert.equal(a.$('.urow .u-resp .crit-ink'), null);
  assert.match(a.text('.u-kick'), /^Up/);
  for (const [code, detail] of [['check_run_in_progress', 'This check is being run. Wait for its result.'], ['check_paused', 'Resume the check to run it.'], ['icmp_not_permitted', 'Ping is not permitted on this machine.'], ['hub_offline', 'The hub has no internet or cannot look up names. Check its network, its DNS and its internet line.']]) {
    a.hub.routes['POST /api/v1/checks/chk_shop/run'] = () => problem(409, code, { detail });
    a.app.run("document.querySelector('#toasts').textContent = ''");
    await a.press('[data-act=urun]');
    await until(() => a.toasts().includes(detail), code);
    await until(() => a.$('[data-act=urun]').getAttribute('aria-busy') === 'false', 'idle again');
  }
});

test('FR_CHECK_09 U5_4 a slow Run now cannot be pressed twice and is told even after leaving the page', async (t) => {
  let answer;
  const a = await open(t, { checks: [check('shop')] });
  await paneReady(a, 'shop');
  a.hub.routes['POST /api/v1/checks/chk_shop/run'] = () => new Promise((resolve) => { answer = resolve; });
  a.$('[data-act=urun]').click();
  assert.equal(a.$('[data-act=urun]').getAttribute('aria-busy'), 'true');
  a.$('[data-act=urun]').click();
  a.hub.push('check.updated', { check_id: 'chk_shop', status: 'ok' });
  await pause(2300);
  assert.equal(a.$('[data-act=urun]').getAttribute('aria-busy'), 'true');
  assert.equal(calls(a.hub, 'POST /api/v1/checks/chk_shop/run').length, 1);
  await a.app.go('#/overview');
  answer(new Response(JSON.stringify(result({ latency_ms: 9, trigger: 'manual' })), { headers: { 'Content-Type': 'application/json' } }));
  await until(() => /Run now, shop: 200 · 9 ms/.test(a.toasts()), 'the toast');
});

test('FR_CHECK_09 U5_4 too many runs hold the button for as long as the hub says', async (t) => {
  const a = await open(t, { checks: [check('shop')] });
  await paneReady(a, 'shop');
  a.hub.routes['POST /api/v1/checks/chk_shop/run'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '1' });
  a.$('[data-act=urun]').click();
  await until(() => /Try again in 1 s/.test(a.toasts()), 'the refusal');
  assert.equal(a.$('[data-act=urun]').getAttribute('aria-disabled'), 'true');
  a.$('[data-act=urun]').click();
  assert.equal(calls(a.hub, 'POST /api/v1/checks/chk_shop/run').length, 1);
  await until(() => a.$('[data-act=urun]').getAttribute('aria-disabled') === null, 'released', 4000);
});

test('FR_CHECK_10 U5_5 pause, undo and delete are applied at once, and a deleted check explains itself', async (t) => {
  const a = await open(t, { checks: [check('shop'), check('api')], hash: '#/uptime/chk_shop' });
  await paneReady(a, 'shop');
  let release_;
  a.hub.routes['GET /api/v1/checks'] = () => new Promise((resolve) => { release_ = resolve; });
  await a.press('[data-act=upause]');
  await until(() => /paused/.test(a.row('shop')) && a.text('.u-kick').startsWith('Paused'), 'applied from the answer');
  assert.equal(a.text('[data-act=upause]'), 'Resume');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/checks/chk_shop')[0].body, { paused: true });
  delete a.hub.routes['GET /api/v1/checks'];
  release_?.(new Response(JSON.stringify({ items: a.hub.checks, next_cursor: null }), { headers: { 'Content-Type': 'application/json' } }));
  a.$('.toast .t-act').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/checks/chk_shop').length === 2, 'undo');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/checks/chk_shop')[1].body, { paused: false });
  await until(() => a.text('[data-act=upause]') === 'Pause', 'resumed');
  await a.press('[data-act=uedit]');
  await a.press('#nc-delete');
  assert.match(a.modal(), /Delete shop\?.*closes what it is alerting about and removes its results/);
  a.$('#nc-delete-yes').click();
  await until(() => calls(a.hub, 'DELETE /api/v1/checks/chk_shop').length === 1 && !a.$('.urow[data-arg=chk_shop]'), 'gone at once');
  assert.match(a.toasts(), /Deleted check “shop”/);
  assert.equal(a.text('.udet h2'), 'api');
  assert.equal(a.app.window.location.hash, '#/uptime/chk_api');
});

test('FR_CHECK_10 U5_5 a check deleted elsewhere says so, also while it is being edited', async (t) => {
  const a = await open(t, { checks: [check('shop'), check('api')], hash: '#/uptime/chk_shop' });
  await paneReady(a, 'shop');
  await a.press('[data-act=uedit]');
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'Store');
  a.hub.checks = a.hub.checks.filter((c) => c.id !== 'chk_shop');
  a.hub.push('check.updated', { check_id: 'chk_shop', status: 'ok' });
  await until(() => !a.$('.urow[data-arg=chk_shop]'), 'the row goes', 5000);
  assert.equal(a.$('#nc-name').value, 'Store');
  assert.match(a.text('.udet'), /This check was deleted/);
  assert.equal(a.$('.udet [data-act=urun]'), null);
  a.$('#nc-save').click();
  await until(() => /deleted meanwhile/.test(a.toasts()) && a.$('#modal-scrim').hidden, 'told');
  a.$('.urow[data-arg=chk_api]').click();
  await until(() => a.text('.udet h2') === 'api', 'another one');
});

test('FR_CHECK_10 U5_5 a new target does not show results of the old one as its own', async (t) => {
  const a = await open(t, { checks: [check('shop', { status: 'pending', last_checked_at: null })], setup: (hub) => { hub.recent.chk_shop = [result({ latency_ms: 321 })]; } });
  await paneReady(a, 'shop');
  assert.doesNotMatch(a.row('shop'), /321/);
  assert.match(a.row('shop'), /waiting/);
  assert.match(a.text('.udet'), /From before the last change/);
});

test('FR_CHECK_05 U5_6 a problem of the hub is not shown as a dead target', async (t) => {
  const ping = check('nas', { type: 'icmp', target: 'nas.example.net', status: 'pending', config_error: 'icmp_not_permitted', last_checked_at: null, last_result: null });
  const offline = check('web', { config_error: 'hub_offline' });
  const blocked = check('meta', { status: 'crit', last_result: result({ ok: false, error: 'blocked', latency_ms: null, status_code: null }) });
  const soon = check('soon', { tls_days_left: 5 });
  const gone = check('gone', { status: 'crit', tls_days_left: -2, last_result: result({ ok: false, error: 'cert_expired', latency_ms: null, status_code: null }) });
  const fine = check('fine', { tls_days_left: 60 });
  const a = await open(t, { checks: [ping, offline, blocked, soon, gone, fine] });
  const see = async (id) => {
    a.$(`.urow[data-arg="chk_${id}"]`).click();
    await paneReady(a, id);
    return a.text('.udet');
  };
  const nas = await see('nas');
  assert.match(a.row('nas'), /not permitted/);
  assert.match(nas, /Not checked.*Ping is not allowed on the hub’s machine.*The target may well be up/);
  assert.match(nas, /net\.ipv4\.ping_group_range = 0 2147483647.*sudo tee \/etc\/sysctl\.d\/60-hostwatch-ping\.conf.*sudo sysctl --system/);
  assert.match(nas, /Docker Compose.*sysctls:.*net\.ipv4\.ping_group_range: "0 2147483647".*docker compose up -d/);
  assert.doesNotMatch(a.text('.u-kick'), /Down/);
  const copy = a.$('.udet .cp-btn');
  copy.click();
  a.app.run('render()');
  assert.ok(copy.isConnected, 'new data waits until Copied has been read');
  const web = await see('web');
  assert.match(a.row('web'), /hub offline/);
  assert.match(web, /Not checked.*has no internet.*not counted as down/);
  a.app.run("STORE.state.hub = {...STORE.state.hub, dns_failing_since: '2027-01-01T00:00:00Z'}");
  await see('nas');
  assert.match(await see('web'), /Not checked.*cannot look up names.*not counted as down.*Check the DNS of the machine/);
  assert.deepEqual(a.app.run("['198.51.100.4', '198.51.100.4:80', 'http://198.51.100.4/a', '[2001:db8::1]:443', '2001:db8::1', 'https://[2001:db8::1]/', 'https://a.example.net/1', 'example.net:80', '1.2.3.4.example.net'].map(target => isAddress(target) ? 1 : 0).join('')"), '111111000');
  a.app.run('STORE.state.hub = {...STORE.state.hub, dns_failing_since: null}');
  const meta = await see('meta');
  assert.match(a.row('meta'), /blocked/);
  assert.match(meta, /Not allowed.*The hub does not connect to the address.*Point the check at an address/);
  assert.doesNotMatch(a.text('.u-kick'), /Down/);
  assert.match(await see('soon'), /The certificate expires in 5 days\. Renew it/);
  assert.match(a.text('.u-facts'), /Certificate5 days/);
  assert.match(await see('gone'), /The certificate has expired\. Renew it/);
  assert.match(a.row('gone'), /certificate expired/);
  assert.match(a.text('.u-facts'), /CertificateExpired/);
  assert.doesNotMatch(await see('fine'), /Renew it/);
});

test('FR_CHECK_06 U5_7 the tabs count what they hold, with slow apart from failing', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b', { status: 'crit', last_result: result({ ok: false, error: 'refused', latency_ms: null }) }), check('c', { status: 'warn', slow_ms: 500, last_result: result({ slow: true, latency_ms: 900 }) }), check('d', { status: 'paused', paused: true }), check('e', { type: 'tcp' })] });
  await until(() => a.$('.urow'), 'the list');
  assert.deepEqual(a.all('.tabs button').map((b) => b.textContent.replace(/\s+/g, ' ')), ['All5', 'Failing1', 'Slow1', 'Paused1']);
  for (const [tab, names] of [['failing', ['b']], ['slow', ['c']], ['paused', ['d']], ['all', ['a', 'b', 'c', 'd', 'e']]]) {
    a.$(`[data-act=utab][data-arg=${tab}]`).click();
    assert.deepEqual(a.names(), names, tab);
  }
  a.$('[data-act=utype][data-arg=TCP]').click();
  assert.deepEqual(a.names(), ['e']);
  a.$('[data-act=utype][data-arg=TCP]').click();
  a.$('[data-act=utype][data-arg=Ping]').click();
  assert.match(a.text('.udet'), /No checks here.*Try another filter/);
  assert.match(a.text('.ulist'), /No Ping checks\./);
  assert.deepEqual(a.all('.tabs button').map((b) => b.textContent.replace(/\s+/g, ' ')), ['All0', 'Failing0', 'Slow0', 'Paused0']);
  a.$('[data-act=utype][data-arg=Ping]').click();
  assert.match(a.row('b'), /refused/);
  assert.match(a.row('d'), /paused.*Paused/);
  a.$('.urow[data-arg=chk_c]').click();
  await paneReady(a, 'c');
  assert.match(a.text('.u-kick'), /^Slow · the last 3 checks took over 500 ms/);
  assert.equal(a.all('.ustrip .v')[2].textContent, '1');
});

test('FR_UI_07 U5_7 the palette finds a check before the Uptime page was opened', async (t) => {
  const a = await open(t, { checks: [check('billing')], hash: '#/overview' });
  a.app.run('openCmdk()');
  await until(() => calls(a.hub, 'GET /api/v1/checks').length === 1, 'the checks');
  const input = a.$('#cmdk-q');
  await until(() => {
    input.value = 'billing';
    input.dispatchEvent(new a.app.window.Event('input'));
    return /billing/.test(a.text('.cmdk-r'));
  }, 'the check in the palette');
  a.app.run('execCmdk(0)');
  await until(() => a.text('.udet h2') === 'billing', 'its detail');
});

test('FR_UI_13 U5_8 a hundred checks that keep changing are read calmly and never move', async (t) => {
  const many = Array.from({ length: 100 }, (_, i) => check(`c${String(i).padStart(3, '0')}`));
  const a = await open(t, { checks: many });
  await until(() => a.all('.urow').length === 100, 'the list');
  const order = a.names();
  const lists = () => calls(a.hub, 'GET /api/v1/checks').length;
  const before = lists(), since = Date.now();
  let n = 0;
  while (Date.now() - since < 4200) {
    for (let i = 0; i < 5; i++) {
      const c = a.hub.checks[i];
      c.last_checked_at = at();
      c.last_result = result({ latency_ms: 100 + n });
      a.hub.push('check.updated', { check_id: c.id, status: 'ok' });
    }
    n++;
    await pause(1000);
  }
  assert.ok(lists() - before >= 1 && lists() - before <= 3, `${lists() - before} list reads in ${n} s`);
  await until(() => new RegExp(`${100 + n - 1} ms`).test(a.row('c004')), 'the newest number', 5000);
  assert.deepEqual(a.names(), order);
  assert.equal(a.all('.urow .b90 .d-run').length, 100);
  assert.equal(barReads(a.hub).length, 1);
});

const barReads = (hub) => hub.calls.filter((c) => c.key === 'GET /api/v1/checks' && c.search.includes('include=history_90d'));
const later = (a, ms) => { a.app.window.Date = class extends Date { static now() { return Date.now() + ms; } }; };
const barsAnswer = (answer) => (hub) => {
  let asked = 0;
  hub.routes['GET /api/v1/checks'] = (init, url) => url.searchParams.get('include') ? answer(++asked) : new Response(JSON.stringify({ items: hub.checks, next_cursor: null }), { headers: { 'Content-Type': 'application/json' } });
};
const down = () => ({ status: 'crit', last_result: result({ ok: false, error: 'timeout', latency_ms: null, status_code: null }) });

test('FR_CHECK_08 U5_8 ARY108 refused bars are asked again only after the wait the hub named', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')], setup: barsAnswer(() => problem(429, 'rate_limited', {}, { 'Retry-After': '60' })) });
  await until(() => barReads(a.hub).length === 1, 'the first try');
  later(a, 45_000);
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await pause(1500);
  assert.equal(barReads(a.hub).length, 1);
  later(a, 61_000);
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await until(() => barReads(a.hub).length === 2, 'another try', 5000);
});

test('FR_CHECK_08 U5_3 bars that could not be read say they are not loaded and are asked again', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')], setup: barsAnswer(() => problem(500, 'internal')) });
  await until(() => barReads(a.hub).length === 1, 'the first try');
  await pause(500);
  assert.match(a.$('.urow[data-arg=chk_b] .b90 svg').getAttribute('aria-label'), /not loaded yet/);
  later(a, 11_000);
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await pause(1500);
  assert.equal(barReads(a.hub).length, 1);
  later(a, 31_000);
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await until(() => barReads(a.hub).length === 2, 'another try', 5000);
});

test('FR_CHECK_08 U5_3 the bars are read again when a check changes state, not more than once in ten seconds', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')], setup: (hub) => { hub.history.chk_b = [{ day: '2026-01-01', state: 'ok' }]; } });
  await until(() => a.$('.urow[data-arg=chk_b] .b90 .d-run'), 'the bar');
  a.hub.history.chk_b = [{ day: '2026-01-01', state: 'down' }];
  a.hub.checks[1].status = 'crit';
  a.hub.push('check.updated', { check_id: 'chk_b', status: 'crit' });
  await pause(2500);
  assert.equal(barReads(a.hub).length, 1);
  assert.ok(a.$('.urow[data-arg=chk_b] .b90 .d-run'));
  later(a, 11_000);
  a.hub.push('check.updated', { check_id: 'chk_b', status: 'crit' });
  await until(() => a.$('.urow[data-arg=chk_b] .b90 .d-crit'), 'the new bar', 5000);
  assert.equal(barReads(a.hub).length, 2);
});

test('FR_CHECK_08 ARY108 who signs in next does not wait for the bars of the account before', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')] });
  await until(() => a.$('.urow .b90 .d-run'), 'the bar');
  a.app.run('paintUptime({ me: null })');
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await until(() => barReads(a.hub).length === 2, 'the bars again', 5000);
});

test('FR_CHECK_08 U5_3 ARY108 a target that keeps failing without a counted failure does not have the bars read over and over', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b', down())], setup: (hub) => { hub.history.chk_b = [{ day: '2026-01-01', state: 'ok' }]; } });
  await until(() => a.$('.urow[data-arg=chk_b] .b90 .d-run'), 'the bar');
  later(a, 40_000);
  a.hub.push('check.updated', { check_id: 'chk_b', status: 'crit' });
  await pause(2500);
  assert.equal(barReads(a.hub).length, 1);
});

test('FR_CHECK_08 U5_3 ARY108 the first counted failure of the day reads the bars again, and so does ten minutes', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')], setup: (hub) => { hub.history.chk_b = [{ day: '2026-01-01', state: 'ok' }]; } });
  await until(() => a.$('.urow[data-arg=chk_b] .b90 .d-run'), 'the bar');
  a.hub.history.chk_b = [{ day: '2026-01-01', state: 'partial' }];
  Object.assign(a.hub.checks[1], { last_result: down().last_result });
  later(a, 11_000);
  a.hub.push('check.updated', { check_id: 'chk_b', status: 'ok' });
  await until(() => a.$('.urow[data-arg=chk_b] .b90 .d-warn'), 'the new bar', 5000);
  a.hub.history.chk_b = [{ day: '2026-01-01', state: 'down' }];
  later(a, 11_000 + 601_000);
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await until(() => a.$('.urow[data-arg=chk_b] .b90 .d-crit'), 'the bar ten minutes on', 5000);
  assert.equal(barReads(a.hub).length, 3);
});

test('FR_CHECK_10 U5_5 what an action answered is on screen before the list is read again', async (t) => {
  const a = await open(t, { hosts: [host('web-1')], checks: [check('shop'), check('api')], hash: '#/uptime/chk_api' });
  await paneReady(a, 'api');
  const hang = () => { a.hub.routes['GET /api/v1/checks'] = () => new Promise(() => {}); };
  hang();
  a.hub.runResult = result({ latency_ms: 777, trigger: 'manual' });
  await a.press('[data-act=urun]');
  await until(() => /777 ms/.test(a.row('api')), 'the run in the list');
  delete a.hub.routes['GET /api/v1/checks'];
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('.hc-card'), 'the host');
  hang();
  a.$('.hc-card [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'On web');
  a.type('#nc-target', 'https://web.example.net');
  a.$('#nc-save').click();
  await until(() => /On web/.test(a.text('.ulist')), 'the new row');
});

test('FR_CHECK_01 U5_7 a new check is in view whatever the scope and tab were', async (t) => {
  const a = await open(t, { hosts: [host('web-1')], checks: [check('shop', { group: { id: 'grp_1', name: 'Production' } })] });
  await until(() => a.$('.urow'), 'the list');
  a.app.run("ACT.scope('Production')");
  a.$('[data-act=utab][data-arg=paused]').click();
  assert.match(a.text('.udet'), /Nothing is paused/);
  a.$('#top [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'Outside');
  a.type('#nc-target', 'https://out.example.net');
  a.$('#nc-save').click();
  await until(() => a.text('.udet h2') === 'Outside', 'its detail');
  assert.equal(a.app.run('S.scope + S.utab'), 'Allall');
  assert.deepEqual(a.names().sort(), ['Outside', 'shop']);
});

test('FR_CHECK_08 U5_3 numbers of another range are not shown while the new ones are on the way', async (t) => {
  const a = await open(t, { checks: [check('shop')] });
  await until(() => a.all('.ustrip .v')[0]?.textContent === '99.50%', 'the strip');
  a.hub.routes['GET /api/v1/checks/summary'] = () => new Promise(() => {});
  a.$('#top [data-act=urange][data-arg="24h"]').click();
  await pause(100);
  assert.equal(a.all('.ustrip .v')[0].textContent, '…');
});

test('FR_UI_02 U5_10 a viewer reads everything and is offered nothing to change', async (t) => {
  const a = await open(t, { role: 'viewer', checks: [check('shop')] });
  await paneReady(a, 'shop');
  assert.equal(a.$('[data-act=newcheck],[data-act=urun],[data-act=upause],[data-act=uedit]'), null);
  assert.doesNotMatch(a.text('.udet'), /Run now/);
  a.app.run('openCmdk()');
  a.$('#cmdk-q').value = 'check';
  a.$('#cmdk-q').dispatchEvent(new a.app.window.Event('input'));
  assert.doesNotMatch(a.text('#cmdk-list'), /New uptime check/);
});

test('FR_UI_10 U5_10 names, targets and hub words are text, never markup', async (t) => {
  const a = await open(t, { hosts: [host('web-1')], checks: [check('evil', { name: EVIL, target: EVIL, host: { id: 'hst_web-1', name: EVIL }, group: { id: 'grp_9', name: EVIL }, last_result: result({ ok: false, error: EVIL }), status: 'crit' }), check('other', { removed_host_name: EVIL })] });
  await until(() => a.$('.udet table'), 'the detail');
  a.$('.urow[data-arg=chk_other]').click();
  await paneReady(a, 'other');
  assert.match(a.text('.udet'), /host removed/);
  await a.app.go('#/uptime/chk_evil');
  await paneReady(a, EVIL);
  assert.equal(a.app.document.querySelector('img'), null);
});

test('FR_INC_08 U5_11 the detail lists only the incidents of this check', async (t) => {
  const incident = (id, checkId, title, more = {}) => ({ id: `inc_${id}`, title, status: 'open', severity: 'crit', check: { id: checkId, name: 'x' }, opened_at: at(-300000), resolved_at: null, ...more });
  const a = await open(t, { checks: [check('shop'), check('api')], hash: '#/uptime/chk_shop', setup: (hub) => { hub.incidents = [incident(1, 'chk_shop', 'shop is failing'), incident(2, 'chk_api', 'api is failing'), incident(3, 'chk_shop', 'shop was down', { status: 'resolved', resolved_at: at(-60000) })]; } });
  await until(() => a.all('.u-inc').length === 2, 'the incidents');
  assert.match(a.text('.udet'), /Incidents from this check.*shop is failing.*Open · 5 min ago.*shop was down.*Resolved/);
  assert.doesNotMatch(a.text('.udet'), /api is failing/);
  assert.ok(calls(a.hub, 'GET /api/v1/incidents').every((c) => c.search.includes('check_id=chk_')));
  a.hub.incidents = [];
  a.hub.push('incident.changed', { incident_id: 'inc_1', status: 'resolved', check_id: 'chk_shop' });
  await until(() => /None so far/.test(a.text('.udet')), 'read again', 5000);
});

test('FR_INC_08 U5_11 the incidents are read from their route, and a refusal of it is not taken for no incidents', async (t) => {
  const a = await open(t, { checks: [check('shop')], hash: '#/overview', setup: (hub) => { hub.routes['GET /api/v1/incidents'] = () => problem(404, 'not_found'); } });
  await a.app.go('#/uptime');
  await until(() => /Trying again/.test(a.app.view()), 'the refusal');
  assert.equal(a.$('.upage'), null);
});

test('FR_UI_01 FR_CHECK_13 U5 the host detail lists its checks, and Add host offers to ping', async (t) => {
  const bound = { host: { id: 'hst_web-1', name: 'web-1' } };
  const a = await open(t, { hosts: [host('web-1')], checks: [check('here', bound), check('away')], hash: '#/overview/hst_web-1' });
  await until(() => a.$('.hc-row'), 'the card');
  assert.deepEqual(a.all('.hc-row b').map((e) => e.textContent), ['here']);
  assert.match(a.text('.dhead'), /All checks passing/);
  Object.assign(a.hub.checks[0], { status: 'crit', last_result: result({ ok: false, error: 'dns', latency_ms: null }) });
  a.hub.push('check.updated', { check_id: 'chk_here', status: 'crit' });
  await until(() => /DNS failed/.test(a.text('.hc-row')), 'the failure', 5000);
  assert.doesNotMatch(a.text('.dhead'), /All checks passing/);
  a.$('.hc-card [data-act=newcheck]').click();
  await until(() => a.$('#nc-host'), 'the form');
  assert.equal(a.$('#nc-host').dataset.value, 'hst_web-1');
  a.$('#nc-cancel').click();
  a.$('.hc-row').click();
  await until(() => a.app.window.location.hash === '#/uptime/chk_here' && a.text('.udet h2') === 'here', 'the check');
  a.$('[data-act=tohost]').click();
  await until(() => a.$('.hc-row'), 'back on the host');
  await a.app.go('#/overview');
  a.$('[data-act=addhost]').click();
  await until(() => a.$('#ah-grp') && a.$('#ah-ping'), 'the box');
  a.$('#ah-ping').click();
  await a.press('#ah-create');
  await until(() => a.hub.tokens.length === 1, 'the token');
  assert.equal(a.hub.tokens[0].asked.auto_ping, true);
});

test('FR_ALERT_11 U5 a failing-check rule can be narrowed to one check', async (t) => {
  const failing = rule('fail', { name: 'Uptime check failing', kind: 'check_failing', params: { consecutive_failures: 2, recover_passes: 2 }, for_seconds: 0, scope: { type: 'check', id: 'chk_b' } });
  const cert = rule('cert', { name: 'TLS certificate expiring', kind: 'cert_expiry', params: { days_below: 14 }, for_seconds: 0 });
  const a = await open(t, { checks: [check('a'), check('b', { name: 'Billing API' }), check('t', { type: 'tcp', target: 'x:1' })], hash: '#/overview' });
  a.hub.rules = [failing, cert];
  await a.app.go('#/alerts/rul_fail');
  await until(() => /Billing API/.test(a.text('#asent')), 'the name in the sentence');
  assert.equal(a.app.run('CHECKS.length'), 0);
  assert.match(a.text(`.arow[data-arg=rul_fail]`), /Billing API/);
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-scope'), 'the scope');
  a.pick('#re-scope', 'check:chk_a');
  a.$('#re-save').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/alert-rules/rul_fail').length === 1, 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_fail')[0].body, { scope: { type: 'check', id: 'chk_a' } });
  await a.app.go('#/alerts/rul_cert');
  await until(() => a.text('.udet h2') === 'TLS certificate expiring', 'the certificate rule');
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-scope'), 'the scope');
  a.$('#re-scope .msel-btn').click();
  assert.deepEqual(a.all('.msel-opt[data-v^="check:"]').map((o) => o.dataset.v), ['check:chk_a', 'check:chk_b']);
});

test('FR_UI_03 U5 a lost connection keeps the list and stops every change', async (t) => {
  const a = await open(t, { checks: [check('shop')] });
  await paneReady(a, 'shop');
  a.hub.down = true;
  a.hub.cut();
  await until(() => a.app.run('LIVE.state') === 'offline', 'offline', 10000);
  assert.equal(a.$('[data-act=urun]').getAttribute('aria-disabled'), 'true');
  a.$('[data-act=urun]').click();
  assert.equal(calls(a.hub, 'POST /api/v1/checks/chk_shop/run').length, 0);
  assert.ok(a.$('.urow'));
});

test('FR_UI_13 U5_8 a new reading does not scroll back to the open row, choosing another row still does', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')] });
  await paneReady(a, 'a');
  const pulled = [];
  a.app.window.Element.prototype.scrollIntoView = function () { pulled.push(this.dataset.arg); };
  Object.assign(a.hub.checks[0], { last_result: result({ latency_ms: 555 }) });
  a.hub.push('check.updated', { check_id: 'chk_a', status: 'ok' });
  await until(() => /555 ms/.test(a.row('a')), 'the new number', 5000);
  assert.deepEqual(pulled, []);
  a.$('.urow[data-arg=chk_b]').click();
  await paneReady(a, 'b');
  assert.deepEqual([...new Set(pulled)], ['chk_b']);
  await a.app.go('#/overview');
  pulled.length = 0;
  await a.app.go('#/uptime');
  await until(() => a.$('.urow[aria-current=true]'), 'the page again');
  assert.ok(pulled.includes('chk_b'));
});

async function readInFlight(a, id) {
  const lag = { reading: 0 };
  a.hub.routes['GET /api/v1/checks'] = async () => {
    const body = JSON.stringify({ items: a.hub.checks, next_cursor: null });
    lag.reading++;
    await pause(300);
    lag.reading--;
    return new Response(body, { headers: { 'Content-Type': 'application/json' } });
  };
  await pause(2100);
  a.hub.push('check.updated', { check_id: `chk_${id}`, status: 'ok' });
  await until(() => lag.reading, 'a read in flight', 5000);
}
const held = async (read, ms = 1500) => {
  for (const end = Date.now() + ms; Date.now() < end; await pause(10)) assert.ok(read(), 'an older read came back on screen');
};

test('FR_CHECK_10 U5_5 a read that began before an action does not bring the old state back', async (t) => {
  const a = await open(t, { checks: [check('shop'), check('api')], hash: '#/uptime/chk_shop' });
  await paneReady(a, 'shop');
  await readInFlight(a, 'shop');
  a.hub.runResult = result({ latency_ms: 777, trigger: 'manual' });
  a.hub.routes['POST /api/v1/checks/chk_shop/run'] = () => {
    a.hub.checks[0] = { ...a.hub.checks[0], last_result: a.hub.runResult, last_checked_at: a.hub.runResult.ts };
    return new Response(JSON.stringify(a.hub.runResult), { headers: { 'Content-Type': 'application/json' } });
  };
  a.$('[data-act=urun]').click();
  await until(() => /777 ms/.test(a.row('shop')), 'the run');
  await held(() => /777 ms/.test(a.row('shop')));
  await readInFlight(a, 'shop');
  a.$('[data-act=upause]').click();
  await until(() => a.text('[data-act=upause]') === 'Resume', 'paused');
  await held(() => a.text('[data-act=upause]') === 'Resume');
  await a.press('[data-act=uedit]');
  await a.press('#nc-delete');
  await readInFlight(a, 'shop');
  a.$('#nc-delete-yes').click();
  await until(() => !a.names().includes('shop'), 'deleted');
  await held(() => !a.names().includes('shop'));
});

test('FR_HUB_07 ARY108 opening the Uptime list asks for nothing twice', async (t) => {
  const a = await open(t, { checks: Array.from({ length: 60 }, (_, i) => check(`c${String(i).padStart(2, '0')}`)) });
  await paneReady(a, 'c00');
  await until(() => a.all('.urow .b90 .d-run').length === 60, 'every bar');
  await pause(1500);
  const asked = a.hub.calls.map((c) => c.key + c.search);
  assert.deepEqual(asked.filter((key, at) => asked.indexOf(key) !== at), []);
  assert.ok(asked.indexOf('GET /api/v1/stream') < asked.indexOf('GET /api/v1/hub/status'), asked.join(' '));
  assert.ok(asked.length <= 20, `${asked.length} requests: ${asked.join(' ')}`);
});

test('FR_CHECK_08 ARY108 the bars of sixty checks come in one request', async (t) => {
  let answer;
  const checks = Array.from({ length: 60 }, (_, i) => check(`c${String(i).padStart(2, '0')}`));
  const a = await open(t, { checks, setup: barsAnswer(() => new Promise((resolve) => { answer = resolve; })) });
  await until(() => a.all('.urow').length === 60 && answer, 'the list');
  await pause(500);
  const pane = a.$('.ulist');
  answer(new Response(JSON.stringify({ items: checks.map((c) => ({ ...c, history_90d: [{ day: '2026-01-01', state: 'ok' }] })), next_cursor: null }), { headers: { 'Content-Type': 'application/json' } }));
  await until(() => a.all('.urow .b90 .d-run').length === 60, 'every bar');
  assert.equal(a.$('.ulist'), pane);
  await pause(1500);
  assert.equal(barReads(a.hub).length, 1);
  assert.equal(a.hub.calls.filter((c) => /^GET \/api\/v1\/checks\/chk_c\d+$/.test(c.key)).length, 1);
});

test('FR_CHECK_08 ARY108 the bars of a list longer than one page are all read', async (t) => {
  const checks = [check('a'), check('b'), check('c')];
  const json = (body) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  const a = await open(t, { checks, setup: (hub) => {
    hub.routes['GET /api/v1/checks'] = (init, url) => {
      const items = url.searchParams.get('cursor') ? checks.slice(2) : checks.slice(0, 2);
      const days = url.searchParams.get('include') ? items.map((c) => ({ ...c, history_90d: [{ day: '2026-01-01', state: 'ok' }] })) : items;
      return json({ items: days, next_cursor: url.searchParams.get('cursor') ? null : 'next' });
    };
  } });
  await until(() => a.all('.urow .b90 .d-run').length === 3, 'every bar', 5000);
});

test('FR_UI_13 U5_7 the open check stays open when it leaves the tab by itself, until a tab or another check is chosen', async (t) => {
  const down = (id) => check(id, { status: 'crit', last_result: result({ ok: false, error: 'timeout', latency_ms: null, status_code: null }) });
  const a = await open(t, { checks: [down('a'), down('b')] });
  await a.press('[data-act=utab][data-arg=failing]');
  a.$('.urow[data-arg=chk_b]').click();
  await paneReady(a, 'b');
  Object.assign(a.hub.checks[1], { status: 'ok', last_result: result() });
  a.hub.push('check.updated', { check_id: 'chk_b', status: 'ok' });
  await until(() => a.text('.u-kick').startsWith('Up'), 'the recovery', 5000);
  assert.equal(a.text('.udet h2'), 'b');
  assert.deepEqual(a.names(), ['a', 'b']);
  assert.match(a.text('[data-act=utab][data-arg=failing]'), /1$/);
  await a.press('[data-act=utab][data-arg=all]');
  await a.press('[data-act=utab][data-arg=failing]');
  assert.deepEqual(a.names(), ['a']);
});

test('FR_UI_03 U5 a list that could not be read again says so until it can', async (t) => {
  const a = await open(t, { checks: [check('ping')] });
  await until(() => a.names().length === 1, 'the list');
  assert.doesNotMatch(a.text('.utools'), /Not up to date/);
  a.hub.routes['GET /api/v1/checks'] = () => problem(500, 'internal');
  await pause(2100);
  a.hub.push('check.updated', { check_id: 'chk_ping', status: 'ok' });
  await until(() => /Not up to date\. Trying again\./.test(a.text('.utools')), 'the notice', 5000);
  assert.equal(a.names().length, 1);
  delete a.hub.routes['GET /api/v1/checks'];
  await until(() => !/Not up to date/.test(a.text('.utools')), 'read again', 12000);
});

test('FR_UI_13 U5_8 marked text stays marked while results come in, and the page catches up once it is let go', async (t) => {
  const a = await open(t, { checks: [check('a'), check('b')] });
  await paneReady(a, 'a');
  const marked = a.$('.udet .u-target');
  const range = a.app.document.createRange();
  range.selectNodeContents(marked);
  a.app.window.getSelection().addRange(range);
  Object.assign(a.hub.checks[1], { name: 'renamed' });
  a.hub.push('check.updated', { check_id: 'chk_b', status: 'ok' });
  await until(() => calls(a.hub, 'GET /api/v1/checks').length >= 2, 'the list read again', 5000);
  await pause(500);
  assert.equal(a.$('.udet .u-target'), marked);
  assert.match(String(a.app.window.getSelection()), /example\.net/);
  a.app.window.getSelection().removeAllRanges();
  await until(() => a.names().includes('renamed'), 'the new name', 15000);
});

test('FR_CHECK_05 U5_6 a check the hub cannot run is neither failing, slow nor passing', async (t) => {
  const on = { host: { id: 'hst_web-1', name: 'web-1' }, config_error: 'hub_offline' };
  const down = { status: 'crit', last_result: result({ ok: false, error: 'timeout', latency_ms: null, status_code: null }) };
  const a = await open(t, { checks: [check('slow', { ...on, status: 'warn' }), check('shop', { ...on, ...down })] });
  await until(() => a.names().length === 2, 'the list');
  assert.match(a.text('.ustrip'), /Failing now0/);
  assert.deepEqual(a.all('.tabs button').map((b) => b.textContent.replace(/\s+/g, ' ')), ['All2', 'Failing0', 'Slow0', 'Paused0']);
  assert.equal(a.$('.urow .crit-ink, .u-facts .crit-ink'), null);
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.all('.hc-row').length === 2, 'the host');
  assert.doesNotMatch(a.text('.dhead'), /All checks passing/);
  assert.equal(a.$('.hc-row .crit-ink'), null);
});

test('FR_CHECK_09 U5_5 Undo of a pause leaves the view alone once another check is open', async (t) => {
  const down = (id) => check(id, { status: 'crit', last_result: result({ ok: false, error: 'timeout', latency_ms: null, status_code: null }) });
  const a = await open(t, { checks: [down('a'), check('b')] });
  await a.press('[data-act=utab][data-arg=failing]');
  await paneReady(a, 'a');
  await a.press('[data-act=upause]');
  await until(() => a.$('.toast .t-act'), 'undo');
  await a.press('[data-act=utab][data-arg=all]');
  a.$('.urow[data-arg=chk_b]').click();
  await paneReady(a, 'b');
  a.$('.toast .t-act').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/checks/chk_a').length === 2, 'undone');
  await pause(100);
  assert.equal(a.app.run('S.utab'), 'all');
});

test('FR_CHECK_06 U5_7 a slow check whose limit was removed does not name an empty one', async (t) => {
  const a = await open(t, { checks: [check('a', { status: 'warn', slow_ms: null, last_result: result({ slow: true, latency_ms: 900 }) })] });
  await paneReady(a, 'a');
  assert.match(a.text('.u-kick'), /^Slow ?every/);
});

test('FR_CHECK_13 ARY108 a check another admin adds shows on the open host at once, and an unknown one is looked for once', async (t) => {
  const a = await open(t, { hosts: [host('web-1')], hash: '#/overview/hst_web-1' });
  const reads = () => a.hub.calls.filter((c) => c.key === 'GET /api/v1/checks' && c.search.includes('host_id=hst_web-1')).length;
  await until(() => a.text('.detail').includes('No external uptime checks'), 'the empty list');
  const added = check('fresh', { status: 'pending', host: { id: 'hst_web-1', name: 'web-1' }, last_checked_at: null, last_result: null });
  a.hub.checks.push(added);
  a.hub.push('check.updated', { check_id: added.id, status: 'pending', last_result: null });
  await until(() => a.all('.hc-row').length === 1, 'the new check', 5000);
  const before = reads();
  for (let i = 0; i < 3; i++) {
    a.hub.push('check.updated', { check_id: 'chk_elsewhere', status: 'pending', last_result: null });
    await pause(2200);
  }
  assert.equal(reads(), before + 1);
  a.hub.push('check.updated', { check_id: 'chk_other', status: 'ok', last_result: result() });
  await pause(2200);
  assert.equal(reads(), before + 1);
  assert.equal(barReads(a.hub).length, 0, 'the page of a server shows no bars');
});

test('FR_UI_01 U5 the host detail says it is loading before it says there are no checks', async (t) => {
  const a = await open(t, { hosts: [host('web-1')], hash: '#/overview', setup: (hub) => { hub.routes['GET /api/v1/hosts/hst_web-1/series'] = () => new Promise(() => {}); } });
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('.hc-card'), 'the card');
  assert.match(a.text('.hc-card'), /Loading…/);
  assert.doesNotMatch(a.text('.hc-card'), /No external uptime checks/);
});

test('FR_CHECK_08 U5_3 an uptime of two decimals is shown as the hub sent it', async (t) => {
  const a = await open(t, { checks: [check('a', { uptime: { pct_24h: 81.85, pct_7d: 81.85, pct_90d: 81.85 } })] });
  await until(() => a.$('.urow'), 'the list');
  assert.equal(a.text('.urow .u-up'), '81.85%');
});

test('FR_UI_01 U5_10 the status line of a check wraps under its words', async (t) => {
  const a = await open(t, { checks: [check('a')] });
  await paneReady(a, 'a');
  assert.equal(a.$('.u-kick').style.flexWrap, 'wrap');
});

test('FR_INC_08 U5_11 a resolved incident says when it was resolved, not when it opened', async (t) => {
  const incident = { id: 'inc_1', title: 'shop was down', status: 'resolved', severity: 'crit', check: { id: 'chk_shop', name: 'shop' }, opened_at: at(-7_200_000), resolved_at: at(-180_000) };
  const a = await open(t, { checks: [check('shop')], setup: (hub) => { hub.incidents = [incident]; } });
  await until(() => a.$('.u-inc'), 'the incident');
  assert.match(a.text('.u-inc'), /Resolved · 3 min ago/);
});

test('FR_CHECK_08 U5_1 one reading is not drawn as an empty chart', async (t) => {
  const one = Array.from({ length: 96 }, (_, i) => (i === 95 ? 42 : null));
  const a = await open(t, { checks: [check('a'), check('b')], setup: (hub) => { hub.series = { chk_a: one, chk_b: one.map(() => null) }; } });
  await paneReady(a, 'a');
  await until(() => /Too few results yet to draw a line/.test(a.text('.u-chart')), a.text('.u-chart'));
  assert.equal(a.$('.u-chart svg'), null);
  a.$('.urow[data-arg=chk_b]').click();
  await paneReady(a, 'b');
  await until(() => /No answer in the last 24 hours/.test(a.text('.u-chart')), 'the empty chart');
});

test('FR_CHECK_12 U5_2 a target that cannot be read is answered with an example of its type', async (t) => {
  const a = await open(t);
  a.hub.routes['POST /api/v1/checks'] = () => problem(422, 'invalid_target', { errors: [{ field: 'target', code: 'invalid_format', message: 'Not a valid target for this type of check.' }] });
  a.$('#top [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'Shop');
  for (const [kind, example] of [['http', 'https://example.com/health'], ['tcp', 'db.example.com:5432'], ['icmp', 'server.example.com or 192.0.2.10']]) {
    a.$(`#nc-type [data-t=${kind}]`).click();
    a.type('#nc-target', 'shop');
    await until(() => !a.$('#nc-save').disabled, 'ready');
    a.$('#nc-save').click();
    await until(() => a.text('#nc-target-err') === `Not a valid target for this type of check. Write it like ${example}.`, a.text('#nc-target-err'));
  }
});

test('FR_CHECK_01 U5_2 a timeout above the interval is explained with the words of the form', async (t) => {
  const a = await open(t);
  a.hub.routes['POST /api/v1/checks'] = () => problem(422, 'validation_failed', { errors: [{ field: 'timeout_seconds', code: 'out_of_range', message: 'Must be below interval_seconds.' }] });
  a.$('#top [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'Shop');
  a.type('#nc-target', 'https://shop.example.net');
  a.$('#nc-save').click();
  await until(() => a.text('#nc-timeout-err') === 'Must be shorter than the time under Check every.', a.text('#nc-timeout-err'));
});

test('FR_CHECK_09 U5_4 a paused check is not offered a run', async (t) => {
  const a = await open(t, { checks: [check('shop', { status: 'paused', paused: true })] });
  await paneReady(a, 'shop');
  assert.equal(a.$('[data-act=urun]'), null);
  assert.equal(a.text('[data-act=upause]'), 'Resume');
});

test('FR_CHECK_09 U5_4 a run that answered takes the notice of a fixed ping permission with it', async (t) => {
  const a = await open(t, { checks: [check('nas', { type: 'icmp', target: 'nas.example.net', status: 'pending', config_error: 'icmp_not_permitted', last_checked_at: null, last_result: null })] });
  await paneReady(a, 'nas');
  assert.match(a.text('.udet'), /Ping is not allowed/);
  a.hub.routes['GET /api/v1/checks'] = () => new Promise(() => {});
  a.hub.runResult = result({ latency_ms: 3, status_code: null, trigger: 'manual' });
  a.$('[data-act=urun]').click();
  await until(() => /reply · 3 ms/.test(a.toasts()), 'the answer');
  assert.doesNotMatch(a.text('.udet'), /Ping is not allowed|Not checked/);
});

test('FR_CHECK_09 U5_1 the toast of a new check does not promise seconds', async (t) => {
  const a = await open(t);
  a.$('#top [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'Dead');
  a.type('#nc-target', 'https://dead.example.net');
  a.$('#nc-save').click();
  await until(() => /Created check “Dead”/.test(a.toasts()), 'the toast');
  assert.match(a.toasts(), /The first result can take a minute when the target does not answer\./);
});

test('FR_ALERT_11 U5 a rule whose check is gone says so in its sentence', async (t) => {
  const failing = rule('fail', { name: 'Uptime check failing', kind: 'check_failing', params: { consecutive_failures: 2, recover_passes: 2 }, for_seconds: 0, scope: { type: 'check', id: 'chk_gone' } });
  const a = await open(t, { checks: [check('a')], hash: '#/overview' });
  a.hub.rules = [failing];
  await a.app.go('#/alerts/rul_fail');
  await until(() => a.$('#asent'), 'the sentence');
  assert.match(a.text('#asent'), /a deleted check/);
  assert.match(a.text('.arow[data-arg=rul_fail]'), /A deleted check/);
});

test('FR_CHECK_10 U5_5 the detail says that the target was changed, to who may know it', async (t) => {
  const entry = (fields, ts) => ({ id: 'aud_1', ts, actor_label: 'a@example.com', action: 'check.update', target_type: 'check', target_id: 'chk_shop', outcome: 'ok', meta: { fields } });
  const audit = [entry(['name'], at(-60_000)), entry(['target'], at(-180_000))];
  const a = await open(t, { checks: [check('shop'), check('api')], hash: '#/uptime/chk_shop', setup: (hub) => { hub.audit = audit; } });
  await paneReady(a, 'shop');
  await until(() => /The target was changed 3 min ago\. Earlier results and uptime belong to the old one\./.test(a.text('.udet')), a.text('.udet'));
  assert.ok(calls(a.hub, 'GET /api/v1/audit-events').every((c) => c.search.includes('target_id=chk_') && c.search.includes('action=check.update')));
  a.$('.urow[data-arg=chk_api]').click();
  await paneReady(a, 'api');
  assert.doesNotMatch(a.text('.udet'), /target was changed/);
  const viewer = await open(t, { role: 'viewer', checks: [check('shop')], setup: (hub) => { hub.audit = audit; } });
  await paneReady(viewer, 'shop');
  assert.equal(calls(viewer.hub, 'GET /api/v1/audit-events').length, 0);
  assert.doesNotMatch(viewer.text('.udet'), /target was changed/);
});

const blocked = () => problem(422, 'target_blocked', { errors: [{ field: 'target', code: 'invalid_format', message: 'The hub does not connect to this address.' }] });

test('FR_CHECK_12 U5_2 a refused private address can be allowed where it was typed, and the form is saved as it stands', async (t) => {
  const a = await open(t);
  a.hub.routes['POST /api/v1/checks'] = blocked;
  a.$('#top [data-act=newcheck]').click();
  await until(() => a.$('#nc-save'), 'the form');
  a.type('#nc-name', 'NAS');
  for (const [kind, target, offered] of [['http', 'http://127.0.0.1:9', false], ['http', 'http://[::1]/', false], ['tcp', 'localhost:22', false], ['icmp', '169.254.169.254', false], ['icmp', 'fd00:ec2::254', false], ['tcp', '10.1.2.3:22', true], ['icmp', 'fd12::1', true], ['icmp', '100.64.0.9', true], ['tcp', 'nas.home:22', true], ['http', 'http://192.168.1.10/', true]]) {
    a.$(`#nc-type [data-t=${kind}]`).click();
    a.type('#nc-target', target);
    assert.equal(a.$('#nc-private').hidden, true, `${target} before`);
    await until(() => !a.$('#nc-save').disabled, 'ready');
    a.$('#nc-save').click();
    await until(() => a.text('#nc-target-err').startsWith('The hub does not connect'), target);
    assert.equal(a.$('#nc-private').hidden, !offered, target);
    assert.match(a.text('#nc-target-err'), offered ? /private network|your own network/ : /Loopback, link-local and metadata addresses are always refused\./, target);
  }
  assert.match(a.text('#nc-private'), /^Checks and channels may then reach machines on your own network\. ?Allow private addresses$/);
  assert.equal(calls(a.hub, 'PATCH /api/v1/hub/settings').length, 0);
  a.$('#nc-allow').click();
  await until(() => /allowed now\. Create the check again\./.test(a.text('#nc-private')), 'the answer');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/hub/settings')[0].body, { allow_private_targets: true });
  assert.equal(a.$('#nc-target-err').hidden, true);
  assert.equal(a.$('#nc-target').value, 'http://192.168.1.10/');
  assert.equal(a.$('#nc-name').value, 'NAS');
  delete a.hub.routes['POST /api/v1/checks'];
  a.$('#nc-save').click();
  await until(() => a.$('#modal-scrim').hidden && a.$('.urow'), 'saved');
  assert.equal(calls(a.hub, 'POST /api/v1/checks').at(-1).body.target, 'http://192.168.1.10/');
});

test('FR_CHECK_12 U5_2 nothing is offered once private addresses are allowed, and the notice of a blocked check says how', async (t) => {
  const meta = check('meta', { status: 'crit', last_result: result({ ok: false, error: 'blocked', latency_ms: null, status_code: null }) });
  const a = await open(t, { checks: [meta] });
  await paneReady(a, 'meta');
  assert.match(a.text('.udet'), /Private addresses, such as 192\.168\.1\.10, are refused until an admin allows them in Settings, Hub\./);
  const allowed = await open(t, { settings: { allow_private_targets: true } });
  allowed.hub.routes['POST /api/v1/checks'] = blocked;
  allowed.$('#top [data-act=newcheck]').click();
  await until(() => allowed.$('#nc-save'), 'the form');
  allowed.type('#nc-name', 'NAS');
  allowed.type('#nc-target', 'http://nas.home/');
  allowed.$('#nc-save').click();
  await until(() => /always refused/.test(allowed.text('#nc-target-err')), 'the refusal');
  assert.equal(allowed.$('#nc-private').hidden, true);
});

test('FR_CHECK_13 U5 Add host says when a new host got no ping check, and why', async (t) => {
  const enrolled = (name) => ({ id: `hst_${name}`, name, enrolled_at: at(), first_seen_at: at(), status: 'ok' });
  const a = await open(t, { checks: [check('b', { type: 'icmp', target: '93.184.216.34', host: { id: 'hst_public', name: 'public' } })], hash: '#/overview' });
  const add = async (ping) => {
    a.$('[data-act=addhost]').click();
    await until(() => a.$('#ah-grp') && a.$('#ah-ping'), 'the options');
    if (a.$('#ah-ping').checked !== ping) a.$('#ah-ping').click();
    await a.press('#ah-create');
    await until(() => a.$('#ah-wait'), 'the command');
    a.hub.tokens.at(-1).hosts = [enrolled('home'), enrolled('public')];
    await until(() => /home is reporting/.test(a.modal()), 'the hosts', 6000);
    await pause(1500);
    const said = a.modal();
    a.$('#ah-done').click();
    return said;
  };
  const said = await add(true);
  assert.match(said, /No ping check was made for home: it reports no public address, and the automatic ping only goes to one\. Add one with Add check on its page\./);
  assert.doesNotMatch(said, /No ping check was made for public/);
  assert.doesNotMatch(await add(false), /No ping check/);
});

test('FR_CHECK_09 U5_4 a failed run changes neither the status nor what the status line says', async (t) => {
  const a = await open(t, { checks: [check('shop')] });
  await paneReady(a, 'shop');
  a.hub.routes['GET /api/v1/checks'] = () => new Promise(() => {});
  a.hub.runResult = result({ ok: false, latency_ms: null, status_code: null, error: 'timeout', trigger: 'manual' });
  a.$('[data-act=urun]').click();
  await until(() => /no answer in time/.test(a.toasts()), 'the answer');
  assert.match(a.text('.u-kick'), /^Up/);
  assert.equal(a.$('.urow .si.crit, .urow .crit-ink'), null);
  assert.match(a.text('.ustrip'), /Failing now0/);
});

test('FR_CHECK_09 U5_4 the times of results are those of the hub zone', async (t) => {
  const ts = new Date(Date.now() - 5000).toISOString();
  const a = await open(t, { settings: { timezone: 'Pacific/Chatham' }, checks: [check('shop', { last_result: result({ ts }), last_checked_at: ts })] });
  await paneReady(a, 'shop');
  const there = new Intl.DateTimeFormat('en-GB', { timeZone: 'Pacific/Chatham', hourCycle: 'h23', hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(Date.parse(ts));
  assert.match(a.text('.udet tbody tr td'), new RegExp(`${there}$`));
});

test('FR_CHECK_09 U5_4 a run of a check that may take 50 seconds is waited for that long', async (t) => {
  const a = await open(t, { checks: [check('shop', { timeout_seconds: 50 })] });
  await paneReady(a, 'shop');
  const waits = [], real = a.app.window.setTimeout;
  a.app.window.setTimeout = (fn, ms, ...rest) => { waits.push(ms); return real(fn, ms, ...rest); };
  a.$('[data-act=urun]').click();
  await until(() => /Run now, shop/.test(a.toasts()), 'the answer');
  assert.ok(Math.max(...waits) >= 55_000, `waited at most ${Math.max(...waits)} ms`);
});

test('FR_UI_03 U5 a lost connection does not let a check be deleted from an open form', async (t) => {
  const a = await open(t, { checks: [check('shop')] });
  await paneReady(a, 'shop');
  await a.press('[data-act=uedit]');
  await until(() => a.$('#nc-delete'), 'the form');
  a.hub.down = true;
  a.hub.cut();
  await until(() => a.app.run('LIVE.state') === 'offline', 'offline', 10000);
  assert.equal(a.$('#nc-delete').getAttribute('aria-disabled'), 'true');
  a.$('#nc-delete').click();
  assert.equal(a.$('#nc-delete-yes'), null);
});

test('FR_CHECK_10 U5_2 taking a check off its host sends the group it shows', async (t) => {
  const a = await open(t, { hosts: [host('web-1')], checks: [check('shop', { host: { id: 'hst_web-1', name: 'web-1' }, group: { id: 'grp_1', name: 'Production' } })] });
  await a.press('[data-act=uedit]');
  await until(() => a.$('#nc-save'), 'the form');
  a.pick('#nc-host', '');
  a.$('#nc-save').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/checks/chk_shop').length === 1, 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/checks/chk_shop')[0].body, { host_id: null, group_id: 'grp_1' });
});

test('FR_CHECK_08 U5_3 the chart shades the time since the target went down', async (t) => {
  const a = await open(t, { checks: [check('up'), check('down', { status: 'crit', state_since: at(-3_600_000) })] });
  await paneReady(a, 'up');
  await until(() => a.$('.u-chart svg'), 'the chart');
  assert.equal(a.$('.u-chart rect[data-m-fade]'), null);
  a.$('.urow[data-arg=chk_down]').click();
  await paneReady(a, 'down');
  await until(() => a.$('.u-chart rect[data-m-fade]'), 'the shade');
  const x = Number(a.$('.u-chart rect[data-m-fade]').getAttribute('x'));
  assert.ok(x > 370 && x < 390, `shaded from ${x}`);
});

test('FR_CHECK_09 U5_5 Undo of a pause goes back to the tab it was paused from', async (t) => {
  const down = (id) => check(id, { status: 'crit', last_result: result({ ok: false, error: 'timeout', latency_ms: null, status_code: null }) });
  const a = await open(t, { checks: [down('a')] });
  await a.press('[data-act=utab][data-arg=failing]');
  await paneReady(a, 'a');
  await a.press('[data-act=upause]');
  await until(() => a.app.run('S.utab') === 'paused', 'paused');
  a.hub.routes['PATCH /api/v1/checks/chk_a'] = () => new Response(JSON.stringify(Object.assign(a.hub.checks[0], { paused: false, status: 'crit', paused_at: null })), { headers: { 'Content-Type': 'application/json' } });
  a.$('.toast .t-act').click();
  await until(() => a.app.run('S.utab') === 'failing', 'back to failing');
});
