import test from 'node:test';
import assert from 'node:assert/strict';
import { score, compare } from './score.mjs';
import { sha256Json } from './dataset.mjs';

const bug = { id: 'bug', split: 'dev', expected: [{ id: 'a' }, { id: 'b' }] };
const clean = { id: 'clean', split: 'dev', expected: [] };
const f = severity => ({ file: 'a.go', line: 4, severity, explanation: 'missing check' });
const run = (trial, severity = 'P1') => ({
  caseId: 'bug', trial, findings: [f(severity), f('P2')],
  matches: [{ expectedId: 'a', findingIndex: 0 }, { expectedId: 'b', findingIndex: 1 }],
});

test('strict majority per bug, P2 ignored, clean noise excludes validated bugs', () => {
  const control = { caseId: 'clean', trial: 1, findings: [f('P1'), f('P0'), f('P2')], matches: [], dismissed: [1] };
  const metrics = score([bug, clean], [run(3, 'P0'), run(2, 'P2'), run(1), control,
    { ...control, trial: 2, dismissed: [] }, { ...control, trial: 3, dismissed: [], findings: [] }]);
  assert.deepEqual(metrics.dev, { caught: 1, total: 2, recall: 0.5, noise: 5 / 3, importantNoise: 1,
    cleanReviews: 3, misses: [{ caseId: 'bug', expectedId: 'b', hits: 0, trials: 3 }] });
  assert.equal(metrics.holdout.recall, null);
  const tie = score([{ ...bug, split: 'holdout' }], [run(1), run(2, 'P2')]);
  assert.deepEqual(tie.holdout, { caught: 0, total: 2, recall: 0, noise: null, importantNoise: null, cleanReviews: 0 });
});

test('reject incomplete trials, invalid findings, and non-bijective matches', () => {
  assert.throws(() => score([clean, bug], [run(1)]));
  for (const rows of [[run(1), run(1)], [run(2)], [], [run(1, 'P3')]]) {
    assert.throws(() => score([bug], rows));
  }
  for (const patch of [{ expectedId: 'a' }, { expectedId: 'c' }, { findingIndex: 0 }, { findingIndex: 2 }]) {
    const trial = run(1);
    Object.assign(trial.matches[1], patch);
    assert.throws(() => score([bug], [trial]));
  }
  assert.throws(() => score([clean], [{ ...run(1), caseId: 'clean', matches: [], dismissed: [1, 1] }]));
});

const EMPTY = sha256Json([]);
const LESSONS = sha256Json([{ sourceId: 'bug', text: 'lesson' }]);
const OTHER_LESSONS = sha256Json([{ sourceId: 'bug', text: 'other' }]);
const report = (metrics, lessonsHash = EMPTY, extra = {}) => ({ datasetHash: 'a'.repeat(64), selectedHash: 'b'.repeat(64),
  lessonsHash, profile: 'codex', split: 'dev', trials: 1, failedLanes: 0, rejectedMatches: 0,
  allLanesFailedTrials: 0, metrics, ...extra });

test('compare reports only for paired trials of the same suite', () => {
  const a = report(score([bug], [run(1, 'P2')]));
  const b = report(score([bug], [run(1)]));
  assert.deepEqual(compare(a, b).dev, { recall: 0.5, noise: null, importantNoise: null });
  for (const key of ['datasetHash', 'selectedHash', 'profile', 'trials', 'split']) {
    assert.throws(() => compare(a, { ...b, [key]: key === 'trials' ? 2 : 'other' }), /incompatible/);
  }
});

test('compare accepts the empty baseline against a lessons arm but not two different lesson sets', () => {
  const metrics = score([bug], [run(1)]);
  assert.doesNotThrow(() => compare(report(metrics), report(metrics, LESSONS)));
  assert.doesNotThrow(() => compare(report(metrics, LESSONS), report(metrics, LESSONS)));
  assert.throws(() => compare(report(metrics, LESSONS), report(metrics, OTHER_LESSONS)), /incompatible lessonsHash/);
  assert.throws(() => compare(report(metrics, LESSONS), report(metrics)), /incompatible lessonsHash/);
  assert.throws(() => compare(report(metrics, 'def'), report(metrics, LESSONS)), /incompatible lessonsHash/);
});

test('compare surfaces review counts and rejects trials where every lane failed', () => {
  const metrics = score([bug], [run(1)]);
  const result = compare(report(metrics, EMPTY, { failedLanes: 2, rejectedMatches: 1 }), report(metrics, LESSONS));
  assert.deepEqual(result.failedLanes, { before: 2, after: 0 });
  assert.deepEqual(result.rejectedMatches, { before: 1, after: 0 });
  assert.throws(() => compare(report(metrics, EMPTY, { allLanesFailedTrials: 1 }), report(metrics)), /every reviewer lane failed/);
});

test('compare reports synthesisFailedTrials and treats old reports without it as zero', () => {
  const metrics = score([bug], [run(1)]);
  const counted = compare(report(metrics, EMPTY, { synthesisFailedTrials: 2 }), report(metrics, LESSONS));
  assert.deepEqual(counted.synthesisFailedTrials, { before: 2, after: 0 });
  const old = compare(report(metrics), report(metrics, LESSONS, { synthesisFailedTrials: 1 }));
  assert.deepEqual(old.synthesisFailedTrials, { before: 0, after: 1 });
});

test('compare rejects invalid synthesisFailedTrials values', () => {
  const metrics = score([bug], [run(1)]);
  for (const value of [-1, 'x']) {
    assert.throws(() => compare(report(metrics, EMPTY, { synthesisFailedTrials: value }), report(metrics)), /invalid synthesisFailedTrials/);
    assert.throws(() => compare(report(metrics), report(metrics, LESSONS, { synthesisFailedTrials: value })), /invalid synthesisFailedTrials/);
  }
});
