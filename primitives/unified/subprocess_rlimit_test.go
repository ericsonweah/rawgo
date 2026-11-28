package unified

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	isolatedWorkerHelperEnv     = "RAWGO_UNIFIED_ISOLATED_WORKER_HELPER"
	isolatedGrandchildHelperEnv = "RAWGO_UNIFIED_ISOLATED_GRANDCHILD_HELPER"
)

// TestSubprocessIsolatedGrandchildHelper acts as a non-cooperative grandchild process
// spawned by a worker during process-group isolation tests.
func TestSubprocessIsolatedGrandchildHelper(t *testing.T) {
	if os.Getenv(isolatedGrandchildHelperEnv) != "1" {
		return
	}
	signal.Ignore(os.Interrupt)
	// Notify parent worker over stdout that signal.Ignore is active and grandchild is running.
	_, _ = os.Stdout.Write([]byte("READY\n"))
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

// TestSubprocessIsolatedWorkerHelper serves as the warm RWKP worker entrypoint for v0.5.0
// OS resource-limit and isolation tests.
func TestSubprocessIsolatedWorkerHelper(t *testing.T) {
	if os.Getenv(isolatedWorkerHelperEnv) != "1" {
		return
	}

	err := RunSubprocessWorkerMain(DefaultMaxSubprocessPayloadBytes, func(_ context.Context, op string, payload []byte) ([]byte, error) {
		switch op {
		case "echo":
			out := make([]byte, len(payload))
			copy(out, payload)
			return out, nil

		case "pid":
			return []byte(strconv.Itoa(os.Getpid())), nil

		case "inspect_env":
			return []byte(os.Getenv(string(payload))), nil

		case "rlimit_report":
			rep, ok := LastAppliedWorkerRLimitReport()
			if !ok {
				return []byte("{}"), nil
			}
			return json.Marshal(rep)

		case "use_tempdir":
			dir := os.TempDir()
			for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
				if got := os.Getenv(k); got != dir {
					return nil, fmt.Errorf("expected %s=%q, got %q", k, dir, got)
				}
			}
			scratchPath := filepath.Join(dir, fmt.Sprintf("scratch-%d.tmp", os.Getpid()))
			if wErr := os.WriteFile(scratchPath, []byte("confined-scratch-payload"), 0o600); wErr != nil {
				return nil, wErr
			}
			if string(payload) == "hold" {
				time.Sleep(20 * time.Millisecond)
			}
			return []byte(dir), nil

		case "tempdir_and_spin":
			// Write a marker file containing this worker's os.TempDir() to payload path, then spin forever.
			markerFile := strings.TrimSpace(string(payload))
			dir := os.TempDir()
			if wErr := os.WriteFile(filepath.Join(dir, "timeout-scratch.tmp"), []byte("x"), 0o600); wErr != nil {
				return nil, wErr
			}
			if markerFile != "" {
				if wErr := os.WriteFile(markerFile, []byte(dir), 0o600); wErr != nil {
					return nil, wErr
				}
			}
			signal.Ignore(os.Interrupt)
			for {
				time.Sleep(50 * time.Millisecond)
			}

		case "spawn_grandchild_and_hang", "spawn_grandchild_worker_exits_on_sigint":
			pidRecordPath := strings.TrimSpace(string(payload))
			readyR, readyW, pErr := os.Pipe()
			if pErr != nil {
				return nil, pErr
			}
			gc := exec.Command(os.Args[0], "-test.run=^TestSubprocessIsolatedGrandchildHelper$")
			gc.Env = append(os.Environ(), isolatedGrandchildHelperEnv+"=1")
			gc.Stdout = readyW
			gc.Stderr = os.Stderr
			if sErr := gc.Start(); sErr != nil {
				_ = readyR.Close()
				_ = readyW.Close()
				return nil, sErr
			}
			_ = readyW.Close()

			var readyBuf [6]byte
			_, _ = readyR.Read(readyBuf[:])
			_ = readyR.Close()

			gcPID := gc.Process.Pid
			if wErr := os.WriteFile(pidRecordPath, []byte(strconv.Itoa(gcPID)), 0o600); wErr != nil {
				_ = gc.Process.Kill()
				return nil, wErr
			}

			if op == "spawn_grandchild_and_hang" {
				signal.Ignore(os.Interrupt)
				time.Sleep(30 * time.Second)
				return nil, nil
			}

			// Wait for SIGINT and exit the direct worker immediately while the grandchild
			// continues ignoring SIGINT inside the shared process group.
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, os.Interrupt)
			<-sigCh
			os.Exit(0)
			return nil, nil

		case "write_temp_file":
			n, pErr := strconv.Atoi(strings.TrimSpace(string(payload)))
			if pErr != nil || n < 0 {
				return nil, fmt.Errorf("invalid byte count %q", string(payload))
			}
			target := filepath.Join(os.TempDir(), fmt.Sprintf("rlimit-fsize-%d.bin", n))
			data := bytes.Repeat([]byte("F"), n)
			if wErr := os.WriteFile(target, data, 0o600); wErr != nil {
				return nil, wErr
			}
			return []byte(fmt.Sprintf("wrote:%d", n)), nil

		case "cpu_mem_work":
			// Allocate and touch 4 MiB across every 4 KiB page so OS resident memory (Maxrss)
			// is populated, and perform ~25ms of CPU SHA-256 rounds so rusage CPU time > 0.
			buf := make([]byte, 4<<20)
			for i := 0; i < len(buf); i += 4096 {
				buf[i] = byte(i>>12) ^ 0xA5
			}
			sum := sha256.Sum256(buf)
			deadline := time.Now().Add(25 * time.Millisecond)
			rounds := 0
			for time.Now().Before(deadline) || rounds < 64 {
				sum = sha256.Sum256(sum[:])
				buf[(rounds*4096)%len(buf)] ^= sum[0]
				rounds++
			}
			return sum[:8], nil

		default:
			return nil, fmt.Errorf("unknown isolated worker op %q", op)
		}
	})
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

