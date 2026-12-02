// Package parquet provides RawGo's zero-dependency columnar table storage and
// Apache-Parquet-style page codecs, Split-Block Bloom filters, ZoneMap pruning,
// nullable definition levels, and two-phase late-materialized column projection.
//
// Importing this package never spawns goroutines, opens files or sockets, or
// mutates global state.
//
// # Core Capabilities
//
//   - Columnar Page Codecs:
//     [EncodeRLEBitPackedHybrid] / [DecodeRLEBitPackedHybrid] for definition levels
//     and low-bitwidth dictionary ordinals; [EncodeDeltaBinaryPackedInt64] /
//     [DecodeDeltaBinaryPackedInt64] for stack-buffered miniblock frame-of-reference
//     integer compression; and [EncodeByteStreamSplitFloat64] /
//     [DecodeByteStreamSplitFloat64] for 8-lane IEEE-754 floating-point transposition.
//   - Pure-Go xxHash64 & Split-Block Bloom Filters ([XXHash64], [XXHash64String],
//     [SplitBlockBloomFilter]):
//     256-bit (8 × 32-bit salt-multiplied) split blocks per row-group column chunk
//     for zero-allocation equality and IN-set pruning.
//   - Two-Phase Late-Materialized Columnar Table I/O ([ColumnarTableWriter],
//     [ColumnarTableScanner]):
//     Prunes row groups via ZoneMaps and Bloom filters, decodes predicate columns
//     first in Phase 1, skips non-predicate projected column chunks completely when
//     zero rows survive in Phase 2, and preserves full v0.1.0 [Writer] /
//     [ScanWithFilter] compatibility.
package parquet
