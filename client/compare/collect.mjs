import { writeFileSync } from 'node:fs';
import { boot } from '../../web/tools/test/harness.mjs';
import { attach, build, createClock, readAddress, wire } from '../../web/tools/play/panel.mjs';
import { BANNERS, FLOW, STATES } from '../../web/tools/play/states.mjs';
import { SHOWN } from './shared.mjs';

const cleanups = [];
const t = { after: (f) => cleanups.push(f) };
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const real = Date.now, started = real(), noon = Date.parse(`${new Date(started).toISOString().slice(0, 10)}T07:00:00Z`);
Date.now = () => noon + real() - started;
async function one(search, hash, shows) {
  const at = readAddress(search, hash);
  const world = build(at, 'http://play.test');
  const network = wire(world, at);
  const calls = new Set();
  const answer = world.hub.fetch;
  world.hub.fetch = (url, init = {}) => { calls.add(`${init.method ?? 'GET'} ${new URL(url, 'http://p').pathname}`); return answer(url, init); };
  const app = await boot(t, { build: 'release', url: `http://play.test${world.path}${search}${world.hash}`, globals: { fetch: network.fetch, TextDecoder, Response } });
  const clock = createClock([app.window.Date, Date]);
  const control = attach(app.window, { world, network, at, clock, go: () => {}, tickMs: 0 });
  let error = '';
  try { await Promise.race([control.ready, wait(8000).then(() => { throw new Error('ready timeout'); })]); } catch (e) { error = String(e.message ?? e); }
  const doc = app.document;
  const seen = () => SHOWN.map((s) => doc.querySelector(s)?.textContent ?? '').join(' ').replace(/\s+/g, ' ');
  const end = real() + 4000;
  while (shows && !shows.test(seen()) && real() < end) await wait(15);
  await wait(40);
  const roots = ['#side', '#top', '.statusbar', ...SHOWN].map((s) => doc.querySelector(s)).filter(Boolean);
  const acts = new Set();
  for (const r of roots) for (const el of [r, ...r.querySelectorAll('*')]) {
    if (el.closest('.play')) continue;
    if (el.dataset.act) acts.add(el.dataset.act);
  }
  const out = { ok: !shows || shows.test(seen()), error, acts: [...acts].sort(), calls: [...calls].sort() };
  out.more = {};
  if (search === '?state=overview.mixed') {
    out.more.acts = app.run('Object.keys(ACT)');
    out.more.palette = app.run('buildCmdkCatalog().map(x => [x.id, x.group, x.title, x.need ?? ""])');
    out.more.settings = app.run('SETTINGS'); out.more.sections = app.run('SECTIONS_ = Object.values(SECTIONS).flat().map(([k]) => k)');
    out.more.gates = app.run('GATE_TITLES'); out.more.fields = app.run('Object.keys(HUB_FIELDS)'); out.more.pending = app.run('[...PENDING]');
  }
  control.stop();
  try { app.run('STORE.stream.stop()'); } catch {}
  world.hub.cut(); clock.restore(); app.window.close();
  return out;
}
const result = { states: {}, banners: {}, flow: {}, conn: {}, roles: {} };
for (const [s, all] of Object.entries(STATES)) for (const [id, e] of Object.entries(all)) { result.states[`${s}.${id}`] = { label: e.label, ...(await one(`?state=${s}.${id}`, '', e.shows)) }; }
for (const [id, b] of Object.entries(BANNERS)) result.banners[id] = { label: b.label, ...(await one(`?banner=${id}`, '#/overview', b.shows)) };
for (const f of FLOW) result.flow[f.id] = { label: f.title, ...(await one(`?step=${f.id}`, '', null)) };
for (const c of ['loading', 'stale', 'polling', 'offline']) result.conn[c] = await one(`?conn=${c}`, '#/overview', null);
for (const h of ['#/overview', '#/incidents', '#/uptime', '#/alerts', '#/settings']) result.roles[h] = await one('?as=viewer', h, null);
writeFileSync(process.argv[2], JSON.stringify(result, null, 1));
process.exit(0);
