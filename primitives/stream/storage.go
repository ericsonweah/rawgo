package stream

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrStorageLocked indicates another active writer holds the stream storage directory lock.
	ErrStorageLocked = errors.New("stream: storage directory is locked by another writer")
	// ErrCorruptWAL indicates a stream WAL or snapshot failed magic header or CRC32C verification.
	ErrCorruptWAL = errors.New("stream: corrupt WAL or snapshot checksum")
	// ErrStorageSync indicates durable persistence failed before acknowledging a broker state transition.
	ErrStorageSync = errors.New("stream: durable storage sync failed")
)

// SyncPolicy governs whether stream WAL writes fsync before returning.
type SyncPolicy string

const (
	// SyncAlways fsyncs every durable broker state mutation before acknowledging (default when DataDir != "").
	SyncAlways SyncPolicy = "always"
	// SyncBatch flushes writes to the OS page cache and fsyncs on explicit Sync(), CompactWAL(), or Close().
	SyncBatch SyncPolicy = "batch"
)

const (
	streamWALMagic          = "RWSMWAL1"
	streamWALFrameHdrSize   = 9 // [kind:1][length:4][crc32c:4]
	defaultMaxWALFrameBytes = 64 << 20

	walKindCreateTopic      = byte(1)
	walKindRegisterProducer = byte(2)
	walKindBeginTx          = byte(3)
	walKindPublish          = byte(4)
	walKindCommitTx         = byte(5)
	walKindAbortTx          = byte(6)
	walKindJoinGroup        = byte(7)
	walKindLeaveGroup       = byte(8)
	walKindCommitOffset     = byte(9)
	walKindNackRecord       = byte(10)
	walKindTruncateBefore   = byte(11)
	walKindCompactPartition = byte(12)
)

var (
	streamCRC32CTable = crc32.MakeTable(crc32.Castagnoli)

	streamDirLocksMu sync.Mutex
	streamDirLocks   = make(map[string]struct{})
)

// StreamWALStats reports operational counters and crash-recovery telemetry for durable stream storage.
type StreamWALStats struct {
	FramesRead                   int64 `json:"frames_read"`
	FramesWritten                int64 `json:"frames_written"`
	SyncsTotal                   int64 `json:"syncs_total"`
	SnapshotsSaved               int64 `json:"snapshots_saved"`
	RecoveredTornTail            bool  `json:"recovered_torn_tail"`
	TruncatedTailBytes           int64 `json:"truncated_tail_bytes"`
	RecoveredAbortedTransactions int   `json:"recovered_aborted_transactions"`
	FileBytes                    int64 `json:"file_bytes"`
}

// PartitionSummary describes offset bounds and retained storage for a topic partition.
type PartitionSummary struct {
	ID              int   `json:"id"`
	BaseOffset      int64 `json:"base_offset"`
	NextOffset      int64 `json:"next_offset"`
	RetainedRecords int   `json:"retained_records"`
	Bytes           int64 `json:"bytes"`
	Sparse          bool  `json:"sparse,omitempty"`
}

// TopicSummary describes a topic and all its partitions.
type TopicSummary struct {
	Name            string             `json:"name"`
	NumPartitions   int                `json:"num_partitions"`
	RetainedRecords int                `json:"retained_records"`
	Bytes           int64              `json:"bytes"`
	Partitions      []PartitionSummary `json:"partitions"`
}

// StreamInspection summarizes the recovered durable state of a stream DataDir.
type StreamInspection struct {
	Dir                string               `json:"dir"`
	HasSnapshot        bool                 `json:"has_snapshot"`
	Topics             []TopicSummary       `json:"topics"`
	ConsumerGroups     []ConsumerGroupState `json:"consumer_groups"`
	ProducerCount      int                  `json:"producer_count"`
	ActiveTransactions int                  `json:"active_transactions"`
	Stats              StreamWALStats       `json:"stats"`
}

type snapshotPartition struct {
	ID         int      `json:"id"`
	BaseOffset int64    `json:"base_offset"`
	NextOffset int64    `json:"next_offset"`
	Sparse     bool     `json:"sparse,omitempty"`
	Records    []Record `json:"records"`
}

type snapshotTopic struct {
	Name       string              `json:"name"`
	Partitions []snapshotPartition `json:"partitions"`
}

type snapshotSeqAck struct {
	Seq uint64     `json:"seq"`
	Ack PublishAck `json:"ack"`
}

