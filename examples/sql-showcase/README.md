# `examples/sql-showcase` — Standalone `rawgo-sql` Reference Application

Demonstrates `github.com/ericsonweah/rawgo/primitives/sql` (`v0.2.0`) and its graduated pure-Go wire drivers — `github.com/ericsonweah/rawgo/primitives/sql/mysql` (MySQL 8.4 / MariaDB 12.3) and `github.com/ericsonweah/rawgo/primitives/sql/postgres` (PostgreSQL 14–18) — in an ordinary standalone Go application without RawGo MVC:

1. **Direct `database/sql` Driver Interop**: Connects via `sql.Open("rawgo-mysql", dsn)` or `sql.Open("rawgo-pg", dsn)` (over TLS 1.3 + `SCRAM-SHA-256-PLUS` `p=tls-server-end-point` channel binding) and executes binary-prepared parameterized SQL (`19 + 23 = 42`) without importing `rawsql` handles.
2. **Borrowed `*sql.DB` Composition & Typed Mapping**: Wraps a caller-owned `*sql.DB` via `rawsql.FromSQL`, executes dialect-safe `InsertInto(...).OnConflict(...)` (`ON DUPLICATE KEY UPDATE` on MySQL/MariaDB, `ON CONFLICT (id) DO UPDATE SET ... = EXCLUDED....` on PostgreSQL), maps exact `rawsql.Decimal`, `rawsql.Null[string]`, and `rawsql.JSONColumn[AccountMeta]` (`JSON` / `JSONB`), and proves `borrowedDB.Close()` leaves the caller's `*sql.DB` open.
3. **Transport-Agnostic Transactional Business Service**: Runs exact-decimal ACID transfers (`LedgerService.TransferFunds`) using `WithRetryTx` and deterministic `SELECT ... FOR UPDATE` row locking identically across a `net/http.Handler`, a `flag.FlagSet` CLI command, and a channel-driven background worker.
4. **Embedded Migrations & Dirty-State Recovery**: Applies `//go:embed` SQL migrations via `Migrator.Up` (including `CREATE INDEX CONCURRENTLY` with `-- rawgo:transaction=false` on PostgreSQL), triggers a partial non-transactional DDL failure (`MigrationStateFailedUncertain`), reconciles the partial table, and recovers cleanly via operator-confirmed `Migrator.ResolveDirty`.
5. **Streaming, Out-of-Band Cancellation, `LISTEN`/`NOTIFY`, `COPY`, & Graceful Shutdown**: Streams rows incrementally via `rawsql.StreamBuilder`, cancels an active `SLEEP(5)` / `pg_sleep(5)` via out-of-band `KILL QUERY` / TLS `CancelRequest` (`80877102`) while preserving pool health, verifies asynchronous `LISTEN`/`NOTIFY` (`postgres.DialListener`) and binary `PGCOPY` (`postgres.CopyOut` + `postgres.DecodeBinaryCopyRows`) on PostgreSQL, and closes the owned `rawsql.DB` cleanly.

## Run & Test

If `--dsn` / `RAWGO_SQL_DSN` is omitted, the showcase provisions and tears down an isolated disposable MySQL 8.4, MariaDB, or PostgreSQL 18 instance under `/tmp/rgsql-*` automatically.

```bash
cd examples/sql-showcase
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go run . -dialect mysql
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go run . -dialect postgres
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
```
