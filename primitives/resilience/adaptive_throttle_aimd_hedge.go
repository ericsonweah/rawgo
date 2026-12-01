package resilience

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ErrAdaptiveThrottled indicates that a call was locally shed by a Google SRE Chapter 21
// client-side AdaptiveThrottle prior to transmitting any bytes downstream.
var ErrAdaptiveThrottled = errors.New("resilience: client-side adaptive throttle rejected call")

// ============================================================================
// 1. Google SRE Chapter 21 Client-Side AdaptiveThrottle
// ============================================================================

// AdaptiveThrottleConfig configures a Google SRE Chapter 21 client-side AdaptiveThrottle.
//
// Rejection probability over the sliding window:
//
//	P_reject = max(0, (requests - K * accepts) / (requests + 1))
//
// where K is Multiplier (default 2.0) and throttling activates once window requests
// reach MinRequests.
type AdaptiveThrottleConfig struct {
	// Name identifies this throttle in snapshots and hooks.
	Name string
	// Multiplier is the acceptance multiplier K (defaults to 2.0 when 0; must be >= 1.0).
	Multiplier float64
	// MinRequests is the minimum number of requests in the active sliding window before
	// probabilistic rejection activates (defaults to 10 when 0).
	MinRequests uint64
	// Window is the total sliding window duration (defaults to 120s when 0).
	Window time.Duration
	// BucketCount is the number of ring-buffer buckets across Window (defaults to 120 when 0, i.e. 120 x 1s).
	BucketCount int
	// IsAccept optionally classifies whether a completed callback error still counts as a
	// backend-accepted request (e.g., an application-level 404). When nil, err == nil counts
	// as an accept, caller context.Canceled is neutral, and all other errors count as rejects.
	IsAccept func(err error) bool
	// PanicPolicy controls whether panics inside Execute re-panic (PanicRePanic, default)
	// or return *PanicError (PanicReturnError).
	PanicPolicy PanicPolicy
	// Clock supplies time readings for sliding window rotation (defaults to SystemClock).
	Clock Clock
	// Rand optionally supplies a RandSource for probabilistic shedding. When nil, an atomic
	// lock-free SplitMix64 PRNG seeded from Seed (or crypto/rand when Seed == 0) is used.
	Rand RandSource
	// Seed seeds the lock-free atomic SplitMix64 jitter generator when Rand is nil.
	Seed uint64
	// Hooks receives OnAdmissionRejected and OnPanic outside internal locks.
	Hooks Hooks
}

// DefaultAdaptiveThrottleConfig returns a Google SRE Chapter 21 client-side AdaptiveThrottleConfig
// with K=2.0, 120 buckets x 1s (2-minute sliding window), and MinRequests=10.
func DefaultAdaptiveThrottleConfig(name string) AdaptiveThrottleConfig {
	if name == "" {
		name = "default-adaptive-throttle"
	}
	return AdaptiveThrottleConfig{
		Name:        name,
		Multiplier:  2.0,
		MinRequests: 10,
		Window:      120 * time.Second,
		BucketCount: 120,
		PanicPolicy: PanicRePanic,
		Clock:       SystemClock(),
	}
}

// Validate checks AdaptiveThrottleConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *AdaptiveThrottleConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil AdaptiveThrottleConfig", ErrInvalidConfig)
	}
	if cfg.Multiplier == 0 {
		cfg.Multiplier = 2.0
	}
	if math.IsNaN(cfg.Multiplier) || math.IsInf(cfg.Multiplier, 0) || cfg.Multiplier < 1.0 {
		return fmt.Errorf("%w: AdaptiveThrottleConfig.Multiplier must be >= 1.0 and finite, got %v",
			ErrInvalidConfig, cfg.Multiplier)
	}
	if cfg.MinRequests == 0 {
		cfg.MinRequests = 10
	}
	if cfg.Window == 0 {
		cfg.Window = 120 * time.Second
	}
	if cfg.Window < 0 {
		return fmt.Errorf("%w: AdaptiveThrottleConfig.Window must be > 0, got %v", ErrInvalidConfig, cfg.Window)
	}
	if cfg.BucketCount == 0 {
		cfg.BucketCount = 120
	}
	if cfg.BucketCount < 1 || cfg.BucketCount > 3600 {
		return fmt.Errorf("%w: AdaptiveThrottleConfig.BucketCount must be in [1, 3600], got %d",
			ErrInvalidConfig, cfg.BucketCount)
	}
	if cfg.Window/time.Duration(cfg.BucketCount) <= 0 {
		return fmt.Errorf("%w: AdaptiveThrottleConfig.Window (%v) too small for BucketCount (%d)",
			ErrInvalidConfig, cfg.Window, cfg.BucketCount)
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Name == "" {
		cfg.Name = "adaptive-throttle"
	}
	return nil
}

type adaptiveRingBucket struct {
	epoch    int64
	requests uint64
	accepts  uint64
}

// AdaptiveThrottleSnapshot captures point-in-time metrics and rejection probability
// for an AdaptiveThrottle.
type AdaptiveThrottleSnapshot struct {
	Name                string        `json:"name"`
	Multiplier          float64       `json:"multiplier"`
	MinRequests         uint64        `json:"min_requests"`
	Window              time.Duration `json:"window"`
	BucketCount         int           `json:"bucket_count"`
	WindowRequests      uint64        `json:"window_requests"`
	WindowAccepts       uint64        `json:"window_accepts"`
	RejectProbability   float64       `json:"reject_probability"`
	TotalRequests       uint64        `json:"total_requests"`
	TotalAdmitted       uint64        `json:"total_admitted"`
	TotalLocalRejects   uint64        `json:"total_local_rejects"`
	TotalBackendAccepts uint64        `json:"total_backend_accepts"`
	TotalBackendRejects uint64        `json:"total_backend_rejects"`
}

// AdaptiveThrottle implements Google SRE Chapter 21 client-side adaptive throttling
// over a pre-allocated O(1) sliding ring buffer.
type AdaptiveThrottle struct {
	cfg        AdaptiveThrottleConfig
	bucketDur  time.Duration
	startTime  time.Time
	rngState   atomic.Uint64

	mu                  sync.Mutex
	closed              bool
	lastEpoch           int64
	buckets             []adaptiveRingBucket
	windowRequests      uint64
	windowAccepts       uint64
	pendingOutcomes     uint64
	totalRequests       uint64
	totalAdmitted       uint64
	totalLocalRejects   uint64
	totalBackendAccepts uint64
	totalBackendRejects uint64
}

// NewAdaptiveThrottle validates cfg and constructs an AdaptiveThrottle.
// Zero background goroutines or timers are started.
func NewAdaptiveThrottle(cfg AdaptiveThrottleConfig) (*AdaptiveThrottle, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	seed := cfg.Seed
	if seed == 0 && cfg.Rand == nil {
		var b [8]byte
		_, _ = rand.Read(b[:])
		seed = binary.LittleEndian.Uint64(b[:])
		if seed == 0 {
			seed = 0x9e3779b97f4a7c15
		}
	}
	now := cfg.Clock.Now()
	at := &AdaptiveThrottle{
		cfg:       cfg,
		bucketDur: cfg.Window / time.Duration(cfg.BucketCount),
		startTime: now,
		buckets:   make([]adaptiveRingBucket, cfg.BucketCount),
	}
	at.rngState.Store(seed)
	return at, nil
}

// Name returns the throttle's configured name.
func (at *AdaptiveThrottle) Name() string {
	return at.cfg.Name
}

