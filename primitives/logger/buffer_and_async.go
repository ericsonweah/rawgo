package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Errors returned by buffered/asynchronous sinks and lifecycle operations.
var (
	ErrQueueFull       = errors.New("logger: async queue capacity exceeded")
	ErrLoggerClosed    = errors.New("logger: logger is closed")
	ErrShutdownTimeout = errors.New("logger: flush or shutdown deadline exceeded while waiting for sink")
)

// OverflowPolicy defines how an asynchronous queue behaves when either
// MaxQueuedRecords or MaxQueuedBytes is reached.
type OverflowPolicy int

const (
	// OverflowBlock blocks the logging caller until queue space becomes available,
	// BlockTimeout expires, or the logger is closed.
	OverflowBlock OverflowPolicy = iota
	// OverflowDropNewest discards the incoming record immediately when full.
	OverflowDropNewest
	// OverflowDropOldest evicts the oldest queued record(s) until the incoming record fits.
	OverflowDropOldest
	// OverflowReject rejects the incoming record with ErrQueueFull.
	OverflowReject
)

// DropReason classifies why a log record was not delivered.
type DropReason string

const (
	DropReasonQueueFull     DropReason = "queue_full"
	DropReasonEvictedOldest DropReason = "evicted_oldest"
	DropReasonRejected      DropReason = "rejected"
	DropReasonSampled       DropReason = "sampled_out"
	DropReasonClosed        DropReason = "logger_closed"
	DropReasonOversize      DropReason = "record_oversize"
	DropReasonRecursive     DropReason = "recursive_hook_suppressed"
)

// DropEvent describes a dropped or rejected record for observability hooks.
type DropEvent struct {
	Reason DropReason
	Seq    uint64
	Bytes  int
}

// SinkHealth represents the operational health of a logging destination.
type SinkHealth string

const (
	HealthOK        SinkHealth = "ok"
	HealthDegraded  SinkHealth = "degraded"
	HealthUnhealthy SinkHealth = "unhealthy"
	HealthClosed    SinkHealth = "closed"
)

// AsyncConfig configures bounded buffering, asynchronous worker execution,
// and backpressure behavior.
type AsyncConfig struct {
	// Enabled activates the background worker and bounded ring queue.
	// When false, records are written synchronously on the caller's goroutine.
	Enabled bool
	// MaxQueuedRecords is the maximum number of records held in the memory queue (default 4096).
	MaxQueuedRecords int
	// MaxQueuedBytes is the maximum total encoded byte size held in the memory queue (default 8 MiB).
	MaxQueuedBytes int64
	// BatchBufferBytes is an optional userspace batch buffer size (0 disables batch coalescing).
	BatchBufferBytes int
	// FlushInterval is the periodic flush interval when BatchBufferBytes > 0 (default 50ms).
	FlushInterval time.Duration
	// Overflow defines the backpressure policy when full (default OverflowBlock).
	Overflow OverflowPolicy
	// BlockTimeout bounds how long OverflowBlock waits for space before dropping
	// the record (default 100ms; if < 0, waits until space or logger close).
	BlockTimeout time.Duration
	// WriteDeadline is an optional per-write deadline applied if the underlying writer
	// implements SetWriteDeadline(time.Time) error.
	WriteDeadline time.Duration
}

type syncer interface {
	Sync() error
}

type flusher interface {
	Flush() error
}

type contextReopener interface {
	Reopen(ctx context.Context) error
}

type writeDeadliner interface {
	SetWriteDeadline(t time.Time) error
}

type queuedFrame struct {
	seq  uint64
	data []byte
}

