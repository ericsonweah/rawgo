package scheduler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Version is the semantic version of the rawgo-scheduler primitive module.
const Version = "0.2.0"

func effectiveFencingToken(tok LeaseToken) uint64 {
	if tok.FencingToken != 0 {
		return tok.FencingToken
	}
	return tok.FenceToken
}

func randomOwnerHex() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "leader-" + hex.EncodeToString(b[:])
}

// ============================================================================
// 1. Monotonic-Epoch LeaseCoordinator Implementations & FencedTaskGuard
// ============================================================================

type leaseStateEntry struct {
	Epoch uint64     `json:"epoch"`
	Held  bool       `json:"held"`
	Token LeaseToken `json:"token"`
}

type sharedMemoryLeaseStore struct {
	mu      sync.Mutex
	clock   Clock
	entries map[string]*leaseStateEntry
}

// MemoryLeaseOptions configures an in-process monotonic-epoch [MemoryLeaseCoordinator].
type MemoryLeaseOptions struct {
	// OwnerID identifies this scheduler node/leader (auto-generated if empty).
	OwnerID string
	// Clock supplies deterministic or real time (defaults to RealClock{}).
	Clock Clock
}

// MemoryLeaseCoordinator is an in-memory [LeaseCoordinator] issuing leases with strictly
// monotonically increasing FencingToken values (1, 2, 3, ...) across leadership handoffs,
// TTL expirations, and forced preemptions. Multiple scheduler instances in the same process
// can compete against the same lease table via [MemoryLeaseCoordinator.WithOwner].
type MemoryLeaseCoordinator struct {
	ownerID string
	store   *sharedMemoryLeaseStore
}

// NewMemoryLeaseCoordinator creates a new [MemoryLeaseCoordinator].
func NewMemoryLeaseCoordinator(opts ...MemoryLeaseOptions) *MemoryLeaseCoordinator {
	var cfg MemoryLeaseOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	clk := cfg.Clock
	if clk == nil {
		clk = RealClock{}
	}
	owner := strings.TrimSpace(cfg.OwnerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	return &MemoryLeaseCoordinator{
		ownerID: owner,
		store: &sharedMemoryLeaseStore{
			clock:   clk,
			entries: make(map[string]*leaseStateEntry),
		},
	}
}

// WithOwner returns a peer [MemoryLeaseCoordinator] handle sharing the exact same underlying
// monotonic epoch table and clock under a distinct OwnerID (ideal for multi-leader cluster tests).
func (m *MemoryLeaseCoordinator) WithOwner(ownerID string) *MemoryLeaseCoordinator {
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	return &MemoryLeaseCoordinator{
		ownerID: owner,
		store:   m.store,
	}
}

// OwnerID returns the coordinator's configured owner identifier.
func (m *MemoryLeaseCoordinator) OwnerID() string { return m.ownerID }

// Acquire attempts to acquire the lease for scheduleID for duration ttl.
// Every successful acquisition (initial, post-release handoff, or post-expiration takeover)
// increments the schedule's FencingToken strictly monotonically (1, 2, 3, ...).
func (m *MemoryLeaseCoordinator) Acquire(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, bool, error) {
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, false, err
	}
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, false, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	m.store.mu.Lock()
	defer m.store.mu.Unlock()

	now := m.store.clock.Now().UTC()
	rec := m.store.entries[scheduleID]
	if rec == nil {
		rec = &leaseStateEntry{}
		m.store.entries[scheduleID] = rec
	}
	if rec.Held && now.Before(rec.Token.ExpiresAt) {
		return LeaseToken{}, false, nil
	}

	rec.Epoch++
	tok := LeaseToken{
		OwnerID:      m.ownerID,
		ScheduleID:   scheduleID,
		OccurrenceID: occurrenceID,
		FenceToken:   rec.Epoch,
		FencingToken: rec.Epoch,
		ExpiresAt:    now.Add(ttl),
	}
	rec.Held = true
	rec.Token = tok
	return tok, true, nil
}

// Renew extends an active, non-expired, non-preempted lease without regressing its FencingToken.
func (m *MemoryLeaseCoordinator) Renew(ctx context.Context, token LeaseToken, ttl time.Duration) (LeaseToken, error) {
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, err
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	ft := effectiveFencingToken(token)

	m.store.mu.Lock()
	defer m.store.mu.Unlock()

	now := m.store.clock.Now().UTC()
	rec := m.store.entries[token.ScheduleID]
	if rec == nil || !rec.Held || rec.Epoch != ft || rec.Token.OwnerID != token.OwnerID || !now.Before(rec.Token.ExpiresAt) {
		return LeaseToken{}, fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
	}
	rec.Token.ExpiresAt = now.Add(ttl)
	return rec.Token, nil
}

// Release relinquishes an active lease ONLY if token's FencingToken and OwnerID still match
// the current epoch, preventing a GC-paused former leader from unlocking a newer leader's lease.
func (m *MemoryLeaseCoordinator) Release(ctx context.Context, token LeaseToken) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ft := effectiveFencingToken(token)

	m.store.mu.Lock()
	defer m.store.mu.Unlock()

	rec := m.store.entries[token.ScheduleID]
	if rec == nil || !rec.Held {
		return nil
	}
	if rec.Epoch != ft || (token.OwnerID != "" && rec.Token.OwnerID != token.OwnerID) {
		return fmt.Errorf("%w: token=%d current_epoch=%d", ErrStaleFencingToken, ft, rec.Epoch)
	}
	rec.Held = false
	return nil
}

// ForcePreempt forcefully revokes any currently held lease on scheduleID and issues a new lease
// to m's OwnerID with a strictly incremented FencingToken.
func (m *MemoryLeaseCoordinator) ForcePreempt(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, error) {
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, err
	}
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	m.store.mu.Lock()
	defer m.store.mu.Unlock()

	now := m.store.clock.Now().UTC()
	rec := m.store.entries[scheduleID]
	if rec == nil {
		rec = &leaseStateEntry{}
		m.store.entries[scheduleID] = rec
	}
	rec.Epoch++
	tok := LeaseToken{
		OwnerID:      m.ownerID,
		ScheduleID:   scheduleID,
		OccurrenceID: occurrenceID,
		FenceToken:   rec.Epoch,
		FencingToken: rec.Epoch,
		ExpiresAt:    now.Add(ttl),
	}
	rec.Held = true
	rec.Token = tok
	return tok, nil
}

// CurrentEpoch returns the highest FencingToken ever issued for scheduleID (0 if never acquired).
func (m *MemoryLeaseCoordinator) CurrentEpoch(scheduleID string) uint64 {
	m.store.mu.Lock()
	defer m.store.mu.Unlock()
	if rec := m.store.entries[strings.TrimSpace(scheduleID)]; rec != nil {
		return rec.Epoch
	}
	return 0
}

