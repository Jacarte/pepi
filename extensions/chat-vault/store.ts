import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { randomUUID } from "node:crypto";
import { dirname, join } from "node:path";

export function writeFileAtomic(path: string, text: string): void {
  mkdirSync(dirname(path), { recursive: true });
  const temporary = `${path}.${process.pid}.${randomUUID()}.tmp`;
  writeFileSync(temporary, text);
  renameSync(temporary, path);
}

function readJson<T>(path: string, fallback: T): T {
  try {
    return JSON.parse(readFileSync(path, "utf8")) as T;
  } catch {
    return fallback;
  }
}

/** session_id -> note path relative to the vault root. */
export type ChatIndex = Record<string, string>;

export function readIndex(stateDir: string): ChatIndex {
  return readJson<ChatIndex>(join(stateDir, "index.json"), {});
}

export function writeIndex(stateDir: string, index: ChatIndex): void {
  writeFileAtomic(join(stateDir, "index.json"), `${JSON.stringify(index, null, 2)}\n`);
}

export interface QueueItem {
  sessionId: string;
  sessionFile?: string;
  leafId?: string;
  cwd: string;
  model: string;
  isSubagent: boolean;
  parentSessionId?: string;
  compactionSummary?: string;
  reason: string;
  error: string;
  attempts: number;
  queuedAt: string;
}

function queuePath(stateDir: string): string {
  return join(stateDir, "queue.json");
}

export function readQueue(stateDir: string): QueueItem[] {
  return readJson<QueueItem[]>(queuePath(stateDir), []);
}

/** One queued entry per session: sets it, or removes it when `item` is undefined. */
export function replaceQueued(stateDir: string, sessionId: string, item: QueueItem | undefined): void {
  const rest = readQueue(stateDir).filter((queued) => queued.sessionId !== sessionId);
  const next = item ? [...rest, item] : rest;
  writeFileAtomic(queuePath(stateDir), `${JSON.stringify(next, null, 2)}\n`);
}
