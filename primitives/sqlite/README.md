# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.17.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Native SQL `QUALIFY <expr>` Post-Window Filtering, Native SQL `LATERAL` Correlated Subquery Joins (`CROSS JOIN LATERAL`, `INNER JOIN LATERAL`, `LEFT JOIN LATERAL`, `, LATERAL`), Frame-of-Reference (`FOR`) + Order-Preserving Dictionary-Encoded Columnar Zone-Map Block Pruning (`CompressedZoneMapColumn`, `BuildInt64ZoneMapColumn`, `BuildStringDictZoneMapColumn`, `FilterRowIDs`, `MarshalBinary` / `UnmarshalZoneMapColumn`, `PersistZoneMapShadowSegment` / `LoadZoneMapShadowSegment`), Adaptive Query Execution (`AQE` — `AdaptiveJoinConfig`, `AdaptiveJoinStats`, `StageRuntimeStats`, `CollectStageRuntimeStats`, `ExecuteAdaptiveJoinPlan`, `PRAGMA adaptive_execution`), Algebraic $\mathbb{Z}$-Bag Incremental Materialized Views (`IncrementalMaterializedView`, `IVMDeltaRow`, `IVMMaintenanceStats`, `CreateIncrementalView`, `ApplyIVMDelta`, `CREATE INCREMENTAL VIEW ... AS SELECT ...`), Native SQL `PIVOT` & `UNPIVOT` Relational Operators (`FROM tbl PIVOT (SUM(val) FOR col IN (...))` & `UNPIVOT (val FOR col IN (...))`), Native SQL:2016 `MERGE INTO` Statement Executor (`MERGE INTO <target> [AS t] USING <source_or_subquery> [AS s] ON <join_expr> WHEN MATCHED [AND <cond>] THEN UPDATE SET ... | DELETE WHEN NOT MATCHED [AND <cond>] THEN INSERT (...) VALUES (...) [RETURNING ...]`), Adaptive Morsel-Driven Parallel Scan & Hash-Aggregate Executor (`MorselParallelConfig`, `MorselAggSpec`, `MorselAggResult`, `ExecuteMorselParallelScanAgg`, `ExecuteMorselParallelBatchesAgg`), SQL/PGQ-Inspired Bounded Graph-Path `MATCH` Engine (`GraphEdgeSpec`, `GraphPathQuery`, `GraphPathMatch`, `GraphPathReport`, `ExecuteGraphPathMatch`), Cost-Based `DPccp` Connected-Subgraph Multi-Join Optimizer (`PlanJoinOrderDP`, `OptimizeJoinOrderDP`, `sqlite_stat1`/`sqlite_stat4` selectivity cost model for $k \in [2, 10]$ relations, `JOIN ORDER FIXED` hint & `PRAGMA join_order_fixed`), Runtime 64-byte Split-Block Bloom Filter Pushdown on Vectorized Hash-Join (`RuntimeBloomFilter`, `ExecuteVectorizedBloomHashJoin`, `BloomJoinStats`, `USING VECTORIZED HASH JOIN (... AND BLOOM FILTER)`), SQL `ASOF JOIN` & `LEFT ASOF JOIN` Point-in-Time Temporal Alignment engine (`ON l.key = r.key AND l.ts >= r.ts` with `>=`, `>`, `<=`, `<` inequality predicates & `ExecuteVectorizedAsofJoin`), Vectorized Columnar Batch Scan, Linear-Probing Hash Aggregation & Hash-Join engine (`VectorizedBatch`, `ScanTableVectorized`, `ScanTableVectorizedStream`, `ExecuteVectorizedAggregate`, `ExecuteVectorizedGroupBy`, `ExecuteVectorizedHashJoin`, `PRAGMA vectorized_execution`, `VectorizedBatchesLastQuery`), SQL:2011 Window Frame `EXCLUDE` engine (`ROWS` / `RANGE` / `GROUPS` with `EXCLUDE CURRENT ROW`, `EXCLUDE GROUP`, `EXCLUDE TIES`, `EXCLUDE NO OTHERS` across `SUM`, `COUNT`, `AVG`, `MIN`, `MAX`, `TOTAL`, `GROUP_CONCAT`, `STRING_AGG`, `ARRAY_AGG`, `JSON_GROUP_ARRAY`, `FIRST_VALUE`, `LAST_VALUE`, `NTH_VALUE`), Multi-Column Row-Value Comparison & Composite B-Tree Range/Keyset Seek engine (`(a, b) = / != / < / <= / > / >= / IS / IS NOT / BETWEEN / IN ((x1, y1), ...)`, `WHERE (created_at, id) > (?, ?) ORDER BY created_at, id LIMIT k`), True Expression Index & Optimizer Pushdown engine (`CREATE [UNIQUE] INDEX idx ON tbl((expr), ... [WHERE ...])`, covering index-only scans with `TableLookupsLastQuery() == 0`), SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` Type-Enforced Table runtime (`INT`, `INTEGER`, `REAL`, `TEXT`, `BLOB`, `ANY`), SQL:2003 Ordered-Set & Statistical Quantile Aggregate engine (`PERCENTILE_CONT`, `PERCENTILE_DISC`, `MEDIAN`, `MODE` with `WITHIN GROUP (ORDER BY ...)`, `FILTER (WHERE ...)`, and `GROUPING SETS` / `ROLLUP` / `CUBE`), Online Physical WAL-Frame Streaming Replication engine (`RGW1` wire protocol, `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `EncodeWALFrameBatch`, `DecodeWALFrameBatch`), SQLite 3.24+ Multi-D `R*-Tree` Spatial Engine (`+aux` auxiliary columns, Beckmann-Kriegel-Schneider-Seeger overlap-minimizing splits, priority-queue best-first $k$-NN via `QueryRTreeKNN` & `rtree_knn()`, custom geometry callbacks via `RegisterRTreeGeometry` + built-in `rtree_circle` / `rtree_polygon` `MATCH`), SQL:1999 Analytical `GROUPING SETS` / `ROLLUP` / `CUBE` & `GROUPING(...)` bitmask single-scan aggregation engine, Binary Session `changeset` / `patchset` replication engine (`RGC1` / `RGP1`, `StartSession`, `ApplyChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`), Authenticated At-Rest Page & WAL Encryption engine (`AES-256-GCM` + RFC 5869 `HKDF-SHA-256`, `OpenEncrypted`, `PRAGMA hexkey` / `rekey` / `cipher_status`), PostgreSQL / SQLite 3.33+ `UPDATE ... FROM` Join & `RETURNING` executor, Streaming Two-Pointer Sort-Merge Equi-Join engine (`MERGE JOIN`), 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join decorrelation planner (`USING BLOOM HASH SEMI JOIN` / `USING BLOOM HASH ANTI JOIN`), SQLite 3.45+ Binary `JSONB` Format & Zero-Parse Header-Skipping Path runtime (`EncodeJSONB`, `DecodeJSONB`, `jsonb*()`), Incremental & Full Auto-Vacuum Pointer-Map engine (`PRAGMA auto_vacuum = NONE | FULL | INCREMENTAL`, `PRAGMA incremental_vacuum[(N)]`), `sqlite_dbpage` raw page virtual table & SHA-256 Merkle + CRC32C page checksum verifier (`VerifyPageChecksums`), Multi-Column Histogram & Skew Selectivity Planner (`sqlite_stat4`), Automatic Transient Join Lookup Index engine (`USING AUTOMATIC COVERING INDEX`), Cost-Based Multi-Table Join Optimizer, `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Covering Index-Only Scan planner (`USING COVERING INDEX`), `ANALYZE` (`sqlite_stat1` & `sqlite_stat4`) planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Unencrypted database and `<db>-wal` files created by `primitives/sqlite` — including `STRICT` tables, `WITHOUT ROWID, STRICT` tables, composite indexes, and Expression Indexes, as well as encrypted databases rekeyed back to plaintext via `PRAGMA rekey = ''` — remain **100% byte-for-byte standard SQLite3 format**, passing `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperating bidirectionally with standard SQLite3 (`v3.28+` / `v3.37+` / `v3.45+` / `v3.51+`) without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1 (`LargestRootPage` at `[52:56]`, `IncrementalVacuum` at `[64:68]`), big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), `UndefinedValue()` changeset column marker, JSON subtype propagation, storage-class ordering, and column type affinities |
| SQL `QUALIFY`, `LATERAL` Correlated Joins & `FOR`/Dict Zone-Map Column Pruning | `qualify_and_lateral.go`, `zonemap_column.go` | Native SQL `QUALIFY <expr>` post-window filtering (evaluating both projected `SELECT` window aliases and inline `QUALIFY` window functions prior to `SELECT` projection finalization, `DISTINCT`, `ORDER BY`, and `LIMIT`/`OFFSET`), native SQL `LATERAL` correlated subqueries (`CROSS JOIN LATERAL`, `INNER JOIN LATERAL`, `LEFT JOIN LATERAL`, `, LATERAL` with `NULL`-padded left-outer semantics, optional `AS alias(cols...)`, and correlated B-Tree index seeks), and Frame-of-Reference (`FOR`) + Order-Preserving Dictionary-Encoded `CompressedZoneMapColumn` (`BuildInt64ZoneMapColumn`, `BuildStringDictZoneMapColumn`, `FilterRowIDs`, `MiniBloom64`, Castagnoli CRC32C `MarshalBinary` / `UnmarshalZoneMapColumn`, and `/usr/bin/sqlite3`-compatible shadow-table BLOB persistence) |
| Adaptive Query Execution (`AQE`), Incremental Materialized Views (`IVM`) & SQL `PIVOT` / `UNPIVOT` | `adaptive_exec_ivm_and_pivot.go` | Stage-boundary runtime statistics collector (`CollectStageRuntimeStats` — actual row count, distinct-key cardinality, heavy-hitter Zipf skew), dynamic `ExecuteAdaptiveJoinPlan` (`SortMergeJoin` -> lock-free parallel `BroadcastHashJoin` when runtime build rows `< BroadcastRowThreshold`, plus `SkewSplitPartitionedHashJoin` replicating heavy-hitter build keys across `SkewSplitFactor` sharded probe buckets), signed-multiplicity $\mathbb{Z}$-bag (`Weight int64`) `IncrementalMaterializedView` (`CreateIncrementalView`, `ApplyIVMDelta`, `CREATE INCREMENTAL VIEW ... AS SELECT ...`) maintaining projections, filters, bilinear inner equi-joins $\Delta(R \bowtie S) = (\Delta R \bowtie S) \cup (R' \bowtie \Delta S)$, and `GROUP BY` `COUNT`/`SUM`/`AVG`/`MIN`/`MAX` with ordered-multiset extremum deletion fallback on persisted standard SQLite3 B-Tree mirror tables, and native SQL `PIVOT` & `UNPIVOT` relational operators |
| SQL:2016 `MERGE INTO`, Morsel-Driven Parallel Scan-Agg & SQL/PGQ Graph `MATCH` | `merge_morsel_and_pgq.go` | Native SQL:2016 `[WITH ...] MERGE INTO <target> [AS t] USING <source_table_or_subquery> [AS s] ON <join_expr> WHEN MATCHED [AND <cond>] THEN UPDATE SET ... \| DELETE WHEN NOT MATCHED [AND <cond>] THEN INSERT (...) VALUES (...) [RETURNING ...]` transactional B-Tree executor (supporting `WITHOUT ROWID`, `STRICT`, triggers, FKs, secondary indexes, and SQL:2016 duplicate-mutation cardinality checks), Adaptive Morsel-Driven Parallel Scan & Hash-Aggregate Executor (`MorselParallelConfig`, `MorselAggSpec`, `MorselAggResult`, `ExecuteMorselParallelScanAgg`, `ExecuteMorselParallelBatchesAgg`) with lock-free atomic cursor work-stealing + deterministic SQL `GROUP BY` parity verification, and SQL/PGQ-Inspired Bounded Graph-Path `MATCH` Engine (`GraphEdgeSpec`, `GraphPathQuery`, `GraphPathMatch`, `GraphPathReport`, `ExecuteGraphPathMatch`) for cycle-free bounded-hop `(src)-[e*1..MaxHops]->(dst)` reachability, bottleneck capacity, and shortest/minimum-fee settlement chains |
| `DPccp` Multi-Join Optimizer, Split-Block Bloom Hash-Join & Temporal `ASOF JOIN` | `dpccp_bloom_and_asof.go` | Moerkotte-Neumann `DPccp` connected-subgraph & complement-pair bitmask dynamic programming optimizer (`PlanJoinOrderDP`, `OptimizeJoinOrderDP`, $k \in [2, 10]$ relations, `JOIN ORDER FIXED` SQL hint & `PRAGMA join_order_fixed`), 64-byte cache-line Split-Block `RuntimeBloomFilter` (`[8]uint64` per block) + `ExecuteVectorizedBloomHashJoin` returning `BloomJoinStats` (`USING VECTORIZED HASH JOIN (... AND BLOOM FILTER)`), and SQL `ASOF JOIN` / `LEFT ASOF JOIN` (`>=`, `>`, `<=`, `<` point-in-time matching without future lookahead, `SEARCH ... USING [LEFT] ASOF JOIN`) + `ExecuteVectorizedAsofJoin` |
| Vectorized Columnar Engine, SQL:2011 Window `EXCLUDE` & Row-Value B-Tree Seeks | `vectorized_window_and_rowvalue.go` | Zero-copy Table/Covering-Index B-Tree page decode into contiguous typed `VectorizedBatch` columns (`[]int64`, `[]float64`, `[]string`, 64-bit `ValidBitmap` popcount), open-addressing linear-probing `uint64` hash `ExecuteVectorizedGroupBy` & `ExecuteVectorizedHashJoin` (`0` inner-loop `any` boxing), automatic SQL planner acceleration (`USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY`, `USING VECTORIZED HASH JOIN`, `VectorizedBatchesLastQuery`), SQL 3-valued multi-column row-value comparisons (`=`, `!=`, `<`, `<=`, `>`, `>=`, `IS`, `IS NOT`, `BETWEEN`, `IN`), and composite B-Tree range/multi-point cursor seeks (`rowid` & `WITHOUT ROWID` early `LIMIT` stop) |
| Expression Index Pushdown, `STRICT` Tables & Ordered-Set Quantile Aggregates | `expr_index_strict_and_percentile.go` | Arbitrary deterministic SQL Expression Indexes (`LOWER(email)`, `json_extract(doc, '$.tier')` / `doc ->> '$.tier'`, `price * qty`, `COALESCE(...)`) persisted in `sqlite_schema` with standard Index B-Tree `(eval_col1, ..., rowid)` / `(eval_col1, ..., pk_cols)` keys, `=` / `IN (...)` / `<` / `<=` / `>` / `>=` / `BETWEEN` / `ORDER BY <expr>` pushdown + zero-heap-lookup covering expression projection, SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` DDL + runtime `INT`/`INTEGER`/`REAL`/`TEXT`/`BLOB`/`ANY` validation, and SQL:2003 `PERCENTILE_CONT` / `PERCENTILE_DISC` / `MEDIAN` / `MODE` (`WITHIN GROUP (ORDER BY ...)`, `FILTER`, `GROUPING SETS` / `ROLLUP` / `CUBE`) |
| WAL-Frame Streaming Replication (`RGW1`), `R*-Tree` `+aux` / $k$-NN / Geometry & `GROUPING SETS` | `walstream_rtree_and_grouping.go` | Physical page-verified `RGW1` wire codec (`EncodeWALFrameBatch`, `DecodeWALFrameBatch`, per-frame & whole-batch Castagnoli CRC32C), bounded commit replication ring (`SetReplicationLogLimit`, `ReplicationPosition`, `SnapshotWithPosition`, `ExportWALFramesSince`, idempotent/monotonic/encrypted `ApplyWALStreamBatch`), R\*-Tree perimeter/overlap-minimizing split heuristic, min-heap best-first `QueryRTreeKNN` & `rtree_knn` TVF, `RegisterRTreeGeometry` + built-in 2D `rtree_circle` & `rtree_polygon` (`RTreeDisjoint` pruning & `RTreeFullyWithin` subtree fast-emit), and single-scan `GROUPING SETS` / `ROLLUP` / `CUBE` + `GROUPING(...)` bitmask engine |
| Session Changesets, `AES-256-GCM` Page Cipher & `UPDATE ... FROM` | `changeset_encryption_and_updatefrom.go` | `Session` row-state net diffing (`StartSession`, `Changeset` `RGC1`, compact `Patchset` `RGP1`, `ROLLBACK`/`SAVEPOINT`-exact), `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`, atomic conflict-aware `ApplyChangeset` (`ConflictOmit`/`ConflictReplace`/`ConflictAbort`), RFC 5869 `HKDF-SHA-256` + `AES-256-GCM` page/WAL/journal authenticated encryption (`OpenEncrypted`, `PRAGMA hexkey`/`rekey`/`cipher_status`, page-number AAD binding preventing bit-flips and page-swap attacks), and `[WITH ...] UPDATE ... FROM ... [JOIN ...] [WHERE ...] [RETURNING ...]` |
| Sort-Merge Joins, Bloom Semi/Anti-Joins, Binary `JSONB` & Incremental Vacuum | `merge_jsonb_and_vacuum.go` | Streaming two-pointer `MERGE JOIN` B-Tree pull cursors (`1:1`, `1:N`, `M:N` peer runs), 64-bit split-block Bloom-filter + hash semi-join & SQL 3VL null-aware anti-join decorrelation, authentic SQLite 3.45+ binary `JSONB` codec (`EncodeJSONB`, `DecodeJSONB`) & $O(\text{depth})$ header-skipping path lookup, 5-byte SQLite3 pointer-map (`ptrmap`) & `PRAGMA incremental_vacuum[(N)]` live-page relocator, `sqlite_dbpage` virtual table, and `Engine.VerifyPageChecksums` (CRC32C + SHA-256 Merkle root) |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte (or 4128-byte `AES-256-GCM` sealed) page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), external physical replica frame synchronization, lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, optional 64-byte `RGENC01\x00` authenticated cipher envelope + `4124`-byte sealed pages, crash-safe hot rollback journal (`<file>-journal`), commit page-image replication hooks, freelist trunk/leaf reuse, auto-vacuum pointer-map synchronization, file truncation, and multi-page overflow chains |
| Table, Index & `WITHOUT ROWID` Clustered B-Trees | `btree.go`, `without_rowid.go` | Table B+Trees (`0x0d` leaf, `0x05` interior), Index B-Trees (`0x0a` leaf, `0x02` interior), and exact SQLite3 `WITHOUT ROWID` clustered Index B-Trees (`[PK cols..., non-PK cols...]` + `[indexed cols..., PK cols...]` secondary indexes), PK prefix comparison (`ASC`/`DESC`), upserts, `ALTER TABLE`, Foreign Keys, and full `freeBTree` / dense root-prefix reclamation |
| SQLite JSON, Binary `JSONB`, `->`/`->>` & `json_each` / `json_tree` | `json_ext.go`, `merge_jsonb_and_vacuum.go` | Pure-Go ordered JSON DOM + SQLite 3.45+ binary `JSONB`, SQLite JSON path parser (`$.a.b[0]`, `$[#-1]`, `$[#]`), scalar JSON & `JSONB` functions (`json`, `jsonb`, `json_valid(x[,flags])`, `json_type`, `json_extract`, `jsonb_extract`, `json_array`, `jsonb_array`, `json_object`, `jsonb_object`, `json_array_length`, `json_quote`, `json_set`/`jsonb_set`, `json_insert`/`jsonb_insert`, `json_replace`/`jsonb_replace`, `json_remove`/`jsonb_remove`, `json_patch`/`jsonb_patch`), `->` / `->>` operators, `json_group_array` / `json_group_object` aggregates, and lateral correlated `json_each` / `json_tree` TVFs |
| Multi-D `R*-Tree` Spatial Virtual Tables | `rtree.go`, `walstream_rtree_and_grouping.go` | `CREATE VIRTUAL TABLE ... USING rtree(id, min0, max0, ..., +aux0, +aux1, ...)` (`1 <= D <= 5` coordinate dimensions + zero-join `_rowid`-persisted `+aux` columns), Beckmann-Kriegel-Schneider-Seeger (1990) R\*-Tree perimeter/overlap-minimizing split & `CondenseTree` reinsertion in real B-Tree shadow tables (`_rowid`, `_nodes`, `_meta`), $O(\log_M N + k)$ min-heap `QueryRTreeKNN` & `rtree_knn()`, `MATCH rtree_circle` / `rtree_polygon` / `RegisterRTreeGeometry`, and `rtree_area()` / `rtree_intersects()` / `rtree_distance()` |
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go`, `stat4_autoindex_and_fts5.go` | `CREATE VIRTUAL TABLE ... USING fts5(..., col UNINDEXED, tokenize='...')` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`), `MATCH` boolean/phrase/prefix/column/`NEAR(...)`/`^` initial-token anchor queries, `'rebuild'`/`'integrity-check'`/`'optimize'` control commands, Okapi `bm25()`, `highlight()`, and `snippet()` |
| `sqlite_stat4` Histograms & `AUTOMATIC COVERING INDEX` | `stat4_autoindex_and_fts5.go` | Canonical `sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)` sample collector (`<= 24` heavy-hitter + quantile samples encoded with SQLite Serial Type Records), skew-aware equality & range rank-interpolation cost estimator, and transient $O(1)$ `AUTOMATIC COVERING INDEX` join lookup builder & prober across `INNER`, comma, and `LEFT` joins |
| Cost-Based Join Optimizer & Index Hints | `join_hints_and_window_groups.go` | `ANALYZE` (`sqlite_stat1` + `sqlite_stat4`) & B-Tree heuristic cost-based multi-table inner-join reordering (exact DP for `<= 10` tables, greedy selector for `> 10` tables), vectorized Bloom hash-join, streaming `MERGE JOIN`, `ASOF JOIN` & Bloom semi/anti-join integration, `CROSS JOIN` / `JOIN ORDER FIXED` lexical order pinning, `LEFT JOIN` reordering barriers, and `INDEXED BY <idx>` / `NOT INDEXED` enforcement |
| Partial & Expression Indexes & Covering Scans | `partial_and_covering_index.go`, `expr_index_strict_and_percentile.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover, canonical AST normalization (`doc ->> '$.tier'` / `LOWER(email)` / `(price * qty)`), `IN (...)` & `ORDER BY <expr>` B-Tree seeks, covering index-only row & expression reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING [COVERING] INDEX` |
| `ANALYZE`, Generated Columns & Hot Backup | `analyze_generated_and_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`sqlite_stat1`) & sample histogram (`sqlite_stat4`) collector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator, and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema` (including `STRICT` & `WITHOUT ROWID` table options and SQLite3-canonical Expression Index DDL), `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` (including pointer-map verification) |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser (`ASOF JOIN` / `LEFT ASOF JOIN`, `JOIN ORDER FIXED` hints, row-value tuples `(a, b)`, `STRICT` tables, `WITHIN GROUP (ORDER BY ...)`, `GROUPING SETS` / `ROLLUP` / `CUBE`, `ROWS`/`RANGE`/`GROUPS` `EXCLUDE` windows), `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector, CTEs (`WITH` / `WITH RECURSIVE`), compound queries, SQL:2011 Window Functions, Ordered-Set Quantile Aggregates, `PRINTF`/`FORMAT`, `ARRAY_AGG`/`STRING_AGG`, `UPDATE ... FROM`, upserts, `RETURNING`, and parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.17.0"`, `AdaptiveExecutionEnabled`, `SetAdaptiveExecutionEnabled`, `LastAdaptiveJoinStats`, `GetIncrementalView`, `ListIncrementalViews`, `LastBloomJoinStats`, `JoinOrderFixed`, `SetJoinOrderFixed`, `ScanTableVectorized`, `ScanTableVectorizedStream`, `VectorizedBatchesLastQuery`, `SetVectorizedExecutionEnabled`, `SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`, `QueryRTreeKNN`, `RegisterRTreeGeometry`, `StartSession`, `ApplyChangeset`, `VerifyPageChecksums`, `BackupTo`, `TableLookupsLastQuery`), `BuildInt64ZoneMapColumn`, `BuildStringDictZoneMapColumn`, `UnmarshalZoneMapColumn`, `PersistZoneMapShadowSegment`, `LoadZoneMapShadowSegment`, `ExecuteAdaptiveJoinPlan`, `CollectStageRuntimeStats`, `CreateIncrementalView`, `ApplyIVMDelta`, `ExecuteMorselParallelScanAgg`, `ExecuteMorselParallelBatchesAgg`, `ExecuteGraphPathMatch`, `PlanJoinOrderDP`, `OptimizeJoinOrderDP`, `NewRuntimeBloomFilter`, `ExecuteVectorizedBloomHashJoin`, `ExecuteVectorizedAsofJoin`, `ExecuteVectorizedAggregate`, `ExecuteVectorizedGroupBy`, `ExecuteVectorizedHashJoin`, `OpenEncrypted`, `OpenEngine`, `EncodeJSONB`, `DecodeJSONB`, `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 0a. Native SQL `QUALIFY`, `LATERAL` Correlated Subqueries & `FOR`/Dictionary Zone-Map Column Pruning (`v0.17.0`)

```go
// 1. Native SQL QUALIFY post-window filtering (inline window functions or SELECT window aliases)
topEarners, err := db.QueryContext(ctx, `
    SELECT dept, emp, salary
    FROM payroll
    QUALIFY ROW_NUMBER() OVER (PARTITION BY dept ORDER BY salary DESC, emp ASC) <= 2
    ORDER BY dept ASC, salary DESC
`)
if err != nil {
    return err
}

