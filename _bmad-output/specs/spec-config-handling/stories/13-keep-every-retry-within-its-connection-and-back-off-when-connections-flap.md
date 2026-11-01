---
title: 'Keep every retry within its connection and back off when connections flap'
type: 'bugfix'
created: '2026-11-01'
status: 'in-progress'
route: 'dispatch'
review_loop_iteration: 0
baseline_revision: '658dd0d7a2879d0264323fbf6239360bac9aaf8e'
followup_review_recommended: false
story_key: '1-13-keep-every-retry-within-its-connection-and-back-off-when-connections-flap'
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/planning-artifacts/sprint-change-proposal-2026-11-01-story-1-13.md'
  - '{project-root}/_bmad-output/implementation-artifacts/epic-1-retro-2026-11-01.md'
warnings: [oversized]
deferred: []
---

<intent-contract>

## Intent

**Problem:** At the seam between the service's delivery state (story 1.10) and the adapter's per-connection paho clients (story 1.12), a delivery left waiting by a PUBACK timeout survives a connection loss. paho reports the fresh connection open from CONNACK, and `Publish` checks only `IsConnectionOpen()`, so a retry can go out on the next connection before its subscription and its `Reconnect` Step (F-R2). An old connection's `OnConnected` or `OnMessage` can run after the next connection's `OnConnecting` (F-R3). The reconnection backoff resets after any connection that subscribed, so connections dropped right after SUBACK flap with no delay (F-R1). Two story-1.12 guards have no test (F-R9), and the service's `Client.Publish` comment is too narrow (F-R8).

**Approach:** Kevin's decisions (2026-11-01, sprint change proposal for story 1.13): every connection gets a generation that the `Handler` callbacks receive, and the service ignores what a superseded generation reports. `Publish` refuses commands until the current connection has reached `OnConnected`. Each delivery records the generation it was last transmitted on, and `resendDue` drops (does not resend) a delivery from an older generation. The backoff resets only after a connection that reached `OnConnected` and stayed up at least `minUptime = 3 s`.

## Boundaries & Constraints

**Always:**
- The ten `acceptance` lines of story 13 in `_bmad-output/specs/spec-config-handling/stories.yaml` hold verbatim. They are restated as the Acceptance Criteria below.
- The generation is a `uint64`: 1 for the first connection, and one more for each fresh paho client built by the adapter (failed reconnection attempts included).
- The service reads and writes its latest generation under the handler `mu`, and keeps a copy in an atomic value for the loop. `OnConnecting` writes that copy inside the paho callback, never through the event channel.
- Adapter timings stay on the real clock (AD-11). `minUptime` is a `Client` field that defaults to a `minUptime` constant of 3 s and can be overridden in tests, like `retryInterval`.
- Uptime is measured from the moment the connection reached `OnConnected` to the moment it was marked lost.
- The drop in `resendDue` reuses the existing warning `command dropped while disconnected`, with `output` and `topic`.
- `README.md` and `doc/known-behaviors.md` change in the same commit as the code (AD-16).
- Tests run only in the `go` dev container (`ssh root@go`, with `EVENTS2MQTT_MQTT_HOST=mosquitto` for the integration script), never on the host.
- Commit on master.

**Never:**
- Do not split `mqtt.go` or redesign the adapter. If the fix needs more than the generation, the gate, the epoch and the reset rule, HALT and ask Kevin. The split is deferred work, after v0.9.0.
- No change to dry-run, the A10 retry policy (5 attempts, 2 s doubling), the Disconnect bound, or the rule that no adapter goroutine outlives Disconnect.
- No new dependency, no new setting, no state file change.
- Do not edit `ARCHITECTURE-SPINE.md`: AD-9, AD-10 and AD-17 already read as amended for story 1.13 (checked at baseline). Only verify that they match the as-built.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Interleaved callbacks | Handler called in the order OnConnecting(1), OnConnecting(2), OnConnected(1), OnMessage(1), OnConnected(2) | Exactly one Reconnect event, after OnConnected(2); the generation-1 message never reaches the loop | Stale callbacks are ignored silently |
| Publish before SUBACK | CONNACK received, SUBACK held, `IsConnectionOpen()` true | `Publish` returns `ErrNotConnected` synchronously; after OnConnected, a Publish is accepted and delivered | Service drops the command with the existing warning |
| Retry across a reconnection | Command times out on generation 1; loss; OnConnecting(2), OnConnected(2); retry falls due before the Reconnect event is processed | No resend reaches the client; the drop warning is logged; the Reconnect publication follows | Delivery deleted, no retry armed |
| Flapping | Broker drops every connection right after SUBACK | Gaps between attempts grow: retryInterval, doubling up to 10 min | none |
| Healthy connection lost | Connection stayed up longer than minUptime | Next attempt is immediate | none |
| Held message across connections | OnConnecting(1), held message, OnConnecting(2), OnConnected(2) | The first connection's held message is not replayed | none |
| Late SUBACK | SUBACK completes after the connection was marked lost | No OnConnected; the connection does not count as reached, so the backoff keeps growing | none |

