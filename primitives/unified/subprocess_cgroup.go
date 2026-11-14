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

	// MemoryHighBytes writes "<bytes>" to memory.high (soft throttle threshold) when > 0.
	MemoryHighBytes int64 `json:"memory_high_bytes,omitempty"`

	// MemoryMaxBytes writes "<bytes>" to memory.max (hard OOM ceiling) when > 0.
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

// CgroupV2ProbeReport summarizes host or synthetic Linux cgroup v2 controller availability
// and delegation readiness at a given mount root.
type CgroupV2ProbeReport struct {
	MountRoot           string   `json:"mount_root"`
	Available           bool     `json:"available"`
	Controllers         []string `json:"controllers,omitempty"`
	SubtreeControllers  []string `json:"subtree_controllers,omitempty"`
	DelegatedWritable   bool     `json:"delegated_writable"`
	CgroupKillSupported bool     `json:"cgroup_kill_supported"`
}

// CgroupV2LeafMetrics captures parsed pressure, throttling, peak memory, and OOM counters
// from a worker's cgroup v2 leaf control files (memory.peak/current, memory.events, cpu.stat, pids.events).
type CgroupV2LeafMetrics struct {
	MemoryPeakBytes     int64  `json:"memory_peak_bytes,omitempty"`
	MemoryHighEvents    uint64 `json:"memory_high_events,omitempty"`
	MemoryMaxEvents     uint64 `json:"memory_max_events,omitempty"`
	OOMEvents           uint64 `json:"oom_events,omitempty"`
	OOMKillEvents       uint64 `json:"oom_kill_events,omitempty"`
	CPUUsageMicros      uint64 `json:"cpu_usage_micros,omitempty"`
	CPUThrottledPeriods uint64 `json:"cpu_throttled_periods,omitempty"`
	CPUThrottledMicros  uint64 `json:"cpu_throttled_micros,omitempty"`
	PidsMaxEvents       uint64 `json:"pids_max_events,omitempty"`
}

// SubprocessWorkerResourceStats captures per-worker OS isolation, rusage, and cgroup v2
// metrics for a live or reaped worker process.
type SubprocessWorkerResourceStats struct {
	WorkerID                  uint64 `json:"worker_id"`
	PID                       int    `json:"pid"`
	PGID                      int    `json:"pgid,omitempty"`
	TempDir                   string `json:"temp_dir,omitempty"`
	UserCPUMicros             uint64 `json:"user_cpu_micros,omitempty"`
	SystemCPUMicros           uint64 `json:"system_cpu_micros,omitempty"`
	MaxRSSBytes               uint64 `json:"max_rss_bytes,omitempty"`
	CgroupApplied             bool   `json:"cgroup_applied"`
	CgroupLeafDir             string `json:"cgroup_leaf_dir,omitempty"`
	CgroupMemoryPeakBytes     int64  `json:"cgroup_memory_peak_bytes,omitempty"`
	CgroupMemoryHighEvents    uint64 `json:"cgroup_memory_high_events,omitempty"`
	CgroupMemoryMaxEvents     uint64 `json:"cgroup_memory_max_events,omitempty"`
	CgroupOOMEvents           uint64 `json:"cgroup_oom_events,omitempty"`
	CgroupOOMKillEvents       uint64 `json:"cgroup_oom_kill_events,omitempty"`
	CgroupCPUUsageMicros      uint64 `json:"cgroup_cpu_usage_micros,omitempty"`
	CgroupCPUThrottledPeriods uint64 `json:"cgroup_cpu_throttled_periods,omitempty"`
	CgroupCPUThrottledMicros  uint64 `json:"cgroup_cpu_throttled_micros,omitempty"`
	CgroupPidsMaxEvents       uint64 `json:"cgroup_pids_max_events,omitempty"`
	CgroupKillUsed            bool   `json:"cgroup_kill_used,omitempty"`
}

