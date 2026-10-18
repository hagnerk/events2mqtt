package engine_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

func TestRoundTrip(t *testing.T) {
	c := load(t)
	snap := engine.Snapshot{
		Inputs: map[string]engine.Entry{
			"a":    {Value: "heat", ChangedAt: t0},
			"temp": {Value: 6.5, ChangedAt: t0},
			"pir":  {Value: true, ChangedAt: t0},
		},
		Latches: map[string]engine.Entry{},
		Outputs: map[string]engine.Entry{"boiler": {Value: "ON", ChangedAt: t0.Add(time.Minute)}},
		Since:   map[engine.SinceKey]time.Time{{Name: "motion", Value: true}: t0.Add(-time.Hour)},
	}
	s, w := engine.Restore(c, snap)
	if len(w) != 0 {
		t.Fatal(w)
	}
	got := engine.Export(s)
	if !reflect.DeepEqual(got.Inputs["a"].Value, "heat") || len(got.Inputs) != 3 || len(got.Outputs) != 1 || len(got.Since) != 1 {
		t.Fatalf("got %+v", got)
	}
	for name, e := range snap.Inputs {
		if !got.Inputs[name].ChangedAt.Equal(e.ChangedAt) || got.Inputs[name].Value != e.Value {
			t.Errorf("input %s: %+v", name, got.Inputs[name])
		}
	}
	if !got.Since[engine.SinceKey{Name: "motion", Value: true}].Equal(t0.Add(-time.Hour)) {
		t.Error("since lost")
	}
	if got.Inputs["a"].ChangedAt.Location() != zone {
		t.Error("instant not converted to the zone")
	}
}

func TestRestorePruning(t *testing.T) {
	c := load(t)
	snap := engine.Snapshot{
		Inputs: map[string]engine.Entry{
			"ghost": {Value: "x"},
			"a":     {Value: "hot"},
			"temp":  {Value: "warm"},
			"pir":   {Value: nil},
			"b":     {Value: "idle", ChangedAt: t0},
		},
		Outputs: map[string]engine.Entry{"boiler": {Value: "MAYBE"}},
		Since: map[engine.SinceKey]time.Time{
			{Name: "motion", Value: false}: t0,
			{Name: "motion", Value: "x"}:   t0,
			{Name: "nope", Value: true}:    t0,
		},
	}
	s, w := engine.Restore(c, snap)
	if len(w) != 8 {
		t.Fatalf("%d warnings: %v", len(w), w)
	}
	got := engine.Export(s)
	if len(got.Inputs) != 1 || got.Inputs["b"].Value != "idle" || len(got.Outputs) != 0 || len(got.Since) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestRestorePanicsOnInt(t *testing.T) {
	c := load(t)
	defer func() {
		if recover() == nil {
			t.Error("no panic")
		}
	}()
	engine.Restore(c, engine.Snapshot{Inputs: map[string]engine.Entry{"temp": {Value: 3}}})
}

const latchConfig = `inputs:
  pir: {topic: t/p, field: occ, type: bool}
latches:
  lvl:
    values: [off, on]
    initial: off
    events:
      press: {topic: t/b, field: action, equals: single}
    transitions:
      - {on: press, from: [off], to: "on"}
  idle:
    values: [x, y]
    initial: x
    events:
      press: {topic: t/c, field: action, equals: single}
    transitions:
      - {on: press, from: [x], to: y}
outputs:
  lamp:
    topic: t/lamp/set
    default: OFF
    policies:
      - {name: p, when: 'lvl == "on"', state: ON}
`

func TestRestoreLatches(t *testing.T) {
	c := loadCfg(t, latchConfig, nil)
	s, w := engine.Restore(c, engine.Snapshot{Latches: map[string]engine.Entry{
		"lvl":   {Value: "on", ChangedAt: t0},
		"ghost": {Value: "on"},
	}})
	if len(w) != 1 || w[0].Item != "ghost" {
		t.Fatalf("warnings = %v", w)
	}
	got := engine.Export(s)
	if got.Latches["lvl"].Value != "on" || !got.Latches["lvl"].ChangedAt.Equal(t0) {
		t.Errorf("lvl = %+v", got.Latches["lvl"])
	}
	if _, ok := got.Latches["idle"]; ok {
		t.Error("never-transitioned latch exported")
	}
	_, res := engine.Step(c, s, t0, engine.Inspect{})
	if res.Desired["lamp"] != "ON" {
		t.Errorf("restored latch not read: %v", res.Desired)
	}

	s, w = engine.Restore(c, engine.Snapshot{Latches: map[string]engine.Entry{
		"lvl":  {Value: 3.5, ChangedAt: t0},
		"idle": {Value: "z", ChangedAt: t0},
	}})
	if len(w) != 2 {
		t.Fatalf("warnings = %v", w)
	}
	_, res = engine.Step(c, s, t0, engine.Inspect{})
	if res.Desired["lamp"] != "OFF" || len(engine.Export(s).Latches) != 0 {
		t.Errorf("dropped latches must start at initial: %v", res.Desired)
	}
}