// managedSink coordinates synchronous or bounded asynchronous delivery to an
// underlying io.Writer with explicit ownership, watermarks, and health tracking.
type managedSink struct {
	writer       io.Writer
	ownWriter    bool
	supportsSync bool
	maxRecBytes  int64
	asyncCfg     AsyncConfig
	onError      func(op string, err error)
	onDrop       func(evt DropEvent)

	// Synchronous and queue coordination
	mu           sync.Mutex
	condNotEmpty *sync.Cond
	condSpace    *sync.Cond
	condProgress *sync.Cond

	queue        []queuedFrame
	qHead        int
	qTail        int
	qCount       int
	qBytes       int64
	flushReqSeq  uint64
	syncReq      bool
	closed       bool
	workerDone   chan struct{}
	batchBuf     []byte
	lastErr      string
	lastErrUnix  atomic.Int64
	consecErrors atomic.Uint64

	// Atomic watermarks & counters
	acceptedSeq          atomic.Uint64
	writtenSeq           atomic.Uint64
	flushedSeq           atomic.Uint64
	syncedSeq            atomic.Uint64
	acceptedRecords      atomic.Uint64
	writtenRecords       atomic.Uint64
	writtenBytes         atomic.Uint64
	flushedRecords       atomic.Uint64
	syncedRecords        atomic.Uint64
	queuedRecordsAtomic  atomic.Int64
	queuedBytesAtomic    atomic.Int64
	droppedRecords       atomic.Uint64
	droppedBytes         atomic.Uint64
	droppedQueueFull     atomic.Uint64
	droppedEvictedOldest atomic.Uint64
	droppedRejected      atomic.Uint64
	droppedClosed        atomic.Uint64
	droppedOversize      atomic.Uint64
	writeErrors          atomic.Uint64
	shortWrites          atomic.Uint64
	syncErrors           atomic.Uint64
	flushErrors          atomic.Uint64
	workerBlocked        atomic.Bool
}

func newManagedSink(
	w io.Writer,
	ownWriter bool,
	maxRecBytes int64,
	asyncCfg AsyncConfig,
	onError func(op string, err error),
	onDrop func(evt DropEvent),
) *managedSink {
	if w == nil {
		w = io.Discard
		ownWriter = false
	}
	// Never close standard streams even if caller passed OwnWriter: true.
	if w == os.Stdout || w == os.Stderr {
		ownWriter = false
	}
	if maxRecBytes <= 0 {
		maxRecBytes = 256 * 1024 // 256 KiB default max single record size
	}
	if asyncCfg.Enabled {
		if asyncCfg.MaxQueuedRecords <= 0 {
			asyncCfg.MaxQueuedRecords = 4096
		}
		if asyncCfg.MaxQueuedBytes <= 0 {
			asyncCfg.MaxQueuedBytes = 8 * 1024 * 1024 // 8 MiB default
		}
		if asyncCfg.MaxQueuedBytes < maxRecBytes {
			asyncCfg.MaxQueuedBytes = maxRecBytes * 2
		}
		if asyncCfg.BlockTimeout == 0 {
			asyncCfg.BlockTimeout = 100 * time.Millisecond
		}
		if asyncCfg.BatchBufferBytes > 0 && asyncCfg.FlushInterval <= 0 {
			asyncCfg.FlushInterval = 50 * time.Millisecond
		}
	}

	_, canSync := w.(syncer)
	s := &managedSink{
		writer:       w,
		ownWriter:    ownWriter,
		supportsSync: canSync,
		maxRecBytes:  maxRecBytes,
		asyncCfg:     asyncCfg,
		onError:      onError,
		onDrop:       onDrop,
	}
	s.condNotEmpty = sync.NewCond(&s.mu)
	s.condSpace = sync.NewCond(&s.mu)
	s.condProgress = sync.NewCond(&s.mu)

	if asyncCfg.Enabled {
		s.queue = make([]queuedFrame, asyncCfg.MaxQueuedRecords)
		if asyncCfg.BatchBufferBytes > 0 {
			s.batchBuf = make([]byte, 0, asyncCfg.BatchBufferBytes)
		}
		s.workerDone = make(chan struct{})
		go s.runWorker()
	}

	return s
}

// submit accepts an immutable encoded record byte slice.
// The caller must pass an owned slice (or allow submit to copy it when queued).
func (s *managedSink) submit(frame []byte, ownedSlice bool) error {
	frameLen := len(frame)
	if frameLen == 0 {
		return nil
	}
	if s.maxRecBytes > 0 && int64(frameLen) > s.maxRecBytes {
		s.droppedRecords.Add(1)
		s.droppedBytes.Add(uint64(frameLen))
		s.droppedOversize.Add(1)
		if s.onDrop != nil {
			s.onDrop(DropEvent{Reason: DropReasonOversize, Bytes: frameLen})
		}
		if s.onError != nil {
			s.onError("oversize_record", ErrRecordTooLarge)
		}
		return ErrRecordTooLarge
	}

	if !s.asyncCfg.Enabled {
		return s.writeSync(frame)
	}
	return s.enqueueAsync(frame, ownedSlice)
}