</intent-contract>

## Code Map

- `code/internal/mqtt/mqtt.go` -- the paho adapter. Change:
  - `Handler` (lines 63-77): `OnConnecting func(gen uint64)`, `OnMessage func(gen uint64, topic string, payload []byte, retained bool)`, `OnConnected func(gen uint64)`. Update the doc comments: the generation, and that a newer generation supersedes older ones.
  - `Client` (80-95): add the generation counter (guarded by `mu`), the current `*conn` next to `c.paho` (installed and cleared at the same places: `Connect` 314, `reconnect` 615, `lose` 524-526), and `minUptime` (set in `New`, 139).
  - `conn` (101-110): add `gen uint64`, the instant it reached OnConnected and the instant it was marked lost. Write the OnConnected instant before `connected.Store(true)` (216) so a reader that saw `connected` sees it. Record the lost instant inside `cn.once.Do` in `lose` (527).
  - `connOptions` (145-222): the three closures pass `cn.gen`. The `case <-cn.lost` check at 209-215 stays (it is what the F-R9 adapter test pins).
  - `Publish` (339-375): under `mu`, refuse with `ErrNotConnected` unless the current conn has reached OnConnected, in addition to the existing checks. Update the doc comment (gate).
  - `run` (535-566): replace the reset at 557-561 with the uptime rule. Extracting it into a small pure helper (for example `waitAfter(cn, wait, base, minUptime)`) is allowed, so that it can be unit-tested; it is not a redesign.
  - `reconnect` (592-642): each `newConn` takes the next generation.
- `code/internal/service/service.go` -- the loop. Change:
  - `Client` interface comment (22-38), for F-R8: `Publish` returns `mqtt.ErrNotConnected` at once while the connection is down or not yet subscribed (before OnConnected). `done` gets `mqtt.ErrNotConnected` for a command queued, or handed over but not acknowledged, at a connection loss or at Disconnect.
  - `Service` (59-70): an atomic current generation (`sync/atomic`).
  - The handler in `Run` (121-170): track `latest` under `mu`. `OnConnecting(g)` ignores `g < latest`, else sets `latest`, the atomic copy, `connecting = true` and `held = nil`. `OnMessage(g)` and `OnConnected(g)` ignore `g != latest`. Keep sending under `mu` (the order guarantee).
  - `delivery` (227-238): add `gen uint64`; `transmit` (307-325) sets it from the atomic before calling `Publish`.
  - `resendDue` (364-376): a due delivery whose `gen` is older than the current generation is deleted with the drop warning instead of being transmitted.
- `code/internal/service/service_test.go` -- `fakeClient` (69-134) calls `h.OnConnecting(1)`/`h.OnConnected(1)` in `Connect`; `deliver` passes the current generation (add a settable generation field to the fake). Every direct `OnConnecting()`/`OnConnected()` call (lines 346, 360, 547-560, 671) gets a generation. `run(t, options{manual: true})` and the `waitDeadline`, `nextDone`, `expect` helpers are the patterns to reuse for the new tests.
- `code/internal/mqtt/sender_test.go` -- `startedClient` (83-88) must install a current conn that reached OnConnected, or the gate refuses everything. The tests that call `Publish` right after `Connect` must wait for OnConnected first: paho starts `OnConnect` in its own goroutine, so it may still be running when `Connect` returns (`TestCommandsReachTheBrokerInPublishOrder` 402, `TestWriteStallLosesTheConnection` 255, `TestDisconnectReturnsOnAStalledBroker` 288, `TestCommandsQueuedBeforeAConnectionLossNeverReachTheNextConnection` 494, and any others found). `TestFirstReconnectionAfterAHealthyConnectionIsImmediate` (951) drops right after the first SUBACK: set a small `c.minUptime` and wait past it. `recordingBroker`, `serve`/`serveCode`, `subBroker` and `TestBackoffGrowsWhileConnectionsNeverReachOnConnected` (908) are the templates for the gate and flapping tests.
- `code/internal/mqtt/stall_test.go` -- `TestPublishNeverBlocksOnAStalledBroker` (46): wait for OnConnected before publishing; its assertion is unchanged.
- `code/internal/mqtt/mqtt_test.go` -- `orderClient` (118) and `TestOnConnectCallsOnConnectingBeforeSubscribing` (128) show how to drive `connOptions(...).OnConnect` with a fake subscriber: the template for the late-SUBACK unit test (a `SubscribeMultiple` that calls `c.lose(cn)` before returning a completed token).
- `code/test/e2e/e2e_test.go` -- `TestReconnectionResubscribesAndRepublishes` (419): the takeover follows startup by about 1 s, under `minUptime`, so the reconnection now waits `retryInterval` (2 s). Its 15 s limits should still hold; adjust only if the integration run shows otherwise.
- `README.md` (63) and `doc/known-behaviors.md` (35) -- "and the delay resets after a successful connection" becomes "and the delay resets after a connection that stayed up for 3 seconds".
- `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` -- read-only. AD-9 (183), AD-10 (198) and AD-17 Session/Publishing (281-282) already carry the 1.13 wording.
- `code/test/run-integration-tests.sh` -- the integration script, run in the `go` container.

