package task

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestDiscoveryPromptKeepsProblemThenInstruction(t *testing.T) {
	got := DiscoveryPrompt("Fix the bug.\n")
	if !strings.HasPrefix(got, "Fix the bug.\n\nDo NOT edit, create or delete any file") {
		t.Fatalf("prompt does not start with the problem then the instruction:\n%s", got)
	}
	for _, want := range []string{"`FILES:`", "`SYMBOLS:`", "`IMPACT:`", "path::FunctionOrMethodName", "max 12", "max 20", "No other text after the lists."} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func TestDiscoveryTasksWrapGoFixtures(t *testing.T) {
	names := taskNames(DiscoveryTasks)
	if want := "g1, g2, g3, g4, g5, g6"; strings.Join(names, ", ") != want {
		t.Fatalf("discovery tasks are %s, want %s", strings.Join(names, ", "), want)
	}
	for i, tk := range DiscoveryTasks {
		if i >= len(GoTasks) {
			continue
		}
		if tk.Name != GoTasks[i].Name || tk.GoldenPatch != GoTasks[i].GoldenPatch {
			t.Errorf("task %d: name or golden patch differs from the go fixture", i)
		}
		if tk.ProblemStatement != DiscoveryPrompt(GoTasks[i].ProblemStatement) {
			t.Errorf("%s: prompt is not the discovery prompt of the go problem", tk.Name)
		}
		if _, ok := tk.Oracle.(DiscoveryOracle); !ok {
			t.Errorf("%s: oracle is %T, want DiscoveryOracle", tk.Name, tk.Oracle)
		}
	}
}

func TestValidateDiscoveryAnswer(t *testing.T) {
	answer := "FILES:\ninternal/x.go\nSYMBOLS:\ninternal/x.go::F\nIMPACT:\n"
	tests := []struct {
		name    string
		answer  string
		changed []string
		valid   bool
		errSub  string
	}{
		{"files section", answer, nil, true, ""},
		{"bold files header", "**FILES:**\ninternal/x.go\n", nil, true, ""},
		{"backticked files header", "`FILES:`\ninternal/x.go\n", nil, true, ""},
		{"inline first item", "## FILES: internal/x.go\n", nil, true, ""},
		{"no files section", "SYMBOLS:\nx::F\n", nil, false, "no FILES: section"},
		{"edited repo", answer, []string{"internal/x.go"}, false, "edited files"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid, err := ValidateDiscoveryAnswer(tt.answer, tt.changed)
			if valid != tt.valid {
				t.Fatalf("valid = %v, want %v (err %v)", valid, tt.valid, err)
			}
			if tt.errSub == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.errSub != "" && (err == nil || !strings.Contains(err.Error(), tt.errSub)) {
				t.Fatalf("want error containing %q, got %v", tt.errSub, err)
			}
		})
	}
}

func TestValidateDiscoveryAnswerNamesChangedFiles(t *testing.T) {
	_, err := ValidateDiscoveryAnswer("FILES:\n", []string{"a.go", "b.go"})
	if err == nil || !strings.Contains(err.Error(), "edited files") || !strings.Contains(err.Error(), "a.go, b.go") {
		t.Fatalf("error does not name the changed files: %v", err)
	}
}

func TestValidateDiscoveryAnswerCapsChangedFileNames(t *testing.T) {
	var changed []string
	for i := 0; i < 12; i++ {
		changed = append(changed, fmt.Sprintf("f%02d.go", i))
	}
	_, err := ValidateDiscoveryAnswer("FILES:\n", changed)
	if err == nil || !strings.Contains(err.Error(), "f09.go") || strings.Contains(err.Error(), "f10.go") || !strings.Contains(err.Error(), "and 2 more") {
		t.Fatalf("want first 10 names and a count of the rest, got %v", err)
	}
}

func TestDiscoveryTestEnvDoesNotApplyTestPatch(t *testing.T) {
	script, err := DiscoveryTestEnv{}.Script(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "git apply") {
		t.Fatalf("discovery env must not apply the test patch:\n%s", script)
	}
	if !strings.Contains(script, "git write-tree > "+BaseTreeFile) {
		t.Fatalf("discovery env must write the base tree:\n%s", script)
	}
}

func TestDiscoveryTestEnvScrubsGitHistory(t *testing.T) {
	script, err := DiscoveryTestEnv{}.Script(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"rm -rf .git", "git init -q", "git add -A -f", "commit -qm base"} {
		if !strings.Contains(script, want) {
			t.Errorf("discovery env must scrub the history (missing %q):\n%s", want, script)
		}
	}
	if strings.Index(script, "rm -rf .git") > strings.Index(script, "git write-tree") {
		t.Fatalf("history scrub must run before the base tree is written:\n%s", script)
	}
}

func TestGoTestEnvDoesNotScrubGitHistory(t *testing.T) {
	script, err := GoTestEnv{TestPatch: "diff --git a/x b/x\n"}.Script(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "rm -rf .git") || strings.Contains(script, "git init") {
		t.Fatalf("go env must keep its git history:\n%s", script)
	}
}

