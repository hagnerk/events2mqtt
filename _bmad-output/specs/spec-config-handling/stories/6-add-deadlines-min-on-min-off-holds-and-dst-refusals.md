---
title: 'Add deadlines, min_on/min_off holds and DST refusals'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: 'b4b674ef52f2a0b71b723de14e0d5c9455d41eef'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/known-behaviors.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/5-add-latches.md'
  - '{project-root}/doc/configuration.md'
  - '{project-root}/doc/expressions.md'
warnings: [oversized]
deferred: []
---

<intent-contract>

## Intent

**Problem:** `Step` never reports a deadline (`Result.Deadline` is always zero), `min_on`/`min_off` are ignored, and a `time_between` bound inside a DST transition hour is accepted. The three deadline scenarios of `reference.yaml` stay skipped, and the service could never wake up on its own.

**Approach:** Time functions, the `Elapsed` comparison overloads, latch `reset_after` expiry and hold expiry report their next change instant to a fresh per-Step context (AD-4); `Step` returns the minimum. Apply the holds of AD-8 with `held until` in the trace. `rules.Load` refuses DST-hour bounds with the zone it already receives. Enable the three skipped reference scenarios.

## Boundaries & Constraints

**Always:**
- `engine` stays pure (AD-1); no package-level mutable state; the deadline minimum lives in the `EvalContext` that `Step` creates per call (reached through the `$ctx` env key) and is returned in `Result.Deadline`. A reported instant is strictly after `now`; it may be early, never late. A context whose reports are not used (the one of latch `when` conditions) discards them.
- Crossing instants of `since(...) op duration`: `<` and `>=` flip at `Since + d`, `<=` and `>` at `Since + d + 1ns`; report it only when strictly after `now`. An Elapsed that is 0 (item equals the value) or infinite reports nothing. `time_between(a, b)` reports the next wall-clock occurrence of a or b strictly after `now` in the zone (range is [start, end)). `sun_below_horizon(offset)` reports the next offset sunrise/sunset strictly after `now`, searching further ahead when none is near (polar: no report if none within a year). A latch with value != initial, `ResetAfter > 0` and non-zero `ChangedAt` reports `ChangedAt + ResetAfter`, from its final state in the Step.
- Holds (AD-8, AD-3 step 4): after the policies pick `desired`, if the output has a commanded state and `desired` differs, `min_on` (commanded ON) or `min_off` (commanded OFF) holds the change while `now < changedAt + min`: the post-hold desired state is the commanded one, `Result.Desired` carries it, the hold expiry `changedAt + min` is reported, and the trace shows `held until <instant>` in the effective zone (RFC 3339) after `<- decides` (when `default` decides, no policy carries the marker, so add a last line `  default -> <state>  held until <instant>`). An output with no commanded state is never held. An `observed` re-assertion is not a change: no hold. On `Reconnect` every output publishes its post-hold desired state. `changed_at` moves only when the commanded value changes.
- DST refusals (AD-6, SPEC): `rules.Load` refuses a `time_between` bound whose wall-clock minute falls in `[lo, hi)` of a transition of the zone (gap in spring, repeated hour in autumn), as `file:line: item path: message`, naming the bound, the zone and the transition. Transitions are looked up over a fixed window of years (documented in a comment), not the wall clock. A bound at the end of the hour (e.g. 03:00 in Europe/Paris) is accepted. A `nil` zone skips the check.
- The runner's `then` loop and `given {value, since}` seeding must work for the three scenarios; fix runner or engine defects found. Update `doc/configuration.md`, `doc/expressions.md`, `doc/example.yml` header if stale, and `README.md` only where user-visible (AD-16); remove the "not applied yet" sentences. All text in English.

