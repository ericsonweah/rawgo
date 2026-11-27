package queue

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPullReservationLifecycleAndLeaseRaces(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "reserve_lifecycle.wal")

	q, err := New(Options{
		StoragePath:       storePath,
		LeaseDuration:     80 * time.Millisecond,
		DefaultMaxRetries: 3,
		RetryBackoff:      10 * time.Millisecond,
		MaxPrefetch:       2,
		MaxInFlight:       2,
	})
	if err != nil {
		t.Fatalf("New queue: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	j1, err := q.Enqueue(ctx, Job{
		Type:     "invoice.generate",
		Queue:    "billing",
		Priority: PriorityHigh,
		Payload:  map[string]string{"invoice_id": "inv_101"},
	})
	if err != nil {
		t.Fatalf("Enqueue j1: %v", err)
	}
	j2, err := q.Enqueue(ctx, Job{
		Type:     "invoice.generate",
		Queue:    "billing",
		Priority: PriorityNormal,
		Payload:  map[string]string{"invoice_id": "inv_102"},
	})
	if err != nil {
		t.Fatalf("Enqueue j2: %v", err)
	}
	_, err = q.Enqueue(ctx, Job{
		Type:     "invoice.generate",
		Queue:    "billing",
		Priority: PriorityLow,
		Payload:  map[string]string{"invoice_id": "inv_103"},
	})
	if err != nil {
		t.Fatalf("Enqueue j3: %v", err)
	}

	// Requesting 5 items is bounded by MaxPrefetch=2 and MaxInFlight=2.
	batch, err := q.ReserveBatch(ctx, 5, "billing")
	if err != nil {
		t.Fatalf("ReserveBatch: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("expected 2 reserved jobs (bounded by MaxPrefetch=2), got %d", len(batch))
	}
	res1 := batch[0]
	res2 := batch[1]
	if res1.Job.ID != j1.ID || res2.Job.ID != j2.ID {
		t.Fatalf("unexpected reservation order: got %s then %s", res1.Job.ID, res2.Job.ID)
	}
	if res1.Receipt.Attempt != 1 || res1.Receipt.LeaseEpoch != 1 || res1.Receipt.LeaseToken == "" {
		t.Fatalf("invalid receipt on res1: %+v", res1.Receipt)
	}

	// While 2 jobs are in flight and MaxInFlight=2, another Reserve returns false.
	if _, ok, err := q.Reserve(ctx, "billing"); err != nil || ok {
		t.Fatalf("expected Reserve to return (false, nil) when MaxInFlight=2 is reached, got ok=%v err=%v", ok, err)
	}

	// Renew lease on res1 and Ack it; verify repeated Ack is idempotent.
	renewedReceipt, err := q.RenewLease(ctx, res1.Receipt, 250*time.Millisecond)
	if err != nil {
		t.Fatalf("RenewLease res1: %v", err)
	}
	if !renewedReceipt.LeaseExpiresAt.After(res1.Receipt.LeaseExpiresAt) {
		t.Fatalf("expected RenewLease to advance LeaseExpiresAt")
	}

	ack1, err := q.Ack(ctx, renewedReceipt)
	if err != nil {
		t.Fatalf("Ack res1: %v", err)
	}
	if ack1.AlreadyCompleted || ack1.Job.Status != StatusCompleted {
		t.Fatalf("unexpected first AckResult: %+v", ack1)
	}
	ack1Dup, err := q.Ack(ctx, renewedReceipt)
	if err != nil {
		t.Fatalf("duplicate Ack res1 should be idempotent, got err: %v", err)
	}
	if !ack1Dup.AlreadyCompleted {
		t.Fatalf("expected AlreadyCompleted=true on duplicate Ack")
	}

	// Let res2's visibility lease expire, then reserve again so res2 is reassigned with LeaseEpoch=2.
	time.Sleep(110 * time.Millisecond)

	reclaimed, ok, err := q.Reserve(ctx, "billing")
	if err != nil || !ok {
		t.Fatalf("Reserve after lease expiry: ok=%v err=%v", ok, err)
	}
	if reclaimed.Job.ID != j2.ID {
		t.Fatalf("expected expired job %s to be reclaimed, got %s", j2.ID, reclaimed.Job.ID)
	}
	if reclaimed.Receipt.Attempt != 2 || reclaimed.Receipt.LeaseEpoch != 2 {
		t.Fatalf("expected Attempt=2 LeaseEpoch=2 on reclaimed job, got %+v", reclaimed.Receipt)
	}

	// Stale worker 1 attempting RenewLease, Ack, or Nack with old receipt (LeaseEpoch=1) must fail with ErrLeaseLost.
	if _, err := q.RenewLease(ctx, res2.Receipt, 100*time.Millisecond); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected stale RenewLease to fail with ErrLeaseLost, got %v", err)
	}
	if _, err := q.Ack(ctx, res2.Receipt); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected stale Ack to fail with ErrLeaseLost, got %v", err)
	}
	if _, err := q.Nack(ctx, res2.Receipt, NackOptions{Reason: "stale worker"}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected stale Nack to fail with ErrLeaseLost, got %v", err)
	}

	// Current owner Nacks with permanent failure -> StatusFailed (DLQ).
	failedJob, err := q.Nack(ctx, reclaimed.Receipt, NackOptions{
		Reason:    "unrecoverable card decline",
		Permanent: true,
	})
	if err != nil {
		t.Fatalf("Nack reclaimed job: %v", err)
	}
	if failedJob.Status != StatusFailed || len(failedJob.AttemptHistory) < 2 {
		t.Fatalf("expected StatusFailed with >=2 attempt history records, got status=%s history=%d", failedJob.Status, len(failedJob.AttemptHistory))
	}
}

