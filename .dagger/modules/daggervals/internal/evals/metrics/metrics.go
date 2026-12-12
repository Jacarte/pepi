// Package metrics measures how much code an agent added to a Go task: lines, comments,
// noise comments and the complexity of the functions it changed. It is pure: it reads the
// diff and the changed files' contents, and runs no tool.
package metrics

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"

	"dagger/daggervals/internal/evals/mutation"
)

// Metrics are the verbosity numbers of one run, split into production and test code.
// They are informational: they never change the validity or the score of a run.
type Metrics struct {
	Production CodeMetrics `json:"production"`
	Test       CodeMetrics `json:"test"`
	// Mutation is set for Go tasks only (see package mutation); nil when not run.
	Mutation *mutation.Result `json:"mutation,omitempty"`
}

// CodeMetrics are the numbers of the added Go lines of one group of files.
type CodeMetrics struct {
	FilesChanged int `json:"filesChanged"`
	// LinesAdded counts the non-blank added lines.
	LinesAdded   int `json:"linesAdded"`
	CommentLines int `json:"commentLines"`
	// CommentRatio is CommentLines / LinesAdded; nil when no line was added.
	CommentRatio *float64 `json:"commentRatio,omitempty"`
	// NoiseComments counts comment groups that are noise (see isNoise).
	NoiseComments int `json:"noiseComments"`
	// Complexity covers the functions the run changed; nil when it changed none.
	Complexity *Complexity `json:"complexity,omitempty"`
	// UnparsedFiles counts changed files that do not parse: their functions are not measured.
	UnparsedFiles int `json:"unparsedFiles,omitempty"`
}

// Complexity summarizes the cyclomatic complexity of the changed functions.
type Complexity struct {
	Functions int     `json:"functions"`
	Mean      float64 `json:"mean"`
	Max       int     `json:"max"`
	// Over10 counts the functions with complexity above 10 (gocyclo's default threshold).
	Over10 int `json:"over10"`
}

// complexityThreshold is the complexity above which a function counts in Over10.
const complexityThreshold = 10

// Compute measures a run from its diff against the seed. sources maps each changed Go file
// (not deleted) to its content after the run. A changed file missing from sources is an
// error, so the caller can report the metrics as unavailable instead of wrong.
// Non-Go files are not measured.
func Compute(diff string, sources map[string]string) (Metrics, error) {
	var out Metrics
	prod := newGroup()
	test := newGroup()
	for _, file := range ParseDiff(diff) {
		if !strings.HasSuffix(file.Path, ".go") {
			continue
		}
		src, ok := sources[file.Path]
		if !ok {
			return Metrics{}, fmt.Errorf("no content for changed file %s", file.Path)
		}
		group := prod
		if strings.HasSuffix(file.Path, "_test.go") {
			group = test
		}
		group.analyze(file, src)
	}
	out.Production = prod.finish()
	out.Test = test.finish()
	return out, nil
}

// group accumulates the files of one group (production or test) before the summary.
type group struct {
	metrics  CodeMetrics
	funcs    []int
	funcSum  int
	funcOver int
	funcMax  int
	anyFunc  bool
}

func newGroup() *group { return &group{} }

func (g *group) analyze(file FileDiff, src string) {
	g.metrics.FilesChanged++
	for _, line := range file.Added {
		if strings.TrimSpace(line) != "" {
			g.metrics.LinesAdded++
		}
	}
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file.Path, src, parser.ParseComments)
	if err != nil {
		g.metrics.UnparsedFiles++
		parsed = nil
	}
	comments := analyzeComments(fset, file.Path, src, parsed, file.Added)
	g.metrics.CommentLines += comments.CommentLines
	g.metrics.NoiseComments += comments.Noise
	if parsed != nil {
		g.addFunctions(fset, parsed, file.Added)
	}
}

// addFunctions counts the functions of parsed that have an added line.
func (g *group) addFunctions(fset *token.FileSet, parsed *ast.File, added map[int]string) {
	for _, fn := range functionComplexities(fset, parsed) {
		if !hasAddedLine(added, fn.StartLine, fn.EndLine) {
			continue
		}
		g.anyFunc = true
		g.funcs = append(g.funcs, fn.Complexity)
		g.funcSum += fn.Complexity
		if fn.Complexity > g.funcMax {
			g.funcMax = fn.Complexity
		}
		if fn.Complexity > complexityThreshold {
			g.funcOver++
		}
	}
}

func (g *group) finish() CodeMetrics {
	m := g.metrics
	if m.LinesAdded > 0 {
		ratio := float64(m.CommentLines) / float64(m.LinesAdded)
		m.CommentRatio = &ratio
	}
	if g.anyFunc {
		mean := float64(g.funcSum) / float64(len(g.funcs))
		m.Complexity = &Complexity{Functions: len(g.funcs), Mean: mean, Max: g.funcMax, Over10: g.funcOver}
	}
	return m
}
