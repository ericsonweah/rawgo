package discovery

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// PersistenceConfig configures optional single-authority file persistence (WAL + atomic snapshot).
type PersistenceConfig struct {
	// Dir is the directory holding snapshot.bin and wal.log.
	Dir string `json:"dir"`
	// SyncOnWrite controls whether WAL appends and snapshots call fsync before acknowledging mutations.
	// Defaults to true when NewFileStore is called.
	SyncOnWrite bool `json:"sync_on_write"`
	// SnapshotIntervalOps triggers an automatic WAL compaction into snapshot.bin after N WAL entries.
	SnapshotIntervalOps int `json:"snapshot_interval_ops"`
	// TruncateCorruptTail truncates an incomplete or corrupt trailing WAL frame caused by an unclean crash.
	// If false, any corrupt WAL frame aborts recovery with ErrPersistenceFailure.
	TruncateCorruptTail bool `json:"truncate_corrupt_tail"`
	// MarkUnreadyOnRestore ensures persisted instances loaded on restart do NOT automatically become
	// eligible merely because they were loaded from disk. Restored instances have Readiness set to
	// ReadinessUnknown until renewed or explicitly confirmed ready after restart.
	MarkUnreadyOnRestore bool `json:"mark_unready_on_restore"`
	// PruneExpiredOnRestore immediately discards records whose ExpiresAt <= now during recovery.
	PruneExpiredOnRestore bool `json:"prune_expired_on_restore"`
	// RecoveryLeaseCap bounds the maximum remaining lease duration of any restored record on startup.
	RecoveryLeaseCap time.Duration `json:"recovery_lease_cap"`
}

// DefaultPersistenceConfig returns safe persistence defaults for Dir.
func DefaultPersistenceConfig(dir string) PersistenceConfig {
	return PersistenceConfig{
		Dir:                   dir,
		SyncOnWrite:           true,
		SnapshotIntervalOps:   256,
		TruncateCorruptTail:   true,
		MarkUnreadyOnRestore:  true,
		PruneExpiredOnRestore: false,
		RecoveryLeaseCap:      30 * time.Second,
	}
}

// RecoveryReport describes the outcome of loading persisted state from a FileStore.
type RecoveryReport struct {
	RegistryID           string `json:"registry_id"`
	Epoch                uint64 `json:"epoch"`
	Revision             uint64 `json:"revision"`
	LoadedInstances      int    `json:"loaded_instances"`
	ExpiredOnRestore     int    `json:"expired_on_restore"`
	MarkedUnreadyCount   int    `json:"marked_unready_count"`
	WALRecordsReplayed   int    `json:"wal_records_replayed"`
	CorruptTailTruncated bool   `json:"corrupt_tail_truncated"`
	TruncatedBytes       int64  `json:"truncated_bytes"`
}

type walEntryType string

const (
	walUpsert walEntryType = "upsert"
	walDelete walEntryType = "delete"
)

type walRecord struct {
	Type       walEntryType `json:"type"`
	RegistryID string       `json:"registry_id"`
	Epoch      uint64       `json:"epoch"`
	Revision   uint64       `json:"revision"`
	Namespace  string       `json:"namespace,omitempty"`
	Service    string       `json:"service,omitempty"`
	InstanceID string       `json:"instance_id,omitempty"`
	Instance   *Instance    `json:"instance,omitempty"`
}

type snapshotDiskEnvelope struct {
	RegistryID string     `json:"registry_id"`
	Epoch      uint64     `json:"epoch"`
	Revision   uint64     `json:"revision"`
	SavedAt    time.Time  `json:"saved_at"`
	Instances  []Instance `json:"instances"`
	CRC32      uint32     `json:"crc32"`
}

// FileStore implements crash-safe single-authority persistence using a CRC-32 framed
// write-ahead log (wal.log), atomic snapshot compaction (snapshot.json), and single-writer LOCK fencing.
type FileStore struct {
	mu      sync.Mutex
	cfg     PersistenceConfig
	lock    *dirLock
	walFile *os.File
	walOps  int
	closed  bool
}