func (at *AdaptiveThrottle) nextJitterFloat64() float64 {
	if at.cfg.Rand != nil {
		return at.cfg.Rand.Float64()
	}
	z := at.rngState.Add(0x9e3779b97f4a7c15)
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	return float64(z>>11) / (1 << 53)
}

func (at *AdaptiveThrottle) advanceLocked(now time.Time) int {
	elapsed := now.Sub(at.startTime)
	if elapsed < 0 {
		elapsed = 0
	}
	curEpoch := int64(elapsed / at.bucketDur)
	n := int64(len(at.buckets))

	if curEpoch > at.lastEpoch {
		diff := curEpoch - at.lastEpoch
		if diff >= n {
			for i := range at.buckets {
				at.buckets[i] = adaptiveRingBucket{epoch: curEpoch}
			}
			at.windowRequests = 0
			at.windowAccepts = 0
		} else {
			for e := at.lastEpoch + 1; e <= curEpoch; e++ {
				idx := int(e % n)
				if at.windowRequests >= at.buckets[idx].requests {
					at.windowRequests -= at.buckets[idx].requests
				} else {
					at.windowRequests = 0
				}
				if at.windowAccepts >= at.buckets[idx].accepts {
					at.windowAccepts -= at.buckets[idx].accepts
				} else {
					at.windowAccepts = 0
				}
				at.buckets[idx] = adaptiveRingBucket{epoch: e}
			}
		}
		at.lastEpoch = curEpoch
	}
	return int(at.lastEpoch % n)
}

func (at *AdaptiveThrottle) rejectProbabilityLocked() float64 {
	if at.windowRequests < at.cfg.MinRequests {
		return 0
	}
	num := float64(at.windowRequests) - at.cfg.Multiplier*float64(at.windowAccepts)
	if num <= 0 {
		return 0
	}
	p := num / (float64(at.windowRequests) + 1.0)
	if p < 0 {
		return 0
	}
	if p > 1.0 {
		return 1.0
	}
	return p
}

// Allow evaluates whether the next outgoing client call should be admitted or
// locally shed according to P_reject = max(0, (requests - K*accepts)/(requests + 1)).
func (at *AdaptiveThrottle) Allow() bool {
	now := at.cfg.Clock.Now()

	at.mu.Lock()
	if at.closed {
		at.mu.Unlock()
		return false
	}
	idx := at.advanceLocked(now)
	pReject := at.rejectProbabilityLocked()

	at.buckets[idx].requests++
	at.windowRequests++
	at.totalRequests++

	if pReject <= 0 {
		at.pendingOutcomes++
		at.totalAdmitted++
		at.mu.Unlock()
		return true
	}
	at.mu.Unlock()

	u := at.nextJitterFloat64()
	if u < pReject {
		at.mu.Lock()
		at.totalLocalRejects++
		at.mu.Unlock()
		safeCallHook(at.cfg.Hooks.OnAdmissionRejected, AdmissionRejectedEvent{
			PolicyName: at.cfg.Name,
			Reason:     ErrAdaptiveThrottled,
		})
		return false
	}

	at.mu.Lock()
	at.pendingOutcomes++
	at.totalAdmitted++
	at.mu.Unlock()
	return true
}

// RecordAccept records a backend-accepted request in the active sliding window.
// It may be paired with Allow() or invoked standalone.
func (at *AdaptiveThrottle) RecordAccept() {
	now := at.cfg.Clock.Now()
	at.mu.Lock()
	idx := at.advanceLocked(now)
	if at.pendingOutcomes > 0 && at.windowRequests > at.windowAccepts {
		at.pendingOutcomes--
	} else {
		if at.pendingOutcomes > 0 {
			at.pendingOutcomes--
		}
		at.buckets[idx].requests++
		at.windowRequests++
		at.totalRequests++
	}
	at.buckets[idx].accepts++
	at.windowAccepts++
	at.totalBackendAccepts++
	at.mu.Unlock()
}

// RecordReject records a backend-rejected request in the active sliding window.
// It may be paired with Allow() or invoked standalone.
func (at *AdaptiveThrottle) RecordReject() {
	now := at.cfg.Clock.Now()
	at.mu.Lock()
	idx := at.advanceLocked(now)
	if at.pendingOutcomes > 0 {
		at.pendingOutcomes--
	} else {
		at.buckets[idx].requests++
		at.windowRequests++
		at.totalRequests++
	}
	at.totalBackendRejects++
	at.mu.Unlock()
}

func (at *AdaptiveThrottle) releaseNeutralPending() {
	at.mu.Lock()
	if at.pendingOutcomes > 0 {
		at.pendingOutcomes--
	}
	at.mu.Unlock()
}

// Execute runs fn through the AdaptiveThrottle, failing locally shed requests immediately
// with MarkNotStarted(ErrAdaptiveThrottled) so outer policies know zero bytes left the client.
func (at *AdaptiveThrottle) Execute(ctx context.Context, fn func(ctx context.Context) error) error {
	_, err := ExecuteAdaptiveThrottleValue(at, ctx, func(execCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(execCtx)
	})
	return err
}

// ExecuteAdaptiveThrottleValue runs a typed callback fn through at, returning
// MarkNotStarted(ErrAdaptiveThrottled) when shed locally prior to dispatch.
func ExecuteAdaptiveThrottleValue[T any](
	at *AdaptiveThrottle,
	ctx context.Context,
	fn func(ctx context.Context) (T, error),
) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return zero, MarkNotStarted(err)
	}
	at.mu.Lock()
	closed := at.closed
	at.mu.Unlock()
	if closed {
		return zero, MarkNotStarted(ErrClosed)
	}

	if !at.Allow() {
		RecordAttemptNotStarted(ctx)
		return zero, MarkNotStarted(ErrAdaptiveThrottled)
	}

	val, callErr, pVal, panicked := invokeRetryCallback(ctx, fn)
	if panicked {
		at.releaseNeutralPending()
		safeCallHook(at.cfg.Hooks.OnPanic, PanicEvent{
			Operation: at.cfg.Name,
			Attempt:   1,
			Value:     pVal,
		})
		if at.cfg.PanicPolicy == PanicRePanic {
			panic(pVal)
		}
		return zero, &PanicError{
			Operation: at.cfg.Name,
			Attempt:   1,
			Value:     pVal,
			Stack:     debug.Stack(),
		}
	}

	if callErr == nil {
		at.RecordAccept()
		return val, nil
	}
	if at.cfg.IsAccept != nil && at.cfg.IsAccept(callErr) {
		at.RecordAccept()
		return val, callErr
	}
	// Caller-initiated context cancellation does not represent backend overload.
	if errors.Is(callErr, context.Canceled) && ctx.Err() == context.Canceled {
		at.releaseNeutralPending()
		return val, callErr
	}
	at.RecordReject()
	return val, callErr
}

// Snapshot returns an atomic point-in-time AdaptiveThrottleSnapshot.
func (at *AdaptiveThrottle) Snapshot() AdaptiveThrottleSnapshot {
	now := at.cfg.Clock.Now()
	at.mu.Lock()
	defer at.mu.Unlock()
	_ = at.advanceLocked(now)
	return AdaptiveThrottleSnapshot{
		Name:                at.cfg.Name,
		Multiplier:          at.cfg.Multiplier,
		MinRequests:         at.cfg.MinRequests,
		Window:              at.cfg.Window,
		BucketCount:         len(at.buckets),
		WindowRequests:      at.windowRequests,
		WindowAccepts:       at.windowAccepts,
		RejectProbability:   at.rejectProbabilityLocked(),
		TotalRequests:       at.totalRequests,
		TotalAdmitted:       at.totalAdmitted,
		TotalLocalRejects:   at.totalLocalRejects,
		TotalBackendAccepts: at.totalBackendAccepts,
		TotalBackendRejects: at.totalBackendRejects,
	}
}

