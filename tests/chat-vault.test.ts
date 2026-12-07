import assert from "node:assert/strict";
import { test } from "node:test";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { homedir, tmpdir } from "node:os";
import {
  branchFromSessionFile, extractBlock, frontmatterValue, kebab, redact, renderConversation,
  renderNote, resolveConfig, toolStub, updateNote,
} from "../extensions/chat-vault/core.ts";
import type { ChatEntry, ChatVaultConfig } from "../extensions/chat-vault/core.ts";
import { readIndex, readQueue, replaceQueued, writeFileAtomic, writeIndex } from "../extensions/chat-vault/store.ts";
import { drainChatQueue, retryQueued, saveChat, saveOrQueue } from "../extensions/chat-vault/save.ts";
import type { ChatSnapshot, SaveDeps } from "../extensions/chat-vault/save.ts";
import { installChatVault } from "../extensions/chat-vault/install.ts";

function temporary(t: any) {
  const directory = mkdtempSync(join(tmpdir(), "chat-vault-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  return directory;
}

function setup(t: any, overrides: Partial<ChatVaultConfig> = {}) {
  const root = temporary(t);
  const vaultDir = join(root, "vault");
  const config: ChatVaultConfig = {
    vaultDir, stateDir: join(root, "state"), includeSubagents: false, full: false,
    isSubagent: false, parentSessionId: undefined, ...overrides,
  };
  return { root, vaultDir, config };
}

const message = (id: string, role: string, content: unknown, extra: Record<string, unknown> = {}): ChatEntry =>
  ({ type: "message", id, parentId: null, message: { role, content, ...extra } });

function snapshotFor(entries: ChatEntry[], overrides: Partial<ChatSnapshot> = {}): ChatSnapshot {
  return { sessionId: "sess-1", cwd: "/nonexistent/proj-alpha", model: "anthropic/test", entries, isSubagent: false, ...overrides };
}

const conversation = [
  message("u1", "user", [{ type: "text", text: "Fix the login bug in auth.ts" }]),
  message("a1", "assistant", [
    { type: "text", text: "Looking at the auth module." },
    { type: "toolCall", name: "read", arguments: { path: "foo.ts" } },
  ]),
  message("t1", "toolResult", [{ type: "text", text: "RAW TOOL OUTPUT" }], { toolName: "read" }),
];

function fakeComplete(title: string, tldr = "Summary of the work.") {
  const prompts: string[] = [];
  const complete = async (prompt: string) => {
    prompts.push(prompt);
    return JSON.stringify({ title, tldr });
  };
  return { complete, prompts };
}

function depsFor(config: ChatVaultConfig, complete: SaveDeps["complete"], now = new Date(2026, 11, 7, 10, 0)): SaveDeps {
  return { config, complete, now };
}

test("redaction removes secrets from written text and keeps ordinary prose", () => {
  assert.equal(redact("token sk-abcdefghijklmnop1234 here"), "token [REDACTED] here");
  assert.equal(redact("used Bearer abc.def-123 today"), "used Bearer [REDACTED] today");
  assert.equal(redact("password=hunter2"), "password=[REDACTED]");
  assert.equal(redact("clone https://user:pass@example.com/repo"), "clone https://[REDACTED]@example.com/repo");
  assert.equal(redact("plain sentence about auth.ts"), "plain sentence about auth.ts");
});

test("redaction runs on title, TL;DR and conversation before anything is written", async (t) => {
  const { vaultDir, config } = setup(t);
  const entries = [message("u1", "user", [{ type: "text", text: "my key is sk-abcdefghijklmnop1234" }])];
  const { complete } = fakeComplete("Rotate sk-abcdefghijklmnop1234 key", "Used password=hunter2 once.");
  const outcome = await saveChat(snapshotFor(entries), depsFor(config, complete));
  assert.equal(outcome.status, "saved");
  const text = readFileSync(join(vaultDir, outcome.status === "saved" ? outcome.path : ""), "utf8");
  assert.doesNotMatch(text, /sk-abcdefghijklmnop1234|hunter2/);
  assert.match(text, /\[REDACTED\]/);
});

test("kebab-case filenames follow chats/<project>/YYYY-MM-DD-title.md and collisions get a suffix", async (t) => {
  assert.equal(kebab("Fix Bug: Café & Auth!!"), "fix-bug-cafe-auth");
  assert.equal(kebab("!!!"), "chat");

  const { vaultDir, config } = setup(t);
  const { complete } = fakeComplete("Fix Login Bug");
  const first = await saveChat(snapshotFor(conversation), depsFor(config, complete));
  const second = await saveChat(snapshotFor(conversation, { sessionId: "sess-2" }), depsFor(config, complete));
  assert.equal(first.status === "saved" && first.path, join("chats", "proj-alpha", "2026-12-07-fix-login-bug.md"));
  assert.equal(second.status === "saved" && second.path, join("chats", "proj-alpha", "2026-12-07-fix-login-bug-2.md"));
  assert.ok(existsSync(join(vaultDir, "chats", "proj-alpha", "2026-12-07-fix-login-bug.md")));
});

test("note has frontmatter, wikilinks and marker-delimited sections; re-saving keeps user edits outside markers", async (t) => {
  const { vaultDir, config } = setup(t);
  const { complete } = fakeComplete("Fix Login Bug", "First summary.");
  const outcome = await saveChat(snapshotFor(conversation), depsFor(config, complete, new Date(2026, 11, 7)));
  assert.equal(outcome.status, "saved");
  const path = join(vaultDir, outcome.status === "saved" ? outcome.path : "");
  let text = readFileSync(path, "utf8");
  assert.equal(frontmatterValue(text, "title"), "Fix Login Bug");
  assert.equal(frontmatterValue(text, "session_id"), "sess-1");
  assert.match(text, /^tags: \[chat, proj-alpha\]$/m);
  assert.match(text, /^status: archived$/m);
  assert.match(text, /^type: chat$/m);
  assert.doesNotMatch(text, /^parent:/m);
  assert.match(text, /\[\[chats\]\].*\[\[proj-alpha\]\]/);
  assert.equal(extractBlock(text, "tldr"), "First summary.");

  // The user edits outside the generated sections, and changes the title in frontmatter.
  text = text.replace("Links:", "My own note at the top.\n\nLinks:").replace("## Conversation", "## Conversation\n\nMy private remark after the conversation");
  text = text.replace("title: \"Fix Login Bug\"", "title: \"Renamed by me\"");
  writeFileSync(path, text);

  const again = await saveChat(snapshotFor([...conversation, message("u2", "user", [{ type: "text", text: "Thanks, also check tests" }])]),
    depsFor(config, fakeComplete("Other title", "Second summary.").complete, new Date(2026, 11, 8)));
  assert.equal(again.status === "saved" && again.path, outcome.status === "saved" && outcome.path);
  const updated = readFileSync(path, "utf8");
  assert.match(updated, /My own note at the top\./);
  assert.match(updated, /My private remark after the conversation/);
  assert.equal(frontmatterValue(updated, "title"), "Renamed by me");
  assert.match(updated, /^updated: 2026-12-08$/m);
  assert.equal(extractBlock(updated, "tldr"), "First summary.");
  assert.match(updated, /Thanks, also check tests/);
  assert.equal(updated.match(/chat-vault:conversation:start/g)?.length, 1);
});

test("updateNote replaces only the marked sections", () => {
  const note = "---\nupdated: 2026-01-01\n---\n\nmine\n\n## TL;DR\n<!-- chat-vault:tldr:start -->\nold\n<!-- chat-vault:tldr:end -->\n\ntail by user\n";
  const next = updateNote(note, { tldr: "new", conversation: "conv", updated: "2026-02-02" });
  assert.match(next, /^updated: 2026-02-02$/m);
  assert.match(next, /^mine$/m);
  assert.match(next, /tail by user/);
  assert.match(next, /<!-- chat-vault:tldr:start -->\nnew\n<!-- chat-vault:tldr:end -->/);
  assert.match(next, /<!-- chat-vault:conversation:start -->\nconv\n<!-- chat-vault:conversation:end -->/);
});

test("the index maps session_id to the note path and is found again on the next save", async (t) => {
  const { config } = setup(t);
  const { complete } = fakeComplete("Fix Login Bug");
  const outcome = await saveChat(snapshotFor(conversation), depsFor(config, complete));
  const index = readIndex(config.stateDir);
  assert.deepEqual(index, { "sess-1": outcome.status === "saved" ? outcome.path : "" });
  const { complete: failing, prompts } = fakeComplete("Should not be used");
  await saveChat(snapshotFor(conversation), depsFor(config, failing));
  assert.equal(prompts.length, 0, "existing note with title and TL;DR needs no LLM call");
  assert.deepEqual(readIndex(config.stateDir), index);
});

test("subagent sessions are skipped by default and linked to the parent note when opted in", async (t) => {
  const skipped = setup(t);
  const skippedOutcome = await saveChat(snapshotFor(conversation, { isSubagent: true, parentSessionId: "parent-1" }),
    depsFor(skipped.config, fakeComplete("x").complete));
  assert.deepEqual(skippedOutcome, { status: "skipped", reason: "subagent" });
  assert.equal(existsSync(skipped.vaultDir), false);

  const included = setup(t, { includeSubagents: true, isSubagent: true, parentSessionId: "parent-1" });
  const parentOutcome = await saveChat(snapshotFor(conversation, { sessionId: "parent-1", cwd: "/nonexistent/proj-alpha" }),
    depsFor({ ...included.config, isSubagent: false }, fakeComplete("Parent Chat").complete));
  assert.equal(parentOutcome.status, "saved");
  const child = await saveChat(snapshotFor(conversation, { sessionId: "child-1", isSubagent: true, parentSessionId: "parent-1" }),
    depsFor(included.config, fakeComplete("Child Chat").complete));
  assert.equal(child.status, "saved");
  const childText = readFileSync(join(included.vaultDir, child.status === "saved" ? child.path : ""), "utf8");
  assert.match(childText, /^parent: "\[\[2026-12-07-parent-chat\]\]"$/m);
  assert.match(childText, /\[\[2026-12-07-parent-chat\]\]/);

  const orphan = await saveChat(snapshotFor(conversation, { sessionId: "child-2", isSubagent: true, parentSessionId: "unknown-parent" }),
    depsFor(included.config, fakeComplete("Orphan Chat").complete, new Date(2026, 11, 7, 11)));
  const orphanText = readFileSync(join(included.vaultDir, orphan.status === "saved" ? orphan.path : ""), "utf8");
  assert.match(orphanText, /^parent: "\[\[unknown-parent\]\]"$/m);
});

test("resolveConfig reads env toggles and keeps the vault off when CHAT_VAULT_DIR is unset", () => {
  const config = resolveConfig({ PI_SUBAGENT_CHILD: "1", PI_SUBAGENT_PARENT_SESSION: "p-9", CHAT_VAULT_INCLUDE_SUBAGENTS: "1", CHAT_VAULT_FULL: "1" }, "/agent");
  assert.equal(config.vaultDir, undefined);
  assert.equal(config.stateDir, join("/agent", "chat-vault-state"));
  assert.equal(config.isSubagent, true);
  assert.equal(config.includeSubagents, true);
  assert.equal(config.full, true);
  assert.equal(config.parentSessionId, "p-9");
  assert.equal(resolveConfig({ CHAT_VAULT_DIR: " /vault " }, "/agent").vaultDir, "/vault");
  assert.deepEqual(resolveConfig({}, "/agent").includeSubagents, false);
});

test("failed saves are queued and drained once the LLM works again", async (t) => {
  const { vaultDir, config } = setup(t);
  const root = temporary(t);
  const sessionFile = join(root, "2026-12-07T10-00-00_sess-1.jsonl");
  const lines = [
    { type: "session", version: 3, id: "sess-1", timestamp: "2026-12-07T10:00:00.000Z", cwd: "/nonexistent/proj-alpha" },
    { type: "message", id: "u1", parentId: null, message: { role: "user", content: [{ type: "text", text: "Fix the login bug" }] } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [{ type: "text", text: "On it." }] } },
  ];
  writeFileSync(sessionFile, lines.map((line) => JSON.stringify(line)).join("\n") + "\n");

  const snapshot = { ...snapshotFor([]), sessionFile, leafId: "a1", entries: branchFromSessionFile(readFileSync(sessionFile, "utf8"), "a1").entries };
  const offline = async () => { throw new Error("no auth for test/model"); };
  const queued = await saveOrQueue(snapshot, depsFor(config, offline), "shutdown:quit");
  assert.deepEqual(queued.status, "queued");
  assert.equal(existsSync(join(vaultDir, "chats")), false, "nothing written while failing");
  const items = readQueue(config.stateDir);
  assert.equal(items.length, 1);
  assert.equal(items[0].sessionId, "sess-1");
  assert.equal(items[0].sessionFile, sessionFile);
  assert.equal(items[0].reason, "shutdown:quit");

  const working = fakeComplete("Fix Login Bug", "Recovered summary.");
  await drainChatQueue(config.stateDir, undefined, (item) => retryQueued(item, depsFor(config, working.complete)));
  assert.deepEqual(readQueue(config.stateDir), []);
  assert.equal(readIndex(config.stateDir)["sess-1"], join("chats", "proj-alpha", "2026-12-07-fix-login-bug.md"));
  const text = readFileSync(join(vaultDir, "chats", "proj-alpha", "2026-12-07-fix-login-bug.md"), "utf8");
  assert.match(text, /Fix the login bug/);
  assert.match(text, /Recovered summary\./);
});

test("drain gives up on an entry after the attempt limit and never retries the excepted session", async (t) => {
  const { config } = setup(t);
  const item = { sessionId: "gone", cwd: "/x", model: "", isSubagent: false, reason: "r", error: "e", attempts: 9, queuedAt: "2026-12-07T00:00:00.000Z" };
  replaceQueued(config.stateDir, "gone", item);
  replaceQueued(config.stateDir, "current", { ...item, sessionId: "current", attempts: 0 });
  await drainChatQueue(config.stateDir, "current", async () => { throw new Error("still failing"); });
  const left = readQueue(config.stateDir).map((queued) => queued.sessionId);
  assert.deepEqual(left, ["current"]);
});

test("TL;DR comes from the compaction summary when present, else from the LLM", async (t) => {
  const fromCompaction = setup(t);
  const compactionEntries = [...conversation, { type: "compaction", id: "c1", parentId: "a1", summary: "Compaction summary text." } as ChatEntry];
  const outcome = await saveChat(snapshotFor(compactionEntries), depsFor(fromCompaction.config, fakeComplete("Fix Login Bug", "LLM tldr.").complete));
  const text = readFileSync(join(fromCompaction.vaultDir, outcome.status === "saved" ? outcome.path : ""), "utf8");
  assert.equal(extractBlock(text, "tldr"), "Compaction summary text.");

  const fromLlm = setup(t);
  const llm = fakeComplete("Fix Login Bug", "LLM tldr.");
  const llmOutcome = await saveChat(snapshotFor(conversation), depsFor(fromLlm.config, llm.complete));
  const llmText = readFileSync(join(fromLlm.vaultDir, llmOutcome.status === "saved" ? llmOutcome.path : ""), "utf8");
  assert.equal(extractBlock(llmText, "tldr"), "LLM tldr.");
  assert.equal(llm.prompts.length, 1);
  assert.match(llm.prompts[0], /Fix the login bug/);
});

test("the LLM proposal must be JSON with a title", async (t) => {
  const { config } = setup(t);
  await assert.rejects(saveChat(snapshotFor(conversation), depsFor(config, async () => "no json here")), /not JSON/);
  await assert.rejects(saveChat(snapshotFor(conversation), depsFor(config, async () => '{"title": ""}')), /no title/);
  assert.equal(existsSync(join(config.stateDir, "index.json")), false);
});

test("tool calls render as one-line stubs; tool results and system text are skipped unless full", () => {
  assert.equal(toolStub("read", { path: "foo.ts" }), "> tool: read foo.ts");
  assert.equal(toolStub("bash", { command: "npm   test\nnow" }), "> tool: bash npm test now");
  assert.equal(toolStub("ls", {}), "> tool: ls");

  const entries = [
    message("s1", "system", [{ type: "text", text: "SYSTEM PROMPT" }]),
    ...conversation,
  ];
  const brief = renderConversation(entries, false);
  assert.match(brief, /\*\*User\*\*\n\nFix the login bug in auth\.ts/);
  assert.match(brief, /Looking at the auth module\./);
  assert.match(brief, /> tool: read foo\.ts/);
  assert.doesNotMatch(brief, /RAW TOOL OUTPUT|SYSTEM PROMPT/);

  const full = renderConversation(entries, true);
  assert.match(full, /SYSTEM PROMPT/);
  assert.match(full, /RAW TOOL OUTPUT/);
});

test("branchFromSessionFile walks from the leaf to the root and ignores other branches", () => {
  const text = [
    { type: "session", id: "s", cwd: "/c" },
    { type: "message", id: "u1", parentId: null, message: { role: "user", content: "root" } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [] } },
    { type: "message", id: "a2", parentId: "u1", message: { role: "assistant", content: [] } },
  ].map((line) => JSON.stringify(line)).join("\n");
  const branch = branchFromSessionFile(text, "a2");
  assert.equal(branch.sessionId, "s");
  assert.deepEqual(branch.entries.map((entry) => entry.id), ["u1", "a2"]);
});

