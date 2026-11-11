package queue

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestTenantQuotaAdmissionConcurrencyAndDedupIsolation(t *testing.T) {
	dir := t.TempDir()
	storagePath := filepath.Join(dir, "queue.wal")

	q, err := New(Options{
		StoragePath:            storagePath,
		MaxPending:             100,
		MaxPendingPerTenant:    2,
		MaxConcurrentPerTenant: 1,
		TenantQuotas: map[string]TenantQuota{
			"tenant-enterprise": {MaxPending: 5, MaxConcurrent: 2},
		},
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New queue: %v", err)
	}
	defer func() { _ = q.Shutdown(context.Background()) }()

	ctx := context.Background()

	// 1. Verify DedupKey is isolated per tenant (no cross-tenant collision)
	jAlpha1, err := q.Enqueue(ctx, Job{
		Type:     "deploy",
		TenantID: "tenant-alpha",
		DedupKey: "release-v1",
	})
	if err != nil {
		t.Fatalf("Enqueue tenant-alpha j1: %v", err)
	}
	if _, err := q.Enqueue(ctx, Job{
		Type:     "deploy",
		TenantID: "tenant-alpha",
		DedupKey: "release-v1",
	}); !errors.Is(err, ErrDuplicateJob) {
		t.Fatalf("expected ErrDuplicateJob within same tenant, got %v", err)
	}
	jBeta1, err := q.Enqueue(ctx, Job{
		Type:     "deploy",
		TenantID: "tenant-beta",
		DedupKey: "release-v1",
	})
	if err != nil {
		t.Fatalf("expected tenant-beta to reuse same DedupKey independently, got %v", err)
	}
	if got, ok := q.LookupByTenantDedupKey("tenant-beta", "release-v1"); !ok || got.ID != jBeta1.ID {
		t.Fatalf("LookupByTenantDedupKey mismatch: ok=%v got=%+v", ok, got)
	}

	// 2. Verify cross-tenant read and cancel denial
	if _, err := q.GetForTenant("tenant-beta", jAlpha1.ID); !errors.Is(err, ErrTenantAccessDenied) {
		t.Fatalf("expected ErrTenantAccessDenied on cross-tenant GetForTenant, got %v", err)
	}
	if err := q.CancelJobForTenant(ctx, "tenant-beta", jAlpha1.ID, "unauthorized"); !errors.Is(err, ErrTenantAccessDenied) {
		t.Fatalf("expected ErrTenantAccessDenied on cross-tenant CancelJobForTenant, got %v", err)
	}
	if betaList := q.ListForTenant("tenant-beta", ""); len(betaList) != 1 || betaList[0].ID != jBeta1.ID {
		t.Fatalf("unexpected ListForTenant(tenant-beta): %+v", betaList)
	}

	// 3. Verify noisy tenant-alpha hits MaxPendingPerTenant=2 without starving tenant-beta or tenant-enterprise
	if _, err := q.Enqueue(ctx, Job{Type: "deploy", TenantID: "tenant-alpha"}); err != nil {
		t.Fatalf("Enqueue tenant-alpha j2: %v", err)
	}
	if _, err := q.Enqueue(ctx, Job{Type: "deploy", TenantID: "tenant-alpha"}); !errors.Is(err, ErrTenantQuotaExceeded) {
		t.Fatalf("expected ErrTenantQuotaExceeded on 3rd pending job for tenant-alpha, got %v", err)
	}
	// tenant-beta still has room for its 2nd job
	if _, err := q.Enqueue(ctx, Job{Type: "deploy", TenantID: "tenant-beta"}); err != nil {
		t.Fatalf("expected tenant-beta unaffected by tenant-alpha quota exhaustion: %v", err)
	}
	// tenant-enterprise override allows up to 5 pending jobs
	for i := range 5 {
		if _, err := q.Enqueue(ctx, Job{Type: "deploy", TenantID: "tenant-enterprise"}); err != nil {
			t.Fatalf("Enqueue tenant-enterprise #%d: %v", i+1, err)
		}
	}
	if _, err := q.Enqueue(ctx, Job{Type: "deploy", TenantID: "tenant-enterprise"}); !errors.Is(err, ErrTenantQuotaExceeded) {
		t.Fatalf("expected ErrTenantQuotaExceeded on 6th pending job for tenant-enterprise, got %v", err)
	}

	// 4. Verify per-tenant concurrency quota during worker execution
	var alphaInFlight atomic.Int32
	var maxAlphaObserved atomic.Int32
	var entInFlight atomic.Int32
	var maxEntObserved atomic.Int32
	var totalDone atomic.Int32

	q.Register("deploy", func(ctx context.Context, job Job) error {
		switch job.TenantID {
		case "tenant-alpha":
			cur := alphaInFlight.Add(1)
			for {
				prev := maxAlphaObserved.Load()
				if cur <= prev || maxAlphaObserved.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(35 * time.Millisecond)
			alphaInFlight.Add(-1)
		case "tenant-enterprise":
			cur := entInFlight.Add(1)
			for {
				prev := maxEntObserved.Load()
				if cur <= prev || maxEntObserved.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(35 * time.Millisecond)
			entInFlight.Add(-1)
		}
		totalDone.Add(1)
		return nil
	})

	q.StartWorkers(ctx, 4)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && totalDone.Load() < 9 {
		time.Sleep(15 * time.Millisecond)
	}
	if got := totalDone.Load(); got != 9 {
		t.Fatalf("expected all 9 jobs completed, got %d", got)
	}
	if got := maxAlphaObserved.Load(); got > 1 {
		t.Fatalf("expected tenant-alpha concurrency <= 1, observed %d", got)
	}
	if got := maxEntObserved.Load(); got > 2 {
		t.Fatalf("expected tenant-enterprise concurrency <= 2, observed %d", got)
	}
}

func TestAbortExternalEffectAllowsCleanCooperativeCancellation(t *testing.T) {
	ctx := context.Background()
	q, err := New(Options{
		StoragePath:  t.TempDir() + "/abort-effect.json",
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	started := make(chan struct{})
	q.Register("host.exec", func(ctx context.Context, _ Job) error {
		if err := BeginExternalEffect(ctx, "exec.commit", "supervised process", nil); err != nil {
			return err
		}
		close(started)
		<-ctx.Done()
		if err := AbortExternalEffect(ctx, "exec.commit", "terminated child process group before commit"); err != nil {
			return err
		}
		return ctx.Err()
	})
	q.StartWorkers(ctx, 1)

	j, err := q.Enqueue(ctx, Job{Type: "host.exec", TenantID: "t1"})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	<-started
	if err := q.CancelJobForTenant(ctx, "t1", j.ID, "user cancelled"); err != nil {
		t.Fatalf("CancelJobForTenant: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, gerr := q.GetForTenant("t1", j.ID)
		if gerr == nil && got.Status == StatusCancelled {
			if len(got.Effects) != 1 || got.Effects[0].Status != EffectAborted {
				t.Fatalf("expected EffectAborted, got %+v", got.Effects)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	got, _ := q.GetForTenant("t1", j.ID)
	t.Fatalf("expected StatusCancelled after AbortExternalEffect, got %s (%+v)", got.Status, got.Effects)
}
