# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.8.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Multi-Column Histogram & Skew Selectivity Planner (`sqlite_stat4`), Automatic Transient Join Lookup Index engine (`USING AUTOMATIC COVERING INDEX`), Cost-Based Multi-Table Join Optimizer (DP `<= 8`, Greedy `> 8`, `CROSS JOIN` pinning, indexed nested-loop & $O(1)$ transient hash probes), `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Expression Index engine (`CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>`), Covering Index-Only Scan planner (`USING COVERING INDEX`), SQL:2003 Window Analytic & `ROWS` / `RANGE` / `GROUPS` `EXCLUDE` frame runtime (`PERCENT_RANK`, `CUME_DIST`, `EXCLUDE CURRENT ROW | GROUP | TIES | NO OTHERS`, named `WINDOW` chaining), `ANALYZE` (`sqlite_stat1` & `sqlite_stat4`) cost-based index planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, SQLite JSON & `json_each`/`json_tree` runtime, Multi-D `R-Tree` spatial virtual table engine, Full-Text Search (`FTS5` with `UNINDEXED`, `NEAR(...)`, `^` initial-token anchor, and `'rebuild'`/`'integrity-check'`/`'optimize'`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database and `<db>-wal` files created by `primitives/sqlite` — including databases containing `sqlite_stat1` and `sqlite_stat4` histogram tables, partial and expression indexes, `STORED` and `VIRTUAL` generated columns with secondary indexes, compacted `BackupTo` / `VACUUM INTO` snapshots, `WITHOUT ROWID` clustered tables, triggers, views, `FTS5` virtual tables, and `R-Tree` spatial virtual tables — pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 tools without shelling out to any external binary or C library.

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
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go`, `v080_stat4_autoindex_fts5.go` | `CREATE VIRTUAL TABLE ... USING fts5(..., col UNINDEXED, tokenize='...')` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`), `MATCH` boolean/phrase/prefix/column/`NEAR(...)`/`^` initial-token anchor queries, `'rebuild'`/`'integrity-check'`/`'optimize'` control commands, Okapi `bm25()`, `highlight()`, and `snippet()` |
| `sqlite_stat4` Histograms & `AUTOMATIC COVERING INDEX` | `v080_stat4_autoindex_fts5.go` | Canonical `sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)` sample collector (`<= 24` heavy-hitter + quantile samples encoded with SQLite Serial Type Records), skew-aware equality & range rank-interpolation cost estimator, and transient $O(1)$ `AUTOMATIC COVERING INDEX` join lookup builder & prober across `INNER`, comma, and `LEFT` joins |
| Cost-Based Join Optimizer & Index Hints | `v070_join_hints_groups.go` | `ANALYZE` (`sqlite_stat1` + `sqlite_stat4`) & B-Tree heuristic cost-based multi-table inner-join reordering (bitmask DP for `<= 8` tables, greedy selector for `> 8` tables), `CROSS JOIN` lexical order pinning, `LEFT JOIN` reordering barriers, equivalence-class indexed nested-loop & automatic covering index probes, and `INDEXED BY <idx>` / `NOT INDEXED` enforcement across `SELECT`, `JOIN`, `UPDATE`, `DELETE`, and `EXPLAIN QUERY PLAN` |
| Partial & Expression Indexes & Covering Scans | `v060_partial_covering.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover (`IS NOT NULL` & numeric inequality subsumption), expression index matching, covering index-only row reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING COVERING INDEX` |
| `ANALYZE`, Generated Columns & Hot Backup | `v050_analyze_gen_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`sqlite_stat1`) & sample histogram (`sqlite_stat4`) collector, automatic catalog loader & cost-based index candidate selector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator (omitting `VIRTUAL` slots on disk per SQLite3 v3 format), and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema`, `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser, `sqlite_stat1` / `sqlite_stat4` cost-based & covering index planner, `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector (`id`, `parent`, `notused`, `detail`), CTEs (`WITH` / `WITH RECURSIVE`), compound queries (`UNION [ALL]` / `INTERSECT` / `EXCEPT`), SQL:2003 Window Functions (`OVER (...)`, `PERCENT_RANK`, `CUME_DIST`, `ROWS` / `RANGE` / `GROUPS` frames, `EXCLUDE` clauses, named `WINDOW` chaining), lateral table-valued joins, upserts, `RETURNING`, and `?`/`?N`/`$1..$N`/`:name`/`@name` parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.8.0"`, `BackupTo`, `TableLookupsLastQuery`), `OpenEngine`, `InspectFile` (`FileReport` with `TableReport.WithoutRowID`, `TableReport.GeneratedColumns`, `TableReport.Stat1Entries`, `TableReport.Stat4Entries`, `Stat1Entries`, `Stat4Entries`, `Indexes` (`Partial`, `WhereSQL`), `Triggers`, `Views`, `VirtualTables` (`UnindexedColumns`), `WALSummary`), `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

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

