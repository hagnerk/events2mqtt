# Developer setup

## The Git hooks

The `infra/dev/data/claude`, `infra/dev/data/ssh` and `infra/dev/data/github-app` directories hold Claude's credentials and personal history, the dev SSH key pair and the private key of the GitHub App. Besides being excluded by `.gitignore`, they are protected by two hooks stored in `.githooks`: `pre-commit` refuses a commit that adds a file under these paths, even one forced with `git add -f`, and `pre-push` refuses to push a commit whose tree contains one, which also catches a commit made with `--no-verify`. Git does not enable versioned hooks on its own, so this has to be done once after cloning:

```sh
git config core.hooksPath .githooks
```

The `pre-commit` hook also runs [Gitleaks](https://github.com/gitleaks/gitleaks) on the staged changes, which catches secrets wherever they are, such as a private key or an API token written in a configuration file. The commit is refused if a secret is found, and also if `gitleaks` is not installed, so that the check cannot be skipped silently. Gitleaks is installed in the `claude` container, but committing from the host requires installing it there too, for example with `brew install gitleaks` on macOS. If a finding turns out to be a false positive, its fingerprint, printed by the hook, can be added to a `.gitleaksignore` file at the root of the repository.

These hooks only protect the clones where they are enabled, and `git commit --no-verify` or `git push --no-verify` still bypasses them.

## The containers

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

## The version of Go

The `go` container runs the version of the `toolchain` line of `code/go.mod`, as the gates and the release do (see [releases.md](releases.md#the-version-of-go)). The version of its image is a floor: `go` never switches to an older version, so the image must not be newer than the `toolchain` line. `GOTOOLCHAIN=auto` makes `go` download the declared one the first time it runs in `code/`. This needs the network, and the download is kept in the `go-path` volume. Outside of `code/`, `go` is the version of the image. `gofmt` called directly is always the one of the image: from `code/`, use `go fmt`, or `"$(go env GOROOT)/bin/gofmt"`, instead. To check the version in use, from the `infra/dev` directory:

```sh
docker compose exec -w /workspace/code go go version
```

A raised `toolchain` line needs no change to the image. A container built from a previous version of its Dockerfile has to be rebuilt once, with `docker compose up -d --build go`.

## The SSH key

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

## The GitHub App

Claude pushes to the repository with the SSH key above, registered as a deploy key. For everything else on GitHub, such as pull requests, issues and releases, the `claude` container provides the [GitHub CLI](https://cli.github.com/) authenticated as a GitHub App. The app has to be given the permissions it needs (for instance read and write on *Contents*, *Issues* and *Pull requests*) and be installed on the repository. Its private key and settings then go in `infra/dev/data/github-app`, which is not versioned either:

| File | Content |
|---|---|
| `private-key.pem` | A private key generated on the settings page of the app |
| `app.env` | `GITHUB_APP_ID=<the App ID shown on that page>` and `GITHUB_APP_REPOSITORY=hagnerk/events2mqtt` |

A GitHub App cannot log in like a user. It signs a short-lived JSON Web Token with its private key and exchanges it for an installation token, which expires after one hour. In the container, `gh` is a wrapper that does this on every call: it runs `github-app-token`, which prints the current installation token from its cache in `~/.cache/github-app`, or requests a new one when it has less than five minutes left, and passes it to the GitHub CLI through `GH_TOKEN`. The token is restricted to the configured repository. Without `private-key.pem`, or when `GH_TOKEN` is already set, `gh` runs as is. Another tool can use the same token with `GH_TOKEN=$(github-app-token)`.
