package engine_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/rules"
)

const stepConfig = `inputs:
  a: {topic: t/a, field: mode, type: string, values: [heat, idle]}
  b: {topic: t/b, field: mode, type: string, values: [heat, idle]}
  temp: {topic: t/a, field: temp, type: number}
  pir: {topic: t/p, field: occ, type: bool}
  relay: {topic: t/r, field: state, type: string, values: [ON, OFF]}
derived:
  demand: any(a == "heat", b == "heat")
  motion: pir
  presence: since(motion, true) < duration("30m")
outputs:
  boiler:
    topic: t/boiler/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    observed: relay
    policies:
      - {name: cold, when: temp < 7, state: ON}
      - {name: demand, when: demand, state: ON}
      - {name: away, when: not presence, state: OFF}
`

var zone = time.FixedZone("T", 3600)

func load(t *testing.T) *engine.Compiled {
	t.Helper()
	return loadCfg(t, stepConfig, nil)
}

func loadCfg(t *testing.T, cfg string, coords *engine.Coordinates) *engine.Compiled {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(p, zone, coords)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var t0 = time.Date(2026, 11, 2, 12, 0, 0, 0, zone)

func fresh(t *testing.T, c *engine.Compiled) engine.State {
	s, w := engine.Restore(c, engine.Snapshot{})
	if len(w) != 0 {
		t.Fatal(w)
	}
	return s
}

func msg(topic, payload string) engine.Message {
	return engine.Message{Topic: topic, Payload: []byte(payload)}
}

func TestFirstReconcile(t *testing.T) {
	c := load(t)
	s, res := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	if len(res.Publications) != 1 || res.Publications[0].State != "OFF" ||
		string(res.Publications[0].Payload) != `{"state":"OFF"}` || res.Publications[0].Topic != "t/boiler/set" {
		t.Fatalf("publications = %+v", res.Publications)
	}
	e := engine.Export(s).Outputs["boiler"]
	if e.Value != "OFF" || !e.ChangedAt.Equal(t0) || !res.StateChanged {
		t.Errorf("entry %+v changed=%v", e, res.StateChanged)
	}
}

func TestNoChange(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	s, res := engine.Step(c, s, t0.Add(time.Minute), engine.Deadline{})
	if len(res.Publications) != 0 || res.StateChanged {
		t.Errorf("deadline: %+v", res)
	}
	s, res = engine.Step(c, s, t0.Add(time.Minute), msg("t/a", `{"mode":"idle"}`))
	if len(res.Publications) != 0 || !res.StateChanged {
		t.Errorf("first message changes the input only: %+v", res)
	}
	_, res = engine.Step(c, s, t0.Add(2*time.Minute), msg("t/a", `{"mode":"idle"}`))
	if len(res.Publications) != 0 || res.StateChanged {
		t.Errorf("repeated message: %+v", res)
	}
}

func TestPriorityDefaultAndTrace(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	s, _ = engine.Step(c, s, t0, msg("t/p", `{"occ":true}`))
	s, _ = engine.Step(c, s, t0, msg("t/a", `{"mode":"heat","temp":3}`))
	_, res := engine.Step(c, s, t0, engine.Inspect{})
	got := engine.FormatTrace(res.Traces[0])
	if !strings.HasPrefix(got, "boiler = ON (current: ON)\n  [1] cold    temp < 7") || !strings.Contains(got, "-> TRUE   <- decides") ||
		!strings.HasSuffix(got, "not presence   -> FALSE  (ignored)") {
		t.Errorf("trace:\n%s", got)
	}
	// Default decides: nothing marked.
	s2, _ := engine.Step(c, fresh(t, c), t0, msg("t/p", `{"occ":true}`))
	_, res = engine.Step(c, s2, t0, engine.Inspect{})
	if res.Desired["boiler"] != "OFF" {
		t.Fatal(res.Desired)
	}
	for _, p := range res.Traces[0].Policies {
		if p.Decides || p.Ignored {
			t.Errorf("policy %s marked when default decides", p.Name)
		}
	}
}

func TestFormatTrace(t *testing.T) {
	tr := engine.Trace{Output: "boiler", Desired: "OFF", Current: "OFF", Policies: []engine.PolicyTrace{
		{Name: "frost-protection", Expr: "frost_risk"},
		{Name: "night-cutoff", Expr: "cutoff_window", Value: true, Decides: true},
		{Name: "empty-home", Expr: "not home_presence", Ignored: true},
		{Name: "valve-demand", Expr: "heat_demand", Value: true, Ignored: true},
	}}
	want := `boiler = OFF (current: OFF)
  [1] frost-protection  frost_risk          -> FALSE
  [2] night-cutoff      cutoff_window       -> TRUE   <- decides
  [3] empty-home        not home_presence   -> FALSE  (ignored)
  [4] valve-demand      heat_demand         -> TRUE   (ignored)`
	if got := engine.FormatTrace(tr); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestSilentValve(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/p", `{"occ":true}`))
	_, res := engine.Step(c, s, t0, msg("t/a", `{"mode":"heat","temp":20}`))
	if res.Derived["demand"] != true || len(res.Warnings) != 0 {
		t.Errorf("demand = %v, warnings %v", res.Derived["demand"], res.Warnings)
	}
	if res.Desired["boiler"] != "ON" {
		t.Errorf("desired = %v", res.Desired)
	}
}

func TestBadMessages(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/a", `{"mode":"heat"}`))
	for _, p := range []string{`{}`, `{"mode":3}`, `{"mode":"hot"}`, `nope`, `[]`} {
		s2, res := engine.Step(c, s, t0.Add(time.Second), msg("t/a", p))
		if len(res.Warnings) == 0 || res.Warnings[0].Item != "a" {
			t.Errorf("%s: warnings %v", p, res.Warnings)
		}
		if !reflect.DeepEqual(engine.Export(s2).Inputs["a"], engine.Export(s).Inputs["a"]) {
			t.Errorf("%s: value changed", p)
		}
	}
	_, res := engine.Step(c, s, t0, msg("other/topic", `{}`))
	if len(res.Warnings) != 0 {
		t.Errorf("unrelated topic warned: %v", res.Warnings)
	}
}

func TestObserved(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/p", `{"occ":true}`))
	s, _ = engine.Step(c, s, t0, msg("t/a", `{"mode":"heat"}`))
	if got := engine.Export(s).Outputs["boiler"].Value; got != "ON" {
		t.Fatal(got)
	}
	changed := engine.Export(s).Outputs["boiler"].ChangedAt
	later := t0.Add(time.Minute)
	for i := 0; i < 2; i++ {
		var res engine.Result
		s, res = engine.Step(c, s, later, msg("t/r", `{"state":"OFF"}`))
		if len(res.Publications) != 1 || res.Publications[0].State != "ON" || res.Publications[0].Reason != "observed" {
			t.Fatalf("report %d: %+v", i, res.Publications)
		}
		if !engine.Export(s).Outputs["boiler"].ChangedAt.Equal(changed) {
			t.Error("ChangedAt moved")
		}
	}
	_, res := engine.Step(c, s, later, msg("t/r", `{"state":"ON"}`))
	if len(res.Publications) != 0 {
		t.Errorf("matching report published: %+v", res.Publications)
	}
}

func TestSinceTransition(t *testing.T) {
	c := load(t)
	key := engine.SinceKey{Name: "motion", Value: true}
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/p", `{"occ":false}`))
	if _, ok := engine.Export(s).Since[key]; ok {
		t.Error("pair set although never true")
	}
	s, _ = engine.Step(c, s, t0.Add(time.Minute), msg("t/p", `{"occ":true}`))
	s, _ = engine.Step(c, s, t0.Add(2*time.Minute), msg("t/p", `{"occ":false}`))
	if at := engine.Export(s).Since[key]; !at.Equal(t0.Add(2 * time.Minute)) {
		t.Errorf("since = %v", at)
	}
	s, _ = engine.Step(c, s, t0.Add(3*time.Minute), msg("t/p", `{"occ":true}`))
	if _, ok := engine.Export(s).Since[key]; ok {
		t.Error("pair kept while equal")
	}
}

func TestPurity(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/p", `{"occ":true}`))
	s, _ = engine.Step(c, s, t0, msg("t/a", `{"mode":"heat"}`))
	for _, trig := range []engine.Trigger{
		msg("t/a", `{"mode":"idle"}`), msg("t/p", `{"occ":false}`), engine.Deadline{}, engine.Reconnect{}, engine.Inspect{},
	} {
		before := engine.Export(s)
		_, _ = engine.Step(c, s, t0.Add(time.Hour), trig)
		if !reflect.DeepEqual(engine.Export(s), before) {
			t.Errorf("%T: input state changed", trig)
		}
	}
}

func TestInspect(t *testing.T) {
	c := load(t)
	s := fresh(t, c)
	s2, res := engine.Step(c, s, t0, engine.Inspect{})
	if len(res.Publications) != 0 || res.StateChanged || len(res.Traces) != 1 {
		t.Errorf("res = %+v", res)
	}
	if !reflect.DeepEqual(s, s2) {
		t.Error("Inspect changed the state")
	}
}

const zoneConfig = `inputs:
  pir: {topic: t/p, field: occ, type: bool}
outputs:
  sun_lamp:
    topic: t/sun/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: dark, when: 'sun_below_horizon()', state: ON}
  clock_lamp:
    topic: t/clock/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: late, when: 'time_between("23:00", "06:00")', state: ON}
`

func TestZoneAndCoordinatesReachExpressions(t *testing.T) {
	c := loadCfg(t, zoneConfig, &engine.Coordinates{Latitude: 48.58, Longitude: 7.75})
	if c.Zone() != zone || c.Coordinates() == nil || c.Coordinates().Latitude != 48.58 {
		t.Fatalf("zone %v coordinates %v", c.Zone(), c.Coordinates())
	}
	night := time.Date(2026, 11, 2, 23, 30, 0, 0, zone)
	day := time.Date(2026, 11, 2, 12, 0, 0, 0, zone)
	_, res := engine.Step(c, fresh(t, c), night, engine.Inspect{})
	if res.Desired["sun_lamp"] != "ON" || res.Desired["clock_lamp"] != "ON" || len(res.Warnings) != 0 {
		t.Errorf("night: %v %v", res.Desired, res.Warnings)
	}
	_, res = engine.Step(c, fresh(t, c), day, engine.Inspect{})
	if res.Desired["sun_lamp"] != "OFF" || res.Desired["clock_lamp"] != "OFF" || len(res.Warnings) != 0 {
		t.Errorf("day: %v %v", res.Desired, res.Warnings)
	}
}

func TestReconnectRepublishes(t *testing.T) {
	c := load(t)
	s, _ := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	changed := engine.Export(s).Outputs["boiler"].ChangedAt
	s, res := engine.Step(c, s, t0.Add(time.Hour), engine.Reconnect{})
	if len(res.Publications) != 1 || res.Publications[0].Reason != "reconnect" || res.Publications[0].State != "OFF" {
		t.Fatalf("publications = %+v", res.Publications)
	}
	if e := engine.Export(s).Outputs["boiler"]; e.Value != "OFF" || !e.ChangedAt.Equal(changed) {
		t.Errorf("entry %+v", e)
	}
}

const errorConfig = `inputs:
  temp: {topic: t/a, field: temp, type: number}
derived:
  broken: temp + 1 > 3
outputs:
  lamp:
    topic: t/lamp/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: bad, when: temp + 1 > 3, state: ON}
`

func TestRuntimeErrors(t *testing.T) {
	c := loadCfg(t, errorConfig, nil)
	_, res := engine.Step(c, fresh(t, c), t0, engine.Inspect{})
	if len(res.Warnings) != 2 || res.Warnings[0].Item != "broken" || res.Warnings[1].Item != "lamp" {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	if v, ok := res.Derived["broken"]; !ok || v != nil {
		t.Errorf("derived = %v", res.Derived)
	}
	if res.Desired["lamp"] != "OFF" || res.Traces[0].Policies[0].Value || res.Traces[0].Policies[0].Decides {
		t.Errorf("policy matched: %+v", res.Traces[0])
	}
}

const stepLatchConfig = `inputs:
  mode: {topic: t/m, field: mode, type: string, values: [a, b]}
  other: {topic: t/o, field: x, type: bool}
latches:
  level:
    values: [off, low, high]
    initial: off
    reset_after: 3h
    events:
      press: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: press, from: [off], to: low}
      - {on: press, from: [low], when: 'state_age < duration("1s")', to: high}
      - {on: press, from: [low, high], to: off}
  twin:
    values: [off, on]
    initial: off
    events:
      press: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: press, from: [off], when: 'level == "off"', to: on}
      - {on: press, from: [on], to: off}
  boom:
    values: [off, on]
    initial: off
    events:
      press: {topic: t/boom, field: action, equals: go}
    transitions:
      - {on: press, from: [off], when: 'state_age > duration("1s") and other', to: on}
outputs:
  lamp:
    topic: t/lamp/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: lit, when: 'level in ["low", "high"]', state: ON}
`

var press = msg("t/btn", `{"action":"single"}`)

func latchOf(s engine.State, name string) engine.Entry {
	return engine.Export(s).Latches[name]
}

func latchStart(t *testing.T, snap engine.Snapshot) (*engine.Compiled, engine.State) {
	t.Helper()
	c := loadCfg(t, stepLatchConfig, nil)
	s, w := engine.Restore(c, snap)
	if len(w) != 0 {
		t.Fatal(w)
	}
	return c, s
}

func TestLatchPressToggleAndOutputs(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	s, res := engine.Step(c, s, t0, press)
	if e := latchOf(s, "level"); e.Value != "low" || !e.ChangedAt.Equal(t0) {
		t.Fatalf("press: %+v", e)
	}
	if len(res.Publications) != 1 || res.Publications[0].State != "ON" {
		t.Errorf("publications = %+v", res.Publications)
	}
	s, _ = engine.Step(c, s, t0.Add(10*time.Second), press) // low for 10 s -> off
	if e := latchOf(s, "level"); e.Value != "off" {
		t.Errorf("toggle: %+v", e)
	}
}

func TestLatchTimedUpgrade(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, press)
	s, _ = engine.Step(c, s, t0.Add(500*time.Millisecond), press)
	if e := latchOf(s, "level"); e.Value != "high" {
		t.Errorf("upgrade: %+v", e)
	}
	s, _ = engine.Step(c, s, t0.Add(time.Second), press)
	if e := latchOf(s, "level"); e.Value != "off" {
		t.Errorf("press while high: %+v", e)
	}
}

func TestLatchTimedNoUpgrade(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, press)
	s, _ = engine.Step(c, s, t0.Add(2*time.Second), press)
	if e := latchOf(s, "level"); e.Value != "off" {
		t.Errorf("no upgrade: %+v", e)
	}
}

func TestLatchNoTransitionFits(t *testing.T) {
	c := loadCfg(t, `latches:
  l:
    values: [a, b, c]
    initial: a
    events:
      e: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: e, from: [b], to: c}
`, nil)
	at := t0.Add(-time.Hour)
	s, _ := engine.Restore(c, engine.Snapshot{Latches: map[string]engine.Entry{"l": {Value: "a", ChangedAt: at}}})
	s, _ = engine.Step(c, s, t0, press)
	if e := latchOf(s, "l"); e.Value != "a" || !e.ChangedAt.Equal(at) {
		t.Errorf("entry %+v", e)
	}
}

func TestLatchSameValueRestartsAge(t *testing.T) {
	c := loadCfg(t, `latches:
  l:
    values: [a, b]
    initial: a
    reset_after: 1h
    events:
      e: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: e, from: [b], to: b}
`, nil)
	s, _ := engine.Restore(c, engine.Snapshot{Latches: map[string]engine.Entry{"l": {Value: "b", ChangedAt: t0.Add(-30 * time.Minute)}}})
	s, _ = engine.Step(c, s, t0, press)
	if e := latchOf(s, "l"); e.Value != "b" || !e.ChangedAt.Equal(t0) {
		t.Errorf("entry %+v", e)
	}
	// reset_after restarted: still b 59 minutes later.
	s, _ = engine.Step(c, s, t0.Add(59*time.Minute), engine.Deadline{})
	if e := latchOf(s, "l"); e.Value != "b" {
		t.Errorf("entry %+v", e)
	}
}

func TestLatchIgnoredMessages(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	for _, m := range []engine.Message{
		msg("t/btn", `{"action":"double"}`),
		msg("t/other", `{"action":"single"}`),
		msg("t/btn", `not json`),
		msg("t/btn", `{"other":"single"}`),
		msg("t/btn", `{"action":1}`),
		msg("t/btn", `[]`),
		{Topic: "t/btn", Payload: []byte(`{"action":"single"}`), Retained: true},
	} {
		next, res := engine.Step(c, s, t0, m)
		if e := latchOf(next, "level"); !e.ChangedAt.IsZero() {
			t.Errorf("%s: %+v", m.Payload, e)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("%s: warnings %v", m.Payload, res.Warnings)
		}
	}
}

func TestLatchRetainedUpdatesInputs(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, engine.Message{Topic: "t/m", Payload: []byte(`{"mode":"a"}`), Retained: true})
	if engine.Export(s).Inputs["mode"].Value != "a" {
		t.Error("input not updated")
	}
}

