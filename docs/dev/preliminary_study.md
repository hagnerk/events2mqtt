# Events2mqtt - MQTT rule engine

Design documentation for a home automation engine driven by declarative rules, communicating exclusively over MQTT (Zigbee devices via Zigbee2MQTT), configured in YAML and fully operable from the command line.

## Table of contents

1. Goals
2. Existing alternatives
3. Principle: desired state rather than events
4. Configuration model
5. Time handling
6. Engine main loop
7. Complete annotated example
8. Debugging tools
9. Behaviors to be aware of
10. Implementation notes

---

## 1. Goals

- Control MQTT actuators (boiler relay, lamps) based on sensors (thermostatic radiator valves, motion sensors, switches) and the time of day.
- Handle rules that overlap or seem contradictory (for example "the boiler turns on if a valve requests heat" and "the boiler is always off at night") without unpredictable behavior.
- Stay readable and maintainable as the number of rules grows.
- Run without a graphical interface, in a container on a Proxmox hypervisor managed from the CLI.

## 2. Existing alternatives

| Tool | Configuration | Notes |
|---|---|---|
| Home Assistant | YAML possible (packages) | Comprehensive but heavy, designed around the web UI, "trigger → conditions → actions" model |
| openHAB | Text files (`.things`, `.items`, `.rules`) | Closest fit without writing code, heavy Java stack, imperative event-driven model |
| Node-RED | Graphical | Out of scope |
| Zigbee2MQTT bindings | Direct links between devices | No logic, but keeps working even when the server is down |

These tools mostly rely on a "when X happens, do Y" model, which is precisely the source of conflicts between rules. Hence the choice of a custom engine written in Go, based on a different model.

## 3. Principle: desired state rather than events

### The problem with the event-driven model

With two rules "valve open → turn the boiler on" and "night → turn the boiler off", the outcome depends on the order in which events arrive. The behavior becomes impossible to predict and to debug.

### The chosen model: reconciliation

The engine works as a reconciliation loop (in the spirit of Kubernetes):

1. It maintains the current state of all inputs (last known value of each sensor).
2. On every input change or time deadline, it recomputes the desired state of each actuator from this global state and the current time.
3. It only publishes to MQTT when the desired state differs from the current state.

### Priority by order

Each actuator has an ordered list of policies. The first one whose condition is true wins, like in a firewall. If none applies, the default value is used.

Priority is therefore not an abstract notion: it is the position in the list. Two "contradictory" rules no longer are; they simply have a visible order.

## 4. Configuration model

The configuration is built on four concepts.

### Inputs (`inputs`)

Map an MQTT topic and a message field to a typed variable. The type (`bool`, `number` or `string`) is declared, and a string input may list its allowed values.

```yaml
inputs:
  trv_salon:
    topic: zigbee2mqtt/trv_salon
    field: running_state
    type: string
    values: [heat, idle]
```

At startup, validation rejects a comparison with the wrong type or with an undeclared value (`trv_salon == "hot"`). At runtime, a message that does not match the declaration is ignored: the input keeps its last valid value and a warning is logged.

Until its first message, an input is `nil` and every comparison with it is false. `any(...)` is therefore true as soon as one valve reports `heat`, while `all(...)` stays false until every valve does. A rule can test `== nil` explicitly when a silent sensor should count.

### Derived states (`derived`)

Named, reusable expressions computed from inputs, latches, other derived states and the current time. They keep policies readable.

```yaml
derived:
  demande_chauffage: any(trv_salon == "heat", trv_chambre == "heat")
  plage_coupure: time_between("23:00", "06:00")
```

### Latches (`latches`)

Turn a one-off event (a button press) into a lasting state ("manual mode enabled"). Without them, we would fall back into the event-driven model.

