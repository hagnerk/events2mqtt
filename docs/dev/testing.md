# Tests

The tests need the Go toolchain and, for the end-to-end test, a Mosquitto broker. Both are provided by the development containers (see [setup.md](setup.md)).

## Unit and scenario tests

`go test -race ./...` in `code/` (which needs `CGO_ENABLED=1` and a C compiler) runs the unit tests and the behavior scenarios of `code/internal/scenario/testdata/`. Scenarios run the documented example configuration under a simulated clock. From the `claude` container:

```sh
ssh root@go 'cd /workspace/code && CGO_ENABLED=1 go test -race ./...'
```

## Behavior scenarios

The behavior of the engine is tested with YAML fixtures under `code/internal/scenario/testdata/`, replayed by `go test ./internal/scenario` under a simulated clock. They are never part of a rule configuration. A fixture holds `settings`, `config` and `scenarios`. A scenario has `name`, optional `skip` (a reason; the scenario is reported as skipped), `at`, `given`, `events`, `expect` and `then`. A `then` step has `at`, `set` (input values sent as messages), `events` and `expect`.

## End-to-end test

The end-to-end test runs the engine in-process, under a forged clock, against a real Mosquitto broker and `docs/functional/example.yml`; it is behind the `integration` build tag. `code/test/run-integration-tests.sh` starts the broker of `code/test/docker-compose.yml` (plaintext, port 1883, no authentication), runs `go test -race -tags integration ./...` with `EVENTS2MQTT_MQTT_HOST` and `EVENTS2MQTT_MQTT_PORT` set, and tears the broker down. When `EVENTS2MQTT_MQTT_HOST` is already set, the script uses that broker and starts nothing, which is how to run it in the development containers (`EVENTS2MQTT_MQTT_HOST=mosquitto`). From the `claude` container:

```sh
ssh root@go 'cd /workspace && CGO_ENABLED=1 EVENTS2MQTT_MQTT_HOST=mosquitto sh code/test/run-integration-tests.sh'
```

## Continuous integration

`.github/workflows/gates.yml` runs on every pull request, whatever its target branch: `gofmt`, `go vet`, staticcheck, the unit and scenario tests, and the end-to-end test. The release workflow runs the same gates before publishing anything (see [releases.md](releases.md)).

Pull requests are not checked for known vulnerabilities. The release workflow does check them, and a daily workflow watches the latest release (see [releases.md](releases.md#known-vulnerabilities)).

## Scripts of the build

The tests of `code/build/` are part of `go test ./...`. Those of the vulnerability scan and of its issues replace `go` and `gh` with fake commands, so they need neither the network nor GitHub. They do not cover the `--jq` filters passed to `gh`.

`report-vulnerabilities.sh` and `report-inactivity.sh` have a dry-run mode: with `DRY_RUN=1`, they read the issues and print what they would do, without writing anything. It needs `gh`, which the `claude` container has and the `go` container has not. For example, in the `claude` container:

```sh
printf 'GO-2026-6809\tcrypto/x509\tgo1.27.3\n' > /tmp/findings
DRY_RUN=1 sh code/build/report-vulnerabilities.sh v2.0.0 /tmp/findings
```
