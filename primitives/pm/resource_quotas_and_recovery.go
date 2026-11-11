package pm

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// AcquireExclusiveLock acquires an exclusive OS flock on supervisor.lock inside StateStore's directory.
func (s *StateStore) AcquireExclusiveLock() error {
	if s == nil || s.rootDir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockFile != nil {
		return nil
	}
	lockPath := filepath.Join(s.rootDir, "supervisor.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := tryPlatformFlockExclusive(f); err != nil {
		_ = f.Close()
		return err
	}
	s.lockFile = f
	return nil
}

// ReleaseExclusiveLock releases any exclusive OS flock held by this StateStore.
func (s *StateStore) ReleaseExclusiveLock() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockFile != nil {
		releasePlatformFlock(s.lockFile)
		_ = s.lockFile.Close()
		s.lockFile = nil
	}
}

// Detach closes the Supervisor's background probes, output file handles, event channels, and state lock
// WITHOUT stopping or signaling running child processes, allowing a control-plane or agent upgrade/restart
// to hand off live workloads cleanly to a subsequent Supervisor calling RecoverAndReconcile.
func (s *Supervisor) Detach(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.persistStateLocked()
	s.persistDisallowed = true
	for _, inst := range s.instances {
		inst.mu.Lock()
		if inst.backoffTimer != nil {
			inst.backoffTimer.Stop()
			inst.backoffTimer = nil
		}
		if inst.probeCancel != nil {
			inst.probeCancel()
		}
		inst.mu.Unlock()
		inst.output.Close()
	}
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
	return nil
}

// RecoverAndReconcileWithSecrets loads persisted state from StateDir, restores ProcessSpecs (merging any
// fresh secret environment variables returned by secretProvider instead of persisted "[REDACTED]" placeholders),
// and re-adopts verified-alive surviving processes into active supervision so Status, Stop, Restart, probes,
// and resource quotas continue operating without duplicate spawns.
func (s *Supervisor) RecoverAndReconcileWithSecrets(secretProvider func(processName string) map[string]string) (*RecoveryReport, error) {
	if s.stateStore == nil {
		return &RecoveryReport{RecoveredAtUTC: time.Now().UTC()}, nil
	}
	snap, err := s.stateStore.Load()
	if err != nil {
		return nil, err
	}
	report := &RecoveryReport{
		RecoveredAtUTC: time.Now().UTC(),
	}
	if snap == nil {
		return report, nil
	}

	for _, sp := range snap.Specs {
		if secretProvider != nil {
			if fresh := secretProvider(sp.Name); len(fresh) > 0 {
				if sp.Env == nil {
					sp.Env = make(map[string]string, len(fresh))
				}
				for k, v := range fresh {
					sp.Env[k] = v
				}
			}
		}
		s.mu.RLock()
		_, alreadyRegistered := s.specs[sp.Name]
		s.mu.RUnlock()
		if !alreadyRegistered {
			if err := s.Register(sp); err == nil {
				report.RestoredSpecs++
			}
		}
	}

	type adoptedEntry struct {
		inst *managedInstance
		rec  PersistedInstanceRecord
		spec ProcessSpec
	}
	var adopted []adoptedEntry

	s.mu.Lock()
	for id, pInst := range snap.Instances {
		sp, ok := s.specs[pInst.TemplateName]
		if !ok {
			continue
		}
		alive, verified := s.stateStore.VerifyPersistedIdentity(pInst.Identity, sp.CommandFingerprint())
		if !alive {
			report.StaleDeadInstances = append(report.StaleDeadInstances, id)
			s.stateStore.RemoveInstanceLease(id)
			continue
		}
		if !verified {
			report.IdentityMismatches = append(report.IdentityMismatches, id)
			continue
		}
		report.VerifiedAlivePIDs = append(report.VerifiedAlivePIDs, pInst.Identity.PID)
		if inst, exists := s.instances[id]; exists && inst != nil {
			adopted = append(adopted, adoptedEntry{inst: inst, rec: pInst, spec: sp})
			report.AdoptedInstances = append(report.AdoptedInstances, id)
		}
	}

	for _, item := range adopted {
		waitDoneCh := make(chan struct{})
		readyCh := make(chan struct{})
		probeCtx, probeCancel := context.WithCancel(context.Background())

		item.inst.mu.Lock()
		item.inst.pid = item.rec.Identity.PID
		item.inst.pgid = item.rec.Identity.PGID
		item.inst.identity = item.rec.Identity
		item.inst.startedAt = item.rec.Identity.StartedAt
		item.inst.restartCount = item.rec.RestartCount
		item.inst.lastExitCode = item.rec.LastExitCode
		item.inst.waitDoneCh = waitDoneCh
		item.inst.readyCh = readyCh
		item.inst.probeCancel = probeCancel
		item.inst.healthy = true
		if item.spec.ReadinessProbe == nil || item.rec.State == StateReady {
			item.inst.state = StateReady
			item.inst.ready = true
			close(readyCh)
		} else {
			item.inst.state = StateRunning
			item.inst.ready = false
		}
		item.inst.mu.Unlock()

		if item.spec.ReadinessProbe != nil || item.spec.LivenessProbe != nil {
			go s.runProbesLoop(probeCtx, item.inst, readyCh)
		}
		if item.spec.Resources.Enabled() {
			go s.runResourceQuotaLoop(probeCtx, item.inst)
		}
		go s.monitorAdoptedProcess(item.inst, item.rec.Identity.PID, item.rec.Identity.PGID, item.spec, waitDoneCh, probeCancel)
	}

	s.persistStateLocked()
	s.mu.Unlock()
	return report, nil
}

