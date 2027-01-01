import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, channel, fakeHub, host, problem, rule } from './fakehub.mjs';

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const calls = (hub, key) => hub.calls.filter((c) => c.key === key);
const writes = (hub) => hub.calls.filter((c) => !c.key.startsWith('GET') && !c.key.endsWith('/preview'));
const ref = ({ id, name, type }) => ({ id, name, type });
const status = (more) => ({ ...rule('x').status, ...more });
const EVIL = '<img src=x onerror=alert(1)>';

async function open(t, { rules = [], channels = [], values = {}, hash = '#/alerts', setup, ...more } = {}) {
  const hub = fakeHub(more);
  hub.values = values;
  hub.rules = rules;
  hub.channels = channels;
  setup?.(hub);
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent ?? '';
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
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  await until(() => $('.apage'), 'the alerts page');
  const channelsTab = async () => {
    await press('[data-act=atab][data-arg=channels]');
    await until(() => $('.a-pagehead'), 'the channels tab');
  };
  const modal = () => text('#modal-scrim:not([hidden]):not([data-leave]) .modal');
  return { hub, app, $, all, text, type, pick, press, channelsTab, modal };
}

const seeded = (more = {}) => rule('offline', { name: 'Host offline', kind: 'host_offline', urgency: 'wake', params: {}, for_seconds: 180, ...more });
const disk = (more = {}) => rule('disk', { name: 'Disk almost full', ...more });
const phone = (more = {}) => channel('phone', { name: 'Phone', default_urgencies: ['wake', 'today'], ...more });

test('FR_ALERT_11 FR_NOTIF_02 U6a_1 a new hub gets ntfy on a phone, sees the topic once and a test arrives', async (t) => {
  const a = await open(t, { rules: [seeded()] });
  assert.match(a.text('.arow'), /No channel/);
  assert.match(a.text('#astat'), /1 rule with no working channel/);
  await a.channelsTab();
  assert.match(a.text('.a-page'), /nobody is told.*ntfy on your phone/);
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  assert.equal(a.$('#ch-name').value, 'Phone');
  assert.equal(a.$('#ch-base_url').value, 'https://ntfy.sh');
  assert.deepEqual(a.all('#ch-def input').map((i) => i.checked), [true, true]);
  a.$('#ch-save').click();
  await until(() => a.$('#ch-topic-shown'), 'the topic');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/channels')[0].body, { name: 'Phone', type: 'ntfy', default_urgencies: ['wake', 'today'], config: { base_url: 'https://ntfy.sh' } });
  assert.equal(a.text('#ch-topic-shown'), 'TESTTESTTESTTEST');
  assert.match(a.modal(), /ntfy app.*Play.*F-Droid.*App Store/);
  assert.match(a.modal(), /works like a password/);
  assert.match(a.modal(), /1 rule sends to it/);
  assert.doesNotMatch(a.modal(), /Use another server/);
  const copied = [];
  a.app.window.navigator.clipboard = undefined;
  a.app.window.document.execCommand = () => copied.push(a.app.window.getSelection().toString()) > 0;
  a.$('#ch-copy').click();
  await until(() => a.text('#ch-copy') === 'Copied', 'copied');
  assert.deepEqual(copied, ['TESTTESTTESTTEST']);
  a.$('#ch-test').click();
  await until(() => a.text('#ch-result').includes('Delivered'), 'the result');
  assert.match(a.text('#ch-result'), /phone stays quiet/);
  assert.equal(calls(a.hub, 'POST /api/v1/channels/chn_new1/test').length, 1);
  a.$('#ch-done').click();
  await until(() => a.text('.a-chan').includes('Delivered') && a.$('#modal-scrim').hidden, 'the row');
  assert.doesNotMatch(a.app.document.body.textContent, /TESTTESTTESTTEST/);
  assert.match(a.text('.a-chan'), /Phone.*ntfy.*ntfy\.sh.*Default for Wake me up, Tell me today · 1 rule/);
  await a.press('[data-act=atab][data-arg=rules]');
  await until(() => !a.text('.arow').includes('No channel'), 'the rule routed');
  assert.match(a.text('.agrp'), /Phone · pushes day or night/);
});

test('FR_NOTIF_01 U6a_1 a second channel is a default for nothing until the admin says so, and an own ntfy server is named', async (t) => {
  const a = await open(t, { channels: [phone()] });
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  assert.deepEqual(a.all('#ch-def input').map((i) => i.checked), [false, false]);
  a.type('#ch-name', 'Office');
  a.type('#ch-base_url', 'https://ntfy.example.net');
  a.type('#ch-topic', 'my_topic');
  a.$('#ch-save').click();
  await until(() => a.$('#ch-topic-shown'), 'the topic');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/channels')[0].body.config, { base_url: 'https://ntfy.example.net', topic: 'my_topic' });
  assert.equal(a.text('#ch-topic-shown'), 'my_topic');
  assert.match(a.modal(), /Use another server set to https:\/\/ntfy\.example\.net/);
});

test('FR_NOTIF_01 U6a_2 each service asks only for what it needs', async (t) => {
  const a = await open(t);
  await a.channelsTab();
  const add = async (kind, filled) => {
    await a.press('[data-act=newchan]');
    await until(() => a.$('#ch-type'), 'the form');
    a.pick('#ch-type', kind);
    const inputs = a.all('#ch-fields input').map((i) => i.id.slice(3));
    for (const [key, value] of Object.entries(filled)) a.type(`#ch-${key}`, value);
    a.$('#ch-save').click();
    return inputs;
  };
  assert.deepEqual(await add('telegram', {}), ['bot_token', 'chat_id', 'message_thread_id']);
  assert.match(a.text('#ch-bot_token-err') + a.text('#ch-chat_id-err'), /Required.*Required/);
  assert.equal(calls(a.hub, 'POST /api/v1/channels').length, 0);
  assert.ok(a.$('#ch-bot_token').classList.contains('m-secret'));
  a.type('#ch-bot_token', '123:abcTESTTEST');
  a.type('#ch-chat_id', '-100');
  a.$('#ch-save').click();
  await until(() => calls(a.hub, 'POST /api/v1/channels').length === 1, 'telegram');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/channels')[0].body, { name: 'Telegram', type: 'telegram', default_urgencies: ['wake', 'today'], config: { bot_token: '123:abcTESTTEST', chat_id: '-100' } });
  await a.press('#ch-done');
  assert.deepEqual(await add('discord', { url: 'https://discord.example/hook' }), ['url']);
  await until(() => calls(a.hub, 'POST /api/v1/channels').length === 2, 'discord');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/channels')[1].body.config, { url: 'https://discord.example/hook', format: 'discord' });
  assert.equal(calls(a.hub, 'POST /api/v1/channels')[1].body.type, 'webhook');
  await a.press('#ch-done');
  assert.deepEqual(await add('slack', { url: 'https://slack.example/hook' }), ['url']);
  await until(() => calls(a.hub, 'POST /api/v1/channels').length === 3, 'slack');
  assert.equal(calls(a.hub, 'POST /api/v1/channels')[2].body.config.format, 'slack');
  await a.press('#ch-done');
  assert.deepEqual(await add('json', { url: 'https://hooks.example/x', header_name: 'Authorization', header_value: 'Bearer TEST' }), ['url', 'header_name', 'header_value']);
  await until(() => calls(a.hub, 'POST /api/v1/channels').length === 4, 'json');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/channels')[3].body.config, { url: 'https://hooks.example/x', header_name: 'Authorization', header_value: 'Bearer TEST', format: 'json' });
});

test('FR_NOTIF_01 ARY107 a message link pasted into Chat ID fills in the chat and the topic', async (t) => {
  const a = await open(t);
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  a.pick('#ch-type', 'telegram');
  assert.match(a.modal(), /Copy Link.*https:\/\/t\.me\/c\/1234567890\/45\/678.*-1001234567890.*45/);
  const read = () => [a.$('#ch-chat_id').value, a.$('#ch-message_thread_id').value];
  for (const [pasted, chat, topic] of [
    ['https://t.me/c/1234567890/45/678', '-1001234567890', '45'],
    [' t.me/c/1234567890/678 ', '-1001234567890', '45'],
    ['https://t.me/c/22/1/678', '-1000000000022', ''],
    ['https://t.me/c/12345678901/45/678', '-1012345678901', '45'],
    ['https://t.me/c/1234567890/45/678?single', '-1001234567890', '45'],
    ['https://t.me/c/1234567890/678?single&thread=46', '-1001234567890', '46'],
    ['https://t.me/Home_Alerts/47/678', '@Home_Alerts', '47'],
    ['https://t.me/home_alerts/678', '@home_alerts', '47'],
    ['https://t.me/c/1234567890/45/678', '-1001234567890', '45'],
    ['https://t.me/c/1234567890/678?comment=9', 'https://t.me/c/1234567890/678?comment=9', '45'],
    ['https://t.me/c/1234567890', 'https://t.me/c/1234567890', '45'],
    ['https://t.me/+AbCdEf12345', 'https://t.me/+AbCdEf12345', '45'],
    ['https://example.net/c/1234567890/45/678', 'https://example.net/c/1234567890/45/678', '45'],
    ['-100200', '-100200', '45'],
    ['@alerts', '@alerts', '45'],
  ]) {
    a.type('#ch-chat_id', pasted);
    assert.deepEqual(read(), [chat, topic], pasted);
  }
  const typed = a.$('#ch-chat_id');
  typed.value = 'https://t.me/c/5/6/7';
  for (const inputType of ['insertText', 'insertCompositionText', 'deleteContentBackward']) {
    typed.dispatchEvent(new a.app.window.InputEvent('input', { bubbles: true, inputType }));
    assert.deepEqual(read(), ['https://t.me/c/5/6/7', '45'], `${inputType} is left alone until the field is left`);
  }
  typed.dispatchEvent(new a.app.window.Event('change', { bubbles: true }));
  assert.deepEqual(read(), ['-1000000000005', '6']);
  typed.value = 'https://t.me/c/5/7/8';
  a.type('#ch-bot_token', '123:abcTESTTEST');
  await a.press('#ch-save');
  await until(() => calls(a.hub, 'POST /api/v1/channels').length === 1, 'telegram');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/channels')[0].body.config, { bot_token: '123:abcTESTTEST', chat_id: '-1000000000005', message_thread_id: '7' });
});

