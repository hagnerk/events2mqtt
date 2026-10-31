#!/bin/sh
# Runs the integration tests against a Mosquitto broker (AD-14).
#
# Without EVENTS2MQTT_MQTT_HOST, the script starts the broker of
# docker-compose.yml on localhost, waits until it is healthy, runs the tests
# and tears the broker down. With EVENTS2MQTT_MQTT_HOST set, it uses that
# broker (EVENTS2MQTT_MQTT_PORT, default 1883) and starts nothing. The tests
# run with -race, which needs CGO_ENABLED=1 and a C compiler.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
code="$here/.."
started=0

cleanup() {
	if [ "$started" = 1 ]; then
		docker compose -f "$here/docker-compose.yml" down --volumes --remove-orphans >/dev/null 2>&1 || true
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [ -z "${EVENTS2MQTT_MQTT_HOST:-}" ]; then
	port="${EVENTS2MQTT_MQTT_PORT:-1883}"
	started=1
	EVENTS2MQTT_TEST_MQTT_PORT="$port" docker compose -f "$here/docker-compose.yml" up -d --wait
	export EVENTS2MQTT_MQTT_HOST=localhost
	export EVENTS2MQTT_MQTT_PORT="$port"
fi

cd "$code"
go test -race -tags integration -count=1 ./...
