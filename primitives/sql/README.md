# `rawgo-sql` (`github.com/ericsonweah/rawgo/primitives/sql`) — `v0.4.0`

`rawgo-sql` is RawGo's self-contained, **100% zero-third-party-dependency** SQL persistence primitive (`CGO_ENABLED=0`, Go standard library only). It extends `database/sql` and `database/sql/driver` with pure-Go database wire drivers (including PostgreSQL 14+ Wire Protocol v3 Pipeline Mode and Logical Replication `pgoutput` v1/v2 binary streaming codecs), causal Read-Your-Writes Primary/Replica routing, dialect-honest composable querying, strict reflection-cached mapping with exact `Decimal` support, outcome-aware transactions and savepoints, session-locked schema migrations, and redacted diagnostics.

- **Standalone First**:Zero imports of any sibling RawGo primitive, shared runtime, or MVC package. Importing `github.com/ericsonweah/rawgo/primitives/sql` opens zero connections, starts zero goroutines, and runs zero migrations.
- **Two-Way Standard Library Interop**: Use RawGo's drivers (`rawgo-mysql`, `rawgo-pg`) directly through `database/sql`, or wrap any consumer-supplied `*sql.DB` / `*sql.Conn` / `*sql.Tx` via `rawsql.FromSQL`, `rawsql.FromConn`, and `rawsql.FromTx`.

See also:
- [`SUPPORT_MATRIX.md`](./SUPPORT_MATRIX.md) — Live-verified backends (**Oracle MySQL 8.4.13**, **MariaDB 12.3.3**, **PostgreSQL 18.6**), TLS/`SCRAM-SHA-256-PLUS` auth modes, binary OIDs, `LISTEN`/`NOTIFY`, `COPY`, and limitations.
- [`SECURITY.md`](./SECURITY.md) — Wire parameter binding, identifier validation vs. `*Raw` trust boundaries, TLS anti-downgrade, `SCRAM-SHA-256-PLUS` channel binding, `caching_sha2_password` RSA safety, and secret redaction.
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

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/mysql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

