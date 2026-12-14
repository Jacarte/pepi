# pi-codegraph-ensure

Local pi package. On `session_start` it makes sure the codegraph index for the session cwd exists and is synced.

## Behavior

1. Skips when `CODEGRAPH_ENSURE=0`, the cwd is missing, the basename is `__pi_subagents_worktree_cwd__`, or the cwd is in the denylist.
2. The denylist defaults to `/` and `$HOME`. `CODEGRAPH_ENSURE_DENY` (colon-separated) adds entries.
3. Runs `codegraph sync` silently. If it exits non-zero, runs `codegraph init` and notifies `indexing...` when a UI exists.
4. If the lock `<cwd>/.codegraph/codegraph.lock` is held (PID alive and mtime under 120s), waits for it to clear instead of starting a second init.
5. Everything shares one budget, `CODEGRAPH_ENSURE_TIMEOUT_MS` (default 60000). On timeout the child keeps running detached and the session gets `still indexing in background`.
6. Failures (missing binary, non-zero init, spawn errors) produce a warning notification. The extension never throws.

Subagents (`PI_SUBAGENT_CHILD=1`) run the same check, so each worktree gets its own index.

## Layout

- `extensions/codegraph-ensure.ts`: pi entry, wires `session_start` to the core.
- `extensions/ensure-core.ts`: pure logic with injectable `spawn`, `fs` and clock deps.
- `tests/codegraph-ensure.test.ts` (repo root `tests/`): `node --test` with a fake `codegraph` on PATH.

## Test

    node --test tests/codegraph-ensure.test.ts
