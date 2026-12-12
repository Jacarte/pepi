package judge

import (
	"strings"
	"testing"

	"dagger/daggervals/internal/evals/engine"
	"dagger/daggervals/internal/evals/metrics"
	"dagger/daggervals/internal/evals/mutation"
)

func fptr(v float64) *float64 { return &v }

// outcomeWith is one task outcome with metrics; the mutation is optional.
func outcomeWith(linesAdded, comments, noise int, mut *mutation.Result) engine.TaskOutcome {
	m := &metrics.Metrics{
		Production: metrics.CodeMetrics{LinesAdded: linesAdded, CommentLines: comments, NoiseComments: noise,
			Complexity: &metrics.Complexity{Functions: 2, Mean: 4, Max: 6, Over10: 1}},
		Test:     metrics.CodeMetrics{LinesAdded: 5},
		Mutation: mut,
	}
	if linesAdded > 0 {
		m.Production.CommentRatio = fptr(float64(comments) / float64(linesAdded))
	}
	return engine.TaskOutcome{Task: "tasks/x", Metrics: m}
}

func TestCodeTableRendersMeanSpreadDeltaAndDirection(t *testing.T) {
	scored := func(s float64) *mutation.Result { return &mutation.Result{State: mutation.Scored, Score: &s} }
	base := []RunInput{
		{Label: "base", Outcomes: []engine.TaskOutcome{outcomeWith(10, 2, 1, scored(0.5))}},
		{Label: "base", Outcomes: []engine.TaskOutcome{outcomeWith(20, 4, 3, scored(0.7))}},
	}
	after := []RunInput{
		{Label: "after", Outcomes: []engine.TaskOutcome{outcomeWith(6, 0, 0, &mutation.Result{State: mutation.Timeout, Reason: "cap"})}},
	}
	rows := CodeTable(append(base, after...))
	if rows == nil {
		t.Fatal("want a table")
	}
	text := strings.Join(rows, "\n")
	if !strings.Contains(text, "production lines added | ↓ better | 15.00 (10.00–20.00, 2 runs) | 6.00 (6.00–6.00, 1 runs) | -9.00") {
		t.Errorf("lines row wrong:\n%s", text)
	}
	if !strings.Contains(text, "0.60 (0.50–0.70) (2/2 scored; reasons: none)") {
		t.Errorf("base mutation cell wrong:\n%s", text)
	}
	if !strings.Contains(text, "n/a (0/1 scored; reasons: timeout 1)") {
		t.Errorf("after mutation cell should show timeout reason with no score:\n%s", text)
	}
	if strings.Contains(text, "combined") {
		t.Errorf("table must not contain a combined score")
	}
}

func TestCodeTableNilWithoutMetrics(t *testing.T) {
	if rows := CodeTable([]RunInput{{Label: "a", Outcomes: []engine.TaskOutcome{{Task: "tasks/x"}}}}); rows != nil {
		t.Errorf("no metrics: want nil, got %v", rows)
	}
}

func TestCodeTableMissingMetricIsNA(t *testing.T) {
	runs := []RunInput{
		{Label: "base", Outcomes: []engine.TaskOutcome{outcomeWith(4, 1, 0, nil)}},
		{Label: "after", Outcomes: []engine.TaskOutcome{{Task: "tasks/y"}}},
	}
	text := strings.Join(CodeTable(runs), "\n")
	if !strings.Contains(text, "| production lines added | ↓ better | 4.00 (4.00–4.00, 1 runs) | n/a | n/a |") {
		t.Errorf("run without metrics must render n/a:\n%s", text)
	}
}

func TestMutationNoteCountsNoProdChangesAsReason(t *testing.T) {
	scored := 0.8
	note := mutationNote([]mutation.Result{
		{State: mutation.Scored, Score: &scored},
		mutation.NoProdChangesResult(),
	})
	if !strings.Contains(note, "0.80 (0.80–0.80) (1/2 scored; reasons: no-prod-changes 1)") {
		t.Errorf("note: %s", note)
	}
}