test('FR_NOTIF_02 ARY107 the topic of a channel is shown, and emptying it sends the empty value', async (t) => {
  const a = await open(t, { channels: [channel('tg', { type: 'telegram', summary: 'Telegram', config: { chat_id: '-100', message_thread_id: '45' } }), channel('lost', { name: 'lost', type: 'telegram', summary: 'Telegram', needs_reentry: true, config: undefined })] });
  await a.channelsTab();
  await a.press('[data-act=chedit][data-arg=chn_tg]');
  await until(() => a.$('#ch-save'), 'the form');
  assert.equal(a.$('#ch-message_thread_id').value, '45');
  a.type('#ch-message_thread_id', '');
  await a.press('#ch-save');
  await until(() => calls(a.hub, 'PATCH /api/v1/channels/chn_tg').length === 1, 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_tg')[0].body, { config: { message_thread_id: '' } });
  await a.press('[data-act=chedit][data-arg=chn_lost]');
  await until(() => a.$('#ch-save'), 'the form of the lost channel');
  a.type('#ch-chat_id', '-100');
  await a.press('#ch-save');
  assert.match(a.text('#ch-bot_token-err'), /Type it again/);
  assert.equal(a.text('#ch-message_thread_id-err'), '');
});

test('FR_NOTIF_02 U6a_2 editing sends only what changed, with the address beside every new secret', async (t) => {
  const a = await open(t, { channels: [phone({ secret_hints: { topic: 'WXYZ', access_token: 'oken' }, config: { base_url: 'https://ntfy.example.net' } })] });
  await a.channelsTab();
  const edit = async (fill) => {
    await a.press('[data-act=chedit]');
    await until(() => a.$('#ch-fields'), 'the form');
    fill();
    const before = calls(a.hub, 'PATCH /api/v1/channels/chn_phone').length;
    a.$('#ch-save').click();
    await pause(20);
    return calls(a.hub, 'PATCH /api/v1/channels/chn_phone').slice(before).map((c) => c.body);
  };
  await a.press('[data-act=chedit]');
  await until(() => a.$('#ch-fields'), 'the form');
  assert.equal(a.$('#ch-topic').value + a.$('#ch-access_token').value, '');
  assert.equal(a.$('#ch-topic').placeholder, 'Unchanged, ends WXYZ');
  assert.equal(a.$('#ch-base_url').value, 'https://ntfy.example.net');
  a.$('#ch-cancel').click();
  assert.deepEqual(await edit(() => {}), []);
  assert.deepEqual(await edit(() => a.type('#ch-name', 'Pocket')), [{ name: 'Pocket' }]);
  await until(() => a.text('.a-chan b') === 'Pocket', 'renamed');
  assert.deepEqual(await edit(() => a.type('#ch-access_token', 'tk_TEST')), [{ config: { access_token: 'tk_TEST', base_url: 'https://ntfy.example.net' } }]);
  assert.deepEqual(await edit(() => a.$('#ch-enabled').click()), [{ enabled: false }]);
  await until(() => a.text('.a-chan').includes('Switched off'), 'off');
  assert.deepEqual(await edit(() => a.all('#ch-def input')[0].click()), [{ default_urgencies: ['today'] }]);
  assert.deepEqual(await edit(() => a.type('#ch-base_url', 'https://other.example')), []);
  assert.match(a.text('#ch-topic-err'), /address changed/);
  assert.equal(a.$('#ch-access_token-err'), null);
  a.type('#ch-topic', 'new_topic');
  a.type('#ch-access_token', 'tk_NEW');
  a.$('#ch-save').click();
  await until(() => a.$('#ch-topic-shown'), 'the new topic');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_phone').at(-1).body, { config: { base_url: 'https://other.example', topic: 'new_topic', access_token: 'tk_NEW' } });
  assert.equal(a.text('#ch-topic-shown'), 'new_topic');
});

test('FR_NOTIF_02 U6a_2 a webhook keeps its format in every change, and a new address needs its header again', async (t) => {
  const hook = channel('hook', { type: 'webhook', summary: 'Discord', config: { format: 'discord', url_host: 'discord.example', header_name: 'X-Key' }, secret_hints: { url: 'abcd', header_value: '' } });
  const a = await open(t, { channels: [hook] });
  await a.channelsTab();
  await a.press('[data-act=chedit]');
  await until(() => a.$('#ch-format'), 'the form');
  assert.equal(a.$('#ch-url').placeholder, 'Unchanged, on discord.example');
  assert.equal(a.$('#ch-header_value').placeholder, 'Unchanged');
  a.type('#ch-header_name', 'X-Other');
  a.$('#ch-save').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/channels/chn_hook').length === 1, 'the header');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_hook')[0].body, { config: { header_name: 'X-Other', format: 'discord' } });
  await until(() => !a.$('#ch-save'), 'closed');
  await a.press('[data-act=chedit]');
  await until(() => a.$('#ch-format'), 'the form');
  a.type('#ch-url', 'https://discord.example/new');
  a.type('#ch-header_name', 'X-New');
  a.$('#ch-save').click();
  assert.match(a.text('#ch-header_value-err'), /value of the header/);
  a.type('#ch-header_value', 'Bearer TEST');
  a.pick('#ch-format', 'slack');
  a.type('#ch-url', 'https://discord.example/new');
  a.type('#ch-header_value', 'Bearer TEST');
  a.$('#ch-save').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/channels/chn_hook').length === 2, 'the address');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_hook')[1].body, { config: { url: 'https://discord.example/new', header_value: 'Bearer TEST', format: 'slack' } });
});

test('FR_NOTIF_02 U6a_2 after the key is lost every saved secret is typed again, with its address', async (t) => {
  const lost = { needs_reentry: true, config: undefined };
  const a = await open(t, { channels: [
    channel('ntfy', { ...lost, secret_hints: { topic: 'WXYZ', access_token: 'oken' } }),
    channel('tg', { ...lost, type: 'telegram', summary: 'Telegram', secret_hints: { bot_token: 'abcd' } }),
    channel('web', { ...lost, type: 'webhook', summary: 'Slack', secret_hints: { url: 'abcd', header_value: 'TEST' } }),
  ] });
  await a.channelsTab();
  assert.equal(a.all('.a-chan').filter((e) => /cannot be read/.test(e.textContent)).length, 3);
  for (const [id, fields, sent] of [
    ['ntfy', { base_url: 'https://ntfy.sh', topic: 'again', access_token: 'tk_TEST' }, { base_url: 'https://ntfy.sh', topic: 'again', access_token: 'tk_TEST' }],
    ['tg', { bot_token: '1:TEST', chat_id: '7' }, { bot_token: '1:TEST', chat_id: '7' }],
    ['web', { url: 'https://hooks.example/x', header_name: 'X-Key', header_value: 'v' }, { url: 'https://hooks.example/x', header_value: 'v', header_name: 'X-Key', format: 'slack' }],
  ]) {
    await a.press(`[data-act=chedit][data-arg=chn_${id}]`);
    await until(() => a.$('#ch-fields'), 'the form');
    assert.equal(a.all('#ch-fields input').map((i) => i.value).join(''), '');
    const [first] = Object.keys(fields);
    for (const [key, value] of Object.entries(fields)) if (key === first || key === 'header_value') a.type(`#ch-${key}`, value);
    a.$('#ch-save').click();
    assert.match(a.text('#modal-scrim .modal'), /cannot be read|Name the header/, id);
    assert.equal(calls(a.hub, `PATCH /api/v1/channels/chn_${id}`).length, 0, id);
    for (const [key, value] of Object.entries(fields)) a.type(`#ch-${key}`, value);
    a.$('#ch-save').click();
    await until(() => calls(a.hub, `PATCH /api/v1/channels/chn_${id}`).length === 1, id);
    assert.deepEqual(calls(a.hub, `PATCH /api/v1/channels/chn_${id}`)[0].body, { config: sent });
    if (a.$('#ch-done')) a.$('#ch-done').click();
    await pause(20);
  }
});

test('FR_NOTIF_01 U6a_2 what the hub refuses is shown beside the field it is about', async (t) => {
  const a = await open(t, { channels: [phone()] });
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  a.$('#ch-save').click();
  await until(() => a.text('#ch-name-err') === 'Another channel has this name.', 'the name');
  a.type('#ch-name', 'Second');
  a.hub.routes['POST /api/v1/channels'] = () => problem(422, 'target_blocked', { errors: [{ field: 'config.base_url', code: 'invalid_format', message: 'The hub does not connect to this address.' }] });
  a.$('#ch-save').click();
  await until(() => a.text('#ch-base_url-err') === 'The hub does not connect to this address.', 'the address');
  assert.equal(a.$('#ch-save').disabled, false);
});

test('FR_NOTIF_03 FR_NOTIF_09 U6a_3 a test says what happened and what to do next', async (t) => {
  const a = await open(t, { channels: [phone(), channel('tg', { type: 'telegram', summary: 'Telegram' }), channel('web', { type: 'webhook', summary: 'Webhook' })] });
  await a.channelsTab();
  const row = (id) => a.text(`.a-chan[data-ch=chn_${id}] .a-res`);
  const cases = [
    ['phone', 'dns_failed', /server name could not be looked up\. Check the address, and that the hub is online/],
    ['phone', 'connect_failed', /Could not connect.*server is up/],
    ['phone', 'timeout', /No answer within 10 seconds.*test again/],
    ['phone', 'tls_failed', /certificate/],
    ['phone', 'blocked_target', /does not connect to this address/],
    ['phone', 'http_3xx (301)', /redirects elsewhere \(HTTP 301\)\..*final address/],
    ['phone', 'http_4xx (403)', /ntfy refused it \(HTTP 403\)\..*access token/],
    ['tg', 'http_4xx (400)', /Telegram refused it.*chat ID/],
    ['web', 'http_4xx (404)', /receiver refused it.*URL/],
    ['web', 'http_4xx (429)', /too many messages.*Wait a minute/],
    ['web', 'http_5xx (502)', /had an error.*Test again later/],
    ['web', 'mystery', /The message was not sent\./],
  ];
  for (const [id, error, expected] of cases) {
    a.hub.testResult = { ok: false, latency_ms: 5, http_status: null, error };
    await a.press(`[data-act=atest][data-arg=chn_${id}]`);
    await until(() => expected.test(row(id)), `${error} on ${id}: ${row(id)}`);
    assert.match(row(id), /Failed/);
  }
  for (const [refusal, expected] of [
    [() => problem(429, 'rate_limited', {}, { 'Retry-After': '12' }), /Too many requests\. Try again in 12 s/],
    [() => problem(409, 'channel_disabled'), /channel is off\. Switch it on in Edit/],
    [() => problem(409, 'secret_needs_reentry'), /cannot be read\. Open Edit/],
    [() => { throw new TypeError('lost'); }, /Lost the connection.*Reload/],
  ]) {
    a.hub.routes['POST /api/v1/channels/chn_phone/test'] = refusal;
    await a.press('[data-act=atest][data-arg=chn_phone]');
    await until(() => expected.test(row('phone')), `${expected}: ${row('phone')}`);
  }
  delete a.hub.routes['POST /api/v1/channels/chn_phone/test'];
  a.hub.channels[0].last_test_at = at(1000);
  a.hub.channels[0].last_test_ok = true;
  a.hub.channels[0].last_error = null;
  a.hub.push('hub.status_changed', {});
  await until(() => row('phone').includes('Delivered'), 'the newer result from elsewhere replaces the refusal');
});

test('FR_NOTIF_03 U6a_3 a slow test cannot be pressed twice, and its answer is there after leaving the page', async (t) => {
  const a = await open(t, { channels: [phone()] });
  await a.channelsTab();
  let answer;
  a.hub.routes['POST /api/v1/channels/chn_phone/test'] = () => new Promise((resolve) => {
    answer = () => {
      Object.assign(a.hub.channels[0], { last_test_at: at(), last_test_ok: true });
      resolve(new Response(JSON.stringify({ ok: true, tested_at: at(), error: null })));
    };
  });
  await a.press('[data-act=atest]');
  await until(() => a.text('.a-test') === 'Sending…', 'sending');
  assert.equal(a.$('.a-test').getAttribute('aria-busy'), 'true');
  a.$('.a-test').click();
  a.$('.a-test').click();
  await a.app.go('#/overview');
  await a.app.go('#/alerts');
  await a.channelsTab();
  assert.equal(a.text('.a-test'), 'Sending…');
  assert.equal(calls(a.hub, 'POST /api/v1/channels/chn_phone/test').length, 1);
  answer();
  await until(() => a.text('.a-res').includes('Delivered'), 'the answer');
  assert.equal(a.text('.a-test'), 'Send test');
});

test('FR_ALERT_11 U6a_4 deleting the only channel of a wake rule names the rule, then says it has none', async (t) => {
  const ch = phone();
  const other = channel('other');
  const a = await open(t, { channels: [ch, other], rules: [seeded({ channels: [ref(ch)] }), disk({ channels: [ref(ch), ref(other)] })] });
  assert.deepEqual(a.all('#achips .chip').map((c) => c.textContent), ['All2', 'Firing0', 'Muted0', 'Off0']);
  await a.channelsTab();
  await a.press('[data-act=chedit][data-arg=chn_phone]');
  await a.press('#ch-delete');
  assert.match(a.modal(), /Delete Phone\?.*send only to it.*Host offline \(Wake me up\)/);
  assert.doesNotMatch(a.modal(), /Disk almost full/);
  assert.equal(calls(a.hub, 'DELETE /api/v1/channels/chn_phone').length, 0);
  a.$('#ch-delete-keep').click();
  assert.ok(a.$('#ch-save'));
  a.$('#ch-delete').click();
  a.hub.warnings = ['wake_channels_failing'];
  a.hub.routes['GET /api/v1/hub/status'] = () => new Response(JSON.stringify({ now: at(), version: a.hub.version, onboarding: a.hub.onboarding, warnings: a.hub.warnings }));
  a.$('#ch-delete-yes').click();
  await until(() => a.text('#toasts').includes('No channel now: Host offline'), 'the toast');
  assert.doesNotMatch(a.text('#toasts'), /Disk almost full/);
  await until(() => a.app.document.activeElement.dataset.act === 'newchan', 'focus on Add channel');
  await until(() => a.text('#sysbar').includes('has no working channel'), 'the banner');
  await a.press('[data-act=atab][data-arg=rules]');
  await until(() => a.text('.arow[data-arg=rul_offline]').includes('No channel'), 'the row');
  await a.app.go('#/alerts/rul_offline');
  await until(() => a.text('#adest').includes('nobody is told'), 'the detail');
});