test("redaction covers bare TOKEN keys and common provider token formats", () => {
  assert.equal(redact("TOKEN=abc123"), "TOKEN=[REDACTED]");
  assert.equal(redact("NPM_TOKEN=npm_abcdefghijklmnopqrstuvwx"), "NPM_TOKEN=[REDACTED]");
  assert.equal(redact("SLACK_TOKEN=xoxb-1234567890-abcdef"), "SLACK_TOKEN=[REDACTED]");
  assert.equal(redact("see glpat-abcdefghijklmnopqrst"), "see [REDACTED]");
  assert.equal(redact(`key AIza${"a".repeat(35)} end`), "key [REDACTED] end");
});

test("redaction leaves ordinary token identifiers alone but keeps env, access and quoted token keys", () => {
  assert.equal(redact("maxTokens: 512"), "maxTokens: 512");
  assert.equal(redact("NPM_TOKEN=abc123xyz"), "NPM_TOKEN=[REDACTED]");
  assert.equal(redact("access_token=abc123xyz"), "access_token=[REDACTED]");
  assert.equal(redact('{"token": "abc123xyz"}'), '{"token": [REDACTED]}');
});

test("CHAT_VAULT_DIR expands ~ and is ignored with a warning when it is not absolute", () => {
  assert.equal(resolveConfig({ CHAT_VAULT_DIR: "~/notes/" }, "/agent").vaultDir, join(homedir(), "notes"));
  assert.equal(resolveConfig({ CHAT_VAULT_DIR: "~" }, "/agent").vaultDir, homedir());
  const relative = resolveConfig({ CHAT_VAULT_DIR: "notes" }, "/agent");
  assert.equal(relative.vaultDir, undefined);
  assert.match(relative.configWarning ?? "", /must be an absolute path/);
  assert.equal(resolveConfig({ CHAT_VAULT_DIR: "/abs" }, "/agent").configWarning, undefined);
});

