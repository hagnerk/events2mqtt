---
name: 'events2mqtt'
type: architecture-spine
purpose: build-substrate
altitude: feature
paradigm: 'functional core, imperative shell'
scope: 'The whole events2mqtt v1 engine: rule loading, evaluation, reconciliation, persistence, MQTT, CLI, tests, delivery'
status: final
created: '2026-10-18'
updated: '2026-12-30'
binds: [CAP-1, CAP-2, CAP-3, CAP-4, CAP-5, CAP-6, CAP-7, CAP-8, CAP-10, CAP-11, CAP-12, CAP-13, CAP-14]
sources:
  - SPEC.md
  - configuration-model.md
  - runtime-settings.md
  - stack.md
  - architecture-diagrams.md
  - known-behaviors.md
  - reference-installation.md
  - https://github.com/hagnerk/mqtt2bdd
companions:
  - .architecture.memlog.md
---

# Architecture Spine — events2mqtt

## Design Paradigm

**Functional core, imperative shell.** A pure `engine` computes; adapters around it do every I/O; one loop goroutine owns all mutable state and is the only caller that applies the engine's results.

```mermaid
flowchart LR
  subgraph shell[Imperative shell]
    CLI[cmd/events2mqtt] --> SVC[service loop]
    CFG[config: env] --> SVC
    RULES[rules: YAML to Compiled] --> SVC
    MQ[mqtt adapter] -- messages, reconnect --> SVC
    SVC -- publications --> MQ
    SVC <--> ST[store: JSON state file]
    CLK[clock] --> SVC
  end
  SVC -- "Step(compiled, state, now, trigger)" --> ENG
  ENG -- "new state, Result" --> SVC
  subgraph core[Functional core]
    ENG[engine: pure]
  end
```

Dependency direction (an arrow means "may import"). Only `cmd` imports `internal/logger`; every other package receives a `*slog.Logger` already tagged with its `component`.

```mermaid
flowchart TD
  cmd[cmd/events2mqtt] --> service
  cmd --> rules
  cmd --> config
  cmd --> logger
  cmd --> engine
  cmd --> store
  cmd --> clock
  cmd --> mqtt
  service --> engine
  service --> store
  service --> mqtt
  service --> clock
  rules --> engine
  store --> engine
  scenario[internal/scenario, test-only] --> engine
  scenario --> rules
  scenario --> clock
  engine --> libs[(expr-lang/expr, go-sunrise)]
```

## Invariants & Rules

### AD-1 — The engine is pure [ADOPTED]

- **Binds:** CAP-3–CAP-8, CAP-10, `internal/engine`
- **Prevents:** I/O, goroutines or wall-clock reads leaking into evaluation, and separate code paths for run, dry-run, status, explain and tests.
- **Rule:**
  - **Purity:** `internal/engine` performs no I/O, starts no goroutine, never calls `time.Now`, and imports no other `internal/` package.
  - **Entry point:** its single entry point is `Step(compiled, state, now, trigger) (State, Result)`. The result depends only on these four arguments.
  - **Triggers:** `Message`, `Deadline`, `Reconnect`, and `Inspect`. `Inspect` publishes nothing and saves nothing.
  - **Result:** the post-hold desired state of each output, the publications, `StateChanged`, the earliest deadline (or none), the evaluation trace, and the warnings.
  - **No second evaluator:** `run`, dry-run, `status`, `explain` and the scenario tests all call `Step`; none re-implements evaluation.

### AD-2 — One owner of mutable state [ADOPTED]

- **Binds:** `internal/service`, `internal/mqtt`, `internal/engine`
- **Prevents:** races and two mutation paths (an adapter updating an input or a latch on its own).
- **Rule:**
  - **Ownership:** the loop goroutine in `internal/service` is the only code that holds and replaces the `State`.
  - **Engine:** `Step` returns a new `State`, never mutates anything reachable from its input (enforced by a deep-equal test), and keeps no reference across calls.
  - **Other goroutines:** paho callbacks, signal handlers and timers only send onto the loop's channels.
  - **No locks:** no mutex guards domain state.

### AD-3 — Fixed order inside a Step

