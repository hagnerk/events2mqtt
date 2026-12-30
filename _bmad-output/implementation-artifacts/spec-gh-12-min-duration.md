---
title: 'Set a minimum duration for each state of an output (GitHub #12)'
type: 'feature'
created: '2026-12-30'
status: 'done'
baseline_commit: '22c019f8111ae05d415af2b76b56e465aad01d8b'
route: 'dispatch'
review_loop_iteration: 0
context:
  - '{project-root}/docs/dev/testing.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** `min_on` and `min_off` only fit an output whose states are `ON` and `OFF`. Any other state output has no protection against short cycling, and `explain` guesses the requested state of a held output from the held one.

**Approach:** Replace both keys with an optional `min_duration`, which gives a minimum duration to each state by name, and show the requested state of a held decision.

## Boundaries & Constraints

**Always:**
- `min_duration` maps names of declared states to Go durations greater than 0. A state that is not listed has none. It is refused on a value output.
- The rule of AD-8 does not change: a change is held while the *current* state has lasted less than its minimum duration, whatever the requested state. At the end of the hold, the state requested at that moment applies, and the engine wakes up at that instant (AD-4).
- An `observed` re-send and the publication on reconnection are never held.
- A held decision shows the requested state: `<- decides high, held until T` when a policy decides, `default -> off  held until T` otherwise. Any other trace keeps its format.
- `min_on` and `min_off` are unknown keys. All errors are reported at once, at the line of the faulty key.
- The state file does not change. The engine stays pure (AD-1, AD-2).
- One commit per task, prefixed `#12 : `, checked on the issue once verified. Tests run only in the `go` container.

**Never:** any code that reads `min_on` or `min_off` or a dedicated message for them, a policy that reads the state of its own output, a hold on a value output, a change to `observed` or to the delivery logic of `service.go`.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Held | `idle: 15m`, idle since 5 min, `heating` requested | `idle` kept, deadline in 10 min | N/A |
| Released | same, 10 min later, still requested | `heating` published at that instant | N/A |
| Request gone | same, but the request ended meanwhile | nothing published | N/A |
| Request changed | `low` held, `high` then `off` requested | `off` at the end of the same hold | N/A |
| State without duration | current state not listed | the change applies at once | N/A |
| Never commanded | first evaluation | no hold | N/A |
| Restart | idle for 5 min before, 3 min down | 7 min left | N/A |
| Undeclared state | `min_duration: {auto: 5m}` | load refused | names the state |
| Bad duration | `0s`, `x`, or empty | load refused | names the state |
| Not a mapping | `min_duration: 5m` | load refused | existing message |

</frozen-after-approval>

## Code Map

- `code/internal/rules/load.go` -- `rawOutput`, `decodeOutput`: read the mapping with `mapping`, keep the line of each key.
- `code/internal/rules/build.go` -- `buildOutputs`, `checkStateName`, `duration` (reuse both), `buildValueOutput` (refused keys); `checkHoldStates` goes away.
- `code/internal/engine/compiled.go` -- `OutputDef`: one duration per state instead of `MinOn` and `MinOff`; keep `cloneOutputs` deep.
- `code/internal/engine/step.go` -- hold of the output loop, the only place that applies it.
- `code/internal/engine/trace.go` -- `Trace` gets the requested state; `FormatTrace` stays the only formatter; `opposite()` goes away. The change log never shows a hold, since a held output does not change.
- To convert, with `ON` and `OFF` kept as names so that expectations do not change: `docs/functional/{example,thermostat}.yml`, and the configurations of `inspect_test.go`, `step_test.go`, `rules_test.go`, `states_test.go`, `value_test.go`, `service_test.go` and `store/states_test.go`. `code/test/e2e` runs `example.yml`.

## Tasks & Acceptance

**Execution:**
- [x] `_bmad-output/specs/spec-config-handling/` -- amend `SPEC.md` (CAP-5, CAP-6 if needed, CAP-11, the frost protection assumption), `ARCHITECTURE-SPINE.md` (AD-3, AD-4, AD-8, AD-12, capability map), `configuration-model.md` with the format of `explain`, `known-behaviors.md`, `reference-installation.md` and `architecture-diagrams.md` -- the contract comes first
- [x] `code/internal/rules/{load,build}.go`, `code/internal/engine/{compiled,step}.go` -- decode, validate and apply `min_duration`, remove `min_on` and `min_off`, convert every configuration in the same commit; a test for each refusal, and the holds of the matrix with the forged clock
- [x] `code/internal/engine/{step,trace}.go` -- show the requested state of a held decision, without `opposite()`; trace tests with three states, for a policy and for `default`, and an `explain` test
- [x] `docs/functional/` -- document `min_duration`, the display of a hold and the conversion of `min_on` and `min_off`; an example that passes `check`

