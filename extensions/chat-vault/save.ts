import { existsSync, readFileSync } from "node:fs";
import { basename, join } from "node:path";
import {
  branchFromSessionFile, extractBlock, frontmatterValue, hasConversation, kebab, latestCompactionSummary, localDate,
  parseProposal, proposalPrompt, projectName, redact, renderConversation, renderNote, updateNote,
} from "./core.ts";
import type { ChatEntry, ChatVaultConfig } from "./core.ts";
import { readIndex, replaceQueued, readQueue, writeFileAtomic, writeIndex } from "./store.ts";
import type { QueueItem } from "./store.ts";

const LLM_TIMEOUT_MS = 30_000;
const TRANSCRIPT_LIMIT = 12_000;
const MAX_ATTEMPTS = 10;

/** Plain data captured synchronously from the session; never holds a live ctx. */
export interface ChatSnapshot {
  sessionId: string;
  sessionFile?: string;
  leafId?: string;
  cwd: string;
  model: string;
  entries: ChatEntry[];
  isSubagent: boolean;
  parentSessionId?: string;
  compactionSummary?: string;
}

export interface SaveDeps {
  config: ChatVaultConfig;
  complete: (prompt: string, signal: AbortSignal) => Promise<string>;
  now?: Date;
}

export type SaveOutcome = { status: "skipped"; reason: string } | { status: "saved"; path: string };

interface ExistingNote { rel: string; text: string }

export function errorText(error: unknown): string {
  const text = error instanceof Error ? error.message : String(error);
  return redact(text.split("\n")[0]).slice(0, 200);
}

/** The note the index maps this session to, read fresh from disk; undefined when there is none. */
function readExistingNote(vaultDir: string, stateDir: string, sessionId: string): ExistingNote | undefined {
  const rel = readIndex(stateDir)[sessionId];
  if (!rel || !existsSync(join(vaultDir, rel))) return undefined;
  return { rel, text: readFileSync(join(vaultDir, rel), "utf8") };
}

function allocateNotePath(vaultDir: string, project: string, date: string, title: string): string {
  const folder = join("chats", project);
  const base = `${date}-${kebab(title)}`;
  let name = base;
  for (let suffix = 2; existsSync(join(vaultDir, folder, `${name}.md`)); suffix++) name = `${base}-${suffix}`;
  return join(folder, `${name}.md`);
}

/** Writes or refreshes the note for one session. Throws on failure so the caller can queue it. */
export async function saveChat(snapshot: ChatSnapshot, deps: SaveDeps): Promise<SaveOutcome> {
  const { config } = deps;
  const { vaultDir, stateDir } = config;
  if (!vaultDir) return { status: "skipped", reason: "disabled" };
  if (snapshot.isSubagent && !config.includeSubagents) return { status: "skipped", reason: "subagent" };
  if (!hasConversation(snapshot.entries)) return { status: "skipped", reason: "empty" };

  const now = deps.now ?? new Date();
  const date = localDate(now);
  const before = readExistingNote(vaultDir, stateDir, snapshot.sessionId);

  const conversation = redact(renderConversation(snapshot.entries, config.full));
  const summary = (snapshot.compactionSummary ?? latestCompactionSummary(snapshot.entries))?.trim() || undefined;
  const needTitle = !(before && frontmatterValue(before.text, "title"));
  const needTldr = !summary && !(before && extractBlock(before.text, "tldr"));

  let proposal = { title: "", tldr: "" };
  if (needTitle || needTldr) {
    const signal = AbortSignal.timeout(LLM_TIMEOUT_MS);
    proposal = parseProposal(await deps.complete(proposalPrompt(summary ?? conversation.slice(0, TRANSCRIPT_LIMIT)), signal));
    if (needTldr && !proposal.tldr) throw new Error("chat-vault: proposal has no tldr");
  }

  // Re-read after the await: the user may have edited the note, or another run may have created it.
  const note = readExistingNote(vaultDir, stateDir, snapshot.sessionId);
  const existingTitle = note && frontmatterValue(note.text, "title");
  const existingTldr = note && extractBlock(note.text, "tldr");
  const title = redact(existingTitle || proposal.title).trim();
  const tldr = redact(summary || existingTldr || proposal.tldr).trim();
  if (!title) throw new Error("chat-vault: note has no title");

  const project = projectName(snapshot.cwd);
  const rel = note ? note.rel : allocateNotePath(vaultDir, project, date, title);
  const index = readIndex(stateDir);
  const parentRel = snapshot.isSubagent && snapshot.parentSessionId ? index[snapshot.parentSessionId] : undefined;
  const parentNote = snapshot.isSubagent && snapshot.parentSessionId
    ? (parentRel ? basename(parentRel, ".md") : snapshot.parentSessionId)
    : undefined;

  const text = note
    ? updateNote(note.text, { tldr, conversation, updated: date })
    : renderNote({ title, sessionId: snapshot.sessionId, project, date, model: snapshot.model, tldr, conversation, parentNote });

  writeFileAtomic(join(vaultDir, rel), text);
  // No await between this read and the write, so other runtimes in this process cannot interleave here.
  writeIndex(stateDir, { ...readIndex(stateDir), [snapshot.sessionId]: rel });
  return { status: "saved", path: rel };
}

