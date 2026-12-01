package concurrency

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/concurrency module.
const Version = "0.2.0"

// ============================================================================
// 1. Work-Stealing Executor Pool (Local LIFO Deque + Peer FIFO Stealing)
// ============================================================================

// WorkStealingConfig configures a WorkStealingPool.
type WorkStealingConfig struct {
	// Name identifies this pool in diagnostics and overload errors.
	Name string
	// Workers sets the number of worker goroutines (defaults to 4 when <= 0).
	Workers int
	// LocalDequeSize sets the power-of-two per-worker deque capacity (defaults to 64 when <= 0).
	LocalDequeSize int
	// MaxGlobalQueue bounds the MPMC global injection queue (defaults to 512 when <= 0).
	MaxGlobalQueue int
}

// WorkStealingSnapshot reports point-in-time counters for a WorkStealingPool.
type WorkStealingSnapshot struct {
	Name        string `json:"name"`
	Workers     int    `json:"workers"`
	Running     bool   `json:"running"`
	Submitted   uint64 `json:"submitted"`
	Completed   uint64 `json:"completed"`
	LocalPops   uint64 `json:"local_pops"`
	PeerSteals  uint64 `json:"peer_steals"`
	GlobalPops  uint64 `json:"global_pops"`
	Rejected    uint64 `json:"rejected"`
	Panics      uint64 `json:"panics"`
	GlobalDepth int    `json:"global_depth"`
}

type wsTask struct {
	ctx  context.Context
	fn   func(ctx context.Context) error
	done chan error
}

var wsTaskPool = sync.Pool{
	New: func() any {
		return &wsTask{
			done: make(chan error, 1),
		}
	},
}

func acquireWSTask(ctx context.Context, fn func(ctx context.Context) error) *wsTask {
	t := wsTaskPool.Get().(*wsTask)
	t.ctx = ctx
	t.fn = fn
	return t
}

// wsLocalDeque is a bounded ring buffer supporting owner LIFO Push/PopBack (cache-warm)
// and peer FIFO StealFront (load-balancing oldest work first).
type wsLocalDeque struct {
	mu          sync.Mutex
	buf         []*wsTask
	head        int
	tail        int
	count       int
	atomicCount atomic.Int32
}

func newWSLocalDeque(capacity int) *wsLocalDeque {
	if capacity < 4 {
		capacity = 4
	}
	return &wsLocalDeque{
		buf: make([]*wsTask, capacity),
	}
}

func (d *wsLocalDeque) pushBack(t *wsTask) bool {
	d.mu.Lock()
	if d.count >= len(d.buf) {
		d.mu.Unlock()
		return false
	}
	d.buf[d.tail] = t
	d.tail++
	if d.tail == len(d.buf) {
		d.tail = 0
	}
	d.count++
	d.atomicCount.Store(int32(d.count))
	d.mu.Unlock()
	return true
}

func (d *wsLocalDeque) popBack() (*wsTask, bool) {
	if d.atomicCount.Load() == 0 {
		return nil, false
	}
	d.mu.Lock()
	if d.count == 0 {
		d.mu.Unlock()
		return nil, false
	}
	if d.tail == 0 {
		d.tail = len(d.buf) - 1
	} else {
		d.tail--
	}
	t := d.buf[d.tail]
	d.buf[d.tail] = nil
	d.count--
	d.atomicCount.Store(int32(d.count))
	d.mu.Unlock()
	return t, true
}

func (d *wsLocalDeque) stealFront() (*wsTask, bool) {
	if d.atomicCount.Load() == 0 {
		return nil, false
	}
	d.mu.Lock()
	if d.count == 0 {
		d.mu.Unlock()
		return nil, false
	}
	t := d.buf[d.head]
	d.buf[d.head] = nil
	d.head++
	if d.head == len(d.buf) {
		d.head = 0
	}
	d.count--
	d.atomicCount.Store(int32(d.count))
	d.mu.Unlock()
	return t, true
}

type wsWorkerCtxKey struct{}

type wsWorkerCtx struct {
	context.Context
	pool     *WorkStealingPool
	workerID int
}

func (w *wsWorkerCtx) Value(key any) any {
	if key == (wsWorkerCtxKey{}) {
		return w
	}
	return w.Context.Value(key)
}

const (
	wsStateUnstarted uint32 = 0
	wsStateRunning   uint32 = 1
	wsStateClosed    uint32 = 2
)

