package pm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SupervisorMetricsSnapshot captures atomic operational counters for the process supervisor.
type SupervisorMetricsSnapshot struct {
	ProcessesRegistered uint64 `json:"processes_registered"`
	ProcessesStarted    uint64 `json:"processes_started"`
	ProcessesStopped    uint64 `json:"processes_stopped"`
	ProcessesExited     uint64 `json:"processes_exited"`
	ProcessesFailed     uint64 `json:"processes_failed"`
	RestartsScheduled   uint64 `json:"restarts_scheduled"`
	CrashLoopsDetected  uint64 `json:"crash_loops_detected"`
	ProbesSucceeded     uint64 `json:"probes_succeeded"`
	ProbesFailed        uint64 `json:"probes_failed"`
	EscalatedKills      uint64 `json:"escalated_kills"`
	QuotaViolations     uint64 `json:"quota_violations"`
	EventsPublished     uint64 `json:"events_published"`
	EventsDropped       uint64 `json:"events_dropped"`
}

// SupervisorConfig configures a Supervisor instance.
type SupervisorConfig struct {
	StateDir            string
	ExclusiveStateLock  bool
	MaxConcurrentStarts int
	EventBufferSize     int
	Observer            func(LifecycleEvent)
}

type managedInstance struct {
	mu                 sync.Mutex
	instanceID         string
	templateName       string
	index              int
	spec               ProcessSpec
	state              ProcessState
	cmd                *exec.Cmd
	pid                int
	pgid               int
	identity           ProcessIdentity
	startedAt          time.Time
	stoppedAt          time.Time
	lastExitCode       int
	lastSignal         string
	lastError          string
	restartCount       int
	consecutiveFails   int
	restartTimestamps  []time.Time
	restartHistory     []RestartRecord
	nextRestartAt      time.Time
	ready              bool
	healthy            bool
	consecutiveProbeOK int
	consecutiveProbeNG int
	lastResourceUsage  ResourceUsage
	quotaViolated      string
	stopRequested      bool
	replacing          bool

	waitDoneCh   chan struct{}
	readyCh      chan struct{}
	probeCancel  context.CancelFunc
	backoffTimer *time.Timer
	output       *ProcessOutputCapture
}

// EventSubscription receives live LifecycleEvents from the Supervisor.
type EventSubscription struct {
	ID     string
	Ch     chan LifecycleEvent
	cancel func()
}

// Close unsubscribes from supervisor events.
func (s *EventSubscription) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// Supervisor manages the lifecycle, health probing, output capture, restart backoff,
// and dependency orchestration of OS processes.
type Supervisor struct {
	mu                  sync.RWMutex
	specs               map[string]ProcessSpec
	instances           map[string]*managedInstance
	templateToInstances map[string][]string
	stateStore          *StateStore
	startSem            chan struct{}
	observer            func(LifecycleEvent)
	closed              bool
	persistDisallowed   bool

	evMu        sync.RWMutex
	subscribers map[string]chan LifecycleEvent

	processesRegistered atomic.Uint64
	processesStarted    atomic.Uint64
	processesStopped    atomic.Uint64
	processesExited     atomic.Uint64
	processesFailed     atomic.Uint64
	restartsScheduled   atomic.Uint64
	crashLoopsDetected  atomic.Uint64
	probesSucceeded     atomic.Uint64
	probesFailed        atomic.Uint64
	escalatedKills      atomic.Uint64
	quotaViolations     atomic.Uint64
	eventsPublished     atomic.Uint64
	eventsDropped       atomic.Uint64
}

// NewSupervisor constructs a Supervisor without starting any processes or background workers.
func NewSupervisor(cfg SupervisorConfig) (*Supervisor, error) {
	st, err := NewStateStore(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	if st != nil && cfg.ExclusiveStateLock {
		if err := st.AcquireExclusiveLock(); err != nil {
			return nil, err
		}
	}
	maxConc := cfg.MaxConcurrentStarts
	if maxConc <= 0 {
		maxConc = 8
	}
	return &Supervisor{
		specs:               make(map[string]ProcessSpec),
		instances:           make(map[string]*managedInstance),
		templateToInstances: make(map[string][]string),
		stateStore:          st,
		startSem:            make(chan struct{}, maxConc),
		observer:            cfg.Observer,
		subscribers:         make(map[string]chan LifecycleEvent),
	}, nil
}

// MetricsSnapshot returns a point-in-time snapshot of the Supervisor's operational counters.
func (s *Supervisor) MetricsSnapshot() SupervisorMetricsSnapshot {
	return SupervisorMetricsSnapshot{
		ProcessesRegistered: s.processesRegistered.Load(),
		ProcessesStarted:    s.processesStarted.Load(),
		ProcessesStopped:    s.processesStopped.Load(),
		ProcessesExited:     s.processesExited.Load(),
		ProcessesFailed:     s.processesFailed.Load(),
		RestartsScheduled:   s.restartsScheduled.Load(),
		CrashLoopsDetected:  s.crashLoopsDetected.Load(),
		ProbesSucceeded:     s.probesSucceeded.Load(),
		ProbesFailed:        s.probesFailed.Load(),
		EscalatedKills:      s.escalatedKills.Load(),
		QuotaViolations:     s.quotaViolations.Load(),
		EventsPublished:     s.eventsPublished.Load(),
		EventsDropped:       s.eventsDropped.Load(),
	}
}

// SubscribeEvents registers a non-blocking subscriber channel for LifecycleEvents.
func (s *Supervisor) SubscribeEvents(bufferSize int) *EventSubscription {
	if bufferSize <= 0 {
		bufferSize = 64
	}
	id := generateToken("evsub")
	ch := make(chan LifecycleEvent, bufferSize)
	var once sync.Once
	sub := &EventSubscription{
		ID: id,
		Ch: ch,
	}
	sub.cancel = func() {
		once.Do(func() {
			s.evMu.Lock()
			delete(s.subscribers, id)
			close(ch)
			s.evMu.Unlock()
		})
	}
	s.evMu.Lock()
	s.subscribers[id] = ch
	s.evMu.Unlock()
	return sub
}

func (s *Supervisor) emitEvent(ev LifecycleEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	s.eventsPublished.Add(1)
	if s.observer != nil {
		func() {
			defer func() { _ = recover() }()
			s.observer(ev)
		}()
	}
	s.evMu.RLock()
	for _, ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
			s.eventsDropped.Add(1)
		}
	}
	s.evMu.RUnlock()
}

