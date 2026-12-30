# Rule configuration

The rules are written in YAML, in one file or in a `conf.d/` directory. `events2mqtt check [path]` validates them (see [commands.md](commands.md)); [example.yml](example.yml) is a complete reference configuration, [external-temperature.yml](external-temperature.yml) shows the value outputs, [sensor-fallback.yml](sensor-fallback.yml) shows named states, and [expressions.md](expressions.md) describes the expression language.

## Files and `conf.d/`

- A path that is a file is read as one configuration.
- A path that is a directory reads its `*.yaml` and `*.yml` files, without recursion, in lexical order. A directory with no such file is an error.
- The files are merged by kind: each one may hold any of `inputs`, `derived`, `latches` and `outputs`. A split configuration behaves like the merged one.
- A name is unique across all files and all kinds (input, derived state, latch, output). A second definition is an error that points at it and names the first one.
- Each file is a single YAML document.

## Strict decoding

Anything that is not part of the model is an error: an unknown key at any level (`scenarios:` included), a value of the wrong YAML kind (a sequence where a mapping is expected), a duplicate key in one mapping, a second YAML document in a file, and merge keys (`<<`).

## Errors

Every error is reported at once, never only the first, sorted by file then line:

```
file:line: item path: message
```

The item path is one of `top level`, `input "x"`, `derived "x"`, `latch "x"`, `latch "x", event "e"`, `latch "x", transition 2`, `output "x"` or `output "x", policy "p"`. An error inside an expression ends with its position in the expression, `(expression line:column)`. An item that reads a derived state or another item that already failed is skipped silently, since the cause is reported.

## Names

A name matches `[A-Za-z_][A-Za-z0-9_]*`. It cannot be an expression function (`any`, `all`, `duration`, `since`, `time_between`, `sun_below_horizon`), `state_age`, or an expression keyword (`not and or in matches contains startsWith endsWith true false nil let if`).

## Inputs

```yaml
inputs:
  trv_living_room:
    topic: zigbee2mqtt/trv_living_room
    field: running_state
    type: string            # bool | number | string
    values: [heat, idle]    # optional, strings only
```

`topic` and `field` are required and not empty; the topic holds no `+` or `#`. `values` are unique, non-empty strings. A comparison with the wrong type or an undeclared value is refused at load.

## Derived states

```yaml
derived:
  heat_demand: any(trv_living_room == "heat", trv_bedroom == "heat")
```

An expression returning a bool, a number or a string. It reads inputs, latches and other derived states, never `state_age`. Derived states are ordered by dependency; a cycle is reported once, naming its members.

## Latches

```yaml
latches:
  kitchen_level:
    values: [off, low, high]   # unique, not empty
    initial: off               # one of the values
    reset_after: 3h            # optional, a Go duration greater than 0
    events:
      press: {topic: zigbee2mqtt/kitchen_pushbutton, field: action, equals: single}
    transitions:               # first match wins
      - on: press              # a declared event
        from: [off]            # not empty, among the values
        to: low                # among the values
      - on: press
        from: [low]
        when: state_age < duration("1s")   # optional, a bool
        to: high
```

A transition `when` reads inputs, latches and `state_age`, never a derived state. `state_age` exists in no other expression.

Latches follow these rules (expiry on every evaluation, events on each non-retained message):

- **Expiry.** Before anything else, a latch that has transitioned at least once, whose value differs from `initial` and whose `reset_after` has elapsed returns to `initial`. Its `changed_at` becomes the expiry instant (`changed_at + reset_after`), not the current time. This also applies to a value restored after a restart, on the first evaluation. A latch already at `initial` is left alone. After an expiry, `state_age` counts from the expiry instant.
- **Events.** A message fires a latch event when its topic equals the event's `topic` and its top-level `field` is a JSON string equal to `equals`. Anything else (invalid JSON, a missing field, a non-string value, another value) is ignored silently. A retained message updates inputs but never fires an event.
- **One transition per message.** Each latch takes at most one transition per message: the first, in list order, whose event fired, whose `from` contains the current value and whose `when` is absent or true. A `when` that fails at run time logs a warning naming the latch and counts as false. A transition to the current value still counts: it restarts `state_age` and `reset_after`.
- **What `when` reads.** Inputs as updated by the message, latch values as they were before it (after expiry), so one message never chains two latches, and `state_age`, the time since the latch's last transition. `state_age` is the maximum duration for a latch that never transitioned.

## Outputs

