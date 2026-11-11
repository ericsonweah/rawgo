package disruptor

import (
	"errors"
	"runtime"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidCapacity indicates the ring buffer capacity is not a positive power of two.
	ErrInvalidCapacity = errors.New("disruptor: capacity must be a positive power of two")
	// ErrBarrierAlerted indicates a SequenceBarrier was alerted to stop waiting consumers.
	ErrBarrierAlerted = errors.New("disruptor: sequence barrier alerted")
	// ErrInsufficientCapacity indicates a non-blocking claim failed because consumers are lagging.
	ErrInsufficientCapacity = errors.New("disruptor: ring buffer full (gating consumers lagging)")
)

// InitialCursorValue is the starting sequence value (-1) before any event is published.
const InitialCursorValue int64 = -1

// PaddedSequence is a 128-byte cache-line-padded 64-bit sequence counter.
// Padding on both sides prevents CPU L1/L2 cache-line false sharing when
// producer and consumer cores poll or update adjacent sequences concurrently.
type PaddedSequence struct {
	_lhsPad [56]byte
	value   atomic.Int64
	_rhsPad [64]byte
}

// NewPaddedSequence creates a cache-line-padded sequence initialized to initial.
func NewPaddedSequence(initial int64) *PaddedSequence {
	s := &PaddedSequence{}
	s.value.Store(initial)
	return s
}

// Get loads the sequence value atomically.
func (s *PaddedSequence) Get() int64 {
	return s.value.Load()
}

// Set stores v atomically.
func (s *PaddedSequence) Set(v int64) {
	s.value.Store(v)
}

// CompareAndSwap executes an atomic CAS on the sequence value.
func (s *PaddedSequence) CompareAndSwap(oldVal, newVal int64) bool {
	return s.value.CompareAndSwap(oldVal, newVal)
}

// Add atomically adds delta and returns the new value.
func (s *PaddedSequence) Add(delta int64) int64 {
	return s.value.Add(delta)
}

// MinSequence returns the minimum sequence across sequences, or defaultVal if empty.
func MinSequence(sequences []*PaddedSequence, defaultVal int64) int64 {
	if len(sequences) == 0 {
		return defaultVal
	}
	minVal := sequences[0].Get()
	for i := 1; i < len(sequences); i++ {
		if v := sequences[i].Get(); v < minVal {
			minVal = v
		}
	}
	return minVal
}

// WaitStrategy governs how a consumer waits for a target sequence to become available.
type WaitStrategy interface {
	WaitFor(target int64, cursor *PaddedSequence, dependents []*PaddedSequence, alerted *atomic.Bool) (int64, error)
}

// BusySpinWaitStrategy spins tightly for lowest-latency mechanical-sympathy pipelines.
type BusySpinWaitStrategy struct{}

// WaitFor spins until target sequence is available or the barrier is alerted.
func (BusySpinWaitStrategy) WaitFor(target int64, cursor *PaddedSequence, dependents []*PaddedSequence, alerted *atomic.Bool) (int64, error) {
	for {
		if alerted != nil && alerted.Load() {
			return InitialCursorValue, ErrBarrierAlerted
		}
		avail := cursor.Get()
		if len(dependents) > 0 {
			avail = MinSequence(dependents, avail)
		}
		if avail >= target {
			return avail, nil
		}
	}
}

// YieldingWaitStrategy spins briefly and then yields the OS thread via runtime.Gosched().
type YieldingWaitStrategy struct {
	SpinTries int
}

// WaitFor spins up to SpinTries times before calling runtime.Gosched().
func (w YieldingWaitStrategy) WaitFor(target int64, cursor *PaddedSequence, dependents []*PaddedSequence, alerted *atomic.Bool) (int64, error) {
	spins := w.SpinTries
	if spins <= 0 {
		spins = 100
	}
	counter := spins
	for {
		if alerted != nil && alerted.Load() {
			return InitialCursorValue, ErrBarrierAlerted
		}
		avail := cursor.Get()
		if len(dependents) > 0 {
			avail = MinSequence(dependents, avail)
		}
		if avail >= target {
			return avail, nil
		}
		if counter > 0 {
			counter--
		} else {
			runtime.Gosched()
		}
	}
}

// SleepingWaitStrategy spins, yields, and then sleeps briefly to conserve CPU during idle periods.
type SleepingWaitStrategy struct {
	SleepDuration time.Duration
}

// WaitFor spins, yields, and sleeps until target is available.
func (w SleepingWaitStrategy) WaitFor(target int64, cursor *PaddedSequence, dependents []*PaddedSequence, alerted *atomic.Bool) (int64, error) {
	dur := w.SleepDuration
	if dur <= 0 {
		dur = 50 * time.Microsecond
	}
	counter := 200
	for {
		if alerted != nil && alerted.Load() {
			return InitialCursorValue, ErrBarrierAlerted
		}
		avail := cursor.Get()
		if len(dependents) > 0 {
			avail = MinSequence(dependents, avail)
		}
		if avail >= target {
			return avail, nil
		}
		if counter > 100 {
			counter--
		} else if counter > 0 {
			counter--
			runtime.Gosched()
		} else {
			time.Sleep(dur)
		}
	}
}