func newIsolatedSubprocessTestConfig(rp SubprocessResourceProfile, extraEnv ...string) SubprocessPoolConfig {
	cfg := DefaultSubprocessPoolConfig(os.Args[0], "-test.run=^TestSubprocessIsolatedWorkerHelper$")
	cfg.Env = append([]string{isolatedWorkerHelperEnv + "=1"}, extraEnv...)
	cfg.ResourceProfile = rp
	cfg.MaxWorkers = 2
	cfg.PrewarmWorkers = 1
	cfg.MaxQueued = 4
	cfg.QueueTimeout = 200 * time.Millisecond
	cfg.TaskTimeout = 2 * time.Second
	cfg.GracePeriod = 30 * time.Millisecond
	return cfg
}

func TestSubprocessResourceProfileValidationAndVersion(t *testing.T) {
	if Version != "0.12.0" {
		t.Fatalf("expected Version 0.12.0, got %q", Version)
	}

	// MaxOpenFiles > 0 && < 16 must fail with ErrCodeInvalidConfig.
	badCfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		MaxOpenFiles: 8,
	})
	if _, err := NewSubprocessExecutionPool(badCfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for MaxOpenFiles=8, got %v", err)
	}
	if _, err := ApplySubprocessResourceLimits(SubprocessResourceProfile{MaxOpenFiles: 4}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig from ApplySubprocessResourceLimits(MaxOpenFiles=4), got %v", err)
	}

	// TempBaseDir pointing to an existing regular file must fail validation.
	regularFile := filepath.Join(t.TempDir(), "not-a-dir.txt")
	if err := os.WriteFile(regularFile, []byte("file"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	badTempCfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateTempDir: true,
		TempBaseDir:    regularFile,
	})
	if _, err := NewSubprocessExecutionPool(badTempCfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for file TempBaseDir, got %v", err)
	}
}

