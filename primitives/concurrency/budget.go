package concurrency

import (
	"context"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

var nextBudgetID atomic.Uint64

// BudgetConfig configures a weighted admission control Budget.
type BudgetConfig struct {
	// Name identifies the budget in errors and telemetry snapshots.
	Name string
	// Capacity is the maximum total weight that may be concurrently reserved (must be > 0).
	Capacity int64
	// MaxWaiters bounds the number of callers allowed to wait concurrently when capacity is exhausted.
	//   - 0 means unlimited waiting callers (bounded by caller goroutines).
	//   - > 0 rejects additional waiting callers with ErrWaiterQueueFull once MaxWaiters are queued.
	//   - < 0 disables waiting completely (Acquire behaves like TryAcquire).
	MaxWaiters int
	// Fairness selects strict FIFO (FairnessFIFO, default) or bounded opportunistic wake-up (FairnessOpportunistic).
	Fairness FairnessPolicy
	// MaxHeadSkips bounds how many times the head waiter may be bypassed under FairnessOpportunistic
	// before strict FIFO is enforced for that head waiter (defaults to 8 when <= 0).
	MaxHeadSkips int
}

// BudgetStats provides a point-in-time concurrency-safe snapshot of a Budget's state and counters.
type BudgetStats struct {
	Name             string         `json:"name"`
	Capacity         int64          `json:"capacity"`
	Reserved         int64          `json:"reserved"`
	Available        int64          `json:"available"`
	WaitingCallers   int            `json:"waiting_callers"`
	MaxWaiters       int            `json:"max_waiters"`
	Fairness         FairnessPolicy `json:"fairness"`
	Closed           bool           `json:"closed"`
	AcquiredTotal    uint64         `json:"acquired_total"`
	RejectedTotal    uint64         `json:"rejected_total"`
	CancelledWaiters uint64         `json:"cancelled_waiters"`
	ReleasedTotal    uint64         `json:"released_total"`
	WaitNanosTotal   uint64         `json:"wait_nanos_total"`
}

type budgetWaiter struct {
	weight  int64
	skips   int
	granted bool
	err     error
	ready   chan struct{}
	prev    *budgetWaiter
	next    *budgetWaiter
}

// Budget enforces an explicit in-process concurrency permit or weighted resource limit
// (such as active workers, in-flight requests, or declared logical buffer bytes).
//
// Enforcement Boundary:
//   - Budget accounts for declared reservation weights across cooperative callers.
//   - Accounting for declared byte weights does not enforce an OS/runtime heap limit,
//     and limiting concurrency permits does not enforce an OS CPU quota.
type Budget struct {
	id           uint64
	name         string
	capacity     int64
	maxWaiters   int
	fairness     FairnessPolicy
	maxHeadSkips int

	mu        sync.Mutex
	reserved  int64
	closed    bool
	waitHead  *budgetWaiter
	waitTail  *budgetWaiter
	waitCount int

	acquiredTotal    atomic.Uint64
	rejectedTotal    atomic.Uint64
	cancelledWaiters atomic.Uint64
	releasedTotal    atomic.Uint64
	waitNanosTotal   atomic.Uint64
}

// NewBudget constructs a weighted resource Budget with explicit capacity and waiter bounds.
// Constructing a Budget starts zero goroutines or timers.
func NewBudget(cfg BudgetConfig) (*Budget, error) {
	if cfg.Capacity <= 0 {
		return nil, ErrInvalidConfig
	}
	maxSkips := cfg.MaxHeadSkips
	if maxSkips <= 0 {
		maxSkips = 8
	}
	return &Budget{
		id:           nextBudgetID.Add(1),
		name:         cfg.Name,
		capacity:     cfg.Capacity,
		maxWaiters:   cfg.MaxWaiters,
		fairness:     cfg.Fairness,
		maxHeadSkips: maxSkips,
	}, nil
}

// NewSemaphore is a convenience constructor for a permit-based Budget with capacity permits.
func NewSemaphore(name string, permits int64, maxWaiters int) (*Budget, error) {
	return NewBudget(BudgetConfig{
		Name:       name,
		Capacity:   permits,
		MaxWaiters: maxWaiters,
		Fairness:   FairnessFIFO,
	})
}

// Name returns the budget's configured identifier.
func (b *Budget) Name() string {
	return b.name
}

// Capacity returns the total configured weight capacity of the budget.
func (b *Budget) Capacity() int64 {
	return b.capacity
}

// Reserved returns the currently reserved weight.
func (b *Budget) Reserved() int64 {
	b.mu.Lock()
	r := b.reserved
	b.mu.Unlock()
	return r
}

// Available returns the currently unreserved weight (`Capacity - Reserved`).
func (b *Budget) Available() int64 {
	b.mu.Lock()
	avail := b.capacity - b.reserved
	b.mu.Unlock()
	return avail
}

// Stats returns a point-in-time snapshot of the budget's utilization and counters.
func (b *Budget) Stats() BudgetStats {
	b.mu.Lock()
	reserved := b.reserved
	waitCount := b.waitCount
	closed := b.closed
	b.mu.Unlock()

	return BudgetStats{
		Name:             b.name,
		Capacity:         b.capacity,
		Reserved:         reserved,
		Available:        b.capacity - reserved,
		WaitingCallers:   waitCount,
		MaxWaiters:       b.maxWaiters,
		Fairness:         b.fairness,
		Closed:           closed,
		AcquiredTotal:    b.acquiredTotal.Load(),
		RejectedTotal:    b.rejectedTotal.Load(),
		CancelledWaiters: b.cancelledWaiters.Load(),
		ReleasedTotal:    b.releasedTotal.Load(),
		WaitNanosTotal:   b.waitNanosTotal.Load(),
	}
}

// TryAcquire attempts to reserve weight immediately without blocking.
// If weight <= 0, it returns ErrInvalidWeight.
// If weight > Capacity(), it returns *ImpossibleReservationError (wrapping ErrWeightExceedsCapacity).
// If the budget is closed, it returns ErrBudgetClosed.
// If capacity is currently unavailable (or ahead waiters exist under FairnessFIFO), it returns
// an *OverloadError wrapping ErrInsufficientCapacity.
func (b *Budget) TryAcquire(weight int64) (*Lease, error) {
	if weight <= 0 {
		b.rejectedTotal.Add(1)
		return nil, ErrInvalidWeight
	}
	if weight > b.capacity {
		b.rejectedTotal.Add(1)
		return nil, &ImpossibleReservationError{
			BudgetName: b.name,
			Requested:  weight,
			Capacity:   b.capacity,
		}
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		b.rejectedTotal.Add(1)
		return nil, ErrBudgetClosed
	}

	canGrant := b.capacity-b.reserved >= weight
	if canGrant && b.waitHead != nil {
		if b.fairness == FairnessFIFO || b.waitHead.skips >= b.maxHeadSkips {
			canGrant = false
		} else {
			b.waitHead.skips++
		}
	}

	if !canGrant {
		active := b.reserved
		queued := int64(b.waitCount)
		b.mu.Unlock()
		b.rejectedTotal.Add(1)
		return nil, &OverloadError{
			Component: "budget:" + b.name,
			Cause:     ErrInsufficientCapacity,
			Active:    active,
			Queued:    queued,
			Capacity:  b.capacity,
		}
	}

	b.reserved += weight
	b.mu.Unlock()
	b.acquiredTotal.Add(1)
	return newLease(b, weight), nil
}

// Acquire reserves weight from the budget, waiting until capacity is granted, ctx is cancelled,
// or the budget is closed.
//
// Zero-Goroutine Waiting:
// Acquire blocks on the caller's own goroutine using an intrusive waiter node and never spawns
// helper goroutines to monitor ctx.Done(). If ctx is cancelled simultaneously with a concurrent
// Release() granting the reservation, Acquire immediately refunds the weight and wakes eligible
// subsequent waiters before returning ctx.Err(), preventing permit leaks or stranded waiters.
func (b *Budget) Acquire(ctx context.Context, weight int64) (*Lease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if weight <= 0 {
		b.rejectedTotal.Add(1)
		return nil, ErrInvalidWeight
	}
	if weight > b.capacity {
		b.rejectedTotal.Add(1)
		return nil, &ImpossibleReservationError{
			BudgetName: b.name,
			Requested:  weight,
			Capacity:   b.capacity,
		}
	}
	if err := ctx.Err(); err != nil {
		b.rejectedTotal.Add(1)
		return nil, err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		b.rejectedTotal.Add(1)
		return nil, ErrBudgetClosed
	}

	// Fast path: immediate grant when no waiters are ahead (or opportunistic policy allows).
	canImmediate := b.capacity-b.reserved >= weight
	if canImmediate && b.waitHead != nil {
		if b.fairness == FairnessFIFO || b.waitHead.skips >= b.maxHeadSkips {
			canImmediate = false
		} else {
			b.waitHead.skips++
		}
	}
	if canImmediate {
		b.reserved += weight
		b.mu.Unlock()
		b.acquiredTotal.Add(1)
		return newLease(b, weight), nil
	}

	// Check waiter admission policy.
	if b.maxWaiters < 0 {
		active := b.reserved
		queued := int64(b.waitCount)
		b.mu.Unlock()
		b.rejectedTotal.Add(1)
		return nil, &OverloadError{
			Component: "budget:" + b.name,
			Cause:     ErrInsufficientCapacity,
			Active:    active,
			Queued:    queued,
			Capacity:  b.capacity,
		}
	}
	if b.maxWaiters > 0 && b.waitCount >= b.maxWaiters {
		active := b.reserved
		queued := int64(b.waitCount)
		b.mu.Unlock()
		b.rejectedTotal.Add(1)
		return nil, &OverloadError{
			Component: "budget:" + b.name,
			Cause:     ErrWaiterQueueFull,
			Active:    active,
			Queued:    queued,
			Capacity:  b.capacity,
		}
	}

	w := &budgetWaiter{
		weight: weight,
		ready:  make(chan struct{}),
	}
	b.enqueueWaiterLocked(w)
	startWait := time.Now()
	b.mu.Unlock()

	select {
	case <-w.ready:
		waitDur := time.Since(startWait)
		if waitDur > 0 {
			b.waitNanosTotal.Add(uint64(waitDur.Nanoseconds()))
		}
		if w.err != nil {
			b.rejectedTotal.Add(1)
			return nil, w.err
		}
		b.acquiredTotal.Add(1)
		return newLease(b, weight), nil

	case <-ctx.Done():
		waitDur := time.Since(startWait)
		if waitDur > 0 {
			b.waitNanosTotal.Add(uint64(waitDur.Nanoseconds()))
		}
		b.mu.Lock()
		if w.granted {
			// A concurrent Release() granted capacity to w just as ctx.Done() fired.
			// Refund the granted weight and wake subsequent waiters so capacity never leaks.
			b.reserved -= w.weight
			if b.reserved < 0 {
				b.reserved = 0
			}
			b.wakeWaitersLocked()
			b.mu.Unlock()
			b.cancelledWaiters.Add(1)
			return nil, context.Cause(ctx)
		}
		if w.err != nil {
			// Closed concurrently while waiting.
			b.mu.Unlock()
			b.rejectedTotal.Add(1)
			return nil, context.Cause(ctx)
		}
		wasHead := (w == b.waitHead)
		b.removeWaiterLocked(w)
		if wasHead {
			// Removing the head waiter may unblock smaller waiters behind it.
			b.wakeWaitersLocked()
		}
		b.mu.Unlock()
		b.cancelledWaiters.Add(1)
		return nil, context.Cause(ctx)
	}
}

// Close marks the budget as closed, rejecting all future reservations and waking any
// currently waiting callers with ErrBudgetClosed. Existing active Leases remain valid
// until their owners call Release().
func (b *Budget) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	for cur := b.waitHead; cur != nil; {
		next := cur.next
		cur.prev = nil
		cur.next = nil
		cur.err = ErrBudgetClosed
		close(cur.ready)
		cur = next
	}
	b.waitHead = nil
	b.waitTail = nil
	b.waitCount = 0
	b.mu.Unlock()
}

