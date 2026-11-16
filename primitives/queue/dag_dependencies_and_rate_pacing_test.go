package queue

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type queueManualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newQueueManualClock() *queueManualClock {
	return &queueManualClock{now: time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)}
}

func (c *queueManualClock) Now() time.Time {
	c.mu.Lock()
	t := c.now
	c.mu.Unlock()
	return t
}

func (c *queueManualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	return t
}

func TestEnqueueDAGCycleDetectionAndReferentialValidation(t *testing.T) {
	if Version != "0.3.0" {
		t.Fatalf("expected queue.Version == 0.3.0, got %q", Version)
	}

	walPath := filepath.Join(t.TempDir(), "dag-cycles.wal")
	q, err := New(Options{StoragePath: walPath})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(context.Background()) }()

	ctx := context.Background()

	// 1. Self-cycle (A -> A)
	if _, err := q.EnqueueDAG(ctx, []DAGNodeSpec{
		{NodeKey: "a", Job: Job{Type: "step"}, DependsOn: []string{"a"}},
	}); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle on self-edge, got %v", err)
	}

	// 2. 3-node cycle (A -> B -> C -> A)
	if _, err := q.EnqueueDAG(ctx, []DAGNodeSpec{
		{NodeKey: "a", Job: Job{Type: "step"}, DependsOn: []string{"c"}},
		{NodeKey: "b", Job: Job{Type: "step"}, DependsOn: []string{"a"}},
		{NodeKey: "c", Job: Job{Type: "step"}, DependsOn: []string{"b"}},
	}); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle on 3-node cycle, got %v", err)
	}

	// 3. Unknown parent reference
	if _, err := q.EnqueueDAG(ctx, []DAGNodeSpec{
		{NodeKey: "a", Job: Job{Type: "step"}, DependsOn: []string{"non_existent_parent"}},
	}); !errors.Is(err, ErrInvalidDependency) {
		t.Fatalf("expected ErrInvalidDependency on missing parent, got %v", err)
	}

	// Verify ZERO jobs were written to memory or WAL on pre-validation failures!
	if got := q.List(""); len(got) != 0 {
		t.Fatalf("expected 0 committed jobs after cycle/validation rejections, got %d", len(got))
	}
}

