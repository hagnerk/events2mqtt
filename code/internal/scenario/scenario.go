// Package scenario replays YAML behavior fixtures against the engine under a
// forged clock (AD-14). It is test support: the binary never imports it.
package scenario

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/rules"
)

type fixture struct {
	Settings  settings   `yaml:"settings"`
	Config    yaml.Node  `yaml:"config"`
	Scenarios []scenario `yaml:"scenarios"`
}

type settings struct {
	Timezone  string   `yaml:"timezone"`
	Latitude  *float64 `yaml:"latitude"`
	Longitude *float64 `yaml:"longitude"`
}

type scenario struct {
	Name   string               `yaml:"name"`
	Skip   string               `yaml:"skip"`
	At     string               `yaml:"at"`
	Given  map[string]yaml.Node `yaml:"given"`
	Events []event              `yaml:"events"`
	Expect map[string]string    `yaml:"expect"`
	Then   []step               `yaml:"then"`
}

type step struct {
	At     string               `yaml:"at"`
	Set    map[string]yaml.Node `yaml:"set"`
	Events []event              `yaml:"events"`
	Expect map[string]string    `yaml:"expect"`
}

type event struct {
	Topic    string         `yaml:"topic"`
	Payload  map[string]any `yaml:"payload"`
	Retained bool           `yaml:"retained"`
}

// RunFile replays every scenario of the fixture at path as a subtest of t.
func RunFile(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&fx); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if fx.Settings.Timezone == "" {
		t.Fatalf("%s: settings.timezone is required", path)
	}
	zone, err := time.LoadLocation(fx.Settings.Timezone)
	if err != nil {
		t.Fatalf("%s: settings.timezone %q: %v", path, fx.Settings.Timezone, err)
	}
	var coords *engine.Coordinates
	if fx.Settings.Latitude != nil && fx.Settings.Longitude != nil {
		coords = &engine.Coordinates{Latitude: *fx.Settings.Latitude, Longitude: *fx.Settings.Longitude}
	}
	cfgPath := configPath(t, path, &fx.Config)
	compiled, err := rules.Load(cfgPath, zone, coords)
	if err != nil {
		t.Fatalf("%s: configuration: %v", path, err)
	}
	for _, sc := range fx.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			if sc.Skip != "" {
				t.Skip(sc.Skip)
			}
			run(t, compiled, zone, sc)
		})
	}
}

// configPath returns the configuration file: the scalar relative to the
// fixture, or a temp file holding the inline mapping.
func configPath(t *testing.T, fixturePath string, n *yaml.Node) string {
	t.Helper()
	switch n.Kind {
	case yaml.ScalarNode:
		return filepath.Join(filepath.Dir(fixturePath), n.Value)
	case yaml.MappingNode:
		out, err := yaml.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, out, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Fatalf("%s: config must be a path or a mapping", fixturePath)
	return ""
}

type runner struct {
	t        *testing.T
	c        *engine.Compiled
	zone     *time.Location
	clock    *clock.Forged
	state    engine.State
	last     engine.Result
	inputs   map[string]engine.InputDef
	sortedIn []string
}

func run(t *testing.T, c *engine.Compiled, zone *time.Location, sc scenario) {
	r := &runner{t: t, c: c, zone: zone, inputs: map[string]engine.InputDef{}}
	for _, in := range c.Inputs() {
		r.inputs[in.Name] = in
		r.sortedIn = append(r.sortedIn, in.Name)
	}
	sort.Strings(r.sortedIn)
	at := r.instant(sc.At)
	r.clock = clock.NewForged(at)

	snap := r.snapshot(sc.Given, at)
	state, warnings := engine.Restore(c, snap)
	r.state = state
	for _, w := range warnings {
		t.Errorf("restore: %v", w)
	}
	if t.Failed() {
		t.FailNow()
	}
	r.step(engine.Reconnect{})
	r.events(sc.Events)
	r.expect(sc.Expect)

	for _, st := range sc.Then {
		target := r.instant(st.At)
		if target.Before(r.clock.Now()) {
			t.Fatalf("then at %s is before the clock (%s)", st.At, r.clock.Now().In(zone).Format(time.RFC3339))
		}
		for !r.last.Deadline.IsZero() && !r.last.Deadline.After(target) {
			d := r.last.Deadline
			if !d.After(r.clock.Now()) {
				t.Fatalf("deadline %s is not after %s", d, r.clock.Now())
			}
			r.clock.AdvanceTo(d)
			r.step(engine.Deadline{})
		}
		r.clock.AdvanceTo(target)
		r.set(st.Set)
		r.events(st.Events)
		r.expect(st.Expect)
	}
}

func (r *runner) step(trigger engine.Trigger) {
	var res engine.Result
	r.state, res = engine.Step(r.c, r.state, r.clock.Now(), trigger)
	for _, w := range res.Warnings {
		r.t.Logf("warning: %v", w)
	}
	r.last = res
}

func (r *runner) events(evs []event) {
	for _, e := range evs {
		payload, err := json.Marshal(e.Payload)
		if err != nil {
			r.t.Fatal(err)
		}
		r.step(engine.Message{Topic: e.Topic, Payload: payload, Retained: e.Retained})
	}
}

// set sends one synthetic message per topic, inputs in name order.
func (r *runner) set(values map[string]yaml.Node) {
	var topics []string
	payloads := map[string]map[string]any{}
	for _, name := range r.sortedIn {
		n, ok := values[name]
		if !ok {
			continue
		}
		in := r.inputs[name]
		if _, seen := payloads[in.Topic]; !seen {
			payloads[in.Topic] = map[string]any{}
			topics = append(topics, in.Topic)
		}
		payloads[in.Topic][in.Field] = r.scalar(name, &n)
	}
	for name := range values {
		if _, ok := r.inputs[name]; !ok {
			r.t.Fatalf("set: %q is not an input", name)
		}
	}
	for _, topic := range topics {
		payload, err := json.Marshal(payloads[topic])
		if err != nil {
			r.t.Fatal(err)
		}
		r.step(engine.Message{Topic: topic, Payload: payload})
	}
}

func (r *runner) expect(want map[string]string) {
	r.t.Helper()
	snap := engine.Export(r.state)
	outputNames := map[string]bool{}
	for _, o := range r.c.Outputs() {
		outputNames[o.Name] = true
	}
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !outputNames[name] {
			r.t.Fatalf("expect: %q is not an output", name)
		}
		got, same := "none", want[name] == "none"
		if e, ok := snap.Outputs[name]; ok {
			got = fmt.Sprint(e.Value)
			same = got == want[name]
			// A value output: compare as numbers, however the fixture writes it.
			if f, isNumber := e.Value.(float64); isNumber {
				w, err := strconv.ParseFloat(want[name], 64)
				same = err == nil && w == f
			}
		}
		if !same {
			r.t.Errorf("at %s: output %s = %s, want %s", r.clock.Now().In(r.zone).Format(time.RFC3339), name, got, want[name])
		}
	}
}

