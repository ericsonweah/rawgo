package resilience

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. Sentinel Errors
// ============================================================================

var (
	// ErrInvalidConfig indicates that a policy configuration failed validation.
	ErrInvalidConfig = errors.New("resilience: invalid configuration")
	// ErrClosed indicates that the policy or pipeline has been shut down.
	ErrClosed = errors.New("resilience: policy is closed")
	// ErrCircuitOpen indicates that the circuit breaker is open or half-open probe capacity is full.
	ErrCircuitOpen = errors.New("resilience: circuit breaker is open")
	// ErrBulkheadFull indicates that concurrency isolation capacity and waiter queue are full.
	ErrBulkheadFull = errors.New("resilience: bulkhead capacity full")
	// ErrAdmissionTimeout indicates that waiting for a concurrency slot exceeded the allowed wait time.
	ErrAdmissionTimeout = errors.New("resilience: admission wait timed out")
	// ErrRateLimited indicates that a rate limiter rejected the call.
	ErrRateLimited = errors.New("resilience: rate limit exceeded")
	// ErrRateBurstExceeded indicates that the requested token count exceeds the configured burst size.
	ErrRateBurstExceeded = errors.New("resilience: requested tokens exceed rate limiter burst")
	// ErrRateWaitExceeded indicates that the required rate reservation delay exceeds the allowed wait budget.
	ErrRateWaitExceeded = errors.New("resilience: required rate wait exceeds budget")
	// ErrRetryExhausted indicates that all allowed attempts completed without success.
	ErrRetryExhausted = errors.New("resilience: retry attempts exhausted")
	// ErrRetryBudgetExhausted indicates that the shared retry ratio budget denied another retry attempt.
	ErrRetryBudgetExhausted = errors.New("resilience: retry budget exhausted")
	// ErrTimeBudgetExhausted indicates that the overall operation time budget expired or cannot fit the next attempt/delay.
	ErrTimeBudgetExhausted = errors.New("resilience: total time budget exhausted")
	// ErrRetryAfterExceedsBudget indicates that an upstream Retry-After minimum delay exceeds the remaining time budget.
	ErrRetryAfterExceedsBudget = errors.New("resilience: Retry-After delay exceeds remaining time budget")
	// ErrUnsafeReplay indicates that repeating the operation was refused because replay safety is not established.
	ErrUnsafeReplay = errors.New("resilience: automatic replay refused for operation with unsafe or unknown replay contract")
	// ErrUncertainOutcome indicates that an operation may have taken effect before failing (e.g. timeout or connection drop after dispatch).
	ErrUncertainOutcome = errors.New("resilience: operation outcome is uncertain")
	// ErrNestedRetryForbidden indicates that a nested retry loop was rejected by policy.
	ErrNestedRetryForbidden = errors.New("resilience: nested retry execution forbidden")
	// ErrBodyNotReplayable indicates that an outbound HTTP request has a non-nil body without GetBody for retry replay.
	ErrBodyNotReplayable = errors.New("resilience: request body is not replayable (GetBody is nil)")
	// ErrKeyRegistrySaturated indicates that a keyed limiter/breaker registry is at capacity with active entries and configured to reject overflow.
	ErrKeyRegistrySaturated = errors.New("resilience: keyed registry saturated with active entries")
	// ErrUncooperativeCallback indicates that a protected callback ignored context cancellation beyond its deadline.
	ErrUncooperativeCallback = errors.New("resilience: callback ignored context cancellation")
	// ErrNonRetryable marks an error as terminal and ineligible for retry.
	ErrNonRetryable = errors.New("resilience: non-retryable failure")
	// ErrUnauthorized marks an authentication failure (never retried, never trips downstream breaker).
	ErrUnauthorized = errors.New("resilience: unauthorized")
	// ErrForbidden marks an authorization failure (never retried, never trips downstream breaker).
	ErrForbidden = errors.New("resilience: forbidden")
	// ErrValidation marks an input or contract validation failure (never retried, never trips downstream breaker).
	ErrValidation = errors.New("resilience: validation failure")
)

// ============================================================================
// 2. Deterministic Clock & Randomness Abstractions
// ============================================================================

// Clock abstracts time reading and context-aware sleeping so retries, circuit
// breakers, rate limiters, and bulkheads can be tested deterministically without
// relying on wall-clock sleeps.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type systemClock struct{}

// SystemClock returns the standard wall/monotonic clock backed by the time package.
func SystemClock() Clock {
	return systemClock{}
}

func (systemClock) Now() time.Time {
	return time.Now()
}

