# `rawgo-pwa` Performance & Resource Budgets

## 1. Benchmark Evidence (`darwin/amd64`, Intel Core i9-8950HK, Go `1.27.3`)

Command executed:
```bash
cd primitives/pwa
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```

Measured results:

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkManifestServe-12` | 447,648 | `2,380 ns/op` | `1,992 B/op` | `14 allocs/op` |
| `BenchmarkSWServe-12` | 420,552 | `2,970 ns/op` | `2,184 B/op` | `16 allocs/op` |
| `BenchmarkOutboxDeduplicate-12` | 69,037 | `16,093 ns/op` | `9,390 B/op` | `59 allocs/op` |
| `BenchmarkVAPIDSign-12` | 10,000 | `109,774 ns/op` | `10,646 B/op` | `130 allocs/op` |
| `BenchmarkWebPushEncrypt-12` | 7,312 | `169,667 ns/op` | `6,256 B/op` | `67 allocs/op` |

## 2. Memory & Storage Bounds

- **Pre-rendered Immutable Buffers**: Manifest JSON, `sw.js`, `recovery-sw.js`, `client.js`, `client.css`, `offline.html`, and PNG/SVG icons are rendered and hashed once during `NewEngine`, serving HTTP requests from in-memory byte slices with zero template re-compilation per request.
- **Browser Cache Budgets (`CacheBudget`)**:
  - `MaxTotalEntries`: default `200` entries across owned caches.
  - `MaxTotalBytes`: default `16 MiB` (`16,777,216` bytes).
  - `DefaultMaxResponseB`: default `512 KiB` per cached response.
  - `MaxConcurrentPrefetch`: default `4` concurrent fetches during precache installation.
- **Outbox Budgets (`OutboxConfig`)**:
  - `MaxPendingOperations`: default `50` queued operations in IndexedDB.
  - `MaxPayloadBytes`: default `64 KiB` per queued operation.
  - `MaxReceiptsRetained`: default `1,024` server-side idempotency receipts with automatic TTL pruning (`24h`).
- **Diagnostic Ring Buffer**: Server-side diagnostic ingestion (`POST /_pwa/diagnostics`) is capped at `4 KiB` per request body and retains a bounded ring buffer of `128` redacted events.
