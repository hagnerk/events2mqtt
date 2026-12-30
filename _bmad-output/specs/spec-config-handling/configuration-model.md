# Configuration Model

The configuration has four concepts: inputs, derived states, latches and outputs. It holds nothing else: an unknown top-level or nested key, such as `scenarios:`, refuses to start. Test scenarios live in Go test fixtures (see "Test fixtures"). Identifiers are in English, as `CLAUDE.md` requires. The source study used French names, mapped in the last section.

## Levels versus edges

- A **level** is a value that lasts over time, such as "it is night" or "the valve requests heat". At any moment it can answer the question "is this true now?". Inputs and derived states are levels.
- An **edge** is something that happens at one instant, such as a button press, and must be consumed exactly once. If a press were a derived value, it would stay true until the next press and its effect would replay on every evaluation.
- Latches are the only bridge from edges to levels. Output policies read levels only.

## Inputs (`inputs`) — CAP-2

```yaml
inputs:
  trv_living_room:
    topic: zigbee2mqtt/trv_living_room
    field: running_state
    type: string            # bool | number | string
    values: [heat, idle]    # optional, strings only
  trv_living_room_temp:
    topic: zigbee2mqtt/trv_living_room
    field: local_temperature
    type: number
```

- **At startup**, validation rejects a comparison with the wrong type (`trv_living_room_temp < "7"`) or with an undeclared value (`trv_living_room == "hot"`).
- **At runtime**, a message whose field is missing or does not match the declaration is ignored. The input keeps its last valid value and a warning is logged. `field` is a top-level key of the JSON payload.
- **Before its first value**, an input is `nil`:
  - `nil` is false in a boolean context;
  - `<`, `<=`, `>` and `>=` with `nil` are false;
  - `==` and `!=` compare normally, so `nil == "heat"` is false and `nil != "heat"` is true.
  
  `any(...)` is therefore true as soon as one valve reports `heat`, and `all(...)` stays false until every operand is true. An expression may test `== nil` explicitly. For example, `trv_office == "heat" || trv_office == nil` treats a silent valve as requesting heat.

An input can also report an actuator's own state. Link it to the output with `observed: <input name>`; the input is a string or a bool; a number is refused, since a device that rounds it would be sent the command again on every report. The engine compares its report with the value that the last commanded state has under the key named like the input's `field`. When they differ, it publishes the whole command again, once per report and without waiting for `min_duration` (CAP-6). Every state has this key, with the input's type; the values are not all equal, and the input's `values`, when declared, include all of them.

## Derived states (`derived`) — CAP-3

```yaml
derived:
  heat_demand: any(trv_living_room == "heat", trv_bedroom == "heat")
  cutoff_window: time_between("23:00", "06:00")
  any_motion: any(pir_kitchen, pir_living_room, pir_entrance)
  home_presence: since(any_motion, true) < duration("30m")
```

A derived state may read another derived state. A cycle refuses to start.

## Latches (`latches`) — CAP-4

A latch has a single syntax: named events (`events:`) and ordered transitions (`transitions:`), where the first match wins.

- **`state_age`:** the time elapsed since the latch's last transition. A transition to the same value counts as a transition.
- **Reading a `when`:** a `when` may read `state_age`, inputs and other latches, but not derived states.
- **`equals`:** compares the event field to a JSON string.
- **Message handling:** a message that matches no event is ignored silently. A retained MQTT message never fires an event.

A two-value switch is written as two transitions:

```yaml
latches:
  kitchen_a:
    values: [off, on]
    initial: off
    reset_after: 3h
    events:
      press:
        topic: zigbee2mqtt/kitchen_switch_a
        field: action
        equals: single
    transitions:
      - on: press
        from: [off]
        to: on
      - on: press
        from: [on]
        to: off
```

A multi-level button uses `when` to make a transition depend on timing:

```yaml
latches:
  kitchen_level:
    values: [off, low, high]
    initial: off
    reset_after: 3h
    events:
      press:
        topic: zigbee2mqtt/kitchen_pushbutton
        field: action
        equals: single
    transitions:              # evaluated in order, first match wins
      - on: press
        from: [off]
        to: low
      - on: press
        from: [low]
        when: state_age < duration("1s")
        to: high
      - on: press
        from: [low, high]
        to: off
```

Acceptance scenario for the three-level kitchen button:

- A press while `off` gives `low` (one lamp on).
- A press within 1 s of entering `low` gives `high` (more lamps on).
- Any later press, or a press while `high`, gives `off`.

Every combination of state and timing is covered, so no press is ignored. The double press is not detected as a gesture. The first lamp turns on immediately, and the second press upgrades the level.

## Outputs (`outputs`) — CAP-5

