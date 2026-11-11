# Sovereign Foundation Model Pre-Training, Natural Gradient & Hybrid RAG Foundry (`examples/sovereign-llm-foundry`)

**Flagship Application #28** in the RawGo ecosystem: a zero-third-party-dependency Foundation Model pre-training, Information-Geometric Natural Gradient optimizer, Tensor reverse-mode autograd & INT8 quantization engine, HNSW SQ8 vector store, BM25 lexical search engine, and succinct Elias-Fano / Wavelet-Tree token corpus studio.

## Composed RawGo Standalone Primitives

1. **`primitives/tensor`**: Dynamic reverse-mode autograd tape, `ScaledDotProductAttention(Q, K, V)`, `AdamW` weight-decoupled optimizer, and symmetric `QuantizeInt8` + `QuantizedMatMul` inference verification.
2. **`primitives/infogeo`**: Amari's Natural Gradient step on the categorical token probability simplex (`NaturalGradientStepSimplex`), exact Poincaré half-plane Fisher-Rao Riemannian geodesic distance (`FisherRaoDistanceGaussian`), and $\alpha$-divergence verification.
3. **`primitives/vector`**: HNSW graph nearest-neighbor index with SQ8 8-bit scalar quantization (`QuantizeSQ8: true`) for low-memory semantic RAG retrieval.
4. **`primitives/search`**: Inverted index with BM25 lexical scoring for hybrid semantic + lexical consensus ranking.
5. **`primitives/succinct`**: Quasi-succinct `EliasFano` monotone token-offset compression and `WaveletTree` $O(\log \Sigma)$ `RangeQuantile` token distribution queries.
6. **`primitives/router` + `primitives/view`**: Interactive HTML dashboard (`/`) and JSON telemetry API (`/api/v1/foundry/report`, `/healthz`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
