package disruptor

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
)

// Version is the semantic version of the disruptor primitive module.
const Version = "v0.2.0"

var (
	// ErrNilRingBuffer indicates a nil RingBuffer was supplied to a pipeline or work pool.
	ErrNilRingBuffer = errors.New("disruptor: nil ring buffer")
	// ErrInvalidWorkerCount indicates a WorkPool was configured with fewer than 1 worker.
	ErrInvalidWorkerCount = errors.New("disruptor: worker count must be >= 1")
	// ErrNilHandler indicates a required consumer or work handler callback is nil.
	ErrNilHandler = errors.New("disruptor: handler callback must not be nil")
)

// BatchEventHandler processes an in-place RingBuffer slot at sequence.
// endOfBatch is true on the final item of a contiguous batch drained from the SequenceBarrier,
// allowing amortised I/O flushes (e.g., fsync in Stage 1A journal or socket flush in Stage 1B replication).
type BatchEventHandler[T any] func(event *T, sequence int64, endOfBatch bool)

// WorkHandler processes a single claimed sequence in a competing-consumer WorkPool.
type WorkHandler[T any] func(event *T, sequence int64)

// PublishBatch claims len(batch) contiguous sequences in a single operation, writes all elements
// in-place into pre-allocated RingBuffer slots with zero heap allocations, and publishes [lo..hi].
// If batch is empty, it returns (InitialCursorValue, InitialCursorValue) without mutating the ring.
func PublishBatch[T any](rb *RingBuffer[T], batch []T) (lo, hi int64) {
	n := len(batch)
	if n == 0 {
		return InitialCursorValue, InitialCursorValue
	}
	lo, hi = rb.ClaimBatch(n)
	for i := 0; i < n; i++ {
		*rb.Get(lo + int64(i)) = batch[i]
	}
	rb.PublishBatch(lo, hi)
	return lo, hi
}

// PublishBatchFunc claims count contiguous sequences in one step, invokes writer for each pre-allocated
// slot pointer with zero heap allocations, and publishes [lo..hi].
func PublishBatchFunc[T any](rb *RingBuffer[T], count int, writer func(slot *T, index int, sequence int64)) (lo, hi int64) {
	if count <= 0 || writer == nil {
		return InitialCursorValue, InitialCursorValue
	}
	lo, hi = rb.ClaimBatch(count)
	for i := 0; i < count; i++ {
		seq := lo + int64(i)
		writer(rb.Get(seq), i, seq)
	}
	rb.PublishBatch(lo, hi)
	return lo, hi
}

// DiamondPipeline orchestrates the classic LMAX mechanical-sympathy Diamond dependency topology:
//   - Stage 1A (JournalConsumer) and Stage 1B (ReplicationConsumer) execute concurrently in parallel
//     directly off the RingBuffer producer cursor.
//   - Stage 2 (BusinessLogicConsumer) waits on a composite SequenceBarrier gating on BOTH Stage 1A
//     and Stage 1B cursors so business state transitions never execute until journaling and replication
//     have both completed for sequence S.
type DiamondPipeline[T any] struct {
	rb *RingBuffer[T]

	journalHandler     BatchEventHandler[T]
	replicationHandler BatchEventHandler[T]
	businessHandler    BatchEventHandler[T]

	journalSeq     *PaddedSequence
	replicationSeq *PaddedSequence
	businessSeq    *PaddedSequence

	journalBarrier     *SequenceBarrier
	replicationBarrier *SequenceBarrier
	businessBarrier    *SequenceBarrier

	running  atomic.Bool
	stopping atomic.Bool
	wg       sync.WaitGroup
}

// NewDiamondPipeline constructs a pre-allocated RingBuffer and wires Stage 1A (journalConsumer),
// Stage 1B (replicationConsumer), and Stage 2 (businessLogicConsumer) in a Diamond dependency graph.
func NewDiamondPipeline[T any](
	capacity int64,
	mode ProducerMode,
	strategy WaitStrategy,
	journalConsumer BatchEventHandler[T],
	replicationConsumer BatchEventHandler[T],
	businessLogicConsumer BatchEventHandler[T],
) (*DiamondPipeline[T], error) {
	if journalConsumer == nil || replicationConsumer == nil || businessLogicConsumer == nil {
		return nil, ErrNilHandler
	}
	rb, err := NewRingBuffer[T](capacity, mode, strategy)
	if err != nil {
		return nil, err
	}

	journalSeq := NewPaddedSequence(InitialCursorValue)
	replicationSeq := NewPaddedSequence(InitialCursorValue)
	businessSeq := NewPaddedSequence(InitialCursorValue)

	// Gate ring wrap-around on all stages (businessSeq trails min(journalSeq, replicationSeq)).
	rb.AddGatingSequence(journalSeq)
	rb.AddGatingSequence(replicationSeq)
	rb.AddGatingSequence(businessSeq)

	return &DiamondPipeline[T]{
		rb:                 rb,
		journalHandler:     journalConsumer,
		replicationHandler: replicationConsumer,
		businessHandler:    businessLogicConsumer,
		journalSeq:         journalSeq,
		replicationSeq:     replicationSeq,
		businessSeq:        businessSeq,
		journalBarrier:     rb.NewBarrier(),
		replicationBarrier: rb.NewBarrier(),
		businessBarrier:    rb.NewBarrier(journalSeq, replicationSeq),
	}, nil
}

