package rules

import (
	"testing"
	"time"
)

const valueHead = `inputs:
  temp: {topic: t/1, field: temp, type: number}
  mode: {topic: t/2, field: mode, type: string}
derived:
  avg: (temp + temp) / 2
  warm: temp > 20
latches:
  l: {values: [a, b], initial: a}
outputs:
  other: {topic: t/o, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF}
`

func TestValueOutputAccepted(t *testing.T) {
	for _, value := range []string{"temp", "avg"} {
		c, errs := load(t, valueHead+"  v: {topic: t/v/set, value: "+value+", field: f, refresh: 30m}\n", nil)
		wantErrors(t, errs)
		if c == nil {
			continue
		}
		o := c.Outputs()[1]
		if o.Value != value || o.Field != "f" || o.Refresh != 30*time.Minute || o.Topic != "t/v/set" || o.Default != "" {
			t.Errorf("output = %+v", o)
		}
	}
	c, errs := load(t, valueHead+"  v: {topic: t/v/set, value: temp, field: f}\n", nil)
	wantErrors(t, errs)
	if c != nil && c.Outputs()[1].Refresh != 0 {
		t.Errorf("refresh = %v, want none", c.Outputs()[1].Refresh)
	}
}

func TestValueOutputRefusals(t *testing.T) {
	const p = `f.yaml:11: output "v": `
	for _, tc := range []struct{ name, keys, want string }{
		{"states", "value: temp, field: f, states: {}", `key "states" is not allowed with "value"`},
		{"default", "value: temp, field: f, default: OFF", `key "default" is not allowed with "value"`},
		{"policies", "value: temp, field: f, policies: []", `key "policies" is not allowed with "value"`},
		{"min_on", "value: temp, field: f, min_on: 5m", `key "min_on" is not allowed with "value"`},
		{"min_off", "value: temp, field: f, min_off: 5m", `key "min_off" is not allowed with "value"`},
		{"observed", "value: temp, field: f, observed: mode", `key "observed" is not allowed with "value"`},
		{"missing field", "value: temp", `missing key "field"`},
		{"empty field", `value: temp, field: ""`, `key "field" must not be empty`},
		{"empty value", "value: , field: f", `key "value" must not be empty`},
		{"expression", "value: temp + 1, field: f", `key "value": "temp + 1" is not a name: give an input or a derived state, not an expression`},
		{"unknown", "value: nope, field: f", `key "value": "nope" is not a declared input or derived state`},
		{"latch", "value: l, field: f", `key "value": "l" is a latch, not an input or a derived state`},
		{"output", "value: other, field: f", `key "value": "other" is an output, not an input or a derived state`},
		{"string input", "value: mode, field: f", `key "value": "mode" must be a number, found string`},
		{"bool derived", "value: warm, field: f", `key "value": "warm" must be a number, found bool`},
		{"bad refresh", "value: temp, field: f, refresh: often", `key "refresh": "often" is not a Go duration such as 30s or 5m`},
		{"zero refresh", "value: temp, field: f, refresh: 0s", `key "refresh" must be greater than 0`},
		{"short refresh", "value: temp, field: f, refresh: 59s", `key "refresh" must be at least 1m`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := load(t, valueHead+"  v: {topic: t/v, "+tc.keys+"}\n", nil)
			wantErrors(t, errs, p+tc.want)
		})
	}
}

func TestValueKeysNeedValue(t *testing.T) {
	for _, key := range []string{"field: f", "refresh: 30m"} {
		_, errs := load(t, valueHead+"  v: {topic: t/v, states: {ON: {state: ON}, OFF: {state: OFF}}, default: OFF, "+key+"}\n", nil)
		name := key[:len(key)-len(": f")]
		if key == "refresh: 30m" {
			name = "refresh"
		}
		wantErrors(t, errs, `f.yaml:11: output "v": key "`+name+`" is only allowed with "value"`)
	}
}

func TestValueOfAFailedItemIsNotReportedTwice(t *testing.T) {
	_, errs := load(t, `inputs:
  temp: {topic: t/1, field: temp, type: number}
derived:
  broken: temp + nope
outputs:
  v: {topic: t/v, value: broken, field: f}
`, nil)
	if len(errs) != 1 {
		t.Errorf("errors: %v", errs)
	}
	wantContains(t, errs, `derived "broken"`)
}

func TestValueOutputMinimumRefresh(t *testing.T) {
	_, errs := load(t, valueHead+"  v: {topic: t/v, value: temp, field: f, refresh: 1m}\n", nil)
	wantErrors(t, errs)
}

func TestValueOutputTopic(t *testing.T) {
	const p = `f.yaml:11: output "v": `
	_, errs := load(t, valueHead+"  v: {value: temp, field: f}\n", nil)
	wantErrors(t, errs, p+`missing key "topic"`)
	_, errs = load(t, valueHead+"  v: {topic: t/+, value: temp, field: f}\n", nil)
	wantErrors(t, errs, p+`key "topic": wildcards + and # are not allowed in "t/+"`)
}
