package resilience

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. Jitter, Nested Retry Policy, and RetryBudget
// ============================================================================

// JitterStrategy controls how backoff delays are randomized to prevent
// synchronized retry waves across callers.
type JitterStrategy string

const (
	// JitterFull randomizes delay uniformly in [0, min(MaxDelay, BaseDelay * Multiplier^(attempt-1))].
	JitterFull JitterStrategy = "full"
	// JitterEqual randomizes delay uniformly in [ceil/2, ceil].
	JitterEqual JitterStrategy = "equal"
	// JitterDecorrelated chooses min(MaxDelay, random(BaseDelay, prevDelay * 3)).
	JitterDecorrelated JitterStrategy = "decorrelated"
	// JitterNone uses the exact deterministic exponential backoff ceiling.
	JitterNone JitterStrategy = "none"
)

// NestedRetryPolicy governs how a Retryer behaves when invoked inside a context
// that is already owned by an outer Retryer.
type NestedRetryPolicy string

const (
	// NestedRetrySingleAttempt is the safe default: when an outer Retryer already
	// owns retries for the current context, any inner Retryer executes at most 1
	// attempt (initial call only, 0 retries) to prevent M*N retry amplification.
	NestedRetrySingleAttempt NestedRetryPolicy = "single_attempt"
	// NestedRetryReject rejects nested retry invocations immediately with ErrNestedRetryForbidden.
	NestedRetryReject NestedRetryPolicy = "reject"
	// NestedRetryAllowSharedBudget allows inner retries ONLY when the inner Retryer
	// is configured with a non-nil *RetryBudget.
	NestedRetryAllowSharedBudget NestedRetryPolicy = "allow_shared_budget"
)

// MaxAllowedAttempts caps MaxAttempts to prevent accidental unbounded retry loops.
const MaxAllowedAttempts = 100

// RetryBudgetConfig configures a token-bucket RetryBudget.
type RetryBudgetConfig struct {
	// RetryRatio is the fraction of initial requests that may be retried (in (0.0, 1.0]).
	// For example, 0.2 allows up to 20% retry overhead above normal traffic.
	RetryRatio float64
	// BurstRetries is the maximum number of retry tokens accumulated during healthy operation (>= 1).
	BurstRetries int
	// MinRetriesPerSec is an optional baseline token replenishment rate (>= 0) so low-volume
	// workloads can still retry isolated transient faults.
	MinRetriesPerSec float64
	// Clock provides time for MinRetriesPerSec replenishment (defaults to SystemClock).
	Clock Clock
}

// Validate checks that RetryBudgetConfig is well-formed.
func (cfg RetryBudgetConfig) Validate() error {
	if math.IsNaN(cfg.RetryRatio) || math.IsInf(cfg.RetryRatio, 0) || cfg.RetryRatio <= 0 || cfg.RetryRatio > 1.0 {
		return fmt.Errorf("%w: RetryBudgetConfig.RetryRatio must be in (0.0, 1.0], got %v", ErrInvalidConfig, cfg.RetryRatio)
	}
	if cfg.BurstRetries < 1 {
		return fmt.Errorf("%w: RetryBudgetConfig.BurstRetries must be >= 1, got %d", ErrInvalidConfig, cfg.BurstRetries)
	}
	if math.IsNaN(cfg.MinRetriesPerSec) || math.IsInf(cfg.MinRetriesPerSec, 0) || cfg.MinRetriesPerSec < 0 {
		return fmt.Errorf("%w: RetryBudgetConfig.MinRetriesPerSec must be >= 0 and finite, got %v", ErrInvalidConfig, cfg.MinRetriesPerSec)
	}
	return nil
}

// RetryBudget bounds the ratio of retry attempts to initial calls across a dependency
// or workload, preventing retry amplification storms during widespread outages.
type RetryBudget struct {
	cfg           RetryBudgetConfig
	mu            sync.Mutex
	tokens        float64
	maxTokens     float64
	lastRefill    time.Time
	initialTotal  uint64
	allowedTotal  uint64
	deniedTotal   uint64
}

// RetryBudgetSnapshot captures point-in-time RetryBudget accounting.
type RetryBudgetSnapshot struct {
	AvailableTokens      float64 `json:"available_tokens"`
	MaxTokens            float64 `json:"max_tokens"`
	RetryRatio           float64 `json:"retry_ratio"`
	InitialRequestsTotal uint64  `json:"initial_requests_total"`
	RetriesAllowedTotal  uint64  `json:"retries_allowed_total"`
	RetriesDeniedTotal   uint64  `json:"retries_denied_total"`
}

// NewRetryBudget validates cfg and returns an initialized RetryBudget starting at full BurstRetries capacity.
func NewRetryBudget(cfg RetryBudgetConfig) (*RetryBudget, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	return &RetryBudget{
		cfg:        cfg,
		tokens:     float64(cfg.BurstRetries),
		maxTokens:  float64(cfg.BurstRetries),
		lastRefill: cfg.Clock.Now(),
	}, nil
}

func (rb *RetryBudget) refillLocked(now time.Time) {
	if rb.cfg.MinRetriesPerSec <= 0 {
		rb.lastRefill = now
		return
	}
	elapsed := now.Sub(rb.lastRefill).Seconds()
	if elapsed > 0 {
		rb.tokens = math.Min(rb.maxTokens, rb.tokens+elapsed*rb.cfg.MinRetriesPerSec)
		rb.lastRefill = now
	}
}

