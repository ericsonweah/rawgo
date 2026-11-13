# `github.com/ericsonweah/rawgo/primitives/crdt` (`v0.2.0`)

Zero-dependency Conflict-Free Replicated Data Types (CRDT) state engine, causal delta-state anti-entropy replicator, `"RCRD1"` framed TCP/HTTP wire synchronizer, and crash-durable CRC32C WAL store for Go.

Built solely on the Go standard library (`CGO_ENABLED=0`, zero external and zero sibling dependencies).

## Guarantees & Consistency Model

- **Strong Eventual Consistency (SEC)**:
  - Any two replicas that have observed the same set of updates—whether via incremental causal deltas (`ExportDeltaSince` / `ApplyDelta`), out-of-order delta-state merges, or full-state snapshots (`Merge` / `StateSnapshot`)—deterministically converge to the exact same materialized value and 256-bit `MerkleDigest` without coordination.
  - All state and delta merges are **idempotent**, **commutative**, and **associative**.
- **Deterministic Tie-Breaking & Causal Tracking**:
  - `HLC` / `HLCTimestamp` (`WallMillis`, `Logical`, `NodeID`) establishes a strict total order across concurrent events on `LWWRegister`, `LWWElementSet`, and `RGAText` insertions.
  - `VectorClock` tracks per-replica causal progress (`CausalEqual`, `CausalBefore`, `CausalAfter`, `CausalConcurrent`).
  - `Dot` and `CausalContext` compress contiguous per-replica dots into $O(\text{replicas})$ `Compact` watermarks plus bounded out-of-order `Detached` dots.

## Core Capabilities (`v0.2.0`)

### 1. State-Based, Operation-Based & Causal Delta-State CRDTs
- **`PNCounter`**: Multi-master Positive-Negative counter supporting concurrent increments and decrements.
- **`LWWElementSet` & `LWWRegister`**: Last-Writer-Wins state types ordered by `HLCTimestamp` (add-biased on equal timestamps).
- **`ORSet`**: Tag-based Observed-Remove (Add-Wins) Set.
- **`DotSet` & `AWSet` (Tombstone-Free Add-Wins Set)**: Causal delta-state CRDTs backed by `CausalContext`. Removed elements delete active `Dot`s while recording causal observation in `CausalContext.Compact` watermarks—preventing unbounded tombstone growth under heavy add/remove churn while preserving Add-Wins semantics under concurrency.
- **`RGAText`**: Replicated Growable Array for collaborative text editing (`InsertAt`, `InsertStringAt`, escape-free stack-buffered `InsertVertex`, `DeleteAt`, `DeleteRange`, and `Document.DeleteText` emitting idempotent `OpTextVertex` tombstones).

### 2. $O(\log N_r + \Delta)$ Causal Log Index, Incremental Merkle Digest & Safe Compaction
- **Per-Replica Stream Indexing**: `Document` indexes operations per origin replica (`opsByNode`) sorted by ascending `Seq`, using binary search in `ExportDeltaSince(peerClock)` to jump directly to unseen operations (`Seq > peerClock[nodeID]`) instead of scanning history.
- **Dirty-Tracked 2-Level Incremental `MerkleDigest`**: Hashes each CRDT namespace (`Registers`, `Counters`, `Sets`, `AWSets`, `Texts`) independently and caches the root SHA-256 hex digest. Clean reads (`MerkleDigest()`, `ExportDeltaSince()`) return the cached digest in **$O(1)$ with `0` heap allocations**.
- **Bounded Retention & Automatic Full-State Fallback**:
  - `NewDocumentWithOptions(docID, nodeID, DocumentOptions{MaxOpLogEntries, MaxPayloadBytes})` enforces `ErrPayloadTooLarge` admission limits and bounds in-memory `OpLog` length.
  - `Document.CompactOpLog(stableClock)` prunes causally dominated log entries and records `CompactedClock()`. If a lagging or newly joined peer requests `ExportDeltaSince` older than `CompactedClock()`, `DeltaBatch` automatically sets `FullStateRequired: true` and embeds a non-destructive `StateSnapshot`—preserving convergence across both direct and multi-hop peers without re-applying compacted counter ops.

