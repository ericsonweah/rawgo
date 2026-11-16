package unified

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// HeaderRequestCost is the inbound HTTP header carrying request cost units when HonorCostHeader is enabled.
	HeaderRequestCost = "X-RawGo-Cost"

	// HeaderCoDelShed is emitted on 503 load-shedding responses from CoDelLifoAdmissionController.Middleware.
	HeaderCoDelShed = "X-RawGo-CoDel-Shed"

	// HeaderCostRejected is emitted on 429/503 responses from CostWeightedTokenLimiter.Middleware.
	HeaderCostRejected = "X-RawGo-Cost-Rejected"

	// CoDelRegimeFIFO indicates normal low-delay FIFO waiter handoff.
	CoDelRegimeFIFO = "FIFO"

	// CoDelRegimeLIFO indicates standing-queue congestion CoDel head-shedding + LIFO handoff.
	CoDelRegimeLIFO = "LIFO"

	defaultCoDelMaxConcurrency = 64
	defaultCoDelMaxQueueDepth  = 256
	defaultCoDelTargetDelay    = 5 * time.Millisecond
	defaultCoDelInterval       = 100 * time.Millisecond

	defaultCostTokensPerSec    = 100.0
	defaultCostBurstTokens     = int64(200)
	defaultCostMaxInFlight     = int64(500)
	defaultCostMaxTenants      = 4096
)

var (
	// ErrCoDelQueueShed indicates a queued waiter was actively shed by Nichols-Jacobson CoDel
	// due to persistent standing-queue sojourn delay exceeding TargetDelay across Interval.
	ErrCoDelQueueShed = &UnifiedError{
		Code:      ErrCodeCoDelQueueShed,
		Transport: "http",
		Message:   "codel_shed: stale head-of-queue waiter shed under persistent standing-queue congestion",
		Temporary: true,
	}

	// ErrCoDelQueueFull indicates the bounded burst wait queue (MaxQueueDepth) is full.
	ErrCoDelQueueFull = &UnifiedError{
		Code:      ErrCodeCoDelQueueFull,
		Transport: "http",
		Message:   "queue_full: CoDel admission burst queue capacity exceeded",
		Temporary: true,
	}

	// ErrCostLimitExceeded indicates a request exceeded per-tenant cost token rate/burst limits
	// or the global MaxInFlightCost concurrency budget.
	ErrCostLimitExceeded = &UnifiedError{
		Code:      ErrCodeCostLimitExceeded,
		Transport: "http",
		Message:   "request cost rate or in-flight cost budget exceeded",
		Temporary: true,
	}

	// ErrCostRateLimited indicates per-tenant cost-unit token bucket exhaustion.
	ErrCostRateLimited = &UnifiedError{
		Code:      ErrCodeCostLimitExceeded,
		Transport: "http",
		Message:   "tenant_rate_limited: per-tenant cost token bucket exhausted",
		Temporary: true,
	}

	// ErrCostInFlightExceeded indicates the global MaxInFlightCost concurrency budget is saturated.
	ErrCostInFlightExceeded = &UnifiedError{
		Code:      ErrCodeCostLimitExceeded,
		Transport: "http",
		Message:   "global_inflight_cost_exceeded: global in-flight cost ceiling reached",
		Temporary: true,
	}

	// ErrCostExceedsCapacity indicates a single request cost exceeds configured BurstTokens or MaxInFlightCost.
	ErrCostExceedsCapacity = &UnifiedError{
		Code:      ErrCodeCostLimitExceeded,
		Transport: "http",
		Message:   "cost_exceeds_capacity: single request cost exceeds configured bucket burst or global max cost",
		Temporary: false,
	}

	// ErrInvalidCost indicates a caller passed cost < 1 to AcquireCost.
	ErrInvalidCost = &UnifiedError{
		Code:      ErrCodeInvalidConfig,
		Transport: "http",
		Message:   "invalid_cost: request cost must be >= 1",
	}

	codelShedJSONBody      = []byte(`{"error":"codel_queue_shed","reason":"standing_queue_congestion"}`)
	codelQueueFullJSONBody = []byte(`{"error":"codel_queue_full","reason":"burst_queue_saturated"}`)
	costRateLimitJSONBody  = []byte(`{"error":"cost_limit_exceeded","reason":"tenant_rate_limited"}`)
	costInFlightJSONBody   = []byte(`{"error":"cost_limit_exceeded","reason":"global_inflight_cost_exceeded"}`)
	costCapacityJSONBody   = []byte(`{"error":"cost_limit_exceeded","reason":"cost_exceeds_capacity"}`)
	invalidCostJSONBody    = []byte(`{"error":"invalid_request_cost","reason":"cost_must_be_positive_integer"}`)
)

// =============================================================================
// 1. Nichols-Jacobson CoDel + Adaptive FIFO/LIFO Burst Admission Controller
// =============================================================================

// CoDelLifoConfig configures a Nichols-Jacobson Controlled-Delay (CoDel) + Adaptive FIFO/LIFO
// concurrency bulkhead and burst queue (CoDelLifoAdmissionController).
type CoDelLifoConfig struct {
	// MaxConcurrency bounds concurrent in-flight executions (default 64).
	MaxConcurrency int `json:"max_concurrency"`

	// MaxQueueDepth bounds waiting callers in the burst queue (default 256).
	// Set DisableQueue: true for MaxQueueDepth == 0 fail-fast bulkhead behavior.
	MaxQueueDepth int `json:"max_queue_depth"`

	// DisableQueue forces MaxQueueDepth = 0 when true.
	DisableQueue bool `json:"disable_queue,omitempty"`

	// TargetDelay is the acceptable standing-queue sojourn target (default 5ms per RFC 8289).
	TargetDelay time.Duration `json:"target_delay"`

	// Interval is the sliding observation window over which minimum sojourn must remain >= TargetDelay
	// before CoDel enters congested dropping + LIFO mode (default 100ms per RFC 8289).
	Interval time.Duration `json:"interval"`

	// RetryAfterSeconds sets the Retry-After HTTP header emitted on 503 shedding responses (default 1).
	RetryAfterSeconds int `json:"retry_after_seconds"`

	// Now is an injectable clock (defaults to time.Now) enabling deterministic zero-sleep testing.
	Now func() time.Time `json:"-"`
}

