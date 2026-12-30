package engine

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"time"
)

// Entry is a persisted value and the instant it last changed. Value is a
// bool, a finite float64 or a string, never nil. For an output it is the name
// of the commanded state, or the commanded number of a value output.
type Entry struct {
	Value     any
	ChangedAt time.Time
}

// Snapshot is the persisted shape of a State (AD-9): the only form in which
// state crosses between the engine and its callers. It is keyed by name and
// has no JSON tags.
type Snapshot struct {
	Inputs  map[string]Entry
	Latches map[string]Entry
	Outputs map[string]Entry
	// Since maps a since(name, value) pair to the instant the item stopped
	// equalling the value.
	Since map[SinceKey]time.Time
	// Derived maps each derived state to its last value: a bool, a finite
	// float64 or a string. It carries no instant.
	Derived map[string]any
}

// Warning reports an ignored message, a dropped snapshot entry or a runtime
// error in an expression. Item names the input, latch, output or derived
// state concerned.
type Warning struct {
	Item    string
	Message string
}

func (w Warning) Error() string {
	return fmt.Sprintf("%s: %s", w.Item, w.Message)
}

// outputState is what the engine knows about one output.
type outputState struct {
	// commanded is the name of a state for a state output, empty before its
	// first command.
	commanded string
	// number is the last number published by a value output, once hasNumber.
	number    float64
	hasNumber bool
	changedAt time.Time
	// publishedAt is not persisted.
	publishedAt time.Time
	// owed is true when a value output had no value at a reconnection, so it
	// has still to publish for it. It is not persisted.
	owed bool
}

// State is the opaque, mutable-by-nobody state of the engine. Step returns a
// new one; callers read it through Export and Result.
type State struct {
	inputs  map[string]Entry
	latches map[string]Entry
	outputs map[string]outputState
	since   map[SinceKey]time.Time
	// derived holds the last derived values; Snapshot.Derived persists them.
	derived map[string]any
}

func (s State) clone() State {
	return State{
		inputs:  maps.Clone(s.inputs),
		latches: maps.Clone(s.latches),
		outputs: maps.Clone(s.outputs),
		since:   maps.Clone(s.since),
		derived: maps.Clone(s.derived),
	}
}

// ensure makes every map non-nil so that writers need no check.
func (s *State) ensure() {
	if s.inputs == nil {
		s.inputs = map[string]Entry{}
	}
	if s.latches == nil {
		s.latches = map[string]Entry{}
	}
	if s.outputs == nil {
		s.outputs = map[string]outputState{}
	}
	if s.since == nil {
		s.since = map[SinceKey]time.Time{}
	}
	if s.derived == nil {
		s.derived = map[string]any{}
	}
}

// Restore builds a State from a Snapshot. It is the only validator and pruner
// (AD-9): each entry that does not match the configuration is dropped with one
// Warning and the rest loads. Missing latches start at their initial value.
// A numeric Go type other than float64 in the Snapshot is a caller bug and
// panics.
func Restore(c *Compiled, snap Snapshot) (State, []Warning) {
	var warns []Warning
	warn := func(item, format string, args ...any) {
		warns = append(warns, Warning{Item: item, Message: fmt.Sprintf(format, args...)})
	}
	conv := func(t time.Time) time.Time {
		if c.zone == nil {
			return t
		}
		return t.In(c.zone)
	}
	s := State{}
	s.ensure()

	inputs := map[string]InputDef{}
	for _, in := range c.inputs {
		inputs[in.Name] = in
	}
	for _, name := range sortedKeys(snap.Inputs) {
		e := snap.Inputs[name]
		in, ok := inputs[name]
		if !ok {
			warn(name, "dropped saved input: unknown name")
			continue
		}
		if msg := checkInputValue(in, e.Value); msg != "" {
			warn(name, "dropped saved input: %s", msg)
			continue
		}
		s.inputs[name] = Entry{Value: e.Value, ChangedAt: conv(e.ChangedAt)}
	}

	latches := map[string]LatchDef{}
	for _, l := range c.latches {
		latches[l.Name] = l
		s.latches[l.Name] = Entry{Value: l.Initial}
	}
	for _, name := range sortedKeys(snap.Latches) {
		e := snap.Latches[name]
		l, ok := latches[name]
		if !ok {
			warn(name, "dropped saved latch: unknown name")
			continue
		}
		v, ok := e.Value.(string)
		if checkNil(e.Value) {
			warn(name, "dropped saved latch: nil value")
			continue
		}
		panicOnNumeric(name, e.Value)
		if !ok {
			warn(name, "dropped saved latch: value %v is not a string", e.Value)
			continue
		}
		if !slices.Contains(l.Values, v) {
			warn(name, "dropped saved latch: undeclared value %q", v)
			continue
		}
		s.latches[name] = Entry{Value: v, ChangedAt: conv(e.ChangedAt)}
	}

	outputs := map[string]OutputDef{}
	for _, o := range c.outputs {
		outputs[o.Name] = o
	}
	for _, name := range sortedKeys(snap.Outputs) {
		e := snap.Outputs[name]
		o, known := outputs[name]
		if !known {
			warn(name, "dropped saved output: unknown name")
			continue
		}
		if checkNil(e.Value) {
			warn(name, "dropped saved output: nil value")
			continue
		}
		panicOnNumeric(name, e.Value)
		// The kind of an output may have changed since the state was saved.
		if o.Value != "" {
			f, ok := e.Value.(float64)
			if !ok || !isFinite(f) {
				warn(name, "dropped saved output: %v is not a finite number", e.Value)
				continue
			}
			s.outputs[name] = outputState{number: f, hasNumber: true, changedAt: conv(e.ChangedAt)}
			continue
		}
		v, ok := e.Value.(string)
		if _, declared := o.state(v); !ok || !declared {
			warn(name, "dropped saved output: %v is not a declared state", e.Value)
			continue
		}
		s.outputs[name] = outputState{commanded: v, changedAt: conv(e.ChangedAt)}
	}

	tracked := map[SinceKey]bool{}
	for _, k := range c.SinceKeys() {
		tracked[k] = true
	}
	kinds := c.Schema()
	keys := make([]SinceKey, 0, len(snap.Since))
	for k := range snap.Since {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareSinceKeys)
	for _, k := range keys {
		item, known := kinds[k.Name]
		switch {
		case !known:
			warn(k.Name, "dropped saved since(%s, %v): unknown name", k.Name, k.Value)
		case !valueMatchesKind(item.Kind, k.Value):
			warn(k.Name, "dropped saved since(%s, %v): value of the wrong type", k.Name, k.Value)
		case !tracked[k]:
			warn(k.Name, "dropped saved since(%s, %v): the configuration does not use it", k.Name, k.Value)
		default:
			s.since[k] = conv(snap.Since[k])
		}
	}

	derived := map[string]DerivedDef{}
	for _, d := range c.derived {
		derived[d.Name] = d
	}
	for _, name := range sortedKeys(snap.Derived) {
		v := snap.Derived[name]
		d, ok := derived[name]
		switch {
		case !ok:
			warn(name, "dropped saved derived state: unknown name")
		case !derivedMatchesKind(d.Expr.Kind, v):
			warn(name, "dropped saved derived state: value %v is of the wrong type", v)
		default:
			s.derived[name] = v
		}
	}
	return s, warns
}

