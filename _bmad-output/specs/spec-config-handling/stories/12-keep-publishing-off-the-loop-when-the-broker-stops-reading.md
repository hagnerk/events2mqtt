---
title: 'Keep publishing off the loop when the broker stops reading'
type: 'bugfix'
created: '2026-11-01'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
baseline_revision: '52b91d690f8fa6d510fb812f19b15f9efac6b4d6'
baseline_commit: '52b91d690f8fa6d510fb812f19b15f9efac6b4d6'
followup_review_recommended: false
story_key: '1-12-keep-publishing-off-the-loop-when-the-broker-stops-reading'
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/planning-artifacts/sprint-change-proposal-2026-11-01.md'
warnings: [oversized]
deferred: []
---

<intent-contract>

## Intent

**Problem:** `Client.Publish` calls paho's `pc.Publish` on the loop goroutine (`code/internal/mqtt/mqtt.go:228`). paho v1.5.1 waits there up to `WriteTimeout` (30 s when unset) to hand the packet over (`client.go:819-831`). A broker that stays connected but stops reading therefore freezes the loop: no message, deadline or retry runs (AD-17, CAP-6, CAP-12).

**Approach:** Kevin's decision (2026-11-01). `Publish` enqueues on a bounded queue of 64 and returns. A single sender goroutine hands the commands to paho in order. Waiting for the PUBACK happens off the sender. A full queue is a failed attempt for the existing retry. `WriteTimeout` is `publishTimeout`. Accepted side effect: paho also uses `WriteTimeout` as the socket write deadline of each PUBLISH (`net.go:286`), so a broker that stops reading for more than 2 s drops the connection, and the normal reconnection path follows (AD-10). Third decision (2026-11-01, after review pass 2, replacing the no-replay store): paho's AutoReconnect is off and the adapter reconnects itself with a fresh paho client for every connection, as a restart does for the MQTT side; every command still queued at a connection loss is dropped (`ErrNotConnected`). The engine state is untouched. On a reconnection, a subscribe timeout reconnects instead of ending the service (CAP-12).

## Boundaries & Constraints

**Always:**
- The eleven `acceptance` lines of story 12 in `_bmad-output/specs/spec-config-handling/stories.yaml` hold verbatim.
- `Publish` keeps its signature and contract: `ErrNotConnected` synchronously when the connection is down, `nil` plus exactly one `done` call otherwise, and in dry-run `nil` with no queueing and no `done`.
- `done` is called exactly once per accepted command: PUBACK (nil), error, or `ErrNotConnected` at send time or at `Disconnect`.
- `Disconnect` is idempotent and safe without `Connect`. After it returns, no goroutine started by the adapter is running.
- Every test passes under `go test -race`. AD-1, AD-2 and AD-10 still hold.
- `code/internal/mqtt/stall_test.go` is committed unchanged in intent; it may only be adjusted to the new code (it must pass).

**Never:**
- No new dependency (no goleak). No change to the retry policy, the delivery state, the engine, `internal/store` or the state file.
- The adapter never blocks the caller: no blocking channel send in `Publish`, and no lock held across a paho call.
- Never move a deferral that contradicts a CAP or an AD into a severity rating: it goes back to Kevin.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Stalled broker | Broker stops reading; 64 publishes of 1 MiB | Every `Publish` returns in < 500 ms | Later ones return the queue-full error |
| Order | 10 publishes on `t/0`…`t/9`, broker reads and acks | Broker receives `t/0`…`t/9` in order | — |
| No PUBACK | Broker never acks `t/0` | `t/1` still reaches the broker | `t/0`'s `done` gets a timeout error after `publishTimeout` |
| Queue full | 64 commands queued, sender blocked | `Publish` returns an error containing the topic, not `ErrNotConnected` | Service: failed attempt, retry at +2 s |
| Write stall | Broker stops reading for > 2 s | Connection lost ("connection to the broker lost" log), not a stall | Pending commands get errors via `done` |
| Down at send time | Command queued, connection then closes | `done(ErrNotConnected)` | Service warns "command dropped while disconnected", no retry |
| Disconnect | Commands still queued, broker stalled | Not sent; each `done(ErrNotConnected)`; returns within 500 ms + `publishTimeout` (+ slack) | — |
| Dry-run | `DryRun: true` | Nothing queued, `done` never called | — |
| No replay | First connection stalls, then closes, with large commands queued and one inside paho's hand-off; the broker accepts a second connection | None of the earlier commands reaches the second connection; a command published after the reconnection does | Their `done` gets an error or `ErrNotConnected`; the service drops or retries per the existing rules |
| Resubscribe timeout | Reconnection succeeds, SUBSCRIBE gets no answer within the subscribe timeout | Connection closed, adapter reconnects, service keeps running | SUBACK refusal, or any failure on the first connection, still calls `OnFatal` |

</intent-contract>

## Code Map

- `code/internal/mqtt/mqtt.go`:
  - `Client` (line 70): add the queue (`chan` of `{topic, payload, done}`, capacity `sendQueueSize = 64`), a stop channel, a `sync.WaitGroup` for the sender and the PUBACK waiters, and a `sync.Once` for `Disconnect`.
  - `options` (line 94): add `opts.SetWriteTimeout(publishTimeout)`, with a comment naming both effects (hand-off bound, socket write deadline that drops a stalled connection).
  - `Connect` (line 192): start the sender with the paho client after `paho.NewClient`. Factor the start into a small method taking a `paho.Client`, so that unit tests can drive the sender with a fake embedding `paho.Client` (pattern: `orderClient`, `mqtt_test.go:101`).
  - `Publish` (line 219): keep the dry-run and connection checks; replace `pc.Publish` and its goroutine by a non-blocking `select` send; on full queue return `fmt.Errorf("publish to %s: send queue full", topic)`. After `Disconnect`, return `ErrNotConnected`.
  - Sender: for each command, if `!pc.IsConnectionOpen()` call `done(ErrNotConnected)`; otherwise `tok := pc.Publish(topic, QoS, false, payload)` and start a waiter that selects on `tok.Done()`, a `publishTimeout` timer and the stop channel, then calls `done` once with nil, the wrapped token error, the timeout error (current wording, line 233), or `ErrNotConnected` on stop. On stop, the sender drains the queue with `done(ErrNotConnected)` and returns.
  - `Disconnect` (line 245): close stop, call `pc.Disconnect(disconnectQuiesce)`, wait for the WaitGroup. The sender can be inside `pc.Publish` for at most `WriteTimeout`.
  - Update the package and `Publish` doc comments to the new mechanism.
  - Reconnection (replaces the pass-2 `noReplayStore`; delete `code/internal/mqtt/store.go` and its use): `options` sets `SetAutoReconnect(false)` and keeps `SetConnectRetry(true)` for the first connection. The connection-lost handler hands over to an adapter-owned reconnect goroutine, tracked by the WaitGroup and stopped by `stop`. That goroutine stops the old connection's sender and drains the queue with `done(ErrNotConnected)`, calls the old client's `Disconnect(0)`, and then builds a fresh `paho.NewClient(c.options(...))` every `connectRetryInterval` until it connects or `Disconnect` runs. It swaps `c.paho` under `mu` and starts a new sender. Each client's `OnConnect` runs the existing `OnConnecting`, subscribe, `OnConnected` path. Keep the log lines "connection to the broker lost, reconnecting" and "reconnecting to the broker". `Publish` returns `ErrNotConnected` while no client is open.
  - Why: paho keeps `c.obound` (`client.go:131`, `172`), its store and its message IDs (`client.go:574`) across an AutoReconnect, and reconnects with no delay after a first loss (`client.go:316`, `skipFirst`). A probe sent 12 commands decided before the loss on the second connection (1 run in 3). A fresh client owns a fresh `obound`, store and ID pool, so nothing crosses.
  - Subscribe on a reconnection: `subscribe` returns a distinguishable result. A no-answer or hand-off timeout on a reconnection closes that client and lets the reconnect goroutine try again. A SUBACK refusal (`0x80`), and any failure on the first connection, still call `OnFatal`.
  - `code/test/e2e/e2e_test.go` `TestReconnectionResubscribesAndRepublishes` (A4) must keep passing unchanged: a duplicate client id kicks the service, which must reconnect by itself.
