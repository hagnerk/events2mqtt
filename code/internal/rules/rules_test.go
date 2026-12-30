package rules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

var testCoords = &engine.Coordinates{Latitude: 48.58, Longitude: 7.75}

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// load writes content to a temp file and loads it; errors come back as the
// lines of Errors with the temp directory stripped.
func load(t *testing.T, content string, coords *engine.Coordinates) (*engine.Compiled, []string) {
	t.Helper()
	dir := t.TempDir()
	p := write(t, dir, "f.yaml", content)
	return loadPath(t, p, dir, coords)
}

func loadPath(t *testing.T, p, dir string, coords *engine.Coordinates) (*engine.Compiled, []string) {
	t.Helper()
	c, err := Load(p, time.UTC, coords)
	if err == nil {
		if c == nil {
			t.Fatal("nil Compiled without error")
		}
		return c, nil
	}
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("error is %T, want Errors", err)
	}
	if c != nil {
		t.Error("Compiled returned with errors")
	}
	var lines []string
	for _, e := range errs {
		lines = append(lines, strings.ReplaceAll(e.Error(), dir+string(filepath.Separator), ""))
	}
	return nil, lines
}

func wantErrors(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func wantContains(t *testing.T, got []string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		found := false
		for _, g := range got {
			found = found || strings.Contains(g, part)
		}
		if !found {
			t.Errorf("no error contains %q in:\n%s", part, strings.Join(got, "\n"))
		}
	}
}

const base = `inputs:
  temp: {topic: t/1, field: temp, type: number}
  mode: {topic: t/1, field: mode, type: string, values: [heat, idle]}
  pir: {topic: t/2, field: occ, type: bool}
`

func TestReferenceFile(t *testing.T) {
	c, errs := loadPath(t, "../../../docs/functional/example.yml", "", testCoords)
	if errs != nil {
		t.Fatalf("docs/functional/example.yml: %v", errs)
	}
	if n := len(c.Inputs()); n != 10 {
		t.Errorf("inputs = %d, want 10", n)
	}
	if n := len(c.Derived()); n != 7 {
		t.Errorf("derived = %d, want 7", n)
	}
	if n := len(c.Latches()); n != 2 {
		t.Errorf("latches = %d, want 2", n)
	}
	if n := len(c.Outputs()); n != 5 {
		t.Errorf("outputs = %d, want 5", n)
	}
	for _, d := range c.Derived() {
		if d.Expr.Kind != engine.KindBool {
			t.Errorf("derived %s: kind %v, want bool", d.Name, d.Expr.Kind)
		}
	}
	boiler := c.Outputs()[0]
	if boiler.Name != "boiler" || boiler.Observed != "boiler_relay_state" || boiler.MinOn != 5*time.Minute || len(boiler.Policies) != 4 {
		t.Errorf("boiler = %+v", boiler)
	}
	if l := c.Latches()[0]; l.Name != "kitchen_a" || l.ResetAfter != 3*time.Hour || len(l.Transitions) != 2 || l.Events[0].Equals != "single" {
		t.Errorf("kitchen_a = %+v", l)
	}
}

func TestReferenceFileNeedsCoordinates(t *testing.T) {
	_, errs := loadPath(t, "../../../docs/functional/example.yml", "", nil)
	wantContains(t, errs, `derived "night"`, "EVENTS2MQTT_LATITUDE and EVENTS2MQTT_LONGITUDE")
	if len(errs) != 1 {
		t.Errorf("want only the sun error (dependents are skipped), got:\n%s", strings.Join(errs, "\n"))
	}
}

