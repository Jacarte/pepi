import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';

function git(repo, ...args) {
  return execFileSync('git', ['--no-replace-objects', '-C', repo, '-c', 'core.quotePath=false', ...args], {
    encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], maxBuffer: 8 * 1024 * 1024,
  });
}

function resolve(repo, ref) {
  if (typeof ref !== 'string' || !ref.trim()) throw new Error('Missing Git revision');
  return git(repo, 'rev-parse', '--verify', '--end-of-options', ref + '^{commit}').trim();
}

function patch(repo, base, head, context) {
  return git(repo, 'diff', '--no-color', '--no-ext-diff', '--no-textconv', '--no-renames',
    '--src-prefix=a/', '--dst-prefix=b/', '--unified=' + context, base, head, '--');
}

const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

// Track hunk counts so an added line starting with "++ b/" cannot change the path.
export function changedLines(diff) {
  const result = new Map();
  let file, line, left = 0, right = 0;
  for (const row of diff.split('\n')) {
    if (row.startsWith('\\ ')) continue;
    if (left || right) {
      if (row[0] === '+') {
        if (!file) throw new Error('Missing or unsupported post-image path');
        if (!result.has(file)) result.set(file, new Set());
        result.get(file).add(line);
      }
      if (row[0] !== '-') { line++; right--; }
      if (row[0] !== '+') left--;
      if (!/^[+ -]/.test(row) || left < 0 || right < 0) throw new Error('Malformed diff hunk');
    } else if (row.startsWith('diff --git ')) file = undefined;
    else if (row.startsWith('+++ b/')) file = row.slice(6).replace(/\t$/, '');
    else if (row.startsWith('@@')) {
      const match = row.match(hunk);
      if (!match) throw new Error('Malformed diff header');
      left = Number(match[2] ?? 1);
      line = Number(match[3]);
      right = Number(match[4] ?? 1);
    }
  }
  if (left || right) throw new Error('Truncated diff hunk');
  return result;
}

const validId = value => typeof value === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$/.test(value);
const sha = value => typeof value === 'string' && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(value);
const exact = (obj, keys) => obj && Object.keys(obj).sort().join(' ') === keys;

export function validateCase(c) {
  const keys = c?.priorFixes === undefined ? 'base diff expected fix head id split' : 'base diff expected fix head id priorFixes split';
  if (!exact(c, keys) || !validId(c.id) ||
      (c.priorFixes !== undefined && (!Array.isArray(c.priorFixes) || !c.priorFixes.every(sha) ||
       c.priorFixes.includes(c.fix) || new Set(c.priorFixes).size !== c.priorFixes.length)) ||
      !['dev', 'holdout'].includes(c.split) || !Array.isArray(c.expected) ||
      !sha(c.base) || !sha(c.head) || c.base === c.head ||
      (c.expected.length ? !sha(c.fix) || [c.base, c.head].includes(c.fix) : c.fix !== null) ||
      typeof c.diff !== 'string' || !c.diff.startsWith('diff --git ') || !hunk.test(c.diff.split('\n').find(l => l.startsWith('@@')) ?? '')) {
    throw new Error('Invalid review case: check id, revisions, split, labels and text diff');
  }
  const lines = changedLines(c.diff);
  const seen = new Set();
  for (const f of c.expected) {
    if (!exact(f, 'description file id line') || !validId(f.id) || seen.has(f.id) ||
        typeof f.description !== 'string' || !f.description.trim() ||
        !Number.isSafeInteger(f.line) || f.line < 1 || !lines.get(f.file)?.has(f.line)) {
      throw new Error('Expected a unique finding id, description and changed post-image file/line');
    }
    seen.add(f.id);
  }
  return c;
}

export function isAncestor(repo, older, newer) {
  if (!sha(older) || !sha(newer)) throw new Error('Expected Git SHAs');
  try {
    git(repo, 'merge-base', '--is-ancestor', older, newer);
    return true;
  } catch (error) {
    if (error.status === 1) return false;
    throw error;
  }
}

// Canonical hash of a JSON value. Reports pin content through this helper.
export function sha256Json(value) {
  return createHash('sha256').update(JSON.stringify(value)).digest('hex');
}

// Hashes the complete manifest, including priorFixes, so reports pin the exact curated content.
export function datasetHash(cases) {
  return sha256Json(cases);
}

// Recomputes each case's pinned diff and priorFixes from Git. Replay trusts these fields, so verify them first.
export function verifyManifest(repo, cases) {
  if (!Array.isArray(cases)) throw new Error('Expected a JSON array of cases');
  const fixes = [...new Set(cases.filter(c => c.split === 'dev' && c.fix).map(c => c.fix))];
  for (const c of cases) {
    validateCase(c);
    if (buildCase(repo, c).diff !== c.diff) throw new Error('Pinned diff changed for ' + c.id);
    const recomputed = fixes.filter(fix => isAncestor(repo, fix, c.base)).sort();
    const pinned = [...(c.priorFixes ?? [])].sort();
    if (recomputed.length !== pinned.length || recomputed.some((fix, i) => fix !== pinned[i])) {
      throw new Error('priorFixes changed for ' + c.id);
    }
  }
  return { verified: cases.length, datasetHash: datasetHash(cases) };
}

export function buildCase(repo, { id, base, head, fix = null, expected, split = 'dev' }) {
  base = resolve(repo, base);
  head = resolve(repo, head);
  git(repo, 'merge-base', '--is-ancestor', base, head);
  if (fix !== null) {
    fix = resolve(repo, fix);
    git(repo, 'merge-base', '--is-ancestor', head, fix);
  }
  return validateCase({ id, base, head, fix, expected, split, diff: patch(repo, base, head, 3) });
}

// Suggestions only. Deleted lines can predate the bug, and addition-only fixes may have no leads.
export function discover(repo, limit = 20) {
  if (!Number.isInteger(limit) || limit < 1 || limit > 100) throw new Error('limit must be 1..100');
  const log = git(repo, 'log', '--no-merges', '--min-parents=1', '-i', '--grep=^fix', '--grep=^revert',
    '-n', String(limit), '--format=%H%x00%s', 'HEAD', '--');
  return log.split('\n').filter(Boolean).map(entry => {
    const [fix, subject] = entry.split('\0');
    const parent = fix + '^';
    const candidates = new Set();
    const revert = git(repo, 'show', '-s', '--format=%B', fix).match(/^This reverts commit ([a-f0-9]{40,64})\./m);
    if (revert) candidates.add(revert[1]);
    let file, budget = 12;
    for (const row of patch(repo, parent, fix, 0).split('\n')) {
      if (row.startsWith('diff --git ')) file = undefined;
      if (row.startsWith('--- a/') && !file) file = row.slice(6).replace(/\t$/, '');
      const m = row.match(hunk);
      if (!file || !m || m[2] === '0') continue;
      const blame = git(repo, 'blame', '--porcelain', '-L', m[1] + ',+' + Math.min(20, Number(m[2] ?? 1)), parent, '--', file);
      for (const line of blame.split('\n')) {
        const commit = line.split(' ', 1)[0];
        if (sha(commit)) candidates.add(commit);
      }
      if (!--budget) break;
    }
    return { fix, subject, candidates: [...candidates] };
  });
}
