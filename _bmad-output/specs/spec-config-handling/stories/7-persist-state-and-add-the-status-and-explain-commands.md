---
title: 'Persist state and add the status and explain commands'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: 'c2bf7fd89ac7961b3d0cf3071a4500b82591930c'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/6-add-deadlines-min-on-min-off-holds-and-dst-refusals.md'
deferred:
  - summary: >-
      Save leaves stale temp files after a crash and fails on a single-file bind mount.
    evidence: |-
      Reported by the edge-case reviewer; only matters once run writes the file.
    location: >-
      code/internal/store/store.go
    severity: medium
---

<intent-contract>

## Intent

**Problem:** The engine can export and restore a Snapshot, but nothing persists it, and `status` and `explain` are stubs ("not implemented yet").

**Approach:** Add `internal/store` (versioned JSON DTO, golden-file test, temp+fsync+atomic-rename writes, mapping to and from `engine.Snapshot`, AD-9). Wire `status` and `explain <output>` as library functions over a `Clock`: restore the state file through `engine.Restore`, run an `Inspect` Step, print (CAP-8, CAP-11, CAP-14; AD-9, AD-12). `run` stays unimplemented.

## Boundaries & Constraints

**Always:** `store` is the only owner of the file format and `version`; a missing file is a first start; an unreadable file or unknown version warns and starts empty; undecodable entries are dropped with one warning each; `status` and `explain` never write; instants are RFC 3339 in the configured zone; `explain` uses `engine.FormatTrace`; update README.md and doc/ in the same commit (AD-16).

**Never:** `engine` imports `store`; `run` is not implemented here; no test-only clock option in the binary; `sprint-status.yaml` untouched.

</intent-contract>

## Code Map

- `code/internal/store/store.go` -- Store interface, File implementation, DTO, Marshal/Unmarshal, atomic Save.
- `code/internal/store/store_test.go`, `testdata/state-v1.golden.json` -- golden file, round trip, failure cases.
- `code/internal/engine/step.go` -- `Result.Latches` (latch values after expiry) so Inspect shows expired latches.
- `code/cmd/events2mqtt/inspect.go` -- `view` with `status` and `explain` taking a `clock.Clock`.
- `code/cmd/events2mqtt/main.go` -- `runWith(clock, ...)`, `execStatus`, `execExplain`, shared `loadRules`.
- `README.md`, `doc/configuration.md` -- user documentation.

## Tasks & Acceptance

- [x] `code/internal/store` -- versioned DTO, golden test, atomic writes, Snapshot mapping.
- [x] `code/cmd/events2mqtt` -- status and explain over an Inspect Step with injected clock.
- [x] README.md, doc/configuration.md -- document both commands and the state file.

**Acceptance:**
- Given a state file, when `status` runs, then every input, latch, output and derived state is listed with its value and changed_at, in the configured zone, and the file is untouched.
- Given a held decision, when `explain <output>` runs, then the trace shows `held until <instant>`; an unknown output exits 1.
- Given a missing, unreadable or partly invalid file, then the commands still run, with warnings on stderr.
- Given the same snapshot, then `Marshal` output equals the golden file and loads back unchanged.

## Spec Change Log

## Review Triage Log

### 2026-10-18 - Review pass
- verdicts: 27 findings - high 0, medium 4, low 7, false 1, maybe-false 0 (remaining rejected or deferred as noted)
- findings:
  - `[medium]` `[patch]` docs claimed the service already saves state - reworded in doc/configuration.md
  - `[medium]` `[patch]` removed "status ignores broker settings" test - restored as TestInspectCommandsIgnoreBrokerSettings
  - `[medium]` `[patch]` Save widened file permissions - existing mode kept
  - `[low]` `[patch]` zero instant converted through the zone - skipped for zero, round-trip test added
  - `[medium]` `[defer]` stale *.tmp-* files after a crash, bind-mount rename failure, unknown-version file overwritten by the next Save - belong to run (story 8)
  - `[low]` `[reject]` string quoting in status, nil zone, explain exit code 2, acceptance wording, size limits, future changed_at - not worth the added complexity or excluded by the intent
  - `[false]` `[reject]` verification gap reviewer: no gaps found

## Auto Run Result

Status: done. Added internal/store, status and explain commands (inspect.go), Result.Latches, README and doc updates. gofmt, go vet, go test and staticcheck pass.

## Verification

- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go test ./...'`
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'`
