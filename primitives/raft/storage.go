package raft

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
	"strings"
	"sync"
	"sync/atomic"
)

var (
	// ErrStorageLocked indicates another active writer holds the Raft storage directory lock.
	ErrStorageLocked = errors.New("raft: storage directory is locked by another writer")
	// ErrCorruptWAL indicates a Raft WAL or snapshot failed magic header or CRC32C verification.
	ErrCorruptWAL = errors.New("raft: corrupt WAL or snapshot checksum")
	// ErrStorageSync indicates durable persistence failed before an election/replication state transition.
	ErrStorageSync = errors.New("raft: durable storage sync failed")
)

// SyncPolicy governs whether WAL writes fsync before returning.
type SyncPolicy string

const (
	// SyncAlways fsyncs every durable state change before RPC response or broadcast (default, Raft Figure 2 safe).
	// Concurrent SaveState callers automatically coalesce into a single batched write + fsync without weakening durability.
	SyncAlways SyncPolicy = "always"
	// SyncGroupCommit explicitly selects work-conserving leader-follower batched fsync durability (Raft Figure 2 safe).
	SyncGroupCommit SyncPolicy = "group_commit"
	// SyncBatch flushes writes to the OS page cache and fsyncs on explicit Sync(), SaveSnapshot(), or Close().
	SyncBatch SyncPolicy = "batch"
)

const (
	walMagicHeader          = "RWFTWAL1"
	walFrameHeaderSize      = 9 // [kind:1][length:4][crc32c:4]
	defaultMaxWALFrameBytes = 64 << 20

	// Legacy JSON WAL frame kinds (retained for 100% backward-compatible WAL replay).
	walRecordHardState       = byte(1)
	walRecordAppendEntries   = byte(2)
	walRecordTruncateFromIdx = byte(3)

	// Zero-reflection binary WAL frame kinds.
	walRecordHardStateBin     = byte(4)
	walRecordAppendEntriesBin = byte(5)

	logEntryFlagHasCommand = byte(1 << 0)
)

var (
	crc32cTable = crc32.MakeTable(crc32.Castagnoli)

	inProcDirLocksMu sync.Mutex
	inProcDirLocks   = make(map[string]struct{})

	walBufPool = sync.Pool{
		New: func() any {
			return bytes.NewBuffer(make([]byte, 0, 4096))
		},
	}
)

// Storage persists Raft HardState, compacted Snapshots, and uncompacted LogEntries.
type Storage interface {
	LoadState() (HardState, Snapshot, []LogEntry, error)
	SaveState(hs *HardState, appendEntries []LogEntry, truncateFromIndex uint64) error
	SaveSnapshot(hs HardState, snap Snapshot, retained []LogEntry) error
	Sync() error
	Close() error
}

// WALOptions configures file-backed Raft WALStorage.
type WALOptions struct {
	SyncPolicy    SyncPolicy
	MaxFrameBytes uint32
	ReadOnly      bool
}

func (o WALOptions) withDefaults() WALOptions {
	if o.SyncPolicy == "" {
		o.SyncPolicy = SyncAlways
	}
	if o.MaxFrameBytes == 0 {
		o.MaxFrameBytes = defaultMaxWALFrameBytes
	}
	return o
}

func (o WALOptions) requiresSyncPerWrite() bool {
	return o.SyncPolicy == SyncAlways || o.SyncPolicy == SyncGroupCommit
}

// WALStats reports operational counters and crash-recovery telemetry for WALStorage.
type WALStats struct {
	FramesRead           int64 `json:"frames_read"`
	FramesWritten        int64 `json:"frames_written"`
	SyncsTotal           int64 `json:"syncs_total"`
	GroupCommitsTotal    int64 `json:"group_commits_total,omitempty"`
	BatchedRequestsTotal int64 `json:"batched_requests_total,omitempty"`
	SnapshotsSaved       int64 `json:"snapshots_saved"`
	RecoveredTornTail    bool  `json:"recovered_torn_tail"`
	TruncatedTailBytes   int64 `json:"truncated_tail_bytes"`
	FileBytes            int64 `json:"file_bytes"`
}

