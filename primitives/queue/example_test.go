package queue_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/queue"
)

// ExampleNew_ordinaryBackgroundWorkflow demonstrates an ordinary Go application
// consuming github.com/ericsonweah/rawgo/primitives/queue directly for bounded background work,
// step checkpoints, progress events, timeout/cancellation handling, and explicit
// shutdown cleanup without requiring external-effect fencing or reconciliation.
func ExampleNew_ordinaryBackgroundWorkflow() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "rawgo-queue-example-*")
	if err != nil {
		fmt.Println("tempdir error:", err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	q, err := queue.New(queue.Options{
		StoragePath:       filepath.Join(dir, "jobs.wal"),
		MaxPending:        64,
		DefaultMaxRetries: 2,
		MaxEventsPerJob:   16,
	})
	if err != nil {
		fmt.Println("new queue error:", err)
		return
	}
	defer func() { _ = q.Shutdown(ctx) }()

	type invoicePayload struct {
		InvoiceID string `json:"invoice_id"`
		AmountCents int  `json:"amount_cents"`
	}

	q.Register("billing.generate_invoice", func(jctx context.Context, job queue.Job) error {
		var p invoicePayload
		if err := json.Unmarshal(job.Data, &p); err != nil {
			return err
		}
		if err := queue.RecordStep(jctx, "render-pdf", "completed", "rendered "+p.InvoiceID); err != nil {
			return err
		}
		queue.ReportProgress(jctx, 100, "invoice ready")
		return nil
	})

	payload, _ := json.Marshal(invoicePayload{InvoiceID: "inv_1001", AmountCents: 4900})
	job, err := q.Enqueue(ctx, queue.Job{
		ID:       "job_invoice_1001",
		Type:     "billing.generate_invoice",
		TenantID: "acct-demo",
		Data:     payload,
		Timeout:  2 * time.Second,
	})
	if err != nil {
		fmt.Println("enqueue error:", err)
		return
	}

	// Enqueue a second job and cancel it before execution to demonstrate bounded cancellation.
	canceledJob, err := q.Enqueue(ctx, queue.Job{
		ID:       "job_invoice_1002",
		Type:     "billing.generate_invoice",
		TenantID: "acct-demo",
		Data:     payload,
		Timeout:  2 * time.Second,
	})
	if err != nil {
		fmt.Println("enqueue second job error:", err)
		return
	}
	if err := q.CancelJobWithReason(ctx, canceledJob.ID, "customer voided draft invoice"); err != nil {
		fmt.Println("cancel error:", err)
		return
	}

	if _, err := q.ProcessNext(ctx); err != nil {
		fmt.Println("process error:", err)
		return
	}

	doneSnap, _ := q.Get(job.ID)
	canceledSnap, _ := q.Get(canceledJob.ID)
	fmt.Printf("job 1: status=%s step=%s\n", doneSnap.Status, doneSnap.Steps[0].Name)
	fmt.Printf("job 2: status=%s reason=%s\n", canceledSnap.Status, canceledSnap.CancelReason)

	// Output:
	// job 1: status=completed step=render-pdf
	// job 2: status=cancelled reason=customer voided draft invoice
}

// ExampleBeginExternalEffect demonstrates the advanced operational contract
// for workflows that perform irreversible external side effects and require resource
// fencing and durable-intent tracking before executing the external mutation.
func ExampleBeginExternalEffect() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "rawgo-queue-effect-example-*")
	if err != nil {
		fmt.Println("tempdir error:", err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	q, err := queue.New(queue.Options{
		StoragePath: filepath.Join(dir, "effects.wal"),
	})
	if err != nil {
		fmt.Println("new queue error:", err)
		return
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.Register("dns.switch_record", func(jctx context.Context, job queue.Job) error {
		if err := queue.VerifyLease(jctx); err != nil {
			return err
		}
		if err := queue.BeginExternalEffect(jctx, "apply-cname", "update CNAME target", map[string]string{
			"record": "app.example.test",
		}); err != nil {
			return err
		}
		// Perform external side effect only after BeginExternalEffect succeeds.
		return queue.CompleteExternalEffect(jctx, "apply-cname", "provider-change-42", map[string]string{
			"status": "propagated",
		})
	})

	job, err := q.Enqueue(ctx, queue.Job{
		ID:             "job_dns_01",
		Type:           "dns.switch_record",
		TenantID:       "tenant-ops",
		ResourceKey:    "dns:app.example.test",
		ConflictPolicy: queue.ConflictReject,
		Timeout:        2 * time.Second,
	})
	if err != nil {
		fmt.Println("enqueue error:", err)
		return
	}

	// Conflicting concurrent mutation on the same ResourceKey with ConflictReject returns ErrConflictingJob.
	_, conflictErr := q.Enqueue(ctx, queue.Job{
		ID:             "job_dns_02",
		Type:           "dns.switch_record",
		TenantID:       "tenant-ops",
		ResourceKey:    "dns:app.example.test",
		ConflictPolicy: queue.ConflictReject,
	})

	if _, err := q.ProcessNext(ctx); err != nil {
		fmt.Println("process error:", err)
		return
	}

	snap, _ := q.Get(job.ID)
	fmt.Printf("conflict rejected=%v status=%s effect=%s:%s epoch=%d\n",
		errors.Is(conflictErr, queue.ErrConflictingJob),
		snap.Status,
		snap.Effects[0].Key,
		snap.Effects[0].Status,
		snap.ResourceEpoch,
	)

	// Output:
	// conflict rejected=true status=completed effect=apply-cname:completed epoch=1
}
