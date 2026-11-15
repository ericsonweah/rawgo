# `github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.10.0`)

Pure-Go, zero-third-party-dependency SQLite3 storage engine, SQL processor, Binary Session `changeset` / `patchset` replication engine (`RGC1` / `RGP1`, `StartSession`, `ApplyChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`), Authenticated At-Rest Page & WAL Encryption engine (`AES-256-GCM` + RFC 5869 `HKDF-SHA-256`, `OpenEncrypted`, `PRAGMA hexkey` / `rekey` / `cipher_status`), PostgreSQL / SQLite 3.33+ `UPDATE ... FROM` Join & `RETURNING` executor, Streaming Two-Pointer Sort-Merge Equi-Join engine (`MERGE JOIN`), 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join decorrelation planner (`USING BLOOM HASH SEMI JOIN` / `USING BLOOM HASH ANTI JOIN`), SQLite 3.45+ Binary `JSONB` Format & Zero-Parse Header-Skipping Path runtime (`EncodeJSONB`, `DecodeJSONB`, `jsonb*()`), Incremental & Full Auto-Vacuum Pointer-Map engine (`PRAGMA auto_vacuum = NONE | FULL | INCREMENTAL`, `PRAGMA incremental_vacuum[(N)]`), `sqlite_dbpage` raw page virtual table & SHA-256 Merkle + CRC32C page checksum verifier (`VerifyPageChecksums`), Multi-Column Histogram & Skew Selectivity Planner (`sqlite_stat4`), Automatic Transient Join Lookup Index engine (`USING AUTOMATIC COVERING INDEX`), Cost-Based Multi-Table Join Optimizer, `INDEXED BY <idx>` / `NOT INDEXED` query planner hints, Partial & Expression Index engine, Covering Index-Only Scan planner (`USING COVERING INDEX`), SQL:2003 Window Analytic & `ROWS` / `RANGE` / `GROUPS` `EXCLUDE` frame runtime, `ANALYZE` (`sqlite_stat1` & `sqlite_stat4`) planner, `GENERATED ALWAYS AS (...) [VIRTUAL | STORED]` computed column runtime, online consistent hot snapshot engine (`BackupTo` / `VACUUM INTO`), `WITHOUT ROWID` clustered Index B-Tree engine, Multi-D `R-Tree` spatial virtual table engine, Full-Text Search (`FTS5`) virtual table engine, Write-Ahead Log (`WAL`) engine, Triggers & Views runtime, multi-database `ATTACH` coordinator, binary file inspector, and `database/sql` driver (`"rawgo-sqlite"`) implementing the **SQLite3 Binary File Format v3** (`4096`-byte pages, `CGO_ENABLED=0`).

Unencrypted database and `<db>-wal` files created by `primitives/sqlite` — as well as encrypted databases rekeyed back to plaintext via `PRAGMA rekey = ''` — remain **100% byte-for-byte standard SQLite3 format**, passing `/usr/bin/sqlite3 <file> "PRAGMA integrity_check;"` (`ok`) and interoperating bidirectionally with standard SQLite3 (`v3.45+` / `v3.51+`) without shelling out to any external binary or C library.

---

## Architecture

