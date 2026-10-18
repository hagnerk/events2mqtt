---
title: 'Bootstrap the Go module, CLI shell, settings, logger and clock'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: 'a5bf350e640cd889f6afafa7ac03c0cef241ce30'
review_loop_iteration: 0
followup_review_recommended: true
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/runtime-settings.md'
warnings: [oversized]
deferred: []
---

<intent-contract>

## Intent

**Problem:** The repository has no Go code yet. Every later story needs the module, a CLI entry point with stable exit codes, validated `EVENTS2MQTT_*` settings (time zone above all), a slog logger and an injectable clock.

**Approach:** Create the module under `code/`, a `cmd/events2mqtt` dispatcher with the five spine commands, `internal/config` (the only env reader, AD-11 zone resolution, per-command requirements), `internal/logger` and `internal/clock` (real and forged). Commands other than `help` validate their arguments and settings, then fail with "not implemented yet" until their story lands.

## Boundaries & Constraints

**Always:**
- `go.mod`: `module github.com/hagnerk/events2mqtt/code`, `go 1.26.0`, stdlib only (no `require` yet).
- `internal/config` is the only code reading the environment, tests included: it reads through an injectable lookup (`func(string) (string, bool)`); production uses `os.LookupEnv`. Tests pass maps, never `os.Setenv`/`t.Setenv`.
- Zone (AD-11): `EVENTS2MQTT_TIMEZONE` if set (unknown name refused); else non-empty `TZ` (leading `:` stripped, loaded by name, unknown refused); else `/etc/localtime` if it exists (path injectable for tests), loaded from its bytes and named after the part following `zoneinfo/` in its resolved symlink target, else `Local`; else refuse with an error naming `EVENTS2MQTT_TIMEZONE`. Never fall back to UTC silently. `time/tzdata` is embedded.
- Settings errors are all reported at once (`errors.Join`), one line each, prefixed by the variable name.
- Exit codes (AD-18): 0 success, 1 validation or runtime error, 2 usage error. Logs and errors to stderr, command output (usage for `help`) to stdout.
- The MQTT password never appears in logs: `Settings` implements `slog.LogValuer` and redacts it.
- Logger: `log/slog` text handler on stderr, UTC record timestamps, a `component` attribute; only `cmd` imports `internal/logger`.

**Never:**
- No rules loading, engine, store, MQTT or service code (stories 2–8). No `version`, `test` or other extra commands. No test-only clock option in the binary.
- No `os.Getenv`/`os.LookupEnv` outside `internal/config`.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| No argument / `help` / `-h` / `--help` | any env | usage on stdout, exit 0 | none; settings not read |
| Unknown command | `events2mqtt foo` | `unknown command "foo"` + usage on stderr | exit 2 |
| Wrong arity | `run x`, `status x`, `explain`, `explain a b`, `check a b` | usage error on stderr | exit 2 |
| Missing required setting | `run` without `EVENTS2MQTT_MQTT_HOST` | every settings error listed on stderr | exit 1 |
| `check <path>` | `EVENTS2MQTT_CONFIG` unset | config not required; path overrides env | then "not implemented yet", exit 1 |
| Invalid values | port `abc`/`0`/`70000`, latitude `x`/`91`, longitude `181`, only one coordinate, log level `verbose`, dry-run `maybe`, zone `Mars/Base` | refused, all errors at once | exit 1 |
| No zone at all | no `EVENTS2MQTT_TIMEZONE`, `TZ` unset or empty, no `/etc/localtime` | refused, message names `EVENTS2MQTT_TIMEZONE` | exit 1 |
| Defaults | only required vars set | port 1883, client id `events2mqtt`, dry-run false, level info | none |

</intent-contract>

## Code Map

- `code/` -- only `internal/scenario/testdata/reference.yaml` exists (story 4 input, untouched). No Go files yet.
- `README.md` -- holds only "Developer setup"; gets a user-facing "Usage" section (AD-16).
- `_bmad-output/specs/spec-config-handling/runtime-settings.md` -- authoritative variable list, defaults and refusal cases; the README settings table mirrors it.
- `doc/preliminary_study.md:369` -- "`events2mqtt` alone only prints help".
- Per-command needs (AD-13, runtime-settings): zone and log level always; coordinates parsed when set (all commands); config path for all four commands except `check <path>`; state file for `run`, `status`, `explain`; MQTT host/port/user/password/client id and dry-run for `run` only.

## Tasks & Acceptance

