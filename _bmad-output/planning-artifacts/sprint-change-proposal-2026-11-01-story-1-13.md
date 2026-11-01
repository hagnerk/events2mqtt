---
date: 2026-11-01
trigger: _bmad-output/implementation-artifacts/epic-1-retro-2026-11-01.md
epic: 1
mode: batch
scope: minor
status: approved
approved_by: Kevin
approved_on: 2026-11-01
---

# Sprint Change Proposal — Story 1.13: keep every retry within its connection and back off when connections flap

## 1. Issue summary

The epic 1 retrospective re-run (2026-11-01, verdict accepted-with-open-items) found two defects at the seam between story 1.10 (delivery state and retry, in the service) and story 1.12 (fresh paho client per connection, own backoff, in the adapter). Kevin decided to fix both before v0.9.0, in a new story 1.13 that bundles action items B1 to B4.

- **F-R2: a retry can cross a reconnection.** A delivery left waiting by a plain PUBACK timeout is deleted only on `ErrNotConnected` (`code/internal/service/service.go:316-319, 330-335`). The adapter installs the fresh client before `Connect` (`code/internal/mqtt/mqtt.go:610-616`), and paho reports `IsConnectionOpen() == true` from CONNACK onwards, before `OnConnect` runs. `Publish` checks only `IsConnectionOpen()` (`mqtt.go:358`). So a `resendDue` that falls due between CONNACK and the `Reconnect` Step goes out on the new connection, ahead of its subscription and its `Reconnect` Step.
  - **Impact, re-assessed for this proposal.** In practice the command resent is the engine's last command. During the outage, every decision change tried to publish, got `ErrNotConnected` and deleted the delivery. The `Reconnect` Step computes from the same inputs, because held messages run after it, so it sends the same command moments later. The concrete effect is therefore an early duplicate, not a wrong command.
  - **What it breaks.** The AD-17 invariant "nothing crosses from one connection to the next", and Kevin's second decision of story 1.12.
- **F-R3: callbacks of two connections can interleave.** The adapter checks `cn.lost`, then calls `OnConnected` (`mqtt.go:209-218`), and the two steps are not atomic. With F-R1's immediate reconnect, the next connection's `OnConnecting` can run in between. The old connection's `OnConnected` then flushes the new connection's held messages and emits a `Reconnect` before the new connection has subscribed (`service.go:138-163`). `Disconnect(0)` on the old client (`mqtt.go:556`) does not wait for paho's router either. So an old connection's `OnMessage` can arrive after the new connection's `OnConnecting`.
- **F-R1: the backoff never grows under flapping.** `run` resets the wait after any connection that reached `OnConnected` (`mqtt.go:557-558`). This matches AD-17's wording, so the gap is in the spec. Two clients sharing an id (for example a dry-run instance on the default `events2mqtt` id) flap with no delay, and every cycle republishes every output. In the retro's end-to-end run this gave 3 cycles in about 1 s and 15 extra commands. paho's own AutoReconnect resets only after 3 s of uptime.
- **F-R9: two guards of story 1.12 have no test.** Removing `held = nil` in `OnConnecting` (`service.go:142`), or making `case <-cn.lost` (`mqtt.go:210`) never ready, keeps the suite green under `-race`.
- **F-R8: the service's `Client.Publish` comment is too narrow** (`service.go:27-34`). `done` also gets `ErrNotConnected` for a command handed over but not acknowledged at a loss, and at `Disconnect`. The adapter's comment (`mqtt.go:339-352`) is right.

### Kevin's decisions (2026-11-01, A8)

| Point | Decision |
| --- | --- |
| B1 mechanism | **Gate plus epoch.** The adapter refuses `Publish` until the current connection has reached `OnConnected`. The service drops, instead of resending, any delivery whose last attempt belongs to an earlier connection. Gate alone and purge on `OnConnecting` alone were rejected: each leaves a window, because the loop's `select` can run `resendDue` before it reads the event. |
| F-R3 | **Included in 1.13.** It is the same mechanism: the connection generation is the epoch. |
| B2 minimum uptime | **3 s**, a fixed constant, as in paho. |
| `mqtt.go` split | **Not in 1.13.** It goes to `deferred-work.md` as its own story after v0.9.0 (P-R2: keep the story narrow). |

## 2. Impact analysis

