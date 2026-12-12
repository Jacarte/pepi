package judge

import (
	"fmt"
	"sort"
	"strings"

	"dagger/daggervals/internal/evals/engine"
	"dagger/daggervals/internal/evals/mutation"
)

// codeRun is the metrics of one run (one cache file), summed or pooled over its tasks.
// A nil field is n/a for the run: no task had the number.
type codeRun struct {
	ProdLinesAdded   *float64
	TestLinesAdded   *float64
	ProdCommentRatio *float64
	ProdNoise        *float64
	ProdComplexity   *float64
	ProdComplexMax   *float64
	ProdOver10       *float64
	// Mutation is set when the run has any Go task; Mutations are its per-task results.
	Mutations []mutation.Result
}

// codeRow is one metric of the report table. Better is the direction of the better value.
type codeRow struct {
	Metric string
	Better string
	// Values are per arm, nil when no run of the arm has the metric.
	Values []*numStatsValue
	// Note is a text cell per arm (the mutation states), used instead of Values.
	Notes []string
}

// numStatsValue is one arm's value of a metric: the mean over its runs and the spread.
type numStatsValue struct {
	Mean, Min, Max float64
	N              int
}

// summarizeRun sums the per-task metrics of one run. It is nil when no task has metrics.
func summarizeRun(outcomes []engine.TaskOutcome) codeRun {
	var out codeRun
	var prodLines, testLines, prodComments, prodNoise, funcs, funcSum, over, complexMax float64
	var haveProd, haveTest, haveFuncs, haveNoise, haveComplex bool
	for _, r := range buildReports(outcomes) {
		if r.Metrics == nil {
			continue
		}
		p, t := r.Metrics.Production, r.Metrics.Test
		prodLines, haveProd = prodLines+float64(p.LinesAdded), true
		testLines, haveTest = testLines+float64(t.LinesAdded), true
		prodComments += float64(p.CommentLines)
		prodNoise, haveNoise = prodNoise+float64(p.NoiseComments), true
		if p.Complexity != nil {
			funcs += float64(p.Complexity.Functions)
			funcSum += p.Complexity.Mean * float64(p.Complexity.Functions)
			over += float64(p.Complexity.Over10)
			if float64(p.Complexity.Max) > complexMax {
				complexMax = float64(p.Complexity.Max)
			}
			haveFuncs, haveComplex = true, true
		}
		if r.Metrics.Mutation != nil {
			out.Mutations = append(out.Mutations, *r.Metrics.Mutation)
		}
	}
	if haveProd {
		out.ProdLinesAdded = &prodLines
		out.ProdNoise = ptrIf(haveNoise, prodNoise)
		if prodLines > 0 {
			ratio := prodComments / prodLines
			out.ProdCommentRatio = &ratio
		}
	}
	if haveTest {
		out.TestLinesAdded = &testLines
	}
	if haveFuncs && funcs > 0 {
		mean := funcSum / funcs
		out.ProdComplexity = &mean
	}
	if haveComplex {
		out.ProdComplexMax = &complexMax
		out.ProdOver10 = &over
	}
	return out
}

func ptrIf(ok bool, v float64) *float64 {
	if !ok {
		return nil
	}
	return &v
}

// codeValues collects the non-nil values of one metric over the runs of an arm.
func codeValues(runs []codeRun, pick func(codeRun) *float64) []float64 {
	var out []float64
	for _, r := range runs {
		if v := pick(r); v != nil {
			out = append(out, *v)
		}
	}
	return out
}

// valueOf is the mean and spread (min, max) of values, nil when empty.
func valueOf(values []float64) *numStatsValue {
	if len(values) == 0 {
		return nil
	}
	v := numStatsValue{Min: values[0], Max: values[0], N: len(values)}
	var sum float64
	for _, x := range values {
		sum += x
		if x < v.Min {
			v.Min = x
		}
		if x > v.Max {
			v.Max = x
		}
	}
	v.Mean = sum / float64(len(values))
	return &v
}

// mutationNote states the mutation score of an arm: the mean over the scored tasks, how many
// of its tasks were scored, and why the others were not.
func mutationNote(results []mutation.Result) string {
	var scores []float64
	reasons := map[string]int{}
	for _, res := range results {
		if res.State == mutation.Scored && res.Score != nil {
			scores = append(scores, *res.Score)
			continue
		}
		reasons[string(res.State)]++
	}
	if len(results) == 0 {
		return "n/a"
	}
	mean := "n/a"
	if v := valueOf(scores); v != nil {
		mean = fmt.Sprintf("%.2f (%.2f–%.2f)", v.Mean, v.Min, v.Max)
	}
	var states []string
	for state, n := range reasons {
		states = append(states, fmt.Sprintf("%s %d", state, n))
	}
	sort.Strings(states)
	reason := "none"
	if len(states) > 0 {
		reason = strings.Join(states, ", ")
	}
	return fmt.Sprintf("%s (%d/%d scored; reasons: %s)", mean, len(scores), len(results), reason)
}

