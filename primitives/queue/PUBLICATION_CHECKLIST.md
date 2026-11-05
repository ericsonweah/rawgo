# Publication Checklist — `rawgo.local/primitives/queue` (`v0.2.0` Local Release Candidate)

## 1. Non-Negotiable Architecture & Dependency Verification
- [x] **100% Zero Third-Party Dependencies**: Uses only the Go standard library (`bufio`, `bytes`, `context`, `crypto/rand`, `encoding/binary`, `encoding/hex`, `encoding/json`, `errors`, `fmt`, `hash/crc32`, `io`, `math`, `os`, `path/filepath`, `sort`, `strconv`, `strings`, `sync`, `sync/atomic`, `syscall`, `time`).
- [x] **Complete Standalone Independence**: Builds, vets, and tests in complete isolation (`GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`) with zero imports of sibling RawGo primitives or MVC.
- [x] **External Consumer Rehearsal**: Verified in a fresh external Go module outside the repository importing only `rawgo.local/primitives/queue` via a local `replace` directive pointing to a clean staged candidate copy.
- [x] **Domain Neutrality**: Contains zero references to Forge, WordPress, RawPress, or hosting-specific domain models; verified across ordinary background jobs (`ExampleNew_ordinaryBackgroundWorkflow`), DNS external-effect fencing (`ExampleBeginExternalEffect`), non-Forge MVC catalog CSV imports (`TestMVCNonForgeDataImportAndReportWorkflow`), and Forge release orchestration.

## 2. Storage Contract & Operational Verification
- [x] **Incremental WAL & Snapshot Format (`WALFormatVersion = 1`)**: CRC32-verified NDJSON frames (`"snapshot"`, `"upsert"`, `"purge"`) with single-writer `syscall.Flock` (`ErrStorageLocked`).
- [x] **Boundary 3A — Ambiguous Post-Write Sync Failure (`ErrStorageSyncAmbiguous`)**: Verified by `TestWALAmbiguousSyncFailureFailClosedAndFreshProcessReplay` (`operational_contracts_test.go`): when a complete frame reaches disk before `Sync()` fails without truncating the written bytes, the mutating API returns `ErrStorageSyncAmbiguous`, dependent external side effects do not execute, the faulted `Queue` instance fails closed on subsequent mutations and skips `Shutdown` compaction, and reopening in a fresh `Queue` instance replays the written frame with original `ID`/`Seq` and transitions interrupted `EffectInFlight` jobs to `StatusUncertain` for reconciliation.
- [x] **Boundary 3B — Compaction & `MaxWALRecordBytes` Compatibility (`ErrRecordTooLarge`)**: Verified by `TestWALCompactionAndMaxRecordBytesCompatibility` (`operational_contracts_test.go`): oversized single records are rejected before write with `ErrRecordTooLarge`, and when multiple accepted `"upsert"` frames exceed `MaxWALRecordBytes` as a combined `"snapshot"`, `CompactStorage()` returns `ErrRecordTooLarge` while preserving the valid multi-line WAL on disk so `New()` reopens cleanly under the same `MaxWALRecordBytes` limit.
- [x] **Real Subprocess `SIGKILL` Recovery (`darwin/amd64` & `linux/amd64`)**: Verified across all 3 external-effect interruption points (`TestRealSubprocessSIGKILLCrashRecoveryAcrossThreeInterruptionPoints`) and all 4 compaction interruption points (`TestWALCompactionCrashPointsAndReopen`).
- [x] **Clean Candidate Tree**: Verified free of `.wal`, `.lock`, `.tmp`, or test dump artifacts.

## 3. Unresolved Public Metadata (Explicitly Held Pending Owner Decision)
- **Public Module Path**: Currently `rawgo.local/primitives/queue` for local offline resolution (`GOWORK=off`). A public vanity/VCS module path (e.g., `github.com/<owner>/rawgo-queue`) requires owner authorization.
- **License & Remote Tagging**: No license file, git tag (`v0.2.0`), or remote push is performed without explicit user instruction.