func (systemClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type fakeSleeper struct {
	id     uint64
	wakeAt time.Time
	ch     chan struct{}
	onWake func()
}

// FakeClock is a concurrency-safe deterministic clock for testing backoff,
// circuit breaker cooldowns, sliding windows, and rate limiter replenishment.
type FakeClock struct {
	mu          sync.Mutex
	now         time.Time
	autoAdvance bool
	nextID      uint64
	sleepers    []*fakeSleeper
	sleeps      []time.Duration
}

// NewFakeClock creates a deterministic clock initialized at start.
// If start.IsZero(), it defaults to 2026-01-01T00:00:00Z.
func NewFakeClock(start time.Time) *FakeClock {
	if start.IsZero() {
		start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return &FakeClock{now: start}
}

// SetAutoAdvance configures whether Sleep calls automatically advance virtual time
// immediately instead of blocking for an external Advance call.
func (fc *FakeClock) SetAutoAdvance(enabled bool) {
	fc.mu.Lock()
	fc.autoAdvance = enabled
	fc.mu.Unlock()
}

// Now returns the current virtual time.
func (fc *FakeClock) Now() time.Time {
	fc.mu.Lock()
	t := fc.now
	fc.mu.Unlock()
	return t
}

// Advance moves the virtual clock forward by d and wakes all sleepers whose
// target wake time is <= the new virtual time in chronological order.
func (fc *FakeClock) Advance(d time.Duration) time.Time {
	fc.mu.Lock()
	if d > 0 {
		fc.now = fc.now.Add(d)
	}
	now := fc.now
	var ready []*fakeSleeper
	remaining := fc.sleepers[:0]
	for _, s := range fc.sleepers {
		if !s.wakeAt.After(now) {
			ready = append(ready, s)
		} else {
			remaining = append(remaining, s)
		}
	}
	fc.sleepers = remaining
	fc.mu.Unlock()

	sort.Slice(ready, func(i, j int) bool {
		if ready[i].wakeAt.Equal(ready[j].wakeAt) {
			return ready[i].id < ready[j].id
		}
		return ready[i].wakeAt.Before(ready[j].wakeAt)
	})
	for _, s := range ready {
		if s.onWake != nil {
			s.onWake()
		}
		close(s.ch)
	}
	return now
}

// Sleep records the requested delay d and either advances immediately (if AutoAdvance
// is enabled) or waits until Advance reaches wakeAt or ctx is canceled.
func (fc *FakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}

	fc.mu.Lock()
	fc.sleeps = append(fc.sleeps, d)
	if fc.autoAdvance {
		target := fc.now.Add(d)
		// If ctx has a deadline earlier than target, only advance up to ctx's deadline
		// so simulated slow operations stop at their context timeout rather than overshooting.
		if dl, ok := ctx.Deadline(); ok && dl.Before(target) {
			if dl.After(fc.now) {
				target = dl
			} else {
				target = fc.now
			}
		}
		fc.now = target
		now := fc.now
		var ready []*fakeSleeper
		remaining := fc.sleepers[:0]
		for _, s := range fc.sleepers {
			if !s.wakeAt.After(now) {
				ready = append(ready, s)
			} else {
				remaining = append(remaining, s)
			}
		}
		fc.sleepers = remaining
		fc.mu.Unlock()
		for _, s := range ready {
			if s.onWake != nil {
				s.onWake()
			}
			close(s.ch)
		}
		return ctx.Err()
	}

	fc.nextID++
	s := &fakeSleeper{
		id:     fc.nextID,
		wakeAt: fc.now.Add(d),
		ch:     make(chan struct{}),
	}
	fc.sleepers = append(fc.sleepers, s)
	fc.mu.Unlock()

	select {
	case <-s.ch:
		return nil
	case <-ctx.Done():
		fc.mu.Lock()
		for i, cur := range fc.sleepers {
			if cur.id == s.id {
				fc.sleepers = append(fc.sleepers[:i], fc.sleepers[i+1:]...)
				break
			}
		}
		fc.mu.Unlock()
		return ctx.Err()
	}
}

type fakeDeadlineContext struct {
	parent   context.Context
	deadline time.Time
	doneCh   chan struct{}
	once     sync.Once
	mu       sync.Mutex
	err      error
}

func (c *fakeDeadlineContext) Deadline() (time.Time, bool) {
	if pDL, ok := c.parent.Deadline(); ok && pDL.Before(c.deadline) {
		return pDL, true
	}
	return c.deadline, true
}

func (c *fakeDeadlineContext) Done() <-chan struct{} {
	return c.doneCh
}

func (c *fakeDeadlineContext) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if pErr := c.parent.Err(); pErr != nil {
		c.finish(pErr)
		return pErr
	}
	return nil
}

func (c *fakeDeadlineContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *fakeDeadlineContext) finish(err error) {
	c.once.Do(func() {
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		c.mu.Unlock()
		close(c.doneCh)
	})
}

