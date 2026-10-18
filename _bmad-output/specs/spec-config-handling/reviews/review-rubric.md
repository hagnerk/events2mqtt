# Review — ARCHITECTURE-SPINE.md (events2mqtt) against the good-spine rubric

- **Reviewed:** `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` (status: draft, 2026-10-18)
- **Against:** `SPEC.md` + companions, `.architecture.memlog.md`, reference repo `github.com/hagnerk/mqtt2bdd` (go.mod, `release.yml`, `internal/logger`, `test/run-integration-tests.sh`, tree), module proxy metadata for the pinned dependencies.
- **Verdict:** **Revise before handing off to epics/stories.** The structure is strong: the functional core / imperative shell paradigm, the single-owner loop, the deadline side channel, the trace reused by three views and the persistence rules are well chosen and mostly enforceable. But one AD has an ordering bug (AD-3), one is underspecified in a way that changes behavior (AD-7), the pinned stack cannot build as written, the MQTT adapter contract is missing, and the spine contradicts its own driving spec in several places without recording the amendments.

Severity scale: **High** = two units will diverge, or the build / acceptance breaks as written. **Medium** = a real divergence point that is likely to be hit. **Low** = tidy-up or a narrow ambiguity.

---

## 1. Summary by checklist item

| Checklist item | Result | Main findings |
| --- | --- | --- |
| Fixes the real divergence points, misses none | Partial | MQTT adapter contract (H5), zone/coordinate flow into `Compiled` (M2), latch `when` vs derived values (M3), trace content (M8) |
| Every Rule is enforceable and prevents its divergence | Partial | AD-3 order (H1), AD-7 semantics (H2), AD-8 observed loop (M4), AD-12 trigger (M1) |
| Nothing under Deferred lets units diverge | Mostly yes | Multi-field payloads leaves the v1 long form `{state: ON}` open (L3) |
| Ratifies the brownfield conventions | Mostly yes | Go directive vs dependencies (H4), integration-test harness differs from the reference (M5), logger injection (M7), LICENSE / `event` attribute (L4) |
| Covers the capabilities (CAP-9 removed) | Yes, with gaps | CAP-7 DST bound refusal needs the zone at load (M2); CAP-6 "no change publishes nothing" weakened by AD-8 (M4) |
| Every owned dimension decided / deferred / open | Partial | No Open Questions section; operational envelope gaps (M6) |
| Mermaid valid; decisions not rationale; seed minimal | Yes | Dependency diagram is incomplete (M7); seed is missing LICENSE and the integration harness (L4) |

---

## 2. Findings

### H1 — AD-3 applies the message before `reset_after` expiry (High)

**Problem.** Step 1 applies the message and fires latch events, and step 2 then expires latches whose `reset_after` has elapsed. If a press arrives after the reset instant but before the deadline Step has run, the press is applied to the stale value. Example: `kitchen_a` is `on`, `reset_after: 3h` elapsed 2 s ago, then a press arrives. Expected: reset to `off`, then the press gives `on`. Actual: the press gives `off`, and step 2 does not expire it because it just transitioned. This is not a corner case. When the timer channel and the MQTT channel are both ready, Go's `select` picks one at random. After a restart, retained or queued messages can also be processed before any deadline trigger. So the same input sequence can give two different results, which is exactly the divergence AD-3 says it prevents. CAP-11's "a latch whose `reset_after` elapsed during the downtime comes back reset" is also at the mercy of which trigger the loop processes first.

**Fix.** Reorder AD-3: (1) expire every latch whose `reset_after` elapsed at or before `now`; (2) apply the message; then derived, outputs, publications, deadline. State explicitly that the result of a `Step` depends only on `(compiled, state, now, trigger)` and never on which channel woke the loop. Add a scenario for "press arriving after `reset_after` but before the deadline wake-up".

### H2 — AD-7 "unknown" semantics are both underspecified and harmful as written (High)

