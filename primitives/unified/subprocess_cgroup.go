package unified

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultCgroupV2MountRoot is the standard Linux unified cgroup v2 mount point.
	DefaultCgroupV2MountRoot = "/sys/fs/cgroup"

	// DefaultCgroupV2CPUPeriodMicros is the default CFS period (100ms) written to cpu.max.
	DefaultCgroupV2CPUPeriodMicros int64 = 100000
)

// SubprocessCgroupV2Config configures opt-in Linux cgroup v2 resource ceilings for warm
// worker processes managed by SubprocessExecutionPool.
type SubprocessCgroupV2Config struct {
	// MountRoot is the unified cgroup v2 hierarchy root (defaults to "/sys/fs/cgroup").
	MountRoot string `json:"mount_root,omitempty"`

	// SlicePath is the relative cgroup slice directory under MountRoot
	// (e.g. "rawgo.slice/workers"). Per-worker leaf directories are created at
	// <MountRoot>/<SlicePath>/worker-<seq>-<pid>.
	SlicePath string `json:"slice_path,omitempty"`

	// MemoryMaxBytes writes "<bytes>" to memory.max when > 0.
	MemoryMaxBytes int64 `json:"memory_max_bytes,omitempty"`

	// MemorySwapMaxZero writes "0" to memory.swap.max when true.
	MemorySwapMaxZero bool `json:"memory_swap_max_zero,omitempty"`

	// CPUQuotaMicros and CPUPeriodMicros write "<quota> <period>" to cpu.max when CPUQuotaMicros > 0
	// (CPUPeriodMicros defaults to 100000 when <= 0).
	CPUQuotaMicros  int64 `json:"cpu_quota_micros,omitempty"`
	CPUPeriodMicros int64 `json:"cpu_period_micros,omitempty"`

	// PidsMax writes "<max>" to pids.max when > 0.
	PidsMax int64 `json:"pids_max,omitempty"`

	// StrictEnforce fails closed with ErrCgroupV2Unavailable when <MountRoot>/cgroup.controllers
	// does not exist (e.g. non-Linux hosts or legacy cgroup v1) or when cgroup file enrollment fails.
	// When false, the pool records CgroupApplied: false and continues with portable RLimit/PGID/TMPDIR isolation.
	StrictEnforce bool `json:"strict_enforce,omitempty"`
}

// SubprocessWorkerResourceStats captures per-worker OS isolation, rusage, and cgroup v2
// metrics for a live or reaped worker process.
type SubprocessWorkerResourceStats struct {
	WorkerID              uint64 `json:"worker_id"`
	PID                   int    `json:"pid"`
	PGID                  int    `json:"pgid,omitempty"`
	TempDir               string `json:"temp_dir,omitempty"`
	UserCPUMicros         uint64 `json:"user_cpu_micros,omitempty"`
	SystemCPUMicros       uint64 `json:"system_cpu_micros,omitempty"`
	MaxRSSBytes           uint64 `json:"max_rss_bytes,omitempty"`
	CgroupApplied         bool   `json:"cgroup_applied"`
	CgroupLeafDir         string `json:"cgroup_leaf_dir,omitempty"`
	CgroupMemoryPeakBytes int64  `json:"cgroup_memory_peak_bytes,omitempty"`
}

// Validate checks SubprocessCgroupV2Config bounds and prevents relative path traversal in SlicePath.
func (cg *SubprocessCgroupV2Config) Validate() error {
	if cg == nil {
		return nil
	}
	if strings.IndexByte(cg.MountRoot, 0) >= 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.MountRoot contains NUL byte",
		}
	}
	if strings.IndexByte(cg.SlicePath, 0) >= 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.SlicePath contains NUL byte",
		}
	}
	if slice := strings.TrimSpace(cg.SlicePath); slice != "" {
		if filepath.IsAbs(slice) || strings.HasPrefix(slice, "/") || strings.HasPrefix(slice, "\\") {
			return &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   fmt.Sprintf("SubprocessCgroupV2Config.SlicePath %q must be relative to MountRoot", cg.SlicePath),
			}
		}
		norm := strings.ReplaceAll(slice, "\\", "/")
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return &UnifiedError{
					Code:      ErrCodeInvalidConfig,
					Transport: "subprocess",
					Message:   fmt.Sprintf("SubprocessCgroupV2Config.SlicePath %q must not contain '..' traversal segments", cg.SlicePath),
				}
			}
		}
	}
	if cg.MemoryMaxBytes < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.MemoryMaxBytes cannot be negative",
		}
	}
	if cg.CPUQuotaMicros < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.CPUQuotaMicros cannot be negative",
		}
	}
	if cg.CPUPeriodMicros < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.CPUPeriodMicros cannot be negative",
		}
	}
	if cg.PidsMax < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.PidsMax cannot be negative",
		}
	}
	return nil
}

