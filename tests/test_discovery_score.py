"""Unit tests for bin/discovery-score (run: python3 -m unittest tests/test_discovery_score.py)."""
import importlib.machinery
import importlib.util
import io
import json
import os
import tempfile
import unittest
from contextlib import redirect_stdout

ROOT = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
SCRIPT = os.path.join(ROOT, "bin", "discovery-score")
loader = importlib.machinery.SourceFileLoader("discovery_score", SCRIPT)
spec = importlib.util.spec_from_loader("discovery_score", loader)
ds = importlib.util.module_from_spec(spec)
loader.exec_module(ds)

PROBLEM = "Imports in validate are wrong.\nFix the import handling."
GOLDEN = """diff --git a/pkg/a.go b/pkg/a.go
--- a/pkg/a.go
+++ b/pkg/a.go
@@ -1,3 +1,4 @@ func (c *Ctx) Validate(x int) error {
-func oldHelper() {}
+func newHelper() {}
 func keep() {}
diff --git a/pkg/a_test.go b/pkg/a_test.go
--- a/pkg/a_test.go
+++ b/pkg/a_test.go
@@ -1 +1 @@ func TestThing(t *testing.T) {
+func TestOther(t *testing.T) {}
"""


def write_fixture(base, name, problem, golden, test_patch=""):
    d = os.path.join(base, name)
    os.makedirs(d)
    for fname, text in (("problem.md", problem), ("golden.patch", golden), ("test.patch", test_patch)):
        with open(os.path.join(d, fname), "w") as f:
            f.write(text)


def run_entry(prompt, output, tools=(), usage=None, diff=""):
    return {
        "Task": "https://example.com/repo.git",
        "ProblemStatement": prompt,
        "FinalDiff": diff,
        "Output": output,
        "AgentStats": usage or {"turns": 3, "input": 10, "output": 20, "cacheRead": 100, "cacheWrite": 5, "cost_usd": 0.25},
        "ProcessStats": {"toolCalls": [{"tool": t} for t in tools]},
    }


class GoldenTruthTest(unittest.TestCase):
    def test_files_exclude_tests_and_functions_are_changed_ones(self):
        files, funcs = ds.golden_truth(GOLDEN)
        self.assertEqual(files, {"pkg/a.go"})
        # The hunk header names Validate, but no changed line is under it: only the func lines count.
        self.assertEqual(funcs, {("pkg/a.go", "oldHelper"), ("pkg/a.go", "newHelper")})

    def test_pure_addition_hunk_does_not_take_header_function(self):
        patch = (
            "diff --git a/pkg/a.go b/pkg/a.go\n--- a/pkg/a.go\n+++ b/pkg/a.go\n"
            "@@ -10,3 +10,6 @@ func (n *Node) validateCheckRules(ctx int) {\n"
            " \tx := 1\n+\ty := 2\n+\tz := 3\n }\n"
        )
        _, funcs = ds.golden_truth(patch)
        self.assertEqual(funcs, {("pkg/a.go", "validateCheckRules")}, "an added line under the header is a change")
        patch_context_only = patch.replace("+\ty := 2\n+\tz := 3\n", "")
        _, funcs = ds.golden_truth(patch_context_only)
        self.assertEqual(funcs, set(), "a header function with only context lines is not a change")

    def test_context_func_line_moves_the_current_function(self):
        patch = (
            "diff --git a/pkg/a.go b/pkg/a.go\n--- a/pkg/a.go\n+++ b/pkg/a.go\n"
            "@@ -1,6 +1,6 @@ func Before() {\n"
            " func Execute() error {\n"
            "-\treturn nil\n+\treturn errors.New(\"x\")\n }\n"
        )
        _, funcs = ds.golden_truth(patch)
        self.assertEqual(funcs, {("pkg/a.go", "Execute")})

    def test_receivers_and_generics_give_the_function_name(self):
        patch = (
            "diff --git a/pkg/a.go b/pkg/a.go\n--- a/pkg/a.go\n+++ b/pkg/a.go\n"
            "@@ -1,2 +1,2 @@\n"
            "-func (c *Ctx) Validate(x int) error {\n"
            "+func (p Pair[K, V]) Get(k K) V {\n"
            "+func Map[T any](xs []T) []T {\n"
        )
        _, funcs = ds.golden_truth(patch)
        self.assertEqual(funcs, {("pkg/a.go", "Validate"), ("pkg/a.go", "Get"), ("pkg/a.go", "Map")})

    def test_non_go_paths_are_not_files_or_functions(self):
        readme = (
            "diff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n"
            "@@ -40,3 +40,6 @@ Gin is a web framework\n"
            " ```go\n+func main() {\n+}\n ```\n"
        )
        golden = readme + "diff --git a/pkg/a.go b/pkg/a.go\n--- a/pkg/a.go\n+++ b/pkg/a.go\n@@ -1 +1 @@\n-func A() {}\n+func B() {}\n"
        files, funcs = ds.golden_truth(golden)
        self.assertEqual(files, {"pkg/a.go"})
        self.assertEqual(funcs, {("pkg/a.go", "A"), ("pkg/a.go", "B")})

    def test_docs_only_patch_falls_back_to_non_go_files(self):
        files, funcs = ds.golden_truth("diff --git a/docs/x.md b/docs/x.md\n--- a/docs/x.md\n+++ b/docs/x.md\n@@ -1 +1 @@\n-old\n+new\n")
        self.assertEqual(files, {"docs/x.md"})
        self.assertEqual(funcs, set())

    def test_test_patch_functions_are_not_ground_truth(self):
        _, funcs = ds.golden_truth(GOLDEN)
        self.assertFalse(any(name.startswith("Test") for _, name in funcs))


