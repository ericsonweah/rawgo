package resilience

import (
	"context"
	"fmt"
	"math"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. CircuitBreaker State, Sliding Window, and Configuration
// ============================================================================

// BreakerState represents the state of a CircuitBreaker.
type BreakerState string

const (
	BreakerClosed   BreakerState = "closed"
	BreakerOpen     BreakerState = "open"
	BreakerHalfOpen BreakerState = "half_open"
)

type windowBucket struct {
	startNano int64
	successes uint64
	failures  uint64
}

type slidingWindow struct {
	windowNano int64
	spanNano   int64
	buckets    []windowBucket
}

func newSlidingWindow(window time.Duration, bucketCount int) slidingWindow {
	if bucketCount < 1 {
		bucketCount = 10
	}
	if bucketCount > 120 {
		bucketCount = 120
	}
	wNano := window.Nanoseconds()
	if wNano <= 0 {
		wNano = int64(10 * time.Second)
	}
	span := wNano / int64(bucketCount)
	if span <= 0 {
		span = 1
	}
	return slidingWindow{
		windowNano: wNano,
		spanNano:   span,
		buckets:    make([]windowBucket, bucketCount),
	}
}

func (w *slidingWindow) reset() {
	for i := range w.buckets {
		w.buckets[i] = windowBucket{}
	}
}

func (w *slidingWindow) currentBucket(now time.Time) *windowBucket {
	nowNano := now.UnixNano()
	ticks := nowNano / w.spanNano
	idx := int(ticks % int64(len(w.buckets)))
	if idx < 0 {
		idx += len(w.buckets)
	}
	alignedStart := ticks * w.spanNano
	b := &w.buckets[idx]
	if b.startNano != alignedStart {
		*b = windowBucket{startNano: alignedStart}
	}
	return b
}

func (w *slidingWindow) record(now time.Time, success bool) {
	b := w.currentBucket(now)
	if success {
		b.successes++
	} else {
		b.failures++
	}
}

func (w *slidingWindow) totals(now time.Time) (successes, failures uint64) {
	nowNano := now.UnixNano()
	cutoff := nowNano - w.windowNano
	for i := range w.buckets {
		b := &w.buckets[i]
		if b.startNano > 0 && b.startNano > cutoff && b.startNano <= nowNano {
			successes += b.successes
			failures += b.failures
		}
	}
	return successes, failures
}

// CircuitBreakerConfig configures a CircuitBreaker instance.
//
// Accounting Scope Contract:
//   - When a CircuitBreaker is composed inside a Retryer or Pipeline (the default
//     standard ordering: Retry -> CircuitBreaker -> RateLimiter -> Bulkhead -> Operation),
//     each downstream attempt is observed individually so the breaker reflects
//     real-time downstream health and fast-fails subsequent retries as soon as
//     the failure threshold is crossed.
//   - When a CircuitBreaker wraps an entire Retryer from the outside, it observes
//     only the final logical outcome of the retry sequence.
//   - Only downstream-attributable completions (Classification.AffectsBreaker == true)
//     affect breaker health. Caller context cancellations and local admission
//     rejections are separated and ignored for breaker health.
type CircuitBreakerConfig struct {
	// Name identifies this circuit breaker in snapshots, errors, and transition events.
	Name string
	// ConsecutiveFailureThreshold trips Closed -> Open when consecutive downstream
	// failures reach this count (>= 0; at least one of ConsecutiveFailureThreshold > 0
	// or FailureRateThreshold > 0 must be set).
	ConsecutiveFailureThreshold int
	// FailureRateThreshold trips Closed -> Open when the failure ratio in ObservationWindow
	// is >= FailureRateThreshold and total samples in window >= MinSamples (in [0.0, 1.0]).
	FailureRateThreshold float64
	// MinSamples is the minimum number of downstream observations in ObservationWindow
	// before FailureRateThreshold is evaluated (defaults to 10 when FailureRateThreshold > 0).
	MinSamples int
	// ObservationWindow is the rolling time window for failure-rate calculation in Closed state
	// (defaults to 10s).
	ObservationWindow time.Duration
	// BucketCount is the number of ring buckets dividing ObservationWindow (1..120, defaults to 10).
	BucketCount int
	// OpenTimeout is the duration the breaker stays Open before permitting HalfOpen recovery probes (> 0).
	OpenTimeout time.Duration
	// HalfOpenMaxProbes is the maximum number of concurrent probe calls allowed while HalfOpen (>= 1).
	HalfOpenMaxProbes int
	// HalfOpenSuccessThreshold is the number of successful probes in HalfOpen required to close the breaker (>= 1).
	HalfOpenSuccessThreshold int
	// Classifier determines whether an error counts as a downstream failure, caller cancellation,
	// or local rejection (defaults to DefaultClassifier).
	Classifier ClassifierFunc
	// PanicPolicy controls whether panics re-panic after probe/slot cleanup (PanicRePanic, default)
	// or return *PanicError (PanicReturnError).
	PanicPolicy PanicPolicy
	// PanicTripsBreaker controls whether a panic inside the callback counts as a downstream failure
	// for breaker tripping (default false: probe slot is still released cleanly without leaking capacity).
	PanicTripsBreaker bool
	// Clock provides time readings (defaults to SystemClock).
	Clock Clock
	// Hooks receives OnBreakerStateChange and OnAdmissionRejected outside internal locks.
	Hooks Hooks
}

// DefaultCircuitBreakerConfig returns a validated CircuitBreakerConfig with safe defaults:
//   - ConsecutiveFailureThreshold: 5
//   - FailureRateThreshold: 0.5 (50%) over ObservationWindow: 10s (10 buckets) with MinSamples: 10
//   - OpenTimeout: 5s
//   - HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 2
func DefaultCircuitBreakerConfig(name string) CircuitBreakerConfig {
	if name == "" {
		name = "default-circuit-breaker"
	}
	return CircuitBreakerConfig{
		Name:                        name,
		ConsecutiveFailureThreshold: 5,
		FailureRateThreshold:        0.5,
		MinSamples:                  10,
		ObservationWindow:           10 * time.Second,
		BucketCount:                 10,
		OpenTimeout:                 5 * time.Second,
		HalfOpenMaxProbes:           1,
		HalfOpenSuccessThreshold:    2,
		Classifier:                  DefaultClassifier,
		PanicPolicy:                 PanicRePanic,
		Clock:                       SystemClock(),
	}
}

// Validate checks CircuitBreakerConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *CircuitBreakerConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil CircuitBreakerConfig", ErrInvalidConfig)
	}
	if cfg.ConsecutiveFailureThreshold < 0 {
		return fmt.Errorf("%w: ConsecutiveFailureThreshold must be >= 0, got %d", ErrInvalidConfig, cfg.ConsecutiveFailureThreshold)
	}
	if math.IsNaN(cfg.FailureRateThreshold) || math.IsInf(cfg.FailureRateThreshold, 0) || cfg.FailureRateThreshold < 0 || cfg.FailureRateThreshold > 1.0 {
		return fmt.Errorf("%w: FailureRateThreshold must be in [0.0, 1.0], got %v", ErrInvalidConfig, cfg.FailureRateThreshold)
	}
	if cfg.ConsecutiveFailureThreshold == 0 && cfg.FailureRateThreshold == 0 {
		return fmt.Errorf("%w: at least one of ConsecutiveFailureThreshold > 0 or FailureRateThreshold > 0 is required", ErrInvalidConfig)
	}
	if cfg.FailureRateThreshold > 0 && cfg.MinSamples == 0 {
		cfg.MinSamples = 10
	}
	if cfg.MinSamples < 0 || (cfg.FailureRateThreshold > 0 && cfg.MinSamples < 1) {
		return fmt.Errorf("%w: MinSamples must be >= 1 when FailureRateThreshold > 0, got %d", ErrInvalidConfig, cfg.MinSamples)
	}
	if cfg.ObservationWindow == 0 {
		cfg.ObservationWindow = 10 * time.Second
	}
	if cfg.ObservationWindow < time.Millisecond {
		return fmt.Errorf("%w: ObservationWindow must be >= 1ms, got %v", ErrInvalidConfig, cfg.ObservationWindow)
	}
	if cfg.BucketCount == 0 {
		cfg.BucketCount = 10
	}
	if cfg.BucketCount < 1 || cfg.BucketCount > 120 {
		return fmt.Errorf("%w: BucketCount must be in [1, 120], got %d", ErrInvalidConfig, cfg.BucketCount)
	}
	if cfg.OpenTimeout <= 0 {
		return fmt.Errorf("%w: OpenTimeout must be > 0, got %v", ErrInvalidConfig, cfg.OpenTimeout)
	}
	if cfg.HalfOpenMaxProbes < 1 {
		return fmt.Errorf("%w: HalfOpenMaxProbes must be >= 1, got %d", ErrInvalidConfig, cfg.HalfOpenMaxProbes)
	}
	if cfg.HalfOpenSuccessThreshold < 1 {
		return fmt.Errorf("%w: HalfOpenSuccessThreshold must be >= 1, got %d", ErrInvalidConfig, cfg.HalfOpenSuccessThreshold)
	}
	if cfg.Classifier == nil {
		cfg.Classifier = DefaultClassifier
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Name == "" {
		cfg.Name = "circuit-breaker"
	}
	return nil
}

