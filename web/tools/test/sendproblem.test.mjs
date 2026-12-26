import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const root = path.join(import.meta.dirname, '../../..');
const context = vm.createContext({});
vm.runInContext(readFileSync(path.join(root, 'web/static/js/api/adapters.js'), 'utf8'), context);
const table = JSON.parse(readFileSync(path.join(root, 'internal/notify/testdata/send-problems.json'), 'utf8'));

test('FR_NOTIF_09 the Channels page says each delivery error in the words of the timeline', () => {
  for (const kind of ['ntfy', 'telegram', 'json', 'discord', 'slack']) {
    for (const { error, said } of table) {
      const shown = vm.runInContext(`sendProblem(${JSON.stringify(error)}, ${JSON.stringify(kind)})`, context);
      const [, first, status = ''] = /^(.*?)\.(?: .*?)?( \(HTTP \d+\))?$/.exec(shown);
      const named = first.replace(/^(ntfy|Telegram|The receiver|Discord|Slack) refused it$/, 'The service refused it');
      assert.equal(named[0].toLowerCase() + named.slice(1) + status, said, `${kind} ${error}: ${shown}`);
    }
  }
});
