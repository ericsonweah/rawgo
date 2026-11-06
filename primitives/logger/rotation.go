package logger

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Errors returned by RotatingFileSink.
var (
	ErrFileLocked      = errors.New("logger: log file is already locked by another writer")
	ErrSinkClosed      = errors.New("logger: sink is closed")
	ErrInvalidFilePath = errors.New("logger: file path must not be empty")
	ErrRecordTooLarge  = errors.New("logger: log record exceeds MaxRecordBytes")
	ErrShortWrite      = errors.New("logger: short write to sink")
)

var (
	inProcessFileLocksMu sync.Mutex
	inProcessFileLocks   = make(map[string]struct{})
)

// RotationFaultStage identifies a stage in file rotation/retention for deterministic fault injection in tests.
type RotationFaultStage string

const (
	FaultStageRename   RotationFaultStage = "rename"
	FaultStageOpenNew  RotationFaultStage = "open_new"
	FaultStageReopen   RotationFaultStage = "reopen"
	FaultStageSync     RotationFaultStage = "sync"
	FaultStageCompress RotationFaultStage = "compress"
	FaultStageDelete   RotationFaultStage = "delete"
)

// RotationConfig configures a single-writer module-managed rotating file sink.
type RotationConfig struct {
	// Path is the filesystem path of the active log file (required).
	Path string
	// FileMode is the permission mode for created log files (defaults to 0600).
	FileMode os.FileMode
	// DirMode is the permission mode for created parent directories (defaults to 0700).
	DirMode os.FileMode
	// MaxBytes is the size threshold in bytes that triggers rotation.
	// If <= 0, size-based rotation is disabled (unless both MaxBytes <= 0 and Interval <= 0,
	// in which case MaxBytes defaults to 100 MiB).
	MaxBytes int64
	// MaxRecordBytes bounds the maximum size of a single log record write.
	// If > 0, records larger than MaxRecordBytes are rejected with ErrRecordTooLarge.
	MaxRecordBytes int64
	// Interval is the time-based rotation interval (e.g., time.Hour or 24*time.Hour).
	// If <= 0, time-based rotation is disabled.
	Interval time.Duration
	// MaxBackups is the maximum number of rotated backup files to retain.
	// If <= 0, backup count is not limited by count.
	MaxBackups int
	// MaxAge is the maximum age of rotated backup files before deletion.
	// If <= 0, backups are not deleted by age.
	MaxAge time.Duration
	// Compress enables standard-library gzip compression of rotated backup files.
	Compress bool
	// SyncOnWrite calls file.Sync() after every write.
	SyncOnWrite bool
	// SyncOnRotate calls file.Sync() before rotating or closing (defaults to true unless DisableSyncOnRotate is set).
	DisableSyncOnRotate bool
	// RotateOnStartup rotates an existing non-empty active file immediately when opened.
	RotateOnStartup bool
	// DisableLock disables advisory single-writer file locking (<Path>.lock).
	// Single-process ownership is the supported default.
	DisableLock bool
	// Clock supplies the current time (defaults to time.Now).
	Clock func() time.Time
	// Location specifies the timezone used for backup timestamps and time-bucket alignment (defaults to time.UTC).
	Location *time.Location
	// OnError is an optional callback invoked when rotation, sync, compression, or retention cleanup fails.
	OnError func(op string, err error)
	// FaultInjector is an optional test hook for deterministic failure injection.
	FaultInjector func(stage RotationFaultStage) error
}

// RotatingFileStats reports operational counters for a RotatingFileSink.
type RotatingFileStats struct {
	WrittenRecords   uint64
	WrittenBytes     uint64
	SyncedRecords    uint64
	Rotations        uint64
	CompressedFiles  uint64
	DeletedBackups   uint64
	WriteErrors      uint64
	RotationErrors   uint64
	SyncErrors       uint64
	CompressionError uint64
	DeleteErrors     uint64
	CurrentSize      int64
	ActivePath       string
}

