# Commands

The [README](../../README.md) lists the commands. This page describes what each one does. They are configured with the environment variables of [settings.md](settings.md).

## `run`

`events2mqtt run` starts the service. It stays in the foreground, logs on stderr and runs until it receives a signal. It starts in this order:

1. It reads the settings and loads the rules. Any error exits with `1`, with every problem on stderr.
2. It removes the `<state file>.tmp-*` files that a crash during a write left behind (only `run` does; `status` and `explain` never touch the disk), restores the state file and logs one warning for each entry it drops. When it dropped something, it saves the cleaned state right away.
3. It connects to the broker, subscribes to every topic an input or a latch event reads (QoS 1), then takes a first step that publishes every output once (a [value output](configuration.md#value-outputs) without a value publishes when its value is available). An unreachable broker, or one that refuses the connection, ends the start after 15 seconds with exit code `1`.

The broker credentials travel in plaintext: v1 has no TLS, so keep the broker on a trusted network.

From then on the service reacts to three things: a message on a subscribed topic, a deadline (the next instant at which a time function, a `min_duration` hold, a latch `reset_after` or the `refresh` of a value output changes the outcome) and a reconnection. A command is the JSON object of the decided state for a [state output](configuration.md#states), and the number under the output's `field` for a [value output](configuration.md#value-outputs); it is sent at QoS 1 without the retain flag. A command is sent only when the decision or the value changes, when the `observed` input reports another state, on reconnection, or when a `refresh` is due. Retained messages update the inputs but never fire a latch event. The log shows the trace of every output whose commanded state or number changed, in the format of `explain`, and the effective time zone at startup.

**Reconnection.** If the broker connection drops, the service reconnects by itself, subscribes again and publishes every output once, exactly as at startup (a value output without a value publishes when its value returns). Inputs keep their values during the outage. Commands decided during the outage are dropped, not queued, so that a stale command never reaches a device; the publication on reconnection brings the devices back in line. A command whose publish fails while the connection is up, or that the broker does not acknowledge, is sent again with a growing delay: 2, 4, 8 and 16 seconds after each failure, so 5 attempts in all. After the fifth failure the service logs one error that names the output and its topic, and sends nothing more until the next decision or value change, a differing `observed` report, a due `refresh` or the next reconnection, each of which starts a new cycle. A retry never evaluates the rules, never writes the state file, never happens in dry-run, and is dropped if the connection is down. A broker that stays connected but stops reading while a command is being sent, for more than 2 seconds, has its connection dropped, and the usual reconnection follows. Commands queued or sent but not yet acknowledged when the connection drops are dropped and never sent on the next connection: the service reconnects with a fresh MQTT client, and the publication on reconnection brings the devices back in line. After a failed attempt, or a connection that dropped within 3 seconds of completing its subscription or never completed its subscription, the attempts wait 2 seconds, doubling up to 10 minutes; the delay resets after a connection that stayed up for 3 seconds, and the next attempt is then made at once. A resubscription that gets no answer within 10 seconds is retried the same way, but a subscription the broker refuses still stops the service, also after a reconnection. The 2-second write timeout also bounds each hand-off to the connection: a hand-off that times out while the connection is up is a failed attempt and is retried, and a subscription hand-off that fails after 2 seconds is fatal on the first connection.

**Signals.** `SIGTERM`, `SIGINT` and `SIGHUP` all stop the service the same way: the step in progress finishes, the state is saved, the connection is closed cleanly and the exit code is `0`. Nothing is published on stop. `SIGHUP` does not reload the configuration; restart the service to apply a change.

**State file.** The state is saved after every step that changes it, never in dry-run. The file is replaced atomically (temporary file, fsync, rename). When the rename is refused, as it is for a state file that is a single-file bind mount in a container (`EBUSY`, `EXDEV`), the service rewrites the file in place and fsyncs it, and logs that once. That fallback is not atomic: a crash during the write can leave a truncated file, which the next start treats as unreadable and replaces by an empty state. Mount the directory that holds the state file rather than the file itself to keep the atomic write. A state file with an unknown `version` is copied to `<state file>.bak-v<version>` before the first save overwrites it, and the start logs where; if that copy fails, the save fails and the file is left untouched.

**Dry run.** With `EVENTS2MQTT_DRY_RUN=true` the service computes and logs every decision as usual, as if each command were sent, but it publishes nothing and never writes the state file (it does not remove stale temporary files either). It still connects and subscribes, so it sees the same messages as the production instance. To run a dry-run instance next to production:

- give it its own `EVENTS2MQTT_MQTT_CLIENT_ID`: a broker disconnects the older of two clients with the same identifier, so the default `events2mqtt` would knock the production instance off. A dry run that uses the default client id logs a warning;
- point `EVENTS2MQTT_STATE_FILE` at a copy of the production state file, or at a file that does not exist yet, to start from that state. The dry-run instance reads it and never writes it;
- point `EVENTS2MQTT_CONFIG` at the configuration you want to try. Compare its log with the production log to see what would change.

## `check`

`events2mqtt check [path]` loads the rule configuration, a YAML file or a `conf.d/` directory (see [configuration.md](configuration.md)), and validates it without starting the service. The `path` argument, when given, is used instead of `EVENTS2MQTT_CONFIG`.

- A valid configuration prints a summary on stdout and exits with `0`:

  ```
  configuration OK: 10 inputs, 7 derived states, 2 latches, 5 outputs
  ```

- An invalid one exits with `1` and prints every error on stderr, one per line, as `file:line: item path: message`:

  ```
  conf.d/heating.yaml:42: output "boiler", policy "night-cutoff": unknown name cutof_window (expression 1:1)
  ```

  A path that cannot be read is reported the same way, without a line number.

## `status` and `explain`

Both read the rule configuration and the state file (`EVENTS2MQTT_STATE_FILE`) of the running service, without contacting it. They never write: a missing state file is a first start, so everything shows its initial state, and an unreadable file or an entry that no longer matches the rules gives a warning on stderr and is ignored. A latch whose `reset_after` has elapsed shows its value after the expiry. Both start with the effective time zone and the instant of the evaluation.

`events2mqtt status` lists every input, latch and output with its value and the instant it last changed, then every derived state:

```
time zone: Europe/Paris
as of: 2026-10-18T12:00:00+02:00

inputs
  pir_kitchen = false (changed 2026-10-18T11:59:00+02:00)
  trv_office = nil (never seen)

latches
  kitchen_level = high (changed 2026-10-18T11:30:00+02:00)

derived states
  heat_demand = true

outputs
  boiler = ON (changed 2026-10-18T11:59:00+02:00)
  trv_living_room_temp = 22.4 (changed 2026-10-18T11:45:00+02:00)
```

A state output shows the name of its state, here and in `explain` and the log. `nil` is an input that never reported. An output that was never commanded shows `none (never commanded)`.

`events2mqtt explain <output>` shows how each policy of one output evaluates; `current` is the commanded state, `<- decides` marks the deciding policy and a decision held back by [`min_duration`](configuration.md#min_duration) shows the requested state and `held until <instant>`: `<- decides <state>, held until <instant>` when a policy decides, and a last line `default -> <state>  held until <instant>` when `default` does. `status` and the log do not show holds:

```
time zone: Europe/Paris
as of: 2026-10-18T12:00:00+02:00
boiler = OFF (current: OFF)
  [1] frost-protection  frost_risk          -> FALSE
  [2] night-cutoff      cutoff_window       -> TRUE   <- decides
  [3] empty-home        not home_presence   -> FALSE  (ignored)
```

A value output has no policy: its trace gives its number and where it comes from. The number is `nil` when there is none, and `current` is `none` before the first publication:

```
trv_living_room_temp = 22.4 (current: 22.3)
  value: living_room_temp
```

An unknown output exits with `1` and lists the declared ones.

Logs and errors are written to stderr, command output to stdout. Log record timestamps are in UTC.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success. |
| `1` | Validation or runtime error, such as an invalid setting or an invalid rule configuration. |
| `2` | Usage error: an unknown command or a wrong number of arguments. |