// summary renders a model for comparison; compiled programs cannot be
// compared directly.
func summary(c *engine.Compiled) string {
	var b strings.Builder
	for _, in := range c.Inputs() {
		fmt.Fprintf(&b, "input %+v\n", in)
	}
	for _, d := range c.Derived() {
		fmt.Fprintf(&b, "derived %s %q %v %v\n", d.Name, d.Expr.Source, d.Expr.Kind, d.Expr.Refs)
	}
	for _, l := range c.Latches() {
		fmt.Fprintf(&b, "latch %s %v %s %v %v\n", l.Name, l.Values, l.Initial, l.ResetAfter, l.Events)
		for _, tr := range l.Transitions {
			when := ""
			if tr.When != nil {
				when = tr.When.Source
			}
			fmt.Fprintf(&b, "  %s %v %q %s\n", tr.On, tr.From, when, tr.To)
		}
	}
	for _, o := range c.Outputs() {
		fmt.Fprintf(&b, "output %s %s %s %v %v %s\n", o.Name, o.Topic, o.Default, o.MinOn, o.MinOff, o.Observed)
		for _, p := range o.Policies {
			fmt.Fprintf(&b, "  %s %q %s\n", p.Name, p.When.Source, p.State)
		}
	}
	return b.String()
}

func TestSplitEqualsMerged(t *testing.T) {
	single, errs := loadPath(t, "../../../docs/functional/example.yml", "", testCoords)
	if errs != nil {
		t.Fatal(errs)
	}
	data, err := os.ReadFile("../../../docs/functional/example.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	i := strings.Index(text, "\nderived:")
	k := strings.Index(text, "\noutputs:")
	// Three files in lexical order; a derived state moves to a file that
	// comes before its inputs would, which must not matter.
	dir := t.TempDir()
	write(t, dir, "a.yaml", text[:i])
	write(t, dir, "b.yml", text[i:k])
	write(t, dir, "c.yaml", text[k:])
	write(t, dir, "ignored.txt", "not: [yaml")
	if err := os.Mkdir(filepath.Join(dir, "sub.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	split, errs := loadPath(t, dir, dir, testCoords)
	if errs != nil {
		t.Fatal(errs)
	}
	if summary(single) != summary(split) {
		t.Errorf("split differs from single:\n%s\nvs\n%s", summary(split), summary(single))
	}
}

func TestDerivedOrder(t *testing.T) {
	c, errs := load(t, base+`derived:
  c: b
  b: a
  a: pir
  d: temp < 7
`, nil)
	if errs != nil {
		t.Fatal(errs)
	}
	var names []string
	for _, d := range c.Derived() {
		names = append(names, d.Name)
	}
	if got := strings.Join(names, ","); got != "a,b,c,d" {
		t.Errorf("order = %s, want a,b,c,d", got)
	}
}

func TestImmutable(t *testing.T) {
	c, errs := load(t, base+"derived:\n  hot: temp > 20\n", nil)
	if errs != nil {
		t.Fatal(errs)
	}
	c.Inputs()[1].Values[0] = "changed"
	c.Inputs()[0].Name = "changed"
	if c.Inputs()[1].Values[0] != "heat" || c.Inputs()[0].Name != "temp" {
		t.Error("an accessor exposed the internal state")
	}
	s := c.Schema()
	s["x"] = engine.Item{}
	if _, ok := c.Schema()["x"]; ok {
		t.Error("Schema exposed the internal state")
	}
	if _, ok := c.Schema()["hot"]; !ok {
		t.Error("Schema lacks the derived state")
	}
}

func TestUnknownKeys(t *testing.T) {
	_, errs := load(t, `scenarios: []
inputs:
  x:
    tpe: bool
    topic: a
    field: b
    type: bool
latches:
  l:
    values: [a, b]
    initial: a
    foo: 1
outputs:
  o:
    topic: t
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - name: p
        when: "true"
        state: ON
        extra: 1
`, nil)
	wantErrors(t, errs,
		`f.yaml:1: top level: unknown key "scenarios"`,
		`f.yaml:4: input "x": unknown key "tpe"`,
		`f.yaml:12: latch "l": unknown key "foo"`,
		`f.yaml:24: output "o", policy "p": unknown key "extra"`,
	)
}

func TestYAMLStructure(t *testing.T) {
	tests := []struct {
		name, src string
		want      string
	}{
		{"wrong kind top", "- a\n", `f.yaml:1: top level: expected a mapping, found a sequence`},
		{"wrong kind item", "inputs:\n  x: [a]\n", `f.yaml:2: input "x": expected a mapping, found a sequence`},
		{"wrong kind scalar", "inputs:\n  x:\n    topic: [a]\n", `f.yaml:3: input "x": key "topic": expected a scalar, found a sequence`},
		{"list as scalar", "latches:\n  l:\n    values: a\n", `f.yaml:3: latch "l": key "values": expected a sequence, found a scalar`},
		{"duplicate key", "inputs:\n  x: {topic: a, field: b, type: bool}\n  x: {topic: a, field: b, type: bool}\n", `f.yaml:3: top level: duplicate key "x" (first at line 2)`},
		{"duplicate field", "inputs:\n  x:\n    topic: a\n    topic: b\n    field: b\n    type: bool\n", `f.yaml:4: input "x": duplicate key "topic" (first at line 3)`},
		{"second document", "inputs: {}\n---\nderived: {}\n", `f.yaml:3: top level: a file holds a single YAML document, found a second one`},
		{"merge key", "inputs:\n  <<: {a: b}\n", `f.yaml:2: top level: merge keys (<<) are not supported`},
		{"syntax", "inputs: [\n", `f.yaml:1: invalid YAML:`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, errs := load(t, tt.src, nil)
			if len(errs) == 0 || !strings.HasPrefix(errs[0], tt.want) {
				t.Errorf("errors = %q, want prefix %q", errs, tt.want)
			}
		})
	}
}

func TestEmptyAndNullSections(t *testing.T) {
	c, errs := load(t, base+"# nothing\nderived:\nlatches:\n", nil)
	if errs != nil || len(c.Derived()) != 0 {
		t.Errorf("errs=%v", errs)
	}
	if _, errs := load(t, "", nil); len(errs) != 1 || !strings.Contains(errs[0], "defines nothing") {
		t.Errorf("empty configuration: %v", errs)
	}
}

func TestDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", base)
	write(t, dir, "b.yaml", "derived:\n  temp: pir\n")
	write(t, dir, "c.yaml", "outputs:\n  pir:\n    topic: t\n    states: {ON: {state: ON}, OFF: {state: OFF}}\n    default: OFF\n")
	_, errs := loadPath(t, dir, dir, nil)
	wantErrors(t, errs,
		`b.yaml:2: derived "temp": duplicate name "temp": already defined as input at a.yaml:2`,
		`c.yaml:2: output "pir": duplicate name "pir": already defined as input at a.yaml:4`,
	)
}

func TestDuplicateNameWithinFileUsesLaterLine(t *testing.T) {
	_, errs := load(t, "derived:\n  x: \"true\"\ninputs:\n  x: {topic: a, field: b, type: bool}\n", nil)
	if len(errs) != 1 || !strings.HasPrefix(errs[0], `f.yaml:4: input "x": duplicate name "x": already defined as derived at`) {
		t.Errorf("errors = %q", errs)
	}
}

func TestInvalidNames(t *testing.T) {
	_, errs := load(t, `inputs:
  any: {topic: a, field: b, type: bool}
  state_age: {topic: a, field: b, type: bool}
  not: {topic: a, field: b, type: bool}
  "1x": {topic: a, field: b, type: bool}
  has-dash: {topic: a, field: b, type: bool}
derived:
  since: "true"
latches:
  nil: {values: [a], initial: a}
outputs:
  all: {topic: t, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF}
`, nil)
	wantErrors(t, errs,
		`f.yaml:2: input "any": invalid name "any": it is an expression function`,
		`f.yaml:3: input "state_age": invalid name "state_age": it is reserved for latch transition conditions`,
		`f.yaml:4: input "not": invalid name "not": it is an expression keyword`,
		`f.yaml:5: input "1x": invalid name "1x": it must match [A-Za-z_][A-Za-z0-9_]*`,
		`f.yaml:6: input "has-dash": invalid name "has-dash": it must match [A-Za-z_][A-Za-z0-9_]*`,
		`f.yaml:8: derived "since": invalid name "since": it is an expression function`,
		`f.yaml:10: latch "nil": invalid name "nil": it is an expression keyword`,
		`f.yaml:12: output "all": invalid name "all": it is an expression function`,
	)
}

func TestInputRules(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		{"missing", "x: {}", `missing key "topic"`},
		{"bad type", "x: {topic: a, field: b, type: int}", `key "type": "int" is not bool, number or string`},
		{"values on number", "x: {topic: a, field: b, type: number, values: [a]}", `key "values" is only allowed for a string input`},
		{"empty values", "x: {topic: a, field: b, type: string, values: []}", `key "values" must not be empty`},
		{"duplicate values", "x: {topic: a, field: b, type: string, values: [a, a]}", `duplicate value "a"`},
		{"empty value", `x: {topic: a, field: b, type: string, values: [a, ""]}`, `values must not be empty`},
		{"wildcard plus", "x: {topic: a/+/b, field: b, type: bool}", `wildcards + and # are not allowed`},
		{"wildcard hash", "x: {topic: a/#, field: b, type: bool}", `wildcards + and # are not allowed`},
		{"empty field", `x: {topic: a, field: "", type: bool}`, `key "field" must not be empty`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, errs := load(t, "inputs:\n  "+tt.src+"\n", nil)
			wantContains(t, errs, `input "x"`, tt.want)
		})
	}
}

