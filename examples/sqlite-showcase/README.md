# `github.com/ericsonweah/rawgo/examples/sqlite-showcase` (`v0.3.0`)

Standalone Go application demonstrating direct consumption of `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.3.0`) via standard `database/sql` (`"rawgo-sqlite"`) and `sqlite.InspectFile` with zero third-party dependencies (`CGO_ENABLED=0`).

## Capabilities Demonstrated

1. **WAL Mode, Snapshot Isolation & Savepoints**:
   - Enables `PRAGMA journal_mode = WAL`, inserts `1,050` orders inside an active write transaction while a concurrent read-only snapshot (`sql.TxOptions{ReadOnly: true}`) reads the pre-commit snapshot (`0` orders) without blocking, exercises nested `SAVEPOINT` / `ROLLBACK TO` / `RELEASE`, and checkpoints back to the binary SQLite3 file via `PRAGMA wal_checkpoint(TRUNCATE)`.
2. **Schema Evolution, Foreign Keys & Views**:
   - Evolves `warehouses` with `ALTER TABLE` (`ADD COLUMN`, `RENAME COLUMN`, `DROP COLUMN`), enforces `PRAGMA foreign_keys = ON` (`ON DELETE CASCADE`), and queries `CREATE VIEW v_flagship_warehouses`.
3. **SQLite Triggers & `RAISE(...)` Guards (`v0.3.0`)**:
   - Enforces non-negative stock invariants via `BEFORE INSERT ... SELECT RAISE(ABORT, ...)` and automatically records `INSERT` and `ON CONFLICT DO UPDATE` stock mutations into `inventory_audit` via `AFTER INSERT` and `AFTER UPDATE OF stock` triggers.
4. **Pure-Go Full-Text Search (`FTS5`) Virtual Tables (`v0.3.0`)**:
   - Automatically indexes `catalog_docs` into `CREATE VIRTUAL TABLE catalog_fts USING fts5(..., tokenize = 'porter')` via an `AFTER INSERT` trigger (`NEW.id`), then executes Porter-stemmed boolean `MATCH` queries ranked by `bm25(...)` with `highlight(...)` and `snippet(...)`.
5. **`ATTACH DATABASE` Cross-Database Archival (`v0.3.0`)**:
   - Attaches a second on-disk SQLite3 file (`ATTACH DATABASE ? AS archive`), copies high-value orders (`amount_cents >= 21000`) inside a coordinated multi-database transaction (`INSERT INTO archive.high_value_orders SELECT ... FROM main.orders JOIN main.v_flagship_warehouses`), executes a cross-database `JOIN`, detaches cleanly, and verifies both `.sqlite` files pass `sqlite.InspectFile` and `/usr/bin/sqlite3 <db> "PRAGMA integrity_check;"` (`ok`).

## Run & Verify

```sh
cd examples/sqlite-showcase
go run .
go test -race -count=1 ./...
```