test('FR_ALERT_03 U6a_5 a rule from nothing, one from the suggestion, a switch, a copy and a delete', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch], hosts: [host('web-1'), host('db-1')] });
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-save'), 'the editor');
  assert.deepEqual(a.all('#re-ch input').map((i) => i.checked), [true]);
  a.type('#re-name', 'Web CPU');
  a.pick('#re-metric', 'cpu');
  a.pick('#re-scope', 'host:hst_web-1');
  a.type('#re-th', '80');
  a.type('#re-cl', '70');
  a.type('#re-dur', '5');
  a.$('#re-save').click();
  await until(() => a.text('.udet h2') === 'Web CPU', 'the new rule selected');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/alert-rules')[0].body, { kind: 'metric_threshold', name: 'Web CPU', urgency: 'today', runbook: '', scope: { type: 'host', id: 'hst_web-1' }, params: { metric: 'cpu', operator: 'above', threshold: 80, clear_threshold: 70 }, for_seconds: 300, channel_ids: ['chn_phone'], remind_every_seconds: 14400 });
  assert.match(a.text('.arow[aria-current=true]'), /Web CPU.*web-1/);
  assert.match(a.app.window.location.hash, /alerts\/rul_new1/);

  await a.press('[data-act=apreset]');
  await until(() => a.text('.udet h2') === 'RAM running out', 'the preset');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/alert-rules')[1].body, { preset_key: 'ram_low', kind: 'metric_threshold', name: 'RAM running out' });
  await until(() => !a.$('[data-act=apreset]'), 'the suggestion gone');

  await a.press('.arow[data-arg=rul_new1] .a-sw');
  assert.equal(a.$('.arow[data-arg=rul_new1] .a-sw').getAttribute('aria-checked'), 'false');
  await until(() => a.text('.arow[data-arg=rul_new1] .a-last') === 'Off', 'off');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_new1').at(-1).body, { enabled: false });

  await a.app.go('#/alerts/rul_new1');
  await until(() => a.text('.udet h2') === 'Web CPU', 'back');
  await a.press('[data-act=adup]');
  await a.press('#re-save');
  await until(() => a.text('.udet h2') === 'Web CPU (copy)', 'the copy');
  const copy = calls(a.hub, 'POST /api/v1/alert-rules')[2].body;
  assert.equal(copy.name, 'Web CPU (copy)');
  assert.equal(copy.params.threshold, 80);
  assert.deepEqual(copy.scope, { type: 'host', id: 'hst_web-1' });

  await a.press('[data-act=aedit]');
  await a.press('#re-delete');
  assert.match(a.modal(), /Delete Web CPU \(copy\)\?/);
  a.$('#re-delete-yes').click();
  await until(() => !a.text('.ulist').includes('Web CPU (copy)'), 'deleted');
  await until(() => a.app.document.activeElement.dataset.act === 'newrule', 'focus on New rule');
  assert.equal(calls(a.hub, 'DELETE /api/v1/alert-rules/rul_new3').length, 1);
});

test('FR_ALERT_02 U6a_5 the RAM rule a new hub ships switched off is a suggestion until it is turned on', async (t) => {
  const made = at(-86_400_000);
  const ram = rule('ram', { name: 'RAM running out', preset_key: 'ram_low', enabled: false, created_at: made, updated_at: made, params: { metric: 'mem_available', operator: 'below', threshold: 10, clear_threshold: 15 }, status: status({ state: 'off' }) });
  const a = await open(t, { rules: [ram, disk()] });
  a.hub.presets = [{ ...a.hub.presets[0], installed_rule_id: 'rul_ram' }];
  a.hub.push('rule.state_changed', { rule_id: 'rul_ram', state: 'off' });
  await until(() => a.$('[data-act=apreset]'), 'the card');
  assert.equal(a.$('.arow[data-arg=rul_ram]'), null);
  assert.match(a.text('.apre'), /Suggested, off.*RAM running out.*Tell me today/);
  assert.match(a.text('[data-act=afilter][data-arg=off]'), /Off0/);
  await a.press('[data-act=apreset]');
  await until(() => a.$('.arow[data-arg=rul_ram]') && !a.$('[data-act=apreset]'), 'turned on');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_ram')[0].body, { enabled: true });
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules').length, 0);
  await until(() => a.text('.udet h2') === 'RAM running out', 'opened');
  a.hub.rules[0].updated_at = at();
  await a.press('.arow[data-arg=rul_ram] .a-sw');
  await until(() => a.text('.arow[data-arg=rul_ram] .a-last') === 'Off', 'off');
  await pause(300);
  assert.equal(a.$('[data-act=apreset]'), null);
});

test('FR_ALERT_11 U6a_5 a preset with no channel to go to says so and offers one', async (t) => {
  const a = await open(t);
  await a.press('[data-act=apreset]');
  await until(() => a.text('#toasts').includes('Add one first'), 'the toast');
  a.$('#toasts .t-act').click();
  await until(() => a.$('#ch-save'), 'the channel form');
});

test('FR_ALERT_03 U6a_5 the editor sends only the fields that changed, so another admin keeps theirs', async (t) => {
  const ch = phone();
  const other = channel('other', { name: 'Other' });
  const a = await open(t, { channels: [ch, other], rules: [disk({ channels: [ref(ch)], runbook: 'first' })] });
  const patches = () => calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk').map((c) => c.body);
  const edit = async (fill) => {
    await a.press('[data-act=aedit]');
    await until(() => a.$('#re-save'), 'the editor');
    fill();
    const before = patches().length;
    a.$('#re-save').click();
    await until(() => !a.$('#re-save'), 'closed');
    return patches().slice(before);
  };
  assert.deepEqual(await edit(() => {}), []);
  assert.deepEqual(await edit(() => {
    Object.assign(a.hub.rules[0], { name: 'Renamed elsewhere', urgency: 'wake', for_seconds: 600 });
    a.hub.rules[0].params.clear_threshold = 70;
    a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
    a.type('#re-th', '85');
  }), [{ params: { threshold: 85 } }]);
  await until(() => a.text('.udet h2') === 'Renamed elsewhere', 'the other change shown');
  assert.equal(a.hub.rules[0].for_seconds, 600);
  assert.deepEqual(await edit(() => a.type('#re-todo', 'second')), [{ runbook: 'second' }]);
  assert.deepEqual(await edit(() => a.type('#re-dur', '3')), [{ for_seconds: 180 }]);
  assert.deepEqual(await edit(() => a.all('#re-ch input').find((i) => i.value === 'chn_other').click()), [{ channel_ids: ['chn_phone', 'chn_other'] }]);
  assert.deepEqual(await edit(() => a.type('#re-cl', '')), [{ params: { clear_threshold: null } }]);
  assert.deepEqual(await edit(() => {
    a.pick('#re-metric', 'mem_available');
    a.type('#re-th', '10');
    a.type('#re-cl', '15');
  }), [{ params: { metric: 'mem_available', operator: 'below', threshold: 10, clear_threshold: 15 } }]);
});

test('FR_ALERT_03 U6a_5 the editor refuses what the hub would refuse, before sending it', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch] });
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-save'), 'the editor');
  const refused = (fill, message, box = '#re-err') => {
    fill();
    assert.equal(a.$('#re-save').disabled, true, String(message));
    assert.match(a.text(box), message);
  };
  refused(() => a.type('#re-th', '100'), /Above must be 1–99/);
  refused(() => a.type('#re-th', ''), /Above must be 1–99/);
  a.type('#re-th', '90');
  refused(() => a.type('#re-cl', '95'), /below must be 1–90/);
  a.type('#re-cl', '90');
  assert.equal(a.$('#re-save').disabled, false);
  assert.match(a.text('#re-guards'), /switch on and off/);
  refused(() => a.type('#re-dur', '121'), /For must be 0–120/);
  a.type('#re-dur', '0');
  a.pick('#re-metric', 'mem_available');
  a.type('#re-th', '10');
  refused(() => a.type('#re-cl', '5'), /above must be 10–100/);
  a.type('#re-cl', '15');
  refused(() => a.type('#re-name', '  '), /Give the rule a name/, '#re-nerr');
  a.type('#re-name', 'x');
  refused(() => a.all('#re-ch input')[0].click(), /Pick at least one channel/, '#re-cherr');
  a.$('#re-urg [data-u=log]').click();
  assert.equal(a.$('#re-save').disabled, false);
  assert.equal(a.$('#re-channels').hidden, true);
  a.$('#re-urg [data-u=wake]').click();
  assert.match(a.text('#re-guards'), /single spike wakes you.*No runbook yet/s);
  assert.equal(writes(a.hub).length, 0);
});

test('FR_ALERT_15 L10_8 what is over the line names the disk, and every disk that is over it', async (t) => {
  const latest = { sampled_at: new Date().toISOString(), disks: [{ mount: '/', used_pct: 20 }, { mount: '/data', used_pct: 95.2 }, { mount: '/var', used_pct: 99.95 }] };
  const a = await open(t, { rules: [disk()], hosts: [host('web-1', { latest })], values: { disk: [['web-1', 99.95], ['db-1', 93.2]] } });
  await until(() => /right now on/.test(a.text('#aguard')), 'the guard');
  assert.equal(a.text('#aguard'), 'Over the line right now on web-1 /data (96%), web-1 /var (100%), db-1 (94%).');
});

test('FR_ALERT_15 U6a_6 fires right now is the list of POST preview, and typing does not ask again', async (t) => {
  const a = await open(t, { rules: [disk()], values: { disk: [['db-1', 90.04], ['web-1', 97.4], ['mail', 50]] } });
  await until(() => /right now on/.test(a.text('#aguard')), 'the guard');
  assert.equal(a.text('#aguard'), 'Over the line right now on db-1 (90.04%), web-1 (98%).');
  const asked = () => calls(a.hub, 'POST /api/v1/alert-rules/preview');
  assert.deepEqual(asked().at(-1).body, { kind: 'metric_threshold', scope: { type: 'all' }, params: { metric: 'disk', operator: 'above', threshold: 1 } });
  const before = asked().length;
  for (const [value, expected] of [['95', 'Over the line right now on web-1 (98%).'], ['98', 'Nothing in scope is over the line right now.'], ['40', 'Over the line right now on db-1 (91%), web-1 (98%), mail (50%).'], ['90.04', 'Over the line right now on web-1 (98%).']]) {
    a.type('#asent input[data-chip=threshold]', value);
    assert.equal(a.text('#aguard'), expected, value);
  }
  for (let i = 1; i < 60; i++) a.type('#asent input[data-chip=threshold]', String(i));
  assert.equal(asked().length, before);
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-save'), 'the editor');
  for (let i = 1; i < 60; i++) a.type('#re-th', String(i));
  await pause(20);
  assert.equal(asked().length, before);
  a.type('#re-th', '96');
  assert.match(a.text('#re-guards'), /Over the line right now on web-1 \(98%\)\./);
});

test('FR_ALERT_15 U6a_6 memory counts under the line, and only metric rules are previewed', async (t) => {
  const ram = rule('ram', { name: 'RAM', params: { metric: 'mem_available', operator: 'below', threshold: 10, clear_threshold: 15 } });
  const a = await open(t, { rules: [ram, seeded()], values: { mem_available: [['db-1', 9.97], ['web-1', 40]] } });
  await a.app.go('#/alerts/rul_ram');
  await until(() => /right now on/.test(a.text('#aguard')), 'the guard');
  assert.equal(a.text('#aguard'), 'Over the line right now on db-1 (9.97%).');
  const before = calls(a.hub, 'POST /api/v1/alert-rules/preview').length;
  await a.app.go('#/alerts/rul_offline');
  await until(() => a.text('.udet h2') === 'Host offline', 'the event rule');
  assert.equal(a.$('#aguard'), null);
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-save'), 'the editor');
  assert.equal(a.$('#re-th'), null);
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules/preview').length, before);
});

test('FR_ALERT_03 U6a_5 a value typed into the sentence is saved alone, and a refusal stays in view', async (t) => {
  const a = await open(t, { rules: [disk({ params: { metric: 'disk', operator: 'above', threshold: 90, clear_threshold: 80 } }), rule('tls', { name: 'TLS', kind: 'cert_expiry', params: { days_below: 14 } }), rule('boot', { name: 'Reboot', kind: 'host_rebooted', params: { uptime_below_seconds: 180 } })] });
  await a.app.go('#/alerts/rul_disk');
  await until(() => a.$('#chip-threshold'), 'the sentence');
  const commit = (key, value) => {
    a.type(`#chip-${key}`, value);
    a.type(`#chip-${key}`, value, 'change');
  };
  const patches = (id) => calls(a.hub, `PATCH /api/v1/alert-rules/rul_${id}`).map((c) => c.body);
  a.type('#chip-threshold', '85');
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await pause(400);
  assert.equal(a.$('#chip-threshold').value, '85');
  assert.equal(patches('disk').length, 0);
  commit('threshold', '85');
  await until(() => patches('disk').length === 1, 'saved');
  assert.deepEqual(patches('disk')[0], { params: { threshold: 85 } });
  commit('for', '1.5');
  await until(() => patches('disk').length === 2, 'saved');
  assert.deepEqual(patches('disk')[1], { for_seconds: 90 });
  await until(() => a.$('#chip-for').value === '1.5', 'kept');
  commit('threshold', '250');
  assert.match(a.text('#aerr'), /from 1 to 100/);
  assert.equal(patches('disk').length, 2);
  a.hub.routes['PATCH /api/v1/alert-rules/rul_disk'] = () => problem(422, 'invalid_params', { errors: [{ field: 'params.clear_threshold', code: 'out_of_range', message: 'Must be on the safe side of threshold or equal to it.' }] });
  commit('threshold', '50');
  await until(() => a.text('#aerr').includes('clear level'), 'the refusal');
  assert.equal(a.$('#chip-threshold').value, '50');
  await a.app.go('#/alerts/rul_tls');
  await until(() => a.$('#chip-days_below'), 'tls');
  assert.equal(a.$('#aerr').hidden, true);
  commit('days_below', '30');
  await until(() => patches('tls').length === 1, 'saved');
  assert.deepEqual(patches('tls')[0], { params: { days_below: 30 } });
  await a.app.go('#/alerts/rul_boot');
  await until(() => a.$('#chip-uptime_below_minutes'), 'reboot');
  commit('uptime_below_minutes', '5');
  await until(() => patches('boot').length === 1, 'saved');
  assert.deepEqual(patches('boot')[0], { params: { uptime_below_seconds: 300 } });
});

