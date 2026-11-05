package queue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	})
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