- **Binds:** CAP-2, CAP-4, CAP-5, CAP-6, `internal/engine`
- **Prevents:** two builders evaluating latches, derived states and outputs in different orders and getting different results for the same input.
- **Rule:** each `Step` runs, in order:
  1. **Latch expiry:** every latch whose `reset_after` has elapsed returns to its initial value. The new `changed_at` is the logical expiry instant (`changed_at + reset_after`), not `now`.
  2. **The message, for a `Message` trigger:**
     - update every input mapped to its topic and field;
     - fire every latch event it matches. Each latch takes at most one transition per message, the first match.
     
     A latch `when` may read `state_age`, inputs (after this message is applied) and latch values (before it). Reading a derived state in `when` is refused at load. A transition to the same value still counts: it resets `state_age` and `reset_after`.
  3. **Derived states**, in topological order. The `since()` tracking of each is updated right after it is evaluated, at `now`.
  4. **Outputs:** policies (first match wins, else `default`), then `min_duration` (AD-8).
  5. **Publications** (AD-8).
  6. **Earliest deadline** (AD-4).
  
  An input's `changed_at` moves only when its value changes. Outputs and publications are kept in declaration order: `conf.d/` files in lexical order, then position in the file.

### AD-4 — Deadlines go through a side channel, early never late

- **Binds:** CAP-7, `internal/engine`
- **Prevents:** functions returning (value, deadline) pairs that break `&&`, `not` and `any()`, a missed wake-up with no safety tick to catch it, and a busy loop.
- **Rule:**
  - **Collection:** `Step` creates a fresh evaluation context per call. The expr env is a map of the readable names plus a reserved `$ctx` entry that holds the context; no expression can write that name. Variable names are dynamic, so the env cannot be a struct, and expr does not resolve methods on a map: the time functions and the `Elapsed` comparison overloads are registered as a function table and receive the context as their first argument. They return plain values and call `report(t)`.
  - **Sources:** the comparison overloads report, and so do `min_duration` hold expiry, latch `reset_after` expiry and the `refresh` of a value output (its last publication + `refresh`, only while the output has a value to send).
  - **Minimum:** the context keeps only the minimum, and `Step` returns it; the loop never sees the context.
  - **Timing:** a reported deadline is strictly after `now`. It may be early, never late. `<=` reports the crossing instant + 1 ns, `time_between` is the range [start, end), and a hold lasts while `now < changed_at + d`, where `d` is the minimum duration of the commanded state.
  - **Skipped operands:** an operand skipped by short-circuit does not need to report.

### AD-5 — `since(name, value)` and the `Elapsed` type

- **Binds:** CAP-7, CAP-11, `internal/engine`, `internal/rules`
- **Prevents:** keying persisted history on expression text, and a duration whose crossing instant no one reports.
- **Rule:**
  - **Replaces:** `since` replaces `since_true` and `since_true_any`. The latter is written as a derived state `any(a, b, c)` plus `since(that_derived, true)`.
  - **Arguments:** the first must be the bare name of an input, derived state or latch. The second is a bool, or a string declared in that item's `values`; numbers are refused.
  - **Result:** an `Elapsed`, which is 0 while the item equals the value. Otherwise it is the time since the item last stopped equalling the value, or infinite if it was never seen.
  - **Allowed use:** `Elapsed` may only be an operand of `<`, `<=`, `>` or `>=` against a duration. These operators are overloaded through `expr.Operator` and report the crossing instant. Every other use is refused at load by a post-compile AST check.
  - **Tracking:** kept per (name, value) pair actually used in the configuration.

### AD-6 — Rules are compiled once into an immutable model

- **Binds:** CAP-1–CAP-5, CAP-7, `internal/rules`, `internal/engine`
- **Prevents:** the engine re-reading YAML, late discovery of configuration errors, ambiguous references, and two expr environments that disagree.
- **Rule:**
  - **Compilation:** `rules.Load(path, zone, coordinates)` turns YAML into `engine.Compiled`. It resolves references, checks types, compiles expressions through `engine.CompileExpr` and orders derived states; a cycle refuses to start. `rules` never builds expr options itself: `engine` exports the only env type, function table, operator overloads and AST checks.
  - **Immutability:** `engine.Compiled` is never mutated after load.
  - **Strict decoding:** each file is decoded strictly, and an unknown key (including `scenarios:`) refuses to start.
  - **Names:** a name is unique across the whole configuration and across kinds (input, derived, latch, output). `conf.d/` reads `*.yaml` and `*.yml` files in lexical order, and nothing may be redefined.
  - **Load-time refusals:** a `time_between` bound inside a DST transition hour of the zone, and `sun_below_horizon` without coordinates. A polar day or night returned by go-sunrise means no transition.
  - **Error reporting:** validation reports **all** errors at once, each as `file:line: item path: message`, both for `check` and for the refusal to start `run`.

### AD-7 — A never-seen input is `nil` [ADOPTED]

