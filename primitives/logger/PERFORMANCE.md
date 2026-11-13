# Performance Evidence & Benchmarks — `github.com/ericsonweah/rawgo/primitives/logger`

## 1. Environment & Methodology

- **Source State**: `github.com/ericsonweah/rawgo/primitives/logger` (`v0.1.0` candidate)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Host OS & Kernel**: `Darwin 24.6.0 x86_64` (macOS, local APFS)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Command**:
  ```sh
  cd primitives/logger
  GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=BenchmarkCompare -benchmem -benchtime=200ms ./...
  GOWORK=off GOPROXY=off GOSUMDB=off go test -v -run=TestPerformanceLatencyDistributionAndCompletionTiming ./...
  ```

## 2. Optimization Record (Baseline vs. Pooled Frame Reuse & Fast ASCII Matching)

Before optimizing `Handler.Handle` and `Redactor.matchRule`, every `Handle` call allocated a new `[]groupFrame` slice, a new root `[]slog.Attr` slice, and lowercase string copies (`strings.ToLower`) for every key and message. By pooling `[]groupFrame` capacity inside `pooledFormatter`, precomputing `groupsPath` on `WithGroup`, and avoiding allocations in `toLowerFast` / `containsFoldBearer` when keys are already lowercase ASCII:

| Workload | Initial Baseline (`task-113`) | Optimized Implementation (`task-133`) | Improvement |
| :--- | :--- | :--- | :--- |
| `TypedAttrs_RawGoLogger_NoRedact` | `3,706 ns/op`, `544 B/op`, `2 allocs/op` | **`2,263 ns/op`**, **`0 B/op`**, **`0 allocs/op`** | **1.64× faster, 0 allocs/op** |
| `TypedAttrs_RawGoLogger_WithRedact` | `5,562 ns/op`, `649 B/op`, `3 allocs/op` | **`5,491 ns/op`**, **`0 B/op`**, **`0 allocs/op`** | **100% heap alloc elimination (0 allocs/op)** |
| `TypedAttrs_RawGoLogger_Text` | `4,184 ns/op`, `488 B/op`, `3 allocs/op` | **`2,874 ns/op`**, **`0 B/op`**, **`0 allocs/op`** | **1.46× faster, 0 allocs/op** |
| `PreboundAndGroups_RawGoLogger` | `4,522 ns/op`, `993 B/op`, `7 allocs/op` | **`2,395 ns/op`**, **`192 B/op`**, **`3 allocs/op`** | **1.89× faster, 80.7% fewer bytes/op** |
| `FanoutTwoSinks` | `5,426 ns/op`, `898 B/op`, `4 allocs/op` | **`3,857 ns/op`**, **`0 B/op`**, **`0 allocs/op`** | **1.41× faster, 0 allocs/op** |
| `ConcurrentProducers_Sync` | `905.1 ns/op`, `450 B/op`, `2 allocs/op` | **`655.6 ns/op`**, **`0 B/op`**, **`0 allocs/op`** | **1.38× faster, 0 allocs/op** |
| `SyncFile` | `20,442 ns/op`, `449 B/op`, `2 allocs/op` | **`10,466 ns/op`**, **`0 B/op`**, **`0 allocs/op`** | **1.95× faster, 0 allocs/op** |
| `AsyncBufferedFile` | `7,587 ns/op`, `644 B/op`, `3 allocs/op` | **`1,957 ns/op`**, **`197 B/op`**, **`1 allocs/op`** | **3.88× faster, 1 alloc/op** |

## 3. Comparative Benchmark Matrix (Native `log/slog` vs. `rawgo-logger`)