// WorkStealingPool executes tasks across N worker goroutines, each owning a cache-local
// LIFO deque while idle peers steal from the FIFO head of busy siblings.
type WorkStealingPool struct {
	cfg          WorkStealingConfig
	deques       []*wsLocalDeque
	workerBgCtxs []wsWorkerCtx
	globalQ      chan *wsTask
	wakeCh       chan struct{}
	stopCh       chan struct{}

	mu      sync.Mutex
	started bool
	closed  bool
	state   atomic.Uint32
	wg      sync.WaitGroup

	idleWorkers atomic.Int32
	rrCursor    atomic.Uint64
	submitted   atomic.Uint64
	completed   atomic.Uint64
	localPops   atomic.Uint64
	peerSteals  atomic.Uint64
	globalPops  atomic.Uint64
	rejected    atomic.Uint64
	panics      atomic.Uint64
}

// NewWorkStealingPool validates cfg and allocates a WorkStealingPool without starting any goroutines.
func NewWorkStealingPool(cfg WorkStealingConfig) (*WorkStealingPool, error) {
	if cfg.Name == "" {
		cfg.Name = "work-stealing-pool"
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.LocalDequeSize <= 0 {
		cfg.LocalDequeSize = 64
	}
	if cfg.MaxGlobalQueue <= 0 {
		cfg.MaxGlobalQueue = 512
	}
	deques := make([]*wsLocalDeque, cfg.Workers)
	for i := range deques {
		deques[i] = newWSLocalDeque(cfg.LocalDequeSize)
	}
	p := &WorkStealingPool{
		cfg:          cfg,
		deques:       deques,
		workerBgCtxs: make([]wsWorkerCtx, cfg.Workers),
		globalQ:      make(chan *wsTask, cfg.MaxGlobalQueue),
		wakeCh:       make(chan struct{}, cfg.Workers),
		stopCh:       make(chan struct{}),
	}
	bg := context.Background()
	for i := 0; i < cfg.Workers; i++ {
		p.workerBgCtxs[i] = wsWorkerCtx{
			Context:  bg,
			pool:     p,
			workerID: i,
		}
	}
	return p, nil
}

// Start launches the pool's worker goroutines. Calling Start more than once is a no-op.
func (p *WorkStealingPool) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrExecutorClosed
	}
	if p.started {
		return nil
	}
	p.started = true
	p.state.Store(wsStateRunning)
	for i := 0; i < p.cfg.Workers; i++ {
		p.wg.Add(1)
		go p.workerLoop(i)
	}
	return nil
}

func (p *WorkStealingPool) signalWake() {
	if len(p.wakeCh) >= cap(p.wakeCh) {
		return
	}
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

func (p *WorkStealingPool) workerLoop(workerID int) {
	defer p.wg.Done()
	myDeque := p.deques[workerID]
	n := len(p.deques)
	stealSeed := uint64(workerID+1) * 0x9e3779b97f4a7c15

	for {
		// 1. Pop LIFO from own local deque (hottest cache line)
		if t, ok := myDeque.popBack(); ok {
			p.localPops.Add(1)
			p.runTask(workerID, t)
			continue
		}

		// 2. Fair check of global injection queue
		if len(p.globalQ) > 0 {
			select {
			case t := <-p.globalQ:
				p.globalPops.Add(1)
				p.runTask(workerID, t)
				continue
			default:
			}
		}

		// 3. Steal FIFO from peer worker deques
		stole := false
		stealSeed ^= stealSeed >> 12
		stealSeed ^= stealSeed << 25
		stealSeed ^= stealSeed >> 27
		start := int((stealSeed * 0x2545F4914F6CDD1D) % uint64(n))
		for off := 0; off < n; off++ {
			victim := start + off
			if victim >= n {
				victim -= n
			}
			if victim == workerID {
				continue
			}
			if t, ok := p.deques[victim].stealFront(); ok {
				p.peerSteals.Add(1)
				stole = true
				p.runTask(workerID, t)
				break
			}
		}
		if stole {
			continue
		}

		// Register as idle BEFORE final re-check so signalWake() never misses a parking worker.
		p.idleWorkers.Add(1)
		if t, ok := myDeque.popBack(); ok {
			p.idleWorkers.Add(-1)
			p.localPops.Add(1)
			p.runTask(workerID, t)
			continue
		}

		// 4. Park until signaled, global task arrives, or shutdown
		select {
		case t := <-p.globalQ:
			p.idleWorkers.Add(-1)
			p.globalPops.Add(1)
			p.runTask(workerID, t)
		case <-p.wakeCh:
			p.idleWorkers.Add(-1)
		case <-p.stopCh:
			p.idleWorkers.Add(-1)
			// Drain remaining local and global tasks before exiting
			p.drainRemaining(workerID)
			return
		}
	}
}

func (p *WorkStealingPool) drainRemaining(workerID int) {
	for {
		if t, ok := p.deques[workerID].popBack(); ok {
			p.localPops.Add(1)
			p.runTask(workerID, t)
			continue
		}
		select {
		case t := <-p.globalQ:
			p.globalPops.Add(1)
			p.runTask(workerID, t)
			continue
		default:
		}
		stole := false
		for i, dq := range p.deques {
			if i == workerID {
				continue
			}
			if t, ok := dq.stealFront(); ok {
				p.peerSteals.Add(1)
				stole = true
				p.runTask(workerID, t)
				break
			}
		}
		if !stole {
			return
		}
	}
}

func callWSTaskSafely(fn func(context.Context) error, ctx context.Context, poolName string) (err error, panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			err = newPanicError(poolName, r)
		}
	}()
	return fn(ctx), false
}

