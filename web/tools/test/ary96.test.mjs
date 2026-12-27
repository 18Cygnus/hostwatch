import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { channel, check, fakeHub, host, maintenance, problem, rule } from './fakehub.mjs';
import { defaults, json } from './fakebackups.mjs';

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const writes = (hub) => hub.calls.filter((c) => !c.key.startsWith('GET') && !c.key.endsWith('/preview'));

async function open(t, { role = 'admin', before } = {}) {
  const hub = fakeHub({ role });
  hub.rules = [rule('disk', { name: 'Disk almost full', channels: [{ id: 'chn_phone', name: 'Phone', type: 'ntfy' }] })];
  hub.channels = [channel('phone', { name: 'Phone', default_urgencies: ['wake', 'today'] })];
  hub.checks = [check('api', { name: 'api' })];
  hub.windows = [maintenance('patch', { name: 'Patch night' })];
  hub.settings.heartbeat_url_set = true;
  before?.(hub);
  const app = await release(t, hub);
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent ?? '';
  const modalOpen = () => app.run('modalOpen()');
  const type = (selector, value) => {
    const input = $(selector);
    input.value = value;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
  };
  const ready = async () => {
    await until(() => app.run('STORE.state.phase') === 'ready' && $('tr.row, .empty-page, .apage, .hlist'), 'the hub');
    await app.settle();
  };
  app.run('(() => { const real = Date.now; globalThis.slept = 0; Date.now = () => real() + globalThis.slept; })()');
  const sleep = (ms) => app.run(`globalThis.slept += ${ms}; STORE.tick()`);
  const gateShown = () => !app.document.getElementById('gate').hidden;
  return { hub, app, $, all, text, type, modalOpen, ready, sleep, gateShown, toasts: () => text('#toasts') };
}

