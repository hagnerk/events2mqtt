---
title: 'Release Events2mqtt under the MIT License'
type: 'chore'
created: '2026-12-30'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
context: []
baseline_commit: 'bdabc2893a177c85d0953326a72e94b858dbbe4e'
baseline_revision: 'bdabc2893a177c85d0953326a72e94b858dbbe4e'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** Events2mqtt has no license, so nobody may legally reuse it. Its binaries and its repository also distribute third-party content (Go modules, the Go standard library, BMAD) without the notices that their licenses require.

**Approach:** Release it under the MIT License from version 2.0.0 on, with the layout of MQTT2BDD. Generate a `THIRD_PARTY_LICENSES` file from the modules really linked into the binary when the archives are built, and check in the gates that it can be generated. Source: GitHub issue #2, whose plan was approved by the maintainer on 2026-12-30.

## Boundaries & Constraints

**Always:**
- `LICENSE` and `_bmad/LICENSE` are byte-identical to their upstream files.
- The license texts are read from the Go module cache and from GOROOT, in the versions that are compiled; nothing is fetched from a website.
- The script fails, with a message on stderr that names the component, when a linked module or the Go toolchain has no license file. It never produces an incomplete file with a zero exit status.
- paho.mqtt.golang is used under the EDL-1.0; the output says so and contains that text (`edl-v10`).
- Everything written in the repository is in English. Go commands run in the `go` container (`ssh root@go`), never elsewhere.

**Never:**
- No license for the versions before 2.0.0, and no text that suggests one.
- No license header in the source files, no committed copy of `THIRD_PARTY_LICENSES`, no new dependency or external tool.
- No change to the Go code of the program, to the build flags, or to the names and number of the published files.
- No commit, push or change on GitHub by the implementer.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Release platform | `GOOS`, `GOARCH`, `GOARM` of any of the four platforms | stdout holds the Go standard library and the seven linked modules, each with name, version and full license texts | N/A |
| Notice files | A linked module has `NOTICE*` or `PATENTS*` next to its license | Their texts are included too | N/A |
| License missing | A linked module has no `LICENSE*`, `LICENCE*` or `COPYING*` at its root | Nothing usable is produced | Non-zero exit, stderr names the module |
| `go list` fails | The package does not resolve | Nothing usable is produced | Non-zero exit |
| Test-only module | A module is only imported by tests | It is not listed | N/A |

</frozen-after-approval>

## Code Map

- `code/build/` -- does not exist yet; holds the new script and its test.
- `code/test/run-integration-tests.sh` -- style to follow for a script: `#!/bin/sh`, header comment, `set -eu`, tabs, `here=$(cd "$(dirname "$0")" && pwd)`. `/bin/sh` is dash, so there is no `pipefail`: the exit status of `go list` is lost if it is piped into a loop.
- `.github/workflows/release.yml` -- step "Build the archives": the subshell of `build()` runs `go build` in `code/` with `CGO_ENABLED=0 GOOS GOARCH GOARM`; then `cp README.md "$stage/"`. Platforms: linux/amd64, linux/arm64, linux/arm with GOARM=7, darwin/arm64.
- `.github/workflows/gates.yml` -- steps run in `code/`; `go test ./...` there also runs any test of `code/build`.
- Linked modules, identical on the four platforms: `github.com/eclipse/paho.mqtt.golang`, `github.com/expr-lang/expr`, `github.com/gorilla/websocket`, `github.com/nathan-osman/go-sunrise` (its file is `LICENSE.txt`), `go.yaml.in/yaml/v3` (has `NOTICE`), `golang.org/x/net` and `golang.org/x/sync` (have `PATENTS`). `go list -deps` with `{{with .Module}}{{if not .Main}}…{{end}}{{end}}` gives `.Path`, `.Version` and `.Dir`.
- paho ships `LICENSE` (EPL-2.0 text), `NOTICE.md`, `edl-v10` and `epl-v20`.
- GOROOT (`go env GOROOT`, run in `code/`) holds `LICENSE` and `PATENTS`.
- `README.md` -- the `## Installation` section describes the archives; `## Usage` is the last section.
- `docs/dev/releases.md` -- one paragraph on the gates and the archives.
- `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` -- AD-15 (gates, archives) and AD-16 (scope of the README).

## Tasks & Acceptance

