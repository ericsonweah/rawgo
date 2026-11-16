package stm

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
)

// Version is the semantic version of the stm primitive module.
const Version = "v0.2.0"

var (
	// ErrInvariantViolated is returned when a registered AlwaysInvariant fails at commit time.
	ErrInvariantViolated = errors.New("stm: always invariant violated")
	// ErrEmptyRetryReadSet is returned when Retry() is invoked without reading any TVar.
	ErrEmptyRetryReadSet = errors.New("stm: retry requested with empty read-set")
	// ErrTChanClosed indicates a transactional send or empty receive on a closed TChan.
	ErrTChanClosed = errors.New("stm: transactional channel closed")
	// ErrNilTransactionOrInvariant indicates a nil callback was supplied.
	ErrNilTransactionOrInvariant = errors.New("stm: callback must not be nil")
)

var (
	globalInvID   atomic.Uint64
	invRegistryMu sync.RWMutex
)

type invariantRecord struct {
	id     uint64
	check  func(tx *Tx) error
	active atomic.Bool
	cores  map[uint64]*tvarCore
}

// Retry requests a conditional transactional retry: inside OrElse it falls through to the
// fallback branch; at the top level of Atomically / AtomicallyWithContext it parks the caller
// without busy-spinning on wait-channels attached ONLY to the TVars in tx's read-set.
func Retry(tx *Tx) error {
	if tx != nil {
		return tx.Retry()
	}
	return ErrRetry
}

// AlwaysInvariant registers a commit-time STM invariant (Harris et al. "Composable Memory Transactions").
// It immediately verifies check atomically on the current state, attaches the invariant to its watched
// TVars, and automatically rolls back any future transaction whose tentative commit state violates check.
func AlwaysInvariant(check func(tx *Tx) error) error {
	_, err := AlwaysInvariantScoped(check)
	return err
}

// AlwaysInvariantScoped registers an Always invariant and returns an idempotent unregister closure.
func AlwaysInvariantScoped(check func(tx *Tx) error) (func(), error) {
	if check == nil {
		return nil, ErrNilTransactionOrInvariant
	}

	var initialReads map[uint64]readEntry
	_, err := Atomically(func(tx *Tx) error {
		ro := &Tx{
			readStamp: tx.readStamp,
			reads:     tx.reads,
			writes:    tx.writes,
			readOnly:  true,
		}
		if err := check(ro); err != nil {
			return fmt.Errorf("%w: %w", ErrInvariantViolated, err)
		}
		if ro.mutatedInInvariant {
			return fmt.Errorf("%w: invariant must not write TVars", ErrInvariantViolated)
		}
		initialReads = make(map[uint64]readEntry, len(ro.reads))
		for k, r := range ro.reads {
			initialReads[k] = r
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	rec := &invariantRecord{
		id:    globalInvID.Add(1),
		check: check,
		cores: make(map[uint64]*tvarCore, len(initialReads)),
	}
	rec.active.Store(true)

	invRegistryMu.Lock()
	for id, r := range initialReads {
		attachInvariantLocked(rec, id, r.core)
	}
	invRegistryMu.Unlock()

	var unregOnce sync.Once
	unregister := func() {
		unregOnce.Do(func() {
			rec.active.Store(false)
			invRegistryMu.Lock()
			for _, core := range rec.cores {
				if core.invs != nil {
					if _, exists := core.invs[rec.id]; exists {
						delete(core.invs, rec.id)
						core.invCount.Add(-1)
					}
				}
			}
			clear(rec.cores)
			invRegistryMu.Unlock()
		})
	}
	return unregister, nil
}

func attachInvariantLocked(rec *invariantRecord, id uint64, core *tvarCore) {
	if _, already := rec.cores[id]; already {
		return
	}
	rec.cores[id] = core
	if core.invs == nil {
		core.invs = make(map[uint64]*invariantRecord, 2)
	}
	core.invs[rec.id] = rec
	core.invCount.Add(1)
}

func evaluateAlwaysInvariants(tx *Tx) error {
	if len(tx.writes) == 0 {
		return nil
	}

	// Fast path: check atomic counter on each written TVar before touching any lock.
	hasAny := false
	for _, w := range tx.writes {
		if w.core.invCount.Load() > 0 {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return nil
	}

	invRegistryMu.RLock()
	var candidates []*invariantRecord
	seen := make(map[uint64]bool, 4)
	for _, w := range tx.writes {
		if w.core.invCount.Load() == 0 {
			continue
		}
		for invID, rec := range w.core.invs {
			if !seen[invID] && rec.active.Load() {
				seen[invID] = true
				candidates = append(candidates, rec)
			}
		}
	}
	invRegistryMu.RUnlock()

	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].id < candidates[j].id })

	for _, rec := range candidates {
		if !rec.active.Load() {
			continue
		}
		invTx := &Tx{
			readStamp: tx.readStamp,
			reads:     make(map[uint64]readEntry, len(tx.reads)+4),
			writes:    tx.writes, // Read-only overlay sees tentative post-write values
			readOnly:  true,
		}
		for id, r := range tx.reads {
			invTx.reads[id] = r
		}

		err := rec.check(invTx)
		if invTx.mutatedInInvariant {
			return fmt.Errorf("%w: invariant attempted to mutate state", ErrInvariantViolated)
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvariantViolated, err)
		}

		// Merge invariant read-set into tx.reads so tryCommit validates against concurrent write-skew,
		// and attach any newly read TVar dependencies to rec.
		var newWatches []readEntry
		for id, r := range invTx.reads {
			if _, ok := tx.reads[id]; !ok {
				tx.reads[id] = r
			}
			newWatches = append(newWatches, r)
		}
		if len(newWatches) > 0 && rec.active.Load() {
			invRegistryMu.Lock()
			if rec.active.Load() {
				for _, r := range newWatches {
					attachInvariantLocked(rec, r.core.id, r.core)
				}
			}
			invRegistryMu.Unlock()
		}
	}
	return nil
}

