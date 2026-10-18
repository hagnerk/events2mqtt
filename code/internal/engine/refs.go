package engine

import (
	"sort"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/conf"
	"github.com/expr-lang/expr/parser"
)

// References returns, sorted and without duplicates, the identifiers an
// expression source reads, leaving out the callee of a function call. It only
// parses: it knows nothing of a schema, so rules can build the dependency
// graph of the derived states before any of them is compiled. A source that
// does not parse yields no reference; CompileExpr reports the syntax error.
func References(src string) []string {
	// Same parser setup as CompileExpr: with the expr builtins enabled, a
	// variadic any(a, b, c) would not parse.
	cfg := conf.CreateNew()
	for _, opt := range (Schema{}).options() {
		opt(cfg)
	}
	tree, err := parser.ParseWithConfig(src, cfg)
	if err != nil {
		return nil
	}
	c := &refCollector{callees: map[*ast.IdentifierNode]bool{}}
	ast.Walk(&tree.Node, c)
	seen := map[string]bool{}
	var out []string
	for _, id := range c.ids {
		if c.callees[id] || seen[id.Value] {
			continue
		}
		seen[id.Value] = true
		out = append(out, id.Value)
	}
	sort.Strings(out)
	return out
}

type refCollector struct {
	ids     []*ast.IdentifierNode
	callees map[*ast.IdentifierNode]bool
}

// Visit implements ast.Visitor.
func (c *refCollector) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.IdentifierNode:
		c.ids = append(c.ids, n)
	case *ast.CallNode:
		if id, ok := n.Callee.(*ast.IdentifierNode); ok {
			c.callees[id] = true
		}
	}
}
