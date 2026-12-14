import assert from "node:assert/strict";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, utimesSync, writeFileSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { ensureCodegraph, isDenied, parseTimeoutMs, PLACEHOLDER_CWD } from "../packages/pi-codegraph-ensure/extensions/ensure-core.ts";
import type { Notify } from "../packages/pi-codegraph-ensure/extensions/ensure-core.ts";

// Fake codegraph: logs each invocation; sync/init exit codes and init sleep come from env.
const FAKE_CODEGRAPH = `#!/bin/sh
echo "$1" >> "$FAKE_CODEGRAPH_LOG"
case "$1" in
  sync) exit "\${FAKE_SYNC_EXIT:-0}" ;;
  init) sleep "\${FAKE_INIT_SLEEP:-0}"; exit "\${FAKE_INIT_EXIT:-0}" ;;
esac
exit 0
`;

function setup(indexed = true) {
  const root = mkdtempSync(join(tmpdir(), "codegraph-ensure-"));
  const bin = join(root, "bin");
  const cwd = join(root, "project");
  const log = join(root, "calls.log");
  mkdirSync(bin);
  mkdirSync(cwd);
  if (indexed) mkdirSync(join(cwd, ".codegraph"));
  writeFileSync(join(bin, "codegraph"), FAKE_CODEGRAPH);
  chmodSync(join(bin, "codegraph"), 0o755);
  const notes: Array<{ message: string; level: string }> = [];
  const notify: Notify = (message, level) => notes.push({ message, level });
  const env = (extra: Record<string, string> = {}): Record<string, string | undefined> => ({
    PATH: `${bin}:/usr/bin:/bin`,
    HOME: join(root, "home"),
    FAKE_CODEGRAPH_LOG: log,
    ...extra,
  });
  const calls = () => (existsSync(log) ? readFileSync(log, "utf8").trim().split("\n").filter(Boolean) : []);
  return { root, cwd, notes, notify, env, calls, cleanup: () => rmSync(root, { recursive: true, force: true }) };
}

test("sync ok runs only sync and stays silent", async () => {
  const t = setup();
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env(), notify: t.notify });
    assert.deepEqual(t.calls(), ["sync"]);
    assert.deepEqual(t.notes, []);
  } finally {
    t.cleanup();
  }
});

test("sync failure falls back to init with an indexing notice and a done notice", async () => {
  const t = setup();
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ FAKE_SYNC_EXIT: "1" }), notify: t.notify });
    assert.deepEqual(t.calls(), ["sync", "init"]);
    assert.equal(t.notes.length, 2);
    assert.deepEqual(t.notes[0], { message: "codegraph: indexing... (up to 60s)", level: "info" });
    assert.match(t.notes[1].message, /^codegraph: indexed in \d+\.\ds$/);
  } finally {
    t.cleanup();
  }
});

test("failed init reports a warning and does not throw", async () => {
  const t = setup();
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ FAKE_SYNC_EXIT: "1", FAKE_INIT_EXIT: "3" }), notify: t.notify });
    assert.equal(t.notes.at(-1)?.level, "warning");
    assert.match(t.notes.at(-1)?.message ?? "", /init failed \(exit 3\)/);
  } finally {
    t.cleanup();
  }
});

test("lock held by a live process is waited out without a second init", async () => {
  const t = setup();
  const lockDir = join(t.cwd, ".codegraph");
  mkdirSync(lockDir, { recursive: true });
  const lockPath = join(lockDir, "codegraph.lock");
  writeFileSync(lockPath, String(process.pid));
  setTimeout(() => rmSync(lockPath, { force: true }), 700).unref();
  try {
    const started = Date.now();
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ FAKE_SYNC_EXIT: "1" }), notify: t.notify });
    assert.deepEqual(t.calls(), ["sync"]);
    assert.ok(Date.now() - started < 10_000);
    assert.deepEqual(t.notes, []);
  } finally {
    t.cleanup();
  }
});

