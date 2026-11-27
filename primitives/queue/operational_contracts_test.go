package queue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestActiveRunningCancellationLifecycle(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		DefaultMaxRetries: 3,
		JobTimeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	startedCh := make(chan struct{})
	releaseCleanupCh := make(chan struct{})
	cleanupRan := atomic.Bool{}

	q.Register("long.operation", func(jctx context.Context, job Job) error {
		if err := RecordStep(jctx, "prepare", "completed", "workspace prepared"); err != nil {
			return err
		}
		close(startedCh)
		<-jctx.Done()
		// Simulate subprocess/resource cleanup while job is in StatusCancelling
		<-releaseCleanupCh
		cleanupRan.Store(true)
		return context.Cause(jctx)
	})

	enq, err := q.Enqueue(ctx, Job{
		Type:        "long.operation",
		TenantID:    "tenant-alpha",
		ResourceKey: "resource:alpha-1",
	})
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	workerDone := make(chan error, 1)
	go func() {
		_, err := q.ProcessNext(ctx)
		workerDone <- err
	}()

	<-startedCh

	// Request cancellation while the job is actively running
	if err := q.CancelJobWithReason(ctx, enq.ID, "operator aborted deployment"); err != nil {
		t.Fatalf("CancelJobWithReason on running job failed: %v", err)
	}

	// Idempotent repeat call while StatusCancelling
	if err := q.CancelJobWithReason(ctx, enq.ID, "operator aborted deployment"); err != nil {
		t.Fatalf("idempotent CancelJobWithReason on cancelling job failed: %v", err)
	}

	midSnap, ok := q.Get(enq.ID)
	if !ok {
		t.Fatalf("expected job %s to exist", enq.ID)
	}
	if midSnap.Status != StatusCancelling {
		t.Fatalf("expected job status %q while worker is cleaning up, got %q", StatusCancelling, midSnap.Status)
	}
	if midSnap.CancelRequestedAt.IsZero() {
		t.Fatalf("expected CancelRequestedAt to be recorded")
	}
	if midSnap.CancelAcknowledged {
		t.Fatalf("expected CancelAcknowledged to be false before worker finishes cleanup")
	}
	if st := q.Stats(); st.Cancelling != 1 {
		t.Fatalf("expected QueueStats.Cancelling == 1, got %d", st.Cancelling)
	}

	// Allow worker cleanup to finish
	close(releaseCleanupCh)
	if err := <-workerDone; err != nil {
		t.Fatalf("ProcessNext returned error: %v", err)
	}

	if !cleanupRan.Load() {
		t.Fatalf("expected worker cleanup to execute before transitioning to cancelled")
	}

	finalSnap, ok := q.Get(enq.ID)
	if !ok {
		t.Fatalf("expected job %s to exist", enq.ID)
	}
	if finalSnap.Status != StatusCancelled {
		t.Fatalf("expected final status %q, got %q", StatusCancelled, finalSnap.Status)
	}
	if !finalSnap.CancelAcknowledged || finalSnap.CancelledAt.IsZero() {
		t.Fatalf("expected CancelAcknowledged=true and CancelledAt set, got %+v", finalSnap)
	}
	if finalSnap.CancelReason != "operator aborted deployment" {
		t.Fatalf("expected CancelReason %q, got %q", "operator aborted deployment", finalSnap.CancelReason)
	}
	if finalSnap.Attempts != 1 {
		t.Fatalf("expected cancelled job not to retry (Attempts=1), got %d", finalSnap.Attempts)
	}
}

func TestFencedWorkerLeaseRejectsStaleWorkerWrites(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		DefaultMaxRetries: 3,
		JobTimeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	worker1Entered := make(chan struct{})
	worker1Resume := make(chan struct{})
	var worker1LeaseErr error
	var worker1StepErr error
	var worker2Completed atomic.Bool

	attemptNum := atomic.Int32{}
	q.Register("fenced.task", func(jctx context.Context, job Job) error {
		cur := attemptNum.Add(1)
		if cur == 1 {
			close(worker1Entered)
			<-worker1Resume
			// Worker 1 was reaped while stalled; its fenced lease must now be rejected!
			worker1LeaseErr = VerifyLease(jctx)
			worker1StepErr = RecordStep(jctx, "mutating-step", "completed", "stale worker tried to checkpoint")
			return nil
		}
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "mutating-step", "completed", "fresh worker checkpointed"); err != nil {
			return err
		}
		worker2Completed.Store(true)
		return nil
	})

	enq, err := q.Enqueue(ctx, Job{Type: "fenced.task"})
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	w1Done := make(chan struct{})
	go func() {
		_, _ = q.ProcessNext(ctx)
		close(w1Done)
	}()

	<-worker1Entered

	// Backdate HeartbeatAt slightly and reap stale running jobs
	q.mu.Lock()
	q.jobs[enq.ID].HeartbeatAt = time.Now().UTC().Add(-2 * time.Minute)
	q.mu.Unlock()

	reaped, err := q.ReapStaleRunningJobs(ctx, 30*time.Second)
	if err != nil || reaped != 1 {
		t.Fatalf("expected 1 stale running job reaped, got %d (err=%v)", reaped, err)
	}

	// Worker 2 claims the re-queued job with LeaseEpoch=2 and completes it
	ran, err := q.ProcessNext(ctx)
	if err != nil || !ran {
		t.Fatalf("expected Worker 2 to claim and run re-queued job: ran=%v err=%v", ran, err)
	}
	if !worker2Completed.Load() {
		t.Fatalf("expected Worker 2 to complete the job")
	}

	// Now wake stalled Worker 1 and verify its stale writes are rejected
	close(worker1Resume)
	<-w1Done

	if !errors.Is(worker1LeaseErr, ErrLeaseLost) {
		t.Fatalf("expected stalled Worker 1 VerifyLease to fail with ErrLeaseLost, got %v", worker1LeaseErr)
	}
	if !errors.Is(worker1StepErr, ErrLeaseLost) {
		t.Fatalf("expected stalled Worker 1 RecordStep to fail with ErrLeaseLost, got %v", worker1StepErr)
	}

	finalJob, _ := q.Get(enq.ID)
	if finalJob.Status != StatusCompleted {
		t.Fatalf("expected job status %q, got %q", StatusCompleted, finalJob.Status)
	}
	if finalJob.LeaseEpoch != 2 {
		t.Fatalf("expected LeaseEpoch 2, got %d", finalJob.LeaseEpoch)
	}
	if len(finalJob.Steps) != 1 || finalJob.Steps[0].Summary != "fresh worker checkpointed" {
		t.Fatalf("expected only Worker 2's checkpoint to be persisted, got %+v", finalJob.Steps)
	}
}

func TestExternalEffectGapCrashRecoveryAndReconciliation(t *testing.T) {
	ctx := context.Background()
	storageFile := filepath.Join(t.TempDir(), "queue_effects.json")

	q1, err := New(Options{
		StoragePath:       storageFile,
		DefaultMaxRetries: 3,
	})
	if err != nil {
		t.Fatalf("New q1 failed: %v", err)
	}

	externalProviderCalls := atomic.Int32{}
	postProvisionSteps := atomic.Int32{}

	enq, err := q1.Enqueue(ctx, Job{
		Type:           "cloud.provision",
		TenantID:       "tenant-1",
		ResourceKey:    "server:prod-db-1",
		ConflictPolicy: ConflictReject,
	})
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	// Simulate Worker 1 checkpointing step 1, recording BeginExternalEffect on disk,
	// performing the external call, and crashing BEFORE CompleteExternalEffect is called.
	q1.Register("cloud.provision", func(jctx context.Context, job Job) error {
		if !IsStepCompleted(jctx, "validate-spec") {
			if err := RecordStep(jctx, "validate-spec", "completed", "spec validated"); err != nil {
				return err
			}
		}
		if err := BeginExternalEffect(jctx, "create-vm", "Provision cloud VM instance", map[string]string{"region": "us-east-1"}); err != nil {
			return err
		}
		externalProviderCalls.Add(1)
		// Simulate sudden crash / connection drop where outcome is uncertain!
		return ErrUncertainOutcome
	})

	if _, err := q1.ProcessNext(ctx); err != nil {
		t.Fatalf("q1.ProcessNext failed: %v", err)
	}

	snap1, _ := q1.Get(enq.ID)
	if snap1.Status != StatusUncertain {
		t.Fatalf("expected job to enter %q when interrupted with in-flight external effect, got %q", StatusUncertain, snap1.Status)
	}
	if err := q1.Shutdown(ctx); err != nil {
		t.Fatalf("q1.Shutdown failed: %v", err)
	}

	// Simulate process restart by loading a fresh Queue instance from disk.
	// Also verify that even if a job was persisted as StatusRunning with an in-flight effect,
	// loadFromDiskLocked transitions it to StatusUncertain rather than blindly re-running it.
	q2, err := New(Options{
		StoragePath:       storageFile,
		DefaultMaxRetries: 3,
	})
	if err != nil {
		t.Fatalf("New q2 after restart failed: %v", err)
	}

	snapAfterRestart, ok := q2.Get(enq.ID)
	if !ok || snapAfterRestart.Status != StatusUncertain {
		t.Fatalf("expected restarted queue to preserve %q status, got %+v", StatusUncertain, snapAfterRestart)
	}

	// While the job is in StatusUncertain on resource "server:prod-db-1", conflicting jobs with ConflictReject must be rejected!
	if _, err := q2.Enqueue(ctx, Job{
		Type:           "cloud.provision",
		TenantID:       "tenant-1",
		ResourceKey:    "server:prod-db-1",
		ConflictPolicy: ConflictReject,
	}); !errors.Is(err, ErrConflictingJob) {
		t.Fatalf("expected ErrConflictingJob while resource has an uncertain job, got %v", err)
	}

	// Register reconciler and handler on q2.
	// The reconciler inspects the external provider, discovers the VM was in fact created ("vm-9001"),
	// and marks the effect ReconcileConfirmedCompleted so the handler resumes without calling the provider again.
	q2.RegisterReconciler("cloud.provision", func(rctx context.Context, job Job, effect ExternalEffectRecord) (ReconcileResult, error) {
		if effect.Key == "create-vm" {
			return ReconcileResult{
				Outcome:     ReconcileConfirmedCompleted,
				ExternalRef: "vm-9001",
				Note:        "discovered existing VM vm-9001 via provider tag lookup",
				CompleteJob: false, // resume job to finish post-provision configuration step
			}, nil
		}
		return ReconcileResult{Outcome: ReconcileStillUncertain}, nil
	})

	q2.Register("cloud.provision", func(jctx context.Context, job Job) error {
		if !IsStepCompleted(jctx, "validate-spec") {
			t.Fatalf("expected validate-spec step checkpoint to be preserved across crash recovery")
		}
		ef, exists := GetExternalEffect(jctx, "create-vm")
		if !exists || ef.Status != EffectReconciledCompleted || ef.ExternalRef != "vm-9001" {
			t.Fatalf("expected create-vm effect to be reconciled as completed with ref vm-9001, got %+v", ef)
		}
		// Skip external provider call because effect was already reconciled completed!
		postProvisionSteps.Add(1)
		return RecordStep(jctx, "configure-firewall", "completed", "configured firewall for "+ef.ExternalRef)
	})

	resolved, err := q2.ReconcileUncertainJobs(ctx)
	if err != nil || resolved != 1 {
		t.Fatalf("expected 1 uncertain job reconciled, got %d (err=%v)", resolved, err)
	}

	ran, err := q2.ProcessNext(ctx)
	if err != nil || !ran {
		t.Fatalf("expected reconciled job to run remaining steps: ran=%v err=%v", ran, err)
	}

	if externalProviderCalls.Load() != 1 {
		t.Fatalf("expected external provider to be called exactly once (not duplicated after reconciliation), got %d", externalProviderCalls.Load())
	}
	if postProvisionSteps.Load() != 1 {
		t.Fatalf("expected post-provision step to run once after reconciliation, got %d", postProvisionSteps.Load())
	}

	finalJob, _ := q2.Get(enq.ID)
	if finalJob.Status != StatusCompleted {
		t.Fatalf("expected final job status %q, got %q", StatusCompleted, finalJob.Status)
	}
}

