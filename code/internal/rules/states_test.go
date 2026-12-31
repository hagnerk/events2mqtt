package rules

import (
	"reflect"
	"testing"
	"time"
)

const statesHead = `inputs:
  pir: {topic: t/p, field: occ, type: bool}
outputs:
`

const twoStates = "states: {a: {k: x}, b: {k: y}}"

func TestStatesAccepted(t *testing.T) {
	c, errs := load(t, statesHead+`  o:
    topic: t
    default: local
    states:
      local: {z: local_temperature, a: ON, n: 3, f: 2.5, b: true, big: 9007199254740993, s: "7", h: "<&>"}
      remote: {state: ON}
      third: {state: off, a: on, b: yes, c: no, d: ON, e: OFF, f: true, g: false}
    policies:
      - {name: p, when: pir, state: third}
`, nil)
	wantErrors(t, errs)
	if c == nil {
		return
	}
	o := c.Outputs()[0]
	if len(o.States) != 3 || o.States[0].Name != "local" || o.States[1].Name != "remote" || o.States[2].Name != "third" {
		t.Fatalf("states = %+v", o.States)
	}
	for i, want := range []string{
		`{"a":"ON","b":true,"big":9007199254740993,"f":2.5,"h":"\u003c\u0026\u003e","n":3,"s":"7","z":"local_temperature"}`,
		`{"state":"ON"}`,
		`{"a":"on","b":"yes","c":"no","d":"ON","e":"OFF","f":true,"g":false,"state":"off"}`,
	} {
		if got := string(o.States[i].Payload); got != want {
			t.Errorf("payload %d = %s, want %s", i, got, want)
		}
	}
	values := map[string]any{"z": "local_temperature", "a": "ON", "n": 3.0, "f": 2.5, "b": true, "big": 9007199254740992.0, "s": "7", "h": "<&>"}
	if !reflect.DeepEqual(o.States[0].Values, values) {
		t.Errorf("values = %#v", o.States[0].Values)
	}

	o.States[0].Values["n"] = 4.0
	o.States[0].Payload[0] = 'x'
	o.States[0].Name = "x"
	if s := c.Outputs()[0].States[0]; s.Name != "local" || s.Values["n"] != 3.0 || s.Payload[0] != '{' {
		t.Error("an accessor exposed the internal states")
	}
}

