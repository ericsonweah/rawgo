# `rawgo-journal` Architecture & Storage Format Specification (`v1`)

## 1. Codebase Persistence Audit & Extraction Rationale

Before creating `github.com/ericsonweah/rawgo/primitives/journal`, all existing persistence and replay mechanisms across RawGo were audited:

1. **[`primitives/queue/queue.go`](../queue/queue.go)** (`walRecord` NDJSON log):
   - **What works**: Advisory file locking (`syscall.Flock`), append-only NDJSON mutation log (`upsert`, `purge`, `snapshot`), atomic snapshot compaction via `.tmp` rename, and startup replay.
   - **Why it cannot serve as a general journal**: Every record serializes a full `queue.Job` struct; compaction rewrites the entire active job map into a single file; there are no monotonically sequenced opaque records, no segmented retention, no derived offset indexes, and no multi-consumer checkpoints.
   - **Boundary preservation**: `primitives/queue` remains 100% self-contained and does **not** import `primitives/journal`.
2. **[`primitives/store/store.go`](../store/store.go)** (`store.wal` + `snapshot.json`):
   - **What works**: Per-line CRC32 framing and transactional table mutations.
   - **Limitations found**: Rewrites the entire `snapshot.json` database on every committed transaction (`persistSnapshotLocked`); lacks `Flock` writer ownership; and on WAL replay (lines 337–344) breaks out of the loop on any checksum mismatch without distinguishing an uncommitted tail from interior corruption.
3. **[`primitives/payment/models_state_and_store.go`](../payment/models_state_and_store.go)** (`FileJournalStore`):
   - **Limitations found**: Despite the name, `FileJournalStore.persistLocked` rewrites the entire in-memory JSON snapshot on every call rather than appending framed records.
4. **[`primitives/event/event.go`](../event/event.go), [`primitives/sdspa/sse.go`](../sdspa/sse.go), [`primitives/realtime/realtime.go`](../realtime/realtime.go)**:
   - **Limitations found**: Use bounded in-memory ring buffers (`128`–`256` entries); all replay history is lost on process restart.

### Concrete Shared Storage Contract
`rawgo-journal` provides a single-writer, multi-reader segmented binary log (`FormatVersion = 1`) with:
- Opaque payload bytes + structured envelope metadata (`Seq`, `Timestamp`, `Kind`, `Key`, `Headers`, `BatchID`, `BatchIndex`, `BatchSize`, `CRC`).
- Separation of `AcceptedSeq`, `VisibleSeq`, and `DurableSeq`.
- Atomic multi-record batches (`AppendBatch`) that never expose partial batches on recovery.
- Independent consumer checkpoints (`SaveCheckpoint` / `LoadCheckpoint`) decoupled from segment deletion (`ApplyRetention` / `CompactBefore`).

---

## 2. On-Disk Directory Layout

```text
<journal-dir>/
├── journal.lock                  # Single-writer advisory lock (syscall.Flock LOCK_EX|LOCK_NB)
├── MANIFEST                      # Atomic JSON + SHA-256 manifest of retained segments & DurableSeq
├── checkpoints.json              # Atomic JSON + SHA-256 store of named consumer checkpoints
└── segments/
    ├── seg-00000000000000000001.jnl   # Binary record segment 1
    ├── seg-00000000000000000001.idx   # Derived binary offset index for segment 1
    ├── seg-00000000000000000002.jnl   # Binary record segment 2 (active)
    └── seg-00000000000000000002.idx   # Derived binary offset index for segment 2
```

All directories are created with mode `0700` and all files with mode `0600`.

---

## 3. Binary Wire Format (`FormatVersion = 1`)

All multi-byte integers are encoded in **Big-Endian** byte order. Checksums use IEEE CRC32 (`hash/crc32.ChecksumIEEE`).

### 3.1 Segment Header (`32` bytes at offset `0` of every `.jnl` file)

| Byte Offset | Size | Field | Description |
|---|---|---|---|
| `0..8` | `8B` | `Magic` | ASCII `"RGOJNL01"` |
| `8..10` | `2B` | `Version` | `uint16(1)` (`FormatVersion`) |
| `10..12` | `2B` | `Flags` | Reserved (`uint16(0)`) |
| `12..20` | `8B` | `SegmentID` | `uint64` matching filename `seg-%020d.jnl` |
| `20..28` | `8B` | `BaseSeq` | `uint64` sequence number of the first record in this segment |
| `28..32` | `4B` | `HeaderCRC32` | IEEE CRC32 over bytes `0..28` |

### 3.2 Record Frame (`56B` Header + Variable Body + `8B` Trailer)

**Frame Header (`56` bytes)**:

| Byte Offset | Size | Field | Description |
|---|---|---|---|
| `0..4` | `4B` | `Magic` | ASCII `"RGRC"` |
| `4..5` | `1B` | `Version` | `uint8(1)` |
| `5..6` | `1B` | `Flags` | Bit `0`: `flagBatchMember`; Bit `1`: `flagBatchLast` |
| `6..8` | `2B` | `KindLen` | `uint16` byte length of UTF-8 `Kind` |
| `8..16` | `8B` | `Seq` | `uint64` monotonic record sequence number (`>= 1`) |
| `16..24` | `8B` | `TimestampNano` | `uint64` UTC Unix nanoseconds |
| `24..32` | `8B` | `BatchID` | `uint64` batch identifier (`0` for single `Append`) |
| `32..36` | `4B` | `BatchIndex` | `uint32` `0`-based index within batch |
| `36..40` | `4B` | `BatchCount` | `uint32` total records in batch (`1` for single `Append`) |
| `40..44` | `4B` | `KeyLen` | `uint32` byte length of `Key` |
| `44..48` | `4B` | `HeadersLen` | `uint32` byte length of deterministic encoded `Headers` |
| `48..52` | `4B` | `PayloadLen` | `uint32` byte length of `Payload` |
| `52..56` | `4B` | `HeaderCRC32` | IEEE CRC32 over bytes `0..52` |