```yaml
latches:
  cuisine_a:
    values: [off, on]
    initial: off
    reset_after: 3h
    events:
      press:
        topic: zigbee2mqtt/inter_cuisine_a
        field: action
        equals: single
    transitions:              # evaluated in order, first match wins
      - on: press
        from: [off]
        to: on
      - on: press
        from: [on]
        to: off
```

A latch always uses this single syntax: named events and an ordered list of transitions. A toggle is simply two transitions.

#### Levels versus edges

Inputs and derived states are **levels**: values that last over time ("it is night", "the valve requests heat"), which can be asked "is this true right now?" at any moment. A button press is an **edge**: something that happens at an instant and must be consumed exactly once.

This is why a button cannot be a derived state. If "short press" were a derived value, it would stay true until the next press and its effect would be replayed on every evaluation of the loop. Latches are the only place where events are consumed: they act as the bridge between edges and levels, so output policies only ever read levels.

#### Example: multi-press button with conditional transitions

A latch can define transitions that depend on its current value and on how long it has been in that value. The engine exposes `state_age` in the context of each latch: the time elapsed since its last transition. A transition's `when` may read `state_age`, inputs and latches, but not derived states.

Desired behavior for a single push button:

- one press while off turns one lamp on;
- a second press within one second turns more lamps on;
- any further press (after one second, or once at full level) turns everything off.

```yaml
latches:
  cuisine_niveau:
    values: [off, faible, fort]
    initial: off
    reset_after: 3h
    events:
      press:
        topic: zigbee2mqtt/poussoir_cuisine
        field: action
        equals: single
    transitions:              # evaluated in order, first match wins
      - on: press
        from: [off]
        to: faible
      - on: press
        from: [faible]
        when: state_age < duration("1s")
        to: fort
      - on: press
        from: [faible, fort]
        to: off
```

Transitions follow the same rule as output policies: an ordered list where the first match wins. The second transition only applies within one second of entering `faible`; past that point, the third one takes over and turns everything off. Every combination of state and timing is covered, so no press is ever silently ignored.

Note that the double press is not detected as a separate gesture. Detecting "two presses within one second" would force the engine to wait one second after every press before acting. Here, the first lamp turns on immediately and the second press simply upgrades the level.

The outputs then just read the latch:

```yaml
outputs:
  lampe_cuisine_1:
    topic: zigbee2mqtt/lampe_cuisine_1/set
    default: OFF
    policies:
      - name: niveau
        when: cuisine_niveau in ["faible", "fort"]
        state: ON

  lampe_cuisine_2:
    topic: zigbee2mqtt/lampe_cuisine_2/set
    default: OFF
    policies:
      - name: niveau-fort
        when: cuisine_niveau == "fort"
        state: ON
```

Hardware caveat: many Zigbee buttons detect double presses themselves. They then never send two close `single` actions, but wait briefly and send a `double` instead. With such a device, either disable its multi-click detection if Zigbee2MQTT exposes that option, or use its `double` action for the transition to `fort`.

### Outputs (`outputs`)

Each actuator declares its command topic, its default value and its ordered list of policies. The engine publishes `{"state":"ON"}` or `{"state":"OFF"}`, the JSON Zigbee2MQTT expects. `state: ON` is shorthand for `{state: ON}`, so that later versions can publish objects with more fields, such as `{state: ON, brightness: 80}` for a dimmable lamp, without breaking existing configurations. Zigbee2MQTT is the device abstraction: no per-device-type logic is needed in the engine.

```yaml
outputs:
  chaudiere:
    topic: zigbee2mqtt/relais_chaudiere/set
    default: OFF
    policies:
      - name: coupure-nocturne
        when: plage_coupure
        state: OFF
      - name: demande-tetes
        when: demande_chauffage
        state: ON
```

An output can only be defined once across the whole configuration, which guarantees that all the rules affecting it live in the same place.

### Functions available in expressions

