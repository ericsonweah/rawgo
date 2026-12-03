# `primitives/eventsource` — Durable WAL, Tamper-Evident Hash-Chained Event Store, GDPR Crypto-Shredding, Live SSE & CQRS (`v0.3.0`)

`github.com/ericsonweah/rawgo/primitives/eventsource` provides a 100% zero-third-party-dependency Event-Sourcing, Durable Crash-Safe WAL, GDPR Crypto-Shredding, Temporal Time-Travel, Live `EventSource` SSE, and CQRS Projection primitive built exclusively on the Go standard library:

- **Snapshotting Optimistic-Concurrency Aggregate Store (`SnapshotEventStore`, `Engine`)**:
  - Expected-version CAS append (`Append` / `AppendEvents` returning `ErrConcurrencyConflict` on stale `ExpectedVersion`).
  - Automatic periodic snapshotting (`SnapshotInterval`) and explicit `SaveSnapshot`, with `LoadAggregateFromSnapshot` replaying ONLY the $O(\Delta)$ events after `SnapshotVersion` to produce the exact same state as `ReplayAggregateFromGenesis`.
  - Point-in-time temporal replay via `ReplayAggregateAtVersion` and `ReplayAggregateAtTimestamp`, plus structural `DiffVersions` and counterfactual branching (`ForkBranchAtVersion`).
- **Crash-Safe CRC32-IEEE Durable WAL & Tamper-Evident SHA-256 Hash Chain (`OpenDurableEventStore`, `VerifyHashChain`)**:
  - Append-only `"RESW"` binary WAL (`events.wal`) with CRC32-IEEE frame checksums, automatic torn-tail truncation (`RecoveryStats()`), configurable `SyncEveryAppend` (`fsync`), and atomic snapshot persistence (`snapshots.json`).
  - Every `DomainEvent` records `PrevHash` and `EventHash` (`SHA-256` over sequence, stream version, type, subject, payload, metadata, and `PrevHash`). `VerifyHashChain()` detects any bit-flip, sequence gap, or tampering (`ErrHashChainCorrupted`).
- **Per-Subject AES-256-GCM GDPR Crypto-Shredding (`CryptoShreddingVault`, `ShredSubjectData`)**:
  - Encrypts sensitive PII fields per `SubjectID` with unique 256-bit AES-GCM DEKs (`SealPayload` / transparent `UnsealPayload` before `UpcasterChain`).
  - `ShredSubjectData(subjectID)` destroys the subject's DEK (zeroing key material in memory) and purges cached plaintext snapshots for that subject—rendering encrypted PII irrecoverable (`"[CRYPTO_SHREDDED]"`) while keeping the append-only WAL and `VerifyHashChain()` 100% intact.
- **Zero-Polling Live `EventSource` SSE Tail (`SSEHandler`)**:
  - Browser-native `text/event-stream` HTTP handler supporting `Last-Event-ID` and `?since_seq=` catch-up, `?stream_id=` / `?event_type=` filters, `?catchup_only=1` bounded replay, and reactive live push via `subscribeWakeup()`.
- **Composable Multi-Hop Event Upcaster Chain (`UpcasterChain`)**:
  - Modular, composable (`Compose`) multi-hop event schema migration (`v1 -> v2 -> v3`) applied transparently during stream reads, snapshot delta loads, temporal replays, and CQRS projections while keeping the underlying append-only event log (`ReadRawStream`) 100% immutable.
- **Idempotent CQRS Read-Model Projection Engine (`ProjectionRunner`)**:
  - Per-projection durable sequence checkpoints (`ProjectionCheckpointStore`, `MemoryCheckpointStore`) and global-offset deduplication (`HasAppliedOffset` / `MarkOffsetApplied`) guaranteeing exact-once read-model updates across mid-batch crashes, restarts, and duplicate batch replays (`CatchUp`, `ApplyBatch`, `Rebuild`).
  - Reactive event-driven live tailing (`RunTailing(ctx)`) with zero polling loops and zero background goroutines started on import or construction.
- **Standalone Static CLI (`cmd/rawgo-eventsource`)**:
  - `CGO_ENABLED=0` CLI providing `self-test [--json]`, `verify --dir <path> [--json]`, and `shred --dir <path> --subject <id> [--json]`.