- **Binds:** CAP-2, CAP-3, CAP-5, CAP-8, `internal/engine`, `internal/rules`
- **Prevents:** one silent sensor disabling a whole `any()`, an expr runtime error on a missing value, and builders choosing different meanings for a never-seen input.
- **Rule:**
  - **Value:** an input with no message and nothing restored is `nil`. `since()` of it is infinite.
  - **Truth:** `nil` is false in a boolean context, and an ordered comparison (`<`, `<=`, `>`, `>=`) with `nil` is false. `==` and `!=` compare normally: `nil == "heat"` is false and `nil != "heat"` is true. Hence `any()` is true once one operand is true, and `all()` stays false until every operand is true.
  - **Explicit tests:** validation accepts `== nil` and `!= nil` on an input, so a derived state can opt into "value or nil".
  - **Implementation:** an expr patch exported by `engine`, so that no condition raises a runtime error on `nil`. Any other expr runtime error is a bug: it is logged, and the condition does not match.

### AD-8 — Reconciliation, holds and publication

- **Binds:** CAP-5, CAP-6, CAP-10, CAP-12, `internal/engine`
- **Prevents:** divergent rules for when to publish, publication storms against an offline device, holds that block the correction of a lost command, and a dry-run whose logs differ.
- **Rule:**
  - **Kinds:** a state output commands one of its declared states, by name; a value output (`OutputDef.Value` not empty) commands the number held by its input or derived state.
  - **States:** each output has a *commanded* state or number (the last one published, with `changed_at` and the instant of its last publication). A state output may also have an *observed* state through `observed`, which names a string or bool input. `rules` refuses a number: a device that rounds it would never match, and every report would send the command again. The report is compared with the value of the key of the commanded state named like the input's `field`. `rules` requires this key in every state, with the input's type, with values that are not all equal and, when the input declares `values`, that are all among them.
  - **Declared states:** `OutputDef.States` holds at least two names, each with its payload values, its encoded payload and its minimum duration (0 when it has none). `default` and the policies name one of them.
  - **Holds:** `min_duration` gives a minimum duration to states by name. A change of the commanded state is held while the commanded state has lasted less than its own minimum duration, measured from `changed_at`, whatever the requested state; at the end of the hold, the state requested at that instant applies. An output with no commanded state is never held. `Result.Desired` is always the post-hold state. A value output has no hold. `rules` accepts in `min_duration` only declared states with a duration greater than 0, and refuses it on a value output.
  - **When a state output publishes:**
    - the post-hold desired state differs from the commanded state;
    - or the observed input reported, in this `Step`, a value different from the one of the commanded state: the whole payload of the commanded state is published again, once per report. This re-assertion is not a change, so `min_duration` does not apply. A lost command and a manual press on the device are not told apart;
    - or on `Reconnect`, where every output publishes its post-hold desired state.
  - **When a value output publishes:**
    - the number differs from the commanded one (reason `changed`);
    - or on `Reconnect` (reason `reconnect`). Without a value then, the publication is owed (not persisted) and is made once when a value is available again, with reason `reconnect`, or `changed` if the number differs; an unchanged number moves neither `changed_at` nor `StateChanged`;
    - or `refresh` has elapsed since the last publication (reason `refresh`). The last publication instant is not persisted, so no refresh is due or reported before this process has published once.
    
    A `nil` or non-finite value publishes nothing on any trigger and keeps the commanded number; a non-finite one also gives a warning. A value that comes back with an overdue refresh is sent at that `Step`.
  - **Minimum `refresh`:** `rules` refuses less than 1 minute. It is longer than a full retry cycle (AD-17), so that a refresh never restarts the count before the final error.
  - **`changed_at`** moves only when the commanded value changes.
  - **Payload:** for a state output, the JSON object of the state, encoded once at load with its keys in alphabetical order, so `{state: ON}` is exactly `{"state":"ON"}`; for a value output, a JSON object with the single key `field` and the number, unrounded.
  - **Dry-run:** the engine and the in-memory state behave as if every publication were sent; only the MQTT adapter drops it.

### AD-9 — Persisted state

