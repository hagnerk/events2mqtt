package engine_test

import (
	"slices"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

const valueConfig = `inputs:
  a: {topic: t/a, field: temp, type: number}
  b: {topic: t/b, field: temp, type: number}
derived:
  avg: (a + b) / 2
  ratio: a / b
outputs:
  one: {topic: t/one/set, value: a, field: external_temperature_input}
  mean: {topic: t/mean/set, value: avg, field: temp}
  quot: {topic: t/quot/set, value: ratio, field: q}
  lamp: {topic: t/lamp/set, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF}
`

// sent lists the publications of one output as "payload reason".
func sent(res engine.Result, output string) []string {
	var out []string
	for _, p := range res.Publications {
		if p.Output == output {
			out = append(out, string(p.Payload)+" "+p.Reason)
		}
	}
	return out
}

func wantSent(t *testing.T, res engine.Result, output string, want ...string) {
	t.Helper()
	if got := sent(res, output); !slices.Equal(got, want) {
		t.Errorf("%s sent %q, want %q", output, got, want)
	}
}

func warned(res engine.Result, item string) bool {
	return slices.ContainsFunc(res.Warnings, func(w engine.Warning) bool { return w.Item == item })
}

func TestValueNeverSeen(t *testing.T) {
	c := loadCfg(t, valueConfig, nil)
	s := fresh(t, c)
	for _, trigger := range []engine.Trigger{engine.Reconnect{}, engine.Deadline{}} {
		var res engine.Result
		s, res = engine.Step(c, s, t0, trigger)
		wantSent(t, res, "one")
		wantSent(t, res, "mean")
		if !warned(res, "avg") || warned(res, "one") || warned(res, "mean") {
			t.Errorf("warnings = %v", res.Warnings)
		}
		if !res.Deadline.IsZero() {
			t.Errorf("deadline = %v", res.Deadline)
		}
		if res.Desired["one"] != "nil" {
			t.Errorf("desired = %v", res.Desired)
		}
	}
	if _, ok := engine.Export(s).Outputs["one"]; ok {
		t.Error("an output without a value was exported")
	}
}

func TestValueChangeAndAverage(t *testing.T) {
	c := loadCfg(t, valueConfig, nil)
	s, res := engine.Step(c, fresh(t, c), t0, msg("t/a", `{"temp":22.3}`))
	wantSent(t, res, "one", `{"external_temperature_input":22.3} changed`)
	wantSent(t, res, "mean")
	s, res = engine.Step(c, s, t0, msg("t/b", `{"temp":22.5}`))
	wantSent(t, res, "one")
	wantSent(t, res, "mean", `{"temp":22.4} changed`)

	later := t0.Add(time.Minute)
	s, res = engine.Step(c, s, later, msg("t/a", `{"temp":22.4}`))
	wantSent(t, res, "one", `{"external_temperature_input":22.4} changed`)
	// Unrounded.
	wantSent(t, res, "mean", `{"temp":22.45} changed`)
	if e := engine.Export(s).Outputs["one"]; e.Value != 22.4 || !e.ChangedAt.Equal(later) || !res.StateChanged {
		t.Errorf("entry = %+v", e)
	}

	s, res = engine.Step(c, s, later.Add(time.Minute), msg("t/a", `{"temp":22.4}`))
	if len(res.Publications) != 0 || res.StateChanged {
		t.Errorf("same value: %+v", res.Publications)
	}

	_, res = engine.Step(c, s, later.Add(time.Hour), engine.Reconnect{})
	wantSent(t, res, "one", `{"external_temperature_input":22.4} reconnect`)
	if res.StateChanged {
		t.Error("a reconnection changed the state")
	}
}

func TestValueNotFiniteKeepsTheLastOne(t *testing.T) {
	c := loadCfg(t, valueConfig, nil)
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/a", `{"temp":3}`))
	s, res := engine.Step(c, s, t0, msg("t/b", `{"temp":2}`))
	wantSent(t, res, "quot", `{"q":1.5} changed`)
	for _, step := range []struct {
		trigger engine.Trigger
	}{{msg("t/b", `{"temp":0}`)}, {engine.Reconnect{}}, {engine.Deadline{}}, {msg("t/a", `{"temp":0}`)}} {
		s, res = engine.Step(c, s, t0.Add(time.Minute), step.trigger)
		wantSent(t, res, "quot")
		if !warned(res, "quot") {
			t.Errorf("%+v: no warning naming the output: %v", step.trigger, res.Warnings)
		}
		if got := engine.Export(s).Outputs["quot"].Value; got != 1.5 {
			t.Errorf("kept value = %v", got)
		}
	}
}

func TestValueRestoreAndKindChange(t *testing.T) {
	c := loadCfg(t, valueConfig, nil)
	s, w := engine.Restore(c, engine.Snapshot{
		Inputs:  map[string]engine.Entry{"a": {Value: 22.4, ChangedAt: t0}},
		Outputs: map[string]engine.Entry{"one": {Value: 22.4, ChangedAt: t0}},
	})
	if len(w) != 0 {
		t.Fatal(w)
	}
	s, res := engine.Step(c, s, t0.Add(time.Hour), engine.Deadline{})
	wantSent(t, res, "one")
	s, res = engine.Step(c, s, t0.Add(time.Hour), engine.Reconnect{})
	wantSent(t, res, "one", `{"external_temperature_input":22.4} reconnect`)
	if e := engine.Export(s).Outputs["one"]; e.Value != 22.4 || !e.ChangedAt.Equal(t0) {
		t.Errorf("entry = %+v", e)
	}

	s, w = engine.Restore(c, engine.Snapshot{Outputs: map[string]engine.Entry{
		"one":  {Value: "ON", ChangedAt: t0},
		"lamp": {Value: 22.4, ChangedAt: t0},
	}})
	if len(w) != 2 || w[0].Item != "lamp" || w[1].Item != "one" {
		t.Fatalf("warnings = %v", w)
	}
	if got := engine.Export(s).Outputs; len(got) != 0 {
		t.Errorf("kept %v", got)
	}
}

func TestValueRefresh(t *testing.T) {
	c := loadCfg(t, `inputs:
  a: {topic: t/a, field: temp, type: number}
derived:
  inv: 1 / a
outputs:
  one: {topic: t/one/set, value: a, field: v, refresh: 30m}
  quot: {topic: t/quot/set, value: inv, field: q, refresh: 30m}
`, nil)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 2, h, m, 0, 0, zone) }
	step := func(s engine.State, now time.Time, trigger engine.Trigger) (engine.State, engine.Result) {
		return engine.Step(c, s, now, trigger)
	}
	deadline := func(res engine.Result, want time.Time) {
		t.Helper()
		if !res.Deadline.Equal(want) {
			t.Errorf("deadline = %v, want %v", res.Deadline, want)
		}
	}

	s, res := step(fresh(t, c), at(14, 0), engine.Reconnect{})
	deadline(res, time.Time{})

	s, res = step(s, at(14, 10), msg("t/a", `{"temp":4}`))
	wantSent(t, res, "one", `{"v":4} changed`)
	deadline(res, at(14, 40))

	s, res = step(s, at(14, 40).Add(-time.Nanosecond), engine.Deadline{})
	wantSent(t, res, "one")
	deadline(res, at(14, 40))

	s, res = step(s, at(14, 40), engine.Deadline{})
	wantSent(t, res, "one", `{"v":4} refresh`)
	wantSent(t, res, "quot", `{"q":0.25} refresh`)
	deadline(res, at(15, 10))
	if e := engine.Export(s).Outputs["one"]; res.StateChanged || !e.ChangedAt.Equal(at(14, 10)) {
		t.Errorf("a refresh changed the state: %+v", e)
	}

	// A change restarts the count.
	s, res = step(s, at(15, 0), msg("t/a", `{"temp":2}`))
	wantSent(t, res, "one", `{"v":2} changed`)
	deadline(res, at(15, 30))
	s, res = step(s, at(15, 10), engine.Deadline{})
	wantSent(t, res, "one")

	// A reconnection is a publication too.
	s, res = step(s, at(15, 20), engine.Reconnect{})
	deadline(res, at(15, 50))

	// No value: nothing to refresh and no deadline for it; the value that
	// comes back after the refresh is overdue is sent at once.
	s, res = step(s, at(15, 30), msg("t/a", `{"temp":0}`))
	wantSent(t, res, "quot")
	deadline(res, at(16, 0)) // one: changed to 0 just now
	s, res = step(s, at(16, 0), engine.Deadline{})
	wantSent(t, res, "quot")
	deadline(res, at(16, 30))
	s, res = step(s, at(16, 10), msg("t/a", `{"temp":2}`))
	wantSent(t, res, "quot", `{"q":0.5} refresh`)

	// After a restart nothing is due before the first Reconnect.
	restored, w := engine.Restore(c, engine.Export(s))
	if len(w) != 0 {
		t.Fatal(w)
	}
	restored, res = step(restored, at(18, 0), engine.Deadline{})
	if len(res.Publications) != 0 || !res.Deadline.IsZero() {
		t.Errorf("before the reconnection: %v, deadline %v", res.Publications, res.Deadline)
	}
	_, res = step(restored, at(18, 1), engine.Reconnect{})
	wantSent(t, res, "one", `{"v":2} reconnect`)
	deadline(res, at(18, 31))
}

