# Part IV — Pure-Go SQLite `v0.10.0`, Wire-Native SQL/NoSQL & Distributed Consensus/Storage

[← Part III: Isomorphic Blade, Live & Vanilla ESM](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part V — Zero-Trust Identity, Treasury & RawX Ops →](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)

RawGo treats persistence and distributed state with extreme rigor: **zero CGo**, **zero third-party drivers**, **single-writer `LOCK` fencing**, **Castagnoli CRC32C / AEAD bitrot detection**, and **explicit separation between linearizable quorum replication and eventual epidemic convergence**.

---

## 4.1 Pure-Go `primitives/sqlite` (`v0.10.0`) Storage Architecture

`github.com/ericsonweah/rawgo/primitives/sqlite` (`v0.10.0`) is a 100% pure-Go (`CGO_ENABLED=0`, zero CGo, zero `unsafe` C transpilation) implementation of the **SQLite 3 file format** (`SQLite format 3\x00`, `readVersion=1/2`, `writeVersion=1/2`) and `<db>-wal` Write-Ahead Log engine, usable both via Go's standard `database/sql` (`"rawgo-sqlite3"`) and directly via `*sqlite.Engine`.

```mermaid
flowchart LR
    SQL["SQL Parser & Cost-Based Planner (sqlite_stat1/stat4, DP Join Order)"]
    Exec["Execution Engine (MERGE JOIN, 64-bit Bloom Semi/Anti, UPDATE ... FROM, Window GROUPS)"]
    Indexes["Structures: Rowid B-Tree | WITHOUT ROWID Clustered | Partial/Expr/Covering | FTS5 | Guttman R-Tree | JSONB"]
    Session["Session Tracker (RGC1 Changeset / RGP1 Patchset, SAVEPOINT-aware)"]
    Pager["Pager & WAL (<db>-wal, BackupTo, VACUUM INTO, PRAGMA incremental_vacuum)"]
    Cipher["Opt-In Page Cipher (AES-256-GCM + HKDF-SHA256, Page/Role AAD)"]

    SQL --> Exec
    Exec --> Indexes & Session
    Indexes --> Pager
    Pager --> Cipher
```

### Core Storage & Index Structures
- **Table & Index B-Trees + `WITHOUT ROWID` Clustered Tables**: Full support for interior/leaf B-Tree page splitting/rebalancing, overflow page chains, and clustered `WITHOUT ROWID` primary-key B-Trees (`0x0a`/`0x02` root pages, composite `ASC`/`DESC` primary keys).
- **Binary `JSONB` (SQLite 3.45+ Format) & JSON TVFs**: Stores binary `JSONB` payloads allowing $O(\text{depth})$ subtree skipping (**`16.6x` faster** and **`88.1x` fewer allocations** than text `json_extract` on deep paths), alongside `->`, `->>`, `json_each`, and `json_tree` correlated table-valued functions.
- **Full-Text (`FTS5`) & Multi-Dimensional Spatial (`R-Tree`)**: Built-in `USING fts5(...)` BM25 ranking/highlighting and 2D/ND Guttman quadratic-split `USING rtree(...)` bounding-box spatial indexes.
- **Generated Columns, Partial/Expression Indexes & Online Maintenance**: `GENERATED ALWAYS AS (...) STORED | VIRTUAL`, partial `WHERE` indexes, expression indexes, `AUTOMATIC COVERING INDEX` synthesis, `sqlite_dbpage` inspection, `VerifyPageChecksums`, `PRAGMA incremental_vacuum`, and hot `BackupTo` / `VACUUM INTO` snapshots.

---

## 4.2 Cost-Based Query Planner & Relational Execution (`v0.5.0` – `v0.10.0`)

