# Architecture Diagrams

The component and dependency diagrams are in `ARCHITECTURE-SPINE.md`. This file sketches the main loop.

## Reconciliation loop

```
wait (MQTT message, reconnect, or timer) -> Step -> publish, save, reset timer -> wait -> ...
```

```go
for {
    select {
    case msg := <-mqttCh:
        trigger = engine.Message(msg)
    case <-reconnectCh:
        trigger = engine.Reconnect()
    case <-timer.C:
        trigger = engine.Deadline()
    }

    next, result := engine.Step(compiled, state, clock.Now(), trigger)
    state = next                       // the loop is the only owner of state
    publish(result.Publications)       // dropped in dry-run or while disconnected
    if result.StateChanged && !dryRun {
        store.Save(state)
    }
    resetTimer(result.Deadline)
}
```

- `state` holds every input, latch and output value with the instant it last changed, plus the `since` instants. It is a value: `Step` returns a new one and never mutates its argument.
- `Step` runs in this order (spine AD-3):
  1. It expires latches.
  2. It applies the message.
  3. It evaluates derived states.
  4. For each output, it keeps the first policy that applies, then honors `min_on` and `min_off`.
  5. It computes the publications.
  6. It returns the nearest deadline reported during evaluation, which is always strictly in the future.
- `select` computes nothing. It wakes the loop on an MQTT message, a reconnect, or the timer.
