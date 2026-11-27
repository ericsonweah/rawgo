package pm

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// StreamName identifies whether a log line came from stdout or stderr.
type StreamName string

const (
	StreamStdout StreamName = "stdout"
	StreamStderr StreamName = "stderr"
)

// LogEntry represents a single captured output line from a managed process.
type LogEntry struct {
	Sequence   uint64     `json:"sequence"`
	InstanceID string     `json:"instance_id"`
	Stream     StreamName `json:"stream"`
	Line       string     `json:"line"`
	Timestamp  time.Time  `json:"timestamp"`
	Truncated  bool       `json:"truncated,omitempty"`
}

// RingLineBuffer is a thread-safe, memory-bounded circular buffer of LogEntries.
type RingLineBuffer struct {
	mu         sync.RWMutex
	maxLines   int
	maxBytes   int
	entries    []LogEntry
	curBytes   int
	totalLines uint64
	dropped    uint64
}

// NewRingLineBuffer constructs a bounded RingLineBuffer.
func NewRingLineBuffer(maxLines, maxBytes int) *RingLineBuffer {
	if maxLines <= 0 {
		maxLines = 500
	}
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	return &RingLineBuffer{
		maxLines: maxLines,
		maxBytes: maxBytes,
		entries:  make([]LogEntry, 0, min(maxLines, 128)),
	}
}

// Append adds a line to the ring buffer, truncating single lines that exceed maxBytes/2
// and evicting the oldest entries to stay strictly within maxLines and maxBytes.
func (r *RingLineBuffer) Append(instanceID string, stream StreamName, line string, ts time.Time) LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.totalLines++
	seq := r.totalLines
	truncated := false
	maxSingleLine := max(r.maxBytes/2, 256)
	if len(line) > maxSingleLine {
		line = line[:maxSingleLine]
		truncated = true
	}

	entry := LogEntry{
		Sequence:   seq,
		InstanceID: instanceID,
		Stream:     stream,
		Line:       line,
		Timestamp:  ts,
		Truncated:  truncated,
	}

	lineLen := len(line)
	for len(r.entries) > 0 && (len(r.entries) >= r.maxLines || r.curBytes+lineLen > r.maxBytes) {
		r.curBytes -= len(r.entries[0].Line)
		r.entries = r.entries[1:]
		r.dropped++
	}
	r.entries = append(r.entries, entry)
	r.curBytes += lineLen
	return entry
}

// Tail returns up to limit most recent LogEntries (or all buffered entries if limit <= 0).
func (r *RingLineBuffer) Tail(limit int) []LogEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	n := len(r.entries)
	if n == 0 {
		return nil
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]LogEntry, limit)
	copy(out, r.entries[n-limit:])
	return out
}

// Stats returns the total lines seen, currently buffered bytes, and evicted line count.
func (r *RingLineBuffer) Stats() (totalLines uint64, bufferedBytes int, evictedLines uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.totalLines, r.curBytes, r.dropped
}

// RotatingFileWriter writes process output to disk with size-based rotation and 0600 permissions.
// If the disk is full or the path becomes unwritable, it records the sink error without blocking the caller.
type RotatingFileWriter struct {
	mu              sync.Mutex
	filePath        string
	maxSizeBytes    int64
	maxRotatedFiles int
	file            *os.File
	currentSize     int64
	sinkErrors      atomic.Uint64
	lastSinkErr     string
}

