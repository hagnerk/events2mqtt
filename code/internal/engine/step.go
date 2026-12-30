package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"
)

// Trigger is what makes the engine take a Step. It is sealed: Message,
// Deadline, Reconnect and Inspect are the only implementations.
type Trigger interface {
	trigger()
}

// Message is an MQTT message, forwarded unchanged by the adapter.
type Message struct {
	Topic    string
	Payload  []byte
	Retained bool
}

// Deadline fires when a reported deadline is reached.
type Deadline struct{}

// Reconnect fires after (re)connecting: every output is published again. A
// value output without a value publishes once the value is available.
type Reconnect struct{}

// Inspect evaluates everything without changing or publishing anything.
type Inspect struct{}

func (Message) trigger()   {}
func (Deadline) trigger()  {}
func (Reconnect) trigger() {}
func (Inspect) trigger()   {}

// Publication is a command to send to an output's topic.
type Publication struct {
	Output string
	Topic  string
	// State is the name of the state, or the number sent by a value output.
	State string
	// Payload is the JSON object of the state; for a value output it has the
	// single key of the output's field.
	Payload []byte
	// Reason is "changed", "observed", "reconnect" or "refresh".
	Reason string
}

// Result is what a Step reports besides the new State.
type Result struct {
	// Desired is the desired state of every output, by name; for a value
	// output, its number, or "nil" when it has none.
	Desired      map[string]string
	Publications []Publication
	// StateChanged is true when the persisted view of the state changed.
	StateChanged bool
	// Deadline is the earliest instant the result may change; zero means none.
	Deadline time.Time
	// Traces holds one trace per output, in declaration order.
	Traces []Trace
	// Derived holds the value of every derived state; nil if it could not be
	// evaluated.
	Derived map[string]any
	// Latches holds the value of every latch after expiry and after the
	// message of this Step, with its changed_at (zero if it never changed).
	// Under Inspect it is what a Step would see, although the returned state
	// stays untouched.
	Latches  map[string]Entry
	Warnings []Warning
}