- **Binds:** CAP-11, `internal/store`, `internal/service`, `internal/engine`, `internal/scenario`
- **Prevents:** a half-written file read by `status` or `explain`, writes from several places, divergent pruning, two shapes for one file, and `engine` importing `store`.
- **Rule:**
  - **File and interface:** one JSON file at `EVENTS2MQTT_STATE_FILE`, behind a `Store` interface with load and save.
  - **Boundary:** `engine.Snapshot` is the only shape that crosses between `engine` and its callers for persisted state. It has no JSON tags and is keyed by name:
    - `Inputs`, `Latches` and `Outputs` map each name to an `Entry{Value any, ChangedAt time.Time}`. A value is a `bool`, a finite `float64` or a `string`, never `nil`; an output's value is the name of its commanded state (a `string`), or the commanded number (a `float64`) of a value output. Callers convert every number to `float64` before building a `Snapshot`; any other numeric type reaching `Restore` is a bug, not a pruned entry.
    - `Since` maps a `SinceKey{Name string, Value any}` to its instant, where `Value` is only a `bool` or a `string`.
    - **Never-seen items:** `Export` omits an item whose value is `nil`. An absent entry restores as `nil` with no warning.
    - `Derived` maps each derived state's name to its last value (a `bool`, finite `float64` or `string`), with no instant. `Restore` seeds the derived values from it, so the first `Step` sees a transition that happened during the downtime and records it at that `Step`'s instant. A missing entry stays unseeded, with no warning: the first `Step` evaluates it and records no transition.
    - **Not persisted:** every `State` field outside `Snapshot`, such as the AD-8 instant of an output's last publication and the delivery state of AD-17, restores as its zero value. The round-trip test asserts `Export(Restore(c, s))` equals `s`.
    - **Instants:** `Export` strips the monotonic reading (`Round(0)`), and `Restore` converts every instant to the configured zone (`In(zone)`). Instants are compared only with `Equal`, `Before`, `After` and `Sub`, never with `==` or as map keys.
    
    `engine.Export(State) Snapshot` produces it, and `engine.Restore` consumes it.
  - **Schema:** `internal/store` owns a versioned DTO, covered by a golden-file test, and maps it to and from `engine.Snapshot`; `engine.State` has no JSON tags. The file holds a `version` field plus, for every input, latch and output, its value (the name of the commanded state, or the number, for outputs) and `changed_at`, and every derived state's value, as a `derived` array of `{name, value}`. It also holds every `since()` instant as an array of `{name, value, at}` entries, where `value` stays a JSON boolean or string; `Restore` drops a pair whose value type does not match the item. Instants are written in RFC 3339 with the configured zone's offset.
  - **Writes:** only `run` writes, from the loop, when `Result.StateChanged` is true, through temp file + fsync + atomic rename. Dry-run, `check`, `status` and `explain` never write.
  - **Restore:** `engine.Restore(compiled, Snapshot) (State, []Warning)` is the only validator and pruner, used by `run`, `status`, `explain` and the scenario runner, which builds its `Snapshot` from `given`. `store` alone handles the `version` field and an unreadable file. It drops each entry that no longer matches (unknown name, undeclared latch value, changed input type, changed output kind, undeclared output state) with one warning each, and `run` saves right after restoring if anything was dropped. An unreadable or unknown-version file gives a warning and an empty start. Restored values have no age limit, and a latch whose `reset_after` elapsed during downtime expires on the first `Step` (AD-3).

### AD-10 — Startup, reconnection and shutdown

- **Binds:** CAP-1, CAP-11, CAP-12, `internal/service`, `internal/mqtt`
- **Prevents:** first connect and reconnect diverging, and a lost final state.
- **Rule:**
  - **Startup** runs in this order: read and validate settings, load and validate rules (refuse on error), restore the state, connect, subscribe, then a `Reconnect` Step.
  - **(Re)connect:** the first connect and every reconnect take the same path. Paho's `OnConnect` subscribes, then enqueues the `Reconnect` trigger. The loop processes no message of a connection before that connection's `Reconnect` `Step`, and nothing that a superseded connection reports, so a retained message never runs ahead of it. A topic that the broker refuses in its SUBACK (`0x80`) is a failed subscribe, which ends the service, as does any subscribe failure on the first connection. On a reconnection, a subscribe that gets no answer or times out closes that connection, and the adapter reconnects.
  - **During an outage:** inputs keep their values. Publications are dropped, with no offline queue; the next `Reconnect` restores the devices; a value output without a value then does so once its value is available (AD-8).
  - **On SIGTERM, SIGINT or SIGHUP:** finish the current `Step`, write the state, disconnect cleanly, exit 0. Nothing is published on stop.

### AD-11 — Time

