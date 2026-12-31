# Events2mqtt

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow)](LICENSE)

A headless rule engine for MQTT. It reads device messages (typically from Zigbee2MQTT), computes the desired state of every actuator from the current inputs and the time of day, and publishes a command only when that state changes. A state has a name and the JSON object to send, both chosen in the rules. It can also copy or compute a number, such as a room temperature, and send it to a device. Rules are written in YAML; every operation is available from the CLI.

The documentation is in [docs](docs):

- To write rules and run the service:
  - [configuration.md](docs/functional/configuration.md): the rule model (inputs, derived states, latches, state and value outputs), `conf.d/`, errors, time deadlines.
  - [expressions.md](docs/functional/expressions.md): the expression language and its functions.
  - [commands.md](docs/functional/commands.md): the details of each command, reconnection, the state file, dry run and exit codes.
  - [settings.md](docs/functional/settings.md): the environment variables and the time zone.
  - [known-behaviors.md](docs/functional/known-behaviors.md): behaviors that follow from the model and are worth knowing.
  - [example.yml](docs/functional/example.yml): a complete reference configuration.
  - [external-temperature.yml](docs/functional/external-temperature.yml): value outputs, to regulate thermostatic valves on a remote thermometer.
  - [sensor-fallback.yml](docs/functional/sensor-fallback.yml): named states, to switch a valve back to its internal sensor when the thermometer goes silent.
- To work on the project:
  - [setup.md](docs/dev/setup.md): the Git hooks, the development containers and the GitHub App.
  - [ticket-workflow.md](docs/dev/ticket-workflow.md): how a ticket goes from the discussion to the pull request.
  - [git-workflow.md](docs/dev/git-workflow.md): which branch to start from, and where to merge it.
  - [testing.md](docs/dev/testing.md): how to run the tests.
  - [releases.md](docs/dev/releases.md): how a release is published.
  - [preliminary_study.md](docs/dev/preliminary_study.md): the design study.

## Upgrading from v1

Version 2.0.0 changes the syntax of the state outputs: a v1 configuration is refused until each of them declares its `states`. See [Converting a v1 configuration](docs/functional/configuration.md#converting-a-v1-configuration).

## Installation

Each release publishes statically linked binaries for `linux_amd64`, `linux_arm64`, `linux_armv7` and `darwin_arm64`, as `events2mqtt_<version>_<platform>.tar.gz` archives with a `checksums.txt` file, on the [releases page](https://github.com/hagnerk/events2mqtt/releases). There is no Docker image, and `go install` is not supported.

Only the latest minor version receives fixes: see the [security policy](https://github.com/hagnerk/events2mqtt/blob/master/SECURITY.md) for the supported versions and for how to report a vulnerability.

Each archive holds the `events2mqtt` binary, `README.md`, `LICENSE` and `THIRD_PARTY_LICENSES`, the licenses of the code linked into the binary.

Download the archive for your platform and its checksums, verify and install it. For example on an Alpine LXC container on an x86-64 Proxmox host (use `linux_arm64` or `linux_armv7` for ARM boards):

```sh
version=v2.0.0   # the release you want
platform=linux_amd64
base=https://github.com/hagnerk/events2mqtt/releases/download/$version
wget "$base/events2mqtt_${version}_${platform}.tar.gz" "$base/checksums.txt"
grep " events2mqtt_${version}_${platform}.tar.gz\$" checksums.txt | sha256sum -c -
tar -xzf "events2mqtt_${version}_${platform}.tar.gz"
install -m 0755 "events2mqtt_${version}_${platform}/events2mqtt" /usr/local/bin/events2mqtt
events2mqtt help
```

On Alpine, `wget` and `tar` come with BusyBox and `sha256sum` is available. The binary embeds the time zone database, so no `tzdata` package is needed.

To run it as a service, put the settings in environment variables (see [settings.md](docs/functional/settings.md)), point `EVENTS2MQTT_CONFIG` at your rules and `EVENTS2MQTT_STATE_FILE` at a writable path, check the rules with `events2mqtt check`, then start `events2mqtt run` under your init system. On Alpine with OpenRC, an init script that sets these variables and runs `events2mqtt run` in the foreground (for example with `supervise-daemon`) is enough; the service logs on stderr and stops cleanly on `SIGTERM`.

## Usage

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

The commands are configured with `EVENTS2MQTT_*` environment variables, listed in [settings.md](docs/functional/settings.md). Each command is described in [commands.md](docs/functional/commands.md).

## License

From version 2.0.0 on, Events2mqtt is released under the [MIT License](LICENSE).

The licenses of its dependencies are in the `THIRD_PARTY_LICENSES` file of each release archive. The [BMAD](https://github.com/bmad-code-org/BMAD-METHOD) files in `_bmad` and `.claude/skills/bmad-*` are under [their own MIT License](_bmad/LICENSE).
