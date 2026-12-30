package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/config"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

const inspectConfig = `inputs:
  pir:
    topic: z/pir
    field: occupancy
    type: bool
  temp:
    topic: z/temp
    field: temperature
    type: number
  never_seen:
    topic: z/ns
    field: v
    type: string
derived:
  recent: since(pir, true) < duration("3m")
latches:
  level:
    values: [off, on]
    initial: off
    reset_after: 1h
    events:
      press: {topic: z/btn, field: action, equals: single}
    transitions:
      - {on: press, from: [off], to: on}
outputs:
  lamp:
    topic: z/lamp/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    min_duration: {ON: 10m}
    policies:
      - {name: recent-motion, when: recent, state: ON}
      - {name: switch, when: 'level == "on"', state: ON}
`

type inspectEnv struct {
	env   map[string]string
	state string
	clk   *clock.Forged
}

func newInspectEnv(t *testing.T, now time.Time) inspectEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(cfg, []byte(inspectConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	return inspectEnv{
		env: map[string]string{
			config.EnvTimezone: "Europe/Paris", config.EnvConfig: cfg, config.EnvStateFile: state,
		},
		state: state,
		clk:   clock.NewForged(now),
	}
}

func (e inspectEnv) run(t *testing.T, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	lookup := func(name string) (string, bool) { v, ok := e.env[name]; return v, ok }
	code := runWith(e.clk, args, &stdout, &stderr, lookup,
		config.WithLocaltimePath(filepath.Join(t.TempDir(), "missing")))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (e inspectEnv) save(t *testing.T, zone *time.Location, snap engine.Snapshot) {
	t.Helper()
	if err := store.New(e.state, zone).Save(snap); err != nil {
		t.Fatal(err)
	}
}

func paris(t *testing.T) *time.Location {
	t.Helper()
	z, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	return z
}

func TestStatus(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, z)
	e := newInspectEnv(t, now)
	last := now.Add(-time.Minute)
	e.save(t, z, engine.Snapshot{
		Inputs: map[string]engine.Entry{
			"pir":  {Value: false, ChangedAt: last},
			"temp": {Value: 19.5, ChangedAt: last.Add(-time.Hour)},
		},
		Latches: map[string]engine.Entry{"level": {Value: "on", ChangedAt: now.Add(-30 * time.Minute)}},
		Outputs: map[string]engine.Entry{"lamp": {Value: "ON", ChangedAt: last}},
		Since:   map[engine.SinceKey]time.Time{{Name: "pir", Value: true}: last},
	})
	r := e.run(t, "status")
	want := `time zone: Europe/Paris
as of: 2026-10-18T12:00:00+02:00

inputs
  pir = false (changed 2026-10-18T11:59:00+02:00)
  temp = 19.5 (changed 2026-10-18T10:59:00+02:00)
  never_seen = nil (never seen)

latches
  level = on (changed 2026-10-18T11:30:00+02:00)

derived states
  recent = true

outputs
  lamp = ON (changed 2026-10-18T11:59:00+02:00)
`
	if r.code != exitOK || r.stdout != want || r.stderr != "" {
		t.Errorf("code=%d stderr=%q stdout:\n%s\nwant:\n%s", r.code, r.stderr, r.stdout, want)
	}
}

// An expired latch shows its value after expiry, and status never writes.
func TestStatusSeesLatchExpiryAndDoesNotWrite(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, z)
	e := newInspectEnv(t, now)
	e.save(t, z, engine.Snapshot{
		Latches: map[string]engine.Entry{"level": {Value: "on", ChangedAt: now.Add(-3 * time.Hour)}},
	})
	before, _ := os.ReadFile(e.state)
	r := e.run(t, "status")
	if !strings.Contains(r.stdout, "level = off (changed 2026-10-18T10:00:00+02:00)") {
		t.Errorf("stdout:\n%s", r.stdout)
	}
	after, _ := os.ReadFile(e.state)
	if string(before) != string(after) {
		t.Error("status wrote the state file")
	}
}

