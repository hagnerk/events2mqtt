package clock

import (
	"testing"
	"time"
)

var start = time.Date(2026, 11, 2, 19, 0, 0, 0, time.UTC)

// received returns the value waiting on c, if any, without blocking.
func received(c <-chan time.Time) (time.Time, bool) {
	select {
	case v := <-c:
		return v, true
	default:
		return time.Time{}, false
	}
}

func TestForgedNowAndAdvance(t *testing.T) {
	f := NewForged(start)
	if !f.Now().Equal(start) {
		t.Fatalf("Now = %v, want %v", f.Now(), start)
	}
	f.Advance(time.Hour)
	if want := start.Add(time.Hour); !f.Now().Equal(want) {
		t.Errorf("Now = %v, want %v", f.Now(), want)
	}
	f.AdvanceTo(start.Add(3 * time.Hour))
	if want := start.Add(3 * time.Hour); !f.Now().Equal(want) {
		t.Errorf("Now = %v, want %v", f.Now(), want)
	}
	f.AdvanceTo(start) // backwards: ignored
	f.Advance(-time.Hour)
	if want := start.Add(3 * time.Hour); !f.Now().Equal(want) {
		t.Errorf("Now = %v after moving backwards, want %v", f.Now(), want)
	}
}

func TestForgedTimerDoesNotFireBeforeDeadline(t *testing.T) {
	f := NewForged(start)
	tm := f.NewTimer(time.Minute)
	f.Advance(time.Minute - time.Nanosecond)
	if v, ok := received(tm.C()); ok {
		t.Fatalf("timer fired early at %v", v)
	}
	f.Advance(time.Nanosecond)
	v, ok := received(tm.C())
	if !ok {
		t.Fatal("timer did not fire at its deadline")
	}
	if want := start.Add(time.Minute); !v.Equal(want) {
		t.Errorf("fired with %v, want %v", v, want)
	}
	if _, ok := f.NextDeadline(); ok {
		t.Error("a fired timer is still pending")
	}
}

func TestForgedFiresInDeadlineOrder(t *testing.T) {
	f := NewForged(start)
	late := f.NewTimer(3 * time.Minute)
	early := f.NewTimer(time.Minute)
	other := f.NewTimer(10 * time.Minute)

	if d, ok := f.NextDeadline(); !ok || !d.Equal(start.Add(time.Minute)) {
		t.Fatalf("NextDeadline = %v, %v; want %v", d, ok, start.Add(time.Minute))
	}

	// The due timers fire, each delivering its own deadline; the later one
	// stays pending.
	f.AdvanceTo(start.Add(5 * time.Minute))
	ve, okE := received(early.C())
	vl, okL := received(late.C())
	if !okE || !okL {
		t.Fatal("due timers did not fire")
	}
	if !ve.Equal(start.Add(time.Minute)) || !vl.Equal(start.Add(3*time.Minute)) {
		t.Errorf("fired with %v and %v", ve, vl)
	}
	if _, ok := received(other.C()); ok {
		t.Error("timer fired before its deadline")
	}
	if d, ok := f.NextDeadline(); !ok || !d.Equal(start.Add(10*time.Minute)) {
		t.Errorf("NextDeadline = %v, %v; want %v", d, ok, start.Add(10*time.Minute))
	}
	if !f.Now().Equal(start.Add(5 * time.Minute)) {
		t.Errorf("Now = %v, want the advance target", f.Now())
	}
}

func TestForgedStop(t *testing.T) {
	f := NewForged(start)
	tm := f.NewTimer(time.Minute)
	if !tm.Stop() {
		t.Error("Stop of an active timer returned false")
	}
	if tm.Stop() {
		t.Error("Stop of a stopped timer returned true")
	}
	f.Advance(time.Hour)
	if _, ok := received(tm.C()); ok {
		t.Error("stopped timer fired")
	}
	if _, ok := f.NextDeadline(); ok {
		t.Error("stopped timer still pending")
	}
}

func TestForgedStopDrainsUnreadValue(t *testing.T) {
	f := NewForged(start)
	tm := f.NewTimer(time.Minute)
	f.Advance(time.Minute)
	if tm.Stop() {
		t.Error("Stop of a fired timer returned true")
	}
	if _, ok := received(tm.C()); ok {
		t.Error("stale value received after Stop")
	}
}

func TestForgedReset(t *testing.T) {
	f := NewForged(start)
	tm := f.NewTimer(time.Minute)
	f.Advance(30 * time.Second)
	if !tm.Reset(time.Minute) {
		t.Error("Reset of an active timer returned false")
	}
	f.Advance(59 * time.Second)
	if _, ok := received(tm.C()); ok {
		t.Fatal("reset timer fired at its old deadline")
	}
	f.Advance(time.Second)
	v, ok := received(tm.C())
	if want := start.Add(90 * time.Second); !ok || !v.Equal(want) {
		t.Fatalf("got %v, %v; want %v", v, ok, want)
	}

	// Reset after firing rearms the timer.
	if tm.Reset(time.Second) {
		t.Error("Reset of a fired timer returned true")
	}
	f.Advance(time.Second)
	if _, ok := received(tm.C()); !ok {
		t.Error("rearmed timer did not fire")
	}
}

func TestForgedResetDrainsUnreadValue(t *testing.T) {
	f := NewForged(start)
	tm := f.NewTimer(time.Minute)
	f.Advance(time.Minute)
	tm.Reset(time.Minute)
	if _, ok := received(tm.C()); ok {
		t.Error("stale value received after Reset")
	}
}

func TestForgedNonPositiveDurationFiresAtOnce(t *testing.T) {
	f := NewForged(start)
	tm := f.NewTimer(0)
	if v, ok := received(tm.C()); !ok || !v.Equal(start) {
		t.Errorf("got %v, %v; want %v", v, ok, start)
	}
	f.Advance(time.Minute)
	tm.Reset(-time.Second)
	if v, ok := received(tm.C()); !ok || !v.Equal(f.Now()) {
		t.Errorf("Reset(-1s): got %v, %v; want %v", v, ok, f.Now())
	}
	neg := f.NewTimer(-time.Hour)
	if v, ok := received(neg.C()); !ok || !v.Equal(f.Now()) {
		t.Errorf("NewTimer(-1h): got %v, %v; want %v", v, ok, f.Now())
	}
}

func TestRealClock(t *testing.T) {
	c := Real()
	before := time.Now()
	if now := c.Now(); now.Before(before) {
		t.Errorf("Now = %v, before %v", now, before)
	}
	tm := c.NewTimer(time.Millisecond)
	select {
	case <-tm.C():
	case <-time.After(5 * time.Second):
		t.Fatal("real timer did not fire")
	}
	tm.Reset(time.Hour)
	if !tm.Stop() {
		t.Error("Stop of an active real timer returned false")
	}
}
