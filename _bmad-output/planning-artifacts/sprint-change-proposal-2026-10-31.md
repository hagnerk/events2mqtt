---
date: 2026-10-31
trigger: _bmad-output/implementation-artifacts/epic-1-retro-2026-10-19.md
epic: 1
mode: batch
scope: moderate
status: approved
approved_by: Kevin
approved_on: 2026-10-31
---

# Sprint Change Proposal — Epic 1 remediation (stories 1.10 and 1.11)

## 1. Issue summary

The epic 1 retrospective (2026-10-19, resumed 2026-10-31) returned a **rejected** verdict, which Kevin confirmed. Three blocking points:

- **CAP-11 is not met (F1).** A derived state's `since()` loses its stop instant after a restart, by two paths: a time-based derived state that flips during the downtime, and a retained message processed before the `Reconnect` Step. In the reference installation, `empty-home` cuts the boiler 30 minutes early.
- **CAP-12 is unverified (F4).** No test drives a real reconnection; a "first connection only" mutant survives every test.
- **The release path never ran and was never reviewed (F11, F12, P1).**

The retrospective also confirmed F2 (a dropped `since` entry does not trigger `SaveAtStart`), F3 (a SUBACK refusal goes undetected) and F5 (a publish that fails while connected is never retried). Kevin decided on 2026-10-31 that F5 gets a bounded retry (A10).

Kevin's decision: the fixes go into two new stories in epic 1, added through this workflow:

- **Story 1.10** — A1, A2, A3, A4, A10: restart and reconnection hardening, bounded publish retry.
- **Story 1.11** — A6: `-race` in the release gates, and pre-release tags published as GitHub pre-releases.

A5 (push a pre-release tag and watch the gates) stays with Kevin, after 1.11. A7–A9 are process and spec changes that Kevin applies; they are not story work.

Evidence: the retrospective's Findings and Action items sections, with source references that still hold at HEAD `5308f6d` (no code change since `e4a5cf5`).

## 2. Impact analysis

### Checklist

| Item | Status | Note |
| --- | --- | --- |
| 1.1 Trigger | [x] | Epic 1 retrospective; origin stories 1.4 (F1 deferral), 1.7 (F2), 1.8 (F3–F5), 1.9 (F11, F12). |
| 1.2 Problem | [x] | Failed approach (CAP-11 deferral rated *low*) plus a new requirement (A10). |
| 1.3 Evidence | [x] | Probes and surviving mutants recorded in the retrospective. |
| 2.1 Current epic | [!] | Epic 1 cannot be accepted as is; it reopens with two stories. |
| 2.2 Epic changes | [x] | Add stories 10 and 11; no existing story is modified or rolled back. |
| 2.3–2.5 Other epics | [N/A] | Epic 1 is the only epic. |
| 3.1 PRD (`SPEC.md`) | [!] | CAP-6 gains a success line for the bounded retry. CAP-11 and CAP-12 are unchanged: the stories meet them. |
| 3.2 Architecture (spine) | [!] | AD-9, AD-10, AD-15, AD-17 change (section 4.3). |
| 3.3 UX | [N/A] | No UI; CLI output is unchanged. |
| 3.4 Other artifacts | [!] | `README.md`, `doc/configuration.md`, `doc/known-behaviors.md`, `.github/workflows/release.yml`, `sprint-status.yaml`. |
| 4.1 Direct adjustment | Viable | Effort medium (1.10) + low (1.11); risk medium (1.10 touches the loop, the store schema and the adapter). |
| 4.2 Rollback | Not viable | The defects are local; reverting 1.8 would discard the service. |
| 4.3 MVP review | Not needed | v1 scope is unchanged; the fixes bring the code back to the spec. |

### Epic impact

Epic 1 goes back from `done` to `in-progress` and gets stories 1.10 and 1.11. Its retrospective is re-run once both land, and that re-run judges the verdict again.

### Artifact conflicts

- **`SPEC.md`**: one CAP-6 success line (A10). The rest of the CAPs already describe the target behavior.
- **`ARCHITECTURE-SPINE.md`**:
  - AD-9: derived values become part of the persisted state (A1);
  - AD-10: the `Reconnect` Step runs before the connection's messages, and a refused subscription is an error (A1, A3);
  - AD-17: publishing becomes asynchronous, with a bounded retry owned by the service (A10);
  - AD-15: the gates run with `-race`, and pre-release tags are published as pre-releases (A6).