func (b *Budget) releaseWeight(weight int64) {
	if weight <= 0 {
		return
	}
	b.mu.Lock()
	b.reserved -= weight
	if b.reserved < 0 {
		b.reserved = 0
	}
	b.wakeWaitersLocked()
	b.mu.Unlock()
	b.releasedTotal.Add(1)
}

func (b *Budget) enqueueWaiterLocked(w *budgetWaiter) {
	w.prev = b.waitTail
	w.next = nil
	if b.waitTail != nil {
		b.waitTail.next = w
	} else {
		b.waitHead = w
	}
	b.waitTail = w
	b.waitCount++
}

func (b *Budget) removeWaiterLocked(w *budgetWaiter) {
	if w.prev != nil {
		w.prev.next = w.next
	} else if b.waitHead == w {
		b.waitHead = w.next
	}
	if w.next != nil {
		w.next.prev = w.prev
	} else if b.waitTail == w {
		b.waitTail = w.prev
	}
	w.prev = nil
	w.next = nil
	b.waitCount--
}

func (b *Budget) wakeWaitersLocked() {
	if b.closed {
		return
	}
	for b.waitHead != nil {
		avail := b.capacity - b.reserved
		head := b.waitHead
		if head.weight <= avail {
			b.removeWaiterLocked(head)
			b.reserved += head.weight
			head.granted = true
			close(head.ready)
			continue
		}
		if b.fairness == FairnessFIFO || head.skips >= b.maxHeadSkips {
			return
		}
		// Opportunistic lookahead: scan behind head for a waiter that fits in avail.
		progressed := false
		for cur := head.next; cur != nil; cur = cur.next {
			if head.skips >= b.maxHeadSkips {
				break
			}
			avail = b.capacity - b.reserved
			if cur.weight <= avail {
				b.removeWaiterLocked(cur)
				b.reserved += cur.weight
				cur.granted = true
				head.skips++
				close(cur.ready)
				progressed = true
				break
			}
		}
		if !progressed {
			return
		}
	}
}