- **Binds:** CAP-7, CAP-11, all packages
- **Prevents:** wall-clock reads that defeat the forged clock, and a silent fallback to UTC on an Alpine container without zone data.
- **Rule:**
  - **Domain time:** it comes only from a `Clock` interface (`Now` plus a timer), with a real and a forged implementation. Transport timing inside paho (keepalive, reconnect backoff, publish timeouts) stays real time.
  - **Zone resolution:** the zone is `EVENTS2MQTT_TIMEZONE` when set. Otherwise it is the system zone, but only when one is actually configured (`TZ` or `/etc/localtime`); with neither, startup is refused. The binary embeds `time/tzdata`.
  - **Display:** the effective zone is logged at startup and shown in the `status` and `explain` headers. Domain instants are RFC 3339 in that zone with its offset; log record timestamps are UTC.

### AD-12 — One trace, three views

- **Binds:** CAP-8, CAP-10, `internal/engine`, `cmd/events2mqtt`
- **Prevents:** `explain`, the change log and `status` computing or formatting decisions differently.
- **Rule:**
  - **Trace:** `engine.Trace` is the only trace type. `Step` evaluates every policy for the trace, marking the one that decides and any hold. A held decision shows the requested state (`held until T`), whether a policy or `default` decides. A state output is shown by the name of its state, in the trace, the change log and `status` alike. For a value output it carries the number, or `nil` when there is none, and the name of its source. `engine.FormatTrace` is the only formatter, matching the format in `configuration-model.md`, where "current" is the commanded state.
  - **Commands:** `status` and `explain <output>` are library functions taking a `Clock`. They restore the state file through `engine.Restore`, then run an `Inspect` Step.
  - **Log:** `run` logs the formatted trace of every output whose commanded state changed in a `Step`.
  - **`status` content:** every input, latch and output with its value and `changed_at`, plus the value of every derived state.

### AD-13 — Settings and CLI

- **Binds:** CAP-1, CAP-8, CAP-10, `internal/config`, `cmd/events2mqtt`
- **Prevents:** settings read from several places, inconsistent validation between commands, and starting the service by accident.
- **Rule:**
  - **Settings:** `internal/config` is the only code that calls `os.Getenv`, test code included. Every setting is an `EVENTS2MQTT_*` variable. `check`, `status` and `explain` apply the same validation as `run` for the settings they use: the zone always, the coordinates when the rules use `sun_below_horizon`.
  - **Commands:**
    - `events2mqtt` with no argument, or `help`, prints usage and never starts the service;
    - `run` starts the service;
    - `check [path]` validates the rules only;
    - `status` gives the overview (AD-12);
    - `explain <output>` shows one output.
  - **Arguments:** only `check` takes a path, which overrides `EVENTS2MQTT_CONFIG`.
  - **No scenarios:** there is no `test` command and no `scenarios:` key in rule files.

### AD-14 — Behavioral tests live in the code

- **Binds:** acceptance, `internal/scenario`, `code/test`
- **Prevents:** scenarios leaking into user configuration, a documented example that no longer works, and two scenario runners with different time semantics.
- **Rule:**
  - **Fixtures:** scenarios are YAML fixture files under `code/` testdata, never under `docs/`. Each fixture holds:
    - `settings` (`timezone`, optional `latitude` and `longitude`);
    - `config`, either a path relative to the fixture or an inline mapping;
    - `scenarios`, with the fields `name`, `at`, `given`, `events`, `expect` and `then`.
  - **Runner:** `go test` replays the fixtures through `internal/scenario`, which the binary never imports.
    - `given` becomes an `engine.Snapshot` passed to `engine.Restore`. Fixture timestamps without an offset are local times in the fixture's `timezone`, and fixture numbers are converted to `float64`. A plain value sets the item with `ChangedAt` at `at`. `{value, since}` means the item has held `value` since that instant: it sets `ChangedAt` (inputs and latches) and the `Since` entry of every other value tracked for that item, which is how a derived state's `since()` tracking is seeded.
    - A `Reconnect` Step runs at `at`.
    - Each `then` step first advances the forged clock deadline by deadline, running a `Deadline` Step at each. It then turns `set` into synthetic messages on each input's topic and field, and plays `events` in order, each as a `Message` Step.
    - `expect` compares the commanded state after the last Step.
  - **Reference fixture:** it points at `docs/functional/example.yml` and covers every behavior in `reference-installation.md`. The change that introduces strict decoding or `since()` migrates `docs/functional/example.yml` and moves its scenarios into this fixture.
  - **End-to-end test:** it sits in `code/test/e2e` behind `//go:build integration`. It runs the engine in-process with the forged clock against Mosquitto and feeds it simulated Zigbee2MQTT messages. It finds the broker through `internal/config`.
  - **Harness:** ratified from mqtt2bdd: `code/test/docker-compose.yml` (Mosquitto) and `code/test/run-integration-tests.sh`, used both locally and in CI. `infra/dev` remains the developer stack.
  - **Binary:** the production binary has no test-only clock option.

