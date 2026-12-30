---
id: SPEC-config-handling
companions:
  - ARCHITECTURE-SPINE.md
  - configuration-model.md
  - reference-installation.md
  - known-behaviors.md
  - runtime-settings.md
  - stack.md
  - architecture-diagrams.md
sources:
  - ../../../docs/dev/preliminary_study.md
---

> **Canonical contract.** This SPEC and the files in `companions:` are the complete, preservation-validated contract for what to build, test, and validate. Source documents listed in frontmatter are for traceability — consult them only if you need narrative rationale or prose color this contract intentionally omits.

# Declarative MQTT Rule Engine

## Why

This spec realizes a vision driven by a pain. Home automation tools (Home Assistant, openHAB, Node-RED) work on a "when X happens, do Y" model. Overlapping rules such as "boiler on if a valve requests heat" and "boiler off at night" then give outcomes that depend on the order of events, and those outcomes can be neither predicted nor debugged.

The owner of a Zigbee home wants a different engine. The home has radiator valves, a boiler relay, motion sensors, lamps and switches. The engine must be headless, run in a container and be driven from the CLI. Every actuator's state must be a readable, ordered function of current inputs and time, and the engine must stay maintainable as rules multiply.

## Capabilities

- **CAP-1**
  - **intent:** The operator configures the engine with YAML: either one file, or a `conf.d/` directory of per-room or per-domain files merged at load time.
  - **success:**
    - A configuration split across several `conf.d/` files behaves the same as when it is merged into one file.
    - Any invalid configuration stops the service at startup. Unknown keys are invalid (see Constraints). Every error is reported at once, as `file:line: item path: message`.
- **CAP-2**
  - **intent:** An input maps an MQTT topic and message field to a variable that holds the last known value. Its type is declared (`bool`, `number` or `string`), and a string input can also declare its allowed `values`.
  - **success:**
    - Once a message arrives on a mapped topic, expressions read the field's value with its declared type.
    - Startup fails on a comparison with the wrong type, or with an undeclared value (`== "hot"` when the values are `[heat, idle]`).
    - A message that does not match the declaration (missing field, wrong type, undeclared value) leaves the last valid value in place and logs a warning.
    - Before its first value, an input is `nil`, and a comparison with it is false: one silent valve does not stop `any(...)` from being true.
- **CAP-3**
  - **intent:** Derived states are named, reusable expressions over inputs, latches, other derived states and the current time.
  - **success:**
    - A policy that refers to a derived state by name gives the same result as one that contains the expression inline.
    - A cycle between derived states stops the service at startup.
- **CAP-4**
  - **intent:** Latches turn edge events (button presses) into lasting values. This is the only latch syntax, and a toggle is written as two transitions. A latch declares:
    - its values and its initial value;
    - named events;
    - ordered transitions, each with a triggering event, `from` values, an optional `when` and a target value. The `when` can read `state_age`, inputs and latches;
    - a `reset_after` timeout.
  - **success:** The three-level kitchen button scenario in `configuration-model.md` passes in its latch fixture: each press is consumed exactly once, no press is ignored, and the latch returns to its initial value after `reset_after`.
- **CAP-5**
  - **intent:** An output is of one of two kinds, and declares a command topic in both.
    - A *state output* declares its `states` (at least two, each a free name and the JSON object to send for it), a `default` state, an ordered list of named policies (`when` → `state`) and an optional `observed` input. `default` and the policies name declared states. A state name follows the rule of the item names and is not `none`. A payload has at least one key; its values are strings, booleans or finite numbers, never `null`, a list or an object.
    - An optional `min_duration` on a state output protects it against short cycling: it maps names of declared states to Go durations greater than 0. A state that is not listed has no minimum duration.
    - A *value output* declares a `value` (the bare name of a number input or of a numeric derived state), a `field` (the JSON key of the payload) and an optional `refresh` (a duration of at least 1 minute). It takes none of `states`, `default`, `policies`, `min_duration` and `observed`.
  - **success:**
    - The first policy whose condition is true decides the state, and the default applies when none is true.
    - A state change requested before the current state has lasted its minimum duration is held back until that time, whatever the requested state. The state requested at that instant then applies.
    - The engine publishes the JSON object of the decided state, with its keys in alphabetical order, to the command topic of a state output. `ON: {state: ON}` gives exactly `{"state":"ON"}`.
    - A state output without `states` stops the service at startup. The v1 syntax, without this key, is not read.
    - For a value output it publishes a JSON object with the single key `field`, holding the number unrounded. Nothing is published while the value is `nil` or not finite.
    - A `refresh` below 1 minute stops the service at startup: it is longer than a full retry cycle, so the final error of CAP-6 is reached.