// instant parses a fixture timestamp: RFC 3339 with an offset, or a local
// time in the fixture zone.
func (r *runner) instant(s string) time.Time {
	r.t.Helper()
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(r.zone)
	}
	t, err := time.ParseInLocation("2006-01-02T15:04:05", s, r.zone)
	if err != nil {
		r.t.Fatalf("bad timestamp %q", s)
	}
	return t
}

// scalar converts a fixture scalar: numbers become float64.
func (r *runner) scalar(name string, n *yaml.Node) any {
	r.t.Helper()
	if n.Kind != yaml.ScalarNode {
		r.t.Fatalf("%s: expected a plain value", name)
	}
	switch n.ShortTag() {
	case "!!bool":
		var b bool
		if err := n.Decode(&b); err != nil {
			r.t.Fatal(err)
		}
		return b
	case "!!int", "!!float":
		var f float64
		if err := n.Decode(&f); err != nil {
			r.t.Fatal(err)
		}
		return f
	}
	return n.Value
}

// snapshot builds the Snapshot of a scenario's given section. Derived states
// only take the since effect.
func (r *runner) snapshot(given map[string]yaml.Node, at time.Time) engine.Snapshot {
	r.t.Helper()
	snap := engine.Snapshot{
		Inputs:  map[string]engine.Entry{},
		Latches: map[string]engine.Entry{},
		Outputs: map[string]engine.Entry{},
		Since:   map[engine.SinceKey]time.Time{},
	}
	latches := map[string]bool{}
	for _, l := range r.c.Latches() {
		latches[l.Name] = true
	}
	outputs := map[string]bool{}
	for _, o := range r.c.Outputs() {
		outputs[o.Name] = true
	}
	derived := map[string]bool{}
	for _, d := range r.c.Derived() {
		derived[d.Name] = true
	}
	names := make([]string, 0, len(given))
	for name := range given {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		n := given[name]
		var value any
		since := at
		hasSince := false
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				switch n.Content[i].Value {
				case "value":
					value = r.scalar(name, n.Content[i+1])
				case "since":
					since = r.instant(n.Content[i+1].Value)
					hasSince = true
				default:
					r.t.Fatalf("given %s: unknown key %q", name, n.Content[i].Value)
				}
			}
			if !hasSince || value == nil {
				r.t.Fatalf("given %s: want value and since", name)
			}
		} else {
			value = r.scalar(name, &n)
		}
		if derived[name] {
			if !hasSince {
				r.t.Fatalf("given %s: a derived state only takes {value, since}", name)
			}
		}
		switch {
		case derived[name]:
		case latches[name]:
			snap.Latches[name] = engine.Entry{Value: value, ChangedAt: since}
		case outputs[name]:
			snap.Outputs[name] = engine.Entry{Value: value, ChangedAt: since}
		default:
			if _, ok := r.inputs[name]; !ok {
				r.t.Fatalf("given: unknown name %q", name)
			}
			snap.Inputs[name] = engine.Entry{Value: value, ChangedAt: since}
		}
		if hasSince {
			for _, k := range r.c.SinceKeys() {
				if k.Name == name && k.Value != value {
					snap.Since[k] = since
				}
			}
		}
	}
	return snap
}
