//go:build integration

// Package e2e runs the engine in-process, under a forged clock, against a real
// broker and the documented example configuration (AD-14). It checks the
// success signal of the specification: at 23:00 the boiler is commanded OFF
// although a valve requests heat, and the saved state explains why.
package e2e

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/config"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/mqtt"
	"github.com/hagnerk/events2mqtt/code/internal/rules"
	"github.com/hagnerk/events2mqtt/code/internal/service"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

const boilerTopic = "zigbee2mqtt/boiler_relay/set"

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// settings loads the settings through internal/config: the broker comes from
// the environment, the rest is fixed by the test.
func settings(t *testing.T, stateFile string, dryRun bool) config.Settings {
	t.Helper()
	config1, err := filepath.Abs("../../../docs/functional/example.yml")
	if err != nil {
		t.Fatal(err)
	}
	fixed := map[string]string{
		config.EnvConfig:       config1,
		config.EnvStateFile:    stateFile,
		config.EnvTimezone:     "Europe/Paris",
		config.EnvLatitude:     "48.8566",
		config.EnvLongitude:    "2.3522",
		config.EnvMQTTClientID: fmt.Sprintf("events2mqtt-e2e-%d", time.Now().UnixNano()),
		config.EnvDryRun:       fmt.Sprint(dryRun),
	}
	env := config.OSLookup()
	lookup := func(name string) (string, bool) {
		if v, ok := fixed[name]; ok {
			return v, true
		}
		return env(name)
	}
	s, err := config.Load(lookup, config.Needs{ConfigPath: true, StateFile: true, MQTT: true})
	if err != nil {
		t.Fatalf("settings (is %s set to a reachable broker?): %v", config.EnvMQTTHost, err)
	}
	return s
}

// observer is a plain MQTT client that plays Zigbee2MQTT and the boiler relay.
type observer struct {
	t        *testing.T
	client   paho.Client
	commands chan string
}

func newObserver(t *testing.T, s config.Settings) *observer {
	t.Helper()
	o := &observer{t: t, commands: make(chan string, 100)}
	opts := paho.NewClientOptions().
		AddBroker(fmt.Sprintf("tcp://%s:%d", s.MQTTHost, s.MQTTPort)).
		SetClientID(s.MQTTClientID + "-observer").
		SetCleanSession(true)
	o.client = paho.NewClient(opts)
	if tok := o.client.Connect(); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("observer cannot connect: %v", tok.Error())
	}
	t.Cleanup(func() { o.client.Disconnect(100) })
	tok := o.client.Subscribe(boilerTopic, 1, func(_ paho.Client, m paho.Message) {
		o.commands <- string(m.Payload())
	})
	if !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("observer cannot subscribe: %v", tok.Error())
	}
	return o
}

// send publishes a simulated Zigbee2MQTT message.
func (o *observer) send(topic, payload string) {
	o.t.Helper()
	if tok := o.client.Publish(topic, 1, false, payload); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		o.t.Fatalf("publish to %s: %v", topic, tok.Error())
	}
}

// expectCommand waits for the next command on the boiler topic.
func (o *observer) expectCommand(want string) {
	o.t.Helper()
	select {
	case got := <-o.commands:
		if got != want {
			o.t.Fatalf("boiler command = %s, want %s", got, want)
		}
	case <-time.After(10 * time.Second):
		o.t.Fatalf("no boiler command, want %s", want)
	}
}

