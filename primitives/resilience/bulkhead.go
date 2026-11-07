package resilience

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. Bulkhead Configuration & Fairness/Execution Modes
// ============================================================================

// BulkheadFairness defines waiter admission ordering when all execution slots are occupied.
type BulkheadFairness string

const (
	// FairnessFIFO admits waiting callers in strict first-in, first-out arrival order
	// and prevents newly arriving callers from barging ahead of queued waiters.
	FairnessFIFO BulkheadFairness = "fifo"
)

// BulkheadExecutionMode governs how Execute behaves when the caller's context
// expires while the protected callback is still running.
type BulkheadExecutionMode string

const (
	// BulkheadSynchronous is the safe default: Execute runs the callback on the
	// calling goroutine and holds the execution permit until the callback returns.
	// Zero extra goroutines are spawned.
	BulkheadSynchronous BulkheadExecutionMode = "synchronous"
	// BulkheadEarlyReturnOnCancel runs the callback after acquiring one of the
	// MaxConcurrent permits and returns early to the caller if ctx is canceled while
	// the callback ignores cancellation.
	//
	// Permit Retention Guarantee:
	//   - Returning early NEVER releases the execution permit while the callback
	//     continues running. The continuing goroutine retains the permit (counted in
	//     InFlight and OrphanedInFlight) until the callback actually exits.
	//   - Because a goroutine is only started AFTER acquiring a permit from the fixed
	//     MaxConcurrent pool, outstanding continuing callbacks are strictly bounded
	//     by MaxConcurrent (never launching unlimited detached goroutines).
	BulkheadEarlyReturnOnCancel BulkheadExecutionMode = "early_return_on_cancel"
)

// BulkheadConfig configures a concurrency-isolating Bulkhead.
type BulkheadConfig struct {
	// Name identifies this bulkhead in snapshots, errors, and hooks.
	Name string
	// MaxConcurrent is the maximum number of concurrent in-flight executions (>= 1).
	MaxConcurrent int
	// MaxWaiters is the maximum number of callers allowed to wait in the FIFO queue
	// when all MaxConcurrent slots are occupied (0 = fail-fast immediately with ErrBulkheadFull).
	MaxWaiters int
	// MaxWaitDuration bounds how long a queued caller may wait for a permit
	// (0 = bounded by caller ctx when MaxWaiters > 0).
	MaxWaitDuration time.Duration
	// Fairness specifies the queue ordering policy (defaults to FairnessFIFO).
	Fairness BulkheadFairness
	// ExecutionMode specifies synchronous (default) or permit-retaining early return on cancel.
	ExecutionMode BulkheadExecutionMode
	// PanicPolicy controls whether panics re-panic after releasing the permit (PanicRePanic, default)
	// or return *PanicError (PanicReturnError).
	PanicPolicy PanicPolicy
	// Clock provides time and timers (defaults to SystemClock).
	Clock Clock
	// Hooks receives OnAdmissionRejected and OnPanic outside internal locks.
	Hooks Hooks
}

// DefaultBulkheadConfig returns a validated fail-fast BulkheadConfig with MaxConcurrent=32.
func DefaultBulkheadConfig(name string) BulkheadConfig {
	if name == "" {
		name = "default-bulkhead"
	}
	return BulkheadConfig{
		Name:          name,
		MaxConcurrent: 32,
		MaxWaiters:    0,
		Fairness:      FairnessFIFO,
		ExecutionMode: BulkheadSynchronous,
		PanicPolicy:   PanicRePanic,
		Clock:         SystemClock(),
	}
}

// Validate checks BulkheadConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *BulkheadConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil BulkheadConfig", ErrInvalidConfig)
	}
	if cfg.MaxConcurrent < 1 {
		return fmt.Errorf("%w: MaxConcurrent must be >= 1, got %d", ErrInvalidConfig, cfg.MaxConcurrent)
	}
	if cfg.MaxWaiters < 0 {
		return fmt.Errorf("%w: MaxWaiters must be >= 0, got %d", ErrInvalidConfig, cfg.MaxWaiters)
	}
	if cfg.MaxWaitDuration < 0 {
		return fmt.Errorf("%w: MaxWaitDuration must be >= 0, got %v", ErrInvalidConfig, cfg.MaxWaitDuration)
	}
	switch cfg.Fairness {
	case "":
		cfg.Fairness = FairnessFIFO
	case FairnessFIFO:
	default:
		return fmt.Errorf("%w: unknown BulkheadFairness %q", ErrInvalidConfig, cfg.Fairness)
	}
	switch cfg.ExecutionMode {
	case "":
		cfg.ExecutionMode = BulkheadSynchronous
	case BulkheadSynchronous, BulkheadEarlyReturnOnCancel:
	default:
		return fmt.Errorf("%w: unknown BulkheadExecutionMode %q", ErrInvalidConfig, cfg.ExecutionMode)
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Name == "" {
		cfg.Name = "bulkhead"
	}
	return nil
}

