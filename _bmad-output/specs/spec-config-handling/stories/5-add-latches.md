---
title: 'Add latches'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: '5674d05c34497de8582370cf2b579cd449afcdf5'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/4-implement-core-step-and-scenario-runner.md'
  - '{project-root}/doc/configuration.md'
  - '{project-root}/doc/expressions.md'
warnings: [oversized]
deferred: []
---

<intent-contract>

## Intent

**Problem:** `engine.Step` ignores latches: they never leave their initial value, so no button press has an effect, `state_age` is never evaluated and `reset_after` never applies. The scenario "switch B toggles lamps 3 and 4" of the reference fixture stays skipped, and the three-level kitchen button scenario (CAP-4) has no fixture.

**Approach:** Implement in `engine.Step` the latch expiry (AD-3 step 1) and the latch events of a message (AD-3 step 2, AD-17 retained rule), then add `code/internal/scenario/testdata/latches.yaml` and enable the reference scenario that needed latch events. Reporting the `reset_after` expiry as a deadline belongs to story 6.

## Boundaries & Constraints

**Always:**
- `engine` stays pure (AD-1); `Step` still mutates nothing reachable from its arguments (AD-2).
- Step order (AD-3): 1. expiry of every latch, in declaration order; 2. the message: inputs first, then latch events; 3. derived states; and so on as today.
- Expiry: a latch whose value differs from `initial`, with `ResetAfter > 0`, a non-zero `ChangedAt` and `now >= ChangedAt + ResetAfter`, returns to `initial` with `ChangedAt = ChangedAt + ResetAfter` (the logical expiry instant, not `now`). A latch already at `initial` is left unchanged. It applies on every trigger except `Inspect`'s returned state, which stays equal to its input as today (the trace of an `Inspect` still sees the expired value).
- Events: only a `Message` with `Retained == false` fires events. An event matches when the message topic equals the event topic, the payload is a JSON object, and its top-level `field` is a JSON string equal to `Equals`. Anything else (invalid JSON, missing field, non-string, other value) is ignored silently, with no warning.
- Transitions: for each latch in declaration order, at most one transition per message: the first, in list order, whose event matches the message, whose `From` contains the current value, and whose `When` is nil or true. A `When` runtime error gives a `Warning` naming the latch and counts as false. A transition to the current value still counts: `ChangedAt` becomes `now`, which restarts `state_age` and `reset_after`.
- `when` scope (AD-3): `state_age` is `now - ChangedAt` of that latch, as a `time.Duration`, and the maximum duration when the latch never transitioned (zero `ChangedAt`); inputs are read after this message was applied; latch values are read as they were before this message (after expiry), so one message never chains two latches.
- A latch's value in expressions and `since()` tracking follow the final values of the Step; `since` tracking for latches keeps working (a transition or an expiry updates `ChangedAt`, which sets the `since` entry).
- A retained message updates inputs like any other and never fires an event.
- User documentation is updated in the same commit (AD-16); everything is in English.

**Never:**
- No deadline reporting of any kind: `Result.Deadline` stays zero (expiry as a deadline, time functions, `min_on`/`min_off` holds are story 6). No change to `rules`, `store`, `service` or MQTT code. No new `Trigger`, no new public API beyond what tests need. The three `reference.yaml` scenarios that need deadlines stay skipped with `story 6, deadlines`.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Press | `off`, matching message | latch `on`, `ChangedAt = now`, dependent outputs publish | none |
| Toggle | `on`, matching message | latch `off` (second transition) | none |
| First match wins | two transitions fit | the first applies, not both | none |
| Timed upgrade | `low` for 0.5 s, `when: state_age < duration("1s")` | `high` | none |
| Timed no upgrade | `low` for 2 s, same | falls to the next transition (`off`) | none |
| No transition fits | value not in any `from` | latch unchanged, no `ChangedAt` move | none |
| Same-value transition | `to` equals current | `ChangedAt = now`, `state_age` restarts, `reset_after` restarts | none |
| Non-matching message | other action, topic, invalid JSON, non-string field | ignored | none, silent |
| Retained press | matching message with `Retained` | inputs updated, latch unchanged | none |
| Expiry at Step start | `high` since 3h, `reset_after: 3h` | `initial`, `ChangedAt` = since + 3h, before the message is applied | none |
| Press after expiry | expired, matching message in the same Step | transition runs from `initial` | none |
| Already initial | at `initial`, old `ChangedAt` | unchanged | none |
| Never transitioned | `state_age` read | maximum duration | none |
| `when` error | runtime error | transition skipped | `Warning` naming the latch |
| Two latches, one topic | both match | each takes its first transition, reading the other's value before the message | none |
| Restored expiry | `Restore` of an old value, first `Step` | expired (CAP-11) | none |
| Purity | any trigger | input `State` deep-equal after `Step` | none |

