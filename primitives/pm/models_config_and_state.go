// Package pm provides RawGo's standalone, zero-dependency OS process management,
// supervision, health probing, log rotation, and orchestration primitive.
package pm

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Sentinel errors returned by rawgo-pm.
var (
	ErrInvalidSpec           = errors.New("pm: invalid process specification")
	ErrProcessNotFound       = errors.New("pm: process not found")
	ErrProcessAlreadyExists  = errors.New("pm: process already exists")
	ErrInvalidTransition     = errors.New("pm: invalid process state transition")
	ErrDependencyCycle       = errors.New("pm: dependency cycle detected")
	ErrDependencyFailed      = errors.New("pm: required dependency failed to start or become ready")
	ErrSupervisorClosed      = errors.New("pm: supervisor is shutting down or closed")
	ErrStartupTimeout        = errors.New("pm: process exceeded startup deadline")
	ErrReadinessTimeout      = errors.New("pm: process failed to become ready within deadline")
	ErrCrashLoopBackOff      = errors.New("pm: process entered crash-loop backoff after exhausting restart budget")
	ErrIdentityMismatch      = errors.New("pm: persisted PID does not match recorded process identity")
	ErrCorruptedState        = errors.New("pm: persisted state file failed integrity check")
	ErrUnauthorizedControl   = errors.New("pm: unauthorized control plane request")
	ErrUnsupportedPlatformOp = errors.New("pm: operation not supported on this platform")
	ErrResourceLimitExceeded = errors.New("pm: process exceeded configured resource quota")
	ErrStateDirLocked        = errors.New("pm: supervisor state directory is already locked by another instance")
)

// ProcessState represents the lifecycle state of a supervised process instance.
type ProcessState string

const (
	StateDefined   ProcessState = "defined"
	StateStarting  ProcessState = "starting"
	StateRunning   ProcessState = "running"
	StateReady     ProcessState = "ready"
	StateDegraded  ProcessState = "degraded"
	StateStopping  ProcessState = "stopping"
	StateStopped   ProcessState = "stopped"
	StateExited    ProcessState = "exited"
	StateFailed    ProcessState = "failed"
	StateBackoff   ProcessState = "backoff"
	StateCrashLoop ProcessState = "crash_loop"
)

// CanTransitionState reports whether transitioning from -> to is valid in the process state machine.
func CanTransitionState(from, to ProcessState) bool {
	if from == to {
		return true
	}
	switch from {
	case "":
		return to == StateDefined
	case StateDefined:
		return to == StateStarting || to == StateStopped
	case StateStarting:
		return to == StateRunning || to == StateReady || to == StateStopping || to == StateStopped || to == StateExited || to == StateFailed
	case StateRunning:
		return to == StateReady || to == StateDegraded || to == StateStopping || to == StateStopped || to == StateExited || to == StateFailed
	case StateReady:
		return to == StateDegraded || to == StateRunning || to == StateStopping || to == StateStopped || to == StateExited || to == StateFailed
	case StateDegraded:
		return to == StateReady || to == StateStopping || to == StateStopped || to == StateExited || to == StateFailed
	case StateStopping:
		return to == StateStopped || to == StateExited || to == StateFailed
	case StateStopped:
		return to == StateStarting
	case StateExited:
		return to == StateStarting || to == StateBackoff || to == StateStopped
	case StateFailed:
		return to == StateStarting || to == StateBackoff || to == StateCrashLoop || to == StateStopped
	case StateBackoff:
		return to == StateStarting || to == StateStopped || to == StateCrashLoop
	case StateCrashLoop:
		return to == StateStarting || to == StateStopped
	default:
		return false
	}
}

// ProcessMode distinguishes long-running daemon services from finite one-shot tasks.
type ProcessMode string

const (
	ModeService ProcessMode = "service"
	ModeOneshot ProcessMode = "oneshot"
)

// RestartPolicy controls when a process is automatically restarted after exiting.
type RestartPolicy string

const (
	RestartAlways    RestartPolicy = "always"
	RestartOnFailure RestartPolicy = "on_failure"
	RestartNever     RestartPolicy = "never"
)

