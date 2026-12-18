import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { spawnSync } from 'node:child_process';
import { run } from './run.mjs';
import { datasetHash } from './dataset.mjs';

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

test('a reviewer lane with an unanchored finding is recorded as failed and the run continues', async () => {
  const report = await run([bug], { ...options, invoke(prompt) {
    if (prompt.includes('Review lane: tests.')) return JSON.stringify({ findings: [{ ...finding, line: 9 }] });
    if (prompt.startsWith('Match')) return JSON.stringify({ matches: [{ expectedId: 'f1', findingIndex: 0 }] });
    return JSON.stringify({ findings: [finding] });
  } });
  assert.deepEqual(report.runs[0].failedLanes, ['tests']);
  assert.equal(report.failedLanes, 1);
  assert.equal(report.metrics.dev.caught, 1);
});

test('judge matches are gated on the labelled file and a ten-line window', async () => {
  const lines = Array.from({ length: 12 }, (_, i) => `+line ${i + 1}`).join('\n');
  const diff = `diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +1,12 @@\n${lines}\n` +
    'diff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -0,0 +1 @@\n+other\n';
  const near = { ...finding, line: 11, severity: 'P0' };
  const far = { ...finding, line: 12 };
  const elsewhere = { ...finding, file: 'y', line: 1 };
  const wide = { ...bug, diff, expected: [{ id: 'f1', file: 'x', line: 1, description: 'hidden expected bug' }] };
  const report = await run([wide], { ...options, invoke(prompt) {
    if (prompt.startsWith('Match')) return JSON.stringify({ matches: [{ expectedId: 'f1', findingIndex: 0 },
      { expectedId: 'f1', findingIndex: 1 }, { expectedId: 'f1', findingIndex: 2 }] });
    if (prompt.includes('Review lane: synthesis.')) return JSON.stringify({ findings: [near, far, elsewhere] });
    return JSON.stringify({ findings: [] });
  } });
  const [trial] = report.runs;
  assert.equal(trial.rejectedMatches, 2);
  assert.deepEqual(trial.matches, [{ expectedId: 'f1', findingIndex: 0 }]);
});

test('lessonsHash pins the frozen lesson set, including the empty baseline', async () => {
  const none = await run([bug], { ...options, lessons: [], invoke: () => JSON.stringify({ findings: [] }) });
  const some = await run([bug], { ...options, invoke: () => JSON.stringify({ findings: [] }) });
  assert.notEqual(none.lessonsHash, some.lessonsHash);
  assert.match(none.lessonsHash, /^[0-9a-f]{64}$/);
});

test('dev replay pins the full-manifest hash supplied by the caller and rejects malformed ones', async () => {
  const pinned = 'f'.repeat(64);
  const report = await run([bug], { ...options, datasetHash: pinned, invoke: () => JSON.stringify({ findings: [] }) });
  assert.equal(report.datasetHash, pinned);
  await assert.rejects(run([bug], { ...options, datasetHash: 'short', invoke: () => '' }), /Invalid dataset hash/);
});

