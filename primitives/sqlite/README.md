# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.7.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Cost-Based Multi-Table Join Optimizer (DP `<= 8`, Greedy `> 8`, `CROSS JOIN` pinning, indexed nested-loop probes), `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Expression Index engine (`CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>`), Covering Index-Only Scan planner (`USING COVERING INDEX`), SQL:2003 Window Analytic & `ROWS` / `RANGE` / `GROUPS` `EXCLUDE` frame runtime (`PERCENT_RANK`, `CUME_DIST`, `EXCLUDE CURRENT ROW | GROUP | TIES | NO OTHERS`, named `WINDOW` chaining), `ANALYZE` (`sqlite_stat1`) cost-based index planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, SQLite JSON & `json_each`/`json_tree` runtime, Multi-D `R-Tree` spatial virtual table engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database and `<db>-wal` files created by `primitives/sqlite` — including databases containing partial and expression indexes, `sqlite_stat1` statistics, `STORED` and `VIRTUAL` generated columns with secondary indexes, compacted `BackupTo` / `VACUUM INTO` snapshots, `WITHOUT ROWID` clustered tables, triggers, views, `FTS5` virtual tables, and `R-Tree` spatial virtual tables — pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 tools without shelling out to any external binary or C library.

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
| Cost-Based Join Optimizer & Index Hints | `v070_join_hints_groups.go` | `ANALYZE` (`sqlite_stat1`) & B-Tree heuristic cost-based multi-table inner-join reordering (bitmask DP for `<= 8` tables, greedy selector for `> 8` tables), `CROSS JOIN` lexical order pinning, `LEFT JOIN` reordering barriers, equivalence-class indexed nested-loop probes, and `INDEXED BY <idx>` / `NOT INDEXED` enforcement across `SELECT`, `JOIN`, `UPDATE`, `DELETE`, and `EXPLAIN QUERY PLAN` |
| Partial & Expression Indexes & Covering Scans | `v060_partial_covering.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover (`IS NOT NULL` & numeric inequality subsumption), expression index matching, covering index-only row reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING COVERING INDEX` |
| `ANALYZE` (`sqlite_stat1`), Generated Columns & Hot Backup | `v050_analyze_gen_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`N avgEq1 ... avgEqK`) collector, automatic `sqlite_stat1` catalog loader & cost-based index candidate selector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator (omitting `VIRTUAL` slots on disk per SQLite3 v3 format), and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser, `sqlite_stat1` cost-based & covering index planner, `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector (`id`, `parent`, `notused`, `detail`), CTEs (`WITH` / `WITH RECURSIVE`), compound queries (`UNION [ALL]` / `INTERSECT` / `EXCEPT`), SQL:2003 Window Functions (`OVER (...)`, `PERCENT_RANK`, `CUME_DIST`, `ROWS` / `RANGE` / `GROUPS` frames, `EXCLUDE` clauses, named `WINDOW` chaining), lateral table-valued joins, upserts, `RETURNING`, and `?`/`?N`/`$1..$N`/`:name`/`@name` parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.7.0"`, `BackupTo`, `TableLookupsLastQuery`), `OpenEngine`, `InspectFile` (`FileReport` with `TableReport.WithoutRowID`, `TableReport.GeneratedColumns`, `TableReport.Stat1Entries`, `Stat1Entries`, `Indexes` (`Partial`, `WhereSQL`), `Triggers`, `Views`, `VirtualTables`, `WALSummary`), `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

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

### 2. Direct Engine, Online Hot Snapshot & Binary File Inspector (`v0.7.0`)

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
if err != nil {
    return err
}
defer eng.Close()

_, _ = eng.Exec(ctx, `ANALYZE;`)
if err := eng.BackupTo(ctx, "/path/to/app-snapshot.sqlite"); err != nil {
    return err
}

msgs, err := eng.IntegrityCheck() // []string{"ok"}

