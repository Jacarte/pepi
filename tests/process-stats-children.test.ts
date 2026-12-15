import assert from "node:assert/strict";
import { test } from "node:test";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { Collector } from "../extensions/daggervals-process-stats.js";

// Layout observed in a pilot container: the async status step names a child session file that
// is missing while the child runs and complete when the parent exits.
const line = (entry: unknown) => JSON.stringify(entry) + "\n";
const assistantCalls = (...calls: [string, string][]) => ({
  type: "message",
  timestamp: "2026-12-14T20:56:40.000Z",
  message: { role: "assistant", content: calls.map(([name, id]) => ({ type: "toolCall", id, name, arguments: {} })) },
});

test("child tool calls are read from the step session file at capture end, with nested and agent", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "process-stats-children-"));
  const asyncDir = path.join(root, "async-subagent-runs", "run-1");
  const sessionFile = path.join(root, "sessions", "--testbed--", "run-0", "session.jsonl");
  fs.mkdirSync(asyncDir, { recursive: true });
  fs.writeFileSync(path.join(asyncDir, "status.json"), JSON.stringify({
    runId: "run-1", pid: 0,
    steps: [{ agent: "scout", status: "complete", startedAt: 1, endedAt: 2, sessionFile, toolCount: 2 }],
  }));
  const collector = new Collector();
  collector.asyncStart({ id: "run-1", asyncDir });
  // The file does not exist yet: the poll must not drop the child.
  assert.equal(fs.existsSync(sessionFile), false);
  fs.mkdirSync(path.dirname(sessionFile), { recursive: true });
  fs.writeFileSync(sessionFile, line({ type: "session" }) + line(assistantCalls(["codegraph_search", "c1"], ["read", "c2"])) +
    line({ type: "message", message: { role: "toolResult", toolCallId: "c2", isError: true } }));

  const records = collector.records(null, null, 0, Date.now(), 0, null) as Array<Record<string, any>>;
  const calls = records.filter(r => r.type === "tool_call" && r.toolCall.nested).map(r => r.toolCall);
  assert.deepEqual(calls.map(c => [c.tool, c.id, c.status, c.agent, c.nested]), [
    ["codegraph_search", "c1", "ok", "scout", true],
    ["read", "c2", "error", "scout", true],
  ]);
  assert.equal(records.filter(r => r.type === "warning" && /Child session tool calls unavailable/.test(r.message)).length, 0);
  fs.rmSync(root, { recursive: true, force: true });
});
