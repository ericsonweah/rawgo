# Part IV — Pure-Go SQLite `v0.17.0` (`QUALIFY`, `LATERAL` & `CompressedZoneMapColumn`), `Ukkonen` / `Aho` / `Bitap` / `RePair` / `rANS`, `SchemaReg` & `EventSource` CQRS (`77x`), `QC-LDPC` & `CA-SCL` Polar, `GraphQL` APQ/`@defer`, `Cache` `v0.3.0` & K8s `Reconcile` `v0.3.0`, `Raft` `v0.3.0` & Wasm/WASI Sandboxes

[← Part III: Isomorphic Blade, Live & Vanilla ESM](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part V — Zero-Trust Identity, Threshold Custody, Treasury & RawX Ops →](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)

RawGo treats persistence, analytical SQL & compressed zone-map pruning, adaptive query execution & incremental view maintenance, suffix/automaton/grammar/ANS string indexing, schema-evolved CQRS event sourcing, near-Shannon `QC-LDPC` & `CA-SCL` Polar channel coding, GraphQL security/APQ/`@defer`, unified `SWR`/`Singleflight`/`W-TinyLFU` caching, Kubernetes-style `ResourceVersion` CAS / `Finalizers` / cascading GC / durable WAL saga reconciliation, distributed `2PC`/`3PC` & zero-alloc sharding, deterministic network calculus & WebRTC data channels, lock-free/transactional-memory concurrency, consensus, local-first collaboration, and multi-tenant execution sandboxing with uncompromising rigor: **zero CGo**, **zero third-party drivers**, **single-writer `LOCK` fencing**, **Castagnoli CRC32C / AEAD bitrot detection**, **deterministic fuel/quota enforcement**, and **explicit separation between linearizable quorum replication, cross-shard 2PC/3PC, and eventual epidemic/CRDT convergence**.

---

## 4.1 Pure-Go `primitives/sqlite` (`v0.17.0`) Storage Architecture

`github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.17.0`) is a 100% pure-Go (`CGO_ENABLED=0`, zero CGo, zero `unsafe` C transpilation) implementation of the **SQLite 3 file format** (`SQLite format 3\x00`, `readVersion=1/2`, `writeVersion=1/2`) and `<db>-wal` Write-Ahead Log engine, usable both via Go's standard `database/sql` (`"rawgo-sqlite"` / `"rawgo-sqlite3"`) and directly via `*sqlite.Engine`. Unencrypted databases—including `QUALIFY` & `LATERAL` queries, shadow-persisted `CompressedZoneMapColumn` tables, `PIVOT`/`UNPIVOT` queries, `AQE`/`IVM`-backed tables, `MERGE INTO`-mutated tables, `STRICT` tables, `WITHOUT ROWID, STRICT` tables, Composite & Expression Indexes, and vectorized/ASOF-joined tables—pass `/usr/bin/sqlite3 <db> "PRAGMA integrity_check;"` (`ok`) byte-for-byte.

```mermaid
flowchart LR
    SQL["SQL Parser & Cost-Based Planner (QUALIFY, LATERAL, PIVOT/UNPIVOT, MERGE INTO, SQL/PGQ MATCH, Selinger/DPccp Multi-Join, sqlite_stat1/stat4, Row-Value & Expr Pushdown)"]
    Exec["Execution Engine (CompressedZoneMapColumn >99% Block Pruning, AQE Broadcast Switch & Skew Split, Z-Bag IVM 25.87 us/op, Morsel 8-Worker 4.29x, Bloom HashJoin, ASOF JOIN, Window EXCLUDE)"]
    Indexes["Structures: STRICT & WITHOUT ROWID | Composite, ZoneMap & Expression Indexes | R*-Tree +aux/k-NN | FTS5 | JSONB"]
    Repl["Replication: RGW1 Physical WAL Stream & RGC1/RGP1 Session Changesets/Patchsets"]
    Pager["Pager & WAL (<db>-wal, BackupTo, VACUUM INTO, PRAGMA incremental_vacuum)"]
    Cipher["Opt-In Page Cipher (AES-256-GCM + HKDF-SHA256, Page/Role AAD)"]

    SQL --> Exec
    Exec --> Indexes & Repl
    Indexes --> Pager
    Repl --> Pager
    Pager --> Cipher
```

