package mutation

import (
	"os"
	"reflect"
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
