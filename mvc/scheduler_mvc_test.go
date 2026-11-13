package mvc_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestMVCSchedulerIntegrationOperationReuseAndQueueDispatch(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_SECRET", "mvc-scheduler-test-secret-key-2026")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("APP_TIMEZONE", "America/New_York")

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if app.Scheduler.Metrics().DefaultTimeZone != "America/New_York" {
		t.Fatalf("DefaultTimeZone = %q, want America/New_York", app.Scheduler.Metrics().DefaultTimeZone)
	}

	// 1. Reusable business operation invoked via app.ScheduleOperation
	var opRuns atomic.Int32
	var observedIdempotencyKey string
	app.RegisterOperation("reports.reconcile_ledger", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		opRuns.Add(1)
		if k, ok := input["_idempotency_key"].(string); ok {
			observedIdempotencyKey = k
		}
		return "ok", nil
	})

	info, err := app.ScheduleOperation(scheduler.Definition{
		ID:       "nightly.reconcile",
		Kind:     scheduler.KindCron,
		CronExpr: "0 2 * * *",
	}, "reports.reconcile_ledger", map[string]any{"scope": "global"})
	if err != nil {
		t.Fatalf("ScheduleOperation: %v", err)
	}
	if info.Definition.TimeZone != "America/New_York" {
		t.Fatalf("schedule TimeZone = %q, want America/New_York", info.Definition.TimeZone)
	}

	occ, err := app.Scheduler.Trigger(ctx, "nightly.reconcile")
	if err != nil {
		t.Fatalf("Trigger nightly.reconcile: %v", err)
	}
	if opRuns.Load() != 1 || observedIdempotencyKey != "sched:nightly.reconcile:seq:1" || occ.State != scheduler.OccurrenceSucceeded {
		t.Fatalf("opRuns=%d idempotencyKey=%q occ=%+v", opRuns.Load(), observedIdempotencyKey, occ)
	}

	// 2. Cross-primitive Queue Dispatch via mvc.NewQueueDispatcher
	var queueJobExecuted atomic.Int32
	var receivedScheduleID string
	app.Queue.Register("exports.archive_audit", func(ctx context.Context, job queue.Job) error {
		queueJobExecuted.Add(1)
		receivedScheduleID = job.Payload["_schedule_id"]
		return nil
	})

	_, err = app.Scheduler.Register(scheduler.Definition{
		ID:            "audit.archive_hourly",
		TaskName:      "exports.archive_audit",
		Kind:          scheduler.KindFixedRate,
		Interval:      time.Hour,
		ExecutionMode: scheduler.ExecutionModeDispatch,
		Args:          map[string]string{"bucket": "compliance"},
	})
	if err != nil {
		t.Fatalf("Register dispatch schedule: %v", err)
	}

	dispOcc, err := app.Scheduler.Trigger(ctx, "audit.archive_hourly")
	if err != nil || dispOcc.State != scheduler.OccurrenceDispatched {
		t.Fatalf("Trigger dispatch schedule: occ=%+v, err=%v", dispOcc, err)
	}

	if ran, err := app.Queue.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("Queue.ProcessNext: ran=%v, err=%v", ran, err)
	}
	if queueJobExecuted.Load() != 1 || receivedScheduleID != "audit.archive_hourly" {
		t.Fatalf("queueJobExecuted=%d receivedScheduleID=%q", queueJobExecuted.Load(), receivedScheduleID)
	}
}
