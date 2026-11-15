# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.12.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, True Expression Index & Optimizer Pushdown engine (`CREATE [UNIQUE] INDEX idx ON tbl((expr), ... [WHERE ...])`, `IN (...)` / `BETWEEN` / range / `ORDER BY <expr>` B-Tree seeks & covering index-only scans with `TableLookupsLastQuery() == 0`), SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` Type-Enforced Table runtime (`INT`, `INTEGER`, `REAL`, `TEXT`, `BLOB`, `ANY`), SQL:2003 Ordered-Set & Statistical Quantile Aggregate engine (`PERCENTILE_CONT`, `PERCENTILE_DISC`, `MEDIAN`, `MODE` with `WITHIN GROUP (ORDER BY ...)`, `FILTER (WHERE ...)`, and `GROUPING SETS` / `ROLLUP` / `CUBE`), Online Physical WAL-Frame Streaming Replication engine (`RGW1` wire protocol, `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `EncodeWALFrameBatch`, `DecodeWALFrameBatch`), SQLite 3.24+ Multi-D `R*-Tree` Spatial Engine (`+aux` auxiliary columns, Beckmann-Kriegel-Schneider-Seeger overlap-minimizing splits, priority-queue best-first $k$-NN via `QueryRTreeKNN` & `rtree_knn()`, custom geometry callbacks via `RegisterRTreeGeometry` + built-in `rtree_circle` / `rtree_polygon` `MATCH`), SQL:1999 Analytical `GROUPING SETS` / `ROLLUP` / `CUBE` & `GROUPING(...)` bitmask single-scan aggregation engine, Binary Session `changeset` / `patchset` replication engine (`RGC1` / `RGP1`, `StartSession`, `ApplyChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`), Authenticated At-Rest Page & WAL Encryption engine (`AES-256-GCM` + RFC 5869 `HKDF-SHA-256`, `OpenEncrypted`, `PRAGMA hexkey` / `rekey` / `cipher_status`), PostgreSQL / SQLite 3.33+ `UPDATE ... FROM` Join & `RETURNING` executor, Streaming Two-Pointer Sort-Merge Equi-Join engine (`MERGE JOIN`), 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join decorrelation planner (`USING BLOOM HASH SEMI JOIN` / `USING BLOOM HASH ANTI JOIN`), SQLite 3.45+ Binary `JSONB` Format & Zero-Parse Header-Skipping Path runtime (`EncodeJSONB`, `DecodeJSONB`, `jsonb*()`), Incremental & Full Auto-Vacuum Pointer-Map engine (`PRAGMA auto_vacuum = NONE | FULL | INCREMENTAL`, `PRAGMA incremental_vacuum[(N)]`), `sqlite_dbpage` raw page virtual table & SHA-256 Merkle + CRC32C page checksum verifier (`VerifyPageChecksums`), Multi-Column Histogram & Skew Selectivity Planner (`sqlite_stat4`), Automatic Transient Join Lookup Index engine (`USING AUTOMATIC COVERING INDEX`), Cost-Based Multi-Table Join Optimizer, `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Covering Index-Only Scan planner (`USING COVERING INDEX`), SQL:2003 Window Analytic & `ROWS` / `RANGE` / `GROUPS` `EXCLUDE` frame runtime, `ANALYZE` (`sqlite_stat1` & `sqlite_stat4`) planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Unencrypted database and `<db>-wal` files created by `primitives/sqlite` — including `STRICT` tables, `WITHOUT ROWID, STRICT` tables, and Expression Indexes, as well as encrypted databases rekeyed back to plaintext via `PRAGMA rekey = ''` — remain **100% byte-for-byte standard SQLite3 format**, passing `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperating bidirectionally with standard SQLite3 (`v3.37+` / `v3.45+` / `v3.51+`) without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1 (`LargestRootPage` at `[52:56]`, `IncrementalVacuum` at `[64:68]`), big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), `UndefinedValue()` changeset column marker, JSON subtype propagation, storage-class ordering, and column type affinities |
| Expression Index Pushdown, `STRICT` Tables & Ordered-Set Quantile Aggregates | `v0120_expr_index_strict_percentile.go` | Arbitrary deterministic SQL Expression Indexes (`LOWER(email)`, `json_extract(doc, '$.tier')` / `doc ->> '$.tier'`, `price * qty`, `COALESCE(...)`) persisted in `sqlite_schema` with standard Index B-Tree `(eval_col1, ..., rowid)` / `(eval_col1, ..., pk_cols)` keys, `=` / `IN (...)` / `<` / `<=` / `>` / `>=` / `BETWEEN` / `ORDER BY <expr>` pushdown + zero-heap-lookup covering expression projection, SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` DDL + runtime `INT`/`INTEGER`/`REAL`/`TEXT`/`BLOB`/`ANY` validation, and SQL:2003 `PERCENTILE_CONT` / `PERCENTILE_DISC` / `MEDIAN` / `MODE` (`WITHIN GROUP (ORDER BY ...)`, `FILTER`, `GROUPING SETS` / `ROLLUP` / `CUBE`) |
| WAL-Frame Streaming Replication (`RGW1`), `R*-Tree` `+aux` / $k$-NN / Geometry & `GROUPING SETS` | `v0110_walstream_rtree_grouping.go` | Physical page-verified `RGW1` wire codec (`EncodeWALFrameBatch`, `DecodeWALFrameBatch`, per-frame & whole-batch Castagnoli CRC32C), bounded commit replication ring (`SetReplicationLogLimit`, `ReplicationPosition`, `SnapshotWithPosition`, `ExportWALFramesSince`, idempotent/monotonic/encrypted `ApplyWALStreamBatch`), R\*-Tree perimeter/overlap-minimizing split heuristic, min-heap best-first `QueryRTreeKNN` & `rtree_knn` TVF, `RegisterRTreeGeometry` + built-in 2D `rtree_circle` & `rtree_polygon` (`RTreeDisjoint` pruning & `RTreeFullyWithin` subtree fast-emit), and single-scan `GROUPING SETS` / `ROLLUP` / `CUBE` + `GROUPING(...)` bitmask engine |
| Session Changesets, `AES-256-GCM` Page Cipher & `UPDATE ... FROM` | `v0100_changeset_encryption_updatefrom.go` | `Session` row-state net diffing (`StartSession`, `Changeset` `RGC1`, compact `Patchset` `RGP1`, `ROLLBACK`/`SAVEPOINT`-exact), `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`, atomic conflict-aware `ApplyChangeset` (`ConflictOmit`/`ConflictReplace`/`ConflictAbort`), RFC 5869 `HKDF-SHA-256` + `AES-256-GCM` page/WAL/journal authenticated encryption (`OpenEncrypted`, `PRAGMA hexkey`/`rekey`/`cipher_status`, page-number AAD binding preventing bit-flips and page-swap attacks), and `[WITH ...] UPDATE ... FROM ... [JOIN ...] [WHERE ...] [RETURNING ...]` |
| Sort-Merge Joins, Bloom Semi/Anti-Joins, Binary `JSONB` & Incremental Vacuum | `v090_merge_jsonb_vacuum.go` | Streaming two-pointer `MERGE JOIN` B-Tree pull cursors (`1:1`, `1:N`, `M:N` peer runs), 64-bit split-block Bloom-filter + hash semi-join & SQL 3VL null-aware anti-join decorrelation, authentic SQLite 3.45+ binary `JSONB` codec (`EncodeJSONB`, `DecodeJSONB`) & $O(\text{depth})$ header-skipping path lookup, 5-byte SQLite3 pointer-map (`ptrmap`) & `PRAGMA incremental_vacuum[(N)]` live-page relocator, `sqlite_dbpage` virtual table, and `Engine.VerifyPageChecksums` (CRC32C + SHA-256 Merkle root) |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte (or 4128-byte `AES-256-GCM` sealed) page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), external physical replica frame synchronization, lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, optional 64-byte `RGENC01\x00` authenticated cipher envelope + `4124`-byte sealed pages, crash-safe hot rollback journal (`<file>-journal`), commit page-image replication hooks, freelist trunk/leaf reuse, auto-vacuum pointer-map synchronization, file truncation, and multi-page overflow chains |
| Table, Index & `WITHOUT ROWID` Clustered B-Trees | `btree.go`, `without_rowid.go` | Table B+Trees (`0x0d` leaf, `0x05` interior), Index B-Trees (`0x0a` leaf, `0x02` interior), and exact SQLite3 `WITHOUT ROWID` clustered Index B-Trees (`[PK cols..., non-PK cols...]` + `[indexed cols..., PK cols...]` secondary indexes), PK prefix comparison (`ASC`/`DESC`), upserts, `ALTER TABLE`, Foreign Keys, and full `freeBTree` / dense root-prefix reclamation |
| SQLite JSON, Binary `JSONB`, `->`/`->>` & `json_each` / `json_tree` | `json_ext.go`, `v090_merge_jsonb_vacuum.go` | Pure-Go ordered JSON DOM + SQLite 3.45+ binary `JSONB`, SQLite JSON path parser (`$.a.b[0]`, `$[#-1]`, `$[#]`), scalar JSON & `JSONB` functions (`json`, `jsonb`, `json_valid(x[,flags])`, `json_type`, `json_extract`, `jsonb_extract`, `json_array`, `jsonb_array`, `json_object`, `jsonb_object`, `json_array_length`, `json_quote`, `json_set`/`jsonb_set`, `json_insert`/`jsonb_insert`, `json_replace`/`jsonb_replace`, `json_remove`/`jsonb_remove`, `json_patch`/`jsonb_patch`), `->` / `->>` operators, `json_group_array` / `json_group_object` aggregates, and lateral correlated `json_each` / `json_tree` TVFs |
| Multi-D `R*-Tree` Spatial Virtual Tables | `rtree.go`, `v0110_walstream_rtree_grouping.go` | `CREATE VIRTUAL TABLE ... USING rtree(id, min0, max0, ..., +aux0, +aux1, ...)` (`1 <= D <= 5` coordinate dimensions + zero-join `_rowid`-persisted `+aux` columns), Beckmann-Kriegel-Schneider-Seeger (1990) R\*-Tree perimeter/overlap-minimizing split & `CondenseTree` reinsertion in real B-Tree shadow tables (`_rowid`, `_nodes`, `_meta`), $O(\log_M N + k)$ min-heap `QueryRTreeKNN` & `rtree_knn()`, `MATCH rtree_circle` / `rtree_polygon` / `RegisterRTreeGeometry`, and `rtree_area()` / `rtree_intersects()` / `rtree_distance()` |
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go`, `v080_stat4_autoindex_fts5.go` | `CREATE VIRTUAL TABLE ... USING fts5(..., col UNINDEXED, tokenize='...')` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`), `MATCH` boolean/phrase/prefix/column/`NEAR(...)`/`^` initial-token anchor queries, `'rebuild'`/`'integrity-check'`/`'optimize'` control commands, Okapi `bm25()`, `highlight()`, and `snippet()` |
| `sqlite_stat4` Histograms & `AUTOMATIC COVERING INDEX` | `v080_stat4_autoindex_fts5.go` | Canonical `sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)` sample collector (`<= 24` heavy-hitter + quantile samples encoded with SQLite Serial Type Records), skew-aware equality & range rank-interpolation cost estimator, and transient $O(1)$ `AUTOMATIC COVERING INDEX` join lookup builder & prober across `INNER`, comma, and `LEFT` joins |
| Cost-Based Join Optimizer & Index Hints | `v070_join_hints_groups.go` | `ANALYZE` (`sqlite_stat1` + `sqlite_stat4`) & B-Tree heuristic cost-based multi-table inner-join reordering (bitmask DP for `<= 8` tables, greedy selector for `> 8` tables), streaming `MERGE JOIN` & Bloom semi/anti-join integration, `CROSS JOIN` lexical order pinning, `LEFT JOIN` reordering barriers, and `INDEXED BY <idx>` / `NOT INDEXED` enforcement |
| Partial & Expression Indexes & Covering Scans | `v060_partial_covering.go`, `v0120_expr_index_strict_percentile.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover, canonical AST normalization (`doc ->> '$.tier'` / `LOWER(email)` / `(price * qty)`), `IN (...)` & `ORDER BY <expr>` B-Tree seeks, covering index-only row & expression reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING [COVERING] INDEX` |
| `ANALYZE`, Generated Columns & Hot Backup | `v050_analyze_gen_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`sqlite_stat1`) & sample histogram (`sqlite_stat4`) collector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator, and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema` (including `STRICT` & `WITHOUT ROWID` table options and SQLite3-canonical Expression Index DDL), `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` (including pointer-map verification) |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser (`STRICT` tables, `WITHIN GROUP (ORDER BY ...)`, `GROUPING SETS` / `ROLLUP` / `CUBE`), `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector (`id`, `parent`, `notused`, `detail`), CTEs (`WITH` / `WITH RECURSIVE`), compound queries, SQL:2003 Window Functions, Ordered-Set Quantile Aggregates, `GROUPING(...)` bitmask evaluation, outer-scope correlated subquery resolution, `UPDATE ... FROM`, upserts, `RETURNING`, and parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.12.0"`, `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `ReplicationPosition`, `SetReplicationLogLimit`, `QueryRTreeKNN`, `RegisterRTreeGeometry`, `StartSession`, `ApplyChangeset`, `VerifyPageChecksums`, `BackupTo`, `TableLookupsLastQuery`), `EncodeWALFrameBatch`, `DecodeWALFrameBatch`, `OpenEncrypted`, `OpenEngine`, `EncodeJSONB`, `DecodeJSONB`, `InspectChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectFile`, `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 1. True Expression Indexes, SQLite 3.37+ `STRICT` Tables & `WITHIN GROUP` Quantile Aggregates (`v0.12.0`)

