package engine

import (
	"errors"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func paris(t *testing.T) *time.Location {
	t.Helper()
	z, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skipf("no tzdata: %v", err)
	}
	return z
}

var testSchema = Schema{
	"trv_living_room":      {Kind: KindString, Values: []string{"heat", "idle"}},
	"trv_bedroom":          {Kind: KindString, Values: []string{"heat", "idle"}},
	"trv_living_room_temp": {Kind: KindNumber},
	"trv_bedroom_temp":     {Kind: KindNumber},
	"pir_kitchen":          {Kind: KindBool},
	"pir_living_room":      {Kind: KindBool},
	"any_motion":           {Kind: KindBool},
	"kitchen_level":        {Kind: KindString, Values: []string{"off", "low", "high"}},
	"state_age":            {Kind: KindDuration},
	"free_text":            {Kind: KindString},
}

func mustCompile(t *testing.T, src string) *Expr {
	t.Helper()
	e, err := CompileExpr(src, testSchema)
	if err != nil {
		t.Fatalf("CompileExpr(%q): %v", src, err)
	}
	return e
}

func evalBool(t *testing.T, src string, c *EvalContext) bool {
	t.Helper()
	b, err := mustCompile(t, src).EvalBool(c)
	if err != nil {
		t.Fatalf("EvalBool(%q): %v", src, err)
	}
	return b
}

func vars(kv ...any) *EvalContext {
	m := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return &EvalContext{Vars: m, Now: time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC), Zone: time.UTC}
}

func TestNilSemantics(t *testing.T) {
	// Every item is never seen: nil in Vars.
	silent := vars()
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{`trv_living_room == "heat"`, false},
		{`trv_living_room != "heat"`, true},
		{`trv_living_room_temp < 7`, false},
		{`trv_living_room_temp <= 7`, false},
		{`trv_living_room_temp > 7`, false},
		{`trv_living_room_temp >= 7`, false},
		{`7 > trv_living_room_temp`, false},
		{`pir_kitchen`, false},
		{`not pir_kitchen`, true},
		{`!pir_kitchen`, true},
		{`pir_kitchen && true`, false},
		{`pir_kitchen || pir_living_room`, false},
		{`pir_kitchen ? true : false`, false},
		{`any(pir_kitchen, pir_living_room)`, false},
		{`all(pir_kitchen, pir_living_room)`, false},
		{`pir_kitchen == nil`, true},
		{`pir_kitchen != nil`, false},
		{`trv_living_room == nil`, true},
		{`trv_living_room == "heat" || trv_living_room == nil`, true},
		{`trv_living_room in ["heat"]`, false},
		{`any(trv_living_room_temp < 7, trv_bedroom_temp < 7)`, false},
	} {
		if got := evalBool(t, tc.src, silent); got != tc.want {
			t.Errorf("%s = %v, want %v", tc.src, got, tc.want)
		}
	}
}

func TestAnyAllWithOneSilentInput(t *testing.T) {
	c := vars("trv_living_room", "heat")
	if !evalBool(t, `any(trv_living_room == "heat", trv_bedroom == "heat")`, c) {
		t.Error("any() must be true once one operand is true")
	}
	if evalBool(t, `all(trv_living_room == "heat", trv_bedroom == "heat")`, c) {
		t.Error("all() must stay false while one operand is silent")
	}
	c = vars("trv_living_room", "heat", "trv_bedroom", "heat")
	if !evalBool(t, `all(trv_living_room == "heat", trv_bedroom == "heat")`, c) {
		t.Error("all() must be true once every operand is true")
	}
	if !evalBool(t, `any(pir_kitchen, pir_living_room)`, vars("pir_living_room", true)) {
		t.Error("any() over bool inputs")
	}
}

func TestOrderedComparisons(t *testing.T) {
	c := vars("trv_living_room_temp", 6.5, "state_age", 500*time.Millisecond)
	for src, want := range map[string]bool{
		`trv_living_room_temp < 7`:           true,
		`trv_living_room_temp >= 7`:          false,
		`7 > trv_living_room_temp`:           true,
		`state_age < duration("1s")`:         true,
		`state_age >= duration("1s")`:        false,
		`"a" < "b"`:                          true,
		`duration("1h") > duration("30m")`:   true,
		`not (trv_living_room_temp < 7)`:     false,
		`trv_living_room_temp < 7 && !false`: true,
	} {
		if got := evalBool(t, src, c); got != want {
			t.Errorf("%s = %v, want %v", src, got, want)
		}
	}
}

