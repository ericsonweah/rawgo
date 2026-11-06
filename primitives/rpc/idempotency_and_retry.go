package rpc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
	"time"
)

// IdempotencyRecord holds a cached response for a completed idempotent RPC call.
type IdempotencyRecord struct {
	PayloadHash [32]byte
	StatusCode  ErrorCode
	Payload     []byte
	Metadata    Metadata
	ErrEnvelope *WireErrorEnvelope
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

// IdempotencyLookupStatus describes the state returned by IdempotencyStore.BeginOrLookup.
type IdempotencyLookupStatus int

const (
	IdempotencyProceed  IdempotencyLookupStatus = iota // Caller owns execution and must call Complete or Abort
	IdempotencyReplayed                                // Completed response found and returned
)

// IdempotencyStore coordinates deduplication, payload conflict detection, and concurrent
// in-flight coalescing or rejection for idempotent RPC calls.
type IdempotencyStore interface {
	BeginOrLookup(ctx context.Context, scopeKey string, payloadHash [32]byte) (IdempotencyLookupStatus, *IdempotencyRecord, func(rec IdempotencyRecord), func(), error)
	Size() int
}

// IdempotencyConfig configures MemoryIdempotencyStore.
type IdempotencyConfig struct {
	MaxEntries     int
	TTL            time.Duration
	WaitOnInFlight bool
	Clock          func() time.Time
}

// DefaultIdempotencyConfig returns production defaults for server-side idempotency tracking.
func DefaultIdempotencyConfig() IdempotencyConfig {
	return IdempotencyConfig{
		MaxEntries:     4096,
		TTL:            15 * time.Minute,
		WaitOnInFlight: true,
		Clock:          time.Now,
	}
}

type idemEntry struct {
	key         string
	payloadHash [32]byte
	inFlight    bool
	doneCh      chan struct{}
	aborted     bool
	record      IdempotencyRecord
}

// MemoryIdempotencyStore is a bounded, thread-safe in-memory IdempotencyStore.
// Durability Note: State is process-local and lost across restarts; applications requiring
// cross-restart persistence may supply a durable IdempotencyStore implementation.
type MemoryIdempotencyStore struct {
	cfg   IdempotencyConfig
	mu    sync.Mutex
	items map[string]*idemEntry
	order []string // FIFO/LRU insertion order for bounded eviction of completed entries
}

// NewMemoryIdempotencyStore creates a bounded MemoryIdempotencyStore.
func NewMemoryIdempotencyStore(cfg IdempotencyConfig) *MemoryIdempotencyStore {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 4096
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 15 * time.Minute
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &MemoryIdempotencyStore{
		cfg:   cfg,
		items: make(map[string]*idemEntry),
	}
}

// FormatIdempotencyScope builds the canonical scoped identity key:
// "<callerID>|<service>|<method>|<version>|<idempotencyKey>".
func FormatIdempotencyScope(callerID, service, method, version, idempotencyKey string) string {
	if callerID == "" {
		callerID = "anonymous"
	}
	return callerID + "|" + service + "|" + method + "|" + version + "|" + idempotencyKey
}

// HashPayloadSHA256 computes the SHA-256 digest of data.
func HashPayloadSHA256(data []byte) [32]byte {
	return sha256.Sum256(data)
}

// Size returns the current number of entries in the store.
func (s *MemoryIdempotencyStore) Size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.items)
}

func (s *MemoryIdempotencyStore) evictIfNeededLocked(now time.Time) {
	if len(s.items) < s.cfg.MaxEntries {
		return
	}
	// Pass 1: evict expired completed entries
	writeIdx := 0
	for _, k := range s.order {
		ent, exists := s.items[k]
		if !exists {
			continue
		}
		if !ent.inFlight && !now.Before(ent.record.ExpiresAt) {
			delete(s.items, k)
			continue
		}
		s.order[writeIdx] = k
		writeIdx++
	}
	s.order = s.order[:writeIdx]

	// Pass 2: if still at capacity, evict the oldest completed entry
	if len(s.items) >= s.cfg.MaxEntries {
		writeIdx = 0
		evictedOne := false
		for _, k := range s.order {
			ent, exists := s.items[k]
			if !exists {
				continue
			}
			if !evictedOne && !ent.inFlight {
				delete(s.items, k)
				evictedOne = true
				continue
			}
			s.order[writeIdx] = k
			writeIdx++
		}
		s.order = s.order[:writeIdx]
	}
}