- paho v1.5.1 `WriteTimeout` uses (record them in Implementation Notes): `client.go:819` (Publish hand-off), `client.go:907` and `983` (Subscribe/SubscribeMultiple hand-off: `subscribe` already fails after `subscribeTimeout`, so only sooner), `client.go:1201` (Unsubscribe, unused), `client.go:1249` → `net.go:286-308` (socket write deadline of each PUBLISH: a write stall drops the connection through `internalConnLost`, `client.go:706/716`). Verified by a probe: lost after 2.01 s with `i/o timeout`.
- `code/internal/mqtt/stall_test.go` -- untracked; `stalledBroker` is reusable for the full-queue, write-stall and Disconnect tests.
- `code/internal/mqtt/mqtt_test.go` -- `TestOptionsFollowTheAdapterContract` gets a `WriteTimeout == publishTimeout` check. Dry-run test stays.
- `code/internal/service/service.go` -- `onResult` (line 324): if `errors.Is(r.err, mqtt.ErrNotConnected)`, warn "command dropped while disconnected" with output and topic, delete the delivery, no retry, as `transmit` does (line 314). `transmit`'s `err != nil` branch already turns the queue-full error into a retry. Update the `Client.Publish` comment (line 27) to mention `done(ErrNotConnected)`.
- `code/internal/service/service_test.go` -- reuse `run`, `expect`, `nextDone`, `waitDeadline`, `setPublishErr` (lines 130, 517-541).
- Docs (AD-16): `README.md:63` (Reconnection paragraph) and `doc/known-behaviors.md:35` -- one sentence: a broker that stays connected but stops reading for more than 2 s has its connection dropped, then the usual reconnection follows.

## Tasks & Acceptance

**Execution:**
- [x] `code/internal/mqtt/mqtt.go` -- Queue, sender, waiters, `WriteTimeout`, `Disconnect` as in the Code Map -- AD-17.
- [x] `code/internal/mqtt/mqtt_test.go` (or a new `sender_test.go`) and `stall_test.go` -- Tests with a fake `paho.Client` for: order, no-PUBACK not delaying the next, down at send time, Disconnect draining with `done(ErrNotConnected)` and no goroutine left (`runtime.NumGoroutine` back to its baseline, polled). Tests against `stalledBroker`: queue full returns an error naming the topic; a write stall gives a lost connection; `Disconnect` returns within `disconnectQuiesce + publishTimeout + 1 s`. Commit `stall_test.go` -- story acceptance 1-6.
- [x] `code/internal/mqtt/order_test.go` (or in the file above) -- A minimal in-test broker that reads CONNECT/PUBLISH, answers CONNACK/PUBACK, and records topics: commands reach it in `Publish` order -- acceptance 2.
- [x] `code/internal/service/service.go` and `service_test.go` -- `ErrNotConnected` through `done` drops with the warning, no deadline armed; a synchronous queue-full error schedules a retry at +2 s -- acceptance 3 and 5.
- [x] `README.md`, `doc/known-behaviors.md` -- The write-stall sentence -- AD-16.
- [x] `code/internal/mqtt/store.go`, `mqtt.go` (`options`), and a test in `sender_test.go` -- The store that keeps no outbound PUBLISH, and a two-phase broker test (first connection: CONNACK then stall; second: records PUBLISH topics): commands published before the drop never arrive on the second connection, while a command published after the reconnection does -- acceptance 8.
- [x] Review patches of pass 1 (see Review Triage Log rows routed `patch`): start the sender in `Connect` under `mu` when `c.paho` is set, refusing when `stopped`, and drain in `Disconnect` after `wg.Wait`, so the lifecycle holds when `Disconnect` runs during `Connect` or when no sender started; a deterministic test where `stop` is closed before the sender takes a queued command and nothing is sent; the README and known-behaviors sentence says the 2 s limit applies while a command is being sent; the `WriteTimeout` comment names the Subscribe hand-off bound; the `Publish` comment says a command already handed to paho at `Disconnect` is reported `ErrNotConnected` although it may have reached the broker.
- [x] `code/internal/mqtt/mqtt.go`, `store.go` (deleted), `sender_test.go`, `mqtt_test.go` -- The adapter-owned reconnection with a fresh paho client, as in the Code Map; the no-replay test made deterministic or repeated (at least 20 runs in one `go test`) with large payloads, a stalled-then-closed first connection, and a check after the early tokens have timed out; a resubscribe-timeout test (fake broker that never answers the second SUBSCRIBE) showing a new connection and no `OnFatal`; the options test expects `AutoReconnect` off -- acceptance 8 and 9.
- [x] Review patches of pass 2 (Review Triage Log, pass 2, rows routed `patch`, minus the store test, now moot): the `WriteTimeout` comment count; one shared `readPacket` helper for the fake brokers (multi-byte remaining length); the service `Client.Publish` comment names the synchronous queue-full error; the `Publish` comment states which losses give `ErrNotConnected` and which give a timeout.
- [x] `README.md`, `doc/known-behaviors.md` -- Commands queued or in flight at a connection loss are dropped, never sent on the next connection; a broker that does not answer the resubscription is retried, not fatal -- AD-16.

**Acceptance Criteria:** the eleven `acceptance` lines of story 12 in `stories.yaml` apply verbatim, together with these:
- Given the stalled broker, when 64 publications of 1 MiB are made, then no `Publish` holds its caller more than 500 ms and `TestPublishNeverBlocksOnAStalledBroker` passes.
- Given `Publish` changed back to call `pc.Publish` directly, when the mqtt tests run, then `TestPublishNeverBlocksOnAStalledBroker` fails.
- Given `onResult` treating `ErrNotConnected` as a failed attempt, when the service tests run, then the new drop test fails.
- Given `SetWriteTimeout` removed, when the mqtt tests run, then the options test and the write-stall test fail.
- Given the adapter reusing one paho client across connections (AutoReconnect back on), when the mqtt tests run, then the no-replay test fails.
- Given a reconnection subscribe timeout routed to `OnFatal`, when the mqtt tests run, then the resubscribe test fails.

## Spec Change Log