// ============================================================================
// 2. CircuitBreaker Implementation & Generation-Fenced BreakerLease
// ============================================================================

// BreakerSnapshot captures point-in-time state and accounting for a CircuitBreaker.
type BreakerSnapshot struct {
	Name                    string        `json:"name"`
	State                   BreakerState  `json:"state"`
	Generation              uint64        `json:"generation"`
	InFlight                int           `json:"in_flight"`
	HalfOpenInFlightProbes  int           `json:"half_open_in_flight_probes"`
	HalfOpenSuccesses       int           `json:"half_open_successes"`
	ConsecutiveFailures     int           `json:"consecutive_failures"`
	ConsecutiveSuccesses    int           `json:"consecutive_successes"`
	WindowSuccesses         uint64        `json:"window_successes"`
	WindowFailures          uint64        `json:"window_failures"`
	WindowSamples           uint64        `json:"window_samples"`
	WindowFailureRate       float64       `json:"window_failure_rate"`
	OpenedAt                time.Time     `json:"opened_at,omitempty"`
	RemainingOpenCooldown   time.Duration `json:"remaining_open_cooldown"`
	CallsAllowedTotal       uint64        `json:"calls_allowed_total"`
	CallsRejectedTotal      uint64        `json:"calls_rejected_total"`
	DownstreamSuccessTotal  uint64        `json:"downstream_success_total"`
	DownstreamFailureTotal  uint64        `json:"downstream_failure_total"`
	CallerCanceledIgnored   uint64        `json:"caller_canceled_ignored_total"`
	LocalRejectedIgnored    uint64        `json:"local_rejected_ignored_total"`
	StaleCompletionsIgnored uint64        `json:"stale_completions_ignored_total"`
	TransitionsTotal        uint64        `json:"transitions_total"`
	PanicsTotal             uint64        `json:"panics_total"`
}

