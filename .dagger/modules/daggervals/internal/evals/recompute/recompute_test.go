package recompute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const realSeed = "/Users/javier.cabrera/DEV/pepi-eval-tasks-metrics/tasks/memory-recall/seed"

// TestWorkspaceAppliesCachedFinalDiff uses a FinalDiff cached by a real run of tasks/memory-recall.
func TestWorkspaceAppliesCachedFinalDiff(t *testing.T) {
	if _, err := os.Stat(realSeed); err != nil {
		t.Skipf("tasks clone not present: %v", err)
	}
	diff, err := os.ReadFile("testdata/memory-recall-final.diff")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := Workspace(realSeed, string(diff))
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	answer, err := os.ReadFile(filepath.Join(dir, "ANSWER.txt"))
	if err != nil {
		t.Fatalf("ANSWER.txt not created: %v", err)
	}
	if strings.TrimSpace(string(answer)) != "217" {
		t.Errorf("ANSWER.txt: got %q", answer)
	}
}

func TestWorkspaceRejectsDiffThatDoesNotApply(t *testing.T) {
	seed := t.TempDir()
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-missing\n+two\n"
	if _, err := Workspace(seed, bad); err == nil {
		t.Fatal("want an error when the diff does not apply")
	}
}

// TestMetricsFromSeedAndDiff recomputes the metrics of a Go change applied to a seed.
func TestMetricsFromSeedAndDiff(t *testing.T) {
	seed := t.TempDir()
	base := "package pkg\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	if err := os.WriteFile(filepath.Join(seed, "a.go"), []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,5 +1,8 @@\n package pkg\n \n func Add(a, b int) int {\n+\tif a > 0 && b > 0 {\n+\t\treturn a\n+\t}\n \treturn a + b\n }\n"
	m, err := Metrics(seed, diff)
	if err != nil {
		t.Fatal(err)
	}
	if m.Production.LinesAdded != 3 || m.Production.FilesChanged != 1 {
		t.Errorf("production: %+v", m.Production)
	}
	if m.Production.Complexity == nil || m.Production.Complexity.Max != 3 {
		t.Errorf("complexity: want max 3 (1 + if + &&), got %+v", m.Production.Complexity)
	}
}

func TestMetricsOfEmptyDiffAreZeroNotMissing(t *testing.T) {
	seed := t.TempDir()
	m, err := Metrics(seed, "")
	if err != nil {
		t.Fatal(err)
	}
	if m.Production.LinesAdded != 0 || m.Production.Complexity != nil {
		t.Errorf("empty diff: %+v", m.Production)
	}
}
