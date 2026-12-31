package service_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/mqtt"
	"github.com/hagnerk/events2mqtt/code/internal/rules"
	"github.com/hagnerk/events2mqtt/code/internal/service"
)

const rulesYAML = `
inputs:
  valve:
    topic: t/valve
    field: state
    type: string
    values: [heat, idle]
latches:
  lamp:
    values: [off, on]
    initial: off
    events:
      press:
        topic: t/switch
        field: action
        equals: single
    transitions:
      - on: press
        from: [off]
        to: on
      - on: press
        from: [on]
        to: off
outputs:
  boiler:
    topic: t/boiler/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    min_duration: {ON: 5m}
    policies:
      - name: demand
        when: valve == "heat"
        state: ON
  light:
    topic: t/light/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - name: switch
        when: lamp == "on"
        state: ON
`

var start = time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)

type pub struct{ topic, payload string }

// fakeClient is a broker connection driven by the test.
type fakeClient struct {
	mu             sync.Mutex
	handler        mqtt.Handler
	connectErr     error
	publishErr     error
	disconnected   int
	savesAtConnect int
	published      chan pub
	dones          chan func(error)
	attempts       int
	manual         bool
	// gen is the generation deliver reports.
	gen   uint64
	store *fakeStore
}

func (f *fakeClient) Connect(topics []string, h mqtt.Handler) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savesAtConnect = f.store.count()
	if f.connectErr != nil {
		return f.connectErr
	}
	f.handler = h
	if f.manual {
		return nil
	}
	h.OnConnecting(1)
	h.OnConnected(1)
	return nil
}

func (f *fakeClient) Publish(topic string, payload []byte, done func(error)) error {
	f.mu.Lock()
	f.attempts++
	err := f.publishErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	f.published <- pub{topic, string(payload)}
	if done != nil {
		f.dones <- done
	}
	return nil
}

func (f *fakeClient) Disconnect() {
	f.mu.Lock()
	f.disconnected++
	f.mu.Unlock()
}

func (f *fakeClient) h() mqtt.Handler {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.handler
}

func (f *fakeClient) deliver(topic, payload string, retained bool) {
	f.deliverGen(f.currentGen(), topic, payload, retained)
}

func (f *fakeClient) deliverGen(gen uint64, topic, payload string, retained bool) {
	f.h().OnMessage(gen, topic, []byte(payload), retained)
}

func (f *fakeClient) currentGen() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gen
}

func (f *fakeClient) setPublishErr(err error) {
	f.mu.Lock()
	f.publishErr = err
	f.mu.Unlock()
}

type fakeStore struct {
	mu    sync.Mutex
	saves []engine.Snapshot
}

func (s *fakeStore) Load() (engine.Snapshot, []engine.Warning) { return engine.Snapshot{}, nil }

func (s *fakeStore) Save(snap engine.Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves = append(s.saves, snap)
	return nil
}

func (s *fakeStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.saves)
}

func (s *fakeStore) last() engine.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves[len(s.saves)-1]
}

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

type harness struct {
	t      *testing.T
	client *fakeClient
	store  *fakeStore
	clock  *clock.Forged
	logs   *lockedBuffer
	cancel context.CancelFunc
	done   chan error
	gone   bool
}

type options struct {
	dryRun      bool
	saveAtStart bool
	connectErr  error
	manual      bool
	// compiled replaces the rules of rulesYAML.
	compiled *engine.Compiled
}