// RecordInitialRequest deposits RetryRatio tokens for an initial (Attempt == 1) request.
func (rb *RetryBudget) RecordInitialRequest() {
	if rb == nil {
		return
	}
	now := rb.cfg.Clock.Now()
	rb.mu.Lock()
	rb.refillLocked(now)
	rb.initialTotal++
	rb.tokens = math.Min(rb.maxTokens, rb.tokens+rb.cfg.RetryRatio)
	rb.mu.Unlock()
}

// TryWithdrawRetry attempts to withdraw 1.0 retry token for a retry attempt (Attempt > 1).
func (rb *RetryBudget) TryWithdrawRetry() bool {
	if rb == nil {
		return true
	}
	now := rb.cfg.Clock.Now()
	rb.mu.Lock()
	defer rb.mu.Unlock()
	rb.refillLocked(now)
	if rb.tokens >= 1.0 {
		rb.tokens -= 1.0
		rb.allowedTotal++
		return true
	}
	rb.deniedTotal++
	return false
}

// Snapshot returns an atomic point-in-time snapshot of the retry budget.
func (rb *RetryBudget) Snapshot() RetryBudgetSnapshot {
	if rb == nil {
		return RetryBudgetSnapshot{}
	}
	now := rb.cfg.Clock.Now()
	rb.mu.Lock()
	defer rb.mu.Unlock()
	rb.refillLocked(now)
	return RetryBudgetSnapshot{
		AvailableTokens:      rb.tokens,
		MaxTokens:            rb.maxTokens,
		RetryRatio:           rb.cfg.RetryRatio,
		InitialRequestsTotal: rb.initialTotal,
		RetriesAllowedTotal:  rb.allowedTotal,
		RetriesDeniedTotal:   rb.deniedTotal,
	}
}

// ============================================================================
// 2. RetryConfig & Retryer
// ============================================================================

// RetryConfig configures a context-aware Retryer.
//
// Attempt Counting Contract:
//   - MaxAttempts includes the initial call. MaxAttempts == 1 executes the
//     callback once with 0 retries; MaxAttempts == 3 executes 1 initial call
//     and up to 2 retries.
type RetryConfig struct {
	// Name identifies this retry policy in snapshots, errors, and hooks.
	Name string
	// MaxAttempts is the total maximum number of attempts including the initial call (1..MaxAllowedAttempts).
	MaxAttempts int
	// TotalBudget bounds the total wall time across all attempts, admission waits, rate waits, and backoff sleeps.
	// 0 means bounded only by the caller's context deadline.
	TotalBudget time.Duration
	// AttemptTimeout bounds each individual attempt's execution time.
	// 0 means bounded by the remaining TotalBudget / caller context deadline.
	AttemptTimeout time.Duration
	// BaseDelay is the initial backoff delay before the first retry (Attempt 2).
	BaseDelay time.Duration
	// MaxDelay caps the exponential backoff ceiling.
	MaxDelay time.Duration
	// Multiplier is the exponential backoff growth factor per retry (defaults to 2.0 when 0).
	Multiplier float64
	// Jitter selects the backoff randomization strategy (defaults to JitterFull when empty).
	Jitter JitterStrategy
	// DefaultReplay governs replay safety when a call does not specify WithReplayMode.
	// Defaults to ReplayOnlyIfNotStarted (refuses automatic replay when EffectUncertain).
	DefaultReplay ReplayMode
	// NestedPolicy governs nested retry suppression when ctx is already owned by an outer Retryer.
	// Defaults to NestedRetrySingleAttempt.
	NestedPolicy NestedRetryPolicy
	// Budget optionally limits the ratio of retries to initial calls across callers sharing this budget.
	Budget *RetryBudget
	// Classifier classifies errors into Eligibility, EffectKnowledge, and RetryAfter.
	// Defaults to DefaultClassifier.
	Classifier ClassifierFunc
	// PanicPolicy controls whether panics inside the callback re-panic after cleanup (PanicRePanic, default)
	// or return *PanicError without retrying (PanicReturnError).
	PanicPolicy PanicPolicy
	// Clock provides time and sleeping (defaults to SystemClock).
	Clock Clock
	// Rand provides random numbers for jitter (defaults to DefaultRand).
	Rand RandSource
	// Hooks receives operational callbacks outside internal locks.
	Hooks Hooks
}

// DefaultRetryConfig returns a conservative, validated RetryConfig:
//   - MaxAttempts: 3 (1 initial call + up to 2 retries)
//   - BaseDelay: 25ms, MaxDelay: 500ms, Multiplier: 2.0, Jitter: JitterFull
//   - DefaultReplay: ReplayOnlyIfNotStarted (never replays uncertain outcomes unless authorized)
//   - NestedPolicy: NestedRetrySingleAttempt (prevents nested retry amplification)
func DefaultRetryConfig(name string) RetryConfig {
	if name == "" {
		name = "default-retry"
	}
	return RetryConfig{
		Name:          name,
		MaxAttempts:   3,
		BaseDelay:     25 * time.Millisecond,
		MaxDelay:      500 * time.Millisecond,
		Multiplier:    2.0,
		Jitter:        JitterFull,
		DefaultReplay: ReplayOnlyIfNotStarted,
		NestedPolicy:  NestedRetrySingleAttempt,
		Classifier:    DefaultClassifier,
		PanicPolicy:   PanicRePanic,
		Clock:         SystemClock(),
		Rand:          DefaultRand(),
	}
}