func (p *WorkStealingPool) runTask(workerID int, t *wsTask) {
	tCtx := t.ctx
	tFn := t.fn
	if err := tCtx.Err(); err != nil {
		t.ctx = nil
		t.fn = nil
		p.completed.Add(1)
		t.done <- err
		return
	}
	var childCtx context.Context
	if tCtx == context.Background() {
		childCtx = &p.workerBgCtxs[workerID]
	} else {
		childCtx = &wsWorkerCtx{Context: tCtx, pool: p, workerID: workerID}
	}
	err, panicked := callWSTaskSafely(tFn, childCtx, p.cfg.Name)
	if panicked {
		p.panics.Add(1)
	}
	t.ctx = nil
	t.fn = nil
	p.completed.Add(1)
	t.done <- err
}

// Submit schedules fn on the WorkStealingPool and waits for its result or ctx cancellation.
// If called from inside an active worker of this same pool, the sub-task is pushed directly
// onto that worker's local deque (and if full, executed inline to guarantee zero nested deadlock!).
func (p *WorkStealingPool) Submit(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return fmt.Errorf("%w: nil task callback", ErrInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if p.state.Load() != wsStateRunning {
		p.rejected.Add(1)
		return ErrExecutorClosed
	}

	if ctx != context.Background() {
		if ref, ok := ctx.Value(wsWorkerCtxKey{}).(*wsWorkerCtx); ok && ref.pool == p {
			t := acquireWSTask(ctx, fn)
			if p.deques[ref.workerID].pushBack(t) {
				p.submitted.Add(1)
				p.signalWake()
				// Help execute work while waiting so nested fork-join trees never deadlock!
				for {
					select {
					case err := <-t.done:
						wsTaskPool.Put(t)
						return err
					case <-ctx.Done():
						return ctx.Err()
					default:
						if sub, popped := p.deques[ref.workerID].popBack(); popped {
							p.localPops.Add(1)
							p.runTask(ref.workerID, sub)
						} else {
							select {
							case err := <-t.done:
								wsTaskPool.Put(t)
								return err
							case <-ctx.Done():
								return ctx.Err()
							}
						}
					}
				}
			}
			// Local deque full inside nested call: run inline with panic guard to prevent deadlock.
			p.submitted.Add(1)
			p.runTask(ref.workerID, t)
			err := <-t.done
			wsTaskPool.Put(t)
			return err
		}
	}

	t := acquireWSTask(ctx, fn)

	// External caller: try fast round-robin worker deque first, else bounded global queue.
	idx := int((p.rrCursor.Add(1) - 1) % uint64(len(p.deques)))
	if p.deques[idx].pushBack(t) {
		p.submitted.Add(1)
		p.signalWake()
	} else {
		select {
		case p.globalQ <- t:
			p.submitted.Add(1)
			p.signalWake()
		default:
			t.ctx = nil
			t.fn = nil
			wsTaskPool.Put(t)
			p.rejected.Add(1)
			return &OverloadError{
				Component: p.cfg.Name,
				Cause:     ErrQueueFull,
				Queued:    int64(len(p.globalQ)),
				Capacity:  int64(p.cfg.MaxGlobalQueue),
			}
		}
	}

	if ctx.Done() == nil {
		err := <-t.done
		wsTaskPool.Put(t)
		return err
	}

	select {
	case err := <-t.done:
		wsTaskPool.Put(t)
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SubmitWorkStealingValue submits a typed callback returning (T, error) onto pool.
func SubmitWorkStealingValue[T any](ctx context.Context, pool *WorkStealingPool, fn func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if pool == nil {
		return zero, fmt.Errorf("%w: nil WorkStealingPool", ErrInvalidConfig)
	}
	var out T
	err := pool.Submit(ctx, func(taskCtx context.Context) error {
		v, callErr := fn(taskCtx)
		if callErr == nil {
			out = v
		}
		return callErr
	})
	if err != nil {
		return zero, err
	}
	return out, nil
}

// Shutdown stops accepting new work and waits for active/queued tasks until ctx expires.
func (p *WorkStealingPool) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.state.Store(wsStateClosed)
		close(p.stopCh)
	}
	started := p.started
	p.mu.Unlock()
	if !started {
		return nil
	}

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %v", ErrShutdownTimeout, ctx.Err())
	}
}

