# `rawgo-access` Performance & Benchmark Evidence

## 1. Benchmark Environment

- **OS / Architecture**: `darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```bash
  cd primitives/access
  GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
  ```

---

## 2. Observed Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkEvaluate_Allowed_Cached-12` | `844,483` | `1,290 ns/op` | `128 B/op` | `1 allocs/op` |
| `BenchmarkEvaluate_Allowed_Uncached_RBAC-12` | `443,218` | `2,385 ns/op` | `120 B/op` | `3 allocs/op` |
| `BenchmarkEvaluate_Denied_Uncached-12` | `547,374` | `2,590 ns/op` | `112 B/op` | `3 allocs/op` |
| `BenchmarkEvaluate_LargePolicyAndRoleSet-12` (100 roles + 50 ABAC rules) | `42,726` | `24,241 ns/op` | `4,912 B/op` | `14 allocs/op` |
| `BenchmarkEvaluate_ReBACHierarchy-12` (`folder` -> `folder` -> `document`) | `369,194` | `3,699 ns/op` | `304 B/op` | `12 allocs/op` |
| `BenchmarkEvaluate_ConcurrentParallel-12` (12 workers) | `2,946,914` | `405.3 ns/op` | `128 B/op` | `1 allocs/op` |
| `BenchmarkPolicyUpdateAndRevocation-12` (atomic CoW assign + revoke) | `120,748` | `9,762 ns/op` | `5,200 B/op` | `32 allocs/op` |

---

## 3. Architectural Optimizations

1. **Copy-on-Write `TenantSnapshot`s**: Readers acquire an immutable pointer from `MemoryStore.Snapshot` under a brief `RLock` and evaluate lock-free, while writers clone only the mutated tenant inside `MemoryStore.Update` and atomically bump `Epoch`.
2. **16-Shard Bounded Decision Cache (`decisionCache`)**: Uses FNV-1a sharding across 16 independent `sync.RWMutex` shards to eliminate lock contention under parallel load (`405.3 ns/op`, `1 allocs/op` across 12 workers).
3. **Instant Epoch Invalidation**: Every cache key prefixes the store's monotonic `PolicyEpoch`. Any role, grant, tuple, or policy mutation increments `Epoch`, invalidating stale decisions immediately without waiting for TTL expiration.