var _ LeaseCoordinator = (*MemoryLeaseCoordinator)(nil)

// FileLeaseOptions configures a crash-safe, flock-coordinated [FileLeaseCoordinator].
type FileLeaseOptions struct {
	// Path is the lease state file path (created with 0600 permissions).
	Path string
	// OwnerID identifies this scheduler instance/process (auto-generated if empty).
	OwnerID string
	// Clock supplies deterministic or real time (defaults to RealClock{}).
	Clock Clock
	// SyncWrites controls whether state mutations fsync temporary files and parent dir before/after rename (default true).
	SyncWrites *bool
}

type persistedFileLeaseState struct {
	Version  int                         `json:"version"`
	Checksum uint32                      `json:"checksum"`
	Entries  map[string]*leaseStateEntry `json:"entries"`
}

type persistedFileLeasePayload struct {
	Version int                         `json:"version"`
	Entries map[string]*leaseStateEntry `json:"entries"`
}

const fileLeaseFormatVersion = 1

var (
	fileLeaseMuRegistry = struct {
		mu    sync.Mutex
		locks map[string]*sync.Mutex
	}{
		locks: make(map[string]*sync.Mutex),
	}
)

func getProcessFileLeaseMutex(canonicalPath string) *sync.Mutex {
	fileLeaseMuRegistry.mu.Lock()
	defer fileLeaseMuRegistry.mu.Unlock()
	m, ok := fileLeaseMuRegistry.locks[canonicalPath]
	if !ok {
		m = &sync.Mutex{}
		fileLeaseMuRegistry.locks[canonicalPath] = m
	}
	return m
}

// FileLeaseCoordinator is a crash-safe, multi-process [LeaseCoordinator] backed by an OS
// advisory flock lockfile (<path>.lock) and atomic 0600 write-fsync-rename persistence
// with CRC32C integrity verification. Monotonic FencingToken epochs survive restarts.
type FileLeaseCoordinator struct {
	path       string
	lockPath   string
	dir        string
	ownerID    string
	clock      Clock
	syncWrites bool
	procMu     *sync.Mutex
}

// NewFileLeaseCoordinator creates a crash-safe [FileLeaseCoordinator] targeting opts.Path.
func NewFileLeaseCoordinator(opts FileLeaseOptions) (*FileLeaseCoordinator, error) {
	clean := filepath.Clean(strings.TrimSpace(opts.Path))
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("%w: FileLeaseOptions.Path is required", ErrInvalidDefinition)
	}
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("scheduler: mkdir lease dir %q: %w", dir, err)
	}
	absPath, err := filepath.Abs(clean)
	if err != nil {
		absPath = clean
	}
	if evalDir, err := filepath.EvalSymlinks(filepath.Dir(absPath)); err == nil {
		absPath = filepath.Join(evalDir, filepath.Base(absPath))
	}

	clk := opts.Clock
	if clk == nil {
		clk = RealClock{}
	}
	owner := strings.TrimSpace(opts.OwnerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	syncW := true
	if opts.SyncWrites != nil {
		syncW = *opts.SyncWrites
	}

	fc := &FileLeaseCoordinator{
		path:       absPath,
		lockPath:   absPath + ".lock",
		dir:        filepath.Dir(absPath),
		ownerID:    owner,
		clock:      clk,
		syncWrites: syncW,
		procMu:     getProcessFileLeaseMutex(absPath),
	}

	// Validate any existing lease file on startup under exclusive lock
	err = fc.withExclusiveLock(context.Background(), func() error {
		_, err := fc.loadStateLocked()
		return err
	})
	if err != nil {
		return nil, err
	}
	return fc, nil
}

// OwnerID returns the coordinator's configured owner identifier.
func (fc *FileLeaseCoordinator) OwnerID() string { return fc.ownerID }

func (fc *FileLeaseCoordinator) withExclusiveLock(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fc.procMu.Lock()
	defer fc.procMu.Unlock()

	lf, err := os.OpenFile(fc.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("scheduler: open lease lock %q: %w", fc.lockPath, err)
	}
	defer func() { _ = lf.Close() }()

	var retryTimer *time.Timer
	for {
		if err := tryLockFile(lf); err == nil {
			break
		}
		if retryTimer == nil {
			retryTimer = time.NewTimer(time.Millisecond)
			defer retryTimer.Stop()
		} else {
			retryTimer.Reset(time.Millisecond)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-retryTimer.C:
		}
	}
	defer func() { _ = unlockFile(lf) }()

	return fn()
}

func computeFileLeaseChecksum(version int, entries map[string]*leaseStateEntry) (uint32, error) {
	raw, err := json.Marshal(persistedFileLeasePayload{
		Version: version,
		Entries: entries,
	})
	if err != nil {
		return 0, err
	}
	return crc32.Checksum(raw, crc32cTable), nil
}

func (fc *FileLeaseCoordinator) loadStateLocked() (*persistedFileLeaseState, error) {
	raw, err := os.ReadFile(fc.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &persistedFileLeaseState{
				Version: fileLeaseFormatVersion,
				Entries: make(map[string]*leaseStateEntry),
			}, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return &persistedFileLeaseState{
			Version: fileLeaseFormatVersion,
			Entries: make(map[string]*leaseStateEntry),
		}, nil
	}
	var st persistedFileLeaseState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("%w: corrupt lease file %q: %v", ErrCorruptState, fc.path, err)
	}
	if st.Version != fileLeaseFormatVersion {
		return nil, fmt.Errorf("%w: lease file version %d", ErrUnsupportedStateVersion, st.Version)
	}
	if st.Entries == nil {
		st.Entries = make(map[string]*leaseStateEntry)
	}
	wantSum, err := computeFileLeaseChecksum(st.Version, st.Entries)
	if err != nil {
		return nil, err
	}
	if st.Checksum != wantSum {
		return nil, fmt.Errorf("%w: lease file checksum mismatch (got %08x, want %08x)", ErrCorruptState, st.Checksum, wantSum)
	}
	return &st, nil
}

