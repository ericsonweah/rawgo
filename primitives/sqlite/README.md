# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.11.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Online Physical WAL-Frame Streaming Replication engine (`RGW1` wire protocol, `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `EncodeWALFrameBatch`, `DecodeWALFrameBatch`), SQLite 3.24+ Multi-D `R*-Tree` Spatial Engine (`+aux` auxiliary columns, Beckmann-Kriegel-Schneider-Seeger overlap-minimizing splits, priority-queue best-first $k$-NN via `QueryRTreeKNN` & `rtree_knn()`, custom geometry callbacks via `RegisterRTreeGeometry` + built-in `rtree_circle` / `rtree_polygon` `MATCH`), SQL:1999 Analytical `GROUPING SETS` / `ROLLUP` / `CUBE` & `GROUPING(...)` bitmask single-scan aggregation engine, Binary Session `changeset` / `patchset` replication engine (`RGC1` / `RGP1`, `StartSession`, `ApplyChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`), Authenticated At-Rest Page & WAL Encryption engine (`AES-256-GCM` + RFC 5869 `HKDF-SHA-256`, `OpenEncrypted`, `PRAGMA hexkey` / `rekey` / `cipher_status`), PostgreSQL / SQLite 3.33+ `UPDATE ... FROM` Join & `RETURNING` executor, Streaming Two-Pointer Sort-Merge Equi-Join engine (`MERGE JOIN`), 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join decorrelation planner (`USING BLOOM HASH SEMI JOIN` / `USING BLOOM HASH ANTI JOIN`), SQLite 3.45+ Binary `JSONB` Format & Zero-Parse Header-Skipping Path runtime (`EncodeJSONB`, `DecodeJSONB`, `jsonb*()`), Incremental & Full Auto-Vacuum Pointer-Map engine (`PRAGMA auto_vacuum = NONE | FULL | INCREMENTAL`, `PRAGMA incremental_vacuum[(N)]`), `sqlite_dbpage` raw page virtual table & SHA-256 Merkle + CRC32C page checksum verifier (`VerifyPageChecksums`), Multi-Column Histogram & Skew Selectivity Planner (`sqlite_stat4`), Automatic Transient Join Lookup Index engine (`USING AUTOMATIC COVERING INDEX`), Cost-Based Multi-Table Join Optimizer, `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Expression Index engine, Covering Index-Only Scan planner (`USING COVERING INDEX`), SQL:2003 Window Analytic & `ROWS` / `RANGE` / `GROUPS` `EXCLUDE` frame runtime, `ANALYZE` (`sqlite_stat1` & `sqlite_stat4`) planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Unencrypted database and `<db>-wal` files created by `primitives/sqlite` — as well as encrypted databases rekeyed back to plaintext via `PRAGMA rekey = ''` — remain **100% byte-for-byte standard SQLite3 format**, passing `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperating bidirectionally with standard SQLite3 (`v3.45+` / `v3.51+`) without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1 (`LargestRootPage` at `[52:56]`, `IncrementalVacuum` at `[64:68]`), big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), `UndefinedValue()` changeset column marker, JSON subtype propagation, storage-class ordering, and column type affinities |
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
| Partial & Expression Indexes & Covering Scans | `v060_partial_covering.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover, expression index matching, covering index-only row reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING COVERING INDEX` |
| `ANALYZE`, Generated Columns & Hot Backup | `v050_analyze_gen_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`sqlite_stat1`) & sample histogram (`sqlite_stat4`) collector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator, and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema`, `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` (including pointer-map verification) |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser (`GROUPING SETS` / `ROLLUP` / `CUBE`), `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector (`id`, `parent`, `notused`, `detail`), CTEs (`WITH` / `WITH RECURSIVE`), compound queries, SQL:2003 Window Functions, `GROUPING(...)` bitmask evaluation, outer-scope correlated subquery resolution, `UPDATE ... FROM`, upserts, `RETURNING`, and parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.11.0"`, `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `ReplicationPosition`, `SetReplicationLogLimit`, `QueryRTreeKNN`, `RegisterRTreeGeometry`, `StartSession`, `ApplyChangeset`, `VerifyPageChecksums`, `BackupTo`, `TableLookupsLastQuery`), `EncodeWALFrameBatch`, `DecodeWALFrameBatch`, `OpenEncrypted`, `OpenEngine`, `EncodeJSONB`, `DecodeJSONB`, `InspectChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectFile`, `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 1. Physical WAL-Frame Streaming Replication (`RGW1`), `R*-Tree` `+aux` / $k$-NN / Geometry & `CUBE` (`v0.11.0`)