func TestStatesRefusals(t *testing.T) {
	const p = `f.yaml:4: output "o": `
	const s = `f.yaml:4: output "o", key "states"`
	const d = `f.yaml:4: output "o", key "min_duration": `
	value := func(key string) string {
		return s + `, state "a": key "` + key + `": a value must be a string, a boolean or a finite number`
	}
	for _, tc := range []struct{ name, keys, want string }{
		{"missing", "default: ON", p + `missing key "states"`},
		{"not a mapping", "default: a, states: [a, b]", s + `: expected a mapping, found a sequence`},
		{"null", "default: a, states: ", s + `: expected a mapping, found a scalar`},
		{"one state", "default: a, states: {a: {k: x}}", p + `key "states" needs at least two states`},
		{"state not a mapping", "default: a, states: {a: x, b: {k: y}}", s + `, state "a": expected a mapping, found a scalar`},
		{"empty state", "default: a, states: {a: {}, b: {k: y}}", s + `, state "a": a state needs at least one key`},
		{"bad name", "default: b, states: {a-1: {k: x}, b: {k: y}}", p + `key "states": invalid name "a-1": it must match [A-Za-z_][A-Za-z0-9_]*`},
		{"keyword name", "default: b, states: {in: {k: x}, b: {k: y}}", p + `key "states": invalid name "in": it is an expression keyword`},
		{"none", "default: b, states: {none: {k: x}, b: {k: y}}", p + `key "states": invalid name "none": it is reserved for an output with no command yet`},
		{"duplicate state", "default: a, states: {a: {k: x}, a: {k: y}, b: {k: z}}", s + `: duplicate key "a" (first at line 4)`},
		{"duplicate payload key", "default: a, states: {a: {k: x, k: y}, b: {k: z}}", s + `, state "a": duplicate key "k" (first at line 4)`},
		{"null value", "default: a, states: {a: {k: null}, b: {k: y}}", value("k")},
		{"list value", "default: a, states: {a: {k: [1]}, b: {k: y}}", value("k")},
		{"nested value", "default: a, states: {a: {k: {l: 1}}, b: {k: y}}", value("k")},
		{"infinite value", "default: a, states: {a: {k: .inf}, b: {k: y}}", value("k")},
		{"not a number", "default: a, states: {a: {k: .nan}, b: {k: y}}", value("k")},
		{"date value", "default: a, states: {a: {k: 2026-01-01}, b: {k: y}}", value("k")},
		{"unknown default", "default: c, " + twoStates, p + `key "default": "c" is not a declared state (a, b)`},
		{"unknown policy state", "default: a, " + twoStates + ", policies: [{name: p, when: pir, state: c}]", `f.yaml:4: output "o", policy "p": key "state": "c" is not a declared state (a, b)`},
		{"min_on", "default: a, min_on: 5m, " + twoStates, p + `unknown key "min_on"`},
		{"min_off with ON and OFF states", "default: ON, min_off: 5m, states: {ON: {k: x}, OFF: {k: y}}", p + `unknown key "min_off"`},
		{"duration of an undeclared state", "default: a, min_duration: {auto: 5m}, " + twoStates, p + `key "min_duration": "auto" is not a declared state (a, b)`},
		{"zero duration", "default: a, min_duration: {a: 0s}, " + twoStates, d + `key "a" must be greater than 0`},
		{"negative duration", "default: a, min_duration: {a: -1m}, " + twoStates, d + `key "a" must be greater than 0`},
		{"bad duration", "default: a, min_duration: {b: x}, " + twoStates, d + `key "b": "x" is not a Go duration such as 30s or 5m`},
		{"empty duration", "default: a, min_duration: {b: }, " + twoStates, d + `key "b": "" is not a Go duration such as 30s or 5m`},
		{"duration not a scalar", "default: a, min_duration: {b: [5m]}, " + twoStates, d + `key "b": expected a scalar, found a sequence`},
		{"duration given twice", "default: a, min_duration: {a: 5m, a: 6m}, " + twoStates, d + `duplicate key "a" (first at line 4)`},
		{"min_duration not a mapping", "default: a, min_duration: 5m, " + twoStates, d + `expected a mapping, found a scalar`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := load(t, statesHead+"  o: {topic: t, "+tc.keys+"}\n", nil)
			wantErrors(t, errs, tc.want)
		})
	}
}

func TestStatesErrorsAllReported(t *testing.T) {
	_, errs := load(t, statesHead+`  o:
    topic: t
    default: c
    min_on: 5m
    states:
      a: {k: null}
      b: {}
    policies:
      - {name: p, when: nope, state: d}
    min_off: 5m
    min_duration:
      auto: x
      a: 0s
`, nil)
	wantErrors(t, errs,
		`f.yaml:6: output "o": key "default": "c" is not a declared state (a, b)`,
		`f.yaml:7: output "o": unknown key "min_on"`,
		`f.yaml:9: output "o", key "states", state "a": key "k": a value must be a string, a boolean or a finite number`,
		`f.yaml:10: output "o", key "states", state "b": a state needs at least one key`,
		`f.yaml:12: output "o", policy "p": key "state": "d" is not a declared state (a, b)`,
		`f.yaml:12: output "o", policy "p": unknown name nope (expression 1:1)`,
		`f.yaml:13: output "o": unknown key "min_off"`,
		`f.yaml:15: output "o": key "min_duration": "auto" is not a declared state (a, b)`,
		`f.yaml:15: output "o", key "min_duration": key "auto": "x" is not a Go duration such as 30s or 5m`,
		`f.yaml:16: output "o", key "min_duration": key "a" must be greater than 0`,
	)
}

func TestMinDurationAccepted(t *testing.T) {
	c, errs := load(t, statesHead+`  o:
    topic: t
    default: a
    states: {a: {k: x}, b: {k: y}, c: {k: z}}
    min_duration: {c: 1h30m, a: 10s}
`, nil)
	wantErrors(t, errs)
	if c == nil {
		return
	}
	got := c.Outputs()[0].States
	for i, want := range []time.Duration{10 * time.Second, 0, 90 * time.Minute} {
		if got[i].MinDuration != want {
			t.Errorf("state %s: minimum duration %v, want %v", got[i].Name, got[i].MinDuration, want)
		}
	}
}