func TestDiamondDAGOrderingTransitiveFailureCascadeAndAllowFailedParent(t *testing.T) {
	q, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(context.Background()) }()

	ctx := context.Background()

	// Part 1: Diamond DAG (extract -> transform-a, transform-b -> load -> notify) via Reserve / Ack
	nodes, err := q.EnqueueDAG(ctx, []DAGNodeSpec{
		{NodeKey: "extract", Job: Job{Type: "etl.extract"}},
		{NodeKey: "transform-a", Job: Job{Type: "etl.transform.a"}, DependsOn: []string{"extract"}},
		{NodeKey: "transform-b", Job: Job{Type: "etl.transform.b"}, DependsOn: []string{"extract"}},
		{NodeKey: "load", Job: Job{Type: "etl.load"}, DependsOn: []string{"transform-a", "transform-b"}},
		{NodeKey: "notify", Job: Job{Type: "etl.notify"}, DependsOn: []string{"load"}},
	})
	if err != nil {
		t.Fatalf("EnqueueDAG: %v", err)
	}
	if len(nodes) != 5 {
		t.Fatalf("expected 5 DAG jobs, got %d", len(nodes))
	}
	if nodes[0].BlockedByDependencies || !nodes[1].BlockedByDependencies || !nodes[2].BlockedByDependencies ||
		!nodes[3].BlockedByDependencies || nodes[3].UnmetDependencies != 2 {
		t.Fatalf("unexpected initial blocked states: %+v", nodes)
	}

	// Only "extract" is eligible initially!
	resRoot, ok, err := q.Reserve(ctx)
	if err != nil || !ok || resRoot.Job.ID != nodes[0].ID {
		t.Fatalf("expected only root 'extract' to be reservable, got ok=%v job=%+v err=%v", ok, resRoot.Job, err)
	}
	if _, okMore, _ := q.Reserve(ctx); okMore {
		t.Fatalf("downstream children must NOT be reservable while extract is running")
	}

	// Ack "extract" -> unblocks transform-a and transform-b, while load remains blocked!
	if _, err := q.Ack(ctx, resRoot.Receipt); err != nil {
		t.Fatalf("Ack extract: %v", err)
	}
	resB1, ok1, _ := q.Reserve(ctx)
	resB2, ok2, _ := q.Reserve(ctx)
	if !ok1 || !ok2 {
		t.Fatalf("expected both transform-a and transform-b to unblock after extract Ack")
	}
	if _, okLoadEarly, _ := q.Reserve(ctx); okLoadEarly {
		t.Fatalf("load must remain blocked until BOTH transform branches complete")
	}

	// Ack first branch -> load UnmetDependencies drops to 1, still blocked!
	if _, err := q.Ack(ctx, resB1.Receipt); err != nil {
		t.Fatalf("Ack branch 1: %v", err)
	}
	loadMid, _ := q.Get(nodes[3].ID)
	if !loadMid.BlockedByDependencies || loadMid.UnmetDependencies != 1 {
		t.Fatalf("expected load UnmetDependencies=1 and BlockedByDependencies=true, got %+v", loadMid)
	}
	if _, okLoadMid, _ := q.Reserve(ctx); okLoadMid {
		t.Fatalf("load must still be blocked with 1 unmet parent")
	}

	// Ack second branch -> load unblocks immediately!
	if _, err := q.Ack(ctx, resB2.Receipt); err != nil {
		t.Fatalf("Ack branch 2: %v", err)
	}
	resLoad, okLoad, err := q.Reserve(ctx)
	if err != nil || !okLoad || resLoad.Job.ID != nodes[3].ID {
		t.Fatalf("expected load to unblock once both parents completed, got ok=%v job=%+v err=%v", okLoad, resLoad.Job, err)
	}
	if _, err := q.Ack(ctx, resLoad.Receipt); err != nil {
		t.Fatalf("Ack load: %v", err)
	}

	resNotify, okNotify, err := q.Reserve(ctx)
	if err != nil || !okNotify || resNotify.Job.ID != nodes[4].ID {
		t.Fatalf("expected notify to unblock after load completed, got ok=%v err=%v", okNotify, err)
	}
	if _, err := q.Ack(ctx, resNotify.Receipt); err != nil {
		t.Fatalf("Ack notify: %v", err)
	}

	// Part 2: Retryable Nack does NOT cancel children, whereas terminal failure cascades transitively
	// (while honoring OnDependencyFailure: "allow_failed_parent")!
	failDAG, err := q.EnqueueDAG(ctx, []DAGNodeSpec{
		{NodeKey: "root", Job: Job{Type: "fail.root", MaxAttempts: 2}},
		{NodeKey: "mid", Job: Job{Type: "fail.mid"}, DependsOn: []string{"root"}},
		{NodeKey: "leaf", Job: Job{Type: "fail.leaf"}, DependsOn: []string{"mid"}},
		{
			NodeKey:             "cleanup",
			Job:                 Job{Type: "fail.cleanup"},
			DependsOn:           []string{"mid"},
			OnDependencyFailure: DependencyAllowFailedParent,
		},
	})
	if err != nil {
		t.Fatalf("EnqueueDAG failure cascade: %v", err)
	}

	// Attempt 1 fails retryably -> mid/leaf MUST remain StatusPending & blocked!
	rAttempt1, ok, _ := q.Reserve(ctx)
	if !ok || rAttempt1.Job.ID != failDAG[0].ID {
		t.Fatalf("expected fail.root attempt 1")
	}
	if _, err := q.Nack(ctx, rAttempt1.Receipt, NackOptions{Reason: "transient glitch", RetryDelay: time.Nanosecond}); err != nil {
		t.Fatalf("retryable Nack: %v", err)
	}
	midAfterRetry, _ := q.Get(failDAG[1].ID)
	if midAfterRetry.Status != StatusPending || !midAfterRetry.BlockedByDependencies {
		t.Fatalf("retryable parent failure must not cancel child prematurely: %+v", midAfterRetry)
	}

	// Attempt 2 fails permanently -> root=StatusFailed, mid=StatusCancelled ("dependency_failed:<rootID>"),
	// leaf=StatusCancelled ("dependency_failed:<midID>"), cleanup=StatusPending & UNBLOCKED!
	time.Sleep(time.Millisecond)
	rAttempt2, ok, _ := q.Reserve(ctx)
	if !ok || rAttempt2.Job.ID != failDAG[0].ID {
		t.Fatalf("expected fail.root attempt 2, got ok=%v", ok)
	}
	if _, err := q.Nack(ctx, rAttempt2.Receipt, NackOptions{Reason: "permanent upstream error", Permanent: true}); err != nil {
		t.Fatalf("permanent Nack: %v", err)
	}

	midFinal, _ := q.Get(failDAG[1].ID)
	leafFinal, _ := q.Get(failDAG[2].ID)
	cleanupFinal, _ := q.Get(failDAG[3].ID)

	expectedMidReason := "dependency_failed:" + failDAG[0].ID
	expectedLeafReason := "dependency_failed:" + failDAG[1].ID
	if midFinal.Status != StatusCancelled || midFinal.CancelReason != expectedMidReason {
		t.Fatalf("expected mid StatusCancelled with reason %q, got status=%s reason=%q", expectedMidReason, midFinal.Status, midFinal.CancelReason)
	}
	if leafFinal.Status != StatusCancelled || leafFinal.CancelReason != expectedLeafReason {
		t.Fatalf("expected transitive leaf StatusCancelled with reason %q, got status=%s reason=%q", expectedLeafReason, leafFinal.Status, leafFinal.CancelReason)
	}
	if cleanupFinal.Status != StatusPending || cleanupFinal.BlockedByDependencies {
		t.Fatalf("expected allow_failed_parent cleanup job to unblock, got %+v", cleanupFinal)
	}
	resCleanup, okClean, _ := q.Reserve(ctx)
	if !okClean || resCleanup.Job.ID != failDAG[3].ID {
		t.Fatalf("expected cleanup job to be reservable, got ok=%v", okClean)
	}
	_, _ = q.Ack(ctx, resCleanup.Receipt)
}

