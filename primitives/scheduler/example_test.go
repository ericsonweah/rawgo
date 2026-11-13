package scheduler_test

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func ExampleScheduler_recurrenceAndTimeZones() {
	ctx := context.Background()
	start := time.Date(2026, time.March, 8, 1, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	s, _ := scheduler.New(scheduler.Options{
		Clock:           clock,
		DefaultTimeZone: "UTC",
	})
	defer func() { _ = s.Shutdown(ctx) }()

	// Register a cron schedule in America/New_York across the 2026-03-08 DST spring-forward boundary
	_, _ = s.Register(scheduler.Definition{
		ID:        "ny.opening_bell",
		Name:      "NYC Market Prep",
		Kind:      scheduler.KindCron,
		CronExpr:  "30 2 * * *",
		TimeZone:  "America/New_York",
		DSTPolicy: scheduler.DSTSkipForwardRunOnce,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			fmt.Printf("Executed %s (source=%s)\n", exec.ScheduleID, exec.TriggerSource)
			return nil
		},
	})

	nextRun, ok, _ := s.NextRun("ny.opening_bell")
	fmt.Printf("Next run scheduled: %v (DST boundary=%s)\n", ok, nextRun.Format("2006-01-02 15:04:05 MST"))

	// Advance clock across the spring-forward transition (07:00 UTC == 03:00 EDT)
	s.Tick(ctx, clock.Advance(6*time.Hour), false)

	// Output:
	// Next run scheduled: true (DST boundary=2026-03-08 03:00:00 EDT)
	// Executed ny.opening_bell (source=scheduled)
}

func ExampleScheduler_durableRecoveryAndDispatcher() {
	ctx := context.Background()
	dir, _ := os.MkdirTemp("", "rawgo-sched-example-*")
	defer os.RemoveAll(dir)

	clock := scheduler.NewManualClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))

	// 1. Create durable scheduler and register a schedule bound by TaskName
	s1, _ := scheduler.New(scheduler.Options{
		Clock:      clock,
		StorageDir: dir,
	})
	_ = s1.RegisterHandler("invoices.settle", func(ctx context.Context, exec scheduler.ExecutionContext) error {
		return nil
	})
	_, _ = s1.Register(scheduler.Definition{
		ID:            "billing.settle",
		TaskName:      "invoices.settle",
		Kind:          scheduler.KindFixedRate,
		Interval:      5 * time.Minute,
		MisfirePolicy: scheduler.MisfireCoalesce,
	})
	_ = s1.Shutdown(ctx)

	// 2. Reopen from durable storage after 15m downtime and dispatch due work via Dispatcher
	clock.Advance(15 * time.Minute)
	s2, _ := scheduler.New(scheduler.Options{
		Clock:      clock,
		StorageDir: dir,
		Dispatcher: scheduler.DispatcherFunc(func(ctx context.Context, env scheduler.DispatchEnvelope) error {
			fmt.Printf("Dispatched %s (task=%s coalesced=%d idempotency=%s)\n",
				env.ScheduleID, env.TaskName, env.CoalescedCount, env.IdempotencyKey)
			return nil
		}),
	})
	defer func() { _ = s2.Shutdown(ctx) }()

	s2.Tick(ctx, clock.Now(), false)

	// Output:
	// Dispatched billing.settle (task=invoices.settle coalesced=3 idempotency=sched:billing.settle:seq:1)
}