func formatInstanceID(templateName string, index int, totalInstances int) string {
	if totalInstances <= 1 && index == 0 {
		return templateName
	}
	return fmt.Sprintf("%s#%d", templateName, index)
}

func instanceOutputPolicy(base OutputPolicy, instanceID string) OutputPolicy {
	out := base
	safeID := strings.ReplaceAll(instanceID, "#", "_")
	if out.StdoutFile != "" && strings.Contains(instanceID, "#") {
		out.StdoutFile = out.StdoutFile + "." + safeID
	}
	if out.StderrFile != "" && strings.Contains(instanceID, "#") {
		out.StderrFile = out.StderrFile + "." + safeID
	}
	return out
}

// Register validates spec and registers its managed instance(s) in StateDefined without starting them.
func (s *Supervisor) Register(spec ProcessSpec) error {
	if err := spec.NormalizeAndValidate(); err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSupervisorClosed
	}
	if _, exists := s.specs[spec.Name]; exists {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrProcessAlreadyExists, spec.Name)
	}

	// Validate dependency graph including the candidate spec if all referenced dependencies are already registered
	var candidateSpecs []ProcessSpec
	allDepsPresent := true
	for _, existing := range s.specs {
		candidateSpecs = append(candidateSpecs, existing)
	}
	candidateSpecs = append(candidateSpecs, spec)
	for _, cs := range candidateSpecs {
		for _, dep := range cs.DependsOn {
			if dep != spec.Name {
				if _, ok := s.specs[dep]; !ok {
					allDepsPresent = false
				}
			}
		}
	}
	if allDepsPresent {
		if _, err := ValidateSpecsAndTopologicalOrder(candidateSpecs); err != nil {
			s.mu.Unlock()
			return err
		}
	}

	var instIDs []string
	for i := 0; i < spec.Instances; i++ {
		instID := formatInstanceID(spec.Name, i, spec.Instances)
		outPol := instanceOutputPolicy(spec.Output, instID)
		outCap, err := newProcessOutputCapture(instID, outPol)
		if err != nil {
			s.mu.Unlock()
			return err
		}
		inst := &managedInstance{
			instanceID:   instID,
			templateName: spec.Name,
			index:        i,
			spec:         spec,
			state:        StateDefined,
			output:       outCap,
		}
		s.instances[instID] = inst
		instIDs = append(instIDs, instID)
	}
	s.specs[spec.Name] = spec
	s.templateToInstances[spec.Name] = instIDs
	s.processesRegistered.Add(1)
	s.persistStateLocked()
	s.mu.Unlock()
	return nil
}

// UpdateSpec validates and applies an updated ProcessSpec. If restartIfNeeded is true and
// ClassifySpecUpdate indicates RequiresRestart, running instances are restarted with the new spec.
func (s *Supervisor) UpdateSpec(ctx context.Context, spec ProcessSpec, restartIfNeeded bool) (UpdateClassification, error) {
	if err := spec.NormalizeAndValidate(); err != nil {
		return UpdateClassification{}, err
	}
	s.mu.Lock()
	oldSpec, exists := s.specs[spec.Name]
	if !exists {
		s.mu.Unlock()
		return UpdateClassification{}, fmt.Errorf("%w: %q", ErrProcessNotFound, spec.Name)
	}
	diff := ClassifySpecUpdate(oldSpec, spec)
	s.specs[spec.Name] = spec
	instIDs := append([]string(nil), s.templateToInstances[spec.Name]...)
	for _, id := range instIDs {
		if inst, ok := s.instances[id]; ok {
			inst.mu.Lock()
			inst.spec = spec
			inst.mu.Unlock()
		}
	}
	s.persistStateLocked()
	s.mu.Unlock()

	if oldSpec.Instances != spec.Instances {
		if err := s.Scale(ctx, spec.Name, spec.Instances); err != nil {
			return diff, err
		}
	}
	if diff.RequiresRestart && restartIfNeeded {
		if err := s.Restart(ctx, spec.Name); err != nil {
			return diff, err
		}
	}
	return diff, nil
}

// RecoverAndReconcile loads persisted state from StateDir (if configured), restores registered
// ProcessSpecs, and re-adopts any previously recorded PIDs that are still alive and identity-verified.
func (s *Supervisor) RecoverAndReconcile() (*RecoveryReport, error) {
	return s.RecoverAndReconcileWithSecrets(nil)
}

func (s *Supervisor) persistStateLocked() {
	if s.stateStore == nil || s.persistDisallowed {
		return
	}
	snap := PersistedSupervisorSnapshot{
		SavedAtUTC: time.Now().UTC(),
		Specs:      make(map[string]ProcessSpec, len(s.specs)),
		Instances:  make(map[string]PersistedInstanceRecord, len(s.instances)),
	}
	for k, v := range s.specs {
		snap.Specs[k] = v.RedactedCopy()
	}
	for id, inst := range s.instances {
		inst.mu.Lock()
		snap.Instances[id] = PersistedInstanceRecord{
			InstanceID:   inst.instanceID,
			TemplateName: inst.templateName,
			State:        inst.state,
			Identity:     inst.identity,
			LastExitCode: inst.lastExitCode,
			RestartCount: inst.restartCount,
			UpdatedAtUTC: time.Now().UTC(),
		}
		inst.mu.Unlock()
	}
	_ = s.stateStore.Save(snap)
}