report, err := sqlite.InspectFile("/path/to/app-snapshot.sqlite")
// report.Indexes[i].Partial, report.Indexes[i].WhereSQL, report.Stat1Entries, report.IntegrityOK
```

---

## SQL Support Matrix (`v0.7.0`)

- **Cost-Based Multi-Table Join Reordering & `CROSS JOIN` Pinning (`v0.7.0`)**:
  - Automatic inner-join reordering across `INNER JOIN` and comma-join (`FROM a, b, c`) groups using exact bitmask dynamic programming (`<= 8` tables) and greedy minimum-cost expansion (`> 8` tables) driven by `ANALYZE` (`sqlite_stat1`) prefix selectivity estimates and B-Tree leaf/cell cardinality heuristics when un-analyzed
  - Transitive join-equality propagation and indexed nested-loop probes (`USING INTEGER PRIMARY KEY`, `USING INDEX`, `USING COVERING INDEX`, and `WITHOUT ROWID` clustered primary-key prefix seeks) while preserving lexical `SELECT *` column projection order
  - Explicit `CROSS JOIN` pins lexical join order without reordering (matching SQLite's manual join-order hint idiom); `LEFT [OUTER] JOIN` acts as an outer-join barrier preserving exact NULL-extension and post-join `WHERE` filtering semantics
- **`INDEXED BY <idx>` & `NOT INDEXED` Query Planner Hints (`v0.7.0`)**:
  - Supported across single-table `SELECT`, multi-table `JOIN`s, `UPDATE`, `DELETE`, and `EXPLAIN QUERY PLAN` on both rowid and `WITHOUT ROWID` tables
  - `NOT INDEXED` suppresses secondary indexes, `INTEGER PRIMARY KEY` seeks, `WITHOUT ROWID` clustered PK seeks, and virtual-table index pushdown to force a full scan (`SCAN <table>`)
  - `INDEXED BY <idx>` forces the named secondary index (using bounded `SEARCH` when predicates match, or full-index-scan fallback `SCAN <table> USING [COVERING] INDEX <idx>` including `NULL` key entries when unbounded)
  - Fail-closed SQLite-compatible error semantics: missing indexes and `INDEXED BY` on views, CTEs, virtual tables, or `sqlite_schema` fail with `cannot use index: <idx>`; subqueries and table-valued functions reject hints with syntax errors; forced partial indexes whose `WHERE` predicate is not provably implied by the query fail with `no query solution`
- **SQL:2003 `GROUPS` Window Frames (`v0.7.0`)**:
  - Complete `GROUPS` frame unit (`GROUPS <bound>` and `GROUPS BETWEEN <start> AND <end>`) counting distinct `ORDER BY` peer groups (`UNBOUNDED PRECEDING`, `<N> PRECEDING`, `CURRENT ROW`, `<M> FOLLOWING`, `UNBOUNDED FOLLOWING`), handling `NULL` peers, multi-column `ORDER BY`, `EXCLUDE NO OTHERS | CURRENT ROW | GROUP | TIES`, and named `WINDOW` chaining across all navigation and aggregate window functions

- **Partial Indexes & Expression Index Columns (`v0.6.0`)**:
  - `CREATE [UNIQUE] INDEX [IF NOT EXISTS] name ON tbl(<col_or_expr>, ...) [WHERE <expr>]` on both rowid and `WITHOUT ROWID` tables, persisted verbatim in `sqlite_schema` for 100% `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"` compatibility
  - Deterministic index expression & partial `WHERE` validation (rejecting subqueries, aggregate/window functions, bound parameters, non-deterministic functions, and cross-table references)
  - Selective backfill & DML maintenance across `INSERT`, `UPSERT` (`ON CONFLICT (...) [WHERE <expr>]`), `OR REPLACE` / `OR IGNORE`, `UPDATE` transitions into and out of `idx.Where`, `DELETE`, `ANALYZE`, `VACUUM INTO` / `BackupTo`, `ALTER TABLE`, `IntegrityCheck`, and `InspectFile` (`IndexReport.Partial`, `IndexReport.WhereSQL`)
  - Sound partial-index implication prover (`queryImpliesPartialPredicate`): uses a partial index only when query `WHERE` provably implies `idx.Where` via normalized AST match, conjunction inclusion, `IS NOT NULL` subsumption (`=`, `!=`, `<`, `<=`, `>`, `>=`, `BETWEEN`, non-null `IN (...)`), or numeric inequality subsumption (`amount > 2000` implies `amount > 1000`); matches expression index columns (`LOWER(email) = ?`, `price * qty >= ?`) with `<expr>` EQP formatting
- **Covering Index-Only Scans (`USING COVERING INDEX`, `v0.6.0`)**:
  - Automatically detects when a secondary Index B-Tree on a rowid table covers every column needed across `SELECT`, `WHERE`, `GROUP BY`, `HAVING`, `ORDER BY`, `JOIN ON`, window clauses, and `VIRTUAL` generated column dependencies (using binary-collated index slots + the trailing `rowid` slot, including 0-column queries like `SELECT COUNT(*)`)
  - Reconstructs logical rows directly from Index B-Tree records with **zero** Table B-Tree page lookups (`Engine.TableLookupsLastQuery() == 0`), supporting both `SEARCH <table> USING COVERING INDEX <idx> (<terms>)` and full `SCAN <table> USING COVERING INDEX <idx>`
