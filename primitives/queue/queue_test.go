package queue_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/primitives/queue"
)

func TestQueueRetriesDeadLetterCapacityDedupAndRestartRecovery(t *testing.T) {
	storageFile := filepath.Join(t.TempDir(), "jobs.json")
	q, err := queue.New(queue.Options{
		StoragePath:       storageFile,
		MaxPending:        3,
		DefaultMaxRetries: 2,
		RetryBackoff:      5 * time.Millisecond,
		PollInterval:      10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()

	var flakyAttempts atomic.Int32
	q.Register("flaky.export", func(ctx context.Context, job queue.Job) error {
		n := flakyAttempts.Add(1)
		if n == 1 {
			return errors.New("temporary network glitch")
		}
		return nil
	})
	q.Register("always.fail", func(ctx context.Context, job queue.Job) error {
		return errors.New("permanent upstream error")
	})

	// 1. Enqueue with DedupKey prevents duplicate active submissions
	j1, err := q.Enqueue(ctx, queue.Job{
		Type:     "flaky.export",
		DedupKey: "export:project-1",
		Payload:  map[string]string{"project": "p-1"},
	})
	if err != nil {
		t.Fatalf("Enqueue j1: %v", err)
	}
	if _, err := q.Enqueue(ctx, queue.Job{Type: "flaky.export", DedupKey: "export:project-1"}); !errors.Is(err, queue.ErrDuplicateJob) {
		t.Errorf("expected ErrDuplicateJob, got %v", err)
	}

	// 2. Enqueue failing job and one more job to reach MaxPending=3
	jFail, err := q.Enqueue(ctx, queue.Job{Type: "always.fail", MaxAttempts: 2})
	if err != nil {
		t.Fatalf("Enqueue jFail: %v", err)
	}
	_, err = q.Enqueue(ctx, queue.Job{Type: "flaky.export", DedupKey: "export:project-2"})
	if err != nil {
		t.Fatalf("Enqueue 3rd job: %v", err)
	}
	// 4th pending job must fail with ErrQueueCapacityExceeded
	if _, err := q.Enqueue(ctx, queue.Job{Type: "flaky.export"}); !errors.Is(err, queue.ErrQueueCapacityExceeded) {
		t.Errorf("expected ErrQueueCapacityExceeded, got %v", err)
	}

	// 3. Start workers and wait for processing + retries
	q.StartWorkers(ctx, 2)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got1, _ := q.Get(j1.ID)
		gotFail, _ := q.Get(jFail.ID)
		if got1.Status == queue.StatusCompleted && gotFail.Status == queue.StatusFailed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	shutCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := q.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// 4. Reopen queue from disk and verify durable state persisted
	q2, err := queue.New(queue.Options{StoragePath: storageFile})
	if err != nil {
		t.Fatalf("reopen queue: %v", err)
	}
	got1, ok := q2.Get(j1.ID)
	if !ok || got1.Status != queue.StatusCompleted || got1.Attempts != 2 {
		t.Errorf("persisted j1 = %+v, want completed after 2 attempts", got1)
	}
	gotFail, ok := q2.Get(jFail.ID)
	if !ok || gotFail.Status != queue.StatusFailed || gotFail.Attempts != 2 {
		t.Errorf("persisted jFail = %+v, want failed after 2 attempts", gotFail)
	}
}

func TestSchedulerDueExecutionAndOverlapPrevention(t *testing.T) {
	sched := queue.NewScheduler()
	ctx := context.Background()

	blockCh := make(chan struct{})
	startedCh := make(chan struct{}, 1)
	err := sched.Register(queue.ScheduledTask{
		Name:          "slow.cleanup",
		Interval:      20 * time.Millisecond,
		SkipIfRunning: true,
		Fn: func(ctx context.Context) error {
			select {
			case startedCh <- struct{}{}:
			default:
			}
			<-blockCh
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	t0 := time.Now().UTC().Add(25 * time.Millisecond)
	// First tick launches the slow task asynchronously
	sched.Tick(ctx, t0, true)
	<-startedCh

	// Second tick while first run is still blocked must skip due to overlap
	sched.Tick(ctx, t0.Add(25*time.Millisecond), true)

	close(blockCh)
	shutCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = sched.Shutdown(shutCtx)

	// Wait briefly for goroutine to record stats
	time.Sleep(10 * time.Millisecond)
	stats := sched.Stats()
	if len(stats) != 1 {
		t.Fatalf("len(stats) = %d, want 1", len(stats))
	}
	if stats[0].Runs != 1 || stats[0].SkippedOverlap != 1 {
		t.Errorf("stats = %+v, want Runs=1 SkippedOverlap=1", stats[0])
	}
}