**Never:**
- No change to `store`, `service`, MQTT code or the CLI. No safety tick. No test-only clock option in the binary. No `time.Now` in `engine` or `rules`. Do not edit `sprint-status.yaml`. Do not add skipped scenarios; no reference scenario may remain skipped.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Elapsed `<` | `since(x,true) < 3m`, x false since 22:01, now 22:01 | true, `Deadline` 22:04:00 | none |
| Elapsed `<=` | same with `<=` | `Deadline` 22:04:00 + 1ns | none |
| Elapsed `>` / `>=` | `since(x,true) > 3m` / `>= 3m` | `>` reports +1ns, `>=` exact | none |
| Elapsed 0 or infinite | x equals value, or never seen | no deadline | none |
| Already crossed | Duration beyond the threshold | no deadline | none |
| time_between | 19:00, `("23:00","06:00")` | `Deadline` 23:00 same day; at 23:00 true, next 06:00 | none |
| time_between on a DST day | bounds outside the transition hour | next wall-clock occurrence in the zone | none |
| sun_below_horizon | day time | next offset sunset | none |
| Latch reset | `on` since 21:00, `reset_after: 3h` | `Deadline` 00:00; Deadline Step returns it to initial with changed_at 00:00 | none |
| Minimum of several | several reports | smallest wins | none |
| Short-circuit | skipped operand | may not report | none |
| Hold ON | commanded ON at 15:00, desired OFF at 15:02, `min_on: 5m` | Desired stays ON, no publication, `Deadline` 15:05, trace `held until` | none |
| Hold released | Deadline Step at 15:05 | OFF published, changed_at 15:05 | none |
| Hold OFF | symmetric with `min_off` | same | none |
| No commanded state | first Step | never held | none |
| Hold exact end | now == changed_at + min | not held | none |
| Observed re-assertion | during a hold | re-sent, not held | none |
| Reconnect during hold | held output | publishes the commanded state | none |
| DST bound refused | `time_between("02:30","06:00")`, Europe/Paris | load error with file:line | refused at load |
| DST bound ok | `"03:00"` or `"23:00"`, Europe/Paris | accepted | none |
| UTC zone | any bound | accepted | none |
| Purity / Inspect | Inspect trigger | state unchanged, deadline still reported | none |

</intent-contract>

## Code Map

- `code/internal/engine/env.go` -- `EvalContext` (add the unexported deadline minimum and a `report(t)` that keeps `t` only when after `Now`; expose the minimum for `Step`), `Elapsed` (carry the context so the overloads can report), `runCtx`/`ctxName`.
- `code/internal/engine/funcs.go` -- `fnSince` builds `Elapsed` (attach ctx); `compareElapsed`/`orderedFunctions` evaluate the overloads (report the crossing); `fnTimeBetween` and `fnSunBelowHorizon`/`sunBelowHorizon` (add next-boundary helpers); `parseClock`.
- `code/internal/engine/compile.go` -- `analyzer.call` case `time_between` (record bounds on `Expr`, e.g. `ClockBounds []string`, for rules); `Expr.Eval` creates `runCtx`.
- `code/internal/engine/step.go` -- one `EvalContext` for derived states and policies; add latch-reset and hold reports; latch `when` context keeps a discarded sink; `Result.Deadline` set from the minimum; hold logic in the outputs loop; `expireLatches`.
- `code/internal/engine/trace.go` -- `Trace` gets a hold field (`HeldUntil time.Time`, zero when none); `FormatTrace` prints `held until`.
- `code/internal/engine/compiled.go` -- `OutputDef.MinOn/MinOff`, `Zone()`.
- `code/internal/rules/build.go` -- `compile` already rejects `UsesSun` without coordinates: add the DST check there using `b.zone` and the new `Expr` bounds; engine exports a pure helper for the transition-hour test.
- `code/internal/scenario/scenario.go` -- the `then` deadline loop and `snapshot` seeding; fix defects.
- `code/internal/scenario/testdata/reference.yaml` -- remove the three `skip: "story 6, deadlines"`.
- `code/internal/engine/step_test.go`, `expr_test.go`, `code/internal/rules/rules_test.go` -- tests per matrix row.
- `doc/configuration.md` ("How the rules are evaluated", Outputs), `doc/expressions.md`, `doc/example.yml`, `README.md` -- AD-16 updates.

## Tasks & Acceptance