- **Overlap with A9.** A9 asks Kevin to rewrite AD-17 as "a publish waits up to `publishTimeout`". Once 1.10 makes publishing asynchronous, the original wording "a publish never blocks the loop" becomes true again. A9's AD-17 point is therefore replaced by the AD-17 edit below; its two other points (`cmd` imports `internal/mqtt`, the AD-4 `$ctx` map) are unchanged.

### Technical impact

- `internal/engine` (Restore, Snapshot), `internal/store` (DTO, golden file), `internal/service` (loop order, async publish, retry timer), `internal/mqtt` (SUBACK check, async publish), `cmd/events2mqtt/run.go` (dropped-entry count), `code/test/e2e` (reconnection test).
- `.github/workflows/release.yml` (gates, `gh release create`).
- No new dependency.

## 3. Recommended approach

**Direct adjustment**: add stories 1.10 and 1.11 to epic 1, apply the spec and spine edits below, and run 1.10 then 1.11 through the normal dev loop. Then Kevin runs A5, and the epic 1 retrospective is re-run.

**Two design choices in this proposal:**

1. **Retry state lives in the service (Kevin, 2026-10-31).** The engine's commanded state keeps its AD-8 meaning, the last decided command. So `changed_at` and the `min_on`/`min_off` holds are unchanged, and `engine` stays pure (AD-1). The service tracks delivery per output (pending, acknowledged, given up). This tracking is not persisted: a restart republishes every output anyway (AD-10).
2. **A1 persists each derived state's last value (recommendation, to confirm).** Seeding `State.derived` by evaluating the derived states at restore time does not fix the downtime path, because the value seen at restart is already the post-flip one. Persisting each derived state's value lets the first Step see the transition, and record it at that Step's instant, the earliest instant the engine can observe. The addition is backward compatible: a state file without the field restores as today, seeded by evaluation, so `version` stays 1.

**Order:** 1.10, then 1.11, then A5. 1.11 does not depend on 1.10, but A5 should exercise the final code.

**Effort and risk:** 1.10 is the size of story 1.8, and its main risk is concurrency in the loop. It must run its full review layer, and its tests must pass under `-race`. 1.11 is small, and since its predecessor 1.9 skipped review, it must not skip its own (A7 lesson).

## 4. Detailed change proposals

### 4.1 Stories

**Artifact:** `_bmad-output/specs/spec-config-handling/stories.yaml`, appended after story `"9"`.

