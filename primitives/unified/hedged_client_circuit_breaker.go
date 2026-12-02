package unified

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// =============================================================================
// Wave 5 (v0.11.0): Tail-Tolerant Outbound Hedging & Concurrency-Aware
// Adaptive Circuit Breaker
// =============================================================================

const (
	// HeaderHedgeAttempt marks outbound HTTP requests with their 1-based attempt index ("1" or "2").
	HeaderHedgeAttempt = "X-RawGo-Hedge-Attempt"

	// HeaderIdempotencyKey is the standard HTTP idempotency header enabling safe POST hedging.
	HeaderIdempotencyKey = "Idempotency-Key"

	// HeaderXIdempotencyKey is the alternate HTTP idempotency header enabling safe POST hedging.
	HeaderXIdempotencyKey = "X-Idempotency-Key"

	// HeaderCircuitState is set on 503 responses emitted by AdaptiveCircuitBreaker.WrapHTTP.
	HeaderCircuitState = "X-RawGo-Circuit-State"
)

const (
	hedgeTokenScaleMilli int64 = 1000

	defaultMaxHedgeRatio       = 0.10 // at most 10% hedged secondary attempts across traffic
	defaultMaxBurstHedges      = 10   // bounded token-bucket burst capacity
	defaultFallbackHedgeDelay  = 25 * time.Millisecond
	defaultMinHedgeDelay       = 1 * time.Millisecond
	defaultMaxHedgeDelay       = 2 * time.Second
	defaultLatencyWindowSize   = 256
	defaultMinQuantileSamples  = 16
	defaultLoserBodyDrainBytes = 8 << 10

	defaultCBWindowSize           = 100
	defaultCBMinSamples           = 10
	defaultCBFailureRatio         = 0.50
	defaultCBOpenCooldown         = 5 * time.Second
	defaultCBHalfOpenMaxProbes    = 1
	defaultCBHalfOpenSuccesses    = 1
)

var (
	shedBodyCircuitOpen = []byte(`{"error":"circuit_open","message":"upstream or handler circuit breaker is open"}`)
)

// =============================================================================
// 1. Lock-Free HedgeBudgetBucket & Bounded Rolling Latency Quantile Estimator
// =============================================================================

// HedgeBudgetBucket enforces a lock-free token-bucket ratio cap on hedged secondary attempts
// so sustained brownouts or upstream outages NEVER trigger retry/hedge amplification storms.
//
// Each primary execution credits `round(maxHedgeRatio * 1000)` milli-tokens up to `maxBurst * 1000`,
// and each hedged secondary attempt atomically consumes `1000` milli-tokens.
type HedgeBudgetBucket struct {
	milliTokens  atomic.Int64
	creditMilli  int64
	capMilli     int64
	suppressed   atomic.Uint64
	acquired     atomic.Uint64
}

// NewHedgeBudgetBucket creates a lock-free HedgeBudgetBucket with zero background goroutines.
// If maxHedgeRatio <= 0, defaults to 0.10 (10%). If maxBurst <= 0, defaults to 10.
// initialTokens seeds initial hedge tokens in [0, maxBurst] (pass -1 to seed full maxBurst).
func NewHedgeBudgetBucket(maxHedgeRatio float64, maxBurst int, initialTokens int) *HedgeBudgetBucket {
	if maxHedgeRatio <= 0 || math.IsNaN(maxHedgeRatio) {
		maxHedgeRatio = defaultMaxHedgeRatio
	}
	if maxHedgeRatio > 1.0 {
		maxHedgeRatio = 1.0
	}
	if maxBurst <= 0 {
		maxBurst = defaultMaxBurstHedges
	}
	credit := int64(math.Round(maxHedgeRatio * float64(hedgeTokenScaleMilli)))
	if credit < 1 {
		credit = 1
	}
	capMilli := int64(maxBurst) * hedgeTokenScaleMilli
	var initMilli int64
	if initialTokens < 0 {
		initMilli = capMilli
	} else {
		if initialTokens > maxBurst {
			initialTokens = maxBurst
		}
		initMilli = int64(initialTokens) * hedgeTokenScaleMilli
	}
	b := &HedgeBudgetBucket{
		creditMilli: credit,
		capMilli:    capMilli,
	}
	b.milliTokens.Store(initMilli)
	return b
}

// CreditPrimary atomically credits one primary request's fractional hedge token allowance.
func (b *HedgeBudgetBucket) CreditPrimary() {
	if b == nil {
		return
	}
	for {
		cur := b.milliTokens.Load()
		next := cur + b.creditMilli
		if next > b.capMilli {
			next = b.capMilli
		}
		if next == cur || b.milliTokens.CompareAndSwap(cur, next) {
			return
		}
	}
}

// TryAcquireHedge atomically consumes 1 full hedge token (1000 milli-tokens) if available.
// Returns false and increments BudgetSuppressed when the hedge budget is depleted.
func (b *HedgeBudgetBucket) TryAcquireHedge() bool {
	if b == nil {
		return true
	}
	for {
		cur := b.milliTokens.Load()
		if cur < hedgeTokenScaleMilli {
			b.suppressed.Add(1)
			return false
		}
		if b.milliTokens.CompareAndSwap(cur, cur-hedgeTokenScaleMilli) {
			b.acquired.Add(1)
			return true
		}
	}
}

// AvailableTokens returns the current whole hedge tokens available in the bucket.
func (b *HedgeBudgetBucket) AvailableTokens() int64 {
	if b == nil {
		return 0
	}
	return b.milliTokens.Load() / hedgeTokenScaleMilli
}

// RollingLatencyTracker maintains a bounded circular ring buffer of recent request latencies
// to compute dynamic P95 hedge delays and P99 tail latency telemetry without background goroutines.
type RollingLatencyTracker struct {
	mu          sync.RWMutex
	samples     []int64
	scratch     []int64
	head        int
	count       int
	sampleCount atomic.Int64
	cachedP95Ns atomic.Int64
	dirtyWrites atomic.Uint32
}

// NewRollingLatencyTracker allocates a bounded ring buffer of size windowSize (default 256).
func NewRollingLatencyTracker(windowSize int) *RollingLatencyTracker {
	if windowSize <= 0 {
		windowSize = defaultLatencyWindowSize
	}
	t := &RollingLatencyTracker{
		samples: make([]int64, windowSize),
		scratch: make([]int64, windowSize),
	}
	t.cachedP95Ns.Store(-1)
	return t
}

// Record inserts a non-negative nanosecond latency sample into the circular window.
func (t *RollingLatencyTracker) Record(ns int64) {
	if t == nil {
		return
	}
	if ns < 0 {
		ns = 0
	}
	t.mu.Lock()
	t.samples[t.head] = ns
	t.head++
	if t.head >= len(t.samples) {
		t.head = 0
	}
	if t.count < len(t.samples) {
		t.count++
	}
	cnt := t.count
	t.sampleCount.Store(int64(cnt))
	t.mu.Unlock()

	if t.cachedP95Ns.Load() >= 0 {
		if cnt <= 32 || t.dirtyWrites.Add(1) >= 8 {
			t.dirtyWrites.Store(0)
			t.cachedP95Ns.Store(-1)
		}
	}
}