func (fc *FileLeaseCoordinator) saveStateLocked(st *persistedFileLeaseState) error {
	st.Version = fileLeaseFormatVersion
	sum, err := computeFileLeaseChecksum(st.Version, st.Entries)
	if err != nil {
		return err
	}
	st.Checksum = sum
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	tmpPath := fmt.Sprintf("%s.tmp.%s", fc.path, hex.EncodeToString(rnd[:]))

	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := tf.Write(raw); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if fc.syncWrites {
		if err := tf.Sync(); err != nil {
			_ = tf.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, fc.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if fc.syncWrites {
		if dh, err := os.Open(fc.dir); err == nil {
			_ = dh.Sync()
			_ = dh.Close()
		}
	}
	return nil
}

// Acquire atomically acquires the lease for scheduleID if unheld or expired, persisting
// the strictly incremented FencingToken (1, 2, 3, ...) via 0600 write-fsync-rename.
func (fc *FileLeaseCoordinator) Acquire(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, bool, error) {
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, false, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	var outTok LeaseToken
	var acquired bool
	err := fc.withExclusiveLock(ctx, func() error {
		st, err := fc.loadStateLocked()
		if err != nil {
			return err
		}
		now := fc.clock.Now().UTC()
		rec := st.Entries[scheduleID]
		if rec == nil {
			rec = &leaseStateEntry{}
			st.Entries[scheduleID] = rec
		}
		if rec.Held && now.Before(rec.Token.ExpiresAt) {
			acquired = false
			return nil
		}
		rec.Epoch++
		tok := LeaseToken{
			OwnerID:      fc.ownerID,
			ScheduleID:   scheduleID,
			OccurrenceID: occurrenceID,
			FenceToken:   rec.Epoch,
			FencingToken: rec.Epoch,
			ExpiresAt:    now.Add(ttl),
		}
		rec.Held = true
		rec.Token = tok
		if err := fc.saveStateLocked(st); err != nil {
			return err
		}
		outTok = tok
		acquired = true
		return nil
	})
	if err != nil {
		return LeaseToken{}, false, err
	}
	return outTok, acquired, nil
}

// Renew extends an active lease on disk ONLY if token's FencingToken and OwnerID still hold it.
func (fc *FileLeaseCoordinator) Renew(ctx context.Context, token LeaseToken, ttl time.Duration) (LeaseToken, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	ft := effectiveFencingToken(token)
	var updated LeaseToken
	err := fc.withExclusiveLock(ctx, func() error {
		st, err := fc.loadStateLocked()
		if err != nil {
			return err
		}
		now := fc.clock.Now().UTC()
		rec := st.Entries[token.ScheduleID]
		if rec == nil || !rec.Held || rec.Epoch != ft || rec.Token.OwnerID != token.OwnerID || !now.Before(rec.Token.ExpiresAt) {
			return fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
		}
		rec.Token.ExpiresAt = now.Add(ttl)
		if err := fc.saveStateLocked(st); err != nil {
			return err
		}
		updated = rec.Token
		return nil
	})
	if err != nil {
		return LeaseToken{}, err
	}
	return updated, nil
}

// Release releases the lease on disk ONLY if token's FencingToken matches the active epoch.
func (fc *FileLeaseCoordinator) Release(ctx context.Context, token LeaseToken) error {
	ft := effectiveFencingToken(token)
	return fc.withExclusiveLock(ctx, func() error {
		st, err := fc.loadStateLocked()
		if err != nil {
			return err
		}
		rec := st.Entries[token.ScheduleID]
		if rec == nil || !rec.Held {
			return nil
		}
		if rec.Epoch != ft || (token.OwnerID != "" && rec.Token.OwnerID != token.OwnerID) {
			return fmt.Errorf("%w: token=%d current_epoch=%d", ErrStaleFencingToken, ft, rec.Epoch)
		}
		rec.Held = false
		return fc.saveStateLocked(st)
	})
}

// ForcePreempt forcefully preempts any active lease on scheduleID and persists a new lease
// for fc's OwnerID with a strictly incremented FencingToken.
func (fc *FileLeaseCoordinator) ForcePreempt(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, error) {
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	var outTok LeaseToken
	err := fc.withExclusiveLock(ctx, func() error {
		st, err := fc.loadStateLocked()
		if err != nil {
			return err
		}
		now := fc.clock.Now().UTC()
		rec := st.Entries[scheduleID]
		if rec == nil {
			rec = &leaseStateEntry{}
			st.Entries[scheduleID] = rec
		}
		rec.Epoch++
		tok := LeaseToken{
			OwnerID:      fc.ownerID,
			ScheduleID:   scheduleID,
			OccurrenceID: occurrenceID,
			FenceToken:   rec.Epoch,
			FencingToken: rec.Epoch,
			ExpiresAt:    now.Add(ttl),
		}
		rec.Held = true
		rec.Token = tok
		if err := fc.saveStateLocked(st); err != nil {
			return err
		}
		outTok = tok
		return nil
	})
	if err != nil {
		return LeaseToken{}, err
	}
	return outTok, nil
}

var _ LeaseCoordinator = (*FileLeaseCoordinator)(nil)

// FencedTaskGuard protects downstream task targets, storage writers, and queue consumers
// against split-brain / GC-paused zombie scheduler leaders by enforcing monotonic
// per-schedule fencing high-water marks.
type FencedTaskGuard struct {
	mu             sync.Mutex
	highWaterMarks map[string]uint64
}

// NewFencedTaskGuard creates an initialized [FencedTaskGuard].
func NewFencedTaskGuard() *FencedTaskGuard {
	return &FencedTaskGuard{
		highWaterMarks: make(map[string]uint64),
	}
}

// ValidateAndAdvance checks fencingToken against the recorded high-water mark for scheduleKey.
// If fencingToken == 0 or fencingToken < highWaterMark, it permanently rejects the operation
// with [ErrStaleFencingToken]. Otherwise, it advances highWaterMark to max(highWaterMark, fencingToken).
func (g *FencedTaskGuard) ValidateAndAdvance(scheduleKey string, fencingToken uint64) error {
	scheduleKey = strings.TrimSpace(scheduleKey)
	if scheduleKey == "" {
		return fmt.Errorf("%w: empty scheduleKey", ErrInvalidDefinition)
	}
	if fencingToken == 0 {
		return fmt.Errorf("%w: schedule=%q zero fencing token is invalid", ErrStaleFencingToken, scheduleKey)
	}

	g.mu.Lock()
	hwm := g.highWaterMarks[scheduleKey]
	if fencingToken < hwm {
		g.mu.Unlock()
		return fmt.Errorf("%w: schedule=%q token=%d < high_water_mark=%d", ErrStaleFencingToken, scheduleKey, fencingToken, hwm)
	}
	if fencingToken > hwm {
		g.highWaterMarks[scheduleKey] = fencingToken
	}
	g.mu.Unlock()
	return nil
}

// HighWaterMark returns the highest fencing token accepted so far for scheduleKey.
func (g *FencedTaskGuard) HighWaterMark(scheduleKey string) uint64 {
	g.mu.Lock()
	hwm := g.highWaterMarks[strings.TrimSpace(scheduleKey)]
	g.mu.Unlock()
	return hwm
}

// WrapHandler wraps fn so any execution carrying a stale FencingToken is rejected before fn runs.
func (g *FencedTaskGuard) WrapHandler(fn HandlerFunc) HandlerFunc {
	return func(ctx context.Context, exec ExecutionContext) error {
		if err := g.ValidateAndAdvance(exec.ScheduleID, exec.FencingToken); err != nil {
			return err
		}
		return fn(ctx, exec)
	}
}

// WrapDispatcher wraps d so any dispatch carrying a stale FencingToken is rejected before d.Dispatch runs.
func (g *FencedTaskGuard) WrapDispatcher(d Dispatcher) Dispatcher {
	return DispatcherFunc(func(ctx context.Context, env DispatchEnvelope) error {
		if err := g.ValidateAndAdvance(env.ScheduleID, env.FencingToken); err != nil {
			return err
		}
		return d.Dispatch(ctx, env)
	})
}

// ============================================================================
// 2. Business-Day / Holiday Exclusion Calendars (HolidayCalendar)
// ============================================================================

// BusinessDayPolicy governs how scheduled occurrences falling on a holiday or
// excluded weekday are handled.
type BusinessDayPolicy string

const (
	// HolidaySkip skips occurrences landing on holidays/excluded weekdays and advances to the next matching business day.
	HolidaySkip BusinessDayPolicy = "skip"
	// HolidayNextBusinessDay shifts occurrences landing on holidays/excluded weekdays forward to the next business day, preserving local wall-clock time.
	HolidayNextBusinessDay BusinessDayPolicy = "next_business_day"
	// HolidayPrevBusinessDay shifts occurrences landing on holidays/excluded weekdays backward to the preceding business day, preserving local wall-clock time.
	HolidayPrevBusinessDay BusinessDayPolicy = "prev_business_day"
)

// AnnualHoliday represents a recurring calendar holiday observed every year on (Month, Day).
type AnnualHoliday struct {
	Month time.Month `json:"month"`
	Day   int        `json:"day"`
}

type ymdKey struct {
	year  int
	month time.Month
	day   int
}

type mdKey struct {
	month time.Month
	day   int
}

// HolidayCalendar defines business-day rules combining fixed YYYY-MM-DD dates,
// recurring annual (Month, Day) holidays, excluded time.Weekday sets (such as Saturday/Sunday),
// and a BusinessDayPolicy (HolidaySkip, HolidayNextBusinessDay, HolidayPrevBusinessDay).
type HolidayCalendar struct {
	Policy           BusinessDayPolicy `json:"policy"`
	FixedDates       []string          `json:"fixed_dates,omitempty"`
	AnnualHolidays   []AnnualHoliday   `json:"annual_holidays,omitempty"`
	ExcludedWeekdays []time.Weekday    `json:"excluded_weekdays,omitempty"`

	fixedSet   map[ymdKey]struct{}
	annualSet  map[mdKey]struct{}
	weekdaySet [7]bool
	compiled   bool
}

// NewHolidayCalendar constructs a [HolidayCalendar] with the given [BusinessDayPolicy]
// (defaulting to [HolidaySkip] when empty).
func NewHolidayCalendar(policy BusinessDayPolicy) *HolidayCalendar {
	if policy == "" {
		policy = HolidaySkip
	}
	return &HolidayCalendar{
		Policy:    policy,
		fixedSet:  make(map[ymdKey]struct{}),
		annualSet: make(map[mdKey]struct{}),
	}
}

// AddFixedDate adds one or more fixed "YYYY-MM-DD" holiday dates, validating strict calendar syntax.
func (hc *HolidayCalendar) AddFixedDate(dates ...string) error {
	if hc.fixedSet == nil {
		hc.fixedSet = make(map[ymdKey]struct{})
	}
	for _, raw := range dates {
		s := strings.TrimSpace(raw)
		if len(s) != 10 {
			return fmt.Errorf("%w: invalid fixed holiday date %q (expected YYYY-MM-DD)", ErrInvalidDefinition, raw)
		}
		parsed, err := time.Parse("2006-01-02", s)
		if err != nil {
			return fmt.Errorf("%w: invalid fixed holiday date %q: %v", ErrInvalidDefinition, raw, err)
		}
		hc.FixedDates = append(hc.FixedDates, s)
		y, m, d := parsed.Date()
		hc.fixedSet[ymdKey{year: y, month: m, day: d}] = struct{}{}
	}
	return nil
}

// WithFixedDates fluently adds YYYY-MM-DD dates (ignoring empty strings; validated on RegisterCalendar).
func (hc *HolidayCalendar) WithFixedDates(dates ...string) *HolidayCalendar {
	hc.FixedDates = append(hc.FixedDates, dates...)
	hc.compiled = false
	return hc
}

// AddAnnualHoliday registers a recurring annual (Month, Day) holiday.
func (hc *HolidayCalendar) AddAnnualHoliday(month time.Month, day int) error {
	if month < time.January || month > time.December || day < 1 || day > maxDaysPerMonth[int(month)] {
		return fmt.Errorf("%w: invalid annual holiday month=%d day=%d", ErrInvalidDefinition, month, day)
	}
	if hc.annualSet == nil {
		hc.annualSet = make(map[mdKey]struct{})
	}
	hc.AnnualHolidays = append(hc.AnnualHolidays, AnnualHoliday{Month: month, Day: day})
	hc.annualSet[mdKey{month: month, day: day}] = struct{}{}
	return nil
}

// WithAnnualHoliday fluently adds a recurring annual (Month, Day) holiday.
func (hc *HolidayCalendar) WithAnnualHoliday(month time.Month, day int) *HolidayCalendar {
	hc.AnnualHolidays = append(hc.AnnualHolidays, AnnualHoliday{Month: month, Day: day})
	hc.compiled = false
	return hc
}

// ExcludeWeekdays marks the specified weekdays (e.g. time.Saturday, time.Sunday) as non-business days.
func (hc *HolidayCalendar) ExcludeWeekdays(days ...time.Weekday) *HolidayCalendar {
	for _, wd := range days {
		if wd >= time.Sunday && wd <= time.Saturday {
			hc.ExcludedWeekdays = append(hc.ExcludedWeekdays, wd)
			hc.weekdaySet[int(wd)] = true
		}
	}
	return hc
}

// ExcludeWeekends excludes Saturday and Sunday.
func (hc *HolidayCalendar) ExcludeWeekends() *HolidayCalendar {
	return hc.ExcludeWeekdays(time.Saturday, time.Sunday)
}

func (hc *HolidayCalendar) compileAndClone() (*HolidayCalendar, error) {
	if hc == nil {
		return nil, fmt.Errorf("%w: nil HolidayCalendar", ErrInvalidDefinition)
	}
	policy := hc.Policy
	if policy == "" {
		policy = HolidaySkip
	}
	switch policy {
	case HolidaySkip, HolidayNextBusinessDay, HolidayPrevBusinessDay:
	default:
		return nil, fmt.Errorf("%w: unsupported BusinessDayPolicy %q", ErrInvalidDefinition, policy)
	}

	out := &HolidayCalendar{
		Policy:    policy,
		fixedSet:  make(map[ymdKey]struct{}, len(hc.FixedDates)),
		annualSet: make(map[mdKey]struct{}, len(hc.AnnualHolidays)),
		compiled:  true,
	}

	for _, raw := range hc.FixedDates {
		s := strings.TrimSpace(raw)
		if len(s) != 10 {
			return nil, fmt.Errorf("%w: invalid fixed holiday date %q (expected YYYY-MM-DD)", ErrInvalidDefinition, raw)
		}
		parsed, err := time.Parse("2006-01-02", s)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid fixed holiday date %q: %v", ErrInvalidDefinition, raw, err)
		}
		y, m, d := parsed.Date()
		key := ymdKey{year: y, month: m, day: d}
		if _, dup := out.fixedSet[key]; !dup {
			out.fixedSet[key] = struct{}{}
			out.FixedDates = append(out.FixedDates, s)
		}
	}
	for k := range hc.fixedSet {
		if _, dup := out.fixedSet[k]; !dup {
			out.fixedSet[k] = struct{}{}
			out.FixedDates = append(out.FixedDates, fmt.Sprintf("%04d-%02d-%02d", k.year, int(k.month), k.day))
		}
	}

	for _, ah := range hc.AnnualHolidays {
		if ah.Month < time.January || ah.Month > time.December || ah.Day < 1 || ah.Day > maxDaysPerMonth[int(ah.Month)] {
			return nil, fmt.Errorf("%w: invalid annual holiday (%v, %d)", ErrInvalidDefinition, ah.Month, ah.Day)
		}
		key := mdKey{month: ah.Month, day: ah.Day}
		if _, dup := out.annualSet[key]; !dup {
			out.annualSet[key] = struct{}{}
			out.AnnualHolidays = append(out.AnnualHolidays, ah)
		}
	}
	for k := range hc.annualSet {
		if _, dup := out.annualSet[k]; !dup {
			out.annualSet[k] = struct{}{}
			out.AnnualHolidays = append(out.AnnualHolidays, AnnualHoliday{Month: k.month, Day: k.day})
		}
	}

	out.weekdaySet = hc.weekdaySet
	for _, wd := range hc.ExcludedWeekdays {
		if wd < time.Sunday || wd > time.Saturday {
			return nil, fmt.Errorf("%w: invalid weekday %d", ErrInvalidDefinition, wd)
		}
		out.weekdaySet[int(wd)] = true
	}
	excludedCount := 0
	for d := 0; d < 7; d++ {
		if out.weekdaySet[d] {
			excludedCount++
			out.ExcludedWeekdays = append(out.ExcludedWeekdays, time.Weekday(d))
		}
	}
	if excludedCount == 7 {
		return nil, fmt.Errorf("%w: HolidayCalendar cannot exclude all 7 weekdays", ErrInvalidDefinition)
	}
	return out, nil
}

func (hc *HolidayCalendar) isYMDHoliday(y int, m time.Month, d int, wd time.Weekday) bool {
	if hc.weekdaySet[int(wd)] {
		return true
	}
	if hc.annualSet != nil {
		if _, ok := hc.annualSet[mdKey{month: m, day: d}]; ok {
			return true
		}
	}
	if hc.fixedSet != nil {
		if _, ok := hc.fixedSet[ymdKey{year: y, month: m, day: d}]; ok {
			return true
		}
	}
	return false
}

// IsHoliday reports whether t (evaluated in loc, or UTC if loc == nil) falls on an
// excluded weekday, fixed YYYY-MM-DD holiday, or recurring annual holiday.
func (hc *HolidayCalendar) IsHoliday(t time.Time, loc *time.Location) bool {
	if hc == nil {
		return false
	}
	if loc == nil {
		loc = time.UTC
	}
	if !hc.compiled {
		if compiled, err := hc.compileAndClone(); err == nil {
			hc = compiled
		}
	}
	lt := t.In(loc)
	y, m, d := lt.Date()
	return hc.isYMDHoliday(y, m, d, lt.Weekday())
}

// IsBusinessDay reports whether t falls on a valid business day in loc.
func (hc *HolidayCalendar) IsBusinessDay(t time.Time, loc *time.Location) bool {
	return !hc.IsHoliday(t, loc)
}

func constructLocalTimeDSTSafe(y int, m time.Month, d, hr, min, sec, nsec int, loc *time.Location, dstPolicy DSTPolicy) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	cand := time.Date(y, m, d, hr, min, sec, nsec, loc)
	cy, cm, cd := cand.Date()
	chr, cmin, csec := cand.Clock()
	if cy == y && cm == m && cd == d && chr == hr && cmin == min && csec == sec {
		return cand, true
	}
	// Nonexistent local wall-clock time during a spring-forward DST gap on the target business day:
	if dstPolicy == DSTSkipNonexistent {
		return time.Time{}, false
	}
	// Coalesce forward to the DST transition boundary (e.g. 02:30 -> 03:00 local).
	probe := time.Date(y, m, d, hr, 0, 0, 0, loc)
	for step := 0; step < 180; step++ {
		next := probe.Add(time.Minute)
		_, off1 := probe.Zone()
		_, off2 := next.Zone()
		if off2 > off1 {
			return next, true
		}
		probe = next
	}
	return cand, true
}

