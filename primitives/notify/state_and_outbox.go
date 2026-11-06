package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// IdempotencyStatus represents the state of an idempotency key reservation.
type IdempotencyStatus string

const (
	IdempotencyReserved         IdempotencyStatus = "reserved"
	IdempotencyAlreadyCompleted IdempotencyStatus = "already_completed"
	IdempotencyInFlight         IdempotencyStatus = "in_flight"
	IdempotencyUncertainPrior   IdempotencyStatus = "uncertain_prior"
)

// IdempotencyRecord captures the stored state of an idempotency key.
type IdempotencyRecord struct {
	ScopedKey         string        `json:"scoped_key"`
	Status            OutcomeStatus `json:"status"`
	AttemptID         string        `json:"attempt_id,omitempty"`
	ProviderMessageID string        `json:"provider_message_id,omitempty"`
	InFlight          bool          `json:"in_flight"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at"`
	ExpiresAt         time.Time     `json:"expires_at"`
}

// IdempotencyStore coordinates atomic reservation, completion, and lookup of scoped
// idempotency keys. MemoryIdempotencyStore provides process-local guarantees; applications
// requiring cross-process deduplication may supply an external implementation.
type IdempotencyStore interface {
	Check(ctx context.Context, scopedKey string, now time.Time) (IdempotencyRecord, bool, error)
	Reserve(ctx context.Context, scopedKey string, now time.Time, ttl time.Duration, forceRetryUncertain bool) (IdempotencyStatus, IdempotencyRecord, error)
	Commit(ctx context.Context, scopedKey string, outcome OutcomeStatus, attemptID, providerMsgID string, now time.Time, ttl time.Duration) error
	Release(ctx context.Context, scopedKey string) error
}

// BuildIdempotencyKey constructs a collision-free scoped key from tenant, recipient, channel,
// and caller idempotency key.
func BuildIdempotencyKey(tenantID, recipientID, channel, idempotencyKey string) string {
	return strings.TrimSpace(tenantID) + "\x00" +
		strings.TrimSpace(recipientID) + "\x00" +
		strings.ToLower(strings.TrimSpace(channel)) + "\x00" +
		strings.TrimSpace(idempotencyKey)
}

// MemoryIdempotencyStore is a bounded, thread-safe, process-local IdempotencyStore.
type MemoryIdempotencyStore struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]IdempotencyRecord
	order      []string
}

// NewMemoryIdempotencyStore creates a bounded process-local idempotency store.
func NewMemoryIdempotencyStore(maxEntries int) *MemoryIdempotencyStore {
	if maxEntries <= 0 {
		maxEntries = 10000
	}
	return &MemoryIdempotencyStore{
		maxEntries: maxEntries,
		entries:    make(map[string]IdempotencyRecord),
	}
}

func (s *MemoryIdempotencyStore) evictIfNeededLocked(now time.Time) {
	if len(s.entries) < s.maxEntries {
		return
	}
	// First pass: remove expired non-in-flight entries
	writeIdx := 0
	for _, k := range s.order {
		rec, ok := s.entries[k]
		if !ok {
			continue
		}
		if !rec.InFlight && !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
			delete(s.entries, k)
			continue
		}
		s.order[writeIdx] = k
		writeIdx++
	}
	s.order = s.order[:writeIdx]

	// Second pass: evict oldest completed entry if still at capacity
	for len(s.entries) >= s.maxEntries && len(s.order) > 0 {
		oldest := s.order[0]
		s.order = s.order[1:]
		if rec, ok := s.entries[oldest]; ok && !rec.InFlight {
			delete(s.entries, oldest)
		}
	}
}

// Check inspects an idempotency key without mutating state (used during Plan).
func (s *MemoryIdempotencyStore) Check(ctx context.Context, scopedKey string, now time.Time) (IdempotencyRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return IdempotencyRecord{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.entries[scopedKey]
	if !ok {
		return IdempotencyRecord{}, false, nil
	}
	if !rec.InFlight && !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		delete(s.entries, scopedKey)
		return IdempotencyRecord{}, false, nil
	}
	return rec, true, nil
}

