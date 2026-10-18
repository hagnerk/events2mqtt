---
title: 'Run the service over MQTT'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: 'cd89f958642bd68bfc0ebfad94e7c916abe9dcf6'
review_loop_iteration: 0
followup_review_recommended: false
warnings: [oversized]
deferred:
  - summary: >-
      A publish that fails while connected is not retried until the decision changes or the next reconnect.
    evidence: |-
      Step records the command as sent before Publish; a failure is only logged.
    location: >-
      code/internal/service/service.go
    severity: medium
  - summary: >-
      Reconnection and resubscribe are tested only with a fake client; SUBACK refusals are not detected and a subscribe timeout is fatal.
    evidence: |-
      The harness cannot restart the broker; no test drives paho OnConnect.
    location: >-
      code/internal/mqtt/mqtt.go
    severity: medium
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/known-behaviors.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/7-persist-state-and-add-the-status-and-explain-commands.md'
  - '{project-root}/doc/configuration.md'
---

<intent-contract>

## Intent

**Problem:** `run` prints "not implemented yet". Nothing consumes `Result.Deadline` as a timer, nothing connects to a broker, `store.Save` has no production caller, and the end-to-end success signal of SPEC.md does not exist.

**Approach:** Add `internal/mqtt` (paho adapter), `internal/service` (the loop that owns the State, per AD-2) and wire `events2mqtt run`. Add the harness and the Mosquitto end-to-end test of the success signal. Handle the three story-7 store deferrals (CAP-6, CAP-10, CAP-12; AD-2, AD-10, AD-14, AD-17, AD-18).

## Boundaries & Constraints

**Always:**
- AD-10 startup order: settings, rules, restore (save right after if anything was dropped, unless dry-run), connect, subscribe, then a `Reconnect` Step. First connect and every reconnect take the same path (paho `OnConnect` subscribes, then enqueues `Reconnect`).
- The loop goroutine alone holds and replaces the State; paho callbacks, signals and timers only send on channels. No mutex on domain state. Time is read only through the injected `clock.Clock`; the deadline timer is `Clock.NewTimer`, reset after every Step to `Result.Deadline - now` (stopped when zero).
- AD-17: QoS 1 for subscriptions and commands, `retain=false`, `CleanSession=true`, `AutoReconnect` and `ConnectRetry` set explicitly, publish never blocks the loop (`WaitTimeout`), the adapter forwards (topic, payload, retained) unchanged. Subscribe to every topic any input or latch event reads. Publications are dropped while disconnected (no queue).
- Save only when `Result.StateChanged` and not dry-run. Dry-run: the engine and in-memory state behave as if every publication were sent; only the adapter drops it. It still connects and subscribes.
- Log the formatted trace (`engine.FormatTrace`) of every output whose commanded state changed in a Step, and Step warnings. Log the effective time zone at startup (AD-11). Warn at startup when dry-run uses the default client id (AD-18). The MQTT password is never logged.
- SIGTERM, SIGINT, SIGHUP: finish the current Step, save (not in dry-run), disconnect cleanly, exit 0, publish nothing. A loop or startup failure exits 1.
- Story-7 deferrals, decided here: (1) `run` removes stale `<state>.tmp-*` files at startup (never `status`/`explain`); (2) when the rename fails (single-file bind mount: EBUSY, EXDEV), `Save` falls back to rewriting the file in place with fsync, and the loss of crash atomicity is documented; (3) when `Load` met an unknown-version file, the first `Save` copies it to `<state>.bak-v<version>` before overwriting, and `run` logs where.
- Update README.md and doc/ in the same commit (AD-16): `run`, dry-run next to production, signals, reconnection, state file notes. Remove "not implemented yet" wording.
- `code/test/docker-compose.yml` (Mosquitto, plaintext, port 1883, no auth) and `code/test/run-integration-tests.sh` (AD-14): the script starts the broker, waits for it, runs `go test -tags integration ./...` with `EVENTS2MQTT_MQTT_HOST/PORT`, and tears it down; it accepts an already-running broker when `EVENTS2MQTT_MQTT_HOST` is set, in which case it starts nothing. Not executable here (no Docker); only syntax-check it (`sh -n`/`bash -n`).

