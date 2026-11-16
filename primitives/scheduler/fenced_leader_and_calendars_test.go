package scheduler_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestSchedulerVersionV020(t *testing.T) {
	if scheduler.Version != "0.2.0" {
		t.Fatalf("expected scheduler.Version = %q, got %q", "0.2.0", scheduler.Version)
	}
}

func TestMemoryLeaseCoordinatorMonotonicEpochsAndFencedTaskGuard(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 16, 10, 0, 0, 0, time.UTC)
	clk := scheduler.NewManualClock(start)

	leaderA := scheduler.NewMemoryLeaseCoordinator(scheduler.MemoryLeaseOptions{
		OwnerID: "leader-a",
		Clock:   clk,
	})
	leaderB := leaderA.WithOwner("leader-b")
	leaderC := leaderA.WithOwner("leader-c")

	// 1. Leader A acquires epoch 1
	tok1, ok, err := leaderA.Acquire(ctx, "billing-close", "occ-1", 30*time.Second)
	if err != nil || !ok || tok1.FencingToken != 1 || tok1.FenceToken != 1 {
		t.Fatalf("expected token=1 acquired=true, got tok=%+v ok=%v err=%v", tok1, ok, err)
	}

	// Peer Leader B is rejected while lease is active
	if _, okB, errB := leaderB.Acquire(ctx, "billing-close", "occ-1", 30*time.Second); errB != nil || okB {
		t.Fatalf("expected peer acquire rejection while unexpired, got ok=%v err=%v", okB, errB)
	}

	// Renew by Leader A preserves FencingToken=1 and extends expiry
	clk.Advance(20 * time.Second)
	renewed, err := leaderA.Renew(ctx, tok1, 30*time.Second)
	if err != nil || renewed.FencingToken != 1 {
		t.Fatalf("Renew failed: tok=%+v err=%v", renewed, err)
	}

	// 2. Graceful handoff: Leader A releases -> Leader B acquires epoch 2
	if err := leaderA.Release(ctx, renewed); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	tok2, ok, err := leaderB.Acquire(ctx, "billing-close", "occ-2", 30*time.Second)
	if err != nil || !ok || tok2.FencingToken != 2 {
		t.Fatalf("expected token=2 on handoff, got tok=%+v ok=%v err=%v", tok2, ok, err)
	}

	// 3. Lease expiration (simulated GC pause on Leader B) -> Leader C acquires epoch 3
	clk.Advance(31 * time.Second)
	tok3, ok, err := leaderC.Acquire(ctx, "billing-close", "occ-3", 30*time.Second)
	if err != nil || !ok || tok3.FencingToken != 3 {
		t.Fatalf("expected token=3 after TTL expiry, got tok=%+v ok=%v err=%v", tok3, ok, err)
	}

	// Stale Leader B waking from GC pause cannot Renew or Release Leader C's active lease!
	if _, err := leaderB.Renew(ctx, tok2, 30*time.Second); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken on stale Renew, got %v", err)
	}
	if err := leaderB.Release(ctx, tok2); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken on stale Release, got %v", err)
	}

	// 4. Forced preemption -> Leader A force-preempts Leader C and gets epoch 4
	tok4, err := leaderA.ForcePreempt(ctx, "billing-close", "occ-4", 30*time.Second)
	if err != nil || tok4.FencingToken != 4 {
		t.Fatalf("expected token=4 on ForcePreempt, got tok=%+v err=%v", tok4, err)
	}

	// 5. FencedTaskGuard permanently rejects out-of-order / stale fencing tokens
	guard := scheduler.NewFencedTaskGuard()
	if err := guard.ValidateAndAdvance("billing-close", 0); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected zero fencing token to fail with ErrStaleFencingToken, got %v", err)
	}
	if err := guard.ValidateAndAdvance("billing-close", tok1.FencingToken); err != nil {
		t.Fatalf("expected token 1 accepted, got %v", err)
	}
	// Retry under same lease epoch (token == highWaterMark) is permitted
	if err := guard.ValidateAndAdvance("billing-close", tok1.FencingToken); err != nil {
		t.Fatalf("expected idempotent retry with token 1 accepted, got %v", err)
	}
	if err := guard.ValidateAndAdvance("billing-close", tok3.FencingToken); err != nil {
		t.Fatalf("expected token 3 accepted, got %v", err)
	}
	// Delayed packet from superseded Leader B (token 2 < highWaterMark 3) MUST be rejected!
	if err := guard.ValidateAndAdvance("billing-close", tok2.FencingToken); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected stale token 2 < 3 rejected with ErrStaleFencingToken, got %v", err)
	}
	if err := guard.ValidateAndAdvance("billing-close", tok4.FencingToken); err != nil {
		t.Fatalf("expected token 4 accepted, got %v", err)
	}
	if guard.HighWaterMark("billing-close") != 4 {
		t.Fatalf("expected HighWaterMark=4, got %d", guard.HighWaterMark("billing-close"))
	}
}