func TestCrashAfterSideEffectBeforeAckRedelivery(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "side_effect_redelivery.wal")

	q, err := New(Options{
		StoragePath:       storePath,
		LeaseDuration:     60 * time.Millisecond,
		DefaultMaxRetries: 3,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	job, err := q.Enqueue(ctx, Job{
		Type:    "webhook.deliver",
		Payload: map[string]string{"delivery_id": "del_900"},
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	// External system ledger tracking actual side-effect executions vs idempotent deduplication.
	var rawAttemptCalls atomic.Int32
	var deduplicatedEffects sync.Map

	// Attempt 1: Worker 1 reserves the job, performs the external side effect, and crashes before calling Ack.
	res1, ok, err := q.Reserve(ctx)
	if err != nil || !ok {
		t.Fatalf("Reserve 1: ok=%v err=%v", ok, err)
	}
	rawAttemptCalls.Add(1)
	deduplicatedEffects.Store(res1.Job.Payload["delivery_id"], "sent_in_attempt_1")
	// Worker 1 abandons without calling Ack; wait for visibility lease to expire.
	time.Sleep(85 * time.Millisecond)

	// Attempt 2: Queue redelivers the job (at-least-once processing-attempt contract).
	res2, ok, err := q.Reserve(ctx)
	if err != nil || !ok {
		t.Fatalf("Reserve 2 after lease expiry: ok=%v err=%v", ok, err)
	}
	if res2.Job.ID != job.ID || res2.Receipt.Attempt != 2 {
		t.Fatalf("expected redelivered job %s attempt 2, got id=%s attempt=%d", job.ID, res2.Job.ID, res2.Receipt.Attempt)
	}
	rawAttemptCalls.Add(1)
	if _, alreadyDone := deduplicatedEffects.LoadOrStore(res2.Job.Payload["delivery_id"], "sent_in_attempt_2"); !alreadyDone {
		t.Fatalf("expected external side effect to already be recorded from attempt 1")
	}
	if _, err := q.Ack(ctx, res2.Receipt); err != nil {
		t.Fatalf("Ack attempt 2: %v", err)
	}
	if rawAttemptCalls.Load() != 2 {
		t.Fatalf("expected 2 processing attempts across crash-before-ack redelivery, got %d", rawAttemptCalls.Load())
	}
}

func TestProducerIdempotencyKeysAndUncertainCommitReconciliation(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "idempotency.wal")

	q, err := New(Options{
		StoragePath:              storePath,
		DefaultIdempotencyWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	q.Register("payment.capture", func(ctx context.Context, job Job) error {
		return nil
	})

	first, err := q.Enqueue(ctx, Job{
		Type:           "payment.capture",
		Queue:          "payments",
		TenantID:       "tenant_a",
		IdempotencyKey: "idem_capture_001",
		PayloadVersion: 1,
		Payload:        map[string]string{"amount": "4999", "currency": "USD"},
	})
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}

	// Process the job to StatusCompleted.
	if ran, err := q.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("ProcessNext: ran=%v err=%v", ran, err)
	}

	// Re-enqueuing with the exact same (TenantID, Queue, IdempotencyKey) and identical payload
	// must return the completed job idempotently without creating a duplicate job.
	dup, err := q.Enqueue(ctx, Job{
		Type:           "payment.capture",
		Queue:          "payments",
		TenantID:       "tenant_a",
		IdempotencyKey: "idem_capture_001",
		PayloadVersion: 1,
		Payload:        map[string]string{"amount": "4999", "currency": "USD"},
	})
	if err != nil {
		t.Fatalf("idempotent duplicate Enqueue failed: %v", err)
	}
	if dup.ID != first.ID || dup.Status != StatusCompleted {
		t.Fatalf("expected idempotent return of completed job %s, got id=%s status=%s", first.ID, dup.ID, dup.Status)
	}

	// Re-enqueuing the same IdempotencyKey in the same scope with a DIFFERENT payload must fail with ErrIdempotencyConflict.
	_, err = q.Enqueue(ctx, Job{
		Type:           "payment.capture",
		Queue:          "payments",
		TenantID:       "tenant_a",
		IdempotencyKey: "idem_capture_001",
		PayloadVersion: 1,
		Payload:        map[string]string{"amount": "9999", "currency": "USD"},
	})
	if !errors.Is(err, ErrIdempotencyConflict) || !IsDefiniteRejection(err) {
		t.Fatalf("expected ErrIdempotencyConflict (definite rejection), got %v", err)
	}

	// Same IdempotencyKey under a different TenantID is isolated and allowed.
	otherTenantJob, err := q.Enqueue(ctx, Job{
		Type:           "payment.capture",
		Queue:          "payments",
		TenantID:       "tenant_b",
		IdempotencyKey: "idem_capture_001",
		PayloadVersion: 1,
		Payload:        map[string]string{"amount": "9999", "currency": "USD"},
	})
	if err != nil || otherTenantJob.ID == first.ID {
		t.Fatalf("expected isolated TenantID idempotency scope to accept new job, got job=%+v err=%v", otherTenantJob, err)
	}

	// Simulate an ambiguous post-write sync error on Enqueue and verify UncertainCommitError + reconciliation.
	q.SetFaultInjector(func(op StorageFaultOp, payload []byte) error {
		if op == FaultOpWALSyncAmbiguous {
			return errors.New("simulated EIO after WAL write")
		}
		return nil
	})
	_, ambigErr := q.Enqueue(ctx, Job{
		Type:           "payment.capture",
		Queue:          "payments",
		TenantID:       "tenant_a",
		IdempotencyKey: "idem_capture_ambiguous",
		PayloadVersion: 1,
		Payload:        map[string]string{"amount": "1200", "currency": "USD"},
	})
	if !IsCommitUncertain(ambigErr) || IsDefiniteRejection(ambigErr) {
		t.Fatalf("expected IsCommitUncertain=true and IsDefiniteRejection=false on ambiguous sync error, got %v", ambigErr)
	}
	_ = q.Shutdown(ctx)

	// Reopen the store and verify that both the original idempotency key and the ambiguously-synced job
	// are recovered and reconcile cleanly without duplicating work.
	q2, err := New(Options{
		StoragePath:              storePath,
		DefaultIdempotencyWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("Reopen queue: %v", err)
	}
	defer func() { _ = q2.Shutdown(ctx) }()

	recovered, found := q2.LookupByIdempotencyKey("tenant_a", "payments", "idem_capture_ambiguous")
	if !found {
		t.Fatalf("expected ambiguously-synced job to be found via LookupByIdempotencyKey after restart")
	}
	reconciled, err := q2.Enqueue(ctx, Job{
		Type:           "payment.capture",
		Queue:          "payments",
		TenantID:       "tenant_a",
		IdempotencyKey: "idem_capture_ambiguous",
		PayloadVersion: 1,
		Payload:        map[string]string{"amount": "1200", "currency": "USD"},
	})
	if err != nil || reconciled.ID != recovered.ID {
		t.Fatalf("expected producer retry with same IdempotencyKey after restart to return %s, got %+v (err=%v)", recovered.ID, reconciled, err)
	}
}

func TestEnqueueBatchAtomicityAndBestEffort(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		MaxPayloadBytes: 64,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	oversized := strings.Repeat("x", 128)
	batchItems := []Job{
		{Type: "email.send", Payload: map[string]string{"to": "a@example.com"}},
		{Type: "email.send", Payload: map[string]string{"to": oversized}},
		{Type: "email.send", Payload: map[string]string{"to": "c@example.com"}},
	}

	// 1. BatchAtomic must roll back all items when item 1 fails MaxPayloadBytes.
	atomicRes, err := q.EnqueueBatch(ctx, batchItems, BatchEnqueueOptions{Mode: BatchAtomic})
	if !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge from BatchAtomic, got %v", err)
	}
	if atomicRes.AcceptedCount != 0 || len(q.List("")) != 0 {
		t.Fatalf("BatchAtomic should leave 0 jobs in queue, got AcceptedCount=%d jobs=%d", atomicRes.AcceptedCount, len(q.List("")))
	}

	// 2. BatchBestEffort must accept items 0 and 2 and reject item 1 with per-item outcomes.
	beRes, err := q.EnqueueBatch(ctx, batchItems, BatchEnqueueOptions{Mode: BatchBestEffort})
	if err != nil {
		t.Fatalf("BatchBestEffort returned unexpected error: %v", err)
	}
	if beRes.AcceptedCount != 2 || beRes.RejectedCount != 1 {
		t.Fatalf("expected AcceptedCount=2 RejectedCount=1, got %+v", beRes)
	}
	if !beRes.Outcomes[0].Accepted || beRes.Outcomes[1].Accepted || !beRes.Outcomes[2].Accepted {
		t.Fatalf("unexpected per-item outcomes: %+v", beRes.Outcomes)
	}
	if !errors.Is(beRes.Outcomes[1].Error, ErrPayloadTooLarge) {
		t.Fatalf("expected item 1 error to be ErrPayloadTooLarge, got %v", beRes.Outcomes[1].Error)
	}
}

func TestPayloadVersioningBoundedMetadataAndJobExpiry(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		MaxMetadataEntries:    2,
		MaxMetadataKeyBytes:   16,
		MaxMetadataValueBytes: 32,
		UnknownSchemaPolicy:   UnknownSchemaFailPermanent,
		DefaultMaxRetries:     3,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.Register("order.sync", func(ctx context.Context, job Job) error {
		return nil
	})
	q.RegisterSchemaVersions("order.sync", 1, 2)

	// Metadata entry count limit check.
	_, err = q.Enqueue(ctx, Job{
		Type: "order.sync",
		Metadata: map[string]string{
			"k1": "v1",
			"k2": "v2",
			"k3": "v3",
		},
	})
	if !errors.Is(err, ErrMetadataLimitExceeded) {
		t.Fatalf("expected ErrMetadataLimitExceeded for 3 metadata entries, got %v", err)
	}

	// Unsupported schema version -> dead-lettered when claimed under UnknownSchemaFailPermanent.
	badVerJob, err := q.Enqueue(ctx, Job{
		Type:           "order.sync",
		PayloadVersion: 99,
	})
	if err != nil {
		t.Fatalf("Enqueue bad schema version: %v", err)
	}
	if ran, err := q.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("ProcessNext bad schema version: ran=%v err=%v", ran, err)
	}
	gotBadVer, _ := q.Get(badVerJob.ID)
	if gotBadVer.Status != StatusFailed || !strings.Contains(gotBadVer.LastError, ErrUnsupportedPayloadVersion.Error()) {
		t.Fatalf("expected StatusFailed with ErrUnsupportedPayloadVersion, got status=%s err=%s", gotBadVer.Status, gotBadVer.LastError)
	}

	// Job expiry before execution.
	expJob, err := q.Enqueue(ctx, Job{
		Type:           "order.sync",
		PayloadVersion: 2,
		ExpiresAt:      time.Now().UTC().Add(25 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("Enqueue expiring job: %v", err)
	}
	time.Sleep(40 * time.Millisecond)

	if ran, err := q.ProcessNext(ctx); err != nil || ran {
		t.Fatalf("expected expired pending job to be swept without running, got ran=%v err=%v", ran, err)
	}
	gotExp, _ := q.Get(expJob.ID)
	if gotExp.Status != StatusExpired || q.Stats().TotalExpired < 1 {
		t.Fatalf("expected StatusExpired and TotalExpired>=1, got status=%s stats=%+v", gotExp.Status, q.Stats())
	}
}

func TestDeliberateReplayModesAndAttemptHistory(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		DefaultMaxRetries: 2,
		RetryBackoff:      5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.Register("report.build", func(ctx context.Context, job Job) error {
		if job.Payload["mode"] == "bad" {
			return errors.New("bad report mode")
		}
		return nil
	})

	orig, err := q.Enqueue(ctx, Job{
		Type:           "report.build",
		IdempotencyKey: "idem_report_1",
		Payload:        map[string]string{"mode": "bad"},
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// Run both attempts until StatusFailed.
	_, _ = q.ProcessNext(ctx)
	time.Sleep(10 * time.Millisecond)
	_, _ = q.ProcessNext(ctx)

	failed, _ := q.Get(orig.ID)
	if failed.Status != StatusFailed || len(failed.AttemptHistory) != 2 {
		t.Fatalf("expected StatusFailed with 2 AttemptHistory entries, got status=%s history=%d", failed.Status, len(failed.AttemptHistory))
	}

	// Calling ReplayJob with missing required policies must fail.
	if _, err := q.ReplayJob(ctx, orig.ID, ReplayOptions{}); err == nil {
		t.Fatalf("expected ReplayJob with empty options to reject missing policy fields")
	}

	// ReplayInPlace with corrected payload, preserving prior AttemptHistory.
	replayed, err := q.ReplayJob(ctx, orig.ID, ReplayOptions{
		Mode:           ReplayInPlace,
		PayloadPolicy:  ReplayReplacePayload,
		ReplacementMap: map[string]string{"mode": "fixed"},
		DedupPolicy:    ReplayKeepDedup,
		BudgetPolicy:   ReplayResetAttempts,
		MaxAttempts:    2,
		OperatorReason: "fixed report mode parameter",
	})
	if err != nil {
		t.Fatalf("ReplayJob in-place: %v", err)
	}
	if replayed.ReplayCount != 1 || len(replayed.AttemptHistory) != 2 {
		t.Fatalf("expected ReplayCount=1 and 2 preserved AttemptHistory records, got count=%d history=%d", replayed.ReplayCount, len(replayed.AttemptHistory))
	}
	if ran, err := q.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("ProcessNext after replay: ran=%v err=%v", ran, err)
	}
	done, _ := q.Get(orig.ID)
	if done.Status != StatusCompleted || len(done.AttemptHistory) != 3 {
		t.Fatalf("expected StatusCompleted with 3 total AttemptHistory entries, got status=%s history=%d", done.Status, len(done.AttemptHistory))
	}
}

func TestAdmissionBackpressurePriorityFairnessAndUncooperativeShutdown(t *testing.T) {
	ctx := context.Background()

	// 1. Priority Fairness Quantum test
	qFair, err := New(Options{
		PriorityFairnessQuantum: 2,
	})
	if err != nil {
		t.Fatalf("New fair queue: %v", err)
	}
	defer func() { _ = qFair.Shutdown(ctx) }()

	var execOrder []string
	qFair.Register("work", func(ctx context.Context, job Job) error {
		execOrder = append(execOrder, job.Payload["tag"])
		return nil
	})
	for _, tag := range []string{"H1", "H2", "H3"} {
		_, _ = qFair.Enqueue(ctx, Job{Type: "work", Priority: PriorityHigh, Payload: map[string]string{"tag": tag}})
	}
	_, _ = qFair.Enqueue(ctx, Job{Type: "work", Priority: PriorityNormal, Payload: map[string]string{"tag": "N1"}})

	for i := 0; i < 4; i++ {
		_, _ = qFair.ProcessNext(ctx)
	}
	// With PriorityFairnessQuantum=2, after H1 and H2 run, N1 must be scheduled before H3!
	if len(execOrder) != 4 || execOrder[2] != "N1" {
		t.Fatalf("expected PriorityFairnessQuantum=2 to run N1 third, got order %v", execOrder)
	}

	// 2. AdmissionBlock & MaxPendingProducers + Uncooperative Handler Shutdown test
	storePath := filepath.Join(t.TempDir(), "uncoop_shutdown.wal")
	q, err := New(Options{
		StoragePath:         storePath,
		MaxPending:          1,
		AdmissionPolicy:     AdmissionBlock,
		MaxPendingProducers: 1,
		JobTimeout:          30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New blocking queue: %v", err)
	}

	handlerStarted := make(chan struct{})
	releaseUncoop := make(chan struct{})
	q.Register("uncoop.task", func(ctx context.Context, job Job) error {
		close(handlerStarted)
		// Deliberately ignore ctx.Done() until releaseUncoop is closed after Shutdown returns.
		<-releaseUncoop
		return nil
	})

	// Fill the 1 pending slot.
	uncoopJob, err := q.Enqueue(ctx, Job{Type: "uncoop.task"})
	if err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}

	// Start 1 blocked producer (occupying MaxPendingProducers=1).
	prod1Entered := make(chan struct{})
	prod1Done := make(chan error, 1)
	go func() {
		close(prod1Entered)
		_, err := q.Enqueue(ctx, Job{Type: "uncoop.task"})
		prod1Done <- err
	}()
	<-prod1Entered
	for q.Stats().WaitingProducers < 1 {
		time.Sleep(2 * time.Millisecond)
	}

	// A second concurrent producer while WaitingProducers == MaxPendingProducers (1) must be rejected immediately.
	_, err = q.Enqueue(ctx, Job{Type: "uncoop.task"})
	if !errors.Is(err, ErrProducerBackpressureExceeded) {
		t.Fatalf("expected ErrProducerBackpressureExceeded when MaxPendingProducers=1 is full, got %v", err)
	}

	// Start 1 worker; it claims job 1, freeing the pending slot so producer 1 unblocks!
	q.StartWorkers(ctx, 1)
	<-handlerStarted
	if err := <-prod1Done; err != nil {
		t.Fatalf("expected blocked producer 1 to succeed once worker claimed job 1, got %v", err)
	}

	// Now call Shutdown with a short deadline while the uncooperative handler ignores cancellation.
	shutCtx, cancelShut := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancelShut()
	shutErr := q.Shutdown(shutCtx)
	if !errors.Is(shutErr, context.DeadlineExceeded) || !errors.Is(shutErr, ErrUncooperativeHandlers) {
		t.Fatalf("expected Shutdown error to wrap both DeadlineExceeded and ErrUncooperativeHandlers, got %v", shutErr)
	}
	if q.Stats().UncooperativeWorkers < 1 {
		t.Fatalf("expected UncooperativeWorkers >= 1 in Stats(), got %+v", q.Stats())
	}

	// Release the uncooperative goroutine so test cleanup is clean.
	close(releaseUncoop)

	// Because Shutdown released the storage file lock without compacting over the in-flight WAL state,
	// a new Queue instance can immediately open storePath and recover the interrupted running job back to pending!
	qReopened, err := New(Options{StoragePath: storePath})
	if err != nil {
		t.Fatalf("expected storage lock to be released by Shutdown on timeout, got %v", err)
	}
	defer func() { _ = qReopened.Shutdown(ctx) }()

	recJob, ok := qReopened.Get(uncoopJob.ID)
	if !ok || recJob.Status != StatusPending {
		t.Fatalf("expected interrupted job %s to be recovered as StatusPending on reopen, got ok=%v status=%s", uncoopJob.ID, ok, recJob.Status)
	}
	if qReopened.Stats().LastRecoveryCount < 1 {
		t.Fatalf("expected LastRecoveryCount >= 1 after recovering interrupted job, got %d", qReopened.Stats().LastRecoveryCount)
	}
}

func TestObserverPanicSafetyOnlineBackupRestoreAndPurgeTerminal(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "primary.wal")
	backupPath := filepath.Join(tmpDir, "backup.wal")
	restorePath := filepath.Join(tmpDir, "restored.wal")

	q, err := New(Options{StoragePath: storePath})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	// Install an observer that panics on every callback; queue operations must survive and count ObserverPanics.
	q.SetObserver(func(ctx context.Context, eventName string, meta map[string]any) {
		panic("simulated observer panic on " + eventName)
	})
	q.Register("cleanup.task", func(ctx context.Context, job Job) error {
		return nil
	})

	for i := 0; i < 4; i++ {
		if _, err := q.Enqueue(ctx, Job{Type: "cleanup.task"}); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
		if _, err := q.ProcessNext(ctx); err != nil {
			t.Fatalf("ProcessNext %d: %v", i, err)
		}
	}
	st := q.Stats()
	if st.ObserverPanics < 4 || st.Completed != 4 {
		t.Fatalf("expected ObserverPanics>=4 and Completed=4 despite panicking observer, got %+v", st)
	}

	// Online backup + verification.
	manifest, err := q.Backup(ctx, backupPath)
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if manifest.JobCount != 4 || manifest.Bytes <= 0 {
		t.Fatalf("unexpected BackupManifest: %+v", manifest)
	}
	vRep, err := VerifyStorageFile(backupPath, DefaultMaxWALRecordBytes)
	if err != nil || vRep.LiveJobs != 4 {
		t.Fatalf("VerifyStorageFile failed: rep=%+v err=%v", vRep, err)
	}

	// Restoring onto an actively locked storePath must fail with ErrStorageLocked.
	if _, err := RestoreBackup(ctx, backupPath, storePath); !errors.Is(err, ErrStorageLocked) {
		t.Fatalf("expected RestoreBackup onto active storePath to fail with ErrStorageLocked, got %v", err)
	}

	// Corrupted backup file must be rejected by VerifyStorageFile and RestoreBackup with ErrBackupCorrupt.
	corruptPath := filepath.Join(tmpDir, "corrupt.wal")
	rawBackup, _ := os.ReadFile(backupPath)
	if err := os.WriteFile(corruptPath, append(rawBackup, []byte("{\"v\":1,\"op\":\"upsert\",\"crc\":123")...), 0o600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}
	if _, err := RestoreBackup(ctx, corruptPath, restorePath); !errors.Is(err, ErrBackupCorrupt) {
		t.Fatalf("expected RestoreBackup of corrupt archive to fail with ErrBackupCorrupt, got %v", err)
	}

	// Valid RestoreBackup to restorePath succeeds and opens cleanly with all 4 jobs.
	if _, err := RestoreBackup(ctx, backupPath, restorePath); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	qRestored, err := New(Options{StoragePath: restorePath})
	if err != nil {
		t.Fatalf("New restored queue: %v", err)
	}
	defer func() { _ = qRestored.Shutdown(ctx) }()
	if qRestored.Stats().Completed != 4 {
		t.Fatalf("expected 4 completed jobs in restored queue, got %+v", qRestored.Stats())
	}

	// PurgeTerminal with MaxTerminalJobs=1 removes 3 of the 4 completed jobs.
	purgeRep, err := qRestored.PurgeTerminal(ctx, RetentionPolicy{MaxTerminalJobs: 1})
	if err != nil {
		t.Fatalf("PurgeTerminal: %v", err)
	}
	if purgeRep.CompletedPurged != 3 || qRestored.Stats().Completed != 1 {
		t.Fatalf("expected 3 purged and 1 remaining completed job, got rep=%+v stats=%+v", purgeRep, qRestored.Stats())
	}
}
