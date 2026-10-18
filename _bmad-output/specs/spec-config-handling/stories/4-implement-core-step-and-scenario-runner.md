---
title: 'Implement the core Step and the scenario runner'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: '7ca51b5ab03d21e45cfa64ce2526453240729543'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/2-build-expression-environment-in-engine.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/3-load-and-validate-rules-and-add-the-check-command.md'
  - '{project-root}/doc/expressions.md'
warnings: [oversized]
deferred:
  - summary: >-
      since() history of a derived state is not recovered when it changes while the service is down.
    evidence: |-
      State.derived is not persisted, so the first Step after Restore sees no previous value; documented in doc/configuration.md.
    location: >-
      code/internal/engine/step.go
    severity: low
---

<intent-contract>

## Intent

**Problem:** `engine.Compiled` exists but nothing evaluates it: no `Step`, no state, no way to restore or export it, no fixture runner. Behavior cannot be tested and no later story (latches, deadlines, service) has a core to extend.

**Approach:** Add the pure `engine.Step(compiled, state, now, trigger)` for inputs, derived states, output policies, publications, `observed` re-assertion and the trace (CAP-2, CAP-3, CAP-5, CAP-6; AD-1 to AD-3, AD-8, AD-12), plus `engine.Restore` and `engine.Export` over `engine.Snapshot` (AD-9) and the `internal/scenario` fixture runner (AD-14). Latch events and expiry (story 5) and deadlines and `min_on`/`min_off` holds (story 6) are seams, not behavior.

## Boundaries & Constraints

**Always:**
- `engine` stays pure (AD-1): no I/O, no goroutine, no `time.Now`, no other `internal/` import. `Step` never mutates anything reachable from its arguments (AD-2); a deep-equal test proves it. `State` is opaque (unexported fields, no JSON tags); callers read it through `Export` and `Result`.
- `Step` order (AD-3): latch expiry (seam, no-op), message (inputs only; latch events are a seam), derived states in `Compiled.Derived()` order with since tracking updated right after each, outputs, publications, deadline (always none).
- A never-seen input is `nil` in `EvalContext.Vars`; latches read their value (initial until changed); a runtime error in a derived state or policy `when` becomes a `Warning`, the derived value is `nil`, the condition does not match. Numeric results are normalized to `float64`.
- Input messages: payload decoded as a JSON object by the engine; `field` is a top-level key; a bad payload, missing field, wrong type, or string not in declared `values` gives a `Warning` naming the input and keeps the last value. A message whose topic matches no input is ignored silently. Retained messages update inputs like any other.
- Outputs (AD-8): the first true policy decides, else `default`. A publication is due when the desired state differs from the commanded one (none counts as different), or the `observed` input received a valid message in this Step whose value differs from a non-nil commanded state (re-send, `ChangedAt` untouched, once per report), or on `Reconnect` (every output). `ChangedAt` moves only when the commanded value changes. Payload is exactly `{"state":"ON"}` or `{"state":"OFF"}`.
- `Inspect` evaluates everything but returns a state equal to its input, no publications and `StateChanged` false. `StateChanged` is true when `Export` of the new state differs from `Export` of the old one (instants compared with `Equal`).
- since tracking (AD-5): tracked pairs are the union of `Expr.Since` of every compiled expression. After an item's value is known: when it equals the pair value the entry is deleted; when it does not and its previous value (input or latch: the entry before this Step; derived: `State`'s non-persisted last derived value) equalled it, the entry is set to the item's new `ChangedAt` (input, latch) or `now` (derived). Otherwise the entry is kept. `EvalContext.Stopped` is the live map, so a later derived state sees the update.
- `Restore` is the only validator and pruner (AD-9): one `Warning` per dropped entry (unknown name, wrong type, undeclared value, `Since` pair not tracked or with a mismatched value type, nil value). A numeric Go type other than `float64` in a `Snapshot` is a caller bug and panics with a clear message. It converts every instant with `In(c.Zone())` (no-op if the zone is nil) and strips nothing else; missing latches start at `initial` with a zero `ChangedAt`; non-persisted fields start at zero.
- `Export` omits nil-valued inputs and outputs without a commanded state and latches that never transitioned (zero `ChangedAt`), strips the monotonic reading with `Round(0)`, and copies every map. `Export(Restore(c, s))` equals `s` for a valid `s`.
- `Compiled` gains the zone and the coordinates (constructor arguments, accessors returning copies) and `SinceKeys()`; `rules.Load` passes the ones it receives.
- Everything is in English; docs updated in the same commit (AD-16).