// ============================================================================
// 2. Bulkhead Implementation & Permit Ownership
// ============================================================================

type bulkheadWaiter struct {
	ready     chan struct{}
	granted   bool
	closedErr error
}

// BulkheadPermit represents an acquired execution slot in a Bulkhead.
// Callers using Acquire directly must invoke Release() when the protected execution completes.
// Release is idempotent.
type BulkheadPermit struct {
	b        *Bulkhead
	released atomic.Bool
}

// Release returns the execution slot to the Bulkhead (or transfers it to the next
// FIFO waiter). Calling Release more than once is a no-op.
func (p *BulkheadPermit) Release() {
	if p == nil || p.b == nil {
		return
	}
	if !p.released.CompareAndSwap(false, true) {
		return
	}
	p.b.releaseSlot()
}

// BulkheadSnapshot captures point-in-time state and metrics for a Bulkhead.
type BulkheadSnapshot struct {
	Name                   string `json:"name"`
	MaxConcurrent          int    `json:"max_concurrent"`
	MaxWaiters             int    `json:"max_waiters"`
	InFlight               int    `json:"in_flight"`
	AvailablePermits       int    `json:"available_permits"`
	Waiters                int    `json:"waiters"`
	OrphanedInFlight       int    `json:"orphaned_in_flight"`
	AdmittedTotal          uint64 `json:"admitted_total"`
	RejectedTotal          uint64 `json:"rejected_total"`
	WaitCanceledTotal      uint64 `json:"wait_canceled_total"`
	WaitTimedOutTotal      uint64 `json:"wait_timed_out_total"`
	UncooperativeTotal     uint64 `json:"uncooperative_total"`
	PanicsTotal            uint64 `json:"panics_total"`
}

// BulkheadShutdownReport describes the state of a Bulkhead upon Shutdown completion.
type BulkheadShutdownReport struct {
	Name              string `json:"name"`
	CanceledWaiters   int    `json:"canceled_waiters"`
	RemainingInFlight int    `json:"remaining_in_flight"`
	OrphanedInFlight  int    `json:"orphaned_in_flight"`
}

// Bulkhead bounds concurrent execution for a dependency or workload.
type Bulkhead struct {
	cfg BulkheadConfig

	mu                 sync.Mutex
	closed             bool
	inUse              int
	orphanedInFlight   int
	waiters            []*bulkheadWaiter
	admittedTotal      uint64
	rejectedTotal      uint64
	waitCanceledTotal  uint64
	waitTimedOutTotal  uint64
	uncooperativeTotal uint64
	panicsTotal        uint64
}

// NewBulkhead validates cfg and constructs a Bulkhead.
func NewBulkhead(cfg BulkheadConfig) (*Bulkhead, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Bulkhead{cfg: cfg}, nil
}

// Name returns the bulkhead's configured name.
func (b *Bulkhead) Name() string {
	return b.cfg.Name
}