> **Pre-Allocation Defense**: `parseAndValidateFrameHeader` verifies `Magic`, `Version`, and `HeaderCRC32`, and then validates `KindLen <= MaxKindBytes`, `KeyLen <= MaxKeyBytes`, `HeadersLen <= MaxHeadersBytes`, and `PayloadLen <= MaxRecordBytes` **before** allocating any buffer for the record body. A corrupted length field can never trigger an out-of-memory allocation.

**Frame Body (`KindLen + KeyLen + HeadersLen + PayloadLen` bytes)**:
- `Kind` (`KindLen` bytes, valid UTF-8).
- `Key` (`KeyLen` bytes).
- `Headers` (`HeadersLen` bytes): `uint16(count)` followed by sorted `[uint16(kLen), kBytes, uint16(vLen), vBytes]...`.
- `Payload` (`PayloadLen` bytes, opaque application data).

**Frame Trailer (`8` bytes)**:
- `0..4`: `RecordCRC32` (`uint32` IEEE CRC32 over the `56B` Frame Header + entire Frame Body).
- `4..8`: Trailer magic ASCII `"ENDR"`.

### 3.3 Derived Segment Index (`seg-%020d.idx`)

- **Index Header (`24` bytes)**: Magic `"RGOIDX01"` (`8B`) + `Version` (`2B`) + `Flags` (`2B`) + `SegmentID` (`8B`) + `HeaderCRC32` (`4B`).
- **Index Entry (`24` bytes per record)**: `Seq` (`8B`) + `Offset` (`8B`) + `Length` (`4B`) + `EntryCRC32` (`4B`).
- Derived `.idx` files accelerate startup validation and random access, and are **rebuilt automatically** if missing, truncated, stale, or corrupted.

---

## 4. Recovery State Machine & Fault Distinction

On `Open(dir)`:
1. Acquires in-process directory lock (`activeJournalDirs`) and non-blocking OS advisory lock (`syscall.Flock(LOCK_EX|LOCK_NB)` on `journal.lock`). If the previous writer process crashed (`SIGKILL`), the OS kernel automatically released the `Flock` even though `journal.lock` remains on disk, so reopening succeeds immediately.
2. Cleans leftover `*.tmp` files from interrupted atomic renames.
3. Validates `MANIFEST` and `checkpoints.json` SHA-256 digests (`ErrCorruptManifest` / `ErrCorruptCheckpoint` on mismatch).
4. Reconciles segment files against `MANIFEST`:
   - Any segment on disk whose ID precedes `MANIFEST.Segments[0].SegmentID` is an **orphan from an interrupted retention cleanup** and is unlinked.
   - Any committed segment listed in `MANIFEST` that is missing on disk fails closed with `ErrCorruptJournal`.
5. Scans every retained segment in ascending ID order:
   - **Sealed segments (`idx < len-1`)**: Every frame and batch must be 100% complete and valid, or recovery fails closed with `*CorruptionError`.
   - **Active segment (`idx == len-1`)**:
     - Any corruption or truncation at or below `MANIFEST.DurableSeq` fails closed (`ErrCorruptJournal`) — acknowledged durable records are **never** silently discarded.
     - Any interior corruption (bad `HeaderCRC32`, bad `RecordCRC32`, bad trailer magic, sequence gap, or interrupted interior batch) fails closed (`ErrCorruptJournal`).
     - A torn frame header, torn frame body, or incomplete atomic `AppendBatch` at **EOF** with `Seq > MANIFEST.DurableSeq` is classified as an **uncommitted incomplete tail**. By default, recovery truncates the active segment to the last complete record/batch boundary, syncs the file, rebuilds its `.idx`, and reconciles `MANIFEST`.

---

## 5. Platform, Filesystem & Hardware Assumptions

- **Supported Platforms**: Unix platforms supporting `syscall.Flock` (`darwin`, `linux`, `freebsd`, `openbsd`, `netbsd`) enforce both in-process and cross-process single-writer ownership. Non-Unix targets enforce in-process single-writer ownership via `activeJournalDirs`.
- **Filesystem Requirements**: Requires a local POSIX-compliant filesystem (`APFS`, `ext4`, `XFS`, `ZFS`) where `os.Rename` within the same directory is atomic and `file.Sync()` issues a storage flush (`fsync` / `F_FULLFSYNC`). Network filesystems (`NFS`, `SMB`) without coherent advisory locking or atomic rename semantics are not supported for concurrent writer exclusivity.
- **Power Loss & Drive Write Caches**: Process crash (`SIGKILL`) and OS kernel failure after `file.Sync()` are covered by software durability. Surviving physical power loss additionally requires storage hardware that honors flush commands (non-volatile write cache or battery-backed controller); consumer drives that ignore flush barriers can lose data acknowledged by the OS kernel.