func (s *Supervisor) resolveTargetInstances(nameOrInstanceID string) ([]*managedInstance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if inst, ok := s.instances[nameOrInstanceID]; ok {
		return []*managedInstance{inst}, nil
	}
	if ids, ok := s.templateToInstances[nameOrInstanceID]; ok && len(ids) > 0 {
		out := make([]*managedInstance, 0, len(ids))
		for _, id := range ids {
			if inst, exists := s.instances[id]; exists {
				out = append(out, inst)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrProcessNotFound, nameOrInstanceID)
}

// Start launches a registered process (or all instances of a multi-instance process template)
// and waits until it reaches StateReady (if a ReadinessProbe is configured), StateRunning, or StateExited (for ModeOneshot).
func (s *Supervisor) Start(ctx context.Context, nameOrInstanceID string) error {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return err
	}
	for _, inst := range targets {
		if err := s.startSingleInstance(ctx, inst, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Supervisor) startSingleInstance(ctx context.Context, inst *managedInstance, isAutoRestart bool) error {
	select {
	case s.startSem <- struct{}{}:
		defer func() { <-s.startSem }()
	case <-ctx.Done():
		return ctx.Err()
	}

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return ErrSupervisorClosed
	}
	s.mu.RUnlock()

	inst.mu.Lock()
	if inst.backoffTimer != nil {
		inst.backoffTimer.Stop()
		inst.backoffTimer = nil
	}
	if inst.state == StateRunning || inst.state == StateReady || inst.state == StateStarting {
		inst.mu.Unlock()
		return nil
	}
	if !isAutoRestart {
		inst.stopRequested = false
		if inst.state == StateCrashLoop {
			inst.consecutiveFails = 0
			inst.restartTimestamps = nil
		}
	} else if inst.stopRequested {
		inst.mu.Unlock()
		return nil
	}

	spec := inst.spec
	prevState := inst.state
	inst.state = StateStarting
	inst.ready = false
	inst.healthy = true
	inst.lastError = ""
	inst.quotaViolated = ""
	inst.nextRestartAt = time.Time{}

	var cmd *exec.Cmd
	if spec.ShellMode {
		shBin, shArgs := shellCommandArgs(spec.Command)
		cmd = exec.Command(shBin, shArgs...)
	} else {
		cmd = exec.Command(spec.Command, spec.Args...)
	}
	if spec.WorkingDir != "" {
		cmd.Dir = spec.WorkingDir
	}

	instanceToken := generateToken("pmtok")
	var envList []string
	if spec.InheritEnv {
		envList = append(envList, os.Environ()...)
	}
	for k, v := range spec.Env {
		envList = append(envList, k+"="+v)
	}
	envList = append(envList,
		"RAWGO_PM_INSTANCE_ID="+inst.instanceID,
		"RAWGO_PM_PROCESS_NAME="+inst.templateName,
		"RAWGO_PM_INSTANCE_INDEX="+strconv.Itoa(inst.index),
		"RAWGO_PM_INSTANCE_TOKEN="+instanceToken,
	)
	cmd.Env = envList
	configurePlatformSysProcAttr(cmd, spec.Signals.KillProcessGroup)
	if isoErr := applyLinuxIsolationSysProcAttr(cmd, spec.LinuxIsolation); isoErr != nil {
		inst.state = StateFailed
		inst.lastError = isoErr.Error()
		inst.mu.Unlock()
		s.processesFailed.Add(1)
		return isoErr
	}

	if len(spec.StdinBytes) > 0 {
		cmd.Stdin = bytes.NewReader(spec.StdinBytes)
	}

	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		inst.state = StateFailed
		inst.lastError = err.Error()
		inst.mu.Unlock()
		return err
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdoutRead.Close()
		_ = stdoutWrite.Close()
		inst.state = StateFailed
		inst.lastError = err.Error()
		inst.mu.Unlock()
		return err
	}
	cmd.Stdout = stdoutWrite
	cmd.Stderr = stderrWrite

	startErr := cmd.Start()
	// Always close the child write ends in the parent process immediately after Start
	_ = stdoutWrite.Close()
	_ = stderrWrite.Close()

	if startErr != nil {
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
		inst.state = StateFailed
		inst.lastError = startErr.Error()
		inst.mu.Unlock()
		s.processesFailed.Add(1)
		s.emitEvent(LifecycleEvent{
			EventType:   "process.start_failed",
			InstanceID:  inst.instanceID,
			ProcessName: inst.templateName,
			Group:       spec.Group,
			PrevState:   prevState,
			NewState:    StateFailed,
			Message:     startErr.Error(),
		})
		return startErr
	}

	now := time.Now().UTC()
	pid := cmd.Process.Pid
	if cgErr := attachProcessToCgroupV2Slice(spec.LinuxIsolation, pid); cgErr != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
		inst.state = StateFailed
		inst.lastError = cgErr.Error()
		inst.mu.Unlock()
		s.processesFailed.Add(1)
		return cgErr
	}
	pgid := resolveProcessGroupID(pid, spec.Signals.KillProcessGroup)
	identity := ProcessIdentity{
		InstanceID:     inst.instanceID,
		InstanceToken:  instanceToken,
		PID:            pid,
		PGID:           pgid,
		CommandHash:    spec.CommandFingerprint(),
		ExecutablePath: cmd.Path,
		StartedAt:      now,
	}

	waitDoneCh := make(chan struct{})
	readyCh := make(chan struct{})
	probeCtx, probeCancel := context.WithCancel(context.Background())

	inst.cmd = cmd
	inst.pid = pid
	inst.pgid = pgid
	inst.identity = identity
	inst.startedAt = now
	inst.stoppedAt = time.Time{}
	inst.waitDoneCh = waitDoneCh
	inst.readyCh = readyCh
	inst.probeCancel = probeCancel

	if spec.ReadinessProbe == nil {
		inst.state = StateReady
		inst.ready = true
		close(readyCh)
	} else {
		inst.state = StateRunning
		inst.ready = false
	}
	newState := inst.state
	inst.mu.Unlock()

	if s.stateStore != nil {
		_ = s.stateStore.WriteInstanceLease(identity)
	}
	s.mu.Lock()
	s.persistStateLocked()
	s.mu.Unlock()

	s.processesStarted.Add(1)
	s.emitEvent(LifecycleEvent{
		EventType:   "process.started",
		InstanceID:  inst.instanceID,
		ProcessName: inst.templateName,
		Group:       spec.Group,
		PrevState:   prevState,
		NewState:    newState,
		PID:         pid,
	})

	// Launch bounded stdout/stderr reader goroutines
	var outputWG sync.WaitGroup
	outputWG.Add(2)
	go func() {
		defer outputWG.Done()
		inst.output.ConsumeStream(stdoutRead, StreamStdout)
	}()
	go func() {
		defer outputWG.Done()
		inst.output.ConsumeStream(stderrRead, StreamStderr)
	}()

	// Launch probe runner if ReadinessProbe or LivenessProbe is configured
	if spec.ReadinessProbe != nil || spec.LivenessProbe != nil {
		go s.runProbesLoop(probeCtx, inst, readyCh)
	}
	if spec.Resources.Enabled() {
		go s.runResourceQuotaLoop(probeCtx, inst)
	}

	// Launch single-owner Wait goroutine
	go s.waitForProcessExit(inst, cmd, pid, pgid, spec, stdoutRead, stderrRead, &outputWG, waitDoneCh, probeCancel)

	// If ReadinessProbe is configured, wait for readiness, premature exit, startup timeout, or caller context cancellation
	if spec.ReadinessProbe != nil {
		waitCtx := ctx
		var cancel context.CancelFunc
		if spec.StartupTimeout > 0 {
			waitCtx, cancel = context.WithTimeout(ctx, spec.StartupTimeout)
			defer cancel()
		}
		select {
		case <-readyCh:
			return nil
		case <-waitDoneCh:
			inst.mu.Lock()
			exitCode := inst.lastExitCode
			lastErr := inst.lastError
			inst.mu.Unlock()
			return fmt.Errorf("%w: process %s exited (code=%d, err=%s) before becoming ready", ErrReadinessTimeout, inst.instanceID, exitCode, lastErr)
		case <-waitCtx.Done():
			_ = s.stopSingleInstance(context.Background(), inst, true)
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				return fmt.Errorf("%w: %s did not pass readiness probe within %s", ErrStartupTimeout, inst.instanceID, spec.StartupTimeout)
			}
			return waitCtx.Err()
		}
	}

	return nil
}

