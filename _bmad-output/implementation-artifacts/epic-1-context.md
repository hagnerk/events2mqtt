# Epic 1 Context: Declarative MQTT Rule Engine (events2mqtt v1)

<!-- Compiled from planning artifacts. Edit freely. Regenerate with compile-epic-context if planning docs change. -->

## Goal

Build events2mqtt v1, a headless Go rule engine for a Zigbee home (valves, boiler relay, motion sensors, lamps, switches). Instead of order-dependent "when X, do Y" automations, every actuator's state is a readable, ordered function of current inputs and time, declared in YAML and reconciled continuously over MQTT. The epic delivers the whole engine: rule loading and validation, evaluation, persistence, MQTT service, CLI tooling and release. It was reopened after its retrospective was rejected (derived-state `since()` lost on restart, reconnection untested, release path unreviewed); stories 1.10 and 1.11 remediate that.

## Stories

- Story 1.1: Bootstrap the Go module, CLI shell, settings, logger and clock
- Story 1.2: Build the expression environment in the engine
- Story 1.3: Load and validate rules, and add the check command
- Story 1.4: Implement the core Step and the scenario runner
- Story 1.5: Add latches
- Story 1.6: Add deadlines, min_on/min_off holds and DST refusals
- Story 1.7: Persist state and add the status and explain commands
- Story 1.8: Run the service over MQTT
- Story 1.9: Ship the release workflow and the README
- Story 1.10: Harden restart and reconnection, and retry unacknowledged publishes
- Story 1.11: Race-test the release gates and publish pre-releases

## Requirements & Constraints

- Desired-state reconciliation only, never trigger-to-action rules. Priority is list position, first match wins (policies and latch transitions). Only latches consume edge events; inputs, derived states and policies read levels; a retained message never fires a latch event. A press acts immediately.
- Inputs are typed (`bool`, `number`, `string` with optional `values`). A mismatching message keeps the last valid value and logs a warning. A never-seen input is `nil`: ordered comparisons are false, `not x` and `!=` are true.
- Names are unique across the whole configuration (inputs, derived, latches, outputs, `conf.d/` included). Unknown keys, bad references, type mismatches, uncompilable expressions, cycles, `sun_below_horizon` without coordinates, and `time_between` bounds in a DST transition hour all refuse startup. All errors are reported at once as `file:line: item path: message`.
- Outputs publish exactly `{"state":"ON"}` or `{"state":"OFF"}`, only when the post-hold desired state differs from the last command. `min_on`/`min_off` hold only changes of the commanded state. With `observed` linked, a differing report re-publishes the command once per report.
- Time-based functions report their next change instant; the engine wakes on MQTT messages and reported deadlines only (no periodic tick, no polling). `since(name, value)` is 0 while equal, infinite if never seen.
- Persistence: inputs, latches, outputs (with `changed_at`) and `since` instants survive restarts with no age limit; an expired latch `reset_after` comes back reset; mismatching saved entries are dropped with a warning; an unreadable file gives a warning and an empty start. Dry-run never writes the state file.
- Reconnection: automatic with backoff, resubscribe, republish every output once; inputs keep values during an outage; commands during an outage are not queued. A command the broker does not acknowledge is resent with backoff, at most 5 attempts, then an error names the output and topic.
- Settings come only from `EVENTS2MQTT_*` environment variables (YAML holds only the rule model; secrets never in YAML or logs). Time zone: `EVENTS2MQTT_TIMEZONE`, else a configured system zone, else startup refused.
- CLI: no argument or `help` prints usage and never starts the service; `run`, `check [path]`, `status`, `explain <output>`. Exit codes 0 success, 1 validation or runtime error, 2 usage. Logs on stderr, command output on stdout.
- Delivery: a single static binary (`CGO_ENABLED=0`) for a Proxmox Alpine LXC. No Docker image, no `go install`. The binary and CLI are named `events2mqtt` only.
- Non-goals: GUI, multi-field state publishing, TLS to the broker, fail-safe on service stop (accepted risk), a `test` command or `scenarios:` in rule files.
- Success signal: every behavior of the reference installation is a scenario in a fixture running `docs/functional/example.yml` under a simulated clock, plus an end-to-end test against Mosquitto with a forged clock. Acceptance never depends on real hardware.

## Technical Decisions

