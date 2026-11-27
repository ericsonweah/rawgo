# `github.com/ericsonweah/rawgo/primitives/sais` (`v0.2.0`)

Zero-third-party-dependency **Ge Nong, Sen Zhang & Wai Hong Chan (2009/2011)** $O(n)$ linear-time **Suffix Array by Induced Sorting (`SA-IS`)** over arbitrary byte & integer alphabets (`BuildSAIS`, `BuildSAISInt`, `SuffixArray`), **Kärkkäinen–Manzini–Puglisi (2009)** $O(n)$ **$\Phi$-Algorithm Longest Common Prefix (`BuildLCPPhi`)** & **Kasai et al. (2001)** `KasaiLCP`, **Abouelhoda–Kurtz–Ohlebusch (2004) Enhanced Suffix Array (`EnhancedSuffixArray`)** with $O(n)$-space Block + Sparse-Table $O(1)$ `LCE(i, j)` Longest Common Extension, $O(n)$ `FindSupermaximalRepeats`, `LongestRepeatedSubstring`, `CountDistinctSubstrings`, and reversible Burrows–Wheeler Transform (`BuildBWTFromSA`, `InvertBWT`).

## Public API (`v0.2.0`)

- **Linear-Time $O(n)$ SA-IS & BWT**:
  - `BuildSAIS(data []byte) []int`
  - `BuildSAISInt(seq []int) []int`
  - `BuildBWTFromSA(data []byte, sa []int) ([]byte, int)` / `InvertBWT(bwt []byte, primaryIdx int) []byte`
  - `SuffixArray(data []byte) ([]int, int)`
- **$O(n)$ $\Phi$-Algorithm LCP & Enhanced Suffix Array (`ESA`)**:
  - `BuildLCPPhi(data []byte, sa []int) []int`
  - `BuildEnhancedSuffixArray(data []byte) *EnhancedSuffixArray` (`NewEnhancedSuffixArray`)
  - `(*EnhancedSuffixArray) LCE(i, j int) int` / `RMQ(l, r int) int` (**`0 B/op`, `0 allocs/op`**)
  - `(*EnhancedSuffixArray) FindSupermaximalRepeats(minLen int) []SupermaximalRepeat`
  - `(*EnhancedSuffixArray) LongestRepeatedSubstring() (string, int)`
  - `(*EnhancedSuffixArray) CountDistinctSubstrings() int64`
  - `(*EnhancedSuffixArray) Search(pattern []byte) []int`
- **Index Verification & RMQ (`v0.1.0` compatible)**:
  - `BuildIndex(req IndexRequest) (IndexResult, error)`
  - `KasaiLCP(data []byte, sa []int) ([]int, []int)` / `NewRMQIndex(data []byte) *RMQIndex`

## Representative Benchmarks (`v0.2.0`, `darwin/amd64`, `64 KB` repetitive corpus, `-count=3` median)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkBuildSAIS_64KB-16` | `3,028,089` (`3.03 ms`) | `21.64 MB/s` | `2,730,323` | `76` |
| `BenchmarkBuildLCPPhi_64KB-16` | `714,019` (`0.71 ms`) | `91.78 MB/s` | `1,572,869` | `3` |
| `BenchmarkEnhancedSuffixArrayLCE_64KB-16` | `70.72` | — | `0` | `0` |
| `BenchmarkFindSupermaximalRepeats_64KB-16` | `751,785` (`0.75 ms`) | `87.17 MB/s` | `906,282` | `7,489` |
