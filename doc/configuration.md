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