// Lease represents an active weighted reservation held against a Budget.
// A Lease is safe for concurrent use: Release, Transfer, and Shrink use atomic state transitions
// to guarantee the underlying weight is released to the Budget at most once.
type Lease struct {
	budget *Budget
	weight atomic.Int64
}

func newLease(b *Budget, weight int64) *Lease {
	l := &Lease{budget: b}
	l.weight.Store(weight)
	return l
}

// Weight returns the currently held reservation weight (0 if already released or transferred).
func (l *Lease) Weight() int64 {
	if l == nil {
		return 0
	}
	return l.weight.Load()
}

// Budget returns the underlying Budget this Lease belongs to.
func (l *Lease) Budget() *Budget {
	if l == nil {
		return nil
	}
	return l.budget
}

// Release returns the reserved weight to the owning Budget.
// Release is idempotent: the first call returns true and releases the weight;
// all subsequent calls return false and have no effect.
func (l *Lease) Release() bool {
	if l == nil {
		return false
	}
	w := l.weight.Swap(0)
	if w <= 0 {
		return false
	}
	if l.budget != nil {
		l.budget.releaseWeight(w)
	}
	return true
}

// Transfer moves ownership of the reserved weight to a newly returned Lease and marks
// the receiver Lease as empty (Weight() == 0). This allows a caller to safely `defer lease.Release()`
// during admission setup and call `workerLease, err := lease.Transfer()` once the task is accepted
// by a worker without risking a double release or leaked reservation.
func (l *Lease) Transfer() (*Lease, error) {
	if l == nil {
		return nil, ErrLeaseAlreadyReleased
	}
	w := l.weight.Swap(0)
	if w <= 0 {
		return nil, ErrLeaseAlreadyReleased
	}
	return newLease(l.budget, w), nil
}