// ProducerMode selects single-producer wait-free sequencing or multi-producer CAS sequencing.
type ProducerMode int

const (
	ProducerSingle ProducerMode = iota
	ProducerMulti
)

// SequenceBarrier coordinates consumer progress against the ring buffer cursor and upstream consumers.
type SequenceBarrier struct {
	rb         interface{ IsPublished(seq int64) bool; HighestPublishedSequence(lo, avail int64) int64 }
	cursor     *PaddedSequence
	dependents []*PaddedSequence
	strategy   WaitStrategy
	alerted    atomic.Bool
}

// WaitFor waits until target sequence is published and returns the highest contiguous available sequence >= target.
func (b *SequenceBarrier) WaitFor(target int64) (int64, error) {
	avail, err := b.strategy.WaitFor(target, b.cursor, b.dependents, &b.alerted)
	if err != nil {
		return InitialCursorValue, err
	}
	if len(b.dependents) == 0 && b.rb != nil {
		return b.rb.HighestPublishedSequence(target, avail), nil
	}
	return avail, nil
}

// Alert notifies waiting consumers to abort and check shutdown state.
func (b *SequenceBarrier) Alert() {
	b.alerted.Store(true)
}

// ClearAlert resets the barrier alert state.
func (b *SequenceBarrier) ClearAlert() {
	b.alerted.Store(false)
}

// IsAlerted reports whether the barrier has been alerted.
func (b *SequenceBarrier) IsAlerted() bool {
	return b.alerted.Load()
}

// RingBuffer is a pre-allocated, power-of-two LMAX Disruptor ring buffer with zero heap allocation on publish/consume.
type RingBuffer[T any] struct {
	entries         []T
	published       []atomic.Int32
	capacity        int64
	indexMask       int64
	indexShift      uint
	mode            ProducerMode
	strategy        WaitStrategy
	cursor          *PaddedSequence
	next            *PaddedSequence
	cachedGate      *PaddedSequence
	gatingSequences []*PaddedSequence
}

// NewRingBuffer allocates a pre-populated RingBuffer of capacity (must be a power of 2).
func NewRingBuffer[T any](capacity int64, mode ProducerMode, strategy WaitStrategy) (*RingBuffer[T], error) {
	if capacity <= 0 || (capacity&(capacity-1)) != 0 {
		return nil, ErrInvalidCapacity
	}
	if strategy == nil {
		strategy = YieldingWaitStrategy{SpinTries: 100}
	}
	var shift uint
	for tmp := capacity; tmp > 1; tmp >>= 1 {
		shift++
	}
	published := make([]atomic.Int32, capacity)
	for i := range published {
		published[i].Store(-1)
	}
	return &RingBuffer[T]{
		entries:    make([]T, capacity),
		published:  published,
		capacity:   capacity,
		indexMask:  capacity - 1,
		indexShift: shift,
		mode:       mode,
		strategy:   strategy,
		cursor:     NewPaddedSequence(InitialCursorValue),
		next:       NewPaddedSequence(InitialCursorValue),
		cachedGate: NewPaddedSequence(InitialCursorValue),
	}, nil
}

// Capacity returns the total number of slots in the ring buffer.
func (rb *RingBuffer[T]) Capacity() int64 {
	return rb.capacity
}

// Cursor returns the current published cursor sequence.
func (rb *RingBuffer[T]) Cursor() int64 {
	return rb.cursor.Get()
}

// CursorSequence returns the underlying PaddedSequence for the producer cursor.
func (rb *RingBuffer[T]) CursorSequence() *PaddedSequence {
	return rb.cursor
}

// AddGatingSequence registers a consumer sequence that prevents the producer from wrapping and overwriting unconsumed entries.
func (rb *RingBuffer[T]) AddGatingSequence(seq *PaddedSequence) {
	if seq != nil {
		rb.gatingSequences = append(rb.gatingSequences, seq)
	}
}

// NewBarrier constructs a SequenceBarrier tracking the ring buffer cursor and optional upstream dependent sequences.
func (rb *RingBuffer[T]) NewBarrier(dependents ...*PaddedSequence) *SequenceBarrier {
	return &SequenceBarrier{
		rb:         rb,
		cursor:     rb.cursor,
		dependents: dependents,
		strategy:   rb.strategy,
	}
}

// Get returns a direct pointer to the pre-allocated slot for sequence seq (zero allocation).
func (rb *RingBuffer[T]) Get(seq int64) *T {
	return &rb.entries[seq&rb.indexMask]
}

