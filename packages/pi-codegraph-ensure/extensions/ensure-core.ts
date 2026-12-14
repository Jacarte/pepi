import { execFileSync, spawn as nodeSpawn } from "node:child_process";
import type { ChildProcess, SpawnOptions } from "node:child_process";
import { existsSync, readFileSync, statSync } from "node:fs";
import { homedir } from "node:os";
import { basename, join, resolve } from "node:path";

/** Subagent worktrees created with this cwd name must not be indexed. */
export const PLACEHOLDER_CWD = "__pi_subagents_worktree_cwd__";

const CODEGRAPH_BIN = "codegraph";
const DEFAULT_TIMEOUT_MS = 60_000;
/** codegraph's lock is held only by a live PID whose lock file was touched within this window. */
const LOCK_STALE_MS = 120_000;
const LOCK_POLL_MS = 500;
/** Largest delay setTimeout accepts; larger values fire immediately. */
const MAX_TIMEOUT_MS = 2_147_483_647;

export type NotifyLevel = "info" | "warning";
export type Notify = (message: string, level: NotifyLevel) => void;

export interface EnsureDeps {
  spawn: (command: string, args: string[], options: SpawnOptions) => ChildProcess;
  exists: (path: string) => boolean;
  /** Git toplevel of cwd, or undefined outside a repo. Each checkout/worktree owns its own index. */
  gitRoot: (cwd: string) => string | undefined;
  /** Returns the lock file's PID text and mtime, or undefined when no lock file exists. */
  readLock: (path: string) => { pidText: string; mtimeMs: number } | undefined;
  isAlive: (pid: number) => boolean;
  now: () => number;
  sleep: (ms: number) => Promise<void>;
}

export interface EnsureOptions {
  cwd: string;
  env: Record<string, string | undefined>;
  notify?: Notify;
  deps?: Partial<EnsureDeps>;
}

type RunOutcome =
  | { kind: "exit"; code: number | null }
  | { kind: "missing" }
  | { kind: "error"; message: string }
  | { kind: "timeout" };

const defaultDeps: EnsureDeps = {
  spawn: nodeSpawn,
  exists: (path) => existsSync(path),
  gitRoot: (cwd) => {
    try {
      return execFileSync("git", ["rev-parse", "--show-toplevel"], { cwd, stdio: ["ignore", "pipe", "ignore"], timeout: 5000 }).toString().trim() || undefined;
    } catch {
      return undefined;
    }
  },
  readLock: (path) => {
    try {
      if (!existsSync(path)) return undefined;
      return { pidText: readFileSync(path, "utf8").trim(), mtimeMs: statSync(path).mtimeMs };
    } catch {
      // The lock can vanish between exists/read/stat, or be unreadable; either way no usable lock is held.
      return undefined;
    }
  },
  isAlive: (pid) => {
    try {
      process.kill(pid, 0);
      return true;
    } catch (error) {
      return (error as NodeJS.ErrnoException).code === "EPERM";
    }
  },
  now: () => Date.now(),
  sleep: (ms) => new Promise((resolveSleep) => setTimeout(resolveSleep, ms)),
};

export function isDenied(cwd: string, env: Record<string, string | undefined>): boolean {
  const home = env.HOME ?? homedir();
  const extra = (env.CODEGRAPH_ENSURE_DENY ?? "").split(":");
  const denied = ["/", home, ...extra].filter((entry) => entry.length > 0).map((entry) => resolve(entry));
  return denied.includes(resolve(cwd));
}

export function parseTimeoutMs(value: string | undefined): number {
  const parsed = Number(value);
  return value !== undefined && Number.isFinite(parsed) && parsed > 0 ? Math.min(parsed, MAX_TIMEOUT_MS) : DEFAULT_TIMEOUT_MS;
}