| Component | File | Responsibilities |
|---|---|---|
| Binary Format & Serial Records | `format.go` | Exact 100-byte SQLite3 v3 header on Page 1 (`LargestRootPage` at `[52:56]`, `IncrementalVacuum` at `[64:68]`), big-endian 1–9 byte varints (`PutVarint`, `GetVarint`), Serial Type Record encoder/decoder (`0..9`, `>=12` BLOB, `>=13` UTF-8 TEXT), `UndefinedValue()` changeset column marker, JSON subtype propagation, storage-class ordering, and column type affinities |
| Session Changesets, `AES-256-GCM` Page Cipher & `UPDATE ... FROM` | `v0100_changeset_encryption_updatefrom.go` | `Session` row-state net diffing (`StartSession`, `Changeset` `RGC1`, compact `Patchset` `RGP1`, `ROLLBACK`/`SAVEPOINT`-exact), `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`, atomic conflict-aware `ApplyChangeset` (`ConflictOmit`/`ConflictReplace`/`ConflictAbort`), RFC 5869 `HKDF-SHA-256` + `AES-256-GCM` page/WAL/journal authenticated encryption (`OpenEncrypted`, `PRAGMA hexkey`/`rekey`/`cipher_status`, page-number AAD binding preventing bit-flips and page-swap attacks), and `[WITH ...] UPDATE ... FROM ... [JOIN ...] [WHERE ...] [RETURNING ...]` |
| Sort-Merge Joins, Bloom Semi/Anti-Joins, Binary `JSONB` & Incremental Vacuum | `v090_merge_jsonb_vacuum.go` | Streaming two-pointer `MERGE JOIN` B-Tree pull cursors (`1:1`, `1:N`, `M:N` peer runs), 64-bit split-block Bloom-filter + hash semi-join & SQL 3VL null-aware anti-join decorrelation, authentic SQLite 3.45+ binary `JSONB` codec (`EncodeJSONB`, `DecodeJSONB`) & $O(\text{depth})$ header-skipping path lookup, 5-byte SQLite3 pointer-map (`ptrmap`) & `PRAGMA incremental_vacuum[(N)]` live-page relocator, `sqlite_dbpage` virtual table, and `Engine.VerifyPageChecksums` (CRC32C + SHA-256 Merkle root) |
| Write-Ahead Log (`<db>-wal`) & Snapshot Index | `wal.go` | Binary SQLite3 WAL v3007000 header (`0x377f0682` LE / `0x377f0683` BE rolling `walChecksumBytes`), 24-byte frame headers + 4096-byte (or 4128-byte `AES-256-GCM` sealed) page payloads, crash recovery up to last valid commit frame (`DBSizeAfterCommit > 0`), lock-free concurrent snapshot reader watermarks, and `PASSIVE`/`FULL`/`RESTART`/`TRUNCATE` checkpointing |
| Pager, Rollback Journal, Freelist & Overflow | `pager.go` | `4096`-byte page manager supporting `WAL`, `DELETE`, `TRUNCATE`, and `MEMORY` journal modes, optional 64-byte `RGENC01\x00` authenticated cipher envelope + `4124`-byte sealed pages, crash-safe hot rollback journal (`<file>-journal`), freelist trunk/leaf reuse, auto-vacuum pointer-map synchronization, file truncation, and multi-page overflow chains |
| Table, Index & `WITHOUT ROWID` Clustered B-Trees | `btree.go`, `without_rowid.go` | Table B+Trees (`0x0d` leaf, `0x05` interior), Index B-Trees (`0x0a` leaf, `0x02` interior), and exact SQLite3 `WITHOUT ROWID` clustered Index B-Trees (`[PK cols..., non-PK cols...]` + `[indexed cols..., PK cols...]` secondary indexes), PK prefix comparison (`ASC`/`DESC`), upserts, `ALTER TABLE`, Foreign Keys, and full `freeBTree` / dense root-prefix reclamation |
| SQLite JSON, Binary `JSONB`, `->`/`->>` & `json_each` / `json_tree` | `json_ext.go`, `v090_merge_jsonb_vacuum.go` | Pure-Go ordered JSON DOM + SQLite 3.45+ binary `JSONB`, SQLite JSON path parser (`$.a.b[0]`, `$[#-1]`, `$[#]`), scalar JSON & `JSONB` functions (`json`, `jsonb`, `json_valid(x[,flags])`, `json_type`, `json_extract`, `jsonb_extract`, `json_array`, `jsonb_array`, `json_object`, `jsonb_object`, `json_array_length`, `json_quote`, `json_set`/`jsonb_set`, `json_insert`/`jsonb_insert`, `json_replace`/`jsonb_replace`, `json_remove`/`jsonb_remove`, `json_patch`/`jsonb_patch`), `->` / `->>` operators, `json_group_array` / `json_group_object` aggregates, and lateral correlated `json_each` / `json_tree` TVFs |
| Multi-D `R-Tree` Spatial Virtual Tables | `rtree.go` | `CREATE VIRTUAL TABLE ... USING rtree(id, min0, max0, ...)` (`1 <= D <= 5` dimensions), Guttman (1984) Quadratic-Split hierarchical bounding-box directory & `CondenseTree` underflow reinsertion persisted in real B-Tree shadow tables (`_rowid`, `_nodes`, `_meta`), $O(\log_M N + K)$ overlap & containment subtree pruning, and `rtree_area()` / `rtree_intersects()` |
| Full-Text Search (`FTS5`) Virtual Tables | `fts.go`, `v080_stat4_autoindex_fts5.go` | `CREATE VIRTUAL TABLE ... USING fts5(..., col UNINDEXED, tokenize='...')` (`fts` / `rawgo_fts`), pure-Go `unicode61`, `ascii`, and `porter` English stemmer tokenizers, durable B-Tree shadow storage (`_content`, `_doclen`, `_postings`, `_meta`), `MATCH` boolean/phrase/prefix/column/`NEAR(...)`/`^` initial-token anchor queries, `'rebuild'`/`'integrity-check'`/`'optimize'` control commands, Okapi `bm25()`, `highlight()`, and `snippet()` |
| `sqlite_stat4` Histograms & `AUTOMATIC COVERING INDEX` | `v080_stat4_autoindex_fts5.go` | Canonical `sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)` sample collector (`<= 24` heavy-hitter + quantile samples encoded with SQLite Serial Type Records), skew-aware equality & range rank-interpolation cost estimator, and transient $O(1)$ `AUTOMATIC COVERING INDEX` join lookup builder & prober across `INNER`, comma, and `LEFT` joins |
| Cost-Based Join Optimizer & Index Hints | `v070_join_hints_groups.go` | `ANALYZE` (`sqlite_stat1` + `sqlite_stat4`) & B-Tree heuristic cost-based multi-table inner-join reordering (bitmask DP for `<= 8` tables, greedy selector for `> 8` tables), streaming `MERGE JOIN` & Bloom semi/anti-join integration, `CROSS JOIN` lexical order pinning, `LEFT JOIN` reordering barriers, and `INDEXED BY <idx>` / `NOT INDEXED` enforcement |
| Partial & Expression Indexes & Covering Scans | `v060_partial_covering.go` | `CREATE [UNIQUE] INDEX ... ON tbl(<expr>, ...) WHERE <expr>` validation & selective B-Tree maintenance, partial predicate implication prover, expression index matching, covering index-only row reconstruction (`TableLookupsLastQuery() == 0`), and `SEARCH/SCAN ... USING COVERING INDEX` |
| `ANALYZE`, Generated Columns & Hot Backup | `v050_analyze_gen_backup.go` | `ANALYZE [target]` B-Tree distinct-prefix (`sqlite_stat1`) & sample histogram (`sqlite_stat4`) collector, topological `GENERATED ALWAYS AS (<expr>) [VIRTUAL \| STORED]` evaluator, and atomic compacted `Engine.BackupTo(ctx, dst)` / `VACUUM INTO` hot snapshot materializer |
| Catalog, `ALTER TABLE`, Triggers, Views & `ATTACH` | `schema.go`, `alter_fk.go`, `triggers.go`, `attach.go` | Page 1 `sqlite_schema`, `ALTER TABLE`, enforced Foreign Keys (`RESTRICT`, `NO ACTION`, `CASCADE`, `SET NULL`, `SET DEFAULT`), `BEFORE`/`AFTER`/`INSTEAD OF` triggers with `RAISE(...)`, `CREATE/DROP VIEW`, multi-database `ATTACH`/`DETACH`, and `IntegrityCheck()` (including pointer-map verification) |
| SQL Lexer, AST, Parser, Planner, `EXPLAIN` & Evaluator | `lexer.go`, `ast.go`, `parser.go`, `planner.go`, `explain.go`, `cte_window.go`, `eval.go` | Recursive-descent SQL parser, `EXPLAIN` / `EXPLAIN QUERY PLAN` tree inspector (`id`, `parent`, `notused`, `detail`), CTEs (`WITH` / `WITH RECURSIVE`), compound queries, SQL:2003 Window Functions, outer-scope correlated subquery resolution, `UPDATE ... FROM`, upserts, `RETURNING`, and parameter binding |
| Public Engine, Inspector & `database/sql` Driver | `engine.go`, `inspect.go`, `driver.go` | `*Engine` (`Version = "v0.10.0"`, `StartSession`, `ApplyChangeset`, `VerifyPageChecksums`, `BackupTo`, `TableLookupsLastQuery`), `OpenEncrypted`, `OpenEngine`, `EncodeJSONB`, `DecodeJSONB`, `InspectChangeset`, `InvertChangeset`, `ConcatChangesets`, `InspectFile`, `Open`, `NewConnector`, and `"rawgo-sqlite"` `database/sql/driver` |