```go
// 1. Bootstrap a physical replica via SnapshotWithPosition (works for plaintext & OpenEncrypted)
snapPos, err := primary.SnapshotWithPosition(ctx, "/path/to/replica.sqlite")
if err != nil {
    return err
}
replica, err := sqlite.OpenEngine("/path/to/replica.sqlite")
if err != nil {
    return err
}
defer replica.Close()

// 2. Stream committed physical page mutations incrementally ("RGW1" + Castagnoli CRC32C)
_, _ = primary.Exec(ctx, `
    CREATE VIRTUAL TABLE poi USING rtree(id, minX, maxX, minY, maxY, +name, +tier);
    INSERT INTO poi VALUES (1, -73.99, -73.98, 40.75, 40.76, 'Midtown Station', 'gold');
`)
rawBatch, nextPos, err := primary.ExportWALFramesSince(snapPos.CommitSeq)
if err != nil {
    return err
}
repPos, err := replica.ApplyWALStreamBatch(ctx, rawBatch) // idempotent, monotonic, VACUUM-truncation safe

// 3. Best-first min-heap k-NN & custom R*-Tree geometry regions with zero user-table joins
hits, err := replica.QueryRTreeKNN(ctx, "poi", []float64{-73.985, 40.755}, 5)
circleRows, err := replica.Query(ctx, `
    SELECT id, name, tier FROM poi WHERE id MATCH rtree_circle(-73.985, 40.755, 0.05)
`)

// 4. Single-scan SQL:1999 GROUPING SETS / ROLLUP / CUBE + GROUPING(...) bitmask
cubeRows, err := primary.Query(ctx, `
    SELECT region, channel, GROUPING(region, channel) AS mask, COUNT(*), SUM(revenue)
    FROM sales
    GROUP BY CUBE(region, channel)
    HAVING GROUPING(region) = 0
    ORDER BY mask ASC, region ASC
`)
_, _, _, _, _ = nextPos, repPos, hits, circleRows, cubeRows
```

### 2. Binary Session `changeset` / `patchset` Replication, At-Rest Encryption & `UPDATE ... FROM` (`v0.10.0`)

```go
primary, err := sqlite.OpenEncrypted("/path/to/primary.sqlite", key32)
if err != nil {
    return err
}
defer primary.Close()

sess, _ := primary.StartSession("accounts")
defer sess.Close()

_, _ = primary.Query(ctx, `
    UPDATE accounts AS a
    SET balance = a.balance + adj.delta, tier = adj.next_tier
    FROM adjustments AS adj
    WHERE a.id = adj.acct_id
    RETURNING a.id, a.balance, a.tier
`)
patchset, _ := sess.Patchset() // Compact PK+changed-columns diff ("RGP1")
stats, err := replica.ApplyChangeset(ctx, patchset, func(ci sqlite.ConflictInfo) sqlite.ConflictAction {
    return sqlite.ConflictReplace
})
_, _ = stats, err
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

## SQL Support Matrix (`v0.11.0`)

- **Online Physical WAL-Frame Streaming Replication (`RGW1` Wire Protocol) (`v0.11.0`)**:
  - Deterministic, Castagnoli CRC32C-authenticated wire codec (`EncodeWALFrameBatch`, `DecodeWALFrameBatch`) failing closed with `ErrWALStreamCorrupt` on magic tamper, bit-flips, or truncation.
  - `(*Engine).ReplicationPosition()`, `(*Engine).SetReplicationLogLimit(maxCommits)` (default `256` commits retained across `WAL` checkpoints and rollback modes), consistent single-file hot snapshot `(*Engine).SnapshotWithPosition(ctx, dstPath)`, `(*Engine).ExportWALFramesSince(afterCommitSeq)`, and atomic `(*Engine).ApplyWALStreamBatch(ctx, rawBatch)`.
  - Enforces monotonic `CommitSeq` & `GenerationID` continuity (`ErrWALStreamGap` on missing commits, log eviction, or mismatched generation; idempotent no-op on duplicate/overlapping replay), shrinks replica file pages on `VACUUM` truncation, preserves standard `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"` compatibility, and supports authenticated `OpenEncrypted` (`AES-256-GCM` + `HKDF-SHA-256`) primary-to-replica streaming.
