package concurrency

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"
)

func FuzzBudgetReservations(f *testing.F) {
	f.Add(uint16(32), []byte{1, 5, 16, 33, 0, 8, 4, 2, 12, 7})
	f.Add(uint16(10), []byte{10, 10, 10, 1, 2, 3, 4, 5})
	f.Fuzz(func(t *testing.T, rawCap uint16, ops []byte) {
		capVal := int64(rawCap%128) + 1
		b, err := NewBudget(BudgetConfig{
			Name:       "fuzz-budget",
			Capacity:   capVal,
			MaxWaiters: 8,
			Fairness:   FairnessOpportunistic,
		})
		if err != nil {
			t.Fatalf("NewBudget failed: %v", err)
		}

		var held []*Lease
		for i, op := range ops {
			weight := int64(op%64) - 4 // includes <= 0 and > capVal cases
			switch i % 3 {
			case 0:
				l, err := b.TryAcquire(weight)
				if err == nil && l != nil {
					held = append(held, l)
				}
			case 1:
				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Microsecond)
				l, err := b.Acquire(ctx, weight)
				cancel()
				if err == nil && l != nil {
					held = append(held, l)
				}
			case 2:
				if len(held) > 0 {
					last := held[len(held)-1]
					held = held[:len(held)-1]
					if op%2 == 0 && last.Weight() > 1 {
						_ = last.Shrink(last.Weight() / 2)
					}
					if op%4 == 0 {
						if tr, err := last.Transfer(); err == nil {
							_ = last.Release() // must be no-op
							tr.Release()
							continue
						}
					}
					last.Release()
				}
			}
		}

		for _, l := range held {
			l.Release()
		}
		if b.Reserved() != 0 {
			t.Fatalf("budget leaked reservation: reserved=%d capacity=%d", b.Reserved(), capVal)
		}
	})
}

func FuzzExecutorSubmissionsAndShutdown(f *testing.F) {
	f.Add(uint8(2), uint8(4), []byte{1, 2, 3, 4, 5, 6, 7, 8})
	f.Add(uint8(4), uint8(0), []byte{0, 1, 0, 2, 3, 1})
	f.Fuzz(func(t *testing.T, workersRaw uint8, queueRaw uint8, actions []byte) {
		workers := int(workersRaw%4) + 1
		queueCap := int(queueRaw % 8)
		exec, err := NewExecutor(ExecutorConfig{
			Name:          "fuzz-exec",
			MaxWorkers:    workers,
			QueueCapacity: queueCap,
			MaxWaiters:    4,
		})
		if err != nil {
			t.Fatalf("NewExecutor failed: %v", err)
		}

		var futures []*Future[struct{}]
		for _, act := range actions {
			switch act % 4 {
			case 0:
				fut, err := exec.TrySubmit(context.Background(), func(ctx context.Context) error {
					return nil
				})
				if err == nil {
					futures = append(futures, fut)
				}
			case 1:
				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Microsecond)
				fut, err := exec.Submit(ctx, func(runCtx context.Context) error {
					return nil
				})
				cancel()
				if err == nil {
					futures = append(futures, fut)
				}
			case 2:
				if len(futures) > 0 {
					futures[len(futures)-1].Cancel()
				}
			case 3:
				_, _ = exec.TrySubmit(context.Background(), func(ctx context.Context) error {
					panic("fuzz panic")
				})
			}
		}

		rep, err := exec.Shutdown(context.Background())
		if err != nil || !rep.Clean {
			t.Fatalf("Shutdown failed: rep=%+v err=%v", rep, err)
		}
	})
}

