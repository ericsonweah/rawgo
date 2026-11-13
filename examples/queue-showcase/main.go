package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/queue"
)

// PayoutPayload is a versioned typed job payload for standalone merchant payout settlements.
type PayoutPayload struct {
	PayoutID    string `json:"payout_id"`
	MerchantID  string `json:"merchant_id"`
	AmountCents int64  `json:"amount_cents"`
	AccountIBAN string `json:"account_iban"`
}

func (PayoutPayload) JobType() string { return "payout.settle" }

// ShowcaseReport summarizes the standalone queue workflow execution.
type ShowcaseReport struct {
	IdempotentJobID     string                          `json:"idempotent_job_id"`
	ConflictDetected    bool                            `json:"conflict_detected"`
	PullReservedAckedID string                          `json:"pull_reserved_acked_id"`
	ReplayedJobID       string                          `json:"replayed_job_id"`
	ReplayedAttemptCnt  int                             `json:"replayed_attempt_count"`
	BackupVerifiedJobs  int                             `json:"backup_verified_jobs"`
	PurgedCompleted     int                             `json:"purged_completed"`
	FinalStats          queue.QueueStats                `json:"final_stats"`
	BackupReport        queue.StorageVerificationReport `json:"backup_report"`
}

func runQueueShowcase(ctx context.Context, workDir string) (ShowcaseReport, error) {
	storePath := filepath.Join(workDir, "queue.wal")
	backupPath := filepath.Join(workDir, "queue.backup.wal")
	restoredPath := filepath.Join(workDir, "queue.restored.wal")

	q, err := queue.New(queue.Options{
		StoragePath:              storePath,
		DefaultMaxRetries:        2,
		RetryBackoff:             5 * time.Millisecond,
		LeaseDuration:            5 * time.Second,
		DefaultIdempotencyWindow: time.Hour,
	})
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("create queue: %w", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	q.RegisterSchemaVersions("payout.settle", 1)

	queue.RegisterTyped(q, "payout.settle", func(ctx context.Context, payload PayoutPayload, job queue.Job) error {
		if err := queue.VerifyLease(ctx); err != nil {
			return err
		}
		if payload.AccountIBAN == "INVALID_IBAN" {
			return queue.PermanentError(errors.New("invalid destination IBAN"))
		}
		if err := queue.BeginExternalEffect(ctx, "bank_wire:"+payload.PayoutID, "submit SEPA wire", map[string]string{
			"merchant_id": payload.MerchantID,
		}); err != nil {
			return err
		}
		if err := queue.CompleteExternalEffect(ctx, "bank_wire:"+payload.PayoutID, "wire_ref_"+payload.PayoutID, nil); err != nil {
			return err
		}
		return queue.RecordStep(ctx, "settle_ledger", "completed", fmt.Sprintf("settled %d cents", payload.AmountCents))
	})

	// 1. Producer idempotency key: enqueue, re-enqueue identical payload (idempotent hit), and reject conflicting payload.
	job1, err := queue.DispatchStruct(ctx, q, PayoutPayload{
		PayoutID:    "po_1001",
		MerchantID:  "merch_alpha",
		AmountCents: 125_00,
		AccountIBAN: "DE89370400440532013000",
	},
		queue.WithQueue("settlements"),
		queue.WithTenantID("tenant_eu"),
		queue.WithPayloadVersion(1),
		queue.WithIdempotencyKey("idem_po_1001"),
		queue.WithMetadata(map[string]string{"region": "eu-central"}),
	)
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("dispatch job1: %w", err)
	}

	dupJob, err := queue.DispatchStruct(ctx, q, PayoutPayload{
		PayoutID:    "po_1001",
		MerchantID:  "merch_alpha",
		AmountCents: 125_00,
		AccountIBAN: "DE89370400440532013000",
	},
		queue.WithQueue("settlements"),
		queue.WithTenantID("tenant_eu"),
		queue.WithPayloadVersion(1),
		queue.WithIdempotencyKey("idem_po_1001"),
		queue.WithMetadata(map[string]string{"region": "eu-central"}),
	)
	if err != nil || dupJob.ID != job1.ID {
		return ShowcaseReport{}, fmt.Errorf("expected idempotent duplicate to return %s, got %+v (err=%v)", job1.ID, dupJob, err)
	}

	_, conflictErr := queue.DispatchStruct(ctx, q, PayoutPayload{
		PayoutID:    "po_1001",
		MerchantID:  "merch_alpha",
		AmountCents: 999_00, // Conflicting amount for same idempotency key!
		AccountIBAN: "DE89370400440532013000",
	},
		queue.WithQueue("settlements"),
		queue.WithTenantID("tenant_eu"),
		queue.WithPayloadVersion(1),
		queue.WithIdempotencyKey("idem_po_1001"),
	)
	if !errors.Is(conflictErr, queue.ErrIdempotencyConflict) {
		return ShowcaseReport{}, fmt.Errorf("expected ErrIdempotencyConflict, got %v", conflictErr)
	}

	if ran, err := q.ProcessNextFromQueues(ctx, "settlements"); err != nil || !ran {
		return ShowcaseReport{}, fmt.Errorf("process job1: ran=%v err=%v", ran, err)
	}

	// 2. Pull-based Reserve + RenewLease + Ack workflow on a named queue.
	pullJob, err := q.Enqueue(ctx, queue.Job{
		Type:     "audit.export",
		Queue:    "exports",
		Priority: queue.PriorityHigh,
		Payload:  map[string]string{"export_id": "exp_2026_11"},
	})
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("enqueue pullJob: %w", err)
	}
	res, ok, err := q.Reserve(ctx, "exports")
	if err != nil || !ok || res.Job.ID != pullJob.ID {
		return ShowcaseReport{}, fmt.Errorf("reserve exports: ok=%v err=%v", ok, err)
	}
	renewed, err := q.RenewLease(ctx, res.Receipt, 10*time.Second)
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("renew lease: %w", err)
	}
	ackRes, err := q.Ack(ctx, renewed)
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("ack pullJob: %w", err)
	}

	// 3. Dead-Letter Queue (DLQ) & Deliberate Replay preserving AttemptHistory.
	badJob, err := queue.DispatchStruct(ctx, q, PayoutPayload{
		PayoutID:    "po_1002",
		MerchantID:  "merch_beta",
		AmountCents: 50_00,
		AccountIBAN: "INVALID_IBAN",
	},
		queue.WithQueue("settlements"),
		queue.WithPayloadVersion(1),
	)
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("dispatch badJob: %w", err)
	}
	if _, err := q.ProcessNextFromQueues(ctx, "settlements"); err != nil {
		return ShowcaseReport{}, err
	}
	if len(q.DeadLetters()) != 1 {
		return ShowcaseReport{}, fmt.Errorf("expected 1 job in DeadLetters(), got %d", len(q.DeadLetters()))
	}

	fixedJobTemplate, err := queue.NewTypedJob("payout.settle", PayoutPayload{
		PayoutID:    "po_1002",
		MerchantID:  "merch_beta",
		AmountCents: 50_00,
		AccountIBAN: "FR7630006000011234567890189",
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	replayed, err := q.ReplayJob(ctx, badJob.ID, queue.ReplayOptions{
		Mode:            queue.ReplayInPlace,
		PayloadPolicy:   queue.ReplayReplacePayload,
		ReplacementData: fixedJobTemplate.Data,
		DedupPolicy:     queue.ReplayKeepDedup,
		BudgetPolicy:    queue.ReplayResetAttempts,
		MaxAttempts:     2,
		OperatorReason:  "merchant updated verified IBAN",
	})
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("replay badJob: %w", err)
	}
	if _, err := q.ProcessNextFromQueues(ctx, "settlements"); err != nil {
		return ShowcaseReport{}, err
	}
	finalReplayed, _ := q.Get(replayed.ID)

	// 4. Online Backup, Verification, Restore, and Terminal Retention Purge.
	if _, err := q.Backup(ctx, backupPath); err != nil {
		return ShowcaseReport{}, fmt.Errorf("backup: %w", err)
	}
	vRep, err := queue.RestoreBackup(ctx, backupPath, restoredPath)
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("restore backup: %w", err)
	}

	zeroDur := time.Duration(0)
	purgeRep, err := q.PurgeTerminal(ctx, queue.RetentionPolicy{
		CompletedOlderThan: &zeroDur,
	})
	if err != nil {
		return ShowcaseReport{}, fmt.Errorf("purge terminal: %w", err)
	}

	return ShowcaseReport{
		IdempotentJobID:     job1.ID,
		ConflictDetected:    true,
		PullReservedAckedID: ackRes.Job.ID,
		ReplayedJobID:       finalReplayed.ID,
		ReplayedAttemptCnt:  len(finalReplayed.AttemptHistory),
		BackupVerifiedJobs:  vRep.LiveJobs,
		PurgedCompleted:     purgeRep.CompletedPurged,
		FinalStats:          q.Stats(),
		BackupReport:        vRep,
	}, nil
}

func main() {
	dir, err := os.MkdirTemp("", "rawgo-queue-showcase-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	rep, err := runQueueShowcase(context.Background(), dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "queue showcase failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("=== RawGo Standalone Queue Showcase (Durable WAL, Leases, Idempotency & Replay) ===")
	fmt.Printf("Idempotent settlement job: %s (conflict rejected=%v)\n", rep.IdempotentJobID, rep.ConflictDetected)
	fmt.Printf("Pull-reserved & acknowledged export job: %s\n", rep.PullReservedAckedID)
	fmt.Printf("DLQ replayed job: %s (preserved attempt history entries=%d)\n", rep.ReplayedJobID, rep.ReplayedAttemptCnt)
	fmt.Printf("Online backup verified live jobs: %d (%d bytes)\n", rep.BackupVerifiedJobs, rep.BackupReport.Bytes)
	fmt.Printf("Purged completed terminal jobs: %d (total processed=%d)\n", rep.PurgedCompleted, rep.FinalStats.TotalProcessed)
}