func TestResourceConflictPoliciesAndConcurrencyBudgets(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		MaxConcurrentPerQueue:  map[string]int{"deployments": 2},
		MaxConcurrentPerTenant: 1,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	// 1. ConflictReject on same (TenantID, ResourceKey)
	j1, err := q.Enqueue(ctx, Job{
		Type:           "site.deploy",
		Queue:          "deployments",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-main",
		ConflictPolicy: ConflictReject,
	})
	if err != nil {
		t.Fatalf("Enqueue j1 failed: %v", err)
	}

	if _, err := q.Enqueue(ctx, Job{
		Type:           "site.deploy",
		Queue:          "deployments",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-main",
		ConflictPolicy: ConflictReject,
	}); !errors.Is(err, ErrConflictingJob) {
		t.Fatalf("expected ErrConflictingJob on same resource with ConflictReject, got %v", err)
	}

	// Different tenant with same resource local name must NOT conflict
	jOtherTenant, err := q.Enqueue(ctx, Job{
		Type:           "site.deploy",
		Queue:          "deployments",
		TenantID:       "tenant-globex",
		ResourceKey:    "site:acme-main",
		ConflictPolicy: ConflictReject,
	})
	if err != nil {
		t.Fatalf("expected different tenant not to conflict, got: %v", err)
	}

	// 2. ConflictCancelPrevious supersedes pending j1 on "site:acme-main"
	jSupersede, err := q.Enqueue(ctx, Job{
		Type:           "site.deploy",
		Queue:          "deployments",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-main",
		ConflictPolicy: ConflictCancelPrevious,
	})
	if err != nil {
		t.Fatalf("Enqueue with ConflictCancelPrevious failed: %v", err)
	}
	j1Snap, _ := q.Get(j1.ID)
	if j1Snap.Status != StatusCancelled {
		t.Fatalf("expected superseded job j1 (%s) to be StatusCancelled, got %s", j1.ID, j1Snap.Status)
	}

	// 3. ConflictSerialize queues a follow-up operation on the same resource and runs them strictly in order
	jSerialized, err := q.Enqueue(ctx, Job{
		Type:           "site.deploy",
		Queue:          "deployments",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-main",
		ConflictPolicy: ConflictSerialize,
	})
	if err != nil {
		t.Fatalf("Enqueue with ConflictSerialize failed: %v", err)
	}

	var execOrder []string
	q.Register("site.deploy", func(jctx context.Context, job Job) error {
		execOrder = append(execOrder, job.ID)
		return nil
	})

	for {
		ran, err := q.ProcessNext(ctx)
		if err != nil {
			t.Fatalf("ProcessNext error: %v", err)
		}
		if !ran {
			break
		}
	}

	if len(execOrder) != 3 {
		t.Fatalf("expected 3 jobs executed (jOtherTenant, jSupersede, jSerialized), got %v", execOrder)
	}
	// Verify jSupersede ran before jSerialized
	idxSuper, idxSer := -1, -1
	for i, id := range execOrder {
		if id == jSupersede.ID {
			idxSuper = i
		}
		if id == jSerialized.ID {
			idxSer = i
		}
		if id == jOtherTenant.ID {
			_ = i
		}
	}
	if idxSuper == -1 || idxSer == -1 || idxSuper >= idxSer {
		t.Fatalf("expected jSupersede to execute before jSerialized, order=%v", execOrder)
	}
}

func TestBoundedEventStreamReconnectReplayAndSlowSubscriberIsolation(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		MaxEventsPerJob: 10,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	q.Register("stream.job", func(jctx context.Context, job Job) error {
		for i := 1; i <= 6; i++ {
			if err := AppendLog(jctx, "build", "building artifact chunk", map[string]string{"chunk": string(rune('0' + i))}); err != nil {
				return err
			}
			ReportProgress(jctx, i*15, "progress update")
		}
		return nil
	})

	enq, err := q.Enqueue(ctx, Job{Type: "stream.job"})
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	// Create an intentionally tiny subscriber buffer (size 1) that we never read from during execution
	// to prove slow consumers never block worker execution.
	slowSub, initialReplay, err := q.SubscribeJob(enq.ID, 1)
	if err != nil {
		t.Fatalf("SubscribeJob failed: %v", err)
	}
	defer slowSub.Close()
	if len(initialReplay) != 1 || initialReplay[0].Kind != "job.enqueued" {
		t.Fatalf("expected initial replay to contain job.enqueued event, got %+v", initialReplay)
	}

	if _, err := q.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext failed: %v", err)
	}

	if slowSub.DroppedCount() == 0 {
		t.Fatalf("expected slow subscriber with buffer=1 to record dropped live events without blocking worker")
	}

	// Reconnect using cursor afterSeq and verify bounded event window & monotonic sequence numbers
	events, ok := q.JobEventsSince(enq.ID, 0)
	if !ok {
		t.Fatalf("expected JobEventsSince to succeed")
	}
	if len(events) != 10 {
		t.Fatalf("expected MaxEventsPerJob=10 bounded retention, got %d events", len(events))
	}
	var prevSeq uint64
	for _, ev := range events {
		if ev.Seq <= prevSeq {
			t.Fatalf("expected strictly monotonic event Seq, got %d after %d", ev.Seq, prevSeq)
		}
		prevSeq = ev.Seq
	}

	// Replay only events after sequence 10
	deltaEvents, ok := q.JobEventsSince(enq.ID, 10)
	if !ok || len(deltaEvents) == 0 {
		t.Fatalf("expected delta events after seq 10, got %+v", deltaEvents)
	}
	for _, ev := range deltaEvents {
		if ev.Seq <= 10 {
			t.Fatalf("expected all replayed events to have Seq > 10, got %d", ev.Seq)
		}
	}
}

// TestUnrelatedFinancialLedgerImportWorkflow proves that the queue operational contracts
// (typed jobs, tenant/resource conflict policies, fenced step checkpoints, external effect reconciliation,
// and reconnectable progress streams) work cleanly for an unrelated domain: multi-tenant financial batch import.
func TestUnrelatedFinancialLedgerImportWorkflow(t *testing.T) {
	ctx := context.Background()
	type LedgerImportPayload struct {
		BatchCode string `json:"batch_code"`
		Rows      int    `json:"rows"`
	}

	q, err := New(Options{
		DefaultMaxRetries: 2,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	RegisterTyped(q, "finance.ledger.import", func(jctx context.Context, payload LedgerImportPayload, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "parse-csv", "completed", "parsed CSV rows"); err != nil {
			return err
		}
		ReportProgress(jctx, 50, "parsed CSV ledger entries")
		if err := BeginExternalEffect(jctx, "clearinghouse-submit", "submit batch to ACH clearinghouse", map[string]string{
			"batch_code": payload.BatchCode,
		}); err != nil {
			return err
		}
		if err := CompleteExternalEffect(jctx, "clearinghouse-submit", "ach-settlement-7741", nil); err != nil {
			return err
		}
		return RecordStep(jctx, "generate-tax-summary", "completed", "generated PDF tax summary")
	})

	job, err := DispatchTyped(
		ctx,
		q,
		"finance.ledger.import",
		LedgerImportPayload{BatchCode: "PAYROLL-2026-Q4", Rows: 1250},
		WithTenantID("org-fin-99"),
		WithResourceKey("ledger:2026-Q4"),
		WithConflictPolicy(ConflictReject),
		WithCreatedBy("cfo@fin.example"),
		WithCorrelationID("req-fin-001"),
	)
	if err != nil {
		t.Fatalf("DispatchTyped failed: %v", err)
	}

	if _, err := q.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext failed: %v", err)
	}

	completed, ok := q.Get(job.ID)
	if !ok || completed.Status != StatusCompleted {
		t.Fatalf("expected completed financial import job, got %+v", completed)
	}
	if completed.TenantID != "org-fin-99" || completed.ResourceKey != "ledger:2026-Q4" || completed.CreatedBy != "cfo@fin.example" {
		t.Fatalf("expected ownership metadata preserved, got %+v", completed)
	}
	if len(completed.Steps) != 2 || len(completed.Effects) != 1 || completed.Effects[0].ExternalRef != "ach-settlement-7741" {
		t.Fatalf("expected 2 steps and 1 completed external effect, got steps=%+v effects=%+v", completed.Steps, completed.Effects)
	}
}

func TestCancellationEdgeCasesIgnoredCompletionRaceInFlightEffectTimeoutAndShutdown(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		DefaultMaxRetries: 1,
		JobTimeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	// 1. Pending cancellation: immediate StatusCancelled with CancelAcknowledged=true
	pendingJob, err := q.Enqueue(ctx, Job{
		Type:        "edge.pending",
		TenantID:    "t1",
		ResourceKey: "res:pending",
	})
	if err != nil {
		t.Fatalf("Enqueue pendingJob failed: %v", err)
	}
	if err := q.CancelJobWithReason(ctx, pendingJob.ID, "cancel before claim"); err != nil {
		t.Fatalf("CancelJobWithReason pending failed: %v", err)
	}
	pSnap, _ := q.Get(pendingJob.ID)
	if pSnap.Status != StatusCancelled || !pSnap.CancelAcknowledged {
		t.Fatalf("expected pending cancel to set StatusCancelled and CancelAcknowledged=true, got %+v", pSnap)
	}

	// 2. Ignored cancellation / completion-vs-cancellation race:
	// Handler receives cancel request while running, but finishes work and returns nil with no in-flight effect.
	// Must record StatusCompleted with CancelAcknowledged=false and preserve CancelRequestedAt/CancelReason.
	ignoreEntered := make(chan struct{})
	ignoreRelease := make(chan struct{})
	q.Register("edge.ignore_cancel", func(jctx context.Context, job Job) error {
		close(ignoreEntered)
		<-ignoreRelease
		// Intentionally ignore jctx.Done() and return nil (simulating a handler that finished work just as cancel arrived)
		return nil
	})
	raceJob, err := q.Enqueue(ctx, Job{Type: "edge.ignore_cancel"})
	if err != nil {
		t.Fatalf("Enqueue raceJob failed: %v", err)
	}
	raceDone := make(chan error, 1)
	go func() {
		_, err := q.ProcessNext(ctx)
		raceDone <- err
	}()
	<-ignoreEntered
	if err := q.CancelJobWithReason(ctx, raceJob.ID, "late cancel request"); err != nil {
		t.Fatalf("CancelJobWithReason on raceJob failed: %v", err)
	}
	close(ignoreRelease)
	if err := <-raceDone; err != nil {
		t.Fatalf("ProcessNext raceJob failed: %v", err)
	}
	rSnap, _ := q.Get(raceJob.ID)
	if rSnap.Status != StatusCompleted {
		t.Fatalf("expected job that returned nil despite cancel request to be %q, got %q", StatusCompleted, rSnap.Status)
	}
	if rSnap.CancelAcknowledged {
		t.Fatalf("expected CancelAcknowledged=false when handler completed despite cancel request")
	}
	if rSnap.CancelRequestedAt.IsZero() || rSnap.CancelReason != "late cancel request" {
		t.Fatalf("expected CancelRequestedAt and CancelReason preserved on completed job, got %+v", rSnap)
	}

	// 3. Cancellation while an external effect is EffectInFlight:
	// Must transition to StatusUncertain (not StatusCancelled) and block ConflictCancelPrevious until reconciled.
	inFlightEntered := make(chan struct{})
	q.Register("edge.cancel_inflight", func(jctx context.Context, job Job) error {
		if err := BeginExternalEffect(jctx, "ext-call", "mutate external system", nil); err != nil {
			return err
		}
		close(inFlightEntered)
		<-jctx.Done()
		return context.Cause(jctx)
	})
	inFlightJob, err := q.Enqueue(ctx, Job{
		Type:           "edge.cancel_inflight",
		TenantID:       "t1",
		ResourceKey:    "res:inflight",
		ConflictPolicy: ConflictReject,
	})
	if err != nil {
		t.Fatalf("Enqueue inFlightJob failed: %v", err)
	}
	inFlightDone := make(chan error, 1)
	go func() {
		_, err := q.ProcessNext(ctx)
		inFlightDone <- err
	}()
	<-inFlightEntered
	if err := q.CancelJobWithReason(ctx, inFlightJob.ID, "cancel during external call"); err != nil {
		t.Fatalf("CancelJobWithReason on inFlightJob failed: %v", err)
	}
	if err := <-inFlightDone; err != nil {
		t.Fatalf("ProcessNext inFlightJob failed: %v", err)
	}
	ifSnap, _ := q.Get(inFlightJob.ID)
	if ifSnap.Status != StatusUncertain || ifSnap.CancelAcknowledged {
		t.Fatalf("expected job cancelled with in-flight effect to enter StatusUncertain (CancelAcknowledged=false), got %+v", ifSnap)
	}
	// Attempting ConflictCancelPrevious on "res:inflight" while StatusUncertain must be rejected with ErrConflictingJob!
	if _, err := q.Enqueue(ctx, Job{
		Type:           "edge.cancel_inflight",
		TenantID:       "t1",
		ResourceKey:    "res:inflight",
		ConflictPolicy: ConflictCancelPrevious,
	}); !errors.Is(err, ErrConflictingJob) {
		t.Fatalf("expected ConflictCancelPrevious to reject when existing job on resource is StatusUncertain, got %v", err)
	}

	// 4. Job Timeout (context.DeadlineExceeded) distinct from cancellation:
	q.Register("edge.timeout", func(jctx context.Context, job Job) error {
		<-jctx.Done()
		return jctx.Err()
	})
	timeoutJob, err := q.Enqueue(ctx, Job{
		Type:        "edge.timeout",
		Timeout:     40 * time.Millisecond,
		MaxAttempts: 1,
	})
	if err != nil {
		t.Fatalf("Enqueue timeoutJob failed: %v", err)
	}
	if _, err := q.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext timeoutJob failed: %v", err)
	}
	toSnap, _ := q.Get(timeoutJob.ID)
	if toSnap.Status != StatusFailed || !strings.Contains(toSnap.LastError, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected timed-out job to be StatusFailed with DeadlineExceeded, got %+v", toSnap)
	}

	// 5. Queue worker pool graceful Shutdown:
	q.Register("edge.quick", func(jctx context.Context, job Job) error {
		return nil
	})
	_, _ = q.Enqueue(ctx, Job{Type: "edge.quick"})
	q.StartWorkers(ctx, 2)
	time.Sleep(50 * time.Millisecond)
	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("Queue.Shutdown failed: %v", err)
	}
}