// derivedMatchesKind reports whether v can be the value of a derived state of
// kind k. A number is a finite float64.
func derivedMatchesKind(k Kind, v any) bool {
	switch x := v.(type) {
	case bool:
		return k == KindBool
	case string:
		return k == KindString
	case float64:
		return k == KindNumber && !math.IsNaN(x) && !math.IsInf(x, 0)
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func checkNil(v any) bool { return v == nil }

// panicOnNumeric enforces the caller contract of AD-9: numbers are float64.
func panicOnNumeric(name string, v any) {
	switch v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, float32:
		panic(fmt.Sprintf("engine.Restore: %q holds a %T; callers must convert numbers to float64", name, v))
	}
}

// checkInputValue returns why v cannot be the value of in, or "".
func checkInputValue(in InputDef, v any) string {
	if v == nil {
		return "nil value"
	}
	panicOnNumeric(in.Name, v)
	switch in.Kind {
	case KindBool:
		if _, ok := v.(bool); !ok {
			return fmt.Sprintf("value %v is not a bool", v)
		}
	case KindNumber:
		f, ok := v.(float64)
		if !ok {
			return fmt.Sprintf("value %v is not a number", v)
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "value is not finite"
		}
	case KindString:
		s, ok := v.(string)
		if !ok {
			return fmt.Sprintf("value %v is not a string", v)
		}
		if len(in.Values) > 0 && !slices.Contains(in.Values, s) {
			return fmt.Sprintf("undeclared value %q", s)
		}
	}
	return ""
}

func valueMatchesKind(k Kind, v any) bool {
	switch v.(type) {
	case bool:
		return k == KindBool
	case string:
		return k == KindString
	}
	return false
}

// Export returns the persisted view of s (AD-9). It omits inputs that were
// never seen, outputs with no commanded state and latches that never
// transitioned, strips the monotonic reading of every instant and copies
// every map.
func Export(s State) Snapshot {
	snap := Snapshot{
		Inputs:  map[string]Entry{},
		Latches: map[string]Entry{},
		Outputs: map[string]Entry{},
		Since:   map[SinceKey]time.Time{},
		Derived: map[string]any{},
	}
	for name, v := range s.derived {
		if f, ok := v.(float64); ok && (math.IsNaN(f) || math.IsInf(f, 0)) {
			continue
		}
		if v != nil {
			snap.Derived[name] = v
		}
	}
	for name, e := range s.inputs {
		if e.Value != nil {
			snap.Inputs[name] = Entry{Value: e.Value, ChangedAt: e.ChangedAt.Round(0)}
		}
	}
	for name, e := range s.latches {
		if !e.ChangedAt.IsZero() {
			snap.Latches[name] = Entry{Value: e.Value, ChangedAt: e.ChangedAt.Round(0)}
		}
	}
	for name, o := range s.outputs {
		switch {
		case o.hasNumber:
			snap.Outputs[name] = Entry{Value: o.number, ChangedAt: o.changedAt.Round(0)}
		case o.commanded != "":
			snap.Outputs[name] = Entry{Value: o.commanded, ChangedAt: o.changedAt.Round(0)}
		}
	}
	for k, t := range s.since {
		snap.Since[k] = t.Round(0)
	}
	return snap
}

// snapshotsEqual compares two snapshots, instants with Equal.
func snapshotsEqual(a, b Snapshot) bool {
	return entriesEqual(a.Inputs, b.Inputs) && entriesEqual(a.Latches, b.Latches) &&
		entriesEqual(a.Outputs, b.Outputs) &&
		maps.EqualFunc(a.Since, b.Since, func(x, y time.Time) bool { return x.Equal(y) }) &&
		maps.Equal(a.Derived, b.Derived)
}

func entriesEqual(a, b map[string]Entry) bool {
	return maps.EqualFunc(a, b, func(x, y Entry) bool {
		return x.Value == y.Value && x.ChangedAt.Equal(y.ChangedAt)
	})
}