- **SQLite 3.24+ `R*-Tree` `+aux` Columns, Overlap-Minimizing Splits, $k$-NN & Custom Geometry (`v0.11.0`)**:
  - Trailing `+col` auxiliary columns (`CREATE VIRTUAL TABLE t USING rtree(id, minX, maxX, minY, maxY, +name, +category, +meta)`) persisted in `<name>_rowid` so interior directory nodes stay compact numeric bounding boxes while `SELECT` / `INSERT` / `UPDATE` / `DELETE` reconstruct full rows (`TEXT`, `INTEGER`, `REAL`, `BLOB`, `NULL`) with **zero extra user-table joins**.
  - Beckmann-Kriegel-Schneider-Seeger (1990) R\*-Tree perimeter-minimizing split-axis selection and overlap-minimizing (hypervolume tie-broken) node distribution.
  - Priority-queue best-first $k$-nearest-neighbor search via `(*Engine).QueryRTreeKNN(ctx, table, point, k)` and SQL TVF `SELECT * FROM rtree_knn('places', qx, qy, k)` (`(rowid, distance, ...auxCols)`), scalar `rtree_distance(...)`, and `LastRTreeScanStats()` pruning diagnostics (`NodesVisited << TotalNodes`).
  - Custom geometry regions via `(*Engine).RegisterRTreeGeometry(name, cb)` (`RTreeDisjoint`, `RTreePartlyWithin`, `RTreeFullyWithin`) plus pre-registered 2D `rtree_circle(cx, cy, radius)` and convex/concave `rtree_polygon(x0, y0, ...)` usable with `WHERE id MATCH ...` or `WHERE tbl MATCH ...`, pruning `RTreeDisjoint` subtrees and fast-emitting all leaves beneath `RTreeFullyWithin` directory nodes.
- **SQL:1999 Analytical `GROUPING SETS`, `ROLLUP`, `CUBE` & `GROUPING(...)` Bitmask (`v0.11.0`)**:
  - Full `GROUP BY GROUPING SETS ((a, b), (a), ())`, `GROUP BY ROLLUP(a, b, c)`, `GROUP BY CUBE(a, b)`, `GROUP BY ()`, and Cartesian comma combinations (`GROUP BY region, ROLLUP(year, quarter)`).
  - `GROUPING(expr1 [, expr2, ...])` MSB-to-LSB `int64` bitmask in `SELECT`, `HAVING`, and `ORDER BY`, cleanly disambiguating real `NULL` grouping keys (`GROUPING = 0`) from super-aggregated `NULL` padding (`GROUPING = 1`).
  - Single base-table/join scan feeding all $K$ grouping sets simultaneously (`COUNT`, `COUNT(DISTINCT ...)`, `SUM`, `AVG`, `MIN`, `MAX`, `TOTAL`, `GROUP_CONCAT`, `json_group_array`, `json_group_object`, `FILTER (WHERE ...)`, `HAVING`, `ORDER BY`, `LIMIT/OFFSET`), reporting `USE TEMP B-TREE FOR GROUPING SETS (<N> sets)` in `EXPLAIN QUERY PLAN`.
