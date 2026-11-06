# `rawgo-colors` Performance Evidence

## Environment and Reproducible Commands

- **Go Toolchain**: `go version go1.27.3 darwin/amd64`
- **Hardware / OS**: `darwin/amd64`, Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Command**:
  ```sh
  cd primitives/colors && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem ./...
  ```

## Benchmark Results (Formatting Separated from Kernel I/O)

| Benchmark | Input Size |Iterations | Latency (`ns/op`) | Throughput (`MB/s`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
|---|---:|---:|---:|---:|---:|---:|
| `BenchmarkShortCLIMessage-12` | `63 B` | `2,872,070` | `462.8 ns/op` | `136.14 MB/s` | `96 B/op` | `1 allocs/op` |
| `BenchmarkLongText4KiB-12` | `4,140 B` | `91,404` | `13,765 ns/op` | `300.76 MB/s` | `5,376 B/op` | `1 allocs/op` |
| `BenchmarkNestedStyles3Levels-12` | 3-level nested spans | `903,048` | `1,234 ns/op` | — | `704 B/op` | `6 allocs/op` |
| `BenchmarkDisabledStylingPlain-12` | `63 B` (`PolicyPlain`) | `24,303,867` | `50.54 ns/op` | `1,246.45 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkRGBDowngradeTo256AndBasic16-12` | RGB -> 256 + Basic16 | `9,584,156` | `118.3 ns/op` | — | `0 B/op` | `0 allocs/op` |
| `BenchmarkSanitizeCleanASCII-12` | `92 B` clean ASCII | `25,272,973` | `47.59 ns/op` | `1,933.19 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkSanitizeAdversarial1KiB-12` | `1,044 B` adversarial | `110,640` | `9,826 ns/op` | `95.26 MB/s` | `1,472 B/op` | `2 allocs/op` |
| `BenchmarkWriterOutputDiscard-12` | `35 B` to `io.Discard` | `4,379,686` | `251.7 ns/op` | `139.03 MB/s` | `144 B/op` | `2 allocs/op` |

## Optimization Notes (Before vs. After)

- **Zero-Allocation Fast Paths**:
  - `Sanitize` on clean printable ASCII/UTF-8 text with `\n`/`\t` uses a fast scan (`needsSanitize`) and returns the input string slice directly (`0 B/op`, `0 allocs/op`, `~1.93 GB/s`).
  - Rendering with `PlainProfile()` or disabled styling returns sanitized clean input directly (`0 B/op`, `0 allocs/op`, `~1.25 GB/s`).
  - `Color.Downgrade` uses integer-only redmean perceptual distance over static lookup tables (`0 B/op`, `0 allocs/op`).
- **Single-Allocation Styled Rendering**:
  - Pre-sizing `sgrRenderState.buf` for per-line resets and converting the owned buffer via `unsafe.String(unsafe.SliceData(st.buf), len(st.buf))` reduced `BenchmarkShortCLIMessage` from `176 B/op (2 allocs/op)` to `96 B/op (1 alloc/op)` and `BenchmarkLongText4KiB` from `15,872 B/op (3 allocs/op)` to `5,376 B/op (1 alloc/op)`.
