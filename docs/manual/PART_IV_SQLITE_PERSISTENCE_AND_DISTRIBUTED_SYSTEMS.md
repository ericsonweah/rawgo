# Part IV — Pure-Go SQLite `v0.12.0`, Wire-Native SQL/NoSQL, Dynamic Joint-Consensus Raft `v0.3.0` & Deterministic Wasm/WASI Sandboxes

[← Part III: Isomorphic Blade, Live & Vanilla ESM](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part V — Zero-Trust Identity, ZK Solvency, Treasury & RawX Ops →](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)

RawGo treats persistence, consensus, and multi-tenant execution sandboxing with uncompromising rigor: **zero CGo**, **zero third-party drivers**, **single-writer `LOCK` fencing**, **Castagnoli CRC32C / AEAD bitrot detection**, **deterministic fuel/quota enforcement**, and **explicit separation between linearizable quorum replication and eventual epidemic convergence**.

---

## 4.1 Pure-Go `primitives/sqlite` (`v0.12.0`) Storage Architecture

`github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.12.0`) is a 100% pure-Go (`CGO_ENABLED=0`, zero CGo, zero `unsafe` C transpilation) implementation of the **SQLite 3 file format** (`SQLite format 3\x00`, `readVersion=1/2`, `writeVersion=1/2`) and `<db>-wal` Write-Ahead Log engine, usable both via Go's standard `database/sql` (`"rawgo-sqlite"` / `"rawgo-sqlite3"`) and directly via `*sqlite.Engine`. Unencrypted databases—including `STRICT` tables, `WITHOUT ROWID, STRICT` tables, and Expression Indexes—pass `/usr/bin/sqlite3 <db> "PRAGMA integrity_check;"` (`ok`) byte-for-byte.

```mermaid
flowchart LR
    SQL["SQL Parser & Cost-Based Planner (sqlite_stat1/stat4, Expr Index Pushdown, DP Join Order)"]
    Exec["Execution Engine (MERGE JOIN, Bloom Semi/Anti, UPDATE ... FROM, CUBE, PERCENTILE_CONT/MEDIAN)"]
    Indexes["Structures: STRICT & WITHOUT ROWID | True Expression Indexes | R*-Tree +aux/k-NN | FTS5 | JSONB"]
    Repl["Replication: RGW1 Physical WAL Stream & RGC1/RGP1 Session Changesets/Patchsets"]
    Pager["Pager & WAL (<db>-wal, BackupTo, VACUUM INTO, PRAGMA incremental_vacuum)"]
    Cipher["Opt-In Page Cipher (AES-256-GCM + HKDF-SHA256, Page/Role AAD)"]

    SQL --> Exec
    Exec --> Indexes & Repl
    Indexes --> Pager
    Repl --> Pager
    Pager --> Cipher
```

### Core Storage, Schema & Index Structures (`v0.1.0` – `v0.12.0`)
- **SQLite 3.37+ `STRICT` & `WITHOUT ROWID, STRICT` Tables (`v0.12.0`)**: Enforces strict DDL column domains (`INT`, `INTEGER`, `REAL`, `TEXT`, `BLOB`, `ANY`) and exact SQLite 3.37+ runtime `INSERT`/`UPDATE` type checking—permitting lossless numeric coercions while rejecting invalid types (e.g., fractional `3.14` into `INT` or non-numeric `TEXT` into `REAL`) with `ErrConstraint` (`datatype mismatch`), and preserving exact storage classes in `ANY` columns.
- **True Expression Indexes & Zero-Lookup Covering Projections (`v0.12.0`)**: `CREATE [UNIQUE] INDEX idx ON tbl((expr), ... [WHERE ...])` persists canonical expression definitions (`LOWER(email)`, `(doc ->> '$.tier')`, `(price * qty)`) in `sqlite_schema` and maintains standard Index B-Tree keys across `INSERT`, `UPDATE`, `UPDATE ... FROM`, `DELETE`, and `UPSERT`. Queries matching `=`, `IN (...)`, `<`, `<=`, `>`, `>=`, `BETWEEN`, or `ORDER BY <expr>` seek the expression B-Tree directly with **`0` Table B-Tree lookups** (`TableLookupsLastQuery() == 0`) when projecting indexed expressions and `rowid` (**`104.6x` faster** and **`93.7x` less memory** on 5,000 rows: `46,747 ns/op`, `61,530 B/op`, `798 allocs/op` vs. `4,889,701 ns/op`, `5,763,204 B/op`, `55,663 allocs/op` full scan).
- **Binary `JSONB` (SQLite 3.45+ Format) & JSON TVFs (`v0.9.0`)**: Stores binary `JSONB` payloads allowing $O(\text{depth})$ subtree skipping (**`16.6x` faster** and **`88.1x` fewer allocations** than text `json_extract`), alongside `->`, `->>`, `json_each`, and `json_tree`.
- **Multi-Dimensional `R*-Tree` Spatial Engine (`v0.11.0`) & `FTS5` (`v0.8.0`)**: `USING rtree(id, minX, maxX, ..., +aux1, +aux2)` with zero-join `+aux` payload columns, Beckmann–Kriegel–Schneider–Seeger overlap-minimizing splits, priority-queue best-first $k$-NN (`QueryRTreeKNN` & `rtree_knn()` TVF: **`35.5x` faster** than SQL scan+sort), and custom geometry regions (`RegisterRTreeGeometry`, `rtree_circle`, `rtree_polygon`), alongside `FTS5` `NEAR(...)` proximity and `bm25()`.

