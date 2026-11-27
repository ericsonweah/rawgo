# `primitives/fmindex` — Zero-Dependency Burrows-Wheeler Transform (`BWT`), Wavelet & Bidirectional Ferragina-Manzini (`FM-Index`) & Myers Bit-Parallel Engine (`v0.2.0`)

`primitives/fmindex` provides a 100% pure-Go, zero-dependency full-text substring indexing, compressed text retrieval, and approximate string matching engine.

## Highlights

- **Wavelet-Tree-Backed `WaveletFMIndex` (`v0.2.0`)**:
  - Linear-time $O(N)$ SA-IS suffix sorting (`SuffixArraySAIS`) + sentinel-augmented BWT over a compact active alphabet Wavelet Tree with 512-bit superblock rank directories (`0 allocs/op` `Count`).
  - Sampled `SA` and `ISA` checkpoints (`SampleRate`, default `16`) supporting sorted occurrence lookup (`Locate(pattern)`) and lossless substring reconstruction (`Extract(pos, length)`) **without storing raw text**, including arbitrary binary inputs with embedded `0x00` bytes.
- **Bidirectional FM-Index (`BidirectionalFMIndex`, `v0.2.0`)**:
  - Synchronized forward (`SA(T$)`) and reverse (`SA(rev(T)$)`) Wavelet-Tree intervals (`BidiInterval{Sp, Ep, SpRev, EpRev}`) supporting $O(\log \sigma)$, `0 allocs/op` `ExtendLeft(c)` and `ExtendRight(c)`.
  - Exact Pigeonhole-seeded $k$-mismatch Hamming search (`SearchKBoundedMismatches`, $k \le 2$) using direction-switching bidirectional extension.
  - Left- and right-maximal exact common substring discovery (`FindMaximalExactMatches(query, minLen)`).
- **Classic Dense `FMIndex` + Reversible BWT + Move-to-Front + Myers 64-Bit Bit-Parallel Edit Distance (`v0.1.0`)**:
  - `BuildFMIndex`, `BWTTransform` / `BWTInverse`, `MoveToFrontEncode` / `MoveToFrontDecode`, `BuildSAISBWTAndCompress`, `MyersEditDistance`, and `FuzzySearchMyers`.

## Measured `v0.2.0` Benchmarks (`-count=3 -benchmem`, `darwin/amd64`)

| Benchmark | Median Latency | Bytes/Op | Allocs/Op |
|---|---:|---:|---:|
| `BenchmarkV020WaveletFMIndex_Count_64KB-16` | `553.1 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkV020BidirectionalFMIndex_KMismatch2_16KB-16` | `2,129 ns/op` | `40 B/op` | `2 allocs/op` |
| `BenchmarkV020BidirectionalFMIndex_MEMs_16KB-16` | `118,765 ns/op` | `456 B/op` | `7 allocs/op` |
