import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { randomUUID } from "node:crypto";
import { basename } from "node:path";
import { hasConversation, resolveConfig } from "./core.ts";
import type { ChatEntry } from "./core.ts";
import { drainChatQueue, queueSnapshot, retryQueued, saveOrQueue } from "./save.ts";
import type { ChatSnapshot, SaveDeps } from "./save.ts";

type Notifier = ExtensionContext["ui"] | undefined;

/** How long a quitting session waits for its save; the queue entry keeps the save alive past this. */
const QUIT_WAIT_MS = 3_000;

// Module-global so every runtime instance in this process (old and new after /new, /resume, /fork) shares one chain.
const sharedChain = globalThis as unknown as { __chatVaultChain?: Promise<void> };

export function installChatVault(pi: ExtensionAPI, env: Record<string, string | undefined>, agentDir: string) {
  // Herdr collab workers are child panes; like subagents, they must not save chats.
  if (env.PI_HERDR_COLLAB_WORKER === "1") return;
  const config = resolveConfig(env, agentDir);
  const skipSubagent = config.isSubagent && !config.includeSubagents;
  const shutdownSessions = new Set<string>();

  // Work runs one job at a time and never blocks the session event that scheduled it.
  const schedule = (job: () => Promise<void>): Promise<void> => {
    const next = (sharedChain.__chatVaultChain ?? Promise.resolve()).then(job).catch(() => undefined);
    sharedChain.__chatVaultChain = next;
    return next;
  };
  const sleep = (ms: number) => new Promise<void>((resolve) => { setTimeout(resolve, ms).unref(); });

  // Everything taken from ctx is read synchronously here, before any await.
  const depsFor = (ctx: ExtensionContext): SaveDeps => {
    const model = ctx.model;
    const registry = ctx.modelRegistry;
    return {
      config,
      complete: async (prompt, signal) => {
        if (!model) throw new Error("no model selected");
        if (!registry.hasConfiguredAuth(model)) throw new Error(`no auth for ${model.provider}/${model.id}`);
        const response = await registry.complete(model, {
          messages: [{ role: "user", content: [{ type: "text", text: prompt }], timestamp: Date.now() }],
        }, { maxTokens: 512, signal, cacheRetention: "none", sessionId: randomUUID() });
        return response.content.filter((part) => part.type === "text").map((part) => part.text).join("\n");
      },
    };
  };

  const snapshotOf = (ctx: ExtensionContext, compactionSummary: string | undefined): ChatSnapshot => {
    const session = ctx.sessionManager;
    const entries = session.getBranch() as ChatEntry[];
    return {
      sessionId: session.getSessionId(),
      sessionFile: session.getSessionFile(),
      leafId: session.getLeafId() ?? undefined,
      cwd: ctx.cwd,
      model: ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : "",
      entries,
      isSubagent: config.isSubagent,
      parentSessionId: config.parentSessionId,
      compactionSummary,
    };
  };

  // Shutdown may tear the UI down before the save finishes; a failed notify must never fail the save.
  const notifySaved = (ui: Notifier, filename: string) => {
    try {
      ui?.notify(`chat-vault: saved ${filename}`, "info");
    } catch {
      // The UI is gone; the note is already written.
    }
  };

  const saveAndRetry = (snapshot: ChatSnapshot, deps: SaveDeps, ui: Notifier, reason: string) => async () => {
    const outcome = await saveOrQueue(snapshot, deps, reason);
    if (outcome.status === "queued") ui?.notify(`chat-vault: save queued (${outcome.error})`, "warning");
    if (outcome.status === "saved") notifySaved(ui, basename(outcome.path));
    await drainChatQueue(config.stateDir, snapshot.sessionId, (item) => retryQueued(item, deps));
  };

  pi.on("session_start", (_event, ctx) => {
    if (skipSubagent) return;
    if (config.configWarning && ctx.hasUI) ctx.ui.notify(config.configWarning, "warning");
    if (!config.vaultDir) {
      if (ctx.hasUI) ctx.ui.notify("chat-vault disabled: set CHAT_VAULT_DIR to enable", "warning");
      return;
    }
    const deps = depsFor(ctx);
    schedule(() => drainChatQueue(config.stateDir, undefined, (item) => retryQueued(item, deps)));
  });

  pi.on("session_compact", (event, ctx) => {
    if (!config.vaultDir || skipSubagent) return;
    const snapshot = snapshotOf(ctx, event.compactionEntry.summary);
    schedule(saveAndRetry(snapshot, depsFor(ctx), ctx.hasUI ? ctx.ui : undefined, "compaction"));
  });

  pi.on("session_shutdown", (event, ctx) => {
    if (!config.vaultDir || skipSubagent) return;
    const snapshot = snapshotOf(ctx, undefined);
    if (!hasConversation(snapshot.entries)) return;
    if (shutdownSessions.has(snapshot.sessionId)) return;
    shutdownSessions.add(snapshot.sessionId);
    const reason = `shutdown:${event.reason}`;
    // Durable before any await: pi may exit while the save is still running, and the next session start retries it.
    queueSnapshot(config.stateDir, snapshot, reason, "save pending at shutdown");
    const done = schedule(saveAndRetry(snapshot, depsFor(ctx), ctx.hasUI ? ctx.ui : undefined, reason));
    if (event.reason === "quit") return Promise.race([done, sleep(QUIT_WAIT_MS)]);
  });
}
