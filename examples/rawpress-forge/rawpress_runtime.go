package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

// DefaultHostWordPressSource is the authoritative local WordPress + RawPress checkout discovered on the host.
// It can be overridden via RAWPRESS_FORGE_WP_SOURCE for Linux or custom server layouts.
const DefaultHostWordPressSource = "/Users/ericsonweah/Sites/projects/javascript/node/wordpress/www.rawpress.org"

// ErrRollbackSchemaIncompatible is returned when an operator requests automatic code rollback to a release
// whose SchemaVersion is older than the database's current MinCompatibleSchemaVersion (irreversible migration).
var ErrRollbackSchemaIncompatible = errors.New("forge: automatic code rollback refused due to irreversible schema migration")

// RawPressRuntimeToolchain describes the verified host binaries and source paths used to stage and run RawPress releases.
type RawPressRuntimeToolchain struct {
	WordPressSource     string `json:"wordpress_source"`
	PluginSource        string `json:"plugin_source"`
	PHPBinary           string `json:"php_binary"`
	NodeBinary          string `json:"node_binary"`
	MariaDBServerBinary string `json:"mariadbd_binary"`
	MariaDBClientBinary string `json:"mariadb_binary"`
	MariaDBInstallBinary string `json:"mariadb_install_db_binary"`
	MariaDBDumpBinary   string `json:"mariadb_dump_binary"`
	WPCLIBinary         string `json:"wp_cli_binary"`
}

// DiscoverRawPressToolchain resolves the host runtime binaries and RawPress source tree from environment overrides or standard paths.
func DiscoverRawPressToolchain() (RawPressRuntimeToolchain, error) {
	wpSrc := strings.TrimSpace(os.Getenv("RAWPRESS_FORGE_WP_SOURCE"))
	if wpSrc == "" {
		wpSrc = DefaultHostWordPressSource
	}
	plugSrc := strings.TrimSpace(os.Getenv("RAWPRESS_FORGE_PLUGIN_SOURCE"))
	if plugSrc == "" {
		plugSrc = filepath.Join(wpSrc, "wp-content", "plugins", "rawpress")
	}

	resolveBin := func(envKey string, candidates ...string) string {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			if st, err := os.Stat(v); err == nil && !st.IsDir() {
				return v
			}
		}
		for _, c := range candidates {
			if filepath.IsAbs(c) {
				if st, err := os.Stat(c); err == nil && !st.IsDir() {
					return c
				}
			} else if p, err := exec.LookPath(c); err == nil {
				return p
			}
		}
		return ""
	}

	tc := RawPressRuntimeToolchain{
		WordPressSource:      wpSrc,
		PluginSource:         plugSrc,
		PHPBinary:            resolveBin("RAWPRESS_FORGE_PHP_BIN", "/usr/local/opt/php@8.2/bin/php", "php"),
		NodeBinary:           resolveBin("RAWPRESS_FORGE_NODE_BIN", "/usr/local/bin/node", "node"),
		MariaDBServerBinary:  resolveBin("RAWPRESS_FORGE_MARIADBD_BIN", "/usr/local/bin/mariadbd", "mariadbd", "mysqld"),
		MariaDBClientBinary:  resolveBin("RAWPRESS_FORGE_MARIADB_BIN", "/usr/local/bin/mariadb", "mariadb", "mysql"),
		MariaDBInstallBinary: resolveBin("RAWPRESS_FORGE_MARIADB_INSTALL_DB_BIN", "/usr/local/bin/mariadb-install-db", "mariadb-install-db", "mysql_install_db"),
		MariaDBDumpBinary:    resolveBin("RAWPRESS_FORGE_MARIADB_DUMP_BIN", "/usr/local/bin/mariadb-dump", "mariadb-dump", "mysqldump"),
		WPCLIBinary:          resolveBin("RAWPRESS_FORGE_WP_CLI_BIN", "/usr/local/bin/wp", "wp"),
	}

	if _, err := os.Stat(filepath.Join(tc.WordPressSource, "wp-load.php")); err != nil {
		return tc, fmt.Errorf("forge: WordPress source not found at %q: %w", tc.WordPressSource, err)
	}
	if _, err := os.Stat(filepath.Join(tc.PluginSource, "rawpress.php")); err != nil {
		return tc, fmt.Errorf("forge: RawPress plugin source not found at %q: %w", tc.PluginSource, err)
	}
	if tc.PHPBinary == "" || tc.NodeBinary == "" || tc.MariaDBServerBinary == "" || tc.MariaDBClientBinary == "" || tc.MariaDBInstallBinary == "" || tc.WPCLIBinary == "" {
		return tc, fmt.Errorf("forge: missing required runtime binaries (php=%q node=%q mariadbd=%q mariadb=%q install_db=%q wp=%q)",
			tc.PHPBinary, tc.NodeBinary, tc.MariaDBServerBinary, tc.MariaDBClientBinary, tc.MariaDBInstallBinary, tc.WPCLIBinary)
	}
	return tc, nil
}

