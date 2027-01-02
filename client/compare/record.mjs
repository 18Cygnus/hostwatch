import { FixedDate, clock } from './clock.mjs';
import assert from 'node:assert/strict';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { boot } from '../../web/tools/test/harness.mjs';
import { build, readAddress } from '../../web/tools/play/panel.mjs';
import { STATES } from '../../web/tools/play/states.mjs';
import { enroll, report, tick } from '../../web/tools/play/world.mjs';
import { operationOf, operations, repo } from './contract.mjs';
import { ORIGIN, SHOWN, ZONE, matching, seeded } from './shared.mjs';

const ALWAYS = ['getMe', 'getHubStatus', 'getHubSettings', 'listHosts', 'listEvents', 'listIncidents', 'getIncidentCounts', 'listChecks', 'listSilences', 'listMaintenanceWindows'];
const IDLE_MS = 300;
const list = operations();
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function record(state, entry) {
  clock.offset = 0;
  Math.random = seeded();
  const { hub, path: pathname, hash } = build(readAddress(`?state=${state}`, ''), ORIGIN);
  const phases = [], steps = [], cleanups = [];
  let busy = 0, last = 0;
  const open = () => phases.push({ time: '', down: false, cut: false, answers: [], events: [] });
  const moved = () => { last = performance.now(); };

  const heard = async (stream) => {
    let text = '';
    for await (const chunk of stream.pipeThrough(new TextDecoderStream())) {
      const frames = (text + chunk).split('\n\n');
      text = frames.pop();
      for (const frame of frames) {
        const { id, event, data } = Object.fromEntries(frame.split('\n').map((line) => line.split(/: (.*)/s)));
        const { events } = phases.at(-1);
        if (event && !(event === 'hello' && events.some((e) => e.event === 'hello'))) events.push({ id, event, data: JSON.parse(data) });
        moved();
      }
    }
  };
  const answer = hub.fetch;
  hub.fetch = async (url, init = {}) => {
    const phase = phases.at(-1), method = init.method ?? 'GET', at = new URL(url, ORIGIN);
    busy++;
    try {
      const response = await answer(url, init);
      if (at.pathname === '/api/v1/stream' && response.ok) {
        const [mine, theirs] = response.body.tee();
        heard(mine).catch(() => {});
        return new Response(theirs, { headers: response.headers });
      }
      const text = await response.clone().text(), type = response.headers.get('content-type');
      const made = {
        operation: operationOf(list, method, at.pathname)?.id ?? null, method, path: at.pathname, query: at.search,
        sent: init.body ? JSON.parse(init.body) : null, status: response.status, type, body: /json/.test(type ?? '') ? JSON.parse(text) : text || null,
      };
      const before = phase.answers.findLast((a) => a.method === method && a.path === made.path && a.query === made.query);
      if (JSON.stringify(before) !== JSON.stringify(made)) phase.answers.push(made);
      return response;
    } finally {
      busy--;
      moved();
    }
  };
  const cut = hub.cut;
  hub.cut = () => { phases.at(-1).cut = true; cut(); };

  open();
  const app = await boot({ after: (f) => cleanups.push(f) }, { build: 'release', url: `${ORIGIN}${pathname}?state=${state}${hash}`, globals: { Date: FixedDate, Math: Object.assign(Object.create(Math), { random: seeded() }), fetch: (url, init) => hub.fetch(url, init), TextDecoder, Response } });
  const doc = app.document;
  const settle = async () => {
    moved();
    while (busy || performance.now() - last < IDLE_MS) await wait(20);
  };
  const until = async (check, what) => {
    const end = performance.now() + 8000;
    for (let found; !(found = check()); await wait(10)) assert.ok(performance.now() < end, `${state}: no ${what}`);
    return check();
  };
  const close = async () => {
    await settle();
    const phase = phases.at(-1);
    if (hub.signedIn && !hub.down && !hub.needsSetup) {
      for (const id of ALWAYS) {
        if (!phase.answers.some((a) => a.operation === id)) await hub.fetch(list.find((o) => o.id === id).path);
      }
    }
    for (const { operation, method, path: asked } of phase.answers) assert.ok(operation, `${state}: the contract does not have ${method} ${asked}`);
    phase.answers.sort((a, b) => `${a.path}${a.query} ${a.method}`.localeCompare(`${b.path}${b.query} ${b.method}`, 'en'));
    phase.time = new Date().toISOString();
    phase.down = hub.down;
    phase.rows = doc.getElementById('gate').hidden ? JSON.parse(app.run('JSON.stringify({ hosts: HOSTS, events: RECENT, incidents: INC })')) : null;
  };
  const jump = (ms) => {
    clock.offset += ms;
    if (!hub.down) tick(hub);
  };

  for (const [kind, what, value] of entry.then ?? []) {
    if (kind === 'do') {
      await close();
      steps.push({ do: 'phase', index: open() - 1 });
      what({ doc, hub, jump, enroll, report });
      continue;
    }
    const element = await until(() => { const found = doc.querySelector(what); return found && !found.disabled && found; }, what);
    steps.push({ do: kind, selector: what, ...kind === 'type' && { value } });
    if (kind === 'type') {
      element.value = value;
      element.dispatchEvent(new app.window.Event('input', { bubbles: true }));
    } else if (kind === 'click') element.click();
  }
  const shown = () => SHOWN.map((s) => doc.querySelector(s)?.textContent ?? '').join(' ').replace(/\s+/g, ' ');
  if (entry.shows) await until(() => entry.shows.test(shown()), `text ${entry.shows}`);
  await close();
  try { app.run('STORE.stream.stop()'); } catch {}
  cut();
  cleanups.forEach((f) => f());
  return {
    format: 1, state, label: entry.label, shows: entry.shows ? { source: entry.shows.source, flags: entry.shows.flags } : null,
    timezone: ZONE, address: { path: pathname, hash }, steps, phases,
  };
}

const out = process.argv[3] ?? path.join(repo, 'client/target/states');
mkdirSync(out, { recursive: true });
const wanted = matching(process.argv[2]);
const states = Object.entries(STATES).flatMap(([screen, entries]) => Object.entries(entries).map(([id, entry]) => [`${screen}.${id}`, entry])).filter(([state]) => wanted.test(state));
assert.ok(states.length, `no state matches ${process.argv[2]}`);
for (const [state, entry] of states) writeFileSync(path.join(out, `${state}.json`), `${JSON.stringify(await record(state, entry), null, 1)}\n`);
console.log(`${states.length} states in ${out}`);
process.exit(0);