---

## 4.2 Cost-Based Query Planner & Analytical SQL Execution (`v0.5.0` – `v0.12.0`)

`primitives/sqlite` includes a statistics-driven relational and analytical engine inspectable via `EXPLAIN QUERY PLAN` and `rawgo sqlite-inspect --self-test`:
1. **Ordered-Set & Statistical Quantile Aggregates (`v0.12.0`)**: Implements SQL:2003 `PERCENTILE_CONT(p) WITHIN GROUP (ORDER BY expr [ASC|DESC])` (continuous linear interpolation), `PERCENTILE_DISC(p) WITHIN GROUP (ORDER BY expr [ASC|DESC])` (discrete step), `MEDIAN(x)`, and `MODE(x)` / `MODE() WITHIN GROUP (ORDER BY expr)` (`7,977,172 ns/op` for 200-row `STRICT` insert + grouped quantiles), composable with `FILTER (WHERE ...)` and `GROUPING SETS` / `ROLLUP` / `CUBE`.
2. **Single-Scan `GROUPING SETS`, `ROLLUP`, `CUBE` & `GROUPING(...)` (`v0.11.0`)**: Evaluates $2^k$ multi-dimensional analytical rollups in a single base-table scan (**`2.94x` faster** and **`3.78x` less RAM** than `UNION ALL`).
3. **`ANALYZE` (`sqlite_stat1` & `sqlite_stat4`), DP Join Reordering, `MERGE JOIN`, Bloom Semi/Anti-Joins & `UPDATE ... FROM`**: Skew-aware `sqlite_stat4` histograms (**`40.66x` speedup**), Selinger-style DP join reordering (**`192.26x` speedup**), streaming `MERGE JOIN`, 64-bit split-block Bloom semi/anti-joins (**`275.6x` speedup**), and single-pass `UPDATE ... FROM ... RETURNING` (**`36.19x` speedup**).

```go
// Pure-Go SQLite v0.12.0: STRICT Table + Expression Index Pushdown + Ordered-Set Quantiles
_, err := eng.Exec(ctx, `
	CREATE TABLE fx_executions (
		id          INTEGER PRIMARY KEY,
		trader_mail TEXT NOT NULL,
		meta_json   TEXT NOT NULL,
		spread_bps  REAL NOT NULL,
		notional    INT  NOT NULL
	) STRICT;
	CREATE INDEX idx_fx_trader_lower ON fx_executions(LOWER(trader_mail));
	CREATE INDEX idx_fx_desk_cost    ON fx_executions((meta_json ->> '$.desk'), (spread_bps * notional));
`)
if err != nil {
	return err
}

// 1. Expression B-Tree seek with 0 Table B-Tree lookups (TableLookupsLastQuery() == 0):
rows, err := eng.Query(ctx, `
	SELECT id, LOWER(trader_mail)
	FROM fx_executions
	WHERE LOWER(trader_mail) = 'dealer.ny@acme.example'
`)

// 2. Ordered-set quantiles across CUBE dimensions:
quantiles, err := eng.Query(ctx, `
	SELECT
		meta_json ->> '$.desk' AS desk,
		MEDIAN(spread_bps) AS p50_bps,
		PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY spread_bps ASC) AS p95_bps,
		PERCENTILE_DISC(0.99) WITHIN GROUP (ORDER BY spread_bps ASC) AS p99_disc_bps,
		MODE(notional) AS modal_lot
	FROM fx_executions
	GROUP BY CUBE(meta_json ->> '$.desk')
`)
_, _ = rows, quantiles
```

---

## 4.3 Physical WAL-Frame Streaming (`RGW1`), Session `Changeset`/`Patchset` & `AES-256-GCM` Encryption

### Online Physical WAL-Frame Streaming (`RGW1`, `v0.11.0`) & Logical `Session` Deltas (`RGC1`/`RGP1`, `v0.10.0`)
- **Physical WAL Streaming (`SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`)**: Ships CRC32C-authenticated committed page frames (`RGW1`) from primary to read replicas (**`2.87x` faster**, **`276.9x` less RAM**, and **`2,676x` fewer allocs** than full `BackupTo` for incremental deltas), skipping rolled-back savepoints and working seamlessly across both plaintext SQLite3 and `AES-256-GCM` encrypted engines.
- **Logical Session Replication (`StartSession`, `Changeset` `RGC1`, `Patchset` `RGP1`, `ApplyChangeset`)**: Captures row-level before/after images with deterministic conflict callbacks (`ConflictOmit`, `ConflictReplace`, `ConflictAbort`) or compact `RGP1` patchsets (**`1.93x` faster** than SQL replay).