func (s *Supervisor) waitForProcessExit(
	inst *managedInstance,
	cmd *exec.Cmd,
	pid int,
	pgid int,
	spec ProcessSpec,
	stdoutRead *os.File,
	stderrRead *os.File,
	outputWG *sync.WaitGroup,
	waitDoneCh chan struct{},
	probeCancel context.CancelFunc,
) {
	waitErr := cmd.Wait()
	probeCancel()

	// Pipe-keeper defense: if a grandchild process inherited stdout/stderr and keeps the pipe open
	// after the direct child exits, close the read pipes after PipeDrainDeadline and clean up the process group!
	if spec.Signals.KillProcessGroup && pgid > 1 {
		_ = sendPlatformSignal(pid, pgid, "SIGKILL", true)
	}
	drainTimer := time.AfterFunc(spec.Signals.PipeDrainDeadline, func() {
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
	})
	outputWG.Wait()
	drainTimer.Stop()
	_ = stdoutRead.Close()
	_ = stderrRead.Close()

	exitCode, sigName, usage := extractExitAndResourceUsage(cmd.ProcessState)
	if waitErr != nil && exitCode == 0 && sigName == "" {
		exitCode = -1
	}

	now := time.Now().UTC()
	if s.stateStore != nil {
		s.stateStore.RemoveInstanceLease(inst.instanceID)
	}

	inst.mu.Lock()
	prevState := inst.state
	uptime := now.Sub(inst.startedAt)
	inst.pid = 0
	inst.pgid = 0
	inst.cmd = nil
	inst.ready = false
	inst.stoppedAt = now
	inst.lastExitCode = exitCode
	inst.lastSignal = sigName
	prevSample := inst.lastResourceUsage
	if prevSample.MaxRSSBytes > usage.MaxRSSBytes {
		usage.MaxRSSBytes = prevSample.MaxRSSBytes
	}
	if prevSample.ProcessGroupCount > usage.ProcessGroupCount {
		usage.ProcessGroupCount = prevSample.ProcessGroupCount
	}
	if prevSample.WorkDirBytes > usage.WorkDirBytes {
		usage.WorkDirBytes = prevSample.WorkDirBytes
	}
	quotaReason := inst.quotaViolated
	if quotaReason != "" {
		usage.ViolationReason = quotaReason
	}
	inst.lastResourceUsage = usage
	if quotaReason != "" {
		inst.lastError = ErrResourceLimitExceeded.Error() + ": " + quotaReason
	} else if waitErr != nil {
		inst.lastError = waitErr.Error()
	}

	stopReq := inst.stopRequested
	replacing := inst.replacing
	curSpec := inst.spec

	// Reset consecutive failure counter if the process stayed up longer than MinUptimeReset
	if uptime >= curSpec.Backoff.MinUptimeReset && exitCode == 0 && quotaReason == "" {
		inst.consecutiveFails = 0
	}

	var shouldRestart bool
	if stopReq || replacing {
		inst.state = StateStopped
		s.processesStopped.Add(1)
	} else if exitCode == 0 && sigName == "" && quotaReason == "" {
		inst.state = StateExited
		s.processesExited.Add(1)
		if curSpec.Mode == ModeService && curSpec.RestartPolicy == RestartAlways {
			shouldRestart = true
		}
	} else {
		inst.state = StateFailed
		inst.consecutiveFails++
		s.processesFailed.Add(1)
		if (curSpec.RestartPolicy == RestartAlways || curSpec.RestartPolicy == RestartOnFailure) &&
			!(quotaReason != "" && curSpec.Resources.DisableRestartOnViolation) {
			shouldRestart = true
		}
	}

	finalState := inst.state
	close(waitDoneCh)
	inst.mu.Unlock()

	s.mu.Lock()
	if s.closed {
		shouldRestart = false
	}
	s.persistStateLocked()
	s.mu.Unlock()

	s.emitEvent(LifecycleEvent{
		EventType:   "process.exited",
		InstanceID:  inst.instanceID,
		ProcessName: inst.templateName,
		Group:       curSpec.Group,
		PrevState:   prevState,
		NewState:    finalState,
		PID:         pid,
		ExitCode:    exitCode,
		Signal:      sigName,
	})

	if !shouldRestart {
		return
	}

	s.scheduleAutomaticRestart(inst, pid, exitCode, sigName, now)
}