test('FR_ALERT_01 U6a_7 every state is told in words, not only in colour', async (t) => {
  const ch = phone();
  const refs = [ref(ch)];
  const states = [
    ['firing', { channels: refs, status: status({ state: 'firing', firing: [{ subject_type: 'host', subject_name: 'db-1', since: at(-420_000), value: 90.04 }, { subject_type: 'host', subject_name: 'web-1', since: at(-60_000), value: 97 }], last_fired_at: at(-420_000), fired_slots_7d: [27] }) }, 'Firing · db-1 +1 · 7 min', /Firingdb-1 \(90\.04%\), web-1 \(97%\) · started 7 min ago/],
    ['pending', { channels: refs, status: status({ state: 'pending', pending: [{ subject_name: 'db-1', alerts_at: at(60_000) }] }) }, 'Pending', /Pendingdb-1 is over the line\. Alerts at \d\d:\d\d if it stays there\./],
    ['broken', { channels: refs, enabled: false, params: {}, status: status({ state: 'off', health: 'broken', health_message: 'invalid stored parameters' }) }, 'Broken', /Broken.*cannot be read/],
    ['gone', { channels: refs, enabled: false, scope: { type: 'host', id: 'hst_gone' }, status: status({ state: 'off', health: 'broken', health_message: 'scope host deleted' }) }, 'Broken', /Its host was deleted.*new scope/],
    ['nodata', { channels: refs, status: status({ health: 'no_data' }) }, 'No data', /No data.*reports what this rule watches/],
    ['quiet', { channels: refs, status: status({ last_fired_at: at(-7_200_000), fired_slots_7d: [27] }) }, '2 h ago', /Quietlast fired 2 h ago/],
    ['never', { channels: [] }, 'Never', /Quietnever fired/],
  ];
  const a = await open(t, { channels: [ch], rules: states.map(([id, more]) => rule(id, more)) });
  for (const [id, , last, kick] of states) {
    await a.app.go(`#/alerts/rul_${id}`);
    await until(() => a.text('.udet h2') === id, id);
    assert.equal(a.text(`.arow[data-arg=rul_${id}] .a-last`), last, id);
    assert.match(a.text('#akick'), kick, id);
  }
  const label = (id) => a.$(`.arow[data-arg=rul_${id}] .a-name .si`)?.getAttribute('aria-label') ?? '';
  assert.deepEqual(['pending', 'broken', 'nodata'].map(label), ['Pending', 'Warning', 'No data']);
  assert.match(a.text('#astat'), /1 firing.*1 rule with no working channel.*2 rules broken/s);
  assert.match(a.text('.arow[data-arg=rul_never] .a-sent'), /^No channel · /);
});

test('FR_ALERT_01 U6a_7 only a metric rule reads its firing values as percent', async (t) => {
  const firing = (value) => status({ state: 'firing', firing: [{ subject_type: 'host', subject_name: 'db-1', since: at(-60_000), value }] });
  const a = await open(t, { rules: [rule('tls', { kind: 'cert_expiry', params: { days_below: 14 }, status: firing(9) })] });
  assert.match(a.text('#akick'), /Firingdb-1 · started 1 min ago/);
});

test('FR_ALERT_11 U6a_5 a level with channels but no default says how to give it one', async (t) => {
  const a = await open(t, { channels: [channel('spare')], rules: [disk({ urgency: 'log' })] });
  await a.press('[data-act=aurg][data-arg=wake]');
  await until(() => a.text('#toasts').includes('Default for'), 'the toast');
  assert.equal(a.$('#toasts .t-act'), null);
});

test('FR_ALERT_11 U6a_5 raising a logged rule binds the default channels of its new level', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch, channel('spare')], rules: [disk({ urgency: 'log' })] });
  await a.press('[data-act=aurg][data-arg=wake]');
  await until(() => a.text('#adest').includes('Phone'), 'bound');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk')[0].body, { urgency: 'wake', remind_every_seconds: 1800, channel_ids: ['chn_phone'] });
  await a.press('[data-act=aurg][data-arg=today]');
  await until(() => a.$('[data-act=aurg][data-arg=today]').getAttribute('aria-pressed') === 'true', 'today');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk')[1].body, { urgency: 'today', remind_every_seconds: 14400 });
});

test('FR_ALERT_01 U6a_7 the sentence follows the operator and the clear level', async (t) => {
  const a = await open(t, { rules: [rule('ram', { params: { metric: 'mem_available', operator: 'below', threshold: 10, clear_threshold: null } }), disk()] });
  await a.app.go('#/alerts/rul_ram');
  await until(() => a.text('.udet h2') === 'ram', 'the rule');
  assert.match(a.text('#asent'), /When available memory is under.*Clears as soon as it is back\./s);
  assert.equal(a.$('#chip-clear_threshold'), null);
  await a.app.go('#/alerts/rul_disk');
  await until(() => a.text('.udet h2') === 'Disk almost full', 'the rule');
  assert.match(a.text('#asent'), /When disk used is above.*Clears below/s);
  assert.equal(a.$('#chip-clear_threshold').value, '80');
});

test('FR_HUB_07 U6a_5 a rule that stops or starts reaching anyone changes the banner without a reload', async (t) => {
  const a = await open(t, { rules: [seeded()] });
  let warnings = [];
  a.hub.routes['GET /api/v1/hub/status'] = () => new Response(JSON.stringify({ now: at(), version: a.hub.version, onboarding: a.hub.onboarding, warnings }));
  warnings = ['wake_channels_failing'];
  a.hub.push('rule.state_changed', { rule_id: 'rul_offline', state: 'ok' });
  await until(() => a.text('#sysbar').includes('has no working channel'), 'the banner');
  warnings = [];
  a.hub.push('rule.state_changed', { rule_id: 'rul_offline', state: 'off' });
  await until(() => !a.text('#sysbar').includes('has no working channel'), 'the banner gone');
});

test('FR_HUB_07 U6a_5 a renamed host is renamed in the rules about it, and the selected rule keeps its own history', async (t) => {
  const scoped = rule('one', { scope: { type: 'host', id: 'hst_web-1' } });
  const a = await open(t, { rules: [disk(), scoped] });
  a.hub.episodes = { rul_one: [{ subject_type: 'host', subject_name: 'web-1', started_at: at(-60_000), ended_at: at() }] };
  await a.app.go('#/alerts/rul_one');
  await until(() => a.text('#abt').includes('Fired 1 time'), 'its history');
  a.hub.hosts[0].name = 'renamed';
  a.hub.rules[1].name = 'fetched again';
  a.hub.push('host.updated', { host_id: 'hst_web-1', status: 'ok', presence_state: 'online', edited: true });
  await until(() => a.text('.arow[data-arg=rul_one] .a-scope') === 'renamed' && a.text('.udet h2') === 'fetched again', 'the new name');
});

test('FR_AUTH_02 U6a_8 a lost session forgets the channels it had read', async (t) => {
  const a = await open(t, { channels: [phone()], rules: [disk()] });
  assert.equal(a.app.run('CHANNELS.length + RULES.length'), 2);
  a.hub.signedIn = false;
  a.hub.push('bye', {});
  await until(() => a.app.run('CHANNELS.length + RULES.length') === 0, 'forgotten');
});

test('FR_ALERT_15 U6a_6 a scope without hosts says so, and a value left as it was is not sent', async (t) => {
  const a = await open(t, { rules: [disk()] });
  a.hub.routes['POST /api/v1/alert-rules/preview'] = () => new Response(JSON.stringify({ firing_now: [], no_hosts_in_scope: true }));
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-save'), 'the editor');
  a.pick('#re-metric', 'cpu');
  await until(() => a.text('#re-guards').includes('No host in this scope yet.'), 'the guard');
  a.$('#re-cancel').click();
  a.type('#chip-threshold', '90');
  a.type('#chip-threshold', '90', 'change');
  await pause(30);
  assert.equal(writes(a.hub).length, 0);
});

test('FR_ALERT_11 U6a_5 the editor offers the default channels of the level picked, and a logged rule names none', async (t) => {
  const siren = channel('siren', { default_urgencies: ['wake'] });
  const day = channel('day', { default_urgencies: ['today'] });
  const a = await open(t, { channels: [siren, day] });
  const picked = () => a.all('#re-ch input').filter((i) => i.checked).map((i) => i.value);
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-save'), 'the editor');
  assert.deepEqual(picked(), ['chn_day']);
  a.$('#re-urg [data-u=wake]').click();
  assert.deepEqual(picked(), ['chn_siren']);
  a.$('#re-urg [data-u=log]').click();
  a.$('#re-save').click();
  await until(() => calls(a.hub, 'POST /api/v1/alert-rules').length === 1, 'created');
  assert.equal('channel_ids' in calls(a.hub, 'POST /api/v1/alert-rules')[0].body, false);
});

test('FR_ALERT_07 an alert held back by a host that is down is listed under its rule', async (t) => {
  const a = await open(t, { rules: [seeded({ status: status({ suppressed: [{ rule_id: 'rul_cpu', rule_name: 'CPU busy', host: { id: 'hst_db-1', name: 'db-1' }, check: null, reason: 'host_offline' }, { rule_id: 'rul_chk', rule_name: 'Check failing', host: { id: 'hst_db-1', name: 'db-1' }, check: { id: 'chk_1', name: 'shop' }, reason: 'host_offline' }] }) })] });
  assert.match(a.text('.asupp'), /2 alerts held back/);
  assert.equal(a.$('.asupp-list').hidden, true);
  a.$('.asupp .btn').click();
  assert.equal(a.$('.asupp-list').hidden, false);
  assert.equal(a.text('.asupp-list'), 'db-1 CPU busy · db-1 Check failing (shop)');
});

test('FR_ALERT_07 Show opens the held back alerts of its own rule when two rules have some', async (t) => {
  const held = status({ suppressed: [{ rule_id: 'rul_cpu', rule_name: 'CPU busy', host: { id: 'hst_db-1', name: 'db-1' }, check: null, reason: 'host_offline' }] });
  const a = await open(t, { rules: [seeded({ status: held }), seeded({ id: 'rul_second', name: 'Second', status: held })] });
  a.all('.asupp .btn')[1].click();
  assert.deepEqual(a.all('.asupp-list').map((list) => list.hidden), [true, false]);
  assert.deepEqual(a.all('.asupp .btn').map((button) => button.textContent), ['Show', 'Hide']);
});

test('FR_ALERT_01 U6a_7 a rule another admin deletes while it is edited closes the editor with a reason', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch], rules: [disk({ channels: [ref(ch)] }), seeded({ channels: [ref(ch)] })] });
  await a.app.go('#/alerts/rul_disk');
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-save'), 'the editor');
  a.hub.rules = a.hub.rules.filter((r) => r.id !== 'rul_disk');
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'off' });
  await until(() => !a.$('.arow[data-arg=rul_disk]'), 'the row gone');
  a.type('#re-name', 'late');
  a.$('#re-save').click();
  await until(() => a.text('#toasts').includes('deleted meanwhile'), 'the reason');
  await until(() => !a.$('#re-save'), 'closed');
});

test('FR_HUB_07 U6a_5 a change seen from another tab redraws the list, the status line and the banner', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch], rules: [disk({ channels: [ref(ch)] })] });
  const before = calls(a.hub, 'GET /api/v1/hub/status').length;
  a.hub.rules[0].status.state = 'firing';
  a.hub.rules[0].status.firing = [{ subject_type: 'host', subject_name: 'db-1', since: at() }];
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'firing' });
  await until(() => a.text('#astat').includes('1 firing'), 'the status line');
  await until(() => calls(a.hub, 'GET /api/v1/hub/status').length > before, 'the hub status');
  await a.channelsTab();
  a.hub.channels[0].name = 'Renamed';
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.a-chan b') === 'Renamed', 'the channel');
});