func compile(t *testing.T) *engine.Compiled {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, []byte(rulesYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(path, time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func run(t *testing.T, o options) *harness {
	t.Helper()
	compiled := o.compiled
	if compiled == nil {
		compiled = compile(t)
	}
	state, warns := engine.Restore(compiled, engine.Snapshot{})
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	st := &fakeStore{}
	client := &fakeClient{published: make(chan pub, 100), dones: make(chan func(error), 100), store: st, connectErr: o.connectErr, manual: o.manual, gen: 1}
	logs := &lockedBuffer{}
	h := &harness{t: t, client: client, store: st, clock: clock.NewForged(start), logs: logs, done: make(chan error, 1)}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	svc := service.New(service.Config{
		Compiled: compiled, State: state, Store: st, Client: client, Clock: h.clock,
		Log: log, DryRun: o.dryRun, SaveAtStart: o.saveAtStart,
	})
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.done <- svc.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if h.gone {
			return
		}
		select {
		case <-h.done:
		case <-time.After(5 * time.Second):
		}
	})
	return h
}

func (h *harness) next() pub {
	h.t.Helper()
	select {
	case p := <-h.client.published:
		return p
	case <-time.After(5 * time.Second):
		h.t.Fatal("no publication")
		return pub{}
	}
}

// expect reads the next publications and compares them, in order.
func (h *harness) expect(want ...pub) {
	h.t.Helper()
	var got []pub
	for range want {
		got = append(got, h.next())
	}
	if !slices.Equal(got, want) {
		h.t.Fatalf("publications = %v, want %v", got, want)
	}
}

func (h *harness) stop() error {
	h.t.Helper()
	h.gone = true
	h.cancel()
	select {
	case err := <-h.done:
		return err
	case <-time.After(5 * time.Second):
		h.t.Fatal("Run did not return")
		return nil
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

var (
	boilerOff = pub{"t/boiler/set", `{"state":"OFF"}`}
	boilerOn  = pub{"t/boiler/set", `{"state":"ON"}`}
	lightOff  = pub{"t/light/set", `{"state":"OFF"}`}
	lightOn   = pub{"t/light/set", `{"state":"ON"}`}
)

func TestTopicsCoverInputsAndLatchEvents(t *testing.T) {
	got := service.Topics(compile(t))
	if want := []string{"t/switch", "t/valve"}; !slices.Equal(got, want) {
		t.Errorf("Topics = %v, want %v", got, want)
	}
}

func TestMessageChangesDecisionOnceAndIsSaved(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff) // the Reconnect Step after the first connect
	h.client.deliver("t/valve", `{"state":"heat"}`, false)
	h.client.deliver("t/valve", `{"state":"heat"}`, false) // no change
	h.client.deliver("t/switch", `{"action":"single"}`, false)
	h.expect(boilerOn, lightOn)
	// The sentinel above proves the repeated message produced nothing, and
	// saves happen before publications: reconnect, heat, press.
	if n := h.store.count(); n != 3 {
		t.Errorf("saves = %d, want 3", n)
	}
	if got := h.store.last().Outputs["boiler"].Value; got != "ON" {
		t.Errorf("saved boiler = %v", got)
	}
}

func TestDeadlineReleasesAHold(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.client.deliver("t/valve", `{"state":"heat"}`, false)
	h.expect(boilerOn)
	h.client.deliver("t/valve", `{"state":"idle"}`, false) // held by the duration of ON
	want := start.Add(5 * time.Minute)
	waitFor(t, "the hold deadline", func() bool {
		at, ok := h.clock.NextDeadline()
		return ok && at.Equal(want)
	})
	h.clock.Advance(5 * time.Minute)
	h.expect(boilerOff)
}

func TestReconnectPublishesEveryOutputOnce(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.client.h().OnConnected(1)
	h.expect(boilerOff, lightOff)
	h.client.deliver("t/switch", `{"action":"single"}`, false)
	h.expect(lightOn)
}

func TestOutageCommandsAreDropped(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.client.setPublishErr(mqtt.ErrNotConnected)
	h.client.deliver("t/valve", `{"state":"heat"}`, false)
	waitFor(t, "the drop warning", func() bool { return strings.Contains(h.logs.String(), "dropped while disconnected") })
	// The broker comes back: the Reconnect Step republishes the outputs.
	h.client.setPublishErr(nil)
	h.client.h().OnConnected(1)
	h.expect(boilerOn, lightOff)
}

func TestDryRunNeverSaves(t *testing.T) {
	h := run(t, options{dryRun: true, saveAtStart: true})
	h.expect(boilerOff, lightOff) // the adapter, not the service, drops them
	h.client.deliver("t/valve", `{"state":"heat"}`, false)
	h.expect(boilerOn)
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	if n := h.store.count(); n != 0 {
		t.Errorf("saves = %d, want 0", n)
	}
}

func changeLines(logs string) []string {
	var out []string
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, "output changed") {
			out = append(out, l)
		}
	}
	return out
}

