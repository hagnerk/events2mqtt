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
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/mqtt"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

// Client is the broker connection the loop needs; *mqtt.Client satisfies it.
type Client interface {
	// Connect connects, then subscribes to topics and calls h.OnConnected
	// after every (re)connection.
	Connect(topics []string, h mqtt.Handler) error
	// Publish sends a command. A command that cannot be sent is dropped and
	// reported as an error.
	Publish(topic string, payload []byte) error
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
}

// New returns a Service.
func New(cfg Config) *Service {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg, log: log, state: cfg.State}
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

	messages := make(chan engine.Message, 256)
	reconnected := make(chan struct{}, 1)
	failures := make(chan error, 1)
	stopped := make(chan struct{})

	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	loopDone := make(chan error, 1)
	go func() {
		defer close(stopped)
		loopDone <- s.loop(loopCtx, messages, reconnected, failures)
	}()

	handler := mqtt.Handler{
		OnMessage: func(topic string, payload []byte, retained bool) {
			select {
			case messages <- engine.Message{Topic: topic, Payload: payload, Retained: retained}:
			case <-stopped:
			}
		},
		OnConnected: func() {
			select {
			case reconnected <- struct{}{}:
			default: // one is already pending; it covers this one
			}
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

// loop is the only goroutine that reads or replaces s.state.
func (s *Service) loop(ctx context.Context, messages <-chan engine.Message, reconnected <-chan struct{}, failures <-chan error) error {
	timer := s.cfg.Clock.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()

	for {
		var trigger engine.Trigger
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return err
		case m := <-messages:
			trigger = m
		case <-reconnected:
			s.log.Info("subscribed, publishing every output once")
			trigger = engine.Reconnect{}
		case <-timer.C():
			trigger = engine.Deadline{}
		}
		s.step(trigger, timer)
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
		if err := s.cfg.Client.Publish(p.Topic, p.Payload); err != nil {
			if errors.Is(err, mqtt.ErrNotConnected) {
				s.log.Warn("command dropped while disconnected", "output", p.Output, "state", p.State)
				continue
			}
			s.log.Error("cannot publish", "output", p.Output, "error", err)
			continue
		}
		s.log.Debug("published", "output", p.Output, "topic", p.Topic, "state", p.State, "reason", p.Reason)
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
