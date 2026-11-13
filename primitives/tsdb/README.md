# primitives/tsdb (`v0.2.0`)

Standalone zero-dependency Time-Series Database primitive with Gorilla block compression, smallest-first inverted postings intersection, durable CRC32C Write-Ahead Logging, and PromQL evaluation.

## Capabilities
- **Word-Batched Gorilla Block Compression (`EncodeGorillaChunk` / `DecodeGorillaChunk`)**: 64-bit word-batched Facebook Gorilla delta-of-delta timestamp + IEEE-754 XOR float64 bit-packing.
- **Smallest-First Inverted Postings Intersection**: `QueryInstant`, `QueryRange`, and `Downsample` intersect `metricSeries` and `MatchEqual` label postings starting from the smallest posting list before evaluating non-equal/regex filters.
- **`O(series)` Prometheus Text Exposition (`FormatPrometheusExposition`)**: Maintains per-series `lastSample` state so `/metrics` scrapes format directly without decompressing historical Gorilla chunks.
- **Durable `"RWTSWAL1"` WAL & `"RWTSSNP1"` Checkpoints (`OpenEngine`, `Checkpoint`, `InspectWALDir`)**:
  - Compact 29-byte binary CRC32C Castagnoli sample frames (`walRecSeriesDef`, `walRecSample`, `walRecRetention`).
  - Torn-tail crash truncation vs. strict mid-file bitrot rejection (`ErrCorruptWAL`).
  - Atomic `.tssnap` Gorilla block checkpointing + single-writer directory fencing (`LOCK` + Unix `syscall.Flock`, `ErrWALDirLocked`).
  - Configurable `SyncAlways`, `SyncBatch`, and `SyncNone` durability policies.
- **Bounded Cardinality & Query Budgets**: `MaxSeries` (`ErrMaxSeriesExceeded`) and `MaxSamplesPerQuery` (`ErrQueryBudgetExceeded`), plus PromQL `rate`, `increase`, `quantile_over_time` (`p50`/`p90`/`p95`/`p99`), `stddev_over_time`, and `by (...)` aggregations.
- **Standalone `HTTPHandler()`**: Exposes `/write`, `/api/v1/query`, `/api/v1/query_range`, `/metrics`, and `/stats` using only `net/http`.