// Adjust applies hc.Policy to t in loc:
//   - If t is already a business day, returns (t.In(loc), true).
//   - Under HolidaySkip, returns (time.Time{}, false) to indicate the occurrence is skipped.
//   - Under HolidayNextBusinessDay / HolidayPrevBusinessDay, shifts day-by-day forward or backward
//     in loc while preserving local wall-clock time.
func (hc *HolidayCalendar) Adjust(t time.Time, loc *time.Location, dstPolicy ...DSTPolicy) (time.Time, bool) {
	if hc == nil {
		if loc == nil {
			loc = time.UTC
		}
		return t.In(loc), true
	}
	if loc == nil {
		loc = time.UTC
	}
	if !hc.compiled {
		if compiled, err := hc.compileAndClone(); err == nil {
			hc = compiled
		}
	}
	dp := DSTSkipForwardRunOnce
	if len(dstPolicy) > 0 && dstPolicy[0] != "" {
		dp = dstPolicy[0]
	}

	lt := t.In(loc)
	y, m, d := lt.Date()
	if !hc.isYMDHoliday(y, m, d, lt.Weekday()) {
		return lt, true
	}

	policy := hc.Policy
	if policy == "" {
		policy = HolidaySkip
	}
	if policy == HolidaySkip {
		return time.Time{}, false
	}

	hr, min, sec := lt.Clock()
	nsec := lt.Nanosecond()
	stepDays := 1
	if policy == HolidayPrevBusinessDay {
		stepDays = -1
	}

	curDate := time.Date(y, m, d, 12, 0, 0, 0, time.UTC) // noon UTC avoids any DST drift during pure calendar date stepping
	for i := 0; i < 400; i++ {
		curDate = curDate.AddDate(0, 0, stepDays)
		cy, cm, cd := curDate.Date()
		if !hc.isYMDHoliday(cy, cm, cd, curDate.Weekday()) {
			return constructLocalTimeDSTSafe(cy, cm, cd, hr, min, sec, nsec, loc, dp)
		}
	}
	return time.Time{}, false
}

