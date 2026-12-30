#!/bin/sh
# Usage: report-inactivity.sh COMMIT EPOCH
#
# COMMIT is the hash of the last commit on master and EPOCH its commit date, in
# seconds. GitHub disables the scheduled workflows of a public repository after
# 60 days without activity: when the commit is older than 45 days, the script
# opens a reminder issue, once for this commit.
#
# It needs gh, with GH_TOKEN, and GH_REPO outside of a clone of the repository.
# With DRY_RUN=1, the issues are read but nothing is written: the script prints
# what it would do.
set -eu

author='github-actions[bot]'
label=01-to_plan
limit=45

fail() {
	echo "report-inactivity: $*" >&2
	exit 1
}

[ $# = 2 ] || fail "usage: report-inactivity.sh COMMIT EPOCH"
commit=$1 epoch=$2
printf '%s\n' "$commit" | grep -Eqx '[0-9a-f]{7,64}' || fail "not a commit hash: $commit"
printf '%s\n' "$epoch" | grep -Eqx '[0-9]+' || fail "not a date in seconds: $epoch"

now=$(date +%s)
age=$((now - epoch))
if [ "$age" -le $((limit * 86400)) ]; then
	echo "report-inactivity: the last commit is $((age / 86400)) days old, nothing to do"
	exit 0
fi

tmp=$(mktemp -d) || fail "cannot create a temporary directory"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

marker="<!-- inactivity:$commit -->"

# The last column holds the markers of the description.
gh api --paginate 'repos/{owner}/{repo}/issues?state=all&per_page=100' \
	--jq '.[] | select(.pull_request | not) | [.number, .user.login, ([(.body // "") | scan("<!-- inactivity:[0-9a-f]+ -->")] | join(" "))] | @tsv' \
	>"$tmp/issues" || fail "cannot list the issues"
if AUTHOR=$author MARKER=$marker awk -F '\t' '
	$2 == ENVIRON["AUTHOR"] && index($3, ENVIRON["MARKER"]) { found = 1 }
	END { exit !found }
' "$tmp/issues"; then
	echo "report-inactivity: this commit already has its reminder"
	exit 0
fi

title="Commit on master to keep the daily vulnerability scan running"
{
	printf 'The last commit on `master`, %s, is more than %s days old.\n\n' "$commit" "$limit"
	printf 'GitHub disables scheduled workflows after 60 days without activity, which would stop the daily vulnerability scan. Any commit on `master` answers this reminder.\n\n'
	printf 'A disabled workflow is enabled again from the Actions tab, or with `gh workflow enable vulncheck.yml`.\n\n'
	printf '%s\n' "$marker"
} >"$tmp/body"

if [ "${DRY_RUN:-}" = 1 ]; then
	echo "dry run: gh issue create --title $title --label $label"
	cat "$tmp/body"
else
	gh issue create --title "$title" --label "$label" --body-file "$tmp/body" || fail "gh issue create failed"
fi