// 2. Native SQL LEFT JOIN LATERAL top-K-per-group (preserving NULL-padded outer rows on 0 matches)
top2Expenses, err := db.QueryContext(ctx, `
    SELECT d.name, top2.item, top2.amount
    FROM departments d
    LEFT JOIN LATERAL (
        SELECT e.item, e.amount
        FROM expenses e
        WHERE e.dept_id = d.id
        ORDER BY e.amount DESC
        LIMIT 2
    ) AS top2 ON 1 = 1
    ORDER BY d.id ASC
`)
if err != nil {
    return err
}

// 3. Frame-of-Reference (FOR) & String-Dictionary Zone-Map Column Pruning + SQLite3 BLOB Shadow Persistence
zmCol, err := sqlite.BuildInt64ZoneMapColumn(rowIDs, eventTimestamps, validFlags, sqlite.ZoneMapConfig{
    BlockSize:  128,
    ColumnName: "event_ts",
})
if err != nil {
    return err
}
matchedRowIDs, scanStats := zmCol.FilterRowIDs(sqlite.ZoneMapRangeInt64(tsLow, tsHigh))
if err := sqlite.PersistZoneMapShadowSegment(ctx, eng, "_rawgo_zonemap_shadow", "events.event_ts.seg0", zmCol); err != nil {
    return err
}
_, _, _, _ = topEarners, top2Expenses, matchedRowIDs, scanStats
```

### 0b. Adaptive Query Execution (`AQE`), Algebraic $\mathbb{Z}$-Bag `IVM` & Native SQL `PIVOT` / `UNPIVOT` (`v0.16.0`)

```go
// 1. Adaptive Query Execution: dynamic BroadcastHashJoin switch & heavy-hitter SkewSplitPartitionedHashJoin
joinedBatches, aqeStats, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, eng, sqlite.AdaptiveJoinConfig{
    PlannedStrategy:        sqlite.AdaptiveStrategySortMerge,
    BroadcastRowThreshold:  1024,
    SkewSplitFactor:        8,
    SkewRatioThreshold:     4.0,
    SkewMinHeavyHitterRows: 64,
    Workers:                8,
    BuildTable:             "dim_campaigns",
    BuildWhere:             "active = 1",
    BuildKeyColumn:         "cid",
    BuildProjectColumns:    []string{"tier", "bonus_bp"},
    ProbeTable:             "fact_clicks",
    ProbeKeyColumn:         "cid",
    ProbeProjectColumns:    []string{"id", "spend_ct"},
})
if err != nil {
    return err
}