```yaml
outputs:
  boiler:
    topic: zigbee2mqtt/boiler_relay/set
    default: OFF
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    min_duration:
      ON: 5m
      OFF: 5m
    policies:
      - name: night-cutoff
        when: cutoff_window
        state: OFF
      - name: valve-demand
        when: heat_demand
        state: ON

  kitchen_lamp_1:
    topic: zigbee2mqtt/kitchen_lamp_1/set
    default: OFF
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    policies:
      - name: level
        when: kitchen_level in ["low", "high"]
        state: ON

  kitchen_lamp_2:
    topic: zigbee2mqtt/kitchen_lamp_2/set
    default: OFF
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    policies:
      - name: level-high
        when: kitchen_level == "high"
        state: ON
```

A state output declares its states in `states`, which is required: at least two, each a name and the JSON object to send. `default` and the `state` of the policies name one of them.

```yaml
outputs:
  trv_sensor:
    topic: zigbee2mqtt/trv/set
    default: local
    observed: trv_sensor_state      # optional, field: temperature_sensor_select
    states:
      local: {temperature_sensor_select: local_temperature}
      remote: {temperature_sensor_select: remote_temperature}
    policies:
      - name: thermometer-online
        when: thermo_availability == "online"
        state: remote
```

- A state name follows the rule of the item names. `none` is refused, since `explain` and `status` use it for "no command yet".
- A payload has at least one key. A value is a string, a boolean or a finite number; `null`, lists and nested objects are refused. `{state: ON}` is the string `"ON"`.
- The payload is encoded once, at load, with its keys in alphabetical order: `{state: ON}` is sent as `{"state":"ON"}`, the format Zigbee2MQTT expects on `<device>/set`. Zigbee2MQTT is the device abstraction, so the engine has no per-device-type logic.
- `min_duration` is optional. It maps names of declared states to Go durations greater than 0 (`min_duration: {heating: 10m, idle: 15m}`); a state that is not listed has none. A change is held while the commanded state has lasted less than its minimum duration, whatever the requested state, and the state requested at the end of the hold then applies.
- `explain`, `status` and the change log show the name of the state, and the state file holds it.

This replaces the v1 syntax, without `states`, which is no longer read.

### Value outputs

A value output sends a number instead of a state:

```yaml
outputs:
  thermostat_living_room_temp:
    topic: zigbee2mqtt/trv_living_room/set
    value: living_room_temp              # a number input or a numeric derived state
    field: external_temperature_input    # the JSON key of the payload
    refresh: 30m                         # optional
```

- `value` and `field` are both required. `value` is a bare name, never an expression. `states`, `default`, `policies`, `min_duration` and `observed` are refused with them, and `field` and `refresh` are refused without `value`.
- The payload is a JSON object with the single key `field`. The number is sent unrounded.
- It is published when it differs from the last number published, on reconnection, and when `refresh` has elapsed since the last publication. `refresh` is a reported deadline, not a periodic tick.
- `refresh` is at least 1 minute, longer than a full retry cycle, so that the final error of an unacknowledged command (CAP-6) is reached.
- A `nil` or non-finite value (a division by zero) publishes nothing and keeps the last published number; a non-finite one logs a warning. A value missing at reconnection is published once when it returns.

## Arithmetic

`+`, `-`, `*` and `/` on numbers are part of the rule model, in every expression. Arithmetic on a `nil` input is a runtime error: it is logged and the derived state is `nil`.

## Expression functions — CAP-7

Each function that depends on time reports the next instant its value may change.

| Function | Purpose |
|---|---|
| `any(a, b, ...)` | True if at least one argument is true |
| `all(a, b, ...)` | True if every argument is true |
| `duration("30m")` | Builds a duration |
| `since(name, value)` | 0 while `name` equals `value`. Otherwise the time since it last stopped equalling it, or infinite if it never did. `name` is a declared input, derived state or latch. `value` is a bool, or a string from its `values`; numbers are refused. The result may only be compared (`<`, `<=`, `>`, `>=`) with a duration |
| `time_between("23:00", "06:00")` | True if local time is in the range; handles ranges that cross midnight |
| `sun_below_horizon(offset)` | True if the sun is below the horizon, with an optional offset; computed from the configured coordinates |

Examples of reported deadlines:

- `time_between("23:00","06:00")` evaluated at 21:14 returns false, with a deadline at 23:00.
- `since(pir_kitchen, true) < duration("3m")`, after a motion that ended at 18:02, returns true with a deadline at 18:05.

A former `since_true_any(a, b, c)` is written as a derived state `any(a, b, c)` read by `since(that_state, true)`.

## File layout — CAP-1

The configuration is either one YAML file or a `conf.d/` directory with one file per room or domain (`heating.yaml`, `kitchen.yaml`). The directory's `*.yaml` and `*.yml` files are merged at load time, in lexical order. Validation reports every error at once:

```
conf.d/heating.yaml:42: output "boiler", policy "night-cutoff": unknown reference "cutof_window"
```

## Test fixtures (Go tests, not configuration)

Scenarios are YAML fixture files under `code/` testdata, replayed by `go test` under a simulated clock (`ARCHITECTURE-SPINE.md` AD-14). They are never part of a rule configuration. A fixture holds three sections:

- `settings`;
- `config`, either a path relative to the fixture or an inline configuration;
- `scenarios`.

```yaml
settings:
  timezone: Europe/Paris
  latitude: 48.58                        # only if the config uses sun_below_horizon
  longitude: 7.75
config: ../../../../docs/functional/example.yml
scenarios:
  - name: home empty for 30 minutes
    at: "2026-11-02T15:00:00"            # simulated local time at start
    given:                               # initial input values
      trv_living_room: heat
      pir_living_room: { value: false, since: "2026-11-02T14:40:00" }
    events:                              # optional MQTT messages to inject
      - { topic: zigbee2mqtt/kitchen_switch_b, payload: { action: single } }
    expect:                              # output states at that instant
      boiler: ON
    then:                                # later steps, in order
      - set: { trv_office_temp: 6.5 }    # optional input changes
        at: "2026-11-02T15:10:00"        # clock advances to this instant
        expect:
          boiler: OFF
```

- **`given`** sets a value either directly, or as `{value, since}` to give the instant it was last set. On a derived state, `{value, since}` seeds its `since` history, for example `any_motion: { value: false, since: "…" }`.
- **A `then` step** first advances the clock to `at`, firing every deadline on the way. It then applies `set` as MQTT messages and plays `events` in order. It may also carry `events` of its own.
- **`expect`** checks the state or the number last commanded for each output.
- **The reference fixture** (`reference.yaml`) runs `docs/functional/example.yml` and holds the complete set of reference scenarios.
- **The latch fixture** (`latches.yaml`) holds an inline configuration with the `kitchen_level` latch above and the three-level button acceptance scenario (CAP-4).

## `explain` output — CAP-8

A value output shows its number and its source instead of policies, with `nil` when there is no value and `none` before the first publication:

```
thermostat_living_room_temp = 22.4 (current: 22.3)
  value: living_room_temp
```

```
$ events2mqtt explain boiler
boiler = OFF (current: OFF)
  [1] frost-protection  frost_risk          -> FALSE
  [2] night-cutoff      cutoff_window       -> TRUE   <- decides
  [3] empty-home        not home_presence   -> FALSE  (ignored)
  [4] valve-demand      heat_demand         -> TRUE   (ignored)
```

- **"current"** is the state last commanded.
- **Values:** every policy is evaluated for the trace and shows `TRUE` or `FALSE`.
- **Deciding policy:** marked `<- decides`. Policies after it are marked `(ignored)`. When `default` decides, no policy carries the marker.
- **Holds:** a decision held back by `min_duration` shows the requested state. When a policy decides, its marker becomes `<- decides <state>, held until <instant>`. When `default` decides, a last line `default -> <state>  held until <instant>` is added. The header shows the held state:

  ```
  fan = low (current: low)
    [1] humid     humidity > 70   -> TRUE   <- decides high, held until 2026-12-30T15:06:00+01:00
    [2] presence  motion          -> TRUE   (ignored)
  ```
- **Header:** `explain` and `status` show the effective time zone.
- **Exit codes:** commands exit 0 on success, 1 on a validation or runtime error, and 2 on a usage error.

## Identifier mapping from the study

| Study | Spec |
|---|---|
| `chaudiere`, `relais_chaudiere` | `boiler`, `boiler_relay` |
| `coupure-nocturne`, `appartement-vide`, `demande-tetes` | `night-cutoff`, `empty-home`, `valve-demand` |
| `plage_coupure`, `demande_chauffage`, `presence_appart` | `cutoff_window`, `heat_demand`, `home_presence` |
| `cuisine_niveau` (`off`, `faible`, `fort`) | `kitchen_level` (`off`, `low`, `high`) |
| `cuisine_a`, `cuisine_b`, `inter_cuisine_a`, `poussoir_cuisine` | `kitchen_a`, `kitchen_b`, `kitchen_switch_a`, `kitchen_pushbutton` |
| `lampe_cuisine_N`, `trv_salon`, `trv_chambre` | `kitchen_lamp_N`, `trv_living_room`, `trv_bedroom` |
| `interrupteur-b`, `veilleuse-nuit`, `nuit`, `mouvement_cuisine_recent` | `switch-b`, `night-light`, `night`, `recent_kitchen_motion` |
