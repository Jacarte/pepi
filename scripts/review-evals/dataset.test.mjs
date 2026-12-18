import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { buildCase, changedLines, discover, isAncestor, validateCase } from './dataset.mjs';

test('discover candidates, pin snapshots and validate labels offline', t => {
  const repo = mkdtempSync(join(tmpdir(), 'review-history-'));
  t.after(() => rmSync(repo, { recursive: true, force: true }));
  const git = (...args) => execFileSync('git', ['-C', repo, '-c', 'user.name=Test',
    '-c', 'user.email=test@example.com', '-c', 'commit.gpgsign=false', ...args], { encoding: 'utf8' }).trim();
  git('init', '-q');
  const file = 'cache file';
  function commit(subject, value) {
    writeFileSync(join(repo, file), 'context\n' + value);
    git('add', file);
    git('commit', '-qm', subject);
    return git('rev-parse', 'HEAD');
  }
  const base = commit('start', 'initial');
  const head = commit('change', 'bug');
  const fix = commit('fix: secret answer', 'later answer');
  assert.deepEqual(discover(repo, 1), [{ fix, subject: 'fix: secret answer', candidates: [head] }]);
  const finding = { id: 'F1', file, line: 2, description: 'wrong value' };
  const input = { id: 'case-1', base, head: 'HEAD~1', fix, expected: [finding] };
  const c = buildCase(repo, input);
  assert.equal(c.head, head);
  assert.equal(isAncestor(repo, base, head), true);
  assert.equal(isAncestor(repo, fix, head), false);
  assert.deepEqual(validateCase({ ...c, priorFixes: [base] }).priorFixes, [base]);
  assert.throws(() => validateCase({ ...c, priorFixes: [fix] }));
  assert.throws(() => validateCase({ ...c, priorFixes: [base, base] }));
  assert.throws(() => validateCase({ ...c, priorFixes: ['HEAD'] }));
  assert.doesNotMatch(c.diff, /answer|wrong value/);
  assert.deepEqual(validateCase(JSON.parse(JSON.stringify(c))), c);
  assert.throws(() => validateCase({ ...c, expected: [finding, finding] }));
  assert.throws(() => validateCase({ ...c, expected: [{ ...finding, line: 1 }] }));
  assert.throws(() => validateCase({ ...c, split: 'oops' }));
  assert.throws(() => validateCase({ ...c, expected: [] }));
  assert.throws(() => buildCase(repo, { ...input, fix: base }));
  assert.throws(() => buildCase(repo, { ...input, base: fix }));
  assert.equal(buildCase(repo, { id: 'control', base: head, head: fix, expected: [], split: 'holdout' }).fix, null);
  git('revert', '--no-edit', fix);
  assert.ok(discover(repo, 1)[0].candidates.includes(fix));
});

test('patch content cannot forge a new path and truncation fails', () => {
  const patch = '+++ b/original\n@@ -0,0 +1,2 @@\n+++ b/fake\n+more\n';
  assert.deepEqual(changedLines(patch), new Map([['original', new Set([1, 2])]]));
  assert.throws(() => changedLines(patch.slice(0, -6)));
});
