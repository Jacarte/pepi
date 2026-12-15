package task

import (
	"os"
	"strings"
	"testing"
)

func TestArchTasksAreTheFiveQuestionsOnTheFixtureRepos(t *testing.T) {
	want := []struct{ name, repo, commit string }{
		{"a1", "https://github.com/hashicorp/terraform.git", "24833a2b062126a71ef30a86a6d1fc3823afdfdb"},
		{"a2", "https://github.com/gin-gonic/gin.git", "09a3650c97ca7ef3a542d428a9fb2c8da8c18002"},
		{"a3", "https://github.com/caddyserver/caddy.git", "0e2c7e1d35b287fc0e56d6db2951f791e09b5a37"},
		{"a4", "https://github.com/prometheus/prometheus.git", "16bba78f1549cfd7909b61ebd7c55c822c86630b"},
		{"a5", "https://github.com/kubernetes/kubernetes.git", "1c18310db573bb430f2b9fd03413d1296388ed1f"},
	}
	if len(ArchTasks) != len(want) {
		t.Fatalf("got %d arch tasks, want %d", len(ArchTasks), len(want))
	}
	for i, w := range want {
		tk := ArchTasks[i]
		env := tk.Env.(GoTask)
		if tk.Name != w.name || env.Repo != w.repo || env.Commit != w.commit {
			t.Errorf("task %d: got %s %s@%s, want %s %s@%s", i, tk.Name, env.Repo, env.Commit, w.name, w.repo, w.commit)
		}
		if env.Shallow != (w.name == "a5") {
			t.Errorf("%s: shallow=%v, want only a5 shallow", tk.Name, env.Shallow)
		}
		if tk.GoldenPatch != "" {
			t.Errorf("%s: arch tasks have no golden patch", tk.Name)
		}
		if _, ok := tk.Oracle.(ArchOracle); !ok {
			t.Errorf("%s: oracle is %T, want ArchOracle", tk.Name, tk.Oracle)
		}
		if _, ok := tk.TestEnv.(DiscoveryTestEnv); !ok {
			t.Errorf("%s: test env is %T, want DiscoveryTestEnv (history scrub, no test patch)", tk.Name, tk.TestEnv)
		}
	}
}

func TestArchPromptIsQuestionThenReadOnlyInstruction(t *testing.T) {
	got := ArchPrompt("How does gin route requests through its middleware chain?\n")
	want := "How does gin route requests through its middleware chain?\n\n" +
		"Do NOT edit any file. Answer in plain text, concisely (max 25 lines), naming the key files and functions."
	if got != want {
		t.Fatalf("prompt = %q", got)
	}
}

// Every question is also in the Go source: the scorer (bin/arch-score) matches the cached runs
// by these texts, so a reworded question must change both.
func TestArchQuestionsMatchTheArchScorer(t *testing.T) {
	src, err := os.ReadFile("arch_tasks.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range ArchTasks {
		question, _, _ := strings.Cut(tk.ProblemStatement, "\n\n"+archInstruction)
		if !strings.Contains(string(src), question) {
			t.Errorf("%s: question %q not in arch_tasks.go", tk.Name, question)
		}
	}
}

func TestArchTasksSelectByName(t *testing.T) {
	got, err := SelectFixTasks(ArchTasks, []string{"a2", "a5"})
	if err != nil || len(got) != 2 || got[0].Name != "a2" || got[1].Name != "a5" {
		t.Fatalf("select a2,a5 = %v, %v", got, err)
	}
	if _, err := SelectFixTasks(ArchTasks, []string{"g1"}); err == nil || !strings.Contains(err.Error(), "available tasks: a1, a2, a3, a4, a5") {
		t.Fatalf("arch suite must reject g1 and list a1..a5: %v", err)
	}
}

func TestValidateArchAnswer(t *testing.T) {
	if ok, err := ValidateArchAnswer("FILES: none\nThe scheduler is in pkg/x.go.", nil); !ok || err != nil {
		t.Fatalf("answer with no edits: %v, %v", ok, err)
	}
	if _, err := ValidateArchAnswer("  \n", nil); err == nil || !strings.Contains(err.Error(), "arch answer is empty") {
		t.Fatalf("blank answer: %v", err)
	}
	_, err := ValidateArchAnswer("answer", []string{"a.go", "b.go"})
	if err == nil || err.Error() != "edited files: the arch agent changed the repository: a.go, b.go" {
		t.Fatalf("edited repo: %v", err)
	}
}

func TestValidateDiscoveryAnswerEditedFilesMessageUnchanged(t *testing.T) {
	_, err := ValidateDiscoveryAnswer("FILES:\na.go", []string{"a.go"})
	if err == nil || err.Error() != "edited files: the discovery agent changed the repository: a.go" {
		t.Fatalf("discovery edited message: %v", err)
	}
}