func TestLatchExpiryAtStepStart(t *testing.T) {
	since := t0.Add(-3 * time.Hour)
	c, s := latchStart(t, engine.Snapshot{Latches: map[string]engine.Entry{"level": {Value: "high", ChangedAt: since}}})
	// Restored expiry on the first Step, with an unrelated message.
	s2, res := engine.Step(c, s, t0, msg("t/o", `{"x":true}`))
	if e := latchOf(s2, "level"); e.Value != "off" || !e.ChangedAt.Equal(t0) {
		t.Errorf("expiry: %+v", e)
	}
	if res.Desired["lamp"] != "OFF" {
		t.Errorf("desired %v", res.Desired)
	}
	// A later Step keeps the logical instant.
	s3, _ := engine.Step(c, s, t0.Add(time.Hour), msg("t/o", `{"x":true}`))
	if e := latchOf(s3, "level"); !e.ChangedAt.Equal(t0) || e.Value != "off" {
		t.Errorf("expiry: %+v", e)
	}
	// Press after expiry in the same Step runs from initial.
	s4, _ := engine.Step(c, s, t0.Add(time.Hour), press)
	if e := latchOf(s4, "level"); e.Value != "low" || !e.ChangedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("press after expiry: %+v", e)
	}
}

func TestLatchExpiryUsesLogicalInstant(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{Latches: map[string]engine.Entry{"level": {Value: "low", ChangedAt: t0}}})
	s, _ = engine.Step(c, s, t0.Add(5*time.Hour), msg("t/o", `{"x":true}`))
	if e := latchOf(s, "level"); e.Value != "off" || !e.ChangedAt.Equal(t0.Add(3*time.Hour)) {
		t.Errorf("entry %+v", e)
	}
}

