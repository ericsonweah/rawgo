package queue_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/queue"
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

func TestCronExpressionParsingAndScheduledTaskExecution(t *testing.T) {
	// 1. Every 15 minutes ("*/15 * * * *")
	c1, err := queue.ParseCron("*/15 * * * *")
	if err != nil {
		t.Fatalf("ParseCron(*/15 * * * *): %v", err)
	}
	base := time.Date(2026, 11, 2, 10, 7, 30, 0, time.UTC)
	next := c1.Next(base)
	want := time.Date(2026, 11, 2, 10, 15, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Errorf("Next(%v) = %v, want %v", base, next, want)
	}

	// 2. Weekdays at 09:30 ("30 9 * * 1-5")
	c2, err := queue.ParseCron("30 9 * * 1-5")
	if err != nil {
		t.Fatalf("ParseCron(30 9 * * 1-5): %v", err)
	}
	// 2026-11-01 is Sunday (Weekday 0) -> next should be Monday 2026-11-02 09:30 UTC
	sun := time.Date(2026, 11, 1, 14, 0, 0, 0, time.UTC)
	nextWeekday := c2.Next(sun)
	wantMon := time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)
	if !nextWeekday.Equal(wantMon) {
		t.Errorf("Next(%v) = %v, want %v", sun, nextWeekday, wantMon)
	}

	// 3. Invalid cron expressions must return an error
	for _, bad := range []string{"* * *", "60 * * * *", "* 25 * * *", "* * 0 * *", "* * * 13 *"} {
		if _, err := queue.ParseCron(bad); err == nil {
			t.Errorf("expected error for invalid cron %q", bad)
		}
	}

	// 4. Register cron-scheduled task on Scheduler with Jitter and trigger via Tick
	sched := queue.NewScheduler()
	var ran atomic.Int32
	if err := sched.Register(queue.ScheduledTask{
		Name:   "cron.digest",
		Cron:   "*/5 * * * *",
		Jitter: 10 * time.Millisecond,
		Fn: func(ctx context.Context) error {
			ran.Add(1)
			return nil
		},
	}); err != nil {
		t.Fatalf("Register cron task: %v", err)
	}
	sched.Tick(context.Background(), time.Now().UTC().Add(10*time.Minute), false)
	if ran.Load() != 1 {
		t.Errorf("cron task runs = %d, want 1", ran.Load())
	}
	st := sched.Stats()
	if len(st) != 1 || st[0].Cron != "*/5 * * * *" {
		t.Errorf("unexpected cron task stats: %+v", st)
	}
}

