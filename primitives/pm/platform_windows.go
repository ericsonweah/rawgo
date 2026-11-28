//go:build windows

package pm

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// PlatformCapabilities describes the process-supervision features supported on the current OS.
type PlatformCapabilities struct {
	OS                      string `json:"os"`
	Arch                    string `json:"arch"`
	ProcessGroups           bool   `json:"process_groups"`
	DescendantCleanupByPGID bool   `json:"descendant_cleanup_by_pgid"`
	PosixSignals            bool   `json:"posix_signals"`
	GracefulReloadSignal    bool   `json:"graceful_reload_signal"`
	ResourceUsageFromWait   bool   `json:"resource_usage_from_wait"`
	UnixDomainControlSocket bool   `json:"unix_domain_control_socket"`
}

// CurrentPlatformCapabilities returns the verified capability matrix for the running operating system.
func CurrentPlatformCapabilities() PlatformCapabilities {
	return PlatformCapabilities{
		OS:                      runtime.GOOS,
		Arch:                    runtime.GOARCH,
		ProcessGroups:           false,
		DescendantCleanupByPGID: false,
		PosixSignals:            false,
		GracefulReloadSignal:    false,
		ResourceUsageFromWait:   true,
		UnixDomainControlSocket: false,
	}
}

func configurePlatformSysProcAttr(_ *exec.Cmd, _ bool) {}

func resolveProcessGroupID(pid int, _ bool) int {
	return pid
}

func sendPlatformSignal(pid, _ int, sigName string, _ bool) error {
	if pid <= 0 {
		return ErrProcessNotFound
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	upper := strings.ToUpper(strings.TrimSpace(sigName))
	switch upper {
	case "SIGKILL", "KILL", "SIGTERM", "TERM", "SIGINT", "INT", "":
		return proc.Kill()
	default:
		return fmt.Errorf("%w: signal %q is not supported on %s", ErrUnsupportedPlatformOp, sigName, runtime.GOOS)
	}
}

func isPlatformPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var exitCode uint32
	if err := syscall.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	return exitCode == 259 // STILL_ACTIVE
}

func extractExitAndResourceUsage(state *os.ProcessState) (exitCode int, signalName string, usage ResourceUsage) {
	usage = ResourceUsage{
		Supported:      true,
		CollectedAtUTC: time.Now().UTC(),
	}
	if state == nil {
		return -1, "", usage
	}
	usage.UserCPUTime = state.UserTime()
	usage.SystemCPUTime = state.SystemTime()
	return state.ExitCode(), "", usage
}

func shellCommandArgs(commandLine string) (string, []string) {
	return "cmd.exe", []string{"/C", commandLine}
}

func verifyPlatformProcessIdentity(id ProcessIdentity) bool {
	return id.PID > 0
}

func tryPlatformFlockExclusive(_ *os.File) error {
	return nil
}

func releasePlatformFlock(_ *os.File) {}
