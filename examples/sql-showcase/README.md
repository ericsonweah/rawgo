# `examples/sql-showcase` — Standalone `rawgo-sql` Reference Application

Demonstrates `rawgo.local/primitives/sql` (`v0.1.0`) and its pure-Go `rawgo.local/primitives/sql/mysql` wire driver in an ordinary standalone Go application without RawGo MVC:

1. **Direct `database/sql` Driver Interop**: Connects via `sql.Open("rawgo-mysql", dsn)` and executes binary-prepared parameterized SQL (`SELECT VERSION(), ? + ?`) without importing `rawsql` handles.
2. **Borrowed `*sql.DB` Composition & Typed Mapping**: Wraps a caller-owned `*sql.DB` via `rawsql.FromSQL`, executes dialect-safe `InsertInto(...).OnConflictUpdate(...)`, maps `rawsql.Decimal`, `rawsql.Null[string]`, and `rawsql.JSONColumn[AccountMeta]`, and proves `borrowedDB.Close()` leaves the caller's `*sql.DB` open.
3. **Transport-Agnostic Transactional Business Service**: Runs exact-decimal ACID transfers (`LedgerService.TransferFunds`) using `WithRetryTx` and deterministic `SELECT ... FOR UPDATE` row locking identically across a `net/http.Handler`, a `flag.FlagSet` CLI command, and a channel-driven background worker.
4. **Embedded Migrations & Dirty-State Recovery**: Applies `//go:embed migrations/*.sql` via `Migrator.Up`, triggers a partial non-transactional DDL failure (`MigrationStateDirty`), reconciles the partial table, and recovers cleanly via operator-confirmed `Migrator.ResolveDirty`.
5. **Streaming, Out-of-Band Cancellation, & Graceful Shutdown**: Streams rows incrementally via `rawsql.StreamBuilder`, cancels an active `SELECT SLEEP(5)` via out-of-band `KILL QUERY` while preserving pool health, and closes the owned `rawsql.DB` cleanly.

## Run & Test

If `--dsn` / `RAWGO_SQL_DSN` is omitted, the showcase provisions and tears down an isolated disposable MySQL 8.4 or MariaDB instance under `/tmp/rgsql-ex-*` automatically (never touching port `3306` or `/usr/local/var/mysql`).

```bash
cd examples/sql-showcase
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go run .
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
```