func TestSubprocessGrandchildProcessGroupPreemption(t *testing.T) {
	if !subprocessProcessGroupSupported() {
		t.Skipf("OS process-group signaling (-pgid) is unsupported on %s", runtime.GOOS)
	}

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         t.TempDir(),
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.TaskTimeout = 450 * time.Millisecond
	cfg.GracePeriod = 40 * time.Millisecond

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	for idx, op := range []string{"spawn_grandchild_and_hang", "spawn_grandchild_worker_exits_on_sigint"} {
		pidFile := filepath.Join(t.TempDir(), fmt.Sprintf("grandchild-%d.pid", idx))
		t0 := time.Now()
		_, execErr := pool.Execute(ctx, op, []byte(pidFile))
		elapsed := time.Since(t0)

		if !errors.Is(execErr, ErrSubprocessTaskTimedOut) {
			t.Fatalf("%s: expected ErrSubprocessTaskTimedOut, got %v", op, execErr)
		}
		if elapsed > 2500*time.Millisecond {
			t.Fatalf("%s: preemption took %v, expected bounded timeout near 490ms", op, elapsed)
		}

		rawPID, rErr := os.ReadFile(pidFile)
		if rErr != nil {
			t.Fatalf("%s: expected grandchild PID file, got %v", op, rErr)
		}
		gcPID, pErr := strconv.Atoi(strings.TrimSpace(string(rawPID)))
		if pErr != nil || gcPID <= 1 {
			t.Fatalf("%s: invalid grandchild PID %q (%v)", op, string(rawPID), pErr)
		}

		// Verify grandchild process is completely gone (Kill(gcPID, 0) == ESRCH -> !isProcessAlive).
		deadline := time.Now().Add(500 * time.Millisecond)
		for isProcessAlive(gcPID) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if isProcessAlive(gcPID) {
			t.Fatalf("%s: orphan grandchild PID %d survived process-group preemption!", op, gcPID)
		}
	}

	snap := pool.Snapshot()
	if !snap.ResourceTelemetry.ProcessGroupSupported {
		t.Fatalf("expected ProcessGroupSupported=true on %s", runtime.GOOS)
	}
	if snap.ResourceTelemetry.ProcessGroupKillsTotal < 2 {
		t.Fatalf("expected ProcessGroupKillsTotal >= 2, got %+v", snap.ResourceTelemetry)
	}

	// Verify replacement worker immediately serves subsequent requests cleanly.
	out, err := pool.Execute(ctx, "echo", []byte("pgid-clean-recovery"))
	if err != nil || string(out) != "pgid-clean-recovery" {
		t.Fatalf("expected clean worker recovery after -pgid kill, got out=%q err=%v", string(out), err)
	}
}

