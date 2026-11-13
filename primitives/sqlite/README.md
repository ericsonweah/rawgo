# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.3.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, Full-Text Search (`FTS5`) virtual table engine, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database and `<db>-wal` files created by `primitives/sqlite` — including databases containing triggers, views, and FTS virtual tables — pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 tools without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1, big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), storage-class ordering, and column type affinities |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, crash-safe hot rollback journal (`<file>-journal`), freelist trunk/leaf reuse, and multi-page overflow chains |
| Table & Index B-Trees | `btree.go` | Table B+Trees (`0x0d` leaf, `0x05` interior) and Index B-Trees (`0x0a` leaf, `0x02` interior), Page 1 `100`-byte offset adjustment, multi-level splitting, interior divider deletion, empty-leaf rebalancing, prefix range scans, and full `freeBTree` reclamation |
| Catalog, `ALTER TABLE` & Enforced Foreign Keys | `schema.go`, `alter_fk.go` | Page 1 `sqlite_schema`, `sqlite_autoindex_<table>_<n>`, `sqlite_sequence`, `ALTER TABLE` (`ADD COLUMN`, `RENAME TO`, `RENAME COLUMN`, `DROP COLUMN`), runtime Foreign Key enforcement (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `PRAGMA foreign_key_check`, and structural/logical `IntegrityCheck()` |
| Triggers, Views & `RAISE` Control Flow | `triggers.go` | `CREATE/DROP TRIGGER` (`BEFORE`, `AFTER`, `INSTEAD OF` on `INSERT`, `UPDATE [OF ...]`, `DELETE` with `WHEN` guards), `OLD.*`/`NEW.*` pseudo-records (with auto-assigned `NEW.rowid`/PK in `AFTER INSERT`), `RAISE(IGNORE\|ABORT\|FAIL\|ROLLBACK)`, `PRAGMA recursive_triggers` (`maxTriggerDepth = 32`), and `CREATE/DROP VIEW` |
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go` | `CREATE VIRTUAL TABLE ... USING fts5(...)` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`) passing `/usr/bin/sqlite3` `PRAGMA integrity_check`, `MATCH` boolean/phrase/prefix/column queries, Okapi `bm25()`, `highlight()`, and `snippet()` |
| Multi-Database `ATTACH` & Cross-DB SQL | `attach.go` | `ATTACH [DATABASE] expr AS schema` / `DETACH [DATABASE] schema`, `main` (`0`) + lazy `temp` (`1`) + up to `MaxAttachedDatabases = 10` schemas, `PRAGMA database_list`, cross-database DDL/DML/`JOIN`s (`schema.tbl.col`), and atomic multi-database `BEGIN`/`COMMIT`/`ROLLBACK`/`SAVEPOINT` coordination |
| SQL Lexer, AST, Parser, Planner & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser and planner supporting CTEs (`WITH` / `WITH RECURSIVE`), compound queries (`UNION [ALL]` / `INTERSECT` / `EXCEPT`), Window Functions (`OVER (...)`), upserts, `RETURNING`, and `?`/`?N`/`$1..$N`/`:name`/`@name` parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.3.0"`), `OpenEngine`, `InspectFile` (`FileReport` with `Tables`, `Indexes`, `Triggers`, `Views`, `VirtualTables`, `WALSummary`), `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 1. Standard `database/sql` Driver (`"rawgo-sqlite"`) with WAL, Triggers, FTS5 & `ATTACH DATABASE`

```go
db, err := sqlite.Open("/path/to/app.sqlite") // or ":memory:"
if err != nil {
    return err
}
defer db.Close()

_, _ = db.ExecContext(ctx, `
    PRAGMA journal_mode = WAL;
    PRAGMA foreign_keys = ON;

    CREATE TABLE articles (id INTEGER PRIMARY KEY, title TEXT NOT NULL, body TEXT NOT NULL);
    CREATE VIRTUAL TABLE articles_fts USING fts5(title, body, tokenize = 'porter');

    CREATE TRIGGER trg_articles_ai AFTER INSERT ON articles BEGIN
        INSERT INTO articles_fts(rowid, title, body) VALUES (NEW.id, NEW.title, NEW.body);
    END;
`)

_, _ = db.ExecContext(ctx, `ATTACH DATABASE ? AS archive`, "/path/to/archive.sqlite")
```

### 2. Direct Engine & Binary File Inspector (`v0.3.0`)

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
if err != nil {
    return err
}
defer eng.Close()

msgs, err := eng.IntegrityCheck() // []string{"ok"}

