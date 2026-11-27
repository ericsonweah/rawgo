package scheduler_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestScheduleKindsOneTimeDelayedFixedRateFixedDelayAndCron(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 10, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	s, err := scheduler.New(scheduler.Options{
		Clock:           clock,
		DefaultTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	// 1. One-time execution at a specified instant (KindOneTimeAt)
	var oneTimeAtRuns atomic.Int32
	targetAt := start.Add(15 * time.Minute)
	_, err = s.Register(scheduler.Definition{
		ID:    "once.at",
		Name:  "One-Time At",
		Kind:  scheduler.KindOneTimeAt,
		RunAt: targetAt,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			oneTimeAtRuns.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register once.at: %v", err)
	}

	// 2. Delayed execution (KindOneTimeDelay)
	var delayRuns atomic.Int32
	_, err = s.Register(scheduler.Definition{
		ID:    "once.delay",
		Name:  "One-Time Delay",
		Kind:  scheduler.KindOneTimeDelay,
		Delay: 5 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			delayRuns.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register once.delay: %v", err)
	}

	// 3. Fixed-rate recurrence (every 10m anchored to nominal cadence)
	var fixedRateNominals []time.Time
	var mu sync.Mutex
	_, err = s.Register(scheduler.Definition{
		ID:       "rec.fixed_rate",
		Name:     "Fixed Rate 10m",
		Kind:     scheduler.KindFixedRate,
		Interval: 10 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			// Advance clock 3m during handler execution to prove FixedRate stays anchored to nominal 10m boundaries
			clock.Advance(3 * time.Minute)
			mu.Lock()
			fixedRateNominals = append(fixedRateNominals, exec.NominalTime)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register rec.fixed_rate: %v", err)
	}

	// 4. Fixed-delay recurrence (every 10m measured from completion!)
	var fixedDelayStarts []time.Time
	_, err = s.Register(scheduler.Definition{
		ID:       "rec.fixed_delay",
		Name:     "Fixed Delay 10m",
		Kind:     scheduler.KindFixedDelay,
		Interval: 10 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			fixedDelayStarts = append(fixedDelayStarts, clock.Now())
			mu.Unlock()
			// Simulate handler taking 4 minutes to complete
			clock.Advance(4 * time.Minute)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register rec.fixed_delay: %v", err)
	}

	// Advance 5m -> once.delay fires
	s.Tick(ctx, clock.Advance(5*time.Minute), false)
	if delayRuns.Load() != 1 || oneTimeAtRuns.Load() != 0 {
		t.Fatalf("at +5m: delayRuns=%d oneTimeAtRuns=%d", delayRuns.Load(), oneTimeAtRuns.Load())
	}
	infoDelay, _ := s.Inspect("once.delay")
	if infoDelay.Status != scheduler.StatusCompleted {
		t.Fatalf("once.delay status = %q, want completed", infoDelay.Status)
	}

	// Advance another 5m (to 10:10) -> rec.fixed_rate and rec.fixed_delay fire first time
	// During this tick, handlers advance clock by 3m + 4m = 7m (clock is now 10:17)
	// Fixed-rate next nominal is still 10:20; fixed-delay next nominal is completion (10:14) + 10m = 10:24!
	s.Tick(ctx, clock.Advance(5*time.Minute), false)

	if oneTimeAtRuns.Load() != 0 {
		t.Fatalf("expected once.at not yet run before tick at 10:15+")
	}
	// Tick at current clock (10:17) -> once.at (scheduled for 10:15) runs and completes
	s.Tick(ctx, clock.Now(), false)
	if oneTimeAtRuns.Load() != 1 {
		t.Fatalf("expected once.at to have run once, got %d", oneTimeAtRuns.Load())
	}

	nextRate, ok, _ := s.NextRun("rec.fixed_rate")
	if !ok || !nextRate.Equal(start.Add(20*time.Minute)) {
		t.Fatalf("rec.fixed_rate NextRun = %v, want %v (nominal cadence)", nextRate, start.Add(20*time.Minute))
	}
	nextDelay, ok, _ := s.NextRun("rec.fixed_delay")
	wantDelayNext := start.Add(14*time.Minute + 10*time.Minute) // 10:14 completion + 10m = 10:24
	if !ok || !nextDelay.Equal(wantDelayNext) {
		t.Fatalf("rec.fixed_delay NextRun = %v, want %v (measured from completion)", nextDelay, wantDelayNext)
	}
}

func TestCronDialectDOMDOWModesLastDaySecondsAndValidation(t *testing.T) {
	// 1. Standard 5-field, month/day names, ranges, steps, lists
	c1, err := scheduler.ParseCron("0,30 9-17/2 * JAN-MAR MON-FRI")
	if err != nil {
		t.Fatalf("ParseCron valid named expression: %v", err)
	}
	after := time.Date(2026, time.January, 2, 10, 0, 0, 0, time.UTC) // Friday
	next := c1.Next(after)
	want := time.Date(2026, time.January, 2, 11, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("Next = %v, want %v", next, want)
	}

	// 2. Last day of month ('L') across leap year Feb 2028 (29th) and non-leap Feb 2026 (28th)
	cLast, err := scheduler.ParseCron("0 12 L * *")
	if err != nil {
		t.Fatalf("ParseCron L: %v", err)
	}
	feb2026 := cLast.Next(time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC))
	if feb2026.Day() != 28 || feb2026.Month() != time.February {
		t.Fatalf("Feb 2026 L = %v, want Feb 28", feb2026)
	}
	feb2028 := cLast.Next(time.Date(2028, time.February, 1, 0, 0, 0, 0, time.UTC))
	if feb2028.Day() != 29 || feb2028.Month() != time.February {
		t.Fatalf("Feb 2028 L = %v, want Feb 29", feb2028)
	}

	// 3. DOM/DOW Or (default POSIX union) vs DOM/DOW And (intersection, e.g. Friday the 13th)
	cOr, err := scheduler.ParseCronWithOptions("0 0 13 * FRI", scheduler.CronOptions{
		DOMDOWMode: scheduler.DOMDOWOr,
	})
	if err != nil {
		t.Fatalf("ParseCron DOMDOWOr: %v", err)
	}
	cAnd, err := scheduler.ParseCronWithOptions("0 0 13 * FRI", scheduler.CronOptions{
		DOMDOWMode: scheduler.DOMDOWAnd,
	})
	if err != nil {
		t.Fatalf("ParseCron DOMDOWAnd: %v", err)
	}
	base := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	// In Nov 2026, Nov 6 is a Friday (matches DOW in OR mode), and Nov 13 is Friday the 13th (matches both!)
	orNext := cOr.Next(base)
	if orNext.Day() != 6 {
		t.Fatalf("DOMDOWOr next = %v, want Nov 6 (Friday)", orNext)
	}
	andNext := cAnd.Next(base)
	if andNext.Day() != 13 || andNext.Weekday() != time.Friday {
		t.Fatalf("DOMDOWAnd next = %v, want Nov 13 (Friday the 13th)", andNext)
	}

	// 4. 6-field second-precision cron and @descriptors
	cSec, err := scheduler.ParseCronSeconds("*/15 * * * * *")
	if err != nil {
		t.Fatalf("ParseCronSeconds: %v", err)
	}
	secNext := cSec.Next(time.Date(2026, 11, 6, 12, 0, 7, 0, time.UTC))
	if secNext.Second() != 15 {
		t.Fatalf("6-field next second = %d, want 15 (%v)", secNext.Second(), secNext)
	}

	for _, desc := range []string{"@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly", "@seconds 30 * * * * *"} {
		if _, err := scheduler.ParseCron(desc); err != nil {
			t.Fatalf("ParseCron(%q) failed: %v", desc, err)
		}
	}

	// 5. Reject malformed expressions and impossible calendar dates (e.g. Feb 30, Feb 31, Apr 31)
	invalidExprs := []string{
		"",
		"* * *",
		"* * * * * *", // 6 fields without WithSeconds
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 13 *",
		"* * * * 8",
		"*/0 * * * *",
		"10-5 * * * *",
		"1,,2 * * * *",
		"@unknown",
		"0 0 31 2 *", // Feb 31 is impossible
		"0 0 30 2 *", // Feb 30 is impossible
		"0 0 31 4 *", // April 31 is impossible
		"0 0 31 6,9,11 *",
	}
	for _, bad := range invalidExprs {
		if _, err := scheduler.ParseCron(bad); err == nil {
			t.Errorf("expected error for invalid cron expression %q, got nil", bad)
		}
	}

	// Feb 29 ("0 0 29 2 *") IS valid and resolves to leap year 2028
	cLeap, err := scheduler.ParseCron("0 0 29 2 *")
	if err != nil {
		t.Fatalf("ParseCron Feb 29: %v", err)
	}
	leapNext := cLeap.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if leapNext.Year() != 2028 || leapNext.Month() != time.February || leapNext.Day() != 29 {
		t.Fatalf("Feb 29 next from 2026 = %v, want 2028-02-29", leapNext)
	}

	// Bounded Preview
	prev := cLeap.Preview(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), 2)
	if len(prev) != 2 || prev[0].Year() != 2024 || prev[1].Year() != 2028 {
		t.Fatalf("Feb 29 Preview(2) = %v, want [2024-02-29, 2028-02-29]", prev)
	}
}

func TestTimeZonesAndDaylightSavingTransitions(t *testing.T) {
	nyLoc, err := scheduler.ResolveLocation("America/New_York")
	if err != nil {
		t.Fatalf("ResolveLocation(America/New_York): %v", err)
	}

	// 1. Spring Forward (2026-03-08 in America/New_York: 01:59:59 EST -> 03:00:00 EDT; 02:30 does not exist)
	beforeSpring := time.Date(2026, time.March, 8, 1, 45, 0, 0, nyLoc)

	// Policy A: DSTSkipForwardRunOnce (default) -> 02:30 coalesces and fires once at 03:00:00 EDT (2026-03-08)
	cronSpringOnce, err := scheduler.ParseCronWithOptions("30 2 * * *", scheduler.CronOptions{
		Location:  nyLoc,
		DSTPolicy: scheduler.DSTSkipForwardRunOnce,
	})
	if err != nil {
		t.Fatalf("ParseCron spring once: %v", err)
	}
	nextOnce := cronSpringOnce.Next(beforeSpring)
	wantSpringBoundary := time.Date(2026, time.March, 8, 3, 0, 0, 0, nyLoc)
	if !nextOnce.Equal(wantSpringBoundary) {
		t.Fatalf("DSTSkipForwardRunOnce spring gap next = %v, want %v", nextOnce, wantSpringBoundary)
	}
	// Subsequent run after 03:00 EDT is the next day (2026-03-09 02:30 EDT)
	nextDayAfterSpring := cronSpringOnce.Next(nextOnce)
	wantNextDay := time.Date(2026, time.March, 9, 2, 30, 0, 0, nyLoc)
	if !nextDayAfterSpring.Equal(wantNextDay) {
		t.Fatalf("after spring boundary next = %v, want %v", nextDayAfterSpring, wantNextDay)
	}

	// Policy B: DSTSkipNonexistent -> skips 2026-03-08 entirely and fires on 2026-03-09 02:30:00 EDT
	cronSpringSkip, err := scheduler.ParseCronWithOptions("30 2 * * *", scheduler.CronOptions{
		Location:  nyLoc,
		DSTPolicy: scheduler.DSTSkipNonexistent,
	})
	if err != nil {
		t.Fatalf("ParseCron spring skip: %v", err)
	}
	nextSkip := cronSpringSkip.Next(beforeSpring)
	if !nextSkip.Equal(wantNextDay) {
		t.Fatalf("DSTSkipNonexistent spring gap next = %v, want %v", nextSkip, wantNextDay)
	}

	// 2. Fall Back (2026-11-01 in America/New_York: 01:00..01:59 occurs twice: first in EDT -0400, then in EST -0500)
	beforeFall := time.Date(2026, time.November, 1, 0, 45, 0, 0, nyLoc) // 04:45 UTC

	// Policy A: DSTSkipForwardRunOnce (default) -> runs on first 01:30 EDT (05:30 UTC), skips second 01:30 EST (06:30 UTC), next is Nov 2 01:30 EST
	cronFallOnce, _ := scheduler.ParseCronWithOptions("30 1 * * *", scheduler.CronOptions{
		Location:  nyLoc,
		DSTPolicy: scheduler.DSTSkipForwardRunOnce,
	})
	fallPass1 := cronFallOnce.Next(beforeFall)
	if fallPass1.UTC().Hour() != 5 || fallPass1.UTC().Minute() != 30 {
		t.Fatalf("fall-back first pass UTC = %v, want 05:30 UTC (01:30 EDT)", fallPass1.UTC())
	}
	fallNextDay := cronFallOnce.Next(fallPass1)
	wantNov2 := time.Date(2026, time.November, 2, 1, 30, 0, 0, nyLoc)
	if !fallNextDay.Equal(wantNov2) {
		t.Fatalf("DSTSkipForwardRunOnce second call = %v, want %v (skipping repeated fold)", fallNextDay, wantNov2)
	}

	// Policy B: DSTRepeatFold -> runs on BOTH 01:30 EDT (05:30 UTC) and 01:30 EST (06:30 UTC)!
	cronFallRepeat, _ := scheduler.ParseCronWithOptions("30 1 * * *", scheduler.CronOptions{
		Location:  nyLoc,
		DSTPolicy: scheduler.DSTRepeatFold,
	})
	rep1 := cronFallRepeat.Next(beforeFall)
	rep2 := cronFallRepeat.Next(rep1)
	if rep1.UTC().Hour() != 5 || rep2.UTC().Hour() != 6 || rep2.Sub(rep1) != time.Hour {
		t.Fatalf("DSTRepeatFold passes = [%v (%v), %v (%v)], want 1h apart at 05:30 UTC and 06:30 UTC",
			rep1, rep1.UTC(), rep2, rep2.UTC())
	}

	// 3. Fixed UTC offset & Ambiguous "Local" rejection
	if _, err := scheduler.ResolveLocation("UTC+05:30"); err != nil {
		t.Fatalf("ResolveLocation(UTC+05:30): %v", err)
	}
	if _, err := scheduler.ResolveLocation("Local"); !errors.Is(err, scheduler.ErrInvalidTimeZone) {
		t.Fatalf("expected ErrInvalidTimeZone for 'Local', got %v", err)
	}
}

func TestWallClockJumpsAndProcessSuspension(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	s, err := scheduler.New(scheduler.Options{Clock: clock})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	var rateRuns atomic.Int32
	_, err = s.Register(scheduler.Definition{
		ID:            "elapsed.rate",
		Interval:      10 * time.Second,
		MisfirePolicy: scheduler.MisfireSkip,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			rateRuns.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register elapsed.rate: %v", err)
	}

	// Initialize tick baseline
	s.Tick(ctx, clock.Now(), false)

	// 1. Simulate backward wall-clock jump of 1 hour (e.g. NTP step backward)
	clock.SetWallClock(start.Add(-1 * time.Hour))
	s.Tick(ctx, clock.Now(), false)

	// Advance 10s from the new wall-clock anchor -> elapsed-time schedule must still fire after 10s, NOT wait 1h10s!
	s.Tick(ctx, clock.Advance(10*time.Second), false)
	if rateRuns.Load() != 1 {
		t.Fatalf("elapsed-time schedule runs after backward clock jump + 10s = %d, want 1", rateRuns.Load())
	}

	// 2. Simulate process suspension (laptop sleep / SIGSTOP) for 60s (6 intervals missed)
	// Under MisfireSkip, the 5 older missed slots are skipped and the current slot runs once.
	s.Tick(ctx, clock.Suspend(60*time.Second), false)
	info, _ := s.Inspect("elapsed.rate")
	if rateRuns.Load() != 2 || info.SkippedMisfireCount != 5 {
		t.Fatalf("after 60s suspension: runs=%d skippedMisfire=%d, want runs=2 skippedMisfire=5",
			rateRuns.Load(), info.SkippedMisfireCount)
	}
}

func TestOverlapPoliciesSkipAllowDeferCoalesceAndCooperativeReplace(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	s, err := scheduler.New(scheduler.Options{Clock: clock})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	// 1. OverlapDefer: queues up to MaxPendingOccurrences and executes sequentially after active run completes
	deferBlock := make(chan struct{})
	deferStarted := make(chan int, 4)
	var deferSeqs []uint64
	var mu sync.Mutex
	_, err = s.Register(scheduler.Definition{
		ID:                    "overlap.defer",
		Interval:              10 * time.Second,
		OverlapPolicy:         scheduler.OverlapDefer,
		MaxPendingOccurrences: 1,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			deferSeqs = append(deferSeqs, exec.Sequence)
			n := len(deferSeqs)
			mu.Unlock()
			deferStarted <- n
			if n == 1 {
				<-deferBlock
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register overlap.defer: %v", err)
	}

	// Tick 1 at +10s starts seq 1
	s.Tick(ctx, clock.Advance(10*time.Second), true)
	<-deferStarted
	// Tick 2 at +20s defers seq 2 (buffer=1)
	s.Tick(ctx, clock.Advance(10*time.Second), true)
	// Tick 3 at +30s overflows defer buffer -> skipped!
	s.Tick(ctx, clock.Advance(10*time.Second), true)

	// Unblock seq 1 -> seq 2 must automatically run next!
	close(deferBlock)
	<-deferStarted
	time.Sleep(15 * time.Millisecond)

	deferInfo, _ := s.Inspect("overlap.defer")
	if deferInfo.CompletedCount != 2 || deferInfo.DeferredOverlapCount != 1 || deferInfo.SkippedOverlapCount != 1 {
		t.Fatalf("overlap.defer info = %+v, want Completed=2 Deferred=1 SkippedOverlap=1", deferInfo)
	}
	_ = s.Remove("overlap.defer")

	// 2. OverlapCoalesce: multiple overlapping occurrences coalesce into 1 run with CoalescedCount=3
	coalBlock := make(chan struct{})
	coalStarted := make(chan scheduler.ExecutionContext, 4)
	_, err = s.Register(scheduler.Definition{
		ID:            "overlap.coalesce",
		Interval:      10 * time.Second,
		OverlapPolicy: scheduler.OverlapCoalesce,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			coalStarted <- exec
			if exec.Sequence == 1 {
				<-coalBlock
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register overlap.coalesce: %v", err)
	}

	s.Tick(ctx, clock.Advance(10*time.Second), true)
	<-coalStarted // seq 1 running
	// 3 overlapping ticks arrive while seq 1 is blocked
	s.Tick(ctx, clock.Advance(10*time.Second), true)
	s.Tick(ctx, clock.Advance(10*time.Second), true)
	s.Tick(ctx, clock.Advance(10*time.Second), true)

	close(coalBlock)
	secondExec := <-coalStarted
	if secondExec.CoalescedCount != 3 {
		t.Fatalf("coalesced run CoalescedCount = %d, want 3", secondExec.CoalescedCount)
	}
	time.Sleep(10 * time.Millisecond)
	_ = s.Remove("overlap.coalesce")

	// 3. OverlapReplace: cooperative cancellation!
	// Verify that requesting cancellation does NOT launch replacement until the first handler actually exits.
	rep1CancelObserved := make(chan struct{})
	rep1AllowExit := make(chan struct{})
	repEvents := make(chan string, 8)
	var activeConcurrent atomic.Int32
	var maxConcurrentObserved atomic.Int32

	_, err = s.Register(scheduler.Definition{
		ID:            "overlap.replace",
		Interval:      10 * time.Second,
		OverlapPolicy: scheduler.OverlapReplace,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			cur := activeConcurrent.Add(1)
			for {
				prev := maxConcurrentObserved.Load()
				if cur <= prev || maxConcurrentObserved.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer activeConcurrent.Add(-1)

			if exec.Sequence == 1 {
				repEvents <- "seq1_started"
				<-ctx.Done()
				close(rep1CancelObserved)
				// Simulate slow cleanup after cancellation before exiting
				<-rep1AllowExit
				repEvents <- "seq1_exited"
				return ctx.Err()
			}
			repEvents <- "replacement_started"
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register overlap.replace: %v", err)
	}

	s.Tick(ctx, clock.Advance(10*time.Second), true)
	if ev := <-repEvents; ev != "seq1_started" {
		t.Fatalf("got %q, want seq1_started", ev)
	}

	// Trigger overlapping tick -> cancels seq 1, queues seq 2 as replacement
	s.Tick(ctx, clock.Advance(10*time.Second), true)
	<-rep1CancelObserved

	// While seq 1 has NOT yet exited, replacement MUST NOT have started!
	time.Sleep(20 * time.Millisecond)
	select {
	case unexpected := <-repEvents:
		t.Fatalf("replacement started prematurely before previous handler exited: %q", unexpected)
	default:
	}

	// Now allow seq 1 to finish cleanup -> replacement starts immediately after seq 1 exits
	close(rep1AllowExit)
	ev1 := <-repEvents
	ev2 := <-repEvents
	if ev1 != "seq1_exited" || ev2 != "replacement_started" {
		t.Fatalf("events = [%q, %q], want [seq1_exited, replacement_started]", ev1, ev2)
	}
	if maxConcurrentObserved.Load() > 1 {
		t.Fatalf("OverlapReplace ran handlers concurrently (maxConcurrent=%d)", maxConcurrentObserved.Load())
	}
}

func TestMisfirePoliciesSkipCoalesceAndBoundedCatchUp(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	s, err := scheduler.New(scheduler.Options{Clock: clock})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	var coalescedExecs []scheduler.ExecutionContext
	var catchUpNominals []time.Time
	var mu sync.Mutex

	// 1. MisfireCoalesce
	_, err = s.Register(scheduler.Definition{
		ID:            "misfire.coalesce",
		Interval:      1 * time.Minute,
		MisfirePolicy: scheduler.MisfireCoalesce,
		MaxCatchUpAge: 10 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			coalescedExecs = append(coalescedExecs, exec)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register misfire.coalesce: %v", err)
	}

	// 2. MisfireCatchUp bounded by MaxCatchUpCount=3 and MaxCatchUpAge=10m
	_, err = s.Register(scheduler.Definition{
		ID:              "misfire.catchup",
		Interval:        1 * time.Minute,
		MisfirePolicy:   scheduler.MisfireCatchUp,
		MaxCatchUpCount: 3,
		MaxCatchUpAge:   10 * time.Minute,
		OverlapPolicy:   scheduler.OverlapAllow,
		MaxConcurrent:   8,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			catchUpNominals = append(catchUpNominals, exec.NominalTime)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register misfire.catchup: %v", err)
	}

	// Jump clock forward by 6 minutes (slots at +1m, +2m, +3m, +4m, +5m, +6m are all due = 6 slots)
	s.Tick(ctx, clock.Advance(6*time.Minute), false)

	mu.Lock()
	defer mu.Unlock()
	if len(coalescedExecs) != 1 || coalescedExecs[0].CoalescedCount != 6 || coalescedExecs[0].TriggerSource != scheduler.TriggerRecoveryCoalesced {
		t.Fatalf("misfire.coalesce execs = %+v, want 1 coalesced run with CoalescedCount=6", coalescedExecs)
	}

	// For misfire.catchup, 6 slots were due, MaxCatchUpCount=3 -> oldest 3 skipped, newest 3 (+4m, +5m, +6m) replayed in order!
	if len(catchUpNominals) != 3 {
		t.Fatalf("misfire.catchup runs = %d, want 3", len(catchUpNominals))
	}
	if !catchUpNominals[0].Equal(start.Add(4*time.Minute)) ||
		!catchUpNominals[1].Equal(start.Add(5*time.Minute)) ||
		!catchUpNominals[2].Equal(start.Add(6*time.Minute)) {
		t.Fatalf("misfire.catchup nominals = %v, want [+4m, +5m, +6m]", catchUpNominals)
	}
	cuInfo, _ := s.Inspect("misfire.catchup")
	if cuInfo.SkippedMisfireCount != 3 || cuInfo.CatchUpCount != 3 {
		t.Fatalf("misfire.catchup counts: skipped=%d catchup=%d, want 3, 3", cuInfo.SkippedMisfireCount, cuInfo.CatchUpCount)
	}
}

func TestDurablePersistenceRestartRecoveryUncertainExecutionsAndTornTail(t *testing.T) {
	ctx := context.Background()
	storageDir := filepath.Join(t.TempDir(), "sched-durable")
	start := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	s1, err := scheduler.New(scheduler.Options{
		Clock:      clock,
		StorageDir: storageDir,
	})
	if err != nil {
		t.Fatalf("New s1: %v", err)
	}

	// Verify advisory lock prevents opening a second scheduler on the same directory concurrently
	if _, err := scheduler.New(scheduler.Options{StorageDir: storageDir}); !errors.Is(err, scheduler.ErrStorageLocked) {
		t.Fatalf("expected ErrStorageLocked for concurrent durable instance, got %v", err)
	}

	var runs atomic.Int32
	if err := s1.RegisterHandler("billing.rollup", func(ctx context.Context, exec scheduler.ExecutionContext) error {
		runs.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}

	_, err = s1.Register(scheduler.Definition{
		ID:       "sched.rollup",
		Name:     "Hourly Billing Rollup",
		TaskName: "billing.rollup",
		Kind:     scheduler.KindCron,
		CronExpr: "0 * * * *",
		Args: map[string]string{
			"region":     "us-east",
			"api_secret": "do-not-leak-in-inspect",
		},
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Verify sensitive Args are redacted in Inspect()
	inspected, _ := s1.Inspect("sched.rollup")
	if inspected.Definition.Args["api_secret"] != "[REDACTED]" || inspected.Definition.Args["region"] != "us-east" {
		t.Fatalf("Inspect Args redaction failed: %+v", inspected.Definition.Args)
	}

	// Run 1 occurrence at 13:00
	s1.Tick(ctx, clock.Advance(1*time.Hour), false)
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}

	// Simulate an in-flight execution interrupted by process crash + torn WAL tail write
	// First, shut down s1 cleanly so we can append a simulated in-flight record + torn tail to WAL
	if err := s1.Shutdown(ctx); err != nil {
		t.Fatalf("s1 Shutdown: %v", err)
	}

	// Re-open with FaultInjector to write an attempt_start and then a torn tail
	faults := &scheduler.StorageFaultInjector{}
	sCrash, err := scheduler.New(scheduler.Options{
		Clock:         clock,
		StorageDir:    storageDir,
		FaultInjector: faults,
	})
	if err != nil {
		t.Fatalf("New sCrash: %v", err)
	}

	// Before registering handler, persisted schedule is loaded; if ticked without handler, it marks StatusUnregisteredHandler
	sCrash.Tick(ctx, clock.Advance(1*time.Hour), false) // 14:00 without handler registered!
	unregInfo, _ := sCrash.Inspect("sched.rollup")
	if unregInfo.Status != scheduler.StatusUnregisteredHandler || unregInfo.UnregisteredHandlerHits != 1 {
		t.Fatalf("expected StatusUnregisteredHandler and hits=1, got status=%q hits=%d", unregInfo.Status, unregInfo.UnregisteredHandlerHits)
	}

	// Now register handler -> schedule becomes active again
	_ = sCrash.RegisterHandler("billing.rollup", func(ctx context.Context, exec scheduler.ExecutionContext) error {
		return nil
	})
	activeInfo, _ := sCrash.Inspect("sched.rollup")
	if activeInfo.Status != scheduler.StatusActive {
		t.Fatalf("expected schedule to return to StatusActive after RegisterHandler, got %q", activeInfo.Status)
	}
	_ = sCrash.Shutdown(ctx)

	// Append a torn trailing line to scheduler.wal to simulate mid-write power loss
	walPath := filepath.Join(storageDir, "scheduler.wal")
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	_, _ = f.WriteString("v1|deadbeef|eyJtruncated_crash_line")
	_ = f.Close()

	// Strict mode must reject the torn tail
	if _, err := scheduler.New(scheduler.Options{
		Clock:        clock,
		StorageDir:   storageDir,
		RecoveryMode: scheduler.RecoveryStrict,
	}); !errors.Is(err, scheduler.ErrCorruptState) {
		t.Fatalf("expected RecoveryStrict to return ErrCorruptState on torn tail, got %v", err)
	}

	// Default RecoveryTolerateTruncatedTail repairs the torn tail and recovers state
	sRecovered, err := scheduler.New(scheduler.Options{
		Clock:      clock,
		StorageDir: storageDir,
	})
	if err != nil {
		t.Fatalf("RecoveryTolerateTruncatedTail failed: %v", err)
	}
	defer func() { _ = sRecovered.Shutdown(ctx) }()

	rep := sRecovered.RecoveryReport()
	if !rep.CorruptTailRepaired || rep.RestoredSchedules != 1 {
		t.Fatalf("RecoveryReport = %+v, want CorruptTailRepaired=true RestoredSchedules=1", rep)
	}

	// Compact durable state into snapshot and verify inspection
	if err := sRecovered.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	dirRep, err := scheduler.InspectPersistedDirectory(storageDir)
	if err != nil || !dirRep.SnapshotLoaded || dirRep.RestoredSchedules != 1 {
		t.Fatalf("InspectPersistedDirectory = %+v, err=%v", dirRep, err)
	}
}

func TestShutdownDrainExpirationAndUncertainExecutionMarking(t *testing.T) {
	ctx := context.Background()
	storageDir := filepath.Join(t.TempDir(), "sched-uncertain")
	s, err := scheduler.New(scheduler.Options{
		StorageDir: storageDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	started := make(chan struct{})
	releaseStuck := make(chan struct{})
	_, err = s.Register(scheduler.Definition{
		ID:       "stuck.task",
		Interval: 50 * time.Millisecond,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			close(started)
			// Intentionally ignore ctx.Done() until releaseStuck is closed
			<-releaseStuck
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Trigger asynchronously
	s.Tick(ctx, time.Now().UTC().Add(time.Minute), true)
	<-started

	// Call Shutdown with a short 25ms drain deadline while handler refuses to exit
	shutCtx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	shutErr := s.Shutdown(shutCtx)
	if !errors.Is(shutErr, scheduler.ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout, got %v", shutErr)
	}
	var drainErr *scheduler.ShutdownDrainError
	if !errors.As(shutErr, &drainErr) || drainErr.ActiveCount != 1 {
		t.Fatalf("expected *ShutdownDrainError with ActiveCount=1, got %+v", shutErr)
	}

	info, _ := s.Inspect("stuck.task")
	if info.UncertainCount != 1 || info.LastOutcome != scheduler.AttemptUncertain {
		t.Fatalf("expected UncertainCount=1 and AttemptUncertain, got %+v", info)
	}

	// Release the stuck goroutine so test exits cleanly
	close(releaseStuck)
}

func TestOccurrenceRetriesPanicRecoveryAndDispatcherIndependence(t *testing.T) {
	ctx := context.Background()
	clock := scheduler.NewManualClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))

	var dispatched []scheduler.DispatchEnvelope
	var mu sync.Mutex

	s, err := scheduler.New(scheduler.Options{
		Clock: clock,
		Dispatcher: scheduler.DispatcherFunc(func(ctx context.Context, env scheduler.DispatchEnvelope) error {
			mu.Lock()
			dispatched = append(dispatched, env)
			mu.Unlock()
			return nil
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	// 1. Within-occurrence retries (3 attempts: fail, fail, succeed)
	var attempts atomic.Int32
	_, err = s.Register(scheduler.Definition{
		ID:       "flaky.direct",
		Interval: 1 * time.Minute,
		RetryPolicy: scheduler.RetryPolicy{
			MaxAttempts:    3,
			InitialBackoff: 0, // immediate retry for synchronous test
		},
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			if attempts.Add(1) < 3 {
				return errors.New("transient error")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register flaky.direct: %v", err)
	}

	// 2. Panic recovery preserves scheduler integrity
	_, err = s.Register(scheduler.Definition{
		ID:       "panic.direct",
		Interval: 1 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			panic("simulated nil pointer dereference")
		},
	})
	if err != nil {
		t.Fatalf("Register panic.direct: %v", err)
	}

	// 3. External Dispatcher schedule (no direct handler, uses Dispatcher)
	_, err = s.Register(scheduler.Definition{
		ID:            "queue.dispatched",
		TaskName:      "reports.generate_monthly",
		Interval:      1 * time.Minute,
		ExecutionMode: scheduler.ExecutionModeDispatch,
		Args:          map[string]string{"format": "pdf"},
	})
	if err != nil {
		t.Fatalf("Register queue.dispatched: %v", err)
	}

	s.Tick(ctx, clock.Advance(1*time.Minute), false)

	flakyInfo, _ := s.Inspect("flaky.direct")
	if flakyInfo.CompletedCount != 1 || flakyInfo.RetryAttemptsCount != 2 {
		t.Fatalf("flaky.direct info = %+v, want Completed=1 Retries=2", flakyInfo)
	}

	panicInfo, _ := s.Inspect("panic.direct")
	if panicInfo.PanickedCount != 1 || panicInfo.FailedCount != 1 || !strings.Contains(panicInfo.LastError, "simulated nil pointer dereference") {
		t.Fatalf("panic.direct info = %+v", panicInfo)
	}

	mu.Lock()
	if len(dispatched) != 1 || dispatched[0].TaskName != "reports.generate_monthly" || dispatched[0].IdempotencyKey != "sched:queue.dispatched:seq:1" {
		t.Fatalf("dispatched = %+v", dispatched)
	}
	mu.Unlock()
}

func TestConcurrentMutationsLifecycleAndNoGoroutineLeaks(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	ctx := context.Background()

	s, err := scheduler.New(scheduler.Options{
		TickResolution:      5 * time.Millisecond,
		MaxActiveExecutions: 8,
		MaxPendingTotal:     32,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Idempotent second Start
	if err := s.Start(ctx); err != nil {
		t.Fatalf("idempotent Start: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := "concurrent-" + string(rune('a'+workerID))
			_, err := s.Register(scheduler.Definition{
				ID:       id,
				Interval: 10 * time.Millisecond,
				Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
					return nil
				},
			})
			if err != nil {
				return
			}
			_, _ = s.Trigger(ctx, id)
			_ = s.Pause(id)
			_, _, _ = s.NextRun(id)
			_, _ = s.Preview(id, time.Time{}, 3)
			_ = s.Resume(id)
			_, _ = s.Update(scheduler.Definition{
				ID:       id,
				Interval: 15 * time.Millisecond,
				Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
					return nil
				},
			})
			_ = s.List()
			_ = s.Metrics()
			_ = s.Remove(id)
		}()
	}
	wg.Wait()

	shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// Idempotent second Shutdown
	if err := s.Shutdown(shutCtx); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}

	// Wait briefly for runtime scheduler to settle and verify no goroutines leaked
	time.Sleep(25 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+2 {
		t.Fatalf("goroutine leak detected: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

type mockLeaseCoordinator struct {
	mu     sync.Mutex
	owners map[string]scheduler.LeaseToken
	seq    uint64
}

func (m *mockLeaseCoordinator) Acquire(_ context.Context, scheduleID, _ string, ttl time.Duration) (scheduler.LeaseToken, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.owners == nil {
		m.owners = make(map[string]scheduler.LeaseToken)
	}
	if _, busy := m.owners[scheduleID]; busy {
		return scheduler.LeaseToken{}, false, nil
	}
	m.seq++
	tok := scheduler.LeaseToken{
		OwnerID:    "node-1",
		ScheduleID: scheduleID,
		FenceToken: m.seq,
		ExpiresAt:  time.Now().UTC().Add(ttl),
	}
	m.owners[scheduleID] = tok
	return tok, true, nil
}

func (m *mockLeaseCoordinator) Renew(_ context.Context, tok scheduler.LeaseToken, ttl time.Duration) (scheduler.LeaseToken, error) {
	tok.ExpiresAt = time.Now().UTC().Add(ttl)
	return tok, nil
}

func (m *mockLeaseCoordinator) Release(_ context.Context, tok scheduler.LeaseToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.owners, tok.ScheduleID)
	return nil
}

func TestDistributedLeaseCoordinatorExtension(t *testing.T) {
	ctx := context.Background()
	coord := &mockLeaseCoordinator{
		owners: map[string]scheduler.LeaseToken{
			"held-by-peer": {ScheduleID: "held-by-peer", OwnerID: "node-2", FenceToken: 1},
		},
	}
	s, err := scheduler.New(scheduler.Options{
		LeaseCoordinator: coord,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	var ran atomic.Int32
	_, _ = s.Register(scheduler.Definition{
		ID:       "held-by-peer",
		Interval: 10 * time.Millisecond,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			ran.Add(1)
			return nil
		},
	})

	// While lease is held by peer node-2, local scheduler must skip execution and increment LeaseRejections
	s.Tick(ctx, time.Now().UTC().Add(time.Second), false)
	if ran.Load() != 0 || s.Metrics().TotalLeaseRejections != 1 {
		t.Fatalf("expected 0 runs and 1 lease rejection, got runs=%d rejections=%d", ran.Load(), s.Metrics().TotalLeaseRejections)
	}

	// Release peer lease -> next tick acquires lease and runs
	_ = coord.Release(ctx, scheduler.LeaseToken{ScheduleID: "held-by-peer"})
	s.Tick(ctx, time.Now().UTC().Add(2*time.Second), false)
	if ran.Load() != 1 {
		t.Fatalf("expected 1 run after lease release, got %d", ran.Load())
	}
}

func TestCrashInterruptedExecutionRecoveryCapacityLimitsAndManualTriggers(t *testing.T) {
	ctx := context.Background()
	storageDir := filepath.Join(t.TempDir(), "crash-inflight")
	start := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	// 1. Simulate a process crash (SIGKILL) while a durable handler is mid-execution:
	// We copy the WAL file while the handler is blocked inside its execution attempt!
	s1, err := scheduler.New(scheduler.Options{
		Clock:      clock,
		StorageDir: storageDir,
	})
	if err != nil {
		t.Fatalf("New s1: %v", err)
	}
	inFlightCh := make(chan struct{})
	unblockCh := make(chan struct{})
	_, err = s1.Register(scheduler.Definition{
		ID:       "critical.settlement",
		TaskName: "settlement.run",
		Interval: 5 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			close(inFlightCh)
			<-unblockCh
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register critical.settlement: %v", err)
	}

	s1.Tick(ctx, clock.Advance(5*time.Minute), true)
	<-inFlightCh

	// Copy the WAL file while attempt_start is on disk and attempt_finish has NOT been written
	crashCopyDir := filepath.Join(t.TempDir(), "crash-copy")
	if err := os.MkdirAll(crashCopyDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	rawWAL, err := os.ReadFile(filepath.Join(storageDir, "scheduler.wal"))
	if err != nil {
		t.Fatalf("ReadFile wal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(crashCopyDir, "scheduler.wal"), rawWAL, 0o600); err != nil {
		t.Fatalf("WriteFile crash wal: %v", err)
	}

	close(unblockCh)
	_ = s1.Shutdown(ctx)

	// Open a new Scheduler on crashCopyDir -> must detect the interrupted attempt and mark it OccurrenceUncertain!
	sRecovered, err := scheduler.New(scheduler.Options{
		Clock:      clock,
		StorageDir: crashCopyDir,
	})
	if err != nil {
		t.Fatalf("New sRecovered: %v", err)
	}
	rep := sRecovered.RecoveryReport()
	if rep.UncertainExecutions != 1 || len(rep.UncertainScheduleIDs) != 1 || rep.UncertainScheduleIDs[0] != "critical.settlement" {
		t.Fatalf("RecoveryReport = %+v, want UncertainExecutions=1 for critical.settlement", rep)
	}
	infoRec, _ := sRecovered.Inspect("critical.settlement")
	if infoRec.UncertainCount != 1 || infoRec.LastOutcome != scheduler.AttemptUncertain {
		t.Fatalf("recovered schedule info = %+v, want UncertainCount=1 and AttemptUncertain", infoRec)
	}
	_ = sRecovered.Shutdown(ctx)

	// 2. Global capacity saturation (MaxActiveExecutions=1, MaxPendingTotal=1, AdmissionReject vs AdmissionQueue)
	sCap, err := scheduler.New(scheduler.Options{
		Clock:                 clock,
		MaxActiveExecutions:   1,
		MaxPendingTotal:       1,
		MaxSchedules:          2,
		MaxHistoryPerSchedule: 3,
		AdmissionPolicy:       scheduler.AdmissionReject,
	})
	if err != nil {
		t.Fatalf("New sCap: %v", err)
	}
	defer func() { _ = sCap.Shutdown(ctx) }()

	capStarted := make(chan struct{})
	capBlock := make(chan struct{})
	_, _ = sCap.Register(scheduler.Definition{
		ID:       "cap-1",
		Interval: 1 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			close(capStarted)
			<-capBlock
			return nil
		},
	})
	_, _ = sCap.Register(scheduler.Definition{
		ID:       "cap-2",
		Interval: 1 * time.Minute,
		Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
			return nil
		},
	})
	// 3rd schedule exceeds MaxSchedules=2
	if _, err := sCap.Register(scheduler.Definition{
		ID:       "cap-3",
		Interval: 1 * time.Minute,
		Handler:  func(ctx context.Context, exec scheduler.ExecutionContext) error { return nil },
	}); !errors.Is(err, scheduler.ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded when exceeding MaxSchedules=2, got %v", err)
	}

	// Tick launches cap-1 (occupying the 1 active slot) and rejects cap-2 under AdmissionReject
	sCap.Tick(ctx, clock.Advance(1*time.Minute), true)
	<-capStarted
	cap2Info, _ := sCap.Inspect("cap-2")
	if cap2Info.RejectedCapacityCount != 1 {
		t.Fatalf("expected cap-2 RejectedCapacityCount=1, got %+v", cap2Info)
	}
	close(capBlock)
	time.Sleep(15 * time.Millisecond)

	// 3. Manual Trigger options (paused behavior, out-of-band vs ResetRecurrence)
	_ = sCap.Pause("cap-2")
	if _, err := sCap.Trigger(ctx, "cap-2", scheduler.WithAllowWhenPaused(false)); !errors.Is(err, scheduler.ErrSchedulePaused) {
		t.Fatalf("expected ErrSchedulePaused with WithAllowWhenPaused(false), got %v", err)
	}
	// Default manual trigger runs even when paused
	occManual, err := sCap.Trigger(ctx, "cap-2")
	if err != nil || occManual.TriggerSource != scheduler.TriggerManual {
		t.Fatalf("Trigger while paused: occ=%+v, err=%v", occManual, err)
	}

	// 4. Unsupported future state version must fail with ErrUnsupportedStateVersion
	badVerDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badVerDir, "scheduler.wal"), []byte("v99|00000000|e30=\n"), 0o600)
	if _, err := scheduler.New(scheduler.Options{StorageDir: badVerDir}); !errors.Is(err, scheduler.ErrUnsupportedStateVersion) {
		t.Fatalf("expected ErrUnsupportedStateVersion, got %v", err)
	}
}

type slotAwareLeaseCoordinator struct {
	mu      sync.Mutex
	active  map[string]scheduler.LeaseToken
	claimed map[string]bool
	seq     uint64
}

func (c *slotAwareLeaseCoordinator) Acquire(_ context.Context, scheduleID, occurrenceID string, ttl time.Duration) (scheduler.LeaseToken, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		c.active = make(map[string]scheduler.LeaseToken)
		c.claimed = make(map[string]bool)
	}
	slotKey := scheduleID + "::" + occurrenceID
	if c.claimed[slotKey] {
		return scheduler.LeaseToken{}, false, nil
	}
	if _, busy := c.active[scheduleID]; busy {
		return scheduler.LeaseToken{}, false, nil
	}
	c.seq++
	tok := scheduler.LeaseToken{
		OwnerID:    "cluster",
		ScheduleID: scheduleID,
		FenceToken: c.seq,
		ExpiresAt:  time.Now().UTC().Add(ttl),
	}
	c.active[scheduleID] = tok
	c.claimed[slotKey] = true
	return tok, true, nil
}

func (c *slotAwareLeaseCoordinator) Renew(_ context.Context, tok scheduler.LeaseToken, ttl time.Duration) (scheduler.LeaseToken, error) {
	tok.ExpiresAt = time.Now().UTC().Add(ttl)
	return tok, nil
}

func (c *slotAwareLeaseCoordinator) Release(_ context.Context, tok scheduler.LeaseToken) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, tok.ScheduleID)
	return nil
}

func TestOnOneServerSingletonScheduleWithClusterLeaseCoordinator(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	sharedCoord := &slotAwareLeaseCoordinator{}

	var singletonRuns atomic.Int32
	var localNodeRuns atomic.Int32

	nodes := make([]*scheduler.Scheduler, 3)
	clocks := make([]*scheduler.ManualClock, 3)
	for i := 0; i < 3; i++ {
		clocks[i] = scheduler.NewManualClock(start)
		s, err := scheduler.New(scheduler.Options{Clock: clocks[i]})
		if err != nil {
			t.Fatalf("New node %d: %v", i, err)
		}
		defer func(sc *scheduler.Scheduler) { _ = sc.Shutdown(ctx) }(s)
		s.SetClusterLeaseCoordinator(sharedCoord)

		// 1. Register singleton task (OnOneServer) on all 3 nodes
		err = s.RegisterTask((scheduler.ScheduledTask{
			ID:       "cluster.digest",
			Name:     "Cluster Digest",
			Interval: 1 * time.Minute,
			Fn: func(ctx context.Context) error {
				singletonRuns.Add(1)
				return nil
			},
		}).WithOnOneServer(30 * time.Second))
		if err != nil {
			t.Fatalf("RegisterTask singleton on node %d: %v", i, err)
		}

		// 2. Register per-node local task (OnOneServer = false) on all 3 nodes
		err = s.RegisterTask(scheduler.ScheduledTask{
			ID:       "local.heartbeat",
			Name:     "Local Heartbeat",
			Interval: 1 * time.Minute,
			Fn: func(ctx context.Context) error {
				localNodeRuns.Add(1)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("RegisterTask local on node %d: %v", i, err)
		}
		nodes[i] = s
	}

	// Tick all 3 nodes at +1m -> singleton runs ONCE across all 3 nodes, local task runs 3 times (once per node)!
	for i := 0; i < 3; i++ {
		nodes[i].Tick(ctx, clocks[i].Advance(1*time.Minute), false)
	}
	if singletonRuns.Load() != 1 {
		t.Fatalf("singletonRuns after tick 1 = %d, want 1", singletonRuns.Load())
	}
	if localNodeRuns.Load() != 3 {
		t.Fatalf("localNodeRuns after tick 1 = %d, want 3", localNodeRuns.Load())
	}

	// Tick all 3 nodes at +2m -> singleton runs ONCE more (total 2), local task runs 3 more times (total 6)!
	for i := 0; i < 3; i++ {
		nodes[i].Tick(ctx, clocks[i].Advance(1*time.Minute), false)
	}
	if singletonRuns.Load() != 2 {
		t.Fatalf("singletonRuns after tick 2 = %d, want 2", singletonRuns.Load())
	}
	if localNodeRuns.Load() != 6 {
		t.Fatalf("localNodeRuns after tick 2 = %d, want 6", localNodeRuns.Load())
	}
}
