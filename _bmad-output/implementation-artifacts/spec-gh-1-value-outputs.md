---
title: 'Publish a number into a JSON field of an output (GitHub #1)'
type: 'feature'
created: '2026-12-30'
status: 'done'
baseline_commit: 'bdabc2893a177c85d0953326a72e94b858dbbe4e'
route: 'dispatch'
review_loop_iteration: 0
context:
  - '{project-root}/docs/dev/testing.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** Outputs can only send `{"state":"ON"}` or `{"state":"OFF"}`, so a room temperature cannot be forwarded to a thermostatic valve.

**Approach:** Add a second kind of output, the *value output*: `value` (a number input or a numeric derived state), `field` (the JSON key) and an optional `refresh` (a duration). Everything else about outputs is unchanged.

## Boundaries & Constraints

**Always:**
- `value` and `field` are both required; `value` is a bare name, not an expression. `default`, `policies`, `min_on`, `min_off` and `observed` are refused with them, and `field` and `refresh` are refused without `value`. Each refusal names the key.
- The payload is a JSON object with the single key `field`. The number is sent unrounded.
- A `nil` or non-finite value publishes nothing, on any trigger, and keeps the last published value. A non-finite value also gives a warning.
- `refresh` is at least 1 minute; a shorter one is refused at load.
- `refresh` counts from the last publication and is a deadline reported to the engine (AD-4). It never changes `changed_at` and never writes the state file.
- `+`, `-`, `*`, `/` become a documented part of the rule model.
- The state file stays at version 1. The engine stays pure (AD-1, AD-2).
- Existing configurations, messages, traces and state files behave exactly as in v1.0.0.
- One commit per task, checked on the issue once verified. Tests run only in the `go` container.

