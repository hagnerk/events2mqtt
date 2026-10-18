# Rule configuration

The rules are written in YAML, in one file or in a `conf.d/` directory. `events2mqtt check [path]` validates them (see the README); `doc/example.yml` is a complete reference configuration, and [expressions.md](expressions.md) describes the expression language.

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

```yaml
outputs:
  boiler:
    topic: zigbee2mqtt/boiler_relay/set
    default: OFF               # ON or OFF
    min_on: 5m                 # optional, greater than 0
    min_off: 5m
    observed: boiler_relay_state   # optional, a string input whose values include ON and OFF
    policies:                  # evaluated in order, the first true one decides
      - name: night-cutoff     # unique within the output
        when: cutoff_window    # a bool
        state: OFF             # ON or OFF, upper case
```

A policy `when` reads inputs, latches and derived states, never `state_age`.

A configuration that defines nothing (no item in any file) is refused. `ON` and `OFF` are case-sensitive.

## Coordinates

An expression calling `sun_below_horizon` is refused when `EVENTS2MQTT_LATITUDE` and `EVENTS2MQTT_LONGITUDE` are not set.

## How the rules are evaluated

The engine evaluates the rules on every input message, time deadline and (re)connection, always in the same order:

1. Latches whose `reset_after` has elapsed expire (see Latches). The message then updates every input mapped to its topic. The payload must be a JSON object and `field` a top-level key. A payload that is not valid, a missing field, a value of the wrong type or a string that is not in the declared `values` leaves the last value in place and logs a warning naming the input. A message on a topic no input uses is ignored silently. Retained messages update inputs like any other.
2. Latch events of the message are applied (see Latches). Derived states are computed in dependency order. A derived state that fails at run time (for example arithmetic on a never-seen input) logs a warning and is `nil`, so a condition that reads it does not match.
3. Each output evaluates all its policies in order. The first policy whose `when` is true decides; when none is, `default` decides. Later policies are still evaluated for the trace, but are ignored.
4. A command is published when the desired state differs from the last command (an output with no command yet always differs), when the output's `observed` input receives a valid report that differs from the last command, or on reconnection, which publishes every output. A report that differs re-sends the last command once per report, and does not change the instant of the last command. The payload is exactly `{"state":"ON"}` or `{"state":"OFF"}`.

A bad payload gives one warning for each input mapped to the topic. The engine returns warnings and does not log them; the service logs them. An `Inspect` evaluation (used by `status` and `explain`) computes everything but publishes nothing and changes nothing.

The `since()` history of an input or latch survives a restart. That of a derived state does not follow a change that happens while the service is down: the derived value is not saved, so the first evaluation after a restart cannot see the transition.

An input that has never received a valid message is `nil` (see `expressions.md`). `min_on`/`min_off` holds and time deadlines (including the instant a latch expires) are not applied yet: a latch that expires with no message in between is only reset by the next evaluation.

## Behavior tests

The behavior of the engine is tested with YAML fixtures under `code/internal/scenario/testdata/`, replayed by `go test ./internal/scenario` under a simulated clock. They are never part of a rule configuration. A fixture holds `settings`, `config` and `scenarios`. A scenario has `name`, optional `skip` (a reason; the scenario is reported as skipped), `at`, `given`, `events`, `expect` and `then`. A `then` step has `at`, `set` (input values sent as messages), `events` and `expect`.
