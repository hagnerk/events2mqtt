// Package service is the loop of `events2mqtt run` (AD-2, AD-10). One goroutine
// owns the State; paho callbacks and timers only send on channels. Every
// change goes through engine.Step, whose results the loop publishes and saves.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/mqtt"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

// Client is the broker connection the loop needs; *mqtt.Client satisfies it.
type Client interface {
	// Connect connects, then on every (re)connection calls h.OnConnecting,
	// subscribes to topics and calls h.OnConnected.
	Connect(topics []string, h mqtt.Handler) error
	// Publish sends a command without blocking. It returns
	// mqtt.ErrNotConnected at once while the connection is down or not yet
	// subscribed (before OnConnected), and an error naming the topic at once
	// when the adapter queue is full (a failed attempt, retried); otherwise it
	// returns nil and calls done once, from another goroutine, with the
	// outcome. done gets mqtt.ErrNotConnected for a command queued, or handed
	// over but not acknowledged, at a connection loss or at Disconnect. In
	// dry-run it returns nil and never calls done.
	Publish(topic string, payload []byte, done func(error)) error
	// Disconnect closes the connection cleanly.
	Disconnect()
}

// Config is what a Service is built from.
type Config struct {
	Compiled *engine.Compiled
	// State is the restored state the loop starts from.
	State  engine.State
	Store  store.Store
	Client Client
	Clock  clock.Clock
	// Log is tagged with the "service" component; nil discards.
	Log *slog.Logger
	// DryRun keeps the state file untouched. The engine behaves as if every
	// publication were sent; dropping them is up to the Client.
	DryRun bool
	// SaveAtStart saves the restored state before connecting, because
	// restoring dropped entries. Ignored in dry-run.
	SaveAtStart bool
}

// Service runs the loop.
type Service struct {
	cfg   Config
	log   *slog.Logger
	state engine.State

	// The fields below are owned by the loop goroutine; delivered and stopped
	// are set by Run before it starts.
	deliveries map[string]*delivery
	seq        uint64
	delivered  chan result
	stopped    <-chan struct{}

	// generation is the generation of the latest connection announced by
	// OnConnecting (see mqtt.Handler). The handler writes it inside the paho
	// callback; the loop reads it.
	generation atomic.Uint64
}

// New returns a Service.
func New(cfg Config) *Service {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg, log: log, state: cfg.State, deliveries: map[string]*delivery{}}
}

// Topics returns every topic an input or a latch event reads, sorted and
// without duplicates.
func Topics(c *engine.Compiled) []string {
	var topics []string
	for _, in := range c.Inputs() {
		topics = append(topics, in.Topic)
	}
	for _, l := range c.Latches() {
		for _, ev := range l.Events {
			topics = append(topics, ev.Topic)
		}
	}
	slices.Sort(topics)
	return slices.Compact(topics)
}

// Run connects, then handles messages, deadlines and reconnections until ctx
// is cancelled or a failure ends the loop. On cancellation it finishes the
// current Step, saves the state (not in dry-run), disconnects and returns nil.
// It publishes nothing on the way out. The state is owned by the loop
// goroutine; Run does not touch it while the loop runs.
func (s *Service) Run(ctx context.Context) error {
	if s.cfg.SaveAtStart {
		s.save()
	}

	events := make(chan event, 256)
	failures := make(chan error, 1)
	stopped := make(chan struct{})
	s.delivered = make(chan result, 64)
	s.stopped = stopped

	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	loopDone := make(chan error, 1)
	go func() {
		defer close(stopped)
		loopDone <- s.loop(loopCtx, events, failures)
	}()

	// mu orders what reaches the loop. Between OnConnecting and OnConnected,
	// messages are held; OnConnected sends the Reconnect event and then the
	// held messages, so the loop runs the Reconnect Step of a connection
	// before any message of it. Sending under mu keeps a later message from
	// overtaking the flush.
	var (
		mu         sync.Mutex
		connecting bool
		held       []event
		latest     uint64
	)
	send := func(ev event) {
		select {
		case events <- ev:
		case <-stopped:
		}
	}
	handler := mqtt.Handler{
		OnConnecting: func(gen uint64) {
			mu.Lock()
			defer mu.Unlock()
			if gen < latest {
				return
			}
			latest = gen
			s.generation.Store(gen)
			connecting = true
			held = nil
		},
		OnMessage: func(gen uint64, topic string, payload []byte, retained bool) {
			ev := event{msg: engine.Message{Topic: topic, Payload: payload, Retained: retained}}
			mu.Lock()
			defer mu.Unlock()
			if gen != latest {
				return
			}
			if connecting {
				held = append(held, ev)
				return
			}
			send(ev)
		},
		OnConnected: func(gen uint64) {
			mu.Lock()
			defer mu.Unlock()
			if gen != latest {
				return
			}
			connecting = false
			send(event{reconnect: true})
			for _, ev := range held {
				send(ev)
			}
			held = nil
		},
		OnFatal: func(err error) {
			select {
			case failures <- err:
			default:
			}
		},
	}

	connected := make(chan error, 1)
	go func() { connected <- s.cfg.Client.Connect(Topics(s.cfg.Compiled), handler) }()
	var err error
	select {
	case err = <-connected:
	case <-ctx.Done():
		// A signal while connecting: stop without waiting for the broker.
		cancel()
		<-loopDone
		s.cfg.Client.Disconnect()
		s.log.Info("stopped before the first connection")
		return nil
	}
	if err != nil {
		cancel()
		<-loopDone
		s.cfg.Client.Disconnect()
		return fmt.Errorf("connect: %w", err)
	}

	loopErr := <-loopDone
	if !s.cfg.DryRun {
		s.save()
	}
	s.cfg.Client.Disconnect()
	if loopErr != nil {
		return loopErr
	}
	s.log.Info("stopped")
	return nil
}

