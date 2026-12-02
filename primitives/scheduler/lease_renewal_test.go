package scheduler_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestActiveLeaseRenewalCancelsExecutionPromptlyWhenLeaseStolen(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	clk := scheduler.NewManualClock(start)

	leaderA := scheduler.NewMemoryLeaseCoordinator(scheduler.MemoryLeaseOptions{
		OwnerID: "leader-a",
		Clock:   clk,
	})
	leaderB := leaderA.WithOwner("leader-b")

	s, err := scheduler.New(scheduler.Options{
		Clock:            clk,
		LeaseCoordinator: leaderA,
		LeaseTTL:         30 * time.Second, // renewal heartbeat fires every 10s
		DefaultTimeout:   5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}
	defer func() { _ = s.Shutdown(ctx) }()

	startedCh := make(chan uint64, 1)
	canceledCh := make(chan error, 1)

	_, err = s.Register(scheduler.Definition{
		ID:       "long-fenced-job",
		Interval: 1 * time.Minute,
		Handler: func(execCtx context.Context, exec scheduler.ExecutionContext) error {
			startedCh <- exec.FencingToken
			<-execCtx.Done()
			err := execCtx.Err()
			canceledCh <- err
			return err
		},
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Trigger async occurrence on Leader A
	s.Tick(ctx, clk.Advance(1*time.Minute), true)
	tok := <-startedCh
	if tok != 1 {
		t.Fatalf("expected initial FencingToken=1, got %d", tok)
	}

	// First heartbeat at +10s succeeds and keeps execCtx alive!
	clk.Advance(10 * time.Second)
	select {
	case err := <-canceledCh:
		t.Fatalf("unexpected cancellation while lease still valid: %v", err)
	case <-time.After(15 * time.Millisecond):
	}

	// Now Leader B steals/preempts the lease mid-execution (advancing epoch to 2)!
	tok2, err := leaderB.ForcePreempt(ctx, "long-fenced-job", "occ-preempt", 30*time.Second)
	if err != nil || tok2.FencingToken != 2 {
		t.Fatalf("ForcePreempt failed: tok=%+v err=%v", tok2, err)
	}

	// Next renewal heartbeat at +10s detects stale fencing token and MUST cancel execCtx promptly!
	clk.Advance(10 * time.Second)
	select {
	case err := <-canceledCh:
		if err == nil {
			t.Fatal("expected non-nil cancellation error after lease loss")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for execCtx cancellation after mid-execution lease preemption")
	}

	// Wait briefly for completeExecution to record AttemptCanceled
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		info, _ := s.Inspect("long-fenced-job")
		if info.ActiveRuns == 0 {
			if info.CanceledCount != 1 {
				t.Fatalf("expected CanceledCount=1 after lease loss, got %+v", info)
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSchedulerCLISelfTestJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := scheduler.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s, stdout=%s)", code, errBuf.String(), out.String())
	}
	if !bytes.Contains(out.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
