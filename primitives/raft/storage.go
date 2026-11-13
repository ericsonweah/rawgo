package raft

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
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
	SyncAlways SyncPolicy = "always"
	// SyncBatch flushes writes to the OS page cache and fsyncs on explicit Sync(), SaveSnapshot(), or Close().
	SyncBatch SyncPolicy = "batch"
)

const (
	walMagicHeader            = "RWFTWAL1"
	walFrameHeaderSize        = 9 // [kind:1][length:4][crc32c:4]
	defaultMaxWALFrameBytes   = 64 << 20
	walRecordHardState        = byte(1)
	walRecordAppendEntries    = byte(2)
	walRecordTruncateFromIdx  = byte(3)
)

var (
	crc32cTable = crc32.MakeTable(crc32.Castagnoli)

	inProcDirLocksMu sync.Mutex
	inProcDirLocks   = make(map[string]struct{})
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

// WALStats reports operational counters and crash-recovery telemetry for WALStorage.
type WALStats struct {
	FramesRead         int64 `json:"frames_read"`
	FramesWritten      int64 `json:"frames_written"`
	SyncsTotal         int64 `json:"syncs_total"`
	SnapshotsSaved     int64 `json:"snapshots_saved"`
	RecoveredTornTail  bool  `json:"recovered_torn_tail"`
	TruncatedTailBytes int64 `json:"truncated_tail_bytes"`
	FileBytes          int64 `json:"file_bytes"`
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

// WALStorage is a zero-dependency, CRC32C-framed, single-writer Raft write-ahead log and atomic snapshot store.
type WALStorage struct {
	mu                 sync.Mutex
	dir                string
	opts               WALOptions
	lockFile           *os.File
	walFile            *os.File
	closed             bool
	framesRead         atomic.Int64
	framesWritten      atomic.Int64
	syncsTotal         atomic.Int64
	snapshotsSaved     atomic.Int64
	recoveredTornTail  bool
	truncatedTailBytes int64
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
	if info.Size() == 0 {
		if _, err := f.Write([]byte(walMagicHeader)); err != nil {
			_ = f.Close()
			return err
		}
		if ws.opts.SyncPolicy == SyncAlways {
			if err := f.Sync(); err != nil {
				_ = f.Close()
				return err
			}
			ws.syncsTotal.Add(1)
		}
	} else if info.Size() < int64(len(walMagicHeader)) {
		var partial = make([]byte, info.Size())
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
			ws.truncatedTailBytes += info.Size()
		} else {
			_ = f.Close()
			return ErrCorruptWAL
		}
	}
	if _, err := f.Seek(0, 2); err != nil {
		_ = f.Close()
		return err
	}
	ws.walFile = f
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

func computeFrameCRC(kind byte, payload []byte) uint32 {
	crc := crc32.Update(0, crc32cTable, []byte{kind})
	return crc32.Update(crc, crc32cTable, payload)
}

func encodeWALFrame(kind byte, payload []byte) []byte {
	frame := make([]byte, walFrameHeaderSize+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	binary.BigEndian.PutUint32(frame[5:9], computeFrameCRC(kind, payload))
	copy(frame[walFrameHeaderSize:], payload)
	return frame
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

// LoadState replays the durable Snapshot and WAL frames, truncating any incomplete torn tail frame on writable open.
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

	raw, err := os.ReadFile(ws.walPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && ws.opts.ReadOnly {
			return hs, snap, nil, nil
		}
		return HardState{}, Snapshot{}, nil, err
	}
	if len(raw) == 0 {
		return hs, snap, nil, nil
	}
	if !stringsHasWalMagic(raw) {
		return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: invalid WAL magic header", ErrCorruptWAL)
	}

	var entries []LogEntry
	offset := int64(len(walMagicHeader))
	fileLen := int64(len(raw))
	var frames int64

	for offset < fileLen {
		rem := fileLen - offset
		if isAllZeroBytes(raw[offset:]) {
			if err := ws.truncateTornTailLocked(offset, rem); err != nil {
				return HardState{}, Snapshot{}, nil, err
			}
			break
		}
		if rem < walFrameHeaderSize {
			if err := ws.truncateTornTailLocked(offset, rem); err != nil {
				return HardState{}, Snapshot{}, nil, err
			}
			break
		}
		hdr := raw[offset : offset+walFrameHeaderSize]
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
		payload := raw[offset+walFrameHeaderSize : frameEnd]
		if gotCRC := computeFrameCRC(kind, payload); gotCRC != wantCRC {
			return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: frame CRC mismatch at offset %d", ErrCorruptWAL, offset)
		}

		switch kind {
		case walRecordHardState:
			var recHS HardState
			if err := json.Unmarshal(payload, &recHS); err != nil {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: decode HardState: %v", ErrCorruptWAL, err)
			}
			hs = recHS

		case walRecordAppendEntries:
			var batch []LogEntry
			if err := json.Unmarshal(payload, &batch); err != nil {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: decode LogEntry batch: %v", ErrCorruptWAL, err)
			}
			for _, e := range batch {
				if e.Index <= snap.Metadata.LastIncludedIndex {
					continue
				}
				// Replace any existing suffix from e.Index onward if overwritten
				for len(entries) > 0 && entries[len(entries)-1].Index >= e.Index {
					entries = entries[:len(entries)-1]
				}
				entries = append(entries, cloneLogEntry(e))
			}

		case walRecordTruncateFromIdx:
			if len(payload) != 8 {
				return HardState{}, Snapshot{}, nil, fmt.Errorf("%w: invalid truncate payload length %d", ErrCorruptWAL, len(payload))
			}
			fromIdx := binary.BigEndian.Uint64(payload)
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
	if _, err := ws.walFile.Seek(validOffset, 0); err != nil {
		return err
	}
	if ws.opts.SyncPolicy == SyncAlways {
		if err := ws.walFile.Sync(); err != nil {
			return err
		}
		ws.syncsTotal.Add(1)
	}
	return nil
}

// SaveState atomically appends log truncations, log entries, and/or HardState to the WAL and syncs per SyncPolicy.
func (ws *WALStorage) SaveState(hs *HardState, appendEntries []LogEntry, truncateFromIndex uint64) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.closed {
		return ErrNodeClosed
	}
	if ws.opts.ReadOnly || ws.walFile == nil {
		return errors.New("raft wal: storage opened read-only")
	}
	if hs == nil && len(appendEntries) == 0 && truncateFromIndex == 0 {
		return nil
	}

	var buf bytes.Buffer
	var written int64

	if truncateFromIndex > 0 {
		var p [8]byte
		binary.BigEndian.PutUint64(p[:], truncateFromIndex)
		buf.Write(encodeWALFrame(walRecordTruncateFromIdx, p[:]))
		written++
	}
	if len(appendEntries) > 0 {
		rawEntries, err := json.Marshal(appendEntries)
		if err != nil {
			return err
		}
		if uint32(len(rawEntries)) > ws.opts.MaxFrameBytes {
			return fmt.Errorf("raft wal: entry batch %d bytes exceeds max frame %d", len(rawEntries), ws.opts.MaxFrameBytes)
		}
		buf.Write(encodeWALFrame(walRecordAppendEntries, rawEntries))
		written++
	}
	if hs != nil {
		rawHS, err := json.Marshal(hs)
		if err != nil {
			return err
		}
		buf.Write(encodeWALFrame(walRecordHardState, rawHS))
		written++
	}

	if _, err := ws.walFile.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageSync, err)
	}
	ws.framesWritten.Add(written)
	if ws.opts.SyncPolicy == SyncAlways {
		if err := ws.walFile.Sync(); err != nil {
			return fmt.Errorf("%w: %v", ErrStorageSync, err)
		}
		ws.syncsTotal.Add(1)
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

	// Build compacted WAL containing magic + HardState + retained log entries
	var walBuf bytes.Buffer
	walBuf.WriteString(walMagicHeader)
	var newFrames int64
	rawHS, err := json.Marshal(hs)
	if err != nil {
		return err
	}
	walBuf.Write(encodeWALFrame(walRecordHardState, rawHS))
	newFrames++
	if len(retained) > 0 {
		rawEntries, err := json.Marshal(retained)
		if err != nil {
			return err
		}
		walBuf.Write(encodeWALFrame(walRecordAppendEntries, rawEntries))
		newFrames++
	}

	tmpWALPath := ws.walPath() + ".tmp"
	if err := writeAndSyncFile(tmpWALPath, walBuf.Bytes()); err != nil {
		return fmt.Errorf("%w: compacted WAL write: %v", ErrStorageSync, err)
	}
	_ = ws.walFile.Close()
	ws.walFile = nil
	if err := os.Rename(tmpWALPath, ws.walPath()); err != nil {
		return fmt.Errorf("%w: compacted WAL rename: %v", ErrStorageSync, err)
	}
	f, err := os.OpenFile(ws.walPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("%w: reopen WAL: %v", ErrStorageSync, err)
	}
	if _, err := f.Seek(0, 2); err != nil {
		_ = f.Close()
		return err
	}
	ws.walFile = f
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
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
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
	var size int64
	if info, err := os.Stat(ws.walPath()); err == nil {
		size = info.Size()
	}
	return WALStats{
		FramesRead:         ws.framesRead.Load(),
		FramesWritten:      ws.framesWritten.Load(),
		SyncsTotal:         ws.syncsTotal.Load(),
		SnapshotsSaved:     ws.snapshotsSaved.Load(),
		RecoveredTornTail:  ws.recoveredTornTail,
		TruncatedTailBytes: ws.truncatedTailBytes,
		FileBytes:          size,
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