const DIALOGS = {
  'Add host': {
    early: true,
    hash: '#/overview',
    act: 'ACT.addhost()',
    save: '#ah-create',
    write: 'POST /api/v1/enrollment-tokens',
    fill: async (a) => {
      await until(() => a.$('#ah-create') && !a.$('#ah-create').disabled, 'the options');
      a.$('#ah-ttl [data-v="86400"]').click();
      a.$('#ah-ping').checked = true;
      return '#ah-ping';
    },
  },
  'New rule': {
    early: true,
    hash: '#/alerts',
    act: 'ACT.newrule()',
    save: '#re-save',
    write: 'POST /api/v1/alert-rules',
    fill: async (a) => {
      await until(() => a.$('#re-save'), 'the editor');
      a.type('#re-todo', 'First step');
      a.type('#re-name', 'Half written');
      return '#re-name';
    },
  },
  'New check': {
    early: true,
    hash: '#/uptime',
    act: "ACT.newcheck()",
    save: '#nc-save',
    write: 'POST /api/v1/checks',
    fill: async (a) => {
      await until(() => a.$('#nc-save'), 'the form');
      a.type('#nc-target', 'https://example.com/health');
      a.type('#nc-name', 'Half written');
      return '#nc-name';
    },
  },
  'Add channel': {
    early: true,
    hash: '#/alerts',
    act: 'ACT.newchan()',
    save: '#ch-save',
    write: 'POST /api/v1/channels',
    fill: async (a) => {
      await until(() => a.$('#ch-save'), 'the form');
      a.type('#ch-topic', 'half-written-topic');
      a.type('#ch-name', 'Half written');
      return '#ch-name';
    },
  },
  'Edit host': {
    hash: '#/overview/hst_web-1',
    act: "ACT.hostedit('hst_web-1')",
    save: '#he-save',
    write: 'PATCH /api/v1/hosts/hst_web-1',
    fill: async (a) => {
      await until(() => a.$('#he-save'), 'the form');
      a.type('#he-notes', 'Half written');
      a.type('#he-role', 'database');
      return '#he-role';
    },
  },
  'Edit rule': {
    hash: '#/alerts/rul_disk',
    act: "ACT.aedit('rul_disk')",
    save: '#re-save',
    write: 'PATCH /api/v1/alert-rules/rul_disk',
    fill: async (a) => {
      await until(() => a.$('#re-save'), 'the editor');
      a.type('#re-todo', 'First step');
      a.type('#re-name', 'Half written');
      return '#re-name';
    },
  },
  'Edit check': {
    hash: '#/uptime/chk_api',
    act: "ACT.uedit('chk_api')",
    save: '#nc-save',
    write: 'PATCH /api/v1/checks/chk_api',
    fill: async (a) => {
      await until(() => a.$('#nc-save'), 'the form');
      a.type('#nc-target', 'https://example.com/other');
      a.type('#nc-name', 'Half written');
      return '#nc-name';
    },
  },
  'Edit channel': {
    hash: '#/alerts/rul_disk',
    act: "ACT.chedit('chn_phone')",
    save: '#ch-save',
    write: 'PATCH /api/v1/channels/chn_phone',
    fill: async (a) => {
      await until(() => a.$('#ch-save'), 'the form');
      a.type('#ch-topic', 'half-written-topic');
      a.type('#ch-name', 'Half written');
      return '#ch-name';
    },
  },
  'New window': {
    early: true,
    hash: '#/alerts',
    act: 'ACT.newwin()',
    save: '#mw-save',
    write: 'POST /api/v1/maintenance-windows',
    fill: async (a) => {
      await until(() => a.$('#mw-save'), 'the form');
      a.$('#mw-what [data-v=some]').click();
      a.$('#mw-rules input').click();
      a.type('#mw-name', 'Half written');
      return '#mw-name';
    },
  },
  'Edit window': {
    hash: '#/alerts',
    act: "ACT.winedit('mnt_patch')",
    save: '#mw-save',
    write: 'PATCH /api/v1/maintenance-windows/mnt_patch',
    fill: async (a) => {
      await until(() => a.$('#mw-save'), 'the form');
      a.type('#mw-name', 'Half written');
      return '#mw-name';
    },
  },
  'Quiet hours': {
    early: true,
    hash: '#/alerts',
    act: 'ACT.qedit()',
    save: '#q-save',
    write: 'PATCH /api/v1/hub/settings',
    fill: async (a) => {
      await until(() => a.$('#q-save'), 'the form');
      a.type('#q-quiet_start', '22:00');
      a.type('#q-digest_time', '07:30');
      return '#q-on';
    },
  },
  'Heartbeat': {
    early: true,
    hash: '#/alerts',
    act: 'ACT.hbedit()',
    save: '#hb-save',
    write: 'PATCH /api/v1/hub/settings',
    fill: async (a) => {
      await until(() => a.$('#hb-save'), 'the form');
      a.type('#hb-url', 'https://hc.example.net/half-written');
      return '#hb-url';
    },
  },
};
const EARLY = Object.keys(DIALOGS).filter((name) => DIALOGS[name].early);
const LOADED = {
  '#/overview/hst_web-1': '[data-act=hostedit]',
  '#/alerts': '.arow',
  '#/alerts/rul_disk': '.adet h2',
  '#/uptime/chk_api': '.udet [data-act=uedit]',
};

async function typed(a, name) {
  const dialog = DIALOGS[name];
  a.app.run(dialog.act);
  const focused = await dialog.fill(a);
  const input = a.$(focused);
  input.focus();
  const caret = ['text', 'textarea', 'password'].includes(input.type);
  if (caret) input.setSelectionRange(2, 6);
  const fields = () => a.all('#modal-scrim :is(input, textarea, .msel, .seg button)').map((e) => `${e.id || e.dataset.v || e.dataset.u || e.dataset.t || ''}=${e.value}|${e.checked}|${e.dataset.value}|${e.getAttribute('aria-pressed')}`);
  const box = a.$('#modal-scrim .modal'), values = fields();
  return {
    kept(when) {
      assert.equal(a.modalOpen(), true, `${name} stayed open ${when}`);
      assert.equal(a.$('#modal-scrim .modal'), box, `${name} is the same box, so its scroll holds, ${when}`);
      assert.equal(a.$(focused), input, `${name} kept the field itself ${when}`);
      assert.deepEqual(fields(), values, `${name} kept what was typed ${when}`);
      assert.equal(a.app.document.activeElement, input, `${name} kept the focus ${when}`);
      if (caret) assert.deepEqual([input.selectionStart, input.selectionEnd], [2, 6], `${name} kept the caret ${when}`);
    },
    values,
    fields,
  };
}

