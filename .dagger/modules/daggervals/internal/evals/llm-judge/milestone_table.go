package judge

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// milestoneCell is one arm's count for one milestone of one task: how many of the arm's runs
// of the task passed it, out of how many runs had the task with milestones.
type milestoneCell struct {
	Passes int
	Runs   int
}

// milestoneKey identifies one row: a task and one of its milestone ids.
type milestoneKey struct {
	Task string
	ID   string
}

var milestoneNumber = regexp.MustCompile(`^m(\d+)`)

// milestoneOrder sorts ids by their leading number (m1, m2, ... m10), then by name. Ids
// without a number sort after the numbered ones.
func milestoneOrder(a, b string) bool {
	na, oka := milestoneNumberOf(a)
	nb, okb := milestoneNumberOf(b)
	switch {
	case oka && okb && na != nb:
		return na < nb
	case oka != okb:
		return oka
	}
	return a < b
}

func milestoneNumberOf(id string) (int, bool) {
	m := milestoneNumber.FindStringSubmatch(id)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// milestoneCounts counts, per arm label, task and milestone id, the passes and the runs that
// had the task with milestones. Runs without milestones (old caches, tasks without them) add
// nothing. ids collects every milestone id seen per task.
func milestoneCounts(runs []RunInput) (counts map[string]map[milestoneKey]milestoneCell, ids map[string][]string, labels []string) {
	counts = map[string]map[milestoneKey]milestoneCell{}
	idSet := map[string]map[string]bool{}
	seen := map[string]bool{}
	for _, r := range runs {
		if !seen[r.Label] {
			seen[r.Label] = true
			labels = append(labels, r.Label)
			counts[r.Label] = map[milestoneKey]milestoneCell{}
		}
		for _, report := range buildReports(r.Outcomes) {
			if len(report.Milestones) == 0 {
				continue
			}
			if idSet[report.Task] == nil {
				idSet[report.Task] = map[string]bool{}
			}
			for _, m := range report.Milestones {
				idSet[report.Task][m.ID] = true
				key := milestoneKey{Task: report.Task, ID: m.ID}
				cell := counts[r.Label][key]
				cell.Runs++
				if m.Passed {
					cell.Passes++
				}
				counts[r.Label][key] = cell
			}
		}
	}
	ids = map[string][]string{}
	for task, set := range idSet {
		for id := range set {
			ids[task] = append(ids[task], id)
		}
		sort.Slice(ids[task], func(i, j int) bool { return milestoneOrder(ids[task][i], ids[task][j]) })
	}
	return counts, ids, labels
}

// MilestoneTable is the per-milestone pass rate of each arm, for every task that has
// milestones: one row per milestone (sorted by its number), passes/runs and the rate, and the
// difference in percentage points against the first arm. It returns nil when no run has
// milestones. It calls no model.
func MilestoneTable(runs []RunInput) []string {
	counts, ids, labels := milestoneCounts(runs)
	if len(ids) == 0 {
		return nil
	}
	tasks := make([]string, 0, len(ids))
	for task := range ids {
		tasks = append(tasks, task)
	}
	sort.Strings(tasks)

	headerCells := append([]string{"task", "milestone"}, labels...)
	for _, label := range labels[1:] {
		headerCells = append(headerCells, "Δpp "+label)
	}
	out := []string{
		"| " + strings.Join(headerCells, " | ") + " |",
		"|" + strings.Repeat(" --- |", len(headerCells)),
	}
	for _, task := range tasks {
		for _, id := range ids[task] {
			key := milestoneKey{Task: task, ID: id}
			cells := []string{task, id}
			var base *milestoneCell
			for i, label := range labels {
				cell, ok := counts[label][key]
				if i == 0 && ok {
					base = &cell
				}
				cells = append(cells, formatMilestoneCell(cell, ok))
			}
			for i, label := range labels {
				if i == 0 {
					continue
				}
				cell, ok := counts[label][key]
				cells = append(cells, formatMilestoneDelta(base, cell, ok))
			}
			out = append(out, "| "+strings.Join(cells, " | ")+" |")
		}
	}
	return out
}

// formatMilestoneCell is "passes/runs (rate%)", or n/a when the arm has no run with the task.
func formatMilestoneCell(c milestoneCell, ok bool) string {
	if !ok || c.Runs == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d/%d (%.0f%%)", c.Passes, c.Runs, 100*rate(c))
}

// formatMilestoneDelta is the arm's pass rate minus the base arm's, in percentage points.
func formatMilestoneDelta(base *milestoneCell, c milestoneCell, ok bool) string {
	if base == nil || base.Runs == 0 || !ok || c.Runs == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%+.0f", 100*(rate(c)-rate(*base)))
}

func rate(c milestoneCell) float64 {
	return float64(c.Passes) / float64(c.Runs)
}
