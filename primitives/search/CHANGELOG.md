# Changelog — `github.com/ericsonweah/rawgo/primitives/search`

## `v0.1.0` (2026-11-07)

- Initial standalone zero-dependency release of `github.com/ericsonweah/rawgo/primitives/search`.
- Added Unicode `Analyzer` with Latin ASCII/diacritic folding, built-in stopword lists (`en`, `es`, `fr`, `de`), and deterministic Porter-style English stemmer (`StemEnglish`).
- Added Okapi **BM25F** `Engine` (`NewMemory`, `Open`, `Index`, `BatchIndex`, `Delete`, `Get`, `Search`, `Compact`, `Stats`, `Close`).
- Added `ParseQuery` supporting `+must`, `-must_not`, `"exact phrase"`, `prefix*`, bounded Levenshtein `~1`/`~2`, `field:value`, categorical `TermFilter` + `FacetRequest` aggregations, and `NumericRangeFilter`.
- Added XSS-safe `HighlightSnippet` (`<mark>`) and durable CRC32-IEEE WAL + atomic snapshot storage with torn-tail recovery and `ErrCorruptIndex` interior corruption detection.