class ParseAnswerTest(unittest.TestCase):
    def test_sections_and_bullets(self):
        out = "FILES:\n- `pkg/a.go`\npkg/b.go\nSYMBOLS:\npkg/a.go::(*Ctx).Validate\nIMPACT:\npkg/c.go::Caller\n"
        got = ds.parse_answer(out)
        self.assertEqual(got["FILES"], ["pkg/a.go", "pkg/b.go"])
        self.assertEqual(got["SYMBOLS"], ["pkg/a.go::(*Ctx).Validate"])
        self.assertEqual(got["IMPACT"], ["pkg/c.go::Caller"])

    def test_no_files_section_is_none(self):
        self.assertIsNone(ds.parse_answer("SYMBOLS:\nx::F\n"))

    def test_symbol_receiver_syntax_is_tolerated(self):
        self.assertEqual(ds.split_symbol("p/a.go::(*T).Validate"), ("p/a.go", "Validate"))
        self.assertEqual(ds.split_symbol("p/a.go::T.Validate"), ("p/a.go", "Validate"))
        self.assertEqual(ds.split_symbol("p/a.go::Validate"), ("p/a.go", "Validate"))
        self.assertEqual(ds.split_symbol("p/a.go::(*Pair[K, V]).Get(k K) V"), ("p/a.go", "Get"))
        self.assertEqual(ds.split_symbol("p/a.go::Generic[K]"), ("p/a.go", "Generic"))
        self.assertIsNone(ds.split_symbol("no separator"))

    def test_answer_items_are_cleaned(self):
        out = "FILES:\n1. ./pkg/a.go:12 — the validator\n- **pkg/b.go**\n`pkg/c.go`\nSYMBOLS: pkg/a.go::(*Ctx).Validate (method on Ctx)\n"
        got = ds.parse_answer(out)
        self.assertEqual(got["FILES"], ["pkg/a.go", "pkg/b.go", "pkg/c.go"])
        self.assertEqual(got["SYMBOLS"], ["pkg/a.go::(*Ctx).Validate"])

    def test_section_headers_are_tolerant_like_the_go_validator(self):
        out = "## FILES:\npkg/a.go\n**SYMBOLS:**\npkg/a.go::Validate\n`IMPACT:`\npkg/c.go::Caller\n"
        got = ds.parse_answer(out)
        self.assertEqual(got["FILES"], ["pkg/a.go"])
        self.assertEqual(got["SYMBOLS"], ["pkg/a.go::Validate"])
        self.assertEqual(got["IMPACT"], ["pkg/c.go::Caller"])