// RotatingFileSink is a concurrency-safe, single-writer log file destination
// supporting size- and time-based rotation, strict ownership retention,
// SIGHUP/external Reopen, and bounded gzip compression.
type RotatingFileSink struct {
	mu          sync.Mutex
	cfg         RotationConfig
	cleanPath   string
	lockPath    string
	dir         string
	stem        string
	ext         string
	file        *os.File
	lockFile    *os.File
	lockedInMap bool
	currentSize int64
	periodStart time.Time
	lastClock   time.Time
	rotSeq      uint64
	closed      bool

	writtenRecords  atomic.Uint64
	writtenBytes    atomic.Uint64
	syncedRecords   atomic.Uint64
	rotations       atomic.Uint64
	compressedFiles atomic.Uint64
	deletedBackups  atomic.Uint64
	writeErrors     atomic.Uint64
	rotationErrors  atomic.Uint64
	syncErrors      atomic.Uint64
	compressErrors  atomic.Uint64
	deleteErrors    atomic.Uint64
}

// OpenRotatingFile opens or creates a module-managed rotating log file according to cfg.
func OpenRotatingFile(cfg RotationConfig) (*RotatingFileSink, error) {
	rawPath := strings.TrimSpace(cfg.Path)
	if rawPath == "" {
		return nil, ErrInvalidFilePath
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return nil, fmt.Errorf("logger: resolve path %q: %w", rawPath, err)
	}
	cleanPath := filepath.Clean(absPath)

	if cfg.FileMode == 0 {
		cfg.FileMode = 0o600
	}
	if cfg.DirMode == 0 {
		cfg.DirMode = 0o700
	}
	if cfg.MaxBytes <= 0 && cfg.Interval <= 0 {
		cfg.MaxBytes = 100 * 1024 * 1024 // 100 MiB default
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}

	dir := filepath.Dir(cleanPath)
	base := filepath.Base(cleanPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = base
		ext = ""
	}

	if err := os.MkdirAll(dir, cfg.DirMode); err != nil {
		return nil, fmt.Errorf("logger: create log directory %q: %w", dir, err)
	}

	s := &RotatingFileSink{
		cfg:       cfg,
		cleanPath: cleanPath,
		lockPath:  cleanPath + ".lock",
		dir:       dir,
		stem:      stem,
		ext:       ext,
	}

	if !cfg.DisableLock {
		if err := s.acquireLock(); err != nil {
			return nil, err
		}
	}

	// Clean up any leftover temporary .gz.tmp files from an interrupted prior run.
	s.cleanupOrphanedTempFiles()

	now := s.now()
	s.lastClock = now
	s.periodStart = s.alignPeriod(now)

	f, info, err := s.openOrCreateActiveFile()
	if err != nil {
		s.releaseLock()
		return nil, err
	}
	s.file = f
	s.currentSize = info.Size()

	// Check if existing file needs startup rotation.
	needStartupRotate := false
	if s.currentSize > 0 {
		if cfg.RotateOnStartup {
			needStartupRotate = true
		} else if cfg.MaxBytes > 0 && s.currentSize >= cfg.MaxBytes {
			needStartupRotate = true
		} else if cfg.Interval > 0 {
			modPeriod := s.alignPeriod(info.ModTime().In(cfg.Location))
			if modPeriod.Before(s.periodStart) {
				needStartupRotate = true
			}
		}
	}
	if needStartupRotate {
		if err := s.rotateLocked(now); err != nil {
			s.reportError("startup_rotate", err)
		}
	} else {
		s.pruneBackupsLocked(now)
	}

	return s, nil
}

func (s *RotatingFileSink) acquireLock() error {
	inProcessFileLocksMu.Lock()
	if _, exists := inProcessFileLocks[s.cleanPath]; exists {
		inProcessFileLocksMu.Unlock()
		return fmt.Errorf("%w: %s (in-process)", ErrFileLocked, s.cleanPath)
	}
	inProcessFileLocks[s.cleanPath] = struct{}{}
	s.lockedInMap = true
	inProcessFileLocksMu.Unlock()

	lf, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		s.releaseLock()
		return fmt.Errorf("logger: open lock file %q: %w", s.lockPath, err)
	}
	if err := tryFlockExclusive(lf.Fd()); err != nil {
		_ = lf.Close()
		s.releaseLock()
		return fmt.Errorf("%w: %s (%v)", ErrFileLocked, s.cleanPath, err)
	}
	s.lockFile = lf
	return nil
}

