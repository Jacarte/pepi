import assert from 'node:assert/strict';
import { sha256Json } from './dataset.mjs';

const important = finding => finding.severity === 'P0' || finding.severity === 'P1';
const positive = n => Number.isSafeInteger(n) && n > 0;
const text = s => typeof s === 'string' && s.trim().length > 0;
const ratio = (count, total) => total ? count / total : null;

function gradeTrial(row, { trial, findings, matches, dismissed = [] }) {
  assert(positive(trial) && !row.trials.has(trial), 'invalid or duplicate trial');
  row.trials.add(trial);
  assert(Array.isArray(findings) && Array.isArray(matches) && Array.isArray(dismissed), 'invalid review');
  for (const f of findings) {
    assert(text(f.file) && positive(f.line) && text(f.explanation) &&
      (important(f) || f.severity === 'P2'), 'invalid finding');
  }
  const used = new Set();
  function take(index) {
    assert(Number.isInteger(index) && index >= 0 && index < findings.length &&
      !used.has(index), 'invalid or repeated finding index');
    used.add(index);
  }

  if (!row.hits.size) {
    assert(!matches.length, 'clean controls cannot have matches');
    dismissed.forEach(take);
    row.noise += findings.length - used.size;
    row.importantNoise += findings.filter((f, index) => !used.has(index) && important(f)).length;
    return;
  }
  assert(!dismissed.length, 'only clean controls allow dismissals');
  const matched = new Set();
  for (const { expectedId, findingIndex } of matches) {
    assert(row.hits.has(expectedId) && !matched.has(expectedId), 'unknown or repeated expected id');
    matched.add(expectedId);
    take(findingIndex);
    if (important(findings[findingIndex])) row.hits.set(expectedId, row.hits.get(expectedId) + 1);
  }
}

// A finding needs a strict majority of important votes. Pool noise by clean review.
export function score(cases, runs) {
  assert(Array.isArray(cases) && cases.length && Array.isArray(runs) && runs.length, 'empty evaluation');
  const rows = new Map();
  for (const { id, split, expected } of cases) {
    assert(text(id) && !rows.has(id) && ['dev', 'holdout'].includes(split) && Array.isArray(expected),
      'invalid or repeated case');
    const hits = new Map();
    for (const item of expected) {
      assert(text(item.id) && !hits.has(item.id), 'invalid or repeated expected id');
      hits.set(item.id, 0);
    }
    rows.set(id, { split, hits, trials: new Set(), noise: 0, importantNoise: 0 });
  }
  for (const run of runs) {
    assert(rows.has(run.caseId), 'unknown case');
    gradeTrial(rows.get(run.caseId), run);
  }
  const trials = runs.length / cases.length;
  for (const row of rows.values()) {
    assert(row.trials.size === trials && [...row.trials].every(t => t <= trials),
      'every case needs the same consecutive trials starting at 1');
  }
  function summarize(split) {
    let caught = 0, total = 0, noise = 0, importantNoise = 0, cleanReviews = 0;
    const misses = [];
    for (const [caseId, row] of rows) {
      if (row.split !== split) continue;
      if (!row.hits.size) cleanReviews += trials;
      noise += row.noise;
      importantNoise += row.importantNoise;
      for (const [expectedId, hits] of row.hits) {
        total++;
        if (hits > trials / 2) caught++;
        else if (split === 'dev') misses.push({ caseId, expectedId, hits, trials });
      }
    }
    return { caught, total, recall: ratio(caught, total), noise: ratio(noise, cleanReviews),
      importantNoise: ratio(importantNoise, cleanReviews), cleanReviews, ...(split === 'dev' ? { misses } : {}) };
  }
  return { dev: summarize('dev'), holdout: summarize('holdout') };
}

const digest = value => typeof value === 'string' && /^[0-9a-f]{64}$/.test(value);
const EMPTY_LESSONS_HASH = sha256Json([]);

// Counts shown by compare. Any trial where every reviewer lane failed is a silent miss, so it fails the comparison.
function reviewHealth(report) {
  assert(Number.isSafeInteger(report.failedLanes) && report.failedLanes >= 0 &&
    Number.isSafeInteger(report.rejectedMatches) && report.rejectedMatches >= 0, 'missing review counts');
  assert(report.allLanesFailedTrials === 0, 'trial with every reviewer lane failed');
  // Reports written before synthesisFailedTrials existed have no count, so an absent field means zero.
  const synthesisFailedTrials = report.synthesisFailedTrials ?? 0;
  assert(Number.isSafeInteger(synthesisFailedTrials) && synthesisFailedTrials >= 0, 'invalid synthesisFailedTrials');
  return { failedLanes: report.failedLanes, rejectedMatches: report.rejectedMatches, synthesisFailedTrials };
}

export function compare(before, after) {
  for (const key of ['datasetHash', 'selectedHash']) {
    assert(before[key] === after[key] && digest(before[key]), 'incompatible ' + key);
  }
  for (const key of ['profile', 'split']) {
    assert(before[key] === after[key] && text(before[key]), 'incompatible ' + key);
  }
  assert(before.trials === after.trials && positive(before.trials), 'incompatible trials');
  // The baseline arm has no frozen lessons, so it records the empty list. Otherwise both arms must share one lesson set.
  assert(digest(before.lessonsHash) && digest(after.lessonsHash) &&
    (before.lessonsHash === EMPTY_LESSONS_HASH || before.lessonsHash === after.lessonsHash), 'incompatible lessonsHash');
  function delta(split) {
    const a = before.metrics[split], b = after.metrics[split];
    assert(a.total === b.total && a.cleanReviews === b.cleanReviews, 'incompatible denominators');
    const result = {};
    for (const key of ['recall', 'noise', 'importantNoise']) {
      const measured = key === 'recall' ? a.total : a.cleanReviews;
      assert(measured ? Number.isFinite(a[key]) && Number.isFinite(b[key]) :
        a[key] === null && b[key] === null, 'invalid metric ' + key);
      result[key] = measured ? b[key] - a[key] : null;
    }
    return result;
  }
  const beforeHealth = reviewHealth(before), afterHealth = reviewHealth(after);
  return { dev: delta('dev'), holdout: delta('holdout'),
    failedLanes: { before: beforeHealth.failedLanes, after: afterHealth.failedLanes },
    rejectedMatches: { before: beforeHealth.rejectedMatches, after: afterHealth.rejectedMatches },
    synthesisFailedTrials: { before: beforeHealth.synthesisFailedTrials, after: afterHealth.synthesisFailedTrials } };
}