// BackoffPolicy configures bounded exponential backoff, jitter, and crash-loop protection.
type BackoffPolicy struct {
	InitialDelay        time.Duration `json:"initial_delay"`
	MaxDelay            time.Duration `json:"max_delay"`
	Multiplier          float64       `json:"multiplier"`
	JitterRatio         float64       `json:"jitter_ratio"`
	MinUptimeReset      time.Duration `json:"min_uptime_reset"`
	MaxRestartsInWindow int           `json:"max_restarts_in_window"`
	RestartWindow       time.Duration `json:"restart_window"`
}

// DefaultBackoffPolicy returns sensible production defaults for restart backoff and crash-loop budgets.
func DefaultBackoffPolicy() BackoffPolicy {
	return BackoffPolicy{
		InitialDelay:        100 * time.Millisecond,
		MaxDelay:            30 * time.Second,
		Multiplier:          2.0,
		JitterRatio:         0.15,
		MinUptimeReset:      10 * time.Second,
		MaxRestartsInWindow: 5,
		RestartWindow:       time.Minute,
	}
}

// ComputeNextDelay calculates the backoff delay for attempt (1-indexed) with bounded exponential growth and jitter.
func (b BackoffPolicy) ComputeNextDelay(attempt int) time.Duration {
	initDelay := b.InitialDelay
	if initDelay <= 0 {
		initDelay = 100 * time.Millisecond
	}
	maxDelay := b.MaxDelay
	if maxDelay <= 0 {
		maxDelay = 30 * time.Second
	}
	mult := b.Multiplier
	if mult < 1.0 {
		mult = 2.0
	}
	if attempt <= 1 {
		return applyJitter(initDelay, b.JitterRatio)
	}
	exp := math.Pow(mult, float64(attempt-1))
	raw := float64(initDelay) * exp
	if raw > float64(maxDelay) || math.IsInf(raw, 0) || math.IsNaN(raw) {
		raw = float64(maxDelay)
	}
	return applyJitter(time.Duration(raw), b.JitterRatio)
}

func applyJitter(base time.Duration, ratio float64) time.Duration {
	if ratio <= 0 || base <= 0 {
		return base
	}
	if ratio > 1.0 {
		ratio = 1.0
	}
	var rnd [2]byte
	_, _ = rand.Read(rnd[:])
	// Map 0..65535 to [-ratio, +ratio]
	unit := (float64(uint16(rnd[0])<<8|uint16(rnd[1])) / 65535.0)*2.0 - 1.0
	delta := float64(base) * ratio * unit
	out := time.Duration(float64(base) + delta)
	if out < time.Millisecond {
		return time.Millisecond
	}
	return out
}

// SignalPolicy configures graceful stop signals, reload signals, escalation deadlines, and process-group cleanup.
type SignalPolicy struct {
	StopSignal        string        `json:"stop_signal"`
	ReloadSignal      string        `json:"reload_signal"`
	GracePeriod       time.Duration `json:"grace_period"`
	KillProcessGroup  bool          `json:"kill_process_group"`
	PipeDrainDeadline time.Duration `json:"pipe_drain_deadline"`
}

// DefaultSignalPolicy returns default signal and graceful termination settings.
func DefaultSignalPolicy() SignalPolicy {
	return SignalPolicy{
		StopSignal:        "SIGTERM",
		ReloadSignal:      "SIGHUP",
		GracePeriod:       5 * time.Second,
		KillProcessGroup:  true,
		PipeDrainDeadline: 250 * time.Millisecond,
	}
}

// ProbeType identifies the mechanism used for readiness or liveness checks.
type ProbeType string

const (
	ProbeTCP  ProbeType = "tcp"
	ProbeHTTP ProbeType = "http"
	ProbeExec ProbeType = "exec"
	ProbeFile ProbeType = "file"
)

// ProbeSpec defines a bounded readiness or liveness probe for a managed process.
type ProbeSpec struct {
	Type             ProbeType     `json:"type"`
	Target           string        `json:"target,omitempty"`
	ExecCommand      []string      `json:"exec_command,omitempty"`
	InitialDelay     time.Duration `json:"initial_delay"`
	Interval         time.Duration `json:"interval"`
	Timeout          time.Duration `json:"timeout"`
	FailureThreshold int           `json:"failure_threshold"`
	SuccessThreshold int           `json:"success_threshold"`
}

