package stream

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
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
	// Concurrent Publish callers automatically coalesce into a single batched write + fsync without weakening durability.
	SyncAlways SyncPolicy = "always"
	// SyncGroupCommit explicitly selects work-conserving leader-follower batched fsync durability.
	SyncGroupCommit SyncPolicy = "group_commit"
	// SyncBatch flushes writes to the OS page cache and fsyncs on explicit Sync(), CompactWAL(), or Close().
	SyncBatch SyncPolicy = "batch"
)

func (p SyncPolicy) requiresSyncPerWrite() bool {
	return p == SyncAlways || p == SyncGroupCommit
}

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
	// Zero-reflection binary publish frame (avoids JSON reflection & base64 expansion of Value []byte).
	walKindPublishBin = byte(13)

	publishBinFlagHasValue = byte(1 << 0)
)

var (
	streamCRC32CTable = crc32.MakeTable(crc32.Castagnoli)

	streamDirLocksMu sync.Mutex
	streamDirLocks   = make(map[string]struct{})

	streamWALBufPool = sync.Pool{
		New: func() any {
			return bytes.NewBuffer(make([]byte, 0, 4096))
		},
	}
)

// StreamWALStats reports operational counters and crash-recovery telemetry for durable stream storage.
type StreamWALStats struct {
	FramesRead                   int64 `json:"frames_read"`
	FramesWritten                int64 `json:"frames_written"`
	SyncsTotal                   int64 `json:"syncs_total"`
	GroupCommitsTotal            int64 `json:"group_commits_total,omitempty"`
	BatchedPublishesTotal        int64 `json:"batched_publishes_total,omitempty"`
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

func txStatusToByte(st TxStatus) byte {
	switch st {
	case TxStatusInFlight:
		return 1
	case TxStatusCommitted:
		return 2
	case TxStatusAborted:
		return 3
	default:
		return 0
	}
}

func byteToTxStatus(b byte) (TxStatus, error) {
	switch b {
	case 0:
		return TxStatusNone, nil
	case 1:
		return TxStatusInFlight, nil
	case 2:
		return TxStatusCommitted, nil
	case 3:
		return TxStatusAborted, nil
	default:
		return TxStatusNone, fmt.Errorf("invalid tx status byte %d", b)
	}
}

func encodePublishBinPayload(rec Record, droppedOld int) []byte {
	hdrBytes := 0
	var hdrKeys []string
	if len(rec.Headers) > 0 {
		hdrKeys = make([]string, 0, len(rec.Headers))
		for k, v := range rec.Headers {
			hdrKeys = append(hdrKeys, k)
			hdrBytes += 2 + len(k) + 4 + len(v)
		}
		sort.Strings(hdrKeys)
	}

	// Fixed 38B prefix:
	// [Partition:4][Offset:8][TimestampUnixNano:8][ProducerEpoch:8][SequenceNumber:8][DroppedOld:4][Flags:1][TxStatus:1] -> 42B
	total := 42 +
		2 + len(rec.Topic) +
		4 + len(rec.Key) +
		2 + len(rec.ProducerID) +
		2 + len(rec.TransactionID) +
		2 + hdrBytes +
		4 + len(rec.Value)

	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], uint32(rec.Partition))
	binary.BigEndian.PutUint64(buf[4:12], uint64(rec.Offset))
	binary.BigEndian.PutUint64(buf[12:20], uint64(rec.Timestamp.UTC().UnixNano()))
	binary.BigEndian.PutUint64(buf[20:28], rec.ProducerEpoch)
	binary.BigEndian.PutUint64(buf[28:36], rec.SequenceNumber)
	binary.BigEndian.PutUint32(buf[36:40], uint32(droppedOld))
	var flags byte
	if rec.Value != nil {
		flags |= publishBinFlagHasValue
	}
	buf[40] = flags
	buf[41] = txStatusToByte(rec.TxStatus)

	off := 42
	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(rec.Topic)))
	off += 2
	copy(buf[off:off+len(rec.Topic)], rec.Topic)
	off += len(rec.Topic)

	binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(rec.Key)))
	off += 4
	copy(buf[off:off+len(rec.Key)], rec.Key)
	off += len(rec.Key)

	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(rec.ProducerID)))
	off += 2
	copy(buf[off:off+len(rec.ProducerID)], rec.ProducerID)
	off += len(rec.ProducerID)

	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(rec.TransactionID)))
	off += 2
	copy(buf[off:off+len(rec.TransactionID)], rec.TransactionID)
	off += len(rec.TransactionID)

	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(hdrKeys)))
	off += 2
	for _, k := range hdrKeys {
		v := rec.Headers[k]
		binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(k)))
		off += 2
		copy(buf[off:off+len(k)], k)
		off += len(k)
		binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(v)))
		off += 4
		copy(buf[off:off+len(v)], v)
		off += len(v)
	}

	binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(rec.Value)))
	off += 4
	copy(buf[off:off+len(rec.Value)], rec.Value)
	return buf
}

