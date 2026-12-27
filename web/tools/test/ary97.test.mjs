import test from 'node:test';
import assert from 'node:assert/strict';
import { release, until } from './harness.mjs';
import { fakeHub, host } from './fakehub.mjs';
import { incident, withIncidents } from './fakeincidents.mjs';

const NOW = Date.parse('2026-12-26T11:45:00Z');
const ago = (minutes) => new Date(NOW - minutes * 60000).toISOString();
const online = (latest) => ({ presence: { state: 'online', last_seen_at: ago(0) }, latest: latest && { sampled_at: ago(0), ...latest } });
const offline = { presence: { state: 'offline', last_seen_at: ago(50) }, latest: null };

const disk = (more = {}) => incident('1', {
  host: { id: 'hst_tuf', name: 'tuf' }, title: 'tuf disk / at 90.1%', lede: '/ on tuf is above 90% used.', observed_value: 90.1, mount: '/',
  current_value: 85, current_at: ago(0), clear_threshold: 80, clear_for_seconds: 120, opened_at: ago(113), ...more,
});

async function words(t) {
  const app = await release(t, fakeHub(), { url: 'http://hub.test/' });
  await until(() => app.document.querySelector('tr.row, .empty-page'), 'the page');
  app.run(`STORE.state.offset = ${NOW} - Date.now()`);
  const call = (fn, ...args) => app.run(`${fn}(${args.map((a) => a === undefined ? 'undefined' : JSON.stringify(a)).join(', ')})`);
  const plain = (said) => {
    const box = app.document.createElement('div');
    box.innerHTML = String(said);
    return box.textContent;
  };
  const sentence = (i, host, result) => plain(call('incidentSentence', i, host, result, NOW));
  const row = (i, host, result) => plain(app.run(`suffixHTML(incidentNow(${JSON.stringify(i)}, ${JSON.stringify(host)}, ${JSON.stringify(result)}, ${NOW}))`)).replace(/^ /, '');
  return { app, call, sentence, row, plain };
}

test('FR_INC_05 ARY97_1 the sentence under the title says what is read now, at opening and where it clears', async (t) => {
  const { sentence, row } = await words(t);
  const host = online({ disks: [{ mount: '/', used_pct: 85 }] });
  assert.equal(sentence(disk(), host), 'Now 85% used. It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.');
  assert.equal(row(disk(), host), 'when it opened, now 85%');
  assert.equal(sentence(disk({ current_value: 92.4 }), online()), 'Still above 90%: now 92.4%. It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.');
  assert.match(sentence(disk({ current_value: 90.02 }), online()), /^Still above 90%: now 90\.02%\./);
  assert.equal(sentence(disk({ clear_for_seconds: 0, clear_threshold: 90, current_value: 88 }), online()), 'Now 88% used. It was 90.1% when this opened, and it clears below 90%.');
  assert.equal(sentence(disk({ clear_threshold: undefined }), online()), 'Now 85% used. It was 90.1% when this opened.');
  assert.equal(sentence(disk({ status: 'ack' }), host), 'Now 85% used. It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.');
});

test('FR_INC_05 ARY97_1 no new data is said with the time it stopped', async (t) => {
  const { sentence, row } = await words(t);
  const silent = 'No new data from tuf since 19:55. The last reading was 85% used. It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.';
  assert.equal(sentence(disk({ current_at: ago(50) }), offline), silent);
  assert.equal(sentence(disk({ current_at: ago(50) }), online({ disks: [{ mount: '/var', used_pct: 10 }] })), silent.replace('from tuf', 'from the disk on tuf'));
  assert.equal(sentence(disk({ current_at: ago(50), mount: '/data' }), online({ disks: [{ mount: '/', used_pct: 10 }] })), silent.replace('from tuf', 'from disk /data on tuf'));
  assert.equal(row(disk({ current_at: ago(50) }), offline), 'when it opened, last read 85%');
  assert.match(sentence(disk({ current_value: undefined, current_at: undefined }), offline), /^No current reading from tuf\. It was 90\.1%/);
  assert.equal(row(disk({ current_value: undefined, current_at: undefined }), offline), '');
});

test('FR_INC_05 ARY97_5 the newest of what the hub answered and what the stream brought is shown', async (t) => {
  const { row } = await words(t);
  const read = (sampled, more) => row(disk({ current_at: ago(5), ...more }), { presence: { state: 'online' }, latest: { sampled_at: sampled, cpu_pct: 40, mem_avail_pct: 30, disks: [{ mount: '/', used_pct: 70 }, { mount: '/var', used_pct: 50 }] } });
  assert.equal(read(ago(0)), 'when it opened, now 70%');
  assert.equal(read(ago(10)), 'when it opened, last read 85%');
  assert.equal(read(ago(0), { mount: '/var' }), 'when it opened, now 50%');
  assert.equal(read(ago(0), { mount: undefined, metric_key: 'cpu' }), 'when it opened, now 40%');
  assert.equal(read(ago(0), { mount: undefined, metric_key: 'mem_available' }), 'when it opened, now 30%');
});