// Acquire claims an execution permit from the Bulkhead or waits in strict FIFO
// order if MaxWaiters > 0.
func (b *Bulkhead) Acquire(ctx context.Context) (*BulkheadPermit, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		b.mu.Lock()
		b.waitCanceledTotal++
		b.mu.Unlock()
		return nil, err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ErrClosed
	}

	// Fast path: slot available and no FIFO waiters ahead of us.
	if b.inUse < b.cfg.MaxConcurrent && len(b.waiters) == 0 {
		b.inUse++
		b.admittedTotal++
		b.mu.Unlock()
		return &BulkheadPermit{b: b}, nil
	}

	// Fail-fast or waiter queue full.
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

	w := &bulkheadWaiter{
		ready: make(chan struct{}),
	}
	b.waiters = append(b.waiters, w)
	b.mu.Unlock()

	// Wait for either slot handoff, caller ctx cancellation, or MaxWaitDuration expiry.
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

	// If using a FakeClock in tests where MaxWaitDuration is set, also support context cancellation cleanly.
	select {
	case <-w.ready:
		if w.closedErr != nil {
			return nil, w.closedErr
		}
		// Check if caller ctx was also canceled simultaneously; if so, do not start execution
		// and immediately pass the granted permit to the next waiter!
		if err := ctx.Err(); err != nil {
			b.mu.Lock()
			b.waitCanceledTotal++
			b.mu.Unlock()
			b.releaseSlot()
			return nil, err
		}
		b.mu.Lock()
		b.admittedTotal++
		b.mu.Unlock()
		return &BulkheadPermit{b: b}, nil

	case <-waitCtx.Done():
		b.mu.Lock()
		if w.granted {
			// Race resolution: releaseSlot() already handed the permit to w just as waitCtx expired.
			// Transfer the slot to the next waiter (or decrement inUse) so no permit ever leaks!
			if w.closedErr != nil {
				b.mu.Unlock()
				return nil, w.closedErr
			}
			timedOut := hasWaitTimeout && ctx.Err() == nil
			if timedOut {
				b.waitTimedOutTotal++
			} else {
				b.waitCanceledTotal++
			}
			b.mu.Unlock()
			b.releaseSlot()
			if timedOut {
				safeCallHook(b.cfg.Hooks.OnAdmissionRejected, AdmissionRejectedEvent{
					PolicyName: b.cfg.Name,
					Reason:     ErrAdmissionTimeout,
				})
				return nil, ErrAdmissionTimeout
			}
			return nil, ctx.Err()
		}

		// Remove w from the FIFO waiter slice.
		for i, cur := range b.waiters {
			if cur == w {
				b.waiters = append(b.waiters[:i], b.waiters[i+1:]...)
				break
			}
		}
		timedOut := hasWaitTimeout && ctx.Err() == nil
		if timedOut {
			b.waitTimedOutTotal++
		} else {
			b.waitCanceledTotal++
		}
		inUseSnap := b.inUse
		waitSnap := len(b.waiters)
		b.mu.Unlock()

		if timedOut {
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

func (b *Bulkhead) releaseSlot() {
	b.mu.Lock()
	for len(b.waiters) > 0 {
		w := b.waiters[0]
		b.waiters[0] = nil
		b.waiters = b.waiters[1:]
		w.granted = true
		close(w.ready)
		b.mu.Unlock()
		return
	}
	if b.inUse > 0 {
		b.inUse--
	}
	b.mu.Unlock()
}

// Execute acquires a permit from the Bulkhead, invokes fn, and releases the permit
// only when fn actually terminates.
func (b *Bulkhead) Execute(ctx context.Context, fn func(ctx context.Context) error) error {
	_, err := ExecuteBulkheadValue(b, ctx, func(execCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(execCtx)
	})
	return err
}

// ExecuteBulkheadValue runs a typed callback fn under the Bulkhead.
func ExecuteBulkheadValue[T any](b *Bulkhead, ctx context.Context, fn func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	permit, err := b.Acquire(ctx)
	if err != nil {
		return zero, err
	}

	if b.cfg.ExecutionMode == BulkheadEarlyReturnOnCancel {
		return executeBulkheadEarlyReturn(b, ctx, permit, fn)
	}

	// Default BulkheadSynchronous mode: run directly on caller goroutine; permit is
	// held until fn returns (even if ctx times out while fn is still running).
	val, callErr, pVal, panicked := invokeRetryCallback(ctx, fn)
	permit.Release()
	if panicked {
		b.mu.Lock()
		b.panicsTotal++
		b.mu.Unlock()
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
	return val, callErr
}

type earlyReturnOutcome[T any] struct {
	val      T
	err      error
	pVal     any
	panicked bool
	stack    []byte
}

func executeBulkheadEarlyReturn[T any](
	b *Bulkhead,
	ctx context.Context,
	permit *BulkheadPermit,
	fn func(ctx context.Context) (T, error),
) (T, error) {
	var zero T
	doneCh := make(chan earlyReturnOutcome[T], 1)
	var abandoned atomic.Bool

	go func() {
		defer func() {
			if abandoned.Load() {
				b.mu.Lock()
				if b.orphanedInFlight > 0 {
					b.orphanedInFlight--
				}
				b.mu.Unlock()
			}
			// Crucial: the permit is ONLY released here when fn actually finishes!
			permit.Release()
		}()

		val, callErr, pVal, panicked := invokeRetryCallback(ctx, fn)
		var st []byte
		if panicked {
			st = debug.Stack()
		}
		doneCh <- earlyReturnOutcome[T]{
			val:      val,
			err:      callErr,
			pVal:     pVal,
			panicked: panicked,
			stack:    st,
		}
	}()

	select {
	case out := <-doneCh:
		if out.panicked {
			b.mu.Lock()
			b.panicsTotal++
			b.mu.Unlock()
			safeCallHook(b.cfg.Hooks.OnPanic, PanicEvent{
				Operation: b.cfg.Name,
				Attempt:   1,
				Value:     out.pVal,
			})
			if b.cfg.PanicPolicy == PanicRePanic {
				panic(out.pVal)
			}
			return zero, &PanicError{
				Operation: b.cfg.Name,
				Attempt:   1,
				Value:     out.pVal,
				Stack:     out.stack,
			}
		}
		return out.val, out.err

	case <-ctx.Done():
		// Check if fn finished concurrently before marking orphaned.
		select {
		case out := <-doneCh:
			if out.panicked {
				b.mu.Lock()
				b.panicsTotal++
				b.mu.Unlock()
				safeCallHook(b.cfg.Hooks.OnPanic, PanicEvent{
					Operation: b.cfg.Name,
					Attempt:   1,
					Value:     out.pVal,
				})
				if b.cfg.PanicPolicy == PanicRePanic {
					panic(out.pVal)
				}
				return zero, &PanicError{
					Operation: b.cfg.Name,
					Attempt:   1,
					Value:     out.pVal,
					Stack:     out.stack,
				}
			}
			return out.val, out.err
		default:
		}

		b.mu.Lock()
		b.orphanedInFlight++
		b.uncooperativeTotal++
		b.mu.Unlock()
		abandoned.Store(true)
		return zero, fmt.Errorf("%w: %w", ErrUncooperativeCallback, ctx.Err())
	}
}

// Shutdown closes the Bulkhead to new admissions, cancels all queued FIFO waiters
// with ErrClosed, and waits for all active (and any orphaned) callbacks to release
// their permits until ctx expires.
func (b *Bulkhead) Shutdown(ctx context.Context) (BulkheadShutdownReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	b.closed = true
	canceledWaiters := len(b.waiters)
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
		orphaned := b.orphanedInFlight
		b.mu.Unlock()
		if inUse == 0 {
			return BulkheadShutdownReport{
				Name:              b.cfg.Name,
				CanceledWaiters:   canceledWaiters,
				RemainingInFlight: 0,
				OrphanedInFlight:  0,
			}, nil
		}
		if err := b.cfg.Clock.Sleep(ctx, 2*time.Millisecond); err != nil {
			b.mu.Lock()
			inUse = b.inUse
			orphaned = b.orphanedInFlight
			b.mu.Unlock()
			return BulkheadShutdownReport{
					Name:              b.cfg.Name,
					CanceledWaiters:   canceledWaiters,
					RemainingInFlight: inUse,
					OrphanedInFlight:  orphaned,
				}, fmt.Errorf("%w: bulkhead %q shutdown timed out with %d in-flight (%d orphaned): %v",
					ErrUncooperativeCallback, b.cfg.Name, inUse, orphaned, err)
		}
	}
}

// Snapshot returns an atomic point-in-time snapshot of the Bulkhead.
func (b *Bulkhead) Snapshot() BulkheadSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	avail := b.cfg.MaxConcurrent - b.inUse
	if avail < 0 {
		avail = 0
	}
	return BulkheadSnapshot{
		Name:               b.cfg.Name,
		MaxConcurrent:      b.cfg.MaxConcurrent,
		MaxWaiters:         b.cfg.MaxWaiters,
		InFlight:           b.inUse,
		AvailablePermits:   avail,
		Waiters:            len(b.waiters),
		OrphanedInFlight:   b.orphanedInFlight,
		AdmittedTotal:      b.admittedTotal,
		RejectedTotal:      b.rejectedTotal,
		WaitCanceledTotal:  b.waitCanceledTotal,
		WaitTimedOutTotal:  b.waitTimedOutTotal,
		UncooperativeTotal: b.uncooperativeTotal,
		PanicsTotal:        b.panicsTotal,
	}
}

func (b *Bulkhead) isIdle() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inUse == 0 && len(b.waiters) == 0 && b.orphanedInFlight == 0
}