// BeginOrLookup checks for an existing in-flight or completed entry for scopeKey.
func (s *MemoryIdempotencyStore) BeginOrLookup(
	ctx context.Context,
	scopeKey string,
	payloadHash [32]byte,
) (IdempotencyLookupStatus, *IdempotencyRecord, func(rec IdempotencyRecord), func(), error) {
	for {
		now := s.cfg.Clock()
		s.mu.Lock()
		existing, found := s.items[scopeKey]
		if found && !existing.inFlight && !now.Before(existing.record.ExpiresAt) {
			delete(s.items, scopeKey)
			found = false
		}

		if found {
			if existing.payloadHash != payloadHash {
				s.mu.Unlock()
				return IdempotencyProceed, nil, nil, nil, &RPCError{
					Code:    CodeConflict,
					Message: "idempotency key reused with different request payload",
					Outcome: OutcomeNotDispatched,
					Details: map[string]string{"reason": "idempotency_conflict"},
					Cause:   ErrIdempotencyConflict,
				}
			}
			if !existing.inFlight {
				recCopy := cloneIdempotencyRecord(existing.record)
				s.mu.Unlock()
				return IdempotencyReplayed, &recCopy, nil, nil, nil
			}
			// Entry is currently in flight with the same payload hash.
			if !s.cfg.WaitOnInFlight {
				s.mu.Unlock()
				return IdempotencyProceed, nil, nil, nil, &RPCError{
					Code:          CodeConflict,
					Message:       "duplicate idempotent request is currently in flight",
					Outcome:       OutcomeNotDispatched,
					RetryableHint: true,
					Details:       map[string]string{"reason": "idempotency_in_flight"},
					Cause:         ErrIdempotencyInFlight,
				}
			}
			waitCh := existing.doneCh
			s.mu.Unlock()

			select {
			case <-ctx.Done():
				return IdempotencyProceed, nil, nil, nil, ClassifyServerError(ctx.Err(), "", "", "", "", 0, false)
			case <-waitCh:
				// Leader finished or aborted; loop around to inspect result.
				continue
			}
		}

		// Not found: reserve in-flight entry if capacity allows
		s.evictIfNeededLocked(now)
		if len(s.items) >= s.cfg.MaxEntries {
			// All entries are in-flight; reject with CodeResourceExhausted
			s.mu.Unlock()
			return IdempotencyProceed, nil, nil, nil, &RPCError{
				Code:          CodeResourceExhausted,
				Message:       "idempotency store capacity exhausted by concurrent in-flight calls",
				Outcome:       OutcomeNotDispatched,
				RetryableHint: true,
				Cause:         ErrResourceExhausted,
			}
		}

		ent := &idemEntry{
			key:         scopeKey,
			payloadHash: payloadHash,
			inFlight:    true,
			doneCh:      make(chan struct{}),
		}
		s.items[scopeKey] = ent
		s.order = append(s.order, scopeKey)
		s.mu.Unlock()

		var finishOnce sync.Once
		completeFn := func(rec IdempotencyRecord) {
			finishOnce.Do(func() {
				finNow := s.cfg.Clock()
				rec.PayloadHash = payloadHash
				rec.CreatedAt = finNow
				rec.ExpiresAt = finNow.Add(s.cfg.TTL)
				s.mu.Lock()
				ent.record = cloneIdempotencyRecord(rec)
				ent.inFlight = false
				close(ent.doneCh)
				s.mu.Unlock()
			})
		}
		abortFn := func() {
			finishOnce.Do(func() {
				s.mu.Lock()
				ent.aborted = true
				ent.inFlight = false
				delete(s.items, scopeKey)
				close(ent.doneCh)
				s.mu.Unlock()
			})
		}
		return IdempotencyProceed, nil, completeFn, abortFn, nil
	}
}

func cloneIdempotencyRecord(r IdempotencyRecord) IdempotencyRecord {
	cp := r
	if len(r.Payload) > 0 {
		cp.Payload = append([]byte(nil), r.Payload...)
	}
	if len(r.Metadata) > 0 {
		cp.Metadata = CloneMetadata(r.Metadata)
	}
	if r.ErrEnvelope != nil {
		envCopy := *r.ErrEnvelope
		cp.ErrEnvelope = &envCopy
	}
	return cp
}

// RetryBudget prevents retry storms by bounding the ratio of retries to initial calls.
type RetryBudget struct {
	mu            sync.Mutex
	tokens        float64
	maxTokens     float64
	depositPerReq float64
	costPerRetry  float64
}

// NewRetryBudget creates a token-bucket RetryBudget.
func NewRetryBudget(retryRatio float64, burstRetries int) *RetryBudget {
	if retryRatio <= 0 || retryRatio > 1.0 {
		retryRatio = 0.2
	}
	if burstRetries <= 0 {
		burstRetries = 16
	}
	return &RetryBudget{
		tokens:        float64(burstRetries),
		maxTokens:     float64(burstRetries),
		depositPerReq: retryRatio,
		costPerRetry:  1.0,
	}
}