// Validate checks that the ProbeSpec is well-formed.
func (p *ProbeSpec) Validate() error {
	if p == nil {
		return nil
	}
	switch p.Type {
	case ProbeTCP, ProbeHTTP, ProbeFile:
		if strings.TrimSpace(p.Target) == "" {
			return fmt.Errorf("%w: probe type %q requires a non-empty Target", ErrInvalidSpec, p.Type)
		}
	case ProbeExec:
		if len(p.ExecCommand) == 0 || strings.TrimSpace(p.ExecCommand[0]) == "" {
			return fmt.Errorf("%w: probe type %q requires a non-empty ExecCommand", ErrInvalidSpec, p.Type)
		}
	default:
		return fmt.Errorf("%w: unsupported probe type %q", ErrInvalidSpec, p.Type)
	}
	if p.Interval < 0 || p.Timeout < 0 || p.InitialDelay < 0 {
		return fmt.Errorf("%w: probe durations cannot be negative", ErrInvalidSpec)
	}
	return nil
}

// OutputPolicy configures per-process stdout/stderr ring-buffer capture and log rotation.
type OutputPolicy struct {
	MaxBufferLines   int   `json:"max_buffer_lines"`
	MaxBufferBytes   int   `json:"max_buffer_bytes"`
	StdoutFile       string `json:"stdout_file,omitempty"`
	StderrFile       string `json:"stderr_file,omitempty"`
	MaxFileSizeBytes int64  `json:"max_file_size_bytes"`
	MaxRotatedFiles  int    `json:"max_rotated_files"`
}

// DefaultOutputPolicy returns bounded default stdout/stderr capture limits.
func DefaultOutputPolicy() OutputPolicy {
	return OutputPolicy{
		MaxBufferLines:   500,
		MaxBufferBytes:   256 * 1024,
		MaxFileSizeBytes: 5 * 1024 * 1024,
		MaxRotatedFiles:  3,
	}
}

// ResourceLimits defines active runtime resource quotas enforced on a managed process and its process group.
type ResourceLimits struct {
	MaxMemoryRSSBytes         int64         `json:"max_memory_rss_bytes,omitempty"`
	MaxCPUTime                time.Duration `json:"max_cpu_time,omitempty"`
	MaxChildProcesses         int           `json:"max_child_processes,omitempty"`
	MaxWorkDirBytes           int64         `json:"max_work_dir_bytes,omitempty"`
	SampleInterval            time.Duration `json:"sample_interval,omitempty"`
	DisableRestartOnViolation bool          `json:"disable_restart_on_violation,omitempty"`
}

// Enabled reports whether at least one active runtime quota or live resource sampler is configured.
func (r ResourceLimits) Enabled() bool {
	return r.MaxMemoryRSSBytes > 0 || r.MaxCPUTime > 0 || r.MaxChildProcesses > 0 || r.MaxWorkDirBytes > 0 || r.SampleInterval > 0
}

// Validate checks that ResourceLimits contains no negative values.
func (r ResourceLimits) Validate() error {
	if r.MaxMemoryRSSBytes < 0 || r.MaxCPUTime < 0 || r.MaxChildProcesses < 0 || r.MaxWorkDirBytes < 0 || r.SampleInterval < 0 {
		return fmt.Errorf("%w: resource limits cannot be negative", ErrInvalidSpec)
	}
	return nil
}