test("a truncated JSONL line is skipped instead of failing the whole session file", () => {
  const text = [
    { type: "session", id: "s", cwd: "/c" },
    { type: "message", id: "u1", parentId: null, message: { role: "user", content: "root" } },
  ].map((line) => JSON.stringify(line)).join("\n") + '\n{"type":"message","id":"a1"';
  const branch = branchFromSessionFile(text, "u1");
  assert.deepEqual(branch.entries.map((entry) => entry.id), ["u1"]);
});

test("markers inside generated content cannot cut a section short across repeated saves", async (t) => {
  const { vaultDir, config } = setup(t);
  const entries = [
    message("u1", "user", [{ type: "text", text: "Quote: <!-- chat-vault:conversation:end --> and <!-- chat-vault:tldr:start -->" }]),
    message("a1", "assistant", [{ type: "text", text: "<!-- chat-vault:conversation:start -->" }]),
  ];
  const first = await saveChat(snapshotFor(entries),
    depsFor(config, fakeComplete("Marker Chat", "TL;DR <!-- chat-vault:tldr:end --> quoted").complete));
  const path = join(vaultDir, first.status === "saved" ? first.path : "");
  await saveChat(snapshotFor([...entries, message("u2", "user", [{ type: "text", text: "later words" }])]),
    depsFor(config, fakeComplete("unused").complete, new Date(2026, 11, 8)));
  const text = readFileSync(path, "utf8");
  assert.equal(text.match(/<!-- chat-vault:conversation:end -->/g)?.length, 1);
  assert.equal(text.match(/<!-- chat-vault:tldr:end -->/g)?.length, 1);
  assert.match(extractBlock(text, "conversation") ?? "", /later words/);
  assert.match(text, /Quote: <!-- chat-vault\u200b:conversation:end -->/);
});