- **CAP-6**
  - **intent:** The engine reconciles continuously. On every input change or time deadline, it recomputes every output and publishes only the outputs whose desired state differs from the last command.
  - **success:**
    - Re-evaluating with no change publishes nothing, except for a value output whose `refresh` is due: it sends its value again `refresh` after its last publication.
    - When an output is linked through `observed` to its actuator's reported state, the report is compared with the value that the last commanded state has under the key named like the input's `field`. A report that differs publishes the whole command again, once per report. This covers a lost command and a manual change on the device alike.
    - Startup fails when the `observed` input is a number, when a state lacks that key or gives it another type than the input's, when all states give it the same value, or when the input declares `values` that miss one of them.
    - A command the broker does not acknowledge is sent again with backoff, at most 5 attempts in all, then an error names the output and its command topic. A resend is not a decision change.
- **CAP-7**
  - **intent:** Time-based expression functions report the instant their value may change, and the engine wakes up at the nearest such instant without polling. `since(name, value)` measures how long an input, derived state or latch has not had a value.
  - **success:**
    - Under a simulated clock, `time_between("23:00","06:00")` changes at exactly 23:00.
    - `since(pir_kitchen, true) < duration("3m")` becomes false exactly 3 minutes after `pir_kitchen` went false.
    - The functions are listed in `configuration-model.md`.
- **CAP-8**
  - **intent:** The operator runs `events2mqtt explain <output>` to see how each policy evaluated and which one decided.
  - **success:** The output matches the format in `configuration-model.md`, and the same trace is logged every time an output changes state.
- **CAP-10**
  - **intent:** In dry-run mode, the engine computes and logs its decisions without publishing.
  - **success:**
    - With dry-run enabled, nothing is published to command topics, while the decision logs match those of a normal run.
    - The state file is never written.
- **CAP-11**
  - **intent:** The engine's state survives a restart. The following are saved to disk on every change and restored at startup:
    - input and latch values, each with the instant it last changed;
    - each output's last command (the name of a state, or a number), with the instant it last changed;
    - `since` instants.
    
    Restoring has no age limit: a restored value is the last known value, as if the service had never stopped.
  - **success:**
    - After a restart:
      - a switch latch keeps its value;
      - `since` keeps counting from the instant before the restart;
      - `min_duration` counts from the last command before the restart;
      - every output gets the same desired state it had before the restart.
    - A latch whose `reset_after` elapsed during the downtime comes back reset.
    - A saved entry that no longer matches the configuration is dropped with a warning, and the service still starts.
    - An unreadable state file gives a warning and an empty start.
- **CAP-12**
  - **intent:** The engine stays connected to the MQTT broker. After losing the connection, it reconnects automatically with backoff, subscribes again, and republishes the desired state of every output.
  - **success:**
    - When the broker is restarted, the engine connects and subscribes again without operator action.
    - It then republishes every output once, even those with no detected difference. A value output whose value is `nil` or not finite publishes nothing then, and publishes once when its value is available again, even if it is the number last published.
    - Inputs keep their last values during the outage, and commands computed during the outage are not queued.
- **CAP-13**
  - **intent:** The operator runs `events2mqtt check [path]` to validate a rule configuration without starting the service.
  - **success:** It reports the same errors as a refused startup and exits non-zero on any error. A `path` given on the command line overrides `EVENTS2MQTT_CONFIG`.