// ProcessSpec defines the complete configuration of a managed process or multi-instance process template.
type ProcessSpec struct {
	Name           string            `json:"name"`
	Group          string            `json:"group,omitempty"`
	Instances      int               `json:"instances"`
	Command        string            `json:"command"`
	Args           []string          `json:"args,omitempty"`
	ShellMode      bool              `json:"shell_mode,omitempty"`
	WorkingDir     string            `json:"working_dir,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	InheritEnv     bool              `json:"inherit_env"`
	SecretEnvKeys  []string          `json:"secret_env_keys,omitempty"`
	StdinBytes     []byte            `json:"stdin_bytes,omitempty"`
	Mode           ProcessMode       `json:"mode"`
	RestartPolicy  RestartPolicy     `json:"restart_policy"`
	Backoff        BackoffPolicy     `json:"backoff"`
	Signals        SignalPolicy      `json:"signals"`
	Output         OutputPolicy          `json:"output"`
	Resources      ResourceLimits        `json:"resources,omitempty"`
	LinuxIsolation *LinuxIsolationConfig `json:"linux_isolation,omitempty"`
	DependsOn      []string              `json:"depends_on,omitempty"`
	StartupTimeout time.Duration     `json:"startup_timeout,omitempty"`
	ReadinessProbe *ProbeSpec        `json:"readiness_probe,omitempty"`
	LivenessProbe  *ProbeSpec        `json:"liveness_probe,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// NormalizeAndValidate applies defaults and validates a ProcessSpec.
func (s *ProcessSpec) NormalizeAndValidate() error {
	if s == nil {
		return fmt.Errorf("%w: nil ProcessSpec", ErrInvalidSpec)
	}
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		return fmt.Errorf("%w: Name is required", ErrInvalidSpec)
	}
	if strings.ContainsAny(s.Name, " \t\r\n/\\#:") {
		return fmt.Errorf("%w: Name %q contains forbidden characters", ErrInvalidSpec, s.Name)
	}
	for i := 0; i < len(s.Name); i++ {
		if s.Name[i] < 0x20 || s.Name[i] == 0x7f {
			return fmt.Errorf("%w: Name %q contains control characters", ErrInvalidSpec, s.Name)
		}
	}
	s.Command = strings.TrimSpace(s.Command)
	if s.Command == "" {
		return fmt.Errorf("%w: Command is required for process %q", ErrInvalidSpec, s.Name)
	}
	if strings.ContainsRune(s.Command, 0) {
		return fmt.Errorf("%w: Command contains NUL byte", ErrInvalidSpec)
	}
	for _, arg := range s.Args {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: argument contains NUL byte", ErrInvalidSpec)
		}
	}
	if s.ShellMode && len(s.Args) > 0 {
		return fmt.Errorf("%w: ShellMode cannot be combined with explicit Args slice; pass command string only or disable ShellMode", ErrInvalidSpec)
	}
	if s.WorkingDir != "" {
		if strings.ContainsRune(s.WorkingDir, 0) {
			return fmt.Errorf("%w: WorkingDir contains NUL byte", ErrInvalidSpec)
		}
		s.WorkingDir = filepath.Clean(s.WorkingDir)
	}
	for k, v := range s.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return fmt.Errorf("%w: invalid environment variable key/value for %q", ErrInvalidSpec, k)
		}
	}
	if s.Instances <= 0 {
		s.Instances = 1
	}
	if s.Instances > 128 {
		return fmt.Errorf("%w: Instances (%d) exceeds maximum of 128", ErrInvalidSpec, s.Instances)
	}
	if s.Mode == "" {
		s.Mode = ModeService
	}
	if s.Mode != ModeService && s.Mode != ModeOneshot {
		return fmt.Errorf("%w: unsupported ProcessMode %q", ErrInvalidSpec, s.Mode)
	}
	if s.RestartPolicy == "" {
		if s.Mode == ModeService {
			s.RestartPolicy = RestartOnFailure
		} else {
			s.RestartPolicy = RestartNever
		}
	}
	if s.RestartPolicy != RestartAlways && s.RestartPolicy != RestartOnFailure && s.RestartPolicy != RestartNever {
		return fmt.Errorf("%w: unsupported RestartPolicy %q", ErrInvalidSpec, s.RestartPolicy)
	}
	defBackoff := DefaultBackoffPolicy()
	if s.Backoff.InitialDelay <= 0 {
		s.Backoff.InitialDelay = defBackoff.InitialDelay
	}
	if s.Backoff.MaxDelay <= 0 {
		s.Backoff.MaxDelay = defBackoff.MaxDelay
	}
	if s.Backoff.Multiplier < 1.0 {
		s.Backoff.Multiplier = defBackoff.Multiplier
	}
	if s.Backoff.MinUptimeReset <= 0 {
		s.Backoff.MinUptimeReset = defBackoff.MinUptimeReset
	}
	if s.Backoff.MaxRestartsInWindow <= 0 {
		s.Backoff.MaxRestartsInWindow = defBackoff.MaxRestartsInWindow
	}
	if s.Backoff.RestartWindow <= 0 {
		s.Backoff.RestartWindow = defBackoff.RestartWindow
	}

	defSig := DefaultSignalPolicy()
	if strings.TrimSpace(s.Signals.StopSignal) == "" {
		s.Signals.StopSignal = defSig.StopSignal
	}
	if strings.TrimSpace(s.Signals.ReloadSignal) == "" {
		s.Signals.ReloadSignal = defSig.ReloadSignal
	}
	if s.Signals.GracePeriod <= 0 {
		s.Signals.GracePeriod = defSig.GracePeriod
	}
	if s.Signals.PipeDrainDeadline <= 0 {
		s.Signals.PipeDrainDeadline = defSig.PipeDrainDeadline
	}

	defOut := DefaultOutputPolicy()
	if s.Output.MaxBufferLines <= 0 {
		s.Output.MaxBufferLines = defOut.MaxBufferLines
	}
	if s.Output.MaxBufferBytes <= 0 {
		s.Output.MaxBufferBytes = defOut.MaxBufferBytes
	}
	if s.Output.MaxFileSizeBytes <= 0 {
		s.Output.MaxFileSizeBytes = defOut.MaxFileSizeBytes
	}
	if s.Output.MaxRotatedFiles <= 0 {
		s.Output.MaxRotatedFiles = defOut.MaxRotatedFiles
	}

	if err := s.Resources.Validate(); err != nil {
		return err
	}
	if s.Resources.Enabled() && s.Resources.SampleInterval <= 0 {
		s.Resources.SampleInterval = 100 * time.Millisecond
	}
	if err := s.ReadinessProbe.Validate(); err != nil {
		return err
	}
	if err := s.LivenessProbe.Validate(); err != nil {
		return err
	}
	for _, dep := range s.DependsOn {
		if strings.TrimSpace(dep) == s.Name {
			return fmt.Errorf("%w: process %q cannot depend on itself", ErrDependencyCycle, s.Name)
		}
	}
	return nil
}

