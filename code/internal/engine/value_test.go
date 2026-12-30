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
  lamp: {topic: t/lamp/set, default: OFF}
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