test("stale lock from a dead pid does not block init", async () => {
  const t = setup();
  const lockDir = join(t.cwd, ".codegraph");
  mkdirSync(lockDir, { recursive: true });
  writeFileSync(join(lockDir, "codegraph.lock"), "999999");
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ FAKE_SYNC_EXIT: "1" }), notify: t.notify });
    assert.deepEqual(t.calls(), ["sync", "init"]);
  } finally {
    t.cleanup();
  }
});

test("timeout returns on budget, leaves init running, and notifies", async () => {
  const t = setup();
  try {
    const started = Date.now();
    await ensureCodegraph({
      cwd: t.cwd,
      env: t.env({ FAKE_SYNC_EXIT: "1", FAKE_INIT_SLEEP: "3", CODEGRAPH_ENSURE_TIMEOUT_MS: "400" }),
      notify: t.notify,
    });
    const elapsed = Date.now() - started;
    assert.ok(elapsed >= 350 && elapsed < 2_500, `elapsed ${elapsed}ms`);
    assert.equal(t.notes.at(-1)?.message, "codegraph: still indexing in background");
  } finally {
    t.cleanup();
  }
});

test("denylist skips cwd equal to / or HOME, and extra CODEGRAPH_ENSURE_DENY entries", async () => {
  const t = setup();
  const home = join(t.root, "home");
  mkdirSync(home);
  const extra = join(t.root, "extra");
  mkdirSync(extra);
  try {
    await ensureCodegraph({ cwd: home, env: t.env(), notify: t.notify });
    await ensureCodegraph({ cwd: extra, env: t.env({ CODEGRAPH_ENSURE_DENY: `${extra}/` }), notify: t.notify });
    assert.deepEqual(t.calls(), []);
    assert.equal(isDenied("/", t.env()), true);
    assert.equal(isDenied(t.cwd, t.env({ CODEGRAPH_ENSURE_DENY: "/nope::" })), false);
  } finally {
    t.cleanup();
  }
});

test("placeholder worktree cwd is skipped", async () => {
  const t = setup();
  const placeholder = join(t.root, PLACEHOLDER_CWD);
  mkdirSync(placeholder);
  try {
    await ensureCodegraph({ cwd: placeholder, env: t.env(), notify: t.notify });
    assert.deepEqual(t.calls(), []);
  } finally {
    t.cleanup();
  }
});

test("missing cwd is skipped without throwing", async () => {
  const t = setup();
  try {
    await ensureCodegraph({ cwd: join(t.root, "absent"), env: t.env(), notify: t.notify });
    assert.deepEqual(t.calls(), []);
    assert.deepEqual(t.notes, []);
  } finally {
    t.cleanup();
  }
});

test("missing binary gives one warning and no throw", async () => {
  const t = setup();
  try {
    const env = { PATH: join(t.root, "empty"), HOME: join(t.root, "home"), FAKE_CODEGRAPH_LOG: t.env().FAKE_CODEGRAPH_LOG };
    mkdirSync(join(t.root, "empty"));
    await ensureCodegraph({ cwd: t.cwd, env, notify: t.notify });
    assert.equal(t.notes.length, 1);
    assert.equal(t.notes[0].level, "warning");
    assert.match(t.notes[0].message, /binary not found/);
  } finally {
    t.cleanup();
  }
});

test("CODEGRAPH_ENSURE=0 opts out entirely", async () => {
  const t = setup();
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ CODEGRAPH_ENSURE: "0" }), notify: t.notify });
    assert.deepEqual(t.calls(), []);
  } finally {
    t.cleanup();
  }
});

test("without a notify sink, failures are silent and do not throw", async () => {
  const t = setup();
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ FAKE_SYNC_EXIT: "1", FAKE_INIT_EXIT: "2" }) });
    assert.deepEqual(t.calls(), ["sync", "init"]);
  } finally {
    t.cleanup();
  }
});

test("parseTimeoutMs falls back to 60000 for invalid values", () => {
  assert.equal(parseTimeoutMs(undefined), 60_000);
  assert.equal(parseTimeoutMs("abc"), 60_000);
  assert.equal(parseTimeoutMs("-5"), 60_000);
  assert.equal(parseTimeoutMs("1500"), 1_500);
});

