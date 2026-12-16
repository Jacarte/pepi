import test from 'node:test';
import assert from 'node:assert/strict';
import { parseLessonRow, pullLessons, snapshotLessons } from './lessons.mjs';

const slug = 'github.com/acme/app';
const row = (text, id = 'r1') => ({ id, memory: text, user_id: 'u' });
const tagged = (source, text) => `[review-lesson ${slug}] sourceId:${source} ${text}`;
const cases = [
  { id: 'cache-1', split: 'dev' },
  { id: 'hold-1', split: 'holdout' },
];
const config = { enabled: true, baseUrl: 'https://h.example', userId: 'u', requestTimeoutMs: 1000,
  recallLimit: 5, recallEveryNTurns: 3, recallLegacyCwd: false, legacyUserIds: [], recallExclude: [], recallExcludeInvalid: 0 };
const identity = { projectId: 'git:' + slug, userId: 'u:project:x', readUserIds: ['u:project:x'] };
const fetcherWith = rows => async () => new Response(JSON.stringify({ results: rows }), { status: 200 });

test('parses only rows tagged for this project with a sourceId', () => {
  assert.deepEqual(parseLessonRow(tagged('cache-1', 'Check expiry.'), slug), { sourceId: 'cache-1', text: 'Check expiry.' });
  assert.throws(() => parseLessonRow('Check expiry.', slug), /lacks/);
  assert.throws(() => parseLessonRow(`[review-lesson github.com/acme/other] sourceId:cache-1 x`, slug), /another project/);
  assert.throws(() => parseLessonRow(`[review-lesson ${slug}] Check expiry.`, slug), /lacks/);
  assert.throws(() => parseLessonRow(tagged('cache-1', 'x'.repeat(1001)), slug), /exceeds/);
});

test('snapshot dedupes identical lessons and refuses holdout, unknown and conflicting sources', () => {
  const dup = [{ sourceId: 'cache-1', text: 'a' }, { sourceId: 'cache-1', text: 'a' }];
  assert.deepEqual(snapshotLessons(dup, cases), [{ sourceId: 'cache-1', text: 'a' }]);
  assert.throws(() => snapshotLessons([{ sourceId: 'hold-1', text: 'a' }], cases), /holdout/);
  assert.throws(() => snapshotLessons([{ sourceId: 'nope', text: 'a' }], cases), /unknown/);
  assert.throws(() => snapshotLessons([{ sourceId: 'cache-1', text: 'a' }, { sourceId: 'cache-1', text: 'b' }], cases), /conflicting/);
});

test('pullLessons keeps only valid project rows and reports skipped ones', async () => {
  const requests = [];
  const fetcher = async (url, init) => {
    requests.push({ url, body: JSON.parse(init.body) });
    return new Response(JSON.stringify({ results: [
      row(tagged('cache-1', 'Check expiry.'), 'a'),
      row('untagged note', 'b'),
      row(`[review-lesson github.com/acme/other] sourceId:cache-1 foreign`, 'c'),
      row(tagged('cache-1', 'Check expiry.'), 'd'),
    ] }), { status: 200 });
  };
  const result = await pullLessons({ config, identity, slug, cases, fetcher });
  assert.deepEqual(result.lessons, [{ sourceId: 'cache-1', text: 'Check expiry.' }]);
  assert.equal(result.skipped, 2);
  assert.equal(requests[0].body.query, `review-lesson ${slug}`);
});

test('pullLessons refuses disabled config and possibly truncated recall', async () => {
  await assert.rejects(pullLessons({ config: { ...config, enabled: false }, identity, slug, cases, fetcher: fetcherWith([]) }), /disabled/);
  const full = Array.from({ length: 20 }, (_, i) => row(tagged('cache-1', 'x' + i), 'r' + i));
  await assert.rejects(pullLessons({ config, identity, slug, cases, fetcher: fetcherWith(full) }), /truncated/);
});
