package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// StateAge is the name of the duration a latch transition condition reads:
// the time since the latch's last transition. It exists in no other
// expression.
const StateAge = "state_age"

// InputDef is a declared input.
type InputDef struct {
	Name  string
	Topic string
	Field string
	// Kind is KindBool, KindNumber or KindString.
	Kind Kind
	// Values lists the declared values of a string input; nil if undeclared.
	Values []string
}

// DerivedDef is a derived state and its compiled expression.
type DerivedDef struct {
	Name string
	Expr *Expr
}

// EventDef is a latch event: a message on Topic whose Field equals Equals.
type EventDef struct {
	Name   string
	Topic  string
	Field  string
	Equals string
}

// TransitionDef is one ordered transition of a latch; the first match wins.
type TransitionDef struct {
	// On is the name of a declared event of the latch.
	On   string
	From []string
	// When is nil when the transition has no condition.
	When *Expr
	To   string
}

// LatchDef is a declared latch.
type LatchDef struct {
	Name    string
	Values  []string
	Initial string
	// ResetAfter is 0 when the latch never resets.
	ResetAfter  time.Duration
	Events      []EventDef
	Transitions []TransitionDef
}

// StateDef is one state of a state output.
type StateDef struct {
	Name string
	// Values holds each value of the payload by key: a string, a bool or a
	// float64.
	Values map[string]any
	// Payload is the JSON object sent for this state, with its keys in
	// alphabetical order. It is encoded once, at load.
	Payload []byte
}

// PolicyDef is one output policy: when When is true the output takes State.
type PolicyDef struct {
	Name string
	When *Expr
	// State is the name of a state of the output.
	State string
}

// OutputDef is a declared output: a state output, commanded one of its states
// by its policies, or a value output, which publishes a number.
type OutputDef struct {
	Name  string
	Topic string
	// States are the states of a state output, in declaration order.
	States []StateDef
	// Default is the name of a state.
	Default string
	// MinOn and MinOff are 0 when unset, and always unless the states are ON
	// and OFF.
	MinOn  time.Duration
	MinOff time.Duration
	// Observed names the input that reports the actuator's state, or is
	// empty. Its field is a key of every state.
	Observed string
	Policies []PolicyDef
	// Value names the number input or derived state a value output publishes.
	// It is empty for a state output; when it is set, States, Default, MinOn,
	// MinOff, Observed and Policies are unset.
	Value string
	// Field is the JSON key of the payload of a value output.
	Field string
	// Refresh is how long after a publication a value output sends its value
	// again; 0 when unset.
	Refresh time.Duration
}

// state returns the state of the given name.
func (o OutputDef) state(name string) (StateDef, bool) {
	for _, s := range o.States {
		if s.Name == name {
			return s, true
		}
	}
	return StateDef{}, false
}

// Compiled is the immutable rule model produced by rules.Load (AD-6). Its
// fields are unexported and its accessors return copies, so no holder can
// change what another one reads. The compiled expressions are immutable
// themselves and are shared.
type Compiled struct {
	inputs  []InputDef
	derived []DerivedDef
	latches []LatchDef
	outputs []OutputDef

	zone        *time.Location
	coordinates *Coordinates
}

// NewCompiled builds a model from definitions that rules has validated. Inputs,
// latches and outputs are in declaration order; derived states are in
// dependency order. zone is the effective time zone and coordinates the
// location, nil when the operator set none. It copies its arguments.
func NewCompiled(inputs []InputDef, derived []DerivedDef, latches []LatchDef, outputs []OutputDef,
	zone *time.Location, coordinates *Coordinates) *Compiled {
	var coords *Coordinates
	if coordinates != nil {
		cp := *coordinates
		coords = &cp
	}
	return &Compiled{
		zone:        zone,
		coordinates: coords,
		inputs:      cloneInputs(inputs),
		derived:     slices.Clone(derived),
		latches:     cloneLatches(latches),
		outputs:     cloneOutputs(outputs),
	}
}

// Inputs returns the inputs in declaration order.
func (c *Compiled) Inputs() []InputDef { return cloneInputs(c.inputs) }

// Derived returns the derived states in dependency order: each one only reads
// inputs, latches and derived states that come before it.
func (c *Compiled) Derived() []DerivedDef { return slices.Clone(c.derived) }

// Latches returns the latches in declaration order.
func (c *Compiled) Latches() []LatchDef { return cloneLatches(c.latches) }

// Outputs returns the outputs in declaration order.
func (c *Compiled) Outputs() []OutputDef { return cloneOutputs(c.outputs) }

// Schema returns the names a derived or policy expression may read: inputs,
// derived states and latches. A latch transition condition also reads
// StateAge, which this schema leaves out.
func (c *Compiled) Schema() Schema {
	s := make(Schema, len(c.inputs)+len(c.derived)+len(c.latches))
	for _, in := range c.inputs {
		s[in.Name] = Item{Kind: in.Kind, Values: slices.Clone(in.Values)}
	}
	for _, l := range c.latches {
		s[l.Name] = Item{Kind: KindString, Values: slices.Clone(l.Values)}
	}
	for _, d := range c.derived {
		s[d.Name] = Item{Kind: d.Expr.Kind}
	}
	return s
}

func cloneInputs(in []InputDef) []InputDef {
	out := slices.Clone(in)
	for i := range out {
		out[i].Values = slices.Clone(out[i].Values)
	}
	return out
}

func cloneLatches(in []LatchDef) []LatchDef {
	out := slices.Clone(in)
	for i := range out {
		l := &out[i]
		l.Values = slices.Clone(l.Values)
		l.Events = slices.Clone(l.Events)
		l.Transitions = slices.Clone(l.Transitions)
		for j := range l.Transitions {
			l.Transitions[j].From = slices.Clone(l.Transitions[j].From)
		}
	}
	return out
}

func cloneOutputs(in []OutputDef) []OutputDef {
	out := slices.Clone(in)
	for i := range out {
		out[i].Policies = slices.Clone(out[i].Policies)
		out[i].States = slices.Clone(out[i].States)
		for j := range out[i].States {
			s := &out[i].States[j]
			s.Values = maps.Clone(s.Values)
			s.Payload = slices.Clone(s.Payload)
		}
	}
	return out
}

// Zone returns the effective time zone, nil when none was given.
func (c *Compiled) Zone() *time.Location { return c.zone }

// Coordinates returns a copy of the configured location, nil when none was
// set.
func (c *Compiled) Coordinates() *Coordinates {
	if c.coordinates == nil {
		return nil
	}
	cp := *c.coordinates
	return &cp
}

// SinceKeys returns the since(name, value) pairs used by any expression of
// the model, sorted by name then value and deduplicated.
func (c *Compiled) SinceKeys() []SinceKey {
	set := map[SinceKey]bool{}
	add := func(e *Expr) {
		if e == nil {
			return
		}
		for _, k := range e.Since {
			set[k] = true
		}
	}
	for _, d := range c.derived {
		add(d.Expr)
	}
	for _, l := range c.latches {
		for _, t := range l.Transitions {
			add(t.When)
		}
	}
	for _, o := range c.outputs {
		for _, p := range o.Policies {
			add(p.When)
		}
	}
	keys := make([]SinceKey, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareSinceKeys)
	return keys
}

// compareSinceKeys orders since pairs by name, then by value.
func compareSinceKeys(a, b SinceKey) int {
	if a.Name != b.Name {
		return strings.Compare(a.Name, b.Name)
	}
	return strings.Compare(fmt.Sprint(a.Value), fmt.Sprint(b.Value))
}
