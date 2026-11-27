// Package rawsql implements rawgo-sql: RawGo's standalone, zero-third-party-dependency
// SQL persistence primitive built directly on Go's standard database/sql and
// database/sql/driver contracts.
//
// Architectural Guarantees:
//
//  1. Zero Third-Party Dependencies: Uses exclusively the Go standard library.
//     No CGo, no golang.org/x packages, no vendored drivers, no external code
//     generators, and no shelling out to database CLI clients.
//  2. Zero Import Side Effects: Importing github.com/ericsonweah/rawgo/primitives/sql opens no
//     network sockets, starts no background goroutines, runs no migrations, and
//     mutates zero global state.
//  3. Native Go Interoperability: Reuses standard *sql.DB connection pooling,
//     *sql.Conn session pinning, *sql.Tx transactions, context.Context,
//     sql.Scanner, and driver.Valuer without introducing an overlapping pool or
//     a mandatory universal base model.
//  4. Explicit Handle Ownership:
//     - Open(cfg) validates configuration and constructs an OWNED *sql.DB pool
//     without establishing a network connection. OpenAndVerify(ctx, cfg) (or
//     calling Ping(ctx)) establishes a verified database connection. Calling
//     Close() on an owned *DB closes its underlying *sql.DB.
//     - FromSQL(sqlDB, dialect) wraps an existing caller-supplied *sql.DB as a
//     BORROWED handle (IsBorrowed() == true). Calling Close() releases only
//     rawgo-sql statement-cache resources and never closes the caller's *sql.DB.
//     - FromConn and FromTx likewise wrap caller-owned *sql.Conn and *sql.Tx
//     handles without assuming close ownership, whereas db.Conn(ctx) and
//     db.BeginTx(ctx, opts) create owned handles whose Close/Rollback belongs
//     to the caller (or to WithTx).
//  5. Concurrency Guarantees:
//     - *DB is safe for concurrent use by multiple goroutines.
//     - *Conn and *Tx represent a single database session/transaction and serialize
//     execution on that session; callers should not issue overlapping operations
//     while streaming unread *Rows on the same *Conn or *Tx.
//     - SelectQuery, InsertQuery, UpdateQuery, and DeleteQuery builders use
//     copy-on-write cloning on every fluent builder method, so a base query
//     value may be safely shared and specialized concurrently across goroutines.
package rawsql