| Function | Purpose |
|---|---|
| `any(a, b, ...)` | True if at least one argument is true |
| `all(a, b, ...)` | True if all arguments are true |
| `duration("30m")` | Builds a duration |
| `since(name, value)` | 0 while the input, derived state or latch `name` equals `value`, otherwise time elapsed since it stopped equalling it (infinite if it never did); only comparable with a duration |
| `time_between("23:00", "06:00")` | True if local time falls within the range (handles midnight crossing) |
| `sun_below_horizon(offset)` | True if the sun is below the horizon, with an optional offset |

### File layout

For a growing configuration, a `conf.d/` directory with one file per room or domain (`chauffage.yaml`, `cuisine.yaml`), merged at load time. Every name is defined only once across all files, and an unknown key refuses to start.

## 5. Time handling

### Time is an input like any other

A state such as `plage_coupure` depends on the current time. The difference with a sensor is that nothing publishes an MQTT message at 11 PM: the engine has to wake itself up to recompute.

### Option 1: periodic tick

A full re-evaluation every minute. Simple and cheap (a few dozen policies evaluate in microseconds), but precision is limited to the tick period.

### Option 2: computed deadlines (chosen)

Each time-based function reports, when evaluated, the moment its value may change:

- `time_between("23:00", "06:00")` evaluated at 9:14 PM returns `false` and the deadline 11:00 PM.
- `since(pir_cuisine, true) < duration("3m")` after a motion ending at 6:02 PM returns `true` and the deadline 6:05 PM.

The engine keeps the nearest deadline and schedules a wake-up at that moment. Benefits: precise transitions, no needless wake-ups, and natural support for timeouts (turning a lamp off 3 minutes after the last motion).

There is no safety tick: the engine wakes only on MQTT messages and reported deadlines. A function that fails to report its deadline is a bug that the test scenarios must catch.

### Sunrise and sunset

Computed locally from the coordinates set in environment variables, using the `github.com/nathan-osman/go-sunrise` library. Often more relevant than a light sensor for detecting nightfall, and integrated into the same deadline mechanism.

## 6. Engine main loop

```go
for {
    select {
    case msg := <-mqttCh:
        trigger = engine.Message(msg)
    case <-reconnectCh:
        trigger = engine.Reconnect()
    case <-timer.C:
        trigger = engine.Deadline()
    }

    state, result = engine.Step(compiled, state, clock.Now(), trigger)
    publish(result.Publications)
    resetTimer(result.Deadline)
}
```

### Role of `state`

`state` is the snapshot of the world the computation starts from: the last value of each sensor, the value of each latch, and the last command sent to each output. Only the loop holds it; `Step` is a pure function that returns a new one.

### Role of `Step`

On each call:

1. Applies the message, if any, to inputs and latches, and evaluates derived states from `state` and the current time.
2. For each output, walks through the policies in order and keeps the first one that applies.
3. Compares the desired state to the current state and publishes only the differences (honoring `min_on` and `min_off`).
4. Returns the nearest time deadline encountered during evaluation.

### Role of `select`

It computes nothing: it waits for an MQTT message, a reconnection or the timer expiring. In every case, `Step` recomputes everything.

```
wait (MQTT, reconnect or timer) -> Step -> publish, save, reset timer -> wait -> ...
```

### Observed output state

An actuator that publishes its own state (the boiler relay on `zigbee2mqtt/relais_chaudiere`) can be declared as an input and linked to its output through `observed`. When the relay reports a state different from the last command, the engine sends that command again, once per report. A lost message is corrected this way; a press on the relay's physical button is undone too, since the two cannot be told apart.

## 7. Complete annotated example

The `docs/functional/example.yml` file provided with this documentation contains a complete configuration. Here is its logic.

### Hardware

- Three Sonoff TRVZB thermostatic radiator valves (living room, bedroom, office), `running_state` field set to `heat` or `idle`.
- A Zigbee relay controlling the boiler.
- Three motion sensors (kitchen, living room, entrance), `occupancy` field.
- Four lamps in the kitchen.
- Two switches: A controls lamps 1 and 2, B controls lamps 3 and 4.