type snapshotProducer struct {
	ProducerID string           `json:"producer_id"`
	Epoch      uint64           `json:"epoch"`
	Sequences  []snapshotSeqAck `json:"sequences,omitempty"`
}

type snapshotTxRef struct {
	Topic     string `json:"topic"`
	Partition int    `json:"partition"`
	Offset    int64  `json:"offset"`
}

type snapshotTransaction struct {
	TxID       string          `json:"tx_id"`
	ProducerID string          `json:"producer_id"`
	Epoch      uint64          `json:"epoch"`
	Status     TxStatus        `json:"status"`
	Records    []snapshotTxRef `json:"records,omitempty"`
	StartedAt  time.Time       `json:"started_at"`
}

type snapshotGroup struct {
	GroupID          string               `json:"group_id"`
	Topic            string               `json:"topic"`
	GenerationID     uint64               `json:"generation_id"`
	Members          map[string]time.Time `json:"members"`
	Assignments      map[string][]int     `json:"assignments"`
	PartitionOwners  map[int]string       `json:"partition_owners"`
	CommittedOffsets map[int]int64        `json:"committed_offsets"`
	DeliveryAttempts map[string]int       `json:"delivery_attempts,omitempty"`
	UpdatedAt        time.Time            `json:"updated_at"`
}

type brokerSnapshot struct {
	Topics       []snapshotTopic       `json:"topics"`
	Producers    []snapshotProducer    `json:"producers,omitempty"`
	Transactions []snapshotTransaction `json:"transactions,omitempty"`
	Groups       []snapshotGroup       `json:"groups,omitempty"`
}

type diskStreamSnapshotEnvelope struct {
	CRC32C uint32          `json:"crc32c"`
	Data   json.RawMessage `json:"data"`
}

type walCreateTopicPayload struct {
	Name          string `json:"name"`
	NumPartitions int    `json:"num_partitions"`
}

type walRegisterProducerPayload struct {
	ProducerID string `json:"producer_id"`
	Epoch      uint64 `json:"epoch"`
}

type walBeginTxPayload struct {
	TxID       string    `json:"tx_id"`
	ProducerID string    `json:"producer_id"`
	Epoch      uint64    `json:"epoch"`
	StartedAt  time.Time `json:"started_at"`
}

type walPublishPayload struct {
	Record     Record `json:"record"`
	DroppedOld int    `json:"dropped_old,omitempty"`
}

type walCommitTxPayload struct {
	TxID         string        `json:"tx_id"`
	GroupID      string        `json:"group_id,omitempty"`
	GenerationID uint64        `json:"generation_id,omitempty"`
	Offsets      map[int]int64 `json:"offsets,omitempty"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

type walAbortTxPayload struct {
	TxID string `json:"tx_id"`
}

type walJoinGroupPayload struct {
	GroupID  string    `json:"group_id"`
	Topic    string    `json:"topic"`
	MemberID string    `json:"member_id"`
	JoinedAt time.Time `json:"joined_at"`
}

type walLeaveGroupPayload struct {
	GroupID  string    `json:"group_id"`
	MemberID string    `json:"member_id"`
	LeftAt   time.Time `json:"left_at"`
}

type walCommitOffsetPayload struct {
	GroupID    string    `json:"group_id"`
	Partition  int       `json:"partition"`
	NextOffset int64     `json:"next_offset"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type walNackPayload struct {
	GroupID   string  `json:"group_id"`
	Partition int     `json:"partition"`
	Offset    int64   `json:"offset"`
	RoutedDLQ bool    `json:"routed_dlq"`
	DLQRecord *Record `json:"dlq_record,omitempty"`
}

type walTruncatePayload struct {
	Topic     string `json:"topic"`
	Partition int    `json:"partition"`
	MinOffset int64  `json:"min_offset"`
}

type walCompactPayload struct {
	Topic     string `json:"topic"`
	Partition int    `json:"partition"`
}

type streamWAL struct {
	mu                 sync.Mutex
	dir                string
	syncPolicy         SyncPolicy
	maxFrameBytes      uint32
	readOnly           bool
	lockFile           *os.File
	walFile            *os.File
	closed             bool
	framesRead         atomic.Int64
	framesWritten      atomic.Int64
	syncsTotal         atomic.Int64
	snapshotsSaved     atomic.Int64
	recoveredTornTail  bool
	truncatedTailBytes int64
	recoveredAbortedTx int
	syncHook           func() error
}

func openStreamWAL(dir string, policy SyncPolicy, readOnly bool) (*streamWAL, error) {
	if policy == "" {
		policy = SyncAlways
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}

	if readOnly {
		if st, err := os.Stat(absDir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("stream wal: directory %q not accessible: %w", absDir, err)
		}
		return &streamWAL{
			dir:           absDir,
			syncPolicy:    policy,
			maxFrameBytes: defaultMaxWALFrameBytes,
			readOnly:      true,
		}, nil
	}

	if err := os.MkdirAll(absDir, 0o750); err != nil {
		return nil, err
	}

	streamDirLocksMu.Lock()
	if _, exists := streamDirLocks[absDir]; exists {
		streamDirLocksMu.Unlock()
		return nil, ErrStorageLocked
	}
	streamDirLocks[absDir] = struct{}{}
	streamDirLocksMu.Unlock()

	releaseInProc := func() {
		streamDirLocksMu.Lock()
		delete(streamDirLocks, absDir)
		streamDirLocksMu.Unlock()
	}

	lockPath := filepath.Join(absDir, "LOCK")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		releaseInProc()
		return nil, err
	}
	if err := tryLockFile(lf); err != nil {
		_ = lf.Close()
		releaseInProc()
		return nil, ErrStorageLocked
	}

	walPath := filepath.Join(absDir, "stream.wal")
	wf, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		_ = unlockFile(lf)
		_ = lf.Close()
		releaseInProc()
		return nil, err
	}

	st, err := wf.Stat()
	if err != nil {
		_ = wf.Close()
		_ = unlockFile(lf)
		_ = lf.Close()
		releaseInProc()
		return nil, err
	}
	if st.Size() == 0 {
		if _, err := wf.Write([]byte(streamWALMagic)); err != nil {
			_ = wf.Close()
			_ = unlockFile(lf)
			_ = lf.Close()
			releaseInProc()
			return nil, err
		}
		if err := wf.Sync(); err != nil {
			_ = wf.Close()
			_ = unlockFile(lf)
			_ = lf.Close()
			releaseInProc()
			return nil, err
		}
	}

	return &streamWAL{
		dir:           absDir,
		syncPolicy:    policy,
		maxFrameBytes: defaultMaxWALFrameBytes,
		lockFile:      lf,
		walFile:       wf,
	}, nil
}

