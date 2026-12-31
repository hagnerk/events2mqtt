---
title: 'Command an output with named states and their payloads (GitHub #9)'
type: 'feature'
created: '2026-12-30'
status: 'done'
baseline_commit: 'ef901fb0db3873aaf520eec2f054771e1f7577e6'
route: 'dispatch'
review_loop_iteration: 0
context:
  - '{project-root}/docs/dev/testing.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** A state output only knows `ON` and `OFF`, sent as `{"state":"ON"}` and `{"state":"OFF"}`. A setting with another name or more positions, such as the sensor selection of a TRVZB valve, cannot be driven.

**Approach:** A state output declares its states in a required `states` key: a free name and the JSON object to send for each one. `default` and the policies name these states. This replaces the v1 syntax, for v2.0.0.

## Boundaries & Constraints

**Always:**
- `states` holds at least two states, each a mapping with at least one key. A state name follows the rule of the item names, and `none` is refused, since `explain` and `status` use it for "no command yet".
- A payload value is a string, a boolean or a finite number. `null`, lists and nested objects are refused (#11 needs that room). `{state: ON}` is the string `"ON"`.
- The payload is encoded once, at load, with its keys in alphabetical order. `{state: ON}` gives exactly `{"state":"ON"}`.
- `observed` compares the report with the key of the commanded state named like the input's `field`. This key exists in every state with the input's type, and its values are not all equal. If the input declares `values`, they include all of them. The input is a string or a bool; a number is refused.
- `min_on` and `min_off` are only accepted when the states are exactly `ON` and `OFF`; they then behave as in v1.
- `states` is refused with `value`. Every refusal names the key, and all errors are reported at once.
- The state file stays at version 1. The engine stays pure (AD-1, AD-2).
- One commit per task, prefixed `#9 : `, checked on the issue once verified. Tests run only in the `go` container.

**Never:** a default for `states` or any code that reads the v1 syntax, `min_duration` (#12), computed values in a payload (#11), a timeout for silent sensors, the complete TRVZB example, a change to value outputs or to the delivery logic of `service.go`.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Policy decides | thermometer `online` | payload of `remote`, reason `changed` | N/A |
| Default | thermometer `offline`, or never seen | payload of `local` | N/A |
| Three states | second policy matches | payload of its state, once | N/A |
| Reconnection | commanded `remote` | payload of `remote` again | N/A |
| Observed, same | valve reports `remote_temperature` | nothing | N/A |
| Observed, other | valve reports `local_temperature` | whole payload again, once per report | N/A |
| Observed, undeclared | `remote_source_offline`, not in `values` | nothing, input unchanged | existing warning |
| Shared value | `high` and `soft` both have `state: ON` | a report `ON` matches both | N/A |
| Saved state unknown | file holds `ON`, states are `local`, `remote` | entry dropped, service starts | one warning |
| Unknown name | `default` or a policy names an undeclared state | load refused | `file:line: output "x"…` |
| v1 output | no `states` | load refused | names the missing key |

</frozen-after-approval>

## Code Map

- `code/internal/rules/load.go` -- `rawOutput`, `decodeOutput`; reuse `mapping` (duplicates, merge keys, aliases) and read the YAML tag for the value types.
- `code/internal/rules/build.go` -- `buildOutputs` (hard-coded `ON`/`OFF` for `default` and policies), `buildValueOutput` (list of refused keys), `checkObserved`, `nameRE`.
- `code/internal/engine/compiled.go` -- `OutputDef`: add the states; `cloneOutputs` must deep-copy them.
- `code/internal/engine/step.go` -- output loop: payload literal, `observed` comparison, choice of `MinOn`/`MinOff`.
- `code/internal/engine/state.go` -- `Restore` of outputs refuses anything but `ON`/`OFF`.
- `code/internal/engine/trace.go` -- `opposite()` stays valid, since holds only exist with `ON`/`OFF`. Leave it to #12.
- `code/internal/service/service.go`, `code/internal/store/store.go`, `code/internal/scenario/scenario.go` -- already generic: tests only. Do not change `state-v1.golden.json`.
- To convert: `docs/functional/{example,thermostat}.yml`, `docs/functional/configuration.md`, `code/internal/scenario/testdata/*.yaml`, and the inline configurations of the tests of `rules`, `engine`, `service`, `store`, `cmd` and `code/test/e2e`. Keep the names `ON` and `OFF` there, so that expectations do not change.

## Tasks & Acceptance

**Execution:**
- [x] `_bmad-output/specs/spec-config-handling/{SPEC,ARCHITECTURE-SPINE,configuration-model}.md` -- amend CAP-5, CAP-6, CAP-11, the non-goal on state objects, AD-8, AD-9, AD-12, the "Multi-field payloads" deferral and the output model -- the contract comes first
- [x] `code/internal/rules/{load,build}.go`, `code/internal/engine/{compiled,step}.go` -- decode, validate and publish `states`; convert every configuration in the same commit; a test for each refusal, engine and service tests with three states, one of them on a retry
- [x] `code/internal/engine/state.go` -- restore a declared state, drop another one; engine and store tests, with a v1.0.0 file
- [x] `code/internal/rules/build.go`, `code/internal/engine/step.go` -- `observed` against the payload; a test for each refusal, and for string and bool inputs
- [x] `docs/functional/`, `README.md`, `code/internal/scenario/testdata/` -- document `states`, the availability settings of Zigbee2MQTT and the conversion of a v1 configuration; add `sensor-fallback.yml` and its scenario (silence, return, reconnection); correct `external-temperature.yml` and `known-behaviors.md`

**Acceptance Criteria:**
- Given the converted `example.yml` and `thermostat.yml`, when the reference scenarios and the integration tests run, then every message is the same as in v1.0.0, with unchanged expectations.
- Given a v1.0.0 state file and states still named `ON` and `OFF`, when the service starts, then it loads without a warning and the holds keep counting.
- Given a value output, when the existing tests of #1 run, then they pass unchanged, apart from the converted state outputs next to them.
- Given `explain`, `status` and the change log, when an output is in a named state, then they show its name.

## Implementation Notes

- Commits: 0636bd9, de7a085, a17076e, 3d9538d, e352d25, one per task. Not pushed.
- An integer of a payload is encoded with every digit; `observed` compares it as a float64.
- `<`, `>` and `&` in a string are escaped by the JSON encoder (same JSON value).
- A YAML date or any other tag than string, bool, int or float is refused as a payload value.
- A state that cannot be decoded is left out of the `observed` checks, to report it once.
- Not changed, outside the tasks: the snippets of `reference-installation.md` still use the v1 syntax.

## Spec Change Log

- 2026-12-30, review iteration 0, decided by the maintainer (the frozen block was amended accordingly, the code is patched in place):
  - **`observed` refuses a number** (BH1, BH2, EC2, VG3): a device that rounds the number never reports the one commanded, and would be sent the command again without end. The support of numbers, with a way to avoid this loop, is #13.
  - KEEP: everything else.

## Review Triage Log

Iteration 0. BH = blind hunter, EC = edge case hunter, VG = verification gap.

| # | Finding | Verdict | Route | Evidence |
|---|---|---|---|---|
| BH1 | `observed` on a number can loop without end | medium | maintainer decision | `step.go` compares by exact inequality and re-sends once per report; a device that rounds and reports after each command never matches. v1 only accepted `ON`/`OFF` strings. |
| BH2 | Repeated `observed` re-sends restart the retry count | medium | maintainer decision (with BH1) | `publish` replaces the delivery. The mechanism predates the change, which makes it easier to reach. |
| BH3 | No test shows the name of a state in `explain`, `status` or the log | medium | patch | Acceptance criterion without a test: the converted tests use states whose name equals the payload. |
| BH4 | Errors of `observed` about a state give the line of `observed` | medium | patch | `report` in `checkObserved` always uses `o.observed.line`; CAP-1 promises `file:line`. |
| BH5 | Empty or null payload keys accepted | low | reject | Real, but a typo nobody makes in everyday use; needs a new guard. |
| BH6 | Two states with the same payload accepted | low | reject | Real, harmless, and needs a new rule. |
| BH7 | `sensor-fallback.yml` and `external-temperature.yml` do not match | medium | patch | `thermometer_living_room` does not exist in the other file, and `trv_bathroom` is said to be switched but is not. |
| BH8 | Old temperature used when the thermometer returns | low | patch | True until the next change or `refresh`. One sentence. |
| BH9 | The payload sent is not logged outside dry-run | low | reject | The name leads to the payload in the configuration; logging it touches the fenced delivery code. |
| BH10 | A failed state lookup would send an empty payload | false | reject | Unreachable: `rules` checks every name and `Restore` drops the others. |
| BH11 | Holds and `opposite()` rely on `ON`/`OFF` | false | reject | `checkHoldStates` guarantees it and is tested; #12 removes both. |
| BH12 | The `fields` map is rebuilt at each `Step` | low | reject | A few entries per message, no measurable cost. |
| BH13 | Documents still on the v1 model | false | reject | `preliminary_study.md` is the historical study; the snippets of `reference-installation.md` are policies only, which did not change; the `observed` text of the spec companion still holds. |
| BH14 | Upgrade and authoring hints | low | patch in part | `yes`/`no`/`on`/`off` sent as strings: one clause. The error hint and the YAML alias note are rejected: the conversion is documented, and the alias error is explicit. |
| EC1 | Conversion of an `observed` input whose field is not `state` | medium | patch | v1 ignored the name of the field; the documented conversion is then refused. |
| EC2 | As BH1 | medium | maintainer decision | See BH1. |
| EC3 | A lost `local` is not re-sent on `remote_source_offline` | false | reject | In that status the valve already uses its internal sensor (Zigbee2MQTT documentation); once it reports `remote_temperature` again, the command is re-sent. |
| EC4 | Extra error after a duplicate state name | low | patch | `complete` ignores a state dropped by `mapping`. One-line correction. |
| EC5 | As BH5 | low | reject | See BH5. |
| EC6 | A state named `null` cannot be referenced unquoted | low | reject | Loudly refused at load; not met in everyday use. |
| VG1 | As BH3 | medium | patch | Pre-verified. |
| VG2 | No test loads `thermostat.yml` | medium | patch | Pre-verified; an acceptance criterion names this file. |
| VG3 | As BH1 | medium | maintainer decision | See BH1. |
| VG4 | A scenario does not test the reconnection its name announces | low | patch | The runner has no reconnection; the behavior is tested in `example_test.go`. |

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && CGO_ENABLED=1 go test -race ./...'` -- expected: no file listed, all tests pass
- `ssh root@go 'cd /workspace && CGO_ENABLED=1 EVENTS2MQTT_MQTT_HOST=mosquitto sh code/test/run-integration-tests.sh'` -- expected: all tests pass
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no finding