func (s *managedSink) writeSync(frame []byte) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.recordDrop(DropReasonClosed, 0, len(frame))
		return ErrLoggerClosed
	}
	seq := s.acceptedSeq.Add(1)
	s.acceptedRecords.Add(1)

	err := s.writeFrameToUnderlying(frame, seq)
	if err == nil {
		s.flushedSeq.Store(seq)
		s.flushedRecords.Store(s.writtenRecords.Load())
	}
	s.mu.Unlock()
	return err
}

func (s *managedSink) enqueueAsync(frame []byte, ownedSlice bool) error {
	frameLen := int64(len(frame))

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.recordDrop(DropReasonClosed, 0, len(frame))
		return ErrLoggerClosed
	}

	// If single frame exceeds entire queue byte capacity, reject immediately.
	if frameLen > s.asyncCfg.MaxQueuedBytes {
		s.mu.Unlock()
		s.recordDrop(DropReasonOversize, 0, len(frame))
		return ErrRecordTooLarge
	}

	if !s.fitsInQueueLocked(frameLen) {
		switch s.asyncCfg.Overflow {
		case OverflowDropNewest:
			s.mu.Unlock()
			s.recordDrop(DropReasonQueueFull, 0, len(frame))
			return ErrQueueFull

		case OverflowReject:
			s.mu.Unlock()
			s.recordDrop(DropReasonRejected, 0, len(frame))
			return ErrQueueFull

		case OverflowDropOldest:
			var evicted []queuedFrame
			for !s.fitsInQueueLocked(frameLen) && s.qCount > 0 {
				oldest := s.popLocked()
				evicted = append(evicted, oldest)
			}
			if !s.fitsInQueueLocked(frameLen) {
				s.mu.Unlock()
				for _, ev := range evicted {
					s.recordDrop(DropReasonEvictedOldest, ev.seq, len(ev.data))
				}
				s.recordDrop(DropReasonQueueFull, 0, len(frame))
				return ErrQueueFull
			}
			seq := s.pushLocked(frame, ownedSlice)
			s.condNotEmpty.Signal()
			s.mu.Unlock()
			for _, ev := range evicted {
				s.recordDrop(DropReasonEvictedOldest, ev.seq, len(ev.data))
			}
			_ = seq
			return nil

		case OverflowBlock:
			var timer *time.Timer
			timedOut := false
			if s.asyncCfg.BlockTimeout > 0 {
				timer = time.AfterFunc(s.asyncCfg.BlockTimeout, func() {
					s.mu.Lock()
					timedOut = true
					s.condSpace.Broadcast()
					s.mu.Unlock()
				})
				defer timer.Stop()
			}
			for !s.closed && !s.fitsInQueueLocked(frameLen) && !timedOut {
				s.condSpace.Wait()
			}
			if s.closed {
				s.mu.Unlock()
				s.recordDrop(DropReasonClosed, 0, len(frame))
				return ErrLoggerClosed
			}
			if !s.fitsInQueueLocked(frameLen) {
				s.mu.Unlock()
				s.recordDrop(DropReasonQueueFull, 0, len(frame))
				return ErrQueueFull
			}
		}
	}

	s.pushLocked(frame, ownedSlice)
	s.condNotEmpty.Signal()
	s.mu.Unlock()
	return nil
}

func (s *managedSink) fitsInQueueLocked(frameBytes int64) bool {
	return s.qCount+1 <= s.asyncCfg.MaxQueuedRecords && s.qBytes+frameBytes <= s.asyncCfg.MaxQueuedBytes
}

func (s *managedSink) pushLocked(frame []byte, ownedSlice bool) uint64 {
	var owned []byte
	if ownedSlice {
		owned = frame
	} else {
		owned = make([]byte, len(frame))
		copy(owned, frame)
	}
	seq := s.acceptedSeq.Add(1)
	s.acceptedRecords.Add(1)

	s.queue[s.qTail] = queuedFrame{seq: seq, data: owned}
	s.qTail = (s.qTail + 1) % len(s.queue)
	s.qCount++
	s.qBytes += int64(len(owned))
	s.queuedRecordsAtomic.Store(int64(s.qCount))
	s.queuedBytesAtomic.Store(s.qBytes)
	return seq
}