`primitives/sqlite` includes a statistics-driven relational optimizer inspectable via `EXPLAIN QUERY PLAN`:
1. **`ANALYZE` (`sqlite_stat1` & `sqlite_stat4` Skew Histograms)**: Captures distinct-prefix cardinalities and most-common-value (MCV) / quantile histograms so skewed predicates (e.g., `status = 'settled'` at 99% vs. `status = 'disputed'` at 0.1%) pick selective indexes rather than naive table scans.
2. **Dynamic-Programming (`DP`) Multi-Table Join Reordering**: Evaluates join trees via exact Selinger-style subset DP (with greedy fallback on large star joins) and honors `INDEXED BY` / `NOT INDEXED` hints.
3. **Streaming Two-Pointer `MERGE JOIN` & 64-Bit Bloom Semi/Anti-Joins**: Executes `MERGE JOIN` over ordered covering indexes with zero Table B-Tree random lookups, and flattens correlated `EXISTS` / `NOT EXISTS` / `IN` subqueries into **`USING BLOOM-HASH SEMI-JOIN`** (**`275.6x` faster** and **`160.5x` less RAM** on `1,000 × 2,000` joins).
4. **Single-Pass `UPDATE ... FROM` + `RETURNING` (`v0.10.0`)**: Executes PostgreSQL / SQLite 3.33+ joined bulk updates (`UPDATE positions SET mtm = ... FROM quotes q WHERE ... RETURNING ...`) in a single join pass—**`36.19x` faster** and **`14.49x` less RAM** than correlated `UPDATE` subqueries.

---

## 4.3 Binary `Changeset`/`Patchset` Replication & `AES-256-GCM` Page Encryption

### Session Replication (`RGC1` Changesets & `RGP1` Patchsets)
`Engine.StartSession(tables...)` records net row-level mutations across transactions (properly rolling back nested `SAVEPOINT` cancellations) and exports compact binary deltas:
- **`Session.Changeset()` (`RGC1`)**: Carries full before-images and after-images so replicas detect concurrent write conflicts (`ConflictData`, `ConflictNotFound`, `ConflictConflict`, `ConflictConstraint`) and resolve them via caller-supplied callbacks (`ConflictOmit`, `ConflictReplace`, `ConflictAbort`), plus `InvertChangeset` and `ConcatChangesets`.
- **`Session.Patchset()` (`RGP1`)**: Strips non-PK before-images on `UPDATE`/`DELETE` for **`1.93x` faster** (`7.35 ms` vs. `14.15 ms` SQL replay for 500 rows) and **`2.18x` lower-memory** state replication.

### Authenticated At-Rest Page & WAL Encryption (`AES-256-GCM` + `HKDF-SHA-256`)
`sqlite.OpenEncrypted(path, key)` (or DSN `?_hexkey=...` / `PRAGMA hexkey`) encrypts every database page, `<db>-wal` frame, and rollback journal page with `AES-256-GCM` keys derived via RFC 5869 `HKDF-SHA-256`:
- **Anti-Tamper / Anti-Page-Swap AAD**: Each page's Additional Authenticated Data binds `(16B fileSalt || 4B pageNo || 1B roleByte)` (and `frameNo` in WAL frames), so swapping encrypted Page 3 with encrypted Page 7 on disk fails GCM authentication immediately.
- **Near-Zero Overhead & C-SQLite Interop**: Adds only **`+0.64%` latency** (`19.67 ms` vs. `19.55 ms` plaintext WAL read/write). Running `PRAGMA rekey = ''` decrypts an encrypted database online back into a standard plaintext SQLite 3 file verified 100% compatible with `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`.

```go
// Pure-Go Encrypted SQLite v0.10.0 + UPDATE ... FROM + Binary Session Changeset Replication
primary, err := sqlite.OpenEncrypted("primary.db", masterKey32Bytes)
if err != nil {
	return err
}
defer primary.Close()

sess, err := primary.StartSession("nostro_positions")
if err != nil {
	return err
}
defer sess.Close()

_, err = primary.Exec(`
	UPDATE nostro_positions AS p
	SET valuation_minor = p.units * q.mid_scaled, updated_seq = q.seq
	FROM fx_quotes AS q
	WHERE p.ccy = q.ccy
	RETURNING p.ccy, p.valuation_minor;
`)
rawChangeset, err := sess.Changeset() // RGC1 binary delta (or sess.Patchset() for RGP1)

// Apply on replica with deterministic conflict resolution:
stats, err := replica.ApplyChangeset(rawChangeset, func(ci sqlite.ConflictInfo) sqlite.ConflictAction {
	return sqlite.ConflictReplace
})
```