// WALInspection summarizes the recovered durable state of a Raft WAL directory.
type WALInspection struct {
	Dir              string           `json:"dir"`
	HasSnapshot      bool             `json:"has_snapshot"`
	SnapshotMetadata SnapshotMetadata `json:"snapshot_metadata"`
	HardState        HardState        `json:"hard_state"`
	LogCount         int              `json:"log_count"`
	FirstLogIndex    uint64           `json:"first_log_index,omitempty"`
	LastLogIndex     uint64           `json:"last_log_index,omitempty"`
	LastLogTerm      uint64           `json:"last_log_term,omitempty"`
	Stats            WALStats         `json:"stats"`
}

type diskSnapshotEnvelope struct {
	CRC32C   uint32   `json:"crc32c"`
	Snapshot Snapshot `json:"snapshot"`
}

type walWriteTicket struct {
	encodedFrames []byte
	frameCount    int64
	done          chan struct{}
	err           error
}

// WALStorage is a zero-dependency, CRC32C-framed, single-writer Raft write-ahead log and atomic snapshot store
// supporting binary frame encoding, streaming replay, and work-conserving leader-follower group commit.
type WALStorage struct {
	mu                   sync.Mutex
	dir                  string
	opts                 WALOptions
	lockFile             *os.File
	walFile              *os.File
	walOffset            int64
	closed               bool
	framesRead           atomic.Int64
	framesWritten        atomic.Int64
	syncsTotal           atomic.Int64
	groupCommitsTotal    atomic.Int64
	batchedRequestsTotal atomic.Int64
	snapshotsSaved       atomic.Int64
	recoveredTornTail    bool
	truncatedTailBytes   int64

	batchMu      sync.Mutex
	batchRunning bool
	pendingQueue []*walWriteTicket
}

// OpenWALStorage opens or creates a durable Raft storage directory with single-writer flock protection.
func OpenWALStorage(dir string, opts ...WALOptions) (*WALStorage, error) {
	var cfg WALOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg = cfg.withDefaults()

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}

	if cfg.ReadOnly {
		if st, err := os.Stat(absDir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("raft wal: directory %q not accessible: %w", absDir, err)
		}
		return &WALStorage{
			dir:  absDir,
			opts: cfg,
		}, nil
	}

	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, err
	}

	inProcDirLocksMu.Lock()
	if _, busy := inProcDirLocks[absDir]; busy {
		inProcDirLocksMu.Unlock()
		return nil, ErrStorageLocked
	}
	inProcDirLocks[absDir] = struct{}{}
	inProcDirLocksMu.Unlock()

	releaseInProc := func() {
		inProcDirLocksMu.Lock()
		delete(inProcDirLocks, absDir)
		inProcDirLocksMu.Unlock()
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

	ws := &WALStorage{
		dir:      absDir,
		opts:     cfg,
		lockFile: lf,
	}
	if err := ws.openOrInitWALLocked(); err != nil {
		_ = unlockFile(lf)
		_ = lf.Close()
		releaseInProc()
		return nil, err
	}
	return ws, nil
}

func (ws *WALStorage) walPath() string {
	return filepath.Join(ws.dir, "raft.wal")
}

func (ws *WALStorage) snapshotPath() string {
	return filepath.Join(ws.dir, "snapshot.json")
}

func (ws *WALStorage) openOrInitWALLocked() error {
	f, err := os.OpenFile(ws.walPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	size := info.Size()
	if size == 0 {
		if _, err := f.Write([]byte(walMagicHeader)); err != nil {
			_ = f.Close()
			return err
		}
		size = int64(len(walMagicHeader))
		if ws.opts.requiresSyncPerWrite() {
			if err := f.Sync(); err != nil {
				_ = f.Close()
				return err
			}
			ws.syncsTotal.Add(1)
		}
	} else if size < int64(len(walMagicHeader)) {
		partial := make([]byte, size)
		_, _ = f.ReadAt(partial, 0)
		if strings.HasPrefix(walMagicHeader, string(partial)) || isAllZeroBytes(partial) {
			if err := f.Truncate(0); err != nil {
				_ = f.Close()
				return err
			}
			if _, err := f.Seek(0, 0); err != nil {
				_ = f.Close()
				return err
			}
			if _, err := f.Write([]byte(walMagicHeader)); err != nil {
				_ = f.Close()
				return err
			}
			ws.recoveredTornTail = true
			ws.truncatedTailBytes += size
			size = int64(len(walMagicHeader))
		} else {
			_ = f.Close()
			return ErrCorruptWAL
		}
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return err
	}
	ws.walFile = f
	ws.walOffset = size
	return nil
}

func stringsHasWalMagic(b []byte) bool {
	return len(b) >= len(walMagicHeader) && string(b[:len(walMagicHeader)]) == walMagicHeader
}

func isAllZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return len(b) > 0
}