// Shutdown closes the AdaptiveThrottle to new admissions.
func (at *AdaptiveThrottle) Shutdown(_ context.Context) error {
	at.mu.Lock()
	at.closed = true
	at.mu.Unlock()
	return nil
}

// ============================================================================
// 2. Live Congestion-Aware AIMDBulkhead
// ============================================================================

// AIMDBulkheadConfig configures a dynamic congestion-aware Additive-Increase /
// Multiplicative-Decrease concurrency limiter.
type AIMDBulkheadConfig struct {
	// Name identifies this bulkhead in snapshots and hooks.
	Name string
	// MinLimit is the floor concurrency limit (>= 1; defaults to 4 when 0).
	MinLimit int
	// MaxLimit is the ceiling concurrency limit (>= MinLimit; defaults to 64 when 0).
	MaxLimit int
	// InitialLimit is the starting concurrency limit in [MinLimit, MaxLimit].
	InitialLimit int
	// TargetRTT is the healthy latency target (defaults to 50ms when 0).
	//   - Additive-Increase (+StepUp) occurs at most once per TargetRTT window when
	//     sampleRTT <= TargetRTT and utilization >= 0.5.
	//   - Multiplicative-Decrease (floor(CurrentLimit * BackoffFactor)) occurs immediately
	//     on overload error, timeout, or sampleRTT > 2 * TargetRTT.
	TargetRTT time.Duration
	// StepUp is the additive concurrency increment (defaults to 1 when 0; must be >= 1).
	StepUp int
	// BackoffFactor is the multiplicative decrease factor in (0.0, 1.0) (defaults to 0.75 when 0).
	BackoffFactor float64
	// MaxWaiters bounds FIFO queued waiters when all CurrentLimit slots are occupied
	// (0 = fail-fast immediately with ErrBulkheadFull).
	MaxWaiters int
	// MaxWaitDuration bounds how long a queued caller may wait for a slot.
	MaxWaitDuration time.Duration
	// IsOverload optionally customizes which errors trigger Multiplicative-Decrease.
	IsOverload func(err error) bool
	// PanicPolicy controls panic handling inside Execute (PanicRePanic default).
	PanicPolicy PanicPolicy
	// Clock supplies time and deterministic timers (defaults to SystemClock).
	Clock Clock
	// Hooks receives OnAdmissionRejected and OnPanic outside internal locks.
	Hooks Hooks
}

// DefaultAIMDBulkheadConfig returns a validated AIMDBulkheadConfig with MinLimit=4,
// InitialLimit=16, MaxLimit=64, TargetRTT=50ms, StepUp=1, and BackoffFactor=0.75.
func DefaultAIMDBulkheadConfig(name string) AIMDBulkheadConfig {
	if name == "" {
		name = "default-aimd-bulkhead"
	}
	return AIMDBulkheadConfig{
		Name:          name,
		MinLimit:      4,
		MaxLimit:      64,
		InitialLimit:  16,
		TargetRTT:     50 * time.Millisecond,
		StepUp:        1,
		BackoffFactor: 0.75,
		MaxWaiters:    0,
		PanicPolicy:   PanicRePanic,
		Clock:         SystemClock(),
	}
}

// Validate checks AIMDBulkheadConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *AIMDBulkheadConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil AIMDBulkheadConfig", ErrInvalidConfig)
	}
	if cfg.MinLimit == 0 {
		cfg.MinLimit = 4
	}
	if cfg.MinLimit < 1 {
		return fmt.Errorf("%w: AIMDBulkheadConfig.MinLimit must be >= 1, got %d", ErrInvalidConfig, cfg.MinLimit)
	}
	if cfg.MaxLimit == 0 {
		if cfg.MinLimit > 64 {
			cfg.MaxLimit = cfg.MinLimit * 4
		} else {
			cfg.MaxLimit = 64
		}
	}
	if cfg.MaxLimit < cfg.MinLimit {
		return fmt.Errorf("%w: AIMDBulkheadConfig.MaxLimit (%d) must be >= MinLimit (%d)",
			ErrInvalidConfig, cfg.MaxLimit, cfg.MinLimit)
	}
	if cfg.InitialLimit == 0 {
		cfg.InitialLimit = (cfg.MinLimit + cfg.MaxLimit) / 2
		if cfg.InitialLimit < cfg.MinLimit {
			cfg.InitialLimit = cfg.MinLimit
		}
	}
	if cfg.InitialLimit < cfg.MinLimit || cfg.InitialLimit > cfg.MaxLimit {
		return fmt.Errorf("%w: AIMDBulkheadConfig.InitialLimit (%d) must be in [%d, %d]",
			ErrInvalidConfig, cfg.InitialLimit, cfg.MinLimit, cfg.MaxLimit)
	}
	if cfg.TargetRTT == 0 {
		cfg.TargetRTT = 50 * time.Millisecond
	}
	if cfg.TargetRTT < 0 {
		return fmt.Errorf("%w: AIMDBulkheadConfig.TargetRTT must be > 0, got %v", ErrInvalidConfig, cfg.TargetRTT)
	}
	if cfg.StepUp == 0 {
		cfg.StepUp = 1
	}
	if cfg.StepUp < 1 {
		return fmt.Errorf("%w: AIMDBulkheadConfig.StepUp must be >= 1, got %d", ErrInvalidConfig, cfg.StepUp)
	}
	if cfg.BackoffFactor == 0 {
		cfg.BackoffFactor = 0.75
	}
	if math.IsNaN(cfg.BackoffFactor) || math.IsInf(cfg.BackoffFactor, 0) || cfg.BackoffFactor <= 0 || cfg.BackoffFactor >= 1.0 {
		return fmt.Errorf("%w: AIMDBulkheadConfig.BackoffFactor must be in (0.0, 1.0), got %v",
			ErrInvalidConfig, cfg.BackoffFactor)
	}
	if cfg.MaxWaiters < 0 {
		return fmt.Errorf("%w: AIMDBulkheadConfig.MaxWaiters must be >= 0, got %d", ErrInvalidConfig, cfg.MaxWaiters)
	}
	if cfg.MaxWaitDuration < 0 {
		return fmt.Errorf("%w: AIMDBulkheadConfig.MaxWaitDuration must be >= 0, got %v", ErrInvalidConfig, cfg.MaxWaitDuration)
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Name == "" {
		cfg.Name = "aimd-bulkhead"
	}
	return nil
}

// AIMDPermit represents an acquired concurrency permit from an AIMDBulkhead.
// Callers must call Release, ReleaseWithError, or ReleaseWithResult once done.
type AIMDPermit struct {
	b            *AIMDBulkhead
	admittedAt   time.Time
	peakInFlight int
	released     atomic.Bool
}

// Release records a successful completion with elapsed Clock RTT and returns the slot.
func (p *AIMDPermit) Release() {
	p.ReleaseWithError(nil)
}

// ReleaseWithError records completion with err and elapsed Clock RTT, adjusting CurrentLimit
// per AIMD rules before returning the slot.
func (p *AIMDPermit) ReleaseWithError(err error) {
	if p == nil || p.b == nil {
		return
	}
	rtt := p.b.cfg.Clock.Now().Sub(p.admittedAt)
	if rtt < 0 {
		rtt = 0
	}
	p.ReleaseWithResult(rtt, err)
}

