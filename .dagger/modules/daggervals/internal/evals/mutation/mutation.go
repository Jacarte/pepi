// Package mutation scores how well the agent's own tests kill mutants of the production Go
// files it changed. It wraps gremlins (pinned, see GremlinsVersion): this file is the pure
// part (the output, the state and the score); the container run is in gremlins.go.
package mutation

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// GremlinsVersion is the pinned gremlins module version.
const GremlinsVersion = "v0.8.0"

// RunCap is the wall-clock cap of one gremlins run. gremlins v0.8.0 writes its output only
// after a complete run, so a run that hits the cap yields no counts (state timeout).
const RunCap = 5 * time.Minute

// State is the outcome of one mutation run.
type State string

const (
	// Scored means the score was computed from at least one mutant that was killed or lived.
	Scored State = "scored"
	// NoTests means no mutant was covered by a test, so there is nothing to score.
	NoTests State = "no-tests"
	// TestsFailOnClean means the agent's tests did not pass before any mutation.
	TestsFailOnClean State = "tests-fail-on-clean"
	// NoProdChanges means the agent changed no production Go file, so gremlins has nothing to
	// mutate. No container runs.
	NoProdChanges State = "no-prod-changes"
	// Timeout means the run hit RunCap; no counts are available.
	Timeout State = "timeout"
	// Error means the run failed for another reason; Reason says which.
	Error State = "error"
)

// Result is the mutation outcome of one run. Score is nil unless State is Scored.
type Result struct {
	State  State  `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Score is killed / (killed + survived), timed-out mutants counting as killed.
	Score *float64 `json:"score,omitempty"`
	// Counts over the mutants gremlins reported. Zero when State has no counts.
	Mutants  int `json:"mutants,omitempty"`
	Killed   int `json:"killed,omitempty"`
	Survived int `json:"survived,omitempty"`
	NotRun   int `json:"notRun,omitempty"`
	// ChangedFiles are the production files the run mutated.
	ChangedFiles []string `json:"changedFiles,omitempty"`
}

// output is the subset of gremlins' `-o` JSON that is read (see gremlins
// internal/report/internal). Statuses are gremlins' own strings.
type output struct {
	MutantsTotal      int `json:"mutants_total"`
	MutantsKilled     int `json:"mutants_killed"`
	MutantsLived      int `json:"mutants_lived"`
	MutantsNotViable  int `json:"mutants_not_viable"`
	MutantsNotCovered int `json:"mutants_not_covered"`
	Files             []struct {
		Mutations []struct {
			Status string `json:"status"`
		} `json:"mutations"`
	} `json:"files"`
}

// NoProdChangesResult is the result when changedFiles, the production Go files the run
// changed, is empty: nothing is mutated and no score exists.
func NoProdChangesResult() Result {
	return Result{State: NoProdChanges, Reason: "agent changed no production files"}
}

// Classify turns one gremlins run into a Result. report is the -o JSON, or empty when gremlins
// wrote none; exitCode is its exit status; stderr is its tail; capped says the run hit RunCap.
// changedFiles lists the mutated production files, for the result.
func Classify(report []byte, exitCode int, stderr string, capped bool, changedFiles []string) Result {
	res := Result{ChangedFiles: changedFiles}
	switch {
	case capped:
		res.State, res.Reason = Timeout, fmt.Sprintf("gremlins hit the %s cap; it writes no counts on an interrupted run", RunCap)
		return res
	case len(report) == 0 && strings.Contains(stderr, "failed to gather coverage"):
		res.State, res.Reason = TestsFailOnClean, stderrTail(stderr)
		return res
	case len(report) == 0:
		res.State, res.Reason = Error, fmt.Sprintf("gremlins exit %d, no report; stderr tail:\n%s", exitCode, stderrTail(stderr))
		return res
	}
	var out output
	if err := json.Unmarshal(report, &out); err != nil {
		res.State, res.Reason = Error, "unreadable gremlins report: "+err.Error()
		return res
	}
	var errored int
	for _, f := range out.Files {
		for _, m := range f.Mutations {
			if m.Status == "ERRORED" {
				errored++
			}
		}
	}
	res.Mutants = out.MutantsTotal
	res.Killed = out.MutantsKilled
	res.Survived = out.MutantsLived
	res.NotRun = out.MutantsNotCovered + errored
	killed := out.MutantsKilled
	if killed+out.MutantsLived == 0 {
		if out.MutantsNotCovered > 0 {
			res.State, res.Reason = NoTests, "no mutant is covered by a test"
		} else {
			res.State, res.Reason = NoTests, "no mutable code in the changed files"
		}
		return res
	}
	score := float64(killed) / float64(killed+out.MutantsLived)
	res.State, res.Score = Scored, &score
	return res
}

// stderrTailLines and stderrTailBytes bound the stderr quoted in a reason.
const (
	stderrTailLines = 12
	stderrTailBytes = 1500
)

// stderrTail is the last stderrTailLines lines of s, cut to stderrTailBytes from the end, so a
// reason says why a run failed without carrying the whole log.
func stderrTail(s string) string {
	s = strings.TrimSpace(s)
	lines := strings.Split(s, "\n")
	if len(lines) > stderrTailLines {
		lines = lines[len(lines)-stderrTailLines:]
	}
	tail := strings.Join(lines, "\n")
	if len(tail) > stderrTailBytes {
		tail = "..." + tail[len(tail)-stderrTailBytes:]
	}
	return tail
}

// ExcludeFlags builds gremlins --exclude-files values that keep only the changed production
// files: every other .go file of the module, and every test file, is excluded. Each value is
// an anchored regexp on the module-relative path. gremlins has no include flag.
func ExcludeFlags(goFiles, changedFiles []string) []string {
	keep := map[string]bool{}
	for _, f := range changedFiles {
		keep[f] = true
	}
	var out []string
	for _, f := range goFiles {
		if keep[f] && !strings.HasSuffix(f, "_test.go") {
			continue
		}
		out = append(out, "^"+regexp.QuoteMeta(f)+"$")
	}
	return out
}