test('Pi spawn arguments are exact and the prompt contains only the selected split', t => {
  const dir = mkdtempSync(tmpdir() + '/replay-args-');
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(dir + '/.pi/agent', { recursive: true });
  writeFileSync(dir + '/.pi/agent/settings.json', JSON.stringify({
    defaultProvider: 'demo', defaultThinkingLevel: 'low', defaultModel: 'm',
    packages: ['npm:pi-codegraph', 'npm:pi-provider-demo', './packages/pi-local'],
  }));
  writeFileSync(dir + '/cases.json', JSON.stringify([bug, later]));
  writeFileSync(dir + '/pi', `#!/bin/sh
printf '%s\\n' "$@" > args.txt
cat > prompt.txt
echo '{"findings":[]}'
`, { mode: 0o700 });
  const result = spawnSync(process.execPath, [import.meta.dirname + '/replay.mjs', 'cases.json', 'demo', '2', 'dev'],
    { cwd: dir, env: { HOME: dir, PATH: dir + ':' + process.env.PATH, REVIEW_EVAL_DATASET_HASH: 'a'.repeat(64) }, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(readFileSync(dir + '/args.txt', 'utf8').trim().split('\n'),
    ['--print', '--no-tools', '--no-session', '--no-mcp', '--no-extensions', '--extension', 'npm:pi-provider-demo',
      '--no-skills', '--no-prompt-templates', '--no-context-files', '--no-approve', '--provider', 'demo', '--model', 'm', '--thinking', 'low']);
  assert.equal(readFileSync(dir + '/prompt.txt', 'utf8').includes(later.head), false);
  assert.equal(JSON.parse(readFileSync(dir + '/report.json', 'utf8')).datasetHash, 'a'.repeat(64));
});

test('duplicate judge matches for one expected bug keep the first gated match', async () => {
  const lines = Array.from({ length: 6 }, (_, i) => `+line ${i + 1}`).join('\n');
  const diff = `diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +1,6 @@\n${lines}\n`;
  const twice = { ...bug, diff, expected: [{ id: 'f1', file: 'x', line: 1, description: 'hidden expected bug' }] };
  const report = await run([twice], { ...options, invoke(prompt) {
    if (prompt.startsWith('Match')) return JSON.stringify({ matches: [{ expectedId: 'f1', findingIndex: 0 },
      { expectedId: 'f1', findingIndex: 1 }] });
    if (prompt.includes('Review lane: synthesis.')) return JSON.stringify({ findings: [
      { ...finding, line: 2 }, { ...finding, line: 3 }] });
    return JSON.stringify({ findings: [] });
  } });
  assert.deepEqual(report.runs[0].matches, [{ expectedId: 'f1', findingIndex: 0 }]);
  assert.equal(report.runs[0].rejectedMatches, 1);
  assert.equal(report.metrics.dev.caught, 1);
});

test('reports pin the selected split content and count trials where every lane failed', async () => {
  const report = await run([bug, later], { ...options, invoke(prompt) {
    if (prompt.includes('Review lane:') && !prompt.includes('Review lane: synthesis.')) {
      return JSON.stringify({ findings: [{ ...finding, line: 9 }] });
    }
    return JSON.stringify({ findings: [] });
  } });
  assert.match(report.selectedHash, /^[0-9a-f]{64}$/);
  assert.equal(report.selectedHash, datasetHash([bug]));
  assert.equal(report.allLanesFailedTrials, 1);
  assert.equal(report.failedLanes, 4);
});

test('a reply wrapped in one Markdown code fence is accepted', async () => {
  const invoke = prompt => '```json\n' + (prompt.startsWith('Match') ? JSON.stringify({ matches: [] })
    : JSON.stringify({ findings: [finding] })) + '\n```\n';
  const report = await run([bug], { ...options, lessons: [], invoke });
  assert.equal(report.split, 'dev');
  await assert.rejects(run([bug], { ...options, lessons: [], invoke: () => 'text ```json\n{}\n``` more' }), /Invalid JSON/);
});

test('an unanchored synthesis finding is recorded as a failed synthesis and the run continues', async () => {
  const prompts = [];
  const report = await run([bug], { ...options, trials: 2, invoke(prompt) {
    prompts.push(prompt);
    if (prompt.includes('Review lane: synthesis.')) return JSON.stringify({ findings: [{ ...finding, line: 9 }] });
    return JSON.stringify({ findings: [finding] });
  } });
  assert.equal(report.runs.length, 2);
  assert.deepEqual(report.runs.map(r => [r.trial, r.synthesisFailed, r.findings]), [[1, true, []], [2, true, []]]);
  assert.equal(report.synthesisFailedTrials, 2);
  assert.equal(report.metrics.dev.caught, 0);
  assert.equal(prompts.some(p => p.startsWith('Match')), false);
});

test('non-JSON synthesis output still aborts the run', async () => {
  await assert.rejects(run([bug], { ...options, invoke(prompt) {
    if (prompt.includes('Review lane: synthesis.')) return 'oops';
    return JSON.stringify({ findings: [finding] });
  } }), /Invalid JSON/);
});