```go
// 1. SQLite 3.37+ STRICT table + Expression Indexes persisted in standard sqlite_schema format
_, err := eng.Exec(ctx, `
    CREATE TABLE customers (
        id     INTEGER PRIMARY KEY,
        email  TEXT NOT NULL,
        doc    TEXT NOT NULL,
        price  REAL NOT NULL,
        qty    INT  NOT NULL,
        extra  ANY
    ) STRICT;
    CREATE UNIQUE INDEX idx_cust_email_lower ON customers(LOWER(email));
    CREATE INDEX idx_cust_tier_total ON customers((doc ->> '$.tier'), (price * qty));
`)
if err != nil {
    return err
}

// 2. Zero-full-scan Expression Index B-Tree seek (and TableLookupsLastQuery() == 0 when projecting indexed expressions + rowid!)
rows, err := eng.Query(ctx, `
    SELECT id, LOWER(email)
    FROM customers
    WHERE LOWER(email) IN ('user42@example.com', 'user99@example.com')
    ORDER BY LOWER(email) ASC
`)

// 3. SQL:2003 Ordered-Set & Statistical Quantile Aggregates (works with GROUP BY, FILTER, and CUBE!)
stats, err := eng.Query(ctx, `
    SELECT
        doc ->> '$.tier' AS tier,
        MEDIAN(price * qty) AS p50,
        PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY price * qty ASC) AS p95,
        PERCENTILE_DISC(0.95) WITHIN GROUP (ORDER BY price * qty ASC) AS p95_disc,
        MODE() WITHIN GROUP (ORDER BY qty) AS modal_qty
    FROM customers
    GROUP BY CUBE(doc ->> '$.tier')
