package concurrency

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// OrderPolicy specifies whether a concurrent pipeline stage preserves input sequence order.
type OrderPolicy uint8

const (
	// OrderUnordered emits stage outputs as soon as individual workers finish.
	OrderUnordered OrderPolicy = iota
	// OrderPreserveInput emits stage outputs in exact 0-based input sequence order,
	// bounding in-flight out-of-order items via StageConfig.MaxReorderBuffer.
	OrderPreserveInput
)

// StageConfig configures a concurrent pipeline stage.
type StageConfig struct {
	// Name identifies the stage in diagnostics, errors, and telemetry.
	Name string
	// Workers sets the maximum number of concurrent workers for this stage (defaults to runtime.NumCPU()).
	Workers int
	// OutputBuffer sets the capacity of the stage's output channel (0 = unbuffered handoff).
	OutputBuffer int
	// Order selects OrderUnordered (default) or OrderPreserveInput.
	Order OrderPolicy
	// MaxReorderBuffer bounds the maximum number of in-flight / buffered items when Order == OrderPreserveInput.
	// Defaults to Workers * 2 when 0. Once MaxReorderBuffer items are ahead of the oldest unfinished item,
	// upstream reading pauses automatically to enforce bounded memory and backpressure.
	MaxReorderBuffer int
	// FailureMode selects CancelOnError (default: first stage error cancels the stage)
	// or CollectAll (stage continues processing subsequent items).
	FailureMode GroupMode
	// Budget attaches an optional shared weighted *Budget acquired per active item.
	Budget *Budget
	// ItemWeight sets the weight reserved from Budget per active item (defaults to 1).
	ItemWeight int64
}

// StreamItem wraps an individual output item from RunStage with its 0-based input sequence number and error.
type StreamItem[T any] struct {
	Sequence uint64 `json:"sequence"`
	Value    T      `json:"value"`
	Err      error  `json:"-"`
}

// StageStats provides a concurrency-safe snapshot of a pipeline stage's progress and resource usage.
type StageStats struct {
	Name             string `json:"name"`
	Workers          int    `json:"workers"`
	ActiveWorkers    int    `json:"active_workers"`
	BufferedReorders int    `json:"buffered_reorders"`
	MaxReorderBuffer int    `json:"max_reorder_buffer"`
	InputReadTotal   uint64 `json:"input_read_total"`
	EmittedTotal     uint64 `json:"emitted_total"`
	SucceededTotal   uint64 `json:"succeeded_total"`
	FailedTotal      uint64 `json:"failed_total"`
	PanickedTotal    uint64 `json:"panicked_total"`
	CancelledTotal   uint64 `json:"cancelled_total"`
	ProcessingNanos  uint64 `json:"processing_nanos"`
	DownstreamWaitNs uint64 `json:"downstream_wait_nanos"`
	Finished         bool   `json:"finished"`
}

// StageHandle controls and observes a running concurrent pipeline stage.
// Calling Cancel() (or Close()) signals upstream readers and workers in the stage to stop
// when downstream consumers exit early.
type StageHandle struct {
	name        string
	workers     int
	maxReorder  int
	stageCtx    context.Context
	stageCancel context.CancelCauseFunc
	abortCh     chan struct{}
	abortOnce   sync.Once
	doneCh      chan struct{}

	activeWorkers    atomic.Int64
	bufferedReorders atomic.Int64
	inputReadTotal   atomic.Uint64
	emittedTotal     atomic.Uint64
	succeededTotal   atomic.Uint64
	failedTotal      atomic.Uint64
	panickedTotal    atomic.Uint64
	cancelledTotal   atomic.Uint64
	processingNanos  atomic.Uint64
	downstreamWaitNs atomic.Uint64

	errMu      sync.Mutex
	firstErr   error
	errorsList []error
}

func (h *StageHandle) signalAbort(cause error) {
	if cause == nil {
		cause = context.Canceled
	}
	h.abortOnce.Do(func() {
		close(h.abortCh)
	})
	h.stageCancel(cause)
}

func (h *StageHandle) recordError(err error, cancelOnErr bool) {
	if err == nil {
		return
	}
	h.errMu.Lock()
	if h.firstErr == nil {
		h.firstErr = err
	}
	if len(h.errorsList) < 64 {
		h.errorsList = append(h.errorsList, err)
	}
	h.errMu.Unlock()
	if cancelOnErr {
		h.signalAbort(err)
	}
}