```yaml
- id: "10"
  title: Harden restart and reconnection, and retry unacknowledged publishes
  description: >-
    Epic 1 retrospective items A1, A2, A3, A4 and A10. Keep a derived state's
    since() across a restart (persist derived values, run the Reconnect Step
    before the connection's messages); count a dropped since entry so
    SaveAtStart rewrites the file; treat a per-topic SUBACK refusal (0x80) as
    a failed subscribe; add a reconnection integration test against Mosquitto;
    publish asynchronously and resend an unacknowledged command with backoff,
    at most 5 attempts, from the service (CAP-6, CAP-11, CAP-12; AD-9, AD-10,
    AD-17).
  acceptance:
    - >-
      A1 downtime path: a derived state that is true when the service stops
      and false at restart records its stop instant at the first Step, so
      since(x, true) is finite and counts from that Step. Tested at the engine
      level and through store round-trip.
    - >-
      A1 retained path: a retained message delivered right after subscription
      is processed only after the connection's Reconnect Step; a test drives
      the race deterministically (no reliance on select ordering).
    - >-
      A1 compatibility: a state file without derived values restores without a
      warning, and the store golden file covers the new field.
    - >-
      A1 docs: doc/configuration.md (the since() restart paragraph) describes
      the fixed behavior.
    - >-
      A2: a malformed since entry dropped by the store sets SaveAtStart, and a
      test fails when SaveAtStart is forced to false.
    - >-
      A3: a SUBACK carrying 0x80 for any topic is an error with the topic in
      the message, handled like a failed subscribe; tested with a fake token.
    - >-
      A4: an integration test (integration tag) forces a disconnect by
      connecting a second client with the same client id, then asserts the
      resubscription (a new input message is processed) and exactly one
      publication per output. It fails when OnConnect acts only on the first
      connection.
    - >-
      A10: Publish returns without waiting; the PUBACK or the failure reaches
      the loop as an event. An unacknowledged command is resent on the loop
      timer with doubling backoff starting at 2 s, at most 5 attempts in all,
      then one error log names the output and its topic. A decision change, an
      observed re-assertion or a Reconnect replaces the pending command and
      restarts the count. Retries never trigger a Step, never run while
      disconnected, and never run in dry-run. Tests: acknowledged after a
      retry, giving up after the cap, reset on a decision change.
    - >-
      A10 docs: README.md (Reconnection paragraph) and doc/known-behaviors.md
      describe the bounded retry instead of "not retried".
    - >-
      go test -race ./... and the integration script pass.
  invoke_dev_with: >-
    Read SPEC.md, ARCHITECTURE-SPINE.md and
    _bmad-output/implementation-artifacts/epic-1-retro-2026-10-19.md (F1–F5,
    A1–A4, A10) first. Commit on master. Update doc/ or README.md for any
    user-visible behavior this story delivers, in the same commit (AD-16).
    Run the full review layer, and record baseline_revision, acceptance
    criteria and the review log in the story artifact. Any deferral that
    contradicts a CAP or an AD goes back to Kevin, not into a severity rating.
- id: "11"
  title: Race-test the release gates and publish pre-releases
  description: >-
    Epic 1 retrospective item A6. Add -race to the test gates of
    .github/workflows/release.yml, and publish a tag with a pre-release
    suffix as a GitHub pre-release (AD-15).
  acceptance:
    - >-
      The gates job runs go test -race ./... (CGO enabled for that step only;
      the release builds stay CGO_ENABLED=0), and the integration script runs
      its Go tests with -race.
    - >-
      A tag of the form vX.Y.Z-<suffix> (for example v0.9.0-rc.1) is created
      with gh release create --prerelease; a tag vX.Y.Z is a full release.
    - >-
      The workflow still parses, and README.md's Releases section mentions
      pre-release tags.
    - >-
      Not verifiable locally: the workflow run itself, which Kevin covers in
      A5.
  invoke_dev_with: >-
    Read SPEC.md, ARCHITECTURE-SPINE.md (AD-15) and
    _bmad-output/implementation-artifacts/epic-1-retro-2026-10-19.md (F11,
    F12, A6) first. Commit on master. Run the full review layer even though
    the story is small: story 9 shipped this workflow without one. Record
    baseline_revision, acceptance criteria and the review log in the story
    artifact.
```

Rationale: Kevin's scope decision in the retrospective. The `acceptance` key is new in `stories.yaml`. It carries the retrospective's test requirements so that the story agent cannot drop them (P2, P3).

### 4.2 PRD (`SPEC.md`)

**Section:** CAP-6, success.

OLD:

```
  - **success:**
    - Re-evaluating with no change publishes nothing.
    - When an output is linked through `observed` … This covers a lost command and a manual change on the device alike.
```

NEW (one line appended):

```
    - A command the broker does not acknowledge is sent again with backoff, at most 5 attempts in all, then an error names the output and its command topic. A resend is not a decision change.
```

Rationale: A10 is user-visible behavior. "Re-evaluating with no change publishes nothing" still holds, since a resend is not a re-evaluation.

### 4.3 Architecture (`ARCHITECTURE-SPINE.md`)

**AD-9, Boundary, "Not persisted".**

OLD:

```
    - **Not persisted:** every `State` field outside `Snapshot`, such as the AD-8 instant of an output's last publication, restores as its zero value.
```

NEW:

```
    - `Derived` maps each derived state's name to its last value (a `bool`, finite `float64` or `string`), with no instant. `Restore` seeds the derived values from it, so the first `Step` sees a transition that happened during the downtime and records it at that `Step`'s instant. A missing entry is seeded by evaluating the derived state at restore time, with no warning.
    - **Not persisted:** every `State` field outside `Snapshot`, such as the AD-8 instant of an output's last publication and the delivery state of AD-17, restores as its zero value.
```

Also, under **Schema**, after "every input, latch and output, its value … and `changed_at`", add: "and every derived state's value, as a `derived` array of `{name, value}`".

**AD-10, (Re)connect.**

OLD:

```
  - **(Re)connect:** the first connect and every reconnect take the same path. Paho's `OnConnect` subscribes, then enqueues the `Reconnect` trigger.
```

NEW:

```
  - **(Re)connect:** the first connect and every reconnect take the same path. Paho's `OnConnect` subscribes, then enqueues the `Reconnect` trigger. The loop processes no message of a connection before that connection's `Reconnect` `Step`, so a retained message never runs ahead of it. A topic that the broker refuses in its SUBACK (`0x80`) is a failed subscribe.
```

**AD-17, Publishing.**

OLD:

```
  - **Publishing:** a publish never blocks the loop; it uses `WaitTimeout`.
```

NEW:

```
  - **Publishing:** a publish never blocks the loop. The adapter returns at once, and the PUBACK or the failure comes back to the loop as an event. `internal/service` owns the delivery state of each output (not `engine`, not persisted). It resends an unacknowledged command on the loop timer with doubling backoff from 2 s, at most 5 attempts in all, then logs one error that names the output and its command topic. A new publication for the output (decision change, `observed` re-assertion, `Reconnect`) replaces the pending command and restarts the count. Retries never trigger a `Step`, are dropped during an outage (AD-10), and never happen in dry-run.
```

**AD-15, Workflow.**

OLD:

```
    - unit tests and scenario tests;
    - the integration script.
    
    It then publishes `linux_amd64`, `linux_arm64`, `linux_armv7` and `darwin_arm64` archives with `checksums.txt`.
```

NEW:

```
    - unit tests and scenario tests, with `-race`;
    - the integration script, with `-race`.
    
    It then publishes `linux_amd64`, `linux_arm64`, `linux_armv7` and `darwin_arm64` archives with `checksums.txt`. A tag with a pre-release suffix (`vX.Y.Z-<suffix>`) is published as a GitHub pre-release.
```

**Capability → Architecture Map:** the CAP-6 row adds AD-17 and `service`; the CAP-11 row adds AD-10.

### 4.4 Sprint status (`_bmad-output/implementation-artifacts/sprint-status.yaml`)

OLD:

```yaml
  epic-1: done
  …
  1-9-ship-the-release-workflow-and-the-readme: done
  epic-1-retrospective: done
```

NEW:

```yaml
  epic-1: in-progress
  …
  1-9-ship-the-release-workflow-and-the-readme: done
  1-10-harden-restart-and-reconnection-and-retry-unacknowledged-publishes: backlog
  1-11-race-test-the-release-gates-and-publish-pre-releases: backlog
  epic-1-retrospective: optional  # re-run after 1.10, 1.11 and A5 (verdict rejected on 2026-10-19)
```

The action items stay `open`. Their owners already name the stories. The A9 item text drops "AD-17 publish wait wording", which the AD-17 edit above replaces.

### 4.5 User documentation

Stories 1.10 and 1.11 update these files in their own commits (AD-16), not this proposal:

- `README.md`, Reconnection paragraph: the last sentence ("not retried") becomes the bounded retry. The Releases section mentions pre-release tags.
- `doc/known-behaviors.md`, outage paragraph: same change.
- `doc/configuration.md`, the `since()` restart paragraph: the fixed behavior.

## 5. Implementation handoff

**Scope: Moderate.** The backlog changes (two new stories, epic reopened) and the spine changes, but v1 scope and the epic structure do not.

| Who | Does |
| --- | --- |
| Kevin | Approves this proposal. Then the edits in 4.1–4.4 are applied (by this workflow on approval). |
| Dev agent (Sonnet), story 1.10 | Implements A1–A4 and A10 against the acceptance list, with the full review layer. |
| Dev agent (Sonnet), story 1.11 | Implements A6, with the full review layer. |
| Kevin | Runs A5 (pre-release tag, every gate, the `docker compose` branch of the integration script), then applies A7, A8 and the rest of A9. |
| Retrospective | Re-runs on epic 1 and judges the verdict again. |

**Success criteria:**

- Every acceptance line of 1.10 and 1.11 is met, and `go test -race ./...` plus the integration script pass.
- The F1, F2 and F4 mutants are killed.
- A pre-release tag runs `release.yml` green and produces a GitHub pre-release (A5).
- The re-run retrospective finds CAP-11 met and CAP-12 verified.
