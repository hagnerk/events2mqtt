---
title: 'Detect known vulnerabilities in the published Events2mqtt binaries'
type: 'feature'
created: '2026-12-30'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
context: []
baseline_commit: '69bbca3454ca0c4bca17b5b4edcbbf08b56ee712'
baseline_revision: '69bbca3454ca0c4bca17b5b4edcbbf08b56ee712'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** Nothing checks Events2mqtt for known vulnerabilities, neither before a release nor after it. The code of v2.0.0 has 5 reachable ones today, all in the standard library of Go 1.27.2.

**Approach:** Scan the source with `govulncheck` when a version tag is pushed, before anything is published, and every day on the latest full release. The daily scan reports in one GitHub issue per minor version. A reminder issue warns before GitHub disables the schedule for inactivity.

## Boundaries & Constraints

**Always:**
- Scan the source for the four released platforms, with the Go version of the build: `GO_VERSION` for a tag or a branch, the one read from the published binaries for a release.
- A failure of the scan is never taken for a clean result, nor for a vulnerability.
- Only issues created by `github-actions[bot]` count. The text added by hand to an issue is kept.
- New issues get the label `01-to_plan`.
- The scan script knows nothing about GitHub. The scripts that manage issues are separate.
- Everything in English. One commit per task, prefixed `#3 : `. Tests and Go run in the `go` container.

**Never:**
- Check pull requests, or change `gates.yml`.
- Update `GO_VERSION` or a module: this is another ticket.
- Add `dependabot.yml`, or change the repository settings.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Clean code | scan | exit 0, empty stdout | N/A |
| Vulnerable code | scan | exit 3, one line per vulnerability and package on stdout, log on stderr | N/A |
| Scan fails | no network, code that does not build | exit 1, empty stdout | no issue, the run fails |
| First finding | no issue | issue created | a `gh` failure fails the run |
| Same finding again | open issue lists it | nothing changes | N/A |
| New finding | open issue | section rewritten, comment naming the new IDs | N/A |
| Finding in a closed issue, same release | closed issue lists it | nothing | N/A |
| Other finding after closing | closed issue | new issue with the unlisted IDs only | N/A |
| New release still affected | open issue about the previous release | section rewritten for the new release, comment | N/A |
| Same title, other author | issue of a user | ignored | N/A |
| Last commit on `master` 45 days old or less | reminder | nothing | N/A |
| Last commit older than 45 days | reminder | one issue for this commit, whatever its state afterwards | N/A |

</frozen-after-approval>

## Code Map

- `.github/workflows/release.yml` -- job `gates` calls `gates.yml` and exposes `go-version`; job `release` needs it.
- `.github/workflows/gates.yml` -- `GO_VERSION: "1.27.2"` on its own line in `env`. Do not change.
- `code/build/third-party-licenses.sh` -- style to follow: `#!/bin/sh`, header comment, `set -eu`, tabs, `fail()`.
- `code/build/licenses_test.go` -- helpers `run`, `read`; pattern of a fake command put first in `PATH`.
- The `go` container has neither `gh` nor `jq`; `/bin/sh` is dash. The `claude` container has both.
- `ARCHITECTURE-SPINE.md` AD-15 (gate list, `Workflow`) and the source tree near line 345.

## Tasks & Acceptance

**Execution:**
- [x] `ARCHITECTURE-SPINE.md` -- AD-15: vulnerability check of the tag and daily scan; source tree -- contract first
- [x] `code/build/scan-vulnerabilities.sh`, `scan_test.go` -- `scan-vulnerabilities.sh [module dir]`, pinned `govulncheck` v1.11.0, platforms scanned in parallel; tests with a fake `go` -- one scan for every caller
- [x] `.github/workflows/release.yml` -- job `vulnerabilities`, needed by `release` -- nothing is published otherwise
- [x] `code/build/report-vulnerabilities.sh`, `report_test.go` -- `report-vulnerabilities.sh RELEASE FINDINGS_FILE`, `DRY_RUN=1` -- rows of the matrix tested with a fake `gh`
- [x] `code/build/report-inactivity.sh`, `report_test.go` -- `report-inactivity.sh COMMIT EPOCH`, `DRY_RUN=1` -- same tests
- [x] `.github/workflows/vulncheck.yml` -- daily and manual; optional `ref` input that scans a branch without opening an issue; `contents: read`, `issues: write`
- [x] `docs/dev/releases.md`, `docs/dev/testing.md` -- check, manual scan before a tag, affected release, reminder