// AtomicallyWithContext executes fn inside an optimistic TL2 transaction respecting ctx
// cancellation/deadlines, mid-transaction opacity validation, zero-spin conditional Retry()
// parking, and commit-time AlwaysInvariant enforcement.
func AtomicallyWithContext(ctx context.Context, fn func(tx *Tx) error) (int, error) {
	if fn == nil {
		return 0, ErrNilTransactionOrInvariant
	}
	if ctx == nil {
		ctx = context.Background()
	}

	attempts := 0
	for {
		if err := ctx.Err(); err != nil {
			return attempts, err
		}
		attempts++
		tx := newTx()

		err, opacityAborted := executeAttemptWithOpacity(tx, fn)
		if opacityAborted {
			runtime.Gosched()
			continue
		}

		if err != nil {
			if errors.Is(err, ErrRetry) {
				if len(tx.reads) == 0 {
					return attempts, ErrEmptyRetryReadSet
				}
				if parkErr := parkOnReadSet(ctx, tx); parkErr != nil {
					return attempts, parkErr
				}
				continue
			}
			// Non-retry user error or invariant failure: roll back all buffered writes.
			return attempts, err
		}

		if tryCommit(tx) {
			return attempts, nil
		}
		runtime.Gosched()
	}
}

func executeAttemptWithOpacity(tx *Tx, fn func(tx *Tx) error) (err error, opacityAborted bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(opacityAbort); ok {
				err = nil
				opacityAborted = true
				return
			}
			panic(r)
		}
	}()

	if runErr := fn(tx); runErr != nil {
		return runErr, false
	}
	if invErr := evaluateAlwaysInvariants(tx); invErr != nil {
		return invErr, false
	}
	return nil, false
}