test('FR_UI_02 FR_NOTIF_02 U6a_8 a viewer reads rules and channel names, with nothing to change and no channel contents', async (t) => {
  const ch = phone();
  const a = await open(t, { role: 'viewer', channels: [ch], rules: [disk({ channels: [ref(ch)] })] });
  await until(() => a.$('#abt'), 'the detail');
  const none = '[data-act=newrule],[data-act=aedit],[data-act=adup],[data-act=atoggle],[data-act=aurg],[data-act=apreset],[data-act=newchan],[data-act=chedit],[data-act=atest]';
  assert.equal(a.$(none), null);
  assert.equal(a.$('#chip-threshold').readOnly, true);
  assert.match(a.text('.udet'), /Tell me today.*Phone/s);
  await a.channelsTab();
  assert.equal(a.$(none), null);
  assert.match(a.text('.a-chan'), /Phone.*ntfy/);
  assert.doesNotMatch(a.app.document.body.innerHTML, /WXYZ|https:\/\/ntfy\.sh/);
});

test('FR_UI_01 Q_4 no button of the alerts page reaches a demo hook that a release leaves empty', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch], rules: [disk({ channels: [ref(ch)] })] });
  a.app.run("saveAlerts = () => { throw new Error('a demo write'); }; sendTest = saveAlerts");
  for (const selector of ['.arow .a-sw', '[data-act=aurg][data-arg=wake]', '[data-act=apreset]']) {
    await a.press(selector);
    await pause(30);
  }
  await a.channelsTab();
  await a.press('[data-act=atest]');
  await until(() => calls(a.hub, 'POST /api/v1/channels/chn_phone/test').length === 1, 'sent');
  assert.equal(writes(a.hub).length, 4);
});

test('FR_UI_03 U6a_7 without a connection nothing can be changed and the reason is on screen', async (t) => {
  const ch = phone();
  const a = await open(t, { channels: [ch], rules: [disk({ channels: [ref(ch)] })] });
  await until(() => a.$('#abt'), 'the detail');
  a.app.run("LIVE.state = 'offline'; render()");
  for (const selector of ['.arow .a-sw', '[data-act=aurg]', '[data-act=aedit]', '[data-act=newrule]']) assert.equal(a.$(selector).getAttribute('aria-disabled'), 'true', selector);
  assert.equal(a.$('#chip-threshold').readOnly, true);
  a.$('.arow .a-sw').click();
  assert.equal(writes(a.hub).length, 0);
});

test('FR_UI_10 FR_UI_14 AC_SEC_05 rule and channel strings from the hub are shown as text', async (t) => {
  const ch = phone({ name: `${EVIL}c`, summary: EVIL, secret_hints: { topic: EVIL }, config: { base_url: EVIL }, last_test_at: at(), last_test_ok: false, last_error: EVIL });
  const a = await open(t, { channels: [ch], values: { disk: [[EVIL, 99]] }, rules: [disk({ name: `${EVIL}r`, runbook: `${EVIL} \`${EVIL}\``, channels: [ref(ch)], status: status({ state: 'firing', firing: [{ subject_type: 'host', subject_name: EVIL, since: at() }] }) })] });
  a.hub.episodes = { rul_disk: [{ subject_type: 'host', subject_name: EVIL, started_at: at(-1000), ended_at: null }] };
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'firing' });
  await until(() => a.text('#abt').includes('still firing'), 'the history');
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-save'), 'the editor');
  assert.equal(a.$('img'), null);
  a.$('#re-cancel').click();
  await a.channelsTab();
  await a.press('[data-act=chedit]');
  await until(() => a.$('#ch-save'), 'the form');
  a.$('#ch-delete').click();
  assert.equal(a.$('img'), null);
});

test('FR_UI_13 a long list keeps its place when the stream redraws it', async (t) => {
  const a = await open(t, { rules: Array.from({ length: 30 }, (_, i) => rule(`r${i}`)) });
  a.$('.ulist').scrollTop = 300;
  a.hub.rules[0].name = 'changed';
  a.hub.push('rule.state_changed', { rule_id: 'rul_r0', state: 'ok' });
  await until(() => a.text('.ulist').includes('changed'), 'redrawn');
  assert.equal(a.$('.ulist').scrollTop, 300);
});

test('FR_UI_04 a hub that fails to list the rules says so and tries again', async (t) => {
  const hub = fakeHub();
  hub.routes['GET /api/v1/alert-rules'] = () => problem(500, 'internal');
  const app = await release(t, hub);
  app.window.Date = Date;
  await until(() => app.document.querySelector('tr.row'), 'the overview');
  await app.go('#/alerts');
  await until(() => app.view().includes('request req_TEST'), 'the failure');
  delete hub.routes['GET /api/v1/alert-rules'];
  app.run('STORE.retry()');
  await until(() => app.document.querySelector('.apage'), 'the page');
});

test('FR_SETUP_06 FR_METRIC_06 the first step and Create alert on a host open the forms from where they are', async (t) => {
  const hub = fakeHub();
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (s) => app.document.querySelector(s);
  await until(() => $('[data-act=newchan]'), 'the step');
  $('[data-act=newchan]').click();
  await until(() => $('#ch-save'), 'the channel form');
  app.run('closeModal({instant: true})');
  await app.go('#/overview/hst_web-1');
  await until(() => $('[data-act=chartalert]'), 'the chart');
  $('[data-act=chartalert]').click();
  await until(() => $('#re-save'), 'the editor');
  assert.equal($('#re-name').value, 'High CPU on web-1');
  assert.equal($('#re-scope').dataset.value, 'host:hst_web-1');
  assert.equal($('#re-metric').dataset.value, 'cpu');
  assert.equal($('#re-th').value, '85');
});

const asked = async (a, act) => {
  await pause(500);
  a.hub.calls.length = 0;
  await act();
  await pause(600);
  return a.hub.calls.map((c) => c.key.replace(/^GET \/api\/v1\//, '')).sort();
};

test('FR_HUB_07 NFR_01 U6a_5 an event reads only what it can have changed', async (t) => {
  const p = phone();
  const a = await open(t, { rules: [disk({ channels: [ref(p)] }), seeded({ channels: [ref(p)] })], channels: [p] });
  const history = 'alert-rules/rul_offline/history';
  assert.deepEqual(await asked(a, () => a.app.go('#/alerts/rul_offline')), [history]);
  assert.deepEqual(await asked(a, () => a.hub.push('rule.state_changed', { rule_id: 'rul_offline', state: 'ok' })), ['alert-rules', history, 'hub/status', 'maintenance-windows', 'silences']);
  assert.deepEqual(await asked(a, () => a.hub.push('hub.status_changed', {})), ['alert-rules', history, 'channels', 'hub/settings', 'hub/status', 'me']);
  assert.deepEqual(await asked(a, () => a.hub.push('host.updated', { host_id: 'hst_web-1', status: 'crit', presence_state: 'offline' })), ['events']);
  assert.deepEqual(await asked(a, () => { for (let i = 0; i < 30; i++) a.hub.push('incident.changed', { incident_id: `inc_${i}` }); }), ['alert-rules', history, 'events', 'hosts', 'hub/status', 'incidents/summary']);
});

test('FR_HUB_07 U6a_5 what a failed read left out is read again', async (t) => {
  const a = await open(t, { rules: [disk()] });
  await pause(500);
  a.hub.rules[0].name = 'renamed elsewhere';
  a.hub.routes['GET /api/v1/alert-rules'] = () => problem(429, 'rate_limited');
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await until(() => a.text('#astat').includes('Not up to date'), 'the notice');
  delete a.hub.routes['GET /api/v1/alert-rules'];
  await until(() => a.text('.arow').includes('renamed elsewhere') && !a.text('#astat').includes('Not up to date'), 'the retry');
});

test('FR_HUB_07 U6a_5 a change that arrives while the screen is being read is read too', async (t) => {
  const a = await open(t, { rules: [disk()] });
  await pause(500);
  let answer;
  const first = JSON.stringify({ items: [{ ...a.hub.rules[0], name: 'first' }], next_cursor: null });
  a.hub.routes['GET /api/v1/alert-rules'] = () => new Promise((resolve) => { answer = () => resolve(new Response(first)); });
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await until(() => answer, 'the read');
  delete a.hub.routes['GET /api/v1/alert-rules'];
  a.hub.rules[0].name = 'second';
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await pause(20);
  answer();
  await until(() => a.text('.arow').includes('second'), 'the second change');
});

test('FR_NOTIF_02 U6a_5 a channel counts the rules the list shows, after another tab changes them', async (t) => {
  const p = phone();
  const a = await open(t, { channels: [{ ...p, rule_count: 9 }], rules: [disk({ channels: [ref(p)] }), seeded()] });
  await a.channelsTab();
  assert.match(a.text('.a-chan'), /· 1 rule$|· 1 rule(?!s)/);
  a.hub.rules[1].channels = [ref(p)];
  a.hub.push('rule.state_changed', { rule_id: 'rul_offline', state: 'ok' });
  await until(() => a.text('.a-chan').includes('2 rules'), 'the count');
});

test('FR_NOTIF_03 U6a_3 the answer of a test is shown at once, never the result before it', async (t) => {
  const a = await open(t, { channels: [phone({ last_test_at: at(-3_600_000), last_test_ok: true })] });
  await a.channelsTab();
  await pause(500);
  a.hub.routes['GET /api/v1/channels'] = () => new Promise(() => {});
  a.hub.testResult = { ok: false, latency_ms: 5, http_status: 500, error: 'http_5xx (500)' };
  const seen = [];
  new a.app.window.MutationObserver(() => seen.push(a.text('.a-res'))).observe(a.$('#view'), { childList: true, subtree: true });
  a.$('[data-act=atest]').click();
  await until(() => a.text('.a-res').includes('Failed'), 'the failure');
  assert.deepEqual(seen.filter((text) => text.includes('Delivered')), []);
});

test('FR_ALERT_16 U6a_5 two presses of a switch are both sent, in order, however slow the hub', async (t) => {
  const a = await open(t, { rules: [disk()] });
  const sent = [];
  let answer;
  a.hub.routes['PATCH /api/v1/alert-rules/rul_disk'] = (init) => {
    const { enabled } = JSON.parse(init.body);
    sent.push(enabled);
    return new Promise((resolve) => {
      answer = () => {
        Object.assign(a.hub.rules[0], { enabled, status: status({ state: enabled ? 'ok' : 'off' }) });
        resolve(new Response(JSON.stringify(a.hub.rules[0])));
      };
    });
  };
  const checked = () => a.$('.arow .a-sw').getAttribute('aria-checked');
  a.$('.arow .a-sw').click();
  await until(() => sent.length === 1, 'the first');
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await pause(500);
  assert.equal(checked(), 'false');
  a.$('.arow .a-sw').click();
  assert.equal(checked(), 'true');
  answer();
  await until(() => sent.length === 2, 'the second');
  assert.equal(checked(), 'true');
  answer();
  await pause(500);
  assert.deepEqual(sent, [false, true]);
  assert.equal(checked(), 'true');
  assert.equal(a.text('.arow .a-last'), 'Never');
});

test('FR_ALERT_16 U6a_5 a switch the hub refuses goes back, and says why', async (t) => {
  const a = await open(t, { rules: [disk()] });
  a.hub.routes['PATCH /api/v1/alert-rules/rul_disk'] = () => problem(429, 'rate_limited');
  a.$('.arow .a-sw').click();
  await until(() => a.text('#toasts').includes('Too many requests'), 'the reason');
  await until(() => a.$('.arow .a-sw').getAttribute('aria-checked') === 'true', 'back');
});

test('FR_ALERT_03 U6a_5 a typed value gives way to what the hub holds, however it rounds or changes', async (t) => {
  const d = disk();
  const a = await open(t, { rules: [d] });
  const commit = (key, value) => {
    a.type(`#chip-${key}`, value);
    a.type(`#chip-${key}`, value, 'change');
  };
  a.hub.routes['PATCH /api/v1/alert-rules/rul_disk'] = () => {
    const answer = new Response(JSON.stringify({ ...d, params: { ...d.params, threshold: 85 } }));
    d.params = { ...d.params, threshold: 70 };
    return answer;
  };
  commit('threshold', '85');
  await until(() => a.$('#chip-threshold').value === '70', 'the later value');
  delete a.hub.routes['PATCH /api/v1/alert-rules/rul_disk'];
  commit('for', '2.255');
  await until(() => a.$('#chip-for').value === '2.25', 'what was stored');
});

test('FR_ALERT_11 FR_NOTIF_09 U6a_7 a channel that is off or unreadable reaches nobody, and nothing says it does', async (t) => {
  const off = phone({ enabled: false });
  const lost = channel('lost', { name: 'Lost', needs_reentry: true, config: undefined });
  const a = await open(t, { rules: [seeded({ channels: [ref(off)] }), disk({ channels: [ref(lost)] })], channels: [off, lost] });
  assert.deepEqual(a.all('.agrp span').map((e) => e.textContent), ['No working channel', 'No working channel']);
  assert.match(a.text('#astat'), /2 rules with no working channel/);
  assert.match(a.text('.arow[data-arg=rul_offline] .a-sent'), /^No working channel · /);
  await a.app.go('#/alerts/rul_offline');
  await until(() => a.text('#adest').includes('No working channel: nobody is told'), 'the detail');
  assert.doesNotMatch(a.text('#adest'), /Pushes the moment/);
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-ch'), 'the editor');
  assert.match(a.text('#re-ch'), /Phone \(switched off\)/);
});

test('FR_ALERT_03 U6a_5 ticking a channel keeps what another admin added, in a rule and in a default', async (t) => {
  const p = phone({ default_urgencies: [] }), slack = channel('slack', { name: 'Slack' }), mail = channel('mail', { name: 'Mail' });
  const d = disk({ channels: [ref(p)] });
  const a = await open(t, { rules: [d], channels: [p, slack, mail] });
  await a.press('[data-act=aedit]');
  await until(() => a.$('#re-ch'), 'the editor');
  d.channels = [ref(p), ref(slack)];
  a.hub.push('rule.state_changed', { rule_id: d.id, state: 'ok' });
  await until(() => a.text('.a-dest').includes('Slack'), 'the other change');
  a.$('#re-ch input[value=chn_mail]').click();
  a.$('#re-save').click();
  await until(() => writes(a.hub).length === 1, 'saved');
  assert.deepEqual(writes(a.hub)[0].body, { channel_ids: ['chn_phone', 'chn_slack', 'chn_mail'] });
  await until(() => !a.$('#re-save'), 'closed');
  await a.channelsTab();
  await a.press('[data-act=chedit][data-arg=chn_mail]');
  await until(() => a.$('#ch-def'), 'the form');
  a.hub.channels[2].default_urgencies = ['wake'];
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.a-chan[data-ch=chn_mail]').includes('Default for Wake me up'), 'the other default');
  a.$('#ch-def input[value=today]').click();
  a.$('#ch-save').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/channels/chn_mail').length === 1, 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_mail')[0].body, { default_urgencies: ['wake', 'today'] });
});

