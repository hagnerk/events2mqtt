---
title: 'Load and validate rules, and add the check command'
type: 'feature'
created: '2026-10-18'
status: 'done'
baseline_revision: 'f3d5627cf04792c529cfa948478bd5befb0d73d8'
review_loop_iteration: 0
followup_review_recommended: false
context:
  - '{project-root}/_bmad-output/specs/spec-config-handling/SPEC.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/ARCHITECTURE-SPINE.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/configuration-model.md'
  - '{project-root}/_bmad-output/specs/spec-config-handling/stories/2-build-expression-environment-in-engine.md'
  - '{project-root}/doc/expressions.md'
warnings: []
deferred: []
---

<intent-contract>

## Intent

**Problem:** Nothing reads the YAML rule model: expressions compile (story 2) but no code turns a configuration file or `conf.d/` directory into a validated, immutable model, and `check` is a stub.

**Approach:** Add `rules.Load(path, zone, coordinates)` producing an immutable `engine.Compiled` (definitions plus compiled `*engine.Expr`, derived states in dependency order), reporting every error at once as `file:line: item path: message`; wire `events2mqtt check [path]` to it (CAP-1, CAP-13, AD-6).

## Boundaries & Constraints

**Always:**
- `rules` imports only `engine` (never `config`, `logger`); `engine` imports no `internal/` package. All expr work goes through `engine.CompileExpr`; `rules` builds no expr options.
- Strict decoding: an unknown key at any level (including `scenarios:`), a wrong YAML node kind, a duplicate key inside one mapping, or a second YAML document is an error. Decode through `go.yaml.in/yaml/v3` `yaml.Node` to keep line numbers.
- A path that is a directory reads its `*.yaml` and `*.yml` files (non-recursive) in lexical order; a split configuration equals the merged one. Files are merged by kind; every name (input, derived, latch, output) is unique across files and kinds; a duplicate points at the second definition and names the first (`file:line`).
- A name matches `[A-Za-z_][A-Za-z0-9_]*`, is not `engine.IsFunctionName`, not `state_age`, and not an expr keyword (`not and or in matches contains startsWith endsWith true false nil let if`).
- Declaration order is kept for inputs, latches, outputs; derived states are stored in topological order (declaration order among independent ones). A derived cycle is reported once per cycle, naming its members.
- Type rules: input `type` is `bool|number|string`, `values` only for string, unique non-empty strings, `topic`/`field` non-empty, topics without `+` or `#`; derived expressions must be bool, number or string; policy and latch `when` must be bool; latch has non-empty unique `values`, `initial` among them, optional `reset_after` (> 0 Go duration), `events` (topic, field, `equals` string), `transitions` (`on` a declared event, non-empty `from` among values, optional `when`, `to` among values); output has `topic`, `default` and policy `state` exactly `ON` or `OFF`, unique non-empty policy names, optional `min_on`/`min_off` (> 0), optional `observed` naming a string input whose `values` include `ON` and `OFF`.
- Latch `when` sees inputs, latches and `state_age` (duration), never derived states (refused with a clear message). Derived and policy expressions see inputs, latches and derived states, never `state_age` (clear message: only in latch transition conditions).
- `sun_below_horizon` used while coordinates are nil is refused at the expression, naming `EVENTS2MQTT_LATITUDE` and `EVENTS2MQTT_LONGITUDE`.
- Errors are collected, never fail-fast, sorted by file order then line; an expression error appends its position inside the expression. An item depending on a derived state that already failed is skipped silently (its cause is reported). Never panic on operator mistakes.
- `Compiled` is immutable after `Load`: unexported fields, accessors return clones.

**Never:**
- No DST refusal for `time_between` (story 6), no `Step`/`State`, no store, no `run`/`status`/`explain` wiring (they stay `notImplemented`).
- No `scenarios:` support, no hot reload, no merge-keys (`<<`) support.

## I/O & Edge-Case Matrix