// ReleaseWithResult records an explicit sampleRTT and err into the AIMD controller and
// returns the concurrency slot. Calling any Release method more than once is a no-op.
func (p *AIMDPermit) ReleaseWithResult(sampleRTT time.Duration, err error) {
	if p == nil || p.b == nil {
		return
	}
	if !p.released.CompareAndSwap(false, true) {
		return
	}
	p.b.completeAndRelease(sampleRTT, p.peakInFlight, err)
}

// AIMDBulkheadSnapshot captures point-in-time state and congestion adjustment metrics
// for an AIMDBulkhead.
type AIMDBulkheadSnapshot struct {
	Name            string        `json:"name"`
	MinLimit        int           `json:"min_limit"`
	MaxLimit        int           `json:"max_limit"`
	CurrentLimit    int           `json:"current_limit"`
	InFlight        int           `json:"in_flight"`
	Waiters         int           `json:"waiters"`
	TargetRTT       time.Duration `json:"target_rtt"`
	LastSampleRTT   time.Duration `json:"last_sample_rtt"`
	AdmittedTotal   uint64        `json:"admitted_total"`
	RejectedTotal   uint64        `json:"rejected_total"`
	IncreasesTotal  uint64        `json:"increases_total"`
	DecreasesTotal  uint64        `json:"decreases_total"`
	OverloadsTotal  uint64        `json:"overloads_total"`
}

// AIMDBulkhead is a live congestion-aware concurrency limiter that dynamically adjusts
// CurrentLimit in [MinLimit, MaxLimit] via Additive-Increase and Multiplicative-Decrease.
type AIMDBulkhead struct {
	cfg AIMDBulkheadConfig

	mu             sync.Mutex
	closed         bool
	currentLimit   int
	inUse          int
	waiters        []*bulkheadWaiter
	lastIncreaseAt time.Time
	lastSampleRTT  time.Duration
	admittedTotal  uint64
	rejectedTotal  uint64
	increasesTotal uint64
	decreasesTotal uint64
	overloadsTotal uint64
}

// NewAIMDBulkhead validates cfg and constructs an AIMDBulkhead.
func NewAIMDBulkhead(cfg AIMDBulkheadConfig) (*AIMDBulkhead, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &AIMDBulkhead{
		cfg:          cfg,
		currentLimit: cfg.InitialLimit,
	}, nil
}

// Name returns the bulkhead's configured name.
func (b *AIMDBulkhead) Name() string {
	return b.cfg.Name
}

// CurrentLimit returns the live concurrency limit in [MinLimit, MaxLimit].
func (b *AIMDBulkhead) CurrentLimit() int {
	b.mu.Lock()
	lim := b.currentLimit
	b.mu.Unlock()
	return lim
}

func defaultIsAIMDOverload(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrAdmissionTimeout) ||
		errors.Is(err, ErrBulkheadFull) ||
		errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrAdaptiveThrottled) ||
		errors.Is(err, ErrCircuitOpen) ||
		errors.Is(err, ErrTimeBudgetExhausted) {
		return true
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusRequestTimeout,
			http.StatusTooManyRequests,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

func (b *AIMDBulkhead) isOverload(err error) bool {
	if b.cfg.IsOverload != nil {
		return b.cfg.IsOverload(err)
	}
	return defaultIsAIMDOverload(err)
}

// Acquire acquires a concurrency slot under the live CurrentLimit (or waits in FIFO order
// when MaxWaiters > 0), failing fast with ErrBulkheadFull when saturated.
func (b *AIMDBulkhead) Acquire(ctx context.Context) (*AIMDPermit, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ErrClosed
	}

	if b.inUse < b.currentLimit && len(b.waiters) == 0 {
		b.inUse++
		b.admittedTotal++
		peak := b.inUse
		now := b.cfg.Clock.Now()
		b.mu.Unlock()
		return &AIMDPermit{
			b:            b,
			admittedAt:   now,
			peakInFlight: peak,
		}, nil
	}

	if b.cfg.MaxWaiters == 0 || len(b.waiters) >= b.cfg.MaxWaiters {
		b.rejectedTotal++
		inUseSnap := b.inUse
		waitSnap := len(b.waiters)
		b.mu.Unlock()
		safeCallHook(b.cfg.Hooks.OnAdmissionRejected, AdmissionRejectedEvent{
			PolicyName: b.cfg.Name,
			InFlight:   inUseSnap,
			Waiters:    waitSnap,
			Reason:     ErrBulkheadFull,
		})
		return nil, ErrBulkheadFull
	}

	w := &bulkheadWaiter{ready: make(chan struct{})}
	b.waiters = append(b.waiters, w)
	b.mu.Unlock()

	waitCtx := ctx
	var cancelWait context.CancelFunc
	var hasWaitTimeout bool
	if b.cfg.MaxWaitDuration > 0 {
		waitDeadline := b.cfg.Clock.Now().Add(b.cfg.MaxWaitDuration)
		if dl, ok := ctx.Deadline(); !ok || waitDeadline.Before(dl) {
			hasWaitTimeout = true
		}
		waitCtx, cancelWait = clockWithDeadline(b.cfg.Clock, ctx, waitDeadline)
	}
	defer func() {
		if cancelWait != nil {
			cancelWait()
		}
	}()

	select {
	case <-w.ready:
		if w.closedErr != nil {
			return nil, w.closedErr
		}
		if err := ctx.Err(); err != nil {
			b.releaseSlotWithoutObservation()
			return nil, err
		}
		b.mu.Lock()
		b.admittedTotal++
		peak := b.inUse
		now := b.cfg.Clock.Now()
		b.mu.Unlock()
		return &AIMDPermit{
			b:            b,
			admittedAt:   now,
			peakInFlight: peak,
		}, nil

	case <-waitCtx.Done():
		b.mu.Lock()
		if w.granted {
			if w.closedErr != nil {
				b.mu.Unlock()
				return nil, w.closedErr
			}
			timedOut := hasWaitTimeout && ctx.Err() == nil
			b.mu.Unlock()
			b.releaseSlotWithoutObservation()
			if timedOut {
				// Wait timeout is itself an overload signal!
				b.recordOverloadDecrease()
				safeCallHook(b.cfg.Hooks.OnAdmissionRejected, AdmissionRejectedEvent{
					PolicyName: b.cfg.Name,
					Reason:     ErrAdmissionTimeout,
				})
				return nil, ErrAdmissionTimeout
			}
			return nil, ctx.Err()
		}
		for i, cur := range b.waiters {
			if cur == w {
				b.waiters = append(b.waiters[:i], b.waiters[i+1:]...)
				break
			}
		}
		timedOut := hasWaitTimeout && ctx.Err() == nil
		inUseSnap := b.inUse
		waitSnap := len(b.waiters)
		b.mu.Unlock()

		if timedOut {
			b.recordOverloadDecrease()
			safeCallHook(b.cfg.Hooks.OnAdmissionRejected, AdmissionRejectedEvent{
				PolicyName: b.cfg.Name,
				InFlight:   inUseSnap,
				Waiters:    waitSnap,
				Reason:     ErrAdmissionTimeout,
			})
			return nil, ErrAdmissionTimeout
		}
		return nil, ctx.Err()
	}
}

func (b *AIMDBulkhead) recordOverloadDecrease() {
	b.mu.Lock()
	b.overloadsTotal++
	next := int(math.Floor(float64(b.currentLimit) * b.cfg.BackoffFactor))
	if next == b.currentLimit && b.currentLimit > b.cfg.MinLimit {
		next = b.currentLimit - 1
	}
	if next < b.cfg.MinLimit {
		next = b.cfg.MinLimit
	}
	if next < b.currentLimit {
		b.currentLimit = next
		b.decreasesTotal++
	}
	b.mu.Unlock()
}