func (s *Supervisor) monitorAdoptedProcess(
	inst *managedInstance,
	pid int,
	pgid int,
	spec ProcessSpec,
	waitDoneCh chan struct{},
	probeCancel context.CancelFunc,
) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		s.mu.RLock()
		closed := s.closed
		s.mu.RUnlock()
		if closed {
			// If Detach closed the supervisor without stopping children, exit the monitor quietly.
			inst.mu.Lock()
			stopReq := inst.stopRequested || inst.replacing
			inst.mu.Unlock()
			if !stopReq {
				return
			}
		}
		if !isPlatformPIDAlive(pid) {
			break
		}
	}

	probeCancel()
	if spec.Signals.KillProcessGroup && pgid > 1 {
		_ = sendPlatformSignal(pid, pgid, "SIGKILL", true)
	}
	now := time.Now().UTC()
	if s.stateStore != nil {
		s.stateStore.RemoveInstanceLease(inst.instanceID)
	}

	inst.mu.Lock()
	prevState := inst.state
	inst.pid = 0
	inst.pgid = 0
	inst.ready = false
	inst.stoppedAt = now
	quotaReason := inst.quotaViolated
	if quotaReason != "" {
		inst.lastResourceUsage.ViolationReason = quotaReason
		inst.lastError = ErrResourceLimitExceeded.Error() + ": " + quotaReason
	}
	stopReq := inst.stopRequested
	replacing := inst.replacing
	curSpec := inst.spec

	var shouldRestart bool
	if stopReq || replacing {
		inst.state = StateStopped
		s.processesStopped.Add(1)
	} else if quotaReason != "" {
		inst.state = StateFailed
		inst.consecutiveFails++
		s.processesFailed.Add(1)
		if (curSpec.RestartPolicy == RestartAlways || curSpec.RestartPolicy == RestartOnFailure) &&
			!curSpec.Resources.DisableRestartOnViolation {
			shouldRestart = true
		}
	} else {
		inst.state = StateExited
		s.processesExited.Add(1)
		if curSpec.Mode == ModeService && curSpec.RestartPolicy == RestartAlways {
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
	})

	if shouldRestart {
		s.scheduleAutomaticRestart(inst, pid, 0, "", now)
	}
}

func (s *Supervisor) runResourceQuotaLoop(ctx context.Context, inst *managedInstance) {
	inst.mu.Lock()
	limits := inst.spec.Resources
	interval := limits.SampleInterval
	inst.mu.Unlock()
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		inst.mu.Lock()
		pid := inst.pid
		pgid := inst.pgid
		spec := inst.spec
		limits = spec.Resources
		inst.mu.Unlock()
		if pid <= 0 {
			return
		}

		sample := sampleLiveProcessGroup(ctx, pid, pgid, spec.WorkingDir, limits.MaxWorkDirBytes > 0)
		if !sample.Supported {
			continue
		}

		var violation string
		if limits.MaxMemoryRSSBytes > 0 && sample.MaxRSSBytes > limits.MaxMemoryRSSBytes {
			violation = fmt.Sprintf("rss_bytes %d exceeded max_memory_rss_bytes %d", sample.MaxRSSBytes, limits.MaxMemoryRSSBytes)
		} else if limits.MaxCPUTime > 0 && (sample.UserCPUTime+sample.SystemCPUTime) > limits.MaxCPUTime {
			violation = fmt.Sprintf("cpu_time %s exceeded max_cpu_time %s", sample.UserCPUTime+sample.SystemCPUTime, limits.MaxCPUTime)
		} else if limits.MaxChildProcesses > 0 && sample.ProcessGroupCount > limits.MaxChildProcesses {
			violation = fmt.Sprintf("process_group_count %d exceeded max_child_processes %d", sample.ProcessGroupCount, limits.MaxChildProcesses)
		} else if limits.MaxWorkDirBytes > 0 && sample.WorkDirBytes > limits.MaxWorkDirBytes {
			violation = fmt.Sprintf("work_dir_bytes %d exceeded max_work_dir_bytes %d", sample.WorkDirBytes, limits.MaxWorkDirBytes)
		}

		inst.mu.Lock()
		if sample.MaxRSSBytes < inst.lastResourceUsage.MaxRSSBytes {
			sample.MaxRSSBytes = inst.lastResourceUsage.MaxRSSBytes
		}
		if violation != "" && inst.quotaViolated == "" {
			inst.quotaViolated = violation
			sample.ViolationReason = violation
		}
		inst.lastResourceUsage = sample
		killGrp := spec.Signals.KillProcessGroup
		inst.mu.Unlock()

		if violation != "" {
			s.quotaViolations.Add(1)
			s.emitEvent(LifecycleEvent{
				EventType:   "process.quota_exceeded",
				InstanceID:  inst.instanceID,
				ProcessName: inst.templateName,
				Group:       spec.Group,
				NewState:    StateFailed,
				PID:         pid,
				Message:     violation,
			})
			_ = sendPlatformSignal(pid, pgid, "SIGKILL", killGrp)
			return
		}
	}
}