func TestExpressionErrors(t *testing.T) {
	_, errs := load(t, base+`derived:
  a: temp < "7"
  b: mode == "hot"
  c: cutof_window
  d: temp + 1 > 2 && pir
  e: any()
  f: duration("1m")
  g: since(temp, true) < duration("1m")
`, nil)
	wantContains(t, errs,
		`derived "a": invalid operation: < (mismatched types float64 and string) (expression 1:`,
		`derived "b": undeclared value "hot" for "mode"`,
		`derived "c": unknown name cutof_window (expression 1:1)`,
		`derived "e": any() needs at least one argument`,
		`derived "f": a derived state must be a bool, number or string, found duration`,
		`derived "g": since(temp, ...) compares a number`,
	)
}

func TestBadReferenceInPolicy(t *testing.T) {
	_, errs := load(t, base+`outputs:
  boiler:
    topic: t
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - name: p
        when: cutof_window
        state: ON
`, nil)
	wantErrors(t, errs, `f.yaml:14: output "boiler", policy "p": unknown name cutof_window (expression 1:1)`)
}

func TestCycle(t *testing.T) {
	_, errs := load(t, base+`derived:
  a: b
  b: a
  c: a
  d: nope
  e: e
  ok: pir
`, nil)
	wantErrors(t, errs,
		`f.yaml:6: derived "a": dependency cycle between derived states: a, b`,
		`f.yaml:9: derived "d": unknown name nope (expression 1:1)`,
		`f.yaml:10: derived "e": dependency cycle: "e" reads itself`,
	)
}

