package unified

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"time"
)

// CPUExecutionConfig configures a bounded CPUExecutionBudget for isolating CPU-intensive
// work (hashing, compression, serialization, analytics, image/data transforms) from
// interactive HTTP, WebSocket, TCP, and UDP network I/O loops.
type CPUExecutionConfig struct {
	// MaxConcurrent caps simultaneous CPU-intensive tasks.
	// When <= 0, defaults to max(runtime.GOMAXPROCS(0)-1, 1), reserving at least one
	// scheduler P on multi-core hosts for low-latency network I/O and control frames.
	MaxConcurrent int

	// MaxQueued bounds how many callers may wait in line when all MaxConcurrent slots are busy.
	// When == 0, defaults to 2 * MaxConcurrent. Set < 0 to disable queuing (immediate fail-fast).
	MaxQueued int

	// QueueTimeout bounds how long a queued caller waits for a CPU slot before failing fast
	// with ErrCPUExecutionOverloaded. When == 0, defaults to 250ms. Set < 0 for non-blocking admission.
	QueueTimeout time.Duration

	// TaskTimeout optionally enforces a maximum per-task execution duration once admitted
	// (0 relies on the caller's context deadline).
	TaskTimeout time.Duration
}

// DefaultCPUExecutionConfig returns a GOMAXPROCS-derived CPUExecutionConfig suitable
// for mixed I/O + compute multiprotocol servers.
func DefaultCPUExecutionConfig() CPUExecutionConfig {
	procs := runtime.GOMAXPROCS(0)
	maxConc := 1
	if procs > 1 {
		maxConc = procs - 1
	}
	return CPUExecutionConfig{
		MaxConcurrent: maxConc,
		MaxQueued:     maxConc * 2,
		QueueTimeout:  250 * time.Millisecond,
	}
}

func normalizeCPUExecutionConfig(cfg CPUExecutionConfig) CPUExecutionConfig {
	if cfg.MaxConcurrent <= 0 {
		procs := runtime.GOMAXPROCS(0)
		if procs > 1 {
			cfg.MaxConcurrent = procs - 1
		} else {
			cfg.MaxConcurrent = 1
		}
	}
	if cfg.MaxQueued == 0 {
		cfg.MaxQueued = cfg.MaxConcurrent * 2
	}
	if cfg.QueueTimeout == 0 {
		cfg.QueueTimeout = 250 * time.Millisecond
	}
	return cfg
}

// CPUExecutionSnapshot reports point-in-time counters for a CPUExecutionBudget.
type CPUExecutionSnapshot struct {
	MaxConcurrent int    `json:"max_concurrent"`
	MaxQueued     int    `json:"max_queued"`
	ActiveCPU     int64  `json:"active_cpu"`
	QueuedCPU     int64  `json:"queued_cpu"`
	CompletedCPU  uint64 `json:"completed_cpu"`
	RejectedCPU   uint64 `json:"rejected_cpu"`
	CancelledCPU  uint64 `json:"cancelled_cpu"`
}

// CPUExecutionBudget enforces bounded concurrency, bounded queue depth, queue admission
// timeouts, and cooperative context cancellation for CPU-heavy tasks without spawning
// idle background worker goroutines on construction.
//
// Cooperative cancellation contract:
//   - Before queuing and while waiting in the bounded queue, cancellation of ctx immediately
//     aborts admission, increments CancelledCPU, and returns ctx.Err() without running fn.
//   - Once fn(ctx) begins executing on a Go goroutine, Go does not forcibly kill arbitrary
//     user goroutines mid-instruction; long loops inside fn(ctx) should periodically check
//     ctx.Err() (cooperative cancellation checkpoints) to release their CPU slot promptly.
type CPUExecutionBudget struct {
	cfg      CPUExecutionConfig
	execSem  chan struct{}
	queueSem chan struct{}

	active    atomic.Int64
	queued    atomic.Int64
	completed atomic.Uint64
	rejected  atomic.Uint64
	cancelled atomic.Uint64
}

