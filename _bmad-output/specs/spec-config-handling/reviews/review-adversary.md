# Adversarial Review — ARCHITECTURE-SPINE.md (events2mqtt)

- **Target:** `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` (draft, 2026-10-18)
- **Context read:** `SPEC.md`, `configuration-model.md`, `known-behaviors.md`, `runtime-settings.md`, `reference-installation.md`, `.architecture.memlog.md`, `doc/example.yml`
- **Method:** for each hole, two units one level down (Go packages or stories by different developers) that both follow every AD to the letter and still don't fit together. Each hole comes with a proposed new or tightened AD rule. Holes are ranked by how likely the two builds are to diverge in practice.
- **Spine not edited.**

## Verdict

**Not ready to build from as-is.** The paradigm (pure `Step`, one loop owner, side-channel deadlines) is sound, and the shell-side ADs (AD-6, AD-10, AD-11, AD-13, AD-15) are tight. The weak points are the **shared data shapes** (`State`, `Compiled`, `Result`, trace, state file, fixture). The spine names these shapes but never pins them down. Several **evaluation semantics** are also left to whoever writes `internal/engine` first.

Three holes are not just possible but **certain** to cause divergence. The reference fixture `doc/example.yml` *cannot pass* under one of the readings each one allows:

1. three-valued logic for unknown (H1);
2. the `since_true_any` → derived + `since()` migration combined with `given {value, since}` (H2);
3. the fixture lacking a time zone and coordinates (H6).

About 20 holes in total. 7 are high likelihood, 8 medium, 5 low.

---

## Ranked holes

### H1 — Unknown propagation through `any()`, `all()`, `&&`, `||`, `not`, comparisons [HIGH, fixture-breaking]

- **Pair:** *engine/expr-functions* (story A) vs *engine/derived-evaluation* (story B).
  - A follows AD-7 "any other expression reading it evaluates to unknown" strictly. Any unknown operand makes the result unknown, so `any(heat, unknown, unknown)` is unknown.
  - B implements Kleene logic: `any(true, unknown)` is true, `all(false, unknown)` is false, `not unknown` is unknown.
- **Proof it matters:** `doc/example.yml`, scenario "home empty for 30 minutes".
  - It gives only `trv_living_room: heat`, so `trv_bedroom` and `trv_office` are never seen.
  - With A, `heat_demand` is unknown, `valve-demand` does not match, the default applies and the boiler is OFF. The scenario expects ON.
  - Only Kleene passes the reference fixture.
- **Also undefined:**
  - how unknown is represented inside expr-lang. expr has no tri-state. `nil < 7` is a runtime error, and `&&`/`||`/`not` cannot be overloaded through `expr.Operator`.
  - whether a runtime error counts as unknown;
  - what a latch `when` does with unknown;
  - what `since(derived, v)` records while the derived is unknown.
- **Proposed rule (tighten AD-7):**
  > Unknown follows Kleene three-valued logic. `a && b`, `all()`: false if any operand is false, else unknown if any is unknown. `a || b`, `any()`: true if any operand is true, else unknown if any is unknown. `not unknown` is unknown. A comparison or arithmetic with an unknown operand is unknown. `internal/engine` implements this by an AST patch (`expr.Patch`) that rewrites boolean operators and comparisons to engine functions over a `Tri` value; `rules` compiles with that patch. Every expr runtime error is a bug, not unknown. A latch `when` or policy `when` that is unknown does not match. For `since()` tracking, an unknown derived equals no value (see H2).

### H2 — `since()` over derived states: when tracking updates, and how a fixture or restore seeds it [HIGH, fixture-breaking]

- **Pair:** *rules/migration of example.yml* vs *scenario runner `given`*.
  - AD-5 rewrites `since_true_any(pir_kitchen, pir_living_room, pir_entrance) < 30m` as `any_motion: any(...)` plus `since(any_motion, true) < 30m`.
  - The fixture gives `pir_living_room: {value: false, since: 14:40}`. That seeds the *input*, but the presence condition now reads the tracking of the *derived* `any_motion`, which no `given` touches.
  - Result: `since(any_motion, true)` is infinite, `home_presence` is false, and the boiler is OFF at 15:00. The scenario expects ON.
  - The two stories each follow AD-5 and AD-14 and still produce a red reference test.