// DefaultCoDelLifoConfig returns RFC 8289 / Wangle-aligned production defaults
// (MaxConcurrency=64, MaxQueueDepth=256, TargetDelay=5ms, Interval=100ms).
func DefaultCoDelLifoConfig() CoDelLifoConfig {
	return CoDelLifoConfig{
		MaxConcurrency:    defaultCoDelMaxConcurrency,
		MaxQueueDepth:     defaultCoDelMaxQueueDepth,
		TargetDelay:       defaultCoDelTargetDelay,
		Interval:          defaultCoDelInterval,
		RetryAfterSeconds: 1,
		Now:               time.Now,
	}
}

func normalizeCoDelLifoConfig(cfg CoDelLifoConfig) CoDelLifoConfig {
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = defaultCoDelMaxConcurrency
	}
	if cfg.DisableQueue {
		cfg.MaxQueueDepth = 0
	} else if cfg.MaxQueueDepth <= 0 {
		cfg.MaxQueueDepth = defaultCoDelMaxQueueDepth
	}
	if cfg.TargetDelay <= 0 {
		cfg.TargetDelay = defaultCoDelTargetDelay
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultCoDelInterval
	}
	if cfg.RetryAfterSeconds <= 0 {
		cfg.RetryAfterSeconds = 1
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return cfg
}

// CoDelLifoSnapshot reports a lock-free point-in-time snapshot of CoDelLifoAdmissionController state.
type CoDelLifoSnapshot struct {
	Regime                 string `json:"regime"`
	Congested              bool   `json:"congested"`
	InFlight               int64  `json:"in_flight"`
	MaxConcurrency         int    `json:"max_concurrency"`
	Queued                 int64  `json:"queued"`
	MaxQueueDepth          int    `json:"max_queue_depth"`
	DropCount              uint32 `json:"drop_count"`
	AdmittedTotal          uint64 `json:"admitted_total"`
	FIFOAdmittedTotal      uint64 `json:"fifo_admitted_total"`
	LIFOAdmittedTotal      uint64 `json:"lifo_admitted_total"`
	CoDelShedTotal         uint64 `json:"codel_shed_total"`
	QueueFullRejectedTotal uint64 `json:"queue_full_rejected_total"`
	CancelledTotal         uint64 `json:"cancelled_total"`
	LastSojournNanos       int64  `json:"last_sojourn_nanos"`
}

type codelWaiterOutcome uint8

const (
	codelOutcomeGrantedFIFO codelWaiterOutcome = iota + 1
	codelOutcomeGrantedLIFO
	codelOutcomeShed
	codelOutcomeCancelled
)

type codelWaiter struct {
	enqueuedAt time.Time
	ctx        context.Context
	ch         chan codelWaiterOutcome
	prev       *codelWaiter
	next       *codelWaiter
	inQueue    bool
}

type codelReleaseLease struct {
	ctrl *CoDelLifoAdmissionController
	done atomic.Bool
}

// CoDelLifoAdmissionController implements Nichols-Jacobson Controlled-Delay (RFC 8289) active queue
// management combined with Adaptive FIFO-to-LIFO congestion switching over a bounded concurrency
// bulkhead with zero background goroutines.
type CoDelLifoAdmissionController struct {
	// 64-bit atomics first for alignment.
	inFlightAtomic         atomic.Int64
	queuedAtomic           atomic.Int64
	admittedTotal          atomic.Uint64
	fifoAdmittedTotal      atomic.Uint64
	lifoAdmittedTotal      atomic.Uint64
	codelShedTotal         atomic.Uint64
	queueFullRejectedTotal atomic.Uint64
	cancelledTotal         atomic.Uint64
	lastSojournNanos       atomic.Int64
	congestedAtomic        atomic.Bool
	dropCountAtomic        atomic.Uint32

	// Now overrides the clock when non-nil (initialized from CoDelLifoConfig.Now).
	Now func() time.Time

	cfg            CoDelLifoConfig
	retryAfterText string

	mu             sync.Mutex
	inFlight       int
	queued         int
	head           *codelWaiter // oldest waiter (FIFO pop + CoDel head-drop side)
	tail           *codelWaiter // newest waiter (enqueue + LIFO pop side)
	firstAboveTime time.Time
	dropNext       time.Time
	count          uint32
	lastCount      uint32
	dropping       bool
}

// NewCoDelLifoAdmissionController constructs a CoDelLifoAdmissionController with zero background goroutines.
func NewCoDelLifoAdmissionController(cfg CoDelLifoConfig) *CoDelLifoAdmissionController {
	norm := normalizeCoDelLifoConfig(cfg)
	return &CoDelLifoAdmissionController{
		Now:            norm.Now,
		cfg:            norm,
		retryAfterText: strconv.Itoa(norm.RetryAfterSeconds),
	}
}

func (c *CoDelLifoAdmissionController) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	if c != nil && c.cfg.Now != nil {
		return c.cfg.Now()
	}
	return time.Now()
}

// Config returns the normalized CoDelLifoConfig.
func (c *CoDelLifoAdmissionController) Config() CoDelLifoConfig {
	if c == nil {
		return DefaultCoDelLifoConfig()
	}
	return c.cfg
}