test('FR_INC_05 ARY97_1 a resolved incident speaks in the past', async (t) => {
  const { sentence, row } = await words(t);
  const done = { status: 'resolved', resolved_at: ago(35), resolve_reason: 'recovered', current_value: undefined, current_at: undefined };
  assert.equal(sentence(disk(done)), 'It was 90.1% used when this opened, and it recovered 1 h 18 min later.');
  assert.equal(sentence(disk({ ...done, resolve_reason: 'manual' })), 'It was 90.1% used when this opened.');
  assert.equal(sentence(disk({ ...done, reopened_at: ago(40) })), 'It was 90.1% used when this opened, and it recovered 5 min after it was reopened.');
  assert.equal(row(disk(done)), '');
  const gone = '/data has not been reported for 24 hours, so this alert is closed. If it comes back full, you get a new one.';
  assert.equal(sentence(disk({ ...done, resolve_reason: 'out_of_scope', lede: gone })), gone);
  const removed = '/data on tuf is no longer reported. It was 91% used at the last report. If you removed it on purpose, press Mark resolved.';
  assert.equal(sentence(disk({ lede: removed })), removed);
  assert.equal(sentence(disk({ ...done, resolve_reason: 'manual', lede: removed })), 'It was 90.1% used when this opened.');
  const backup = incident('6', { rule: { kind: 'backup_stale' }, observed_value: null, lede: 'There has been no successful backup for more than 36 hours.' });
  assert.equal(sentence(backup), backup.lede);
  assert.equal(sentence({ ...backup, status: 'resolved' }), 'There had been no successful backup for more than 36 hours.');
});

test('FR_INC_05 ARY97_6 CPU, memory, forecast, silence, check and certificate each speak for themselves', async (t) => {
  const { sentence, row } = await words(t);
  const cpu = disk({ mount: undefined, metric_key: 'cpu', observed_value: 92, threshold: 85, clear_threshold: 75, current_value: 70 });
  assert.equal(sentence(cpu, online()), 'CPU now 70%. It was 92% when this opened, and it clears once it stays below 75% for 2 minutes.');
  assert.equal(sentence({ ...cpu, current_value: 97 }, online()), 'Still above 85%: now 97%. It was 92% when this opened, and it clears once it stays below 75% for 2 minutes.');
  const memory = disk({ mount: undefined, metric_key: 'mem_available', observed_value: 8, threshold: 10, clear_threshold: 15, current_value: 12 });
  assert.equal(sentence(memory, online()), 'Now 12% available. It was 8% when this opened, and it clears once it stays above 15% for 2 minutes.');
  assert.equal(sentence({ ...memory, current_value: 7 }, online()), 'Still below 10% available: now 7%. It was 8% when this opened, and it clears once it stays above 15% for 2 minutes.');

  const fill = disk({ rule: { kind: 'disk_forecast' }, threshold: null, observed_value: 82, clear_threshold: undefined, clear_for_seconds: undefined });
  const filling = online({ disks: [{ mount: '/', used_pct: 85, full_in_seconds: 3 * 3600 }] });
  assert.equal(sentence(fill, filling), 'Now 85% used, full in ~3 hours at this rate. It was 82% when this opened, and it clears once the disk is no longer filling up.');
  assert.equal(row(fill, filling), ', now 85% used');

  const silent = incident('2', { rule: { kind: 'host_offline' }, host: { id: 'hst_tuf', name: 'tuf' }, metric_key: 'heartbeat', threshold: null, observed_value: null, current_at: ago(130), clear_count: 2 });
  const gone = { presence: { state: 'offline', last_seen_at: ago(130) }, latest: null };
  assert.equal(sentence(silent, gone), 'Silent for 2 h 10 min: last heard at 18:35. It clears after 2 reports.');
  assert.equal(row(silent, gone), ', silent for 2 h 10 min');
  assert.match(sentence(silent, offline), /^Silent for 50 min: last heard at 19:55\./);
  assert.equal(sentence(silent, online()), 'tuf is reporting again. It clears after 2 reports.');
  assert.equal(row(silent, online()), ', now reporting again');

  const check = incident('3', { rule: { kind: 'check_failing' }, host: null, check: { id: 'chk_web', name: 'web' }, metric_key: 'check_latency_ms', threshold: null, observed_value: null,
    lede: 'https://example.test: no answer in time, 2 checks in a row.', current_at: ago(1), clear_count: 2 });
  assert.equal(sentence(check), 'Still failing at 20:44. It clears after 2 checks in a row pass. When this opened, https://example.test: no answer in time, 2 checks in a row.');
  assert.equal(row(check), '');
  const passed = { ts: ago(0), ok: true, latency_ms: 230 };
  assert.equal(sentence(check, undefined, passed), 'The last check passed in 230 ms. It clears after 2 checks in a row pass. When this opened, https://example.test: no answer in time, 2 checks in a row.');
  assert.equal(row(check, undefined, passed), ', now passing again');
  assert.equal(row({ ...check, current_value: 90, current_at: ago(0) }, undefined, { ts: ago(3), ok: false, latency_ms: null }), ', now passing again');

  const cert = incident('4', { rule: { kind: 'cert_expiry' }, host: null, check: { id: 'chk_web', name: 'web' }, metric_key: 'tls_days_left', threshold: 14, observed_value: 13, current_value: 5, current_at: ago(1), clear_threshold: 14 });
  assert.equal(sentence(cert), '5 days left on the certificate. It had 13 days left when this opened, and it clears once more than 14 days are left.');
  assert.equal(row(cert), ', 5 days left');
  assert.equal(row(cert, undefined, { ts: ago(0), ok: true, tls_days_left: 90 }), ', 90 days left');
  assert.match(sentence({ ...cert, current_value: -2 }), /^The certificate has expired\./);
  assert.match(sentence(cert, undefined, { ts: ago(0), ok: false, tls_days_left: null }), /^5 days left on the certificate\./);

  const reboot = incident('5', { rule: { kind: 'host_rebooted' }, lede: 'tuf restarted and had been up for 1m.' });
  assert.equal(sentence(reboot), 'tuf restarted and had been up for 1m.');
  assert.equal(row(reboot), '');
});