report, err := sqlite.InspectFile("/path/to/app.sqlite")
// report.Triggers, report.Views, report.VirtualTables, report.JournalMode, report.IntegrityOK
```

---

## SQL Support Matrix (`v0.3.0`)

- **Triggers & Views (`v0.3.0`)**:
  - `CREATE TRIGGER [IF NOT EXISTS] [schema.]name (BEFORE | AFTER | INSTEAD OF) (INSERT | UPDATE [OF col1, ...] | DELETE) ON tbl_or_view [FOR EACH ROW] [WHEN expr] BEGIN stmt1; ... END`
  - `DROP TRIGGER [IF EXISTS] [schema.]name` (plus automatic trigger cleanup when a parent table or view is dropped)
  - `OLD.col` / `OLD.rowid` and `NEW.col` / `NEW.rowid` across `WHEN` guards and `INSERT` / `UPDATE` / `DELETE` / `SELECT` trigger body statements
  - `RAISE(IGNORE)`, `RAISE(ABORT, msg)`, `RAISE(FAIL, msg)`, and `RAISE(ROLLBACK, msg)`
  - `PRAGMA recursive_triggers [= ON | OFF | 1 | 0 | TRUE | FALSE]` (defaults to `OFF`, with `maxTriggerDepth = 32` loop guard when `ON`)
  - `CREATE VIEW [IF NOT EXISTS] [schema.]name [(cols...)] AS SELECT ...` and `DROP VIEW [IF EXISTS] [schema.]name` (expandable in `FROM`/`JOIN` and writable via `INSTEAD OF` triggers)
- **Full-Text Search Virtual Tables (`v0.3.0`)**:
  - `CREATE VIRTUAL TABLE [IF NOT EXISTS] [schema.]name USING fts5(col1, col2 UNINDEXED, ..., tokenize = 'porter' | 'unicode61' | 'ascii')` (also `USING fts(...)` and `USING rawgo_fts(...)`)
  - Durable B-Tree shadow storage (`<name>_content`, `<name>_doclen`, `<name>_postings`, `<name>_meta`) participating atomically in transactions, savepoints, and `-wal` checkpoints while passing `/usr/bin/sqlite3` `PRAGMA integrity_check` (`ok`)
  - `MATCH` query syntax: implicit `AND`, explicit `AND` / `OR` / `NOT`, parenthesized boolean groups, exact phrases (`"blue green rollout"`), prefix wildcards (`roll*`), and column filters (`title:quantum`, `title:"zero trust"`)
  - Ranking & snippet functions: `bm25(vtab [, w0, w1, ...])` (negative Okapi BM25 score matching SQLite FTS5 sort order), `highlight(vtab, colIdx, openTag, closeTag)`, and `snippet(vtab, colIdx, openTag, closeTag, ellipsis, maxTokens)`
- **Multi-Database `ATTACH` / `DETACH` (`v0.3.0`)**:
  - `ATTACH [DATABASE] expr AS schema_name` and `DETACH [DATABASE] schema_name` (`main`, `temp`, and up to `10` attached databases; `PRAGMA database_list`)
  - Schema-qualified DDL, cross-database DML (`INSERT INTO archive.orders SELECT * FROM main.orders`), cross-database `JOIN`s (`schema.tbl.col`), `PRAGMA [schema.]table_info` / `integrity_check`, and coordinated multi-DB `BEGIN` / `COMMIT` / `ROLLBACK` / `SAVEPOINT`
- **WAL Concurrency, Foreign Keys, CTEs & Window Functions (`v0.1.0`–`v0.2.0`)**:
  - `PRAGMA journal_mode = WAL | DELETE | TRUNCATE | MEMORY`, concurrent non-blocking WAL snapshot readers, `PRAGMA wal_checkpoint(PASSIVE | FULL | RESTART | TRUNCATE)`
  - `ALTER TABLE` (`ADD COLUMN`, `RENAME TO`, `RENAME COLUMN`, `DROP COLUMN`), enforced `PRAGMA foreign_keys = ON` (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), and `PRAGMA foreign_key_check`
  - `WITH` / `WITH RECURSIVE` CTEs, `UNION [ALL]` / `INTERSECT` / `EXCEPT`, partitioned/framed SQL Window Functions (`ROW_NUMBER`, `RANK`, `DENSE_RANK`, `NTILE`, `LAG`, `LEAD`, `FIRST_VALUE`, `LAST_VALUE`, `NTH_VALUE`, windowed aggregates), upserts (`ON CONFLICT DO UPDATE`), and `RETURNING`

---

## Known Limitations

- Concurrent WAL snapshot coordination is shared in-process across `*sql.DB` / `*Engine` handles (`<db>-wal` binary format is 100% compatible with `/usr/bin/sqlite3`, while cross-process shared-memory `-shm` lock tables are not created).
- Database text encoding is UTF-8 (`1`); UTF-16LE/BE databases are not supported.
- Single active writer per database; `WITHOUT ROWID` tables and `RTree` spatial virtual tables are not implemented.
