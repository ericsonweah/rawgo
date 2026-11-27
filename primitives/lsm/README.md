# github.com/ericsonweah/rawgo/primitives/lsm

Zero-third-party-dependency, zero-sibling-dependency Log-Structured Merge-Tree (`LSM-Tree`) and `SSTable` storage engine primitive (`v0.2.0`) built strictly on the Go standard library.

## Architecture (`v0.2.0`)

1. **Single-Writer Directory `LOCK` Fencing (`flock_unix.go` & `flock_other.go`)**
   - Enforces single-writer exclusivity per storage directory via non-blocking `syscall.Flock(LOCK_EX | LOCK_NB)` on Unix and exclusive `LOCK` handle fencing on non-Unix platforms, paired with an in-process canonical symlink-resolved lock registry so same-process double `Open` also returns `ErrDirLocked`.
   - Releases the lock deterministically on `Engine.Close()` and on any failed `Open`.

2. **Hardware-Accelerated Castagnoli CRC32C WAL (`"RGLSMWL2"`) & Torn-Tail Recovery**
   - Writes an 8-byte `"RGLSMWL2"` magic header followed by `[CRC32C(4)][BodyLen(4)][Body]` frames verified with `crc32.MakeTable(crc32.Castagnoli)` while retaining backward-compatible replay and atomic upgrade of legacy `v0.1.0` IEEE-CRC32 `wal.log` files.
   - **Durability Modes (`SyncMode`)**:
     - `SyncBatch` (`0`, default): fsyncs the WAL on `WriteBatch`, explicit `Engine.Sync()`, and `Flush` / `MANIFEST` commit boundaries while amortizing individual `Put`/`Delete` writes in OS page cache.
     - `SyncAlways`: fsyncs the WAL on every `Put`, `PutWithTTL`, `Delete`, and `WriteBatch`.
     - `SyncNone`: relies on OS page cache until `Engine.Sync()` or `Engine.Close()`.
   - **Torn-Tail vs. Mid-File Bitrot Semantics**:
     - When `TruncateCorruptTail` is `nil` or `true` (default), an incomplete or partially written frame strictly at the EOF tail is truncated cleanly via `os.Truncate` during `Open`, incrementing `Stats.WALTornBytesTrimmed`.
     - Any corruption occurring in the middle of the WAL (where bytes or valid frames follow the damaged record) or when `TruncateCorruptTail` is `Bool(false)` fails fast with `ErrCorruptWAL`.

3. **Atomic `v2` SSTables (`RGSST\x02\x00\x00`) & Crash-Safe `MANIFEST` Log**
   - New SSTables are written to `<id>.sst.tmp`, flushed, `Sync()`ed, closed, and atomically renamed to `<id>.sst` with Castagnoli CRC32C block checksums, embedded 64-bit Kirsch-Mitzenmacher Bloom filters, sparse block indexes, and a CRC32C-protected key-range metadata footer (`MinKey`/`MaxKey`) enabling **$O(1)$ metadata `openSSTable` reads** without decoding data blocks on startup.
   - Backward-compatible opening of legacy `v1` SSTables (`RGSST\x01\x00\x00`) is preserved.
   - Every `Flush` and leveled compaction commits the authoritative `(Level, SSTableID)` table set, `NextSSTSeq`, and `MaxSeq` via `MANIFEST.tmp` -> `Sync()` -> `os.Rename("MANIFEST")`. On `Open`, orphaned `*.tmp` files and uncommitted `.sst` files not referenced by `MANIFEST` are automatically garbage-collected.

4. **Sharded Bounded LRU Decoded Block Cache**
   - Caches decoded SSTable blocks (`BlockCacheCapacity`, default `256` blocks) keyed by `(tableID, blockIdx)` so hot point lookups and range scans bypass `pread`, CRC32C verification, and prefix-decompression allocations (`Stats.BlockCacheHits` / `Stats.BlockCacheMisses`).
   - All `[]byte` values returned by `Get`, `Scan`, `Iterator`, and `Snapshot` are defensive copies isolated from cached block slices.

5. **Block-Seeking Min-Heap $k$-Way Merge `Iterator` & Streaming Compaction**
   - `Engine.NewIterator(startKey, endKey)` (`Valid`, `Next`, `Entry`, `Err`, `Close`) binary-searches each overlapping SSTable's sparse index to seek directly to the starting block and decodes one block at a time on demand through a zero-boxing min-heap $k$-way merge.
   - `Scan` and `ScanPrefix` execute on top of `NewIterator`, so `ScanPrefix(prefix, 10)` over thousands of keys decodes only the 1–2 touched blocks.
   - Leveled compaction (`L0 -> L1 -> ... -> Ln`) streams block cursors through the min-heap merge into size-bounded output SSTables, rewriting only overlapping `[minKey, maxKey]` tables in target levels and retaining tombstones whenever deeper levels may still hold shadowed keys.

6. **Point-in-Time MVCC `Snapshot`, Offline `InspectDir`, & Standalone `HTTPHandler()`**
   - `Engine.NewSnapshot()` pins an isolated MVCC read view (`SeqNum <= snapSeq`) across the multi-version `(Key ASC, SeqNum DESC)` skip-list `MemTable` and reference-counted `SSTable` levels, unaffected by concurrent writes, flushes, or compactions.
   - `InspectDir(dir)` performs read-only, lock-free offline verification of `MANIFEST` integrity, per-SSTable block CRCs, orphaned `.sst`/`.tmp` artifacts, and WAL record/torn-tail health.
   - `Engine.HTTPHandler()` returns a standalone `net/http` handler serving `GET /get`, `PUT|POST /put`, `DELETE /delete`, `GET /scan`, `POST /flush`, `POST /compact`, and `GET /stats` (`ErrKeyNotFound` -> `404`, `ErrPayloadTooLarge` -> `413`).

## Quick Start

```go
package main

import (
	"fmt"
	"log"

	"github.com/ericsonweah/rawgo/primitives/lsm"
)

func main() {
	eng, err := lsm.Open(lsm.Options{
		Dir:                "./data/orders-lsm",
		SyncMode:           lsm.SyncBatch,
		MaxKeyBytes:        4096,
		MaxValueBytes:      1 << 20,
		BlockCacheCapacity: 512,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer eng.Close()

	_ = eng.Put([]byte("order:2026:0001"), []byte(`{"status":"created"}`))
	snap := eng.NewSnapshot()
	defer snap.Close()

	_ = eng.Put([]byte("order:2026:0001"), []byte(`{"status":"settled"}`))

	oldVal, _, _ := snap.Get([]byte("order:2026:0001"))
	curVal, _, _ := eng.Get([]byte("order:2026:0001"))
	fmt.Printf("snapshot=%s current=%s\n", oldVal, curVal)
}
```

## Non-Goals & Operational Boundaries

- **Single-Node Embedded Engine**: `primitives/lsm` is a local single-writer, multi-reader embedded storage engine; distributed consensus (Raft/Paxos) and multi-node replication belong in higher-level orchestration primitives.
- **No SQL / Secondary Query Planner**: Keys are ordered uninterpreted byte slices (`[]byte`); relational schemas, SQL parsing, and secondary index maintenance live above the key-value primitive layer.
- **No Cross-Key Interactive Transactions**: `WriteBatch` provides atomic, sequenced multi-key writes and `Snapshot` provides point-in-time consistent reads, without distributed 2PC or pessimistic row-locking managers.
