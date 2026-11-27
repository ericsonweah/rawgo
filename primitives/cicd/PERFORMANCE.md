# Performance & Benchmarks — `rawgo-cicd` (`v0.2.0`)

Measured on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `go1.27.3`) with:

```bash
cd primitives/cicd
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```

## Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkCompilePlanMatrixDAG-12` (2x3 matrix expansion + Kahn topological layers) | `39,595` | `30,147 ns/op` (`30.1 µs`) | `17,186 B/op` | `163 allocs/op` |
| `BenchmarkExecuteParallelDAG8Tasks-12` (8-task 3-layer parallel DAG execution) | `8,408` | `154,466 ns/op` (`154.5 µs`) | `53,623 B/op` | `384 allocs/op` |
