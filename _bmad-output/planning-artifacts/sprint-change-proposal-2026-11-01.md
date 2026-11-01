---
date: 2026-11-01
trigger: code/internal/mqtt/stall_test.go
epic: 1
mode: batch
scope: minor
status: approved
approved_by: Kevin
approved_on: 2026-11-01
---

# Sprint Change Proposal — Story 1.12: keep publishing off the loop when the broker stops reading

## 1. Issue summary

AD-17 promises that "a publish never blocks the loop". Story 1.10 made `Client.Publish` return before the PUBACK, but the call to paho's `pc.Publish` (`code/internal/mqtt/mqtt.go:228`) still runs on the loop's goroutine. In paho v1.5.1, `Publish` hands the packet to the outgoing goroutine through `c.obound` and waits up to `ClientOptions.WriteTimeout` for that hand-off (`client.go:819-831`). With `WriteTimeout` unset, the wait is 30 s. When the broker is still connected but has stopped reading, the TCP buffers fill, the outgoing goroutine blocks on its write, and every later `Publish` blocks the loop for up to 30 s. During that time no message, deadline or retry is processed.

Discovered after story 1.10, while checking the AD-17 wording that A9 left pending. Reproduction: `code/internal/mqtt/stall_test.go` (untracked). A fake broker answers CONNECT, then stops reading. The test sends 64 publications of 1 MiB and fails as soon as one `Publish` holds its caller for more than 500 ms.

Kevin's decision (2026-11-01), option 1:

- one sender goroutine in the adapter, fed by a buffered queue;
- the order of commands is preserved;
- a full queue is a failed attempt, handled by the A10 retry;
- `WriteTimeout` is set to `publishTimeout`.

A9 stays `in-progress` until story 1.12 is done.

## 2. Impact analysis

### Checklist

| Item | Status | Note |
| --- | --- | --- |
| 1.1 Trigger | [x] | Origin story 1.10 (A10, asynchronous publish); found while checking A9's AD-17 point. |
| 1.2 Problem | [x] | Technical limitation: paho's `Publish` is only partly asynchronous. The 1.10 approach is incomplete; nothing is wrong with the design. |
| 1.3 Evidence | [x] | `stall_test.go`; paho v1.5.1 `client.go:819-831`; `mqtt.go:228`. |
| 2.1 Current epic | [!] | Epic 1 stays `in-progress` and gains story 1.12. |
| 2.2 Epic changes | [x] | Add story 12; no existing story is modified or rolled back. |
| 2.3–2.5 Other epics | [N/A] | Epic 1 is the only epic. |
| 3.1 PRD (`SPEC.md`) | [N/A] | CAP-6 (bounded retry) and CAP-12 already describe the target; a full queue goes through the existing CAP-6 retry. |
| 3.2 Architecture (spine) | [!] | AD-17 *Publishing*: the wording stays, and the sentence on how the adapter keeps it is made explicit (section 4.2). |
| 3.3 UX | [N/A] | No UI; CLI output is unchanged. |
| 3.4 Other artifacts | [!] | `stories.yaml`, `sprint-status.yaml` (story key, A9 note). No user documentation changes: the behavior the user sees is already the one documented. |
| 4.1 Direct adjustment | Viable | Effort low; risk medium (concurrency in the adapter, shutdown ordering). |
| 4.2 Rollback | Not viable | Reverting 1.10 brings back a synchronous publish, which is worse. |
| 4.3 MVP review | Not needed | v1 scope is unchanged. |

### Epic impact

Epic 1 gets story 1.12, after 1.10 and 1.11. The retrospective re-run waits for 1.12, A5 and the end of A9. A5 should run on the code with 1.12, so 1.12 goes first.

### Artifact conflicts

- **`ARCHITECTURE-SPINE.md`, AD-17:** the rule already says "a publish never blocks the loop"; 1.12 makes it true. The edit adds how the adapter keeps it (sender goroutine, bounded queue, `WriteTimeout`), so that a later change does not go back to calling paho from the loop.
- **A9:** its AD-17 point ("checked after story 1.10") becomes "checked after story 1.12". Its other two points are unchanged.

### Technical impact