func TestDurableDAGRecoveryAcrossWALReplayAndSnapshotCompaction(t *testing.T) {
	for _, autoCompact := range []bool{false, true} {
		name := "wal_replay"
		if autoCompact {
			name = "snapshot_compaction"
		}
		t.Run(name, func(t *testing.T) {
			walPath := filepath.Join(t.TempDir(), "durable-dag.wal")
			opts := Options{
				StoragePath:           walPath,
				DisableAutoCompaction: !autoCompact,
				CompactionThreshold:   2,
			}
			q1, err := New(opts)
			if err != nil {
				t.Fatalf("New q1: %v", err)
			}
			ctx := context.Background()

			dag1, err := q1.EnqueueDAG(ctx, []DAGNodeSpec{
				{NodeKey: "root", Job: Job{Type: "dag.step"}},
				{NodeKey: "left", Job: Job{Type: "dag.step"}, DependsOn: []string{"root"}},
				{NodeKey: "right", Job: Job{Type: "dag.step"}, DependsOn: []string{"root"}},
				{NodeKey: "sink", Job: Job{Type: "dag.step"}, DependsOn: []string{"left", "right"}},
			})
			if err != nil {
				t.Fatalf("EnqueueDAG q1: %v", err)
			}

			// Complete root and one branch ("left" or "right") before Shutdown!
			rRoot, ok, _ := q1.Reserve(ctx)
			if !ok {
				t.Fatalf("Reserve root failed")
			}
			if _, err := q1.Ack(ctx, rRoot.Receipt); err != nil {
				t.Fatalf("Ack root: %v", err)
			}

			rFirstBranch, ok, _ := q1.Reserve(ctx)
			if !ok {
				t.Fatalf("Reserve first branch failed")
			}
			if _, err := q1.Ack(ctx, rFirstBranch.Receipt); err != nil {
				t.Fatalf("Ack first branch: %v", err)
			}

			if err := q1.Shutdown(ctx); err != nil {
				t.Fatalf("Shutdown q1: %v", err)
			}

			// Reopen from disk into q2!
			q2, err := New(opts)
			if err != nil {
				t.Fatalf("New q2 replay: %v", err)
			}
			defer func() { _ = q2.Shutdown(ctx) }()

			sinkReloaded, exists := q2.Get(dag1[3].ID)
			if !exists || sinkReloaded.Status != StatusPending || !sinkReloaded.BlockedByDependencies || sinkReloaded.UnmetDependencies != 1 {
				t.Fatalf("expected sink to survive recovery blocked with UnmetDependencies=1, got %+v", sinkReloaded)
			}

			// Reserve on q2 MUST return the remaining branch (NOT sink)!
			rSecondBranch, ok, err := q2.Reserve(ctx)
			if err != nil || !ok || rSecondBranch.Job.ID == dag1[3].ID {
				t.Fatalf("expected remaining branch from q2, got ok=%v job=%+v err=%v", ok, rSecondBranch.Job, err)
			}
			if _, okSinkEarly, _ := q2.Reserve(ctx); okSinkEarly {
				t.Fatalf("sink must not be reservable before second branch completes")
			}

			// Ack remaining branch on q2 -> sink unblocks and completes!
			if _, err := q2.Ack(ctx, rSecondBranch.Receipt); err != nil {
				t.Fatalf("Ack second branch on q2: %v", err)
			}
			rSink, ok, err := q2.Reserve(ctx)
			if err != nil || !ok || rSink.Job.ID != dag1[3].ID {
				t.Fatalf("expected sink to unblock after replay Ack, got ok=%v job=%+v err=%v", ok, rSink.Job, err)
			}
			if _, err := q2.Ack(ctx, rSink.Receipt); err != nil {
				t.Fatalf("Ack sink on q2: %v", err)
			}

			// Enqueue a second DAG with the same NodeKey names after restart to verify monotonic dagSeq!
			dag2, err := q2.EnqueueDAG(ctx, []DAGNodeSpec{
				{NodeKey: "root", Job: Job{Type: "dag.step"}},
				{NodeKey: "sink", Job: Job{Type: "dag.step"}, DependsOn: []string{"root"}},
			})
			if err != nil {
				t.Fatalf("second EnqueueDAG after restart failed: %v", err)
			}
			if strings.EqualFold(dag2[0].ID, dag1[0].ID) {
				t.Fatalf("expected monotonic non-colliding DAG IDs across restart: %s == %s", dag2[0].ID, dag1[0].ID)
			}
		})
	}
}