### AD-15 — Delivery and release [ADOPTED]

- **Binds:** delivery, CI
- **Prevents:** a build that differs from the released binary, a release published past failing gates or with a known reachable vulnerability, and a published release that becomes vulnerable without anyone knowing.
- **Rule:**
  - **Binary:** delivery is a statically linked binary (`CGO_ENABLED=0`, `-ldflags "-s -w -X main.Version=…"`), installed by dropping it into a Proxmox Alpine LXC. No Docker image is shipped, and `go install` is unsupported, since the module lives in `code/`.
  - **Workflow:** a tag-triggered GitHub Actions workflow, modelled on mqtt2bdd, runs the following gates, any failure blocking the release:
    - gofmt, `go vet` and staticcheck;
    - generation of the third-party license notices (`code/build/third-party-licenses.sh`) for the four released platforms;
    - unit tests and scenario tests, with `-race`;
    - the integration script, with `-race`.
    
    The gates live in their own workflow (`gates.yml`), which also runs on every pull request.
    
    A tag also has its source checked for known vulnerabilities, in a job of the release workflow that the publication needs. This check is not a gate: pull requests are not checked, so that an advisory never blocks an unrelated change.
    
    The release workflow then publishes `linux_amd64`, `linux_arm64`, `linux_armv7` and `darwin_arm64` archives with `checksums.txt`. Each archive holds the binary, `README.md`, `LICENSE` (MIT, from version 2.0.0 on) and a `THIRD_PARTY_LICENSES` file generated from the modules linked into that binary, which is not committed. A tag with a pre-release suffix (`vX.Y.Z-<suffix>`) is published as a GitHub pre-release. The notes of a full release start with a sentence saying that only the latest minor version is supported, with a link to `SECURITY.md` on `master`.
  - **Vulnerability scan:** `code/build/scan-vulnerabilities.sh` runs a pinned version of `govulncheck` on the source of the program, for the four released platforms, with the Go version of the build. It reports the vulnerabilities that the code can reach, and tells them apart from a failure of the scan, which is never taken for a clean result. It knows nothing about GitHub; the scripts that manage the issues are separate.
  - **Daily scan:** `vulncheck.yml` runs every day, and on demand, on the latest full release, with the Go version read from its published binaries. It reports in one issue per minor version, labelled `01-to_plan`: it rewrites only its own section of it and counts only the issues opened by the workflow. A manual run on a branch opens no issue. When the last commit on `master` is older than 45 days, it opens a reminder issue, since GitHub disables the schedule after 60 days without activity.

### AD-16 — User documentation ships with the behavior

- **Binds:** all user-visible behavior, `docs/`, `README.md`
- **Prevents:** documentation that describes another version of the program.
- **Rule:**
  - **Where:** user documentation lives in `docs/` and `README.md`, in English. The README covers installation of the binary, the list of commands and the license, and links to `SECURITY.md`, the only source of the support policy and of the way to report a vulnerability. `docs/functional/` covers the details of each command (running a dry-run instance next to production included), the settings, the rule model and expression functions, the known behaviors, and `docs/functional/example.yml`. `docs/dev/` covers the development setup, the Git workflow, the tests, the releases and the design study.
  - **When:** a change to user-visible behavior updates that documentation in the same change.

### AD-17 — MQTT adapter contract

