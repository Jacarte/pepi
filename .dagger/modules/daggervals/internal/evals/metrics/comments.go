package metrics

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"strings"
	"unicode"
)

// noiseOverlapThreshold is the share of a comment's words that must also appear in the code
// line it describes (the trailing line, or the next code line) for the comment to be noise.
const noiseOverlapThreshold = 0.6

// minNoiseWordLen drops short words ("a", "if", "to") from the overlap, so they do not count
// as shared vocabulary.
const minNoiseWordLen = 3

// whyMarkers are words that say why, not what. A comment with one is never noise.
var whyMarkers = map[string]bool{
	"because": true, "since": true, "so": true, "otherwise": true, "note": true, "why": true,
	"workaround": true, "hack": true, "reason": true, "avoid": true, "ensures": true, "must": true,
}

// commentSpan is one comment token: its first and last line and its raw text.
type commentSpan struct {
	first, last int
	text        string
}

// fileComments are the comment numbers of one file's added lines.
type fileComments struct {
	// CommentLines counts added lines that hold only comment text.
	CommentLines int
	// Noise counts comment groups with added lines that are noise (see isNoise).
	Noise int
}

// analyzeComments counts the comments of a Go file among its added lines. added maps line
// numbers to text. file is the parsed file, nil when it did not parse: then no GoDoc is
// recognized and every comment is judged by the other rules.
func analyzeComments(fset *token.FileSet, path, src string, file *ast.File, added map[int]string) fileComments {
	lines := strings.Split(src, "\n")
	spans, codeLines := scanTokens(fset, path, src)
	inComment := map[int]bool{}
	for _, s := range spans {
		for l := s.first; l <= s.last; l++ {
			inComment[l] = true
		}
	}
	var out fileComments
	for l := range added {
		if inComment[l] && !codeLines[l] {
			out.CommentLines++
		}
	}
	exempt := exportedDocLines(fset, file)
	for _, g := range groupSpans(spans, codeLines) {
		if !hasAddedLine(added, g.first, g.last) || exempt[g.first] {
			continue
		}
		codeLine := ""
		if codeLines[g.first] {
			codeLine = lines[g.first-1]
		} else {
			for l := g.last + 1; l <= len(lines); l++ {
				if codeLines[l] {
					codeLine = lines[l-1]
					break
				}
			}
		}
		if isNoise(g.text, codeLine) {
			out.Noise++
		}
	}
	return out
}

// scanTokens returns the comments of src and the lines that hold code tokens. Auto-inserted
// semicolons are not code.
func scanTokens(fset *token.FileSet, path, src string) ([]commentSpan, map[int]bool) {
	var spans []commentSpan
	codeLines := map[int]bool{}
	f := fset.AddFile(path, -1, len(src))
	var s scanner.Scanner
	s.Init(f, []byte(src), nil, scanner.ScanComments)
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return spans, codeLines
		}
		line := f.Line(pos)
		if tok == token.COMMENT {
			spans = append(spans, commentSpan{first: line, last: line + strings.Count(lit, "\n"), text: lit})
			continue
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		for l := line; l <= line+strings.Count(lit, "\n"); l++ {
			codeLines[l] = true
		}
	}
}

// commentGroup is consecutive comment-only lines, as one comment.
type commentGroup struct {
	first, last int
	text        string
}

// groupSpans merges comments on consecutive lines. A trailing comment (on a code line) stands
// alone, since it describes that line: it is neither merged with the comment group before it
// nor with the one after it.
func groupSpans(spans []commentSpan, codeLines map[int]bool) []commentGroup {
	var groups []commentGroup
	prevTrailing := false
	for _, s := range spans {
		n := len(groups)
		trailing := codeLines[s.first]
		if n > 0 && !trailing && !prevTrailing && groups[n-1].last+1 == s.first {
			groups[n-1].last = s.last
			groups[n-1].text += "\n" + s.text
			continue
		}
		groups = append(groups, commentGroup{first: s.first, last: s.last, text: s.text})
		prevTrailing = trailing
	}
	return groups
}