## Tasks & Acceptance

**Execution:**
- [ ] `code/internal/mqtt/mqtt.go` -- add the generation, the Publish gate and the uptime reset rule, as in the Code Map -- F-R1, F-R2, F-R3 at the adapter.
- [ ] `code/internal/service/service.go` -- ignore superseded generations in the handler, record the generation on each delivery, drop older ones in `resendDue`, fix the `Client` comment -- F-R2, F-R3, F-R8 at the service.
- [ ] `code/internal/mqtt/*_test.go` -- adapt the fakes and the publish-after-connect tests to the gate. Add: generations 1 then 2 reach the three callbacks across a reconnection; the gate test (fake broker that holds the SUBACK, `IsConnectionOpen()` true while `Publish` is refused); the flapping test (gaps grow; test values for `retryInterval` and `minUptime`); the healthy-connection immediate attempt; the late-SUBACK unit test (no OnConnected, `connected` stays false, the reset helper keeps the backoff growing) -- AC 1, 2, 4, 5, 7.
- [ ] `code/internal/service/service_test.go` -- adapt the fake. Add: the interleaving test of AC 1; the retry-across-reconnection test of AC 3 (forged clock, deterministic: fail generation 1's command with a timeout, report the loss by setting the fake's publish error to `ErrNotConnected` and back, call OnConnecting(2), advance the clock past the retry, wait for the drop warning, assert no resend was recorded, then call OnConnected(2) and expect the Reconnect publications. From the loop's side, "OnConnected(2) called but its event not yet read" and "not yet called" are the same state, because the loop only sees the atomic generation, which OnConnecting(2) already wrote. A `select` with both channels ready picks one at random, so do not rely on it); the held-message test of AC 5 -- AC 1, 3, 5.
- [ ] Mutation check -- apply each mutant by hand, run the targeted test in the container, confirm it fails, revert. Record each mutant and the test that kills it under `## Auto Run Result`: (a) `resendDue` skips the generation check; (b) `Publish` loses the OnConnected gate; (c) `OnConnecting` no longer sets `held = nil`; (d) `case <-cn.lost` at the late-SUBACK check is never ready; (e) the service handler accepts a stale `OnConnected`/`OnMessage`; (f) `run` resets the backoff without the uptime condition -- AC 3, 5.
- [ ] `README.md`, `doc/known-behaviors.md` -- the reset sentence -- AC 8.
- [ ] `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` -- check AD-9, AD-10, AD-17 against the as-built; no edit unless they disagree -- AC 9.

**Acceptance Criteria:**
- Given the service's handler, when it is called OnConnecting(1), OnConnecting(2), OnConnected(1), OnMessage(1), then OnConnected(2), then exactly one Reconnect event follows, after OnConnected(2), and the generation-1 message never reaches the loop. Every connection has a generation, the first one 1 and each fresh client one more, and OnConnecting, OnMessage and OnConnected receive it.
- Given a fake broker that holds the SUBACK while paho reports the connection open, when `Publish` is called between CONNACK and SUBACK, then it returns `ErrNotConnected` synchronously; and when it is called after OnConnected, then it is accepted and the command is delivered.
- Given a command that timed out on generation 1, a connection loss, and generation 2 reaching OnConnecting then OnConnected, when its retry falls due before the Reconnect event is processed, then the fake client records no resend, the delivery is dropped with the "command dropped while disconnected" warning, and the Reconnect publication follows. A mutant that skips the generation check, and one that removes the Publish gate, each fail a test.
- Given a broker that drops every connection right after SUBACK, when the adapter reconnects, then the gaps between attempts grow (retryInterval, doubling up to 10 min); and given a connection that stayed up longer than minUptime (3 s by default), when it is lost, then the next attempt is immediate.
- Given OnConnecting, a held message, OnConnecting, OnConnected at the service, when the second connection is announced, then the first connection's held message is not replayed (kills the mutant without `held = nil`). Given a SUBACK that completes after the adapter marked the connection lost, when OnConnect finishes, then OnConnected is not called and the backoff keeps growing (kills the mutant whose `case <-cn.lost` is never ready). The story records each mutant and the test that kills it.
- Given `internal/service`, when a reader opens the `Client.Publish` comment, then it states that `ErrNotConnected` is returned at once while the connection is down or not yet subscribed, and reported through `done` for a command queued, or handed over but not acknowledged, at a loss or at Disconnect.
- Given dry-run, the A10 retry policy (5 attempts, 2 s doubling), the Disconnect bound and "no adapter goroutine after Disconnect", when the suite runs, then they are unchanged and their existing tests pass.
- Given `README.md` and `doc/known-behaviors.md`, when they describe the reconnection, then they say that the delay resets after a connection that stayed up for 3 seconds, in the same commit as the code.
- Given `ARCHITECTURE-SPINE.md`, when AD-9, AD-10 and AD-17 are read, then they read as amended on 2026-11-01 for story 1.13 and match the as-built.
- Given the `go` dev container, when `go test -race ./...`, the integration script, and `go test -race -count=10` on `./internal/mqtt/ ./internal/service/` run, then all of them pass.

## Spec Change Log

## Review Triage Log

## Design Notes

Why the gate and the epoch are both needed (Kevin's decision): the gate alone leaves the window after OnConnected(2) in which a generation-1 delivery could still be resent, and the purge on OnConnecting alone leaves the window in which the loop's `select` runs `resendDue` before it reads the event. Together they close it with no timing assumption. Before OnConnected(2) the gate refuses the resend. After OnConnected(2), the atomic generation has already moved to 2, because OnConnecting(2) wrote it synchronously inside the paho callback, and `resendDue` drops the delivery.

A `Reconnect` Step of generation 2 still publishes: the adapter marks the connection as reached (`connected.Store(true)`) before it calls `OnConnected`, which sends the Reconnect event.

The generation-1 message ignored after OnConnecting(2) is like one sent during an outage: the next connection's retained messages restore the inputs.

## Verification

**Commands (in the `go` container, from `/workspace/code`):**
- `ssh root@go 'cd /workspace/code && go vet ./... && go test -race ./...'` -- expected: all packages ok.
- `ssh root@go 'cd /workspace/code && go test -race -count=10 ./internal/mqtt/ ./internal/service/'` -- expected: ok.
- `ssh root@go 'cd /workspace/code && EVENTS2MQTT_MQTT_HOST=mosquitto ./test/run-integration-tests.sh'` -- expected: pass.

## Auto Run Result

Implemented as specified. AD-9, AD-10 and AD-17 were checked against the as-built and match; ARCHITECTURE-SPINE.md is unchanged.

Mutation check (each mutant applied by hand in the `go` container, targeted test run, reverted):

| Mutant | Killed by |
| --- | --- |
| (a) `resendDue` skips the generation check | `TestRetryNeverCrossesAReconnection` (service) |
| (b) `Publish` loses the OnConnected gate | `TestPublishIsRefusedUntilOnConnected` (mqtt) |
| (c) `OnConnecting` no longer sets `held = nil` | `TestHeldMessageOfASupersededConnectionIsNotReplayed` (service) |
| (d) `case <-cn.lost` at the late-SUBACK check never ready | `TestLateSubackOnALostConnectionIsNotConnected` (mqtt) |
| (e) the handler accepts a stale `OnConnected` / stale `OnMessage` | `TestSupersededGenerationIsIgnored` (service), each variant |
| (f) `run` resets the backoff without the uptime condition | `TestWaitAfterResetsOnlyAfterTheMinimumUptime` and `TestBackoffGrowsWhileConnectionsDropRightAfterSuback` (mqtt) |

Deviation: `TestCommandsQueuedBeforeAConnectionLossNeverReachTheNextConnection` already failed intermittently at baseline under `-count=10` (paho can take longer than the 250 ms `lostGrace` to report a loss, so `done` got the write error instead of `ErrNotConnected`). `lostGrace` became a `Client` field, same default, and that test sets 2 s. Production behavior is unchanged.