const observedHead = `inputs:
  select: {topic: t/1, field: sel, type: string, values: [x, y]}
  free: {topic: t/1, field: sel, type: string}
  flag: {topic: t/1, field: flag, type: bool}
  level: {topic: t/1, field: level, type: number}
outputs:
`

func TestObservedStatesAccepted(t *testing.T) {
	for _, tc := range []struct{ name, input, states string }{
		{"string", "select", "{a: {sel: x}, b: {sel: y}}"},
		{"shared value", "select", "{a: {sel: x, k: 1}, b: {sel: x, k: 2}, c: {sel: y}}"},
		{"free string", "free", "{a: {sel: anything}, b: {sel: else}}"},
		{"bool", "flag", "{a: {flag: true}, b: {flag: false}}"},
		{"ON and OFF", "free", "{a: {sel: ON}, b: {sel: OFF}}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := load(t, observedHead+"  o: {topic: t, default: a, observed: "+tc.input+", states: "+tc.states+"}\n", nil)
			wantErrors(t, errs)
		})
	}
}

func TestObservedStatesRefusals(t *testing.T) {
	const p = `f.yaml:7: output "o": key "observed": `
	for _, tc := range []struct {
		name, input, states string
		want                []string
	}{
		{"unknown input", "nope", "{a: {sel: x}, b: {sel: y}}", []string{p + `"nope" is not a declared input`}},
		{"missing key", "select", "{a: {sel: x}, b: {other: y}}", []string{p + `state "b" has no key "sel", the field of input "select"`}},
		{"string for bool", "flag", `{a: {flag: true}, b: {flag: "false"}}`, []string{p + `state "b": key "flag" is a string, but input "flag" is a bool`}},
		{"number input", "level", "{a: {level: 1}, b: {level: 2.5}}", []string{p + `input "level" must be a string or a bool, found number`}},
		{"number for string", "free", "{a: {sel: 1}, b: {sel: y}}", []string{p + `state "a": key "sel" is a number, but input "free" is a string`}},
		{"bool for string", "free", "{a: {sel: true}, b: {sel: y}}", []string{p + `state "a": key "sel" is a bool, but input "free" is a string`}},
		{"all equal", "select", "{a: {sel: x, k: 1}, b: {sel: x, k: 2}}", []string{p + `every state has the same "sel", so input "select" cannot tell them apart`}},
		{"undeclared values", "select", "{a: {sel: z}, b: {sel: w}}", []string{
			p + `state "a": "z" is not one of the values of input "select" (x, y)`,
			p + `state "b": "w" is not one of the values of input "select" (x, y)`,
		}},
		{"bad state reported once", "select", "{a: {sel: null}, b: {sel: y}}", []string{
			`f.yaml:7: output "o", key "states", state "a": key "sel": a value must be a string, a boolean or a finite number`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := load(t, observedHead+"  o: {topic: t, default: a, observed: "+tc.input+", states: "+tc.states+"}\n", nil)
			wantErrors(t, errs, tc.want...)
		})
	}
}

// An error about one state points at that state, one about them all at
// observed.
func TestObservedStatesErrorLines(t *testing.T) {
	_, errs := load(t, observedHead+`  o:
    topic: t
    default: a
    observed: select
    states:
      a: {other: x}
      b: {sel: true}
      c: {sel: z}
  same:
    topic: t
    default: a
    observed: select
    states:
      a: {sel: x, k: 1}
      b: {sel: x, k: 2}
`, nil)
	wantErrors(t, errs,
		`f.yaml:12: output "o": key "observed": state "a" has no key "sel", the field of input "select"`,
		`f.yaml:13: output "o": key "observed": state "b": key "sel" is a bool, but input "select" is a string`,
		`f.yaml:14: output "o": key "observed": state "c": "z" is not one of the values of input "select" (x, y)`,
		`f.yaml:18: output "same": key "observed": every state has the same "sel", so input "select" cannot tell them apart`,
	)
}

func TestObservedSkipsTheSameValueCheckOnADroppedState(t *testing.T) {
	_, errs := load(t, observedHead+"  o: {topic: t, default: a, observed: select, states: {a: {sel: x}, b: {sel: x}, b: {sel: y}}}\n", nil)
	wantErrors(t, errs, `f.yaml:7: output "o", key "states": duplicate key "b" (first at line 7)`)
}
