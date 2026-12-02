// Package tsdb provides an embedded, 100% zero-dependency Time-Series Database
// with Facebook Gorilla delta-of-delta + XOR chunk compression, inverted postings
// label indexing, PromQL instant/range evaluation, and durable WAL/checkpoint storage.
//
// # Core Capabilities
//
//   - Gorilla Bit-Packed Compression: Compresses monotonic millisecond timestamps via
//     ZigZag delta-of-delta codes and IEEE-754 float64 values via leading/trailing-zero
//     XOR windows into compact GorillaChunk blocks.
//   - Inverted Label Postings & Cardinality Bounds: Resolves hot series keys on stack
//     buffers without heap allocations, intersects postings smallest-first, and enforces
//     MaxSeries and MaxSamplesPerQuery budgets.
//   - Durable WAL & Checkpointing: Optional single-writer locked WAL ("RWTSWAL1") and
//     atomic Gorilla block snapshots ("RWTSSNP1") with Castagnoli CRC32C verification,
//     EOF torn-tail recovery, and offline InspectWALDir diagnostics.
package tsdb