// QuantileNs returns the q-quantile (q in [0, 1], e.g. 0.95 for P95, 0.99 for P99) in nanoseconds
// and the current sample count.
func (t *RollingLatencyTracker) QuantileNs(q float64) (ns int64, count int) {
	if t == nil {
		return 0, 0
	}
	if q < 0 {
		q = 0
	} else if q > 1 {
		q = 1
	}
	fastCnt := int(t.sampleCount.Load())
	if fastCnt == 0 {
		return 0, 0
	}
	if q == 0.95 {
		if cached := t.cachedP95Ns.Load(); cached >= 0 {
			return cached, fastCnt
		}
	}

	var stackBuf [defaultLatencyWindowSize]int64
	t.mu.RLock()
	n := t.count
	if n == 0 {
		t.mu.RUnlock()
		return 0, 0
	}
	var buf []int64
	if n <= len(stackBuf) {
		buf = stackBuf[:n]
	} else {
		buf = make([]int64, n)
	}
	copy(buf, t.samples[:n])
	t.mu.RUnlock()

	slices.Sort(buf)
	idx := int(math.Ceil(q*float64(n))) - 1
	if idx < 0 {
		idx = 0
	} else if idx >= n {
		idx = n - 1
	}
	val := buf[idx]
	if q == 0.95 {
		t.cachedP95Ns.Store(val)
	}
	return val, n
}

var hedgeTimerPool = sync.Pool{}

func acquireHedgeTimer(d time.Duration) *time.Timer {
	if v := hedgeTimerPool.Get(); v != nil {
		tm := v.(*time.Timer)
		tm.Reset(d)
		return tm
	}
	return time.NewTimer(d)
}

func releaseHedgeTimer(tm *time.Timer) {
	if tm == nil {
		return
	}
	if !tm.Stop() {
		select {
		case <-tm.C:
		default:
		}
	}
	hedgeTimerPool.Put(tm)
}

// =============================================================================
// 2. Generic HedgedExecutor[T] & Outbound HTTP HedgedRoundTripper
// =============================================================================

// HedgeConfig configures HedgedExecutor[T] and HedgedRoundTripper.
// Zero background goroutines are spawned at construction or idle time.
type HedgeConfig struct {
	// HedgeDelay is the fixed wait duration before launching a hedged secondary attempt.
	// When DynamicP95Delay is true (or HedgeDelay <= 0), HedgeDelay acts as the warm-up fallback
	// until MinQuantileSamples latencies have been observed.
	HedgeDelay time.Duration `json:"hedge_delay"`

	// DynamicP95Delay uses the rolling P95 latency from RollingLatencyTracker once
	// MinQuantileSamples have been recorded, clamped to [MinHedgeDelay, MaxHedgeDelay].
	DynamicP95Delay bool `json:"dynamic_p95_delay"`

	// MinHedgeDelay bounds dynamic P95 hedge delays below (default 1ms).
	MinHedgeDelay time.Duration `json:"min_hedge_delay"`

	// MaxHedgeDelay bounds dynamic P95 hedge delays above (default 2s).
	MaxHedgeDelay time.Duration `json:"max_hedge_delay"`

	// MinQuantileSamples is the minimum sample count before DynamicP95Delay activates (default 16).
	MinQuantileSamples int `json:"min_quantile_samples"`

	// LatencyWindowSize is the ring-buffer capacity for rolling P95/P99 calculation (default 256).
	LatencyWindowSize int `json:"latency_window_size"`

	// MaxHedgeRatio caps hedged secondary attempts as a fraction of primary executions (default 0.10 = 10%).
	MaxHedgeRatio float64 `json:"max_hedge_ratio"`

	// MaxBurstHedges caps maximum accumulated hedge tokens in HedgeBudgetBucket (default 10).
	MaxBurstHedges int `json:"max_burst_hedges"`

	// InitialHedgeTokens sets initial whole tokens in HedgeBudgetBucket.
	// 0 seeds min(2, MaxBurstHedges) tokens for cold-start tail protection; < 0 seeds 0 tokens.
	InitialHedgeTokens int `json:"initial_hedge_tokens"`

	// Budget optionally shares a single HedgeBudgetBucket across multiple executors/transports.
	Budget *HedgeBudgetBucket `json:"-"`

	// AllowUnsafePOST permits hedging POST requests that do NOT carry Idempotency-Key / X-Idempotency-Key.
	// Defaults to false so non-idempotent POSTs never double-execute!
	AllowUnsafePOST bool `json:"allow_unsafe_post"`

	// PropagateDeadlineHeaders injects X-RawGo-Timeout-Ms / Grpc-Timeout / X-Request-Deadline
	// onto outbound HTTP attempts when the request context carries a deadline.
	PropagateDeadlineHeaders bool `json:"propagate_deadline_headers"`

	// DeadlineNetworkReserve is subtracted when PropagateDeadlineHeaders is enabled (default 1ms).
	DeadlineNetworkReserve time.Duration `json:"deadline_network_reserve"`
}

// DefaultHedgeConfig returns safe production defaults (10% max hedge budget, 25ms initial delay, dynamic P95).
func DefaultHedgeConfig() HedgeConfig {
	return HedgeConfig{
		HedgeDelay:         defaultFallbackHedgeDelay,
		DynamicP95Delay:    true,
		MinHedgeDelay:      defaultMinHedgeDelay,
		MaxHedgeDelay:      defaultMaxHedgeDelay,
		MinQuantileSamples: defaultMinQuantileSamples,
		LatencyWindowSize:  defaultLatencyWindowSize,
		MaxHedgeRatio:      defaultMaxHedgeRatio,
		MaxBurstHedges:     defaultMaxBurstHedges,
		InitialHedgeTokens: 2,
	}
}

// HedgedStats reports atomic execution, hedge-win, budget-suppression, and tail-latency telemetry.
type HedgedStats struct {
	TotalExecutions       uint64 `json:"total_executions"`
	PrimaryWins           uint64 `json:"primary_wins"`
	HedgeWins             uint64 `json:"hedge_wins"`
	HedgesLaunched        uint64 `json:"hedges_launched"`
	BudgetSuppressed      uint64 `json:"budget_suppressed"`
	NonIdempotentBypassed uint64 `json:"non_idempotent_bypassed"`
	TotalFailures         uint64 `json:"total_failures"`
	AvailableHedgeTokens  int64  `json:"available_hedge_tokens"`
	RollingP95Ns          int64  `json:"rolling_p95_ns"`
	TailP99Ns             int64  `json:"tail_p99_ns"`
}

type hedgeAttemptOutcome[T any] struct {
	val       T
	err       error
	attempt   int
	elapsedNs int64
}