func parkOnReadSet(ctx context.Context, tx *Tx) error {
	entries := make([]readEntry, 0, len(tx.reads))
	for _, r := range tx.reads {
		entries = append(entries, r)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].core.id < entries[j].core.id })

	sig := newRetrySignal()
	registered := make([]*tvarCore, 0, len(entries))

	for _, r := range entries {
		r.core.mu.Lock()
		if r.core.version != r.version {
			r.core.mu.Unlock()
			unregisterWaiter(sig, registered)
			return nil
		}
		if r.core.waiters == nil {
			r.core.waiters = make(map[*retrySignal]struct{}, 4)
		}
		r.core.waiters[sig] = struct{}{}
		r.core.mu.Unlock()
		registered = append(registered, r.core)
	}

	var waitErr error
	select {
	case <-sig.ch:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}

	unregisterWaiter(sig, registered)
	return waitErr
}

func unregisterWaiter(sig *retrySignal, cores []*tvarCore) {
	for _, c := range cores {
		c.mu.Lock()
		if c.waiters != nil {
			delete(c.waiters, sig)
		}
		c.mu.Unlock()
	}
}

// TChan is a bounded, composable lock-free transactional channel backed by TVars.
// Send retries (parks without spinning) when full; Recv retries when empty; multiple
// TChans compose atomically via OrElse to form transactional multi-channel select.
type TChan[T any] struct {
	capacity int
	slots    []*TVar[T]
	readPos  *TVar[uint64]
	writePos *TVar[uint64]
	closed   *TVar[bool]
}

// NewTChan constructs a bounded transactional channel with capacity >= 1.
func NewTChan[T any](capacity int) *TChan[T] {
	if capacity <= 0 {
		capacity = 1
	}
	var zero T
	slots := make([]*TVar[T], capacity)
	for i := 0; i < capacity; i++ {
		slots[i] = NewTVar(zero)
	}
	return &TChan[T]{
		capacity: capacity,
		slots:    slots,
		readPos:  NewTVar[uint64](0),
		writePos: NewTVar[uint64](0),
		closed:   NewTVar(false),
	}
}

// Cap returns the bounded slot capacity of the transactional channel.
func (c *TChan[T]) Cap() int {
	return c.capacity
}

// Len returns the current transactional queue depth of c within tx.
func (c *TChan[T]) Len(tx *Tx) int {
	r := c.readPos.Read(tx)
	w := c.writePos.Read(tx)
	if w <= r {
		return 0
	}
	return int(w - r)
}

// Send enqueues v into c within tx, calling Retry(tx) when full so the transaction parks
// on c.readPos until a consumer commits Recv (or falls through an enclosing OrElse).
func (c *TChan[T]) Send(tx *Tx, v T) error {
	if c.closed.Read(tx) {
		return ErrTChanClosed
	}
	r := c.readPos.Read(tx)
	w := c.writePos.Read(tx)
	if w-r >= uint64(c.capacity) {
		return Retry(tx)
	}
	idx := int(w % uint64(c.capacity))
	c.slots[idx].Write(tx, v)
	c.writePos.Write(tx, w+1)
	return nil
}

// TrySend attempts a non-blocking enqueue within tx, returning (false, nil) if full.
func (c *TChan[T]) TrySend(tx *Tx, v T) (bool, error) {
	if c.closed.Read(tx) {
		return false, ErrTChanClosed
	}
	r := c.readPos.Read(tx)
	w := c.writePos.Read(tx)
	if w-r >= uint64(c.capacity) {
		return false, nil
	}
	idx := int(w % uint64(c.capacity))
	c.slots[idx].Write(tx, v)
	c.writePos.Write(tx, w+1)
	return true, nil
}

// Recv dequeues the oldest item from c within tx, calling Retry(tx) when empty and open
// so the transaction parks on c.writePos (or falls through an enclosing OrElse).
func (c *TChan[T]) Recv(tx *Tx) (T, error) {
	var zero T
	r := c.readPos.Read(tx)
	w := c.writePos.Read(tx)
	if w == r {
		if c.closed.Read(tx) {
			return zero, ErrTChanClosed
		}
		return zero, Retry(tx)
	}
	idx := int(r % uint64(c.capacity))
	val := c.slots[idx].Read(tx)
	c.slots[idx].Write(tx, zero)
	c.readPos.Write(tx, r+1)
	return val, nil
}