- **Second pair:** *engine step 3*.
  - Builder A updates all `since()` tracking after evaluating every derived.
  - Builder B updates each node's tracking right after evaluating it in topological order.
  - Under A, a derived that reads `since(other_derived, …)` sees the previous Step's tracking, one Step late. Under B it sees the current one.
- **Third pair:** the tracking instant when a derived flips because of time (`time_between` at 23:00) but the Step runs late or early.
  - A records `now`.
  - B records the reported crossing instant.
- **Proposed rules (tighten AD-5, AD-3 step 3):**
  > Tracking for an input or latch is updated in step 1/2 at the instant of the change. Tracking for a derived is updated immediately after that derived is evaluated, before any later derived in topological order reads it. The recorded instant is the Step's `now`. A derived that is unknown matches no value: entering unknown ends its current equality at `now`. `since(name, v)` state is `{equal: bool, last_stopped: instant|null}` per (name, v).
  >
  > Fixture `given` may name an input, latch **or derived**. For a derived it seeds only since-tracking (`{value, since}`). For an input `{value, since}` sets the value, `changed_at = since`, and for every tracked (name, v ≠ value) pair `last_stopped = since`.
  >
  > *Alternative:* keep a multi-name form `since_any(value, a, b, …)` defined as the minimum, so `home_presence` stays one expression over inputs and the fixture seeding works without derived seeding.

### H3 — `State` is "a value" but contains maps; nobody owns the JSON schema [HIGH]

- **Pair:** *engine* vs *service loop* (and *explain*).
  - AD-2: "The engine receives `State` as a value and returns a new one." A Go struct copy of `struct{ Inputs map[string]Value }` shares the map.
  - Builder A mutates the map inside `Step`, which is legal under "receives a value". That mutates the loop's (or `explain`'s) pre-Step state, so a failed or discarded Step leaks.
  - Builder B deep-copies.
  - Nothing in the spine detects the difference until a race or a ghost value appears.
- **Pair:** *store* vs *engine*.
  - `store → engine` is allowed. Builder A puts `json:` tags on `engine.State` and marshals it directly, so an engine refactor silently changes the file format and breaks `version`.
  - Builder B writes a DTO.
  - AD-9 lists the *content* of the file but not its *shape*: key layout, how a (name, value) since-key is encoded (`"pir:true"`? nested?), how bool/number/string values are typed in JSON, whether derived values are stored.
- **Pair:** *service* "after every Step that changed the state".
  - Who decides "changed"? Builder A compares with `reflect.DeepEqual`. Builder B relies on a flag.
  - If input `changed_at` is bumped on every repeated message (see H14), A rewrites the file on every TRV report.
- **Proposed rules (new AD "Shared shapes"):**
  > `engine.State` is immutable after return: `Step` never writes to any map or slice reachable from its input `State`, and a unit test asserts the input is deep-equal before and after `Step`. `engine.State` has no JSON tags. `internal/store` owns a versioned DTO and the mapping, with a golden-file test of version 1:
  > `{"version":1,"inputs":{name:{"value":…,"changed_at":…}},"latches":{name:{"value":…,"changed_at":…}},"outputs":{name:{"commanded":"ON|OFF","changed_at":…,"published_at":…}},"since":{name:{value:{"equal":bool,"last_stopped":…|null}}}}`.
  > Derived values are never persisted. `Result.StateChanged bool` is computed by the engine; the loop saves iff it is true.

### H4 — Trace shape, formatter location, and the trigger `explain`/`status` pass [HIGH]

- **Pair:** *cmd (explain/status)* vs *service (change log)*.
  - AD-12 asks for "one shared formatter" but doesn't place it. `service` cannot import `cmd`.
  - Builder A writes the formatter in `cmd/events2mqtt`. Builder B writes one in `service` for the log.
  - The result is two formatters, which is exactly what AD-12 prevents.
- **Pair:** *engine trace* vs *explain format*.
  - The documented format shows `[3] valve-demand ... -> (not evaluated, true)`, so policies *after* the decider are still evaluated for display. AD-4 says later policies "need not report".
  - Builder A stops at the decider, so explain can't print `true`. Builder B evaluates everything.
  - Both are compliant.
- **Pair:** *status* lists "every derived state with its value and `changed_at`".
  - Derived values are not in `State` or in the file. `changed_at` of a derived is not defined anywhere.
  - A reads them from the trace. B adds them to `State`. C prints only inputs.
