# `github.com/ericsonweah/rawgo/primitives/sais`

Zero-third-party-dependency **Ge Nong, Sen Zhang & Wai Hong Chan (2009/2011)** $O(N)$ linear-time **Suffix Array by Induced Sorting (`SA-IS`)**, **Kasai et al. (2001)** $O(N)$ Longest Common Prefix (`LCP`) array, $O(1)$ Sparse-Table `RMQ` Longest-Common-Extension (`LCE`) queries, Burrows-Wheeler Transform (`BWT`), distinct-substring counting, and $O(|P| \log N)$ binary-search pattern matching.

## Public API

- `BuildIndex(req IndexRequest) (IndexResult, error)`
- `SuffixArray(data []byte) ([]int, int)`
- `KasaiLCP(data []byte, sa []int) ([]int, []int)`
- `NewRMQIndex(data []byte) *RMQIndex` (`LCE(i, j int) int`, `Search(pattern []byte) []int`)
- `BuildRepetitiveGenomicSAISBenchmark() IndexRequest`

## Verified Invariants

- Sentinel & inverse-permutation bijection ($SA[0] = N$, $\mathrm{ISA}[SA[r]] = r$).
- Simultaneous global lexicographic suffix ordering & exact `LCP` certification ($T[SA[r-1] : SA[r-1]+\mathrm{LCP}[r]] = T[SA[r] : SA[r]+\mathrm{LCP}[r]]$ and $T[SA[r-1]+\mathrm{LCP}[r]] < T[SA[r]+\mathrm{LCP}[r]]$ for all $r = 1 \dots N$).
- Recursive `SA-IS` LMS substring reduction exercised and verified on nested tandem/Fibonacci repeats.
- $O(1)$ `RMQ` Longest-Common-Extension (`LCE`) agreement against direct character scan.