// NewRotatingFileWriter creates a RotatingFileWriter for filePath.
func NewRotatingFileWriter(filePath string, maxSizeBytes int64, maxRotatedFiles int) (*RotatingFileWriter, error) {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return nil, nil
	}
	if maxSizeBytes <= 0 {
		maxSizeBytes = 5 * 1024 * 1024
	}
	if maxRotatedFiles <= 0 {
		maxRotatedFiles = 3
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o750); err != nil {
		return nil, err
	}
	w := &RotatingFileWriter{
		filePath:        filePath,
		maxSizeBytes:    maxSizeBytes,
		maxRotatedFiles: maxRotatedFiles,
	}
	if err := w.openOrCreateLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingFileWriter) openOrCreateLocked() error {
	f, err := os.OpenFile(w.filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	w.currentSize = info.Size()
	return nil
}

// WriteLine writes a line + newline to the log file, rotating when maxSizeBytes would be exceeded.
func (w *RotatingFileWriter) WriteLine(line string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	payloadLen := int64(len(line) + 1)
	if w.file == nil {
		if err := w.openOrCreateLocked(); err != nil {
			w.sinkErrors.Add(1)
			w.lastSinkErr = err.Error()
			return
		}
	}
	if w.currentSize+payloadLen > w.maxSizeBytes && w.currentSize > 0 {
		if err := w.rotateLocked(); err != nil {
			w.sinkErrors.Add(1)
			w.lastSinkErr = err.Error()
		}
	}
	if w.file == nil {
		return
	}
	n, err := io.WriteString(w.file, line+"\n")
	if err != nil {
		w.sinkErrors.Add(1)
		w.lastSinkErr = err.Error()
		return
	}
	w.currentSize += int64(n)
}

func (w *RotatingFileWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Sync()
		_ = w.file.Close()
		w.file = nil
	}
	// Shift existing rotated files: .2 -> .3, .1 -> .2, base -> .1
	oldest := w.filePath + "." + strconv.Itoa(w.maxRotatedFiles)
	_ = os.Remove(oldest)
	for i := w.maxRotatedFiles - 1; i >= 1; i-- {
		src := w.filePath + "." + strconv.Itoa(i)
		dst := w.filePath + "." + strconv.Itoa(i+1)
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, dst)
		}
	}
	if _, err := os.Stat(w.filePath); err == nil {
		_ = os.Rename(w.filePath, w.filePath+".1")
	}
	return w.openOrCreateLocked()
}

// SinkErrors returns the number of failed disk writes encountered by this writer.
func (w *RotatingFileWriter) SinkErrors() uint64 {
	if w == nil {
		return 0
	}
	return w.sinkErrors.Load()
}

// Close flushes and closes the underlying file handle.
func (w *RotatingFileWriter) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		err := w.file.Close()
		w.file = nil
		return err
	}
	return nil
}

// SlowConsumerPolicy defines how live log subscribers behave when their channel buffer is full.
type SlowConsumerPolicy uint8

const (
	SlowConsumerDropNewest SlowConsumerPolicy = iota
	SlowConsumerDropOldest
)

// LogSubscription receives live LogEntries without blocking the supervised process's pipe reader.
type LogSubscription struct {
	ID      string
	Ch      chan LogEntry
	policy  SlowConsumerPolicy
	Dropped atomic.Uint64
	cancel  func()
}

// Close unsubscribes and closes the subscription channel.
func (s *LogSubscription) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// ProcessOutputCapture manages separate stdout/stderr buffers, rotating files, and live subscribers for an instance.
type ProcessOutputCapture struct {
	instanceID   string
	stdoutBuf    *RingLineBuffer
	stderrBuf    *RingLineBuffer
	stdoutWriter *RotatingFileWriter
	stderrWriter *RotatingFileWriter

	subMu       sync.RWMutex
	subscribers map[string]*LogSubscription
	droppedSub  atomic.Uint64
}

func newProcessOutputCapture(instanceID string, policy OutputPolicy) (*ProcessOutputCapture, error) {
	stdoutW, err := NewRotatingFileWriter(policy.StdoutFile, policy.MaxFileSizeBytes, policy.MaxRotatedFiles)
	if err != nil {
		return nil, err
	}
	stderrW, err := NewRotatingFileWriter(policy.StderrFile, policy.MaxFileSizeBytes, policy.MaxRotatedFiles)
	if err != nil {
		_ = stdoutW.Close()
		return nil, err
	}
	return &ProcessOutputCapture{
		instanceID:   instanceID,
		stdoutBuf:    NewRingLineBuffer(policy.MaxBufferLines, policy.MaxBufferBytes),
		stderrBuf:    NewRingLineBuffer(policy.MaxBufferLines, policy.MaxBufferBytes),
		stdoutWriter: stdoutW,
		stderrWriter: stderrW,
		subscribers:  make(map[string]*LogSubscription),
	}, nil
}