// Cancel signals the stage to stop reading upstream inputs and abort pending sends.
// It is safe to call from downstream consumers exiting early.
func (h *StageHandle) Cancel() {
	h.CancelWithCause(context.Canceled)
}

// CancelWithCause signals the stage to stop with a specific cause error.
func (h *StageHandle) CancelWithCause(cause error) {
	h.signalAbort(cause)
}

// Close cancels the stage and waits for all stage workers and the output channel to close.
func (h *StageHandle) Close(waitCtx context.Context) error {
	h.Cancel()
	return h.Wait(waitCtx)
}

// Done returns a channel closed when all workers in the stage have exited and the output channel is closed.
func (h *StageHandle) Done() <-chan struct{} {
	return h.doneCh
}

// Err returns the first stage error recorded (if any).
func (h *StageHandle) Err() error {
	h.errMu.Lock()
	err := h.firstErr
	h.errMu.Unlock()
	return err
}

// Errors returns a defensive copy of recorded stage errors (up to 64).
func (h *StageHandle) Errors() []error {
	h.errMu.Lock()
	out := make([]error, len(h.errorsList))
	copy(out, h.errorsList)
	h.errMu.Unlock()
	return out
}

// Wait blocks until the stage finishes or waitCtx expires.
// If waitCtx expires before the stage finishes, Wait returns ErrWaitAbandoned wrapping waitCtx's cause.
func (h *StageHandle) Wait(waitCtx context.Context) error {
	if waitCtx == nil {
		waitCtx = context.Background()
	}
	select {
	case <-h.doneCh:
		return h.Err()
	default:
	}
	select {
	case <-h.doneCh:
		return h.Err()
	case <-waitCtx.Done():
		select {
		case <-h.doneCh:
			return h.Err()
		default:
			return errors.Join(ErrWaitAbandoned, context.Cause(waitCtx))
		}
	}
}

// Stats returns a point-in-time snapshot of the stage's counters.
func (h *StageHandle) Stats() StageStats {
	finished := false
	select {
	case <-h.doneCh:
		finished = true
	default:
	}
	return StageStats{
		Name:             h.name,
		Workers:          h.workers,
		ActiveWorkers:    int(h.activeWorkers.Load()),
		BufferedReorders: int(h.bufferedReorders.Load()),
		MaxReorderBuffer: h.maxReorder,
		InputReadTotal:   h.inputReadTotal.Load(),
		EmittedTotal:     h.emittedTotal.Load(),
		SucceededTotal:   h.succeededTotal.Load(),
		FailedTotal:      h.failedTotal.Load(),
		PanickedTotal:    h.panickedTotal.Load(),
		CancelledTotal:   h.cancelledTotal.Load(),
		ProcessingNanos:  h.processingNanos.Load(),
		DownstreamWaitNs: h.downstreamWaitNs.Load(),
		Finished:         finished,
	}
}

type sequencedInput[In any] struct {
	seq   uint64
	val   In
	lease *Lease
}

type reorderSlot[Out any] struct {
	ready bool
	item  StreamItem[Out]
}

func validateStageConfig(cfg *StageConfig) error {
	if cfg.Workers < 0 || cfg.OutputBuffer < 0 || cfg.MaxReorderBuffer < 0 {
		return ErrInvalidConfig
	}
	if cfg.Workers == 0 {
		cfg.Workers = runtime.NumCPU()
		if cfg.Workers < 1 {
			cfg.Workers = 1
		}
	}
	if cfg.ItemWeight == 0 {
		cfg.ItemWeight = 1
	}
	if cfg.ItemWeight < 0 {
		return ErrInvalidWeight
	}
	if cfg.Budget != nil && cfg.ItemWeight > cfg.Budget.Capacity() {
		return &ImpossibleReservationError{
			BudgetName: cfg.Budget.Name(),
			Requested:  cfg.ItemWeight,
			Capacity:   cfg.Budget.Capacity(),
		}
	}
	if cfg.Order == OrderPreserveInput {
		if cfg.MaxReorderBuffer == 0 {
			cfg.MaxReorderBuffer = cfg.Workers * 2
		}
		if cfg.MaxReorderBuffer < cfg.Workers {
			cfg.MaxReorderBuffer = cfg.Workers
		}
	}
	return nil
}