// CircuitBreaker isolates a failing dependency using a generation-fenced
// Closed -> Open -> HalfOpen state machine.
//
// Scope & Process Restart Contract:
//   - State is scoped to this CircuitBreaker instance in memory.
//   - On process restart (or newly constructed instance), the breaker starts in
//     BreakerClosed with Generation == 1 and an empty observation window.
type CircuitBreaker struct {
	cfg CircuitBreakerConfig

	mu                      sync.Mutex
	closed                  bool
	state                   BreakerState
	generation              uint64
	inFlight                int
	halfOpenInFlight        int
	halfOpenSuccesses       int
	consecutiveFailures     int
	consecutiveSuccesses    int
	openedAt                time.Time
	window                  slidingWindow
	callsAllowedTotal       uint64
	callsRejectedTotal      uint64
	downstreamSuccessTotal  uint64
	downstreamFailureTotal  uint64
	callerCanceledIgnored   uint64
	localRejectedIgnored    uint64
	staleCompletionsIgnored uint64
	transitionsTotal        uint64
	panicsTotal             uint64
}

// BreakerLease represents an admitted execution on a CircuitBreaker bound to the
// exact generation in which it was admitted. Callers using Acquire directly must
// call Release exactly once when the attempt finishes.
type BreakerLease struct {
	cb       *CircuitBreaker
	gen      uint64
	isProbe  bool
	released atomic.Bool
}

// Generation returns the breaker generation in which this lease was admitted.
func (l *BreakerLease) Generation() uint64 {
	if l == nil {
		return 0
	}
	return l.gen
}

