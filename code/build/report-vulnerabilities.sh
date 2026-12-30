#!/bin/sh
# Usage: report-vulnerabilities.sh RELEASE FINDINGS_FILE
#
# Reports the findings of scan-vulnerabilities.sh on a release (vX.Y.Z) in one
# GitHub issue per minor version. Only the issues opened by the workflow count.
#
#   - No open issue: one is created, with the vulnerabilities that no closed
#     issue lists for this release.
#   - Open issue: when its section no longer matches the findings, it is
#     rewritten and a comment is added. The rest of its description is kept.
#
# It needs gh, with GH_TOKEN, and GH_REPO outside of a clone of the repository.
# With DRY_RUN=1, the issues are read but nothing is written: the script prints
# what it would do.
set -eu

author='github-actions[bot]'
label=01-to_plan
start='<!-- vulnerabilities:start'
end='<!-- vulnerabilities:end -->'

fail() {
	echo "report-vulnerabilities: $*" >&2
	exit 1
}

# locate BODY prints the first and last line numbers of the section of a
# description, and the release it is about. It prints nothing without a section.
locate() {
	awk -v start="$start" -v end="$end" '
		index($0, start) == 1 { first = NR; release = $3 }
		first && $0 == end { print first, NR, release; exit }
	' "$1"
}

# listed BODY [any] prints the IDs that the section lists, if it is about the
# release, or whatever it is about with "any".
listed() {
	position=$(locate "$1")
	[ -n "$position" ] || return 0
	read -r first last about <<POSITION
$position
POSITION
	[ "${2:-}" = any ] || [ "$about" = "$release" ] || return 0
	sed -n "$first,${last}p" "$1" | awk -F '[][]' '/^\| \[/ { print $2 }'
}

# body NUMBER FILE writes the description of an issue, without carriage returns.
body() {
	gh api "repos/{owner}/{repo}/issues/$1" --jq '.body // ""' >"$tmp/raw" || fail "cannot read the issue $1"
	tr -d '\r' <"$tmp/raw" >"$2"
}

# section IDS_FILE prints the section for the findings of these IDs.
section() {
	printf '%s %s -->\n' "$start" "$release"
	printf 'The release `%s` has known vulnerabilities that its code can reach, according to `govulncheck`.\n\n' "$release"
	printf '| Vulnerability | Module or standard library package | Fixed in |\n|---|---|---|\n'
	awk -F '\t' '
		NR == FNR { wanted[$1] = 1; next }
		$1 in wanted { printf "| [%s](https://pkg.go.dev/vuln/%s) | `%s` | %s |\n", $1, $1, $2, $3 }
	' "$1" "$findings"
	printf '\nThe daily scan rewrites this section: write anything else outside of it.\n'
	printf '%s\n' "$end"
}

# publish ACTION FILE ARGS... runs gh issue ACTION, or prints it in a dry run.
publish() {
	action=$1 file=$2
	shift 2
	if [ "${DRY_RUN:-}" = 1 ]; then
		echo "dry run: gh issue $action $*"
		cat "$file"
	else
		gh issue "$action" "$@" --body-file "$file" || fail "gh issue $action failed"
	fi
}

[ $# = 2 ] || fail "usage: report-vulnerabilities.sh RELEASE FINDINGS_FILE"
release=$1 findings=$2
printf '%s\n' "$release" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+' || fail "not a release: $release"
[ -r "$findings" ] || fail "cannot read $findings"
if [ ! -s "$findings" ]; then
	echo "report-vulnerabilities: no finding, nothing to report"
	exit 0
fi

minor=${release#v}
minor=${minor%.*}.x
title="Update $minor to fix known vulnerabilities"

tmp=$(mktemp -d) || fail "cannot create a temporary directory"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

# The REST list, not the search, whose index lags and could cause a duplicate.
gh api --paginate 'repos/{owner}/{repo}/issues?state=all&per_page=100' \
	--jq '.[] | select(.pull_request | not) | [.number, .state, .user.login, .title] | @tsv' \
	>"$tmp/issues" || fail "cannot list the issues"
AUTHOR=$author TITLE=$title awk -F '\t' '$3 == ENVIRON["AUTHOR"] && $4 == ENVIRON["TITLE"] { print $1, $2 }' \
	"$tmp/issues" >"$tmp/ours"

: >"$tmp/closed"
open=
while read -r number state; do
	if [ "$state" = closed ]; then
		body "$number" "$tmp/body"
		listed "$tmp/body" >>"$tmp/closed"
	elif [ -z "$open" ] || [ "$number" -gt "$open" ]; then
		open=$number
	fi
done <"$tmp/ours"

# The IDs to report: those that no closed issue lists for this release.
cut -f1 "$findings" | LC_ALL=C sort -u >"$tmp/found"
awk 'FILENAME == ARGV[1] { closed[$1] = 1; next } !($1 in closed)' "$tmp/closed" "$tmp/found" >"$tmp/ids"
if [ ! -s "$tmp/ids" ]; then
	echo "report-vulnerabilities: $release: every finding is listed in a closed issue"
	exit 0
fi

if [ -z "$open" ]; then
	section "$tmp/ids" >"$tmp/new"
	publish create "$tmp/new" --title "$title" --label "$label"
	exit 0
fi

body "$open" "$tmp/body"
position=$(locate "$tmp/body")
first='' last='' about=''
if [ -n "$position" ]; then
	read -r first last about <<POSITION
$position
POSITION
fi
section "$tmp/ids" >"$tmp/section"
if [ -n "$position" ]; then
	awk -v first="$first" -v last="$last" 'NR >= first && NR <= last' "$tmp/body" >"$tmp/current"
	if cmp -s "$tmp/current" "$tmp/section"; then
		echo "report-vulnerabilities: $release: the issue $open is up to date"
		exit 0
	fi
fi
# New to the issue, whatever release its section is about.
listed "$tmp/body" any >"$tmp/listed"
awk 'FILENAME == ARGV[1] { listed[$1] = 1; next } !($1 in listed)' "$tmp/listed" "$tmp/ids" >"$tmp/added"

{
	if [ -n "$position" ]; then
		awk -v first="$first" 'NR < first' "$tmp/body"
		cat "$tmp/section"
		awk -v last="$last" 'NR > last' "$tmp/body"
	else
		# The section was removed by hand: add it after the text.
		cat "$tmp/body"
		printf '\n'
		cat "$tmp/section"
	fi
} >"$tmp/new"

plan='The plan has to cover them, and to be approved again if it already was.'
{
	if [ -n "$about" ] && [ "$about" != "$release" ]; then
		printf 'The release `%s` is still affected. The list above is now about it:\n\n' "$release"
		sed 's/^/- /' "$tmp/ids"
		if [ -s "$tmp/added" ]; then
			printf '\nNew in this list:\n\n'
			sed 's/^/- /' "$tmp/added"
			printf '\n%s\n' "$plan"
		fi
	elif [ -s "$tmp/added" ]; then
		printf 'New vulnerabilities in `%s`:\n\n' "$release"
		sed 's/^/- /' "$tmp/added"
		printf '\n%s\n' "$plan"
	else
		printf 'The list of vulnerabilities of `%s` above was updated.\n' "$release"
	fi
} >"$tmp/comment"

# The comment comes first: if the edit then fails, the next run does both again,
# whereas a lost comment would never be sent.
publish comment "$tmp/comment" "$open"
publish edit "$tmp/new" "$open"