// Step is the single entry point of the engine (AD-1): it applies trigger at
// instant now to state and returns the new state and the result. It never
// modifies anything reachable from its arguments.
func Step(c *Compiled, state State, now time.Time, trigger Trigger) (State, Result) {
	_, inspect := trigger.(Inspect)
	work := state.clone()
	work.ensure()
	res := Result{
		Desired: map[string]string{},
		Derived: map[string]any{},
		Latches: map[string]Entry{},
	}
	warn := func(item, format string, args ...any) {
		res.Warnings = append(res.Warnings, Warning{Item: item, Message: fmt.Sprintf(format, args...)})
	}

	// Values before this Step, for the since tracking.
	prevInputs := map[string]any{}
	for name, e := range work.inputs {
		prevInputs[name] = e.Value
	}
	prevLatches := map[string]any{}
	for _, l := range c.latches {
		prevLatches[l.Name] = latchValue(work, l)
	}

	// One context per Step collects the earliest deadline (AD-4); the latch
	// conditions evaluate in contexts of their own whose reports are discarded.
	ctx := &EvalContext{Now: now, Zone: c.zone, Coordinates: c.coordinates}

	// 1. Latch expiry.
	expireLatches(c, &work, now)

	// 2. The message: inputs first, then latch events.
	reported := map[string]bool{}
	if msg, ok := trigger.(Message); ok {
		applyMessage(c, &work, msg, now, reported, warn)
		if !msg.Retained {
			applyLatchEvents(c, &work, msg, now, warn)
		}
	}

	for _, l := range c.latches {
		res.Latches[l.Name] = Entry{Value: latchValue(work, l), ChangedAt: work.latches[l.Name].ChangedAt}
		if e := work.latches[l.Name]; l.ResetAfter > 0 && !e.ChangedAt.IsZero() && latchValue(work, l) != l.Initial {
			ctx.report(e.ChangedAt.Add(l.ResetAfter))
		}
	}

	vars := map[string]any{}
	for _, in := range c.inputs {
		vars[in.Name] = work.inputs[in.Name].Value
	}
	for _, l := range c.latches {
		vars[l.Name] = latchValue(work, l)
	}
	keys := c.SinceKeys()
	track := func(name string, value, prev any, at time.Time) {
		for _, k := range keys {
			if k.Name != name {
				continue
			}
			switch {
			case value != nil && value == k.Value:
				delete(work.since, k)
			case prev != nil && prev == k.Value:
				work.since[k] = at
			}
		}
	}
	for _, in := range c.inputs {
		track(in.Name, vars[in.Name], prevInputs[in.Name], work.inputs[in.Name].ChangedAt)
	}
	for _, l := range c.latches {
		track(l.Name, vars[l.Name], prevLatches[l.Name], work.latches[l.Name].ChangedAt)
	}

	// 3. Derived states.
	ctx.Vars = vars
	ctx.Stopped = work.since
	for _, d := range c.derived {
		out, err := d.Expr.Eval(ctx)
		if err != nil {
			warn(d.Name, "cannot evaluate %q: %v", d.Expr.Source, err)
			out = nil
		}
		if f, ok := toFloat(out); ok {
			out = f
		}
		vars[d.Name] = out
		res.Derived[d.Name] = out
		track(d.Name, out, state.derived[d.Name], now)
		work.derived[d.Name] = out
	}

	// 4 and 5. Outputs and publications.
	// observed compares the key of a state named like the input's field.
	fields := map[string]string{}
	for _, in := range c.inputs {
		fields[in.Name] = in.Field
	}
	_, reconnect := trigger.(Reconnect)
	for _, o := range c.outputs {
		cur := work.outputs[o.Name]
		if o.Value != "" {
			v, ok := vars[o.Value].(float64)
			if ok && !isFinite(v) {
				warn(o.Name, "nothing to publish: %q is not finite (%v)", o.Value, v)
				ok = false
			}
			tr := Trace{Output: o.Name, Value: o.Value, Desired: "nil", Current: "none"}
			if cur.hasNumber {
				tr.Current = formatNumber(cur.number)
			}
			if ok {
				tr.Desired = formatNumber(v)
			}
			res.Traces = append(res.Traces, tr)
			res.Desired[o.Name] = tr.Desired
			if inspect {
				continue
			}
			// Without a value nothing is sent and the last one is kept; the
			// publication of a reconnection is then owed.
			if !ok {
				if reconnect {
					cur.owed = true
					work.outputs[o.Name] = cur
				}
				continue
			}
			reason := ""
			switch {
			case !cur.hasNumber || v != cur.number:
				reason = "changed"
			case reconnect || cur.owed:
				reason = "reconnect"
			// publishedAt is zero until this process has published once.
			case o.Refresh > 0 && !cur.publishedAt.IsZero() && !now.Before(cur.publishedAt.Add(o.Refresh)):
				reason = "refresh"
			}
			next := cur
			if reason != "" {
				next.publishedAt = now
				next.owed = false
			}
			if o.Refresh > 0 && !next.publishedAt.IsZero() {
				ctx.report(next.publishedAt.Add(o.Refresh))
			}
			if reason == "" {
				continue
			}
			if reason == "changed" {
				next.number, next.hasNumber = v, true
				next.changedAt = now
			}
			work.outputs[o.Name] = next
			res.Publications = append(res.Publications, Publication{
				Output:  o.Name,
				Topic:   o.Topic,
				State:   formatNumber(next.number),
				Payload: numberPayload(o.Field, next.number),
				Reason:  reason,
			})
			continue
		}
		tr := Trace{Output: o.Name, Current: "none"}
		if cur.commanded != "" {
			tr.Current = cur.commanded
		}
		desired := o.Default
		decided := false
		for _, p := range o.Policies {
			ok, err := p.When.EvalBool(ctx)
			if err != nil {
				warn(o.Name, "policy %q: cannot evaluate %q: %v", p.Name, p.When.Source, err)
				ok = false
			}
			pt := PolicyTrace{Name: p.Name, Expr: p.When.Source, Value: ok}
			switch {
			case decided:
				pt.Ignored = true
			case ok:
				pt.Decides = true
				decided = true
				desired = p.State
			}
			tr.Policies = append(tr.Policies, pt)
		}
		tr.Requested = desired
		if cur.commanded != "" && desired != cur.commanded {
			// AD-8: the minimum duration of the commanded state holds its change.
			held, _ := o.state(cur.commanded)
			if until := cur.changedAt.Add(held.MinDuration); held.MinDuration > 0 && now.Before(until) {
				desired = cur.commanded
				ctx.report(until)
				tr.HeldUntil = until
				if c.zone != nil {
					tr.HeldUntil = until.In(c.zone)
				}
			}
		}
		tr.Desired = desired
		res.Traces = append(res.Traces, tr)
		res.Desired[o.Name] = desired
		if inspect {
			continue
		}
		// An output with no command yet publishes because it differs from
		// desired, so observed is only compared with a commanded state.
		commanded, _ := o.state(cur.commanded)
		reason := ""
		switch {
		case cur.commanded != desired:
			reason = "changed"
		case o.Observed != "" && reported[o.Observed] && work.inputs[o.Observed].Value != commanded.Values[fields[o.Observed]]:
			reason = "observed"
		case reconnect:
			reason = "reconnect"
		}
		if reason == "" {
			continue
		}
		next := cur
		next.publishedAt = now
		// Only a change moves the commanded state; a re-send repeats it.
		if reason == "changed" {
			next.commanded = desired
			next.changedAt = now
		}
		work.outputs[o.Name] = next
		// next.commanded is declared: rules checks default and the policies,
		// and Restore drops any other saved state.
		st, _ := o.state(next.commanded)
		res.Publications = append(res.Publications, Publication{
			Output:  o.Name,
			Topic:   o.Topic,
			State:   next.commanded,
			Payload: slices.Clone(st.Payload),
			Reason:  reason,
		})
	}
	res.Deadline = ctx.next
	if inspect {
		return state.clone(), res
	}
	res.StateChanged = !snapshotsEqual(Export(work), Export(state))
	return work, res
}

