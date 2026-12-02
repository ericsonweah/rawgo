package scheduler

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

type cliSelfTestReport struct {
	OK               bool   `json:"ok"`
	Primitive        string `json:"primitive"`
	Version          string `json:"version"`
	CronNextUTC      string `json:"cron_next_utc"`
	LeaseFenceToken  uint64 `json:"lease_fence_token"`
	SingleShotRuns   int32  `json:"single_shot_runs"`
	RetentionKept    int    `json:"retention_kept"`
	RetentionPruned  int    `json:"retention_pruned"`
	Error            string `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-scheduler CLI without starting any web server.
// Exit codes: 0 = success, 1 = runtime/self-test failure, 2 = invalid CLI arguments.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-scheduler: %v\n", err)
		return 1
	}

	if len(args) == 0 {
		printSchedulerUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printSchedulerUsage(stdout)
		return 0
	case "version":
		fs := flag.NewFlagSet("version", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"ok":        true,
				"primitive": "scheduler",
				"version":   Version,
			})
		} else {
			fmt.Fprintf(stdout, "rawgo-scheduler %s\n", Version)
		}
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit structured JSON report")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		rep, err := runSchedulerSelfTest(ctx)
		if err != nil {
			rep.OK = false
			rep.Error = err.Error()
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(rep)
			} else {
				fmt.Fprintf(stderr, "rawgo-scheduler self-test failed: %v\n", err)
			}
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(rep)
		} else {
			fmt.Fprintf(stdout, "rawgo-scheduler %s self-test ok (next=%s fence=%d runs=%d kept=%d pruned=%d)\n",
				rep.Version, rep.CronNextUTC, rep.LeaseFenceToken, rep.SingleShotRuns, rep.RetentionKept, rep.RetentionPruned)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-scheduler: unknown subcommand %q\n", args[0])
		printSchedulerUsage(stderr)
		return 2
	}
}

func printSchedulerUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-scheduler <command> [flags]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify cron parsing, FileLeaseCoordinator, leased cron runner, and retention pruning")
	fmt.Fprintln(w, "  version   [--json]   Print module semantic version")
	fmt.Fprintln(w, "  help                 Show this help text")
}

func runSchedulerSelfTest(ctx context.Context) (cliSelfTestReport, error) {
	rep := cliSelfTestReport{
		Primitive: "scheduler",
		Version:   Version,
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	// 1. Cron parsing & preview
	ref := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	cs, err := ParseCron("*/15 9-17 * * MON-FRI")
	if err != nil {
		return rep, fmt.Errorf("parse cron: %w", err)
	}
	nextRun := cs.Next(ref)
	if !nextRun.After(ref) {
		return rep, fmt.Errorf("expected next cron run strictly after %v, got %v", ref, nextRun)
	}
	rep.CronNextUTC = nextRun.UTC().Format(time.RFC3339)

	// 2. FileLeaseCoordinator fenced acquire/renew/release in os.MkdirTemp
	tmpDir, err := os.MkdirTemp("", "rawgo-scheduler-selftest-*")
	if err != nil {
		return rep, fmt.Errorf("mkdir temp: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	syncWrites := false
	fc, err := NewFileLeaseCoordinator(FileLeaseOptions{
		Path:       filepath.Join(tmpDir, "lease.json"),
		OwnerID:    "selftest-leader",
		SyncWrites: &syncWrites,
	})
	if err != nil {
		return rep, fmt.Errorf("new file lease coordinator: %w", err)
	}
	tok, ok, err := fc.Acquire(ctx, "job-alpha", "occ-1", 10*time.Second)
	if err != nil || !ok || tok.FencingToken != 1 {
		return rep, fmt.Errorf("acquire lease failed: tok=%+v ok=%v err=%v", tok, ok, err)
	}
	renewed, err := fc.Renew(ctx, tok, 10*time.Second)
	if err != nil || renewed.FencingToken != 1 {
		return rep, fmt.Errorf("renew lease failed: tok=%+v err=%v", renewed, err)
	}
	if err := fc.Release(ctx, renewed); err != nil {
		return rep, fmt.Errorf("release lease failed: %w", err)
	}
	rep.LeaseFenceToken = renewed.FencingToken

	// 3. LeasedCronDispatcher + single-shot Scheduler execution
	disp := NewLeasedCronDispatcher(fc)
	slot := ref.Add(15 * time.Minute)
	slotTok, claimed, err := disp.ClaimSlot(ctx, "cron-digest", slot, 10*time.Second)
	if err != nil || !claimed {
		return rep, fmt.Errorf("leased cron claim slot: claimed=%v err=%v", claimed, err)
	}
	var runs atomic.Int32
	clk := NewManualClock(ref)
	sched, err := New(Options{
		Clock:            clk,
		LeaseCoordinator: NewMemoryLeaseCoordinator(MemoryLeaseOptions{Clock: clk}),
		LeaseTTL:         10 * time.Second,
	})
	if err != nil {
		return rep, fmt.Errorf("new scheduler: %w", err)
	}
	defer func() { _ = sched.Shutdown(ctx) }()

	if _, err := sched.Register(Definition{
		ID:    "oneshot-job",
		Kind:  KindOneTimeAt,
		RunAt: ref.Add(time.Second),
		Handler: func(_ context.Context, exec ExecutionContext) error {
			if exec.FencingToken == 0 {
				return fmt.Errorf("missing fencing token")
			}
			runs.Add(1)
			return nil
		},
	}); err != nil {
		return rep, fmt.Errorf("register oneshot: %w", err)
	}
	sched.Tick(ctx, clk.Advance(2*time.Second), false)
	if err := disp.CompleteSlot(ctx, slotTok); err != nil {
		return rep, fmt.Errorf("complete slot: %w", err)
	}
	if runs.Load() != 1 {
		return rep, fmt.Errorf("expected 1 single-shot run, got %d", runs.Load())
	}
	rep.SingleShotRuns = runs.Load()

	// 4. RetentionPruner (EvaluateRetentionPolicy)
	plan := EvaluateRetentionPolicy(ref, []RetentionCandidate{
		{ID: "snap-3", Scope: "db", CreatedAt: ref.Add(-1 * time.Hour), Healthy: true, SizeBytes: 1024},
		{ID: "snap-2", Scope: "db", CreatedAt: ref.Add(-2 * time.Hour), Healthy: true, SizeBytes: 1024},
		{ID: "snap-1", Scope: "db", CreatedAt: ref.Add(-48 * time.Hour), Healthy: true, SizeBytes: 2048},
	}, RetentionPolicy{
		KeepLastN:      2,
		MaxAge:         24 * time.Hour,
		MinHealthyKeep: 1,
		ProtectPinned:  true,
	})
	if len(plan.Kept) != 2 || len(plan.Prune) != 1 || plan.ReclaimedBytes != 2048 {
		return rep, fmt.Errorf("unexpected retention plan: %+v", plan)
	}
	rep.RetentionKept = len(plan.Kept)
	rep.RetentionPruned = len(plan.Prune)
	rep.OK = true
	return rep, nil
}
