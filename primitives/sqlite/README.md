# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.9.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Streaming Two-Pointer Sort-Merge Equi-Join engine (`MERGE JOIN`), 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join decorrelation planner (`USING BLOOM HASH SEMI JOIN` / `USING BLOOM HASH ANTI JOIN`), SQLite 3.45+ Binary `JSONB` Format & Zero-Parse Header-Skipping Path runtime (`EncodeJSONB`, `DecodeJSONB`, `jsonb*()`), Incremental & Full Auto-Vacuum Pointer-Map engine (`PRAGMA auto_vacuum = NONE | FULL | INCREMENTAL`, `PRAGMA incremental_vacuum[(N)]`), `sqlite_dbpage` raw page virtual table & SHA-256 Merkle + CRC32C page checksum verifier (`VerifyPageChecksums`), Multi-Column Histogram & Skew Selectivity Planner (`sqlite_stat4`), Automatic Transient Join Lookup Index engine (`USING AUTOMATIC COVERING INDEX`), Cost-Based Multi-Table Join Optimizer, `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Expression Index engine, Covering Index-Only Scan planner (`USING COVERING INDEX`), SQL:2003 Window Analytic & `ROWS` / `RANGE` / `GROUPS` `EXCLUDE` frame runtime, `ANALYZE` (`sqlite_stat1` & `sqlite_stat4`) planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, Multi-D `R-Tree` spatial virtual table engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Database and `<db>-wal` files created by `primitives/sqlite` — including databases using `PRAGMA auto_vacuum = INCREMENTAL | FULL` with 5-byte pointer-map pages (`page 2`, `822`, ...), SQLite 3.45+ binary `JSONB` columns, `sqlite_stat1` and `sqlite_stat4` histogram tables, partial and expression indexes, `STORED` and `VIRTUAL` generated columns, compacted `BackupTo` / `VACUUM INTO` snapshots, `WITHOUT ROWID` clustered tables, triggers, views, `FTS5` virtual tables, and `R-Tree` spatial virtual tables — pass `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperate bidirectionally with standard SQLite3 (`v3.45+` / `v3.51+`) without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1 (`LargestRootPage` at `[52:56]`, `IncrementalVacuum` at `[64:68]`), big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), JSON subtype propagation, storage-class ordering, and column type affinities |
| Sort-Merge Joins, Bloom Semi/Anti-Joins, Binary `JSONB` & Incremental Vacuum | `v090_merge_jsonb_vacuum.go` | Streaming two-pointer `MERGE JOIN` B-Tree pull cursors (`1:1`, `1:N`, `M:N` peer runs), 64-bit split-block Bloom-filter + hash semi-join & SQL 3VL null-aware anti-join decorrelation, authentic SQLite 3.45+ binary `JSONB` codec (`EncodeJSONB`, `DecodeJSONB`) & $O(\text{depth})$ header-skipping path lookup, 5-byte SQLite3 pointer-map (`ptrmap`) & `PRAGMA incremental_vacuum[(N)]` live-page relocator, `sqlite_dbpage` virtual table, and `Engine.VerifyPageChecksums` (CRC32C + SHA-256 Merkle root) |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, crash-safe hot rollback journal (`<file>-journal`), freelist trunk/leaf reuse, auto-vacuum pointer-map synchronization, file truncation, and multi-page overflow chains |
| Table, Index & `WITHOUT ROWID` Clustered B-Trees | `btree.go`, `without_rowid.go` | Table B+Trees (`0x0d` leaf, `0x05` interior), Index B-Trees (`0x0a` leaf, `0x02` interior), and exact SQLite3 `WITHOUT ROWID` clustered Index B-Trees (`[PK cols..., non-PK cols...]` + `[indexed cols..., PK cols...]` secondary indexes), PK prefix comparison (`ASC`/`DESC`), upserts, `ALTER TABLE`, Foreign Keys, and full `freeBTree` / dense root-prefix reclamation |
| SQLite JSON, Binary `JSONB`, `->`/`->>` & `json_each` / `json_tree` | `json_ext.go`, `v090_merge_jsonb_vacuum.go` | Pure-Go ordered JSON DOM + SQLite 3.45+ binary `JSONB`, SQLite JSON path parser (`$.a.b[0]`, `$[#-1]`, `$[#]`), scalar JSON & `JSONB` functions (`json`, `jsonb`, `json_valid(x[,flags])`, `json_type`, `json_extract`, `jsonb_extract`, `json_array`, `jsonb_array`, `json_object`, `jsonb_object`, `json_array_length`, `json_quote`, `json_set`/`jsonb_set`, `json_insert`/`jsonb_insert`, `json_replace`/`jsonb_replace`, `json_remove`/`jsonb_remove`, `json_patch`/`jsonb_patch`), `->` / `->>` operators, `json_group_array` / `json_group_object` aggregates, and lateral correlated `json_each` / `json_tree` TVFs |
| Multi-D `R-Tree` Spatial Virtual Tables | `rtree.go` | `CREATE VIRTUAL TABLE ... USING rtree(id, min0, max0, ...)` (`1 <= D <= 5` dimensions), Guttman (1984) Quadratic-Split hierarchical bounding-box directory & `CondenseTree` underflow reinsertion persisted in real B-Tree shadow tables (`_rowid`, `_nodes`, `_meta`), $O(\log_M N + K)$ overlap & containment subtree pruning, and `rtree_area()` / `rtree_intersects()` |
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go`, `v080_stat4_autoindex_fts5.go` | `CREATE VIRTUAL TABLE ... USING fts5(..., col UNINDEXED, tokenize='...')` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`), `MATCH` boolean/phrase/prefix/column/`NEAR(...)`/`^` initial-token anchor queries, `'rebuild'`/`'integrity-check'`/`'optimize'` control commands, Okapi `bm25()`, `highlight()`, and `snippet()` |
| `sqlite_stat4` Histograms & `AUTOMATIC COVERING INDEX` | `v080_stat4_autoindex_fts5.go` | Canonical `sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)` sample collector (`<= 24` heavy-hitter + quantile samples encoded with SQLite Serial Type Records), skew-aware equality & range rank-interpolation cost estimator, and transient $O(1)$ `AUTOMATIC COVERING INDEX` join lookup builder & prober across `INNER`, comma, and `LEFT` joins |
| Cost-Based Join Optimizer & Index Hints | `v070_join_hints_groups.go` | `ANALYZE` (`sqlite_stat1` + `sqlite_stat4`) & B-Tree heuristic cost-based multi-table inner-join reordering (bitmask DP for `<= 8` tables, greedy selector for `> 8` tables), streaming `MERGE JOIN` & Bloom semi/anti-join integration, `CROSS JOIN` lexical order pinning, `LEFT JOIN` reordering barriers, and `INDEXED BY <idx>` / `NOT INDEXED` enforcement |
| Partial & Expression Indexes & Covering Scans | `v060_partial_covering.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover, expression index matching, covering index-only row reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING COVERING INDEX` |
| `ANALYZE`, Generated Columns & Hot Backup | `v050_analyze_gen_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`sqlite_stat1`) & sample histogram (`sqlite_stat4`) collector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator, and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema`, `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` (including pointer-map verification) |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser, `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector (`id`, `parent`, `notused`, `detail`), CTEs (`WITH` / `WITH RECURSIVE`), compound queries, SQL:2003 Window Functions, outer-scope correlated subquery resolution, upserts, `RETURNING`, and parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.9.0"`, `VerifyPageChecksums`, `BackupTo`, `TableLookupsLastQuery`), `EncodeJSONB`, `DecodeJSONB`, `JSONBBlobValue`, `OpenEngine`, `InspectFile` (`FileReport` with `AutoVacuumMode`, `FreelistCount`, `Pages.PointerMapPages`, `Stat1Entries`, `Stat4Entries`), `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 1. Binary `JSONB`, Incremental Auto-Vacuum & Page Checksums (`v0.9.0`)

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
if err != nil {
    return err
}
defer eng.Close()

// Enable incremental auto-vacuum (5-byte SQLite3 pointer-map pages + on-demand page reclamation)
_, _ = eng.Exec(ctx, `
    PRAGMA auto_vacuum = INCREMENTAL;
    CREATE TABLE events (id INTEGER PRIMARY KEY, acct TEXT NOT NULL, payload BLOB NOT NULL);
    INSERT INTO events VALUES (1, 'acct_42', jsonb('{"a":[1,true,"hi"],"metrics":{"p99":4.2}}'));