### 3. `"RCRD1"` Framed TCP + Standalone HTTP Anti-Entropy Sync (`SyncNode`)
- **Wire Framing (`"RCRD1"`)**:
  - 42-byte header: `5B` magic `"RCRD1"` + `1B` frame type + `4B` big-endian payload length (checked against `MaxFrameBytes`, default `4 MiB`, prior to allocation) + `32B` HMAC-SHA256 tag (`ClusterSecret`, verified in constant time via `crypto/hmac.Equal`).
  - **1-RTT Converged Short-Circuit**: Exchanges `(DocID, VClock, CompactedClock, MerkleDigest)` in `HELLO` / `HELLO_ACK`. When digests and vector clocks match, completes in **1 RTT with `0` operations serialized or transferred**.
  - **Telemetry (`SyncStats`)**: Tracks `SyncRuns`, `ShortCircuits`, `OpsPushed`, `OpsPulled`, `FullStateFallbacks`, and `AuthFailures`.
- **HTTP Endpoints (`SyncNode.HTTPHandler()`)**:
  - `GET /doc?id=<docID>`: Materialized document snapshot, `VClock`, `CompactedClock`, and `MerkleDigest`.
  - `POST /mutate`: Apply register, counter, `ORSet`, `AWSet`, or `RGAText` (`INSERT_TEXT`, `DELETE_TEXT`) mutations.
  - `POST /delta`: Bidirectional JSON `DeltaBatch` anti-entropy exchange.
  - `GET /stats`: Live `SyncStats` JSON telemetry.

### 4. Crash-Durable CRC32C `DocumentStore`
- **`OpenDocumentStore(dir)`**:
  - Exclusive `LOCK` file fencing (`syscall.Flock` on Unix) returning `ErrStoreLocked` on concurrent open.
  - `"RWCRDWL1"` Write-Ahead Log with per-record **CRC32C (Castagnoli)** checksums and automatic **torn-tail recovery** on startup (truncating partial/corrupted trailing records from power loss while preserving all committed prefix records).
  - `CompactSnapshot()`: Writes CRC32C-verified `snapshot.json.tmp` $\rightarrow$ `fsync` $\rightarrow$ atomic `os.Rename` $\rightarrow$ directory `fsync`, then resets `crdt.wal`.
  - `InspectStoreDir(dir)`: Lock-free read-only health inspection of WAL records, snapshot validity, and torn-tail status.

## Non-Goals & When to Use Consensus Instead

`primitives/crdt` is designed for **coordination-free, multi-master availability (AP)** under concurrent writes, offline operation, edge/browser replication, and network partitions. It deliberately **does not** provide:
- **Linearizability or Strict Serializability**: Replicas apply local mutations immediately without quorum round-trips.
- **Global Mutual Exclusion or Non-Negative Escrow Invariants**: A `PNCounter` allows concurrent decrements on partitioned replicas that may converge to `< 0` (e.g., double-spending an account balance or overselling bounded inventory), and LWW/Add-Wins sets cannot enforce globally unique single-winner claims (such as reserving a unique username).
- For linearizable state machines, leader-leased locks, unique reservations, or non-negative financial/escrow invariants, use **`primitives/raft`** or serialized transactional storage instead.

## Standalone Usage Example

```go
package main

import (
	"context"
	"fmt"
	"github.com/ericsonweah/rawgo/primitives/crdt"
)

func main() {
	n1 := crdt.NewSyncNode(crdt.SyncNodeConfig{NodeID: "edge-1", ClusterSecret: "shared-key"})
	n2 := crdt.NewSyncNode(crdt.SyncNodeConfig{NodeID: "edge-2", ClusterSecret: "shared-key"})
	defer n1.Close()
	defer n2.Close()

	addr2, _ := n2.StartTCP("127.0.0.1:0")

	doc1 := n1.GetOrCreateDocument("doc:roadmap")
	doc1.AddAWSetElement("owners", "alice")
	_, _ = doc1.InsertText("body", 0, "RawGo v0.2.0 CRDT")

	rep, err := n1.SyncDocumentTCP(context.Background(), addr2, "doc:roadmap")
	if err != nil {
		panic(err)
	}
	doc2, _ := n2.GetDocument("doc:roadmap")
	fmt.Println("Converged:", rep.Converged, "Text:", doc2.TextValue("body"))
}
```