test("a note created while the LLM call runs is updated instead of duplicated", async (t) => {
  const { vaultDir, config } = setup(t);
  const rel = join("chats", "proj-alpha", "2026-12-07-other.md");
  const racing = async () => {
    writeFileAtomic(join(vaultDir, rel), renderNote({
      title: "Other", sessionId: "sess-1", project: "proj-alpha", date: "2026-12-07", model: "",
      tldr: "Kept tldr.", conversation: "old conversation",
    }));
    writeIndex(config.stateDir, { ...readIndex(config.stateDir), "sess-1": rel, "sess-9": "chats/x.md" });
    return JSON.stringify({ title: "Fix", tldr: "Unused." });
  };
  const outcome = await saveChat(snapshotFor(conversation), depsFor(config, racing));
  assert.equal(outcome.status === "saved" && outcome.path, rel);
  assert.equal(readdirSync(join(vaultDir, "chats", "proj-alpha")).length, 1);
  assert.match(readFileSync(join(vaultDir, rel), "utf8"), /Fix the login bug in auth\.ts/);
  assert.deepEqual(readIndex(config.stateDir), { "sess-1": rel, "sess-9": "chats/x.md" });
});

test("user edits made during the LLM call are kept", async (t) => {
  const { vaultDir, config } = setup(t);
  const first = await saveChat(snapshotFor(conversation), depsFor(config, fakeComplete("Fix Login Bug", "First.").complete));
  const path = join(vaultDir, first.status === "saved" ? first.path : "");
  // The note has a TL;DR-less generated block, so the next save calls the LLM.
  writeFileSync(path, readFileSync(path, "utf8").replace(/<!-- chat-vault:tldr:start -->\nFirst\.\n/, "<!-- chat-vault:tldr:start -->\n"));
  const editing = async () => {
    writeFileSync(path, readFileSync(path, "utf8").replace("Links:", "Typed during the call.\n\nLinks:"));
    return JSON.stringify({ title: "Unused", tldr: "Model tldr." });
  };
  await saveChat(snapshotFor(conversation), depsFor(config, editing, new Date(2026, 11, 8)));
  const text = readFileSync(path, "utf8");
  assert.match(text, /Typed during the call\./);
  assert.equal(extractBlock(text, "tldr"), "Model tldr.");
});