### Core Storage, Schema & Index Structures (`v0.1.0` – `v0.17.0`)
- **Native SQL `QUALIFY <expr>` Post-Window Filtering, `LATERAL` Correlated Joins & FOR+Dictionary `CompressedZoneMapColumn` (`v0.17.0`)**: Detailed in Section 4.2 below—adds native `QUALIFY` post-window filtering before projection/`DISTINCT`/`ORDER BY`/`LIMIT`, `JOIN LATERAL (...)` & `LEFT JOIN LATERAL (...)` correlated derived-table subqueries, and Castagnoli CRC32C-verified Frame-of-Reference (`FOR`) + Dictionary `CompressedZoneMapColumn` with min/max + `MiniBloom64` block headers achieving **`>99%` cold-block pruning** and SQLite shadow-table BLOB persistence (`100%` `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`).
- **Runtime Adaptive Query Execution (`AQE`), DBSP $\mathbb{Z}$-Bag `IncrementalMaterializedView` & Native SQL `PIVOT` / `UNPIVOT` (`v0.16.0`)**: Adds runtime `ExecuteAdaptiveJoinPlan` (`5.57 ms` 64K broadcast switch & `16.36 ms` skewed heavy-hitter partition split), $\mathbb{Z}$-bag `IncrementalMaterializedView` (`ApplyIVMDelta`: **`25.87 µs/op`** on 10K-row join + `GROUP BY`), and native SQL `PIVOT` (`8.46 ms`) & `UNPIVOT` (`9.40 ms`) (`100%` `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`).
- **Native SQL:2016 `MERGE INTO` + `RETURNING`, Adaptive Morsel-Driven Parallel Scan/Aggregates & SQL/PGQ Graph-Path `MATCH` (`v0.15.0`)**: Transactional `MERGE INTO target USING source ON ... WHEN MATCHED / WHEN NOT MATCHED ... RETURNING` (`PRAGMA integrity_check == "ok"`), work-stealing morsel-driven parallel scan/aggregation (`ExecuteMorselParallelScanAgg`, **`4.29x` 8-worker speedup**), and bounded property-graph path queries (`ExecuteGraphPathMatch`).
- **Selinger / `DPccp` Bitmask Multi-Join Optimizer, Runtime Bloom Hash-Join Pushdown & Temporal `ASOF JOIN` (`v0.14.0`)**: Connected-subgraph bitmask join enumeration (`PlanJoinOrderDP` / `OptimizeJoinOrderDP`), 64-byte cache-line Split-Block Bloom-filter probe pruning (`ExecuteVectorizedBloomHashJoin`), and temporal `ASOF JOIN` / `LEFT ASOF JOIN` (`ExecuteVectorizedAsofJoin`, **`35.7x` faster** than row-wise SQL).
- **Multi-Column Row-Value `(a, b) > (x, y)` & `(a, b) IN (...)` Composite B-Tree Seeks (`v0.13.0`)**: Evaluates SQL-92 lexicographic row-value tuple comparisons (`=`, `!=`, `<`, `<=`, `>`, `>=`, `IN ((x1, y1), ...)`, including exact SQL 3VL `NULL` semantics) and pushes multi-column predicates directly into composite Index and `WITHOUT ROWID` B-Trees for $O(\log N + K)$ keyset cursor pagination (**`51.5x` faster** and **`46.3x` less RAM** on 12,000 rows: `999,689 ns/op`, `700,342 B/op` vs. `51,508,660 ns/op`, `32,423,880 B/op` full scan).
- **SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` Tables (`v0.12.0`)**: Enforces strict DDL column domains (`INT`, `INTEGER`, `REAL`, `TEXT`, `BLOB`, `ANY`) and exact SQLite 3.37+ runtime `INSERT`/`UPDATE` type checking—permitting lossless numeric coercions while rejecting invalid types with `ErrConstraint` (`datatype mismatch`), and preserving exact storage classes in `ANY` columns.
- **True Expression Indexes & Zero-Lookup Covering Projections (`v0.12.0`)**: `CREATE [UNIQUE] INDEX idx ON tbl((expr), ... [WHERE ...])` persists canonical expression definitions (`LOWER(email)`, `(doc ->> '$.tier')`, `(price * qty)`) in `sqlite_schema` and maintains standard Index B-Tree keys across `INSERT`, `UPDATE`, `UPDATE ... FROM`, `MERGE INTO`, `DELETE`, and `UPSERT`, seeking the expression B-Tree directly with **`0` Table B-Tree lookups** (`TableLookupsLastQuery() == 0`) when covered (**`104.6x` faster** and **`93.7x` less memory** on 5,000 rows).
- **Binary `JSONB` (SQLite 3.45+ Format) & JSON TVFs (`v0.9.0`)**: Stores binary `JSONB` payloads allowing $O(\text{depth})$ subtree skipping (**`16.6x` faster** and **`88.1x` fewer allocations** than text `json_extract`), alongside `->`, `->>`, `json_each`, and `json_tree`.
- **Multi-Dimensional `R*-Tree` Spatial Engine (`v0.11.0`) & `FTS5` (`v0.8.0`)**: `USING rtree(id, minX, maxX, ..., +aux1, +aux2)` with zero-join `+aux` payload columns, Beckmann–Kriegel–Schneider–Seeger overlap-minimizing splits, priority-queue best-first $k$-NN (`QueryRTreeKNN` & `rtree_knn()` TVF: **`35.5x` faster** than SQL scan+sort), and custom geometry regions (`RegisterRTreeGeometry`, `rtree_circle`, `rtree_polygon`), alongside `FTS5` `NEAR(...)` proximity and `bm25()`.

---

## 4.2 Analytical `QUALIFY` & `LATERAL`, `CompressedZoneMapColumn` (`>99%` Cold-Block Pruning), `AQE`, $\mathbb{Z}$-Bag `IVM` (`25.87 µs/op`), `PIVOT`/`UNPIVOT`, `MERGE INTO`, Morsel Scans (`4.29x`), SQL/PGQ `MATCH`, `DPccp` & `ASOF JOIN` (`v0.5.0` – `v0.17.0`)

`primitives/sqlite` (`v0.17.0`) unites native SQL `QUALIFY` post-window filtering, `LATERAL` correlated derived-table joins, FOR+Dictionary `CompressedZoneMapColumn` block-skipping analytics, runtime Adaptive Query Execution (`AQE`), DBSP $\mathbb{Z}$-bag incremental materialized views (`IVM`), native SQL `PIVOT`/`UNPIVOT`, transactional SQL:2016 `MERGE INTO`, Leis-style morsel-driven parallel aggregation, SQL/PGQ bounded graph-path queries, a `DPccp` bitmask join optimizer, cache-line Bloom-pruned vectorized joins, and temporal `ASOF JOIN` (inspectable via `EXPLAIN QUERY PLAN` and `rawgo sqlite-inspect --self-test`):
1. **Native SQL `QUALIFY <expr>`, `LATERAL` Correlated Derived Tables & FOR+Dictionary `CompressedZoneMapColumn` (`v0.17.0`)**:
   - **Post-Window `QUALIFY <expr>` Filtering**: Evaluates `QUALIFY` predicates (referencing inline `ROW_NUMBER() OVER (...)`, `RANK() OVER (...)`, `LAG(...)`, or `SELECT`-list window aliases) directly after window frames are computed and before `SELECT` projection, `DISTINCT`, `ORDER BY`, and `LIMIT`—eliminating verbose outer-subquery wrappers for top-$k$-per-partition analytics.
   - **`LATERAL` Correlated Subquery Joins**: Evaluates `CROSS JOIN LATERAL (...)`, `INNER JOIN LATERAL (...) ON ...`, and `LEFT JOIN LATERAL (...) ON ...` where inner derived tables bind outer left-hand columns per row (`ORDER BY ... LIMIT k` per-group top-$N$ lookups and correlated unnesting).
   - **FOR + Dictionary `CompressedZoneMapColumn` (`>99%` Cold-Block Pruning & Shadow BLOB Persistence)**: Encodes `int64` columns via bit-packed Frame-of-Reference (`FOR`) deltas and `string` columns via sorted dictionary + bit-packed codes in fixed-row blocks (default `128` rows), attaching per-block `(min, max, nullCount, MiniBloom64)` metadata and Castagnoli CRC32C checksums to skip **`>99%` of cold blocks** on selective equality/`BETWEEN`/`IN` predicates while persisting cleanly inside standard SQLite shadow BLOB tables (`PRAGMA integrity_check == "ok"`).
2. **Runtime Adaptive Query Execution (`AQE`), $\mathbb{Z}$-Bag `IncrementalMaterializedView` & Native SQL `PIVOT` / `UNPIVOT` (`v0.16.0`)**:
   - **Adaptive Query Execution (`ExecuteAdaptiveJoinPlan`)**: Collects actual stage row-count and key-cardinality telemetry mid-execution, dynamically converting shuffle/sort-merge joins into zero-shuffle broadcast hash-joins when a filtered build input falls below threshold (**`5.57 ms/op`** on 64K rows) and splitting skewed heavy-hitter partitions into sub-partitions (**`16.36 ms/op`**) so single-key skew never stalls parallel joins.
   - **DBSP $\mathbb{Z}$-Bag Incremental View Maintenance (`IncrementalMaterializedView`, `ApplyIVMDelta`)**: Represents inserts (`+1`) and deletes (`-1`) as signed $\mathbb{Z}$-set deltas and propagates bilinear join + `GROUP BY` (`COUNT`, `SUM`, `AVG`) deltas incrementally in **`25.87 µs/op`** on a 10,000-row view without rescanning base tables.
   - **Native SQL `PIVOT` & `UNPIVOT`**: Evaluates relational cross-tab `SELECT ... FROM src PIVOT (SUM(val) FOR col IN (...))` (**`8.46 ms/op`**) and `UNPIVOT (val FOR col IN (...))` (**`9.40 ms/op`**) directly inside the SQL engine while maintaining `100%` `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`.
3. **Native SQL:2016 `MERGE INTO` + `RETURNING`, Morsel-Driven Parallel Scan/Aggregates & SQL/PGQ Graph `MATCH` (`v0.15.0`)**:
   - **SQL:2016 `MERGE INTO`**: Evaluates `MERGE INTO target USING source ON join_pred WHEN MATCHED [AND cond] THEN UPDATE SET ... | DELETE WHEN NOT MATCHED [AND cond] THEN INSERT (...) VALUES (...) [RETURNING ...]` atomically inside WAL/SAVEPOINT transactions while maintaining all secondary, partial, `WITHOUT ROWID`, and Expression B-Tree indexes (`PRAGMA integrity_check == "ok"`).
   - **Adaptive Morsel-Driven Parallel Execution (`ExecuteMorselParallelScanAgg`)**: Partitions columnar table scans into fixed-size morsels dispatched dynamically across bounded worker goroutines with thread-local hash-aggregation tables merged deterministically, achieving a **`4.29x` 8-worker speedup** over single-threaded execution.
   - **SQL/PGQ Bounded Property-Graph `MATCH` (`ExecuteGraphPathMatch`)**: Evaluates multi-hop `MATCH (a)-[e]->{1,k}(b)` reachability, cycle-safe shortest paths, and filtered edge predicates directly over relational vertex/edge tables without external graph databases.
4. **Selinger / Moerkotte–Neumann `DPccp` Bitmask Multi-Join Optimizer (`v0.14.0` — `435.5 µs/op` across 10 snowflake relations)**:
   - `PlanJoinOrderDP` and `Engine.OptimizeJoinOrderDP` enumerate connected subgraph complement pairs (`DPccp`) across $k \in [2, 10]$ relations without exploring disconnected Cartesian products unless unavoidable, modeling Hash-Join, Index Nested-Loop, and Sort-Merge costs from `sqlite_stat1`/`sqlite_stat4` cardinalities, while automatically reordering SQL multi-way `INNER JOIN` chains (with `JOIN ORDER FIXED` / `PRAGMA join_order_fixed` escape hatches).
5. **Runtime Split-Block Bloom-Filter Pushdown & Temporal `ASOF JOIN` (`v0.14.0`)**:
   - `ExecuteVectorizedBloomHashJoin` constructs a 64-byte cache-line 8-lane Split-Block Bloom filter over build-side keys and prunes non-matching probe rows before hash-table lookup (**`3.92 ms/op`**, `1.84 MB/op`, **`22 allocs/op`** on `16K × 64K` selective joins, pruning **`~98.7%`** of probes; inspectable via `LastBloomJoinStats()`).
   - Native SQL `ASOF JOIN` and `LEFT ASOF JOIN` (`ON l.sym = r.sym AND l.ts >= r.ts` across `>=, >, <=, <`) plus columnar `ExecuteVectorizedAsofJoin` align tick/quote time series in **`656.5 µs/op`** (`840.9 KB/op`, `385 allocs/op`) vs. `23.46 ms/op` row-wise SQL (**`35.7x` faster**, **`18.7x` less RAM**, **`241x` fewer allocs**).
6. **Vectorized Columnar Batch Aggregation & Hash Joins (`v0.13.0`)**:
   - Column-major `VectorizedBatch` / `VectorColumn` (`int64`, `float64`, `string`, `[]byte` arrays + 64-bit `NullWords` validity bitmasks) scanned via `Engine.ScanTableVectorized` / `ScanTableVectorizedStream` and processed in tight type-specialized loops via `ExecuteVectorizedAggregate`, `ExecuteVectorizedGroupBy` (**`309,391 ns/op`**, `30,528 B/op`, **`38 allocs/op`** across 12,000 rows), and `ExecuteVectorizedHashJoin` (**`621,769 ns/op`**, `606,008 B/op`, **`148 allocs/op`** across 12,000 fact × 1,000 dim rows), plus automatic SQL vectorized pushdown (`SetVectorizedExecutionEnabled(true)`, `VectorizedBatchesLastQuery()`).
7. **SQL:2011 Window Frame `EXCLUDE` Clauses (`v0.13.0`), Ordered-Set Quantiles (`v0.12.0`), Single-Scan `CUBE` (`v0.11.0`), `sqlite_stat4`, `MERGE JOIN`, Bloom Semi/Anti-Joins & `UPDATE ... FROM`**:
   - Supports `ROWS | RANGE | GROUPS BETWEEN ... EXCLUDE CURRENT ROW | EXCLUDE GROUP | EXCLUDE TIES | EXCLUDE NO OTHERS`, SQL:2003 `PERCENTILE_CONT(p) WITHIN GROUP (ORDER BY expr)` / `MEDIAN` / `MODE`, $2^k$ `GROUPING SETS`/`ROLLUP`/`CUBE` (**`2.94x` faster**), `sqlite_stat4` skew histograms (**`40.66x` speedup**), 64-bit split-block Bloom semi/anti-joins (**`275.6x` speedup**), and single-pass `UPDATE ... FROM ... RETURNING` (**`36.19x` speedup**).

```go
// Pure-Go SQLite v0.14.0: Temporal ASOF JOIN + Runtime Bloom HashJoin + Row-Value Keyset Seek
_, err := eng.Exec(ctx, `
	CREATE TABLE fx_executions (
		id          INTEGER PRIMARY KEY,
		sym         TEXT NOT NULL,
		settled_ts  INT  NOT NULL,
		desk        TEXT NOT NULL,
		spread_bps  REAL NOT NULL,
		notional    INT  NOT NULL
	) STRICT;
	CREATE TABLE fx_quotes (
		sym       TEXT NOT NULL,
		quote_ts  INT  NOT NULL,
		mid_bps   REAL NOT NULL
	) STRICT;
	CREATE INDEX idx_fx_keyset ON fx_executions(settled_ts, id);
`)
if err != nil {
	return err
}

