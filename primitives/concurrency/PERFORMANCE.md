# `rawgo-concurrency` — Performance & Benchmark Evidence

## 1. Benchmark Environment

- **Hardware**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores, `GOMAXPROCS=12`)
- **Operating System**: macOS `15.8.1` (`darwin/amd64`)
- **Go Toolchain**: `go version go1.27.3 darwin/amd64`
- **Command**:
  ```bash
  GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -benchtime=200ms .
  ```

## 2. Hot-Path Optimization & Comparative Results

By embedding `taskItem` directly inside `Future[T]`, implementing `context.Context` directly on `*taskItem` with lazy `Done()` channel allocation, replacing `runningItems map[uint64]*taskItem` with an O(1) zero-allocation intrusive doubly-linked list, and adding direct worker pull + batched counter flushing for unordered pipeline stages:

| Benchmark | Baseline (`v0.1.0-draft`) | Optimized (`v0.1.0`) | Improvement |
| :--- | ---: | ---: | :--- |
| `BenchmarkComparativeShortTasksExecutor-12` | `2,801 ns/op` (`816 B/op`, `13 allocs/op`) | **`1,470 ns/op`** (`576 B/op`, `5 allocs/op`) | **1.91x faster, -61.5% allocs/op** |
| `BenchmarkComparativeShortTasksWithHooks-12` | `2,722 ns/op` (`816 B/op`, `13 allocs/op`) | **`1,483 ns/op`** (`576 B/op`, `5 allocs/op`) | **1.84x faster, <1% hook overhead** |
| `BenchmarkComparativeShortTasksStdlibSemaphoreSpawn-12` | `976.5 ns/op` (`152 B/op`, `3 allocs/op`) | **`513.9 ns/op`** (`152 B/op`, `3 allocs/op`) | Raw `go func()` + `chan` baseline (no queue bounds, panic recovery, or futures) |
| `BenchmarkBudgetAcquireReleaseContended-12` | `284.8 ns/op` (`16 B/op`, `1 allocs/op`) | **`208.9 ns/op`** (`16 B/op`, `1 allocs/op`) | **1.36x faster, 1 alloc (`Lease`)** |
| `BenchmarkPipelineOrderedVsUnordered1000Items/Unordered-12` | `2,163,312 ns/op` (`4,667 B/op`, `22 allocs/op`) | **`419,913 ns/op`** (`4,345 B/op`, `18 allocs/op`) | **5.15x faster (~420 ns/item)** |
| `BenchmarkPipelineOrderedVsUnordered1000Items/OrderedPreserveInput-12` | `2,114,438 ns/op` (`6,468 B/op`, `24 allocs/op`) | **`750,563 ns/op`** (`7,011 B/op`, `25 allocs/op`) | **2.82x faster (~750 ns/item with exact order)** |
| `BenchmarkPipelineOrderedVsUnordered1000Items/StdlibManualFanOutJoin-12` | `378,269 ns/op` (`1,517 B/op`, `9 allocs/op`) | **`217,553 ns/op`** (`1,505 B/op`, `9 allocs/op`) | Unordered manual `sync.WaitGroup` baseline (no panic recovery, stats, or cancel handle) |