type hedgeCoord[T any] struct {
	mu        sync.Mutex
	closed    bool
	onDiscard func(T)
	ch        chan hedgeAttemptOutcome[T]
}

func (c *hedgeCoord[T]) deliver(out hedgeAttemptOutcome[T]) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		if out.err == nil && c.onDiscard != nil {
			c.onDiscard(out.val)
		}
		return
	}
	c.ch <- out
	c.mu.Unlock()
}

func (c *hedgeCoord[T]) closeAndDrain() {
	c.mu.Lock()
	c.closed = true
	for len(c.ch) > 0 {
		leftover := <-c.ch
		if leftover.err == nil && c.onDiscard != nil {
			c.onDiscard(leftover.val)
		}
	}
	c.mu.Unlock()
}

// HedgedExecutor executes idempotent operations with tail-tolerant secondary hedging,
// lock-free HedgeBudgetBucket amplification protection, immediate loser cancellation,
// and deterministic loser resource cleanup.
type HedgedExecutor[T any] struct {
	cfg            HedgeConfig
	budget         *HedgeBudgetBucket
	latency        *RollingLatencyTracker
	onDiscard      func(T)
	onWin          func(T, context.CancelFunc)
	isAcceptable   func(T, error) bool

	totalExecutions       atomic.Uint64
	primaryWins           atomic.Uint64
	hedgeWins             atomic.Uint64
	hedgesLaunched        atomic.Uint64
	budgetSuppressed      atomic.Uint64
	nonIdempotentBypassed atomic.Uint64
	totalFailures         atomic.Uint64
}

// NewHedgedExecutor constructs a generic HedgedExecutor[T] with zero background goroutines.
// Optional onDiscard cleans up any losing/discarded T (for example draining & closing an *http.Response.Body).
func NewHedgedExecutor[T any](cfg HedgeConfig, onDiscard func(T)) *HedgedExecutor[T] {
	norm := normalizeHedgeConfig(cfg)
	budget := norm.Budget
	if budget == nil {
		initTok := norm.InitialHedgeTokens
		if initTok < 0 {
			initTok = 0
		}
		budget = NewHedgeBudgetBucket(norm.MaxHedgeRatio, norm.MaxBurstHedges, initTok)
	}
	return &HedgedExecutor[T]{
		cfg:       norm,
		budget:    budget,
		latency:   NewRollingLatencyTracker(norm.LatencyWindowSize),
		onDiscard: onDiscard,
		isAcceptable: func(_ T, err error) bool {
			return err == nil
		},
	}
}

// SetAcceptPredicate configures when an attempt outcome is considered a winning result.
// When an attempt returns a non-acceptable result (e.g. a 503 response or transient error)
// while the sibling attempt is still in flight, HedgedExecutor waits for the sibling attempt.
func (e *HedgedExecutor[T]) SetAcceptPredicate(fn func(T, error) bool) {
	if e != nil && fn != nil {
		e.isAcceptable = fn
	}
}

func normalizeHedgeConfig(cfg HedgeConfig) HedgeConfig {
	if cfg.HedgeDelay <= 0 && !cfg.DynamicP95Delay {
		cfg.DynamicP95Delay = true
	}
	if cfg.HedgeDelay <= 0 {
		cfg.HedgeDelay = defaultFallbackHedgeDelay
	}
	if cfg.MinHedgeDelay <= 0 {
		cfg.MinHedgeDelay = defaultMinHedgeDelay
	}
	if cfg.MaxHedgeDelay <= 0 {
		cfg.MaxHedgeDelay = defaultMaxHedgeDelay
	}
	if cfg.MaxHedgeDelay < cfg.MinHedgeDelay {
		cfg.MaxHedgeDelay = cfg.MinHedgeDelay
	}
	if cfg.MinQuantileSamples <= 0 {
		cfg.MinQuantileSamples = defaultMinQuantileSamples
	}
	if cfg.LatencyWindowSize <= 0 {
		cfg.LatencyWindowSize = defaultLatencyWindowSize
	}
	if cfg.MaxHedgeRatio <= 0 || math.IsNaN(cfg.MaxHedgeRatio) {
		cfg.MaxHedgeRatio = defaultMaxHedgeRatio
	}
	if cfg.MaxBurstHedges <= 0 {
		cfg.MaxBurstHedges = defaultMaxBurstHedges
	}
	if cfg.InitialHedgeTokens == 0 {
		cfg.InitialHedgeTokens = min(2, cfg.MaxBurstHedges)
	}
	if cfg.DeadlineNetworkReserve <= 0 {
		cfg.DeadlineNetworkReserve = defaultDeadlineNetworkReserve
	}
	return cfg
}

// EffectiveHedgeDelay computes the active hedge wait duration (either fixed HedgeDelay or clamped rolling P95).
func (e *HedgedExecutor[T]) EffectiveHedgeDelay() time.Duration {
	if e == nil {
		return defaultFallbackHedgeDelay
	}
	if !e.cfg.DynamicP95Delay {
		return e.cfg.HedgeDelay
	}
	if int(e.latency.sampleCount.Load()) < e.cfg.MinQuantileSamples {
		return e.cfg.HedgeDelay
	}
	p95Ns, count := e.latency.QuantileNs(0.95)
	if count < e.cfg.MinQuantileSamples || p95Ns <= 0 {
		return e.cfg.HedgeDelay
	}
	d := time.Duration(p95Ns)
	if d < e.cfg.MinHedgeDelay {
		d = e.cfg.MinHedgeDelay
	} else if d > e.cfg.MaxHedgeDelay {
		d = e.cfg.MaxHedgeDelay
	}
	return d
}