// IsProbe reports whether this lease was admitted as a HalfOpen recovery probe.
func (l *BreakerLease) IsProbe() bool {
	if l == nil {
		return false
	}
	return l.isProbe
}

// Release records the completion of the admitted attempt against the CircuitBreaker
// if and only if the breaker is still in the same generation. It is idempotent.
func (l *BreakerLease) Release(err error) {
	if l == nil || l.cb == nil {
		return
	}
	if !l.released.CompareAndSwap(false, true) {
		return
	}
	l.cb.completeLease(l.gen, l.isProbe, err, false)
}

// NewCircuitBreaker validates cfg and returns an initialized CircuitBreaker in BreakerClosed state.
func NewCircuitBreaker(cfg CircuitBreakerConfig) (*CircuitBreaker, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &CircuitBreaker{
		cfg:        cfg,
		state:      BreakerClosed,
		generation: 1,
		window:     newSlidingWindow(cfg.ObservationWindow, cfg.BucketCount),
	}, nil
}

// Name returns the breaker's configured name.
func (cb *CircuitBreaker) Name() string {
	return cb.cfg.Name
}

// State returns the current BreakerState, advancing Open -> HalfOpen if OpenTimeout has elapsed.
func (cb *CircuitBreaker) State() BreakerState {
	now := cb.cfg.Clock.Now()
	cb.mu.Lock()
	trans := cb.maybeAdvanceOpenLocked(now)
	st := cb.state
	cb.mu.Unlock()
	if trans != nil {
		safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
	}
	return st
}

// Reset administratively resets the CircuitBreaker to BreakerClosed, advancing
// the generation counter so any in-flight calls from prior state cannot corrupt
// the fresh Closed window.
func (cb *CircuitBreaker) Reset() {
	now := cb.cfg.Clock.Now()
	var trans *BreakerTransitionEvent
	cb.mu.Lock()
	from := cb.state
	cb.generation++
	cb.state = BreakerClosed
	cb.halfOpenInFlight = 0
	cb.halfOpenSuccesses = 0
	cb.consecutiveFailures = 0
	cb.consecutiveSuccesses = 0
	cb.openedAt = time.Time{}
	cb.window.reset()
	if from != BreakerClosed {
		cb.transitionsTotal++
		trans = &BreakerTransitionEvent{
			Name:       cb.cfg.Name,
			From:       from,
			To:         BreakerClosed,
			Generation: cb.generation,
			Reason:     "manual_reset",
			Timestamp:  now,
		}
	}
	cb.mu.Unlock()
	if trans != nil {
		safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
	}
}

// Shutdown marks the CircuitBreaker closed to new admissions and waits for active
// in-flight calls to complete or ctx to expire.
func (cb *CircuitBreaker) Shutdown(ctx context.Context) error {
	cb.mu.Lock()
	cb.closed = true
	cb.mu.Unlock()

	for {
		cb.mu.Lock()
		active := cb.inFlight
		cb.mu.Unlock()
		if active == 0 {
			return nil
		}
		if err := cb.cfg.Clock.Sleep(ctx, 2*time.Millisecond); err != nil {
			return fmt.Errorf("%w: circuit breaker %q has %d in-flight call(s): %v",
				ErrUncooperativeCallback, cb.cfg.Name, active, err)
		}
	}
}

func (cb *CircuitBreaker) maybeAdvanceOpenLocked(now time.Time) *BreakerTransitionEvent {
	if cb.state == BreakerOpen && !cb.openedAt.IsZero() && now.Sub(cb.openedAt) >= cb.cfg.OpenTimeout {
		return cb.transitionLocked(BreakerHalfOpen, "open_timeout_elapsed", now)
	}
	return nil
}

func (cb *CircuitBreaker) transitionLocked(to BreakerState, reason string, now time.Time) *BreakerTransitionEvent {
	from := cb.state
	cb.generation++
	cb.state = to
	cb.halfOpenInFlight = 0
	cb.halfOpenSuccesses = 0
	cb.consecutiveFailures = 0
	cb.consecutiveSuccesses = 0
	if to == BreakerOpen {
		cb.openedAt = now
	} else if to == BreakerClosed {
		cb.openedAt = time.Time{}
		cb.window.reset()
	}
	if from == to {
		return nil
	}
	cb.transitionsTotal++
	return &BreakerTransitionEvent{
		Name:       cb.cfg.Name,
		From:       from,
		To:         to,
		Generation: cb.generation,
		Reason:     reason,
		Timestamp:  now,
	}
}

