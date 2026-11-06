# Performance & Allocation Profile (`rawgo-code-highlighter`)

## Environment

- **OS / Arch**: `darwin/amd64` (Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz, 12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**: `GOWORK=off go test -bench=. -benchmem .`

## Design Optimizations

1. **Single-Pass Lexical Scanning**: Each built-in tokenizer scans UTF-8 byte slices directly without compiling or backtracking broad regular expressions.
2. **Zero-Copy Token Value Slicing**: `Token.Value` slices `NormalizedSource[StartByte:EndByte]` directly without allocating per-token byte copies.
3. **Adjacent Span Merging**: `tokenEmitter` merges adjacent `TokenWhitespace`, `TokenText`, and `TokenComment` spans in-place to reduce token slice growth and HTML `<span>` overhead.
4. **Pre-Sized HTML Output Buffer**: `RenderTokenizeResult` pre-allocates `bytes.Buffer` capacity proportional to `len(NormalizedSource)*2 + 512`.

## Measured Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Throughput (`MB/s`) | Bytes/Op (`B/op`) | Allocs/Op (`allocs/op`) |
|---|---:|---:|---:|---:|---:|
| `BenchmarkTokenizeGo-12` | 97,147 | 12,171 ns/op | 31.31 MB/s | 21,536 B/op | 4 allocs/op |
| `BenchmarkTokenizeHTMLMixed-12` | 91,755 | 11,161 ns/op | 31.36 MB/s | 20,384 B/op | 4 allocs/op |
| `BenchmarkHighlightGoBlock-12` | 29,510 | 39,126 ns/op | 9.74 MB/s | 62,960 B/op | 74 allocs/op |
