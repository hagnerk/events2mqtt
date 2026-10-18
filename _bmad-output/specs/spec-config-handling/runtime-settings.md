# Runtime Settings

Software settings come only from environment variables. The YAML holds only the rule model.

| Variable | Purpose | Default |
|---|---|---|
| `EVENTS2MQTT_CONFIG` | Path to the YAML file or to the `conf.d/` directory | required; `check` accepts a path argument instead |
| `EVENTS2MQTT_STATE_FILE` | Path to the persisted state (CAP-11) | required for `run`, `status` and `explain` |
| `EVENTS2MQTT_MQTT_HOST` | Broker host | required for `run` |
| `EVENTS2MQTT_MQTT_PORT` | Broker port | `1883` |
| `EVENTS2MQTT_MQTT_USERNAME` | Broker user | none |
| `EVENTS2MQTT_MQTT_PASSWORD` | Broker password, never logged | none |
| `EVENTS2MQTT_MQTT_CLIENT_ID` | MQTT client identifier | `events2mqtt` |
| `EVENTS2MQTT_TIMEZONE` | IANA time zone name, such as `Europe/Paris` | the system time zone, if one is configured (`TZ` or `/etc/localtime`) |
| `EVENTS2MQTT_LATITUDE` | Latitude for sunrise and sunset | required if the configuration uses `sun_below_horizon` |
| `EVENTS2MQTT_LONGITUDE` | Longitude for sunrise and sunset | required if the configuration uses `sun_below_horizon` |
| `EVENTS2MQTT_DRY_RUN` | `true` computes and logs decisions without publishing or writing the state file (CAP-10) | `false` |
| `EVENTS2MQTT_LOG_LEVEL` | `debug`, `info`, `warn` or `error` | `info` |

Every command refuses to run, with a non-zero exit code, in these cases:

- a variable it requires is missing;
- a value is invalid: an unknown time zone, a non-numeric port or coordinate, or an unknown log level;
- no time zone can be determined: `EVENTS2MQTT_TIMEZONE` is unset and the system has none configured;
- the configuration uses `sun_below_horizon` while the coordinates are missing.

The binary embeds the time zone database, so a container without the `tzdata` package still works. The effective time zone is logged at startup and shown by `status` and `explain`.

A dry-run instance running next to production should use its own `EVENTS2MQTT_MQTT_CLIENT_ID`. With the default identifier, it logs a warning at startup.