func (c *ProcessOutputCapture) recordLine(stream StreamName, line string, now time.Time) {
	var entry LogEntry
	if stream == StreamStderr {
		entry = c.stderrBuf.Append(c.instanceID, StreamStderr, line, now)
		if c.stderrWriter != nil {
			c.stderrWriter.WriteLine(line)
		}
	} else {
		entry = c.stdoutBuf.Append(c.instanceID, StreamStdout, line, now)
		if c.stdoutWriter != nil {
			c.stdoutWriter.WriteLine(line)
		}
	}

	c.subMu.RLock()
	for _, sub := range c.subscribers {
		select {
		case sub.Ch <- entry:
		default:
			if sub.policy == SlowConsumerDropOldest {
				select {
				case <-sub.Ch:
				default:
				}
				select {
				case sub.Ch <- entry:
				default:
				}
			}
			sub.Dropped.Add(1)
			c.droppedSub.Add(1)
		}
	}
	c.subMu.RUnlock()
}

// ConsumeStream reads lines from r until EOF or pipe close, using a bounded scanner buffer
// so lines of arbitrary length never block or allocate unbounded memory.
func (c *ProcessOutputCapture) ConsumeStream(r io.Reader, stream StreamName) {
	br := bufio.NewReaderSize(r, 16*1024)
	var lineBuf strings.Builder
	maxLineCap := 64 * 1024

	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 {
			if lineBuf.Len() < maxLineCap {
				rem := maxLineCap - lineBuf.Len()
				if len(chunk) > rem {
					lineBuf.Write(chunk[:rem])
				} else {
					lineBuf.Write(chunk)
				}
			}
		}
		if !isPrefix && (len(chunk) > 0 || err == nil) {
			c.recordLine(stream, lineBuf.String(), time.Now().UTC())
			lineBuf.Reset()
		}
		if err != nil {
			if lineBuf.Len() > 0 {
				c.recordLine(stream, lineBuf.String(), time.Now().UTC())
				lineBuf.Reset()
			}
			return
		}
	}
}

// Subscribe creates a non-blocking live log subscription for this process.
func (c *ProcessOutputCapture) Subscribe(bufferSize int, policy SlowConsumerPolicy) *LogSubscription {
	if bufferSize <= 0 {
		bufferSize = 64
	}
	id := generateToken("logsub")
	var once sync.Once
	sub := &LogSubscription{
		ID:     id,
		Ch:     make(chan LogEntry, bufferSize),
		policy: policy,
	}
	sub.cancel = func() {
		once.Do(func() {
			c.subMu.Lock()
			delete(c.subscribers, id)
			close(sub.Ch)
			c.subMu.Unlock()
		})
	}
	c.subMu.Lock()
	c.subscribers[id] = sub
	c.subMu.Unlock()
	return sub
}

// Close closes rotating file handles and active subscriber channels.
func (c *ProcessOutputCapture) Close() {
	if c == nil {
		return
	}
	_ = c.stdoutWriter.Close()
	_ = c.stderrWriter.Close()
	c.subMu.Lock()
	for id, sub := range c.subscribers {
		delete(c.subscribers, id)
		close(sub.Ch)
	}
	c.subMu.Unlock()
}

// ============================================================================
// Durable Atomic State Store & PID-Reuse Identity Reconciliation
// ============================================================================

// PersistedInstanceRecord stores durable state for a managed process instance across supervisor restarts.
type PersistedInstanceRecord struct {
	InstanceID   string          `json:"instance_id"`
	TemplateName string          `json:"template_name"`
	State        ProcessState    `json:"state"`
	Identity     ProcessIdentity `json:"identity"`
	LastExitCode int             `json:"last_exit_code"`
	RestartCount int             `json:"restart_count"`
	UpdatedAtUTC time.Time       `json:"updated_at_utc"`
}

// PersistedSupervisorSnapshot is serialized to disk with a SHA-256 integrity envelope.
type PersistedSupervisorSnapshot struct {
	Version      int                                `json:"version"`
	SavedAtUTC   time.Time                          `json:"saved_at_utc"`
	Specs        map[string]ProcessSpec             `json:"specs"`
	Instances    map[string]PersistedInstanceRecord `json:"instances"`
	SHA256Digest string                             `json:"sha256_digest"`
}

