package metrics

import (
	"go/ast"
	"go/token"
)

// funcComplexity is the cyclomatic complexity of one function declaration, counted the way
// gocyclo does: 1, plus one per if, for, range, non-default case, non-default select case,
// && and ||. Nested function literals count toward the enclosing declaration.
type funcComplexity struct {
	Name       string
	Complexity int
	// StartLine and EndLine delimit the declaration in its file.
	StartLine, EndLine int
}

type complexityCounter struct{ n int }

func (c *complexityCounter) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
		c.n++
	case *ast.CaseClause:
		if n.List != nil {
			c.n++
		}
	case *ast.CommClause:
		if n.Comm != nil {
			c.n++
		}
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			c.n++
		}
	}
	return c
}

// functionComplexities returns the complexity of every function declaration of file.
func functionComplexities(fset *token.FileSet, file *ast.File) []funcComplexity {
	var out []funcComplexity
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		counter := &complexityCounter{n: 1}
		if fn.Body != nil {
			ast.Walk(counter, fn.Body)
		}
		out = append(out, funcComplexity{
			Name:       fn.Name.Name,
			Complexity: counter.n,
			StartLine:  fset.Position(fn.Pos()).Line,
			EndLine:    fset.Position(fn.End()).Line,
		})
	}
	return out
}