### Authenticated At-Rest Page & WAL Encryption (`AES-256-GCM` + `HKDF-SHA-256`)
`sqlite.OpenEncrypted(path, key)` (or DSN `?_hexkey=...` / `PRAGMA hexkey`) seals every database page, `<db>-wal` frame, and journal page with `AES-256-GCM` keys derived via RFC 5869 `HKDF-SHA-256`, binding `(16B fileSalt || 4B pageNo || 1B roleByte)` into GCM AAD to defeat bit-flips and page-swap attacks with **`+0.64%` latency overhead**. Running `PRAGMA rekey = ''` decrypts online back into standard plaintext SQLite 3 format.

---

## 4.4 Wire-Native PostgreSQL v3, MySQL 8.4, `rawmongo` & `HybridOutboxManager`

- **`primitives/sql` (`v0.3.0`)**: Zero-dependency wire drivers for **PostgreSQL v3.0** (`SCRAM-SHA-256-PLUS`, binary protocol, `LISTEN`/`NOTIFY`, `COPY`) and **MySQL 8.4 / MariaDB 12.3** (`caching_sha2_password`, binary `COM_STMT_EXECUTE`), copy-on-write query builders, and explicit `Open` vs. `FromSQL` handle ownership.
- **`HybridOutboxManager` (`mvc/hybrid_data_outbox_mvc.go`)**: Pairs single-primary transactional durability in SQLite (`EnqueueInSQLTx`) with idempotent `rawmongo` projection workers (`RelayPending`) and deterministic drift repair (`ReconcileReadModel`)—avoiding fragile cross-engine 2PC.

---

## 4.5 Dynamic Joint-Consensus `raft` (`v0.3.0`) & Distributed Storage Engines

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

### Companion Distributed Primitives (`v0.2.0` – `v0.3.0`)

| Primitive | On-Disk Format & Fencing | Wire Protocol & Core Capabilities |
| :--- | :--- | :--- |
| **`primitives/raft` (`v0.3.0`)** | `"RWFTWAL1"` CRC32C WAL + `snapshot.json` + `LOCK` | Pre-Vote Raft, §6 Joint Consensus ($C_{\text{old,new}} \to C_{\text{new}}$ + `Learners`), §6.4 lease-free coalesced `ReadIndex`, `"RFT1"` TCP & HTTP HMAC-SHA256, session dedup. |
| **`primitives/stream` (`v0.2.0`)** | `"RWSMWAL1"` CRC32C WAL + `snapshot.json` + `LOCK` | Partitioned commit-log broker, crash-aborted `TxStatusInFlight` (`IsolationReadCommitted`), sparse offset index, `PollContext`, `HTTPHandler`. |
| **`primitives/gossip` (`v0.2.0`)** | Optional seed/state snapshot | SWIM + Hayashibara $\Phi$-accrual detector, `"RGS1"` UDP (`PING-REQ(k)` rescue), `"RGST1"` TCP 16-bucket SHA-256 Merkle anti-entropy. |
| **`primitives/actor` (`v0.2.0`)** | Pluggable grain state store | Circular `envelopeRing` mailboxes, pooled epoch-guarded `Ask`, `DirectiveEscalate`, grain passivation, `"RACT1"` framed TCP remoting. |
| **`primitives/tsdb` (`v0.2.0`)** | `"RWTSWAL1"` CRC32C + `"RWTSSNP1"` + `LOCK` | 64-bit Gorilla XOR float codec, smallest-first postings intersection, `MaxSeries`/`MaxSamplesPerQuery`, Prometheus exposition, `quantile_over_time`. |
| **`primitives/lsm` (`v0.2.0`)** | `"RGLSMWL2"` WAL + `"RGLSMMF1"` + `"RGLSMST2"` + `LOCK` | SSTable v2 ($O(1)$ footer open, Bloom filters, 16-shard LRU block cache), streaming $k$-way merge `NewIterator`, MVCC `NewSnapshot()`. |
| **`primitives/discovery` (`v0.2.0`)** | `LOCK`-fenced `FileStore` | Zero-concat Rendezvous (`SelectRendezvousInstances`), `SelectZoneAwareRendezvous`, TTL lease & generation fencing. |
| **`primitives/servicemesh` (`v0.2.0`)** | Immutable compiled route snapshots | `0`-alloc `RouteRequest`, L7 `ProxyHandler` (`MaxInFlight`, idempotent-only retries, async shadow mirroring), `/xds/v1/*` LKG NACK preservation. |
| **`primitives/crdt` (`v0.2.0`)** | `"RWCRDWL1"` CRC32C `DocumentStore` + `LOCK` | $O(\log N_r + \Delta)$ `ExportDeltaSince`, dirty SHA-256 `MerkleDigest`, tombstone-free `AWSet`, `RGAText` `DeleteText`, `"RCRD1"` TCP/HTTP sync. |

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