func waitForDeadline(t *testing.T, clk *clock.Forged, want time.Time) {
	t.Helper()
	limit := time.Now().Add(10 * time.Second)
	for {
		if at, ok := clk.NextDeadline(); ok && at.Equal(want) {
			return
		}
		if time.Now().After(limit) {
			at, ok := clk.NextDeadline()
			t.Fatalf("the loop never armed %s (next deadline %v, %v)", want, at, ok)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBoilerIsCutOffAtNightAndExplained(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	s := settings(t, stateFile, false)

	var coordinates *engine.Coordinates
	if c := s.Coordinates; c != nil {
		coordinates = &engine.Coordinates{Latitude: c.Latitude, Longitude: c.Longitude}
	}
	compiled, err := rules.Load(s.ConfigPath, s.Zone, coordinates)
	if err != nil {
		t.Fatal(err)
	}
	file := store.New(s.StateFile, s.Zone)
	snap, warns := file.Load()
	state, restoreWarns := engine.Restore(compiled, snap)
	if len(warns)+len(restoreWarns) != 0 {
		t.Fatalf("unexpected warnings: %v %v", warns, restoreWarns)
	}

	obs := newObserver(t, s)

	logs := &lockedBuffer{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("service log:\n%s", logs.String())
		}
	})
	clk := clock.NewForged(time.Date(2026, 1, 15, 20, 0, 0, 0, s.Zone))
	client := mqtt.New(mqtt.Config{
		Host: s.MQTTHost, Port: s.MQTTPort, Username: s.MQTTUsername, Password: s.MQTTPassword,
		ClientID: s.MQTTClientID, DryRun: s.DryRun,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	svc := service.New(service.Config{
		Compiled: compiled, State: state, Store: file, Client: client, Clock: clk,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	stopped := false
	stop := func() {
		t.Helper()
		cancel()
		if stopped {
			return
		}
		stopped = true
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Run did not return")
		}
	}
	t.Cleanup(func() { stop() })

	// Connecting runs the Reconnect Step: the empty home keeps the boiler OFF.
	// Once that command arrives the service is subscribed.
	obs.expectCommand(`{"state":"OFF"}`)

	// Someone is in the kitchen and a valve requests heat in a warm room. The
	// boiler was commanded OFF at 20:00, so the duration of OFF holds it until 20:05.
	obs.send("zigbee2mqtt/pir_kitchen", `{"occupancy":true}`)
	obs.send("zigbee2mqtt/trv_living_room", `{"running_state":"heat","local_temperature":19.5}`)
	waitForDeadline(t, clk, clk.Now().Add(5*time.Minute))
	clk.Advance(5 * time.Minute)
	obs.expectCommand(`{"state":"ON"}`)

	// 23:00: the night cutoff beats the valve demand.
	night := time.Date(2026, 1, 15, 23, 0, 0, 0, s.Zone)
	waitForDeadline(t, clk, night)
	clk.AdvanceTo(night)
	obs.expectCommand(`{"state":"OFF"}`)

	// The saved state, restored and inspected, explains the decision.
	stop()
	snap, warns = file.Load()
	if len(warns) != 0 {
		t.Fatalf("state file warnings: %v", warns)
	}
	if got := snap.Outputs["boiler"].Value; got != "OFF" {
		t.Errorf("saved boiler = %v, want OFF", got)
	}
	restored, restoreWarns := engine.Restore(compiled, snap)
	if len(restoreWarns) != 0 {
		t.Fatalf("restore warnings: %v", restoreWarns)
	}
	_, res := engine.Step(compiled, restored, clk.Now(), engine.Inspect{})
	var trace *engine.Trace
	for i := range res.Traces {
		if res.Traces[i].Output == "boiler" {
			trace = &res.Traces[i]
		}
	}
	if trace == nil {
		t.Fatal("no trace for the boiler")
	}
	text := engine.FormatTrace(*trace)
	if trace.Desired != "OFF" || trace.Current != "OFF" {
		t.Errorf("boiler = %s (current %s), want OFF (current OFF)\n%s", trace.Desired, trace.Current, text)
	}
	var deciding string
	for _, p := range trace.Policies {
		if p.Decides {
			deciding = p.Name
		}
	}
	if deciding != "night-cutoff" || !strings.Contains(text, "night-cutoff") {
		t.Errorf("deciding policy = %q, want night-cutoff\n%s", deciding, text)
	}
	// The valve still requests heat: it is the cutoff that wins.
	if heat, _ := res.Derived["heat_demand"].(bool); !heat {
		t.Errorf("heat_demand = %v, want true", res.Derived["heat_demand"])
	}
}

// watch subscribes the observer to topic and returns the payloads it receives.
func (o *observer) watch(topic string) <-chan string {
	o.t.Helper()
	ch := make(chan string, 100)
	tok := o.client.Subscribe(topic, 1, func(_ paho.Client, m paho.Message) { ch <- string(m.Payload()) })
	if !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		o.t.Fatalf("observer cannot subscribe to %s: %v", topic, tok.Error())
	}
	return ch
}

// startService wires and runs the service as `run` does, and returns a
// function that stops it.
func startService(t *testing.T, s config.Settings, clk *clock.Forged, logs *lockedBuffer) (*engine.Compiled, *store.File, func()) {
	t.Helper()
	var coordinates *engine.Coordinates
	if c := s.Coordinates; c != nil {
		coordinates = &engine.Coordinates{Latitude: c.Latitude, Longitude: c.Longitude}
	}
	compiled, err := rules.Load(s.ConfigPath, s.Zone, coordinates)
	if err != nil {
		t.Fatal(err)
	}
	file := store.New(s.StateFile, s.Zone)
	snap, _ := file.Load()
	state, _ := engine.Restore(compiled, snap)
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	client := mqtt.New(mqtt.Config{
		Host: s.MQTTHost, Port: s.MQTTPort, Username: s.MQTTUsername, Password: s.MQTTPassword,
		ClientID: s.MQTTClientID, DryRun: s.DryRun, Log: log,
	})
	svc := service.New(service.Config{
		Compiled: compiled, State: state, Store: file, Client: client, Clock: clk, Log: log, DryRun: s.DryRun,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	stopped := false
	stop := func() {
		cancel()
		if stopped {
			return
		}
		stopped = true
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run did not return")
		}
	}
	t.Cleanup(stop)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("service log:\n%s", logs.String())
		}
	})
	return compiled, file, stop
}

func waitForLog(t *testing.T, logs *lockedBuffer, substr string, count int) {
	t.Helper()
	limit := time.Now().Add(10 * time.Second)
	for strings.Count(logs.String(), substr) < count {
		if time.Now().After(limit) {
			t.Fatalf("log never showed %d x %q", count, substr)
		}
		time.Sleep(time.Millisecond)
	}
}

// In dry-run the service decides and logs as usual, but no command reaches the
// broker and the state file is never written: DryRun reaches the adapter.
func TestDryRunPublishesNothingAndWritesNothing(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	s := settings(t, stateFile, true)
	if !s.DryRun {
		t.Fatal("dry-run not set")
	}
	obs := newObserver(t, s)
	clk := clock.NewForged(time.Date(2026, 1, 15, 20, 0, 0, 0, s.Zone))
	logs := &lockedBuffer{}
	_, _, stop := startService(t, s, clk, logs)

	// The Reconnect Step decides the boiler is OFF.
	waitForLog(t, logs, "output changed", 1)
	obs.send("zigbee2mqtt/pir_kitchen", `{"occupancy":true}`)
	obs.send("zigbee2mqtt/trv_living_room", `{"running_state":"heat","local_temperature":19.5}`)
	waitForDeadline(t, clk, clk.Now().Add(5*time.Minute))
	clk.Advance(5 * time.Minute)
	// The boiler goes ON in the engine, as it would in production.
	waitForLog(t, logs, "output=boiler state=ON", 1)
	time.Sleep(500 * time.Millisecond)
	select {
	case got := <-obs.commands:
		t.Fatalf("dry run published %s", got)
	default:
	}
	stop()
	if _, err := os.Stat(stateFile); err == nil {
		t.Error("dry run wrote the state file")
	}
}

// A retained message updates inputs but never fires a latch event: the flag
// reaches the engine unchanged.
func TestRetainedMessageFiresNoLatchEvent(t *testing.T) {
	s := settings(t, filepath.Join(t.TempDir(), "state.json"), false)
	obs := newObserver(t, s)
	lamp := obs.watch("zigbee2mqtt/kitchen_lamp_1/set")

	const press = "zigbee2mqtt/kitchen_switch_a"
	if tok := obs.client.Publish(press, 1, true, `{"action":"single"}`); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("retained publish: %v", tok.Error())
	}
	t.Cleanup(func() { obs.client.Publish(press, 1, true, []byte{}).WaitTimeout(5 * time.Second) })

	clk := clock.NewForged(time.Date(2026, 1, 15, 20, 0, 0, 0, s.Zone))
	logs := &lockedBuffer{}
	startService(t, s, clk, logs)

	// Let the service take the Reconnect Step and receive the retained press.
	waitForLog(t, logs, "subscribed, publishing every output once", 1)
	time.Sleep(500 * time.Millisecond)
	obs.send(press, `{"action":"single"}`)

	var got []string
	limit := time.After(10 * time.Second)
	for len(got) < 2 {
		select {
		case c := <-lamp:
			got = append(got, c)
		case <-limit:
			t.Fatalf("lamp commands = %v, want OFF then ON", got)
		}
	}
	time.Sleep(500 * time.Millisecond)
	for len(lamp) > 0 {
		got = append(got, <-lamp)
	}
	want := []string{`{"state":"OFF"}`, `{"state":"ON"}`}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("lamp commands = %v, want %v (the retained press must not toggle the latch)", got, want)
	}
}

