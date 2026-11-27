# Performance & Resource Bounds (`rawgo-editor`)

## 1. Benchmark Environment & Methodology

Measured on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `1.27.3`, `CGO_ENABLED=0`) via:

```bash
cd primitives/editor
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run='^$' -bench=. -benchmem .
```

## 2. Measured Benchmark Results

| Benchmark | Workload | Latency (`ns/op`) | Throughput / Ops | Bytes/op (`B/op`) | Allocs/op |
| :--- | :--- | :---: | :---: | :---: | :---: |
| `BenchmarkTextBufferApplyAndUndo-12` | Apply edit transaction + Undo on 100-line Go buffer | `107,016 ns/op` (`0.107 ms`) | `12,616 iterations` | `82,753 B/op` | `19 allocs/op` |
| `BenchmarkHighlightCode-12` | Lexical tokenization + HTML highlight of 240-line Go file | `271,822 ns/op` (`0.272 ms`) | `3,764 iterations` | `227,530 B/op` | `1,067 allocs/op` |
| `BenchmarkRenderMarkdown-12` | CommonMark + GFM parse & safe HTML render (275 lines + code blocks) | `439,995 ns/op` (`0.440 ms`) | `3,094 iterations` | `221,011 B/op` | `1,389 allocs/op` |
| `BenchmarkImportRichHTML-12` | HTML parse, XSS sanitization & `RichDocument` normalization (100 blocks) | `353,377 ns/op` (`0.353 ms`) | `2,900 iterations` | `247,880 B/op` | `1,421 allocs/op` |
| `BenchmarkLargeDocumentAndLongLine-12` | 5,000-line document + 20,000-char single line indexing & position lookup | `1,436,385 ns/op` (`1.436 ms`) | `1,012 iterations` | `833,052 B/op` | `17 allocs/op` |

## 3. Large Document & Long-Line Safeguards

1. **Bounded Buffer & Request Sizes**:
   - `TextBuffer` defaults to `MaxBytes = 4 MiB`.
   - `Server` defaults to `MaxRequestBytes = 2 MiB`.
   - `Undo` history is bounded to `MaxHistory = 200` entries with `600ms` typing coalescing so continuous typing does not allocate unbounded snapshots.
2. **Browser Main-Thread Fast Paths**:
   - `highlightCodeHTML` in `rawgo-editor.js` bypasses per-token DOM span generation when a buffer exceeds `120,000` characters, falling back to single-pass `escapeHTML` so multi-thousand-line pastes or 20,000-character lines never freeze the browser UI thread.
   - Gutter line-number DOM nodes are capped at `2,000` elements with memoized line-count rendering (`_lastRenderedLineCount`).
3. **Bounded LCS Diff Matrix**:
   - `ComputeLineDiff` caps its dynamic programming matrix at `m * n <= 250,000` line pairs, falling back to a constant-time summary diff for massive files so conflict reports never trigger quadratic memory usage.
