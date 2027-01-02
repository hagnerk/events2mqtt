#!/bin/sh
# Usage: scan-vulnerabilities.sh [module dir]
#
# Scans with govulncheck the source of the events2mqtt program, for the four
# released platforms. The module directory is the one of this script by default.
#
# The scan uses the Go version of the build: GO_VERSION when it is set, and
# otherwise the one of the toolchain line of the go.mod of the module.
#
# Exit status:
#   0  no known vulnerability is reachable; nothing is written on stdout;
#   3  stdout holds one line per vulnerability and package, as
#      "<ID><tab><module or package><tab><fixed version or N/A>";
#   1  the scan failed; nothing is written on stdout.
# The reports of govulncheck are written on stderr.
set -eu

govulncheck=golang.org/x/vuln/cmd/govulncheck@v1.11.0
# name:GOOS:GOARCH:GOARM
platforms='linux_amd64:linux:amd64: linux_arm64:linux:arm64: linux_armv7:linux:arm:7 darwin_arm64:darwin:arm64:'

fail() {
	echo "scan-vulnerabilities: $*" >&2
	exit 1
}

# findings REPORT prints the reachable vulnerabilities of a text report: the
# entries of the symbol results that come with example traces. It fails when one
# of these entries, or a vulnerability of these results, cannot be read.
findings() {
	awk '
		function flush() {
			if (traced) {
				if (id != "" && pkg != "" && fixed != "") {
					print id "\t" pkg "\t" fixed
					read[id] = 1
				} else {
					unreadable = 1
				}
			}
			traced = 0
			pkg = fixed = ""
		}
		/^=== / { flush(); symbol = /Symbol Results/; next }
		!symbol { next }
		/^Vulnerability #[0-9]+: / { flush(); id = $NF; found[id] = 1; count++; next }
		/^  (Module: |Standard library)/ { flush(); next }
		/^    Found in: / { pkg = $3; sub(/@[^@]*$/, "", pkg); next }
		/^    Fixed in: / { fixed = $3; sub(/^.*@/, "", fixed); next }
		/^    Example traces found:/ { traced = 1 }
		END {
			flush()
			for (i in found) if (!(i in read)) exit 1
			if (!count || unreadable) exit 1
		}
	' "$1"
}

[ $# -le 1 ] || fail "usage: scan-vulnerabilities.sh [module dir]"
module=${1:-$(dirname "$0")/..}
module=$(cd "$module" && pwd) || fail "no module directory $module"

version=${GO_VERSION:-}
if [ -z "$version" ]; then
	gomod=$module/go.mod
	version=$(sed -n 's/^toolchain go\([0-9][0-9.]*\) *$/\1/p' "$gomod") ||
		fail "cannot read $gomod"
	[ -n "$version" ] || fail "no 'toolchain goX.Y.Z' line found in $gomod"
fi

tmp=$(mktemp -d) || fail "cannot create a temporary directory"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

# The exact version, so that a newer toolchain line in go.mod does not replace it.
export GOTOOLCHAIN="go$version"
export CGO_ENABLED=0

cd "$module"
used=$(go env GOVERSION) || fail "cannot run Go $version"
[ "$used" = "go$version" ] || fail "the module is built with $used, not with go$version"

# GOTOOLCHAIN is not enough: to know the version of Go, govulncheck runs go with
# GO111MODULE=off, which ignores it. The go command of the PATH has to be the
# selected one, or the standard library is checked with the rules of another.
goroot=$(go env GOROOT) || fail "cannot find the directory of Go $version"
export PATH="$goroot/bin:$PATH"
used=$(GOTOOLCHAIN=local go env GOVERSION) || fail "cannot run Go $version from $goroot"
[ "$used" = "go$version" ] || fail "the go command of the PATH is $used, not go$version"

echo "scan-vulnerabilities: ${govulncheck##*/}, $used, module $module" >&2
(
	unset GOOS GOARCH GOARM
	# +auto lets a newer toolchain build govulncheck if it needs one.
	GOTOOLCHAIN=go$version+auto GOBIN=$tmp go install "$govulncheck"
) >&2 || fail "cannot install $govulncheck"

pids=
for platform in $platforms; do
	IFS=: read -r name os arch arm <<PLATFORM
$platform
PLATFORM
	GOOS=$os GOARCH=$arch GOARM=$arm "$tmp/govulncheck" ./cmd/events2mqtt >"$tmp/$name" 2>&1 &
	pids="$pids $name:$!"
done

failed=
vulnerable=
: >"$tmp/findings"
for job in $pids; do
	name=${job%:*}
	status=0
	wait "${job##*:}" || status=$?
	printf '\nscan-vulnerabilities: %s, %s, exit status %s\n' "$name" "$used" "$status" >&2
	cat "$tmp/$name" >&2
	case $status in
	0) ;;
	3)
		vulnerable=1
		findings "$tmp/$name" >>"$tmp/findings" || failed="$failed $name"
		;;
	*) failed="$failed $name" ;;
	esac
done

[ -z "$failed" ] || fail "the scan failed for:$failed"
[ -n "$vulnerable" ] || exit 0
LC_ALL=C sort -u "$tmp/findings" >"$tmp/sorted" || fail "cannot sort the findings"
cat "$tmp/sorted"
exit 3
