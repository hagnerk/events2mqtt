// Package clock is the only source of domain time. Real reads the wall
// clock; Forged is driven by tests.
package clock

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

// Clock gives the current instant and timers.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
}

// Timer delivers the instant it fires on C. Stop and Reset follow the
// time.Timer semantics of Go 1.23 and later: after either returns, no stale
// value is received from C.
type Timer interface {
	C() <-chan time.Time
	// Stop prevents the timer from firing. It reports whether the timer was
	// active.
	Stop() bool
	// Reset rearms the timer to fire after d. It reports whether the timer
	// was active.
	Reset(d time.Duration) bool
}

// Real returns the wall clock.
func Real() Clock {
	return realClock{}
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTimer(d time.Duration) Timer {
	return realTimer{t: time.NewTimer(d)}
}

type realTimer struct {
	t *time.Timer
}

func (r realTimer) C() <-chan time.Time        { return r.t.C }
func (r realTimer) Stop() bool                 { return r.t.Stop() }
func (r realTimer) Reset(d time.Duration) bool { return r.t.Reset(d) }

// Forged is a clock that moves only when told to. It is safe for concurrent
// use.
type Forged struct {
	mu     sync.Mutex
	now    time.Time
	timers []*forgedTimer // active timers
	seq    uint64
}

// NewForged returns a forged clock set to t.
func NewForged(t time.Time) *Forged {
	return &Forged{now: t}
}

// Now returns the forged instant.
func (f *Forged) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// NewTimer returns a timer firing once the clock reaches Now()+d. A timer
// with d <= 0 fires immediately.
func (f *Forged) NewTimer(d time.Duration) Timer {
	t := &forgedTimer{clock: f, c: make(chan time.Time, 1)}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.arm(t, d)
	return t
}

// Advance moves the clock forward by d, firing every due timer in deadline
// order. A negative d does nothing.
func (f *Forged) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.advanceTo(f.now.Add(d))
}

// AdvanceTo moves the clock forward to t, firing every due timer in deadline
// order. An instant before Now does nothing.
func (f *Forged) AdvanceTo(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.advanceTo(t)
}

// NextDeadline returns the earliest deadline of the active timers.
func (f *Forged) NextDeadline() (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.timers) == 0 {
		return time.Time{}, false
	}
	return f.timers[0].deadline, true
}

// advanceTo moves the clock to each due deadline in turn, so that a timer
// fires with the clock set to its own deadline. Callers hold f.mu.
func (f *Forged) advanceTo(target time.Time) {
	if target.Before(f.now) {
		return
	}
	for len(f.timers) > 0 && !f.timers[0].deadline.After(target) {
		t := f.timers[0]
		if t.deadline.After(f.now) {
			f.now = t.deadline
		}
		f.fire(t)
	}
	f.now = target
}

// arm schedules t at now+d. When d <= 0, it fires at once with now, never an
// earlier instant. Callers hold f.mu.
func (f *Forged) arm(t *forgedTimer, d time.Duration) {
	if d <= 0 {
		t.deadline = f.now
		t.active = true
		f.fire(t)
		return
	}
	t.deadline = f.now.Add(d)
	f.seq++
	t.seq = f.seq
	t.active = true
	f.timers = append(f.timers, t)
	slices.SortStableFunc(f.timers, func(a, b *forgedTimer) int {
		if c := a.deadline.Compare(b.deadline); c != 0 {
			return c
		}
		return cmp.Compare(a.seq, b.seq)
	})
}

// fire delivers t's deadline and deactivates it. Callers hold f.mu.
func (f *Forged) fire(t *forgedTimer) {
	f.remove(t)
	t.active = false
	select {
	case t.c <- t.deadline:
	default:
	}
}

// remove drops t from the active timers. Callers hold f.mu.
func (f *Forged) remove(t *forgedTimer) {
	f.timers = slices.DeleteFunc(f.timers, func(x *forgedTimer) bool { return x == t })
}

type forgedTimer struct {
	clock    *Forged
	c        chan time.Time
	deadline time.Time
	seq      uint64
	active   bool
}

func (t *forgedTimer) C() <-chan time.Time { return t.c }

func (t *forgedTimer) Stop() bool {
	f := t.clock
	f.mu.Lock()
	defer f.mu.Unlock()
	wasActive := t.active
	f.remove(t)
	t.active = false
	t.drain()
	return wasActive
}

func (t *forgedTimer) Reset(d time.Duration) bool {
	f := t.clock
	f.mu.Lock()
	defer f.mu.Unlock()
	wasActive := t.active
	f.remove(t)
	t.drain()
	f.arm(t, d)
	return wasActive
}

// drain discards a delivered but unread value.
func (t *forgedTimer) drain() {
	select {
	case <-t.c:
	default:
	}
}