// nextCronWithCalendar computes the earliest calendar-adjusted cron occurrence strictly after afterUTC.
func (hc *HolidayCalendar) nextCronWithCalendar(cs *CronSchedule, afterUTC time.Time, loc *time.Location, domdow CronDOMDOWMode, dst DSTPolicy) (time.Time, bool) {
	if cs == nil {
		return time.Time{}, false
	}
	rawCursor := afterUTC
	const maxRawProbes = 4096

	for probe := 0; probe < maxRawProbes; probe++ {
		rawNext, ok := cs.NextInLocation(rawCursor, loc, domdow, dst)
		if !ok || !rawNext.UTC().After(rawCursor) {
			return time.Time{}, false
		}
		rawCursor = rawNext.UTC()

		adj, keep := hc.Adjust(rawNext, loc, dst)
		if !keep {
			continue
		}
		adjUTC := adj.UTC()
		if !adjUTC.After(afterUTC) {
			continue
		}

		// Under HolidayPrevBusinessDay, check a bounded lookahead across any immediately
		// adjacent holiday window in case a multi-hour cron shifts an early morning holiday
		// slot onto the same business day earlier than a late afternoon slot on that day.
		if hc.Policy == HolidayPrevBusinessDay {
			bestUTC := adjUTC
			lookCursor := rawCursor
			for look := 0; look < 16; look++ {
				candRaw, cok := cs.NextInLocation(lookCursor, loc, domdow, dst)
				if !cok || !candRaw.UTC().After(lookCursor) {
					break
				}
				lookCursor = candRaw.UTC()
				if candRaw.UTC().Sub(bestUTC) > 10*24*time.Hour {
					break
				}
				if candAdj, ckeep := hc.Adjust(candRaw, loc, dst); ckeep {
					cu := candAdj.UTC()
					if cu.After(afterUTC) && cu.Before(bestUTC) {
						bestUTC = cu
					}
				}
			}
			return bestUTC.In(loc), true
		}

		return adj, true
	}
	return time.Time{}, false
}