// Snapshot returns a lock-free point-in-time snapshot of admission, queue, and CoDel/LIFO metrics.
func (c *CoDelLifoAdmissionController) Snapshot() CoDelLifoSnapshot {
	if c == nil {
		return CoDelLifoSnapshot{Regime: CoDelRegimeFIFO}
	}
	cong := c.congestedAtomic.Load()
	regime := CoDelRegimeFIFO
	if cong {
		regime = CoDelRegimeLIFO
	}
	return CoDelLifoSnapshot{
		Regime:                 regime,
		Congested:              cong,
		InFlight:               c.inFlightAtomic.Load(),
		MaxConcurrency:         c.cfg.MaxConcurrency,
		Queued:                 c.queuedAtomic.Load(),
		MaxQueueDepth:          c.cfg.MaxQueueDepth,
		DropCount:              c.dropCountAtomic.Load(),
		AdmittedTotal:          c.admittedTotal.Load(),
		FIFOAdmittedTotal:      c.fifoAdmittedTotal.Load(),
		LIFOAdmittedTotal:      c.lifoAdmittedTotal.Load(),
		CoDelShedTotal:         c.codelShedTotal.Load(),
		QueueFullRejectedTotal: c.queueFullRejectedTotal.Load(),
		CancelledTotal:         c.cancelledTotal.Load(),
		LastSojournNanos:       c.lastSojournNanos.Load(),
	}
}

func codelControlLaw(base time.Time, interval time.Duration, count uint32) time.Time {
	if count == 0 {
		count = 1
	}
	step := time.Duration(float64(interval) / math.Sqrt(float64(count)))
	if step < time.Microsecond {
		step = time.Microsecond
	}
	return base.Add(step)
}

func (c *CoDelLifoAdmissionController) pushTailLocked(w *codelWaiter) {
	w.inQueue = true
	w.prev = c.tail
	w.next = nil
	if c.tail != nil {
		c.tail.next = w
	} else {
		c.head = w
	}
	c.tail = w
	c.queued++
	c.queuedAtomic.Store(int64(c.queued))
}

func (c *CoDelLifoAdmissionController) unlinkLocked(w *codelWaiter) {
	if !w.inQueue {
		return
	}
	if w.prev != nil {
		w.prev.next = w.next
	} else {
		c.head = w.next
	}
	if w.next != nil {
		w.next.prev = w.prev
	} else {
		c.tail = w.prev
	}
	w.prev = nil
	w.next = nil
	w.inQueue = false
	c.queued--
	c.queuedAtomic.Store(int64(c.queued))
}

func (c *CoDelLifoAdmissionController) popHeadLocked() *codelWaiter {
	if c.head == nil {
		return nil
	}
	w := c.head
	c.unlinkLocked(w)
	return w
}

func (c *CoDelLifoAdmissionController) popTailLocked() *codelWaiter {
	if c.tail == nil {
		return nil
	}
	w := c.tail
	c.unlinkLocked(w)
	return w
}

func (c *CoDelLifoAdmissionController) pruneExpiredHeadLocked() {
	for c.head != nil && c.head.ctx.Err() != nil {
		w := c.popHeadLocked()
		c.cancelledTotal.Add(1)
		w.ch <- codelOutcomeCancelled
	}
}

func (c *CoDelLifoAdmissionController) pruneExpiredTailLocked() {
	for c.tail != nil && c.tail.ctx.Err() != nil {
		w := c.popTailLocked()
		c.cancelledTotal.Add(1)
		w.ch <- codelOutcomeCancelled
	}
}

func (c *CoDelLifoAdmissionController) resetToFIFOLocked() {
	c.dropping = false
	c.firstAboveTime = time.Time{}
	c.congestedAtomic.Store(false)
}

func (c *CoDelLifoAdmissionController) enterDroppingLocked(now time.Time) {
	c.dropping = true
	c.congestedAtomic.Store(true)
	delta := c.count - c.lastCount
	if delta > 1 && !c.dropNext.IsZero() && now.Sub(c.dropNext) < 16*c.cfg.Interval {
		c.count = delta
	} else {
		c.count = 1
	}
	c.lastCount = c.count
	c.dropCountAtomic.Store(c.count)

	if shedW := c.popHeadLocked(); shedW != nil {
		c.codelShedTotal.Add(1)
		shedW.ch <- codelOutcomeShed
	}
	c.dropNext = codelControlLaw(now, c.cfg.Interval, c.count)
}

func (c *CoDelLifoAdmissionController) runCoDelDropScheduleLocked(now time.Time) {
	for c.dropping && !now.Before(c.dropNext) {
		c.pruneExpiredHeadLocked()
		if c.head == nil || now.Sub(c.head.enqueuedAt) < c.cfg.TargetDelay {
			c.resetToFIFOLocked()
			return
		}
		shedW := c.popHeadLocked()
		c.codelShedTotal.Add(1)
		shedW.ch <- codelOutcomeShed
		c.count++
		c.dropCountAtomic.Store(c.count)
		c.dropNext = codelControlLaw(c.dropNext, c.cfg.Interval, c.count)
	}
}

// sweepArrivalQueueLocked opportunistically advances CoDel state on arrival when the bulkhead is saturated,
// shedding due head-of-queue stale waiters immediately so fresh arrivals do not hit an artificially full queue
// of already-doomed stale requests.
func (c *CoDelLifoAdmissionController) sweepArrivalQueueLocked(now time.Time) {
	c.pruneExpiredHeadLocked()
	if c.head == nil {
		if c.dropping {
			c.resetToFIFOLocked()
		} else {
			c.firstAboveTime = time.Time{}
		}
		return
	}
	headSojourn := now.Sub(c.head.enqueuedAt)
	if c.dropping {
		if headSojourn < c.cfg.TargetDelay {
			c.resetToFIFOLocked()
			return
		}
		c.runCoDelDropScheduleLocked(now)
		return
	}
	if headSojourn < c.cfg.TargetDelay {
		c.firstAboveTime = time.Time{}
		return
	}
	if c.firstAboveTime.IsZero() {
		c.firstAboveTime = now.Add(c.cfg.Interval)
	} else if !now.Before(c.firstAboveTime) {
		c.enterDroppingLocked(now)
		c.runCoDelDropScheduleLocked(now)
	}
}

func (c *CoDelLifoAdmissionController) newReleaseFunc() func() {
	lease := &codelReleaseLease{ctrl: c}
	return func() {
		if !lease.done.CompareAndSwap(false, true) {
			return
		}
		lease.ctrl.Release()
	}
}

