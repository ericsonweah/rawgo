# `github.com/ericsonweah/rawgo/primitives/store` (`v0.2.1` — RawGo Eloquent v2.1)

Standalone, zero-dependency durable ACID storage engine, full Laravel Eloquent-inspired generic ORM (`rawgo-orm` v2.1), embedded SQL engine (`database/sql` driver `"rawgo"`), native PostgreSQL v3.0 wire-protocol driver (`"rawgo-postgres"`), and schema migration/seeding primitive for Go.

## Capabilities

- **ACID Transactions (`WithTx`, `WithReadTx`)**: Copy-on-write transaction staging with automatic rollback on error or context cancellation, plus `AfterCommit` and `AfterRollback` transactional outbox hooks.
- **Durability & Crash Recovery**: Checksummed Write-Ahead Log (`store.wal`) + atomic `fsync` snapshot checkpoints (`snapshot.json`). Incomplete trailing WAL frames from interrupted writes are safely ignored on recovery.
- **Schema, Constraints & Secondary Indexes**: Required columns, default values, primary keys, unique secondary constraints, `Index: true` `O(1)` secondary indexes (`FindByIndex`), `DropTable`, and `AlterTableAddColumn`.
- **Fluent Query Builder & Pagination (`Tx.Query`)**: Chainable `.WhereEq(col, val)` (automatically accelerated via secondary indexes when indexed), `.Where(fn)`, `.OrderBy(col, desc)`, `.Limit(n)`, `.All()`, `.Count()`, and `.Paginate(page, perPage)` (`PageResult`).
- **RawGo Eloquent v2.1 (`Model[T]`, `ModelTx[T]`, `AutoMigrate[T]`, `Observe[T]`, `RegisterGlobalScope[T]`, `Pivot[T]`, `MorphToMany[T]`, `MorphedByMany[T]`)**:
  - **Pillar 1 — Dedicated Model Observers & 13-Stage Lifecycle Pipeline**:
    - External observers via `store.Observe[T](db, obs)` implementing `Observer[T]` (embed `BaseObserver[T]` or use `FuncObserver[T]`) across all 13 Eloquent stages: `Retrieved`, `Creating`, `Created`, `Updating` (with `*DirtyChanges`), `Updated` (with `*DirtyChanges`), `Saving`, `Saved`, `Deleting`, `Deleted`, `Restoring`, `Restored`, `ForceDeleting`, and `ForceDeleted`.
    - Inline struct hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeSave`, `AfterSave`, `BeforeDelete`, `AfterDelete`).
    - Quiet execution (`WithoutEvents()`, `CreateQuietly`, `SaveQuietly`, `UpdateQuietly`, `DeleteQuietly`) suppressing hooks and observers.
  - **Pillar 2 — Deep Nested Eager Loading, Polymorphic Relations (`MorphOne`, `MorphMany`, `MorphTo`, `MorphToMany`, `MorphedByMany`), Through Relations, `WhereHas`, `WithCount` & Pivot Manipulation**:
    - Arbitrary-depth dot-path eager loading (`With("Roles", "Posts.Comments.Author", "Tags.Videos")`) and constrained eager loading (`WithConstrained("Comments", func(qb *QueryBuilder))`) with zero N+1 queries.
    - Polymorphic relationships (`morph_one`, `morph_many`, `morph_to`, `morph_to_many`, `morphed_by_many`) and Through relationships (`has_many_through`, `has_one_through`).
    - Relationship existence & count queries (`WhereHas`, `OrWhereHas`, `WhereDoesntHave`, and `WithCount` populating `db:"count_of=..."` fields across all relation types including `morph_to_many` and `morphed_by_many`).
    - First-class `BelongsToMany`, `MorphToMany`, and `MorphedByMany` pivot manipulation via `store.Pivot[T]`, `store.MorphToMany[T]`, and `store.MorphedByMany[T]` (`Attach`, `Detach`, `Sync`, `Toggle`, `UpdateExistingPivot`, `PivotRecords`) with `AfterCommit` `ModelEvent` publication and automatic parent `updated_at` propagation via `db:"touches=..."`.
  - **Pillar 3 — Rich Eloquent Query Builder, Global Scopes, Aggregates, Keyset Cursor Pagination, `ChunkById` & Streaming Iterators**:
    - `RegisterGlobalScope[T](db, name, scope)` and `WithoutGlobalScopes(names...)`.
    - `OrWhere`, `WhereGroup`, `OrWhereGroup`, `WhereBetween`, `WhereNotBetween`, `WhereNull`, `WhereNotNull`, `WhereNotIn`, `WhereDate`, `Latest`, `Oldest`, `When`, `Unless`.
    - `FindOrFail`, `FirstOrFail`, `FirstOrNew`, `FirstOrCreate`, `UpdateOrCreate`, `Upsert`, `CreateMany`, `InsertOrIgnore`, `Increment`, `Decrement`, `Exists`, `DoesntExist`, `Sum`, `Avg`, `Min`, `Max`.
    - Rich typed plucking & single-column extraction: `Pluck`, `PluckStrings`, `PluckInts`, `PluckFloat64s`, `PluckMap`, `PluckStringMap`, `Value`, `ValueString`, `store.Pluck[T, V]`, and `store.PluckKeyed[T, K, V]` (supporting struct columns, casts, `WithCount`, and `Appends()` virtual attributes).
    - Bidirectional composite tuple keyset pagination: `CursorPaginate` and `CursorPaginateBefore` (`CursorPageResult[T]` with `NextCursor`, `PrevCursor`, `HasMore`, `HasPrev`, and `(orderCol, primaryKey)` tie-breaking).
    - Bounded & mutation-safe batch processing and Go `iter.Seq2[T, error]` streaming iterators: `Chunk`, `ChunkById`, `ChunkByIdDesc`, `Each`, `EachById`, `Stream`, `Cursor`, `Lazy`, `LazyById`, `LazyByIdDesc`, and `ErrStopChunk`.
  - **Pillar 4 — Attribute Casts, AES-256-GCM Encrypted Columns, Optimistic Locking & `$hidden`/`$appends` Serialization**:
    - Declarative `db:"..."` casts: `cast=json`, `cast=encrypted` / `encrypted` (transparent AES-256-GCM encryption-at-rest via `db.SetEncryptionKey(key)`), `cast=lowercase`, `cast=uppercase`, and `cast=trim`.
    - Optimistic concurrency control (`db:"version"`) returning `ErrOptimisticLock` on stale writes.
    - Attribute dirty tracking (`DirtyChanges`: `IsDirty`, `IsClean`, `ChangedColumns`, `Original`, `Current`, `DiffMap`, `DiffModels[T]`).
    - Safe serialization (`ToMap[T]`, `ToJSON[T]`, `SliceToMaps[T]`) omitting `db:"hidden"` columns and merging computed `AppendsProvider` (`Appends() map[string]any`) attributes.
- **Embedded SQL Engine & `database/sql` Driver (`"rawgo"`, `db.OpenSQL()`, `ExecSQL`, `QuerySQL`)**:
  - Full zero-dependency SQL tokenizer, parser, and relational executor supporting `CREATE TABLE`, `ALTER TABLE ADD COLUMN`, `DROP TABLE`, `INSERT ... VALUES (...) RETURNING ...`, `UPDATE`, `DELETE`, `SELECT DISTINCT ... FROM ... INNER/LEFT JOIN ... WHERE ... GROUP BY ... HAVING ... ORDER BY ... LIMIT ... OFFSET ...`, aggregates (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`), positional parameters (`?` and `$1`), and `database/sql` transactions (`BeginTx`, `Commit`, `Rollback`).
