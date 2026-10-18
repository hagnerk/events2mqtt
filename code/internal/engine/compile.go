package engine

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/vm"
)

// ExprError is one problem found in an expression. Line and Column are
// 1-based positions inside the expression source.
type ExprError struct {
	Message string
	Line    int
	Column  int
}

func (e ExprError) Error() string {
	return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Message)
}

// CompileErrors lists every problem found in one expression, in source
// order.
type CompileErrors []ExprError

func (e CompileErrors) Error() string {
	parts := make([]string, len(e))
	for i, err := range e {
		parts[i] = err.Error()
	}
	return strings.Join(parts, "; ")
}

// Expr is a compiled expression. It is immutable and safe for concurrent
// use.
type Expr struct {
	// Source is the expression text.
	Source string
	// Kind is the type of the result.
	Kind Kind
	// Refs lists, sorted, the names of the schema the expression reads,
	// including the first argument of since().
	Refs []string
	// Since lists the since(name, value) pairs the expression uses.
	Since []SinceKey
	// UsesSun is true when the expression calls sun_below_horizon, which
	// needs coordinates.
	UsesSun bool
	// ClockBounds lists the "HH:MM" bounds of every time_between call, in
	// source order; rules checks them against the daylight saving time
	// transitions of the zone.
	ClockBounds []string

	prog *vm.Program
}

var (
	boolType     = reflect.TypeOf(false)
	stringType   = reflect.TypeOf("")
	durationType = reflect.TypeOf(time.Duration(0))
)

// CompileExpr compiles src against schema. It type-checks the expression,
// installs the function table, the nil patch (AD-7) and the Elapsed operator
// overloads (AD-5), then applies the post-compile AST checks. All problems
// found are returned together as CompileErrors.
func CompileExpr(src string, schema Schema) (*Expr, error) {
	a := &analyzer{src: src, schema: schema, refs: map[string]bool{}, since: map[SinceKey]bool{}}
	opts := schema.options()
	opts = append(opts, expr.Patch(a))
	opts = append(opts, overloadOptions()...)
	prog, err := expr.Compile(src, opts...)
	a.finish()
	if len(a.errs) > 0 {
		return nil, a.sortedErrors()
	}
	if err != nil {
		return nil, convertError(err)
	}
	kind := kindOfType(prog.Node().Type())
	if kind == KindUnknown {
		return nil, CompileErrors{{Message: "the expression has no bool, number, string or duration result", Line: 1, Column: 1}}
	}
	e := &Expr{Source: src, Kind: kind, UsesSun: a.usesSun, ClockBounds: a.bounds, prog: prog}
	for name := range a.refs {
		e.Refs = append(e.Refs, name)
	}
	sort.Strings(e.Refs)
	for key := range a.since {
		e.Since = append(e.Since, key)
	}
	sort.Slice(e.Since, func(i, j int) bool {
		if e.Since[i].Name != e.Since[j].Name {
			return e.Since[i].Name < e.Since[j].Name
		}
		return fmt.Sprint(e.Since[i].Value) < fmt.Sprint(e.Since[j].Value)
	})
	return e, nil
}

// Eval evaluates the expression. A never-seen input is nil in c.Vars and
// follows AD-7, so a nil result of a boolean expression is false. Any other
// runtime error is returned: the caller logs it and treats the condition as
// not matching.
func (e *Expr) Eval(c *EvalContext) (any, error) {
	if c == nil {
		return nil, errors.New("nil evaluation context")
	}
	vars := make(env, len(c.Vars)+1)
	for name, v := range c.Vars {
		vars[name] = v
	}
	vars[ctxName] = &runCtx{Context: noContext{}, EvalContext: c}
	out, err := expr.Run(e.prog, vars)
	if err != nil {
		return nil, err
	}
	if out == nil && e.Kind == KindBool {
		return false, nil
	}
	return out, nil
}

// EvalBool evaluates a boolean expression. It returns false with the error on
// a runtime error.
func (e *Expr) EvalBool(c *EvalContext) (bool, error) {
	out, err := e.Eval(c)
	if err != nil {
		return false, err
	}
	b, ok := out.(bool)
	if !ok {
		return false, fmt.Errorf("expression %q is %s, not bool", e.Source, e.Kind)
	}
	return b, nil
}