/** Durable queue entry for one session; the compaction summary is redacted before it reaches disk. */
export function queueSnapshot(stateDir: string, snapshot: ChatSnapshot, reason: string, error: string, now = new Date()): void {
  replaceQueued(stateDir, snapshot.sessionId, {
    sessionId: snapshot.sessionId, sessionFile: snapshot.sessionFile, leafId: snapshot.leafId,
    cwd: snapshot.cwd, model: snapshot.model, isSubagent: snapshot.isSubagent,
    parentSessionId: snapshot.parentSessionId,
    compactionSummary: snapshot.compactionSummary === undefined ? undefined : redact(snapshot.compactionSummary),
    reason, error, attempts: 0, queuedAt: now.toISOString(),
  });
}

/** Saves now; on any failure queues the session for a retry and reports it instead of throwing. */
export async function saveOrQueue(snapshot: ChatSnapshot, deps: SaveDeps, reason: string): Promise<SaveOutcome | { status: "queued"; error: string }> {
  try {
    const outcome = await saveChat(snapshot, deps);
    replaceQueued(deps.config.stateDir, snapshot.sessionId, undefined);
    return outcome;
  } catch (error) {
    const message = errorText(error);
    queueSnapshot(deps.config.stateDir, snapshot, reason, message, deps.now);
    return { status: "queued", error: message };
  }
}

/** Rebuilds the snapshot from the session file and saves it again. */
export async function retryQueued(item: QueueItem, deps: SaveDeps): Promise<SaveOutcome> {
  if (!item.sessionFile || !existsSync(item.sessionFile)) throw new Error("chat-vault: session file is missing");
  const branch = branchFromSessionFile(readFileSync(item.sessionFile, "utf8"), item.leafId);
  return saveChat({
    sessionId: item.sessionId, sessionFile: item.sessionFile, leafId: item.leafId, cwd: item.cwd,
    model: item.model, entries: branch.entries, isSubagent: item.isSubagent,
    parentSessionId: item.parentSessionId,
    compactionSummary: item.compactionSummary,
  }, deps);
}

/** Retries queued sessions other than `exceptSessionId`; entries that keep failing are dropped after MAX_ATTEMPTS. */
export async function drainChatQueue(stateDir: string, exceptSessionId: string | undefined, retry: (item: QueueItem) => Promise<SaveOutcome>): Promise<void> {
  for (const item of readQueue(stateDir)) {
    if (item.sessionId === exceptSessionId) continue;
    try {
      await retry(item);
      replaceQueued(stateDir, item.sessionId, undefined);
    } catch (error) {
      const attempts = item.attempts + 1;
      replaceQueued(stateDir, item.sessionId, attempts >= MAX_ATTEMPTS ? undefined : { ...item, attempts, error: errorText(error) });
    }
  }
}
