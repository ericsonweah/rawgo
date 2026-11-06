# `rawgo-sql` (`rawgo.local/primitives/sql`)

`rawgo-sql` is RawGo's self-contained, **100% zero-third-party-dependency** SQL persistence primitive (`CGO_ENABLED=0`, Go standard library only). It extends `database/sql` and `database/sql/driver` with pure-Go database wire drivers, dialect-honest composable querying, strict reflection-cached mapping with exact `Decimal` support, outcome-aware transactions and savepoints, session-locked schema migrations, and redacted diagnostics.

- **Standalone First**:Zero imports of any sibling RawGo primitive, shared runtime, or MVC package. Importing `rawgo.local/primitives/sql` opens zero connections, starts zero goroutines, and runs zero migrations.
- **Two-Way Standard Library Interop**: Use RawGo's drivers (`rawgo-mysql`, `rawgo-pg`) directly through `database/sql`, or wrap any consumer-supplied `*sql.DB` / `*sql.Conn` / `*sql.Tx` via `rawsql.FromSQL`, `rawsql.FromConn`, and `rawsql.FromTx`.

See also:
- [`SUPPORT_MATRIX.md`](./SUPPORT_MATRIX.md) — Live-verified backends (**Oracle MySQL 8.4.13**, **MariaDB 12.3.3**), protocol-verified experimental PostgreSQL (`rawgo-pg`), TLS/auth modes, data types, and limitations.
- [`SECURITY.md`](./SECURITY.md) — Wire parameter binding, identifier validation vs. `*Raw` trust boundaries, TLS anti-downgrade, `caching_sha2_password` RSA safety, and secret redaction.
- [`MIGRATIONS.md`](./MIGRATIONS.md) — Session-pinned advisory locks, non-transactional MySQL/MariaDB DDL dirty-state tracking, operator recovery runbook, and expand/contract guidance.
- [`PERFORMANCE.md`](./PERFORMANCE.md) — Reproducible live-server layer benchmarks and explicit memory/pool/cache bounds.
- [`ORIGIN_AND_PROVENANCE.md`](./ORIGIN_AND_PROVENANCE.md) & [`PUBLICATION_CHECKLIST.md`](./PUBLICATION_CHECKLIST.md).

---

## 1. Quick Start (Owned vs. Borrowed Handles)

### Owned Pool (`Open` / `OpenAndVerify`)
`Open` validates `Config` and configures `database/sql` pool bounds without dialing the network. `OpenAndVerify` additionally verifies live connectivity, authentication, and TLS via `Ping(ctx)`:

```go
package main

import (
	"context"
	"time"

	rawsql "rawgo.local/primitives/sql"
	_ "rawgo.local/primitives/sql/mysql"
)

func openDB(ctx context.Context, dsn string) (*rawsql.DB, error) {
	return rawsql.OpenAndVerify(ctx, rawsql.Config{
		DriverName:             "rawgo-mysql",
		DSN:                    dsn,
		Dialect:                rawsql.MySQL, // or rawsql.MariaDB
		MaxOpenConns:           25,
		MaxIdleConns:           5,
		AcquireTimeout:         5 * time.Second,
		StatementCacheCapacity: 128,
	})
}
```
The caller who creates an owned `*rawsql.DB` owns calling `db.Close()`.

### Borrowed Standard Library Handles (`FromSQL` / `FromConn` / `FromTx`)
Wrap an existing `*sql.DB` (including external `database/sql` drivers in consuming applications):

```go
borrowed, err := rawsql.FromSQL(existingSQLDB, rawsql.MySQL, rawsql.WithStatementCache(64))
// borrowed.Close() releases rawgo-sql's statement cache ONLY and NEVER closes existingSQLDB.
```

---

## 2. Expressive, Dialect-Honest Querying & Mapping

Structs require no base type or code generation. `rawsql.Decimal` preserves exact base-10 fixed-point values (`DECIMAL(38,18)`) without `float64` rounding, `rawsql.Null[T]` distinguishes `NULL` from Go zero values, and `rawsql.JSONColumn[T]` maps typed JSON columns:

```go
type Account struct {
	ID        int64                   `db:"id"`
	Email     string                  `db:"email"`
	Balance   rawsql.Decimal          `db:"balance"`
	Nickname  rawsql.Null[string]     `db:"nickname"`
	UpdatedAt time.Time               `db:"updated_at"`
}

q := rawsql.Select("id", "email", "balance", "nickname", "updated_at").
	From("accounts").
	WhereEq("status", "active").
	WhereIn("tier", []any{"pro", "enterprise"}). // empty slice compiles safely to 1=0
	OrderBy("id", false).
	Page(1, 50)

accounts, err := rawsql.All[Account](ctx, db, q)
```

- **Full-Table Write Guard**: `rawsql.Update("accounts").Set(...)` and `rawsql.DeleteFrom("accounts")` fail with `ErrUnsafeUnrestrictedWrite` if no `WHERE` clause is present unless `.AllowUnrestricted()` is called explicitly.
- **Incremental Row Streaming**: `rawsql.StreamBuilder[Account](ctx, db, q, func(a Account) error { ... })` processes large result sets row-by-row with bounded memory and deterministic `Rows.Close()` cleanup.

---

## 3. Transactions, Savepoints, Outcome Certainty, & Retries

```go
err := rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
	if _, err := tx.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", newBal, id); err != nil {
		return err // automatic Rollback
	}
	// Intra-transaction savepoint (disclosed partial rollback on the same connection; not an independent tx):
	_ = tx.WithSavepoint(ctx, "audit_attempt", func() error {
		_, err := tx.Exec(ctx, "INSERT INTO optional_audit(account_id) VALUES (?)", id)
		return err // rolls back to SAVEPOINT audit_attempt without aborting outer tx
	})
	return nil // Commit(ctx)
})
```

- **Outcome Certainty**: If transport EOF or context cancellation interrupts `COMMIT` after transmission begins, `Commit` returns `ErrUncertainCommit` (`rawsql.IsUncertainOutcome(err) == true`) and **never** mislabels an ambiguous commit as a confirmed rollback.
- **Opt-In Transient Conflict Retries**: `rawsql.WithRetryTx` requires `RetryPolicy{IdempotentCallbackConfirmed: true, MaxAttempts: 3}` and retries **only** definite `KindDeadlock` / `KindSerialization` aborts — never `ErrUncertainCommit` or constraint errors.

---

## 4. Standalone Migration CLI (`cmd/rawgo-sql`)

`cmd/rawgo-sql` uses only Go's standard `flag` package and `rawsql.Migrator`:

```bash
cd primitives/sql
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run ./cmd/rawgo-sql status --dsn "$DSN" --dir ./migrations
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run ./cmd/rawgo-sql up     --dsn "$DSN" --dir ./migrations
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run ./cmd/rawgo-sql down   --dsn "$DSN" --dir ./migrations --steps 1
```

---

## 5. Standalone Verification Commands

```bash
cd primitives/sql
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
```
