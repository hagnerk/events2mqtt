package rules

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

var nameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// keywords are the expr keywords a name may not take.
var keywords = []string{"not", "and", "or", "in", "matches", "contains", "startsWith", "endsWith", "true", "false", "nil", "let", "if"}

// origin says where a name was first defined.
type origin struct {
	kind string
	file int
	line int
}

// scope tells which names an expression may read.
type scope int

const (
	// scopeValue is a derived expression or a policy condition: inputs,
	// latches and derived states.
	scopeValue scope = iota
	// scopeLatch is a latch transition condition: inputs, latches and
	// state_age.
	scopeLatch
)

func (b *builder) itemPath(kind, name string) string { return fmt.Sprintf("%s %q", kind, name) }

// build validates every decoded item and assembles the model. Errors are
// collected in b.errs.
func (b *builder) build() *engine.Compiled {
	b.failed = map[string]bool{}
	b.origins = map[string]origin{}
	b.registerNames()

	inputs, inputMap := b.buildInputs()
	schema := engine.Schema{}
	for _, in := range inputs {
		schema[in.Name] = engine.Item{Kind: in.Kind, Values: in.Values}
	}
	b.checkLatchValues(schema)

	derivedNames := map[string]bool{}
	for _, d := range b.derived {
		if !d.dead {
			derivedNames[d.name] = true
		}
	}
	derived := b.buildDerived(schema, derivedNames)

	latches := b.buildLatches(schema, derivedNames)

	for _, d := range derived {
		schema[d.Name] = engine.Item{Kind: d.Expr.Kind}
	}
	outputs := b.buildOutputs(schema, derivedNames, inputMap)

	if len(b.errs) > 0 {
		return nil
	}
	return engine.NewCompiled(inputs, derived, latches, outputs, b.zone, b.coordinates)
}

// registerNames validates every name and enforces uniqueness across kinds
// and files. The later definition, in file then line order, is the duplicate.
func (b *builder) registerNames() {
	type ref struct {
		h    *head
		kind string
	}
	var all []ref
	for _, x := range b.inputs {
		all = append(all, ref{&x.head, "input"})
	}
	for _, x := range b.derived {
		all = append(all, ref{&x.head, "derived"})
	}
	for _, x := range b.latches {
		all = append(all, ref{&x.head, "latch"})
	}
	for _, x := range b.outputs {
		all = append(all, ref{&x.head, "output"})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].h.file != all[j].h.file {
			return all[i].h.file < all[j].h.file
		}
		return all[i].h.line < all[j].h.line
	})
	for _, r := range all {
		h := r.h
		path := b.itemPath(r.kind, h.name)
		if msg := nameProblem(h.name); msg != "" {
			b.errorf(h.file, h.line, path, "%s", msg)
			h.dead = true
			b.failed[h.name] = true
			continue
		}
		if first, ok := b.origins[h.name]; ok {
			b.errorf(h.file, h.line, path, "duplicate name %q: already defined as %s at %s:%d", h.name, first.kind, b.files[first.file], first.line)
			h.dead = true
			continue
		}
		b.origins[h.name] = origin{kind: r.kind, file: h.file, line: h.line}
	}
}

func nameProblem(name string) string {
	switch {
	case !nameRE.MatchString(name):
		return fmt.Sprintf("invalid name %q: it must match [A-Za-z_][A-Za-z0-9_]*", name)
	case engine.IsFunctionName(name):
		return fmt.Sprintf("invalid name %q: it is an expression function", name)
	case name == engine.StateAge:
		return fmt.Sprintf("invalid name %q: it is reserved for latch transition conditions", name)
	case slices.Contains(keywords, name):
		return fmt.Sprintf("invalid name %q: it is an expression keyword", name)
	}
	return ""
}

// required reports a missing or empty key and returns whether s is usable.
func (b *builder) required(h head, path string, s scalar, key string) bool {
	switch {
	case !s.set:
		b.errorf(h.file, h.line, path, "missing key %q", key)
	case strings.TrimSpace(s.v) == "":
		b.errorf(h.file, s.line, path, "key %q must not be empty", key)
	default:
		return true
	}
	return false
}

