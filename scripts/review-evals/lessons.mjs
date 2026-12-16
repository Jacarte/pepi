// Host-only: reads frozen review lessons from live Hippocampus. Never import this from the Dagger container.
import { createHash } from 'node:crypto';
import { recall } from '../../extensions/hippocampus/core.ts';

const TAG = 'review-lesson';
const LESSON_MAX_CHARS = 1000;
const RECALL_LIMIT = 20;
const ROW = /^\[review-lesson ([^\]\s]+)\] sourceId:([a-zA-Z0-9][a-zA-Z0-9._-]{0,99}) ([^\n]+)$/;

// Parses one recalled row. Throws a reason string for rows that must not become lessons.
export function parseLessonRow(text, slug) {
  const match = ROW.exec(text);
  if (!match) throw new Error('row lacks a review-lesson tag or sourceId');
  if (match[1] !== slug) throw new Error('row belongs to another project');
  if (match[3].length > LESSON_MAX_CHARS) throw new Error('lesson text exceeds ' + LESSON_MAX_CHARS + ' characters');
  return { sourceId: match[2], text: match[3] };
}

// Keeps identical duplicates, refuses conflicting texts for one source, and refuses holdout or unknown sources.
export function snapshotLessons(rows, cases) {
  const bySource = new Map(cases.map(c => [c.id, c]));
  const seen = new Map();
  const lessons = [];
  for (const row of rows) {
    const source = bySource.get(row.sourceId);
    if (!source) throw new Error('unknown sourceId ' + row.sourceId);
    if (source.split === 'holdout') throw new Error('holdout case cannot supply lessons: ' + row.sourceId);
    const previous = seen.get(row.sourceId);
    if (previous === undefined) {
      seen.set(row.sourceId, row.text);
      lessons.push(row);
    } else if (previous !== row.text) {
      throw new Error('conflicting lessons for sourceId ' + row.sourceId);
    }
  }
  return lessons;
}

// Recalls with the same eligibility and redaction as the plugin, then keeps only rows that parse for this project.
export async function pullLessons({ config, identity, slug, cases, fetcher = fetch }) {
  if (!config.enabled) throw new Error('Hippocampus is disabled in settings');
  const skipped = [];
  const recalled = await recall({ ...config, recallLimit: RECALL_LIMIT }, identity, `${TAG} ${slug}`, fetcher, {
    skip: row => {
      try { parseLessonRow(row.memory, slug); return undefined; } catch (error) { return error.message; }
    },
    skipped,
  });
  if (recalled.length >= RECALL_LIMIT) throw new Error('lesson recall may be truncated; narrow the lesson set');
  const rows = recalled.map(row => parseLessonRow(row.memory, slug));
  return { lessons: snapshotLessons(rows, cases), skipped: skipped.length };
}

export function snapshotHash(text) {
  return createHash('sha256').update(text).digest('hex');
}