- **Complete SQL:2003 Window Analytic Functions, `EXCLUDE` Frames & Chaining (`v0.6.0`)**:
  - Analytic ranking functions `PERCENT_RANK()` and `CUME_DIST()` alongside `ROW_NUMBER`, `RANK`, `DENSE_RANK`, `NTILE`, `LAG`, `LEAD`, `FIRST_VALUE`, `LAST_VALUE`, and `NTH_VALUE`
  - Window frame `EXCLUDE NO OTHERS`, `EXCLUDE CURRENT ROW`, `EXCLUDE GROUP`, and `EXCLUDE TIES` enforced across navigation functions (`FIRST_VALUE`, `LAST_VALUE`, `NTH_VALUE`) and all windowed aggregates (`SUM`, `TOTAL`, `COUNT`, `AVG`, `MIN`, `MAX`, `GROUP_CONCAT`, `JSON_GROUP_ARRAY`, `JSON_GROUP_OBJECT`)
  - Named `WINDOW w AS (...)` definitions and multi-hop window chaining (`OVER (w ORDER BY ...)` / `OVER (w ROWS BETWEEN ... EXCLUDE ...)`) with SQLite chaining validation

- **`ANALYZE` & `sqlite_stat1` Cost-Based Index Selection (`v0.5.0`)**:
  - `ANALYZE`, `ANALYZE <schema>`, `ANALYZE <table>`, and `ANALYZE <index>` scan rowid and `WITHOUT ROWID` B-Trees in sorted key order to persist SQLite's canonical `CREATE TABLE sqlite_stat1(tbl,idx,stat)` cardinality strings (`"N avgEq1 avgEq1_2 ... avgEq1_k"`, ceiling integer averages)
  - Automatic loading of `sqlite_stat1` on `OpenEngine` / catalog reload and maintenance across `ANALYZE`, `DROP TABLE`, `DROP INDEX`, and `ALTER TABLE RENAME TO`
  - Unified cost-based index candidate scoring shared across `SELECT`/`UPDATE`/`DELETE` execution and `EXPLAIN QUERY PLAN` (using estimated row cardinality with deterministic tie-breaking for range bounds, unique point lookups, and filter-covering indexes; preserving 100% heuristic compatibility when `sqlite_stat1` is absent)
- **`GENERATED ALWAYS AS (<expr>) [VIRTUAL | STORED]` Computed Columns (`v0.5.0`)**:
  - Column constraint `[GENERATED ALWAYS] AS (<expr>) [VIRTUAL | STORED]` (defaulting to `VIRTUAL` when omitted), dependency-ordered acyclic evaluation, column affinity coercion, `PRAGMA table_info` / `PRAGMA table_xinfo` (`hidden = 2` `VIRTUAL`, `hidden = 3` `STORED`), and secondary indexes on both `VIRTUAL` and `STORED` columns
  - Exact SQLite3 Binary File Format v3 compliance: `STORED` columns occupy physical B-Tree record slots while `VIRTUAL` columns omit physical slots on disk and evaluate dynamically on read and index extraction; implicit `INSERT INTO t VALUES (...)` expects only non-generated columns and direct `INSERT`/`UPDATE` writes to generated columns are rejected
- **Online Consistent Hot Snapshot (`Engine.BackupTo` & `VACUUM INTO`, `v0.5.0`)**:
  - `eng.BackupTo(ctx, dstPath)` and `VACUUM [schema] INTO <expr>` (including bound `?` parameters) acquire a consistent snapshot (lock-free concurrent WAL snapshot in WAL mode, honoring `ctx.Done()` and refusing empty or active open database paths) and atomically materialize a compacted, zero-freelist single-file SQLite3 database via `<dstPath>.tmp` + `os.Rename` preserving all tables (rowid & `WITHOUT ROWID`), generated columns, indexes, views, triggers, virtual tables, `sqlite_sequence`, `sqlite_stat1`, and `PRAGMA user_version`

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
- **Query Plan Inspection (`EXPLAIN` & `EXPLAIN QUERY PLAN`, `v0.4.0+`)**:
  - `EXPLAIN QUERY PLAN <stmt>` and `EXPLAIN <stmt>` emit structured `(id, parent, notused, detail)` plan trees across `SELECT`, `INSERT`, `UPDATE`, `DELETE`, compound `UNION`/`INTERSECT`/`EXCEPT` queries, correlated subqueries, `MATERIALIZE` / `CO-ROUTINE` CTEs and views, `SEARCH ... USING INTEGER PRIMARY KEY` / `USING INDEX` / `USING COVERING INDEX`, `WITHOUT ROWID` clustered primary-key seeks, `SCAN ... VIRTUAL TABLE INDEX` (`FTS5` & `R-Tree`), and `USE TEMP B-TREE FOR ORDER BY / GROUP BY / DISTINCT`.