func (b *AIMDBulkhead) releaseSlotWithoutObservation() {
	b.mu.Lock()
	if b.inUse > 0 {
		b.inUse--
	}
	b.wakeWaitersLocked()
	b.mu.Unlock()
}

func (b *AIMDBulkhead) wakeWaitersLocked() {
	for b.inUse < b.currentLimit && len(b.waiters) > 0 {
		w := b.waiters[0]
		b.waiters[0] = nil
		b.waiters = b.waiters[1:]
		b.inUse++
		w.granted = true
		close(w.ready)
	}
}

func (b *AIMDBulkhead) completeAndRelease(sampleRTT time.Duration, peakInFlight int, err error) {
	now := b.cfg.Clock.Now()
	overloadErr := b.isOverload(err)
	callerCanceled := errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)

	b.mu.Lock()
	if sampleRTT < 0 {
		sampleRTT = 0
	}
	b.lastSampleRTT = sampleRTT

	activeLoad := b.inUse
	if peakInFlight > activeLoad {
		activeLoad = peakInFlight
	}
	utilization := 0.0
	if b.currentLimit > 0 {
		utilization = float64(activeLoad) / float64(b.currentLimit)
	}

	if !callerCanceled {
		if overloadErr || sampleRTT > 2*b.cfg.TargetRTT {
			// Multiplicative-Decrease: floor(limit * BackoffFactor), clamped to MinLimit.
			b.overloadsTotal++
			next := int(math.Floor(float64(b.currentLimit) * b.cfg.BackoffFactor))
			if next == b.currentLimit && b.currentLimit > b.cfg.MinLimit {
				next = b.currentLimit - 1
			}
			if next < b.cfg.MinLimit {
				next = b.cfg.MinLimit
			}
			if next < b.currentLimit {
				b.currentLimit = next
				b.decreasesTotal++
			}
		} else if err == nil && sampleRTT <= b.cfg.TargetRTT && utilization >= 0.5 {
			// Additive-Increase: +StepUp at most once per TargetRTT window when utilized >= 50%.
			if b.lastIncreaseAt.IsZero() || !now.Before(b.lastIncreaseAt.Add(b.cfg.TargetRTT)) {
				next := b.currentLimit + b.cfg.StepUp
				if next > b.cfg.MaxLimit {
					next = b.cfg.MaxLimit
				}
				if next > b.currentLimit {
					b.currentLimit = next
					b.increasesTotal++
					b.lastIncreaseAt = now
				}
			}
		}
	}

	if b.inUse > 0 {
		b.inUse--
	}
	b.wakeWaitersLocked()
	b.mu.Unlock()
}

// Execute acquires an AIMD slot, runs fn synchronously, feeds sampleRTT and err into
// the AIMD congestion controller, and releases the slot.
func (b *AIMDBulkhead) Execute(ctx context.Context, fn func(ctx context.Context) error) error {
	_, err := ExecuteAIMDBulkheadValue(b, ctx, func(execCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(execCtx)
	})
	return err
}

// ExecuteAIMDBulkheadValue runs a typed callback fn under the AIMDBulkhead.
func ExecuteAIMDBulkheadValue[T any](
	b *AIMDBulkhead,
	ctx context.Context,
	fn func(ctx context.Context) (T, error),
) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	permit, err := b.Acquire(ctx)
	if err != nil {
		return zero, MarkNotStarted(err)
	}

	val, callErr, pVal, panicked := invokeRetryCallback(ctx, fn)
	if panicked {
		// Release slot neutrally without counting an application panic as healthy RTT.
		if permit.released.CompareAndSwap(false, true) {
			b.releaseSlotWithoutObservation()
		}
		safeCallHook(b.cfg.Hooks.OnPanic, PanicEvent{
			Operation: b.cfg.Name,
			Attempt:   1,
			Value:     pVal,
		})
		if b.cfg.PanicPolicy == PanicRePanic {
			panic(pVal)
		}
		return zero, &PanicError{
			Operation: b.cfg.Name,
			Attempt:   1,
			Value:     pVal,
			Stack:     debug.Stack(),
		}
	}

	permit.ReleaseWithError(callErr)
	return val, callErr
}

type aimdResponseObserver struct {
	http.ResponseWriter
	statusCode int
	wroteHdr   bool
}

func (o *aimdResponseObserver) WriteHeader(code int) {
	if !o.wroteHdr {
		o.statusCode = code
		o.wroteHdr = true
	}
	o.ResponseWriter.WriteHeader(code)
}

func (o *aimdResponseObserver) Write(p []byte) (int, error) {
	if !o.wroteHdr {
		o.statusCode = http.StatusOK
		o.wroteHdr = true
	}
	return o.ResponseWriter.Write(p)
}

func (o *aimdResponseObserver) Flush() {
	if f, ok := o.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (o *aimdResponseObserver) Unwrap() http.ResponseWriter {
	return o.ResponseWriter
}

// HTTPMiddleware returns a standard net/http middleware enforcing AIMDBulkhead admission
// (503 Service Unavailable on saturation) and feeding live handler RTT and overload HTTP
// status codes (408, 429, 502, 503, 504, or context deadline expiry) back into AIMD control.
// Inbound HTTP handlers are never replayed.
func (b *AIMDBulkhead) HTTPMiddleware(retryAfterSeconds int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			permit, err := b.Acquire(ctx)
			if err != nil {
				writeInboundAdmissionRejection(w, http.StatusServiceUnavailable, retryAfterSeconds, "503 service unavailable (aimd bulkhead full)")
				return
			}
			obs := &aimdResponseObserver{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
			}
			defer func() {
				if rec := recover(); rec != nil {
					if permit.released.CompareAndSwap(false, true) {
						b.releaseSlotWithoutObservation()
					}
					panic(rec)
				}
				var outcomeErr error
				if ctx.Err() == context.DeadlineExceeded {
					outcomeErr = context.DeadlineExceeded
				} else if obs.statusCode == http.StatusTooManyRequests ||
					obs.statusCode == http.StatusRequestTimeout ||
					obs.statusCode == http.StatusBadGateway ||
					obs.statusCode == http.StatusServiceUnavailable ||
					obs.statusCode == http.StatusGatewayTimeout {
					outcomeErr = &HTTPStatusError{
						Method:     r.Method,
						URL:        r.URL.Redacted(),
						StatusCode: obs.statusCode,
					}
				} else if ctx.Err() == context.Canceled {
					outcomeErr = context.Canceled
				}
				permit.ReleaseWithError(outcomeErr)
			}()
			next.ServeHTTP(obs, r)
		})
	}
}

// Snapshot returns a point-in-time AIMDBulkheadSnapshot.
func (b *AIMDBulkhead) Snapshot() AIMDBulkheadSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return AIMDBulkheadSnapshot{
		Name:           b.cfg.Name,
		MinLimit:       b.cfg.MinLimit,
		MaxLimit:       b.cfg.MaxLimit,
		CurrentLimit:   b.currentLimit,
		InFlight:       b.inUse,
		Waiters:        len(b.waiters),
		TargetRTT:      b.cfg.TargetRTT,
		LastSampleRTT:  b.lastSampleRTT,
		AdmittedTotal:  b.admittedTotal,
		RejectedTotal:  b.rejectedTotal,
		IncreasesTotal: b.increasesTotal,
		DecreasesTotal: b.decreasesTotal,
		OverloadsTotal: b.overloadsTotal,
	}
}