// event is what the adapter hands to the loop, in order: a message or the
// Reconnect of a connection.
type event struct {
	reconnect bool
	msg       engine.Message
}

// result is the outcome of one send, reported by the adapter.
type result struct {
	output string
	seq    uint64
	err    error
}

// Retry policy for an unacknowledged command (AD-17): at most maxAttempts
// sends in all, waiting retryBase, then twice as long, between them.
const (
	maxAttempts = 5
	retryBase   = 2 * time.Second
)

// delivery is the delivery state of one output: the command being sent and how
// many times it was. It is owned by the loop and never persisted.
type delivery struct {
	output  string
	topic   string
	payload []byte
	// attempt counts the sends made.
	attempt int
	// seq identifies the publication; a result with another seq is stale.
	seq uint64
	// waiting is true while the next send is due at due.
	waiting bool
	due     time.Time
	// gen is the latest generation announced by OnConnecting when the command
	// was last transmitted.
	gen uint64
}

// loop is the only goroutine that reads or replaces s.state and s.deliveries.
func (s *Service) loop(ctx context.Context, events <-chan event, failures <-chan error) error {
	timer := s.cfg.Clock.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	retry := s.cfg.Clock.NewTimer(time.Hour)
	retry.Stop()
	defer retry.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return err
		case ev := <-events:
			if ev.reconnect {
				s.log.Info("subscribed, publishing every output once")
				s.step(engine.Reconnect{}, timer)
			} else {
				s.step(ev.msg, timer)
			}
		case <-timer.C():
			s.step(engine.Deadline{}, timer)
		case r := <-s.delivered:
			s.onResult(r)
		case <-retry.C():
			s.resendDue()
		}
		s.armRetry(retry)
	}
}

// armRetry points the retry timer at the earliest resend due, or stops it.
func (s *Service) armRetry(retry clock.Timer) {
	var next time.Time
	for _, d := range s.deliveries {
		if d.waiting && (next.IsZero() || d.due.Before(next)) {
			next = d.due
		}
	}
	if next.IsZero() {
		retry.Stop()
		return
	}
	retry.Reset(next.Sub(s.cfg.Clock.Now()))
}

// publish sends a command and, outside dry-run, tracks it until the broker
// acknowledges it. It replaces the pending command of the output.
func (s *Service) publish(p engine.Publication) {
	if s.cfg.DryRun {
		if err := s.cfg.Client.Publish(p.Topic, p.Payload, nil); err != nil {
			s.log.Error("cannot publish", "output", p.Output, "error", err)
			return
		}
		s.log.Debug("published", "output", p.Output, "topic", p.Topic, "state", p.State, "reason", p.Reason)
		return
	}
	s.seq++
	d := &delivery{output: p.Output, topic: p.Topic, payload: p.Payload, seq: s.seq}
	s.deliveries[p.Output] = d
	s.log.Debug("publishing", "output", p.Output, "topic", p.Topic, "state", p.State, "reason", p.Reason)
	s.transmit(d)
}