test("parseTimeoutMs clamps to the largest setTimeout delay", () => {
  assert.equal(parseTimeoutMs("2147483647"), 2_147_483_647);
  assert.equal(parseTimeoutMs("2147483648"), 2_147_483_647);
  assert.equal(parseTimeoutMs("99999999999"), 2_147_483_647);
});

test("unreadable lock path is treated as no lock and does not fail ensure", async () => {
  const t = setup();
  const lockDir = join(t.cwd, ".codegraph");
  mkdirSync(join(lockDir, "codegraph.lock"), { recursive: true });
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ FAKE_SYNC_EXIT: "1" }), notify: t.notify });
    assert.deepEqual(t.calls(), ["sync", "init"]);
    assert.equal(t.notes.some((note) => note.level === "warning"), false);
  } finally {
    t.cleanup();
  }
});

test("concurrent init loser that exits non-zero waits for the winner's lock without a warning", async () => {
  const t = setup();
  const lockPath = join(t.cwd, ".codegraph", "codegraph.lock");
  const owner = join(t.root, "owner");
  // The first init to mkdir the owner dir writes the lock (live test PID), then holds it for 1s.
  // The loser waits until the lock appears and exits 3, as a racing codegraph init would.
  writeFileSync(
    join(t.root, "bin", "codegraph"),
    `#!/bin/sh
echo "$1" >> "$FAKE_CODEGRAPH_LOG"
case "$1" in
  sync) exit 1 ;;
  init)
    if mkdir "$FAKE_OWNER_DIR" 2>/dev/null; then
      mkdir -p "$(dirname "$FAKE_LOCK_PATH")"
      echo "$FAKE_LOCK_PID" > "$FAKE_LOCK_PATH"
      sleep 1
      rm -f "$FAKE_LOCK_PATH"
      exit 0
    fi
    i=0
    while [ ! -f "$FAKE_LOCK_PATH" ] && [ $i -lt 200 ]; do sleep 0.05; i=$((i+1)); done
    exit 3 ;;
esac
exit 0
`,
  );
  try {
    const env = t.env({ FAKE_OWNER_DIR: owner, FAKE_LOCK_PATH: lockPath, FAKE_LOCK_PID: String(process.pid) });
    await Promise.all([
      ensureCodegraph({ cwd: t.cwd, env, notify: t.notify }),
      ensureCodegraph({ cwd: t.cwd, env, notify: t.notify }),
    ]);
    assert.deepEqual(t.calls(), ["sync", "sync", "init", "init"]);
    assert.equal(t.notes.some((note) => note.level === "warning"), false, JSON.stringify(t.notes));
    assert.equal(t.notes.some((note) => /init failed/.test(note.message)), false);
    assert.equal(existsSync(lockPath), false);
  } finally {
    t.cleanup();
  }
});

test("no index of its own goes straight to init, without sync", async () => {
  const t = setup(false);
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env(), notify: t.notify });
    assert.deepEqual(t.calls(), ["init"]);
  } finally {
    t.cleanup();
  }
});

test("an ancestor's index is not borrowed: git root without its own index gets init", async () => {
  const t = setup(false);
  try {
    mkdirSync(join(t.root, ".codegraph")); // ancestor index, as with /tmp/.codegraph
    await ensureCodegraph({ cwd: t.cwd, env: t.env(), notify: t.notify, deps: { gitRoot: () => t.cwd } });
    assert.deepEqual(t.calls(), ["init"]);
  } finally {
    t.cleanup();
  }
});

test("a subdirectory syncs and inits at the git root", async () => {
  const t = setup(true);
  try {
    const sub = join(t.cwd, "pkg");
    mkdirSync(sub);
    await ensureCodegraph({ cwd: sub, env: t.env(), notify: t.notify, deps: { gitRoot: () => t.cwd } });
    assert.deepEqual(t.calls(), ["sync"]);
  } finally {
    t.cleanup();
  }
});

test("a git root that is the denylisted HOME is skipped", async () => {
  const t = setup(false);
  try {
    await ensureCodegraph({ cwd: t.cwd, env: t.env({ HOME: t.cwd }), notify: t.notify, deps: { gitRoot: () => t.cwd } });
    assert.deepEqual(t.calls(), []);
  } finally {
    t.cleanup();
  }
});
