# Known behaviors

These behaviors follow from the model. They are not bugs, and the engine does not work around them.

## A latch keeps its value until a transition or its `reset_after`

A switch modelled as a latch holds its value after the button is released. If a rule turns a lamp on from a motion sensor at night and a manual switch is turned off right after the motion, the lamp stays on until the motion rules say otherwise, because a lower policy takes over. To allow forcing an output off, use a latch with three values (`auto`, `on`, `off`) and put a policy for the forced-off value at the top of the list: the first true policy wins.

## Service restart

The state file (`EVENTS2MQTT_STATE_FILE`) is restored at startup, as if the service had never stopped: latch values, input values, `since` instants, and minimum durations of states (`min_duration`) all carry on. A latch whose `reset_after` elapsed during the downtime comes back reset.

Without a state file, as on a first start or after the file is lost, inputs are `nil` and latches are at their `initial` value, so every switch reads its initial value. `since(x, true)` is infinite until `x` first becomes true.

The `since` history of a derived state is saved like the others, together with the derived value. A derived value that changed while the service was down is recorded at the first evaluation after the restart, not at the instant of the change.

## Motion sensor delay

Zigbee2MQTT motion sensors set `occupancy` back to `false` after their own delay, often 60 to 90 seconds and configurable in Zigbee2MQTT. A threshold such as "3 minutes" in `since(x, true)` counts from that return to `false`, not from the motion itself.

## Buttons with native multi-click

Many Zigbee buttons detect double presses themselves. They then send `double` instead of two close `single` actions. The engine acts on every press immediately and never waits to tell a single press from a gesture. To get a multi-level behavior, either disable multi-click in Zigbee2MQTT or map the transition you want to the `double` action.

## Negations on a silent input

Before its first value, an input is `nil`, and every comparison with it is false. A negation is therefore true: `not pir_kitchen` and `trv_office != "heat"` hold while the sensor has never reported. Write policies with this in mind, or test `== nil` explicitly (see [expressions.md](expressions.md)).

## Manual change on an observed actuator

When an output is linked through `observed`, the engine cannot tell a lost command from someone pressing the device's own button. In both cases it publishes its last command again, whole, as soon as the device reports a value that differs from the one of the commanded state. A manual override must therefore bypass the relay physically.

States that share the value being compared cannot be told apart: with `high: {state: ON, brightness: 254}` and `soft: {state: ON, brightness: 20}`, a report `ON` matches both, and the brightness is not compared. A reported value that the input does not list in `values` is ignored with a warning, and sends nothing.

## Silent sensor behind a value output

A [value output](configuration.md#value-outputs) knows the last reading of its sensor, not its age. When a thermometer goes silent, its last temperature stays the value: it is sent again on reconnection, after a restart and, with `refresh`, at each period, so a thermostatic valve keeps regulating on it. To switch the valve back to its internal sensor, add a state output driven by the availability of the thermometer ([sensor-fallback.yml](sensor-fallback.yml), and [Silent sensors](configuration.md#silent-sensors)). A silent sensor is only detected as late as Zigbee2MQTT declares it offline, and the value output keeps sending the last temperature meanwhile. When the thermometer returns and the valve is switched back to it, the valve uses the last temperature it received until the next change or `refresh`.

## Refresh after a restart

The instant of the last publication is not saved. After a restart, `refresh` counts from the publication made on connection, or, when there is no value then, from the one made when it returns.

## Commands during a broker outage

Commands decided while the broker is unreachable are dropped, not queued. On reconnection every output is published once (a value output without a value publishes when its value returns), which brings the devices back in line with the current decision. A publish that fails while the connection is up, or that the broker does not acknowledge, is retried after 2, 4, 8 and 16 seconds (5 attempts in all). Then the service logs one error naming the output and its topic and stops until the next decision or value change, the next differing `observed` report, a due `refresh` or the next reconnection. A retry is dropped if the connection is down, and never happens in dry-run. A broker that stays connected but stops reading while a command is being sent, for more than 2 seconds, has its connection dropped; the usual reconnection follows. Commands queued or sent but not yet acknowledged when the connection drops are dropped and never sent on the next connection: the service reconnects with a fresh MQTT client, and the publication on reconnection brings the devices back in line. After a failed attempt, or a connection that dropped within 3 seconds of completing its subscription or never completed its subscription, the attempts wait 2 seconds, doubling up to 10 minutes; the delay resets after a connection that stayed up for 3 seconds, and the next attempt is then made at once. A resubscription that gets no answer within 10 seconds is retried the same way, but a subscription the broker refuses still stops the service, also after a reconnection. The 2-second write timeout also bounds each hand-off to the connection: a hand-off that times out while the connection is up is a failed attempt and is retried, and a subscription hand-off that fails after 2 seconds is fatal on the first connection.

A value output has no `observed`, so set a `refresh` on it: without one, a command the device missed is not sent again until the value changes or the service reconnects.

## Minimum duration after a broker outage

`min_duration` counts from the instant the engine decides a state, not from the instant the device receives it. A command decided during an outage is dropped, then published on reconnection, but the duration has been counting since the decision. For example, with `min_duration: {ON: 5m, OFF: 30m}`, a boiler whose `OFF` is decided at 12:05 during an outage, and only received at 12:33, may be turned on again at 12:35: it was off for 2 minutes instead of 30. A command acknowledged after several attempts has the same effect, on a shorter scale. No message arrives during an outage, so this only concerns a decision made at a deadline, such as the end of a hold or a time function, or just before the connection was lost.

## Output left ON when the service stops

If the service stops while a relay is `ON`, the relay keeps its state. For a boiler this means heating indefinitely. There is no fail-safe in v1: it would need either a periodic republication of the desired state with an expiry timeout on the relay side, if its firmware supports one, or a watchdog that cuts the relay when the service stops responding. Treat this as an accepted risk and protect the device physically where it matters.

## Daylight saving time

Durations (`since`, `reset_after`, `min_duration`) count on absolute time, so daylight saving time does not affect them. Only the wall-clock bounds of `time_between` are affected. In Europe/Paris, 02:00 to 03:00 does not exist in spring and occurs twice in autumn, so a bound in that hour would start at an undefined time or make the range true twice. The configuration is refused at load instead.

## Plaintext connection

v1 connects to the broker without TLS, so the credentials travel in plaintext. Keep the broker on a trusted network.