func isRemainingFileZero(f *os.File, startOffset, fileLen int64) (bool, error) {
	rem := fileLen - startOffset
	if rem <= 0 {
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

func computeFrameCRC(kind byte, payload []byte) uint32 {
	var kindArr [1]byte
	kindArr[0] = kind
	crc := crc32.Update(0, crc32cTable, kindArr[:])
	return crc32.Update(crc, crc32cTable, payload)
}

func appendEncodedWALFrame(dst *bytes.Buffer, kind byte, payload []byte) {
	var hdr [walFrameHeaderSize]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	binary.BigEndian.PutUint32(hdr[5:9], computeFrameCRC(kind, payload))
	dst.Write(hdr[:])
	dst.Write(payload)
}

func appendHardStateBinFrame(dst *bytes.Buffer, hs HardState) {
	payloadLen := 8 + 8 + 4 + len(hs.VotedFor)
	var hdr [walFrameHeaderSize + 20]byte
	var payload []byte
	if payloadLen <= 256 {
		var stackBuf [256]byte
		payload = stackBuf[:payloadLen]
	} else {
		payload = make([]byte, payloadLen)
	}
	binary.BigEndian.PutUint64(payload[0:8], hs.Term)
	binary.BigEndian.PutUint64(payload[8:16], hs.CommitIndex)
	binary.BigEndian.PutUint32(payload[16:20], uint32(len(hs.VotedFor)))
	copy(payload[20:], hs.VotedFor)

	hdr[0] = walRecordHardStateBin
	binary.BigEndian.PutUint32(hdr[1:5], uint32(payloadLen))
	binary.BigEndian.PutUint32(hdr[5:9], computeFrameCRC(walRecordHardStateBin, payload))
	dst.Write(hdr[:walFrameHeaderSize])
	dst.Write(payload)
}

func decodeHardStateBin(payload []byte) (HardState, error) {
	if len(payload) < 20 {
		return HardState{}, fmt.Errorf("short binary HardState (%d bytes)", len(payload))
	}
	term := binary.BigEndian.Uint64(payload[0:8])
	commitIdx := binary.BigEndian.Uint64(payload[8:16])
	vfLen := binary.BigEndian.Uint32(payload[16:20])
	if uint64(len(payload)-20) != uint64(vfLen) {
		return HardState{}, fmt.Errorf("binary HardState length mismatch")
	}
	var votedFor string
	if vfLen > 0 {
		votedFor = string(payload[20 : 20+vfLen])
	}
	return HardState{
		Term:        term,
		VotedFor:    votedFor,
		CommitIndex: commitIdx,
	}, nil
}

func encodedLogEntriesBinSize(entries []LogEntry) int {
	total := 4 // uint32 entry count
	for i := range entries {
		e := &entries[i]
		// [Index:8][Term:8][Timestamp:8][Flags:1][TypeLen:2][Type][KeyLen:4][Key][CmdLen:4][Cmd]
		total += 8 + 8 + 8 + 1 + 2 + len(e.Type) + 4 + len(e.Key) + 4 + len(e.Command)
	}
	return total
}

func marshalLogEntriesBin(entries []LogEntry) []byte {
	payload := make([]byte, encodedLogEntriesBinSize(entries))
	binary.BigEndian.PutUint32(payload[0:4], uint32(len(entries)))
	off := 4
	for i := range entries {
		e := &entries[i]
		binary.BigEndian.PutUint64(payload[off:off+8], e.Index)
		binary.BigEndian.PutUint64(payload[off+8:off+16], e.Term)
		binary.BigEndian.PutUint64(payload[off+16:off+24], uint64(e.TimestampUnixNano))
		var flags byte
		if e.Command != nil {
			flags |= logEntryFlagHasCommand
		}
		payload[off+24] = flags
		off += 25

		binary.BigEndian.PutUint16(payload[off:off+2], uint16(len(e.Type)))
		off += 2
		copy(payload[off:off+len(e.Type)], e.Type)
		off += len(e.Type)

		binary.BigEndian.PutUint32(payload[off:off+4], uint32(len(e.Key)))
		off += 4
		copy(payload[off:off+len(e.Key)], e.Key)
		off += len(e.Key)

		binary.BigEndian.PutUint32(payload[off:off+4], uint32(len(e.Command)))
		off += 4
		copy(payload[off:off+len(e.Command)], e.Command)
		off += len(e.Command)
	}
	return payload
}

func decodeLogEntriesBin(payload []byte) ([]LogEntry, error) {
	if len(payload) < 4 {
		return nil, fmt.Errorf("short binary LogEntry batch (%d bytes)", len(payload))
	}
	count := binary.BigEndian.Uint32(payload[0:4])
	if count > uint32(len(payload)/35)+1 {
		return nil, fmt.Errorf("corrupt binary LogEntry count %d", count)
	}
	entries := make([]LogEntry, 0, count)
	off := 4
	for i := uint32(0); i < count; i++ {
		if len(payload)-off < 27 {
			return nil, fmt.Errorf("truncated binary LogEntry header at %d", off)
		}
		idx := binary.BigEndian.Uint64(payload[off : off+8])
		term := binary.BigEndian.Uint64(payload[off+8 : off+16])
		ts := int64(binary.BigEndian.Uint64(payload[off+16 : off+24]))
		flags := payload[off+24]
		typeLen := int(binary.BigEndian.Uint16(payload[off+25 : off+27]))
		off += 27

		if len(payload)-off < typeLen+4 {
			return nil, fmt.Errorf("truncated binary LogEntry type at %d", off)
		}
		entryType := LogEntryType(payload[off : off+typeLen])
		off += typeLen

		keyLen := int(binary.BigEndian.Uint32(payload[off : off+4]))
		off += 4
		if keyLen < 0 || len(payload)-off < keyLen+4 {
			return nil, fmt.Errorf("truncated binary LogEntry key at %d", off)
		}
		var key string
		if keyLen > 0 {
			key = string(payload[off : off+keyLen])
		}
		off += keyLen

		cmdLen := int(binary.BigEndian.Uint32(payload[off : off+4]))
		off += 4
		if cmdLen < 0 || len(payload)-off < cmdLen {
			return nil, fmt.Errorf("truncated binary LogEntry command at %d", off)
		}
		var cmd []byte
		if cmdLen > 0 {
			cmd = make([]byte, cmdLen)
			copy(cmd, payload[off:off+cmdLen])
		} else if flags&logEntryFlagHasCommand != 0 {
			cmd = []byte{}
		}
		off += cmdLen

		entries = append(entries, LogEntry{
			Index:             idx,
			Term:              term,
			Type:              entryType,
			Key:               key,
			Command:           cmd,
			TimestampUnixNano: ts,
		})
	}
	if off != len(payload) {
		return nil, fmt.Errorf("trailing %d bytes in binary LogEntry batch", len(payload)-off)
	}
	return entries, nil
}

func computeSnapshotCRC(snap Snapshot) (uint32, error) {
	metaBytes, err := json.Marshal(snap.Metadata)
	if err != nil {
		return 0, err
	}
	crc := crc32.Update(0, crc32cTable, metaBytes)
	crc = crc32.Update(crc, crc32cTable, snap.Data)
	return crc, nil
}

func (ws *WALStorage) loadSnapshotLocked() (Snapshot, bool, error) {
	raw, err := os.ReadFile(ws.snapshotPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Snapshot{}, false, nil
		}
		return Snapshot{}, false, err
	}
	var env diskSnapshotEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Snapshot{}, false, fmt.Errorf("%w: invalid snapshot JSON: %v", ErrCorruptWAL, err)
	}
	wantCRC, err := computeSnapshotCRC(env.Snapshot)
	if err != nil {
		return Snapshot{}, false, err
	}
	if env.CRC32C != wantCRC {
		return Snapshot{}, false, fmt.Errorf("%w: snapshot CRC mismatch", ErrCorruptWAL)
	}
	return env.Snapshot, true, nil
}