func (s *RotatingFileSink) releaseLock() {
	if s.lockFile != nil {
		_ = unlockFlock(s.lockFile.Fd())
		_ = s.lockFile.Close()
		_ = os.Remove(s.lockPath)
		s.lockFile = nil
	}
	if s.lockedInMap {
		inProcessFileLocksMu.Lock()
		delete(inProcessFileLocks, s.cleanPath)
		s.lockedInMap = false
		inProcessFileLocksMu.Unlock()
	}
}

func (s *RotatingFileSink) openOrCreateActiveFile() (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(s.cleanPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, s.cfg.FileMode)
	if err != nil {
		return nil, nil, fmt.Errorf("logger: open log file %q: %w", s.cleanPath, err)
	}
	// Ensure restrictive permissions even if the file pre-existed with broader mode.
	_ = f.Chmod(s.cfg.FileMode)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("logger: stat log file %q: %w", s.cleanPath, err)
	}
	return f, info, nil
}

func (s *RotatingFileSink) now() time.Time {
	t := s.cfg.Clock().In(s.cfg.Location)
	return t
}

func (s *RotatingFileSink) alignPeriod(t time.Time) time.Time {
	if s.cfg.Interval <= 0 {
		return t
	}
	// Truncate in UTC or configured zone offset for deterministic period boundaries.
	return t.Truncate(s.cfg.Interval)
}