func decodePublishBinPayload(payload []byte) (walPublishPayload, error) {
	if len(payload) < 42+2+4+2+2+2+4 {
		return walPublishPayload{}, fmt.Errorf("short binary publish frame (%d bytes)", len(payload))
	}
	part := int(int32(binary.BigEndian.Uint32(payload[0:4])))
	if part < 0 {
		return walPublishPayload{}, fmt.Errorf("negative partition %d", part)
	}
	offset := int64(binary.BigEndian.Uint64(payload[4:12]))
	tsNano := int64(binary.BigEndian.Uint64(payload[12:20]))
	epoch := binary.BigEndian.Uint64(payload[20:28])
	seq := binary.BigEndian.Uint64(payload[28:36])
	droppedOld := int(int32(binary.BigEndian.Uint32(payload[36:40])))
	if droppedOld < 0 {
		return walPublishPayload{}, fmt.Errorf("negative droppedOld %d", droppedOld)
	}
	flags := payload[40]
	txSt, err := byteToTxStatus(payload[41])
	if err != nil {
		return walPublishPayload{}, err
	}

	off := 42
	readU16Str := func() (string, error) {
		if len(payload)-off < 2 {
			return "", fmt.Errorf("truncated u16 length at %d", off)
		}
		n := int(binary.BigEndian.Uint16(payload[off : off+2]))
		off += 2
		if len(payload)-off < n {
			return "", fmt.Errorf("truncated u16 string at %d", off)
		}
		if n == 0 {
			return "", nil
		}
		s := string(payload[off : off+n])
		off += n
		return s, nil
	}
	readU32Str := func() (string, error) {
		if len(payload)-off < 4 {
			return "", fmt.Errorf("truncated u32 length at %d", off)
		}
		n := int(binary.BigEndian.Uint32(payload[off : off+4]))
		off += 4
		if n < 0 || len(payload)-off < n {
			return "", fmt.Errorf("truncated u32 string at %d", off)
		}
		if n == 0 {
			return "", nil
		}
		s := string(payload[off : off+n])
		off += n
		return s, nil
	}

	topic, err := readU16Str()
	if err != nil || topic == "" {
		return walPublishPayload{}, fmt.Errorf("invalid binary publish topic: %v", err)
	}
	key, err := readU32Str()
	if err != nil {
		return walPublishPayload{}, err
	}
	prodID, err := readU16Str()
	if err != nil {
		return walPublishPayload{}, err
	}
	txID, err := readU16Str()
	if err != nil {
		return walPublishPayload{}, err
	}

	if len(payload)-off < 2 {
		return walPublishPayload{}, fmt.Errorf("truncated headers count")
	}
	hdrCount := int(binary.BigEndian.Uint16(payload[off : off+2]))
	off += 2
	if hdrCount > (len(payload)-off)/6+1 {
		return walPublishPayload{}, fmt.Errorf("corrupt headers count %d", hdrCount)
	}
	var hdrs map[string]string
	if hdrCount > 0 {
		hdrs = make(map[string]string, hdrCount)
		for i := 0; i < hdrCount; i++ {
			hk, kErr := readU16Str()
			if kErr != nil {
				return walPublishPayload{}, kErr
			}
			hv, vErr := readU32Str()
			if vErr != nil {
				return walPublishPayload{}, vErr
			}
			hdrs[hk] = hv
		}
	}

	if len(payload)-off < 4 {
		return walPublishPayload{}, fmt.Errorf("truncated value length")
	}
	valLen := int(binary.BigEndian.Uint32(payload[off : off+4]))
	off += 4
	if valLen < 0 || len(payload)-off != valLen {
		return walPublishPayload{}, fmt.Errorf("value length mismatch: want %d have %d", valLen, len(payload)-off)
	}
	var val []byte
	if valLen > 0 {
		val = make([]byte, valLen)
		copy(val, payload[off:off+valLen])
	} else if flags&publishBinFlagHasValue != 0 {
		val = []byte{}
	}

	return walPublishPayload{
		Record: Record{
			Topic:          topic,
			Partition:      part,
			Offset:         offset,
			Key:            key,
			Value:          val,
			Headers:        hdrs,
			Timestamp:      time.Unix(0, tsNano).UTC(),
			ProducerID:     prodID,
			ProducerEpoch:  epoch,
			SequenceNumber: seq,
			TransactionID:  txID,
			TxStatus:       txSt,
		},
		DroppedOld: droppedOld,
	}, nil
}