func openDB(ctx context.Context, driverName, dsn string, dialect rawsql.Dialect) (*rawsql.DB, error) {
	return rawsql.OpenAndVerify(ctx, rawsql.Config{
		DriverName:             driverName, // "rawgo-mysql" or "rawgo-pg"
		DSN:                    dsn,
		Dialect:                dialect, // rawsql.MySQL, rawsql.MariaDB, or rawsql.Postgres
		MaxOpenConns:           25,
		MaxIdleConns:           5,
		AcquireTimeout:         5 * time.Second,
		StatementCacheCapacity: 128,
	})
}
```
The caller who creates an owned `*rawsql.DB` owns calling `db.Close()`.

### Borrowed Standard Library Handles (`OpenDB` / `FromSQL` / `FromConn` / `FromTx`)
Wrap an existing `*sql.DB` (including standalone SQLite `database/sql` pools via `rawsql.SQLite` without needing any MVC dialect wrapper):

```go
sqliteDB, err := rawsql.OpenDB(existingSQLiteStdDB, rawsql.SQLite, rawsql.WithStatementCache(64))
// sqliteDB.Close() releases rawgo-sql's statement cache ONLY and NEVER closes existingSQLiteStdDB.
```
`rawsql.ParseDialect` natively recognizes `"mysql"`, `"mariadb"`, `"postgres"`/`"postgresql"`, and `"sqlite"`/`"sqlite3"`/`"rawgo-sqlite"`. `rawsql.SQLite` compiles `?` placeholders, `"identifier"` double-quote quoting, `INTEGER PRIMARY KEY AUTOINCREMENT`, `INSERT`/`UPDATE`/`DELETE ... RETURNING`, `ON CONFLICT (...) DO UPDATE`, `SAVEPOINT`, and `LIMIT ? OFFSET ?` (`LIMIT -1 OFFSET ?` when `OFFSET` is used standalone).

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

## 3. Relational ORM (`Model[T]`, Relationships, Unambiguous Writes & Compiled Plans)

`rawgo-sql` includes a full-featured relational ORM over the exact same `Executor` (`*rawsql.DB`, `*rawsql.Conn`, `*rawsql.Tx`) or caller-owned `*sql.DB` (`rawsql.ModelFromSQL[T](stdDB, rawsql.MySQL)`):

### Ordinary Go Structs & Explicit Overrides
Models are ordinary Go structs with `db` and `rawgo`/`orm` struct tags or programmatic `ModelOption` overrides (`WithTable`, `WithPrimaryKey`, `WithColumnMap`, `WithSoftDeleteColumn`, `WithTenantColumn`, `WithVersionColumn`, `WithFillable`, `WithGuarded`, `WithRelation`):

```go
type Order struct {
	ID            int64                  `db:"id,pk,auto"`
	TenantID      int64                  `db:"tenant_id,tenant"`
	CustomerID    int64                  `db:"customer_id,fillable"`
	OrderNumber   string                 `db:"order_number,fillable"`
	Status        string                 `db:"status,fillable"`
	DiscountCents int64                  `db:"discount_cents,fillable"`
	TaxExempt     bool                   `db:"tax_exempt,fillable"`
	Notes         string                 `db:"notes,fillable"`
	CouponCode    rawsql.Null[string]    `db:"coupon_code,fillable"`
	Total         rawsql.Decimal         `db:"total,fillable"`
	InternalFlag  string                 `db:"internal_flag,guarded"`
	Version       int64                  `db:"version,version"`
	ItemsCount    int64                  `db:"items_count" rawgo:"count_of:Items"`
	Customer      *Customer              `rawgo:"relation:belongs_to,fk:customer_id,ref:id"`
	Items         []OrderItem            `rawgo:"relation:has_many,fk:order_id,ref:id,order:id asc"`
	Tags          []Tag                  `rawgo:"relation:many_to_many,pivot:order_tags,fk:order_id,rfk:tag_id,ref:id,rref:id"`
	CreatedAt     time.Time              `db:"created_at,created_at"`
	UpdatedAt     time.Time              `db:"updated_at,updated_at"`
	DeletedAt     rawsql.Null[time.Time] `db:"deleted_at,soft_delete"`
}

func (Order) TableName() string { return "orders" }
```

### Immutable Query Chaining, Eager Loading, Per-Parent Window Limits & Query Budgets
Every `ModelQuery[T]` method clones on write — base queries and scopes (`Scopes(...)`) can be shared across goroutines and request handlers without leaking predicates or pagination state:

```go
bctx, tracker := rawsql.WithQueryBudget(ctx, 5) // Enforce max 5 SQL round-trips

page, err := rawsql.Model[Order](db).
	ForTenant(tenantID).
	WhereEq("status", "paid").
	WithCount("Items").
	With("Customer", "Tags").
	WithConstrained("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
		return rq.OrderBy("unit_price", rawsql.Desc).PerParentLimit(2) // ROW_NUMBER() OVER (PARTITION BY order_id ...)
	}).
	WhereHas("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
		return rq.WhereEq("sku", "SRV-BLADE-01") // Single SQL EXISTS (...) subquery
	}).
	OrderBy("id", rawsql.Desc).
	Paginate(bctx, 1, 20)
```

### Unambiguous Partial Updates (`Changeset[T]` / `Patch[T]`) & Safety Guards
`Changeset[T]` distinguishes omitted fields from explicit Go zero values (`0`, `false`, `""`), SQL `NULL`, SQL `DEFAULT`, and raw expressions:

```go
patch := rawsql.NewChangeset[Order]().
	Set("discount_cents", int64(0)). // Binds 0 (`discount_cents = ?`)
	Set("tax_exempt", false).        // Binds false (`tax_exempt = ?`)
	Set("notes", "").                // Binds "" (`notes = ?`)
	SetNull("coupon_code").          // Emits `coupon_code = NULL`
	SetDefault("status")             // Emits `status = DEFAULT`