/** Runs `codegraph sync`, falling back to `codegraph init`, within one shared time budget. Never throws. */
export async function ensureCodegraph(options: EnsureOptions): Promise<void> {
  const { cwd, env, notify } = options;
  const deps: EnsureDeps = { ...defaultDeps, ...options.deps };
  if (env.CODEGRAPH_ENSURE === "0") return;
  if (!deps.exists(cwd)) return;
  if (basename(cwd) === PLACEHOLDER_CWD) return;
  // codegraph walks up to the nearest ancestor index, which would silently borrow another project's (or /tmp's).
  // The project root is the git toplevel (cwd outside git), and it must own its index.
  const root = deps.gitRoot(cwd) ?? cwd;
  if (isDenied(cwd, env) || isDenied(root, env)) return;

  const timeoutMs = parseTimeoutMs(env.CODEGRAPH_ENSURE_TIMEOUT_MS);
  const deadline = deps.now() + timeoutMs;
  try {
    if (deps.exists(join(root, ".codegraph"))) {
      const sync = await runCodegraph(deps, ["sync"], root, env, deadline);
      if (sync.kind === "exit" && sync.code === 0) return;
      if (sync.kind === "missing") return notify?.("codegraph: binary not found on PATH; skipping index", "warning");
      if (sync.kind === "timeout") return notify?.("codegraph: still indexing in background", "info");
      if (sync.kind === "error") return notify?.(`codegraph: sync failed (${sync.message})`, "warning");
    }

    if (lockHeld(deps, root)) {
      const cleared = await waitForLock(deps, root, deadline);
      if (!cleared) notify?.("codegraph: still indexing in background", "info");
      return;
    }

    notify?.(`codegraph: indexing... (up to ${Math.round(timeoutMs / 1000)}s)`, "info");
    const startedAt = deps.now();
    const init = await runCodegraph(deps, ["init"], root, env, deadline);
    if (init.kind === "timeout") return notify?.("codegraph: still indexing in background", "info");
    if (init.kind === "exit" && init.code === 0) {
      return notify?.(`codegraph: indexed in ${((deps.now() - startedAt) / 1000).toFixed(1)}s`, "info");
    }
    // A concurrent ensure may have won the race and be building the index; its lock means this failure is expected.
    if (lockHeld(deps, root)) {
      const cleared = await waitForLock(deps, root, deadline);
      if (!cleared) notify?.("codegraph: still indexing in background", "info");
      return;
    }
    const reason = init.kind === "exit" ? `exit ${init.code}` : init.kind === "missing" ? "binary not found" : init.message;
    notify?.(`codegraph: init failed (${reason})`, "warning");
  } catch (error) {
    notify?.(`codegraph: ensure failed (${error instanceof Error ? error.message : String(error)})`, "warning");
  }
}

function lockHeld(deps: EnsureDeps, cwd: string): boolean {
  const lock = deps.readLock(join(cwd, ".codegraph", "codegraph.lock"));
  if (!lock) return false;
  const pid = Number(lock.pidText);
  if (!Number.isInteger(pid) || pid <= 0) return false;
  return deps.now() - lock.mtimeMs < LOCK_STALE_MS && deps.isAlive(pid);
}

/** Polls until the lock clears; returns false when the shared deadline ends first. */
async function waitForLock(deps: EnsureDeps, cwd: string, deadline: number): Promise<boolean> {
  while (lockHeld(deps, cwd)) {
    const remaining = deadline - deps.now();
    if (remaining <= 0) return false;
    await deps.sleep(Math.min(LOCK_POLL_MS, remaining));
  }
  return true;
}

/** Waits for the child until the deadline. On timeout the child is left running, detached and unref'd. */
function runCodegraph(
  deps: EnsureDeps,
  args: string[],
  cwd: string,
  env: Record<string, string | undefined>,
  deadline: number,
): Promise<RunOutcome> {
  return new Promise((resolveRun) => {
    let child: ChildProcess;
    try {
      child = deps.spawn(CODEGRAPH_BIN, args, { cwd, env, stdio: "ignore", detached: true });
    } catch (error) {
      resolveRun({ kind: "error", message: error instanceof Error ? error.message : String(error) });
      return;
    }
    let settled = false;
    const settle = (outcome: RunOutcome) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolveRun(outcome);
    };
    const timer = setTimeout(() => {
      child.unref();
      settle({ kind: "timeout" });
    }, Math.max(0, deadline - deps.now()));
    child.on("error", (error: NodeJS.ErrnoException) => {
      settle(error.code === "ENOENT" ? { kind: "missing" } : { kind: "error", message: error.message });
    });
    child.on("exit", (code) => settle({ kind: "exit", code }));
  });
}
