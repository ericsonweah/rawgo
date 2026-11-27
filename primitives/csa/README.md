# `github.com/ericsonweah/rawgo/primitives/csa` (`v0.2.0`)

Zero-third-party-dependency **Grossi–Vitter (2000) / Sadakane (2000) Compressed Suffix Array (`CompressedSuffixArray`)** self-index using per-character-run **Monotone Elias–Fano (`EliasFanoMonotone`)** compressed $\Psi(i)$ navigation (`SpaceBytes() < RawSABytes()`), stride-$s$ sampled $SA$ & $SA^{-1}$ (`ISA`), text-free `Count`, `Locate`, and `Extract`, plus $O(N)$ `SA-IS` induced sorting, Kasai `LCP`, and Maximal Exact Match (`MEM`) alignment.

## Public API (`v0.2.0`)

- **Text-Free Elias–Fano Compressed Suffix Array Self-Index**:
  - `NewCompressedSuffixArray(text []byte, sampleStride int) *CompressedSuffixArray` (`BuildSelfIndexCSA`)
  - `(*CompressedSuffixArray) SpaceBytes() int` / `RawSABytes() int` / `PsiAt(rank int) int`
  - `(*CompressedSuffixArray) Count(pattern []byte) int` (**`0 B/op`, `0 allocs/op`**)
  - `(*CompressedSuffixArray) Locate(pattern []byte) []int` (sorted 0-based text offsets)
  - `(*CompressedSuffixArray) Extract(start, length int) []byte` (reconstructs arbitrary substrings without storing original `Text`)
  - `(*CompressedSuffixArray) BackwardSearchRange(pattern []byte) (int, int)` / `ForwardSearchRange(pattern []byte) (int, int)`
  - `BuildEliasFanoMonotone(vals []int, universe int) EliasFanoMonotone` (`Get(i int) int`, `SpaceBytes() int`)
- **Reference CSA, SA-IS & MEM Aligner (`v0.1.0` compatible)**:
  - `BuildCSA(text []byte, sampleStride int) *CompressedSuffixArray` / `BuildCSASAIS(text []byte, sampleStride int) (*CompressedSuffixArray, SAISReport)`
  - `(*CompressedSuffixArray) LookupSA(rank int) int` / `SearchPattern(pattern []byte) []int`
  - `(*CompressedSuffixArray) LongestCommonExtension(posA, posB int) int` / `LongestRepeatedSubstring() (string, int)`
  - `(*CompressedSuffixArray) FindMaximalExactMatches(query []byte, minLen int) []MaximalExactMatch`

## Representative Benchmarks (`v0.2.0`, `darwin/amd64`, `64 KB` corpus, stride `16`, `-count=3` median)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkCSABuildSelfIndex_64KB-16` | `4,729,750` (`4.73 ms`) | `13.86 MB/s` | `4,682,599` | `256` |
| `BenchmarkCSACountBackwardEF_64KB-16` | `4,458` (`4.46 µs`) | — | `0` | `0` |
| `BenchmarkCSALocate_64KB-16` | `131,651` (`131.65 µs`) | — | `3,072` | `1` |
| `BenchmarkCSAExtract64Bytes_64KB-16` | `4,241` (`4.24 µs`) | — | `64` | `1` |