func (s *Supervisor) scheduleAutomaticRestart(inst *managedInstance, prevPID, exitCode int, sigName string, now time.Time) {
	inst.mu.Lock()
	if inst.stopRequested || inst.replacing {
		inst.mu.Unlock()
		return
	}
	spec := inst.spec
	windowStart := now.Add(-spec.Backoff.RestartWindow)
	var recent []time.Time
	for _, ts := range inst.restartTimestamps {
		if ts.After(windowStart) {
			recent = append(recent, ts)
		}
	}
	inst.restartTimestamps = recent

	if len(inst.restartTimestamps) >= spec.Backoff.MaxRestartsInWindow {
		prev := inst.state
		inst.state = StateCrashLoop
		inst.lastError = ErrCrashLoopBackOff.Error()
		inst.mu.Unlock()
		s.crashLoopsDetected.Add(1)
		s.mu.Lock()
		s.persistStateLocked()
		s.mu.Unlock()
		s.emitEvent(LifecycleEvent{
			EventType:   "process.crash_loop",
			InstanceID:  inst.instanceID,
			ProcessName: inst.templateName,
			Group:       spec.Group,
			PrevState:   prev,
			NewState:    StateCrashLoop,
			ExitCode:    exitCode,
			Signal:      sigName,
			Message:     "exhausted restart budget within window",
		})
		return
	}

	inst.restartTimestamps = append(inst.restartTimestamps, now)
	inst.restartCount++
	attempt := max(inst.consecutiveFails, 1)
	delay := spec.Backoff.ComputeNextDelay(attempt)
	inst.state = StateBackoff
	inst.nextRestartAt = now.Add(delay)
	rec := RestartRecord{
		Attempt:     inst.restartCount,
		PreviousPID: prevPID,
		ExitCode:    exitCode,
		Signal:      sigName,
		Reason:      "auto_restart_policy_" + string(spec.RestartPolicy),
		BackoffWait: delay,
		OccurredAt:  now,
	}
	inst.restartHistory = append(inst.restartHistory, rec)
	if len(inst.restartHistory) > 100 {
		inst.restartHistory = inst.restartHistory[len(inst.restartHistory)-100:]
	}

	inst.backoffTimer = time.AfterFunc(delay, func() {
		s.mu.RLock()
		closed := s.closed
		s.mu.RUnlock()
		if closed {
			return
		}
		_ = s.startSingleInstance(context.Background(), inst, true)
	})
	inst.mu.Unlock()

	s.restartsScheduled.Add(1)
	s.emitEvent(LifecycleEvent{
		EventType:   "process.backoff_scheduled",
		InstanceID:  inst.instanceID,
		ProcessName: inst.templateName,
		Group:       spec.Group,
		NewState:    StateBackoff,
		ExitCode:    exitCode,
		Message:     fmt.Sprintf("scheduled restart #%d in %s", rec.Attempt, delay),
	})
}

func (s *Supervisor) runProbesLoop(ctx context.Context, inst *managedInstance, readyCh chan struct{}) {
	inst.mu.Lock()
	readiness := inst.spec.ReadinessProbe
	liveness := inst.spec.LivenessProbe
	alreadyReady := inst.ready
	inst.mu.Unlock()

	var readyOnce sync.Once
	markReady := func() {
		readyOnce.Do(func() {
			inst.mu.Lock()
			if inst.state == StateRunning || inst.state == StateStarting || inst.state == StateDegraded {
				prev := inst.state
				inst.state = StateReady
				inst.ready = true
				inst.healthy = true
				inst.mu.Unlock()
				close(readyCh)
				s.emitEvent(LifecycleEvent{
					EventType:   "process.ready",
					InstanceID:  inst.instanceID,
					ProcessName: inst.templateName,
					PrevState:   prev,
					NewState:    StateReady,
				})
				return
			}
			inst.mu.Unlock()
		})
	}

	if readiness != nil && !alreadyReady {
		initDelay := readiness.InitialDelay
		if initDelay > 0 {
			select {
			case <-time.After(initDelay):
			case <-ctx.Done():
				return
			}
		}
		interval := readiness.Interval
		if interval <= 0 {
			interval = 50 * time.Millisecond
		}
		succThresh := max(readiness.SuccessThreshold, 1)
		readyFailThresh := readiness.FailureThreshold
		if readyFailThresh <= 0 {
			readyFailThresh = 3
		}
		consecOK := 0

		for {
			if ctx.Err() != nil {
				return
			}
			if err := executeProbe(ctx, *readiness); err == nil {
				s.probesSucceeded.Add(1)
				consecOK++
				inst.mu.Lock()
				inst.consecutiveProbeOK = consecOK
				inst.consecutiveProbeNG = 0
				inst.mu.Unlock()
				if consecOK >= succThresh {
					markReady()
					break
				}
			} else {
				s.probesFailed.Add(1)
				consecOK = 0
				inst.mu.Lock()
				inst.consecutiveProbeOK = 0
				inst.consecutiveProbeNG++
				inst.mu.Unlock()
			}
			select {
			case <-time.After(interval):
			case <-ctx.Done():
				return
			}
		}

		// Continue continuous readiness monitoring after initial ready transition so overloaded
		// instances shed traffic (Ready=false) without premature liveness SIGTERM restarts.
		go func(probe ProbeSpec, checkInterval time.Duration, okThresh, ngThresh int) {
			okRun := okThresh
			ngRun := 0
			for {
				select {
				case <-time.After(checkInterval):
				case <-ctx.Done():
					return
				}
				if err := executeProbe(ctx, probe); err == nil {
					s.probesSucceeded.Add(1)
					okRun++
					ngRun = 0
					if okRun >= okThresh {
						inst.mu.Lock()
						wasUnready := !inst.ready && (inst.state == StateRunning || inst.state == StateDegraded)
						if wasUnready {
							prev := inst.state
							inst.ready = true
							inst.state = StateReady
							inst.mu.Unlock()
							s.emitEvent(LifecycleEvent{
								EventType:   "process.ready",
								InstanceID:  inst.instanceID,
								ProcessName: inst.templateName,
								PrevState:   prev,
								NewState:    StateReady,
							})
						} else {
							inst.mu.Unlock()
						}
					}
				} else {
					s.probesFailed.Add(1)
					ngRun++
					okRun = 0
					if ngRun >= ngThresh {
						inst.mu.Lock()
						wasReady := inst.ready && inst.state == StateReady
						if wasReady {
							inst.ready = false
							inst.state = StateRunning
							inst.mu.Unlock()
							s.emitEvent(LifecycleEvent{
								EventType:   "process.unready",
								InstanceID:  inst.instanceID,
								ProcessName: inst.templateName,
								PrevState:   StateReady,
								NewState:    StateRunning,
							})
						} else {
							inst.mu.Unlock()
						}
					}
				}
			}
		}(*readiness, interval, succThresh, readyFailThresh)
	}

	if liveness == nil {
		return
	}
	if liveness.InitialDelay > 0 {
		select {
		case <-time.After(liveness.InitialDelay):
		case <-ctx.Done():
			return
		}
	}
	liveInterval := liveness.Interval
	if liveInterval <= 0 {
		liveInterval = 200 * time.Millisecond
	}
	failThresh := liveness.FailureThreshold
	if failThresh <= 0 {
		failThresh = 3
	}
	consecFail := 0

	for {
		select {
		case <-time.After(liveInterval):
		case <-ctx.Done():
			return
		}
		if err := executeProbe(ctx, *liveness); err == nil {
			s.probesSucceeded.Add(1)
			consecFail = 0
			inst.mu.Lock()
			wasDegraded := inst.state == StateDegraded
			inst.healthy = true
			inst.consecutiveProbeOK++
			inst.consecutiveProbeNG = 0
			if wasDegraded {
				inst.state = StateReady
			}
			inst.mu.Unlock()
			if wasDegraded {
				s.emitEvent(LifecycleEvent{
					EventType:   "process.recovered",
					InstanceID:  inst.instanceID,
					ProcessName: inst.templateName,
					PrevState:   StateDegraded,
					NewState:    StateReady,
				})
			}
		} else {
			s.probesFailed.Add(1)
			consecFail++
			inst.mu.Lock()
			inst.healthy = false
			inst.consecutiveProbeOK = 0
			inst.consecutiveProbeNG = consecFail
			pid := inst.pid
			pgid := inst.pgid
			killGrp := inst.spec.Signals.KillProcessGroup
			if inst.state == StateReady || inst.state == StateRunning {
				inst.state = StateDegraded
			}
			inst.mu.Unlock()

			if consecFail >= failThresh && pid > 0 {
				s.emitEvent(LifecycleEvent{
					EventType:   "process.liveness_failed",
					InstanceID:  inst.instanceID,
					ProcessName: inst.templateName,
					NewState:    StateDegraded,
					PID:         pid,
					Message:     fmt.Sprintf("liveness probe failed %d consecutive times: %v", consecFail, err),
				})
				_ = sendPlatformSignal(pid, pgid, "SIGKILL", killGrp)
				return
			}
		}
	}
}

