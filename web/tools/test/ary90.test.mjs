import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { channel, fakeHub, rule } from './fakehub.mjs';

const calls = (hub, key) => hub.calls.filter((c) => c.key === key).map((c) => c.body);
const phone = () => channel('phone', { name: 'Phone', default_urgencies: ['wake', 'today'] });
const bound = [{ id: 'chn_phone', name: 'Phone', type: 'ntfy' }];
const stored = (id, more = {}) => rule(id, { channels: bound, ...more });

async function open(t, { rules = [], channels = [phone()] } = {}) {
  const hub = fakeHub();
  hub.rules = rules;
  hub.channels = channels;
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const press = async (selector) => {
    await until(() => $(selector) && !$(selector).disabled, selector);
    $(selector).click();
  };
  const pick = (selector, value) => {
    $(`${selector} .msel-btn`).click();
    app.document.querySelector(`.msel-opt[data-v="${value}"]`).click();
  };
  const offered = () => {
    $('#re-remind .msel-btn').click();
    const labels = [...app.document.querySelectorAll('.msel-opt')].map((o) => o.querySelector('.msel-l').textContent);
    $('#re-remind .msel-btn').click();
    return labels;
  };
  const shown = () => $('#re-remind .msel-v').textContent;
  const urgency = (level) => $(`#re-urg [data-u=${level}]`).click();
  const editor = async (act) => {
    await press(`[data-act=${act}]`);
    await until(() => $('#re-save'), 'the editor');
  };
  const save = async () => {
    $('#re-save').click();
    await until(() => !$('#re-save'), 'closed');
  };
  const show = async (id) => {
    await app.go(`#/alerts/rul_${id}`);
    await until(() => $('.udet h2')?.textContent === id, id);
  };
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go('#/alerts');
  await until(() => $('.apage'), 'the alerts page');
  return { hub, app, $, press, pick, offered, shown, urgency, editor, save, show };
}

const CHOICES = ['Every 15 min', 'Every 30 min', 'Every 1 h', 'Every 4 h', 'Every 12 h', 'Every 24 h', 'Don’t repeat'];

test('FR_ALERT_06 ARY90 a new rule offers the seven intervals and its default follows the urgency', async (t) => {
  const a = await open(t);
  await a.editor('newrule');
  assert.deepEqual(a.offered(), CHOICES);
  assert.equal(a.shown(), 'Every 4 h');
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 30 min');
  a.urgency('today');
  assert.equal(a.shown(), 'Every 4 h');
  a.urgency('wake');
  await a.save();
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules')[0].remind_every_seconds, 1800);
  await a.editor('newrule');
  await a.save();
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules')[1].remind_every_seconds, 14400);
});

test('FR_ALERT_06 ARY90 an interval the person picked stays when the urgency changes', async (t) => {
  const a = await open(t);
  await a.editor('newrule');
  a.pick('#re-remind', '3600');
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 1 h');
  a.urgency('log');
  assert.equal(a.$('#re-remind-sec').hidden, true);
  a.urgency('today');
  assert.equal(a.$('#re-remind-sec').hidden, false);
  assert.equal(a.shown(), 'Every 1 h');
  await a.save();
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules')[0].remind_every_seconds, 3600);
});

test('FR_ALERT_06 ARY90 picking the interval that is already shown is a choice too', async (t) => {
  const a = await open(t);
  await a.editor('newrule');
  a.pick('#re-remind', '14400');
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 4 h');
});

test('FR_ALERT_06 ARY90 a log rule shows no interval and sends none', async (t) => {
  const a = await open(t);
  await a.editor('newrule');
  a.urgency('log');
  assert.equal(a.$('#re-remind-sec').hidden, true);
  await a.save();
  assert.equal('remind_every_seconds' in calls(a.hub, 'POST /api/v1/alert-rules')[0], false);
});