// Shutdown closes the AIMDBulkhead to new admissions, cancels queued waiters with ErrClosed,
// and waits for active executions to finish until ctx expires.
func (b *AIMDBulkhead) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	b.closed = true
	for _, w := range b.waiters {
		w.granted = true
		w.closedErr = ErrClosed
		close(w.ready)
	}
	b.waiters = nil
	b.mu.Unlock()

	for {
		b.mu.Lock()
		inUse := b.inUse
		b.mu.Unlock()
		if inUse == 0 {
			return nil
		}
		if err := b.cfg.Clock.Sleep(ctx, 2*time.Millisecond); err != nil {
			return fmt.Errorf("%w: aimd bulkhead %q shutdown timed out with %d in-flight: %v",
				ErrUncooperativeCallback, b.cfg.Name, inUse, err)
		}
	}
}

// ============================================================================
// 3. Rolling P95 LatencyQuantileTracker, HedgeBudget & Speculative ExecuteHedged[T]
// ============================================================================

// LatencyQuantileTracker tracks a bounded rolling ring buffer of recent operation
// latencies to compute dynamic tail latency quantiles (such as P95) for speculative hedging.
type LatencyQuantileTracker struct {
	mu          sync.Mutex
	quantile    float64
	minSamples  int
	ring        []time.Duration
	head        int
	count       int
	cachedEstNs atomic.Int64 // -1 when dirty/uninitialized
}

var hedgeTimerPool = sync.Pool{
	New: func() any {
		tm := time.NewTimer(time.Hour)
		tm.Stop()
		return tm
	},
}

// NewLatencyQuantileTracker creates a rolling latency quantile tracker over windowSize
// recent samples (defaults to 256 when <= 0) for target quantile (defaults to 0.95 when outside (0,1)).
func NewLatencyQuantileTracker(windowSize int, quantile float64) *LatencyQuantileTracker {
	if windowSize <= 0 {
		windowSize = 256
	}
	if windowSize > 65536 {
		windowSize = 65536
	}
	if math.IsNaN(quantile) || quantile <= 0 || quantile >= 1.0 {
		quantile = 0.95
	}
	qt := &LatencyQuantileTracker{
		quantile:   quantile,
		minSamples: 1,
		ring:       make([]time.Duration, windowSize),
	}
	qt.cachedEstNs.Store(-1)
	return qt
}

// WithMinSamples sets the minimum recorded sample count before Estimate returns true.
func (qt *LatencyQuantileTracker) WithMinSamples(minSamples int) *LatencyQuantileTracker {
	if qt == nil {
		return nil
	}
	if minSamples < 1 {
		minSamples = 1
	}
	qt.mu.Lock()
	qt.minSamples = minSamples
	qt.cachedEstNs.Store(-1)
	qt.mu.Unlock()
	return qt
}

// Record adds a latency sample to the rolling ring buffer in O(1) with zero allocations.
func (qt *LatencyQuantileTracker) Record(d time.Duration) {
	if qt == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	qt.mu.Lock()
	qt.ring[qt.head] = d
	qt.head = (qt.head + 1) % len(qt.ring)
	if qt.count < len(qt.ring) {
		qt.count++
	}
	qt.cachedEstNs.Store(-1)
	qt.mu.Unlock()
}

// Count returns the current number of samples in the rolling window.
func (qt *LatencyQuantileTracker) Count() int {
	if qt == nil {
		return 0
	}
	qt.mu.Lock()
	n := qt.count
	qt.mu.Unlock()
	return n
}

// Quantile returns the q-th quantile (q in (0.0, 1.0)) of the currently retained samples.
func (qt *LatencyQuantileTracker) Quantile(q float64) (time.Duration, bool) {
	if qt == nil {
		return 0, false
	}
	if math.IsNaN(q) || q <= 0 {
		q = 0.0
	} else if q > 1.0 {
		q = 1.0
	}

	var stackBuf [256]time.Duration
	qt.mu.Lock()
	n := qt.count
	if n == 0 || n < qt.minSamples {
		qt.mu.Unlock()
		return 0, false
	}
	var buf []time.Duration
	if n <= len(stackBuf) {
		buf = stackBuf[:n]
	} else {
		buf = make([]time.Duration, n)
	}
	copy(buf, qt.ring[:n])
	qt.mu.Unlock()

	slices.Sort(buf)
	rank := int(math.Ceil(q*float64(n))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= n {
		rank = n - 1
	}
	return buf[rank], true
}

// Estimate returns the tracker's configured target quantile (e.g. rolling P95),
// serving cached estimates in O(1) lock-free when no new samples were recorded.
func (qt *LatencyQuantileTracker) Estimate() (time.Duration, bool) {
	if qt == nil {
		return 0, false
	}
	if cached := qt.cachedEstNs.Load(); cached >= 0 {
		return time.Duration(cached), true
	}
	qt.mu.Lock()
	q := qt.quantile
	qt.mu.Unlock()
	est, ok := qt.Quantile(q)
	if ok {
		qt.cachedEstNs.Store(int64(est))
	}
	return est, ok
}

// HedgeBudgetConfig configures a token-bucket HedgeBudget bounding speculative load amplification.
type HedgeBudgetConfig struct {
	// MaxHedgeRatio is the maximum ratio of hedged requests to primary requests in (0.0, 1.0]
	// (defaults to 0.10 when 0, capping speculative overhead at 10%).
	MaxHedgeRatio float64
	// BurstHedges is the maximum token burst capacity (>= 1; defaults to 10 when 0).
	BurstHedges int
}

// Validate checks HedgeBudgetConfig.
func (cfg *HedgeBudgetConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil HedgeBudgetConfig", ErrInvalidConfig)
	}
	if cfg.MaxHedgeRatio == 0 {
		cfg.MaxHedgeRatio = 0.10
	}
	if math.IsNaN(cfg.MaxHedgeRatio) || math.IsInf(cfg.MaxHedgeRatio, 0) || cfg.MaxHedgeRatio <= 0 || cfg.MaxHedgeRatio > 1.0 {
		return fmt.Errorf("%w: HedgeBudgetConfig.MaxHedgeRatio must be in (0.0, 1.0], got %v",
			ErrInvalidConfig, cfg.MaxHedgeRatio)
	}
	if cfg.BurstHedges == 0 {
		cfg.BurstHedges = 10
	}
	if cfg.BurstHedges < 1 {
		return fmt.Errorf("%w: HedgeBudgetConfig.BurstHedges must be >= 1, got %d",
			ErrInvalidConfig, cfg.BurstHedges)
	}
	return nil
}

// HedgeBudgetSnapshot captures point-in-time accounting for a HedgeBudget.
type HedgeBudgetSnapshot struct {
	AvailableTokens      float64 `json:"available_tokens"`
	MaxTokens            float64 `json:"max_tokens"`
	MaxHedgeRatio        float64 `json:"max_hedge_ratio"`
	PrimaryRequestsTotal uint64  `json:"primary_requests_total"`
	HedgesAllowedTotal   uint64  `json:"hedges_allowed_total"`
	HedgesDeniedTotal    uint64  `json:"hedges_denied_total"`
}

// HedgeBudget bounds speculative request duplication via a token bucket replenished
// by primary calls at MaxHedgeRatio tokens per request up to BurstHedges.
type HedgeBudget struct {
	cfg           HedgeBudgetConfig
	mu            sync.Mutex
	tokens        float64
	maxTokens     float64
	primaryTotal  uint64
	allowedTotal  uint64
	deniedTotal   uint64
}