err := rawsql.Model[Order](tx).ForTenant(tenantID).PatchModel(ctx, &order, patch)
```
- **Partial Projection Write Guard**: Calling `ReplaceModel` on a struct hydrated via `.Select(...)` / `.Omit(...)` fails closed with `ErrPartialModelWrite` so unloaded columns are never overwritten with zero values.
- **Mass-Assignment Guard**: `Changeset[T].FromMap(input, allowedCols...)` rejects primary keys, tenant keys, version columns, and `guarded` columns with `ErrMassAssignmentBlocked`.

### Pre-Compiled ORM Plans (`CompiledSelectPlan[T, P]`)
For latency-critical endpoints, `CompileSelectPlan[T, P]` pre-compiles dialect-specific SQL, column-to-struct-field index paths, and a `sync.Pool` scan buffer once at startup, cutting per-query ORM allocations by **~75%**:

```go
plan, err := rawsql.CompileSelectPlan[Order, OrderSummaryDTO](
	rawsql.Model[Order](db).ForTenant(int64(0)).WhereEq("id", int64(0)).Limit(1),
)
summary, err := plan.First(ctx, db, tenantID, orderID, 1)
```

---

## 3. Transactions, Savepoints, Outcome Certainty, & Retries

```go
err := rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
	if _, err := tx.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", newBal, id); err != nil {
		return err // automatic Rollback
	}
	// Intra-transaction savepoint (disclosed partial rollback on the same connection; not an independent tx):
	_ = tx.WithSavepoint(ctx, "audit_attempt", func(spTx *rawsql.Tx) error {
		_, err := spTx.Exec(ctx, "INSERT INTO optional_audit(account_id) VALUES (?)", id)
		return err // rolls back to SAVEPOINT audit_attempt without aborting outer tx (including PostgreSQL 25P02 recovery)
	})
	return nil // Commit(ctx)
})
```

- **Outcome Certainty**: If transport EOF or context cancellation interrupts `COMMIT` after transmission begins, `Commit` returns `ErrUncertainCommit` (`rawsql.IsUncertainOutcome(err) == true`) and **never** mislabels an ambiguous commit as a confirmed rollback.
- **Model-Level After-Commit Observers (`AfterCommitCreate` / `Update` / `Delete` / `Save`)**: Models implementing `AfterCommitCreateHook`, `AfterCommitUpdateHook`, `AfterCommitDeleteHook`, or `AfterCommitSaveHook` — as well as typed `ModelObserver[T]` callbacks registered via `RegisterModelObserver(db, obs)` — automatically route through `RegisterAfterCommit(ctx, exec, ...)`. Inside `*Tx` or savepoint-backed `*NestedTx` (`tx.BeginNested`), committed-change observers fire **only once** after the outermost transaction confirms `Commit` (skipped on `Rollback`, skipped on `ErrUncertainCommit`, and truncated on savepoint `RollbackTo`), while firing immediately after confirmed statement completion on auto-commit `*DB` / `*Conn` handles.
- **Opt-In Transient Conflict Retries**: `rawsql.WithRetryTx` requires `RetryPolicy{IdempotentCallbackConfirmed: true, MaxAttempts: 3}` and retries **only** definite `KindDeadlock` / `KindSerialization` aborts — never `ErrUncertainCommit` or constraint errors.

---

## 4. PostgreSQL v3 Wire Driver Capabilities (`github.com/ericsonweah/rawgo/primitives/sql/postgres`)

`rawgo-pg` provides full production parity alongside `rawgo-mysql`:

- **`SCRAM-SHA-256` & `SCRAM-SHA-256-PLUS` Channel Binding**: Negotiates `SCRAM-SHA-256-PLUS` (`p=tls-server-end-point` per RFC 5929 §4.1 across RSA/ECDSA SHA-256, SHA-384, SHA-512, and Ed25519 leaf certificates) automatically over TLS when advertised (`channel_binding=prefer`, or enforce strictly with `channel_binding=require`), verifying `ServerSignature` via `hmac.Equal`.
- **Extended Query Binary Wire Codec + Bounded LRU Cache**: Encodes and decodes network-byte-order `formatCode = 1` frames for `BOOL`, `BYTEA`, `INT2`/`INT4`/`INT8`, `OID`, `FLOAT4`/`FLOAT8`, `TEXT`/`VARCHAR`/`BPCHAR`, `DATE`, `TIMESTAMP`/`TIMESTAMPTZ`, exact base-10000 `NUMERIC` (`rawsql.Decimal` with zero `float64` loss), `UUID` (`postgres.UUID` / `[16]byte`), `JSON`/`JSONB`, and 1D arrays (`[]T` / `[]*T` / `postgres.Array[T]`), backed by a per-connection LRU statement cache (`MaxCachedStatements = 128`, evicting via `'C'` `Close`).
- **Asynchronous `LISTEN` / `NOTIFY` Pub/Sub**:
  ```go
  listener, err := postgres.DialListener(ctx, dsn)
  if err != nil {
      return err
  }
  defer listener.Close()

  _ = listener.Listen(ctx, "ledger_events")
  _ = listener.Notify(ctx, "ledger_events", `{"tx_id":42}`)
  notif, err := listener.WaitForNotification(ctx) // or select on <-listener.Notifications()
  ```
- **Streaming `COPY IN` / `COPY OUT` & Binary `PGCOPY`**:
  ```go
  // Stream CSV/text or PGCOPY binary over *rawsql.DB, *sql.DB, *rawsql.Conn, or *sql.Conn:
  rowsIn, err := postgres.CopyIn(ctx, db, "COPY ledger_entries (id, code, amount) FROM STDIN WITH (FORMAT csv)", reader)
  rowsOut, err := postgres.CopyOut(ctx, db, "COPY ledger_entries TO STDOUT WITH (FORMAT csv)", writer)

  // Pure-Go PGCOPY ("PGCOPY\n\xff\r\n\x00") binary encoder & decoder:
  payload, err := postgres.EncodeBinaryCopyRows([]uint32{postgres.OIDInt8, postgres.OIDNumeric}, rows)
  decoded, err := postgres.DecodeBinaryCopyRows(payload, []uint32{postgres.OIDInt8, postgres.OIDNumeric})
  ```
- **PostgreSQL 14+ Wire Protocol v3 Extended-Query Pipeline Mode (`v0.4.0`)**:
  Queue `K` Extended-Query operations (`QueueExec`, `QueueQuery`, optional `QueueFlush`) back-to-back onto a buffered writer (reusing cached prepared statements and `formatCode = 1` binary codecs) and execute them in **1 single terminal `Sync` (`'S'`) round-trip**, draining all `K` `PipelineResult` responses in exact FIFO order up to `ReadyForQuery` (`'Z'`). If operation `i` returns an `ErrorResponse` (`'E'`), result `i` records that `*DriverError`, operations `i+1..K-1` are marked with `postgres.ErrPipelineAborted`, and the wire session cleanly resynchronizes at `ReadyForQuery` (`'Z'`) for subsequent pipelines:
  ```go
  pipe, err := postgres.DialPipeline(ctx, dsn) // or postgres.ExecutePipeline(ctx, sqlConnOrDB, ...)
  if err != nil {
      return err
  }
  defer pipe.Close()

  pipe.QueueExec("INSERT INTO ledger_entries (id, amount) VALUES ($1, $2)", int64(101), "250.00")
  pipe.QueueQuery("SELECT id, amount FROM ledger_entries WHERE id = $1", int64(101))
  results, err := pipe.Sync(ctx)
  ```
- **Logical Replication `pgoutput` v1/v2 Binary Stream Codec (`v0.4.0`)**:
  Pure-Go encoder, decoder, and stateful `PGOutputStreamDecoder` for PostgreSQL logical replication CDC streams:
  - Replication CopyData wrappers: `XLogDataFrame` (`'w'`), `StandbyStatusUpdate` (`'r'`), `PrimaryKeepaliveMessage` (`'k'`), and canonical `FormatLSN` (`"0/16B3748"`) / `ParseLSN` with microsecond-exact PostgreSQL `2000-01-01T00:00:00Z` epoch conversion.
  - Full `pgoutput` v1/v2 messages: `PGOutputBegin` (`'B'`), `PGOutputRelation` (`'R'`), `PGOutputInsert` (`'I'`), `PGOutputUpdate` (`'U'` with optional `'K'`/`'O'` old tuple + `'N'` new tuple), `PGOutputDelete` (`'D'`), `PGOutputTruncate` (`'T'`), `PGOutputCommit` (`'C'`), v2 streamed-transaction frames (`'S'`, `'E'`, `'c'`, `'A'`), and `TupleData` column kinds (`'n'` NULL, `'u'` unchanged TOASTed, `'t'` text, `'b'` binary).
  - `PGOutputStreamDecoder` maintains a bounded LRU `RelationID -> PGOutputRelation` schema cache (`DefaultMaxPGOutputRelations = 4096`) to emit schema-hydrated `DecodedChangeEvent` records with column names and typed Go values while rejecting truncated or malformed frames without panicking.

---

## 5. Causal Read-Your-Writes Primary/Replica Router (`*rawsql.ReplicaRouter`, `v0.4.0`)

`*rawsql.ReplicaRouter` implements `rawsql.Executor` and `rawsql.TxStarter` across a Primary `*DB` and `1..N` read-replica `*DB` pools with zero import side effects or background goroutines:

```go
router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
	Primary: primaryDB,
	Replicas: []rawsql.ReplicaEndpoint{
		{Name: "replica-eu-1", DB: rep1DB, Weight: 3, AppliedLSN: 0x16B3700},
		{Name: "replica-eu-2", DB: rep2DB, Weight: 1, AppliedLSN: 0x16B3600},
	},
	FailureThreshold:       3,
	Cooldown:               5 * time.Second,
	FallbackOnReplicaError: true,
})

