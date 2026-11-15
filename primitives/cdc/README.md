# `primitives/cdc` (`v0.2.0`) — Zero-Dependency Change Data Capture, Watermark Catchup, Schema Evolution, Outbox & FastCDC Engine

`primitives/cdc` (`v0.2.0`) is a 100% pure-Go, zero-dependency Change Data Capture (CDC) and Content-Defined Chunking (`FastCDC`) primitive built exclusively on the Go `1.27` standard library.

## `v0.2.0` Highlights

- **DBLog-Style Watermark-Consistent `Snapshot → Log-Tail` Incremental Capture (`WatermarkChunkedCatchup`, `IncrementalCDCPipeline`, `LiveMemoryTable`, `MaterializedSink`)**:
  - Splits primary-key space into bounded cursor-stepped chunks without table locks (`ScanChunk`).
  - Brackets each chunk scan with WAL timeline markers `[LowWatermark, ChunkRows, HighWatermark]`, reconciling concurrent `INSERT` / `UPDATE` / `DELETE` WAL mutations inside `(LowWatermark, HighWatermark)` (`ReconcileChunkWindow`) so downstream materialized sinks converge **100% bit-identically** (`CanonicalTableDigest`) with **zero lost updates and zero duplicate anomalies**, then transitions cleanly to bounded-memory `Log-Tail` streaming.
- **Schema-Version Evolution Registry (`SchemaEvolutionRegistry`)**:
  - Tracks monotonic per-table schema versions (`ADD COLUMN` with default backfill, `RENAME COLUMN` preserving internal `ColumnID` lineage across renames, `DROP COLUMN`) with `NONE` / `BACKWARD` / `FORWARD` / `FULL` compatibility enforcement (`ValidateCompatibility`) and bidirectional event payload projection (`ProjectEvent`).
- **Transactional Outbox Deduplicator & Deterministic Sink Replay (`TransactionalOutboxRouter`)**:
  - Bounded sliding-window + per-producer contiguous floor deduplication across `(producer_id, sequence_lsn)` and `event_id`.
  - Poison-event classification (`ErrPoisonEvent`) and retry-exhaustion routing into an inspectable Dead-Letter Quarantine (`DeadLetters`, `RequeueDeadLetter`) without head-of-line stream blocking.
  - Monotonic `CommitLSN` retention and checkpointed deterministic replay (`ReplayFromLSN`, `ReplayConsumerGroup`, `SaveCheckpoint`, `LoadCheckpoint`).

## `v0.1.0` FastCDC & Binary Delta Capabilities

- **Normalized FastCDC (`Chunker.Split`)**: 64-bit Gear rolling hash with normalized two-mask cut-point detection (`MaskS`, `MaskL`) resistant to boundary-shift cascades.
- **Content-Addressable Deduplication (`DedupStore`)**: SHA-256 chunk deduplication with logical vs. physical byte ratio tracking.
- **Binary Delta Compression (`BuildDeltaPatch`, `ApplyDeltaPatch`)**: Emits compact `COPY_CHUNK` + `LITERAL_CHUNK` patches verified via SHA-256 digests.