// TryAcquire attempts to acquire an in-flight execution slot without queuing.
func (c *CoDelLifoAdmissionController) TryAcquire() (func(), bool) {
	c.mu.Lock()
	if c.inFlight < c.cfg.MaxConcurrency && c.queued == 0 {
		c.inFlight++
		c.inFlightAtomic.Store(int64(c.inFlight))
		c.admittedTotal.Add(1)
		c.fifoAdmittedTotal.Add(1)
		c.mu.Unlock()
		return c.newReleaseFunc(), true
	}
	c.mu.Unlock()
	return nil, false
}

// Acquire acquires a concurrency slot immediately when capacity is free, or enqueues the caller in
// the CoDel+LIFO burst queue. Shed waiters return ErrCoDelQueueShed; full queues return ErrCoDelQueueFull.
func (c *CoDelLifoAdmissionController) Acquire(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	now := c.now()
	c.mu.Lock()
	if c.queued > 0 {
		c.sweepArrivalQueueLocked(now)
	}
	if c.inFlight < c.cfg.MaxConcurrency && c.queued == 0 {
		c.inFlight++
		c.inFlightAtomic.Store(int64(c.inFlight))
		c.admittedTotal.Add(1)
		c.fifoAdmittedTotal.Add(1)
		c.lastSojournNanos.Store(0)
		c.mu.Unlock()
		return c.newReleaseFunc(), nil
	}
	if c.queued >= c.cfg.MaxQueueDepth {
		c.queueFullRejectedTotal.Add(1)
		c.mu.Unlock()
		return nil, ErrCoDelQueueFull
	}

	w := &codelWaiter{
		enqueuedAt: now,
		ctx:        ctx,
		ch:         make(chan codelWaiterOutcome, 1),
	}
	c.pushTailLocked(w)
	c.mu.Unlock()

	select {
	case out := <-w.ch:
		switch out {
		case codelOutcomeGrantedFIFO, codelOutcomeGrantedLIFO:
			return c.newReleaseFunc(), nil
		case codelOutcomeCancelled:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, context.Canceled
		default:
			return nil, ErrCoDelQueueShed
		}
	case <-ctx.Done():
		c.mu.Lock()
		if w.inQueue {
			c.unlinkLocked(w)
			c.cancelledTotal.Add(1)
			c.mu.Unlock()
			return nil, ctx.Err()
		}
		c.mu.Unlock()

		// A handoff or shed outcome was already placed into w.ch right as ctx cancelled.
		out := <-w.ch
		if out == codelOutcomeGrantedFIFO || out == codelOutcomeGrantedLIFO {
			c.Release()
		}
		if out == codelOutcomeShed {
			return nil, ErrCoDelQueueShed
		}
		return nil, ctx.Err()
	}
}

// Release releases one in-flight execution slot, evaluating Nichols-Jacobson CoDel sojourn state and
// handing the slot to the oldest waiter (FIFO) in normal mode or the freshest waiter (LIFO) after
// CoDel inverse-sqrt head shedding in congested mode.
func (c *CoDelLifoAdmissionController) Release() {
	now := c.now()

	c.mu.Lock()
	c.pruneExpiredHeadLocked()
	if c.head == nil {
		if c.dropping {
			c.resetToFIFOLocked()
		} else {
			c.firstAboveTime = time.Time{}
		}
		if c.inFlight > 0 {
			c.inFlight--
			c.inFlightAtomic.Store(int64(c.inFlight))
		}
		c.mu.Unlock()
		return
	}

	if !c.dropping {
		headSojourn := now.Sub(c.head.enqueuedAt)
		c.lastSojournNanos.Store(headSojourn.Nanoseconds())

		if headSojourn < c.cfg.TargetDelay {
			c.firstAboveTime = time.Time{}
			w := c.popHeadLocked()
			c.admittedTotal.Add(1)
			c.fifoAdmittedTotal.Add(1)
			w.ch <- codelOutcomeGrantedFIFO
			c.mu.Unlock()
			return
		}

		if c.firstAboveTime.IsZero() {
			c.firstAboveTime = now.Add(c.cfg.Interval)
			w := c.popHeadLocked()
			c.admittedTotal.Add(1)
			c.fifoAdmittedTotal.Add(1)
			w.ch <- codelOutcomeGrantedFIFO
			c.mu.Unlock()
			return
		}

		if now.Before(c.firstAboveTime) {
			w := c.popHeadLocked()
			c.admittedTotal.Add(1)
			c.fifoAdmittedTotal.Add(1)
			w.ch <- codelOutcomeGrantedFIFO
			c.mu.Unlock()
			return
		}

		// Persistent standing queue >= TargetDelay across full Interval -> enter CoDel + LIFO mode!
		c.enterDroppingLocked(now)
	}

	// Currently in congested (dropping + LIFO) mode.
	c.pruneExpiredHeadLocked()
	if c.head == nil {
		c.resetToFIFOLocked()
		if c.inFlight > 0 {
			c.inFlight--
			c.inFlightAtomic.Store(int64(c.inFlight))
		}
		c.mu.Unlock()
		return
	}

	if now.Sub(c.head.enqueuedAt) < c.cfg.TargetDelay {
		c.resetToFIFOLocked()
		w := c.popHeadLocked()
		c.lastSojournNanos.Store(now.Sub(w.enqueuedAt).Nanoseconds())
		c.admittedTotal.Add(1)
		c.fifoAdmittedTotal.Add(1)
		w.ch <- codelOutcomeGrantedFIFO
		c.mu.Unlock()
		return
	}

	// Execute scheduled CoDel head-of-queue drops (Interval / sqrt(count)).
	c.runCoDelDropScheduleLocked(now)
	c.pruneExpiredTailLocked()
	c.pruneExpiredHeadLocked()

	if c.tail == nil {
		c.resetToFIFOLocked()
		if c.inFlight > 0 {
			c.inFlight--
			c.inFlightAtomic.Store(int64(c.inFlight))
		}
		c.mu.Unlock()
		return
	}

	if c.dropping {
		// Adaptive LIFO: serve most-recently-arrived waiter with intact deadline budget!
		w := c.popTailLocked()
		c.lastSojournNanos.Store(now.Sub(w.enqueuedAt).Nanoseconds())
		c.admittedTotal.Add(1)
		c.lifoAdmittedTotal.Add(1)
		w.ch <- codelOutcomeGrantedLIFO
		c.mu.Unlock()
		return
	}

	w := c.popHeadLocked()
	c.lastSojournNanos.Store(now.Sub(w.enqueuedAt).Nanoseconds())
	c.admittedTotal.Add(1)
	c.fifoAdmittedTotal.Add(1)
	w.ch <- codelOutcomeGrantedFIFO
	c.mu.Unlock()
}