// Shrink reduces the held reservation weight to newWeight (where 0 < newWeight <= Weight())
// and immediately releases the difference back to the Budget.
func (l *Lease) Shrink(newWeight int64) error {
	if l == nil {
		return ErrLeaseAlreadyReleased
	}
	if newWeight <= 0 {
		return ErrInvalidWeight
	}
	for {
		cur := l.weight.Load()
		if cur <= 0 {
			return ErrLeaseAlreadyReleased
		}
		if newWeight > cur {
			return ErrInvalidWeight
		}
		if newWeight == cur {
			return nil
		}
		if l.weight.CompareAndSwap(cur, newWeight) {
			diff := cur - newWeight
			if l.budget != nil {
				l.budget.releaseWeight(diff)
			}
			return nil
		}
	}
}

// ReservationRequest specifies a Budget and weight for atomic multi-budget acquisition.
type ReservationRequest struct {
	Budget *Budget
	Weight int64
}

// CombinedLease holds reservations acquired across multiple Budgets via AcquireAll or TryAcquireAll.
type CombinedLease struct {
	mu     sync.Mutex
	leases []*Lease
}

// Leases returns a defensive slice copy of the constituent Leases.
func (c *CombinedLease) Leases() []*Lease {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*Lease, len(c.leases))
	copy(out, c.leases)
	return out
}