test('FR_INC_05 ARY97_2 the timeline tells what happened in the past tense', async (t) => {
  const { call } = await words(t);
  const said = (text, type = 'opened') => call('pastText', { type, text });
  for (const [now, then] of [
    ['The fullest disk on tuf is above 90% used.', 'The fullest disk on tuf went above 90% used.'],
    ['/ on tuf is above 90% used.', '/ on tuf went above 90% used.'],
    ['CPU on db-1 is above 85%.', 'CPU on db-1 went above 85%.'],
    ['Available memory on db-1 is below 10%.', 'Available memory on db-1 went below 10%.'],
    ['/var on web is 76.6% used, and will be full in about 4 hours at the current rate.', '/var on web was 76.6% used, and on course to be full in about 4 hours.'],
    ['/data on a has almost no space left (100% used).', '/data on a had almost no space left (100% used).'],
    ['No data from tuf for 3m, so its metrics are unknown.', 'No data from tuf for 3m, so its metrics were unknown.'],
    ['The TLS certificate of storefront has fewer than 14 days left.', 'The TLS certificate of storefront had fewer than 14 days left.'],
    ['The TLS certificate of storefront has expired.', 'The TLS certificate of storefront had expired.'],
    ['There has been no successful backup for more than 36 hours.', 'There had been no successful backup for more than 36 hours.'],
    ['No backup has reached S3 for more than 36 hours.', 'No backup had reached S3 for more than 36 hours.'],
    ['https://example.test: the certificate has expired, 2 checks in a row.', 'https://example.test: the certificate has expired, 2 checks in a row.'],
  ]) assert.equal(said(now), then);
  assert.equal(said('/data on web is no longer reported.', 'note'), '/data on web was no longer reported.');
  assert.equal(said('/data on web is reported again.', 'note'), '/data on web was reported again.');
  assert.equal(said('Resolved by Ada: the box is above 90%.', 'resolved'), 'Resolved by Ada: the box is above 90%.');
});

async function screen(t) {
  const now = () => new Date().toISOString();
  const before = (minutes) => new Date(Date.now() - minutes * 60000).toISOString();
  const tuf = host('tuf', { status: 'warn', status_reason: 'tuf disk / at 90.1%', latest: { sampled_at: now(), cpu_pct: 3, disk_used_pct: 85, disk_worst_mount: '/', disks: [{ mount: '/', used_pct: 85, used_bytes: 1, total_bytes: 2 }] } });
  const mine = incident('1', {
    host: { id: 'hst_tuf', name: 'tuf' }, title: 'tuf disk / at 90.1%', lede: '/ on tuf is above 90% used.', observed_value: 90.1, mount: '/', note: 'Mount: /',
    current_value: 85, current_at: now(), clear_threshold: 80, clear_for_seconds: 120, opened_at: before(113),
  });
  const web = incident('2', { rule: { id: 'rul_check', name: 'Check failing', kind: 'check_failing' }, host: null, check: { id: 'chk_web', name: 'web' }, title: 'web is failing', lede: 'https://example.test: no answer in time, 2 checks in a row.',
    metric_key: 'check_latency_ms', threshold: null, observed_value: null, current_at: before(1), clear_count: 2, opened_at: before(200) });
  const hub = withIncidents(fakeHub({ hosts: [tuf] }), [mine, web]);
  const step = 300000, from = Math.floor(Date.now() / step) * step - 71 * step;
  hub.details.inc_1 = { chart: { metric_label: 'Disk used %', note: 'Mount: /', threshold: 90, breached_at: mine.opened_at, from: new Date(from).toISOString(), to: new Date(from + 72 * step).toISOString(), step_seconds: 300,
    buckets: [], values: Array.from({ length: 72 }, (_, n) => (n < 61 ? 90.1 : 85)) } };
  const app = await release(t, hub);
  app.window.Date = Date;
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const text = (selector) => $(selector)?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  await until(() => $('tr.row'), 'the overview');
  await app.go('#/incidents/inc_1');
  await until(() => $('.story h1'), 'the story');
  const titles = () => all('.inbox .inc .ttl').map((e) => e.textContent);
  const push = (used) => hub.push('host.updated', { host_id: 'hst_tuf', status: 'warn', status_reason: 'tuf disk / at 90.1%', presence_state: 'online', latest: { sampled_at: now(), cpu_pct: 3, disk_used_pct: used, disk_worst_mount: '/', disks: [{ mount: '/', used_pct: used, used_bytes: 1, total_bytes: 2 }] } });
  return { hub, app, $, all, text, titles, push };
}