async function at(t, name, options) {
  const a = await open(t, options);
  await a.ready();
  const { hash } = DIALOGS[name];
  await a.app.go(hash);
  if (LOADED[hash] && options?.role !== 'viewer') await until(() => a.$(LOADED[hash]), LOADED[hash]);
  return a;
}

const buttonsAreThere = (a) => a.app.run('CAN_WRITE = true');

const FIRST_LOAD = {
  429: () => problem(429, 'rate_limited', {}, { 'Retry-After': '1' }),
  502: () => new Response('bad gateway', { status: 502 }),
  503: () => new Response('unavailable', { status: 503 }),
  504: () => new Response('gateway timeout', { status: 504 }),
  'a cut': () => {
    throw new TypeError('fetch failed');
  },
};

for (const [failure, answer] of Object.entries(FIRST_LOAD)) {
  for (const name of EARLY) {
    test(`FR_UI_03 ARY96_I1 ${name} opened while the first load met ${failure} keeps what was typed when it succeeds`, async (t) => {
      const a = await open(t, { before: (hub) => (hub.routes['GET /api/v1/hub/status'] = answer) });
      await until(() => a.app.run('STORE.state.phase') === 'failed', 'the failed load');
      buttonsAreThere(a);
      const form = await typed(a, name);
      delete a.hub.routes['GET /api/v1/hub/status'];
      await a.app.run('STORE.retry()');
      await a.ready();
      await pause(50);
      form.kept('after the load succeeded');
    });
  }
}

const slowMutes = async (t) => {
  let release_;
  const a = await open(t, { before: (hub) => (hub.routes['GET /api/v1/silences'] = () => new Promise((resolve) => (release_ = () => resolve(new Response(JSON.stringify({ items: [], next_cursor: null })))))) });
  await until(() => release_ && a.$('#top [data-act=addhost]'), 'the buttons while the mutes are read');
  assert.equal(a.app.run('STORE.state.phase'), 'loading');
  const loaded = async () => {
    delete a.hub.routes['GET /api/v1/silences'];
    release_();
    await a.ready();
    await pause(50);
  };
  return { a, loaded };
};

test('FR_UI_03 ARY96_I1 Add host clicked while the first load is still reading stays open', async (t) => {
  const { a, loaded } = await slowMutes(t);
  a.$('#top [data-act=addhost]').click();
  await until(() => a.$('#ah-create') && !a.$('#ah-create').disabled, 'the options');
  a.$('#ah-ttl [data-v="86400"]').click();
  const box = a.$('#modal-scrim .modal');
  await loaded();
  assert.equal(a.modalOpen(), true);
  assert.equal(a.$('#modal-scrim .modal'), box);
  assert.equal(a.$('#ah-ttl [data-v="86400"]').getAttribute('aria-pressed'), 'true');
});

for (const name of EARLY) {
  test(`FR_UI_03 ARY96_I1 ${name} opened before a slow first load finishes is still there when it does`, async (t) => {
    const { a, loaded } = await slowMutes(t);
    const form = await typed(a, name);
    await loaded();
    form.kept('after the load finished');
  });
}

test('FR_UI_03 ARY96_I1 no edit form can be opened before the first load succeeds', async (t) => {
  const a = await open(t, { before: (hub) => (hub.routes['GET /api/v1/hub/status'] = FIRST_LOAD[429]) });
  await until(() => a.app.run('STORE.state.phase') === 'failed', 'the failed load');
  assert.equal(a.$('[data-act=hostedit], [data-act=aedit], [data-act=uedit], [data-act=chedit]'), null);
});