// Snapshot returns point-in-time operational telemetry for the WorkStealingPool.
func (p *WorkStealingPool) Snapshot() WorkStealingSnapshot {
	running := p.state.Load() == wsStateRunning
	return WorkStealingSnapshot{
		Name:        p.cfg.Name,
		Workers:     p.cfg.Workers,
		Running:     running,
		Submitted:   p.submitted.Load(),
		Completed:   p.completed.Load(),
		LocalPops:   p.localPops.Load(),
		PeerSteals:  p.peerSteals.Load(),
		GlobalPops:  p.globalPops.Load(),
		Rejected:    p.rejected.Load(),
		Panics:      p.panics.Load(),
		GlobalDepth: len(p.globalQ),
	}
}

// ============================================================================
// 2. Priority-Aging Anti-Starvation Scheduler (AgingPriorityQueue[T])
// ============================================================================

// TaskPriority defines base scheduling priority bands before dynamic wait-time aging.
type TaskPriority int

const (
	PriorityLow      TaskPriority = 0
	PriorityNormal   TaskPriority = 1
	PriorityHigh     TaskPriority = 2
	PriorityCritical TaskPriority = 3
)

// AgingPriorityConfig configures an AgingPriorityQueue[T].
type AgingPriorityConfig struct {
	// MaxItems bounds queue capacity (defaults to 1024 when <= 0).
	MaxItems int
	// AgingBoostWindow specifies how long an item waits to gain +1 effective priority band
	// (defaults to 25ms when <= 0).
	AgingBoostWindow time.Duration
	// Now optionally overrides wall-clock time for deterministic unit testing.
	Now func() time.Time
}

type agingEntry[T any] struct {
	item       T
	basePrio   TaskPriority
	enqueuedAt time.Time
	seq        uint64
}

// AgingPriorityQueue orders items by effectivePriority = basePriority + floor(wait / AgingBoostWindow)
// (tie-breaking by FIFO sequence), preventing low-priority starvation under continuous high-priority load.
type AgingPriorityQueue[T any] struct {
	mu      sync.Mutex
	cfg     AgingPriorityConfig
	nowFn   func() time.Time
	seqGen  uint64
	entries []agingEntry[T]
}

// NewAgingPriorityQueue constructs a bounded anti-starvation priority queue.
func NewAgingPriorityQueue[T any](cfg AgingPriorityConfig) *AgingPriorityQueue[T] {
	if cfg.MaxItems <= 0 {
		cfg.MaxItems = 1024
	}
	if cfg.AgingBoostWindow <= 0 {
		cfg.AgingBoostWindow = 25 * time.Millisecond
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &AgingPriorityQueue[T]{
		cfg:     cfg,
		nowFn:   nowFn,
		entries: make([]agingEntry[T], 0, min(cfg.MaxItems, 64)),
	}
}

// Push inserts item with basePrio, returning false if MaxItems is reached.
func (q *AgingPriorityQueue[T]) Push(item T, basePrio TaskPriority) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.entries) >= q.cfg.MaxItems {
		return false
	}
	q.seqGen++
	q.entries = append(q.entries, agingEntry[T]{
		item:       item,
		basePrio:   basePrio,
		enqueuedAt: q.nowFn(),
		seq:        q.seqGen,
	})
	return true
}

func (q *AgingPriorityQueue[T]) effectiveScoreLocked(e agingEntry[T], now time.Time) int64 {
	waited := now.Sub(e.enqueuedAt)
	if waited < 0 {
		waited = 0
	}
	boost := int64(waited / q.cfg.AgingBoostWindow)
	return int64(e.basePrio) + boost
}