func hasAddedLine(added map[int]string, first, last int) bool {
	for l := first; l <= last; l++ {
		if _, ok := added[l]; ok {
			return true
		}
	}
	return false
}

// exportedDocLines returns the first line of every doc comment of an exported declaration.
// GoDoc is never noise.
func exportedDocLines(fset *token.FileSet, file *ast.File) map[int]bool {
	lines := map[int]bool{}
	if file == nil {
		return lines
	}
	add := func(doc *ast.CommentGroup, exported bool) {
		if doc != nil && exported {
			lines[fset.Position(doc.Pos()).Line] = true
		}
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			add(d.Doc, d.Name.IsExported())
		case *ast.GenDecl:
			add(d.Doc, true)
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *ast.TypeSpec:
					add(sp.Doc, sp.Name.IsExported())
					addMembers(sp.Type, add)
				case *ast.ValueSpec:
					add(sp.Doc, anyExported(sp.Names))
				}
			}
		}
	}
	return lines
}

// addMembers exempts the docs of exported struct fields and interface methods.
func addMembers(typ ast.Expr, add func(*ast.CommentGroup, bool)) {
	switch t := typ.(type) {
	case *ast.StructType:
		for _, field := range t.Fields.List {
			add(field.Doc, anyExported(field.Names))
		}
	case *ast.InterfaceType:
		for _, method := range t.Methods.List {
			add(method.Doc, anyExported(method.Names))
		}
	}
}

func anyExported(names []*ast.Ident) bool {
	for _, n := range names {
		if n.IsExported() {
			return true
		}
	}
	return false
}

// isNoise is the deterministic noise heuristic, in this order:
//  1. commented-out Go code is noise;
//  2. a comment with a why-marker is not noise;
//  3. otherwise it is noise when at least noiseOverlapThreshold of its words appear in codeLine.
func isNoise(commentText, codeLine string) bool {
	if isCommentedOutCode(commentText) {
		return true
	}
	words := wordsOf(commentText)
	for _, w := range words {
		if whyMarkers[w] {
			return false
		}
	}
	var kept []string
	for _, w := range words {
		if len(w) >= minNoiseWordLen {
			kept = append(kept, w)
		}
	}
	if len(kept) == 0 {
		return false
	}
	codeWords := map[string]bool{}
	for _, w := range wordsOf(codeLine) {
		codeWords[w] = true
	}
	shared := 0
	for _, w := range kept {
		if codeWords[w] {
			shared++
		}
	}
	return float64(shared)/float64(len(kept)) >= noiseOverlapThreshold
}

// isCommentedOutCode reports whether the comment text parses as Go statements or declarations
// and contains code punctuation. The punctuation rule keeps plain words, which parse as an
// expression, from counting as code.
func isCommentedOutCode(commentText string) bool {
	body := strings.TrimSpace(stripCommentMarkers(commentText))
	if body == "" || !strings.ContainsAny(body, "(){}=:;.[]") {
		return false
	}
	asDecls := "package p\n" + body
	asStatements := "package p\nfunc _() {\n" + body + "\n}"
	for _, src := range []string{asDecls, asStatements} {
		if _, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution); err == nil {
			return true
		}
	}
	return false
}

// stripCommentMarkers removes the // and /* */ markers of each comment in text.
func stripCommentMarkers(text string) string {
	var out []string
	for _, part := range strings.Split(text, "\n") {
		part = strings.TrimSpace(part)
		part = strings.TrimPrefix(part, "//")
		part = strings.TrimPrefix(part, "/*")
		part = strings.TrimSuffix(part, "*/")
		out = append(out, part)
	}
	return strings.Join(out, "\n")
}

// wordsOf splits s into lower-case words of letters and digits.
func wordsOf(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}