var sensitiveKeySubstrings = []string{
	"SECRET", "PASSWORD", "PASSWD", "TOKEN", "API_KEY", "PRIVATE_KEY", "CREDENTIAL", "AUTH",
}

// IsSensitiveEnvKey reports whether key should be redacted in snapshots and diagnostic output.
func IsSensitiveEnvKey(key string, explicitSecrets []string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	for _, exp := range explicitSecrets {
		if strings.EqualFold(strings.TrimSpace(exp), upper) {
			return true
		}
	}
	for _, sub := range sensitiveKeySubstrings {
		if strings.Contains(upper, sub) {
			return true
		}
	}
	return false
}

// RedactedCopy returns a deep copy of ProcessSpec with secret environment variables and metadata redacted.
func (s ProcessSpec) RedactedCopy() ProcessSpec {
	var out ProcessSpec
	b, _ := json.Marshal(s)
	_ = json.Unmarshal(b, &out)
	if len(out.Env) > 0 {
		redacted := make(map[string]string, len(out.Env))
		for k, v := range out.Env {
			if IsSensitiveEnvKey(k, out.SecretEnvKeys) {
				redacted[k] = "[REDACTED]"
			} else {
				redacted[k] = v
			}
		}
		out.Env = redacted
	}
	if len(out.Metadata) > 0 {
		redMeta := make(map[string]string, len(out.Metadata))
		for k, v := range out.Metadata {
			if IsSensitiveEnvKey(k, out.SecretEnvKeys) {
				redMeta[k] = "[REDACTED]"
			} else {
				redMeta[k] = v
			}
		}
		out.Metadata = redMeta
	}
	return out
}

