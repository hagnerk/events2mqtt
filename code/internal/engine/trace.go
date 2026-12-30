package engine

import (
	"fmt"
	"slices"
	"strings"
	"time"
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
	// Value names the source of a value output; empty for a state output.
	Value string
	// Desired is the name of a state; for a value output its number, or "nil"
	// when there is none.
	Desired string
	// Current is the commanded state (or number) at the start of the Step, or
	// "none".
	Current  string
	Policies []PolicyTrace
	// HeldUntil is the instant a min_on or min_off hold ends, when the
	// decision was held back; Desired then is the held (commanded) state. It
	// is the zero time when nothing was held.
	HeldUntil time.Time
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
	if t.Value != "" {
		b.WriteString("\n  value: " + t.Value)
	}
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
		if p.Decides && !t.HeldUntil.IsZero() {
			line += "  " + heldText(t)
		}
		b.WriteString("\n" + strings.TrimRight(line, " "))
	}
	if !t.HeldUntil.IsZero() && !slices.ContainsFunc(t.Policies, func(p PolicyTrace) bool { return p.Decides }) {
		// default decided: no policy carries the marker.
		b.WriteString("\n  default -> " + opposite(t.Desired) + "  " + heldText(t))
	}
	return b.String()
}

// heldText is the `held until` marker of a trace.
func heldText(t Trace) string {
	return "held until " + t.HeldUntil.Format(time.RFC3339)
}

// opposite returns the other state: a held decision is the one that differs
// from the (commanded) desired state.
func opposite(state string) string {
	if state == "ON" {
		return "OFF"
	}
	return "ON"
}
