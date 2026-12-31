package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/rules"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

const valueRules = `inputs:
  temp: {topic: t/t, field: temperature, type: number}
outputs:
  boiler: {topic: t/boiler/set, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF}
  valve: {topic: t/valve/set, value: temp, field: external_temperature_input}
`

// A version 1 file as v1.0.0 wrote it, then the same file once a value output
// has published, then with the kinds of the two outputs swapped.
func TestValueOutputsInTheStateFile(t *testing.T) {
	zone := time.FixedZone("T", 3600)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "rules.yaml")
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(cfg, []byte(valueRules), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(cfg, zone, nil)
	if err != nil {
		t.Fatal(err)
	}
	load := func(content string) (engine.State, []engine.Warning) {
		t.Helper()
		if content != "" {
			if err := os.WriteFile(state, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		snap, warns := store.New(state, zone).Load()
		s, more := engine.Restore(c, snap)
		return s, append(warns, more...)
	}

	s, warns := load(`{"version":1,
"inputs":{},"latches":{},
"outputs":{"boiler":{"value":"ON","changed_at":"2026-11-02T12:00:00+01:00"}},
"since":[],"derived":[]}`)
	if len(warns) != 0 {
		t.Fatalf("v1.0.0 file: %v", warns)
	}

	at := time.Date(2026, 11, 2, 13, 0, 0, 0, zone)
	s, _ = engine.Step(c, s, at, engine.Message{Topic: "t/t", Payload: []byte(`{"temperature":22.4}`)})
	if err := store.New(state, zone).Save(engine.Export(s)); err != nil {
		t.Fatal(err)
	}
	s, warns = load("")
	if e := engine.Export(s).Outputs["valve"]; len(warns) != 0 || e.Value != 22.4 || !e.ChangedAt.Equal(at) {
		t.Errorf("valve = %+v, warnings %v", e, warns)
	}

	s, warns = load(`{"version":1,
"inputs":{},"latches":{},
"outputs":{"boiler":{"value":21,"changed_at":"2026-11-02T12:00:00+01:00"},"valve":{"value":"ON","changed_at":"2026-11-02T12:00:00+01:00"}},
"since":[],"derived":[]}`)
	if len(warns) != 2 || warns[0].Item != "boiler" || warns[1].Item != "valve" {
		t.Errorf("warnings = %v", warns)
	}
	if got := engine.Export(s).Outputs; len(got) != 0 {
		t.Errorf("kept %v", got)
	}
}