| Scenario | Input / State | Expected Output / Behavior | Error Handling |
|----------|--------------|---------------------------|----------------|
| Reference file | `doc/example.yml`, UTC, coordinates set | loads: 10 inputs, 7 derived, 2 latches, 5 outputs, all derived bool | none |
| conf.d split | same config cut into 3 files, lexical order | `Compiled` equal to the single-file one | none |
| Unknown key | `scenarios:` top level, `tpe:` in an input | `f.yaml:L: top level: unknown key "scenarios"` | all errors listed |
| Duplicate name | `x` defined as input and derived, in two files | error at the second, naming the first | exit 1 |
| Bad reference / type | `cutof_window`, `temp < "7"`, `== "hot"` | `file:line: output "boiler", policy "p": ...` | listed with the others |
| Cycle | `a: b`, `b: a` | one cycle error naming `a` and `b` | other items still checked |
| state_age scope | in a derived/policy vs in a latch `when` | refused vs accepted | clear message |
| Function name | input named `any` | refused | listed |
| Sun without coordinates | `sun_below_horizon()` and nil coordinates | refused at the expression | names the two variables |
| check | valid / invalid / unreadable path | valid: summary on stdout, exit 0; else errors on stderr, exit 1 | exit 1 |

</intent-contract>

## Code Map

- `code/internal/engine/env.go`, `compile.go`, `funcs.go` -- `CompileExpr`, `Schema`, `Item`, `Kind`, `Expr{Kind, Refs, Since, UsesSun}`, `IsFunctionName`; unknown names come back as `unknown name X` (`ExprError{Message, Line, Column}`, `CompileErrors`).
- `code/internal/engine/compiled.go` -- NEW: definition types (`InputDef`, `DerivedDef`, `LatchDef`, `EventDef`, `TransitionDef`, `OutputDef`, `PolicyDef`), `Compiled`, `NewCompiled`, accessors, `Schema()`.
- `code/internal/engine/refs.go` -- NEW: `References(src) []string`, identifiers of an expression (excluding function callees) found by parsing only, used by `rules` for the derived graph.
- `code/internal/rules/` -- NEW: `load.go` (paths, files, YAML walk), `build.go` (checks, graph, compile), `errors.go` (`Error{File, Line, Path, Message}`, `Errors`), tests with temp dirs.
- `code/cmd/events2mqtt/main.go` -- `check` command: `exec` calls `rules.Load(settings.ConfigPath, settings.Zone, coords)`; convert `config.Coordinates` to `engine.Coordinates` (nil stays nil).
- `code/cmd/events2mqtt/main_test.go` -- existing `check` cases assert the stub (lines ~129, ~174, ~210); adapt them.
- `code/internal/engine/expr_test.go` -- `TestReferenceExpressions` (hand-copied literals) is replaced by the rules test that loads `doc/example.yml`; remove it.
- `doc/example.yml` -- the real reference file; `doc/expressions.md` -- already says `state_age` is latch-only.
- `README.md`, `doc/configuration.md` (NEW) -- user docs (AD-16).
- `code/go.mod`/`go.sum` -- add `go.yaml.in/yaml/v3 v3.0.5` (run `go mod tidy` on the go container).

## Tasks & Acceptance

**Execution:**
- `code/internal/engine/compiled.go`, `refs.go` -- add the model types and `References` -- shared immutable model for rules and story 4.
- `code/internal/rules/*.go` -- implement `Load` and `Errors` as in Boundaries; `Errors.Error()` joins one error per line -- CAP-1, AD-6.
- `code/internal/rules/*_test.go` -- cover each matrix row and each refusal; load the real `doc/example.yml` and check the kinds and counts; split vs merged equality; error ordering and format -- verification.
- `code/cmd/events2mqtt/main.go`, `main_test.go` -- wire `check`: success prints `configuration OK: N inputs, N derived states, N latches, N outputs` to stdout, exit 0; `rules.Errors` print one per line on stderr, exit 1; a path that does not exist is reported the same way. `EVENTS2MQTT_CONFIG` or the argument gives the path.
- `code/internal/engine/expr_test.go` -- delete `TestReferenceExpressions` (moved).
- `README.md`, `doc/configuration.md` -- document `check` (output, exit codes, error format), the rule model keys, `conf.d` merging and the refusals; drop "Only `help` is functional" wording as needed -- AD-16.

