# `rawgo-journal` Security & Operational Safety Policy

## 1. Threat Model & Integrity Guarantees

`rawgo-journal` is designed to protect application data against accidental storage corruption, short writes, OS/process crashes, unbounded memory exhaustion from malformed inputs, concurrent writer races, and accidental secret leakage in telemetry.

### Integrity Checks vs. Tamper Resistance
- **Segment & Frame CRC32 (`hash/crc32.ChecksumIEEE`)**: Every segment header (`32B`), record frame header (`56B`), record frame body+trailer, and derived index entry (`24B`) is protected by an IEEE CRC32 checksum.
- **Metadata SHA-256 (`crypto/sha256`)**: `MANIFEST` and `checkpoints.json` envelopes include a SHA-256 digest over their canonical JSON contents.
- **Non-Cryptographic Framing Notice**: Neither IEEE CRC32 nor an unkeyed SHA-256 digest provides cryptographic tamper resistance against an adversary with write access to the underlying filesystem. Applications requiring confidentiality or authenticated tamper resistance on untrusted storage media should encrypt/authenticate record `Payload` bytes (for example via `rawgo-security` AES-GCM or HMAC) before calling `Append`.

---

## 2. Memory & Resource Bounding

1. **Pre-Allocation Header Validation**:
   - `parseAndValidateFrameHeader` verifies the `56`-byte frame header magic (`"RGRC"`), format version (`1`), and `HeaderCRC32` **before** inspecting length fields.
   - `KindLen`, `KeyLen`, `HeadersLen`, and `PayloadLen` are checked against `MaxKindBytes`, `MaxKeyBytes`, `MaxHeadersBytes`, and `MaxRecordBytes` prior to allocating any slice for the frame body. A corrupted or fuzz-mutated length field cannot trigger unbounded heap allocations.
2. **Bounded Write Admission**:
   - Concurrent callers are bounded by `MaxPendingWrites` (default `256`) and `MaxPendingBytes` (default `32 MiB`) under `AdmissionBlockWithContext` or `AdmissionRejectImmediate`.
3. **Bounded Segment File Descriptors**:
   - Sealed segment read handles are cached in a reference-counted LRU pool (`MaxOpenSegmentFiles`, default `16`) using `os.File.ReadAt` (`pread`), preventing file descriptor exhaustion across large multi-segment journals.
4. **Zero Implicit Background Goroutines**:
   - Importing `github.com/ericsonweah/rawgo/primitives/journal` opens no files, starts no goroutines, and creates no global application state. `Open(dir)` starts zero background goroutines unless `Options.AutoSyncInterval > 0` is explicitly configured.

---

## 3. Filesystem Permissions & Path Hygiene

- Journal directories (`<dir>` and `<dir>/segments`) are created with `0700` permissions.
- Segment files (`seg-*.jnl`), derived index files (`seg-*.idx`), `MANIFEST`, `checkpoints.json`, and `journal.lock` are created with `0600` permissions.
- Consumer checkpoint identifiers (`consumerID`) are strictly validated (`1..128` ASCII alphanumeric/`-`/`_`/`.`/`:` characters; path traversal sequences `..`, slashes, whitespace, and control bytes are rejected with `ErrInvalidArgument`).

---

## 4. Diagnostic Redaction by Default

- `JournalStats`, `Watermarks`, `RecoveryReport`, `VerificationReport`, `RepairReport`, and `JournalEvent` emitted to `ObserverFunc` never include `Entry.Payload`, `Entry.Key`, or `Entry.Headers` values.
