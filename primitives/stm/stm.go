package stm

import (
	"context"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
)

var (
	// ErrRetry signals that a transactional branch precondition is not yet satisfied.
	ErrRetry = errors.New("stm: transaction retry requested")
)

var globalVarID atomic.Uint64
var globalClock atomic.Uint64

// opacityAbort is an internal sentinel raised when a transaction encounters a TVar whose
// committed version exceeds tx.readStamp, preventing inconsistent mid-transaction zombie reads (TL2 Opacity).
type opacityAbort struct{}

type retrySignal struct {
	ch   chan struct{}
	once sync.Once
}

func newRetrySignal() *retrySignal {
	return &retrySignal{ch: make(chan struct{})}
}

func (s *retrySignal) notify() {
	s.once.Do(func() {
		close(s.ch)
	})
}

type tvarCore struct {
	id       uint64
	mu       sync.RWMutex
	version  uint64
	value    any
	waiters  map[*retrySignal]struct{}
	invCount atomic.Int32
	invs     map[uint64]*invariantRecord
}

// TVar is a typed transactional variable managed by Software Transactional Memory.
type TVar[T any] struct {
	core *tvarCore
}

// NewTVar allocates a new transactional variable initialized to initial.
// Freshly allocated TVars begin at version 0 so in-flight transactions can read newly
// constructed TVars without spurious TL2 opacity aborts until a commit mutates them.
func NewTVar[T any](initial T) *TVar[T] {
	id := globalVarID.Add(1)
	return &TVar[T]{
		core: &tvarCore{
			id:      id,
			version: 0,
			value:   initial,
		},
	}
}

// Read returns the transactional value of v within tx, recording its version in tx's read set
// and enforcing TL2 global version-clock opacity against zombie reads.
func (v *TVar[T]) Read(tx *Tx) T {
	if written, ok := tx.writes[v.core.id]; ok {
		return written.val.(T)
	}
	if prevRead, ok := tx.reads[v.core.id]; ok {
		return prevRead.val.(T)
	}
	v.core.mu.RLock()
	val := v.core.value
	ver := v.core.version
	v.core.mu.RUnlock()

	if ver > tx.readStamp {
		panic(opacityAbort{})
	}

	tx.reads[v.core.id] = readEntry{
		core:    v.core,
		version: ver,
		val:     val,
	}
	return val.(T)
}

// Write buffers a new value for v inside tx's write set. The change only becomes visible on commit.
func (v *TVar[T]) Write(tx *Tx, next T) {
	if tx.readOnly {
		tx.mutatedInInvariant = true
		return
	}
	if _, ok := tx.reads[v.core.id]; !ok {
		v.core.mu.RLock()
		ver := v.core.version
		val := v.core.value
		v.core.mu.RUnlock()
		if ver > tx.readStamp {
			panic(opacityAbort{})
		}
		tx.reads[v.core.id] = readEntry{
			core:    v.core,
			version: ver,
			val:     val,
		}
	}
	tx.writes[v.core.id] = writeEntry{
		core: v.core,
		val:  next,
	}
}

type readEntry struct {
	core    *tvarCore
	version uint64
	val     any
}

type writeEntry struct {
	core *tvarCore
	val  any
}

// Tx represents an in-flight STM transaction log with a TL2 global read-version stamp.
type Tx struct {
	readStamp          uint64
	reads              map[uint64]readEntry
	writes             map[uint64]writeEntry
	readOnly           bool
	mutatedInInvariant bool
}

func newTx() *Tx {
	return &Tx{
		readStamp: globalClock.Load(),
		reads:     make(map[uint64]readEntry, 8),
		writes:    make(map[uint64]writeEntry, 4),
	}
}

// Retry aborts the current branch (for OrElse) or parks the transaction until a read TVar changes.
func (tx *Tx) Retry() error {
	return ErrRetry
}

// OrElse executes primary on a speculative copy of tx; if primary returns ErrRetry,
// its writes are discarded, its read-set is preserved for conditional wakeup, and fallback is executed on tx.
func OrElse(tx *Tx, primary func(*Tx) error, fallback func(*Tx) error) error {
	spec := &Tx{
		readStamp: tx.readStamp,
		reads:     make(map[uint64]readEntry, len(tx.reads)+4),
		writes:    make(map[uint64]writeEntry, len(tx.writes)+4),
		readOnly:  tx.readOnly,
	}
	for k, r := range tx.reads {
		spec.reads[k] = r
	}
	for k, w := range tx.writes {
		spec.writes[k] = w
	}
	err := primary(spec)
	if spec.mutatedInInvariant {
		tx.mutatedInInvariant = true
	}
	if err == nil {
		tx.reads = spec.reads
		tx.writes = spec.writes
		return nil
	}
	if errors.Is(err, ErrRetry) {
		for k, r := range spec.reads {
			tx.reads[k] = r
		}
		return fallback(tx)
	}
	return err
}

// Atomically executes fn inside an optimistic TL2 MVCC transaction, automatically retrying
// on read-set/opacity conflicts, parking without busy-spinning on Retry(), verifying Always
// invariants, and committing all writes atomically in canonical lock order.
func Atomically(fn func(tx *Tx) error) (int, error) {
	return AtomicallyWithContext(context.Background(), fn)
}

func tryCommit(tx *Tx) bool {
	if len(tx.writes) == 0 {
		for _, r := range tx.reads {
			r.core.mu.RLock()
			curVer := r.core.version
			r.core.mu.RUnlock()
			if curVer != r.version {
				return false
			}
		}
		return true
	}

	// Collect all distinct TVar cores in canonical ascending ID order to prevent deadlocks
	allCores := make(map[uint64]*tvarCore, len(tx.reads)+len(tx.writes))
	for id, r := range tx.reads {
		allCores[id] = r.core
	}
	for id, w := range tx.writes {
		allCores[id] = w.core
	}
	ids := make([]uint64, 0, len(allCores))
	for id := range allCores {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		if _, isWrite := tx.writes[id]; isWrite {
			allCores[id].mu.Lock()
		} else {
			allCores[id].mu.RLock()
		}
	}

	valid := true
	for id, r := range tx.reads {
		if allCores[id].version != r.version {
			valid = false
			break
		}
	}

	var toWake []*retrySignal
	if valid {
		commitVer := globalClock.Add(1)
		for _, w := range tx.writes {
			w.core.value = w.val
			w.core.version = commitVer
			if len(w.core.waiters) > 0 {
				for sig := range w.core.waiters {
					toWake = append(toWake, sig)
				}
				clear(w.core.waiters)
			}
		}
	}

	for i := len(ids) - 1; i >= 0; i-- {
		id := ids[i]
		if _, isWrite := tx.writes[id]; isWrite {
			allCores[id].mu.Unlock()
		} else {
			allCores[id].mu.RUnlock()
		}
	}

	for _, sig := range toWake {
		sig.notify()
	}
	return valid
}
