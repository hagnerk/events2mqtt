---
title: 'Harden restart and reconnection, and retry unacknowledged publishes'
type: 'bugfix'
created: '2026-10-31'
status: 'done'
route: 'dispatch'
review_loop_iteration: 0
baseline_revision: 'b92d2665b1c81f1c8f60832a1efc6dbbeb5fe0a4'
baseline_commit: 'b92d2665b1c81f1c8f60832a1efc6dbbeb5fe0a4'
story_key: '1-10-harden-restart-and-reconnection-and-retry-unacknowledged-publishes'
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/implementation-artifacts/epic-1-retro-2026-10-19.md'
---

<frozen-after-approval reason="human-owned intent — do not modify unless human renegotiates">

## Intent

**Problem:** The epic 1 retrospective was rejected. After a restart, a derived state loses its `since()` history, either because it flipped during the downtime or because a retained message was processed before the `Reconnect` Step (F1, CAP-11). A dropped `since` entry does not rewrite the file (F2). A SUBACK refusal goes undetected (F3). Reconnection is never tested against a broker (F4, CAP-12). A failed publish is never retried (F5).

**Approach:** Retrospective items A1, A2, A3, A4 and A10, as written in story 10 of `stories.yaml` and the AD-9, AD-10 and AD-17 text of the spine:
- persist derived values;
- process no message of a connection before its `Reconnect` Step;
- count every dropped entry, so that `run` rewrites the file at startup;
- check the per-topic SUBACK result;
- add a reconnection e2e test;
- publish asynchronously, with a bounded retry owned by the service.

## Boundaries & Constraints

**Always:**
- `engine` stays pure (AD-1), and the loop goroutine is the only owner of the state and of the delivery state (AD-2).
- The state file keeps `version: 1`. A file without `derived` loads with no warning.
- Every test passes under `go test -race`.
- `README.md` and `doc/` change in the same commit (AD-16).
- Retry: at most 5 attempts in all, i.e. the first send plus up to 4 resends, waiting 2 s, 4 s, 8 s and 16 s between them on the injected `Clock`. Once the cap is reached, one `error` log names the output and its topic.
- A new publication for an output replaces its pending command and restarts the count: a decision change, an `observed` re-assertion or a `Reconnect`.

**Never:**
- A retry never triggers a Step, never saves the state, never runs in dry-run, and never sends while the connection is down. A resend that meets `ErrNotConnected` is dropped, and the `Reconnect` that follows republishes.
- The delivery state is not persisted and does not touch the engine's commanded state, its `changed_at` or the holds.
- No new dependency. No change to F6–F10 or to the release workflow (story 1.11).
- Never move a deferral that contradicts a CAP or an AD into a severity rating: it goes back to Kevin.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected |
|----------|--------------|----------|
| Downtime flip | Saved derived `any_motion=true`; at restart it evaluates to `false` | First Step records `since[(any_motion,true)] = now`; `since(any_motion, true)` is finite |
| Retained first | `OnConnecting`, retained message delivered, then `OnConnected` | Loop runs `Reconnect` first, then the message |
| Old file | No `derived` key | Loads, no warning, no `SaveAtStart` |
| Bad derived entry | Unknown name or wrong type | Dropped with one warning, counts as dropped |
| Bad `since` entry | Entry that is not an object | Dropped with a non-file warning; `SaveAtStart` true; file rewritten |
| SUBACK refusal | Result `{"a":1,"b":0x80}` | Error naming `b`, sent to `OnFatal`, exit 1 |
| Ack after retry | First attempt fails; clock advances 2 s; second attempt is acknowledged | 2 sends, no error log |
| Give up | Every attempt fails | 5 sends (gaps 2/4/8/16 s), one error log with output and topic, nothing after |
| Reset | Attempt fails, then a decision change | New command pending; the stale ack is ignored; the count restarts |

</frozen-after-approval>

## Code Map

- `code/internal/engine/state.go` -- Add `Snapshot.Derived map[string]any`. `Restore` seeds `State.derived` and drops an unknown name or a value whose kind does not match with a warning (use `c.Schema()`; numbers are `float64`). A missing entry stays unseeded, which has the same effect as seeding by evaluation: the first Step sees no transition. `Export` writes the non-nil derived values. `snapshotsEqual` compares `Derived`.
- `code/internal/engine/step.go:163` -- `track(d.Name, out, state.derived[d.Name], now)` already records the stop instant once `derived` is seeded. No change expected here; `StateChanged` (line 247) then covers derived changes.
- `code/internal/store/store.go` -- DTO `derived: [{name, value}]`, sorted by name. `Marshal` and `decode` handle it. A malformed entry warns with `Item` = its name, or `derived entry N` / `since entry N` when the name is unreadable, never `ItemFile` (fixes F2 at line 225). Regenerate `testdata/state-v1.golden.json` with `-update`.
- `code/cmd/events2mqtt/run.go:76-79` -- The `dropped` count is then correct as written. Keep `ItemFile` for file-level problems only.
- `code/internal/mqtt/mqtt.go` -- `Handler.OnConnecting` is called first in `OnConnect`, before `subscribe`. `subscribe` checks `Result()` through a local interface `{ paho.Token; Result() map[string]byte }`: any `0x80` returns an error naming the topic(s). Publish becomes `Publish(topic string, payload []byte, done func(error)) error`:
  - returns `ErrNotConnected` synchronously when the connection is down;
  - otherwise returns nil and calls `done` once, from a goroutine, after `WaitTimeout(publishTimeout)`, with nil or the error;
  - dry-run returns nil and never calls `done`.