### Checklist

| Item | Status | Note |
| --- | --- | --- |
| 1.1 Trigger | [x] | Retro re-run of 2026-11-01, F-R1, F-R2, F-R3, F-R8, F-R9; action items B1–B5. |
| 1.2 Problem | [x] | Defects at the seam of 1.10 and 1.12 (F-R2, F-R3), a spec gap (F-R1, AD-17), and missing tests (F-R9). The 1.12 design itself stands. |
| 1.3 Evidence | [x] | Every cited line re-checked against `d13eab9` by this workflow. F-R1 is observed (retro run); F-R2 and F-R3 are *plausible*, traced in the code. |
| 2.1 Current epic | [!] | Epic 1 is accepted with open items and gains story 1.13. The v0.9.0 final tag waits for it. |
| 2.2 Epic changes | [x] | Add story 13. No existing story is modified or rolled back. |
| 2.3–2.5 Other epics | [N/A] | Epic 1 is the only epic. |
| 3.1 PRD (`SPEC.md`) | [N/A] | CAP-12 already asks for a reconnection "with backoff", and says commands from the outage are not queued. The fix brings the code back to those criteria. |
| 3.2 Architecture (spine) | [!] | AD-10 and AD-17: generation, gate, no cross-connection retry, reset rule (sections 4.2–4.3). AD-9: missing derived entry wording (B5, section 4.4). |
| 3.3 UX | [N/A] | No UI; the CLI output is unchanged. |
| 3.4 Other artifacts | [!] | `stories.yaml`, `sprint-status.yaml`, `deferred-work.md`. `README.md` and `doc/known-behaviors.md` change with the code, in the story commit (AD-16). |
| 4.1 Direct adjustment | Viable | Effort low to medium; risk medium (concurrency at the Handler seam, again in `mqtt.go`). |
| 4.2 Rollback | Not viable | Reverting 1.12 brings back paho's replay of stale commands, which is worse. |
| 4.3 MVP review | Not needed | v1 scope is unchanged. |

### Epic impact

Epic 1 stays `in-progress` with story 1.13 in `backlog`. Its retrospective is `done`; the re-run's open items B1–B5 are tracked in `sprint-status.yaml`. B6 (build overrides) and B7 (mosquitto SSH host key, broker-restart check) are Kevin's and are outside this story. B7 is still worth doing before 1.13, because the broker-restart check exercises the reconnection path the story changes.

### Artifact conflicts

- **AD-17, Session:** "reset only after a connection that reached `OnConnected`" is the rule F-R1 exposes. It becomes "after a connection that reached `OnConnected` and stayed up at least 3 s". The connection generation and the `Publish` gate are added.
- **AD-17, Publishing:** "Retries … are dropped during an outage" does not cover the window right after a reconnection. It gains "and never cross a reconnection".
- **AD-10, (Re)connect:** "The loop processes no message of a connection before that connection's `Reconnect` Step" gains "and nothing that a superseded connection reports".
- **AD-9, missing derived entry:** the spine says "seeded by evaluating the derived state at restore time". The as-built leaves the entry unseeded, with the same effect. The wording follows the as-built (B5); no code change.

### Technical impact

- `code/internal/mqtt/mqtt.go`:
  - a generation per connection, passed to the `Handler` callbacks;
  - `Publish` refuses until `OnConnected`;
  - a `minUptime` of 3 s in `run`'s reset rule, overridable in tests like `retryInterval`.
- `code/internal/service/service.go`:
  - the current generation is tracked under the handler's `mu`, with an atomic copy for the loop;
  - callbacks from a superseded generation are ignored;
  - each delivery records its generation, and `resendDue` drops older ones;
  - the `Client` interface comment is fixed.
- Tests in `code/internal/mqtt` and `code/internal/service`; fakes implementing `Handler` or `Client` follow the new signatures.
- `README.md` and `doc/known-behaviors.md`: one sentence on the reset rule each.
- No new dependency, no setting, no state file change.

## 3. Recommended approach

**Direct adjustment:** add story 1.13 to epic 1, apply the spine edits, and run 1.13 through the normal dev loop (Sonnet, full review layer, A7 gate). Then tag v0.9.0.

**Design points of the story:**

