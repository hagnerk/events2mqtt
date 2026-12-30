package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

const sourceConfig = `inputs:
  level: {topic: t/l, field: level, type: number}
outputs:
  lamp:
    topic: t/lamp/set
    default: dim
    states:
      dim: {state: ON, brightness: 20}
      high: {state: ON, brightness: 254}
      dark: {state: OFF}
    policies:
      - {name: bright, when: level > 10, state: high}
      - {name: night, when: level < 0, state: dark}
`

func TestThreeStates(t *testing.T) {
	c := loadCfg(t, sourceConfig, nil)
	s := fresh(t, c)
	for _, step := range []struct {
		trigger engine.Trigger
		state   string
		payload string
		reason  string
	}{
		{engine.Reconnect{}, "dim", `{"brightness":20,"state":"ON"}`, "changed"},
		{msg("t/l", `{"level":-1}`), "dark", `{"state":"OFF"}`, "changed"},
		{msg("t/l", `{"level":11}`), "high", `{"brightness":254,"state":"ON"}`, "changed"},
		{msg("t/l", `{"level":12}`), "", "", ""},
		{engine.Reconnect{}, "high", `{"brightness":254,"state":"ON"}`, "reconnect"},
	} {
		var res engine.Result
		s, res = engine.Step(c, s, t0, step.trigger)
		if step.state == "" {
			if len(res.Publications) != 0 {
				t.Errorf("publications = %+v", res.Publications)
			}
			continue
		}
		if len(res.Publications) != 1 {
			t.Fatalf("publications = %+v", res.Publications)
		}
		p := res.Publications[0]
		if p.State != step.state || string(p.Payload) != step.payload || p.Reason != step.reason {
			t.Errorf("publication = %s %s %s, want %+v", p.State, p.Payload, p.Reason, step)
		}
		if res.Desired["lamp"] != step.state || engine.Export(s).Outputs["lamp"].Value != step.state {
			t.Errorf("desired %v, saved %v, want %s", res.Desired, engine.Export(s).Outputs["lamp"], step.state)
		}
		// A publication owns its payload.
		p.Payload[0] = 'x'
	}
}

func TestRestoreNamedStates(t *testing.T) {
	c := loadCfg(t, sourceConfig, nil)
	s, w := engine.Restore(c, engine.Snapshot{Outputs: map[string]engine.Entry{"lamp": {Value: "high", ChangedAt: t0}}})
	if len(w) != 0 {
		t.Fatal(w)
	}
	if e := engine.Export(s).Outputs["lamp"]; e.Value != "high" || !e.ChangedAt.Equal(t0) {
		t.Errorf("entry = %+v", e)
	}
	for _, saved := range []any{"ON", "High", "", 1.0, true} {
		s, w := engine.Restore(c, engine.Snapshot{Outputs: map[string]engine.Entry{"lamp": {Value: saved, ChangedAt: t0}}})
		if len(w) != 1 || w[0].Item != "lamp" {
			t.Errorf("%#v: warnings = %v", saved, w)
		}
		if got := engine.Export(s).Outputs; len(got) != 0 {
			t.Errorf("%#v: kept %v", saved, got)
		}
		// The output then starts as one that was never commanded.
		_, res := engine.Step(c, s, t0, engine.Reconnect{})
		if len(res.Publications) != 1 || res.Publications[0].State != "dim" || res.Publications[0].Reason != "changed" {
			t.Errorf("%#v: publications = %+v", saved, res.Publications)
		}
	}
}

// observed compares the report with the value of the commanded state under the
// key named like the input's field, whatever its type.
func TestObservedPayloadValue(t *testing.T) {
	for _, tc := range []struct {
		name, input, off, on, same, other string
	}{
		{"string", "type: string, values: [local, remote, offline]", "local", "remote", `"local"`, `"remote"`},
		{"bool", "type: bool", "false", "true", "false", "true"},
		{"number", "type: number", "1", "2.5", "1.0", "2.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := loadCfg(t, `inputs:
  report: {topic: t/r, field: sel, `+tc.input+`}
  want: {topic: t/w, field: on, type: bool}
outputs:
  o:
    topic: t/o/set
    default: a
    observed: report
    states:
      a: {sel: `+tc.off+`, extra: 1}
      b: {sel: `+tc.on+`}
      c: {sel: `+tc.off+`}
    policies:
      - {name: p, when: want, state: b}
`, nil)
			s, _ := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
			s, res := engine.Step(c, s, t0, msg("t/r", `{"sel":`+tc.same+`}`))
			if len(res.Publications) != 0 {
				t.Errorf("same value: %+v", res.Publications)
			}
			for range 2 {
				s, res = engine.Step(c, s, t0.Add(time.Minute), msg("t/r", `{"sel":`+tc.other+`}`))
				if len(res.Publications) != 1 || res.Publications[0].Reason != "observed" || res.Publications[0].State != "a" {
					t.Fatalf("other value: %+v", res.Publications)
				}
				if got := string(res.Publications[0].Payload); !strings.HasPrefix(got, `{"extra":1,"sel":`) {
					t.Errorf("payload = %s, want the whole one", got)
				}
			}
			if e := engine.Export(s).Outputs["o"]; e.Value != "a" || !e.ChangedAt.Equal(t0) {
				t.Errorf("entry = %+v", e)
			}
		})
	}
}

// States that share a value are not told apart, and a report the input does
// not declare leaves it unchanged and sends nothing.
func TestObservedSharedAndUndeclaredValue(t *testing.T) {
	c := loadCfg(t, `inputs:
  report: {topic: t/r, field: state, type: string, values: [ON, OFF]}
  want: {topic: t/w, field: on, type: bool}
outputs:
  o:
    topic: t/o/set
    default: high
    observed: report
    states:
      high: {state: ON, brightness: 254}
      soft: {state: ON, brightness: 20}
      dark: {state: OFF}
    policies:
      - {name: p, when: want, state: soft}
`, nil)
	s, _ := engine.Step(c, fresh(t, c), t0, engine.Reconnect{})
	for _, payload := range []string{`{"state":"ON"}`, `{"state":"offline"}`} {
		var res engine.Result
		s, res = engine.Step(c, s, t0, msg("t/r", payload))
		if len(res.Publications) != 0 {
			t.Errorf("%s: %+v", payload, res.Publications)
		}
		if strings.Contains(payload, "offline") && (len(res.Warnings) != 1 || engine.Export(s).Inputs["report"].Value != "ON") {
			t.Errorf("undeclared: warnings %v", res.Warnings)
		}
	}
	s, _ = engine.Step(c, s, t0, msg("t/w", `{"on":true}`))
	_, res := engine.Step(c, s, t0, msg("t/r", `{"state":"ON"}`))
	if len(res.Publications) != 0 {
		t.Errorf("shared value: %+v", res.Publications)
	}
}
