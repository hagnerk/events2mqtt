# Review — versions and reality check, delta: AD-9 Snapshot boundary and AD-14 `given`

Scope: only the change introducing `engine.Snapshot` / `Export` / `Restore`, the store-owned versioned DTO, and the scenario `given` mapping. No new library is introduced; the prior review (`review-versions.md`) still holds for the stack. Checks below rely on Go stdlib and yaml.v3 semantics as documented (Go 1.27 / go.yaml.in/yaml/v3 v3.0.5); not run against a probe this time.

**Verdict: PASS with concerns** — nothing is wrong with the boundary, but three stdlib/yaml behaviors must be pinned in the rule or the engine notes, or round-trips will silently diverge.

## Findings

### F-1 [MAJOR] — `SinceKey{Name string, Value any}`: key equality depends on the dynamic type
- It compiles (an interface field is comparable), and with `bool`/`float64`/`string` it never panics at runtime. But equality compares dynamic type *and* value: `SinceKey{"t", 21}` (int) and `SinceKey{"t", 21.0}` (float64) are different keys.
- `encoding/json` decoding into `any` yields `float64` (confirmed stdlib behavior), so the store path is safe. The scenario path is not: yaml.v3 decodes `21` into `any` as `int` (and large values as `int64`/`uint64`). A `given` built from raw YAML would seed a `Since` entry that `since()` never finds.
- NaN as a key is unreachable (NaN != NaN) and cannot be encoded by `encoding/json` anyway.
- **Fix:** state in AD-9 that `Restore` (the only validator) normalizes every numeric value to `float64` and rejects NaN/±Inf, and that AD-14's `given` mapping goes through it (it does, so putting the normalization in `Restore` covers both callers).

### F-2 [MAJOR] — NaN/±Inf make the whole save fail
- `json.Marshal` returns `UnsupportedValueError` for NaN and ±Inf floats. A single input carrying such a value (a numeric field parsed from a payload) would block every subsequent write, not just that entry.
- **Fix:** refuse non-finite numbers at message decode (or map them to "unknown"), and have the golden-file test include a float with a fraction and a large integer value.

### F-3 [MINOR] — `time.Time` JSON round-trip keeps the offset, not the zone
- `MarshalJSON` writes RFC 3339 with nanoseconds and the numeric offset; `UnmarshalJSON` restores a fixed-offset location (or `time.Local` only if the offset matches it), and the monotonic reading is dropped. `==` and map keys on `time.Time` therefore differ after a round-trip; `Equal`, `Before` and `Sub` are correct.
- **Fix:** have the engine compare instants only with `Equal/Before/After/Sub` and convert to the configured zone (`In(loc)`) before any calendar computation (day boundary, sunrise date — see prior F-6). Optionally store UTC in the DTO so the golden file is zone-independent.

### F-4 [MINOR] — `given` timestamps in YAML
- yaml.v3 only resolves an unquoted timestamp to `time.Time` reliably when the target type is `time.Time`; decoding into `any`/a generic map may keep a string, and a timestamp without an offset is read as UTC, not in `settings.timezone`.
- **Fix:** decode `at` and `since` into typed fields (or parse explicitly) and specify that offset-less values are interpreted in the fixture's `timezone`.

### Note [OK] — DTO shape
- `encoding/json` cannot marshal a map with a struct key (`SinceKey`) unless it implements `TextMarshaler`; having `store` own a DTO (e.g. a list of `{name, value, since}`) is therefore required, not just tidy. The spine already does this.

## Not verified
- yaml.v3 v3.0.5 exact behavior for `!!timestamp` into `interface{}` was not re-tested; the fix in F-4 makes it irrelevant.