1. **Connection generation (F-R3).** The adapter numbers each connection (first connection 1, then +1 for each fresh client). `OnConnecting`, `OnMessage` and `OnConnected` receive that number. The service records the generation that its latest `OnConnecting` announced, under its handler `mu`. It ignores any `OnConnected` or `OnMessage` from an older generation: no `Reconnect` event, no flush, no message. A message dropped that way is like one sent during an outage. The next connection's retained messages restore the inputs.
2. **Publish gate (B1).** `Publish` returns `ErrNotConnected` unless the current connection has reached `OnConnected`, not merely `IsConnectionOpen()`. The `Reconnect` Step still publishes, because `OnConnected` marks the connection before it sends the `Reconnect` event. Commands queued before the sender starts are sent once it starts, as today.
3. **Epoch on deliveries (B1).** The service keeps the current generation in an atomic value, written by `OnConnecting` inside the paho callback, not through the event channel. `transmit` stores it on the delivery. `resendDue` drops a waiting delivery whose generation is older than the current one, with the existing "command dropped while disconnected" warning, instead of resending it. Why this closes F-R2:
   - before `OnConnected`, the gate refuses the resend;
   - after `OnConnected`, the generation has already moved on, because `OnConnecting` always runs first;
   - no timing assumption is needed.
4. **Backoff reset after 3 s (B2).** `run` resets the wait only if the lost connection reached `OnConnected` and stayed up at least `minUptime = 3 s`, measured from `OnConnected` to the loss. Otherwise the backoff continues: 2 s, doubling up to 10 min.
5. **Missing tests (B3) and comment (B4).** As listed in the acceptance criteria.

**Effort and risk:** about half a day to a day of agent work. The risk is in the Handler seam: every fake and every caller changes signature, and the generation must be read and written under the right lock. The story is fenced so that it does not grow into another redesign (P-R2). And unlike 1.12, it must review its seam with the retry state, because that seam is its subject (P-R3).

## 4. Detailed change proposals

### 4.1 Stories

**Artifact:** `_bmad-output/specs/spec-config-handling/stories.yaml`, appended after story `"12"`.