- **Triggers, Views, `FTS5` & Multi-Database `ATTACH` (`v0.3.0`)**:
  - `BEFORE` / `AFTER` / `INSTEAD OF` triggers with `OLD.*`/`NEW.*`, `RAISE(IGNORE|ABORT|FAIL|ROLLBACK)`, `PRAGMA recursive_triggers`, and `CREATE/DROP VIEW`
  - `USING fts5(...)` (`unicode61`, `ascii`, `porter` stemmer, `MATCH` boolean/phrase/prefix/column queries, `bm25()`, `highlight()`, `snippet()`)
  - `ATTACH` / `DETACH DATABASE` (`main`, `temp`, up to `10` attached DBs) with coordinated multi-database transactions
- **WAL Concurrency, Foreign Keys, CTEs & Window Functions (`v0.1.0`–`v0.2.0`)**:
  - `PRAGMA journal_mode = WAL | DELETE | TRUNCATE | MEMORY`, concurrent non-blocking WAL snapshot readers, `PRAGMA wal_checkpoint(...)`
  - `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `WITH [RECURSIVE]` CTEs, Window Functions (`OVER (...)`), upserts, and `RETURNING`

---

## Compatibility Matrix & Honest Boundaries vs. C SQLite

`primitives/sqlite` separates **on-disk binary format interoperability**, **supported SQL dialect**, and **engine architecture boundaries** explicitly so standalone and MVC consumers know exact guarantees:

### (a) SQLite 3 Binary File Format & `<db>-wal` Interoperability

| Surface | Compatibility Guarantee | Details & Caveats |
|---|---|---|
| **Page 1 Header & `sqlite_schema`** | **100% Bidirectional with SQLite 3** | Exact 100-byte SQLite 3 header (`"SQLite format 3\x00"`, `4096`-byte pages, big-endian varints, serial type records `0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT) passing `/usr/bin/sqlite3 <db> "PRAGMA integrity_check;"` (`ok`) |
| **Table, Index & `WITHOUT ROWID` B-Trees** | **100% Bidirectional with SQLite 3** | Exact leaf/interior table (`0x0d`/`0x05`), secondary index (`0x0a`/`0x02`), clustered `WITHOUT ROWID` (`[pk_cols..., non_pk_cols...]`), freelist trunk/leaf, and overflow page chains |
| **`<db>-wal` & `<db>-journal` Files** | **Binary Format Compatible** | SQLite WAL v3007000 (`0x377f0682` LE / `0x377f0683` BE rolling checksums, 24-byte frame headers) and hot rollback journal frames are readable and checkpointable by both `primitives/sqlite` and `/usr/bin/sqlite3` |
| **Virtual Table Shadow Persistence** | **B-Tree Validated (`rawgo_fts` / `rawgo_rtree`)** | `FTS5` and `R-Tree` persist in genuine SQLite B-Tree shadow tables (`_content`, `_postings`, `_nodes`, `_rowid`, `_meta`) so `PRAGMA integrity_check` succeeds cleanly; C SQLite's native C `fts5`/`rtree` extension modules use their own opaque blob encodings |

### (b) Supported SQL Dialect (`v0.7.0+`)

