package metrics

import (
	"go/parser"
	"go/token"
	"math"
	"strconv"
	"strings"
	"testing"
)

const sampleDiff = `diff --git a/pkg/a.go b/pkg/a.go
index 1111111..2222222 100644
--- a/pkg/a.go
+++ b/pkg/a.go
@@ -1,3 +1,6 @@
 package pkg
 
+// Add returns the sum of a and b.
+func Add(a, b int) int {
+	return a + b
+}
 func old() {}
diff --git a/pkg/a_test.go b/pkg/a_test.go
new file mode 100644
--- /dev/null
+++ b/pkg/a_test.go
@@ -0,0 +1,3 @@
+package pkg
+
+func TestAdd(t *testing.T) {}
diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md
@@ -1 +1,2 @@
 # pkg
+more
diff --git a/old.go b/old.go
deleted file mode 100644
--- a/old.go
+++ /dev/null
@@ -1 +0,0 @@
-package old
`

func TestParseDiffReadsAddedLinesWithNewLineNumbers(t *testing.T) {
	files := ParseDiff(sampleDiff)
	if len(files) != 3 {
		t.Fatalf("want 3 files (deleted files skipped), got %d: %+v", len(files), files)
	}
	a := files[0]
	if a.Path != "pkg/a.go" {
		t.Fatalf("path: got %q", a.Path)
	}
	if got := a.Added[3]; got != "// Add returns the sum of a and b." {
		t.Errorf("line 3: got %q", got)
	}
	if got := a.Added[5]; got != "\treturn a + b" {
		t.Errorf("line 5: got %q", got)
	}
	if _, ok := a.Added[1]; ok {
		t.Errorf("context line 1 must not be added")
	}
}

func TestParseDiffTreatsHunkContentAsData(t *testing.T) {
	diff := "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@\n--- not a header\n+++ also content\n"
	files := ParseDiff(diff)
	if len(files) != 1 || files[0].Path != "x.go" {
		t.Fatalf("got %+v", files)
	}
	if got := files[0].Added[1]; got != "++ also content" {
		t.Errorf("line 1: got %q", got)
	}
}

func TestNoiseHeuristic(t *testing.T) {
	cases := []struct {
		name, comment, code string
		want                bool
	}{
		{"restates the next line", "increment the counter", "counter++ // increment the counter", true},
		{"overlap with code", "user name", "user.SetName(name)", true},
		{"why marker keeps it", "increment the counter because retries re-enter", "counter++", false},
		{"commented-out statements", "fmt.Println(x)", "", true},
		{"commented-out code, multi-line", "if err != nil {\n\treturn err\n}", "", true},
		{"plain words do not parse as code", "retry the request", "req.Do()", false},
		{"no shared words", "handles the legacy path", "total := sum(values)", false},
		{"empty", "", "x", false},
	}
	for _, c := range cases {
		if got := isNoise(c.comment, c.code); got != c.want {
			t.Errorf("%s: isNoise(%q, %q) = %v, want %v", c.name, c.comment, c.code, got, c.want)
		}
	}
}

func TestGoDocIsNeverNoise(t *testing.T) {
	src := "package p\n\n// Counter counts the counter.\ntype Counter struct{}\n"
	added := map[int]string{3: "// Counter counts the counter.", 4: "type Counter struct{}"}
	got := analyzeFromSource(t, "p.go", src, added)
	if got.Noise != 0 {
		t.Errorf("exported GoDoc counted as noise: %+v", got)
	}
	if got.CommentLines != 1 {
		t.Errorf("comment lines: want 1, got %d", got.CommentLines)
	}
}

func TestUnexportedRestatingCommentIsNoise(t *testing.T) {
	src := "package p\n\nfunc f() {\n\t// increment the counter\n\tcounter.Increment()\n}\n"
	added := map[int]string{4: "\t// increment the counter", 5: "\tcounter.Increment()"}
	got := analyzeFromSource(t, "p.go", src, added)
	if got.Noise != 1 || got.CommentLines != 1 {
		t.Errorf("want noise 1 and comment lines 1, got %+v", got)
	}
}

func TestCommentedOutCodeIsNoise(t *testing.T) {
	src := "package p\n\nfunc f() {\n\t// fmt.Println(\"debug\")\n\tx := 1\n\t_ = x\n}\n"
	added := map[int]string{4: "\t// fmt.Println(\"debug\")", 5: "\tx := 1"}
	got := analyzeFromSource(t, "p.go", src, added)
	if got.Noise != 1 {
		t.Errorf("commented-out code: want noise 1, got %+v", got)
	}
}

func TestComplexityMatchesGocyclo(t *testing.T) {
	src := `package p

func f(a, b int, c []int) int {
	if a > 0 && b > 0 {
		return 1
	}
	for range c {
	}
	switch a {
	case 1:
	case 2:
	default:
	}
	select {
	case <-make(chan int):
	default:
	}
	return func() int {
		if b > 1 || a > 1 {
			return 2
		}
		return 0
	}()
}
`
	src2, _ := Compute(diffAddingLines("p.go", src), map[string]string{"p.go": src})
	// 1 + if + && + for + case(1) + case(2) + comm-case + if + || = 9
	if src2.Production.Complexity == nil || src2.Production.Complexity.Max != 9 {
		t.Fatalf("want complexity 9, got %+v", src2.Production.Complexity)
	}
}

