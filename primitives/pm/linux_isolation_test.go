package pm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLinuxIsolationFailClosedAndCgroupV2SliceAttachment(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sup, err := NewSupervisor(SupervisorConfig{})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer func() { _ = sup.Shutdown(context.Background()) }()

	if runtime.GOOS != "linux" {
		if err := sup.Register(ProcessSpec{
			Name:    "ns-fail-closed",
			Command: os.Args[0],
			Args:    []string{"-test.run=^TestHelperProcess$"},
			Mode:    ModeOneshot,
			LinuxIsolation: &LinuxIsolationConfig{
				UnsharePID:  true,
				UnshareUser: true,
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}
		err = sup.Start(ctx, "ns-fail-closed")
		if !errors.Is(err, ErrLinuxIsolationUnsupported) {
			t.Fatalf("expected ErrLinuxIsolationUnsupported on %s, got %v", runtime.GOOS, err)
		}
	}

	// Verify cgroup v2 slice PID attachment works deterministically when CgroupV2SliceDir is provided
	cgDir := filepath.Join(t.TempDir(), "rawx.slice", "tenant-a")
	if err := sup.Register(ProcessSpec{
		Name:    "cg-attached-oneshot",
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$"},
		Mode:    ModeOneshot,
		LinuxIsolation: &LinuxIsolationConfig{
			CgroupV2SliceDir: cgDir,
		},
	}); err != nil {
		t.Fatalf("Register cg-attached-oneshot: %v", err)
	}
	if err := sup.Start(ctx, "cg-attached-oneshot"); err != nil {
		t.Fatalf("Start cg-attached-oneshot: %v", err)
	}
	procsBytes, err := os.ReadFile(filepath.Join(cgDir, "cgroup.procs"))
	if err != nil {
		t.Fatalf("expected cgroup.procs written: %v", err)
	}
	pidVal, convErr := strconv.Atoi(strings.TrimSpace(string(procsBytes)))
	if convErr != nil || pidVal <= 0 {
		t.Fatalf("expected valid positive PID in cgroup.procs, got %q (%v)", procsBytes, convErr)
	}
}