// CodeTable builds the report table of the arms' code metrics, one row per metric: per arm the
// mean over the arm's runs with the min-max spread, and the delta against the first arm. It
// returns nil when no run has metrics. It calls no model.
func CodeTable(runs []RunInput) []string {
	var labels []string
	byLabel := map[string][]codeRun{}
	mutByLabel := map[string][]mutation.Result{}
	seen := map[string]bool{}
	anyMetrics := false
	for _, r := range runs {
		if !seen[r.Label] {
			seen[r.Label] = true
			labels = append(labels, r.Label)
		}
		cr := summarizeRun(r.Outcomes)
		if cr.ProdLinesAdded != nil {
			anyMetrics = true
		}
		byLabel[r.Label] = append(byLabel[r.Label], cr)
		mutByLabel[r.Label] = append(mutByLabel[r.Label], cr.Mutations...)
	}
	if !anyMetrics {
		return nil
	}
	rows := []struct {
		name, better string
		pick         func(codeRun) *float64
	}{
		{"production lines added", "lower", func(c codeRun) *float64 { return c.ProdLinesAdded }},
		{"production comment ratio", "lower", func(c codeRun) *float64 { return c.ProdCommentRatio }},
		{"production noise comments", "lower", func(c codeRun) *float64 { return c.ProdNoise }},
		{"production complexity mean", "lower", func(c codeRun) *float64 { return c.ProdComplexity }},
		{"production complexity max", "lower", func(c codeRun) *float64 { return c.ProdComplexMax }},
		{"production functions over 10", "lower", func(c codeRun) *float64 { return c.ProdOver10 }},
		{"test lines added (informational)", "lower", func(c codeRun) *float64 { return c.TestLinesAdded }},
	}
	table := make([]codeRow, 0, len(rows)+1)
	for _, row := range rows {
		cr := codeRow{Metric: row.name, Better: row.better}
		for _, label := range labels {
			cr.Values = append(cr.Values, valueOf(codeValues(byLabel[label], row.pick)))
		}
		table = append(table, cr)
	}
	mut := codeRow{Metric: "mutation score (killed/(killed+survived))", Better: "higher"}
	for _, label := range labels {
		mut.Notes = append(mut.Notes, mutationNote(mutByLabel[label]))
	}
	table = append(table, mut)
	return renderCodeTable(labels, table)
}

// renderCodeTable writes the table as Markdown: a column per arm, the delta against the first
// arm, and a direction marker per metric. It has no combined score.
func renderCodeTable(labels []string, rows []codeRow) []string {
	header := "| metric | better | " + strings.Join(labels, " | ") + " |"
	for _, label := range labels[1:] {
		header += " Δ " + label + " |"
	}
	cols := 2 + len(labels) + len(labels) - 1
	out := []string{header, "|" + strings.Repeat(" --- |", cols)}
	for _, row := range rows {
		cells := []string{row.Metric, directionMarker(row.Better)}
		var base *numStatsValue
		if len(row.Values) > 0 {
			base = row.Values[0]
		}
		var deltas []string
		for i := range labels {
			if row.Notes != nil {
				cells = append(cells, row.Notes[i])
				if i > 0 {
					deltas = append(deltas, "—")
				}
				continue
			}
			v := row.Values[i]
			cells = append(cells, formatValue(v))
			if i > 0 {
				deltas = append(deltas, formatDelta(base, v))
			}
		}
		cells = append(cells, deltas...)
		out = append(out, "| "+strings.Join(cells, " | ")+" |")
	}
	return out
}

func directionMarker(better string) string {
	if better == "higher" {
		return "↑ better"
	}
	return "↓ better"
}

// formatValue is "mean (min–max, n runs)", or n/a.
func formatValue(v *numStatsValue) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.2f (%.2f–%.2f, %d runs)", v.Mean, v.Min, v.Max, v.N)
}

// formatDelta is the arm mean minus the base mean, or n/a when either is missing.
func formatDelta(base, v *numStatsValue) string {
	if base == nil || v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%+.2f", v.Mean-base.Mean)
}