### Boiler

```yaml
policies:
  - name: coupure-nocturne       # 1. always off from 11 PM to 6 AM
    when: plage_coupure
    state: OFF
  - name: appartement-vide       # 2. off when no motion for 30 min
    when: not presence_appart
    state: OFF
  - name: demande-tetes          # 3. on if a valve requests heat
    when: demande_chauffage
    state: ON
# otherwise: OFF (default)
```

- `demande_chauffage` uses `any(...)`: a single valve requesting heat is enough. Replacing it with `all(...)` would require every valve to request heat at the same time.
- `presence_appart` is `since(mouvement, true) < duration("30m")`, where `mouvement` is `any(...)` over the three sensors.
- `min_on` and `min_off` set to 5 minutes protect the boiler against short cycling.
- A frost-protection rule sits at the top of the list and overrides every shutdown: the boiler turns on when any valve's `local_temperature` is below 7 °C.

### Lamps 1, 2 and 4

A single policy each: on if their switch's latch is `on`.

### Lamp 3

```yaml
policies:
  - name: interrupteur-b
    when: cuisine_b == "on"
    state: ON
  - name: veilleuse-nuit
    when: nuit && mouvement_cuisine_recent
    state: ON
```

Shared between switch B and a night light: at night (starting 20 minutes before sunset), it turns on by itself when motion has been detected in the kitchen within the last 3 minutes.

### Test scenarios

The scenarios of this example are not part of the configuration: they live in a Go test fixture (`code/internal/scenario/testdata/reference.yaml`) replayed by `go test` with a simulated clock. Each describes an initial state (`given`), events (`events`), expected results (`expect`), then changes over time (`then`). They cover in particular the 11 PM shutdown, the shutdown after 30 minutes of absence, frost protection, the night light turning off and switch B's action.

This example is verified only with simulated data: the scenarios above, and end-to-end runs against the development Mosquitto broker fed with simulated Zigbee2MQTT messages. It does not depend on any real installation.

## 8. Debugging tools

### Validation at startup

Unknown keys or references, inconsistent types, expressions that fail to compile, names defined twice: the service refuses to start rather than behave unexpectedly, and lists every error at once with its file and line. `events2mqtt check` runs the same validation without starting the service.

### `explain` command

Shows, for an output, the evaluation of each policy and which one decides.

```
$ events2mqtt explain chaudiere
chaudiere = OFF (current: OFF)
  [1] coupure-nocturne  plage_coupure        -> TRUE   <- decides
  [2] appartement-vide  not presence_appart  -> FALSE  (ignored)
  [3] demande-tetes     demande_chauffage    -> TRUE   (ignored)
```

Every policy is evaluated and shows its value. Policies after the deciding one are marked `(ignored)`, and a decision held back by `min_on`/`min_off` adds `held until <instant>`.

The same content is written to the logs every time an output changes state.

### `status` command

Lists every input, latch and output with its current value and the instant it last changed, plus every derived value, read from the state file without contacting the service.

The service itself starts with `events2mqtt run`; `events2mqtt` alone only prints help.

### Dry-run mode

Computes and logs decisions without publishing anything or writing the state file, to validate a new configuration alongside the current one.

## 9. Behaviors to be aware of

### Interaction on lamp 3

If switch B is turned off at night right after motion in the kitchen, lamp 3 stays on until 3 minutes after the last motion, since the night light takes over. To allow forcing it off, use a three-value latch (`auto`, `on`, `off`) with a forced-off policy at the top of the list.

### Service restart

As long as no sensor has reported motion, `since(mouvement, true)` is infinite: the boiler stays off after a restart until the first motion. Persisting the state of inputs and latches to disk avoids this (and also avoids resetting every switch to `off`). The first version persists this state and restores it without any age limit: a restored value is the last known value, as if the service had never stopped.

### Negations on a silent sensor