// clockWithDeadline derives a context with deadline anchored to clk.
// When clk is a *FakeClock, the deadline triggers deterministically on virtual time
// rather than wall-clock time.Now().
func clockWithDeadline(clk Clock, parent context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	fc, isFake := clk.(*FakeClock)
	if !isFake || fc == nil {
		return context.WithDeadline(parent, deadline)
	}

	if pDL, ok := parent.Deadline(); ok && !pDL.After(deadline) {
		return context.WithCancel(parent)
	}

	ctx := &fakeDeadlineContext{
		parent:   parent,
		deadline: deadline,
		doneCh:   make(chan struct{}),
	}

	if pErr := parent.Err(); pErr != nil {
		ctx.finish(pErr)
		return ctx, func() {}
	}

	fc.mu.Lock()
	if !fc.now.Before(deadline) {
		fc.mu.Unlock()
		ctx.finish(context.DeadlineExceeded)
		return ctx, func() {}
	}
	fc.nextID++
	s := &fakeSleeper{
		id:     fc.nextID,
		wakeAt: deadline,
		ch:     make(chan struct{}),
		onWake: func() {
			ctx.finish(context.DeadlineExceeded)
		},
	}
	fc.sleepers = append(fc.sleepers, s)
	fc.mu.Unlock()

	var stopOnce sync.Once
	removeSleeper := func() {
		fc.mu.Lock()
		for i, cur := range fc.sleepers {
			if cur.id == s.id {
				fc.sleepers = append(fc.sleepers[:i], fc.sleepers[i+1:]...)
				break
			}
		}
		fc.mu.Unlock()
	}

	if parent.Done() != nil {
		go func() {
			select {
			case <-parent.Done():
				removeSleeper()
				ctx.finish(parent.Err())
			case <-ctx.doneCh:
			}
		}()
	}

	cancel := func() {
		stopOnce.Do(func() {
			removeSleeper()
			ctx.finish(context.Canceled)
		})
	}
	return ctx, cancel
}

// Sleeps returns a copy of all sleep durations requested on this FakeClock.
func (fc *FakeClock) Sleeps() []time.Duration {
	fc.mu.Lock()
	out := make([]time.Duration, len(fc.sleeps))
	copy(out, fc.sleeps)
	fc.mu.Unlock()
	return out
}

// PendingSleepers returns the number of goroutines currently blocked in Sleep.
func (fc *FakeClock) PendingSleepers() int {
	fc.mu.Lock()
	n := len(fc.sleepers)
	fc.mu.Unlock()
	return n
}

// RandSource abstracts random number generation for backoff jitter.
type RandSource interface {
	// Float64 returns a uniform random float64 in [0.0, 1.0).
	Float64() float64
	// Int63n returns a uniform random int64 in [0, n).
	Int63n(n int64) int64
}

type xoshiroRand struct {
	mu sync.Mutex
	s  [4]uint64
}