func executeProbe(parentCtx context.Context, probe ProbeSpec) error {
	timeout := probe.Timeout
	if timeout <= 0 {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	switch probe.Type {
	case ProbeTCP:
		var d net.Dialer
		conn, err := d.DialContext(ctx, "tcp", probe.Target)
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	case ProbeHTTP:
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe.Target, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			return fmt.Errorf("HTTP probe returned status %d", resp.StatusCode)
		}
		return nil
	case ProbeFile:
		info, err := os.Stat(probe.Target)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return fmt.Errorf("probe target %q is a directory", probe.Target)
		}
		return nil
	case ProbeExec:
		cmd := exec.CommandContext(ctx, probe.ExecCommand[0], probe.ExecCommand[1:]...)
		return cmd.Run()
	default:
		return ErrInvalidSpec
	}
}

// Stop gracefully stops a process (or all instances of a template), cancelling any pending backoff timer,
// sending the configured StopSignal, and escalating to SIGKILL if GracePeriod expires before exit.
func (s *Supervisor) Stop(ctx context.Context, nameOrInstanceID string) error {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return err
	}
	for _, inst := range targets {
		if err := s.stopSingleInstance(ctx, inst, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Supervisor) stopSingleInstance(ctx context.Context, inst *managedInstance, isReplacing bool) error {
	inst.mu.Lock()
	inst.stopRequested = !isReplacing
	inst.replacing = isReplacing
	if inst.backoffTimer != nil {
		inst.backoffTimer.Stop()
		inst.backoffTimer = nil
	}
	if inst.probeCancel != nil {
		inst.probeCancel()
	}

	if inst.pid <= 0 || inst.waitDoneCh == nil {
		inst.state = StateStopped
		inst.nextRestartAt = time.Time{}
		inst.mu.Unlock()
		s.mu.Lock()
		s.persistStateLocked()
		s.mu.Unlock()
		return nil
	}

	pid := inst.pid
	pgid := inst.pgid
	sigPolicy := inst.spec.Signals
	waitDone := inst.waitDoneCh
	inst.state = StateStopping
	inst.mu.Unlock()

	_ = sendPlatformSignal(pid, pgid, sigPolicy.StopSignal, sigPolicy.KillProcessGroup)

	graceTimer := time.NewTimer(sigPolicy.GracePeriod)
	defer graceTimer.Stop()

	select {
	case <-waitDone:
		return nil
	case <-graceTimer.C:
		s.escalatedKills.Add(1)
		_ = sendPlatformSignal(pid, pgid, "SIGKILL", sigPolicy.KillProcessGroup)
		select {
		case <-waitDone:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case <-ctx.Done():
		_ = sendPlatformSignal(pid, pgid, "SIGKILL", sigPolicy.KillProcessGroup)
		<-waitDone
		return ctx.Err()
	}
}

// Restart stops and starts a process (or all instances of a process template), resetting crash-loop state.
func (s *Supervisor) Restart(ctx context.Context, nameOrInstanceID string) error {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return err
	}
	for _, inst := range targets {
		if err := s.stopSingleInstance(ctx, inst, true); err != nil {
			return err
		}
		if err := s.startSingleInstance(ctx, inst, false); err != nil {
			return err
		}
	}
	return nil
}

// RollingRestart replaces instances of a multi-instance process template one by one,
// ensuring each restarted instance reaches StateReady before stopping the next instance.
// If any instance fails to start or become ready, RollingRestart aborts immediately so remaining instances stay online.
func (s *Supervisor) RollingRestart(ctx context.Context, templateName string) error {
	targets, err := s.resolveTargetInstances(templateName)
	if err != nil {
		return err
	}
	for _, inst := range targets {
		if err := s.stopSingleInstance(ctx, inst, true); err != nil {
			return err
		}
		if err := s.startSingleInstance(ctx, inst, false); err != nil {
			return fmt.Errorf("rolling restart aborted at %s: %w", inst.instanceID, err)
		}
	}
	return nil
}

// Reload sends the configured ReloadSignal (e.g., SIGHUP) to a running process without stopping it.
func (s *Supervisor) Reload(nameOrInstanceID string) error {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return err
	}
	for _, inst := range targets {
		inst.mu.Lock()
		pid := inst.pid
		pgid := inst.pgid
		sig := inst.spec.Signals.ReloadSignal
		inst.mu.Unlock()
		if pid <= 0 {
			return fmt.Errorf("%w: %s is not running", ErrInvalidTransition, inst.instanceID)
		}
		if err := sendPlatformSignal(pid, pgid, sig, false); err != nil {
			return err
		}
		s.emitEvent(LifecycleEvent{
			EventType:   "process.reloaded",
			InstanceID:  inst.instanceID,
			ProcessName: inst.templateName,
			PID:         pid,
			Signal:      sig,
		})
	}
	return nil
}

// Signal sends an explicit signal name (e.g., "SIGUSR1", "SIGTERM") to a running process.
func (s *Supervisor) Signal(nameOrInstanceID, signalName string) error {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return err
	}
	for _, inst := range targets {
		inst.mu.Lock()
		pid := inst.pid
		pgid := inst.pgid
		inst.mu.Unlock()
		if pid <= 0 {
			return fmt.Errorf("%w: %s is not running", ErrInvalidTransition, inst.instanceID)
		}
		if err := sendPlatformSignal(pid, pgid, signalName, false); err != nil {
			return err
		}
	}
	return nil
}

