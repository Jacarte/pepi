package judge

import (
	"strings"
	"testing"

	"dagger/daggervals/internal/evals/engine"
	tasks "dagger/daggervals/internal/evals/task"
)

// milestoneOutcome is one cached task outcome with milestones given as id=passed pairs.
func milestoneOutcome(task string, milestones ...string) engine.TaskOutcome {
	var ms []tasks.MilestoneResult
	for _, m := range milestones {
		id, passed, _ := strings.Cut(m, "=")
		ms = append(ms, tasks.MilestoneResult{ID: id, Passed: passed == "1"})
	}
	return engine.TaskOutcome{Task: task, Milestones: ms}
}

func TestMilestoneOrderSortsByNumber(t *testing.T) {
	got := []string{"m10-x", "m2-y", "m1-z", "zz", "m3-w"}
	want := []string{"m1-z", "m2-y", "m3-w", "m10-x", "zz"}
	sortStrings(got, milestoneOrder)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order: got %v, want %v", got, want)
		}
	}
}

func sortStrings(s []string, less func(a, b string) bool) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if less(s[j], s[i]) {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func TestMilestoneTablePassesRatesAndDelta(t *testing.T) {
	runs := []RunInput{
		{Label: "base", Outcomes: []engine.TaskOutcome{milestoneOutcome("tasks/tq-weak2-text", "m2-a=1", "m1-b=1")}},
		{Label: "base", Outcomes: []engine.TaskOutcome{milestoneOutcome("tasks/tq-weak2-text", "m1-b=0", "m2-a=1")}},
		{Label: "after", Outcomes: []engine.TaskOutcome{milestoneOutcome("tasks/tq-weak2-text", "m1-b=1", "m2-a=0")}},
	}
	text := strings.Join(MilestoneTable(runs), "\n")
	// m1 sorts before m2 even though m2 came first in the outcome.
	m1 := strings.Index(text, "| tasks/tq-weak2-text | m1-b |")
	m2 := strings.Index(text, "| tasks/tq-weak2-text | m2-a |")
	if m1 < 0 || m2 < 0 || m1 > m2 {
		t.Fatalf("rows missing or unsorted:\n%s", text)
	}
	if !strings.Contains(text, "| tasks/tq-weak2-text | m1-b | 1/2 (50%) | 1/1 (100%) | +50 |") {
		t.Errorf("m1 row:\n%s", text)
	}
	if !strings.Contains(text, "| tasks/tq-weak2-text | m2-a | 2/2 (100%) | 0/1 (0%) | -100 |") {
		t.Errorf("m2 row:\n%s", text)
	}
}

func TestMilestoneTableSkipsTasksWithoutMilestones(t *testing.T) {
	runs := []RunInput{
		{Label: "base", Outcomes: []engine.TaskOutcome{{Task: "tasks/plain"}}},
		{Label: "after", Outcomes: []engine.TaskOutcome{{Task: "tasks/plain"}}},
	}
	if rows := MilestoneTable(runs); rows != nil {
		t.Errorf("no milestones anywhere: want nil, got %v", rows)
	}
}

func TestMilestoneTableMissingTaskInArmIsNA(t *testing.T) {
	runs := []RunInput{
		{Label: "base", Outcomes: []engine.TaskOutcome{milestoneOutcome("tasks/t", "m1-a=1")}},
		{Label: "after", Outcomes: []engine.TaskOutcome{{Task: "tasks/other"}}},
	}
	text := strings.Join(MilestoneTable(runs), "\n")
	if !strings.Contains(text, "| tasks/t | m1-a | 1/1 (100%) | n/a | n/a |") {
		t.Errorf("missing arm must be n/a:\n%s", text)
	}
}

func TestMilestoneTableOldCacheWithoutMilestonesIsSkipped(t *testing.T) {
	// An old cache has no milestones field at all; decoding gives a nil slice.
	runs := []RunInput{
		{Label: "old", Outcomes: []engine.TaskOutcome{{Task: "tasks/t"}}},
		{Label: "new", Outcomes: []engine.TaskOutcome{milestoneOutcome("tasks/t", "m1-a=1")}},
	}
	text := strings.Join(MilestoneTable(runs), "\n")
	if !strings.Contains(text, "| tasks/t | m1-a | n/a | 1/1 (100%) | n/a |") {
		t.Errorf("old arm without milestones must be n/a:\n%s", text)
	}
}