func TestPerResourceFencingGenerationAndExternalEffectBoundaryGuard(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		DefaultMaxRetries: 3,
		JobTimeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	// Simulated external resource guard that enforces VerifyResourceLease right before applying any mutation.
	var extMu sync.Mutex
	var appliedMutations []string
	var lastAppliedResourceEpoch uint64

	applyFencedExternalMutation := func(fence ResourceFence, value string) error {
		extMu.Lock()
		defer extMu.Unlock()
		if err := q.VerifyResourceLease(fence.TenantID, fence.ResourceKey, fence.ResourceEpoch, fence.JobID, fence.LeaseEpoch, fence.LeaseToken); err != nil {
			return err
		}
		if fence.ResourceEpoch <= lastAppliedResourceEpoch {
			return ErrLeaseLost
		}
		lastAppliedResourceEpoch = fence.ResourceEpoch
		appliedMutations = append(appliedMutations, value)
		return nil
	}

	// Scenario A: Worker 1 passes preflight VerifyLease(jctx), then stalls BEFORE external mutation.
	// Worker 2 claims retry (ResourceEpoch=2) and mutates external resource. Worker 1 wakes up and is blocked at the external boundary!
	w1AtBarrier := make(chan struct{})
	w1Continue := make(chan struct{})
	var w1ExternalErr, w1CompleteErr error
	attempts := atomic.Int32{}

	q.Register("resource.fenced.deploy", func(jctx context.Context, job Job) error {
		att := attempts.Add(1)
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		fence, ok := CurrentResourceFence(jctx)
		if !ok {
			return errors.New("missing resource fence")
		}
		if att == 1 {
			// Pause Worker 1 AFTER preflight check and BEFORE external mutation
			close(w1AtBarrier)
			<-w1Continue
			w1ExternalErr = applyFencedExternalMutation(fence, "stale-worker-1")
			w1CompleteErr = CompleteExternalEffect(jctx, "switch-release", "stale-worker-1", nil)
			return w1ExternalErr
		}
		if err := BeginExternalEffect(jctx, "switch-release", "switch release", nil); err != nil {
			return err
		}
		if err := applyFencedExternalMutation(fence, "fresh-worker-2"); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "switch-release", "fresh-worker-2", nil)
	})

	j1, err := q.Enqueue(ctx, Job{
		Type:           "resource.fenced.deploy",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-prod",
		ConflictPolicy: ConflictReject,
	})
	if err != nil {
		t.Fatalf("Enqueue j1 failed: %v", err)
	}

	w1Done := make(chan struct{})
	go func() {
		_, _ = q.ProcessNext(ctx)
		close(w1Done)
	}()
	<-w1AtBarrier

	// Expire Worker 1's lease and reap
	q.mu.Lock()
	q.jobs[j1.ID].HeartbeatAt = time.Now().UTC().Add(-2 * time.Minute)
	q.mu.Unlock()
	if reaped, err := q.ReapStaleRunningJobs(ctx, 30*time.Second); err != nil || reaped != 1 {
		t.Fatalf("expected 1 job reaped, got %d (%v)", reaped, err)
	}

	// Run Worker 2 to completion (ResourceEpoch=2)
	if ran, err := q.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("Worker 2 ProcessNext failed: ran=%v err=%v", ran, err)
	}

	// Release stalled Worker 1 (ResourceEpoch=1)
	close(w1Continue)
	<-w1Done

	if !errors.Is(w1ExternalErr, ErrLeaseLost) {
		t.Fatalf("expected external resource guard to reject stalled Worker 1 with ErrLeaseLost, got %v", w1ExternalErr)
	}
	if !errors.Is(w1CompleteErr, ErrLeaseLost) {
		t.Fatalf("expected CompleteExternalEffect to reject stalled Worker 1 with ErrLeaseLost, got %v", w1CompleteErr)
	}

	// Scenario B: Superseding job (Job 3) on the same resource ("site:acme-prod") advances ResourceEpoch to 4,
	// fencing out a stalled worker from Job 2 (ResourceEpoch=3).
	job2AtBarrier := make(chan struct{})
	job2Continue := make(chan struct{})
	var job2ExternalErr error

	q.Register("resource.fenced.supersede", func(jctx context.Context, job Job) error {
		fence, _ := CurrentResourceFence(jctx)
		if job.Payload["role"] == "old-job" {
			close(job2AtBarrier)
			<-job2Continue
			job2ExternalErr = applyFencedExternalMutation(fence, "superseded-job-2")
			return job2ExternalErr
		}
		return applyFencedExternalMutation(fence, "superseding-job-3")
	})

	j2, err := q.Enqueue(ctx, Job{
		Type:           "resource.fenced.supersede",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-prod",
		ConflictPolicy: ConflictReject,
		Payload:        map[string]string{"role": "old-job"},
	})
	if err != nil {
		t.Fatalf("Enqueue j2 failed: %v", err)
	}

	j2Done := make(chan struct{})
	go func() {
		_, _ = q.ProcessNext(ctx)
		close(j2Done)
	}()
	<-job2AtBarrier

	// Enqueue Job 3 with ConflictCancelPrevious on "site:acme-prod"
	j3, err := q.Enqueue(ctx, Job{
		Type:           "resource.fenced.supersede",
		TenantID:       "tenant-acme",
		ResourceKey:    "site:acme-prod",
		ConflictPolicy: ConflictCancelPrevious,
		Payload:        map[string]string{"role": "new-job"},
	})
	if err != nil {
		t.Fatalf("Enqueue superseding j3 failed: %v", err)
	}

	// Reap stalled j2 so j3 can claim "site:acme-prod" with higher ResourceEpoch
	q.mu.Lock()
	q.jobs[j2.ID].HeartbeatAt = time.Now().UTC().Add(-2 * time.Minute)
	q.mu.Unlock()
	_, _ = q.ReapStaleRunningJobs(ctx, 30*time.Second)

	// Worker claims and runs j3 (ResourceEpoch=4)
	if ran, err := q.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("expected superseding j3 to run: ran=%v err=%v", ran, err)
	}

	// Unblock stalled j2 worker -> must be rejected by VerifyResourceLease!
	close(job2Continue)
	<-j2Done

	if !errors.Is(job2ExternalErr, ErrLeaseLost) {
		t.Fatalf("expected superseded Job 2 worker to fail VerifyResourceLease with ErrLeaseLost, got %v", job2ExternalErr)
	}

	j3Snap, _ := q.Get(j3.ID)
	if j3Snap.Status != StatusCompleted || j3Snap.ResourceEpoch != 4 {
		t.Fatalf("expected j3 completed with ResourceEpoch=4, got %+v", j3Snap)
	}
	if len(appliedMutations) != 2 || appliedMutations[0] != "fresh-worker-2" || appliedMutations[1] != "superseding-job-3" {
		t.Fatalf("expected only fenced mutations [fresh-worker-2, superseding-job-3], got %v", appliedMutations)
	}
}

// TestHelperQueueCrashChild is invoked in a child OS process by TestRealSubprocessSIGKILLCrashRecoveryAcrossThreeInterruptionPoints
// and killed with a real SIGKILL at deterministic external-effect boundaries.
func TestHelperQueueCrashChild(t *testing.T) {
	if os.Getenv("RAWGO_QUEUE_CRASH_HELPER") != "1" {
		return
	}
	storageFile := os.Getenv("RAWGO_QUEUE_STORAGE")
	artifactFile := os.Getenv("RAWGO_EXTERNAL_ARTIFACT")
	crashPoint := os.Getenv("RAWGO_CRASH_POINT")

	ctx := context.Background()
	q, err := New(Options{
		StoragePath:       storageFile,
		DefaultMaxRetries: 3,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "child New failed: %v\n", err)
		os.Exit(2)
	}

	q.Register("crash.test.job", func(jctx context.Context, job Job) error {
		if !IsStepCompleted(jctx, "step-prepare") {
			if err := RecordStep(jctx, "step-prepare", "completed", "prepared in child"); err != nil {
				return err
			}
		}
		if err := BeginExternalEffect(jctx, "write-artifact", "write external artifact file", map[string]string{
			"artifact_path": artifactFile,
		}); err != nil {
			return err
		}

		if crashPoint == "before_effect" {
			fmt.Println("READY_FOR_SIGKILL")
			_ = os.Stdout.Sync()
			select {}
		}

		if err := os.WriteFile(artifactFile, []byte("artifact-from-"+job.ID), 0o600); err != nil {
			return err
		}

		if crashPoint == "after_effect_before_ack" {
			fmt.Println("READY_FOR_SIGKILL")
			_ = os.Stdout.Sync()
			select {}
		}

		if err := CompleteExternalEffect(jctx, "write-artifact", artifactFile, nil); err != nil {
			return err
		}

		if crashPoint == "after_ack_before_final_step" {
			fmt.Println("READY_FOR_SIGKILL")
			_ = os.Stdout.Sync()
			select {}
		}

		return RecordStep(jctx, "step-finalize", "completed", "finalized")
	})

	if _, err := q.Enqueue(ctx, Job{
		ID:             "job_" + crashPoint,
		Type:           "crash.test.job",
		TenantID:       "tenant-crash",
		ResourceKey:    "res:" + crashPoint,
		ConflictPolicy: ConflictReject,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "child Enqueue failed: %v\n", err)
		os.Exit(2)
	}

	_, _ = q.ProcessNext(ctx)
}