**Execution:**
- [x] `LICENSE` -- create from `gh api repos/hagnerk/mqtt2bdd/contents/LICENSE -H 'Accept: application/vnd.github.raw'` -- same license as the sibling project
- [x] `_bmad/LICENSE` -- create from `gh api 'repos/bmad-code-org/BMAD-METHOD/contents/LICENSE?ref=v6.12.4' -H 'Accept: application/vnd.github.raw'` -- notice of the BMAD files kept in the repository
- [x] `code/build/third-party-licenses.sh` -- create, executable; writes the notices of the platform given by `GOOS`, `GOARCH` and `GOARM` (the current one by default) on stdout, with `CGO_ENABLED=0`; resolves the module from its own location -- one source for the gates and the release
- [x] `code/build/licenses_test.go` -- create; covers the matrix by running the script on the real module, and on copies placed in temporary modules whose dependencies are local `replace` directories (no network) -- runs with `go test ./...`, hence in the gates
- [x] `.github/workflows/gates.yml` -- add a step that runs the script for the four platforms -- a dependency without a license is found on the pull request
- [x] `.github/workflows/release.yml` -- add `LICENSE` and the generated `THIRD_PARTY_LICENSES` to each archive -- required by the licenses
- [x] `README.md` -- add `[![License: MIT](https://img.shields.io/badge/License-MIT-yellow)](LICENSE)` under the title, the content of the archives in `## Installation`, and a final `## License` section: MIT from version 2.0.0 on with a link to `LICENSE`, dependency licenses in `THIRD_PARTY_LICENSES` of each archive, BMAD files under their own license with a link to `_bmad/LICENSE`
- [x] `docs/dev/releases.md`, `ARCHITECTURE-SPINE.md` -- describe the new gate, the content of the archives, and the license section of the README (AD-15, AD-16)

**Acceptance Criteria:**
- Given the commands of the "Build the archives" step, when they run in the Go container, then each of the four archives contains the binary, `README.md`, `LICENSE` and `THIRD_PARTY_LICENSES`, and `checksums.txt` is still produced.
- Given the README, when a reader looks for the license, then the badge and the last section link to `LICENSE` and the section says that it applies from version 2.0.0 on.

## Implementation Notes

- The approval of the plan on the ticket by the maintainer was taken as the approval of this spec, which only transcribes it.
- Python was added to the `claude` container on this branch, in its own commit, at the request of the maintainer.
- After the review: content check of the archives in `release.yml`, `path version => path version` for a replaced module, tests with empty license files, documented limits, more precise BMAD paragraph in the README. Nothing was deferred.

## Spec Change Log

## Review Triage Log

Pass 1, 2026-12-30. BH = blind-hunter, EC = edge-case-hunter, VG = verification-gap. No finding contradicts a CAP criterion or an AD rule.

| Finding | Verdict | Route | Evidence |
|---|---|---|---|
| BH: BMAD notice does not name `.claude/skills` | medium | patch | 214 tracked files are there and the README gives no path |
| BH, EC: dead links in `_bmad/LICENSE` | low | patch | The file has to stay identical; a link to the upstream repository in the README gives access to both targets |
| BH: origin and license of BMAD not stated | low | patch | Same README sentence |
| BH, EC: BMAD link broken in the archives | low | reject | True, as for every existing `docs/` link of the same README |
| BH: 2.0.0 pre-releases ambiguous | low | reject | They ship `LICENSE`; the wording is the maintainer's decision |
| BH: gate step repeats a test | low | reject | The step is in the approved plan and names the failure clearly |
| BH, EC, VG: `replace` misattributed or untested | medium | patch | The template pairs the original path with the version of the fork; printing `path version => path version` is simpler and covered by the local fixtures |
| BH, EC: nested license files not read | low | patch | None in the linked modules; the limit was not documented |
| BH: notices only in source comments | low | patch | Same documentation of the limits |
| BH, EC: other names or cases of notice files | low | reject | None in the linked modules; an unknown license name fails loudly |
| BH: `AUTHORS` ignored | false | reject | BSD-2-Clause requires the copyright notice, conditions and disclaimer, all in `LICENSE` |
| BH: empty `NOTICE` prints a bare heading | low | reject | Cosmetic, no such file |
| BH, VG: empty license file untested | medium | patch | Removing `-s` leaves the tests green |
| BH: module list of the test undocumented | low | patch | It is the point where a new dependency is noticed; say so |
| BH: license compatibility not checked | medium | patch | A module under the GPL would pass; document the manual review |
| EC: `CDPATH` | low | reject | Every caller uses `./` or an absolute path |
| EC: cached test result after a `go.mod` change | low | reject | The gates use `-count=1` |
| VG: content of the archives never checked | medium | patch | Nothing fails if a file is missing from an archive |

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && test -z "$(gofmt -l .)" && go vet ./... && go vet -tags integration ./... && CGO_ENABLED=1 go test -race -count=1 ./...'` -- expected: success
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no finding
- The shell of the "Build the archives" step, run in the Go container on a copy of the tree outside `/workspace`, with `VERSION=v0.0.0-test` -- expected: four archives with the expected content