func cloneSubprocessCgroupV2Config(cg *SubprocessCgroupV2Config, applyDefaults bool) *SubprocessCgroupV2Config {
	if cg == nil {
		return nil
	}
	cp := *cg
	cp.MountRoot = strings.TrimSpace(cp.MountRoot)
	cp.SlicePath = strings.TrimSpace(cp.SlicePath)
	if applyDefaults {
		if cp.MountRoot == "" {
			cp.MountRoot = DefaultCgroupV2MountRoot
		}
		if cp.CPUQuotaMicros > 0 && cp.CPUPeriodMicros <= 0 {
			cp.CPUPeriodMicros = DefaultCgroupV2CPUPeriodMicros
		}
	}
	return &cp
}

func resolveCgroupV2MountRoot(cg *SubprocessCgroupV2Config) string {
	if cg == nil {
		return DefaultCgroupV2MountRoot
	}
	root := strings.TrimSpace(cg.MountRoot)
	if root == "" {
		return DefaultCgroupV2MountRoot
	}
	return root
}

func probeCgroupV2Available(cg *SubprocessCgroupV2Config) (string, bool) {
	mountRoot := resolveCgroupV2MountRoot(cg)
	controllersPath := filepath.Join(mountRoot, "cgroup.controllers")
	info, err := os.Stat(controllersPath)
	if err != nil || info.IsDir() {
		return mountRoot, false
	}
	return mountRoot, true
}

func validateCgroupV2AvailabilityOnStart(cg *SubprocessCgroupV2Config) error {
	if cg == nil {
		return nil
	}
	mountRoot, available := probeCgroupV2Available(cg)
	if !available && cg.StrictEnforce {
		return &UnifiedError{
			Code:      ErrCodeCgroupV2Unavailable,
			Transport: "subprocess",
			Message:   fmt.Sprintf("cgroup v2 hierarchy unavailable at %q (missing cgroup.controllers)", mountRoot),
			Cause:     ErrCgroupV2Unavailable,
		}
	}
	return nil
}

func enableParentSubtreeControllersBestEffort(mountRoot, slicePath string, cg *SubprocessCgroupV2Config) {
	if cg == nil {
		return
	}
	var controllers []string
	if cg.MemoryMaxBytes > 0 || cg.MemorySwapMaxZero {
		controllers = append(controllers, "+memory")
	}
	if cg.CPUQuotaMicros > 0 {
		controllers = append(controllers, "+cpu")
	}
	if cg.PidsMax > 0 {
		controllers = append(controllers, "+pids")
	}
	if len(controllers) == 0 {
		return
	}
	directive := []byte(strings.Join(controllers, " "))

	tryWriteSubtree := func(dir string) {
		sc := filepath.Join(dir, "cgroup.subtree_control")
		if info, err := os.Stat(sc); err == nil && !info.IsDir() {
			_ = os.WriteFile(sc, directive, 0o644)
		}
	}

	tryWriteSubtree(mountRoot)
	norm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(slicePath), "\\", "/"), "/")
	if norm == "" {
		return
	}
	cur := mountRoot
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		tryWriteSubtree(cur)
	}
}