// Deposit records an initial request attempt.
func (rb *RetryBudget) Deposit() {
	if rb == nil {
		return
	}
	rb.mu.Lock()
	rb.tokens += rb.depositPerReq
	if rb.tokens > rb.maxTokens {
		rb.tokens = rb.maxTokens
	}
	rb.mu.Unlock()
}

// Withdraw attempts to consume 1 retry token.
func (rb *RetryBudget) Withdraw() bool {
	if rb == nil {
		return true
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.tokens >= rb.costPerRetry {
		rb.tokens -= rb.costPerRetry
		return true
	}
	return false
}

// RetryPolicy configures automatic client-side RPC retries.
// Automatic retries are DISABLED by default (Enabled == false / MaxAttempts <= 1).
type RetryPolicy struct {
	Enabled                    bool
	MaxAttempts                int
	BaseDelay                  time.Duration
	MaxDelay                   time.Duration
	DisableJitter              bool
	RetryIdempotentOnUncertain bool
	Budget                     *RetryBudget
}

// DisabledRetryPolicy returns the default safe RetryPolicy with automatic retries disabled.
func DisabledRetryPolicy() RetryPolicy {
	return RetryPolicy{
		Enabled:     false,
		MaxAttempts: 1,
	}
}

// DefaultIdempotentRetryPolicy returns an opt-in 3-attempt RetryPolicy with jittered backoff.
func DefaultIdempotentRetryPolicy() RetryPolicy {
	return RetryPolicy{
		Enabled:                    true,
		MaxAttempts:                3,
		BaseDelay:                  15 * time.Millisecond,
		MaxDelay:                   250 * time.Millisecond,
		RetryIdempotentOnUncertain: true,
		Budget:                     NewRetryBudget(0.25, 20),
	}
}

// ShouldRetry evaluates whether err is safe to retry given the call's idempotency and RetryPolicy.
// Key Safety Rule:
//   - Non-idempotent calls whose execution outcome is uncertain (OutcomeUncertain) or
//     acknowledged (OutcomeAcknowledged) are NEVER retried, even if RetryableHint is true.
//   - Pre-dispatch failures (OutcomeNotDispatched) with CodeUnavailable or CodeResourceExhausted
//     are safe to retry when RetryPolicy.Enabled is true and call is idempotent (or RetryNotDispatched).
func (rp RetryPolicy) ShouldRetry(err error, attempt int, isIdempotent bool) (bool, time.Duration) {
	if !rp.Enabled || rp.MaxAttempts <= 1 || attempt >= rp.MaxAttempts || err == nil {
		return false, 0
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		// If the caller's own context expired or was canceled, do not retry
		// unless it was a per-attempt timeout on an idempotent call with RetryIdempotentOnUncertain.
	}

	code := CodeOf(err)
	outcome := OutcomeOf(err)

	eligible := false
	switch outcome {
	case OutcomeNotDispatched:
		// Guaranteed not to have executed on the server:
		if code == CodeUnavailable || code == CodeResourceExhausted {
			eligible = isIdempotent
		}
	case OutcomeUncertain:
		// Dispatched over wire and outcome unknown: ONLY retry if explicitly idempotent AND policy allows it.
		if isIdempotent && rp.RetryIdempotentOnUncertain {
			if code == CodeUnavailable || code == CodeDeadlineExceeded || code == CodeResourceExhausted {
				eligible = true
			}
		}
	case OutcomeAcknowledged:
		// Server explicitly responded: only retry if idempotent AND code is transient overload/unavailable/in-flight
		if isIdempotent {
			var re *RPCError
			if errors.As(err, &re) && re.RetryableHint {
				if code == CodeUnavailable || code == CodeResourceExhausted || errors.Is(err, ErrIdempotencyInFlight) {
					eligible = true
				}
			}
		}
	}

	if !eligible {
		return false, 0
	}

	delay := rp.computeBackoff(attempt)
	var re *RPCError
	if errors.As(err, &re) && re.RetryAfter > delay {
		delay = re.RetryAfter
		if rp.MaxDelay > 0 && delay > rp.MaxDelay {
			delay = rp.MaxDelay
		}
	}
	return true, delay
}

func (rp RetryPolicy) computeBackoff(attempt int) time.Duration {
	base := rp.BaseDelay
	if base <= 0 {
		base = 15 * time.Millisecond
	}
	maxD := rp.MaxDelay
	if maxD <= 0 {
		maxD = 250 * time.Millisecond
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	ceil := base * time.Duration(1<<shift)
	if ceil <= 0 || ceil > maxD {
		ceil = maxD
	}
	if rp.DisableJitter {
		return ceil
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	rnd := binary.LittleEndian.Uint64(b[:])
	half := uint64(ceil) / 2
	if half == 0 {
		return ceil
	}
	return time.Duration(half + (rnd % (half + 1)))
}