test('FR_ALERT_06 ARY90 a stored interval outside the list is shown and left alone', async (t) => {
  const a = await open(t, { rules: [stored('odd', { remind_every_seconds: 5400 }), stored('quiet', { urgency: 'wake', remind_every_seconds: 0 })] });
  await a.show('odd');
  assert.match(a.$('.a-opts').textContent, /Reminds at least every 1 h 30 min until acknowledged/);
  await a.editor('aedit');
  assert.equal(a.shown(), 'Every 1 h 30 min');
  assert.deepEqual(a.offered(), [...CHOICES.slice(0, 3), 'Every 1 h 30 min', ...CHOICES.slice(3)]);
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 1 h 30 min');
  a.pick('#re-remind', '900');
  a.pick('#re-remind', '5400');
  await a.save();
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_odd'), [{ urgency: 'wake' }]);
  await a.show('quiet');
  assert.match(a.$('.a-opts').textContent, /No reminders/);
  await a.editor('aedit');
  assert.equal(a.shown(), 'Don’t repeat');
  assert.deepEqual(a.offered(), CHOICES);
  await a.save();
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_quiet'), []);
});

test('FR_ALERT_06 ARY90 editing sends a new interval, Don’t repeat included', async (t) => {
  const a = await open(t, { rules: [stored('disk')] });
  await a.show('disk');
  await a.editor('aedit');
  a.pick('#re-remind', '0');
  await a.save();
  await a.editor('aedit');
  assert.equal(a.shown(), 'Don’t repeat');
  a.pick('#re-remind', '86400');
  await a.save();
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk'), [{ remind_every_seconds: 0 }, { remind_every_seconds: 86400 }]);
  await a.editor('aedit');
  a.pick('#re-remind', '900');
  a.urgency('log');
  await a.save();
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk')[2], { urgency: 'log' });
});

test('FR_ALERT_06 ARY90 a copy keeps the interval of its source', async (t) => {
  const a = await open(t, { rules: [stored('disk', { remind_every_seconds: 43200 })] });
  await a.show('disk');
  await a.editor('adup');
  assert.equal(a.shown(), 'Every 12 h');
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 12 h');
  await a.save();
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules')[0].remind_every_seconds, 43200);
});

test('FR_ALERT_06 ARY90 a stored interval with seconds is written in full and stays on offer after the detour to add a channel', async (t) => {
  const a = await open(t, { rules: [rule('odd', { remind_every_seconds: 330 })], channels: [] });
  await a.show('odd');
  assert.match(a.$('.a-opts').textContent, /every 5 min 30 s/);
  await a.editor('aedit');
  a.pick('#re-remind', '900');
  await a.press('#re-newchan');
  await a.press('#ch-cancel');
  await until(() => a.$('#re-save') && a.$('#re-remind'), 'back in the editor');
  assert.equal(a.shown(), 'Every 15 min');
  assert.deepEqual(a.offered(), ['Every 5 min 30 s', ...CHOICES]);
});

for (const [name, picked, after] of [['a picked interval', '900', 'Every 15 min'], ['the default', null, 'Every 30 min']]) {
  test(`FR_ALERT_06 ARY90 ${name} survives the detour to add a channel`, async (t) => {
    const a = await open(t, { channels: [] });
    await a.editor('newrule');
    a.urgency('wake');
    if (picked) a.pick('#re-remind', picked);
    await a.press('#re-newchan');
    await a.press('#ch-cancel');
    await until(() => a.$('#re-save') && a.$('#re-remind'), 'back in the editor');
    assert.equal(a.shown(), after);
    a.urgency('today');
    assert.equal(a.shown(), picked ? after : 'Every 4 h');
  });
}

const toasts = (a) => [...a.app.document.querySelectorAll('.toast .t-msg')].map((e) => e.textContent).filter((text) => text.startsWith('Reminds'));
const level = async (a, urgency) => {
  await a.press(`[data-act=aurg][data-arg=${urgency}]`);
  await until(() => a.$(`[data-act=aurg][data-arg=${urgency}]`)?.getAttribute('aria-pressed') === 'true', urgency);
};