---

## Public Go API

### 1. Binary Session `changeset` / `patchset` Replication, At-Rest Encryption & `UPDATE ... FROM` (`v0.10.0`)

```go
// 1. Open an AES-256-GCM + HKDF-SHA-256 encrypted database (32-byte key)
primary, err := sqlite.OpenEncrypted("/path/to/primary.sqlite", key32)
if err != nil {
    return err
}
defer primary.Close()

_, _ = primary.Exec(ctx, `
    PRAGMA journal_mode = WAL;
    CREATE TABLE accounts (id INTEGER PRIMARY KEY, balance INTEGER NOT NULL, tier TEXT NOT NULL);
    CREATE TABLE adjustments (acct_id INTEGER PRIMARY KEY, delta INTEGER NOT NULL, next_tier TEXT NOT NULL);
    INSERT INTO accounts VALUES (1, 1000, 'std'), (2, 2500, 'std');
    INSERT INTO adjustments VALUES (1, 500, 'gold'), (2, -200, 'silver');
`)

// 2. Attach a replication Session and run a joined UPDATE ... FROM ... RETURNING
sess, err := primary.StartSession("accounts")
if err != nil {
    return err
}
defer sess.Close()

qr, err := primary.Query(ctx, `
    UPDATE accounts AS a
    SET balance = a.balance + adj.delta, tier = adj.next_tier
    FROM adjustments AS adj
    WHERE a.id = adj.acct_id
    RETURNING a.id, a.balance, a.tier
