package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Format constants for rawgo-journal v1 binary segment and index files.
const (
	// FormatVersion is the binary wire and manifest format version supported by this package.
	FormatVersion uint16 = 1

	segmentMagic = "RGOJNL01"
	frameMagic   = "RGRC"
	trailerMagic = "ENDR"
	indexMagic   = "RGOIDX01"

	// SegmentHeaderSize is the fixed byte length of a segment file header.
	SegmentHeaderSize = 32
	// FrameHeaderSize is the fixed byte length of a record frame header.
	FrameHeaderSize = 56
	// FrameTrailerSize is the fixed byte length of a record frame trailer.
	FrameTrailerSize = 8
	// IndexHeaderSize is the fixed byte length of a derived segment index file header.
	IndexHeaderSize = 24
	// IndexEntrySize is the fixed byte length of a single derived index entry.
	IndexEntrySize = 24

	flagBatchMember uint8 = 1 << 0
	flagBatchLast   uint8 = 1 << 1
)

// Default resource and size bounds.
const (
	DefaultMaxRecordBytes      = 4 * 1024 * 1024  // 4 MiB per record payload
	DefaultMaxBatchRecords     = 1024             // max records in one AppendBatch
	DefaultMaxBatchBytes       = 16 * 1024 * 1024 // 16 MiB total framed bytes per AppendBatch
	DefaultMaxKeyBytes         = 4 * 1024         // 4 KiB per Entry.Key
	DefaultMaxKindBytes        = 256              // 256 bytes per Entry.Kind
	DefaultMaxHeadersBytes     = 16 * 1024        // 16 KiB encoded Entry.Headers
	DefaultMaxHeaderCount      = 64               // max key/value pairs in Entry.Headers
	DefaultMaxSegmentBytes     = 16 * 1024 * 1024 // 16 MiB per segment before rotation
	DefaultMaxPendingWrites    = 256              // max concurrent in-flight Append/AppendBatch calls
	DefaultMaxPendingBytes     = 32 * 1024 * 1024 // 32 MiB max concurrent in-flight write bytes
	DefaultMaxOpenSegmentFiles = 16               // max cached read descriptors for sealed segments
)

// Sentinel errors compatible with errors.Is.
var (
	// ErrJournalClosed indicates the Journal has been closed.
	ErrJournalClosed = errors.New("journal: journal is closed")
	// ErrAdmissionClosed indicates ShutdownAdmission or Drain was called and new writes are rejected.
	ErrAdmissionClosed = errors.New("journal: write admission is closed")
	// ErrJournalLocked indicates another writer instance (in-process or OS process) already owns the directory.
	ErrJournalLocked = errors.New("journal: directory is locked by another active journal writer")
	// ErrJournalUnhealthy indicates the writer encountered an ambiguous sync failure or unrecoverable I/O state
	// and has failed closed until reopened and recovered from disk.
	ErrJournalUnhealthy = errors.New("journal: writer is fail-closed after an ambiguous or unrecoverable persistence failure; reopen required")
	// ErrCorruptJournal indicates segment framing, header/record CRC, sequence continuity, or batch integrity failed.
	ErrCorruptJournal = errors.New("journal: corrupt journal storage")
	// ErrCorruptManifest indicates the MANIFEST file failed JSON parsing or SHA-256 checksum verification.
	ErrCorruptManifest = fmt.Errorf("%w: corrupt MANIFEST", ErrCorruptJournal)
	// ErrCorruptCheckpoint indicates the checkpoints file failed JSON parsing or SHA-256 checksum verification.
	ErrCorruptCheckpoint = fmt.Errorf("%w: corrupt checkpoints file", ErrCorruptJournal)
	// ErrIncompleteTail indicates an uncommitted incomplete record or incomplete atomic batch was found at the tail of the active segment.
	ErrIncompleteTail = fmt.Errorf("%w: incomplete uncommitted tail at end of active segment", ErrCorruptJournal)
	// ErrUnsupportedVersion indicates a segment, frame, or manifest declares an unsupported format version.
	ErrUnsupportedVersion = fmt.Errorf("%w: unsupported journal format version", ErrCorruptJournal)
	// ErrRecordTooLarge indicates an entry payload, key, kind, headers, or on-disk frame exceeds configured limits.
	ErrRecordTooLarge = errors.New("journal: record exceeds configured size limit")
	// ErrBatchTooLarge indicates an AppendBatch exceeds MaxBatchRecords or MaxBatchBytes.
	ErrBatchTooLarge = errors.New("journal: batch exceeds configured record count or byte limit")
	// ErrInvalidArgument indicates an invalid configuration, empty batch, unsafe path/identifier, or malformed input.
	ErrInvalidArgument = errors.New("journal: invalid argument")
	// ErrCapacityExceeded indicates MaxPendingWrites or MaxPendingBytes was reached under AdmissionRejectImmediate.
	ErrCapacityExceeded = errors.New("journal: pending write capacity exceeded")
	// ErrStorageLimitReached indicates MaxTotalBytes would be exceeded and no segments can be reclaimed.
	ErrStorageLimitReached = errors.New("journal: maximum total storage bytes reached")
	// ErrRecordNotFound indicates the requested sequence number does not exist in the journal.
	ErrRecordNotFound = errors.New("journal: record sequence not found")
	// ErrCursorOutOfRange indicates a cursor sequence is invalid or outside retained bounds.
	ErrCursorOutOfRange = errors.New("journal: cursor sequence out of range")
	// ErrCursorTruncated indicates the requested cursor sequence precedes FirstSeq because earlier segments were reclaimed by retention.
	ErrCursorTruncated = fmt.Errorf("%w: cursor precedes oldest retained sequence", ErrCursorOutOfRange)
	// ErrSyncFailed indicates a filesystem Sync() operation failed.
	ErrSyncFailed = errors.New("journal: filesystem synchronization failed")
	// ErrUncertainCommit indicates bytes may have reached the underlying segment file before a synchronization
	// error or caller context expiration occurred; the outcome is unresolved and must not be treated as a clean rollback.
	ErrUncertainCommit = errors.New("journal: commit outcome is uncertain; record may have persisted")
)