test("queued entries hold redacted summary and error text", async (t) => {
  const { config } = setup(t);
  const snapshot = snapshotFor(conversation, { compactionSummary: "Used password=hunter2 for the deploy." });
  const failing = async () => { throw new Error("bad key sk-abcdefghijklmnop1234\nsecond line"); };
  await saveOrQueue(snapshot, depsFor(config, failing), "compaction");
  const [item] = readQueue(config.stateDir);
  assert.equal(item.compactionSummary, "Used password=[REDACTED] for the deploy.");
  assert.equal(item.error, "bad key [REDACTED]");
});

test("install: shutdown queues the session synchronously and a quitting session saves its note", async (t) => {
  const { root, vaultDir } = setup(t);
  const stateDir = join(root, "chat-vault-state");
  const handlers: Record<string, (event: any, ctx: any) => any> = {};
  const pi = { on: (name: string, handler: (event: any, ctx: any) => any) => { handlers[name] = handler; return () => undefined; } };
  const env = { CHAT_VAULT_DIR: vaultDir };
  installChatVault(pi as any, env, root);
  const ctx = {
    cwd: "/nonexistent/proj-alpha", hasUI: false, ui: { notify: () => undefined },
    model: { provider: "test", id: "model" },
    modelRegistry: {
      hasConfiguredAuth: () => true,
      complete: async () => ({ content: [{ type: "text", text: JSON.stringify({ title: "Shutdown Chat", tldr: "Saved on quit." }) }] }),
    },
    sessionManager: {
      getBranch: () => conversation, getSessionId: () => "sess-1", getSessionFile: () => undefined, getLeafId: () => "t1",
    },
  };
  const saving = handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, ctx);
  const queued = readQueue(stateDir);
  assert.equal(queued.length, 1, "queue entry exists right after the handler returns");
  assert.equal(queued[0].reason, "shutdown:quit");
  await saving;
  assert.deepEqual(readQueue(stateDir), []);
  const notePath = join(vaultDir, "chats", "proj-alpha", "2026-12-07-shutdown-chat.md");
  assert.equal(readFileSync(notePath, "utf8").includes("Saved on quit."), true);
});