// transmit makes one attempt to send d.
func (s *Service) transmit(d *delivery) {
	d.attempt++
	d.waiting = false
	d.gen = s.generation.Load()
	output, seq := d.output, d.seq
	err := s.cfg.Client.Publish(d.topic, d.payload, func(err error) {
		select {
		case s.delivered <- result{output: output, seq: seq, err: err}:
		case <-s.stopped:
		}
	})
	switch {
	case errors.Is(err, mqtt.ErrNotConnected):
		// No retry during an outage: the Reconnect that follows republishes.
		s.log.Warn("command dropped while disconnected", "output", d.output, "topic", d.topic)
		delete(s.deliveries, d.output)
	case err != nil:
		s.failed(d, err)
	}
}

// onResult handles the acknowledgement or the failure of a send.
func (s *Service) onResult(r result) {
	d, ok := s.deliveries[r.output]
	if !ok || d.seq != r.seq {
		return // a result for a command that was replaced or is settled
	}
	if errors.Is(r.err, mqtt.ErrNotConnected) {
		// Lost between the queue and the wire: dropped, as in transmit.
		s.log.Warn("command dropped while disconnected", "output", d.output, "topic", d.topic)
		delete(s.deliveries, d.output)
		return
	}
	if r.err != nil {
		s.failed(d, r.err)
		return
	}
	s.log.Debug("command acknowledged", "output", d.output, "topic", d.topic, "attempt", d.attempt)
	delete(s.deliveries, d.output)
}

// failed records a failed attempt and schedules the next one, or gives up.
func (s *Service) failed(d *delivery, err error) {
	if d.attempt >= maxAttempts {
		s.log.Error("giving up on a command the broker never acknowledged",
			"output", d.output, "topic", d.topic, "attempts", d.attempt, "error", err)
		delete(s.deliveries, d.output)
		return
	}
	wait := retryBase << (d.attempt - 1)
	s.log.Warn("command not acknowledged, will retry",
		"output", d.output, "topic", d.topic, "attempt", d.attempt, "retry_in", wait, "error", err)
	d.waiting = true
	d.due = s.cfg.Clock.Now().Add(wait)
}

// resendDue sends again every command whose retry is due, except one last
// sent on an earlier connection, which is dropped. It runs no Step and saves
// nothing.
func (s *Service) resendDue() {
	now := s.cfg.Clock.Now()
	var due []*delivery
	for _, d := range s.deliveries {
		if d.waiting && !d.due.After(now) {
			due = append(due, d)
		}
	}
	slices.SortFunc(due, func(a, b *delivery) int { return strings.Compare(a.output, b.output) })
	gen := s.generation.Load()
	for _, d := range due {
		if d.gen < gen {
			// Never across a reconnection: the Reconnect Step republishes.
			s.log.Warn("command dropped while disconnected", "output", d.output, "topic", d.topic)
			delete(s.deliveries, d.output)
			continue
		}
		s.transmit(d)
	}
}

// step takes one engine Step and applies its result: warnings and change
// traces are logged, publications are sent, the state is saved, and the timer
// is reset to the next deadline.
func (s *Service) step(trigger engine.Trigger, timer clock.Timer) {
	now := s.cfg.Clock.Now()
	if z := s.cfg.Compiled.Zone(); z != nil {
		now = now.In(z)
	}
	next, res := engine.Step(s.cfg.Compiled, s.state, now, trigger)
	s.state = next

	for _, w := range res.Warnings {
		s.log.Warn(w.Message, "item", w.Item)
	}
	for _, p := range res.Publications {
		if p.Reason != "changed" {
			continue
		}
		for _, t := range res.Traces {
			if t.Output == p.Output {
				s.log.Info("output changed", "output", p.Output, "state", p.State, "trace", engine.FormatTrace(t))
			}
		}
	}

	// Save before publishing: a crash in between is repaired by the Reconnect
	// Step of the next start, whereas the opposite order could lose the
	// commanded state.
	if res.StateChanged && !s.cfg.DryRun {
		s.save()
	}
	for _, p := range res.Publications {
		s.publish(p)
	}

	if res.Deadline.IsZero() {
		timer.Stop()
		return
	}
	timer.Reset(res.Deadline.Sub(s.cfg.Clock.Now()))
}

// save writes the state; a failure is logged and the loop carries on, since
// the next change saves again.
func (s *Service) save() {
	if s.cfg.DryRun {
		return
	}
	if err := s.cfg.Store.Save(engine.Export(s.state)); err != nil {
		s.log.Error("cannot save the state", "error", err)
	}
}
