package engine_test

import (
	"testing"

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
