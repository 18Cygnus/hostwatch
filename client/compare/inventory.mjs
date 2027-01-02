import { readFileSync, readdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import * as map from './map.mjs';
import { operationOf, operations, repo as here } from './contract.mjs';

const [repo = here, collectedFile = path.join(here, 'client/target/collected.json'), out = path.join(here, 'client/target/inventory.md')] = process.argv.slice(2);
const web = path.join(repo, 'web'), js = path.join(web, 'static/js');
const { STATES, BANNERS, FLOW } = await import(pathToFileURL(path.join(web, 'tools/play/states.mjs')));
const files = Object.fromEntries([...readdirSync(js).filter((n) => n.endsWith('.js')), ...readdirSync(path.join(js, 'api')).filter((n) => n.endsWith('.js')).map((n) => `api/${n}`)].map((n) => [n, readFileSync(path.join(js, n), 'utf8')]));
const all = Object.values(files).join('\n');
const collected = JSON.parse(readFileSync(collectedFile, 'utf8')), runs = Object.values(collected).flatMap((group) => Object.values(group));
const facts = collected.states['overview.mixed'].more;
const problems = [], rows = [];

function section(name, found, homeOf, known = []) {
  for (const item of found) {
    const home = homeOf(item);
    if (!home) problems.push(`${name}: ${item} has no package`);
    else if (!map.PACKAGES[home] && !map.LEFT[home]) problems.push(`${name}: ${item} names the unknown package ${home}`);
    else rows.push([name, item, home]);
  }
  for (const item of known) if (!found.includes(item)) problems.push(`${name}: the map has ${item}, the web no longer does`);
}
const keysOf = (source) => [...source.matchAll(/^ {2}(?:async )?([a-z0-9]+)(?:\(|:|,)/gm)].map((m) => m[1]);
const overriding = [...all.matchAll(/of Object\.entries\((?:(\w+)|\{)/g)].map((m) => m[1]).filter(Boolean);
const bodies = [...all.matchAll(/^(?:const (\w+) = |Object\.assign\(ACT, |for \(const \[name, hub\] of Object\.entries\()\{\n([\s\S]*?)\n\}/gm)].filter((m) => !m[1] || m[1] === 'ACT' || overriding.includes(m[1]));
const staticActs = [...new Set([...bodies.flatMap((m) => keysOf(m[2])), ...[...all.matchAll(/^ACT\.([a-z]+) =/gm)].map((m) => m[1])])].sort();
const runtimeActs = [...facts.acts].sort();
if (String(staticActs) !== String(runtimeActs)) problems.push(`acts: the source and the running app differ: ${[...new Set([...staticActs, ...runtimeActs])].filter((a) => staticActs.includes(a) !== runtimeActs.includes(a))}`);
const written = [...new Set([...(all + readFileSync(path.join(web, 'static/index.html'), 'utf8')).matchAll(/data-act="?([a-z0-9]+)/g)].map((m) => m[1]))];
const drawn = [...new Set(runs.flatMap((run) => run.acts))];
for (const act of new Set([...written, ...drawn])) if (!runtimeActs.includes(act) && !map.DEMO_DRAWN.includes(act)) problems.push(`acts: data-act=${act} is drawn but does nothing`);

const routed = /S\.route = \[([^\]]+)\]\.includes/.exec(files['04-state-routing.js'])[1].match(/\w+/g);
section('route', [...routed, 'host'], (r) => map.ROUTES[r], Object.keys(map.ROUTES));
section('settings page', Object.keys(facts.settings), (r) => map.SETTINGS[r], Object.keys(map.SETTINGS));
section('page without an account', Object.keys(facts.gates), (r) => map.GATES[r], Object.keys(map.GATES));
section('act', runtimeActs, (a) => map.ACTS[a], Object.keys(map.ACTS));
const states = Object.entries(STATES).flatMap(([screen, entries]) => Object.keys(entries).map((id) => `${screen}.${id}`));
section('state', states, (s) => map.STATE[s] ?? map.STATES[s.split('.')[0]], Object.keys(map.STATE));
const typed = [...all.matchAll(/\.key(?:\.toLowerCase\(\))? === '([^' ])'|\[([^\]]+)\]\.includes\(e\.key\)/g)].flatMap((m) => m[1] ?? [...m[2].matchAll(/'([^' ])'/g)].map((k) => k[1]));
section('shortcut', [...new Set(typed.map((key) => key.toLowerCase()))], (key) => map.SHORTCUTS[key], Object.keys(map.SHORTCUTS));
section('banner', Object.keys(BANNERS), () => map.BANNERS);
section('first-run step', FLOW.map((f) => f.id), (f) => map.FLOW[f] ?? map.FLOW.default);
section('connection', Object.keys(collected.conn), () => map.CONNECTIONS);
section('palette', [...files['22-instant-command-palette.js'].matchAll(/\bid: ?(?:'([a-z]+:[a-z]*)'|`([a-z]+:))/g)].map((m) => m[1] ?? m[2]), () => map.PALETTE);
section('hub field', facts.fields, (f) => map.FIELDS[f] ?? map.FIELDS.default);
section('file', Object.keys(files), (f) => map.FILES[f], Object.keys(map.FILES));
for (const [file, source] of Object.entries(files)) {
  const count = [...source.matchAll(/\btoast\(/g)].length, kept = map.TOASTS[file] ?? 0;
  if (count !== kept) problems.push(`toasts: ${file} has ${count}, the map has ${kept}`);
  if (count) rows.push(['toast calls', `${file} × ${count}`, map.FILES[file]]);
}
const titles = new Set();
for (const m of all.matchAll(/(?:sheet|askToRevoke|openNamed|openRemove)\((?:\{title: )?(?:(\w+) \? '([^']+)' : '([^']+)'|'([^']+)'|`Revoke “[^`]+`|(title)|(known\.display_name))/g)) {
  if (m[0].includes('`')) titles.add('Revoke “…”?');
  else if (m[5]) { if (m[0].startsWith('sheet(title') && !/function (askToRevoke|openNamed|openRemove)/.test(all.slice(m.index - 160, m.index))) titles.add('a rule (new, edit, copy)'); }
  else if (m[6]) titles.add('a person');
  else [m[2], m[3], m[4]].filter(Boolean).forEach((t) => titles.add(t));
}
section('dialog', [...titles], (t) => map.DIALOGS[t], Object.keys(map.DIALOGS));
for (const name of Object.keys(map.POPOVERS)) if (!new RegExp(`function ${name}\\(|const ${name} = `).test(all)) problems.push(`popover: ${name} is gone`);
section('popover', Object.keys(map.POPOVERS), (p) => map.POPOVERS[p]);
const opens = [...new Set([...all.matchAll(/^(?:async )?function (open[A-Z]\w+|showTip)\(/gm)].map((m) => m[1]))];
const dialogMakers = ['openDrawerNextFrame', 'openModal', 'openCheckModal', 'openRuleEditor', 'openLogPick', 'openWindowModal', 'openChannelModal', 'openAddHost', 'openHostEdit', 'openGate', 'openErrorPage', 'openHubChannel', 'openHubRule', 'openDetail', 'openHubCheck', 'openHubWindow', 'openQuietHours', 'openHeartbeat', 'openNewToken', 'openInvite', 'openPerson', 'openNamed', 'openRemove'];
for (const name of opens) if (!map.POPOVERS[name] && !dialogMakers.includes(name)) problems.push(`popover: ${name}() opens something the map does not know`);

const list = operations(repo);
const called = new Set();
for (const call of new Set(runs.flatMap((run) => run.calls))) {
  const [m, p] = call.split(' ');
  const hit = operationOf(list, m, p);
  if (!hit) problems.push(`operation: a state calls ${call}, which the contract does not have`);
  else called.add(hit.id);
}
const wrongly = list.filter((o) => called.has(o.id) && map.LEFT[map.OPERATIONS[o.id]]);
for (const o of wrongly) problems.push(`operation: ${o.id} is called by a state, but the map leaves it out`);
section('operation', list.map((o) => o.id), (o) => map.OPERATIONS[o], Object.keys(map.OPERATIONS));

for (const [group, entries] of Object.entries(collected)) for (const [id, run] of Object.entries(entries)) if (!run.ok || run.error) problems.push(`state: ${group}.${id} did not open: ${run.error || 'its text is missing'}`);
for (const s of states) if (!collected.states[s]) problems.push(`state: ${s} was never opened, run collect.mjs again`);

for (const id of map.PENDING) if (!map.PACKAGES[id]) problems.push(`pending: ${id} is not a package`);
const pending = rows.filter((r) => map.PENDING.includes(r[2]));
const counts = Object.entries(Object.groupBy(rows, (r) => r[0])).map(([name, r]) => [name, r.length, r.filter((x) => map.PACKAGES[x[2]]).length, r.filter((x) => map.LEFT[x[2]]).length]);
const sessionOnly = list.filter((o) => o.sessionOnly).map((o) => o.id);
const text = ['# Inventory, generated', '', `Source: \`web/\` and \`spec/openapi.yaml\`. ${rows.length} items, ${pending.length} in pending packages, ${problems.length} problems.`, '',
  '| Kind | Found | Has a package | Left out on purpose |', '|---|---|---|---|', ...counts.map((c) => `| ${c.join(' | ')} |`), '',
  '## Left out on purpose', '', '| Kind | Item | Why |', '|---|---|---|', ...rows.filter((r) => map.LEFT[r[2]]).map((r) => `| ${r[0]} | \`${r[1]}\` | ${map.LEFT[r[2]]} |`), '',
  `## Operations only a session may call (${sessionOnly.length})`, '', sessionOnly.map((o) => `\`${o}\``).join(', '), '',
  ...Object.entries(map.PACKAGES).flatMap(([id, name]) => {
    const mine = Object.entries(Object.groupBy(rows.filter((r) => r[2] === id), (r) => r[0]));
    return mine.length ? [`## ${id} ${name}`, '', ...mine.map(([kind, r]) => `- **${kind}:** ${r.map((x) => `\`${x[1]}\``).join(', ')}`), ''] : [];
  })].join('\n');
writeFileSync(out, text);
console.log(counts.map((c) => c.join('\t')).join('\n'));
console.log(`${pending.length} of ${rows.length} items wait for ${map.PENDING.length} packages`);
console.log(problems.length ? problems.join('\n') : 'nothing is missing');
process.exit(problems.length ? 1 : 0);
