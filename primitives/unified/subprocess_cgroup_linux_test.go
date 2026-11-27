//go:build linux

package unified

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// resolveWritableLiveCgroupV2Mount discovers a writable Linux cgroup v2 mount/slice for live
// kernel qualification when RAWGO_CGROUPV2_LIVE_ROOT is supplied (e.g. via `systemd-run --scope -p Delegate=yes`
// in CI/qualification) or when running as root on a cgroup v2 host.
func resolveWritableLiveCgroupV2Mount(t *testing.T) (mountRoot string, slicePath string, ok bool) {
	t.Helper()
	if customRoot := strings.TrimSpace(os.Getenv("RAWGO_CGROUPV2_LIVE_ROOT")); customRoot != "" {
		probe := ProbeLinuxCgroupV2Hierarchy(customRoot)
		if probe.Available && probe.DelegatedWritable {
			return customRoot, "rawgo-live-qual", true
		}
		t.Fatalf("RAWGO_CGROUPV2_LIVE_ROOT=%q was set explicitly, but probe reported not writable/available: %+v", customRoot, probe)
	}

	// Check current process's cgroup v2 path via /proc/self/cgroup ("0::/<path>").
	rawSelf, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", "", false
	}
	for _, line := range strings.Split(string(rawSelf), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "0::") {
			continue
		}
		rel := strings.TrimPrefix(line, "0::")
		rel = strings.TrimPrefix(rel, "/")
		// Note: on Linux cgroup v2 ("no internal processes"), we cannot create a child cgroup inside
		// the exact non-root leaf holding our own PID unless we create a sibling slice under its parent!
		parentRel := filepath.Dir(rel)
		if parentRel == "." {
			parentRel = ""
		}
		candidateRoot := filepath.Join(DefaultCgroupV2MountRoot, parentRel)
		probe := ProbeLinuxCgroupV2Hierarchy(candidateRoot)
		if !probe.Available {
			return "", "", false
		}
		testSlice := filepath.Join(candidateRoot, "rawgo-qual-probe.slice")
		if mErr := os.Mkdir(testSlice, 0o755); mErr == nil {
			_ = os.Remove(testSlice)
			return candidateRoot, "rawgo-live.slice/workers", true
		}
	}
	return "", "", false
}

func TestLinuxLiveKernelCgroupV2StrictEnforceLifecycle(t *testing.T) {
	mountRoot, slicePath, ok := resolveWritableLiveCgroupV2Mount(t)
	if !ok {
		t.Skip("skipping live kernel cgroup v2 StrictEnforce test: unprivileged user without delegated cgroup v2 slice (run via systemd-run --scope -p Delegate=yes or root)")
	}

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		CgroupV2: &SubprocessCgroupV2Config{
			MountRoot:       mountRoot,
			SlicePath:       slicePath,
			MemoryHighBytes: 96 << 20,
			MemoryMaxBytes:  128 << 20,
			CPUQuotaMicros:  80000,
			CPUPeriodMicros: 100000,
			PidsMax:         64,
			StrictEnforce:   true,
		},
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start(StrictEnforce=true on live Linux cgroup v2): %v", err)
	}
	defer pool.Close()

	pidBytes, err := pool.Execute(ctx, "pid", nil)
	if err != nil {
		t.Fatalf("Execute(pid): %v", err)
	}
	workerPID := strings.TrimSpace(string(pidBytes))

	snap := pool.Snapshot()
	if !snap.ResourceTelemetry.CgroupApplied || snap.ResourceTelemetry.CgroupLeafDir == "" {
		t.Fatalf("expected live CgroupApplied=true, got %+v", snap.ResourceTelemetry)
	}
	leafDir := snap.ResourceTelemetry.CgroupLeafDir

	// Verify Linux kernel /proc/<workerPID>/cgroup places worker inside our leaf directory!
	procCg, err := os.ReadFile(filepath.Join("/proc", workerPID, "cgroup"))
	if err != nil {
		t.Fatalf("ReadFile(/proc/%s/cgroup): %v", workerPID, err)
	}
	leafBase := filepath.Base(leafDir)
	if !strings.Contains(string(procCg), leafBase) {
		t.Fatalf("expected /proc/%s/cgroup (%q) to contain leaf %q", workerPID, strings.TrimSpace(string(procCg)), leafBase)
	}

	if err := pool.Close(); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if _, sErr := os.Stat(leafDir); !os.IsNotExist(sErr) {
		t.Fatalf("expected live cgroup v2 leaf %q removed via rmdir on Close(), stat err=%v", leafDir, sErr)
	}
}