### 2026-11-01 — Human decision after review pass 1
- Trigger: review pass 1, edge-case and blind-hunter rows routed `human`. paho replays on reconnection every QoS 1 command it was handed before a connection loss, which contradicts AD-10 and AD-17 (A8). Kevin chose option 1: fix in this story.
- Amended: `stories.yaml` story 12 gains acceptance 8 and AD-17 one sentence (commit 1bc609a); here the Approach, the ten-line reference, the matrix row "No replay", the Code Map store entries, two new tasks and one mutant criterion.
- Known-bad state avoided: a stale command reaching a device after a reconnection, before the `Reconnect` republication.
- KEEP: the whole implementation of the first pass (queue, sender, waiters, `WriteTimeout`, `onResult` drop, tests, docs) stays; the code is patched, not re-derived.


### 2026-11-01 — Human decision after review pass 2
- Trigger: review pass 2, blind-hunter row (high) and edge-case row (medium) routed `human`. Commands decided before a connection loss still reached the next connection through the adapter queue and paho's long-lived `obound` channel (AD-10, AD-17), and a resubscribe timeout ended the service (CAP-12). Kevin chose option 2, in his words: reset the MQTT side as a restart does, and dump every pending command.
- Amended: `stories.yaml` story 12 acceptance 8 rewritten, 9 added, 10 reworded; AD-10 and AD-17 (commit f3398a6). Here: the Approach, the eleven-line reference, matrix rows "No replay" and "Resubscribe timeout", the Code Map reconnection entries (the `noReplayStore` entries are withdrawn), three new tasks, two mutant criteria.
- Known-bad state avoided: a stale command reaching a device after a reconnection; a service that exits on a slow resubscription.
- KEEP: the queue, sender, waiters, `WriteTimeout`, `onResult` drop, lifecycle guards, deterministic stop test, docs and every passing test of passes 1 and 2. The code is patched, not re-derived; only `store.go` and its use go away.

## Review Triage Log

### 2026-11-01 — Review pass
- verdicts: 23 findings — high 0, medium 3, low 17, false 3, maybe-false 0
- findings:
  - `[low]` `[reject]` (intent) The service loop is never driven against a stalled broker; "never blocks the loop" rests on the call graph — `transmit` is the loop's only call into the adapter, and `Publish` no longer touches paho; an e2e stall test adds a fixture, more than a direct correction.
  - `[low]` `[reject]` (intent) Queue full to A10 retry is tested in two halves, never end to end — the join is the generic `err != nil` branch of `transmit`, unchanged by this story; both halves are tested.
  - `[false]` `[reject]` (intent) The `ErrNotConnected`-through-`done` drop in `onResult` goes beyond the intent and changes the retry policy — story acceptance 5 requires it, and it mirrors the existing synchronous drop in `transmit`; backoff and cap are unchanged.
  - `[medium]` `[patch]` (vg, pre-verified) Removing the sender's inner stop check is caught about half the time: `select` picks at random — not applied: the pass halted on the human item below. Fix to apply: a test where `stop` is closed before the sender takes a queued command, asserting nothing is sent.
  - `[low]` `[patch]` (vg) README and known-behaviors claim a broker that stops reading for 2 s is always dropped; the deadline applies only while a PUBLISH write is blocked — grouped with the blind-hunter row of the same claim; not applied (halt). Fix: "while a command is being sent".
  - `[low]` `[patch]` (blind) `Disconnect` during `Connect` lets `startSender` run after `Disconnect` returned — real: `service.Run` disconnects on a signal while `Connect` runs (`service.go:173-178`); grouped with edge rows 1, 2, 7, 8 (sender lifecycle tied to Connect success); not applied (halt). Fix: start the sender under `mu` when `c.paho` is set, refusing when `stopped`, and drain in `Disconnect` after `wg.Wait`.
  - `[low]` `[patch]` (blind) The `WriteTimeout` comment omits the Subscribe hand-off bound (`client.go:907/983`) — direct comment correction; outcome unchanged since `subscribe` already gives up after 10 s through `OnFatal`; not applied (halt).
  - `[low]` `[patch]` (blind) Same overclaim as the vg row on the docs sentence — grouped with it; not applied (halt).
  - `[false]` `[reject]` (blind) `Publish` keeps the caller's payload without copying, so a caller could race — the only caller, `service.transmit`, passes `delivery.payload`, which is built per publication and never mutated (also reused read-only for resends).
  - `[medium]` `[human]` (blind) A token completed by a connection loss is retried instead of dropped — grouped with the edge-case stale-resend row: same root cause (paho keeps in-flight QoS 1 publishes across a reconnection). See Auto Run Result.
  - `[low]` `[reject]` (blind) Queue of 64 against a Reconnect burst of more than 64 outputs — Kevin fixed 64 in the approved proposal (design point 5): "an overflow is not lost: it goes through the retry".
  - `[low]` `[reject]` (blind) `TestPublishNeverBlocksOnAStalledBroker` ignores `Publish`'s return; queue-full is not asserted against `stalledBroker` — the queue-full branch never touches paho, so the gated fake proves it deterministically; a real-broker variant would add timing only.
  - `[low]` `[reject]` (blind) The `runtime.NumGoroutine` baseline could hide a leak — `Disconnect` waits on the WaitGroup that tracks the sender and every waiter, so a leaked adapter goroutine hangs `Disconnect` instead of slipping past; the count is a second check.
  - `[low]` `[patch]` (blind) A command already handed to paho is reported `ErrNotConnected` at `Disconnect` although it may have reached the broker — the `Publish` comment must say so; direct correction; not applied (halt).
  - `[false]` `[reject]` (blind) Story bookkeeping missing from the diff — the story file is finalized by the orchestrator, outside the code diff; tasks, notes and the log are written there.
  - `[low]` `[patch]` (edge) `Disconnect` during `Connect` starts the sender afterwards — grouped with the blind-hunter lifecycle row; not applied (halt).
  - `[low]` `[patch]` (edge) Commands queued before the sender starts never get `done` if `Connect` then fails — grouped with the lifecycle row; not applied (halt).
  - `[medium]` `[human]` (edge) A command handed to paho before a connection loss is resent by paho after the reconnection — verified by a probe (first connection stalls, second records PUBLISH): all 8 commands queued before the drop arrived on the new connection; paho keeps them because `CleanSession && !reconnect` is false (`client.go:574`) and reconnection calls `resume` unconditionally (`client.go:346`), after `persistOutbound` ran before the hand-off (`client.go:811`). Contradicts AD-10 and AD-17. See Auto Run Result.
  - `[low]` `[reject]` (edge) More than 64 outputs fill the queue on every reconnection — same as the blind-hunter row: Kevin's decision, overflow goes through the retry.
  - `[low]` `[reject]` (edge) `TestNotConnectedThroughDoneDropsTheCommand` reads `published` without waiting — the test first waits for the drop warning, which the mutant never logs; the mutant was run and failed the test.
  - `[low]` `[reject]` (edge) Claim: queue full is tested "against a stalled broker" — same as the blind-hunter row; the fake proves the branch.
  - `[low]` `[patch]` (edge) Claim: no goroutine outlives `Disconnect` — false while `Connect` is in progress; grouped with the lifecycle row; not applied (halt).
  - `[low]` `[patch]` (edge) Claim: `Disconnect` reports queued commands — false when no sender runs; grouped with the lifecycle row; not applied (halt).