func (cb *CircuitBreaker) shouldTripLocked(now time.Time) (bool, string) {
	if cb.cfg.ConsecutiveFailureThreshold > 0 && cb.consecutiveFailures >= cb.cfg.ConsecutiveFailureThreshold {
		return true, "consecutive_failure_threshold_reached"
	}
	if cb.cfg.FailureRateThreshold > 0 {
		succs, fails := cb.window.totals(now)
		total := succs + fails
		if total >= uint64(cb.cfg.MinSamples) && total > 0 {
			rate := float64(fails) / float64(total)
			if rate >= cb.cfg.FailureRateThreshold {
				return true, "window_failure_rate_threshold_reached"
			}
		}
	}
	return false, ""
}

// Acquire checks whether a call is permitted by the CircuitBreaker and returns a
// generation-fenced *BreakerLease if admitted.
//
// If caller ctx is already canceled, Acquire returns ctx.Err() without affecting
// breaker health or consuming probe capacity.
func (cb *CircuitBreaker) Acquire(ctx context.Context) (*BreakerLease, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			cb.mu.Lock()
			cb.callerCanceledIgnored++
			cb.mu.Unlock()
			return nil, err
		}
	}

	now := cb.cfg.Clock.Now()
	var trans *BreakerTransitionEvent
	var rejected bool
	var inFlightSnap int

	cb.mu.Lock()
	if cb.closed {
		cb.mu.Unlock()
		return nil, ErrClosed
	}

	trans = cb.maybeAdvanceOpenLocked(now)

	switch cb.state {
	case BreakerOpen:
		cb.callsRejectedTotal++
		rejected = true
		inFlightSnap = cb.inFlight
	case BreakerHalfOpen:
		// Bound concurrent probes by BOTH HalfOpenMaxProbes and the remaining
		// successes needed to close the breaker so extra callers never stampede
		// a recovering service.
		remNeeded := cb.cfg.HalfOpenSuccessThreshold - cb.halfOpenSuccesses
		if remNeeded < 1 {
			remNeeded = 1
		}
		maxAllowedInFlight := cb.cfg.HalfOpenMaxProbes
		if remNeeded < maxAllowedInFlight {
			maxAllowedInFlight = remNeeded
		}
		if cb.halfOpenInFlight >= maxAllowedInFlight {
			cb.callsRejectedTotal++
			rejected = true
			inFlightSnap = cb.inFlight
			break
		}
		cb.halfOpenInFlight++
		cb.inFlight++
		cb.callsAllowedTotal++
		lease := &BreakerLease{
			cb:      cb,
			gen:     cb.generation,
			isProbe: true,
		}
		cb.mu.Unlock()
		if trans != nil {
			safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
		}
		return lease, nil

	case BreakerClosed:
		cb.inFlight++
		cb.callsAllowedTotal++
		lease := &BreakerLease{
			cb:      cb,
			gen:     cb.generation,
			isProbe: false,
		}
		cb.mu.Unlock()
		if trans != nil {
			safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
		}
		return lease, nil
	}
	cb.mu.Unlock()

	if trans != nil {
		safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
	}
	if rejected {
		safeCallHook(cb.cfg.Hooks.OnAdmissionRejected, AdmissionRejectedEvent{
			PolicyName: cb.cfg.Name,
			InFlight:   inFlightSnap,
			Reason:     ErrCircuitOpen,
		})
		return nil, ErrCircuitOpen
	}
	return nil, ErrCircuitOpen
}