- `code/internal/service/service.go` -- Replace the `messages` and `reconnected` channels with one ordered `events` channel (message | reconnect). Between `OnConnecting` and `OnConnected`, `OnMessage` buffers under a mutex. `OnConnected` enqueues `Reconnect` and then flushes the buffer. Add a `delivered` channel for `done` results. A sender selects on `stopped`, so a late callback never blocks.
  - Delivery state per output: `{topic, payload, attempt, seq}`.
  - A second `Clock` timer, owned by the loop, carries retries. On a fire, resend every due output without a Step.
  - Each failed attempt logs a `warn`; giving up logs one `error`.
- `code/internal/service/service_test.go` -- `fakeClient` gets the new `Publish` signature and records the `done` callbacks so that a test can ack or fail them. Reuse `harness`, `run`, `expect` and `clock.Forged`.
- `code/internal/mqtt/mqtt_test.go` -- Update the dry-run and disconnected tests to the new signature, and add the fake-token SUBACK test.
- `code/test/e2e/e2e_test.go` -- Reuse `startService`, `observer.watch` and `waitForLog`. The service client id is `s.MQTTClientID`.
- Docs:
  - `doc/configuration.md:136` -- the `since()` restart paragraph;
  - `README.md:63` -- the last sentence of the Reconnection paragraph;
  - `doc/known-behaviors.md:35` -- the last sentence.

## Tasks & Acceptance

**Execution:**
- [x] `code/internal/engine/state.go` -- Persist and restore derived values. Engine tests: downtime flip, wrong-kind or unknown entry dropped, missing entry with no warning, and the `Export(Restore(c, s))` round trip including `Derived`.
- [x] `code/internal/store/store.go`, `store_test.go`, golden file -- Handle `derived`, and give malformed entries non-file items. Tests: round trip of `derived` through `Marshal` and `Unmarshal`, an old file with no warning, a bad `since` entry with a non-file item.
- [x] `code/cmd/events2mqtt/main_test.go` -- A state file with a malformed `since` entry and a refused broker: the file is rewritten without the entry. The test must fail with `SaveAtStart: false`.
- [x] `code/internal/mqtt/mqtt.go` and `mqtt_test.go` -- Add `OnConnecting`, the SUBACK check (fake-token test), and the asynchronous `Publish`.
- [x] `code/internal/service/service.go` and `service_test.go` -- Add the ordered `events` channel with buffering, the delivery state and the retry timer. Tests:
  - retained message first, deterministic: `OnConnecting`, `deliver(retained)`, `OnConnected`, and the publications show `Reconnect` first;
  - acknowledged after one retry; giving up after 5 attempts; reset on a decision change;
  - no retry while disconnected or in dry-run;
  - a stale `done` after the stop never blocks.
- [x] `code/test/e2e/e2e_test.go` -- `TestReconnectionResubscribesAndRepublishes` (A4): wait for the startup publications, then connect a second paho client with the service's client id and disconnect it. Assert exactly one new publication per output, then send an input message and assert the command it causes.
- [x] `doc/configuration.md`, `README.md`, `doc/known-behaviors.md` -- Describe the fixed `since()` behavior and the bounded retry.

**Acceptance Criteria:** the ten `acceptance` lines of story 10 in `_bmad-output/specs/spec-config-handling/stories.yaml` apply verbatim, together with these:
- Given `OnConnect` changed to act on the first connection only, when the e2e suite runs, then the A4 test fails.
- Given `SaveAtStart: false` in `run.go`, when the cmd tests run, then the A2 test fails.

## Design Notes

**Why the buffer.** paho delivers retained messages on its router goroutine, possibly before `SubscribeMultiple` returns inside `OnConnect`. No channel select can order the two. Holding the messages between `OnConnecting` and `OnConnected`, then sending them through the same channel as `Reconnect`, makes the order a fact.

**Delivery state.** `seq` is incremented on every new publication of an output. A `done(err)` whose `seq` is not the current one is ignored. The backoff before attempt *n* (n ≥ 2) is `2s << (n-2)`.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go vet -tags integration ./...'` -- expected: no output, ok
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./... && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags integration ./...'` -- expected: no findings
- `ssh root@go 'cd /workspace/code && go test -race -count=1 ./...'` -- expected: all ok
- `ssh root@go 'cd /workspace/code && EVENTS2MQTT_MQTT_HOST=mosquitto go test -race -tags integration -count=1 ./test/e2e/...'` -- expected: ok, including the A4 test
- Mutants: run the A2 and A4 tests against the two mutants above, then revert -- expected: both fail

## Implementation Notes