test('FR_NOTIF_02 U6a_2 no channel field takes a saved password from a password manager', async (t) => {
  const a = await open(t);
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-type'), 'the form');
  for (const kind of ['ntfy', 'telegram', 'json']) {
    a.pick('#ch-type', kind);
    for (const input of a.all('#ch-fields .m-secret')) assert.deepEqual([input.type, input.getAttribute('autocomplete')], ['text', 'off'], input.id);
    assert.equal(a.all('#ch-fields input[type=password]').length, 0, kind);
  }
  assert.ok(a.$('#ch-header_value.m-secret'));
});

test('FR_ALERT_11 U6a_1 Add channel from a half written rule comes back to the rule as it was', async (t) => {
  const a = await open(t, { rules: [disk()] });
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-newchan'), 'the editor');
  a.type('#re-name', 'Half written');
  a.type('#re-todo', 'First step');
  a.pick('#re-metric', 'cpu');
  a.type('#re-th', '70');
  a.$('#re-urg [data-u=wake]').click();
  a.$('#re-newchan').click();
  await until(() => a.$('#ch-cancel'), 'the channel form');
  a.$('#ch-cancel').click();
  await until(() => a.$('#re-newchan'), 'the rule after Cancel');
  assert.equal(a.$('#re-name').value, 'Half written');
  a.$('#re-newchan').click();
  await until(() => a.$('#ch-save'), 'the channel form');
  a.$('#modal-scrim #m-x').click();
  await until(() => a.$('#re-newchan'), 'the rule after closing the channel form');
  a.$('#re-newchan').click();
  await a.press('#ch-save');
  await a.press('#ch-done');
  await until(() => a.$('#re-save'), 'the rule again');
  assert.deepEqual([a.$('#re-name').value, a.$('#re-todo').value, a.$('#re-metric').dataset.value, a.$('#re-th').value], ['Half written', 'First step', 'cpu', '70']);
  assert.equal(a.$('#re-urg [data-u=wake]').getAttribute('aria-pressed'), 'true');
  assert.deepEqual(a.all('#re-ch input').map((i) => i.checked), [true]);
});

test('FR_UI_03 U6a_7 a hub that changes version waits for the open form before reloading', async (t) => {
  const reloads = [];
  t.mock.method(console, 'error', (error) => reloads.push(String(error?.message ?? error)));
  const a = await open(t, { rules: [disk()] });
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-save'), 'the editor');
  a.type('#re-name', 'kept');
  a.hub.version = '1.0.1';
  a.hub.push('incident.changed', { incident_id: 'inc_1' });
  await pause(700);
  assert.deepEqual(reloads, []);
  assert.equal(a.$('#re-name').value, 'kept');
  a.$('#re-cancel').click();
  await until(() => reloads.some((text) => /navigation/.test(text)), 'the reload');
});

test('FR_ALERT_03 U6a_5 Create rule is sent once however long the hub takes', async (t) => {
  const a = await open(t, { rules: [disk()], channels: [phone()] });
  await a.press('[data-act=newrule]');
  await until(() => a.$('#re-save'), 'the editor');
  a.hub.routes['POST /api/v1/alert-rules'] = () => new Promise(() => {});
  a.$('#re-save').click();
  a.type('#re-todo', 'More');
  a.$('#re-save').click();
  await pause(50);
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules').length, 1);
});

test('FR_ALERT_15 FR_ALERT_04 U6a_6 only a rule without a wait says it fires right now, and a rule that is off says would', async (t) => {
  const now = rule('now', { for_seconds: 0 });
  const off = rule('off', { enabled: false, status: status({ state: 'off' }) });
  const a = await open(t, { rules: [disk(), now, off], values: { disk: [['db-1', 97]] } });
  const guard = async (id, expected) => {
    await a.app.go(`#/alerts/rul_${id}`);
    await until(() => a.text('.udet h2') === a.hub.rules.find((r) => r.id === `rul_${id}`).name && /db-1/.test(a.text('#aguard')), id);
    assert.equal(a.text('#aguard'), expected);
  };
  await guard('disk', 'Over the line right now on db-1 (97%).');
  await guard('now', 'Fires right now on db-1 (97%).');
  await guard('off', 'Would be over the line right now on db-1 (97%).');
});

test('FR_ALERT_01 U6a_7 the status line counts broken rules even though the hub switched them off, and not rules that only lack data', async (t) => {
  const broken = rule('gone', { enabled: false, scope: { type: 'host', id: 'hst_gone' }, status: status({ state: 'off', health: 'broken', health_message: 'scope host deleted' }) });
  const quiet = rule('quiet', { status: status({ health: 'no_data' }) });
  const a = await open(t, { rules: [broken, quiet], channels: [phone()] });
  assert.match(a.text('#astat'), /1 rule broken/);
  assert.doesNotMatch(a.text('#astat'), /without data/);
});

test('FR_NOTIF_09 U6a_3 a channel row shows the latest outcome, and says when a delivery predates an edit', async (t) => {
  const day = 86_400_000;
  const failing = channel('failing', { last_test_at: at(-3 * day), last_test_ok: true, last_success_at: at(-3 * day), last_error: 'http_5xx (500)', last_error_at: at(-60_000) });
  const edited = channel('edited', { last_test_at: at(-3 * day), last_test_ok: true, last_success_at: at(-3 * day), updated_at: at(-day) });
  const sending = channel('sending', { last_success_at: at(-60_000), updated_at: at(-day) });
  const a = await open(t, { channels: [failing, edited, sending] });
  await a.channelsTab();
  const row = (id) => a.text(`.a-chan[data-ch=chn_${id}] .a-res`);
  assert.match(row('failing'), /^Failed1 min ago.*had an error/);
  assert.match(row('edited'), /^Delivered3 d ago, before the last edit/);
  assert.match(row('sending'), /^Delivered1 min ago(?!, before)/);
});

test('FR_ALERT_02 U6a_5 a rule that came with hostwatch can be added again after it was deleted', async (t) => {
  const a = await open(t, { rules: [disk()], channels: [phone()] });
  a.hub.presets.push({ ...a.hub.presets[0], key: 'host_offline', name: 'Host offline', rule: { kind: 'host_offline', urgency: 'wake' } });
  a.hub.presets.push({ ...a.hub.presets[0], key: 'too_hot', name: 'Too hot', available: false, rule: undefined });
  await a.app.go('#/overview');
  await a.app.go('#/alerts');
  await until(() => a.$('[data-act=apreset][data-arg=host_offline]'), 'the suggestion');
  assert.equal(a.$('[data-act=apreset][data-arg=too_hot]'), null);
  assert.match(a.text('.apre'), /Host offline.*Wake me up/);
  await a.press('[data-act=apreset][data-arg=host_offline]');
  await until(() => calls(a.hub, 'POST /api/v1/alert-rules').length === 1, 'added');
  assert.deepEqual(calls(a.hub, 'POST /api/v1/alert-rules')[0].body, { preset_key: 'host_offline', kind: 'host_offline', name: 'Host offline' });
  await until(() => !a.$('[data-act=apreset][data-arg=host_offline]'), 'no longer suggested');
});

test('FR_ALERT_01 U6a_7 an alert that began days ago says how long ago, not only a time of day', async (t) => {
  const since = at(-3 * 86_400_000);
  const a = await open(t, { rules: [disk({ status: status({ state: 'firing', firing: [{ subject_type: 'host', subject_name: 'db-1', since }] }) })] });
  assert.match(a.text('#akick'), /db-1 · started 3 d ago$/);
});

test('FR_ALERT_01 U6a_7 a rule whose scope is gone says so in the editor and saves only a new scope', async (t) => {
  const gone = (id, type, message) => rule(id, { enabled: false, scope: { type, id: `x_${id}` }, status: status({ state: 'off', health: 'broken', health_message: message }) });
  const boot = { ...gone('boot', 'host', 'scope host deleted'), kind: 'host_rebooted', params: { uptime_below_seconds: 180 } };
  const a = await open(t, { rules: [gone('disk', 'group', 'scope group deleted'), boot], channels: [phone()] });
  for (const [id, label] of [['disk', 'A deleted group'], ['boot', 'A deleted host']]) {
    await a.app.go(`#/alerts/rul_${id}`);
    await until(() => a.text('.udet h2') === id, id);
    await a.press('[data-act=aedit]');
    await until(() => a.$('#re-scope'), 'the editor');
    assert.equal(a.text('#re-scope-v'), label);
    assert.equal(a.text('#re-serr'), 'Pick a new scope.');
    assert.equal(a.$('#re-serr').hidden, false);
    assert.equal(a.$('#re-save').disabled, true);
    a.pick('#re-scope', 'all');
    assert.equal(a.$('#re-serr').hidden, true);
    a.$('#re-save').click();
    await until(() => calls(a.hub, `PATCH /api/v1/alert-rules/rul_${id}`).length === 1, 'saved');
    assert.deepEqual(calls(a.hub, `PATCH /api/v1/alert-rules/rul_${id}`)[0].body, { scope: { type: 'all' } });
    await until(() => !a.$('#re-save'), 'closed');
  }
  assert.equal(a.app.document.body.textContent.includes('x_disk'), false);
});

test('FR_ALERT_11 U6a_2 the levels of a default are named in the same order everywhere', async (t) => {
  const a = await open(t, { channels: [phone({ default_urgencies: ['today', 'wake'] })] });
  await a.channelsTab();
  assert.match(a.text('.a-chan'), /Default for Wake me up, Tell me today/);
});

test('FR_ALERT_11 U6a_4 what the delete warning names is what the toast names', async (t) => {
  const ch = phone();
  const made = at(-86_400_000);
  const ram = rule('ram', { name: 'RAM running out', preset_key: 'ram_low', enabled: false, created_at: made, updated_at: made, channels: [ref(ch)], status: status({ state: 'off' }) });
  const a = await open(t, { channels: [ch], rules: [seeded({ channels: [ref(ch)] }), ram] });
  await a.channelsTab();
  await a.press('[data-act=chedit]');
  await a.press('#ch-delete');
  assert.doesNotMatch(a.modal(), /RAM/);
  await a.press('#ch-delete-yes');
  await until(() => a.text('#toasts').includes('No channel now: Host offline'), 'the toast');
  assert.doesNotMatch(a.text('#toasts'), /RAM/);
});