**Never:** custom `payloads` or the sensor fallback (#9), a change threshold, rounding, `observed` on a value output, a new expression function, a periodic tick.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| New value | input goes 22.3 → 22.4 | `{"external_temperature_input":22.4}`, reason `changed` | N/A |
| Same value | 22.4 reported again, no refresh due | nothing | N/A |
| Average | one of two inputs changes | the new average, once | N/A |
| Refresh | `refresh: 30m`, last sent 14:10 | sent again at 14:40 exactly, reason `refresh`; a change at 14:20 moves it to 14:50 | N/A |
| Never seen | input `nil`, or derived from a `nil` input | nothing, `Reconnect` included; no refresh deadline | the existing derived warning |
| Division by zero | derived is infinite or NaN | nothing; last value kept | warning naming the output |
| Reconnection | last value 22.4 | sent once, reason `reconnect` | N/A |
| Reconnection without a value | value `nil` or non-finite at `Reconnect`, then it returns, even unchanged | sent once when it returns, reason `reconnect` (`changed` if the number differs) | N/A |
| Kind changed | saved `ON` for an output that is now a value output, or the reverse | entry dropped, service starts | one warning |
| Bad reference | `value` names a latch, an output, an unknown name or a non-number | load refused | `file:line: output "x": …` |
| Failed derived | `value` names a derived state that already failed | no second error | cause already reported |

</frozen-after-approval>

## Code Map

- `code/internal/rules/load.go` -- `rawOutput`, `decodeOutput`: allowed keys and scalars. Reuse `fields`.
- `code/internal/rules/build.go` -- `buildOutputs`, `duration`, `required`, `checkObserved` (model for the reference check, including the silent skip through `b.failed`). `schema` gives the kind of every readable name, latches included.
- `code/internal/engine/compiled.go` -- `OutputDef`: add `Value`, `Field`, `Refresh`; `Value != ""` marks the kind.
- `code/internal/engine/step.go` -- output loop of `Step`; `vars` already holds inputs and derived numbers as `float64`. `Publication`, `Result.Desired`.
- `code/internal/engine/state.go` -- `outputState.commanded` is a string and `publishedAt` is not persisted; `Restore` and `Export` of outputs. `Entry.Value` already accepts `float64`.
- `code/internal/engine/trace.go` -- `Trace`, `FormatTrace`, the only formatter (AD-12).
- `code/internal/store/store.go` -- entries already carry numbers: tests only. Do not change the DTO or `state-v1.golden.json`.
- `code/internal/service/service.go` -- `step` logs changes and `publish` logs `State`. Do not touch delivery and retry logic.
- `code/cmd/events2mqtt/inspect.go` -- `formatValue` already renders numbers.
- `code/internal/scenario/scenario.go` -- `expect` compares `fmt.Sprint` of the exported value with a string.
- `code/test/e2e/e2e_test.go` -- `startService`, `observer.watch`.

## Tasks & Acceptance

**Execution:**
- [x] `_bmad-output/specs/spec-config-handling/{SPEC,ARCHITECTURE-SPINE,configuration-model}.md` -- amend CAP-5, CAP-6, CAP-11, CAP-12, CAP-14, the non-goal on computed values, AD-4, AD-8, AD-9, AD-12 and the output model -- the contract comes first
- [x] `code/internal/rules/{load,build}.go`, `code/internal/engine/compiled.go` -- decode, validate and carry the new keys, with a test for each refusal
- [x] `code/internal/engine/{step,state}.go` -- publish on change and reconnection; restore and export the number; engine and store tests, with a v1.0.0 file and a changed kind
- [x] `code/internal/engine/step.go` -- `refresh` deadline, tested at the exact instant and after a change
- [x] `code/internal/engine/trace.go`, `code/internal/service/service.go`, `code/cmd/events2mqtt/` -- show the value in `explain`, `status` and the change log, with tests
- [x] `code/internal/scenario/` -- numbers in `expect`, and a new fixture: input, average, never-seen sensor, refresh
- [x] `docs/functional/`, `README.md`, `code/test/e2e/e2e_test.go` -- document value outputs, `refresh` and arithmetic, with an example that passes `check`; end-to-end test

**Acceptance Criteria:**
- Given `docs/functional/thermostat.yml` or the reference scenarios, when they run, then every message is the same as in v1.0.0.
- Given a state file written by v1.0.0, when the service starts, then it loads without a warning.
- Given a running service with a value output, when the thermometer publishes a new temperature, then the broker receives it on the command topic, and receives it again after a reconnection.
- Given a value output, when a refresh is sent, then the state file is not written.

## Implementation Notes

- One commit per task on `#1-add_numeric_input`, then one for the review fixes.
- `outputState` keeps the number of a value output in `number`/`hasNumber`; `Publication.State`, `Result.Desired` and `Trace` carry it formatted.
- The documented example is `docs/functional/external-temperature.yml`.
- Scenario `expect` only sees commanded values, so a refresh publication is asserted by the engine, service and end-to-end tests, not by the fixture.

## Spec Change Log

- 2026-12-30, review iteration 0, decided by the maintainer (the frozen block was amended accordingly, the code is patched in place):
  - **Owed reconnection** (BH1, BH2, EC1, EC2, EC8, VG2): a value unavailable at `Reconnect` is sent when it returns, even unchanged. Avoids a device that never receives its number after an outage or a restart.
  - **Minimum `refresh` of 1 minute** (BH3, BH4, EC3, EC4, VG3): longer than a full retry cycle (30 to 40 s), so CAP-6 holds without touching the delivery logic, and no busy loop.
  - KEEP: everything else, the delivery logic of `service.go` included.

## Review Triage Log

Iteration 0. BH = blind hunter, EC = edge case hunter, VG = verification gap.

| # | Finding | Verdict | Route | Evidence |
|---|---|---|---|---|
| BH1 | Value lost when it is unavailable at `Reconnect`, then returns unchanged | medium | patch (maintainer decision) | Reproduced with a temporary test: nothing sent, both in process and after a restart, where `refresh` never arms either. |
| BH2 | The service relies on a `Reconnect` that may publish nothing | medium | patch (maintainer decision) | `transmit`, `onResult` and `resendDue` drop the command; same root cause as BH1. |
| BH3 | A short `refresh` prevents the final error | medium | patch (maintainer decision) | `publish` replaces the delivery and restarts the count; a full cycle lasts 30 to 40 s (2 s publish timeout). CAP-6 does not hold below that. The part on changing numbers is as designed: AD-17 restarts the count on a decision change. |
| BH4 | `refresh` has no lower bound | medium | patch (maintainer decision) | `duration` only requires more than 0; `1ns` passes `check`. |
| BH5 | A pending resend goes out after the value became non-finite | low | reject | Real, at most 40 s, and it sends the value the spec keeps. CAP-6: a resend is not a decision. Cancelling needs new delivery logic. |
| BH6 | Retry documentation and AD-17 omit `refresh` | medium | patch | Confirmed in `commands.md`, `known-behaviors.md` and AD-17. |
| BH7 | No advice to set `refresh` against a lost command | low | patch | `observed` is refused on value outputs, and no page says it. One sentence. |
| BH8 | "Every output is published on reconnection" without the exception | low | patch | Confirmed in `commands.md`, `known-behaviors.md` and the `Reconnect` comment. |
| BH9 | A refresh during an outage logs "command dropped while disconnected" | low | reject | True, and the message is accurate. Silencing it adds a branch to fenced delivery code. |
| BH10 | The non-finite warning repeats at each evaluation | false | reject | Intended: the ticket asks for a warning at each evaluation, as for a failed derived state. |
| BH11 | Large numbers are displayed with an exponent | low | reject | Display only, from 1e+06 up for round numbers; `status` already did it for inputs. Not met with temperatures. |
| BH12 | No service test of a value output in the retry path | low | reject | Delivery does not depend on the kind of output and is already tested; the refresh interaction is ruled out by the 1 minute minimum. |
| BH13 | The refresh scenario does not test the refresh | low | reject | True and stated in the fixture; the engine, service and e2e tests assert it. |
| BH14 | Effect of unrounded averages not explained | low | patch | The docs do not say that a tiny difference sends a message. One sentence. |
| BH15 | `TestValueKeysNeedValue` builds the key name awkwardly | low | reject | Style of a test that asserts the right messages. |
| EC1 | As BH1, in process | medium | patch (maintainer decision) | See BH1. |
| EC2 | As BH1, after a restart | medium | patch (maintainer decision) | See BH1. |
| EC3 | As BH4 | medium | patch (maintainer decision) | See BH4. |
| EC4 | As BH3 | medium | patch (maintainer decision) | See BH3. |
| EC5 | Frequent changes prevent the final error | false | reject | Each number is a new command; AD-17 restarts the count on a decision change, as for state outputs. |
| EC6 | As BH5 | low | reject | See BH5. |
| EC7 | As BH6 | medium | patch | See BH6. |
| EC8 | Claim "sent again after a reconnection" does not always hold | medium | patch (maintainer decision) | See BH1. |
| VG1 | Topic validation of a value output is not tested | medium | patch | Pre-verified: removing the check leaves every test green. |
| VG2 | As BH1 | medium | patch (maintainer decision) | See BH1. |
| VG3 | As BH3 and BH4 | medium | patch (maintainer decision) | See BH3 and BH4. |
| VG4 | As BH6 | medium | patch | See BH6. |

## Design Notes

Trace of a value output, whose value is `nil` when there is none:

```
thermostat_salon_temp = 22.4 (current: 22.3)
  value: temp_salon
```

After a restart `publishedAt` is zero: no refresh is due or reported until the first `Reconnect` Step has published. A value that comes back after a `nil`, once the refresh is overdue, is sent at that Step.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && CGO_ENABLED=1 go test -race ./...'` -- expected: no file listed, all tests pass
- `ssh root@go 'cd /workspace && CGO_ENABLED=1 EVENTS2MQTT_MQTT_HOST=mosquitto sh code/test/run-integration-tests.sh'` -- expected: all tests pass
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no finding