func splitMix64(x *uint64) uint64 {
	*x += 0x9e3779b97f4a7c15
	z := *x
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// NewDeterministicRand returns a concurrency-safe, reproducible xoshiro256** PRNG
// seeded from seed via SplitMix64.
func NewDeterministicRand(seed uint64) RandSource {
	st := seed
	if st == 0 {
		st = 0x853c49e6748fea9b
	}
	r := &xoshiroRand{}
	r.s[0] = splitMix64(&st)
	r.s[1] = splitMix64(&st)
	r.s[2] = splitMix64(&st)
	r.s[3] = splitMix64(&st)
	return r
}

// DefaultRand returns a concurrency-safe PRNG seeded from crypto/rand.
func DefaultRand() RandSource {
	var b [8]byte
	_, _ = rand.Read(b[:])
	seed := binary.LittleEndian.Uint64(b[:])
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	return NewDeterministicRand(seed)
}

func (r *xoshiroRand) nextUint64() uint64 {
	r.mu.Lock()
	result := bits.RotateLeft64(r.s[1]*5, 7) * 9
	t := r.s[1] << 17
	r.s[2] ^= r.s[0]
	r.s[3] ^= r.s[1]
	r.s[1] ^= r.s[2]
	r.s[0] ^= r.s[3]
	r.s[2] ^= t
	r.s[3] = bits.RotateLeft64(r.s[3], 45)
	r.mu.Unlock()
	return result
}

func (r *xoshiroRand) Float64() float64 {
	return float64(r.nextUint64()>>11) / (1 << 53)
}

func (r *xoshiroRand) Int63n(n int64) int64 {
	if n <= 0 {
		return 0
	}
	un := uint64(n)
	if un&(un-1) == 0 {
		return int64(r.nextUint64() & (un - 1))
	}
	max := ^uint64(0) - (^uint64(0) % un)
	for {
		v := r.nextUint64()
		if v < max {
			return int64(v % un)
		}
	}
}

// ============================================================================
// 3. Three-Axis Outcome, Eligibility, and Replay Taxonomy
// ============================================================================

// EffectKnowledge describes what is actually known about whether an operation
// mutated downstream state or produced side effects before failing.
type EffectKnowledge string

const (
	// EffectUnknown indicates no explicit effect classification was supplied;
	// after an operation is invoked/dispatched, unknown effects are treated
	// conservatively as EffectUncertain.
	EffectUnknown EffectKnowledge = "unknown"
	// EffectNotStarted indicates the operation definitely did not start executing
	// against the downstream target (e.g., rejected locally by bulkhead/rate/breaker
	// or canceled prior to dispatch).
	EffectNotStarted EffectKnowledge = "not_started"
	// EffectRejectedNoSideEffects indicates the downstream target explicitly
	// rejected the request prior to committing side effects (e.g. 429 or pre-admission 503).
	EffectRejectedNoSideEffects EffectKnowledge = "rejected_no_side_effects"
	// EffectCommitted indicates the operation took effect on the target (even if
	// the response was subsequently lost or partially read).
	EffectCommitted EffectKnowledge = "committed"
	// EffectUncertain indicates the operation was dispatched or started executing,
	// and a timeout, connection reset, or missing response prevents knowing locally
	// whether downstream side effects committed.
	EffectUncertain EffectKnowledge = "uncertain"
)

// IsSafeWithoutReplayAuth reports whether the effect guarantees no uncommitted
// or duplicate side effects occurred (i.e. EffectNotStarted or EffectRejectedNoSideEffects).
func (e EffectKnowledge) IsSafeWithoutReplayAuth() bool {
	return e == EffectNotStarted || e == EffectRejectedNoSideEffects
}

// RetryEligibility describes whether the observed result is a transient failure
// candidate for retry (independent of whether repeating the operation is safe).
type RetryEligibility string

const (
	EligibleNo  RetryEligibility = "non_retryable"
	EligibleYes RetryEligibility = "retryable"
)

// ReplayMode governs when a retryer is authorized to repeat an operation after
// a retry-eligible failure.
type ReplayMode string

const (
	// ReplayOnlyIfNotStarted is the safe default. It permits repeating an operation
	// ONLY when the failed attempt's EffectKnowledge is EffectNotStarted or
	// EffectRejectedNoSideEffects. If the outcome is EffectUncertain or EffectCommitted,
	// automatic replay is refused with ErrUnsafeReplay and ErrUncertainOutcome.
	ReplayOnlyIfNotStarted ReplayMode = "only_if_not_started"
	// ReplayIdempotent authorizes repeating the operation even when the prior
	// attempt's outcome is EffectUncertain (e.g., pure reads or naturally idempotent writes).
	ReplayIdempotent ReplayMode = "idempotent"
	// ReplayDeduplicated authorizes repeating a non-idempotent operation across
	// EffectUncertain ONLY when accompanied by a valid DeduplicationContract whose
	// VerifiedServerContract field is true.
	ReplayDeduplicated ReplayMode = "deduplicated"
	// ReplayNever disables all retry replays regardless of error or effect.
	ReplayNever ReplayMode = "never"
)

// DeduplicationContract represents an explicit external deduplication agreement
// between the caller and the downstream receiver.
//
// An idempotency key string by itself does NOT authorize automatic replay of
// uncertain outcomes; VerifiedServerContract must be explicitly set to true and
// Scope must identify the deduplication boundary.
type DeduplicationContract struct {
	Key                    string
	Scope                  string
	VerifiedServerContract bool
}

// IsValid reports whether the contract has a non-empty Key, non-empty Scope,
// and explicit confirmation that the downstream server enforces deduplication.
func (dc DeduplicationContract) IsValid() bool {
	return strings.TrimSpace(dc.Key) != "" &&
		strings.TrimSpace(dc.Scope) != "" &&
		dc.VerifiedServerContract
}

// StopReason explains why a retry loop or resilience pipeline terminated.
type StopReason string

const (
	StopSucceeded              StopReason = "succeeded"
	StopAttemptLimitReached    StopReason = "attempt_limit_reached"
	StopNonRetryable           StopReason = "non_retryable"
	StopUnsafeReplay           StopReason = "unsafe_replay"
	StopUncertainOutcome       StopReason = "uncertain_outcome"
	StopRetryBudgetExhausted   StopReason = "retry_budget_exhausted"
	StopTimeBudgetExhausted    StopReason = "time_budget_exhausted"
	StopRetryAfterExceedsBudget StopReason = "retry_after_exceeds_budget"
	StopCallerCanceled         StopReason = "caller_canceled"
	StopLocalAdmissionRejected StopReason = "local_admission_rejected"
	StopNestedRetrySuppressed  StopReason = "nested_retry_suppressed"
	StopPanic                  StopReason = "panic"
)

// Classification captures the three orthogonal decisions about a completed attempt
// plus circuit breaker accounting metadata.
type Classification struct {
	Eligibility    RetryEligibility
	Effect         EffectKnowledge
	RetryAfter     time.Duration
	AffectsBreaker bool
	BreakerFailure bool
	LocalRejection bool
	CallerCanceled bool
	Reason         string
	ReconcileHint  string
}

// ClassifierFunc classifies an attempt outcome error.
type ClassifierFunc func(err error) Classification

// ============================================================================
// 4. Error Annotations & Attempt Context Phase Tracking
// ============================================================================

type annotatedError struct {
	err            error
	hasEffect      bool
	effect         EffectKnowledge
	hasEligibility bool
	eligibility    RetryEligibility
	retryAfter     time.Duration
	reconcileHint  string
	affectsBreaker *bool
}

func (e *annotatedError) Error() string {
	if e.err == nil {
		return "resilience: annotated error"
	}
	return e.err.Error()
}

func (e *annotatedError) Unwrap() error {
	return e.err
}

// MarkEffect wraps err with explicit EffectKnowledge about whether the operation took effect.
func MarkEffect(err error, effect EffectKnowledge) error {
	if err == nil {
		return nil
	}
	return &annotatedError{
		err:       err,
		hasEffect: true,
		effect:    effect,
	}
}

// MarkNotStarted wraps err to indicate that the operation failed before starting
// any downstream side effects (safe to retry under ReplayOnlyIfNotStarted).
func MarkNotStarted(err error) error {
	return MarkEffect(err, EffectNotStarted)
}

// MarkRejectedNoSideEffects wraps err to indicate that the downstream service
// explicitly rejected the request without committing side effects.
func MarkRejectedNoSideEffects(err error) error {
	return MarkEffect(err, EffectRejectedNoSideEffects)
}

// MarkUncertain wraps err to indicate that the operation was dispatched and its
// effect on downstream state is unknown (e.g., timeout or connection drop waiting
// for response), attaching an optional reconciliation hint.
func MarkUncertain(err error, reconcileHint string) error {
	if err == nil {
		return nil
	}
	return &annotatedError{
		err:            err,
		hasEffect:      true,
		effect:         EffectUncertain,
		hasEligibility: true,
		eligibility:    EligibleYes,
		reconcileHint:  reconcileHint,
	}
}

// MarkCommittedWithLostResponse wraps err to indicate that the operation took
// effect on the downstream system before the response was lost.
func MarkCommittedWithLostResponse(err error, reconcileHint string) error {
	if err == nil {
		return nil
	}
	return &annotatedError{
		err:            err,
		hasEffect:      true,
		effect:         EffectCommitted,
		hasEligibility: true,
		eligibility:    EligibleYes,
		reconcileHint:  reconcileHint,
	}
}

// MarkRetryable wraps err as eligible for retry with the specified EffectKnowledge.
func MarkRetryable(err error, effect EffectKnowledge) error {
	if err == nil {
		return nil
	}
	return &annotatedError{
		err:            err,
		hasEffect:      effect != "",
		effect:         effect,
		hasEligibility: true,
		eligibility:    EligibleYes,
	}
}

// MarkNonRetryable wraps err as terminal/non-retryable with the specified EffectKnowledge.
func MarkNonRetryable(err error, effect EffectKnowledge) error {
	if err == nil {
		return nil
	}
	return &annotatedError{
		err:            err,
		hasEffect:      effect != "",
		effect:         effect,
		hasEligibility: true,
		eligibility:    EligibleNo,
	}
}

// WithRetryAfterDelay attaches an upstream-requested minimum Retry-After delay to err.
func WithRetryAfterDelay(err error, delay time.Duration) error {
	if err == nil {
		return nil
	}
	return &annotatedError{
		err:        err,
		retryAfter: delay,
	}
}

// DefaultClassifier evaluates an error using RawGo's safe outcome rules:
//   - Panics, authentication/authorization errors, validation failures, and non-retryable
//     markers are EligibleNo and do not trip downstream circuit breakers.
//   - Local admission rejections (circuit open, bulkhead full, local rate limit)
//     are EligibleNo, EffectNotStarted, LocalRejection=true, and do not affect
//     circuit breaker health.
//   - Context deadlines, network errors, and unexpected EOFs are EligibleYes and
//     default to EffectUncertain unless explicitly marked EffectNotStarted or
//     EffectRejectedNoSideEffects.
func DefaultClassifier(err error) Classification {
	if err == nil {
		return Classification{
			Eligibility:    EligibleNo,
			Effect:         EffectCommitted,
			AffectsBreaker: true,
			BreakerFailure: false,
			Reason:         "ok",
		}
	}

	var pErr *PanicError
	if errors.As(err, &pErr) {
		return Classification{
			Eligibility:    EligibleNo,
			Effect:         EffectUncertain,
			AffectsBreaker: false,
			BreakerFailure: false,
			Reason:         "panic",
		}
	}

	// Local admission & lifecycle rejections: never retry locally rejected calls
	// and never count them as downstream circuit breaker failures.
	if errors.Is(err, ErrCircuitOpen) ||
		errors.Is(err, ErrBulkheadFull) ||
		errors.Is(err, ErrAdmissionTimeout) ||
		errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrRateBurstExceeded) ||
		errors.Is(err, ErrRateWaitExceeded) ||
		errors.Is(err, ErrAdaptiveThrottled) ||
		errors.Is(err, ErrKeyRegistrySaturated) ||
		errors.Is(err, ErrClosed) {
		return Classification{
			Eligibility:    EligibleNo,
			Effect:         EffectNotStarted,
			AffectsBreaker: false,
			BreakerFailure: false,
			LocalRejection: true,
			Reason:         "local_admission_rejected",
		}
	}

	// Auth, validation, body replayability: terminal client/contract errors.
	if errors.Is(err, ErrUnauthorized) ||
		errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrValidation) ||
		errors.Is(err, ErrBodyNotReplayable) ||
		errors.Is(err, ErrNestedRetryForbidden) {
		return Classification{
			Eligibility:    EligibleNo,
			Effect:         EffectRejectedNoSideEffects,
			AffectsBreaker: false,
			BreakerFailure: false,
			Reason:         "terminal_client_or_contract_error",
		}
	}

	// Collect any explicit annotations along the error chain (outermost wins).
	var (
		hasEffect      bool
		effect         EffectKnowledge
		hasEligibility bool
		eligibility    RetryEligibility
		retryAfter     time.Duration
		reconcileHint  string
		affectsBreaker *bool
	)
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		if ann, ok := cur.(*annotatedError); ok {
			if !hasEffect && ann.hasEffect {
				hasEffect = true
				effect = ann.effect
			}
			if !hasEligibility && ann.hasEligibility {
				hasEligibility = true
				eligibility = ann.eligibility
			}
			if retryAfter == 0 && ann.retryAfter > 0 {
				retryAfter = ann.retryAfter
			}
			if reconcileHint == "" && ann.reconcileHint != "" {
				reconcileHint = ann.reconcileHint
			}
			if affectsBreaker == nil && ann.affectsBreaker != nil {
				affectsBreaker = ann.affectsBreaker
			}
		}
	}

	if errors.Is(err, ErrNonRetryable) {
		hasEligibility = true
		eligibility = EligibleNo
	}
	if errors.Is(err, ErrUncertainOutcome) && !hasEffect {
		hasEffect = true
		effect = EffectUncertain
	}

	// Caller cancellation vs timeout/network errors
	if errors.Is(err, context.Canceled) {
		eff := EffectUncertain
		if hasEffect {
			eff = effect
		}
		return Classification{
			Eligibility:    EligibleNo,
			Effect:         eff,
			RetryAfter:     retryAfter,
			AffectsBreaker: false,
			BreakerFailure: false,
			CallerCanceled: true,
			Reason:         "context_canceled",
			ReconcileHint:  reconcileHint,
		}
	}

	// Default classification for operational/network/timeout errors:
	// Timeout, connection reset, or EOF is eligible for retry, affects breaker health,
	// and has EffectUncertain unless proven otherwise!
	out := Classification{
		Eligibility:    EligibleYes,
		Effect:         EffectUncertain,
		RetryAfter:     retryAfter,
		AffectsBreaker: true,
		BreakerFailure: true,
		Reason:         "downstream_failure",
		ReconcileHint:  reconcileHint,
	}
	if errors.Is(err, context.DeadlineExceeded) {
		out.Reason = "deadline_exceeded"
	} else {
		var netErr net.Error
		if errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			out.Reason = "network_or_transport_error"
		}
	}

	if hasEligibility {
		out.Eligibility = eligibility
		if eligibility == EligibleNo && affectsBreaker == nil {
			// Terminal application errors marked non-retryable still affect breaker only if they are downstream errors;
			// default to not tripping breaker on explicit non-retryable client errors unless specified.
			out.AffectsBreaker = false
			out.BreakerFailure = false
		}
	}
	if hasEffect {
		out.Effect = effect
	}
	if affectsBreaker != nil {
		out.AffectsBreaker = *affectsBreaker
		out.BreakerFailure = *affectsBreaker
	}
	return out
}