func TestDryRunLogsTheSameChangeTraces(t *testing.T) {
	var lines [2][]string
	for i, dry := range []bool{false, true} {
		h := run(t, options{dryRun: dry})
		h.expect(boilerOff, lightOff)
		h.client.deliver("t/valve", `{"state":"heat"}`, false)
		h.expect(boilerOn)
		if err := h.stop(); err != nil {
			t.Fatal(err)
		}
		lines[i] = changeLines(h.logs.String())
	}
	if len(lines[0]) != 3 || !slices.Equal(lines[0], lines[1]) {
		t.Errorf("change logs differ:\n%q\n%q", lines[0], lines[1])
	}
	if !strings.Contains(lines[0][2], "demand") || !strings.Contains(lines[0][2], "decides") {
		t.Errorf("no trace in %q", lines[0][2])
	}
}

func TestRetainedMessagesUpdateInputsButFireNoLatchEvent(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.client.deliver("t/switch", `{"action":"single"}`, true)  // ignored by the latch
	h.client.deliver("t/valve", `{"state":"heat"}`, true)      // still updates the input
	h.client.deliver("t/switch", `{"action":"single"}`, false) // first real press: off to on
	h.expect(boilerOn, lightOn)
}

func TestSignalSavesDisconnectsAndPublishesNothing(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	before := h.store.count()
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	if h.store.count() != before+1 {
		t.Errorf("saves = %d, want %d", h.store.count(), before+1)
	}
	h.client.mu.Lock()
	disconnected := h.client.disconnected
	h.client.mu.Unlock()
	if disconnected != 1 {
		t.Errorf("Disconnect called %d times", disconnected)
	}
	if len(h.client.published) != 0 {
		t.Error("something was published on stop")
	}
}

func TestConnectFailureIsAnError(t *testing.T) {
	h := run(t, options{connectErr: errors.New("refused")})
	h.gone = true
	var err error
	select {
	case err = <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("Run = %v", err)
	}
	if h.store.count() != 0 || len(h.client.published) != 0 {
		t.Error("a failed start saved or published")
	}
}

func TestSubscribeFailureEndsTheLoop(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.client.h().OnFatal(errors.New("subscribe: denied"))
	h.gone = true
	select {
	case err := <-h.done:
		if err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestSaveAtStartHappensBeforeConnecting(t *testing.T) {
	h := run(t, options{saveAtStart: true})
	h.expect(boilerOff, lightOff)
	h.client.mu.Lock()
	n := h.client.savesAtConnect
	h.client.mu.Unlock()
	if n != 1 {
		t.Errorf("saves before connecting = %d, want 1", n)
	}
}

// blockingClient never finishes connecting until released.
type blockingClient struct {
	fakeClient
	release chan struct{}
}

func (b *blockingClient) Connect(topics []string, h mqtt.Handler) error {
	<-b.release
	return errors.New("released")
}

func TestSignalDuringConnectStopsCleanly(t *testing.T) {
	compiled := compile(t)
	state, _ := engine.Restore(compiled, engine.Snapshot{})
	st := &fakeStore{}
	client := &blockingClient{fakeClient: fakeClient{published: make(chan pub, 1), store: st}, release: make(chan struct{})}
	defer close(client.release)
	svc := service.New(service.Config{Compiled: compiled, State: state, Store: st, Client: client, Clock: clock.NewForged(start)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return while connecting")
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.disconnected != 1 {
		t.Errorf("Disconnect called %d times", client.disconnected)
	}
}

func (h *harness) nextDone() func(error) {
	h.t.Helper()
	select {
	case d := <-h.client.dones:
		return d
	case <-time.After(5 * time.Second):
		h.t.Fatal("no publication awaiting its acknowledgement")
		return nil
	}
}

func (h *harness) waitDeadline(d time.Duration) {
	h.t.Helper()
	want := start.Add(d)
	waitFor(h.t, "the retry deadline", func() bool {
		at, ok := h.clock.NextDeadline()
		return ok && at.Equal(want)
	})
}

func (h *harness) attempts() int {
	h.client.mu.Lock()
	defer h.client.mu.Unlock()
	return h.client.attempts
}

func TestRetainedMessageWaitsForTheReconnectStep(t *testing.T) {
	h := run(t, options{manual: true})
	waitFor(t, "Connect", func() bool { return h.client.h().OnMessage != nil })
	hd := h.client.h()
	hd.OnConnecting(1)
	h.client.deliver("t/valve", `{"state":"heat"}`, true)
	hd.OnConnected(1)
	// Reconnect first (every output at its initial decision), then the message.
	h.expect(boilerOff, lightOff, boilerOn)
}

func TestMessagesAfterOnConnectedKeepTheirOrder(t *testing.T) {
	h := run(t, options{manual: true})
	waitFor(t, "Connect", func() bool { return h.client.h().OnMessage != nil })
	hd := h.client.h()
	hd.OnConnecting(1)
	h.client.deliver("t/valve", `{"state":"heat"}`, true)
	hd.OnConnected(1)
	h.client.deliver("t/switch", `{"action":"single"}`, false)
	h.expect(boilerOff, lightOff, boilerOn, lightOn)
}

func TestAcknowledgedAfterOneRetry(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil) // boiler acknowledged
	light := h.nextDone()
	light(errors.New("timeout"))
	h.waitDeadline(2 * time.Second)
	h.clock.Advance(2 * time.Second)
	h.expect(lightOff)
	h.nextDone()(nil)
	if n := h.attempts(); n != 3 {
		t.Errorf("sends = %d, want 3", n)
	}
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.logs.String(), "level=ERROR") {
		t.Errorf("error logged:\n%s", h.logs.String())
	}
	// The retry ran no Step and saved nothing: one save at the Reconnect, one at the stop.
	if n := h.store.count(); n != 2 {
		t.Errorf("saves = %d, want 2", n)
	}
}

func TestGivesUpAfterFiveAttempts(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	fail := errors.New("timeout")
	h.nextDone()(fail)
	gaps := []time.Duration{2, 4, 8, 16}
	var elapsed time.Duration
	for i, g := range gaps {
		elapsed += g * time.Second
		h.waitDeadline(elapsed)
		h.clock.Advance(g * time.Second)
		h.expect(lightOff)
		if i == len(gaps)-1 {
			if strings.Contains(h.logs.String(), "level=ERROR") {
				t.Fatal("gave up too early")
			}
		}
		h.nextDone()(fail)
	}
	waitFor(t, "the error log", func() bool { return strings.Contains(h.logs.String(), "level=ERROR") })
	if _, ok := h.clock.NextDeadline(); ok {
		t.Error("a timer is still armed after giving up")
	}
	h.clock.Advance(time.Hour)
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	if n := h.attempts(); n != 1+5 {
		t.Errorf("sends = %d, want 6", n)
	}
	logs := h.logs.String()
	if n := strings.Count(logs, "level=ERROR"); n != 1 {
		t.Errorf("%d error logs, want 1:\n%s", n, logs)
	}
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, "level=ERROR") && (!strings.Contains(l, "output=light") || !strings.Contains(l, "t/light/set")) {
			t.Errorf("error log lacks the output or topic: %s", l)
		}
	}
}