**Execution:**
- `code/go.mod` -- create as above.
- `code/internal/config/config.go` (+ `config_test.go`) -- `Lookup` type, `OSLookup()`, `Needs` struct, `Settings` struct (ConfigPath, StateFile, MQTTHost, MQTTPort, MQTTUsername, MQTTPassword, MQTTClientID, Zone, ZoneName, coordinates as optional pair, DryRun, LogLevel `slog.Level`), `Load(lookup, needs) (Settings, error)`, zone resolution with injectable localtime path, `LogValue` redaction; table tests for every matrix row touching settings.
- `code/internal/logger/logger.go` (+ test) -- `New(w io.Writer, level slog.Level) *slog.Logger` and `Component(l, name)`; test UTC timestamps and the attribute.
- `code/internal/clock/clock.go` (+ test) -- `Clock{Now(); NewTimer(d) Timer}`, `Timer{C(); Stop(); Reset(d)}`; `Real()`; `Forged` (mutex-guarded) with `NewForged(t)`, `Advance(d)`, `AdvanceTo(t)`, `NextDeadline() (time.Time, bool)`; advancing fires due timers in deadline order on buffered channels; tests cover firing, Stop, Reset and non-firing before the deadline.
- `code/cmd/events2mqtt/main.go` (+ `main_test.go`) -- `var Version = "dev"`; `main` calls a testable `run(args, stdout, stderr, lookup) int`; dispatch table, arity checks, settings load with per-command needs, logger build, `not implemented yet` for `run`/`check`/`status`/`explain`; tests for each matrix row on exit codes and streams.
- `README.md` -- add "Usage": commands, exit codes, settings table (time zone resolution, password never logged), note that only `help` is functional so far.

**Acceptance Criteria:**
- Given the module, when `go build ./...`, `go vet ./...`, `gofmt -l .` and `go test ./...` run in `code/`, then all pass with no gofmt output.
- Given `CGO_ENABLED=0`, when the binary is built and run with no argument, then it prints usage to stdout and exits 0.
- Given `grep -rn 'os\.\(Getenv\|LookupEnv\|Setenv\)\|t\.Setenv' code --include=*.go`, then only `internal/config` matches.

## Spec Change Log

## Review Triage Log

### 2026-10-18 — Review pass
- verdicts: 31 findings — high 0, medium 5, low 20, false 6, maybe-false 0
- findings:
  - `[medium]` `[patch]` (blind) `check ""` skips the config requirement; `explain ""` accepts an empty name — the shared argument check now refuses an empty argument (exit 2); two TestUsageErrors cases added.
  - `[medium]` `[patch]` (blind) `check <path>` override of EVENTS2MQTT_CONFIG never tested — added TestCheckPathOverridesConfig (with and without the env value).
  - `[low]` `[reject]` (blind) `<cmd> --help` exits 2 and there is no `--` marker — usage is still printed; per-command help and `--` add surface nobody asked for, and `./-name` is documented.
  - `[false]` `[reject]` (blind) no `version` command — the spec forbids extra commands; the version is in the usage header.
  - `[low]` `[patch]` (blind) absolute-path and POSIX-rule TZ values refused — the refusal is loud and EVENTS2MQTT_TIMEZONE is the documented route; the README now states TZ must be an IANA name.
  - `[low]` `[patch]` (blind) plain-file /etc/localtime shown as `Local` undocumented; `right/` prefix — the README now documents `Local`; the `right/` part is a rare layout and rejected.
  - `[low]` `[reject]` (blind) values not trimmed, case-sensitive — fails loudly naming the variable; normalization adds rules the spec does not set.
  - `[false]` `[reject]` (blind) missing TLS and password-file settings — TLS is a v1 non-goal and the settings list is fixed by runtime-settings.md.
  - `[low]` `[patch]` (blind) a forged timer with d <= 0 delivers an instant before Now() — deadline clamped to the forged now; the test asserts Reset(-1s) and NewTimer(-1h) deliver Now().
  - `[low]` `[reject]` (blind) Forged has no BlockUntil — no consumer exists yet; the service story can add it with its loop.
  - `[low]` `[reject]` (blind) LogValue prints MQTT fields a command did not load — debug-only cosmetic noise.
  - `[low]` `[reject]` (blind) zone file read errors other than not-exist untested; dangling symlink message — rare, and every such path still refuses to start.
  - `[medium]` `[patch]` (verification-gap) check path override unasserted — same root cause and fix as the second row.
  - `[medium]` `[patch]` (verification-gap) the time/tzdata embedding is unverified — added TestBinaryEmbedsTZData (`go list -deps` on the binary package, skipped without `go`).
  - `[low]` `[patch]` (verification-gap) the TestForgedFiresInDeadlineOrder comment overstates what it proves — comment reworded to what is asserted.
  - `[medium]` `[patch]` (edge-case) `check ""` passes with an empty ConfigPath — same fix as the first row.
  - `[low]` `[reject]` (edge-case) arguments starting with `-` cannot be passed — same reasoning as the `--help` row.
  - `[low]` `[reject]` (edge-case) `help` exits 0 when the stdout write fails — rare, and handling it adds branches to every writer.
  - `[low]` `[patch]` (edge-case) absolute-path TZ refused — same README fix as the blind TZ row.
  - `[low]` `[reject]` (edge-case) whitespace-only host or client id accepted — fails loudly at connect time; same reasoning as the trim row.
  - `[low]` `[reject]` (edge-case) zoneinfo/posix/ or right/ links keep the prefix in the name — rare layouts; the zone itself loads correctly.
  - `[low]` `[patch]` (edge-case) negative forged duration delivers a past instant — same clamp fix as the blind row.
  - `[low]` `[reject]` (intent) CLI tests run in-process, not on the binary — the binary surface is checked by the Verification commands (no argument exits 0, unknown command exits 2).
  - `[false]` `[reject]` (intent) the effective zone is not logged at startup — this story has no service startup; AD-10 startup lands with `run` in story 8.
  - `[false]` `[reject]` (intent) the dry-run default client id warning is absent — it is a startup warning of `run`, which story 8 implements.
  - `[low]` `[reject]` (intent) coordinates refused out of range or one-sided, beyond the spec list — both would break sun_below_horizon anyway; loud and documented.
  - `[low]` `[reject]` (intent) empty variables treated as unset — documented, and it avoids the silent UTC fallback AD-11 forbids.
  - `[low]` `[patch]` (intent) TZ forms beyond IANA names refused — same README fix as the blind TZ row.
  - `[low]` `[patch]` (intent) the `Local` fallback is undocumented — same README fix as the blind `Local` row.
  - `[false]` `[reject]` (intent) nothing committed yet — the commit happens at finalization, after review.
  - `[false]` `[reject]` (intent) small additions (version in the banner, `help x` usage error, flag refusal) — none contradicts the intent or adds a command.