**Never:**
- No latch events, transitions, `state_age` or `reset_after` (story 5); no deadlines, `min_on`/`min_off` holds, DST refusal (story 6); no store, service, MQTT, `run`/`status`/`explain` wiring (later stories); no `hold` text in the trace.
- `internal/scenario` is never imported by the binary; no test-only option in production code.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| First reconcile | empty state, `Reconnect` | every output publishes its desired state; commanded set, `ChangedAt` = now | none |
| No change | same state, `Deadline` or repeated message | no publication, `StateChanged` false | none |
| Priority | two policies true | first decides, trace marks it, later ones `(ignored)` | none |
| Default | no policy true | `default` decides, no marker | none |
| Silent valve | `any(a=="heat", b=="heat")`, b nil | true when a is `heat` | none |
| Bad message | missing field, wrong type, undeclared value, invalid JSON | value kept | `Warning` naming the input |
| Observed | report `OFF`, commanded `ON`, desired `ON` | one publication of `ON`, `ChangedAt` unchanged; again per report | none |
| Observed matches | report equals commanded | nothing | none |
| Since transition | input `true` -> `false` | pair `(x, true)` set to the change instant; absent if never `true` | none |
| Restore pruning | unknown name, `"hot"` for `[heat,idle]`, string for a number | entries dropped | one `Warning` each |
| Round trip | valid snapshot | `Export(Restore(c, s))` equals `s` | none |
| Purity | any trigger | input `State` deep-equal before and after | none |

</intent-contract>

## Code Map

- `code/internal/engine/compiled.go` -- add `zone`, `coordinates` to `NewCompiled(inputs, derived, latches, outputs, zone, coordinates)`, accessors `Zone()`, `Coordinates()`, `SinceKeys()` (sorted, deduplicated union of `Expr.Since`).
- `code/internal/rules/build.go:73` -- sole caller of `NewCompiled`; pass `zone` and `coordinates`. Update any test caller.
- `code/internal/engine/env.go` -- `EvalContext{Vars, Now, Zone, Coordinates, Stopped}`, `SinceKey`, `Elapsed`; `funcs.go` `fnSince` reads `Stopped` (absent = infinite, equal = 0). `compile.go` `Expr.Eval`/`EvalBool`/`Since`/`Refs`/`Kind`.
- `code/internal/engine/state.go` -- NEW: `State`, `Entry{Value any, ChangedAt time.Time}`, `Snapshot{Inputs, Latches, Outputs map[string]Entry; Since map[SinceKey]time.Time}`, `Warning{Item, Message}` (+ `Error()`), `Restore`, `Export`.
- `code/internal/engine/step.go` -- NEW: sealed `Trigger` with `Message{Topic string; Payload []byte; Retained bool}`, `Deadline{}`, `Reconnect{}`, `Inspect{}`; `Result{Desired map[string]string; Publications []Publication; StateChanged bool; Deadline time.Time (zero = none); Traces []Trace; Derived map[string]any; Warnings []Warning}`; `Publication{Output, Topic, State, Payload string/[]byte, Reason}`; `Step`.
- `code/internal/engine/trace.go` -- NEW: `Trace`, `PolicyTrace`, `FormatTrace`.
- `code/internal/scenario/scenario.go` + `scenario_test.go` -- NEW runner; `code/internal/scenario/testdata/reference.yaml` -- add `skip:` to scenarios not yet runnable.
- `code/internal/clock/clock.go` -- `NewForged(t)`, `Now`, `AdvanceTo`; the runner uses it for the instant of each Step.
- `code/internal/rules/rules_test.go` -- loads `doc/example.yml`; reuse its helpers for engine and scenario tests.
- `doc/configuration.md`, `README.md` -- document evaluation semantics (AD-16).

## Tasks & Acceptance

**Execution:**
- `code/internal/engine/compiled.go`, `code/internal/rules/build.go` (and tests) -- zone, coordinates, `SinceKeys` -- Step and Restore need them.
- `code/internal/engine/state.go`, `step.go`, `trace.go` -- implement as in Boundaries -- core.
- `code/internal/engine/state_test.go`, `step_test.go` -- one test per matrix row, plus the round-trip test, the purity deep-equal test and `FormatTrace` against the `configuration-model.md` format -- verification.
- `code/internal/scenario/scenario.go`, `scenario_test.go` -- fixture runner per Design Notes; `scenario_test.go` replays every `testdata/*.yaml` -- AD-14.
- `code/internal/scenario/testdata/reference.yaml` -- keep `frost protection...` and `no night light during the day` enabled; add `skip: "<reason>"` to the other four (deadlines: story 6; latch: story 5) -- dispatch note.
- `doc/configuration.md`, `README.md` -- document evaluation order, nil semantics, first-match policies, publication and `observed` rules, and how the behavior tests run -- AD-16.

**Acceptance Criteria:**
- Given `doc/example.yml` and the reference fixture, when `go test ./internal/scenario` runs, then the two enabled scenarios pass and the four others are reported as skipped with their reason.
- Given a valid snapshot, when restored then exported, then it equals the original; given an invalid one, then each bad entry yields one warning and the rest loads.
- Given any trigger, when `Step` returns, then its input state is unchanged and `Inspect` yields no publication.
- Given `gofmt -l`, `go vet`, staticcheck v0.8.2 and `go test -count=1 ./...` on the go container, then all pass.

## Spec Change Log

## Review Triage Log

## Design Notes

