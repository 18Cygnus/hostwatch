import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, fakeHub, host } from './fakehub.mjs';

const GB = 2 ** 30;
const disk = (mount, pct, total = 100 * GB, more = {}) => ({ mount, total_bytes: total, used_bytes: Math.round(total * pct / 100), used_pct: pct, full_in_seconds: null, ...more });
const external = (name, pct, total = 8 * GB) => disk(`/run/media/arya/${name}`, pct, total, { file_manager: true });
const laptop = () => [disk('/', 89.6, 370 * GB), disk('/boot/efi', 14, 300 * 2 ** 20), external('WD', 29, 932 * GB), external('WININSTALL', 99)];
const nas = (over = { backups: 92 }) => [disk('/', 19, 118 * GB), ...['backups', 'documents', 'downloads', 'media', 'music', 'photos', 'postgres', 'scratch', 'surveillance', 'timemachine', 'vm'].map((n, i) => disk(`/srv/${n}`, over[n] ?? 10 + i, (4096 - 99 * i) * GB))];

const server = (disks) => {
  const guarded = disks.filter((d) => !d.file_manager);
  const worst = guarded.reduce((a, b) => (b.used_pct > a.used_pct ? b : a), guarded[0]);
  return host('tuf', { latest: { ...host('x').latest, sampled_at: at(), disk_used_pct: worst?.used_pct ?? null, disk_used_bytes: worst?.used_bytes ?? null, disk_total_bytes: worst?.total_bytes ?? null, disk_worst_mount: worst?.mount ?? null, disks } });
};

const $ = (app, selector) => app.document.querySelector(selector);
const rows = (app) => [...app.document.querySelectorAll('.dk-box')];
const shown = (app) => rows(app).filter((r) => !r.hidden);
const names = (list) => list.map((r) => r.querySelector('b').textContent);
const checked = (app) => rows(app).filter((r) => r.getAttribute('aria-checked') === 'true').map((r) => r.dataset.arg);
const card = (app) => [...app.document.querySelectorAll('.cards .card')][2];
const said = (app) => [card(app).querySelector('.val').textContent, ...[...card(app).querySelector('.hint').querySelectorAll(':scope > span:not(.dk-pair), .dk-pair > span')].map((s) => s.textContent)];
const asked = (hub) => hub.calls.filter((c) => c.key.endsWith('/series'));
const mountAsked = (hub) => new URLSearchParams(asked(hub).at(-1)?.search).get('mount');
const row = (app, mount) => rows(app).find((r) => r.dataset.arg === mount);
const pcts = (app) => rows(app).map((r) => r.querySelector('.mono').textContent);
const titles = (app) => rows(app).map((r) => r.title);
const more = (app) => $(app, '.dk-more');
function room(app, perLine, anew = true) {
  Object.defineProperty(app.window.HTMLElement.prototype, 'offsetTop', { configurable: true, get() {
    return this.classList.contains('dk-box') ? Math.floor([...this.parentElement.children].filter((c) => !c.hidden).indexOf(this) / perLine) * 34 : 0;
  } });
  app.run(`${anew ? 'DISKS.key = null; ' : ''}foldDisks()`);
}

