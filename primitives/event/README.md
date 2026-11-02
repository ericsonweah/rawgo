# `rawgo.local/primitives/event`

Standalone, zero-dependency priority-ordered synchronous and bounded asynchronous event bus primitive for Go.

## Capabilities

- **Deterministic Priority Ordering**: Listeners run in descending `Priority` order (and registration order on ties).
- **Wildcard Matching & Lifetime Control**: Supports exact topic names, `prefix.*`, and `*`, plus `Once` listeners and `Subscription.Unsubscribe()`.
- **Explicit Async Worker Lifecycle**: `StartAsyncWorkers`, `PublishAsync` with bounded queue backpressure (`ErrAsyncQueueFull`), and `ShutdownAsyncWorkers`.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