### 2026-11-01 — Review pass 2
- verdicts: 27 findings — high 1, medium 1, low 23, false 2, maybe-false 0
- findings:
  - `[low]` `[reject]` (intent) The service loop is never driven against a stalled broker — carried: same claim as pass 1 row 1; `transmit` is still the loop's only call into the adapter.
  - `[low]` `[reject]` (intent) Queue full to A10 retry tested in two halves — carried: pass 1 row 2.
  - `[low]` `[reject]` (intent) The hand-off timeout to retry path has no direct test — a hand-off timeout fails the token ("publish was broken by timeout"), `await` passes it to `done`, and the service retries any non-`ErrNotConnected` error (`TestAcknowledgedAfterOneRetry`); a direct adapter test needs stall timing, more than a direct correction.
  - `[low]` `[reject]` (intent) The no-replay test publishes `after` itself instead of going through the `Reconnect` Step — the service's Reconnect republication is covered by `TestReconnectPublishesEveryOutputOnce` and the e2e A4 test; the adapter test settles what the adapter does.
  - `[false]` `[reject]` (intent) The `ErrNotConnected` drop in `onResult` goes beyond the intent — carried: pass 1 row 3.
  - `[low]` `[reject]` (intent) The reconnection that follows a write-stall drop is not tested here — paho's AutoReconnect path is the one the e2e A4 test already drives.
  - `[low]` `[reject]` (vg, pre-verified, filed `defer`) The two `stopped` guards in `Connect` have no test — the process exits right after this path; a test needs a listener that never sends a CONNACK; unlikely to be met, more than a direct correction.
  - `[low]` `[patch]` (vg) `TestCommandsHandedOverBeforeAConnectionLossAreNotReplayed` stops waiting at `after`, so a replay landing later is missed — the mutant still failed it (8 replays), but nothing guarantees the order; fix: wait for the early tokens to time out before checking. Not applied: the pass halted.
  - `[high]` `[human]` (blind) Commands still queued in the adapter, or inside paho's `Publish` hand-off, when the connection drops are sent on the next connection — demonstrated, see Auto Run Result.
  - `[low]` `[patch]` (blind) The `WriteTimeout` comment says three effects and lists two — direct correction; not applied (halt).
  - `[low]` `[reject]` (blind) Queue of 64 against a burst of more than 64 outputs — carried: pass 1, Kevin's decision.
  - `[low]` `[reject]` (blind) No `ErrQueueFull` sentinel — the service handles every non-`ErrNotConnected` error the same way; a sentinel adds public surface for no behavior.
  - `[low]` `[patch]` (blind) `noReplayStore` has no direct test and the options test does not check it — a table test on `Put` and a type assertion in the options test are direct; not applied (halt).
  - `[low]` `[reject]` (blind) A command in flight at a connection loss keeps its paho message ID — real: `messageIds.cleanUp` runs only when no reconnection follows (`client.go:574`). Unlikely to be met (65535 IDs, one per command in flight at a loss); recorded as a residual risk.
  - `[false]` `[reject]` (blind) The `Disconnect` bound is not shown — `pc.Disconnect` returns after at most the quiesce delay (`client.go:493-500`), the sender's hand-off already started before `Disconnect` and ends within `WriteTimeout`, and waiters end on `stop`: the waits overlap, so quiesce plus `publishTimeout` holds.
  - `[low]` `[reject]` (blind) A loss just after the hand-off goes through a retry instead of a drop — the retry is dropped while disconnected, or superseded by the `Reconnect` Step's new publication (new `seq`); only an extra warn line.
  - `[low]` `[patch]` (blind) The fake brokers duplicate packet parsing, and `twoPhaseBroker` assumes a one-byte remaining length — direct correction (shared `readPacket`); not applied (halt).
  - `[low]` `[reject]` (blind) Slow tests and the `NumGoroutine` baseline — carried for the baseline (pass 1); the slow stall tests are bounded (about 9 s for the package).
  - `[low]` `[patch]` (blind) The service's `Client.Publish` comment does not mention the synchronous queue-full error; the drop is written twice — comment fix is direct; the duplicated two lines stay; not applied (halt).
  - `[low]` `[reject]` (edge) Message ID leak — same as the blind row; recorded as a residual risk.
  - `[low]` `[reject]` (edge) A loss between `IsConnectionOpen` and `pc.Publish` yields a stored-only publish reported as a timeout and retried — same outcome as the blind "two ways" row: the retry is dropped or superseded.
  - `[low]` `[reject]` (edge) More than 64 outputs — carried: Kevin's decision.
  - `[medium]` `[human]` (edge) After a reconnection, a Subscribe hand-off blocked for 2 s (formerly 10 s) ends in `OnFatal` and stops the service instead of reconnecting — real (`client.go:983`, `mqtt.go` `subscribe`): CAP-12 asks for reconnection without operator action. Already true with 10 s; this story makes it more likely. See Auto Run Result.
  - `[low]` `[reject]` (edge) paho's own `ErrNotConnected` token is retried instead of dropped — the sender checks `IsConnectionOpen` just before; in the window, the retry is dropped while disconnected.
  - `[low]` `[reject]` (edge) The drop test reads `published` right after `Advance` — carried: pass 1, the warning wait kills the mutant.
  - `[low]` `[reject]` (edge) Claim: queue full tested against a stalled broker — carried: pass 1.
  - `[low]` `[patch]` (edge) The `Publish` comment says a loss before sending gives `ErrNotConnected`; a loss after the open check gives a timeout — comment correction; not applied (halt).