---

## 4.4 Wire-Native PostgreSQL v3, MySQL 8.4, `rawmongo` & `HybridOutboxManager`

### `primitives/sql` (`v0.3.0`) — Zero-Dependency Wire Drivers & Borrowed Handles
`primitives/sql` speaks **PostgreSQL Frontend/Backend Protocol v3.0** (`SCRAM-SHA-256` & channel-bound `SCRAM-SHA-256-PLUS`, binary parameter/result formats, asynchronous `LISTEN`/`NOTIFY`, high-throughput `COPY FROM STDIN` / `COPY TO STDOUT`) and **MySQL 8.4 / MariaDB 12.3** (`caching_sha2_password`, `mysql_native_password`, prepared binary `COM_STMT_EXECUTE`) directly over Go `net.Conn` / `crypto/tls`, plus copy-on-write query builders, schema migrations, and explicit handle ownership (`Open` owned vs. `FromSQL` borrowed).

### `HybridOutboxManager` (`mvc/hybrid_data_outbox_mvc.go`)
When applications combine relational SQLite/SQL write models with `primitives/rawmongo` (`OP_MSG` BSON 1.1) document read models, RawGo avoids fragile cross-engine 2PC. Instead, `HybridOutboxManager.EnqueueInSQLTx` commits domain mutations and outbox rows atomically in one SQL transaction, `RelayPending` projects idempotently into `rawmongo` via `idempotency_key` deduplication, and `ReconcileReadModel` detects and repairs projection drift deterministically.

---

## 4.5 Go-Strengths `v0.2.0` Distributed Consensus, Messaging & Storage Engines

Every distributed primitive in RawGo operates standalone with zero sibling imports and ships with an offline/live CLI inspector (`rawgo <name>-inspect --self-test`):

| Primitive (`v0.2.0`) | On-Disk Format & Fencing | Wire Protocol & Core Capabilities |
| :--- | :--- | :--- |
| **`primitives/raft`** | `"RWFTWAL1"` CRC32C WAL + atomic `snapshot.json` + `LOCK` | Pre-Vote Raft consensus, `"RFT1"` TCP & HTTP HMAC-SHA256 transports, concurrent quorum fan-out, `MaxInFlightProposals`, `(ClientID, SequenceNum)` session dedup. |
| **`primitives/stream`** | `"RWSMWAL1"` CRC32C WAL + `snapshot.json` + `LOCK` | Partitioned commit-log broker, crash-aborted `TxStatusInFlight` transactions (`IsolationReadCommitted`), $O(1)$/$O(\log N)$ sparse offset index, `PollContext`, `HTTPHandler`. |
| **`primitives/gossip`** | Optional seed/state snapshot | SWIM membership + Hayashibara $\Phi$-accrual failure detector, `"RGS1"` UDP (MTU piggyback trimming, indirect `PING-REQ(k)` rescue), `"RGST1"` TCP 16-bucket SHA-256 Merkle anti-entropy. |
| **`primitives/actor`** | Pluggable grain state store | GC-safe circular `envelopeRing` mailboxes, pooled epoch-guarded `Ask`, `DirectiveEscalate` supervision, idle grain passivation, `"RACT1"` framed TCP remoting with sync transport ACKs. |
| **`primitives/tsdb`** | `"RWTSWAL1"` 29B CRC32C frames + `"RWTSSNP1"` checkpoints + `LOCK` | 64-bit Gorilla XOR float compression, smallest-first inverted postings intersection, `MaxSeries`/`MaxSamplesPerQuery` budgets, $O(1)$ Prometheus exposition, `quantile`/`stddev_over_time`. |
| **`primitives/lsm`** | `"RGLSMWL2"` CRC32C WAL + `"RGLSMMF1"` `MANIFEST` + `"RGLSMST2"` SSTables + `LOCK` | SSTable v2 ($O(1)$ footer open, Bloom filters, 16-shard LRU block cache), streaming min-heap $k$-way merge `NewIterator`, pin-safe MVCC `NewSnapshot()` across compactions. |
| **`primitives/discovery`** | `LOCK`-fenced `FileStore` (`InspectPersistenceDir`) | Zero-concat Rendezvous hashing (`SelectRendezvousInstances`), locality-aware `SelectZoneAwareRendezvous`, TTL lease & generation fencing. |
| **`primitives/servicemesh`** | Immutable compiled route snapshots | `0`-alloc lock-free `RouteRequest`, L7 `ProxyHandler` (`MaxInFlight` bulkhead, **idempotent-only** `GET`/`HEAD`/`OPTIONS` retries, async shadow mirroring), `/xds/v1/*` LKG NACK preservation. |
| **`primitives/crdt`** | `"RWCRDWL1"` CRC32C `DocumentStore` + `LOCK` | $O(\log N_r + \Delta)$ `ExportDeltaSince`, dirty-tracked incremental SHA-256 `MerkleDigest` (1-RTT short-circuit), tombstone-free `AWSet`, `RGAText` `DeleteText`, `"RCRD1"` TCP/HTTP sync. |

