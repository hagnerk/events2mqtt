# Reconciliation Review: Spec Package vs Architecture Spine

- **Spine:** `ARCHITECTURE-SPINE.md` (draft, 2026-10-18)
- **Decision log:** `.architecture.memlog.md`
- **Inputs checked:** `SPEC.md`, `configuration-model.md`, `runtime-settings.md`, `stack.md`, `architecture-diagrams.md`, `known-behaviors.md`, `reference-installation.md`, `doc/example.yml`
- **Date:** 2026-10-18

## Verdict

**Mostly faithful, with five gaps that need fixing before build.** The spine carries the core contract: desired-state reconciliation, first match wins, the pure engine, deadlines through a side channel, persistence, reconnection, dry-run, a single loop that owns state, and the English-only and naming rules. Two gaps are blocking. As the spine is written today, the reference scenarios in `doc/example.yml` would fail even after the `since()` rewrite is propagated. The first cause is how AD-7 propagates *unknown*. The second is that the spine never says how `since()` on a derived state gets its starting history. Three more gaps drop explicit SPEC or companion requirements: refusing a `time_between` bound inside a DST hour, validating runtime settings and checking them against the rules, and the time zone and coordinates that scenario fixtures need. The other findings are smaller. Some behaviors are left ambiguous, and some quiet requirements are not restated.

---

## Part A — Requirements that did not land in the spine

Severity: **H** = contradicts or breaks an input requirement; **M** = an explicit requirement that is missing or ambiguous; **L** = a quiet requirement worth restating.

### A1 [H] AD-7 propagation of *unknown* breaks "one valve is enough" and frost protection

- **Source:** `reference-installation.md` ("`heat_demand` uses `any(...)` over the three valves, so one valve is enough"; `frost_risk` uses `any(...)`); `doc/example.yml` scenario "home empty for 30 minutes" (lines 234–244); SPEC CAP-5.
- **Problem:** AD-7 says that "any other expression reading it evaluates to *unknown*". Read strictly, `any(trv_living_room == "heat", trv_bedroom == "heat", trv_office == "heat")` is unknown as long as one valve has never reported, so `valve-demand` never matches. The scenario "home empty for 30 minutes" sets only `trv_living_room: heat`, expects `boiler: ON`, and would fail. `frost_risk` has the same problem: one silent valve disables frost protection, which is a safety policy.
- **Suggested spine fix (AD-7):** adopt three-valued (Kleene) logic. `any()` and `||` are true as soon as one operand is true. `all()` and `&&` are false as soon as one operand is false. `not unknown` is unknown. A comparison with an unknown operand is unknown. Add the rule to the AD-7 text and to the trace format.

### A2 [H] `since()` on a derived state has no starting history, and the "home empty" scenario cannot be expressed

- **Source:** `configuration-model.md` (Scenarios: "`given` sets a value … as `{value, since}` to give the instant it was last set"); `doc/example.yml` lines 237–238; memlog ("since_true_any(a,b,c) is written as a derived any(a,b,c) then since(derived, true)").
- **Problem:** after the rewrite, `home_presence` becomes `since(any_motion, true) < duration("30m")`, where `any_motion` is a derived state. The scenario seeds `pir_living_room: {value: false, since: 14:40}` on an input. Nothing turns that input instant into the derived state's tracking. At 15:00, `any_motion` is evaluated for the first time, so it has "never been seen true". `since()` is then infinite, `empty-home` matches, and the boiler is OFF where the scenario expects ON. On a first start, the same gap makes every derived-state `since()` infinite (this matches the documented restart behavior, so it is acceptable there).
- **Suggested spine fix (AD-5 and AD-14):** say how a derived state's tracking is seeded. Either the scenario `given` may seed a `since()` pair directly (for example `since: { any_motion: { true: "2026-11-02T14:40:00" } }`), or the runner derives it from the `changed_at` of the inputs. Record the choice, and have the reference fixture rewrite the scenario to match.

### A3 [H] Refusing a `time_between` bound inside a DST hour was dropped

