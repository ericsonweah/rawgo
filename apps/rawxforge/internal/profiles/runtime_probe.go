package profiles

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/deploy"
)

// FrameworkQualificationStatus reports the honest runtime & source availability of a target framework on a host.
type FrameworkQualificationStatus struct {
	Framework            string            `json:"framework"`
	DisplayName          string            `json:"display_name"`
	ProfileName          string            `json:"profile_name"`
	QualifiedToExecute   bool              `json:"qualified_to_execute"`
	Status               string            `json:"status"` // "ready_for_execution", "missing_prerequisite"
	SourceRoot           string            `json:"source_root,omitempty"`
	DetectedBinaries     map[string]string `json:"detected_binaries"`
	DetectedVersions     map[string]string `json:"detected_versions"`
	BackendModesVerified []string          `json:"backend_modes_verified,omitempty"`
	MissingPrerequisites []string          `json:"missing_prerequisites,omitempty"`
}

// HostEnvironmentReport captures the observed OS/arch, isolation substrate, toolchains, and 8-framework readiness.
type HostEnvironmentReport struct {
	GOOS                     string                         `json:"goos"`
	GOARCH                   string                         `json:"goarch"`
	VerifiedLinuxIsolation   bool                           `json:"verified_linux_isolation"`
	DockerDaemonReachable    bool                           `json:"docker_daemon_reachable"`
	UntrustedBuildsPermitted bool                           `json:"untrusted_builds_permitted"`
	HostCapabilities         deploy.HostCapabilities        `json:"host_capabilities"`
	Toolchains               map[string]string              `json:"toolchains"`
	Frameworks               []FrameworkQualificationStatus `json:"frameworks"`
	CheckedAt                time.Time                      `json:"checked_at"`
}

// DiscoverHostEnvironment inspects installed compilers/runtimes, isolation substrates,
// and accessible first-party framework checkouts without mutating any directory.
func DiscoverHostEnvironment(ctx context.Context, rawgoWorkspaceRoot string) HostEnvironmentReport {
	if ctx == nil {
		ctx = context.Background()
	}
	caps := deploy.ProbeHostCapabilities(deploy.HostProbeOptions{})
	_, untrustedErr := deploy.EvaluateUntrustedAdmission(Catalog()[0].BaseProfile, true, caps)
	untrustedOK := untrustedErr == nil

	dockerReachable := false
	if dockerBin, err := exec.LookPath("docker"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if cmd := exec.CommandContext(cctx, dockerBin, "info", "--format", "{{.ServerVersion}}"); cmd.Run() == nil {
			dockerReachable = true
		}
		cancel()
	}

	bins := map[string][]string{
		"go":           {"go", "/usr/local/bin/go"},
		"node":         {"node", "/usr/local/bin/node"},
		"python3":      {"/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3", "/usr/local/bin/python3"},
		"php":          {"/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "/usr/local/bin/php", "php", "/usr/bin/php"},
		"php-fpm":      {"/usr/local/opt/php@8.4/sbin/php-fpm", "/usr/local/opt/php/sbin/php-fpm", "/usr/local/sbin/php-fpm", "/usr/sbin/php-fpm", "php-fpm"},
		"mariadbd":     {"/usr/local/bin/mariadbd", "/usr/sbin/mariadbd", "mariadbd"},
		"mariadb-dump": {"/usr/local/bin/mariadb-dump", "/usr/bin/mariadb-dump", "mariadb-dump"},
		"wp":           {"/usr/local/bin/wp", "/usr/bin/wp", "wp"},
		"cargo":        {"/usr/local/cargo/bin/cargo", "cargo", "/usr/local/bin/cargo", "/usr/bin/cargo"},
		"rustc":        {"/usr/local/cargo/bin/rustc", "rustc", "/usr/local/bin/rustc", "/usr/bin/rustc"},
		"clang++":      {"clang++", "/usr/bin/clang++", "g++", "/usr/bin/g++"},
		"cmake":        {"cmake", "/usr/local/bin/cmake", "/usr/bin/cmake"},
		"git":          {"git", "/usr/local/bin/git", "/usr/bin/git"},
		"sqlite3":      {"sqlite3", "/usr/bin/sqlite3", "/usr/local/bin/sqlite3"},
	}

	resolvedBins := make(map[string]string, len(bins))
	versions := make(map[string]string, len(bins))
	for logical, candidates := range bins {
		if p := findExecutable(candidates...); p != "" {
			resolvedBins[logical] = p
			versions[logical] = probeVersionLine(ctx, logical, p)
		}
	}

	absRawGo := resolveWorkspaceRoot(rawgoWorkspaceRoot)
	projectsRoot := ""
	if absRawGo != "" {
		// /Users/.../sites/projects/GoLang/rawxforge -> /Users/.../sites/projects
		projectsRoot = filepath.Dir(filepath.Dir(absRawGo))
	}

	var statuses []FrameworkQualificationStatus
	for _, contract := range Catalog() {
		st := FrameworkQualificationStatus{
			Framework:        contract.Framework,
			DisplayName:      contract.DisplayName,
			ProfileName:      contract.BaseProfile.Name,
			DetectedBinaries: make(map[string]string),
			DetectedVersions: make(map[string]string),
		}
		for _, reqBin := range contract.ToolchainBinaries {
			if p, ok := resolvedBins[reqBin]; ok {
				st.DetectedBinaries[reqBin] = p
				st.DetectedVersions[reqBin] = versions[reqBin]
			} else {
				st.MissingPrerequisites = append(st.MissingPrerequisites, "missing executable: "+reqBin)
			}
		}

		srcRoot, modes, missingSrc := locateFrameworkSources(contract.Framework, absRawGo, projectsRoot, resolvedBins)
		st.SourceRoot = srcRoot
		st.BackendModesVerified = modes
		if missingSrc != "" {
			st.MissingPrerequisites = append(st.MissingPrerequisites, missingSrc)
		}

		if len(st.MissingPrerequisites) == 0 {
			st.QualifiedToExecute = true
			st.Status = "ready_for_execution"
		} else {
			st.QualifiedToExecute = false
			st.Status = "missing_prerequisite"
		}
		statuses = append(statuses, st)
	}

	return HostEnvironmentReport{
		GOOS:                     runtime.GOOS,
		GOARCH:                   runtime.GOARCH,
		VerifiedLinuxIsolation:   untrustedOK,
		DockerDaemonReachable:    dockerReachable,
		UntrustedBuildsPermitted: untrustedOK,
		HostCapabilities:         caps,
		Toolchains:               versions,
		Frameworks:               statuses,
		CheckedAt:                time.Now().UTC(),
	}
}

func resolveWorkspaceRoot(hint string) string {
	candidates := []string{hint, ".", "../..", "../../.."}
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if st, err := os.Stat(filepath.Join(abs, "mvc", "go.mod")); err == nil && !st.IsDir() {
			return abs
		}
	}
	return ""
}