// 2. Algebraic Z-Bag Incremental Materialized View (SQL DDL + automatic DML or programmatic ApplyIVMDelta)
mv, err := sqlite.CreateIncrementalView(ctx, eng, "mv_regional_settlement", `
    SELECT m.region, COUNT(*) AS tx_cnt, SUM(t.amount) AS total_amt, MIN(t.amount) AS min_amt, MAX(t.amount) AS max_amt
    FROM merchants m
    INNER JOIN ledger_tx t ON m.mid = t.mid
    WHERE m.active = 1 AND t.status = 'SETTLED'
    GROUP BY m.region
`)
if err != nil {
    return err
}
ivmStats, err := sqlite.ApplyIVMDelta(ctx, eng, "mv_regional_settlement", []sqlite.IVMDeltaRow{
    {Table: "ledger_tx", Values: []sqlite.Value{sqlite.IntValue(901), sqlite.IntValue(1), sqlite.IntValue(450), sqlite.TextValue("SETTLED")}, Weight: +1},
})
if err != nil {
    return err
}

// 3. Native SQL PIVOT & UNPIVOT via *Engine or database/sql (*sql.DB)
pivotRows, err := db.QueryContext(ctx, `
    SELECT dept, Q1, Q2, Q3, Q4
    FROM quarterly_sales
    PIVOT (SUM(revenue) FOR quarter IN ('Q1', 'Q2', 'Q3', 'Q4'))
    ORDER BY dept ASC
`)
_, _, _, _, _ = joinedBatches, aqeStats, mv, ivmStats, pivotRows
```

### 1. Native SQL:2016 `MERGE INTO`, Morsel-Driven Parallel Scan-Agg & SQL/PGQ Graph `MATCH` (`v0.15.0`)

```go
// 1. Native SQL:2016 MERGE INTO via database/sql or *Engine (100% SQLite3 on-disk B-Tree compatible)
res, err := db.ExecContext(ctx, `
    MERGE INTO accounts AS t
    USING staging_deltas AS s
    ON t.code = s.code
    WHEN MATCHED AND s.close_account = 1 THEN DELETE
    WHEN MATCHED THEN UPDATE SET balance_minor = t.balance_minor + s.delta_minor, status = 'UPDATED'
    WHEN NOT MATCHED AND s.delta_minor > 0 THEN INSERT (code, balance_minor, status) VALUES (s.code, s.delta_minor, 'NEW')
`)
if err != nil {
    return err
}