type streamWAL struct {
	mu                    sync.Mutex
	dir                   string
	syncPolicy            SyncPolicy
	maxFrameBytes         uint32
	readOnly              bool
	lockFile              *os.File
	walFile               *os.File
	walOffset             int64
	closed                bool
	framesRead            atomic.Int64
	framesWritten         atomic.Int64
	syncsTotal            atomic.Int64
	groupCommitsTotal     atomic.Int64
	batchedPublishesTotal atomic.Int64
	snapshotsSaved        atomic.Int64
	recoveredTornTail     bool
	truncatedTailBytes    int64
	recoveredAbortedTx    int
	syncHook              func() error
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
	size := st.Size()
	if size == 0 {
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
		size = int64(len(streamWALMagic))
	} else {
		if _, err := wf.Seek(0, io.SeekEnd); err != nil {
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
		walOffset:     size,
	}, nil
}

func (w *streamWAL) snapshotPath() string {
	return filepath.Join(w.dir, "snapshot.json")
}

func (w *streamWAL) walPath() string {
	return filepath.Join(w.dir, "stream.wal")
}

func streamFrameCRC(kind byte, payload []byte) uint32 {
	var ka [1]byte
	ka[0] = kind
	crc := crc32.Update(0, streamCRC32CTable, ka[:])
	return crc32.Update(crc, streamCRC32CTable, payload)
}

func appendStreamFrameToBuf(dst *bytes.Buffer, kind byte, payload []byte) {
	var hdr [streamWALFrameHdrSize]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	binary.BigEndian.PutUint32(hdr[5:9], streamFrameCRC(kind, payload))
	dst.Write(hdr[:])
	dst.Write(payload)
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

func isStreamFileZeroFrom(f *os.File, startOffset, fileLen int64) (bool, error) {
	if fileLen <= startOffset {
		return false, nil
	}
	var scratch [4096]byte
	pos := startOffset
	for pos < fileLen {
		chunk := len(scratch)
		if int64(chunk) > fileLen-pos {
			chunk = int(fileLen - pos)
		}
		n, err := f.ReadAt(scratch[:chunk], pos)
		for i := 0; i < n; i++ {
			if scratch[i] != 0 {
				return false, nil
			}
		}
		pos += int64(n)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return false, err
		}
	}
	return true, nil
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
	if _, err := w.walFile.Seek(validOffset, io.SeekStart); err != nil {
		return err
	}
	w.walOffset = validOffset
	return w.walFile.Sync()
}

func (w *streamWAL) appendRawFrames(rawFrames []byte, frameCount int64, publishCount int) error {
	if len(rawFrames) == 0 {
		return nil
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

	startPos := w.walOffset
	n, err := w.walFile.Write(rawFrames)
	if err != nil {
		_ = w.walFile.Truncate(startPos)
		_, _ = w.walFile.Seek(startPos, io.SeekStart)
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}

	if w.syncPolicy.requiresSyncPerWrite() {
		if err := w.walFile.Sync(); err != nil {
			_ = w.walFile.Truncate(startPos)
			_, _ = w.walFile.Seek(startPos, io.SeekStart)
			return fmt.Errorf("%w: %v", ErrStorageSync, err)
		}
		w.syncsTotal.Add(1)
		if publishCount > 1 {
			w.groupCommitsTotal.Add(1)
			w.batchedPublishesTotal.Add(int64(publishCount))
		}
	}

	w.walOffset = startPos + int64(n)
	w.framesWritten.Add(frameCount)
	return nil
}

func (w *streamWAL) appendEvent(kind byte, v any) error {
	var payload []byte
	var err error
	if kind == walKindPublishBin {
		ev := v.(walPublishPayload)
		payload = encodePublishBinPayload(ev.Record, ev.DroppedOld)
	} else {
		payload, err = json.Marshal(v)
		if err != nil {
			return err
		}
	}
	if uint32(len(payload)) > w.maxFrameBytes {
		return fmt.Errorf("%w: frame size %d exceeds max %d", ErrRecordTooLarge, len(payload), w.maxFrameBytes)
	}
	buf := streamWALBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer streamWALBufPool.Put(buf)
	appendStreamFrameToBuf(buf, kind, payload)
	return w.appendRawFrames(buf.Bytes(), 1, 1)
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

	rf, err := os.Open(w.walPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && w.readOnly {
			return hasSnap, nil
		}
		return hasSnap, err
	}
	defer func() { _ = rf.Close() }()

	st, err := rf.Stat()
	if err != nil {
		return hasSnap, err
	}
	fileLen := st.Size()
	if fileLen == 0 {
		return hasSnap, nil
	}

	br := bufio.NewReaderSize(rf, 64<<10)
	var magicBuf [len(streamWALMagic)]byte
	if _, err := io.ReadFull(br, magicBuf[:]); err != nil || string(magicBuf[:]) != streamWALMagic {
		return hasSnap, fmt.Errorf("%w: invalid WAL magic header", ErrCorruptWAL)
	}

	var (
		offset     = int64(len(streamWALMagic))
		frames     int64
		hdr        [streamWALFrameHdrSize]byte
		payloadBuf []byte
	)

	for offset < fileLen {
		rem := fileLen - offset
		if rem < streamWALFrameHdrSize {
			if err := w.truncateTornTailLocked(offset, rem); err != nil {
				return hasSnap, err
			}
			break
		}
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if err := w.truncateTornTailLocked(offset, rem); err != nil {
				return hasSnap, err
			}
			break
		}
		if isZeroTail(hdr[:]) {
			allZero, zErr := isStreamFileZeroFrom(rf, offset, fileLen)
			if zErr != nil {
				return hasSnap, zErr
			}
			if allZero {
				if err := w.truncateTornTailLocked(offset, rem); err != nil {
					return hasSnap, err
				}
				break
			}
		}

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

		if cap(payloadBuf) < int(payloadLen) {
			payloadBuf = make([]byte, payloadLen)
		} else {
			payloadBuf = payloadBuf[:payloadLen]
		}
		if _, err := io.ReadFull(br, payloadBuf); err != nil {
			if err := w.truncateTornTailLocked(offset, rem); err != nil {
				return hasSnap, err
			}
			break
		}
		if gotCRC := streamFrameCRC(kind, payloadBuf); gotCRC != wantCRC {
			return hasSnap, fmt.Errorf("%w: frame CRC32C mismatch at offset %d", ErrCorruptWAL, offset)
		}
		if err := b.applyWALFrameLocked(kind, payloadBuf); err != nil {
			return hasSnap, fmt.Errorf("%w: replay kind %d at offset %d: %v", ErrCorruptWAL, kind, offset, err)
		}
		frames++
		offset = frameEnd
	}

	w.framesRead.Store(frames)
	if !w.readOnly && w.walFile != nil {
		if _, err := w.walFile.Seek(offset, io.SeekStart); err != nil {
			return hasSnap, err
		}
		w.walOffset = offset
	}

	// Crash-recovery guarantee: any transaction still TxStatusInFlight at reopen was never durably committed,
	// so roll it back to TxStatusAborted so ReadCommitted consumers never stall or observe uncommitted records.
	abortedCount := b.abortAllInFlightTransactionsLocked()
	w.recoveredAbortedTx = abortedCount
	if abortedCount > 0 && !w.readOnly && w.walFile != nil {
		for _, txID := range b.lastRecoveredAbortedTxIDs {
			rawAbort, _ := json.Marshal(walAbortTxPayload{TxID: txID})
			frame := encodeStreamFrame(walKindAbortTx, rawAbort)
			if n, err := w.walFile.Write(frame); err == nil {
				w.walOffset += int64(n)
				w.framesWritten.Add(1)
			}
		}
		if w.syncPolicy.requiresSyncPerWrite() {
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
	if _, err := w.walFile.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if _, err := w.walFile.Write([]byte(streamWALMagic)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	if err := w.walFile.Sync(); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	w.walOffset = int64(len(streamWALMagic))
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
	size := w.walOffset
	if w.readOnly || w.walFile == nil {
		if st, err := os.Stat(w.walPath()); err == nil {
			size = st.Size()
		}
	}
	return StreamWALStats{
		FramesRead:                   w.framesRead.Load(),
		FramesWritten:                w.framesWritten.Load(),
		SyncsTotal:                   w.syncsTotal.Load(),
		GroupCommitsTotal:            w.groupCommitsTotal.Load(),
		BatchedPublishesTotal:        w.batchedPublishesTotal.Load(),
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