func (cb *CircuitBreaker) completeLease(leaseGen uint64, isProbe bool, err error, panicked bool) {
	now := cb.cfg.Clock.Now()
	var trans *BreakerTransitionEvent

	cb.mu.Lock()
	if cb.inFlight > 0 {
		cb.inFlight--
	}
	if panicked {
		cb.panicsTotal++
	}

	// Generation fence: if the breaker transitioned to a newer generation while this
	// call was in flight, ignore its completion so stale calls from an earlier epoch
	// never corrupt HalfOpen recovery or current Closed window metrics.
	if leaseGen != cb.generation {
		cb.staleCompletionsIgnored++
		cb.mu.Unlock()
		return
	}

	if panicked {
		if isProbe && cb.state == BreakerHalfOpen && cb.halfOpenInFlight > 0 {
			cb.halfOpenInFlight--
		}
		if cb.cfg.PanicTripsBreaker {
			cb.downstreamFailureTotal++
			if cb.state == BreakerHalfOpen {
				trans = cb.transitionLocked(BreakerOpen, "half_open_probe_panicked", now)
			} else if cb.state == BreakerClosed {
				cb.consecutiveSuccesses = 0
				cb.consecutiveFailures++
				cb.window.record(now, false)
				if trip, reason := cb.shouldTripLocked(now); trip {
					trans = cb.transitionLocked(BreakerOpen, reason, now)
				}
			}
		}
		cb.mu.Unlock()
		if trans != nil {
			safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
		}
		return
	}

	cls := cb.cfg.Classifier(err)

	// Separate caller cancellation and local rejections from downstream health.
	if cls.CallerCanceled {
		cb.callerCanceledIgnored++
		if isProbe && cb.state == BreakerHalfOpen && cb.halfOpenInFlight > 0 {
			cb.halfOpenInFlight--
		}
		cb.mu.Unlock()
		return
	}
	if cls.LocalRejection || !cls.AffectsBreaker {
		cb.localRejectedIgnored++
		if isProbe && cb.state == BreakerHalfOpen && cb.halfOpenInFlight > 0 {
			cb.halfOpenInFlight--
		}
		cb.mu.Unlock()
		return
	}

	if !cls.BreakerFailure {
		// Downstream success
		cb.downstreamSuccessTotal++
		switch cb.state {
		case BreakerClosed:
			cb.consecutiveFailures = 0
			cb.consecutiveSuccesses++
			cb.window.record(now, true)
		case BreakerHalfOpen:
			if cb.halfOpenInFlight > 0 {
				cb.halfOpenInFlight--
			}
			cb.consecutiveFailures = 0
			cb.consecutiveSuccesses++
			cb.halfOpenSuccesses++
			if cb.halfOpenSuccesses >= cb.cfg.HalfOpenSuccessThreshold {
				trans = cb.transitionLocked(BreakerClosed, "half_open_probes_succeeded", now)
			}
		}
	} else {
		// Downstream failure
		cb.downstreamFailureTotal++
		switch cb.state {
		case BreakerClosed:
			cb.consecutiveSuccesses = 0
			cb.consecutiveFailures++
			cb.window.record(now, false)
			if trip, reason := cb.shouldTripLocked(now); trip {
				trans = cb.transitionLocked(BreakerOpen, reason, now)
			}
		case BreakerHalfOpen:
			if cb.halfOpenInFlight > 0 {
				cb.halfOpenInFlight--
			}
			trans = cb.transitionLocked(BreakerOpen, "half_open_probe_failed", now)
		}
	}
	cb.mu.Unlock()

	if trans != nil {
		safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
	}
}

// Execute runs fn under the protection of the CircuitBreaker.
// Probe and in-flight accounting are cleaned up even if fn panics.
func (cb *CircuitBreaker) Execute(ctx context.Context, fn func(ctx context.Context) error) error {
	_, err := ExecuteBreakerValue(cb, ctx, func(execCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(execCtx)
	})
	return err
}

// ExecuteBreakerValue runs a typed callback fn under the CircuitBreaker.
func ExecuteBreakerValue[T any](cb *CircuitBreaker, ctx context.Context, fn func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	lease, err := cb.Acquire(ctx)
	if err != nil {
		return zero, err
	}

	val, callErr, pVal, panicked := invokeRetryCallback(ctx, fn)
	if panicked {
		if lease.released.CompareAndSwap(false, true) {
			cb.completeLease(lease.gen, lease.isProbe, nil, true)
		}
		safeCallHook(cb.cfg.Hooks.OnPanic, PanicEvent{
			Operation: cb.cfg.Name,
			Attempt:   1,
			Value:     pVal,
		})
		if cb.cfg.PanicPolicy == PanicRePanic {
			panic(pVal)
		}
		return zero, &PanicError{
			Operation: cb.cfg.Name,
			Attempt:   1,
			Value:     pVal,
			Stack:     debug.Stack(),
		}
	}

	// Distinguish caller cancellation from downstream timeout: if callErr is context.Canceled
	// or if caller ctx was canceled, mark it accordingly.
	effectiveErr := callErr
	if callErr != nil && ctx.Err() == context.Canceled {
		effectiveErr = context.Canceled
	}
	lease.Release(effectiveErr)
	return val, callErr
}