- **Source:** SPEC Constraints ("refuses to start on … a `time_between` bound that falls within a DST transition hour of the configured time zone"); `known-behaviors.md` § Daylight saving time.
- **Problem:** AD-6 lists the load-time checks (unresolved references, types, compilation, cycles, unknown keys, duplicate names) but leaves this one out. This check also needs the time zone at compile time. AD-11 gives the zone to the shell only, and `rules` may not import `config`.
- **Suggested spine fix:** add the check to AD-6, run against the *effective* zone (see the time zone divergence in B3). State that `rules.Compile` receives the zone, and the coordinates (see A4), as parameters from `cmd`. Also add to AD-11 that durations (`since`, `reset_after`, `min_on`, `min_off`, `state_age`) are measured on absolute instants, never with wall-clock arithmetic.

### A4 [H] Runtime-settings validation and the settings-versus-rules cross-check are missing; it is unclear how the zone and coordinates reach the engine

- **Source:** `runtime-settings.md` (three refusal cases: a required variable is missing; an invalid value such as an unknown zone or a non-numeric port or coordinate; `sun_below_horizon` used without coordinates). The defaults are port `1883`, client ID `events2mqtt`, log level `info`, dry-run `false`.
- **Problem:** AD-13 only says that `config` is the only code that calls `os.Getenv`. The cross-check needs both the compiled rules and the settings, and no AD assigns it. AD-1's `Step(compiled, state, now, trigger)` does not say where the location and coordinates live. The spine also does not say which variables each command requires. `status` and `explain` need `EVENTS2MQTT_CONFIG` and `EVENTS2MQTT_STATE_FILE`, but do they need `EVENTS2MQTT_MQTT_HOST`, which `runtime-settings.md` lists as required? And `check [path]` may need no variables at all.
- **Suggested spine fix (AD-13):** list the refusal cases. Assign the `sun_below_horizon` coordinates check to `rules.Compile`, which takes the coordinates as an optional input. Store the zone and coordinates in `engine.Compiled`. Add a table of the variables each command requires.

### A5 [H] Scenario fixtures carry no time zone or coordinates

- **Source:** `configuration-model.md` ("`at`: simulated local time at start"); `doc/example.yml` scenarios at 22:00 and 11:00 that depend on `sun_below_horizon`.
- **Problem:** AD-14 defines a fixture as `config` plus `scenarios`. A value such as `at: "2026-11-02T22:00:00"` has no offset, and `night` needs coordinates. Both are environment settings, and the fixture has no place for them. Two builders would choose different defaults.
- **Suggested spine fix (AD-14):** add a `settings` block to the fixture (`timezone`, `latitude`, `longitude`). An `at` with no offset is read in that zone.

### A6 [M] The `explain` format was not adopted, and it needs a value for policies that were not evaluated

- **Source:** SPEC CAP-8 ("matches the format in `configuration-model.md`"); `configuration-model.md` § `explain` output (`boiler = OFF (current: OFF)`, `<- decides`, `(not evaluated)`, `(not evaluated, true)`).
- **Problem:** AD-12 requires one shared formatter but never cites the format. The line `(not evaluated, true)` means the trace also evaluates, for display only, the policies after the deciding one. AD-4 lets those policies skip deadline reporting, which is harmless here, but nothing says the trace must hold their values. The spine also does not say whether `current` shows the commanded or the observed state, or how an unknown value is shown (AD-7).
- **Suggested spine fix (AD-12):** cite the format as normative. State that the trace records the value of every policy, marking the ones after the deciding policy "not evaluated". Define `current` as commanded, with observed shown when it is known. Add the `unknown` marker and the zone header (B3/B11).

### A7 [M] The runtime warning covers only a type mismatch

- **Source:** SPEC CAP-2; `configuration-model.md` ("a message whose field is missing or does not match the declaration is ignored … warning").
- **Problem:** AD-3 says only "a message that matches no declared field type". It leaves out a missing field and a string that is not in `values`.
- **Suggested spine fix (AD-3):** "missing field, wrong JSON type, or a string outside the declared `values`".

### A8 [M] Load-time value checks are too vague

- **Source:** SPEC CAP-2 (`== "hot"` against `[heat, idle]` refuses to start); `configuration-model.md` (latch `values`/`initial`/`from`/`to`; `kitchen_level in ["low","high"]`).
- **Problem:** AD-6 only says "types checked". Two builders could disagree on whether a literal compared with a latch or string input, including in `in [...]` lists, must be a declared value, and on whether `initial`, `from` and `to` must belong to `values`.
- **Suggested spine fix (AD-6):** list these checks explicitly.

### A9 [M] The `reset_after` reference instant is not defined