`)

changeset, _ := sess.Changeset() // Full old+new binary diff ("RGC1")
patchset, _ := sess.Patchset()   // Compact PK+changed-columns diff ("RGP1", len(patchset) < len(changeset))
inverse, _ := sqlite.InvertChangeset(changeset)

// 3. Apply atomically to a replica with conflict resolution
stats, err := replica.ApplyChangeset(ctx, patchset, func(ci sqlite.ConflictInfo) sqlite.ConflictAction {
    return sqlite.ConflictReplace // or sqlite.ConflictOmit / sqlite.ConflictAbort
})

// 4. Online key rotation (plaintext -> K1 -> K2 -> plaintext '') and status inspection
_, _ = primary.Exec(ctx, `PRAGMA rekey = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';`)
status, _ := primary.Query(ctx, `PRAGMA cipher_status;`) // encrypted, cipher, kdf_salt_hex, page_size
_ = qr
_ = inverse
_ = stats
_ = status
```

### 2. Binary `JSONB`, Incremental Auto-Vacuum & Page Checksums (`v0.9.0`)

```go
eng, err := sqlite.OpenEngine("/path/to/app.sqlite")
if err != nil {
    return err
}
defer eng.Close()

_, _ = eng.Exec(ctx, `
    PRAGMA auto_vacuum = INCREMENTAL;
    CREATE TABLE events (id INTEGER PRIMARY KEY, acct TEXT NOT NULL, payload BLOB NOT NULL);
    INSERT INTO events VALUES (1, 'acct_42', jsonb('{"a":[1,true,"hi"],"metrics":{"p99":4.2}}'));
    PRAGMA incremental_vacuum(20);
`)