// command is a payload seen on an output topic.
type command struct{ topic, payload string }

// A second client that takes over the service's client id makes the broker
// drop the service. The service must reconnect, subscribe again and publish
// every output exactly once (CAP-12, AD-10).
func TestReconnectionResubscribesAndRepublishes(t *testing.T) {
	s := settings(t, filepath.Join(t.TempDir(), "state.json"), false)
	obs := newObserver(t, s)
	watcher := paho.NewClient(paho.NewClientOptions().
		AddBroker(fmt.Sprintf("tcp://%s:%d", s.MQTTHost, s.MQTTPort)).
		SetClientID(s.MQTTClientID + "-watcher").
		SetCleanSession(true))
	if tok := watcher.Connect(); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("watcher cannot connect: %v", tok.Error())
	}
	t.Cleanup(func() { watcher.Disconnect(100) })

	commands := make(chan command, 100)
	tok := watcher.Subscribe("zigbee2mqtt/+/set", 1, func(_ paho.Client, m paho.Message) {
		commands <- command{m.Topic(), string(m.Payload())}
	})
	if !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("observer cannot subscribe: %v", tok.Error())
	}

	clk := clock.NewForged(time.Date(2026, 1, 15, 20, 0, 0, 0, s.Zone))
	logs := &lockedBuffer{}
	compiled, _, _ := startService(t, s, clk, logs)
	outputs := len(compiled.Outputs())

	// collect reads one command per output, checks that each appears once, then
	// that nothing else follows.
	collect := func(what string) {
		t.Helper()
		seen := map[string]int{}
		limit := time.After(15 * time.Second)
		for total := 0; total < outputs; total++ {
			select {
			case c := <-commands:
				seen[c.topic]++
			case <-limit:
				t.Fatalf("%s: only %d of %d outputs published: %v", what, total, outputs, seen)
			}
		}
		time.Sleep(500 * time.Millisecond)
		for len(commands) > 0 {
			seen[(<-commands).topic]++
		}
		if len(seen) != outputs {
			t.Fatalf("%s: %d distinct topics, want %d: %v", what, len(seen), outputs, seen)
		}
		for topic, n := range seen {
			if n != 1 {
				t.Errorf("%s: %s published %d times, want once", what, topic, n)
			}
		}
	}
	collect("startup")

	// Take over the client id, then leave.
	opts := paho.NewClientOptions().
		AddBroker(fmt.Sprintf("tcp://%s:%d", s.MQTTHost, s.MQTTPort)).
		SetClientID(s.MQTTClientID).
		SetCleanSession(true).
		SetAutoReconnect(false)
	usurper := paho.NewClient(opts)
	if tok := usurper.Connect(); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("second client cannot connect: %v", tok.Error())
	}
	usurper.Disconnect(100)

	waitForLog(t, logs, "connection to the broker lost", 1)
	waitForLog(t, logs, "subscribed, publishing every output once", 2)
	collect("reconnection")

	// The subscriptions are back: a press reaches the latch and the lamp.
	obs.send("zigbee2mqtt/kitchen_switch_a", `{"action":"single"}`)
	got := map[string]string{}
	limit := time.After(10 * time.Second)
	for len(got) < 2 {
		select {
		case c := <-commands:
			got[c.topic] = c.payload
		case <-limit:
			t.Fatalf("commands after the press = %v: the service did not subscribe again", got)
		}
	}
	for _, lamp := range []string{"kitchen_lamp_1", "kitchen_lamp_2"} {
		if got["zigbee2mqtt/"+lamp+"/set"] != `{"state":"ON"}` {
			t.Errorf("commands after the press = %v, want %s ON", got, lamp)
		}
	}
}