// AttemptInfo carries per-attempt metadata and phase tracking inside the context
// passed to protected callbacks.
type AttemptInfo struct {
	Attempt         int
	MaxAttempts     int
	IsRetry         bool
	RemainingBudget time.Duration
	tracker         *attemptPhaseTracker
}

type attemptPhaseTracker struct {
	mu            sync.Mutex
	effect        EffectKnowledge
	hasExplicit   bool
	reconcileHint string
}

type attemptInfoKey struct{}

// WithAttemptInfo attaches info to ctx.
func WithAttemptInfo(ctx context.Context, info AttemptInfo) context.Context {
	return context.WithValue(ctx, attemptInfoKey{}, info)
}

// AttemptInfoFromContext retrieves the active AttemptInfo from ctx, if present.
func AttemptInfoFromContext(ctx context.Context) (AttemptInfo, bool) {
	if ctx == nil {
		return AttemptInfo{}, false
	}
	info, ok := ctx.Value(attemptInfoKey{}).(AttemptInfo)
	return info, ok
}

// RecordAttemptNotStarted records on the active attempt context that execution has
// not yet transmitted bytes or mutated state.
func RecordAttemptNotStarted(ctx context.Context) {
	if info, ok := AttemptInfoFromContext(ctx); ok && info.tracker != nil {
		info.tracker.mu.Lock()
		info.tracker.effect = EffectNotStarted
		info.tracker.hasExplicit = true
		info.tracker.mu.Unlock()
	}
}