// 2. Adaptive Morsel-Driven Parallel Scan & Hash-Aggregate Executor
morselRes, err := sqlite.ExecuteMorselParallelScanAgg(ctx, eng, sqlite.MorselParallelConfig{
    Table:        "ledger_postings",
    GroupColumns: []string{"region", "bucket"},
    MorselSize:   1024,
    Workers:      8,
}, []sqlite.MorselAggSpec{
    {Op: "COUNT", Column: "*", Alias: "row_cnt"},
    {Op: "SUM", Column: "amount_minor", Alias: "amt_sum"},
    {Op: "MIN", Column: "amount_minor", Alias: "amt_min"},
    {Op: "MAX", Column: "amount_minor", Alias: "amt_max"},
})
if err != nil {
    return err
}

// 3. SQL/PGQ-Inspired Bounded Graph-Path MATCH Engine
pgqRep, err := sqlite.ExecuteGraphPathMatch(ctx, eng, sqlite.GraphEdgeSpec{
    VertexTable:    "settlement_accounts",
    VertexIDColumn: "acct_id",
    VertexWhere:    "active = 1",
    EdgeTable:      "settlement_obligations",
    EdgeIDColumn:   "id",
    SrcColumn:      "src_account",
    DstColumn:      "dst_account",
    AmountColumn:   "amount_minor",
    FeeBpsColumn:   "fee_bps",
}, sqlite.GraphPathQuery{
    SrcVertex:          "BANK_NYC",
    DstVertex:          "BANK_SGP",
    MinHops:            1,
    MaxHops:            4,
    MinBottleneckMinor: 250_000,
})
_, _, _ = res, morselRes, pgqRep
```

### 2. `DPccp` Multi-Join Optimizer, Split-Block Bloom Hash-Join & Temporal `ASOF JOIN` (`v0.14.0`)

```go
// 1. Selinger / Moerkotte-Neumann DPccp Multi-Join Optimizer (k in [2, 10])
plan, err := sqlite.PlanJoinOrderDP([]sqlite.JoinRelationStats{
    {Name: "fact_orders", RowCount: 2_000_000},
    {Name: "dim_customer", RowCount: 100_000, HasPrimaryKey: true},
    {Name: "dim_campaign", RowCount: 500, FilterSelectivity: 0.01, HasPrimaryKey: true},
}, []sqlite.JoinEdgeSpec{
    {LeftRel: 0, RightRel: 1, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 20, RightAvgEqRows: 1},
    {LeftRel: 0, RightRel: 2, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 4000, RightAvgEqRows: 1},
})
if err != nil {
    return err
}