func sampleLiveProcessGroup(ctx context.Context, pid, pgid int, workDir string, checkWorkDir bool) ResourceUsage {
	now := time.Now().UTC()
	out := ResourceUsage{
		CollectedAtUTC: now,
	}
	if runtime.GOOS == "linux" {
		if rss, cpuDur, count, ok := sampleProcFSLinux(pid, pgid); ok {
			out.Supported = true
			out.MaxRSSBytes = rss
			out.UserCPUTime = cpuDur
			out.ProcessGroupCount = count
		}
	}
	if !out.Supported && runtime.GOOS != "windows" {
		if rss, cpuDur, count, ok := samplePOSIXPS(ctx, pid, pgid); ok {
			out.Supported = true
			out.MaxRSSBytes = rss
			out.UserCPUTime = cpuDur
			out.ProcessGroupCount = count
		}
	}
	if checkWorkDir && workDir != "" {
		out.Supported = true
		out.WorkDirBytes = computeDirBytesBounded(workDir, 4096)
	}
	return out
}

func sampleProcFSLinux(targetPID, targetPGID int) (rssBytes int64, cpuTime time.Duration, count int, ok bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, 0, 0, false
	}
	pageSize := int64(os.Getpagesize())
	const clkTck = 100 // Standard Linux USER_HZ
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		p, err := strconv.Atoi(ent.Name())
		if err != nil || p <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "stat"))
		if err != nil {
			continue
		}
		closeParen := bytes.LastIndexByte(raw, ')')
		if closeParen < 0 || closeParen+2 >= len(raw) {
			continue
		}
		fields := strings.Fields(string(raw[closeParen+2:]))
		// fields[0]=state, fields[1]=ppid, fields[2]=pgrp, ..., fields[11]=utime, fields[12]=stime, ..., fields[21]=rss
		if len(fields) < 22 {
			continue
		}
		pgrp, _ := strconv.Atoi(fields[2])
		if p != targetPID && (targetPGID <= 1 || pgrp != targetPGID) {
			continue
		}
		utimeTicks, _ := strconv.ParseInt(fields[11], 10, 64)
		stimeTicks, _ := strconv.ParseInt(fields[12], 10, 64)
		rssPages, _ := strconv.ParseInt(fields[21], 10, 64)

		count++
		rssBytes += rssPages * pageSize
		cpuTime += time.Duration((utimeTicks+stimeTicks)*int64(time.Second/clkTck))
	}
	return rssBytes, cpuTime, count, count > 0
}

func samplePOSIXPS(parentCtx context.Context, targetPID, targetPGID int) (rssBytes int64, cpuTime time.Duration, count int, ok bool) {
	pCtx, cancel := context.WithTimeout(parentCtx, 500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(pCtx, "/bin/ps", "-axo", "pid=,pgid=,rss=,time=")
	raw, err := cmd.Output()
	if err != nil {
		return 0, 0, 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		p, err1 := strconv.Atoi(fields[0])
		pg, err2 := strconv.Atoi(fields[1])
		rssKB, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		if p != targetPID && (targetPGID <= 1 || pg != targetPGID) {
			continue
		}
		count++
		rssBytes += rssKB * 1024
		cpuTime += parsePSTimeDuration(fields[3])
	}
	return rssBytes, cpuTime, count, count > 0
}

func parsePSTimeDuration(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	var days int
	if dash := strings.IndexByte(val, '-'); dash >= 0 {
		days, _ = strconv.Atoi(val[:dash])
		val = val[dash+1:]
	}
	parts := strings.Split(val, ":")
	var hours, mins int
	var secs float64
	switch len(parts) {
	case 3:
		hours, _ = strconv.Atoi(parts[0])
		mins, _ = strconv.Atoi(parts[1])
		secs, _ = strconv.ParseFloat(parts[2], 64)
	case 2:
		mins, _ = strconv.Atoi(parts[0])
		secs, _ = strconv.ParseFloat(parts[1], 64)
	default:
		return 0
	}
	total := time.Duration(days*24+hours)*time.Hour +
		time.Duration(mins)*time.Minute +
		time.Duration(secs*float64(time.Second))
	return total
}

func computeDirBytesBounded(dir string, maxEntries int) int64 {
	var total int64
	visited := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		visited++
		if maxEntries > 0 && visited > maxEntries {
			return fs.SkipAll
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