func (w *streamWAL) snapshotPath() string {
	return filepath.Join(w.dir, "snapshot.json")
}

func (w *streamWAL) walPath() string {
	return filepath.Join(w.dir, "stream.wal")
}

func streamFrameCRC(kind byte, payload []byte) uint32 {
	crc := crc32.Update(0, streamCRC32CTable, []byte{kind})
	return crc32.Update(crc, streamCRC32CTable, payload)
}

func encodeStreamFrame(kind byte, payload []byte) []byte {
	buf := make([]byte, streamWALFrameHdrSize+len(payload))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(payload)))
	binary.BigEndian.PutUint32(buf[5:9], streamFrameCRC(kind, payload))
	copy(buf[streamWALFrameHdrSize:], payload)
	return buf
}

func isZeroTail(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func (w *streamWAL) truncateTornTailLocked(validOffset, tornBytes int64) error {
	w.recoveredTornTail = true
	w.truncatedTailBytes += tornBytes
	if w.readOnly || w.walFile == nil {
		return nil
	}
	if err := w.walFile.Truncate(validOffset); err != nil {
		return err
	}
	if _, err := w.walFile.Seek(validOffset, 0); err != nil {
		return err
	}
	return w.walFile.Sync()
}

func (w *streamWAL) appendEvent(kind byte, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if uint32(len(payload)) > w.maxFrameBytes {
		return fmt.Errorf("%w: frame size %d exceeds max %d", ErrRecordTooLarge, len(payload), w.maxFrameBytes)
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.walFile == nil {
		return ErrBrokerClosed
	}

	if w.syncHook != nil {
		if err := w.syncHook(); err != nil {
			return fmt.Errorf("%w: %v", ErrStorageSync, err)
		}
	}

	startPos, err := w.walFile.Seek(0, 2)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	frame := encodeStreamFrame(kind, payload)
	if _, err := w.walFile.Write(frame); err != nil {
		_ = w.walFile.Truncate(startPos)
		_, _ = w.walFile.Seek(startPos, 0)
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	w.framesWritten.Add(1)

	if w.syncPolicy == SyncAlways {
		if err := w.walFile.Sync(); err != nil {
			_ = w.walFile.Truncate(startPos)
			_, _ = w.walFile.Seek(startPos, 0)
			return fmt.Errorf("%w: %v", ErrStorageSync, err)
		}
		w.syncsTotal.Add(1)
	}
	return nil
}

func (w *streamWAL) loadIntoBroker(b *Broker) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	hasSnap := false
	snapBytes, err := os.ReadFile(w.snapshotPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil {
		var env diskStreamSnapshotEnvelope
		if err := json.Unmarshal(snapBytes, &env); err != nil {
			return false, fmt.Errorf("%w: invalid snapshot JSON: %v", ErrCorruptWAL, err)
		}
		gotCRC := crc32.Checksum(env.Data, streamCRC32CTable)
		if gotCRC != env.CRC32C {
			return false, fmt.Errorf("%w: snapshot CRC32C mismatch", ErrCorruptWAL)
		}
		var snap brokerSnapshot
		if err := json.Unmarshal(env.Data, &snap); err != nil {
			return false, fmt.Errorf("%w: decode snapshot data: %v", ErrCorruptWAL, err)
		}
		b.restoreFromSnapshotLocked(snap)
		hasSnap = true
	}

	raw, err := os.ReadFile(w.walPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && w.readOnly {
			return hasSnap, nil
		}
		return hasSnap, err
	}
	if len(raw) == 0 {
		return hasSnap, nil
	}
	if len(raw) < len(streamWALMagic) || string(raw[:len(streamWALMagic)]) != streamWALMagic {
		return hasSnap, fmt.Errorf("%w: invalid WAL magic header", ErrCorruptWAL)
	}

	offset := int64(len(streamWALMagic))
	fileLen := int64(len(raw))
	var frames int64

	for offset < fileLen {
		rem := fileLen - offset
		if isZeroTail(raw[offset:]) {
			if err := w.truncateTornTailLocked(offset, rem); err != nil {
				return hasSnap, err
			}
			break
		}
		if rem < streamWALFrameHdrSize {
			if err := w.truncateTornTailLocked(offset, rem); err != nil {
				return hasSnap, err
			}
			break
		}
		hdr := raw[offset : offset+streamWALFrameHdrSize]
		kind := hdr[0]
		payloadLen := binary.BigEndian.Uint32(hdr[1:5])
		wantCRC := binary.BigEndian.Uint32(hdr[5:9])
		if payloadLen > w.maxFrameBytes {
			return hasSnap, fmt.Errorf("%w: frame length %d exceeds max %d", ErrCorruptWAL, payloadLen, w.maxFrameBytes)
		}
		frameEnd := offset + streamWALFrameHdrSize + int64(payloadLen)
		if frameEnd > fileLen {
			if err := w.truncateTornTailLocked(offset, rem); err != nil {
				return hasSnap, err
			}
			break
		}
		payload := raw[offset+streamWALFrameHdrSize : frameEnd]
		if gotCRC := streamFrameCRC(kind, payload); gotCRC != wantCRC {
			return hasSnap, fmt.Errorf("%w: frame CRC32C mismatch at offset %d", ErrCorruptWAL, offset)
		}
		if err := b.applyWALFrameLocked(kind, payload); err != nil {
			return hasSnap, fmt.Errorf("%w: replay kind %d at offset %d: %v", ErrCorruptWAL, kind, offset, err)
		}
		frames++
		offset = frameEnd
	}

	w.framesRead.Store(frames)
	if !w.readOnly && w.walFile != nil {
		if _, err := w.walFile.Seek(offset, 0); err != nil {
			return hasSnap, err
		}
	}

	// Crash-recovery guarantee: any transaction still TxStatusInFlight at reopen was never durably committed,
	// so roll it back to TxStatusAborted so ReadCommitted consumers never stall or observe uncommitted records.
	abortedCount := b.abortAllInFlightTransactionsLocked()
	w.recoveredAbortedTx = abortedCount
	if abortedCount > 0 && !w.readOnly && w.walFile != nil {
		for _, txID := range b.lastRecoveredAbortedTxIDs {
			rawAbort, _ := json.Marshal(walAbortTxPayload{TxID: txID})
			frame := encodeStreamFrame(walKindAbortTx, rawAbort)
			if _, err := w.walFile.Write(frame); err == nil {
				w.framesWritten.Add(1)
			}
		}
		if w.syncPolicy == SyncAlways {
			_ = w.walFile.Sync()
			w.syncsTotal.Add(1)
		}
	}

	return hasSnap, nil
}

func (w *streamWAL) saveSnapshotAndCompact(snap brokerSnapshot) error {
	dataBytes, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	env := diskStreamSnapshotEnvelope{
		CRC32C: crc32.Checksum(dataBytes, streamCRC32CTable),
		Data:   dataBytes,
	}
	envBytes, err := json.Marshal(env)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.walFile == nil {
		return ErrBrokerClosed
	}

	tmpPath := w.snapshotPath() + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if _, err := f.Write(envBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if err := os.Rename(tmpPath, w.snapshotPath()); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}

	// Reset WAL to magic header now that snapshot.json is durable.
	if err := w.walFile.Truncate(0); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if _, err := w.walFile.Seek(0, 0); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if _, err := w.walFile.Write([]byte(streamWALMagic)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if err := w.walFile.Sync(); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if dirHandle, err := os.Open(w.dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}

	w.snapshotsSaved.Add(1)
	w.syncsTotal.Add(1)
	return nil
}

func (w *streamWAL) sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.walFile == nil {
		return nil
	}
	if err := w.walFile.Sync(); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	w.syncsTotal.Add(1)
	return nil
}

func (w *streamWAL) stats() StreamWALStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	var size int64
	if st, err := os.Stat(w.walPath()); err == nil {
		size = st.Size()
	}
	return StreamWALStats{
		FramesRead:                   w.framesRead.Load(),
		FramesWritten:                w.framesWritten.Load(),
		SyncsTotal:                   w.syncsTotal.Load(),
		SnapshotsSaved:               w.snapshotsSaved.Load(),
		RecoveredTornTail:            w.recoveredTornTail,
		TruncatedTailBytes:           w.truncatedTailBytes,
		RecoveredAbortedTransactions: w.recoveredAbortedTx,
		FileBytes:                    size,
	}
}

func (w *streamWAL) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	var firstErr error
	if w.walFile != nil {
		if err := w.walFile.Sync(); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := w.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		w.walFile = nil
	}
	if w.lockFile != nil {
		_ = unlockFile(w.lockFile)
		if err := w.lockFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		w.lockFile = nil
		streamDirLocksMu.Lock()
		delete(streamDirLocks, w.dir)
		streamDirLocksMu.Unlock()
	}
	return firstErr
}

// InspectStreamDir performs a read-only CRC32C verification and state inspection of a durable stream directory.
func InspectStreamDir(dir string) (StreamInspection, error) {
	wal, err := openStreamWAL(dir, SyncBatch, true)
	if err != nil {
		return StreamInspection{}, err
	}
	defer func() { _ = wal.close() }()

	b := newInMemoryBroker(BrokerOptions{}.withDefaults())
	hasSnap, err := wal.loadIntoBroker(b)
	if err != nil {
		return StreamInspection{}, err
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	topicNames := make([]string, 0, len(b.topics))
	for name := range b.topics {
		topicNames = append(topicNames, name)
	}
	sort.Strings(topicNames)

	topics := make([]TopicSummary, 0, len(topicNames))
	for _, name := range topicNames {
		topics = append(topics, summarizeTopicLocked(b.topics[name]))
	}

	groupIDs := make([]string, 0, len(b.groups))
	for gid := range b.groups {
		groupIDs = append(groupIDs, gid)
	}
	sort.Strings(groupIDs)

	groups := make([]ConsumerGroupState, 0, len(groupIDs))
	for _, gid := range groupIDs {
		groups = append(groups, b.snapshotGroupLocked(b.groups[gid]))
	}

	activeTx := 0
	for _, tx := range b.transactions {
		if tx.status == TxStatusInFlight {
			activeTx++
		}
	}

	return StreamInspection{
		Dir:                wal.dir,
		HasSnapshot:        hasSnap,
		Topics:             topics,
		ConsumerGroups:     groups,
		ProducerCount:      len(b.producers),
		ActiveTransactions: activeTx,
		Stats:              wal.stats(),
	}, nil
}

func summarizeTopicLocked(t *Topic) TopicSummary {
	parts := make([]PartitionSummary, len(t.Partitions))
	totalRecs := 0
	var totalBytes int64
	for i, p := range t.Partitions {
		parts[i] = PartitionSummary{
			ID:              p.ID,
			BaseOffset:      p.BaseOffset,
			NextOffset:      p.NextOffset,
			RetainedRecords: len(p.records),
			Bytes:           p.Bytes,
			Sparse:          p.sparse,
		}
		totalRecs += len(p.records)
		totalBytes += p.Bytes
	}
	return TopicSummary{
		Name:            t.Name,
		NumPartitions:   len(t.Partitions),
		RetainedRecords: totalRecs,
		Bytes:           totalBytes,
		Partitions:      parts,
	}
}