chk, err := eng.VerifyPageChecksums(ctx) // CRC32C + SHA-256 Merkle digest & B-Tree/ptrmap invariants
blob, err := sqlite.EncodeJSONB([]byte(`{"ok":true}`))
text, err := sqlite.DecodeJSONB(blob)
_, _, _ = chk, blob, text
```

### 3. Standard `database/sql` Driver (`"rawgo-sqlite"`) with `WITHOUT ROWID`, JSON & `R-Tree`

```go
// Optional ?_hexkey=<64-hex-chars> enables transparent AES-256-GCM encryption via database/sql
db, err := sqlite.Open("/path/to/app.sqlite?_journal_mode=WAL&_foreign_keys=on")
if err != nil {
    return err
}
defer db.Close()
```

---

## SQL Support Matrix (`v0.10.0`)

- **Binary Session `changeset` / `patchset` Replication (`v0.10.0`)**:
  - `(*Engine).StartSession(tables ...string)` tracks all user tables (`sqlite_*` excluded) or case-insensitive named tables requiring an explicit `PRIMARY KEY` (`INTEGER PRIMARY KEY`, composite PKs, non-rowid PKs, and `WITHOUT ROWID` PKs).
  - Exact net-transition tracking across `INSERT`, `INSERT ... ON CONFLICT`, `UPDATE`, `UPDATE ... FROM`, `DELETE`, `ROLLBACK`, and nested `SAVEPOINT` / `ROLLBACK TO` (`not-present -> present = INSERT`, `present -> not-present = DELETE`, `present(old) -> present(new) = UPDATE` when modified else no-op).
  - Deterministic binary wire codecs: `(*Session).Changeset()` (`RGC1` magic with full `OldValues` and `UndefinedValue()` unchanged markers), `(*Session).Patchset()` (`RGP1` compact wire format omitting non-PK old values on `DELETE` and old values on `UPDATE`), `InvertChangeset`, `ConcatChangesets`, `InspectChangeset`, and atomic conflict-aware `(*Engine).ApplyChangeset` (`ConflictData`, `ConflictNotFound`, `ConflictConflict`, `ConflictConstraint`, `ConflictForeignKey` with `ConflictOmit`, `ConflictReplace`, and rollback-clean `ConflictAbort`).
- **Authenticated At-Rest Page & WAL Encryption (`AES-256-GCM` + `HKDF-SHA-256`) (`v0.10.0`)**:
  - Opt-in pure-Go stdlib encryption via `OpenEncrypted(path, key32)`, DSN `?_hexkey=<64-hex>`, `PRAGMA hexkey = '<64-hex>'`, live online `PRAGMA rekey = '<64-hex>' | ''` (`plaintext -> K1 -> K2 -> plaintext`), and `PRAGMA cipher_status` (`encrypted`, `cipher`, `kdf_salt_hex`, `page_size`).
  - Derives page/WAL/journal/envelope subkeys via RFC 5869 `HKDF-SHA-256` with a random 16-byte per-DB salt in a 64-byte `RGENC01\x00` authenticated header and binds `(salt || uint32(pageNo) || roleByte)` into `AES-256-GCM` AAD — failing closed (`ErrInvalidCipherKey` / `ErrEncryptedPageTampered`) on wrong/missing keys, bit-flip tampering, and **page-swap attacks** (`page 2 <-> page 3`), while encrypting both `-wal` frames and `-journal` rollback records.
- **PostgreSQL / SQLite 3.33+ `UPDATE ... FROM` Joins & `RETURNING` (`v0.10.0`)**:
  - `[WITH [RECURSIVE] ...] UPDATE <target> [AS alias] SET col = expr, ... FROM <source_or_subquery> [INNER | LEFT | CROSS JOIN ... ON ...] [WHERE ...] [RETURNING ...]`: supports table aliases on target and `FROM` sources, qualified column expressions (`SET balance = t.balance + s.delta`), `EXPLAIN QUERY PLAN` join inspection, `UNIQUE`/`CHECK`/`NOT NULL`/`FOREIGN KEY` constraints, `BEFORE`/`AFTER UPDATE` triggers, `SAVEPOINT` rollback, `Session` changeset capture, and single-pass `RETURNING`.
- **Streaming Sort-Merge Joins, Bloom Semi/Anti-Joins, Binary `JSONB` & Incremental Auto-Vacuum (`v0.9.0`)**:
  - Streaming two-pointer `MERGE JOIN`, 64-bit split-block Bloom-filter + hash semi/anti-joins, authentic SQLite 3.45+ binary `JSONB` (`EncodeJSONB`, `DecodeJSONB`, `jsonb*()`, `json_valid(x, flags)`), `PRAGMA auto_vacuum = NONE | FULL | INCREMENTAL`, `PRAGMA incremental_vacuum[(N)]`, `sqlite_dbpage`, and `VerifyPageChecksums`.
- **Histograms (`sqlite_stat4`), `AUTOMATIC COVERING INDEX`, Cost-Based Join Optimizer, Windows, `WITHOUT ROWID`, `FTS5`, `R-Tree` & `WAL` (`v0.1.0`–`v0.8.0`)**:
  - Complete `sqlite_stat1`/`sqlite_stat4` cost optimizer, `INDEXED BY` / `NOT INDEXED`, partial/expression/covering indexes, SQL:2003 `ROWS`/`RANGE`/`GROUPS`/`EXCLUDE` windows, `GENERATED ALWAYS AS`, `BackupTo` / `VACUUM INTO`, `WITHOUT ROWID`, `1..5D` `R-Tree`, `FTS5` (`porter`/`unicode61`/`bm25`/`NEAR`), `WAL` snapshot readers, Foreign Keys, Triggers, Views, CTEs, and `ATTACH`/`DETACH`.

---

## Representative Benchmarks (`v0.10.0`)

Measured with `CGO_ENABLED=0 GOWORK=off go test -run=^$ -bench="Benchmark(ChangesetVsSQLReplay|EncryptedVsPlaintextPager|UpdateFromVsCorrelatedSubquery)" -benchmem -benchtime=25ms .` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`):

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkChangesetVsSQLReplay/ApplyPatchset_500Rows` | `5,742,624` (`5.74 ms`) | `14,122,606` | `110,456` | Compact `RGP1` binary patchset apply (500 rows) — **2.21x faster**, **2.18x less memory** than SQL replay |
| `BenchmarkChangesetVsSQLReplay/ApplyChangeset_500Rows` | `5,885,879` (`5.89 ms`) | `14,122,622` | `110,456` | Full `RGC1` binary changeset apply with old-value verification (500 rows) |
| `BenchmarkChangesetVsSQLReplay/SQLReplay_500Stmts` | `12,710,844` (`12.71 ms`) | `30,796,333` | `127,060` | Re-parsing and executing 500 individual `UPDATE` SQL statements |
| `BenchmarkEncryptedVsPlaintextPager/Plaintext_WALReadWrite` | `20,595,907` (`20.60 ms`) | `93,248` | `217` | WAL `UPDATE` + `SELECT` cycle on unencrypted `4096`-byte pages |
| `BenchmarkEncryptedVsPlaintextPager/AES256GCM_WALReadWrite` | `19,614,336` (`19.61 ms`) | `155,280` | `241` | Authenticated `AES-256-GCM` + `HKDF-SHA-256` WAL read/write (`+24 allocs/op`, dominated by WAL sync I/O) |
| `BenchmarkUpdateFromVsCorrelatedSubquery/UpdateFrom_Join_1000Rows` | `37,976,493` (`37.98 ms`) | `68,581,304` | `1,108,533` | `UPDATE ... FROM` join across `1,000` rows — **34.0x faster**, **14.5x less memory** than correlated subqueries |
| `BenchmarkUpdateFromVsCorrelatedSubquery/CorrelatedSubquery_1000Rows` | `1,289,812,634` (`1.29 s`) | `993,961,616` | `16,670,005` | Legacy correlated `SET ... = (SELECT ...)` across `1,000` rows |