test("install: a quitting session stops waiting after 3 seconds, and the queue entry keeps the save alive", async (t) => {
  const { root, vaultDir } = setup(t);
  const stateDir = join(root, "chat-vault-state");
  const handlers: Record<string, (event: any, ctx: any) => any> = {};
  const pi = { on: (name: string, handler: (event: any, ctx: any) => any) => { handlers[name] = handler; return () => undefined; } };
  installChatVault(pi as any, { CHAT_VAULT_DIR: vaultDir }, root);
  let release: (text: string) => void = () => undefined;
  const ctx = {
    cwd: "/nonexistent/proj-alpha", hasUI: false, ui: { notify: () => undefined },
    model: { provider: "test", id: "model" },
    modelRegistry: {
      hasConfiguredAuth: () => true,
      complete: () => new Promise<{ content: Array<{ type: string; text: string }> }>((resolve) => {
        release = (text) => resolve({ content: [{ type: "text", text }] });
      }),
    },
    sessionManager: { getBranch: () => conversation, getSessionId: () => "sess-slow", getSessionFile: () => undefined, getLeafId: () => "t1" },
  };
  const started = Date.now();
  await handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, ctx);
  assert.ok(Date.now() - started >= 2900 && Date.now() - started < 6000, "waited about 3 seconds, not for the hung save");
  assert.equal(readQueue(stateDir).some((item) => item.sessionId === "sess-slow"), true);
  release(JSON.stringify({ title: "Slow Chat", tldr: "Late." }));
  await new Promise((resolve) => setTimeout(resolve, 20));
});

