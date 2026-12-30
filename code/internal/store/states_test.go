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

// A state file written by v1.0.0 holds ON and OFF: it keeps counting the holds
// of states that keep these names, and is dropped by states that do not.
func TestV1StateFileAndNamedStates(t *testing.T) {
	zone := time.FixedZone("T", 3600)
	changed := time.Date(2026, 11, 2, 12, 0, 0, 0, zone)
	const v1 = `{"version":1,
"inputs":{},"latches":{},
"outputs":{"boiler":{"value":"ON","changed_at":"2026-11-02T12:00:00+01:00"}},
"since":[],"derived":[]}`

	restore := func(outputs string) (*engine.Compiled, engine.State, []engine.Warning) {
		t.Helper()
		dir := t.TempDir()
		cfg := filepath.Join(dir, "rules.yaml")
		state := filepath.Join(dir, "state.json")
		if err := os.WriteFile(cfg, []byte("outputs:\n  boiler: "+outputs+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(state, []byte(v1), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := rules.Load(cfg, zone, nil)
		if err != nil {
			t.Fatal(err)
		}
		snap, warns := store.New(state, zone).Load()
		s, more := engine.Restore(c, snap)
		return c, s, append(warns, more...)
	}

	c, s, warns := restore("{topic: t, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF, min_duration: {ON: 5m}}")
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	_, res := engine.Step(c, s, changed.Add(time.Minute), engine.Reconnect{})
	if res.Desired["boiler"] != "ON" || !res.Deadline.Equal(changed.Add(5*time.Minute)) {
		t.Errorf("hold: desired %v, deadline %v", res.Desired, res.Deadline)
	}

	_, s, warns = restore("{topic: t, states: {local: {k: x}, remote: {k: y}}, default: local}")
	if len(warns) != 1 || warns[0].Item != "boiler" {
		t.Errorf("warnings = %v", warns)
	}
	if got := engine.Export(s).Outputs; len(got) != 0 {
		t.Errorf("kept %v", got)
	}
}