// SiteUpstreamState is atomically written to `<siteRoot>/shared/upstream.json` and read by the independent Site Ingress Proxy.
type SiteUpstreamState struct {
	SiteID       string    `json:"site_id"`
	ReleaseID    string    `json:"release_id"`
	UpstreamAddr string    `json:"upstream_addr"`
	BridgePID    int       `json:"bridge_pid"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// SiteRuntimeState is persisted in `<siteRoot>/shared/runtime-state.json` so both active and recovered ForgeApp processes
// can inspect and manage the independent data-plane processes (`mariadbd`, `site-ingress-proxy`, and `rawpress serve`).
type SiteRuntimeState struct {
	SiteID                      string            `json:"site_id"`
	TenantID                    string            `json:"tenant_id"`
	Domain                      string            `json:"domain"`
	RootDir                     string            `json:"root_dir"`
	RuntimeMode                 string            `json:"runtime_mode"`
	RuntimeProfile              string            `json:"runtime_profile,omitempty"`
	ExecutionUID                int               `json:"execution_uid"`
	IngressPort                 int               `json:"ingress_port"`
	IngressPID                  int               `json:"ingress_pid"`
	ActiveBridgePort            int               `json:"active_bridge_port"`
	ActiveBridgePID             int               `json:"active_bridge_pid"`
	MariaDBPID                  int               `json:"mariadb_pid"`
	MariaDBSocketPath           string            `json:"mariadb_socket_path"`
	MariaDBSkipNetworking       bool              `json:"mariadb_skip_networking"`
	MariaDBTCPPort              int               `json:"mariadb_tcp_port"`
	SocketSecret                string            `json:"-"`
	ActiveReleaseID             string            `json:"active_release_id"`
	CurrentSymlink              string            `json:"current_symlink"`
	LastResourceEpoch           uint64            `json:"last_resource_epoch"`
	CurrentSchemaVersion        int               `json:"current_schema_version"`
	MinCompatibleSchemaVersion  int               `json:"min_compatible_schema_version"`
	PreReloadObservedReleaseID  string            `json:"pre_reload_observed_release_id,omitempty"`
	PreReloadObservedWorkerPID  int               `json:"pre_reload_observed_worker_pid,omitempty"`
	PostReloadObservedWorkerPID int               `json:"post_reload_observed_worker_pid,omitempty"`
	MigrationBackups            map[int]string    `json:"migration_backups,omitempty"`
	UpdatedAt                   time.Time         `json:"updated_at"`
}

// resolveSiteRuntimeExecutionProfile separates the deployable non-root service account model
// from the disposable root-container test fixture profile:
//   - When euid != 0, returns ("non-root-host", false, "", nil) so neither --user=root nor WP_CLI_ALLOW_ROOT=1 is used.
//   - When euid == 0 and site.RuntimeUser is a non-root user, returns ("non-root-service-account", false, site.RuntimeUser, nil).
//   - When euid == 0 and (site.AllowRootFixture || envAllowRoot == "1"), returns ("root-container-fixture", true, "root", nil).
//   - Otherwise, when euid == 0 without explicit fixture opt-in or non-root RuntimeUser, returns ErrRootRuntimeDisallowed.
func resolveSiteRuntimeExecutionProfile(euid int, site ForgeSite, envAllowRoot string) (profile string, allowRootFlags bool, runtimeUser string, err error) {
	user := strings.TrimSpace(site.RuntimeUser)
	if euid != 0 {
		return "non-root-host", false, user, nil
	}
	if user != "" && user != "root" {
		return "non-root-service-account", false, user, nil
	}
	if site.AllowRootFixture || strings.TrimSpace(envAllowRoot) == "1" {
		return "root-container-fixture", true, "root", nil
	}
	return "", false, "", ErrRootRuntimeDisallowed
}

// buildMariaDBClientArgs constructs CLI arguments for mariadb / mariadb-dump while strictly isolating
// --skip-ssl to local Unix-socket connections. Requesting allowUnixSkipSSL on any TCP/network host
// is rejected with ErrInsecureDatabaseTransport.
func buildMariaDBClientArgs(socketPath, host string, port int, allowUnixSkipSSL bool, extraArgs ...string) ([]string, error) {
	socketPath = strings.TrimSpace(socketPath)
	host = strings.TrimSpace(host)
	if host != "" || port != 0 {
		if allowUnixSkipSSL {
			return nil, fmt.Errorf("%w: host=%q port=%d", ErrInsecureDatabaseTransport, host, port)
		}
		args := []string{"--no-defaults", "--protocol=TCP", "--host=" + host}
		if port > 0 {
			args = append(args, "--port="+strconv.Itoa(port))
		}
		return append(args, extraArgs...), nil
	}
	if socketPath == "" {
		return nil, errors.New("forge: MariaDB connection requires either a local Unix socket path or a network host")
	}
	args := []string{"--no-defaults", "--protocol=SOCKET"}
	if allowUnixSkipSSL {
		args = append(args, "--skip-ssl")
	}
	args = append(args, "--socket="+socketPath)
	return append(args, extraArgs...), nil
}

// ReleaseManifest is written to `<releaseDir>/RELEASE_MANIFEST.json` for every immutable release.
type ReleaseManifest struct {
	SiteID                     string    `json:"site_id"`
	ReleaseID                  string    `json:"release_id"`
	CommitSHA                  string    `json:"commit_sha"`
	SchemaVersion              int       `json:"schema_version"`
	MinCompatibleSchemaVersion int       `json:"min_compatible_schema_version"`
	MigrationSQL               string    `json:"migration_sql,omitempty"`
	EnableTestProbes           bool      `json:"enable_test_probes,omitempty"`
	CreatedAt                  time.Time `json:"created_at"`
}

// RollbackResult describes either a completed safe code rollback or a refused incompatible schema rollback.
type RollbackResult struct {
	Status                     string   `json:"status"` // "rolled_back" or "refused"
	ErrorCode                  string   `json:"error_code,omitempty"`
	SiteID                     string   `json:"site_id"`
	PreviousReleaseID          string   `json:"previous_release_id"`
	ActiveReleaseID            string   `json:"active_release_id"`
	TargetReleaseID            string   `json:"target_release_id"`
	SchemaCompatible           bool     `json:"schema_compatible"`
	CurrentDBSchemaVersion     int      `json:"current_db_schema_version"`
	MinCompatibleSchemaVersion int      `json:"min_compatible_schema_version"`
	TargetCodeSchemaVersion    int      `json:"target_code_schema_version"`
	DatabaseStateNote          string   `json:"database_state_note"`
	BackupFile                 string   `json:"backup_file,omitempty"`
	RecoverySteps              []string `json:"recovery_steps,omitempty"`
}

func randomHexString(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func allocateLocalLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func writeJSONAtomic(path string, v any, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, encoded, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readSiteRuntimeState(siteRoot string) (SiteRuntimeState, error) {
	var st SiteRuntimeState
	raw, err := os.ReadFile(filepath.Join(siteRoot, "shared", "runtime-state.json"))
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, err
	}
	if secBytes, err := os.ReadFile(filepath.Join(siteRoot, "shared", "socket.secret")); err == nil {
		st.SocketSecret = strings.TrimSpace(string(secBytes))
	} else if envBytes, err := os.ReadFile(filepath.Join(siteRoot, "shared", "bridge.env")); err == nil {
		for _, line := range strings.Split(string(envBytes), "\n") {
			if strings.HasPrefix(line, "RAW_SOCKET_SECRET=") {
				st.SocketSecret = strings.TrimSpace(strings.TrimPrefix(line, "RAW_SOCKET_SECRET="))
				break
			}
		}
	}
	return st, nil
}

func saveSiteRuntimeState(siteRoot string, st SiteRuntimeState) error {
	st.UpdatedAt = time.Now().UTC()
	if strings.TrimSpace(st.SocketSecret) != "" {
		secretPath := filepath.Join(siteRoot, "shared", "socket.secret")
		if err := os.MkdirAll(filepath.Dir(secretPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(secretPath, []byte(st.SocketSecret+"\n"), 0o600); err != nil {
			return err
		}
	}
	return writeJSONAtomic(filepath.Join(siteRoot, "shared", "runtime-state.json"), st, 0o600)
}

func isProcessAliveWithSubstring(pid int, expectedSubstring string) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS == "linux" {
		if statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
			if closeParen := bytes.LastIndexByte(statBytes, ')'); closeParen >= 0 && closeParen+2 < len(statBytes) {
				stateChar := statBytes[closeParen+2]
				if stateChar == 'Z' {
					return false
				}
			}
		}
		if cmdBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && len(cmdBytes) > 0 {
			cmdLine := strings.TrimSpace(strings.ReplaceAll(string(cmdBytes), "\x00", " "))
			if cmdLine == "" {
				return false
			}
			if expectedSubstring != "" && !strings.Contains(cmdLine, expectedSubstring) {
				return false
			}
			return true
		}
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "stat=,args=").Output()
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return false
	}
	fields := strings.Fields(line)
	if len(fields) > 0 && strings.HasPrefix(fields[0], "Z") {
		return false
	}
	if expectedSubstring != "" && !strings.Contains(line, expectedSubstring) {
		return false
	}
	return true
}

// isProcessGroupAlive returns true if any non-zombie process belongs to process group pgid.
func isProcessGroupAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	if runtime.GOOS == "linux" {
		entries, err := os.ReadDir("/proc")
		if err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				p, convErr := strconv.Atoi(ent.Name())
				if convErr != nil || p <= 0 {
					continue
				}
				statBytes, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p))
				if rerr != nil {
					continue
				}
				closeParen := bytes.LastIndexByte(statBytes, ')')
				if closeParen < 0 || closeParen+2 >= len(statBytes) {
					continue
				}
				rest := strings.Fields(string(statBytes[closeParen+1:]))
				// rest[0] = state, rest[1] = ppid, rest[2] = pgrp
				if len(rest) >= 3 {
					stateStr := rest[0]
					pgrp, err := strconv.Atoi(rest[2])
					if err == nil && pgrp == pgid && !strings.HasPrefix(stateStr, "Z") {
						return true
					}
				}
			}
			return false
		}
	}
	out, err := exec.Command("ps", "-axo", "pid=,pgid=,stat=").Output()
	if err != nil {
		return false
	}
	for _, rawLine := range strings.Split(string(out), "\n") {
		fields := strings.Fields(rawLine)
		if len(fields) < 3 {
			continue
		}
		pgrp, err := strconv.Atoi(fields[1])
		if err != nil || pgrp != pgid {
			continue
		}
		if !strings.HasPrefix(fields[2], "Z") {
			return true
		}
	}
	return false
}

func terminateVerifiedProcess(pid int, expectedSubstring string, grace time.Duration) {
	if !isProcessAliveWithSubstring(pid, expectedSubstring) && !isProcessGroupAlive(pid) {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if !isProcessAliveWithSubstring(pid, expectedSubstring) && !isProcessGroupAlive(pid) {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	killDeadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(killDeadline) {
		if !isProcessAliveWithSubstring(pid, expectedSubstring) && !isProcessGroupAlive(pid) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

var mariadbTemplateMu sync.Mutex

// initializeMariaDBDataDir initializes a private MariaDB data directory at dbDataDir.
// To avoid repeating help-table / sys-schema bootstrap I/O on every test site,
// it initializes a reusable pristine system-tables template in /tmp/rpfg-mariadb-template-v2
// once via `mariadb-install-db` and clones it into dbDataDir via APFS `cp -cR` or Linux `cp -a --reflink=auto` (with `cp -R` fallback).
func initializeMariaDBDataDir(ctx context.Context, tc RawPressRuntimeToolchain, dbDataDir string, allowRootFlags bool, runtimeUser string) error {
	mariadbTemplateMu.Lock()
	defer mariadbTemplateMu.Unlock()

	templateDir := "/tmp/rpfg-mariadb-template-v2"
	if _, err := os.Stat(filepath.Join(templateDir, "mysql", "global_priv.MAD")); err != nil {
		stagingDir := fmt.Sprintf("%s.tmp.%d", templateDir, os.Getpid())
		_ = os.RemoveAll(stagingDir)
		if err := os.MkdirAll(filepath.Join(stagingDir, "mysql"), 0o700); err != nil {
			return err
		}
		baseDir := filepath.Dir(filepath.Dir(tc.MariaDBServerBinary))
		if realBin, err := filepath.EvalSymlinks(tc.MariaDBServerBinary); err == nil {
			baseDir = filepath.Dir(filepath.Dir(realBin))
		}
		candidatePkgDirs := []string{
			filepath.Join(baseDir, "share", "mysql"),
			filepath.Join(baseDir, "share", "mariadb"),
			"/usr/share/mariadb",
			"/usr/share/mysql",
		}
		pkgDir := candidatePkgDirs[0]
		for _, cand := range candidatePkgDirs {
			if _, err := os.Stat(filepath.Join(cand, "mariadb_system_tables.sql")); err == nil {
				pkgDir = cand
				break
			}
		}
		sysTables1 := filepath.Join(pkgDir, "mariadb_system_tables.sql")
		sysTables2 := filepath.Join(pkgDir, "mariadb_performance_tables.sql")
		sysData := filepath.Join(pkgDir, "mariadb_system_tables_data.sql")

		bootstrappedFast := false
		if _, err1 := os.Stat(sysTables1); err1 == nil {
			var sqlBuf bytes.Buffer
			sqlBuf.WriteString("create database if not exists mysql;\nuse mysql;\nSET @auth_root_socket=NULL;\n")
			for _, f := range []string{sysTables1, sysTables2, sysData} {
				if raw, rerr := os.ReadFile(f); rerr == nil {
					sqlBuf.Write(raw)
					sqlBuf.WriteByte('\n')
				}
			}
			bootArgs := []string{
				"--no-defaults",
				"--bootstrap",
				"--silent-startup",
				"--skip-ssl",
				"--basedir=" + baseDir,
				"--datadir=" + stagingDir,
				"--log-warnings=0",
				"--enforce-storage-engine=",
				"--max_allowed_packet=8M",
				"--net_buffer_length=16K",
			}
			if allowRootFlags {
				bootArgs = append(bootArgs, "--user=root")
			} else if runtimeUser != "" {
				bootArgs = append(bootArgs, "--user="+runtimeUser)
			}
			bootCmd := exec.CommandContext(ctx, tc.MariaDBServerBinary, bootArgs...)
			bootCmd.Stdin = &sqlBuf
			if bootCmd.Run() == nil {
				bootstrappedFast = true
			}
		}
		if !bootstrappedFast {
			_ = os.RemoveAll(stagingDir)
			if err := os.MkdirAll(stagingDir, 0o700); err != nil {
				return err
			}
			initArgs := []string{
				"--no-defaults",
				"--basedir=" + baseDir,
				"--datadir=" + stagingDir,
				"--auth-root-authentication-method=normal",
				"--skip-test-db",
				"--skip-name-resolve",
			}
			if allowRootFlags {
				initArgs = append(initArgs, "--user=root")
			} else if runtimeUser != "" {
				initArgs = append(initArgs, "--user="+runtimeUser)
			}
			initCmd := exec.CommandContext(ctx, tc.MariaDBInstallBinary, initArgs...)
			if out, err := initCmd.CombinedOutput(); err != nil {
				_ = os.RemoveAll(stagingDir)
				return fmt.Errorf("forge: mariadb-install-db failed: %w (%s)", err, string(out))
			}
		}
		_ = os.RemoveAll(templateDir)
		if err := os.Rename(stagingDir, templateDir); err != nil {
			_ = os.RemoveAll(stagingDir)
			return err
		}
	}

	_ = os.RemoveAll(dbDataDir)
	cloned := false
	switch runtime.GOOS {
	case "darwin":
		if cmd := exec.CommandContext(ctx, "cp", "-cR", templateDir, dbDataDir); cmd.Run() == nil {
			cloned = true
		}
	case "linux":
		if cmd := exec.CommandContext(ctx, "cp", "-a", "--reflink=auto", templateDir, dbDataDir); cmd.Run() == nil {
			cloned = true
		}
	}
	if !cloned {
		cmd := exec.CommandContext(ctx, "cp", "-R", templateDir, dbDataDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("forge: clone mariadb template failed: %w (%s)", err, string(out))
		}
	}
	return os.Chmod(dbDataDir, 0o700)
}

// EnsureSiteSharedStateInitialized initializes `<siteRoot>/shared/` including private MariaDB (`shared/db`),
// `shared/wp-config.php` (`0600`), `shared/bridge.env` (`0600`), `shared/uploads/`, `shared/backups/`,
// `shared/php-opcache-wrapper.sh`, and the independent Site Ingress Proxy process.
func (f *ForgeApp) EnsureSiteSharedStateInitialized(ctx context.Context, siteID string) (SiteRuntimeState, error) {
	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		return SiteRuntimeState{}, err
	}
	site, ok := f.GetSite(siteID)
	if !ok {
		return SiteRuntimeState{}, fmt.Errorf("forge: site %q not found", siteID)
	}
	execProfile, allowRootFlags, runtimeUser, err := resolveSiteRuntimeExecutionProfile(os.Geteuid(), site, os.Getenv("RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE"))
	if err != nil {
		return SiteRuntimeState{}, err
	}

	sharedDir := filepath.Join(site.RootDir, "shared")
	uploadsDir := filepath.Join(sharedDir, "uploads")
	backupsDir := filepath.Join(sharedDir, "backups")
	dbDataDir := filepath.Join(sharedDir, "db")
	for _, sub := range []string{
		sharedDir,
		uploadsDir,
		backupsDir,
		filepath.Join(site.RootDir, "releases"),
		filepath.Join(uploadsDir, "rawpress", "pwa"),
		filepath.Join(uploadsDir, "rawpress", "push"),
		filepath.Join(uploadsDir, "rawpress", "mail"),
		filepath.Join(uploadsDir, "rawpress", "payment"),
		filepath.Join(uploadsDir, "rawpress", "security"),
		filepath.Join(uploadsDir, "rawpress", "events"),
		filepath.Join(uploadsDir, "rawpress", "microservice"),
		filepath.Join(uploadsDir, "rawpress", "rawmongo"),
		filepath.Join(uploadsDir, "rawpress", "fs"),
		filepath.Join(uploadsDir, "rawpress", "monitor"),
		filepath.Join(uploadsDir, "rawpress", "pm"),
		filepath.Join(uploadsDir, "rawpress", "cicd"),
	} {
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return SiteRuntimeState{}, err
		}
	}
	if err := os.MkdirAll(dbDataDir, 0o700); err != nil {
		return SiteRuntimeState{}, err
	}
	_ = os.Chmod(dbDataDir, 0o700)

	state, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		ingressPort := site.IngressPort
		if ingressPort <= 0 {
			ingressPort, err = allocateLocalLoopbackPort()
			if err != nil {
				return SiteRuntimeState{}, err
			}
		}
		// Keep Unix socket path short (< 103 chars on Darwin) and symlink shared/db.sock to it
		shortHash := sha256.Sum256([]byte(site.RootDir))
		shortSockDir := filepath.Join("/tmp", "rpfg-"+hex.EncodeToString(shortHash[:5]))
		if err := os.MkdirAll(shortSockDir, 0o700); err != nil {
			return SiteRuntimeState{}, err
		}
		_ = os.Chmod(shortSockDir, 0o700)
		realSockPath := filepath.Join(shortSockDir, "db.sock")
		sharedSockLink := filepath.Join(sharedDir, "db.sock")
		_ = os.Remove(sharedSockLink)
		_ = os.Symlink(realSockPath, sharedSockLink)

		state = SiteRuntimeState{
			SiteID:                     site.ID,
			TenantID:                   site.TenantID,
			Domain:                     site.Domain,
			RootDir:                    site.RootDir,
			RuntimeMode:                "rawpress",
			RuntimeProfile:             execProfile,
			ExecutionUID:               os.Geteuid(),
			IngressPort:                ingressPort,
			MariaDBSocketPath:          realSockPath,
			SocketSecret:               "rp_secret_" + randomHexString(24),
			CurrentSchemaVersion:       0,
			MinCompatibleSchemaVersion: 0,
			MigrationBackups:           make(map[int]string),
		}
	}
	state.RuntimeProfile = execProfile
	state.ExecutionUID = os.Geteuid()
	if state.MariaDBSocketPath != "" {
		_ = os.Chmod(filepath.Dir(state.MariaDBSocketPath), 0o700)
	}
	if state.MigrationBackups == nil {
		state.MigrationBackups = make(map[int]string)
	}

	// Write PHP OPcache wrapper script (`opcache.enable=1`, `opcache.enable_cli=1`, `opcache.validate_timestamps=0`)
	// so warm PHP `internal:daemon` workers retain compiled bytecode across symlink changes until `reload-runtime` runs.
	phpWrapperPath := filepath.Join(sharedDir, "php-opcache-wrapper.sh")
	phpWrapperContent := fmt.Sprintf("#!/bin/sh\nexec %q -d opcache.enable=1 -d opcache.enable_cli=1 -d opcache.validate_timestamps=0 \"$@\"\n", tc.PHPBinary)
	if err := os.WriteFile(phpWrapperPath, []byte(phpWrapperContent), 0o755); err != nil {
		return SiteRuntimeState{}, err
	}

	// Write shared/bridge.env (0600)
	bridgeEnvPath := filepath.Join(sharedDir, "bridge.env")
	originURL := fmt.Sprintf("http://127.0.0.1:%d", state.IngressPort)
	bridgeEnvContent := fmt.Sprintf(
		"RAW_SOCKET_SECRET=%s\nRAWPRESS_NODE_HOST=127.0.0.1\nRAWPRESS_PUBLIC_URL=%s\nRAWPRESS_PHP_BINARY=%s\nRAWPRESS_PHP_WORKERS=2\nRAWPRESS_PHP_WORKERS_SSR=1\nRAWPRESS_PHP_WORKERS_API=1\nRAWPRESS_PHP_WORKERS_AJAX=1\nRAWPRESS_PHP_WORKERS_ADMIN=1\n",
		state.SocketSecret, originURL, phpWrapperPath,
	)
	if err := os.WriteFile(bridgeEnvPath, []byte(bridgeEnvContent), 0o600); err != nil {
		return SiteRuntimeState{}, err
	}

	// Write shared/wp-config.php (0600) with WordPress production immutability guards
	wpConfigPath := filepath.Join(sharedDir, "wp-config.php")
	if _, err := os.Stat(wpConfigPath); errors.Is(err, os.ErrNotExist) {
		var salts strings.Builder
		for _, k := range []string{"AUTH_KEY", "SECURE_AUTH_KEY", "LOGGED_IN_KEY", "NONCE_KEY", "AUTH_SALT", "SECURE_AUTH_SALT", "LOGGED_IN_SALT", "NONCE_SALT"} {
			fmt.Fprintf(&salts, "define('%s', '%s');\n", k, randomHexString(32))
		}
		wpConfigContent := fmt.Sprintf(`<?php
define('DB_NAME', 'rawpress_site');
define('DB_USER', 'root');
define('DB_PASSWORD', '');
define('DB_HOST', 'localhost:%s');
define('DB_CHARSET', 'utf8mb4');
define('DB_COLLATE', '');
define('RAW_SOCKET_SECRET', '%s');
define('WP_HOME', '%s');
define('WP_SITEURL', '%s');
%sdefine('WP_DEBUG', false);
define('DISABLE_WP_CRON', true);
define('DISALLOW_FILE_MODS', true);
define('DISALLOW_FILE_EDIT', true);
define('AUTOMATIC_UPDATER_DISABLED', true);
define('WP_AUTO_UPDATE_CORE', false);
define('RAWPRESS_RAW_EXPRESS_DEV', false);
$table_prefix = 'wp_';
if (!defined('ABSPATH')) {
    $envAbs = getenv('RAWPRESS_RELEASE_ABSPATH');
    if (is_string($envAbs) && $envAbs !== '') {
        define('ABSPATH', rtrim($envAbs, '/') . '/');
    } else {
        define('ABSPATH', dirname(__DIR__) . '/current/');
    }
}
require_once ABSPATH . 'wp-settings.php';
`, state.MariaDBSocketPath, state.SocketSecret, originURL, originURL, salts.String())
		if err := os.WriteFile(wpConfigPath, []byte(wpConfigContent), 0o600); err != nil {
			return SiteRuntimeState{}, err
		}
	}

	// Ensure private MariaDB instance is initialized and running
	if !isProcessAliveWithSubstring(state.MariaDBPID, state.MariaDBSocketPath) {
		if _, err := os.Stat(filepath.Join(dbDataDir, "mysql")); errors.Is(err, os.ErrNotExist) {
			if err := initializeMariaDBDataDir(ctx, tc, dbDataDir, allowRootFlags, runtimeUser); err != nil {
				return SiteRuntimeState{}, err
			}
		}
		_ = os.Chmod(dbDataDir, 0o700)
		_ = os.Remove(state.MariaDBSocketPath)
		dbLogFile, err := os.OpenFile(filepath.Join(sharedDir, "mariadb.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return SiteRuntimeState{}, err
		}
		dbArgs := []string{
			"--no-defaults",
			"--datadir=" + dbDataDir,
			"--socket=" + state.MariaDBSocketPath,
			"--pid-file=" + filepath.Join(sharedDir, "mariadb.pid"),
			"--skip-networking",
			"--skip-ssl",
			"--skip-name-resolve",
			"--innodb-flush-log-at-trx-commit=2",
			"--sync-binlog=0",
			"--innodb-buffer-pool-size=16M",
		}
		if allowRootFlags {
			dbArgs = append(dbArgs, "--user=root")
		} else if runtimeUser != "" {
			dbArgs = append(dbArgs, "--user="+runtimeUser)
		}
		dbCmd := exec.Command(tc.MariaDBServerBinary, dbArgs...)
		dbCmd.Stdout = dbLogFile
		dbCmd.Stderr = dbLogFile
		dbCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := dbCmd.Start(); err != nil {
			_ = dbLogFile.Close()
			return SiteRuntimeState{}, fmt.Errorf("forge: start mariadbd failed: %w", err)
		}
		_ = dbLogFile.Close()
		state.MariaDBPID = dbCmd.Process.Pid
		_ = dbCmd.Process.Release()

		// Wait for socket readiness and verify skip_networking=1, port=0
		sockReady := false
		var lastCheckOut string
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(state.MariaDBSocketPath); err == nil {
				checkArgs, argErr := buildMariaDBClientArgs(state.MariaDBSocketPath, "", 0, true,
					"-u", "root",
					"-N", "-B",
					"-e", "CREATE DATABASE IF NOT EXISTS rawpress_site; SELECT @@skip_networking, @@port;",
				)
				if argErr != nil {
					return SiteRuntimeState{}, argErr
				}
				checkCmd := exec.CommandContext(ctx, tc.MariaDBClientBinary, checkArgs...)
				if out, cerr := checkCmd.CombinedOutput(); cerr == nil {
					fields := strings.Fields(strings.TrimSpace(string(out)))
					if len(fields) >= 2 && (fields[0] == "1" || strings.EqualFold(fields[0], "ON")) && fields[1] == "0" {
						state.MariaDBSkipNetworking = true
						state.MariaDBTCPPort = 0
						sockReady = true
						break
					}
					lastCheckOut = fmt.Sprintf("unexpected networking state: %q", strings.TrimSpace(string(out)))
				} else {
					lastCheckOut = strings.TrimSpace(string(out))
				}
			}
			time.Sleep(80 * time.Millisecond)
		}
		if !sockReady {
			logBytes, _ := os.ReadFile(filepath.Join(sharedDir, "mariadb.log"))
			terminateVerifiedProcess(state.MariaDBPID, state.MariaDBSocketPath, time.Second)
			return SiteRuntimeState{}, fmt.Errorf("forge: mariadbd socket %q did not become ready (client=%q): %s", state.MariaDBSocketPath, lastCheckOut, string(logBytes))
		}
	}

	// Ensure independent Site Ingress Proxy process is running on 127.0.0.1:<IngressPort>
	upstreamFile := filepath.Join(sharedDir, "upstream.json")
	if _, err := os.Stat(upstreamFile); errors.Is(err, os.ErrNotExist) {
		_ = writeJSONAtomic(upstreamFile, SiteUpstreamState{
			SiteID:       site.ID,
			UpstreamAddr: "",
		}, 0o600)
	}
	listenAddr := fmt.Sprintf("127.0.0.1:%d", state.IngressPort)
	if !isProcessAliveWithSubstring(state.IngressPID, "RAWGO_FORGE_INGRESS_PROXY") {
		proxyLog, err := os.OpenFile(filepath.Join(sharedDir, "ingress-proxy.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return SiteRuntimeState{}, err
		}
		var proxyCmd *exec.Cmd
		if strings.HasSuffix(os.Args[0], ".test") {
			proxyCmd = exec.Command(os.Args[0], "-test.run=^TestHelperSiteIngressProxyProcess$", "--", "RAWGO_FORGE_INGRESS_PROXY", listenAddr, upstreamFile)
		} else {
			proxyCmd = exec.Command(os.Args[0], "site-ingress-proxy", listenAddr, upstreamFile)
		}
		proxyCmd.Env = append(os.Environ(),
			"RAWGO_FORGE_INGRESS_PROXY=1",
			"RAWGO_FORGE_INGRESS_LISTEN="+listenAddr,
			"RAWGO_FORGE_INGRESS_UPSTREAM_FILE="+upstreamFile,
			"RAWGO_FORGE_INGRESS_SITE_ID="+site.ID,
		)
		proxyCmd.Stdout = proxyLog
		proxyCmd.Stderr = proxyLog
		proxyCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := proxyCmd.Start(); err != nil {
			_ = proxyLog.Close()
			return SiteRuntimeState{}, fmt.Errorf("forge: start site ingress proxy failed: %w", err)
		}
		_ = proxyLog.Close()
		state.IngressPID = proxyCmd.Process.Pid
		_ = proxyCmd.Process.Release()

		// Wait until TCP listener is accepting connections
		ready := false
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			conn, dialErr := net.DialTimeout("tcp", listenAddr, 100*time.Millisecond)
			if dialErr == nil {
				_ = conn.Close()
				ready = true
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		if !ready {
			return SiteRuntimeState{}, fmt.Errorf("forge: site ingress proxy on %s did not become ready", listenAddr)
		}
	}

	if err := saveSiteRuntimeState(site.RootDir, state); err != nil {
		return SiteRuntimeState{}, err
	}
	f.mu.Lock()
	if st, exists := f.sites[site.ID]; exists {
		st.IngressPort = state.IngressPort
	}
	f.mu.Unlock()
	return state, nil
}

// stageRawPressReleaseDirectory stages an immutable release tree at `<siteRoot>/releases/<releaseID>/`
// connected to `<siteRoot>/shared/{wp-config.php,uploads,bridge.env}` and stamps release-specific routes & assets.
func (f *ForgeApp) stageRawPressReleaseDirectory(ctx context.Context, site ForgeSite, state SiteRuntimeState, p DeployReleasePayload) (string, error) {
	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		return "", err
	}
	releaseDir := filepath.Clean(filepath.Join(site.RootDir, "releases", p.ReleaseID))
	_ = os.RemoveAll(releaseDir)
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		return "", err
	}

	wpEntries, err := os.ReadDir(tc.WordPressSource)
	if err != nil {
		return "", err
	}
	for _, entry := range wpEntries {
		name := entry.Name()
		if name == "wp-config.php" || name == "wp-content" || name == ".git" || name == "db.env" || name == "code" || name == "cong.php" {
			continue
		}
		srcPath := filepath.Join(tc.WordPressSource, name)
		dstPath := filepath.Join(releaseDir, name)
		if entry.IsDir() {
			if err := os.Symlink(srcPath, dstPath); err != nil {
				return "", err
			}
		} else if strings.HasSuffix(name, ".php") || name == "license.txt" || name == "readme.html" {
			data, err := os.ReadFile(srcPath)
			if err != nil {
				return "", err
			}
			if err := os.WriteFile(dstPath, data, 0o644); err != nil {
				return "", err
			}
		}
	}

	// Symlink release wp-config.php -> ../../shared/wp-config.php
	if err := os.Symlink(filepath.Join(site.RootDir, "shared", "wp-config.php"), filepath.Join(releaseDir, "wp-config.php")); err != nil {
		return "", err
	}

	wpContentDir := filepath.Join(releaseDir, "wp-content")
	if err := os.MkdirAll(filepath.Join(wpContentDir, "plugins"), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(wpContentDir, "mu-plugins"), 0o755); err != nil {
		return "", err
	}
	_ = os.WriteFile(filepath.Join(wpContentDir, "index.php"), []byte("<?php // Silence is golden.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wpContentDir, "plugins", "index.php"), []byte("<?php // Silence is golden.\n"), 0o644)
	if err := os.Symlink(filepath.Join(tc.WordPressSource, "wp-content", "themes"), filepath.Join(wpContentDir, "themes")); err != nil {
		return "", err
	}
	if err := os.Symlink(filepath.Join(site.RootDir, "shared", "uploads"), filepath.Join(wpContentDir, "uploads")); err != nil {
		return "", err
	}

	rpDst := filepath.Join(wpContentDir, "plugins", "rawpress")
	if err := os.MkdirAll(filepath.Join(rpDst, "src"), 0o755); err != nil {
		return "", err
	}
	for _, fName := range []string{"rawpress", "rawpress.php", "rp", "index.php", "uninstall.php", "composer.json", "package.json"} {
		srcFile := filepath.Join(tc.PluginSource, fName)
		if data, err := os.ReadFile(srcFile); err == nil {
			mode := os.FileMode(0o644)
			if fName == "rawpress" || fName == "rp" {
				mode = 0o755
			}
			if err := os.WriteFile(filepath.Join(rpDst, fName), data, mode); err != nil {
				return "", err
			}
		}
	}
	// Link plugin .env -> shared/bridge.env
	if err := os.Symlink(filepath.Join(site.RootDir, "shared", "bridge.env"), filepath.Join(rpDst, ".env")); err != nil {
		return "", err
	}
	for _, symDir := range []string{"public", "backends", "scripts", "views"} {
		srcSym := filepath.Join(tc.PluginSource, symDir)
		if st, err := os.Stat(srcSym); err == nil && st.IsDir() {
			if err := os.Symlink(srcSym, filepath.Join(rpDst, symDir)); err != nil {
				return "", err
			}
		}
	}

	var cloneTree func(src, dst string) error
	cloneTree = func(src, dst string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch runtime.GOOS {
		case "darwin":
			if cmd := exec.CommandContext(ctx, "cp", "-cRP", src, dst); cmd.Run() == nil {
				return nil
			}
			_ = os.RemoveAll(dst)
		case "linux":
			if cmd := exec.CommandContext(ctx, "cp", "-a", "--reflink=auto", src, dst); cmd.Run() == nil {
				return nil
			}
			_ = os.RemoveAll(dst)
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		for _, ent := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			eName := ent.Name()
			if eName == ".git" || eName == "node_modules" || eName == ".DS_Store" || eName == "backups" || eName == "cache" || eName == "logs" {
				continue
			}
			sPath := filepath.Join(src, eName)
			dPath := filepath.Join(dst, eName)
			if ent.Type()&os.ModeSymlink != 0 {
				linkTarget, lErr := os.Readlink(sPath)
				if lErr != nil {
					return lErr
				}
				if err := os.Symlink(linkTarget, dPath); err != nil {
					return err
				}
				continue
			}
			if ent.IsDir() {
				if err := cloneTree(sPath, dPath); err != nil {
					return err
				}
				continue
			}
			info, iErr := ent.Info()
			if iErr != nil {
				return iErr
			}
			data, rErr := os.ReadFile(sPath)
			if rErr != nil {
				return rErr
			}
			if err := os.WriteFile(dPath, data, info.Mode().Perm()); err != nil {
				return err
			}
		}
		return nil
	}

	for _, dirName := range []string{"app", "bin", "bootstrap", "config", "database", "resources", "routes", "storage"} {
		srcSub := filepath.Join(tc.PluginSource, dirName)
		if st, err := os.Stat(srcSub); err == nil && st.IsDir() {
			if err := cloneTree(srcSub, filepath.Join(rpDst, dirName)); err != nil {
				return "", err
			}
		}
	}

	srcEntries, err := os.ReadDir(filepath.Join(tc.PluginSource, "src"))
	if err != nil {
		return "", err
	}
	for _, entry := range srcEntries {
		name := entry.Name()
		if name == ".git" || name == "node_modules" || name == ".DS_Store" {
			continue
		}
		s := filepath.Join(tc.PluginSource, "src", name)
		d := filepath.Join(rpDst, "src", name)
		if name == "nexosjs" || strings.HasPrefix(name, "rawnode-") || strings.HasPrefix(name, "rwnode-") {
			if err := os.Symlink(s, d); err != nil {
				return "", err
			}
		} else if entry.IsDir() {
			if err := cloneTree(s, d); err != nil {
				return "", err
			}
		} else {
			data, err := os.ReadFile(s)
			if err != nil {
				return "", err
			}
			if err := os.WriteFile(d, data, 0o644); err != nil {
				return "", err
			}
		}
	}

	schemaVer := p.SchemaVersion
	if schemaVer <= 0 {
		schemaVer = 1
	}
	minCompatVer := p.MinCompatibleSchemaVersion
	if minCompatVer <= 0 {
		minCompatVer = 1
	}

	manifest := ReleaseManifest{
		SiteID:                     site.ID,
		ReleaseID:                  p.ReleaseID,
		CommitSHA:                  p.CommitSHA,
		SchemaVersion:              schemaVer,
		MinCompatibleSchemaVersion: minCompatVer,
		MigrationSQL:               p.MigrationSQL,
		EnableTestProbes:           p.EnableTestProbes,
		CreatedAt:                  time.Now().UTC(),
	}
	if err := writeJSONAtomic(filepath.Join(releaseDir, "RELEASE_MANIFEST.json"), manifest, 0o644); err != nil {
		return "", err
	}
	_ = os.WriteFile(filepath.Join(releaseDir, "RELEASE_MANIFEST"),
		[]byte(fmt.Sprintf("release=%s\ncommit=%s\nsite=%s\nschema_version=%d\nmin_compatible_schema_version=%d\n",
			p.ReleaseID, p.CommitSHA, site.ID, schemaVer, minCompatVer)), 0o644)

	// Stamp release-specific static JS asset in resources/assets/js/forge-release.js
	releaseAssetJS := fmt.Sprintf("window.__FORGE_RELEASE__ = %q;\nwindow.__FORGE_COMMIT__ = %q;\nwindow.__FORGE_SCHEMA_VERSION__ = %d;\n",
		p.ReleaseID, p.CommitSHA, schemaVer)
	if err := os.WriteFile(filepath.Join(rpDst, "resources", "assets", "js", "forge-release.js"), []byte(releaseAssetJS), 0o644); err != nil {
		return "", err
	}

	enableTestProbesPHP := "false"
	if p.EnableTestProbes {
		enableTestProbesPHP = "true"
	}

	// Install release mu-plugin:
	// - Always registers the authenticated management health probe `/__forge-health` (and `/__rawpress/forge-health` alias) requiring `X-Forge-Secret` or `X-Raw-Secret`.
	// - Only registers `/__forge/page`, `/__forge/db-state`, `/__forge/db-action`, and `/__forge/broadcast`
	//   when `DeployReleasePayload.EnableTestProbes == true` (`FORGE_ENABLE_TEST_PROBES === true`).
	muPluginCode := fmt.Sprintf(`<?php
if (!defined('FORGE_RELEASE_ID')) define('FORGE_RELEASE_ID', %q);
if (!defined('FORGE_COMMIT_SHA')) define('FORGE_COMMIT_SHA', %q);
if (!defined('FORGE_SCHEMA_VERSION')) define('FORGE_SCHEMA_VERSION', %d);
if (!defined('FORGE_MIN_COMPATIBLE_SCHEMA_VERSION')) define('FORGE_MIN_COMPATIBLE_SCHEMA_VERSION', %d);
if (!defined('FORGE_ENABLE_TEST_PROBES')) define('FORGE_ENABLE_TEST_PROBES', %s);

add_action('init', function () {
    if (!class_exists('RawPress\\Routing\\Router')) return;

    if (defined('RAWPRESS_DAEMON') && RAWPRESS_DAEMON && class_exists('RawPress\\Http\\Kernel') && function_exists('app')) {
        $existingKernel = app()->make(\RawPress\Http\Kernel::class);
        if (!($existingKernel instanceof \ForgeDaemonSafeKernel)) {
            if (!class_exists('ForgeDaemonSafeKernel', false)) {
                class ForgeDaemonSafeKernel extends \RawPress\Http\Kernel {
                    public function dispatch(\RawPress\Http\Request $request, ?\RawPress\Routing\Route $route = null): ?\RawPress\Http\Response {
                        $captured = null;
                        $outerLevel = ob_get_level();
                        ob_start(static function (string $chunk, int $phase) use (&$captured): string {
                            if (!($phase & PHP_OUTPUT_HANDLER_CLEAN) && ($phase & PHP_OUTPUT_HANDLER_FINAL) && $captured instanceof \RawPress\Http\Response && class_exists(\RawPress\Bridge\Http\Outgoing::class)) {
                                \RawPress\Bridge\Http\Outgoing::status($captured->getStatus());
                                foreach ($captured->getHeaders() as $hk => $hv) {
                                    \RawPress\Bridge\Http\Outgoing::headers()->set((string) $hk, $hv, true);
                                }
                            }
                            return $chunk;
                        });
                        try {
                            $captured = parent::dispatch($request, $route);
                        } catch (\Throwable $e) {
                            while (ob_get_level() > $outerLevel) {
                                @ob_end_clean();
                            }
                            throw $e;
                        }
                        if ($captured === null) {
                            while (ob_get_level() > $outerLevel) {
                                @ob_end_flush();
                            }
                        }
                        return $captured;
                    }
                }
            }
            app()->instance(\RawPress\Http\Kernel::class, new \ForgeDaemonSafeKernel(app()));
        }
    }

    // Authenticated production management health endpoint (requires X-Forge-Secret or X-Raw-Secret header matching RAW_SOCKET_SECRET)
    $forgeHealthHandler = function ($request) {
        $expectedSecret = defined('RAW_SOCKET_SECRET') ? (string) RAW_SOCKET_SECRET : (string) getenv('RAW_SOCKET_SECRET');
        $providedSecret = '';
        if (!empty($_SERVER['HTTP_X_FORGE_SECRET'])) {
            $providedSecret = (string) $_SERVER['HTTP_X_FORGE_SECRET'];
        } elseif (!empty($_SERVER['HTTP_X_RAW_SECRET'])) {
            $providedSecret = (string) $_SERVER['HTTP_X_RAW_SECRET'];
        }
        if ($expectedSecret === '' || $providedSecret === '' || !hash_equals($expectedSecret, $providedSecret)) {
            return \RawPress\Http\Response::json(['ok' => false, 'error' => 'forbidden'], 403);
        }
        $opcacheStatus = function_exists('opcache_get_status') ? @opcache_get_status(false) : false;
        $validateTs = ini_get('opcache.validate_timestamps');
        return \RawPress\Http\Response::json([
            'ok' => true,
            'release_id' => FORGE_RELEASE_ID,
            'commit_sha' => FORGE_COMMIT_SHA,
            'code_schema_version' => FORGE_SCHEMA_VERSION,
            'code_min_compatible_schema_version' => FORGE_MIN_COMPATIBLE_SCHEMA_VERSION,
            'db_schema_version' => (int) get_option('forge_schema_version', 1),
            'db_min_compatible_schema_version' => (int) get_option('forge_min_compatible_schema_version', 1),
            'worker_pid' => getmypid(),
            'disallow_file_mods' => defined('DISALLOW_FILE_MODS') ? (bool) DISALLOW_FILE_MODS : false,
            'auto_updater_disabled' => defined('AUTOMATIC_UPDATER_DISABLED') ? (bool) AUTOMATIC_UPDATER_DISABLED : false,
            'opcache_enabled' => is_array($opcacheStatus) ? !empty($opcacheStatus['opcache_enabled']) : (bool) ini_get('opcache.enable_cli'),
            'opcache_validate_timestamps' => ($validateTs === '0' || $validateTs === '' || $validateTs === false) ? false : true,
        ], 200, [
            'X-Forge-Release' => FORGE_RELEASE_ID,
            'X-Forge-Worker-PID' => (string) getmypid(),
        ]);
    };
    \RawPress\Routing\Router::get('/__forge-health', $forgeHealthHandler);
    \RawPress\Routing\Router::get('/__rawpress/forge-health', $forgeHealthHandler);

    if (!FORGE_ENABLE_TEST_PROBES) {
        return;
    }

    \RawPress\Routing\Router::get('/__forge/page', function ($request) {
        $actions = (int) get_option('forge_db_action_count', 0);
        $dbSchema = (int) get_option('forge_schema_version', 1);
        ob_start();
        echo '<!doctype html><html><head><meta charset="utf-8"><title>RawPress ' . esc_html(FORGE_RELEASE_ID) . '</title>';
        wp_head();
        echo '</head><body><main id="rawpress-app">';
        echo '<h1 id="site-title">RawPress Managed Site</h1>';
        echo '<p id="active-release" data-release="' . esc_attr(FORGE_RELEASE_ID) . '" data-commit="' . esc_attr(FORGE_COMMIT_SHA) . '" data-schema="' . esc_attr((string) FORGE_SCHEMA_VERSION) . '" data-db-schema="' . esc_attr((string) $dbSchema) . '" data-db-actions="' . esc_attr((string) $actions) . '">Release ' . esc_html(FORGE_RELEASE_ID) . ' (' . esc_html(FORGE_COMMIT_SHA) . ')</p>';
        echo '</main>';
        wp_footer();
        echo '</body></html>';
        return new \RawPress\Http\Response(ob_get_clean(), 200, [
            'Content-Type' => 'text/html; charset=utf-8',
            'X-Forge-Release' => FORGE_RELEASE_ID,
            'X-Forge-Commit' => FORGE_COMMIT_SHA,
            'X-Forge-Worker-PID' => (string) getmypid(),
        ]);
    });

    \RawPress\Routing\Router::get('/__forge/db-state', function () {
        $opcacheStatus = function_exists('opcache_get_status') ? @opcache_get_status(false) : false;
        $validateTs = ini_get('opcache.validate_timestamps');
        return \RawPress\Http\Response::json([
            'ok' => true,
            'release_id' => FORGE_RELEASE_ID,
            'commit_sha' => FORGE_COMMIT_SHA,
            'code_schema_version' => FORGE_SCHEMA_VERSION,
            'code_min_compatible_schema_version' => FORGE_MIN_COMPATIBLE_SCHEMA_VERSION,
            'db_schema_version' => (int) get_option('forge_schema_version', 1),
            'db_min_compatible_schema_version' => (int) get_option('forge_min_compatible_schema_version', 1),
            'db_actions' => (int) get_option('forge_db_action_count', 0),
            'last_migration_release' => (string) get_option('forge_last_migration_release', ''),
            'worker_pid' => getmypid(),
            'abspath' => ABSPATH,
            'disallow_file_mods' => defined('DISALLOW_FILE_MODS') ? (bool) DISALLOW_FILE_MODS : false,
            'auto_updater_disabled' => defined('AUTOMATIC_UPDATER_DISABLED') ? (bool) AUTOMATIC_UPDATER_DISABLED : false,
            'opcache_enabled' => is_array($opcacheStatus) ? !empty($opcacheStatus['opcache_enabled']) : (bool) ini_get('opcache.enable_cli'),
            'opcache_validate_timestamps' => ($validateTs === '0' || $validateTs === '' || $validateTs === false) ? false : true,
        ], 200, [
            'X-Forge-Release' => FORGE_RELEASE_ID,
            'X-Forge-Worker-PID' => (string) getmypid(),
        ]);
    });

    \RawPress\Routing\Router::post('/__forge/db-action', function ($request) {
        $next = (int) get_option('forge_db_action_count', 0) + 1;
        update_option('forge_db_action_count', $next, false);
        update_option('forge_last_writer_release', FORGE_RELEASE_ID, false);
        return \RawPress\Http\Response::json([
            'ok' => true,
            'release_id' => FORGE_RELEASE_ID,
            'commit_sha' => FORGE_COMMIT_SHA,
            'db_actions' => $next,
            'db_schema_version' => (int) get_option('forge_schema_version', 1),
            'worker_pid' => getmypid(),
        ], 201, [
            'X-Forge-Release' => FORGE_RELEASE_ID,
            'X-Forge-Worker-PID' => (string) getmypid(),
        ]);
    });

    \RawPress\Routing\Router::get('/__forge/broadcast', function ($request) {
        \RawPress\Broadcasting\Broadcast::event('forge.release.ping', [
            'release_id' => FORGE_RELEASE_ID,
            'commit_sha' => FORGE_COMMIT_SHA,
            'worker_pid' => getmypid(),
        ]);
        return \RawPress\Http\Response::json([
            'ok' => true,
            'release_id' => FORGE_RELEASE_ID,
        ], 200, ['X-Forge-Release' => FORGE_RELEASE_ID]);
    });
}, 99);
`, p.ReleaseID, p.CommitSHA, schemaVer, minCompatVer, enableTestProbesPHP)

	if p.EnableTestProbes && p.InjectBrokenPHPSyntax {
		muPluginCode += "\n<?php function broken_syntax_here( { return ;\n"
	}
	if err := os.WriteFile(filepath.Join(wpContentDir, "mu-plugins", "forge-release.php"), []byte(muPluginCode), 0o644); err != nil {
		return "", err
	}
	return releaseDir, nil
}

// ensureWordPressInstalledAndMigrated ensures WordPress core is installed in the shared MariaDB database,
// the `rawpress` plugin is activated, and any release database schema migrations are applied safely.
func (f *ForgeApp) ensureWordPressInstalledAndMigrated(ctx context.Context, site ForgeSite, state *SiteRuntimeState, releaseDir string, p DeployReleasePayload) error {
	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		return err
	}
	_, allowRootFlags, _, err := resolveSiteRuntimeExecutionProfile(os.Geteuid(), site, os.Getenv("RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE"))
	if err != nil {
		return err
	}
	originURL := fmt.Sprintf("http://127.0.0.1:%d", state.IngressPort)

	runWP := func(args ...string) (string, error) {
		baseArgs := append([]string{"--path=" + releaseDir, "--skip-plugins", "--skip-themes"}, args...)
		cmd := exec.CommandContext(ctx, tc.WPCLIBinary, baseArgs...)
		wpEnv := append(os.Environ(),
			"PATH="+filepath.Dir(tc.PHPBinary)+":"+os.Getenv("PATH"),
			"RAWPRESS_RELEASE_ABSPATH="+releaseDir,
		)
		if allowRootFlags {
			wpEnv = append(wpEnv, "WP_CLI_ALLOW_ROOT=1")
		}
		cmd.Env = wpEnv
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	if _, err := runWP("core", "is-installed"); err != nil {
		adminPass := randomHexString(16)
		if out, err := runWP("core", "install",
			"--url="+originURL,
			"--title=RawPress Forge Managed Site",
			"--admin_user=forge-admin",
			"--admin_password="+adminPass,
			"--admin_email=admin@forge.rawpress.local",
			"--skip-email",
		); err != nil {
			return fmt.Errorf("forge: wp core install failed: %w (%s)", err, out)
		}
		if out, err := runWP("plugin", "activate", "rawpress"); err != nil {
			return fmt.Errorf("forge: wp plugin activate rawpress failed: %w (%s)", err, out)
		}
	}

	schemaVer := p.SchemaVersion
	if schemaVer <= 0 {
		schemaVer = 1
	}
	minCompatVer := p.MinCompatibleSchemaVersion
	if minCompatVer <= 0 {
		minCompatVer = 1
	}

	// If this release advances the schema or increases MinCompatibleSchemaVersion, take a pre-migration MariaDB dump first!
	if schemaVer > state.CurrentSchemaVersion || minCompatVer > state.MinCompatibleSchemaVersion {
		if tc.MariaDBDumpBinary != "" && state.CurrentSchemaVersion > 0 {
			backupPath := filepath.Join(site.RootDir, "shared", "backups", fmt.Sprintf("pre-schema-v%d-%s.sql", schemaVer, p.ReleaseID))
			dumpArgs, argErr := buildMariaDBClientArgs(state.MariaDBSocketPath, "", 0, true, "-u", "root", "rawpress_site")
			if argErr != nil {
				return argErr
			}
			dumpCmd := exec.CommandContext(ctx, tc.MariaDBDumpBinary, dumpArgs...)
			if dumpBytes, dumpErr := dumpCmd.Output(); dumpErr == nil && len(dumpBytes) > 0 {
				_ = os.WriteFile(backupPath, dumpBytes, 0o600)
				state.MigrationBackups[schemaVer] = backupPath
			}
		}
		if strings.TrimSpace(p.MigrationSQL) != "" {
			sqlArgs, argErr := buildMariaDBClientArgs(state.MariaDBSocketPath, "", 0, true,
				"-u", "root",
				"rawpress_site",
				"-e", p.MigrationSQL,
			)
			if argErr != nil {
				return argErr
			}
			sqlCmd := exec.CommandContext(ctx, tc.MariaDBClientBinary, sqlArgs...)
			if out, err := sqlCmd.CombinedOutput(); err != nil {
				return fmt.Errorf("forge: release %s migration SQL failed: %w (%s)", p.ReleaseID, err, string(out))
			}
		}
		if schemaVer > state.CurrentSchemaVersion {
			state.CurrentSchemaVersion = schemaVer
		}
		if minCompatVer > state.MinCompatibleSchemaVersion {
			state.MinCompatibleSchemaVersion = minCompatVer
		}
		_, _ = runWP("option", "update", "forge_schema_version", strconv.Itoa(state.CurrentSchemaVersion))
		_, _ = runWP("option", "update", "forge_min_compatible_schema_version", strconv.Itoa(state.MinCompatibleSchemaVersion))
		_, _ = runWP("option", "update", "forge_last_migration_release", p.ReleaseID)
	}
	return saveSiteRuntimeState(site.RootDir, *state)
}

// reloadRawPressSiteRuntimeFenced starts the incoming release's `rawpress serve` process on a new loopback port,
// verifies `/__rawpress/status` (`X-Raw-Secret`) and `/__forge/db-state`, atomically switches `<siteRoot>/shared/upstream.json`
// for the Site Ingress Proxy, and drains/stops the previous `rawpress serve` process.
func (f *ForgeApp) reloadRawPressSiteRuntimeFenced(ctx context.Context, fence queue.ResourceFence, site ForgeSite, state *SiteRuntimeState, releaseID, releaseDir string) error {
	if err := f.MVC.Queue.VerifyResourceLease(fence.TenantID, fence.ResourceKey, fence.ResourceEpoch, fence.JobID, fence.LeaseEpoch, fence.LeaseToken); err != nil {
		return err
	}
	f.mu.RLock()
	stSite, exists := f.sites[site.ID]
	if !exists || stSite.TenantID != fence.TenantID || (fence.ResourceEpoch > 0 && fence.ResourceEpoch < stSite.LastResourceEpoch) {
		f.mu.RUnlock()
		return queue.ErrLeaseLost
	}
	f.mu.RUnlock()

	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		return err
	}

	// If there is already a live bridge running for an older release, probe the ingress proxy BEFORE reload
	// to prove that switching the `current` symlink alone did NOT update warm PHP OPcache workers!
	if state.ActiveBridgePort > 0 && isProcessAliveWithSubstring(state.ActiveBridgePID, "rawpress") {
		if preRel, preWorkerPID, err := probeSiteReleaseReady(fmt.Sprintf("http://127.0.0.1:%d", state.IngressPort), state.SocketSecret); err == nil {
			state.PreReloadObservedReleaseID = preRel
			state.PreReloadObservedWorkerPID = preWorkerPID
		}
	}

	newBridgePort, err := allocateLocalLoopbackPort()
	if err != nil {
		return err
	}
	sharedDir := filepath.Join(site.RootDir, "shared")
	phpWrapperPath := filepath.Join(sharedDir, "php-opcache-wrapper.sh")
	originURL := fmt.Sprintf("http://127.0.0.1:%d", state.IngressPort)

	bridgeLogPath := filepath.Join(sharedDir, fmt.Sprintf("bridge-%s.log", releaseID))
	bridgeLog, err := os.OpenFile(bridgeLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}

	cmd := exec.Command(phpWrapperPath,
		filepath.Join(releaseDir, "wp-content", "plugins", "rawpress", "rawpress"),
		"serve",
		"--host=127.0.0.1",
		"--port="+strconv.Itoa(newBridgePort),
	)
	cmd.Dir = releaseDir
	cmd.Env = append(os.Environ(),
		"PATH="+filepath.Dir(tc.NodeBinary)+":"+filepath.Dir(tc.PHPBinary)+":"+os.Getenv("PATH"),
		"RAW_SOCKET_SECRET="+state.SocketSecret,
		"RAWPRESS_NODE_HOST=127.0.0.1",
		"RAWPRESS_WS_PORT="+strconv.Itoa(newBridgePort),
		"RAWPRESS_PUBLIC_URL="+originURL,
		"RAWPRESS_PHP_BINARY="+phpWrapperPath,
		"RAWPRESS_PHP_WORKERS=2",
		"RAWPRESS_PHP_WORKERS_SSR=1",
		"RAWPRESS_PHP_WORKERS_API=1",
		"RAWPRESS_PHP_WORKERS_AJAX=1",
		"RAWPRESS_PHP_WORKERS_ADMIN=1",
	)
	cmd.Stdout = bridgeLog
	cmd.Stderr = bridgeLog
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = bridgeLog.Close()
		return fmt.Errorf("forge: start rawpress serve for %s failed: %w", releaseID, err)
	}
	_ = bridgeLog.Close()
	newBridgePID := cmd.Process.Pid
	_ = cmd.Process.Release()

	// Wait for new bridge readiness via GET /__rawpress/status and GET /__forge-health (with X-Forge-Secret / X-Raw-Secret)
	bridgeBaseURL := fmt.Sprintf("http://127.0.0.1:%d", newBridgePort)
	ready := false
	var postWorkerPID int
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			terminateVerifiedProcess(newBridgePID, "rawpress", 500*time.Millisecond)
			return err
		}
		if checkRawPressBridgeReady(bridgeBaseURL, state.SocketSecret) {
			if rel, wpid, err := probeSiteReleaseReady(bridgeBaseURL, state.SocketSecret); err == nil && rel == releaseID {
				ready = true
				postWorkerPID = wpid
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !ready {
		terminateVerifiedProcess(newBridgePID, "rawpress", 500*time.Millisecond)
		logBytes, _ := os.ReadFile(bridgeLogPath)
		return fmt.Errorf("forge: new rawpress serve bridge for %s on port %d failed readiness check: %s", releaseID, newBridgePort, string(logBytes))
	}

	// Re-verify resource lease immediately before switching live ingress traffic!
	if err := f.MVC.Queue.VerifyResourceLease(fence.TenantID, fence.ResourceKey, fence.ResourceEpoch, fence.JobID, fence.LeaseEpoch, fence.LeaseToken); err != nil {
		terminateVerifiedProcess(newBridgePID, "rawpress", 500*time.Millisecond)
		return err
	}

	oldBridgePID := state.ActiveBridgePID
	oldBridgePort := state.ActiveBridgePort

	// Atomically switch `<siteRoot>/shared/upstream.json` to the new bridge port
	upstreamFile := filepath.Join(sharedDir, "upstream.json")
	if err := writeJSONAtomic(upstreamFile, SiteUpstreamState{
		SiteID:       site.ID,
		ReleaseID:    releaseID,
		UpstreamAddr: fmt.Sprintf("127.0.0.1:%d", newBridgePort),
		BridgePID:    newBridgePID,
		UpdatedAt:    time.Now().UTC(),
	}, 0o600); err != nil {
		terminateVerifiedProcess(newBridgePID, "rawpress", 500*time.Millisecond)
		return err
	}

	state.ActiveBridgePID = newBridgePID
	state.ActiveBridgePort = newBridgePort
	state.ActiveReleaseID = releaseID
	state.CurrentSymlink = releaseDir
	state.LastResourceEpoch = fence.ResourceEpoch
	state.PostReloadObservedWorkerPID = postWorkerPID
	if err := saveSiteRuntimeState(site.RootDir, *state); err != nil {
		return err
	}

	// Gracefully drain in-flight HTTP requests on the previous `rawpress serve` bridge before sending SIGTERM to its process group
	if oldBridgePID > 0 && oldBridgePID != newBridgePID && oldBridgePort != newBridgePort {
		time.Sleep(300 * time.Millisecond)
		terminateVerifiedProcess(oldBridgePID, "rawpress", 3*time.Second)
	}
	return nil
}

func checkRawPressBridgeReady(baseURL, secret string) bool {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, baseURL+"/__rawpress/status", nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Raw-Secret", secret)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var payload struct {
		OK    bool `json:"ok"`
		Pools map[string]struct {
			Ready int `json:"ready"`
		} `json:"pools"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || !payload.OK {
		return false
	}
	for _, poolName := range []string{"SSR", "API", "AJAX", "ADMIN"} {
		if payload.Pools[poolName].Ready < 1 {
			return false
		}
	}
	return true
}