// Snapshot returns an atomic point-in-time snapshot of the CircuitBreaker's state and metrics.
func (cb *CircuitBreaker) Snapshot() BreakerSnapshot {
	now := cb.cfg.Clock.Now()
	cb.mu.Lock()
	trans := cb.maybeAdvanceOpenLocked(now)
	succs, fails := cb.window.totals(now)
	total := succs + fails
	var rate float64
	if total > 0 {
		rate = float64(fails) / float64(total)
	}
	var remCooldown time.Duration
	if cb.state == BreakerOpen && !cb.openedAt.IsZero() {
		elapsed := now.Sub(cb.openedAt)
		if elapsed < cb.cfg.OpenTimeout {
			remCooldown = cb.cfg.OpenTimeout - elapsed
		}
	}
	snap := BreakerSnapshot{
		Name:                    cb.cfg.Name,
		State:                   cb.state,
		Generation:              cb.generation,
		InFlight:                cb.inFlight,
		HalfOpenInFlightProbes:  cb.halfOpenInFlight,
		HalfOpenSuccesses:       cb.halfOpenSuccesses,
		ConsecutiveFailures:     cb.consecutiveFailures,
		ConsecutiveSuccesses:    cb.consecutiveSuccesses,
		WindowSuccesses:         succs,
		WindowFailures:          fails,
		WindowSamples:           total,
		WindowFailureRate:       rate,
		OpenedAt:                cb.openedAt,
		RemainingOpenCooldown:   remCooldown,
		CallsAllowedTotal:       cb.callsAllowedTotal,
		CallsRejectedTotal:      cb.callsRejectedTotal,
		DownstreamSuccessTotal:  cb.downstreamSuccessTotal,
		DownstreamFailureTotal:  cb.downstreamFailureTotal,
		CallerCanceledIgnored:   cb.callerCanceledIgnored,
		LocalRejectedIgnored:    cb.localRejectedIgnored,
		StaleCompletionsIgnored: cb.staleCompletionsIgnored,
		TransitionsTotal:        cb.transitionsTotal,
		PanicsTotal:             cb.panicsTotal,
	}
	cb.mu.Unlock()
	if trans != nil {
		safeCallHook(cb.cfg.Hooks.OnBreakerStateChange, *trans)
	}
	return snap
}

func (cb *CircuitBreaker) isIdleAndHealthy(now time.Time) bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	_ = cb.maybeAdvanceOpenLocked(now)
	if cb.state != BreakerClosed || cb.inFlight > 0 || cb.consecutiveFailures > 0 {
		return false
	}
	_, fails := cb.window.totals(now)
	return fails == 0
}

// ============================================================================
// 3. Bounded KeyedCircuitBreakers Registry
// ============================================================================

// KeyOverflowPolicy governs what happens when a keyed registry reaches MaxKeys
// and all existing keys are actively constrained/protecting.
type KeyOverflowPolicy string

const (
	// OverflowSharedPolicy routes new keys beyond MaxKeys through a shared
	// fallback policy instance so active per-key protection is never evicted
	// and memory remains strictly bounded.
	OverflowSharedPolicy KeyOverflowPolicy = "shared_policy"
	// OverflowReject rejects requests for new unknown keys with ErrKeyRegistrySaturated
	// when all MaxKeys slots are actively protecting.
	OverflowReject KeyOverflowPolicy = "reject"
)

// KeyedCircuitBreakersConfig configures a bounded per-key CircuitBreaker registry.
type KeyedCircuitBreakersConfig struct {
	MaxKeys        int
	IdleTTL        time.Duration
	OverflowPolicy KeyOverflowPolicy
	Template       CircuitBreakerConfig
}

type keyedBreakerEntry struct {
	breaker  *CircuitBreaker
	lastUsed time.Time
}

// KeyedCircuitBreakers manages a bounded map of per-key CircuitBreakers.
// Active breakers (Open, HalfOpen, in-flight > 0, or non-zero window failures)
// are never evicted by untrusted key churn.
type KeyedCircuitBreakers struct {
	cfg             KeyedCircuitBreakersConfig
	mu              sync.Mutex
	closed          bool
	entries         map[string]*keyedBreakerEntry
	overflowBreaker *CircuitBreaker
	evictionsTotal  uint64
	overflowTotal   uint64
}

