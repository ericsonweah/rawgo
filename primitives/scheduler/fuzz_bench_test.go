package scheduler_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func FuzzParseCron(f *testing.F) {
	seeds := []string{
		"* * * * *",
		"*/15 * * * *",
		"0 9-17 * * MON-FRI",
		"30 2 * * *",
		"0 0 L * *",
		"0 0 29 2 *",
		"0 0 31 2 *",
		"@daily",
		"@hourly",
		"@seconds */5 * * * * *",
		"invalid cron",
		"1,,2 * * * *",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	ref := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	nyLoc, _ := scheduler.ResolveLocation("America/New_York")

	f.Fuzz(func(t *testing.T, expr string) {
		cs, err := scheduler.ParseCron(expr)
		if err != nil {
			return
		}
		nextUTC := cs.Next(ref)
		if !nextUTC.IsZero() && !nextUTC.After(ref) {
			t.Fatalf("Next(%v) = %v is not strictly after ref for %q", ref, nextUTC, expr)
		}
		if nyLoc != nil {
			nextNY, ok := cs.NextInLocation(ref, nyLoc, scheduler.DOMDOWOr, scheduler.DSTSkipForwardRunOnce)
			if ok && !nextNY.UTC().After(ref.UTC()) {
				t.Fatalf("NextInLocation(%v) = %v is not strictly after ref for %q", ref, nextNY, expr)
			}
		}
	})
}

func FuzzPersistedWALRecovery(f *testing.F) {
	f.Add([]byte("v1|00000000|e30=\n"))
	f.Add([]byte("corrupt-line\n"))
	f.Add([]byte("v99|deadbeef|e30=\n"))

	f.Fuzz(func(t *testing.T, walBytes []byte) {
		// ScanWALRecords must never panic on arbitrary input bytes
		_ = scheduler.ScanWALRecords(bytes.NewReader(walBytes), func(_ int, _, _ string) error {
			return nil
		})
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "scheduler.wal"), walBytes, 0o600)
		s, err := scheduler.New(scheduler.Options{
			StorageDir:   dir,
			RecoveryMode: scheduler.RecoveryTolerateTruncatedTail,
		})
		if err == nil {
			_ = s.Shutdown(context.Background())
		}
	})
}

func BenchmarkCronNextUTC(b *testing.B) {
	cs, err := scheduler.ParseCron("*/15 9-17 * * MON-FRI")
	if err != nil {
		b.Fatal(err)
	}
	ref := time.Date(2026, time.November, 6, 12, 7, 0, 0, time.UTC)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cs.Next(ref)
	}
}

func BenchmarkCronNextTimezoneDST(b *testing.B) {
	loc, err := scheduler.ResolveLocation("America/New_York")
	if err != nil {
		b.Fatal(err)
	}
	cs, err := scheduler.ParseCronWithOptions("30 2 * * *", scheduler.CronOptions{
		Location:  loc,
		DSTPolicy: scheduler.DSTSkipForwardRunOnce,
	})
	if err != nil {
		b.Fatal(err)
	}
	ref := time.Date(2026, time.March, 8, 1, 0, 0, 0, loc)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cs.Next(ref)
	}
}

func BenchmarkSchedulerTickLargePopulation1000Schedules(b *testing.B) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)
	s, err := scheduler.New(scheduler.Options{
		Clock:               clock,
		MaxSchedules:        5000,
		MaxActiveExecutions: 128,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	noop := func(ctx context.Context, exec scheduler.ExecutionContext) error { return nil }
	for i := 0; i < 1000; i++ {
		_, err := s.Register(scheduler.Definition{
			ID:       fmt.Sprintf("sched-%04d", i),
			Interval: time.Duration(10+(i%50)) * time.Minute,
			Handler:  noop,
		})
		if err != nil {
			b.Fatal(err)
		}
	}

	tickAt := start.Add(5 * time.Minute)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Tick(ctx, tickAt, false)
	}
}

func BenchmarkSchedulerDueBurst100Schedules(b *testing.B) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)
	s, err := scheduler.New(scheduler.Options{
		Clock:               clock,
		MaxActiveExecutions: 128,
		MaxPendingTotal:     512,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	noop := func(ctx context.Context, exec scheduler.ExecutionContext) error { return nil }
	for i := 0; i < 100; i++ {
		_, err := s.Register(scheduler.Definition{
			ID:       fmt.Sprintf("burst-%03d", i),
			Interval: 1 * time.Second,
			Handler:  noop,
		})
		if err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Tick(ctx, clock.Advance(1*time.Second), false)
	}
}

func BenchmarkSchedulerMisfireCatchUp(b *testing.B) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)
	s, err := scheduler.New(scheduler.Options{
		Clock:               clock,
		MaxActiveExecutions: 64,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	_, err = s.Register(scheduler.Definition{
		ID:              "catchup-bench",
		Interval:        1 * time.Second,
		MisfirePolicy:   scheduler.MisfireCatchUp,
		MaxCatchUpCount: 5,
		OverlapPolicy:   scheduler.OverlapAllow,
		MaxConcurrent:   16,
		Handler:         func(ctx context.Context, exec scheduler.ExecutionContext) error { return nil },
	})
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Tick(ctx, clock.Advance(10*time.Second), false)
	}
}