func TestFailedDerivedSkipsDependentsSilently(t *testing.T) {
	_, errs := load(t, base+`derived:
  broken: nope
  user: broken
  chain: not user
outputs:
  o:
    topic: t
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - name: p
        when: chain
        state: ON
`, nil)
	wantErrors(t, errs, `f.yaml:6: derived "broken": unknown name nope (expression 1:1)`)
}

func TestStateAgeScope(t *testing.T) {
	_, errs := load(t, base+`derived:
  d: state_age < duration("1s")
latches:
  l:
    values: [off, on]
    initial: off
    events:
      press: {topic: b, field: action, equals: single}
    transitions:
      - on: press
        from: [off]
        when: state_age < duration("1s") and pir
        to: on
outputs:
  o:
    topic: t
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - name: p
        when: state_age < duration("1s")
        state: ON
`, nil)
	wantErrors(t, errs,
		`f.yaml:6: derived "d": state_age is only available in latch transition conditions`,
		`f.yaml:27: output "o", policy "p": state_age is only available in latch transition conditions`,
	)
}

func TestLatchWhenRefusesDerived(t *testing.T) {
	_, errs := load(t, base+`derived:
  d: pir
latches:
  l:
    values: [off, on]
    initial: off
    events:
      press: {topic: b, field: action, equals: single}
    transitions:
      - on: press
        from: [off]
        when: d
        to: on
`, nil)
	wantErrors(t, errs, `f.yaml:16: latch "l", transition 1: a latch condition cannot read the derived state "d": it sees inputs, latches and state_age only`)
}

