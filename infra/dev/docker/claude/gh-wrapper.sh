#!/bin/sh
# Runs the GitHub CLI as the GitHub App when its private key is present, so that every
# call gets a valid installation token without any login. Without the key, or when
# GH_TOKEN is already set, the GitHub CLI runs as is.
app_dir=${GITHUB_APP_DIR:-/workspace/infra/dev/data/github-app}

if [ -z "${GH_TOKEN:-}" ] && [ -f "$app_dir/private-key.pem" ]; then
    GH_TOKEN=$(github-app-token) || exit 1
    export GH_TOKEN
fi

exec /opt/gh/bin/gh "$@"