**Never:** a test-only clock option in the binary; the engine importing `service`/`mqtt`/`store`; `internal/service` importing `logger`; editing `sprint-status.yaml`; other `os.Getenv` than in `internal/config` (the e2e test reads the broker through `config.Load`); a periodic tick; hot reload; TLS.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Message changes decision | input message on a mapped topic | command `{"state":...}` published once to the output topic, state saved | No error |
| No change | same message again | nothing published, nothing saved | No error |
| Deadline | clock reaches `Result.Deadline` | `Deadline` Step runs, publishes if due | No error |
| Reconnect | broker connection lost then restored | resubscribe, `Reconnect` Step republishes every output once | Outage commands dropped |
| Dry-run | `EVENTS2MQTT_DRY_RUN=true` | same decisions and trace logs, zero publications, state file never written | Warn if client id is the default |
| Retained message | retained input message | input updated, latch event never fires | No error |
| Signal | SIGTERM/SIGINT/SIGHUP | current Step finishes, state saved, clean disconnect, exit 0 | No publish on stop |
| Startup failure | invalid rules or settings, broker refused at first connect | exit 1 with the error on stderr | Never a panic |
| Stale temp files | `<state>.tmp-*` left by a crash | removed by `run` at startup | Removal error is a warning |
| Bind-mounted state file | rename returns EBUSY/EXDEV | state rewritten in place | Documented, logged once |
| Unknown-version file | state file with another `version` | warning, empty start; first Save backs it up to `.bak-v<N>` | Backup failure aborts that Save with an error log, file untouched |

</intent-contract>

## Code Map

- `code/cmd/events2mqtt/main.go` -- `commands["run"].exec` is `notImplemented`; replace with `execRun`; `invocation` has settings, log, clock. `loadRules` and `newView` show how rules and store are built.
- `code/internal/engine/step.go` -- `Step`, triggers (`Message`, `Deadline`, `Reconnect`), `Result` (Publications, StateChanged, Deadline, Traces, Warnings). `Result.Traces` and `engine.FormatTrace` give the change log; `Export`/`Restore` in `state.go`.
- `code/internal/engine/compiled.go` -- `Inputs()`, `Latches()` (event topics), `Outputs()` to compute the topics to subscribe.
- `code/internal/store/store.go` -- `File.Save`/`Load`; add stale-temp cleanup, in-place fallback and unknown-version backup here, with tests in `store_test.go`.
- `code/internal/clock/clock.go` -- `Clock.NewTimer`, `Forged` (Advance, NextDeadline) for service and e2e tests.
- `code/internal/config/config.go` -- `Settings` (MQTT*, DryRun, ZoneName), `DefaultMQTTClientID`, `Needs{MQTT:true}`; `lookup` injectable, used by the e2e test.
- `code/internal/scenario/scenario.go` -- reference for message/deadline replay semantics.
- `code/internal/mqtt/` (new) -- paho wrapper; `code/internal/service/` (new) -- the loop, tested with a fake client and a forged clock. Add `github.com/eclipse/paho.mqtt.golang v1.5.1` to `code/go.mod`.
- `code/test/e2e/` (new, `//go:build integration`), `code/test/docker-compose.yml`, `code/test/run-integration-tests.sh` (new).
- `doc/example.yml`, `code/internal/scenario/testdata/reference.yaml` -- the e2e config and its expected 23:00 behavior.
- `README.md`, `doc/configuration.md` -- user docs to update.

## Tasks & Acceptance

**Execution:**
- `code/internal/store/store.go`, `store_test.go` -- stale temp cleanup, in-place fallback, unknown-version backup -- story-7 deferrals
- `code/internal/mqtt/*.go` -- paho adapter: connect options, OnConnect resubscribe + callback, publish with WaitTimeout, clean disconnect, password never logged -- AD-17
- `code/internal/service/*.go` + tests -- loop with channels, timer from `Result.Deadline`, publications, saves, change-trace logs, shutdown -- AD-2, AD-10
- `code/cmd/events2mqtt/main.go` -- `run`: wiring, signals, zone log, dry-run client-id warning, exit codes -- AD-10, AD-18
- `code/test/e2e/*_test.go` -- in-process engine with forged clock against Mosquitto running `doc/example.yml`: at 23:00 `{"state":"OFF"}` reaches `zigbee2mqtt/boiler_relay/set` while a valve reports `heat` (unless a room is below 7 C); the saved state, restored and inspected, explains `boiler` with `night-cutoff` as the deciding policy -- success signal
- `code/test/docker-compose.yml`, `code/test/run-integration-tests.sh`, mosquitto config -- harness -- AD-14
- `README.md`, `doc/configuration.md` -- document `run`, dry-run, signals, reconnection, state-file behaviors -- AD-16