func (hc *HolidayCalendar) adjustFixedSlot(rawNom time.Time, interval time.Duration, strictlyAfterUTC time.Time, loc *time.Location, dst DSTPolicy) (time.Time, bool) {
	cand := rawNom.UTC()
	for i := 0; i < 4096; i++ {
		if adj, keep := hc.Adjust(cand, loc, dst); keep {
			if adj.UTC().After(strictlyAfterUTC) || strictlyAfterUTC.IsZero() {
				return adj.UTC(), true
			}
		}
		if interval <= 0 {
			return time.Time{}, false
		}
		cand = cand.Add(interval)
	}
	return time.Time{}, false
}

// RegisterCalendar registers or updates a named [HolidayCalendar] on the scheduler.
// Any active schedules referencing name via [Definition.CalendarName] immediately
// recompute their NextRunAt in their configured IANA TimeZone.
func (s *Scheduler) RegisterCalendar(name string, cal *HolidayCalendar) error {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	err := s.registerCalendarLocked(name, cal, true)
	s.mu.Unlock()
	if err == nil {
		s.signalWake()
	}
	return err
}

func (s *Scheduler) registerCalendarLocked(name string, cal *HolidayCalendar, recomputeExisting bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: calendar name must be non-empty", ErrInvalidDefinition)
	}
	compiled, err := cal.compileAndClone()
	if err != nil {
		return err
	}
	s.calendars[name] = compiled

	if recomputeExisting {
		now := s.clock.Now().UTC()
		for _, st := range s.schedulesByID {
			if st.def.CalendarName == name && st.status != StatusCompleted {
				if nom, ok := s.computeInitialNominalLocked(st.def, st.cronSched, st.loc, now); ok {
					st.lastNominalAt = nom
					st.nextRunAt = s.applyJitter(nom, st.def.Jitter)
					_ = s.persistScheduleUpsertLocked(st, now)
				}
			}
		}
	}
	return nil
}

func (s *Scheduler) calendarForLocked(st *scheduleState) *HolidayCalendar {
	if st == nil || st.def.CalendarName == "" {
		return nil
	}
	return s.calendars[st.def.CalendarName]
}

func (s *Scheduler) computeInitialNominalWithCalendarLocked(def Definition, cronSched *CronSchedule, loc *time.Location, cal *HolidayCalendar, nowUTC time.Time) (time.Time, bool) {
	switch def.Kind {
	case KindOneTimeAt:
		adj, ok := cal.Adjust(def.RunAt.UTC(), loc, def.DSTPolicy)
		if !ok {
			return time.Time{}, false
		}
		return adj.UTC(), true
	case KindOneTimeDelay:
		anchor := nowUTC
		if !def.RunAt.IsZero() {
			anchor = def.RunAt.UTC()
		}
		adj, ok := cal.Adjust(anchor.Add(def.Delay), loc, def.DSTPolicy)
		if !ok {
			return time.Time{}, false
		}
		return adj.UTC(), true
	case KindFixedRate, KindFixedDelay:
		var base time.Time
		var afterBound time.Time
		if !def.RunAt.IsZero() {
			base = def.RunAt.UTC()
		} else if def.Delay > 0 {
			base = nowUTC.Add(def.Delay)
			afterBound = nowUTC
		} else {
			base = nowUTC.Add(def.Interval)
			afterBound = nowUTC
		}
		return cal.adjustFixedSlot(base, def.Interval, afterBound, loc, def.DSTPolicy)
	case KindCron:
		anchor := nowUTC
		if !def.RunAt.IsZero() && def.RunAt.UTC().After(nowUTC) {
			anchor = def.RunAt.UTC().Add(-time.Second)
		}
		next, ok := cal.nextCronWithCalendar(cronSched, anchor, loc, def.DOMDOWMode, def.DSTPolicy)
		if !ok {
			return time.Time{}, false
		}
		return next.UTC(), true
	default:
		return time.Time{}, false
	}
}

