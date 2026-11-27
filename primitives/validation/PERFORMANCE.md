# Performance & Benchmark Characterization — `rawgo-validator` (`v0.2.0`)

Measured on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `1.27.3`) with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...`:

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkHandwrittenStructValidation-12` | `1,000,000` | `1,058 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkCompiledStructSchemaValidate-12` | `356,659` | `4,060 ns/op` | `120 B/op` | `2 allocs/op` |
| `BenchmarkCompiledStructSchemaParallel-12` | `1,000,000` | `1,066 ns/op` | `120 B/op` | `2 allocs/op` |
| `BenchmarkEngineValidateStructCached-12` | `254,782` | `4,170 ns/op` | `312 B/op` | `4 allocs/op` |
| `BenchmarkIsUUIDZeroAlloc-12` | `4,316,076` | `261.2 ns/op` | `0 B/op` | `0 allocs/op` |

## Key Optimizations Delivered
1. **Zero-Allocation Format Validators**: `IsEmail` (standard addr-spec fast path), `IsHTTPURL`, `IsHTTPSURL`, `IsHostname`, `IsUUID`, `IsULID`, `IsSlug`, and `IsE164` execute in `0 B/op` (`0 allocs/op`), reducing handwritten validation from `240 B/op` (`6 allocs/op`) to `0 B/op` (`0 allocs/op`).
2. **Pre-Compiled Struct Plans (`compiledStructPlan`)**: Struct tags, numeric parameters, `oneof` option slices, regexes, and sibling cross-field indices are compiled once per `reflect.Type` and cached in a `sync.Map`.
3. **Lazy Cycle-Detection Map**: `visited map[uintptr]bool` is only allocated when pointer fields are traversed, reducing `StructSchema.Validate` allocations from `360 B/op` (`8 allocs/op`) to `120 B/op` (`2 allocs/op`).
