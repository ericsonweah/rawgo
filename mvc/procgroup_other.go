//go:build !unix

package mvc

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
)

func configureSupervisedProcessGroup(_ *exec.Cmd) {}

func terminateSupervisedProcessGroup(cmd *exec.Cmd, pid int, force bool) {
	if runtime.GOOS == "windows" && pid > 0 {
		args := []string{"/T", "/PID", strconv.Itoa(pid)}
		if force {
			args = append([]string{"/F"}, args...)
		}
		_ = exec.Command("taskkill", args...).Run()
	}
	if cmd != nil && cmd.Process != nil {
		if !force {
			if err := cmd.Process.Signal(os.Interrupt); err == nil {
				return
			}
		}
		_ = cmd.Process.Kill()
	}
}

func isSupervisedProcessGroupDead(_ int) error {
	return nil
}