func (s *managedSink) popLocked() queuedFrame {
	item := s.queue[s.qHead]
	s.queue[s.qHead] = queuedFrame{} // release slice reference for GC
	s.qHead = (s.qHead + 1) % len(s.queue)
	s.qCount--
	s.qBytes -= int64(len(item.data))
	s.queuedRecordsAtomic.Store(int64(s.qCount))
	s.queuedBytesAtomic.Store(s.qBytes)
	return item
}

func (s *managedSink) recordDrop(reason DropReason, seq uint64, nBytes int) {
	s.droppedRecords.Add(1)
	s.droppedBytes.Add(uint64(nBytes))
	switch reason {
	case DropReasonQueueFull:
		s.droppedQueueFull.Add(1)
	case DropReasonEvictedOldest:
		s.droppedEvictedOldest.Add(1)
	case DropReasonRejected:
		s.droppedRejected.Add(1)
	case DropReasonClosed:
		s.droppedClosed.Add(1)
	case DropReasonOversize:
		s.droppedOversize.Add(1)
	}
	if s.onDrop != nil {
		s.onDrop(DropEvent{Reason: reason, Seq: seq, Bytes: nBytes})
	}
}

func (s *managedSink) runWorker() {
	defer close(s.workerDone)

	var ticker *time.Ticker
	var stopTicker chan struct{}
	if s.asyncCfg.BatchBufferBytes > 0 && s.asyncCfg.FlushInterval > 0 {
		ticker = time.NewTicker(s.asyncCfg.FlushInterval)
		stopTicker = make(chan struct{})
		go func() {
			for {
				select {
				case <-ticker.C:
					s.mu.Lock()
					if s.closed {
						s.mu.Unlock()
						return
					}
					s.flushReqSeq = s.acceptedSeq.Load()
					s.condNotEmpty.Signal()
					s.mu.Unlock()
				case <-stopTicker:
					return
				}
			}
		}()
		defer func() {
			ticker.Stop()
			close(stopTicker)
		}()
	}

	var batchLastSeq uint64

	flushBatch := func() {
		if len(s.batchBuf) > 0 {
			bufCopy := make([]byte, len(s.batchBuf))
			copy(bufCopy, s.batchBuf)
			s.batchBuf = s.batchBuf[:0]
			seq := batchLastSeq
			_ = s.writeRawBytes(bufCopy, seq, 0)
		}
		if fl, ok := s.writer.(flusher); ok {
			if err := fl.Flush(); err != nil {
				s.flushErrors.Add(1)
				s.recordWriteFailure("flush", err)
			}
		}
		wSeq := s.writtenSeq.Load()
		if batchLastSeq > wSeq {
			wSeq = batchLastSeq
		}
		s.flushedSeq.Store(wSeq)
		s.flushedRecords.Store(s.writtenRecords.Load())
	}

	for {
		s.mu.Lock()
		for s.qCount == 0 && !s.closed && s.flushReqSeq <= s.flushedSeq.Load() && !s.syncReq {
			s.condNotEmpty.Wait()
		}

		if s.qCount > 0 {
			item := s.popLocked()
			s.condSpace.Signal()
			needFlushNow := s.qCount == 0 || s.flushReqSeq >= item.seq
			s.mu.Unlock()

			if s.asyncCfg.BatchBufferBytes > 0 {
				if len(s.batchBuf)+len(item.data) > s.asyncCfg.BatchBufferBytes && len(s.batchBuf) > 0 {
					flushBatch()
				}
				if len(item.data) >= s.asyncCfg.BatchBufferBytes {
					_ = s.writeFrameToUnderlying(item.data, item.seq)
					batchLastSeq = item.seq
					flushBatch()
				} else {
					s.batchBuf = append(s.batchBuf, item.data...)
					batchLastSeq = item.seq
					s.writtenSeq.Store(item.seq)
					s.writtenRecords.Add(1)
					if needFlushNow {
						flushBatch()
					}
				}
			} else {
				_ = s.writeFrameToUnderlying(item.data, item.seq)
				s.flushedSeq.Store(item.seq)
				s.flushedRecords.Store(s.writtenRecords.Load())
			}

			s.mu.Lock()
			s.condProgress.Broadcast()
			s.mu.Unlock()
			continue
		}

		// Queue is empty; check if flush or sync or close was requested.
		reqFlush := s.flushReqSeq > s.flushedSeq.Load()
		reqSync := s.syncReq
		s.syncReq = false
		closing := s.closed
		s.mu.Unlock()

		if reqFlush || closing {
			flushBatch()
			if reqFlush {
				s.mu.Lock()
				if s.flushReqSeq > s.flushedSeq.Load() {
					s.flushedSeq.Store(s.flushReqSeq)
				}
				s.mu.Unlock()
			}
		}
		if reqSync || closing {
			if syn, ok := s.writer.(syncer); ok {
				if err := syn.Sync(); err != nil {
					s.syncErrors.Add(1)
					s.recordWriteFailure("sync", err)
				} else {
					s.syncedSeq.Store(s.flushedSeq.Load())
					s.syncedRecords.Store(s.writtenRecords.Load())
				}
			}
		}

		s.mu.Lock()
		s.condProgress.Broadcast()
		done := s.closed && s.qCount == 0
		s.mu.Unlock()

		if done {
			return
		}
	}
}