```yaml
- id: "13"
  title: Keep every retry within its connection and back off when connections flap
  description: >-
    Epic 1 retrospective re-run (2026-11-01), B1-B4. A delivery left waiting
    by a PUBACK timeout survives a connection loss, and paho reports the
    fresh connection open from CONNACK, so a retry can be sent on the next
    connection before its subscription and its Reconnect Step (F-R2). An old
    connection's OnConnected can run after the next one's OnConnecting
    (F-R3). The reconnection backoff resets after any connection that
    subscribed, so connections dropped right after SUBACK flap with no delay
    (F-R1). Kevin's decisions (2026-11-01): gate Publish on OnConnected and
    drop, rather than resend, a delivery from an earlier connection
    generation; pass the generation to the Handler callbacks; reset the
    backoff only after 3 s of uptime (CAP-6, CAP-12; AD-10, AD-17).
  acceptance:
    - >-
      Every connection has a generation, the first one 1 and each fresh
      client one more. OnConnecting, OnMessage and OnConnected receive it.
      The service ignores OnConnected and OnMessage from a generation older
      than its latest OnConnecting: no Reconnect event, no flush of held
      messages, no message reaches the loop. Tested deterministically at the
      service by calling the handler in the order OnConnecting(1),
      OnConnecting(2), OnConnected(1), OnMessage(1), then OnConnected(2):
      exactly one Reconnect event follows, after OnConnected(2), and the
      generation-1 message never reaches the loop.
    - >-
      Publish returns ErrNotConnected, synchronously, until the current
      connection has reached OnConnected, even while paho reports the
      connection open. Tested at the adapter with a fake broker that holds
      the SUBACK: a Publish between CONNACK and SUBACK is refused, and one
      after OnConnected is accepted and delivered.
    - >-
      No retry crosses a reconnection (AD-10, AD-17). The service records on
      each delivery the generation current when it was transmitted, and
      resendDue drops, with the "command dropped while disconnected"
      warning, a waiting delivery from an older generation instead of
      sending it. Tested at the service with a forged clock and a fake
      client: a command times out on generation 1, the connection is lost
      and generation 2 reaches OnConnecting, then OnConnected, and the retry
      falls due before the Reconnect event is processed. The fake client
      records no resend, and the Reconnect publication follows. A mutant
      that skips the generation check, and one that removes the Publish
      gate, each fail a test.
    - >-
      The reconnection backoff resets only after a connection that reached
      OnConnected and stayed up at least minUptime = 3 s (paho's rule);
      otherwise it keeps growing, 2 s doubling up to 10 min. Tested with a
      broker that drops every connection right after SUBACK: the gaps
      between attempts grow (test values for retryInterval and minUptime
      are allowed). A connection that stayed up longer than minUptime is
      followed by an immediate attempt.
    - >-
      A connection that subscribed after it was lost is never announced
      (service.go:142, mqtt.go:210; F-R9). At the service: OnConnecting,
      a held message, OnConnecting, OnConnected: the first connection's
      held message is not replayed (kills the mutant that removes held =
      nil). At the adapter: a SUBACK that arrives after the connection was
      lost calls no OnConnected and keeps the backoff growing (kills the
      mutant that makes case <-cn.lost never ready). The story records each
      mutant and the test that kills it.
    - >-
      The Client.Publish comment in internal/service states the adapter's
      ErrNotConnected contract: returned at once while the connection is
      down or not yet subscribed, and reported through done for a command
      queued or handed over but not acknowledged at a loss or at
      Disconnect (F-R8).
    - >-
      Dry-run, the A10 retry policy (5 attempts, 2 s doubling), the
      Disconnect bound and "no adapter goroutine after Disconnect" are
      unchanged, and their existing tests pass.
    - >-
      README.md and doc/known-behaviors.md say that the reconnection delay
      resets after a connection that stayed up for 3 seconds, in the same
      commit (AD-16).
    - >-
      ARCHITECTURE-SPINE.md AD-9, AD-10 and AD-17 read as amended on
      2026-11-01 for story 1.13.
    - >-
      go test -race ./... and the integration script pass; internal/mqtt
      and internal/service also pass go test -race -count=10.
  invoke_dev_with: >-
    Read SPEC.md, ARCHITECTURE-SPINE.md (AD-10, AD-17),
    _bmad-output/planning-artifacts/sprint-change-proposal-2026-11-01-story-1-13.md
    and _bmad-output/implementation-artifacts/epic-1-retro-2026-11-01.md
    (F-R1, F-R2, F-R3, F-R8, F-R9) first. Commit on master. Do not split
    mqtt.go or redesign the adapter: if the fix needs more than the
    generation, the gate, the epoch and the reset rule, stop and ask Kevin.
    The review layer must cover the seam between the service's delivery
    state and the adapter's reconnection. Run the full review layer, and
    record baseline_revision, acceptance criteria and the review log in the
    story artifact. Any deferral that contradicts a CAP or an AD goes back
    to Kevin, not into a severity rating.
```

Rationale: the acceptance list fixes Kevin's four decisions, and each defect gets a test that kills its mutant, so that the vg lens does not find the same gap twice. `invoke_dev_with` addresses P-R2 (no in-story redesign) and P-R3 (the seam is in scope) ahead of B6.

### 4.2 Architecture — AD-17 (`ARCHITECTURE-SPINE.md`)

**AD-17, Session.**

OLD:

```
… with a fresh paho client for every connection and a backoff carried across connections: the first attempt after a loss is immediate, then 2 s doubling up to 10 min, reset only after a connection that reached `OnConnected`. Because each connection has its own client, nothing (queued command, paho hand-off, stored publish, message ID) crosses from one connection to the next. On a connection loss, every command still queued is reported as not sent and dropped (AD-10).
```

NEW:

```
… with a fresh paho client for every connection and a backoff carried across connections: the first attempt after a loss is immediate, then 2 s doubling up to 10 min, reset only after a connection that reached `OnConnected` and stayed up at least 3 s. Because each connection has its own client, nothing (queued command, paho hand-off, stored publish, message ID) crosses from one connection to the next. On a connection loss, every command still queued is reported as not sent and dropped (AD-10). Each connection has a generation, passed to every `Handler` callback; the service ignores what a superseded generation reports. `Publish` refuses a command (`ErrNotConnected`) until the current connection has reached `OnConnected`.
```

**AD-17, Publishing.**

OLD:

```
Retries never trigger a `Step`, are dropped during an outage (AD-10), and never happen in dry-run.
```