func TestDiscoveryTasksUseNoTestPatchButKeepGoldenPatch(t *testing.T) {
	for _, tk := range DiscoveryTasks {
		if _, ok := tk.TestEnv.(DiscoveryTestEnv); !ok {
			t.Errorf("%s: TestEnv is %T, want DiscoveryTestEnv", tk.Name, tk.TestEnv)
		}
		if tk.GoldenPatch == "" {
			t.Errorf("%s: golden patch must be kept for scoring", tk.Name)
		}
	}
}

func taskNames(tasks []FixTask) []string {
	var names []string
	for _, tk := range tasks {
		names = append(names, tk.Name)
	}
	return names
}

func TestGoSuiteStaysG1ToG5WhileDiscoveryAddsG6(t *testing.T) {
	if got, want := strings.Join(taskNames(GoTasks), ", "), "g1, g2, g3, g4, g5"; got != want {
		t.Fatalf("GoTasks are %s, want %s", got, want)
	}
	if _, err := SelectFixTasks(GoTasks, []string{"g6"}); err == nil || !strings.Contains(err.Error(), "available tasks: g1, g2, g3, g4, g5") {
		t.Fatalf("go suite must reject g6 and list g1..g5: %v", err)
	}
	if got, err := SelectFixTasks(DiscoveryTasks, []string{"g6"}); err != nil || len(got) != 1 || got[0].Name != "g6" {
		t.Fatalf("discovery must select g6: %+v, %v", got, err)
	}
}

func TestDiscoveryTestEnvShallowFetchesOnlyTheCommit(t *testing.T) {
	env := discoveryTestEnvOf(GoTask{Repo: "https://github.com/kubernetes/kubernetes.git", Commit: "abc", Shallow: true})
	script, err := env.Script(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"git init -q", "git remote add origin https://github.com/kubernetes/kubernetes.git", "git fetch -q --depth 1 origin abc", "git checkout -q FETCH_HEAD", "rm -rf .git"} {
		if !strings.Contains(script, want) {
			t.Errorf("shallow env missing %q:\n%s", want, script)
		}
	}
	if strings.Index(script, "git fetch") > strings.Index(script, "rm -rf .git") {
		t.Fatalf("fetch must run before the history scrub:\n%s", script)
	}
}

func TestDiscoveryTestEnvFullCloneScriptUnchanged(t *testing.T) {
	env := discoveryTestEnvOf(GoTask{Repo: "https://github.com/hashicorp/terraform.git", Commit: "abc"})
	if env != (DiscoveryTestEnv{}) {
		t.Fatalf("non-shallow task must use the plain discovery env, got %+v", env)
	}
	script, err := env.Script(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := "cd " + goWorkdir + "\n" + discoveryHistoryScrub + "\n" + stageAgentWork + "\ngit write-tree > " + BaseTreeFile + "\n"
	if script != want {
		t.Fatalf("full-clone script changed:\n%s", script)
	}
}

func TestShallowGoTaskSkipsCloneOnlyWhenShallow(t *testing.T) {
	g6 := discoveryOnlyGoTasks[0].Env.(GoTask)
	if !g6.Shallow || g6.Commit != "1c18310db573bb430f2b9fd03413d1296388ed1f" || g6.Repo != "https://github.com/kubernetes/kubernetes.git" {
		t.Fatalf("g6 env %+v", g6)
	}
	for _, tk := range GoTasks {
		if tk.Env.(GoTask).Shallow {
			t.Errorf("%s must not be shallow", tk.Name)
		}
	}
}

func TestChangedFilesScriptIgnoresExecutablesAndCodegraph(t *testing.T) {
	script := changedFilesScript()
	for _, want := range []string{"git diff --name-only", "--others --exclude-standard", "[ -x", "codegraph"} {
		if !strings.Contains(script, want) {
			t.Errorf("changed files script missing %q:\n%s", want, script)
		}
	}
}

// --prebuilt-index adds the codegraph init after the base tree is written; without it the test
// env script has no init.
func TestDiscoveryTestEnvPrebuiltIndex(t *testing.T) {
	ctx := context.Background()
	off, err := DiscoveryTestEnv{Shallow: true, Repo: "https://example.com/r.git", Commit: "abc"}.Script(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(off, "codegraph init") {
		t.Fatalf("script without --prebuilt-index runs codegraph:\n%s", off)
	}
	on, err := DiscoveryTestEnv{Shallow: true, Repo: "https://example.com/r.git", Commit: "abc", PrebuiltIndex: true}.Script(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(on, off) || !strings.HasSuffix(on, prebuiltIndexScript) {
		t.Fatalf("script with --prebuilt-index must be the base script plus the init:\n%s", on)
	}
	if !strings.Contains(on, "codegraph init "+WorkspaceDir+" ") || !strings.Contains(on, "exit 1") {
		t.Fatalf("init step must fail the env: %s", prebuiltIndexScript)
	}
}