func locateFrameworkSources(fw, rawgoRoot, projectsRoot string, bins map[string]string) (string, []string, string) {
	checkDir := func(envKey string, markerRel string, fallbacks ...string) string {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			if st, err := os.Stat(filepath.Join(v, markerRel)); err == nil && !st.IsDir() {
				if abs, err := filepath.Abs(v); err == nil {
					return abs
				}
				return v
			}
			return ""
		}
		for _, fb := range fallbacks {
			if fb == "" {
				continue
			}
			if st, err := os.Stat(filepath.Join(fb, markerRel)); err == nil && !st.IsDir() {
				if abs, err := filepath.Abs(fb); err == nil {
					return abs
				}
				return fb
			}
		}
		return ""
	}

	switch fw {
	case domain.FrameworkNexosJS:
		p := checkDir("RAWXFORGE_NEXOSJS_ROOT", "package.json",
			filepath.Join(projectsRoot, "javascript", "node", "rawnode", "www.nexosjs.com", "source"),
		)
		if p == "" {
			return "", nil, "missing NexosJs source checkout (set RAWXFORGE_NEXOSJS_ROOT)"
		}
		nm := filepath.Join(filepath.Dir(p), "node_modules", "rawnode-unified", "package.json")
		if _, err := os.Stat(nm); err != nil {
			return p, nil, "missing compatible rawnode-* sibling packages next to NexosJs checkout"
		}
		return p, []string{"enterprise-manifest"}, ""

	case domain.FrameworkRawNode:
		p := checkDir("RAWXFORGE_RAWNODE_ROOT", filepath.Join("http", "package", "package.json"),
			filepath.Join(projectsRoot, "javascript", "node", "rawnode", "primitives"),
		)
		if p == "" {
			return "", nil, "missing RawNode primitives checkout (set RAWXFORGE_RAWNODE_ROOT)"
		}
		modes := []string{"standalone"}
		mvcDir := filepath.Join(filepath.Dir(p), "rawnode-mvc", "package.json")
		if _, err := os.Stat(mvcDir); err == nil {
			modes = append(modes, "mvc")
		}
		return p, modes, ""

	case domain.FrameworkRawGo:
		if rawgoRoot == "" {
			return "", nil, "missing RawGo workspace root"
		}
		return rawgoRoot, []string{"mvc-core", "standalone", "mvc-full"}, ""

	case domain.FrameworkRawPy:
		p := checkDir("RAWXFORGE_RAWPY_ROOT", filepath.Join("examples", "inventory_app", "app.py"),
			filepath.Join(projectsRoot, "python", "RawPy"),
		)
		if p == "" {
			return "", nil, "missing RawPy checkout (set RAWXFORGE_RAWPY_ROOT)"
		}
		return p, []string{"mvc", "standalone", "rpt1-rpu1-workers"}, ""

	case domain.FrameworkRawPHP:
		p := checkDir("RAWXFORGE_RAWPHP_ROOT", filepath.Join("packages", "mvc", "autoload.php"),
			filepath.Join(projectsRoot, "php", "rawphp"),
		)
		if p == "" {
			return "", nil, "missing RawPHP checkout (set RAWXFORGE_RAWPHP_ROOT)"
		}
		return p, []string{"http-server-daemon", "standalone-packages"}, ""

	case domain.FrameworkRawPress:
		wpRoot := checkDir("RAWXFORGE_RAWPRESS_WP_ROOT", filepath.Join("wp-content", "plugins", "rawpress", "rawpress.php"),
			filepath.Join(projectsRoot, "javascript", "node", "wordpress", "www.rawpress.org"),
		)
		if wpRoot == "" {
			// Also check wp-load.php + wp-content/plugins/rawpress
			cand := filepath.Join(projectsRoot, "javascript", "node", "wordpress", "www.rawpress.org")
			if _, err := os.Stat(filepath.Join(cand, "wp-load.php")); err == nil {
				wpRoot = cand
			}
		}
		phpPress := checkDir("RAWXFORGE_RAWPRESS_PHP_ROOT", filepath.Join("bootstrap", "app.php"),
			filepath.Join(projectsRoot, "php", "rawpress"),
		)
		var modes []string
		if wpRoot != "" && bins["mariadbd"] != "" && bins["wp"] != "" {
			modes = append(modes, "wordpress-mariadb-bridge")
		}
		if phpPress != "" || wpRoot != "" {
			modes = append(modes, "php-sapi-sqlite")
		}
		chosen := wpRoot
		if chosen == "" {
			chosen = phpPress
		}
		if chosen == "" || len(modes) == 0 {
			return "", nil, "missing RawPress checkout (set RAWXFORGE_RAWPRESS_WP_ROOT or RAWXFORGE_RAWPRESS_PHP_ROOT)"
		}
		return chosen, modes, ""

	case domain.FrameworkRawRust:
		p := checkDir("RAWXFORGE_RAWRUST_ROOT", filepath.Join("crates", "rawrust-mvc", "Cargo.toml"),
			filepath.Join(projectsRoot, "rust", "rawrust"),
		)
		if p == "" {
			return "", nil, "missing RawRust checkout (set RAWXFORGE_RAWRUST_ROOT)"
		}
		return p, []string{"mvc", "standalone-crates"}, ""

	case domain.FrameworkRawCPP:
		p := checkDir("RAWXFORGE_RAWCPP_ROOT", filepath.Join("mvc", "CMakeLists.txt"),
			filepath.Join(projectsRoot, "c++", "rawcpp"),
		)
		if p == "" {
			return "", nil, "missing RawCPP checkout (set RAWXFORGE_RAWCPP_ROOT)"
		}
		return p, []string{"mvc", "standalone-primitives"}, ""
	}
	return "", nil, "unknown framework"
}

func findExecutable(candidates ...string) string {
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if filepath.IsAbs(c) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return c
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

func probeVersionLine(ctx context.Context, logical, binPath string) string {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := []string{"--version"}
	if logical == "go" {
		args = []string{"version"}
	}
	out, err := exec.CommandContext(cctx, binPath, args...).CombinedOutput()
	if err != nil && len(out) == 0 {
		return "unknown"
	}
	first := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	if len(first) > 120 {
		first = first[:120]
	}
	return first
}