async function open(t, disks, { storage, metricSeries, others = [] } = {}) {
  const hub = fakeHub({ hosts: [server(disks), ...others] });
  hub.metricSeries = metricSeries;
  const app = await release(t, hub, { url: 'http://hub.test/#/overview/hst_tuf', storage });
  app.window.Date = Date;
  await until(() => card(app)?.querySelector('.val') && asked(hub).length, 'the host');
  return { hub, app };
}
const press = (app, key) => app.document.activeElement.dispatchEvent(new app.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
const report = (hub, disks) => {
  hub.hosts = [{ ...hub.hosts[0], latest: server(disks).latest }];
  hub.push('host.updated', { host_id: 'hst_tuf', status: 'ok', presence_state: 'online', latest: hub.hosts[0].latest });
};

for (const [name, disks] of [['one disk', [disk('/', 48, 160 * GB)]], ['one disk and the boot partitions under the limit', [disk('/', 48, 160 * GB), disk('/boot', 40, GB), disk('/boot/efi', 14, 300 * 2 ** 20)]]]) {
  test(`FR_METRIC_08 ARY118 a server with ${name} keeps the plain card`, async (t) => {
    const { hub, app } = await open(t, disks);
    assert.equal($(app, '.dk, .dk-card, .dk-cards'), null);
    assert.equal(card(app).querySelector('.val').textContent, '48%');
    assert.equal(card(app).querySelector('.hint').textContent, '/ · 76.8 of 160 GB');
    assert.equal(mountAsked(hub), null);
  });
}

test('FR_METRIC_08 ARY118 a server with one disk shows / also when /boot is fuller, with the history of /', async (t) => {
  const { hub, app } = await open(t, [disk('/', 48, 160 * GB), disk('/boot', 62, GB)]);
  assert.equal(card(app).textContent.trim(), 'Disk48%/ · 76.8 of 160 GB');
  assert.equal(mountAsked(hub), '/');
  assert.equal($(app, '.dk, .dk-card, .dk-cards'), null);
  report(hub, [disk('/', 50, 160 * GB), disk('/boot', 63, GB)]);
  await until(() => card(app).querySelector('.val').textContent === '50%', 'the new reading');
  assert.equal(card(app).querySelector('.hint').textContent, '/ · 80 of 160 GB');
  report(hub, [disk('/', 48, 160 * GB), disk('/boot', 91, GB)]);
  await until(() => card(app).querySelector('.dk-other'), 'the boot partition over the limit');
  assert.equal(card(app).querySelector('.dk-other').textContent, '/boot91%');
  assert.deepEqual(checked(app), ['/']);
});

test('FR_METRIC_06 ARY118 a paused server keeps the history of the disk its card showed', async (t) => {
  const { hub, app } = await open(t, [disk('/', 20), disk('/data', 70)]);
  assert.equal(mountAsked(hub), '/');
  const before = asked(hub).length;
  hub.hosts = [{ ...hub.hosts[0], status: 'paused', paused: true, paused_at: at() }];
  hub.push('host.updated', { host_id: 'hst_tuf', status: 'paused', edited: true, presence_state: 'online', latest: hub.hosts[0].latest });
  await until(() => card(app).querySelector('.hint').textContent === 'Paused', 'the paused server');
  await new Promise((done) => { setTimeout(done, 2500); });
  assert.deepEqual(asked(hub).slice(before).map((c) => new URLSearchParams(c.search).get('mount')).filter((m) => m !== '/'), []);
});

test('FR_METRIC_06 ARY118 a server that stops reporting keeps the history of the disk its card showed', async (t) => {
  const { hub, app } = await open(t, [disk('/', 20), disk('/data', 70)]);
  await until(() => asked(hub).length, 'the history');
  const before = asked(hub).length;
  hub.hosts = [{ ...hub.hosts[0], status: 'crit', status_reason: 'No heartbeat since 14:00', presence: { ...hub.hosts[0].presence, state: 'offline' }, latest: null }];
  hub.push('host.updated', { host_id: 'hst_tuf', status: 'crit', edited: true, presence_state: 'offline', latest: null });
  await until(() => card(app).querySelector('.val').textContent === '—', 'the silent server');
  await new Promise((done) => { setTimeout(done, 2500); });
  assert.deepEqual(asked(hub).slice(before).map((c) => new URLSearchParams(c.search).get('mount')).filter((m) => m !== '/'), []);
});

test('FR_METRIC_06 ARY118 a silent server with one disk left does not draw the disk that was picked and unplugged', async (t) => {
  const { hub, app } = await open(t, laptop());
  row(app, '/run/media/arya/WD').click();
  report(hub, laptop().slice(0, 2));
  await until(() => !rows(app).length && mountAsked(hub) === null, 'one disk is left');
  const before = asked(hub).length;
  hub.hosts = [{ ...hub.hosts[0], status: 'crit', status_reason: 'No heartbeat since 14:00', presence: { ...hub.hosts[0].presence, state: 'offline' } }];
  hub.push('host.updated', { host_id: 'hst_tuf', status: 'crit', edited: true, presence_state: 'offline', latest: hub.hosts[0].latest });
  await until(() => card(app).querySelector('.val').textContent === '—', 'the silent server');
  await new Promise((done) => { setTimeout(done, 2500); });
  assert.deepEqual(asked(hub).slice(before).map((c) => new URLSearchParams(c.search).get('mount')).filter((m) => m), []);
});

test('FR_UI_09 ARY118 the focus of an unplugged disk goes to the disk the card shows', async (t) => {
  const { hub, app } = await open(t, [disk('/', 48), disk('/data', 91), external('WD', 40)]);
  row(app, '/run/media/arya/WD').click();
  row(app, '/run/media/arya/WD').focus();
  report(hub, [disk('/', 48), disk('/data', 91)]);
  await until(() => rows(app).length === 2, 'the disk is gone');
  assert.deepEqual([app.document.activeElement.dataset.arg], checked(app));
});

test('FR_UI_09 ARY132 the focus of the last other disk goes to the bell of the disk card, not to the page', async (t) => {
  const { hub, app } = await open(t, [disk('/', 48), external('WD', 40)]);
  row(app, '/run/media/arya/WD').click();
  row(app, '/run/media/arya/WD').focus();
  report(hub, [disk('/', 48)]);
  await until(() => !rows(app).length, 'the list is gone');
  assert.equal(app.document.activeElement.dataset.act, 'diskbell');
});

test('FR_UI_09 ARY118 the keyboard stays in the list when the focused disk is unplugged', async (t) => {
  const { hub, app } = await open(t, laptop(), { others: [host('web-1')] });
  row(app, '/').focus();
  press(app, 'Home');
  assert.equal(app.document.activeElement.dataset.arg, '/run/media/arya/WD');
  report(hub, laptop().filter((d) => !d.mount.endsWith('/WD')));
  await until(() => rows(app).length === 3, 'the disk is gone');
  assert.equal(app.document.activeElement.getAttribute('role'), 'radio');
  press(app, 'ArrowDown');
  assert.equal(app.window.location.hash, '#/overview/hst_tuf');
});

test('FR_METRIC_08 ARY118 a browser without storage keeps the choice until the page is closed, and takes a disk back that returns', async (t) => {
  const { hub, app } = await open(t, laptop());
  app.run(`Storage.prototype.setItem = Storage.prototype.getItem = () => { throw new Error('denied'); }`);
  row(app, '/run/media/arya/WD').click();
  assert.deepEqual(checked(app), ['/run/media/arya/WD']);
  report(hub, laptop().filter((d) => !d.mount.endsWith('/WD')));
  await until(() => rows(app).length === 3, 'the disk is gone');
  assert.deepEqual(checked(app), ['/']);
  report(hub, laptop());
  await until(() => rows(app).length === 4, 'the disk is back');
  assert.deepEqual(checked(app), ['/run/media/arya/WD']);
});

test('FR_METRIC_08 ARY118 a boot partition over the limit counts as another disk', async (t) => {
  const { app } = await open(t, [disk('/', 48), disk('/boot', 96, GB)]);
  assert.deepEqual(names(rows(app)), ['/', '/boot']);
  assert.deepEqual(checked(app), ['/']);
  assert.equal(card(app).querySelector('.val').textContent, '48%');
  assert.equal(card(app).querySelector('.dk-other').textContent, '/boot96%');
});

test('FR_METRIC_08 ARY118 four disks in one row by size: the card shows /, the file manager ones are never yellow and say so', async (t) => {
  const { hub, app } = await open(t, laptop());
  assert.deepEqual(names(rows(app)), ['WD', '/', 'WININSTALL', '/boot/efi']);
  assert.equal($(app, '.cards + .dk'), $(app, '.dk'));
  assert.equal($(app, '.dk h3'), null);
  assert.deepEqual(checked(app), ['/']);
  assert.deepEqual(said(app), ['90%', '/', '331.5 of 370 GB']);
  assert.ok(card(app).querySelector('.val').classList.contains('warn'));
  assert.equal(card(app).querySelector('.dk-other'), null, 'a disk that alerts nobody is not called out');
  assert.equal(mountAsked(hub), '/');
  assert.deepEqual(pcts(app), ['29%', '90%', '99%', '14%']);
  assert.deepEqual(rows(app).map((r) => r.querySelector('i').style.width), ['29%', '90%', '99%', '14%']);
  assert.deepEqual(rows(app).map((r) => [!!r.querySelector('i.warn'), !!r.querySelector('.mono.warn')]), [[false, false], [true, true], [false, false], [false, false]]);
  assert.deepEqual(titles(app), ['/run/media/arya/WD · 270.3 of 932 GB · no alerts', '/ · 331.5 of 370 GB', '/run/media/arya/WININSTALL · 7.9 of 8 GB · no alerts', '/boot/efi · 42 of 300 MB']);
  assert.deepEqual(rows(app).map((r) => r.getAttribute('aria-label')), ['/run/media/arya/WD, 29% used, 270.3 of 932 GB, no alerts', '/, 90% used, 331.5 of 370 GB, over 85%', '/run/media/arya/WININSTALL, 99% used, 7.9 of 8 GB, no alerts', '/boot/efi, 14% used, 42 of 300 MB']);
  const sizes = rows(app).map((r) => Number(r.style.getPropertyValue('--g')));
  assert.deepEqual(sizes, sizes.toSorted((a, b) => b - a));
  assert.ok(sizes.at(-1) >= 1);
  assert.equal(more(app).hidden, true);
});

test('FR_METRIC_08 ARY118 one press on a box changes the card, the order stays, and the browser keeps the choice', async (t) => {
  const { hub, app } = await open(t, laptop());
  row(app, '/run/media/arya/WININSTALL').click();
  assert.deepEqual(said(app).slice(0, 3), ['99%', 'WININSTALL', '7.9 of 8 GB']);
  assert.match(said(app)[3], /^no alerts/);
  assert.equal(card(app).querySelector('.val').classList.contains('warn'), false);
  assert.deepEqual(names(rows(app)), ['WD', '/', 'WININSTALL', '/boot/efi']);
  assert.deepEqual(checked(app), ['/run/media/arya/WININSTALL']);
  assert.equal(app.window.localStorage.getItem('hw-disk-hst_tuf'), '/run/media/arya/WININSTALL');
  await until(() => mountAsked(hub) === '/run/media/arya/WININSTALL', 'the history of that disk');
  const again = await open(t, laptop(), { storage: { 'hw-disk-hst_tuf': '/run/media/arya/WD' } });
  assert.deepEqual(checked(again.app), ['/run/media/arya/WD']);
  assert.equal(mountAsked(again.hub), '/run/media/arya/WD');
});

test('FR_METRIC_08 ARY118 a disk without alerts says in the card how to get them', async (t) => {
  const { app } = await open(t, laptop());
  const link = () => card(app).querySelector('a');
  assert.equal(link(), null);
  row(app, '/run/media/arya/WD').click();
  assert.equal(link().textContent, 'Get alerts');
  assert.match(link().href, /docs\/deploy\/hub\.md#disks-opened-from-the-file-manager$/);
  assert.equal(link().target, '_blank');
  assert.match(link().rel, /noreferrer/);
  assert.match(link().title, /\/mnt.*\/etc\/fstab/);
  row(app, '/').click();
  assert.equal(link(), null);
  assert.equal($(app, '.dk-help'), null);
});

test('FR_METRIC_08 ARY118 a kept disk that is gone gives way to /, and without / to the fullest disk that alerts', async (t) => {
  const gone = await open(t, laptop(), { storage: { 'hw-disk-hst_tuf': '/run/media/arya/USB' } });
  assert.deepEqual(checked(gone.app), ['/']);
  const rootless = await open(t, [disk('/data', 20), disk('/mnt/nas', 60), external('USB', 99)]);
  assert.deepEqual(checked(rootless.app), ['/mnt/nas']);
});

test('FR_METRIC_08 ARY118 what does not fit in the row is folded into +N, the smallest first, never /, the chosen one or one over the limit', async (t) => {
  const { app } = await open(t, nas());
  assert.equal(rows(app).length, 12);
  assert.equal(shown(app).length, 12);
  room(app, 5);
  assert.deepEqual(names(shown(app)), ['/srv/backups', '/srv/documents', '/srv/downloads', '/srv/media', '/']);
  assert.equal(card(app).querySelector('.dk-other').textContent, '/srv/backups92%');
  assert.equal(more(app).hidden, false);
  assert.equal(more(app).textContent, '+7');
  assert.equal(more(app).getAttribute('aria-expanded'), 'false');
  assert.equal(more(app).getAttribute('aria-label'), 'Show 7 more disks');
  assert.equal($(app, '.dk').classList.contains('wrapped'), false);
  more(app).click();
  assert.equal(shown(app).length, 12);
  assert.equal($(app, '.dk').classList.contains('wrapped'), true, 'the last line of a wrapped row is not stretched');
  assert.equal(more(app).textContent, 'Fewer');
  assert.equal(more(app).getAttribute('aria-expanded'), 'true');
  assert.equal(more(app).getAttribute('aria-label'), 'Show fewer disks');
  row(app, '/srv/vm').click();
  more(app).click();
  assert.deepEqual(names(shown(app)), ['/srv/backups', '/srv/documents', '/srv/downloads', '/', '/srv/vm'].sort((a, b) => names(rows(app)).indexOf(a) - names(rows(app)).indexOf(b)));
  assert.equal(more(app).textContent, '+7');
});

test('FR_METRIC_08 ARY118 a large disk that came last is not folded before a small one', async (t) => {
  const { hub, app } = await open(t, nas());
  room(app, 5);
  report(hub, [...nas(), disk('/huge', 10, 9000 * GB)]);
  await until(() => rows(app).length === 13, 'the new disk');
  assert.deepEqual(names(shown(app)), ['/srv/backups', '/srv/documents', '/srv/downloads', '/', '/huge']);
});

const sized = (over = {}) => [['/a', 20, 100], ['/b', 40, 800], ['/c', 70, 400], ['/d', 50, 200]].map(([mount, pct, size]) => disk(mount, over[mount] ?? pct, size * GB)).concat(external('X', over.X ?? 99));
const order = (app) => rows(app).map((r) => r.dataset.arg.split('/').at(-1)).join(' ');
const pctOf = (app, mount) => row(app, mount).querySelector('.mono').textContent;

test('FR_UI_03 ARY118 the boxes go from the largest disk down, stay while the page is open, and a new disk is the last', async (t) => {
  const { hub, app } = await open(t, sized(), { others: [host('web-1')] });
  assert.equal(order(app), 'b c d a X');
  report(hub, sized({ '/a': 95 }));
  await until(() => pctOf(app, '/a') === '95%', 'the new reading');
  assert.equal(order(app), 'b c d a X', 'a disk over the limit stays where it is');
  assert.ok(row(app, '/a').querySelector('i.warn'));
  report(hub, [...sized(), disk('/huge', 10, 5000 * GB), disk('/tiny', 10, GB)]);
  await until(() => rows(app).length === 7, 'two new disks');
  assert.equal(order(app), 'b c d a X huge tiny');
  report(hub, sized().filter((d) => d.mount !== '/c'));
  await until(() => rows(app).length === 4, 'the disk is gone');
  report(hub, [...sized(), disk('/huge', 10, 5000 * GB)]);
  await until(() => rows(app).length === 6, 'the disk is back');
  assert.equal(order(app), 'b c d a X huge', 'a disk that comes back has its place');
  await app.go('#/overview/hst_web-1');
  await app.go('#/overview/hst_tuf');
  assert.equal(order(app), 'huge b c d a X', 'another server and back');
});

test('FR_METRIC_08 ARY118 a row that no longer fits folds again, and one that fits whole has no Fewer', async (t) => {
  const { app } = await open(t, nas());
  room(app, 5);
  more(app).click();
  room(app, 12);
  assert.equal(shown(app).length, 12);
  assert.equal(more(app).hidden, true, 'nothing to close');
  app.run('render()');
  assert.equal(more(app).hidden, true, 'nor after the next render');
  assert.equal($(app, '.dk').classList.contains('wrapped'), false);
  more(app).click();
  assert.equal(more(app).hidden, true);
  room(app, 5);
  const before = names(shown(app));
  room(app, 3, false);
  assert.equal(shown(app).length, 3, 'wider letters');
  assert.equal(before.length, 5);
});

test('FR_UI_09 ARY118 +N keeps the focus when the room changes, and gives it to the chosen disk when it goes', async (t) => {
  const { app } = await open(t, nas());
  room(app, 5);
  more(app).focus();
  const kept = more(app);
  room(app, 3);
  assert.equal(app.document.activeElement, kept);
  room(app, 12);
  assert.deepEqual([app.document.activeElement.dataset.arg], checked(app));
});

test('FR_UI_03 ARY118 a pick or a reading folds nothing anew', async (t) => {
  const { hub, app } = await open(t, nas());
  room(app, 5);
  more(app).click();
  row(app, '/srv/vm').click();
  more(app).click();
  const before = names(shown(app));
  assert.ok(before.includes('/srv/vm'));
  row(app, '/srv/backups').click();
  assert.deepEqual(names(shown(app)), before, 'the disk that was picked before stays in sight');
  report(hub, nas({ backups: 93 }));
  await until(() => pctOf(app, '/srv/backups') === '93%', 'the new reading');
  assert.deepEqual(names(shown(app)), before);
});

test('FR_METRIC_08 ARY118 the choice and the open row belong to one server', async (t) => {
  const { app } = await open(t, nas(), { others: [{ ...server(nas()), id: 'hst_other', name: 'other' }] });
  room(app, 5);
  more(app).click();
  row(app, '/srv/music').click();
  await app.go('#/overview/hst_other');
  assert.deepEqual(checked(app), ['/']);
  assert.equal(more(app).textContent, '+7');
  await app.go('#/overview/hst_tuf');
  assert.deepEqual(checked(app), ['/srv/music']);
});

test('FR_METRIC_08 ARY118 a folded disk that crosses the limit is in sight at once, also while the focus stays on the box that was pressed', async (t) => {
  const { hub, app } = await open(t, nas());
  room(app, 5);
  row(app, '/srv/backups').click();
  row(app, '/srv/backups').focus();
  assert.ok(row(app, '/srv/music').hidden);
  report(hub, nas({ backups: 92, music: 93 }));
  await until(() => pctOf(app, '/srv/music') === '93%' && !row(app, '/srv/music').hidden, 'the full disk in sight');
  assert.deepEqual(names(shown(app)), ['/srv/backups', '/srv/documents', '/srv/downloads', '/srv/music', '/']);
  assert.equal(app.document.activeElement.dataset.arg, '/srv/backups');
});

test('FR_METRIC_08 ARY118 several other disks over the limit are counted in the corner, and none of them is folded away', async (t) => {
  const over = { backups: 92, documents: 85, downloads: 99, media: 88, music: 90, photos: 86 };
  const { app } = await open(t, nas(over));
  room(app, 5);
  assert.equal(card(app).querySelector('.dk-other').textContent, '6 over 85%');
  assert.deepEqual(names(shown(app)), ['/srv/backups', '/srv/documents', '/srv/downloads', '/srv/media', '/srv/music', '/srv/photos', '/']);
  row(app, '/srv/media').click();
  assert.equal(card(app).querySelector('.dk-other').textContent, '5 over 85%');
});

test('FR_UI_09 ARY118 the disks are one radio group: arrows pick and move focus, and the host stays', async (t) => {
  const { app } = await open(t, laptop(), { others: [host('web-1')] });
  assert.deepEqual(rows(app).map((r) => r.tabIndex), [-1, 0, -1, -1]);
  assert.equal($(app, '.dk [role=radiogroup]').getAttribute('aria-label'), 'Disk shown in the card');
  row(app, '/').focus();
  for (const [key, mount] of [['ArrowDown', '/run/media/arya/WININSTALL'], ['ArrowRight', '/boot/efi'], ['ArrowDown', '/run/media/arya/WD'], ['ArrowUp', '/boot/efi'], ['Home', '/run/media/arya/WD'], ['ArrowLeft', '/boot/efi'], ['Home', '/run/media/arya/WD'], ['End', '/boot/efi']]) {
    press(app, key);
    assert.deepEqual(checked(app), [mount], key);
    assert.equal(app.document.activeElement.dataset.arg, mount, key);
    assert.equal(app.document.activeElement.tabIndex, 0, key);
  }
  assert.equal(app.window.location.hash, '#/overview/hst_tuf');
});

test('FR_UI_09 ARY118 the arrows pass over folded disks', async (t) => {
  const { app } = await open(t, nas());
  room(app, 5);
  row(app, '/').focus();
  press(app, 'ArrowLeft');
  assert.deepEqual(checked(app), ['/srv/media']);
});

test('FR_UI_03 ARY118 a new reading changes the card and the boxes where they are', async (t) => {
  const { hub, app } = await open(t, laptop());
  const kept = rows(app)[0], value = card(app).querySelector('.val .dr');
  report(hub, [disk('/', 93, 370 * GB), disk('/boot/efi', 15, 300 * 2 ** 20), external('WD', 40, 932 * GB), external('WININSTALL', 99)]);
  await until(() => pcts(app)[3] === '15%', 'the new reading');
  assert.equal(rows(app)[0], kept, 'the row was not built again');
  assert.equal(card(app).querySelector('.val .dr'), value);
  assert.deepEqual(pcts(app), ['40%', '93%', '99%', '15%']);
  assert.equal(rows(app)[0].querySelector('i').style.width, '40%');
  assert.equal(rows(app)[0].title, '/run/media/arya/WD · 372.8 of 932 GB · no alerts');
  assert.equal(rows(app)[1].getAttribute('aria-label'), '/, 93% used, 344.1 of 370 GB, over 85%');
  assert.deepEqual(said(app).slice(1), ['/', '344.1 of 370 GB']);
});

test('FR_UI_03 ARY118 the disk in the corner follows its reading', async (t) => {
  const { hub, app } = await open(t, nas());
  const corner = () => card(app).querySelector('.dk-other').textContent;
  report(hub, nas({ backups: 97 }));
  await until(() => corner() === '/srv/backups97%', 'the new reading in the corner');
  report(hub, nas({ backups: 97, vm: 86 }));
  await until(() => corner() === '2 over 85%', 'a second disk over');
});

test('FR_UI_03 ARY118 without / the card follows the fullest disk, name and history with it', async (t) => {
  const { hub, app } = await open(t, [disk('/data', 60), disk('/mnt/nas', 50)]);
  assert.deepEqual(said(app), ['60%', '/data', '60 of 100 GB']);
  report(hub, [disk('/data', 60), disk('/mnt/nas', 70)]);
  await until(() => said(app)[0] === '70%', 'the other disk is now the fullest');
  assert.deepEqual(said(app), ['70%', '/mnt/nas', '70 of 100 GB']);
  assert.deepEqual(checked(app), ['/mnt/nas']);
  await until(() => mountAsked(hub) === '/mnt/nas', 'its history');
});

test('FR_METRIC_08 ARY118 the forecast on the card does not speak for a file manager disk that is not shown', async (t) => {
  const disks = laptop();
  disks[3].full_in_seconds = 0;
  disks[0].full_in_seconds = 3 * 86400;
  const { app } = await open(t, disks);
  assert.deepEqual(said(app), ['90%', '/', '331.5 of 370 GB', 'full in ~3 days']);
  row(app, '/run/media/arya/WININSTALL').click();
  assert.deepEqual(said(app), ['99%', 'WININSTALL', '7.9 of 8 GB', 'no alerts · almost no space left']);
  assert.equal(card(app).querySelector('.dk-hint a').textContent, 'no alerts');
  row(app, '/boot/efi').click();
  assert.deepEqual(said(app), ['14%', '/boot/efi', '42 of 300 MB', '/ full in ~3 days']);
});

test('FR_METRIC_06 ARY118 the card draws the history of the shown disk and says where it begins', async (t) => {
  const from = { '/': 0, '/run/media/arya/WD': 50, '/boot/efi': 96, '/run/media/arya/WININSTALL': 1 };
  let hub;
  const metricSeries = (id, metric, points) => Array.from({ length: points }, (_, i) => (metric === 'disk_used_pct' && i < from[mountAsked(hub)] ? null : 40));
  const opened = await open(t, laptop(), { metricSeries });
  hub = opened.hub;
  const { app } = opened;
  const since = () => card(app).querySelector('.dk-since').textContent;
  await until(() => card(app).querySelector('[data-m="spark-Disk-/-line"]')?.getAttribute('d'), 'the line');
  assert.equal(since(), '');
  row(app, '/run/media/arya/WD').click();
  await until(() => /^No data before \d\d:\d\d$/.test(since()), 'where the data begins');
  row(app, '/boot/efi').click();
  await until(() => since() === 'No history yet', 'an empty history');
  assert.equal(card(app).querySelector('[data-m="spark-Disk-/boot/efi-line"]').getAttribute('d'), '');
  row(app, '/run/media/arya/WININSTALL').click();
  await until(() => mountAsked(hub) === '/run/media/arya/WININSTALL' && card(app).querySelector('[data-m$="WININSTALL-line"]').getAttribute('d'), 'a line');
  assert.equal(since(), '', 'one missing bucket is not worth a word');
  row(app, '/').click();
  assert.ok(card(app).querySelector('[data-m="spark-Disk-/-line"]').getAttribute('d'), 'a history read before is shown at once');
});

test('FR_METRIC_06 ARY118 the history of one disk is never drawn for another, also when its read fails', async (t) => {
  const odd = '/srv/a disk&mount=x#1';
  const { hub, app } = await open(t, [disk('/', 40), disk(odd, 70)], { metricSeries: (id, metric, points) => Array.from({ length: points }, () => 40) });
  const line = () => card(app).querySelector('[data-m$="-line"]').getAttribute('d');
  await until(line, 'the line of /');
  let refused = 0;
  hub.routes['GET /api/v1/hosts/hst_tuf/series'] = () => {
    refused += 1;
    return new Response('{}', { status: 500, headers: { 'Content-Type': 'application/problem+json' } });
  };
  row(app, odd).click();
  assert.equal(line(), '', 'the line of / under the name of another disk');
  await until(() => refused, 'the refused read');
  assert.equal(mountAsked(hub), odd);
  delete hub.routes['GET /api/v1/hosts/hst_tuf/series'];
  const before = asked(hub).length;
  hub.push('check.updated', { check_id: 'chk_new', status: 'ok' });
  await until(() => asked(hub).length > before && line(), 'the history of the chosen disk');
  assert.equal(mountAsked(hub), odd);
});

test('FR_UI_03 ARY118 the card of a server with one disk turns yellow with its reading', async (t) => {
  const { hub, app } = await open(t, [disk('/', 80)]);
  const value = () => card(app).querySelector('.val');
  assert.equal(value().classList.contains('warn'), false);
  report(hub, [disk('/', 90)]);
  await until(() => value().textContent === '90%', 'the new reading');
  assert.equal(value().classList.contains('warn'), true);
});

test('FR_ALERT_15 ARY118 the rule preview names no file manager disk', async (t) => {
  const { hub, app } = await open(t, [disk('/', 95), external('WD', 99), disk('/data', 10)]);
  hub.routes['POST /api/v1/alert-rules/preview'] = () => new Response(JSON.stringify({ firing_now: [{ host: { id: 'hst_tuf', name: 'tuf' }, value: 95 }], no_hosts_in_scope: false }), { headers: { 'Content-Type': 'application/json' } });
  const hint = () => app.run(`(box => (setHTML(box, fireHTML('disk', {type: 'all', id: null}, 90, 'Fires right now on').text), box.textContent))(document.createElement('div'))`);
  await until(() => hint().startsWith('Fires right now on'), 'the preview');
  assert.equal(hint(), 'Fires right now on tuf (95%).');
});

test('FR_INC_02 ARY118 an incident closed for a file manager disk says why', async (t) => {
  const { app } = await open(t, laptop());
  const why = 'hostwatch does not alert about disks opened from the file manager.';
  assert.equal(app.run(`closedText({resolve_reason: 'out_of_scope', lede: '${why}', rule: {kind: 'metric_threshold'}})`), `Closed because ${why}`);
  assert.equal(app.run(`closedText({resolve_reason: 'out_of_scope', lede: '/ on tuf is above 90% used.', rule: {kind: 'metric_threshold'}})`), 'Closed because the alert rule no longer covers it.');
  assert.equal(app.run(`saysItself({status: 'resolved', lede: '${why}'})`), true);
});