// Reserve atomically claims scopedKey for an active dispatch attempt.
func (s *MemoryIdempotencyStore) Reserve(ctx context.Context, scopedKey string, now time.Time, ttl time.Duration, forceRetryUncertain bool) (IdempotencyStatus, IdempotencyRecord, error) {
	if err := ctx.Err(); err != nil {
		return "", IdempotencyRecord{}, err
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec, ok := s.entries[scopedKey]; ok {
		if !rec.InFlight && !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
			delete(s.entries, scopedKey)
		} else {
			if rec.InFlight {
				return IdempotencyInFlight, rec, nil
			}
			if rec.Status == OutcomeAccepted || rec.Status == OutcomeConfirmed {
				return IdempotencyAlreadyCompleted, rec, nil
			}
			if rec.Status == OutcomeUncertain && !forceRetryUncertain {
				return IdempotencyUncertainPrior, rec, nil
			}
		}
	}

	s.evictIfNeededLocked(now)
	rec := IdempotencyRecord{
		ScopedKey: scopedKey,
		InFlight:  true,
		CreatedAt: now,
		UpdatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	if _, existed := s.entries[scopedKey]; !existed {
		s.order = append(s.order, scopedKey)
	}
	s.entries[scopedKey] = rec
	return IdempotencyReserved, rec, nil
}

// Commit finalizes a reserved idempotency key with its terminal or uncertain outcome.
func (s *MemoryIdempotencyStore) Commit(_ context.Context, scopedKey string, outcome OutcomeStatus, attemptID, providerMsgID string, now time.Time, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.entries[scopedKey]
	if !ok {
		rec = IdempotencyRecord{
			ScopedKey: scopedKey,
			CreatedAt: now,
		}
		s.order = append(s.order, scopedKey)
	}
	rec.InFlight = false
	rec.Status = outcome
	rec.AttemptID = attemptID
	rec.ProviderMessageID = providerMsgID
	rec.UpdatedAt = now
	rec.ExpiresAt = now.Add(ttl)
	s.entries[scopedKey] = rec
	return nil
}

// Release removes an in-flight reservation when a notification is rejected before handoff
// or fails transiently/permanently so a subsequent caller Retry with the same key can proceed.
func (s *MemoryIdempotencyStore) Release(_ context.Context, scopedKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, scopedKey)
	return nil
}

// FrequencyCapStore tracks sliding-window delivery counts and burst coalescing windows.
// MemoryFrequencyCapStore provides process-local enforcement.
type FrequencyCapStore interface {
	CheckFrequencyCap(ctx context.Context, scopedKey string, policy FrequencyCapPolicy, now time.Time, recordIfAllowed bool) (allowed bool, nextEligibleAt *time.Time, err error)
	CheckCoalesce(ctx context.Context, scopedKey string, window time.Duration, now time.Time, recordIfAllowed bool) (coalesced bool, err error)
}

// MemoryFrequencyCapStore is a bounded, thread-safe, process-local FrequencyCapStore.
type MemoryFrequencyCapStore struct {
	mu         sync.Mutex
	maxKeys    int
	timestamps map[string][]time.Time
	coalesce   map[string]time.Time
}

// NewMemoryFrequencyCapStore creates a bounded process-local frequency cap and coalescing store.
func NewMemoryFrequencyCapStore(maxKeys int) *MemoryFrequencyCapStore {
	if maxKeys <= 0 {
		maxKeys = 10000
	}
	return &MemoryFrequencyCapStore{
		maxKeys:    maxKeys,
		timestamps: make(map[string][]time.Time),
		coalesce:   make(map[string]time.Time),
	}
}

// BuildFrequencyCapKey constructs a scoped key for frequency-cap tracking.
func BuildFrequencyCapKey(tenantID, recipientID, channel, category string, policy FrequencyCapPolicy) string {
	ch := "*"
	if policy.PerChannel {
		ch = strings.ToLower(strings.TrimSpace(channel))
	}
	cat := "*"
	if policy.PerCategory {
		cat = strings.ToLower(strings.TrimSpace(category))
	}
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(recipientID) + "\x00" + ch + "\x00" + cat
}

// BuildCoalesceKey constructs a scoped key for burst coalescing.
func BuildCoalesceKey(tenantID, recipientID, channel, coalesceKey string) string {
	return strings.TrimSpace(tenantID) + "\x00" +
		strings.TrimSpace(recipientID) + "\x00" +
		strings.ToLower(strings.TrimSpace(channel)) + "\x00" +
		strings.TrimSpace(coalesceKey)
}

