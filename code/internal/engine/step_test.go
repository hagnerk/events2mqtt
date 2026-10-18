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
    default: OFF
    policies:
      - {name: dark, when: 'sun_below_horizon()', state: ON}
  clock_lamp:
    topic: t/clock/set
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