**Problem.** "Any other expression reading it evaluates to *unknown*" leaves open:
- `any(a, b, c)` when `a` is unknown and `b` is true;
- `x || true`, `x && false`, `not x`;
- `x in [...]`;
- comparisons.

Read literally (strict propagation), one TRV that has never reported makes `heat_demand` unknown, and the boiler stays on `default: OFF` even though another valve is calling for heat. With Kleene logic, `any(unknown, true)` is true. Two builders will choose differently. The implementation mechanism is also open: expr-lang has no native unknown, so one builder may use `nil` plus a recovered evaluation error, and another a wrapper type that breaks the `expr.Operator` overloads of AD-5. The AD is tagged `[ASSUMPTION]` but is not listed anywhere as an open question.

**Fix.** Decide and write down a truth table:
- **Logic:** Kleene three-valued logic for `&&`, `||`, `not`, `any`, `all`;
- **Other operators:** unknown for comparisons, arithmetic and `in`;
- **Results:** a policy matches only on `true`, and a latch `when` that is unknown does not match;
- **Mechanism:** fix one implementation technique (for example, an engine-level `Unknown` sentinel checked by custom `any`/`all` functions and operator overloads, with plain `&&`/`||` rewritten or forbidden on possibly-unknown operands).

Until the user confirms, move it to an Open Questions section. Add a scenario: one valve never seen, another at `heat`, so the boiler is ON.

### H3 — The spine contradicts its driving spec without recording amendments (High)

**Problem.** Downstream story writers read SPEC.md as the "canonical contract". As it stands, the spine overrides the SPEC in these places:

| Spine | SPEC / companion text it contradicts |
| --- | --- |
| AD-5 `since(name, value)` replaces `since_true` / `since_true_any` | CAP-7 success criterion and CAP-11; the function table in `configuration-model.md`; `reference-installation.md` (`home_presence` uses `since_true_any`); `known-behaviors.md` |
| AD-11 system-zone fallback when `EVENTS2MQTT_TIMEZONE` is unset | Constraint "never the container's TZ"; `runtime-settings.md` "required; never an implicit UTC" |
| AD-13/AD-14: no `test` command, no `scenarios:` | CAP-9 (fine, `binds` drops it), but the Success signal still says "`events2mqtt test` passes on `doc/example.yml`", `configuration-model.md` still documents `scenarios:`, and `reference-installation.md` says `doc/example.yml` holds the test scenarios |
| AD-6 strict decoding refuses unknown keys | Any `doc/example.yml` built from the current spec, which contains `scenarios:`, refuses to load |

The memlog records each change as "spec change to propagate". The spine does not, so a story built from SPEC.md will implement `since_true` and a required time zone.

**Fix.** Either update SPEC.md and its companions before the hand-off (preferred: one commit, "propagate architecture decisions to the spec"), or add a "Spec amendments" section to the spine that lists each superseded clause and its replacement, and state in the frontmatter that the spine prevails where they differ.

### H4 — The pinned stack cannot build as written (High)