// 2. Split-Block RuntimeBloomFilter Pushdown on Vectorized Hash Join
joinedBatches, bloomStats, err := sqlite.ExecuteVectorizedBloomHashJoin(
    dimBatches, 0, factBatches, 0, []int{1}, []int{2, 3}, sqlite.DefaultVectorBatchSize,
)
if err != nil {
    return err
}

// 3. SQL ASOF JOIN & Programmatic ExecuteVectorizedAsofJoin (zero future lookahead)
ticksQuotes, err := eng.Query(ctx, `
    SELECT t.id, t.sym, t.ts, q.bid, q.ask
    FROM trades t
    LEFT ASOF JOIN quotes q ON t.sym = q.sym AND t.ts >= q.ts
    ORDER BY t.id
`)
if err != nil {
    return err
}
vecAsof, err := sqlite.ExecuteVectorizedAsofJoin(tradeBatches, quoteBatches, 0, 1, 0, 1, true)
_, _, _, _, _ = plan, joinedBatches, bloomStats, ticksQuotes, vecAsof
```

### 3. Vectorized Columnar Analytics, SQL:2011 Window `EXCLUDE` & Composite Row-Value Cursor Pagination (`v0.13.0`)

```go
// 1. Explicit Columnar Batch Scan + Linear-Probing Vectorized GroupBy & Hash-Join (zero inner-loop boxing)
factBatches, err := eng.ScanTableVectorized(ctx, "events", []string{"dim_id", "region", "cents", "score"}, sqlite.DefaultVectorBatchSize)
if err != nil {
    return err
}
dimBatches, err := eng.ScanTableVectorized(ctx, "dims", []string{"dim_id", "tier"}, sqlite.DefaultVectorBatchSize)
if err != nil {
    return err
}
joined, err := sqlite.ExecuteVectorizedHashJoin(dimBatches, 0, factBatches, 0, []int{1}, []int{2, 3}, sqlite.DefaultVectorBatchSize)
if err != nil {
    return err
}
summary, err := sqlite.ExecuteVectorizedGroupBy(joined, []int{0}, []sqlite.VectorAggSpec{
    {Op: sqlite.VectorAggCountStar, Alias: "cnt"},
    {Op: sqlite.VectorAggSum, ColIdx: 1, Alias: "total_cents"},
    {Op: sqlite.VectorAggAvg, ColIdx: 2, Alias: "avg_score"},
})
if err != nil {
    return err
}

// 2. Composite Row-Value B-Tree Keyset Pagination (pushes `(created_at, id) > (?, ?)` into composite index!)
page, err := eng.Query(ctx, `
    SELECT tenant_id, created_at, id, title
    FROM feed_items
    WHERE tenant_id = ? AND (created_at, id) > (?, ?)
    ORDER BY created_at ASC, id ASC
    LIMIT 25
`, 1, lastCreatedAt, lastID)