// Execute runs fn with tail-tolerant hedging when idempotent == true, or directly on the caller's
// goroutine with zero hedging overhead when idempotent == false.
func (e *HedgedExecutor[T]) Execute(
	ctx context.Context,
	idempotent bool,
	fn func(attemptCtx context.Context, attempt int) (T, error),
) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}

	e.totalExecutions.Add(1)
	callStart := time.Now()

	// Non-idempotent operations NEVER hedge and run directly on the calling goroutine.
	if !idempotent {
		e.nonIdempotentBypassed.Add(1)
		e.budget.CreditPrimary()
		val, err := fn(ctx, 1)
		elapsed := time.Since(callStart).Nanoseconds()
		if e.isAcceptable(val, err) {
			e.primaryWins.Add(1)
			e.latency.Record(elapsed)
		} else {
			e.totalFailures.Add(1)
		}
		return val, err
	}

	e.budget.CreditPrimary()
	hedgeDelay := e.EffectiveHedgeDelay()

	// If caller context has a deadline tighter than hedgeDelay, run single primary directly without timer overhead.
	if dl, hasDL := ctx.Deadline(); hasDL && time.Until(dl) <= hedgeDelay {
		val, err := fn(ctx, 1)
		elapsed := time.Since(callStart).Nanoseconds()
		if e.isAcceptable(val, err) {
			e.primaryWins.Add(1)
			e.latency.Record(elapsed)
		} else {
			e.totalFailures.Add(1)
		}
		return val, err
	}

	coord := &hedgeCoord[T]{
		onDiscard: e.onDiscard,
		ch:        make(chan hedgeAttemptOutcome[T], 2),
	}

	primaryCtx, cancelPrimary := context.WithCancel(ctx)
	go func() {
		t0 := time.Now()
		v, err := fn(primaryCtx, 1)
		coord.deliver(hedgeAttemptOutcome[T]{
			val:       v,
			err:       err,
			attempt:   1,
			elapsedNs: time.Since(t0).Nanoseconds(),
		})
	}()

	timer := acquireHedgeTimer(hedgeDelay)
	defer func() {
		if timer != nil {
			releaseHedgeTimer(timer)
		}
	}()

	// Phase 1: Wait up to hedgeDelay for primary completion or parent context cancellation.
	finalizeWin := func(val T, cancelWinner context.CancelFunc) {
		if e.onWin != nil {
			e.onWin(val, cancelWinner)
		} else {
			cancelWinner()
		}
	}

	select {
	case out := <-coord.ch:
		releaseHedgeTimer(timer)
		timer = nil
		coord.closeAndDrain()
		totalElapsed := time.Since(callStart).Nanoseconds()
		if e.isAcceptable(out.val, out.err) {
			finalizeWin(out.val, cancelPrimary)
			e.primaryWins.Add(1)
			e.latency.Record(totalElapsed)
			return out.val, out.err
		}
		cancelPrimary()
		// Primary failed BEFORE hedgeDelay! Check if we can hedge immediately as recovery.
		if ctx.Err() != nil || !e.budget.TryAcquireHedge() {
			if ctx.Err() == nil {
				e.budgetSuppressed.Add(1)
			}
			e.totalFailures.Add(1)
			return out.val, out.err
		}
		// Discard failed primary value if non-nil (e.g. HTTP 503 response body) before trying secondary.
		if out.err == nil && e.onDiscard != nil {
			e.onDiscard(out.val)
		}
		e.hedgesLaunched.Add(1)
		hedgeCtx, cancelHedge := context.WithCancel(ctx)
		v2, err2 := fn(hedgeCtx, 2)
		totalElapsed2 := time.Since(callStart).Nanoseconds()
		if e.isAcceptable(v2, err2) {
			finalizeWin(v2, cancelHedge)
			e.hedgeWins.Add(1)
			e.latency.Record(totalElapsed2)
			return v2, err2
		}
		cancelHedge()
		e.totalFailures.Add(1)
		return v2, err2

	case <-ctx.Done():
		releaseHedgeTimer(timer)
		timer = nil
		cancelPrimary()
		coord.closeAndDrain()
		e.totalFailures.Add(1)
		return zero, ctx.Err()

	case <-timer.C:
		releaseHedgeTimer(timer)
		timer = nil
		// Primary has exceeded hedgeDelay while still in flight!
	}

	// Phase 2: Consult lock-free HedgeBudgetBucket before launching secondary attempt.
	if !e.budget.TryAcquireHedge() {
		e.budgetSuppressed.Add(1)
		select {
		case out := <-coord.ch:
			coord.closeAndDrain()
			totalElapsed := time.Since(callStart).Nanoseconds()
			if e.isAcceptable(out.val, out.err) {
				finalizeWin(out.val, cancelPrimary)
				e.primaryWins.Add(1)
				e.latency.Record(totalElapsed)
			} else {
				cancelPrimary()
				e.totalFailures.Add(1)
			}
			return out.val, out.err
		case <-ctx.Done():
			cancelPrimary()
			coord.closeAndDrain()
			e.totalFailures.Add(1)
			return zero, ctx.Err()
		}
	}

	// Launch secondary hedged attempt (attempt = 2) concurrently with primary!
	e.hedgesLaunched.Add(1)
	hedgeCtx, cancelHedge := context.WithCancel(ctx)
	go func() {
		t0 := time.Now()
		v, err := fn(hedgeCtx, 2)
		coord.deliver(hedgeAttemptOutcome[T]{
			val:       v,
			err:       err,
			attempt:   2,
			elapsedNs: time.Since(t0).Nanoseconds(),
		})
	}()

	cancelBoth := func() {
		cancelPrimary()
		cancelHedge()
		coord.closeAndDrain()
	}

	// Phase 3: First acceptable winner cancels the sibling immediately while preserving winner lifecycle!
	select {
	case first := <-coord.ch:
		if e.isAcceptable(first.val, first.err) {
			if first.attempt == 1 {
				cancelHedge()
				coord.closeAndDrain()
				finalizeWin(first.val, cancelPrimary)
				e.primaryWins.Add(1)
			} else {
				cancelPrimary()
				coord.closeAndDrain()
				finalizeWin(first.val, cancelHedge)
				e.hedgeWins.Add(1)
			}
			totalElapsed := time.Since(callStart).Nanoseconds()
			e.latency.Record(totalElapsed)
			return first.val, first.err
		}

		// First finisher failed (e.g. 503 or transient error); wait for the sibling still in flight!
		select {
		case second := <-coord.ch:
			if e.isAcceptable(second.val, second.err) {
				if first.err == nil && e.onDiscard != nil {
					e.onDiscard(first.val)
				}
				if second.attempt == 1 {
					cancelHedge()
					coord.closeAndDrain()
					finalizeWin(second.val, cancelPrimary)
					e.primaryWins.Add(1)
				} else {
					cancelPrimary()
					coord.closeAndDrain()
					finalizeWin(second.val, cancelHedge)
					e.hedgeWins.Add(1)
				}
				totalElapsed := time.Since(callStart).Nanoseconds()
				e.latency.Record(totalElapsed)
				return second.val, second.err
			}
			cancelBoth()
			// Both failed: clean up second if needed and return first non-canceled failure.
			if second.err == nil && e.onDiscard != nil {
				e.onDiscard(second.val)
			}
			e.totalFailures.Add(1)
			return first.val, first.err

		case <-ctx.Done():
			if first.err == nil && e.onDiscard != nil {
				e.onDiscard(first.val)
			}
			cancelBoth()
			e.totalFailures.Add(1)
			return zero, ctx.Err()
		}

	case <-ctx.Done():
		cancelBoth()
		e.totalFailures.Add(1)
		return zero, ctx.Err()
	}
}

// ExecuteIdempotent is a convenience wrapper calling Execute(ctx, true, fn).
func (e *HedgedExecutor[T]) ExecuteIdempotent(
	ctx context.Context,
	fn func(attemptCtx context.Context, attempt int) (T, error),
) (T, error) {
	return e.Execute(ctx, true, fn)
}