func (s *managedSink) writeFrameToUnderlying(frame []byte, seq uint64) error {
	return s.writeRawBytes(frame, seq, 1)
}

func (s *managedSink) writeRawBytes(p []byte, seq uint64, recDelta uint64) error {
	if s.asyncCfg.WriteDeadline > 0 {
		if wd, ok := s.writer.(writeDeadliner); ok {
			_ = wd.SetWriteDeadline(time.Now().Add(s.asyncCfg.WriteDeadline))
			defer func() { _ = wd.SetWriteDeadline(time.Time{}) }()
		}
	}
	s.workerBlocked.Store(true)
	total := 0
	var writeErr error
	for total < len(p) {
		n, err := s.writer.Write(p[total:])
		if n > 0 {
			total += n
		}
		if err != nil {
			writeErr = err
			if total < len(p) && total > 0 {
				s.shortWrites.Add(1)
			}
			break
		}
		if n < len(p[total-n:]) {
			// Short write without error; record short write and continue remaining bytes.
			s.shortWrites.Add(1)
		}
		if n == 0 {
			s.shortWrites.Add(1)
			writeErr = io.ErrShortWrite
			break
		}
	}
	s.workerBlocked.Store(false)

	s.writtenBytes.Add(uint64(total))
	if writeErr != nil {
		s.writeErrors.Add(1)
		s.recordWriteFailure("write", writeErr)
		// Still advance writtenSeq watermark so Flush/Close barriers do not livelock on a failed record.
		s.writtenSeq.Store(seq)
		return writeErr
	}

	s.consecErrors.Store(0)
	if recDelta > 0 {
		s.writtenRecords.Add(recDelta)
	}
	s.writtenSeq.Store(seq)
	if rf, ok := s.writer.(*RotatingFileSink); ok && rf.cfg.SyncOnWrite {
		s.syncedSeq.Store(seq)
		s.syncedRecords.Store(s.writtenRecords.Load())
	}
	return nil
}

func (s *managedSink) recordWriteFailure(op string, err error) {
	if err == nil {
		return
	}
	s.consecErrors.Add(1)
	s.lastErrUnix.Store(time.Now().UnixNano())
	s.mu.Lock()
	s.lastErr = fmt.Sprintf("%s: %v", op, err)
	s.mu.Unlock()
	if s.onError != nil {
		s.onError(op, err)
	}
}