func TestFileLeaseCoordinatorCrashSafePersistenceAndSchedulerPropagation(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	clk := scheduler.NewManualClock(start)
	leasePath := filepath.Join(t.TempDir(), "cluster.lease.json")

	fcA, err := scheduler.NewFileLeaseCoordinator(scheduler.FileLeaseOptions{
		Path:    leasePath,
		OwnerID: "node-a",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("NewFileLeaseCoordinator A: %v", err)
	}
	fcB, err := scheduler.NewFileLeaseCoordinator(scheduler.FileLeaseOptions{
		Path:    leasePath,
		OwnerID: "node-b",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("NewFileLeaseCoordinator B: %v", err)
	}

	guard := scheduler.NewFencedTaskGuard()
	var seenExecTokens []uint64
	var seenDispatchTokens []uint64
	var zombieDelayedEnv scheduler.DispatchEnvelope

	schedA, err := scheduler.New(scheduler.Options{
		Clock:            clk,
		LeaseCoordinator: fcA,
		LeaseTTL:         20 * time.Second,
		Dispatcher: scheduler.DispatcherFunc(func(_ context.Context, env scheduler.DispatchEnvelope) error {
			// Capture first dispatch as a simulated delayed network packet while also recording token
			if env.FencingToken == 1 {
				zombieDelayedEnv = env
			}
			if err := guard.ValidateAndAdvance(env.ScheduleID, env.FencingToken); err != nil {
				return err
			}
			seenDispatchTokens = append(seenDispatchTokens, env.FencingToken)
			return nil
		}),
	})
	if err != nil {
		t.Fatalf("New schedA: %v", err)
	}
	defer func() { _ = schedA.Shutdown(ctx) }()

	schedB, err := scheduler.New(scheduler.Options{
		Clock:            clk,
		LeaseCoordinator: fcB,
		LeaseTTL:         20 * time.Second,
	})
	if err != nil {
		t.Fatalf("New schedB: %v", err)
	}
	defer func() { _ = schedB.Shutdown(ctx) }()

	_, err = schedA.Register(scheduler.Definition{
		ID:            "fenced-dispatch-job",
		Interval:      10 * time.Second,
		ExecutionMode: scheduler.ExecutionModeDispatch,
	})
	if err != nil {
		t.Fatalf("Register on schedA: %v", err)
	}

	_, err = schedB.Register(scheduler.Definition{
		ID:       "fenced-dispatch-job",
		Interval: 10 * time.Second,
		Handler: guard.WrapHandler(func(_ context.Context, exec scheduler.ExecutionContext) error {
			seenExecTokens = append(seenExecTokens, exec.FencingToken)
			return nil
		}),
	})
	if err != nil {
		t.Fatalf("Register on schedB: %v", err)
	}

	// Tick 1 at +10s: schedA runs and gets FencingToken=1; schedB runs next and gets FencingToken=2
	t1 := clk.Advance(10 * time.Second)
	schedA.Tick(ctx, t1, false)
	schedB.Tick(ctx, t1, false)

	// Verify 0600 file permissions on persisted lease state file
	stInfo, err := os.Stat(leasePath)
	if err != nil {
		t.Fatalf("Stat lease file: %v", err)
	}
	if perm := stInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions on lease file, got %04o", perm)
	}

	// Reopen a brand-new FileLeaseCoordinator after simulated process restart: epoch must continue at 3!
	fcReopened, err := scheduler.NewFileLeaseCoordinator(scheduler.FileLeaseOptions{
		Path:    leasePath,
		OwnerID: "node-c-restarted",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("reopen FileLeaseCoordinator: %v", err)
	}
	tok3, acquired, err := fcReopened.Acquire(ctx, "fenced-dispatch-job", "occ-restart", 20*time.Second)
	if err != nil || !acquired || tok3.FencingToken != 3 {
		t.Fatalf("expected crash-recovered monotonic FencingToken=3, got tok=%+v acquired=%v err=%v", tok3, acquired, err)
	}
	if err := guard.ValidateAndAdvance("fenced-dispatch-job", tok3.FencingToken); err != nil {
		t.Fatalf("guard failed on token 3: %v", err)
	}

	// Now replay the delayed zombie DispatchEnvelope from node-a (FencingToken=1 < HighWaterMark=3): MUST fail!
	if err := guard.ValidateAndAdvance(zombieDelayedEnv.ScheduleID, zombieDelayedEnv.FencingToken); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected zombie dispatch (token=%d) to be permanently rejected with ErrStaleFencingToken, got %v",
			zombieDelayedEnv.FencingToken, err)
	}

	if len(seenDispatchTokens) != 1 || seenDispatchTokens[0] != 1 {
		t.Fatalf("expected DispatchEnvelope FencingToken=[1], got %v", seenDispatchTokens)
	}
	if len(seenExecTokens) != 1 || seenExecTokens[0] != 2 {
		t.Fatalf("expected ExecutionContext FencingToken=[2], got %v", seenExecTokens)
	}
}

