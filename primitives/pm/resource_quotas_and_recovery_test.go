package pm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSupervisorDetachRecoverAdoptionAndExclusiveStateLock(t *testing.T) {
	tmpDir := t.TempDir()
	stateDir := filepath.Join(tmpDir, "state")
	readyFile := filepath.Join(tmpDir, "adopted.ready")

	sup1, err := NewSupervisor(SupervisorConfig{
		StateDir:           stateDir,
		ExclusiveStateLock: true,
	})
	if err != nil {
		t.Fatalf("NewSupervisor sup1: %v", err)
	}
	defer func() { _ = sup1.Shutdown(context.Background()) }()

	// Verify a concurrent supervisor with ExclusiveStateLock fails fast with ErrStateDirLocked
	if _, err := NewSupervisor(SupervisorConfig{
		StateDir:           stateDir,
		ExclusiveStateLock: true,
	}); !errors.Is(err, ErrStateDirLocked) {
		t.Fatalf("expected ErrStateDirLocked on concurrent exclusive supervisor, got %v", err)
	}

	spec := helperSpec("surviving-svc", "service-file", map[string]string{
		"RAWGO_PM_READY_FILE": readyFile,
		"API_SECRET_KEY":      "super-secret-live-val",
	})
	spec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           readyFile,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}
	if err := sup1.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup1.Start(ctx, "surviving-svc"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st1, err := sup1.Status("surviving-svc")
	if err != nil || st1.PID <= 0 {
		t.Fatalf("Status sup1: %v (pid=%d)", err, st1.PID)
	}
	origPID := st1.PID

	// Detach sup1 (simulating daemon/agent upgrade or restart while child workload keeps serving)
	if err := sup1.Detach(ctx); err != nil {
		t.Fatalf("Detach sup1: %v", err)
	}
	if !isPlatformPIDAlive(origPID) {
		t.Fatalf("expected workload pid=%d to stay alive across Detach", origPID)
	}

	// Open sup2 on the same StateDir, re-injecting secret env values without clobbering
	sup2, err := NewSupervisor(SupervisorConfig{
		StateDir:           stateDir,
		ExclusiveStateLock: true,
	})
	if err != nil {
		t.Fatalf("NewSupervisor sup2 after Detach: %v", err)
	}
	defer sup2.Shutdown(context.Background())

	report, err := sup2.RecoverAndReconcileWithSecrets(func(processName string) map[string]string {
		if processName == "surviving-svc" {
			return map[string]string{"API_SECRET_KEY": "super-secret-live-val"}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RecoverAndReconcileWithSecrets: %v", err)
	}
	if len(report.AdoptedInstances) != 1 || report.AdoptedInstances[0] != "surviving-svc" {
		t.Fatalf("expected surviving-svc to be adopted, got report=%+v", report)
	}

	// Verify sup2.Status reports the exact surviving PID in StateReady, and Start is a no-op (no duplicate spawn!)
	st2, err := sup2.Status("surviving-svc")
	if err != nil {
		t.Fatalf("Status sup2: %v", err)
	}
	if st2.PID != origPID || st2.State != StateReady {
		t.Fatalf("expected adopted PID=%d StateReady, got PID=%d state=%s", origPID, st2.PID, st2.State)
	}
	if err := sup2.Start(ctx, "surviving-svc"); err != nil {
		t.Fatalf("Start on already-adopted process: %v", err)
	}
	stAfterStart, _ := sup2.Status("surviving-svc")
	if stAfterStart.PID != origPID {
		t.Fatalf("expected Start not to spawn duplicate process; wanted pid=%d got %d", origPID, stAfterStart.PID)
	}

	// Verify sup2.Stop cleanly terminates the adopted process
	if err := sup2.Stop(ctx, "surviving-svc"); err != nil {
		t.Fatalf("Stop adopted process: %v", err)
	}
	if isPlatformPIDAlive(origPID) {
		t.Fatalf("expected adopted pid=%d to be stopped", origPID)
	}
}

func TestResourceQuotaEnforcementKillsRunawayWorkload(t *testing.T) {
	tmpDir := t.TempDir()
	workDir := filepath.Join(tmpDir, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// Pre-populate workDir beyond MaxWorkDirBytes while a noisy process group runs
	bigPayload := make([]byte, 64*1024)
	if err := os.WriteFile(filepath.Join(workDir, "runaway.bin"), bigPayload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("noisy-tenant-proc", "service-file", nil)
	spec.WorkingDir = workDir
	spec.RestartPolicy = RestartAlways
	spec.Resources = ResourceLimits{
		MaxWorkDirBytes:           16 * 1024, // 16 KiB cap (violated by 64 KiB runaway.bin)
		MaxMemoryRSSBytes:         512 * 1024 * 1024,
		MaxChildProcesses:         4,
		SampleInterval:            25 * time.Millisecond,
		DisableRestartOnViolation: true,
	}

	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "noisy-tenant-proc"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := sup.Status("noisy-tenant-proc")
		if st.State == StateFailed {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	st, err := sup.Status("noisy-tenant-proc")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.State != StateFailed {
		t.Fatalf("expected runaway workload terminated in StateFailed, got %s", st.State)
	}
	if !strings.Contains(st.LastError, ErrResourceLimitExceeded.Error()) || !strings.Contains(st.LastResourceUsage.ViolationReason, "work_dir_bytes") {
		t.Fatalf("expected actionable quota violation error, got lastErr=%q reason=%q", st.LastError, st.LastResourceUsage.ViolationReason)
	}
	if sup.MetricsSnapshot().QuotaViolations == 0 {
		t.Fatalf("expected QuotaViolations > 0 in MetricsSnapshot")
	}
}