- `code/internal/mqtt/mqtt.go`: the sender goroutine, the queue, `SetWriteTimeout(publishTimeout)`, the sender's start in `Connect` and stop in `Disconnect`.
- `code/internal/mqtt/stall_test.go`: committed with the story; it must pass.
- `code/internal/service/service.go`: `onResult` must treat `ErrNotConnected` reported through `done` like the synchronous case (drop, no retry: AD-10).
- No new dependency, no state file change.

## 3. Recommended approach

**Direct adjustment:** add story 1.12 to epic 1, apply the AD-17 edit, and run 1.12 through the normal dev loop (Sonnet, full review layer). Then Kevin runs A5 and closes A9, and the epic 1 retrospective is re-run.

**Design points of the story:**

1. **One sender, bounded queue (Kevin's decision).** `Publish` checks dry-run and the connection as today, then does a non-blocking send of `(topic, payload, done)` on a buffered channel and returns. A single goroutine reads the channel in order and calls `pc.Publish`. It hands the token to a waiter goroutine, as today, so that waiting for a PUBACK never delays the next command. Only the hand-off to paho is serialized, and it is bounded by `WriteTimeout`.
2. **Full queue.** `Publish` returns an error naming the topic (not `ErrNotConnected`). `transmit` already passes such an error to `failed`, which schedules a retry with backoff. No change to the retry policy.
3. **`WriteTimeout = publishTimeout` (2 s).** A stalled broker holds the sender for at most 2 s per command, and the token then fails with paho's "publish was broken by timeout". That error comes back through `done` as a failed attempt.
4. **Connection lost while a command is queued.** The sender checks the connection before each `pc.Publish`. If the connection is down, it calls `done(ErrNotConnected)` and the service drops the command, like a synchronous `ErrNotConnected`. The next `Reconnect` republishes (AD-10).
5. **Queue size (confirmed by Kevin, 2026-11-01).** A fixed constant of 64. A `Reconnect` publishes every output at once, and a home installation has a few dozen outputs at most. An overflow is not lost: it goes through the retry.

**Effort and risk:** low effort, about half a day of agent work. The risk lies in concurrency at shutdown: the sender stops, `done` callbacks may still be pending, and `Disconnect` can run during a stall. The tests must pass under `-race`, and the story must run its full review layer and meet the A7 gate.

## 4. Detailed change proposals

### 4.1 Stories

**Artifact:** `_bmad-output/specs/spec-config-handling/stories.yaml`, appended after story `"11"`.

```yaml
- id: "12"
  title: Keep publishing off the loop when the broker stops reading
  description: >-
    AD-17 promises that a publish never blocks the loop, but paho v1.5.1's
    Publish waits up to WriteTimeout (30 s by default) to hand the packet to
    its outgoing goroutine (client.go:819-831), and the adapter calls it on
    the loop's goroutine (internal/mqtt/mqtt.go:228). A broker that stays
    connected but stops reading blocks the loop. Kevin's decision
    (2026-11-01): a single sender goroutine in the adapter, fed by a buffered
    queue; order preserved; a full queue is a failed attempt for the A10
    retry; WriteTimeout set to publishTimeout (CAP-6, CAP-12; AD-10, AD-17).
  acceptance:
    - >-
      Publish never calls paho on the caller's goroutine: it checks dry-run
      and the connection, enqueues without blocking, and returns.
      code/internal/mqtt/stall_test.go is committed and passes (no Publish
      holds its caller more than 500 ms against a broker that stopped
      reading).
    - >-
      One sender goroutine calls pc.Publish in queue order; waiting for the
      PUBACK happens off the sender, so one unacknowledged command does not
      delay the next. A test asserts that commands reach the broker in the
      order Publish was called.
    - >-
      A full queue makes Publish return an error naming the topic (not
      ErrNotConnected); the service counts it as a failed attempt and
      retries it with the A10 backoff. Tested at the adapter (queue full
      against a stalled broker) and at the service (the error schedules a
      retry).
    - >-
      ClientOptions.WriteTimeout is publishTimeout. A command the sender
      could not hand to paho within it reaches done as an error, and the
      service retries it. The story records every other use of WriteTimeout
      in paho v1.5.1 and confirms that none of them changes the connection
      behavior.
    - >-
      When the connection is down at send time, the sender calls done with
      ErrNotConnected, and the service drops the command with the existing
      "command dropped while disconnected" warning, with no retry (AD-10).
      Tested.
    - >-
      Disconnect stops the sender; a queued command is not sent and its done
      is called with ErrNotConnected. Disconnect returns within its quiesce
      time plus publishTimeout, even while the broker has stopped reading.
      No goroutine outlives Disconnect (checked in the tests).
    - >-
      Dry-run is unchanged: nothing is queued and done is never called.
    - >-
      ARCHITECTURE-SPINE.md AD-17 reads as in the approved proposal of
      2026-11-01.
    - >-
      go test -race ./... and the integration script pass.
  invoke_dev_with: >-
    Read SPEC.md, ARCHITECTURE-SPINE.md (AD-10, AD-17) and
    _bmad-output/planning-artifacts/sprint-change-proposal-2026-11-01.md
    first. Commit on master, including code/internal/mqtt/stall_test.go.
    Run the full review layer, and record baseline_revision, acceptance
    criteria and the review log in the story artifact. Any deferral that
    contradicts a CAP or an AD goes back to Kevin, not into a severity rating.
```

Rationale: Kevin's option 1. The acceptance list fixes the four points of the decision and the edge cases the sender adds (connection lost while queued, shutdown during a stall), so that the story agent cannot leave them out.

### 4.2 Architecture (`ARCHITECTURE-SPINE.md`)

**AD-17, Publishing.**

OLD:

```
  - **Publishing:** a publish never blocks the loop. The adapter returns at once, and the PUBACK or the failure comes back to the loop as an event.
```

NEW:

```
  - **Publishing:** a publish never blocks the loop. The adapter never calls paho from the caller's goroutine: it puts the command on a bounded queue and returns at once. A single sender goroutine hands the commands to paho in order, each hand-off bounded by `WriteTimeout`, set to the publish timeout. The PUBACK or the failure comes back to the loop as an event. A full queue, or a hand-off that times out, is a failed attempt; a command whose connection is gone by send time is dropped, as during an outage (AD-10).
```

The rest of the bullet ("`internal/service` owns the delivery state…") is unchanged.

Rationale: it states the mechanism that keeps the promise, so that the promise does not regress.

### 4.3 PRD (`SPEC.md`)

No change. CAP-6 already covers the resend of an unacknowledged command, and a full queue goes through it.

### 4.4 Sprint status (`_bmad-output/implementation-artifacts/sprint-status.yaml`)

OLD:

```yaml
  1-11-race-test-the-release-gates-and-publish-pre-releases: done
  epic-1-retrospective: optional  # re-run after 1.10, 1.11 and A5 (verdict rejected on 2026-10-19)
```

NEW:

```yaml
  1-11-race-test-the-release-gates-and-publish-pre-releases: done
  1-12-keep-publishing-off-the-loop-when-the-broker-stops-reading: backlog
  epic-1-retrospective: optional  # re-run after 1.10, 1.11, 1.12 and A5 (verdict rejected on 2026-10-19)
```

A9 item:

OLD:

```yaml
    status: in-progress  # AD-17 wording checked after story 1.10
```

NEW:

```yaml
    status: in-progress  # AD-17 wording checked after story 1.12
```

### 4.5 User documentation

None. The README's Reconnection paragraph and `doc/known-behaviors.md` already describe the bounded retry. A stalled broker now leads to those retries instead of a frozen service.

## 5. Implementation handoff

**Scope: Minor.** One story added inside the existing plan, one sentence of the spine made explicit, no change to v1 scope.

| Who | Does |
| --- | --- |
| Kevin | Approves this proposal. Edits 4.1, 4.2 and 4.4 are then applied by this workflow. |
| Dev agent (Sonnet), story 1.12 | Implements the story against its acceptance list, with the full review layer and the A7 gate. |
| Kevin | Runs A5 on the code with 1.12, then closes A9 (AD-17 checked). |
| Retrospective | Re-runs on epic 1. |

**Success criteria:**

- `stall_test.go` passes, and so do the order, full-queue, lost-connection and shutdown tests.
- `go test -race ./...` and the integration script pass.
- AD-17 matches the as-built, and A9 can be closed.
