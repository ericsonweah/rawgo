# `github.com/ericsonweah/rawgo/primitives/crdt`

Zero-dependency distributed Conflict-Free Replicated Data Types (CRDT) state engine and multi-master replication runtime for Go.

## Capabilities

- **Hybrid Logical Clock (`HLC`) & Causal `VectorClock` + Merkle Anti-Entropy**:
  - Monotonic `HLCTimestamp` (`WallMillis`, `Logical`, `NodeID`) providing deterministic total ordering across replicas.
  - `VectorClock` causal comparison (`CausalBefore`, `CausalAfter`, `CausalConcurrent`, `CausalEqual`) and SHA-256 Merkle state digests.
- **State-Based & Operation-Based CRDTs**:
  - `PNCounter`: Multi-master Positive-Negative counter supporting increments and decrements.
  - `LWWElementSet`: Last-Writer-Wins Element Set with add-bias tie-breaking.
  - `ORSet`: Observed-Remove (Add-Wins) Set using unique `(nodeID, seq)` causal dots.
  - `RGAText`: Replicated Growable Array for real-time collaborative text editing with deterministic HLC tie-breaking on concurrent insertions.
- **Composite CRDT `Document` & Delta Synchronization (`ExportDeltaSince`, `ApplyDelta`, `Merge`)**:
  - Combines LWW registers, `PNCounter`s, `ORSet`s, and `RGAText` fields into a single convergent JSON-serializable document with delta anti-entropy synchronization.
