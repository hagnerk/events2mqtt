---
title: 'Update Go and golang.org/x/net to fix known vulnerabilities'
type: 'chore'
created: '2026-12-30'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
context: []
baseline_commit: '1252e63083a81d4433f95eb94a9e569bd9c3bcac'
baseline_revision: '1252e63083a81d4433f95eb94a9e569bd9c3bcac'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** The code of v2.0.0 is built with Go 1.27.2, whose standard library has 5 known reachable vulnerabilities, so no v2.0.0 tag can be published. `golang.org/x/net` v0.44.0 also has known ones, which are not reachable.

**Approach:** Build with Go 1.27.5, declared by a `toolchain` line in `code/go.mod` that becomes the only place where this version is set: the `go` development container, the gates, the release and the scan of a branch follow it. Update `golang.org/x/net` to v0.65.0.

## Boundaries & Constraints

**Always:**
- The same version of Go everywhere, `docker compose exec go` included: the image starts from `golang:1.27.0` and sets `GOTOOLCHAIN=auto`.
- The gates and the scan fail, with a message that names the file, when `go.mod` has no `toolchain` line.
- The daily scan keeps the version read from the published binaries, passed in `GO_VERSION`.
- The line `go 1.26.0` stays: it is the minimum version that the code requires.
- Everything in English. One commit per task, prefixed `#19 : `. Go runs in the `go` container only.
- The branch starts from `release/v2.0.0`, which its pull request targets.

**Never:**
- Update another module.
- Change `release.yml`: it keeps using the version given by the gates.
- Rewrite the history kept in `_bmad-output` (retrospectives, reviews, specs of other tickets).

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Scan of a branch | `toolchain go1.27.5`, no `GO_VERSION` | scanned with Go 1.27.5 | N/A |
| Scan of a release | `GO_VERSION=1.27.4` | scanned with Go 1.27.4, `go.mod` ignored | N/A |
| No toolchain line | `go.mod` with `go 1.26.0` only | no scan | exit 1, empty stdout, message naming `go.mod` |
| Gates | `toolchain go1.27.5` | `setup-go` and the output `go-version` get `1.27.5` | the step fails without the line |

</frozen-after-approval>

## Code Map

- `code/go.mod` -- `go 1.26.0`, no `toolchain` line; `x/net` is indirect.
- `.github/workflows/gates.yml` -- `GO_VERSION` in `env`, read by `setup-go` and by the job output `go-version`, which `release.yml` reuses. Steps run in `code/` by default.
- `code/build/scan-vulnerabilities.sh` -- `version=${GO_VERSION:-}`, then a `sed` on `gates.yml`; header comment. The rest works from `$version`.
- `code/build/scan_test.go` -- `scan()` and `TestScanModuleDirectory` write a `gates.yml`.
- `.github/workflows/vulncheck.yml` -- the description of `ref` requires `gates.yml`. Its `setup-go` only provides a `go` command: the scan script chooses the version.
- `infra/dev/docker/go/Dockerfile` -- `FROM golang:1.27`; the official image sets `GOTOOLCHAIN=local`; SSH sessions only get `/etc/environment`. `/go` is a volume, so a downloaded toolchain is kept.
- `docs/dev/releases.md` -- names `GO_VERSION` in `gates.yml` twice. `docs/dev/setup.md` -- describes the `go` container.
- `ARCHITECTURE-SPINE.md` -- table of the stack, "Go toolchain".

## Tasks & Acceptance

**Execution:**
- [x] `code/go.mod`, `ARCHITECTURE-SPINE.md` -- declare `toolchain go1.27.5` -- single source of the version
- [x] `infra/dev/docker/go/Dockerfile` -- `golang:1.27.0`, `GOTOOLCHAIN=auto` -- the `toolchain` line always decides
- [x] `.github/workflows/gates.yml` -- a step reads the version and gives it to `setup-go` and to the job output
- [x] `code/build/scan-vulnerabilities.sh`, `scan_test.go`, `vulncheck.yml` -- read `go.mod`; test the rows of the matrix
- [x] `code/go.mod`, `code/go.sum` -- `golang.org/x/net` v0.65.0
- [x] `docs/dev/releases.md`, `docs/dev/setup.md` -- where the version is set, how the container follows it

**Acceptance Criteria:**
- Given the branch, when its source is scanned, then no known reachable vulnerability is found on the four platforms.
- Given a raised `toolchain` line, when the container, the gates, the release or the scan of a branch run, then they use it without any other change.
- Given the pull request, when its gates run, then they all pass with Go 1.27.5.