func TestSubprocessConfinedPerWorkerTempDirIsolationAndCleanup(t *testing.T) {
	baseTempDir := filepath.Join(t.TempDir(), "subproc-isolated-scratch")

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         baseTempDir,
	})
	cfg.MaxWorkers = 2
	cfg.PrewarmWorkers = 2
	cfg.MaxTasksPerWorker = 2
	cfg.TaskTimeout = 150 * time.Millisecond
	cfg.GracePeriod = 25 * time.Millisecond

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// 1. Run 1 task concurrently on each of the 2 prewarmed workers ("hold" keeps both workers
	// occupied simultaneously so each executes 1 task < MaxTasksPerWorker=2 without recycling yet).
	var wg sync.WaitGroup
	dirs := make([]string, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			out, e := pool.Execute(ctx, "use_tempdir", []byte("hold"))
			dirs[slot] = string(out)
			errs[slot] = e
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("use_tempdir #%d failed: %v", i, e)
		}
	}
	if dirs[0] == "" || dirs[1] == "" || dirs[0] == dirs[1] {
		t.Fatalf("expected 2 distinct per-worker temp directories, got %q and %q", dirs[0], dirs[1])
	}
	for _, d := range dirs {
		info, sErr := os.Stat(d)
		if sErr != nil || !info.IsDir() {
			t.Fatalf("expected live isolated directory %s, err=%v", d, sErr)
		}
		if runtime.GOOS != "windows" {
			if perm := info.Mode().Perm(); perm != 0o700 {
				t.Fatalf("expected 0700 permissions on %s, got %04o", d, perm)
			}
		}
	}

	// 2. Drive worker recycling (MaxTasksPerWorker: 2): run 2 more simultaneous tasks so both
	// initial workers hit 2 completed tasks, recycle, and delete dirs[0] and dirs[1].
	observedWorkerDirs := map[string]struct{}{
		dirs[0]: {},
		dirs[1]: {},
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, e := pool.Execute(ctx, "use_tempdir", []byte("hold"))
			if e == nil && len(out) > 0 {
				// Same dirs[0]/dirs[1] before recycle
				_ = out
			}
		}()
	}
	wg.Wait()

	snapMid := pool.Snapshot()
	if snapMid.RecycledWorkers < 2 {
		t.Fatalf("expected >= 2 recycled workers with MaxTasksPerWorker=2, got %+v", snapMid)
	}
	for _, initialDir := range dirs {
		if _, sErr := os.Stat(initialDir); !errors.Is(sErr, os.ErrNotExist) {
			t.Fatalf("expected recycled worker temp dir %q to be deleted immediately, stat err=%v", initialDir, sErr)
		}
	}

	// 3. Trigger a task timeout kill and verify the timed-out worker's temp dir is deleted immediately.
	markerPath := filepath.Join(t.TempDir(), "timed-out-worker-dir.txt")
	_, tErr := pool.Execute(ctx, "tempdir_and_spin", []byte(markerPath))
	if !errors.Is(tErr, ErrSubprocessTaskTimedOut) {
		t.Fatalf("expected ErrSubprocessTaskTimedOut, got %v", tErr)
	}
	timedOutDirBytes, rErr := os.ReadFile(markerPath)
	if rErr != nil {
		t.Fatalf("ReadFile(markerPath): %v", rErr)
	}
	timedOutDir := strings.TrimSpace(string(timedOutDirBytes))
	observedWorkerDirs[timedOutDir] = struct{}{}
	if _, sErr := os.Stat(timedOutDir); !errors.Is(sErr, os.ErrNotExist) {
		t.Fatalf("expected timed-out worker temp dir %q to be deleted immediately, stat err=%v", timedOutDir, sErr)
	}

	// 4. Shutdown pool and prove 100% of created temp dirs are deleted from disk!
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	if err := pool.Shutdown(shutCtx); err != nil {
		t.Fatalf("pool.Shutdown: %v", err)
	}

	for d := range observedWorkerDirs {
		if _, sErr := os.Stat(d); !errors.Is(sErr, os.ErrNotExist) {
			t.Fatalf("leaked worker temp dir after Shutdown: %q (err=%v)", d, sErr)
		}
	}
	remainingEntries, err := os.ReadDir(baseTempDir)
	if err != nil {
		t.Fatalf("ReadDir(baseTempDir) after Shutdown: %v", err)
	}
	if len(remainingEntries) != 0 {
		t.Fatalf("expected 0 remaining entries in TempBaseDir after Shutdown, got %d", len(remainingEntries))
	}

	snapFinal := pool.Snapshot()
	if snapFinal.ResourceTelemetry.CleanedTempDirsTotal < uint64(len(observedWorkerDirs)) ||
		snapFinal.ResourceTelemetry.CleanedTempDirsTotal != snapFinal.SpawnedWorkers {
		t.Fatalf("expected CleanedTempDirsTotal == SpawnedWorkers (%d) and >= %d, got %+v",
			snapFinal.SpawnedWorkers, len(observedWorkerDirs), snapFinal.ResourceTelemetry)
	}

	// 5. Also prove startup failure (missing binary) cleans up its provisioned temp dir immediately!
	failBaseDir := filepath.Join(t.TempDir(), "startup-fail-scratch")
	failCfg := DefaultSubprocessPoolConfig(filepath.Join(t.TempDir(), "missing-worker-binary"))
	failCfg.ResourceProfile = SubprocessResourceProfile{
		IsolateTempDir: true,
		TempBaseDir:    failBaseDir,
	}
	failPool, err := NewSubprocessExecutionPool(failCfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool(failCfg): %v", err)
	}
	if startErr := failPool.Start(ctx); startErr == nil {
		_ = failPool.Close()
		t.Fatalf("expected Start error for missing binary")
	}
	failRem, err := os.ReadDir(failBaseDir)
	if err != nil {
		t.Fatalf("ReadDir(failBaseDir): %v", err)
	}
	if len(failRem) != 0 || failPool.Snapshot().ResourceTelemetry.CleanedTempDirsTotal != 1 {
		t.Fatalf("expected startup-failure temp dir cleaned (entries=%d cleaned=%d)",
			len(failRem), failPool.Snapshot().ResourceTelemetry.CleanedTempDirsTotal)
	}
}