// LoadState streams the durable Snapshot and WAL frames via buffered I/O without loading the entire
// WAL file onto the heap, truncating any incomplete torn tail frame on writable open.
func (ws *WALStorage) LoadState() (HardState, Snapshot, []LogEntry, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.closed {
		return HardState{}, Snapshot{}, nil, ErrNodeClosed
	}

	snap, _, err := ws.loadSnapshotLocked()
	if err != nil {
		return HardState{}, Snapshot{}, nil, err
	}
	var hs HardState
	if snap.Metadata.LastIncludedIndex > 0 {
		hs.CommitIndex = snap.Metadata.LastIncludedIndex
	}

	f, err := os.Open(ws.walPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && ws.opts.ReadOnly {
			return hs, snap, nil, nil
		}
		return HardState{}, Snapshot{}, nil, err
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil {
		return HardState{}, Snapshot{}, nil, err
	}
	fileLen := st.Size()
	if fileLen == 0 {
		return hs, snap, nil, nil
	}

	br := bufio.NewReaderSize(f, 64<<10)
	var magicBuf [len(walMagicHeader)]byte
	if _, err := io.ReadFull(br, magicBuf[:]); err != nil {
		return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: invalid WAL magic header", ErrCorruptWAL)
	}
	if !stringsHasWalMagic(magicBuf[:]) {
		return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: invalid WAL magic header", ErrCorruptWAL)
	}

	var (
		entries    []LogEntry
		offset     = int64(len(walMagicHeader))
		frames     int64
		hdr        [walFrameHeaderSize]byte
		payloadBuf []byte
	)

	applyBatch := func(batch []LogEntry, clone bool) {
		for i := range batch {
			e := batch[i]
			if e.Index <= snap.Metadata.LastIncludedIndex {
				continue
			}
			for len(entries) > 0 && entries[len(entries)-1].Index >= e.Index {
				entries = entries[:len(entries)-1]
			}
			if clone {
				entries = append(entries, cloneLogEntry(e))
			} else {
				entries = append(entries, e)
			}
		}
	}

	for offset < fileLen {
		rem := fileLen - offset
		if rem < walFrameHeaderSize {
			if err := ws.truncateTornTailLocked(offset, rem); err != nil {
				return HardState{}, Snapshot{}, nil, err
			}
			break
		}
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if err := ws.truncateTornTailLocked(offset, rem); err != nil {
				return HardState{}, Snapshot{}, nil, err
			}
			break
		}
		if isAllZeroBytes(hdr[:]) {
			allZero, zErr := isRemainingFileZero(f, offset, fileLen)
			if zErr != nil {
				return HardState{}, Snapshot{}, nil, zErr
			}
			if allZero {
				if err := ws.truncateTornTailLocked(offset, rem); err != nil {
					return HardState{}, Snapshot{}, nil, err
				}
				break
			}
		}

		kind := hdr[0]
		payloadLen := binary.BigEndian.Uint32(hdr[1:5])
		wantCRC := binary.BigEndian.Uint32(hdr[5:9])
		if payloadLen > ws.opts.MaxFrameBytes {
			return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: frame length %d exceeds max %d", ErrCorruptWAL, payloadLen, ws.opts.MaxFrameBytes)
		}
		frameEnd := offset + walFrameHeaderSize + int64(payloadLen)
		if frameEnd > fileLen {
			if err := ws.truncateTornTailLocked(offset, rem); err != nil {
				return HardState{}, Snapshot{}, nil, err
			}
			break
		}

		if cap(payloadBuf) < int(payloadLen) {
			payloadBuf = make([]byte, payloadLen)
		} else {
			payloadBuf = payloadBuf[:payloadLen]
		}
		if _, err := io.ReadFull(br, payloadBuf); err != nil {
			if err := ws.truncateTornTailLocked(offset, rem); err != nil {
				return HardState{}, Snapshot{}, nil, err
			}
			break
		}
		if gotCRC := computeFrameCRC(kind, payloadBuf); gotCRC != wantCRC {
			return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: frame CRC mismatch at offset %d", ErrCorruptWAL, offset)
		}

		switch kind {
		case walRecordHardState:
			var recHS HardState
			if err := json.Unmarshal(payloadBuf, &recHS); err != nil {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: decode HardState: %v", ErrCorruptWAL, err)
			}
			hs = recHS

		case walRecordHardStateBin:
			recHS, err := decodeHardStateBin(payloadBuf)
			if err != nil {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: decode binary HardState: %v", ErrCorruptWAL, err)
			}
			hs = recHS

		case walRecordAppendEntries:
			var batch []LogEntry
			if err := json.Unmarshal(payloadBuf, &batch); err != nil {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: decode LogEntry batch: %v", ErrCorruptWAL, err)
			}
			applyBatch(batch, true)

		case walRecordAppendEntriesBin:
			batch, err := decodeLogEntriesBin(payloadBuf)
			if err != nil {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: decode binary LogEntry batch: %v", ErrCorruptWAL, err)
			}
			applyBatch(batch, false)

		case walRecordTruncateFromIdx:
			if len(payloadBuf) != 8 {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: invalid truncate payload length %d", ErrCorruptWAL, len(payloadBuf))
			}
			fromIdx := binary.BigEndian.Uint64(payloadBuf)
			cut := len(entries)
			for cut > 0 && entries[cut-1].Index >= fromIdx {
				cut--
			}
			entries = entries[:cut]

		default:
			return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: unknown record kind %d at offset %d", ErrCorruptWAL, kind, offset)
		}

		frames++
		offset = frameEnd
	}
	ws.framesRead.Store(frames)
	if !ws.opts.ReadOnly {
		ws.walOffset = offset
	}
	return hs, snap, entries, nil
}