// NewFileStore opens or creates a FileStore in cfg.Dir and acquires an exclusive single-writer LOCK.
func NewFileStore(cfg PersistenceConfig) (*FileStore, error) {
	if cfg.Dir == "" {
		return nil, newError(CodeInvalidInput, "persistence directory is required", ErrInvalidInput)
	}
	if cfg.SnapshotIntervalOps <= 0 {
		cfg.SnapshotIntervalOps = 256
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, newError(CodePersistenceFailure, fmt.Sprintf("mkdir %s: %v", cfg.Dir, err), ErrPersistenceFailure)
	}
	lock, err := acquireDirLock(cfg.Dir)
	if err != nil {
		return nil, err
	}
	walPath := filepath.Join(cfg.Dir, "wal.log")
	f, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		_ = lock.release()
		return nil, newError(CodePersistenceFailure, fmt.Sprintf("open wal %s: %v", walPath, err), ErrPersistenceFailure)
	}
	return &FileStore{
		cfg:     cfg,
		lock:    lock,
		walFile: f,
	}, nil
}

func (fs *FileStore) snapshotPath() string {
	return filepath.Join(fs.cfg.Dir, "snapshot.json")
}

func (fs *FileStore) walPath() string {
	return filepath.Join(fs.cfg.Dir, "wal.log")
}

// AppendUpsert records an instance creation/update in the WAL before the mutation is acknowledged.
func (fs *FileStore) AppendUpsert(registryID string, epoch, revision uint64, inst Instance) error {
	cp := inst.Clone()
	return fs.appendRecord(walRecord{
		Type:       walUpsert,
		RegistryID: registryID,
		Epoch:      epoch,
		Revision:   revision,
		Namespace:  cp.Namespace,
		Service:    cp.Service,
		InstanceID: cp.InstanceID,
		Instance:   &cp,
	})
}

// AppendDelete records an instance deletion in the WAL before the deletion is acknowledged.
func (fs *FileStore) AppendDelete(registryID string, epoch, revision uint64, namespace, service, instanceID string) error {
	return fs.appendRecord(walRecord{
		Type:       walDelete,
		RegistryID: registryID,
		Epoch:      epoch,
		Revision:   revision,
		Namespace:  namespace,
		Service:    service,
		InstanceID: instanceID,
	})
}

func (fs *FileStore) appendRecord(rec walRecord) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed || fs.walFile == nil {
		return newError(CodeClosed, "file store is closed", ErrClosed)
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("marshal wal record: %v", err), ErrPersistenceFailure)
	}
	checksum := crc32.ChecksumIEEE(payload)
	frame := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(frame[0:4], uint32(len(payload)))
	binary.BigEndian.PutUint32(frame[4:8], checksum)
	copy(frame[8:], payload)

	if _, err := fs.walFile.Write(frame); err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("write wal frame: %v", err), ErrPersistenceFailure)
	}
	if fs.cfg.SyncOnWrite {
		if err := fs.walFile.Sync(); err != nil {
			return newError(CodePersistenceFailure, fmt.Sprintf("sync wal: %v", err), ErrPersistenceFailure)
		}
	}
	fs.walOps++
	return nil
}

// ShouldCompact reports whether the WAL operation count has reached SnapshotIntervalOps.
func (fs *FileStore) ShouldCompact() bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.walOps >= fs.cfg.SnapshotIntervalOps
}

// SaveSnapshot writes an atomic, checksummed snapshot of all instances and truncates the WAL.
func (fs *FileStore) SaveSnapshot(registryID string, epoch, revision uint64, instances []Instance, now time.Time) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return newError(CodeClosed, "file store is closed", ErrClosed)
	}
	return fs.saveSnapshotLocked(registryID, epoch, revision, instances, now)
}

