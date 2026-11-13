# `primitives/stream` (`v0.2.0`)

Zero-dependency partitioned commit-log broker with optional CRC32C write-ahead log (`stream.wal`) + atomic snapshot compaction (`snapshot.json`), idempotent and transactional producers, cooperative sticky consumer groups, dead-letter routing, key compaction, retention truncation, bounded admission backpressure, and standalone `net/http` handlers.

## Capabilities & Explicit Guarantees

- **Zero External & Sibling Dependencies**: Uses only the Go standard library (`module github.com/ericsonweah/rawgo/primitives/stream`).
- **Durable Single-Node Commit Log (`OpenBroker` with `DataDir`)**:
  - Single-writer directory lock (`LOCK` via `flock` on Unix + in-process directory lock registry on all platforms; returns `ErrStorageLocked` on concurrent writer). Note: cross-process OS advisory locking is enforced on `unix` platforms.
  - CRC32C-framed `"RWSMWAL1"` append-only write-ahead log with configurable `SyncAlways` (default, `fsync` before ACK) or `SyncBatch`, plus `CompactWAL()` atomic `snapshot.json` persistence.
  - Crash recovery truncates incomplete trailing torn frames (`RecoveredTornTail`), fails closed with `ErrCorruptWAL` on interior frame/snapshot checksum corruption, and **automatically aborts any uncommitted `in_flight` transactions on reopen** (`RecoveredAbortedTransactions`) so `IsolationReadCommitted` consumers never stall or observe uncommitted staging writes.
  - Scope disclosure: `primitives/stream` provides single-node in-process or single-node durable (`DataDir`) partitioned log guarantees, not multi-broker ISR consensus replication.
- **Bounded Capacity & Backpressure**:
  - `MaxRecordBytes` (`ErrRecordTooLarge`), `MaxPartitionRecords` & `MaxPartitionBytes` with `OverflowReject` (`ErrPartitionFull`) or `OverflowDropOldest` (advances `BaseOffset`), bounded per-producer sequence deduplication ring (`MaxProducerSequenceWindow`), and `MaxActiveTransactions` + `TransactionTimeout` (`ExpireStaleTransactions`).
- **Retention & Compaction**:
  - `TruncateBefore(topic, partition, minOffset)` and `CompactPartition(topic, partition)` (retains latest committed record per key while preserving original monotonic `Offset` and `NextOffset`).
- **Event-Driven Consumer Long-Polling & Standalone HTTP**:
  - `PollContext` blocks on broadcast channel notifications without busy-polling; `Broker.HTTPHandler(HTTPConfig)` serves bounded `/stream/{status,publish,groups/join,poll,commit}` endpoints directly over `net/http`.

## Standalone Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
