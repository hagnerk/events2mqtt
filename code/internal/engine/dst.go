package engine

import (
	"fmt"
	"time"
)

// The transitions of a zone are looked up over a fixed window of years, never
// the wall clock (AD-1, AD-11): the same configuration is accepted or refused
// the same way on any day. The window covers the foreseeable life of a
// deployment; the tzdata extend rule of the zone gives the future years.
const (
	dstFirstYear = 2025
	dstLastYear  = 2050
)

// ClockTransition is a daylight saving time transition (or any other change
// of UTC offset) of a zone that hides a wall-clock bound.
type ClockTransition struct {
	// At is the instant the offset changes.
	At time.Time
	// Repeated is true when the wall-clock hour occurs twice (autumn), false
	// when it does not exist (spring).
	Repeated bool
	// From and To are the wall-clock times, "HH:MM", that start and end the
	// affected interval [From, To).
	From, To string
}

// String describes the transition for an error message.
func (t ClockTransition) String() string {
	what := "does not exist"
	if t.Repeated {
		what = "occurs twice"
	}
	return fmt.Sprintf("the transition of %s: %s to %s %s", t.At.Format("2006-01-02"), t.From, t.To, what)
}

// FindClockTransition returns the first transition of zone, within the fixed
// window of years, whose affected wall-clock interval [lo, hi) holds the
// time of day bound ("HH:MM"). A bound at hi, the end of the hour, is not
// affected. It reports false for a nil zone, an invalid bound or a bound
// that no transition touches.
func FindClockTransition(zone *time.Location, bound string) (ClockTransition, bool) {
	if zone == nil {
		return ClockTransition{}, false
	}
	tod, err := parseClock(bound)
	if err != nil {
		return ClockTransition{}, false
	}
	secs := int64(tod / time.Second)
	t := time.Date(dstFirstYear, time.January, 1, 0, 0, 0, 0, zone)
	for {
		_, end := t.ZoneBounds()
		if end.IsZero() || end.Year() > dstLastYear {
			return ClockTransition{}, false
		}
		if !end.After(t) {
			// The standard library can report the instant itself at a year
			// boundary of an extend rule: step over it.
			t = t.AddDate(0, 0, 1)
			continue
		}
		_, before := t.Zone()
		_, after := end.In(zone).Zone()
		t = end.In(zone)
		// Wall-clock seconds on both sides of the transition, as if UTC.
		wallBefore := end.Unix() + int64(before)
		wallAfter := end.Unix() + int64(after)
		lo, hi := min(wallBefore, wallAfter), max(wallBefore, wallAfter)
		if lo == hi {
			continue
		}
		for day := lo/86400 - 1; day <= lo/86400+1; day++ {
			if x := day*86400 + secs; x >= lo && x < hi {
				return ClockTransition{
					At:       end.In(zone),
					Repeated: after < before,
					From:     time.Unix(lo, 0).UTC().Format("15:04"),
					To:       time.Unix(hi, 0).UTC().Format("15:04"),
				}, true
			}
		}
	}
}
