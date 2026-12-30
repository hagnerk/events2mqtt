#!/bin/sh
# Prints an installation access token of the GitHub App configured in GITHUB_APP_DIR.
#
# The directory holds the private key of the app (private-key.pem) and a configuration
# file (app.env) with two KEY=value lines:
#   GITHUB_APP_ID          the App ID shown on the settings page of the app
#   GITHUB_APP_REPOSITORY  the owner/name of the repository the app is installed on
#
# Installation tokens expire after one hour. The current one is cached, and a new one is
# requested only when it has less than five minutes left, so calling this script before
# every GitHub operation costs one API call per hour at most.
set -eu

app_dir=${GITHUB_APP_DIR:-/workspace/infra/dev/data/github-app}
key="$app_dir/private-key.pem"
config="$app_dir/app.env"
cache_dir="${XDG_CACHE_HOME:-$HOME/.cache}/github-app"
cache="$cache_dir/token.json"
api=https://api.github.com

fail() {
    echo "github-app-token: $*" >&2
    exit 1
}

[ -f "$key" ] || fail "private key not found: $key"
[ -f "$config" ] || fail "configuration not found: $config"

# Reads the value of one KEY=value line of the configuration, without executing the file.
setting() {
    sed -n "s/^$1=//p" "$config" | tail -n 1 | tr -d "\r\"'"
}

app_id=$(setting GITHUB_APP_ID)
repository=$(setting GITHUB_APP_REPOSITORY)
[ -n "$app_id" ] || fail "GITHUB_APP_ID is missing from $config"
case "$repository" in
    */*) ;;
    *) fail "GITHUB_APP_REPOSITORY must be set to owner/name in $config" ;;
esac

umask 077
mkdir -p "$cache_dir"

# Serializes concurrent calls, so that only one of them requests a new token.
exec 9>"$cache_dir/lock"
flock 9

now=$(date +%s)
if [ -f "$cache" ]; then
    expires=$(jq -r '.expires_at | fromdateiso8601' "$cache" 2>/dev/null || echo 0)
    if [ "$expires" -gt $((now + 300)) ]; then
        jq -r .token "$cache"
        exit 0
    fi
fi

# The app authenticates with a JSON Web Token signed by its private key. The issue time
# is backdated by a minute to absorb clock drift, and GitHub refuses a token valid for
# more than ten minutes.
base64url() {
    openssl base64 -A | tr '+/' '-_' | tr -d '='
}
header=$(printf '{"alg":"RS256","typ":"JWT"}' | base64url)
payload=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' $((now - 60)) $((now + 540)) "$app_id" | base64url)
signature=$(printf '%s.%s' "$header" "$payload" | openssl dgst -sha256 -sign "$key" -binary | base64url) \
    || fail "could not sign the JSON Web Token with $key"
jwt="$header.$payload.$signature"

github() {
    method=$1
    path=$2
    shift 2
    curl -sS --fail-with-body -X "$method" \
        -H "Authorization: Bearer $jwt" \
        -H "Accept: application/vnd.github+json" \
        -H "X-GitHub-Api-Version: 2022-11-28" \
        "$@" "$api$path"
}

response=$(github GET "/repos/$repository/installation") \
    || fail "could not find the installation of the app on $repository: $response"
installation=$(printf '%s' "$response" | jq -r .id)

# The token is restricted to the configured repository, even if the app is installed on others.
response=$(github POST "/app/installations/$installation/access_tokens" \
    -d "{\"repositories\":[\"${repository#*/}\"]}") \
    || fail "could not create an installation token: $response"

printf '%s' "$response" | jq '{token, expires_at}' > "$cache.tmp"
mv "$cache.tmp" "$cache"
jq -r .token "$cache"