An output is of one of two kinds. A *state output* is commanded one of its [states](#states) by its policies. A *value output* publishes a number (see [Value outputs](#value-outputs)); it is the one that has a `value` key.

```yaml
outputs:
  boiler:
    topic: zigbee2mqtt/boiler_relay/set
    states:                    # required, see below
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF               # a state name
    min_duration:              # optional, a minimum duration for each state
      ON: 5m
      OFF: 5m
    observed: boiler_relay_state   # optional, the input that reports the device
    policies:                  # evaluated in order, the first true one decides
      - name: night-cutoff     # unique within the output
        when: cutoff_window    # a bool
        state: OFF             # a state name
```

A policy `when` reads inputs, latches and derived states, never `state_age`.

### States

`states` is required on a state output. It names each state and gives the JSON object to send for it; `default` and the `state` of the policies refer to these names ([sensor-fallback.yml](sensor-fallback.yml)):

```yaml
    states:
      local: {temperature_sensor_select: local_temperature}
      remote: {temperature_sensor_select: remote_temperature}
```

- An output has at least two states, and any number of them.
- A state name follows the [rule of the names](#names), is case-sensitive, and cannot be `none`, which `explain` and `status` use for an output with no command yet. It is only unique within its output.
- A state sends at least one key. A value is a string, a boolean or a finite number; `null`, lists and nested objects are refused. Only `true` and `false` are booleans: unquoted `ON`, `OFF`, `on`, `off`, `yes` and `no` are strings, so `{state: ON}` is sent as `{"state":"ON"}`, the format Zigbee2MQTT expects.
- The payload is built once, at load, with its keys in alphabetical order.
- `explain`, `status`, the log and the state file hold the name of the state, not its payload.

### `observed`

`observed` names the input that reports what the device really does. The engine compares each of its reports with the value that the commanded state has under the key named like the input's `field`. With `field: temperature_sensor_select` and the states above, a report `local_temperature` while the output is commanded `remote` sends the whole payload of `remote` again, once per report.

The input is a `string` or a `bool`. A `number` is refused: a device that rounds it would never report the value it was sent, and would receive the command again on every report. The rules are also refused unless:

- every state has the key, with a value of the type of the input;
- the states do not all give it the same value (some may share one, and `observed` then does not tell them apart);
- when the input declares `values`, they include the value of every state.

A report of a value that the input does not list in `values` is ignored with a warning, like any undeclared value, and sends nothing.

### `min_duration`

`min_duration` protects a device against short cycling: it gives the minimum duration of each state, by name.

```yaml
    states:
      heating: {state: ON}
      idle: {state: OFF}
    default: idle
    min_duration:
      heating: 10m
      idle: 15m
```

It is optional, and only accepted on a state output. Each key names a declared state and each value is a Go duration greater than 0. A state that is not listed has no minimum duration.

A change of state is held until the *current* state has lasted its minimum duration, counted from the instant the output last changed (`changed_at`), whatever the requested state. With the values above, a request for `heating` made 5 minutes after the output turned `idle` is applied 10 minutes later. The state requested at the end of the hold is the one that applies: if the request has ended meanwhile, nothing is sent, and if another state is requested by then, that one is sent. The duration keeps counting across a restart. An output that was never commanded is not held. Without a state file, however, the first evaluation at startup runs before any message has arrived and commands `default` at once (unless a policy is already true without any input), so the minimum duration of that state then holds the first request. A hold ends exactly at `changed_at` plus the duration; the engine wakes up at that instant. A re-send triggered by `observed` and the publication on reconnection are not changes, so a hold never delays them.

`explain` shows a held decision with the requested state and the end of the hold (RFC 3339, in the effective time zone). The header shows the state that is kept. For example, with this fan:

```yaml
inputs:
  humidity: {topic: zigbee2mqtt/bathroom_sensor, field: humidity, type: number}
  motion: {topic: zigbee2mqtt/bathroom_motion, field: occupancy, type: bool}

outputs:
  fan:
    topic: zigbee2mqtt/bathroom_fan/set
    states:
      off: {speed: off}
      low: {speed: low}
      high: {speed: high}
    default: off
    min_duration:
      low: 10m
    policies:
      - {name: humid, when: humidity > 70, state: high}
      - {name: presence, when: motion, state: low}
```

a change to `high` requested while the fan is held in `low` reads:

```
fan = low (current: low)
  [1] humid     humidity > 70   -> TRUE   <- decides high, held until 2026-12-30T15:06:00+01:00
  [2] presence  motion          -> TRUE   (ignored)
```

When `default` is the one that requests the change, a last line says so:

```
fan = low (current: low)
  [1] humid     humidity > 70   -> FALSE
  [2] presence  motion          -> FALSE
  default -> off  held until 2026-12-30T15:06:00+01:00
```

A configuration that defines nothing (no item in any file) is refused.

### Silent sensors

events2mqtt has no timeout of its own: an input keeps the last value received, however old. To react to a sensor that stopped reporting, read its [availability](https://www.zigbee2mqtt.io/guide/configuration/device-availability.html), which Zigbee2MQTT publishes, retained, as `{"state":"online"}` or `{"state":"offline"}` on `zigbee2mqtt/<device>/availability`. It is disabled by default, and a battery-powered device is only declared offline after 25 hours by default. To enable it with a timeout of 6 hours, in the configuration of Zigbee2MQTT:

```yaml
availability:
  enabled: true
  passive:
    timeout: 360   # minutes, for battery-powered devices
```

The timeout applies to every battery-powered device: one that stays quiet for longer than that in normal use is declared offline too.

### Converting a v1 configuration

Since version 2.0.0, a state output without `states` is refused. To keep the behavior of v1, add these two states to each state output; `default`, the policies and `observed` stay as they are:

```yaml
    states:
      ON: {state: ON}
      OFF: {state: OFF}
```

The keys `min_on` and `min_off` no longer exist and are refused as unknown keys. Replace them with [`min_duration`](#min_duration), where `min_on` becomes the duration of `ON` and `min_off` the one of `OFF`. For example, `min_on: 10m` and `min_off: 15m` become:

```yaml
    min_duration:
      ON: 10m
      OFF: 15m
```

An output that had only one of the two keys lists only that state.

Keep the names `ON` and `OFF` if the saved state must carry over. After a state is renamed, a saved command under the old name is dropped with a warning at startup. The state decided from the saved inputs is then sent at once, even if the previous one had not lasted its minimum duration, and its own minimum duration starts from zero.

With `observed`, v1 compared the report with `ON` or `OFF` whatever the `field` of the input. Each state now needs a key of that name: when the field is not `state`, add it with the value `ON` or `OFF`, for example `ON: {state: ON, state_l1: ON}` for the field `state_l1`. The key is sent with the rest of the payload; `ON: {state_l1: ON}` is enough for a device that takes it alone.

Value outputs do not change. The state file of v1 is still read: the saved commands, and the minimum durations counted from them, carry on as long as the states keep the names `ON` and `OFF`.

### Value outputs

A value output copies a number to a device, for example the temperature of a room thermometer to a thermostatic valve ([external-temperature.yml](external-temperature.yml)):

```yaml
outputs:
  trv_living_room_temp:
    topic: zigbee2mqtt/trv_living_room/set
    value: living_room_temp              # a number: an input or a derived state
    field: external_temperature_input    # the JSON key of the payload
    refresh: 30m                         # optional, a Go duration of at least 1m
```

- `value` and `field` are both required. `value` is the bare name of an input of type `number` or of a derived state that returns a number, never an expression: declare a derived state to compute one, for example `(thermo_1 + thermo_2) / 2`.
- `states`, `default`, `policies`, `min_duration` and `observed` are refused on a value output, and `field` and `refresh` are refused without `value`.
- The payload is a JSON object with the single key `field`, for example `{"external_temperature_input":22.4}`. The number is not rounded: a computed value may read `22.400000000000002`.
- It is published when it differs from the last number published, on reconnection, and, with `refresh`, when that long has passed since the last publication, so that a device which expects a regular reading keeps receiving it. A change restarts the count. The minimum of `refresh` is 1 minute, longer than a full cycle of retries of a command.
- With no rounding, a tiny difference in a computed value counts as a change and sends a message.
- While the value is `nil` (a sensor that never reported) or not finite (a division by zero), nothing is published, on any occasion, and the last published number is kept. A value that is not finite logs a warning naming the output. A value that comes back after its refresh was due is sent at once. A value missing at a (re)connection is sent when it returns, even if it is the number last published.

## Time deadlines

The engine wakes up on its own at the next instant the result of a rule may change, with no polling. Each of these reports its next change:

- `since(name, value)` compared with a duration, at the instant the comparison flips;
- `time_between`, at the next occurrence of either bound in the time zone;
- `sun_below_horizon`, at the next sunrise or sunset (shifted by the offset); in a polar day or night with none within a year, it reports nothing;
- a latch whose `reset_after` is running, at the instant it expires;
- an output held by its `min_duration`, at the end of the hold;
- a value output with a `refresh` and a value to send, that long after its last publication.

The engine wakes up at the earliest of them. A deadline may come early, never late. Time functions inside a latch transition `when` report nothing: a latch condition is evaluated only when a message arrives. After a wake-up the rules are evaluated like after a message.

## Daylight saving time

Durations (`since`, `reset_after`, `min_duration`) count on absolute time. The wall-clock bounds of `time_between` do not: a bound whose time of day falls in the hour skipped in spring (02:00 to 03:00 in Europe/Paris) or repeated in autumn is refused at load, as `file:line: item path: message`, naming the bound, the zone and the transition. A bound at the end of that hour (03:00 in Europe/Paris) is accepted. The transitions are looked up for the years 2025 to 2050. With the UTC zone nothing is refused.

## Coordinates

An expression calling `sun_below_horizon` is refused when `EVENTS2MQTT_LATITUDE` and `EVENTS2MQTT_LONGITUDE` are not set.

## How the rules are evaluated

The engine evaluates the rules on every input message, time deadline and (re)connection, always in the same order:

1. Latches whose `reset_after` has elapsed expire (see Latches). The message then updates every input mapped to its topic. The payload must be a JSON object and `field` a top-level key. A payload that is not valid, a missing field, a value of the wrong type or a string that is not in the declared `values` leaves the last value in place and logs a warning naming the input. A message on a topic no input uses is ignored silently. Retained messages update inputs like any other.
2. Latch events of the message are applied (see Latches). Derived states are computed in dependency order. A derived state that fails at run time (for example arithmetic on a never-seen input) logs a warning and is `nil`, so a condition that reads it does not match.
3. Each state output evaluates all its policies in order. The first policy whose `when` is true decides; when none is, `default` decides. Later policies are still evaluated for the trace, but are ignored.
   The `min_duration` hold is then applied to the decision (see Outputs): the desired state of an output is the one after the hold.
4. A state output publishes a command when the desired state differs from the last command (an output with no command yet always differs), when the output's `observed` input receives a valid report that differs from the last command (see [`observed`](#observed)), or on reconnection, which publishes every output (a value output without a value publishes when its value returns). A report that differs re-sends the last command once per report, and does not change the instant of the last command. The payload is the JSON object of the state (see [States](#states)). A value output publishes its number as described in [Value outputs](#value-outputs).

A bad payload gives one warning for each input mapped to the topic. The engine returns warnings and does not log them; the service logs them. An `Inspect` evaluation (used by `status` and `explain`) computes everything but publishes nothing and changes nothing.

The `since()` history of an input, a latch or a derived state survives a restart. The state file also holds the last value of every derived state, so a derived value that changed while the service was down is seen as a transition by the first evaluation after the restart, and `since()` counts from that evaluation. A state file written by an older version has no derived values and loads without a warning; the first evaluation then sees no transition.

An input that has never received a valid message is `nil` (see [expressions.md](expressions.md)).

## Persisted state

The state lives in `EVENTS2MQTT_STATE_FILE`, a JSON file with a `version` field. `run` is the only command that writes it, after every step that changes the state and when it stops, never in dry-run; `status` and `explain` only read it. The file holds the value and `changed_at` of every input that was seen, every latch that changed and every output that was commanded (the name of the commanded state for a state output, or the last published number for a value output), every `since()` instant as `{name, value, at}` and the last value of every derived state as `{name, value}`. Instants are RFC 3339 with the offset of the effective time zone. A never-seen input is absent. The writer replaces the file atomically (temporary file, fsync, rename), so `status` and `explain` never read a half-written file. When the rename is refused (a single-file bind mount: `EBUSY`, `EXDEV`) it rewrites the file in place with an fsync, which is not crash-safe: a crash during that write can leave a truncated file, read as unreadable at the next start. A file with an unknown `version` is copied to `<state file>.bak-v<version>` before the first save overwrites it. At startup `run` removes the `<state file>.tmp-*` files a crash left behind. See [commands.md](commands.md#run) for the details of `run`.

At load, an entry that no longer matches the rules (unknown name, undeclared latch value, changed input type, an output that changed kind, a saved state that is no longer declared) is dropped with one warning and the rest is kept. An unreadable file or an unknown version gives a warning and an empty start. A restored value has no age limit.