func kindOfType(t reflect.Type) Kind {
	switch {
	case t == nil:
		return KindUnknown
	case t == boolType:
		return KindBool
	case t == stringType:
		return KindString
	case t == durationType:
		return KindDuration
	}
	switch t.Kind() {
	case reflect.Float32, reflect.Float64, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return KindNumber
	}
	return KindUnknown
}

func convertError(err error) error {
	var fe *file.Error
	if errors.As(err, &fe) {
		return CompileErrors{{Message: fe.Message, Line: fe.Line, Column: fe.Column + 1}}
	}
	return CompileErrors{{Message: err.Error(), Line: 1, Column: 1}}
}

// analyzer is the expr visitor that implements the load-time rules of the
// expression language: the nil patch, since() rewriting and the post-compile
// AST checks. It runs once on the tree, children before parents.
type analyzer struct {
	src     string
	schema  Schema
	errs    CompileErrors
	refs    map[string]bool
	since   map[SinceKey]bool
	usesSun bool
	bounds  []string

	// sinceCalls are the rewritten since() calls; compared marks those used
	// as an operand of an ordered comparison against a duration.
	// names are identifiers that are not in the schema; callees marks those
	// that are the callee of a function of the table.
	names   []*ast.IdentifierNode
	callees map[*ast.IdentifierNode]bool

	sinceCalls []ast.Node
	compared   map[ast.Node]bool
}

func (a *analyzer) errorf(n ast.Node, format string, args ...any) {
	line, col := position(a.src, n.Location().From)
	a.errs = append(a.errs, ExprError{Message: fmt.Sprintf(format, args...), Line: line, Column: col})
}

func (a *analyzer) sortedErrors() CompileErrors {
	out := slices.Clone(a.errs)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Column < out[j].Column
	})
	return slices.Compact(out)
}

// finish reports the unknown names and every since() result used outside a comparison with a
// duration.
func (a *analyzer) finish() {
	for _, id := range a.names {
		if !a.callees[id] {
			a.errorf(id, "unknown name %s", id.Value)
		}
	}
	for _, call := range a.sinceCalls {
		if !a.compared[call] {
			a.errorf(call, "the result of since() can only be compared (<, <=, >, >=) with a duration")
		}
	}
}

// Visit implements ast.Visitor.
func (a *analyzer) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.IdentifierNode:
		if strings.HasPrefix(n.Value, "$") {
			a.errorf(n, "unknown name %s", n.Value)
		} else if _, ok := a.schema[n.Value]; ok {
			a.refs[n.Value] = true
		} else {
			a.names = append(a.names, n)
		}
	case *ast.UnaryNode:
		if n.Operator == "not" || n.Operator == "!" {
			a.wrapBool(&n.Node)
		}
	case *ast.ConditionalNode:
		a.wrapBool(&n.Cond)
		a.wrapBool(&n.Exp1)
		a.wrapBool(&n.Exp2)
	case *ast.BinaryNode:
		a.binary(n)
	case *ast.CallNode:
		a.call(node, n)
	}
}

// wrapBool applies the nil patch to a bare boolean input read in a boolean
// context: nil becomes false (AD-7).
func (a *analyzer) wrapBool(child *ast.Node) {
	id, ok := (*child).(*ast.IdentifierNode)
	if !ok || a.schema[id.Value].Kind != KindBool {
		return
	}
	ast.Patch(child, &ast.CallNode{
		Callee:    &ast.IdentifierNode{Value: fnTruth},
		Arguments: []ast.Node{id},
	})
}

func (a *analyzer) binary(n *ast.BinaryNode) {
	switch n.Operator {
	case "and", "&&", "or", "||":
		a.wrapBool(&n.Left)
		a.wrapBool(&n.Right)
	case "<", "<=", ">", ">=":
		a.ordered(n)
	case "==", "!=":
		a.declaredValue(n.Left, n.Right)
		a.declaredValue(n.Right, n.Left)
		a.equality(n, n.Left, n.Right)
	case "in", "not in":
		if arr, ok := n.Right.(*ast.ArrayNode); ok {
			for _, el := range arr.Nodes {
				a.declaredValue(n.Left, el)
				a.equality(n, n.Left, el)
			}
		}
	}
}