func TestDecisionChangeResetsTheCycle(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	stale := h.nextDone()
	stale(errors.New("timeout")) // light OFF fails, retry pending at +2s
	h.waitDeadline(2 * time.Second)
	h.client.deliver("t/switch", `{"action":"single"}`, false)
	h.expect(lightOn)
	// The new command replaced the pending one: no retry of OFF is due.
	waitFor(t, "the retry to be cancelled", func() bool {
		_, ok := h.clock.NextDeadline()
		return !ok
	})
	stale(errors.New("late")) // stale result, ignored
	h.nextDone()(errors.New("timeout"))
	h.waitDeadline(2 * time.Second) // the count restarted: the gap is 2 s again
	h.clock.Advance(2 * time.Second)
	h.expect(lightOn)
}

func TestNoRetryWhileDisconnected(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	h.nextDone()(errors.New("timeout"))
	h.waitDeadline(2 * time.Second)
	h.client.setPublishErr(mqtt.ErrNotConnected)
	h.clock.Advance(2 * time.Second)
	waitFor(t, "the drop warning", func() bool { return strings.Contains(h.logs.String(), "dropped while disconnected") })
	if _, ok := h.clock.NextDeadline(); ok {
		t.Error("a retry is still scheduled after an outage")
	}
	h.clock.Advance(time.Hour)
	if len(h.client.published) != 0 {
		t.Error("something was sent while disconnected")
	}
	// The Reconnect republishes.
	h.client.setPublishErr(nil)
	h.client.h().OnConnected(1)
	h.expect(boilerOff, lightOff)
}

func TestNoRetryInDryRun(t *testing.T) {
	h := run(t, options{dryRun: true})
	h.expect(boilerOff, lightOff)
	h.clock.Advance(time.Hour)
	if len(h.client.dones) != 0 || h.attempts() != 2 {
		t.Errorf("dry run tracked a delivery: %d dones, %d sends", len(h.client.dones), h.attempts())
	}
}

