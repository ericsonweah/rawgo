# `rawgo-cache` Performance & Benchmarks

## Test Environment

- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical threads)
- **OS / Arch**: `darwin/amd64`
- **Toolchain**: Go `1.27` (`GOWORK=off GOPROXY=off GOTOOLCHAIN=local`)
- **Command**:
  ```sh
  cd primitives/cache && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench . -benchmem -benchtime=250ms -run=^$ ./...
  ```

---

## Measured Benchmark Results

| Benchmark | Pre-Upgrade Baseline | Upgraded `rawgo-cache` | Improvement / Notes |
| --- | --- | --- | --- |
| `BenchmarkCacheGetHitNonExpiring-12` | `186.8 ns/op`, `0 B/op`, `0 allocs` | **`75.67 ns/op`**, `0 B/op`, `0 allocs` | **2.47x faster** (skips `time.Now()`, single-pass hash+validate) |
| `BenchmarkCacheGetHit-12` (TTL active) | `186.8 ns/op`, `0 B/op`, `0 allocs` | **`186.3–195.8 ns/op`**, `0 B/op`, `0 allocs` | Zero-alloc L1 hit with nanosecond TTL check |
| `BenchmarkCacheParallelGetHit-12` | *(contended global `hits`)* | **`23.72 ns/op`** (`~42.1M ops/s`), `0 B/op`, `0 allocs` | 64 padded shards + per-shard `hits` + saturating `freq` |
| `BenchmarkCacheZipfHotKeyRemember-12` | *(global `flightMu`)* | **`78.95 ns/op`**, `0 B/op`, `0 allocs` | Skewed Zipf(`s=1.2`) hot-key read-through across 12 cores |
| `BenchmarkCacheParallelMixed80Read20Write-12` | — | **`199.6 ns/op`**, `27 B/op`, `0 allocs` | Contended 80% read / 20% write workload |
| `BenchmarkCacheSetEvictClockTinyLFU-12` | — | **`750.8 ns/op`**, `136 B/op`, `1 alloc` | Scan-resistant TinyLFU admission + intrusive ring eviction |
| `BenchmarkCacheBulkGetMany64-12` | `12,462 ns/op`, `68 allocs` (naive) | **`7,981 ns/op`** (`~124 ns/key`), `4 allocs` | **17x fewer allocs** via stack-allocated shard index list |
| `BenchmarkPooledRESPClientGet-12` | `860,584 ns/op`, `72,428 B/op`, `58 allocs` | **`96,480 ns/op`**, `184 B/op`, `13 allocs` | **8.9x faster**, **393x less memory** via 16-conn TCP pool |
| `BenchmarkFileBackendSetGet-12` | — | **`2,350 ns/op`**, `9 B/op`, `0 allocs` | Persistent CRC32 disk L2 (87.5% Get / 12.5% Set) |
| `BenchmarkCacheGzipEncryptedEnvelope-12` | — | **`27,187 ns/op`**, `4,251 B/op`, `28 allocs` | Pooled Gzip + key-bound AES-256-GCM L2 write |

---

## Key Hot-Path Optimizations

1. **64-Byte Cache-Line Padding (`cacheShard`, `tagShard`, `flightShard`)**: Prevents false sharing between adjacent shard mutexes and hit counters across CPU cores.
2. **Per-Shard Hit Counters + Saturating `entry.freq`**: Once a hot entry reaches `freq == 16`, `Get` and `Remember` perform a plain read (`Load()`) without executing `LOCK XADD` on `entry.freq` or `c.sketch`, keeping shared entries in MESI Shared state across all CPU cores.
3. **`int64` UnixNano Timestamps**: Replaces two 24-byte `time.Time` structs per entry (saving 32 bytes/entry and eliminating `*time.Location` GC pointer scans) and skips `time.Now()` completely on non-expiring entries.
4. **Stack-Indexed Bulk Operations**: `GetMany` and `DeleteMany` group up to 128 keys by shard using stack-local `[64]int` head and `[128]int` next-index arrays (`0` per-shard slice allocations), acquiring each shard lock at most once.
5. **Pooled `gzip.Writer` / `gzip.Reader` & Pooled `RESPClient`**: Reuses compression buffers via `sync.Pool` and maintains up to 16 persistent, `bufio`-framed TCP sockets in `RESPClient`.