- **Pair:** *explain* calls `Step(…, now, trigger)`. Which trigger?
  - With a reconnect trigger, `Result` lists every output as a publication.
  - With a "deadline" trigger, it can claim a deadline that wasn't reached.
  - No trigger kind fits.
- **Pair:** "current" in `boiler = OFF (current: OFF)`: commanded or observed?
- **Pair:** a held decision (min_on/min_off). The trace format has no field for "desired by policy X, held until T".
- **Proposed rule (tighten AD-12, AD-1):**
  > `engine.Trace` is a defined type: per derived `{name, value(Tri), since-tracking}`; per output `{name, commanded, observed, decision{policy|default}, held_until|null, desired, policies[]{name, expr text, value(Tri), evaluated: deciding|before|after}}`. `Step` evaluates every policy for the trace; only the deciding prefix must report deadlines. The single formatter is `engine.FormatTrace` (pure). The trigger set is `Message | Deadline | Reconnect | Inspect`; `Inspect` mutates nothing except time-driven expiry and produces no publications. "current" in explain is the commanded state, with `observed: X` printed when the output has `observed`.

### H5 — Deadlines equal to `now` (closed bounds) and "early never late" cause a busy loop [HIGH]

- **Pair:** *engine `Elapsed <=` overload* vs *service timer*.
  - `since(x,true) <= 3m` is still true at exactly `t0+3m` and false right after.
  - Builder A reports `t0+3m`, which is "never late". At `t0+3m` the Step re-evaluates, it's still true, and A reports `t0+3m` again, now equal to `now`. The loop arms a zero timer and spins.
  - Builder B reports `t0+3m+1ns`.
  - `time_between` end bounds and `min_on` expiry have the same issue (is a hold over *at* `changed_at + 5m` or after?).
- **Proposed rule (tighten AD-4):**
  > Every reported deadline is strictly after `now`. The crossing instant is defined at nanosecond resolution: for `<` the deadline is the crossing instant, for `<=` the crossing instant + 1ns. `time_between(a, b)` is true on `[a, b)`. A hold is active while `now < changed_at + min`. The loop treats a returned deadline ≤ now as an engine bug (logged at error, re-armed at now+1s).

### H6 — The scenario fixture has no time zone, coordinates or dry-run settings [HIGH, fixture-breaking]

- **Pair:** *scenario runner* vs *rules/engine*.
  - Fixtures use `at: "2026-11-02T22:00:00"` with no offset, and the night-light scenario depends on `sun_below_horizon`, which needs latitude and longitude.
  - AD-13 says only `internal/config` reads env. AD-14 defines a fixture with only `config` and `scenarios`.
  - Builder A reads `EVENTS2MQTT_TIMEZONE` and the coordinates from the env inside the test, which violates AD-13's spirit and makes CI zone-dependent. Builder B hard-codes UTC, so the night light at 22:00 Paris time fails.
  - In addition, `Step` has no parameter for zone or coordinates, so they must come from `Compiled` or from `now.Location()`, and two builders will pick differently.
- **Proposed rule (tighten AD-14, AD-6):**
  > `engine.Compiled` carries the `*time.Location` and the optional coordinates; `rules.Load(path, Settings)` receives them from `config` (and validates DST bounds against that location). A fixture has a mandatory `settings: {timezone, latitude?, longitude?}` block; naive `at` values are local to that zone; the runner never reads the environment.

### H7 — Latch `when` reading derived states or other latches; snapshot and self-transitions [HIGH]

- **Pair:** *engine step 1 (latches)* vs *engine step 3 (derived)*.
  - A latch `when` may read a derived (CAP-3 says derived are reusable), but derived states are only evaluated in step 3.
  - Builder A reads the previous Step's derived values, which therefore must sit in `State`, contradicting H3.
  - Builder B evaluates derived on demand in step 1 from the message-updated inputs.
  - Builder C forbids it at load.
  - "Pre-transition state" is also ambiguous. It could mean before this message's input updates, or after them but before any latch transition.
- **Pair:** two latches on the same topic, where one's `when` reads the other.
  - Iteration order decides whether latch B sees latch A's new value. The spine says "pre-transition" without saying whose.