`)
_, _ = rows, stats
```

### 2. Physical WAL-Frame Streaming Replication (`RGW1`), `R*-Tree` `+aux` / $k$-NN / Geometry & `CUBE` (`v0.11.0`)

```go
snapPos, err := primary.SnapshotWithPosition(ctx, "/path/to/replica.sqlite")
if err != nil {
    return err
}
replica, err := sqlite.OpenEngine("/path/to/replica.sqlite")
if err != nil {
    return err
}
defer replica.Close()

rawBatch, nextPos, err := primary.ExportWALFramesSince(snapPos.CommitSeq)
if err != nil {
    return err
}
repPos, err := replica.ApplyWALStreamBatch(ctx, rawBatch)
hits, err := replica.QueryRTreeKNN(ctx, "poi", []float64{-73.985, 40.755}, 5)
_, _, _ = nextPos, repPos, hits
```

### 3. Standard `database/sql` Driver (`"rawgo-sqlite"`) with `JSONB`, `WITHOUT ROWID` & `WAL`

```go
// Optional ?_hexkey=<64-hex-chars> enables transparent AES-256-GCM encryption via database/sql
db, err := sqlite.Open("/path/to/app.sqlite?_journal_mode=WAL&_foreign_keys=on")
if err != nil {
    return err
}
defer db.Close()
```

