import { existsSync } from "node:fs";
import { homedir } from "node:os";
import { basename, dirname, isAbsolute, join, resolve } from "node:path";

export interface ChatVaultConfig {
  vaultDir: string | undefined;
  stateDir: string;
  includeSubagents: boolean;
  full: boolean;
  isSubagent: boolean;
  parentSessionId: string | undefined;
  /** Set when CHAT_VAULT_DIR was ignored; shown once to the user. */
  configWarning?: string;
}

/** Plain data copied from a session entry; only the fields chat-vault reads. */
export interface ChatEntry {
  type: string;
  id?: string;
  parentId?: string | null;
  summary?: string;
  message?: { role: string; content?: unknown; toolName?: string };
}

export function resolveConfig(env: Record<string, string | undefined>, agentDir: string): ChatVaultConfig {
  const rawVault = env.CHAT_VAULT_DIR?.trim();
  const expanded = rawVault === "~" ? homedir() : rawVault?.startsWith("~/") ? join(homedir(), rawVault.slice(2)) : rawVault;
  const absolute = expanded && isAbsolute(expanded) ? resolve(expanded) : undefined;
  return {
    vaultDir: absolute,
    configWarning: expanded && !absolute ? `chat-vault: ignoring CHAT_VAULT_DIR=${rawVault} (must be an absolute path)` : undefined,
    stateDir: join(agentDir, "chat-vault-state"),
    includeSubagents: env.CHAT_VAULT_INCLUDE_SUBAGENTS === "1",
    full: env.CHAT_VAULT_FULL === "1",
    isSubagent: env.PI_SUBAGENT_CHILD === "1",
    parentSessionId: env.PI_SUBAGENT_PARENT_SESSION?.trim() || undefined,
  };
}

/** Best effort only: arbitrary secrets in prose cannot be detected perfectly. Rules copied from hippocampus/core.ts. */
export function redact(text: string): string {
  return text
    .replace(/-----BEGIN [^-]*PRIVATE KEY-----[\s\S]*?-----END [^-]*PRIVATE KEY-----/g, "[REDACTED PRIVATE KEY]")
    .replace(/\b(Bearer|Basic)\s+[A-Za-z0-9._~+\/-]+=*/gi, "$1 [REDACTED]")
    .replace(/\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[A-Z0-9]{16})\b/g, "[REDACTED]")
    .replace(/\b(?:xox[abposr]-[A-Za-z0-9-]{10,}|npm_[A-Za-z0-9]{20,}|glpat-[A-Za-z0-9_-]{20,}|AIza[0-9A-Za-z_-]{35})/g, "[REDACTED]")
    .replace(/(["']?\b[A-Za-z0-9_]{0,100}(?:api[_-]?key|_token|token(?=["'])|password|passwd|secret|authorization|cookie)["']?\s*[:=]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s,;}]+)/gi, "$1[REDACTED]")
    // Bare TOKEN only as an env-style key, so `maxTokens: 512` and `const token = ...` are left alone.
    .replace(/(\b[A-Z0-9_]*TOKEN\s*=\s*)\S+/g, "$1[REDACTED]")
    .replace(/(https?:\/\/)[^\s/@]+:[^\s/@]+@/gi, "$1[REDACTED]@");
}

/** Lowercase ASCII words joined by dashes, for filenames and folder names. */
export function kebab(text: string, fallback = "chat"): string {
  const slug = text.normalize("NFKD").replace(/[\u0300-\u036f]/g, "").toLowerCase()
    .replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60).replace(/-+$/, "");
  return slug || fallback;
}

export function findGitRoot(cwd: string): string | undefined {
  let directory = resolve(cwd);
  for (;;) {
    if (existsSync(join(directory, ".git"))) return directory;
    const parent = dirname(directory);
    if (parent === directory) return undefined;
    directory = parent;
  }
}

/** Project folder name: basename of the git root, else of the cwd. */
export function projectName(cwd: string): string {
  return kebab(basename(findGitRoot(cwd) ?? resolve(cwd)), "project");
}