for (const name of Object.keys(DIALOGS)) {
  test(`FR_HUB_07 ARY96_I2 ${name} keeps what was typed through an outage, a sleep, a parked tab and a restarted hub`, async (t) => {
    const a = await at(t, name);
    const form = await typed(a, name);
    const live = () => until(() => a.app.run('LIVE.state') === 'live' && a.hub.streams.at(-1).open, 'live again');

    a.hub.down = true;
    a.hub.cut();
    await pause(20);
    a.sleep(5000);
    await until(() => a.app.run('LIVE.state') === 'offline', 'offline');
    form.kept('while the hub was away');
    a.hub.down = false;
    a.sleep(10000);
    await live();
    form.kept('after the hub came back');

    const streams = a.hub.streams.length;
    a.sleep(3600000);
    await until(() => a.hub.streams.length > streams, 'a new stream after the sleep');
    await live();
    form.kept('after a sleep');

    a.app.run('(() => { const real = window.setTimeout; let parked; window.setTimeout = (f) => { parked = f; return 0; }; STORE.visibility(true); window.setTimeout = real; parked(); })()');
    a.sleep(3600000);
    a.app.run('STORE.visibility(false)');
    await live();
    form.kept('after a parked tab');

    a.hub.down = true;
    a.hub.cut();
    await pause(1300);
    a.hub.down = false;
    a.app.run('STORE.stream.wake()');
    await live();
    a.hub.push('resync', { reason: 'server_restart' });
    await pause(400);
    form.kept('after the hub restarted');
    assert.equal(a.gateShown(), false);
  });
}

for (const name of ['Add host', 'Edit host', 'New rule', 'Edit channel', 'New window', 'Quiet hours']) {
  test(`FR_UI_03 ARY96_I3 a new hub version waits for ${name} to close before it reloads`, async (t) => {
    const reloads = [];
    t.mock.method(console, 'error', (error) => reloads.push(String(error?.message ?? error)));
    const a = await at(t, name);
    const form = await typed(a, name);
    a.hub.version = '1.0.1';
    a.hub.cut();
    await until(() => a.hub.streams.length === 2, 'the reconnect');
    await pause(1200);
    assert.deepEqual(reloads, []);
    form.kept('while the reload waited');
    a.app.run('closeModal()');
    await until(() => reloads.some((text) => /navigation/.test(text)), 'the reload');
  });
}

test('FR_UI_02 ARY96_I3 ARY96_I5 a role changed while a new hub version waits for the dialog is followed', async (t) => {
  const reloads = [];
  t.mock.method(console, 'error', (error) => reloads.push(String(error?.message ?? error)));
  const a = await at(t, 'Edit host');
  const form = await typed(a, 'Edit host');
  a.hub.version = '1.0.1';
  a.hub.cut();
  await until(() => a.hub.streams.length === 2, 'the reconnect');
  await pause(300);
  a.hub.role = 'viewer';
  a.hub.push('bye', {});
  await until(() => a.$('#he-save').getAttribute('aria-disabled') === 'true', 'the held button', 3000);
  assert.deepEqual(form.fields(), form.values);
  assert.deepEqual(reloads, []);
  a.app.run('closeModal()');
  await until(() => reloads.some((text) => /navigation/.test(text)), 'the reload');
});

for (const name of Object.keys(DIALOGS)) {
  test(`FR_UI_01 ARY96_I4 another page or Back closes ${name}`, async (t) => {
    const a = await at(t, name);
    await typed(a, name);
    await a.app.go('#/settings');
    assert.equal(a.modalOpen(), false);
  });
}

test('FR_UI_01 ARY96_I4 Back closes a dialog opened while the first load was failing', async (t) => {
  const a = await open(t, { before: (hub) => (hub.routes['GET /api/v1/hub/status'] = FIRST_LOAD[429]) });
  await until(() => a.app.run('STORE.state.phase') === 'failed', 'the failed load');
  buttonsAreThere(a);
  await typed(a, 'Add host');
  await a.app.go('#/settings');
  assert.equal(a.modalOpen(), false);
});

test('FR_AUTH_04 ARY96_I4 another account closes the open dialog and reloads at once', async (t) => {
  const reloads = [];
  t.mock.method(console, 'error', (error) => reloads.push(String(error?.message ?? error)));
  const a = await at(t, 'Edit host');
  await typed(a, 'Edit host');
  a.hub.routes['GET /api/v1/me'] = () => new Response(JSON.stringify({ user: { id: 'usr_2', email: 'b@example.com', display_name: 'Grace', role: 'admin', created_at: new Date().toISOString() }, permissions: { can_write: true }, csrf_token: 'csrf-TEST2' }));
  a.hub.push('resync', { reason: 'replay_unavailable' });
  await until(() => reloads.some((text) => /navigation/.test(text)), 'the reload');
  assert.equal(a.modalOpen(), false);
  assert.equal(a.text('#modal-scrim'), '');
  assert.equal(writes(a.hub).length, 0);
});