---

## 4.6 Consistency Guarantees, Torn-Tail Recovery & Uncertain Outcomes

Distributed systems fail subtly when libraries disguise ambiguous timeouts as clean rollbacks or silently corrupt logs on power loss. RawGo codifies honest failure contracts across every engine:

```mermaid
stateDiagram-v2
    [*] --> AppendedLocal: "Leader appends entry / Actor writes RACT1 TCP frame"
    AppendedLocal --> Committed: "Majority Quorum ACK / Remote RACT1 ACK"
    AppendedLocal --> RejectedPreSend: "Admission Full (429 ErrMailboxFull / MaxInFlight)"
    AppendedLocal --> UncertainOutcome: "Context Deadline / Socket Drop After Frame Write"
    UncertainOutcome --> SessionDedupRetry: "Client retries with same (ClientID, SequenceNum)"
    SessionDedupRetry --> Committed: "State machine deduplicates & returns original result"
```

1. **Linearizable vs. Eventual Consistency Matrix**:
   - **Linearizable Quorum (`primitives/raft`)**: `HardState` and `LogEntry` persist before RPC reply; reads/writes linearize through quorum leadership.
   - **Strong Eventual Consistency (`primitives/crdt`)**: Commutative/associative/idempotent causal delta-states converge deterministically without coordination once partitions heal.
   - **LWW Epidemic Convergence (`primitives/gossip`)**: Weakly-consistent SWIM membership + Last-Writer-Wins `(Timestamp, OriginNode)` state with bounded tombstone retention—never misrepresented as consensus.
2. **Torn-Tail EOF Truncation vs. Mid-File Bitrot Rejection**:
   - Across `raft`, `stream`, `tsdb`, `lsm`, and `crdt`, crash recovery truncates incomplete trailing WAL frames caused by power loss at EOF, while **hard-failing with `ErrCorruptWAL`** if a Castagnoli CRC32C mismatch occurs in the middle of a committed log.
3. **Explicit Uncertain-Outcome Errors (`*raft.UncertainProposalError` & `*actor.UncertainDeliveryError`)**:
   - If a Raft proposal timeout fires *after* local log append (`raft.IsUncertainProposal(err)` → HTTP `504` `"outcome_unknown": true`), or an actor TCP socket drops *after* writing `"RACT1"` bytes before receiving the remote ACK (`errors.Is(err, actor.ErrUncertainDelivery)`), RawGo surfaces the ambiguity explicitly so callers retry with the same `(ClientID, SequenceNum)` or idempotency key— echoing `servicemesh`'s refusal to auto-retry non-idempotent `POST` requests without an `Idempotency-Key`.
4. **Platform File-Lock Scope Disclosure**:
   - On Unix (`linux`, `darwin`, BSDs), `LOCK` files enforce both in-process path-registry locks and cross-process kernel `syscall.Flock(LOCK_EX|LOCK_NB)` locks (`ErrDirLocked` / `ErrStoreLocked`). On `!unix` targets (`windows`), `flock_other.go` enforces in-process exclusivity and atomic `O_CREATE|O_EXCL` lockfiles without kernel advisory `flock` inheritance.