func TestLatchAlreadyInitialUnchanged(t *testing.T) {
	old := t0.Add(-10 * time.Hour)
	c, s := latchStart(t, engine.Snapshot{Latches: map[string]engine.Entry{"level": {Value: "off", ChangedAt: old}}})
	s, _ = engine.Step(c, s, t0, msg("t/o", `{"x":true}`))
	if e := latchOf(s, "level"); e.Value != "off" || !e.ChangedAt.Equal(old) {
		t.Errorf("entry %+v", e)
	}
}

func TestLatchInspectSeesExpiryButKeepsState(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{Latches: map[string]engine.Entry{"level": {Value: "high", ChangedAt: t0.Add(-4 * time.Hour)}}})
	s2, res := engine.Step(c, s, t0, engine.Inspect{})
	if e := latchOf(s2, "level"); e.Value != "high" {
		t.Errorf("inspect changed the state: %+v", e)
	}
	if res.Desired["lamp"] != "OFF" {
		t.Errorf("trace did not see the expiry: %v", res.Desired)
	}
}

func TestLatchNeverTransitionedAgeIsMaximum(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, msg("t/o", `{"x":true}`))
	s, res := engine.Step(c, s, t0, msg("t/boom", `{"action":"go"}`))
	if e := latchOf(s, "boom"); e.Value != "on" {
		t.Errorf("entry %+v warnings %v", e, res.Warnings)
	}
}