### 2. Direct Engine, `sqlite_stat4` Skew Inspection & Online Hot Snapshot (`v0.8.0`)

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
if err != nil {
    return err
}
defer eng.Close()

_, _ = eng.Exec(ctx, `ANALYZE;`) // populates both sqlite_stat1 and sqlite_stat4
if err := eng.BackupTo(ctx, "/path/to/app-snapshot.sqlite"); err != nil {
    return err
}

msgs, err := eng.IntegrityCheck() // []string{"ok"}

report, err := sqlite.InspectFile("/path/to/app-snapshot.sqlite")
// report.Stat1Entries, report.Stat4Entries, report.VirtualTables[i].UnindexedColumns, report.IntegrityOK
```

---

## SQL Support Matrix (`v0.8.0`)

- **Multi-Column Histogram & Skew Selectivity (`sqlite_stat4`, `v0.8.0`)**:
  - `ANALYZE`, `ANALYZE <schema>`, `ANALYZE <table>`, and `ANALYZE <index>` create and populate canonical `CREATE TABLE sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)` alongside `sqlite_stat1` with up to `24` sorted samples per index (first/last keys + heavy-hitter skew runs exceeding `max(2, N/16)` + distinct-prefix / equi-spaced quantiles) encoded via exact SQLite3 Serial Type Record `BLOB`s (`[indexed_cols..., rowid_or_pk_cols...]`) passing `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"`
  - Loaded automatically on `OpenEngine` / catalog reload, maintained across re-`ANALYZE`, `DROP TABLE`, `DROP INDEX`, `ALTER TABLE RENAME TO`, `BackupTo`, and `VACUUM INTO`, and exposed via `FileReport.Stat4Entries` and `TableReport.Stat4Entries`
  - Skew-aware literal and bound-parameter cardinality estimation across single-table `SELECT`/`UPDATE`/`DELETE`, multi-table DP/greedy join reordering, and `EXPLAIN QUERY PLAN`: exact `neq[d]` lookup on sample matches, `(nlt_i - nlt_{i-1} - neq_{i-1}) / max(1, ndlt_i - ndlt_{i-1} - 1)` gap interpolation between samples, and `nlt` / `nlt + neq` rank interpolation for `>`, `>=`, `<`, `<=`, and `BETWEEN` ranges
- **Automatic Transient Join Lookup Indexes (`AUTOMATIC COVERING INDEX`, `v0.8.0`)**:
  - Automatically materializes an in-memory affinity-normalized transient hash lookup index once per query execution when an unindexed base table (`rowid` or `WITHOUT ROWID`, `>= 64` estimated rows, without `INDEXED BY` / `NOT INDEXED` or usable persistent index/PK seek) is joined via one or more equi-join predicates `T.col = <outer_expr>` across `INNER JOIN`, comma joins, or `LEFT JOIN`
  - Probes in $O(1)$ per outer row while preserving exact `NULL != NULL` join semantics, duplicate keys, multi-column join tuples, `LEFT JOIN` NULL-extension, and lexical `SELECT *` column projection order
  - Emits C-SQLite's exact `EXPLAIN QUERY PLAN` detail: `SEARCH <tbl_or_alias> USING AUTOMATIC COVERING INDEX (<col1>=?[ AND <col2>=?...])`