func TestSubprocessCleanEnvLeastPrivilegeSanitization(t *testing.T) {
	t.Setenv("RAWGO_TEST_HOST_SECRET", "top-secret-123")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret-key-xyz")
	t.Setenv("DATABASE_URL", "postgres://admin:supersecret@127.0.0.1:5432/prod")
	t.Setenv("TZ", "Pacific/Honolulu")
	t.Setenv("RAWGO_TEST_ALLOWED_VAR", "explicitly-allowlisted-val")

	cfg := newIsolatedSubprocessTestConfig(
		SubprocessResourceProfile{
			CleanEnv:       true,
			AllowedEnvKeys: []string{"PATH", "RAWGO_TEST_ALLOWED_VAR"},
		},
		"RAWGO_EXPLICIT_CFG_KEY=from-cfg-env-789",
	)
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// All non-allowlisted parent secrets (including TZ which MinimalEnv normally keeps) MUST be empty!
	for _, secretKey := range []string{"RAWGO_TEST_HOST_SECRET", "AWS_SECRET_ACCESS_KEY", "DATABASE_URL", "TZ"} {
		got, err := pool.Execute(ctx, "inspect_env", []byte(secretKey))
		if err != nil {
			t.Fatalf("inspect_env(%s): %v", secretKey, err)
		}
		if len(got) != 0 {
			t.Fatalf("CleanEnv=true leaked parent env %s=%q", secretKey, string(got))
		}
	}

	// Allowlisted key from AllowedEnvKeys MUST be preserved.
	allowedVal, err := pool.Execute(ctx, "inspect_env", []byte("RAWGO_TEST_ALLOWED_VAR"))
	if err != nil {
		t.Fatalf("inspect_env(RAWGO_TEST_ALLOWED_VAR): %v", err)
	}
	if string(allowedVal) != "explicitly-allowlisted-val" {
		t.Fatalf("expected RAWGO_TEST_ALLOWED_VAR='explicitly-allowlisted-val', got %q", string(allowedVal))
	}

	// Explicit cfg.Env entry MUST be delivered.
	explicitVal, err := pool.Execute(ctx, "inspect_env", []byte("RAWGO_EXPLICIT_CFG_KEY"))
	if err != nil {
		t.Fatalf("inspect_env(RAWGO_EXPLICIT_CFG_KEY): %v", err)
	}
	if string(explicitVal) != "from-cfg-env-789" {
		t.Fatalf("expected RAWGO_EXPLICIT_CFG_KEY='from-cfg-env-789', got %q", string(explicitVal))
	}

	// Backwards compatibility: CleanEnv=false && MinimalEnv=false preserves os.Environ() + cfg.Env.
	legacyCfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{CleanEnv: false}, "RAWGO_EXPLICIT_LEGACY=ok-1")
	legacyCfg.MinimalEnv = false
	legacyCfg.MaxWorkers = 1
	legacyCfg.PrewarmWorkers = 1
	legacyPool, err := NewSubprocessExecutionPool(legacyCfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool(legacyCfg): %v", err)
	}
	if err := legacyPool.Start(ctx); err != nil {
		t.Fatalf("legacyPool.Start: %v", err)
	}
	defer legacyPool.Close()

	inheritedVal, err := legacyPool.Execute(ctx, "inspect_env", []byte("RAWGO_TEST_HOST_SECRET"))
	if err != nil || string(inheritedVal) != "top-secret-123" {
		t.Fatalf("expected CleanEnv=false && MinimalEnv=false to inherit parent env, got %q (err=%v)", string(inheritedVal), err)
	}
}