func (ws *WALStorage) truncateTornTailLocked(validOffset int64, dropped int64) error {
	ws.recoveredTornTail = true
	ws.truncatedTailBytes += dropped
	if ws.opts.ReadOnly || ws.walFile == nil {
		return nil
	}
	if err := ws.walFile.Truncate(validOffset); err != nil {
		return err
	}
	if _, err := ws.walFile.Seek(validOffset, io.SeekStart); err != nil {
		return err
	}
	ws.walOffset = validOffset
	if ws.opts.requiresSyncPerWrite() {
		if err := ws.walFile.Sync(); err != nil {
			return err
		}
		ws.syncsTotal.Add(1)
	}
	return nil
}

func (ws *WALStorage) encodeStateFrames(buf *bytes.Buffer, hs *HardState, appendEntries []LogEntry, truncateFromIndex uint64) (int64, error) {
	var written int64
	if truncateFromIndex > 0 {
		var p [8]byte
		binary.BigEndian.PutUint64(p[:], truncateFromIndex)
		appendEncodedWALFrame(buf, walRecordTruncateFromIdx, p[:])
		written++
	}
	if len(appendEntries) > 0 {
		rawEntries := marshalLogEntriesBin(appendEntries)
		if uint32(len(rawEntries)) > ws.opts.MaxFrameBytes {
			return 0, fmt.Errorf("raft wal: entry batch %d bytes exceeds max frame %d", len(rawEntries), ws.opts.MaxFrameBytes)
		}
		appendEncodedWALFrame(buf, walRecordAppendEntriesBin, rawEntries)
		written++
	}
	if hs != nil {
		appendHardStateBinFrame(buf, *hs)
		written++
	}
	return written, nil
}