// Validate checks RetryConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *RetryConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil RetryConfig", ErrInvalidConfig)
	}
	if cfg.MaxAttempts < 1 || cfg.MaxAttempts > MaxAllowedAttempts {
		return fmt.Errorf("%w: MaxAttempts must be in [1, %d], got %d", ErrInvalidConfig, MaxAllowedAttempts, cfg.MaxAttempts)
	}
	if cfg.TotalBudget < 0 {
		return fmt.Errorf("%w: TotalBudget must be >= 0, got %v", ErrInvalidConfig, cfg.TotalBudget)
	}
	if cfg.AttemptTimeout < 0 {
		return fmt.Errorf("%w: AttemptTimeout must be >= 0, got %v", ErrInvalidConfig, cfg.AttemptTimeout)
	}
	if cfg.TotalBudget > 0 && cfg.AttemptTimeout > cfg.TotalBudget {
		return fmt.Errorf("%w: AttemptTimeout (%v) cannot exceed TotalBudget (%v)", ErrInvalidConfig, cfg.AttemptTimeout, cfg.TotalBudget)
	}
	if cfg.BaseDelay < 0 {
		return fmt.Errorf("%w: BaseDelay must be >= 0, got %v", ErrInvalidConfig, cfg.BaseDelay)
	}
	if cfg.MaxDelay < 0 {
		return fmt.Errorf("%w: MaxDelay must be >= 0, got %v", ErrInvalidConfig, cfg.MaxDelay)
	}
	if cfg.MaxAttempts > 1 && cfg.MaxDelay > 0 && cfg.BaseDelay > cfg.MaxDelay {
		return fmt.Errorf("%w: BaseDelay (%v) cannot exceed MaxDelay (%v)", ErrInvalidConfig, cfg.BaseDelay, cfg.MaxDelay)
	}
	if cfg.Multiplier == 0 {
		cfg.Multiplier = 2.0
	}
	if math.IsNaN(cfg.Multiplier) || math.IsInf(cfg.Multiplier, 0) || cfg.Multiplier < 1.0 {
		return fmt.Errorf("%w: Multiplier must be >= 1.0 and finite, got %v", ErrInvalidConfig, cfg.Multiplier)
	}
	switch cfg.Jitter {
	case "":
		cfg.Jitter = JitterFull
	case JitterFull, JitterEqual, JitterDecorrelated, JitterNone:
	default:
		return fmt.Errorf("%w: unknown JitterStrategy %q", ErrInvalidConfig, cfg.Jitter)
	}
	switch cfg.DefaultReplay {
	case "":
		cfg.DefaultReplay = ReplayOnlyIfNotStarted
	case ReplayOnlyIfNotStarted, ReplayIdempotent, ReplayDeduplicated, ReplayNever:
	default:
		return fmt.Errorf("%w: unknown DefaultReplay %q", ErrInvalidConfig, cfg.DefaultReplay)
	}
	switch cfg.NestedPolicy {
	case "":
		cfg.NestedPolicy = NestedRetrySingleAttempt
	case NestedRetrySingleAttempt, NestedRetryReject, NestedRetryAllowSharedBudget:
	default:
		return fmt.Errorf("%w: unknown NestedPolicy %q", ErrInvalidConfig, cfg.NestedPolicy)
	}
	if cfg.Classifier == nil {
		cfg.Classifier = DefaultClassifier
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Rand == nil {
		cfg.Rand = DefaultRand()
	}
	if cfg.Name == "" {
		cfg.Name = "retryer"
	}
	return nil
}

// CallOptions customizes a single execution on a Retryer or Pipeline.
type callConfig struct {
	operation          string
	hasReplayMode      bool
	replayMode         ReplayMode
	dedupContract      DeduplicationContract
	reconciliationHint string
	attemptTimeout     time.Duration
	totalBudget        time.Duration
	classifier         ClassifierFunc
}

// CallOption configures per-invocation retry and replay semantics.
type CallOption func(*callConfig)

// WithOperationName labels the operation in OutcomeError and telemetry events.
func WithOperationName(name string) CallOption {
	return func(c *callConfig) {
		c.operation = name
	}
}

// WithReplayMode sets the replay authorization policy for this call.
func WithReplayMode(mode ReplayMode) CallOption {
	return func(c *callConfig) {
		c.hasReplayMode = true
		c.replayMode = mode
	}
}

// WithDeduplicationContract supplies a verified external deduplication contract
// and sets ReplayMode to ReplayDeduplicated.
//
// Note: contract.VerifiedServerContract must be true and Key and Scope must be
// non-empty; a bare idempotency key string alone does not authorize automatic
// replay after an uncertain outcome.
func WithDeduplicationContract(contract DeduplicationContract) CallOption {
	return func(c *callConfig) {
		c.hasReplayMode = true
		c.replayMode = ReplayDeduplicated
		c.dedupContract = contract
	}
}

// WithReconciliationHint attaches guidance for callers on how to reconcile an
// uncertain outcome if the operation fails after dispatch.
func WithReconciliationHint(hint string) CallOption {
	return func(c *callConfig) {
		c.reconciliationHint = hint
	}
}

// WithAttemptTimeout overrides the per-attempt timeout for this call.
func WithAttemptTimeout(d time.Duration) CallOption {
	return func(c *callConfig) {
		c.attemptTimeout = d
	}
}

// WithTotalBudget overrides the overall retry time budget for this call.
func WithTotalBudget(d time.Duration) CallOption {
	return func(c *callConfig) {
		c.totalBudget = d
	}
}

// WithClassifier overrides the outcome classifier for this call.
func WithClassifier(fn ClassifierFunc) CallOption {
	return func(c *callConfig) {
		c.classifier = fn
	}
}

type retryOwnershipKey struct{}

type retryOwnerInfo struct {
	ownerName string
	depth     int
}

