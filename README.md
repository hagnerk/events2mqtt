# Events2mqtt

## Usage

> `help`, `check`, `status` and `explain` are functional. `run` already validates its arguments and settings, then stops with "not implemented yet".

### Commands

```sh
events2mqtt <command> [argument]
```

| Command | Purpose |
|---|---|
| `run` | Start the service. |
| `check [path]` | Validate the rule configuration without starting the service. A `path` given here overrides `EVENTS2MQTT_CONFIG`. |
| `status` | Show every input, latch and output with its value and the instant it last changed, plus every derived state, read from the state file. |
| `explain <output>` | Show how each policy of an output evaluates and which one decides. |
| `help` | Print this usage. `events2mqtt` alone, `-h` and `--help` do the same. |

`events2mqtt` alone only prints help; it never starts the service.

### `check`

`events2mqtt check [path]` loads the rule configuration, a YAML file or a `conf.d/` directory (see [doc/configuration.md](doc/configuration.md)), and validates it without starting the service. The `path` argument, when given, is used instead of `EVENTS2MQTT_CONFIG`.

- A valid configuration prints a summary on stdout and exits with `0`:

  ```
  configuration OK: 10 inputs, 7 derived states, 2 latches, 5 outputs
  ```

- An invalid one exits with `1` and prints every error on stderr, one per line, as `file:line: item path: message`:

  ```
  conf.d/heating.yaml:42: output "boiler", policy "night-cutoff": unknown name cutof_window (expression 1:1)
  ```

  A path that cannot be read is reported the same way, without a line number.

### `status` and `explain`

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
```

`nil` is an input that never reported. An output that was never commanded shows `none (never commanded)`.

`events2mqtt explain <output>` shows how each policy of one output evaluates; `current` is the commanded state, `<- decides` marks the deciding policy and a decision held back by `min_on` or `min_off` adds `held until <instant>`:

```
time zone: Europe/Paris
as of: 2026-10-18T12:00:00+02:00
boiler = OFF (current: OFF)
  [1] frost-protection  frost_risk          -> FALSE
  [2] night-cutoff      cutoff_window       -> TRUE   <- decides
  [3] empty-home        not home_presence   -> FALSE  (ignored)
```

An unknown output exits with `1` and lists the declared ones.

Logs and errors are written to stderr, command output to stdout. Log record timestamps are in UTC.

### Exit codes

| Code | Meaning |
|---|---|
| `0` | Success. |
| `1` | Validation or runtime error, such as an invalid setting or an invalid rule configuration. |
| `2` | Usage error: an unknown command or a wrong number of arguments. |

### Settings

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
| `EVENTS2MQTT_DRY_RUN` | `true` computes and logs decisions without publishing or writing the state file | `false` |
| `EVENTS2MQTT_LOG_LEVEL` | `debug`, `info`, `warn` or `error` | `info` |

The broker settings and `EVENTS2MQTT_DRY_RUN` are read by `run` only. The coordinates, when set, are validated by every command.

The time zone is resolved in this order:

1. `EVENTS2MQTT_TIMEZONE`, when set. An unknown name is refused.
2. Otherwise `TZ`, when set and not empty. It must be an IANA name, optionally with a leading `:`, which is ignored. An unknown name, an absolute path or a POSIX rule string such as `CET-1CEST` is refused.
3. Otherwise `/etc/localtime`, when it exists. Its zone is named after the path that follows `zoneinfo/` in its symlink target, such as `Europe/Paris`. A plain file, or a symlink without `zoneinfo/` in its target, is shown as `Local`.
4. Otherwise every command refuses to run. The engine never falls back to UTC silently; set `EVENTS2MQTT_TIMEZONE=UTC` to use UTC.

The binary embeds the time zone database, so a host without the `tzdata` package still works.

## Developer setup

### The Git hooks

The `infra/dev/data/claude` and `infra/dev/data/ssh` directories hold Claude's credentials and personal history, and the dev SSH key pair. Besides being excluded by `.gitignore`, they are protected by two hooks stored in `.githooks`: `pre-commit` refuses a commit that adds a file under these paths, even one forced with `git add -f`, and `pre-push` refuses to push a commit whose tree contains one, which also catches a commit made with `--no-verify`. Git does not enable versioned hooks on its own, so this has to be done once after cloning:

```sh
git config core.hooksPath .githooks
```

The `pre-commit` hook also runs [Gitleaks](https://github.com/gitleaks/gitleaks) on the staged changes, which catches secrets wherever they are, such as a private key or an API token written in a configuration file. The commit is refused if a secret is found, and also if `gitleaks` is not installed, so that the check cannot be skipped silently. Gitleaks is installed in the `claude` container, but committing from the host requires installing it there too, for example with `brew install gitleaks` on macOS. If a finding turns out to be a false positive, its fingerprint, printed by the hook, can be added to a `.gitleaksignore` file at the root of the repository.

These hooks only protect the clones where they are enabled, and `git commit --no-verify` or `git push --no-verify` still bypasses them.

### The containers

The development environment runs in Docker and is described in `infra/dev/docker-compose.yml`. It requires Docker Engine 25 or later with the Compose plugin, since the healthcheck relies on the `start_interval` option. Once Docker is available, we can start everything from the `infra/dev` directory:

```sh
cd infra/dev
docker compose up -d --build
```

Three containers are started on a shared network:

| Service | Role |
|---|---|
| `claude` | Claude Code, with the repository mounted on `/workspace` |
| `mosquitto` | The MQTT broker, published on port `1883` of the host |
| `go` | The Go toolchain, with the repository mounted on `/workspace` |

Claude does not have the Go toolchain or the broker in its own container: it reaches the two other containers over SSH as `root`, for example with `ssh root@go 'cd /workspace && go build ./...'`. Note that an SSH session on `go` starts in `/root`, since the `WORKDIR` of the image does not apply to it, hence the `cd`.

### The SSH key

The key pair Claude uses to log into the other containers is not versioned: it lives in `infra/dev/data/ssh`, which is excluded by `.gitignore` along with `infra/dev/data/claude` (Claude credentials, history and sessions). On a fresh clone, the `claude` container therefore generates it on first start, in its entrypoint, if `id_rsa` does not exist yet.

This creates an ordering constraint, because `mosquitto` and `go` mount `id_rsa.pub` to copy it into their `authorized_keys`. If they started before the key exists, Docker would create an empty directory in place of the missing file and their entrypoint would fail. To avoid this, both services declare a `depends_on` on `claude` with the `service_healthy` condition, and `claude` only reports healthy once `id_rsa.pub` is present. As a consequence, starting `mosquitto` or `go` alone also starts `claude`.

The public key is only copied when a container starts. If the key pair is deleted and regenerated, `mosquitto` and `go` keep authorizing the old one until they are recreated:

```sh
docker compose up -d --force-recreate mosquitto go
```

The SSH host keys of `mosquitto` and `go` are kept in the `mosquitto-ssh` and `go-ssh` volumes, so they survive a restart and Claude's `known_hosts` stays valid. If these volumes are removed, the containers get new host keys and the connection fails with `Host key verification failed`. In that case, the old entries have to be removed from inside the `claude` container before connecting again:

```sh
ssh-keygen -R mosquitto
ssh-keygen -R go
```

## Tests

`go test ./...` in `code/` runs the unit tests and the behavior scenarios of `code/internal/scenario/testdata/` (see `doc/configuration.md`). Scenarios run the documented example configuration under a simulated clock.
