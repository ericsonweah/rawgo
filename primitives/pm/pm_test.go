package pm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestHelperProcess is a deterministic multi-mode child process entrypoint invoked via os.Executable()
// when RAWGO_PM_HELPER_MODE is set in the child environment.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("RAWGO_PM_HELPER_MODE")
	if mode == "" {
		return
	}

	switch mode {
	case "service-file":
		readyFile := os.Getenv("RAWGO_PM_READY_FILE")
		reloadFile := os.Getenv("RAWGO_PM_RELOAD_FILE")
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte(fmt.Sprintf("pid=%d\n", os.Getpid())), 0o600)
		}
		fmt.Fprintf(os.Stdout, "service-file started pid=%d\n", os.Getpid())
		fmt.Fprintf(os.Stderr, "service-file stderr initialized\n")

		sigCh := make(chan os.Signal, 4)
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)

		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case sig := <-sigCh:
				if sig == syscall.SIGHUP {
					fmt.Fprintf(os.Stdout, "RELOAD_RECEIVED\n")
					if reloadFile != "" {
						_ = os.WriteFile(reloadFile, []byte("reloaded"), 0o600)
					}
					continue
				}
				fmt.Fprintf(os.Stdout, "GRACEFUL_SHUTDOWN signal=%v\n", sig)
				os.Exit(0)
			case <-ticker.C:
				fmt.Fprintf(os.Stdout, "heartbeat pid=%d\n", os.Getpid())
			}
		}

	case "service-tcp":
		addr := os.Getenv("RAWGO_PM_LISTEN_ADDR")
		failAfterStr := os.Getenv("RAWGO_PM_FAIL_HEALTH_AFTER_MS")
		var failAfter time.Duration
		if failAfterStr != "" {
			if ms, err := strconv.Atoi(failAfterStr); err == nil && ms > 0 {
				failAfter = time.Duration(ms) * time.Millisecond
			}
		}
		start := time.Now()
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "listen failed: %v\n", err)
			os.Exit(2)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
			if failAfter > 0 && time.Since(start) > failAfter {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("unhealthy"))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		})
		srv := &http.Server{Handler: mux}
		go func() {
			_ = srv.Serve(ln)
		}()

		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
		<-sigCh
		_ = srv.Close()
		os.Exit(0)

	case "unresponsive-ignore-term":
		readyFile := os.Getenv("RAWGO_PM_READY_FILE")
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
		}
		// Explicitly ignore SIGTERM and SIGINT so supervisor must escalate to SIGKILL
		signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
		for {
			time.Sleep(time.Second)
		}

	case "spawn-grandchild-pipe-keeper":
		grandchildPIDFile := os.Getenv("RAWGO_PM_GRANDCHILD_PID_FILE")
		readyFile := os.Getenv("RAWGO_PM_READY_FILE")
		exitEarly := os.Getenv("RAWGO_PM_EXIT_PARENT_EARLY") == "1"

		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		cmd.Env = append(os.Environ(), "RAWGO_PM_HELPER_MODE=grandchild-sleep")
		// Intentionally share stdout and stderr with grandchild (classic pipe-keeper bug!)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "failed to start grandchild: %v\n", err)
			os.Exit(2)
		}
		if grandchildPIDFile != "" {
			_ = os.WriteFile(grandchildPIDFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		}
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
		}
		fmt.Fprintf(os.Stdout, "parent spawned grandchild pid=%d\n", cmd.Process.Pid)
		if exitEarly {
			os.Exit(0)
		}
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
		<-sigCh
		os.Exit(0)

	case "grandchild-sleep":
		signal.Ignore(syscall.SIGINT)
		for {
			time.Sleep(time.Second)
		}

	case "crash-immediately":
		fmt.Fprintf(os.Stderr, "fatal startup crash pid=%d\n", os.Getpid())
		os.Exit(42)

	case "oneshot-task":
		orderLog := os.Getenv("RAWGO_PM_ORDER_LOG")
		taskName := os.Getenv("RAWGO_PM_TASK_NAME")
		exitCode, _ := strconv.Atoi(os.Getenv("RAWGO_PM_EXIT_CODE"))
		if orderLog != "" {
			f, err := os.OpenFile(orderLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err == nil {
				_, _ = fmt.Fprintf(f, "start:%s\n", taskName)
				_ = f.Close()
			}
		}
		time.Sleep(30 * time.Millisecond)
		if orderLog != "" {
			f, err := os.OpenFile(orderLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err == nil {
				_, _ = fmt.Fprintf(f, "done:%s\n", taskName)
				_ = f.Close()
			}
		}
		os.Exit(exitCode)

	case "flood-long-lines":
		// Emit a 130 KiB line without newline followed by normal lines
		huge := strings.Repeat("X", 130*1024)
		fmt.Fprintf(os.Stdout, "%s\nnormal-after-huge\n", huge)
		fmt.Fprintf(os.Stderr, "stderr-line-1\nstderr-line-2\n")
		os.Exit(0)
	}
}

