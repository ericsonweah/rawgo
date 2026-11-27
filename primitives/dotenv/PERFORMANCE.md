# `rawgo-dotenv` Performance & Resource Efficiency

## Benchmark Environment

- **Host**: `darwin/amd64` — Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical threads)
- **Toolchain**: `go1.27.3 darwin/amd64` (`GOWORK=off GOPROXY=off GOTOOLCHAIN=local`)

### Reproducible Commands

```sh
cd primitives/dotenv
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem .

cd ../../mvc
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=BenchmarkDotEnvVsLegacyConfigParseDotEnv -benchmem .
```

---

## Measured Benchmark Results (`primitives/dotenv`)

| Benchmark | Workload | Latency (`ns/op`) | Throughput | Bytes / Op | Allocs / Op |
| --- | --- | ---: | ---: | ---: | ---: |
| `BenchmarkParseSmall-12` | 5 unquoted keys (91 B) | `1,624` | `56.04 MB/s` | `336 B` | `2` |
| `BenchmarkParseTypicalApp-12` | 36 keys + `${...}` DSN/Redis interpolation + inline comments | `37,028` | `39.29 MB/s` | `20,760 B` | `18` |
| `BenchmarkParseLarge1000Keys-12` | 1,000 keys (800 unquoted + 200 escaped quoted, ~66.7 KB) | `866,364` | `76.95 MB/s` | `91,649 B` | `206` |
| `BenchmarkHeavyInterpolation100Keys-12` | 106 keys with multi-tier `${BASE_ORIGIN}` + `${SLUG:-fallback}` | `230,859` | `31.77 MB/s` | `52,768 B` | `218` |
| `BenchmarkMultiFileLayeredCascade-12` | 4-file disk cascade (`.env`, `.env.production`, `.env.local`, `.env.production.local`) + OS lookup | `488,563` | — | `49,459 B` | `79` |
| `BenchmarkAdversarialMalformedAndBombDefense-12` | Exponential `${L_n}` Billion-Laughs bomb halted at 32 KiB cap | `81,049` | — | `94,250 B` | `39` |
| `BenchmarkConcurrentIsolatedParse-12` | Parallel 12-core isolated `ParseString` on 36-key interpolated fixture | `24,463` | — | `20,760 B` | `18` |

---

## Side-by-Side Comparison Against Legacy `config.ParseDotEnv`

Measured on an identical 200-key `.env` workload (160 unquoted keys with inline `#` comments + 40 double-quoted keys with `\"` escapes):

| Implementation | Latency (`ns/op`) | Throughput | Bytes / Op | Allocs / Op | Capabilities |
| --- | ---: | ---: | ---: | ---: | --- |
| `config.ParseDotEnv` (`io.Reader`, `bufio.Scanner`) | `151,127` | `81.64 MB/s` | `37,400 B` | `335` | Single-line `bufio.Scanner` (<64 KiB line cap), forces `strings.ToUpper` on keys, no multiline, no `${...}` expansion |
| `dotenv.ParseString` (`string`) | `140,921` | `87.55 MB/s` | `19,800 B` | `44` | Full UTF-8/NUL validation, multiline, `\uXXXX` escapes, case preservation, command-substitution guard |
| `dotenv.Parse` (`io.Reader` + `Zeroize`) | `161,864` | `76.22 MB/s` | `46,992 B` | `48` | Same as `ParseString` plus bounded `io.Reader` buffer copy & explicit `Zeroize` wipe |

### Engineering Optimizations & Tradeoffs

1. **Zero-Copy Substring Slicing**: Unquoted and unescaped quoted keys/values slice directly into the validated source string (`0` per-entry string allocations; 5-key parse executes in **2 total heap allocations**). When an input >64 KiB retains <25% of its bytes (e.g., giant comment headers), retained strings are cloned via `strings.Clone` so the large input buffer can be garbage-collected.
2. **Contiguous Value-Slice Resolver**: Multi-layer variable resolution stores all `bindingNode` records in a single contiguous `[]bindingNode` slice indexed by integer offsets (`prevIdx`), avoiding one heap pointer allocation per variable and reducing GC scan overhead.
3. **Word/SIMD Encoding Fast Path**: Uses Go's standard-library `strings.IndexByte(src, 0)` and `utf8.ValidString(src)` on the common valid-UTF-8 path, invoking byte-level line/column rune scanning only when an encoding error actually occurs.
4. **Reader Zeroization Tradeoff**: `dotenv.Parse(io.Reader)` intentionally reads into a bounded `[]byte` buffer, converts to `string`, and calls `Zeroize(buf)` (`+7%` latency vs `config.ParseDotEnv` while cutting allocations by **7.0x** from `335` to `48`), ensuring no arbitrary-length lines fail with `bufio.ErrTooLong` and wiping mutable read buffers.
