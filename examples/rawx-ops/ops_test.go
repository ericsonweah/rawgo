package rawxops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-ops/cli"
	"github.com/ericsonweah/rawgo/examples/rawx-ops/ops"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestOpsHelperProcess(t *testing.T) {
	var args []string
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		return
	}
	switch args[0] {
	case "unauthorized":
		fmt.Println("unauthorized")
	case "echo-secret":
		fmt.Printf("host_ready token=%s\n", os.Getenv("DEPLOY_TOKEN"))
	case "touch-and-sleep":
		if len(args) >= 2 {
			_ = os.WriteFile(args[1], []byte("started\n"), 0o600)
		}
		time.Sleep(30 * time.Second)
	case "count-and-commit":
		if len(args) >= 3 {
			f, err := os.OpenFile(args[1], os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err == nil {
				_, _ = f.WriteString("run\n")
				_ = f.Close()
			}
			_ = os.WriteFile(args[2], []byte("committed-v1\n"), 0o600)
		}
	case "sleep-short":
		time.Sleep(50 * time.Millisecond)
		fmt.Println("ok")
	case "overflow":
		fmt.Println("overflow")
	}
	os.Exit(0)
}

func TestGate1_StandaloneCLIEndToEnd_SecretScrubbing_Backup_AndActionableErrors(t *testing.T) {
	ctx := context.Background()
	stateDir := filepath.Join(t.TempDir(), "ops-state")
	artifactFile := filepath.Join(t.TempDir(), "host-probe-output.txt")
	backupFile := filepath.Join(t.TempDir(), "ops-store.bak.json")
	selfExe := os.Args[0]

	// 1. CLI init with sensitive runtime secret
	var outBuf, errBuf bytes.Buffer
	code := cli.Run(ctx, []string{
		"init",
		"--state-dir", stateDir,
		"--tenant", "acme-infra",
		"--actor", "ops-bot",
		"--secret", "DEPLOY_TOKEN=super-secret-token-998877",
		"--json",
	}, &outBuf, &errBuf)
	if code != 0 {
		t.Fatalf("cli init exited %d: stderr=%s stdout=%s", code, errBuf.String(), outBuf.String())
	}

	// 2. Unauthorized actor must fail with actionable exit code 3 (ERR_FORBIDDEN)
	outBuf.Reset()
	errBuf.Reset()
	code = cli.Run(ctx, []string{
		"submit",
		"--state-dir", stateDir,
		"--tenant", "acme-infra",
		"--actor", "intruder",
		"--cmd", selfExe,
		"--arg=-test.run=^TestOpsHelperProcess$",
		"--arg=--",
		"--arg=unauthorized",
		"--json",
	}, &outBuf, &errBuf)
	if code != 3 || !strings.Contains(outBuf.String(), "ERR_FORBIDDEN") {
		t.Fatalf("expected exit code 3 ERR_FORBIDDEN for intruder, got code=%d out=%s", code, outBuf.String())
	}

	// 3. Submit a real host operation that echoes non-secret info AND leaks DEPLOY_TOKEN to stdout so scrubbing is verified
	outBuf.Reset()
	errBuf.Reset()
	code = cli.Run(ctx, []string{
		"submit",
		"--state-dir", stateDir,
		"--tenant", "acme-infra",
		"--actor", "ops-bot",
		"--cmd", selfExe,
		"--arg=-test.run=^TestOpsHelperProcess$",
		"--arg=--",
		"--arg=echo-secret",
		"--artifact", artifactFile,
		"--idempotency-key", "probe-1",
		"--json",
	}, &outBuf, &errBuf)
	if code != 0 {
		t.Fatalf("cli submit exited %d: %s %s", code, outBuf.String(), errBuf.String())
	}
	var submitEnv struct {
		Data queue.Job `json:"data"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &submitEnv); err != nil || submitEnv.Data.ID == "" {
		t.Fatalf("unmarshal submit envelope: %v (%s)", err, outBuf.String())
	}
	jobID := submitEnv.Data.ID

	// Replaying identical idempotency-key returns the exact same job ID without duplicating work
	outBuf.Reset()
	code = cli.Run(ctx, []string{
		"submit",
		"--state-dir", stateDir,
		"--tenant", "acme-infra",
		"--actor", "ops-bot",
		"--cmd", selfExe,
		"--arg=-test.run=^TestOpsHelperProcess$",
		"--arg=--",
		"--arg=echo-secret",
		"--artifact", artifactFile,
		"--idempotency-key", "probe-1",
		"--json",
	}, &outBuf, &errBuf)
	if code != 0 || !strings.Contains(outBuf.String(), jobID) {
		t.Fatalf("idempotent submit replay mismatch: code=%d out=%s", code, outBuf.String())
	}

	// 4. Run CLI worker to drain and execute the supervised host command
	outBuf.Reset()
	errBuf.Reset()
	code = cli.Run(ctx, []string{
		"worker",
		"--state-dir", stateDir,
		"--workers", "2",
		"--drain",
		"--json",
	}, &outBuf, &errBuf)
	if code != 0 {
		t.Fatalf("cli worker exited %d: %s %s", code, outBuf.String(), errBuf.String())
	}

	// 5. Inspect status and verify secret redaction in persisted artifact & logs
	outBuf.Reset()
	code = cli.Run(ctx, []string{
		"status",
		"--state-dir", stateDir,
		"--tenant", "acme-infra",
		"--actor", "ops-bot",
		"--id", jobID,
		"--json",
	}, &outBuf, &errBuf)
	if code != 0 {
		t.Fatalf("cli status exited %d: %s", code, outBuf.String())
	}
	rawArtifact, err := os.ReadFile(artifactFile)
	if err != nil {
		t.Fatalf("ReadFile artifact: %v", err)
	}
	if strings.Contains(string(rawArtifact), "super-secret-token-998877") {
		t.Fatalf("SECURITY FAILURE: secret leaked into persisted artifact: %q", string(rawArtifact))
	}
	if !strings.Contains(string(rawArtifact), "host_ready") || !strings.Contains(string(rawArtifact), "[REDACTED]") {
		t.Fatalf("expected scrubbed output in artifact, got %q", string(rawArtifact))
	}

	// 6. Capture and verify online consistent backup via CLI
	outBuf.Reset()
	code = cli.Run(ctx, []string{
		"backup",
		"--state-dir", stateDir,
		"--tenant", "acme-infra",
		"--actor", "ops-bot",
		"--out", backupFile,
		"--json",
	}, &outBuf, &errBuf)
	if code != 0 {
		t.Fatalf("cli backup exited %d: %s", code, outBuf.String())
	}
	if _, err := store.VerifyBackup(backupFile); err != nil {
		t.Fatalf("VerifyBackup failed: %v", err)
	}
}

func TestGate1_Cancellation_CrashRestartRecovery_BoundedConcurrency_AndCleanShutdown(t *testing.T) {
	ctx := context.Background()
	baseGoroutines := runtime.NumGoroutine()

	// =========================================================================
	// Part A: Cooperative Cancellation Terminates Child Process Group Cleanly
	// =========================================================================
	cancelDir := filepath.Join(t.TempDir(), "cancel-state")
	rtCancel, err := ops.Open(ctx, ops.Options{
		StateDir:   cancelDir,
		MaxWorkers: 2,
	})
	if err != nil {
		t.Fatalf("ops.Open cancel: %v", err)
	}
	if err := rtCancel.BootstrapTenant(ctx, "tenant-a", "alice", nil); err != nil {
		t.Fatalf("BootstrapTenant: %v", err)
	}

	// Concurrent open on the same state dir must fail fast with actionable lock error
	if _, lockErr := ops.Open(ctx, ops.Options{StateDir: cancelDir}); !errors.Is(lockErr, store.ErrStoreLocked) {
		t.Fatalf("expected ErrStoreLocked on concurrent open, got %v", lockErr)
	}

	if _, err := rtCancel.StartWorkers(ctx); err != nil {
		t.Fatalf("StartWorkers: %v", err)
	}

	selfExe := os.Args[0]
	markerStarted := filepath.Join(t.TempDir(), "started.marker")
	sleepJob, err := rtCancel.Submit(ctx, ops.SubmitRequest{
		TenantID: "tenant-a",
		ActorID:  "alice",
		Command:  selfExe,
		Args:     []string{"-test.run=^TestOpsHelperProcess$", "--", "touch-and-sleep", markerStarted},
	})
	if err != nil {
		t.Fatalf("Submit sleepJob: %v", err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(markerStarted); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(markerStarted); err != nil {
		t.Fatalf("sleepJob process did not start in time: %v", err)
	}

	if err := rtCancel.Cancel(ctx, "tenant-a", "alice", sleepJob.ID, "operator aborted rollout"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	var finalJob queue.Job
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		j, _, gerr := rtCancel.Status(ctx, "tenant-a", "alice", sleepJob.ID)
		if gerr == nil && j.Status == queue.StatusCancelled {
			finalJob = j
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finalJob.Status != queue.StatusCancelled {
		t.Fatalf("expected StatusCancelled, got %s", finalJob.Status)
	}
	if err := rtCancel.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown cancel runtime: %v", err)
	}

	// =========================================================================
	// Part B: Crash After External Effect -> StatusUncertain -> Zero-Duplicate Reconcile
	// =========================================================================
	crashDir := filepath.Join(t.TempDir(), "crash-state")
	counterFile := filepath.Join(t.TempDir(), "exec-count.log")
	crashArt := filepath.Join(t.TempDir(), "crash-artifact.txt")

	rtCrash1, err := ops.Open(ctx, ops.Options{
		StateDir:   crashDir,
		MaxWorkers: 1,
		FaultAfterExternalEffect: func(_, _ string) error {
			return errors.New("simulated power loss before CompleteExternalEffect")
		},
	})
	if err != nil {
		t.Fatalf("ops.Open crash1: %v", err)
	}
	_ = rtCrash1.BootstrapTenant(ctx, "tenant-crash", "bob", nil)
	cJob, err := rtCrash1.Submit(ctx, ops.SubmitRequest{
		TenantID:     "tenant-crash",
		ActorID:      "bob",
		Command:      selfExe,
		Args:         []string{"-test.run=^TestOpsHelperProcess$", "--", "count-and-commit", counterFile, crashArt},
		ArtifactPath: crashArt,
	})
	if err != nil {
		t.Fatalf("Submit cJob: %v", err)
	}
	_, _ = rtCrash1.Queue.ProcessNext(ctx)
	if err := rtCrash1.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown rtCrash1: %v", err)
	}

	// Reopen after crash without fault hook: job must be StatusUncertain and Reconcile must confirm completion WITHOUT re-running /bin/sh!
	rtCrash2, err := ops.Open(ctx, ops.Options{
		StateDir:   crashDir,
		MaxWorkers: 1,
	})
	if err != nil {
		t.Fatalf("ops.Open crash2: %v", err)
	}
	preRec, _, err := rtCrash2.Status(ctx, "tenant-crash", "bob", cJob.ID)
	if err != nil {
		t.Fatalf("Status pre-reconcile: %v", err)
	}
	if preRec.Status != queue.StatusUncertain {
		t.Fatalf("expected StatusUncertain before reconciliation, got %s", preRec.Status)
	}

	resolved, err := rtCrash2.Reconcile(ctx)
	if err != nil || resolved != 1 {
		t.Fatalf("Reconcile: resolved=%d err=%v", resolved, err)
	}
	postRec, opResult, err := rtCrash2.Status(ctx, "tenant-crash", "bob", cJob.ID)
	if err != nil {
		t.Fatalf("Status post-reconcile: %v", err)
	}
	if postRec.Status != queue.StatusCompleted || opResult == nil || opResult.ArtifactSHA256 == "" {
		t.Fatalf("expected reconciled StatusCompleted with ArtifactSHA256, got job=%+v result=%+v", postRec, opResult)
	}
	runsBytes, _ := os.ReadFile(counterFile)
	if lines := strings.Split(strings.TrimSpace(string(runsBytes)), "\n"); len(lines) != 1 {
		t.Fatalf("IDEMPOTENCY FAILURE: expected command executed exactly once, got %d runs", len(lines))
	}
	audits, err := rtCrash2.AuditRecords(ctx, cJob.ID)
	if err != nil || len(audits) < 2 {
		t.Fatalf("expected correlated audit trail in journal, got %d records (err=%v)", len(audits), err)
	}
	if err := rtCrash2.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown rtCrash2: %v", err)
	}

	// =========================================================================
	// Part C: Bounded Concurrent Work & Per-Tenant Quota Enforcement
	// =========================================================================
	boundDir := filepath.Join(t.TempDir(), "bounded-state")
	rtBound, err := ops.Open(ctx, ops.Options{
		StateDir:               boundDir,
		MaxWorkers:             3,
		MaxInFlight:            3,
		MaxPendingPerTenant:    6,
		MaxConcurrentPerTenant: 2,
	})
	if err != nil {
		t.Fatalf("ops.Open bounded: %v", err)
	}
	_ = rtBound.BootstrapTenant(ctx, "t1", "op1", nil)
	_ = rtBound.BootstrapTenant(ctx, "t2", "op2", nil)

	// Enqueue 6 jobs for t1 (hits MaxPendingPerTenant=6); 7th must fail with ErrTenantQuotaExceeded
	var jobIDs []struct{ tenant, actor, id string }
	for i := 0; i < 6; i++ {
		j, err := rtBound.Submit(ctx, ops.SubmitRequest{
			TenantID: "t1",
			ActorID:  "op1",
			Command:  selfExe,
			Args:     []string{"-test.run=^TestOpsHelperProcess$", "--", "sleep-short"},
		})
		if err != nil {
			t.Fatalf("Submit t1 #%d: %v", i, err)
		}
		jobIDs = append(jobIDs, struct{ tenant, actor, id string }{"t1", "op1", j.ID})
	}
	if _, err := rtBound.Submit(ctx, ops.SubmitRequest{
		TenantID: "t1",
		ActorID:  "op1",
		Command:  selfExe,
		Args:     []string{"-test.run=^TestOpsHelperProcess$", "--", "overflow"},
	}); !errors.Is(err, queue.ErrTenantQuotaExceeded) {
		t.Fatalf("expected ErrTenantQuotaExceeded on 7th pending job for t1, got %v", err)
	}

	// Tenant t2 remains completely unaffected and can enqueue its own jobs
	for i := 0; i < 4; i++ {
		j, err := rtBound.Submit(ctx, ops.SubmitRequest{
			TenantID: "t2",
			ActorID:  "op2",
			Command:  selfExe,
			Args:     []string{"-test.run=^TestOpsHelperProcess$", "--", "sleep-short"},
		})
		if err != nil {
			t.Fatalf("Submit t2 #%d: %v", i, err)
		}
		jobIDs = append(jobIDs, struct{ tenant, actor, id string }{"t2", "op2", j.ID})
	}

	if _, err := rtBound.StartWorkers(ctx); err != nil {
		t.Fatalf("StartWorkers bounded: %v", err)
	}
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st := rtBound.Queue.Stats()
		if st.Completed >= len(jobIDs) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	peakActive, totalRuns := rtBound.PeakConcurrency()
	if peakActive > 3 {
		t.Fatalf("BOUNDED CONCURRENCY VIOLATED: peakActive=%d > MaxInFlight=3", peakActive)
	}
	if totalRuns != int64(len(jobIDs)) {
		t.Fatalf("expected %d total runs, got %d", len(jobIDs), totalRuns)
	}
	if err := rtBound.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown rtBound: %v", err)
	}

	// Verify clean goroutine shutdown (no runaway background workers)
	time.Sleep(50 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+6 {
		t.Fatalf("goroutine leak after clean Shutdown: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}