- **Source:** SPEC CAP-4 and CAP-11; `known-behaviors.md` (durations counted on absolute instants).
- **Problem:** AD-3 step 2 says "expire every latch whose `reset_after` has elapsed" without saying from which instant.
- **Suggested spine fix:** measured from the latch's `changed_at`, meaning its last transition (the same instant as `state_age`), and applied only when the value differs from `initial`.

### A10 [M] A latch `when` that reads inputs or derived states has unclear timing

- **Source:** SPEC CAP-4 ("an optional `when` that can read `state_age`").
- **Problem:** AD-3 evaluates `when` "on the pre-transition state" in step 1, before derived states are evaluated in step 3. If `when` reads a derived state, one builder will use the previous Step's value and another will recompute it.
- **Suggested spine fix:** either restrict `when` to `state_age`, inputs and latches, or state that it sees the derived values from the previous Step, computed on the inputs after step 1's update.

### A11 [M] Edge messages must be consumed exactly once across reconnects (quiet)

- **Source:** SPEC CAP-4 ("each press is consumed exactly once"); CAP-12 (subscribe again after reconnect).
- **Problem:** when the engine subscribes again, the broker resends retained messages. If a button topic is retained, the press is fired a second time and the latch toggles. The spine does not set QoS, the retain flag on commands, or how retained messages are treated.
- **Suggested spine fix (AD-8 or AD-10):** commands are published with `retain=false` (QoS stated). A retained message updates inputs but never fires a latch event.

### A12 [M] Known behaviors are not required to appear in scenarios; reference coverage is incomplete

- **Source:** `known-behaviors.md` intro ("Documentation and scenarios should make them visible"); `reference-installation.md` ("Switch B toggles lamps 3 and 4").
- **Problem:** AD-14 covers only the reference installation. `doc/example.yml` only tests switch B turning on, not turning off. None of the known behaviors (lamp 3 after switch B is turned off at night, a start with no state, a DST bound refused) has a fixture.
- **Suggested spine fix (AD-14):** require one fixture scenario per known behavior that can be simulated, and full toggle coverage.

### A13 [L] Quiet constraints the spine does not restate

- **Source:** SPEC Constraints and Non-goals.
- **Problem:** the spine does not restate these points:
  - a press acts immediately, with no debounce and no delay to detect a multi-press;
  - only latches consume edges, while inputs, derived states and policies read levels;
  - every operation is available from the CLI;
  - the non-goals: Starlark, trigger → action rules, multi-press detection, device protocols other than MQTT, a GUI.
- **Suggested spine fix:** add a short "Inherited constraints" list. AD-3 step 1 can carry the first two points.

### A14 [L] The product-name rule is narrower in the spine

- **Source:** SPEC ("No other product name appears in code, configuration or documentation").
- **Problem:** the spine's Naming row covers only the binary, CLI and module. AD-15 and the Deferred section say "modelled on mqtt2bdd" and "as in mqtt2bdd", so a builder may copy that name into the workflow or comments.
- **Suggested spine fix:** restate the full rule in Consistency Conventions. Mark mqtt2bdd as a planning reference only, never named in the repository.

### A15 [L] Success-signal details are not carried into AD-14

- **Source:** SPEC Success signal (at 23:00 the boiler gets OFF while a valve reports `heat`, unless a room is below 7 °C; `explain boiler` names `night-cutoff`); CAP-1 success (a configuration split across `conf.d/` behaves the same as the merged file).
- **Suggested spine fix:** list these as required assertions in the e2e test and in a `rules` unit test.

### A16 [L] Undefined: does a same-value message update `changed_at` and rewrite the state file?

- **Source:** CAP-11 and AD-9 (written "after every Step that changed the state").
- **Problem:** valves report their temperature often. Whether a message that repeats the current value counts as a change drives the write rate and what `changed_at` means.
- **Suggested spine fix:** `changed_at` changes only when the value changes.

---

## Part B — Deliberate divergences to propagate to the spec package

