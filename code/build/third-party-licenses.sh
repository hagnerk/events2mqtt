#!/bin/sh
# Writes on stdout the license notices of the third-party code linked into the
# events2mqtt binary: the Go standard library and every module of the build.
#
# The platform is given by GOOS, GOARCH and GOARM (the current one by default).
# The texts are read from GOROOT and from the Go module cache, in the versions
# that are compiled. If a component has no license file, or if the modules
# cannot be listed, the script fails and writes nothing on stdout.
#
# Only the files at the root of each module are read: nested license files, and
# notices that only exist in source comments, are not included.
set -eu

export CGO_ENABLED=0

cd "$(dirname "$0")/.."

tab=$(printf '\t')
rule='================================================================================'
paho=github.com/eclipse/paho.mqtt.golang

fail() {
	echo "third-party-licenses: $*" >&2
	exit 1
}

# text FILE prints one license file under its name.
text() {
	printf -- '---- %s ----\n\n' "${1##*/}"
	cat "$1"
	printf '\n'
}

# component NAME VERSION DIR [NOTE] prints the license files of one component,
# then its notice and patent files.
component() {
	name=$1 version=$2 dir=$3 note=${4:-}
	[ -n "$dir" ] || fail "no source directory for $name"
	printf '%s\n%s %s\n%s\n\n' "$rule" "$name" "$version" "$rule"
	if [ -n "$note" ]; then
		printf '%s\n\n' "$note"
	fi
	licensed=0
	for file in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING*; do
		if [ -f "$file" ] && [ -s "$file" ]; then
			text "$file"
			licensed=1
		fi
	done
	[ "$licensed" = 1 ] || fail "no license file for $name in $dir"
	for file in "$dir"/NOTICE* "$dir"/PATENTS*; do
		if [ -f "$file" ]; then
			text "$file"
		fi
	done
}

# Each command substitution is a separate assignment, so that set -e sees the
# failure of go.
goroot=$(go env GOROOT)
goversion=$(go env GOVERSION)
listed=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Version}}{{with .Replace}} => {{.Path}}{{with .Version}} {{.}}{{end}}{{end}}{{"\t"}}{{.Dir}}{{end}}{{end}}' ./cmd/events2mqtt)
modules=$(printf '%s\n' "$listed" | LC_ALL=C sort -u)

# The output is held back until every component has been written.
out=$(mktemp)
trap 'rm -f "$out"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

{
	printf 'Events2mqtt includes the third-party software listed below, each under its\n'
	printf 'own license.\n\n'

	component 'Go standard library' "$goversion" "$goroot"

	while IFS=$tab read -r path version dir; do
		[ -n "$path" ] || continue
		if [ "$path" = "$paho" ]; then
			component "$path" "$version" "$dir" \
				'This module is offered under the EPL-2.0 or the EDL-1.0. Events2mqtt uses it
under the Eclipse Distribution License 1.0 (EDL-1.0), in the file edl-v10.'
			[ -s "$dir/edl-v10" ] || fail "no EDL-1.0 license file (edl-v10) for $path in $dir"
			text "$dir/edl-v10"
		else
			component "$path" "$version" "$dir"
		fi
	done <<LIST
$modules
LIST
} >"$out"

cat "$out"
