# Stack and Implementation Decisions

Pinned versions and the binding implementation rules live in `ARCHITECTURE-SPINE.md` (Stack table and AD-1 to AD-18). This file keeps the stack-level choices.

- **Language:** Go. `go.mod` declares `go 1.26.0`, which the dependencies require (paho v1.5.1 needs at least 1.24). It also brings safe `timer.Reset` on an expired timer and container-aware `GOMAXPROCS`.
- **Expression language:** `github.com/expr-lang/expr`, whose syntax is the one used in the examples. CEL was considered and set aside. The required properties are:
  - typing;
  - compilation at load time;
  - custom functions;
  - operator overloading, used by `since` comparisons to report their deadline.
- **MQTT client:** `github.com/eclipse/paho.mqtt.golang` (MQTT 3.1.1), as in mqtt2bdd.
- **YAML:** `go.yaml.in/yaml/v3`, the maintained successor of `gopkg.in/yaml.v3`, with strict decoding and line numbers.
- **Sunrise and sunset:** `github.com/nathan-osman/go-sunrise`, computed locally from the coordinates set in environment variables and fed into the same deadline mechanism.
- **Clock:** functions never call `time.Now()`. Time comes through a `Clock` interface, which is what lets scenarios run under a simulated clock. The binary uses the real clock.
- **Time handling:** the engine uses computed deadlines rather than a periodic tick. There is no periodic safety tick: a function that fails to report its deadline is a bug, and scenarios must catch it.
- **No dependency graph:** every output is recomputed on every event. This is cheap at home scale and keeps `explain` consistent.
- **No Starlark:** YAML plus an expression language covers the needs. Starlark (`go.starlark.net`) remains the fallback if expressions become too complex.
- **Delivery:** a static binary (`CGO_ENABLED=0`) with the time zone database embedded, released by a tag-triggered GitHub Actions workflow modelled on mqtt2bdd.
