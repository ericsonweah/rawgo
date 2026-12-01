# rawgo-vector (`primitives/vector` `v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/vector` (`v0.2.0`) is a 100% zero-third-party-dependency vector embeddings store, multi-layer HNSW approximate nearest-neighbor graph index with predicate pushdown, `IVF-PQ` product quantizer (`4x`–`32x` compression with zero-multiplication `ADC`), `RaBitQ` 1-bit randomized orthogonal binary quantizer (`POPCNT` unbiased estimator + two-stage rescoring), Reciprocal Rank Fusion (`RRF`), `SQ8` scalar quantization engine, Sinkhorn optimal transport, and crash-safe CRC32 WAL persistence store for Go applications and RawGo MVC.

## Capabilities (`v0.2.0`)

- **Inverted File with Product Quantization (`IVFPQIndex`)**: Deterministic seeded k-means++ coarse Voronoi quantizer (`NList` cells) + residual `M`-subspace Product Quantizer (`KSub = 256` centroids per subspace, `1 byte` per subspace -> `4x`–`32x` memory compression). `SearchADC(query, nProbe, topK, filterFn)` precomputes `M x 256` Asymmetric Distance Computation (`ADC`) lookup tables per probed coarse centroid so each candidate vector is scored in `M` array lookups (`0` floating-point multiplications per candidate).
- **`RaBitQ` 1-Bit Randomized Orthogonal Binary Quantization (`RaBitQIndex`)**: Deterministic Modified Gram-Schmidt seeded orthogonal rotation matrix `P`, residual normalization around dataset centroid, 1-bit sign packing into `[]uint64` words with `bits.OnesCount64` (`POPCNT`) unbiased inner-product estimation, and optional two-stage exact `float32` rescoring over `oversample * topK` candidates achieving `>= 0.95` Recall@10.
- **Filter-Pushdown HNSW & Reciprocal Rank Fusion (`SearchFiltered` + `FuseReciprocalRank`)**: Predicate-aware HNSW graph search (`MetadataFilter func(id string, meta map[string]string) bool`) evaluated inline during greedy layer-0 beam expansion (preventing post-filtering starvation on selective predicates), plus `FuseReciprocalRank(k int, rankedLists ...[]ScoredResult)` (`1 / (k + rank)`) for hybrid dense + lexical + quantized retrieval.
- **Multi-Layer HNSW, Zero-Alloc `SQ8` Scalar Quantization & Binary Batch WAL**: Configurable `Dimension`, `MetricCosine`, `MetricDotProduct`, `MetricEuclideanL2`, `QuantizeSQ8` (`4x` memory reduction with `0 allocs/op` `ComputeSimilaritySQ8` distance evaluation), compact binary CRC32-framed WAL (`vectors.wal`, backward-compatible with JSON frames) with single-`fsync` `UpsertBatch`, torn-tail recovery, atomic snapshot compaction, and shard/watermark delta replication.
- **Standalone Static CLI (`cmd/rawgo-vector`)**: `CGO_ENABLED=0` index inspector and benchmark binary (`rawgo-vector self-test`, `rawgo-vector inspect --dir <path>`, `rawgo-vector bench-hnsw`).

## Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -bench=. -benchmem -count=3 ./...
```