// 3. SQL:2011 Window Frame EXCLUDE Clauses (EXCLUDE CURRENT ROW / GROUP / TIES / NO OTHERS)
winRows, err := eng.Query(ctx, `
    SELECT
        id,
        SUM(val) OVER (PARTITION BY dept ORDER BY ord GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP) AS peer_neighbors,
        ARRAY_AGG(tag) OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW) AS neighbors
    FROM win_scores
`)
_, _, _ = summary, page, winRows
```

### 4. True Expression Indexes, SQLite 3.37+ `STRICT` Tables & `WITHIN GROUP` Quantile Aggregates (`v0.12.0`)

```go
_, err := eng.Exec(ctx, `
    CREATE TABLE customers (
        id     INTEGER PRIMARY KEY,
        email  TEXT NOT NULL,
        doc    TEXT NOT NULL,
        price  REAL NOT NULL,
        qty    INT  NOT NULL
    ) STRICT;
    CREATE UNIQUE INDEX idx_cust_email_lower ON customers(LOWER(email));
    CREATE INDEX idx_cust_tier_total ON customers((doc ->> '$.tier'), (price * qty));
`)
```

### 5. Standard `database/sql` Driver (`"rawgo-sqlite"`) with `JSONB`, `WITHOUT ROWID` & `WAL`

```go
db, err := sqlite.Open("/path/to/app.sqlite?_journal_mode=WAL&_foreign_keys=on")
if err != nil {
    return err
}
defer db.Close()
```

---

## SQL Support Matrix (`v0.17.0`)

- **Native SQL `QUALIFY <expr>` Post-Window Filtering (`v0.17.0`)**:
  - Full parser, AST, planner, `EXPLAIN QUERY PLAN`, `*Engine`, and `database/sql` support for `QUALIFY <expr>` after `WHERE` / `GROUP BY` / `HAVING` / `WINDOW` and prior to `SELECT` projection finalization, `DISTINCT`, `ORDER BY`, and `LIMIT` / `OFFSET` — supporting both inline window expressions inside `QUALIFY` and `SELECT` window aliases.
- **Native SQL `LATERAL` Correlated Subquery Joins (`v0.17.0`)**:
  - Supports `CROSS JOIN LATERAL (...) [AS] alias`, `[INNER] JOIN LATERAL (...) [AS] alias [ON ...]`, `LEFT [OUTER] JOIN LATERAL (...) [AS] alias [ON ...]` (preserving `NULL`-padded outer rows when the correlated subquery returns `0` rows or fails `ON`), comma `, LATERAL (...) [AS] alias`, optional column rename lists `AS alias(c1, c2, ...)`, chained multi-level `LATERAL` correlations, and correlated B-Tree index seeks inside `LATERAL` subqueries.
- **Frame-of-Reference (`FOR`) + Order-Preserving Dictionary Columnar Zone-Map Block Pruning (`v0.17.0`)**:
  - `BuildInt64ZoneMapColumn`, `BuildStringDictZoneMapColumn`, `(c *CompressedZoneMapColumn) FilterRowIDs(...) ([]int64, ZoneMapScanStats)`, `MarshalBinary() ([]byte, error)` / `UnmarshalZoneMapColumn([]byte)` (Castagnoli CRC32C verified), and `PersistZoneMapShadowSegment` / `LoadZoneMapShadowSegment` (`100%` `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"` compatible), skipping `> 95%–99%` of cold blocks with `0` row decodes in skipped blocks.
- **Adaptive Query Execution (`AQE` — `v0.16.0`)**:
  - Runtime stage-boundary statistics collection (`CollectStageRuntimeStats`, `StageRuntimeStats`: exact non-filtered row count, distinct-key cardinality, heavy-hitter frequencies, Zipf skew ratio) feeding `ExecuteAdaptiveJoinPlan` (`AdaptiveJoinConfig`, `AdaptiveJoinStats`, `PRAGMA adaptive_execution = ON | OFF`).
  - Dynamically switches a planned `SortMergeJoin` / `PartitionedHashJoin` into a lock-free parallel `BroadcastHashJoin` (with shared `RuntimeBloomFilter`) whenever actual runtime build rows fall below `BroadcastRowThreshold`, and mitigates Zipf heavy-hitter skew via `SkewSplitPartitionedHashJoin` (replicating hot build keys across `SkewSplitFactor` partitions while sharding hot probe rows round-robin across those sub-buckets).
