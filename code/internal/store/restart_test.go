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

const restartConfig = `inputs:
  pir: {topic: t/p, field: occ, type: bool}
derived:
  motion: pir
  presence: since(motion, true) < duration("30m")
outputs:
  boiler:
    topic: t/boiler/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: present, when: presence, state: ON}
`

// A derived state that is true when the service stops and false at restart
// records its stop instant at the first Step after the restart, through a real
// state file (F1, CAP-11).
func TestDerivedFlipDuringDowntimeSurvivesTheStateFile(t *testing.T) {
	zone := time.FixedZone("T", 3600)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(cfg, []byte(restartConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(cfg, zone, nil)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 2, 12, 0, 0, 0, zone)

	// Before the stop: motion is true.
	s, _ := engine.Restore(c, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, engine.Reconnect{})
	s, _ = engine.Step(c, s, t0, engine.Message{Topic: "t/p", Payload: []byte(`{"occ":true}`)})
	file := store.New(filepath.Join(dir, "state.json"), zone)
	if err := file.Save(engine.Export(s)); err != nil {
		t.Fatal(err)
	}

	// During the downtime, motion's input went false. The file is the only
	// memory of the derived value.
	snap, warns := file.Load()
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	if snap.Derived["motion"] != true {
		t.Fatalf("saved derived motion = %v, want true", snap.Derived["motion"])
	}
	in := snap.Inputs["pir"]
	in.Value = false
	snap.Inputs["pir"] = in

	restart := t0.Add(2 * time.Hour)
	s, warnsR := engine.Restore(c, snap)
	if len(warnsR) != 0 {
		t.Fatal(warnsR)
	}
	s, res := engine.Step(c, s, restart, engine.Reconnect{})
	at, ok := engine.Export(s).Since[engine.SinceKey{Name: "motion", Value: true}]
	if !ok || !at.Equal(restart) {
		t.Errorf("since(motion, true) stopped at %v (%v), want %v", at, ok, restart)
	}
	if res.Derived["presence"] != true {
		t.Errorf("presence = %v, want true: since() must count from the restart Step", res.Derived["presence"])
	}
}

// A derived number that is not finite (here a division by zero) never keeps
// the state file from being written.
func TestNonFiniteDerivedDoesNotBlockTheSave(t *testing.T) {
	zone := time.FixedZone("T", 3600)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "rules.yaml")
	rulesText := `inputs:
  a: {topic: t/a, field: v, type: number}
derived:
  r: a / 0
outputs:
  o: {topic: t/o, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF}
`
	if err := os.WriteFile(cfg, []byte(rulesText), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(cfg, zone, nil)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 2, 12, 0, 0, 0, zone)
	s, _ := engine.Restore(c, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, engine.Message{Topic: "t/a", Payload: []byte(`{"v":1}`)})
	file := store.New(filepath.Join(dir, "state.json"), zone)
	if err := file.Save(engine.Export(s)); err != nil {
		t.Fatalf("save: %v", err)
	}
	snap, warns := file.Load()
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	if snap.Inputs["a"].Value != 1.0 {
		t.Errorf("input a = %v, want 1", snap.Inputs["a"].Value)
	}
}