A comparison with an input that never reported is false, so its negation is true: `not pir_cuisine` holds while the sensor has never spoken.

### Motion sensor delay

Zigbee motion sensors switch `occupancy` back to `false` after their own delay, often 60 to 90 seconds and configurable in Zigbee2MQTT. Thresholds such as "3 minutes" are counted from that return to `false`, not from the motion itself.

### Boiler safety

If the service stops with the relay `ON`, the boiler heats indefinitely. Plan for periodic republication of the desired state with an expiry timeout on the relay side if the firmware supports it, or failing that, a watchdog script that cuts the relay when the service stops responding. This safeguard is not part of the first version and is accepted as a known risk.

## 10. Implementation notes

### Expression language

`github.com/expr-lang/expr` in Go: typing, compilation at load time, custom functions. CEL (`github.com/google/cel-go`) was considered and set aside. Time-based functions must be able to report their deadline back to the engine.

### Injected clock

Never call `time.Now()` inside functions: pass the time through a `Clock` interface. This is what makes test scenarios possible without waiting for real time. The production binary uses the real clock; the end-to-end test is a Go integration test that runs the engine in-process with a forged clock against the development Mosquitto broker, so the binary needs no test-only clock option.

### Time zone

Load the time zone set in `EVENTS2MQTT_TIMEZONE`, or else the system time zone, but only if one is actually configured: an Alpine container without one would silently run in UTC and shift every time range, so the service refuses to start instead. The binary embeds the time zone database. Durations are counted on absolute instants and are not affected by daylight saving time. Only the wall-clock bounds of `time_between` are: the 02:00-03:00 range does not exist in spring and occurs twice in autumn, so validation refuses a bound within it.

### Go timer

Since Go 1.23, `timer.Reset` is safe even if the timer expired without being read. The `go.mod` file declares `go 1.26.0`, which the MQTT client and the linter require anyway.

### Dependency graph

Recomputing every output on each event is sufficient at the scale of a home and guarantees that `explain` stays consistent. A dependency graph (which output reads which input) would only be a later optimization, and a potential source of subtle bugs for a negligible gain.

### Software settings and MQTT connection

Every software setting (broker host, port, credentials and other runtime settings) comes from environment variables. The YAML file only describes the rules and never holds a secret. The variables share the `EVENTS2MQTT_` prefix:

| Variable | Purpose | Default |
|---|---|---|
| `EVENTS2MQTT_CONFIG` | Path to the YAML file or to the `conf.d/` directory | required |
| `EVENTS2MQTT_STATE_FILE` | Path to the persisted state | required |
| `EVENTS2MQTT_MQTT_HOST` | Broker host | required |
| `EVENTS2MQTT_MQTT_PORT` | Broker port | `1883` |
| `EVENTS2MQTT_MQTT_USERNAME` | Broker user | none |
| `EVENTS2MQTT_MQTT_PASSWORD` | Broker password | none |
| `EVENTS2MQTT_MQTT_CLIENT_ID` | MQTT client identifier | `events2mqtt` |
| `EVENTS2MQTT_TIMEZONE` | IANA time zone name, such as `Europe/Paris` | system time zone, if configured |
| `EVENTS2MQTT_LATITUDE` | Latitude for sunrise and sunset | required if sun functions are used |
| `EVENTS2MQTT_LONGITUDE` | Longitude for sunrise and sunset | required if sun functions are used |
| `EVENTS2MQTT_DRY_RUN` | Compute and log decisions without publishing | `false` |
| `EVENTS2MQTT_LOG_LEVEL` | `debug`, `info`, `warn` or `error` | `info` |

The first version connects to the broker without TLS. When the connection drops, the engine reconnects automatically with backoff, subscribes again, then republishes the desired state of every output, since commands may have been lost during the outage.

### Alternative to YAML

If expressions become too complex, Starlark (`go.starlark.net`) offers a more expressive language while remaining sandboxed. For the needs described here, YAML plus an expression language is enough.