func probeSiteReleaseReady(baseURL, secret string) (releaseID string, workerPID int, err error) {
	client := &http.Client{Timeout: 2 * time.Second}
	if secret != "" {
		req, reqErr := http.NewRequest(http.MethodGet, baseURL+"/__forge-health", nil)
		if reqErr == nil {
			req.Header.Set("X-Raw-Secret", secret)
			req.Header.Set("X-Forge-Secret", secret)
			if resp, doErr := client.Do(req); doErr == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var body struct {
						OK        bool   `json:"ok"`
						ReleaseID string `json:"release_id"`
						WorkerPID int    `json:"worker_pid"`
					}
					if decErr := json.NewDecoder(resp.Body).Decode(&body); decErr == nil && body.OK && body.ReleaseID != "" {
						return body.ReleaseID, body.WorkerPID, nil
					}
				}
			}
		}
	}
	return probeSiteDBState(baseURL)
}

func probeSiteDBState(baseURL string) (releaseID string, workerPID int, err error) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(baseURL + "/__forge/db-state")
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	var body struct {
		OK        bool   `json:"ok"`
		ReleaseID string `json:"release_id"`
		WorkerPID int    `json:"worker_pid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", 0, err
	}
	return body.ReleaseID, body.WorkerPID, nil
}

// RollbackSiteRelease performs a schema-compatibility-checked code rollback to targetReleaseID.
// If the database's current MinCompatibleSchemaVersion is greater than targetReleaseID's SchemaVersion,
// automatic code rollback is refused with ErrRollbackSchemaIncompatible and actionable recovery instructions.
func (f *ForgeApp) RollbackSiteRelease(ctx context.Context, tenantID, siteID, targetReleaseID string) (RollbackResult, error) {
	if err := validateSafeForgeIdentifier("site_id", siteID); err != nil {
		return RollbackResult{}, err
	}
	if err := validateSafeForgeIdentifier("release_id", targetReleaseID); err != nil {
		return RollbackResult{}, err
	}
	if actor, ok := mvc.OperationActorFromContext(ctx); ok && strings.TrimSpace(actor.SubjectID) != "" {
		if actor.TenantID != strings.TrimSpace(tenantID) {
			return RollbackResult{}, fmt.Errorf("%w: actor tenant %q cannot rollback tenant %q", mvc.ErrOperationForbidden, actor.TenantID, tenantID)
		}
		hasDeployPerm := false
		for _, role := range actor.Roles {
			if role == "deployer" {
				hasDeployPerm = true
				break
			}
		}
		if !hasDeployPerm {
			return RollbackResult{}, fmt.Errorf("%w: role %v lacks deploy/rollback permission", mvc.ErrOperationForbidden, actor.Roles)
		}
	}
	site, ok := f.GetSite(siteID)
	if !ok {
		return RollbackResult{}, fmt.Errorf("forge: site %q not found", siteID)
	}
	if site.TenantID != strings.TrimSpace(tenantID) {
		return RollbackResult{}, fmt.Errorf("%w: site %q belongs to tenant %q, not %q", mvc.ErrOperationForbidden, siteID, site.TenantID, tenantID)
	}

	state, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		return RollbackResult{}, fmt.Errorf("forge: read runtime state for %q: %w", siteID, err)
	}
	targetReleaseDir := filepath.Clean(filepath.Join(site.RootDir, "releases", targetReleaseID))
	rawManifest, err := os.ReadFile(filepath.Join(targetReleaseDir, "RELEASE_MANIFEST.json"))
	if err != nil {
		return RollbackResult{}, fmt.Errorf("forge: target release %q manifest not found: %w", targetReleaseID, err)
	}
	var targetManifest ReleaseManifest
	if err := json.Unmarshal(rawManifest, &targetManifest); err != nil {
		return RollbackResult{}, err
	}

	if targetManifest.SchemaVersion < state.MinCompatibleSchemaVersion {
		backupFile := state.MigrationBackups[state.CurrentSchemaVersion]
		res := RollbackResult{
			Status:                     "refused",
			ErrorCode:                  "ROLLBACK_REFUSED_IRREVERSIBLE_SCHEMA",
			SiteID:                     site.ID,
			PreviousReleaseID:          state.ActiveReleaseID,
			ActiveReleaseID:            state.ActiveReleaseID,
			TargetReleaseID:            targetReleaseID,
			SchemaCompatible:           false,
			CurrentDBSchemaVersion:     state.CurrentSchemaVersion,
			MinCompatibleSchemaVersion: state.MinCompatibleSchemaVersion,
			TargetCodeSchemaVersion:    targetManifest.SchemaVersion,
			BackupFile:                 backupFile,
			DatabaseStateNote: fmt.Sprintf(
				"Automatic code rollback from %s (db schema v%d, min compatible v%d) to %s (code schema v%d) refused: database contains irreversible schema changes incompatible with release %s.",
				state.ActiveReleaseID, state.CurrentSchemaVersion, state.MinCompatibleSchemaVersion, targetReleaseID, targetManifest.SchemaVersion, targetReleaseID,
			),
			RecoverySteps: []string{
				fmt.Sprintf("1. Keep active release %s running while MariaDB is at schema v%d.", state.ActiveReleaseID, state.CurrentSchemaVersion),
				fmt.Sprintf("2. Either deploy a forward-fix release with schema_version >= %d, OR restore pre-migration backup %q into MariaDB (%s) before switching code to %s.", state.MinCompatibleSchemaVersion, backupFile, state.MariaDBSocketPath, targetReleaseID),
			},
		}
		return res, fmt.Errorf("%w: target release %s (schema v%d) < min_compatible_schema_version (v%d)",
			ErrRollbackSchemaIncompatible, targetReleaseID, targetManifest.SchemaVersion, state.MinCompatibleSchemaVersion)
	}

	prevRelease := state.ActiveReleaseID
	currentLink := filepath.Join(site.RootDir, "current")
	tmpLink := currentLink + ".tmp.rollback." + targetReleaseID
	_ = os.Remove(tmpLink)
	if err := os.Symlink(targetReleaseDir, tmpLink); err != nil {
		return RollbackResult{}, err
	}
	if err := os.Rename(tmpLink, currentLink); err != nil {
		_ = os.Remove(tmpLink)
		return RollbackResult{}, err
	}

	f.mu.Lock()
	var nextEpoch uint64
	if st, exists := f.sites[site.ID]; exists {
		st.LastResourceEpoch++
		nextEpoch = st.LastResourceEpoch
		st.ActiveReleaseID = targetReleaseID
		st.CurrentSymlink = targetReleaseDir
		st.LastDeployedAt = time.Now().UTC()
	}
	f.mu.Unlock()

	if site.RuntimeMode == "rawpress" {
		// Create a synthetic internal verification or direct reload for rollback
		if err := f.reloadRawPressSiteDirect(ctx, site, &state, targetReleaseID, targetReleaseDir, nextEpoch); err != nil {
			return RollbackResult{}, err
		}
	}

	return RollbackResult{
		Status:                     "rolled_back",
		SiteID:                     site.ID,
		PreviousReleaseID:          prevRelease,
		ActiveReleaseID:            targetReleaseID,
		TargetReleaseID:            targetReleaseID,
		SchemaCompatible:           true,
		CurrentDBSchemaVersion:     state.CurrentSchemaVersion,
		MinCompatibleSchemaVersion: state.MinCompatibleSchemaVersion,
		TargetCodeSchemaVersion:    targetManifest.SchemaVersion,
		DatabaseStateNote: fmt.Sprintf(
			"Code rolled back from %s to %s (code schema v%d >= min compatible v%d); shared MariaDB schema remains at v%d (database state is not reversed by code rollback).",
			prevRelease, targetReleaseID, targetManifest.SchemaVersion, state.MinCompatibleSchemaVersion, state.CurrentSchemaVersion,
		),
	}, nil
}

func (f *ForgeApp) reloadRawPressSiteDirect(ctx context.Context, site ForgeSite, state *SiteRuntimeState, releaseID, releaseDir string, resourceEpoch uint64) error {
	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		return err
	}
	newBridgePort, err := allocateLocalLoopbackPort()
	if err != nil {
		return err
	}
	sharedDir := filepath.Join(site.RootDir, "shared")
	phpWrapperPath := filepath.Join(sharedDir, "php-opcache-wrapper.sh")
	originURL := fmt.Sprintf("http://127.0.0.1:%d", state.IngressPort)
	bridgeLogPath := filepath.Join(sharedDir, fmt.Sprintf("bridge-rollback-%s.log", releaseID))
	bridgeLog, err := os.OpenFile(bridgeLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(phpWrapperPath,
		filepath.Join(releaseDir, "wp-content", "plugins", "rawpress", "rawpress"),
		"serve",
		"--host=127.0.0.1",
		"--port="+strconv.Itoa(newBridgePort),
	)
	cmd.Dir = releaseDir
	cmd.Env = append(os.Environ(),
		"PATH="+filepath.Dir(tc.NodeBinary)+":"+filepath.Dir(tc.PHPBinary)+":"+os.Getenv("PATH"),
		"RAW_SOCKET_SECRET="+state.SocketSecret,
		"RAWPRESS_NODE_HOST=127.0.0.1",
		"RAWPRESS_WS_PORT="+strconv.Itoa(newBridgePort),
		"RAWPRESS_PUBLIC_URL="+originURL,
		"RAWPRESS_PHP_BINARY="+phpWrapperPath,
		"RAWPRESS_PHP_WORKERS=2",
		"RAWPRESS_PHP_WORKERS_SSR=1",
		"RAWPRESS_PHP_WORKERS_API=1",
		"RAWPRESS_PHP_WORKERS_AJAX=1",
		"RAWPRESS_PHP_WORKERS_ADMIN=1",
	)
	cmd.Stdout = bridgeLog
	cmd.Stderr = bridgeLog
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = bridgeLog.Close()
		return err
	}
	_ = bridgeLog.Close()
	newBridgePID := cmd.Process.Pid
	_ = cmd.Process.Release()

	bridgeBaseURL := fmt.Sprintf("http://127.0.0.1:%d", newBridgePort)
	ready := false
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		if checkRawPressBridgeReady(bridgeBaseURL, state.SocketSecret) {
			if rel, _, err := probeSiteReleaseReady(bridgeBaseURL, state.SocketSecret); err == nil && rel == releaseID {
				ready = true
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !ready {
		terminateVerifiedProcess(newBridgePID, "rawpress", 500*time.Millisecond)
		return fmt.Errorf("forge: rollback bridge for %s failed readiness check", releaseID)
	}

	oldPID := state.ActiveBridgePID
	oldPort := state.ActiveBridgePort
	if err := writeJSONAtomic(filepath.Join(sharedDir, "upstream.json"), SiteUpstreamState{
		SiteID:       site.ID,
		ReleaseID:    releaseID,
		UpstreamAddr: fmt.Sprintf("127.0.0.1:%d", newBridgePort),
		BridgePID:    newBridgePID,
		UpdatedAt:    time.Now().UTC(),
	}, 0o600); err != nil {
		terminateVerifiedProcess(newBridgePID, "rawpress", 500*time.Millisecond)
		return err
	}
	state.ActiveBridgePID = newBridgePID
	state.ActiveBridgePort = newBridgePort
	state.ActiveReleaseID = releaseID
	state.CurrentSymlink = releaseDir
	if resourceEpoch > state.LastResourceEpoch {
		state.LastResourceEpoch = resourceEpoch
	}
	_ = saveSiteRuntimeState(site.RootDir, *state)
	if oldPID > 0 && oldPID != newBridgePID && oldPort != newBridgePort {
		time.Sleep(300 * time.Millisecond)
		terminateVerifiedProcess(oldPID, "rawpress", 3*time.Second)
	}
	return nil
}

// EnsureSiteServingHealth checks the live serving health of a RawPress site's independent data-plane
// components (`mariadbd`, `site-ingress-proxy`, and `rawpress serve`) and restarts only the failed
// component(s) without restarting healthy peers or spawning duplicate runtimes.
//
// Invocation boundary: EnsureSiteServingHealth is an explicit callable recovery method exposed at
// `POST /api/forge/sites/ensure-health` (and directly in Go). It does not install a background daemon
// or host-level `systemd` unit by default; continuous OS-level process supervision and reboot survival
// remain outside this local reference binary's boundary.
func (f *ForgeApp) EnsureSiteServingHealth(ctx context.Context, tenantID, siteID string) (SiteRuntimeState, error) {
	if err := validateSafeForgeIdentifier("site_id", siteID); err != nil {
		return SiteRuntimeState{}, err
	}
	if actor, ok := mvc.OperationActorFromContext(ctx); ok && strings.TrimSpace(actor.SubjectID) != "" {
		if actor.TenantID != strings.TrimSpace(tenantID) {
			return SiteRuntimeState{}, fmt.Errorf("%w: actor tenant %q cannot manage site in tenant %q", mvc.ErrOperationForbidden, actor.TenantID, tenantID)
		}
		hasDeployPerm := false
		for _, role := range actor.Roles {
			if role == "deployer" {
				hasDeployPerm = true
				break
			}
		}
		if !hasDeployPerm {
			return SiteRuntimeState{}, fmt.Errorf("%w: role %v lacks deploy/health-recovery permission", mvc.ErrOperationForbidden, actor.Roles)
		}
	}
	site, ok := f.GetSite(siteID)
	if !ok {
		return SiteRuntimeState{}, queue.ErrJobNotFound
	}
	if site.TenantID != strings.TrimSpace(tenantID) {
		return SiteRuntimeState{}, fmt.Errorf("%w: site %q belongs to tenant %q, not %q", mvc.ErrOperationForbidden, siteID, site.TenantID, tenantID)
	}

	// Step 1: Ensure shared MariaDB and Site Ingress Proxy are alive (restarts only whichever component is dead).
	state, err := f.EnsureSiteSharedStateInitialized(ctx, siteID)
	if err != nil {
		return SiteRuntimeState{}, err
	}

	// Step 2: If an active release is configured, check whether its `rawpress serve` bridge is alive and ready.
	if state.ActiveReleaseID != "" {
		releaseDir := state.CurrentSymlink
		if releaseDir == "" {
			releaseDir = filepath.Clean(filepath.Join(site.RootDir, "releases", state.ActiveReleaseID))
		}
		bridgeBaseURL := fmt.Sprintf("http://127.0.0.1:%d", state.ActiveBridgePort)
		bridgeHealthy := state.ActiveBridgePort > 0 &&
			isProcessAliveWithSubstring(state.ActiveBridgePID, "rawpress") &&
			checkRawPressBridgeReady(bridgeBaseURL, state.SocketSecret)
		if !bridgeHealthy {
			if err := f.reloadRawPressSiteDirect(ctx, site, &state, state.ActiveReleaseID, releaseDir, state.LastResourceEpoch); err != nil {
				return SiteRuntimeState{}, err
			}
		}
	}
	return readSiteRuntimeState(site.RootDir)
}

// BackupRestoreVerification records the verified state of a pre-migration SQL dump restored into a disposable database.
type BackupRestoreVerification struct {
	DisposableDatabase         string `json:"disposable_database"`
	BackupFile                 string `json:"backup_file"`
	RestoredSchemaVersion      int    `json:"restored_schema_version"`
	RestoredMinCompatibleVer   int    `json:"restored_min_compatible_version"`
	RestoredCustomBanner       string `json:"restored_custom_banner"`
	RestoredDBActionCount      int    `json:"restored_db_action_count"`
	RestoredHasV3BreakingField bool   `json:"restored_has_v3_breaking_field"`
	ActiveDBSchemaVersion      int    `json:"active_db_schema_version"`
	ActiveDBHasV3BreakingField bool   `json:"active_db_has_v3_breaking_field"`
}

// VerifyBackupRestoreInDisposableDatabase restores backupFilePath into a separate disposable MariaDB
// database (`rawpress_restore_verify`) on the site's private MariaDB instance, verifies the restored
// schema version and synthetic application data, confirms the active `rawpress_site` database was not
// modified, and drops the disposable database before returning.
func (f *ForgeApp) VerifyBackupRestoreInDisposableDatabase(ctx context.Context, siteID, backupFilePath string) (BackupRestoreVerification, error) {
	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	site, ok := f.GetSite(siteID)
	if !ok {
		return BackupRestoreVerification{}, fmt.Errorf("forge: site %q not found", siteID)
	}
	state, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	sqlBytes, err := os.ReadFile(backupFilePath)
	if err != nil {
		return BackupRestoreVerification{}, fmt.Errorf("forge: read backup file %q: %w", backupFilePath, err)
	}
	if len(sqlBytes) == 0 {
		return BackupRestoreVerification{}, fmt.Errorf("forge: backup file %q is empty", backupFilePath)
	}

	const disposableDB = "rawpress_restore_verify"
	runSQL := func(dbName, query string, stdin []byte) (string, error) {
		extra := []string{"-u", "root", "-N", "-B"}
		if dbName != "" {
			extra = append(extra, dbName)
		}
		if query != "" {
			extra = append(extra, "-e", query)
		}
		args, argErr := buildMariaDBClientArgs(state.MariaDBSocketPath, "", 0, true, extra...)
		if argErr != nil {
			return "", argErr
		}
		cmd := exec.CommandContext(ctx, tc.MariaDBClientBinary, args...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	if out, err := runSQL("", fmt.Sprintf("DROP DATABASE IF EXISTS %s; CREATE DATABASE %s;", disposableDB, disposableDB), nil); err != nil {
		return BackupRestoreVerification{}, fmt.Errorf("forge: create disposable db failed: %w (%s)", err, out)
	}
	defer func() {
		_, _ = runSQL("", fmt.Sprintf("DROP DATABASE IF EXISTS %s;", disposableDB), nil)
	}()

	if out, err := runSQL(disposableDB, "", sqlBytes); err != nil {
		return BackupRestoreVerification{}, fmt.Errorf("forge: restore sql dump into %s failed: %w (%s)", disposableDB, err, out)
	}

	queryOption := func(dbName, optName string) (string, error) {
		q := fmt.Sprintf("SELECT option_value FROM wp_options WHERE option_name = '%s' LIMIT 1;", optName)
		return runSQL(dbName, q, nil)
	}

	schemaStr, err := queryOption(disposableDB, "forge_schema_version")
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	minCompatStr, err := queryOption(disposableDB, "forge_min_compatible_schema_version")
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	bannerStr, err := queryOption(disposableDB, "rawpress_forge_custom_banner")
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	actionsStr, err := queryOption(disposableDB, "forge_db_action_count")
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	v3OnlyStr, err := queryOption(disposableDB, "rawpress_forge_schema_v3_only")
	if err != nil {
		return BackupRestoreVerification{}, err
	}

	activeSchemaStr, err := queryOption("rawpress_site", "forge_schema_version")
	if err != nil {
		return BackupRestoreVerification{}, err
	}
	activeV3OnlyStr, err := queryOption("rawpress_site", "rawpress_forge_schema_v3_only")
	if err != nil {
		return BackupRestoreVerification{}, err
	}

	restoredSchema, _ := strconv.Atoi(schemaStr)
	restoredMinCompat, _ := strconv.Atoi(minCompatStr)
	restoredActions, _ := strconv.Atoi(actionsStr)
	activeSchema, _ := strconv.Atoi(activeSchemaStr)

	return BackupRestoreVerification{
		DisposableDatabase:         disposableDB,
		BackupFile:                 backupFilePath,
		RestoredSchemaVersion:      restoredSchema,
		RestoredMinCompatibleVer:   restoredMinCompat,
		RestoredCustomBanner:       bannerStr,
		RestoredDBActionCount:      restoredActions,
		RestoredHasV3BreakingField: v3OnlyStr != "",
		ActiveDBSchemaVersion:      activeSchema,
		ActiveDBHasV3BreakingField: activeV3OnlyStr == "v3-breaking",
	}, nil
}

// StopSiteRuntime terminates the independent data-plane OS processes (`site-ingress-proxy`, `rawpress serve`, `mariadbd`)
// for siteID during disposable test cleanup. Note that `ForgeApp.MVC.Shutdown` intentionally does NOT call StopSiteRuntime
// because management-plane shutdown must not take down running customer sites!
func (f *ForgeApp) StopSiteRuntime(siteID string) error {
	site, ok := f.GetSite(siteID)
	if !ok {
		return nil
	}
	state, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		return nil
	}
	if state.IngressPID > 0 {
		terminateVerifiedProcess(state.IngressPID, "RAWGO_FORGE_INGRESS_PROXY", 2*time.Second)
	}
	if state.ActiveBridgePID > 0 {
		terminateVerifiedProcess(state.ActiveBridgePID, "rawpress", 3*time.Second)
	}
	if state.MariaDBPID > 0 {
		terminateVerifiedProcess(state.MariaDBPID, state.MariaDBSocketPath, 4*time.Second)
	}
	if state.MariaDBSocketPath != "" && strings.HasPrefix(state.MariaDBSocketPath, "/tmp/rpfg-") {
		_ = os.RemoveAll(filepath.Dir(state.MariaDBSocketPath))
	}
	return nil
}

// IssueRawPressGuestSocketToken creates a signed RawPress WebSocket handshake token (`<base64>.<hmac-sha256>`)
// matching RawPress's `verifyToken` contract in `src/Bridge/Node/runtime.js`.
func IssueRawPressGuestSocketToken(secret, originURL string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	emptyHash := sha256.Sum256(nil)
	claims := map[string]any{
		"uid":          0,
		"exp":          time.Now().Add(ttl).Unix(),
		"aud":          originURL,
		"bridgeOrigin": originURL,
		"cookieName":   "wordpress_logged_in_forge",
		"session":      hex.EncodeToString(emptyHash[:]),
		"nonce":        randomHexString(12),
	}
	rawJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoded := base64.StdEncoding.EncodeToString(rawJSON)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(rawJSON)
	sig := hex.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, nil
}

// ============================================================================
// Independent Site Ingress Reverse Proxy (HTTP + WebSocket Tunneling)
// ============================================================================

// RunSiteIngressProxyLoop runs the per-site HTTP + WebSocket reverse proxy that reads `<siteRoot>/shared/upstream.json`
// and forwards traffic to the active `rawpress serve` bridge port.
func RunSiteIngressProxyLoop(listenAddr, upstreamFile string) error {
	var mu sync.RWMutex
	var cachedState SiteUpstreamState
	var lastMod time.Time

	getUpstream := func(forceReload bool) (SiteUpstreamState, error) {
		st, err := os.Stat(upstreamFile)
		if err != nil {
			return SiteUpstreamState{}, err
		}
		mu.RLock()
		if !forceReload && !lastMod.IsZero() && st.ModTime().Equal(lastMod) && cachedState.UpstreamAddr != "" {
			cur := cachedState
			mu.RUnlock()
			return cur, nil
		}
		mu.RUnlock()

		raw, err := os.ReadFile(upstreamFile)
		if err != nil {
			return SiteUpstreamState{}, err
		}
		var next SiteUpstreamState
		if err := json.Unmarshal(raw, &next); err != nil {
			return SiteUpstreamState{}, err
		}
		mu.Lock()
		cachedState = next
		lastMod = st.ModTime()
		mu.Unlock()
		return next, nil
	}

	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   3 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}

	siteRoot := filepath.Dir(filepath.Dir(upstreamFile))

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := getUpstream(false)
		if err != nil || strings.TrimSpace(up.UpstreamAddr) == "" {
			http.Error(w, "site has no active release upstream", http.StatusServiceUnavailable)
			return
		}

		// Serve persistent media uploads (/wp-content/uploads/*) through the active release's symlinked
		// `<siteRoot>/current/wp-content/uploads` directory (since RawPress's Node `serveStatic` checks
		// `realpath(file).startsWith(realpath(wpContentDir))` and delegates symlinked shared uploads to the ingress proxy).
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/wp-content/uploads/") {
			relUpload := strings.TrimPrefix(r.URL.Path, "/wp-content/uploads/")
			if relUpload != "" && !strings.Contains(relUpload, "..") {
				uploadsRoot := filepath.Join(siteRoot, "current", "wp-content", "uploads")
				targetPath := filepath.Clean(filepath.Join(uploadsRoot, filepath.FromSlash(relUpload)))
				if strings.HasPrefix(targetPath, filepath.Clean(uploadsRoot)+string(os.PathSeparator)) {
					if st, stErr := os.Stat(targetPath); stErr == nil && !st.IsDir() {
						if up.ReleaseID != "" {
							w.Header().Set("X-Forge-Release", up.ReleaseID)
						}
						http.ServeFile(w, r, targetPath)
						return
					}
				}
			}
		}

		// Handle WebSocket Upgrade tunneling (`Upgrade: websocket`)
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
				return
			}
			backendConn, err := net.DialTimeout("tcp", up.UpstreamAddr, 3*time.Second)
			if err != nil {
				// Retry once with forced upstream reload in case cutover just occurred
				if up2, err2 := getUpstream(true); err2 == nil && up2.UpstreamAddr != "" {
					backendConn, err = net.DialTimeout("tcp", up2.UpstreamAddr, 3*time.Second)
				}
				if err != nil {
					http.Error(w, "upstream websocket unavailable", http.StatusBadGateway)
					return
				}
			}
			clientConn, clientBuf, err := hj.Hijack()
			if err != nil {
				_ = backendConn.Close()
				return
			}
			if err := r.Write(backendConn); err != nil {
				_ = clientConn.Close()
				_ = backendConn.Close()
				return
			}
			if n := clientBuf.Reader.Buffered(); n > 0 {
				buffered := make([]byte, n)
				_, _ = io.ReadFull(clientBuf, buffered)
				_, _ = backendConn.Write(buffered)
			}
			done := make(chan struct{}, 2)
			go func() {
				_, _ = io.Copy(backendConn, clientConn)
				if tc, ok := backendConn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
				done <- struct{}{}
			}()
			go func() {
				_, _ = io.Copy(clientConn, backendConn)
				if tc, ok := clientConn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
				done <- struct{}{}
			}()
			<-done
			_ = clientConn.Close()
			_ = backendConn.Close()
			return
		}

		var bodyBytes []byte
		if r.Body != nil {
			bodyBytes, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
		}

		forwardOnce := func(targetAddr string) (*http.Response, error) {
			u := *r.URL
			u.Scheme = "http"
			u.Host = targetAddr
			outReq, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), bytes.NewReader(bodyBytes))
			if err != nil {
				return nil, err
			}
			outReq.Host = r.Host
			for k, vv := range r.Header {
				for _, v := range vv {
					outReq.Header.Add(k, v)
				}
			}
			return transport.RoundTrip(outReq)
		}

		resp, err := forwardOnce(up.UpstreamAddr)
		if err != nil {
			// If the old bridge was just drained/closed during cutover, reload upstream.json and retry once!
			if up2, err2 := getUpstream(true); err2 == nil && up2.UpstreamAddr != "" {
				resp, err = forwardOnce(up2.UpstreamAddr)
				if err == nil {
					up = up2
				}
			}
			if err != nil {
				http.Error(w, "upstream bridge error: "+err.Error(), http.StatusBadGateway)
				return
			}
		} else if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable {
			if up2, err2 := getUpstream(true); err2 == nil && up2.UpstreamAddr != "" && up2.UpstreamAddr != up.UpstreamAddr {
				_ = resp.Body.Close()
				if resp2, rerr2 := forwardOnce(up2.UpstreamAddr); rerr2 == nil {
					resp = resp2
					up = up2
				}
			}
		}
		defer resp.Body.Close()

		for k, vv := range resp.Header {
			for _, v := range vv {
				w.Header().Add(k, v)
			}
		}
		if w.Header().Get("X-Forge-Release") == "" && up.ReleaseID != "" {
			w.Header().Set("X-Forge-Release", up.ReleaseID)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})

	srv := &http.Server{
		Addr:    listenAddr,
		Handler: handler,
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	err := srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// ============================================================================
// Minimal Zero-Dependency RFC 6455 WebSocket Client Helper for Verification
// ============================================================================

type RawPressWSClient struct {
	conn net.Conn
}

func DialRawPressWebSocket(wsURL, originURL, hostHeader string, timeout time.Duration) (*RawPressWSClient, error) {
	trimmed := strings.TrimPrefix(wsURL, "ws://")
	addr := trimmed
	pathAndQuery := "/"
	if slash := strings.IndexByte(trimmed, '/'); slash >= 0 {
		addr = trimmed[:slash]
		pathAndQuery = trimmed[slash:]
	}
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	wsKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	if hostHeader == "" {
		hostHeader = addr
	}
	reqStr := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nOrigin: %s\r\n\r\n",
		pathAndQuery, hostHeader, wsKey, originURL,
	)
	if _, err := conn.Write([]byte(reqStr)); err != nil {
		_ = conn.Close()
		return nil, err
	}

	var respBuf []byte
	tmp := make([]byte, 1)
	for {
		n, err := conn.Read(tmp)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if n > 0 {
			respBuf = append(respBuf, tmp[0])
			if bytes.HasSuffix(respBuf, []byte("\r\n\r\n")) {
				break
			}
			if len(respBuf) > 8192 {
				_ = conn.Close()
				return nil, errors.New("websocket handshake headers too large")
			}
		}
	}
	if !strings.HasPrefix(string(respBuf), "HTTP/1.1 101") {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake failed: %s", strings.TrimSpace(string(respBuf)))
	}
	_ = conn.SetDeadline(time.Time{})
	return &RawPressWSClient{conn: conn}, nil
}

func (c *RawPressWSClient) ReadTextFrame(timeout time.Duration) (string, error) {
	if timeout > 0 {
		_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
		defer c.conn.SetReadDeadline(time.Time{})
	}
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
			return "", err
		}
		opcode := hdr[0] & 0x0f
		masked := (hdr[1] & 0x80) != 0
		payloadLen := int64(hdr[1] & 0x7f)
		if payloadLen == 126 {
			var ext [2]byte
			if _, err := io.ReadFull(c.conn, ext[:]); err != nil {
				return "", err
			}
			payloadLen = int64(binary.BigEndian.Uint16(ext[:]))
		} else if payloadLen == 127 {
			var ext [8]byte
			if _, err := io.ReadFull(c.conn, ext[:]); err != nil {
				return "", err
			}
			payloadLen = int64(binary.BigEndian.Uint64(ext[:]))
		}
		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(c.conn, maskKey[:]); err != nil {
				return "", err
			}
		}
		payload := make([]byte, payloadLen)
		if payloadLen > 0 {
			if _, err := io.ReadFull(c.conn, payload); err != nil {
				return "", err
			}
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}
		switch opcode {
		case 0x1: // Text frame
			return string(payload), nil
		case 0x8: // Close frame
			return "", io.EOF
		case 0x9: // Ping -> reply Pong
			_ = c.WriteFrame(0xA, payload)
		}
	}
}

func (c *RawPressWSClient) WriteTextFrame(msg string) error {
	return c.WriteFrame(0x1, []byte(msg))
}

func (c *RawPressWSClient) WriteFrame(opcode byte, payload []byte) error {
	var maskKey [4]byte
	_, _ = rand.Read(maskKey[:])
	var buf bytes.Buffer
	buf.WriteByte(0x80 | (opcode & 0x0f))
	n := len(payload)
	if n < 126 {
		buf.WriteByte(0x80 | byte(n))
	} else if n <= 65535 {
		buf.WriteByte(0x80 | 126)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		buf.Write(ext[:])
	} else {
		buf.WriteByte(0x80 | 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		buf.Write(ext[:])
	}
	buf.Write(maskKey[:])
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ maskKey[i%4]
	}
	buf.Write(masked)
	_, err := c.conn.Write(buf.Bytes())
	return err
}

func (c *RawPressWSClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