// Scale dynamically adjusts the number of instances for templateName up or down.
func (s *Supervisor) Scale(ctx context.Context, templateName string, desiredInstances int) error {
	if desiredInstances <= 0 || desiredInstances > 128 {
		return fmt.Errorf("%w: desiredInstances must be between 1 and 128", ErrInvalidSpec)
	}
	s.mu.Lock()
	spec, exists := s.specs[templateName]
	if !exists {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrProcessNotFound, templateName)
	}
	curIDs := append([]string(nil), s.templateToInstances[templateName]...)
	curCount := len(curIDs)
	if desiredInstances == curCount {
		s.mu.Unlock()
		return nil
	}

	// If scaling from 1 to >1, rename the single instance key to templateName#0 if needed
	if curCount == 1 && !strings.Contains(curIDs[0], "#") && desiredInstances > 1 {
		inst0 := s.instances[curIDs[0]]
		delete(s.instances, curIDs[0])
		newID0 := formatInstanceID(templateName, 0, desiredInstances)
		inst0.mu.Lock()
		inst0.instanceID = newID0
		inst0.mu.Unlock()
		s.instances[newID0] = inst0
		curIDs[0] = newID0
	}

	spec.Instances = desiredInstances
	s.specs[templateName] = spec

	if desiredInstances > curCount {
		var newInstances []*managedInstance
		for i := curCount; i < desiredInstances; i++ {
			instID := formatInstanceID(templateName, i, desiredInstances)
			outPol := instanceOutputPolicy(spec.Output, instID)
			outCap, err := newProcessOutputCapture(instID, outPol)
			if err != nil {
				s.mu.Unlock()
				return err
			}
			inst := &managedInstance{
				instanceID:   instID,
				templateName: spec.Name,
				index:        i,
				spec:         spec,
				state:        StateDefined,
				output:       outCap,
			}
			s.instances[instID] = inst
			curIDs = append(curIDs, instID)
			newInstances = append(newInstances, inst)
		}
		s.templateToInstances[templateName] = curIDs
		s.persistStateLocked()
		s.mu.Unlock()

		for _, inst := range newInstances {
			if err := s.startSingleInstance(ctx, inst, false); err != nil {
				return err
			}
		}
		return nil
	}

	// Scale down: stop and remove excess instances from the tail
	toRemoveIDs := curIDs[desiredInstances:]
	s.templateToInstances[templateName] = curIDs[:desiredInstances]
	var toStop []*managedInstance
	for _, id := range toRemoveIDs {
		if inst, ok := s.instances[id]; ok {
			toStop = append(toStop, inst)
		}
	}
	s.mu.Unlock()

	for _, inst := range toStop {
		_ = s.stopSingleInstance(ctx, inst, false)
		inst.output.Close()
	}

	s.mu.Lock()
	for _, id := range toRemoveIDs {
		delete(s.instances, id)
	}
	s.persistStateLocked()
	s.mu.Unlock()
	return nil
}

// Remove stops and unregisters a process template and closes its output resources.
func (s *Supervisor) Remove(ctx context.Context, templateName string) error {
	if err := s.Stop(ctx, templateName); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	ids, ok := s.templateToInstances[templateName]
	if !ok {
		return fmt.Errorf("%w: %q", ErrProcessNotFound, templateName)
	}
	for _, id := range ids {
		if inst, exists := s.instances[id]; exists {
			inst.output.Close()
			delete(s.instances, id)
		}
	}
	delete(s.templateToInstances, templateName)
	delete(s.specs, templateName)
	s.persistStateLocked()
	return nil
}