// BenchmarkComparativeShortTasksExecutor compares Executor short-task execution against
// an equivalent bounded stdlib channel + WaitGroup semaphore per task.
func BenchmarkComparativeShortTasksExecutor(b *testing.B) {
	workers := runtime.GOMAXPROCS(0)
	exec, _ := NewExecutor(ExecutorConfig{
		Name:          "bench-short",
		MaxWorkers:    workers,
		QueueCapacity: workers * 4,
	})
	_ = exec.PrestartWorkers(workers)
	defer func() {
		_, _ = exec.Shutdown(context.Background())
	}()

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			fut, err := exec.Submit(ctx, func(runCtx context.Context) error {
				return nil
			})
			if err != nil {
				b.Fatalf("Submit failed: %v", err)
			}
			_, _ = fut.Wait(ctx)
		}
	})
}

func BenchmarkComparativeShortTasksWithHooks(b *testing.B) {
	workers := runtime.GOMAXPROCS(0)
	exec, _ := NewExecutor(ExecutorConfig{
		Name:          "bench-hooks",
		MaxWorkers:    workers,
		QueueCapacity: workers * 4,
		Hooks: Hooks{
			OnAccept:   func(ev TaskEvent) {},
			OnStart:    func(ev TaskEvent) {},
			OnComplete: func(ev TaskEvent) {},
		},
	})
	_ = exec.PrestartWorkers(workers)
	defer func() {
		_, _ = exec.Shutdown(context.Background())
	}()

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			fut, err := exec.Submit(ctx, func(runCtx context.Context) error {
				return nil
			})
			if err != nil {
				b.Fatalf("Submit failed: %v", err)
			}
			_, _ = fut.Wait(ctx)
		}
	})
}

func BenchmarkComparativeShortTasksStdlibSemaphoreSpawn(b *testing.B) {
	workers := runtime.GOMAXPROCS(0)
	sem := make(chan struct{}, workers)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			sem <- struct{}{}
			done := make(chan error, 1)
			go func() {
				defer func() { <-sem }()
				done <- nil
			}()
			<-done
		}
	})
}

func BenchmarkBudgetAcquireReleaseContended(b *testing.B) {
	budget, _ := NewBudget(BudgetConfig{
		Name:     "contended-budget",
		Capacity: int64(runtime.GOMAXPROCS(0) * 2),
		Fairness: FairnessFIFO,
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			lease, err := budget.Acquire(ctx, 1)
			if err != nil {
				b.Fatalf("Acquire failed: %v", err)
			}
			lease.Release()
		}
	})
}

func BenchmarkPipelineOrderedVsUnordered1000Items(b *testing.B) {
	items := make([]int, 1000)
	for i := range items {
		items[i] = i
	}

	b.Run("Unordered", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := context.Background()
			src := SourceFromSlice(ctx, items, 64)
			out, h, _ := RunStage(ctx, src, StageConfig{
				Name:         "unordered",
				Workers:      4,
				OutputBuffer: 64,
				Order:        OrderUnordered,
			}, func(ctx context.Context, v int) (int, error) {
				// Simulate light CPU work (sum 1..16).
				s := v
				for k := 0; k < 16; k++ {
					s += k
				}
				return s, nil
			})
			for range out {
			}
			_ = h.Wait(ctx)
		}
	})

	b.Run("OrderedPreserveInput", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := context.Background()
			src := SourceFromSlice(ctx, items, 64)
			out, h, _ := RunStage(ctx, src, StageConfig{
				Name:             "ordered",
				Workers:          4,
				OutputBuffer:     64,
				Order:            OrderPreserveInput,
				MaxReorderBuffer: 32,
			}, func(ctx context.Context, v int) (int, error) {
				s := v
				for k := 0; k < 16; k++ {
					s += k
				}
				return s, nil
			})
			for range out {
			}
			_ = h.Wait(ctx)
		}
	})

	b.Run("StdlibManualFanOutJoin", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			in := make(chan int, 64)
			out := make(chan int, 64)
			go func() {
				for _, it := range items {
					in <- it
				}
				close(in)
			}()
			var wg sync.WaitGroup
			for w := 0; w < 4; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for v := range in {
						s := v
						for k := 0; k < 16; k++ {
							s += k
						}
						out <- s
					}
				}()
			}
			go func() {
				wg.Wait()
				close(out)
			}()
			for range out {
			}
		}
	})
}