// TryRecv attempts a non-blocking dequeue within tx, returning (zero, false, nil) if empty and open.
func (c *TChan[T]) TryRecv(tx *Tx) (T, bool, error) {
	var zero T
	r := c.readPos.Read(tx)
	w := c.writePos.Read(tx)
	if w == r {
		if c.closed.Read(tx) {
			return zero, false, ErrTChanClosed
		}
		return zero, false, nil
	}
	idx := int(r % uint64(c.capacity))
	val := c.slots[idx].Read(tx)
	c.slots[idx].Write(tx, zero)
	c.readPos.Write(tx, r+1)
	return val, true, nil
}

// Close marks c closed within tx, waking any parked receivers or senders on commit.
func (c *TChan[T]) Close(tx *Tx) {
	c.closed.Write(tx, true)
}

const tmapStripeCount = 64

type tmapEntry[K comparable, V any] struct {
	key K
	val V
}

// TMap is a 64-way striped, copy-on-write transactional hash map participating in
// Atomically / OrElse / Retry / AlwaysInvariant commits and rollbacks.
type TMap[K comparable, V any] struct {
	seed    maphash.Seed
	stripes [tmapStripeCount]*TVar[[]tmapEntry[K, V]]
}

// NewTMap allocates an empty 64-stripe transactional map.
func NewTMap[K comparable, V any]() *TMap[K, V] {
	m := &TMap[K, V]{
		seed: maphash.MakeSeed(),
	}
	for i := 0; i < tmapStripeCount; i++ {
		m.stripes[i] = NewTVar[[]tmapEntry[K, V]](nil)
	}
	return m
}

func (m *TMap[K, V]) stripeFor(key K) *TVar[[]tmapEntry[K, V]] {
	h := maphash.Comparable(m.seed, key)
	return m.stripes[h&(tmapStripeCount-1)]
}

// Get looks up key within tx with zero heap allocations, recording only the target stripe in tx's read-set.
func (m *TMap[K, V]) Get(tx *Tx, key K) (V, bool) {
	bucket := m.stripeFor(key).Read(tx)
	for i := range bucket {
		if bucket[i].key == key {
			return bucket[i].val, true
		}
	}
	var zero V
	return zero, false
}

// Put inserts or updates key -> val within tx using copy-on-write on the target stripe only.
func (m *TMap[K, V]) Put(tx *Tx, key K, val V) {
	st := m.stripeFor(key)
	bucket := st.Read(tx)
	for i := range bucket {
		if bucket[i].key == key {
			next := make([]tmapEntry[K, V], len(bucket))
			copy(next, bucket)
			next[i].val = val
			st.Write(tx, next)
			return
		}
	}
	next := make([]tmapEntry[K, V], len(bucket)+1)
	copy(next, bucket)
	next[len(bucket)] = tmapEntry[K, V]{key: key, val: val}
	st.Write(tx, next)
}

// Delete removes key within tx if present, returning true when an entry was removed.
func (m *TMap[K, V]) Delete(tx *Tx, key K) bool {
	st := m.stripeFor(key)
	bucket := st.Read(tx)
	for i := range bucket {
		if bucket[i].key == key {
			if len(bucket) == 1 {
				st.Write(tx, nil)
				return true
			}
			next := make([]tmapEntry[K, V], len(bucket)-1)
			copy(next[:i], bucket[:i])
			copy(next[i:], bucket[i+1:])
			st.Write(tx, next)
			return true
		}
	}
	return false
}

// Len returns a consistent TL2 snapshot count of entries across all stripes within tx.
func (m *TMap[K, V]) Len(tx *Tx) int {
	total := 0
	for i := 0; i < tmapStripeCount; i++ {
		total += len(m.stripes[i].Read(tx))
	}
	return total
}