// NewKeyedCircuitBreakers validates cfg and constructs a bounded KeyedCircuitBreakers registry.
func NewKeyedCircuitBreakers(cfg KeyedCircuitBreakersConfig) (*KeyedCircuitBreakers, error) {
	if cfg.MaxKeys == 0 {
		cfg.MaxKeys = 1024
	}
	if cfg.MaxKeys < 1 {
		return nil, fmt.Errorf("%w: KeyedCircuitBreakersConfig.MaxKeys must be >= 1, got %d", ErrInvalidConfig, cfg.MaxKeys)
	}
	if cfg.IdleTTL == 0 {
		cfg.IdleTTL = 10 * time.Minute
	}
	if cfg.IdleTTL < 0 {
		return nil, fmt.Errorf("%w: KeyedCircuitBreakersConfig.IdleTTL must be >= 0", ErrInvalidConfig)
	}
	switch cfg.OverflowPolicy {
	case "":
		cfg.OverflowPolicy = OverflowSharedPolicy
	case OverflowSharedPolicy, OverflowReject:
	default:
		return nil, fmt.Errorf("%w: unknown KeyOverflowPolicy %q", ErrInvalidConfig, cfg.OverflowPolicy)
	}
	if err := cfg.Template.Validate(); err != nil {
		return nil, err
	}
	ovCfg := cfg.Template
	ovCfg.Name = cfg.Template.Name + ":__overflow__"
	ovBreaker, err := NewCircuitBreaker(ovCfg)
	if err != nil {
		return nil, err
	}
	return &KeyedCircuitBreakers{
		cfg:             cfg,
		entries:         make(map[string]*keyedBreakerEntry),
		overflowBreaker: ovBreaker,
	}, nil
}

func (kb *KeyedCircuitBreakers) getOrCreate(key string) (*CircuitBreaker, error) {
	now := kb.cfg.Template.Clock.Now()
	kb.mu.Lock()
	defer kb.mu.Unlock()
	if kb.closed {
		return nil, ErrClosed
	}
	if ent, ok := kb.entries[key]; ok {
		ent.lastUsed = now
		return ent.breaker, nil
	}

	if len(kb.entries) >= kb.cfg.MaxKeys {
		// Evict at most one idle & healthy breaker (prefer expired IdleTTL, otherwise oldest lastUsed).
		var victimKey string
		var victimTime time.Time
		for k, ent := range kb.entries {
			if !ent.breaker.isIdleAndHealthy(now) {
				continue
			}
			if kb.cfg.IdleTTL > 0 && now.Sub(ent.lastUsed) >= kb.cfg.IdleTTL {
				victimKey = k
				break
			}
			if victimKey == "" || ent.lastUsed.Before(victimTime) {
				victimKey = k
				victimTime = ent.lastUsed
			}
		}
		if victimKey != "" {
			delete(kb.entries, victimKey)
			kb.evictionsTotal++
		} else {
			kb.overflowTotal++
			if kb.cfg.OverflowPolicy == OverflowReject {
				return nil, ErrKeyRegistrySaturated
			}
			return kb.overflowBreaker, nil
		}
	}

	bCfg := kb.cfg.Template
	bCfg.Name = kb.cfg.Template.Name + ":" + key
	cb, err := NewCircuitBreaker(bCfg)
	if err != nil {
		return nil, err
	}
	kb.entries[key] = &keyedBreakerEntry{
		breaker:  cb,
		lastUsed: now,
	}
	return cb, nil
}

// Execute runs fn under the CircuitBreaker for key.
func (kb *KeyedCircuitBreakers) Execute(ctx context.Context, key string, fn func(ctx context.Context) error) error {
	cb, err := kb.getOrCreate(key)
	if err != nil {
		return err
	}
	return cb.Execute(ctx, fn)
}

// Stats returns key count, eviction count, and overflow count for the registry.
func (kb *KeyedCircuitBreakers) Stats() (activeKeys int, evictions uint64, overflows uint64) {
	kb.mu.Lock()
	defer kb.mu.Unlock()
	return len(kb.entries), kb.evictionsTotal, kb.overflowTotal
}
