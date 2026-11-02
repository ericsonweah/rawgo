# `rawgo.local/primitives/store`

Standalone, zero-dependency durable ACID storage engine and schema migration primitive for Go.

## Capabilities

- **ACID Transactions (`WithTx`, `WithReadTx`)**: Copy-on-write transaction staging with automatic rollback on error or context cancellation.
- **Durability & Crash Recovery**: Checksummed Write-Ahead Log (`store.wal`) + atomic `fsync` snapshot checkpoints (`snapshot.json`). Incomplete trailing WAL frames from interrupted writes are safely ignored on recovery.
- **Schema, Constraints & Secondary Indexes**: Required columns, default values, primary keys, unique secondary constraints, `Index: true` `O(1)` secondary indexes (`FindByIndex`), `DropTable`, and `AlterTableAddColumn`.
- **Fluent Query Builder & Pagination (`Tx.Query`)**: Chainable `.WhereEq(col, val)` (automatically accelerated via secondary indexes when indexed), `.Where(fn)`, `.OrderBy(col, desc)`, `.Limit(n)`, `.All()`, `.Count()`, and `.Paginate(page, perPage)` (`PageResult`).
- **Database Evolution (`Migrator`)**: Ordered forward (`Up`) and reversible (`Down`) migrations running atomically with `_schema_migrations` ledger updates, SHA-256 checksum verification, idempotent repeat runs, and `DB.Compact(ctx)` online WAL checkpointing.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
