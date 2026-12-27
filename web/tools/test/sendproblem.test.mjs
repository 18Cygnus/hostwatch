import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const root = path.join(import.meta.dirname, '../../..');
const context = vm.createContext({});
vm.runInContext(readFileSync(path.join(root, 'web/static/js/api/adapters.js'), 'utf8'), context);
const table = JSON.parse(readFileSync(path.join(root, 'internal/notify/testdata/send-problems.json'), 'utf8'));

test('FR_NOTIF_09 ARY101_N4 the Channels page says each delivery error in the words of the timeline, the code inside the sentence', () => {
  for (const kind of ['ntfy', 'telegram', 'json', 'discord', 'slack']) {
    for (const { error, said } of table) {
      const shown = vm.runInContext(`sendProblem(${JSON.stringify(error)}, ${JSON.stringify(kind)})`, context);
      const [, first, status = ''] = /^(.*?)( \(HTTP \d+\))?\.(?: [^(]*)?$/.exec(shown);
      const named = first.replace(/^(ntfy|Telegram|The receiver|Discord|Slack) refused it$/, 'The service refused it');
      assert.equal(named[0].toLowerCase() + named.slice(1) + status, said, `${kind} ${error}: ${shown}`);
    }
  }
});

test('FR_HUB_05 the heartbeat banner says each error in the words of the timeline', () => {
  for (const { error, said } of table.filter((row) => !row.error.startsWith('telegram_'))) {
    const shown = vm.runInContext(`heartbeatProblem(${JSON.stringify(error)})`, context);
    const expected = error === 'blocked_target'
      ? 'The hub does not connect to this address. Save a public URL, or allow private addresses in the hub settings.'
      : `The last call failed: ${error === 'mystery' ? 'it did not go through' : said.replace('messages', 'calls')}. Check the URL and the outbound network of the hub.`;
    assert.equal(shown, expected, error);
  }
});