- Implemented by a Sonnet dev agent; verified against the diff by the orchestrator. Static checks, `go test -race ./...` and the e2e suite under `-race` pass on `root@go`.
- `Restore` checks derived values with `derivedMatchesKind` (finite `float64` for numbers). A missing entry stays unseeded, with no warning.
- `mqtt.subscribe` takes a small `subscriber` interface so that the SUBACK test can use a fake token.
- The e2e A4 test watches `zigbee2mqtt/+/set` with its own client: reusing the observer subscription double-counted boiler commands. The latch press in the example config changes two outputs, so the test expects two commands.
- Added by the orchestrator: `code/internal/store/restart_test.go`, the downtime flip through a real state file (A1 acceptance, store round trip). Also removed a duplicated doc comment on `Handler.OnConnecting`.
- Mutants killed: `SaveAtStart: false` (A2 test), `OnConnect` acting on the first connection only (A4), message buffering removed (both ordering tests), derived seeding removed (engine and store downtime tests).

## Spec Change Log

## Review Triage Log

| # | Layer | Finding | Verdict | Evidence | Route |
|---|-------|---------|---------|----------|-------|
| 1 | blind, edge | Non-finite derived value (`a / 0`) is exported, `Marshal` rejects the whole snapshot, nothing is saved | high | Probe: derived `a / 0` exports `+Inf`; `store.checkValue` returns "number is not finite" | patch |
| 2 | blind, edge | NaN derived makes `snapshotsEqual` never equal | high | Same root cause as 1: `maps.Equal` with NaN; fixed by skipping non-finite values in Export | patch (with 1) |
| 3 | blind, edge | Derived values in `snapshotsEqual` rewrite the file more often | low | A derived-only change happens only on a reported Deadline Step; inputs already trigger saves. Bounded, intended by AD-9 | reject |
| 4 | blind | `doc/configuration.md` Persisted state paragraph omits `derived` | low | Line 146 lists inputs, latches, outputs and `since` only; AD-16; direct correction | patch |
| 5 | blind | `version: 1` gains an optional key with no note | low | The spine AD-9 records `derived` as a v1 field; old readers ignore unknown keys | reject |
| 6 | blind, edge | Empty or duplicate derived names in a hand-edited file | low | `Marshal` never writes either; an empty name is dropped by Restore as unknown | reject |
| 7 | blind | `derivedMatchesKind` does not panic on non-float64 numbers as inputs do | low | The only caller path (store) always yields float64; style only | reject |
| 8 | blind | A saved derived value is compared against a changed expression | low | Only after a rules edit plus restart; at worst `since()` counts from the restart instant | reject |
| 9 | blind | Paho "not connected" token error is retried instead of dropped | low | The resend 2 s later meets the synchronous `ErrNotConnected` and is dropped: nothing is sent during the outage, one extra warn line | reject |
| 10 | blind | Async `Publish` goroutine path has no unit test | low | Exercised by every e2e test against Mosquitto; a unit test needs a paho fake | reject |
| 11 | blind, vg | SUBACK test assertion is vacuous; `!ok` branch unproven against paho | medium | Prefix "subscribe: the broker refused" contains "b"; no compile-time check that `*paho.SubscribeToken` satisfies `subscribeToken` | patch |
| 12 | blind | paho import inside the standard-library group in `mqtt_test.go` | low | Lines 3-12 of `mqtt_test.go`; direct correction | patch |
| 13 | blind | Pending retries dropped silently on stop | low | AD-10: shutdown publishes nothing; documented in README Signals | reject |
| 14 | blind | Retries continue after a matching `observed` report | low | At most 4 extra sends at QoS 1; the fix adds a branch | reject |
| 15 | blind | "giving up" message wrong for a synchronous error | false | `mqtt.Publish` returns only `ErrNotConnected` or nil synchronously | reject |
| 16 | blind | A2 cmd test checks only `"since": []` | low | It kills the `SaveAtStart: false` mutant, which is the AC | reject |
| 17 | blind | `waitDeadline` may match the rule deadline instead of the retry timer | low | The retry test configs report no deadline near +2 s | reject |
| 18 | vg | The real adapter calling `OnConnecting` before subscribing is untested | medium | Pre-verified: the fake and the tests call `OnConnecting` themselves | patch |
| 19 | vg | No test shows a derived-only change sets `StateChanged` | medium | Pre-verified: reverting the `Derived` clause keeps every test green | patch |
| 20 | edge | Missing topic in the SUBACK result is treated as subscribed | low | paho fills `Result()` from the SUBACK for every requested filter; unlikely, and the fix adds a branch | reject |
| 21 | edge | An entry named "state file" would look like `ItemFile` | false | Rule names are snake_case and cannot contain a space; entry items are "since entry N" or "derived entry N" | reject |

Review pass 1 (blind hunter, edge case hunter, verification gap): 21 findings, 7 patched (5 root causes), 14 rejected, none deferred, no loopback. After the patches, static checks, `go test -race ./...`, the e2e suite under `-race` and `run-integration-tests.sh` pass. New mutants killed: `Derived` removed from `snapshotsEqual`, the `OnConnecting` call removed from the adapter.