// Release releases all constituent Leases in reverse acquisition order.
// It is idempotent and returns true only on the first call that releases active leases.
func (c *CombinedLease) Release() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	leases := c.leases
	c.leases = nil
	c.mu.Unlock()
	if len(leases) == 0 {
		return false
	}
	releasedAny := false
	for i := len(leases) - 1; i >= 0; i-- {
		if leases[i].Release() {
			releasedAny = true
		}
	}
	return releasedAny
}

// Transfer moves ownership of all constituent Leases into a new CombinedLease,
// making subsequent Release() calls on the original CombinedLease a no-op.
func (c *CombinedLease) Transfer() (*CombinedLease, error) {
	if c == nil {
		return nil, ErrLeaseAlreadyReleased
	}
	c.mu.Lock()
	leases := c.leases
	c.leases = nil
	c.mu.Unlock()
	if len(leases) == 0 {
		return nil, ErrLeaseAlreadyReleased
	}
	return &CombinedLease{leases: leases}, nil
}

func normalizeReservationRequests(reqs []ReservationRequest) ([]ReservationRequest, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	byID := make(map[uint64]ReservationRequest, len(reqs))
	for _, r := range reqs {
		if r.Budget == nil {
			return nil, ErrInvalidConfig
		}
		if r.Weight <= 0 {
			r.Budget.rejectedTotal.Add(1)
			return nil, ErrInvalidWeight
		}
		if existing, ok := byID[r.Budget.id]; ok {
			sum, err := checkedAddInt64(existing.Weight, r.Weight)
			if err != nil {
				r.Budget.rejectedTotal.Add(1)
				return nil, err
			}
			existing.Weight = sum
			byID[r.Budget.id] = existing
		} else {
			byID[r.Budget.id] = r
		}
	}

	normalized := make([]ReservationRequest, 0, len(byID))
	for _, r := range byID {
		if r.Weight > r.Budget.capacity {
			r.Budget.rejectedTotal.Add(1)
			return nil, &ImpossibleReservationError{
				BudgetName: r.Budget.name,
				Requested:  r.Weight,
				Capacity:   r.Budget.capacity,
			}
		}
		normalized = append(normalized, r)
	}
	// Canonical ordering by monotonic budget.id prevents AB-BA deadlocks across concurrent callers.
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i].Budget.id < normalized[j].Budget.id
	})
	return normalized, nil
}

// TryAcquireAll attempts to acquire all requested budget weights in canonical order without waiting.
// If any reservation cannot be immediately granted, all previously acquired leases in the batch
// are released immediately in reverse order before returning the error.
func TryAcquireAll(reqs ...ReservationRequest) (*CombinedLease, error) {
	normalized, err := normalizeReservationRequests(reqs)
	if err != nil {
		return nil, err
	}
	if len(normalized) == 0 {
		return &CombinedLease{}, nil
	}

	acquired := make([]*Lease, 0, len(normalized))
	for _, r := range normalized {
		l, err := r.Budget.TryAcquire(r.Weight)
		if err != nil {
			for i := len(acquired) - 1; i >= 0; i-- {
				acquired[i].Release()
			}
			return nil, err
		}
		acquired = append(acquired, l)
	}
	return &CombinedLease{leases: acquired}, nil
}

// AcquireAll acquires all requested budget weights in canonical budget ID order,
// preventing AB-BA deadlocks when concurrent callers combine overlapping budgets.
// If any acquisition fails or ctx is cancelled, all already-acquired leases are
// immediately released in reverse order before returning the error.
func AcquireAll(ctx context.Context, reqs ...ReservationRequest) (*CombinedLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, err := normalizeReservationRequests(reqs)
	if err != nil {
		return nil, err
	}
	if len(normalized) == 0 {
		return &CombinedLease{}, nil
	}

	acquired := make([]*Lease, 0, len(normalized))
	for _, r := range normalized {
		l, err := r.Budget.Acquire(ctx, r.Weight)
		if err != nil {
			for i := len(acquired) - 1; i >= 0; i-- {
				acquired[i].Release()
			}
			return nil, err
		}
		acquired = append(acquired, l)
	}
	return &CombinedLease{leases: acquired}, nil
}