### 2026-11-01 — Review pass 3
- verdicts: 28 findings — high 0, medium 9, low 18, false 1, maybe-false 0
- findings:
  - `[low]` `[reject]` (intent) The service loop is never driven against a stalled broker — carried: pass 1 row 1.
  - `[low]` `[reject]` (intent) Queue full to retry is tested in two halves — carried: pass 1 row 2.
  - `[low]` `[reject]` (intent) Order is tested only on a healthy broker — across a loss, AD-10 requires a drop, not delivery in order; nothing to order.
  - `[false]` `[reject]` (intent) About half the diff covers surfaces the intent does not name — the reconnection work comes from Kevin's two recorded decisions (Spec Change Log, after passes 1 and 2), which amended story 12 and AD-10/AD-17.
  - `[low]` `[reject]` (intent) The hand-off bound (D1) has no direct test — carried: pass 2 row 3.
  - `[low]` `[patch]` (intent) The package comment says `Publish` never calls paho, but it calls `IsConnectionOpen` — comment now says it never makes a blocking paho call.
  - `[medium]` `[patch]` (vg, pre-verified) A failed reconnection attempt is never exercised — added a test with the listener closed and reopened on the same port: second `OnConnected`, delivered `Publish`, and `Disconnect` within its bound while the broker is down.
  - `[medium]` `[patch]` (vg, pre-verified) The retry/fatal boundary of the resubscription is untested — added: 0x80 on the second connection calls `OnFatal` once with no third connection; a first SUBSCRIBE never answered calls `OnFatal`; the SUBACK test asserts `refusedError`.
  - `[medium]` `[patch]` (blind) paho's OnConnect goroutine is outside the WaitGroup and can call `OnConnected`, `OnFatal` or `lose` after `Disconnect` — grouped with edge rows 5 and 7; the handler is tracked under `mu` (refused once stopped), the SUBACK wait ends on `stop`, and no callback runs once stopped; test added.
  - `[low]` `[patch]` (blind) The `Disconnect` bound holds only because `reconnectAttemptTimeout` equals `publishTimeout` — the comment names both.
  - `[low]` `[patch]` (blind) A failed attempt neither drains nor closes its client — it now calls `Disconnect(0)` and drains.
  - `[medium]` `[patch]` (blind) Reconnection retries every 2 s forever, with no backoff, although AD-17 and acceptance 8 say "the same backoff" — doubling from 2 s up to paho's default `MaxReconnectInterval` (10 min), reset after a connection; docs state it.
  - `[low]` `[patch]` (blind) `Connect` sets `c.paho` twice and can reinstall a lost client — the second assignment is removed.
  - `[low]` `[patch]` (blind) `TestPublishNeverBlocksOnAStalledBroker` ignores `Publish`'s result and cites a 30 s wait — asserts the first call is accepted and a queue-full error naming the topic follows; message updated.
  - `[low]` `[patch]` (blind) The options test covers only the first connection — asserts the reconnection options too.
  - `[medium]` `[patch]` (blind) The subscription split has no tests — grouped with the vg boundary row.
  - `[low]` `[patch]` (blind) The docs omit that a SUBACK refusal after a reconnection is fatal, and the real cycle — README and known-behaviors updated.
  - `[low]` `[reject]` (blind) `TestWriteStallLosesTheConnection` allows 15 s and does not check the reconnection — the options test pins `WriteTimeout`; reconnection is covered by the new reconnection tests and e2e A4.
  - `[low]` `[reject]` (blind) The `conn` type is shadowed by test variables — it compiles and reads in context; renaming touches many lines for no behavior.
  - `[medium]` `[patch]` (edge) `lose` closes `lost` before clearing `c.paho`, so a late enqueue can outlive the drains and reach the next connection (AD-10) — grouped with edge row 8; `c.paho` is cleared under `mu` before `lost` closes.
  - `[low]` `[patch]` (edge) `Disconnect` during the first `Connect`, then a successful connect, leaks the client — that branch now disconnects it.
  - `[low]` `[patch]` (edge) A token failed by paho on a connection loss reads as a plain error, so the service retries — grouped with edge rows 4 and 6; `await` reports `ErrNotConnected` when the connection is lost or closed.
  - `[low]` `[patch]` (edge) A close between `IsConnectionOpen` and `pc.Publish` gives paho's not-connected token, retried — same group, same fix.
  - `[medium]` `[patch]` (edge) The OnConnect goroutine may call handlers after `Disconnect` — grouped with the blind OnConnect row.
  - `[low]` `[patch]` (edge) Claim: an unacknowledged command at a loss gets `ErrNotConnected` — same group as the token row; now true.
  - `[medium]` `[patch]` (edge) Claim: no adapter goroutine after `Disconnect` — grouped with the blind OnConnect row.
  - `[medium]` `[patch]` (edge) Claim: a command queued at a loss is never sent on the next connection — grouped with the `lose` order row.
  - `[low]` `[reject]` (edge) Claim: queue full tested against a stalled broker — carried: pass 1.


