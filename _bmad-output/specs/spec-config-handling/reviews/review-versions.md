# Review — Stack versions and relied-on capabilities

- **Target:** `ARCHITECTURE-SPINE.md` (Stack table, AD-4, AD-5, AD-6, AD-10, AD-11, AD-15)
- **Date:** 2026-10-18
- **Method:** Go module proxy (`/@latest`, `/@v/<ver>.zip`), `go.dev/dl` JSON, GitHub API, module sources read from the module cache, and throw-away probe programs compiled and run with Go 1.27.2 (linux/arm64) in a scratch directory. Nothing in the repository was changed apart from this file.

## Verdict

**Pass with one blocking fix and four clarifications.** Every pinned version is the current latest release, and every named technology exists and fits. The one hard error is the `go 1.23` directive: `paho.mqtt.golang` v1.5.1 requires `go 1.24.0`, so the declared floor cannot be honored. Several capability claims hold only with an implementation detail the spine leaves unstated (AD-5 enforcement, AD-4 context plumbing, AD-6 strict decoding through `yaml.Node`, and AD-10 paho threading).

## 1. Version check

| Name | Spine | Latest (proxy / go.dev) | Released | Status |
| --- | --- | --- | --- | --- |
| Go toolchain | 1.27.2 | go1.27.2 (stable; 1.26.9 also supported) | 2026-10-02 (1.27.0: 2026-08-18) | Current |
| `go.mod` directive | `go 1.23` | n/a | n/a | **Wrong: must be at least `go 1.24.0`** (see F-1) |
| `github.com/expr-lang/expr` | v1.17.8 | v1.17.8 (no v2 module) | 2026-02-14 | Current |
| `github.com/eclipse/paho.mqtt.golang` | v1.5.1 | v1.5.1 | 2025-09-16 | Current. Repository moved to `github.com/eclipse-paho/paho.mqtt.golang`; the module path is unchanged. Commits as recent as 2026-09-29 are not yet released. |
| `go.yaml.in/yaml/v3` | v3.0.5 | v3.0.5 (`go.yaml.in/yaml/v4` is at v4.0.0-rc.6) | 2026-07-26 | Current; v3 is the right choice until v4 is final |
| `github.com/nathan-osman/go-sunrise` | v1.1.0 | v1.1.0 | 2022-08-28 | Latest, but dormant (see F-6) |
| staticcheck | v0.8.2 (2026.2.2) | v0.8.2 = tag 2026.2.2 | 2026-10-12 | Current. Ran clean under Go 1.27.2. |

Transitive dependencies pulled in by paho: `golang.org/x/net v0.44.0`, `golang.org/x/sync v0.17.0` (both `go 1.24.0`), `github.com/gorilla/websocket v1.5.3`.

## 2. Findings

### F-1 [BLOCKING] — `go 1.23` cannot be declared

- **Evidence:** `go mod tidy` on a module declaring `go 1.23` that imports the four libraries rewrote the directive to `go 1.24.0`. `paho.mqtt.golang@v1.5.1/go.mod`, `x/net@v0.44.0` and `x/sync@v0.17.0` all declare `go 1.24.0`.
- **Side effect:** the `go` directive selects the default GODEBUG set. A binary built by Go 1.27.2 with `go 1.24.0` embeds `DefaultGODEBUG=containermaxprocs=0,updatemaxprocs=0,decoratemappings=0,…`. That turns off the Go 1.25+ container-aware GOMAXPROCS, which matters on a Proxmox LXC with a CPU limit.
- **Fix:** set the directive to a supported release, e.g. `go 1.26.0` (the oldest still supported) or `go 1.27.0`, and update `stack.md`, which says "`go 1.23` or later". The `timer.Reset` reason for the floor still holds for anything ≥ 1.23 (see F-7).

### F-2 [CLARIFY] — AD-5: expr's type checker does not refuse "any other use" of `Elapsed`

Confirmed with probes on v1.17.8:

- `expr.Operator("<", "fnA", "fnB")` accepts several overload functions and picks one by operand types, so both `Elapsed < Duration` and `Duration < Elapsed` work. The overloads can be `expr.Function` entries with typed signatures (`new(func(Elapsed, time.Duration) bool)`) or **methods on the env struct**.
- The checker refuses `Elapsed < 10`, `Elapsed + Duration`, `Elapsed * 2`, a non-bool second argument to `since`, and (with `AsBool`) a bare `since(...)` as the result.
- The checker **accepts** several uses AD-5 must reject: `since(a) == since(a)` (struct type), `[since(a)]`, `let x = since(a); x < d`, and `string(since(a))`. If `Elapsed` is a named `time.Duration` instead of a struct, then `==`, `+`, `*` and the *non-overloaded* operators are refused (mismatched types), but array, `let` and `string()` still compile.
- **Feasible enforcement (verified):** after `expr.Compile`, walk `program.Node()` with `ast.Walk`. Overloaded comparisons appear as `*ast.CallNode` naming the overload function. Mark their direct arguments as allowed, then reject any node whose `Type()` is `Elapsed` and is not marked. This caught every bad case above. Positions are available via `node.Location()` for the `file:line` message.
- **Fix:** state in AD-5 that the restriction is enforced by a post-compile AST check in `rules` (plus `AsBool`), not by expr typing alone. Decide whether `let` bindings of `since()` are allowed; the simple guard rejects them. Prefer `type Elapsed time.Duration` or a struct with no exported fields, and declare the four operators for both operand orders. Each overload function must branch on argument order: in one probe a single function registered for both orders received `(Duration, Elapsed)` and panicked on a type assertion.

### F-3 [CLARIFY] — AD-4: how the per-call context reaches the functions

