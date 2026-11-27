# Changelog — `primitives/vector`

## v0.2.0 (2026-11-15)

- Added `IVFPQIndex` (seeded k-means++ coarse Voronoi quantizer + `M`-subspace `K=256` residual Product Quantizer achieving `4x`–`32x` compression and zero-multiplication `SearchADC` lookup tables).
- Added `RaBitQIndex` (deterministic orthogonal rotation matrix `P`, centroid residual normalization, `[]uint64` 1-bit sign packing with `bits.OnesCount64` POPCNT unbiased inner-product estimation, and two-stage `oversample * topK` exact `float32` rescoring achieving `>= 0.95` Recall@10).
- Added `(idx *Index) SearchFiltered` (inline `MetadataFilter` predicate pushdown during HNSW layer-0 greedy beam expansion, eliminating post-filtering starvation) and `FuseReciprocalRank` (`1 / (k + rank)` multi-list hybrid retrieval fusion).

## v0.1.0 (2026-11-07)

- Initial release of `github.com/ericsonweah/rawgo/primitives/vector` with multi-layer HNSW graph search, exact scan fallback, Cosine/Dot/L2 metrics, `SQ8` quantization, metadata filtering, and CRC32 WAL persistence.