- **Advanced `FTS5` (`UNINDEXED`, `NEAR(...)`, `^` Anchor & Control Commands, `v0.8.0`)**:
  - `UNINDEXED` column option (`CREATE VIRTUAL TABLE ... USING fts5(title, body, raw_payload UNINDEXED, tokenize='porter')`): persisted in `sqlite_schema` and `<vtab>_meta`, stored in `<vtab>_content` for `SELECT` projection, omitted from `<vtab>_postings` (`doclen = 0`), and preserved across reopen, `InspectFile` (`VirtualTableReport.UnindexedColumns`), and `'rebuild'`
  - Order-independent `NEAR(q1 q2 ... [, N])` proximity clump operator (default `N = 10` maximum intervening tokens within the same column) and `^` initial-token anchor (`^term`, `^prefix*`, `^"phrase words"`, `col:^term` at token position `0`), integrated across B-Tree postings evaluation, in-memory `MATCH` evaluation, `bm25()`, `highlight()`, and `snippet()`
  - Special maintenance commands via `INSERT INTO <vtab>(<vtab>) VALUES ('rebuild')`, `('integrity-check')`, and `('optimize')`

- **Cost-Based Multi-Table Join Reordering & `CROSS JOIN` Pinning (`v0.7.0`)**:
  - Automatic inner-join reordering across `INNER JOIN` and comma-join (`FROM a, b, c`) groups using exact bitmask dynamic programming (`<= 8` tables) and greedy minimum-cost expansion (`> 8` tables)
  - Explicit `CROSS JOIN` pins lexical join order without reordering; `LEFT [OUTER] JOIN` acts as an outer-join barrier preserving exact NULL-extension and post-join `WHERE` filtering semantics
- **`INDEXED BY <idx>` & `NOT INDEXED` Query Planner Hints (`v0.7.0`)**:
  - Supported across single-table `SELECT`, multi-table `JOIN`s, `UPDATE`, `DELETE`, and `EXPLAIN QUERY PLAN` on both rowid and `WITHOUT ROWID` tables (with `NOT INDEXED` also suppressing `AUTOMATIC COVERING INDEX`)
- **SQL:2003 `GROUPS` Window Frames (`v0.7.0`)**:
  - Complete `GROUPS` frame unit (`GROUPS <bound>` and `GROUPS BETWEEN <start> AND <end>`) with `EXCLUDE NO OTHERS | CURRENT ROW | GROUP | TIES` and named `WINDOW` chaining

- **Partial Indexes, Expression Indexes, Covering Scans & Analytic Windows (`v0.6.0`)**:
  - `CREATE [UNIQUE] INDEX ... ON tbl(<col_or_expr>, ...) [WHERE <expr>]` with sound partial-index implication proving, `USING COVERING INDEX` zero-table-lookup scans, `PERCENT_RANK()`, `CUME_DIST()`, `EXCLUDE` frames, and `WINDOW` chaining
- **`ANALYZE` (`sqlite_stat1`), `GENERATED ALWAYS AS` Columns & `BackupTo` / `VACUUM INTO` (`v0.5.0`)**:
  - `sqlite_stat1` distinct-prefix statistics, `VIRTUAL` & `STORED` computed columns, and atomic online hot snapshots
- **`WITHOUT ROWID` Tables, SQLite JSON & Multi-D `R-Tree` (`v0.4.0`)**:
  - Clustered `WITHOUT ROWID` B-Trees, JSON scalar/aggregate/TVF (`json_each`, `json_tree`, `->`, `->>`), and `1..5D` Guttman `R-Tree` spatial virtual tables
- **WAL Concurrency, Foreign Keys, Triggers, Views, CTEs & Multi-DB `ATTACH` (`v0.1.0`–`v0.3.0`)**:
  - `WAL`/`DELETE`/`TRUNCATE`/`MEMORY` journal modes, concurrent snapshot readers, `ALTER TABLE`, Foreign Keys, triggers (`RAISE(...)`), views, `WITH [RECURSIVE]` CTEs, upserts, `RETURNING`, and `ATTACH`/`DETACH`

---

## Compatibility Matrix & Honest Boundaries vs. C SQLite

`primitives/sqlite` separates **on-disk binary format interoperability**, **supported SQL dialect**, and **engine architecture boundaries** explicitly so standalone and MVC consumers know exact guarantees:

### (a) SQLite 3 Binary File Format & `<db>-wal` Interoperability

| Surface | Compatibility Guarantee | Details & Caveats |
|---|---|---|
| **Page 1 Header & `sqlite_schema`** | **100% Bidirectional with SQLite 3** | Exact 100-byte SQLite 3 header (`"SQLite format 3\x00"`, `4096`-byte pages, big-endian varints, serial type records `0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT) passing `/usr/bin/sqlite3 <db> "PRAGMA integrity_check;"` (`ok`) |
| **Table, Index, `WITHOUT ROWID` & `sqlite_stat1`/`sqlite_stat4` B-Trees** | **100% Bidirectional with SQLite 3** | Exact leaf/interior table (`0x0d`/`0x05`), secondary index (`0x0a`/`0x02`), clustered `WITHOUT ROWID`, `sqlite_stat1`, and `sqlite_stat4` Serial-Type Record sample `BLOB`s |
| **`<db>-wal` & `<db>-journal` Files** | **Binary Format Compatible** | SQLite WAL v3007000 (`0x377f0682` LE / `0x377f0683` BE rolling checksums, 24-byte frame headers) and hot rollback journal frames are readable and checkpointable by both `primitives/sqlite` and `/usr/bin/sqlite3` |
| **Virtual Table Shadow Persistence** | **B-Tree Validated (`rawgo_fts` / `rawgo_rtree`)** | `FTS5` and `R-Tree` persist in genuine SQLite B-Tree shadow tables (`_content`, `_postings`, `_doclen`, `_nodes`, `_rowid`, `_meta`) so `PRAGMA integrity_check` succeeds cleanly; C SQLite's native C `fts5`/`rtree` extension modules use their own opaque blob encodings |

### (b) Supported SQL Dialect (`v0.8.0+`)

| Category | Supported Constructs |
|---|---|
| **Tables, Constraints & DDL** | Rowid tables, `INTEGER PRIMARY KEY [AUTOINCREMENT]`, `WITHOUT ROWID` clustered composite PKs (`ASC`/`DESC`), `[GENERATED ALWAYS] AS (<expr>) [VIRTUAL \| STORED]` computed columns, `UNIQUE`/`CHECK`/`DEFAULT`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `CREATE [UNIQUE] INDEX ... ON tbl(<col_or_expr>, ...) [WHERE <expr>]`, `ALTER TABLE` (`RENAME`, `ADD COLUMN`, `DROP COLUMN`), `CREATE/DROP VIEW`, `CREATE/DROP TRIGGER` (`BEFORE`/`AFTER`/`INSTEAD OF`, `RAISE(...)`), `ANALYZE [target]` (`sqlite_stat1` + `sqlite_stat4`), `VACUUM [schema] INTO <expr>` |
| **Queries, Joins & Analytics** | `SELECT [DISTINCT]`, `sqlite_stat4` skew-aware index selection, covering index-only scans (`USING COVERING INDEX`), automatic transient join lookup indexes (`USING AUTOMATIC COVERING INDEX`), `INDEXED BY <idx>` / `NOT INDEXED` hints, cost-based reordered `INNER`/comma joins, pinned `CROSS` joins, `LEFT` outer joins, lateral correlated TVF joins, `WHERE`/`GROUP BY`/`HAVING`/`ORDER BY`/`LIMIT`/`OFFSET`, `WITH` & `WITH RECURSIVE` CTEs, `UNION [ALL]`/`INTERSECT`/`EXCEPT`, Window Functions (`ROWS`/`RANGE`/`GROUPS`, `EXCLUDE`, `WINDOW` chaining), `EXPLAIN` & `EXPLAIN QUERY PLAN` |
| **Mutations & Transactions** | Multi-row `INSERT`, `INSERT OR IGNORE` / `INSERT OR REPLACE`, `ON CONFLICT (...) [WHERE <expr>] DO NOTHING / DO UPDATE SET ... = excluded....`, `UPDATE [INDEXED BY <idx> \| NOT INDEXED]`, `DELETE [INDEXED BY <idx> \| NOT INDEXED]`, `INSERT`/`UPDATE`/`DELETE ... RETURNING`, `BEGIN [DEFERRED\|IMMEDIATE\|EXCLUSIVE]`, `COMMIT`, `ROLLBACK`, nested `SAVEPOINT` / `ROLLBACK TO` / `RELEASE`, multi-database `ATTACH` / `DETACH` |
| **JSON, Full-Text & Spatial** | JSON scalar & mutator functions, `->` / `->>` operators, `json_each` & `json_tree` TVFs, `FTS5` (`unicode61`/`ascii`/`porter`, `UNINDEXED`, `MATCH` boolean/phrase/prefix/column/`NEAR(...)`/`^`, `'rebuild'`/`'integrity-check'`/`'optimize'`, `bm25()`, `highlight()`, `snippet()`), Multi-D `R-Tree` (`1..5D`, `rtree_area()`, `rtree_intersects()`) |

### (c) Known Boundaries vs. C SQLite (`libsqlite3`)

- **Pure-Go AST / Tree-Walking Engine (No VDBE Bytecode VM)**: `primitives/sqlite` parses SQL into typed Go AST nodes and executes plans directly over B-Tree cursors without compiling to C SQLite's VDBE register bytecode. Consequently, both `EXPLAIN <stmt>` and `EXPLAIN QUERY PLAN <stmt>` return structured `(id, parent, notused, detail)` plan trees rather than low-level VDBE opcodes (`addr, opcode, p1, p2, p3, p4, p5`).
- **Bounded Sample Histograms & In-Memory Transient Join Indexes (No External-Spill Sort-Merge Joins)**: `sqlite_stat4` stores up to `24` sorted heavy-hitter/quantile samples per index (matching C-SQLite's bounded `SQLITE_STAT4_SAMPLES` budget), and `AUTOMATIC COVERING INDEX` materializes an in-memory per-query hash lookup map over Binary-collated equi-join keys rather than spilling multi-gigabyte temporary B-Trees or sort-merge join runs to disk.
- **Single-Writer Lock Discipline & In-Process WAL Coordination**: Concurrent non-blocking WAL snapshot readers + a single active writer are coordinated in-process across `*sql.DB` and `*Engine` handles. Cross-process shared-memory `<db>-shm` mmap lock tables and POSIX multi-process WAL reader locks are not created; do not write concurrently to the same database file from multiple OS processes simultaneously.
- **UTF-8 Text Encoding & Zero C Extensions**: Database text encoding is strictly UTF-8 (`1`); UTF-16LE/BE databases and dynamically loaded C shared-library extensions (`sqlite3_load_extension`) are outside scope by design (`CGO_ENABLED=0`).

---

## Representative Benchmarks (`v0.8.0`)

Measured with `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=BenchmarkV080 -benchmem -benchtime=200ms .` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`):

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkV080Stat1BlindSkewBaseline` | `271,846,371` (`271.85 ms`) | `344,486,520` | `3,549,928` | `sqlite_stat1`-only average cardinality (`avgEq=167 < 250`) scans `9,941` heavy-hitter `'ARCHIVED'` rows |
| `BenchmarkV080Stat4SkewAwareSelectivity` | `5,960,549` (`5.96 ms`) | `9,064,571` | `92,186` | `sqlite_stat4` histogram switches to `idx_skew_region` (`~250` rows) — **45.6x faster**, **38.0x less memory** |
| `BenchmarkV080UnindexedNestedLoopBaseline` | `132,854,284` (`132.85 ms`) | `40,092,320` | `651,404` | `400 x 800` unindexed join with `NOT INDEXED` (`320,000` nested-loop evaluations) |
| `BenchmarkV080AutomaticCoveringIndexJoin` | `1,523,710` (`1.52 ms`) | `1,844,808` | `13,892` | Transient $O(1)$ `USING AUTOMATIC COVERING INDEX` hash probe — **87.2x faster**, **21.7x less memory** |
| `BenchmarkV080FTS5NearProximitySearch` | `3,522,204` (`3.52 ms`) | `5,004,949` | `57,001` | `NEAR(distributed consensus, 3)` + `bm25()` + `UNINDEXED` payload across `600` documents |