func TestLatchRules(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"no values", "initial: a", `missing key "values"`},
		{"empty values", "values: []\n    initial: a", `key "values" must not be empty`},
		{"duplicate values", "values: [a, a]\n    initial: a", `duplicate value "a"`},
		{"no initial", "values: [a, b]", `missing key "initial"`},
		{"initial outside", "values: [a, b]\n    initial: c", `key "initial": "c" is not one of the values (a, b)`},
		{"reset zero", "values: [a, b]\n    initial: a\n    reset_after: 0s", `key "reset_after" must be greater than 0`},
		{"reset syntax", "values: [a, b]\n    initial: a\n    reset_after: soon", `is not a Go duration`},
		{"event wildcard", "values: [a, b]\n    initial: a\n    events:\n      e: {topic: x/#, field: f, equals: v}", `wildcards`},
		{"event no equals", "values: [a, b]\n    initial: a\n    events:\n      e: {topic: x, field: f}", `latch "l", event "e": missing key "equals"`},
		{"unknown event", "values: [a, b]\n    initial: a\n    transitions:\n      - {on: nope, from: [a], to: b}", `latch "l", transition 1: key "on": "nope" is not an event of this latch`},
		{"from outside", "values: [a, b]\n    initial: a\n    events:\n      e: {topic: x, field: f, equals: v}\n    transitions:\n      - {on: e, from: [c], to: b}", `key "from": "c" is not one of the values`},
		{"empty from", "values: [a, b]\n    initial: a\n    events:\n      e: {topic: x, field: f, equals: v}\n    transitions:\n      - {on: e, from: [], to: b}", `key "from" must not be empty`},
		{"to outside", "values: [a, b]\n    initial: a\n    events:\n      e: {topic: x, field: f, equals: v}\n    transitions:\n      - {on: e, from: [a], to: c}", `key "to": "c" is not one of the values`},
		{"when not bool", "values: [a, b]\n    initial: a\n    events:\n      e: {topic: x, field: f, equals: v}\n    transitions:\n      - {on: e, from: [a], to: b, when: state_age}", `key "when" must be a bool expression, found duration`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, errs := load(t, "latches:\n  l:\n    "+tt.body+"\n", nil)
			wantContains(t, errs, tt.want)
		})
	}
}

func TestLatchSeesLatchesAndInputs(t *testing.T) {
	c, errs := load(t, base+`latches:
  one:
    values: [off, on]
    initial: off
  two:
    values: [off, on]
    initial: off
    events:
      e: {topic: x, field: f, equals: v}
    transitions:
      - on: e
        from: [off]
        when: one == "on" and pir and state_age >= duration("1s")
        to: on
`, nil)
	if errs != nil {
		t.Fatal(errs)
	}
	if got := c.Latches()[1].Transitions[0].When; got == nil || got.Kind != engine.KindBool {
		t.Errorf("when = %+v", got)
	}
}

func TestOutputRules(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"no topic", "default: OFF", `missing key "topic"`},
		{"no default", "topic: t", `missing key "default"`},
		{"bad default", "topic: t\n    default: on", `key "default": "on" is not a declared state (ON, OFF)`},
		{"bad state", "topic: t\n    default: OFF\n    policies:\n      - {name: p, when: pir, state: maybe}", `output "o", policy "p": key "state": "maybe" is not a declared state (ON, OFF)`},
		{"duplicate policy", "topic: t\n    default: OFF\n    policies:\n      - {name: p, when: pir, state: ON}\n      - {name: p, when: pir, state: OFF}", `duplicate policy name "p"`},
		{"no policy name", "topic: t\n    default: OFF\n    policies:\n      - {when: pir, state: ON}", `output "o", policy 1: missing key "name"`},
		{"when not bool", "topic: t\n    default: OFF\n    policies:\n      - {name: p, when: temp, state: ON}", `key "when" must be a bool expression, found number`},
		{"missing when", "topic: t\n    default: OFF\n    policies:\n      - {name: p, state: ON}", `missing key "when"`},
		{"min_on zero", "topic: t\n    default: OFF\n    min_on: 0s", `key "min_on" must be greater than 0`},
		{"min_off bad", "topic: t\n    default: OFF\n    min_off: x", `is not a Go duration`},
		{"observed unknown", "topic: t\n    default: OFF\n    observed: nope", `"nope" is not a declared input`},
		{"observed type", "topic: t\n    default: OFF\n    observed: pir", `input "pir" must be a string`},
		{"observed values", "topic: t\n    default: OFF\n    observed: mode", `must include ON and OFF`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, errs := load(t, base+"outputs:\n  o:\n    states: {ON: {state: ON}, OFF: {state: OFF}}\n    "+tt.body+"\n", nil)
			wantContains(t, errs, tt.want)
		})
	}
}

