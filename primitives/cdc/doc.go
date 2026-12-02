// Package cdc provides RawGo's zero-dependency Content-Defined Chunking (FastCDC),
// binary delta patching, DBLog-style watermark-consistent snapshot-to-log-tail
// change data capture, schema-version evolution, transactional outbox routing,
// and hash-chained immutable mutation streams.
//
// Importing this package never executes init() hooks, spawns goroutines, opens
// files or sockets, or mutates global state.
//
// # Core Capabilities
//
//   - FastCDC Content-Defined Chunking & Delta Patching ([Chunker], [Chunker.Split],
//     [Chunker.SplitReader], [DedupStore], [BuildDeltaPatch], [ApplyDeltaPatch]):
//     64-bit Gear rolling hash with precomputed SplitMix64 table, normalized
//     two-mask cut-point detection, and constant-memory 64 KiB rolling streaming.
//   - DBLog Watermark-Consistent Snapshot -> Log-Tail CDC ([LiveMemoryTable],
//     [IncrementalCDCPipeline], [MaterializedSink]):
//     Lock-free O(log N + limit) cursor-stepped primary-key chunk scans reconciled
//     against live WAL mutations with zero lost updates or duplicate anomalies.
//   - Schema Evolution & Transactional Outbox ([SchemaEvolutionRegistry],
//     [TransactionalOutboxRouter], [ImmutableMutationStream]):
//     Column-ID lineage projection across ADD/RENAME/DROP DDL, idempotent outbox
//     deduplication + DLQ quarantine + LSN compaction ([TransactionalOutboxRouter.CompactBeforeLSN]),
//     and SHA-256 hash-chained mutation replay.
package cdc
