# Changelog — `github.com/ericsonweah/rawgo/primitives/search`

## `v0.1.0` (2026-11-07)

- Initial standalone zero-dependency release of `github.com/ericsonweah/rawgo/primitives/search`.
- Added Unicode `Analyzer` with Latin ASCII/diacritic folding, built-in stopword lists (`en`, `es`, `fr`, `de`), and deterministic Porter-style English stemmer (`StemEnglish`).
- Added Okapi **BM25F** `Engine` (`NewMemory`, `Open`, `Index`, `BatchIndex`, `Delete`, `Get`, `Search`, `Compact`, `Stats`, `Close`).
- Added `ParseQuery` supporting `+must`, `-must_not`, `"exact phrase"`, `prefix*`, bounded Levenshtein `~1`/`~2`, `field:value`, categorical `TermFilter` + `FacetRequest` aggregations, and `NumericRangeFilter`.
- Added XSS-safe `HighlightSnippet` (`<mark>`) and durable CRC32-IEEE WAL + atomic snapshot storage with torn-tail recovery and `ErrCorruptIndex` interior corruption detection.


## `v0.2.0` (2026-11-16)

### Added
- `BlockMaxWANDIndex` (`block_max_wand_bm25f_and_autocomplete.go`): Ding–Suel 64-doc block upper-bound dynamic pruning (`228.2 µs/op` on 8,000 docs) with 100% exact BM25 top-$K$ parity.
- `SearchBM25F`: Robertson–Zaragoza multi-field weighted BM25F ranking.
- `AutocompleteSuggester`: $O(|\text{prefix}|)$ top-$K$ completion (`591.0 ns/op`, `1 alloc/op`) + Damerau–Levenshtein $\le 1$ fuzzy typo tolerance.

## `v0.3.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-search`, `RunCLI`) with `self-test [--json]`.
- Zero-alloc `RoaringPostingBitmap.AndCardinality`, now used by `RoaringFacetAccelerator.FilterDocs` instead of cloning bitmaps per facet bucket.
- `NewEngine(opts ...Options)` convenience constructor.

### Changed
- `BoundedLevenshtein` runs on an ASCII byte fast path with stack DP rows (`0 B/op`, `0 allocs/op` for terms up to 64 runes).
- `Engine.Search` orders `OccurMust` clauses rarest-first by document frequency and short-circuits on empty postings.
- `Analyzer` and `NormalizeTerm` skip UTF-8 decoding and lowering for pure lowercase ASCII tokens.
