# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.4.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, `WITHOUT ROWID` clustered Index B-Tree engine, SQLite JSON & `json_each`/`json_tree` runtime, Multi-D `R-Tree` spatial virtual table engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database and `<db>-wal` files created by `primitives/sqlite` — including databases containing `WITHOUT ROWID` clustered tables, secondary indexes, triggers, views, `FTS5` virtual tables, and `R-Tree` spatial virtual tables — pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 tools without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1, big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), JSON subtype propagation, storage-class ordering, and column type affinities |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, crash-safe hot rollback journal (`<file>-journal`), freelist trunk/leaf reuse, and multi-page overflow chains |
| Table, Index & `WITHOUT ROWID` Clustered B-Trees | `btree.go`, `without_rowid.go` | Table B+Trees (`0x0d` leaf, `0x05` interior), Index B-Trees (`0x0a` leaf, `0x02` interior), and exact SQLite3 `WITHOUT ROWID` clustered Index B-Trees (`[PK cols..., non-PK cols...]` + `[indexed cols..., PK cols...]` secondary indexes), PK prefix comparison (`ASC`/`DESC`), upserts, `ALTER TABLE`, Foreign Keys, and full `freeBTree` reclamation |
| SQLite JSON, `->`/`->>` & `json_each` / `json_tree` | `json_ext.go` | Pure-Go ordered JSON DOM, SQLite JSON path parser (`$.a.b[0]`, `$[#-1]`, `$[#]`), scalar JSON functions (`json`, `json_valid`, `json_type`, `json_extract`, `json_array`, `json_object`, `json_array_length`, `json_quote`, `json_set`, `json_insert`, `json_replace`, `json_remove`), `->` / `->>` operators, `json_group_array` / `json_group_object` aggregates, and lateral correlated `json_each` / `json_tree` table-valued functions |
| Multi-D `R-Tree` Spatial Virtual Tables | `rtree.go` | `CREATE VIRTUAL TABLE ... USING rtree(id, min0, max0, ...)` (`1 <= D <= 5` dimensions), Guttman (1984) Quadratic-Split hierarchical bounding-box directory & `CondenseTree` underflow reinsertion persisted in real B-Tree shadow tables (`_rowid`, `_nodes`, `_meta`), $O(\log_M N + K)$ overlap & containment subtree pruning, and `rtree_area()` / `rtree_intersects()` |
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go` | `CREATE VIRTUAL TABLE ... USING fts5(...)` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`), `MATCH` boolean/phrase/prefix/column queries, Okapi `bm25()`, `highlight()`, and `snippet()` |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema`, `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` |
| SQL Lexer, AST, Parser, Planner & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser and planner supporting CTEs (`WITH` / `WITH RECURSIVE`), compound queries (`UNION [ALL]` / `INTERSECT` / `EXCEPT`), Window Functions (`OVER (...)`), lateral table-valued joins, upserts, `RETURNING`, and `?`/`?N`/`$1..$N`/`:name`/`@name` parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.4.0"`), `OpenEngine`, `InspectFile` (`FileReport` with `TableReport.WithoutRowID`, `Indexes`, `Triggers`, `Views`, `VirtualTables`, `WALSummary`), `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 1. Standard `database/sql` Driver (`"rawgo-sqlite"`) with `WITHOUT ROWID`, JSON & `R-Tree`

```go
db, err := sqlite.Open("/path/to/app.sqlite?_journal_mode=WAL&_foreign_keys=on")
if err != nil {
    return err
}
defer db.Close()

_, _ = db.ExecContext(ctx, `
    CREATE TABLE places (
        tenant_id TEXT,
        place_id  INTEGER,
        attrs     TEXT NOT NULL,
        PRIMARY KEY (tenant_id, place_id DESC)
    ) WITHOUT ROWID;

    CREATE VIRTUAL TABLE place_bounds USING rtree(id, min_lat, max_lat, min_lon, max_lon);
`)

rows, err := db.QueryContext(ctx, `
    SELECT p.place_id, p.attrs ->> '$.name', j.value AS tag
    FROM place_bounds b
    JOIN places p ON p.tenant_id = 'acme' AND p.place_id = b.id
    JOIN json_each(p.attrs, '$.tags') AS j
    WHERE b.max_lat >= ? AND b.min_lat <= ? AND b.max_lon >= ? AND b.min_lon <= ?
`, 37.70, 37.82, -122.52, -122.36)
```

### 2. Direct Engine & Binary File Inspector (`v0.4.0`)

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
if err != nil {
    return err
}
defer eng.Close()

msgs, err := eng.IntegrityCheck() // []string{"ok"}

report, err := sqlite.InspectFile("/path/to/app.sqlite")
// report.Tables[i].WithoutRowID, report.VirtualTables, report.Triggers, report.Views, report.IntegrityOK
```

---

## SQL Support Matrix (`v0.4.0`)