`)

// Fast zero-parse binary JSONB extraction & SQLite 3.45+ validation flags (4 = JSONB)
qr, _ := eng.Query(ctx, `
    SELECT jsonb_extract(payload, '$.metrics.p99'), payload ->> '$.a[2]', json_valid(payload, 4)
    FROM events WHERE id = 1
`)

// Reclaim up to 20 free pages on demand (relocates live high pages & truncates file cleanly)
_, _ = eng.Exec(ctx, `PRAGMA incremental_vacuum(20);`)

// Verify deterministic CRC32C + SHA-256 Merkle digest & B-Tree/freelist/ptrmap invariants
chk, err := eng.VerifyPageChecksums(ctx)
// chk.IntegrityOK == true, chk.MerkleRootSHA256, chk.LivePagesCRC32C, chk.AutoVacuumMode == "incremental"

// Direct Go JSONB codec (100% wire-compatible with SQLite 3.45+ / 3.51+)
blob, err := sqlite.EncodeJSONB([]byte(`{"ok":true}`))
text, err := sqlite.DecodeJSONB(blob) // `{"ok":true}`
```

### 2. Standard `database/sql` Driver (`"rawgo-sqlite"`) with `WITHOUT ROWID`, JSON & `R-Tree`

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
        attrs     BLOB NOT NULL,
        PRIMARY KEY (tenant_id, place_id DESC)
    ) WITHOUT ROWID;

    CREATE VIRTUAL TABLE place_bounds USING rtree(id, min_lat, max_lat, min_lon, max_lon);
