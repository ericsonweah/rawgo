# `github.com/ericsonweah/rawgo/primitives/crdt` (`v0.3.0`)

Zero-dependency Conflict-Free Replicated Data Types (CRDT) state engine, `Fugue` / `Peritext` collaborative rich-text & inline mark-span CRDT, Kleppmann cycle-free `MoveTree` hierarchical CRDT, causal delta-state anti-entropy replicator, `"RCRD1"` framed TCP/HTTP wire synchronizer, and crash-durable CRC32C WAL store for Go.

Built solely on the Go 1.27 standard library (`CGO_ENABLED=0`, zero external and zero sibling dependencies).

## Guarantees & Consistency Model

- **Strong Eventual Consistency (SEC)**:
  - Any two replicas that have observed the same set of updates—whether via incremental causal deltas (`ExportDeltaSince` / `ApplyDelta`), out-of-order operation permutations (`PeritextRichText.ApplyOp`, `MoveTree.ApplyMoveOp`), or full-state snapshots (`Merge` / `StateSnapshot`)—deterministically converge bit-for-bit without coordination.
  - All state, delta, rich-text, and tree-move merges are **idempotent**, **commutative**, and **associative** across all $N!$ delivery permutations.

## What's New in `v0.3.0`

### 1. `Fugue` / `Peritext` Rich-Text Sequence & Inline Mark-Span CRDT (`PeritextRichText`)
- **Non-Interleaving Concurrent Cursor Insertions (`Fugue`)**: Causal tree sequence CRDT (`OpID{Lamport uint64, ReplicaID string}`) where multi-character typing bursts form causal subtrees (`FugueLeft` / `FugueRight`) so concurrent typing `"Hello "` by Replica A and `"World "` by Replica B at the exact same cursor position yields `"Hello World "` or `"World Hello "`—never character-interleaved `"HWeolrllod "`.
- **Peritext Boundary-Anchored Inline Formatting (`AddMark` / `RemoveMark`)**: Supports `MarkBold` (`"bold"`), `MarkItalic` (`"italic"`), `MarkCode` (`"code"`), `MarkLink` (`"link"`), and `MarkComment` (`"comment"`) with `MarkExpandOptions{ExpandBefore, ExpandAfter}` anchored onto live or tombstoned character `OpID`s (`AnchorBefore` / `AnchorAfter`), rendering deterministic `PlainText()` and `FormattedSpans()` (`[]RichTextSpan`) identically across all $N!$ operation delivery permutations.

### 2. Kleppmann Cycle-Free Hierarchical `MoveTree` CRDT (`MoveTree`)
- **Concurrent Atomic Subtree Moves (`MoveNode` & `DeleteNode`)**: Replicated hierarchy rooted at `TreeRootID` (`"ROOT"`) and `TrashRootID` (`"TRASH"`).
- **Automatic Undo-Then-Redo Causal Replay**: Operations are totally ordered by `(Timestamp, ReplicaID)`. Whenever an out-of-order `MoveOp` arrives, `MoveTree` automatically undoes newer operations, applies the incoming move while enforcing `IsAncestor(nodeID, newParentID)` at exact application time, and redoes newer operations—guaranteeing concurrent `Move(A under B)` || `Move(B under A)` never creates cycles or disconnected forests and converges bit-for-bit across all replicas.

## Core Capabilities (`v0.1.0`–`v0.3.0`)

- **State, Operation & Delta-State CRDTs**: `PeritextRichText`, `MoveTree`, `PNCounter`, `LWWElementSet`, `LWWRegister`, `ORSet`, tombstone-free `DotSet` & `AWSet`, and `RGAText`.
- **$O(\log N_r + \Delta)$ Causal Log Index, Incremental Merkle Digest & Safe Compaction**: Per-replica stream indexing, `0`-allocation cached `MerkleDigest`, and bounded `OpLog` compaction with automatic `StateSnapshot` fallback.
- **`"RCRD1"` Framed TCP + Standalone HTTP Anti-Entropy Sync (`SyncNode`)**: Constant-time HMAC-SHA256 frame authentication and 1-RTT converged digest short-circuiting.
- **Crash-Durable CRC32C `DocumentStore`**: Exclusive `LOCK` fencing, `"RWCRDWL1"` CRC32C (Castagnoli) Write-Ahead Log with torn-tail recovery, and atomic `CompactSnapshot()`.

## Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -bench=. -benchmem -count=3 ./...
```