func TestComputeSplitsProductionAndTestAndRatios(t *testing.T) {
	prod := "package pkg\n\n// Add returns the sum.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	test := "package pkg\n\nfunc TestAdd(t *testing.T) {\n\t// Add(1, 2)\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal()\n\t}\n}\n"
	diff := diffAddingLines("pkg/a.go", prod) + diffAddingLines("pkg/a_test.go", test)
	m, err := Compute(diff, map[string]string{"pkg/a.go": prod, "pkg/a_test.go": test})
	if err != nil {
		t.Fatal(err)
	}
	if m.Production.FilesChanged != 1 || m.Test.FilesChanged != 1 {
		t.Errorf("files: prod %d test %d", m.Production.FilesChanged, m.Test.FilesChanged)
	}
	if m.Production.CommentLines != 1 || m.Production.CommentRatio == nil {
		t.Fatalf("production comments: %+v", m.Production)
	}
	if want := 1.0 / 5.0; math.Abs(*m.Production.CommentRatio-want) > 1e-9 {
		t.Errorf("comment ratio: want %v, got %v", want, *m.Production.CommentRatio)
	}
	if m.Test.NoiseComments != 1 {
		t.Errorf("test noise: want 1, got %d", m.Test.NoiseComments)
	}
	if m.Production.Complexity == nil || m.Production.Complexity.Functions != 1 || m.Production.Complexity.Mean != 1 {
		t.Errorf("production complexity: %+v", m.Production.Complexity)
	}
}

func TestComputeFailsWhenChangedFileHasNoContent(t *testing.T) {
	diff := diffAddingLines("pkg/a.go", "package pkg\n")
	if _, err := Compute(diff, map[string]string{}); err == nil {
		t.Fatal("want an error for a changed file without content")
	}
}

func TestComputeCountsUnparsedFileWithoutFailing(t *testing.T) {
	broken := "package pkg\n\nfunc f( {\n"
	m, err := Compute(diffAddingLines("pkg/a.go", broken), map[string]string{"pkg/a.go": broken})
	if err != nil {
		t.Fatal(err)
	}
	if m.Production.UnparsedFiles != 1 || m.Production.Complexity != nil {
		t.Errorf("unparsed file: %+v", m.Production)
	}
}

func TestNoGoFilesGivesNoRatioAndNoComplexity(t *testing.T) {
	m, err := Compute(sampleDiff, map[string]string{
		"pkg/a.go":      "package pkg\n\n// Add returns the sum of a and b.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n",
		"pkg/a_test.go": "package pkg\n\nfunc TestAdd(t *testing.T) {}\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.Production.CommentRatio == nil {
		t.Errorf("production ratio should be set when lines were added")
	}
	empty, _ := Compute("", map[string]string{})
	if empty.Production.CommentRatio != nil || empty.Production.Complexity != nil {
		t.Errorf("empty diff must be n/a, got %+v", empty)
	}
}

// diffAddingLines is a diff that adds every line of src to a new file path.
func diffAddingLines(path string, src string) string {
	lines := strings.Split(strings.TrimSuffix(src, "\n"), "\n")
	var b strings.Builder
	b.WriteString("diff --git a/" + path + " b/" + path + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + path + "\n")
	b.WriteString("@@ -0,0 +1," + strconv.Itoa(len(lines)) + " @@\n")
	for _, l := range lines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

func analyzeFromSource(t *testing.T, path, src string, added map[int]string) fileComments {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	return analyzeComments(fset, path, src, file, added)
}

func TestGoDocOfExportedFieldsAndMethodsIsNeverNoise(t *testing.T) {
	src := "package p\n\ntype Box struct {\n\t// Count is how many items the box holds.\n\tCount int\n}\n\ntype Store interface {\n\t// Put stores the value under the key.\n\tPut(key string)\n}\n"
	added := map[int]string{
		4: "\t// Count is how many items the box holds.",
		8: "\t// Put stores the value under the key.",
	}
	got := analyzeFromSource(t, "p.go", src, added)
	if got.Noise != 0 {
		t.Errorf("exported field or method GoDoc counted as noise: %+v", got)
	}
}

func TestTrailingCommentIsNotMergedWithNextCommentLine(t *testing.T) {
	// Line 4 is code with a trailing comment; line 5 is an unrelated comment-only line.
	src := "package p\n\nfunc f() {\n\tx := 1 // set x to one\n\t// note: keep this so the reader sees the next line\n\t_ = x\n}\n"
	spans, codeLines := scanTokens(token.NewFileSet(), "p.go", src)
	groups := groupSpans(spans, codeLines)
	if len(groups) != 2 {
		t.Fatalf("trailing comment must stand alone: want 2 groups, got %d: %+v", len(groups), groups)
	}
	if groups[0].first != 4 || groups[0].last != 4 || groups[1].first != 5 {
		t.Errorf("groups: %+v", groups)
	}
}

func TestConsecutiveCommentOnlyLinesStayOneGroup(t *testing.T) {
	src := "package p\n\nfunc f() {\n\t// first line\n\t// second line\n\t_ = 1\n}\n"
	spans, codeLines := scanTokens(token.NewFileSet(), "p.go", src)
	groups := groupSpans(spans, codeLines)
	if len(groups) != 1 || groups[0].first != 4 || groups[0].last != 5 {
		t.Errorf("consecutive comment lines: got %+v", groups)
	}
}