test('FR_INC_05 ARY97_4 the story, the chart and the list say the state of now', async (t) => {
  const a = await screen(t);
  await until(() => a.$('.inc-chart svg'), 'the chart');
  assert.equal(a.text('.story .lede'), 'Now 85% used. It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.');
  assert.match(a.text('.story .tl'), /\/ on tuf went above 90% used\./);
  assert.equal(a.text('.inc-chart .note'), 'Mount: / · Alert above 90%, clears below 80%');
  assert.deepEqual(a.all('.inc-chart .mark > span').map((e) => e.textContent), ['90.1% when opened', '85% now']);
  assert.deepEqual(a.all('.inc-chart .yaxis span').map((e) => e.textContent).sort(), ['100%', '70%', '80%', '90%']);
  assert.deepEqual(a.all('.inc-chart .yaxis .level').map((e) => e.textContent), ['90%', '80%']);
  assert.equal(a.text('.inc-chart .xaxis span:last-child'), 'now');
  assert.match(a.$('.inc-chart path[data-m=inc-line]').getAttribute('d'), /^M0,/);
  assert.ok(a.$('.inc-chart rect'), 'the time since it opened is shaded');
  const bottom = Number(a.$('.inc-chart path[data-m=inc-line]').getAttribute('d').split(',').at(-1));
  assert.equal(bottom, 75, '85 is in the middle of an axis from 70 to 100');
  assert.deepEqual(a.titles(), ['tuf disk / at 90.1% when it opened, now 85%', 'web is failing']);
});

test('FR_INC_05 ARY97_5 new readings change the numbers in place, without a request', async (t) => {
  const a = await screen(t);
  await until(() => a.$('.inc-chart svg'), 'the chart');
  await new Promise((resolve) => setTimeout(resolve, 400));
  const asked = a.hub.calls.length;
  const story = a.$('.story .inc-live'), row = a.$('.inbox .inc');
  a.push(92.4);
  await until(() => a.text('.story .lede').startsWith('Still above 90%: now 92.4%.'), 'the new reading of the disk');
  assert.equal(a.titles()[0], 'tuf disk / at 90.1% when it opened, now 92.4%');
  assert.match(a.text('.inc-chart .mark.now'), /92\.4%/);
  assert.equal(a.$('.story .inc-live'), story, 'the page was not built again');
  assert.equal(a.$('.inbox .inc'), row);
  a.hub.push('check.updated', { check_id: 'chk_web', status: 'ok', last_result: { ts: new Date().toISOString(), probe: 'hub', ok: true, latency_ms: 230 } });
  await until(() => a.titles()[1] === 'web is failing, now passing again', 'the new result of the check');
  a.hub.push('check.updated', { check_id: 'chk_web', status: 'down', last_result: { ts: new Date(Date.now() + 1000).toISOString(), probe: 'hub', ok: false, latency_ms: null } });
  await until(() => a.titles()[1] === 'web is failing', 'the check failing again');
  await new Promise((resolve) => setTimeout(resolve, 600));
  assert.deepEqual(a.hub.calls.slice(asked).filter((c) => /incidents/.test(c.key)), []);
});

test('FR_INC_05 ARY97_5 the host detail names the incident with what is read now', async (t) => {
  const a = await screen(t);
  await a.app.go('#/hosts/hst_tuf');
  await until(() => a.$('.inc-link'), 'the link');
  assert.match(a.text('.inc-link'), /^Open incident: tuf disk \/ at 90\.1% when it opened, now 85%/);
  assert.equal(a.$('.inc-link > [data-inc-now]'), null, 'the words wrap as one sentence');
  assert.equal(a.text('.dhead .alert'), 'disk 85%, alert still open');
  await new Promise((resolve) => setTimeout(resolve, 600));
  const header = a.$('.dhead h1');
  a.push(84);
  await until(() => /now 84%/.test(a.text('.inc-link')), 'the new reading');
  assert.equal(a.text('.dhead .alert'), 'disk 84%, alert still open');
  assert.equal(a.$('.dhead h1'), header);
});

