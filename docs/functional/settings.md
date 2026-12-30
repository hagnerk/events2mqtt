# Settings

Settings come only from environment variables. An empty variable is treated as unset. Every invalid setting is reported at once, one line each, starting with the variable name.

| Variable | Purpose | Default |
|---|---|---|
| `EVENTS2MQTT_CONFIG` | Path to the YAML file or to the `conf.d/` directory | required by `run`, `check`, `status` and `explain`; `check` accepts a path argument instead |
| `EVENTS2MQTT_STATE_FILE` | Path to the persisted state | required by `run`, `status` and `explain` |
| `EVENTS2MQTT_MQTT_HOST` | Broker host | required by `run` |
| `EVENTS2MQTT_MQTT_PORT` | Broker port, from 1 to 65535 | `1883` |
| `EVENTS2MQTT_MQTT_USERNAME` | Broker user | none |
| `EVENTS2MQTT_MQTT_PASSWORD` | Broker password, never logged | none |
| `EVENTS2MQTT_MQTT_CLIENT_ID` | MQTT client identifier | `events2mqtt` |
| `EVENTS2MQTT_TIMEZONE` | IANA time zone name, such as `Europe/Paris` | the system time zone, if one is configured (see below) |
| `EVENTS2MQTT_LATITUDE` | Latitude for sunrise and sunset, from -90 to 90 | none; set both coordinates or neither |
| `EVENTS2MQTT_LONGITUDE` | Longitude for sunrise and sunset, from -180 to 180 | none; set both coordinates or neither |
| `EVENTS2MQTT_DRY_RUN` | `true` computes and logs decisions without publishing or writing the state file (see [`run`](commands.md#run)) | `false` |
| `EVENTS2MQTT_LOG_LEVEL` | `debug`, `info`, `warn` or `error` | `info` |

The broker settings and `EVENTS2MQTT_DRY_RUN` are read by `run` only. The coordinates, when set, are validated by every command.

## Time zone

The time zone is resolved in this order:

1. `EVENTS2MQTT_TIMEZONE`, when set. An unknown name is refused.
2. Otherwise `TZ`, when set and not empty. It must be an IANA name, optionally with a leading `:`, which is ignored. An unknown name, an absolute path or a POSIX rule string such as `CET-1CEST` is refused.
3. Otherwise `/etc/localtime`, when it exists. Its zone is named after the path that follows `zoneinfo/` in its symlink target, such as `Europe/Paris`. A plain file, or a symlink without `zoneinfo/` in its target, is shown as `Local`.
4. Otherwise every command refuses to run. The engine never falls back to UTC silently; set `EVENTS2MQTT_TIMEZONE=UTC` to use UTC.

The binary embeds the time zone database, so a host without the `tzdata` package still works.