`)

rows, err := db.QueryContext(ctx, `
    SELECT p.place_id, p.attrs ->> '$.name', j.value AS tag
    FROM place_bounds b
    JOIN places p ON p.tenant_id = 'acme' AND p.place_id = b.id
    JOIN json_each(p.attrs, '$.tags') AS j
    WHERE b.max_lat >= ? AND b.min_lat <= ? AND b.max_lon >= ? AND b.max_lon <= ?
`, 37.70, 37.82, -122.52, -122.36)
```

---

## SQL Support Matrix (`v0.9.0`)

- **Streaming Sort-Merge Equi-Joins & Bloom-Filter Hash Semi/Anti-Joins (`v0.9.0`)**:
  - **Streaming Two-Pointer Sort-Merge Join (`MERGE JOIN`)**: Lazy page-by-page B-Tree pull cursors over `INTEGER PRIMARY KEY`, `WITHOUT ROWID` clustered `PRIMARY KEY`, secondary B-Tree indexes, and covering indexes (`TableLookupsLastQuery() == 0`), accurately expanding `1:1`, `1:N`, and `M:N` duplicate key peer groups while guaranteeing `NULL != NULL`. Selected automatically by cost on large (`>= 256`-row) non-unique indexed equi-joins or deterministically via `PRAGMA prefer_merge_join = ON | OFF`, surfacing `SCAN ... (MERGE JOIN)` / `SEARCH ... (MERGE JOIN)` in `EXPLAIN QUERY PLAN`.
  - **64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join**: Decorrelates `WHERE expr IN (SELECT ...)` and correlated `WHERE EXISTS (SELECT 1 FROM sub WHERE sub.k = outer.k ...)` into single-pass `USING BLOOM HASH SEMI JOIN` plans, and `NOT IN` / `NOT EXISTS` into `USING BLOOM HASH ANTI JOIN` plans (toggled via `PRAGMA bloom_join = ON | OFF`), enforcing exact SQL three-valued logic (`x NOT IN (empty)` -> `TRUE` even for `x IS NULL`; `x NOT IN (..., NULL)` -> `0` rows; `x IS NULL NOT IN (non-empty)` -> filtered out; `NOT EXISTS (sub.y = NULL)` -> `TRUE`).
- **Incremental & Full Auto-Vacuum, `sqlite_dbpage` & Page Checksum Verification (`v0.9.0`)**:
  - `PRAGMA auto_vacuum = 0 | NONE | 1 | FULL | 2 | INCREMENTAL`, `PRAGMA freelist_count`, and `PRAGMA incremental_vacuum` / `PRAGMA incremental_vacuum(N)`: maintains authentic SQLite3 5-byte pointer-map pages (`page 2`, `822`, ...), dense root-page prefix (`3..LargestRootPage`), upward parent B-Tree / overflow / `sqlite_schema` pointer rewriting on live page relocation, and on-disk file truncation passing `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"`.
  - Read-only system virtual table `sqlite_dbpage(pgno, data)` (`SELECT pgno, data FROM sqlite_dbpage [WHERE pgno = ?]`) with $O(1)$ `USING INTEGER PRIMARY KEY (pgno=?)` point seeks and join integration, plus `Engine.VerifyPageChecksums(ctx)` computing deterministic Castagnoli `CRC32C` and domain-separated `SHA-256` Merkle roots across database pages.