// RunStage starts a bounded concurrent pipeline stage reading from in and emitting StreamItem[Out] to the returned channel.
//
// Ownership and Backpressure Rules:
//   - RunStage never closes the input channel `in`.
//   - RunStage owns and closes the returned output channel once all stage workers exit.
//   - Calling handle.Cancel() (e.g., when a downstream consumer exits early) immediately stops
//     upstream reads and unblocks workers waiting to send downstream.
func RunStage[In, Out any](
	ctx context.Context,
	in <-chan In,
	cfg StageConfig,
	fn func(context.Context, In) (Out, error),
) (<-chan StreamItem[Out], *StageHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if in == nil || fn == nil {
		return nil, nil, ErrInvalidConfig
	}
	if err := validateStageConfig(&cfg); err != nil {
		return nil, nil, err
	}

	stageCtx, stageCancel := context.WithCancelCause(ctx)
	out := make(chan StreamItem[Out], cfg.OutputBuffer)
	handle := &StageHandle{
		name:        cfg.Name,
		workers:     cfg.Workers,
		maxReorder:  cfg.MaxReorderBuffer,
		stageCtx:    stageCtx,
		stageCancel: stageCancel,
		abortCh:     make(chan struct{}),
		doneCh:      make(chan struct{}),
	}

	var workerWG sync.WaitGroup
	workerWG.Add(cfg.Workers)

	emitDownstream := func(si StreamItem[Out]) bool {
		if stageCtx.Err() == nil {
			select {
			case out <- si:
				handle.emittedTotal.Add(1)
				return true
			default:
			}
		}
		startWait := time.Now()
		select {
		case out <- si:
			wDur := time.Since(startWait)
			if wDur > 0 {
				handle.downstreamWaitNs.Add(uint64(wDur.Nanoseconds()))
			}
			handle.emittedTotal.Add(1)
			return true
		case <-stageCtx.Done():
			return false
		}
	}

	// Fast direct-pull path for OrderUnordered without a shared Budget:
	// workers pull directly from `in` without a middleman coordinator goroutine or workCh hop.
	if cfg.Order == OrderUnordered && cfg.Budget == nil {
		var nextSeq atomic.Uint64
		for w := 0; w < cfg.Workers; w++ {
			go func() {
				defer workerWG.Done()
				var (
					localRead  uint64
					localSucc  uint64
					localEmit  uint64
					localNanos uint64
					active     bool
				)
				flushLocal := func() {
					if localRead > 0 {
						handle.inputReadTotal.Add(localRead)
						localRead = 0
					}
					if localSucc > 0 {
						handle.succeededTotal.Add(localSucc)
						localSucc = 0
					}
					if localEmit > 0 {
						handle.emittedTotal.Add(localEmit)
						localEmit = 0
					}
					if localNanos > 0 {
						handle.processingNanos.Add(localNanos)
						localNanos = 0
					}
				}
				setIdle := func() {
					flushLocal()
					if active {
						handle.activeWorkers.Add(-1)
						active = false
					}
				}
				defer setIdle()

				for {
					if stageCtx.Err() != nil {
						return
					}
					var item In
					var ok bool
					select {
					case item, ok = <-in:
						if !ok {
							return
						}
					default:
						setIdle()
						select {
						case <-stageCtx.Done():
							return
						case item, ok = <-in:
							if !ok {
								return
							}
						}
					}
					if !active {
						handle.activeWorkers.Add(1)
						active = true
					}

					seq := nextSeq.Add(1) - 1
					localRead++

					var (
						val      Out
						err      error
						panicked bool
					)
					procStart := time.Now()
					func() {
						defer func() {
							if r := recover(); r != nil {
								panicked = true
								err = newPanicError(cfg.Name, r)
							}
						}()
						val, err = fn(stageCtx, item)
					}()
					elapsed := time.Since(procStart).Nanoseconds()
					if elapsed < 1 {
						elapsed = 1
					}
					localNanos += uint64(elapsed)

					if panicked {
						flushLocal()
						handle.panickedTotal.Add(1)
						handle.failedTotal.Add(1)
					} else if err != nil {
						flushLocal()
						if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
							handle.cancelledTotal.Add(1)
						} else {
							handle.failedTotal.Add(1)
						}
					} else {
						localSucc++
					}

					si := StreamItem[Out]{
						Sequence: seq,
						Value:    val,
						Err:      err,
					}
					if err != nil {
						handle.recordError(err, cfg.FailureMode == CancelOnError)
					}
					if stageCtx.Err() == nil {
						select {
						case out <- si:
							localEmit++
							if localRead >= 64 {
								flushLocal()
							}
							continue
						default:
						}
					}
					flushLocal()
					if !emitDownstream(si) {
						return
					}
				}
			}()
		}

		go func() {
			workerWG.Wait()
			close(out)
			stageCancel(nil)
			close(handle.doneCh)
		}()
		return out, handle, nil
	}

	workBuf := cfg.Workers * 2
	if cfg.Order == OrderPreserveInput && cfg.MaxReorderBuffer > workBuf {
		workBuf = cfg.MaxReorderBuffer
	}
	workCh := make(chan sequencedInput[In], workBuf)

	// Optional bounded reordering state for OrderPreserveInput.
	var (
		windowSem   chan struct{}
		reorderMu   sync.Mutex
		slots       []reorderSlot[Out]
		nextEmitSeq uint64
		emitting    bool
		readyCount  int
	)
	if cfg.Order == OrderPreserveInput {
		windowSem = make(chan struct{}, cfg.MaxReorderBuffer)
		for i := 0; i < cfg.MaxReorderBuffer; i++ {
			windowSem <- struct{}{}
		}
		slots = make([]reorderSlot[Out], cfg.MaxReorderBuffer)
	}

	// Coordinator goroutine: reads from `in` with backpressure and dispatches to the fixed worker pool.
	go func() {
		defer close(workCh)
		var (
			seq       uint64
			localRead uint64
		)
		flushRead := func() {
			if localRead > 0 {
				handle.inputReadTotal.Add(localRead)
				localRead = 0
			}
		}
		defer flushRead()

		stageDone := stageCtx.Done()
		for {
			// If preserving order, acquire a reorder window slot BEFORE pulling from `in`
			// so at most MaxReorderBuffer items can ever be in flight or buffered out-of-order.
			if windowSem != nil {
				select {
				case <-windowSem:
				default:
					flushRead()
					select {
					case <-stageDone:
						return
					case <-windowSem:
					}
				}
				if stageCtx.Err() != nil {
					windowSem <- struct{}{}
					return
				}
			}

			var item In
			var ok bool
			select {
			case item, ok = <-in:
				if !ok {
					if windowSem != nil {
						windowSem <- struct{}{}
					}
					return
				}
			default:
				flushRead()
				select {
				case <-stageDone:
					if windowSem != nil {
						windowSem <- struct{}{}
					}
					return
				case item, ok = <-in:
					if !ok {
						if windowSem != nil {
							windowSem <- struct{}{}
						}
						return
					}
				}
			}

			// Acquire shared budget lease per item if configured.
			var lease *Lease
			if cfg.Budget != nil {
				var err error
				lease, err = cfg.Budget.Acquire(stageCtx, cfg.ItemWeight)
				if err != nil {
					if windowSem != nil {
						windowSem <- struct{}{}
					}
					flushRead()
					handle.cancelledTotal.Add(1)
					handle.recordError(err, cfg.FailureMode == CancelOnError)
					return
				}
			}

			curSeq := seq
			seq++
			localRead++
			if localRead >= 32 {
				flushRead()
			}

			req := sequencedInput[In]{seq: curSeq, val: item, lease: lease}
			select {
			case workCh <- req:
			default:
				flushRead()
				select {
				case <-stageDone:
					if lease != nil {
						lease.Release()
					}
					if windowSem != nil {
						windowSem <- struct{}{}
					}
					return
				case workCh <- req:
				}
			}
		}
	}()

	callStageSafely := func(item In) (val Out, err error, panicked bool) {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
				err = newPanicError(cfg.Name, r)
			}
		}()
		val, err = fn(stageCtx, item)
		return val, err, false
	}

	maxReorderU64 := uint64(cfg.MaxReorderBuffer)

	for w := 0; w < cfg.Workers; w++ {
		go func() {
			defer workerWG.Done()
			var (
				localSucc  uint64
				localNanos uint64
				active     bool
				drainBuf   [16]StreamItem[Out]
			)
			flushSucc := func() {
				if localSucc > 0 {
					handle.succeededTotal.Add(localSucc)
					localSucc = 0
				}
				if localNanos > 0 {
					handle.processingNanos.Add(localNanos)
					localNanos = 0
				}
			}
			setIdle := func() {
				flushSucc()
				if active {
					handle.activeWorkers.Add(-1)
					active = false
				}
			}
			defer setIdle()

			for {
				var req sequencedInput[In]
				var ok bool
				select {
				case req, ok = <-workCh:
					if !ok {
						return
					}
				default:
					setIdle()
					req, ok = <-workCh
					if !ok {
						return
					}
				}
				if !active {
					handle.activeWorkers.Add(1)
					active = true
				}

				procStart := time.Now()
				val, err, panicked := callStageSafely(req.val)
				elapsed := time.Since(procStart).Nanoseconds()
				if elapsed < 1 {
					elapsed = 1
				}
				localNanos += uint64(elapsed)
				if req.lease != nil {
					req.lease.Release()
				}

				if panicked {
					flushSucc()
					handle.panickedTotal.Add(1)
					handle.failedTotal.Add(1)
				} else if err != nil {
					flushSucc()
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						handle.cancelledTotal.Add(1)
					} else {
						handle.failedTotal.Add(1)
					}
				} else {
					localSucc++
					if localSucc >= 32 {
						flushSucc()
					}
				}

				si := StreamItem[Out]{
					Sequence: req.seq,
					Value:    val,
					Err:      err,
				}

				if cfg.Order == OrderUnordered {
					if err != nil {
						handle.recordError(err, cfg.FailureMode == CancelOnError)
						if cfg.FailureMode == CancelOnError {
							flushSucc()
							_ = emitDownstream(si)
							continue
						}
					}
					_ = emitDownstream(si)
					continue
				}

				// OrderPreserveInput: deposit into bounded slot and batch-drain consecutive ready items.
				slotIdx := int(req.seq % maxReorderU64)
				reorderMu.Lock()
				slots[slotIdx] = reorderSlot[Out]{
					ready: true,
					item:  si,
				}
				readyCount++

				if emitting {
					handle.bufferedReorders.Store(int64(readyCount))
					reorderMu.Unlock()
					continue
				}
				emitting = true
				for {
					if stageCtx.Err() != nil {
						emitting = false
						handle.bufferedReorders.Store(int64(readyCount))
						break
					}
					nDrain := 0
					for nDrain < len(drainBuf) {
						curIdx := int(nextEmitSeq % maxReorderU64)
						if !slots[curIdx].ready || slots[curIdx].item.Sequence != nextEmitSeq {
							break
						}
						drainBuf[nDrain] = slots[curIdx].item
						slots[curIdx] = reorderSlot[Out]{}
						readyCount--
						nextEmitSeq++
						nDrain++
					}
					handle.bufferedReorders.Store(int64(readyCount))
					if nDrain == 0 {
						emitting = false
						break
					}
					reorderMu.Unlock()

					var fastEmitted uint64
					aborted := false
					for idx := 0; idx < nDrain; idx++ {
						windowSem <- struct{}{}
						readyItem := drainBuf[idx]
						drainBuf[idx] = StreamItem[Out]{}
						if readyItem.Err != nil {
							handle.recordError(readyItem.Err, cfg.FailureMode == CancelOnError)
						}
						if !aborted {
							if stageCtx.Err() == nil {
								select {
								case out <- readyItem:
									fastEmitted++
									continue
								default:
								}
							}
							if fastEmitted > 0 {
								handle.emittedTotal.Add(fastEmitted)
								fastEmitted = 0
							}
							flushSucc()
							if !emitDownstream(readyItem) {
								aborted = true
							}
						}
					}
					if fastEmitted > 0 {
						handle.emittedTotal.Add(fastEmitted)
					}

					reorderMu.Lock()
					if aborted {
						emitting = false
						break
					}
				}
				reorderMu.Unlock()
			}
		}()
	}

	go func() {
		workerWG.Wait()
		close(out)
		stageCancel(nil)
		close(handle.doneCh)
	}()

	return out, handle, nil
}