export function localDate(date: Date): string {
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

export function latestCompactionSummary(entries: ChatEntry[]): string | undefined {
  return entries.findLast((entry) => entry.type === "compaction" && typeof entry.summary === "string")?.summary;
}

/** A session with no user or assistant message is not saved; pi also writes its session file only after one exists. */
export function hasConversation(entries: ChatEntry[]): boolean {
  return entries.some((entry) => entry.type === "message" && (entry.message?.role === "user" || entry.message?.role === "assistant"));
}

/** Reads one session jsonl file and returns the root-to-leaf branch (or the whole chain when leafId is unknown). */
export function branchFromSessionFile(text: string, leafId: string | undefined): { sessionId: string; cwd: string; entries: ChatEntry[] } {
  const lines = text.split("\n").filter((line) => line.trim());
  const header = JSON.parse(lines[0] ?? "{}") as { type?: string; id?: string; cwd?: string };
  if (header.type !== "session" || !header.id) throw new Error("chat-vault: session file has no session header");
  const byId = new Map<string, ChatEntry>();
  for (const line of lines.slice(1)) {
    let entry: ChatEntry;
    try { entry = JSON.parse(line) as ChatEntry; } catch { continue; } // e.g. a line cut short by a crash
    if (entry.id) byId.set(entry.id, entry);
  }
  const entries: ChatEntry[] = [];
  let cursor = leafId ?? [...byId.keys()].at(-1);
  while (cursor) {
    const entry = byId.get(cursor);
    if (!entry) break;
    entries.unshift(entry);
    cursor = entry.parentId ?? undefined;
  }
  return { sessionId: header.id, cwd: header.cwd ?? "", entries };
}

/** Tool calls become one-line stubs such as `> tool: read foo.ts`. */
export function toolStub(name: string, args: unknown): string {
  const record = args && typeof args === "object" ? args as Record<string, unknown> : {};
  const detail = ["path", "file_path", "command", "pattern", "query", "url"]
    .map((key) => record[key]).find((value) => typeof value === "string" && value.trim());
  const oneLine = typeof detail === "string" ? detail.replace(/\s+/g, " ").trim().slice(0, 120) : "";
  return `> tool: ${name}${oneLine ? ` ${oneLine}` : ""}`;
}

function textOf(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.filter((part) => part?.type === "text" && typeof part.text === "string")
    .map((part) => part.text as string).join("\n\n");
}

/** User and assistant text only; with `full`, system prompts, tool results and thinking are included too. */
export function renderConversation(entries: ChatEntry[], full: boolean): string {
  const blocks: string[] = [];
  for (const entry of entries) {
    if (entry.type !== "message" || !entry.message) continue;
    const { role, content, toolName } = entry.message;
    if (role === "user") {
      const text = textOf(content);
      if (text.trim()) blocks.push(`**User**\n\n${text}`);
    } else if (role === "assistant" && Array.isArray(content)) {
      const items: string[] = [];
      for (const part of content as Array<Record<string, unknown>>) {
        if (part.type === "text" && typeof part.text === "string" && part.text.trim()) items.push(part.text);
        else if (part.type === "toolCall") items.push(toolStub(String(part.name ?? "tool"), part.arguments));
        else if (part.type === "thinking" && full && typeof part.thinking === "string") items.push(`> thinking: ${part.thinking.replace(/\s+/g, " ").trim()}`);
      }
      if (items.length) blocks.push(`**Assistant**\n\n${items.join("\n\n")}`);
    } else if (role === "system" && full) {
      blocks.push(`**System**\n\n${textOf(content)}`);
    } else if (role === "toolResult" && full) {
      blocks.push(`**Tool result: ${toolName ?? "tool"}**\n\n${textOf(content)}`);
    }
  }
  return blocks.length ? blocks.join("\n\n") : "_No messages._";
}

export function proposalPrompt(material: string): string {
  return [
    "Summarize this chat for a personal notes vault.",
    'Reply with only JSON: {"title": "<short title, 3-7 words>", "tldr": "<2-4 sentence summary>"}.',
    "",
    "<chat>",
    material,
    "</chat>",
  ].join("\n");
}

export interface Proposal { title: string; tldr: string }

export function parseProposal(output: string): Proposal {
  const start = output.indexOf("{");
  const end = output.lastIndexOf("}");
  if (start < 0 || end < start) throw new Error("chat-vault: title proposal is not JSON");
  const parsed = JSON.parse(output.slice(start, end + 1)) as { title?: unknown; tldr?: unknown };
  const title = typeof parsed.title === "string" ? parsed.title.replace(/\s+/g, " ").trim() : "";
  if (!title) throw new Error("chat-vault: title proposal has no title");
  return { title, tldr: typeof parsed.tldr === "string" ? parsed.tldr.trim() : "" };
}

export interface NoteInput {
  title: string;
  sessionId: string;
  project: string;
  date: string;
  model: string;
  tldr: string;
  conversation: string;
  parentNote?: string;
}

const BLOCK_HEADINGS = { tldr: "## TL;DR", conversation: "## Conversation" } as const;
export type BlockName = keyof typeof BLOCK_HEADINGS;

function markers(name: BlockName): { start: string; end: string } {
  return { start: `<!-- chat-vault:${name}:start -->`, end: `<!-- chat-vault:${name}:end -->` };
}

/** Text between the markers of one generated section, or undefined when the markers are gone. */
export function extractBlock(text: string, name: BlockName): string | undefined {
  const { start, end } = markers(name);
  const from = text.indexOf(start);
  const to = from < 0 ? -1 : text.indexOf(end, from + start.length);
  if (to < 0) return undefined;
  return text.slice(from + start.length, to).trim();
}

/** Generated text must not contain a marker, or a later save would cut the section at the wrong place. */
function sectionBlock(name: BlockName, content: string): string {
  const { start, end } = markers(name);
  const safe = content.replaceAll("<!-- chat-vault:", "<!-- chat-vault\u200b:");
  return `${start}\n${safe}\n${end}`;
}

/** Replaces only the marked content; text outside the markers is left untouched. */
function replaceBlock(text: string, name: BlockName, content: string): string {
  const { start, end } = markers(name);
  const from = text.indexOf(start);
  const to = from < 0 ? -1 : text.indexOf(end, from + start.length);
  if (to < 0) return `${text.trimEnd()}\n\n${BLOCK_HEADINGS[name]}\n${sectionBlock(name, content)}\n`;
  return text.slice(0, from) + sectionBlock(name, content) + text.slice(to + end.length);
}

export function frontmatterValue(text: string, key: string): string | undefined {
  const frontmatter = /^---\n([\s\S]*?)\n---/.exec(text)?.[1];
  const line = frontmatter?.split("\n").find((candidate) => candidate.startsWith(`${key}: `));
  if (!line) return undefined;
  const raw = line.slice(key.length + 2).trim();
  try { return JSON.parse(raw) as string; } catch { return raw; }
}

export function renderNote(input: NoteInput): string {
  const links = [`[[chats]]`, `[[${input.project}]]`, ...(input.parentNote ? [`[[${input.parentNote}]]`] : [])];
  const frontmatter = [
    "---",
    `title: ${JSON.stringify(input.title)}`,
    `session_id: ${JSON.stringify(input.sessionId)}`,
    `project: ${JSON.stringify(input.project)}`,
    `date: ${input.date}`,
    `updated: ${input.date}`,
    `model: ${JSON.stringify(input.model)}`,
    `tags: [chat, ${input.project}]`,
    "status: archived",
    "type: chat",
    ...(input.parentNote ? [`parent: ${JSON.stringify(`[[${input.parentNote}]]`)}`] : []),
    "---",
  ].join("\n");
  return [
    frontmatter,
    "",
    `Links: ${links.join(" · ")}`,
    "",
    BLOCK_HEADINGS.tldr,
    sectionBlock("tldr", input.tldr),
    "",
    BLOCK_HEADINGS.conversation,
    sectionBlock("conversation", input.conversation),
    "",
  ].join("\n");
}

/** Refreshes TL;DR and Conversation (and the `updated` date); everything else the user wrote is kept. */
export function updateNote(text: string, update: { tldr: string; conversation: string; updated: string }): string {
  const withDate = text.replace(/^---\n[\s\S]*?\n---/, (frontmatter) =>
    frontmatter.replace(/^updated: .*$/m, `updated: ${update.updated}`));
  return replaceBlock(replaceBlock(withDate, "tldr", update.tldr), "conversation", update.conversation);
}