// NewHedgeBudget validates cfg and returns a HedgeBudget initialized at full BurstHedges capacity.
func NewHedgeBudget(cfg HedgeBudgetConfig) (*HedgeBudget, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &HedgeBudget{
		cfg:       cfg,
		tokens:    float64(cfg.BurstHedges),
		maxTokens: float64(cfg.BurstHedges),
	}, nil
}

// RecordPrimaryRequest deposits MaxHedgeRatio tokens for an initial primary call.
func (hb *HedgeBudget) RecordPrimaryRequest() {
	if hb == nil {
		return
	}
	hb.mu.Lock()
	hb.primaryTotal++
	hb.tokens = math.Min(hb.maxTokens, hb.tokens+hb.cfg.MaxHedgeRatio)
	hb.mu.Unlock()
}

// TryAcquireHedge withdraws 1.0 hedge token if available, returning true when permitted.
func (hb *HedgeBudget) TryAcquireHedge() bool {
	if hb == nil {
		return true
	}
	hb.mu.Lock()
	defer hb.mu.Unlock()
	if hb.tokens >= 1.0 {
		hb.tokens -= 1.0
		hb.allowedTotal++
		return true
	}
	hb.deniedTotal++
	return false
}

// Snapshot returns a point-in-time HedgeBudgetSnapshot.
func (hb *HedgeBudget) Snapshot() HedgeBudgetSnapshot {
	if hb == nil {
		return HedgeBudgetSnapshot{}
	}
	hb.mu.Lock()
	defer hb.mu.Unlock()
	return HedgeBudgetSnapshot{
		AvailableTokens:      hb.tokens,
		MaxTokens:            hb.maxTokens,
		MaxHedgeRatio:        hb.cfg.MaxHedgeRatio,
		PrimaryRequestsTotal: hb.primaryTotal,
		HedgesAllowedTotal:   hb.allowedTotal,
		HedgesDeniedTotal:    hb.deniedTotal,
	}
}

// HedgedCallConfig configures speculative tail-latency hedging for ExecuteHedged[T].
type HedgedCallConfig struct {
	// Operation names the hedged call for diagnostics and panic reporting.
	Operation string
	// ReplayMode governs speculative safety. ExecuteHedged ONLY launches a second leg
	// when ReplayMode == ReplayIdempotent or (ReplayMode == ReplayDeduplicated with a
	// valid DedupContract where VerifiedServerContract == true). All other modes run
	// single-leg without unsafe speculative duplication.
	ReplayMode ReplayMode
	// DedupContract authorizes speculative hedging under ReplayDeduplicated when IsValid().
	DedupContract DeduplicationContract
	// HedgeDelay is the fixed fallback delay before launching leg 2 when LatencyTracker
	// is nil or has not yet accumulated enough samples.
	HedgeDelay time.Duration
	// MinHedgeDelay optionally enforces a floor on dynamic LatencyTracker hedge delays
	// so ultra-fast cache hits (sub-microsecond) never collapse HedgeDelay below OS scheduling jitter.
	MinHedgeDelay time.Duration
	// LatencyTracker optionally supplies a dynamic rolling quantile (e.g. P95) delay
	// before launching leg 2, automatically recording winning leg latencies.
	LatencyTracker *LatencyQuantileTracker
	// Budget optionally caps the fraction of requests allowed to spawn leg 2.
	Budget *HedgeBudget
	// PanicPolicy controls whether panics re-panic (PanicRePanic, default) or return *PanicError.
	PanicPolicy PanicPolicy
	// Clock supplies time measurement and context-aware hedge delay timers (defaults to SystemClock).
	Clock Clock
	// OnHedgeLaunched is invoked outside locks if leg 2 is spawned after delay.
	OnHedgeLaunched func(delay time.Duration)
	// OnHedgeSuppressed is invoked when hedging is skipped due to replay safety or HedgeBudget exhaustion.
	OnHedgeSuppressed func(reason string)
}

type hedgedLegOutcome[T any] struct {
	leg      int
	val      T
	err      error
	duration time.Duration
	pVal     any
	panicked bool
	stack    []byte
}

func isHedgeReplayAuthorized(mode ReplayMode, contract DeduplicationContract) bool {
	if mode == ReplayIdempotent {
		return true
	}
	if mode == ReplayDeduplicated {
		// Accept verified server deduplication contract: if Scope was omitted, still require
		// non-empty Key + VerifiedServerContract, matching EvaluateReplaySafety when Scope is set.
		if contract.IsValid() {
			return true
		}
		if contract.VerifiedServerContract && contract.Key != "" {
			return true
		}
	}
	return false
}

func isTerminalNonHedgeableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNonRetryable) ||
		errors.Is(err, ErrUnauthorized) ||
		errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrValidation) ||
		errors.Is(err, ErrBodyNotReplayable) {
		return true
	}
	cls := DefaultClassifier(err)
	return cls.Eligibility == EligibleNo && !cls.LocalRejection
}

