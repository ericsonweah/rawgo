package concurrency

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkStealingPoolZeroGoroutinesOnConstructAndForkJoinStealing(t *testing.T) {
	before := runtime.NumGoroutine()
	pool, err := NewWorkStealingPool(WorkStealingConfig{
		Name:           "ws-test",
		Workers:        4,
		LocalDequeSize: 32,
		MaxGlobalQueue: 256,
	})
	if err != nil {
		t.Fatalf("NewWorkStealingPool: %v", err)
	}
	if got := runtime.NumGoroutine(); got > before+1 {
		t.Fatalf("NewWorkStealingPool leaked goroutines before Start(): before=%d after=%d", before, got)
	}
	if err := pool.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = pool.Shutdown(context.Background()) }()

	ctx := context.Background()
	// Recursive parallel Fibonacci via nested SubmitWorkStealingValue exercises both
	// local worker LIFO deque pushes and sibling FIFO work stealing without deadlocking!
	var parFib func(c context.Context, n int) (int, error)
	parFib = func(c context.Context, n int) (int, error) {
		if n <= 2 {
			return 1, nil
		}
		var left int
		var leftErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			left, leftErr = SubmitWorkStealingValue(c, pool, func(subCtx context.Context) (int, error) {
				return parFib(subCtx, n-1)
			})
		}()
		right, rightErr := SubmitWorkStealingValue(c, pool, func(subCtx context.Context) (int, error) {
			return parFib(subCtx, n-2)
		})
		wg.Wait()
		if leftErr != nil {
			return 0, leftErr
		}
		if rightErr != nil {
			return 0, rightErr
		}
		return left + right, nil
	}

	got, err := SubmitWorkStealingValue(ctx, pool, func(subCtx context.Context) (int, error) {
		return parFib(subCtx, 11) // Fib(11) = 89
	})
	if err != nil || got != 89 {
		t.Fatalf("parFib(11) = (%d, %v), want (89, nil)", got, err)
	}

	snap := pool.Snapshot()
	if snap.Completed == 0 || (snap.LocalPops+snap.PeerSteals+snap.GlobalPops) == 0 {
		t.Fatalf("unexpected WorkStealingSnapshot: %+v", snap)
	}

	// Panic inside worker must return *PanicError and keep pool healthy
	pErr := pool.Submit(ctx, func(context.Context) error {
		panic("boom-ws")
	})
	if !errors.Is(pErr, ErrTaskPanicked) {
		t.Fatalf("expected ErrTaskPanicked, got %v", pErr)
	}
	if err := pool.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestAgingPriorityQueuePreventsLowPriorityStarvation(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	q := NewAgingPriorityQueue[string](AgingPriorityConfig{
		MaxItems:         64,
		AgingBoostWindow: 10 * time.Millisecond,
		Now:              func() time.Time { return now },
	})

	if !q.Push("low-batch-job", PriorityLow) {
		t.Fatal("Push low failed")
	}
	// Advance clock by 35ms -> low-batch-job gains +3 boost (effective priority = 3 > PriorityHigh = 2!)
	now = now.Add(35 * time.Millisecond)
	q.Push("fresh-high-1", PriorityHigh)
	q.Push("fresh-high-2", PriorityHigh)

	first, eff, ok := q.Pop()
	if !ok || first != "low-batch-job" || eff != 3 {
		t.Fatalf("expected aged low-batch-job first with eff=3, got item=%q eff=%d ok=%v", first, eff, ok)
	}
	second, _, _ := q.Pop()
	third, _, _ := q.Pop()
	if second != "fresh-high-1" || third != "fresh-high-2" {
		t.Fatalf("unexpected FIFO tie-break order: %q, %q", second, third)
	}
}

func TestRunNurseryFailFastPanicRecoveryAndZeroOrphans(t *testing.T) {
	var activeChildren atomic.Int32
	var maxObserved atomic.Int32

	errBoom := errors.New("child-failed")
	err := RunNursery(context.Background(), NurseryConfig{
		Name:           "test-nursery",
		MaxConcurrency: 3,
	}, func(n *Nursery) error {
		for i := 0; i < 8; i++ {
			idx := i
			n.Go(func(ctx context.Context) error {
				cur := activeChildren.Add(1)
				defer activeChildren.Add(-1)
				for {
					prev := maxObserved.Load()
					if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
						break
					}
				}
				if idx == 2 {
					return errBoom
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(200 * time.Millisecond):
					return nil
				}
			})
		}
		return nil
	})

	if !errors.Is(err, errBoom) {
		t.Fatalf("RunNursery error = %v, want %v", err, errBoom)
	}
	if activeChildren.Load() != 0 {
		t.Fatalf("RunNursery returned with %d active child goroutines!", activeChildren.Load())
	}
	if maxObserved.Load() > 3 {
		t.Fatalf("MaxConcurrency=3 violated: observed %d", maxObserved.Load())
	}

	// Panic recovery in CollectAllErrors mode
	allErr := RunNursery(context.Background(), NurseryConfig{
		Name:             "panic-nursery",
		CollectAllErrors: true,
	}, func(n *Nursery) error {
		n.Go(func(context.Context) error { panic("nursery-panic") })
		n.Go(func(context.Context) error { return errBoom })
		return nil
	})
	if !errors.Is(allErr, ErrTaskPanicked) || !errors.Is(allErr, errBoom) {
		t.Fatalf("expected joined ErrTaskPanicked + errBoom, got %v", allErr)
	}
}

func BenchmarkWorkStealingPoolSubmit(b *testing.B) {
	pool, _ := NewWorkStealingPool(WorkStealingConfig{
		Workers:        runtime.GOMAXPROCS(0),
		LocalDequeSize: 128,
		MaxGlobalQueue: 4096,
	})
	_ = pool.Start()
	defer func() { _ = pool.Shutdown(context.Background()) }()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = pool.Submit(ctx, func(context.Context) error { return nil })
		}
	})
}

func BenchmarkAgingPriorityQueuePushPop(b *testing.B) {
	q := NewAgingPriorityQueue[int](AgingPriorityConfig{
		MaxItems:         4096,
		AgingBoostWindow: 25 * time.Millisecond,
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q.Push(i, TaskPriority(i&3))
		_, _, _ = q.Pop()
	}
}

func BenchmarkRunNursery4Tasks(b *testing.B) {
	ctx := context.Background()
	cfg := NurseryConfig{Name: "bench"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = RunNursery(ctx, cfg, func(n *Nursery) error {
			for k := 0; k < 4; k++ {
				n.Go(func(context.Context) error { return nil })
			}
			return nil
		})
	}
}