// A latch condition reads the inputs as updated by the very message that fires
// the event.
func TestLatchWhenReadsInputsUpdatedByTheSameMessage(t *testing.T) {
	c := loadCfg(t, `inputs:
  armed: {topic: t/btn, field: armed, type: bool}
latches:
  l:
    values: [a, b]
    initial: a
    events:
      e: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: e, from: [a], when: armed, to: b}
`, nil)
	s, _ := engine.Restore(c, engine.Snapshot{})
	s, _ = engine.Step(c, s, t0, msg("t/btn", `{"action":"single","armed":false}`))
	if e := engine.Export(s).Latches["l"]; !e.ChangedAt.IsZero() {
		t.Errorf("latch moved although the same message set armed to false: %+v", e)
	}
	s, _ = engine.Step(c, s, t0, msg("t/btn", `{"action":"single","armed":true}`))
	if e := engine.Export(s).Latches["l"]; e.Value != "b" {
		t.Errorf("latch = %v, want b", e.Value)
	}
}

func TestLatchWhenErrorWarns(t *testing.T) {
	c := loadCfg(t, `inputs:
  n: {topic: t/n, field: v, type: number}
latches:
  l:
    values: [a, b]
    initial: a
    events:
      e: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: e, from: [a], when: 'n / 0 > 1 or 1 / (n - n) > 1', to: b}
`, nil)
	s, _ := engine.Restore(c, engine.Snapshot{})
	s, res := engine.Step(c, s, t0, press)
	if e := latchOf(s, "l"); !e.ChangedAt.IsZero() {
		t.Errorf("entry %+v", e)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Item != "l" {
		t.Errorf("warnings %+v", res.Warnings)
	}
}

func TestLatchTwoLatchesReadBeforeValues(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{})
	// twin's when reads level == "off" as it was before the message.
	s, _ = engine.Step(c, s, t0, press)
	if l, tw := latchOf(s, "level").Value, latchOf(s, "twin").Value; l != "low" || tw != "on" {
		t.Errorf("level=%v twin=%v", l, tw)
	}
}

