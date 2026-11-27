# Safe Database Evolution & Operator Runbook — `rawgo-sql`

`rawgo-sql` provides a standalone programmatic [`Migrator`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/sql/migrate.go) API and a zero-dependency standalone CLI ([`cmd/rawgo-sql`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/sql/cmd/rawgo-sql/main.go)) built on that exact API.

## 1. Migration File Conventions & Directives

`LoadMigrationsFS(fsys, dir)` loads `<version>_<name>.up.sql` and optional `<version>_<name>.down.sql` files from any `io/fs.FS` (`os.DirFS` or `embed.FS`), sorting deterministically by `Version` ascending.

Optional SQL header directives at the top of `.up.sql` / `.down.sql`:
- `-- rawgo:transaction=false`: Executes statements outside a SQL `BEGIN`/`COMMIT` wrapper (required for PostgreSQL `CREATE INDEX CONCURRENTLY`, `ALTER TYPE ... ADD VALUE`, or explicit non-transactional MySQL/MariaDB DDL).
- `-- rawgo:irreversible=true`: Marks the migration irreversible so `Down` refuses automatic rollback (`ErrIrreversibleMigration`) unless `AllowIrreversible: true` (`--allow-irreversible`) is explicitly supplied alongside valid `DownSQL`.

## 2. Session-Pinned Concurrency Locking

Concurrent migration processes are serialized using a **single dedicated `*rawsql.Conn` (`*sql.Conn`) session** held for the entire lock-and-apply window:
- **MySQL 8.4 & MariaDB 12.3**: `SELECT GET_LOCK(?, ?)` and `SELECT RELEASE_LOCK(?)` on the same pinned connection (lock names exceeding 64 bytes are deterministically SHA-256 shortened to satisfy MySQL 8.4's 64-character `GET_LOCK` limit).
- **PostgreSQL**: Session-level `SELECT pg_try_advisory_lock($1)` polled with bounded backoff up to `LockTimeout` (`15s` default), paired with `pg_advisory_unlock($1)` on the same pinned connection.

If another migrator holds the lock past `LockTimeout`, `Up`/`Down` fails cleanly with `ErrMigrationLockTimeout` (`KindLockTimeout`).

## 3. Transactional vs. Non-Transactional DDL Reality

### PostgreSQL
PostgreSQL supports transactional DDL for most schema changes. Unless `DisableTransaction: true` is set, `Migrator` executes all statements of a migration plus the `_rawgo_sql_migrations` history insert atomically inside a single SQL transaction.

### Oracle MySQL 8.4 & MariaDB 12.3 (Implicit DDL Commit)
MySQL and MariaDB **implicitly commit any active transaction whenever DDL (`CREATE`, `ALTER`, `DROP`, `RENAME`, `TRUNCATE`) executes**. Wrapping multi-statement MySQL DDL in `BEGIN ... ROLLBACK` does **not** roll back earlier `CREATE`/`ALTER` statements if statement #2 fails.

To handle this honestly without pretending MySQL DDL is atomic:
1. Before executing statement `0` on a non-transactional DDL backend (or when `DisableTransaction: true`), `Migrator` writes a durable pre-intent row into `_rawgo_sql_migrations` with `state = 'applying'` and updates `statement_index` after each statement completes.
2. If statement `k` fails (or the process/network crashes mid-migration), `Migrator` records `state = 'failed_uncertain'` (or leaves `applying` on hard crash) with `statement_index` and redacted `error_summary`.
3. Every subsequent `Migrator.Up` or `Migrator.Down` checks `_rawgo_sql_migrations` first and **halts immediately with `ErrDirtyMigration` (`KindDirtyMigration`)** rather than blindly re-running non-idempotent DDL against a half-mutated schema.

> **MySQL 8.4 Trigger Note**: When binary logging is enabled (the default in MySQL 8.4), creating triggers from a non-`SUPER` migration account requires `log_bin_trust_function_creators = 1` (or `SYSTEM_VARIABLES_ADMIN` / `SUPER`).

## 4. Dirty-State Recovery Runbook

When `Migrator.Up` or `rawgo-sql status` reports `applying`, `rolling_back`, or `failed_uncertain`:

1. **Inspect exact progress**:
   ```bash
   rawgo-sql status --dsn "$RAWGO_SQL_DSN" --dir ./migrations
   ```
   Check `version`, `statement_index`, `total_statements`, and `error_summary`.
2. **Inspect live database schema** (`SHOW TABLES`, `SHOW CREATE TABLE ...`, `\d ...`) against the `.up.sql` file up to `statement_index + 1` (remembering that if the connection dropped mid-statement, statement `statement_index` itself may or may not have completed on the server).
3. **Reconcile manually**:
   - **Option A (Finish forward)**: Manually apply the remaining statements of that version so the schema matches the end of `.up.sql`, then mark the version applied:
     ```bash
     rawgo-sql resolve-dirty --dsn "$RAWGO_SQL_DSN" --dir ./migrations \
       --version 0003 --mark-applied --note "completed remaining index creation" --confirm
     ```
   - **Option B (Clean up backward)**: Manually drop/revert the partial DDL objects created by statements `0..statement_index`, then clear the dirty history row so `up` can run a fixed migration cleanly:
     ```bash
     rawgo-sql resolve-dirty --dsn "$RAWGO_SQL_DSN" --dir ./migrations \
       --version 0003 --mark-rolled-back --note "dropped partial table" --confirm
     ```

## 5. Production Zero-Downtime Guidance (Expand / Contract)

- **Backups First**: Always verify point-in-time recovery / snapshot backups before running destructive or irreversible migrations.
- **Expand / Contract Pattern**: Never rename or drop a column read by currently running application pods in the same release.
  1. *Expand*: Add nullable column / new table (`v1` code ignores unmapped columns when `AllowUnmappedColumns` is set on legacy queries or selects explicit column lists — **always project explicit column lists in `Select(...)` rather than `SELECT *`**).
  2. *Dual-Write & Backfill*: Deploy `v2` code writing both columns; backfill historical rows in bounded batches (`LIMIT 1000` loops outside long-held DDL locks) rather than single multi-million-row `UPDATE` statements inside a migration file.
  3. *Contract*: Switch reads to the new column, then drop the obsolete column in a subsequent release.
- **Brownfield Baselines**: Use `Migrator.Baseline(ctx, throughVersion, true)` (`rawgo-sql baseline --through <ver> --confirm`) to record existing schema versions without re-executing initial `CREATE TABLE` scripts.