// Stats returns a point-in-time HedgedStats telemetry snapshot including rolling P95 and tail P99 latencies.
func (e *HedgedExecutor[T]) Stats() HedgedStats {
	if e == nil {
		return HedgedStats{}
	}
	p95, _ := e.latency.QuantileNs(0.95)
	p99, _ := e.latency.QuantileNs(0.99)
	return HedgedStats{
		TotalExecutions:       e.totalExecutions.Load(),
		PrimaryWins:           e.primaryWins.Load(),
		HedgeWins:             e.hedgeWins.Load(),
		HedgesLaunched:        e.hedgesLaunched.Load(),
		BudgetSuppressed:      e.budgetSuppressed.Load(),
		NonIdempotentBypassed: e.nonIdempotentBypassed.Load(),
		TotalFailures:         e.totalFailures.Load(),
		AvailableHedgeTokens:  e.budget.AvailableTokens(),
		RollingP95Ns:          p95,
		TailP99Ns:             p99,
	}
}

// DrainAndCloseHTTPResponse drains up to 8 KiB (permitting HTTP keep-alive connection reuse)
// and closes resp.Body cleanly with zero FD or goroutine leaks.
func DrainAndCloseHTTPResponse(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, defaultLoserBodyDrainBytes))
	_ = resp.Body.Close()
}

// IsHTTPRequestHedgeable evaluates whether an outbound *http.Request is safe to hedge:
//   - Body must be nil, http.NoBody, or replayable via req.GetBody != nil.
//   - Method must be GET, HEAD, OPTIONS, PUT, DELETE, TRACE, or POST/PATCH carrying a non-empty
//     `Idempotency-Key` or `X-Idempotency-Key` header (unless allowUnsafePOST is explicitly true).
func IsHTTPRequestHedgeable(req *http.Request, allowUnsafePOST bool) bool {
	if req == nil {
		return false
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return false
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete, http.MethodTrace:
		return true
	case http.MethodPost, http.MethodPatch:
		if allowUnsafePOST {
			return true
		}
		if strings.TrimSpace(req.Header.Get(HeaderIdempotencyKey)) != "" {
			return true
		}
		if strings.TrimSpace(req.Header.Get(HeaderXIdempotencyKey)) != "" {
			return true
		}
		return false
	default:
		return false
	}
}

// HedgedRoundTripper is a tail-tolerant outbound http.RoundTripper wrapping any base RoundTripper
// (including CircuitBreakerRoundTripper) with zero idle background goroutines.
type HedgedRoundTripper struct {
	base      http.RoundTripper
	cfg       HedgeConfig
	exec      *HedgedExecutor[*http.Response]
	canHedge  func(*http.Request) bool
}

type hedgedBodyCloser struct {
	io.ReadCloser
	once   sync.Once
	cancel context.CancelFunc
}

func (b *hedgedBodyCloser) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.cancel)
	return err
}

// NewHedgedRoundTripper wraps base (defaulting to http.DefaultTransport if nil) with tail-tolerant hedging.
func NewHedgedRoundTripper(base http.RoundTripper, cfg HedgeConfig) *HedgedRoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	norm := normalizeHedgeConfig(cfg)
	exec := NewHedgedExecutor[*http.Response](norm, DrainAndCloseHTTPResponse)
	exec.onWin = func(resp *http.Response, cancelWinner context.CancelFunc) {
		if resp == nil || resp.Body == nil || resp.Body == http.NoBody {
			cancelWinner()
			return
		}
		resp.Body = &hedgedBodyCloser{
			ReadCloser: resp.Body,
			cancel:     cancelWinner,
		}
	}
	exec.SetAcceptPredicate(func(resp *http.Response, err error) bool {
		if err != nil || resp == nil {
			return false
		}
		// Treat 5xx server errors (500, 502, 503, 504) and 429 overload as hedgeable when a sibling is in flight.
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return false
		}
		return true
	})
	return &HedgedRoundTripper{
		base: base,
		cfg:  norm,
		exec: exec,
	}
}

// SetCanHedge overrides the default IsHTTPRequestHedgeable predicate if non-nil.
func (rt *HedgedRoundTripper) SetCanHedge(fn func(*http.Request) bool) {
	if rt != nil {
		rt.canHedge = fn
	}
}

// RoundTrip implements http.RoundTripper.
func (rt *HedgedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, ErrInvalidConfig
	}
	hedgeable := IsHTTPRequestHedgeable(req, rt.cfg.AllowUnsafePOST)
	if rt.canHedge != nil {
		hedgeable = rt.canHedge(req)
		if hedgeable && req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
			hedgeable = false
		}
	}

	// Fast non-hedged path: avoid cloning when non-idempotent unless deadline header injection is requested.
	if !hedgeable {
		return rt.exec.Execute(req.Context(), false, func(attemptCtx context.Context, _ int) (*http.Response, error) {
			outReq := req
			if rt.cfg.PropagateDeadlineHeaders {
				outReq = req.Clone(attemptCtx)
				InjectOutboundDeadlineHeaders(attemptCtx, outReq.Header, rt.cfg.DeadlineNetworkReserve)
			}
			return rt.base.RoundTrip(outReq)
		})
	}

	return rt.exec.Execute(req.Context(), true, func(attemptCtx context.Context, attempt int) (*http.Response, error) {
		cloned := req.Clone(attemptCtx)
		if req.Body != nil && req.Body != http.NoBody && req.GetBody != nil {
			freshBody, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			cloned.Body = freshBody
		}
		if attempt >= 2 {
			cloned.Header.Set(HeaderHedgeAttempt, strconv.Itoa(attempt))
		} else if cloned.Header.Get(HeaderHedgeAttempt) == "" {
			cloned.Header.Set(HeaderHedgeAttempt, "1")
		}
		if rt.cfg.PropagateDeadlineHeaders {
			InjectOutboundDeadlineHeaders(attemptCtx, cloned.Header, rt.cfg.DeadlineNetworkReserve)
		}
		return rt.base.RoundTrip(cloned)
	})
}

// Stats returns a point-in-time HedgedStats telemetry snapshot.
func (rt *HedgedRoundTripper) Stats() HedgedStats {
	if rt == nil {
		return HedgedStats{}
	}
	return rt.exec.Stats()
}

// Executor returns the underlying *HedgedExecutor[*http.Response].
func (rt *HedgedRoundTripper) Executor() *HedgedExecutor[*http.Response] {
	if rt == nil {
		return nil
	}
	return rt.exec
}

// =============================================================================
// 3. Concurrency-Aware AdaptiveCircuitBreaker & CircuitBreakerRoundTripper
// =============================================================================

// CircuitState represents the Closed -> Open -> Half-Open state machine of AdaptiveCircuitBreaker.
type CircuitState string

const (
	CircuitClosed   CircuitState = "CLOSED"
	CircuitOpen     CircuitState = "OPEN"
	CircuitHalfOpen CircuitState = "HALF_OPEN"
)

