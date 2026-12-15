"""Unit tests for bin/arch-score (run: python3 -m unittest tests/test_arch_score.py)."""
import importlib.machinery
import importlib.util
import io
import json
import os
import re
import tempfile
import unittest
from contextlib import redirect_stdout

ROOT = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
SCRIPT = os.path.join(ROOT, "bin", "arch-score")
loader = importlib.machinery.SourceFileLoader("arch_score", SCRIPT)
spec = importlib.util.spec_from_loader("arch_score", loader)
asc = importlib.util.module_from_spec(spec)
loader.exec_module(asc)

ARCH_TASKS_GO = os.path.join(ROOT, ".dagger/modules/daggervals/internal/evals/task/arch_tasks.go")


def entry(task, calls, usage, output="answer text", start="2026-12-15T10:00:00Z", end="2026-12-15T10:01:30Z"):
    question = asc.ARCH_QUESTIONS[task]
    return {
        "Task": task,
        "ProblemStatement": question + "\n\nDo NOT edit any file. Answer in plain text, concisely (max 25 lines), naming the key files and functions.",
        "Output": output,
        "AgentStats": usage,
        "ProcessStats": {
            "groups": [{"role": "parent", "instances": [{"startedAt": start, "endedAt": end, "durationMs": 90000}]}],
            "toolCalls": calls,
        },
    }


def write_arm(entries):
    fd, path = tempfile.mkstemp(suffix=".json")
    with os.fdopen(fd, "w") as f:
        json.dump(entries, f)
    return path


USAGE = {"cacheRead": 100, "input": 20, "output": 5, "cost_usd": 0.25, "turns": 4}
CALLS = [
    {"tool": "read"}, {"tool": "read"}, {"tool": "bash"},
    {"tool": "codegraph_search"}, {"tool": "grep"},
    {"tool": "subagent"}, {"tool": "read", "agent": "scout"},
]


class ArchQuestionsTest(unittest.TestCase):
    def test_questions_are_the_go_task_questions(self):
        with open(ARCH_TASKS_GO) as f:
            src = f.read()
        for name, question in asc.ARCH_QUESTIONS.items():
            self.assertIn(question, src, name)

    def test_repos_cover_the_five_tasks(self):
        self.assertEqual(sorted(asc.REPOS), sorted(asc.ARCH_QUESTIONS))


class ScoreEntryTest(unittest.TestCase):
    def test_counts_split_parent_calls_by_tool(self):
        m = asc.score_entry(entry("a2", CALLS, USAGE))
        self.assertEqual(m["tool_calls"], 6)  # the child read is not a parent call
        self.assertEqual(m["read_calls"], 2)
        self.assertEqual(m["bash_calls"], 1)
        self.assertEqual(m["codegraph_calls"], 1)
        self.assertEqual(m["other_calls"], 2)  # grep and subagent

    def test_tokens_cost_turns_and_answer_length(self):
        m = asc.score_entry(entry("a2", [], USAGE, output="  abc  "))
        self.assertEqual(m["tokens"], 125)
        self.assertAlmostEqual(m["cost_usd"], 0.25)
        self.assertEqual(m["turns"], 4)
        self.assertEqual(m["answer_chars"], 3)

    def test_wall_clock_comes_from_the_discovery_rule(self):
        m = asc.score_entry(entry("a2", [], USAGE))
        self.assertAlmostEqual(m["wall_s"], 90.0)

    def test_missing_usage_is_zero(self):
        m = asc.score_entry({"ProcessStats": {}, "AgentStats": {}, "Output": ""})
        self.assertEqual((m["tokens"], m["cost_usd"], m["turns"], m["tool_calls"]), (0, 0.0, 0, 0))
        self.assertIsNone(m["wall_s"])


class TaskOfTest(unittest.TestCase):
    def test_matches_question_prefix(self):
        self.assertEqual(asc.task_of(entry("a4", [], USAGE)), "a4")

    def test_unknown_prompt_is_none(self):
        self.assertIsNone(asc.task_of({"ProblemStatement": "something else"}))


class CliTest(unittest.TestCase):
    def run_cli(self, arms):
        paths = [(label, write_arm(entries)) for label, entries in arms]
        args = []
        for label, path in paths:
            args += ["--arm", f"{label}={path}"]
        out = io.StringIO()
        try:
            with redirect_stdout(out):
                self.assertEqual(asc.main(args), 0)
        finally:
            for _, path in paths:
                os.unlink(path)
        return out.getvalue()

    def test_mean_delta_and_percent_against_first_arm(self):
        base = [entry("a2", CALLS, USAGE), entry("a2", CALLS[:2], USAGE)]
        other = [entry("a2", CALLS[:2], {**USAGE, "cost_usd": 0.5})]
        text = self.run_cli([("archnoindex", base), ("archindexed", other)])
        row = next(l for l in text.splitlines() if l.startswith("| tool calls (parent) |"))
        # base 6 and 2 parent calls: mean 4.0 (2-6); other 2.0: delta -2.0, -50.0%
        self.assertIn("4.0 (2.0-6.0)", row)
        self.assertIn("-2.0", row)
        self.assertIn("-50.0%", row)

    def test_per_task_and_median_tables(self):
        runs = [entry("a1", CALLS, USAGE), entry("a1", CALLS[:1], USAGE), entry("a1", CALLS[:3], USAGE)]
        text = self.run_cli([("archnoindex", runs)])
        self.assertIn("| a1 | terraform | archnoindex (n=3) |", text)
        median_row = next(l for l in text.splitlines() if l.startswith("| a1 | terraform | archnoindex | ") and "0.250" in l)
        # median tool calls of 6, 1, 3 is 3.0
        self.assertIn("| 3.0 |", median_row)

    def test_unknown_task_is_skipped_with_a_warning(self):
        bad = {"ProblemStatement": "other question", "AgentStats": {}, "ProcessStats": {}}
        err = io.StringIO()
        with redirect_stdout(io.StringIO()), self.redirect_err(err):
            args = ["--arm", "x=" + write_arm([bad, entry("a3", CALLS, USAGE)])]
            asc.main(args)
        self.assertIn("no arch question matches", err.getvalue())

    def redirect_err(self, buf):
        import contextlib
        return contextlib.redirect_stderr(buf)


if __name__ == "__main__":
    unittest.main()