func TestLatchSinceTracking(t *testing.T) {
	c := loadCfg(t, `latches:
  l:
    values: [a, b]
    initial: a
    events:
      e: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: e, from: [a], to: b}
      - {on: e, from: [b], to: a}
derived:
  recent: since(l, "b") < duration("1m")
`, nil)
	s, _ := engine.Restore(c, engine.Snapshot{})
	key := engine.SinceKey{Name: "l", Value: "b"}
	s, _ = engine.Step(c, s, t0, press)
	if _, ok := engine.Export(s).Since[key]; ok {
		t.Error("pair kept while equal")
	}
	s, _ = engine.Step(c, s, t0.Add(time.Minute), press)
	if at := engine.Export(s).Since[key]; !at.Equal(t0.Add(time.Minute)) {
		t.Errorf("since = %v", at)
	}
}

func TestLatchPurity(t *testing.T) {
	c, s := latchStart(t, engine.Snapshot{Latches: map[string]engine.Entry{"level": {Value: "low", ChangedAt: t0.Add(-4 * time.Hour)}}})
	before := engine.Export(s)
	for _, trig := range []engine.Trigger{press, engine.Deadline{}, engine.Reconnect{}, engine.Inspect{}} {
		_, _ = engine.Step(c, s, t0, trig)
		if !reflect.DeepEqual(engine.Export(s), before) {
			t.Errorf("%T: input state changed", trig)
		}
	}
}

const holdConfig = `inputs:
  want: {topic: t/w, field: on, type: bool}
  relay: {topic: t/r, field: state, type: string, values: [ON, OFF]}
latches:
  lvl:
    values: [off, on]
    initial: off
    reset_after: 3h
    events:
      press: {topic: t/btn, field: action, equals: single}
    transitions:
      - {on: press, from: [off], to: "on"}
outputs:
  lamp:
    topic: t/lamp/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    min_duration: {ON: 5m, OFF: 10m}
    observed: relay
    policies:
      - {name: wanted, when: want, state: ON}
  plain:
    topic: t/plain/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: wanted, when: want, state: ON}
`

var h0 = time.Date(2026, 11, 2, 15, 0, 0, 0, zone)