// topic reports a missing, empty or wildcard topic.
func (b *builder) topic(h head, path string, s scalar) bool {
	if !b.required(h, path, s, "topic") {
		return false
	}
	if strings.ContainsAny(s.v, "+#") {
		b.errorf(h.file, s.line, path, "key \"topic\": wildcards + and # are not allowed in %q", s.v)
		return false
	}
	return true
}

// valueList checks a list of unique, non-empty strings.
func (b *builder) valueList(h head, path, key string, l list) bool {
	ok := true
	if len(l.items) == 0 {
		b.errorf(h.file, l.line, path, "key %q must not be empty", key)
		return false
	}
	seen := map[string]bool{}
	for _, it := range l.items {
		switch {
		case strings.TrimSpace(it.v) == "":
			b.errorf(h.file, it.line, path, "key %q: values must not be empty", key)
			ok = false
		case seen[it.v]:
			b.errorf(h.file, it.line, path, "key %q: duplicate value %q", key, it.v)
			ok = false
		}
		seen[it.v] = true
	}
	return ok
}

// duration reads an optional positive Go duration.
func (b *builder) duration(h head, path, key string, s scalar) (time.Duration, bool) {
	if !s.set {
		return 0, true
	}
	d, err := time.ParseDuration(strings.TrimSpace(s.v))
	switch {
	case err != nil:
		b.errorf(h.file, s.line, path, "key %q: %q is not a Go duration such as 30s or 5m", key, s.v)
	case d <= 0:
		b.errorf(h.file, s.line, path, "key %q must be greater than 0", key)
	default:
		return d, true
	}
	return 0, false
}

func (b *builder) buildInputs() ([]engine.InputDef, map[string]engine.InputDef) {
	var out []engine.InputDef
	byName := map[string]engine.InputDef{}
	for _, in := range b.inputs {
		if in.dead {
			continue
		}
		if in.bad {
			b.failed[in.name] = true
			continue
		}
		path := b.itemPath("input", in.name)
		ok := b.topic(in.head, path, in.topic)
		ok = b.required(in.head, path, in.field, "field") && ok
		def := engine.InputDef{Name: in.name, Topic: in.topic.v, Field: in.field.v}
		if b.required(in.head, path, in.typ, "type") {
			switch in.typ.v {
			case "bool":
				def.Kind = engine.KindBool
			case "number":
				def.Kind = engine.KindNumber
			case "string":
				def.Kind = engine.KindString
			default:
				b.errorf(in.file, in.typ.line, path, "key \"type\": %q is not bool, number or string", in.typ.v)
				ok = false
			}
		} else {
			ok = false
		}
		if in.values.set {
			switch {
			case def.Kind != engine.KindString && in.typ.set && ok:
				b.errorf(in.file, in.values.line, path, "key \"values\" is only allowed for a string input")
				ok = false
			default:
				ok = b.valueList(in.head, path, "values", in.values) && ok
				def.Values = in.values.values()
			}
		}
		if !ok {
			b.failed[in.name] = true
			continue
		}
		out = append(out, def)
		byName[in.name] = def
	}
	return out, byName
}

// checkLatchValues adds the valid latches to the schema, as string items.
func (b *builder) checkLatchValues(schema engine.Schema) {
	for _, l := range b.latches {
		if l.dead {
			continue
		}
		path := b.itemPath("latch", l.name)
		if l.bad || !l.values.set {
			if !l.bad {
				b.errorf(l.file, l.line, path, "missing key \"values\"")
			}
			b.failed[l.name] = true
			continue
		}
		l.valuesOK = b.valueList(l.head, path, "values", l.values)
		if !l.valuesOK {
			b.failed[l.name] = true
			continue
		}
		schema[l.name] = engine.Item{Kind: engine.KindString, Values: l.values.values()}
	}
}

