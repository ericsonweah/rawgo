# `rawgo.local/primitives/store`

Standalone, zero-dependency durable ACID storage engine, generic Eloquent-style ORM (`rawgo-orm`), embedded SQL engine (`database/sql` driver `"rawgo"`), native PostgreSQL v3.0 wire-protocol driver (`"rawgo-postgres"`), and schema migration/seeding primitive for Go.

## Capabilities

- **ACID Transactions (`WithTx`, `WithReadTx`)**: Copy-on-write transaction staging with automatic rollback on error or context cancellation.
- **Durability & Crash Recovery**: Checksummed Write-Ahead Log (`store.wal`) + atomic `fsync` snapshot checkpoints (`snapshot.json`). Incomplete trailing WAL frames from interrupted writes are safely ignored on recovery.
- **Schema, Constraints & Secondary Indexes**: Required columns, default values, primary keys, unique secondary constraints, `Index: true` `O(1)` secondary indexes (`FindByIndex`), `DropTable`, and `AlterTableAddColumn`.
- **Fluent Query Builder & Pagination (`Tx.Query`)**: Chainable `.WhereEq(col, val)` (automatically accelerated via secondary indexes when indexed), `.Where(fn)`, `.OrderBy(col, desc)`, `.Limit(n)`, `.All()`, `.Count()`, and `.Paginate(page, perPage)` (`PageResult`).
- **Pillar 1 — `rawgo-orm` (`Model[T]`, `ModelTx[T]`, `AutoMigrate[T]`)**:
  - Type-safe generic Eloquent/GORM-style struct models with `db:"..."` struct tags (`primary`, `unique`, `index`, `required`, `default=...`, `auto_now_add`, `auto_now`, `soft_delete`).
  - Model lifecycle hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeSave`, `AfterSave`, `BeforeDelete`, `AfterDelete`).
  - Automatic soft deletes (`Delete`, `WithTrashed`, `OnlyTrashed`, `Restore`, `ForceDelete`) and reusable query scopes (`Scopes(...)`).
  - Zero-N+1 Eager-Loaded Relationships (`With("Profile", "Posts", "Author", "Tags")`) across `has_one`, `has_many`, `belongs_to`, and `many_to_many` (`pivot=...`) relations.
- **Pillar 2A — Embedded SQL Engine & `database/sql` Driver (`"rawgo"`, `db.OpenSQL()`, `ExecSQL`, `QuerySQL`)**:
  - Full zero-dependency SQL tokenizer, parser, and relational executor supporting `CREATE TABLE`, `ALTER TABLE ADD COLUMN`, `DROP TABLE`, `INSERT ... VALUES (...) RETURNING ...`, `UPDATE`, `DELETE`, `SELECT DISTINCT ... FROM ... INNER/LEFT JOIN ... WHERE ... GROUP BY ... HAVING ... ORDER BY ... LIMIT ... OFFSET ...`, aggregates (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`), positional parameters (`?` and `$1`), and `database/sql` transactions (`BeginTx`, `Commit`, `Rollback`).
- **Pillar 2B — Native PostgreSQL v3.0 Wire-Protocol Driver (`"rawgo-postgres"`, `TestPGServer`)**:
  - Pure standard-library `database/sql` driver speaking the PostgreSQL v3.0 wire protocol (`196608`) over TCP/TLS with Cleartext, MD5, and **SCRAM-SHA-256** (`AuthenticationSASL` `10`/`11`/`12`, PBKDF2-HMAC-SHA256) authentication, plus an in-process `TestPGServer` protocol fixture backed by `store.DB`.
- **Pillar 3 — Schema Blueprint DSL, Model Factories & Idempotent Seeders**:
  - Fluent Laravel-style `db.Schema().Create(ctx, "table", func(t *store.Blueprint) { ... })`, `Table`, `DropIfExists`, `HasTable`.
  - Generic `store.NewFactory[T](db, fn).State(...).Count(n).Create(ctx)` and idempotent `store.NewSeederRunner(db).Register(...).Run(ctx)` tracked in `_database_seeders`.
- **Database Evolution (`Migrator`)**: Ordered forward (`Up`) and reversible (`Down`) migrations running atomically with `_schema_migrations` ledger updates, SHA-256 checksum verification, idempotent repeat runs, and `DB.Compact(ctx)` online WAL checkpointing.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