test('FR_ALERT_13 FR_UI_01 U6a_10 the backup rule is in every list and count', async (t) => {
  const backup = rule('backup', { name: 'Backup stale', kind: 'backup_stale', preset_key: 'backup_stale', is_system: true, scope: { type: 'hub', id: null }, params: { max_age_hours: 36 }, status: status({ state: 'firing', firing: [{ subject_type: 'hub', subject_name: 'hub', since: at() }] }) });
  const a = await open(t, { rules: [backup, seeded()] });
  assert.ok(a.$('.arow[data-arg=rul_backup]'));
  assert.deepEqual(a.all('#achips .chip').map((c) => c.textContent), ['All2', 'Firing1', 'Muted0', 'Off0']);
  await a.app.go('#/alerts/rul_backup');
  await until(() => a.text('.udet h2') === 'Backup stale', 'the backup rule');
  assert.match(a.text('.udet'), /No successful backup for 36 h/);
});

test('FR_NOTIF_02 U6a_2 an optional secret can be removed: empty on a new address, or with its own box', async (t) => {
  const own = () => phone({ config: { base_url: 'https://ntfy.example.net' }, secret_hints: { topic: 'WXYZ', access_token: 'oken' } });
  const hook = () => channel('hook', { type: 'webhook', summary: 'Webhook', config: { format: 'json', url_host: 'hooks.example', header_name: 'X-Key' }, secret_hints: { url: 'abcd', header_value: 'TEST' } });
  const lost = channel('lost', { name: 'Lost', needs_reentry: true, config: undefined, secret_hints: { topic: 'WXYZ', access_token: 'oken' } });
  const a = await open(t, { channels: [own(), hook(), lost] });
  await a.channelsTab();
  const edit = async (id, fill) => {
    await a.press(`[data-act=chedit][data-arg=chn_${id}]`);
    await until(() => a.$('#ch-fields'), 'the form');
    fill();
    const before = calls(a.hub, `PATCH /api/v1/channels/chn_${id}`).length;
    a.$('#ch-save').click();
    await until(() => calls(a.hub, `PATCH /api/v1/channels/chn_${id}`).length > before, 'saved');
    if (a.$('#ch-done')) a.$('#ch-done').click();
    await until(() => !a.$('#ch-save'), 'closed');
    return calls(a.hub, `PATCH /api/v1/channels/chn_${id}`).at(-1).body;
  };
  assert.deepEqual(await edit('phone', () => {
    assert.equal(a.$('#ch-access_token').placeholder, 'Unchanged, ends oken');
    a.type('#ch-base_url', 'https://open.example');
    assert.equal(a.$('#ch-access_token').placeholder, 'Empty removes it');
    assert.equal(a.$('#ch-topic').placeholder, 'Type it again');
    a.type('#ch-topic', 'again');
  }), { config: { base_url: 'https://open.example', topic: 'again', access_token: '' } });
  assert.deepEqual(await edit('phone', () => a.$('#ch-drop').click()), { config: { access_token: '', base_url: 'https://ntfy.example.net' } });
  assert.deepEqual(await edit('hook', () => a.$('#ch-drop').click()), { config: { header_name: '', header_value: '', format: 'json' } });
  assert.deepEqual(await edit('hook', () => {
    a.type('#ch-url', 'https://hooks.example/new');
    a.type('#ch-header_name', '');
  }), { config: { url: 'https://hooks.example/new', header_name: '', header_value: '', format: 'json' } });
  assert.deepEqual(await edit('lost', () => {
    assert.deepEqual(['base_url', 'topic', 'access_token'].map((key) => a.$(`#ch-${key}`).placeholder), ['Type it again', 'Type it again', 'Empty removes it']);
    assert.equal(a.$('#ch-drop'), null);
    a.type('#ch-base_url', 'https://ntfy.sh');
    a.type('#ch-topic', 'again');
  }), { config: { base_url: 'https://ntfy.sh', topic: 'again', access_token: '' } });
});

test('FR_NOTIF_02 U6a_1 the only showing of a topic survives Escape and a click outside until it is copied', async (t) => {
  const a = await open(t);
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  a.$('#ch-save').click();
  await until(() => a.$('#ch-topic-shown'), 'the topic');
  const escape = () => a.app.document.body.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  const outside = () => a.$('#modal-scrim').click();
  const shown = () => !!a.$('#modal-scrim:not([hidden]):not([data-leave]) #ch-topic-shown');
  escape();
  outside();
  await pause(300);
  assert.equal(shown(), true);
  a.app.window.navigator.clipboard = undefined;
  a.app.window.document.execCommand = () => true;
  a.$('#ch-copy').click();
  await until(() => a.text('#ch-copy') === 'Copied', 'copied');
  escape();
  await until(() => a.$('#modal-scrim').hidden, 'closed once copied');
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  outside();
  await until(() => a.$('#modal-scrim').hidden, 'a form without a secret closes');
});

test('FR_ALERT_15 U6a_6 what is over the line is asked again every minute while it is on screen', async (t) => {
  const a = await open(t, { rules: [disk()], values: { disk: [['db-1', 97]] } });
  const later = [];
  const real = a.app.window.setTimeout.bind(a.app.window);
  let skew = 0;
  a.app.window.setTimeout = (fn, ms, ...rest) => (ms === 60001 ? later.push(fn) : real(fn, ms, ...rest));
  a.app.window.Date = class extends Date { static now() { return Date.now() + skew; } };
  skew = 61_000;
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await until(() => later.length === 1, 'the next ask is set');
  a.hub.values = { disk: [['db-1', 97], ['web-9', 99]] };
  skew = 122_000;
  later.shift()();
  await until(() => a.text('#aguard').includes('web-9'), 'the new host');
  assert.equal(later.length, 1);
});

test('FR_UI_13 U6a_9 a redraw waits while a button is held down, so the click is not lost, on any page', async (t) => {
  const a = await open(t, { rules: [disk(), seeded()] });
  const mouse = (element, type) => element.dispatchEvent(new a.app.window.MouseEvent(type, { bubbles: true, button: 0 }));
  const press = async (selector, event, shown) => {
    const held = a.$(selector);
    mouse(held, 'pointerdown');
    event();
    await pause(500);
    assert.equal(a.$(selector), held, selector);
    mouse(held, 'pointerup');
    mouse(held, 'click');
    await until(shown, `the click on ${selector}`);
  };
  await a.app.go('#/alerts/rul_offline');
  await until(() => a.text('.udet h2') === 'Host offline', 'the rule');
  await press('.arow[data-arg=rul_disk] .a-name', () => { a.hub.rules[1].name = 'Host gone'; a.hub.push('rule.state_changed', { rule_id: 'rul_offline', state: 'ok' }); }, () => a.text('.udet h2') === 'Disk almost full' && a.text('.arow[data-arg=rul_offline] .a-nm') === 'Host gone');
  await a.app.go('#/overview');
  await until(() => a.$('tr.row'), 'the overview');
  const down = { host_id: 'hst_web-1', status: 'crit', status_reason: 'No heartbeat', presence_state: 'offline', latest: null };
  await press('tr.row .hn-t', () => a.hub.push('host.updated', down), () => !!a.$('.detail h1'));
});

test('FR_UI_13 U6a_9 a drag that ends without a click still lets the page redraw', async (t) => {
  const a = await open(t, { rules: [disk()] });
  const mouse = (type) => a.$('.ulist').dispatchEvent(new a.app.window.MouseEvent(type, { bubbles: true, button: 0 }));
  mouse('pointerdown');
  a.hub.rules[0].name = 'renamed';
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await pause(400);
  mouse('pointerup');
  await until(() => a.text('.arow .a-nm') === 'renamed', 'redrawn');
});

for (const [name, type, init, limit, moves] of [
  ['Cmd and Space', 'keydown', { key: ' ', metaKey: true }, 60_000],
  ['Ctrl and Space', 'keydown', { key: ' ', ctrlKey: true }, 60_000],
  ['Alt and Space', 'keydown', { key: ' ', altKey: true }, 60_000],
  ['Space whose release never comes', 'keydown', { key: ' ' }, 900],
  ['a mouse button whose release never comes', 'pointerdown', { button: 0 }, 900, { buttons: 0 }],
  ['a drag that goes on', 'pointerdown', { button: 0 }, 900, { buttons: 1 }],
]) {
  test(`FR_UI_13 ARY105 ${name} does not freeze the page`, async (t) => {
    const a = await open(t, { rules: [disk()] });
    const { window } = a.app, real = window.setTimeout;
    window.setTimeout = (fn, ms, ...rest) => real(fn, ms === 5000 ? limit : ms, ...rest);
    const send = (kind, more) => a.$('.ulist').dispatchEvent(new window[kind === 'keydown' ? 'KeyboardEvent' : 'MouseEvent'](kind, { bubbles: true, ...more }));
    send(type, init);
    const moving = moves && setInterval(() => send('pointermove', moves), 50);
    t.after(() => clearInterval(moving));
    a.hub.rules[0].name = 'renamed';
    a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
    const redrawn = () => a.text('.arow .a-nm') === 'renamed';
    if (limit === 900) {
      await pause(500);
      assert.equal(redrawn(), false, 'held at first');
    }
    if (moves?.buttons) {
      await pause(1000);
      assert.equal(redrawn(), false, 'held while the drag goes on');
      clearInterval(moving);
    }
    await until(redrawn, 'redrawn', 2000);
  });
}

test('FR_UI_01 U6a_9 every value in the sentence has its own name for a screen reader', async (t) => {
  const rules = [disk(), rule('boot', { kind: 'host_rebooted', params: { uptime_below_seconds: 180 } }), rule('checks', { kind: 'check_failing', params: { consecutive_failures: 2, recover_passes: 2 } }), rule('fill', { kind: 'disk_forecast', params: { fills_within_hours: 4, only_above_pct: 70 } }), rule('tls', { kind: 'cert_expiry', params: { days_below: 14 } })];
  const a = await open(t, { rules });
  for (const { id, name } of rules) {
    await a.app.go(`#/alerts/${id}`);
    await until(() => a.text('.udet h2') === name && a.$('#asent input'), id);
    const names = a.all('#asent input').map((i) => i.getAttribute('aria-label'));
    assert.equal(new Set(names).size, names.length, `${id}: ${names}`);
    assert.ok(names.every((n) => n.length > 4), `${id}: ${names}`);
  }
});

test('FR_NOTIF_01 U6a_2 Enter in a channel field saves, and a chat webhook is not told about a header', async (t) => {
  const a = await open(t, { channels: [channel('slack', { type: 'webhook', summary: 'Slack', last_test_at: at(), last_test_ok: false, last_error: 'http_4xx (404)', last_error_at: at() }), channel('discord', { type: 'webhook', summary: 'Discord', last_error: 'http_4xx (404)', last_error_at: at() })] });
  await a.channelsTab();
  for (const id of ['slack', 'discord']) {
    const row = a.text(`.a-chan[data-ch=chn_${id}] .a-res`);
    assert.match(row, /refused it \(HTTP 404\)\. Check the webhook URL\./);
    assert.doesNotMatch(row, /header/);
  }
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  const enter = (selector) => a.$(selector).dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  enter('#ch-name');
  await until(() => calls(a.hub, 'POST /api/v1/channels').length === 1, 'saved');
  await until(() => a.$('#ch-done'), 'the next step');
  a.$('#ch-done').dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  await pause(100);
  assert.equal(calls(a.hub, 'POST /api/v1/channels').length, 1);
});

test('FR_ALERT_03 FR_ALERT_05 U6a_5 Host offline is not set to less than one minute', async (t) => {
  const a = await open(t, { rules: [seeded(), disk()] });
  await a.app.go('#/alerts/rul_offline');
  await until(() => a.$('#chip-for'), 'the sentence');
  const commit = (value) => {
    a.type('#chip-for', value);
    a.type('#chip-for', value, 'change');
  };
  commit('0');
  await pause(50);
  assert.match(a.text('#aerr'), /from 1 to 120 min/);
  assert.equal(writes(a.hub).length, 0);
  commit('1');
  await until(() => writes(a.hub).length === 1, 'saved');
  assert.deepEqual(writes(a.hub)[0].body, { for_seconds: 60 });
  await a.app.go('#/alerts/rul_disk');
  await until(() => a.text('.udet h2') === 'Disk almost full', 'the metric rule');
  commit('0');
  await until(() => writes(a.hub).length === 2, 'a metric rule may fire at once');
});

test('FR_UI_04 U6a_7 a channel of a kind this page does not know is listed, not a blank page', async (t) => {
  const a = await open(t, { channels: [channel('pager', { name: 'Pager', type: 'pagerduty', summary: 'PagerDuty' }), phone()] });
  await a.channelsTab();
  assert.match(a.text('.a-chan[data-ch=chn_pager]'), /Pager.*pagerduty/);
  assert.equal(a.$('[data-act=chedit][data-arg=chn_pager]'), null);
  assert.ok(a.$('[data-act=atest][data-arg=chn_pager]'));
  assert.ok(a.$('[data-act=chedit][data-arg=chn_phone]'));
});