// compile compiles one expression of an item. It returns nil, after reporting
// the problems, when the expression is unusable, and nil silently when it
// reads a name that already failed.
func (b *builder) compile(h head, path, key string, s scalar, schema engine.Schema, sc scope, derivedNames map[string]bool) *engine.Expr {
	if !b.required(h, path, s, key) {
		return nil
	}
	refs := engine.References(s.v)
	ok := true
	for _, r := range refs {
		switch {
		case r == engine.StateAge && sc != scopeLatch:
			b.errorf(h.file, s.line, path, "%s is only available in latch transition conditions", engine.StateAge)
			ok = false
		case sc == scopeLatch && derivedNames[r]:
			b.errorf(h.file, s.line, path, "a latch condition cannot read the derived state %q: it sees inputs, latches and %s only", r, engine.StateAge)
			ok = false
		}
	}
	if !ok {
		return nil
	}
	for _, r := range refs {
		if b.failed[r] {
			return nil
		}
	}
	e, err := engine.CompileExpr(s.v, schema)
	if err != nil {
		var ce engine.CompileErrors
		if errors.As(err, &ce) {
			for _, x := range ce {
				b.errorf(h.file, s.line, path, "%s (expression %d:%d)", x.Message, x.Line, x.Column)
			}
		} else {
			b.errorf(h.file, s.line, path, "%v", err)
		}
		return nil
	}
	if e.UsesSun && b.coordinates == nil {
		b.errorf(h.file, s.line, path, "sun_below_horizon() needs coordinates: set EVENTS2MQTT_LATITUDE and EVENTS2MQTT_LONGITUDE")
		return nil
	}
	failed := false
	seen := map[string]bool{}
	for _, bound := range e.ClockBounds {
		if seen[bound] {
			continue
		}
		seen[bound] = true
		if tr, ok := engine.FindClockTransition(b.zone, bound); ok {
			b.errorf(h.file, s.line, path, "time_between() bound %q falls in a daylight saving time transition hour of %s (%s): use a bound outside it", bound, b.zone, tr)
			failed = true
		}
	}
	if failed {
		return nil
	}
	return e
}

// boolExpr compiles a condition, which must be a bool.
func (b *builder) boolExpr(h head, path, key string, s scalar, schema engine.Schema, sc scope, derivedNames map[string]bool) *engine.Expr {
	e := b.compile(h, path, key, s, schema, sc, derivedNames)
	if e != nil && e.Kind != engine.KindBool {
		b.errorf(h.file, s.line, path, "key %q must be a bool expression, found %s", key, e.Kind)
		return nil
	}
	return e
}

// buildDerived orders the derived states by dependency, reports cycles and
// compiles them in that order. It adds nothing to schema; the caller does.
func (b *builder) buildDerived(base engine.Schema, derivedNames map[string]bool) []engine.DerivedDef {
	var nodes []*rawDerived
	for _, d := range b.derived {
		if d.dead {
			continue
		}
		if d.bad {
			b.failed[d.name] = true
			continue
		}
		nodes = append(nodes, d)
	}
	deps := map[string][]string{}
	for _, d := range nodes {
		for _, r := range engine.References(d.expr.v) {
			if derivedNames[r] {
				deps[d.name] = append(deps[d.name], r)
			}
		}
	}

	// Kahn's algorithm, always taking the first ready item in declaration
	// order.
	var order []*rawDerived
	done := map[string]bool{}
	for progress := true; progress; {
		progress = false
		for _, d := range nodes {
			if done[d.name] {
				continue
			}
			ready := true
			for _, dep := range deps[d.name] {
				ready = ready && done[dep]
			}
			if ready {
				done[d.name] = true
				order = append(order, d)
				progress = true
				break
			}
		}
	}
	var rest []*rawDerived
	for _, d := range nodes {
		if !done[d.name] {
			rest = append(rest, d)
			b.failed[d.name] = true
		}
	}
	b.reportCycles(rest, deps)

	schema := maps(base)
	var out []engine.DerivedDef
	for _, d := range order {
		path := b.itemPath("derived", d.name)
		e := b.compile(d.head, path, "expression", d.expr, schema, scopeValue, derivedNames)
		if e != nil && e.Kind == engine.KindDuration {
			b.errorf(d.file, d.expr.line, path, "a derived state must be a bool, number or string, found %s", e.Kind)
			e = nil
		}
		if e == nil {
			b.failed[d.name] = true
			continue
		}
		schema[d.name] = engine.Item{Kind: e.Kind}
		out = append(out, engine.DerivedDef{Name: d.name, Expr: e})
	}
	return out
}