- **Binds:** CAP-2, CAP-4, CAP-12, `internal/mqtt`, `internal/engine`
- **Prevents:** replayed button presses, stale queued commands, a blocked loop, and decoding split between adapter and engine.
- **Rule:**
  - **Session:** QoS 1 for both subscriptions and commands, and commands are sent with `retain=false`. `CleanSession=true` and `ConnectRetry` set explicitly. paho's `AutoReconnect` is off: the adapter reconnects itself, with a fresh paho client for every connection and a backoff carried across connections: the first attempt after a loss is immediate, then 2 s doubling up to 10 min, reset only after a connection that reached `OnConnected` and stayed up at least 3 s. Because each connection has its own client, nothing (queued command, paho hand-off, stored publish, message ID) crosses from one connection to the next. On a connection loss, every command still queued is reported as not sent and dropped (AD-10). Each connection has a generation, passed to every `Handler` callback; the service ignores what a superseded generation reports. `Publish` refuses a command (`ErrNotConnected`) until the current connection has reached `OnConnected`.
  - **Publishing:** a publish never blocks the loop. The adapter never calls paho from the caller's goroutine: it puts the command on a bounded queue and returns at once. A single sender goroutine hands the commands to paho in order, each hand-off bounded by `WriteTimeout`, set to the publish timeout. paho also applies `WriteTimeout` as the socket write deadline of each PUBLISH, so a broker that stops reading for longer drops the connection, and the usual reconnection path follows (AD-10). The PUBACK or the failure comes back to the loop as an event. A full queue, or a hand-off that times out, is a failed attempt; a command whose connection is gone by send time is dropped, as during an outage (AD-10). `internal/service` owns the delivery state of each output (not `engine`, not persisted). It resends an unacknowledged command on the loop timer with doubling backoff from 2 s, at most 5 attempts in all, then logs one error that names the output and its command topic. A new publication for the output (decision or value change, `observed` re-assertion, `Reconnect`, `refresh`) replaces the pending command and restarts the count. Retries never trigger a `Step`, are dropped during an outage (AD-10), never happen in dry-run, and never cross a reconnection: a waiting delivery whose last attempt belongs to an earlier connection generation is dropped, not resent, and the `Reconnect` Step republishes.
  - **Incoming messages:** the adapter forwards each message unchanged as (topic, payload, retained); the engine decodes the JSON. `field` is a top-level key.
  - **Retained messages:** they update inputs but never fire latch events.
  - **Mismatches:** for an input, a missing field, a wrong type, a non-finite number or an undeclared value logs a warning and the last value is kept. A message that matches no latch event is ignored silently, and `equals` compares a JSON string.

### AD-18 — Operations envelope

- **Binds:** `cmd/events2mqtt`, `internal/config`, `internal/service`
- **Prevents:** scripts that cannot tell failures apart, leaked secrets, and two instances fighting over one identity.
- **Rule:**
  - **Exit codes:** 0 on success, 1 on a validation or runtime error, 2 on a usage error.
  - **Output streams:** logs go to stderr, command output to stdout.
  - **Secrets:** the MQTT password is never logged.
  - **Log level:** an invalid `EVENTS2MQTT_LOG_LEVEL` refuses to start.
  - **Dry-run:** it logs a warning at startup when it uses the default client id.
  - **State writes:** one write per changed `Step` is accepted at home scale, so writes are not batched.

## Consistency Conventions

| Concern | Convention |
| --- | --- |
| Language | English everywhere: identifiers, comments, logs, errors, docs, commit messages (CLAUDE.md). |
| Naming | Binary, CLI and module name `events2mqtt` only. Package for env settings: `config`. Package for the YAML rule model: `rules`. Rule identifiers in examples are `snake_case`, policy names `kebab-case`. |
| Errors | Wrapped with `%w` and context. Configuration errors use `file:line: item path: message`. Never a panic for an operator mistake. |
| Logging | `log/slog` text handler on stderr, a `component` attribute (`main`, `service`, `mqtt`, `store`, `rules`), UTC record timestamps. A warning for an ignored message or a dropped state entry names the item. |
| Data formats | Domain instants in RFC 3339 with the configured zone's offset. Durations in Go syntax (`30m`, `1s`). |
| Tests | Unit tests next to the code (`_test.go`). Scenario fixtures in `code/` testdata. Integration and end-to-end tests behind `//go:build integration`. |

## Stack

| Name | Version |
| --- | --- |
| Go toolchain | 1.27.5 (`toolchain` line of `go.mod`) |
| `go.mod` directive | `go 1.26.0` |
| `github.com/expr-lang/expr` | v1.17.8 |
| `github.com/eclipse/paho.mqtt.golang` | v1.5.1 (MQTT 3.1.1) |
| `go.yaml.in/yaml/v3` | v3.0.5 |
| `github.com/nathan-osman/go-sunrise` | v1.1.0 |
| staticcheck | v0.8.2 (2026.2.2) |
| Runtime target | Proxmox LXC, Alpine (latest) |
| Broker for dev and tests | Mosquitto |

## Structural Seed

