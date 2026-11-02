# `rawgo.local/primitives/event`

Standalone, zero-dependency priority-ordered synchronous and bounded asynchronous event bus primitive for Go with generic typed events, hierarchical wildcards, interceptor middleware, and a bounded flight recorder.

## Capabilities

- **Deterministic Priority Ordering**: Listeners run in descending `Priority` order (and registration order on ties) with panic recovery.
- **Hierarchical Wildcard Matching & Lifetime Control (`MatchesTopic`)**: Supports exact topic names, `*` / `**`, `prefix.*`, `*.suffix`, and multi-segment globs (`store.*.committed`, `ops.**`), plus `Once` listeners and `Subscription.Unsubscribe()`.
- **Type-Safe Generic Event API**: `SubscribeTyped[T]`, `PublishTyped[T]`, and `PublishStruct[T]` (`NamedEvent` interface).
- **Interceptor / Middleware Pipeline (`Bus.Use`)**: Wrap every event dispatch with cross-cutting tracing, metrics, filtering, or real-time broadcasting.
- **Bounded Flight Recorder & Dead-Letter Ring Buffer**: `Recent(limit)`, `RecentByPattern(pattern, limit)`, `DeadLetters()`, `Stats()` (`BusStats`), and `SetHistoryLimit(n)`.
- **Explicit Async Worker Lifecycle**: `StartAsyncWorkers`, `PublishAsync` with bounded queue backpressure (`ErrAsyncQueueFull`), and `ShutdownAsyncWorkers`.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
