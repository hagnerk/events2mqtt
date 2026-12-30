---
title: 'Publish the supported versions and the end-of-support procedure'
type: 'chore'
created: '2026-12-30'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
context: []
baseline_commit: '0215c9f7bd5bdf13a70c59659fffa691f1265cbc'
baseline_revision: '0215c9f7bd5bdf13a70c59659fffa691f1265cbc'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** Nothing tells a user which versions of Events2mqtt still receive fixes, nor how to report a vulnerability without making it public. A user who lands on the page of an old release cannot know that it is abandoned.

**Approach:** Add a root `SECURITY.md`, the only source of the support policy, and link to it from the README and from the notes of every full release. Document the procedure to follow when a new line replaces the previous one.

## Boundaries & Constraints

**Always:**
- Only the latest minor line is supported. With `v2.0.0`, `2.0.x` is supported and `1.0.x` is not, even for security fixes.
- The table says "Supported" or "Not supported", without a date or a version of end of support.
- Pre-releases are not in the table; one sentence says they are never supported.
- Vulnerabilities are reported through the private vulnerability reporting of GitHub. No e-mail address, no promised response time.
- Links to `SECURITY.md` in release notes are absolute and target `master`.
- Everything is written in English. One commit per task, with the message prefix `#4 : `.

**Never:**
- Change the binary, or the files put in the archives.
- Change anything on GitHub releases or in the repository settings: this belongs to the delivery of `v2.0.0`.
- Define which versions are scanned for vulnerabilities (#3).
- Delete old releases or turn them into pre-releases, in the documented procedure.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Full release | `VERSION=v2.0.0` | `gh release create` gets `--notes` with the support sentence as one argument, `--generate-notes`, and no `--prerelease` | N/A |
| Pre-release | `VERSION=v2.0.0-rc.1` | `--generate-notes` and `--prerelease`, no `--notes` | N/A |
| Mistyped tag | `VERSION=v2.0.0rc1` | Same as a pre-release | N/A |

</frozen-after-approval>

## Code Map

- `.github/workflows/release.yml` -- step "Publish the release": a regex already separates full releases from pre-releases and sets `$prerelease`, unquoted on purpose. The step runs under `sh`-compatible bash with `set -eu`. `gh release create --notes` is prepended to the notes of `--generate-notes` (documented by `gh`).
- `docs/dev/releases.md` -- two paragraphs, no subsection yet; the first one describes the workflow and the pre-releases.
- `docs/dev/git-workflow.md` -- table row "A bug or security fix for a published version" and section "A fix for a published version".
- `README.md` -- documentation list at the top; the installation example uses `version=v1.0.0`, which becomes an unsupported version.
- `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` -- AD-15 "Workflow" (last paragraph, publication) and AD-16 "Where" (what the README covers).
- Private reporting form: `https://github.com/hagnerk/events2mqtt/security/advisories/new`.

## Tasks & Acceptance

**Execution:**
- [x] `SECURITY.md` -- create with `## Supported versions` (policy, table, pre-releases) and `## Reporting a vulnerability` (private form, not a public issue) -- single source of the policy
- [x] `.github/workflows/release.yml`, `ARCHITECTURE-SPINE.md` (AD-15) -- prepend the support sentence to the notes of full releases only -- reaches users who land on a release page
- [x] `docs/dev/releases.md` -- mention the sentence, and add `## End of support`: before the release, update the table of `SECURITY.md` and the version of the README installation example; after it, put a notice linking to the new version at the top of the notes of the last release of the old line, keeping the existing notes -- repeatable procedure
- [x] `docs/dev/git-workflow.md` -- only the supported line receives fixes, with a link to `SECURITY.md` -- the page currently implies any published version
- [x] `README.md`, `ARCHITECTURE-SPINE.md` (AD-16) -- link to `SECURITY.md`; installation example on `v2.0.0` -- the README must not lead to an unsupported version
- [x] `docs/dev/ticket-workflow.md`, `docs/dev/git-workflow.md` -- describe how a vulnerability that is not public yet is handled: its security advisory is the ticket, and nothing is pushed before the fix is ready to be released -- added by the maintainer after the review

**Acceptance Criteria:**
- Given `SECURITY.md`, when a user reads it, then `2.0.x` is supported, `1.0.x` is not, and the private reporting form is linked.
- Given the end-of-support procedure, when it is followed for `1.0.x` and `v2.0.0`, then no step has to be guessed.
- Given the README, when a user looks for the support policy, then a link leads to `SECURITY.md`.

## Implementation Notes

- The approval of the plan on the ticket by the maintainer was taken as the approval of this spec, which only transcribes it.
- The version of the installation example in the README is an addition to the plan, in the task that already changes this file.
- After the review: safe end-of-support commands, README example updated by every full release, tag pushed right after the merge, conversion of a v1 configuration linked from the notice, absolute link in the README, fix procedure moved to `2.0.x`.
- Verified after the fixes: the publish step with a stub of `gh` gives the arguments of the three rows of the matrix; actionlint 1.7.7 reports nothing on `release.yml`; the relative links and anchors resolve; `git diff --check` is clean. The way the real `gh` combines `--notes` and `--generate-notes` is only documented by its help, and will be seen on the first full release.
- After the review, the maintainer added the handling of private vulnerabilities to this ticket instead of a new one. This settles the finding on the public fix procedure, first routed to `defer`. These two sections were written after the three reviews, which do not cover them.

## Spec Change Log

## Review Triage Log

Pass 1, 2026-12-30. BH = blind-hunter, EC = edge-case-hunter, VG = verification-gap. No finding contradicts a CAP criterion or an AD rule.

| Finding | Verdict | Route | Evidence |
|---|---|---|---|
| BH, EC: old notes lost if `gh release view` fails | medium | patch | The commands were not chained, so the edit still ran |
| BH: running the commands twice adds the notice twice | low | reject | Visible at once and easy to correct; a guard would complicate the example |
| BH, EC: README example stale after a patch release | medium | patch | Only a new minor version updated it |
| BH, EC, VG: version named before it is published | low | patch | The pull request targets the release branch, so only the time between merge and tag remains; say to tag right away |
| BH, EC, VG: README link dead in the archives | low | patch | `SECURITY.md` is not in the archives; an absolute URL is a direct correction |
| BH, EC, VG: `git-workflow.md` still describes fixes of `1.0.x` | medium | patch | Example and last paragraph contradicted the policy |
| BH: upgrade notice silent about the v1 syntax | medium | patch | Version 2 refuses a v1 configuration |
| BH: security fixes follow a public procedure | medium | patch | First deferred; the maintainer then chose to document the process in this ticket |
| VG: publish step not tested by the gates | medium | defer | Predates this change and already in `deferred-work.md`; new issue proposed |
| BH: only the last release of a line gets the notice | low | reject | Decision of the maintainer on the ticket |
| BH: release does not check the table of `SECURITY.md` | low | reject | Documented step; a check would add a new gate |
| BH: content of a report not described | low | reject | Not needed to report, and details can be asked for in the private discussion |
| BH: policy restated in several places | low | reject | The sentence of the release notes was approved with the plan; each copy links to `SECURITY.md` |
| BH: spec does not record its verification | low | reject | Fix would only edit this spec; results are in the Implementation Notes |

## Verification

**Commands:**
- The script of the "Publish the release" step, extracted from the workflow and run with a stub of `gh` for the three rows of the matrix -- expected: the arguments listed there
- `git diff --check` -- expected: no output

**Manual checks:**
- Every relative link and anchor added points to an existing file or heading.
