package rules

import (
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

func TestDocumentedValueExample(t *testing.T) {
	c, err := Load("../../../docs/functional/external-temperature.yml", time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range c.Outputs() {
		if o.Value == "" {
			t.Errorf("%s is not a value output", o.Name)
		}
	}
}

// The messages of the documented fallback: silence of the thermometer, return,
// reconnection.
func TestDocumentedSensorFallback(t *testing.T) {
	c, err := Load("../../../docs/functional/sensor-fallback.yml", time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	const (
		local  = `{"temperature_sensor_select":"local_temperature"}`
		remote = `{"temperature_sensor_select":"remote_temperature"}`
	)
	availability := func(state string) engine.Message {
		return engine.Message{Topic: "zigbee2mqtt/thermometer_bathroom/availability", Payload: []byte(`{"state":"` + state + `"}`)}
	}
	report := func(sensor string) engine.Message {
		return engine.Message{Topic: "zigbee2mqtt/trv_bathroom", Payload: []byte(`{"temperature_sensor_select":"` + sensor + `"}`)}
	}
	s, _ := engine.Restore(c, engine.Snapshot{})
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	for i, step := range []struct {
		trigger engine.Trigger
		want    string
	}{
		{engine.Reconnect{}, local},
		{availability("online"), remote},
		{report("remote_temperature"), ""},
		{report("local_temperature"), remote},
		{report("remote_source_offline"), ""},
		{availability("offline"), local},
		{availability("online"), remote},
		{engine.Reconnect{}, remote},
	} {
		var res engine.Result
		s, res = engine.Step(c, s, now, step.trigger)
		got := ""
		for _, p := range res.Publications {
			got += string(p.Payload)
		}
		if got != step.want {
			t.Errorf("step %d: published %q, want %q", i, got, step.want)
		}
	}
}

// The documented boiler thermostat sends the messages of v1.
func TestDocumentedThermostat(t *testing.T) {
	c, err := Load("../../../docs/functional/thermostat.yml", time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	durations := map[string]time.Duration{}
	for _, st := range c.Outputs()[0].States {
		durations[st.Name] = st.MinDuration
	}
	if durations["ON"] != 5*time.Minute || durations["OFF"] != 30*time.Minute {
		t.Errorf("minimum durations = %v, want ON 5m and OFF 30m", durations)
	}
	s, _ := engine.Restore(c, engine.Snapshot{})
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	demand := func(state string) engine.Message {
		return engine.Message{Topic: "zigbee2mqtt/thermostat-bureau", Payload: []byte(`{"running_state":"` + state + `"}`)}
	}
	// The steps are an hour apart, past the minimum durations.
	for i, step := range []struct {
		trigger engine.Trigger
		want    string
	}{
		{engine.Reconnect{}, `{"state":"OFF"}`},
		{demand("heat"), `{"state":"ON"}`},
		{demand("idle"), `{"state":"OFF"}`},
	} {
		var res engine.Result
		s, res = engine.Step(c, s, now.Add(time.Duration(i)*time.Hour), step.trigger)
		if len(res.Publications) != 1 || string(res.Publications[0].Payload) != step.want {
			t.Errorf("step %d: publications %+v, want %s", i, res.Publications, step.want)
		}
	}
}
