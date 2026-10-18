package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

// view is what status and explain need: the rules, the state file, the clock
// and the effective time zone.
type view struct {
	compiled *engine.Compiled
	store    store.Store
	clock    clock.Clock
	zone     *time.Location
	zoneName string
}

// inspect restores the state file and runs an Inspect Step (AD-12). It never
// writes. The warnings come from the file, the restore and the Step.
func (v view) inspect() (engine.State, engine.Result, time.Time, []engine.Warning) {
	snap, warns := v.store.Load()
	state, restoreWarns := engine.Restore(v.compiled, snap)
	warns = append(warns, restoreWarns...)
	now := v.clock.Now().In(v.zone)
	state, res := engine.Step(v.compiled, state, now, engine.Inspect{})
	warns = append(warns, res.Warnings...)
	return state, res, now, warns
}

// status writes every input, latch and output with its value and the instant
// it last changed, plus every derived state (CAP-14).
func (v view) status(w io.Writer) []engine.Warning {
	state, res, now, warns := v.inspect()
	snap := engine.Export(state)
	var b strings.Builder
	v.header(&b, now)

	b.WriteString("\ninputs\n")
	for _, in := range v.compiled.Inputs() {
		e, ok := snap.Inputs[in.Name]
		if !ok {
			fmt.Fprintf(&b, "  %s = nil (never seen)\n", in.Name)
			continue
		}
		fmt.Fprintf(&b, "  %s = %s (changed %s)\n", in.Name, formatValue(e.Value), v.instant(e.ChangedAt))
	}

	b.WriteString("\nlatches\n")
	for _, l := range v.compiled.Latches() {
		e := res.Latches[l.Name]
		if e.ChangedAt.IsZero() {
			fmt.Fprintf(&b, "  %s = %s (initial, never changed)\n", l.Name, formatValue(e.Value))
			continue
		}
		fmt.Fprintf(&b, "  %s = %s (changed %s)\n", l.Name, formatValue(e.Value), v.instant(e.ChangedAt))
	}

	b.WriteString("\nderived states\n")
	for _, d := range v.compiled.Derived() {
		fmt.Fprintf(&b, "  %s = %s\n", d.Name, formatValue(res.Derived[d.Name]))
	}

	b.WriteString("\noutputs\n")
	for _, o := range v.compiled.Outputs() {
		e, ok := snap.Outputs[o.Name]
		if !ok {
			fmt.Fprintf(&b, "  %s = none (never commanded)\n", o.Name)
			continue
		}
		fmt.Fprintf(&b, "  %s = %s (changed %s)\n", o.Name, formatValue(e.Value), v.instant(e.ChangedAt))
	}
	_, _ = io.WriteString(w, b.String())
	return warns
}

// explain writes the trace of one output (CAP-8). An unknown output is an
// error.
func (v view) explain(w io.Writer, output string) ([]engine.Warning, error) {
	var names []string
	for _, o := range v.compiled.Outputs() {
		names = append(names, o.Name)
	}
	known := false
	for _, n := range names {
		known = known || n == output
	}
	if !known {
		return nil, fmt.Errorf("unknown output %q (declared outputs: %s)", output, strings.Join(names, ", "))
	}
	_, res, now, warns := v.inspect()
	var b strings.Builder
	v.header(&b, now)
	for _, t := range res.Traces {
		if t.Output == output {
			b.WriteString(engine.FormatTrace(t))
			b.WriteString("\n")
		}
	}
	_, _ = io.WriteString(w, b.String())
	return warns, nil
}

func (v view) header(b *strings.Builder, now time.Time) {
	fmt.Fprintf(b, "time zone: %s\nas of: %s\n", v.zoneName, now.Format(time.RFC3339))
}

// instant formats t in the effective zone, RFC 3339.
func (v view) instant(t time.Time) string {
	return t.In(v.zone).Format(time.RFC3339)
}

// formatValue renders a state value; nil is a never-seen or unevaluable item.
func formatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	return fmt.Sprint(v)
}