| Category | Supported Constructs |
|---|---|
| **Tables, Constraints & DDL** | Rowid tables, `INTEGER PRIMARY KEY [AUTOINCREMENT]`, `WITHOUT ROWID` clustered composite PKs (`ASC`/`DESC`), `[GENERATED ALWAYS] AS (<expr>) [VIRTUAL \| STORED]` computed columns, `UNIQUE`/`CHECK`/`DEFAULT`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `CREATE [UNIQUE] INDEX ... ON tbl(<col_or_expr>, ...) [WHERE <expr>]`, `ALTER TABLE` (`RENAME`, `ADD COLUMN`, `DROP COLUMN`), `CREATE/DROP VIEW`, `CREATE/DROP TRIGGER` (`BEFORE`/`AFTER`/`INSTEAD OF`, `RAISE(...)`), `ANALYZE [target]`, `VACUUM [schema] INTO <expr>` |
| **Queries, Joins & Analytics** | `SELECT [DISTINCT]`, covering index-only scans (`USING COVERING INDEX`), `INDEXED BY <idx>` / `NOT INDEXED` hints, cost-based reordered `INNER`/comma joins, pinned `CROSS` joins, `LEFT` outer joins, lateral correlated TVF joins, `WHERE`/`GROUP BY`/`HAVING`/`ORDER BY`/`LIMIT`/`OFFSET`, `WITH` & `WITH RECURSIVE` CTEs, `UNION [ALL]`/`INTERSECT`/`EXCEPT`, Window Functions (`ROW_NUMBER`, `RANK`, `DENSE_RANK`, `NTILE`, `PERCENT_RANK`, `CUME_DIST`, `LAG`, `LEAD`, `FIRST_VALUE`, `LAST_VALUE`, `NTH_VALUE`, `SUM`/`TOTAL`/`AVG`/`COUNT`/`MIN`/`MAX`/`GROUP_CONCAT`/`JSON_GROUP_ARRAY`/`JSON_GROUP_OBJECT` `OVER (...)` with `ROWS`/`RANGE`/`GROUPS`, `EXCLUDE CURRENT ROW \| GROUP \| TIES \| NO OTHERS`, and named `WINDOW` chaining), `EXPLAIN` & `EXPLAIN QUERY PLAN` |
| **Mutations & Transactions** | Multi-row `INSERT`, `INSERT OR IGNORE` / `INSERT OR REPLACE`, `ON CONFLICT (...) [WHERE <expr>] DO NOTHING / DO UPDATE SET ... = excluded....`, `UPDATE [INDEXED BY <idx> \| NOT INDEXED]`, `DELETE [INDEXED BY <idx> \| NOT INDEXED]`, `INSERT`/`UPDATE`/`DELETE ... RETURNING`, `BEGIN [DEFERRED\|IMMEDIATE\|EXCLUSIVE]`, `COMMIT`, `ROLLBACK`, nested `SAVEPOINT` / `ROLLBACK TO` / `RELEASE`, multi-database `ATTACH` / `DETACH` |
| **JSON, Full-Text & Spatial** | JSON scalar & mutator functions (`json`, `json_valid`, `json_type`, `json_extract`, `json_set`, `json_insert`, `json_replace`, `json_remove`, `json_array`, `json_object`, `json_group_array`, `json_group_object`), `->` / `->>` operators, `json_each` & `json_tree` TVFs, `FTS5` (`unicode61`/`ascii`/`porter`, `MATCH`, `bm25()`, `highlight()`, `snippet()`), Multi-D `R-Tree` (`1..5D`, `rtree_area()`, `rtree_intersects()`) |

### (c) Known Boundaries vs. C SQLite (`libsqlite3`)

- **Pure-Go AST / Tree-Walking Engine (No VDBE Bytecode VM)**: `primitives/sqlite` parses SQL into typed Go AST nodes and executes plans directly over B-Tree cursors without compiling to C SQLite's VDBE register bytecode. Consequently, both `EXPLAIN <stmt>` and `EXPLAIN QUERY PLAN <stmt>` return structured `(id, parent, notused, detail)` plan trees rather than low-level VDBE opcodes (`addr, opcode, p1, p2, p3, p4, p5`).
- **`sqlite_stat1` Average-Cardinality Cost Planner & Nested-Loop Joins (No `sqlite_stat4` Histograms or Hash/Merge Joins)**: Single-table index selection and multi-table inner-join reordering (bitmask DP for `<= 8` tables, greedy selection for `> 8` tables, with `CROSS JOIN` lexical pinning) use `sqlite_stat1` prefix row-cardinality estimates (`N avgEq1 ... avgEqK`, falling back to B-Tree cardinality & prefix heuristics when un-analyzed) over indexed nested-loop probes. Skewed value-distribution sample histograms (`SQLITE_ENABLE_STAT4` / `sqlite_stat4`), automatic transient index creation (`AUTOMATIC COVERING INDEX`), and hash or sort-merge join operators are not implemented.
- **Single-Writer Lock Discipline & In-Process WAL Coordination**: Concurrent non-blocking WAL snapshot readers + a single active writer are coordinated in-process across `*sql.DB` and `*Engine` handles. Cross-process shared-memory `<db>-shm` mmap lock tables and POSIX multi-process WAL reader locks are not created; do not write concurrently to the same database file from multiple OS processes simultaneously.
- **UTF-8 Text Encoding & Zero C Extensions**: Database text encoding is strictly UTF-8 (`1`); UTF-16LE/BE databases and dynamically loaded C shared-library extensions (`sqlite3_load_extension`) are outside scope by design (`CGO_ENABLED=0`).