- `expr.Function` closures do **not** receive the env. A closure can only reach a per-`Step` context through captured shared state, such as a package variable, or by recompiling every Step. The first breaks AD-1 purity and concurrent `explain`/tests; the second wastes work.
- **Verified pattern:** make the time functions and the comparison overloads **methods on the env struct**, with the context as an unexported or `expr:"-"` field (`type Env struct{ c *evalCtx `expr:"-"`; … }`). Compile once against `Env{}` and `expr.Run(program, Env{c: ctx, …})` per Step. The methods see the per-run pointer, `Report` gets called, and a short-circuited operand never calls it (the probe confirmed `a || b` skipped `b`'s report).
- `time.Duration` values work natively: the built-in `duration("10m")` and env fields of type `time.Duration` are usable, and typed `expr.Function` signatures with `time.Duration` parameters type-check.
- **Fix:** have AD-4 name "env methods with a per-run env value" as the mechanism. Also: expr's `Operator` names must resolve to env methods or `expr.Function`s, which is true for both.

### F-4 [CLARIFY] — AD-6: strict decoding and `file:line`

- `yaml.NewDecoder(r).KnownFields(true)` rejects unknown keys and reports **all** type errors in one `*yaml.TypeError` (`line 4: field typo not found in type main.Input`, `line 7: cannot unmarshal !!seq into string`). This supports "report all errors".
- `yaml.Node` carries `Line` and `Column` for every key and value (verified).
- **Pitfall (verified):** `node.Decode(&v)` **ignores KnownFields**. It reported the type error but silently accepted the unknown key `typo`. Merging `conf.d/` files at the node level and then decoding the node therefore loses strictness.
- Errors carry no file name or item path. `rules` must prefix the file and map the line to the item path itself.
- **Fix:** have AD-6 say: decode each file with a strict `Decoder` (for unknown keys) **and** into a `yaml.Node` (for positions and for duplicate and redefinition checks across `conf.d/`), or do the unknown-key check by walking the node against the schema. Never rely on `Node.Decode` for strictness.

### F-5 [CLARIFY] — AD-10 and AD-2: paho threading, reconnect and ordering (v1.5.1 source)

- Defaults: `AutoReconnect: true`, `CleanSession: true`, `Order: true`, `ResumeSubs: false`, `ConnectRetry: false`, `KeepAlive: 30`, `MaxReconnectInterval: 10m`.
- `OnConnect` runs on **initial connect and every automatic reconnect**, each time in its own goroutine (`go c.options.OnConnect(c)`); so do `OnConnectionLost` and the notification handler.
- With `CleanSession: true` the broker drops subscriptions on disconnect, so every connect needs a resubscribe. Paho keeps the client-side routes, but the broker does not. The paho docs advise subscribing in `OnConnect`, especially with `ConnectRetry`.
- With `Order: true`, message handlers run **sequentially on paho's router goroutine**, in order within a QoS level. The docs warn that "handlers must not block". If the handler blocks on a full loop channel while the loop waits on a QoS-1 publish token whose PUBACK cannot be processed, the system deadlocks.
- `ConnectRetry: false` means the first `Connect()` fails outright if the broker is down at startup. AD-10 does not say whether that is a refusal or a retry.
- **Gap:** AD-10 says the on-connect callback "only enqueues a reconnect trigger", yet subscribing must happen before the trigger is processed. If the loop subscribes, the callback does more than enqueue. If the callback subscribes (blocking on the token inside its own goroutine, which is safe), say so. Also, messages (router goroutine) and the reconnect trigger (OnConnect goroutine) reach the loop by different goroutines, so their relative order is not guaranteed. Retained messages delivered right after the resubscribe can arrive before or after the trigger.
- **Fix:**
  - Have AD-10 state that the `mqtt` adapter subscribes inside `OnConnect` (waiting on the token with a timeout), then enqueues the trigger.
  - Feed messages and triggers into one buffered channel, or accept and document that a message may precede its trigger. This is harmless because the trigger republishes everything anyway.
  - Keep `Order: true`, and never block the loop on publish tokens indefinitely (`WaitTimeout`, or QoS 0).
  - Set `ConnectRetry: true` or decide startup behavior explicitly.
  - Set `CleanSession` explicitly.

### F-6 [MINOR] — go-sunrise: acceptable, but dormant

- Last commit and release: 2022-08-28 (v1.1.0); 177 stars, 4 open issues, not archived, `go 1.13`, no dependencies. It is a small pure-math NOAA-style algorithm, so being dormant is low-risk.
- API: `SunriseSunset(lat, lon, year, month, day)` returns UTC `time.Time`; `TimeOfElevation` exists for civil twilight. Paris 2026-10-18 gave 08:14:58 and 18:56:16 CEST, which is plausible.
- **Pitfall (verified):** in polar day or night it returns **zero `time.Time` values**. The calendar day is the one the caller passes, so the engine must pass the *local* date in the configured zone.
- The alternatives are no better maintained: `sixdouglas/suncalc` (untagged pseudo-version, 2025-01) and `kelvins/sunrisesunset` (2023).
- **Fix:** keep it, and say in the engine notes how zero results are handled (unknown, and no deadline reported) and which date is passed.

### F-7 [OK] — Go 1.27.2: `time/tzdata` and timers

- A blank `import _ "time/tzdata"` builds and makes `time.LoadLocation("Europe/Paris")` work with no system zoneinfo, which fits Alpine without `tzdata`. It adds about 450 KB to the binary. AD-11's refusal when no zone is configured has to be implemented by the program (checking `TZ` and `/etc/localtime`); `time.Local` silently falls back to UTC.
- Timer: with a directive ≥ 1.23, `cap(t.C) == 0` and `Reset` after an unread expiry leaves no stale value (verified). This holds for the `go 1.24`+ directive required by F-1. It applies to the real `Clock` only; the forged clock defines its own semantics.

### F-8 [OK] — staticcheck v0.8.2

2026.2.2 was released 2026-10-12. Built with Go 1.27.2, it ran clean on the probe module. It is only six days old; pinning it in `release.yml` via `go run honnef.co/go/tools/cmd/staticcheck@v0.8.2` (or `go tool` with a `tool` directive in `go.mod`, available from Go 1.24) is fine.

## 3. Suggested Stack table

| Name | Version |
| --- | --- |
| Go (toolchain) | 1.27.2 |
| `go.mod` directive | `go 1.26.0` (minimum possible: `go 1.24.0`, imposed by paho) |
| `github.com/expr-lang/expr` | v1.17.8 |
| `github.com/eclipse/paho.mqtt.golang` | v1.5.1 (MQTT 3.1.1; repository now `eclipse-paho/…`, same module path) |
| `go.yaml.in/yaml/v3` | v3.0.5 |
| `github.com/nathan-osman/go-sunrise` | v1.1.0 (dormant since 2022; pure math) |
| staticcheck | v0.8.2 (2026.2.2) |

## 4. Not verified

- Behavior against a live Mosquitto (reconnect timing, retained redelivery); the findings come from reading paho's source and docs, not from a broker run.
- expr evaluation performance, and the exact error text and position for the custom AST guard in a real `rules` package.
- Alpine "latest" image contents (whether `tzdata` is present).