// Write writes a single complete log record frame to the active file, rotating
// before the write if size or time thresholds are reached so records are never
// split across files.
func (s *RotatingFileSink) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.cfg.MaxRecordBytes > 0 && int64(len(p)) > s.cfg.MaxRecordBytes {
		s.writeErrors.Add(1)
		return 0, fmt.Errorf("%w: %d > %d", ErrRecordTooLarge, len(p), s.cfg.MaxRecordBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed || s.file == nil {
		s.writeErrors.Add(1)
		return 0, ErrSinkClosed
	}

	now := s.now()
	// Guard against backward clock adjustments: only advance lastClock when now >= lastClock.
	clockMovedForward := !now.Before(s.lastClock)
	if clockMovedForward {
		s.lastClock = now
	}

	shouldRotate := false
	if s.cfg.Interval > 0 && clockMovedForward && s.currentSize > 0 {
		currPeriod := s.alignPeriod(now)
		if currPeriod.After(s.periodStart) {
			shouldRotate = true
		}
	}
	if s.cfg.MaxBytes > 0 && s.currentSize > 0 && s.currentSize+int64(len(p)) > s.cfg.MaxBytes {
		shouldRotate = true
	}

	if shouldRotate {
		if rotErr := s.rotateLocked(now); rotErr != nil {
			s.reportError("rotate", rotErr)
			// Continue writing to existing open file handle if still available so logs are not silently dropped.
			if s.file == nil {
				s.writeErrors.Add(1)
				return 0, rotErr
			}
		}
	}

	n, err := writeFull(s.file, p)
	s.currentSize += int64(n)
	s.writtenBytes.Add(uint64(n))
	if err != nil {
		s.writeErrors.Add(1)
		s.reportError("write", err)
		return n, err
	}
	s.writtenRecords.Add(1)

	if s.cfg.SyncOnWrite {
		if syncErr := s.syncLocked(); syncErr != nil {
			s.reportError("sync", syncErr)
			return n, syncErr
		}
		s.syncedRecords.Store(s.writtenRecords.Load())
	}

	return n, nil
}

func writeFull(w io.Writer, p []byte) (int, error) {
	total := 0
	for total < len(p) {
		n, err := w.Write(p[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

// Rotate forces an immediate rotation of the active log file.
func (s *RotatingFileSink) Rotate() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.file == nil {
		return ErrSinkClosed
	}
	now := s.now()
	if err := s.rotateLocked(now); err != nil {
		s.reportError("manual_rotate", err)
		return err
	}
	return nil
}

// Reopen flushes, optionally syncs, closes, and reopens the active log file path
// atomically under the sink mutex (supporting external logrotate / SIGHUP workflows).
func (s *RotatingFileSink) Reopen(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSinkClosed
	}

	if s.cfg.FaultInjector != nil {
		if err := s.cfg.FaultInjector(FaultStageReopen); err != nil {
			s.rotationErrors.Add(1)
			s.reportError("reopen", err)
			return err
		}
	}

	if s.file != nil && !s.cfg.DisableSyncOnRotate {
		if err := s.syncLocked(); err != nil {
			s.reportError("reopen_sync", err)
		}
	}

	newFile, info, err := s.openOrCreateActiveFile()
	if err != nil {
		s.rotationErrors.Add(1)
		s.reportError("reopen", err)
		return err
	}
	if s.file != nil {
		_ = s.file.Close()
	}
	s.file = newFile
	s.currentSize = info.Size()
	return nil
}

// Sync flushes the active file descriptor to persistent storage via os.File.Sync().
func (s *RotatingFileSink) Sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.file == nil {
		return ErrSinkClosed
	}
	if err := s.syncLocked(); err != nil {
		s.reportError("sync", err)
		return err
	}
	s.syncedRecords.Store(s.writtenRecords.Load())
	return nil
}

func (s *RotatingFileSink) syncLocked() error {
	if s.cfg.FaultInjector != nil {
		if err := s.cfg.FaultInjector(FaultStageSync); err != nil {
			s.syncErrors.Add(1)
			return err
		}
	}
	if err := s.file.Sync(); err != nil {
		s.syncErrors.Add(1)
		return err
	}
	return nil
}

// Close syncs and closes the active log file and releases the single-writer lock.
// Close is idempotent.
func (s *RotatingFileSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true

	var firstErr error
	if s.file != nil {
		if !s.cfg.DisableSyncOnRotate {
			if err := s.syncLocked(); err != nil && firstErr == nil {
				firstErr = err
			} else if err == nil {
				s.syncedRecords.Store(s.writtenRecords.Load())
			}
		}
		if err := s.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.file = nil
	}
	s.releaseLock()
	return firstErr
}

// Stats returns a point-in-time snapshot of the sink's operational counters.
func (s *RotatingFileSink) Stats() RotatingFileStats {
	s.mu.Lock()
	curSize := s.currentSize
	s.mu.Unlock()
	return RotatingFileStats{
		WrittenRecords:   s.writtenRecords.Load(),
		WrittenBytes:     s.writtenBytes.Load(),
		SyncedRecords:    s.syncedRecords.Load(),
		Rotations:        s.rotations.Load(),
		CompressedFiles:  s.compressedFiles.Load(),
		DeletedBackups:   s.deletedBackups.Load(),
		WriteErrors:      s.writeErrors.Load(),
		RotationErrors:   s.rotationErrors.Load(),
		SyncErrors:       s.syncErrors.Load(),
		CompressionError: s.compressErrors.Load(),
		DeleteErrors:     s.deleteErrors.Load(),
		CurrentSize:      curSize,
		ActivePath:       s.cleanPath,
	}
}

const backupTimeLayout = "20060102T150405.000000Z0700"

func (s *RotatingFileSink) nextBackupPathLocked(now time.Time) string {
	ts := now.In(s.cfg.Location).Format(backupTimeLayout)
	for {
		seq := s.rotSeq + 1
		s.rotSeq = seq
		name := fmt.Sprintf("%s-%s-%04d%s", s.stem, ts, seq, s.ext)
		candidate := filepath.Join(s.dir, name)
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			if _, errGz := os.Lstat(candidate + ".gz"); errors.Is(errGz, os.ErrNotExist) {
				return candidate
			}
		}
	}
}

func (s *RotatingFileSink) rotateLocked(now time.Time) error {
	if s.file != nil && !s.cfg.DisableSyncOnRotate {
		if err := s.syncLocked(); err != nil {
			s.reportError("pre_rotate_sync", err)
		} else {
			s.syncedRecords.Store(s.writtenRecords.Load())
		}
	}

	backupPath := s.nextBackupPathLocked(now)

	if s.cfg.FaultInjector != nil {
		if err := s.cfg.FaultInjector(FaultStageRename); err != nil {
			s.rotationErrors.Add(1)
			return err
		}
	}

	if err := os.Rename(s.cleanPath, backupPath); err != nil {
		s.rotationErrors.Add(1)
		return fmt.Errorf("logger: rename %q to %q: %w", s.cleanPath, backupPath, err)
	}

	var openErr error
	if s.cfg.FaultInjector != nil {
		openErr = s.cfg.FaultInjector(FaultStageOpenNew)
	}
	var newFile *os.File
	var info os.FileInfo
	if openErr == nil {
		newFile, info, openErr = s.openOrCreateActiveFile()
	}
	if openErr != nil {
		s.rotationErrors.Add(1)
		// Attempt to roll back rename so active path still exists, and keep old s.file open!
		_ = os.Rename(backupPath, s.cleanPath)
		return fmt.Errorf("logger: open new active file after rename: %w", openErr)
	}

	if s.file != nil {
		_ = s.file.Close()
	}
	s.file = newFile
	s.currentSize = info.Size()
	s.periodStart = s.alignPeriod(now)
	s.rotations.Add(1)

	if s.cfg.Compress {
		if err := s.compressBackupLocked(backupPath); err != nil {
			s.reportError("compress", err)
		}
	}

	s.pruneBackupsLocked(now)
	return nil
}

func (s *RotatingFileSink) compressBackupLocked(backupPath string) error {
	if s.cfg.FaultInjector != nil {
		if err := s.cfg.FaultInjector(FaultStageCompress); err != nil {
			s.compressErrors.Add(1)
			return err
		}
	}

	src, err := os.Open(backupPath)
	if err != nil {
		s.compressErrors.Add(1)
		return fmt.Errorf("logger: open backup for compression %q: %w", backupPath, err)
	}
	defer src.Close()

	dstPath := backupPath + ".gz"
	tmpPath := dstPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, s.cfg.FileMode)
	if err != nil {
		s.compressErrors.Add(1)
		return fmt.Errorf("logger: create compressed temp %q: %w", tmpPath, err)
	}

	gw := gzip.NewWriter(dst)
	buf := make([]byte, 32*1024)
	_, copyErr := io.CopyBuffer(gw, src, buf)
	closeGwErr := gw.Close()
	syncErr := dst.Sync()
	closeDstErr := dst.Close()

	if copyErr != nil || closeGwErr != nil || syncErr != nil || closeDstErr != nil {
		_ = os.Remove(tmpPath)
		s.compressErrors.Add(1)
		return errors.Join(copyErr, closeGwErr, syncErr, closeDstErr)
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		s.compressErrors.Add(1)
		return fmt.Errorf("logger: rename compressed backup %q: %w", dstPath, err)
	}

	_ = src.Close()
	if err := os.Remove(backupPath); err != nil {
		s.deleteErrors.Add(1)
		return fmt.Errorf("logger: remove uncompressed backup %q: %w", backupPath, err)
	}
	s.compressedFiles.Add(1)
	return nil
}

