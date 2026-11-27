# `rawgo-reconcile` Performance & Benchmark Evidence

## Test Environment

- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **OS / Kernel**: macOS `darwin/amd64` (`Darwin Kernel Version 24.6.0: x86_64`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores / `-12`)
- **Memory**: 32 GB RAM
- **Command**:
  ```bash
  cd primitives/reconcile
  GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem ./...
  ```

---

## Executed Benchmark Results

| Benchmark | Workload & Key Distribution | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
| :--- | :--- | ---: | ---: | ---: | ---: |
| `BenchmarkTriggerIngestionHotKeyCoalescing-12` | Parallel (`b.RunParallel`) redundant triggers against 1 hot key (`prod/Service/hot-api`), coalesced in `readyQueue` | `1,599,768` | `712.3 ns/op` | `80 B/op` | `1 allocs/op` |
| `BenchmarkTriggerIngestionDistinctKeys-12` | Sequential trigger ingestion across 4,096 distinct pre-allocated keys | `1,732,567` | `600.3 ns/op` | `82 B/op` | `1 allocs/op` |
| `BenchmarkReconcileConvergenceSingleKey-12` | Full synchronous `ReconcileSync` cycle (enqueue -> worker dispatch -> `Converged` -> waiter wakeup) on 1 key (`MaxWorkers=4`) | `220,321` | `5,296 ns/op` | `1,048 B/op` | `9 allocs/op` |
| `BenchmarkReconcileConvergenceMultiWorker1000Keys-12` | Parallel `ReconcileSync` across 1,000 distinct keys with `MaxWorkers=8` | `174,358` | `5,962 ns/op` | `1,072 B/op` | `8 allocs/op` |
| `BenchmarkReconcileHighCardinalityChurnWithEviction-12` | Unbounded key stream (`svc-%d`) with `MaxTrackedKeys=256`, `MaxIdleKeys=128`, `OverloadEvictIdle` evicting oldest converged key on every admission | `48,565` | `23,867 ns/op` | `1,780 B/op` | `12 allocs/op` |
| `BenchmarkReconcileWithDurableFileEffectLedger-12` | Full `ReconcileSync` + `Attempt.BeginEffect` + `EffectGuard.Commit` persisted with `FileEffectLedger` (`SyncOnWrite=true`, 2 `fsync` calls per attempt) | `26` | `45,522,707 ns/op` | `4,816 B/op` | `29 allocs/op` |

---

## Hot-Path Optimization Evidence (Before vs. After)

### Bottlenecks Identified by Profiling
1. **Unconditional Hook Closure Allocations**: `workerLoop` and `completeAttempt` previously constructed anonymous closures and passed them to `invokeHookSafely` on every attempt start and completion even when `Hooks.OnAttemptStart`, `Hooks.OnAttemptComplete`, and `Hooks.OnUncertainEffect` were `nil`.
2. **Slice Allocation & `sort.Slice` on Single-Key Idle Eviction**: `ensureKeyCapacityLocked` calls `evictIdleKeysLocked(now, ..., 1)` whenever `len(entries) >= MaxTrackedKeys`. Previously, `evictIdleKeysLocked` allocated a `[]candidate` slice for all idle entries and ran `sort.Slice` even when `needed == 1`.

### Optimizations Applied (`primitives/reconcile/engine.go`)
1. Guarded `OnAttemptStart`, `OnAttemptComplete`, and `OnUncertainEffect` hook invocations with fast `!= nil` checks before closure allocation.
2. Added a zero-allocation O(N) single-pass minimum scan in `evictIdleKeysLocked` when `needed == 1`.

### Measured Improvement

| Benchmark | Before (`ns/op` / `B/op` / `allocs/op`) | After (`ns/op` / `B/op` / `allocs/op`) | Delta |
| :--- | :--- | :--- | :--- |
| `BenchmarkReconcileConvergenceSingleKey-12` | `6,401 ns/op` / `1,272 B/op` / `11 allocs/op` | `5,296 ns/op` / `1,048 B/op` / `9 allocs/op` | **-17.3% latency, -17.6% bytes, -2 allocs/op** |
| `BenchmarkReconcileConvergenceMultiWorker1000Keys-12` | `6,534 ns/op` / `1,296 B/op` / `10 allocs/op` | `5,962 ns/op` / `1,072 B/op` / `8 allocs/op` | **-8.8% latency, -17.3% bytes, -2 allocs/op** |
| `BenchmarkReconcileHighCardinalityChurnWithEviction-12` | `63,981 ns/op` / `9,225 B/op` / `21 allocs/op` | `23,867 ns/op` / `1,780 B/op` / `12 allocs/op` | **-62.7% latency (2.68x faster), -80.7% bytes, -9 allocs/op** |