// HasRetryOwnership reports whether ctx is already executing inside an outer Retryer.
func HasRetryOwnership(ctx context.Context) (string, int, bool) {
	if ctx == nil {
		return "", 0, false
	}
	info, ok := ctx.Value(retryOwnershipKey{}).(retryOwnerInfo)
	if !ok {
		return "", 0, false
	}
	return info.ownerName, info.depth, true
}

// WithRetryOwnership marks ctx as owned by an outer retry mechanism (such as a job
// worker or transport) so inner Retryers apply their NestedRetryPolicy.
func WithRetryOwnership(ctx context.Context, ownerName string) context.Context {
	_, depth, _ := HasRetryOwnership(ctx)
	return context.WithValue(ctx, retryOwnershipKey{}, retryOwnerInfo{
		ownerName: ownerName,
		depth:     depth + 1,
	})
}

// RetrySnapshot captures point-in-time operational statistics for a Retryer.
type RetrySnapshot struct {
	Name                    string               `json:"name"`
	InFlight                int64                `json:"in_flight"`
	ExecutionsTotal         uint64               `json:"executions_total"`
	AttemptsTotal           uint64               `json:"attempts_total"`
	RetriesScheduledTotal   uint64               `json:"retries_scheduled_total"`
	SucceededTotal          uint64               `json:"succeeded_total"`
	SucceededAfterRetryTotal uint64              `json:"succeeded_after_retry_total"`
	ExhaustedTotal          uint64               `json:"exhausted_total"`
	UncertainOutcomesTotal  uint64               `json:"uncertain_outcomes_total"`
	UnsafeReplayRefusedTotal uint64              `json:"unsafe_replay_refused_total"`
	BudgetDeniedTotal       uint64               `json:"budget_denied_total"`
	TimeBudgetExhaustedTotal uint64              `json:"time_budget_exhausted_total"`
	NestedSuppressedTotal   uint64               `json:"nested_suppressed_total"`
	PanicsTotal             uint64               `json:"panics_total"`
	Budget                  *RetryBudgetSnapshot `json:"budget,omitempty"`
}

// Retryer executes operations under a validated RetryConfig.
// It is safe for concurrent use by multiple goroutines and starts zero background goroutines.
type Retryer struct {
	cfg RetryConfig

	closed                   atomic.Bool
	inFlight                 atomic.Int64
	executionsTotal          atomic.Uint64
	attemptsTotal            atomic.Uint64
	retriesScheduledTotal    atomic.Uint64
	succeededTotal           atomic.Uint64
	succeededAfterRetryTotal atomic.Uint64
	exhaustedTotal           atomic.Uint64
	uncertainOutcomesTotal   atomic.Uint64
	unsafeReplayRefusedTotal atomic.Uint64
	budgetDeniedTotal        atomic.Uint64
	timeBudgetExhaustedTotal atomic.Uint64
	nestedSuppressedTotal    atomic.Uint64
	panicsTotal              atomic.Uint64
}

// NewRetryer validates cfg and constructs a Retryer.
func NewRetryer(cfg RetryConfig) (*Retryer, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Retryer{cfg: cfg}, nil
}

// Shutdown marks the Retryer closed to new admissions and waits for active in-flight
// executions to finish or ctx to expire.
func (r *Retryer) Shutdown(ctx context.Context) error {
	r.closed.Store(true)
	for r.inFlight.Load() > 0 {
		if err := r.cfg.Clock.Sleep(ctx, 2*time.Millisecond); err != nil {
			return fmt.Errorf("%w: %d retry execution(s) still in flight: %v",
				ErrUncooperativeCallback, r.inFlight.Load(), err)
		}
	}
	return nil
}

// Snapshot returns an atomic point-in-time snapshot of retry metrics.
func (r *Retryer) Snapshot() RetrySnapshot {
	snap := RetrySnapshot{
		Name:                     r.cfg.Name,
		InFlight:                 r.inFlight.Load(),
		ExecutionsTotal:          r.executionsTotal.Load(),
		AttemptsTotal:            r.attemptsTotal.Load(),
		RetriesScheduledTotal:    r.retriesScheduledTotal.Load(),
		SucceededTotal:           r.succeededTotal.Load(),
		SucceededAfterRetryTotal: r.succeededAfterRetryTotal.Load(),
		ExhaustedTotal:           r.exhaustedTotal.Load(),
		UncertainOutcomesTotal:   r.uncertainOutcomesTotal.Load(),
		UnsafeReplayRefusedTotal: r.unsafeReplayRefusedTotal.Load(),
		BudgetDeniedTotal:        r.budgetDeniedTotal.Load(),
		TimeBudgetExhaustedTotal: r.timeBudgetExhaustedTotal.Load(),
		NestedSuppressedTotal:    r.nestedSuppressedTotal.Load(),
		PanicsTotal:              r.panicsTotal.Load(),
	}
	if r.cfg.Budget != nil {
		bSnap := r.cfg.Budget.Snapshot()
		snap.Budget = &bSnap
	}
	return snap
}

// EvaluateReplaySafety determines whether an attempt with the given EffectKnowledge
// is safe to repeat under replayMode and dedupContract.
func EvaluateReplaySafety(effect EffectKnowledge, replayMode ReplayMode, dedupContract DeduplicationContract) bool {
	if replayMode == ReplayNever {
		return false
	}
	// If the operation definitely did not start or was explicitly rejected prior to
	// side effects, repeating it cannot cause duplicate mutations.
	if effect.IsSafeWithoutReplayAuth() {
		return true
	}
	// Otherwise (EffectUncertain, EffectCommitted, or EffectUnknown post-dispatch):
	switch replayMode {
	case ReplayIdempotent:
		return true
	case ReplayDeduplicated:
		return dedupContract.IsValid()
	case ReplayOnlyIfNotStarted:
		return false
	default:
		return false
	}
}