// ProbeLinuxCgroupV2Hierarchy inspects mountRoot (defaulting to "/sys/fs/cgroup") and reports
// unified cgroup v2 controller availability, active subtree_control controllers, write delegation,
// and Linux 5.14+ cgroup.kill presence without mutating the hierarchy.
func ProbeLinuxCgroupV2Hierarchy(mountRoot string) CgroupV2ProbeReport {
	root := strings.TrimSpace(mountRoot)
	if root == "" {
		root = DefaultCgroupV2MountRoot
	}
	rep := CgroupV2ProbeReport{MountRoot: root}
	controllersPath := filepath.Join(root, "cgroup.controllers")
	raw, err := os.ReadFile(controllersPath)
	if err != nil {
		return rep
	}
	rep.Available = true
	rep.Controllers = strings.Fields(string(raw))
	if subRaw, sErr := os.ReadFile(filepath.Join(root, "cgroup.subtree_control")); sErr == nil {
		rep.SubtreeControllers = strings.Fields(string(subRaw))
	}
	if st, kErr := os.Stat(filepath.Join(root, "cgroup.kill")); kErr == nil && !st.IsDir() {
		rep.CgroupKillSupported = true
	}
	if f, wErr := os.OpenFile(filepath.Join(root, "cgroup.procs"), os.O_WRONLY, 0); wErr == nil {
		_ = f.Close()
		rep.DelegatedWritable = true
	} else if st, dErr := os.Stat(root); dErr == nil && st.IsDir() {
		// Also probe whether creating a transient probe directory is permitted when cgroup.procs doesn't exist yet in synthetic roots.
		if _, pErr := os.Stat(filepath.Join(root, "cgroup.procs")); errors.Is(pErr, os.ErrNotExist) {
			probeDir := filepath.Join(root, fmt.Sprintf(".rawgo-cgprobe-%d", os.Getpid()))
			if mErr := os.Mkdir(probeDir, 0o755); mErr == nil {
				_ = os.Remove(probeDir)
				rep.DelegatedWritable = true
			}
		}
	}
	return rep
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
	if cg.MemoryHighBytes < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.MemoryHighBytes cannot be negative",
		}
	}
	if cg.MemoryMaxBytes < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessCgroupV2Config.MemoryMaxBytes cannot be negative",
		}
	}
	if cg.MemoryHighBytes > 0 && cg.MemoryMaxBytes > 0 && cg.MemoryHighBytes > cg.MemoryMaxBytes {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   fmt.Sprintf("SubprocessCgroupV2Config.MemoryHighBytes (%d) cannot exceed MemoryMaxBytes (%d)", cg.MemoryHighBytes, cg.MemoryMaxBytes),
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

// prepareParentSliceAndDelegateControllers creates intermediate slice directories top-down
// and writes "+memory +cpu +pids" to each parent's cgroup.subtree_control BEFORE creating the
// worker leaf directory, honoring Linux cgroup v2's top-down controller delegation invariant.
func prepareParentSliceAndDelegateControllers(mountRoot, slicePath string, cg *SubprocessCgroupV2Config) (string, error) {
	var controllers []string
	if cg != nil {
		if cg.MemoryHighBytes > 0 || cg.MemoryMaxBytes > 0 || cg.MemorySwapMaxZero {
			controllers = append(controllers, "+memory")
		}
		if cg.CPUQuotaMicros > 0 {
			controllers = append(controllers, "+cpu")
		}
		if cg.PidsMax > 0 {
			controllers = append(controllers, "+pids")
		}
	}

	tryWriteSubtree := func(dir string) {
		if len(controllers) == 0 {
			return
		}
		sc := filepath.Join(dir, "cgroup.subtree_control")
		if info, err := os.Stat(sc); err == nil && !info.IsDir() {
			// Write combined directive first; if one controller isn't supported on host kernel,
			// fall back to enabling each available controller individually.
			if wErr := os.WriteFile(sc, []byte(strings.Join(controllers, " ")), 0o644); wErr != nil {
				for _, single := range controllers {
					_ = os.WriteFile(sc, []byte(single), 0o644)
				}
			}
		}
	}

	tryWriteSubtree(mountRoot)
	norm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(slicePath), "\\", "/"), "/")
	if norm == "" {
		return mountRoot, nil
	}

	cur := mountRoot
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		if err := os.MkdirAll(cur, 0o755); err != nil {
			return "", err
		}
		tryWriteSubtree(cur)
	}
	return cur, nil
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

	normSlice := strings.Trim(strings.ReplaceAll(strings.TrimSpace(cg.SlicePath), "\\", "/"), "/")
	parentDir, prepErr := prepareParentSliceAndDelegateControllers(mountRoot, normSlice, cg)
	if prepErr != nil {
		if cg.StrictEnforce {
			return "", false, &UnifiedError{
				Code:      ErrCodeCgroupV2Unavailable,
				Transport: "subprocess",
				Message:   fmt.Sprintf("failed preparing cgroup v2 parent slice %q: %v", normSlice, prepErr),
				Cause:     ErrCgroupV2Unavailable,
			}
		}
		return "", false, nil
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

	writeControl := func(filename, value string) error {
		return os.WriteFile(filepath.Join(leafDir, filename), []byte(value), 0o644)
	}

	var enrollErr error
	if cg.MemoryHighBytes > 0 {
		enrollErr = writeControl("memory.high", strconv.FormatInt(cg.MemoryHighBytes, 10))
	}
	if enrollErr == nil && cg.MemoryMaxBytes > 0 {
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

// parseCgroupKeyValueFile parses flat "<key> <uint64>" lines found in Linux cgroup v2
// files such as memory.events, cpu.stat, and pids.events.
func parseCgroupKeyValueFile(path string, onPair func(key string, val uint64)) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		v, pErr := strconv.ParseUint(fields[1], 10, 64)
		if pErr != nil {
			continue
		}
		onPair(fields[0], v)
	}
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

// readCgroupLeafMetrics reads peak memory, OOM/throttle counters, CPU usage/throttling,
// and pids.max rejection counts from a live or draining worker cgroup v2 leaf directory.
func readCgroupLeafMetrics(leafDir string) CgroupV2LeafMetrics {
	if leafDir == "" {
		return CgroupV2LeafMetrics{}
	}
	m := CgroupV2LeafMetrics{
		MemoryPeakBytes: readCgroupMemoryPeakBytes(leafDir),
	}
	parseCgroupKeyValueFile(filepath.Join(leafDir, "memory.events"), func(key string, val uint64) {
		switch key {
		case "high":
			m.MemoryHighEvents = val
		case "max":
			m.MemoryMaxEvents = val
		case "oom":
			m.OOMEvents = val
		case "oom_kill":
			m.OOMKillEvents = val
		}
	})
	parseCgroupKeyValueFile(filepath.Join(leafDir, "cpu.stat"), func(key string, val uint64) {
		switch key {
		case "usage_usec":
			m.CPUUsageMicros = val
		case "nr_throttled":
			m.CPUThrottledPeriods = val
		case "throttled_usec":
			m.CPUThrottledMicros = val
		}
	})
	parseCgroupKeyValueFile(filepath.Join(leafDir, "pids.events"), func(key string, val uint64) {
		if key == "max" {
			m.PidsMaxEvents = val
		}
	})
	return m
}

// killSubprocessWorkerCgroupV2 triggers Linux 5.14+ atomic cgroup tree termination by writing "1"
// to <leafDir>/cgroup.kill when that control file is present in the leaf directory.
func killSubprocessWorkerCgroupV2(leafDir string) bool {
	if leafDir == "" {
		return false
	}
	killPath := filepath.Join(leafDir, "cgroup.kill")
	st, err := os.Stat(killPath)
	if err != nil || st.IsDir() {
		return false
	}
	if wErr := os.WriteFile(killPath, []byte("1"), 0o644); wErr != nil {
		return false
	}
	return true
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

func teardownSubprocessWorkerCgroupV2(leafDir string) CgroupV2LeafMetrics {
	if leafDir == "" {
		return CgroupV2LeafMetrics{}
	}
	metrics := readCgroupLeafMetrics(leafDir)
	removeCgroupLeafDir(leafDir)
	return metrics
}