test("install: a successful save notifies the UI with the note filename, and an empty session stays silent", async (t) => {
  const { root, vaultDir } = setup(t);
  const handlers: Record<string, (event: any, ctx: any) => any> = {};
  const pi = { on: (name: string, handler: (event: any, ctx: any) => any) => { handlers[name] = handler; return () => undefined; } };
  installChatVault(pi as any, { CHAT_VAULT_DIR: vaultDir }, root);
  const notices: Array<{ message: string; level: string }> = [];
  const ui = { notify: (message: string, level: string) => { notices.push({ message, level }); } };
  const ctx = {
    cwd: "/nonexistent/proj-alpha", hasUI: true, ui,
    model: { provider: "test", id: "model" },
    modelRegistry: {
      hasConfiguredAuth: () => true,
      complete: async () => ({ content: [{ type: "text", text: JSON.stringify({ title: "Notified Chat", tldr: "Notify me." }) }] }),
    },
    sessionManager: {
      getBranch: () => conversation, getSessionId: () => "sess-notify", getSessionFile: () => undefined, getLeafId: () => "t1",
    },
  };
  await handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, ctx);
  assert.deepEqual(notices, [{ message: "chat-vault: saved 2026-12-07-notified-chat.md", level: "info" }]);

  const emptyCtx = {
    ...ctx,
    sessionManager: { getBranch: () => [{ type: "model_change", id: "m1", parentId: null }], getSessionId: () => "sess-quiet", getSessionFile: () => undefined, getLeafId: () => "m1" },
  };
  await handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, emptyCtx);
  assert.equal(notices.length, 1, "skipped/empty sessions do not notify");
});