// declaredValue refuses a string constant that a string item does not
// declare in its values (CAP-2).
func (a *analyzer) declaredValue(item, constant ast.Node) {
	id, ok := item.(*ast.IdentifierNode)
	if !ok {
		return
	}
	lit, ok := constant.(*ast.StringNode)
	if !ok {
		return
	}
	it, ok := a.schema[id.Value]
	if !ok || it.Kind != KindString || len(it.Values) == 0 {
		return
	}
	if !slices.Contains(it.Values, lit.Value) {
		a.errorf(lit, "undeclared value %q for %q (declared values: %s)", lit.Value, id.Value, strings.Join(it.Values, ", "))
	}
}

// ordered checks the operand types of an ordered comparison before the
// overloads, which accept any operands, replace the operator.
func (a *analyzer) ordered(n *ast.BinaryNode) {
	left, right := a.isSince(n.Left), a.isSince(n.Right)
	switch {
	case left && right:
		// Reported by finish: neither side is a duration.
	case left:
		if n.Right.Type() == durationType {
			a.markCompared(n.Left)
		}
	case right:
		if n.Left.Type() == durationType {
			a.markCompared(n.Right)
		}
	default:
		if lt, rt, ok := operandKinds(n.Left, n.Right); ok {
			if lt != rt {
				a.mismatch(n, n.Operator, n.Left, n.Right)
			} else if lt == KindBool {
				a.errorf(n, "invalid operation: %s on bool", n.Operator)
			}
		}
	}
}

// equality refuses == and != between operands of different types. The
// overloads that make them nil-safe accept any operands, so this check
// replaces the one of the expr checker.
func (a *analyzer) equality(n *ast.BinaryNode, left, right ast.Node) {
	if lt, rt, ok := operandKinds(left, right); ok && lt != rt {
		a.mismatch(n, n.Operator, left, right)
	}
}

func (a *analyzer) mismatch(n ast.Node, op string, left, right ast.Node) {
	a.errorf(n, "invalid operation: %s (mismatched types %s and %s)", op, left.Type(), right.Type())
}

// operandKinds returns the kinds of two operands whose types are known and
// supported. Untyped operands (nil, patched nodes, errors) are skipped.
func operandKinds(left, right ast.Node) (lt, rt Kind, ok bool) {
	l, r := left.Type(), right.Type()
	if l == nil || r == nil || l.Kind() == reflect.Interface || r.Kind() == reflect.Interface {
		return 0, 0, false
	}
	lt, rt = kindOfType(l), kindOfType(r)
	if lt == KindUnknown || rt == KindUnknown {
		return 0, 0, false
	}
	return lt, rt, true
}

func (a *analyzer) isSince(n ast.Node) bool {
	return slices.Contains(a.sinceCalls, n)
}

func (a *analyzer) markCompared(n ast.Node) {
	if a.compared == nil {
		a.compared = map[ast.Node]bool{}
	}
	a.compared[n] = true
}

// call validates the function calls and injects the evaluation context.
func (a *analyzer) call(node *ast.Node, n *ast.CallNode) {
	callee, ok := n.Callee.(*ast.IdentifierNode)
	if !ok {
		return
	}
	if slices.Contains(reservedNames, callee.Value) {
		if a.callees == nil {
			a.callees = map[*ast.IdentifierNode]bool{}
		}
		a.callees[callee] = true
	}
	switch callee.Value {
	case "any", "all":
		if len(n.Arguments) == 0 {
			a.errorf(n, "%s() needs at least one argument", callee.Value)
		}
		for _, arg := range n.Arguments {
			if t := arg.Type(); t != nil && t != boolType && t.Kind() != reflect.Interface {
				a.errorf(arg, "%s() takes booleans, got %s", callee.Value, t)
			}
		}
	case "duration":
		a.durationArg(n)
	case "time_between":
		if len(n.Arguments) != 2 {
			a.errorf(n, "time_between() takes 2 arguments (start, end), got %d", len(n.Arguments))
			break
		}
		start, ok1 := a.stringArg(n, 0)
		end, ok2 := a.stringArg(n, 1)
		if ok1 && ok2 {
			s, err1 := parseClock(start)
			e, err2 := parseClock(end)
			switch {
			case err1 != nil:
				a.errorf(n.Arguments[0], "%s", err1)
			case err2 != nil:
				a.errorf(n.Arguments[1], "%s", err2)
			case s == e:
				a.errorf(n, "time_between() start and end are equal: %q", start)
			default:
				a.bounds = append(a.bounds, start, end)
			}
		}
		a.inject(node, n)
	case "sun_below_horizon":
		a.usesSun = true
		switch len(n.Arguments) {
		case 0:
		case 1:
			a.durationArg(n)
			if s, ok := n.Arguments[0].(*ast.StringNode); ok {
				if d, err := parseDuration(s.Value); err == nil && (d >= 24*time.Hour || d <= -24*time.Hour) {
					a.errorf(s, "sun_below_horizon() offset must be less than 24h")
				}
			}
		default:
			a.errorf(n, "sun_below_horizon() takes an optional offset, got %d arguments", len(n.Arguments))
		}
		a.inject(node, n)
	case "since":
		a.sinceCall(node, n)
	}
}