// Pipe runs a concurrent stage that emits successful Out values directly on <-chan Out,
// making multi-stage pipelines effortless to compose (`Pipe(ctx, stage1Out, cfg2, fn2)`).
// If an item returns an error:
//   - Under CancelOnError (default), the error is recorded on StageHandle, the stage cancels,
//     and the output channel closes once in-flight workers exit.
//   - Under CollectAll, the error is recorded on StageHandle and remaining items continue streaming.
func Pipe[In, Out any](
	ctx context.Context,
	in <-chan In,
	cfg StageConfig,
	fn func(context.Context, In) (Out, error),
) (<-chan Out, *StageHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawOut, handle, err := RunStage(ctx, in, cfg, fn)
	if err != nil {
		return nil, nil, err
	}
	valOut := make(chan Out, cfg.OutputBuffer)
	go func() {
		defer close(valOut)
		for item := range rawOut {
			if item.Err != nil {
				continue
			}
			select {
			case valOut <- item.Value:
			case <-ctx.Done():
				return
			case <-handle.abortCh:
				return
			}
		}
	}()
	return valOut, handle, nil
}

// SourceFromSlice streams elements of items onto a bounded channel and closes the channel
// when all elements have been sent or ctx is cancelled.
func SourceFromSlice[T any](ctx context.Context, items []T, buffer int) <-chan T {
	if ctx == nil {
		ctx = context.Background()
	}
	if buffer < 0 {
		buffer = 0
	}
	out := make(chan T, buffer)
	doneCh := ctx.Done()
	go func() {
		defer close(out)
		if doneCh == nil {
			for _, it := range items {
				out <- it
			}
			return
		}
		for _, it := range items {
			select {
			case <-doneCh:
				return
			case out <- it:
			}
		}
	}()
	return out
}