**Acceptance Criteria:**
- Given `doc/example.yml`, when `rules.Load` runs, then it succeeds and every derived state is bool.
- Given a configuration with several mistakes, when `events2mqtt check` runs, then every error is on stderr as `file:line: item path: message` and the exit code is 1; given a valid one, then stdout has the summary and the exit code is 0.
- Given `check some/path`, when `EVENTS2MQTT_CONFIG` is unset or different, then the argument is used.
- Given `gofmt -l`, `go vet`, staticcheck v0.8.2 and `go test -count=1 ./...` on the go container, then all pass.

## Spec Change Log

## Review Triage Log

## Design Notes

Hand-walking `yaml.Node` (instead of struct decoding with `KnownFields`) is chosen because yaml reports struct-decoding errors in one message and loses per-key lines; the walker checks kind, duplicate keys and unknown keys itself and reads scalars from `Node.Value`, so `state: ON` is never turned into a bool.

Compile order: inputs and latches first (a latch is a string item with its `values`), then derived states in dependency order (each added to the schema with its compiled `Kind`), then latch `when`s (schema: inputs, latches, `state_age`) and policies (inputs, latches, derived). Item path wording: `input "x"`, `derived "x"`, `latch "x", event "e"`, `latch "x", transition 2`, `output "x", policy "p"`, `top level`. An error with no line (unreadable path) prints as `path: message`.

## Verification

**Commands:**
- `ssh root@go 'cd /workspace/code && go mod tidy && gofmt -l . && go vet ./... && go test -count=1 ./...'` -- expected: no gofmt output, pass.
- `ssh root@go 'cd /workspace/code && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...'` -- expected: no findings.

## Review Triage Log (pass 1)

### 2026-10-18 — Review pass
- verdicts: about 37 findings from 4 layers — high 0, medium 2, low 10, false 2, maybe-false 0 (rest merged or rejected)
- findings:
  - `[medium]` `[patch]` (blind) `engine.References` parsed with the stock parser, so a variadic `any(a, b, c)` yielded no references and broke derived ordering — now parses with the CompileExpr options; test added.
  - `[medium]` `[patch]` (verification-gap, edge, blind) an item with an unknown key skipped all its other checks, contradicting "all errors at once" — unknown keys no longer mark the item bad; tests adapted.
  - `[low]` `[patch]` (edge) an empty configuration printed OK, and a dangling symlink in conf.d was skipped silently — both now errors.
  - `[low]` `[patch]` (verification-gap, blind) immutability tested only for inputs; panic test could not detect a panic — TestImmutableNested added, panic test asserts no "internal error".
  - `[low]` `[patch]` (blind) docs silent on case-sensitive ON/OFF — added.
  - `[false]` `[reject]` (edge) `check ""` yields a cryptic message — `arity` already refuses an empty argument with a usage error.
  - `[low]` `[reject]` (blind, edge) duplicate output topics, output topic equal to an input topic, unreferenced items, event-name regex, let-bound names, summary pluralisation, quiet flag, per-item recover, source-position approximations for block scalars, unused `zone`, deep-copy cost, shared `*Expr` — outside the intent or no named harm; `zone` is reserved for story 6.
  - `[false]` `[reject]` (verification-gap) usage text not updated — it already documents `check [path]`.

## Auto Run Result

Status: done

**Summary:** Added `rules.Load` (hand-walked strict YAML decoding with line numbers, conf.d merge, name and type checks, derived topological order and cycle detection, state_age scoping, function-name refusal, sun coordinates check) producing the immutable `engine.Compiled`, and wired `events2mqtt check [path]`.

**Files:** `code/internal/engine/{compiled,refs}.go`, `code/internal/rules/{load,build,errors}.go` and tests; `code/cmd/events2mqtt/main.go` and test; `code/internal/engine/expr_test.go`; `code/go.mod`, `go.sum`; `README.md`; `doc/configuration.md`.

**Review:** 5 patch groups applied (2 medium), rest rejected with reasons above, nothing deferred. Follow-up review recommended: false (2 medium patches, no high).

**Verification:** on the go container, gofmt -l empty, go vet pass, go test -count=1 ./... pass, staticcheck v0.8.2 clean.

**Residual risks:** `Load`'s `zone` is unused until story 6 (DST checks).
