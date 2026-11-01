---
title: 'Keep every retry within its connection and back off when connections flap'
type: 'bugfix'
created: '2026-11-01'
status: 'done'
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
deferred:
  - summary: >-
      TestBackoffGrowsWhileConnectionsDropRightAfterSuback relies on a 100 ms sleep at the fake broker after the SUBACK for OnConnected to run before the drop, so it could fail intermittently under heavy load.
    evidence: |-
      Unverified (maybe-false). The test passed 40 runs under -race in the go container on 2026-11-01 (-count=10 of the package, then -count=30 of the test alone). What would settle it: a failure of the "generations 1 to 3 to reach OnConnected" guard in CI, or replacing the sleep with a channel that OnConnected(g) signals before the broker closes the connection.
    location: >-
      code/internal/mqtt/sender_test.go:1220
    severity: medium (unverified)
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
- [x] `code/internal/mqtt/mqtt.go` -- add the generation, the Publish gate and the uptime reset rule, as in the Code Map -- F-R1, F-R2, F-R3 at the adapter.
- [x] `code/internal/service/service.go` -- ignore superseded generations in the handler, record the generation on each delivery, drop older ones in `resendDue`, fix the `Client` comment -- F-R2, F-R3, F-R8 at the service.
- [x] `code/internal/mqtt/*_test.go` -- adapt the fakes and the publish-after-connect tests to the gate. Add: generations 1 then 2 reach the three callbacks across a reconnection; the gate test (fake broker that holds the SUBACK, `IsConnectionOpen()` true while `Publish` is refused); the flapping test (gaps grow; test values for `retryInterval` and `minUptime`); the healthy-connection immediate attempt; the late-SUBACK unit test (no OnConnected, `connected` stays false, the reset helper keeps the backoff growing) -- AC 1, 2, 4, 5, 7.
- [x] `code/internal/service/service_test.go` -- adapt the fake. Add: the interleaving test of AC 1; the retry-across-reconnection test of AC 3 (forged clock, deterministic: fail generation 1's command with a timeout, report the loss by setting the fake's publish error to `ErrNotConnected` and back, call OnConnecting(2), advance the clock past the retry, wait for the drop warning, assert no resend was recorded, then call OnConnected(2) and expect the Reconnect publications. From the loop's side, "OnConnected(2) called but its event not yet read" and "not yet called" are the same state, because the loop only sees the atomic generation, which OnConnecting(2) already wrote. A `select` with both channels ready picks one at random, so do not rely on it); the held-message test of AC 5 -- AC 1, 3, 5.
- [x] Mutation check -- apply each mutant by hand, run the targeted test in the container, confirm it fails, revert. Record each mutant and the test that kills it under `## Auto Run Result`: (a) `resendDue` skips the generation check; (b) `Publish` loses the OnConnected gate; (c) `OnConnecting` no longer sets `held = nil`; (d) `case <-cn.lost` at the late-SUBACK check is never ready; (e) the service handler accepts a stale `OnConnected`/`OnMessage`; (f) `run` resets the backoff without the uptime condition -- AC 3, 5.
- [x] `README.md`, `doc/known-behaviors.md` -- the reset sentence -- AC 8.
- [x] `_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md` -- check AD-9, AD-10, AD-17 against the as-built; no edit unless they disagree -- AC 9.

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

### 2026-11-01 — Review pass
- verdicts: 28 findings — high 0, medium 6, low 15, false 7, maybe-false 0
- findings:
  - `[low]` `[patch]` (intent-alignment) AC3's service test skips the loss step and runs OnConnecting(2) only before the retry — grouped with the in-flight finding below; the test now reports the loss with `setPublishErr` and gains a variant whose generation-1 timeout arrives after OnConnecting(2).
  - `[low]` `[reject]` (intent-alignment) the gate and the epoch are never combined in one test — the spec places the gate at the adapter and the epoch at the service; each kills its own mutant ((a), (b)), and a combined fake would duplicate the adapter.
  - `[medium]` `[patch]` (intent-alignment) the 3 s default of minUptime is never exercised — grouped with the verification-gap finding on the default; `TestOptionsFollowTheAdapterContract` now asserts it. The 10 min cap is covered by `TestNextWaitDoublesUpToTheCap`.
  - `[low]` `[reject]` (intent-alignment) the late-SUBACK "backoff keeps growing" is checked through `waitAfter`, not `run` — `run` calls `waitAfter` with the same connection; the run-level check would need a racy broker, which the deterministic unit test avoids on purpose.
  - `[false]` `[reject]` (intent-alignment) the doc rewording goes beyond the one-sentence change — the old "first reconnection attempt is made at once" became false under the new rule, so AD-16 required it.
  - `[low]` `[patch]` (intent-alignment) `lostGrace`, the `after` log attribute and the new backoff oracle are changes beyond the spec — grouped with the blind-hunter finding; they are test-reliability changes made during verification, now recorded under Auto Run Result.
  - `[false]` `[reject]` (intent-alignment) the Tasks checkboxes are unchecked and the status is in-review — finalization of step 04 sets them; this is the review pass.
  - `[medium]` `[patch]` (verification-gap) no test covers the `gen < latest` guard of a stale OnConnecting — pre-verified; test added (stale OnConnecting(1) after OnConnecting(2)), mutant (g) recorded.
  - `[medium]` `[patch]` (verification-gap) the production default minUptime = 3 s is never asserted — pre-verified; defaults of `minUptime` and `lostGrace` asserted in `TestOptionsFollowTheAdapterContract`.
  - `[medium]` `[patch]` (verification-gap) the flapping test's guard does not require the measured connections to reach OnConnected, so mutant (f) can pass — pre-verified; the fake broker waits after SUBACK before closing, and the test requires generations 1-3 to reach OnConnected.
  - `[false]` `[reject]` (blind) docs miss the gate and the no-cross-reconnection rule — `README.md` and `doc/known-behaviors.md` already say commands "queued or sent but not yet acknowledged when the connection drops are dropped and never sent on the next connection", which covers a waiting retry; the gate only refuses commands the service never sends before its Reconnect Step except deadline Steps, which the Reconnect republication supersedes.
  - `[low]` `[reject]` (blind) the "command dropped while disconnected" warning is misleading for a superseded generation — the spec and AC3 mandate that exact warning; changing it edits this build's spec.
  - `[low]` `[patch]` (blind) the new reconnection sentence is awkward and repeats its condition — rewritten in both files, keeping the AC8 phrase "the delay resets after a connection that stayed up for 3 seconds".
  - `[false]` `[reject]` (blind) the story's tasks are unchecked and verification is unrecorded — written at finalization of this step.
  - `[low]` `[patch]` (blind) the `TestWriteStallLosesTheConnection` lostGrace change and the `after` log attribute are not recorded — recorded under Auto Run Result.
  - `[low]` `[reject]` (blind) `Client.paho` and `Client.cur.pc` duplicate one fact — the spec installs `cur` next to `paho` at the same three sites; folding them is the adapter refactor the story fences out (split deferred after v0.9.0).
  - `[medium]` `[patch]` (blind) no test covers a stale OnConnecting — same defect as the verification-gap finding; same patch.
  - `[low]` `[reject]` (blind) no test proves failed attempts consume a generation — any strictly increasing numbering satisfies every consumer; moving `c.gen++` after CONNACK breaks no behavior, so the test would pin a detail with no named harm.
  - `[medium]` `[patch]` (blind) the default minUptime is never asserted — same defect as the verification-gap finding; same patch.
  - `[low]` `[reject]` (blind) `fakeClient.gen` is fixed at 1 — a future test delivering on generation 2 through it would fail loudly ("no publication"), not pass silently; current generation-2 tests call the handler directly.
  - `[low]` `[patch]` (blind) `TestRetryNeverCrossesAReconnection` skips the loss and the in-flight timeout after OnConnecting(2) — same root as the intent-alignment AC3 finding; same patch.
  - `[false]` `[reject]` (blind) "(paho's rule)" cites an unexplained source — the sprint change proposal (F-R1) and the AC text itself ground it: paho's AutoReconnect resets its backoff only after 3 s of uptime.
  - `[low]` `[patch]` (blind) the Publish doc comment is badly wrapped — rewrapped, no wording change.
  - `[low]` `[reject]` (blind) the healthy-connection test sleeps without asserting the recorded uptime — the test fails if the rule breaks (slow reconnection); a better diagnostic adds assertions with no behavioral gain.
  - `[low]` `[reject]` (edge) `lose` can run between the `cn.lost` check and `connected.Store(true)`, so OnConnected fires for a dead connection — verified: the Publish gate then refuses (cur cleared by `lose`), every Reconnect command is dropped with the warning, the backoff grows (lostAt before connectedAt), and the next generation republishes; no wrong command, no crossing. Closing it needs a new lock section in OnConnect, beyond the fenced change.
  - `[low]` `[reject]` (edge) a silent socket death seen only at keepalive counts as uptime — the spec measures uptime to the moment the connection is marked lost; flapping from a broker closing connections is detected at once; damping keepalive deaths would change the rule Kevin set.
  - `[false]` `[reject]` (edge) transmit loads generation N, then N+1 reaches OnConnected before Publish locks, so a later retry is wrongly dropped — the OnConnected(N+1) event is already queued and its Reconnect Step replaces the delivery, so the dropped retry republishes anyway.
  - `[false]` `[reject]` (edge) the prescribed loss step is not exercised in AC3's test — duplicate claim of the intent-alignment and blind AC3 findings, patched there; as a separate claim it adds nothing (the loss step only changes what a Step published meanwhile, and none runs).

### 2026-11-01 — Review pass
Follow-up pass on the done story (diff from `658dd0d` to the working tree).
- verdicts: 38 findings — high 0, medium 1, low 23, false 13, maybe-false 1
- findings:
  - `[low]` `[patch]` (verification-gap) the loss step of `TestRetryNeverCrossesAReconnection` sets the publish error and resets it with no Publish in between, so the earlier "reports the loss" patch had no effect. The code no longer matches the logged row, so this was verified again. It is grouped with IA5, B1 and E5. Mutant (a) is still killed by `attempts() == 2`, so this is a misleading test, not a missing check. Patch: the comment now says that nothing is published during the loss and that the loop sees the reconnection only through the generation OnConnecting(2) announces. The two calls stay, as the Tasks prescribe.
  - `[false]` `[reject]` (intent-alignment) "never reaches the loop" is inferred from a downstream effect. Refuted: a generation-1 valve message reaching the loop publishes `boilerOn` before `lightOn`, and `expect` checks the exact sequence. The publication order is the outer surface the AC observes.
  - `[false]` `[reject]` (intent-alignment) the "exactly one Reconnect" check is a snapshot taken right after `expect`. Refuted: the handler sends events under `mu` in call order, and `lightOn` comes from the last event sent, so a Reconnect caused by an earlier stale callback is published before it and breaks `expect`.
  - `[low]` `[reject]` (intent-alignment) failed reconnection attempts consuming a generation has no test — carried: any strictly increasing numbering satisfies every consumer, so there is no named harm.
  - `[low]` `[reject]` (intent-alignment) the gate mutant is killed by an adapter test rather than an AC3 seam test — carried: the gate lives in the adapter and the epoch in the service; each kills its own mutant.
  - `[low]` `[patch]` (intent-alignment) the AC3 loss step is only nominal — grouped with the verification-gap row; same patch.
  - `[false]` `[reject]` (intent-alignment) the state "OnConnected(2) called but its event not processed" is never tested directly. Refuted: the loop reads only the atomic generation, which OnConnecting(2) already wrote, so the two states are the same from the loop's side (Tasks, AC3 note).
  - `[false]` `[reject]` (intent-alignment) `TestLateTimeoutOfASupersededConnectionIsNotRetried` goes beyond the intent. Refuted: it is an extra test of the same rule and changes no behavior.
  - `[low]` `[reject]` (intent-alignment) the flapping broker drops 100 ms after SUBACK, not "right after". Without the delay, OnConnected might not run before the drop. 100 ms stays far under any minUptime, so the scenario the AC names is unchanged.
  - `[low]` `[reject]` (intent-alignment) backoff growth is read from the log rather than measured. Grouped with B10: `reconnect` logs and arms its timer from the same `wait` variable on adjacent lines. Upper bounds on measured gaps were removed because they failed under `-race`.
  - `[false]` `[reject]` (intent-alignment) the 10 min cap is not exercised at the `run` level. Refuted: `run` and `reconnect` take every growing delay from `nextWait`, and `TestNextWaitDoublesUpToTheCap` covers that function.
  - `[medium]` `[patch]` (intent-alignment) the 3 s default is not exercised behaviorally — carried: the default was asserted in `TestOptionsFollowTheAdapterContract` in the earlier pass. No new action.
  - `[low]` `[reject]` (intent-alignment) the late SUBACK is checked through `waitAfter`, not `run` — carried: `run` calls `waitAfter` with the same connection.
  - `[false]` `[reject]` (intent-alignment) the `waitAfter` clause of the late-SUBACK test does not kill mutant (d). Refuted as a gap: mutant (d) is killed by the `called` and `connected` assertions of the same test, as recorded. The clause pins the AC's "backoff keeps growing" outcome, not the mutant.
  - `[low]` `[reject]` (intent-alignment) OnConnected can still fire when `lose` runs between the `cn.lost` check and `connected.Store(true)` — carried: the gate then refuses, the backoff grows and the next generation republishes.
  - `[false]` `[reject]` (intent-alignment) the doc rewording goes beyond one sentence — carried: AD-16 required it.
  - `[false]` `[reject]` (intent-alignment) AC9 and AC10 appear only as claims. Refuted: this pass ran them again in the `go` container (see Auto Run Result), and the spine check is unchanged.
  - `[low]` `[patch]` (intent-alignment) `lostGrace` as a field, the `after` attribute and `newConn` under `mu` go beyond the four pieces — carried: recorded as test-reliability deviations in the earlier pass. No new action.
  - `[false]` `[reject]` (intent-alignment) the front-matter status reads `in-review` while sprint-status says done. Refuted: step 04 sets `in-review` for this follow-up pass and finalization restores `done`.
  - `[low]` `[patch]` (blind) the loss step does nothing — grouped with the verification-gap row; same patch.
  - `[false]` `[reject]` (blind) the front matter contradicts the done status, and done skips the recommended follow-up. Refuted: this is that follow-up review; the workflow allows done with a recommendation.
  - `[low]` `[reject]` (blind) no test pins that uptime starts at OnConnected. The mutant that drops the `connectedAt` write is killed by the flapping test: the zero start gives a huge uptime, then `after=0s`. A mutant that moves the write to CONNACK differs only when the SUBACK takes longer than minUptime. That is rare, and the write sits next to `connected.Store(true)`, which the spec pins. A dedicated test would add a timing-heavy broker for no current defect.
  - `[false]` `[reject]` (blind) the docs omit the retry drop at reconnection and the gate — carried: "sent but not yet acknowledged … never sent on the next connection" covers a waiting retry.
  - `[low]` `[patch]` (blind) "dropped within 3 seconds" does not say from when. Patch: it now reads "within 3 seconds of completing its subscription" in `README.md` and `doc/known-behaviors.md`, and the AC8 phrase is kept.
  - `[low]` `[reject]` (blind) a late timeout arms a retry and drops it 2 s later with the disconnect warning. The drop happens anyway, and the warning text is mandated (carried). Dropping it at once in `failed` adds a branch for a log-timing difference no user acts on.
  - `[low]` `[reject]` (blind) three older reconnection tests reconnect on generation 1 again. They still check what they were written for (Reconnect republication, outage drop). The generation paths have their own tests. Switching them would require a settable generation in the fake, a rejected change (carried below).
  - `[low]` `[reject]` (blind) `fakeClient.gen` cannot be set, and `Connect` hard-codes generation 1 — carried: a future misuse fails loudly.
  - `[low]` `[reject]` (blind) the `minUptime` constant, field and parameter shadow each other, as do the `lostGrace` constant and field. The spec names the constant `minUptime`, and renaming it edits this build's spec. A wrong bare `minUptime` in `run` would also fail `TestFirstReconnectionAfterAHealthyConnectionIsImmediate` (it sets 50 ms and expects an immediate attempt).
  - `[low]` `[reject]` (blind) the backoff oracle parses the text log and has no upper bound — grouped with IA9; same reason.
  - `[false]` `[reject]` (blind) the `TestSupersededGenerationIsIgnored` snapshot check can pass too early — same refutation as IA2.
  - `[low]` `[patch]` (blind) the `Handler.OnConnected` doc omits the Publish gate. Patch: a line now says that Publish accepts commands from OnConnected on and refuses them (`ErrNotConnected`) before.
  - `[low]` `[patch]` (blind) the `delivery.gen` comment overstates what it records. Patch: it now reads "the latest generation announced by OnConnecting when the command was last transmitted".
  - `[low]` `[patch]` (blind) the B5 note in `sprint-status.yaml` omits AD-10. Patch: it now reads "AD-9, AD-10 and AD-17 checked". AD-10 had been checked (Auto Run Result).
  - `[false]` `[reject]` (edge) a blocking send in `connectAndWait` stalls OnConnect after 5 connections. Refuted: its four callers use `stalledBroker` or `recordingBroker`, each of which accepts a single connection, so OnConnected runs at most once against a buffer of 4.
  - `[low]` `[reject]` (edge) `TestPublishIsRefusedUntilOnConnected` leaks the broker goroutine when it fails before `close(release)`. This happens only on an already failing test, and the goroutine ends with the test binary. The fix would add a `sync.Once` guard for a failure path.
  - `[maybe-false]` `[defer]` (edge) the flapping test's 100 ms post-SUBACK sleep may not be enough under `-race` load, which would make it flaky. It is medium if true. The test passed 40 runs under `-race` in this pass. A CI failure of its OnConnected guard, or a channel signaled by OnConnected in place of the sleep, would settle it. Added to `deferred`.
  - `[low]` `[reject]` (edge) `lose` can run between the `cn.lost` check and `connected.Store(true)` — carried, as IA14.
  - `[low]` `[patch]` (edge) the AC3 loss step is a no-op — grouped with the verification-gap row; same patch.

A8 check: no deferred or rejected finding leaves a CAP success criterion or an AD rule unmet. The deferral concerns test reliability only, and the rejected doc finding is covered by the existing AD-10/AD-17 wording.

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
| (g) the handler accepts a stale `OnConnecting` (`gen < latest` guard removed) | `TestStaleOnConnectingIsIgnored` (service), added in review |

Deviation: `TestCommandsQueuedBeforeAConnectionLossNeverReachTheNextConnection` already failed intermittently at baseline under `-count=10` (paho can take longer than the 250 ms `lostGrace` to report a loss, so `done` got the write error instead of `ErrNotConnected`). `lostGrace` became a `Client` field, same default, and that test sets 2 s. Production behavior is unchanged.

Run summary (2026-11-01):

- **Change.**
  - Every connection now has a generation, passed to the three `Handler` callbacks, and the service ignores what a superseded generation reports.
  - `Publish` refuses commands until OnConnected.
  - Each delivery records the generation it was last sent on, and `resendDue` drops one from an older generation with the existing warning, instead of resending it.
  - The reconnection backoff resets only after a connection that stayed up for 3 s (`minUptime`, rule in `waitAfter`).
- **Files.**
  - `code/internal/mqtt/mqtt.go`: generation, `cur`, the Publish gate, `minUptime`/`lostGrace` fields, `waitAfter`, the `after` attribute on "reconnecting to the broker".
  - `code/internal/service/service.go`: the handler's generation checks, `delivery.gen`, the drop in `resendDue`, the `Client.Publish` comment (F-R8).
  - `code/internal/mqtt/{mqtt,sender,stall}_test.go` and `code/internal/service/service_test.go`: new and adapted tests.
  - `README.md`, `doc/known-behaviors.md`: the reset sentence (AD-16).
- **Deviations made during verification (test reliability, no production behavior change).**
  - `TestWriteStallLosesTheConnection` also sets `lostGrace` to 2 s. It failed intermittently at baseline `658dd0d` under `-count=10`, as did `TestCommandsQueuedBeforeAConnectionLossNeverReachTheNextConnection`.
  - The two backoff tests (`TestBackoffGrowsWhileConnectionsNeverReachOnConnected`, also flaky at baseline, and `TestBackoffGrowsWhileConnectionsDropRightAfterSuback`) now assert the delays logged by "reconnecting to the broker" (`after=` attribute, added for this) as exactly base, 2x, 4x. The gaps measured at the broker are only a lower bound. The previous oracle compared wall-clock gap ratios, which failed 1 run in 10 under `-race` load.
- **Verification (in the `go` container, final tree).** `gofmt -l` clean, `go vet ./...` ok, `go test -race ./...` all packages ok, `go test -race -count=10 ./internal/mqtt/ ./internal/service/` ok twice in a row, and `EVENTS2MQTT_MQTT_HOST=mosquitto ./test/run-integration-tests.sh` ok, e2e reconnection test included, unchanged. Every I/O matrix row is covered by a test that ran and passed.
- **Review.** Four layers (blind, edge-case, verification-gap, intent-alignment) reported 28 findings: high 0, medium 6, low 15, false 7.
  - Patched, 6 entries (3 medium, 3 low):
    - stale-OnConnecting test;
    - default `minUptime`/`lostGrace` asserted;
    - flapping test requires generations 1-3 to reach OnConnected (100 ms post-SUBACK delay at the fake broker);
    - AC3 test reports the loss, plus a late-timeout variant (`TestLateTimeoutOfASupersededConnectionIsNotRetried`);
    - reconnection sentence rewritten;
    - Publish comment rewrapped.
  - Deviations from the spec recorded above.
  - Nothing deferred. Every rejection, with its reason, is in the Review Triage Log. No rejected finding contradicts a CAP or an AD (A8 checked).
- **Follow-up review recommended: true.** Three medium entries were patched (stale OnConnecting guard, minUptime default, flapping test guard). Those new tests were checked only by the targeted runs and the full suite, not by a fresh review layer. The named risk: the flapping test now depends on the fake broker's 100 ms post-SUBACK delay to reach OnConnected deterministically.
- **Residual risks.**
  - An OnConnected can still fire for a connection lost right after its `cn.lost` check (edge finding, rejected as low). The gate then refuses its Reconnect commands, which are dropped with the warning, and the next generation republishes.
  - Uptime is measured to the moment the loss is detected, so a silent socket death seen only at keepalive counts as uptime.
  - The `internal/mqtt` suite runs on real timings (about 200 s under `-count=10`).

Follow-up review pass (2026-11-01):

- **Change.** No production behavior change. Comment and documentation corrections only:
  - the `Handler.OnConnected` doc states the Publish gate;
  - the `delivery.gen` comment says what the field really records;
  - the AC3 test's loss step is explained honestly;
  - the reconnection sentence says the 3 seconds count from the completed subscription;
  - the B5 note names AD-10.
- **Files.**
  - `code/internal/mqtt/mqtt.go`: `OnConnected` doc comment.
  - `code/internal/service/service.go`: `delivery.gen` comment.
  - `code/internal/service/service_test.go`: comment on the loss step of `TestRetryNeverCrossesAReconnection`.
  - `README.md`, `doc/known-behaviors.md`: "within 3 seconds of completing its subscription".
  - `_bmad-output/implementation-artifacts/sprint-status.yaml`: B5 note.
- **Review.** Four layers (blind, edge-case, verification-gap, intent-alignment) reported 38 findings: high 0, medium 1, low 23, false 13, maybe-false 1.
  - The verification-gap layer found no verification gap: it walked mutants (a) to (g) and six other regressions to the tests that kill them.
  - Patched this pass, 5 entries, all low: the AC3 loss-step comment, the doc wording, the OnConnected doc, the `delivery.gen` comment, the B5 note.
  - Deferred, 1: the flapping test's 100 ms post-SUBACK sleep, medium unverified.
  - Rejected: every rejection is in the Review Triage Log with its reason. They are the 13 false findings, the carried rows, and the low findings whose fix adds guards or edits the spec.
  - A8 checked: no deferral or rejection contradicts a CAP or an AD.
- **Follow-up review recommended: false.** This is a follow-up pass and it patched no high entry: 0 high and 0 medium patched, 5 low patched. The work has converged.
- **Verification (in the `go` container, patched tree).** All passed:
  - `gofmt -l .` clean;
  - `go vet ./...` ok;
  - `go test -race ./...` all packages ok;
  - `go test -race -count=10 ./internal/mqtt/ ./internal/service/` ok;
  - `go test -race -count=30 -run TestBackoffGrowsWhileConnectionsDropRightAfterSuback ./internal/mqtt/` ok;
  - `EVENTS2MQTT_MQTT_HOST=mosquitto ./test/run-integration-tests.sh` ok, e2e included.
- **Residual risks.**
  - The risks listed above are unchanged.
  - The deferred flapping-test timing dependency passed 40 `-race` runs, but it is still a sleep, not a synchronization.