func (r *Retryer) computeBackoff(attempt int, prevDelay time.Duration) time.Duration {
	base := r.cfg.BaseDelay
	if base <= 0 {
		return 0
	}
	maxD := r.cfg.MaxDelay
	if maxD <= 0 {
		maxD = base
	}

	if r.cfg.Jitter == JitterDecorrelated {
		low := int64(base)
		prev := prevDelay
		if prev < base {
			prev = base
		}
		high := int64(prev) * 3
		if high < low || high <= 0 {
			high = int64(maxD)
		}
		span := high - low + 1
		var chosen time.Duration
		if span <= 1 {
			chosen = time.Duration(low)
		} else {
			chosen = time.Duration(low + r.cfg.Rand.Int63n(span))
		}
		if chosen > maxD {
			chosen = maxD
		}
		return chosen
	}

	// Overflow-safe exponential ceiling: base * multiplier^(attempt-1)
	exp := float64(attempt - 1)
	if exp < 0 {
		exp = 0
	}
	if exp > 30 {
		exp = 30
	}
	scaled := float64(base) * math.Pow(r.cfg.Multiplier, exp)
	var ceil time.Duration
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) || scaled >= float64(maxD) || scaled < 0 {
		ceil = maxD
	} else {
		ceil = time.Duration(scaled)
		if ceil > maxD {
			ceil = maxD
		}
	}
	if ceil <= 0 {
		return 0
	}

	switch r.cfg.Jitter {
	case JitterNone:
		return ceil
	case JitterEqual:
		half := int64(ceil) / 2
		rem := int64(ceil) - half
		if rem <= 0 {
			return ceil
		}
		return time.Duration(half + r.cfg.Rand.Int63n(rem+1))
	case JitterFull:
		return time.Duration(r.cfg.Rand.Int63n(int64(ceil) + 1))
	default:
		return ceil
	}
}

// Execute runs fn under the configured retry, time budget, and outcome/replay policy.
func (r *Retryer) Execute(ctx context.Context, fn func(ctx context.Context) error, opts ...CallOption) error {
	_, err := ExecuteValue(r, ctx, func(attemptCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(attemptCtx)
	}, opts...)
	return err
}

