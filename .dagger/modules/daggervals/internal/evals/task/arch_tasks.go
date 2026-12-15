package task

import (
	"context"
	"dagger/daggervals/internal/dagger"
	"fmt"
	"slices"
	"strings"
)

// archInstruction is appended to the question of every architecture task. The agent answers in
// plain text; it must not change the repo.
const archInstruction = "Do NOT edit any file. Answer in plain text, concisely (max 25 lines), naming the key files and functions."

// ArchPrompt is the prompt of an architecture task: the question, then the answer format.
func ArchPrompt(question string) string {
	return strings.TrimRight(question, "\n") + "\n\n" + archInstruction
}

// ArchTasks are the architecture questions of the arch suite, one per repo: the main agent
// answers each without subagents. a1..a5 reuse the repo and commit of the go fixture of the same
// repo (a1 g1, a2 g3, a3 g4, a4 g5, a5 g6).
var ArchTasks = archTasksOf([]archQuestion{
	{"a1", "g1", "How does Terraform build and walk its resource dependency graph when running plan?"},
	{"a2", "g3", "How does gin route requests through its middleware chain?"},
	{"a3", "g4", "How does Caddy load its configuration and provision its modules?"},
	{"a4", "g5", "How does Prometheus scrape a target and append the samples to the TSDB head?"},
	{"a5", "g6", "How does the kube-scheduler choose a node for a pod (scheduling cycle: filter, score, bind)?"},
})

// archQuestion pairs an arch task name with the fixture whose repo it asks about.
type archQuestion struct {
	Name     string
	Fixture  string
	Question string
}

func archTasksOf(questions []archQuestion) []FixTask {
	fixtures := append(slices.Clone(GoTasks), discoveryOnlyGoTasks...)
	out := make([]FixTask, len(questions))
	for i, q := range questions {
		j := slices.IndexFunc(fixtures, func(t FixTask) bool { return t.Name == q.Fixture })
		if j < 0 {
			panic(fmt.Sprintf("arch task %s: no fixture %s", q.Name, q.Fixture))
		}
		fixture := fixtures[j]
		out[i] = FixTask{
			Name:             q.Name,
			ProblemStatement: ArchPrompt(q.Question),
			Env:              fixture.Env,
			TestEnv:          discoveryTestEnvOf(fixture.Env),
			Oracle:           ArchOracle{},
		}
	}
	return out
}

// ArchOracle validates an architecture answer: the run must print a non-empty answer and the
// repo must be unchanged. It never runs the tests.
type ArchOracle struct{}

func (ArchOracle) ValidateFinalAnswer(ctx context.Context, container *dagger.Container) (bool, error) {
	changed, err := container.
		WithWorkdir(goWorkdir).
		WithExec([]string{"bash", "-c", changedFilesScript()}).
		Stdout(ctx)
	if err != nil {
		return false, err
	}
	answer, err := container.Stdout(ctx)
	if err != nil {
		return false, err
	}
	return ValidateArchAnswer(answer, nonEmptyLines(changed))
}

// ValidateArchAnswer is the pure part of ArchOracle: no file may have changed and the answer must
// not be blank.
func ValidateArchAnswer(answer string, changed []string) (bool, error) {
	if err := editedFilesError("arch", changed); err != nil {
		return false, err
	}
	if strings.TrimSpace(answer) == "" {
		return false, fmt.Errorf("arch answer is empty")
	}
	return true, nil
}
