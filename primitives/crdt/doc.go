// Package crdt provides a 100% zero-dependency suite of state-based and delta-state
// Conflict-Free Replicated Data Types (CRDTs), multi-master document containers,
// crash-durable WAL/snapshot storage, and authenticated TCP/HTTP anti-entropy sync.
//
// # Replicated Data Types and Protocols
//
//   - Core CRDTs: Hybrid Logical Clocks (HLC), Vector Clocks, Causal Contexts,
//     PNCounter, LWWRegister, LWWElementSet, ORSet, Tombstone-Free AWSet, RGAText,
//     Peritext rich-text formatting spans, and Kleppmann MoveTree hierarchies.
//   - Durable DocumentStore: Castagnoli CRC32C write-ahead log ("RWCRDWL1") and
//     atomic snapshots ("RWCRDSNP1") with advisory directory locking, EOF torn-tail
//     recovery, and strict mid-file bitrot detection (ErrCorruptWAL).
//   - Authenticated RCRD1 SyncNode: 1-RTT Merkle/VectorClock short-circuiting and
//     incremental delta push-pull synchronization over TCP ("RCRD1") and HTTP.
package crdt