func TestRealSubprocessSIGKILLCrashRecoveryAcrossThreeInterruptionPoints(t *testing.T) {
	ctx := context.Background()

	runCrashScenario := func(t *testing.T, crashPoint string, expectUncertain bool, expectOutcome ReconcileOutcome) {
		t.Helper()
		dir := t.TempDir()
		storageFile := filepath.Join(dir, "queue.json")
		artifactFile := filepath.Join(dir, "external_artifact.txt")

		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperQueueCrashChild$")
		cmd.Env = append(os.Environ(),
			"RAWGO_QUEUE_CRASH_HELPER=1",
			"RAWGO_QUEUE_STORAGE="+storageFile,
			"RAWGO_EXTERNAL_ARTIFACT="+artifactFile,
			"RAWGO_CRASH_POINT="+crashPoint,
		)
		stdoutPipe, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatalf("StdoutPipe failed: %v", err)
		}
		var stderrBuf bytes.Buffer
		cmd.Stderr = &stderrBuf

		if err := cmd.Start(); err != nil {
			t.Fatalf("cmd.Start failed: %v", err)
		}

		readyCh := make(chan struct{})
		go func() {
			buf := make([]byte, 256)
			var acc string
			for {
				n, rerr := stdoutPipe.Read(buf)
				if n > 0 {
					acc += string(buf[:n])
					if strings.Contains(acc, "READY_FOR_SIGKILL") {
						close(readyCh)
						return
					}
				}
				if rerr != nil {
					return
				}
			}
		}()

		select {
		case <-readyCh:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for child READY_FOR_SIGKILL (%s); stderr=%s", crashPoint, stderrBuf.String())
		}

		// Deliver real OS SIGKILL to child process!
		if err := cmd.Process.Kill(); err != nil {
			t.Fatalf("cmd.Process.Kill failed: %v", err)
		}
		_ = cmd.Wait()

		// Open a fresh Queue instance on the persisted storage file
		qRecovered, err := New(Options{
			StoragePath:       storageFile,
			DefaultMaxRetries: 3,
		})
		if err != nil {
			t.Fatalf("New queue after SIGKILL (%s) failed: %v", crashPoint, err)
		}

		jobID := "job_" + crashPoint
		snap, ok := qRecovered.Get(jobID)
		if !ok {
			t.Fatalf("expected job %s persisted on disk after SIGKILL", jobID)
		}

		if expectUncertain {
			if snap.Status != StatusUncertain {
				t.Fatalf("expected job %s status %q after SIGKILL at %s, got %q", jobID, StatusUncertain, crashPoint, snap.Status)
			}
			var observedOutcome ReconcileOutcome
			qRecovered.RegisterReconciler("crash.test.job", func(rctx context.Context, job Job, effect ExternalEffectRecord) (ReconcileResult, error) {
				p := effect.Metadata["artifact_path"]
				if _, statErr := os.Stat(p); statErr == nil {
					observedOutcome = ReconcileConfirmedCompleted
					return ReconcileResult{
						Outcome:     ReconcileConfirmedCompleted,
						ExternalRef: p,
						Note:        "artifact file verified on disk after SIGKILL",
						CompleteJob: false, // continue to step-finalize
					}, nil
				}
				observedOutcome = ReconcileConfirmedAbsent
				return ReconcileResult{
					Outcome: ReconcileConfirmedAbsent,
					Note:    "artifact file absent on disk; safe to re-execute",
				}, nil
			})
			resolved, err := qRecovered.ReconcileUncertainJobs(ctx)
			if err != nil || resolved != 1 {
				t.Fatalf("expected ReconcileUncertainJobs to resolve 1 job, got %d (%v)", resolved, err)
			}
			if observedOutcome != expectOutcome {
				t.Fatalf("expected reconcile outcome %q for %s, got %q", expectOutcome, crashPoint, observedOutcome)
			}
		} else {
			// For after_ack_before_final_step, CompleteExternalEffect was already persisted,
			// so loadFromDiskLocked recovers StatusRunning -> StatusPending directly!
			if snap.Status != StatusPending {
				t.Fatalf("expected job %s status %q after SIGKILL at %s, got %q", jobID, StatusPending, crashPoint, snap.Status)
			}
		}

		externalWriteCount := atomic.Int32{}
		finalizeCount := atomic.Int32{}
		qRecovered.Register("crash.test.job", func(jctx context.Context, job Job) error {
			if !IsStepCompleted(jctx, "step-prepare") {
				t.Fatalf("expected step-prepare checkpoint preserved across SIGKILL (%s)", crashPoint)
			}
			ef, exists := GetExternalEffect(jctx, "write-artifact")
			if !exists || (ef.Status != EffectCompleted && ef.Status != EffectReconciledCompleted) {
				if err := BeginExternalEffect(jctx, "write-artifact", "write external artifact file", map[string]string{
					"artifact_path": artifactFile,
				}); err != nil {
					return err
				}
				externalWriteCount.Add(1)
				if err := os.WriteFile(artifactFile, []byte("artifact-from-"+job.ID), 0o600); err != nil {
					return err
				}
				if err := CompleteExternalEffect(jctx, "write-artifact", artifactFile, nil); err != nil {
					return err
				}
			}
			finalizeCount.Add(1)
			return RecordStep(jctx, "step-finalize", "completed", "finalized after recovery")
		})

		ran, err := qRecovered.ProcessNext(ctx)
		if err != nil || !ran {
			t.Fatalf("qRecovered.ProcessNext (%s) failed: ran=%v err=%v", crashPoint, ran, err)
		}

		finalSnap, _ := qRecovered.Get(jobID)
		if finalSnap.Status != StatusCompleted {
			t.Fatalf("expected final status %q for %s, got %q", StatusCompleted, crashPoint, finalSnap.Status)
		}
		if crashPoint == "before_effect" && externalWriteCount.Load() != 1 {
			t.Fatalf("expected external write to execute once on recovery for before_effect, got %d", externalWriteCount.Load())
		}
		if crashPoint != "before_effect" && externalWriteCount.Load() != 0 {
			t.Fatalf("expected external write NOT to repeat on recovery for %s, got %d", crashPoint, externalWriteCount.Load())
		}
		if finalizeCount.Load() != 1 {
			t.Fatalf("expected step-finalize to run once on recovery for %s, got %d", crashPoint, finalizeCount.Load())
		}
	}

	t.Run("SIGKILL_BeforeExternalEffect", func(t *testing.T) {
		runCrashScenario(t, "before_effect", true, ReconcileConfirmedAbsent)
	})
	t.Run("SIGKILL_AfterExternalEffectBeforeAck", func(t *testing.T) {
		runCrashScenario(t, "after_effect_before_ack", true, ReconcileConfirmedCompleted)
	})
	t.Run("SIGKILL_AfterAckBeforeFinalStep", func(t *testing.T) {
		runCrashScenario(t, "after_ack_before_final_step", false, "")
	})
	t.Run("CorruptedStorageFileFailsDeterministically", func(t *testing.T) {
		badFile := filepath.Join(t.TempDir(), "corrupt_queue.json")
		if err := os.WriteFile(badFile, []byte(`[{"id":"job_1","status":"running"`), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		if _, err := New(Options{StoragePath: badFile}); err == nil {
			t.Fatalf("expected New with truncated JSON storage file to return an error")
		}

		// Also verify NDJSON WAL truncated line and CRC32 mismatch detection
		badWALTruncated := filepath.Join(t.TempDir(), "truncated_wal.log")
		if err := os.WriteFile(badWALTruncated, []byte(`{"op":"upsert","crc":12345,"data":{"id":"j1"}}`), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		if _, err := New(Options{StoragePath: badWALTruncated}); err == nil {
			t.Fatalf("expected New with truncated WAL line (missing newline) to return an error")
		}

		badWALCRC := filepath.Join(t.TempDir(), "corrupt_crc_wal.log")
		if err := os.WriteFile(badWALCRC, []byte("{\"op\":\"upsert\",\"crc\":999999,\"data\":{\"id\":\"j1\",\"type\":\"t\",\"status\":\"pending\"}}\n"), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		if _, err := New(Options{StoragePath: badWALCRC}); err == nil {
			t.Fatalf("expected New with corrupted WAL CRC32 to return an error")
		}
	})
}

func TestDurableLifecycleCostBreakdownAndIncrementalWALImprovements(t *testing.T) {
	ctx := context.Background()

	runScenario := func(t *testing.T, legacy bool, preseedRetained int, jobsToRun int, concurrency int) (PersistenceStats, time.Duration, time.Duration) {
		t.Helper()
		dir := t.TempDir()
		storagePath := filepath.Join(dir, "queue_cost.log")
		q, err := New(Options{
			StoragePath:                   storagePath,
			MaxPending:                    preseedRetained + jobsToRun + 100,
			MaxEventsPerJob:               32,
			LegacyFullSnapshotPersistence: legacy,
		})
		if err != nil {
			t.Fatalf("New queue failed: %v", err)
		}
		defer func() {
			_ = q.Shutdown(ctx)
		}()

		q.Register("noop.seed", func(jctx context.Context, job Job) error {
			return nil
		})
		q.Register("deploy.lifecycle", func(jctx context.Context, job Job) error {
			if err := VerifyLease(jctx); err != nil {
				return err
			}
			_ = q.UpdateProgress(jctx, job.ID, 20, "validating release artifact and runtime prerequisites")
			_ = AppendLog(jctx, "validate-release", "PHP 8.2.35 + Node v24.21.0 + MariaDB 12.3.3 verified", nil)
			if err := RecordStep(jctx, "validate-release", "completed", "release verified"); err != nil {
				return err
			}
			_ = q.UpdateProgress(jctx, job.ID, 60, "switching current symlink and reloading rawpress serve")
			if err := BeginExternalEffect(jctx, "activate-release", "switch symlink and reload rawpress bridge", map[string]string{
				"release": "rel-002",
			}); err != nil {
				return err
			}
			if err := CompleteExternalEffect(jctx, "activate-release", "rel-002", nil); err != nil {
				return err
			}
			_ = q.UpdateProgress(jctx, job.ID, 100, "release rel-002 active and healthy")
			return nil
		})

		// Pre-seed retained completed jobs to simulate growing retained history
		for i := 0; i < preseedRetained; i++ {
			j := Job{
				ID:          fmt.Sprintf("seed_%04d", i),
				Type:        "noop.seed",
				Queue:       "default",
				Status:      StatusCompleted,
				Progress:    100,
				Payload:     map[string]string{"site": fmt.Sprintf("site-%d", i), "release": "rel-000", "summary": strings.Repeat("x", 128)},
				CreatedAt:   time.Now().UTC(),
				UpdatedAt:   time.Now().UTC(),
				CompletedAt: time.Now().UTC(),
			}
			q.mu.Lock()
			j.Seq = q.seq.Add(1)
			q.appendJobEventLocked(&j, "job.enqueued", "seeded", "", 0, nil)
			q.appendJobEventLocked(&j, "job.completed", "seeded complete", "", 100, nil)
			q.jobs[j.ID] = &j
			q.order = append(q.order, j.ID)
			q.syncJobIndexesLocked(&j)
			q.mu.Unlock()
		}
		if preseedRetained > 0 {
			if err := q.CompactStorage(); err != nil {
				t.Fatalf("CompactStorage preseed failed: %v", err)
			}
		}
		q.ResetPersistenceStats()

		// Measure concurrent read probe latency while durable transitions execute
		var maxReadProbeLatency atomic.Int64
		stopReads := make(chan struct{})
		readWG := sync.WaitGroup{}
		readWG.Add(1)
		go func() {
			defer readWG.Done()
			for {
				select {
				case <-stopReads:
					return
				case <- time.After(500 * time.Microsecond):
					t0 := time.Now()
					_ = q.Stats()
					if d := time.Since(t0).Nanoseconds(); d > maxReadProbeLatency.Load() {
						maxReadProbeLatency.Store(d)
					}
				}
			}
		}()

		startWall := time.Now()
		if concurrency <= 1 {
			for i := 0; i < jobsToRun; i++ {
				j, err := q.Enqueue(ctx, Job{
					Type:           "deploy.lifecycle",
					TenantID:       "tenant-1",
					ResourceKey:    fmt.Sprintf("site:seq-%d", i),
					ConflictPolicy: ConflictSerialize,
					Payload:        map[string]string{"release": "rel-002"},
				})
				if err != nil {
					t.Fatalf("Enqueue failed: %v", err)
				}
				if _, err := q.ProcessNext(ctx); err != nil {
					t.Fatalf("ProcessNext failed: %v", err)
				}
				_, _ = q.JobEventsSince(j.ID, 0)
			}
		} else {
			var wg sync.WaitGroup
			perWorker := jobsToRun / concurrency
			for w := 0; w < concurrency; w++ {
				wg.Add(1)
				go func(workerIdx int) {
					defer wg.Done()
					qName := fmt.Sprintf("q-%d", workerIdx)
					for k := 0; k < perWorker; k++ {
						j, err := q.Enqueue(ctx, Job{
							Type:           "deploy.lifecycle",
							Queue:          qName,
							TenantID:       fmt.Sprintf("tenant-%d", workerIdx),
							ResourceKey:    fmt.Sprintf("site:w%d-%d", workerIdx, k),
							ConflictPolicy: ConflictSerialize,
							Payload:        map[string]string{"release": "rel-002"},
						})
						if err != nil {
							t.Errorf("concurrent Enqueue failed: %v", err)
							return
						}
						if _, err := q.ProcessNextFromQueues(ctx, qName); err != nil {
							t.Errorf("concurrent ProcessNextFromQueues failed: %v", err)
							return
						}
						_, _ = q.JobEventsSince(j.ID, 0)
					}
				}(w)
			}
			wg.Wait()
		}
		elapsed := time.Since(startWall)
		close(stopReads)
		readWG.Wait()
		capturedStats := q.PersistenceStats()
		q.closeStorageFile()

		// Verify reload from disk preserves exact job counts and statuses
		qReloaded, err := New(Options{StoragePath: storagePath})
		if err != nil {
			t.Fatalf("reload after scenario (legacy=%v) failed: %v", legacy, err)
		}
		st := qReloaded.Stats()
		if st.Completed != preseedRetained+jobsToRun {
			t.Fatalf("expected %d completed jobs after reload, got %d", preseedRetained+jobsToRun, st.Completed)
		}
		_ = qReloaded.Shutdown(ctx)

		return capturedStats, elapsed, time.Duration(maxReadProbeLatency.Load())
	}

	// 1. Growing retained state (250 retained jobs, 3 new lifecycle jobs)
	legacyStats, legacyDur, legacyMaxRead := runScenario(t, true, 250, 3, 1)
	walStats, walDur, walMaxRead := runScenario(t, false, 250, 3, 1)

	t.Logf("[Growing Retained State: 250 retained jobs, 3 lifecycle ops]"+
		"\n  Legacy Full-Snapshot: wall=%v bytes=%d syncCalls=%d dirSyncCalls=%d serialize=%v sync=%v mutexHold=%v maxReadProbe=%v"+
		"\n  Incremental WAL:      wall=%v bytes=%d syncCalls=%d dirSyncCalls=%d serialize=%v sync=%v mutexHold=%v maxReadProbe=%v",
		legacyDur, legacyStats.BytesWritten, legacyStats.SyncCalls, legacyStats.DirSyncCalls,
		time.Duration(legacyStats.SerializeNanos), time.Duration(legacyStats.SyncNanos), time.Duration(legacyStats.MutexHoldNanos), legacyMaxRead,
		walDur, walStats.BytesWritten, walStats.SyncCalls, walStats.DirSyncCalls,
		time.Duration(walStats.SerializeNanos), time.Duration(walStats.SyncNanos), time.Duration(walStats.MutexHoldNanos), walMaxRead,
	)

	if walStats.BytesWritten*10 >= legacyStats.BytesWritten {
		t.Fatalf("expected Incremental WAL to write >10x fewer bytes than Legacy Full-Snapshot at 250 retained jobs: wal=%d legacy=%d",
			walStats.BytesWritten, legacyStats.BytesWritten)
	}
	if walStats.DirSyncCalls != 0 {
		t.Fatalf("expected 0 DirSyncCalls during Incremental WAL transitions on existing log, got %d (legacy had %d)",
			walStats.DirSyncCalls, legacyStats.DirSyncCalls)
	}
	if walStats.MutexHoldNanos*10 >= legacyStats.MutexHoldNanos {
		t.Fatalf("expected Incremental WAL mutex hold time to be >10x lower than Legacy Full-Snapshot (sync outside lock): wal=%v legacy=%v",
			time.Duration(walStats.MutexHoldNanos), time.Duration(legacyStats.MutexHoldNanos))
	}

	// 2. Concurrent independent resources (4 parallel resources, 4 jobs total, 50 retained jobs)
	concLegacyStats, concLegacyDur, _ := runScenario(t, true, 50, 4, 4)
	concWALStats, concWALDur, _ := runScenario(t, false, 50, 4, 4)

	t.Logf("[Concurrent 4 Independent Resources, 50 retained jobs]"+
		"\n  Legacy Full-Snapshot: wall=%v bytes=%d syncCalls=%d dirSyncCalls=%d mutexHold=%v"+
		"\n  Incremental WAL:      wall=%v bytes=%d syncCalls=%d dirSyncCalls=%d batchCoalesced=%d mutexHold=%v",
		concLegacyDur, concLegacyStats.BytesWritten, concLegacyStats.SyncCalls, concLegacyStats.DirSyncCalls, time.Duration(concLegacyStats.MutexHoldNanos),
		concWALDur, concWALStats.BytesWritten, concWALStats.SyncCalls, concWALStats.DirSyncCalls, concWALStats.BatchCoalescedCalls, time.Duration(concWALStats.MutexHoldNanos),
	)

	if concWALDur >= concLegacyDur {
		t.Fatalf("expected Concurrent Incremental WAL (%v) to complete faster than Legacy Full-Snapshot (%v)", concWALDur, concLegacyDur)
	}
}

func BenchmarkQueueOperationalLifecycleDiskBacked(b *testing.B) {
	ctx := context.Background()
	storageFile := filepath.Join(b.TempDir(), "bench_queue.json")
	q, err := New(Options{
		StoragePath:     storageFile,
		MaxPending:      b.N + 100,
		MaxEventsPerJob: 32,
	})
	if err != nil {
		b.Fatalf("New queue failed: %v", err)
	}

	q.Register("bench.disk.op", func(jctx context.Context, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "step-1", "completed", "ok"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "eff-1", "external call", nil); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "eff-1", "ref-1", nil)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j, err := q.Enqueue(ctx, Job{
			Type:           "bench.disk.op",
			TenantID:       "t1",
			ResourceKey:    "res-1",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			b.Fatalf("Enqueue failed: %v", err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			b.Fatalf("ProcessNext failed: %v", err)
		}
		_, _ = q.JobEventsSince(j.ID, 0)
		if i%64 == 63 {
			_, _ = q.PurgeCompleted(ctx, 0)
		}
	}
}

func BenchmarkQueueOperationalLifecycle(b *testing.B) {
	ctx := context.Background()
	q, err := New(Options{
		MaxPending:      b.N + 100,
		MaxEventsPerJob: 32,
	})
	if err != nil {
		b.Fatalf("New queue failed: %v", err)
	}

	q.Register("bench.op", func(jctx context.Context, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "step-1", "completed", "ok"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "eff-1", "external call", nil); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "eff-1", "ref-1", nil)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j, err := q.Enqueue(ctx, Job{
			Type:           "bench.op",
			TenantID:       "t1",
			ResourceKey:    "res-1",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			b.Fatalf("Enqueue failed: %v", err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			b.Fatalf("ProcessNext failed: %v", err)
		}
		_, _ = q.JobEventsSince(j.ID, 0)
	}
}

func TestSingleWriterOwnershipEnforcementInProcessAndCrossProcess(t *testing.T) {
	if os.Getenv("RAWGO_QUEUE_LOCK_CHILD") == "1" {
		storagePath := os.Getenv("RAWGO_QUEUE_LOCK_PATH")
		_, err := New(Options{StoragePath: storagePath})
		if errors.Is(err, ErrStorageLocked) {
			fmt.Fprintf(os.Stdout, "LOCKED_OK:%v\n", err)
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "expected ErrStorageLocked in child, got: %v\n", err)
		os.Exit(2)
	}

	ctx := context.Background()
	storagePath := filepath.Join(t.TempDir(), "single_writer.wal")

	q1, err := New(Options{StoragePath: storagePath})
	if err != nil {
		t.Fatalf("New q1 failed: %v", err)
	}
	defer func() { _ = q1.Shutdown(ctx) }()

	// 1. In-process second writer on same StoragePath must be rejected with ErrStorageLocked
	if _, err := New(Options{StoragePath: storagePath}); !errors.Is(err, ErrStorageLocked) {
		t.Fatalf("expected in-process second writer to fail with ErrStorageLocked, got %v", err)
	}

	// 2. Cross-process second writer via real OS subprocess must be rejected with ErrStorageLocked (via flock)
	cmd := exec.Command(os.Args[0], "-test.run=^TestSingleWriterOwnershipEnforcementInProcessAndCrossProcess$")
	cmd.Env = append(os.Environ(),
		"RAWGO_QUEUE_LOCK_CHILD=1",
		"RAWGO_QUEUE_LOCK_PATH="+storagePath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "LOCKED_OK:") {
		t.Fatalf("expected cross-process child to report LOCKED_OK (ErrStorageLocked), err=%v out=%s", err, string(out))
	}

	// 3. After q1 shuts down cleanly, a new writer can acquire the lock and open StoragePath
	if err := q1.Shutdown(ctx); err != nil {
		t.Fatalf("q1.Shutdown failed: %v", err)
	}
	q2, err := New(Options{StoragePath: storagePath})
	if err != nil {
		t.Fatalf("expected New q2 after q1.Shutdown to succeed, got %v", err)
	}
	_ = q2.Shutdown(ctx)
}

func TestWALAndSnapshotCompactionSubprocessSIGKILLAcrossStages(t *testing.T) {
	if os.Getenv("RAWGO_COMPACT_CRASH_CHILD") == "1" {
		runWALCompactionCrashChild()
		return
	}

	ctx := context.Background()

	// Part A: Threshold-triggered compaction, PurgeCompleted + ResourceEpoch preservation, and clean Shutdown compaction
	t.Run("ThresholdAndShutdownCompactionPreservesResourceEpochs", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "compact_epochs.wal")
		q, err := New(Options{
			StoragePath:         storagePath,
			CompactionThreshold: 10, // compact automatically after 10 WAL records
		})
		if err != nil {
			t.Fatalf("New queue failed: %v", err)
		}

		var observedResourceEpochs []uint64
		q.Register("site.op", func(jctx context.Context, job Job) error {
			fence, ok := CurrentResourceFence(jctx)
			if !ok {
				return errors.New("missing resource fence")
			}
			observedResourceEpochs = append(observedResourceEpochs, fence.ResourceEpoch)
			if err := RecordStep(jctx, "step-1", "completed", "done"); err != nil {
				return err
			}
			return nil
		})

		// Run 4 jobs on the same resource (each job generates Enqueue + Claim + Step + Complete = 4 WAL records -> 16 records total)
		for i := 0; i < 4; i++ {
			if _, err := q.Enqueue(ctx, Job{
				Type:           "site.op",
				TenantID:       "tenant-1",
				ResourceKey:    "site:alpha",
				ConflictPolicy: ConflictSerialize,
			}); err != nil {
				t.Fatalf("Enqueue %d failed: %v", i, err)
			}
			if _, err := q.ProcessNext(ctx); err != nil {
				t.Fatalf("ProcessNext %d failed: %v", i, err)
			}
		}

		pStats := q.PersistenceStats()
		if pStats.Compactions < 1 {
			t.Fatalf("expected automatic threshold compaction to have run (>=1), got %d", pStats.Compactions)
		}

		// Purge all completed jobs so 0 jobs remain for "site:alpha", then compact and shut down.
		// ResourceEpochs["tenant-1\x00site:alpha"] (which is 4) MUST still be preserved in the snapshot header!
		purged, err := q.PurgeCompleted(ctx, 0)
		if err != nil || purged != 4 {
			t.Fatalf("PurgeCompleted: purged=%d err=%v, want 4", purged, err)
		}
		if err := q.CompactStorage(); err != nil {
			t.Fatalf("CompactStorage after purge failed: %v", err)
		}
		// Enqueue one pending job before Shutdown so Shutdown compacts trailing WAL records
		pendingAfterPurge, err := q.Enqueue(ctx, Job{
			Type:           "site.op",
			TenantID:       "tenant-1",
			ResourceKey:    "site:alpha",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			t.Fatalf("Enqueue pendingAfterPurge failed: %v", err)
		}
		if err := q.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}

		// Reopen queue from compacted snapshot and run the pending job: its ResourceEpoch MUST be 5 (not reset to 1!)
		qReload, err := New(Options{StoragePath: storagePath})
		if err != nil {
			t.Fatalf("New qReload failed: %v", err)
		}
		defer func() { _ = qReload.Shutdown(ctx) }()

		var reloadedResourceEpoch uint64
		qReload.Register("site.op", func(jctx context.Context, job Job) error {
			fence, _ := CurrentResourceFence(jctx)
			reloadedResourceEpoch = fence.ResourceEpoch
			return nil
		})
		if _, err := qReload.ProcessNext(ctx); err != nil {
			t.Fatalf("qReload.ProcessNext failed: %v", err)
		}
		if reloadedResourceEpoch != 5 {
			t.Fatalf("expected ResourceEpoch to advance monotonically to 5 after PurgeCompleted + Compaction + Reload, got %d (prior=%v)",
				reloadedResourceEpoch, observedResourceEpochs)
		}
		got, ok := qReload.Get(pendingAfterPurge.ID)
		if !ok || got.Status != StatusCompleted || got.ResourceEpoch != 5 {
			t.Fatalf("expected reloaded job completed with ResourceEpoch=5, got %+v", got)
		}
	})

	// Part B: Real OS subprocess SIGKILL across every stage of snapshot compaction + post-snapshot WAL appends
	stages := []CompactionStage{
		CompactionAfterTempWriteBeforeSync,
		CompactionAfterTempSyncBeforeRename,
		CompactionAfterRenameBeforeDirSync,
		CompactionAfterReopen,
	}

	for _, stage := range stages {
		stage := stage
		t.Run("SubprocessSIGKILL_"+string(stage), func(t *testing.T) {
			storagePath := filepath.Join(t.TempDir(), "sigkill_compact_"+string(stage)+".wal")
			cmd := exec.Command(os.Args[0], "-test.run=^TestWALAndSnapshotCompactionSubprocessSIGKILLAcrossStages$")
			cmd.Env = append(os.Environ(),
				"RAWGO_COMPACT_CRASH_CHILD=1",
				"RAWGO_COMPACT_STORAGE_PATH="+storagePath,
				"RAWGO_COMPACT_STAGE="+string(stage),
			)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("expected child process for stage %s to be killed by SIGKILL, but it exited 0: %s", stage, string(out))
			}

			// Recover queue in parent process and verify all invariants:
			// 1. Job 1 ("job-completed-1") was completed before compaction -> remains StatusCompleted with step-a completed.
			// 2. Job 2 ("job-inflight-2") had BeginExternalEffect("dns-cutover") in flight -> transitions to StatusUncertain
			//    with LeaseEpoch=1, ResourceEpoch=1, and step-prep completed.
			// 3. If stage == CompactionAfterReopen, Job 3 ("job-post-compact-3") was appended to the reopened WAL
			//    AFTER snapshot compaction before SIGKILL -> must also be present as StatusPending!
			qRec, err := New(Options{StoragePath: storagePath})
			if err != nil {
				t.Fatalf("New qRec after SIGKILL at stage %s failed: %v (child out=%s)", stage, err, string(out))
			}
			defer func() { _ = qRec.Shutdown(ctx) }()

			j1, ok := qRec.Get("job-completed-1")
			if !ok || j1.Status != StatusCompleted || len(j1.Steps) != 1 || j1.Steps[0].Name != "step-a" {
				t.Fatalf("[stage %s] expected job-completed-1 to be preserved as StatusCompleted with step-a, got %+v (ok=%v)", stage, j1, ok)
			}

			j2, ok := qRec.Get("job-inflight-2")
			if !ok || j2.Status != StatusUncertain {
				t.Fatalf("[stage %s] expected job-inflight-2 to recover as StatusUncertain, got %+v (ok=%v)", stage, j2, ok)
			}
			if j2.LeaseEpoch != 1 || j2.ResourceEpoch != 1 {
				t.Fatalf("[stage %s] expected job-inflight-2 LeaseEpoch=1 ResourceEpoch=1, got LeaseEpoch=%d ResourceEpoch=%d",
					stage, j2.LeaseEpoch, j2.ResourceEpoch)
			}
			if len(j2.Effects) != 1 || j2.Effects[0].Key != "dns-cutover" || j2.Effects[0].Status != EffectInFlight {
				t.Fatalf("[stage %s] expected job-inflight-2 to preserve EffectInFlight dns-cutover, got %+v", stage, j2.Effects)
			}

			if stage == CompactionAfterReopen {
				j3, ok := qRec.Get("job-post-compact-3")
				if !ok || j3.Status != StatusPending {
					t.Fatalf("[stage %s] expected post-compaction WAL job-post-compact-3 to survive recovery, got %+v (ok=%v)", stage, j3, ok)
				}
			}

			// Reconcile job-inflight-2 and run it to completion; verify LeaseEpoch advances to 2 and ResourceEpoch advances to 2
			qRec.Register("basic.job", func(jctx context.Context, job Job) error {
				return RecordStep(jctx, "step-a", "completed", "done-a")
			})
			qRec.RegisterReconciler("deploy.cutover", func(rctx context.Context, job Job, effect ExternalEffectRecord) (ReconcileResult, error) {
				return ReconcileResult{
					Outcome:     ReconcileConfirmedCompleted,
					ExternalRef: "dns-tx-777",
					Note:        "verified after compaction crash",
				}, nil
			})
			qRec.Register("deploy.cutover", func(jctx context.Context, job Job) error {
				if !IsStepCompleted(jctx, "step-prep") {
					return errors.New("expected step-prep to remain completed")
				}
				ef, ok := GetExternalEffect(jctx, "dns-cutover")
				if !ok || ef.Status != EffectReconciledCompleted || ef.ExternalRef != "dns-tx-777" {
					return fmt.Errorf("unexpected effect state: %+v", ef)
				}
				return RecordStep(jctx, "step-finish", "completed", "finished after recovery")
			})

			resolved, err := qRec.ReconcileUncertainJobs(ctx)
			if err != nil || resolved != 1 {
				t.Fatalf("[stage %s] ReconcileUncertainJobs: resolved=%d err=%v", stage, resolved, err)
			}
			for {
				ran, err := qRec.ProcessNext(ctx)
				if err != nil {
					t.Fatalf("[stage %s] ProcessNext after reconcile failed: %v", stage, err)
				}
				if !ran {
					break
				}
			}
			j2Final, _ := qRec.Get("job-inflight-2")
			if j2Final.Status != StatusCompleted || j2Final.LeaseEpoch != 2 || j2Final.ResourceEpoch != 2 {
				t.Fatalf("[stage %s] expected job-inflight-2 StatusCompleted with LeaseEpoch=2 ResourceEpoch=2, got %+v", stage, j2Final)
			}
		})
	}
}

func runWALCompactionCrashChild() {
	ctx := context.Background()
	storagePath := os.Getenv("RAWGO_COMPACT_STORAGE_PATH")
	targetStage := CompactionStage(os.Getenv("RAWGO_COMPACT_STAGE"))

	q, err := New(Options{
		StoragePath:           storagePath,
		DisableAutoCompaction: true,
		DefaultMaxRetries:     5,
		RetryBackoff:          5 * time.Millisecond,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "child New failed: %v\n", err)
		os.Exit(2)
	}

	q.Register("basic.job", func(jctx context.Context, job Job) error {
		return RecordStep(jctx, "step-a", "completed", "done-a")
	})

	// 1. Enqueue and complete job-completed-1
	if _, err := q.Enqueue(ctx, Job{
		ID:          "job-completed-1",
		Type:        "basic.job",
		TenantID:    "tenant-1",
		ResourceKey: "res-a",
	}); err != nil {
		os.Exit(3)
	}
	if _, err := q.ProcessNext(ctx); err != nil {
		os.Exit(4)
	}

	// 2. Enqueue job-inflight-2 and inside its handler trigger CompactStorage and SIGKILL at targetStage
	q.Register("deploy.cutover", func(jctx context.Context, job Job) error {
		if err := RecordStep(jctx, "step-prep", "completed", "prepared"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "dns-cutover", "switch DNS", nil); err != nil {
			return err
		}

		q.SetCompactionHook(func(stage CompactionStage) error {
			if stage == targetStage {
				if stage == CompactionAfterReopen {
					// Append one more WAL record after snapshot reopen before SIGKILL
					line, err := encodeWALRecordLine("upsert", 999, Job{
						ID:        "job-post-compact-3",
						Type:      "basic.job",
						Queue:     "default",
						Status:    StatusPending,
						CreatedAt: time.Now().UTC(),
						UpdatedAt: time.Now().UTC(),
						RunAt:     time.Now().UTC(),
					})
					if err == nil && q.storageFile != nil {
						_, _ = q.storageFile.Write(line)
						_ = q.storageFile.Sync()
					}
				}
				p, _ := os.FindProcess(os.Getpid())
				_ = p.Kill()
				time.Sleep(10 * time.Second)
			}
			return nil
		})

		// Trigger compaction while job-inflight-2 is running with EffectInFlight
		_ = q.compactSnapshotLocked()
		return nil
	})

	if _, err := q.Enqueue(ctx, Job{
		ID:             "job-inflight-2",
		Type:           "deploy.cutover",
		TenantID:       "tenant-1",
		ResourceKey:    "res-b",
		ConflictPolicy: ConflictSerialize,
	}); err != nil {
		os.Exit(5)
	}
	_, _ = q.ProcessNext(ctx)
	os.Exit(0)
}

func TestWALCorruptionBoundariesTornTailVsInteriorAndBoundedAllocations(t *testing.T) {
	ctx := context.Background()

	// 1. Torn trailing frame after >= 1 valid committed records is repaired by default and rejected in StrictRejectTornTail mode
	t.Run("TornTrailingFrameRepairAndStrictMode", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "torn_tail.wal")
		q, err := New(Options{
			StoragePath:           storagePath,
			DisableAutoCompaction: true,
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		j1, err := q.Enqueue(ctx, Job{ID: "job-valid-1", Type: "t"})
		if err != nil {
			t.Fatalf("Enqueue j1 failed: %v", err)
		}
		// Inject a torn tail write on the 2nd Enqueue
		q.SetFaultInjector(func(op StorageFaultOp, payload []byte) error {
			if op == FaultOpWALShortWrite {
				return errors.New("simulated power loss mid-frame")
			}
			return nil
		})
		if _, err := q.Enqueue(ctx, Job{ID: "job-torn-2", Type: "t"}); err == nil {
			t.Fatal("expected Enqueue with FaultOpWALShortWrite to return an error")
		}
		// Verify job-torn-2 was rolled back in memory on q
		if _, exists := q.Get("job-torn-2"); exists {
			t.Fatal("expected job-torn-2 to be rolled back in memory after short write")
		}
		q.closeStorageFile()

		// StrictRejectTornTail: true must reject the file with ErrCorruptStorage
		if _, err := New(Options{
			StoragePath:          storagePath,
			StrictRejectTornTail: true,
		}); !errors.Is(err, ErrCorruptStorage) {
			t.Fatalf("expected StrictRejectTornTail=true to return ErrCorruptStorage on torn tail, got %v", err)
		}

		// Default mode repairs the torn trailing frame, records TailRepairs=1, and preserves job-valid-1
		qRecovered, err := New(Options{StoragePath: storagePath})
		if err != nil {
			t.Fatalf("expected default recovery to repair torn tail after valid record, got %v", err)
		}
		defer func() { _ = qRecovered.Shutdown(ctx) }()

		pStats := qRecovered.PersistenceStats()
		if pStats.TailRepairs != 1 || pStats.TailBytesTruncated <= 0 {
			t.Fatalf("expected TailRepairs=1 and TailBytesTruncated>0, got %+v", pStats)
		}
		if _, ok := qRecovered.Get(j1.ID); !ok {
			t.Fatalf("expected committed job %s to survive torn-tail repair", j1.ID)
		}
		if _, ok := qRecovered.Get("job-torn-2"); ok {
			t.Fatal("expected uncommitted torn tail job-torn-2 to not exist after recovery")
		}
	})

	// 2. Truncated first line (0 prior valid records) must fail with ErrCorruptStorage
	t.Run("TruncatedFirstRecordFailsClosed", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "truncated_first.wal")
		if err := os.WriteFile(storagePath, []byte(`{"v":1,"op":"upsert","crc":12345,"data":{"id":"j1"`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Options{StoragePath: storagePath}); !errors.Is(err, ErrCorruptStorage) {
			t.Fatalf("expected truncated first record to fail with ErrCorruptStorage, got %v", err)
		}
	})

	// 3. Interior record CRC mismatch or invalid JSON must fail with ErrCorruptStorage (never silently skipped!)
	t.Run("InteriorCRCMismatchAndBadJSONFailClosed", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "interior_corrupt.wal")
		line1, _ := encodeWALRecordLine("upsert", 1, Job{ID: "j1", Type: "t", Status: StatusPending})
		line2CorruptCRC := []byte(`{"v":1,"op":"upsert","seq":2,"crc":999999,"data":{"id":"j2","type":"t","status":"pending"}}` + "\n")
		line3, _ := encodeWALRecordLine("upsert", 3, Job{ID: "j3", Type: "t", Status: StatusPending})
		combined := append(append([]byte{}, line1...), line2CorruptCRC...)
		combined = append(combined, line3...)
		if err := os.WriteFile(storagePath, combined, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Options{StoragePath: storagePath}); !errors.Is(err, ErrCorruptStorage) {
			t.Fatalf("expected interior CRC mismatch to fail with ErrCorruptStorage, got %v", err)
		}

		// Bad JSON in interior line
		badInterior := append(append([]byte{}, line1...), []byte(`{"v":1,"op":"upsert",BAD_JSON}`+"\n")...)
		badInterior = append(badInterior, line3...)
		if err := os.WriteFile(storagePath, badInterior, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Options{StoragePath: storagePath}); !errors.Is(err, ErrCorruptStorage) {
			t.Fatalf("expected interior bad JSON to fail with ErrCorruptStorage, got %v", err)
		}
	})

	// 4. Incompatible WAL / Snapshot version must fail with ErrCorruptStorage
	t.Run("IncompatibleVersionFailsClosed", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "bad_version.wal")
		badVerLine := []byte(`{"v":99,"op":"upsert","seq":1,"crc":0,"data":{"id":"j1"}}` + "\n")
		if err := os.WriteFile(storagePath, badVerLine, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Options{StoragePath: storagePath}); !errors.Is(err, ErrCorruptStorage) {
			t.Fatalf("expected incompatible WAL version 99 to fail with ErrCorruptStorage, got %v", err)
		}
	})

	// 5. Oversized WAL record exceeding MaxWALRecordBytes is rejected with bounded allocations
	t.Run("OversizedFrameRejectedWithBoundedAllocations", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "oversized.wal")
		// Write a 32 KiB line without newline or with newline, then open with MaxWALRecordBytes = 4096
		hugeLine := bytes.Repeat([]byte("A"), 32*1024)
		hugeLine = append(hugeLine, '\n')
		if err := os.WriteFile(storagePath, hugeLine, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Options{
			StoragePath:       storagePath,
			MaxWALRecordBytes: 4096,
		}); !errors.Is(err, ErrCorruptStorage) {
			t.Fatalf("expected oversized WAL record (>4096B) to fail with ErrCorruptStorage, got %v", err)
		}
	})
}