// FanOut distributes items from `in` across `branches` output channels in round-robin order
// with backpressure (if a branch blocks, distribution waits or respects ctx cancellation).
// All returned branch channels are closed when `in` closes or ctx is cancelled.
func FanOut[T any](ctx context.Context, in <-chan T, branches int, buffer int) ([]<-chan T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if in == nil || branches <= 0 || buffer < 0 {
		return nil, ErrInvalidConfig
	}
	outs := make([]chan T, branches)
	readOnly := make([]<-chan T, branches)
	for i := 0; i < branches; i++ {
		outs[i] = make(chan T, buffer)
		readOnly[i] = outs[i]
	}

	go func() {
		defer func() {
			for _, ch := range outs {
				close(ch)
			}
		}()
		idx := 0
		for {
			select {
			case <-ctx.Done():
				return
			case val, ok := <-in:
				if !ok {
					return
				}
				target := outs[idx]
				idx = (idx + 1) % branches
				select {
				case <-ctx.Done():
					return
				case target <- val:
				}
			}
		}
	}()

	return readOnly, nil
}

// FanIn multiplexes multiple input channels onto a single bounded output channel,
// closing the output channel once all input channels have been drained or ctx is cancelled.
func FanIn[T any](ctx context.Context, buffer int, inputs ...<-chan T) (<-chan T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if buffer < 0 {
		return nil, ErrInvalidConfig
	}
	out := make(chan T, buffer)
	if len(inputs) == 0 {
		close(out)
		return out, nil
	}

	var wg sync.WaitGroup
	for _, ch := range inputs {
		if ch == nil {
			continue
		}
		wg.Add(1)
		go func(src <-chan T) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case v, ok := <-src:
					if !ok {
						return
					}
					select {
					case <-ctx.Done():
						return
					case out <- v:
					}
				}
			}
		}(ch)
	}

	go func() {
		wg.Wait()
		close(out)
	}()

	return out, nil
}