// SaveState atomically appends log truncations, log entries, and/or HardState to the WAL and syncs per SyncPolicy.
// Under SyncAlways and SyncGroupCommit, concurrent callers coalesce via work-conserving leader-follower group commit
// into a single contiguous write + fsync before returning.
func (ws *WALStorage) SaveState(hs *HardState, appendEntries []LogEntry, truncateFromIndex uint64) error {
	if ws.opts.ReadOnly {
		return errors.New("raft wal: storage opened read-only")
	}
	if hs == nil && len(appendEntries) == 0 && truncateFromIndex == 0 {
		ws.mu.Lock()
		closed := ws.closed
		ro := ws.walFile == nil
		ws.mu.Unlock()
		if closed {
			return ErrNodeClosed
		}
		if ro {
			return errors.New("raft wal: storage opened read-only")
		}
		return nil
	}

	buf := walBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	written, encErr := ws.encodeStateFrames(buf, hs, appendEntries, truncateFromIndex)
	if encErr != nil {
		walBufPool.Put(buf)
		return encErr
	}

	// Non-sync batch mode writes directly under ws.mu without waiting for fsync.
	if !ws.opts.requiresSyncPerWrite() {
		defer walBufPool.Put(buf)
		ws.mu.Lock()
		defer ws.mu.Unlock()
		if ws.closed {
			return ErrNodeClosed
		}
		if ws.walFile == nil {
			return errors.New("raft wal: storage opened read-only")
		}
		startPos := ws.walOffset
		n, err := ws.walFile.Write(buf.Bytes())
		if err != nil {
			_ = ws.walFile.Truncate(startPos)
			_, _ = ws.walFile.Seek(startPos, io.SeekStart)
			return fmt.Errorf("%w: %v", ErrStorageSync, err)
		}
		ws.walOffset += int64(n)
		ws.framesWritten.Add(written)
		return nil
	}

	ws.batchMu.Lock()
	if !ws.batchRunning {
		// Uncontended fast path: become group leader inline with 0 channel allocations.
		ws.batchRunning = true
		ws.batchMu.Unlock()

		myErr := ws.flushSingleOrBatch(buf.Bytes(), written, nil)
		walBufPool.Put(buf)

		ws.drainGroupCommitWaves()
		return myErr
	}

	// Contended path: copy encoded bytes so buf can return to pool, then wait for next group wave.
	frameCopy := make([]byte, buf.Len())
	copy(frameCopy, buf.Bytes())
	walBufPool.Put(buf)

	ticket := &walWriteTicket{
		encodedFrames: frameCopy,
		frameCount:    written,
		done:          make(chan struct{}),
	}
	ws.pendingQueue = append(ws.pendingQueue, ticket)
	ws.batchMu.Unlock()

	<-ticket.done
	return ticket.err
}

