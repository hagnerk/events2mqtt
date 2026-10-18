---
title: 'Build the expression environment in the engine'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: '82d3c41f5eb3b7cb0f2ffdba1c9cfbc6d3381043'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
warnings: []
deferred:
  - summary: >-
      TestReferenceExpressions compiles hand-copied literals, not doc/example.yml.
    evidence: |-
      Drift in the example would go unnoticed until story 3 loads the real file.
    location: >-
      code/internal/engine/expr_test.go
    severity: low
---

<intent-contract>

## Intent

**Problem:** Derived states, latch conditions and output policies are expressions, but no code compiles or evaluates them. `rules` (story 3) and `Step` (story 4) need one expression environment that fixes types, the function table and the nil semantics.

**Approach:** Add `internal/engine` with `CompileExpr(src, Schema)`: the only expr environment, function table, `Elapsed` operator overloads, nil patch and post-compile AST checks (AD-5, AD-6, AD-7). Functions compute real values from an `EvalContext`. Deadline reporting comes in story 6.

## Boundaries & Constraints

**Always:**
- `engine` imports no other `internal/` package, does no I/O and never reads the wall clock (AD-1); time comes from `EvalContext.Now`.
- A never-seen input is `nil`: false in a boolean context, false in `<`, `<=`, `>`, `>=`; `==` and `!=` compare normally (AD-7).
- `since(name, value)` takes a bare name and a bool or declared string literal; its `Elapsed` result only appears against a duration (AD-5).
- Every problem is returned at once, with a position in the expression.

**Never:**
- No deadline reporting, no `Step`, no YAML loading, no DST or coordinates checks (stories 3, 4, 6).
- No expr builtin other than the table: `any`, `all`, `duration`, `since`, `time_between`, `sun_below_horizon`.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Silent input | `trv == "heat"`, `trv_temp < 7`, `not pir` with all values nil | false, false, true | none |
| One silent valve | `any(a == "heat", b == "heat")`, b nil | true when a is `heat`; `all` false | none |
| since | `since(m, true) < duration("30m")` | 0 while equal, elapsed afterwards, infinite if never | misuse refused at compile |
| time_between | `("23:00","06:00")` | `[start, end)` in the zone, crossing midnight | bad literal or equal bounds refused |
| sun_below_horizon | offset `-20m` | night starts 20 min before sunset; polar follows elevation | missing coordinates: runtime error |
| Wrong type / value | `temp < "7"`, `== "hot"` | refused with positions | `CompileErrors` |

</intent-contract>

## Code Map

- `code/internal/engine/env.go` -- `Kind`, `Schema`, `EvalContext`, `Elapsed`, `SinceKey`, env type.
- `code/internal/engine/compile.go` -- `CompileExpr`, `Expr.Eval`, the analyzer visitor (nil patch, since rewrite, AST checks).
- `code/internal/engine/funcs.go` -- function table, operator overloads, sun computation.
- `code/internal/engine/expr_test.go` -- tests for every matrix row and refusal.
- `code/internal/engine/context.go` -- inert `context.Context` carrying the evaluation context.
- `doc/expressions.md` -- user documentation of the language (AD-16).

## Tasks & Acceptance

**Execution:**
- `code/internal/engine/*.go` -- implement as above -- single env for rules and Step.
- `code/internal/engine/expr_test.go` -- cover every matrix row and every refusal -- verification.
- `doc/expressions.md` -- document functions, nil semantics, refusals.
- `code/go.mod`, `code/go.sum` -- add expr v1.17.8 and go-sunrise v1.1.0.

**Acceptance Criteria:**
- Given a schema, when an expression with a wrong type, an undeclared value or a misused `since` is compiled, then all errors come back with positions.
- Given nil inputs, when conditions are evaluated, then no runtime error occurs and AD-7 holds.
- Given `go vet`, `gofmt`, staticcheck and `go test ./...` on the go container, then all pass.

## Spec Change Log

## Review Triage Log

## Design Notes

The expr checker does not resolve methods on a map type and variable names are dynamic, so the env is a map; the functions are a registered table and receive the evaluation context through a reserved `$ctx` key, injected by the analyzer. The `==`/`!=` and ordered operators go through nil-safe overloads, so the analyzer re-implements their type check.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && gofmt -l . && go vet ./... && go test -count=1 ./...'` -- expected: no gofmt output, pass.
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no findings.

## Review Triage Log (pass 1)

### 2026-10-18 — Review pass
- verdicts: about 38 findings from 4 layers — high 0, medium 4, low 14, false 4, maybe-false 0 (rest merged duplicates)
- findings:
  - `[medium]` `[patch]` (blind, edge) position() mixed byte and rune offsets — now counts runes; test added.
  - `[medium]` `[patch]` (blind, edge) one-sided zero sunrise/sunset injected a year-1 event — zero events are skipped individually.
  - `[medium]` `[patch]` (edge) nil bool in a ternary branch raised a runtime error — branches are wrapped by the nil patch; test added.
  - `[low]` `[patch]` (edge) Eval(nil) panicked — returns an error; offsets of 24h or more escaped the 3-day window — refused at load; `9:05` accepted although documented HH:MM — refused.
  - `[low]` `[patch]` (blind, edge) doc silent on arithmetic and other expr operators — doc states they exist, are not part of the rule model, and nil arithmetic is a logged runtime error.
  - `[low]` `[reject]` (blind, edge) checker error dropped when analyzer errors exist — the analyzer reports the same defect with a position; merging risks duplicates.
  - `[low]` `[reject]` (edge) no Expr.UsesZone — a zone is mandatory for every command (AD-11).
  - `[low]` `[reject]` (edge, blind) toFloat ignores float32/int32 — callers convert to float64 (AD-9).
  - `[low]` `[reject]` (blind) polar fallback uses geometric horizon, DST-day test, -race test, go-sunrise accuracy, staticcheck download — no named harm for this story; DST refusals belong to story 6.
  - `[low]` `[defer]` (verification-gap) TestReferenceExpressions uses hand-copied literals — story 3 should load doc/example.yml for real.
  - `[false]` `[reject]` (intent, blind) doc anticipates load and logging behavior — it documents the language contract delivered by the later stories; state_age scoping is enforced by rules (story 3).

## Auto Run Result

Status: done

**Summary:** Added `internal/engine` with `CompileExpr`, the single env (map plus reserved `$ctx`), the nil patch, the function table computing real values, Elapsed operator overloads and post-compile AST checks; documented in `doc/expressions.md`.

**Files:** `code/internal/engine/{env,compile,funcs,context}.go` and `expr_test.go`; `code/go.mod`, `code/go.sum`; `doc/expressions.md`.

**Review:** patched 3 medium and several low findings; 1 deferred; rest rejected with reasons above. Follow-up review recommended: false (3 medium patches, none high).

**Verification:** on the go container, gofmt -l empty, go vet pass, go test -count=1 ./... pass, staticcheck v0.8.2 clean.

**Residual risks:** the env is a map, not the struct with `expr:"-"` the spine describes (expr cannot resolve methods on a map, names are dynamic); `rules` must refuse names equal to functions (`IsFunctionName`) and scope `state_age`.