test('FR_INC_05 ARY97_4 the value axis holds both levels and does not blow up a small change', async (t) => {
  const { call } = await words(t);
  const scale = (values, levels, percent = true) => Object.values(call('chartScale', values, levels, percent)).slice(0, 2);
  assert.deepEqual(scale([90.1, 85], [90, 80]), [70, 100]);
  assert.deepEqual(scale([84.9, 85], [null, null]), [60, 100]);
  assert.deepEqual(scale([92, 97], [90, 80]), [70, 100]);
  assert.deepEqual(scale([10, 92], [85, 75]), [0, 100]);
  assert.deepEqual(scale([8, 12], [10, 15]), [0, 30]);
  assert.deepEqual(scale([40, 45], [90, 80]), [25, 100]);
  assert.equal(scale([230, 900], [null], false)[0], 0);
  assert.ok(scale([230, 900], [null], false)[1] >= 900);
});

test('FR_INC_05 ARY97_1 the edges: offline with a fresh reading, a value on the line, an expired certificate', async (t) => {
  const { sentence, row } = await words(t);
  assert.match(sentence(disk(), offline), /^No new data from tuf since 20:45\. The last reading was 85% used\./);
  assert.match(sentence(disk({ current_value: 90 }), online()), /^Now 90% used\./);
  const cert = incident('4', { rule: { kind: 'cert_expiry' }, host: null, check: { id: 'chk_web', name: 'web' }, metric_key: 'tls_days_left', threshold: 14, observed_value: -1, current_value: -2, current_at: ago(1), clear_threshold: 14 });
  assert.equal(sentence(cert), 'The certificate has expired. It had expired when this opened, and it clears once more than 14 days are left.');
  assert.equal(row(cert), ', expired');
});

test('FR_INC_05 ARY97_3 a chart of more than a day names the days', async (t) => {
  const { call } = await words(t);
  const ticks = (step) => {
    const chart = { metric_label: 'Disk used %', threshold: 90, breached_at: ago(60), from: ago(71 * step / 60), to: new Date(NOW + step * 1000).toISOString(), step_seconds: step, values: Array.from({ length: 72 }, () => 85) };
    return String(call('incidentChartHTML', chart, disk(), { value: 85, at: NOW })).split('class="xaxis mono">')[1];
  };
  assert.equal((ticks(300).match(/<span>/g) ?? []).length, 5);
  assert.doesNotMatch(ticks(300), /Dec/);
  assert.equal((ticks(3600).match(/<span>/g) ?? []).length, 3);
  assert.match(ticks(3600), /23 Dec.*25 Dec/);
});

test('FR_INC_05 ARY97_5 the line beside the name of a server does not go stale, whatever opened the alert', async (t) => {
  const { call } = await words(t);
  const short = (i, host, result) => call('incidentShort', i, host, result, NOW);
  const latest = online({ cpu_pct: 70, mem_avail_pct: 12, disks: [{ mount: '/var', used_pct: 50 }] });
  assert.equal(short(disk({ mount: '/var', current_at: ago(5) }), latest), 'disk /var 50%');
  assert.equal(short(disk({ current_at: ago(50) }), offline), 'disk last read 85%');
  assert.equal(short(disk({ current_value: undefined, current_at: undefined }), offline), 'no disk reading');
  assert.equal(short(disk({ mount: undefined, metric_key: 'cpu', current_at: ago(5) }), latest), 'CPU 70%');
  assert.equal(short(disk({ mount: undefined, metric_key: 'mem_available', threshold: 10, current_at: ago(5) }), latest), '12% memory available');
  assert.equal(short(disk({ status: 'resolved' })), null);
  const silent = incident('2', { rule: { kind: 'host_offline' }, metric_key: 'heartbeat', current_at: ago(130) });
  assert.equal(short(silent, offline), null);
  assert.equal(short(silent, online()), 'reporting again');
  const check = incident('3', { rule: { kind: 'check_failing' }, check: { id: 'chk_web', name: 'web' }, metric_key: 'check_latency_ms', current_at: ago(1) });
  assert.equal(short(check), null);
  assert.equal(short(check, undefined, { ts: ago(0), ok: true, latency_ms: 230 }), 'web passing again');
  assert.equal(short(incident('4', { rule: { kind: 'cert_expiry' }, metric_key: 'tls_days_left', current_value: 5, current_at: ago(1) })), null);
});

