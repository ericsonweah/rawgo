//go:build unix

package unified

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
)

func subprocessProcessGroupSupported() bool {
	return true
}

func subprocessRLimitSupported() bool {
	return true
}

func configureWorkerCmdProcessGroup(cmd *exec.Cmd, isolate bool) {
	if cmd == nil || !isolate {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

func signalProcessGroupInterrupt(pgid int) error {
	if pgid <= 1 {
		return nil
	}
	err := syscall.Kill(-pgid, syscall.SIGINT)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func signalProcessGroupKill(pgid int) error {
	if pgid <= 1 {
		return nil
	}
	err := syscall.Kill(-pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func isProcessGroupAlive(pgid int) bool {
	if pgid <= 1 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	if err == nil {
		return true
	}
	return !errors.Is(err, syscall.ESRCH)
}

func isProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return !errors.Is(err, syscall.ESRCH)
}

func extractProcessMaxRSSBytes(ps *os.ProcessState) uint64 {
	if ps == nil {
		return 0
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil || ru.Maxrss <= 0 {
		return 0
	}
	rss := uint64(ru.Maxrss)
	// On XNU (darwin/ios), ru_maxrss is reported directly in bytes.
	// On Linux and *BSD/SysV Unix kernels, ru_maxrss is reported in KiB (1024 bytes).
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return rss
	}
	return rss * 1024
}

func rlimFieldToUint64[T ~int64 | ~uint64](v T) (val uint64, unlimitedNeg bool) {
	if v < 0 {
		return ^uint64(0), true
	}
	return uint64(v), false
}

func setRlimField[T ~int64 | ~uint64](dst *T, requested uint64) {
	probe := ^T(0)
	if probe < 0 {
		// Signed int64 Rlimit field (e.g. FreeBSD / DragonFly).
		const maxSigned = uint64(1<<63 - 1)
		if requested > maxSigned {
			*dst = T(maxSigned)
			return
		}
	}
	*dst = T(requested)
}

func isUnsupportedRLimitErr(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOSYS)
}

func applySingleUnixRLimit(name string, resource int, requested uint64, optionalOnKernelReject bool) (SubprocessRLimitEntry, error) {
	entry := SubprocessRLimitEntry{
		Resource:  name,
		Requested: requested,
	}
	var cur syscall.Rlimit
	if err := syscall.Getrlimit(resource, &cur); err != nil {
		if optionalOnKernelReject && isUnsupportedRLimitErr(err) {
			entry.Skipped = true
			entry.Reason = err.Error()
			return entry, nil
		}
		return entry, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   fmt.Sprintf("getrlimit(%s) failed", name),
			Cause:     err,
		}
	}

	hardMax, negInf := rlimFieldToUint64(cur.Max)
	softCur, _ := rlimFieldToUint64(cur.Cur)
	entry.HardMax = hardMax

	effective := requested
	clamped := false
	if !negInf && effective > hardMax {
		effective = hardMax
		clamped = true
	}

	var next syscall.Rlimit
	setRlimField(&next.Cur, effective)
	setRlimField(&next.Max, effective)

	err := syscall.Setrlimit(resource, &next)
	if err != nil {
		// Fallback 1: preserve existing hard limit cur.Max while lowering Cur when
		// the kernel rejects lowering Max to effective.
		fallback := cur
		setRlimField(&fallback.Cur, effective)
		if fbErr := syscall.Setrlimit(resource, &fallback); fbErr == nil {
			err = nil
		}
	}
	if err != nil && resource == syscall.RLIMIT_NOFILE && errors.Is(err, syscall.EINVAL) {
		// Fallback 2 (Darwin/BSD OPEN_MAX nuance): when cur.Max is RLIM_INFINITY
		// and requested exceeds kern.maxfilesperproc / OPEN_MAX, clamp to softCur / 10240.
		capVal := softCur
		if capVal == 0 || capVal > 10240 {
			capVal = 10240
		}
		if capVal >= 16 && capVal < effective {
			effective = capVal
			clamped = true
			setRlimField(&next.Cur, effective)
			setRlimField(&next.Max, effective)
			if retryErr := syscall.Setrlimit(resource, &next); retryErr == nil {
				err = nil
			}
		}
	}
	if err != nil {
		if optionalOnKernelReject && isUnsupportedRLimitErr(err) {
			entry.Skipped = true
			entry.Reason = err.Error()
			return entry, nil
		}
		return entry, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   fmt.Sprintf("setrlimit(%s, %d) failed", name, effective),
			Cause:     err,
		}
	}

	if resource == syscall.RLIMIT_FSIZE {
		// Ignore SIGXFSZ so writes exceeding RLIMIT_FSIZE deterministically surface EFBIG
		// to the Go worker handler instead of abruptly killing the Go runtime.
		signal.Ignore(syscall.SIGXFSZ)
	}

	entry.Effective = effective
	entry.Applied = true
	entry.Clamped = clamped
	return entry, nil
}

func applySubprocessResourceLimitsPlatform(profile SubprocessResourceProfile) (SubprocessRLimitReport, error) {
	report := SubprocessRLimitReport{
		Supported: true,
	}
	type spec struct {
		name     string
		resource int
		val      uint64
		optional bool
	}
	specs := []spec{
		{name: "RLIMIT_CPU", resource: syscall.RLIMIT_CPU, val: profile.MaxCPUTimeSeconds, optional: false},
		{name: "RLIMIT_FSIZE", resource: syscall.RLIMIT_FSIZE, val: profile.MaxFileSizeBytes, optional: false},
		{name: "RLIMIT_NOFILE", resource: syscall.RLIMIT_NOFILE, val: profile.MaxOpenFiles, optional: false},
		{name: "RLIMIT_DATA", resource: syscall.RLIMIT_DATA, val: profile.MaxDataSegBytes, optional: true},
	}
	for _, s := range specs {
		if s.val == 0 {
			continue
		}
		entry, err := applySingleUnixRLimit(s.name, s.resource, s.val, s.optional)
		report.Entries = append(report.Entries, entry)
		if err != nil {
			return report, err
		}
		if entry.Skipped {
			report.SkippedRLimits = append(report.SkippedRLimits, entry.Resource)
			continue
		}
		if entry.Applied {
			report.AppliedRLimits = append(report.AppliedRLimits, entry.Resource)
		}
		if entry.Clamped {
			report.ClampedRLimits = append(report.ClampedRLimits, entry.Resource)
		}
	}
	return report, nil
}