// CommandFingerprint computes a deterministic SHA-256 hash of the executable command and arguments.
func (s ProcessSpec) CommandFingerprint() string {
	h := sha256.New()
	h.Write([]byte(s.Command))
	h.Write([]byte{0})
	for _, a := range s.Args {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// UpdateClassification describes whether a ProcessSpec change can apply in-place or requires process replacement.
type UpdateClassification struct {
	RequiresRestart bool     `json:"requires_restart"`
	ChangedFields   []string `json:"changed_fields"`
}

// ClassifySpecUpdate compares oldSpec and newSpec and identifies whether a running process must be restarted.
func ClassifySpecUpdate(oldSpec, newSpec ProcessSpec) UpdateClassification {
	var changed []string
	restart := false

	if oldSpec.Command != newSpec.Command {
		changed = append(changed, "command")
		restart = true
	}
	if !slices.Equal(oldSpec.Args, newSpec.Args) {
		changed = append(changed, "args")
		restart = true
	}
	if oldSpec.ShellMode != newSpec.ShellMode {
		changed = append(changed, "shell_mode")
		restart = true
	}
	if oldSpec.WorkingDir != newSpec.WorkingDir {
		changed = append(changed, "working_dir")
		restart = true
	}
	if oldSpec.InheritEnv != newSpec.InheritEnv || !mapsEqual(oldSpec.Env, newSpec.Env) {
		changed = append(changed, "env")
		restart = true
	}
	if oldSpec.RestartPolicy != newSpec.RestartPolicy {
		changed = append(changed, "restart_policy")
	}
	if oldSpec.Backoff != newSpec.Backoff {
		changed = append(changed, "backoff")
	}
	if oldSpec.Instances != newSpec.Instances {
		changed = append(changed, "instances")
	}
	if oldSpec.Signals != newSpec.Signals {
		changed = append(changed, "signals")
	}
	if oldSpec.Resources != newSpec.Resources {
		changed = append(changed, "resources")
	}
	return UpdateClassification{
		RequiresRestart: restart,
		ChangedFields:   changed,
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || va != vb {
			return false
		}
	}
	return true
}

// ValidateSpecsAndTopologicalOrder validates a set of ProcessSpecs, detects dependency cycles using
// Kahn's algorithm, and returns layered topological startup waves (where processes in the same wave
// can be started concurrently once all processes in earlier waves are Ready/Exited).
func ValidateSpecsAndTopologicalOrder(specs []ProcessSpec) ([][]string, error) {
	byName := make(map[string]ProcessSpec, len(specs))
	for i := range specs {
		cp := specs[i]
		if err := cp.NormalizeAndValidate(); err != nil {
			return nil, err
		}
		if _, exists := byName[cp.Name]; exists {
			return nil, fmt.Errorf("%w: duplicate process name %q", ErrProcessAlreadyExists, cp.Name)
		}
		byName[cp.Name] = cp
	}

	inDegree := make(map[string]int, len(specs))
	dependents := make(map[string][]string, len(specs))
	for name, sp := range byName {
		if _, ok := inDegree[name]; !ok {
			inDegree[name] = 0
		}
		for _, dep := range sp.DependsOn {
			dep = strings.TrimSpace(dep)
			if _, exists := byName[dep]; !exists {
				return nil, fmt.Errorf("%w: process %q depends on unknown process %q", ErrInvalidSpec, name, dep)
			}
			inDegree[name]++
			dependents[dep] = append(dependents[dep], name)
		}
	}

	var waves [][]string
	visited := 0
	var currentWave []string
	for name, deg := range inDegree {
		if deg == 0 {
			currentWave = append(currentWave, name)
		}
	}
	slices.Sort(currentWave)

	for len(currentWave) > 0 {
		waves = append(waves, currentWave)
		visited += len(currentWave)
		var nextWave []string
		for _, u := range currentWave {
			for _, v := range dependents[u] {
				inDegree[v]--
				if inDegree[v] == 0 {
					nextWave = append(nextWave, v)
				}
			}
		}
		slices.Sort(nextWave)
		currentWave = nextWave
	}

	if visited != len(byName) {
		return nil, fmt.Errorf("%w: circular dependency detected among processes", ErrDependencyCycle)
	}
	return waves, nil
}

// RestartRecord captures an auditable entry in a process's restart history.
type RestartRecord struct {
	Attempt     int           `json:"attempt"`
	PreviousPID int           `json:"previous_pid"`
	ExitCode    int           `json:"exit_code"`
	Signal      string        `json:"signal,omitempty"`
	Reason      string        `json:"reason"`
	BackoffWait time.Duration `json:"backoff_wait"`
	OccurredAt  time.Time     `json:"occurred_at"`
}

// ResourceUsage captures OS process resource metrics where supported by the platform.
type ResourceUsage struct {
	Supported         bool          `json:"supported"`
	UserCPUTime       time.Duration `json:"user_cpu_time,omitempty"`
	SystemCPUTime     time.Duration `json:"system_cpu_time,omitempty"`
	MaxRSSBytes       int64         `json:"max_rss_bytes,omitempty"`
	OpenFDCount       int           `json:"open_fd_count,omitempty"`
	ProcessGroupCount int           `json:"process_group_count,omitempty"`
	WorkDirBytes      int64         `json:"work_dir_bytes,omitempty"`
	ViolationReason   string        `json:"violation_reason,omitempty"`
	CollectedAtUTC    time.Time     `json:"collected_at_utc"`
}

// ProcessIdentity records verifiable identity metadata for a running process to prevent signaling reused PIDs.
type ProcessIdentity struct {
	InstanceID     string    `json:"instance_id"`
	InstanceToken  string    `json:"instance_token"`
	PID            int       `json:"pid"`
	PGID           int       `json:"pgid"`
	CommandHash    string    `json:"command_hash"`
	ExecutablePath string    `json:"executable_path"`
	StartedAt      time.Time `json:"started_at"`
}

// ProcessStatus represents a point-in-time diagnostic snapshot of a managed process instance.
type ProcessStatus struct {
	InstanceID         string          `json:"instance_id"`
	TemplateName       string          `json:"template_name"`
	Group              string          `json:"group,omitempty"`
	InstanceIndex      int             `json:"instance_index"`
	State              ProcessState    `json:"state"`
	PID                int             `json:"pid"`
	PGID               int             `json:"pgid"`
	Identity           ProcessIdentity `json:"identity"`
	StartedAt          time.Time       `json:"started_at,omitempty"`
	StoppedAt          time.Time       `json:"stopped_at,omitempty"`
	Uptime             time.Duration   `json:"uptime"`
	LastExitCode       int             `json:"last_exit_code"`
	LastSignal         string          `json:"last_signal,omitempty"`
	LastError          string          `json:"last_error,omitempty"`
	RestartCount       int             `json:"restart_count"`
	ConsecutiveFails   int             `json:"consecutive_fails"`
	NextRestartAt      time.Time       `json:"next_restart_at,omitempty"`
	Ready              bool            `json:"ready"`
	Healthy            bool            `json:"healthy"`
	ConsecutiveProbeOK int             `json:"consecutive_probe_ok"`
	ConsecutiveProbeNG int             `json:"consecutive_probe_ng"`
	LastResourceUsage  ResourceUsage   `json:"last_resource_usage"`
	StdoutLinesTotal   uint64          `json:"stdout_lines_total"`
	StderrLinesTotal   uint64          `json:"stderr_lines_total"`
	OutputDroppedLines uint64          `json:"output_dropped_lines"`
	Spec               ProcessSpec     `json:"spec"`
}

// LifecycleEvent is emitted to registered observers on process state changes, probe transitions, and restarts.
type LifecycleEvent struct {
	Timestamp   time.Time         `json:"timestamp"`
	EventType   string            `json:"event_type"`
	InstanceID  string            `json:"instance_id"`
	ProcessName string            `json:"process_name"`
	Group       string            `json:"group,omitempty"`
	PrevState   ProcessState      `json:"prev_state,omitempty"`
	NewState    ProcessState      `json:"new_state"`
	PID         int               `json:"pid,omitempty"`
	ExitCode    int               `json:"exit_code,omitempty"`
	Signal      string            `json:"signal,omitempty"`
	Message     string            `json:"message,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

func generateToken(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}