| Benchmark (`-12`) | Throughput (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Destination & Policy |
| :--- | :--- | :--- | :--- | :--- |
| `BenchmarkCompare_DisabledCall_NativeJSON-12` | `113.3 ns/op` | `96 B/op` | `2 allocs/op` | `io.Discard`, `DebugContext` variadic `Attr` boxing at `LevelInfo` |
| `BenchmarkCompare_DisabledCall_RawGoLogger-12` | `108.1 ns/op` | `96 B/op` | `2 allocs/op` | `io.Discard`, `DebugContext` variadic `Attr` boxing at `LevelInfo` |
| `BenchmarkCompare_TypedAttrs_NativeJSON-12` | `1,487 ns/op` | `0 B/op` | `0 allocs/op` | `io.Discard`, 4 typed `slog.Attr`s, no redaction |
| `BenchmarkCompare_TypedAttrs_RawGoLogger_NoRedact-12` | `2,263 ns/op` | `0 B/op` | `0 allocs/op` | `io.Discard`, 4 typed `slog.Attr`s, value sanitization active |
| `BenchmarkCompare_TypedAttrs_RawGoLogger_WithRedact-12` | `5,491 ns/op` | `0 B/op` | `0 allocs/op` | `io.Discard`, 5 typed `slog.Attr`s (`password` redacted + regex value scrubbers) |
| `BenchmarkCompare_TypedAttrs_NativeText-12` | `2,147 ns/op` | `0 B/op` | `0 allocs/op` | `io.Discard`, 2 typed `slog.Attr`s, text format |
| `BenchmarkCompare_TypedAttrs_RawGoLogger_Text-12` | `2,874 ns/op` | `0 B/op` | `0 allocs/op` | `io.Discard`, 2 typed `slog.Attr`s, text format + full redaction |
| `BenchmarkCompare_PreboundAndGroups_NativeJSON-12` | `1,217 ns/op` | `0 B/op` | `0 allocs/op` | `io.Discard`, `WithGroup("http")` + prebound attrs |
| `BenchmarkCompare_PreboundAndGroups_RawGoLogger-12` | `2,395 ns/op` | `192 B/op` | `3 allocs/op` | `io.Discard`, `WithGroup("http")` + prebound redacted attrs |
| `BenchmarkCompare_FanoutTwoSinks-12` | `3,857 ns/op` | `0 B/op` | `0 allocs/op` | `MultiHandler` fan-out across JSON + Text handlers |
| `BenchmarkCompare_ConcurrentProducers_Sync-12` | `655.6 ns/op` | `0 B/op` | `0 allocs/op` | 12 goroutines -> synchronous `managedSink` (`io.Discard`) |
| `BenchmarkCompare_ConcurrentProducers_AsyncBuffered-12` | `542.0 ns/op` | `153 B/op` | `2 allocs/op` | 12 goroutines -> bounded async ring queue (`16 KiB` batch buffer) |
| `BenchmarkCompare_SyncFile-12` | `10,466 ns/op` | `0 B/op` | `0 allocs/op` | Synchronous `RotatingFileSink` on local APFS |
| `BenchmarkCompare_AsyncBufferedFile-12` | `1,957 ns/op` | `197 B/op` | `1 allocs/op` | Async `RotatingFileSink` with `32 KiB` batch buffer (**5.35× faster than sync file**) |
| `BenchmarkCompare_SlowWriterSaturation_DropNewest-12` | `1,909 ns/op` | `135 B/op` | `2 allocs/op` | Slow writer (`50µs`/write) under saturation with `OverflowDropNewest` |

## 4. Caller Enqueue Latency vs. Durable Completion Time (`TestPerformanceLatencyDistributionAndCompletionTiming`)

Measured across `1,000` redacted JSON records written to a disk-backed `RotatingFileSink` on Darwin APFS (`AsyncConfig{Enabled: true, BatchBufferBytes: 16384}`):
- **Caller Enqueue Tail Latency**: `p50 = 48.74 µs`, `p95 = 84.74 µs`, `p99 = 124.22 µs` (total enqueue time for 1,000 records: `52.63 ms`).
- **Queue Drain + `fsync` (`F_FULLFSYNC` on Darwin APFS)**: `3.78 ms`.
- **Total End-to-End Durable Completion (`SyncedRecords == 1000`)**: `56.41 ms` (`114,789` bytes synced).