// ============================================================================
// 3. Bounded KeyedBulkheads Registry
// ============================================================================

// KeyedBulkheadsConfig configures a bounded per-key Bulkhead registry.
type KeyedBulkheadsConfig struct {
	MaxKeys        int
	IdleTTL        time.Duration
	OverflowPolicy KeyOverflowPolicy
	Template       BulkheadConfig
}

type keyedBulkheadEntry struct {
	bulkhead *Bulkhead
	lastUsed time.Time
}

// KeyedBulkheads manages a bounded map of per-key Bulkheads.
// Bulkheads with active in-flight executions or queued waiters are never evicted.
type KeyedBulkheads struct {
	cfg              KeyedBulkheadsConfig
	mu               sync.Mutex
	closed           bool
	entries          map[string]*keyedBulkheadEntry
	overflowBulkhead *Bulkhead
	evictionsTotal   uint64
	overflowTotal    uint64
}

// NewKeyedBulkheads validates cfg and constructs a bounded KeyedBulkheads registry.
func NewKeyedBulkheads(cfg KeyedBulkheadsConfig) (*KeyedBulkheads, error) {
	if cfg.MaxKeys == 0 {
		cfg.MaxKeys = 1024
	}
	if cfg.MaxKeys < 1 {
		return nil, fmt.Errorf("%w: KeyedBulkheadsConfig.MaxKeys must be >= 1, got %d", ErrInvalidConfig, cfg.MaxKeys)
	}
	if cfg.IdleTTL == 0 {
		cfg.IdleTTL = 10 * time.Minute
	}
	if cfg.IdleTTL < 0 {
		return nil, fmt.Errorf("%w: KeyedBulkheadsConfig.IdleTTL must be >= 0", ErrInvalidConfig)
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
	ovBulk, err := NewBulkhead(ovCfg)
	if err != nil {
		return nil, err
	}
	return &KeyedBulkheads{
		cfg:              cfg,
		entries:          make(map[string]*keyedBulkheadEntry),
		overflowBulkhead: ovBulk,
	}, nil
}

func (kb *KeyedBulkheads) getOrCreate(key string) (*Bulkhead, error) {
	now := kb.cfg.Template.Clock.Now()
	kb.mu.Lock()
	defer kb.mu.Unlock()
	if kb.closed {
		return nil, ErrClosed
	}
	if ent, ok := kb.entries[key]; ok {
		ent.lastUsed = now
		return ent.bulkhead, nil
	}

	if len(kb.entries) >= kb.cfg.MaxKeys {
		var victimKey string
		var victimTime time.Time
		for k, ent := range kb.entries {
			if !ent.bulkhead.isIdle() {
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
			return kb.overflowBulkhead, nil
		}
	}

	bCfg := kb.cfg.Template
	bCfg.Name = kb.cfg.Template.Name + ":" + key
	bh, err := NewBulkhead(bCfg)
	if err != nil {
		return nil, err
	}
	kb.entries[key] = &keyedBulkheadEntry{
		bulkhead: bh,
		lastUsed: now,
	}
	return bh, nil
}

// Execute runs fn under the Bulkhead for key.
func (kb *KeyedBulkheads) Execute(ctx context.Context, key string, fn func(ctx context.Context) error) error {
	bh, err := kb.getOrCreate(key)
	if err != nil {
		return err
	}
	return bh.Execute(ctx, fn)
}

// Stats returns key count, eviction count, and overflow count for the registry.
func (kb *KeyedBulkheads) Stats() (activeKeys int, evictions uint64, overflows uint64) {
	kb.mu.Lock()
	defer kb.mu.Unlock()
	return len(kb.entries), kb.evictionsTotal, kb.overflowTotal
}
