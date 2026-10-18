// Package engine is the pure core of events2mqtt: it compiles and evaluates
// expressions and, in later stories, steps the rule model. It performs no
// I/O, starts no goroutine, never reads the wall clock and imports no other
// internal package (AD-1).
package engine

import (
	"context"
	"slices"
	"time"
)

// Kind is the declared type of a named item or of an expression result.
type Kind int

// The kinds an expression can read or produce.
const (
	// KindUnknown is the zero Kind; it is never a valid declaration.
	KindUnknown Kind = iota
	KindBool
	KindNumber
	KindString
	// KindDuration is the type of state_age and of duration("...").
	KindDuration
)

// String names the kind in error messages.
func (k Kind) String() string {
	switch k {
	case KindBool:
		return "bool"
	case KindNumber:
		return "number"
	case KindString:
		return "string"
	case KindDuration:
		return "duration"
	default:
		return "unknown"
	}
}

// Item is the declared type of a name an expression may read: an input, a
// derived state, a latch, or the latch-only state_age.
type Item struct {
	Kind Kind
	// Values lists the declared values of a string item (an input's
	// `values`, a latch's `values`). An empty list means undeclared.
	Values []string
}

// Schema maps every readable name to its declared type. rules builds it and
// passes it to CompileExpr; it is the only description of the expression
// environment, so every builder agrees on it.
type Schema map[string]Item

// Coordinates is a location for sunrise and sunset computations.
type Coordinates struct {
	Latitude  float64
	Longitude float64
}

// SinceKey identifies one since(name, value) pair. Value is only a bool or a
// string.
type SinceKey struct {
	Name  string
	Value any
}

// Elapsed is the result of since(name, value). It may only be compared with
// a duration (AD-5); every other use is refused when the expression is
// compiled.
type Elapsed struct {
	// Duration is the time since the item stopped equalling the value. It
	// is 0 while the item equals the value, and unused when Infinite.
	Duration time.Duration
	// Infinite is true when the item never stopped equalling the value
	// because it never held a different value, or was never seen.
	Infinite bool
	// Since is the instant the item stopped equalling the value. It is the
	// zero time when Duration is 0 or Infinite.
	Since time.Time

	// ctx is the evaluation context that built the value; the comparison
	// overloads report the crossing instant to it (AD-4).
	ctx *EvalContext
}

// EvalContext is everything an expression reads at run time. A Step builds a
// fresh one per call, so evaluation never shares state between calls.
type EvalContext struct {
	// Vars holds the current value of every readable name: nil when never
	// seen, otherwise a bool, a float64, a string, or for state_age a
	// time.Duration. Run never modifies it.
	Vars map[string]any
	// Now is the evaluation instant, always read from the injected Clock.
	Now time.Time
	// Zone is the time zone of time_between. It is required by that
	// function: the engine never falls back to UTC silently (AD-11).
	Zone *time.Location
	// Coordinates is required by sun_below_horizon.
	Coordinates *Coordinates
	// Stopped holds, per since pair, the instant the item last stopped
	// equalling the value. An absent pair means "never".
	Stopped map[SinceKey]time.Time

	// next is the earliest instant reported by report; zero means none
	// (AD-4). Step reads it into Result.Deadline.
	next time.Time
}

// report records t as an instant at which the result of the evaluation may
// change. Only the minimum strictly after Now is kept: a reported deadline
// may be early, never late.
func (c *EvalContext) report(t time.Time) {
	if c == nil || !t.After(c.Now) {
		return
	}
	if c.next.IsZero() || t.Before(c.next) {
		c.next = t
	}
}

// ctxName is the env key under which Run passes the evaluation context to the
// functions that need it. It is not an identifier an expression can write.
const ctxName = "$ctx"

// runCtx is the value stored under ctxName. It implements context.Context so
// that the function table is typed with a context parameter.
type runCtx struct {
	context.Context
	*EvalContext
}

// env is the only expr environment type: a map of the readable names plus
// ctxName. Variable names are dynamic, so it cannot be a struct, and the
// expr checker does not resolve methods on a map type; the functions are
// therefore registered as a table (funcs.go) and receive the context as their
// first argument.
type env = map[string]any

// sample returns the value of a Kind used to type-check expressions.
func sample(k Kind) any {
	switch k {
	case KindBool:
		return false
	case KindNumber:
		return float64(0)
	case KindString:
		return ""
	case KindDuration:
		return time.Duration(0)
	default:
		return nil
	}
}

// reservedNames are the names of the expression functions.
var reservedNames = []string{"any", "all", "duration", "since", "time_between", "sun_below_horizon"}

// IsFunctionName reports whether name is an expression function. rules
// refuses such a name for an input, derived state, latch or output, because it
// would shadow the function.
func IsFunctionName(name string) bool {
	return slices.Contains(reservedNames, name)
}