// CircuitBreakerConfig configures AdaptiveCircuitBreaker.
type CircuitBreakerConfig struct {
	// WindowSize is the sliding ring-buffer sample count in Closed state (default 100).
	WindowSize int `json:"window_size"`

	// MinSamples is the minimum recorded calls in the sliding window before FailureRatioThreshold can trip Open (default 10).
	MinSamples int `json:"min_samples"`

	// FailureRatioThreshold in (0, 1] trips Closed -> Open when failures/samples >= threshold (default 0.50).
	FailureRatioThreshold float64 `json:"failure_ratio_threshold"`

	// OpenCooldown is how long the breaker stays Open before transitioning to Half-Open on the next request (default 5s).
	OpenCooldown time.Duration `json:"open_cooldown"`

	// HalfOpenMaxProbes bounds concurrent trial requests permitted in Half-Open state (default 1 = single-flight probe!).
	HalfOpenMaxProbes int `json:"half_open_max_probes"`

	// HalfOpenSuccessThreshold is the consecutive probe successes required to close the breaker from Half-Open (default 1).
	HalfOpenSuccessThreshold int `json:"half_open_success_threshold"`

	// MaxConcurrentInFlight optionally caps concurrent in-flight requests when Closed (0 = unlimited).
	MaxConcurrentInFlight int `json:"max_concurrent_in_flight"`

	// CountContextCanceledAsFailure controls whether local caller context.Canceled counts as an upstream failure.
	// Defaults to false so hedged loser cancellations NEVER trip the upstream circuit breaker!
	CountContextCanceledAsFailure bool `json:"count_context_canceled_as_failure"`

	// Clock is an optional injectable time source for deterministic testing (defaults to time.Now).
	Clock func() time.Time `json:"-"`
}

// DefaultCircuitBreakerConfig returns production defaults for AdaptiveCircuitBreaker.
func DefaultCircuitBreakerConfig() CircuitBreakerConfig {
	return CircuitBreakerConfig{
		WindowSize:               defaultCBWindowSize,
		MinSamples:               defaultCBMinSamples,
		FailureRatioThreshold:    defaultCBFailureRatio,
		OpenCooldown:             defaultCBOpenCooldown,
		HalfOpenMaxProbes:        defaultCBHalfOpenMaxProbes,
		HalfOpenSuccessThreshold: defaultCBHalfOpenSuccesses,
	}
}

// CircuitBreakerSnapshot captures point-in-time state, sliding-window health, and transition telemetry.
type CircuitBreakerSnapshot struct {
	State                CircuitState `json:"state"`
	WindowSamples        int          `json:"window_samples"`
	WindowFailures       int          `json:"window_failures"`
	FailureRatio         float64      `json:"failure_ratio"`
	InFlight             int          `json:"in_flight"`
	HalfOpenInFlight     int          `json:"half_open_in_flight"`
	HalfOpenSuccesses    int          `json:"half_open_successes"`
	TotalAllowed         uint64       `json:"total_allowed"`
	TotalRejectedOpen    uint64       `json:"total_rejected_open"`
	TotalSuccesses       uint64       `json:"total_successes"`
	TotalFailures        uint64       `json:"total_failures"`
	TransitionsToOpen    uint64       `json:"transitions_to_open"`
	TransitionsToHalf    uint64       `json:"transitions_to_half_open"`
	TransitionsToClosed  uint64       `json:"transitions_to_closed"`
}

// AdaptiveCircuitBreaker implements a concurrency-aware Closed -> Open -> Half-Open state machine
// with a ring-buffer sliding failure-ratio window, minimum sample gating, and bounded/single-flight
// Half-Open probe admission. Zero background goroutines are spawned.
type AdaptiveCircuitBreaker struct {
	cfg   CircuitBreakerConfig
	clock func() time.Time

	mu                sync.Mutex
	state             CircuitState
	generation        uint64
	openedAt          time.Time
	ring              []bool // true = failure, false = success
	ringHead          int
	ringCount         int
	ringFailures      int
	inFlight          int
	halfOpenInFlight  int
	halfOpenSuccesses int

	totalAllowed        atomic.Uint64
	totalRejectedOpen   atomic.Uint64
	totalSuccesses      atomic.Uint64
	totalFailures       atomic.Uint64
	transitionsToOpen   atomic.Uint64
	transitionsToHalf   atomic.Uint64
	transitionsToClosed atomic.Uint64
}

// NewAdaptiveCircuitBreaker creates an AdaptiveCircuitBreaker in CircuitClosed state with zero goroutines.
func NewAdaptiveCircuitBreaker(cfg CircuitBreakerConfig) *AdaptiveCircuitBreaker {
	if cfg.WindowSize <= 0 {
		cfg.WindowSize = defaultCBWindowSize
	}
	if cfg.MinSamples <= 0 {
		cfg.MinSamples = defaultCBMinSamples
	}
	if cfg.MinSamples > cfg.WindowSize {
		cfg.MinSamples = cfg.WindowSize
	}
	if cfg.FailureRatioThreshold <= 0 || math.IsNaN(cfg.FailureRatioThreshold) {
		cfg.FailureRatioThreshold = defaultCBFailureRatio
	}
	if cfg.FailureRatioThreshold > 1.0 {
		cfg.FailureRatioThreshold = 1.0
	}
	if cfg.OpenCooldown <= 0 {
		cfg.OpenCooldown = defaultCBOpenCooldown
	}
	if cfg.HalfOpenMaxProbes <= 0 {
		cfg.HalfOpenMaxProbes = defaultCBHalfOpenMaxProbes
	}
	if cfg.HalfOpenSuccessThreshold <= 0 {
		cfg.HalfOpenSuccessThreshold = defaultCBHalfOpenSuccesses
	}
	clk := cfg.Clock
	if clk == nil {
		clk = time.Now
	}
	return &AdaptiveCircuitBreaker{
		cfg:   cfg,
		clock: clk,
		state: CircuitClosed,
		ring:  make([]bool, cfg.WindowSize),
	}
}

func (cb *AdaptiveCircuitBreaker) advanceOpenIfReadyLocked(now time.Time) {
	if cb.state == CircuitOpen && !now.Before(cb.openedAt.Add(cb.cfg.OpenCooldown)) {
		cb.state = CircuitHalfOpen
		cb.generation++
		cb.halfOpenInFlight = 0
		cb.halfOpenSuccesses = 0
		cb.transitionsToHalf.Add(1)
	}
}

func (cb *AdaptiveCircuitBreaker) resetWindowLocked() {
	clear(cb.ring)
	cb.ringHead = 0
	cb.ringCount = 0
	cb.ringFailures = 0
}

func (cb *AdaptiveCircuitBreaker) tripOpenLocked(now time.Time) {
	cb.state = CircuitOpen
	cb.generation++
	cb.openedAt = now
	cb.halfOpenInFlight = 0
	cb.halfOpenSuccesses = 0
	cb.transitionsToOpen.Add(1)
}

