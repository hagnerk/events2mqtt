package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/conf"
	"github.com/nathan-osman/go-sunrise"
)

// Internal function names. They start with "$", so an expression cannot
// spell them: only the patch of this package produces calls to them.
const (
	fnTruth = "$truth"
)

// orderedOps are the ordered comparison operators, each overloaded.
var orderedOps = []string{"<", "<=", ">", ">="}

// opName names the overload functions of an ordered operator.
func opName(op, suffix string) string { return "$" + op + suffix }

// options returns the expr options that make up the function table, the
// operator overloads and the environment of a schema. Visitors are added by
// the caller, first.
func (s Schema) options() []expr.Option {
	envSample := env{ctxName: (*runCtx)(nil)}
	for name, item := range s {
		envSample[name] = sample(item.Kind)
	}
	opts := []expr.Option{
		expr.Env(envSample),
		restrictBuiltins,
		expr.Function("any", fnAny, new(func(...any) bool)),
		expr.Function("all", fnAll, new(func(...any) bool)),
		expr.Function("duration", fnDuration, new(func(string) time.Duration)),
		expr.Function("since", fnSince, new(func(context.Context, string, any) Elapsed)),
		expr.Function("time_between", fnTimeBetween, new(func(context.Context, string, string) bool)),
		expr.Function("sun_below_horizon", fnSunBelowHorizon,
			new(func(context.Context) bool), new(func(context.Context, string) bool)),
		expr.Function(fnTruth, fnTruthImpl, new(func(any) bool)),
	}
	for _, op := range orderedOps {
		opts = append(opts, orderedFunctions(op)...)
	}
	return opts
}

// restrictBuiltins removes every expr builtin: the function table of this
// package is the whole language surface, and a builtin such as len or now
// would be an undocumented, untested extension.
func restrictBuiltins(c *conf.Config) {
	for name := range c.Builtins {
		c.Disabled[name] = true
	}
	clear(c.Builtins)
	c.DisableIfOperator = true
}

// overloadOptions returns the Operator options; they must come after the
// visitors that analyse the original tree.
func overloadOptions() []expr.Option {
	var opts []expr.Option
	opts = append(opts, equalityOverloads()...)
	for _, op := range orderedOps {
		opts = append(opts, expr.Operator(op,
			opName(op, "_elapsed"), opName(op, "_elapsed_r"), opName(op, "_any")))
	}
	return opts
}

// orderedFunctions registers the three overloads of one ordered operator:
// Elapsed against a duration, a duration against Elapsed, and the nil-safe
// comparison of everything else (AD-7).
func orderedFunctions(op string) []expr.Option {
	return []expr.Option{
		expr.Function(opName(op, "_elapsed"), func(p ...any) (any, error) {
			return compareElapsed(op, p[0].(Elapsed), p[1].(time.Duration)), nil
		}, new(func(Elapsed, time.Duration) bool)),
		expr.Function(opName(op, "_elapsed_r"), func(p ...any) (any, error) {
			return compareElapsed(flip(op), p[1].(Elapsed), p[0].(time.Duration)), nil
		}, new(func(time.Duration, Elapsed) bool)),
		expr.Function(opName(op, "_any"), func(p ...any) (any, error) {
			return compareAny(op, p[0], p[1])
		}, new(func(any, any) bool)),
	}
}

// flip mirrors an ordered operator: a < b is b > a.
func flip(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	default:
		return "<="
	}
}

// compareElapsed evaluates `e op d`. An infinite Elapsed is greater than any
// duration.
func compareElapsed(op string, e Elapsed, d time.Duration) bool {
	if e.Infinite {
		return op == ">" || op == ">="
	}
	return orderedResult(op, cmpDur(e.Duration, d))
}

func cmpDur(a, b time.Duration) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func orderedResult(op string, c int) bool {
	switch op {
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	default:
		return c >= 0
	}
}

// compareAny is the nil patch (AD-7): an ordered comparison with a nil
// operand is false instead of a runtime error.
func compareAny(op string, a, b any) (bool, error) {
	if a == nil || b == nil {
		return false, nil
	}
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		if !ok {
			break
		}
		switch {
		case x < y:
			return orderedResult(op, -1), nil
		case x > y:
			return orderedResult(op, 1), nil
		}
		return orderedResult(op, 0), nil
	case time.Duration:
		if y, ok := b.(time.Duration); ok {
			return orderedResult(op, cmpDur(x, y)), nil
		}
	}
	x, okA := toFloat(a)
	y, okB := toFloat(b)
	if !okA || !okB {
		return false, fmt.Errorf("invalid operation: %T %s %T", a, op, b)
	}
	switch {
	case x < y:
		return orderedResult(op, -1), nil
	case x > y:
		return orderedResult(op, 1), nil
	}
	return orderedResult(op, 0), nil
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

// fnTruthImpl is the nil patch for booleans (AD-7): nil is false in a
// boolean context.
func fnTruthImpl(p ...any) (any, error) {
	b, _ := p[0].(bool)
	return b, nil
}

// truthy reports whether an argument of any() or all() is true; nil is false.
func truthy(v any) (bool, error) {
	switch b := v.(type) {
	case nil:
		return false, nil
	case bool:
		return b, nil
	default:
		return false, fmt.Errorf("expected a boolean, got %T", v)
	}
}

func fnAny(p ...any) (any, error) {
	for _, v := range p {
		b, err := truthy(v)
		if err != nil {
			return nil, err
		}
		if b {
			return true, nil
		}
	}
	return false, nil
}