</intent-contract>

## Code Map

- `code/internal/engine/step.go` -- `Step` has `// 1. Latch expiry: a seam for story 5.` and the message step only calls `applyMessage` (inputs). Add expiry before it and `applyLatchEvents` after it; `latchValue` reads a latch; `prevLatches` is captured before step 1 so `track` sees expiry and transitions.
- `code/internal/engine/state.go` -- `State.latches map[string]Entry{Value, ChangedAt}`; `Restore` starts missing latches at `Initial` with zero `ChangedAt`; `Export` omits latches never transitioned.
- `code/internal/engine/compiled.go` -- `LatchDef{Values, Initial, ResetAfter, Events []EventDef{Name, Topic, Field, Equals}, Transitions []TransitionDef{On, From, When *Expr, To}}`, `StateAge`.
- `code/internal/engine/env.go`, `compile.go` -- `EvalContext{Vars, Now, Zone, Coordinates, Stopped}`; `Expr.EvalBool(ctx)`; `state_age` is read from `Vars[StateAge]` as `time.Duration` (check how `KindDuration` values are typed in `funcs.go`).
- `code/internal/rules/build.go` (`buildLatches`) -- already validates and builds latches; read-only here.
- `code/internal/engine/step_test.go`, `state_test.go` -- helpers `loadCfg`, `fresh`, `t0`, `zone`; add latch tests here.
- `code/internal/scenario/scenario.go` -- runner; `given` already sets latch entries; a `then` step with neither `set` nor `events` runs no Step, so use an unrelated event to observe an expiry. `scenario_test.go` replays every `testdata/*.yaml`.
- `code/internal/scenario/testdata/reference.yaml` -- remove `skip: "story 5, latch events"` from "switch B toggles lamps 3 and 4".
- `doc/configuration.md` (Latches section, last paragraph about "Latch events ... not applied yet"), `README.md` -- document latch behavior.

## Tasks & Acceptance

**Execution:**
- `code/internal/engine/step.go` -- implement expiry and latch events per Boundaries -- core behavior; keep the Step comments in AD-3 order.
- `code/internal/engine/step_test.go` (and `state_test.go` if useful) -- one test per matrix row, including the restored-expiry and purity rows -- verification.
- `code/internal/scenario/testdata/latches.yaml` -- NEW: `settings.timezone: UTC`, an inline `config` with the `kitchen_level` latch of `configuration-model.md` (`reset_after: 3h`, press event on `zigbee2mqtt/kitchen_pushbutton`, field `action`, equals `single`) and outputs `kitchen_lamp_1` (ON when low or high) and `kitchen_lamp_2` (ON when high); scenarios: press from off gives low; a press 0.5 s later gives high; a later press gives off; a press while high gives off; a press after more than 1 s in low gives off; a retained press and a `double` action are ignored; a latch restored as `high` since 3h expires on the first Step; a `low` latch expires 3h later when an unrelated message arrives, and the next press starts again at low -- CAP-4 acceptance. Fractional-second instants are written as RFC 3339 with `Z`.
- `code/internal/scenario/testdata/reference.yaml` -- enable the switch B scenario -- dispatch note.
- `doc/configuration.md`, `README.md` -- describe expiry at the start of a Step, the one-transition-per-message rule, retained messages, state_age and the limits still pending (deadlines of story 6) -- AD-16.