// ExecuteValue runs a typed callback fn under r and returns its result or an *OutcomeError.
func ExecuteValue[T any](r *Retryer, ctx context.Context, fn func(ctx context.Context) (T, error), opts ...CallOption) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if r.closed.Load() {
		return zero, ErrClosed
	}

	cc := callConfig{
		operation:      r.cfg.Name,
		replayMode:     r.cfg.DefaultReplay,
		attemptTimeout: r.cfg.AttemptTimeout,
		totalBudget:    r.cfg.TotalBudget,
		classifier:     r.cfg.Classifier,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cc)
		}
	}
	if cc.classifier == nil {
		cc.classifier = DefaultClassifier
	}
	if cc.operation == "" {
		cc.operation = r.cfg.Name
	}

	// Check nested retry ownership before starting.
	effectiveMaxAttempts := r.cfg.MaxAttempts
	nestedSuppressed := false
	if _, _, owned := HasRetryOwnership(ctx); owned && r.cfg.MaxAttempts > 1 {
		switch r.cfg.NestedPolicy {
		case NestedRetryReject:
			return zero, &OutcomeError{
				Operation:   cc.operation,
				Attempts:    0,
				MaxAttempts: r.cfg.MaxAttempts,
				StopReason:  StopNestedRetrySuppressed,
				Effect:      EffectNotStarted,
				Eligibility: EligibleNo,
				Cause:       ErrNestedRetryForbidden,
			}
		case NestedRetrySingleAttempt:
			effectiveMaxAttempts = 1
			nestedSuppressed = true
			r.nestedSuppressedTotal.Add(1)
		case NestedRetryAllowSharedBudget:
			if r.cfg.Budget == nil {
				effectiveMaxAttempts = 1
				nestedSuppressed = true
				r.nestedSuppressedTotal.Add(1)
			}
		}
	}

	startTime := r.cfg.Clock.Now()
	if err := ctx.Err(); err != nil {
		return zero, &OutcomeError{
			Operation:   cc.operation,
			Attempts:    0,
			MaxAttempts: effectiveMaxAttempts,
			StopReason:  StopCallerCanceled,
			Effect:      EffectNotStarted,
			Eligibility: EligibleNo,
			Cause:       err,
		}
	}

	r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	r.executionsTotal.Add(1)

	if r.cfg.Budget != nil {
		r.cfg.Budget.RecordInitialRequest()
	}

	// Compute overall deadline from caller ctx and TotalBudget.
	var budgetDeadline time.Time
	if cc.totalBudget > 0 {
		budgetDeadline = startTime.Add(cc.totalBudget)
	}
	if callerDL, ok := ctx.Deadline(); ok {
		if budgetDeadline.IsZero() || callerDL.Before(budgetDeadline) {
			budgetDeadline = callerDL
		}
	}

	ownedCtx := WithRetryOwnership(ctx, cc.operation)
	history := make([]AttemptRecord, 0, effectiveMaxAttempts)
	var prevDelay time.Duration
	var pendingBackoffBefore time.Duration

	for attempt := 1; attempt <= effectiveMaxAttempts; attempt++ {
		now := r.cfg.Clock.Now()
		if err := ctx.Err(); err != nil {
			outErr := buildOutcomeError(cc, attempt-1, effectiveMaxAttempts, now.Sub(startTime),
				StopCallerCanceled, EffectNotStarted, EligibleNo, false, err, history)
			safeCallHook(r.cfg.Hooks.OnExhausted, ExhaustedEvent{
				Operation:     cc.operation,
				Attempts:      attempt - 1,
				TotalDuration: outErr.TotalDuration,
				StopReason:    outErr.StopReason,
				Effect:        outErr.Effect,
				Err:           outErr,
			})
			return zero, outErr
		}
		if !budgetDeadline.IsZero() && !now.Before(budgetDeadline) {
			r.timeBudgetExhaustedTotal.Add(1)
			r.exhaustedTotal.Add(1)
			cause := error(ErrTimeBudgetExhausted)
			if len(history) > 0 && history[len(history)-1].Err != nil {
				cause = fmt.Errorf("%w: %w", ErrTimeBudgetExhausted, history[len(history)-1].Err)
			}
			outErr := buildOutcomeError(cc, attempt-1, effectiveMaxAttempts, now.Sub(startTime),
				StopTimeBudgetExhausted, lastEffectOrNotStarted(history), EligibleNo, false, cause, history)
			safeCallHook(r.cfg.Hooks.OnExhausted, ExhaustedEvent{
				Operation:     cc.operation,
				Attempts:      attempt - 1,
				TotalDuration: outErr.TotalDuration,
				StopReason:    outErr.StopReason,
				Effect:        outErr.Effect,
				Err:           outErr,
			})
			return zero, outErr
		}

		// Derive per-attempt context bounded by both remaining budgetDeadline and AttemptTimeout.
		var attemptDeadline time.Time
		if !budgetDeadline.IsZero() {
			attemptDeadline = budgetDeadline
		}
		if cc.attemptTimeout > 0 {
			cand := now.Add(cc.attemptTimeout)
			if attemptDeadline.IsZero() || cand.Before(attemptDeadline) {
				attemptDeadline = cand
			}
		}

		attemptCtx := ownedCtx
		var cancelAttempt context.CancelFunc
		if !attemptDeadline.IsZero() {
			attemptCtx, cancelAttempt = clockWithDeadline(r.cfg.Clock, ownedCtx, attemptDeadline)
		}

		var remBudget time.Duration
		if !budgetDeadline.IsZero() {
			remBudget = budgetDeadline.Sub(now)
			if remBudget < 0 {
				remBudget = 0
			}
		}

		tracker := &attemptPhaseTracker{}
		attemptCtx = WithAttemptInfo(attemptCtx, AttemptInfo{
			Attempt:         attempt,
			MaxAttempts:     effectiveMaxAttempts,
			IsRetry:         attempt > 1,
			RemainingBudget: remBudget,
			tracker:         tracker,
		})

		r.attemptsTotal.Add(1)
		safeCallHook(r.cfg.Hooks.OnAttemptStart, AttemptStartEvent{
			Operation:       cc.operation,
			Attempt:         attempt,
			MaxAttempts:     effectiveMaxAttempts,
			RemainingBudget: remBudget,
		})

		attemptStart := r.cfg.Clock.Now()
		val, err, pVal, panicked := invokeRetryCallback(attemptCtx, fn)
		attemptDur := r.cfg.Clock.Now().Sub(attemptStart)
		if cancelAttempt != nil {
			cancelAttempt()
		}

		if panicked {
			r.panicsTotal.Add(1)
			safeCallHook(r.cfg.Hooks.OnPanic, PanicEvent{
				Operation: cc.operation,
				Attempt:   attempt,
				Value:     pVal,
			})
			if r.cfg.PanicPolicy == PanicRePanic {
				panic(pVal)
			}
			pErr := &PanicError{
				Operation: cc.operation,
				Attempt:   attempt,
				Value:     pVal,
				Stack:     debug.Stack(),
			}
			rec := AttemptRecord{
				Attempt:       attempt,
				Duration:      attemptDur,
				BackoffBefore: pendingBackoffBefore,
				Err:           pErr,
				ErrorMessage:  pErr.Error(),
				Effect:        EffectUncertain,
				Eligibility:   EligibleNo,
				ReplayAllowed: false,
				Reason:        "panic",
			}
			history = append(history, rec)
			outErr := buildOutcomeError(cc, attempt, effectiveMaxAttempts, r.cfg.Clock.Now().Sub(startTime),
				StopPanic, EffectUncertain, EligibleNo, false, pErr, history)
			return zero, outErr
		}

		if err == nil {
			safeCallHook(r.cfg.Hooks.OnAttemptComplete, AttemptCompleteEvent{
				Operation:     cc.operation,
				Attempt:       attempt,
				MaxAttempts:   effectiveMaxAttempts,
				Duration:      attemptDur,
				Err:           nil,
				Effect:        EffectCommitted,
				Eligibility:   EligibleNo,
				ReplayAllowed: false,
			})
			r.succeededTotal.Add(1)
			if attempt > 1 {
				r.succeededAfterRetryTotal.Add(1)
			}
			return val, nil
		}

		// Classify the failure and incorporate any phase tracker information.
		cls := cc.classifier(err)
		tracker.mu.Lock()
		if tracker.hasExplicit {
			// Explicit phase tracker overrides default unknown/uncertain assumption ONLY when
			// err itself wasn't explicitly annotated with an effect.
			var hasAnnotatedEffect bool
			for cur := err; cur != nil; cur = errors.Unwrap(cur) {
				if ann, ok := cur.(*annotatedError); ok && ann.hasEffect {
					hasAnnotatedEffect = true
					break
				}
			}
			if !hasAnnotatedEffect {
				cls.Effect = tracker.effect
			}
		}
		if cls.ReconcileHint == "" && tracker.reconcileHint != "" {
			cls.ReconcileHint = tracker.reconcileHint
		}
		tracker.mu.Unlock()

		if cls.Effect == "" || cls.Effect == EffectUnknown {
			cls.Effect = EffectUncertain
		}
		if cls.ReconcileHint == "" && cc.reconciliationHint != "" {
			cls.ReconcileHint = cc.reconciliationHint
		}

		// Distinguish caller cancellation from per-attempt timeout.
		if ctx.Err() != nil && ctx.Err() == context.Canceled {
			cls.CallerCanceled = true
			cls.Eligibility = EligibleNo
		}

		replayAllowed := cls.Eligibility == EligibleYes && EvaluateReplaySafety(cls.Effect, cc.replayMode, cc.dedupContract)

		rec := AttemptRecord{
			Attempt:       attempt,
			Duration:      attemptDur,
			BackoffBefore: pendingBackoffBefore,
			Err:           err,
			ErrorMessage:  err.Error(),
			Effect:        cls.Effect,
			Eligibility:   cls.Eligibility,
			ReplayAllowed: replayAllowed,
			Reason:        cls.Reason,
		}
		history = append(history, rec)

		safeCallHook(r.cfg.Hooks.OnAttemptComplete, AttemptCompleteEvent{
			Operation:     cc.operation,
			Attempt:       attempt,
			MaxAttempts:   effectiveMaxAttempts,
			Duration:      attemptDur,
			Err:           err,
			Effect:        cls.Effect,
			Eligibility:   cls.Eligibility,
			ReplayAllowed: replayAllowed,
		})

		// Determine if we must stop now.
		var stopReason StopReason
		var shouldStop bool

		if cls.CallerCanceled {
			stopReason = StopCallerCanceled
			shouldStop = true
		} else if cls.LocalRejection {
			stopReason = StopLocalAdmissionRejected
			shouldStop = true
		} else if cls.Eligibility != EligibleYes {
			stopReason = StopNonRetryable
			shouldStop = true
		} else if !replayAllowed {
			r.unsafeReplayRefusedTotal.Add(1)
			if cls.Effect == EffectUncertain || cls.Effect == EffectCommitted {
				stopReason = StopUnsafeReplay
			} else {
				stopReason = StopUnsafeReplay
			}
			shouldStop = true
		} else if attempt >= effectiveMaxAttempts {
			if nestedSuppressed {
				stopReason = StopNestedRetrySuppressed
			} else {
				stopReason = StopAttemptLimitReached
			}
			shouldStop = true
		}

		if shouldStop {
			if cls.Effect == EffectUncertain || cls.Effect == EffectCommitted {
				r.uncertainOutcomesTotal.Add(1)
				safeCallHook(r.cfg.Hooks.OnUncertainOutcome, UncertainOutcomeEvent{
					Operation:          cc.operation,
					Attempt:            attempt,
					Effect:             cls.Effect,
					ReconciliationHint: cls.ReconcileHint,
					Err:                err,
				})
			}
			r.exhaustedTotal.Add(1)
			if cls.ReconcileHint != "" && cc.reconciliationHint == "" {
				cc.reconciliationHint = cls.ReconcileHint
			}
			outErr := buildOutcomeError(cc, attempt, effectiveMaxAttempts, r.cfg.Clock.Now().Sub(startTime),
				stopReason, cls.Effect, cls.Eligibility, replayAllowed, err, history)
			safeCallHook(r.cfg.Hooks.OnExhausted, ExhaustedEvent{
				Operation:     cc.operation,
				Attempts:      attempt,
				TotalDuration: outErr.TotalDuration,
				StopReason:    outErr.StopReason,
				Effect:        outErr.Effect,
				Err:           outErr,
			})
			return zero, outErr
		}

		// Calculate delay for next retry attempt: max(backoff, Retry-After).
		backoff := r.computeBackoff(attempt, prevDelay)
		prevDelay = backoff
		waitDelay := backoff
		if cls.RetryAfter > waitDelay {
			waitDelay = cls.RetryAfter
		}

		// Verify that waitDelay fits within the remaining time budget before withdrawing
		// retry budget tokens or sleeping.
		nowAfterAttempt := r.cfg.Clock.Now()
		if !budgetDeadline.IsZero() {
			rem := budgetDeadline.Sub(nowAfterAttempt)
			if rem <= 0 || waitDelay > rem {
				r.timeBudgetExhaustedTotal.Add(1)
				r.exhaustedTotal.Add(1)
				reason := StopTimeBudgetExhausted
				var wrappedCause error
				if cls.RetryAfter > 0 && cls.RetryAfter > rem {
					reason = StopRetryAfterExceedsBudget
					wrappedCause = fmt.Errorf("%w (retry_after=%v remaining=%v): %w",
						ErrRetryAfterExceedsBudget, cls.RetryAfter, rem, err)
				} else {
					wrappedCause = fmt.Errorf("%w (delay=%v remaining=%v): %w",
						ErrTimeBudgetExhausted, waitDelay, rem, err)
				}
				if cls.Effect == EffectUncertain || cls.Effect == EffectCommitted {
					r.uncertainOutcomesTotal.Add(1)
					safeCallHook(r.cfg.Hooks.OnUncertainOutcome, UncertainOutcomeEvent{
						Operation:          cc.operation,
						Attempt:            attempt,
						Effect:             cls.Effect,
						ReconciliationHint: cls.ReconcileHint,
						Err:                wrappedCause,
					})
				}
				if cls.ReconcileHint != "" && cc.reconciliationHint == "" {
					cc.reconciliationHint = cls.ReconcileHint
				}
				outErr := buildOutcomeError(cc, attempt, effectiveMaxAttempts, nowAfterAttempt.Sub(startTime),
					reason, cls.Effect, cls.Eligibility, replayAllowed, wrappedCause, history)
				safeCallHook(r.cfg.Hooks.OnExhausted, ExhaustedEvent{
					Operation:     cc.operation,
					Attempts:      attempt,
					TotalDuration: outErr.TotalDuration,
					StopReason:    outErr.StopReason,
					Effect:        outErr.Effect,
					Err:           outErr,
				})
				return zero, outErr
			}
		}

		// Withdraw 1 retry token from the shared RetryBudget.
		if r.cfg.Budget != nil && !r.cfg.Budget.TryWithdrawRetry() {
			r.budgetDeniedTotal.Add(1)
			r.exhaustedTotal.Add(1)
			wrappedCause := fmt.Errorf("%w: %w", ErrRetryBudgetExhausted, err)
			if cls.Effect == EffectUncertain || cls.Effect == EffectCommitted {
				r.uncertainOutcomesTotal.Add(1)
				safeCallHook(r.cfg.Hooks.OnUncertainOutcome, UncertainOutcomeEvent{
					Operation:          cc.operation,
					Attempt:            attempt,
					Effect:             cls.Effect,
					ReconciliationHint: cls.ReconcileHint,
					Err:                wrappedCause,
				})
			}
			if cls.ReconcileHint != "" && cc.reconciliationHint == "" {
				cc.reconciliationHint = cls.ReconcileHint
			}
			outErr := buildOutcomeError(cc, attempt, effectiveMaxAttempts, nowAfterAttempt.Sub(startTime),
				StopRetryBudgetExhausted, cls.Effect, cls.Eligibility, replayAllowed, wrappedCause, history)
			safeCallHook(r.cfg.Hooks.OnExhausted, ExhaustedEvent{
				Operation:     cc.operation,
				Attempts:      attempt,
				TotalDuration: outErr.TotalDuration,
				StopReason:    outErr.StopReason,
				Effect:        outErr.Effect,
				Err:           outErr,
			})
			return zero, outErr
		}

		r.retriesScheduledTotal.Add(1)
		var remForEvent time.Duration
		if !budgetDeadline.IsZero() {
			remForEvent = budgetDeadline.Sub(nowAfterAttempt)
		}
		safeCallHook(r.cfg.Hooks.OnRetryDelay, RetryDelayEvent{
			Operation:       cc.operation,
			NextAttempt:     attempt + 1,
			Delay:           waitDelay,
			RetryAfterDelay: cls.RetryAfter,
			RemainingBudget: remForEvent,
			Cause:           err,
		})

		pendingBackoffBefore = waitDelay
		if waitDelay > 0 {
			sleepCtx := ctx
			var cancelSleep context.CancelFunc
			if !budgetDeadline.IsZero() {
				sleepCtx, cancelSleep = clockWithDeadline(r.cfg.Clock, ctx, budgetDeadline)
			}
			sleepErr := r.cfg.Clock.Sleep(sleepCtx, waitDelay)
			if cancelSleep != nil {
				cancelSleep()
			}
			if sleepErr != nil {
				r.exhaustedTotal.Add(1)
				reason := StopCallerCanceled
				cause := sleepErr
				if ctx.Err() == nil && !budgetDeadline.IsZero() && !r.cfg.Clock.Now().Before(budgetDeadline) {
					r.timeBudgetExhaustedTotal.Add(1)
					reason = StopTimeBudgetExhausted
					cause = fmt.Errorf("%w: %w", ErrTimeBudgetExhausted, err)
				}
				outErr := buildOutcomeError(cc, attempt, effectiveMaxAttempts, r.cfg.Clock.Now().Sub(startTime),
					reason, cls.Effect, cls.Eligibility, replayAllowed, cause, history)
				safeCallHook(r.cfg.Hooks.OnExhausted, ExhaustedEvent{
					Operation:     cc.operation,
					Attempts:      attempt,
					TotalDuration: outErr.TotalDuration,
					StopReason:    outErr.StopReason,
					Effect:        outErr.Effect,
					Err:           outErr,
				})
				return zero, outErr
			}
		}
	}

	return zero, ErrRetryExhausted
}