- **Algebraic $\mathbb{Z}$-Bag Incremental Materialized Views (`IVM` — `v0.16.0`)**:
  - Signed-multiplicity $\mathbb{Z}$-bag (`IVMDeltaRow.Weight`: `+1` insert, `-1` delete/retraction) algebraic maintenance (`CreateIncrementalView`, `ApplyIVMDelta`, `CREATE INCREMENTAL VIEW <name> AS SELECT ...`, `DROP INCREMENTAL VIEW`) across projections, `WHERE` filters, multi-way inner equi-joins $\Delta(R \bowtie S) = (\Delta R \bowtie S) \cup (R' \bowtie \Delta S)$, and `GROUP BY` / `HAVING` aggregates (`COUNT(*)`, `COUNT(col)`, `SUM`, `AVG`, `TOTAL`, `MIN`, `MAX` with ordered-multiset extremum deletion fallback), persisted as 100% standard SQLite3 B-Tree tables passing `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`.
- **Native SQL `PIVOT` & `UNPIVOT` Relational Operators (`v0.16.0`)**:
  - Full parser, AST, `EXPLAIN QUERY PLAN`, `*Engine`, and `database/sql` support for `FROM <rel> PIVOT (<agg>(val) [AS ...] FOR <col> IN (...)) [AS alias]` and `FROM <rel> UNPIVOT [INCLUDE NULLS | EXCLUDE NULLS] (<val_col> FOR <name_col> IN (...)) [AS alias]`, composable with `WHERE`, `JOIN`, `ORDER BY`, `LIMIT`, CTEs, and chained `PIVOT` $\leftrightarrow$ `UNPIVOT` pipelines.
- **Native SQL:2016 `MERGE INTO` Statement Execution (`v0.15.0`)**:
  - Full `[WITH [RECURSIVE] ...] MERGE INTO <target> [[AS] t] USING <source_table_or_subquery> [[AS] s] ON <join_expr> { WHEN MATCHED [AND <cond>] THEN UPDATE SET ... | DELETE | DO NOTHING | WHEN NOT MATCHED [BY TARGET] [AND <cond>] THEN INSERT [(...)] { VALUES (...) | DEFAULT VALUES } | DO NOTHING }+ [RETURNING ...]` wired directly into the SQL parser, `EXPLAIN QUERY PLAN`, `*Engine.Exec`/`*Engine.Query`, and `database/sql` `DB.ExecContext`/`DB.QueryContext`.
  - Executes inside an atomic internal savepoint across `rowid`, `WITHOUT ROWID`, and `STRICT` tables while firing `BEFORE`/`AFTER` `INSERT`/`UPDATE`/`DELETE` triggers, enforcing Foreign Keys & secondary/expression indexes, enforcing SQL:2016 cardinality errors (`ErrConstraint`) when multiple source rows mutate the same target row, and preserving **100% `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`** binary format compatibility on disk (`PRAGMA prefer_merge_join` / `MERGE JOIN` remains 100% intact).
- **Adaptive Morsel-Driven Parallel Scan & Hash-Aggregate Executor (`v0.15.0`)**:
  - Partition table scans or `VectorizedBatch` slices into fixed-size morsels (`MorselParallelConfig`, `MorselAggSpec`, `MorselAggResult`, `ExecuteMorselParallelScanAgg`, `ExecuteMorselParallelBatchesAgg`), dispatch across bounded `Workers` goroutines claiming morsels via a lock-free atomic cursor (`atomic.Int64`) with immediate `context.Context` cancellation, accumulate per-worker local hash aggregates (`COUNT(*)`, `COUNT(col)`, `SUM`, `MIN`, `MAX` preserving exact `int64` / `float64` storage classes), and deterministically merge in canonical SQLite group-key order (`ParityVerified == true` against SQL `GROUP BY`).
- **SQL/PGQ-Inspired Bounded Graph-Path `MATCH` Engine (`v0.15.0`)**:
  - Evaluates bounded-hop `(src)-[e*MinHops..MaxHops]->(dst)` simple-path graph queries (`GraphEdgeSpec`, `GraphPathQuery`, `GraphPathMatch`, `GraphPathReport`, `ExecuteGraphPathMatch`) over any SQLite vertex and directed edge tables (e.g., interbank settlement obligations `(src_account, dst_account, amount_minor, fee_bps)`), enforcing cycle-free simple paths (`CyclesPruned`), computing path bottleneck capacity (`min(amount_minor)`), cumulative fee basis points (`sum(fee_bps)`), and net settled proceeds, and surfacing `ShortestPath`, `MinFeePath`, and `MaxBottleneckPath`.
- **Cost-Based `DPccp` Connected-Subgraph Multi-Join Optimizer (`v0.14.0`)**:
  - Selinger / Moerkotte-Neumann `DPccp` connected-subgraph & complement-pair bitmask dynamic programming (`PlanJoinOrderDP`, `OptimizeJoinOrderDP`, `JoinRelationStats`, `JoinEdgeSpec`, `JoinPlanNode`) over $k \in [2, 10]$ relations (`MaxDPJoinRelations = 10`), evaluating only connected join subgraphs (`55` vs `1,023` naive states on a 10-table chain) and smoothly connecting multi-component graphs when needed.
  - Integrated into SQL multi-way inner `JOIN` optimization (`sqlite_stat1` / `sqlite_stat4` row counts + index selectivity), reordering selective dimension tables declared last in lexical `FROM` order to lead execution and surfacing the chosen order in `EXPLAIN QUERY PLAN`, while honoring `CROSS JOIN`, `SELECT JOIN ORDER FIXED ...`, `OPTION (JOIN ORDER FIXED)`, `/*+ JOIN ORDER FIXED */`, and `PRAGMA join_order_fixed = ON | OFF`.
- **Runtime Split-Block Bloom Filter Pushdown on Vectorized Hash-Join (`v0.14.0`)**:
  - Cache-line-aligned 64-byte (`[8]uint64`) Split-Block `RuntimeBloomFilter` (`NewRuntimeBloomFilter`, `InsertInt64`, `InsertString`, `InsertFloat64`, `MayContainInt64`, `MayContainString`, `MayContainFloat64`, `FalsePositiveRateEstimate`) constructed in a fused pass alongside the linear-probing hash table during `ExecuteVectorizedBloomHashJoin`, returning exact `BloomJoinStats` (`ProbeInputRows`, `BloomFilteredRows`, `HashProbesExecuted`, `MatchedRows`) and integrated into SQL vectorized hash joins (`SEARCH ... USING VECTORIZED HASH JOIN (... AND BLOOM FILTER)`, `Engine.LastBloomJoinStats()`).
- **SQL `ASOF JOIN` & `LEFT ASOF JOIN` Temporal Point-in-Time Alignment (`v0.14.0`)**:
  - Native SQL `FROM left_tbl l [LEFT] ASOF [INNER|OUTER] JOIN right_tbl r ON l.key = r.key AND l.ts >= r.ts` supporting `>=`, `>`, `<=`, and `<` temporal inequalities (including reversed `r.ts <= l.ts` operand normalization and multi-column equality keys) with binary search over sorted per-partition timelines — guaranteeing zero future lookahead (`ts` strictly bounded) and surfacing `SEARCH <table> USING [LEFT] ASOF JOIN (...)` in `EXPLAIN QUERY PLAN`.
  - Programmatic `ExecuteVectorizedAsofJoin(leftBatches, rightBatches, leftKeyCol, leftTsCol, rightKeyCol, rightTsCol, leftJoin)` operating directly over `VectorizedBatch` columns (`int64`, `float64`, `string` keys and `int64`/`float64` timestamps).
- **Vectorized Columnar Batch Scan, Aggregation & Hash-Join (`v0.13.0`)**:
  - Public columnar API (`VectorizedBatch` with contiguous `[]int64`, `[]float64`, `[]string` slices and 64-bit `[]uint64` validity bitmaps, `ScanTableVectorized`, `ScanTableVectorizedStream`, `ExecuteVectorizedAggregate`, `ExecuteVectorizedGroupBy`, and `ExecuteVectorizedHashJoin`) using SplitMix64/FNV-1a open-addressing linear-probing `uint64` hash tables and `int32` collision chains with **0 heap allocations per warm batch** in the inner loop.
  - Planner & engine SQL acceleration (`USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY`, `SEARCH ... USING VECTORIZED HASH JOIN`, `VectorizedBatchesLastQuery() int64`, `PRAGMA vectorized_execution = ON | OFF`) with zero-copy B-Tree record decoding, covering-index vectorized streaming (`TableLookupsLastQuery() == 0`), and automatic lossless fallback for heterogeneous non-`STRICT` dynamic values.
- **SQL:2011 Window Frame `EXCLUDE` Clauses (`v0.13.0`)**:
  - Full `ROWS`, `RANGE`, and `GROUPS` frame evaluation with `EXCLUDE NO OTHERS`, `EXCLUDE CURRENT ROW`, `EXCLUDE GROUP`, and `EXCLUDE TIES` across `SUM`, `COUNT`, `AVG`, `MIN`, `MAX`, `TOTAL`, `GROUP_CONCAT`, `STRING_AGG`, `ARRAY_AGG`, `JSON_GROUP_ARRAY`, `FIRST_VALUE`, `LAST_VALUE`, and `NTH_VALUE` — verified bit-for-bit against `/usr/bin/sqlite3`.
- **Multi-Column Row-Value Comparisons & Composite B-Tree Range Seeks (`v0.13.0`)**:
  - Full SQL 3-valued logic for `(a, b, ...) = / != / < / <= / > / >= / IS / IS NOT / BETWEEN / [NOT] IN ((x1, y1), ...)` and `[NOT] IN (SELECT ...)` / scalar subquery row-value comparisons, including nested tuples.
  - Multi-column composite B-Tree range, equality, and `IN (...)` seeks across rowid secondary indexes (including implicit trailing `rowid` and covering projections) and `WITHOUT ROWID` clustered primary/secondary indexes with early `LIMIT` termination for $O(\log N + k)$ keyset cursor pagination.
- **Expression Indexes, `STRICT` Tables, Ordered-Set Quantiles, WAL Replication (`RGW1`), `R*-Tree`, `GROUPING SETS`, Session Changesets, `AES-256-GCM` Cipher, `MERGE JOIN`, Bloom Semi/Anti-Joins, `JSONB`, `FTS5` & `WAL` (`v0.1.0`–`v0.12.0`)**:
  - Complete compatibility across all prior capabilities with `0` third-party and `0` sibling dependencies.

---

## Representative Benchmarks (`v0.17.0`, `v0.16.0`, `v0.15.0`, `v0.14.0` & `v0.13.0`)

Measured with `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -count=3 ./...` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`; medians of 3 runs):

### `v0.17.0` `FOR` + Dictionary Zone-Map Block Pruning, SQL `QUALIFY` & `LATERAL` Joins

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkV0170ZoneMapInt64RangePruning_256KRows/ZoneMapFOR_BlockPruned-16` | `12,657` (`12.66 µs`) | `14,072` | `13` | `FOR` bit-packed `Int64` Zone-Map range prune (`> 99%` of `2,048` blocks skipped, `0` cold row decodes) — **15.7x faster** than `BruteForce_FullScan` (`199,223 ns/op`) |
| `BenchmarkV0170ZoneMapStringDictEqPruning_256KRows/ZoneMapDict_BlockPruned-16` | `11,103` (`11.10 µs`) | `6,144` | `5` | Order-preserving `StringDict` + `MiniBloom64` prune (`> 99%` of `2,048` blocks skipped) — **125.6x faster** than `BruteForce_StringScan` (`1,394,462 ns/op`) |
| `BenchmarkV0170SQLQualifyAndLateral/Qualify_Top2PerDept_2KRows-16` | `6,180,184` (`6.18 ms`) | `6,331,983` | `35,932` | Full SQL `QUALIFY ROW_NUMBER() OVER (PARTITION BY dept_id ORDER BY salary DESC, id ASC) <= 2` (`2,000` rows $\to$ `100` rows) |
| `BenchmarkV0170SQLQualifyAndLateral/LeftJoinLateral_IndexedTop2_50Depts-16` | `27,732,070` (`27.73 ms`) | `39,105,736` | `594,145` | Correlated `LEFT JOIN LATERAL (... WHERE p.dept_id = d.id ORDER BY p.salary DESC LIMIT 2)` with B-Tree index seeks across `50` departments |

### `v0.16.0` Adaptive Query Execution (`AQE`), Algebraic $\mathbb{Z}$-Bag `IVM` & Native SQL `PIVOT` / `UNPIVOT`

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkV0160AQEBroadcastSwitch_64KProbe-16` | `5,568,383` (`5.57 ms`) | `2,745,807` | `66,458` | `ExecuteAdaptiveJoinPlan` dynamic switch (`SortMergeJoin` $\to$ parallel `BroadcastHashJoin`, `64` build $\times$ `65,536` probe rows) |
| `BenchmarkV0160AQESkewSplitJoin_64KSkewedProbe-16` | `16,356,809` (`16.36 ms`) | `14,321,852` | `140,892` | `ExecuteAdaptiveJoinPlan` 8-way heavy-hitter `SkewSplitPartitionedHashJoin` (`2,048` build $\times$ `65,536` probe rows, 75% Zipf hot key) |
| `BenchmarkV0160IVMApplyDeltaJoinGroupAgg_10KBaseRows-16` | `25,871` (`25.87 µs`) | `65,664` | `63` | `ApplyIVMDelta` incremental $\mathbb{Z}$-bag `JOIN` + `GROUP BY` (`COUNT`, `SUM`, `MIN`, `MAX`) maintenance + B-Tree sync over `10,000` base rows |
| `BenchmarkV0160SQLPivot_4KRows-16` | `8,464,228` (`8.46 ms`) | `4,609,435` | `56,760` | Full SQL `SELECT ... FROM bench_sales PIVOT (SUM(rev) FOR qtr IN ('Q1','Q2','Q3','Q4'))` (`4,000` rows $\to$ `32` pivoted rows) |
| `BenchmarkV0160SQLUnpivot_1KWideRows-16` | `9,401,597` (`9.40 ms`) | `7,451,857` | `31,103` | Full SQL `SELECT ... FROM bench_wide UNPIVOT (val FOR qtr IN (q1, q2, q3, q4))` (`1,000` wide rows $\to$ `4,000` normalized rows) |

### `v0.15.0` SQL:2016 `MERGE INTO`, Morsel-Driven Parallel Scan-Agg & SQL/PGQ Graph `MATCH`

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkV0150MergeInto_500RowsUpsertAndDelete-16` | `115,017,612` (`115.02 ms`) | `151,036,815` | `2,155,793` | Atomic SQL:2016 `MERGE INTO` (`500` staging fills merged against `1,000`-symbol B-Tree table) |
| `BenchmarkV0150MorselParallelBatchesAgg_1Worker_64KRows-16` | `5,837,870` (`5.84 ms`) | `50,320` | `134` | `ExecuteMorselParallelBatchesAgg` (`65,536` rows in `64` morsels of `1,024`, `1` worker, `5` aggregates) |
| `BenchmarkV0150MorselParallelBatchesAgg_8Workers_64KRows-16` | `1,361,152` (`1.36 ms`) | `206,800` | `625` | `ExecuteMorselParallelBatchesAgg` (`8` work-stealing workers) — **4.29x parallel speedup** over 1 worker |
| `BenchmarkV0150GraphPathMatch_Settlement4Hops-16` | `166,348` (`0.17 ms`) | `223,128` | `1,224` | `ExecuteGraphPathMatch` (`*1..4` simple-path reachability, bottleneck & min-fee over 24-bank / 72-edge mesh) |

### `v0.14.0` `DPccp` Optimizer, Split-Block Bloom Hash-Join & Temporal `ASOF JOIN`

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkV0140PlanJoinOrderDP_10RelationsSnowflake-16` | `435,514` (`0.44 ms`) | `212,954` | `2,641` | Exact `DPccp` connected-subgraph join plan search across a 10-table (`2M`-row fact) snowflake schema |
| `BenchmarkV0140VectorizedHashJoinNoBloom_16Kx64K-16` | `4,129,512` (`4.13 ms`) | `1,808,066` | `21` | `ExecuteVectorizedHashJoin` (`16,384` build x `65,536` probe rows, 1% match selectivity) |
| `BenchmarkV0140VectorizedBloomHashJoin_16Kx64K-16` | `3,924,496` (`3.92 ms`) | `1,840,839` | `22` | `ExecuteVectorizedBloomHashJoin` (`32 KB` L1/L2 Split-Block `RuntimeBloomFilter` pruning ~98.7% of `1.3 MB` hash probes) |
| `BenchmarkV0140SQLAsofJoin_4Kx4KTicksQuotes-16` | `23,455,877` (`23.46 ms`) | `15,695,019` | `92,786` | Full SQL `SELECT ... FROM trades ASOF JOIN quotes ON sym = sym AND ts >= ts` (`4,000` x `4,000` rows, `32` symbols) |
| `BenchmarkV0140VectorizedAsofJoin_4Kx4KTicksQuotes-16` | `656,522` (`0.66 ms`) | `840,940` | `385` | Columnar `ExecuteVectorizedAsofJoin` (`4,000` x `4,000` rows) — **35.7x faster**, **18.7x less memory**, **241x fewer allocs** |

### `v0.13.0` Vectorized Execution & Composite Row-Value B-Tree Seeks

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkRowAtATimeGroupBy_12000Rows-16` | `20,342,004` (`20.34 ms`) | `30,127,141` | `145,323` | Row-at-a-time SQL `GROUP BY region` (`COUNT`, `SUM`, `MIN`, `MAX`, `AVG`) over `12,000` rows |
| `BenchmarkVectorizedGroupBySQL_12000Rows-16` | `1,492,010` (`1.49 ms`) | `222,016` | `12,116` | Planner-accelerated SQL vectorized `GROUP BY` — **13.6x faster**, **135.7x less memory**, **12.0x fewer allocs** |
| `BenchmarkVectorizedGroupByAPI_12000Rows-16` | `301,227` (`0.30 ms`) | `30,528` | `38` | `ExecuteVectorizedGroupBy` on columnar `VectorizedBatch`es — **67.5x faster**, **986.9x less memory**, **3,824x fewer allocs** |
| `BenchmarkRowAtATimeJoin_12000Rows-16` | `30,341,723` (`30.34 ms`) | `31,308,443` | `173,401` | Row-at-a-time SQL `JOIN` + `GROUP BY` (`12,000` x `1,000` rows) |
| `BenchmarkVectorizedHashJoinSQL_12000Rows-16` | `1,703,247` (`1.70 ms`) | `1,273,994` | `2,041` | Planner-accelerated SQL Vectorized Hash-Join + GroupBy — **17.8x faster**, **24.6x less memory**, **85.0x fewer allocs** |
| `BenchmarkVectorizedHashJoinAPI_12000Rows-16` | `832,338` (`0.83 ms`) | `606,009` | `148` | `ExecuteVectorizedHashJoin` + `ExecuteVectorizedGroupBy` API — **36.5x faster**, **51.7x less memory**, **1,171x fewer allocs** |
| `BenchmarkFullScanRowValueKeyset_12000Rows-16` | `32,812,679` (`32.81 ms`) | `32,423,843` | `240,721` | Unindexed `WHERE (created_at, id) > (?, ?) ORDER BY created_at, id LIMIT 25` over `12,000` rows |
| `BenchmarkCompositeIndexRowValueKeyset_12000Rows-16` | `669,501` (`0.67 ms`) | `700,296` | `9,943` | Composite B-Tree index seek (`idx_bench_facts_keyset`) — **49.0x faster**, **46.3x less memory**, **24.2x fewer allocs** |