// 1. Temporal ASOF JOIN aligning each trade to the latest prior quote (l.settled_ts >= r.quote_ts):
markouts, err := eng.Query(ctx, `
	SELECT e.id, e.sym, e.spread_bps, q.mid_bps
	FROM fx_executions e
	LEFT ASOF JOIN fx_quotes q ON e.sym = q.sym AND e.settled_ts >= q.quote_ts
	ORDER BY e.id ASC
`)

// 2. O(log N + K) composite B-Tree row-value keyset cursor seek (51.5x faster than scan):
page, err := eng.Query(ctx, `
	SELECT id, settled_ts, desk, notional
	FROM fx_executions
	WHERE (settled_ts, id) > (?, ?)
	ORDER BY settled_ts ASC, id ASC LIMIT 25
`, lastSettledTS, lastID)

// 3. Direct columnar VectorizedBatch GroupBy (38 allocs across 12,000 rows):
batches, err := eng.ScanTableVectorized(ctx, "fx_executions", []string{"desk", "notional", "spread_bps"}, sqlite.DefaultVectorBatchSize)
grouped, err := sqlite.ExecuteVectorizedGroupBy(batches, []int{0}, []sqlite.VectorAggSpec{
	{Op: sqlite.VectorAggCountStar, Alias: "trades"},
	{Op: sqlite.VectorAggSum, ColIdx: 1, Alias: "sum_notional"},
	{Op: sqlite.VectorAggAvg, ColIdx: 2, Alias: "avg_spread_bps"},
})
_, _, _ = markouts, page, grouped
```

---

## 4.3 Physical WAL-Frame Streaming (`RGW1`), Session `Changeset`/`Patchset`, Browser `OPFSWALJournal` & `AES-256-GCM` Encryption

### Online Physical WAL-Frame Streaming (`RGW1`, `v0.11.0`), Logical `Session` Deltas (`RGC1`/`RGP1`, `v0.10.0`) & Browser `OPFSWALJournal` (`v1.16.0`)
- **Physical WAL Streaming (`SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`)**: Ships CRC32C-authenticated committed page frames (`RGW1`) from primary to read replicas (**`2.87x` faster**, **`276.9x` less RAM**, and **`2,676x` fewer allocs** than full `BackupTo` for incremental deltas), skipping rolled-back savepoints and working seamlessly across both plaintext SQLite3 and `AES-256-GCM` encrypted engines.
- **Logical Session Replication (`StartSession`, `Changeset` `RGC1`, `Patchset` `RGP1`, `ApplyChangeset`)**: Captures row-level before/after images with deterministic conflict callbacks (`ConflictOmit`, `ConflictReplace`, `ConflictAbort`) or compact `RGP1` patchsets (**`1.93x` faster** than SQL replay).
- **Local-First Browser `OPFSWALJournal` (`@rawgo/frontend` `v1.16.0` `./storage/opfs-wal-sync`, `24,395 B` raw / `6,439 B` `gzip -9`)**: Appends 20-byte `RGWL` IEEE 802.3 CRC-32 framed records onto Browser Origin Private File System (`OPFSDirectoryWALDriver` or `MemoryWALDriver`) and computes RFC 9162 §2.1.1 SHA-256 Merkle Tree Hashes (`computeRFC9162MerkleTreeHash`) wire-compatible bit-for-bit with Go `primitives/sbom` `v0.2.0`.

### Authenticated At-Rest Page & WAL Encryption (`AES-256-GCM` + `HKDF-SHA-256`)
`sqlite.OpenEncrypted(path, key)` (or DSN `?_hexkey=...` / `PRAGMA hexkey`) seals every database page, `<db>-wal` frame, and journal page with `AES-256-GCM` keys derived via RFC 5869 `HKDF-SHA-256`, binding `(16B fileSalt || 4B pageNo || 1B roleByte)` into GCM AAD to defeat bit-flips and page-swap attacks with **`+0.64%` latency overhead**. Running `PRAGMA rekey = ''` decrypts online back into standard plaintext SQLite 3 format.

---

## 4.4 `Ukkonen` / `Aho` / `Bitap` / `RePair` / `rANS` String & Grammar Indexing, `SchemaReg` & `EventSource` CQRS (`77x`), `FST` / `SA-IS` / `CSA`, Columnar `OLAP`/`Succinct`, Lakehouse `Parquet`/`Roaring`, Watermark `CDC`, `SQL` `v0.4.0` & `HybridOutboxManager`

- **`primitives/ukkonen` (`v0.2.0`), `primitives/aho` (`v0.2.0`), `primitives/bitap` (`v0.2.0`), `primitives/repair` (`v0.2.0`) & `primitives/arithcode` (`v0.2.0`, `rawgo ukkonen-aho-rans-inspect --self-test`)**:
  - **Online & Generalized Suffix Trees (`ukkonen v0.2.0`)**: Linear-time $O(n)$ Ukkonen suffix-link `OnlineSuffixTree` supporting streaming character appends alongside multi-document `GeneralizedSuffixTree` $k$-common Longest Common Substring (`LCS`) extraction.
  - **Double-Array Multi-Pattern DFA (`aho v0.2.0`)**: Compiles Aho–Corasick failure/output automata into a contiguous `BASE`/`CHECK` `CompiledDoubleArrayAC` achieving **`0 allocs/op` and `551 MB/s`** multi-pattern scanning plus chunk-boundary-safe `StreamScanner`.
  - **Approximate Bit-Parallel Matcher (`bitap v0.2.0`)**: Implements `WuManberBitap` single-word and multi-word shift-OR/shift-ADD $k$-edit Levenshtein (insertion/deletion/substitution) and wildcard (`?`/`*`) approximate matching.
  - **Random-Access Grammar Compression (`repair v0.2.0`)**: Implements Larsson–Sadakane digram-priority `SLPIndex` Straight-Line Program compression supporting **`0 allocs/op` $O(h)$ `ByteAt`** and $O(h + L)$ random-access `ExtractSubstring` without decompressing surrounding blocks.
  - **Interleaved ANS & Adaptive Order-1 Entropy Coding (`arithcode v0.2.0`)**: Combines 4-way SIMD-pipeline-friendly interleaved range Asymmetric Numeral Systems (`rANS`), division-free table-driven `tANS` (FSE), and a 256-context adaptive order-1 arithmetic coder.
- **`primitives/schemareg` (`v0.2.0`) & `primitives/eventsource` (`v0.2.0`, `rawgo cose-mls-cqrs-inspect --self-test`)**:
  - **Transitive Schema Registry & Wire Framing (`schemareg v0.2.0`)**: Enforces the full `NONE`/`BACKWARD`/`FORWARD`/`FULL`/`BACKWARD_TRANSITIVE`/`FORWARD_TRANSITIVE`/`FULL_TRANSITIVE` compatibility lattice with canonical SHA-256 fingerprint deduplication, Confluent-compatible 5-byte (`0x00 || uint32 schemaID`) wire framing, and bidirectional `ProjectRecordBetweenVersions` evolution lenses.
  - **Snapshot Event Store, Upcasters & Idempotent CQRS Projections (`eventsource v0.2.0`)**: Pairs `SnapshotEventStore` (**`77x` delta-from-snapshot aggregate replay speedup** over full genesis replay) with `UpcasterChain` historical event migration and idempotent watermark-fenced `ProjectionRunner` CQRS read-model checkpoints.
- **`primitives/fst` (`v0.2.0`), `primitives/sais` (`v0.2.0`) & `primitives/csa` (`v0.2.0`, `rawgo fst-sais-csa-inspect --self-test`)**:
  - **Minimal Acyclic Finite-State Transducer (`fst v0.2.0`)**: Compiles sorted `(key, uint64)` streams via Daciuk–Mihov state deduplication into a flat byte-packed automaton (`CompiledFST.Get`: **`88.12 ns/op`, `0 B/op`, `0 allocs/op`**) paired with Schulz–Mihov `LevenshteinAutomaton` fuzzy dictionary intersection ($k=1$ **`3.37 µs/op`**, $k=2$ **`58.78 µs/op`**).
  - **Linear-Time Suffix Array & Enhanced Suffix Array (`sais v0.2.0`)**: Nong–Zhang–Chan $O(n)$ induced-sorting `BuildSAIS` (64KB **`3.03 ms`**, `21.64 MB/s`), Kärkkäinen–Manzini–Puglisi $\Phi$-algorithm `BuildLCPPhi` (**`0.71 ms`**, **`91.78 MB/s`**), and RMQ-backed `EnhancedSuffixArray.LCE` $O(1)$ Longest Common Extension (**`70.72 ns/op`, `0 allocs/op`**).
  - **Compressed Suffix Array Self-Index (`csa v0.2.0`)**: Grossi–Vitter Elias–Fano monotone $\Psi$-function `CompressedSuffixArray` storing **zero original text** (`Count`: **`4.46 µs/op`, `0 allocs/op`**, arbitrary 64B substring `Extract`: **`4.24 µs/op`**).
- **`primitives/olap` (`v0.2.0`, `rawgo olap-succinct-inspect --self-test`)**: Pure-Go columnar analytical engine implementing multi-dimensional `DataCube` (`GROUPING SETS` / `ROLLUP` / `CUBE` with Iceberg top-$k$ bound pruning), mergeable zero-allocation `HLLSketch` (**`6.55 ns/op`, `0 B/op`, `0 allocs/op`**) and relative-error `DDSketch` quantiles (**`30.9 ns/op`, `0 B/op`, `0 allocs/op`**), plus late-materialized `SelectionVector` filtering (**`5.09x` faster** and **`10.45x` less memory** than eager tuple materialization).
- **`primitives/fmindex` (`v0.2.0`) & `primitives/succinct` (`v0.2.0`)**: Burrows–Wheeler Wavelet-Tree `WaveletFMIndex` (`Count`, `Locate`, `Extract` substring reconstruction) and `BidirectionalFMIndex` (backward/forward $k$-mismatch search & `FindMaximalExactMatches`), paired with inventory-accelerated $O(1)$ `CompactRankSelect` (**`35 ns/op`, `0 B/op`, `0 allocs/op`**), $2n$-bit Cartesian-tree `SuccinctRMQ`, and pointer-free `LOUDSNavigator` (`Parent`, `FirstChild`, `NextSibling`, `SubtreeSize`, `LCA`).
- **`primitives/parquet` (`v0.2.0`)**: Pure-Go Lakehouse columnar storage engine implementing Apache Parquet Hybrid RLE/Bit-Packing (`EncodeRLEBitPackedHybrid` / `DecodeRLEBitPackedHybrid`), `DELTA_BINARY_PACKED` zig-zag frame-of-reference integer encoding (`EncodeDeltaBinaryPackedInt64`: **`66.8 µs/op`**, `36,848 B/op`, `8 allocs/op`), `BYTE_STREAM_SPLIT` floating-point lane transposition (`EncodeByteStreamSplitFloat64`: **`36.6 µs/op`**, `65,536 B/op`, `2 allocs/op`), 32-byte SIMD-friendly `SplitBlockBloomFilter` row-group pruning, and `ColumnarTableWriter` / `ColumnarTableScanner` projection pushdown + min/max zone-map skipping (**`23.9 µs/op`**).
- **`primitives/roaring` (`v0.2.0`)**: High-32-keyed `Roaring64Bitmap` combining `Array` ($\le 4,096$ `uint16`s), `Bitset` ($1,024 \times \text{uint64}$), and `Run` (`RLE` `[start, lengthMinus1]`) containers (`Optimize`), zero-allocation `AndCardinality` / `OrCardinality` / `JaccardIndex` (`AndCardinality64` / `OrCardinality64` / `JaccardIndex64`: **`1.66 µs/op`, `0 B/op`, `0 allocs/op`**), and deterministic portable binary serialization (`RGRB32\x02\x00` / `RGRB64\x02\x00`: **`9.31 µs/op`**).
- **`primitives/cdc` (`v0.2.0`)**: Implements the **DBLog** watermark-consistent incremental `Snapshot → Log-Tail` catch-up algorithm (`WatermarkChunkedCatchup` `21.69 ms/op` across 1,000 rows, `IncrementalCDCPipeline`, `ReconcileChunkWindow`, `CanonicalTableDigest`) reconciling live concurrent inserts/updates/deletes occurring mid-chunk without locking source tables, paired with `SchemaEvolutionRegistry` (`NONE`/`BACKWARD`/`FORWARD`/`FULL`, `ProjectEvent` `560.4 ns/op`) and idempotent `TransactionalOutboxRouter` (`567.1 ns/op`, `1 alloc/op`, `DeadLetters`, `ReplayFromLSN`).
- **`primitives/sql` (`v0.4.0`)**: Zero-dependency wire drivers for **PostgreSQL v3.0** (Extended-Query `Pipeline` Mode `~31.9 µs/stmt`, `pgoutput` v1/v2 logical replication binary codec & `PGOutputStreamDecoder`, `SCRAM-SHA-256-PLUS`, binary protocol, `LISTEN`/`NOTIFY`, `COPY`) and **MySQL 8.4 / MariaDB 12.3** (`caching_sha2_password`, binary `COM_STMT_EXECUTE`), causal Read-Your-Writes `*ReplicaRouter` (`WithCausalToken`), copy-on-write query builders, and explicit `Open` vs. `FromSQL` handle ownership.
- **`HybridOutboxManager` (`mvc/hybrid_data_outbox_mvc.go`)**: Pairs single-primary transactional durability in SQLite (`EnqueueInSQLTx`) with idempotent `rawmongo` projection workers (`RelayPending`) and deterministic drift repair (`ReconcileReadModel`)—avoiding fragile cross-engine 2PC.

---

## 4.5 Dynamic Joint-Consensus `raft` (`v0.3.0`), Near-Shannon `QC-LDPC` & `CA-SCL` Polar, `GraphQL` APQ/`@defer`, Unified `Cache` `v0.3.0` & K8s `Reconcile` `v0.3.0`, `2PC`/`Sharding`/`NetCalc`/`WebRTC`, Lock-Free `Disruptor`/`STM`/`Fountain` & Storage Engines

### `primitives/raft` (`v0.3.0`): Ongaro §6 Joint Consensus & §6.4 Lease-Free Coalesced `ReadIndex`
`primitives/raft` (`v0.3.0`, inspectable via `rawgo raft-inspect --self-test`) upgrades Pre-Vote `"RWFTWAL1"` Raft with online reconfiguration and ultra-low-latency linearizable reads:
1. **Ongaro §6 Two-Phase Joint-Consensus Dynamic Membership (`245,702 ns/op`, `45,431 B/op`, `495 allocs/op`)**:
   - `ProposeMembershipChange`, `AddVoter`, `RemoveServer`, `AddLearner`, and `PromoteLearner` transition clusters online through $C_{\text{old}} \to C_{\text{old,new}} \to C_{\text{new}}$.
   - **Immediate Uncommitted Dual-Quorum Activation**: The instant $C_{\text{old,new}}$ (`Joint: true`) is appended to a node's log, election and commit quorums enforce **both** $\text{majority}(C_{\text{old}}) \wedge \text{majority}(C_{\text{new}})$, preventing split-brain elections and rolling back cleanly if an uncommitted suffix is truncated. Concurrent changes while joint consensus is in flight fail fast with `ErrMembershipChangeInProgress`, and non-voting `Learners` stage snapshot/log catch-up without stalling commit quorums.
2. **Ongaro §6.4 Lease-Free Coalesced Linearizable `ReadIndex` (`2,232 ns/op`, `98 B/op`, `2 allocs/op`)**:
   - `ReadIndex`, `ReadIndexLeaseFree`, and `LinearizableGetReadIndex` confirm leadership via a **majority quorum heartbeat barrier** (zero clock-drift / lease assumptions) and batch concurrent callers across `ReadIndexCoalesceWindow` (default `150µs`).
   - Appends **`0` log entries** and incurs **`0` WAL disk writes**, executing **`44,613x` faster** and using **`73.0x` less memory** than log-proposing linearizable reads (`BenchmarkReadIndexLogProposeComparison-16`: `99,576,670 ns/op`, `7,154 B/op`, `93 allocs/op`) while failing closed (`ErrQuorumUnreachable` / `ErrNotLeader`) on partitioned minority leaders.

```go
// Online Joint-Consensus Voter Addition + Lease-Free Linearizable ReadIndex (0 WAL writes)
if err := leader.AddLearner(ctx, "node-4", "10.0.1.14:9400"); err != nil {
	return err
}
if err := leader.PromoteLearner(ctx, "node-4"); err != nil { // C_old -> C_old,new -> C_new
	return err
}
val, ok, err := leader.LinearizableGetReadIndex(ctx, "treasury/epoch") // 2.23 µs/op coalesced, clock-skew immune
_, _ = val, ok
```

### Companion Distributed, Channel-Coding, GraphQL, Caching, Reconcile & Lock-Free Concurrency Primitives (`v0.2.0` – `v0.3.0`)

| Primitive | On-Disk Format & Fencing | Wire Protocol & Core Capabilities |
| :--- | :--- | :--- |
| **`primitives/raft` (`v0.3.0`)** | `"RWFTWAL1"` CRC32C WAL + `snapshot.json` + `LOCK` | Pre-Vote Raft, §6 Joint Consensus ($C_{\text{old,new}} \to C_{\text{new}}$ + `Learners`), §6.4 lease-free coalesced `ReadIndex`, `"RFT1"` TCP & HTTP HMAC-SHA256, session dedup. |
| **`primitives/ldpc` & `polar` (`v0.2.0`)** | Protograph circulant & GA frozen-bit tables | Quasi-Cyclic `QCLDPCCodec` w/ TDMP layered Normalized Min-Sum / Sum-Product LLR decoding (`ldpc v0.2.0`) & Arıkan–Tal–Vardy CRC-Aided `CA-SCL` `CASCLPolarCodec` w/ Gaussian Approximation & Bhattacharyya design (`polar v0.2.0`, `rawgo ldpc-polar-graphql-inspect`). |
| **`primitives/graphql` (`v0.2.0`)** | SHA-256 persisted query cache (`APQStore`) | Pre-execution `AnalyzeQuerySecurity` static cost/depth/alias-amplification bounds, SHA-256 Automatic Persisted Queries (`APQStore`), and incremental `@defer` `ExecuteIncrementalDefer`. |
| **`primitives/cache` (`v0.3.0`)** | Optional `FileBackend` + L1 segmented SLRU | Generic `SWRWTinyLFUCache[K, V]`, `SingleflightGroup[K, V]` stampede coalescing & `SWRLoader[K, V]` unified atop `PolicyWTinyLFU` (`86.79 ns/op`, `0` allocs, `+75.5%` hit rate), `RememberXFetch` (`215.9 ns/op`), and `0`-alloc 4-slot `CuckooFilter`. |
| **`primitives/reconcile` (`v0.3.0`)** | Flocked CRC32C WAL + `FileEffectLedger` | Kubernetes-style `ResourceStore` `ResourceVersion` optimistic CAS, lifecycle `Finalizers`, `RunGarbageCollector` `OwnerReference` cascading GC & `RateLimitingWorkQueue[K]` unified atop `DurableSagaCoordinator` (`SagaStatusQuarantinedUncertain`) & 2-level SHA-256 `MerkleDriftTree` (**`577.9x` faster**). |
| **`primitives/resilience`, `proxy`, `session` & `scheduler` (`v0.2.0`)** | `0600` CRC32C lease & session stores | Google SRE `AdaptiveThrottle` (`0` allocs), RTT `AIMDBulkhead` & `ExecuteHedged[T]`; `MaglevTable` (`16.93 ns/op`), `OutlierDetector` & `ShadowMirror`; $O(1)$ `SecurityEpoch` fleet revocation & `AnomalyGuardMiddleware`; fenced `FileLeaseCoordinator`, `HolidayCalendar` & DAG schedules (`rawgo resilience-proxy-cache-inspect`). |
| **`primitives/twopc` (`v0.2.0`)** | Binary CRC32 Presumed-Abort WAL | Mohan–Lindsay Presumed-Abort `2PC` (**`854.8 ns/op`, `6 allocs/op`**, `0` coordinator WAL writes on abort), Skeen non-blocking `3PC`, deadlock-free timestamp `WoundWaitLockManager` (`1,347 ns/op`, `rawgo twopc-netcalc-lr1-inspect`). |
| **`primitives/sharding` (`v0.2.0`)** | Epoch-versioned routing & split manifests | Google `MaglevTable` `65537`-slot $O(1)$ lookup (**`20.67 ns/op`, `0 B/op`, `0 allocs/op`**), Lamping–Veach `JumpConsistentHashBuckets` (**`43.61 ns/op`, `0 B/op`, `0 allocs/op`**) & live dual-write `ShardSplitOrchestrator` (`341.6 ns/op`). |
| **`primitives/netcalc` (`v0.2.0`)** | Piecewise-linear arrival/service curves | Le Boudec–Thiran `(min, +)` `MinPlusConvolve` (**`6.64 µs/op`**) & 5-hop Pay-Burst-Only-Once `AnalyzeTandemNetworkPBOO` (**`31.93 µs/op`**) proving strictly tighter end-to-end delay bounds than hop-by-hop summation. |
| **`primitives/webrtc` (`v0.2.0`)** | Ephemeral ICE ufrag/pwd & consent state | RFC 8489 STUN `MESSAGE-INTEGRITY` + CRC32 `FINGERPRINT` (**`3.44 µs/op`**), ICE-Lite + RFC 7675 consent freshness, RFC 8832 `DCEP` (**`79.65 ns/op`**) & live loopback UDP `UDPDataChannelEndpoint`. |
| **`primitives/disruptor` (`v0.2.0`)** | Pre-allocated cache-line-padded ring buffers | Zero-alloc `PublishBatch` (**`72 ns/op`, `0 B/op`, `0 allocs/op`**), LMAX-style `DiamondPipeline` (**`177 ns/op`, `0 B/op`, `0 allocs/op`**) & lock-free `WorkPool[T]` (`rawgo disruptor-fountain-cdcl-inspect`). |
| **`primitives/stm` (`v0.2.0`)** | In-memory `TL2` versioned `TVar` slots | Dice–Shavit `TL2` global version-clock opacity validation, TVar wait-queue blocking `Retry()` / `OrElse`, `AlwaysInvariant`, bounded composable `TChan[T]` & 64-way striped `TMap[K,V]`. |
| **`primitives/fountain` (`v0.2.0`)** | Rateless encoded symbol packets | `SystematicRaptorCodec` (LDPC + HDPC pre-code + belief-propagation peeling + permanent-inactivation $\text{GF}(256)$ Gaussian elimination recovering $K$ source symbols from any $K+2$ packets). |
| **`primitives/erasure` (`v0.2.0`)** | Castagnoli CRC32C + SHA-256 shard manifests | Systematic `CauchyRSCodec` over $\text{GF}(2^8)$ (**`935 MB/s`, `0 B/op`, `0 allocs/op`**), Azure `LRCCodec(k, l, g)` ($k/l$ local-group single-shard repair, `1 alloc/op`), and `ScrubAndLocateCorruptedShard` blind syndrome bit-rot repair. |
| **`primitives/ukkonen`, `aho`, `bitap`, `repair` & `arithcode` (`v0.2.0`)** | Double-array `BASE`/`CHECK` + `SLPIndex` + `rANS` | `OnlineSuffixTree` & `GeneralizedSuffixTree`, `0`-alloc `551 MB/s` `CompiledDoubleArrayAC`, `WuManberBitap`, `0`-alloc random-access `SLPIndex`, and 4-way `rANS`/`tANS`/order-1 coders (`rawgo ukkonen-aho-rans-inspect`). |
| **`primitives/schemareg` & `eventsource` (`v0.2.0`)** | 5-byte framed events + CQRS snapshots | `FULL_TRANSITIVE` compatibility lattice + SHA-256 dedup & `ProjectRecordBetweenVersions`, `77x` `SnapshotEventStore` delta replay, `UpcasterChain` & idempotent `ProjectionRunner` (`rawgo cose-mls-cqrs-inspect`). |
| **`primitives/fst`, `sais` & `csa` (`v0.2.0`)** | Byte-packed minimal FST + Elias–Fano $\Psi$ | `0`-alloc `CompiledFST.Get` (`88.12 ns/op`) & `LevenshteinAutomaton`, $O(n)$ `BuildSAIS` + `BuildLCPPhi` (`91.78 MB/s`) + `0`-alloc `LCE` (`70.72 ns/op`), Elias–Fano `CompressedSuffixArray` (`4.46 µs/op` `0`-alloc `Count`). |
| **`primitives/olap`, `fmindex` & `succinct` (`v0.2.0`)** | Columnar `DataCube` + Wavelet BWT + $2n$-bit LOUDS | Iceberg top-$k$ `DataCube`, `0`-alloc `HLLSketch` (`6.55 ns/op`) & `DDSketch` (`30.9 ns/op`), `SelectionVector` (`5.09x`), `WaveletFMIndex` / `BidirectionalFMIndex`, $O(1)$ `CompactRankSelect` (`35 ns/op`, `0` allocs), `SuccinctRMQ` & `LOUDSNavigator`. |
| **`primitives/parquet` (`v0.2.0`) & `roaring` (`v0.2.0`)** | Columnar row-groups + `RGRB64\x02\x00` bitmaps | Hybrid RLE/Bit-Packing, `DELTA_BINARY_PACKED`, `BYTE_STREAM_SPLIT`, `SplitBlockBloomFilter`, projection pushdown & `0`-alloc 64-bit `Roaring64Bitmap` set cardinalities. |
| **`primitives/stream` (`v0.2.0`)** | `"RWSMWAL1"` CRC32C WAL + `snapshot.json` + `LOCK` | Partitioned commit-log broker, crash-aborted `TxStatusInFlight` (`IsolationReadCommitted`), sparse offset index, `PollContext`, `HTTPHandler`. |
| **`primitives/gossip` (`v0.2.0`)** | Optional seed/state snapshot | SWIM + Hayashibara $\Phi$-accrual detector, `"RGS1"` UDP (`PING-REQ(k)` rescue), `"RGST1"` TCP 16-bucket SHA-256 Merkle anti-entropy. |
| **`primitives/actor` (`v0.2.0`)** | Pluggable grain state store | Circular `envelopeRing` mailboxes, pooled epoch-guarded `Ask`, `DirectiveEscalate`, grain passivation, `"RACT1"` framed TCP remoting. |
| **`primitives/tsdb` (`v0.2.0`)** | `"RWTSWAL1"` CRC32C + `"RWTSSNP1"` + `LOCK` | 64-bit Gorilla XOR float codec, smallest-first postings intersection, `MaxSeries`/`MaxSamplesPerQuery`, Prometheus exposition, `quantile_over_time`. |
| **`primitives/lsm` (`v0.2.0`)** | `"RGLSMWL2"` WAL + `"RGLSMMF1"` + `"RGLSMST2"` + `LOCK` | SSTable v2 ($O(1)$ footer open, Bloom filters, 16-shard LRU block cache), streaming $k$-way merge `NewIterator`, MVCC `NewSnapshot()`. |
| **`primitives/discovery` (`v0.2.0`)** | `LOCK`-fenced `FileStore` | Zero-concat Rendezvous (`SelectRendezvousInstances`), `SelectZoneAwareRendezvous`, TTL lease & generation fencing. |
| **`primitives/servicemesh` (`v0.2.0`)** | Immutable compiled route snapshots | `0`-alloc `RouteRequest`, L7 `ProxyHandler` (`MaxInFlight`, idempotent-only retries, async shadow mirroring), `/xds/v1/*` LKG NACK preservation. |
| **`primitives/crdt` (`v0.3.0`)** | `"RWCRDWL1"` CRC32C `DocumentStore` + `LOCK` | `PeritextRichText` (Fugue non-interleaving text + boundary-anchored Peritext inline mark spans, `22.9 µs/op`) & Kleppmann cycle-free `MoveTree` (`8.73 µs/op`) verified over $7! = 5,040$ permutations + ESM `peritext_movetree.js`, `AWSet`, `RGAText`, `"RCRD1"` sync. |
| **`primitives/cdc` (`v0.2.0`)** | Monotonic LSN watermarks + outbox | DBLog `WatermarkChunkedCatchup` (`Snapshot → Log-Tail`), `SchemaEvolutionRegistry` (`BACKWARD`/`FORWARD`/`FULL`), `TransactionalOutboxRouter` (`567.1 ns/op`). |
| **`primitives/vector` (`v0.2.0`)** | Quantized codebooks + HNSW graph | `IVFPQIndex` (`32x` compression, $O(M)$ `SearchADC` `280.6 µs/op`), `RaBitQIndex` (`bits.OnesCount64` POPCNT + rescore `158.8 µs/op`, `0.9567` Recall@10), `SearchFiltered` HNSW pushdown, `FuseReciprocalRank`. |

---

## 4.6 Deterministic Wasm 1.0 Validation, Snapshots & Multi-Tenant WASI Sandboxes (`wasm` `v0.2.0` & `wasi` `v0.2.0`)

For deterministic user-defined functions, plugin hooks, and multi-tenant edge sandboxes (`rawgo wasm-inspect --self-test`), RawGo pairs `primitives/wasm` (`v0.2.0`) with `primitives/wasi` (`v0.2.0`):
- **`primitives/wasm` (`v0.2.0` — `2,802 ns/op`, `496 B/op`, `17 allocs/op` on `BenchmarkWasmValidateCallIndirectAndSnapshot-16`)**:
  - **Single-Pass W3C Appendix A Bytecode Validator (`ValidateModule`, `ParseAndValidateModule`)**: Statically verifies abstract operand-stack types, structured control frames (`block`/`loop`/`if`/`br`/`br_table`/`return` polymorphic unreachable stack states), immutable globals, natural memory alignment ($2^{\text{align}} \le \text{width}$), and call arities *before* instantiation.
  - **Tables, `call_indirect`, `select`, Bulk Memory & Instant Snapshots**: Supports `Table`/`Element` sections (`WithTable`, `AddElementSegment`), runtime signature-checked `call_indirect` (`ErrIndirectCallOOB` / `ErrIndirectCallTypeMismatch`), `select`, overlap-safe fuel-metered `memory.copy` / `memory.fill`, and SHA-256-authenticated `CaptureSnapshot` / `RestoreSnapshot` (`VerifyDigest`) for sub-3µs tenant reset.
- **`primitives/wasi` (`v0.2.0` — `7,444 ns/op`, `3,392 B/op`, `54 allocs/op` on `BenchmarkWASIVFSQuotasAndStateDigest-16`)**:
  - **Extended `wasi_snapshot_preview1` VFS & Stateless Positional I/O**: Capability-attenuated 64-bit `Right` bitmasks governing `PathCreateDirectory`, `PathUnlinkFile` (with immediate quota reclamation), `PathRename` (blocking `..` / `/` traversal and read-only mount escapes with `ErrnoNotcapable`), paginated `FDReaddir`, `FDFilestatGet` / `PathFilestatGet`, and cursor-preserving `FDPread` / `FDPwrite` (`FDPreadIovs` / `FDPwriteIovs`).
  - **Hard Multi-Tenant Quotas & Merkle `StateDigest()`**: Enforces `MaxVFSBytes`, `MaxStdoutBytes`, `MaxStderrBytes` (`ErrnoNospec`), and `MaxOpenFDs` (`ErrnoMfile`), while `Sandbox.StateDigest() [32]byte` computes a canonical SHA-256 Merkle root over all mounts, paths, file contents, `stdout`, and `stderr` to prove bit-identical execution across nodes.

> [!NOTE]
> **Wasm Execution Scope Disclosure**: `primitives/wasm` (`v0.2.0`) is a deterministic, fuel-metered, zero-unsafe W3C WebAssembly 1.0 stack-machine interpreter and static validator designed for reproducible multi-tenant sandboxing and instant snapshot/restore—intentionally avoiding architecture-specific (`amd64`/`arm64`) executable `mmap`/`PROT_EXEC` machine-code JIT compilation.

---

## 4.7 Consistency Guarantees, Torn-Tail Recovery & Uncertain Outcomes

```mermaid
stateDiagram-v2
    [*] --> AppendedLocal: "Leader appends entry / Actor writes RACT1 TCP frame"
    AppendedLocal --> Committed: "Majority (or C_old && C_new Joint) Quorum ACK"
    AppendedLocal --> RejectedPreSend: "Admission Full (429 ErrOverloaded / ErrMailboxFull)"
    AppendedLocal --> UncertainOutcome: "Context Deadline / Socket Drop After Frame Write"
    UncertainOutcome --> SessionDedupRetry: "Client retries with same (ClientID, SequenceNum)"
    SessionDedupRetry --> Committed: "State machine deduplicates & returns original result"
```

1. **Linearizable vs. Eventual Consistency Matrix**:
   - **Linearizable Quorum (`primitives/raft` `v0.3.0`)**: `HardState`, `EntryConfigChange`, and `LogEntry` persist before RPC reply; writes linearize through single or joint-consensus dual quorums, and `LinearizableGetReadIndex` linearizes reads via lease-free quorum heartbeats without clock-skew assumptions.
   - **Strong Eventual Consistency (`primitives/crdt`)** vs. **LWW Epidemic Convergence (`primitives/gossip`)**: Never conflated with linearizable consensus.
2. **Torn-Tail EOF Truncation vs. Mid-File Bitrot Rejection**: Power-loss trailing torn frames at EOF truncate cleanly, whereas interior CRC32C mismatches hard-fail with `ErrCorruptWAL`.
3. **Explicit Uncertain-Outcome Errors (`*raft.UncertainProposalError` & `*actor.UncertainDeliveryError`)**: Post-append/post-send timeouts surface `outcome_unknown` (`504`) so callers retry safely with `(ClientID, SequenceNum)` deduplication.
4. **Platform File-Lock & SQLite Replication Scope**: On Unix (`linux`, `darwin`, BSDs), `LOCK` files enforce kernel `syscall.Flock(LOCK_EX|LOCK_NB)` plus in-process locks (`!unix` enforces in-process + `O_CREATE|O_EXCL`). Plaintext SQLite `.db` files (including `STRICT` tables and Expression Indexes) are 100% `/usr/bin/sqlite3` interoperable; `RGW1`/`RGC1`/`RGP1` replication streams and `RGENC01\x00` encrypted envelopes are RawGo-authenticated wire/at-rest formats, and cross-process `-shm` `mmap` wal-index shared memory remains out of scope.
