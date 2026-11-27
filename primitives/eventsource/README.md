# `primitives/eventsource` — Snapshotting Optimistic-Concurrency Event Store, Composable Upcasters & Exact-Once CQRS Projections (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/eventsource` (`v0.2.0`) provides a 100% zero-third-party-dependency Event-Sourcing, Temporal Time-Travel, and CQRS Projection primitive built exclusively on the Go standard library:

- **Snapshotting Optimistic-Concurrency Aggregate Store (`SnapshotEventStore` in `v0.2.0`, `Engine` in `v0.1.0`)**:
  - Expected-version CAS append (`Append` / `AppendEvents` returning `ErrConcurrencyConflict` on stale `ExpectedVersion`).
  - Automatic periodic snapshotting (`SnapshotInterval`) and explicit `SaveSnapshot`, with `LoadAggregateFromSnapshot` replaying ONLY the $O(\Delta)$ events after `SnapshotVersion` to produce the exact same state as `ReplayAggregateFromGenesis`.
  - Point-in-time temporal replay via `ReplayAggregateAtVersion` and `ReplayAggregateAtTimestamp`, plus structural `DiffVersions` and counterfactual branching (`ForkBranchAtVersion`).
- **Composable Multi-Hop Event Upcaster Chain (`UpcasterChain` in `v0.2.0`)**:
  - Modular, composable (`Compose`) multi-hop event schema migration (`v1 -> v2 -> v3`) applied transparently during stream reads, snapshot delta loads, temporal replays, and CQRS projections while keeping the underlying append-only event log (`ReadRawStream`) 100% immutable.
- **Idempotent CQRS Read-Model Projection Engine (`ProjectionRunner` in `v0.2.0`)**:
  - Per-projection durable sequence checkpoints (`ProjectionCheckpointStore`, `MemoryCheckpointStore`) and global-offset deduplication (`HasAppliedOffset` / `MarkOffsetApplied`) guaranteeing exact-once read-model updates across mid-batch crashes, restarts, and duplicate batch replays (`CatchUp`, `ApplyBatch`, `Rebuild`).
  - Reactive event-driven live tailing (`RunTailing(ctx)`) with zero polling loops and zero background goroutines started on import or construction.
