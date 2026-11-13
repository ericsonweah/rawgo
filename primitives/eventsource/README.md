# `primitives/eventsource` — Zero-Dependency Deterministic Event-Sourcing, CQRS Projection Materializer & Temporal Time-Travel Debugger

`github.com/ericsonweah/rawgo/primitives/eventsource` provides a pure-Go Event-Sourcing & CQRS engine with zero third-party dependencies:

- **Optimistic-Concurrency Aggregate Event Streams**: Appends immutable `DomainEvent` records with strict `ExpectedVersion` checking (`ErrConcurrencyConflict`) and global monotonic sequence numbers (`GlobalSeq`).
- **Rolling Aggregate Snapshots**: Automatically captures state snapshots (`SaveSnapshot`, `LoadLatestSnapshot`) so replay starts from the nearest snapshot at or before the target version.
- **Automatic Schema Evolution Upcasters**: Multi-hop schema migration pipeline (`RegisterUpcaster(eventType, fromSchemaVer, toSchemaVer, fn)`) transparently upgrading legacy event payloads during read and replay.
- **Idempotent CQRS Read-Model Projections**: Checkpointed projection handlers (`RegisterProjection`, `CatchUpAll`, `RebuildProjection`) with exactly-once per-projection sequence watermarks.
- **Temporal Time-Travel Debugger & Counterfactual State Branching**: Reconstructs aggregate state at any historical version (`ReplayAtVersion`) or timestamp (`ReplayAtTimestamp`), computes structural field diffs between versions (`DiffVersions`), and forks isolated counterfactual branches (`ForkBranchAtVersion`) without mutating production streams.