// CollectStream drains `in` into a slice bounded by maxItems (0 = unlimited).
// If maxItems > 0 and more than maxItems arrive, or if ctx is cancelled, CollectStream cancels
// all provided StageHandles, waits for them to finish, and returns ErrResultLimitExceeded (or ctx.Err()).
func CollectStream[T any](ctx context.Context, in <-chan T, maxItems int, handles ...*StageHandle) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxItems < 0 || in == nil {
		return nil, ErrInvalidConfig
	}

	cancelAll := func() {
		for _, h := range handles {
			if h != nil {
				h.Cancel()
			}
		}
	}

	var out []T
	if maxItems > 0 && maxItems <= 1024 {
		out = make([]T, 0, maxItems)
	}

	for {
		select {
		case <-ctx.Done():
			cancelAll()
			return out, context.Cause(ctx)
		case item, ok := <-in:
			if !ok {
				var stageErrs []error
				for _, h := range handles {
					if h != nil {
						if err := h.Wait(ctx); err != nil {
							stageErrs = append(stageErrs, err)
						}
					}
				}
				return out, errors.Join(stageErrs...)
			}
			if maxItems > 0 && len(out) >= maxItems {
				cancelAll()
				for _, h := range handles {
					if h != nil {
						_ = h.Wait(ctx)
					}
				}
				return out, ErrResultLimitExceeded
			}
			out = append(out, item)
		}
	}
}
