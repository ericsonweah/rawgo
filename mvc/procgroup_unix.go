//go:build unix

package mvc

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureSupervisedProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateSupervisedProcessGroup(cmd *exec.Cmd, pid int, force bool) {
	if pid > 0 {
		sig := syscall.SIGTERM
		if force {
			sig = syscall.SIGKILL
		}
		_ = syscall.Kill(-pid, sig)
		return
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func isSupervisedProcessGroupDead(pid int) error {
	err := syscall.Kill(-pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err == nil {
		return errors.New("process group still alive")
	}
	return err
}