func TestHoldMinDuration(t *testing.T) {
	c := loadCfg(t, holdConfig, nil)
	s, _ := engine.Restore(c, engine.Snapshot{Outputs: map[string]engine.Entry{
		"lamp": {Value: "ON", ChangedAt: h0}, "plain": {Value: "ON", ChangedAt: h0}}})
	at := h0.Add(2 * time.Minute)
	s, res := engine.Step(c, s, at, msg("t/w", `{"on":false}`))
	if res.Desired["lamp"] != "ON" || res.Desired["plain"] != "OFF" {
		t.Errorf("desired %v", res.Desired)
	}
	if len(res.Publications) != 1 || res.Publications[0].Output != "plain" {
		t.Errorf("publications %+v", res.Publications)
	}
	if want := h0.Add(5 * time.Minute); !res.Deadline.Equal(want) {
		t.Errorf("deadline %v, want %v", res.Deadline, want)
	}
	tr := res.Traces[0]
	if !tr.HeldUntil.Equal(h0.Add(5*time.Minute)) || tr.Desired != "ON" {
		t.Errorf("trace %+v", tr)
	}
	// The default decided: a last line carries the marker.
	got := engine.FormatTrace(tr)
	if !strings.HasSuffix(got, "\n  default -> OFF  held until 2026-11-02T15:05:00+01:00") {
		t.Errorf("trace:\n%s", got)
	}
	// Exact end of the hold: released, changed_at moves.
	s, res = engine.Step(c, s, h0.Add(5*time.Minute), engine.Deadline{})
	if res.Desired["lamp"] != "OFF" || len(res.Publications) != 1 || res.Publications[0].Output != "lamp" {
		t.Errorf("release: %+v", res)
	}
	if e := engine.Export(s).Outputs["lamp"]; e.Value != "OFF" || !e.ChangedAt.Equal(h0.Add(5*time.Minute)) {
		t.Errorf("entry %+v", e)
	}
	// Now OFF with 10m as the duration of OFF: a request to turn ON is held until 15:15.
	_, res = engine.Step(c, s, h0.Add(6*time.Minute), msg("t/w", `{"on":true}`))
	if res.Desired["lamp"] != "OFF" || !res.Deadline.Equal(h0.Add(15*time.Minute)) {
		t.Errorf("hold off: %v %v", res.Desired, res.Deadline)
	}
	got = engine.FormatTrace(res.Traces[0])
	if !strings.Contains(got, "<- decides ON, held until 2026-11-02T15:15:00+01:00") {
		t.Errorf("trace:\n%s", got)
	}
}

func TestHoldNeverOnFirstCommand(t *testing.T) {
	c := loadCfg(t, holdConfig, nil)
	_, res := engine.Step(c, fresh(t, c), h0, engine.Reconnect{})
	if res.Desired["lamp"] != "OFF" || len(res.Publications) != 2 || !res.Traces[0].HeldUntil.IsZero() {
		t.Errorf("first step: %+v", res)
	}
}

func TestHoldObservedAndReconnect(t *testing.T) {
	c := loadCfg(t, holdConfig, nil)
	s, _ := engine.Restore(c, engine.Snapshot{
		Inputs:  map[string]engine.Entry{"want": {Value: false, ChangedAt: h0}, "relay": {Value: "ON", ChangedAt: h0}},
		Outputs: map[string]engine.Entry{"lamp": {Value: "ON", ChangedAt: h0}, "plain": {Value: "OFF", ChangedAt: h0}}})
	at := h0.Add(time.Minute)
	// The device reports OFF during the hold: the command is sent again.
	s2, res := engine.Step(c, s, at, msg("t/r", `{"state":"OFF"}`))
	if len(res.Publications) != 1 || res.Publications[0].Reason != "observed" || res.Publications[0].State != "ON" {
		t.Errorf("observed: %+v", res.Publications)
	}
	if e := engine.Export(s2).Outputs["lamp"]; !e.ChangedAt.Equal(h0) {
		t.Errorf("changed_at moved: %v", e.ChangedAt)
	}
	// Reconnect during the hold publishes the commanded state.
	_, res = engine.Step(c, s, at, engine.Reconnect{})
	var lamp *engine.Publication
	for i := range res.Publications {
		if res.Publications[i].Output == "lamp" {
			lamp = &res.Publications[i]
		}
	}
	if lamp == nil || lamp.State != "ON" || lamp.Reason != "reconnect" {
		t.Errorf("reconnect: %+v", res.Publications)
	}
}

func TestLatchResetDeadlineAndInspect(t *testing.T) {
	c := loadCfg(t, holdConfig, nil)
	s, _ := engine.Restore(c, engine.Snapshot{Latches: map[string]engine.Entry{"lvl": {Value: "on", ChangedAt: h0.Add(-3 * time.Hour)}}})
	// Expired at the start of the Step, so nothing to report from the latch.
	_, res := engine.Step(c, s, h0, engine.Inspect{})
	if !res.Deadline.IsZero() {
		t.Errorf("expired latch reported %v", res.Deadline)
	}
	s, _ = engine.Restore(c, engine.Snapshot{Latches: map[string]engine.Entry{"lvl": {Value: "on", ChangedAt: h0.Add(-2 * time.Hour)}}})
	before := engine.Export(s)
	s2, res := engine.Step(c, s, h0, engine.Inspect{})
	if want := h0.Add(time.Hour); !res.Deadline.Equal(want) {
		t.Errorf("deadline %v, want %v", res.Deadline, want)
	}
	if !reflect.DeepEqual(engine.Export(s2), before) {
		t.Error("Inspect changed the state")
	}
	// The Deadline Step returns the latch to initial at the logical instant.
	s3, _ := engine.Step(c, s, h0.Add(time.Hour), engine.Deadline{})
	if e := engine.Export(s3).Latches["lvl"]; e.Value != "off" || !e.ChangedAt.Equal(h0.Add(time.Hour)) {
		t.Errorf("latch %+v", e)
	}
	// A press restarts the clock from its final state.
	s4, _ := engine.Restore(c, engine.Snapshot{})
	_, res = engine.Step(c, s4, h0, msg("t/btn", `{"action":"single"}`))
	if want := h0.Add(3 * time.Hour); !res.Deadline.Equal(want) {
		t.Errorf("after press: %v, want %v", res.Deadline, want)
	}
}