---

## SQL Support Matrix (`v0.12.0`)

- **True Expression Indexes & Optimizer Pushdown (`v0.12.0`)**:
  - `CREATE [UNIQUE] INDEX idx ON tbl((expr), ... [WHERE ...])` indexing arbitrary deterministic SQL expressions (`LOWER(email)`, `json_extract(doc, '$.tier')`, `doc ->> '$.tier'`, `price * qty`, `COALESCE(region, 'GLOBAL')`), persisted cleanly in `sqlite_schema` using standard SQLite 3 syntax (`LOWER(email)` or `(price * qty)`) and standard SQLite Index B-Tree `(evaluated_expr_col1, ..., rowid)` / `(evaluated_expr_col1, ..., pk_cols)` keys (`PRAGMA integrity_check == "ok"` in `/usr/bin/sqlite3`).
  - Automatic index maintenance and `UNIQUE` constraint enforcement (`ErrConstraint`) across `INSERT`, `UPDATE`, `UPDATE ... FROM`, `DELETE`, `UPSERT`, `ALTER TABLE`, and `DROP INDEX`.
  - Optimizer pushdown matching normalized predicates `= ?`, `IN (...)`, `<`, `<=`, `>`, `>=`, `BETWEEN`, and `ORDER BY <expr>` (respecting partial `WHERE` predicates), reporting `SEARCH/SCAN ... USING INDEX <idx>` in `EXPLAIN QUERY PLAN` with **0 full-table scans** and `TableLookupsLastQuery() == 0` when the `SELECT` projects only indexed expressions and `rowid`.