func TestPerQueueRatePacingNextReadyInAndWorkerTimerWakeup(t *testing.T) {
	clk := newQueueManualClock()
	q, err := New(Options{
		PollInterval: 5 * time.Second, // Intentionally long to prove timer-driven wakeup without polling spin!
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(context.Background()) }()

	q.SetRateClock(clk.Now)
	q.SetQueueRateLimit("webhooks", 10.0, 2) // 10/sec = 100ms per token, burst=2

	rl, ok := q.GetQueueRateLimit("webhooks")
	if !ok || rl.RatePerSec != 10.0 || rl.Burst != 2 || rl.AvailableTokens != 2.0 {
		t.Fatalf("unexpected QueueRateLimit: ok=%v %+v", ok, rl)
	}
	if wait := q.NextReadyIn("webhooks"); wait != 0 {
		t.Fatalf("expected NextReadyIn=0 with full burst=2, got %s", wait)
	}

	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if _, err := q.Enqueue(ctx, Job{Type: "webhook.send", Queue: "webhooks", Priority: PriorityCritical}); err != nil {
			t.Fatalf("Enqueue webhook %d: %v", i, err)
		}
	}
	if _, err := q.Enqueue(ctx, Job{Type: "ui.notify", Queue: "interactive", Priority: PriorityNormal}); err != nil {
		t.Fatalf("Enqueue interactive: %v", err)
	}

	// Claim 2 burst tokens on "webhooks".
	r1, ok1, _ := q.Reserve(ctx)
	r2, ok2, _ := q.Reserve(ctx)
	if !ok1 || !ok2 || r1.Job.Queue != "webhooks" || r2.Job.Queue != "webhooks" {
		t.Fatalf("expected first 2 reservations to claim burst=2 high-priority webhooks")
	}

	// Now "webhooks" has 0 tokens -> NextReadyIn("webhooks") MUST report 100ms!
	wait := q.NextReadyIn("webhooks")
	if wait < 95*time.Millisecond || wait > 105*time.Millisecond {
		t.Fatalf("expected NextReadyIn ~100ms, got %s", wait)
	}

	// Reserving specifically from "webhooks" returns false immediately, while general Reserve
	// does NOT head-of-line block "interactive"!
	if _, okW, _ := q.Reserve(ctx, "webhooks"); okW {
		t.Fatalf("expected rate-limited webhooks queue to reject 3rd immediate claim")
	}
	rInteractive, okInt, _ := q.Reserve(ctx)
	if !okInt || rInteractive.Job.Queue != "interactive" {
		t.Fatalf("expected unthrottled 'interactive' job to bypass rate-limited 'webhooks' queue, got ok=%v job=%+v", okInt, rInteractive.Job)
	}
	_, _ = q.Ack(ctx, r1.Receipt)
	_, _ = q.Ack(ctx, r2.Receipt)
	_, _ = q.Ack(ctx, rInteractive.Receipt)

	// Advance clock by 50ms -> 0.5 tokens -> NextReadyIn == 50ms, still not claimable!
	clk.Advance(50 * time.Millisecond)
	if rem := q.NextReadyIn("webhooks"); rem < 45*time.Millisecond || rem > 55*time.Millisecond {
		t.Fatalf("expected NextReadyIn ~50ms after 50ms advance, got %s", rem)
	}
	if _, okHalf, _ := q.Reserve(ctx, "webhooks"); okHalf {
		t.Fatalf("expected claim to wait until >= 1.0 full token")
	}

	// Advance another 50ms (total 100ms) -> 1.0 token replenished -> NextReadyIn == 0 -> claim succeeds!
	clk.Advance(50 * time.Millisecond)
	if rem := q.NextReadyIn("webhooks"); rem != 0 {
		t.Fatalf("expected NextReadyIn=0 after 100ms refill, got %s", rem)
	}
	r3, ok3, _ := q.Reserve(ctx, "webhooks")
	if !ok3 {
		t.Fatalf("expected 3rd webhook claim to succeed after 100ms token refill")
	}
	_, _ = q.Ack(ctx, r3.Receipt)

	// Switch back to real wall-clock and verify StartWorkers processes remaining rate-limited jobs
	// via event-driven timer wakeup without waiting for the 5-second PollInterval!
	q.SetRateClock(nil)
	q.SetQueueRateLimit("webhooks", 50.0, 1) // 20ms per token, burst=1
	var processed atomic.Int32
	doneAll := make(chan struct{})
	q.Register("webhook.send", func(ctx context.Context, job Job) error {
		if processed.Add(1) == 3 {
			close(doneAll)
		}
		return nil
	})
	// 1 webhook job already pending (job #4); enqueue 2 more = 3 total!
	_, _ = q.Enqueue(ctx, Job{Type: "webhook.send", Queue: "webhooks"})
	_, _ = q.Enqueue(ctx, Job{Type: "webhook.send", Queue: "webhooks"})

	start := time.Now()
	q.StartWorkers(ctx, 2)
	select {
	case <-doneAll:
		elapsed := time.Since(start)
		// 3 jobs at 50/sec with burst=1 require 2 token intervals (~40ms) and MUST finish well under the 5s PollInterval!
		if elapsed < 30*time.Millisecond || elapsed > 2*time.Second {
			t.Fatalf("expected rate-paced completion in ~40ms..500ms (proving pacing + timer wakeup), took %s", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for rate-paced workers (processed=%d)", processed.Load())
	}
}

func BenchmarkEnqueueAndExecuteDiamondDAG(b *testing.B) {
	q, err := New(Options{MaxPending: 100000})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = q.Shutdown(context.Background()) }()
	q.Register("noop", func(ctx context.Context, job Job) error { return nil })

	ctx := context.Background()
	specs := []DAGNodeSpec{
		{NodeKey: "root", Job: Job{Type: "noop"}},
		{NodeKey: "left", Job: Job{Type: "noop"}, DependsOn: []string{"root"}},
		{NodeKey: "right", Job: Job{Type: "noop"}, DependsOn: []string{"root"}},
		{NodeKey: "sink", Job: Job{Type: "noop"}, DependsOn: []string{"left", "right"}},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := q.EnqueueDAG(ctx, specs); err != nil {
			b.Fatal(err)
		}
		for step := 0; step < 4; step++ {
			ran, err := q.ProcessNext(ctx)
			if err != nil || !ran {
				b.Fatalf("step %d ran=%v err=%v", step, ran, err)
			}
		}
	}
}

func BenchmarkSetQueueRateLimitAndReserve(b *testing.B) {
	q, err := New(Options{MaxPending: 100000})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = q.Shutdown(context.Background()) }()
	q.SetQueueRateLimit("outbound", 1e9, 1000000)

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := q.Enqueue(ctx, Job{Type: "send", Queue: "outbound"}); err != nil {
			b.Fatal(err)
		}
		res, ok, err := q.Reserve(ctx, "outbound")
		if err != nil || !ok {
			b.Fatalf("Reserve i=%d ok=%v err=%v", i, ok, err)
		}
		if _, err := q.Ack(ctx, res.Receipt); err != nil {
			b.Fatal(err)
		}
	}
}