func (cb *AdaptiveCircuitBreaker) recordWindowOutcomeLocked(failed bool, now time.Time) {
	if cb.ringCount == len(cb.ring) {
		if cb.ring[cb.ringHead] {
			cb.ringFailures--
		}
	} else {
		cb.ringCount++
	}
	cb.ring[cb.ringHead] = failed
	if failed {
		cb.ringFailures++
	}
	cb.ringHead++
	if cb.ringHead >= len(cb.ring) {
		cb.ringHead = 0
	}

	if cb.ringCount >= cb.cfg.MinSamples {
		ratio := float64(cb.ringFailures) / float64(cb.ringCount)
		if ratio >= cb.cfg.FailureRatioThreshold {
			cb.tripOpenLocked(now)
		}
	}
}

// Allow checks circuit admission before executing I/O.
// When admitted, returns a single-use release(outcome) callback where outcome is CircuitOutcomeSuccess,
// CircuitOutcomeFailure, or CircuitOutcomeNeutral (for cancelled local hedges that shouldn't skew health).
// When Open or when Half-Open probe slots are full, fast-fails immediately with ErrCircuitOpen.
type CircuitOutcome uint8

const (
	CircuitOutcomeSuccess CircuitOutcome = iota
	CircuitOutcomeFailure
	CircuitOutcomeNeutral
)

// Allow admits one execution or fast-fails with ErrCircuitOpen.
func (cb *AdaptiveCircuitBreaker) Allow() (release func(CircuitOutcome), err error) {
	if cb == nil {
		return func(CircuitOutcome) {}, nil
	}
	now := cb.clock()

	cb.mu.Lock()
	cb.advanceOpenIfReadyLocked(now)

	switch cb.state {
	case CircuitOpen:
		cb.mu.Unlock()
		cb.totalRejectedOpen.Add(1)
		return nil, ErrCircuitOpen

	case CircuitHalfOpen:
		if cb.halfOpenInFlight >= cb.cfg.HalfOpenMaxProbes {
			cb.mu.Unlock()
			cb.totalRejectedOpen.Add(1)
			return nil, ErrCircuitOpen
		}
		gen := cb.generation
		cb.halfOpenInFlight++
		cb.inFlight++
		cb.mu.Unlock()
		cb.totalAllowed.Add(1)

		var once sync.Once
		return func(outcome CircuitOutcome) {
			once.Do(func() {
				cb.completeAttempt(gen, true, outcome)
			})
		}, nil

	default: // CircuitClosed
		if cb.cfg.MaxConcurrentInFlight > 0 && cb.inFlight >= cb.cfg.MaxConcurrentInFlight {
			cb.mu.Unlock()
			cb.totalRejectedOpen.Add(1)
			return nil, ErrCircuitOpen
		}
		gen := cb.generation
		cb.inFlight++
		cb.mu.Unlock()
		cb.totalAllowed.Add(1)

		var once sync.Once
		return func(outcome CircuitOutcome) {
			once.Do(func() {
				cb.completeAttempt(gen, false, outcome)
			})
		}, nil
	}
}

func (cb *AdaptiveCircuitBreaker) completeAttempt(gen uint64, wasHalfOpenProbe bool, outcome CircuitOutcome) {
	now := cb.clock()
	switch outcome {
	case CircuitOutcomeSuccess:
		cb.totalSuccesses.Add(1)
	case CircuitOutcomeFailure:
		cb.totalFailures.Add(1)
	}

	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.inFlight > 0 {
		cb.inFlight--
	}
	if wasHalfOpenProbe && cb.generation == gen && cb.halfOpenInFlight > 0 {
		cb.halfOpenInFlight--
	}

	// Ignore stale completions from a prior state generation or neutral (locally canceled) attempts.
	if cb.generation != gen || outcome == CircuitOutcomeNeutral {
		return
	}

	if wasHalfOpenProbe && cb.state == CircuitHalfOpen {
		if outcome == CircuitOutcomeFailure {
			cb.tripOpenLocked(now)
			return
		}
		cb.halfOpenSuccesses++
		if cb.halfOpenSuccesses >= cb.cfg.HalfOpenSuccessThreshold {
			cb.state = CircuitClosed
			cb.generation++
			cb.halfOpenInFlight = 0
			cb.halfOpenSuccesses = 0
			cb.resetWindowLocked()
			cb.transitionsToClosed.Add(1)
		}
		return
	}

	if cb.state == CircuitClosed {
		cb.recordWindowOutcomeLocked(outcome == CircuitOutcomeFailure, now)
	}
}

// ClassifyError maps an execution error to CircuitOutcomeSuccess, CircuitOutcomeFailure, or CircuitOutcomeNeutral.
func (cb *AdaptiveCircuitBreaker) ClassifyError(err error) CircuitOutcome {
	if err == nil {
		return CircuitOutcomeSuccess
	}
	if !cb.cfg.CountContextCanceledAsFailure && errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return CircuitOutcomeNeutral
	}
	return CircuitOutcomeFailure
}

// Execute runs fn if admitted by the circuit breaker, recording the resulting outcome automatically.
func (cb *AdaptiveCircuitBreaker) Execute(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	release, err := cb.Allow()
	if err != nil {
		return err
	}
	outcome := CircuitOutcomeFailure
	defer func() {
		release(outcome)
	}()
	callErr := fn(ctx)
	outcome = cb.ClassifyError(callErr)
	return callErr
}

// State returns the current CircuitState (advancing Open -> Half-Open if OpenCooldown has elapsed).
func (cb *AdaptiveCircuitBreaker) State() CircuitState {
	if cb == nil {
		return CircuitClosed
	}
	now := cb.clock()
	cb.mu.Lock()
	cb.advanceOpenIfReadyLocked(now)
	st := cb.state
	cb.mu.Unlock()
	return st
}

// Snapshot returns a point-in-time CircuitBreakerSnapshot.
func (cb *AdaptiveCircuitBreaker) Snapshot() CircuitBreakerSnapshot {
	if cb == nil {
		return CircuitBreakerSnapshot{State: CircuitClosed}
	}
	now := cb.clock()
	cb.mu.Lock()
	cb.advanceOpenIfReadyLocked(now)
	var ratio float64
	if cb.ringCount > 0 {
		ratio = float64(cb.ringFailures) / float64(cb.ringCount)
	}
	snap := CircuitBreakerSnapshot{
		State:               cb.state,
		WindowSamples:       cb.ringCount,
		WindowFailures:      cb.ringFailures,
		FailureRatio:        ratio,
		InFlight:            cb.inFlight,
		HalfOpenInFlight:    cb.halfOpenInFlight,
		HalfOpenSuccesses:   cb.halfOpenSuccesses,
		TotalAllowed:        cb.totalAllowed.Load(),
		TotalRejectedOpen:   cb.totalRejectedOpen.Load(),
		TotalSuccesses:      cb.totalSuccesses.Load(),
		TotalFailures:       cb.totalFailures.Load(),
		TransitionsToOpen:   cb.transitionsToOpen.Load(),
		TransitionsToHalf:   cb.transitionsToHalf.Load(),
		TransitionsToClosed: cb.transitionsToClosed.Load(),
	}
	cb.mu.Unlock()
	return snap
}

type cbStatusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *cbStatusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *cbStatusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// WrapHTTP wraps an http.Handler with AdaptiveCircuitBreaker admission, shedding fast with
// 503 Service Unavailable (`X-RawGo-Circuit-State: OPEN`) when the breaker is Open or Half-Open probe-saturated.
func (cb *AdaptiveCircuitBreaker) WrapHTTP(next http.Handler) http.Handler {
	if next == nil {
		next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	if cb == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, err := cb.Allow()
		if err != nil {
			h := w.Header()
			h.Set(HeaderCircuitState, string(cb.State()))
			h.Set("Retry-After", strconv.Itoa(max(1, int(cb.cfg.OpenCooldown.Seconds()))))
			h.Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(shedBodyCircuitOpen)
			return
		}
		rec := &cbStatusRecorder{ResponseWriter: w, status: http.StatusOK}
		outcome := CircuitOutcomeFailure
		defer func() {
			release(outcome)
		}()
		next.ServeHTTP(rec, r)
		if rec.status >= 500 {
			outcome = CircuitOutcomeFailure
		} else {
			outcome = CircuitOutcomeSuccess
		}
	})
}

// CircuitBreakerRoundTripperOptions configures optional deadline-budget gating and 503 synthesis
// on CircuitBreakerRoundTripper.
type CircuitBreakerRoundTripperOptions struct {
	// DeadlineController optionally enforces remaining deadline budget before network I/O
	// and injects outbound X-RawGo-Timeout-Ms / Grpc-Timeout / X-Request-Deadline headers!
	DeadlineController *DeadlineBudgetController

	// Synthesize503OnOpen returns a synthetic 503 *http.Response instead of ErrCircuitOpen when true.
	Synthesize503OnOpen bool

	// IsFailureResponse classifies HTTP responses (default: StatusCode >= 500 or 429).
	IsFailureResponse func(*http.Response) bool
}

// CircuitBreakerRoundTripper wraps an outbound http.RoundTripper with AdaptiveCircuitBreaker
// fast-fail protection and optional DeadlineBudgetController pre-flight shedding & header propagation.
type CircuitBreakerRoundTripper struct {
	base    http.RoundTripper
	breaker *AdaptiveCircuitBreaker
	opts    CircuitBreakerRoundTripperOptions
}

// NewCircuitBreakerRoundTripper constructs an outbound http.RoundTripper guarded by breaker.
func NewCircuitBreakerRoundTripper(
	base http.RoundTripper,
	breaker *AdaptiveCircuitBreaker,
	opts ...CircuitBreakerRoundTripperOptions,
) *CircuitBreakerRoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if breaker == nil {
		breaker = NewAdaptiveCircuitBreaker(DefaultCircuitBreakerConfig())
	}
	var o CircuitBreakerRoundTripperOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.IsFailureResponse == nil {
		o.IsFailureResponse = func(resp *http.Response) bool {
			return resp != nil && (resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests)
		}
	}
	return &CircuitBreakerRoundTripper{
		base:    base,
		breaker: breaker,
		opts:    o,
	}
}

// Breaker returns the underlying *AdaptiveCircuitBreaker.
func (rt *CircuitBreakerRoundTripper) Breaker() *AdaptiveCircuitBreaker {
	if rt == nil {
		return nil
	}
	return rt.breaker
}

// RoundTrip implements http.RoundTripper, fast-failing BEFORE network I/O when the circuit is Open
// or when the request context lacks sufficient remaining DeadlineBudgetController budget.
func (rt *CircuitBreakerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, ErrInvalidConfig
	}
	ctx := req.Context()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Pre-flight DeadlineBudgetController gate: shed expired/insufficient-budget calls BEFORE tripping breaker!
	outReq := req
	if dbc := rt.opts.DeadlineController; dbc != nil {
		if dl, hasDL := ctx.Deadline(); hasDL {
			rem := dl.Sub(dbc.now()) - dbc.policy.NetworkOverheadReserve
			if rem <= 0 || rem < dbc.policy.MinRemainingBudget {
				return nil, ErrDeadlineBudgetExceeded
			}
			outReq = req.Clone(ctx)
			InjectOutboundDeadlineHeaders(ctx, outReq.Header, dbc.policy.NetworkOverheadReserve)
		}
	}

	release, err := rt.breaker.Allow()
	if err != nil {
		if rt.opts.Synthesize503OnOpen {
			hdr := make(http.Header)
			hdr.Set(HeaderCircuitState, string(rt.breaker.State()))
			hdr.Set("Content-Type", "application/json; charset=utf-8")
			return &http.Response{
				StatusCode:    http.StatusServiceUnavailable,
				Status:        "503 Service Unavailable",
				Proto:         "HTTP/1.1",
				ProtoMajor:    1,
				ProtoMinor:    1,
				Header:        hdr,
				Body:          io.NopCloser(bytes.NewReader(shedBodyCircuitOpen)),
				ContentLength: int64(len(shedBodyCircuitOpen)),
				Request:       req,
			}, nil
		}
		return nil, err
	}

	outcome := CircuitOutcomeFailure
	defer func() {
		release(outcome)
	}()

	resp, callErr := rt.base.RoundTrip(outReq)
	if callErr != nil {
		outcome = rt.breaker.ClassifyError(callErr)
		return nil, callErr
	}
	if rt.opts.IsFailureResponse(resp) {
		outcome = CircuitOutcomeFailure
	} else {
		outcome = CircuitOutcomeSuccess
	}
	return resp, nil
}

// NewResilientOutboundTransport composes HedgedRoundTripper -> CircuitBreakerRoundTripper -> DeadlineBudgetController
// into a single zero-idle-goroutine outbound http.RoundTripper:
//   - HedgedRoundTripper dispatches idempotent primaries and tail-hedged secondaries under a 10% HedgeBudgetBucket.
//   - CircuitBreakerRoundTripper gates every attempt before network I/O and ignores cancelled loser attempts.
//   - Optional DeadlineBudgetController sheds insufficient-budget requests and propagates deadline headers.
func NewResilientOutboundTransport(
	base http.RoundTripper,
	hedgeCfg HedgeConfig,
	cbCfg CircuitBreakerConfig,
	deadlineCtrl *DeadlineBudgetController,
) (*HedgedRoundTripper, *AdaptiveCircuitBreaker) {
	breaker := NewAdaptiveCircuitBreaker(cbCfg)
	cbRT := NewCircuitBreakerRoundTripper(base, breaker, CircuitBreakerRoundTripperOptions{
		DeadlineController: deadlineCtrl,
	})
	hedgedRT := NewHedgedRoundTripper(cbRT, hedgeCfg)
	return hedgedRT, breaker
}