func isFinite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// formatNumber renders a number for a trace or a log, without rounding.
func formatNumber(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// numberPayload is {field: f}. f is finite, so it always encodes.
func numberPayload(field string, f float64) []byte {
	b, err := json.Marshal(map[string]float64{field: f})
	if err != nil {
		panic(fmt.Sprintf("engine: cannot encode %v: %v", f, err))
	}
	return b
}

// latchValue returns the value of l, its initial value until it changes.
func latchValue(s State, l LatchDef) any {
	if e, ok := s.latches[l.Name]; ok && e.Value != nil {
		return e.Value
	}
	return l.Initial
}

// expireLatches returns to its initial value every latch whose reset_after has
// elapsed. The new changed_at is the logical expiry instant, not now. A latch
// already at its initial value is left alone.
func expireLatches(c *Compiled, s *State, now time.Time) {
	for _, l := range c.latches {
		e := s.latches[l.Name]
		if l.ResetAfter <= 0 || e.ChangedAt.IsZero() || latchValue(*s, l) == l.Initial {
			continue
		}
		expiry := e.ChangedAt.Add(l.ResetAfter)
		if now.Before(expiry) {
			continue
		}
		s.latches[l.Name] = Entry{Value: l.Initial, ChangedAt: expiry}
	}
}

// applyLatchEvents fires the events matched by a non-retained message. Each
// latch takes at most one transition, the first that fits. Latch values are
// read as they were before the message, so a message never chains two
// latches; the results are written once every latch has been evaluated.
func applyLatchEvents(c *Compiled, s *State, msg Message, now time.Time, warn func(item, format string, args ...any)) {
	var payload map[string]any
	decoded := false
	before := map[string]any{}
	for _, l := range c.latches {
		before[l.Name] = latchValue(*s, l)
	}
	next := map[string]Entry{}
	for _, l := range c.latches {
		fired := map[string]bool{}
		for _, ev := range l.Events {
			if ev.Topic != msg.Topic {
				continue
			}
			if !decoded {
				decoded = true
				if json.Unmarshal(msg.Payload, &payload) != nil {
					payload = nil
				}
			}
			if v, ok := payload[ev.Field].(string); ok && v == ev.Equals {
				fired[ev.Name] = true
			}
		}
		if len(fired) == 0 {
			continue
		}
		cur, _ := before[l.Name].(string)
		age := time.Duration(math.MaxInt64)
		if at := s.latches[l.Name].ChangedAt; !at.IsZero() {
			age = now.Sub(at)
		}
		for _, t := range l.Transitions {
			if !fired[t.On] || !slices.Contains(t.From, cur) {
				continue
			}
			if t.When != nil {
				vars := map[string]any{StateAge: age}
				for _, in := range c.inputs {
					vars[in.Name] = s.inputs[in.Name].Value
				}
				for name, v := range before {
					vars[name] = v
				}
				ok, err := t.When.EvalBool(&EvalContext{
					Vars:        vars,
					Now:         now,
					Zone:        c.zone,
					Coordinates: c.coordinates,
					Stopped:     s.since,
				})
				if err != nil {
					warn(l.Name, "transition on %q: cannot evaluate %q: %v", t.On, t.When.Source, err)
					ok = false
				}
				if !ok {
					continue
				}
			}
			next[l.Name] = Entry{Value: t.To, ChangedAt: now}
			break
		}
	}
	for name, e := range next {
		s.latches[name] = e
	}
}

// applyMessage updates every input mapped to the message topic. A problem
// leaves the last value in place and gives a warning naming the input.
func applyMessage(c *Compiled, s *State, msg Message, now time.Time, reported map[string]bool, warn func(item, format string, args ...any)) {
	var payload map[string]any
	var decodeErr error
	decoded := false
	for _, in := range c.inputs {
		if in.Topic != msg.Topic {
			continue
		}
		if !decoded {
			decoded = true
			decodeErr = json.Unmarshal(msg.Payload, &payload)
			if decodeErr == nil && payload == nil {
				decodeErr = fmt.Errorf("the payload is not a JSON object")
			}
		}
		if decodeErr != nil {
			warn(in.Name, "ignored message on %s: invalid payload: %v", msg.Topic, decodeErr)
			continue
		}
		raw, ok := payload[in.Field]
		if !ok || raw == nil {
			warn(in.Name, "ignored message on %s: field %q is missing", msg.Topic, in.Field)
			continue
		}
		value, problem := coerce(in, raw)
		if problem != "" {
			warn(in.Name, "ignored message on %s: field %q %s", msg.Topic, in.Field, problem)
			continue
		}
		reported[in.Name] = true
		if cur, ok := s.inputs[in.Name]; !ok || cur.Value != value {
			s.inputs[in.Name] = Entry{Value: value, ChangedAt: now}
		}
	}
}

// coerce checks a decoded JSON value against the declaration of in.
func coerce(in InputDef, raw any) (any, string) {
	switch in.Kind {
	case KindBool:
		if b, ok := raw.(bool); ok {
			return b, ""
		}
		return nil, fmt.Sprintf("is not a bool: %v", raw)
	case KindNumber:
		if f, ok := raw.(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, ""
		}
		return nil, fmt.Sprintf("is not a number: %v", raw)
	case KindString:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Sprintf("is not a string: %v", raw)
		}
		if len(in.Values) > 0 && !slices.Contains(in.Values, s) {
			return nil, fmt.Sprintf("has undeclared value %q", s)
		}
		return s, ""
	}
	return nil, "has an unsupported type"
}