// takeOver makes the broker drop the service by connecting with its client id.
func takeOver(t *testing.T, s config.Settings) {
	t.Helper()
	usurper := paho.NewClient(paho.NewClientOptions().
		AddBroker(fmt.Sprintf("tcp://%s:%d", s.MQTTHost, s.MQTTPort)).
		SetClientID(s.MQTTClientID).
		SetCleanSession(true).
		SetAutoReconnect(false))
	if tok := usurper.Connect(); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("second client cannot connect: %v", tok.Error())
	}
	usurper.Disconnect(100)
}

// A temperature published by a thermometer reaches the valve on its command
// topic, and again after a reconnection and at each refresh.
func TestTemperatureReachesTheValve(t *testing.T) {
	s := settings(t, filepath.Join(t.TempDir(), "state.json"), false)
	path, err := filepath.Abs("../../../docs/functional/external-temperature.yml")
	if err != nil {
		t.Fatal(err)
	}
	s.ConfigPath = path
	obs := newObserver(t, s)
	valve := obs.watch("zigbee2mqtt/trv_bathroom/set")

	clk := clock.NewForged(time.Date(2026, 1, 15, 14, 0, 0, 0, s.Zone))
	logs := &lockedBuffer{}
	startService(t, s, clk, logs)
	waitForLog(t, logs, "subscribed, publishing every output once", 1)

	expect := func(what string) {
		t.Helper()
		const want = `{"external_temperature_input":22.3}`
		select {
		case got := <-valve:
			if got != want {
				t.Fatalf("%s: valve command = %s, want %s", what, got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: no valve command", what)
		}
	}
	// Nothing was sent on connection: the first command is the temperature.
	obs.send("zigbee2mqtt/thermometer_bathroom", `{"temperature":22.3}`)
	expect("new temperature")

	refresh := clk.Now().Add(30 * time.Minute)
	waitForDeadline(t, clk, refresh)
	saved, err := os.Stat(s.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	clk.AdvanceTo(refresh)
	expect("refresh")
	waitForDeadline(t, clk, refresh.Add(30*time.Minute))
	now, err := os.Stat(s.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	// Every save renames a new file into place.
	if !os.SameFile(saved, now) {
		t.Error("a refresh wrote the state file")
	}

	takeOver(t, s)
	waitForLog(t, logs, "subscribed, publishing every output once", 2)
	expect("reconnection")
}
