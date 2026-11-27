//go:build !unix

package unified

import (
	"os"
	"os/exec"
	"runtime"
)

func subprocessProcessGroupSupported() bool {
	return false
}

func subprocessRLimitSupported() bool {
	return false
}

func configureWorkerCmdProcessGroup(_ *exec.Cmd, _ bool) {
	// Non-Unix platforms fall back to direct process signaling and disclose
	// ProcessGroupSupported: false in SubprocessResourceTelemetry.
}

func signalProcessGroupInterrupt(_ int) error {
	return nil
}

func signalProcessGroupKill(_ int) error {
	return nil
}

func isProcessGroupAlive(_ int) bool {
	return false
}

func isProcessAlive(_ int) bool {
	return false
}

func extractProcessMaxRSSBytes(_ *os.ProcessState) uint64 {
	return 0
}

func applySubprocessResourceLimitsPlatform(profile SubprocessResourceProfile) (SubprocessRLimitReport, error) {
	report := SubprocessRLimitReport{
		Supported: false,
	}
	reason := "OS setrlimit unsupported on " + runtime.GOOS
	recordSkipped := func(name string, val uint64) {
		if val == 0 {
			return
		}
		report.SkippedRLimits = append(report.SkippedRLimits, name)
		report.Entries = append(report.Entries, SubprocessRLimitEntry{
			Resource:  name,
			Requested: val,
			Skipped:   true,
			Reason:    reason,
		})
	}
	recordSkipped("RLIMIT_CPU", profile.MaxCPUTimeSeconds)
	recordSkipped("RLIMIT_FSIZE", profile.MaxFileSizeBytes)
	recordSkipped("RLIMIT_NOFILE", profile.MaxOpenFiles)
	recordSkipped("RLIMIT_DATA", profile.MaxDataSegBytes)
	return report, nil
}