func TestPersistenceFailuresPreventDivergenceAndExternalEffectStart(t *testing.T) {
	ctx := context.Background()
	storagePath := filepath.Join(t.TempDir(), "fault_injection.wal")

	q, err := New(Options{
		StoragePath:           storagePath,
		DisableAutoCompaction: true,
		DefaultMaxRetries:     5,
		RetryBackoff:          5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	// 1. Enqueue failure rolls back in-memory state (including ConflictCancelPrevious target)
	baseJob, err := q.Enqueue(ctx, Job{
		ID:             "job-base-1",
		Type:           "deploy.op",
		TenantID:       "tenant-1",
		ResourceKey:    "site:one",
		ConflictPolicy: ConflictSerialize,
	})
	if err != nil {
		t.Fatalf("Enqueue baseJob failed: %v", err)
	}

	var activeFault atomic.Value
	q.SetFaultInjector(func(op StorageFaultOp, payload []byte) error {
		if target, ok := activeFault.Load().(StorageFaultOp); ok && target != "" && op == target {
			return fmt.Errorf("injected storage fault on %s (ENOSPC)", op)
		}
		return nil
	})

	activeFault.Store(FaultOpWALWrite)
	if _, err := q.Enqueue(ctx, Job{
		ID:             "job-supersede-fail",
		Type:           "deploy.op",
		TenantID:       "tenant-1",
		ResourceKey:    "site:one",
		ConflictPolicy: ConflictCancelPrevious,
	}); err == nil {
		t.Fatal("expected Enqueue to fail when FaultOpWALWrite is active")
	}
	// Verify job-supersede-fail is not in memory AND job-base-1 was restored to StatusPending!
	if _, exists := q.Get("job-supersede-fail"); exists {
		t.Fatal("expected failed Enqueue job-supersede-fail to be rolled back from memory")
	}
	if gotBase, ok := q.Get(baseJob.ID); !ok || gotBase.Status != StatusPending {
		t.Fatalf("expected baseJob to remain StatusPending when superseding Enqueue failed to persist, got %+v", gotBase)
	}

	// 2. Job claim failure in ProcessNext rolls back StatusPending, Attempts, LeaseEpoch, and ResourceEpoch and does NOT run handler
	handlerRan := atomic.Int32{}
	var failStepPersist atomic.Bool
	var failBeginEffectPersist atomic.Bool
	var failCompleteEffectPersist atomic.Bool
	externalSideEffectsExecuted := atomic.Int32{}

	q.Register("deploy.op", func(jctx context.Context, job Job) error {
		handlerRan.Add(1)
		if failStepPersist.Load() {
			activeFault.Store(FaultOpWALSync)
		}
		if err := RecordStep(jctx, "step-prepare", "completed", "prepared"); err != nil {
			return err
		}
		if failBeginEffectPersist.Load() {
			activeFault.Store(FaultOpWALWrite)
		}
		if err := BeginExternalEffect(jctx, "provider-cutover", "switch traffic", nil); err != nil {
			// Must return BEFORE external side effect executes!
			return err
		}
		// Execute external side effect only after BeginExternalEffect succeeded durably
		externalSideEffectsExecuted.Add(1)
		if failCompleteEffectPersist.Load() {
			activeFault.Store(FaultOpWALSync)
		}
		return CompleteExternalEffect(jctx, "provider-cutover", "cutover-ref-100", nil)
	})

	// Fail claim persistence on ProcessNext
	activeFault.Store(FaultOpWALSync)
	if ran, err := q.ProcessNext(ctx); err == nil || ran {
		t.Fatalf("expected ProcessNext claim to fail when FaultOpWALSync is active, got ran=%v err=%v", ran, err)
	}
	if handlerRan.Load() != 0 {
		t.Fatalf("expected handler NOT to run when claim persistence failed, got handlerRan=%d", handlerRan.Load())
	}
	gotAfterFailedClaim, _ := q.Get(baseJob.ID)
	if gotAfterFailedClaim.Status != StatusPending || gotAfterFailedClaim.Attempts != 0 || gotAfterFailedClaim.LeaseEpoch != 0 || gotAfterFailedClaim.ResourceEpoch != 0 {
		t.Fatalf("expected failed claim to roll back job state completely, got %+v", gotAfterFailedClaim)
	}
	activeFault.Store(StorageFaultOp(""))

	// 3. Fail RecordStep persistence -> step is rolled back in memory and external side effect never runs
	failStepPersist.Store(true)
	_, _ = q.ProcessNext(ctx)
	failStepPersist.Store(false)
	activeFault.Store(StorageFaultOp(""))

	gotAfterFailedStep, _ := q.Get(baseJob.ID)
	if len(gotAfterFailedStep.Steps) != 0 {
		t.Fatalf("expected failed RecordStep to roll back step in memory, got steps=%+v", gotAfterFailedStep.Steps)
	}
	if externalSideEffectsExecuted.Load() != 0 {
		t.Fatalf("expected 0 external side effects executed after failed RecordStep, got %d", externalSideEffectsExecuted.Load())
	}

	// 4. Fail BeginExternalEffect persistence -> EffectInFlight is rolled back in memory AND external side effect never starts!
	// Wait for retry backoff so job is due
	time.Sleep(60 * time.Millisecond)
	failBeginEffectPersist.Store(true)
	_, _ = q.ProcessNext(ctx)
	failBeginEffectPersist.Store(false)
	activeFault.Store(StorageFaultOp(""))

	gotAfterFailedBegin, _ := q.Get(baseJob.ID)
	if len(gotAfterFailedBegin.Effects) != 0 {
		t.Fatalf("expected failed BeginExternalEffect to roll back EffectInFlight in memory, got effects=%+v", gotAfterFailedBegin.Effects)
	}
	if gotAfterFailedBegin.Status == StatusUncertain {
		t.Fatal("job must NOT enter StatusUncertain when BeginExternalEffect failed before external side effect started")
	}
	if externalSideEffectsExecuted.Load() != 0 {
		t.Fatalf("expected external side effect NOT to start when BeginExternalEffect persistence failed, got %d", externalSideEffectsExecuted.Load())
	}

	// 5. Fail CompleteExternalEffect persistence AFTER external side effect executed ->
	//    Effect remains EffectInFlight in memory (matching disk), job enters StatusUncertain,
	//    and ReconcileUncertainJobs resolves it once storage recovers without re-running the external side effect!
	time.Sleep(60 * time.Millisecond)
	failCompleteEffectPersist.Store(true)
	_, _ = q.ProcessNext(ctx)
	failCompleteEffectPersist.Store(false)
	activeFault.Store(StorageFaultOp(""))

	if externalSideEffectsExecuted.Load() != 1 {
		t.Fatalf("expected external side effect to execute once after BeginExternalEffect succeeded, got %d", externalSideEffectsExecuted.Load())
	}
	gotUncertain, _ := q.Get(baseJob.ID)
	if gotUncertain.Status != StatusUncertain {
		t.Fatalf("expected job to enter StatusUncertain when CompleteExternalEffect failed to persist, got %s (lastErr=%s)",
			gotUncertain.Status, gotUncertain.LastError)
	}
	if len(gotUncertain.Effects) != 1 || gotUncertain.Effects[0].Status != EffectInFlight {
		t.Fatalf("expected in-memory effect to remain EffectInFlight matching disk when CompleteExternalEffect failed to persist, got %+v",
			gotUncertain.Effects)
	}

	// Register reconciler and resolve StatusUncertain now that storage fault is cleared
	q.RegisterReconciler("deploy.op", func(rctx context.Context, job Job, effect ExternalEffectRecord) (ReconcileResult, error) {
		return ReconcileResult{
			Outcome:     ReconcileConfirmedCompleted,
			ExternalRef: "cutover-ref-100",
			Note:        "reconciled after transient CompleteExternalEffect storage fault",
			CompleteJob: true,
		}, nil
	})
	resolved, err := q.ReconcileUncertainJobs(ctx)
	if err != nil || resolved != 1 {
		t.Fatalf("ReconcileUncertainJobs after fault cleared: resolved=%d err=%v", resolved, err)
	}
	gotResolved, _ := q.Get(baseJob.ID)
	if gotResolved.Status != StatusCompleted || externalSideEffectsExecuted.Load() != 1 {
		t.Fatalf("expected job StatusCompleted with externalSideEffectsExecuted=1, got status=%s calls=%d",
			gotResolved.Status, externalSideEffectsExecuted.Load())
	}

	// 6. Compaction fault injection (FaultOpTempWrite / FaultOpTempSync / FaultOpRename) preserves existing WAL
	for _, faultOp := range []StorageFaultOp{FaultOpTempWrite, FaultOpTempSync, FaultOpRename} {
		activeFault.Store(faultOp)
		if err := q.CompactStorage(); err == nil {
			t.Fatalf("expected CompactStorage to return error when %s is injected", faultOp)
		}
		activeFault.Store(StorageFaultOp(""))
	}
	// Now CompactStorage succeeds and reloading from disk matches in-memory state
	if err := q.CompactStorage(); err != nil {
		t.Fatalf("expected CompactStorage to succeed after clearing fault, got %v", err)
	}
	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("q.Shutdown failed: %v", err)
	}

	qVerify, err := New(Options{StoragePath: storagePath})
	if err != nil {
		t.Fatalf("New qVerify after fault injection sequence failed: %v", err)
	}
	defer func() { _ = qVerify.Shutdown(ctx) }()
	verifyJob, ok := qVerify.Get(baseJob.ID)
	if !ok || verifyJob.Status != StatusCompleted {
		t.Fatalf("expected durable state on disk to match in-memory StatusCompleted, got %+v (ok=%v)", verifyJob, ok)
	}
}

func TestSustainedCompactionAndBenchmarkLineageReconciliation(t *testing.T) {
	ctx := context.Background()
	storagePath := filepath.Join(t.TempDir(), "sustained_compaction.wal")

	// Configure CompactionThreshold = 64 so 60 full lifecycle jobs (60 * 6 = 360 WAL records) trigger multiple compactions
	q, err := New(Options{
		StoragePath:         storagePath,
		CompactionThreshold: 64,
		MaxPending:          500,
		MaxEventsPerJob:     32,
	})
	if err != nil {
		t.Fatalf("New queue failed: %v", err)
	}

	q.Register("sustained.op", func(jctx context.Context, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := AppendLog(jctx, "step-1", "executing step 1 log output line", map[string]string{"seq": "1"}); err != nil {
			return err
		}
		if err := RecordStep(jctx, "step-1", "completed", "ok"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "eff-1", "external call", nil); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "eff-1", "ref-1", nil)
	})

	const totalOps = 60
	latencies := make([]time.Duration, 0, totalOps)
	var maxFileBytes int64

	for i := 0; i < totalOps; i++ {
		t0 := time.Now()
		resKey := fmt.Sprintf("site:%d", i%4)
		j, err := q.Enqueue(ctx, Job{
			Type:           "sustained.op",
			TenantID:       "tenant-bench",
			ResourceKey:    resKey,
			ConflictPolicy: ConflictSerialize,
			Payload:        map[string]string{"iter": fmt.Sprintf("%d", i)},
		})
		if err != nil {
			t.Fatalf("Enqueue %d failed: %v", i, err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			t.Fatalf("ProcessNext %d failed: %v", i, err)
		}
		_, _ = q.JobEventsSince(j.ID, 0)
		// Periodically purge older completed jobs so retained job count stays bounded (~16 jobs)
		if i%16 == 15 {
			_, _ = q.PurgeCompleted(ctx, 0)
		}
		latencies = append(latencies, time.Since(t0))
		if info, statErr := os.Stat(storagePath); statErr == nil && info.Size() > maxFileBytes {
			maxFileBytes = info.Size()
		}
	}

	pStats := q.PersistenceStats()
	if pStats.Compactions < 3 {
		t.Fatalf("expected at least 3 automatic compactions across %d lifecycle ops (threshold=64), got %d", totalOps, pStats.Compactions)
	}

	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	finalInfo, err := os.Stat(storagePath)
	if err != nil {
		t.Fatalf("Stat final storage file failed: %v", err)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[len(latencies)*50/100]
	p95 := latencies[len(latencies)*95/100]
	p99 := latencies[len(latencies)*99/100]
	maxLat := latencies[len(latencies)-1]

	t.Logf("[Sustained WAL + Automatic Compaction (%d full lifecycle ops, threshold=64)]:"+
		"\n  compactions=%d persistCalls=%d syncCalls=%d dirSyncCalls=%d totalBytesWritten=%d peakFileBytes=%d finalCompactedFileBytes=%d"+
		"\n  serialize=%v sync=%v mutexHold=%v"+
		"\n  tailLatency: p50=%v p95=%v p99=%v max=%v",
		totalOps, pStats.Compactions, pStats.PersistCalls, pStats.SyncCalls, pStats.DirSyncCalls,
		pStats.BytesWritten, maxFileBytes, finalInfo.Size(),
		time.Duration(pStats.SerializeNanos), time.Duration(pStats.SyncNanos), time.Duration(pStats.MutexHoldNanos),
		p50, p95, p99, maxLat,
	)
}

// BenchmarkLineage1_LegacyFullSnapshot_RetainedGrowNoPurge reproduces the original unpurged full-snapshot
// benchmark where every transition rewrote the entire growing job history (O(N^2) cumulative bytes).
func BenchmarkLineage1_LegacyFullSnapshot_RetainedGrowNoPurge(b *testing.B) {
	ctx := context.Background()
	storageFile := filepath.Join(b.TempDir(), "bench_lineage1_legacy_grow.json")
	q, err := New(Options{
		StoragePath:                   storageFile,
		LegacyFullSnapshotPersistence: true,
		MaxPending:                    b.N + 100,
		MaxEventsPerJob:               32,
	})
	if err != nil {
		b.Fatalf("New queue failed: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.Register("bench.lineage1.op", func(jctx context.Context, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "step-1", "completed", "ok"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "eff-1", "external call", nil); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "eff-1", "ref-1", nil)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j, err := q.Enqueue(ctx, Job{
			Type:           "bench.lineage1.op",
			TenantID:       "t1",
			ResourceKey:    "res-1",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			b.Fatalf("Enqueue failed: %v", err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			b.Fatalf("ProcessNext failed: %v", err)
		}
		_, _ = q.JobEventsSince(j.ID, 0)
	}
}

// BenchmarkLineage2_LegacyFullSnapshot_BoundedPurge64 reproduces the LegacyFullSnapshotPersistence=true
// mode with periodic PurgeCompleted every 64 jobs.
func BenchmarkLineage2_LegacyFullSnapshot_BoundedPurge64(b *testing.B) {
	ctx := context.Background()
	storageFile := filepath.Join(b.TempDir(), "bench_lineage2_legacy_bounded.json")
	q, err := New(Options{
		StoragePath:                   storageFile,
		LegacyFullSnapshotPersistence: true,
		MaxPending:                    b.N + 100,
		MaxEventsPerJob:               32,
	})
	if err != nil {
		b.Fatalf("New queue failed: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.Register("bench.lineage2.op", func(jctx context.Context, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "step-1", "completed", "ok"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "eff-1", "external call", nil); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "eff-1", "ref-1", nil)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j, err := q.Enqueue(ctx, Job{
			Type:           "bench.lineage2.op",
			TenantID:       "t1",
			ResourceKey:    "res-1",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			b.Fatalf("Enqueue failed: %v", err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			b.Fatalf("ProcessNext failed: %v", err)
		}
		_, _ = q.JobEventsSince(j.ID, 0)
		if i%64 == 63 {
			_, _ = q.PurgeCompleted(ctx, 0)
		}
	}
}

// BenchmarkLineage3_IncrementalWAL_SustainedWithCompactions measures the default Incremental WAL mode
// with automatic threshold compaction (CompactionThreshold=256) and periodic PurgeCompleted every 64 jobs.
func BenchmarkLineage3_IncrementalWAL_SustainedWithCompactions(b *testing.B) {
	ctx := context.Background()
	storageFile := filepath.Join(b.TempDir(), "bench_lineage3_wal_compact.wal")
	q, err := New(Options{
		StoragePath:         storageFile,
		CompactionThreshold: 256,
		MaxPending:          b.N + 100,
		MaxEventsPerJob:     32,
	})
	if err != nil {
		b.Fatalf("New queue failed: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.Register("bench.lineage3.op", func(jctx context.Context, job Job) error {
		if err := VerifyLease(jctx); err != nil {
			return err
		}
		if err := RecordStep(jctx, "step-1", "completed", "ok"); err != nil {
			return err
		}
		if err := BeginExternalEffect(jctx, "eff-1", "external call", nil); err != nil {
			return err
		}
		return CompleteExternalEffect(jctx, "eff-1", "ref-1", nil)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j, err := q.Enqueue(ctx, Job{
			Type:           "bench.lineage3.op",
			TenantID:       "t1",
			ResourceKey:    "res-1",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			b.Fatalf("Enqueue failed: %v", err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			b.Fatalf("ProcessNext failed: %v", err)
		}
		_, _ = q.JobEventsSince(j.ID, 0)
		if i%64 == 63 {
			_, _ = q.PurgeCompleted(ctx, 0)
		}
	}
}

// TestWALAmbiguousSyncFailureFailClosedAndFreshProcessReplay verifies Boundary 3A:
// when a complete WAL frame has reached the underlying file before synchronization fails
// without reverting the written bytes (FaultOpWALSyncAmbiguous):
// 1. The mutating API returns ErrStorageSyncAmbiguous (wrapping the sync error).
// 2. In-memory rollback is not treated as proof of absence from storage: the current
//    Queue owner fails closed on subsequent writes and skips Shutdown compaction so
//    the written WAL frame is not overwritten.
// 3. Dependent external effects do not execute when BeginExternalEffect fails with ErrStorageSyncAmbiguous.
// 4. Reopening the WAL in a fresh Queue instance replays the written frame, preserves
//    record identity (Job.ID, Seq, ResourceEpoch), and transitions any interrupted
//    EffectInFlight frame to StatusUncertain for deterministic reconciliation.
func TestWALAmbiguousSyncFailureFailClosedAndFreshProcessReplay(t *testing.T) {
	ctx := context.Background()

	t.Run("Enqueue_AmbiguousSync_FailClosed_And_ReopenReplay", func(t *testing.T) {
		storageFile := filepath.Join(t.TempDir(), "ambiguous_enqueue.wal")
		q, err := New(Options{
			StoragePath: storageFile,
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}

		// Record a baseline job first so sequence numbers and epochs are non-zero.
		baseJob, err := q.Enqueue(ctx, Job{
			ID:             "job_baseline_001",
			Type:           "test.ambiguous.op",
			TenantID:       "tenant-a",
			ResourceKey:    "site:alpha",
			ConflictPolicy: ConflictSerialize,
		})
		if err != nil {
			t.Fatalf("baseline Enqueue failed: %v", err)
		}

		// Inject an ambiguous post-write sync failure where the complete frame reaches disk
		// before Sync() fails without truncating the written bytes.
		q.SetFaultInjector(func(op StorageFaultOp, payload []byte) error {
			if op == FaultOpWALSyncAmbiguous {
				return errors.New("injected hardware/kernel EIO after write before fsync completion")
			}
			return nil
		})

		_, err = q.Enqueue(ctx, Job{
			ID:             "job_ambiguous_002",
			Type:           "test.ambiguous.op",
			TenantID:       "tenant-a",
			ResourceKey:    "site:beta",
			ConflictPolicy: ConflictSerialize,
		})
		if !errors.Is(err, ErrStorageSyncAmbiguous) {
			t.Fatalf("expected ErrStorageSyncAmbiguous from Enqueue, got %v", err)
		}
		q.SetFaultInjector(nil)

		// In-memory state rolled back job_ambiguous_002 on the faulted instance...
		if _, ok := q.Get("job_ambiguous_002"); ok {
			t.Fatalf("expected faulted owner in-memory state not to expose unacknowledged job_ambiguous_002")
		}
		// ...AND the faulted owner must fail closed on subsequent mutations so it cannot
		// diverge from or overwrite the unacknowledged WAL frame on disk.
		if _, err := q.Enqueue(ctx, Job{
			ID:       "job_after_ambiguous_003",
			Type:     "test.ambiguous.op",
			TenantID: "tenant-a",
		}); !errors.Is(err, ErrStorageSyncAmbiguous) {
			t.Fatalf("expected subsequent Enqueue on faulted owner to fail closed with ErrStorageSyncAmbiguous, got %v", err)
		}
		if err := q.CompactStorage(); !errors.Is(err, ErrStorageSyncAmbiguous) {
			t.Fatalf("expected CompactStorage on faulted owner to fail closed with ErrStorageSyncAmbiguous, got %v", err)
		}

		// Shutdown must close the file & lock without compacting over the on-disk WAL.
		if err := q.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}

		// Reopen in a fresh Queue instance: both job_baseline_001 and job_ambiguous_002
		// must be replayed from the WAL with their original identity and non-overlapping sequence numbers.
		qReopened, err := New(Options{
			StoragePath: storageFile,
		})
		if err != nil {
			t.Fatalf("reopen New failed: %v", err)
		}
		defer func() { _ = qReopened.Shutdown(ctx) }()

		replayedBase, ok := qReopened.Get(baseJob.ID)
		if !ok || replayedBase.ID != baseJob.ID {
			t.Fatalf("expected baseline job %s after reopen", baseJob.ID)
		}
		replayedAmbiguous, ok := qReopened.Get("job_ambiguous_002")
		if !ok {
			t.Fatalf("expected complete WAL frame for job_ambiguous_002 to be replayed on reopen")
		}
		if replayedAmbiguous.Status != StatusPending {
			t.Fatalf("expected replayed job_ambiguous_002 status=pending, got %s", replayedAmbiguous.Status)
		}

		// Verify queue-wide Job.Seq monotonicity and per-job event preservation across baseline, replayed frame, and new mutations.
		if replayedAmbiguous.Seq <= replayedBase.Seq {
			t.Fatalf("expected replayed job Seq (%d) > baseline Seq (%d)", replayedAmbiguous.Seq, replayedBase.Seq)
		}
		baseEvents, _ := qReopened.JobEventsSince(baseJob.ID, 0)
		ambEvents, _ := qReopened.JobEventsSince("job_ambiguous_002", 0)
		if len(baseEvents) == 0 || len(ambEvents) == 0 {
			t.Fatalf("expected events for both baseline and replayed jobs, got %d and %d", len(baseEvents), len(ambEvents))
		}

		j3, err := qReopened.Enqueue(ctx, Job{
			ID:       "job_fresh_owner_003",
			Type:     "test.ambiguous.op",
			TenantID: "tenant-a",
		})
		if err != nil {
			t.Fatalf("Enqueue on fresh reopened owner failed: %v", err)
		}
		if j3.Seq <= replayedAmbiguous.Seq {
			t.Fatalf("expected new owner job Seq (%d) > replayed job Seq (%d)", j3.Seq, replayedAmbiguous.Seq)
		}
	})

	t.Run("BeginExternalEffect_AmbiguousSync_AbortsSideEffect_And_ReconcilesOnReopen", func(t *testing.T) {
		storageFile := filepath.Join(t.TempDir(), "ambiguous_effect.wal")
		q, err := New(Options{
			StoragePath:       storageFile,
			DefaultMaxRetries: 2,
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}

		externalEffectExecuted := false
		q.Register("test.ambiguous.effect", func(jctx context.Context, job Job) error {
			if err := RecordStep(jctx, "step-prepare", "completed", "prepared"); err != nil {
				return err
			}
			// Inject ambiguous sync failure right when durable intent (BeginExternalEffect) is persisted.
			q.SetFaultInjector(func(op StorageFaultOp, payload []byte) error {
				if op == FaultOpWALSyncAmbiguous {
					return errors.New("injected sync failure after writing EffectInFlight frame")
				}
				return nil
			})
			if err := BeginExternalEffect(jctx, "dns-cutover", "switch production DNS record", map[string]string{
				"domain": "example.rawpress.local",
			}); err != nil {
				// Worker MUST abort before starting the external effect when BeginExternalEffect fails.
				return err
			}
			externalEffectExecuted = true
			return CompleteExternalEffect(jctx, "dns-cutover", "dns-tx-1", nil)
		})

		job, err := q.Enqueue(ctx, Job{
			ID:             "job_effect_ambiguous_01",
			Type:           "test.ambiguous.effect",
			TenantID:       "tenant-a",
			ResourceKey:    "domain:example.rawpress.local",
			ConflictPolicy: ConflictReject,
		})
		if err != nil {
			t.Fatalf("Enqueue failed: %v", err)
		}

		_, err = q.ProcessNext(ctx)
		if !errors.Is(err, ErrStorageSyncAmbiguous) {
			t.Fatalf("expected ProcessNext to return ErrStorageSyncAmbiguous, got %v", err)
		}
		if externalEffectExecuted {
			t.Fatalf("dependent external effect must NOT execute when BeginExternalEffect returns ErrStorageSyncAmbiguous")
		}

		if err := q.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}

		// Reopen in a fresh Queue instance: the written EffectInFlight frame is replayed from
		// the WAL and recovery transitions the interrupted job to StatusUncertain so the
		// reconciler can verify external state (confirmed absent because externalEffectExecuted == false).
		qReopened, err := New(Options{
			StoragePath: storageFile,
		})
		if err != nil {
			t.Fatalf("reopen New failed: %v", err)
		}
		defer func() { _ = qReopened.Shutdown(ctx) }()

		recovered, ok := qReopened.Get(job.ID)
		if !ok {
			t.Fatalf("expected job %s after reopen", job.ID)
		}
		if recovered.Status != StatusUncertain {
			t.Fatalf("expected replayed EffectInFlight job to transition to StatusUncertain on reopen, got %s", recovered.Status)
		}
		if len(recovered.Effects) != 1 || recovered.Effects[0].Key != "dns-cutover" {
			t.Fatalf("expected replayed EffectInFlight record for dns-cutover, got %+v", recovered.Effects)
		}

		qReopened.RegisterReconciler("test.ambiguous.effect", func(rctx context.Context, j Job, eff ExternalEffectRecord) (ReconcileResult, error) {
			return ReconcileResult{
				Outcome: ReconcileConfirmedAbsent,
				Note:    "external effect never started because BeginExternalEffect returned ErrStorageSyncAmbiguous",
			}, nil
		})
		reconciled, err := qReopened.ReconcileUncertainJobs(ctx)
		if err != nil || reconciled != 1 {
			t.Fatalf("expected 1 uncertain job reconciled as absent, got %d (err=%v)", reconciled, err)
		}
		afterReconcile, _ := qReopened.Get(job.ID)
		if afterReconcile.Status != StatusPending {
			t.Fatalf("expected job %s to return to StatusPending for safe retry after ReconcileConfirmedAbsent, got %s", job.ID, afterReconcile.Status)
		}
	})
}

// TestWALCompactionAndMaxRecordBytesCompatibility verifies Boundary 3B:
// 1. Oversized single records (> MaxWALRecordBytes) are rejected before append with ErrRecordTooLarge
//    and rolled back cleanly.
// 2. Near-limit compaction (<= MaxWALRecordBytes) succeeds and reopens cleanly with the same limit.
// 3. When multiple accepted upsert records (each <= MaxWALRecordBytes) produce a combined snapshot
//    that exceeds MaxWALRecordBytes, CompactStorage refuses to overwrite the multi-line WAL, returns
//    ErrRecordTooLarge, and Shutdown + New(MaxWALRecordBytes) reopens the multi-line WAL cleanly
//    with all jobs, events, and ResourceEpochs intact.
// 4. After PurgeCompleted reduces retained state below MaxWALRecordBytes, CompactStorage succeeds
//    and reopens cleanly under the same MaxWALRecordBytes limit.
func TestWALCompactionAndMaxRecordBytesCompatibility(t *testing.T) {
	ctx := context.Background()
	const maxRecordBytes = 2400

	storageFile := filepath.Join(t.TempDir(), "bounded_records.wal")
	q, err := New(Options{
		StoragePath:         storageFile,
		MaxWALRecordBytes:   maxRecordBytes,
		CompactionThreshold: 1000, // manual compaction control for deterministic boundary testing
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// 1. Oversized single append (> 2400 bytes) must fail before write with ErrRecordTooLarge.
	oversizedPayload := strings.Repeat("X", maxRecordBytes)
	if _, err := q.Enqueue(ctx, Job{
		ID:       "job_oversized",
		Type:     "test.bounded.op",
		TenantID: "tenant-1",
		Payload:  map[string]string{"blob": oversizedPayload},
	}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected oversized Enqueue to fail with ErrRecordTooLarge, got %v", err)
	}
	if _, ok := q.Get("job_oversized"); ok {
		t.Fatalf("expected oversized Enqueue to be rolled back in memory")
	}

	// 2. Near-limit single job + compaction (<= 2400 bytes) must succeed and reopen cleanly.
	q.Register("test.bounded.op", func(jctx context.Context, job Job) error {
		return RecordStep(jctx, "step-1", "completed", "processed-"+job.ID)
	})

	j1, err := q.Enqueue(ctx, Job{
		ID:             "job_small_1",
		Type:           "test.bounded.op",
		TenantID:       "tenant-1",
		ResourceKey:    "res:1",
		ConflictPolicy: ConflictSerialize,
		Payload:        map[string]string{"item": "1"},
	})
	if err != nil {
		t.Fatalf("Enqueue j1 failed: %v", err)
	}
	if _, err := q.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext j1 failed: %v", err)
	}
	if err := q.CompactStorage(); err != nil {
		t.Fatalf("near-limit CompactStorage for single job failed: %v", err)
	}

	// 3. Enqueue and process several more small jobs (each individual upsert frame is ~600-800 bytes <= 2400 bytes),
	// until their combined state exceeds maxRecordBytes (2400 bytes).
	for i := 2; i <= 6; i++ {
		id := fmt.Sprintf("job_small_%d", i)
		if _, err := q.Enqueue(ctx, Job{
			ID:             id,
			Type:           "test.bounded.op",
			TenantID:       "tenant-1",
			ResourceKey:    fmt.Sprintf("res:%d", i),
			ConflictPolicy: ConflictSerialize,
			Payload:        map[string]string{"item": fmt.Sprintf("%d", i), "notes": strings.Repeat("a", 80)},
		}); err != nil {
			t.Fatalf("Enqueue %s failed: %v", id, err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			t.Fatalf("ProcessNext %s failed: %v", id, err)
		}
	}

	// Now a single-line "snapshot" record of all 6 jobs + events exceeds maxRecordBytes (2400 bytes).
	// CompactStorage must return ErrRecordTooLarge and MUST preserve the multi-line WAL on disk.
	if err := q.CompactStorage(); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected CompactStorage to return ErrRecordTooLarge when combined snapshot exceeds MaxWALRecordBytes, got %v", err)
	}

	// Shutdown must also preserve the multi-line WAL instead of failing or writing an unreadable snapshot.
	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed when combined state > MaxWALRecordBytes: %v", err)
	}

	// Reopening with the exact same MaxWALRecordBytes (2400) must succeed and recover all 6 jobs!
	qReopened, err := New(Options{
		StoragePath:         storageFile,
		MaxWALRecordBytes:   maxRecordBytes,
		CompactionThreshold: 1000,
	})
	if err != nil {
		t.Fatalf("expected reopen with same MaxWALRecordBytes=%d to succeed on preserved multi-line WAL, got: %v", maxRecordBytes, err)
	}
	defer func() { _ = qReopened.Shutdown(ctx) }()

	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("job_small_%d", i)
		got, ok := qReopened.Get(id)
		if !ok || got.Status != StatusCompleted {
			t.Fatalf("expected %s completed after reopen, got ok=%v job=%+v", id, ok, got)
		}
	}
	j1Events, _ := qReopened.JobEventsSince(j1.ID, 0)
	if len(j1Events) == 0 {
		t.Fatalf("expected j1 events preserved after reopen")
	}

	// 4. Purge completed jobs so retained state shrinks well below maxRecordBytes (2400),
	// then verify CompactStorage succeeds and reopens cleanly.
	purged, err := qReopened.PurgeCompleted(ctx, 0)
	if err != nil || purged != 6 {
		t.Fatalf("expected PurgeCompleted to purge 6 completed jobs, got purged=%d err=%v", purged, err)
	}
	if err := qReopened.CompactStorage(); err != nil {
		t.Fatalf("expected CompactStorage to succeed after PurgeCompleted reduced state below MaxWALRecordBytes, got: %v", err)
	}
	if err := qReopened.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown after successful compaction failed: %v", err)
	}

	qAfterCompact, err := New(Options{
		StoragePath:       storageFile,
		MaxWALRecordBytes: maxRecordBytes,
	})
	if err != nil {
		t.Fatalf("reopen after post-purge compaction failed: %v", err)
	}
	defer func() { _ = qAfterCompact.Shutdown(ctx) }()

	// Verify ResourceEpoch for res:1 was preserved across PurgeCompleted + CompactStorage
	// by enqueuing and claiming a successor job on res:1 and checking its ResourceEpoch > 1.
	qAfterCompact.Register("test.bounded.op", func(jctx context.Context, job Job) error {
		return nil
	})
	jAfter, err := qAfterCompact.Enqueue(ctx, Job{
		ID:             "job_after_purge_1",
		Type:           "test.bounded.op",
		TenantID:       "tenant-1",
		ResourceKey:    "res:1",
		ConflictPolicy: ConflictSerialize,
	})
	if err != nil {
		t.Fatalf("Enqueue after post-purge compaction failed: %v", err)
	}
	if _, err := qAfterCompact.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext after post-purge compaction failed: %v", err)
	}
	jAfterDone, _ := qAfterCompact.Get(jAfter.ID)
	if jAfterDone.ResourceEpoch <= 1 {
		t.Fatalf("expected ResourceEpoch for res:1 to advance past 1 after PurgeCompleted + CompactStorage, got %d", jAfterDone.ResourceEpoch)
	}
}