```text
events2mqtt/
  README.md                 # installation, list of commands
  docs/
    functional/             # commands, settings, rule model, functions, known behaviors, example.yml
    dev/                    # setup, Git workflow, tests, releases, design study
  infra/dev/                # developer stack
  .github/workflows/        # gates.yml, release.yml, vulncheck.yml
  code/
    go.mod                  # module github.com/hagnerk/events2mqtt/code
    build/                  # license notices, vulnerability scan and its reports
    cmd/events2mqtt/        # main.go: CLI dispatch and wiring only
    internal/
      config/               # EVENTS2MQTT_* settings
      logger/               # slog setup
      clock/                # Clock interface, real and forged
      engine/               # pure core: Compiled, State, Step, Restore, expr env, Trace
      rules/                # YAML loading, conf.d merge, validation
      store/                # state-file DTO and atomic writes
      mqtt/                 # paho wrapper
      service/              # the loop: owns State, timers, signals
      scenario/             # test-support scenario runner
    test/
      docker-compose.yml    # Mosquitto for integration tests
      run-integration-tests.sh
      e2e/                  # //go:build integration
```

```mermaid
sequenceDiagram
  participant M as mqtt (paho goroutine)
  participant L as service loop
  participant E as engine
  participant S as store
  M->>L: message or Reconnect trigger
  L->>E: Step(compiled, state, clock.Now(), trigger)
  E-->>L: new state, Result
  L->>M: publications (dropped in dry-run or while disconnected)
  L->>S: save when StateChanged (never in dry-run)
  L->>L: reset timer to Result deadline
```

## Capability → Architecture Map

| Capability / Area | Lives in | Governed by |
| --- | --- | --- |
| CAP-1 YAML file or `conf.d/` | `rules` | AD-6, AD-13 |
| CAP-2 typed inputs | `rules`, `engine`, `mqtt` | AD-3, AD-6, AD-7, AD-17 |
| CAP-3 derived states | `engine` | AD-3, AD-6, AD-7 |
| CAP-4 latches | `engine` | AD-3, AD-4, AD-17 |
| CAP-5 outputs, policies, `min_duration` | `engine` | AD-3, AD-8 |
| CAP-6 continuous reconciliation, `observed` | `engine`, `service` | AD-1, AD-2, AD-8, AD-17 |
| CAP-7 time functions and deadlines | `engine`, `clock` | AD-4, AD-5, AD-11 |
| CAP-8 `explain` and the change trace | `engine`, `cmd` | AD-12 |
| CAP-9 | removed | AD-13, AD-14 |
| CAP-10 dry-run | `service`, `mqtt` | AD-8, AD-9, AD-18 |
| CAP-11 persistence | `store`, `engine`, `service` | AD-9, AD-10 |
| CAP-12 reconnection | `mqtt`, `service` | AD-10, AD-17 |
| Acceptance | `scenario`, `code/test` | AD-14 |
| Delivery, docs, operations | CI, `docs/`, README | AD-15, AD-16, AD-18 |

## Spec Amendments

This spine changes the spec package. These files must be updated so that the spec and the spine do not diverge:

- **SPEC.md:**
  - CAP-9 is removed, and the success signal becomes `go test` on the reference fixture.
  - CAP-7 uses `since(name, value)`.
  - The time zone constraint becomes the AD-11 resolution.
  - `go.mod` declares `go 1.26.0`.
- **configuration-model.md:** `since` replaces `since_true` and `since_true_any`; the `scenarios` section moves to the test fixtures; a never-seen input is `nil` (AD-7); the latch `when` scope follows AD-3.
- **runtime-settings.md:** `EVENTS2MQTT_TIMEZONE` is optional, falling back to the system zone (AD-11).
- **stack.md and architecture-diagrams.md:** `go 1.26.0`, and the `Step` contract instead of `Reconcile`.
- **known-behaviors.md:** `not x` and `!=` on a never-seen (`nil`) input are true.
- **reference-installation.md:** `home_presence` is written with `any()` plus `since()`, and scenarios are verified by `go test`.
- **docs/functional/example.yml and docs/dev/preliminary_study.md:** aligned with the above. The example's scenarios move to the reference fixture (AD-14).

## Deferred

- **TLS to the broker:** out of v1 per SPEC; it would only touch `mqtt` and `config`.
- **Boiler fail-safe and an MQTT Last Will:** accepted risk in `known-behaviors.md`.
- **SQLite or a value history:** only if the item count or a history need grows; it would sit behind the `Store` interface.
- **Computed and nested payload values** in the state of an output, and nested `field` paths: not provided. Refusing lists and objects in a payload leaves room for computed values.
- **Dependency graph** for incremental evaluation: only as an optimization, behind `Step`.
- **Hot reload of rules:** v1 reloads only on restart.
- **Periodic health log line** (as in mqtt2bdd): no requirement yet. If it is added, it must not trigger a `Step`.
- **Service manager integration** (OpenRC on Alpine): the operator's stack, outside the repository.