func (s *Scheduler) computeNextNominalWithCalendarLocked(st *scheduleState, cal *HolidayCalendar, afterUTC time.Time) (time.Time, bool) {
	switch st.def.Kind {
	case KindFixedRate, KindFixedDelay:
		return cal.adjustFixedSlot(afterUTC.Add(st.def.Interval), st.def.Interval, afterUTC, st.loc, st.def.DSTPolicy)
	case KindCron:
		next, ok := cal.nextCronWithCalendar(st.cronSched, afterUTC, st.loc, st.def.DOMDOWMode, st.def.DSTPolicy)
		if !ok {
			return time.Time{}, false
		}
		return next.UTC(), true
	default:
		return time.Time{}, false
	}
}

func (s *Scheduler) enumerateDueSlotsWithCalendarLocked(st *scheduleState, cal *HolidayCalendar, firstNominal, nowUTC time.Time) (slots []time.Time, extraSkipped int64, nextFuture time.Time) {
	maxMaterialized := st.def.MaxCatchUpCount
	if maxMaterialized < 64 {
		maxMaterialized = 64
	}
	if maxMaterialized > 512 {
		maxMaterialized = 512
	}

	cur := firstNominal
	for !cur.IsZero() && !nowUTC.Before(cur) {
		if len(slots) == 0 || !slots[len(slots)-1].Equal(cur) {
			if len(slots) >= maxMaterialized {
				slots = append(slots[1:], cur)
				extraSkipped++
			} else {
				slots = append(slots, cur)
			}
		}
		next, ok := s.computeNextNominalWithCalendarLocked(st, cal, cur)
		if !ok || !next.After(cur) {
			return slots, extraSkipped, time.Time{}
		}
		cur = next
	}
	return slots, extraSkipped, cur
}

func previewWithHolidayCalendar(def Definition, cronSched *CronSchedule, loc *time.Location, cal *HolidayCalendar, nextNominal, from time.Time, count int) []time.Time {
	switch def.Kind {
	case KindOneTimeAt, KindOneTimeDelay:
		if !nextNominal.IsZero() {
			if adj, ok := cal.Adjust(nextNominal, loc, def.DSTPolicy); ok && adj.After(from) {
				return []time.Time{adj.In(loc)}
			}
		}
		return nil
	case KindFixedRate, KindFixedDelay:
		out := make([]time.Time, 0, count)
		cursor := from.UTC()
		base := nextNominal
		if base.IsZero() || !base.After(cursor) {
			base = cursor.Add(def.Interval)
		}
		for len(out) < count {
			adj, ok := cal.adjustFixedSlot(base, def.Interval, cursor, loc, def.DSTPolicy)
			if !ok {
				break
			}
			out = append(out, adj.In(loc))
			cursor = adj
			base = adj.Add(def.Interval)
		}
		return out
	case KindCron:
		if cronSched == nil {
			return nil
		}
		out := make([]time.Time, 0, count)
		cursor := from.UTC()
		for len(out) < count {
			next, ok := cal.nextCronWithCalendar(cronSched, cursor, loc, def.DOMDOWMode, def.DSTPolicy)
			if !ok {
				break
			}
			out = append(out, next.In(loc))
			cursor = next.UTC()
		}
		return out
	default:
		return nil
	}
}

// ============================================================================
// 3. DAG / Dependent Schedule Trigger Chains (OnSuccessTrigger / RegisterDependency)
// ============================================================================

func cleanScheduleRefSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func occurrenceIdempotencyKey(scheduleID string, occ Occurrence) string {
	own := fmt.Sprintf("sched:%s:seq:%d", scheduleID, occ.Sequence)
	if occ.ParentIdempotencyKey != "" {
		return occ.ParentIdempotencyKey + "->" + own
	}
	return own
}

func (s *Scheduler) resolveCanonicalIDLocked(idOrName string) string {
	if st := s.lookupLocked(idOrName); st != nil {
		return st.def.ID
	}
	return strings.TrimSpace(idOrName)
}

// hasDirectedPathLocked reports whether targetID is reachable from startID in adj (parent -> children).
func hasDirectedPathLocked(adj map[string]map[string]struct{}, startID, targetID string) bool {
	if startID == targetID {
		return true
	}
	visited := make(map[string]struct{})
	queue := []string{startID}
	visited[startID] = struct{}{}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for next := range adj[cur] {
			if next == targetID {
				return true
			}
			if _, seen := visited[next]; !seen {
				visited[next] = struct{}{}
				queue = append(queue, next)
			}
		}
	}
	return false
}

func (s *Scheduler) cloneAdjacencyWithoutScheduleLocked(excludeID string) map[string]map[string]struct{} {
	adj := make(map[string]map[string]struct{}, len(s.depChildren)+2)
	for p, children := range s.depChildren {
		if p == excludeID {
			continue
		}
		cp := make(map[string]struct{}, len(children))
		for c := range children {
			if c == excludeID {
				continue
			}
			cp[c] = struct{}{}
		}
		if len(cp) > 0 {
			adj[p] = cp
		}
	}
	// Preserve edges where excludeID had parents declared from OTHER schedules' OnSuccessTrigger
	for id, st := range s.schedulesByID {
		if id == excludeID {
			continue
		}
		for _, childRef := range st.def.OnSuccessTrigger {
			cid := s.resolveCanonicalIDLocked(childRef)
			if adj[id] == nil {
				adj[id] = make(map[string]struct{})
			}
			adj[id][cid] = struct{}{}
		}
		for _, parentRef := range st.def.TriggerAfterSuccessOf {
			pid := s.resolveCanonicalIDLocked(parentRef)
			if adj[pid] == nil {
				adj[pid] = make(map[string]struct{})
			}
			adj[pid][id] = struct{}{}
		}
	}
	return adj
}