// Ring returns the underlying RingBuffer of the DiamondPipeline.
func (dp *DiamondPipeline[T]) Ring() *RingBuffer[T] {
	return dp.rb
}

// JournalCursor returns the highest sequence completed by Stage 1A (JournalConsumer).
func (dp *DiamondPipeline[T]) JournalCursor() int64 {
	return dp.journalSeq.Get()
}

// ReplicationCursor returns the highest sequence completed by Stage 1B (ReplicationConsumer).
func (dp *DiamondPipeline[T]) ReplicationCursor() int64 {
	return dp.replicationSeq.Get()
}

// BusinessCursor returns the highest sequence completed by Stage 2 (BusinessLogicConsumer).
func (dp *DiamondPipeline[T]) BusinessCursor() int64 {
	return dp.businessSeq.Get()
}

// Start launches the Stage 1A, Stage 1B, and Stage 2 consumer goroutines.
func (dp *DiamondPipeline[T]) Start() {
	if !dp.running.CompareAndSwap(false, true) {
		return
	}
	dp.stopping.Store(false)
	dp.journalBarrier.ClearAlert()
	dp.replicationBarrier.ClearAlert()
	dp.businessBarrier.ClearAlert()

	dp.wg.Add(3)
	go dp.runStage(dp.journalBarrier, dp.journalSeq, dp.journalHandler, false)
	go dp.runStage(dp.replicationBarrier, dp.replicationSeq, dp.replicationHandler, false)
	go dp.runStage(dp.businessBarrier, dp.businessSeq, dp.businessHandler, true)
}

func (dp *DiamondPipeline[T]) runStage(
	barrier *SequenceBarrier,
	seqTracker *PaddedSequence,
	handler BatchEventHandler[T],
	hasUpstreamDependents bool,
) {
	defer dp.wg.Done()
	nextSeq := seqTracker.Get() + 1

	for {
		avail, err := barrier.WaitFor(nextSeq)
		if err != nil {
			if dp.stopping.Load() {
				// Drain any remaining contiguous sequences before exiting.
				target := dp.rb.Cursor()
				if hasUpstreamDependents {
					target = MinSequence([]*PaddedSequence{dp.journalSeq, dp.replicationSeq}, target)
				} else {
					target = dp.rb.HighestPublishedSequence(nextSeq, target)
				}
				if target >= nextSeq {
					for s := nextSeq; s <= target; s++ {
						handler(dp.rb.Get(s), s, s == target)
					}
					seqTracker.Set(target)
					nextSeq = target + 1
				}
				return
			}
			runtime.Gosched()
			continue
		}
		if avail < nextSeq {
			runtime.Gosched()
			continue
		}
		for s := nextSeq; s <= avail; s++ {
			handler(dp.rb.Get(s), s, s == avail)
		}
		seqTracker.Set(avail)
		nextSeq = avail + 1
	}
}

// Publish claims a single sequence slot, writes event in-place with zero allocations, and publishes it.
func (dp *DiamondPipeline[T]) Publish(event T) int64 {
	seq := dp.rb.ClaimNext()
	*dp.rb.Get(seq) = event
	dp.rb.Publish(seq)
	return seq
}

// PublishBatch claims len(batch) contiguous sequences, writes all items in-place, and publishes [lo..hi].
func (dp *DiamondPipeline[T]) PublishBatch(batch []T) (lo, hi int64) {
	return PublishBatch(dp.rb, batch)
}

// WaitUntilProcessed spins/yields until Stage 2 (BusinessLogicConsumer) has processed through targetSeq.
func (dp *DiamondPipeline[T]) WaitUntilProcessed(targetSeq int64) {
	spins := 200
	for dp.businessSeq.Get() < targetSeq {
		if spins > 0 {
			spins--
		} else {
			runtime.Gosched()
		}
	}
}

// Shutdown drains all published events through Stage 1A, Stage 1B, and Stage 2, alerts all barriers,
// and waits for all consumer goroutines to exit cleanly.
func (dp *DiamondPipeline[T]) Shutdown() {
	if !dp.running.Load() {
		return
	}
	target := dp.rb.Cursor()
	dp.WaitUntilProcessed(target)

	dp.stopping.Store(true)
	dp.journalBarrier.Alert()
	dp.replicationBarrier.Alert()
	dp.businessBarrier.Alert()
	dp.wg.Wait()
	dp.running.Store(false)
}