**Acceptance Criteria:**
- Given a tag whose code has a known reachable vulnerability, when it is pushed, then the log names it and nothing is published.
- Given a pull request, when its gates run, then no vulnerability is checked.
- Given a manual run on a branch, when it finds a vulnerability, then the run fails and no issue is opened.
- Given a daily run, when it finds a vulnerability and reports it, then the run succeeds and its log shows the release, the platforms and the Go version.

## Implementation Notes

- The approval of the plan on the ticket by the maintainer is taken as the approval of this spec, which only transcribes it.
- Only `./cmd/events2mqtt`, the shipped program, is scanned, and only the entries with a call trace are listed.
- The review findings routed to patch are fixed in one commit. The token is no longer given to the scan, and any difference between the issue and the findings updates the issue.
- Verified after the fixes: every test with `-race`, the integration script, vet, staticcheck and actionlint pass. The source of v1.0.0 gives 5 IDs with Go 1.27.2 and none with 1.27.5. The "Scan" step of `vulncheck.yml`, run with a stub of the scan, gives the expected exit status and report for the statuses 0, 1 and 3, with and without a ref. Both `--jq` filters give the expected columns on a sample, and both dry runs work on the real repository.
- Not verified yet: neither workflow has run on GitHub.

## Spec Change Log

## Review Triage Log

Pass 1, 2026-12-30. BH = blind-hunter, EC = edge-case-hunter, VG = verification-gap. No finding left unfixed makes a CAP criterion or an AD rule fail.

| Finding | Verdict | Route | Evidence |
|---|---|---|---|
| BH, EC, VG: the daily scan targets v1.0.0 until v2.0.0 is published | low | reject | `releases.md` already says to push the tag right after the merge, so at most one run falls in between; its issue can be closed |
| BH, EC: a fix published later is never shown, the issue keeps `N/A` | medium | patch | Only the IDs are compared |
| BH: a vulnerability without a fix blocks every release | medium | patch | Accepted by the maintainer in the discussion (question 5), but `releases.md` says nothing about it |
| BH: new findings enter a ticket whose plan is approved | medium | patch | The comment does not say that the plan has to cover them |
| BH, EC: renaming the issue breaks the match | medium | patch | Exact title match; documented rather than changed, since the title is what identifies the minor version |
| BH: the issue goes stale when findings disappear | low | patch | A partial disappearance is fixed with the `N/A` finding. A clean release leaves the issue open on purpose: step 3 of the procedure closes it |
| BH: nothing says who learns that the daily scan failed | medium | patch | GitHub notifies the last person who edited the schedule; not documented |
| BH: write token exposed to the scan | medium | patch | `GH_TOKEN` is set for the whole workflow, `govulncheck` included |
| BH: the parser depends on text output | low | reject | Recorded in the Design Notes; the version is pinned and a mismatch fails |
| BH: nobody is told to update the pinned scanner | low | patch | One sentence in `releases.md` |
| BH: untested refusals of bad arguments, empty findings, missing `GO_VERSION` | low | reject | Each one is a loud failure or a no-op, on inputs the workflow does not produce |
| BH, VG: logic inside `vulncheck.yml` not tested | medium | defer | Same practice as `release.yml`; the branches are run by hand in the verification. New issue proposed |
| VG: `--jq` filters never run by the tests | medium | defer | No `jq` in the `go` container, documented limit; run by hand on a sample. Same new issue |
| EC, VG: a manual run on a ref without `gates.yml` fails | low | patch | The description of the input promises any tag |
| EC: an abbreviated commit is refused by the checkout | low | patch | Same description |
| EC: an unreadable entry is dropped when the ID has a readable one | low | patch | `read[id]` is set by the other entry |
| VG: the module directory argument is not tested | medium | patch | Mutation survives; the daily scan would check `master` |
| VG: the match on the title is not tested | medium | patch | Mutation survives |
| VG: the choice between two open issues is not tested | medium | patch | Mutation survives |

## Design Notes

`govulncheck` exits with 3 when it finds something. Its text output is parsed rather than its JSON, since the `go` container has no `jq`; the version is pinned, and an exit code 3 without any parsed vulnerability is a failure.

`GOTOOLCHAIN=go1.27.2+auto` scans with that version, and still allows a newer one to build `govulncheck` if it needs it.

The issues are listed with the REST API rather than with a search, whose index lags and could lead to a duplicate.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && CGO_ENABLED=1 go test -race -count=1 ./...'` -- expected: pass
- `scan-vulnerabilities.sh` on the v1.0.0 tag -- expected: 5 IDs with Go 1.27.2, none with 1.27.5
- `actionlint` on the workflows -- expected: no output