func fnAll(p ...any) (any, error) {
	for _, v := range p {
		b, err := truthy(v)
		if err != nil {
			return nil, err
		}
		if !b {
			return false, nil
		}
	}
	return true, nil
}

func fnDuration(p ...any) (any, error) {
	return parseDuration(p[0].(string))
}

// parseDuration parses a Go duration such as "30m" or "-20m".
func parseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return d, nil
}

// context extracts the evaluation context from the first argument.
func evalCtx(p []any) (*EvalContext, error) {
	rc, ok := p[0].(*runCtx)
	if !ok || rc == nil || rc.EvalContext == nil {
		return nil, errors.New("no evaluation context")
	}
	return rc.EvalContext, nil
}

// fnSince implements since(name, value) (AD-5). The expression compiler has
// already replaced the bare name by a string.
func fnSince(p ...any) (any, error) {
	c, err := evalCtx(p)
	if err != nil {
		return nil, err
	}
	name := p[1].(string)
	value := p[2]
	if current, ok := c.Vars[name]; ok && current != nil && current == value {
		return Elapsed{}, nil
	}
	at, ok := c.Stopped[SinceKey{Name: name, Value: value}]
	if !ok {
		return Elapsed{Infinite: true}, nil
	}
	d := c.Now.Sub(at)
	if d < 0 {
		d = 0
	}
	return Elapsed{Duration: d, Since: at}, nil
}

// parseClock parses "HH:MM" into the offset from midnight.
func parseClock(s string) (time.Duration, error) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, fmt.Errorf("invalid time of day %q, want HH:MM", s)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}

// fnTimeBetween implements time_between(start, end): true when the local time
// of day is in [start, end), a range that may cross midnight.
func fnTimeBetween(p ...any) (any, error) {
	c, err := evalCtx(p)
	if err != nil {
		return nil, err
	}
	if c.Zone == nil {
		return nil, errors.New("time_between needs a time zone")
	}
	start, err := parseClock(p[1].(string))
	if err != nil {
		return nil, err
	}
	end, err := parseClock(p[2].(string))
	if err != nil {
		return nil, err
	}
	local := c.Now.In(c.Zone)
	// Wall-clock time of day, so that a DST day does not shift the bounds.
	tod := time.Duration(local.Hour())*time.Hour + time.Duration(local.Minute())*time.Minute +
		time.Duration(local.Second())*time.Second + time.Duration(local.Nanosecond())
	if start < end {
		return tod >= start && tod < end, nil
	}
	return tod >= start || tod < end, nil
}

// fnSunBelowHorizon implements sun_below_horizon(offset).
func fnSunBelowHorizon(p ...any) (any, error) {
	c, err := evalCtx(p)
	if err != nil {
		return nil, err
	}
	if c.Coordinates == nil {
		return nil, errors.New("sun_below_horizon needs coordinates")
	}
	if c.Zone == nil {
		return nil, errors.New("sun_below_horizon needs a time zone")
	}
	var offset time.Duration
	if len(p) > 1 {
		offset, err = parseDuration(p[1].(string))
		if err != nil {
			return nil, err
		}
	}
	return sunBelowHorizon(*c.Coordinates, c.Now, c.Zone, offset), nil
}

// sunBelowHorizon reports whether the sun is below the horizon at now, with
// every sunrise and sunset shifted by offset ("-20m" makes the night start 20
// minutes before sunset). Without any sunrise or sunset around now (polar day
// or night), it follows the sun's elevation, so there is no transition.
func sunBelowHorizon(c Coordinates, now time.Time, zone *time.Location, offset time.Duration) bool {
	type event struct {
		at     time.Time
		sunset bool
	}
	local := now.In(zone)
	var events []event
	for _, shift := range []int{-1, 0, 1} {
		day := local.AddDate(0, 0, shift)
		rise, set := sunrise.SunriseSunset(c.Latitude, c.Longitude, day.Year(), day.Month(), day.Day())
		if !rise.IsZero() {
			events = append(events, event{rise.Add(offset), false})
		}
		if !set.IsZero() {
			events = append(events, event{set.Add(offset), true})
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	last := -1
	for i, e := range events {
		if e.at.After(now) {
			break
		}
		last = i
	}
	if last < 0 {
		return sunrise.Elevation(c.Latitude, c.Longitude, now.Add(-offset)) < 0
	}
	return events[last].sunset
}

// equalityOverloads makes == and != nil-safe (AD-7). The vm compiles a
// comparison of statically typed operands to an opcode that panics on nil, so
// both operators go through compareEqual, which compares nil normally:
// nil == "heat" is false and nil != "heat" is true.
func equalityOverloads() []expr.Option {
	return []expr.Option{
		expr.Function("$==", func(p ...any) (any, error) {
			return equalValues(p[0], p[1]), nil
		}, new(func(any, any) bool)),
		expr.Function("$!=", func(p ...any) (any, error) {
			return !equalValues(p[0], p[1]), nil
		}, new(func(any, any) bool)),
		expr.Operator("==", "$=="),
		expr.Operator("!=", "$!="),
	}
}

// equalValues compares two values of an expression; numbers compare by
// value whatever their Go type.
func equalValues(a, b any) bool {
	if x, ok := toFloat(a); ok {
		y, ok := toFloat(b)
		return ok && x == y
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case time.Duration:
		y, ok := b.(time.Duration)
		return ok && x == y
	}
	return false
}