- **Session Changesets (`RGC1`/`RGP1`), `AES-256-GCM` Encryption, `UPDATE ... FROM`, `MERGE JOIN`, Bloom Semi/Anti-Joins & `JSONB` (`v0.9.0`–`v0.10.0`)**:
  - `StartSession` / `Changeset` / `Patchset` / `ApplyChangeset` / `InvertChangeset` / `ConcatChangesets` / `InspectChangeset`, `OpenEncrypted` (`PRAGMA hexkey` / `rekey` / `cipher_status`), `UPDATE ... FROM ... RETURNING`, streaming `MERGE JOIN`, 64-bit Bloom semi/anti-joins, binary `JSONB`, `PRAGMA auto_vacuum = INCREMENTAL`, `sqlite_dbpage`, and `VerifyPageChecksums`.
- **Histograms (`sqlite_stat4`), `AUTOMATIC COVERING INDEX`, Cost-Based Join Optimizer, Windows, `WITHOUT ROWID`, `FTS5` & `WAL` (`v0.1.0`–`v0.8.0`)**:
  - Complete `sqlite_stat1`/`sqlite_stat4` cost optimizer, `INDEXED BY` / `NOT INDEXED`, partial/expression/covering indexes, SQL:2003 `ROWS`/`RANGE`/`GROUPS`/`EXCLUDE` windows, `GENERATED ALWAYS AS`, `BackupTo` / `VACUUM INTO`, `WITHOUT ROWID`, `FTS5` (`porter`/`unicode61`/`bm25`/`NEAR`), `WAL` snapshot readers, Foreign Keys, Triggers, Views, CTEs, and `ATTACH`/`DETACH`.

---

## Representative Benchmarks (`v0.11.0`)

Measured with `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench="Benchmark(WALStreamVsFullBackup|RTreeKNNVsBruteForce|GroupingSetsCubeVsUnionAll)" -benchmem -benchtime=100ms -count=3 .` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`; medians of 3 runs):

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkWALStreamVsFullBackup/IncrementalWALStream_20RowDelta_2000RowDB` | `38,652,734` (`38.65 ms`) | `220,810` | `123` | Incremental `RGW1` WAL-frame export + replica apply + `fsync` (20-row delta on 2,000-row DB) — **2.87x faster**, **276.9x less memory**, **2,676x fewer allocs** than full `BackupTo` |
| `BenchmarkWALStreamVsFullBackup/FullBackupTo_2000RowDB` | `111,093,309` (`111.09 ms`) | `61,139,200` | `329,116` | Full consistent `BackupTo` snapshot copy of the 2,000-row database |
| `BenchmarkRTreeKNNVsBruteForce/QueryRTreeKNN_k10_5000Boxes` | `415,477` (`0.415 ms`) | `1,068,043` | `5,557` | Min-heap best-first `QueryRTreeKNN` (`k=10` on `5,000` 2D boxes with `+aux` columns) — **35.5x faster**, **19.2x less memory** than brute-force SQL scan |
| `BenchmarkRTreeKNNVsBruteForce/SQLTVF_rtree_knn_k10_5000Boxes` | `440,449` (`0.440 ms`) | `1,092,922` | `5,662` | SQL `SELECT ... FROM rtree_knn('places_5k', qx, qy, 10)` TVF — **33.5x faster** than brute-force SQL scan |
| `BenchmarkRTreeKNNVsBruteForce/BruteForceSQLScanSort_k10_5000Boxes` | `14,769,935` (`14.77 ms`) | `20,517,017` | `102,518` | Full table scan sorting all `5,000` boxes by Euclidean `rtree_distance(...) LIMIT 10` |
| `BenchmarkGroupingSetsCubeVsUnionAll/SingleScan_CUBE_8Sets_4000Rows` | `13,458,144` (`13.46 ms`) | `13,796,336` | `103,683` | Single-scan `GROUP BY CUBE(region, channel, quarter)` + `GROUPING(...)` (`8` sets, `4,000` rows) — **2.94x faster**, **3.78x less memory**, **4.25x fewer allocs** than `UNION ALL` |
| `BenchmarkGroupingSetsCubeVsUnionAll/EightScan_UnionAll_8Sets_4000Rows` | `39,572,832` (`39.57 ms`) | `52,128,096` | `440,361` | Equivalent 8-branch `UNION ALL` `GROUP BY` query scanning `fact_sales` 8 times |