- **SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` Tables (`v0.12.0`)**:
  - Trailing table options `STRICT`, `STRICT, WITHOUT ROWID`, and `WITHOUT ROWID, STRICT` persisted in `sqlite_schema`.
  - Strict DDL validation allowing only `INT`, `INTEGER`, `REAL`, `TEXT`, `BLOB`, and `ANY` column types (rejecting missing or unknown column types with `ErrSyntax`).
  - Exact SQLite 3.37+ runtime `INSERT` / `UPDATE` type checking: lossless numeric conversions (`int64 -> REAL`, integral `float64`/exact integer string `-> INT`/`INTEGER`, numeric `-> TEXT`), strict rejection of non-numeric `TEXT` into `INT`/`INTEGER`/`REAL`, `BLOB` into `TEXT`/`INT`/`REAL`, non-`BLOB` into `BLOB`, or fractional `REAL` (`3.14`) into `INT`/`INTEGER` with `ErrConstraint` (`datatype mismatch`), and exact storage-class preservation for `ANY`.
- **Ordered-Set & Statistical Quantile Aggregates (`v0.12.0`)**:
  - SQL:2003 `PERCENTILE_CONT(p) WITHIN GROUP (ORDER BY expr [ASC|DESC])` (linear interpolation), `PERCENTILE_DISC(p) WITHIN GROUP (ORDER BY expr [ASC|DESC])` (discrete step), `MODE() WITHIN GROUP (ORDER BY expr)`, plus two-argument `PERCENTILE_CONT(expr, p)` / `PERCENTILE_DISC(expr, p)` and single-argument `MEDIAN(expr)` / `MODE(expr)`.
  - Supported across ungrouped queries, `GROUP BY`, `FILTER (WHERE ...)`, `HAVING`, and `v0.11.0` `GROUPING SETS` / `ROLLUP` / `CUBE`, validating `p in [0.0, 1.0]` and ignoring `NULL` inputs cleanly.
- **Online Physical WAL-Frame Streaming (`RGW1`), `R*-Tree` `+aux` / $k$-NN / Geometry & `GROUPING SETS` (`v0.11.0`)**:
  - `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `EncodeWALFrameBatch`, `DecodeWALFrameBatch`, R\*-Tree `+aux` / `QueryRTreeKNN` / `rtree_knn()` / `RegisterRTreeGeometry`, and single-scan `GROUPING SETS` / `ROLLUP` / `CUBE` + `GROUPING(...)`.
