# `rawgo.local/primitives/sqlite`

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database files created by `primitives/sqlite` pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 tools without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1, big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), storage-class ordering, and column type affinities |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager, `:memory:` mode, crash-safe SQLite hot rollback journal (`<file>-journal` with 512-byte header, page checksums, `fsync` before main-file writes, and automatic rollback recovery on reopen), freelist trunk/leaf reuse, and multi-page overflow chains |
| Table & Index B-Trees | `btree.go` | Table B+Trees (`0x0d` leaf, `0x05` interior) and Index B-Trees (`0x0a` leaf, `0x02` interior), Page 1 `100`-byte offset adjustment, multi-level splitting, interior divider deletion, empty-leaf rebalancing, and full `freeBTree` reclamation |
| Catalog & Integrity Verifier | `schema.go` | Page 1 `sqlite_schema` (`type`, `name`, `tbl_name`, `rootpage`, `sql`), `sqlite_autoindex_<table>_<n>` for `UNIQUE`/non-rowid `PRIMARY KEY`, `sqlite_sequence` for `AUTOINCREMENT`, and structural/logical `IntegrityCheck()` |
| SQL Lexer, AST & Parser | `lexer.go`, `ast.go`, `parser.go` | Hand-written tokenizer and recursive-descent SQL parser with `?`, `?N`, `$1..$N`, `:name`, and `@name` parameter binding |
| Planner & Expression Evaluator | `planner.go`, `eval.go` | Index-accelerated equality seeks (`rowid` and secondary/unique B-Tree indexes), `INNER`/`LEFT`/`CROSS` joins, `GROUP BY`/`HAVING`, aggregates, three-valued SQL `NULL` logic, upserts, `RETURNING`, savepoints, and `PRAGMA`s |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine`, `OpenEngine`, `InspectFile`, `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` implementation |

---

## Public Go API

### 1. Standard `database/sql` Driver (`"rawgo-sqlite"`)

```go
db, err := sqlite.Open("/path/to/app.sqlite") // or ":memory:"
if err != nil {
    return err
}
defer db.Close()
```

Supports `sql.Open("rawgo-sqlite", dsn)`, `sqlite.NewConnector(dsn)`, `db.BeginTx`, prepared statements, `context.Context` cancellation, `LastInsertId()`, and `RowsAffected()`.

### 2. Direct Engine & Binary File Inspector

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
defer eng.Close()

res, err := eng.Exec(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, sku TEXT UNIQUE)`)
qr, err := eng.Query(ctx, `SELECT id, sku FROM items WHERE sku = ?`, "SKU-001")
msgs, err := eng.IntegrityCheck() // []string{"ok"}

report, err := sqlite.InspectFile("/path/to/app.sqlite")
// report.Header, report.PageCount, report.Tables, report.Indexes, report.Pages, report.IntegrityOK
```

---

## SQL Support Matrix

- **DDL**:
  - `CREATE TABLE [IF NOT EXISTS]` with `INTEGER PRIMARY KEY [AUTOINCREMENT]`, `TEXT`, `REAL`, `BLOB`, `NUMERIC`, `BOOLEAN`, `NOT NULL`, `UNIQUE`, `DEFAULT`, `CHECK (...)`, and `REFERENCES ... [ON DELETE CASCADE|SET NULL|RESTRICT]`
  - `DROP TABLE [IF EXISTS]`
  - `CREATE [UNIQUE] INDEX [IF NOT EXISTS] idx ON tbl(col [ASC|DESC], ...)` and `DROP INDEX [IF EXISTS]`
- **DML**:
  - `INSERT [OR IGNORE | OR REPLACE] INTO tbl [(cols...)] VALUES (...), (...) | DEFAULT VALUES | SELECT ...`
  - `ON CONFLICT [(cols...)] DO NOTHING | DO UPDATE SET col = excluded.col | expr [WHERE ...]`
  - `UPDATE tbl SET col = expr, ... [WHERE ...]`
  - `DELETE FROM tbl [WHERE ...]`
  - `RETURNING * | expr [AS alias], ...` on `INSERT`, `UPDATE`, and `DELETE`
- **Queries & Expressions**:
  - `SELECT [DISTINCT] ... FROM ... [[INNER|LEFT|CROSS] JOIN ... ON ...] [WHERE ...] [GROUP BY ...] [HAVING ...] [ORDER BY ... [ASC|DESC] [NULLS FIRST|LAST]] [LIMIT n [OFFSET m]]`
  - Operators: `=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `IS [NOT] NULL`, `IS [NOT] DISTINCT FROM`, `AND`, `OR`, `NOT`, `[NOT] IN (...)`, `[NOT] IN (SELECT ...)`, `[NOT] BETWEEN ... AND ...`, `[NOT] LIKE ... [ESCAPE ...]`, `+`, `-`, `*`, `/`, `%`, `||`, `CASE ... WHEN ... THEN ... ELSE ... END`, `CAST(expr AS type)`
  - Scalar functions: `COALESCE`, `IFNULL`, `NULLIF`, `IIF`, `LOWER`, `UPPER`, `LENGTH`, `OCTET_LENGTH`, `ABS`, `ROUND`, `TRIM`, `LTRIM`, `RTRIM`, `SUBSTR`, `REPLACE`, `TYPEOF`, `HEX`, `SQLITE_VERSION`, `LAST_INSERT_ROWID`, `CHANGES`, `CURRENT_TIMESTAMP`, `CURRENT_DATE`, `CURRENT_TIME`
  - Aggregates: `COUNT(*)`, `COUNT([DISTINCT] col)`, `SUM([DISTINCT] col)`, `TOTAL(col)`, `AVG([DISTINCT] col)`, `MIN(col)`, `MAX(col)`, `GROUP_CONCAT(col [, sep])`
- **Transactions & Pragmas**:
  - `BEGIN [DEFERRED|IMMEDIATE|EXCLUSIVE]`, `COMMIT`, `ROLLBACK`
  - `SAVEPOINT sp`, `RELEASE [SAVEPOINT] sp`, `ROLLBACK TO [SAVEPOINT] sp`
  - `PRAGMA integrity_check`, `PRAGMA table_info(tbl)`, `PRAGMA user_version [= n]`, `PRAGMA foreign_keys [= ON|OFF]`, `PRAGMA page_size`, `PRAGMA page_count`, `PRAGMA freelist_count`, `PRAGMA schema_version`, `PRAGMA encoding`, `PRAGMA journal_mode`

---

## Known Limitations

- Journaling uses SQLite's classic atomic rollback journal (`<file>-journal`, format write/read version `1`/`1`) and `:memory:` mode; Write-Ahead Logging (`WAL` / `-wal` / `-shm`) is not enabled.
- Database text encoding is UTF-8 (`1`); UTF-16LE/BE databases are not supported.
- Single-writer serialized transactions per database instance; `WITHOUT ROWID` tables, `ALTER TABLE`, views, triggers, window functions, CTEs (`WITH`), and virtual tables (e.g. `FTS5`/`RTree`) are not implemented.