func (s *Scheduler) validateCandidateDependenciesLocked(schedID string, afterParents, triggerChildren []string) error {
	adj := s.cloneAdjacencyWithoutScheduleLocked(schedID)

	for _, pRef := range afterParents {
		pID := s.resolveCanonicalIDLocked(pRef)
		if pID == schedID {
			return fmt.Errorf("%w: self-dependency on %q", ErrScheduleDependencyCycle, schedID)
		}
		if hasDirectedPathLocked(adj, schedID, pID) {
			return fmt.Errorf("%w: %s -> %s creates a cycle", ErrScheduleDependencyCycle, pID, schedID)
		}
		if adj[pID] == nil {
			adj[pID] = make(map[string]struct{})
		}
		adj[pID][schedID] = struct{}{}
	}

	for _, cRef := range triggerChildren {
		cID := s.resolveCanonicalIDLocked(cRef)
		if cID == schedID {
			return fmt.Errorf("%w: self-dependency on %q", ErrScheduleDependencyCycle, schedID)
		}
		if hasDirectedPathLocked(adj, cID, schedID) {
			return fmt.Errorf("%w: %s -> %s creates a cycle", ErrScheduleDependencyCycle, schedID, cID)
		}
		if adj[schedID] == nil {
			adj[schedID] = make(map[string]struct{})
		}
		adj[schedID][cID] = struct{}{}
	}

	return nil
}

func (s *Scheduler) addDirectedEdgeLocked(parentID, childID string) {
	if s.depChildren[parentID] == nil {
		s.depChildren[parentID] = make(map[string]struct{})
	}
	s.depChildren[parentID][childID] = struct{}{}

	if s.depParents[childID] == nil {
		s.depParents[childID] = make(map[string]struct{})
	}
	s.depParents[childID][parentID] = struct{}{}
}

func (s *Scheduler) rebuildDependenciesFromSchedulesLocked() error {
	s.depChildren = make(map[string]map[string]struct{})
	s.depParents = make(map[string]map[string]struct{})

	ids := make([]string, 0, len(s.schedulesByID))
	for id := range s.schedulesByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		st := s.schedulesByID[id]
		for _, pRef := range st.def.TriggerAfterSuccessOf {
			pID := s.resolveCanonicalIDLocked(pRef)
			if pID == id || hasDirectedPathLocked(s.depChildren, id, pID) {
				return fmt.Errorf("%w: %s -> %s", ErrScheduleDependencyCycle, pID, id)
			}
			s.addDirectedEdgeLocked(pID, id)
		}
		for _, cRef := range st.def.OnSuccessTrigger {
			cID := s.resolveCanonicalIDLocked(cRef)
			if cID == id || hasDirectedPathLocked(s.depChildren, cID, id) {
				return fmt.Errorf("%w: %s -> %s", ErrScheduleDependencyCycle, id, cID)
			}
			s.addDirectedEdgeLocked(id, cID)
		}
	}
	return nil
}

func (s *Scheduler) applyScheduleDependenciesLocked(schedID string, _, _ []string) {
	_ = s.rebuildDependenciesFromSchedulesLocked()
}

func (s *Scheduler) removeScheduleDependenciesLocked(schedID string) {
	for cID := range s.depChildren[schedID] {
		delete(s.depParents[cID], schedID)
	}
	delete(s.depChildren, schedID)

	for pID := range s.depParents[schedID] {
		delete(s.depChildren[pID], schedID)
	}
	delete(s.depParents, schedID)
	_ = s.rebuildDependenciesFromSchedulesLocked()
}

// RegisterDependency adds a directed completion trigger edge parentID -> childID so that
// whenever parentID completes an occurrence with [AttemptSucceeded], childID automatically
// fires a [TriggerDependencyChain] occurrence carrying parentID's IdempotencyKey lineage.
// Returns [ErrScheduleDependencyCycle] if adding the edge would introduce a cycle.
func (s *Scheduler) RegisterDependency(parentID, childID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.state == "stopping" || s.state == "stopped" {
		return ErrSchedulerClosed
	}

	parentSt := s.lookupLocked(parentID)
	if parentSt == nil {
		return fmt.Errorf("%w: parent schedule %q", ErrScheduleNotFound, parentID)
	}
	childSt := s.lookupLocked(childID)
	if childSt == nil {
		return fmt.Errorf("%w: child schedule %q", ErrScheduleNotFound, childID)
	}

	pID := parentSt.def.ID
	cID := childSt.def.ID
	if pID == cID {
		return fmt.Errorf("%w: self-dependency on %q", ErrScheduleDependencyCycle, pID)
	}
	if hasDirectedPathLocked(s.depChildren, cID, pID) {
		return fmt.Errorf("%w: %s -> %s creates a cycle", ErrScheduleDependencyCycle, pID, cID)
	}

	s.addDirectedEdgeLocked(pID, cID)
	// Record declaratively on childSt.def.TriggerAfterSuccessOf for durable snapshot persistence
	alreadyListed := false
	for _, existing := range childSt.def.TriggerAfterSuccessOf {
		if s.resolveCanonicalIDLocked(existing) == pID {
			alreadyListed = true
			break
		}
	}
	if !alreadyListed {
		childSt.def.TriggerAfterSuccessOf = append(childSt.def.TriggerAfterSuccessOf, pID)
		if err := s.persistScheduleUpsertLocked(childSt, s.clock.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) enqueueDependentChildrenLocked(parentID string, parentOcc Occurrence, nowUTC time.Time, async bool) []readyQueueItem {
	if s.state == "stopping" || s.state == "stopped" {
		return nil
	}
	childSet := s.depChildren[parentID]
	if len(childSet) == 0 {
		return nil
	}

	childKeys := make([]string, 0, len(childSet))
	for k := range childSet {
		childKeys = append(childKeys, k)
	}
	sort.Strings(childKeys)

	parentIdemKey := occurrenceIdempotencyKey(parentID, parentOcc)
	seenChildStates := make(map[*scheduleState]struct{}, len(childKeys))
	var toLaunch []readyQueueItem

	for _, ck := range childKeys {
		childSt := s.lookupLocked(ck)
		if childSt == nil || childSt.removed || childSt.def.Paused || childSt.status == StatusPaused {
			continue
		}
		if _, dup := seenChildStates[childSt]; dup {
			continue
		}
		seenChildStates[childSt] = struct{}{}

		if !s.hasExecutorForLocked(childSt) {
			childSt.status = StatusUnregisteredHandler
			childSt.unregisteredHandlerHits++
			s.totalUnregisteredHits.Add(1)
			childSt.lastError = ErrUnregisteredHandler.Error()
			_ = s.persistScheduleUpsertLocked(childSt, nowUTC)
			continue
		}
		if childSt.status == StatusUnregisteredHandler || childSt.status == StatusCompleted {
			childSt.status = StatusActive
		}

		occ := s.newOccurrenceLocked(childSt, nowUTC, nowUTC, TriggerDependencyChain, 1, nowUTC)
		occ.ParentScheduleID = parentID
		occ.ParentOccurrenceID = parentOcc.ID
		occ.ParentIdempotencyKey = parentIdemKey

		_, items := s.admitOccurrenceLocked(childSt, occ, nowUTC, false, async)
		toLaunch = append(toLaunch, items...)
	}

	return toLaunch
}