func (fs *FileStore) saveSnapshotLocked(registryID string, epoch, revision uint64, instances []Instance, now time.Time) error {
	cloned := make([]Instance, len(instances))
	for i := range instances {
		cloned[i] = instances[i].Clone()
	}
	env := snapshotDiskEnvelope{
		RegistryID: registryID,
		Epoch:      epoch,
		Revision:   revision,
		SavedAt:    now.UTC(),
		Instances:  cloned,
	}
	bodyWithoutCRC, err := json.Marshal(env)
	if err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("marshal snapshot: %v", err), ErrPersistenceFailure)
	}
	env.CRC32 = crc32.ChecksumIEEE(bodyWithoutCRC)
	finalBytes, err := json.Marshal(env)
	if err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("marshal snapshot envelope: %v", err), ErrPersistenceFailure)
	}

	tmpPath := fs.snapshotPath() + ".tmp"
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("create snapshot tmp: %v", err), ErrPersistenceFailure)
	}
	if _, err := tf.Write(finalBytes); err != nil {
		_ = tf.Close()
		return newError(CodePersistenceFailure, fmt.Sprintf("write snapshot tmp: %v", err), ErrPersistenceFailure)
	}
	if fs.cfg.SyncOnWrite {
		if err := tf.Sync(); err != nil {
			_ = tf.Close()
			return newError(CodePersistenceFailure, fmt.Sprintf("sync snapshot tmp: %v", err), ErrPersistenceFailure)
		}
	}
	if err := tf.Close(); err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("close snapshot tmp: %v", err), ErrPersistenceFailure)
	}
	if err := os.Rename(tmpPath, fs.snapshotPath()); err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("rename snapshot: %v", err), ErrPersistenceFailure)
	}

	// Reset WAL after atomic snapshot commit
	if fs.walFile != nil {
		_ = fs.walFile.Close()
	}
	f, err := os.OpenFile(fs.walPath(), os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return newError(CodePersistenceFailure, fmt.Sprintf("reset wal: %v", err), ErrPersistenceFailure)
	}
	if fs.cfg.SyncOnWrite {
		_ = f.Sync()
	}
	fs.walFile = f
	fs.walOps = 0
	return nil
}