// 1. Writes, BeginTx, WithForcePrimary(ctx), SELECT ... FOR UPDATE, and write CTEs ALWAYS route to Primary:
_, err = router.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", newBal, acctID)
tok := router.LastPrimaryWriteToken() // or router.AdvancePrimaryToken() / router.AdvancePrimaryTokenTo(lsn)

// 2. Causal Read-Your-Writes fencing: selects ONLY healthy replicas with AppliedToken >= tok,
//    or transparently falls back to Primary (incrementing FallbackToPrimaryCount) for zero stale reads!
acct, err := rawsql.SelectOne[Account](
	rawsql.WithCausalToken(ctx, tok),
	router,
	"SELECT id, email, balance, nickname, updated_at FROM accounts WHERE id = ?",
	acctID,
)

// 3. Feed asynchronous WAL replay progress from replicas and inspect live circuit-breaker telemetry:
router.UpdateReplicaToken("replica-eu-1", tok)
snap := router.Snapshot()
```

- **Smooth Weighted Round-Robin + Lowest In-Flight**: Eligible healthy replicas are selected using GCD-normalized smooth weighted round-robin combined with lock-free normalized in-flight load (`inFlight / weight`).
- **Per-Replica Circuit Breaker**: Consecutive replica failures trip that replica's circuit (`ReplicaCircuitClosed` -> `ReplicaCircuitOpen` -> `ReplicaCircuitHalfOpen` single-flight recovery probe), optionally retrying idempotent read queries once on Primary when `FallbackOnReplicaError: true`.

---

## 6. Standalone Migration CLI (`cmd/rawgo-sql`)

`cmd/rawgo-sql` uses only Go's standard `flag` package and `rawsql.Migrator`:

```bash
cd primitives/sql
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run ./cmd/rawgo-sql status --dsn "$DSN" --dir ./migrations
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run ./cmd/rawgo-sql up     --dsn "$DSN" --dir ./migrations
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run ./cmd/rawgo-sql down   --dsn "$DSN" --dir ./migrations --steps 1
```

---

## 7. Standalone Verification Commands

```bash
cd primitives/sql
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run='^$' -bench='Benchmark(PGPipeline|PGOutput|ReplicaRouter)' -benchmem -benchtime=100ms -count=3 ./...
```