test('FR_AUTH_02 ARY96_I4 a session that ended closes the dialog before the hub says what comes next', async (t) => {
  const a = await at(t, 'Edit host');
  await typed(a, 'Edit host');
  a.hub.routes['GET /api/v1/setup/status'] = () => new Promise(() => {});
  a.hub.signedIn = false;
  a.$('#he-save').click();
  await until(() => !a.modalOpen(), 'the dialog closed');
  assert.equal(a.text('#modal-scrim'), '');
});

test('FR_AUTH_02 ARY96_I4 what one account typed outside a dialog is not shown to the next', async (t) => {
  const a = await at(t, 'Edit host');
  await until(() => a.$('#hq'), 'the host search');
  a.type('#hq', 'web');
  await a.app.go('#/alerts/rul_disk');
  await until(() => a.$('#chip-threshold'), 'the sentence');
  await until(() => a.$('#chip-threshold'), 'the sentence');
  a.type('#chip-threshold', '555');
  a.app.run('STORE.logout()');
  await until(() => a.gateShown() && a.$('#gate [name=password]'), 'the sign-in page');
  a.hub.signedIn = true;
  await a.app.run("STORE.login('b@example.com', 'not-a-real-password')");
  await a.ready();
  await a.app.go('#/alerts/rul_disk');
  await until(() => a.$('#chip-threshold'), 'the sentence again');
  assert.equal(a.$('#chip-threshold').value, '90');
  await a.app.go('#/overview/hst_web-1');
  await until(() => a.$('#hq'), 'the host search again');
  assert.equal(a.$('#hq').value, '');
});

test('FR_HOST_01 ARY96_I4 deleting the host being edited closes its dialog', async (t) => {
  const a = await at(t, 'Edit host');
  await typed(a, 'Edit host');
  a.hub.hosts = [];
  a.hub.push('host.deleted', { host_id: 'hst_web-1' });
  await until(() => !a.modalOpen(), 'the dialog closed');
  assert.match(a.toasts(), /web-1 was deleted/);
});