func TestStatusWithoutStateFile(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	r := e.run(t, "status")
	if r.code != exitOK || r.stderr != "" {
		t.Fatalf("code=%d stderr=%q", r.code, r.stderr)
	}
	for _, want := range []string{"pir = nil (never seen)", "level = off (initial, never changed)", "recent = false", "lamp = none (never commanded)"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	if _, err := os.Stat(e.state); err == nil {
		t.Error("status created the state file")
	}
}

func TestStatusWarnsAboutDroppedEntries(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	content := `{"version":1,"inputs":{"ghost":{"value":true,"changed_at":"2026-10-18T10:00:00Z"}}}`
	if err := os.WriteFile(e.state, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, "status")
	if r.code != exitOK || !strings.Contains(r.stderr, "level=WARN") || !strings.Contains(r.stderr, "ghost") {
		t.Errorf("code=%d stderr=%q", r.code, r.stderr)
	}
	after, _ := os.ReadFile(e.state)
	if string(after) != content {
		t.Error("status rewrote the state file")
	}
}

func TestStatusUnreadableStateFile(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	if err := os.WriteFile(e.state, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, "status")
	if r.code != exitOK || !strings.Contains(r.stderr, "state file") || !strings.Contains(r.stdout, "pir = nil") {
		t.Errorf("code=%d stderr=%q stdout=%q", r.code, r.stderr, r.stdout)
	}
}

func TestExplain(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, z)
	e := newInspectEnv(t, now)
	e.save(t, z, engine.Snapshot{
		Inputs:  map[string]engine.Entry{"pir": {Value: false, ChangedAt: now.Add(-time.Minute)}},
		Outputs: map[string]engine.Entry{"lamp": {Value: "ON", ChangedAt: now.Add(-time.Minute)}},
		Since:   map[engine.SinceKey]time.Time{{Name: "pir", Value: true}: now.Add(-time.Minute)},
	})
	r := e.run(t, "explain", "lamp")
	want := `time zone: Europe/Paris
as of: 2026-10-18T12:00:00+02:00
lamp = ON (current: ON)
  [1] recent-motion  recent          -> TRUE   <- decides
  [2] switch         level == "on"   -> FALSE  (ignored)
`
	if r.code != exitOK || r.stdout != want || r.stderr != "" {
		t.Errorf("code=%d stderr=%q stdout:\n%s\nwant:\n%s", r.code, r.stderr, r.stdout, want)
	}
}

func TestExplainShowsHold(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, z)
	e := newInspectEnv(t, now)
	// Commanded ON a minute ago and motion is long gone: the duration of ON holds it.
	e.save(t, z, engine.Snapshot{
		Inputs:  map[string]engine.Entry{"pir": {Value: false, ChangedAt: now.Add(-time.Hour)}},
		Outputs: map[string]engine.Entry{"lamp": {Value: "ON", ChangedAt: now.Add(-time.Minute)}},
		Since:   map[engine.SinceKey]time.Time{{Name: "pir", Value: true}: now.Add(-time.Hour)},
	})
	r := e.run(t, "explain", "lamp")
	if r.code != exitOK || !strings.Contains(r.stdout, "held until 2026-10-18T12:09:00+02:00") {
		t.Errorf("code=%d stdout:\n%s", r.code, r.stdout)
	}
}