test('FR_NOTIF_03 U6a_3 a failure is marked as one, in the row and in the step after adding, with its own reason', async (t) => {
  const a = await open(t);
  a.hub.testResult = { ok: false, latency_ms: 5, http_status: 403, error: 'http_4xx (403)' };
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  a.$('#ch-save').click();
  await a.press('#ch-test');
  await until(() => a.text('#ch-result').includes('Failed'), 'the result');
  assert.match(a.text('#ch-result'), /ntfy refused it.*HTTP 403/);
  assert.ok(a.$('#ch-result .si.crit'));
  assert.equal(a.$('#ch-result .si.ok'), null);
  await a.press('#ch-done');
  await until(() => a.text('.a-res').includes('Failed'), 'the row');
  assert.ok(a.$('.a-res .si.crit'));
  assert.equal(a.$('.a-res .si.ok'), null);
});

test('FR_ALERT_15 U6a_6 a value exactly at the threshold is not over the line, above or below', async (t) => {
  const ram = rule('ram', { for_seconds: 0, params: { metric: 'mem_available', operator: 'below', threshold: 10, clear_threshold: 15 } });
  const a = await open(t, { rules: [disk(), ram], values: { disk: [['db-1', 90]], mem_available: [['db-1', 10]] } });
  for (const [id, name] of [['disk', 'Disk almost full'], ['ram', 'ram']]) {
    await a.app.go(`#/alerts/rul_${id}`);
    await until(() => a.text('.udet h2') === name && a.text('#aguard').includes('Nothing in scope'), id);
  }
});

test('FR_NOTIF_02 U6a_2 a new ntfy topic is sent beside its server', async (t) => {
  const a = await open(t, { channels: [phone({ config: { base_url: 'https://ntfy.example.net' } })] });
  await a.channelsTab();
  await a.press('[data-act=chedit]');
  await until(() => a.$('#ch-topic'), 'the form');
  a.type('#ch-topic', 'other_topic');
  a.$('#ch-save').click();
  await until(() => calls(a.hub, 'PATCH /api/v1/channels/chn_phone').length === 1, 'saved');
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/channels/chn_phone')[0].body, { config: { topic: 'other_topic', base_url: 'https://ntfy.example.net' } });
});

test('FR_HUB_07 U6a_5 a deleted host refreshes the rules that spoke of it', async (t) => {
  const a = await open(t, { rules: [disk()] });
  await pause(500);
  a.hub.rules[0].name = 'closed with its host';
  a.hub.push('host.deleted', { host_id: 'hst_web-1' });
  await until(() => a.text('.arow').includes('closed with its host'), 'read again');
});

test('FR_HUB_07 U6a_5 picking another rule while the list is being read does not lose that read', async (t) => {
  const a = await open(t, { rules: [disk(), seeded()] });
  await pause(500);
  let asked = false;
  a.hub.routes['GET /api/v1/alert-rules'] = () => new Promise(() => { asked = true; });
  a.hub.rules[0].name = 'renamed elsewhere';
  a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  await until(() => asked, 'the read');
  delete a.hub.routes['GET /api/v1/alert-rules'];
  await a.app.go('#/alerts/rul_offline');
  await until(() => a.text('.arow[data-arg=rul_disk] .a-nm') === 'renamed elsewhere', 'the change');
});

test('FR_NOTIF_03 U6a_3 a refusal stays on the row when the list is read again after an earlier test', async (t) => {
  const a = await open(t, { channels: [phone()] });
  await a.channelsTab();
  await a.press('[data-act=atest]');
  await until(() => a.text('.a-res').includes('Delivered'), 'the first test');
  a.hub.routes['POST /api/v1/channels/chn_phone/test'] = () => problem(429, 'rate_limited', {}, { 'Retry-After': '12' });
  await a.press('[data-act=atest]');
  await until(() => a.text('.a-res').includes('Try again in 12 s'), 'the refusal');
  await pause(600);
  a.hub.channels[0].name = 'read again';
  a.hub.push('hub.status_changed', {});
  await until(() => a.text('.a-chan b') === 'read again', 'the list');
  assert.match(a.text('.a-res'), /Try again in 12 s/);
});

test('FR_ALERT_15 ARY103_3 the main disk of a server is named by the server alone', async (t) => {
  const latest = { sampled_at: new Date().toISOString(), disks: [{ mount: '/', used_pct: 95 }, { mount: '/data', used_pct: 96 }] };
  const a = await open(t, { rules: [disk()], hosts: [host('web-1', { latest })], values: { disk: [['web-1', 96]] } });
  await until(() => /right now on/.test(a.text('#aguard')), 'the guard');
  assert.equal(a.text('#aguard'), 'Over the line right now on web-1 (95%), web-1 /data (96%).');
});

const later = (a, ms) => { a.app.window.Date = class extends Date { static now() { return Date.now() + ms; } }; };
const PREVIEW = 'POST /api/v1/alert-rules/preview';
const tooMany = () => problem(429, 'rate_limited', {}, { 'Retry-After': '10' });

test('FR_ALERT_15 ARY108 fires right now is asked once a minute, and a refused question keeps the last answer', async (t) => {
  const a = await open(t, { rules: [disk()], values: { disk: [['db-1', 93]] } });
  await until(() => /right now on/.test(a.text('#aguard')), 'the guard');
  const said = a.text('#aguard'), asked = () => calls(a.hub, PREVIEW).length, poke = () => a.hub.push('rule.state_changed', { rule_id: 'rul_disk', state: 'ok' });
  const before = asked();
  later(a, 45_000);
  poke();
  await pause(600);
  assert.equal(asked(), before);
  a.hub.routes[PREVIEW] = tooMany;
  later(a, 61_000);
  poke();
  await until(() => asked() === before + 1, 'asked again');
  await pause(100);
  assert.equal(a.text('#aguard'), said);
  later(a, 72_000);
  poke();
  await until(() => asked() === before + 2, 'and after the wait the hub named');
  a.hub.routes[PREVIEW] = () => problem(500, 'internal');
  later(a, 83_000);
  poke();
  await until(() => a.text('#aguard').startsWith('Could not check what fires now.'), 'a real failure is said');
});

test('FR_ALERT_15 ARY108 a first question the hub refuses as one too many is not reported as a failure', async (t) => {
  const a = await open(t, { rules: [disk()], setup: (hub) => { hub.routes[PREVIEW] = tooMany; } });
  await until(() => calls(a.hub, PREVIEW).length === 1, 'the question');
  await pause(100);
  assert.equal(a.text('#aguard'), 'Checking what fires right now…');
});

test('FR_ALERT_05 K2_1 a rule that still judges a server keeps its state and names the silent ones', async (t) => {
  const silent = (reason, ...names) => names.map((subject_name) => ({ subject_name, reason }));
  const rules = [
    disk({ id: 'rul_quiet', status: status({ no_data: silent('not_reporting', 'db-1') }) }),
    disk({ id: 'rul_many', status: status({ no_data: silent('not_reporting', 'a', 'b', 'c', 'd', 'e') }) }),
    disk({ id: 'rul_three', status: status({ no_data: silent('not_reporting', 'a', 'b', 'c') }) }),
    disk({ id: 'rul_down', status: status({ no_data: [...silent('offline', 'db-1'), ...silent('not_reporting', 'web-2', 'web-3')] }) }),
    disk({ id: 'rul_two', status: status({ no_data: silent('offline', 'db-1', 'db-2') }) }),
    disk({ id: 'rul_fill', kind: 'disk_forecast', params: { fills_within_hours: 24, only_above_pct: 50 }, status: status({ no_data: silent('no_value', 'db-1') }) }),
    disk({ id: 'rul_all', status: status({ health: 'no_data' }) }),
  ];
  const a = await open(t, { rules });
  const kick = async (id) => {
    await a.app.go(`#/alerts/${id}`);
    await until(() => a.$(`#akick`), 'the rule');
    return a.text('#akick');
  };
  assert.match(await kick('rul_quiet'), /^Quietnever firedNo data from db-1\.$/);
  assert.match(await kick('rul_many'), /No data from a, b and 3 more\.$/);
  assert.match(await kick('rul_three'), /No data from a, b and 1 more\.$/);
  assert.match(await kick('rul_down'), /^Quietnever firedNo data from web-2 and web-3\. db-1 is offline and already has its own alert\.$/);
  assert.match(await kick('rul_two'), /db-1 and db-2 are offline and already have their own alerts\.$/);
  assert.match(await kick('rul_fill'), /Not enough history yet for db-1\.$/);
  assert.match(await kick('rul_all'), /^No dataNothing in scope reports what this rule watches\.$/);
});

test('FR_ALERT_04 K2_2 a pending rule names who is over the line and the time the hub gave', async (t) => {
  const waiting = (...rows) => status({ state: 'pending', pending: rows.map(([subject_name, alerts_at]) => ({ subject_name, alerts_at })) });
  const when = '2026-12-27T13:41:30Z';
  const rules = [
    disk({ id: 'rul_one', status: waiting(['web-1', when]) }),
    disk({ id: 'rul_many', status: waiting(['web-1', when], ['db-1', '2026-12-27T14:00:00Z'], ['db-2', null]) }),
    disk({ id: 'rul_fill', kind: 'disk_forecast', params: { fills_within_hours: 24, only_above_pct: 50 }, status: waiting(['web-1 /data', when]) }),
    disk({ id: 'rul_check', kind: 'check_failing', params: { fail_count: 3, recover_count: 2 }, status: waiting(['shop', when]) }),
    disk({ id: 'rul_waits', kind: 'check_failing', params: { fail_count: 3, recover_count: 2 }, status: waiting(['shop', null]) }),
    disk({ id: 'rul_cert', kind: 'cert_expiry', params: { days_below: 14 }, status: waiting(['shop', when]) }),
    disk({ id: 'rul_older', status: status({ state: 'pending' }) }),
  ];
  const a = await open(t, { rules, settings: { timezone: 'Asia/Jakarta' } });
  const said = async (id) => {
    await a.app.go(`#/alerts/${id}`);
    await until(() => a.$('#akick'), 'the rule');
    return a.text('#akick').replace(/^Pending/, '');
  };
  assert.equal(await said('rul_one'), 'web-1 is over the line. Alerts at 20:41 if it stays there.');
  assert.equal(await said('rul_many'), 'web-1 and 2 more are over the line. Alerts for web-1 at 20:41 if it stays there.');
  assert.equal(await said('rul_fill'), 'web-1 /data is filling up. Alerts at 20:41 if it stays that way.');
  assert.equal(await said('rul_check'), 'shop is failing. Alerts at 20:41 if it keeps failing.');
  assert.equal(await said('rul_waits'), 'shop is failing. It alerts when the server reports again, if it keeps failing.');
  assert.equal(await said('rul_older'), 'Over the line. It alerts if it stays there.');
  assert.equal(await said('rul_cert'), 'shop has a certificate about to expire. Alerts at 20:41 if it is not renewed.');
});

test('FR_NOTIF_01 K2_3 a link that names no topic, or no message, is said and never empties the topic', async (t) => {
  const a = await open(t);
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  a.pick('#ch-type', 'telegram');
  const said = () => a.$('#ch-link').hidden ? '' : a.text('#ch-link');
  const paste = (value) => { a.type('#ch-chat_id', value); return [a.$('#ch-chat_id').value, a.$('#ch-message_thread_id').value]; };
  assert.deepEqual(paste('https://t.me/c/1234567890/45'), ['-1001234567890', '']);
  assert.match(said(), /names no topic.*If 45 is a topic and not a message, type it there/);
  a.$('#ch-chat_id').dispatchEvent(new a.app.window.Event('change', { bubbles: true }));
  assert.match(said(), /If 45 is a topic/);
  a.type('#ch-message_thread_id', '45');
  assert.equal(said(), '');
  assert.deepEqual(paste('https://t.me/c/1234567890/45/678'), ['-1001234567890', '45']);
  assert.equal(said(), '');
  for (const pasted of ['https://t.me/+AbCdEf12345', 'https://t.me/c/1234567890', 't.me/home_alerts', 'https://t.me/c/1234567890/678?comment=9']) {
    assert.deepEqual(paste(pasted), [pasted, '45']);
    assert.match(said(), /not the link of a message/, pasted);
  }
  paste('@alerts');
  assert.equal(said(), '');
});

test('FR_NOTIF_02 ARY133_2 the copy button in the box of a topic lets the window close as Copy topic does', async (t) => {
  const a = await open(t);
  await a.channelsTab();
  await a.press('[data-act=newchan]');
  await until(() => a.$('#ch-save'), 'the form');
  a.$('#ch-save').click();
  await until(() => a.$('#ch-topic-shown'), 'the topic');
  a.app.window.document.execCommand = () => true;
  a.$('#modal-scrim .cp-btn').click();
  await until(() => a.text('#modal-scrim .cp-btn') === 'Copied', 'copied');
  a.app.document.body.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  await until(() => a.$('#modal-scrim').hidden, 'closed once copied');
});