// RateBudgetConfig configures a token-bucket RateBudget for request/task rate pacing.
type RateBudgetConfig struct {
	Name          string
	RatePerSecond float64
	Burst         int64
	Now           func() time.Time
}

// RateBudget enforces a token-bucket admission rate distinct from active concurrency or queue depth.
type RateBudget struct {
	name    string
	rate    float64
	burst   int64
	nowFunc func() time.Time

	mu         sync.Mutex
	tokens     float64
	lastRefill time.Time
	closed     bool

	acquiredTotal atomic.Uint64
	rejectedTotal atomic.Uint64
}

// NewRateBudget constructs a token-bucket RateBudget with explicit RatePerSecond and Burst capacity.
func NewRateBudget(cfg RateBudgetConfig) (*RateBudget, error) {
	if cfg.RatePerSecond <= 0 || math.IsNaN(cfg.RatePerSecond) || math.IsInf(cfg.RatePerSecond, 0) || cfg.Burst <= 0 {
		return nil, ErrInvalidConfig
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	return &RateBudget{
		name:       cfg.Name,
		rate:       cfg.RatePerSecond,
		burst:      cfg.Burst,
		nowFunc:    nowFn,
		tokens:     float64(cfg.Burst),
		lastRefill: now,
	}, nil
}

func (r *RateBudget) refillLocked(now time.Time) {
	elapsed := now.Sub(r.lastRefill).Seconds()
	if elapsed > 0 {
		r.tokens += elapsed * r.rate
		if r.tokens > float64(r.burst) {
			r.tokens = float64(r.burst)
		}
		r.lastRefill = now
	}
}

// TryAcquire consumes tokens immediately if available, or returns an *OverloadError wrapping ErrRateLimited.
func (r *RateBudget) TryAcquire(tokens int64) error {
	if tokens <= 0 {
		r.rejectedTotal.Add(1)
		return ErrInvalidWeight
	}
	if tokens > r.burst {
		r.rejectedTotal.Add(1)
		return &ImpossibleReservationError{
			BudgetName: r.name,
			Requested:  tokens,
			Capacity:   r.burst,
		}
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.rejectedTotal.Add(1)
		return ErrBudgetClosed
	}
	now := r.nowFunc()
	r.refillLocked(now)
	if r.tokens < float64(tokens) {
		r.mu.Unlock()
		r.rejectedTotal.Add(1)
		return &OverloadError{
			Component: "rate_budget:" + r.name,
			Cause:     ErrRateLimited,
			Capacity:  r.burst,
		}
	}
	r.tokens -= float64(tokens)
	r.mu.Unlock()
	r.acquiredTotal.Add(1)
	return nil
}

// Acquire waits until tokens are available according to the configured rate or ctx is cancelled.
func (r *RateBudget) Acquire(ctx context.Context, tokens int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if tokens <= 0 {
		r.rejectedTotal.Add(1)
		return ErrInvalidWeight
	}
	if tokens > r.burst {
		r.rejectedTotal.Add(1)
		return &ImpossibleReservationError{
			BudgetName: r.name,
			Requested:  tokens,
			Capacity:   r.burst,
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			r.rejectedTotal.Add(1)
			return context.Cause(ctx)
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			r.rejectedTotal.Add(1)
			return ErrBudgetClosed
		}
		now := r.nowFunc()
		r.refillLocked(now)
		if r.tokens >= float64(tokens) {
			r.tokens -= float64(tokens)
			r.mu.Unlock()
			r.acquiredTotal.Add(1)
			return nil
		}
		deficit := float64(tokens) - r.tokens
		waitSec := deficit / r.rate
		r.mu.Unlock()

		waitDur := time.Duration(waitSec * float64(time.Second))
		if waitDur < time.Millisecond {
			waitDur = time.Millisecond
		}
		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			r.rejectedTotal.Add(1)
			return context.Cause(ctx)
		case <-timer.C:
		}
	}
}

// Close closes the RateBudget so subsequent TryAcquire/Acquire calls return ErrBudgetClosed.
func (r *RateBudget) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}