// RecordAttemptDispatched records on the active attempt context that the operation
// has been dispatched or begun mutating state, so any subsequent failure without a
// definitive rejection response is EffectUncertain.
func RecordAttemptDispatched(ctx context.Context, reconcileHint string) {
	if info, ok := AttemptInfoFromContext(ctx); ok && info.tracker != nil {
		info.tracker.mu.Lock()
		info.tracker.effect = EffectUncertain
		info.tracker.hasExplicit = true
		if reconcileHint != "" {
			info.tracker.reconcileHint = reconcileHint
		}
		info.tracker.mu.Unlock()
	}
}

// RecordAttemptCommitted records on the active attempt context that the downstream
// side effect has committed (even if response processing subsequently fails).
func RecordAttemptCommitted(ctx context.Context, reconcileHint string) {
	if info, ok := AttemptInfoFromContext(ctx); ok && info.tracker != nil {
		info.tracker.mu.Lock()
		info.tracker.effect = EffectCommitted
		info.tracker.hasExplicit = true
		if reconcileHint != "" {
			info.tracker.reconcileHint = reconcileHint
		}
		info.tracker.mu.Unlock()
	}
}

// ============================================================================
// 5. Structured OutcomeError, PanicError, and Observability Hooks
// ============================================================================

// AttemptRecord summarizes a single completed attempt within a retry sequence.
type AttemptRecord struct {
	Attempt       int             `json:"attempt"`
	Duration      time.Duration   `json:"duration"`
	BackoffBefore time.Duration   `json:"backoff_before"`
	Err           error           `json:"-"`
	ErrorMessage  string          `json:"error,omitempty"`
	Effect        EffectKnowledge `json:"effect"`
	Eligibility   RetryEligibility `json:"eligibility"`
	ReplayAllowed bool            `json:"replay_allowed"`
	Reason        string          `json:"reason,omitempty"`
}

