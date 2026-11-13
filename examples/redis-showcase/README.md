# RawGo Redis Standalone Showcase (`examples/redis-showcase`)

An ordinary Go `net/http` flash-sale inventory, atomic checkout, and fulfillment application built **exclusively** on Go's standard library and `github.com/ericsonweah/rawgo/primitives/redis` — with **zero** RawGo MVC or sibling primitive dependencies.

## Capabilities Demonstrated

1. **Explicit Pool Lifecycle**: `NewClient`, `Connect(ctx)`, `HealthCheck(ctx)`, and graceful `Shutdown(ctx)`.
2. **Sliding-Window HTTP Rate Limiting**: Atomic server-`TIME` Lua rate limiting (`AllowSlidingWindow`) setting `X-RateLimit-Limit`, `X-RateLimit-Remaining`, and `429 Too Many Requests`.
3. **Cache-Aside Catalog**: `RememberBytes` with TTL and automatic cache invalidation on writes.
4. **Optimistic Concurrency Checkout**: `RunTxWithRetry` (`WATCH` / `MULTI` / `EXEC`) preventing overselling across concurrent buyers.
5. **Redis Streams Consumer Group Worker**: `XAdd` order queuing + `NewStreamWorker` (`XREADGROUP` + `XAUTOCLAIM` + `XACK`) asynchronous fulfillment.
6. **Wire Pub/Sub Notifications**: Real-time order broadcast subscription via `NewPubSub`.
7. **Distributed Coordination Lock & Safe Scanning**: `TryLock` + `Unlock` mutual exclusion + `ScanIterator` in `/admin/reconcile`.
8. **Redacted Diagnostics & Percentiles**: `/metrics/redis` exposing `MetricsSnapshot` (`p50`/`p95`/`p99` latencies, pool hit/miss counts, stream stats) and `Options().RedactedURL()`.

## Run Self-Contained Demo or Tests

```bash
cd examples/redis-showcase
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run ./cmd/redis-showcase --demo
```

To connect against an external operational Redis 6.2+/7.x/8.x server:

```bash
GOWORK=off GOPROXY=off go run ./cmd/redis-showcase --redis-url="redis://127.0.0.1:6379/0" --http="127.0.0.1:8094"
```
