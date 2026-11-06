# `rawgo-console` Performance & Resource Bounds

## Benchmark Environment

- **Toolchain**: `go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Dependency Graph**: 100% Go standard library (`GOWORK=off GOPROXY=off`)

## Reproducible Benchmark Command

```bash
cd primitives/console
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```

## Measured Results

| Benchmark | Workload Description | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---|---:|---:|---:|---:|
| `BenchmarkSmallTreeParseAndDispatchText-12` | 3-level nested command, persistent + local flags, 2 positional args, LIFO cleanup hooks, text render | `44,172` | `22,672 ns/op` | `20,495 B/op` | `129 allocs/op` |
| `BenchmarkLargeTreeParseAndDispatchJSON-12` | 100-command tree (10 groups × 10 leaf commands), flag + arg parsing, JSON envelope serialization | `104,008` | `11,265 ns/op` | `11,191 B/op` | `79 allocs/op` |
| `BenchmarkHelpGeneration-12` | Dynamic nested command help generation with secret redaction & terminal sanitization | `29,006` | `45,451 ns/op` | `25,906 B/op` | `275 allocs/op` |
| `BenchmarkShellCompletionQuery-12` | Context-aware completion across 100-command tree (`Complete`) | `85,245` | `13,971 ns/op` | `5,448 B/op` | `69 allocs/op` |
| `BenchmarkColdSubprocessExecution-12` | End-to-end OS subprocess fork/exec (`exec.Command`), parse, JSON render & exit | `94` | `13,306,960 ns/op` (`13.3 ms`) | `12,832 B/op` | `29 allocs/op` |

## Bottleneck Optimization Recorded

- **Command-Tree Validation Caching (`App.ensureValidated`)**:
  - *Initial Measurement*: Validating a 100-command tree (`validateCommandTree`) on every `Execute` invocation consumed `184,332 ns/op` (`37,064 B/op`, `669 allocs/op`) in `BenchmarkLargeTreeParseAndDispatchJSON-12`.
  - *Optimization*: Cached the validated state on `*App` (`validated bool`, guarded by `sync.RWMutex` and invalidated whenever `App.AddCommand` mutates the tree).
  - *Result*: `BenchmarkLargeTreeParseAndDispatchJSON-12` improved from `184,332 ns/op` to **`11,265 ns/op`** (**16.3× speedup**) and reduced allocations from `669 allocs/op` to **`79 allocs/op`** (**8.5× reduction**).
