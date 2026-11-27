//go:build linux

package pm

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func applyLinuxIsolationSysProcAttr(cmd *exec.Cmd, cfg *LinuxIsolationConfig) error {
	if cfg == nil || !cfg.NamespacesEnabled() {
		return nil
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	var flags uintptr
	if cfg.UnshareUTS {
		flags |= syscall.CLONE_NEWUTS
	}
	if cfg.UnshareIPC {
		flags |= syscall.CLONE_NEWIPC
	}
	if cfg.UnsharePID {
		flags |= syscall.CLONE_NEWPID
	}
	if cfg.UnshareNet {
		flags |= syscall.CLONE_NEWNET
	}
	if cfg.UnshareMount {
		flags |= syscall.CLONE_NEWNS
		cmd.SysProcAttr.Unshareflags |= syscall.CLONE_NEWNS
	}
	if cfg.UnshareUser {
		flags |= syscall.CLONE_NEWUSER
		size := cfg.IDMapSize
		if size <= 0 {
			size = 1
		}
		uidHost := cfg.HostUIDMapBase
		gidHost := cfg.HostGIDMapBase
		cmd.SysProcAttr.UidMappings = []syscall.SysProcIDMap{
			{ContainerID: 0, HostID: uidHost, Size: size},
		}
		cmd.SysProcAttr.GidMappings = []syscall.SysProcIDMap{
			{ContainerID: 0, HostID: gidHost, Size: size},
		}
		cmd.SysProcAttr.GidMappingsEnableSetgroups = false
	}
	if chroot := strings.TrimSpace(cfg.ChrootDir); chroot != "" {
		cmd.SysProcAttr.Chroot = filepath.Clean(chroot)
	}
	cmd.SysProcAttr.Cloneflags |= flags
	return nil
}