// Flush blocks until all records accepted prior to the Flush call have been
// drained from the queue, written, and flushed (and synced if the underlying
// writer supports Sync), or until ctx expires.
func (s *managedSink) Flush(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if !s.asyncCfg.Enabled {
		s.mu.Lock()
		defer s.mu.Unlock()
		if fl, ok := s.writer.(flusher); ok {
			if err := fl.Flush(); err != nil {
				s.flushErrors.Add(1)
				s.recordWriteFailure("flush", err)
				return err
			}
		}
		if syn, ok := s.writer.(syncer); ok {
			if err := syn.Sync(); err != nil {
				s.syncErrors.Add(1)
				s.recordWriteFailure("sync", err)
				return err
			}
			s.syncedSeq.Store(s.writtenSeq.Load())
			s.syncedRecords.Store(s.writtenRecords.Load())
		}
		return nil
	}

	s.mu.Lock()
	targetSeq := s.acceptedSeq.Load()
	s.flushReqSeq = targetSeq
	s.syncReq = s.supportsSync
	s.condNotEmpty.Signal()

	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.condProgress.Broadcast()
			s.mu.Unlock()
		case <-doneCh:
		}
	}()

	for s.flushedSeq.Load() < targetSeq && !s.closed {
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("%w: %v", ErrShutdownTimeout, err)
		}
		s.condProgress.Wait()
	}
	s.mu.Unlock()

	if err := ctx.Err(); err != nil && s.flushedSeq.Load() < targetSeq {
		return fmt.Errorf("%w: %v", ErrShutdownTimeout, err)
	}
	return nil
}

// Close initiates graceful shutdown of the sink, draining accepted records up to
// ctx's deadline, flushing buffers, syncing owned files, and closing the writer
// only if OwnWriter is true. Close is idempotent.
func (s *managedSink) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	alreadyClosed := s.closed
	s.closed = true
	targetSeq := s.acceptedSeq.Load()
	s.flushReqSeq = targetSeq
	s.syncReq = s.supportsSync
	s.condNotEmpty.Broadcast()
	s.condSpace.Broadcast()
	s.condProgress.Broadcast()
	s.mu.Unlock()

	if alreadyClosed {
		if s.asyncCfg.Enabled {
			select {
			case <-s.workerDone:
				return nil
			case <-ctx.Done():
				return fmt.Errorf("%w: %v", ErrShutdownTimeout, ctx.Err())
			}
		}
		return nil
	}

	var firstErr error
	if s.asyncCfg.Enabled {
		select {
		case <-s.workerDone:
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", ErrShutdownTimeout, ctx.Err())
		}
	} else {
		s.mu.Lock()
		if fl, ok := s.writer.(flusher); ok {
			if err := fl.Flush(); err != nil && firstErr == nil {
				s.flushErrors.Add(1)
				firstErr = err
			}
		}
		if syn, ok := s.writer.(syncer); ok {
			if err := syn.Sync(); err != nil && firstErr == nil {
				s.syncErrors.Add(1)
				firstErr = err
			} else if err == nil {
				s.syncedSeq.Store(s.writtenSeq.Load())
				s.syncedRecords.Store(s.writtenRecords.Load())
			}
		}
		s.mu.Unlock()
	}

	if s.ownWriter {
		if closer, ok := s.writer.(io.Closer); ok {
			if err := closer.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// Reopen delegates Reopen(ctx) to the underlying writer if it supports file reopening.
func (s *managedSink) Reopen(ctx context.Context) error {
	if err := s.Flush(ctx); err != nil {
		return err
	}
	if ro, ok := s.writer.(contextReopener); ok {
		return ro.Reopen(ctx)
	}
	return nil
}

func (s *managedSink) healthStatus() (SinkHealth, string, time.Time) {
	s.mu.Lock()
	closed := s.closed
	lastErr := s.lastErr
	s.mu.Unlock()

	var lastTime time.Time
	if ns := s.lastErrUnix.Load(); ns > 0 {
		lastTime = time.Unix(0, ns).UTC()
	}
	if closed {
		return HealthClosed, lastErr, lastTime
	}
	consec := s.consecErrors.Load()
	if consec >= 3 {
		return HealthUnhealthy, lastErr, lastTime
	}
	if consec > 0 || s.droppedRecords.Load() > 0 || s.rotationErrorsCount() > 0 {
		return HealthDegraded, lastErr, lastTime
	}
	return HealthOK, lastErr, lastTime
}

func (s *managedSink) rotationErrorsCount() uint64 {
	if rf, ok := s.writer.(*RotatingFileSink); ok {
		return rf.rotationErrors.Load() + rf.compressErrors.Load() + rf.deleteErrors.Load()
	}
	return 0
}
