import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFile, execFileSync } from 'node:child_process';
import { createServer } from 'node:http';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { fileURLToPath } from 'node:url';
import { sha256Json } from './dataset.mjs';

const cli = fileURLToPath(new URL('./cli.mjs', import.meta.url));
const execFileAsync = promisify(execFile);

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

test('pull-lessons previews without writing, refuses existing outputs and wrong hashes, and pins the sidecar', async t => {
  const home = mkdtempSync(join(tmpdir(), 'review-home-'));
  const cwd = mkdtempSync(join(tmpdir(), 'review-repo-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  t.after(() => rmSync(home, { recursive: true, force: true }));
  const exec = (bin, ...args) => execFileSync(bin, args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
  const git = (...args) => exec('git', ...args);
  git('init', '-q');
  git('config', 'user.name', 'test');
  git('config', 'user.email', 'test@example.com');
  git('remote', 'add', 'origin', 'https://github.com/acme/app.git');
  function commit(value) {
    writeFileSync(join(cwd, 'file'), value + '\n');
    git('add', 'file');
    git('commit', '-qm', value);
    return git('rev-parse', 'HEAD');
  }
  const base = commit('start'), head = commit('bug'), fix = commit('fix typo');
  writeFileSync(join(cwd, 'spec.json'), JSON.stringify({ id: 'bad', base, head, fix, expected: [{ id: 'a', file: 'file', line: 1, description: 'typo' }] }));
  execFileSync(process.execPath, [cli, 'add', '.', 'cases.json', 'spec.json'], { cwd, stdio: 'pipe' });

  let lessonRows = [];
  const server = createServer((req, res) => {
    req.resume();
    req.on('end', () => {
      res.setHeader('content-type', 'application/json');
      res.end(JSON.stringify({ results: lessonRows }));
    });
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  mkdirSync(join(home, '.pi', 'agent'), { recursive: true });
  writeFileSync(join(home, '.pi', 'agent', 'settings.json'), JSON.stringify({
    hippocampus: { enabled: true, baseUrl: `http://127.0.0.1:${server.address().port}`, userId: 'u', recallLegacyCwd: false },
  }));
  lessonRows = [{ id: 'r1', memory: '[review-lesson acme/app] sourceId:bad Check the typo.', user_id: 'u' }];

  const out = join(cwd, 'lessons.json');
  const sidecar = out + '.sha256';
  const pull = (...extra) => execFileAsync(process.execPath, [cli, 'pull-lessons', cwd, join(cwd, 'cases.json'), out, ...extra],
    { env: { ...process.env, HOME: home }, encoding: 'utf8' });
  const refusal = async (...extra) => {
    try { await pull(...extra); } catch (error) { return error; }
    assert.fail('pull-lessons should have refused');
  };

  const preview = await refusal();
  const { preview: previewLessons, lessonsHash } = JSON.parse(preview.stdout);
  assert.deepEqual(previewLessons, [{ sourceId: 'bad', text: 'Check the typo.' }]);
  assert.equal(lessonsHash, sha256Json(previewLessons));
  assert.match(preview.stderr, /wrote nothing/);
  assert.equal(existsSync(out), false);
  assert.equal(existsSync(sidecar), false);

  const wrong = await refusal('--approved', '0'.repeat(64));
  assert.match(wrong.stderr, /differs from approved/);
  assert.equal(existsSync(out), false);
  assert.equal(existsSync(sidecar), false);

  writeFileSync(out, 'keep');
  const existingOut = await refusal('--approved', lessonsHash);
  assert.match(existingOut.stderr, /Refusing to overwrite/);
  assert.equal(readFileSync(out, 'utf8'), 'keep');
  assert.equal(existsSync(sidecar), false);
  rmSync(out);

  writeFileSync(sidecar, 'keep');
  const existingSidecar = await refusal('--approved', lessonsHash);
  assert.match(existingSidecar.stderr, /Refusing to overwrite/);
  assert.equal(readFileSync(sidecar, 'utf8'), 'keep');
  assert.equal(existsSync(out), false);
  rmSync(sidecar);

  const written = JSON.parse((await pull('--approved', lessonsHash)).stdout);
  assert.equal(written.lessonsHash, lessonsHash);
  assert.equal(readFileSync(sidecar, 'utf8').trim(), lessonsHash);
  assert.deepEqual(JSON.parse(readFileSync(out, 'utf8')), previewLessons);
  assert.equal(sha256Json(JSON.parse(readFileSync(out, 'utf8'))), lessonsHash);
});
