//go:build unix

package pm

import (
	"errors"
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
		ProcessGroups:           true,
		DescendantCleanupByPGID: true,
		PosixSignals:            true,
		GracefulReloadSignal:    true,
		ResourceUsageFromWait:   true,
		UnixDomainControlSocket: true,
	}
}

func configurePlatformSysProcAttr(cmd *exec.Cmd, createProcessGroup bool) {
	if createProcessGroup {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setpgid: true,
		}
	}
}

func resolveProcessGroupID(pid int, createdGroup bool) int {
	if pid <= 0 {
		return 0
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 0 {
		return pgid
	}
	if createdGroup {
		return pid
	}
	return 0
}

func parseSignalName(name string) (syscall.Signal, error) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "SIGTERM", "TERM", "":
		return syscall.SIGTERM, nil
	case "SIGINT", "INT":
		return syscall.SIGINT, nil
	case "SIGQUIT", "QUIT":
		return syscall.SIGQUIT, nil
	case "SIGHUP", "HUP":
		return syscall.SIGHUP, nil
	case "SIGUSR1", "USR1":
		return syscall.SIGUSR1, nil
	case "SIGUSR2", "USR2":
		return syscall.SIGUSR2, nil
	case "SIGKILL", "KILL":
		return syscall.SIGKILL, nil
	default:
		return 0, fmt.Errorf("%w: unsupported signal %q", ErrInvalidSpec, name)
	}
}

func sendPlatformSignal(pid, pgid int, sigName string, signalProcessGroup bool) error {
	if pid <= 0 {
		return ErrProcessNotFound
	}
	sig, err := parseSignalName(sigName)
	if err != nil {
		return err
	}
	if signalProcessGroup && pgid > 1 {
		err = syscall.Kill(-pgid, sig)
		if err == nil || errors.Is(err, syscall.ESRCH) {
			return nil
		}
	}
	err = syscall.Kill(pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func isPlatformPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func extractExitAndResourceUsage(state *os.ProcessState) (exitCode int, signalName string, usage ResourceUsage) {
	now := time.Now().UTC()
	usage = ResourceUsage{
		Supported:      true,
		CollectedAtUTC: now,
	}
	if state == nil {
		return -1, "", usage
	}
	exitCode = state.ExitCode()
	if ws, ok := state.Sys().(syscall.WaitStatus); ok {
		if ws.Signaled() {
			sig := ws.Signal()
			signalName = sig.String()
			if exitCode < 0 {
				exitCode = 128 + int(sig)
			}
		}
	}
	usage.UserCPUTime = state.UserTime()
	usage.SystemCPUTime = state.SystemTime()
	if ru, ok := state.SysUsage().(*syscall.Rusage); ok && ru != nil {
		// On Darwin ru_maxrss is in bytes; on Linux it is in kilobytes.
		if runtime.GOOS == "darwin" {
			usage.MaxRSSBytes = int64(ru.Maxrss)
		} else {
			usage.MaxRSSBytes = int64(ru.Maxrss) * 1024
		}
	}
	return exitCode, signalName, usage
}

func shellCommandArgs(commandLine string) (string, []string) {
	return "/bin/sh", []string{"-c", commandLine}
}

func verifyPlatformProcessIdentity(id ProcessIdentity) bool {
	if id.PID <= 0 {
		return false
	}
	if id.PGID > 1 {
		if pgid, err := syscall.Getpgid(id.PID); err == nil && pgid > 0 && pgid != id.PGID {
			return false
		}
	}
	return true
}

func tryPlatformFlockExclusive(f *os.File) error {
	if f == nil {
		return nil
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("%w: %v", ErrStateDirLocked, err)
	}
	return nil
}

func releasePlatformFlock(f *os.File) {
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}
}