func TestSince(t *testing.T) {
	now := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	stopped := map[SinceKey]time.Time{{Name: "any_motion", Value: true}: now.Add(-20 * time.Minute)}
	key := SinceKey{Name: "any_motion", Value: true}

	for _, tc := range []struct {
		name string
		vars map[string]any
		src  string
		want bool
	}{
		{"equal now is 0", map[string]any{"any_motion": true}, `since(any_motion, true) < duration("1s")`, true},
		{"20 minutes ago", map[string]any{"any_motion": false}, `since(any_motion, true) < duration("30m")`, true},
		{"20 minutes ago, 10m window", map[string]any{"any_motion": false}, `since(any_motion, true) < duration("10m")`, false},
		{"mirrored", map[string]any{"any_motion": false}, `duration("10m") < since(any_motion, true)`, true},
		{"never stopped is infinite", map[string]any{"any_motion": nil}, `since(pir_kitchen, true) < duration("1000h")`, false},
		{"infinite is above", map[string]any{}, `since(pir_kitchen, true) >= duration("1000h")`, true},
		{"infinite is not at most", map[string]any{}, `since(pir_kitchen, true) <= duration("1000h")`, false},
		{"string item", map[string]any{"kitchen_level": "low"}, `since(kitchen_level, "high") > duration("1s")`, true},
		{"string item equal", map[string]any{"kitchen_level": "high"}, `since(kitchen_level, "high") <= duration("0s")`, true},
		{"combined", map[string]any{"any_motion": false}, `not (since(any_motion, true) < duration("10m"))`, true},
	} {
		c := &EvalContext{Vars: tc.vars, Now: now, Zone: time.UTC, Stopped: stopped}
		if got := evalBool(t, tc.src, c); got != tc.want {
			t.Errorf("%s: %s = %v, want %v", tc.name, tc.src, got, tc.want)
		}
	}

	e := mustCompile(t, `since(any_motion, true) < duration("30m") && since(kitchen_level, "low") > duration("1s")`)
	if len(e.Since) != 2 || e.Since[0] != key || e.Since[1] != (SinceKey{Name: "kitchen_level", Value: "low"}) {
		t.Errorf("Since = %v", e.Since)
	}
	if got := strings.Join(e.Refs, ","); got != "any_motion,kitchen_level" {
		t.Errorf("Refs = %s", got)
	}
}