NEW:

```
Retries never trigger a `Step`, are dropped during an outage (AD-10), never happen in dry-run, and never cross a reconnection: a waiting delivery whose last attempt belongs to an earlier connection generation is dropped, not resent, and the `Reconnect` Step republishes.
```

Rationale: F-R1 came from the spine's own reset rule, and F-R2 from a sentence that did not cover the window after a reconnection.

### 4.3 Architecture — AD-10

**(Re)connect.**

OLD:

```
The loop processes no message of a connection before that connection's `Reconnect` `Step`, so a retained message never runs ahead of it.
```

NEW:

```
The loop processes no message of a connection before that connection's `Reconnect` `Step`, and nothing that a superseded connection reports, so a retained message never runs ahead of it.
```

### 4.4 Architecture — AD-9 (B5)

**Derived.**

OLD:

```
A missing entry is seeded by evaluating the derived state at restore time, with no warning.
```

NEW:

```
A missing entry stays unseeded, with no warning: the first `Step` evaluates it and records no transition.
```

Rationale: the as-built (`engine.Restore`, `code/internal/engine/state.go:212-222`) leaves it unseeded, as story 10's Code Map chose, with the same effect. No code change.

### 4.5 PRD (`SPEC.md`)

No change (section 2, item 3.1).

### 4.6 Sprint status (`_bmad-output/implementation-artifacts/sprint-status.yaml`)

OLD:

```yaml
  1-12-keep-publishing-off-the-loop-when-the-broker-stops-reading: done
  epic-1-retrospective: done      # re-run after 1.10, 1.11, 1.12 and A5 (verdict rejected on 2026-10-19)
```

NEW:

```yaml
  1-12-keep-publishing-off-the-loop-when-the-broker-stops-reading: done
  1-13-keep-every-retry-within-its-connection-and-back-off-when-connections-flap: backlog
  epic-1-retrospective: done      # re-run after 1.10, 1.11, 1.12 and A5 (verdict rejected on 2026-10-19)
```

Action items:

- B1: `status: open` → `status: in-progress  # story 1.13 added on 2026-11-01; done with story 1.13`.
- B5: `status: open` → `status: in-progress  # spine amended on 2026-11-01 (AD-9, AD-17); done when story 1.13 lands the reset rule`.
- B2, B3, B4: unchanged (`open`, owner story 1.13).

### 4.7 Deferred work (`_bmad-output/implementation-artifacts/deferred-work.md`)

Appended:

```yaml
- source_spec: `_bmad-output/implementation-artifacts/epic-1-retro-2026-11-01.md`
  summary: Split internal/mqtt/mqtt.go (session options, subscribe, send queue and sender, PUBACK waiters, reconnection and backoff, lifecycle guards) into files or types per responsibility, as its own story after v0.9.0.
  evidence: The file grew from 197 to 642 lines in stories 1.10-1.12, and every adapter finding of the retro re-run sits at a seam between those responsibilities; Kevin kept the split out of story 1.13 (2026-11-01).
```

### 4.8 User documentation

Handled inside the story (acceptance 8). In `README.md` (Reconnection paragraph) and `doc/known-behaviors.md`, "and the delay resets after a successful connection" becomes "and the delay resets after a connection that stayed up for 3 seconds".

## 5. Implementation handoff

**Scope: Minor.** One story added inside the existing plan, three spine sentences amended plus one reworded, and no change to v1 scope.

| Who | Does |
| --- | --- |
| Kevin | Approves this proposal. Edits 4.1, 4.2, 4.3, 4.4, 4.6 and 4.7 are then applied and committed by this workflow. |
| Kevin | B7 (mosquitto SSH host key) before story 1.13, if possible, so that the broker-restart check can run on its result. B6 (build overrides) at his convenience. |
| Dev agent (Sonnet), story 1.13 | Implements the story against its acceptance list, with the full review layer and the A7 gate. |
| Kevin | Closes B1–B5 once 1.13 is done, then tags v0.9.0. |

**Success criteria:**

- The generation, gate, epoch, reset-rule and F-R9 tests pass, and each named mutant fails a test.
- `go test -race ./...`, `-count=10` on `internal/mqtt` and `internal/service`, and the integration script pass in the containers.
- AD-9, AD-10 and AD-17 match the as-built.
