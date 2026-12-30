# Expressions

Derived states, latch `when` conditions and output policy `when` conditions are written in a small expression language (based on [expr](https://expr-lang.org/)). An expression is compiled once, when the rules are loaded; an expression that does not compile refuses the start of the service.

## What an expression can read

- Inputs, derived states and latches, by name. A name is a bool, a number or a string, as declared.
- In a latch `when` only, `state_age`: the time since the latch's last transition, comparable with a `duration(...)`.
- Literals (`true`, `7`, `"heat"`, `["low", "high"]`), the operators `not` (`!`), `and` (`&&`), `or` (`||`), `==`, `!=`, `<`, `<=`, `>`, `>=`, `in`, `not in`, the ternary `?:`, the arithmetic operators below, and the functions below. No other function exists.

## Arithmetic

`+`, `-`, `*` and `/` compute with numbers, with the usual precedence and parentheses:

```yaml
derived:
  living_room_temp: (thermo_1 + thermo_2) / 2
  too_cold: living_room_temp < 18.5 - 1
```

A division by zero gives an infinite or undefined number: a [value output](configuration.md#value-outputs) does not publish it. Arithmetic on an input that never reported cannot be answered: it is logged, a derived state is then `nil` and a condition does not match.

## Functions

| Function | Result |
|---|---|
| `any(a, b, ...)` | `true` if at least one boolean argument is true. |
| `all(a, b, ...)` | `true` if every boolean argument is true. |
| `duration("30m")` | A duration, in Go syntax (`90s`, `1h30m`, `-20m`). The argument must be a literal. |
| `since(name, value)` | How long `name` has not equalled `value`. See below. |
| `time_between("23:00", "06:00")` | `true` while the local time of day is in the range, start included and end excluded. A range may cross midnight. Both arguments must be two-digit `HH:MM` literals and must differ. |
| `sun_below_horizon(offset)` | `true` while the sun is below the horizon at the configured coordinates. The optional `offset` is a duration literal shorter than 24h, added to every sunrise and sunset: `"-20m"` makes the night start 20 minutes before sunset and end 20 minutes before sunrise. In a polar day or night there is no transition. Needs `EVENTS2MQTT_LATITUDE` and `EVENTS2MQTT_LONGITUDE`. |

`time_between` and `sun_below_horizon` read the time zone resolved from `EVENTS2MQTT_TIMEZONE` (see [settings.md](settings.md#time-zone)).

The time functions and the comparisons of `since(...)` also tell the engine when their result will change, so the rules are evaluated again at that instant without waiting for a message (see "Time deadlines" in configuration.md). `since(x, true) < duration("3m")` flips three minutes after `x` stopped being true; `<=` and `>` flip one nanosecond later. `time_between` flips at its bounds, in the zone, and `sun_below_horizon` at the next sunrise or sunset.

### `since(name, value)`

- `name` is the bare name of an input, derived state or latch; it cannot be an expression.
- `value` is a literal: `true` or `false` for a bool, or a string declared in the item's `values` for a string. A number is refused.
- The result is 0 while `name` equals `value`. Otherwise it is the time since `name` last stopped equalling `value`, or infinite if it never did (for example before the first message).
- The result can only be compared, with `<`, `<=`, `>` or `>=`, against a duration: `since(any_motion, true) < duration("30m")`. Any other use is refused at load.
- To measure several inputs together, declare a derived state (`any_motion: any(a, b, c)`) and write `since(any_motion, true)`.

## Inputs that never reported

An input that has not received a value yet is `nil`:

- `nil` is false in a boolean context: `pir_kitchen` is false, `not pir_kitchen` is true.
- `<`, `<=`, `>` and `>=` with `nil` are false.
- `==` and `!=` compare normally: `trv == "heat"` is false and `trv != "heat"` is true.
- `any(...)` is therefore true as soon as one operand is true, and `all(...)` stays false until every operand is true.
- `== nil` and `!= nil` test it explicitly: `trv == "heat" or trv == nil` treats a silent valve as requesting heat.

The other expr operators (`%`, `**` and so on) exist but are not part of the rule model. Arithmetic on `nil` cannot be answered: it is logged as an error (see Arithmetic).

## Refused at load

Each of these is reported with its position in the expression:

- an unknown name or function;
- a comparison between different types (`temp < "7"`, `temp == "7"`);
- a string compared with a value its `values` do not declare (`== "hot"` when the values are `[heat, idle]`);
- `any` or `all` with no argument or a non-boolean one;
- `duration`, `time_between` or `sun_below_horizon` with an argument that is not a valid literal;
- `since` outside the forms above.

Whether `sun_below_horizon` has coordinates, whether a derived state is part of a cycle, and `time_between` bounds that fall in a daylight saving time transition hour (for example `"02:30"` in Europe/Paris, a bound at `"03:00"` is fine) are checked when the whole configuration is loaded.
