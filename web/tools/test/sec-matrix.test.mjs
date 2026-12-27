import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

const script = path.join(import.meta.dirname, '../../../scripts/sec-matrix');
const ids = Array.from({ length: 22 }, (_, i) => String(i + 1).padStart(2, '0'));

const goTests = (bodies, head = '') => `${head}package a\n\nimport "testing"\n\n${Object.entries(bodies).map(([name, body]) => `func ${name}(t *testing.T) { ${body} }\n`).join('\n')}`;
const webTests = (bodies) => `import test from 'node:test';\n${Object.entries(bodies).map(([name, body]) => `test('${name}', (t) => { ${body} });\n`).join('')}`;
const every = (except = []) => Object.fromEntries(ids.filter((id) => !except.includes(id)).map((id) => [`TestAC_SEC_${id}_X`, '']));

function matrix(t, files) {
  const dir = mkdtempSync(path.join(tmpdir(), 'sec-matrix-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  for (const [name, body] of Object.entries({ 'go.mod': 'module example.test/a\n\ngo 1.27\n', ...files })) {
    mkdirSync(path.dirname(path.join(dir, name)), { recursive: true });
    writeFileSync(path.join(dir, name), body);
  }
  const { NODE_TEST_CONTEXT: _, ...env } = process.env;
  const made = spawnSync(process.execPath, [script, dir], { encoding: 'utf8', env: { ...env, GOFLAGS: '' } });
  const rows = Object.fromEntries([...made.stdout.matchAll(/^AC-SEC-(\d\d) +(\d+) +(\d+) +(\d+) +(\d+) +(\S+)/gm)].map(([, id, go, web, skipped, failed, result]) => [id, { go: +go, web: +web, skipped: +skipped, failed: +failed, result }]));
  return { status: made.status, out: made.stdout + made.stderr, rows };
}

test('sec-matrix is green when every number has a test that ran and passed', (t) => {
  const made = matrix(t, {
    'a/a_test.go': goTests(every(['05', '11'])),
    'b/b_test.go': goTests({ TestFR_X_01_AC_SEC_11_AC_SEC_01_InADevelopmentBuild: '' }, '//go:build dev\n\n').replace('package a', 'package b'),
    'web/tools/test/a.test.mjs': webTests({ 'FR_X AC_SEC_05 in the UI': '', 'no number': 'throw new Error("not run")' }),
  });
  assert.equal(made.status, 0, made.out);
  assert.deepEqual(Object.keys(made.rows).sort(), ids, made.out);
  assert.deepEqual(made.rows['01'], { go: 2, web: 0, skipped: 0, failed: 0, result: 'ok' });
  assert.deepEqual(made.rows['05'], { go: 0, web: 1, skipped: 0, failed: 0, result: 'ok' });
});

test('sec-matrix is red for a number without a test, with only skipped tests, or with a failing one', (t) => {
  const made = matrix(t, {
    'a/a_test.go': goTests({ ...every(['03', '05', '07', '09']), TestAC_SEC_03_Skipped: 't.Skip("no")', TestAC_SEC_07_Broken: 't.Fatal("broken here")' }),
    'web/tools/test/a.test.mjs': webTests({ 'AC_SEC_05 passes': '', 'AC_SEC_05 fails': 'throw new Error("broken there")', 'AC_SEC_09 is skipped': 't.skip()' }),
  });
  assert.equal(made.status, 1, made.out);
  assert.deepEqual(['03', '05', '07', '09', '14'].map((id) => made.rows[id]?.result), ['MISSING', 'FAILED', 'FAILED', 'MISSING', 'ok'], made.out);
  assert.match(made.out, /broken here/);
  assert.match(made.out, /broken there/);
});

test('sec-matrix is red when a test in the source did not run, or names a number there is not', (t) => {
  const made = matrix(t, {
    'a/a_test.go': goTests({ ...every(), TestAC_SEC_23_X: '' }),
    'a/b_test.go': goTests({ TestAC_SEC_01_Hidden: '' }, '//go:build never\n\n'),
  });
  assert.equal(made.status, 1, made.out);
  assert.match(made.out, /TestAC_SEC_01_Hidden did not run/);
  assert.match(made.out, /there is no AC-SEC-23/);
});

test('sec-matrix is red when the tests do not build', (t) => {
  const made = matrix(t, { 'a/a_test.go': goTests({ ...every(), TestAC_SEC_01_Unbuilt: 'missing()' }) });
  assert.equal(made.status, 1, made.out);
  assert.match(made.out, /undefined: missing/);
});