// Recover loads the latest snapshot and replays the WAL as of now, enforcing lease expiry
// and restore eligibility rules.
func (fs *FileStore) Recover(now time.Time) ([]Instance, RecoveryReport, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return nil, RecoveryReport{}, newError(CodeClosed, "file store is closed", ErrClosed)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var report RecoveryReport
	byKey := make(map[string]Instance)

	// 1. Load snapshot if present
	snapBytes, err := os.ReadFile(fs.snapshotPath())
	if err == nil && len(snapBytes) > 0 {
		var env snapshotDiskEnvelope
		if uerr := json.Unmarshal(snapBytes, &env); uerr != nil {
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("corrupt snapshot JSON: %v", uerr), ErrPersistenceFailure)
		}
		savedCRC := env.CRC32
		env.CRC32 = 0
		checkBytes, _ := json.Marshal(env)
		if crc32.ChecksumIEEE(checkBytes) != savedCRC {
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, "snapshot CRC32 checksum mismatch", ErrPersistenceFailure)
		}
		report.RegistryID = env.RegistryID
		report.Epoch = env.Epoch
		report.Revision = env.Revision
		for _, inst := range env.Instances {
			key := inst.Namespace + "/" + inst.Service + "/" + inst.InstanceID
			byKey[key] = inst.Clone()
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("read snapshot: %v", err), ErrPersistenceFailure)
	}

	// 2. Replay WAL frames
	if _, err := fs.walFile.Seek(0, io.SeekStart); err != nil {
		return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("seek wal: %v", err), ErrPersistenceFailure)
	}
	stat, err := fs.walFile.Stat()
	if err != nil {
		return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("stat wal: %v", err), ErrPersistenceFailure)
	}
	fileSize := stat.Size()
	var validOffset int64
	header := make([]byte, 8)

	for validOffset < fileSize {
		n, rerr := io.ReadFull(fs.walFile, header)
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF || n < 8 {
			if fs.cfg.TruncateCorruptTail {
				report.CorruptTailTruncated = true
				report.TruncatedBytes = fileSize - validOffset
				_ = fs.walFile.Truncate(validOffset)
				break
			}
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, "truncated WAL frame header", ErrPersistenceFailure)
		}
		if rerr != nil {
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("read wal header: %v", rerr), ErrPersistenceFailure)
		}

		frameLen := binary.BigEndian.Uint32(header[0:4])
		expectedCRC := binary.BigEndian.Uint32(header[4:8])
		if frameLen == 0 || frameLen > 4<<20 {
			if fs.cfg.TruncateCorruptTail {
				report.CorruptTailTruncated = true
				report.TruncatedBytes = fileSize - validOffset
				_ = fs.walFile.Truncate(validOffset)
				break
			}
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("invalid WAL frame length %d", frameLen), ErrPersistenceFailure)
		}

		payload := make([]byte, frameLen)
		pn, perr := io.ReadFull(fs.walFile, payload)
		if perr != nil || uint32(pn) < frameLen {
			if fs.cfg.TruncateCorruptTail {
				report.CorruptTailTruncated = true
				report.TruncatedBytes = fileSize - validOffset
				_ = fs.walFile.Truncate(validOffset)
				break
			}
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, "truncated WAL frame payload", ErrPersistenceFailure)
		}

		if crc32.ChecksumIEEE(payload) != expectedCRC {
			if fs.cfg.TruncateCorruptTail {
				report.CorruptTailTruncated = true
				report.TruncatedBytes = fileSize - validOffset
				_ = fs.walFile.Truncate(validOffset)
				break
			}
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, "WAL frame CRC32 mismatch", ErrPersistenceFailure)
		}

		var rec walRecord
		if uerr := json.Unmarshal(payload, &rec); uerr != nil {
			if fs.cfg.TruncateCorruptTail {
				report.CorruptTailTruncated = true
				report.TruncatedBytes = fileSize - validOffset
				_ = fs.walFile.Truncate(validOffset)
				break
			}
			return nil, RecoveryReport{}, newError(CodePersistenceFailure, fmt.Sprintf("corrupt WAL JSON: %v", uerr), ErrPersistenceFailure)
		}

		validOffset += int64(8 + frameLen)
		report.WALRecordsReplayed++
		if rec.RegistryID != "" {
			report.RegistryID = rec.RegistryID
		}
		if rec.Epoch > report.Epoch {
			report.Epoch = rec.Epoch
		}
		if rec.Revision > report.Revision {
			report.Revision = rec.Revision
		}
		key := rec.Namespace + "/" + rec.Service + "/" + rec.InstanceID
		switch rec.Type {
		case walUpsert:
			if rec.Instance != nil {
				byKey[key] = rec.Instance.Clone()
			}
		case walDelete:
			delete(byKey, key)
		}
	}

	_, _ = fs.walFile.Seek(0, io.SeekEnd)

	// Advance Epoch if any persisted state existed
	if report.RegistryID != "" || len(byKey) > 0 || report.Revision > 0 {
		report.Epoch++
	}

	// 3. Apply post-restart lease validity and readiness safety rules:
	// Persisted records NEVER become eligible merely because they were loaded.
	restored := make([]Instance, 0, len(byKey))
	for _, inst := range byKey {
		if !inst.ExpiresAt.After(now) {
			inst.Expired = true
			inst.Eligible = false
			report.ExpiredOnRestore++
			if fs.cfg.PruneExpiredOnRestore {
				continue
			}
		} else {
			if fs.cfg.RecoveryLeaseCap > 0 {
				maxExp := now.Add(fs.cfg.RecoveryLeaseCap)
				if inst.ExpiresAt.After(maxExp) {
					inst.ExpiresAt = maxExp
				}
			}
			if fs.cfg.MarkUnreadyOnRestore && inst.Readiness == ReadinessReady {
				inst.Readiness = ReadinessUnknown
				report.MarkedUnreadyCount++
			}
			inst.Expired = false
			inst.Eligible = inst.IsEligible()
		}
		restored = append(restored, inst)
	}
	report.LoadedInstances = len(restored)
	return restored, report, nil
}

// Close flushes and closes the underlying WAL file and releases the exclusive writer LOCK.
func (fs *FileStore) Close() error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return nil
	}
	fs.closed = true
	var walErr error
	if fs.walFile != nil {
		if fs.cfg.SyncOnWrite {
			_ = fs.walFile.Sync()
		}
		walErr = fs.walFile.Close()
		fs.walFile = nil
	}
	lockErr := fs.lock.release()
	fs.lock = nil
	if walErr != nil {
		return walErr
	}
	return lockErr
}

