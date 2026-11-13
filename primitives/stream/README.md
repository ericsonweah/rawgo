# github.com/ericsonweah/rawgo/primitives/stream

Zero-dependency distributed Pub/Sub commit-log broker, consumer group coordinator, and exactly-once offset engine:

- **Partitioned Append-Only Commit Log**: Multi-partition topics with FNV-1a key routing, monotonic offsets, and high-watermark tracking.
- **Idempotent & Transactional Producers**: `(ProducerID, ProducerEpoch, SequenceNumber)` deduplication, epoch fencing, and multi-partition `BeginTransaction` / `CommitTransaction` / `AbortTransaction` with `ReadCommitted` isolation.
- **Cooperative Sticky Consumer Groups**: Generation-fenced consumer group membership (`JoinGroup`, `LeaveGroup`, `Heartbeat`), cooperative sticky partition rebalancing, and atomic consume-transform-produce offset commits.
- **Dead-Letter Queue (DLQ) Routing & Replay**: Automatic `<topic>.dlq` routing after `MaxDeliveryAttempts` NACKs with one-call `ReplayDeadLetter`.