func (ws *WALStorage) drainGroupCommitWaves() {
	for {
		ws.batchMu.Lock()
		if len(ws.pendingQueue) == 0 {
			ws.batchRunning = false
			ws.batchMu.Unlock()
			return
		}
		wave := ws.pendingQueue
		ws.pendingQueue = nil
		ws.batchMu.Unlock()

		_ = ws.flushSingleOrBatch(nil, 0, wave)
		for _, t := range wave {
			close(t.done)
		}
	}
}

func (ws *WALStorage) flushSingleOrBatch(leadBytes []byte, leadFrames int64, followers []*walWriteTicket) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	failAll := func(err error) error {
		for _, t := range followers {
			t.err = err
		}
		return err
	}

	if ws.closed {
		return failAll(ErrNodeClosed)
	}
	if ws.walFile == nil {
		return failAll(errors.New("raft wal: storage opened read-only"))
	}

	totalRequests := len(followers)
	if len(leadBytes) > 0 {
		totalRequests++
	}

	startPos := ws.walOffset
	var totalFrames int64
	var writeBytes []byte
	var combinedBuf *bytes.Buffer

	if len(followers) == 0 {
		writeBytes = leadBytes
		totalFrames = leadFrames
	} else {
		combinedBuf = walBufPool.Get().(*bytes.Buffer)
		combinedBuf.Reset()
		defer walBufPool.Put(combinedBuf)
		if len(leadBytes) > 0 {
			combinedBuf.Write(leadBytes)
			totalFrames += leadFrames
		}
		for _, t := range followers {
			combinedBuf.Write(t.encodedFrames)
			totalFrames += t.frameCount
		}
		writeBytes = combinedBuf.Bytes()
	}

	n, err := ws.walFile.Write(writeBytes)
	if err != nil {
		_ = ws.walFile.Truncate(startPos)
		_, _ = ws.walFile.Seek(startPos, io.SeekStart)
		return failAll(fmt.Errorf("%w: %v", ErrStorageSync, err))
	}
	if err := ws.walFile.Sync(); err != nil {
		_ = ws.walFile.Truncate(startPos)
		_, _ = ws.walFile.Seek(startPos, io.SeekStart)
		return failAll(fmt.Errorf("%w: %v", ErrStorageSync, err))
	}

	ws.walOffset += int64(n)
	ws.framesWritten.Add(totalFrames)
	ws.syncsTotal.Add(1)
	if totalRequests > 1 {
		ws.groupCommitsTotal.Add(1)
		ws.batchedRequestsTotal.Add(int64(totalRequests))
	}
	return nil
}

