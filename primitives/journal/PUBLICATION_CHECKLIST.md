# `rawgo-journal` Publication & Release Readiness Checklist (`v0.1.0`)

## 1. Architectural & Dependency Compliance
- [x] **Zero Third-Party Dependencies**: `primitives/journal/go.mod` contains zero `require` and zero `replace` directives (`go list -deps -test ./...` resolves solely to the Go 1.27 standard library and `github.com/ericsonweah/rawgo/primitives/journal`).
- [x] **Zero Inter-Primitive Dependencies**: `primitives/journal` imports no other RawGo primitive, and `primitives/queue` imports nothing from `primitives/journal`.
- [x] **Complete Standalone Isolation**: Builds, vets, tests, runs `-race`, fuzzes, and benchmarks in isolation with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0`.
- [x] **Cross-Platform Compilation**: Verified clean compilation across `GOOS=darwin GOARCH=amd64`, `GOOS=linux GOARCH=amd64`, and `GOOS=windows GOARCH=amd64`.
- [x] **Four-Part Verification Proof**:
  1. Isolated primitive build & test (`primitives/journal`).
  2. Out-of-tree standalone consumer rehearsal in a temporary directory outside the repository.
  3. Concrete non-queue consumer application (`examples/journal-showcase` — event-sourced ledger projection with checkpoints, live follower, and retention gap handling).
  4. MVC integration using the identical public API (`mvc/journal_mvc.go`, `mvc/journal_mvc_test.go`, and `rawgo journal-inspect` CLI).

## 2. Correctness, Recovery & Integrity Verification
- [x] **Watermarks & Durability Policies**: `DurabilitySyncEveryAppend`, `DurabilitySyncBatch`, and `DurabilitySyncOnDemand` verified with `AcceptedSeq`, `VisibleSeq`, and `DurableSeq`.
- [x] **Uncertain Commit Semantics**: Pre-admission cancellation returns `ctx.Err()`; in-flight commit/sync failure returns `*UncertainCommitError` (`ErrUncertainCommit`) and transitions writer to `ErrJournalUnhealthy` until reopened.
- [x] **Uncommitted Tail vs. Committed/Interior Corruption**: Torn frame headers, torn frame bodies, and incomplete multi-record `AppendBatch` tails at EOF are distinguished from interior CRC corruption, sealed-segment corruption, and truncation below `MANIFEST.DurableSeq`.
- [x] **Real Subprocess Crash (`SIGKILL`) & Lock Recovery**: Verified by `TestSingleWriterLockAndSubprocessCrashRecovery` that a leftover `journal.lock` file from a killed process does not block reopening and all durable records are recovered.
- [x] **Reference Model Invariant**: Verified across multi-cycle appends, atomic batches, rotations, compactions, and restarts (`TestReferenceModelInvariantAcrossRotationsRetentionsAndRestarts`).
- [x] **Fuzzing & Race Detection**: `FuzzFrameDecoderAndRecovery`, `FuzzHeadersCodec`, and `go test -race ./...` pass with bounded memory.

## 3. Unresolved Public Release Metadata
- Local module path `github.com/ericsonweah/rawgo/primitives/journal` (`v0.1.0`) is prepared for local verification. Public repository URL, module namespace, and tag publication are deferred until supplied by the user per `AGENTS.md`.
