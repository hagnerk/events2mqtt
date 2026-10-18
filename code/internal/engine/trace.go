package engine

import (
	"fmt"
	"strings"
)

// PolicyTrace is the evaluation of one output policy.
type PolicyTrace struct {
	Name string
	// Expr is the source of the policy condition.
	Expr  string
	Value bool
	// Decides is true for the first true policy.
	Decides bool
	// Ignored is true for the policies after the deciding one.
	Ignored bool
}

// Trace explains how one output got its desired state (AD-12).
type Trace struct {
	Output string
	// Desired is "ON" or "OFF".
	Desired string
	// Current is the commanded state at the start of the Step, or "none".
	Current  string
	Policies []PolicyTrace
}

// FormatTrace renders t in the format of `explain`, with no trailing newline.
func FormatTrace(t Trace) string {
	nameW, exprW := 0, 0
	for _, p := range t.Policies {
		nameW = max(nameW, len(p.Name))
		exprW = max(exprW, len(p.Expr))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s = %s (current: %s)", t.Output, t.Desired, t.Current)
	for i, p := range t.Policies {
		value := "FALSE"
		if p.Value {
			value = "TRUE"
		}
		line := fmt.Sprintf("  [%d] %-*s  %-*s   -> %-5s", i+1, nameW, p.Name, exprW, p.Expr, value)
		switch {
		case p.Decides:
			line += "  <- decides"
		case p.Ignored:
			line += "  (ignored)"
		}
		b.WriteString("\n" + strings.TrimRight(line, " "))
	}
	return b.String()
}
