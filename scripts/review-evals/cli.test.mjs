import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cli = fileURLToPath(new URL('./cli.mjs', import.meta.url));

test('curation rechecks pins and updates eligibility even when added out of order', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'review-cli-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const exec = (bin, ...args) => execFileSync(bin, args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
  const run = (...args) => JSON.parse(exec(process.execPath, cli, ...args));
  const save = (path, data) => writeFileSync(join(cwd, path), JSON.stringify(data));
  const cases = () => JSON.parse(readFileSync(join(cwd, 'cases.json'), 'utf8'));
  const git = (...args) => exec('git', ...args);
  git('init', '-q');
  git('config', 'user.name', 'test');
  git('config', 'user.email', 'test@example.com');
  function commit(value) {
    writeFileSync(join(cwd, 'file'), value + '\n');
    git('add', 'file');
    git('commit', '-qm', value);
    return git('rev-parse', 'HEAD');
  }
  const base = commit('start'), head = commit('bug'), fix = commit('fix typo'), end = commit('later');
  assert.equal(run('discover', '.', '1')[0].fix, fix);
  function add(data) {
    save('spec.json', data);
    return run('add', '.', 'cases.json', 'spec.json');
  }
  const clean = { id: 'later', split: 'holdout', base: fix, head: end, expected: [] };
  add(clean);
  add({ id: 'bad', base, head, fix, expected: [{ id: 'a', file: 'file', line: 1, description: 'typo' }] });
  assert.deepEqual(cases().map(c => c.priorFixes), [[fix], []]);
  assert.deepEqual(run('verify', '.', 'cases.json'), { verified: 2, datasetHash: run('verify', '.', 'cases.json').datasetHash });
  const forged = cases();
  forged[0].priorFixes = [base];
  save('forged.json', forged);
  assert.throws(() => execFileSync(process.execPath, [cli, 'verify', '.', 'forged.json'], { cwd, stdio: 'pipe' }),
    error => /priorFixes changed for later/.test(error.stderr));
  assert.throws(() => add({ ...clean, id: 'dup' }), /Duplicate case head/);
  assert.throws(() => add({ ...clean, base, head: fix }), /Duplicate case id/);
  const tampered = cases();
  tampered[0].diff = tampered[0].diff.replace('+later', '+fabricated');
  save('cases.json', tampered);
  assert.throws(() => add(clean), /Pinned diff changed/);
  assert.throws(() => run('verify', '.', 'cases.json'), /Pinned diff changed/);
  assert.deepEqual(cases(), tampered);
  save('report', { split: 'holdout', metrics: { dev: { misses: [] } } });
  assert.throws(() => run('tune', 'report'), /requires a dev report/);
  save('report', { split: 'dev', metrics: { dev: { misses: [] } } });
  assert.deepEqual(run('tune', 'report').misses, []);
});