func TestHolidayCalendarSkipNextAndPrevBusinessDayInTimezone(t *testing.T) {
	ctx := context.Background()
	nyLoc, err := scheduler.ResolveLocation("America/New_York")
	if err != nil {
		t.Fatalf("ResolveLocation: %v", err)
	}

	// Start on Thursday, July 2, 2026 at 08:00 EDT (July 3 = Friday observed holiday, July 4 = Saturday, July 5 = Sunday)
	startLocal := time.Date(2026, time.July, 2, 8, 0, 0, 0, nyLoc)
	clk := scheduler.NewManualClock(startLocal.UTC())

	s, err := scheduler.New(scheduler.Options{
		Clock:           clk,
		DefaultTimeZone: "America/New_York",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	// 1. HolidaySkip calendar (NYSE-like: weekends + fixed 2026-07-03 + annual July 4 & Dec 25)
	skipCal := scheduler.NewHolidayCalendar(scheduler.HolidaySkip).
		ExcludeWeekends().
		WithFixedDates("2026-07-03").
		WithAnnualHoliday(time.July, 4).
		WithAnnualHoliday(time.December, 25)
	if err := s.RegisterCalendar("nyse-skip", skipCal); err != nil {
		t.Fatalf("RegisterCalendar nyse-skip: %v", err)
	}

	var marketOpens []string
	_, err = s.Register(scheduler.Definition{
		ID:           "market-open",
		CronExpr:     "30 9 * * *",
		TimeZone:     "America/New_York",
		CalendarName: "nyse-skip",
		Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
			marketOpens = append(marketOpens, exec.NominalTime.In(nyLoc).Format("2006-01-02 15:04 MST"))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register market-open: %v", err)
	}

	previewSkip, err := s.Preview("market-open", startLocal.UTC(), 3)
	if err != nil || len(previewSkip) != 3 {
		t.Fatalf("Preview market-open failed: %v %v", previewSkip, err)
	}
	// Expected: Thu Jul 2, Mon Jul 6 (skipping Fri Jul 3 fixed holiday + Sat Jul 4 + Sun Jul 5!), Tue Jul 7
	wantSkip := []string{
		"2026-07-02 09:30 EDT",
		"2026-07-06 09:30 EDT",
		"2026-07-07 09:30 EDT",
	}
	for i, w := range wantSkip {
		if got := previewSkip[i].In(nyLoc).Format("2006-01-02 15:04 MST"); got != w {
			t.Fatalf("HolidaySkip preview[%d] = %q, want %q", i, got, w)
		}
	}

	// Step day-by-day across the 4-day holiday weekend and confirm exact execution dates
	for d := 0; d < 6; d++ {
		s.Tick(ctx, clk.Advance(24*time.Hour), false)
	}
	if len(marketOpens) != 3 || marketOpens[0] != wantSkip[0] || marketOpens[1] != wantSkip[1] || marketOpens[2] != wantSkip[2] {
		t.Fatalf("HolidaySkip executions = %v, want %v", marketOpens, wantSkip)
	}

	// 2. HolidayNextBusinessDay: 1st-of-month payroll ("0 9 1 * *")
	// August 1, 2026 is Saturday -> must shift forward cleanly to Monday, August 3, 2026 at 09:00 EDT!
	nextBizCal := scheduler.NewHolidayCalendar(scheduler.HolidayNextBusinessDay).
		ExcludeWeekends().
		WithAnnualHoliday(time.January, 1)
	if err := s.RegisterCalendar("payroll-next-biz", nextBizCal); err != nil {
		t.Fatalf("RegisterCalendar payroll-next-biz: %v", err)
	}
	_, err = s.Register(scheduler.Definition{
		ID:           "monthly-payroll",
		CronExpr:     "0 9 1 * *",
		TimeZone:     "America/New_York",
		CalendarName: "payroll-next-biz",
		Handler:      func(context.Context, scheduler.ExecutionContext) error { return nil },
	})
	if err != nil {
		t.Fatalf("Register monthly-payroll: %v", err)
	}
	nextPayroll, ok, err := s.NextRun("monthly-payroll")
	if err != nil || !ok {
		t.Fatalf("NextRun monthly-payroll: ok=%v err=%v", ok, err)
	}
	if got := nextPayroll.In(nyLoc).Format("2006-01-02 15:04 MST"); got != "2026-08-03 09:00 EDT" {
		t.Fatalf("HolidayNextBusinessDay NextRun = %q, want %q", got, "2026-08-03 09:00 EDT")
	}

	// 3. HolidayPrevBusinessDay: end-of-month settlement ("0 17 L * *")
	// In May 2026, May 31 is Sunday -> must shift backward to Friday, May 29, 2026 at 17:00 EDT!
	prevBizCal := scheduler.NewHolidayCalendar(scheduler.HolidayPrevBusinessDay).ExcludeWeekends()
	if err := s.RegisterCalendar("eom-prev-biz", prevBizCal); err != nil {
		t.Fatalf("RegisterCalendar eom-prev-biz: %v", err)
	}
	mayStart := time.Date(2026, time.May, 1, 10, 0, 0, 0, nyLoc)
	mayClk := scheduler.NewManualClock(mayStart.UTC())
	sPrev, _ := scheduler.New(scheduler.Options{Clock: mayClk, DefaultTimeZone: "America/New_York"})
	defer func() { _ = sPrev.Shutdown(ctx) }()
	_ = sPrev.RegisterCalendar("eom-prev-biz", prevBizCal)

	var settlements []string
	_, err = sPrev.Register(scheduler.Definition{
		ID:           "eom-settlement",
		CronExpr:     "0 17 L * *",
		TimeZone:     "America/New_York",
		CalendarName: "eom-prev-biz",
		Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
			settlements = append(settlements, exec.NominalTime.In(nyLoc).Format("2006-01-02 15:04 MST"))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register eom-settlement: %v", err)
	}

	nextEOM, ok, _ := sPrev.NextRun("eom-settlement")
	if !ok || nextEOM.In(nyLoc).Format("2006-01-02 15:04 MST") != "2026-05-29 17:00 EDT" {
		t.Fatalf("HolidayPrevBusinessDay NextRun = %v, want 2026-05-29 17:00 EDT", nextEOM.In(nyLoc))
	}

	// Advance to May 29 17:00 EDT -> fires ONCE, and NextRun advances cleanly to June 30, 2026 17:00 EDT!
	may29 := time.Date(2026, time.May, 29, 17, 0, 0, 0, nyLoc).UTC()
	sPrev.Tick(ctx, mayClk.Advance(may29.Sub(mayClk.Now())), false)
	// Advance across May 31 Sunday to ensure zero duplicate firing
	sPrev.Tick(ctx, mayClk.Advance(48*time.Hour), false)

	if len(settlements) != 1 || settlements[0] != "2026-05-29 17:00 EDT" {
		t.Fatalf("expected single settlement on 2026-05-29 17:00 EDT, got %v", settlements)
	}
	juneNext, ok, _ := sPrev.NextRun("eom-settlement")
	if !ok || juneNext.In(nyLoc).Format("2006-01-02 15:04 MST") != "2026-06-30 17:00 EDT" {
		t.Fatalf("expected June NextRun = 2026-06-30 17:00 EDT, got %v", juneNext.In(nyLoc))
	}
}

func TestDependentScheduleDAGTriggerChainsLineageAndCycleDetection(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.November, 16, 0, 0, 0, 0, time.UTC)
	clk := scheduler.NewManualClock(start)

	s, err := scheduler.New(scheduler.Options{Clock: clk})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	var mu sync.Mutex
	var execOrder []string
	recordedCtx := make(map[string]scheduler.ExecutionContext)
	failExtract := true

	_, err = s.Register(scheduler.Definition{
		ID:       "step-1-extract",
		Interval: 10 * time.Second,
		Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			defer mu.Unlock()
			if failExtract {
				return errors.New("upstream source unavailable")
			}
			execOrder = append(execOrder, exec.ScheduleID)
			recordedCtx[exec.ScheduleID] = exec
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register step-1-extract: %v", err)
	}

	// Declarative TriggerAfterSuccessOf (pure dependency schedule with no Interval/Cron needed)
	_, err = s.Register(scheduler.Definition{
		ID:                    "step-2-transform",
		TriggerAfterSuccessOf: []string{"step-1-extract"},
		Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			execOrder = append(execOrder, exec.ScheduleID)
			recordedCtx[exec.ScheduleID] = exec
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register step-2-transform: %v", err)
	}

	_, err = s.Register(scheduler.Definition{
		ID:       "step-3-load",
		Interval: 24 * time.Hour,
		Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
			mu.Lock()
			execOrder = append(execOrder, exec.ScheduleID)
			recordedCtx[exec.ScheduleID] = exec
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register step-3-load: %v", err)
	}

	// Dynamic edge registration: step-2-transform -> step-3-load
	if err := s.RegisterDependency("step-2-transform", "step-3-load"); err != nil {
		t.Fatalf("RegisterDependency: %v", err)
	}

	// Cycle detection checks:
	// 1. Self-dependency
	if err := s.RegisterDependency("step-1-extract", "step-1-extract"); !errors.Is(err, scheduler.ErrScheduleDependencyCycle) {
		t.Fatalf("expected ErrScheduleDependencyCycle on self-edge, got %v", err)
	}
	// 2. 3-hop cycle: step-3-load -> step-1-extract (since step-1 -> step-2 -> step-3 already exists!)
	if err := s.RegisterDependency("step-3-load", "step-1-extract"); !errors.Is(err, scheduler.ErrScheduleDependencyCycle) {
		t.Fatalf("expected ErrScheduleDependencyCycle on 3-hop cycle, got %v", err)
	}
	// 3. Declarative cycle on Register
	_, err = s.Register(scheduler.Definition{
		ID:                    "cyclic-node",
		TriggerAfterSuccessOf: []string{"step-3-load"},
		OnSuccessTrigger:      []string{"step-1-extract"},
		Handler:               func(context.Context, scheduler.ExecutionContext) error { return nil },
	})
	if !errors.Is(err, scheduler.ErrScheduleDependencyCycle) {
		t.Fatalf("expected ErrScheduleDependencyCycle on declarative cycle, got %v", err)
	}

	// Tick 1 (+10s): step-1-extract FAILS -> dependent children MUST NOT fire!
	s.Tick(ctx, clk.Advance(10*time.Second), false)
	if len(execOrder) != 0 {
		t.Fatalf("expected 0 child executions when parent fails, got %v", execOrder)
	}

	// Tick 2 (+20s): step-1-extract SUCCEEDS -> automatically fires step-2-transform -> step-3-load!
	mu.Lock()
	failExtract = false
	mu.Unlock()
	s.Tick(ctx, clk.Advance(10*time.Second), false)

	wantOrder := []string{"step-1-extract", "step-2-transform", "step-3-load"}
	if len(execOrder) != 3 || execOrder[0] != wantOrder[0] || execOrder[1] != wantOrder[1] || execOrder[2] != wantOrder[2] {
		t.Fatalf("expected DAG chain order %v, got %v", wantOrder, execOrder)
	}

	ec1 := recordedCtx["step-1-extract"]
	ec2 := recordedCtx["step-2-transform"]
	ec3 := recordedCtx["step-3-load"]

	if ec2.TriggerSource != scheduler.TriggerDependencyChain || ec3.TriggerSource != scheduler.TriggerDependencyChain {
		t.Fatalf("expected TriggerDependencyChain on children, got %q and %q", ec2.TriggerSource, ec3.TriggerSource)
	}
	if ec2.ParentScheduleID != "step-1-extract" || ec2.ParentIdempotencyKey != ec1.IdempotencyKey {
		t.Fatalf("step-2 lineage mismatch: parent=%q parentKey=%q wantKey=%q",
			ec2.ParentScheduleID, ec2.ParentIdempotencyKey, ec1.IdempotencyKey)
	}
	if ec3.ParentScheduleID != "step-2-transform" || ec3.ParentIdempotencyKey != ec2.IdempotencyKey {
		t.Fatalf("step-3 lineage mismatch: parent=%q parentKey=%q wantKey=%q",
			ec3.ParentScheduleID, ec3.ParentIdempotencyKey, ec2.IdempotencyKey)
	}
	if !strings.HasPrefix(ec3.IdempotencyKey, ec1.IdempotencyKey+"->") {
		t.Fatalf("expected root-to-leaf IdempotencyKey lineage in %q (root=%q)", ec3.IdempotencyKey, ec1.IdempotencyKey)
	}
}

// ============================================================================
// Track 3 Part B Benchmarks
// ============================================================================

func BenchmarkMemoryLeaseCoordinatorAcquireRelease(b *testing.B) {
	ctx := context.Background()
	clk := scheduler.NewManualClock(time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	mc := scheduler.NewMemoryLeaseCoordinator(scheduler.MemoryLeaseOptions{
		OwnerID: "bench-node",
		Clock:   clk,
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, ok, _ := mc.Acquire(ctx, "bench-sched", "occ-1", 30*time.Second)
		if ok {
			_ = mc.Release(ctx, tok)
		}
	}
}

func BenchmarkFileLeaseCoordinatorAcquireRelease(b *testing.B) {
	ctx := context.Background()
	clk := scheduler.NewManualClock(time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	syncWrites := false
	fc, err := scheduler.NewFileLeaseCoordinator(scheduler.FileLeaseOptions{
		Path:       filepath.Join(b.TempDir(), "bench.lease.json"),
		OwnerID:    "bench-node",
		Clock:      clk,
		SyncWrites: &syncWrites,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, ok, _ := fc.Acquire(ctx, "bench-sched", "occ-1", 30*time.Second)
		if ok {
			_ = fc.Release(ctx, tok)
		}
	}
}

func BenchmarkFencedTaskGuardValidateAndAdvance(b *testing.B) {
	guard := scheduler.NewFencedTaskGuard()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = guard.ValidateAndAdvance("hot-schedule", uint64(i+1))
	}
}

func BenchmarkHolidayCalendarNextBusinessDayCron(b *testing.B) {
	nyLoc, _ := scheduler.ResolveLocation("America/New_York")
	cal := scheduler.NewHolidayCalendar(scheduler.HolidayNextBusinessDay).
		ExcludeWeekends().
		WithAnnualHoliday(time.January, 1).
		WithAnnualHoliday(time.July, 4).
		WithFixedDates("2026-07-03")
	clk := scheduler.NewManualClock(time.Date(2026, time.July, 2, 12, 0, 0, 0, nyLoc).UTC())
	s, _ := scheduler.New(scheduler.Options{Clock: clk, DefaultTimeZone: "America/New_York"})
	defer func() { _ = s.Shutdown(context.Background()) }()
	_ = s.RegisterCalendar("nyse", cal)
	_, _ = s.Register(scheduler.Definition{
		ID:           "cal-bench",
		CronExpr:     "30 9 * * *",
		TimeZone:     "America/New_York",
		CalendarName: "nyse",
		Handler:      func(context.Context, scheduler.ExecutionContext) error { return nil },
	})
	from := clk.Now()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = s.Preview("cal-bench", from, 5)
	}
}

func BenchmarkSchedulerDependencyChain3Stage(b *testing.B) {
	ctx := context.Background()
	clk := scheduler.NewManualClock(time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	s, _ := scheduler.New(scheduler.Options{Clock: clk})
	defer func() { _ = s.Shutdown(ctx) }()

	noop := func(context.Context, scheduler.ExecutionContext) error { return nil }
	_, _ = s.Register(scheduler.Definition{ID: "dag-1", Interval: time.Second, Handler: noop})
	_, _ = s.Register(scheduler.Definition{ID: "dag-2", TriggerAfterSuccessOf: []string{"dag-1"}, Handler: noop})
	_, _ = s.Register(scheduler.Definition{ID: "dag-3", TriggerAfterSuccessOf: []string{"dag-2"}, Handler: noop})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Tick(ctx, clk.Advance(time.Second), false)
	}
}