func maps(s engine.Schema) engine.Schema {
	out := make(engine.Schema, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// reportCycles reports each dependency cycle among the items that could not
// be ordered, once per cycle (a strongly connected component).
func (b *builder) reportCycles(rest []*rawDerived, deps map[string][]string) {
	inRest := map[string]*rawDerived{}
	for _, d := range rest {
		inRest[d.name] = d
	}
	index := map[string]int{}
	low := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	counter := 0
	var visit func(name string)
	visit = func(name string) {
		index[name], low[name] = counter, counter
		counter++
		stack = append(stack, name)
		onStack[name] = true
		for _, dep := range deps[name] {
			if _, ok := inRest[dep]; !ok {
				continue
			}
			if _, seen := index[dep]; !seen {
				visit(dep)
				low[name] = min(low[name], low[dep])
			} else if onStack[dep] {
				low[name] = min(low[name], index[dep])
			}
		}
		if low[name] != index[name] {
			return
		}
		var members []string
		for {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[top] = false
			members = append(members, top)
			if top == name {
				break
			}
		}
		if len(members) == 1 && !slices.Contains(deps[name], name) {
			return
		}
		// Members in declaration order.
		var decl []*rawDerived
		for _, d := range rest {
			if slices.Contains(members, d.name) {
				decl = append(decl, d)
			}
		}
		first := decl[0]
		path := b.itemPath("derived", first.name)
		if len(decl) == 1 {
			b.errorf(first.file, first.line, path, "dependency cycle: %q reads itself", first.name)
			return
		}
		names := make([]string, len(decl))
		for i, d := range decl {
			names[i] = d.name
		}
		b.errorf(first.file, first.line, path, "dependency cycle between derived states: %s", strings.Join(names, ", "))
	}
	for _, d := range rest {
		if _, seen := index[d.name]; !seen {
			visit(d.name)
		}
	}
}

func (b *builder) buildLatches(base engine.Schema, derivedNames map[string]bool) []engine.LatchDef {
	schema := maps(base)
	schema[engine.StateAge] = engine.Item{Kind: engine.KindDuration}
	var out []engine.LatchDef
	for _, l := range b.latches {
		if l.dead || l.bad || !l.valuesOK {
			continue
		}
		path := b.itemPath("latch", l.name)
		def := engine.LatchDef{Name: l.name, Values: l.values.values()}
		ok := true

		if b.required(l.head, path, l.initial, "initial") {
			if slices.Contains(def.Values, l.initial.v) {
				def.Initial = l.initial.v
			} else {
				b.errorf(l.file, l.initial.line, path, "key \"initial\": %q is not one of the values (%s)", l.initial.v, strings.Join(def.Values, ", "))
				ok = false
			}
		} else {
			ok = false
		}
		d, dok := b.duration(l.head, path, "reset_after", l.resetAfter)
		def.ResetAfter = d
		ok = ok && dok

		events := map[string]bool{}
		for _, ev := range l.events {
			epath := fmt.Sprintf("latch %q, event %q", l.name, ev.name)
			eok := b.topic(ev.head, epath, ev.topic)
			eok = b.required(ev.head, epath, ev.field, "field") && eok
			eok = b.required(ev.head, epath, ev.equals, "equals") && eok
			ok = ok && eok
			events[ev.name] = true
			def.Events = append(def.Events, engine.EventDef{Name: ev.name, Topic: ev.topic.v, Field: ev.field.v, Equals: ev.equals.v})
		}

		for i, tr := range l.transitions {
			tpath := fmt.Sprintf("latch %q, transition %d", l.name, i+1)
			h := head{file: l.file, line: tr.line}
			t := engine.TransitionDef{On: tr.on.v, To: tr.to.v}
			tok := true
			if b.required(h, tpath, tr.on, "on") {
				if !events[tr.on.v] {
					b.errorf(l.file, tr.on.line, tpath, "key \"on\": %q is not an event of this latch", tr.on.v)
					tok = false
				}
			} else {
				tok = false
			}
			if !tr.from.set {
				b.errorf(l.file, tr.line, tpath, "missing key \"from\"")
				tok = false
			} else if !b.valueList(h, tpath, "from", tr.from) {
				tok = false
			} else {
				for _, it := range tr.from.items {
					if !slices.Contains(def.Values, it.v) {
						b.errorf(l.file, it.line, tpath, "key \"from\": %q is not one of the values (%s)", it.v, strings.Join(def.Values, ", "))
						tok = false
					}
				}
				t.From = tr.from.values()
			}
			if b.required(h, tpath, tr.to, "to") {
				if !slices.Contains(def.Values, tr.to.v) {
					b.errorf(l.file, tr.to.line, tpath, "key \"to\": %q is not one of the values (%s)", tr.to.v, strings.Join(def.Values, ", "))
					tok = false
				}
			} else {
				tok = false
			}
			if tr.when.set {
				t.When = b.boolExpr(h, tpath, "when", tr.when, schema, scopeLatch, derivedNames)
				if t.When == nil {
					tok = false
				}
			}
			ok = ok && tok
			def.Transitions = append(def.Transitions, t)
		}
		if !ok {
			b.failed[l.name] = true
			continue
		}
		out = append(out, def)
	}
	return out
}

func (b *builder) buildOutputs(schema engine.Schema, derivedNames map[string]bool, inputs map[string]engine.InputDef) []engine.OutputDef {
	var out []engine.OutputDef
	for _, o := range b.outputs {
		if o.dead || o.bad {
			continue
		}
		path := b.itemPath("output", o.name)
		if o.value.set {
			if def, ok := b.buildValueOutput(o, path, schema); ok {
				out = append(out, def)
			}
			continue
		}
		def := engine.OutputDef{Name: o.name, Topic: o.topic.v, Default: o.def.v, Observed: o.observed.v}
		ok := b.topic(o.head, path, o.topic)
		for _, k := range []struct {
			key string
			s   scalar
		}{{"field", o.field}, {"refresh", o.refresh}} {
			if k.s.set {
				b.errorf(o.file, k.s.line, path, "key %q is only allowed with \"value\"", k.key)
				ok = false
			}
		}
		states, sok := b.buildStates(o, path)
		def.States = states
		ok = ok && sok
		if b.required(o.head, path, o.def, "default") {
			ok = b.checkStateName(o, path, "default", o.def) && ok
		} else {
			ok = false
		}
		ok = b.checkHoldStates(o, path) && ok
		var dok bool
		def.MinOn, dok = b.duration(o.head, path, "min_on", o.minOn)
		ok = ok && dok
		def.MinOff, dok = b.duration(o.head, path, "min_off", o.minOff)
		ok = ok && dok
		if o.observed.set {
			ok = b.checkObserved(o, path, inputs) && ok
		}

		names := map[string]bool{}
		for i, p := range o.policies {
			label := fmt.Sprintf("policy %d", i+1)
			if p.name.v != "" {
				label = fmt.Sprintf("policy %q", p.name.v)
			}
			ppath := fmt.Sprintf("output %q, %s", o.name, label)
			h := head{file: o.file, line: p.line}
			pok := b.required(h, ppath, p.name, "name")
			if pok {
				if names[p.name.v] {
					b.errorf(o.file, p.name.line, ppath, "duplicate policy name %q", p.name.v)
					pok = false
				}
				names[p.name.v] = true
			}
			if b.required(h, ppath, p.state, "state") {
				pok = b.checkStateName(o, ppath, "state", p.state) && pok
			} else {
				pok = false
			}
			when := b.boolExpr(h, ppath, "when", p.when, schema, scopeValue, derivedNames)
			if when == nil {
				pok = false
			}
			ok = ok && pok
			def.Policies = append(def.Policies, engine.PolicyDef{Name: p.name.v, When: when, State: p.state.v})
		}
		if ok {
			out = append(out, def)
		}
	}
	return out
}

// buildStates validates the states of a state output, in declaration order.
func (b *builder) buildStates(o *rawOutput, path string) ([]engine.StateDef, bool) {
	s := o.states
	switch {
	case !s.set:
		b.errorf(o.file, o.line, path, "missing key \"states\"")
		return nil, false
	case !s.mapping:
		return nil, false
	}
	ok := !s.bad
	if len(s.items) < 2 {
		b.errorf(o.file, s.line, path, "key \"states\" needs at least two states")
		ok = false
	}
	var out []engine.StateDef
	for _, st := range s.items {
		name := st.name.v
		msg := nameProblem(name)
		if name == noState {
			msg = fmt.Sprintf("invalid name %q: it is reserved for an output with no command yet", name)
		}
		if msg != "" {
			b.errorf(o.file, st.name.line, path, "key \"states\": %s", msg)
			ok = false
		}
		out = append(out, engine.StateDef{Name: name, Values: st.values, Payload: st.payload})
	}
	return out, ok
}

// stateNames lists the names written under states, valid or not.
func stateNames(o *rawOutput) []string {
	names := make([]string, len(o.states.items))
	for i, st := range o.states.items {
		names[i] = st.name.v
	}
	return names
}

// checkStateName checks that s names a declared state. It says nothing when
// states is missing or is not a mapping: that is already reported.
func (b *builder) checkStateName(o *rawOutput, path, key string, s scalar) bool {
	names := stateNames(o)
	if !o.states.mapping || slices.Contains(names, s.v) {
		return true
	}
	b.errorf(o.file, s.line, path, "key %q: %q is not a declared state (%s)", key, s.v, strings.Join(names, ", "))
	return false
}

// checkHoldStates refuses min_on and min_off unless the states are exactly ON
// and OFF, the ones they are defined for.
func (b *builder) checkHoldStates(o *rawOutput, path string) bool {
	names := stateNames(o)
	slices.Sort(names)
	if !o.states.mapping || slices.Equal(names, []string{"OFF", "ON"}) {
		return true
	}
	ok := true
	for _, k := range []struct {
		key string
		s   scalar
	}{{"min_on", o.minOn}, {"min_off", o.minOff}} {
		if k.s.set {
			b.errorf(o.file, k.s.line, path, "key %q is only allowed when the states are exactly ON and OFF", k.key)
			ok = false
		}
	}
	return ok
}

// noState is what explain and status show before the first command, so no
// state may take this name.
const noState = "none"

// minRefresh is longer than a full retry cycle of a command, so that a refresh
// does not restart the count before the final error is reached.
const minRefresh = time.Minute

// buildValueOutput validates an output that publishes a number.
func (b *builder) buildValueOutput(o *rawOutput, path string, schema engine.Schema) (engine.OutputDef, bool) {
	def := engine.OutputDef{Name: o.name, Topic: o.topic.v, Value: o.value.v, Field: o.field.v}
	ok := b.topic(o.head, path, o.topic)
	ok = b.required(o.head, path, o.field, "field") && ok
	for _, k := range []struct {
		key string
		s   scalar
	}{{"states", scalar{line: o.states.line, set: o.states.set}}, {"default", o.def}, {"policies", o.policiesKey}, {"min_on", o.minOn}, {"min_off", o.minOff}, {"observed", o.observed}} {
		if k.s.set {
			b.errorf(o.file, k.s.line, path, "key %q is not allowed with \"value\"", k.key)
			ok = false
		}
	}
	d, dok := b.duration(o.head, path, "refresh", o.refresh)
	if dok && o.refresh.set && d < minRefresh {
		b.errorf(o.file, o.refresh.line, path, "key \"refresh\" must be at least 1m")
		dok = false
	}
	def.Refresh = d
	ok = b.checkValue(o, path, schema) && ok && dok
	return def, ok
}

// checkValue checks that value is the bare name of a number input or of a
// numeric derived state.
func (b *builder) checkValue(o *rawOutput, path string, schema engine.Schema) bool {
	if !b.required(o.head, path, o.value, "value") {
		return false
	}
	name := o.value.v
	item, known := schema[name]
	switch kind := b.origins[name].kind; {
	case !nameRE.MatchString(name):
		b.errorf(o.file, o.value.line, path, "key \"value\": %q is not a name: give an input or a derived state, not an expression", name)
	case b.failed[name]:
		// The cause is already reported.
	case kind == "latch":
		b.errorf(o.file, o.value.line, path, "key \"value\": %q is a latch, not an input or a derived state", name)
	case kind == "output":
		b.errorf(o.file, o.value.line, path, "key \"value\": %q is an output, not an input or a derived state", name)
	case !known:
		b.errorf(o.file, o.value.line, path, "key \"value\": %q is not a declared input or derived state", name)
	case item.Kind != engine.KindNumber:
		b.errorf(o.file, o.value.line, path, "key \"value\": %q must be a number, found %s", name, item.Kind)
	default:
		return true
	}
	return false
}

// checkObserved checks that the reports of the input named by observed can be
// compared with the states: the input is a string or a bool, the key named like
// its field is in every state, with the input's type and values that are not
// all equal, and the declared values of the input include them all.
func (b *builder) checkObserved(o *rawOutput, path string, inputs map[string]engine.InputDef) bool {
	name := o.observed.v
	in, found := inputs[name]
	switch {
	case !found && b.failed[name]:
		return false
	case !found:
		b.errorf(o.file, o.observed.line, path, "key \"observed\": %q is not a declared input", name)
		return false
	case in.Kind == engine.KindNumber:
		// A device that rounds the number would never report the one commanded,
		// and would be sent the command again on every report.
		b.errorf(o.file, o.observed.line, path, "key \"observed\": input %q must be a string or a bool, found %s", name, in.Kind)
		return false
	}
	ok := true
	report := func(line int, format string, args ...any) {
		b.errorf(o.file, line, path, "key \"observed\": "+format, args...)
		ok = false
	}
	// A state that could not be decoded is already reported and left out; the
	// values are only compared with each other when none is.
	var values []any
	complete := true
	for _, st := range o.states.items {
		if st.bad {
			complete = false
			continue
		}
		value, has := st.values[in.Field]
		switch {
		case !has:
			report(st.name.line, "state %q has no key %q, the field of input %q", st.name.v, in.Field, name)
			complete = false
		case valueKind(value) != in.Kind:
			report(st.name.line, "state %q: key %q is a %s, but input %q is a %s", st.name.v, in.Field, valueKind(value), name, in.Kind)
			complete = false
		default:
			values = append(values, value)
			if s, isString := value.(string); isString && len(in.Values) > 0 && !slices.Contains(in.Values, s) {
				report(st.name.line, "state %q: %q is not one of the values of input %q (%s)", st.name.v, s, name, strings.Join(in.Values, ", "))
			}
		}
	}
	// A state dropped at decoding, such as a duplicate, may be the one that
	// differs.
	if complete && !o.states.bad && len(values) > 1 && !slices.ContainsFunc(values, func(v any) bool { return v != values[0] }) {
		report(o.observed.line, "every state has the same %q, so input %q cannot tell them apart", in.Field, name)
	}
	return ok
}

// valueKind is the kind of a payload value.
func valueKind(v any) engine.Kind {
	switch v.(type) {
	case bool:
		return engine.KindBool
	case float64:
		return engine.KindNumber
	}
	return engine.KindString
}