func TestDeadlineFromTimeFunctionsInPolicies(t *testing.T) {
	c := loadCfg(t, `inputs:
  pir: {topic: t/p, field: occ, type: bool}
outputs:
  lamp:
    topic: t/l/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: recent, when: 'since(pir, true) < duration("3m")', state: ON}
`, nil)
	at := time.Date(2026, 11, 2, 22, 1, 0, 0, zone)
	s, _ := engine.Restore(c, engine.Snapshot{
		Inputs: map[string]engine.Entry{"pir": {Value: false, ChangedAt: at}},
		Since:  map[engine.SinceKey]time.Time{{Name: "pir", Value: true}: at},
	})
	s, res := engine.Step(c, s, at, engine.Deadline{})
	if res.Desired["lamp"] != "ON" || !res.Deadline.Equal(at.Add(3*time.Minute)) {
		t.Errorf("%v %v", res.Desired, res.Deadline)
	}
	_, res = engine.Step(c, s, at.Add(3*time.Minute), engine.Deadline{})
	if res.Desired["lamp"] != "OFF" || !res.Deadline.IsZero() {
		t.Errorf("%v %v", res.Desired, res.Deadline)
	}
}

const derivedOnlyConfig = `inputs:
  pir: {topic: t/p, field: occ, type: bool}
derived:
  night: 'time_between("23:00", "06:00")'
outputs:
  lamp:
    topic: t/lamp/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
`

func TestDerivedOnlyChangeSetsStateChanged(t *testing.T) {
	c := loadCfg(t, derivedOnlyConfig, nil)
	s, _ := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	s, res := engine.Step(c, s, t0.Add(time.Minute), engine.Deadline{})
	if res.StateChanged {
		t.Fatal("a Step with no change reports StateChanged")
	}
	_, res = engine.Step(c, s, time.Date(2026, 11, 2, 23, 30, 0, 0, zone), engine.Deadline{})
	if res.Derived["night"] != true || len(res.Publications) != 0 || !res.StateChanged {
		t.Errorf("night=%v publications=%d changed=%v", res.Derived["night"], len(res.Publications), res.StateChanged)
	}
}

func TestNonFiniteDerivedIsNotExported(t *testing.T) {
	c := loadCfg(t, `inputs:
  a: {topic: t/a, field: v, type: number}
derived:
  ratio: a / 0
outputs:
  lamp: {topic: t/lamp/set, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF}
`, nil)
	s, _ := engine.Step(c, fresh(t, c), t0, msg("t/a", `{"v":3}`))
	if v, ok := engine.Export(s).Derived["ratio"]; ok {
		t.Errorf("non-finite derived exported: %v", v)
	}
}

const durationConfig = `inputs:
  want: {topic: t/w, field: mode, type: string, values: [heating, low, high, off]}
  report: {topic: t/r, field: mode, type: string}
outputs:
  boiler:
    topic: t/boiler/set
    observed: report
    states:
      idle: {mode: idle}
      heating: {mode: heating}
      low: {mode: low}
      high: {mode: high}
    default: idle
    min_duration: {idle: 15m, low: 10m}
    policies:
      - {name: heat, when: want == "heating", state: heating}
      - {name: low, when: want == "low", state: low}
      - {name: high, when: want == "high", state: high}
`

// restoreBoiler returns the state of durationConfig with boiler commanded the
// given state at h0.
func restoreBoiler(t *testing.T, c *engine.Compiled, state string) engine.State {
	t.Helper()
	s, warns := engine.Restore(c, engine.Snapshot{Outputs: map[string]engine.Entry{"boiler": {Value: state, ChangedAt: h0}}})
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	return s
}

func want(mode string) engine.Message { return msg("t/w", `{"mode":"`+mode+`"}`) }

// published returns the states published by res, joined by spaces.
func published(res engine.Result) string {
	var states []string
	for _, p := range res.Publications {
		states = append(states, p.State)
	}
	return strings.Join(states, " ")
}

func TestMinDurationHoldAndRelease(t *testing.T) {
	c := loadCfg(t, durationConfig, nil)
	end := h0.Add(15 * time.Minute)
	s, res := engine.Step(c, restoreBoiler(t, c, "idle"), h0.Add(5*time.Minute), want("heating"))
	if res.Desired["boiler"] != "idle" || published(res) != "" || !res.Deadline.Equal(end) {
		t.Errorf("held: desired %v, published %q, deadline %v", res.Desired, published(res), res.Deadline)
	}
	early, res := engine.Step(c, s, end.Add(-time.Nanosecond), engine.Deadline{})
	if published(res) != "" || !res.Deadline.Equal(end) {
		t.Errorf("before the end: published %q, deadline %v", published(res), res.Deadline)
	}
	_, res = engine.Step(c, early, end, engine.Deadline{})
	if published(res) != "heating" || !res.Deadline.IsZero() {
		t.Errorf("released: published %q, deadline %v", published(res), res.Deadline)
	}

	// The request ended meanwhile: nothing is published.
	s, _ = engine.Step(c, s, h0.Add(10*time.Minute), want("off"))
	_, res = engine.Step(c, s, end, engine.Deadline{})
	if res.Desired["boiler"] != "idle" || published(res) != "" || !res.Traces[0].HeldUntil.IsZero() {
		t.Errorf("request gone: desired %v, published %q, trace %+v", res.Desired, published(res), res.Traces[0])
	}
}