type ownedBackup struct {
	path      string
	name      string
	timestamp time.Time
	seq       uint64
}

func (s *RotatingFileSink) cleanupOrphanedTempFiles() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	prefix := s.stem + "-"
	suffix := s.ext + ".gz.tmp"
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			_ = os.Remove(filepath.Join(s.dir, name))
		}
	}
}

// parseOwnedBackupName strictly verifies that name was produced by this
// RotatingFileSink's naming convention: <stem>-<backupTimeLayout>-<seq><ext>[.gz].
// Foreign files, directories, symlinks, and lock files never match.
func (s *RotatingFileSink) parseOwnedBackupName(name string) (time.Time, uint64, bool) {
	prefix := s.stem + "-"
	if !strings.HasPrefix(name, prefix) {
		return time.Time{}, 0, false
	}
	rest := strings.TrimPrefix(name, prefix)
	if strings.HasSuffix(rest, ".gz") {
		rest = strings.TrimSuffix(rest, ".gz")
	}
	if s.ext != "" {
		if !strings.HasSuffix(rest, s.ext) {
			return time.Time{}, 0, false
		}
		rest = strings.TrimSuffix(rest, s.ext)
	}
	lastDash := strings.LastIndexByte(rest, '-')
	if lastDash <= 0 || lastDash == len(rest)-1 {
		return time.Time{}, 0, false
	}
	tsPart := rest[:lastDash]
	seqPart := rest[lastDash+1:]
	if len(seqPart) < 4 || strings.IndexByte(tsPart, '.') < 0 {
		return time.Time{}, 0, false
	}
	for i := 0; i < len(seqPart); i++ {
		if seqPart[i] < '0' || seqPart[i] > '9' {
			return time.Time{}, 0, false
		}
	}
	seq, err := strconv.ParseUint(seqPart, 10, 64)
	if err != nil || seq == 0 {
		return time.Time{}, 0, false
	}
	ts, err := time.Parse(backupTimeLayout, tsPart)
	if err != nil || ts.IsZero() {
		return time.Time{}, 0, false
	}
	return ts, seq, true
}

