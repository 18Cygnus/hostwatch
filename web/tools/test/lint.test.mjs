import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { appendFileSync, cpSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

const refused = [
  'el.innerHTML = h.name;',
  "el.insertAdjacentHTML('beforeend', h.name);",
  'document.write(h.name);',
  'setHTML(el, raw(h.name));',
  'setHTML(el, new SafeHTML(h.name));',
  'setHTML(el, `<b>${h.name}</b>`);',
  'setHTML(el, html`<a href="${h.url}">x</a>`);',
  'setHTML(el, html`<a class=${h.name}>x</a>`);',
  'setHTML(el, html`<b onclick="${h.name}">x</b>`);',
  'function same() {}\nfunction same() {}',
];

test('FR_UI_14 ui-lint refuses every way around the html tag', (t) => {
  const dir = mkdtempSync(path.join(tmpdir(), 'ui-lint-'));
  t.after(() => rmSync(dir, { recursive: true }));
  const lint = (line) => {
    writeFileSync(path.join(dir, 'a.js'), line);
    return spawnSync(path.join(import.meta.dirname, '../../../scripts/ui-lint'), [dir]).status;
  };
  assert.equal(lint('setHTML(el, html`<b title="${h.name}">${h.name}</b>`);'), 0);
  assert.deepEqual(refused.filter((line) => lint(line) !== 1), []);
});

test('FR_UI_01 O4 ui-names refuses a name the release scripts do not have', (t) => {
  const dir = mkdtempSync(path.join(tmpdir(), 'ui-names-'));
  t.after(() => rmSync(dir, { recursive: true }));
  const web = path.join(import.meta.dirname, '../..');
  cpSync(path.join(web, 'static/js'), dir, { recursive: true });
  const names = () => spawnSync(path.join(web, '../scripts/ui-names'), [dir], { encoding: 'utf8' });
  assert.equal(names().status, 0, names().stderr);
  appendFileSync(path.join(dir, '17-events.js'), 'const later = () => onlyInDevBuilds();\n');
  const refused = names();
  assert.equal(refused.status, 1);
  assert.match(refused.stderr, /17-events\.js.*onlyInDevBuilds/);
});
