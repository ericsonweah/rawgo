# `rawgo.local/primitives/queue`

Standalone, zero-dependency background job queue, retry worker pool, and periodic task scheduler primitive for Go.

## Capabilities

- **Durable & In-Memory Job Queue**: Atomic disk persistence (`StoragePath`) recovering interrupted `running` jobs on restart, plus in-memory operation.
- **Retries, Deduplication & Capacity Bounds**: Configurable `MaxAttempts`, linear/exponential backoff, dead-letter `StatusFailed` state, `DedupKey` idempotency, and `MaxPending` backpressure (`ErrQueueCapacityExceeded`).
- **Periodic Scheduler**: `Scheduler` with interval calculation, `SkipIfRunning` overlap protection, panic recovery, and graceful shutdown.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
