# rawgo-vector (`primitives/vector`)

`github.com/ericsonweah/rawgo/primitives/vector` is a 100% zero-third-party-dependency vector embeddings store, multi-layer HNSW approximate nearest-neighbor graph index, `SQ8` scalar quantization engine, and crash-safe CRC32 WAL persistence store for Go applications and RawGo MVC.

## Capabilities

- **Multi-Layer HNSW & Exact Vector Search**: Configurable `Dimension`, `MetricCosine`, `MetricDotProduct`, and `MetricEuclideanL2`, with greedy upper-layer descent and layer-0 beam search (`M`, `EfConstruction`, `EfSearch`).
- **SQ8 Scalar Quantization**: `QuantizeSQ8` compresses `float32` embeddings into `int8` codes (`4x` memory reduction).
- **Metadata Pre-Filtering & Crash-Safe WAL**: Exact metadata key-value filters, CRC32-framed WAL (`vectors.wal`) with torn-tail recovery, and atomic snapshot compaction (`vectors.snapshot.json`).

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -fuzz=FuzzQuantizeAndSimilarity -fuzztime=3s ./...
```