## Design Notes

Empty `TZ` is treated as unset: Go reads it as UTC, which is exactly the silent fallback AD-11 forbids. `/etc/localtime` is read directly instead of trusting `time.Local`, because `time.Local` silently becomes UTC when zone data is missing or invalid.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go test ./...'` -- expected: no gofmt output, vet and tests pass.
- `ssh root@go 'cd /workspace/code && CGO_ENABLED=0 go build -o /tmp/e2m ./cmd/events2mqtt && /tmp/e2m; echo $?; /tmp/e2m nope; echo $?'` -- expected: usage + 0, then error + 2.
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no findings.

## Auto Run Result

Status: done

**Summary:** Bootstrapped the Go module under `code/` (`go 1.26.0`, stdlib only), the `events2mqtt` CLI dispatcher (help, usage, arity checks, exit codes 0/1/2), `internal/config` (the only env reader, AD-11 zone resolution, per-command needs, all errors at once, password redaction, embedded tzdata), `internal/logger` (slog text, UTC, component) and `internal/clock` (real and forged). `run`, `check`, `status` and `explain` validate arguments and settings, then exit 1 with "not implemented yet". The README gained a Usage section.

**Files:**
- `code/go.mod` -- module declaration.
- `code/cmd/events2mqtt/main.go`, `main_test.go` -- CLI dispatch, exit codes, settings wiring; tests for every CLI matrix row, the path override and the tzdata embedding.
- `code/internal/config/config.go`, `config_test.go` -- settings loading and zone resolution, table tests.
- `code/internal/logger/logger.go`, `logger_test.go` -- slog setup.
- `code/internal/clock/clock.go`, `clock_test.go` -- Clock, Timer, Real and Forged.
- `README.md` -- Usage: commands, exit codes, settings, time zone resolution.

**Review:** 31 findings. Patched: 5 medium rows in 3 entries (empty-argument refusal, path override test, tzdata embedding test) and 7 low rows (forged negative-duration clamp, test comment, README notes on TZ and `Local`). Deferred: none. Rejected: 6 false and 13 low, each with its reason in the triage log.

**Follow-up review recommended:** true. Two or more medium entries were patched on a first pass (patched: high 0, medium 3 entries, low 4 entries). Named unverified risk: the post-review patches were not reviewed again; in particular TestBinaryEmbedsTZData shells out to `go list` and skips silently where `go` is not on PATH, so the tzdata guard may not run in every CI environment.

**Verification:** on the go container, `gofmt -l .` prints nothing; `go vet ./...` passes; `go test -count=1 ./...` passes (4 packages); the `CGO_ENABLED=0` binary prints usage and exits 0 with no argument, and exits 2 on an unknown command; staticcheck v0.8.2 reports nothing; the env grep matches only `code/internal/config/config.go:61`.

**Residual risks:** the effective-zone startup log and the dry-run client-id warning belong to the `run` story (8); the README says only `help` works so far and must be updated as commands land.