// WorkPool coordinates W competing worker goroutines over a shared RingBuffer so every published
// sequence is claimed via a lock-free atomic cursor and processed by exactly one worker (no duplicates,
// no drops, and per-worker gating backpressure preventing ring overwrites).
type WorkPool[T any] struct {
	rb              *RingBuffer[T]
	handler         WorkHandler[T]
	numWorkers      int
	workSequence    *PaddedSequence
	workerSequences []*PaddedSequence
	barrier         *SequenceBarrier
	processedCount  PaddedSequence

	running  atomic.Bool
	stopping atomic.Bool
	wg       sync.WaitGroup
}

// NewWorkPool constructs a lock-free competing-consumer WorkPool with numWorkers goroutines
// attached as gating sequences on rb.
func NewWorkPool[T any](rb *RingBuffer[T], numWorkers int, handler WorkHandler[T]) (*WorkPool[T], error) {
	if rb == nil {
		return nil, ErrNilRingBuffer
	}
	if numWorkers <= 0 {
		return nil, ErrInvalidWorkerCount
	}
	if handler == nil {
		return nil, ErrNilHandler
	}

	workerSeqs := make([]*PaddedSequence, numWorkers)
	for i := 0; i < numWorkers; i++ {
		ws := NewPaddedSequence(InitialCursorValue)
		workerSeqs[i] = ws
		rb.AddGatingSequence(ws)
	}

	wp := &WorkPool[T]{
		rb:              rb,
		handler:         handler,
		numWorkers:      numWorkers,
		workSequence:    NewPaddedSequence(InitialCursorValue),
		workerSequences: workerSeqs,
		barrier:         rb.NewBarrier(),
	}
	wp.processedCount.Set(0)
	return wp, nil
}

// Start launches all competing worker goroutines.
func (wp *WorkPool[T]) Start() {
	if !wp.running.CompareAndSwap(false, true) {
		return
	}
	wp.stopping.Store(false)
	wp.barrier.ClearAlert()

	wp.wg.Add(wp.numWorkers)
	for i := 0; i < wp.numWorkers; i++ {
		go wp.runWorker(wp.workerSequences[i])
	}
}

func (wp *WorkPool[T]) runWorker(workerSeq *PaddedSequence) {
	defer wp.wg.Done()

	processedSequence := true
	cachedAvailable := InitialCursorValue
	var nextSeq int64

	for {
		if processedSequence {
			processedSequence = false
			for {
				nextSeq = wp.workSequence.Get() + 1
				workerSeq.Set(nextSeq - 1)
				if wp.workSequence.CompareAndSwap(nextSeq-1, nextSeq) {
					break
				}
			}
		}

		if cachedAvailable >= nextSeq {
			wp.handler(wp.rb.Get(nextSeq), nextSeq)
			wp.processedCount.Add(1)
			processedSequence = true
		} else {
			avail, err := wp.barrier.WaitFor(nextSeq)
			if err != nil {
				if wp.stopping.Load() {
					// Check whether nextSeq was actually published before shutdown was signaled.
					cur := wp.rb.Cursor()
					if nextSeq <= cur && wp.rb.HighestPublishedSequence(nextSeq, cur) >= nextSeq {
						wp.handler(wp.rb.Get(nextSeq), nextSeq)
						wp.processedCount.Add(1)
						workerSeq.Set(nextSeq)
					}
					return
				}
				runtime.Gosched()
				continue
			}
			if avail < nextSeq {
				runtime.Gosched()
				continue
			}
			cachedAvailable = avail
		}
	}
}

// ProcessedCount returns the total number of events processed across all workers.
func (wp *WorkPool[T]) ProcessedCount() int64 {
	return wp.processedCount.Get()
}

// WorkerCount returns the number of competing worker goroutines configured in the pool.
func (wp *WorkPool[T]) WorkerCount() int {
	return wp.numWorkers
}

// Shutdown waits until all currently published sequences in the RingBuffer have been completely
// processed by the workers, alerts the barrier, and joins all worker goroutines.
func (wp *WorkPool[T]) Shutdown() {
	if !wp.running.Load() {
		return
	}
	target := wp.rb.Cursor()
	if target >= 0 {
		spins := 200
		for MinSequence(wp.workerSequences, InitialCursorValue) < target {
			if spins > 0 {
				spins--
			} else {
				runtime.Gosched()
			}
		}
	}

	wp.stopping.Store(true)
	wp.barrier.Alert()
	wp.wg.Wait()
	wp.running.Store(false)
}