## Implementation Notes

- The approval of the plan on the ticket by the maintainer is taken as the approval of this spec, which only transcribes it.
- The scan runs with the exact version (`GOTOOLCHAIN=go<version>`): with `+auto`, a newer `toolchain` line would replace `GO_VERSION`. Only the install of `govulncheck` keeps `+auto`.
- The gates check that the Go in use is the declared one.
- Verified after the fixes of the review, with Go 1.27.5: every test with `-race`, the integration script, gofmt, vet, staticcheck, actionlint and the license notices of the four platforms pass. The scan exits with 0 on the four platforms, and with 3 with `GO_VERSION=1.27.4`, which it does use.
- Not verified yet: the rebuilt image of the `go` container, and the gates on GitHub.

## Spec Change Log

## Review Triage Log

Pass 1, 2026-12-30. BH = blind-hunter, EC = edge-case-hunter, VG = verification-gap. No finding left unfixed makes a CAP criterion or an AD rule fail.

| Finding | Verdict | Route | Evidence |
|---|---|---|---|
| BH: `GO_VERSION` does not override a newer `toolchain` line | medium | patch | Reproduced: `GOTOOLCHAIN=go1.27.4+auto` gives 1.27.5 in `code/`, which contradicts the matrix |
| EC: same, at `scan-vulnerabilities.sh:63-79` | medium | patch | Same evidence |
| EC (claim): the row `GO_VERSION=1.27.4` of the matrix does not hold | medium | patch | Same evidence |
| BH: `TestScanGoVersionFromEnvironment` hides that problem | medium | patch | The fake `go` never applied the `toolchain` line |
| EC: same, for the fake `go` | medium | patch | Same evidence |
| BH: valid `toolchain` lines refused with a misleading message | low | patch | The refusal is loud; only the message is reworded |
| EC: same, for the pattern | low | patch | Same evidence |
| BH: the parser is duplicated in `gates.yml` and in the script | low | reject | One line each; a drift fails loudly, in the new check of the gates or in the one of the scan |
| BH: the gates do not check the Go in use | medium | patch | No step compared `go env GOVERSION` with the version read |
| EC: same, with a `go` line above the `toolchain` line | medium | patch | Same evidence |
| VG: same, with an empty step output | medium | patch | Pre-verified by the layer |
| BH: the `toolchain` line is only followed upwards, and the reason for `golang:1.27.0` is not written | low | patch | True of `GOTOOLCHAIN=auto`; documented as a floor |
| EC: same, for a line older than the image | low | patch | Same evidence |
| EC (claim): "the `toolchain` line always decides" | low | patch | Same evidence, and `gofmt` below |
| BH: "first release of the minor version" becomes wrong with Go 1.28 | low | patch | Replaced by the rule of the floor |
| EC: `gofmt` called directly is the one of the image | low | patch | Checked: 1.27.2 in the `PATH`, 1.27.5 for `go fmt`; documented |
| BH: `golang:1.27.0` freezes the base system | low | reject | Development container without any published port; the SSH server is installed from the current packages |
| BH: older refs without a `toolchain` line can no longer be scanned by hand | low | reject | Required by the matrix, and said by the description of the input |
| BH: no gate checks that `go.mod` is tidy | low | reject | `go mod tidy -diff` and `go mod verify` are clean; a new gate is not needed for this change |
| BH: the message of the gates is not a GitHub annotation | low | reject | Same style as the other steps, and the failed step is named |
| BH: the test without a `toolchain` line repeats the setup and covers one failure | low | reject | An unreadable `go.mod` is a loud failure, before any scan |
| BH: the spec has no recorded results | false | reject | They are recorded here once the review is over |
| VG: nothing builds the new image, and the SSH commands pass without it | medium | defer | Needs a job that builds a development image. The check of the maintainer covers this change. New issue proposed |

## Verification

**Commands** (independent of each other: run them at the same time):
- `ssh root@go 'cd /workspace/code && CGO_ENABLED=1 go test -race -count=1 ./...'` -- expected: pass
- `ssh root@go 'cd /workspace && CGO_ENABLED=1 EVENTS2MQTT_MQTT_HOST=mosquitto sh code/test/run-integration-tests.sh'` -- expected: pass
- `ssh root@go 'cd /workspace/code && sh build/scan-vulnerabilities.sh'` -- expected: exit 0
- vet, staticcheck, gofmt and the license notices of the four platforms -- expected: pass

**Manual checks:**
- By the maintainer, once the image is rebuilt: `docker compose exec -w /workspace/code go go version` gives 1.27.5