**Acceptance Criteria:**
- Given the converted `example.yml`, when the reference scenarios and the integration tests run, then they pass with unchanged expectations.
- Given a v1.0.0 state file and states still named `ON` and `OFF`, when the service starts, then the minimum duration counts from the saved instant.
- Given the specification, `docs/functional/` and `code/`, when `min_on` and `min_off` are searched, then they only remain where the conversion or their refusal is described or tested.

## Implementation Notes

- The duration is `engine.StateDef.MinDuration`; `Trace.Requested` holds the decided state before the hold.
- `min_duration: {}` is accepted and sets nothing; an empty `min_duration:` is refused as not a mapping.
- Verified: gofmt, go vet, `go test -race`, the integration script and staticcheck v0.8.2 pass; `check` passes on the four documented examples.
- `stories/`, `reviews/` and the memlog of the spec folder still name `min_on` and `min_off`: they are history and were not rewritten.

## Spec Change Log

- 2026-12-30, review iteration 0, decided by the maintainer:
  - **The duration counts from the decision** (BH3, EC1, VG2): accepted as a documented gap, since a fix changes the delivery logic that this spec excludes. It is tracked by #14.
  - KEEP: everything else.

## Review Triage Log

Iteration 0. BH = blind hunter, EC = edge case hunter, VG = verification gap.

| # | Finding | Verdict | Route | Evidence |
|---|---|---|---|---|
| BH1 | The first start commands `default`, whose duration then holds the first request | medium | patch (documentation) | `Reconnect` runs before any message, so `default` is published and `changed_at` starts. Same with `min_off` in v1. Only without a state file; the documentation suggests the opposite. |
| BH2 | Renaming a state loses the hold and leads to BH1 | medium | patch (documentation) | The hold is lost: `Restore` drops the undeclared state, as specified in #9. BH1 does not follow, since the saved inputs are restored and decide the state. The conversion section does not give the consequence. |
| BH3 | The duration counts from the decision, not from the delivery | medium | maintainer decision | `Step` sets `changedAt` when it decides; `transmit` and `onResult` drop the command during an outage and the engine is not told. Same in v1. A fix crosses the `Never` item on the delivery logic of `service.go`. |
| BH4 | `observed` re-sends the held state although the device already is in the requested one | low | reject | As specified by AD-8, and documented: a hold never delays a re-send. |
| BH5 | `observed` and `Reconnect` during a hold only tested with two states | low | patch | The code does not depend on the names; one test covers it together with BH6. |
| BH6 | The restart test has no `Reconnect` Step | low | patch | The service always starts with one. |
| BH7 | `min_duration: {}` accepted | low | reject | Nobody writes it in everyday use, and it does what it says. Refusing it needs a new guard. |
| BH8 | The `fan` traces have no matching configuration | low | patch | Confirmed in `configuration.md`. |
| BH9 | The two hold markers have different formats | false | reject | Format chosen by the maintainer on the ticket. |
| BH10 | A hold is only visible in `explain` | low | patch in part | True. One sentence in `commands.md`; a new display in `status` is another feature. |
| BH11 | Documents that still name the removed keys | false | reject | `preliminary_study.md` and the context of epic 1 are history. |
| EC1 | As BH3 | medium | maintainer decision | See BH3. |
| EC2 | A clock moved back across a restart lengthens the hold | low | reject | Needs a wrong clock at the time of the last change; every saved instant has the same limit, and v1 did too. |
| EC3 | As BH7 | low | reject | See BH7. |
| VG1 | The durations of `thermostat.yml` are not checked | medium | patch | Pre-verified: swapping them leaves every test green. |
| VG2 | As BH3 | medium | maintainer decision | See BH3. |

## Design Notes

```text
fan = low (current: low)
  [1] humid     humidity > 70   -> TRUE   <- decides high, held until 2026-12-30T15:06:00+01:00
  [2] presence  motion          -> TRUE   (ignored)
```

## Verification

**Commands** (independent, run them at the same time):
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && CGO_ENABLED=1 go test -race ./...'` -- expected: no file listed, all tests pass
- `ssh root@go 'cd /workspace && CGO_ENABLED=1 EVENTS2MQTT_MQTT_HOST=mosquitto sh code/test/run-integration-tests.sh'` -- expected: all tests pass
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no finding