// RecoveryReport summarizes the reconciliation of persisted state upon supervisor startup.
type RecoveryReport struct {
	RestoredSpecs      int       `json:"restored_specs"`
	AdoptedInstances   []string  `json:"adopted_instances,omitempty"`
	VerifiedAlivePIDs  []int     `json:"verified_alive_pids,omitempty"`
	StaleDeadInstances []string  `json:"stale_dead_instances,omitempty"`
	IdentityMismatches []string  `json:"identity_mismatches,omitempty"`
	RecoveredAtUTC     time.Time `json:"recovered_at_utc"`
}

// StateStore persists supervisor state and per-instance identity leases atomically on disk.
type StateStore struct {
	mu       sync.Mutex
	rootDir  string
	filePath string
	leaseDir string
	lockFile *os.File
}

// NewStateStore initializes a durable StateStore inside rootDir with 0700 directory permissions.
func NewStateStore(rootDir string) (*StateStore, error) {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return nil, nil
	}
	leaseDir := filepath.Join(rootDir, "leases")
	if err := os.MkdirAll(leaseDir, 0o700); err != nil {
		return nil, err
	}
	return &StateStore{
		rootDir:  rootDir,
		filePath: filepath.Join(rootDir, "supervisor_state.json"),
		leaseDir: leaseDir,
	}, nil
}

func computeSnapshotDigest(snap PersistedSupervisorSnapshot) string {
	snap.SHA256Digest = ""
	b, _ := json.Marshal(snap)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Save writes snap atomically to disk with 0600 permissions and an embedded SHA-256 digest.
func (s *StateStore) Save(snap PersistedSupervisorSnapshot) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	snap.Version = 1
	if snap.SavedAtUTC.IsZero() {
		snap.SavedAtUTC = time.Now().UTC()
	}
	snap.SHA256Digest = computeSnapshotDigest(snap)

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := s.filePath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, s.filePath)
}

// Load reads and verifies the persisted supervisor state from disk.
func (s *StateStore) Load() (*PersistedSupervisorSnapshot, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var snap PersistedSupervisorSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, fmt.Errorf("%w: malformed JSON: %v", ErrCorruptedState, err)
	}
	expected := computeSnapshotDigest(snap)
	if snap.SHA256Digest == "" || snap.SHA256Digest != expected {
		return nil, fmt.Errorf("%w: SHA-256 digest mismatch", ErrCorruptedState)
	}
	return &snap, nil
}

// WriteInstanceLease records the active ProcessIdentity lease file for instanceID.
func (s *StateStore) WriteInstanceLease(id ProcessIdentity) error {
	if s == nil || id.InstanceID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	b, err := json.Marshal(id)
	if err != nil {
		return err
	}
	p := filepath.Join(s.leaseDir, id.InstanceID+".lease")
	return os.WriteFile(p, b, 0o600)
}

// RemoveInstanceLease removes the identity lease file when a process exits cleanly.
func (s *StateStore) RemoveInstanceLease(instanceID string) {
	if s == nil || instanceID == "" {
		return
	}
	s.mu.Lock()
	_ = os.Remove(filepath.Join(s.leaseDir, instanceID+".lease"))
	s.mu.Unlock()
}

// VerifyPersistedIdentity checks whether a persisted ProcessIdentity corresponds to a live process
// that still matches its recorded lease and command fingerprint, protecting against OS PID reuse.
func (s *StateStore) VerifyPersistedIdentity(id ProcessIdentity, expectedCommandHash string) (alive bool, verified bool) {
	if id.PID <= 0 || !isPlatformPIDAlive(id.PID) {
		return false, false
	}
	if id.CommandHash == "" || id.InstanceToken == "" || id.CommandHash != expectedCommandHash {
		return true, false
	}
	if s != nil {
		raw, err := os.ReadFile(filepath.Join(s.leaseDir, id.InstanceID+".lease"))
		if err != nil {
			return true, false
		}
		var lease ProcessIdentity
		if err := json.Unmarshal(raw, &lease); err != nil {
			return true, false
		}
		if lease.PID != id.PID || lease.InstanceToken != id.InstanceToken || lease.CommandHash != expectedCommandHash {
			return true, false
		}
	}
	if !verifyPlatformProcessIdentity(id) {
		return true, false
	}
	return true, true
}
