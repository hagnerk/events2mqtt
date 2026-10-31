---
title: 'Race-test the release gates and publish pre-releases'
type: 'chore'
created: '2026-10-31'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
baseline_revision: '31d180c157baee324a882a52859aea7cefe10972'
baseline_commit: '31d180c157baee324a882a52859aea7cefe10972'
story_key: '1-11-race-test-the-release-gates-and-publish-pre-releases'
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** The release gates run the tests without `-race`, although the service loop of story 1.10 is concurrent (F12). Every tag is published as a full release, so a trial tag cannot be pushed without looking like a real one (F11, A5).

**Approach:** Retrospective item A6, as written in story 11 of `stories.yaml` and in AD-15 of the spine:
- run the unit, scenario and integration tests with `-race`, with CGO enabled only for those steps;
- publish a `vX.Y.Z-<suffix>` tag as a GitHub pre-release.

## Boundaries & Constraints

**Always:**
- The release builds stay `CGO_ENABLED=0`.
- `CGO_ENABLED=1` is set only in the `env` of the two test steps of `gates`.
- Any tag with a `-` after `vX.Y.Z` is a pre-release, for example `v0.9.0-rc.1`. A plain `vX.Y.Z` is a full release, published exactly as today.
- `README.md` changes in the same commit (AD-16).

**Never:**
- No change to the trigger (`v*`), the permissions, the archive names, the platforms or the other gates.
- No action SHA pinning and no Go version matrix: both are deferred F12 items.
- Never push a tag or run `gh`: the workflow run is Kevin's (A5).

## I/O & Edge-Case Matrix

| Scenario | Tag | Expected |
|----------|-----|----------|
| Full release | `v0.9.0` | `gh release create` without `--prerelease` |
| Pre-release | `v0.9.0-rc.1` | `gh release create ... --prerelease` |
| Pre-release, other suffix | `v1.0.0-beta` | `--prerelease` |
| Race in tests | data race in any test | the gates job fails, nothing is built |

</frozen-after-approval>

## Code Map

- `.github/workflows/release.yml`:
  - `gates`, step "Unit and scenario tests" (`go test -count=1 ./...`): add `-race`, with `env: CGO_ENABLED: "1"`;
  - `gates`, step "Integration tests": add `env: CGO_ENABLED: "1"`;
  - `release`, step "Publish the release": choose `--prerelease` from `$VERSION` with a POSIX `case` (`*-*`), then call `gh release create` once.
- `code/test/run-integration-tests.sh`, last line: `go test -tags integration -count=1 ./...` becomes `go test -race -tags integration -count=1 ./...`. Update the header comment if it describes the command.
- `README.md`:
  - line 228 (Tests): the command the script runs now includes `-race`;
  - line 232 (Releases): the tests run with `-race`, and a `vX.Y.Z-<suffix>` tag is published as a pre-release.
- `ubuntu-latest` ships gcc, so `-race` with CGO works there with no extra setup.

## Tasks & Acceptance

**Execution:**
- [x] `.github/workflows/release.yml` -- Run both test steps with `-race` and CGO on, and choose `--prerelease` from the tag.
- [x] `code/test/run-integration-tests.sh` -- Add `-race` to the `go test` call.
- [x] `README.md` -- Update the Tests and Releases paragraphs.

**Acceptance Criteria:** the four `acceptance` lines of story 11 in `_bmad-output/specs/spec-config-handling/stories.yaml` apply verbatim, together with this one:
- Given the `Publish the release` script extracted with `VERSION` set to each tag of the matrix and `gh` stubbed by a shell function that prints its arguments, when it runs, then `--prerelease` appears exactly for the suffixed tags.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace && python3 -c "import yaml,sys; d=yaml.safe_load(open(\".github/workflows/release.yml\")); print(d[\"jobs\"][\"release\"][\"needs\"], list(d[True][\"push\"][\"tags\"]))"'` -- expected: `gates ['v*']` (PyYAML reads `on` as `True`). If PyYAML is missing, parse the file with a throwaway Go program in the scratchpad using `go.yaml.in/yaml/v3` from the module cache.
- Stub check: run the publish step's script under `sh` with `gh() { echo "$@"; }` for `v0.9.0`, `v0.9.0-rc.1` and `v1.0.0-beta` -- expected: `--prerelease` only for the last two.
- `ssh root@go 'cd /workspace/code && sh -n test/run-integration-tests.sh && EVENTS2MQTT_MQTT_HOST=mosquitto sh test/run-integration-tests.sh'` -- expected: every package ok, run with `-race`.
- `ssh root@go 'cd /workspace/code && CGO_ENABLED=1 go test -race -count=1 ./...'` -- expected: all ok.
- Not verifiable here: the workflow run on GitHub (A5, Kevin).

## Implementation Notes

- Implemented by a Sonnet dev agent and checked against the diff by the orchestrator.
- The workflow parses with `go.yaml.in/yaml/v3`; PyYAML is not installed on the go host. `release` still needs `gates`, and the trigger is still `v*`.
- Stub check of the publish script: `--prerelease` appears only for `v0.9.0-rc.1` and `v1.0.0-beta`, not for `v0.9.0`.
- On the go host, `run-integration-tests.sh` against mosquitto and `CGO_ENABLED=1 go test -race ./...` both pass.

## Spec Change Log

## Review Triage Log

| # | Layer | Finding | Verdict | Evidence | Route |
|---|-------|---------|---------|----------|-------|
| 1 | blind, edge | `*-*` matches a hyphen anywhere, and a mistyped trial tag (`v0.9.0rc1`, `v0.9`) becomes a full release | medium | The glob checks neither `X.Y.Z` nor the suffix position; a typo would publish a "Latest" release, which is what A5 must make safe | patch: full release only for exactly `vX.Y.Z` |
| 2 | blind | `CGO_ENABLED: "1"` on the integration step has no comment | low | Only the unit-test step explains it; direct correction | patch |
| 3 | blind, vg | The pre-release choice has no lasting test; it lives inline in YAML | medium | Pre-verified by vg: nothing in the repo runs the step; the stub check is manual | defer (needs moving the logic into a tested script) |
| 4 | blind, edge | The integration script does not enable or check CGO | low | Go stops with "-race requires cgo", which names the cause; README and the script header state the need; dev container and runner have gcc | reject |
| 5 | blind | `--generate-notes` for a full release may start at the last rc | low | GitHub's default start point is unverified here; it only affects the notes text, which can be edited | reject |
| 6 | blind | `-race` may make the e2e waits flaky | low | The e2e suite passed repeatedly under `-race` on the go host; waits are 10 s | reject |
| 7 | blind | README does not say how to test without a C compiler | low | The Tests paragraph states the CGO and compiler need; `go test ./...` still works | reject |
| 8 | blind | The diff leaves out the story artifact, and `doc/thermostat.yml` is staged | false | The commit is scoped to the story's paths; `doc/thermostat.yml` stays out at the user's request | reject |

Review pass 1 (blind hunter, edge case hunter, verification gap): 8 findings, 2 patched, 1 deferred to `deferred-work.md`, 5 rejected, no loopback. After the patches, the gh-stub check gives a full release only for `v0.9.0` and `v10.20.30`; `v0.9.0-rc.1`, `v1.0.0-beta`, `v0.9.0rc1` and `v0.9` are pre-releases. The workflow parses (`on.push.tags: [v*]`, `release` needs `gates`), and `go test -race ./...` and `run-integration-tests.sh` pass.