// SaveSnapshot atomically writes the compacted Snapshot and compacts the WAL down to hs + retained entries.
func (ws *WALStorage) SaveSnapshot(hs HardState, snap Snapshot, retained []LogEntry) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.closed {
		return ErrNodeClosed
	}
	if ws.opts.ReadOnly || ws.walFile == nil {
		return errors.New("raft wal: storage opened read-only")
	}

	snapCRC, err := computeSnapshotCRC(snap)
	if err != nil {
		return err
	}
	rawSnap, err := json.Marshal(diskSnapshotEnvelope{
		CRC32C:   snapCRC,
		Snapshot: snap,
	})
	if err != nil {
		return err
	}

	tmpSnapPath := ws.snapshotPath() + ".tmp"
	if err := writeAndSyncFile(tmpSnapPath, rawSnap); err != nil {
		return fmt.Errorf("%w: snapshot write: %v", ErrStorageSync, err)
	}
	if err := os.Rename(tmpSnapPath, ws.snapshotPath()); err != nil {
		return fmt.Errorf("%w: snapshot rename: %v", ErrStorageSync, err)
	}

	// Build compacted WAL containing magic + binary HardState + binary retained log entries
	walBuf := walBufPool.Get().(*bytes.Buffer)
	walBuf.Reset()
	defer walBufPool.Put(walBuf)

	walBuf.WriteString(walMagicHeader)
	newFrames, err := ws.encodeStateFrames(walBuf, &hs, retained, 0)
	if err != nil {
		return err
	}

	tmpWALPath := ws.walPath() + ".tmp"
	if err := writeAndSyncFile(tmpWALPath, walBuf.Bytes()); err != nil {
		return fmt.Errorf("%w: compacted WAL write: %v", ErrStorageSync, err)
	}
	newSize := int64(walBuf.Len())
	_ = ws.walFile.Close()
	ws.walFile = nil
	if err := os.Rename(tmpWALPath, ws.walPath()); err != nil {
		return fmt.Errorf("%w: compacted WAL rename: %v", ErrStorageSync, err)
	}
	f, err := os.OpenFile(ws.walPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("%w: reopen WAL: %v", ErrStorageSync, err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return err
	}
	ws.walFile = f
	ws.walOffset = newSize
	ws.framesWritten.Add(newFrames)
	ws.snapshotsSaved.Add(1)
	ws.syncsTotal.Add(2)
	syncDirBestEffort(ws.dir)
	return nil
}

func writeAndSyncFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

func syncDirBestEffort(dir string) {
	df, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = df.Sync()
	_ = df.Close()
}

// Sync explicitly fsyncs the underlying WAL file.
func (ws *WALStorage) Sync() error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.closed {
		return ErrNodeClosed
	}
	if ws.walFile == nil {
		return nil
	}
	if err := ws.walFile.Sync(); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	ws.syncsTotal.Add(1)
	return nil
}

// Stats returns point-in-time WAL telemetry and crash-recovery metrics.
func (ws *WALStorage) Stats() WALStats {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	size := ws.walOffset
	if ws.opts.ReadOnly || ws.walFile == nil {
		if info, err := os.Stat(ws.walPath()); err == nil {
			size = info.Size()
		}
	}
	return WALStats{
		FramesRead:           ws.framesRead.Load(),
		FramesWritten:        ws.framesWritten.Load(),
		SyncsTotal:           ws.syncsTotal.Load(),
		GroupCommitsTotal:    ws.groupCommitsTotal.Load(),
		BatchedRequestsTotal: ws.batchedRequestsTotal.Load(),
		SnapshotsSaved:       ws.snapshotsSaved.Load(),
		RecoveredTornTail:    ws.recoveredTornTail,
		TruncatedTailBytes:   ws.truncatedTailBytes,
		FileBytes:            size,
	}
}

// Close fsyncs and closes the WAL file and releases the exclusive directory lock.
func (ws *WALStorage) Close() error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.closed {
		return nil
	}
	ws.closed = true
	var firstErr error
	if ws.walFile != nil {
		if err := ws.walFile.Sync(); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := ws.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		ws.walFile = nil
	}
	if ws.lockFile != nil {
		_ = unlockFile(ws.lockFile)
		if err := ws.lockFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		ws.lockFile = nil
		inProcDirLocksMu.Lock()
		delete(inProcDirLocks, ws.dir)
		inProcDirLocksMu.Unlock()
	}
	return firstErr
}

// InspectWALDir inspects a Raft durable storage directory in read-only mode without taking a writer lock.
func InspectWALDir(dir string) (WALInspection, error) {
	ws, err := OpenWALStorage(dir, WALOptions{ReadOnly: true})
	if err != nil {
		return WALInspection{}, err
	}
	defer ws.Close()
	hs, snap, entries, err := ws.LoadState()
	if err != nil {
		return WALInspection{}, err
	}
	out := WALInspection{
		Dir:              ws.dir,
		HasSnapshot:      snap.Metadata.LastIncludedIndex > 0 || len(snap.Data) > 0,
		SnapshotMetadata: snap.Metadata,
		HardState:        hs,
		LogCount:         len(entries),
		Stats:            ws.Stats(),
	}
	if len(entries) > 0 {
		out.FirstLogIndex = entries[0].Index
		out.LastLogIndex = entries[len(entries)-1].Index
		out.LastLogTerm = entries[len(entries)-1].Term
	}
	return out, nil
}