test('FR_ALERT_06 ARY90 on the rule page a default interval follows the urgency and the toast names it', async (t) => {
  const a = await open(t, { rules: [stored('disk', { urgency: 'wake', remind_every_seconds: 1800 })] });
  const patches = () => calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk');
  await a.show('disk');
  await level(a, 'today');
  await until(() => toasts(a).length === 1, 'the toast');
  await level(a, 'wake');
  await until(() => toasts(a).length === 2, 'the toast');
  assert.deepEqual(patches(), [{ urgency: 'today', remind_every_seconds: 14400 }, { urgency: 'wake', remind_every_seconds: 1800 }]);
  assert.deepEqual(toasts(a).sort(), ['Reminds at least every 30 min until acknowledged', 'Reminds at least every 4 h until acknowledged']);
  await level(a, 'log');
  await level(a, 'today');
  await level(a, 'log');
  await level(a, 'wake');
  assert.deepEqual(patches().slice(2), [{ urgency: 'log', remind_every_seconds: 14400 }, { urgency: 'today' }, { urgency: 'log' }, { urgency: 'wake', remind_every_seconds: 1800 }]);
  assert.match(a.$('.a-opts').textContent, /every 30 min/);
});

for (const [name, seconds] of [['an interval someone chose', 3600], ['Don’t repeat', 0], ['the other level’s default', 14400]]) {
  test(`FR_ALERT_06 ARY90 on the rule page ${name} stays when the urgency changes`, async (t) => {
    const a = await open(t, { rules: [stored('disk', { urgency: 'wake', remind_every_seconds: seconds })] });
    await a.show('disk');
    await level(a, 'today');
    await level(a, 'log');
    await level(a, 'today');
    assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk'), [{ urgency: 'today' }, { urgency: 'log' }, { urgency: 'today' }]);
    assert.deepEqual(toasts(a), []);
  });
}

test('FR_ALERT_06 ARY90 Edit and Duplicate move a default interval with the urgency and no other', async (t) => {
  const a = await open(t, { rules: [stored('disk', { urgency: 'wake', remind_every_seconds: 1800 }), stored('own', { remind_every_seconds: 1800 })] });
  await a.show('disk');
  await a.editor('adup');
  a.urgency('today');
  assert.equal(a.shown(), 'Every 4 h');
  await a.save();
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules')[0].remind_every_seconds, 14400);
  await a.show('disk');
  await a.editor('adup');
  a.urgency('log');
  await a.save();
  assert.equal(calls(a.hub, 'POST /api/v1/alert-rules')[1].remind_every_seconds, 14400);
  await a.show('disk');
  await a.editor('aedit');
  a.urgency('today');
  assert.equal(a.shown(), 'Every 4 h');
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 30 min');
  a.urgency('log');
  await a.save();
  await a.editor('aedit');
  a.urgency('today');
  await a.save();
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_disk'), [{ urgency: 'log', remind_every_seconds: 14400 }, { urgency: 'today' }]);
  await a.show('own');
  await a.editor('aedit');
  a.urgency('wake');
  a.urgency('today');
  assert.equal(a.shown(), 'Every 30 min');
  await a.save();
  assert.deepEqual(calls(a.hub, 'PATCH /api/v1/alert-rules/rul_own'), []);
});

test('FR_ALERT_06 ARY90 Edit keeps following the urgency after the detour to add a channel', async (t) => {
  const a = await open(t, { rules: [rule('disk', { urgency: 'wake', remind_every_seconds: 1800 })], channels: [] });
  await a.show('disk');
  await a.editor('aedit');
  a.urgency('today');
  await a.press('#re-newchan');
  await a.press('#ch-cancel');
  await until(() => a.$('#re-save') && a.$('#re-remind'), 'back in the editor');
  assert.equal(a.shown(), 'Every 4 h');
  a.urgency('wake');
  assert.equal(a.shown(), 'Every 30 min');
});