// The state requested at the end of the hold applies, after the same hold.
func TestMinDurationRequestChanged(t *testing.T) {
	c := loadCfg(t, durationConfig, nil)
	end := h0.Add(10 * time.Minute)
	s := restoreBoiler(t, c, "low")
	var res engine.Result
	for i, mode := range []string{"high", "off"} {
		s, res = engine.Step(c, s, h0.Add(time.Duration(i+1)*time.Minute), want(mode))
		if res.Desired["boiler"] != "low" || published(res) != "" || !res.Deadline.Equal(end) {
			t.Errorf("%s: desired %v, published %q, deadline %v", mode, res.Desired, published(res), res.Deadline)
		}
	}
	_, res = engine.Step(c, s, end, engine.Deadline{})
	if published(res) != "idle" {
		t.Errorf("released: published %q, want idle", published(res))
	}
}

func TestMinDurationStateWithoutOne(t *testing.T) {
	c := loadCfg(t, durationConfig, nil)
	for _, state := range []string{"heating", "high"} {
		_, res := engine.Step(c, restoreBoiler(t, c, state), h0, want("low"))
		if published(res) != "low" || !res.Traces[0].HeldUntil.IsZero() {
			t.Errorf("%s: published %q, trace %+v", state, published(res), res.Traces[0])
		}
	}
}

// The duration counts from the last change, across a restart.
func TestMinDurationAfterRestart(t *testing.T) {
	c := loadCfg(t, durationConfig, nil)
	before, _ := engine.Step(c, restoreBoiler(t, c, "idle"), h0.Add(5*time.Minute), want("off"))
	restarted, warns := engine.Restore(c, engine.Export(before))
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	at := h0.Add(8 * time.Minute)
	_, res := engine.Step(c, restarted, at, want("heating"))
	if res.Desired["boiler"] != "idle" || res.Deadline.Sub(at) != 7*time.Minute {
		t.Errorf("desired %v, %v left, want 7m", res.Desired, res.Deadline.Sub(at))
	}
}

// A held decision names the requested state among more than two, whether a
// policy or default decides.
func TestMinDurationTrace(t *testing.T) {
	c := loadCfg(t, durationConfig, nil)
	s := restoreBoiler(t, c, "low")

	_, res := engine.Step(c, s, h0, want("high"))
	got := engine.FormatTrace(res.Traces[0])
	wantTrace := `boiler = low (current: low)
  [1] heat  want == "heating"   -> FALSE
  [2] low   want == "low"       -> FALSE
  [3] high  want == "high"      -> TRUE   <- decides high, held until 2026-11-02T15:10:00+01:00`
	if got != wantTrace {
		t.Errorf("policy:\n%s\nwant:\n%s", got, wantTrace)
	}

	_, res = engine.Step(c, s, h0, want("off"))
	got = engine.FormatTrace(res.Traces[0])
	wantTrace = `boiler = low (current: low)
  [1] heat  want == "heating"   -> FALSE
  [2] low   want == "low"       -> FALSE
  [3] high  want == "high"      -> FALSE
  default -> idle  held until 2026-11-02T15:10:00+01:00`
	if got != wantTrace {
		t.Errorf("default:\n%s\nwant:\n%s", got, wantTrace)
	}

	// Not held: the format is unchanged.
	_, res = engine.Step(c, s, h0.Add(10*time.Minute), want("high"))
	if got := engine.FormatTrace(res.Traces[0]); !strings.HasSuffix(got, "-> TRUE   <- decides") {
		t.Errorf("released:\n%s", got)
	}
}

// After a restart, neither the Reconnect Step nor an observed report waits for
// the hold, and neither moves changed_at.
func TestMinDurationReconnectAndObserved(t *testing.T) {
	c := loadCfg(t, durationConfig, nil)
	at := h0.Add(8 * time.Minute)
	check := func(step string, s engine.State, res engine.Result, want string) {
		t.Helper()
		if published(res) != want {
			t.Errorf("%s: published %q, want %q", step, published(res), want)
		}
		if want != "" && len(res.Publications) == 1 && string(res.Publications[0].Payload) != `{"mode":"idle"}` {
			t.Errorf("%s: payload %s", step, res.Publications[0].Payload)
		}
		if e := engine.Export(s).Outputs["boiler"]; e.Value != "idle" || !e.ChangedAt.Equal(h0) {
			t.Errorf("%s: entry %+v", step, e)
		}
	}
	s, res := engine.Step(c, restoreBoiler(t, c, "idle"), at, engine.Reconnect{})
	check("reconnect", s, res, "idle")
	s, res = engine.Step(c, s, at, want("heating"))
	check("request", s, res, "")
	s, res = engine.Step(c, s, at, msg("t/r", `{"mode":"heating"}`))
	check("observed", s, res, "idle")
	if res.Deadline.Sub(at) != 7*time.Minute {
		t.Errorf("%v left, want 7m", res.Deadline.Sub(at))
	}
}