// Middleware wraps next with CoDelLifoAdmissionController admission, failing shed or queue-saturated
// callers fast with 503 Service Unavailable and Retry-After.
func (c *CoDelLifoAdmissionController) Middleware(next http.Handler) http.Handler {
	if next == nil {
		next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, err := c.Acquire(r.Context())
		if err != nil {
			h := w.Header()
			h.Set("Content-Type", "application/json; charset=utf-8")
			h.Set("Retry-After", c.retryAfterText)
			if errors.Is(err, ErrCoDelQueueShed) {
				h.Set(HeaderCoDelShed, "codel_shed")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(codelShedJSONBody)
				return
			}
			if errors.Is(err, ErrCoDelQueueFull) {
				h.Set(HeaderCoDelShed, "queue_full")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(codelQueueFullJSONBody)
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				h.Set(HeaderCoDelShed, "deadline_exceeded")
				w.WriteHeader(http.StatusGatewayTimeout)
				_, _ = w.Write([]byte(`{"error":"gateway_timeout","reason":"queue_wait_deadline_exceeded"}`))
				return
			}
			h.Set(HeaderCoDelShed, "cancelled")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"request_cancelled"}`))
			return
		}
		defer release()
		next.ServeHTTP(w, r)
	})
}

// WrapHTTP is an alias for Middleware(next) matching AdaptiveConcurrencyLimiter / TenantFairQueueScheduler.
func (c *CoDelLifoAdmissionController) WrapHTTP(next http.Handler) http.Handler {
	return c.Middleware(next)
}

// =============================================================================
// 2. Multi-Dimensional Cost-Weighted Token Bucket & Concurrency Budget Limiter
// =============================================================================

// TenantCostPolicy defines optional per-tenant overrides for cost-unit token refill rate, burst size,
// and per-tenant concurrent in-flight cost ceiling.
type TenantCostPolicy struct {
	TokensPerSecond       float64 `json:"tokens_per_second"`
	BurstTokens           int64   `json:"burst_tokens"`
	MaxTenantInFlightCost int64   `json:"max_tenant_in_flight_cost,omitempty"`
}

// CostWeightedLimiterConfig configures CostWeightedTokenLimiter.
type CostWeightedLimiterConfig struct {
	// TokensPerSecond is the per-tenant cost-unit refill rate per second (default 100.0).
	TokensPerSecond float64 `json:"tokens_per_second"`

	// BurstTokens is the per-tenant maximum burst capacity in cost units (default 200).
	BurstTokens int64 `json:"burst_tokens"`

	// MaxInFlightCost bounds total concurrent in-flight cost units across all admitted requests (default 500).
	MaxInFlightCost int64 `json:"max_in_flight_cost"`

	// InteractiveReserveCost optionally reserves global in-flight cost headroom exclusively for low-cost
	// interactive requests (cost <= InteractiveMaxCost) so heavy analytical/export requests (e.g. cost=50)
	// can never consume the last InteractiveReserveCost units of global concurrency capacity.
	InteractiveReserveCost int64 `json:"interactive_reserve_cost,omitempty"`

	// InteractiveMaxCost defines the maximum cost classified as interactive when InteractiveReserveCost > 0 (default 1).
	InteractiveMaxCost int `json:"interactive_max_cost,omitempty"`

	// TenantPolicies provides optional per-tenant rate/burst/in-flight overrides.
	TenantPolicies map[string]TenantCostPolicy `json:"tenant_policies,omitempty"`

	// MaxTrackedTenants bounds per-tenant bucket state in RAM via idle LRU eviction (default 4096).
	MaxTrackedTenants int `json:"max_tracked_tenants"`

	// HonorCostHeader allows Middleware to read integer request costs from CostHeader ("X-RawGo-Cost").
	HonorCostHeader bool `json:"honor_cost_header"`

	// CostHeader specifies the header name inspected when HonorCostHeader is true (default "X-RawGo-Cost").
	CostHeader string `json:"cost_header"`

	// TenantHeader specifies the header inspected to identify tenants in Middleware (default "X-RawGo-Tenant-ID").
	TenantHeader string `json:"tenant_header"`

	// TenantExtractor optionally overrides header-based tenant identification in Middleware.
	TenantExtractor func(*http.Request) string `json:"-"`

	// RetryAfterSeconds is the minimum Retry-After header value emitted on rejection (default 1).
	RetryAfterSeconds int `json:"retry_after_seconds"`

	// Now is an injectable clock (defaults to time.Now) enabling deterministic zero-sleep tests.
	Now func() time.Time `json:"-"`
}

// DefaultCostWeightedLimiterConfig returns validated production defaults for CostWeightedTokenLimiter.
func DefaultCostWeightedLimiterConfig() CostWeightedLimiterConfig {
	return CostWeightedLimiterConfig{
		TokensPerSecond:    defaultCostTokensPerSec,
		BurstTokens:        defaultCostBurstTokens,
		MaxInFlightCost:    defaultCostMaxInFlight,
		InteractiveMaxCost: 1,
		MaxTrackedTenants:  defaultCostMaxTenants,
		HonorCostHeader:    false,
		CostHeader:         HeaderRequestCost,
		TenantHeader:       DefaultTenantHeader,
		RetryAfterSeconds:  1,
		Now:                time.Now,
	}
}

func normalizeCostWeightedLimiterConfig(cfg CostWeightedLimiterConfig) CostWeightedLimiterConfig {
	if cfg.TokensPerSecond <= 0 || math.IsNaN(cfg.TokensPerSecond) || math.IsInf(cfg.TokensPerSecond, 0) {
		cfg.TokensPerSecond = defaultCostTokensPerSec
	}
	if cfg.BurstTokens <= 0 {
		cfg.BurstTokens = defaultCostBurstTokens
	}
	if cfg.MaxInFlightCost <= 0 {
		cfg.MaxInFlightCost = defaultCostMaxInFlight
	}
	if cfg.InteractiveReserveCost < 0 {
		cfg.InteractiveReserveCost = 0
	}
	if cfg.InteractiveReserveCost >= cfg.MaxInFlightCost {
		cfg.InteractiveReserveCost = cfg.MaxInFlightCost / 2
	}
	if cfg.InteractiveMaxCost <= 0 {
		cfg.InteractiveMaxCost = 1
	}
	if cfg.MaxTrackedTenants <= 0 {
		cfg.MaxTrackedTenants = defaultCostMaxTenants
	}
	cfg.CostHeader = strings.TrimSpace(cfg.CostHeader)
	if cfg.CostHeader == "" {
		cfg.CostHeader = HeaderRequestCost
	} else {
		cfg.CostHeader = textproto.CanonicalMIMEHeaderKey(cfg.CostHeader)
	}
	cfg.TenantHeader = strings.TrimSpace(cfg.TenantHeader)
	if cfg.TenantHeader == "" {
		cfg.TenantHeader = DefaultTenantHeader
	} else {
		cfg.TenantHeader = textproto.CanonicalMIMEHeaderKey(cfg.TenantHeader)
	}
	if cfg.RetryAfterSeconds <= 0 {
		cfg.RetryAfterSeconds = 1
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if len(cfg.TenantPolicies) > 0 {
		cp := make(map[string]TenantCostPolicy, len(cfg.TenantPolicies))
		for k, p := range cfg.TenantPolicies {
			if tk := strings.TrimSpace(k); tk != "" {
				cp[tk] = p
			}
		}
		cfg.TenantPolicies = cp
	} else {
		cfg.TenantPolicies = nil
	}
	return cfg
}

// CostWeightedLimiterSnapshot provides a point-in-time telemetry view of CostWeightedTokenLimiter.
type CostWeightedLimiterSnapshot struct {
	InFlightCost              int64  `json:"in_flight_cost"`
	MaxInFlightCost           int64  `json:"max_in_flight_cost"`
	TrackedTenants            int    `json:"tracked_tenants"`
	AdmittedRequests          uint64 `json:"admitted_requests"`
	AdmittedCostUnits         uint64 `json:"admitted_cost_units"`
	RejectedRateLimitTotal    uint64 `json:"rejected_rate_limit_total"`
	RejectedInFlightCostTotal uint64 `json:"rejected_in_flight_cost_total"`
	RejectedInvalidCostTotal  uint64 `json:"rejected_invalid_cost_total"`
	EvictedIdleTenantsTotal   uint64 `json:"evicted_idle_tenants_total"`
}

type tenantCostBucket struct {
	id           string
	tokens       float64
	lastRefill   time.Time
	inFlightCost int64

	// Intrusive doubly-linked LRU pointers for O(1) bounded tenant tracking.
	lruPrev *tenantCostBucket
	lruNext *tenantCostBucket
}

// CostWeightedTokenLimiter enforces per-tenant cost-unit token buckets (TokensPerSecond, BurstTokens)
// jointly with a global MaxInFlightCost concurrency budget so expensive multi-unit requests cannot
// starve lightweight interactive requests.
type CostWeightedTokenLimiter struct {
	// 64-bit atomics first.
	inFlightCostAtomic        atomic.Int64
	trackedTenantsAtomic      atomic.Int64
	admittedRequests          atomic.Uint64
	admittedCostUnits         atomic.Uint64
	rejectedRateLimitTotal    atomic.Uint64
	rejectedInFlightCostTotal atomic.Uint64
	rejectedInvalidCostTotal  atomic.Uint64
	evictedIdleTenantsTotal   atomic.Uint64

	// Now overrides the clock when non-nil (initialized from CostWeightedLimiterConfig.Now).
	Now func() time.Time

	cfg CostWeightedLimiterConfig

	mu           sync.Mutex
	inFlightCost int64
	tenants      map[string]*tenantCostBucket
	lruHead      *tenantCostBucket // least-recently-used
	lruTail      *tenantCostBucket // most-recently-used
}

// NewCostWeightedTokenLimiter constructs a CostWeightedTokenLimiter with zero background goroutines.
func NewCostWeightedTokenLimiter(cfg CostWeightedLimiterConfig) *CostWeightedTokenLimiter {
	norm := normalizeCostWeightedLimiterConfig(cfg)
	initCap := 64
	if norm.MaxTrackedTenants < initCap {
		initCap = norm.MaxTrackedTenants
	}
	return &CostWeightedTokenLimiter{
		Now:     norm.Now,
		cfg:     norm,
		tenants: make(map[string]*tenantCostBucket, initCap),
	}
}

func (l *CostWeightedTokenLimiter) now() time.Time {
	if l != nil && l.Now != nil {
		return l.Now()
	}
	if l != nil && l.cfg.Now != nil {
		return l.cfg.Now()
	}
	return time.Now()
}

// Snapshot returns a lock-free point-in-time snapshot of cost admission counters and in-flight budget.
func (l *CostWeightedTokenLimiter) Snapshot() CostWeightedLimiterSnapshot {
	if l == nil {
		return CostWeightedLimiterSnapshot{}
	}
	return CostWeightedLimiterSnapshot{
		InFlightCost:              l.inFlightCostAtomic.Load(),
		MaxInFlightCost:           l.cfg.MaxInFlightCost,
		TrackedTenants:            int(l.trackedTenantsAtomic.Load()),
		AdmittedRequests:          l.admittedRequests.Load(),
		AdmittedCostUnits:         l.admittedCostUnits.Load(),
		RejectedRateLimitTotal:    l.rejectedRateLimitTotal.Load(),
		RejectedInFlightCostTotal: l.rejectedInFlightCostTotal.Load(),
		RejectedInvalidCostTotal:  l.rejectedInvalidCostTotal.Load(),
		EvictedIdleTenantsTotal:   l.evictedIdleTenantsTotal.Load(),
	}
}

// SetTenantPolicy configures or updates per-tenant cost token rate, burst, and in-flight ceilings at runtime.
func (l *CostWeightedTokenLimiter) SetTenantPolicy(tenantID string, policy TenantCostPolicy) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return
	}
	l.mu.Lock()
	if l.cfg.TenantPolicies == nil {
		l.cfg.TenantPolicies = make(map[string]TenantCostPolicy)
	}
	l.cfg.TenantPolicies[tenantID] = policy
	if b, ok := l.tenants[tenantID]; ok && policy.BurstTokens > 0 && b.tokens > float64(policy.BurstTokens) {
		b.tokens = float64(policy.BurstTokens)
	}
	l.mu.Unlock()
}

func (l *CostWeightedTokenLimiter) effectiveTenantPolicyLocked(tenantID string) (rate float64, burst int64, maxTenantInFlight int64) {
	rate = l.cfg.TokensPerSecond
	burst = l.cfg.BurstTokens
	if l.cfg.TenantPolicies != nil {
		if p, ok := l.cfg.TenantPolicies[tenantID]; ok {
			if p.TokensPerSecond > 0 && !math.IsNaN(p.TokensPerSecond) && !math.IsInf(p.TokensPerSecond, 0) {
				rate = p.TokensPerSecond
			}
			if p.BurstTokens > 0 {
				burst = p.BurstTokens
			}
			if p.MaxTenantInFlightCost > 0 {
				maxTenantInFlight = p.MaxTenantInFlightCost
			}
		}
	}
	return rate, burst, maxTenantInFlight
}

func (l *CostWeightedTokenLimiter) unlinkLRULocked(b *tenantCostBucket) {
	if b.lruPrev != nil {
		b.lruPrev.lruNext = b.lruNext
	} else if l.lruHead == b {
		l.lruHead = b.lruNext
	}
	if b.lruNext != nil {
		b.lruNext.lruPrev = b.lruPrev
	} else if l.lruTail == b {
		l.lruTail = b.lruPrev
	}
	b.lruPrev = nil
	b.lruNext = nil
}

func (l *CostWeightedTokenLimiter) pushLRUTailLocked(b *tenantCostBucket) {
	b.lruPrev = l.lruTail
	b.lruNext = nil
	if l.lruTail != nil {
		l.lruTail.lruNext = b
	} else {
		l.lruHead = b
	}
	l.lruTail = b
}

func (l *CostWeightedTokenLimiter) getOrCreateBucketLocked(tenantID string, now time.Time, burst int64) *tenantCostBucket {
	if b, ok := l.tenants[tenantID]; ok {
		l.unlinkLRULocked(b)
		l.pushLRUTailLocked(b)
		return b
	}
	if len(l.tenants) >= l.cfg.MaxTrackedTenants {
		for cand := l.lruHead; cand != nil; cand = cand.lruNext {
			if cand.inFlightCost == 0 || l.inFlightCost == 0 {
				l.unlinkLRULocked(cand)
				delete(l.tenants, cand.id)
				l.evictedIdleTenantsTotal.Add(1)
				break
			}
		}
	}
	b := &tenantCostBucket{
		id:         tenantID,
		tokens:     float64(burst),
		lastRefill: now,
	}
	l.tenants[tenantID] = b
	l.pushLRUTailLocked(b)
	l.trackedTenantsAtomic.Store(int64(len(l.tenants)))
	return b
}

func refillCostBucket(b *tenantCostBucket, now time.Time, rate float64, burst int64) {
	if elapsed := now.Sub(b.lastRefill); elapsed > 0 {
		b.tokens += elapsed.Seconds() * rate
		if b.tokens > float64(burst) {
			b.tokens = float64(burst)
		}
		b.lastRefill = now
	} else if b.tokens > float64(burst) {
		b.tokens = float64(burst)
	}
}

// TenantAvailableTokens returns the current refilled cost-unit tokens available for tenantID.
func (l *CostWeightedTokenLimiter) TenantAvailableTokens(tenantID string) float64 {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	rate, burst, _ := l.effectiveTenantPolicyLocked(tenantID)
	b, ok := l.tenants[tenantID]
	if !ok {
		return float64(burst)
	}
	refillCostBucket(b, now, rate, burst)
	return b.tokens
}

// AcquireCost admits a request of integer cost >= 1 for tenantID if both the tenant's cost-rate token
// bucket and the global MaxInFlightCost ceiling have sufficient budget. Callers MUST call ReleaseCost(cost)
// once request execution finishes.
func (l *CostWeightedTokenLimiter) AcquireCost(ctx context.Context, tenantID string, cost int) error {
	_, err := l.acquireCostInternal(ctx, tenantID, cost)
	return err
}

func (l *CostWeightedTokenLimiter) acquireCostInternal(ctx context.Context, tenantID string, cost int) (retryAfterSec int, err error) {
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return l.cfg.RetryAfterSeconds, ctxErr
		}
	}
	if cost < 1 {
		l.rejectedInvalidCostTotal.Add(1)
		return l.cfg.RetryAfterSeconds, ErrInvalidCost
	}

	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	cost64 := int64(cost)
	now := l.now()

	l.mu.Lock()
	rate, burst, maxTenantInFlight := l.effectiveTenantPolicyLocked(tenantID)

	effectiveGlobalCeiling := l.cfg.MaxInFlightCost
	if l.cfg.InteractiveReserveCost > 0 && cost > l.cfg.InteractiveMaxCost {
		effectiveGlobalCeiling = l.cfg.MaxInFlightCost - l.cfg.InteractiveReserveCost
	}

	if cost64 > burst || cost64 > effectiveGlobalCeiling || (maxTenantInFlight > 0 && cost64 > maxTenantInFlight) {
		l.rejectedInvalidCostTotal.Add(1)
		l.mu.Unlock()
		return l.cfg.RetryAfterSeconds, fmt.Errorf("%w: cost=%d (burst=%d, max_in_flight=%d)",
			ErrCostExceedsCapacity, cost, burst, effectiveGlobalCeiling)
	}

	b := l.getOrCreateBucketLocked(tenantID, now, burst)
	refillCostBucket(b, now, rate, burst)

	if b.tokens < float64(cost64) {
		deficit := float64(cost64) - b.tokens
		waitSec := int(math.Ceil(deficit / rate))
		if waitSec < l.cfg.RetryAfterSeconds {
			waitSec = l.cfg.RetryAfterSeconds
		}
		l.rejectedRateLimitTotal.Add(1)
		l.mu.Unlock()
		return waitSec, ErrCostRateLimited
	}

	if maxTenantInFlight > 0 && b.inFlightCost+cost64 > maxTenantInFlight {
		l.rejectedInFlightCostTotal.Add(1)
		l.mu.Unlock()
		return l.cfg.RetryAfterSeconds, ErrCostInFlightExceeded
	}

	if l.inFlightCost+cost64 > effectiveGlobalCeiling {
		l.rejectedInFlightCostTotal.Add(1)
		l.mu.Unlock()
		return l.cfg.RetryAfterSeconds, ErrCostInFlightExceeded
	}

	b.tokens -= float64(cost64)
	if maxTenantInFlight > 0 {
		b.inFlightCost += cost64
	}
	l.inFlightCost += cost64
	l.inFlightCostAtomic.Store(l.inFlightCost)
	l.admittedRequests.Add(1)
	l.admittedCostUnits.Add(uint64(cost64))
	l.mu.Unlock()
	return 0, nil
}

// ReleaseCost releases cost units previously acquired via AcquireCost back to the global in-flight budget.
func (l *CostWeightedTokenLimiter) ReleaseCost(cost int) {
	if l == nil || cost <= 0 {
		return
	}
	cost64 := int64(cost)
	l.mu.Lock()
	if l.inFlightCost >= cost64 {
		l.inFlightCost -= cost64
	} else {
		l.inFlightCost = 0
	}
	if l.inFlightCost == 0 {
		for _, b := range l.tenants {
			b.inFlightCost = 0
		}
	}
	l.inFlightCostAtomic.Store(l.inFlightCost)
	l.mu.Unlock()
}

// ReleaseTenantCost releases cost units for both the global in-flight budget and tenantID's in-flight tracker.
func (l *CostWeightedTokenLimiter) ReleaseTenantCost(tenantID string, cost int) {
	if l == nil || cost <= 0 {
		return
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	cost64 := int64(cost)
	l.mu.Lock()
	if b, ok := l.tenants[tenantID]; ok {
		if b.inFlightCost >= cost64 {
			b.inFlightCost -= cost64
		} else {
			b.inFlightCost = 0
		}
	}
	if l.inFlightCost >= cost64 {
		l.inFlightCost -= cost64
	} else {
		l.inFlightCost = 0
	}
	l.inFlightCostAtomic.Store(l.inFlightCost)
	l.mu.Unlock()
}

// Middleware returns a net/http middleware that classifies each request's integer cost (honoring
// X-RawGo-Cost when HonorCostHeader is true, otherwise invoking costClassifier) and enforces
// per-tenant cost-rate token buckets and the global MaxInFlightCost concurrency budget.
func (l *CostWeightedTokenLimiter) Middleware(costClassifier func(*http.Request) int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if next == nil {
			next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cost := 0
			if l.cfg.HonorCostHeader {
				if rawCost := strings.TrimSpace(r.Header.Get(l.cfg.CostHeader)); rawCost != "" {
					parsed, err := strconv.Atoi(rawCost)
					if err != nil || parsed < 1 {
						l.rejectedInvalidCostTotal.Add(1)
						h := w.Header()
						h.Set("Content-Type", "application/json; charset=utf-8")
						h.Set(HeaderCostRejected, "invalid_cost_header")
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write(invalidCostJSONBody)
						return
					}
					cost = parsed
				}
			}
			if cost < 1 {
				if costClassifier != nil {
					cost = costClassifier(r)
				}
				if cost < 1 {
					cost = 1
				}
			}

			var tenantID string
			if l.cfg.TenantExtractor != nil {
				tenantID = strings.TrimSpace(l.cfg.TenantExtractor(r))
			}
			if tenantID == "" {
				tenantID = strings.TrimSpace(r.Header.Get(l.cfg.TenantHeader))
			}
			if tenantID == "" {
				tenantID = DefaultTenantID
			}

			retrySec, err := l.acquireCostInternal(r.Context(), tenantID, cost)
			if err != nil {
				h := w.Header()
				h.Set("Content-Type", "application/json; charset=utf-8")
				h.Set("Retry-After", strconv.Itoa(retrySec))
				switch {
				case errors.Is(err, ErrCostExceedsCapacity):
					h.Set(HeaderCostRejected, "cost_exceeds_capacity")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write(costCapacityJSONBody)
				case errors.Is(err, ErrCostInFlightExceeded):
					h.Set(HeaderCostRejected, "global_inflight_cost_exceeded")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write(costInFlightJSONBody)
				default:
					h.Set(HeaderCostRejected, "tenant_rate_limited")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write(costRateLimitJSONBody)
				}
				return
			}
			defer l.ReleaseTenantCost(tenantID, cost)
			next.ServeHTTP(w, r)
		})
	}
}

// WrapHTTP wraps next directly using l.Middleware(costClassifier).
func (l *CostWeightedTokenLimiter) WrapHTTP(next http.Handler, costClassifier func(*http.Request) int) http.Handler {
	return l.Middleware(costClassifier)(next)
}