// CorruptionError describes the exact location and reason for a storage integrity failure.
type CorruptionError struct {
	SegmentID uint64
	Offset    int64
	Seq       uint64
	Reason    string
	Err       error
}

func (e *CorruptionError) Error() string {
	if e == nil {
		return ""
	}
	base := ErrCorruptJournal.Error()
	if e.Err != nil {
		base = e.Err.Error()
	}
	if e.SegmentID > 0 {
		return fmt.Sprintf("%s (segment=%d offset=%d seq=%d): %s", base, e.SegmentID, e.Offset, e.Seq, e.Reason)
	}
	return fmt.Sprintf("%s (offset=%d seq=%d): %s", base, e.Offset, e.Seq, e.Reason)
}

func (e *CorruptionError) Unwrap() error {
	if e == nil || e.Err == nil {
		return ErrCorruptJournal
	}
	return e.Err
}

// UncertainCommitError is returned when an Append or AppendBatch cannot confirm whether records
// that entered the disk write/sync stage are durably committed (for example, when Sync() fails
// after Write() succeeded without clean truncation, or when ctx expires during an in-flight disk sync).
//
// Callers can inspect FirstSeq..LastSeq via errors.As and reconcile on reopen or deduplicate by key.
type UncertainCommitError struct {
	FirstSeq  uint64
	LastSeq   uint64
	SegmentID uint64
	Offset    int64
	Reason    string
	Cause     error
}

func (e *UncertainCommitError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s (seq=%d..%d segment=%d offset=%d): %s: %v",
		ErrUncertainCommit.Error(), e.FirstSeq, e.LastSeq, e.SegmentID, e.Offset, e.Reason, e.Cause)
}

func (e *UncertainCommitError) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return []error{ErrUncertainCommit, e.Cause}
	}
	return []error{ErrUncertainCommit}
}

// DurabilityPolicy controls when appended records are synchronized to non-volatile storage
// and when they become visible to default readers.
type DurabilityPolicy string

const (
	// DurabilitySyncEveryAppend is the safe default policy: every Append and AppendBatch writes
	// to the active segment and completes file.Sync() before returning success. Concurrent writers
	// arriving while a sync is in flight are coalesced without weakening per-call durability.
	DurabilitySyncEveryAppend DurabilityPolicy = "sync_every_append"

	// DurabilitySyncBatch coalesces concurrent Append and AppendBatch calls across a bounded
	// group-commit window (BatchSyncMaxDelay / BatchSyncMaxRecords / BatchSyncMaxBytes) and
	// performs a single file.Sync() before returning success to all callers in the batch.
	DurabilitySyncBatch DurabilityPolicy = "sync_batch"

	// DurabilitySyncOnDemand is a deliberate weaker durability policy: Append and AppendBatch
	// write complete framed records to the OS file descriptor buffer (advancing AcceptedSeq and
	// VisibleSeq) and return immediately with Durable=false. DurableSeq advances only when
	// Sync(ctx), Rotate(ctx), Close(), or an optional AutoSyncInterval tick executes file.Sync().
	DurabilitySyncOnDemand DurabilityPolicy = "sync_on_demand"
)

// AdmissionPolicy controls how Append and AppendBatch behave when MaxPendingWrites or MaxPendingBytes is reached.
type AdmissionPolicy string

const (
	// AdmissionBlockWithContext waits for in-flight write capacity to free up or until ctx is done.
	AdmissionBlockWithContext AdmissionPolicy = "block_with_context"
	// AdmissionRejectImmediate fails immediately with ErrCapacityExceeded when pending limits are full.
	AdmissionRejectImmediate AdmissionPolicy = "reject_immediate"
)

// Position identifies the physical segment and byte range of a record on disk.
type Position struct {
	SegmentID uint64 `json:"segment_id"`
	Offset    int64  `json:"offset"`
	Length    int    `json:"length"`
}

// Entry represents a record to be appended to the Journal.
// The caller retains ownership of Key, Headers, and Payload slices/maps passed to Append or AppendBatch.
type Entry struct {
	Kind    string            `json:"kind,omitempty"`
	Key     []byte            `json:"key,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Payload []byte            `json:"payload"`
}

// Record represents an immutable, sequenced journal entry read from storage.
// Each returned Record owns defensive copies of Key, Headers, and Payload.
type Record struct {
	Seq        uint64            `json:"seq"`
	Position   Position          `json:"position"`
	Timestamp  time.Time         `json:"timestamp"`
	Kind       string            `json:"kind,omitempty"`
	Key        []byte            `json:"key,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Payload    []byte            `json:"payload"`
	BatchID    uint64            `json:"batch_id,omitempty"`
	BatchIndex int               `json:"batch_index,omitempty"`
	BatchSize  int               `json:"batch_size,omitempty"`
	CRC        uint32            `json:"crc"`
	Durable    bool              `json:"durable"`
}

// Clone returns a deep copy of Record.
func (r Record) Clone() Record {
	cp := r
	if len(r.Key) > 0 {
		cp.Key = make([]byte, len(r.Key))
		copy(cp.Key, r.Key)
	}
	if len(r.Headers) > 0 {
		cp.Headers = make(map[string]string, len(r.Headers))
		for k, v := range r.Headers {
			cp.Headers[k] = v
		}
	}
	if len(r.Payload) > 0 {
		cp.Payload = make([]byte, len(r.Payload))
		copy(cp.Payload, r.Payload)
	}
	return cp
}