func TestRawGoQueuePillar1PriorityOrderingNamedQueuesPauseResumeAndPermanentErrors(t *testing.T) {
	ctx := context.Background()
	q, err := queue.New(queue.Options{
		MaxPending:         100,
		DefaultMaxRetries:  4,
		RetryBackoff:       5 * time.Millisecond,
		ExponentialBackoff: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var executionOrder []string
	var mu sync.Mutex
	q.Register("work.item", func(ctx context.Context, job queue.Job) error {
		mu.Lock()
		executionOrder = append(executionOrder, job.Payload["label"])
		mu.Unlock()
		return nil
	})
	q.Register("work.permfail", func(ctx context.Context, job queue.Job) error {
		return queue.PermanentError(errors.New("unrecoverable schema mismatch"))
	})

	// 1. Enqueue Low, Default, and Critical priority jobs -> must execute Critical, Default, Low
	_, _ = q.Enqueue(ctx, queue.Job{Type: "work.item", Priority: queue.PriorityLow, Payload: map[string]string{"label": "low"}})
	_, _ = q.Enqueue(ctx, queue.Job{Type: "work.item", Priority: queue.PriorityDefault, Payload: map[string]string{"label": "default"}})
	_, _ = q.Enqueue(ctx, queue.Job{Type: "work.item", Priority: queue.PriorityCritical, Payload: map[string]string{"label": "critical"}})

	for i := 0; i < 3; i++ {
		if ran, err := q.ProcessNext(ctx); err != nil || !ran {
			t.Fatalf("ProcessNext %d: ran=%v, err=%v", i, ran, err)
		}
	}
	if len(executionOrder) != 3 || executionOrder[0] != "critical" || executionOrder[1] != "default" || executionOrder[2] != "low" {
		t.Fatalf("priority execution order = %v, want [critical default low]", executionOrder)
	}

	// 2. Named queues + PauseQueue / ResumeQueue
	q.PauseQueue("exports")
	_, _ = q.Enqueue(ctx, queue.Job{Type: "work.item", Queue: "exports", Priority: queue.PriorityCritical, Payload: map[string]string{"label": "paused-export"}})
	_, _ = q.Enqueue(ctx, queue.Job{Type: "work.item", Queue: "billing", Priority: queue.PriorityDefault, Payload: map[string]string{"label": "active-billing"}})

	// Only billing should run while exports is paused
	_, _ = q.ProcessNext(ctx)
	if ran, _ := q.ProcessNext(ctx); ran {
		t.Fatal("expected paused exports queue to be skipped")
	}
	q.ResumeQueue("exports")
	if ran, _ := q.ProcessNext(ctx); !ran {
		t.Fatal("expected resumed exports queue to process job")
	}

	// 3. PermanentError short-circuits retries on attempt 1 even though MaxAttempts=4
	permJob, _ := q.Enqueue(ctx, queue.Job{Type: "work.permfail", MaxAttempts: 4})
	_, _ = q.ProcessNext(ctx)
	gotPerm, _ := q.Get(permJob.ID)
	if gotPerm.Status != queue.StatusFailed || gotPerm.Attempts != 1 {
		t.Fatalf("PermanentError job = %+v, want StatusFailed after 1 attempt", gotPerm)
	}
}

type sendInvoiceJob struct {
	InvoiceID string `json:"invoice_id"`
	AmountCts int64  `json:"amount_cts"`
}

func (sendInvoiceJob) JobType() string { return "billing.send_invoice" }

func TestRawGoQueuePillar2TypedJobsMiddlewaresAndProgressReporting(t *testing.T) {
	ctx := context.Background()
	q, err := queue.New(queue.Options{MaxPending: 100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var mwCalls atomic.Int32
	q.Use(func(next queue.HandlerFunc) queue.HandlerFunc {
		return func(ctx context.Context, job queue.Job) error {
			mwCalls.Add(1)
			return next(ctx, job)
		}
	})
	q.Use(queue.WithoutOverlapping(func(j queue.Job) string {
		return j.Type
	}, 10*time.Millisecond))

	var received sendInvoiceJob
	var progressObserved atomic.Int32
	q.SetObserver(func(ctx context.Context, eventName string, meta map[string]any) {
		if eventName == "queue.job.progress" {
			progressObserved.Add(1)
		}
	})

	queue.RegisterTyped(q, "billing.send_invoice", func(ctx context.Context, payload sendInvoiceJob, job queue.Job) error {
		queue.ReportProgress(ctx, 50, "rendering PDF")
		queue.Touch(ctx)
		received = payload
		return nil
	})

	dispatched, err := queue.DispatchStruct(ctx, q, sendInvoiceJob{
		InvoiceID: "INV-2026-001",
		AmountCts: 49900,
	}, queue.WithQueue("billing"), queue.WithPriority(queue.PriorityHigh))
	if err != nil {
		t.Fatalf("DispatchStruct: %v", err)
	}

	if ran, err := q.ProcessNextFromQueues(ctx, "billing"); err != nil || !ran {
		t.Fatalf("ProcessNextFromQueues(billing): ran=%v, err=%v", ran, err)
	}

	if received.InvoiceID != "INV-2026-001" || received.AmountCts != 49900 {
		t.Fatalf("received typed payload = %+v", received)
	}
	if mwCalls.Load() != 1 || progressObserved.Load() != 1 {
		t.Fatalf("mwCalls=%d, progressObserved=%d; want 1, 1", mwCalls.Load(), progressObserved.Load())
	}
	completed, _ := q.Get(dispatched.ID)
	if completed.Status != queue.StatusCompleted || completed.Progress != 100 {
		t.Fatalf("completed typed job = %+v", completed)
	}
}

func TestRawGoQueuePillar3SequentialChainsAndFanOutFanInBatches(t *testing.T) {
	ctx := context.Background()
	q, err := queue.New(queue.Options{MaxPending: 100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var stepsRan []string
	var mu sync.Mutex
	q.Register("pipeline.step", func(ctx context.Context, job queue.Job) error {
		mu.Lock()
		stepsRan = append(stepsRan, job.Payload["step"])
		mu.Unlock()
		return nil
	})

	// 1. Sequential Job Chain: step-1 -> step-2 -> step-3
	chain := q.NewChain(
		queue.Job{Type: "pipeline.step", Payload: map[string]string{"step": "extract"}},
		queue.Job{Type: "pipeline.step", Payload: map[string]string{"step": "transform"}},
		queue.Job{Type: "pipeline.step", Payload: map[string]string{"step": "load"}},
	)
	if _, err := chain.Dispatch(ctx); err != nil {
		t.Fatalf("chain.Dispatch: %v", err)
	}

	// Initially only "extract" is in the queue; each ProcessNext enqueues the next step
	for i := 0; i < 3; i++ {
		if ran, err := q.ProcessNext(ctx); err != nil || !ran {
			t.Fatalf("chain step %d ProcessNext: ran=%v, err=%v", i, ran, err)
		}
	}
	if len(stepsRan) != 3 || stepsRan[0] != "extract" || stepsRan[1] != "transform" || stepsRan[2] != "load" {
		t.Fatalf("chain stepsRan = %v, want [extract transform load]", stepsRan)
	}

	// 2. Fan-Out / Fan-In Job Batch with Then and Finally callbacks
	var thenCalled, finallyCalled atomic.Bool
	batchState, err := q.NewBatch("nightly-reports",
		queue.Job{Type: "pipeline.step", Payload: map[string]string{"step": "shard-1"}},
		queue.Job{Type: "pipeline.step", Payload: map[string]string{"step": "shard-2"}},
		queue.Job{Type: "pipeline.step", Payload: map[string]string{"step": "shard-3"}},
	).Then(func(ctx context.Context, b queue.BatchState) error {
		thenCalled.Store(true)
		return nil
	}).Finally(func(ctx context.Context, b queue.BatchState) error {
		finallyCalled.Store(true)
		return nil
	}).Dispatch(ctx)
	if err != nil {
		t.Fatalf("batch.Dispatch: %v", err)
	}

	for i := 0; i < 3; i++ {
		_, _ = q.ProcessNext(ctx)
	}

	finalBatch, ok := q.GetBatch(batchState.ID)
	if !ok || !finalBatch.Finished || finalBatch.CompletedJobs != 3 || finalBatch.ProgressPct != 100 {
		t.Fatalf("finalBatch = %+v, ok=%v", finalBatch, ok)
	}
	if !thenCalled.Load() || !finallyCalled.Load() {
		t.Fatalf("expected Then and Finally callbacks to fire, got then=%v finally=%v", thenCalled.Load(), finallyCalled.Load())
	}
}

func TestRawGoQueuePillar4DeadLetterQueueReplayCancelPurgeAndStats(t *testing.T) {
	ctx := context.Background()
	q, err := queue.New(queue.Options{MaxPending: 100, DefaultMaxRetries: 1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var shouldSucceed atomic.Bool
	q.Register("webhook.deliver", func(ctx context.Context, job queue.Job) error {
		if !shouldSucceed.Load() {
			return queue.PermanentError(errors.New("endpoint 503"))
		}
		return nil
	})

	j1, _ := q.Enqueue(ctx, queue.Job{Type: "webhook.deliver"})
	jCancel, _ := q.Enqueue(ctx, queue.Job{Type: "webhook.deliver"})

	// Cancel jCancel before it runs
	if err := q.CancelJob(ctx, jCancel.ID); err != nil {
		t.Fatalf("CancelJob: %v", err)
	}

	// Process j1 -> fails into Dead-Letter Queue
	_, _ = q.ProcessNext(ctx)
	dlq := q.DeadLetters()
	if len(dlq) != 1 || dlq[0].ID != j1.ID {
		t.Fatalf("DeadLetters = %+v, want [%s]", dlq, j1.ID)
	}

	// Fix upstream and replay all failed DLQ jobs
	shouldSucceed.Store(true)
	replayed, err := q.RetryAllFailed(ctx)
	if err != nil || replayed != 1 {
		t.Fatalf("RetryAllFailed = %d, err=%v", replayed, err)
	}
	_, _ = q.ProcessNext(ctx)

	st := q.Stats()
	if st.Completed != 1 || st.Failed != 0 || st.Cancelled != 1 {
		t.Fatalf("Stats = %+v, want Completed=1 Failed=0 Cancelled=1", st)
	}

	purged, err := q.PurgeCompleted(ctx, 0)
	if err != nil || purged != 1 {
		t.Fatalf("PurgeCompleted = %d, err=%v; want 1", purged, err)
	}
}

func TestStealPendingAcceptStolenJobsAndDLQExtractionAndImportReplay(t *testing.T) {
	ctx := context.Background()
	qSource, err := queue.New(queue.Options{MaxPending: 100, DefaultMaxRetries: 1})
	if err != nil {
		t.Fatalf("New qSource: %v", err)
	}
	qPeer, err := queue.New(queue.Options{MaxPending: 100, DefaultMaxRetries: 1})
	if err != nil {
		t.Fatalf("New qPeer: %v", err)
	}

	var peerExecuted atomic.Int32
	qPeer.Register("compute.chunk", func(ctx context.Context, job queue.Job) error {
		peerExecuted.Add(1)
		return nil
	})

	// Enqueue 5 jobs on qSource
	_, err = qSource.EnqueueBatch(ctx, []queue.Job{
		{ID: "job-1", Type: "compute.chunk", Payload: map[string]string{"part": "1"}},
		{ID: "job-2", Type: "compute.chunk", Payload: map[string]string{"part": "2"}},
		{ID: "job-3", Type: "compute.chunk", Payload: map[string]string{"part": "3"}},
		{ID: "job-4", Type: "compute.chunk", Payload: map[string]string{"part": "4"}},
		{ID: "job-5", Type: "compute.chunk", Payload: map[string]string{"part": "5"}},
	}, queue.BatchEnqueueOptions{})
	if err != nil {
		t.Fatalf("EnqueueBatch: %v", err)
	}

	// qPeer steals 3 jobs from qSource
	stolen, err := qSource.StealPending(ctx, 3)
	if err != nil || len(stolen) != 3 {
		t.Fatalf("StealPending = %d, err=%v, want 3", len(stolen), err)
	}
	if qSource.Stats().Pending != 2 {
		t.Fatalf("qSource Pending after steal = %d, want 2", qSource.Stats().Pending)
	}

	accepted, err := qPeer.AcceptStolenJobs(ctx, stolen...)
	if err != nil || len(accepted) != 3 {
		t.Fatalf("AcceptStolenJobs = %d, err=%v, want 3", len(accepted), err)
	}
	for i := 0; i < 3; i++ {
		_, _ = qPeer.ProcessNext(ctx)
	}
	if peerExecuted.Load() != 3 || qPeer.Stats().Completed != 3 {
		t.Fatalf("qPeer executed=%d completed=%d, want 3", peerExecuted.Load(), qPeer.Stats().Completed)
	}

	// Remaining 2 jobs on qSource fail into DLQ (no handler registered on qSource)
	_, _ = qSource.ProcessNext(ctx)
	_, _ = qSource.ProcessNext(ctx)
	if len(qSource.DeadLetters()) != 2 {
		t.Fatalf("qSource DeadLetters = %d, want 2", len(qSource.DeadLetters()))
	}

	// Extract DLQ jobs from qSource and import+replay them on qPeer (which has the handler registered)
	extracted, err := qSource.ExtractDeadLetters(ctx, 0)
	if err != nil || len(extracted) != 2 {
		t.Fatalf("ExtractDeadLetters = %d, err=%v, want 2", len(extracted), err)
	}
	if len(qSource.DeadLetters()) != 0 {
		t.Fatalf("qSource DeadLetters after extract = %d, want 0", len(qSource.DeadLetters()))
	}
	for _, dj := range extracted {
		if _, err := qPeer.ImportAndReplayDeadLetter(ctx, dj); err != nil {
			t.Fatalf("ImportAndReplayDeadLetter(%s): %v", dj.ID, err)
		}
	}
	_, _ = qPeer.ProcessNext(ctx)
	_, _ = qPeer.ProcessNext(ctx)
	if peerExecuted.Load() != 5 || qPeer.Stats().Completed != 5 {
		t.Fatalf("after DLQ import+replay on qPeer: executed=%d completed=%d, want 5", peerExecuted.Load(), qPeer.Stats().Completed)
	}
}

func BenchmarkQueueEnqueueAndProcessNext(b *testing.B) {
	ctx := context.Background()
	q, _ := queue.New(queue.Options{MaxPending: b.N + 1024})
	q.Register("bench.noop", func(ctx context.Context, job queue.Job) error {
		return nil
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = q.Enqueue(ctx, queue.Job{Type: "bench.noop"})
		_, _ = q.ProcessNext(ctx)
	}
}