// With more than two states, explain names the requested state, whether a
// policy or default decides.
func TestExplainShowsRequestedState(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, z)
	const fan = `inputs:
  humidity: {topic: z/h, field: humidity, type: number}
  motion: {topic: z/m, field: occupancy, type: bool}
outputs:
  fan:
    topic: z/fan/set
    states: {off: {speed: off}, low: {speed: low}, high: {speed: high}}
    default: off
    min_duration: {low: 10m}
    policies:
      - {name: humid, when: humidity > 70, state: high}
      - {name: presence, when: motion, state: low}
`
	for _, tc := range []struct {
		name     string
		humidity float64
		motion   bool
		want     string
	}{
		{"policy", 80, true, `fan = low (current: low)
  [1] humid     humidity > 70   -> TRUE   <- decides high, held until 2026-12-30T15:06:00+01:00
  [2] presence  motion          -> TRUE   (ignored)
`},
		{"default", 50, false, `fan = low (current: low)
  [1] humid     humidity > 70   -> FALSE
  [2] presence  motion          -> FALSE
  default -> off  held until 2026-12-30T15:06:00+01:00
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newInspectEnv(t, now)
			if err := os.WriteFile(e.env[config.EnvConfig], []byte(fan), 0o644); err != nil {
				t.Fatal(err)
			}
			e.save(t, z, engine.Snapshot{
				Inputs: map[string]engine.Entry{
					"humidity": {Value: tc.humidity, ChangedAt: now.Add(-time.Hour)},
					"motion":   {Value: tc.motion, ChangedAt: now.Add(-time.Hour)},
				},
				Outputs: map[string]engine.Entry{"fan": {Value: "low", ChangedAt: now.Add(-4 * time.Minute)}},
			})
			r := e.run(t, "explain", "fan")
			want := "time zone: Europe/Paris\nas of: 2026-12-30T15:00:00+01:00\n" + tc.want
			if r.code != exitOK || r.stdout != want || r.stderr != "" {
				t.Errorf("code=%d stderr=%q stdout:\n%s\nwant:\n%s", r.code, r.stderr, r.stdout, want)
			}
		})
	}
}

func TestExplainUnknownOutput(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	r := e.run(t, "explain", "boiler")
	if r.code != exitError || r.stdout != "" || !strings.Contains(r.stderr, `unknown output "boiler" (declared outputs: lamp)`) {
		t.Errorf("code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
}

func TestInspectCommandsRefuseInvalidRules(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	if err := os.WriteFile(e.env[config.EnvConfig], []byte(invalidConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"status"}, {"explain", "lamp"}} {
		r := e.run(t, args...)
		if r.code != exitError || r.stdout != "" || !strings.Contains(r.stderr, `unknown key "tpe"`) {
			t.Errorf("%v: code=%d stdout=%q stderr=%q", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestInspectCommandsMissingSettings(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	delete(e.env, config.EnvStateFile)
	r := e.run(t, "status")
	if r.code != exitError || !strings.Contains(r.stderr, config.EnvStateFile) {
		t.Errorf("code=%d stderr=%q", r.code, r.stderr)
	}
}

// status and explain read no MQTT setting, so a broken one does not matter.
func TestInspectCommandsIgnoreBrokerSettings(t *testing.T) {
	e := newInspectEnv(t, time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC))
	e.env[config.EnvMQTTPort], e.env[config.EnvDryRun] = "abc", "maybe"
	for _, args := range [][]string{{"status"}, {"explain", "lamp"}} {
		if r := e.run(t, args...); r.code != exitOK {
			t.Errorf("%v: code=%d stderr=%q", args, r.code, r.stderr)
		}
	}
}

func TestStatusAndExplainShowAValue(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, z)
	e := newInspectEnv(t, now)
	cfg := `inputs:
  temp: {topic: z/temp, field: temperature, type: number}
outputs:
  valve: {topic: z/valve/set, value: temp, field: external_temperature_input}
  unsent: {topic: z/other/set, value: temp, field: t}
`
	if err := os.WriteFile(e.env[config.EnvConfig], []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	last := now.Add(-time.Minute)
	e.save(t, z, engine.Snapshot{
		Inputs:  map[string]engine.Entry{"temp": {Value: 22.4, ChangedAt: last}},
		Outputs: map[string]engine.Entry{"valve": {Value: 22.3, ChangedAt: last}},
	})
	r := e.run(t, "status")
	want := `outputs
  valve = 22.3 (changed 2026-10-18T11:59:00+02:00)
  unsent = none (never commanded)
`
	if r.code != exitOK || !strings.HasSuffix(r.stdout, want) || r.stderr != "" {
		t.Errorf("code=%d stderr=%q stdout:\n%s", r.code, r.stderr, r.stdout)
	}
	r = e.run(t, "explain", "valve")
	want = `valve = 22.4 (current: 22.3)
  value: temp
`
	if r.code != exitOK || !strings.HasSuffix(r.stdout, want) || r.stderr != "" {
		t.Errorf("code=%d stderr=%q stdout:\n%s", r.code, r.stderr, r.stdout)
	}
}

// A state is shown by its name, not by its payload.
func TestStatusAndExplainShowANamedState(t *testing.T) {
	z := paris(t)
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, z)
	e := newInspectEnv(t, now)
	if err := os.WriteFile(e.env[config.EnvConfig], []byte(`inputs:
  mode: {topic: z/mode, field: mode, type: string}
outputs:
  sensor:
    topic: z/trv/set
    default: local
    states:
      local: {temperature_sensor_select: local_temperature}
      remote: {temperature_sensor_select: remote_temperature}
    policies:
      - {name: online, when: mode == "online", state: remote}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	e.save(t, z, engine.Snapshot{
		Inputs:  map[string]engine.Entry{"mode": {Value: "online", ChangedAt: now.Add(-time.Minute)}},
		Outputs: map[string]engine.Entry{"sensor": {Value: "local", ChangedAt: now.Add(-time.Minute)}},
	})
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "\n  sensor = local (changed 2026-10-18T11:59:00+02:00)\n"},
		{[]string{"explain", "sensor"}, "\nsensor = remote (current: local)\n"},
	} {
		r := e.run(t, tc.args...)
		if r.code != exitOK || r.stderr != "" || !strings.Contains(r.stdout, tc.want) || strings.Contains(r.stdout, "temperature") {
			t.Errorf("%v: code=%d stderr=%q stdout:\n%s", tc.args, r.code, r.stderr, r.stdout)
		}
	}
}
