package mutation

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestClassifyScoresCapturedGremlinsOutput(t *testing.T) {
	// gremlins_normal.json: 4 killed, 3 lived, 2 not viable, 3 not covered.
	res := Classify(fixture(t, "gremlins_normal.json"), 0, "", false, []string{"a.go"})
	if res.State != Scored || res.Score == nil {
		t.Fatalf("want scored, got %+v", res)
	}
	if want := 4.0 / 7.0; *res.Score != want {
		t.Errorf("score: want %v, got %v", want, *res.Score)
	}
	if res.Killed != 4 || res.Survived != 3 || res.NotRun != 3 || res.Mutants != 9 {
		t.Errorf("counts: %+v", res)
	}
}

func TestClassifyNoTestsHasNoScore(t *testing.T) {
	res := Classify(fixture(t, "gremlins_no_tests.json"), 0, "", false, nil)
	if res.State != NoTests || res.Score != nil {
		t.Fatalf("want no-tests without score, got %+v", res)
	}
}

func TestClassifyTimeoutHasNoCountsAndNoScore(t *testing.T) {
	res := Classify(nil, 124, "", true, []string{"a.go"})
	if res.State != Timeout || res.Score != nil || res.Mutants != 0 {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Reason, "cap") {
		t.Errorf("reason should name the cap: %q", res.Reason)
	}
}

func TestClassifyTestsFailOnCleanTree(t *testing.T) {
	stderr := "Something\nfailed to gather coverage: go test failed: exit status 1\n"
	res := Classify(nil, 1, stderr, false, nil)
	if res.State != TestsFailOnClean || res.Score != nil {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Reason, "failed to gather coverage") {
		t.Errorf("reason: %q", res.Reason)
	}
}

func TestClassifyErrorWithReason(t *testing.T) {
	res := Classify(nil, 2, "boom\nlast words\n", false, nil)
	if res.State != Error || res.Score != nil || !strings.Contains(res.Reason, "last words") {
		t.Fatalf("got %+v", res)
	}
}

func TestClassifyUnreadableReport(t *testing.T) {
	res := Classify([]byte("{not json"), 0, "", false, nil)
	if res.State != Error || !strings.Contains(res.Reason, "unreadable") {
		t.Fatalf("got %+v", res)
	}
}

func TestClassifyCountsErroredAsNotRun(t *testing.T) {
	report := []byte(`{"mutants_total":2,"mutants_killed":1,"mutants_lived":1,"files":[{"mutations":[{"status":"ERRORED"}]}]}`)
	res := Classify(report, 0, "", false, nil)
	if res.State != Scored || res.NotRun != 1 || *res.Score != 0.5 {
		t.Fatalf("got %+v", res)
	}
}

func TestExcludeFlagsKeepOnlyChangedProductionFiles(t *testing.T) {
	goFiles := []string{"a.go", "b.go", "a_test.go", "sub/c.go"}
	got := ExcludeFlags(goFiles, []string{"a.go"})
	want := []string{`^b\.go$`, `^a_test\.go$`, `^sub/c\.go$`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestClassifyErrorReasonQuotesStderrTail(t *testing.T) {
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	res := Classify(nil, 1, strings.Join(lines, "\n"), false, nil)
	if res.State != Error {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Reason, "line 30") || !strings.Contains(res.Reason, "line 19") {
		t.Errorf("reason should quote the last lines: %q", res.Reason)
	}
	if strings.Contains(res.Reason, "line 1\n") {
		t.Errorf("reason should not carry the whole log: %q", res.Reason)
	}
}

func TestClassifyInstallFailureIsErrorWithStderr(t *testing.T) {
	stderr := "gremlins install failed: go: github.com/go-gremlins/gremlins@v0.8.0 requires go >= 1.27.0"
	res := Classify(nil, 1, stderr, false, []string{"retry/retry.go"})
	if res.State != Error || !strings.Contains(res.Reason, "requires go >= 1.27.0") {
		t.Fatalf("got %+v", res)
	}
	if len(res.ChangedFiles) != 1 {
		t.Errorf("changed files must be kept: %+v", res)
	}
}

func TestStderrTailBoundsLength(t *testing.T) {
	long := strings.Repeat("x", 5000)
	tail := stderrTail(long)
	if len(tail) > stderrTailBytes+3 {
		t.Errorf("tail too long: %d", len(tail))
	}
}

func TestRunWithoutProdChangesSkipsContainer(t *testing.T) {
	// A nil workspace proves no container work happens: Run must return before touching it.
	res, err := Run(context.Background(), nil, "/testbed", []string{"a.go"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != NoProdChanges || res.Score != nil || res.Reason == "" {
		t.Fatalf("got %+v", res)
	}
}

func TestNoProdChangesIsNotAnErrorOrScore(t *testing.T) {
	res := NoProdChangesResult()
	if res.State != NoProdChanges || res.State == Error || res.Score != nil {
		t.Fatalf("got %+v", res)
	}
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"state":"no-prod-changes"`) {
		t.Errorf("json: %s", data)
	}
}

// Caches written before the state existed still parse: unknown state strings stay strings.
func TestOldCachedStateStillParses(t *testing.T) {
	var res Result
	if err := json.Unmarshal([]byte(`{"state":"error","reason":"gremlins exit 0"}`), &res); err != nil {
		t.Fatal(err)
	}
	if res.State != Error {
		t.Fatalf("got %+v", res)
	}
}
