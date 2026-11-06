// Package journal provides rawgo-journal: a standalone, 100% zero-dependency,
// segmented append-and-replay durable journal primitive for Go.
//
// # Purpose and Scope
//
// Package journal implements an ordered, binary-framed, CRC32-verified append-only
// record log designed for replayable application events, transactional outbox streams,
// resumable stream/projection processing, and operational audit trails.
//
// It requires only the Go standard library, starts zero background goroutines on
// package import, and enforces single-writer ownership per journal directory across
// both in-process instances and OS processes via kernel advisory file locking.
//
// # Accepted, Visible, and Durable Boundaries
//
// Every appended record is assigned a strictly monotonic 1-based sequence number
// (Seq) and progresses through three explicit watermarks exposed via Journal.Watermarks():
//
//   - AcceptedSeq: The highest sequence number that has passed admission and validation
//     and been written to the active segment file descriptor.
//   - VisibleSeq:  The highest sequence number visible to default readers. Under
//     DurabilitySyncEveryAppend (the safe default) and DurabilitySyncBatch, records
//     become visible only after they are durable (VisibleSeq == DurableSeq). Under
//     DurabilitySyncOnDemand, complete accepted records (or complete atomic batches)
//     are visible in OS page cache while Record.Durable reports whether Seq <= DurableSeq.
//   - DurableSeq:  The highest sequence number confirmed by a successful file.Sync()
//     on the underlying segment file.
//
// # Durability Policies
//
//   - DurabilitySyncEveryAppend (Default): Every Append and AppendBatch flushes and
//     invokes file.Sync() (coalescing concurrent callers via group-commit) before
//     returning success.
//   - DurabilitySyncBatch: Group-commits concurrent appends within a bounded delay or
//     byte/record window and calls file.Sync() before returning to any caller in the batch.
//   - DurabilitySyncOnDemand: Deliberate weaker policy where Append writes to the OS
//     file buffer without waiting for file.Sync(); callers must invoke Sync(ctx),
//     Rotate(ctx), or Close() to advance DurableSeq.
//
// # Cancellation and Uncertain Commit Outcomes
//
// Context cancellation before a write enters the disk commit stage aborts cleanly
// without mutating storage and returns ctx.Err() (errors.Is(err, ErrUncertainCommit) == false).
// If a synchronization error occurs after complete record bytes have reached the
// segment file without a clean truncation rollback, or if a caller's context expires
// while its in-flight disk commit is executing, Append/AppendBatch returns an
// *UncertainCommitError wrapping ErrUncertainCommit. A timeout or sync error after
// bytes reach the file never implies rollback; callers must inspect the journal on
// recovery or deduplicate by application key/idempotency header before retrying.
//
// # Recovery, Integrity, and Explicit Repair
//
// Each segment file begins with a 32-byte magic/version/CRC32 header ("RGOJNL01"),
// and each record frame carries both a 56-byte header protected by HeaderCRC and a
// variable body + 8-byte trailer protected by RecordCRC and end marker ("ENDR").
//
// On Open, recovery distinguishes an incomplete uncommitted tail at EOF of the active
// segment (such as a short write or an interrupted multi-record AppendBatch) from
// corruption of committed or interior records. Interior corruption, sealed-segment
// corruption, bad checksums on complete frames, and sequence gaps fail closed with
// *CorruptionError wrapping ErrCorruptJournal. Destructive truncation after interior
// or committed tail corruption is never performed automatically; operators must invoke
// TruncateAfter explicitly.
package journal