func TestObservedAccepted(t *testing.T) {
	_, errs := load(t, base+`  relay: {topic: r, field: state, type: string, values: [ON, OFF]}
outputs:
  o: {topic: t, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF, observed: relay, min_on: 5m, min_off: 1m}
`, nil)
	if errs != nil {
		t.Fatal(errs)
	}
}

func TestSunNeedsCoordinates(t *testing.T) {
	src := base + "derived:\n  night: sun_below_horizon()\n"
	_, errs := load(t, src, nil)
	wantErrors(t, errs, `f.yaml:6: derived "night": sun_below_horizon() needs coordinates: set EVENTS2MQTT_LATITUDE and EVENTS2MQTT_LONGITUDE`)
	if _, errs := load(t, src, testCoords); errs != nil {
		t.Errorf("with coordinates: %v", errs)
	}
}

func TestErrorsSortedByFileThenLine(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", "derived:\n  x: nope\n  y: nope2\n")
	write(t, dir, "b.yaml", "derived:\n  z: nope3\ninputs:\n  w: {topic: a, field: b, type: nah}\n")
	_, errs := loadPath(t, dir, dir, nil)
	wantContains(t, errs[:1], "a.yaml:2:")
	if len(errs) != 4 {
		t.Fatalf("errors:\n%s", strings.Join(errs, "\n"))
	}
	for i, prefix := range []string{"a.yaml:2:", "a.yaml:3:", "b.yaml:2:", "b.yaml:4:"} {
		if !strings.HasPrefix(errs[i], prefix) {
			t.Errorf("error %d = %q, want prefix %q", i, errs[i], prefix)
		}
	}
}