**Acceptance Criteria:**
- Given the latch fixture, when `go test ./internal/scenario` runs, then every scenario of `latches.yaml` passes, including the three-level kitchen button.
- Given the reference fixture, when it runs, then "switch B toggles lamps 3 and 4" passes and exactly three scenarios stay skipped, each with `story 6, deadlines`.
- Given `gofmt -l`, `go vet`, staticcheck v0.8.2 and `go test -count=1 ./...` on the go container, then all pass.

## Spec Change Log

## Review Triage Log

## Design Notes

A latch at `initial` is never "expired", so a reset does not move `ChangedAt` forever. Expiry is applied once per Step: `ChangedAt + ResetAfter` is at most `now`, and the result is `initial`, which is never expired again.

Sketch of step 2 for latches: snapshot the latch values after expiry into a map `before`; for each latch compute `ctx.Vars` = inputs (after the message) + `before` + `state_age`; evaluate the first fitting transition; write the results to the work state only after all latches were evaluated.

## Verification

Environment: this container has no Go toolchain and no Docker. Go 1.27.2 runs in a sibling container, `ssh root@go`, which mounts the repository at /workspace; an SSH session starts in /root, so always `cd /workspace/code` first. gofmt, go vet and staticcheck are available there. Do not commit and do not edit `_bmad-output/implementation-artifacts/sprint-status.yaml`. Read SPEC.md and ARCHITECTURE-SPINE.md in `_bmad-output/specs/spec-config-handling` first.

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go test -count=1 ./...'` -- expected: no gofmt output, pass.
- `ssh root@go 'cd /workspace/code && go test -count=1 -v ./internal/scenario'` -- expected: latches.yaml scenarios pass; reference.yaml: 3 pass, 3 skipped (story 6, deadlines).
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no findings.

### 2026-10-18 — Review pass
- verdicts: 18 findings from 4 layers — high 0, medium 1, low 5, false 4, maybe-false 0 (duplicates merged; 8 reported unmerged by the blind layer)
- findings:
  - `[medium]` `[patch]` (verification-gap) no test where one message updates an input and fires an event whose `when` reads that input — test `TestLatchWhenReadsInputsUpdatedByTheSameMessage` added.
  - `[low]` `[patch]` (blind) sloppy `TestLatchNeverTransitionedAgeIsMaximum` assignments — fixed; doc wording on expiry (transitioned at least once, `state_age` after expiry, rule wording) — fixed.
  - `[low]` `[reject]` (edge, blind) non-initial latch with zero `ChangedAt` never expires; negative `state_age` on a clock regression — unreachable through Step or the runner, documented exception; no named harm.
  - `[low]` `[reject]` (edge, blind) stale `since()` inside a latch `when`; per-candidate vars map rebuild; missing tests for exotic restores — cosmetic, fix is more than a direct correction.
  - `[low]` `[reject]` (edge, blind) README has no latch text — README holds no rule semantics; doc/configuration.md carries them (dispatch note: doc/ or README.md).
  - `[false]` `[reject]` (edge) non-string latch value, derived state read in a latch `when`, numeric `equals` — latch values are strings, derived reads are refused at load, spec fixes `equals` to a JSON string.
  - `[low]` `[reject]` (blind) expiry without a deadline leaves outputs stale — the deadline is story 6 by the dispatch note and AD-3 step 1; documented.
  - intent-alignment layer: no divergence; reading A with D and E implemented.

## Auto Run Result

Status: done

**Summary:** `engine.Step` now expires latches at the start of a Step (changed_at = expiry instant) and applies latch events of non-retained messages (first matching transition, one per latch per message, `state_age`, `when` reading inputs after the message and latches before it). Added `latches.yaml` and enabled the switch B reference scenario.

**Files:** `code/internal/engine/step.go`, `step_test.go`; `code/internal/scenario/testdata/latches.yaml` (new), `reference.yaml`; `doc/configuration.md`.

**Review:** 1 medium and some low patches applied; nothing deferred; the rest rejected above. Follow-up review recommended: false.

**Verification:** on the go container gofmt -l empty, go vet pass, go test -count=1 ./... pass, staticcheck v0.8.2 clean. latches.yaml: 8 scenarios pass. reference.yaml: 3 pass (frost protection, no night light during the day, switch B), 3 skipped (story 6, deadlines).

**Residual risks:** a latch expiry is reported as a deadline only in story 6; until then outputs follow it at the next Step.