- **Session Changesets (`RGC1`/`RGP1`), `AES-256-GCM` Encryption, `UPDATE ... FROM`, `MERGE JOIN`, Bloom Semi/Anti-Joins & `JSONB` (`v0.9.0`–`v0.10.0`)**:
  - `StartSession` / `Changeset` / `Patchset` / `ApplyChangeset` / `InvertChangeset` / `ConcatChangesets` / `InspectChangeset`, `OpenEncrypted` (`PRAGMA hexkey` / `rekey` / `cipher_status`), `UPDATE ... FROM ... RETURNING`, streaming `MERGE JOIN`, 64-bit Bloom semi/anti-joins, binary `JSONB`, `PRAGMA auto_vacuum = INCREMENTAL`, `sqlite_dbpage`, and `VerifyPageChecksums`.
- **Histograms (`sqlite_stat4`), `AUTOMATIC COVERING INDEX`, Cost-Based Join Optimizer, Windows, `WITHOUT ROWID`, `FTS5` & `WAL` (`v0.1.0`–`v0.8.0`)**:
  - Complete `sqlite_stat1`/`sqlite_stat4` cost optimizer, `INDEXED BY` / `NOT INDEXED`, partial/covering indexes, SQL:2003 `ROWS`/`RANGE`/`GROUPS`/`EXCLUDE` windows, `GENERATED ALWAYS AS`, `BackupTo` / `VACUUM INTO`, `WITHOUT ROWID`, `FTS5` (`porter`/`unicode61`/`bm25`/`NEAR`), `WAL` snapshot readers, Foreign Keys, Triggers, Views, CTEs, and `ATTACH`/`DETACH`.

---

## Representative Benchmarks (`v0.12.0`)

Measured with `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench 'Benchmark(FullScanExprFilter|ExpressionIndexSeek|StrictTableInsertAndPercentile)' -benchmem -count=3 ./...` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`; medians of 3 runs):

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkFullScanExprFilter_5000Rows-16` | `4,889,701` (`4.89 ms`) | `5,763,204` | `55,663` | Unindexed full-table scan evaluating `WHERE LOWER(email) = ?` across `5,000` rows |
| `BenchmarkExpressionIndexSeek_5000Rows-16` | `46,747` (`0.047 ms`) | `61,530` | `798` | Matched Expression Index B-Tree seek (`idx_bench_email_lower`) on `5,000` rows — **104.6x faster**, **93.7x less memory**, **69.8x fewer allocs** |
| `BenchmarkStrictTableInsertAndPercentile-16` | `7,977,172` (`7.98 ms`) | `17,019,710` | `110,131` | `200`-row `STRICT` table transactional insert + `GROUP BY` `MEDIAN`, `PERCENTILE_CONT(0.95)`, `PERCENTILE_DISC(0.95)` & `MODE` |