func TestUnreadablePaths(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.yaml")
	_, err := Load(missing, time.UTC, nil)
	if err == nil || err.Error() != missing+": no such file or directory" {
		t.Errorf("err = %v", err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = Load(empty, time.UTC, nil)
	if err == nil || err.Error() != empty+": directory holds no *.yaml or *.yml file" {
		t.Errorf("err = %v", err)
	}
}

func TestErrorFormat(t *testing.T) {
	e := Error{File: "a.yaml", Line: 4, Path: `output "o"`, Message: "boom"}
	if e.Error() != `a.yaml:4: output "o": boom` {
		t.Error(e.Error())
	}
	e = Error{File: "a.yaml", Message: "boom"}
	if e.Error() != "a.yaml: boom" {
		t.Error(e.Error())
	}
	if got := (Errors{e, e}).Error(); got != "a.yaml: boom\na.yaml: boom" {
		t.Error(got)
	}
}

func TestNeverPanicsOnOperatorMistakes(t *testing.T) {
	for _, src := range []string{
		"inputs: 5", "inputs:\n  x: null", "derived:\n  a: [1]", "derived:\n  a: ''", "derived:\n  a: '(('",
		"outputs:\n  o: {topic: t, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF, policies: [1]}", "outputs:\n  o: {topic: t, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF, policies: {a: b}}",
		"latches:\n  l: {values: [a], initial: a, transitions: [[1]]}", "latches:\n  l: {values: [[a]], initial: a}",
		"&a x: *a", "? [a]\n: b", "inputs:\n  x: &y {topic: a}\n  z: *y",
	} {
		_, errs := load(t, src, nil)
		if len(errs) == 0 || strings.Contains(errs[0], "internal error") {
			t.Errorf("%q loaded without error", src)
		}
	}
}

func TestImmutableNested(t *testing.T) {
	src := base + `derived:
  hot: temp > 20
latches:
  l:
    values: [off, on]
    initial: off
    events:
      press: {topic: t/3, field: action, equals: single}
    transitions:
      - {on: press, from: [off], to: on}
outputs:
  o:
    topic: t/4
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - {name: p, when: hot, state: ON}
`
	c, errs := load(t, src, nil)
	if errs != nil {
		t.Fatal(errs)
	}
	c.Latches()[0].Values[0] = "x"
	c.Latches()[0].Transitions[0].From[0] = "x"
	c.Latches()[0].Events[0].Name = "x"
	c.Outputs()[0].Policies[0].Name = "x"
	c.Derived()[0].Name = "x"
	l, o := c.Latches()[0], c.Outputs()[0]
	if l.Values[0] != "off" || l.Transitions[0].From[0] != "off" || l.Events[0].Name != "press" ||
		o.Policies[0].Name != "p" || c.Derived()[0].Name != "hot" {
		t.Error("an accessor exposed the internal state")
	}
}

func TestDerivedOrderThroughVariadicAny(t *testing.T) {
	c, errs := load(t, base+"derived:\n  b: any(a, pir, pir)\n  a: temp > 1\n", nil)
	if errs != nil {
		t.Fatal(errs)
	}
	if d := c.Derived(); d[0].Name != "a" || d[1].Name != "b" {
		t.Errorf("order = %s, %s; want a, b", d[0].Name, d[1].Name)
	}
}

func loadIn(t *testing.T, zone string, content string) []string {
	t.Helper()
	z, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := write(t, dir, "f.yaml", content)
	_, err = Load(p, z, nil)
	if err == nil {
		return nil
	}
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("error is %T", err)
	}
	var lines []string
	for _, e := range errs {
		lines = append(lines, strings.ReplaceAll(e.Error(), dir+string(filepath.Separator), ""))
	}
	return lines
}

func dstConfig(bounds string) string {
	return "derived:\n  night: time_between(" + bounds + ")\noutputs:\n  o:\n    topic: t/o/set\n    states: {ON: {state: ON}, OFF: {state: OFF}}\n    default: OFF\n    policies:\n      - {name: p, when: night, state: ON}\n"
}

func TestDSTBoundsRefused(t *testing.T) {
	got := loadIn(t, "Europe/Paris", dstConfig(`"02:30", "06:00"`))
	wantContains(t, got, `f.yaml:2: derived "night": time_between() bound "02:30" falls in a daylight saving time transition hour of Europe/Paris`, "02:00 to 03:00 does not exist")
	if len(got) != 1 {
		t.Errorf("errors: %v", got)
	}
	// The end bound is checked too, and each bad bound once.
	got = loadIn(t, "Europe/Paris", dstConfig(`"23:00", "02:15"`))
	wantContains(t, got, `bound "02:15"`)
}

func TestDSTRepeatedHourRefused(t *testing.T) {
	got := loadIn(t, "Australia/Lord_Howe", dstConfig(`"01:45", "06:00"`))
	wantContains(t, got, `bound "01:45"`, "01:30 to 02:00 occurs twice")
}

func TestDSTBoundsAccepted(t *testing.T) {
	for _, bounds := range []string{`"03:00", "06:00"`, `"23:00", "06:00"`, `"22:00", "01:00"`} {
		if got := loadIn(t, "Europe/Paris", dstConfig(bounds)); got != nil {
			t.Errorf("%s: %v", bounds, got)
		}
	}
	if got := loadIn(t, "UTC", dstConfig(`"02:30", "06:00"`)); got != nil {
		t.Errorf("UTC: %v", got)
	}
	// A nil zone skips the check.
	dir := t.TempDir()
	p := write(t, dir, "f.yaml", dstConfig(`"02:30", "06:00"`))
	if _, err := Load(p, nil, nil); err != nil {
		t.Errorf("nil zone: %v", err)
	}
}
