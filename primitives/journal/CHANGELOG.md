# Changelog — `github.com/ericsonweah/rawgo/primitives/journal`

## `v0.1.0` — Initial Release

### Added
- Standalone, zero-dependency segmented binary journal primitive (`github.com/ericsonweah/rawgo/primitives/journal`) using `FormatVersion = 1` (`"RGOJNL01"` segments, `"RGRC"`/`"ENDR"` dual-CRC32 record frames, `"RGOIDX01"` derived offset indexes, SHA-256 `MANIFEST` and `checkpoints.json`).
- Explicit watermarks (`FirstSeq`, `AcceptedSeq`, `VisibleSeq`, `DurableSeq`, `NextSeq`) and three durability policies (`DurabilitySyncEveryAppend`, `DurabilitySyncBatch`, `DurabilitySyncOnDemand`).
- Single `Append`, `AppendBytes`, and atomic multi-record `AppendBatch` with group-commit coalescing and bounded write admission (`AdmissionBlockWithContext`, `AdmissionRejectImmediate`, `MaxPendingWrites`, `MaxPendingBytes`, `MaxTotalBytes`).
- Uncertainty contract (`*UncertainCommitError` wrapping `ErrUncertainCommit`) distinguishing pre-write cancellation from ambiguous in-flight disk commit/sync failures, plus fail-closed `ErrJournalUnhealthy` state.
- Point lookup (`Get`), ordered range reads with truncation gap metadata (`ReadRange`, `ReadRangeWithOptions`), callback streaming (`Replay`, `ReplayWithOptions`), stateful pinned `Reader` (`OpenReader` with `Next`, `Seek`, and `OpenPayloadReader` returning `io.ReadCloser`), and live tail `Follower` (`Follow`).
- Durable consumer checkpoints (`SaveCheckpoint`, `LoadCheckpoint`, `ListCheckpoints`, `DeleteCheckpoint`) and crash-safe segment retention (`ApplyRetention`, `CompactBefore`) respecting active reader pins and optional consumer checkpoint floors.
- Deterministic startup recovery, read-only offline verification (`Verify`), explicit tail repair (`RepairUncommittedTail`), and explicit destructive truncation (`TruncateAfter`).


## `v0.2.0` (2026-11-16)

### Added
- `IndexedSegmentReader` (`pread_merkle_and_compaction.go`): lock-free concurrent `os.File.ReadAt` (`pread`) segment reader with sparse `(Seq -> Offset)` binary search (`18.47 µs/op`).
- `SealSegmentMerkle`, `VerifyRecordInclusionProof`, and `VerifySegmentMerkleChain`: RFC 9162 SHA-256 Merkle sealing and inclusion proof verification (`2.49 ms/op` per 1,000 records).
- `CompactKeyedRecords`: keyed log compaction retaining latest live versions and dropping expired tombstones.
