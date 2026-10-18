# Adversarial review: AD-9 Snapshot boundary and AD-14 `given`

Scope: the new `engine.Snapshot` / `Export` / `Restore` contract (AD-9), its seams with `internal/store`, `internal/service`, `internal/scenario` and status/explain (AD-12), and the `given` mapping (AD-14).

Units used to construct clashes:
- **S4**: engine `Step`/`Export`/`Restore` + scenario runner.
- **S7**: `internal/store` DTO + status/explain.
- **S8**: service loop (restore, save, Reconnect).

Verdict: **sound in shape, five holes at the seams.** None needs a new decision; each closes with one rule sentence.

## F1 — `SinceKey.Value any` has no canonical encoding in the DTO (high)

JSON object keys are strings, so S7 must flatten `SinceKey{Name, Value}`. A natural S7 choice is `"name=value"` or `{"name":{"true":t}}`. On decode, `"true"` is ambiguous: bool `true`, or the declared string value `"true"` (AD-5 allows strings from `values`, and nothing forbids `"true"` there). S7 decodes it to string, S4 looks up `SinceKey{"x", true}` (bool) and gets a miss: `since()` becomes infinite after every restart. Both obey AD-9 to the letter. Also, `Value any` holding a non-comparable type (e.g. a slice from a sloppy decoder) panics at map insert at runtime, not at compile time.

**Fix:** "The DTO stores `since` as a JSON array of `{name, value, at}` objects where `value` keeps its JSON type (boolean or string); `SinceKey.Value` is only ever a Go `bool` or `string`, and `Restore` drops, with a warning, a key whose value type does not match the item's declared type."

## F2 — Never-seen inputs: omit or `nil`? (high)

AD-7 makes a never-seen input `nil`. AD-9 says the file holds "for every input ... its value and `changed_at`" and lists the allowed values as `bool`, `float64` or `string` — `nil` is not one. S4 `Export` may emit `Entry{nil, zero}` (every input), S7 writes `null` / `"0001-01-01T00:00:00Z"`, and S4 `Restore` then treats `nil` as a "changed input type" and drops it with a warning. S8 saves after any drop (AD-9), so every restart logs a spurious warning and rewrites the file. Alternatively S7 skips nil and S4 golden test expects it: golden mismatch.

**Fix:** "`Export` omits every item whose value is `nil`; an absent entry restores as `nil` without a warning, and `Entry.Value` is never `nil`."

## F3 — Number decoding (medium)

"Values are `float64`" is stated for the Snapshot, but nothing forbids S7 from decoding with `UseNumber` (giving `json.Number`) or an integer-typed DTO field, and nothing says what `Restore` does with an `int` from a scenario `given` written as `21` (YAML decodes to `int`). S4's type check rejects `int` as "changed input type" and silently drops a fixture's given value.

**Fix:** "Callers convert numbers to `float64` before building a Snapshot (the scenario runner converts YAML integers, `store` decodes without `UseNumber`); `Restore` treats any other numeric Go type as a programming error, not a pruned entry."

## F4 — Instants: zone and monotonic reading (medium)

`time.Time` decoded from RFC 3339 carries a fixed-offset `Location`, not the configured zone; instants from the forged/real clock carry the zone (and a monotonic reading for the real clock). S4's round-trip test (`Restore(Export(s)) == s` with deep-equal, consistent with AD-2's deep-equal habit) fails, and calendar functions (`time_between`, day boundaries) that call `.Hour()` on a restored instant without `.In(zone)` compute in the wrong offset around DST. S7 may write UTC (log timestamps are UTC per AD-11) while S12 formatting expects zone offsets.

**Fix:** "`Restore` converts every instant with `.In(compiled zone)`, `Export` strips the monotonic reading (`Round(0)`), the DTO writes RFC 3339 in the configured zone, and instants are compared with `Equal`, never `==` or deep-equal."

## F5 — Output last-publication instant and other non-persisted fields (medium)

AD-8 gives each output "the instant of its last publication", but `Entry` has only `Value` and `ChangedAt`. S4 must restore it as something; S8 relies on Reconnect publishing everything anyway. If any future rule (rate limiting, re-assertion dedupe "once per report") reads it, S4 may restore it as `ChangedAt` while S8's tests assume zero. Same for the "observed reported in this Step" flag. The spine never says which `State` fields are deliberately transient, so the S4 round-trip test cannot be written unambiguously.

**Fix:** "Only the fields listed in `Snapshot` persist; the last-publication instant and every per-Step flag restore as zero values, and the round-trip test compares `Export(Restore(snap))` to `snap`, not `State` to `State`."

## Notes (not holes)

- Latch `state_age` is `now - ChangedAt` and same-value transitions move `ChangedAt` (AD-3), so persisting `ChangedAt` suffices.
- AD-14 `{value, since}` seeding `Since` of "every other value tracked" is consistent with AD-5 ("since it last stopped equalling"). It should say that a `Since` key whose name is a derived state is valid in `given` and that `Restore` prunes keys not used by the configuration, without a warning for scenario input — otherwise S4's runner and S4's Restore may disagree on whether seeding an unused pair is a fixture error. Low severity.
