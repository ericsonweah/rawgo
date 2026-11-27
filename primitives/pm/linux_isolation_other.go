//go:build !linux

package pm

import (
	"fmt"
	"os/exec"
	"runtime"
)

func applyLinuxIsolationSysProcAttr(_ *exec.Cmd, cfg *LinuxIsolationConfig) error {
	if cfg == nil || !cfg.NamespacesEnabled() {
		return nil
	}
	return fmt.Errorf("%w (running on %s/%s)", ErrLinuxIsolationUnsupported, runtime.GOOS, runtime.GOARCH)
}
