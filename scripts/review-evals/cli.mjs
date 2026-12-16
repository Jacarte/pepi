import { existsSync, readFileSync, renameSync, unlinkSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { buildCase, discover, isAncestor, sha256Json, validateCase, verifyManifest } from './dataset.mjs';
import { readConfig, resolveIdentity } from '../../extensions/hippocampus/core.ts';
import { pullLessons } from './lessons.mjs';
import { compare } from './score.mjs';

const read = path => JSON.parse(readFileSync(path, 'utf8'));

function add(repo, manifest, input) {
  const next = buildCase(repo, read(input));
  // Serialize curators and replace the old manifest only after every check passes.
  const temp = manifest + '.tmp';
  writeFileSync(temp, '', { flag: 'wx', mode: 0o600 });
  try {
    let cases;
    try {
      cases = read(manifest);
    } catch (error) {
      if (error.code !== 'ENOENT') throw error;
      cases = [];
    }
    if (!Array.isArray(cases)) throw new Error('Expected a JSON array of cases');
    for (const c of cases) {
      validateCase(c);
      if (buildCase(repo, c).diff !== c.diff) throw new Error('Pinned diff changed for ' + c.id);
    }
    cases.push(next);
    for (const key of ['id', 'head']) {
      if (new Set(cases.map(c => c[key])).size !== cases.length) throw new Error('Duplicate case ' + key);
    }
    const fixes = new Set(cases.filter(c => c.split === 'dev' && c.fix).map(c => c.fix));
    for (const c of cases) {
      c.priorFixes = [...fixes].filter(fix => isAncestor(repo, fix, c.base)).sort();
      validateCase(c);
    }
    writeFileSync(temp, JSON.stringify(cases, null, 2) + '\n');
    renameSync(temp, manifest);
    return { added: next.id, count: cases.length };
  } catch (error) {
    unlinkSync(temp);
    throw error;
  }
}

// Pins the manifest content for every report. Replay trusts priorFixes, so verify them before use.
function verify(repo, manifest) {
  return verifyManifest(repo, read(manifest));
}

// Reads live memory on the host only. Replay and Dagger never receive Hippocampus credentials.
// The preview prints lesson texts and their lessonsHash; nothing is written unless --approved repeats that hash.
async function pullLessonsCommand(repo, manifest, out, approvedHash) {
  const cases = read(manifest);
  if (!Array.isArray(cases)) throw new Error('Expected a JSON array of cases');
  cases.forEach(validateCase);
  const config = readConfig(join(homedir(), '.pi', 'agent'));
  const identity = resolveIdentity(config, repo);
  const prefix = 'git:github.com/';
  if (!identity.projectId.startsWith(prefix)) throw new Error('pull-lessons needs a github.com origin');
  if (approvedHash !== undefined && (existsSync(out) || existsSync(out + '.sha256'))) {
    throw new Error('Refusing to overwrite an existing snapshot: ' + out);
  }
  const { lessons, skipped } = await pullLessons({ config, identity, slug: identity.projectId.slice(prefix.length), cases });
  const lessonsHash = sha256Json(lessons);
  if (approvedHash === undefined) {
    console.log(JSON.stringify({ preview: lessons, skipped, lessonsHash }, null, 2));
    throw new Error('pull-lessons wrote nothing; review the lesson texts above, then rerun with --approved ' + lessonsHash);
  }
  // Recall runs again at write time; the approved hash must match what the user reviewed in the preview.
  if (approvedHash !== lessonsHash) throw new Error('re-recalled lessons hash ' + lessonsHash + ' differs from approved ' + approvedHash + '; nothing written');
  // The sidecar pins the same canonical hash as the lessonsHash in every report.
  const text = JSON.stringify(lessons, null, 2) + '\n';
  writeFileSync(out, text, { flag: 'wx', mode: 0o600 });
  try {
    writeFileSync(out + '.sha256', lessonsHash + '\n', { flag: 'wx', mode: 0o600 });
  } catch (error) {
    unlinkSync(out);
    throw error;
  }
  return { lessons: lessons.length, skipped, lessonsHash, snapshot: out };
}

function tune(report) {
  const misses = report.metrics?.dev?.misses;
  if (report.split !== 'dev' || !Array.isArray(misses)) throw new Error('Tuning requires a dev report');
  return {
    misses: misses.map(({ caseId, expectedId, hits, trials }) => ({ caseId, expectedId, hits, trials })),
    guidance: 'Verify each missed bug against its fix. Write a short trigger, failure mode and check as {sourceId: caseId, text: lesson}. Save the reviewed array separately. Compare against the same dev baseline before evaluating holdout.',
  };
}

async function main([command, ...args]) {
  const [a, b, c] = args;
  if (command === 'pull-lessons' && (args.length === 3 || (args.length === 5 && args[3] === '--approved'))) {
    return pullLessonsCommand(a, b, c, args[4]);
  }
  if (command === 'discover' && [1, 2].includes(args.length)) return discover(a, b === undefined ? undefined : Number(b));
  if (command === 'add' && args.length === 3) return add(a, b, c);
  if (command === 'compare' && args.length === 2) return compare(read(a), read(b));
  if (command === 'tune' && args.length === 1) return tune(read(a));
  if (command === 'verify' && args.length === 2) return verify(a, b);
  throw new Error('Usage: cli.mjs discover REPO [limit] | add REPO MANIFEST CASE_JSON | verify REPO MANIFEST | pull-lessons REPO MANIFEST OUT [--approved LESSONS_HASH] | compare BEFORE AFTER | tune REPORT');
}

try {
  console.log(JSON.stringify(await main(process.argv.slice(2)), null, 2));
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
