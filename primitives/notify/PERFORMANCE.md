# Performance Report — `github.com/ericsonweah/rawgo/primitives/notify` (`v0.2.0`)

## Environment

- **OS / Arch**: `darwin/amd64` (macOS 24.6.0, `x86_64`)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Reproducible Command**:
  ```sh
  cd primitives/notify && GOWORK=off GOPROXY=off go test -bench=. -benchmem -run='^$' ./...
  ```

## Baseline (`v0.1.0`) vs. Hardened (`v0.2.0`) Results

| Benchmark | Pre-Optimization (`v0.1.0`) | Hardened (`v0.2.0`, Initial) | Hardened (`v0.2.0`, Optimized) | Improvement |
| --- | --- | --- | --- | --- |
| `BenchmarkSingleRecipientSync-12` (Preset ID) | `2,698 ns/op`, `3,202 B/op`, `11 allocs/op` | `3,320 ns/op`, `924 B/op`, `12 allocs/op` | **`2,256 ns/op`, `600 B/op`, `6 allocs/op`** | **1.20x faster**, **81% fewer bytes**, **45% fewer allocs** |
| `BenchmarkSingleRecipientSync-12` (Auto ID vs `v0.1.0` `rand.Read`) | `7,882 ns/op`, `3,308 B/op`, `12 allocs/op` | `3,320 ns/op`, `924 B/op`, `12 allocs/op` | **`2,256 ns/op`, `600 B/op`, `6 allocs/op`** | **3.49x faster**, **82% fewer bytes**, **50% fewer allocs** |
| `BenchmarkPreferenceAndQuietHoursEvaluation-12` (`Plan` w/ NY TZ) | N/A | `49,973 ns/op`, `10,536 B/op`, `27 allocs/op` | **`2,339 ns/op`, `1,896 B/op`, `13 allocs/op`** | **21.3x faster**, **82% fewer bytes** |
| `BenchmarkBoundedBatchFanOut16-12` (16 recipients) | N/A | `52,401 ns/op`, `17,922 B/op`, `201 allocs/op` | **`40,193 ns/op`, `12,807 B/op`, `121 allocs/op`** | **1.30x faster** (~`2,512 ns` / recipient) |
| `BenchmarkSlowAndFailingHandlersFallback-12` | N/A | `7,377 ns/op`, `2,317 B/op`, `31 allocs/op` | **`4,775 ns/op`, `1,674 B/op`, `20 allocs/op`** | **1.54x faster**, **35% fewer allocs** |

## Key Engineering Optimizations

1. **Lock-Free Atomic Registry Snapshot (`atomic.Pointer[registrySnapshot]`)**: Channel handlers, category policies, tenant policies, and resolvers are read via an atomic pointer load (`d.snap.Load()`) without acquiring `sync.RWMutex` or allocating a per-call channel map (`chMap`).
2. **Syscall-Free Monotonic IDs (`nextID`)**: Replaces per-notification `crypto/rand.Read` syscalls with a cryptographic random instance prefix generated once at `New` startup combined with an atomic `uint64` counter formatted via stack-buffered `strconv.AppendUint`.
3. **Cached IANA Time-Zone Locations (`loadCachedLocation`)**: Eliminates repeated `time.LoadLocation` filesystem/zip parsing during recipient-local quiet-hours evaluation (`21.3x` speedup on `BenchmarkPreferenceAndQuietHoursEvaluation`).
4. **Pooled Reentrancy Context (`reentrantCtxPool`) & Map Elision**: Eliminates `context.WithValue` heap allocations per handler attempt and elides duplicate-tracking maps on single-recipient requests.
5. **Bounded Inbox & History Ring Buffers**: Bounds `MaxInboxItems` (default `10,000`) and `HistoryLimit` (default `512`), eliminating the unbounded slice/map growth present in `v0.1.0`.