- Functional core, imperative shell. `internal/engine` is pure: no I/O, no goroutines, no `time.Now`, no other `internal/` imports. The single entry point is `Step(compiled, state, now, trigger) (State, Result)` with triggers `Message`, `Deadline`, `Reconnect`, `Inspect`. `run`, dry-run, `status`, `explain` and scenario tests all call `Step`; no second evaluator.
- One owner of mutable state: the `internal/service` loop goroutine. Paho callbacks, signals and timers only send onto its channels. No mutexes on domain state. `Step` never mutates its input.
- Step order: latch expiry (logical expiry instant), then message (inputs, then at most one latch transition per latch), derived states in topological order (updating `since` tracking), outputs (policies, then holds), publications, earliest deadline.
- Deadlines flow through a side channel in a per-call evaluation context; reported deadlines may be early, never late. `Elapsed` may only be compared with a duration (post-compile AST check).
- `rules.Load` compiles YAML into an immutable `engine.Compiled`; `engine` exports the only env type, function table, overloads and checks (`rules` never builds expr options).
- Persistence: `engine.Snapshot` (name-keyed `Entry{Value, ChangedAt}` maps, `Since`, and `Derived` values) is the only shape crossing the boundary; `engine.Export`/`Restore` are the only converters and pruners (`Restore` is also used by `status`, `explain`, the scenario runner). `internal/store` owns a versioned JSON DTO with a golden-file test; atomic writes (temp, fsync, rename), only from the loop when `StateChanged`. Instants are stripped of monotonic readings and compared with `Equal`/`Before`/`After`/`Sub`. Not-persisted state (last-publication instant, delivery state) restores as zero.
- Startup order: settings, rules, restore, connect, subscribe, `Reconnect` Step. First connect and reconnect share one path (`OnConnect` subscribes, then enqueues `Reconnect`); the loop processes no message of a connection before its `Reconnect` Step; a SUBACK `0x80` is a failed subscribe. On SIGTERM/SIGINT/SIGHUP: finish the Step, save, disconnect, exit 0, publish nothing.
- MQTT adapter: QoS 1, commands `retain=false`, `CleanSession=true`, explicit `AutoReconnect`/`ConnectRetry`. The adapter forwards (topic, payload, retained) unchanged and the engine decodes. Publishing is asynchronous: PUBACK or failure returns to the loop as an event; the service (not engine, not persisted) owns per-output delivery state and resends on the loop timer with doubling backoff from 2 s, max 5 attempts. A new publication for the output replaces the pending command and resets the count. Retries never trigger a Step, are dropped while disconnected, and never run in dry-run.
- Time only through an injected `Clock` (real and forged); paho transport timing stays real. `time/tzdata` is embedded.
- Tests live in code: scenario YAML fixtures under `code/` testdata (never `docs/`), replayed through `internal/scenario` (never imported by the binary); the e2e test is in `code/test/e2e` behind `//go:build integration`, using `code/test/docker-compose.yml` and `run-integration-tests.sh`. The binary has no test-only clock option.
- Release: tag-triggered GitHub Actions workflow with gates (gofmt, `go vet`, staticcheck, unit and scenario tests with `-race`, integration script with `-race`); archives for `linux_amd64`, `linux_arm64`, `linux_armv7`, `darwin_arm64` plus `checksums.txt`; tags `vX.Y.Z-<suffix>` publish as GitHub pre-releases. Release builds stay `CGO_ENABLED=0`; only the race test step enables CGO.
- Conventions: English everywhere; errors wrapped with `%w`; `slog` text handler on stderr with a `component` attribute and UTC timestamps; only `cmd` imports `internal/logger`; only `internal/config` calls `os.Getenv`; instants in RFC 3339 in the configured zone, durations in Go syntax; rule identifiers `snake_case`, policy names `kebab-case`. User-visible behavior changes update `README.md` and `docs/` in the same commit. Stack: Go 1.27.2 toolchain, `go 1.26.0` directive, expr v1.17.8, paho v1.5.1, `go.yaml.in/yaml/v3`, go-sunrise v1.1.0.

## Cross-Story Dependencies

- Stories 1.1 to 1.9 build up in order: 1.2 (expression env) feeds 1.3 (loading) and 1.4 (Step); 1.5 and 1.6 extend the Step (latches, then deadlines and holds, with deadline reporting finishing what 1.2 started); 1.7 (persistence, `status`, `explain`) precedes 1.8 (MQTT service); 1.9 (release, README) comes last.
- Story 1.10 touches `engine` (Restore/Snapshot), `store` (DTO and golden file), `service` (loop order, async publish, retry timer), `mqtt` (SUBACK check, async publish), `cmd/events2mqtt/run.go` and `code/test/e2e`. It must pass `go test -race ./...` and the integration script, and it updates the README Reconnection paragraph, `doc/known-behaviors.md` and the `since()` restart paragraph of `doc/configuration.md`.
- Story 1.11 edits `.github/workflows/release.yml` and the README Releases section; it does not depend on 1.10, but runs after it so the pre-release dry run (done by the owner, outside the stories) exercises final code. Its workflow run cannot be verified locally.
- Stories 1.10 and 1.11 each run the full review layer and record baseline revision, acceptance criteria and the review log in the story artifact. Any deferral contradicting a CAP or AD goes back to the owner.
- After both land, the epic 1 retrospective is re-run and re-judges the verdict (CAP-11 met, CAP-12 verified).