// Meta returns the metadata header of the Record without its payload slice.
func (r Record) Meta() RecordMeta {
	var keyCopy []byte
	if len(r.Key) > 0 {
		keyCopy = make([]byte, len(r.Key))
		copy(keyCopy, r.Key)
	}
	var hdrCopy map[string]string
	if len(r.Headers) > 0 {
		hdrCopy = make(map[string]string, len(r.Headers))
		for k, v := range r.Headers {
			hdrCopy[k] = v
		}
	}
	return RecordMeta{
		Seq:         r.Seq,
		Position:    r.Position,
		Timestamp:   r.Timestamp,
		Kind:        r.Kind,
		Key:         keyCopy,
		Headers:     hdrCopy,
		PayloadSize: len(r.Payload),
		BatchID:     r.BatchID,
		BatchIndex:  r.BatchIndex,
		BatchSize:   r.BatchSize,
		CRC:         r.CRC,
		Durable:     r.Durable,
	}
}

// RecordMeta describes a Record's envelope metadata when streaming its payload via an io.ReadCloser.
type RecordMeta struct {
	Seq         uint64            `json:"seq"`
	Position    Position          `json:"position"`
	Timestamp   time.Time         `json:"timestamp"`
	Kind        string            `json:"kind,omitempty"`
	Key         []byte            `json:"key,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	PayloadSize int               `json:"payload_size"`
	BatchID     uint64            `json:"batch_id,omitempty"`
	BatchIndex  int               `json:"batch_index,omitempty"`
	BatchSize   int               `json:"batch_size,omitempty"`
	CRC         uint32            `json:"crc"`
	Durable     bool              `json:"durable"`
}

// AppendResult reports the committed sequence, physical position, and durability state of a single Append.
type AppendResult struct {
	Seq        uint64    `json:"seq"`
	Position   Position  `json:"position"`
	Timestamp  time.Time `json:"timestamp"`
	CRC        uint32    `json:"crc"`
	Durable    bool      `json:"durable"`
	DurableSeq uint64    `json:"durable_seq"`
}

// BatchAppendResult reports the committed sequence range and durability state of an atomic AppendBatch.
type BatchAppendResult struct {
	BatchID     uint64 `json:"batch_id"`
	FirstSeq    uint64 `json:"first_seq"`
	LastSeq     uint64 `json:"last_seq"`
	Count       int    `json:"count"`
	SegmentID   uint64 `json:"segment_id"`
	FirstOffset int64  `json:"first_offset"`
	TotalBytes  int    `json:"total_bytes"`
	Durable     bool   `json:"durable"`
	DurableSeq  uint64 `json:"durable_seq"`
}

// Watermarks reports the current sequence boundaries of the Journal.
type Watermarks struct {
	// FirstSeq is the lowest sequence number currently retained in the journal (0 if empty).
	FirstSeq uint64 `json:"first_seq"`
	// AcceptedSeq is the highest sequence number written to the active segment file descriptor.
	AcceptedSeq uint64 `json:"accepted_seq"`
	// VisibleSeq is the highest sequence number visible to default readers.
	VisibleSeq uint64 `json:"visible_seq"`
	// DurableSeq is the highest sequence number flushed to non-volatile storage via file.Sync().
	DurableSeq uint64 `json:"durable_seq"`
	// NextSeq is the next sequence number that will be assigned to an admitted record (AcceptedSeq + 1).
	NextSeq uint64 `json:"next_seq"`
	// ActiveSegmentID is the identifier of the active writable segment file.
	ActiveSegmentID uint64 `json:"active_segment_id"`
}

// ReadOptions customizes read and replay behavior.
type ReadOptions struct {
	// IncludeUnsynced allows reading complete accepted records beyond DurableSeq (up to AcceptedSeq)
	// when operating under DurabilitySyncOnDemand. Each returned Record still sets Record.Durable accurately.
	IncludeUnsynced bool
	// FailOnTruncatedCursor returns ErrCursorTruncated if fromSeq > 0 and fromSeq < FirstSeq.
	FailOnTruncatedCursor bool
	// FilterKind optionally restricts returned/replayed records to those matching FilterKind.
	FilterKind string
}

// ReadWindow contains a slice of ordered Records read from the journal along with cursor/gap metadata.
type ReadWindow struct {
	FromSeq      uint64   `json:"from_seq"`
	FirstSeq     uint64   `json:"first_seq"`
	LastSeq      uint64   `json:"last_seq"`
	VisibleSeq   uint64   `json:"visible_seq"`
	DurableSeq   uint64   `json:"durable_seq"`
	Truncated    bool     `json:"truncated"`
	GapFromSeq   uint64   `json:"gap_from_seq,omitempty"`
	GapToSeq     uint64   `json:"gap_to_seq,omitempty"`
	FutureCursor bool     `json:"future_cursor,omitempty"`
	Records      []Record `json:"records"`
}

// ReplaySummary reports the outcome of a Replay operation.
type ReplaySummary struct {
	FromSeq          uint64 `json:"from_seq"`
	FirstReplayedSeq uint64 `json:"first_replayed_seq,omitempty"`
	LastReplayedSeq  uint64 `json:"last_replayed_seq,omitempty"`
	RecordsReplayed  int    `json:"records_replayed"`
	BytesReplayed    int64  `json:"bytes_replayed"`
	FirstSeq         uint64 `json:"first_seq"`
	VisibleSeq       uint64 `json:"visible_seq"`
	DurableSeq       uint64 `json:"durable_seq"`
	Truncated        bool   `json:"truncated"`
	GapFromSeq       uint64 `json:"gap_from_seq,omitempty"`
	GapToSeq         uint64 `json:"gap_to_seq,omitempty"`
	FutureCursor     bool   `json:"future_cursor,omitempty"`
}

// Checkpoint represents a durable consumer position persisted in the journal's checkpoint store.
// Saving a checkpoint is a consumer-driven cursor operation and does not delete records unless
// ApplyRetention / CompactBefore is called.
type Checkpoint struct {
	ConsumerID string            `json:"consumer_id"`
	Seq        uint64            `json:"seq"`
	UpdatedAt  time.Time         `json:"updated_at"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// Clone returns a deep copy of Checkpoint.
func (c Checkpoint) Clone() Checkpoint {
	cp := c
	if len(c.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(c.Metadata))
		for k, v := range c.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

// RetentionPolicy defines criteria for reclaiming sealed journal segments.
type RetentionPolicy struct {
	// MinRetainedSeq reclaims sealed segments whose LastSeq < MinRetainedSeq.
	MinRetainedSeq uint64
	// MaxAge reclaims sealed segments whose LastTimestamp is older than time.Now().Add(-MaxAge).
	MaxAge time.Duration
	// MaxBytes reclaims oldest sealed segments until total journal size is <= MaxBytes.
	MaxBytes int64
	// MaxSegments reclaims oldest sealed segments until total segment count is <= MaxSegments.
	MaxSegments int
	// RespectActiveCheckpoints prevents reclaiming segments still needed by any saved consumer checkpoint.
	RespectActiveCheckpoints bool
}

// RetentionResult summarizes segments and bytes reclaimed by ApplyRetention or CompactBefore.
type RetentionResult struct {
	SegmentsRemoved  int    `json:"segments_removed"`
	RecordsRemoved   uint64 `json:"records_removed"`
	BytesReclaimed   int64  `json:"bytes_reclaimed"`
	NewFirstSeq      uint64 `json:"new_first_seq"`
	PinnedByReaders  bool   `json:"pinned_by_readers,omitempty"`
	PinnedFloorSeq   uint64 `json:"pinned_floor_seq,omitempty"`
}

// RecoveryReport summarizes the findings and actions taken during journal startup recovery.
type RecoveryReport struct {
	RecoveredSegments       int   `json:"recovered_segments"`
	RecoveredRecords        int   `json:"recovered_records"`
	FirstSeq                uint64 `json:"first_seq"`
	LastSeq                 uint64 `json:"last_seq"`
	DurableSeq              uint64 `json:"durable_seq"`
	IncompleteTailTruncated bool  `json:"incomplete_tail_truncated"`
	TruncatedSegmentID      uint64 `json:"truncated_segment_id,omitempty"`
	TruncatedFromOffset     int64 `json:"truncated_from_offset,omitempty"`
	TruncatedBytes          int64 `json:"truncated_bytes,omitempty"`
	TruncatedFrames         int   `json:"truncated_frames,omitempty"`
	IndexesRebuilt          int   `json:"indexes_rebuilt"`
	ManifestReconciled      bool  `json:"manifest_reconciled"`
	TempFilesCleaned        int   `json:"temp_files_cleaned"`
	OrphanSegmentsRemoved   int   `json:"orphan_segments_removed"`
	RecoveryNanos           int64 `json:"recovery_nanos"`
}

// VerificationReport summarizes a read-only integrity check of a journal directory.
type VerificationReport struct {
	Valid                   bool   `json:"valid"`
	FormatVersion           uint16 `json:"format_version"`
	SegmentsVerified        int    `json:"segments_verified"`
	RecordsVerified         int    `json:"records_verified"`
	TotalBytes              int64  `json:"total_bytes"`
	FirstSeq                uint64 `json:"first_seq"`
	LastSeq                 uint64 `json:"last_seq"`
	ManifestValid           bool   `json:"manifest_valid"`
	CheckpointsVerified     int    `json:"checkpoints_verified"`
	HasIncompleteTail       bool   `json:"has_incomplete_tail,omitempty"`
	IncompleteTailSegmentID uint64 `json:"incomplete_tail_segment_id,omitempty"`
	IncompleteTailOffset    int64  `json:"incomplete_tail_offset,omitempty"`
	IncompleteTailBytes     int64  `json:"incomplete_tail_bytes,omitempty"`
	StaleOrMissingIndexes   int    `json:"stale_or_missing_indexes,omitempty"`
}

// RepairReport summarizes an explicit repair operation (RepairUncommittedTail or TruncateAfter).
type RepairReport struct {
	SegmentID         uint64 `json:"segment_id"`
	TruncatedOffset   int64  `json:"truncated_offset"`
	BytesRemoved      int64  `json:"bytes_removed"`
	RecordsRemoved    int    `json:"records_removed"`
	SegmentsRemoved   int    `json:"segments_removed"`
	NewLastSeq        uint64 `json:"new_last_seq"`
	NewDurableSeq     uint64 `json:"new_durable_seq"`
	IndexesRebuilt    int    `json:"indexes_rebuilt"`
}

// JournalStats exposes operational telemetry without requiring any external observability dependency.
type JournalStats struct {
	FirstSeq             uint64           `json:"first_seq"`
	AcceptedSeq          uint64           `json:"accepted_seq"`
	VisibleSeq           uint64           `json:"visible_seq"`
	DurableSeq           uint64           `json:"durable_seq"`
	ActiveSegmentID      uint64           `json:"active_segment_id"`
	SegmentCount         int              `json:"segment_count"`
	TotalStorageBytes    int64            `json:"total_storage_bytes"`
	ActiveSegmentBytes   int64            `json:"active_segment_bytes"`
	DurabilityPolicy     DurabilityPolicy `json:"durability_policy"`
	RecordsAppended      int64            `json:"records_appended"`
	BatchesAppended      int64            `json:"batches_appended"`
	BytesAppended        int64            `json:"bytes_appended"`
	RecordsRead          int64            `json:"records_read"`
	SyncCalls            int64            `json:"sync_calls"`
	DirSyncCalls         int64            `json:"dir_sync_calls"`
	SyncFailures         int64            `json:"sync_failures"`
	WriteNanos           int64            `json:"write_nanos"`
	SyncNanos            int64            `json:"sync_nanos"`
	GroupCommitBatches   int64            `json:"group_commit_batches"`
	GroupCommitCoalesced int64            `json:"group_commit_coalesced"`
	PendingWrites        int              `json:"pending_writes"`
	PendingBytes         int64            `json:"pending_bytes"`
	ActiveReaders        int              `json:"active_readers"`
	ActiveFollowers      int              `json:"active_followers"`
	CapacityRejections   int64            `json:"capacity_rejections"`
	SegmentsRotated      int64            `json:"segments_rotated"`
	SegmentsReclaimed    int64            `json:"segments_reclaimed"`
	BytesReclaimed       int64            `json:"bytes_reclaimed"`
	CorruptionErrors     int64            `json:"corruption_errors"`
	UncertainCommits     int64            `json:"uncertain_commits"`
	AdmissionClosed      bool             `json:"admission_closed"`
	Unhealthy            bool             `json:"unhealthy"`
	Closed               bool             `json:"closed"`
	LastRecovery         RecoveryReport   `json:"last_recovery"`
}

// JournalEvent represents an operational lifecycle or telemetry event emitted to ObserverFunc.
// Payloads, keys, and sensitive headers are never included in JournalEvent.
type JournalEvent struct {
	Type      string         `json:"type"`
	Timestamp time.Time      `json:"timestamp"`
	Seq       uint64         `json:"seq,omitempty"`
	SegmentID uint64         `json:"segment_id,omitempty"`
	Bytes     int64          `json:"bytes,omitempty"`
	Err       error          `json:"-"`
	ErrorText string         `json:"error,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

// ObserverFunc is an optional callback invoked on journal lifecycle events (open, rotate, sync error, retention, close).
type ObserverFunc func(ev JournalEvent)

// FaultOp identifies a storage operation for deterministic fault injection in tests.
type FaultOp string

const (
	FaultSegmentWrite         FaultOp = "segment_write"
	FaultSegmentShortWrite    FaultOp = "segment_short_write"
	FaultSegmentSync          FaultOp = "segment_sync"
	FaultSegmentSyncAmbiguous FaultOp = "segment_sync_ambiguous"
	FaultSegmentRotateOpen    FaultOp = "segment_rotate_open"
	FaultManifestWrite        FaultOp = "manifest_write"
	FaultManifestSync         FaultOp = "manifest_sync"
	FaultManifestRename       FaultOp = "manifest_rename"
	FaultDirSync              FaultOp = "dir_sync"
	FaultCheckpointWrite      FaultOp = "checkpoint_write"
	FaultCheckpointRename     FaultOp = "checkpoint_rename"
	FaultRetentionDelete      FaultOp = "retention_delete"
)

// FaultInjector allows tests to deterministically simulate I/O errors, short writes, ENOSPC,
// permission failures, and interrupted metadata transitions.
type FaultInjector func(op FaultOp, segmentID uint64, seq uint64) error

// ============================================================================
// Internal Manifest, Checkpoint & Binary Frame Encoding/Decoding
// ============================================================================

type segmentManifestEntry struct {
	SegmentID     uint64    `json:"segment_id"`
	BaseSeq       uint64    `json:"base_seq"`
	LastSeq       uint64    `json:"last_seq"`
	RecordCount   int       `json:"record_count"`
	ByteSize      int64     `json:"byte_size"`
	FirstTimeUTC  time.Time `json:"first_time_utc,omitempty"`
	LastTimeUTC   time.Time `json:"last_time_utc,omitempty"`
	Sealed        bool      `json:"sealed"`
}

type manifestFile struct {
	FormatVersion   uint16                 `json:"format_version"`
	MinRetainedSeq  uint64                 `json:"min_retained_seq"`
	NextSeq         uint64                 `json:"next_seq"`
	DurableSeq      uint64                 `json:"durable_seq"`
	ActiveSegmentID uint64                 `json:"active_segment_id"`
	UpdatedAtUTC    time.Time              `json:"updated_at_utc"`
	Segments        []segmentManifestEntry `json:"segments"`
	SHA256          string                 `json:"sha256"`
}

func computeManifestDigest(m manifestFile) (string, error) {
	m.SHA256 = ""
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

type checkpointFileEnvelope struct {
	FormatVersion uint16                `json:"format_version"`
	UpdatedAtUTC  time.Time             `json:"updated_at_utc"`
	Checkpoints   map[string]Checkpoint `json:"checkpoints"`
	SHA256        string                `json:"sha256"`
}

func computeCheckpointDigest(env checkpointFileEnvelope) (string, error) {
	env.SHA256 = ""
	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func encodeSegmentHeader(segmentID, baseSeq uint64) [SegmentHeaderSize]byte {
	var buf [SegmentHeaderSize]byte
	copy(buf[0:8], segmentMagic)
	binary.BigEndian.PutUint16(buf[8:10], FormatVersion)
	binary.BigEndian.PutUint16(buf[10:12], 0)
	binary.BigEndian.PutUint64(buf[12:20], segmentID)
	binary.BigEndian.PutUint64(buf[20:28], baseSeq)
	crc := crc32.ChecksumIEEE(buf[0:28])
	binary.BigEndian.PutUint32(buf[28:32], crc)
	return buf
}

func decodeSegmentHeader(buf []byte) (version uint16, segmentID uint64, baseSeq uint64, err error) {
	if len(buf) < SegmentHeaderSize {
		return 0, 0, 0, &CorruptionError{
			Offset: 0,
			Reason: fmt.Sprintf("segment file shorter than %d-byte header (%d bytes)", SegmentHeaderSize, len(buf)),
			Err:    ErrCorruptJournal,
		}
	}
	if string(buf[0:8]) != segmentMagic {
		return 0, 0, 0, &CorruptionError{
			Offset: 0,
			Reason: "invalid segment magic header",
			Err:    ErrCorruptJournal,
		}
	}
	version = binary.BigEndian.Uint16(buf[8:10])
	if version != FormatVersion {
		return version, 0, 0, &CorruptionError{
			Offset: 0,
			Reason: fmt.Sprintf("unsupported segment format version %d (supported=%d)", version, FormatVersion),
			Err:    ErrUnsupportedVersion,
		}
	}
	expectedCRC := binary.BigEndian.Uint32(buf[28:32])
	actualCRC := crc32.ChecksumIEEE(buf[0:28])
	if actualCRC != expectedCRC {
		return version, 0, 0, &CorruptionError{
			Offset: 0,
			Reason: fmt.Sprintf("segment header CRC32 mismatch (got %08x, want %08x)", actualCRC, expectedCRC),
			Err:    ErrCorruptJournal,
		}
	}
	segmentID = binary.BigEndian.Uint64(buf[12:20])
	baseSeq = binary.BigEndian.Uint64(buf[20:28])
	return version, segmentID, baseSeq, nil
}

func encodeIndexHeader(segmentID uint64) [IndexHeaderSize]byte {
	var buf [IndexHeaderSize]byte
	copy(buf[0:8], indexMagic)
	binary.BigEndian.PutUint16(buf[8:10], FormatVersion)
	binary.BigEndian.PutUint16(buf[10:12], 0)
	binary.BigEndian.PutUint64(buf[12:20], segmentID)
	crc := crc32.ChecksumIEEE(buf[0:20])
	binary.BigEndian.PutUint32(buf[20:24], crc)
	return buf
}

func decodeIndexHeader(buf []byte, expectedSegmentID uint64) error {
	if len(buf) < IndexHeaderSize {
		return errors.New("index header truncated")
	}
	if string(buf[0:8]) != indexMagic {
		return errors.New("invalid index magic")
	}
	ver := binary.BigEndian.Uint16(buf[8:10])
	if ver != FormatVersion {
		return errors.New("unsupported index version")
	}
	segID := binary.BigEndian.Uint64(buf[12:20])
	if segID != expectedSegmentID {
		return errors.New("index segment ID mismatch")
	}
	if crc32.ChecksumIEEE(buf[0:20]) != binary.BigEndian.Uint32(buf[20:24]) {
		return errors.New("index header CRC mismatch")
	}
	return nil
}

type indexEntry struct {
	seq    uint64
	offset int64
	length int
}

func encodeIndexEntry(e indexEntry) [IndexEntrySize]byte {
	var buf [IndexEntrySize]byte
	binary.BigEndian.PutUint64(buf[0:8], e.seq)
	binary.BigEndian.PutUint64(buf[8:16], uint64(e.offset))
	binary.BigEndian.PutUint32(buf[16:20], uint32(e.length))
	crc := crc32.ChecksumIEEE(buf[0:20])
	binary.BigEndian.PutUint32(buf[20:24], crc)
	return buf
}

func decodeIndexEntry(buf []byte) (indexEntry, error) {
	if len(buf) < IndexEntrySize {
		return indexEntry{}, io.ErrUnexpectedEOF
	}
	if crc32.ChecksumIEEE(buf[0:20]) != binary.BigEndian.Uint32(buf[20:24]) {
		return indexEntry{}, errors.New("index entry CRC mismatch")
	}
	return indexEntry{
		seq:    binary.BigEndian.Uint64(buf[0:8]),
		offset: int64(binary.BigEndian.Uint64(buf[8:16])),
		length: int(binary.BigEndian.Uint32(buf[16:20])),
	}, nil
}

func encodeHeaders(headers map[string]string, maxCount, maxBytes int) ([]byte, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	if len(headers) > maxCount {
		return nil, fmt.Errorf("%w: entry has %d headers (max %d)", ErrRecordTooLarge, len(headers), maxCount)
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		if k == "" {
			return nil, fmt.Errorf("%w: header key cannot be empty", ErrInvalidArgument)
		}
		if !utf8.ValidString(k) || !utf8.ValidString(headers[k]) {
			return nil, fmt.Errorf("%w: header keys and values must be valid UTF-8", ErrInvalidArgument)
		}
		if len(k) > 0xFFFF || len(headers[k]) > 0xFFFF {
			return nil, fmt.Errorf("%w: header key or value exceeds 65535 bytes", ErrRecordTooLarge)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	totalLen := 2
	for _, k := range keys {
		totalLen += 4 + len(k) + len(headers[k])
	}
	if totalLen > maxBytes {
		return nil, fmt.Errorf("%w: encoded headers size %d exceeds max %d bytes", ErrRecordTooLarge, totalLen, maxBytes)
	}
	buf := make([]byte, totalLen)
	binary.BigEndian.PutUint16(buf[0:2], uint16(len(keys)))
	pos := 2
	for _, k := range keys {
		v := headers[k]
		binary.BigEndian.PutUint16(buf[pos:pos+2], uint16(len(k)))
		pos += 2
		copy(buf[pos:pos+len(k)], k)
		pos += len(k)
		binary.BigEndian.PutUint16(buf[pos:pos+2], uint16(len(v)))
		pos += 2
		copy(buf[pos:pos+len(v)], v)
		pos += len(v)
	}
	return buf, nil
}

func decodeHeaders(raw []byte, maxCount int) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) < 2 {
		return nil, errors.New("truncated headers count")
	}
	count := int(binary.BigEndian.Uint16(raw[0:2]))
	if count > maxCount {
		return nil, fmt.Errorf("headers count %d exceeds limit %d", count, maxCount)
	}
	if count == 0 {
		if len(raw) != 2 {
			return nil, errors.New("trailing bytes in empty headers block")
		}
		return nil, nil
	}
	out := make(map[string]string, count)
	pos := 2
	for i := 0; i < count; i++ {
		if pos+2 > len(raw) {
			return nil, errors.New("truncated header key length")
		}
		kLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		pos += 2
		if kLen == 0 || pos+kLen > len(raw) {
			return nil, errors.New("invalid or truncated header key")
		}
		k := string(raw[pos : pos+kLen])
		pos += kLen
		if pos+2 > len(raw) {
			return nil, errors.New("truncated header value length")
		}
		vLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		pos += 2
		if pos+vLen > len(raw) {
			return nil, errors.New("truncated header value")
		}
		v := string(raw[pos : pos+vLen])
		pos += vLen
		out[k] = v
	}
	if pos != len(raw) {
		return nil, errors.New("trailing unparsed bytes in headers block")
	}
	return out, nil
}

type frameSpec struct {
	seq        uint64
	timestamp  time.Time
	kind       string
	key        []byte
	headersRaw []byte
	payload    []byte
	batchID    uint64
	batchIndex uint32
	batchCount uint32
}

func encodeRecordFrame(spec frameSpec) ([]byte, uint32) {
	bodyLen := len(spec.kind) + len(spec.key) + len(spec.headersRaw) + len(spec.payload)
	totalLen := FrameHeaderSize + bodyLen + FrameTrailerSize
	buf := make([]byte, totalLen)

	var flags uint8
	if spec.batchID != 0 {
		flags |= flagBatchMember
		if spec.batchIndex+1 == spec.batchCount {
			flags |= flagBatchLast
		}
	}

	copy(buf[0:4], frameMagic)
	buf[4] = uint8(FormatVersion)
	buf[5] = flags
	binary.BigEndian.PutUint16(buf[6:8], uint16(len(spec.kind)))
	binary.BigEndian.PutUint64(buf[8:16], spec.seq)
	binary.BigEndian.PutUint64(buf[16:24], uint64(spec.timestamp.UTC().UnixNano()))
	binary.BigEndian.PutUint64(buf[24:32], spec.batchID)
	binary.BigEndian.PutUint32(buf[32:36], spec.batchIndex)
	binary.BigEndian.PutUint32(buf[36:40], spec.batchCount)
	binary.BigEndian.PutUint32(buf[40:44], uint32(len(spec.key)))
	binary.BigEndian.PutUint32(buf[44:48], uint32(len(spec.headersRaw)))
	binary.BigEndian.PutUint32(buf[48:52], uint32(len(spec.payload)))
	hdrCRC := crc32.ChecksumIEEE(buf[0:52])
	binary.BigEndian.PutUint32(buf[52:56], hdrCRC)

	pos := FrameHeaderSize
	copy(buf[pos:pos+len(spec.kind)], spec.kind)
	pos += len(spec.kind)
	copy(buf[pos:pos+len(spec.key)], spec.key)
	pos += len(spec.key)
	copy(buf[pos:pos+len(spec.headersRaw)], spec.headersRaw)
	pos += len(spec.headersRaw)
	copy(buf[pos:pos+len(spec.payload)], spec.payload)
	pos += len(spec.payload)

	recCRC := crc32.ChecksumIEEE(buf[0:pos])
	binary.BigEndian.PutUint32(buf[pos:pos+4], recCRC)
	copy(buf[pos+4:pos+8], trailerMagic)

	return buf, recCRC
}

type parsedFrameHeader struct {
	version    uint8
	flags      uint8
	kindLen    uint16
	seq        uint64
	tsNano     int64
	batchID    uint64
	batchIndex uint32
	batchCount uint32
	keyLen     uint32
	headersLen uint32
	payloadLen uint32
	headerCRC  uint32
}

func (h parsedFrameHeader) bodyAndTrailerSize() int64 {
	return int64(h.kindLen) + int64(h.keyLen) + int64(h.headersLen) + int64(h.payloadLen) + FrameTrailerSize
}

func (h parsedFrameHeader) totalFrameSize() int64 {
	return FrameHeaderSize + h.bodyAndTrailerSize()
}

// parseAndValidateFrameHeader validates the 56-byte frame header and enforces configured size limits
// before any body buffer is allocated.
//
// It returns (hdr, isTruncatedPrefix, err).
func parseAndValidateFrameHeader(raw []byte, segID uint64, offset int64, limits frameLimits) (parsedFrameHeader, bool, error) {
	if len(raw) < FrameHeaderSize {
		// Check whether the partial bytes at EOF could be a torn write of a valid frame prefix
		prefixCheck := len(raw)
		if prefixCheck > 4 {
			prefixCheck = 4
		}
		if bytes.Equal(raw[:prefixCheck], []byte(frameMagic)[:prefixCheck]) {
			if len(raw) >= 5 && raw[4] != uint8(FormatVersion) {
				return parsedFrameHeader{}, false, &CorruptionError{
					SegmentID: segID,
					Offset:    offset,
					Reason:    fmt.Sprintf("unsupported frame version %d in truncated header", raw[4]),
					Err:       ErrUnsupportedVersion,
				}
			}
			return parsedFrameHeader{}, true, io.ErrUnexpectedEOF
		}
		return parsedFrameHeader{}, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Reason:    fmt.Sprintf("corrupt trailing bytes at offset %d (invalid frame magic prefix)", offset),
			Err:       ErrCorruptJournal,
		}
	}

	if string(raw[0:4]) != frameMagic {
		return parsedFrameHeader{}, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Reason:    "invalid record frame magic",
			Err:       ErrCorruptJournal,
		}
	}
	ver := raw[4]
	if uint16(ver) != FormatVersion {
		return parsedFrameHeader{}, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Reason:    fmt.Sprintf("unsupported record frame version %d (supported=%d)", ver, FormatVersion),
			Err:       ErrUnsupportedVersion,
		}
	}

	expectedHdrCRC := binary.BigEndian.Uint32(raw[52:56])
	actualHdrCRC := crc32.ChecksumIEEE(raw[0:52])
	if actualHdrCRC != expectedHdrCRC {
		return parsedFrameHeader{}, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Reason:    fmt.Sprintf("frame header CRC32 mismatch (got %08x, want %08x)", actualHdrCRC, expectedHdrCRC),
			Err:       ErrCorruptJournal,
		}
	}

	hdr := parsedFrameHeader{
		version:    ver,
		flags:      raw[5],
		kindLen:    binary.BigEndian.Uint16(raw[6:8]),
		seq:        binary.BigEndian.Uint64(raw[8:16]),
		tsNano:     int64(binary.BigEndian.Uint64(raw[16:24])),
		batchID:    binary.BigEndian.Uint64(raw[24:32]),
		batchIndex: binary.BigEndian.Uint32(raw[32:36]),
		batchCount: binary.BigEndian.Uint32(raw[36:40]),
		keyLen:     binary.BigEndian.Uint32(raw[40:44]),
		headersLen: binary.BigEndian.Uint32(raw[44:48]),
		payloadLen: binary.BigEndian.Uint32(raw[48:52]),
		headerCRC:  expectedHdrCRC,
	}

	if hdr.seq == 0 {
		return hdr, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Reason:    "record sequence number cannot be 0",
			Err:       ErrCorruptJournal,
		}
	}
	if hdr.batchCount == 0 || hdr.batchIndex >= hdr.batchCount {
		return hdr, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    fmt.Sprintf("invalid batch metadata (index=%d count=%d)", hdr.batchIndex, hdr.batchCount),
			Err:       ErrCorruptJournal,
		}
	}
	if int(hdr.kindLen) > limits.maxKindBytes {
		return hdr, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    fmt.Sprintf("frame kind length %d exceeds max %d", hdr.kindLen, limits.maxKindBytes),
			Err:       ErrRecordTooLarge,
		}
	}
	if int(hdr.keyLen) > limits.maxKeyBytes {
		return hdr, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    fmt.Sprintf("frame key length %d exceeds max %d", hdr.keyLen, limits.maxKeyBytes),
			Err:       ErrRecordTooLarge,
		}
	}
	if int(hdr.headersLen) > limits.maxHeadersBytes {
		return hdr, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    fmt.Sprintf("frame headers length %d exceeds max %d", hdr.headersLen, limits.maxHeadersBytes),
			Err:       ErrRecordTooLarge,
		}
	}
	if int(hdr.payloadLen) > limits.maxRecordBytes {
		return hdr, false, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    fmt.Sprintf("frame payload length %d exceeds max %d", hdr.payloadLen, limits.maxRecordBytes),
			Err:       ErrRecordTooLarge,
		}
	}

	return hdr, false, nil
}

type frameLimits struct {
	maxRecordBytes  int
	maxKeyBytes     int
	maxKindBytes    int
	maxHeadersBytes int
	maxHeaderCount  int
}

func decodeRecordFromFrame(hdrRaw []byte, hdr parsedFrameHeader, bodyAndTrailer []byte, segID uint64, offset int64, maxHeaderCount int, durable bool) (Record, error) {
	expectedLen := int(hdr.bodyAndTrailerSize())
	if len(bodyAndTrailer) < expectedLen {
		return Record{}, io.ErrUnexpectedEOF
	}
	bodyLen := expectedLen - FrameTrailerSize
	trailer := bodyAndTrailer[bodyLen:expectedLen]
	if string(trailer[4:8]) != trailerMagic {
		return Record{}, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    "invalid record frame trailer magic",
			Err:       ErrCorruptJournal,
		}
	}
	expectedCRC := binary.BigEndian.Uint32(trailer[0:4])
	crc := crc32.NewIEEE()
	_, _ = crc.Write(hdrRaw[0:FrameHeaderSize])
	_, _ = crc.Write(bodyAndTrailer[:bodyLen])
	actualCRC := crc.Sum32()
	if actualCRC != expectedCRC {
		return Record{}, &CorruptionError{
			SegmentID: segID,
			Offset:    offset,
			Seq:       hdr.seq,
			Reason:    fmt.Sprintf("record body CRC32 mismatch (got %08x, want %08x)", actualCRC, expectedCRC),
			Err:       ErrCorruptJournal,
		}
	}

	pos := 0
	kindStr := ""
	if hdr.kindLen > 0 {
		kindBytes := bodyAndTrailer[pos : pos+int(hdr.kindLen)]
		if !utf8.Valid(kindBytes) {
			return Record{}, &CorruptionError{
				SegmentID: segID,
				Offset:    offset,
				Seq:       hdr.seq,
				Reason:    "invalid UTF-8 in record kind",
				Err:       ErrCorruptJournal,
			}
		}
		kindStr = string(kindBytes)
		pos += int(hdr.kindLen)
	}

	var keyCopy []byte
	if hdr.keyLen > 0 {
		keyCopy = make([]byte, int(hdr.keyLen))
		copy(keyCopy, bodyAndTrailer[pos:pos+int(hdr.keyLen)])
		pos += int(hdr.keyLen)
	}

	var hdrMap map[string]string
	if hdr.headersLen > 0 {
		var err error
		hdrMap, err = decodeHeaders(bodyAndTrailer[pos:pos+int(hdr.headersLen)], maxHeaderCount)
		if err != nil {
			return Record{}, &CorruptionError{
				SegmentID: segID,
				Offset:    offset,
				Seq:       hdr.seq,
				Reason:    "corrupt record headers: " + err.Error(),
				Err:       ErrCorruptJournal,
			}
		}
		pos += int(hdr.headersLen)
	}

	var payloadCopy []byte
	if hdr.payloadLen > 0 {
		payloadCopy = make([]byte, int(hdr.payloadLen))
		copy(payloadCopy, bodyAndTrailer[pos:pos+int(hdr.payloadLen)])
	}

	return Record{
		Seq:      hdr.seq,
		Position: Position{SegmentID: segID, Offset: offset, Length: int(hdr.totalFrameSize())},
		Timestamp: time.Unix(0, hdr.tsNano).UTC(),
		Kind:       kindStr,
		Key:        keyCopy,
		Headers:    hdrMap,
		Payload:    payloadCopy,
		BatchID:    hdr.batchID,
		BatchIndex: int(hdr.batchIndex),
		BatchSize:  int(hdr.batchCount),
		CRC:        expectedCRC,
		Durable:    durable,
	}, nil
}

func validateConsumerID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("%w: consumerID cannot be empty", ErrInvalidArgument)
	}
	if len(id) > 128 {
		return "", fmt.Errorf("%w: consumerID length %d exceeds 128 bytes", ErrInvalidArgument, len(id))
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, "/\\ \t\r\n\x00") {
		return "", fmt.Errorf("%w: consumerID contains disallowed characters", ErrInvalidArgument)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isSymbol := c == '-' || c == '_' || c == '.' || c == ':'
		if !isAlphaNum && !isSymbol {
			return "", fmt.Errorf("%w: consumerID contains disallowed character %q", ErrInvalidArgument, c)
		}
	}
	return id, nil
}