- **Pair:** self-transition (`from: [high] to: high`).
  - Does it reset `changed_at`, `state_age` and the `reset_after` timer? A says yes (a transition happened). B says no (the value didn't change).
- **Pair:** `state_age` type.
  - `Elapsed` (overloaded comparison) or `time.Duration` (native `<`)? `rules` type-checking and engine env must agree.
- **Proposed rule (tighten AD-3 step 1):**
  > A latch `when` may read only inputs, `state_age` and latch values. Reading a derived is refused at load. It sees inputs **after** this message's input updates and every latch **before** any transition caused by this message. Latches are processed in declaration order, but all read the same pre-message latch snapshot. A transition whose target equals the current value is a transition: it resets `changed_at` (hence `state_age` and `reset_after`). `state_age` is an `Elapsed` measured from the latch's `changed_at`.

### H8 — `reset_after` ordering, expiry instant, and restore during downtime [MEDIUM-HIGH]

- **Pair:** *engine step order* vs *latch expiry*.
  - AD-3 applies the message (step 1) *before* expiry (step 2).
  - A press arriving at `changed_at + reset_after + 2s` (timer slightly late, or first message after a restart) toggles `on → off`. Then step 2 sees a fresh `changed_at` and does nothing.
  - The user meant "turn on". The latch had logically expired already, so the correct answer is `off → on`.
  - Builder A follows AD-3 literally. Builder B expires first "because the timer should have fired".
- **Pair:** restored latch whose `reset_after` elapsed during downtime (CAP-11).
  - Its new `changed_at` is either `now` at restart (A) or `old_changed_at + reset_after` (B).
  - `since(kitchen_a, "on")` and `status` differ, and B matches "as if the service had never stopped".
  - Retained messages delivered on subscribe may also be processed *before* the reconnect Step, hitting the ordering problem above.
- **Proposed rule (tighten AD-3 steps 1–2):**
  > Expiry is evaluated first, against the pre-message state: a latch with `now ≥ changed_at + reset_after` returns to `initial` with `changed_at = changed_at + reset_after` (the logical expiry instant, also used for its since-tracking), then the message is applied. `reset_after` does not apply while the latch is at `initial`.

### H9 — Re-assertion against `observed`: echo window, storms, and holds against a manual change the policy agrees with [MEDIUM-HIGH]

- **Pair:** *engine publication rule* vs *mqtt/Z2M reality*.
  - AD-8: a publication is due whenever observed is known and differs from desired. After publishing ON, Zigbee2MQTT echoes the relay state 100 ms–2 s later.
  - Any message processed in that window (a TRV temperature, every few seconds) sees observed still OFF and publishes ON again.
  - If the relay is offline, every unrelated message republishes, so dozens per minute.
  - Builder A follows AD-8 literally. Builder B adds a "pending" suppression. The scenario tests (expect output state) can't tell them apart, but the e2e tests and the broker can.
- **Pair:** hold vs manual change.
  - Boiler commanded ON at 14:58, `min_on` 5m. A user switches the relay OFF at 15:00, and the policy now also says OFF.
  - Literally: the hold keeps commanded ON, observed OFF differs, so the engine publishes ON. It then turns it OFF at 15:03. The engine short-cycles the relay *because of* its anti-short-cycle guard.
  - Builder B treats observed as the current state and doesn't re-assert.
- **Pair:** does a manual (observed) change update `changed_at` for `min_on`/`min_off`? Unspecified.
- **Proposed rule (tighten AD-8):**
  > A divergent observed state is re-asserted only when the observed input's `changed_at` is later than the output's `published_at` (the device reported after our last command), or on Reconnect. When observed is known, differs from commanded and equals the un-held policy decision, the engine adopts it: commanded := observed, `changed_at` := observed `changed_at`, no publication. Publications do not change `changed_at` unless the commanded value changes.

### H10 — Reconnect republish: held or raw, `changed_at`, first start without commanded [MEDIUM]

- **Pair:** *engine Reconnect trigger* vs *min_on/min_off*.
  - "On a (re)connect trigger, every output is published." Publish what?
  - Builder A publishes the raw policy decision (bypassing the hold, since "every output"). Builder B publishes the post-hold state.
- **Pair:** first start or a pruned output, with no commanded state.
  - The hold has no `changed_at`. A holds forever or panics on a zero time. B never holds.
  - `explain` "current" is also undefined.
- **Proposed rule:**
  > `Result.Desired` is always post-hold. Reconnect publishes the post-hold desired state of every output. An output with no commanded state is never held; its first publication sets commanded and `changed_at`.

### H11 — Publications while disconnected; QoS and retain [MEDIUM]

- **Pair:** *service* vs *mqtt adapter*.
  - During an outage, deadline Steps still run (23:00 cut-off) and produce publications.
  - With paho's default in-memory store and `AutoReconnect`, Builder A queues them and flushes on reconnect, *in addition to* the reconnect republish. That can mean a stale ON queued before a later OFF.
  - Builder B drops them.
  - Neither QoS nor `retain` is specified. `retain: true` on `…/set` would replay a stale command whenever Zigbee2MQTT restarts.
- **Proposed rule (tighten AD-8/AD-10):**
  > Commands are published QoS 1, `retain=false`. While disconnected the adapter drops publications (no offline queue); commanded state is still updated, and the Reconnect republish restores the devices. Subscriptions are QoS 1.

### H12 — Who owns the expr environment and function table [MEDIUM]

- **Pair:** *rules (compile)* vs *engine (run)*.
  - expr type-checks at compile against an env. If `rules` declares its own env struct and the functions (`since`, `time_between`, the `Elapsed` operators), and `engine` runs with another, then types disagree at run time, or the `Elapsed`-only-in-comparisons check is done twice with different results.
- **Proposed rule (tighten AD-6):**
  > `internal/engine` exports the only expr env type, function table, operator overloads and AST patches (`engine.CompileExpr(src, scope) (*Program, error)`); `rules` calls it and never builds expr options itself. The "Elapsed only in comparisons" and "since first argument is a bare name" checks live in that engine-exported compile step.

### H13 — Scenario runner time semantics: intermediate deadlines, `set` vs message, what `expect` checks [MEDIUM]

- **Pair:** *scenario runner* (test-support story) vs *engine*.
  - On `then: at: 15:10`, Builder A runs one Step at 15:10. Builder B fires every reported deadline up to 15:10, as the real loop does.
  - These differ for derived since-tracking instants, latch expiry and holds.
  - `set:` could inject straight into `State`, a second mutation path bypassing step 1 and its tracking. Or it could become a synthetic MQTT message.
  - `given` likewise. Is the opening `at` a Reconnect Step?
  - Does `expect: boiler: ON` check desired, commanded or the published payload?
- **Proposed rule (tighten AD-14):**
  > The runner seeds `State` from `given` through the same store DTO decoder (one seeding path), then runs a Reconnect Step at `at`. A step advances the forged clock deadline by deadline, running a Deadline Step at each, then translates `set` into synthetic messages on each input's topic/field and runs `events` in order, each as a Message Step. `expect` compares commanded state after the last Step of the step. A `publish:` expectation (optional) compares exact publications.

### H14 — Input `changed_at` on repeated identical values [MEDIUM]

- **Pair:** *engine step 1* vs *store write frequency*.
  - Builder A bumps `changed_at` on every valid message, so status shows "last report" and the state file is rewritten every few seconds for every TRV.
  - Builder B bumps only on value change.
  - `given {since}` and `status` mean different things under each.
- **Proposed rule:**
  > `changed_at` changes only when the value changes (numbers compared exactly as float64). A message that leaves every value unchanged does not set `StateChanged`.

### H15 — Restore and prune ownership [MEDIUM]

- **Pair:** *store* vs *service/engine*.
  - AD-9 drops entries "that no longer match the configuration". Builder A does it in `store.Load(compiled)`. Builder B does it in `engine`. Builder C does it in `service`.
  - The memlog also says "file rewritten without them". AD-9 says the file is written only after a Step that changed state, so `status` re-warns until the next change.
- **Proposed rule:**
  > `store.Load` returns the raw DTO; `engine.Restore(compiled, dto) (State, []Warning)` is the only validator/pruner and is used by `run`, `status`, `explain` and the scenario runner. `run` saves once right after restore when any entry was dropped.

### H16 — Dry-run persistence and log parity with `observed` [MEDIUM]

- **Pair:** *dry-run instance* vs *real instance*.
  - Dry-run updates the commanded state and writes it to the state file. Running a dry-run alongside production (the obvious way to try new rules) with the same `EVENTS2MQTT_STATE_FILE` makes two writers.
  - Switching from dry-run to run restores commanded states that were never sent, with hold timers measured from fake `changed_at`.
  - With `observed`, the fake commanded ON never shows up on the device. Under AD-8 every Step re-asserts in dry-run but not in a real run, so "decision logs match" (CAP-10) fails. H9's rule fixes the storm, not the file sharing.
- **Proposed rule:**
  > Dry-run never writes the state file (it restores it read-only), or refuses to start when another process holds an advisory lock on it. `run` takes an exclusive lock on the state file.

### H17 — `Result` publication order and the per-output "changed" flag [LOW-MEDIUM]

- **Pair:** *service log/e2e test* vs *engine*.
  - Builder A iterates Go maps (random order). Builder B uses declaration order.
  - Golden logs and e2e assertions on publish order become flaky.
  - "Run logs the trace every time an output's commanded state changes": the loop has to diff states itself unless `Result` says so.
- **Proposed rule:**
  > `Result.Publications` and trace outputs are in declaration order (conf.d lexical file order, then position). Each `Result` output entry carries `CommandedChanged bool`.

### H18 — Payload decoding: `null`, nested fields, `equals` typing [LOW]

- **Pair:** *rules (latch `equals`)* vs *engine (message match)*.
  - Zigbee2MQTT sends `"action": null` or `""` between presses. One build warns on every one, the other ignores them.
  - Under yaml.v3, `equals: true` decodes as a bool, so does it compare against a JSON bool or the string `"true"`?
  - Dotted `field: a.b` is unspecified.
- **Proposed rule:**
  > Payload is a JSON object; `field` is a top-level key (no paths in v1). A missing or `null` field is ignored silently; a present field of the wrong type warns. `equals` is a string compared to a JSON string only.

### H19 — `doc/example.yml` contradicts AD-5 and AD-13 today [LOW (known), but blocks AD-14]

The file still uses `since_true`, `since_true_any` and a `scenarios:` key. Strict decoding (AD-6) refuses it. The reference fixture "points at doc/example.yml", so the doc migration and the fixture story must land together, and the fixture must own the scenarios removed from the doc.

- **Proposed rule:**
  > The story that introduces strict decoding or `since()` migrates `doc/example.yml` and moves its scenarios to `code/…/testdata/reference.yml` in the same change (AD-16).

### H20 — Unbounded deadline vs `sun_below_horizon` without coordinates in `status` [LOW]

`status` and `explain` load the rules and so need the coordinates from env (`config`). The runtime-settings refusal ("coordinates missing") must apply to them too, or one implementation prints unknown and the other refuses.

- **Proposed rule:**
  > `check`, `status` and `explain` apply the same settings validation as `run` for the settings they use (time zone always, coordinates when `sun_below_horizon` is used).

---

## Summary table

| # | Hole | Likelihood | Units in conflict | AD to change |
|---|---|---|---|---|
| H1 | Unknown logic (Kleene vs strict) | High, fixture fails | engine functions / derived | AD-7 |
| H2 | `since()` on derived; `given` seeding | High, fixture fails | rules migration / scenario | AD-5, AD-3, AD-14 |
| H3 | State aliasing, JSON schema owner, change flag | High | engine / service / store | new "Shared shapes" |
| H4 | Trace type, formatter home, Inspect trigger | High | cmd / service / engine | AD-12, AD-1 |
| H5 | Deadline ≤ now busy loop | High | engine / service | AD-4 |
| H6 | Fixture lacks tz/coords; Compiled carries them | High, fixture fails | scenario / rules / config | AD-14, AD-6 |
| H7 | Latch `when` snapshot, derived, self-transition | High | engine step 1 / step 3 | AD-3 |
| H8 | reset_after before message; expiry instant | Med-High | engine / restore | AD-3 |
| H9 | Observed re-assertion storm; hold vs manual | Med-High | engine / mqtt | AD-8 |
| H10 | Reconnect republish held/raw; no commanded | Medium | engine / service | AD-8 |
| H11 | Offline queue, QoS, retain | Medium | mqtt / service | AD-8, AD-10 |
| H12 | expr env owner | Medium | rules / engine | AD-6 |
| H13 | Runner time advance, `set`, `expect` | Medium | scenario / engine | AD-14 |
| H14 | `changed_at` on repeats | Medium | engine / store | AD-9 |
| H15 | Prune owner | Medium | store / engine | AD-9 |
| H16 | Dry-run state file sharing | Medium | service / store | AD-8, AD-9 |
| H17 | Publication order, changed flag | Low-Med | engine / service | AD-1 |
| H18 | Payload null/nested/equals | Low | rules / engine | AD-3 |
| H19 | example.yml vs strict decoding | Low (known) | doc / rules / scenario | AD-16 |
| H20 | Settings validation for offline commands | Low | cmd / config | AD-13 |