for (const name of Object.keys(DIALOGS)) {
  test(`FR_UI_02 ARY96_I5 a role turned viewer keeps ${name} but takes its buttons and says why`, async (t) => {
    const a = await at(t, name);
    const form = await typed(a, name);
    a.hub.role = 'viewer';
    a.hub.push('bye', {});
    await until(() => a.app.run('TEAM.role') === 'viewer', 'the new role');
    assert.equal(a.gateShown(), false);
    assert.equal(a.app.run('STORE.state.phase'), 'ready');
    assert.doesNotMatch(a.app.document.body.textContent, /session ended/);
    assert.equal(a.hub.streams.length, 2);
    assert.equal(a.hub.streams[0].open, false);
    assert.equal(a.modalOpen(), true);
    assert.deepEqual(form.fields(), form.values);
    assert.equal(a.$(DIALOGS[name].save).getAttribute('aria-disabled'), 'true');
    assert.equal(a.text('#modal-scrim .m-foot [role=alert]'), 'You are a viewer now. Only an admin can change this.');
    assert.equal(a.$('#top [data-act=addhost], #top [data-act=newrule], #top [data-act=newchan], #top [data-act=newcheck], #view [data-act=hostedit], #view [data-act=aedit], #view [data-act=uedit]'), null);
    for (const input of a.all('#modal-scrim :is(input, textarea)')) {
      input.dispatchEvent(new a.app.window.Event('input', { bubbles: true }));
      input.dispatchEvent(new a.app.window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
    }
    a.$(DIALOGS[name].save).click();
    await pause(50);
    assert.equal(writes(a.hub).length, 0);
  });
}

test('FR_UI_02 ARY96_I5 Save pressed before the page hears of the new role is refused in words and keeps the form', async (t) => {
  const a = await at(t, 'Edit host');
  const form = await typed(a, 'Edit host');
  a.hub.routes['PATCH /api/v1/hosts/hst_web-1'] = () => problem(403, 'forbidden');
  a.$('#he-save').click();
  await until(() => a.toasts().includes('You do not have permission to do that.'), 'the refusal');
  assert.equal(a.$('#he-save').disabled, false);
  assert.deepEqual(form.fields(), form.values);
});

test('FR_UI_02 ARY96_I5 a viewer turned admin gets the write buttons without signing in again', async (t) => {
  const a = await at(t, 'Add host', { role: 'viewer' });
  assert.equal(a.$('[data-act=addhost]'), null);
  a.hub.role = 'admin';
  a.hub.push('bye', {});
  await until(() => a.$('#top [data-act=addhost]'), 'the button');
  assert.equal(a.gateShown(), false);
});

test('FR_BACKUP_01 ARY96_I5 the Backups screen closes to a role turned viewer', async (t) => {
  const a = await at(t, 'Add host', {
    before: (hub) => {
      hub.routes['GET /api/v1/backups/settings'] = () => json(defaults());
      hub.routes['GET /api/v1/backups'] = () => json({ items: [], next_cursor: null });
    },
  });
  await a.app.go('#/settings/backups');
  await until(() => a.$('[data-act=bkrun]'), 'the backups');
  a.hub.role = 'viewer';
  a.hub.push('bye', {});
  await until(() => a.text('#view').includes('Only an admin can see backups'), 'the refusal');
  assert.equal(a.gateShown(), false);
});

for (const name of Object.keys(DIALOGS)) {
  test(`FR_AUTH_02 ARY96_I4 ARY96_I6 a revoked session closes ${name} and asks to sign in at once`, async (t) => {
    const a = await at(t, name);
    await typed(a, name);
    let setup;
    a.hub.routes['GET /api/v1/setup/status'] = () => new Promise((resolve) => (setup = () => resolve(new Response(JSON.stringify({ needs_setup: false, version: '1.0.0' })))));
    a.hub.signedIn = false;
    const asked = a.hub.calls.length, from = performance.now();
    a.hub.push('bye', {});
    await until(() => setup, 'the sign-out', 500);
    assert.ok(performance.now() - from < 500);
    assert.deepEqual(a.hub.calls.slice(asked).map((c) => c.key), ['GET /api/v1/stream', 'GET /api/v1/setup/status']);
    await until(() => !a.modalOpen(), 'the dialog closed before the sign-in page', 500);
    setup();
    await until(() => a.gateShown() && a.text('#gate').includes('Your session ended'), 'the sign-in page');
    assert.equal(a.text('#modal-scrim'), '');
    assert.equal(writes(a.hub).length, 0);
  });
}

test('FR_AUTH_02 ARY96_I6 a session that runs out, found by a request, asks to sign in', async (t) => {
  const a = await at(t, 'Edit host');
  await typed(a, 'Edit host');
  a.hub.signedIn = false;
  a.$('#he-save').click();
  await until(() => a.gateShown() && a.text('#gate').includes('Your session ended'), 'the sign-in page');
  assert.equal(a.modalOpen(), false);
});

test('FR_HUB_07 ARY96_I6 a revoked session is found again when the hub cannot be asked right after bye', async (t) => {
  const a = await at(t, 'Edit host');
  a.hub.down = true;
  a.hub.push('bye', {});
  await pause(100);
  a.hub.down = false;
  a.hub.signedIn = false;
  await until(() => a.gateShown(), 'the sign-in page');
});

for (const [name, { save, write }] of Object.entries(DIALOGS)) {
  test(`FR_UI_03 ARY96_I7 Save in ${name} with the hub out of reach keeps the form, says so and is not sent again`, async (t) => {
    const a = await at(t, name);
    const form = await typed(a, name);
    const sent = () => a.hub.calls.filter((c) => c.key === write).length;
    a.hub.down = true;
    a.$(save).click();
    await until(() => (a.text('#modal-scrim') + a.toasts()).includes('Could not reach the hub.'), 'the message');
    await pause(20);
    assert.equal(sent(), 1);
    assert.equal(a.$(save).disabled, false);
    assert.deepEqual(form.fields(), form.values);

    a.hub.cut();
    await pause(20);
    a.sleep(5000);
    await until(() => a.app.run('LIVE.state') === 'offline', 'offline');
    assert.equal(a.$(save).getAttribute('aria-disabled'), 'true');
    a.app.document.getElementById('toasts').textContent = '';
    a.$(save).click();
    await until(() => a.toasts().includes('Needs a connection. Reconnect first.'), 'the reason');

    a.hub.down = false;
    a.sleep(10000);
    await until(() => a.app.run('LIVE.state') === 'live', 'live again');
    await pause(300);
    assert.equal(sent(), 1);
    assert.equal(writes(a.hub).length, 1);
    assert.deepEqual(form.fields(), form.values);
    assert.equal(a.$(save).getAttribute('aria-disabled'), null);
  });
}

test('FR_UI_03 ARY96_I7 a held button on the page stays as quiet as before', async (t) => {
  const a = await at(t, 'Add host');
  a.hub.down = true;
  a.hub.cut();
  await pause(20);
  a.sleep(5000);
  await until(() => a.$('#top [data-act=addhost]')?.getAttribute('aria-disabled') === 'true', 'the held button');
  a.$('#top [data-act=addhost]').click();
  await pause(50);
  assert.equal(a.toasts(), '');
  assert.equal(a.modalOpen(), false);
});

test('FR_UI_02 ARY96_I5 a role that comes back while a dialog is open gives its buttons back', async (t) => {
  const a = await at(t, 'Edit host');
  const form = await typed(a, 'Edit host');
  a.hub.role = 'viewer';
  a.hub.push('bye', {});
  await until(() => a.app.run('TEAM.role') === 'viewer', 'the viewer role');
  await until(() => a.$('#he-save').getAttribute('aria-disabled'), 'the held button');
  a.hub.role = 'admin';
  a.hub.push('bye', {});
  await until(() => a.app.run('TEAM.role') === 'admin', 'the admin role');
  await pause(20);
  assert.equal(a.$('#modal-scrim [role=alert]'), null);
  assert.equal(a.$('#he-save').getAttribute('aria-disabled'), null);
  assert.equal(a.$('#he-delete').getAttribute('aria-disabled'), null);
  assert.deepEqual(form.fields(), form.values);
  a.$('#he-save').click();
  await until(() => !a.modalOpen(), 'the save');
  assert.equal(writes(a.hub).length, 1);
});

test('FR_UI_02 ARY96_I5 the reason a dialog is held is announced once, not at every repaint', async (t) => {
  const a = await at(t, 'Edit host');
  a.hub.role = 'viewer';
  a.app.run('ACT.hostedit(\'hst_web-1\')');
  await until(() => a.$('#he-save'), 'the form');
  a.hub.push('bye', {});
  await until(() => a.$('#modal-scrim [role=alert]'), 'the reason');
  const said = a.$('#modal-scrim [role=alert]').firstChild;
  a.app.run('render(); render()');
  assert.equal(a.$('#modal-scrim [role=alert]').firstChild, said);
});

test('FR_UI_03 ARY96_I7 a button held for a while stays held if the hub is still away when the wait ends', async (t) => {
  const a = await at(t, 'Edit host');
  await typed(a, 'Edit host');
  let answer;
  a.hub.routes['PATCH /api/v1/hosts/hst_web-1'] = () => new Promise((resolve) => (answer = () => resolve(problem(429, 'rate_limited', {}, { 'Retry-After': '1' }))));
  a.$('#he-save').click();
  await until(() => answer, 'the request');
  a.hub.down = true;
  a.hub.cut();
  await pause(20);
  a.sleep(5000);
  await until(() => a.$('#he-save').getAttribute('aria-disabled') === 'true', 'the hold of the outage');
  answer();
  await until(() => a.$('#he-save').dataset.held, 'the hold of the answer');
  await until(() => !a.$('#he-save').dataset.held, 'the end of the wait');
  assert.equal(a.app.run('LIVE.state'), 'offline');
  assert.equal(a.$('#he-save').getAttribute('aria-disabled'), 'true');
});

for (const [name, remove, keep] of [['Edit host', '#he-delete', '#he-keep'], ['Edit rule', '#re-delete', '#re-delete-keep'], ['Edit check', '#nc-delete', '#nc-delete-keep'], ['Edit channel', '#ch-delete', '#ch-delete-keep'], ['Edit window', '#mw-delete', '#mw-delete-keep'], ['Heartbeat', '#hb-remove', '#hb-remove-keep']]) {
  test(`FR_UI_02 ARY96_I5 ${name} comes back from its delete question without buttons for a viewer`, async (t) => {
    const a = await at(t, name);
    await typed(a, name);
    a.$(remove).click();
    await until(() => a.$(keep), 'the question');
    a.hub.role = 'viewer';
    a.hub.push('bye', {});
    await until(() => a.app.run('TEAM.role') === 'viewer', 'the viewer role');
    a.$(keep).click();
    assert.equal(a.$(DIALOGS[name].save).getAttribute('aria-disabled'), 'true');
  });
}

test('FR_HOST_02 ARY96_I5 the command of someone turned viewer is shown as revoked', async (t) => {
  const a = await at(t, 'Add host');
  a.app.run('ACT.addhost()');
  await until(() => a.$('#ah-create') && !a.$('#ah-create').disabled, 'the options');
  a.$('#ah-create').click();
  await until(() => a.$('#ah-code'), 'the command');
  a.hub.role = 'viewer';
  a.hub.routes['GET /api/v1/enrollment-tokens/tok_1'] = () => problem(403, 'forbidden');
  a.hub.push('bye', {});
  await until(() => a.text('#ah-wait').includes('This command was revoked'), 'the end of the wait');
  assert.equal(a.$('#ah-copy').hidden, true);
});

test('FR_AUTH_02 ARY96_I4 the palette and the More sheet of one account are not left open for the next', async (t) => {
  for (const [show, shown] of [['openCmdk()', 'cmdkOpen()'], ['openMobileSheet()', 'msheetOpen()']]) {
    const a = await at(t, 'Add host');
    a.app.run(show);
    a.hub.signedIn = false;
    a.hub.push('bye', {});
    await until(() => a.gateShown(), 'the sign-in page');
    assert.equal(a.app.run(shown), false);
    assert.equal(!!a.$('.app').inert, false);
  }
});

test('FR_ALERT_11 ARY96_I4 Save on a channel deleted meanwhile says so and closes', async (t) => {
  const a = await at(t, 'Edit channel');
  await typed(a, 'Edit channel');
  a.hub.routes['PATCH /api/v1/channels/chn_phone'] = () => problem(404, 'not_found');
  a.$('#ch-save').click();
  await until(() => a.toasts().includes('That channel was deleted meanwhile.'), 'the message');
  assert.equal(a.modalOpen(), false);
});

test('FR_UI_02 ARY96_I5 the page on screen is read again as soon as the role changes', async (t) => {
  const a = await at(t, 'Edit check', { role: 'viewer' });
  await until(() => a.$('.udet h2'), 'the check');
  const changes = () => a.hub.calls.filter((c) => c.key === 'GET /api/v1/audit-events').length;
  assert.equal(changes(), 0);
  a.hub.role = 'admin';
  a.hub.push('bye', {});
  await until(() => changes() > 0, 'the changes of the check', 4000);
});

test('FR_ALERT_11 ARY96_I4 the late answer about a deleted channel leaves the next dialog alone', async (t) => {
  const a = await at(t, 'Edit channel');
  await typed(a, 'Edit channel');
  let answer;
  a.hub.routes['PATCH /api/v1/channels/chn_phone'] = () => new Promise((resolve) => (answer = () => resolve(problem(404, 'not_found'))));
  a.$('#ch-save').click();
  await until(() => answer, 'the request');
  a.app.run('closeModal()');
  const next = await typed(a, 'New rule');
  answer();
  await until(() => a.toasts().includes('That channel was deleted meanwhile.'), 'the message');
  next.kept('after the late answer');
});

for (const [when, hold] of [['the hub is away', async (a) => {
  a.hub.down = true;
  a.hub.cut();
  await pause(20);
  a.sleep(5000);
}], ['the role is viewer', async (a) => {
  a.hub.role = 'viewer';
  a.hub.push('bye', {});
}]]) {
  test(`FR_UI_03 ARY96_I7 a held Save pressed again and again while ${when} shows one message`, async (t) => {
    const a = await at(t, 'Edit host');
    await typed(a, 'Edit host');
    await hold(a);
    await until(() => a.$('#he-save').getAttribute('aria-disabled') === 'true', 'the held button');
    for (let i = 0; i < 4; i++) a.$('#he-save').click();
    await a.app.settle();
    assert.equal(a.all('#toasts .toast:not([data-leave])').length, 1);
  });
}