func invokeRetryCallback[T any](ctx context.Context, fn func(context.Context) (T, error)) (val T, err error, panicVal any, panicked bool) {
	defer func() {
		if rec := recover(); rec != nil {
			panicked = true
			panicVal = rec
		}
	}()
	val, err = fn(ctx)
	return val, err, nil, false
}

func lastEffectOrNotStarted(history []AttemptRecord) EffectKnowledge {
	if len(history) == 0 {
		return EffectNotStarted
	}
	return history[len(history)-1].Effect
}

func buildOutcomeError(
	cc callConfig,
	attempts int,
	maxAttempts int,
	totalDur time.Duration,
	stopReason StopReason,
	effect EffectKnowledge,
	eligibility RetryEligibility,
	replayAllowed bool,
	cause error,
	history []AttemptRecord,
) *OutcomeError {
	histCopy := make([]AttemptRecord, len(history))
	copy(histCopy, history)
	return &OutcomeError{
		Operation:          cc.operation,
		Attempts:           attempts,
		MaxAttempts:        maxAttempts,
		TotalDuration:      totalDur,
		StopReason:         stopReason,
		Effect:             effect,
		Eligibility:        eligibility,
		ReplayAllowed:      replayAllowed,
		ReconciliationHint: cc.reconciliationHint,
		Cause:              cause,
		History:            histCopy,
	}
}