func helperSpec(name, mode string, extraEnv map[string]string) ProcessSpec {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	env := map[string]string{
		"RAWGO_PM_HELPER_MODE": mode,
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	return ProcessSpec{
		Name:          name,
		Command:       exe,
		Args:          []string{"-test.run=^TestHelperProcess$"},
		Env:           env,
		InheritEnv:    true,
		Mode:          ModeService,
		RestartPolicy: RestartOnFailure,
		Signals: SignalPolicy{
			StopSignal:        "SIGTERM",
			ReloadSignal:      "SIGHUP",
			GracePeriod:       2 * time.Second,
			KillProcessGroup:  true,
			PipeDrainDeadline: 120 * time.Millisecond,
		},
	}
}

func TestProcessSpecValidationRedactionAndDiff(t *testing.T) {
	spec := ProcessSpec{
		Name:    "api-gateway",
		Command: "/bin/echo",
		Args:    []string{"hello"},
		Env: map[string]string{
			"PORT":           "8080",
			"DB_PASSWORD":    "super-secret-value",
			"STRIPE_API_KEY": "sk_live_12345",
		},
	}
	if err := spec.NormalizeAndValidate(); err != nil {
		t.Fatalf("NormalizeAndValidate failed: %v", err)
	}
	redacted := spec.RedactedCopy()
	if redacted.Env["PORT"] != "8080" {
		t.Fatalf("expected non-secret env PORT preserved, got %q", redacted.Env["PORT"])
	}
	if redacted.Env["DB_PASSWORD"] != "[REDACTED]" || redacted.Env["STRIPE_API_KEY"] != "[REDACTED]" {
		t.Fatalf("expected secret env variables redacted, got %+v", redacted.Env)
	}
	if spec.Env["DB_PASSWORD"] != "super-secret-value" {
		t.Fatalf("RedactedCopy mutated original spec")
	}

	// Test ClassifySpecUpdate
	same := spec
	if diff := ClassifySpecUpdate(spec, same); diff.RequiresRestart || len(diff.ChangedFields) != 0 {
		t.Fatalf("expected no changes, got %+v", diff)
	}
	scaled := spec
	scaled.Instances = 4
	if diff := ClassifySpecUpdate(spec, scaled); diff.RequiresRestart {
		t.Fatalf("expected in-place scaling without RequiresRestart, got %+v", diff)
	}
	restarted := spec
	restarted.Args = []string{"world"}
	if diff := ClassifySpecUpdate(spec, restarted); !diff.RequiresRestart {
		t.Fatalf("expected RequiresRestart when Args change, got %+v", diff)
	}
}

func TestLifecycleStartReadyReloadAndGracefulStop(t *testing.T) {
	tmpDir := t.TempDir()
	readyFile := filepath.Join(tmpDir, "ready.marker")
	reloadFile := filepath.Join(tmpDir, "reload.marker")

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("worker", "service-file", map[string]string{
		"RAWGO_PM_READY_FILE":  readyFile,
		"RAWGO_PM_RELOAD_FILE": reloadFile,
	})
	spec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           readyFile,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}

	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "worker"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	st, err := sup.Status("worker")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.State != StateReady || !st.Ready || st.PID <= 0 {
		t.Fatalf("expected StateReady with positive PID, got state=%s ready=%v pid=%d", st.State, st.Ready, st.PID)
	}
	initialPID := st.PID

	// Trigger live Reload (SIGHUP) on platforms supporting GracefulReloadSignal
	if CurrentPlatformCapabilities().GracefulReloadSignal {
		if err := sup.Reload("worker"); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(reloadFile); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if _, err := os.Stat(reloadFile); err != nil {
			t.Fatalf("expected reload marker file to be written on SIGHUP: %v", err)
		}
		stAfterReload, _ := sup.Status("worker")
		if stAfterReload.PID != initialPID {
			t.Fatalf("expected PID %d preserved across SIGHUP reload, got %d", initialPID, stAfterReload.PID)
		}
	} else {
		if err := sup.Reload("worker"); !errors.Is(err, ErrUnsupportedPlatformOp) {
			t.Fatalf("expected ErrUnsupportedPlatformOp for Reload when GracefulReloadSignal=false, got %v", err)
		}
	}

	// Graceful stop
	if err := sup.Stop(ctx, "worker"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	stStopped, _ := sup.Status("worker")
	if stStopped.State != StateStopped {
		t.Fatalf("expected StateStopped after Stop, got %s", stStopped.State)
	}
}

func TestGracePeriodTimeoutAndEscalatedSigkill(t *testing.T) {
	if !CurrentPlatformCapabilities().PosixSignals {
		t.Skip("POSIX SIGTERM escalation requires PosixSignals support")
	}
	tmpDir := t.TempDir()
	readyFile := filepath.Join(tmpDir, "unresponsive.ready")

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("stubborn", "unresponsive-ignore-term", map[string]string{
		"RAWGO_PM_READY_FILE": readyFile,
	})
	spec.Signals.GracePeriod = 100 * time.Millisecond
	spec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           readyFile,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}

	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "stubborn"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st, _ := sup.Status("stubborn")
	pid := st.PID

	if err := sup.Stop(ctx, "stubborn"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	metrics := sup.MetricsSnapshot()
	if metrics.EscalatedKills == 0 {
		t.Fatalf("expected EscalatedKills > 0 when process ignored SIGTERM, got 0")
	}
	if isPlatformPIDAlive(pid) {
		t.Fatalf("expected stubborn process pid=%d to be dead after SIGKILL escalation", pid)
	}
}

func TestPipeKeeperDefenseAndProcessGroupCleanup(t *testing.T) {
	tmpDir := t.TempDir()

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	// Part 1: Parent exits early while grandchild keeps stdout pipe open.
	// Verify waitForProcessExit completes within PipeDrainDeadline without hanging!
	gcPidFile1 := filepath.Join(tmpDir, "gc1.pid")
	spec1 := helperSpec("pipe-keeper-oneshot", "spawn-grandchild-pipe-keeper", map[string]string{
		"RAWGO_PM_GRANDCHILD_PID_FILE": gcPidFile1,
		"RAWGO_PM_EXIT_PARENT_EARLY":   "1",
	})
	spec1.Mode = ModeOneshot
	spec1.RestartPolicy = RestartNever
	spec1.Signals.PipeDrainDeadline = 100 * time.Millisecond

	if err := sup.Register(spec1); err != nil {
		t.Fatalf("Register spec1: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "pipe-keeper-oneshot"); err != nil {
		t.Fatalf("Start spec1: %v", err)
	}

	// Wait for oneshot parent to transition to StateExited despite grandchild holding stdout
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := sup.Status("pipe-keeper-oneshot")
		if st.State == StateExited {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	st1, _ := sup.Status("pipe-keeper-oneshot")
	if st1.State != StateExited {
		t.Fatalf("expected pipe-keeper-oneshot to reach StateExited without hanging on grandchild pipe, got %s", st1.State)
	}
	// Clean up grandchild 1
	if rawPID, err := os.ReadFile(gcPidFile1); err == nil {
		if gcPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID))); err == nil && gcPID > 0 {
			_ = sendPlatformSignal(gcPID, 0, "SIGKILL", false)
		}
	}

	// Part 2: Long-running parent + grandchild in process group -> Stop() kills entire process group
	if !CurrentPlatformCapabilities().ProcessGroups {
		return
	}
	gcPidFile2 := filepath.Join(tmpDir, "gc2.pid")
	readyFile2 := filepath.Join(tmpDir, "tree.ready")
	spec2 := helperSpec("process-tree", "spawn-grandchild-pipe-keeper", map[string]string{
		"RAWGO_PM_GRANDCHILD_PID_FILE": gcPidFile2,
		"RAWGO_PM_READY_FILE":          readyFile2,
	})
	spec2.Signals.KillProcessGroup = true
	spec2.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           readyFile2,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}

	if err := sup.Register(spec2); err != nil {
		t.Fatalf("Register spec2: %v", err)
	}
	if err := sup.Start(ctx, "process-tree"); err != nil {
		t.Fatalf("Start spec2: %v", err)
	}

	rawGCPID, err := os.ReadFile(gcPidFile2)
	if err != nil {
		t.Fatalf("ReadFile grandchild PID: %v", err)
	}
	gcPID, err := strconv.Atoi(strings.TrimSpace(string(rawGCPID)))
	if err != nil || gcPID <= 0 {
		t.Fatalf("invalid grandchild PID %q", string(rawGCPID))
	}
	if !isPlatformPIDAlive(gcPID) {
		t.Fatalf("expected grandchild pid=%d to be alive while process-tree is running", gcPID)
	}

	if err := sup.Stop(ctx, "process-tree"); err != nil {
		t.Fatalf("Stop process-tree: %v", err)
	}
	// Give OS kernel a brief moment to reap the process group
	for range 20 {
		if !isPlatformPIDAlive(gcPID) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if isPlatformPIDAlive(gcPID) {
		_ = sendPlatformSignal(gcPID, 0, "SIGKILL", false)
		t.Fatalf("expected grandchild pid=%d to be terminated via process-group cleanup", gcPID)
	}
}