test('FR_INC_05 ARY97_4 the names of two close levels do not touch', async (t) => {
  const { call } = await words(t);
  const memory = disk({ mount: undefined, metric_key: 'mem_available', observed_value: 8, threshold: 10, clear_threshold: 15 });
  const chart = { metric_label: 'Available memory %', threshold: 10, breached_at: ago(60), from: ago(355), to: new Date(NOW + 300000).toISOString(), step_seconds: 300, values: Array.from({ length: 72 }, (_, n) => n < 60 ? 60 : 8) };
  const tops = [...String(call('incidentChartHTML', chart, memory, { value: 8, at: NOW })).matchAll(/class="level" style="top:([\d.]+)%/g)].map((m) => Number(m[1]));
  assert.equal(tops.length, 2);
  assert.ok(Math.abs(tops[0] - tops[1]) >= 9, tops.join());
});

test('FR_INC_05 ARY97_1 what holds now stands on a line of its own, and the history under it', async (t) => {
  const { app, call } = await words(t);
  const lines = (i, host, result) => {
    const box = app.document.createElement('p');
    box.innerHTML = String(call('incidentSentence', i, host, result, NOW));
    const then = box.querySelector('.then');
    return [box.textContent.slice(0, box.textContent.length - then.textContent.length), then.textContent.trim()];
  };
  assert.deepEqual(lines(disk({ current_value: 92.4 }), online()), ['Still above 90%: now 92.4%.', 'It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.']);
  assert.deepEqual(lines(disk(), online()), ['Now 85% used.', 'It was 90.1% when this opened, and it clears once it stays below 80% for 2 minutes.']);
});

test('FR_INC_05 ARY97_5 a sentence that is being selected is left alone', async (t) => {
  const a = await screen(t);
  await until(() => a.$('.inc-chart svg'), 'the chart');
  await new Promise((resolve) => setTimeout(resolve, 400));
  a.app.window.getSelection().selectAllChildren(a.$('.story .lede'));
  a.push(92.4);
  await new Promise((resolve) => setTimeout(resolve, 400));
  assert.match(a.app.window.getSelection().toString(), /^Now 85% used/);
  a.app.window.getSelection().removeAllRanges();
  a.push(92.5);
  await until(() => a.text('.story .lede').includes('now 92.5%'), 'the new reading');
});

test('FR_INC_05 ARY97_1 a value beside a line is written so that it stays on its side of it, everywhere the same', async (t) => {
  const { sentence, row, call } = await words(t);
  const short = (i) => call('incidentShort', i, online(), undefined, NOW);
  for (const [value, shown] of [[80.04, '80.04%'], [89.96, '89.96%'], [90.04, '90.04%'], [85.04, '85%']]) {
    const i = disk({ current_value: value });
    assert.ok(sentence(i, online()).includes(`${shown}`), sentence(i, online()));
    assert.equal(row(i, online()), `when it opened, now ${shown}`);
    assert.equal(short(i), `disk ${shown}`);
  }
  assert.match(sentence(disk({ threshold: 90, clear_threshold: 95, current_value: 93 }), online()), /^Now 93% used\./);
  assert.match(sentence(disk({ current_value: 96, clear_threshold: 95 }), online()), /^Still above 90%: now 96%\./);
});

test('FR_INC_05 ARY97_5 an acknowledged alert is not called still open beside the name of a server', async (t) => {
  const { app, call } = await words(t);
  const said = (status) => {
    app.run(`INC.splice(0, INC.length, {id: 'inc_1', host: 'hst_tuf', status: '${status}', title: 'tuf disk at 90.1%', short: 'disk 85%'})`);
    return String(call('hostAlertHTML', { id: 'hst_tuf', alert: 'tuf disk at 90.1%' })).replace(/<[^>]*>/g, '');
  };
  assert.equal(said('open'), 'disk 85%, alert still open');
  assert.equal(said('ack'), 'disk 85%, acknowledged');
});

test('FR_INC_05 ARY97_1 the words in bold are the ones that hold now', async (t) => {
  const { app, call } = await words(t);
  const bold = (i, host, result) => {
    const box = app.document.createElement('p');
    box.innerHTML = String(call('incidentSentence', i, host, result, NOW));
    return box.querySelector('b.num')?.textContent;
  };
  const check = incident('3', { rule: { kind: 'check_failing' }, check: { id: 'chk_web', name: 'web' }, metric_key: 'check_latency_ms', lede: 'https://example.test: no answer in time, 2 checks in a row.', current_at: ago(1), clear_count: 2 });
  assert.equal(bold(check), 'Still failing');
  assert.equal(bold(check, undefined, { ts: ago(0), ok: true, latency_ms: 230 }), 'The last check passed');
  assert.equal(bold(disk(), online()), '85% used');
  assert.equal(bold(disk({ current_value: 92.4 }), online()), '92.4%');
  assert.equal(bold(incident('2', { rule: { kind: 'host_offline' }, metric_key: 'heartbeat', current_at: ago(130) }), { presence: { state: 'offline' } }), '2 h 10 min');
  assert.equal(bold(incident('4', { rule: { kind: 'cert_expiry' }, metric_key: 'tls_days_left', current_value: 5, current_at: ago(1) })), '5 days left on the certificate');
});

test('FR_INC_05 ARY97_4 of two marks close together the lower one has its number under it, rising or falling', async (t) => {
  const { app, call } = await words(t);
  const under = (opened, now) => {
    const chart = { metric_label: 'Disk used %', threshold: 90, breached_at: ago(10), from: ago(355), to: new Date(NOW + 300000).toISOString(), step_seconds: 300, values: Array.from({ length: 72 }, () => now) };
    const box = app.document.createElement('div');
    box.innerHTML = String(call('incidentChartHTML', chart, disk({ observed_value: opened, opened_at: ago(10) }), { value: now, at: NOW }));
    return [...box.querySelectorAll('.mark.under')].map((e) => e.querySelector('span').firstChild.textContent);
  };
  assert.deepEqual(under(90.1, 92.4), ['90.1%']);
  assert.deepEqual(under(92.4, 90.1), ['90.1%']);
  assert.deepEqual(under(91.2, 91.21), []);
});

test('FR_INC_05 ARY97_4 the marks and the two lines are where their values are', async (t) => {
  const { app, call } = await words(t);
  const drawn = (more, read) => {
    const chart = { metric_label: 'Disk used %', threshold: 90, breached_at: ago(60), from: ago(355), to: new Date(NOW + 300000).toISOString(), step_seconds: 300, values: Array.from({ length: 72 }, () => 85) };
    const box = app.document.createElement('div');
    box.innerHTML = String(call('incidentChartHTML', chart, disk(more), read));
    return box;
  };
  const line = (box, dash) => Number(box.querySelector(`line[stroke-dasharray="${dash}"]`).getAttribute('y1'));
  const usual = drawn({ opened_at: ago(60) }, { value: 85, at: NOW });
  assert.deepEqual([line(usual, '4 4'), line(usual, '2 4')], [50, 100]);
  assert.match(usual.querySelector('.mark.now').textContent, /85% now$/);
  assert.match(drawn({}, { value: 85, at: NOW - 50 * 60000 }).querySelector('.mark.now').textContent, /85% last read$/);
  assert.equal(drawn({ opened_at: ago(600) }, { value: 85, at: NOW }).querySelector('.mark.opened'), null);
});

test('FR_INC_05 ARY97_5 of two alerts of a server the line beside its name speaks of the one it names', async (t) => {
  const { app, call } = await words(t);
  app.run(`INC.splice(0, INC.length, {id: 'inc_1', host: 'hst_tuf', status: 'open', title: 'tuf CPU at 92%', short: 'CPU 70%'}, {id: 'inc_2', host: 'hst_tuf', status: 'open', title: 'tuf disk at 90.1%', short: 'disk 85%'})`);
  assert.match(String(call('hostAlertHTML', { id: 'hst_tuf', alert: 'tuf disk at 90.1%' })), /inc_2.*disk 85%/);
});

test('FR_INC_05 ARY97_5 what the stream said about a check does not follow to the next account', async (t) => {
  const a = await screen(t);
  a.hub.push('check.updated', { check_id: 'chk_web', status: 'ok', last_result: { ts: new Date().toISOString(), probe: 'hub', ok: true, latency_ms: 230 } });
  await until(() => a.app.run('STORE.state.results.size') === 1, 'the result');
  a.app.run('STORE.signedOut()');
  await until(() => a.app.run('STORE.state.results.size') === 0, 'forgotten');
});

test('FR_INC_05 ARY103_1 a comma joins the title and what holds now, and the detail is one piece after it', async (t) => {
  const { app, call } = await words(t);
  const said = (i, host, title) => {
    const box = app.document.createElement('div');
    box.innerHTML = `<div class="ttl">${title}${app.run(`suffixHTML(incidentNow(${JSON.stringify(i)}, ${JSON.stringify(host)}, undefined, ${NOW}))`)}</div>`;
    return [box.textContent, box.querySelector('.inc-now').textContent];
  };
  const silent = incident('2', { rule: { kind: 'host_offline' }, metric_key: 'heartbeat', current_at: ago(5) });
  assert.deepEqual(said(silent, offline, 'edge-sg-02 stopped reporting'), ['edge-sg-02 stopped reporting, silent for 5 min', 'silent for 5 min']);
  assert.deepEqual(said(disk({ current_value: 91, mount: undefined, metric_key: 'cpu' }), undefined, 'worker-queue CPU at 91%'), ['worker-queue CPU at 91% when it opened, now 91%', 'when it opened, now 91%']);
  const cert = incident('4', { rule: { kind: 'cert_expiry' }, host: null, check: { id: 'chk_web', name: 'web' }, metric_key: 'tls_days_left', current_value: 9, current_at: ago(1) });
  assert.deepEqual(said(cert, undefined, 'Public website certificate expires 5 Jan'), ['Public website certificate expires 5 Jan, 9 days left', '9 days left']);
});

test('FR_INC_05 ARY103_2 the mark of the opening is left out while it says the number read now right beside it', async (t) => {
  const { app, call } = await words(t);
  const marks = (more, value, at = NOW) => {
    const chart = { metric_label: 'Disk used %', threshold: 90, breached_at: ago(10), from: ago(355), to: new Date(NOW + 300000).toISOString(), step_seconds: 300, values: Array.from({ length: 72 }, () => 85) };
    const box = app.document.createElement('div');
    box.innerHTML = String(call('incidentChartHTML', chart, disk({ observed_value: 91, opened_at: ago(2), ...more }), value === null ? { value: null, at: null } : { value, at }));
    return [...box.querySelectorAll('.mark > span')].map((e) => e.textContent);
  };
  assert.deepEqual(marks({}, 91), ['91% now']);
  assert.deepEqual(marks({}, 91.04), ['91% now']);
  assert.deepEqual(marks({}, 91.2), ['91% when opened', '91.2% now']);
  assert.deepEqual(marks({}, 92), ['91% when opened', '92% now']);
  assert.deepEqual(marks({ opened_at: ago(48) }, 91), ['91% now']);
  assert.deepEqual(marks({ opened_at: ago(52) }, 91), ['91% when opened', '91% now']);
  assert.deepEqual(marks({ opened_at: ago(20) }, 91, NOW - 10 * 60000), ['91% last read']);
  assert.deepEqual(marks({ status: 'resolved', resolved_at: ago(1) }, null), ['91% when opened']);
  assert.deepEqual(marks({ opened_at: ago(20), reopened_at: ago(1) }, 91), ['91% now']);
  assert.deepEqual(marks({ opened_at: ago(200), reopened_at: ago(1) }, 91), ['91% when opened', '91% now']);
});

test('FR_INC_05 ARY103_2 two numbers at one height stand apart until the marks are far from each other', async (t) => {
  const { app, call } = await words(t);
  const under = (minutes) => {
    const chart = { metric_label: 'Disk used %', threshold: 90, breached_at: ago(10), from: ago(355), to: new Date(NOW + 300000).toISOString(), step_seconds: 300, values: Array.from({ length: 72 }, () => 85) };
    const box = app.document.createElement('div');
    box.innerHTML = String(call('incidentChartHTML', chart, disk({ observed_value: 91, opened_at: ago(minutes) }), { value: 91.2, at: NOW }));
    return box.querySelectorAll('.mark.under').length;
  };
  assert.equal(under(140), 1);
  assert.equal(under(145), 0);
});

test('FR_INC_05 ARY103_4 what holds now is left out when it only says the title again', async (t) => {
  const { sentence, row } = await words(t);
  const cert = (title, value) => incident('4', { title, rule: { kind: 'cert_expiry' }, host: null, check: { id: 'chk_web', name: 'web' }, metric_key: 'tls_days_left', current_value: value, current_at: ago(1) });
  assert.equal(row(cert('web certificate expired 5 Jan', -1)), '');
  assert.equal(row(cert('web certificate has expired', -1)), '');
  assert.equal(row(cert('web certificate expires 5 Jan', -1)), ', expired');
  assert.equal(row(cert('expired.example certificate expires soon', -1)), ', expired');
  assert.equal(row(cert('web certificate expired 5 Jan', 90)), ', 90 days left');
  assert.match(sentence(cert('web certificate expired 5 Jan', -1)), /^The certificate has expired\./);
  const check = incident('3', { title: 'web is failing', rule: { kind: 'check_failing' }, check: { id: 'chk_web', name: 'web' }, metric_key: 'check_latency_ms', current_at: ago(1) });
  assert.equal(row(check), '');
  assert.match(sentence(check), /^Still failing at /);
});

test('FR_INC_05 ARY103_5 the chart of an alert that fires below its line leaves room under it for a number', async (t) => {
  const { app, call } = await words(t);
  const roomy = (metric) => {
    const chart = { metric_label: 'Available memory %', threshold: 10, breached_at: ago(10), from: ago(355), to: new Date(NOW + 300000).toISOString(), step_seconds: 300, values: Array.from({ length: 72 }, () => 8) };
    const box = app.document.createElement('div');
    box.innerHTML = String(call('incidentChartHTML', chart, disk({ metric_key: metric, observed_value: 8, opened_at: ago(10) }), { value: 8, at: NOW }));
    return box.querySelector('.inc-chart').classList.contains('low');
  };
  assert.equal(roomy('mem_available'), true);
  assert.equal(roomy('cpu'), false);
});
