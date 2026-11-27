package pm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrLinuxIsolationUnsupported is returned when Linux kernel namespaces are requested on a non-Linux OS.
var ErrLinuxIsolationUnsupported = errors.New("pm: linux kernel namespace isolation is unsupported on this host OS")

// LinuxIsolationConfig configures Linux kernel namespaces, rootless userns UID/GID mapping,
// chroot jail, and unified cgroup v2 slice attachment for a supervised process.
type LinuxIsolationConfig struct {
	UnshareUTS       bool   `json:"unshare_uts,omitempty"`
	UnshareIPC       bool   `json:"unshare_ipc,omitempty"`
	UnsharePID       bool   `json:"unshare_pid,omitempty"`
	UnshareNet       bool   `json:"unshare_net,omitempty"`
	UnshareMount     bool   `json:"unshare_mount,omitempty"`
	UnshareUser      bool   `json:"unshare_user,omitempty"`
	HostUIDMapBase   int    `json:"host_uid_map_base,omitempty"` // e.g. 100000 (maps container 0 -> hostUID)
	HostGIDMapBase   int    `json:"host_gid_map_base,omitempty"`
	IDMapSize        int    `json:"id_map_size,omitempty"`
	ChrootDir        string `json:"chroot_dir,omitempty"`
	CgroupV2SliceDir string `json:"cgroup_v2_slice_dir,omitempty"`
}

// NamespacesEnabled reports whether any Linux kernel namespace or chroot flag is requested.
func (c *LinuxIsolationConfig) NamespacesEnabled() bool {
	if c == nil {
		return false
	}
	return c.UnshareUTS || c.UnshareIPC || c.UnsharePID || c.UnshareNet || c.UnshareMount || c.UnshareUser || strings.TrimSpace(c.ChrootDir) != ""
}

// attachProcessToCgroupV2Slice writes pid to <CgroupV2SliceDir>/cgroup.procs when configured.
func attachProcessToCgroupV2Slice(cfg *LinuxIsolationConfig, pid int) error {
	if cfg == nil || pid <= 0 {
		return nil
	}
	sliceDir := strings.TrimSpace(cfg.CgroupV2SliceDir)
	if sliceDir == "" {
		return nil
	}
	cleanDir := filepath.Clean(sliceDir)
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return fmt.Errorf("pm: create cgroupv2 slice %q: %w", cleanDir, err)
	}
	procsPath := filepath.Join(cleanDir, "cgroup.procs")
	if err := os.WriteFile(procsPath, []byte(fmt.Sprintf("%d\n", pid)), 0o644); err != nil {
		return fmt.Errorf("pm: attach pid %d to cgroupv2 %q: %w", pid, procsPath, err)
	}
	return nil
}