// OutcomeError is returned when an operation fails after 1 or more attempts.
// It preserves the underlying error for errors.Is/errors.As while exposing full
// attempt history, stop reason, effect certainty, and reconciliation guidance.
type OutcomeError struct {
	Operation          string          `json:"operation,omitempty"`
	Attempts           int             `json:"attempts"`
	MaxAttempts        int             `json:"max_attempts"`
	TotalDuration      time.Duration   `json:"total_duration"`
	StopReason         StopReason      `json:"stop_reason"`
	Effect             EffectKnowledge `json:"effect"`
	Eligibility        RetryEligibility `json:"eligibility"`
	ReplayAllowed      bool            `json:"replay_allowed"`
	ReconciliationHint string          `json:"reconciliation_hint,omitempty"`
	Cause              error           `json:"-"`
	History            []AttemptRecord `json:"history,omitempty"`
}

func (e *OutcomeError) Error() string {
	op := e.Operation
	if op == "" {
		op = "operation"
	}
	base := fmt.Sprintf("resilience: %s failed after %d/%d attempt(s) [stop=%s effect=%s]",
		op, e.Attempts, e.MaxAttempts, e.StopReason, e.Effect)
	if e.ReconciliationHint != "" {
		base += fmt.Sprintf(" (reconcile: %s)", e.ReconciliationHint)
	}
	if e.Cause != nil {
		base += ": " + e.Cause.Error()
	}
	return base
}

// Unwrap returns the underlying cause error.
func (e *OutcomeError) Unwrap() error {
	return e.Cause
}

// Uncertain reports whether the operation's side effects on downstream state are uncertain
// or committed with a lost response.
func (e *OutcomeError) Uncertain() bool {
	return e.Effect == EffectUncertain || e.Effect == EffectCommitted
}

