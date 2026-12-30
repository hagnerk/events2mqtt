# Events2mqtt

A headless rule engine for MQTT. It reads device messages (typically from Zigbee2MQTT), computes the desired state of every actuator from the current inputs and the time of day, and publishes a command only when that state changes. Rules are written in YAML; every operation is available from the CLI.

Documentation:

- [docs/functional/configuration.md](docs/functional/configuration.md): the rule model (inputs, derived states, latches, outputs), `conf.d/`, errors, time deadlines.
- [docs/functional/expressions.md](docs/functional/expressions.md): the expression language and its functions.
- [docs/functional/known-behaviors.md](docs/functional/known-behaviors.md): behaviors that follow from the model and are worth knowing.
- [docs/functional/example.yml](docs/functional/example.yml): a complete reference configuration.

## Installation

Each release publishes statically linked binaries for `linux_amd64`, `linux_arm64`, `linux_armv7` and `darwin_arm64`, as `events2mqtt_<version>_<platform>.tar.gz` archives with a `checksums.txt` file, on the [releases page](https://github.com/hagnerk/events2mqtt/releases). There is no Docker image, and `go install` is not supported.

Download the archive for your platform and its checksums, verify and install it. For example on an Alpine LXC container on an x86-64 Proxmox host (use `linux_arm64` or `linux_armv7` for ARM boards):

```sh
version=v1.0.0   # the release you want
platform=linux_amd64
base=https://github.com/hagnerk/events2mqtt/releases/download/$version
wget "$base/events2mqtt_${version}_${platform}.tar.gz" "$base/checksums.txt"
grep " events2mqtt_${version}_${platform}.tar.gz\$" checksums.txt | sha256sum -c -
tar -xzf "events2mqtt_${version}_${platform}.tar.gz"
install -m 0755 "events2mqtt_${version}_${platform}/events2mqtt" /usr/local/bin/events2mqtt
events2mqtt help
```

On Alpine, `wget` and `tar` come with BusyBox and `sha256sum` is available. The binary embeds the time zone database, so no `tzdata` package is needed.

To run it as a service, put the settings in environment variables (see [Settings](#settings)), point `EVENTS2MQTT_CONFIG` at your rules and `EVENTS2MQTT_STATE_FILE` at a writable path, check the rules with `events2mqtt check`, then start `events2mqtt run` under your init system. On Alpine with OpenRC, an init script that sets these variables and runs `events2mqtt run` in the foreground (for example with `supervise-daemon`) is enough; the service logs on stderr and stops cleanly on `SIGTERM`.

## Usage

### Commands

```sh
events2mqtt <command> [argument]
```

| Command | Purpose |
|---|---|
| `run` | Start the service: connect to the broker, react to messages, deadlines and reconnections, and keep the state file up to date. |
| `check [path]` | Validate the rule configuration without starting the service. A `path` given here overrides `EVENTS2MQTT_CONFIG`. |
| `status` | Show every input, latch and output with its value and the instant it last changed, plus every derived state, read from the state file. |
| `explain <output>` | Show how each policy of an output evaluates and which one decides. |
| `help` | Print this usage. `events2mqtt` alone, `-h` and `--help` do the same. |

`events2mqtt` alone only prints help; it never starts the service.

### `run`

`events2mqtt run` starts the service. It stays in the foreground, logs on stderr and runs until it receives a signal. It starts in this order:

1. It reads the settings and loads the rules. Any error exits with `1`, with every problem on stderr.
2. It removes the `<state file>.tmp-*` files that a crash during a write left behind (only `run` does; `status` and `explain` never touch the disk), restores the state file and logs one warning for each entry it drops. When it dropped something, it saves the cleaned state right away.
3. It connects to the broker, subscribes to every topic an input or a latch event reads (QoS 1), then takes a first step that publishes every output once. An unreachable broker, or one that refuses the connection, ends the start after 15 seconds with exit code `1`.

The broker credentials travel in plaintext: v1 has no TLS, so keep the broker on a trusted network.

From then on the service reacts to three things: a message on a subscribed topic, a deadline (the next instant at which a time function, a `min_on`/`min_off` hold or a latch `reset_after` changes the outcome) and a reconnection. Every command is `{"state":"ON"}` or `{"state":"OFF"}`, sent at QoS 1 without the retain flag. A command is sent only when the decision changes, when the `observed` input reports another state, or on reconnection. Retained messages update the inputs but never fire a latch event. The log shows the trace of every output whose commanded state changed, in the format of `explain`, and the effective time zone at startup.

**Reconnection.** If the broker connection drops, the service reconnects by itself, subscribes again and publishes every output once, exactly as at startup. Inputs keep their values during the outage. Commands decided during the outage are dropped, not queued, so that a stale command never reaches a device; the publication on reconnection brings the devices back in line. A command whose publish fails while the connection is up, or that the broker does not acknowledge, is sent again with a growing delay: 2, 4, 8 and 16 seconds after each failure, so 5 attempts in all. After the fifth failure the service logs one error that names the output and its topic, and sends nothing more until the next decision change, a differing `observed` report or the next reconnection, each of which starts a new cycle. A retry never evaluates the rules, never writes the state file, never happens in dry-run, and is dropped if the connection is down. A broker that stays connected but stops reading while a command is being sent, for more than 2 seconds, has its connection dropped, and the usual reconnection follows. Commands queued or sent but not yet acknowledged when the connection drops are dropped and never sent on the next connection: the service reconnects with a fresh MQTT client, and the publication on reconnection brings the devices back in line. After a failed attempt, or a connection that dropped within 3 seconds of completing its subscription or never completed its subscription, the attempts wait 2 seconds, doubling up to 10 minutes; the delay resets after a connection that stayed up for 3 seconds, and the next attempt is then made at once. A resubscription that gets no answer within 10 seconds is retried the same way, but a subscription the broker refuses still stops the service, also after a reconnection. The 2-second write timeout also bounds each hand-off to the connection: a hand-off that times out while the connection is up is a failed attempt and is retried, and a subscription hand-off that fails after 2 seconds is fatal on the first connection.

**Signals.** `SIGTERM`, `SIGINT` and `SIGHUP` all stop the service the same way: the step in progress finishes, the state is saved, the connection is closed cleanly and the exit code is `0`. Nothing is published on stop. `SIGHUP` does not reload the configuration; restart the service to apply a change.

**State file.** The state is saved after every step that changes it, never in dry-run. The file is replaced atomically (temporary file, fsync, rename). When the rename is refused, as it is for a state file that is a single-file bind mount in a container (`EBUSY`, `EXDEV`), the service rewrites the file in place and fsyncs it, and logs that once. That fallback is not atomic: a crash during the write can leave a truncated file, which the next start treats as unreadable and replaces by an empty state. Mount the directory that holds the state file rather than the file itself to keep the atomic write. A state file with an unknown `version` is copied to `<state file>.bak-v<version>` before the first save overwrites it, and the start logs where; if that copy fails, the save fails and the file is left untouched.

**Dry run.** With `EVENTS2MQTT_DRY_RUN=true` the service computes and logs every decision as usual, as if each command were sent, but it publishes nothing and never writes the state file (it does not remove stale temporary files either). It still connects and subscribes, so it sees the same messages as the production instance. To run a dry-run instance next to production:

- give it its own `EVENTS2MQTT_MQTT_CLIENT_ID`: a broker disconnects the older of two clients with the same identifier, so the default `events2mqtt` would knock the production instance off. A dry run that uses the default client id logs a warning;
- point `EVENTS2MQTT_STATE_FILE` at a copy of the production state file, or at a file that does not exist yet, to start from that state. The dry-run instance reads it and never writes it;
- point `EVENTS2MQTT_CONFIG` at the configuration you want to try. Compare its log with the production log to see what would change.

### `check`

`events2mqtt check [path]` loads the rule configuration, a YAML file or a `conf.d/` directory (see [docs/functional/configuration.md](docs/functional/configuration.md)), and validates it without starting the service. The `path` argument, when given, is used instead of `EVENTS2MQTT_CONFIG`.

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
| `EVENTS2MQTT_DRY_RUN` | `true` computes and logs decisions without publishing or writing the state file (see `run`) | `false` |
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

The `infra/dev/data/claude`, `infra/dev/data/ssh` and `infra/dev/data/github-app` directories hold Claude's credentials and personal history, the dev SSH key pair and the private key of the GitHub App. Besides being excluded by `.gitignore`, they are protected by two hooks stored in `.githooks`: `pre-commit` refuses a commit that adds a file under these paths, even one forced with `git add -f`, and `pre-push` refuses to push a commit whose tree contains one, which also catches a commit made with `--no-verify`. Git does not enable versioned hooks on its own, so this has to be done once after cloning:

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

### The GitHub App

Claude pushes to the repository with the SSH key above, registered as a deploy key. For everything else on GitHub, such as pull requests, issues and releases, the `claude` container provides the [GitHub CLI](https://cli.github.com/) authenticated as a GitHub App. The app has to be given the permissions it needs (for instance read and write on *Contents*, *Issues* and *Pull requests*) and be installed on the repository. Its private key and settings then go in `infra/dev/data/github-app`, which is not versioned either:

| File | Content |
|---|---|
| `private-key.pem` | A private key generated on the settings page of the app |
| `app.env` | `GITHUB_APP_ID=<the App ID shown on that page>` and `GITHUB_APP_REPOSITORY=hagnerk/events2mqtt` |

A GitHub App cannot log in like a user. It signs a short-lived JSON Web Token with its private key and exchanges it for an installation token, which expires after one hour. In the container, `gh` is a wrapper that does this on every call: it runs `github-app-token`, which prints the current installation token from its cache in `~/.cache/github-app`, or requests a new one when it has less than five minutes left, and passes it to the GitHub CLI through `GH_TOKEN`. The token is restricted to the configured repository. Without `private-key.pem`, or when `GH_TOKEN` is already set, `gh` runs as is. Another tool can use the same token with `GH_TOKEN=$(github-app-token)`.

## Tests

`go test -race ./...` in `code/` (which needs `CGO_ENABLED=1` and a C compiler) runs the unit tests and the behavior scenarios of `code/internal/scenario/testdata/` (see `docs/functional/configuration.md`). Scenarios run the documented example configuration under a simulated clock.

The end-to-end test runs the engine in-process, under a forged clock, against a real Mosquitto broker and `docs/functional/example.yml`; it is behind the `integration` build tag. `code/test/run-integration-tests.sh` starts the broker of `code/test/docker-compose.yml` (plaintext, port 1883, no authentication), runs `go test -race -tags integration ./...` with `EVENTS2MQTT_MQTT_HOST` and `EVENTS2MQTT_MQTT_PORT` set, and tears the broker down. When `EVENTS2MQTT_MQTT_HOST` is already set, the script uses that broker and starts nothing, which is how to run it in the development containers (`EVENTS2MQTT_MQTT_HOST=mosquitto`).

## Releases

Pushing a tag named `v*` starts `.github/workflows/release.yml`. The workflow runs these gates, and any failure blocks the release: `gofmt`, `go vet` and staticcheck (also with the `integration` tag), the unit and scenario tests (both with `-race`), and `code/test/run-integration-tests.sh` against a Mosquitto broker started with the Docker of the runner. Only then does it build the four archives with `CGO_ENABLED=0` and `-ldflags "-s -w -X main.Version=<tag>"`, and publish them with `checksums.txt` as a GitHub release. Any tag other than a plain `vX.Y.Z`, for example `v0.9.0-rc.1`, is published as a GitHub pre-release.