// PersistenceInspection summarizes the offline or read-only diagnostic state of a persistence directory.
type PersistenceInspection struct {
	Dir                string    `json:"dir"`
	SnapshotExists     bool      `json:"snapshot_exists"`
	SnapshotRegistryID string    `json:"snapshot_registry_id,omitempty"`
	SnapshotEpoch      uint64    `json:"snapshot_epoch"`
	SnapshotRevision   uint64    `json:"snapshot_revision"`
	SnapshotSavedAt    time.Time `json:"snapshot_saved_at,omitempty"`
	SnapshotInstances  int       `json:"snapshot_instances"`
	SnapshotCRCValid   bool      `json:"snapshot_crc_valid"`
	WALExists          bool      `json:"wal_exists"`
	WALBytes           int64     `json:"wal_bytes"`
	WALValidRecords    int       `json:"wal_valid_records"`
	WALTornTailBytes   int64     `json:"wal_torn_tail_bytes"`
}

// InspectPersistenceDir inspects snapshot.json and wal.log in dir without acquiring LOCK or mutating files.
func InspectPersistenceDir(dir string) (PersistenceInspection, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return PersistenceInspection{}, newError(CodeInvalidInput, "persistence directory is required", ErrInvalidInput)
	}
	st, err := os.Stat(dir)
	if err != nil {
		return PersistenceInspection{}, newError(CodePersistenceFailure, fmt.Sprintf("stat persistence dir %s: %v", dir, err), ErrPersistenceFailure)
	}
	if !st.IsDir() {
		return PersistenceInspection{}, newError(CodeInvalidInput, fmt.Sprintf("persistence path %s is not a directory", dir), ErrInvalidInput)
	}

	out := PersistenceInspection{
		Dir: dir,
	}

	snapPath := filepath.Join(dir, "snapshot.json")
	snapBytes, err := os.ReadFile(snapPath)
	if err == nil {
		out.SnapshotExists = true
		if len(snapBytes) > 0 {
			var env snapshotDiskEnvelope
			if uerr := json.Unmarshal(snapBytes, &env); uerr == nil {
				savedCRC := env.CRC32
				env.CRC32 = 0
				checkBytes, merr := json.Marshal(env)
				if merr == nil && crc32.ChecksumIEEE(checkBytes) == savedCRC {
					out.SnapshotCRCValid = true
				}
				out.SnapshotRegistryID = env.RegistryID
				out.SnapshotEpoch = env.Epoch
				out.SnapshotRevision = env.Revision
				out.SnapshotSavedAt = env.SavedAt
				out.SnapshotInstances = len(env.Instances)
			}
		}
	} else if !os.IsNotExist(err) {
		return PersistenceInspection{}, newError(CodePersistenceFailure, fmt.Sprintf("read snapshot %s: %v", snapPath, err), ErrPersistenceFailure)
	}

	walPath := filepath.Join(dir, "wal.log")
	wf, err := os.Open(walPath)
	if err == nil {
		defer wf.Close()
		out.WALExists = true
		wst, serr := wf.Stat()
		if serr != nil {
			return PersistenceInspection{}, newError(CodePersistenceFailure, fmt.Sprintf("stat wal %s: %v", walPath, serr), ErrPersistenceFailure)
		}
		fileSize := wst.Size()
		out.WALBytes = fileSize

		var validOffset int64
		header := make([]byte, 8)
		for validOffset < fileSize {
			n, rerr := io.ReadFull(wf, header)
			if rerr != nil || n < 8 {
				out.WALTornTailBytes = fileSize - validOffset
				break
			}
			frameLen := binary.BigEndian.Uint32(header[0:4])
			expectedCRC := binary.BigEndian.Uint32(header[4:8])
			if frameLen == 0 || frameLen > 4<<20 {
				out.WALTornTailBytes = fileSize - validOffset
				break
			}
			payload := make([]byte, frameLen)
			pn, perr := io.ReadFull(wf, payload)
			if perr != nil || uint32(pn) < frameLen {
				out.WALTornTailBytes = fileSize - validOffset
				break
			}
			if crc32.ChecksumIEEE(payload) != expectedCRC {
				out.WALTornTailBytes = fileSize - validOffset
				break
			}
			var rec walRecord
			if uerr := json.Unmarshal(payload, &rec); uerr != nil {
				out.WALTornTailBytes = fileSize - validOffset
				break
			}
			validOffset += int64(8 + frameLen)
			out.WALValidRecords++
		}
	} else if !os.IsNotExist(err) {
		return PersistenceInspection{}, newError(CodePersistenceFailure, fmt.Sprintf("open wal %s: %v", walPath, err), ErrPersistenceFailure)
	}

	return out, nil
}
