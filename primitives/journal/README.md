# `rawgo-journal` (`github.com/ericsonweah/rawgo/primitives/journal`)

**Version**: `v0.1.0`  
**Module Path**: `github.com/ericsonweah/rawgo/primitives/journal`  
**Dependencies**: Zero third-party packages; zero RawGo sibling imports (`go 1.27` standard library only).

`rawgo-journal` is RawGo's standalone, segmented, binary append-and-replay durable record log. It provides ordered sequence assignment, explicit durability policies, atomic multi-record batches, derived sparse/dense offset indexing, concurrent point/range/replay/streaming reads, live tail following, durable consumer checkpoints, crash-safe segment retention, and deterministic recovery and repair tooling.

---

## 1. Why a Standalone Journal Primitive Exists

An audit of RawGo's existing persistence mechanisms established that prior write-ahead and state logs were domain-coupled or volatile:

- **[`primitives/queue`](../queue/queue.go)**: Contains a private NDJSON write-ahead log (`walRecord` with `op: "upsert"|"purge"|"snapshot"`) coupled to `queue.Job` state transitions and full-queue compaction snapshots. Per RawGo's zero-inter-primitive dependency rule, **`primitives/queue` does not import `primitives/journal`**.
- **[`primitives/store`](../store/store.go)**: Uses a table-map WAL + full `snapshot.json` rewrite on every transaction and lacks multi-segment retention or multi-consumer cursor checkpoints.
- **[`primitives/payment`](../payment/models_state_and_store.go)**: Its `FileJournalStore` rewrites a full JSON state snapshot via `.tmp` rename on every mutation rather than an append-only log.
- **[`primitives/event`](../event/event.go), [`primitives/sdspa`](../sdspa/sse.go), and [`primitives/realtime`](../realtime/realtime.go)**: Maintain volatile in-memory ring buffers (`128`–`256` events) that lose replay history on process restart.

`rawgo-journal` provides the reusable storage contract shared by **event-sourced domain projections**, **transactional outbox streams**, **compliance/audit logs**, and **resumable stream processors** without requiring MVC or coupling to `rawgo-queue`.

---

## 2. Core Concepts & Watermarks

Every record committed to a `Journal` receives a strictly monotonically increasing `uint64` sequence number starting at `1`. Sequence numbers are contiguous (`N, N+1, N+2, ...`) across records and segments; gaps at the head of the journal occur only when older sealed segments are reclaimed via `ApplyRetention` or `CompactBefore`.

`Journal.Watermarks()` exposes the exact boundaries at any moment:

| Watermark | Meaning |
|---|---|
| `FirstSeq` | Lowest sequence number currently retained on disk (`0` when empty). |
| `AcceptedSeq` | Highest sequence number written into the active segment file descriptor. |
| `VisibleSeq` | Highest sequence number visible to default readers (`Get`, `ReadRange`, `Replay`, `OpenReader`, `Follow`). |
| `DurableSeq` | Highest sequence number flushed to non-volatile media via `file.Sync()`. |
| `NextSeq` | Next sequence number that will be assigned (`AcceptedSeq + 1`). |

---

## 3. Durability Policies

| Policy | `Append` / `AppendBatch` Behavior | `Sync(ctx)` Behavior | `Close()` / `Shutdown(ctx)` Behavior |
|---|---|---|---|
| `DurabilitySyncEveryAppend` *(Default)* | Writes framed record(s) and completes `file.Sync()` before returning (`Durable=true`, `AcceptedSeq == VisibleSeq == DurableSeq`). Concurrent callers arriving while a sync is in flight are coalesced into the next group-commit batch without weakening per-call durability. | Flushes active segment, index, and `MANIFEST`, returning `DurableSeq`. | Drains in-flight writes, syncs active segment/index/`MANIFEST`, closes handles, and releases `journal.lock`. |
| `DurabilitySyncBatch` | Coalesces concurrent appends across a bounded window (`BatchSyncMaxDelay`, `BatchSyncMaxRecords`, `BatchSyncMaxBytes`) and performs a single `file.Sync()` before returning `Durable=true` to all callers in the batch. | Immediately syncs active segment and `MANIFEST`. | Drains in-flight writes, syncs active segment/index/`MANIFEST`, and releases `journal.lock`. |
| `DurabilitySyncOnDemand` *(Deliberate weaker policy)* | Writes framed record(s) to the OS file buffer and returns immediately with `Durable=false` (`AcceptedSeq == VisibleSeq > DurableSeq`). Survives process crash if the OS flushes dirty pages, but may be lost on OS kernel panic or power loss prior to `Sync`. | Explicitly executes `file.Sync()`, advancing `DurableSeq = AcceptedSeq`. | Executes `file.Sync()`, advancing `DurableSeq = AcceptedSeq` before closing. |

> **Important**: Journal durability guarantees only that bytes have been persisted to the local journal storage and synced via the OS filesystem. It does **not** imply consumer processing acknowledgement, queue delivery completion, external database transaction commit, or exactly-once side-effect execution.

---

## 4. Cancellation & Uncertain Commit Outcomes

When a caller's `context.Context` expires or an I/O fault occurs:

1. **Before write admission / disk write**: `Append` or `AppendBatch` returns `ctx.Err()` (or the pre-write validation/capacity error). `errors.Is(err, ErrUncertainCommit)` is `false`, and the entry is guaranteed **not** to have been written.
2. **During or after disk write / sync**: Once sequence numbers have been assigned and bytes may have entered the segment file descriptor, a context timeout or ambiguous `Sync()` error **cannot** assume a clean rollback. The call returns `*UncertainCommitError` (matching `errors.Is(err, ErrUncertainCommit)` and `errors.As(err, &uce)`), exposing `FirstSeq..LastSeq`, `SegmentID`, and `Offset`.
3. **Fail-Closed Writer**: If an ambiguous write/sync failure cannot be cleanly rolled back via file truncation, the writer transitions to `Unhealthy = true` and rejects subsequent writes with `ErrJournalUnhealthy` until closed and reopened via `Open` (which runs deterministic disk recovery).
4. **Safe Retry Guidance**: Producers retrying after `ErrUncertainCommit` should attach a stable application idempotency key in `Entry.Key` or `Entry.Headers` and either inspect `Watermarks()` / `Get(seq)` after reopen or let downstream consumers deduplicate by `Record.Key`.

---

## 5. Quickstart Example

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/journal"
)

func main() {
	dir, _ := os.MkdirTemp("", "rawgo-journal-*")
	defer os.RemoveAll(dir)

	ctx := context.Background()
	j, err := journal.Open(dir, journal.Options{
		DurabilityPolicy: journal.DurabilitySyncEveryAppend,
	})
	if err != nil {
		panic(err)
	}
	defer j.Close()

	// Single durable append
	res, err := j.Append(ctx, journal.Entry{
		Kind:    "order.created",
		Key:     []byte("ord-1001"),
		Headers: map[string]string{"tenant": "acme"},
		Payload: []byte(`{"id":"ord-1001","total_cents":4500}`),
	})
	if err != nil {
		panic(err)
	}

	// Atomic multi-record batch append
	batchRes, err := j.AppendBatch(ctx, []journal.Entry{
		{Kind: "ledger.debit", Key: []byte("ord-1001-dr"), Payload: []byte("-4500")},
		{Kind: "ledger.credit", Key: []byte("ord-1001-cr"), Payload: []byte("+4500")},
	})
	if err != nil {
		panic(err)
	}

	// Replay from sequence 1 and persist a consumer checkpoint
	_, err = j.Replay(ctx, 1, func(r journal.Record) error {
		fmt.Printf("seq=%d kind=%s key=%s durable=%v\n", r.Seq, r.Kind, string(r.Key), r.Durable)
		_, err := j.SaveCheckpoint(ctx, "accounting-projector", r.Seq, nil)
		return err
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("first_append=%d batch=%d..%d durable_seq=%d\n",
		res.Seq, batchRes.FirstSeq, batchRes.LastSeq, j.DurableSeq())
}
```

---

## 6. Recovery, Verification, Repair & Backup Guidance

### Startup Recovery vs. Interior Corruption
- **Uncommitted Incomplete Tail**: If a process crash or power loss leaves a torn frame header, torn frame body, or incomplete multi-record `AppendBatch` at the **end of the active segment** (beyond `MANIFEST.DurableSeq`), `Open` truncates the uncommitted tail back to the last complete record/batch boundary, rebuilds the segment's `.idx` file, and records the action in `Stats().LastRecovery`.
- **Strict Tail Mode**: Setting `Options{StrictRejectIncompleteTail: true}` causes `Open` to fail with `ErrIncompleteTail` without modifying the segment file so an operator can inspect it with `Verify(dir)` and explicitly invoke `RepairUncommittedTail(dir)`.
- **Committed / Interior Corruption**: Any CRC mismatch, invalid magic, sequence gap, incomplete batch in a sealed segment or segment interior, or truncation below `MANIFEST.DurableSeq` fails closed with `*CorruptionError` wrapping `ErrCorruptJournal`.
- **Explicit Destructive Repair**: If hardware or media failure permanently corrupts records after `targetSeq`, an operator can invoke `TruncateAfter(dir, targetSeq)` to salvage valid records `<= targetSeq` and discard all subsequent records/segments.

### Consistent Backup & Restore
1. While the journal is open (or after `ShutdownAdmission()` / `Sync(ctx)`), copy `MANIFEST`, `checkpoints.json`, and all `segments/seg-*.jnl` files (in order from oldest sealed segments to the active segment).
2. Derived `segments/seg-*.idx` files are optional in backups; `Open(dir)` automatically rebuilds any missing or stale `.idx` files from the `.jnl` segments.
3. Verify any restored backup before starting writers by running `journal.Verify(restoreDir)`.

---

## 7. Isolated Verification Commands

```bash
cd primitives/journal
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go build ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -fuzz=FuzzFrameDecoderAndRecovery -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -fuzz=FuzzHeadersCodec -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```


## v0.2.0 Capabilities

- **Lock-Free `pread` Segment Reader (`IndexedSegmentReader`)**: Concurrent `os.File.ReadAt` (`pread`) reads with sparse `(Seq -> Offset)` binary search (`18.47 µs/op`).
- **RFC 9162 SHA-256 Merkle Sealing (`SealSegmentMerkle`, `VerifyRecordInclusionProof`, `VerifySegmentMerkleChain`)**: Cryptographic segment inclusion and hash-chain verification (`2.49 ms/op` per 1,000 records).
- **Keyed Log Compaction (`CompactKeyedRecords`)**: Retains latest live versions and drops expired tombstones.