// StartGroup starts all registered processes belonging to group.
func (s *Supervisor) StartGroup(ctx context.Context, group string) error {
	s.mu.RLock()
	var names []string
	for name, sp := range s.specs {
		if sp.Group == group {
			names = append(names, name)
		}
	}
	s.mu.RUnlock()
	slices.Sort(names)
	for _, name := range names {
		if err := s.Start(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// StopGroup stops all registered processes belonging to group.
func (s *Supervisor) StopGroup(ctx context.Context, group string) error {
	s.mu.RLock()
	var names []string
	for name, sp := range s.specs {
		if sp.Group == group {
			names = append(names, name)
		}
	}
	s.mu.RUnlock()
	slices.Sort(names)
	for _, name := range names {
		if err := s.Stop(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// StartAll validates the dependency DAG across all registered processes and starts them wave by wave.
// Processes in wave N+1 only start after all dependencies in wave N have reached StateReady (for ModeService)
// or StateExited with exit code 0 (for ModeOneshot).
func (s *Supervisor) StartAll(ctx context.Context) error {
	s.mu.RLock()
	specs := make([]ProcessSpec, 0, len(s.specs))
	for _, sp := range s.specs {
		specs = append(specs, sp)
	}
	s.mu.RUnlock()

	if len(specs) == 0 {
		return nil
	}
	waves, err := ValidateSpecsAndTopologicalOrder(specs)
	if err != nil {
		return err
	}

	for _, wave := range waves {
		var wg sync.WaitGroup
		errCh := make(chan error, len(wave))
		for _, procName := range wave {
			wg.Add(1)
			go func(name string) {
				defer wg.Done()
				if err := s.Start(ctx, name); err != nil {
					errCh <- fmt.Errorf("%w: dependency %q failed to start: %v", ErrDependencyFailed, name, err)
					return
				}
				// If it is a ModeOneshot dependency, wait for it to finish cleanly
				targets, err := s.resolveTargetInstances(name)
				if err != nil {
					errCh <- err
					return
				}
				for _, inst := range targets {
					inst.mu.Lock()
					mode := inst.spec.Mode
					waitCh := inst.waitDoneCh
					inst.mu.Unlock()
					if mode == ModeOneshot && waitCh != nil {
						select {
						case <-waitCh:
							inst.mu.Lock()
							code := inst.lastExitCode
							inst.mu.Unlock()
							if code != 0 {
								errCh <- fmt.Errorf("%w: oneshot dependency %q exited with code %d", ErrDependencyFailed, name, code)
								return
							}
						case <-ctx.Done():
							errCh <- ctx.Err()
							return
						}
					}
				}
			}(procName)
		}
		wg.Wait()
		close(errCh)
		if firstErr := <-errCh; firstErr != nil {
			return firstErr
		}
	}
	return nil
}

// StopAll stops all running processes in reverse topological dependency order.
func (s *Supervisor) StopAll(ctx context.Context) error {
	s.mu.RLock()
	specs := make([]ProcessSpec, 0, len(s.specs))
	for _, sp := range s.specs {
		specs = append(specs, sp)
	}
	s.mu.RUnlock()

	waves, err := ValidateSpecsAndTopologicalOrder(specs)
	if err != nil {
		// Fallback to stopping all instances directly if specs had an unresolved dependency
		s.mu.RLock()
		allInsts := make([]*managedInstance, 0, len(s.instances))
		for _, inst := range s.instances {
			allInsts = append(allInsts, inst)
		}
		s.mu.RUnlock()
		for _, inst := range allInsts {
			_ = s.stopSingleInstance(ctx, inst, false)
		}
		return nil
	}

	for i := len(waves) - 1; i >= 0; i-- {
		wave := waves[i]
		var wg sync.WaitGroup
		for _, procName := range wave {
			wg.Add(1)
			go func(name string) {
				defer wg.Done()
				_ = s.Stop(ctx, name)
			}(procName)
		}
		wg.Wait()
	}
	return nil
}

// Shutdown marks the Supervisor closed, cancels all pending backoff timers, stops all managed processes
// in reverse dependency order, and closes output file writers and event subscriptions.
func (s *Supervisor) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for _, inst := range s.instances {
		inst.mu.Lock()
		inst.stopRequested = true
		if inst.backoffTimer != nil {
			inst.backoffTimer.Stop()
			inst.backoffTimer = nil
		}
		inst.mu.Unlock()
	}
	s.mu.Unlock()

	err := s.StopAll(ctx)

	s.mu.Lock()
	for _, inst := range s.instances {
		inst.output.Close()
	}
	s.persistStateLocked()
	s.persistDisallowed = true
	if s.stateStore != nil {
		s.stateStore.ReleaseExclusiveLock()
	}
	s.mu.Unlock()

	s.evMu.Lock()
	for id, ch := range s.subscribers {
		delete(s.subscribers, id)
		close(ch)
	}
	s.evMu.Unlock()
	return err
}

func snapshotInstance(inst *managedInstance) ProcessStatus {
	inst.mu.Lock()
	defer inst.mu.Unlock()

	var uptime time.Duration
	if !inst.startedAt.IsZero() {
		if inst.pid > 0 {
			uptime = time.Now().UTC().Sub(inst.startedAt)
		} else if !inst.stoppedAt.IsZero() {
			uptime = inst.stoppedAt.Sub(inst.startedAt)
		}
	}
	stdoutTotal, _, stdoutDropped := inst.output.stdoutBuf.Stats()
	stderrTotal, _, stderrDropped := inst.output.stderrBuf.Stats()

	return ProcessStatus{
		InstanceID:         inst.instanceID,
		TemplateName:       inst.templateName,
		Group:              inst.spec.Group,
		InstanceIndex:      inst.index,
		State:              inst.state,
		PID:                inst.pid,
		PGID:               inst.pgid,
		Identity:           inst.identity,
		StartedAt:          inst.startedAt,
		StoppedAt:          inst.stoppedAt,
		Uptime:             uptime,
		LastExitCode:       inst.lastExitCode,
		LastSignal:         inst.lastSignal,
		LastError:          inst.lastError,
		RestartCount:       inst.restartCount,
		ConsecutiveFails:   inst.consecutiveFails,
		NextRestartAt:      inst.nextRestartAt,
		Ready:              inst.ready,
		Healthy:            inst.healthy,
		ConsecutiveProbeOK: inst.consecutiveProbeOK,
		ConsecutiveProbeNG: inst.consecutiveProbeNG,
		LastResourceUsage:  inst.lastResourceUsage,
		StdoutLinesTotal:   stdoutTotal,
		StderrLinesTotal:   stderrTotal,
		OutputDroppedLines: stdoutDropped + stderrDropped + inst.output.droppedSub.Load(),
		Spec:               inst.spec.RedactedCopy(),
	}
}

// Status returns the current diagnostic ProcessStatus for an instance or template name.
func (s *Supervisor) Status(nameOrInstanceID string) (ProcessStatus, error) {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return ProcessStatus{}, err
	}
	return snapshotInstance(targets[0]), nil
}

// List returns the sorted ProcessStatus snapshots for all managed instances.
func (s *Supervisor) List() []ProcessStatus {
	s.mu.RLock()
	insts := make([]*managedInstance, 0, len(s.instances))
	for _, inst := range s.instances {
		insts = append(insts, inst)
	}
	s.mu.RUnlock()

	out := make([]ProcessStatus, len(insts))
	for i, inst := range insts {
		out[i] = snapshotInstance(inst)
	}
	slices.SortFunc(out, func(a, b ProcessStatus) int {
		return strings.Compare(a.InstanceID, b.InstanceID)
	})
	return out
}

// RestartHistory returns the restart history records for a process.
func (s *Supervisor) RestartHistory(nameOrInstanceID string) ([]RestartRecord, error) {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return nil, err
	}
	inst := targets[0]
	inst.mu.Lock()
	defer inst.mu.Unlock()
	out := make([]RestartRecord, len(inst.restartHistory))
	copy(out, inst.restartHistory)
	return out, nil
}

// Logs returns the most recent buffered log lines from stdout, stderr, or both (if stream == "").
func (s *Supervisor) Logs(nameOrInstanceID string, stream StreamName, limit int) ([]LogEntry, error) {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return nil, err
	}
	inst := targets[0]
	switch stream {
	case StreamStdout:
		return inst.output.stdoutBuf.Tail(limit), nil
	case StreamStderr:
		return inst.output.stderrBuf.Tail(limit), nil
	default:
		out := append(inst.output.stdoutBuf.Tail(limit), inst.output.stderrBuf.Tail(limit)...)
		slices.SortFunc(out, func(a, b LogEntry) int {
			return a.Timestamp.Compare(b.Timestamp)
		})
		if limit > 0 && len(out) > limit {
			out = out[len(out)-limit:]
		}
		return out, nil
	}
}

// SubscribeLogs creates a live non-blocking log stream subscription for nameOrInstanceID.
func (s *Supervisor) SubscribeLogs(nameOrInstanceID string, bufferSize int, policy SlowConsumerPolicy) (*LogSubscription, error) {
	targets, err := s.resolveTargetInstances(nameOrInstanceID)
	if err != nil {
		return nil, err
	}
	return targets[0].output.Subscribe(bufferSize, policy), nil
}