class ScoreEntryTest(unittest.TestCase):
    def setUp(self):
        self.fixture = {
            "problem": PROBLEM,
            "files": {"pkg/a.go"},
            "funcs": {("pkg/a.go", "Validate"), ("pkg/a.go", "oldHelper"), ("pkg/a.go", "newHelper")},
            "test_files": {"pkg/a_test.go"},
        }

    def test_recall_precision_and_costs(self):
        out = "FILES:\npkg/a.go\npkg/other.go\nSYMBOLS:\npkg/a.go::(*Ctx).Validate\npkg/a.go::Wrong\nIMPACT:\npkg/z.go::Y\n"
        entry = run_entry(PROBLEM + "\n\nbody", out, tools=["codegraph_search", "bash", "bash"])
        m = ds.score_entry(entry, self.fixture)
        self.assertEqual(m["file_recall"], 1.0)
        self.assertEqual(m["file_precision"], 0.5)
        self.assertAlmostEqual(m["sym_recall"], 1 / 3)
        self.assertEqual(m["sym_precision"], 0.5)
        self.assertEqual(m["impact_count"], 1)
        self.assertEqual(m["tokens"], 130)
        self.assertEqual(m["turns"], 3)
        self.assertEqual(m["codegraph_calls"], 1)
        self.assertEqual(m["bash_calls"], 2)
        self.assertFalse(m["edited"])

    def test_missing_answer_scores_zero_and_flags_it(self):
        m = ds.score_entry(run_entry(PROBLEM, "I could not decide."), self.fixture)
        self.assertFalse(m["answer"])
        self.assertNotIn("file_recall", m)

    def test_edited_repo_is_flagged(self):
        entry = run_entry(PROBLEM, "FILES:\npkg/a.go\n", diff="diff --git a/x b/x")
        entry.update({"Valid": False, "ValidationError": "edited files: the discovery agent changed the repository: x"})
        self.assertTrue(ds.score_entry(entry, self.fixture)["edited"])

    def test_edited_is_only_the_validator_rejection_not_a_diff_error(self):
        entry = run_entry(PROBLEM, "FILES:\npkg/a.go\n", diff="Error getting final diff: boom")
        entry.update({"Valid": True, "ValidationError": ""})
        self.assertFalse(ds.score_entry(entry, self.fixture)["edited"])
        entry.update({"Valid": False, "ValidationError": "edited files: the discovery agent changed the repository: a.go"})
        self.assertTrue(ds.score_entry(entry, self.fixture)["edited"])


def instance(role, agent, started, ended, duration_ms=None):
    inst = {"agent": agent, "id": f"{role}-{agent}", "timingSource": "process-uptime/exit", "startedAt": started, "endedAt": ended}
    if duration_ms is not None:
        inst["durationMs"] = duration_ms
    return inst


class WallClockTest(unittest.TestCase):
    def test_parent_and_async_child_overlap_spans_earliest_start_to_latest_end(self):
        # Shape of a cached forcescout run: the async scout child starts and ends inside the parent's span.
        ps = {
            "groups": [
                {"role": "parent", "agentType": "parent", "instances": [
                    instance("parent", "parent", "2026-12-14T21:02:04.234Z", "2026-12-14T21:03:55.551Z", 111316.875)]},
                {"role": "child", "instances": [
                    instance("child", "scout", "2026-12-14T21:02:57.034Z", "2026-12-14T21:03:49.204Z", 52170.0)]},
            ],
            "toolCalls": [],
        }
        self.assertAlmostEqual(ds.wall_clock_s(ps), 111.317, places=3)

    def test_child_running_past_parent_end_extends_the_span(self):
        ps = {
            "groups": [
                {"role": "parent", "instances": [instance("parent", "parent", "2026-12-14T10:00:00.000Z", "2026-12-14T10:01:00.000Z", 60000)]},
                {"role": "child", "instances": [instance("child", "scout", "2026-12-14T10:00:30.000Z", "2026-12-14T10:02:30.500Z")]},
            ],
        }
        self.assertAlmostEqual(ds.wall_clock_s(ps), 150.5)

    def test_nested_children_across_groups_are_all_counted(self):
        ps = {
            "groups": [
                {"role": "parent", "instances": [instance("parent", "parent", "2026-12-14T10:00:00.000Z", "2026-12-14T10:00:10.000Z", 10000)]},
                {"role": "child", "instances": [instance("child", "scout", "2026-12-14T10:00:02.000Z", "2026-12-14T10:00:05.000Z")]},
                {"role": "grandchild", "instances": [instance("grandchild", "scout", "2026-12-14T10:00:04.000Z", "2026-12-14T10:00:40.000Z")]},
            ],
        }
        self.assertAlmostEqual(ds.wall_clock_s(ps), 40.0)

    def test_offset_timestamps_are_compared_as_instants(self):
        ps = {"groups": [{"role": "parent", "instances": [
            instance("parent", "parent", "2026-12-14T12:00:00.000+01:00", "2026-12-14T11:00:30.000Z")]}]}
        self.assertAlmostEqual(ds.wall_clock_s(ps), 30.0)

    def test_falls_back_to_parent_duration_without_timestamps(self):
        ps = {"groups": [{"role": "parent", "instances": [
            {"agent": "parent", "id": "parent", "durationMs": 42500.0, "timingSource": "process-uptime/exit"}]}]}
        self.assertEqual(ds.wall_clock_s(ps), 42.5)

    def test_unparsable_timestamps_fall_back_to_parent_duration(self):
        ps = {"groups": [{"role": "parent", "instances": [
            instance("parent", "parent", "not-a-time", "2026-12-14T10:00:00.000Z", 8000)]}]}
        self.assertEqual(ds.wall_clock_s(ps), 8.0)

    def test_n_a_only_when_no_timing_at_all(self):
        self.assertIsNone(ds.wall_clock_s({"groups": [{"role": "parent", "instances": [{"agent": "parent", "id": "parent"}]}]}))
        self.assertIsNone(ds.wall_clock_s({}))
        self.assertIsNone(ds.wall_clock_s(None))

    def test_score_entry_carries_wall_clock(self):
        fixture = {"problem": PROBLEM, "files": {"pkg/a.go"}, "funcs": set(), "test_files": set()}
        entry = run_entry(PROBLEM, "FILES:\npkg/a.go\n")
        entry["ProcessStats"]["groups"] = [{"role": "parent", "instances": [
            instance("parent", "parent", "2026-12-14T21:02:04.234Z", "2026-12-14T21:03:55.551Z", 111316.875)]}]
        self.assertAlmostEqual(ds.score_entry(entry, fixture)["wall_s"], 111.317, places=3)


