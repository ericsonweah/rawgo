# Performance & Benchmark Report (`rawgo-session`)

## Environment

- **OS / Architecture**: `darwin/amd64`
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3`

## Reproducible Benchmark Command

```sh
cd primitives/session
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem -benchtime=200ms ./...
```

## Observed Results

| Benchmark | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|
| `BenchmarkShardedMemorySessionLoadAndSave-12` | `611.3 ns/op` | `656 B/op` | `3 allocs/op` |
| `BenchmarkSessionExpirationAndCleanup_Memory-12` | `1,851 ns/op` | `1,384 B/op` | `8 allocs/op` |
| `BenchmarkSessionParallelSharedSession_Memory-12` | `2,607 ns/op` | `2,368 B/op` | `20 allocs/op` |
| `BenchmarkSessionParallelIndependentSessions_Memory-12` | `3,050 ns/op` | `2,369 B/op` | `20 allocs/op` |
| `BenchmarkSessionReadOnlyRequest_Memory-12` | `7,870 ns/op` | `2,368 B/op` | `20 allocs/op` |
| `BenchmarkSessionRegenerateAndCommit_Memory-12` | `14,172 ns/op` | `4,494 B/op` | `33 allocs/op` |
| `BenchmarkSessionCreateAndCommit_Memory-12` | `16,564 ns/op` | `4,250 B/op` | `29 allocs/op` |
| `BenchmarkSessionUpdateAndCommit_Memory-12` | `21,176 ns/op` | `5,232 B/op` | `42 allocs/op` |
| `BenchmarkSessionFileStore_ReadAndWrite-12` | `31,314 ns/op` | `3,744 B/op` | `29 allocs/op` |
| `BenchmarkSessionStatelessEncryptedCookie_RoundTrip-12` | `33,623 ns/op` | `6,355 B/op` | `32 allocs/op` |
| `BenchmarkSessionPayloadSizes/Small_128B-12` | `17,810 ns/op` | `5,232 B/op` | `42 allocs/op` |
| `BenchmarkSessionPayloadSizes/Medium_1KiB-12` | `16,216 ns/op` | `5,232 B/op` | `42 allocs/op` |
| `BenchmarkSessionPayloadSizes/Large_8KiB-12` | `19,737 ns/op` | `5,232 B/op` | `42 allocs/op` |

## Key Engineering Optimizations

1. **32-Shard Lock Partitioning**: `MemoryStore` hashes session IDs with inline FNV-1a across 32 independent `sync.RWMutex` shards, sustaining `~611 ns/op` (`3 allocs/op`) under 12-way parallel load.
2. **Untouched Anonymous Session Elision**: Anonymous requests that do not write to the session (`!s.dirty && s.isNew`) allocate zero store entries and emit zero `Set-Cookie` headers on `Commit`.
3. **Configurable `TouchInterval`**: When `Options.TouchInterval` is set (e.g., `1 * time.Minute`), read-only requests on existing sessions skip redundant store writes and `Set-Cookie` emissions unless `now.Sub(prevActive) >= TouchInterval` or key rotation re-signing is needed.
4. **Disk-Stat Coherent L1 Cache in `FileStore`**: `FileStore.Load` verifies the file's `ModTime().UnixNano()` via `os.Stat` and serves directly from the 32-shard in-memory L1 cache when unchanged, avoiding disk reads and JSON unmarshaling on hot paths while guaranteeing multi-process invalidation and update visibility.
