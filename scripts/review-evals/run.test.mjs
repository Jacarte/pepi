import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { spawnSync } from 'node:child_process';
import { run } from './run.mjs';

const bug = {
  id: 'early', split: 'dev', base: 'a'.repeat(40), head: 'b'.repeat(40), fix: 'c'.repeat(40),
  diff: 'diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-true\n+false\n',
  expected: [{ id: 'f1', file: 'x', line: 1, description: 'hidden expected bug' }],
};
const later = { ...bug, id: 'later', split: 'holdout', base: bug.fix, head: 'd'.repeat(40),
  fix: 'e'.repeat(40), priorFixes: [bug.fix] };
const finding = { file: 'x', line: 1, severity: 'P1', explanation: 'behavior reversed' };
const options = { profile: 'demo', trials: 1, split: 'dev', lessons: [{ sourceId: bug.id, text: 'past lesson' }] };

test('only the judge sees labels and only eligible reviewers see earlier lessons', async () => {
  for (const split of ['dev', 'holdout']) {
    const prompts = [];
    const report = await run([bug, later], { ...options, split, invoke(prompt) {
      prompts.push(prompt);
      if (prompt.startsWith('Match')) return JSON.stringify({ matches: [{ expectedId: 'f1', findingIndex: 0 }] });
      return JSON.stringify({ findings: [finding] });
    } });
    assert.equal(prompts.length, 6);
    for (const [i, prompt] of prompts.entries()) {
      assert.equal(prompt.includes('hidden expected bug'), i === 5);
      assert.equal(prompt.includes('past lesson'), split === 'holdout' && i !== 3 && i !== 5);
      assert(!prompt.includes(bug.fix));
    }
    assert.equal(report.metrics[split].caught, 1);
    assert.equal(Boolean(report.runs), split === 'dev');
    if (split === 'holdout') assert.doesNotMatch(JSON.stringify(report), /later|behavior reversed|past lesson/);
  }
});

test('reject invalid sources and broken responses instead of recording a miss', async () => {
  await assert.rejects(run([bug, { ...later, head: bug.head }], options), /Duplicate case head/);
  await assert.rejects(run([later], { ...options, split: 'holdout', lessons: [{ sourceId: later.id, text: 'bad' }] }), /source/);
  await assert.rejects(run([bug], { ...options, invoke: () => 'oops' }), /Invalid JSON/);
  await assert.rejects(run([bug], { ...options, invoke: () => JSON.stringify({ findings: [{ ...finding, line: 2 }] }) }), /unanchored/);
});

test('Pi entry point uses isolated calls, reviewer settings and stdin', t => {
  const dir = mkdtempSync(tmpdir() + '/replay-');
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(dir + '/.pi/agent', { recursive: true });
  writeFileSync(dir + '/.pi/agent/settings.json', JSON.stringify({
    defaultProvider: 'demo', defaultThinkingLevel: 'medium', defaultModel: 'parent',
    subagents: { agentOverrides: { reviewer: { model: 'reviewer' } } },
  }));
  writeFileSync(dir + '/cases.json', JSON.stringify([bug]));
  writeFileSync(dir + '/pi', `#!/bin/sh
case "$*" in
  *--no-tools*--no-session*--no-extensions*--no-context-files*--model*reviewer*) ;;
  *) exit 2 ;;
esac
grep -q 'Review lane:' || exit 3
echo '{"findings":[]}'
`, { mode: 0o700 });
  const result = spawnSync(process.execPath, [import.meta.dirname + '/replay.mjs', 'cases.json', 'demo', '1', 'dev'],
    { cwd: dir, env: { HOME: dir, PATH: dir + ':' + process.env.PATH }, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(readFileSync(dir + '/report.json'));
  assert.equal(report.profile, 'demo:demo/reviewer:medium');
  assert.equal(report.metrics.dev.recall, 0);
});