func TestCrashLoopBackoffAndStopCancelsBackoff(t *testing.T) {
	tmpDir := t.TempDir()
	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("crasher", "crash-immediately", nil)
	spec.RestartPolicy = RestartOnFailure
	spec.Backoff = BackoffPolicy{
		InitialDelay:        40 * time.Millisecond,
		MaxDelay:            80 * time.Millisecond,
		Multiplier:          1.5,
		JitterRatio:         0.05,
		MinUptimeReset:      5 * time.Second,
		MaxRestartsInWindow: 2,
		RestartWindow:       10 * time.Second,
	}

	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "crasher"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Wait for crasher to exhaust MaxRestartsInWindow (2) and enter StateCrashLoop
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := sup.Status("crasher")
		if st.State == StateCrashLoop {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	st, _ := sup.Status("crasher")
	if st.State != StateCrashLoop {
		t.Fatalf("expected StateCrashLoop, got %s (restarts=%d, lastExit=%d)", st.State, st.RestartCount, st.LastExitCode)
	}
	if st.LastExitCode != 42 {
		t.Fatalf("expected LastExitCode=42, got %d", st.LastExitCode)
	}
	hist, err := sup.RestartHistory("crasher")
	if err != nil || len(hist) < 2 {
		t.Fatalf("expected at least 2 restart history records, got %d (%v)", len(hist), err)
	}

	// Now test intentional Stop while in StateBackoff (with a long backoff delay)
	specSlow := helperSpec("slow-backoff", "crash-immediately", nil)
	specSlow.RestartPolicy = RestartAlways
	specSlow.Backoff = BackoffPolicy{
		InitialDelay:        5 * time.Second,
		MaxDelay:            10 * time.Second,
		Multiplier:          2.0,
		JitterRatio:         0.0,
		MinUptimeReset:      10 * time.Second,
		MaxRestartsInWindow: 10,
		RestartWindow:       time.Minute,
	}
	if err := sup.Register(specSlow); err != nil {
		t.Fatalf("Register slow-backoff: %v", err)
	}
	if err := sup.Start(ctx, "slow-backoff"); err != nil {
		t.Fatalf("Start slow-backoff: %v", err)
	}
	for range 40 {
		stSlow, _ := sup.Status("slow-backoff")
		if stSlow.State == StateBackoff {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := sup.Stop(ctx, "slow-backoff"); err != nil {
		t.Fatalf("Stop slow-backoff during StateBackoff: %v", err)
	}
	stSlow, _ := sup.Status("slow-backoff")
	if stSlow.State != StateStopped {
		t.Fatalf("expected StateStopped after stopping during StateBackoff, got %s", stSlow.State)
	}
}

func TestLivenessProbeSelfHealingRestart(t *testing.T) {
	tmpDir := t.TempDir()
	// Allocate a free ephemeral port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	var restartedEvent atomic.Bool
	sup, err := NewSupervisor(SupervisorConfig{
		StateDir: filepath.Join(tmpDir, "state"),
		Observer: func(ev LifecycleEvent) {
			if ev.EventType == "process.liveness_failed" || ev.EventType == "process.backoff_scheduled" {
				restartedEvent.Store(true)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("web-probe", "service-tcp", map[string]string{
		"RAWGO_PM_LISTEN_ADDR":          addr,
		"RAWGO_PM_FAIL_HEALTH_AFTER_MS": "140",
	})
	spec.RestartPolicy = RestartAlways
	spec.Backoff.InitialDelay = 30 * time.Millisecond
	spec.Backoff.MaxRestartsInWindow = 10
	spec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeHTTP,
		Target:           "http://" + addr + "/health",
		Interval:         25 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}
	spec.LivenessProbe = &ProbeSpec{
		Type:             ProbeHTTP,
		Target:           "http://" + addr + "/health",
		Interval:         35 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		FailureThreshold: 2,
	}

	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "web-probe"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st1, _ := sup.Status("web-probe")
	firstPID := st1.PID

	// Wait for liveness failure to kill and restart the process with a new PID
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if restartedEvent.Load() {
			st2, _ := sup.Status("web-probe")
			if st2.PID > 0 && st2.PID != firstPID {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !restartedEvent.Load() {
		t.Fatalf("expected liveness probe failure to trigger self-healing restart")
	}
}

func TestDependencyDAGWavesAndCycleDetection(t *testing.T) {
	// 1. Cycle detection
	cyclic := []ProcessSpec{
		{Name: "a", Command: "/bin/echo", DependsOn: []string{"b"}},
		{Name: "b", Command: "/bin/echo", DependsOn: []string{"c"}},
		{Name: "c", Command: "/bin/echo", DependsOn: []string{"a"}},
	}
	if _, err := ValidateSpecsAndTopologicalOrder(cyclic); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle, got %v", err)
	}

	// 2. Multi-wave topological execution: migrate (oneshot) -> cache (service) -> api (service)
	tmpDir := t.TempDir()
	orderLog := filepath.Join(tmpDir, "order.log")
	cacheReady := filepath.Join(tmpDir, "cache.ready")
	apiReady := filepath.Join(tmpDir, "api.ready")

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	migrateSpec := helperSpec("db-migrate", "oneshot-task", map[string]string{
		"RAWGO_PM_ORDER_LOG": orderLog,
		"RAWGO_PM_TASK_NAME": "db-migrate",
	})
	migrateSpec.Mode = ModeOneshot
	migrateSpec.RestartPolicy = RestartNever

	cacheSpec := helperSpec("cache", "service-file", map[string]string{
		"RAWGO_PM_READY_FILE": cacheReady,
	})
	cacheSpec.DependsOn = []string{"db-migrate"}
	cacheSpec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           cacheReady,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}

	apiSpec := helperSpec("api", "service-file", map[string]string{
		"RAWGO_PM_READY_FILE": apiReady,
	})
	apiSpec.DependsOn = []string{"cache"}
	apiSpec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           apiReady,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}

	for _, sp := range []ProcessSpec{apiSpec, cacheSpec, migrateSpec} {
		if err := sup.Register(sp); err != nil {
			t.Fatalf("Register %s: %v", sp.Name, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.StartAll(ctx); err != nil {
		t.Fatalf("StartAll: %v", err)
	}

	stMigrate, _ := sup.Status("db-migrate")
	stCache, _ := sup.Status("cache")
	stAPI, _ := sup.Status("api")
	if stMigrate.State != StateExited || stCache.State != StateReady || stAPI.State != StateReady {
		t.Fatalf("unexpected states after StartAll: migrate=%s cache=%s api=%s",
			stMigrate.State, stCache.State, stAPI.State)
	}

	if err := sup.StopAll(ctx); err != nil {
		t.Fatalf("StopAll: %v", err)
	}
}

func TestDynamicScalingAndRollingRestart(t *testing.T) {
	tmpDir := t.TempDir()
	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("worker-pool", "service-file", nil)
	spec.Instances = 1
	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "worker-pool"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Scale from 1 -> 3 instances
	if err := sup.Scale(ctx, "worker-pool", 3); err != nil {
		t.Fatalf("Scale to 3: %v", err)
	}
	list := sup.List()
	if len(list) != 3 {
		t.Fatalf("expected 3 instances after Scale(3), got %d", len(list))
	}
	oldPIDs := make(map[string]int)
	for _, st := range list {
		if st.State != StateReady || st.PID <= 0 {
			t.Fatalf("instance %s not ready: state=%s pid=%d", st.InstanceID, st.State, st.PID)
		}
		oldPIDs[st.InstanceID] = st.PID
	}

	// Rolling restart replaces all 3 instances one by one
	if err := sup.RollingRestart(ctx, "worker-pool"); err != nil {
		t.Fatalf("RollingRestart: %v", err)
	}
	for _, st := range sup.List() {
		if st.PID == oldPIDs[st.InstanceID] {
			t.Fatalf("expected instance %s to have a new PID after RollingRestart, still %d", st.InstanceID, st.PID)
		}
	}

	// Scale down from 3 -> 1 instance
	if err := sup.Scale(ctx, "worker-pool", 1); err != nil {
		t.Fatalf("Scale to 1: %v", err)
	}
	if got := len(sup.List()); got != 1 {
		t.Fatalf("expected 1 instance after Scale(1), got %d", got)
	}
}

func TestOutputCaptureLogRotationAndBackpressure(t *testing.T) {
	tmpDir := t.TempDir()
	stdoutFile := filepath.Join(tmpDir, "logs", "app.out.log")
	stderrFile := filepath.Join(tmpDir, "logs", "app.err.log")

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("logger-job", "flood-long-lines", nil)
	spec.Mode = ModeOneshot
	spec.RestartPolicy = RestartNever
	spec.Output = OutputPolicy{
		MaxBufferLines:   64,
		MaxBufferBytes:   64 * 1024,
		StdoutFile:       stdoutFile,
		StderrFile:       stderrFile,
		MaxFileSizeBytes: 1024,
		MaxRotatedFiles:  2,
	}

	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}

	sub, err := sup.SubscribeLogs("logger-job", 1, SlowConsumerDropOldest)
	if err != nil {
		t.Fatalf("SubscribeLogs: %v", err)
	}
	defer sub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "logger-job"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	for range 40 {
		st, _ := sup.Status("logger-job")
		if st.State == StateExited {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	outLogs, err := sup.Logs("logger-job", StreamStdout, 10)
	if err != nil || len(outLogs) == 0 {
		t.Fatalf("expected captured stdout logs, got %d (%v)", len(outLogs), err)
	}
	foundAfterHuge := false
	for _, entry := range outLogs {
		if entry.Line == "normal-after-huge" {
			foundAfterHuge = true
		}
	}
	if !foundAfterHuge {
		t.Fatalf("expected scanner to survive 130KiB line and capture normal-after-huge")
	}

	errLogs, err := sup.Logs("logger-job", StreamStderr, 10)
	if err != nil || len(errLogs) != 2 {
		t.Fatalf("expected 2 stderr log lines, got %d (%v)", len(errLogs), err)
	}

	// Verify rotated backup file was created because 130KiB+ output exceeded MaxFileSizeBytes=1024
	if _, err := os.Stat(stdoutFile + ".1"); err != nil {
		t.Fatalf("expected rotated stdout backup file %s.1 to exist: %v", stdoutFile, err)
	}
}

func TestStateStoreIntegrityAndOrphanReconciliation(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := NewStateStore(tmpDir)
	if err != nil {
		t.Fatalf("NewStateStore: %v", err)
	}

	spec := ProcessSpec{Name: "svc", Command: "/bin/sleep", Args: []string{"1"}}
	_ = spec.NormalizeAndValidate()
	cmdHash := spec.CommandFingerprint()
	id := ProcessIdentity{
		InstanceID:    "svc",
		InstanceToken: "lease-123",
		PID:           os.Getpid(),
		CommandHash:   cmdHash,
		StartedAt:     time.Now().UTC(),
	}
	if err := store.WriteInstanceLease(id); err != nil {
		t.Fatalf("WriteInstanceLease: %v", err)
	}
	if alive, verified := store.VerifyPersistedIdentity(id, cmdHash); !alive || !verified {
		t.Fatalf("VerifyPersistedIdentity for live self PID failed: alive=%v verified=%v", alive, verified)
	}

	// Tamper with lease token to simulate PID reuse by another process
	tampered := id
	tampered.InstanceToken = "different-token"
	if alive, verified := store.VerifyPersistedIdentity(tampered, cmdHash); !alive || verified {
		t.Fatalf("expected verified=false on mismatched lease token, got alive=%v verified=%v", alive, verified)
	}

	// Test StateStore Save and SHA-256 tamper detection
	err = store.Save(PersistedSupervisorSnapshot{
		Specs: map[string]ProcessSpec{"svc": spec},
		Instances: map[string]PersistedInstanceRecord{
			"svc": {InstanceID: "svc", TemplateName: "svc", State: StateRunning, Identity: id},
		},
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	snap, err := store.Load()
	if err != nil || len(snap.Instances) != 1 {
		t.Fatalf("Load: %v (instances=%d)", err, len(snap.Instances))
	}

	// Corrupt state file JSON
	stateFile := filepath.Join(tmpDir, "supervisor_state.json")
	raw, _ := os.ReadFile(stateFile)
	corrupted := bytes.Replace(raw, []byte(`"svc"`), []byte(`"bad"`), 1)
	_ = os.WriteFile(stateFile, corrupted, 0o600)
	if _, err := store.Load(); !errors.Is(err, ErrCorruptedState) {
		t.Fatalf("expected ErrCorruptedState when state file is modified, got %v", err)
	}
}

func TestControlServerClientAuthAndCLI(t *testing.T) {
	tmpDir := t.TempDir()
	readyFile := filepath.Join(tmpDir, "cli.ready")

	sup, err := NewSupervisor(SupervisorConfig{StateDir: filepath.Join(tmpDir, "state")})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer sup.Shutdown(context.Background())

	spec := helperSpec("cli-svc", "service-file", map[string]string{
		"RAWGO_PM_READY_FILE": readyFile,
		"API_SECRET_TOKEN":    "hidden-value",
	})
	spec.ReadinessProbe = &ProbeSpec{
		Type:             ProbeFile,
		Target:           readyFile,
		Interval:         20 * time.Millisecond,
		Timeout:          50 * time.Millisecond,
		SuccessThreshold: 1,
	}
	if err := sup.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Verify non-loopback address without token is rejected
	if _, err := NewControlServer(sup, ControlServerConfig{ListenAddr: "0.0.0.0:0"}); !errors.Is(err, ErrUnauthorizedControl) {
		t.Fatalf("expected ErrUnauthorizedControl for unauthenticated non-loopback bind, got %v", err)
	}

	// Start authenticated loopback TCP ControlServer
	srv, err := NewControlServer(sup, ControlServerConfig{
		ListenAddr: "127.0.0.1:0",
		AuthToken:  "pm-test-token-123",
	})
	if err != nil {
		t.Fatalf("NewControlServer: %v", err)
	}
	defer srv.Close(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Unauthenticated client must fail with ErrUnauthorizedControl
	unauthClient := NewTCPControlClient(srv.Addr(), "wrong-token")
	if _, err := unauthClient.List(ctx); !errors.Is(err, ErrUnauthorizedControl) {
		t.Fatalf("expected ErrUnauthorizedControl with wrong token, got %v", err)
	}

	// Authenticated client operations via RunCLI
	var stdout, stderr bytes.Buffer
	code := RunCLI(ctx, []string{"start", "cli-svc", "-addr", srv.Addr(), "-token", "pm-test-token-123"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("RunCLI start failed (code=%d): stderr=%s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(ctx, []string{"status", "cli-svc", "-addr", srv.Addr(), "-token", "pm-test-token-123", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("RunCLI status failed (code=%d): stderr=%s", code, stderr.String())
	}
	var st ProcessStatus
	if err := json.Unmarshal(stdout.Bytes(), &st); err != nil {
		t.Fatalf("Unmarshal status JSON: %v", err)
	}
	if st.State != StateReady || st.Spec.Env["API_SECRET_TOKEN"] != "[REDACTED]" {
		t.Fatalf("expected StateReady and redacted secret over control API, got state=%s secret=%q",
			st.State, st.Spec.Env["API_SECRET_TOKEN"])
	}

	// Test manifest validation CLI command
	manifestPath := filepath.Join(tmpDir, "manifest.json")
	manifestJSON, _ := json.Marshal(ManifestFile{
		Processes: []ProcessSpec{
			{Name: "db", Command: "/bin/echo", Args: []string{"db"}},
			{Name: "web", Command: "/bin/echo", Args: []string{"web"}, DependsOn: []string{"db"}},
		},
	})
	_ = os.WriteFile(manifestPath, manifestJSON, 0o600)

	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{"validate", "-config", manifestPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("RunCLI validate failed (code=%d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Wave 1: db") || !strings.Contains(stdout.String(), "Wave 2: web") {
		t.Fatalf("unexpected validate output:\n%s", stdout.String())
	}
}