// stringArg returns argument i when it is a string literal. Constants are
// required so that bad values are refused at load time.
func (a *analyzer) stringArg(n *ast.CallNode, i int) (string, bool) {
	s, ok := n.Arguments[i].(*ast.StringNode)
	if !ok {
		a.errorf(n.Arguments[i], "%s() needs a string literal as argument %d", n.Callee.(*ast.IdentifierNode).Value, i+1)
		return "", false
	}
	return s.Value, true
}

// inject passes the evaluation context as the first argument.
func (a *analyzer) inject(node *ast.Node, n *ast.CallNode) {
	ast.Patch(node, &ast.CallNode{
		Callee:    n.Callee,
		Arguments: append([]ast.Node{&ast.IdentifierNode{Value: ctxName}}, n.Arguments...),
	})
}

// sinceCall validates since(name, value) (AD-5), replaces the bare name by
// its string and records the pair.
func (a *analyzer) sinceCall(node *ast.Node, n *ast.CallNode) {
	if len(n.Arguments) != 2 {
		a.errorf(n, "since() takes 2 arguments (name, value), got %d", len(n.Arguments))
		return
	}
	id, ok := n.Arguments[0].(*ast.IdentifierNode)
	if !ok {
		a.errorf(n.Arguments[0], "the first argument of since() must be the bare name of an input, derived state or latch")
		return
	}
	item, ok := a.schema[id.Value]
	if !ok {
		a.errorf(id, "unknown name %s", id.Value)
		return
	}
	var value any
	switch lit := n.Arguments[1].(type) {
	case *ast.BoolNode:
		if item.Kind != KindBool {
			a.errorf(lit, "since(%s, ...) compares a %s: the value must be a %s", id.Value, item.Kind, item.Kind)
			return
		}
		value = lit.Value
	case *ast.StringNode:
		switch {
		case item.Kind != KindString:
			a.errorf(lit, "since(%s, ...) compares a %s: the value must be a %s", id.Value, item.Kind, item.Kind)
			return
		case !slices.Contains(item.Values, lit.Value):
			a.errorf(lit, "undeclared value %q for %q (declared values: %s)", lit.Value, id.Value, strings.Join(item.Values, ", "))
			return
		}
		value = lit.Value
	default:
		a.errorf(n.Arguments[1], "the value of since() must be a bool or a string literal, not a number or an expression")
		return
	}
	a.since[SinceKey{Name: id.Value, Value: value}] = true
	call := &ast.CallNode{
		Callee: n.Callee,
		Arguments: []ast.Node{
			&ast.IdentifierNode{Value: ctxName},
			&ast.StringNode{Value: id.Value},
			n.Arguments[1],
		},
	}
	ast.Patch(node, call)
	a.sinceCalls = append(a.sinceCalls, call)
}

// durationArg checks that the call has one string literal argument holding a
// Go duration.
func (a *analyzer) durationArg(n *ast.CallNode) {
	name := n.Callee.(*ast.IdentifierNode).Value
	if len(n.Arguments) != 1 {
		a.errorf(n, "%s() takes 1 argument, got %d", name, len(n.Arguments))
		return
	}
	if s, ok := a.stringArg(n, 0); ok {
		if _, err := parseDuration(s); err != nil {
			a.errorf(n.Arguments[0], "%s", err)
		}
	}
}

// position converts a rune offset in src into a 1-based line and column.
func position(src string, offset int) (line, col int) {
	line, col = 1, 1
	i := 0
	for _, r := range src {
		if i >= offset {
			break
		}
		i++
		if r == '\n' {
			line++
			col = 1
			continue
		}
		col++
	}
	return line, col
}
