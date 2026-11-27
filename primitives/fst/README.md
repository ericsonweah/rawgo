# `github.com/ericsonweah/rawgo/primitives/fst` (`v0.2.0`)

Zero-third-party-dependency **Mihov–Maurel / Daciuk–Mihov Incremental Minimal Acyclic Deterministic Subsequential Finite-State Transducers (`MinimalFSTBuilder`, `CompiledFST`, `MinimalFST`)** serialized into a compact flat `[]byte` binary image with **0-allocation** `Get`, `CommonPrefixSearch`, and subtrie-pruned `RangeIter(low, high)`, **Schulz–Mihov Parametric / Sparse Deterministic Levenshtein Automaton (`LevenshteinAutomaton`, `SearchFuzzyFST`)** supporting exact $k \in \{1, 2\}$ Levenshtein & Damerau–OSA transpositions, plus **Mehryar Mohri Weighted Finite-State Transducers (`WFST`)** over Tropical and Log semirings with 3-state $\varepsilon$-filter composition.

## Public API (`v0.2.0`)

- **Streaming Minimal Acyclic FST Builder & Flat-Image Transducer**:
  - `NewMinimalFSTBuilder() *MinimalFSTBuilder` / `NewMinimalFSTBuilderWithCapacity(registryCap int) *MinimalFSTBuilder`
  - `(*MinimalFSTBuilder) Insert(key []byte, val uint64) error` / `InsertString(key string, val uint64) error` / `Finish() (*CompiledFST, error)`
  - `BuildCompiledFST(entries []LexiconEntry) (*CompiledFST, error)` / `LoadCompiledFST(image []byte) (*CompiledFST, error)`
  - `(*CompiledFST) Get(key []byte) (uint64, bool)` / `GetString(key string) (uint64, bool)` (**`0 B/op`, `0 allocs/op`**)
  - `(*CompiledFST) CommonPrefixSearch(input []byte) []FSTPrefixMatch` / `CommonPrefixSearchInto` / `CommonPrefixIter`
  - `(*CompiledFST) RangeIter(low, high []byte) *FSTRangeIterator` (`Next() bool`, `Key() []byte`, `Value() uint64`, `Collect() []LexiconEntry`)
- **Schulz–Mihov Parametric / Sparse Levenshtein Automaton & Fuzzy Intersection**:
  - `NewLevenshteinAutomaton(query []byte, maxEdits int, damerauOSA ...bool) (*LevenshteinAutomaton, error)`
  - `(*CompiledFST) SearchFuzzyFST(query []byte, maxEdits int, damerauOSA ...bool) ([]FuzzyMatch, error)` / `IntersectLevenshtein(la *LevenshteinAutomaton) []FuzzyMatch`
  - `SearchFuzzyFST(f *CompiledFST, query []byte, maxEdits int, damerauOSA ...bool) ([]FuzzyMatch, error)`
- **Reference MA-FST & Mohri Semiring WFST (`v0.1.0` compatible)**:
  - `BuildMinimalLexiconFST(entries []LexiconEntry) (*MinimalFST, error)`
  - `ComposeWFST(t1, t2 WFST) (WFSTCompositionResult, error)` / `ShortestPathWFST(w WFST) (WFSTPathResult, error)`

## Representative Benchmarks (`v0.2.0`, `darwin/amd64`, `-count=3` median)

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|
| `BenchmarkCompiledFSTBuild_10KKeys-16` | `2,517,296` (`2.52 ms`) | `2,376,956` | `83` |
| `BenchmarkCompiledFSTGetZeroAlloc_10KKeys-16` | `88.12` | `0` | `0` |
| `BenchmarkCompiledFSTFuzzyLevenshteinK1_10KKeys-16` | `3,368` (`3.37 µs`) | `48` | `2` |
| `BenchmarkCompiledFSTFuzzyLevenshteinK2_10KKeys-16` | `58,784` (`58.78 µs`) | `560` | `9` |
