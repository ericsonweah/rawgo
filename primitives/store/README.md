# `rawgo.local/primitives/store`

Standalone, zero-dependency durable ACID storage engine and schema migration primitive for Go.

## Capabilities

- **ACID Transactions (`WithTx`, `WithReadTx`)**: Copy-on-write transaction staging with automatic rollback on error or context cancellation.
- **Durability & Crash Recovery**: Checksummed Write-Ahead Log (`store.wal`) + atomic `fsync` snapshot checkpoints (`snapshot.json`). Incomplete trailing WAL frames from interrupted writes are safely ignored on recovery.
- **Schema & Constraints**: Required columns, default values, primary keys, unique secondary constraints, and `AlterTableAddColumn`.
- **Database Evolution (`Migrator`)**: Ordered migrations running atomically with `_schema_migrations` ledger updates, SHA-256 checksum verification, idempotent repeat runs, and incompatible history detection.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
