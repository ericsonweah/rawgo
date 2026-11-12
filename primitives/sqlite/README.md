# `rawgo.local/primitives/sqlite` (`v0.2.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Write-Ahead Log (`WAL`) engine, file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database and `<db>-wal` files created by `primitives/sqlite` pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 tools without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1, big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), storage-class ordering, and column type affinities |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, crash-safe hot rollback journal (`<file>-journal`), freelist trunk/leaf reuse, and multi-page overflow chains |
| Table & Index B-Trees | `btree.go` | Table B+Trees (`0x0d` leaf, `0x05` interior) and Index B-Trees (`0x0a` leaf, `0x02` interior), Page 1 `100`-byte offset adjustment, multi-level splitting, interior divider deletion, empty-leaf rebalancing, and full `freeBTree` reclamation |
| Catalog, `ALTER TABLE` & Enforced Foreign Keys | `schema.go`, `alter_fk.go` | Page 1 `sqlite_schema`, `sqlite_autoindex_<table>_<n>`, `sqlite_sequence`, `ALTER TABLE` (`ADD COLUMN`, `RENAME TO`, `RENAME COLUMN`, `DROP COLUMN`), runtime Foreign Key enforcement (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `PRAGMA foreign_key_check`, and structural/logical `IntegrityCheck()` |
| SQL Lexer, AST & Parser | `lexer.go`, `ast.go`, `parser.go` | Hand-written tokenizer and recursive-descent SQL parser supporting CTEs (`WITH` / `WITH RECURSIVE`), compound queries (`UNION [ALL]` / `INTERSECT` / `EXCEPT`), Window Functions (`OVER (...)`), `ALTER TABLE`, and `?`/`?N`/`$1..$N`/`:name`/`@name` parameter binding |
| Planner, CTEs, Windows & Evaluator | `planner.go`, `cte_window.go`, `eval.go` | Index-accelerated equality seeks (`rowid` and secondary/unique B-Tree indexes), `WITH RECURSIVE` fixpoint evaluation with cycle guard, partitioned/framed SQL Window Functions, joins, `GROUP BY`/`HAVING`, upserts, `RETURNING`, savepoints, and `PRAGMA`s |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.2.0"`), `OpenEngine`, `InspectFile` (`FileReport` / `DatabaseSummary` + `WALSummary`), `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` with non-blocking WAL read snapshots |

---

## Public Go API

### 1. Standard `database/sql` Driver (`"rawgo-sqlite"`) with WAL Concurrent Readers

```go
db, err := sqlite.Open("/path/to/app.sqlite") // or ":memory:"
if err != nil {
    return err
}
defer db.Close()

_, _ = db.ExecContext(ctx, `PRAGMA journal_mode = WAL; PRAGMA foreign_keys = ON;`)

// Concurrent snapshot read transaction (never blocks an active WAL writer or other readers):
roTx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
```

### 2. Direct Engine, WAL Codec & Binary File Inspector

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
defer eng.Close()

_, _ = eng.Exec(ctx, `PRAGMA journal_mode = WAL`)
_, _ = eng.Exec(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, sku TEXT UNIQUE)`)
msgs, err := eng.IntegrityCheck() // []string{"ok"}

summary, err := sqlite.InspectFile("/path/to/app.sqlite")
// summary.JournalMode, summary.WALEnabled, summary.WALFrameCount, summary.WAL, summary.IntegrityOK
```

---

## SQL Support Matrix (`v0.2.0`)

- **Journaling, Concurrency & Checkpointing**:
  - `PRAGMA journal_mode [= WAL | DELETE | TRUNCATE | MEMORY]` (sets Page 1 header `WriteVersion=2, ReadVersion=2` in `WAL` mode and restores `1/1` when checkpointing back to `DELETE`)
  - Concurrent non-blocking snapshot readers in `WAL` mode alongside an active single writer
  - `PRAGMA wal_checkpoint[(PASSIVE | FULL | RESTART | TRUNCATE)]` returning `(busy, log, checkpointed)`
- **DDL & Schema Evolution**:
  - `CREATE TABLE [IF NOT EXISTS]` with `INTEGER PRIMARY KEY [AUTOINCREMENT]`, `TEXT`, `REAL`, `BLOB`, `NUMERIC`, `BOOLEAN`, `NOT NULL`, `UNIQUE`, `DEFAULT`, `CHECK (...)`, column `REFERENCES ...`, and table `FOREIGN KEY (...) REFERENCES ...` (`NO ACTION`, `RESTRICT`, `CASCADE`, `SET NULL`, `SET DEFAULT`, `[NOT] DEFERRABLE`)
  - `ALTER TABLE tbl ADD [COLUMN] <col_def>`
  - `ALTER TABLE tbl RENAME TO new_tbl`
  - `ALTER TABLE tbl RENAME [COLUMN] old_col TO new_col`
  - `ALTER TABLE tbl DROP [COLUMN] col_name`
  - `DROP TABLE [IF EXISTS]`, `CREATE [UNIQUE] INDEX [IF NOT EXISTS]`, `DROP INDEX [IF EXISTS]`
- **Enforced Foreign Keys**:
  - `PRAGMA foreign_keys [= ON | OFF | 1 | 0]` (defaults to `0`/`OFF` per SQLite standard)
  - Full child `INSERT`/`UPDATE` parent-key verification and parent `DELETE`/`UPDATE` referential actions (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`) with statement-level atomic rollback
  - `PRAGMA foreign_key_check[(tbl)]` returning `(table, rowid, parent, fkid)` violations
- **CTEs, Compound Queries & Window Functions**:
  - `WITH cte1 AS (...), cte2(a, b) AS (...) SELECT ...` (including subqueries and `INSERT INTO ... WITH ... SELECT ...`)
  - `WITH RECURSIVE name(cols...) AS (<anchor> UNION [ALL] <recursive>) SELECT ...` with deterministic `10,000`-iteration cycle protection
  - Compound queries: `UNION`, `UNION ALL`, `INTERSECT`, `EXCEPT`, and `VALUES (...), (...)`
  - Window functions: `ROW_NUMBER()`, `RANK()`, `DENSE_RANK()`, `NTILE(k)`, `LAG(expr [, offset [, default]])`, `LEAD(expr [, offset [, default]])`, `FIRST_VALUE(expr)`, `LAST_VALUE(expr)`, `NTH_VALUE(expr, n)`, plus windowed `SUM`, `TOTAL`, `COUNT`, `AVG`, `MIN`, `MAX`, `GROUP_CONCAT` with `FILTER (WHERE ...)` and `OVER ([PARTITION BY ...] [ORDER BY ... [ASC|DESC] [NULLS FIRST|LAST]] [ROWS|RANGE BETWEEN <bound> AND <bound>])`
- **DML, Joins, Expressions & Transactions**:
  - `INSERT [OR IGNORE | OR REPLACE]`, `ON CONFLICT (...) DO NOTHING | DO UPDATE SET ...`, `UPDATE`, `DELETE`, and `RETURNING`
  - `INNER`, `LEFT`, and `CROSS` joins, `GROUP BY` / `HAVING`, `CASE`, `CAST`, scalar & aggregate built-ins
  - `BEGIN [DEFERRED|IMMEDIATE|EXCLUSIVE]`, `COMMIT`, `ROLLBACK`, `SAVEPOINT`, `RELEASE`, `ROLLBACK TO`

---

## Known Limitations

- Concurrent WAL snapshot coordination is shared in-process across `*sql.DB` / `*Engine` handles (`<db>-wal` binary format is 100% compatible with `/usr/bin/sqlite3`, while cross-process shared-memory `-shm` lock tables are not created).
- Database text encoding is UTF-8 (`1`); UTF-16LE/BE databases are not supported.
- Single active writer per database; `WITHOUT ROWID` tables, views, triggers, and virtual tables (e.g. `FTS5`/`RTree`) are not implemented.