func TestValueTrace(t *testing.T) {
	c := loadCfg(t, valueConfig, nil)
	trace := func(res engine.Result) string { return engine.FormatTrace(res.Traces[0]) }
	s, res := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	if got, want := trace(res), "one = nil (current: none)\n  value: a"; got != want {
		t.Errorf("trace:\n%s", got)
	}
	s, _ = engine.Step(c, s, t0, msg("t/a", `{"temp":22.3}`))
	_, res = engine.Step(c, s, t0, msg("t/a", `{"temp":22.4}`))
	if got, want := trace(res), "one = 22.4 (current: 22.3)\n  value: a"; got != want {
		t.Errorf("trace:\n%s", got)
	}
}

// A value missing at a reconnection is sent once when it returns, even when it
// is the number already kept.
func TestValueOwedAfterReconnect(t *testing.T) {
	c := loadCfg(t, `inputs:
  a: {topic: t/a, field: temp, type: number}
  b: {topic: t/b, field: temp, type: number}
derived:
  ratio: a / b
outputs:
  quot: {topic: t/quot/set, value: ratio, field: q, refresh: 30m}
`, nil)
	running, _ := engine.Step(c, fresh(t, c), t0, msg("t/a", `{"temp":3}`))
	running, _ = engine.Step(c, running, t0, msg("t/b", `{"temp":2}`))
	saved := engine.Export(running)

	inProcess, _ := engine.Step(c, running, t0, msg("t/b", `{"temp":0}`))
	partial := engine.Export(running)
	delete(partial.Inputs, "b")
	restored, w := engine.Restore(c, partial)
	if len(w) != 0 {
		t.Fatal(w)
	}

	for name, s := range map[string]engine.State{"in process": inProcess, "restored": restored} {
		t.Run(name, func(t *testing.T) {
			s, res := engine.Step(c, s, t0.Add(time.Minute), engine.Reconnect{})
			wantSent(t, res, "quot")
			// Inspect neither sends nor forgets what is owed.
			s, _ = engine.Step(c, s, t0.Add(time.Minute), engine.Inspect{})

			back := t0.Add(2 * time.Minute)
			s, res = engine.Step(c, s, back, msg("t/b", `{"temp":2}`))
			wantSent(t, res, "quot", `{"q":1.5} reconnect`)
			if !res.Deadline.Equal(back.Add(30 * time.Minute)) {
				t.Errorf("deadline = %v", res.Deadline)
			}
			if e := engine.Export(s).Outputs["quot"]; !e.ChangedAt.Equal(saved.Outputs["quot"].ChangedAt) {
				t.Errorf("changed_at moved: %+v", e)
			}
			_, res = engine.Step(c, s, back.Add(time.Minute), engine.Deadline{})
			wantSent(t, res, "quot")
			if res.StateChanged {
				t.Error("the state changed")
			}
		})
	}

	// A different number is a change.
	s, _ := engine.Step(c, inProcess, t0, engine.Reconnect{})
	_, res := engine.Step(c, s, t0, msg("t/b", `{"temp":4}`))
	wantSent(t, res, "quot", `{"q":0.75} changed`)
}