- **SQLite 3.45+ Binary `JSONB` Format & Zero-Parse Path Functions (`v0.9.0`)**:
  - Authentic SQLite 3.45.0+ binary `JSONB` wire encoding (`EncodeJSONB`, `DecodeJSONB`, 1–9 byte element headers across types `0..12` and payload size classes `0..15`), verified bidirectionally against `/usr/bin/sqlite3` `v3.51.0`.
  - SQL functions `jsonb(x)`, `jsonb_array(...)`, `jsonb_object(...)`, `jsonb_extract(x, path, ...)` (returning SQL scalar for single scalar path or `JSONB` `BLOB` for array/object/multi-path), `jsonb_set(...)`, `jsonb_insert(...)`, `jsonb_replace(...)`, `jsonb_remove(...)`, `jsonb_patch(target, patch)`, and `json_patch(target, patch)`.
  - Upgraded `json()`, `json_extract()`, `json_type()`, `json_array_length()`, `->`, `->>`, `json_each()`, `json_tree()`, and `json_valid(x [, flags])` (bitmask `1..15`: `1`=RFC-8259 text, `2`=JSON5 text, `4`=JSONB blob, `5`=RFC-8259 or JSONB, `6`=JSON5 or JSONB, `8`=strict canonical JSONB) to accept both text JSON and binary `JSONB` `BLOB`s transparently, skipping sibling subtrees in $O(\text{depth})$ header hops.
- **Multi-Column Histogram & Skew Selectivity (`sqlite_stat4`) & `AUTOMATIC COVERING INDEX` (`v0.8.0`)**:
  - Canonical `sqlite_stat4` heavy-hitter/quantile histograms, transient $O(1)$ `USING AUTOMATIC COVERING INDEX` join lookups, and `FTS5` `UNINDEXED`, `NEAR(...)`, `^` anchor, and `'rebuild'`/`'integrity-check'`/`'optimize'` commands.
- **Cost-Based Join Reordering, Index Hints, Partial/Expression/Covering Indexes, Windows, Generated Columns, `WITHOUT ROWID`, `R-Tree` & `WAL` (`v0.1.0`–`v0.7.0`)**:
  - Complete DP/greedy join optimizer, `INDEXED BY` / `NOT INDEXED`, partial & expression indexes, `USING COVERING INDEX`, SQL:2003 `ROWS`/`RANGE`/`GROUPS`/`EXCLUDE` windows, `GENERATED ALWAYS AS`, `BackupTo` / `VACUUM INTO`, `WITHOUT ROWID`, `1..5D` `R-Tree`, `WAL` concurrent snapshot readers, Foreign Keys, Triggers, Views, CTEs, and `ATTACH`/`DETACH`.

---

## Representative Benchmarks (`v0.9.0`)

Measured with `CGO_ENABLED=0 GOWORK=off go test -run=^$ -bench=BenchmarkV090 -benchmem -benchtime=200ms .` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`):

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkV090CorrelatedSubqueryBaseline` | `351,399,003` (`351.40 ms`) | `304,681,824` | `4,043,120` | `800 x 500` correlated `EXISTS` subquery evaluated per outer row (`PRAGMA bloom_join = OFF`) |
| `BenchmarkV090BloomHashSemiJoin` | `1,675,337` (`1.68 ms`) | `1,898,581` | `15,709` | 64-bit split-block Bloom-filter + hash `USING BLOOM HASH SEMI JOIN` — **209.7x faster**, **160.5x less memory** |
| `BenchmarkV090JSONTextExtractDeep` | `38,779,183` (`38.78 ms`) | `20,871,914` | `381,356` | `json_extract(doc, '$.target.metrics.tail_p99')` across `250` ~3.5 KB text JSON docs with heavy sibling subtrees |
| `BenchmarkV090JSONBBinaryExtractDeep` | `1,477,361` (`1.48 ms`) | `4,423,509` | `4,330` | `jsonb_extract(doc, '$.target.metrics.tail_p99')` header-skipping over binary `JSONB` — **26.2x faster**, **88.1x fewer allocs** |
| `BenchmarkV090SortMergeJoin` | `6,092,377` (`6.09 ms`) | `3,728,327` | `22,226` | Streaming two-pointer covering `MERGE JOIN` (`1,000 x 1,000` -> `5,000` M:N rows, `0` table lookups) |