// RemainingCapacity returns the number of free slots before gating consumers block the producer.
func (rb *RingBuffer[T]) RemainingCapacity() int64 {
	consumed := MinSequence(rb.gatingSequences, rb.cursor.Get())
	produced := rb.next.Get()
	return rb.capacity - (produced - consumed)
}

// ClaimNext claims the next single slot sequence for writing.
func (rb *RingBuffer[T]) ClaimNext() int64 {
	lo, hi := rb.ClaimBatch(1)
	_ = lo
	return hi
}

// TryClaimNext attempts to claim 1 slot without blocking; returns ErrInsufficientCapacity if full.
func (rb *RingBuffer[T]) TryClaimNext() (int64, error) {
	if rb.mode == ProducerSingle {
		nextVal := rb.next.Get() + 1
		wrapPoint := nextVal - rb.capacity
		cached := rb.cachedGate.Get()
		if wrapPoint > cached {
			minSeq := MinSequence(rb.gatingSequences, nextVal)
			rb.cachedGate.Set(minSeq)
			if wrapPoint > minSeq {
				return InitialCursorValue, ErrInsufficientCapacity
			}
		}
		rb.next.Set(nextVal)
		return nextVal, nil
	}
	for {
		current := rb.next.Get()
		nextVal := current + 1
		wrapPoint := nextVal - rb.capacity
		cached := rb.cachedGate.Get()
		if wrapPoint > cached || cached > current {
			minSeq := MinSequence(rb.gatingSequences, current)
			if wrapPoint > minSeq {
				return InitialCursorValue, ErrInsufficientCapacity
			}
			rb.cachedGate.Set(minSeq)
		}
		if rb.next.CompareAndSwap(current, nextVal) {
			return nextVal, nil
		}
	}
}

// ClaimBatch claims n contiguous sequences [lo..hi] for batch publishing.
func (rb *RingBuffer[T]) ClaimBatch(n int) (lo, hi int64) {
	if n <= 0 {
		n = 1
	}
	if rb.mode == ProducerSingle {
		nextVal := rb.next.Get()
		nextHigh := nextVal + int64(n)
		wrapPoint := nextHigh - rb.capacity
		cached := rb.cachedGate.Get()
		if wrapPoint > cached || cached > nextVal {
			for {
				minSeq := MinSequence(rb.gatingSequences, nextVal)
				if wrapPoint <= minSeq {
					rb.cachedGate.Set(minSeq)
					break
				}
				runtime.Gosched()
			}
		}
		rb.next.Set(nextHigh)
		return nextVal + 1, nextHigh
	}

	for {
		current := rb.next.Get()
		nextHigh := current + int64(n)
		wrapPoint := nextHigh - rb.capacity
		cached := rb.cachedGate.Get()
		if wrapPoint > cached || cached > current {
			minSeq := MinSequence(rb.gatingSequences, current)
			if wrapPoint > minSeq {
				runtime.Gosched()
				continue
			}
			rb.cachedGate.Set(minSeq)
		}
		if rb.next.CompareAndSwap(current, nextHigh) {
			return current + 1, nextHigh
		}
	}
}

// Publish makes sequence seq visible to downstream consumers.
func (rb *RingBuffer[T]) Publish(seq int64) {
	if rb.mode == ProducerSingle {
		rb.cursor.Set(seq)
		return
	}
	rb.setAvailable(seq)
	for {
		cur := rb.cursor.Get()
		if seq <= cur {
			break
		}
		if rb.cursor.CompareAndSwap(cur, seq) {
			break
		}
	}
}

// PublishBatch makes the contiguous sequence range [lo..hi] visible to downstream consumers.
func (rb *RingBuffer[T]) PublishBatch(lo, hi int64) {
	if rb.mode == ProducerSingle {
		rb.cursor.Set(hi)
		return
	}
	for s := lo; s <= hi; s++ {
		rb.setAvailable(s)
	}
	for {
		cur := rb.cursor.Get()
		if hi <= cur {
			break
		}
		if rb.cursor.CompareAndSwap(cur, hi) {
			break
		}
	}
}

func (rb *RingBuffer[T]) setAvailable(seq int64) {
	idx := seq & rb.indexMask
	flag := int32(seq >> rb.indexShift)
	rb.published[idx].Store(flag)
}

// IsPublished reports whether sequence seq has been published.
func (rb *RingBuffer[T]) IsPublished(seq int64) bool {
	if rb.mode == ProducerSingle {
		return rb.cursor.Get() >= seq
	}
	idx := seq & rb.indexMask
	flag := int32(seq >> rb.indexShift)
	return rb.published[idx].Load() == flag
}

// HighestPublishedSequence returns the highest contiguous published sequence in [lo..avail].
func (rb *RingBuffer[T]) HighestPublishedSequence(lo, avail int64) int64 {
	if rb.mode == ProducerSingle {
		return avail
	}
	for s := lo; s <= avail; s++ {
		if !rb.IsPublished(s) {
			return s - 1
		}
	}
	return avail
}