- **Native PostgreSQL v3.0 Wire-Protocol Driver (`"rawgo-postgres"`, `TestPGServer`)**:
  - Pure standard-library `database/sql` driver speaking the PostgreSQL v3.0 wire protocol (`196608`) over TCP/TLS with Cleartext, MD5, and **SCRAM-SHA-256** (`AuthenticationSASL` `10`/`11`/`12`, PBKDF2-HMAC-SHA256) authentication, plus an in-process `TestPGServer` protocol fixture backed by `store.DB`.
- **Schema Blueprint DSL, Model Factories & Idempotent Seeders**:
  - Fluent Laravel-style `db.Schema().Create(ctx, "table", func(t *store.Blueprint) { ... })`, `Table`, `DropIfExists`, `HasTable`.
  - Generic `store.NewFactory[T](db, fn).State(...).Count(n).Create(ctx)` and idempotent `store.NewSeederRunner(db).Register(...).Run(ctx)` tracked in `_database_seeders`.
- **Database Evolution (`Migrator`)**: Ordered forward (`Up`) and reversible (`Down`) migrations running atomically with `_schema_migrations` ledger updates, SHA-256 checksum verification, idempotent repeat runs, and `DB.Compact(ctx)` online WAL checkpointing.
- **Typed Changesets, Query Plan Inspection & Query-Count Diagnostics (`changeset_explain_aftercommit.go`)**:
  - Explicit `Changeset[T]` (`Cast`, `ValidateRequired`, `ValidateLength`, `ValidateNumber`, `PatchMap`, `InsertMap`) distinguishing omitted patch fields, explicit zero values, `NULL`, and defaults without mutating shared query branches (`ModelQuery[T]` is Copy-On-Write safe across branches).
  - Inspectable query execution plans (`ExplainModelQuery`) reporting index lookup vs. full table scan steps, bounded query-count budget guards (`WithQueryBudget` surfacing N+1 regressions deterministically), and post-commit `Tx.AfterCommit` / `Tx.AfterRollback` hooks guaranteeing domain/outbox events fire only after durable transaction commit.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