// Is enables errors.Is matching against sentinel resilience stop reasons in addition
// to unwrapping Cause.
func (e *OutcomeError) Is(target error) bool {
	switch target {
	case ErrUncertainOutcome:
		return e.Effect == EffectUncertain || e.Effect == EffectCommitted || e.StopReason == StopUncertainOutcome
	case ErrUnsafeReplay:
		return e.StopReason == StopUnsafeReplay || (e.StopReason == StopUncertainOutcome && !e.ReplayAllowed)
	case ErrRetryExhausted:
		return e.StopReason == StopAttemptLimitReached
	case ErrRetryBudgetExhausted:
		return e.StopReason == StopRetryBudgetExhausted
	case ErrTimeBudgetExhausted:
		return e.StopReason == StopTimeBudgetExhausted
	case ErrRetryAfterExceedsBudget:
		return e.StopReason == StopRetryAfterExceedsBudget
	case ErrNonRetryable:
		return e.StopReason == StopNonRetryable
	default:
		return false
	}
}

// PanicPolicy controls how recovered panics inside protected callbacks are handled
// after internal permits/probes are cleaned up.
type PanicPolicy uint8

const (
	// PanicRePanic is the default: cleans up all internal permits/probes/timers,
	// emits OnPanic, and re-panics with the original value so panics are never hidden.
	PanicRePanic PanicPolicy = iota
	// PanicReturnError cleans up all internal permits/probes/timers, emits OnPanic,
	// and returns a *PanicError without retrying.
	PanicReturnError
)

// PanicError wraps a recovered panic value and stack trace when PanicReturnError is configured.
type PanicError struct {
	Operation string
	Attempt   int
	Value     any
	Stack     []byte
}

func (p *PanicError) Error() string {
	if p.Operation != "" {
		return fmt.Sprintf("resilience: panic in %s (attempt %d): %v", p.Operation, p.Attempt, p.Value)
	}
	return fmt.Sprintf("resilience: panic in protected callback (attempt %d): %v", p.Attempt, p.Value)
}

// Event types emitted by Hooks outside internal locks.

type AttemptStartEvent struct {
	Operation       string
	Attempt         int
	MaxAttempts     int
	RemainingBudget time.Duration
}

type AttemptCompleteEvent struct {
	Operation     string
	Attempt       int
	MaxAttempts   int
	Duration      time.Duration
	Err           error
	Effect        EffectKnowledge
	Eligibility   RetryEligibility
	ReplayAllowed bool
}

type RetryDelayEvent struct {
	Operation       string
	NextAttempt     int
	Delay           time.Duration
	RetryAfterDelay time.Duration
	RemainingBudget time.Duration
	Cause           error
}

type ExhaustedEvent struct {
	Operation     string
	Attempts      int
	TotalDuration time.Duration
	StopReason    StopReason
	Effect        EffectKnowledge
	Err           error
}

type UncertainOutcomeEvent struct {
	Operation          string
	Attempt            int
	Effect             EffectKnowledge
	ReconciliationHint string
	Err                error
}

type BreakerTransitionEvent struct {
	Name       string
	From       BreakerState
	To         BreakerState
	Generation uint64
	Reason     string
	Timestamp  time.Time
}

type AdmissionRejectedEvent struct {
	PolicyName string
	Key        string
	InFlight   int
	Waiters    int
	Reason     error
}

type RateWaitEvent struct {
	LimiterName string
	Key         string
	Tokens      int
	WaitDelay   time.Duration
}

type RateRejectedEvent struct {
	LimiterName string
	Key         string
	Tokens      int
	NeededDelay time.Duration
	Reason      error
}

type PanicEvent struct {
	Operation string
	Attempt   int
	Value     any
}

// Hooks provides optional, dependency-free operational callbacks.
//
// Contract:
//   - All hooks are invoked synchronously OUTSIDE internal policy mutexes.
//   - Hooks must not block indefinitely; panics inside user hooks are recovered
//     so an observability callback bug cannot corrupt permit or breaker accounting.
type Hooks struct {
	OnAttemptStart       func(ev AttemptStartEvent)
	OnAttemptComplete    func(ev AttemptCompleteEvent)
	OnRetryDelay         func(ev RetryDelayEvent)
	OnExhausted          func(ev ExhaustedEvent)
	OnUncertainOutcome   func(ev UncertainOutcomeEvent)
	OnBreakerStateChange func(ev BreakerTransitionEvent)
	OnAdmissionRejected  func(ev AdmissionRejectedEvent)
	OnRateWait           func(ev RateWaitEvent)
	OnRateRejected       func(ev RateRejectedEvent)
	OnPanic              func(ev PanicEvent)
	hookPanics           *atomic.Uint64
}

func safeCallHook[T any](fn func(T), ev T) {
	if fn == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	fn(ev)
}