**Problem.**
- **Go directive:** `github.com/eclipse/paho.mqtt.golang v1.5.1` declares `go 1.24.0` in its go.mod (checked on proxy.golang.org). `go mod tidy` therefore raises the module's directive to at least 1.24.0, so the stack table's "`go.mod` directive `go 1.23`" cannot hold. mqtt2bdd stays on `go 1.23` because it uses paho **v1.5.0** (`go 1.20`).
- **Staticcheck:** `honnef.co/go/tools v0.8.2` declares `go 1.26.0`. The reference workflow uses `setup-go` with `go-version-file: go.mod`, which since v6 sets `GOTOOLCHAIN=local` (the workflow's own comment says so). That installs the go.mod version (1.23 or 1.24), and `go install staticcheck@v0.8.2` then fails. The release gate in AD-15 breaks on the first tag.

**Fix.** Pick one option and record it in the Stack table:
- (a) keep `go 1.23` and pin paho v1.5.0 plus a staticcheck release that builds with Go 1.23 (as mqtt2bdd does with v0.6.1);
- (b) set the directive to `go 1.24.0` (the SPEC allows "1.23 or later") and, in CI, install the toolchain explicitly (`go-version: 1.27.x`) instead of from go.mod, or set `toolchain go1.27.2` in go.mod.

Also note that `go-version-file` must point at `code/go.mod`, and every Go step needs `working-directory: code`.

### H5 — The MQTT adapter contract is not fixed (High)

**Problem.** `internal/mqtt` and `internal/engine` are built by different stories, and nothing fixes:
- **Publishing:** the QoS and the **retain flag**. Retained `<device>/set` messages are re-applied by Zigbee2MQTT on its restart, which is a correctness hazard for the boiler.
- **Session:** clean session or persistent session, which decides whether messages sent during an outage are delivered after reconnect. That interacts with AD-10 "inputs keep their values".
- **Subscriptions:** one per distinct topic, or a wildcard.
- **Payload decoding:** where the JSON is decoded (adapter or engine), the trigger's payload type (`[]byte` vs decoded map), and how non-JSON or nested fields are handled.
- **First connection:** what happens when the broker is unreachable at startup (retry forever with backoff, or exit non-zero for the service manager to restart).
- **Availability:** whether a Last Will / availability topic is published (an observability decision; deferring it is fine, but say so).

**Fix.** Add an AD "MQTT adapter contract". Suggested content:
- **Publish:** QoS 1, `retain=false`.
- **Session:** clean session `true` (state is restored from the file, and the reconnect republishes everything).
- **Subscriptions:** one subscription per distinct input/event topic, at QoS 1.
- **Messages:** the adapter forwards `(topic, payload []byte, received_at)` unchanged, and the engine decodes the JSON and extracts the field (top-level keys only in v1).
- **First connection:** retried with the same backoff as a reconnect, never fatal.
- **Last Will:** deferred.

### M1 — `status`/`explain` call `Step` with an undefined trigger and the wrong clock for acceptance (Medium)

**Problem.**
- **Trigger:** AD-1/AD-12 say both commands call `Step` at `Clock.Now()`, but the trigger kinds are message, deadline and reconnect. A reconnect trigger marks every output for publication. A deadline trigger is semantically wrong but harmless. Two builders will pick differently. It is also unclear whether "current" in the `explain` header is the commanded state before the `Step` or after it.
- **Acceptance:** the SPEC success signal requires "`events2mqtt explain boiler` names `night-cutoff`" in the forged-clock end-to-end test. With the binary using the real clock and "no test-only clock option", explain evaluated at real wall time will not show the 23:00 decision.

**Fix.**
- **Trigger:** add an explicit `Inspect` trigger (no message, no publication due, nothing saved), or state "deadline trigger, publications ignored".
- **Header:** "current" is the commanded state read from the file, before the `Step`.
- **Entry points:** make `explain`/`status` library functions (for example in `internal/service` or a small `internal/inspect`) that take `(compiled, state, clock)`. `cmd` wires the real clock, and the e2e test calls them in-process with the forged clock.

### M2 — Zone and coordinates are needed at load time, but their flow is not fixed (Medium)

**Problem.**
- **Load-time checks:** `rules` must refuse a `time_between` bound inside a DST transition hour (SPEC constraint) and refuse `sun_below_horizon` without coordinates (`runtime-settings.md`). Both need the zone and the coordinates at load time.
- **Evaluation:** the engine needs them too. AD-1 forbids the engine to import other `internal/` packages, and `Step` takes no location argument.
- **Undecided:** nothing says whether they are part of `engine.Compiled`, passed to `rules.Load`, or read inside `rules`. It is also unclear whether `check [path]` reads `EVENTS2MQTT_TIMEZONE`/coordinates from the environment (AD-13 says `check` "validates the rules only").

**Fix.**
- **Load:** `rules.Load(path, rules.Env{Location, Coordinates*})` embeds them in `engine.Compiled`.
- **`check`:** reads the same three variables through `internal/config`, and fails the same way `run` does.
- **AD-6:** list the DST-bound and coordinates checks explicitly among the load-time refusals.

### M3 — Evaluation order inside steps 1 and 3 still leaves divergence (Medium)

**Problem.**
- **Latch `when`:** it can read more than `state_age`, since the SPEC says "an optional `when`". It may read inputs updated by the same message and derived states, which are only evaluated at step 3. "Evaluated on the pre-transition state" does not say whether inputs are taken before or after the message, or whether derived values come from the previous `Step` or are recomputed.
- **`since()` tracking:** step 3 "evaluates derived states in topological order and updates `since()` tracking". If derived `B` reads `since(A, true)` and `A` is a derived state evaluated earlier in the same pass, it is unclear whether `B` sees `A`'s transition from this pass.
- **`since` dependencies:** it is unclear whether `since(x, …)` references count as edges for the topological sort and for cycle detection.

**Fix.** State these rules:
- **Latch `when`:** sees inputs *after* the message is applied, and derived states recomputed on those inputs. Simplest alternative: restrict `when` to `state_age`, inputs and other latches, and forbid derived states there.
- **Tracking:** `since()` tracking for an item is updated immediately after that item's value is computed at `now`, and before any later item reads it.
- **Sorting:** `since(x, …)` is a dependency edge on `x` for the topological sort and for cycle detection.

### M4 — AD-8 re-publishes on every Step while an `observed` device disagrees (Medium)

**Problem.** "A publication is due when the observed state is known and differs from the desired state" applies to every `Step`. If the boiler relay is offline (its last report was `OFF` while ON is commanded), every TRV temperature report, which comes every few seconds per valve, re-publishes `{"state":"ON"}`. The same happens in the window between a publish and the relay's confirmation. This contradicts CAP-6 "re-evaluating with no change publishes nothing" and spams the broker.

**Fix.** Re-assert against a divergent observed state only when the observed input itself changed in this `Step`, or on (re)connect. Optionally add a bounded retry deadline for each output (for example, one re-assert after N seconds), which is reported through AD-4. Record the choice in AD-8.

### M5 — The integration-test harness diverges from the reference and has no CI broker (Medium)

**Problem.** AD-14/AD-15 run the end-to-end test "against the `infra/dev` Mosquitto" and make integration tests a release gate. On GitHub Actions there is no `infra/dev` stack. mqtt2bdd solves this with `test/docker-compose.yml` plus `test/run-integration-tests.sh` (own stack, health wait, teardown), and it keeps its integration tests in `cmd/mqtt2bdd/*_integration_test.go`. The spine also does not say how the test finds the broker. Reading an environment variable from test code breaks AD-13's "only `internal/config` calls `os.Getenv`" unless test code is exempt.

**Fix.** Ratify the reference harness:
- **Files:** `code/test/docker-compose.yml` (Mosquitto only) and `code/test/run-integration-tests.sh`, used both locally and in CI.
- **Broker address:** the e2e test gets it from `internal/config` (`EVENTS2MQTT_MQTT_HOST`/`PORT`), or AD-13 explicitly exempts `_test.go` files.
- **`infra/dev`:** remains the developer stack and is not used by CI.

### M6 — Operational envelope gaps (Medium)

| Dimension | Gap | Suggested decision |
| --- | --- | --- |
| Concurrent instances | A dry-run instance next to production (the natural CAP-10 use) shares the default `EVENTS2MQTT_MQTT_CLIENT_ID=events2mqtt`, so the broker disconnects one, they reconnect, and both republish every output in a loop. The two instances can also point at one state file. | The dry-run instance must use a distinct client ID and state file. Document it in the README, and log a startup warning when dry-run uses the default client ID. |
| Exit codes | Not fixed for `run` refusals, `check` failures, unknown commands or a missing output in `explain`. | 0 on success, 1 on a validation or runtime error, 2 on usage errors. |
| Secrets | Nothing forbids logging `EVENTS2MQTT_MQTT_PASSWORD` (for example, a startup "settings" log line). | Add a rule: settings are never logged with the password value. |
| Log destination | Not stated (the reference `NewLogger` takes an `io.Writer`). | stderr or stdout, fixed once. |
| Other signals | SIGHUP terminates a Go process by default, without the AD-10 state write. | Handle SIGHUP like SIGTERM, or ignore it. Hot reload is deferred. |
| Invalid `EVENTS2MQTT_LOG_LEVEL` | The reference warns and defaults to INFO; `runtime-settings.md` does not list it among the refusals. | Ratify the reference behavior. |
| State-file write load | A write and fsync after every changed `Step`, so after every sensor report. | Acceptable at home scale; say so explicitly so nobody adds batching. |

### M7 — The dependency diagram does not match the logging convention or the tests (Medium)

**Problem.**
- **Logging:** the Logging convention lists `component` values `store`, `rules` and `mqtt`, and AD-9 makes the store emit drop warnings. The diagram, however, gives `logger` edges only to `cmd` and `service`, and the text says "nothing imports … an adapter except the layer above it". A builder cannot tell whether `store`, `rules` and `mqtt` import `internal/logger` or receive a `*slog.Logger`.
- **Tests:** `code/test/e2e` is missing, though it must import `service`, `mqtt`, `clock` and `scenario`.
- **Who prunes stale entries:** dropping stale state entries "on load" needs `Compiled`. It is unclear whether `store.Load(compiled)` does it or a separate engine function.

**Fix.**
- **Logging:** state "adapters receive a `*slog.Logger` already tagged with their `component`; only `cmd` imports `internal/logger`", and adjust the edges.
- **Tests:** add the e2e node and its edges.
- **Pruning:** assign it to one function, for example `engine.Restore(compiled, raw) (State, []Dropped)`, which keeps the logic pure and testable. `store` only decodes the file.

### M8 — Trace content: are policies after the decider evaluated? (Medium)

**Problem.** The SPEC's `explain` example shows `(not evaluated)` for policy 2 and `(not evaluated, true)` for policy 3. That is self-contradictory: either a policy is evaluated for display or it is not. AD-12 says there is one formatter, but not what the trace contains. AD-4 already allows later policies not to report deadlines, which implies they may still be evaluated. Builders of the engine trace and of the formatter will diverge.

**Fix.** Decide one option:
- (a) policies after the decider are not evaluated, and the trace shows `(not evaluated)`;
- (b) they are evaluated for display only, their deadlines are ignored, and the trace shows `(not evaluated, would be true)`.

Fix the SPEC example to match.

### L1 — `status` shows `changed_at` for derived states, which are not persisted (Low)

AD-13 says `status` lists every derived state "with its value and `changed_at`", but AD-9 persists `changed_at` only for inputs, latches and outputs. **Fix:** either persist derived `changed_at` too, or let `status` show derived states without `changed_at` (or derive it from a `since(d, value)` tracking entry when one exists).

### L2 — `conf.d/` file selection (Low)

**Problem.** Nothing says which files are read in `conf.d/`: `.yaml` and/or `.yml`, hidden files, editor backups (`heating.yaml~`), subdirectories.

**Fix.** Read only regular files matching `*.yaml` or `*.yml`, skip dotfiles, and do not recurse into subdirectories; an empty directory is an error.

### L3 — Deferred multi-field payloads leaves the v1 long form open (Low)

The SPEC says `state: ON` is shorthand for `{state: ON}`. One builder will accept the long form in v1 and another will reject it. **Fix:** in v1 the rules loader accepts only the scalar shorthand `ON`/`OFF` (or accepts `{state: ON}` and refuses any other key). Pick one.

### L4 — Brownfield and seed details (Low)

- **Packaging:** the reference packaging requires `LICENSE` and `README.md` in each archive and fails without them. It also produces a canonical name (`<name>_<version>_<platform>.tar.gz`) plus a "latest" alias. The seed has no `LICENSE`. Add it to the seed and ratify the archive naming.
- **Logging:** the reference attaches a stable `event` attribute to log records (`"event", "unknown_log_level"`). Either ratify it in the Logging convention or state that it is not adopted.
- **Module and tags:** with the module at `github.com/hagnerk/events2mqtt/code`, a `vX.Y.Z` tag does not version the module (Go expects `code/vX.Y.Z`), so `go install …@v1.0.0` will not resolve. State that the binary is distributed only through release archives and `go install` is unsupported, or use prefixed tags.
- **Workflow:** every Go step in the workflow needs `working-directory: code`.

### L5 — Smaller rule wording issues (Low)

- **AD-13 vs AD-11:** AD-13 says "every setting is an `EVENTS2MQTT_*` variable", while AD-11 reads `TZ`. Reword: "every *events2mqtt* setting is an `EVENTS2MQTT_*` variable; `internal/config` also inspects `TZ` and `/etc/localtime` for the zone fallback".
- **Input `changed_at`:** an input's `changed_at` can be the last value change or the last message received; the two give different `status` output. Decide "last value change".
- **AD-8 on (re)connect:** while a `min_on`/`min_off` hold is active, it is unclear whether the reconnect publishes the commanded state or the policy result. Decide "the commanded state".
- **AD-8 and the first start:** an output never commanded has no `changed_at`. Decide whether a hold applies to its first publication; suggested "no hold".
- **Derived types:** it is unclear whether a derived state may be a string or a number, which matters for `since(derived, value)` and the AD-5 typing rule. Decide "bool only in v1".
- **`state_age`:** its type (`Duration` vs `Elapsed`) is not given. Say it is a plain duration; it needs no deadline, because a latch `when` is evaluated only on events.

### L6 — No Open Questions section (Low, but a checklist item)

The rubric requires every owned dimension to be decided, deferred or open. The spine has no Open Questions section, and the one `[ASSUMPTION]` (AD-7) is not surfaced. **Fix:** add the section with AD-7 (until confirmed), the MQTT QoS/session choices if the user wants to weigh in, and the explain-trace choice (M8).

---

## 3. Checks that passed

- **Paradigm and AD-1/AD-2:** enforceable through package boundaries and a reviewable rule ("no mutex guards domain state", "engine imports no `internal/`"). Together they prevent divergent run/dry-run/explain/test paths.
- **AD-4 deadline side channel:** "early, never late" is a sound, testable correctness rule, and the short-circuit exemption is correct.
- **AD-5 `Elapsed` typing:** a load-time refusal makes the deadline guarantee structural instead of conventional.
- **AD-6:** strict decoding, one global namespace, all errors reported at once in one format. Good, and a builder can check it.
- **AD-9 persistence:** single writer, atomic replace, explicit stale-entry and corrupt-file policies.
- **AD-10:** one code path for first connect and reconnect, and a defined shutdown.
- **AD-15:** matches the reference `release.yml`: tag-only trigger, quality job gating build and release, four targets, checksums, `-s -w -X main.Version`.
- **Brownfield layout:** `cmd/events2mqtt/main.go`, `internal/{config,logger,mqtt}`, slog text with a `component` attribute and UTC record timestamps, `//go:build integration`, and the user's `code/` root are all ratified.
- **Capability map:** every CAP except CAP-9 is mapped to a package and an AD, and CAP-9 is correctly marked removed.
- **Deferred list:** apart from L3, every item is either a non-goal or sits behind an existing interface (`Store`, `Step`, `mqtt`/`config`), so deferring it cannot make units diverge. The periodic health log is correctly constrained ("must not trigger a `Step`").
- **Mermaid:** all three diagrams are syntactically valid by inspection (`<-->` needs Mermaid 9 or later; `[( … )]` is the cylinder shape; quoted edge labels are correct).
- **Decisions, not rationale:** each AD keeps rationale to one "Prevents" line. The seed is minimal and lists directories only.