// NewCPUExecutionBudget constructs a reusable CPUExecutionBudget without starting any goroutines.
func NewCPUExecutionBudget(cfg CPUExecutionConfig) *CPUExecutionBudget {
	norm := normalizeCPUExecutionConfig(cfg)
	var qSem chan struct{}
	if norm.MaxQueued > 0 && norm.QueueTimeout >= 0 {
		qSem = make(chan struct{}, norm.MaxQueued)
	}
	return &CPUExecutionBudget{
		cfg:      norm,
		execSem:  make(chan struct{}, norm.MaxConcurrent),
		queueSem: qSem,
	}
}

// Config returns the normalized configuration of the CPUExecutionBudget.
func (b *CPUExecutionBudget) Config() CPUExecutionConfig {
	if b == nil {
		return DefaultCPUExecutionConfig()
	}
	return b.cfg
}

// Snapshot returns an atomic point-in-time snapshot of CPU budget utilization and outcomes.
func (b *CPUExecutionBudget) Snapshot() CPUExecutionSnapshot {
	if b == nil {
		return CPUExecutionSnapshot{}
	}
	maxQ := b.cfg.MaxQueued
	if maxQ < 0 {
		maxQ = 0
	}
	return CPUExecutionSnapshot{
		MaxConcurrent: b.cfg.MaxConcurrent,
		MaxQueued:     maxQ,
		ActiveCPU:     b.active.Load(),
		QueuedCPU:     b.queued.Load(),
		CompletedCPU:  b.completed.Load(),
		RejectedCPU:   b.rejected.Load(),
		CancelledCPU:  b.cancelled.Load(),
	}
}

// Execute runs fn within the bounded CPU execution budget, enforcing queue depth,
// QueueTimeout, and pre-admission / cooperative context cancellation.
func (b *CPUExecutionBudget) Execute(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return nil
	}
	if b == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fn(ctx)
	}

	// Pre-queue cancellation check.
	if err := ctx.Err(); err != nil {
		b.cancelled.Add(1)
		return err
	}

	admitted := false
	if b.queued.Load() == 0 {
		select {
		case b.execSem <- struct{}{}:
			if err := ctx.Err(); err != nil {
				<-b.execSem
				b.cancelled.Add(1)
				return err
			}
			admitted = true
		default:
		}
	}

	if !admitted {
		if b.queueSem == nil || b.cfg.QueueTimeout < 0 {
			b.rejected.Add(1)
			return ErrCPUExecutionOverloaded
		}
		select {
		case b.queueSem <- struct{}{}:
		default:
			b.rejected.Add(1)
			return ErrCPUExecutionOverloaded
		}

		b.queued.Add(1)
		timer := time.NewTimer(b.cfg.QueueTimeout)
		select {
		case b.execSem <- struct{}{}:
			timer.Stop()
			b.queued.Add(-1)
			<-b.queueSem
			if err := ctx.Err(); err != nil {
				<-b.execSem
				b.cancelled.Add(1)
				return err
			}
		case <-ctx.Done():
			timer.Stop()
			b.queued.Add(-1)
			<-b.queueSem
			b.cancelled.Add(1)
			return ctx.Err()
		case <-timer.C:
			b.queued.Add(-1)
			<-b.queueSem
			b.rejected.Add(1)
			return ErrCPUExecutionOverloaded
		}
	}

	b.active.Add(1)
	defer func() {
		b.active.Add(-1)
		<-b.execSem
	}()

	runCtx := ctx
	var cancel context.CancelFunc
	if b.cfg.TaskTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, b.cfg.TaskTimeout)
		defer cancel()
	}

	err := fn(runCtx)
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || runCtx.Err() != nil) {
		b.cancelled.Add(1)
		return err
	}
	b.completed.Add(1)
	return err
}