// CheckFrequencyCap evaluates policy for scopedKey at timestamp now, recording the delivery
// timestamp when allowed and recordIfAllowed is true.
func (s *MemoryFrequencyCapStore) CheckFrequencyCap(ctx context.Context, scopedKey string, policy FrequencyCapPolicy, now time.Time, recordIfAllowed bool) (bool, *time.Time, error) {
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}
	if policy.MaxDeliveries <= 0 || policy.Window <= 0 {
		return true, nil, nil
	}
	cutoff := now.Add(-policy.Window)

	s.mu.Lock()
	defer s.mu.Unlock()

	history := s.timestamps[scopedKey]
	validIdx := 0
	for _, ts := range history {
		if ts.After(cutoff) {
			history[validIdx] = ts
			validIdx++
		}
	}
	history = history[:validIdx]

	if len(history) >= policy.MaxDeliveries {
		s.timestamps[scopedKey] = history
		oldestInWindow := history[0]
		next := oldestInWindow.Add(policy.Window).UTC()
		return false, &next, nil
	}

	if recordIfAllowed {
		if len(s.timestamps) >= s.maxKeys && len(history) == 0 {
			for k := range s.timestamps {
				delete(s.timestamps, k)
				break
			}
		}
		history = append(history, now)
	}
	if len(history) > 0 {
		s.timestamps[scopedKey] = history
	} else {
		delete(s.timestamps, scopedKey)
	}
	return true, nil, nil
}

// CheckCoalesce checks whether a burst notification with scopedKey was already sent within window.
func (s *MemoryFrequencyCapStore) CheckCoalesce(ctx context.Context, scopedKey string, window time.Duration, now time.Time, recordIfAllowed bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if window <= 0 || strings.TrimSpace(scopedKey) == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if exp, ok := s.coalesce[scopedKey]; ok {
		if now.Before(exp) {
			return true, nil
		}
		delete(s.coalesce, scopedKey)
	}
	if recordIfAllowed {
		if len(s.coalesce) >= s.maxKeys {
			for k, exp := range s.coalesce {
				if !now.Before(exp) {
					delete(s.coalesce, k)
				}
				break
			}
		}
		s.coalesce[scopedKey] = now.Add(window)
	}
	return false, nil
}

// OutboxSchemaVersion is the current serialization schema version for OutboxRecord.
const OutboxSchemaVersion = 1

// OutboxState distinguishes planned, accepted, persisted, attempted, and completed/uncertain
// durable handoff states.
type OutboxState string

const (
	OutboxStatePlanned    OutboxState = "planned"
	OutboxStateAccepted   OutboxState = "accepted"
	OutboxStatePersisted  OutboxState = "persisted"
	OutboxStateAttempted  OutboxState = "attempted"
	OutboxStateCompleted  OutboxState = "completed"
	OutboxStateSuppressed OutboxState = "suppressed"
	OutboxStateDeferred   OutboxState = "deferred"
	OutboxStateFailed     OutboxState = "failed"
	OutboxStateUncertain  OutboxState = "uncertain"
)

// OutboxRecord represents a serializable notification handoff record for application outbox patterns.
type OutboxRecord struct {
	SchemaVersion   int             `json:"schema_version"`
	OutboxID        string          `json:"outbox_id"`
	TenantID        string          `json:"tenant_id,omitempty"`
	CorrelationID   string          `json:"correlation_id,omitempty"`
	State           OutboxState     `json:"state"`
	Request         Request         `json:"request"`
	Report          *DispatchReport `json:"report,omitempty"`
	Attempts        int             `json:"attempts"`
	LastError       string          `json:"last_error,omitempty"`
	StagedAt        time.Time       `json:"staged_at"`
	LastAttemptedAt *time.Time      `json:"last_attempted_at,omitempty"`
	CompletedAt     *time.Time      `json:"completed_at,omitempty"`
}

// Clone returns a deep copy of OutboxRecord.
func (r OutboxRecord) Clone() OutboxRecord {
	cp := r
	cp.Request = r.Request.Clone()
	if r.LastAttemptedAt != nil {
		t := *r.LastAttemptedAt
		cp.LastAttemptedAt = &t
	}
	if r.CompletedAt != nil {
		t := *r.CompletedAt
		cp.CompletedAt = &t
	}
	return cp
}

// MarshalOutboxRecord serializes an OutboxRecord as versioned JSON.
func MarshalOutboxRecord(rec OutboxRecord) ([]byte, error) {
	if rec.SchemaVersion == 0 {
		rec.SchemaVersion = OutboxSchemaVersion
	}
	return json.Marshal(rec)
}

// UnmarshalOutboxRecord deserializes and validates a versioned JSON OutboxRecord.
func UnmarshalOutboxRecord(data []byte) (OutboxRecord, error) {
	var rec OutboxRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return OutboxRecord{}, fmt.Errorf("notify: unmarshal outbox record: %w", err)
	}
	if rec.SchemaVersion != OutboxSchemaVersion {
		return OutboxRecord{}, fmt.Errorf("notify: unsupported outbox schema version %d (want %d)", rec.SchemaVersion, OutboxSchemaVersion)
	}
	if strings.TrimSpace(rec.OutboxID) == "" {
		return OutboxRecord{}, errors.New("notify: outbox record missing outbox_id")
	}
	return rec, nil
}