- **CAP-14**
  - **intent:** The operator runs `events2mqtt status` to see the whole network at a glance.
  - **success:** It lists every input, latch and output with its current value (a number for a value output) and the instant it last changed, plus the value of every derived state. These come from the state file of the running service, without contacting it.

## Constraints

- MQTT is the only device interface. Zigbee devices are reached through Zigbee2MQTT.
- Software settings come only from `EVENTS2MQTT_*` environment variables, listed in `runtime-settings.md`. They include the broker host and port, credentials, time zone and location coordinates. The YAML holds only the rule model, and secrets never appear in it.
- There is no GUI. The engine is configured with YAML plus an embedded expression language, and every operation is available from the CLI. `events2mqtt` with no argument prints help and never starts the service; `run` starts it.
- Delivery is a single statically linked binary that runs in an Alpine container on Proxmox.
- The engine is written in Go, and `go.mod` declares `go 1.26.0`.
- The binary and the CLI are named `events2mqtt`. No other product name appears in code, configuration or documentation.
- Reconciliation follows the desired-state model only, never trigger → action rules.
- Priority is the position in the list, and the first match wins. This applies to output policies and latch transitions alike.
- Only latches consume edge events (presses). Inputs, derived states and policies read levels only. A retained MQTT message never fires a latch event.
- Each name (input, derived state, latch, output) is defined exactly once across the whole configuration, `conf.d/` merges included.
- The service refuses to start on any of these:
  - an unknown key or reference;
  - a type mismatch;
  - an expression that does not compile;
  - a duplicate name;
  - `sun_below_horizon` without coordinates;
  - a `time_between` bound that falls within a DST transition hour of the configured time zone. That hour is ambiguous; durations are unaffected.
- Time is read only through an injected clock, so every time-dependent behavior can run under a simulated clock.
- Local time uses `EVENTS2MQTT_TIMEZONE`, or else the system time zone, but only if one is configured. With neither, startup is refused rather than silently using UTC.
- A press acts immediately. The engine never delays an action to tell a single press from a multi-press gesture.

## Non-goals

- A graphical or web interface.
- Event-driven "trigger → conditions → actions" rules.
- Detection of multi-press gestures inside the engine.
- Incremental evaluation through a dependency graph.
- TLS to the broker in v1; the connection is plaintext.
- Computed values inside the payload of a state, and nested objects or lists in it. A state sends fixed values (CAP-5); a single number, computed or not, is published by a value output. Rounding and a change threshold are not provided.
- Reading the v1 syntax of a state output, without `states`.
- A periodic safety tick. The engine wakes only on MQTT messages and reported deadlines.
- A general-purpose scripting language such as Starlark.
- Device protocols other than MQTT.
- In v1, a fail-safe that turns the boiler off when the service stops. This is an accepted risk, described in `known-behaviors.md`.
- Test scenarios inside the rule configuration, and an `events2mqtt test` command. CAP-9 is retired; scenarios are Go test fixtures (`ARCHITECTURE-SPINE.md` AD-14).
- A Docker image, and installation through `go install`.

## Success signal

- Every behavior of the reference installation (`reference-installation.md`) is a scenario in the reference test fixture, which runs `docs/functional/example.yml`. `go test` passes on it under a simulated clock.
- A Go integration test runs `docs/functional/example.yml` end to end. It runs the engine in-process with a forged clock, connects it to a Mosquitto broker, and feeds it simulated Zigbee2MQTT messages. The production binary has no test-only clock option. The test shows two things:
  - When the forged clock reaches 23:00, the engine publishes `{"state":"OFF"}` to `zigbee2mqtt/boiler_relay/set` while a valve still reports `heat`, unless a room is below 7 °C.
  - `explain` for `boiler` names `night-cutoff` as the deciding policy.
- Acceptance never depends on real hardware.

## Assumptions

- The spec covers the whole engine described in the study, not only file loading. The configuration model is the engine's behavioral contract and cannot be specified apart from reconciliation, time handling and tooling.
- Frost protection has no hysteresis. `min_duration` is the only guard against cycling around the threshold.