func TestStaleResultAfterStopNeverBlocks(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	done := h.nextDone()
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range 500 {
			done(errors.New("late"))
		}
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("a late result blocked")
	}
}

func TestNotConnectedThroughDoneDropsTheCommand(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	h.nextDone()(mqtt.ErrNotConnected)
	waitFor(t, "the drop warning", func() bool { return strings.Contains(h.logs.String(), "dropped while disconnected") })
	if _, ok := h.clock.NextDeadline(); ok {
		t.Error("a retry is armed after a command dropped by the adapter")
	}
	h.clock.Advance(time.Hour)
	if len(h.client.published) != 0 {
		t.Error("the dropped command was sent again")
	}
}

func TestQueueFullSchedulesARetry(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	h.nextDone()(nil)
	h.client.setPublishErr(errors.New("publish to t/boiler/set: send queue full"))
	h.client.deliver("t/valve", `{"state":"heat"}`, false)
	h.waitDeadline(2 * time.Second)
	h.client.setPublishErr(nil)
	h.clock.Advance(2 * time.Second)
	h.expect(boilerOn)
}

// A callback of a superseded generation reaches neither the loop nor the
// Reconnect: exactly one Reconnect follows OnConnected(2), and the message of
// generation 1 never runs (it would publish boilerOn before lightOn).
func TestSupersededGenerationIsIgnored(t *testing.T) {
	h := run(t, options{manual: true})
	waitFor(t, "Connect", func() bool { return h.client.h().OnMessage != nil })
	hd := h.client.h()
	hd.OnConnecting(1)
	hd.OnConnecting(2)
	hd.OnConnected(1)
	h.client.deliverGen(1, "t/valve", `{"state":"heat"}`, false)
	hd.OnConnected(2)
	h.client.deliverGen(2, "t/switch", `{"action":"single"}`, false)
	h.expect(boilerOff, lightOff, lightOn)
	if len(h.client.published) != 0 {
		t.Errorf("unexpected publications: %d", len(h.client.published))
	}
}

// A message held for a connection that was superseded before it reached
// OnConnected is not replayed by the next connection.
func TestHeldMessageOfASupersededConnectionIsNotReplayed(t *testing.T) {
	h := run(t, options{manual: true})
	waitFor(t, "Connect", func() bool { return h.client.h().OnMessage != nil })
	hd := h.client.h()
	hd.OnConnecting(1)
	h.client.deliverGen(1, "t/valve", `{"state":"heat"}`, true) // held
	hd.OnConnecting(2)
	hd.OnConnected(2)
	h.client.deliverGen(2, "t/switch", `{"action":"single"}`, false)
	h.expect(boilerOff, lightOff, lightOn)
}

// A delivery left waiting on generation 1 is dropped, not resent, when its
// retry falls due after generation 2 was announced and before its Reconnect
// event is processed.
func TestRetryNeverCrossesAReconnection(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	h.nextDone()(errors.New("timeout")) // light waits for a retry at +2 s
	h.waitDeadline(2 * time.Second)
	hd := h.client.h()
	// The loss: Publish refuses commands while it lasts. Nothing is published
	// meanwhile, so the loop sees the reconnection only through the generation
	// that OnConnecting(2) announces.
	h.client.setPublishErr(mqtt.ErrNotConnected)
	h.client.setPublishErr(nil)
	hd.OnConnecting(2)
	h.clock.Advance(2 * time.Second)
	waitFor(t, "the drop warning", func() bool { return strings.Contains(h.logs.String(), "dropped while disconnected") })
	if n := h.attempts(); n != 2 {
		t.Errorf("sends = %d, want 2: the retry crossed the reconnection", n)
	}
	if len(h.client.published) != 0 {
		t.Error("the retry was sent on the next connection")
	}
	if _, ok := h.clock.NextDeadline(); ok {
		t.Error("a retry is still armed after the drop")
	}
	hd.OnConnected(2)
	h.expect(boilerOff, lightOff)
}