// Pop removes and returns the item with highest aged effective priority (and its effective priority).
func (q *AgingPriorityQueue[T]) Pop() (item T, effectivePriority TaskPriority, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.entries) == 0 {
		return item, 0, false
	}
	now := q.nowFn()
	bestIdx := 0
	bestScore := q.effectiveScoreLocked(q.entries[0], now)
	bestSeq := q.entries[0].seq

	for i := 1; i < len(q.entries); i++ {
		sc := q.effectiveScoreLocked(q.entries[i], now)
		if sc > bestScore || (sc == bestScore && q.entries[i].seq < bestSeq) {
			bestIdx = i
			bestScore = sc
			bestSeq = q.entries[i].seq
		}
	}

	chosen := q.entries[bestIdx]
	var zero T
	copy(q.entries[bestIdx:], q.entries[bestIdx+1:])
	q.entries[len(q.entries)-1] = agingEntry[T]{item: zero}
	q.entries = q.entries[:len(q.entries)-1]
	return chosen.item, TaskPriority(bestScore), true
}

// Len returns the number of items currently queued.
func (q *AgingPriorityQueue[T]) Len() int {
	q.mu.Lock()
	n := len(q.entries)
	q.mu.Unlock()
	return n
}

// ============================================================================
// 3. Lexically Scoped Structured Concurrency Nursery (RunNursery)
// ============================================================================

// NurseryConfig configures a structured concurrency Nursery.
type NurseryConfig struct {
	// Name labels the nursery for panic diagnostics.
	Name string
	// MaxConcurrency optionally limits simultaneously executing child goroutines (0 = unlimited).
	MaxConcurrency int
	// CollectAllErrors disables fail-fast sibling cancellation when true, aggregating all child errors.
	CollectAllErrors bool
}

// Nursery is a lexically scoped structured concurrency handle passed to RunNursery.
// RunNursery guarantees that NO child goroutine outlives the RunNursery scope.
type Nursery struct {
	cfg      NurseryConfig
	childCtx context.Context
	cancel   context.CancelFunc
	sem      chan struct{}

	wg     sync.WaitGroup
	mu     sync.Mutex
	closed bool
	errs   []error
}

// Go spawns fn inside the Nursery, enforcing MaxConcurrency, panic-to-*PanicError recovery,
// and fail-fast sibling cancellation (unless CollectAllErrors is true).
func (n *Nursery) Go(fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		n.recordErr(ErrGroupClosed)
		return
	}
	n.wg.Add(1)
	n.mu.Unlock()

	go func() {
		defer n.wg.Done()
		if n.sem != nil {
			select {
			case n.sem <- struct{}{}:
				defer func() { <-n.sem }()
			case <-n.childCtx.Done():
				n.recordErr(n.childCtx.Err())
				return
			}
		}

		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = newPanicError(n.cfg.Name, r)
				}
			}()
			err = fn(n.childCtx)
		}()
		if err != nil {
			n.recordErr(err)
		}
	}()
}

func (n *Nursery) recordErr(err error) {
	if err == nil {
		return
	}
	n.mu.Lock()
	n.errs = append(n.errs, err)
	failFast := !n.cfg.CollectAllErrors
	n.mu.Unlock()
	if failFast {
		n.cancel()
	}
}

// RunNursery executes body(n) and waits for 100% of child goroutines spawned via n.Go
// to terminate before returning, converting panics into *PanicError and cancelling
// siblings on body error or first child error (unless CollectAllErrors is true).
func RunNursery(ctx context.Context, cfg NurseryConfig, body func(n *Nursery) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if body == nil {
		return fmt.Errorf("%w: nil nursery body", ErrInvalidConfig)
	}
	if cfg.Name == "" {
		cfg.Name = "nursery"
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var sem chan struct{}
	if cfg.MaxConcurrency > 0 {
		sem = make(chan struct{}, cfg.MaxConcurrency)
	}
	n := &Nursery{
		cfg:      cfg,
		childCtx: childCtx,
		cancel:   cancel,
		sem:      sem,
	}

	var bodyErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				bodyErr = newPanicError(cfg.Name+":body", r)
			}
		}()
		bodyErr = body(n)
	}()

	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()

	if bodyErr != nil {
		n.recordErr(bodyErr)
		if cfg.CollectAllErrors {
			cancel()
		}
	}

	// Ironclad structured concurrency invariant: wait for ALL children before returning!
	n.wg.Wait()

	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.errs) == 0 {
		return nil
	}
	if !cfg.CollectAllErrors {
		return n.errs[0]
	}
	return errors.Join(n.errs...)
}
