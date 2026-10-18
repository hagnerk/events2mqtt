---
title: 'Ship the release workflow and the README'
type: 'feature'
created: '2026-10-18'
status: 'done'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
---

## Intent

Add the tag-triggered release workflow (AD-15) with the integration script as a blocking gate on a GitHub-hosted runner, complete the README (installation from release archives, settings, CLI, dry-run next to production) and review `doc/` against the shipped behavior (AD-16).

## Changes

- `.github/workflows/release.yml`: trigger on `v*` tags; job `gates` (Go 1.27.2, gofmt, go vet and staticcheck v0.8.2 with and without the `integration` tag, `go test`, `sh test/run-integration-tests.sh`); job `release` (needs `gates`) builds `linux_amd64`, `linux_arm64`, `linux_armv7`, `darwin_arm64` with `CGO_ENABLED=0` and `-X main.Version=<tag>`, writes `checksums.txt`, publishes with `gh release create`. Write permission only on the release job.
- `README.md`: introduction, Installation section, Releases section; the CLI, settings and dry-run sections already existed.
- `doc/known-behaviors.md`: new, the known behaviors of the spec adapted to the shipped behavior (restart, outage, failed publish, plaintext, etc.). Existing `doc/` files were checked against the shipped behavior and needed no change.

## Verification

- `ssh root@go` workflow parse with go.yaml.in/yaml/v3: pass (`release` needs `gates`, tag trigger `v*`).
- Static checks: referenced script `code/test/run-integration-tests.sh` and its compose file exist, `sh -n` passes; Go version 1.27.2 and staticcheck v0.8.2 match the stack table.
- The four cross-builds of the workflow (including `GOARM=7`) succeed on the go container; gofmt, go vet and `go test ./...` pass; `help` output matches the README.
- Not verifiable here: the workflow itself (GitHub Actions cannot run), Docker and `run-integration-tests.sh` (no Docker), `gh release create`.

## Auto Run Result

Status: done. Not pushed, no tag created.