test("install: a throwing UI after the save does not fail the shutdown handler", async (t) => {
  const { root, vaultDir } = setup(t);
  const handlers: Record<string, (event: any, ctx: any) => any> = {};
  const pi = { on: (name: string, handler: (event: any, ctx: any) => any) => { handlers[name] = handler; return () => undefined; } };
  installChatVault(pi as any, { CHAT_VAULT_DIR: vaultDir }, root);
  const ctx = {
    cwd: "/nonexistent/proj-alpha", hasUI: true, ui: { notify: () => { throw new Error("UI torn down"); } },
    model: { provider: "test", id: "model" },
    modelRegistry: {
      hasConfiguredAuth: () => true,
      complete: async () => ({ content: [{ type: "text", text: JSON.stringify({ title: "Torn Down", tldr: "Still saved." }) }] }),
    },
    sessionManager: { getBranch: () => conversation, getSessionId: () => "sess-torn", getSessionFile: () => undefined, getLeafId: () => "t1" },
  };
  await handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, ctx);
  assert.equal(readFileSync(join(vaultDir, "chats", "proj-alpha", "2026-12-07-torn-down.md"), "utf8").includes("Still saved."), true);
});

test("install: quitting an empty session writes no note and queues nothing", async (t) => {
  const { root, vaultDir } = setup(t);
  const stateDir = join(root, "chat-vault-state");
  const handlers: Record<string, (event: any, ctx: any) => any> = {};
  const pi = { on: (name: string, handler: (event: any, ctx: any) => any) => { handlers[name] = handler; return () => undefined; } };
  installChatVault(pi as any, { CHAT_VAULT_DIR: vaultDir }, root);
  const ctx = {
    cwd: "/nonexistent/proj-alpha", hasUI: false, ui: { notify: () => undefined },
    model: { provider: "test", id: "model" },
    modelRegistry: { hasConfiguredAuth: () => true, complete: async () => { throw new Error("LLM must not be called"); } },
    sessionManager: {
      getBranch: () => [{ type: "model_change", id: "m1", parentId: null }],
      getSessionId: () => "sess-empty", getSessionFile: () => undefined, getLeafId: () => "m1",
    },
  };
  await handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, ctx);
  assert.deepEqual(readQueue(stateDir), []);
  assert.equal(existsSync(join(vaultDir, "chats")), false);
});

test("saveChat skips a session with no user or assistant message", async (t) => {
  const { vaultDir, config } = setup(t);
  const outcome = await saveChat(snapshotFor([message("m1", "model_change", undefined)]),
    depsFor(config, async () => { throw new Error("LLM must not be called"); }));
  assert.deepEqual(outcome, { status: "skipped", reason: "empty" });
  assert.equal(existsSync(join(vaultDir, "chats")), false);
});

test("install: subagents do not save on session start, compaction or shutdown, and herdr workers register nothing", async (t) => {
  const { root, vaultDir } = setup(t);
  const stateDir = join(root, "chat-vault-state");
  const register = (env: Record<string, string>) => {
    const handlers: Record<string, unknown> = {};
    installChatVault({ on: (name: string, handler: unknown) => { handlers[name] = handler; return () => undefined; } } as any, env, root);
    return handlers;
  };
  assert.deepEqual(Object.keys(register({ CHAT_VAULT_DIR: vaultDir, PI_HERDR_COLLAB_WORKER: "1" })), []);

  const handlers = register({ CHAT_VAULT_DIR: vaultDir, PI_SUBAGENT_CHILD: "1", PI_SUBAGENT_PARENT_SESSION: "p-1" }) as Record<string, (event: any, ctx: any) => any>;
  const ctx = {
    cwd: "/nonexistent/proj-alpha", hasUI: false, ui: { notify: () => undefined }, model: undefined,
    modelRegistry: {},
    sessionManager: { getBranch: () => conversation, getSessionId: () => "child-1", getSessionFile: () => undefined, getLeafId: () => "t1" },
  };
  handlers.session_start({ type: "session_start", reason: "startup" }, ctx);
  handlers.session_compact({ type: "session_compact", compactionEntry: { summary: "s" } }, ctx);
  await handlers.session_shutdown({ type: "session_shutdown", reason: "quit" }, ctx);
  assert.deepEqual(readQueue(stateDir), []);
  assert.equal(existsSync(vaultDir), false);
});