### 2026-11-01 — Review pass 4 (follow-up)
- verdicts: 34 findings — high 0, medium 10, low 20, false 4, maybe-false 0
- findings:
  - `[medium]` `[patch]` (vg, pre-verified) The two real-loss tests accept any error, so a loss reported as a plain error (retried, not dropped) would pass — grouped with intent row "write stall"; both now assert `ErrNotConnected`.
  - `[medium]` `[patch]` (vg, pre-verified) The backoff has no test — grouped with the backoff entry; accept-and-close broker counting gaps, pure `nextWait` helper for the cap.
  - `[medium]` `[patch]` (blind) The backoff restarts on every `reconnect` call, so a broker that drops right after CONNACK, or never answers the resubscription, is retried every 2 s (or 12 s) forever — backoff entry: the wait lives in `run` across connections, the first attempt after a loss is immediate (as paho's), then 2 s doubling up to 10 min, reset only after a connection that reached `OnConnected`.
  - `[low]` `[patch]` (blind) Reconnection attempts ignore the configured connect timeout (2 s cap) — bound entry: with the attempt wait ending on `stop`, attempts use the configured `ConnectTimeout`; `reconnectAttemptTimeout` removed.
  - `[low]` `[reject]` (blind) The Reconnect burst can exceed the queue of 64 — carried: Kevin's decision (proposal, design point 5).
  - `[medium]` `[patch]` (blind) The backoff has no test — same backoff entry as the vg row.
  - `[low]` `[patch]` (blind) `options()` and `subscribe()` are test-only wrappers — deleted; tests call `connOptions(..., true)` and `subscribeUntil(..., nil)`.
  - `[low]` `[patch]` (blind) The docs omit the 2 s hand-off limit, and that a SUBSCRIBE hand-off can fail after 2 s on the first connection — README and known-behaviors updated.
  - `[low]` `[reject]` (blind) No service test for a late `ErrNotConnected` after the Reconnect replaced the delivery — the `seq` guard is pinned by `TestDecisionChangeResetsTheCycle` (stale result ignored); the error kind does not change that path.
  - `[low]` `[reject]` (blind) `TestQueueFullSchedulesARetry` checks less than its name — carried: pass 1 row 2.
  - `[low]` `[reject]` (blind) The `NumGoroutine` baseline can be flaky — carried: pass 1.
  - `[low]` `[reject]` (blind) Network tests are slow and ignore `-short` — the mqtt package runs in about 14 s; nothing in the repo uses `-short`.
  - `[low]` `[patch]` (blind) Hygiene: long `reconnect` comment line, `fakeToken.Done()` placement, redundant `isStopped` — direct corrections.
  - `[false]` `[reject]` (blind) A clean stop logs "command dropped while disconnected" for each queued command — `Run` disconnects only after the loop has returned (`service.go:188-192`), so those results go to `stopped` and are never handled.
  - `[low]` `[reject]` (intent) The service loop is never driven against a stalled broker — carried: pass 1 row 1.
  - `[medium]` `[patch]` (intent) The write-stall test checks only that some error came back — grouped with the vg loss-error row.
  - `[low]` `[reject]` (intent) Acceptance 4's hand-off-timeout retry overlaps with the loss drop — while the connection is up, a hand-off timeout stays a wrapped error and is retried; only a loss gives `ErrNotConnected`; carried for the missing direct test (pass 2 row 3).
  - `[low]` `[reject]` (intent) "No PUBACK" is tested with a fake client — order against a real broker has its own test; the fake makes the missing PUBACK deterministic.
  - `[low]` `[reject]` (intent) "Service keeps running" on a resubscription timeout is checked at the adapter — only `OnFatal` ends the service, and the test asserts it is never called.
  - `[low]` `[reject]` (intent) Queue full at the service uses a synthetic error — carried: pass 1 row 2.
  - `[low]` `[patch]` (intent) `Connect` calls `pc.Disconnect(0)` while holding `mu`, against "no lock held across a paho call" — unlock first.
  - `[false]` `[reject]` (intent) `stall_test.go` changed in intent — the Boundaries allow adjusting it to the new code; it still asserts the 500 ms bound, plus the queue-full error.
  - `[medium]` `[patch]` (intent) The reconnection schedule differs from paho's (2 s before the first attempt) — backoff entry: the first attempt is immediate.
  - `[low]` `[reject]` (intent) paho's OnConnect goroutine may be in its prologue after `Disconnect` returns — it only checks `stopped` under `mu` and returns, calling nothing.
  - `[false]` `[reject]` (intent) Acceptance 10 is not observable — the orchestrator ran `go test -race ./...` and the integration script on `root@go` (Auto Run Result).
  - `[low]` `[reject]` (intent) Acceptance 4 in `stories.yaml` still says "AutoReconnect … follow", against acceptance 8 — the fix edits the planning intent; Kevin's option 2 (acceptance 8) governs. Raised to Kevin as a one-word wording fix.
  - `[medium]` `[patch]` (intent) A `Disconnect` during a reconnection attempt exceeds acceptance 6's bound (quiesce + `publishTimeout`) — bound entry: the attempt wait also ends on `stop`, then disconnects the attempt's client; doc bound restored; test added.
  - `[medium]` `[patch]` (edge) Backoff restarts after each loss — backoff entry.
  - `[low]` `[reject]` (edge) A first connection lost during its initial SUBSCRIBE ends the service through `OnFatal` — acceptance 9 requires any subscribe failure on the first connection to be fatal.
  - `[low]` `[patch]` (edge) A late SUBACK on a lost connection still calls `OnConnected` — the handler returns when `lost` is closed.
  - `[medium]` `[patch]` (edge) The attempt wait ignores `stop`, and paho applies `ConnectTimeout` twice — bound entry.
  - `[medium]` `[patch]` (edge) Claim: the docs promise a backoff that a resubscribe failure resets — backoff entry; docs updated.
  - `[low]` `[patch]` (edge) Claim: the Publish doc says paho is only called from the sender — reworded: never a blocking paho call on the caller's goroutine.
  - `[false]` `[reject]` (edge) Claim: the AutoReconnect mutant may pass silently — run by the orchestrator: it fails the no-replay and options tests.

## Design Notes

**Why waiters select on stop.** `Disconnect` must return within quiesce + `publishTimeout` while tokens may never complete. A waiter that only used `WaitTimeout` could outlive `Disconnect` by up to `publishTimeout`. Selecting on the stop channel ends it at once. The service ignores a late `done`, since its sender selects on `stopped` (`service.go:307-311`).

**Sender sketch:**

```go
for {
	select {
	case <-c.stop:
		c.drain() // done(ErrNotConnected) for every queued command
		return
	case cmd := <-c.queue:
		if !pc.IsConnectionOpen() { cmd.done(ErrNotConnected); continue }
		tok := pc.Publish(cmd.topic, QoS, false, cmd.payload) // ≤ WriteTimeout
		c.wg.Add(1); go c.await(tok, cmd)
	}
}
```

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go vet -tags integration ./...'` -- expected: no output
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./... && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags integration ./...'` -- expected: no findings
- `ssh root@go 'cd /workspace/code && go test -race -count=1 ./...'` -- expected: all ok
- `ssh root@go 'cd /workspace/code && go test -race -count=5 ./internal/mqtt/ ./internal/service/'` -- expected: ok, no flake
- `ssh root@go 'cd /workspace/code && EVENTS2MQTT_MQTT_HOST=mosquitto sh test/run-integration-tests.sh'` -- expected: every package ok
- Mutants: the three mutants of the Acceptance Criteria, then revert -- expected: each fails the named test

## Implementation Notes

- Implemented by a Sonnet dev agent; checked against the diff by the orchestrator.
- paho v1.5.1 uses of `WriteTimeout` and their effect with `publishTimeout` (2 s):
  - `client.go:819` -- Publish hand-off to the writer goroutine: the sender is held at most 2 s per command.
  - `client.go:907`, `983` -- Subscribe and SubscribeMultiple hand-off: a blocked hand-off fails the subscription after 2 s instead of 10 s. On the first connection that ends in `OnFatal`; on a reconnection it now reconnects (acceptance 9).
  - `client.go:1201` -- Unsubscribe hand-off: unused.
  - `client.go:1249` → `net.go:286-308` -- socket write deadline of each PUBLISH: a write blocked for 2 s drops the connection (`internalConnLost`), then the adapter's own reconnection follows. Accepted by Kevin (commit 52b91d6).
- Beyond the Code Map: the sender checks `stop` again after taking a command, because `select` picks at random when both channels are ready.
- Reconnection (Kevin's option 2, commit f3398a6): paho's AutoReconnect is off. `run`/`reconnect` build a fresh paho client per connection, install it under `mu` before `Connect` (paho calls OnConnect before the connect token completes: the orchestrator found this race, `TestPublishFromOnConnectedAfterAReconnection` covers it), and double the wait from 2 s up to 10 min (paho's default `MaxReconnectInterval`), reset after a connection. On a loss, `lose` clears `c.paho` and closes `lost` under `mu`, and the queue is drained with `ErrNotConnected`. The OnConnect handler is tracked by the WaitGroup, its SUBACK wait ends on `stop`, and no handler runs once stopped.
- The `noReplayStore` of pass 2 was removed: a fresh client owns a fresh outgoing channel, store and message-ID pool, so the message-ID residual of pass 2 is gone too.
- Implemented by a Sonnet dev agent over three passes; the orchestrator verified each pass against the diff and ran every verification command and mutant itself.
- Follow-up pass: the backoff lives in `run` across connections (first attempt immediate, then 2 s doubling up to 10 min through `nextWait`, reset after a connection that reached `OnConnected`); a connection attempt ends on `stop`, and attempts use the configured connect timeout (`reconnectAttemptTimeout` removed). `await` waits up to `lostGrace` (250 ms) for the loss signal on a token error or a PUBACK timeout, because paho fails the token just before it reports the loss; a genuine missing PUBACK on a live connection is reported 250 ms later.

## Auto Run Result

### Pass 1

Status: blocked
Blocking condition: deferral contradicts AD-10, AD-17: needs a human decision

**Finding (edge-case hunter, grouped with a blind-hunter row).** paho resends, after a reconnection, every QoS 1 command it was handed before the connection was lost. With `CleanSession=true`, a connection loss followed by a reconnection does not clean paho's store or tokens (`client.go:574`: `if c.options.CleanSession && !reconnect`). The reconnection then replays the stored publishes (`client.go:346`, `resume`). `Publish` writes the packet to the store (`persistOutbound`) before the hand-off to the writer goroutine, so even a command whose hand-off timed out is replayed. Probe (temporary test, removed): first connection stalled, second connection recording PUBLISH packets. The 8 commands published before the drop all arrived on the new connection, although their `done` had already reported an error, so the service had already retried or dropped them.

**Rules it contradicts:**
- AD-10, *During an outage*: "Publications are dropped, with no offline queue; the next `Reconnect` restores the devices."
- AD-17, *Prevents*: "stale queued commands"; *Publishing*: "a command whose connection is gone by send time is dropped, as during an outage (AD-10)."
- CAP-12, partially: "commands computed during the outage are not queued". This holds for commands computed during the outage, but a command handed to paho in the instant between the sender's `IsConnectionOpen` check and `pc.Publish` is stored too, since paho's `IsConnected` stays true while reconnecting.

**Known triggers:**
1. A broker that stops reading: the 2 s write deadline drops the connection, and every command already handed over is replayed on the next connection. This story makes this path the normal outcome of a stall.
2. Any connection loss (broker restart, network cut) while QoS 1 commands are unacknowledged. This existed before this story.
3. The race between the sender's `IsConnectionOpen` check and `pc.Publish` when the connection drops in between (paho stores the publish while reconnecting).

The replayed commands are sent before the `Reconnect` Step republishes the current decision, so each device ends in the right state. In between, it may briefly receive a stale command (for example the boiler relay switched ON, then OFF again).

**Options:**
1. **Fix in this story.** Give paho a store that keeps nothing across connections, so that a command handed over before a connection loss is never replayed. Its token then times out, the service's retry is dropped while disconnected, and the `Reconnect` Step republishes. Medium effort: a small `paho.Store` implementation plus a reconnection test with a two-phase fake broker.
2. **Amend AD-10 and AD-17.** Accept that commands in flight at a connection loss may be sent once more after the reconnection, before the `Reconnect` republication corrects them, and document it in `doc/known-behaviors.md`.
3. **Accept a documented gap** for v1, recorded in `deferred-work.md` and the known behaviors, and fixed in a later story.

**Review pass outcome.** 23 findings: 2 medium routed `human` (this item). 10 low and 1 medium routed `patch` but not applied, because the pass halted. Details in the Review Triage Log: the sender lifecycle against `Disconnect` during `Connect`, a deterministic test of the stop check, the docs sentence "while a command is being sent", the `WriteTimeout` comment, and the `Publish` comment at `Disconnect`. 7 low rejected, 3 false.

**Verification that ran (before review).** On `root@go`: `gofmt -l`, `go vet` (plain and `-tags integration`) and staticcheck v0.8.2 (both tags) print nothing. `go test -race -count=1 ./...` is all ok, and `-race -count=5` on `internal/mqtt` and `internal/service` is ok. `run-integration-tests.sh` against mosquitto passes every package, e2e included. Mutants killed: `SetWriteTimeout` removed (options and write-stall tests), `onResult` retrying `ErrNotConnected` (drop test), `Publish` calling paho directly (stall test, run by the dev agent). Every I/O matrix row has a passing test.

**State of the tree.** The implementation is uncommitted on `master` (baseline 52b91d690f8fa6d510fb812f19b15f9efac6b4d6). `stall_test.go` and `sender_test.go` are marked intent-to-add.

### Pass 2 (after Kevin's no-replay decision)

Status: blocked
Blocking condition: deferral contradicts AD-10, AD-17: needs a human decision

**Done in this pass.** Added `noReplayStore` (`code/internal/mqtt/store.go`), so paho no longer replays the publishes it stored, plus the two-phase test, which the `SetStore` mutant fails. Applied the 11 patches of pass 1: sender lifecycle against `Disconnect` during `Connect`, drain without a sender, deterministic stop test, docs sentence, two comments. Verification on `root@go`, all passing: `gofmt`/`go vet`/staticcheck, `go test -race ./...`, `-race -count=5` on `mqtt` and `service`, `run-integration-tests.sh` with e2e.

**Finding 1 (blind hunter, high).** A command decided before a connection loss can still be sent on the next connection. Two paths:
- paho's `c.obound` channel lives for the whole client (`client.go:131`, `172`). A command blocked in `pc.Publish`'s hand-off when the connection drops keeps waiting up to `WriteTimeout`. paho reconnects with no delay after a first loss (`client.go:316`, `skipFirst`), so the new connection's writer takes it.
- Commands still in the adapter's queue reach the sender after the reconnection. They pass `IsConnectionOpen` and are sent.

Probe (temporary, removed): 16 commands of 1 MiB, then the broker closes the first connection at 300 ms, and a second connection records PUBLISH packets. In 1 run out of 3, 12 earlier commands (`early/e` … `early/p`) arrived on the second connection. They go out ahead of the `Reconnect` republication, which is queued behind them, so the device ends right but receives stale commands first. Real commands are about 15 bytes, so the stall must fill the TCP buffers first. That makes this rarer than in the probe, but it is the case this story is about.

It contradicts AD-10 ("Publications are dropped, with no offline queue") and AD-17 ("a command whose connection is gone by send time is dropped, as during an outage", "paho's store keeps no outbound PUBLISH, so a command in flight at a connection loss is never replayed on the next connection").

**Finding 2 (edge-case hunter, medium).** On a reconnection, `subscribe` hands its SUBSCRIBE to paho under the same `WriteTimeout`. If the new connection's writer is busy for 2 s (formerly 10 s through `subscribeTimeout`), `subscribe` fails, then `OnFatal` stops the service with exit 1 instead of reconnecting. This was already true with 10 s; this story makes it likelier, for example when the writer first flushes a stale 1 MiB command. It contradicts CAP-12 for this trigger: "When the broker is restarted, the engine connects and subscribes again without operator action."

**Options:**
1. **Connection generation in the adapter** (smallest). `OnConnect` bumps a generation counter before `OnConnecting`. Each queued command carries the generation it was accepted in, and the sender drops a command from an older generation with `done(ErrNotConnected)`. This closes the queue path. It does not close the command already inside `pc.Publish` at the drop: at most one command per connection loss stays exposed. That residue would still need option 3 or an AD amendment. For finding 2, a Subscribe failure on a reconnection would close the connection so that paho retries, instead of calling `OnFatal` (`OnFatal` stays for the first connection).
2. **A fresh paho client per connection.** Disable paho's AutoReconnect and let the adapter reconnect itself, with the same backoff and the same `OnConnecting`/`OnConnected` path. Nothing then crosses from one connection to the next: queue, `obound` and store all belong to the dead client. This closes both paths of finding 1 completely, and frees the message IDs on every loss (the residual risk of pass 1). It changes AD-17 *Session* ("`AutoReconnect` and `ConnectRetry` set explicitly"). Larger effort: about half a day, with a reconnection loop to test.
3. **Amend AD-10 and AD-17.** Accept that a command decided before a connection loss may be sent once on the next connection, before the `Reconnect` republication corrects it, and document it. Finding 2 is handled separately (option 1's Subscribe part, or accepted).

Pending patches (low, not applied because of the halt) are listed in the Review Triage Log, pass 2.

**Residual risk recorded.** A command in flight at a connection loss keeps its paho message ID until `Disconnect`, because `messageIds.cleanUp` runs only when no reconnection follows (`client.go:574`). The pool has 65535 IDs. Option 2 removes this.

**State of the tree.** The implementation of both passes is uncommitted on `master`. The decision commits are `52b91d6` (WriteTimeout) and `1bc609a` (no replay).

### Final pass (after Kevin's option 2)

Status: done

**Summary.** `mqtt.Client.Publish` no longer calls paho on the caller's goroutine. It enqueues on a bounded queue of 64, and a single sender hands the commands to paho in order. The PUBACK is awaited off the sender. A full queue is a synchronous error that the service retries. `WriteTimeout` is `publishTimeout` (2 s), so a broker that stops reading while a command is being sent has its connection dropped. The adapter then reconnects itself with a fresh paho client (backoff 2 s doubling up to 10 min). Every command queued or in flight at a loss is dropped (`ErrNotConnected`), and none reaches the next connection. On a reconnection, a subscription with no answer reconnects; a SUBACK refusal, or any failure on the first connection, still ends the service. The service drops an `ErrNotConnected` reported through `done`, with no retry.

**Files changed:**
- `code/internal/mqtt/mqtt.go` -- queue, sender, waiters, `WriteTimeout`, adapter-owned reconnection with fresh clients and backoff, resubscription split (`refusedError`), lifecycle guards, comments.
- `code/internal/mqtt/sender_test.go` (new) -- order, missing PUBACK, drop at send time, queue full, Disconnect drain and bound, stop check, write stall, no command across a reconnection (20 runs, 1 MiB), resubscription timeout, refusal and first-subscribe fatal, failed reconnection attempt, Disconnect while the broker is down or a subscription is pending, Publish from OnConnected after a reconnection; shared `readPacket`.
- `code/internal/mqtt/stall_test.go` (new, from the change proposal) -- no Publish holds its caller more than 500 ms against a stalled broker; the queue-full error follows.
- `code/internal/mqtt/mqtt_test.go` -- options of both the first and later connections; `refusedError` check.
- `code/internal/service/service.go` -- `onResult` drops `ErrNotConnected` from `done`; `Client.Publish` comment.
- `code/internal/service/service_test.go` -- drop through `done`; queue-full retry at +2 s.
- `README.md`, `doc/known-behaviors.md` -- write-stall drop, no command across a reconnection, backoff, resubscription rules.

**Review findings breakdown.**
- Pass 1: 23 findings. 2 went to Kevin (paho replay), and he chose a fix in the story. 11 patched in pass 2, 7 rejected, 3 false.
- Pass 2: 27 findings. 2 went to Kevin (stale commands across the reconnection, resubscribe fatal), and he chose option 2. 8 patched in pass 3, or moot with the store's removal. 15 rejected, 2 false.
- Pass 3: 28 findings. 22 patched (9 medium, 13 low), 5 rejected (3 carried, plus the write-stall test bounds and the `conn` shadowing, with their reasons in the log), 1 false (scope from recorded decisions). None deferred. One more defect was found and fixed by the orchestrator before pass 3: the Reconnect publications could meet a client not yet installed.
- Every rejected finding and its reason is in the Review Triage Log.

**Follow-up review recommendation: true.** Pass 3 patched 9 medium entries and no high. The named unverified risk: the concurrency of the hand-written reconnection was patched after pass 3 and no review layer has seen it. That covers OnConnect tracking in the WaitGroup, the `lose`/drain ordering, the failed-attempt path and the backoff. Tests and mutants cover it, but no reviewer has read it.

**Verification performed (orchestrator, on `root@go`, final code):**
- `gofmt -l .`, `go vet ./...` and `go vet -tags integration ./...`: no output.
- staticcheck v0.8.2, plain and with `-tags integration`: no findings.
- `go test -race -count=1 ./...`: all ok.
- `go test -race -count=5 ./internal/mqtt/ ./internal/service/`: ok.
- `EVENTS2MQTT_MQTT_HOST=mosquitto sh test/run-integration-tests.sh`: every package ok, e2e included (A4 reconnection test unchanged).
- Mutants, each reverted after the run:
  - `SetWriteTimeout` removed: fails the options and write-stall tests.
  - `AutoReconnect` back on: fails the no-replay and options tests.
  - Resubscribe timeout made fatal: fails the resubscribe test.
  - Refusal retried: fails the refusal test.
  - Failed attempt gives up: fails the failed-attempt test.
  - `onResult` retrying `ErrNotConnected`: fails the drop test.
  - Old reconnection order: fails the OnConnected test.
  - `Publish` calling paho directly: fails the stall test (pass 1, dev agent).
- Every I/O matrix row has a passing test.

**Residual risks:**
- After a long outage the service may wait up to 10 min before its next attempt. That is the same cap as paho's default.
- A command handed to paho and unacknowledged at a loss is dropped, although it may have reached the broker. The `Reconnect` republication corrects the device.
- The no-replay test is probabilistic: 20 runs in one `go test`. The race it targets showed up in 1 run out of 3 before the fix.
- `sprint-status.yaml` and A9 are not touched. Closing A9 and running A5 stay with Kevin, as the change proposal says.

### Follow-up pass

Status: done

**Summary.** A follow-up review of the whole story diff, with all four layers, then patches. Reconnection now backs off across connections. The first attempt after a loss is immediate, then 2 s doubling up to 10 min, and the wait resets only after a connection that reached `OnConnected`. A `Disconnect` during a connection attempt returns within quiesce + `publishTimeout`, and attempts use the configured connect timeout. A loss reports every pending command as `ErrNotConnected`, so they are dropped, not retried. Also fixed: a late SUBACK on a lost connection no longer calls `OnConnected`, and `Connect` no longer calls paho under `mu`. Test-only wrappers removed; docs updated.

**Files changed in this pass:**
- `code/internal/mqtt/mqtt.go` -- backoff across connections, `nextWait`, attempt wait on `stop`, `lostGrace`, handler and lock fixes, comments.
- `code/internal/mqtt/sender_test.go`, `mqtt_test.go` -- `ErrNotConnected` asserted on real losses; backoff growth, cap, immediate first reconnection, and Disconnect during a pending attempt; wrappers replaced.
- `README.md`, `doc/known-behaviors.md` -- backoff as implemented, hand-off limit, resubscription rules.

**Review findings breakdown.** 34 findings:
- 15 patched: 10 medium and 5 low entries, grouped by root cause into the backoff, the Disconnect bound and the loss error kind.
- 15 rejected, with reasons in the Review Triage Log. One of them goes to Kevin: the wording of acceptance 4 in `stories.yaml` ("AutoReconnect … follow") predates option 2.
- 4 false. None deferred, none routed to Kevin.

**Follow-up review recommendation: false.** This follow-up pass patched no high entry.

**Verification performed (orchestrator, on `root@go`, final code):**
- `gofmt -l .`, `go vet` (plain and `-tags integration`) and staticcheck v0.8.2 (both): no output.
- `go test -race -count=1 ./...`: all ok.
- `-race -count=5` on `internal/mqtt` and `internal/service`: ok.
- `run-integration-tests.sh` against mosquitto: every package ok, e2e included.
- Mutants, each reverted after the run:
  - doubling removed: fails `TestNextWaitDoublesUpToTheCap` and `TestBackoffGrows…`.
  - backoff always reset: fails `TestBackoffGrows…`.
  - first reconnection not immediate: fails `TestFirstReconnectionAfterAHealthy…`.
  - attempt wait ignoring `stop`: fails `TestDisconnectDuringAPendingConnectionAttempt`.
  - `AutoReconnect` back on: fails the no-replay and options tests.
  - `SetWriteTimeout` removed: fails the options and write-stall tests.

**Residual risks:**
- On a `Disconnect` during a connection attempt, paho's `Disconnect(0)` returns at once. Its internal goroutine waits for the attempt to finish (up to the connect timeout) and then closes the connection (`status.go:205-208`). The adapter's OnConnect handler sees `stopped` and calls nothing. So no adapter goroutine or handler outlives `Disconnect`, but one paho goroutine may.
- A missing PUBACK on a live connection is reported 250 ms after `publishTimeout`.
- The backoff test depends on timing (1.4 times growth margin); it passed in every run under `-race`.