func (s *RotatingFileSink) listOwnedBackupsLocked() ([]ownedBackup, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var backups []ownedBackup
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		// Never touch symlinks or non-regular files.
		if e.Type()&os.ModeSymlink != 0 || !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		ts, seq, ok := s.parseOwnedBackupName(name)
		if !ok {
			continue
		}
		backups = append(backups, ownedBackup{
			path:      filepath.Join(s.dir, name),
			name:      name,
			timestamp: ts,
			seq:       seq,
		})
	}
	// Sort oldest first (ascending timestamp, then ascending seq).
	sort.Slice(backups, func(i, j int) bool {
		if !backups[i].timestamp.Equal(backups[j].timestamp) {
			return backups[i].timestamp.Before(backups[j].timestamp)
		}
		return backups[i].seq < backups[j].seq
	})
	return backups, nil
}

func (s *RotatingFileSink) pruneBackupsLocked(now time.Time) {
	if s.cfg.MaxBackups <= 0 && s.cfg.MaxAge <= 0 {
		return
	}
	backups, err := s.listOwnedBackupsLocked()
	if err != nil {
		s.deleteErrors.Add(1)
		s.reportError("list_backups", err)
		return
	}
	if len(backups) == 0 {
		return
	}

	toDelete := make(map[string]struct{})
	if s.cfg.MaxBackups > 0 && len(backups) > s.cfg.MaxBackups {
		excess := len(backups) - s.cfg.MaxBackups
		for i := 0; i < excess; i++ {
			toDelete[backups[i].path] = struct{}{}
		}
	}
	if s.cfg.MaxAge > 0 {
		for _, b := range backups {
			age := now.Sub(b.timestamp)
			// Guard against backward clock jumps: only prune when age > 0 and age > MaxAge.
			if age > 0 && age > s.cfg.MaxAge {
				toDelete[b.path] = struct{}{}
			}
		}
	}

	for _, b := range backups {
		if _, ok := toDelete[b.path]; !ok {
			continue
		}
		if s.cfg.FaultInjector != nil {
			if err := s.cfg.FaultInjector(FaultStageDelete); err != nil {
				s.deleteErrors.Add(1)
				s.reportError("delete_backup", err)
				continue
			}
		}
		if err := os.Remove(b.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.deleteErrors.Add(1)
			s.reportError("delete_backup", err)
			continue
		}
		s.deletedBackups.Add(1)
	}
}

func (s *RotatingFileSink) reportError(op string, err error) {
	if s.cfg.OnError != nil && err != nil {
		s.cfg.OnError(op, err)
	}
}