**Execution:**
- `code/internal/engine/env.go`, `funcs.go`, `compile.go` -- deadline context and reports for since overloads, time_between, sun_below_horizon; record time_between bounds on `Expr`; export the DST transition test -- AD-4, AD-5
- `code/internal/engine/step.go`, `trace.go` -- latch reset deadline, holds, `Result.Deadline`, `held until` in the trace -- AD-3, AD-8, AD-12
- `code/internal/rules/build.go` -- DST refusal with file:line -- AD-6
- `code/internal/scenario/scenario.go`, `testdata/reference.yaml` -- fix runner defects, enable the three scenarios -- AD-14
- tests in engine and rules for every matrix row -- verification
- `doc/*.md`, `README.md` -- document deadlines, holds, DST refusal; drop "not applied yet" -- AD-16

**Acceptance Criteria:**
- Given the reference fixture, when `go test ./internal/scenario` runs, then every scenario passes and none is skipped; latches.yaml still passes.
- Given a Europe/Paris configuration with `time_between("02:30", "06:00")`, when it loads, then it is refused as `file:line: ...: message`.
- Given `gofmt -l`, `go vet`, staticcheck v0.8.2 and `go test -count=1 ./...` on the go container, then all pass.

## Spec Change Log

## Review Triage Log

## Design Notes

`Elapsed` is created by `fnSince`, which holds the context, so the comparison overloads (registered without the `$ctx` argument) reach the sink through the value they compare. Sketch: `func (c *EvalContext) report(t time.Time) { if t.After(c.Now) && (c.next.IsZero() || t.Before(c.next)) { c.next = t } }`.

## Verification

Environment: this container has no Go toolchain and no Docker. Go 1.27.2 runs in a sibling container, `ssh root@go`, which mounts the repository at /workspace; an SSH session starts in /root, so always `cd /workspace/code` first. gofmt, go vet and staticcheck are available there. Do not commit and do not edit `_bmad-output/implementation-artifacts/sprint-status.yaml`. Read SPEC.md and ARCHITECTURE-SPINE.md in `_bmad-output/specs/spec-config-handling` first. Dispatch notes: update doc/ or README.md for user-visible behavior in the same change (AD-16); enable every remaining scenario of reference.yaml.

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go test -count=1 ./...'` -- expected: no gofmt output, pass.
- `ssh root@go 'cd /workspace/code && go test -count=1 -v ./internal/scenario'` -- expected: all scenarios pass, none skipped.
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no findings.

### 2026-10-18 — Review pass
- verdicts: 29 findings from 4 layers — high 0, medium 1, low 4, false 0, maybe-false 0 (rest merged duplicates or rejected)
- findings:
  - `[medium]` `[patch]` (verification-gap) autumn (repeated hour) DST branch never asserted — Lord Howe test and rules test "occurs twice" added.
  - `[low]` `[patch]` (blind) vacuous `or` case in TestMinimumOfSeveralReports — fixed; trailing space in doc — fixed; latch `when` time functions do not report — documented.
  - `[low]` `[patch]` (edge) nextWallClock could return zero time — loop extended to 7 days.
  - `[low]` `[reject]` (blind, edge) nil zone panics, offsets over 24h, sun search cost in polar regions, fixed 2025-2050 DST window, hold with future changed_at, opposite() for non-binary state, shadowed `min`, missing README text, no scheduler consumer — unreachable through supported paths (zone required, offset refused at load, states are ON/OFF) or deferred by design (service is story 8); no named harm in everyday use.
  - intent-alignment layer: reading A (engine-level) with the fixture run as acceptance; no divergence.

## Auto Run Result

Status: done

**Summary:** Deadline reporting through the per-Step `EvalContext` (since overloads, time_between, sun_below_horizon, latch reset_after, hold expiry), min_on/min_off holds with `held until` in the trace, DST-hour refusals at `rules.Load`, and all reference scenarios enabled.

**Files:** engine `env.go`, `funcs.go`, `compile.go`, `step.go`, `trace.go`, `dst.go` (new) and tests; `rules/build.go` and tests; `testdata/reference.yaml`; `doc/configuration.md`, `doc/expressions.md`, `doc/example.yml`.

**Review:** 1 medium and 3 low patched; nothing deferred; the rest rejected above. Follow-up review recommended: false.

**Verification:** gofmt, go vet, go test -count=1 ./..., staticcheck v0.8.2 on the go container. reference.yaml 6/6 pass, none skipped; latches.yaml 8/8 pass.

**Residual risks:** DST window fixed to 2025-2050; latch `when` time functions never wake the engine; no scheduler consumes the deadline until story 8.
