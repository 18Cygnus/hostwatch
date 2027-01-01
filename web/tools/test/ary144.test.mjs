import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { at, check, fakeHub, host } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const DAY = 86400000, HOUR = 3600000;
const resolved = (id, opened, done) => incident(id, { status: 'resolved', opened_at: at(-opened), resolved_at: at(-done), resolve_reason: 'recovered' });
const list = () => [
  incident('new'),
  incident('old', { opened_at: at(-2 * HOUR) }),
  resolved('a', 2 * DAY + HOUR, 2 * DAY),
  resolved('b', 3 * DAY, 3 * DAY - HOUR),
  resolved('c', 3 * DAY + HOUR, 2 * DAY),
  resolved('d', 4 * DAY + HOUR, 4 * DAY),
];

async function open(t, { phone = false, hash = '#/incidents', prepare } = {}) {
  const hub = withIncidents(fakeHub({ hosts: [host('web-1')] }), list());
  prepare?.(hub);
  const app = await release(t, hub);
  if (phone) app.window.matchMedia = (query) => ({ matches: query === '(max-width: 640px)', media: query, addEventListener() {}, removeEventListener() {} });
  app.window.Date = Date;
  app.$ = (selector) => app.document.querySelector(selector);
  app.all = (selector) => [...app.document.querySelectorAll(selector)];
  await until(() => app.$('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  return app;
}

const rows = (app) => app.all('.inbox .inc');
const times = (app) => rows(app).map((row) => row.querySelector('.t1').textContent.replace(/^[^·]*· /, ''));

test('FR_INC_07 ARY144_1 a phone list marks no row as the one that is open, a wider screen does', async (t) => {
  const phone = await open(t, { phone: true });
  await until(() => rows(phone).length === 2, 'the phone list');
  assert.equal(phone.all('.inbox .inc[aria-current]').length, 0);
  const wide = await open(t);
  await until(() => rows(wide).length === 2 && wide.$('.story h1'), 'the split view');
  assert.deepEqual(wide.all('.inbox .inc[aria-current]').map((row) => row.dataset.arg), ['inc_new']);
});

test('FR_INC_07 ARY144_2 a resolved row says when it was resolved and the opening the list is sorted by, also after the clock ticks', async (t) => {
  const app = await open(t, { phone: true });
  await until(() => rows(app).length === 2, 'the open tab');
  await app.click('.tabs [data-arg=resolved]');
  await until(() => rows(app).length === 4, 'the resolved tab');
  const want = ['2 d ago, opened 2 d ago', '2 d ago, opened 3 d ago', '2 d ago, opened 3 d ago', '4 d ago, opened 4 d ago'];
  assert.deepEqual(times(app), want);
  app.run('incClockTick()');
  assert.deepEqual(times(app), want);
});

test('FR_INC_08 ARY144_3 the resolved incidents of a check say both times too', async (t) => {
  const api = check('api');
  const app = await open(t, {
    hash: '#/uptime',
    prepare: (hub) => {
      hub.checks = [api];
      const of = (i) => Object.assign(i, { check: { id: api.id, name: api.name }, subject_type: 'check' });
      hub.incidents = [of(resolved('a', 2 * DAY + HOUR, 2 * DAY)), of(resolved('c', 3 * DAY + HOUR, HOUR))];
    },
  });
  await until(() => app.all('.u-inc').length === 2, 'the incidents of the check');
  assert.deepEqual(app.all('.u-inc span span').map((line) => line.textContent), ['Resolved · 2 d ago, opened 2 d ago', 'Resolved · 1 h ago, opened 3 d ago']);
});

test('FR_INC_07 ARY144_4 back from an incident on a phone, its row is pointed out for a second', async (t) => {
  const app = await open(t, { phone: true });
  await until(() => rows(app).length === 2, 'the phone list');
  assert.equal(app.all('.inc.was-open').length, 0);
  await app.go('#/incidents/inc_old');
  await until(() => app.$('.story h1'), 'the incident');
  await app.go('#/incidents');
  await until(() => !app.$('.split2.m-story'), 'the list again');
  assert.deepEqual(app.all('.inc.was-open').map((row) => row.dataset.arg), ['inc_old']);
  await new Promise((done) => setTimeout(done, 1100));
  app.run('render()');
  assert.equal(app.all('.inc.was-open').length, 0);
});