- **`WITHOUT ROWID` Clustered Index B-Tree Tables (`v0.4.0`)**:
  - `CREATE TABLE [IF NOT EXISTS] [schema.]name (...) WITHOUT ROWID` (enforces explicit `PRIMARY KEY`, implicit `NOT NULL` on all PK columns, and rejects `AUTOINCREMENT` and hidden `rowid`/`_rowid_`/`oid` pseudo-columns)
  - Exact SQLite3 binary clustered Index B-Tree (`0x0a` leaf / `0x02` interior) layout `[pk_cols..., non_pk_cols...]` and secondary index layout `[indexed_cols..., extra_pk_cols...]` for 100% bidirectional `/usr/bin/sqlite3` compatibility
  - Full `INSERT` (`OR IGNORE`, `OR REPLACE`, `ON CONFLICT (...) DO NOTHING / DO UPDATE`), exact PK seek & composite PK (`ASC`/`DESC`) prefix range scan, secondary index seeks, `UPDATE` (PK & non-PK columns), `DELETE`, `ALTER TABLE`, triggers, Foreign Keys, WAL checkpoints, and `InspectFile()` (`TableReport.WithoutRowID`)
- **SQLite JSON Functions, `->` / `->>` Operators & Table-Valued Functions (`v0.4.0`)**:
  - Scalar functions: `json(x)`, `json_valid(x)`, `json_type(x [, path])`, `json_extract(x, p1, ...)`, `json_array(...)`, `json_object(...)`, `json_array_length(x [, path])`, `json_quote(x)`, `json_set(...)`, `json_insert(...)`, `json_replace(...)`, and `json_remove(...)` supporting `$.a.b[0]`, `$."quoted.key"`, `$[#-K]`, and `$[#]`
  - Operators: `expr -> path` (JSON text extraction) and `expr ->> path` (SQL scalar extraction) with path, member-key, and integer/negative array index shorthands
  - Aggregates & window aggregates: `json_group_array([DISTINCT] expr)` and `json_group_object(key_expr, val_expr)`
  - Table-valued functions in `FROM` and lateral correlated `JOIN`s (`INNER`, `CROSS`, `LEFT`): `json_each(json [, root_path])` and recursive `json_tree(json [, root_path])` emitting `(key, value, type, atom, id, parent, fullkey, path)`
- **Multi-Dimensional `R-Tree` Spatial Virtual Tables (`v0.4.0`)**:
  - `CREATE VIRTUAL TABLE [IF NOT EXISTS] [schema.]name USING rtree(id, min0, max0 [, ...])` (also `USING rawgo_rtree(...)` and `USING rtree_i32(...)`, `1 <= D <= 5` dimensions, `min <= max` constraint validation)
  - True hierarchical Guttman Quadratic-Split bounding-box directory & `CondenseTree` underflow reinsertion persisted in real B-Tree shadow tables (`<name>_rowid`, `<name>_nodes`, `<name>_meta`) passing `/usr/bin/sqlite3` `PRAGMA integrity_check` (`ok`)
  - $O(\log_M N + K)$ hierarchical subtree pruning for spatial overlap (`max_d >= qMin AND min_d <= qMax`) and containment (`min_d >= qMin AND max_d <= qMax`) queries, `id = ?` point lookups, `JOIN` pushdown, and `rtree_area(...)` / `rtree_intersects(...)` scalar functions
- **Triggers, Views, `FTS5` & Multi-Database `ATTACH` (`v0.3.0`)**:
  - `BEFORE` / `AFTER` / `INSTEAD OF` triggers with `OLD.*`/`NEW.*`, `RAISE(IGNORE|ABORT|FAIL|ROLLBACK)`, `PRAGMA recursive_triggers`, and `CREATE/DROP VIEW`
  - `USING fts5(...)` (`unicode61`, `ascii`, `porter` stemmer, `MATCH` boolean/phrase/prefix/column queries, `bm25()`, `highlight()`, `snippet()`)
  - `ATTACH` / `DETACH DATABASE` (`main`, `temp`, up to `10` attached DBs) with coordinated multi-database transactions
- **WAL Concurrency, Foreign Keys, CTEs & Window Functions (`v0.1.0`–`v0.2.0`)**:
  - `PRAGMA journal_mode = WAL | DELETE | TRUNCATE | MEMORY`, concurrent non-blocking WAL snapshot readers, `PRAGMA wal_checkpoint(...)`
  - `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `WITH [RECURSIVE]` CTEs, Window Functions (`OVER (...)`), upserts, and `RETURNING`

---

## Known Limitations

- Concurrent WAL snapshot coordination is shared in-process across `*sql.DB` / `*Engine` handles (`<db>-wal` binary format is 100% compatible with `/usr/bin/sqlite3`, while cross-process shared-memory `-shm` lock tables are not created).
- Database text encoding is UTF-8 (`1`); UTF-16LE/BE databases are not supported.
- Single active writer per database (`R-Tree` and `FTS5` virtual tables persist via RawGo B-Tree shadow tables `USING rawgo_rtree` / `USING rawgo_fts` so `/usr/bin/sqlite3` validates all B-Trees cleanly via `PRAGMA integrity_check`).