func TestSinceResultValue(t *testing.T) {
	now := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	c := &EvalContext{
		Vars:    map[string]any{"any_motion": false},
		Now:     now,
		Stopped: map[SinceKey]time.Time{{Name: "any_motion", Value: true}: at},
	}
	out, err := fnSince(&runCtx{Context: noContext{}, EvalContext: c}, "any_motion", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.(Elapsed); got.Duration != time.Minute || got.Infinite || !got.Since.Equal(at) {
		t.Errorf("Elapsed = %+v", got)
	}
}

func TestTimeBetween(t *testing.T) {
	zone := paris(t)
	at := func(h, m int) *EvalContext {
		return &EvalContext{Vars: map[string]any{}, Zone: zone, Now: time.Date(2026, 11, 2, h, m, 0, 0, zone)}
	}
	for _, tc := range []struct {
		src  string
		h, m int
		want bool
	}{
		{`time_between("23:00", "06:00")`, 21, 14, false},
		{`time_between("23:00", "06:00")`, 22, 59, false},
		{`time_between("23:00", "06:00")`, 23, 0, true},
		{`time_between("23:00", "06:00")`, 3, 0, true},
		{`time_between("23:00", "06:00")`, 5, 59, true},
		{`time_between("23:00", "06:00")`, 6, 0, false},
		{`time_between("08:00", "12:30")`, 8, 0, true},
		{`time_between("08:00", "12:30")`, 12, 30, false},
		{`time_between("08:00", "12:30")`, 7, 59, false},
	} {
		if got := evalBool(t, tc.src, at(tc.h, tc.m)); got != tc.want {
			t.Errorf("%s at %02d:%02d = %v, want %v", tc.src, tc.h, tc.m, got, tc.want)
		}
	}
	// The same instant read in another zone has another local time.
	c := &EvalContext{Vars: map[string]any{}, Zone: zone, Now: time.Date(2026, 11, 2, 22, 30, 0, 0, time.UTC)}
	if !evalBool(t, `time_between("23:00", "06:00")`, c) {
		t.Error("22:30 UTC is 23:30 in Paris")
	}
	if _, err := mustCompile(t, `time_between("23:00", "06:00")`).Eval(&EvalContext{Vars: map[string]any{}}); err == nil {
		t.Error("a missing zone must be an error, never UTC")
	}
}

func TestSunBelowHorizon(t *testing.T) {
	zone := paris(t)
	strasbourg := &Coordinates{Latitude: 48.58, Longitude: 7.75}
	at := func(h, m int) *EvalContext {
		return &EvalContext{Vars: map[string]any{}, Zone: zone, Coordinates: strasbourg,
			Now: time.Date(2026, 11, 2, h, m, 0, 0, zone)}
	}
	// Early November in Strasbourg: sunrise about 07:25, sunset about 17:15 local.
	for _, tc := range []struct {
		src  string
		h, m int
		want bool
	}{
		{`sun_below_horizon()`, 12, 0, false},
		{`sun_below_horizon()`, 3, 0, true},
		{`sun_below_horizon()`, 22, 0, true},
		{`sun_below_horizon()`, 6, 0, true},
		{`sun_below_horizon()`, 9, 0, false},
		{`sun_below_horizon()`, 17, 0, false},
		{`sun_below_horizon()`, 18, 0, true},
		{`sun_below_horizon("-20m")`, 17, 0, true}, // 17:00 is after sunset - 20 min
		{`sun_below_horizon("-20m")`, 16, 30, false},
		{`sun_below_horizon("2h")`, 18, 0, false}, // sunset + 2h is after 18:00
		{`sun_below_horizon("2h")`, 20, 0, true},
	} {
		if got := evalBool(t, tc.src, at(tc.h, tc.m)); got != tc.want {
			t.Errorf("%s at %02d:%02d = %v, want %v", tc.src, tc.h, tc.m, got, tc.want)
		}
	}
	if _, err := mustCompile(t, `sun_below_horizon()`).Eval(&EvalContext{Vars: map[string]any{}, Zone: zone}); err == nil {
		t.Error("missing coordinates must be an error")
	}
	if !mustCompile(t, `sun_below_horizon("-20m")`).UsesSun || mustCompile(t, `pir_kitchen`).UsesSun {
		t.Error("UsesSun")
	}
}

func TestSunPolar(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Oslo")
	if err != nil {
		t.Skip(err)
	}
	north := Coordinates{Latitude: 78.2, Longitude: 15.6} // Svalbard
	if !sunBelowHorizon(north, time.Date(2026, 12, 21, 12, 0, 0, 0, zone), zone, 0) {
		t.Error("polar night: the sun stays below the horizon")
	}
	if sunBelowHorizon(north, time.Date(2026, 6, 21, 0, 0, 0, 0, zone), zone, 0) {
		t.Error("polar day: the sun stays above the horizon")
	}
}

func TestDerivedStateReadsLikeInline(t *testing.T) {
	c := vars("trv_living_room", "heat", "any_motion", true)
	if !evalBool(t, `any_motion && trv_living_room == "heat"`, c) {
		t.Error("derived value read as a bool")
	}
}

func TestResultKind(t *testing.T) {
	for src, want := range map[string]Kind{
		`pir_kitchen`:                              KindBool,
		`trv_living_room_temp + 1`:                 KindNumber,
		`trv_living_room`:                          KindString,
		`duration("1m")`:                           KindDuration,
		`trv_living_room_temp < 7`:                 KindBool,
		`since(any_motion, true) < duration("1m")`: KindBool,
	} {
		if got := mustCompile(t, src).Kind; got != want {
			t.Errorf("Kind(%s) = %v, want %v", src, got, want)
		}
	}
}

func TestRefs(t *testing.T) {
	e := mustCompile(t, `any(trv_living_room == "heat", trv_bedroom_temp < 7) && not any_motion`)
	if got := strings.Join(e.Refs, ","); got != "any_motion,trv_bedroom_temp,trv_living_room" {
		t.Errorf("Refs = %s", got)
	}
	if len(e.Since) != 0 {
		t.Errorf("Since = %v", e.Since)
	}
}

func TestCompileRefusals(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want string
	}{
		{`trv_living_room_temp < "7"`, "mismatched types"},
		{`"7" < trv_living_room_temp`, "mismatched types"},
		{`pir_kitchen < pir_living_room`, "on bool"},
		{`trv_living_room == "hot"`, `undeclared value "hot" for "trv_living_room" (declared values: heat, idle)`},
		{`"hot" != trv_living_room`, `undeclared value "hot"`},
		{`trv_living_room in ["heat", "hot"]`, `undeclared value "hot"`},
		{`since(trv_living_room, "hot") < duration("1s")`, `undeclared value "hot"`},
		{`trv_living_room_temp == "7"`, "mismatched types"},
		{`trv_living_room_temp > 5 && trv_living_room`, "mismatched types"},
		{`nope == 1`, "unknown name nope"},
		{`$env`, "unknown name $env"},
		{`$ctx`, "unknown name $ctx"},
		{`len(free_text)`, "unknown name len"},
		{`since(any_motion, true)`, "can only be compared"},
		{`since(any_motion, true) < 5`, "can only be compared"},
		{`since(any_motion, true) < since(pir_kitchen, true)`, "can only be compared"},
		{`since(any_motion, true) == duration("1m")`, "can only be compared"},
		{`since(any_motion, true) + duration("1m") > duration("2m")`, "can only be compared"},
		{`(pir_kitchen ? since(any_motion, true) : since(any_motion, false)) > duration("1m")`, "can only be compared"},
		{`since(any_motion, true) > duration("1m") ? 1 : 2 > since(any_motion, false)`, "can only be compared"},
		{`since(1, true) < duration("1m")`, "bare name"},
		{`since(any_motion || pir_kitchen, true) < duration("1m")`, "bare name"},
		{`since(nope, true) < duration("1m")`, "unknown name nope"},
		{`since(any_motion, 1) < duration("1m")`, "bool or a string literal"},
		{`since(trv_living_room_temp, 1) < duration("1m")`, "bool or a string literal"},
		{`since(any_motion, "x") < duration("1m")`, "must be a bool"},
		{`since(any_motion) < duration("1m")`, "2 arguments"},
		{`since(free_text, "x") < duration("1m")`, `undeclared value "x"`},
		{`duration("soon")`, `invalid duration "soon"`},
		{`duration(free_text)`, "string literal"},
		{`duration()`, "1 argument"},
		{`time_between("25:00", "06:00")`, `invalid time of day "25:00"`},
		{`time_between("23:00", "6am")`, `invalid time of day "6am"`},
		{`time_between("23:00", "23:00")`, "equal"},
		{`time_between("23:00")`, "2 arguments"},
		{`time_between(free_text, "06:00")`, "string literal"},
		{`sun_below_horizon("dusk")`, `invalid duration "dusk"`},
		{`sun_below_horizon("1m", "2m")`, "optional offset"},
		{`any()`, "at least one"},
		{`any(trv_living_room_temp)`, "takes booleans"},
		{`all(1, true)`, "takes booleans"},
		{`pir_kitchen +`, ""},
	} {
		_, err := CompileExpr(tc.src, testSchema)
		if err == nil {
			t.Errorf("%s: want an error containing %q, got none", tc.src, tc.want)
			continue
		}
		var ce CompileErrors
		if !errors.As(err, &ce) || len(ce) == 0 {
			t.Errorf("%s: error %v is not CompileErrors", tc.src, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not contain %q", tc.src, err, tc.want)
		}
	}
}

func TestErrorsAreReportedTogetherWithPositions(t *testing.T) {
	_, err := CompileExpr(`trv_living_room == "hot" && time_between("25:00", "06:00")`, testSchema)
	var ce CompileErrors
	if !errors.As(err, &ce) || len(ce) != 2 {
		t.Fatalf("want 2 errors, got %v", err)
	}
	if ce[0].Line != 1 || ce[0].Column != 20 {
		t.Errorf("first error at %d:%d, want 1:20: %v", ce[0].Line, ce[0].Column, ce[0])
	}
	if ce[1].Line != 1 {
		t.Errorf("second error line %d", ce[1].Line)
	}
	_, err = CompileExpr("pir_kitchen &&\n  nope", testSchema)
	if !errors.As(err, &ce) || ce[0].Line != 2 || ce[0].Column != 3 {
		t.Errorf("multi-line position: %v", err)
	}
}

func TestOnlyTheFunctionTableIsAvailable(t *testing.T) {
	for _, src := range []string{`len("a") > 0`, `now() > 0`, `upper("a") == "A"`, `filter([1], # > 0)`, `trv_living_room.foo`} {
		if _, err := CompileExpr(src, testSchema); err == nil {
			t.Errorf("%s must be refused", src)
		}
	}
}

func TestRuntimeErrorIsReturned(t *testing.T) {
	e := mustCompile(t, `trv_living_room_temp + 1 > 5`)
	if _, err := e.Eval(vars()); err == nil {
		t.Error("arithmetic on nil is a runtime error the caller logs")
	}
}

func TestEvalDoesNotMutateVars(t *testing.T) {
	c := vars("pir_kitchen", true)
	mustCompile(t, `pir_kitchen && time_between("00:00", "23:59")`).Eval(c)
	if len(c.Vars) != 1 {
		t.Errorf("Vars = %v", c.Vars)
	}
}

func TestIsFunctionName(t *testing.T) {
	for _, n := range []string{"any", "all", "duration", "since", "time_between", "sun_below_horizon"} {
		if !IsFunctionName(n) {
			t.Errorf("%s is a function", n)
		}
	}
	if IsFunctionName("boiler") {
		t.Error("boiler is not a function")
	}
}

func TestPositionCountsRunes(t *testing.T) {
	_, err := CompileExpr(`free_text == "é" && nope`, testSchema)
	var ce CompileErrors
	if !errors.As(err, &ce) || len(ce) != 1 || ce[0].Column != 21 {
		t.Errorf("want one error at column 21, got %v", err)
	}
}

func TestTimeBetweenRequiresTwoDigitHours(t *testing.T) {
	if _, err := CompileExpr(`time_between("9:05", "12:00")`, testSchema); err == nil {
		t.Error("9:05 is not HH:MM")
	}
}

func TestReviewPatches(t *testing.T) {
	if evalBool(t, `(pir_kitchen ? pir_living_room : pir_kitchen) || not (pir_kitchen ? pir_living_room : pir_kitchen)`, vars()) != true {
		t.Error("nil bool in a ternary branch must read as false")
	}
	if _, err := mustCompile(t, `pir_kitchen`).Eval(nil); err == nil {
		t.Error("Eval(nil) must return an error")
	}
	if _, err := CompileExpr(`sun_below_horizon("30h")`, testSchema); err == nil {
		t.Error("offsets of 24h or more are refused")
	}
	c := vars("pir_kitchen", true)
	c.Coordinates = &Coordinates{Latitude: 66.5, Longitude: 25}
	if _, err := mustCompile(t, `sun_below_horizon()`).Eval(c); err != nil {
		t.Error(err)
	}
}

func TestReferences(t *testing.T) {
	got := References(`any(a, b) and since(c, true) < duration("3m") or not a`)
	want := []string{"a", "b", "c"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("References = %v, want %v", got, want)
	}
	if got := References(`a ==`); got != nil {
		t.Errorf("References of a syntax error = %v, want none", got)
	}
}

// deadlineOf evaluates src and returns the result with the reported deadline.
func deadlineOf(t *testing.T, src string, c *EvalContext) (bool, time.Time) {
	t.Helper()
	b := evalBool(t, src, c)
	return b, c.next
}

func sinceCtx(now time.Time, stopped map[SinceKey]time.Time, kv ...any) *EvalContext {
	c := vars(kv...)
	c.Now = now
	c.Stopped = stopped
	return c
}

func TestElapsedDeadlines(t *testing.T) {
	now := time.Date(2026, 11, 2, 22, 1, 0, 0, time.UTC)
	key := SinceKey{Name: "pir_kitchen", Value: true}
	cases := []struct {
		src  string
		want bool
		at   time.Time
	}{
		{`since(pir_kitchen, true) < duration("3m")`, true, now.Add(3 * time.Minute)},
		{`since(pir_kitchen, true) <= duration("3m")`, true, now.Add(3*time.Minute + time.Nanosecond)},
		{`since(pir_kitchen, true) > duration("3m")`, false, now.Add(3*time.Minute + time.Nanosecond)},
		{`since(pir_kitchen, true) >= duration("3m")`, false, now.Add(3 * time.Minute)},
		{`duration("3m") > since(pir_kitchen, true)`, true, now.Add(3 * time.Minute)},
	}
	for _, tc := range cases {
		c := sinceCtx(now, map[SinceKey]time.Time{key: now}, "pir_kitchen", false)
		got, at := deadlineOf(t, tc.src, c)
		if got != tc.want || !at.Equal(tc.at) {
			t.Errorf("%s = %v, deadline %v; want %v, %v", tc.src, got, at, tc.want, tc.at)
		}
	}
}

func TestElapsedNoDeadline(t *testing.T) {
	now := time.Date(2026, 11, 2, 22, 1, 0, 0, time.UTC)
	key := SinceKey{Name: "pir_kitchen", Value: true}
	src := `since(pir_kitchen, true) < duration("3m")`
	// The item equals the value: Elapsed is 0.
	_, at := deadlineOf(t, src, sinceCtx(now, nil, "pir_kitchen", true))
	if !at.IsZero() {
		t.Errorf("equal item: deadline %v", at)
	}
	// Never seen: infinite.
	_, at = deadlineOf(t, src, sinceCtx(now, nil, "pir_kitchen", nil))
	if !at.IsZero() {
		t.Errorf("never seen: deadline %v", at)
	}
	// Already crossed.
	_, at = deadlineOf(t, src, sinceCtx(now, map[SinceKey]time.Time{key: now.Add(-10 * time.Minute)}, "pir_kitchen", false))
	if !at.IsZero() {
		t.Errorf("crossed: deadline %v", at)
	}
	// `<=` exactly at the threshold still reports the +1ns flip.
	_, at = deadlineOf(t, `since(pir_kitchen, true) <= duration("3m")`,
		sinceCtx(now, map[SinceKey]time.Time{key: now.Add(-3 * time.Minute)}, "pir_kitchen", false))
	if !at.Equal(now.Add(time.Nanosecond)) {
		t.Errorf("<= at the threshold: deadline %v", at)
	}
}

func TestMinimumOfSeveralReports(t *testing.T) {
	now := time.Date(2026, 11, 2, 22, 1, 0, 0, time.UTC)
	key := SinceKey{Name: "pir_kitchen", Value: true}
	c := sinceCtx(now, map[SinceKey]time.Time{key: now}, "pir_kitchen", false)
	c.Zone = time.UTC
	got, at := deadlineOf(t, `time_between("23:00", "06:00") or since(pir_kitchen, true) < duration("3m")`, c)
	if !got || !at.Equal(now.Add(3*time.Minute)) {
		t.Errorf("got %v, %v", got, at)
	}
	c = sinceCtx(now, map[SinceKey]time.Time{key: now}, "pir_kitchen", false)
	_, at = deadlineOf(t, `since(pir_kitchen, true) < duration("3h") and time_between("22:30", "06:00")`, c)
	if !at.Equal(now.Add(29 * time.Minute)) {
		t.Errorf("minimum = %v", at)
	}
}

func TestTimeBetweenDeadlines(t *testing.T) {
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	src := `time_between("23:00", "06:00")`
	c := vars()
	c.Now = day.Add(19 * time.Hour)
	got, at := deadlineOf(t, src, c)
	if got || !at.Equal(day.Add(23*time.Hour)) {
		t.Errorf("19:00: %v %v", got, at)
	}
	c = vars()
	c.Now = day.Add(23 * time.Hour)
	got, at = deadlineOf(t, src, c)
	if !got || !at.Equal(day.Add(30*time.Hour)) {
		t.Errorf("23:00: %v %v", got, at)
	}
	c = vars()
	c.Now = day.Add(7 * time.Hour)
	_, at = deadlineOf(t, src, c)
	if !at.Equal(day.Add(23 * time.Hour)) {
		t.Errorf("07:00: %v", at)
	}
}

func TestTimeBetweenDeadlineOnDSTDay(t *testing.T) {
	z := paris(t)
	// 2026-03-29 is the spring forward day: the day has 23 hours.
	c := vars()
	c.Zone = z
	c.Now = time.Date(2026, 3, 29, 12, 0, 0, 0, z)
	_, at := deadlineOf(t, `time_between("23:00", "06:00")`, c)
	if want := time.Date(2026, 3, 29, 23, 0, 0, 0, z); !at.Equal(want) {
		t.Errorf("deadline %v, want %v", at, want)
	}
	c = vars()
	c.Zone = z
	c.Now = time.Date(2026, 3, 28, 23, 30, 0, 0, z)
	_, at = deadlineOf(t, `time_between("23:00", "06:00")`, c)
	if want := time.Date(2026, 3, 29, 6, 0, 0, 0, z); !at.Equal(want) {
		t.Errorf("deadline %v, want %v", at, want)
	}
}

func TestSunDeadlines(t *testing.T) {
	coords := Coordinates{Latitude: 48.58, Longitude: 7.75}
	c := vars()
	c.Coordinates = &coords
	c.Now = time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC)
	got, at := deadlineOf(t, `sun_below_horizon()`, c)
	if got || !at.After(c.Now) || at.After(c.Now.Add(12*time.Hour)) {
		t.Errorf("noon: %v %v", got, at)
	}
	// With an offset the sunset deadline moves with it.
	c2 := vars()
	c2.Coordinates = &coords
	c2.Now = c.Now
	_, at2 := deadlineOf(t, `sun_below_horizon("-30m")`, c2)
	if want := at.Add(-30 * time.Minute); !at2.Equal(want) {
		t.Errorf("offset deadline %v, want %v", at2, want)
	}
	// The flip really happens at the deadline.
	c3 := vars()
	c3.Coordinates = &coords
	c3.Now = at
	if !evalBool(t, `sun_below_horizon()`, c3) {
		t.Errorf("not below the horizon at the reported sunset")
	}
	// Polar night: no event within a year.
	polar := Coordinates{Latitude: 89.9, Longitude: 0}
	if _, ok := nextSunEvent(polar, time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC), time.UTC, 0); ok {
		t.Errorf("polar night reported an event")
	}
}