// OutboxStore defines the application-composable handoff boundary for asynchronous or
// transactional outbox persistence.
type OutboxStore interface {
	Stage(ctx context.Context, rec OutboxRecord) error
	ClaimPending(ctx context.Context, limit int, now time.Time) ([]OutboxRecord, error)
	MarkAttempted(ctx context.Context, outboxID string, now time.Time) error
	Complete(ctx context.Context, outboxID string, state OutboxState, report *DispatchReport, lastErr string, now time.Time) error
	RecoverStaleAttempted(ctx context.Context, olderThan time.Time, now time.Time) (int, error)
	Get(ctx context.Context, outboxID string) (OutboxRecord, error)
}

// MemoryOutboxStore is a thread-safe reference OutboxStore implementation for testing and
// in-process composition.
type MemoryOutboxStore struct {
	mu      sync.RWMutex
	records map[string]OutboxRecord
	order   []string
}

// NewMemoryOutboxStore creates a new in-memory OutboxStore.
func NewMemoryOutboxStore() *MemoryOutboxStore {
	return &MemoryOutboxStore{
		records: make(map[string]OutboxRecord),
	}
}

// Stage persists a new OutboxRecord in OutboxStatePersisted.
func (s *MemoryOutboxStore) Stage(ctx context.Context, rec OutboxRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(rec.OutboxID) == "" {
		return errors.New("notify: outbox_id is required")
	}
	if rec.SchemaVersion == 0 {
		rec.SchemaVersion = OutboxSchemaVersion
	}
	if rec.State == "" || rec.State == OutboxStatePlanned || rec.State == OutboxStateAccepted {
		rec.State = OutboxStatePersisted
	}
	if rec.StagedAt.IsZero() {
		rec.StagedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.records[rec.OutboxID]; !exists {
		s.order = append(s.order, rec.OutboxID)
	}
	s.records[rec.OutboxID] = rec.Clone()
	return nil
}

// ClaimPending returns up to limit records in OutboxStatePersisted.
func (s *MemoryOutboxStore) ClaimPending(ctx context.Context, limit int, _ time.Time) ([]OutboxRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 32
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []OutboxRecord
	for _, id := range s.order {
		rec, ok := s.records[id]
		if !ok || rec.State != OutboxStatePersisted {
			continue
		}
		out = append(out, rec.Clone())
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// MarkAttempted transitions an OutboxRecord to OutboxStateAttempted immediately before
// handler execution so a crash mid-flight can be detected on recovery.
func (s *MemoryOutboxStore) MarkAttempted(ctx context.Context, outboxID string, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[outboxID]
	if !ok {
		return ErrNotFound
	}
	rec.State = OutboxStateAttempted
	rec.Attempts++
	t := now.UTC()
	rec.LastAttemptedAt = &t
	s.records[outboxID] = rec
	return nil
}

// Complete updates an OutboxRecord with its terminal or uncertain state and DispatchReport.
func (s *MemoryOutboxStore) Complete(ctx context.Context, outboxID string, state OutboxState, report *DispatchReport, lastErr string, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[outboxID]
	if !ok {
		return ErrNotFound
	}
	rec.State = state
	rec.Report = report
	rec.LastError = lastErr
	t := now.UTC()
	rec.CompletedAt = &t
	s.records[outboxID] = rec
	return nil
}

// RecoverStaleAttempted transitions any record stuck in OutboxStateAttempted since before
// olderThan into OutboxStateUncertain so crash recovery never blindly re-sends a notification
// that may have already been delivered before the crash.
func (s *MemoryOutboxStore) RecoverStaleAttempted(ctx context.Context, olderThan time.Time, now time.Time) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	recovered := 0
	for id, rec := range s.records {
		if rec.State == OutboxStateAttempted && rec.LastAttemptedAt != nil && !rec.LastAttemptedAt.After(olderThan) {
			rec.State = OutboxStateUncertain
			rec.LastError = "recovered stale attempted record after crash/restart; delivery outcome is uncertain"
			t := now.UTC()
			rec.CompletedAt = &t
			s.records[id] = rec
			recovered++
		}
	}
	return recovered, nil
}

// Get retrieves an OutboxRecord by ID.
func (s *MemoryOutboxStore) Get(ctx context.Context, outboxID string) (OutboxRecord, error) {
	if err := ctx.Err(); err != nil {
		return OutboxRecord{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[outboxID]
	if !ok {
		return OutboxRecord{}, ErrNotFound
	}
	return rec.Clone(), nil
}