| # | Decision (spine/memlog) | Files to update |
|---|---|---|
| B1 | **CAP-9 removed**: no `scenarios:` key, no `events2mqtt test`. Scenarios move to fixtures under `code/` (AD-13, AD-14). | `SPEC.md` (CAP-9, Success signal bullet 1, "every operation from CLI"); `configuration-model.md` (intro "It also holds test scenarios", § Scenarios moves to a fixture format and gains `config`, `settings` per A5); `reference-installation.md` ("Its runnable version, with the test scenarios, is `doc/example.yml`", "covered by scenarios only"); `doc/example.yml` (remove `scenarios:` and the header line about `events2mqtt test`; move the scenarios into the reference fixture); `doc/preliminary_study.md` |
| B2 | **`since(name, value)` replaces `since_true`/`since_true_any`**, with the `Elapsed` type, comparisons against a duration only, numbers refused, and multi-sensor presence through a derived `any()` (AD-5). | `SPEC.md` (CAP-7 success example, CAP-11 "since_true instants"); `configuration-model.md` (function table, deadline example); `reference-installation.md` ("`home_presence` uses `since_true_any`"); `known-behaviors.md` (§ Service restart mentions `since_true_any`, § DST lists `since_true`); `doc/example.yml` (header function list, `home_presence`, `recent_kitchen_motion`) |
| B3 | **Time zone optional**: falls back to the system zone only when one is configured (`TZ` or `/etc/localtime`), otherwise refuses to start. The zone is logged and shown in the `status`/`explain` headers. `time/tzdata` is embedded (AD-11). | `SPEC.md` (constraint "Local time uses an explicitly configured time zone, never the container's TZ"; the DST constraint should say "effective time zone"); `runtime-settings.md` (`EVENTS2MQTT_TIMEZONE` row becomes optional; refusal cases); `stack.md` (time zone bullet) |
| B4 | **Single pure `Step(compiled, state, now, trigger)`** replaces `engine.Reconcile` plus `state.Update`. Messages are applied inside the engine. `State` includes the outputs' commanded state (AD-1–AD-3). | `architecture-diagrams.md` (the loop sketch and the "output state is kept separately" bullet); `stack.md` ("main loop is sketched in…") |
| B5 | **CLI extended**: `help`/no argument, `run`, `check [path]`, `status`, `explain <output>`. `explain`/`status` read the state file and re-evaluate at now (AD-12, AD-13). | `SPEC.md` (CAP-8, possibly a new capability for `status`/`check`); `runtime-settings.md` (`EVENTS2MQTT_CONFIG` can be overridden by `check [path]`) |
| B6 | **Persistence extended**: a `version` field; output commanded state plus `changed_at`; `since()` pairs; stale entries dropped with a warning; a corrupt or unknown-version file gives an empty start (AD-9). | `SPEC.md` (CAP-11); `known-behaviors.md` (§ Service restart: add "unreadable state file") |
| B7 | **Validation extended**: strict decoding (unknown key refuses to start); names unique across kinds; `conf.d/` read in lexical order; all errors reported at once as `file:line: item path: message`; derived states may reference derived states, and a cycle refuses to start (AD-6). | `SPEC.md` (CAP-1 success, CAP-3 intent, Constraints refusal list); `configuration-model.md` (§ Derived states, § File layout) |
| B8 | **Unknown input semantics** (AD-7, an assumption still to confirm, see A1). | `SPEC.md` (CAP-2); `configuration-model.md` (§ Inputs, `explain` format) |
| B9 | **`observed` restricted** to a string input whose `values` include `ON` and `OFF`. The rules for when a publication is due and for holds are defined (AD-8). | `configuration-model.md` (§ Inputs, the `observed` paragraph) |
| B10 | **Delivery**: a static binary in an Alpine LXC on Proxmox, no Docker image; Go code under `code/`; tag-triggered release gates (AD-15). | `SPEC.md` ("It runs in a container on Proxmox" → LXC, no image); `stack.md` (add delivery) |
| B11 | **Display**: domain instants in RFC 3339 with the zone's offset; zone header in `explain`/`status` (AD-11). | `configuration-model.md` (`explain` sample) |
| B12 | **Shutdown**: on SIGTERM/SIGINT, write the state and publish nothing (AD-10). | `known-behaviors.md` (§ Boiler left ON: say explicitly that this is by design) |
| B13 | **e2e location**: `code/test/e2e` behind `//go:build integration` (AD-14). | `SPEC.md` (Success signal bullet 2) |

## Files needing propagation

`SPEC.md`, `configuration-model.md`, `runtime-settings.md`, `stack.md`, `architecture-diagrams.md`, `known-behaviors.md`, `reference-installation.md`, `doc/example.yml`, `doc/preliminary_study.md`.