func TestFindClockTransition(t *testing.T) {
	z := paris(t)
	cases := []struct {
		bound string
		want  bool
		rep   bool
	}{
		{"02:00", true, false}, {"02:30", true, false}, {"02:59", true, false},
		{"03:00", false, false}, {"01:59", false, false}, {"23:00", false, false},
	}
	for _, tc := range cases {
		tr, ok := FindClockTransition(z, tc.bound)
		if ok != tc.want {
			t.Errorf("%s: found %v (%v)", tc.bound, ok, tr)
		}
	}
	tr, _ := FindClockTransition(z, "02:30")
	if tr.Repeated || tr.From != "02:00" || tr.To != "03:00" || tr.At.Year() != 2025 {
		t.Errorf("transition %+v", tr)
	}
	if _, ok := FindClockTransition(time.UTC, "02:30"); ok {
		t.Error("UTC has no transition")
	}
	if _, ok := FindClockTransition(nil, "02:30"); ok {
		t.Error("nil zone is skipped")
	}
	// A zone that repeats an hour in autumn: Lord Howe shifts by 30 minutes.
	lh, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := FindClockTransition(lh, "01:45")
	if !ok || !tr.Repeated || tr.From != "01:30" || tr.To != "02:00" {
		t.Errorf("Lord Howe 01:45: %+v %v", tr, ok)
	}
}
