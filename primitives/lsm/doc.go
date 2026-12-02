// Package lsm provides an embedded, 100% zero-dependency Log-Structured Merge-Tree
// (LSM-Tree) and prefix-compressed SSTable storage engine for Go.
//
// # Architecture and Guarantees
//
//   - Single-Writer Directory Lock: Open enforces exclusive writer ownership per directory
//     across both in-process Engine instances and OS processes via advisory file locking.
//   - Castagnoli CRC32C WAL: Mutations append to a framed binary write-ahead log ("RGLSMWL2")
//     supporting SyncAlways, SyncBatch, and SyncNone policies, with EOF torn-tail recovery
//     and strict mid-file bitrot rejection (ErrCorruptWAL).
//   - MVCC Skip-List MemTable & Point-in-Time Snapshots: Keys are versioned by monotonic
//     64-bit sequence numbers so NewSnapshot and streaming NewIterator views remain isolated
//     from concurrent writes, flushes, and background-free leveled compactions.
//   - Prefix-Compressed SSTables & Kirsch-Mitzenmacher Bloom Filters: Immutable SSTable
//     files ("RGSST\x02\x00\x00") embed 64-bit Bloom filters, sparse block indexes, CRC32C
//     verified data blocks, and atomic MANIFEST generation tracking.
package lsm