func enrollSubprocessWorkerCgroupV2(cg *SubprocessCgroupV2Config, workerSeq uint64, pid int) (string, bool, error) {
	if cg == nil {
		return "", false, nil
	}
	mountRoot, available := probeCgroupV2Available(cg)
	if !available {
		if cg.StrictEnforce {
			return "", false, &UnifiedError{
				Code:      ErrCodeCgroupV2Unavailable,
				Transport: "subprocess",
				Message:   fmt.Sprintf("cgroup v2 hierarchy unavailable at %q (missing cgroup.controllers)", mountRoot),
				Cause:     ErrCgroupV2Unavailable,
			}
		}
		return "", false, nil
	}

	parentDir := mountRoot
	normSlice := strings.Trim(strings.ReplaceAll(strings.TrimSpace(cg.SlicePath), "\\", "/"), "/")
	if normSlice != "" {
		parentDir = filepath.Join(mountRoot, filepath.FromSlash(normSlice))
	}
	leafDir := filepath.Join(parentDir, fmt.Sprintf("worker-%d-%d", workerSeq, pid))

	if err := os.MkdirAll(leafDir, 0o755); err != nil {
		if cg.StrictEnforce {
			return "", false, &UnifiedError{
				Code:      ErrCodeCgroupV2Unavailable,
				Transport: "subprocess",
				Message:   fmt.Sprintf("failed creating cgroup v2 leaf directory %q: %v", leafDir, err),
				Cause:     ErrCgroupV2Unavailable,
			}
		}
		return "", false, nil
	}

	enableParentSubtreeControllersBestEffort(mountRoot, normSlice, cg)

	writeControl := func(filename, value string) error {
		return os.WriteFile(filepath.Join(leafDir, filename), []byte(value), 0o644)
	}

	var enrollErr error
	if cg.MemoryMaxBytes > 0 {
		enrollErr = writeControl("memory.max", strconv.FormatInt(cg.MemoryMaxBytes, 10))
	}
	if enrollErr == nil && cg.MemorySwapMaxZero {
		enrollErr = writeControl("memory.swap.max", "0")
	}
	if enrollErr == nil && cg.CPUQuotaMicros > 0 {
		period := cg.CPUPeriodMicros
		if period <= 0 {
			period = DefaultCgroupV2CPUPeriodMicros
		}
		enrollErr = writeControl("cpu.max", fmt.Sprintf("%d %d", cg.CPUQuotaMicros, period))
	}
	if enrollErr == nil && cg.PidsMax > 0 {
		enrollErr = writeControl("pids.max", strconv.FormatInt(cg.PidsMax, 10))
	}
	if enrollErr == nil {
		enrollErr = writeControl("cgroup.procs", strconv.Itoa(pid))
	}

	if enrollErr != nil {
		removeCgroupLeafDir(leafDir)
		if cg.StrictEnforce {
			return "", false, &UnifiedError{
				Code:      ErrCodeCgroupV2Unavailable,
				Transport: "subprocess",
				Message:   fmt.Sprintf("failed enrolling worker pid %d into cgroup v2 leaf %q: %v", pid, leafDir, enrollErr),
				Cause:     ErrCgroupV2Unavailable,
			}
		}
		return "", false, nil
	}

	return leafDir, true, nil
}

func readCgroupMemoryPeakBytes(leafDir string) int64 {
	if leafDir == "" {
		return 0
	}
	for _, candidate := range []string{"memory.peak", "memory.current"} {
		raw, err := os.ReadFile(filepath.Join(leafDir, candidate))
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "max" {
			continue
		}
		val, pErr := strconv.ParseInt(trimmed, 10, 64)
		if pErr == nil && val >= 0 {
			return val
		}
	}
	return 0
}

func removeCgroupLeafDir(leafDir string) {
	if leafDir == "" {
		return
	}
	// On real Linux cgroup2 filesystems, os.Remove invokes rmdir(2) directly once all
	// processes in cgroup.procs have exited (retry briefly in case kernel task drain lags Wait).
	for attempt := 0; attempt < 5; attempt++ {
		err := os.Remove(leafDir)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Fallback for synthetic test hierarchies on regular filesystems (e.g. t.TempDir() on
	// macOS/Linux/Windows) where written control files are ordinary directory entries.
	if _, statErr := os.Stat(leafDir); statErr == nil {
		_ = os.RemoveAll(leafDir)
	}
}

func teardownSubprocessWorkerCgroupV2(leafDir string) int64 {
	if leafDir == "" {
		return 0
	}
	peak := readCgroupMemoryPeakBytes(leafDir)
	removeCgroupLeafDir(leafDir)
	return peak
}