func TestSubprocessChildOSRLimitEnforcement(t *testing.T) {
	if !subprocessRLimitSupported() {
		t.Skipf("OS setrlimit enforcement is unsupported on %s", runtime.GOOS)
	}

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         t.TempDir(),
		CleanEnv:            true,
		AllowedEnvKeys:      []string{"PATH"},
		MaxCPUTimeSeconds:   30,
		MaxFileSizeBytes:    4096,
		MaxOpenFiles:        128,
		MaxDataSegBytes:     4 << 30, // 4 GiB accommodates Linux ThreadSanitizer (-race) internal mmap arenas while exercising setrlimit(RLIMIT_DATA)
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// 1. Inspect the worker's applied RLimit report (proves RLIMIT_DATA EINVAL on Darwin does not crash startup!).
	rawRep, err := pool.Execute(ctx, "rlimit_report", nil)
	if err != nil {
		t.Fatalf("rlimit_report: %v", err)
	}
	var rep SubprocessRLimitReport
	if err := json.Unmarshal(rawRep, &rep); err != nil {
		t.Fatalf("Unmarshal RLimitReport (%s): %v", string(rawRep), err)
	}
	if !rep.Supported {
		t.Fatalf("expected RLimitReport.Supported=true on %s", runtime.GOOS)
	}
	appliedSet := make(map[string]bool, len(rep.AppliedRLimits))
	for _, r := range rep.AppliedRLimits {
		appliedSet[r] = true
	}
	for _, required := range []string{"RLIMIT_CPU", "RLIMIT_FSIZE", "RLIMIT_NOFILE"} {
		if !appliedSet[required] {
			t.Fatalf("expected %s in AppliedRLimits, got report=%+v", required, rep)
		}
	}

	// 2. Writing a 2048-byte file (<= MaxFileSizeBytes=4096) MUST succeed!
	okOut, err := pool.Execute(ctx, "write_temp_file", []byte("2048"))
	if err != nil || string(okOut) != "wrote:2048" {
		t.Fatalf("expected 2048-byte write to succeed under MaxFileSizeBytes=4096, got out=%q err=%v", string(okOut), err)
	}

	// 3. Attempting to write a 65536-byte file (> MaxFileSizeBytes=4096) MUST fail (EFBIG / SIGXFSZ)
	// without corrupting the parent supervisor!
	_, overErr := pool.Execute(ctx, "write_temp_file", []byte("65536"))
	if overErr == nil {
		t.Fatalf("expected 65536-byte write to fail under MaxFileSizeBytes=4096, but it succeeded")
	}

	// 4. Parent supervisor and worker pool MUST remain healthy and uncorrupted right after!
	afterOut, err := pool.Execute(ctx, "write_temp_file", []byte("1024"))
	if err != nil || string(afterOut) != "wrote:1024" {
		t.Fatalf("expected post-EFBIG 1024-byte write to succeed cleanly, got out=%q err=%v", string(afterOut), err)
	}
}

func TestSubprocessOSRusageTelemetryAccumulation(t *testing.T) {
	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         t.TempDir(),
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.MaxTasksPerWorker = 2

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// Task #1: perform CPU + 4 MiB resident memory work.
	if _, err := pool.Execute(ctx, "cpu_mem_work", nil); err != nil {
		t.Fatalf("cpu_mem_work: %v", err)
	}
	// Task #2: triggers deterministic worker recycle (MaxTasksPerWorker=2) and cmd.Wait() rusage extraction!
	if _, err := pool.Execute(ctx, "pid", nil); err != nil {
		t.Fatalf("pid (recycle trigger): %v", err)
	}

	snap := pool.Snapshot()
	if snap.RecycledWorkers < 1 {
		t.Fatalf("expected RecycledWorkers >= 1, got %+v", snap)
	}
	tel := snap.ResourceTelemetry
	if tel.TotalUserCPUMicros+tel.TotalSystemCPUMicros == 0 {
		t.Fatalf("expected TotalUserCPUMicros + TotalSystemCPUMicros > 0 after worker reap, got %+v", tel)
	}
	if subprocessRLimitSupported() {
		if tel.PeakWorkerMaxRSSBytes == 0 {
			t.Fatalf("expected PeakWorkerMaxRSSBytes > 0 on %s after worker reap, got %+v", runtime.GOOS, tel)
		}
		if tel.PeakWorkerMaxRSSBytes < 1<<20 {
			t.Fatalf("expected normalized PeakWorkerMaxRSSBytes >= 1 MiB after touching 4 MiB, got %d bytes", tel.PeakWorkerMaxRSSBytes)
		}
	}
	t.Logf("rusage telemetry: user_us=%d sys_us=%d peak_rss_bytes=%d cleaned_tmp=%d",
		tel.TotalUserCPUMicros, tel.TotalSystemCPUMicros, tel.PeakWorkerMaxRSSBytes, tel.CleanedTempDirsTotal)
}

func BenchmarkSubprocessIsolatedProfileRoundTrip(b *testing.B) {
	baseDir := b.TempDir()
	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         baseDir,
		CleanEnv:            true,
		AllowedEnvKeys:      []string{"PATH"},
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.TaskTimeout = 5 * time.Second

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		b.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		b.Fatalf("pool.Start: %v", err)
	}
	b.Cleanup(func() {
		_ = pool.Close()
	})

	payload := bytes.Repeat([]byte("rawgo-isolated-frame"), 8) // 160 bytes
	if out, err := pool.Execute(ctx, "echo", payload); err != nil || !bytes.Equal(out, payload) {
		b.Fatalf("warmup Execute failed: err=%v", err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload) * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := pool.Execute(ctx, "echo", payload)
		if err != nil || len(out) != len(payload) {
			b.Fatalf("Execute failed at iter %d: %v", i, err)
		}
	}
	b.StopTimer()
}