// A generation-1 timeout reported only after OnConnecting(2) arms a retry
// that belongs to generation 1: it is dropped, not resent.
func TestLateTimeoutOfASupersededConnectionIsNotRetried(t *testing.T) {
	h := run(t, options{})
	h.expect(boilerOff, lightOff)
	h.nextDone()(nil)
	light := h.nextDone()
	hd := h.client.h()
	hd.OnConnecting(2)
	light(errors.New("timeout")) // arms a retry with generation 1, due at +2 s
	h.waitDeadline(2 * time.Second)
	h.clock.Advance(2 * time.Second)
	waitFor(t, "the drop warning", func() bool { return strings.Contains(h.logs.String(), "dropped while disconnected") })
	if n := h.attempts(); n != 2 {
		t.Errorf("sends = %d, want 2: the retry crossed the reconnection", n)
	}
	if len(h.client.published) != 0 {
		t.Error("the retry was sent on the next connection")
	}
	hd.OnConnected(2)
	h.expect(boilerOff, lightOff)
}

// An OnConnecting of a superseded generation, arriving late, changes nothing:
// it neither holds messages nor discards the held ones of generation 2.
func TestStaleOnConnectingIsIgnored(t *testing.T) {
	h := run(t, options{manual: true})
	waitFor(t, "Connect", func() bool { return h.client.h().OnMessage != nil })
	hd := h.client.h()
	hd.OnConnecting(1)
	hd.OnConnecting(2)
	h.client.deliverGen(2, "t/valve", `{"state":"heat"}`, true) // held for generation 2
	hd.OnConnecting(1)                                          // stale
	hd.OnConnected(2)
	h.client.deliverGen(2, "t/switch", `{"action":"single"}`, false)
	h.expect(boilerOff, lightOff, boilerOn, lightOn)
}

// A refresh is sent at its deadline and writes nothing.
func TestRefreshSendsAgainWithoutSaving(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.yaml")
	cfg := `inputs:
  temp: {topic: t/temp, field: temperature, type: number}
outputs:
  valve: {topic: t/valve/set, value: temp, field: external_temperature_input, refresh: 30m}
`
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(path, time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := run(t, options{compiled: c})
	waitFor(t, "Connect", func() bool { return h.client.h().OnMessage != nil })
	h.client.deliver("t/temp", `{"temperature":22.4}`, false)
	want := pub{"t/valve/set", `{"external_temperature_input":22.4}`}
	h.expect(want)
	h.nextDone()(nil)
	h.waitDeadline(30 * time.Minute)
	saves := h.store.count()

	h.clock.Advance(30 * time.Minute)
	h.expect(want)
	h.waitDeadline(time.Hour)
	if got := h.store.count(); got != saves {
		t.Errorf("a refresh saved the state: %d saves, want %d", got, saves)
	}
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "reason=refresh") {
		t.Errorf("logs:\n%s", logs)
	}
	// The change log, once: a refresh is not a change.
	changes := changeLines(logs)
	if len(changes) != 1 || !strings.Contains(changes[0], "output=valve state=22.4") ||
		!strings.Contains(changes[0], `22.4 (current: none)\n  value: temp`) {
		t.Errorf("change lines = %q", changes)
	}
}

// A retry sends the payload of the named state again.
func TestRetryOfANamedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, []byte(`
inputs:
  mode: {topic: t/mode, field: mode, type: string}
outputs:
  lamp:
    topic: t/lamp/set
    default: dim
    states:
      dim: {state: ON, brightness: 20}
      high: {state: ON, brightness: 254}
      dark: {state: OFF}
    policies:
      - {name: bright, when: mode == "read", state: high}
      - {name: night, when: mode == "sleep", state: dark}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := rules.Load(path, time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := run(t, options{compiled: c})
	h.expect(pub{"t/lamp/set", `{"brightness":20,"state":"ON"}`})
	h.nextDone()(nil)
	h.client.deliver("t/mode", `{"mode":"read"}`, false)
	high := pub{"t/lamp/set", `{"brightness":254,"state":"ON"}`}
	h.expect(high)
	h.nextDone()(errors.New("timeout"))
	h.waitDeadline(2 * time.Second)
	h.clock.Advance(2 * time.Second)
	h.expect(high)
	h.nextDone()(nil)
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	changes := changeLines(h.logs.String())
	if len(changes) != 2 || !strings.Contains(changes[0], "output=lamp state=dim") ||
		!strings.Contains(changes[1], "output=lamp state=high") || !strings.Contains(changes[1], "lamp = high (current: dim)") {
		t.Errorf("change lines = %q", changes)
	}
}