// ExecuteHedged executes fn with speculative tail-latency hedging:
//  1. Enforces RawGo's replay-safety contract: requires ReplayMode == ReplayIdempotent
//     (or ReplayDeduplicated with VerifiedServerContract: true); otherwise executes
//     single-leg (leg == 1) synchronously with zero speculative duplication.
//  2. Launches leg 1 immediately. If leg 1 has not completed within HedgeDelay (from
//     LatencyTracker's rolling P95 estimate or fixed HedgeDelay) and HedgeBudget permits,
//     launches leg 2 concurrently.
//  3. Returns the first winning successful result and immediately cancels the slower
//     leg's context.Context!
func ExecuteHedged[T any](
	ctx context.Context,
	cfg HedgedCallConfig,
	fn func(ctx context.Context, leg int) (T, error),
) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return zero, fmt.Errorf("%w: nil hedged callback", ErrInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return zero, MarkNotStarted(err)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = SystemClock()
	}
	opName := cfg.Operation
	if opName == "" {
		opName = "hedged-call"
	}

	// Enforce RawGo's replay-safety contract before allowing speculative duplication!
	if !isHedgeReplayAuthorized(cfg.ReplayMode, cfg.DedupContract) {
		safeCallHook(cfg.OnHedgeSuppressed, "replay_mode_not_authorized")
		start := clk.Now()
		val, err, pVal, panicked := invokeRetryCallback(ctx, func(c context.Context) (T, error) {
			return fn(c, 1)
		})
		dur := clk.Now().Sub(start)
		if panicked {
			if cfg.PanicPolicy == PanicRePanic {
				panic(pVal)
			}
			return zero, &PanicError{
				Operation: opName,
				Attempt:   1,
				Value:     pVal,
				Stack:     debug.Stack(),
			}
		}
		if err == nil && cfg.LatencyTracker != nil {
			cfg.LatencyTracker.Record(dur)
		}
		return val, err
	}

	if cfg.Budget != nil {
		cfg.Budget.RecordPrimaryRequest()
	}

	// Determine effective hedge delay from rolling LatencyQuantileTracker (if ready) or fixed HedgeDelay.
	delay := cfg.HedgeDelay
	if cfg.LatencyTracker != nil {
		if est, ok := cfg.LatencyTracker.Estimate(); ok && est > 0 {
			delay = est
		}
	}
	if cfg.MinHedgeDelay > 0 && delay > 0 && delay < cfg.MinHedgeDelay {
		delay = cfg.MinHedgeDelay
	}

	// If neither LatencyTracker has a positive delay nor a positive HedgeDelay was configured,
	// execute single-leg cleanly while warming LatencyTracker.
	if delay <= 0 {
		start := clk.Now()
		val, err, pVal, panicked := invokeRetryCallback(ctx, func(c context.Context) (T, error) {
			return fn(c, 1)
		})
		dur := clk.Now().Sub(start)
		if panicked {
			if cfg.PanicPolicy == PanicRePanic {
				panic(pVal)
			}
			return zero, &PanicError{
				Operation: opName,
				Attempt:   1,
				Value:     pVal,
				Stack:     debug.Stack(),
			}
		}
		if err == nil && cfg.LatencyTracker != nil {
			cfg.LatencyTracker.Record(dur)
		}
		return val, err
	}

	resCh := make(chan hedgedLegOutcome[T], 2)

	launchLeg := func(legNum int) context.CancelFunc {
		legCtx, cancelLeg := context.WithCancel(ctx)
		go func() {
			start := clk.Now()
			var (
				val      T
				err      error
				pVal     any
				panicked bool
				st       []byte
			)
			func() {
				defer func() {
					if r := recover(); r != nil {
						panicked = true
						pVal = r
						st = debug.Stack()
					}
				}()
				val, err = fn(legCtx, legNum)
			}()
			resCh <- hedgedLegOutcome[T]{
				leg:      legNum,
				val:      val,
				err:      err,
				duration: clk.Now().Sub(start),
				pVal:     pVal,
				panicked: panicked,
				stack:    st,
			}
		}()
		return cancelLeg
	}

	handlePanic := func(out hedgedLegOutcome[T]) (T, error) {
		if cfg.PanicPolicy == PanicRePanic {
			panic(out.pVal)
		}
		return zero, &PanicError{
			Operation: opName,
			Attempt:   out.leg,
			Value:     out.pVal,
			Stack:     out.stack,
		}
	}

	cancelLeg1 := launchLeg(1)

	// Start hedge delay timer: use native zero-goroutine time.Timer for SystemClock,
	// and Clock.Sleep for deterministic FakeClock tests.
	var timerCh <-chan time.Time
	var stopTimer func()
	if _, isFake := clk.(*FakeClock); isFake {
		fakeTimerCtx, cancelFakeTimer := context.WithCancel(ctx)
		ch := make(chan time.Time, 1)
		timerCh = ch
		stopTimer = cancelFakeTimer
		go func() {
			if sErr := clk.Sleep(fakeTimerCtx, delay); sErr == nil {
				select {
				case ch <- clk.Now():
				default:
				}
			}
		}()
	} else {
		tm := hedgeTimerPool.Get().(*time.Timer)
		tm.Reset(delay)
		timerCh = tm.C
		var releaseOnce sync.Once
		stopTimer = func() {
			releaseOnce.Do(func() {
				tm.Stop()
				hedgeTimerPool.Put(tm)
			})
		}
	}
	defer stopTimer()

	select {
	case first := <-resCh:
		stopTimer()
		cancelLeg1()
		if first.panicked {
			return handlePanic(first)
		}
		if first.err == nil {
			if cfg.LatencyTracker != nil {
				cfg.LatencyTracker.Record(first.duration)
			}
			return first.val, nil
		}
		// Leg 1 failed before HedgeDelay elapsed: if caller canceled or error is terminal, return immediately.
		if ctx.Err() != nil || isTerminalNonHedgeableError(first.err) {
			return first.val, first.err
		}
		// Leg 1 failed transiently early: if HedgeBudget permits, immediately try Leg 2!
		if cfg.Budget != nil && !cfg.Budget.TryAcquireHedge() {
			safeCallHook(cfg.OnHedgeSuppressed, "hedge_budget_exhausted")
			return first.val, first.err
		}
		safeCallHook(cfg.OnHedgeLaunched, first.duration)
		cancelLeg2 := launchLeg(2)
		select {
		case second := <-resCh:
			cancelLeg2()
			if second.panicked {
				return handlePanic(second)
			}
			if second.err == nil {
				if cfg.LatencyTracker != nil {
					cfg.LatencyTracker.Record(second.duration)
				}
				return second.val, nil
			}
			return first.val, first.err
		case <-ctx.Done():
			cancelLeg2()
			return zero, ctx.Err()
		}

	case <-timerCh:
		stopTimer()
		// Check if Leg 1 completed simultaneously right as timer fired.
		select {
		case first := <-resCh:
			cancelLeg1()
			if first.panicked {
				return handlePanic(first)
			}
			if first.err == nil {
				if cfg.LatencyTracker != nil {
					cfg.LatencyTracker.Record(first.duration)
				}
				return first.val, nil
			}
			if ctx.Err() != nil || isTerminalNonHedgeableError(first.err) {
				return first.val, first.err
			}
			if cfg.Budget != nil && !cfg.Budget.TryAcquireHedge() {
				safeCallHook(cfg.OnHedgeSuppressed, "hedge_budget_exhausted")
				return first.val, first.err
			}
			safeCallHook(cfg.OnHedgeLaunched, delay)
			cancelLeg2 := launchLeg(2)
			select {
			case second := <-resCh:
				cancelLeg2()
				if second.panicked {
					return handlePanic(second)
				}
				if second.err == nil {
					if cfg.LatencyTracker != nil {
						cfg.LatencyTracker.Record(second.duration)
					}
					return second.val, nil
				}
				return first.val, first.err
			case <-ctx.Done():
				cancelLeg2()
				return zero, ctx.Err()
			}
		default:
		}

		// Leg 1 is still in-flight after HedgeDelay: consult HedgeBudget token bucket.
		if cfg.Budget != nil && !cfg.Budget.TryAcquireHedge() {
			safeCallHook(cfg.OnHedgeSuppressed, "hedge_budget_exhausted")
			select {
			case only := <-resCh:
				cancelLeg1()
				if only.panicked {
					return handlePanic(only)
				}
				if only.err == nil && cfg.LatencyTracker != nil {
					cfg.LatencyTracker.Record(only.duration)
				}
				return only.val, only.err
			case <-ctx.Done():
				cancelLeg1()
				return zero, ctx.Err()
			}
		}

		// Launch speculative Leg 2 concurrently while Leg 1 continues!
		safeCallHook(cfg.OnHedgeLaunched, delay)
		cancelLeg2 := launchLeg(2)

		select {
		case first := <-resCh:
			if first.panicked {
				cancelLeg1()
				cancelLeg2()
				return handlePanic(first)
			}
			if first.err == nil {
				// Winner found! Immediately cancel the slower leg's context.Context!
				if first.leg == 1 {
					cancelLeg2()
					cancelLeg1()
				} else {
					cancelLeg1()
					cancelLeg2()
				}
				if cfg.LatencyTracker != nil {
					cfg.LatencyTracker.Record(first.duration)
				}
				return first.val, nil
			}

			// First leg finished with an error; allow the still-running leg to finish!
			select {
			case second := <-resCh:
				cancelLeg1()
				cancelLeg2()
				if second.panicked {
					return handlePanic(second)
				}
				if second.err == nil {
					if cfg.LatencyTracker != nil {
						cfg.LatencyTracker.Record(second.duration)
					}
					return second.val, nil
				}
				return first.val, first.err
			case <-ctx.Done():
				cancelLeg1()
				cancelLeg2()
				return zero, ctx.Err()
			}

		case <-ctx.Done():
			cancelLeg1()
			cancelLeg2()
			return zero, ctx.Err()
		}

	case <-ctx.Done():
		stopTimer()
		cancelLeg1()
		return zero, ctx.Err()
	}
}