class CliTest(unittest.TestCase):
    def test_arms_table_and_fixture_mapping(self):
        with tempfile.TemporaryDirectory() as tmp:
            golden_dir = os.path.join(tmp, "golang")
            write_fixture(golden_dir, "g1", PROBLEM, GOLDEN, "diff --git a/pkg/a_test.go b/pkg/a_test.go\n")
            base_file = os.path.join(tmp, "base-1@go@only=g1")
            fwd_file = os.path.join(tmp, "forcecg-1@go@only=g1")
            with open(base_file, "w") as f:
                json.dump([run_entry(PROBLEM + "\n\nDo NOT edit", "FILES:\npkg/a.go\nSYMBOLS:\npkg/a.go::Validate\nIMPACT:\n", tools=["bash"])], f)
            with open(fwd_file, "w") as f:
                json.dump([run_entry(PROBLEM + "\n\nDo NOT edit", "FILES:\npkg/a.go\nSYMBOLS:\npkg/a.go::Validate\nIMPACT:\npkg/x.go::Y\n", tools=["codegraph_explore"])], f)
            buf = io.StringIO()
            with redirect_stdout(buf):
                rc = ds.main(["--golden-dir", golden_dir, "--arm", f"base={base_file}", "--arm", f"forcecg={fwd_file}"])
            out = buf.getvalue()
            self.assertEqual(rc, 0)
            self.assertIn("| metric | base (n=1) | forcecg (n=1) | Δ forcecg vs base |", out)
            self.assertIn("| file recall | 1.00 (1.00-1.00) | 1.00 (1.00-1.00) |", out)
            self.assertIn("| IMPACT entries | 0.0 (0.0-0.0) | 1.0 (1.0-1.0) |", out)
            self.assertIn("| arm | file | task |", out)
            self.assertNotIn("not in the cached files", out)

    def test_wall_clock_row_and_per_run_column(self):
        with tempfile.TemporaryDirectory() as tmp:
            golden_dir = os.path.join(tmp, "golang")
            write_fixture(golden_dir, "g1", PROBLEM, GOLDEN)
            files = []
            for label, secs in (("base", 60), ("forcescout", 90)):
                entry = run_entry(PROBLEM, "FILES:\npkg/a.go\n")
                entry["ProcessStats"]["groups"] = [{"role": "parent", "instances": [
                    instance("parent", "parent", "2026-12-14T10:00:00.000Z", f"2026-12-14T10:{secs // 60:02d}:{secs % 60:02d}.000Z")]}]
                path = os.path.join(tmp, f"{label}-1@discovery")
                with open(path, "w") as f:
                    json.dump([entry], f)
                files.append((label, path))
            buf = io.StringIO()
            with redirect_stdout(buf):
                ds.main(["--golden-dir", golden_dir, "--arm", f"base={files[0][1]}", "--arm", f"forcescout={files[1][1]}"])
            out = buf.getvalue()
            self.assertIn("| wall clock s | 60.0 (60.0-60.0) | 90.0 (90.0-90.0) | +30.0 |", out)
            self.assertIn("| arm | file | task | file R/P | sym R/P | IMPACT | tokens | wall s |", out)
            self.assertIn("| base | base-1@discovery | g1 | 1.00/1.00 | 0.00/0.00 | 0 |", out.split("| arm | file")[1])
            self.assertIn("| 60.0 |", out)
            self.assertIn("| 90.0 |", out)

    def test_ground_truth_mode_lists_fixture(self):
        with tempfile.TemporaryDirectory() as tmp:
            golden_dir = os.path.join(tmp, "golang")
            write_fixture(golden_dir, "g1", PROBLEM, GOLDEN)
            buf = io.StringIO()
            with redirect_stdout(buf):
                ds.main(["--golden-dir", golden_dir, "--arm", "x=/dev/null", "--ground-truth"])
            self.assertIn("pkg/a.go::newHelper", buf.getvalue())
            self.assertIn("test.patch files (excluded): none", buf.getvalue())


if __name__ == "__main__":
    unittest.main()