**Acceptance Criteria:**
- Given a fake client and a forged clock, when messages, deadlines, reconnects and signals arrive, then the I/O matrix rows hold, with no data race under `go test -race` when available.
- Given the dev broker, when the integration test runs, then both success-signal checks pass.
- Given dry-run, then no publication and no state write occurs while logs match a normal run.
- Given the three store scenarios, then store tests cover each and pass.

## Spec Change Log

## Review Triage Log

### 2026-10-18 - Review pass
- verdicts: about 45 findings across 4 layers (overlaps merged) - high 0, medium 9, low 14, false 0, maybe-false 0
- findings:
  - `[medium]` `[patch]` rename fallback to in-place rewrite ran on any error, not only EBUSY/EXDEV - restricted, test added
  - `[medium]` `[patch]` signal during the startup connect wait ignored until the 15 s timeout - Connect raced against ctx.Done
  - `[low]` `[patch]` second signal swallowed during a hung shutdown; dry-run logged an unknown-version backup it never makes; script trap did not exit on INT/TERM - fixed
  - `[medium]` `[patch]` untested wiring: dry-run reaching the adapter, Retained flag forwarding, SIGHUP in shutdownSignals - tests added
  - `[low]` `[patch]` README did not state plaintext credentials or the failed-publish limit - documented
  - `[medium]` `[defer]` a failed publish while connected is not retried until the next change or reconnect
  - `[medium]` `[defer]` reconnect/resubscribe against a real broker untested (harness cannot restart the broker); refused SUBACK not detected; subscribe timeout is fatal
  - `[low]` `[reject]` publish blocks the loop up to 2 s (AD-17 prescribes WaitTimeout); fsync per change (AD-18 accepts it); RemoveStale racing a second instance; password without username; .bak overwrite; e2e 5 m deadline fragility; save-before-publish assertion; refused connect reported as timeout; trace loop complexity - not worth the added complexity at home scale

## Design Notes

The service depends on a small `Client` interface (subscribe topics, publish, connected callback) defined in `service` and satisfied by `mqtt`, so the loop is tested without a broker. The e2e test cannot import package `main`; it composes `config.Load`, `rules.Load`, `service`, `mqtt`, `store` and `engine.Step(Inspect)`+`FormatTrace` directly.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go vet -tags integration ./... && go test ./...'` -- expected: no output from gofmt, all ok
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./... && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags integration ./...'` -- expected: no findings
- `ssh root@go 'cd /workspace/code && EVENTS2MQTT_MQTT_HOST=mosquitto go test -tags integration -count=1 ./test/e2e/...'` -- expected: ok (dev broker, port 1883)
- `bash -n code/test/run-integration-tests.sh` -- expected: no output

## Auto Run Result

Status: done. `events2mqtt run` works: internal/mqtt (paho adapter), internal/service (loop, deadline timer, saves, change traces, shutdown), run.go wiring, store hardening, Mosquitto e2e, harness, README and doc updates.

- Story-7 deferrals: `run` removes stale `<state>.tmp-*` files at startup; Save rewrites in place only on EBUSY/EXDEV; an unknown-version file is backed up to `<state>.bak-v<N>` before the first Save.
- Review: patches applied (rename fallback scope, Connect vs signal, second signal, dry-run backup log, script traps, dry-run/retained/SIGHUP tests, README notes); 2 items deferred (publish failure retry, real-broker reconnect test); the rest rejected as logged.
- Follow-up review recommended: false (patched 3 medium, 0 high; none leaves a named unverified risk beyond the deferred items).
- Verification: gofmt, go vet (both tags), go test ./..., staticcheck v0.8.2 (both tags) pass; e2e against the dev broker passes (3 tests); `bash -n` on the script passes. The script and docker-compose.yml were not executed (no Docker).
- Residual risks: harness untested; connect timeout fixed at 15 s.