`State` holds `inputs`, `latches`, `outputs` (commanded state, `ChangedAt`, non-persisted `PublishedAt`), `since`, and non-persisted `derived` (last values). A fresh state is `Restore(c, Snapshot{})`; a message-free first start is a `Reconnect` Step.

Runner (AD-14): decode fixtures strictly with `go.yaml.in/yaml/v3` (`KnownFields`). Fields: `settings{timezone, latitude, longitude}`, `config` (scalar: path relative to the fixture; mapping: inline, written to a temp file and loaded through `rules.Load`), `scenarios[]{name, skip, at, given, events, expect, then[]{at, set, events, expect}}`; an event is `{topic, payload, retained}`. `skip` calls `t.Skip(reason)`. Timestamps without an offset are local in the fixture zone; numbers become `float64`. `given`: a plain value on an input, latch or output sets `Entry{value, at}` (derived: error); `{value, since}` sets `ChangedAt` to `since` on inputs and latches and, for every `SinceKeys()` pair on that item whose value differs, `Since[pair] = since` (the only effect on a derived state). Warnings from `Restore` fail the test. Then `Reconnect` at `at`, the scenario `events` as `Message` Steps, `expect`. A `then` step loops: while the last `Result.Deadline` is set and not after the step's `at`, advance the forged clock to it and run a `Deadline` Step (fail if the next deadline is not strictly later); then advance to `at`, send `set` (one synthetic message per topic, inputs in name order, payload `{field: value}`), then `events`; `expect` compares `Export(state).Outputs[name].Value`. `Step` warnings are logged with `t.Logf`.

Trace format: `name = DESIRED (current: COMMANDED|none)`, then per policy `  [i] <name padded>  <expr source padded>   -> TRUE |FALSE` (value padded to 5) followed by `  <- decides` or `  (ignored)` for policies after the decider, trailing spaces trimmed. `current` is the commanded state at the start of the Step.

## Verification

Environment: this container has no Go toolchain and no Docker. Go 1.27.2 runs in a sibling container, `ssh root@go`, which mounts the repository at /workspace; an SSH session starts in /root, so always `cd /workspace/code` first. gofmt and go vet are available there. Do not commit (the orchestrator commits after review) and do not edit `_bmad-output/implementation-artifacts/sprint-status.yaml`. Read SPEC.md and ARCHITECTURE-SPINE.md in `_bmad-output/specs/spec-config-handling` first.

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go test -count=1 ./...'` -- expected: no gofmt output, pass.
- `ssh root@go 'cd /workspace/code && go test -count=1 -v ./internal/scenario'` -- expected: 2 scenarios pass, 4 skipped with reasons.
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no findings.

### 2026-10-18 — Review pass
- verdicts: about 30 findings from 4 layers — high 0, medium 4, low 10, false 3, maybe-false 0 (duplicates merged)
- findings:
  - `[medium]` `[patch]` (verification-gap) zone/coordinates unverified in Step, Reconnect re-send untested, latch Restore/Export untested, runtime-error warnings untested — tests added.
  - `[low]` `[patch]` (blind, verification-gap) weak tests (TestSilentValve, TestNoChange, default-decides trace), redundant publication branch, dead snapshot() warnings return, duplicated SinceKey comparator, stray blank line — fixed.
  - `[low]` `[patch]` (edge) runner accepted a `then` going back in time, an `expect` on an unknown output, an empty timezone — now fail; docs completed.
  - `[low]` `[defer]` (blind, edge) derived since() history lost across a restart — documented, see deferred.
  - `[false]` `[reject]` (edge) uncomparable derived value panics in track — derived values are bool, number or string only.
  - `[low]` `[reject]` (edge) latch with non-initial value and zero ChangedAt dropped by Export — unreachable through Step or the runner; clock regression and future instants, trace rune widths, unused Retained flag, warning noise — no named harm for this story.
  - `[false]` `[reject]` (intent) skipped scenarios might be runnable partially — the skip is per scenario by design; their deadline and latch parts need stories 5 and 6.

## Auto Run Result

Status: done

**Summary:** Added pure `engine.Step`, `Restore`, `Export`, `FormatTrace`, zone/coordinates/SinceKeys on `Compiled`, and the `internal/scenario` fixture runner; documented in `doc/configuration.md` and `README.md`.

**Files:** `code/internal/engine/{state,step,trace,compiled}.go` and tests; `code/internal/rules/{build,load}.go`; `code/internal/scenario/{scenario.go,scenario_test.go,testdata/reference.yaml}`; `doc/configuration.md`; `README.md`.

**Review:** patches applied (4 medium, several low), 1 deferred, rest rejected above. Follow-up review recommended: false.

**Verification:** on the go container gofmt -l empty, go vet pass, go test -count=1 ./... pass, staticcheck v0.8.2 clean. Reference scenarios: 2 pass (frost protection, no night light during the day), 4 skipped (deadlines: story 6; latch: story 5).

**Residual risks:** the runner's deadline loop and `given {value, since}` are exercised only by skipped scenarios.
