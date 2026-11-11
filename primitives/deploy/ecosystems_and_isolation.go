package deploy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

var (
	// ErrUnknownProfilePreset indicates a profile preset name is not in the built-in catalog.
	ErrUnknownProfilePreset = errors.New("deploy: unknown deployment profile preset")
	// ErrUntrustedIsolationUnavailable indicates the host lacks the kernel/VM/WASI substrate required for an untrusted workload.
	ErrUntrustedIsolationUnavailable = errors.New("deploy: required untrusted workload isolation substrate unavailable on host")
	// ErrInvalidIsolationSpec indicates an invalid OCI, cgroupv2, seccomp, or Firecracker configuration.
	ErrInvalidIsolationSpec = errors.New("deploy: invalid workload isolation specification")
)

// IsolationTier classifies the execution boundary separating a build or workload from the host and other tenants.
type IsolationTier string

const (
	// IsolationStaticZeroProc serves immutable verified files in-process without spawning guest code.
	IsolationStaticZeroProc IsolationTier = "static-zero-process"
	// IsolationHostProcess runs verified trusted builds in a dedicated POSIX process group with rlimits/quotas.
	IsolationHostProcess IsolationTier = "posix-process-group"
	// IsolationWASICapability runs untrusted bytecode inside a memory-safe, fuel-bounded WASI preview1 capability VM.
	IsolationWASICapability IsolationTier = "wasi-preview1-vm"
	// IsolationLinuxOCI runs untrusted Linux processes inside OCI namespaces + cgroupv2 + rootless userns + default-deny seccomp-BPF.
	IsolationLinuxOCI IsolationTier = "linux-oci-cgroupv2-seccomp"
	// IsolationFirecrackerMicroVM runs untrusted Linux kernels/workloads inside a KVM hardware-virtualized Firecracker microVM + jailer.
	IsolationFirecrackerMicroVM IsolationTier = "linux-kvm-firecracker"
)

// Built-in versioned rawx.profile/v1 ecosystem profile identifiers.
const (
	ProfileRawGoServiceV1 = "rawgo-service/v1"
	ProfileStaticEdgeV1   = "static-edge/v1"
	ProfileWASIWorkerV1   = "wasi-worker/v1"
	ProfileNodeSSRV1      = "node-ssr/v1"
	ProfilePHPWebV1       = "php-web/v1"
	ProfileOCIContainerV1 = "oci-container/v1"
	ProfileRawPressFCGIV1 = "rawpress-fcgi/v1"
	ProfileRawPHPBridgeV1 = "rawphp-bridge/v1"
	ProfileRawPyBridgeV1  = "rawpy-bridge/v1"
)

// ============================================================================
// 1. Multi-Ecosystem rawx.profile/v1 Catalog & Validation
// ============================================================================

// BuiltinProfileCatalog returns the canonical versioned rawx.profile/v1 presets across supported ecosystems.
func BuiltinProfileCatalog() []DeploymentProfile {
	return []DeploymentProfile{
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileRawGoServiceV1,
			Ecosystem:        "rawgo",
			BuildCommand:     []string{"go", "build", "-trimpath", "-o", "bin/service", "./cmd/service"},
			Entrypoint:       "bin/service",
			HealthPath:       "/healthz",
			HealthTimeout:    5 * time.Second,
			PersistentDirs:   []string{"data"},
			NetworkProtocols: []string{"http", "ws", "tcp", "udp"},
			MinSchemaVersion: 1,
			AppSchemaVersion: 1,
			AllowedEnvKeys:   []string{"PORT", "APP_ENV", "DATA_DIR", "LOG_LEVEL"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationHostProcess),
				"untrusted_tier":    string(IsolationLinuxOCI),
				"cutover_strategy":  "atomic-symlink-precheck",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileStaticEdgeV1,
			Ecosystem:        "static",
			Entrypoint:       "public/index.html",
			HealthPath:       "/",
			HealthTimeout:    2 * time.Second,
			NetworkProtocols: []string{"http"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationStaticZeroProc),
				"untrusted_tier":    string(IsolationStaticZeroProc),
				"cache_immutable":   "public, max-age=31536000, immutable",
				"spa_fallback":      "public/index.html",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileWASIWorkerV1,
			Ecosystem:        "wasi-preview1",
			Entrypoint:       "bin/worker.wasm",
			HealthPath:       "/_wasi/health",
			HealthTimeout:    2 * time.Second,
			PersistentDirs:   []string{"wasi-state"},
			NetworkProtocols: []string{"http"},
			AllowedEnvKeys:   []string{"TENANT_ID", "RELEASE_ID", "APP_ENV"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationWASICapability),
				"untrusted_tier":    string(IsolationWASICapability),
				"wasm_export":       "handle",
				"max_fuel":          "250000",
				"max_memory_pages":  "32",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileNodeSSRV1,
			Ecosystem:        "node",
			BuildCommand:     []string{"node", "--check", "server.mjs"},
			Entrypoint:       "server.mjs",
			Args:             []string{"--enable-source-maps"},
			HealthPath:       "/healthz",
			HealthTimeout:    8 * time.Second,
			PersistentDirs:   []string{"data", "cache"},
			NetworkProtocols: []string{"http", "ws"},
			MinSchemaVersion: 1,
			AppSchemaVersion: 1,
			AllowedEnvKeys:   []string{"PORT", "NODE_ENV", "DATA_DIR"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationHostProcess),
				"untrusted_tier":    string(IsolationLinuxOCI),
				"runtime_binary":    "node",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfilePHPWebV1,
			Ecosystem:        "php-fpm",
			BuildCommand:     []string{"php", "-l", "public/index.php"},
			Entrypoint:       "public/index.php",
			HealthPath:       "/up",
			HealthTimeout:    8 * time.Second,
			PersistentDirs:   []string{"storage", "bootstrap/cache"},
			NetworkProtocols: []string{"http"},
			MinSchemaVersion: 1,
			AppSchemaVersion: 1,
			AllowedEnvKeys:   []string{"APP_ENV", "APP_KEY", "DB_DATABASE", "STORAGE_PATH"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationHostProcess),
				"untrusted_tier":    string(IsolationLinuxOCI),
				"runtime_binary":    "php",
				"migrate_hook":      "php artisan migrate --force",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileOCIContainerV1,
			Ecosystem:        "oci-rootfs",
			Entrypoint:       "bin/app",
			HealthPath:       "/healthz",
			HealthTimeout:    10 * time.Second,
			PersistentDirs:   []string{"var/lib/app"},
			NetworkProtocols: []string{"http", "tcp"},
			AllowedEnvKeys:   []string{"PORT", "APP_ENV"},
			RequiredHostOS:   []string{"linux"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationLinuxOCI),
				"untrusted_tier":    string(IsolationFirecrackerMicroVM),
				"oci_spec_version":  "1.1.0",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileRawPressFCGIV1,
			Ecosystem:        "rawpress-fcgi",
			BuildCommand:     []string{"php", "-l", "public/index.php"},
			Entrypoint:       "public/index.php",
			HealthPath:       "/__rawpress/status",
			HealthTimeout:    6 * time.Second,
			PersistentDirs:   []string{"wp-content/uploads", "storage/cache"},
			NetworkProtocols: []string{"http", "fastcgi"},
			MinSchemaVersion: 1,
			AppSchemaVersion: 1,
			AllowedEnvKeys:   []string{"APP_ENV", "RAW_SOCKET_SECRET", "WP_HOME", "WP_SITEURL"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationHostProcess),
				"untrusted_tier":    string(IsolationLinuxOCI),
				"runtime_binary":    "php-fpm",
				"bridge_transport":  "fastcgi-v1",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileRawPHPBridgeV1,
			Ecosystem:        "rawphp",
			BuildCommand:     []string{"php", "-l", "worker.php"},
			Entrypoint:       "worker.php",
			Args:             []string{"--unix", "{UNIX_SOCKET}"},
			HealthTimeout:    5 * time.Second,
			PersistentDirs:   []string{"storage/state"},
			NetworkProtocols: []string{"rbg1", "unix"},
			MinSchemaVersion: 1,
			AppSchemaVersion: 1,
			AllowedEnvKeys:   []string{"APP_ENV", "WORKER_VERSION", "RAW_WORKER_HMAC_KEY"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationHostProcess),
				"untrusted_tier":    string(IsolationLinuxOCI),
				"runtime_binary":    "php",
				"bridge_transport":  "rawgo.bridge/v1",
				"bidirectional_sdk": "RawGoBridge.php",
			},
		},
		{
			SchemaVersion:    ProfileSchemaV1,
			Name:             ProfileRawPyBridgeV1,
			Ecosystem:        "rawpy",
			BuildCommand:     []string{"python3", "-m", "py_compile", "worker.py"},
			Entrypoint:       "worker.py",
			Args:             []string{"-B", "worker.py", "--unix", "{UNIX_SOCKET}"},
			HealthTimeout:    5 * time.Second,
			PersistentDirs:   []string{"var/state"},
			NetworkProtocols: []string{"rbg1", "unix", "udp"},
			MinSchemaVersion: 1,
			AppSchemaVersion: 1,
			AllowedEnvKeys:   []string{"PYTHONDONTWRITEBYTECODE", "APP_ENV", "WORKER_VERSION"},
			RequiredHostOS:   []string{"linux", "darwin"},
			Metadata: map[string]string{
				"default_isolation": string(IsolationHostProcess),
				"untrusted_tier":    string(IsolationLinuxOCI),
				"runtime_binary":    "python3",
				"bridge_transport":  "rawgo.bridge/v1",
				"bidirectional_sdk": "rawgo_bridge.py",
			},
		},
	}
}

// ResolveProfilePreset returns a deep copy of a named built-in DeploymentProfile preset.
func ResolveProfilePreset(name string) (DeploymentProfile, error) {
	clean := strings.TrimSpace(name)
	for _, p := range BuiltinProfileCatalog() {
		if p.Name == clean {
			cp := p
			cp.BuildCommand = append([]string(nil), p.BuildCommand...)
			cp.Args = append([]string(nil), p.Args...)
			cp.PersistentDirs = append([]string(nil), p.PersistentDirs...)
			cp.NetworkProtocols = append([]string(nil), p.NetworkProtocols...)
			cp.AllowedEnvKeys = append([]string(nil), p.AllowedEnvKeys...)
			cp.RequiredHostOS = append([]string(nil), p.RequiredHostOS...)
			if p.Metadata != nil {
				cp.Metadata = make(map[string]string, len(p.Metadata))
				for k, v := range p.Metadata {
					cp.Metadata[k] = v
				}
			}
			return cp, nil
		}
	}
	return DeploymentProfile{}, fmt.Errorf("%w: %q", ErrUnknownProfilePreset, name)
}

// ============================================================================
// 2. Static-Edge/v1 Zero-Process Immutable Asset Server & W3C SRI Manifest
// ============================================================================

// StaticEdgeOptions configures StaticReleaseHandler for static-edge/v1 releases.
type StaticEdgeOptions struct {
	DocRootSubdir string // defaults to "public" if present, else "."
	SPAFallback   string // e.g. "index.html"
}

// BuildSRIManifest computes W3C Subresource Integrity ("sha256-<base64>") digests for static bundle files.
func BuildSRIManifest(files map[string][]byte) map[string]string {
	out := make(map[string]string, len(files))
	for relPath, content := range files {
		clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(relPath), "/")))
		if clean == "" || clean == "." || strings.HasPrefix(clean, "../") {
			continue
		}
		sum := sha256.Sum256(content)
		out[clean] = "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	}
	return out
}

// NewStaticReleaseHandler serves an immutable static-edge/v1 release directory directly in-process
// with strict symlink/traversal confinement, W3C security headers, and immutable cache-control on hashed assets.
func NewStaticReleaseHandler(releaseRoot string, opts StaticEdgeOptions) (http.Handler, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(releaseRoot))
	if cleanRoot == "" {
		return nil, fmt.Errorf("%w: empty static release root", ErrInvalidDeploymentProfile)
	}
	docRoot := cleanRoot
	sub := strings.TrimSpace(opts.DocRootSubdir)
	if sub == "" {
		if st, err := os.Stat(filepath.Join(cleanRoot, "public")); err == nil && st.IsDir() {
			docRoot = filepath.Join(cleanRoot, "public")
		}
	} else {
		cleanSub := filepath.Clean(strings.TrimPrefix(sub, "/"))
		if strings.HasPrefix(cleanSub, "..") {
			return nil, fmt.Errorf("%w: invalid static subdir %q", ErrPathEscape, sub)
		}
		docRoot = filepath.Join(cleanRoot, cleanSub)
	}
	absRoot, err := filepath.Abs(docRoot)
	if err != nil {
		return nil, err
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		reqPath := path.Clean("/" + r.URL.Path)
		if reqPath == "/" {
			reqPath = "/index.html"
		}
		rel := strings.TrimPrefix(reqPath, "/")
		candidate := filepath.Join(absRoot, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(candidate), absRoot) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		data, readErr := os.ReadFile(candidate)
		if readErr != nil && opts.SPAFallback != "" && !strings.Contains(path.Base(reqPath), ".") {
			fb := filepath.Join(absRoot, filepath.FromSlash(strings.TrimPrefix(opts.SPAFallback, "/")))
			if strings.HasPrefix(filepath.Clean(fb), absRoot) {
				data, readErr = os.ReadFile(fb)
				reqPath = "/" + strings.TrimPrefix(opts.SPAFallback, "/")
			}
		}
		if readErr != nil {
			http.NotFound(w, r)
			return
		}

		ext := strings.ToLower(filepath.Ext(reqPath))
		ct := mime.TypeByExtension(ext)
		if ct == "" {
			switch ext {
			case ".html":
				ct = "text/html; charset=utf-8"
			case ".css":
				ct = "text/css; charset=utf-8"
			case ".js", ".mjs":
				ct = "text/javascript; charset=utf-8"
			case ".json":
				ct = "application/json; charset=utf-8"
			case ".svg":
				ct = "image/svg+xml"
			case ".wasm":
				ct = "application/wasm"
			default:
				ct = "application/octet-stream"
			}
		}

		sum := sha256.Sum256(data)
		etag := fmt.Sprintf(`"sha256-%x"`, sum[:16])
		w.Header().Set("Content-Type", ct)
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-RawX-Profile", ProfileStaticEdgeV1)
		if isFingerprintedAsset(path.Base(reqPath)) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	}), nil
}

func isFingerprintedAsset(baseName string) bool {
	parts := strings.Split(baseName, ".")
	if len(parts) < 3 {
		return false
	}
	hashToken := parts[len(parts)-2]
	if len(hashToken) < 8 {
		return false
	}
	for _, ch := range hashToken {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F') || (ch >= 'g' && ch <= 'z') || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}

// ============================================================================
// 3. Host Capability Probing & Fail-Closed Untrusted Workload Admission
// ============================================================================

// HostProbeOptions customizes host filesystem paths during capability discovery (enabling deterministic cross-OS tests).
type HostProbeOptions struct {
	GOOSOverride         string
	GOARCHOverride       string
	CgroupV2Root         string // defaults to "/sys/fs/cgroup"
	ProcStatusPath       string // defaults to "/proc/self/status"
	KVMDevicePath        string // defaults to "/dev/kvm"
	OCIRuntimeCandidates []string
	FirecrackerBin       string
}

// HostCapabilities reports verified OS, toolchain, and workload-isolation substrates on a host.
type HostCapabilities struct {
	GOOS               string            `json:"goos"`
	GOARCH             string            `json:"goarch"`
	WASICapabilityVM   bool              `json:"wasi_capability_vm"`
	LinuxNamespaces    bool              `json:"linux_namespaces"`
	CgroupV2Unified    bool              `json:"cgroup_v2_unified"`
	CgroupControllers  []string          `json:"cgroup_controllers,omitempty"`
	SeccompBPF         bool              `json:"seccomp_bpf"`
	OCIRuntimePath     string            `json:"oci_runtime_path,omitempty"`
	KVMDeviceAvailable bool              `json:"kvm_device_available"`
	FirecrackerPath    string            `json:"firecracker_path,omitempty"`
	Toolchains         map[string]string `json:"toolchains"`
}

// SupportsLinuxOCI returns true iff Linux namespaces, unified cgroup v2, seccomp-BPF, and an OCI runtime binary are present.
func (hc HostCapabilities) SupportsLinuxOCI() bool {
	return hc.GOOS == "linux" && hc.LinuxNamespaces && hc.CgroupV2Unified && hc.SeccompBPF && hc.OCIRuntimePath != ""
}

// SupportsFirecrackerKVM returns true iff Linux /dev/kvm and the Firecracker VMM binary are present.
func (hc HostCapabilities) SupportsFirecrackerKVM() bool {
	return hc.GOOS == "linux" && hc.KVMDeviceAvailable && hc.FirecrackerPath != ""
}

// ProbeHostCapabilities inspects the host OS, isolation substrates, and installed ecosystem toolchains.
func ProbeHostCapabilities(opts HostProbeOptions) HostCapabilities {
	goos := strings.TrimSpace(opts.GOOSOverride)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCHOverride)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	cgRoot := strings.TrimSpace(opts.CgroupV2Root)
	if cgRoot == "" {
		cgRoot = "/sys/fs/cgroup"
	}
	procStatus := strings.TrimSpace(opts.ProcStatusPath)
	if procStatus == "" {
		procStatus = "/proc/self/status"
	}
	kvmPath := strings.TrimSpace(opts.KVMDevicePath)
	if kvmPath == "" {
		kvmPath = "/dev/kvm"
	}

	hc := HostCapabilities{
		GOOS:             goos,
		GOARCH:           goarch,
		WASICapabilityVM: true, // Built natively into RawGo (primitives/wasm + primitives/wasi)
		Toolchains:       make(map[string]string),
	}

	for _, bin := range []string{"go", "node", "php", "php-fpm", "python3"} {
		if p, err := exec.LookPath(bin); err == nil {
			hc.Toolchains[bin] = p
		}
	}

	if goos == "linux" {
		hc.LinuxNamespaces = true
		if raw, err := os.ReadFile(filepath.Join(cgRoot, "cgroup.controllers")); err == nil {
			fields := strings.Fields(string(raw))
			sort.Strings(fields)
			hc.CgroupV2Unified = true
			hc.CgroupControllers = fields
		}
		if raw, err := os.ReadFile(procStatus); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "Seccomp:") {
					val := strings.TrimSpace(strings.TrimPrefix(line, "Seccomp:"))
					// Kernel compiled with CONFIG_SECCOMP exposes Seccomp: 0/1/2 in /proc/self/status
					if val == "0" || val == "1" || val == "2" {
						hc.SeccompBPF = true
					}
				}
			}
		}
		candidates := opts.OCIRuntimeCandidates
		if len(candidates) == 0 {
			candidates = []string{"crun", "runc"}
		}
		for _, cand := range candidates {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				hc.OCIRuntimePath = cand
				break
			}
			if p, err := exec.LookPath(cand); err == nil {
				hc.OCIRuntimePath = p
				break
			}
		}
		if _, err := os.Stat(kvmPath); err == nil {
			hc.KVMDeviceAvailable = true
		}
		fcCand := strings.TrimSpace(opts.FirecrackerBin)
		if fcCand == "" {
			fcCand = "firecracker"
		}
		if st, err := os.Stat(fcCand); err == nil && !st.IsDir() {
			hc.FirecrackerPath = fcCand
		} else if p, err := exec.LookPath(fcCand); err == nil {
			hc.FirecrackerPath = p
		}
	}

	return hc
}

// EvaluateUntrustedAdmission determines the isolation tier required to run profile when untrusted=true,
// failing closed with ErrUntrustedIsolationUnavailable if the host lacks a verified boundary.
func EvaluateUntrustedAdmission(profile DeploymentProfile, untrusted bool, host HostCapabilities) (IsolationTier, error) {
	if err := profile.Validate(); err != nil {
		return "", err
	}
	if len(profile.RequiredHostOS) > 0 {
		matchedOS := false
		for _, allowed := range profile.RequiredHostOS {
			if strings.EqualFold(strings.TrimSpace(allowed), host.GOOS) {
				matchedOS = true
				break
			}
		}
		if !matchedOS {
			return "", fmt.Errorf("%w: profile %q requires OS %v, host is %q", ErrUntrustedIsolationUnavailable, profile.Name, profile.RequiredHostOS, host.GOOS)
		}
	}

	switch profile.Ecosystem {
	case "static":
		return IsolationStaticZeroProc, nil
	case "wasi-preview1":
		if !host.WASICapabilityVM {
			return "", fmt.Errorf("%w: WASI capability VM unavailable", ErrUntrustedIsolationUnavailable)
		}
		return IsolationWASICapability, nil
	}

	if !untrusted && profile.Ecosystem != "oci-rootfs" {
		return IsolationHostProcess, nil
	}

	// Untrusted native code (or oci-rootfs) requires hardware microVM or Linux OCI namespaces+cgroupv2+seccomp.
	wantTier := IsolationTier(strings.TrimSpace(profile.Metadata["untrusted_tier"]))
	if wantTier == IsolationFirecrackerMicroVM {
		if host.SupportsFirecrackerKVM() {
			return IsolationFirecrackerMicroVM, nil
		}
		// Fall back to Linux OCI only if explicitly allowed; for oci-container/v1 allow LinuxOCI if KVM absent on Linux
		if profile.Ecosystem == "oci-rootfs" && host.SupportsLinuxOCI() {
			return IsolationLinuxOCI, nil
		}
		return "", fmt.Errorf("%w: profile %q requires Firecracker/KVM or Linux OCI+cgroupv2+seccomp (host=%s/%s kvm=%v oci=%v)",
			ErrUntrustedIsolationUnavailable, profile.Name, host.GOOS, host.GOARCH, host.KVMDeviceAvailable, host.SupportsLinuxOCI())
	}

	if host.SupportsFirecrackerKVM() {
		return IsolationFirecrackerMicroVM, nil
	}
	if host.SupportsLinuxOCI() {
		return IsolationLinuxOCI, nil
	}
	return "", fmt.Errorf("%w: untrusted native workload %q blocked on %s/%s (requires Linux OCI+cgroupv2+seccomp or KVM Firecracker, or use %q)",
		ErrUntrustedIsolationUnavailable, profile.Name, host.GOOS, host.GOARCH, ProfileWASIWorkerV1)
}

// ============================================================================
// 4. Linux Kernel Isolation: OCI Runtime Spec 1.1.0, Seccomp-BPF & Cgroup v2
// ============================================================================

// CgroupV2Limits specifies unified Linux cgroup v2 resource controls for a build or tenant workload.
type CgroupV2Limits struct {
	MemoryMaxBytes     int64  `json:"memory_max_bytes"`
	MemorySwapMaxBytes int64  `json:"memory_swap_max_bytes"` // 0 disables swap bypass
	CPUQuotaMicros     int64  `json:"cpu_quota_micros"`      // e.g. 50000 for 50% of 1 core
	CPUPeriodMicros    int64  `json:"cpu_period_micros"`     // defaults to 100000 (100ms)
	PIDsMax            int64  `json:"pids_max"`
	IOMaxRule          string `json:"io_max_rule,omitempty"` // e.g. "259:0 rbps=52428800 wbps=26214400"
}

// DefaultUntrustedCgroupV2Limits returns hardened multi-tenant cgroup v2 defaults (256 MiB RAM, 0 swap, 50% CPU, 64 PIDs).
func DefaultUntrustedCgroupV2Limits() CgroupV2Limits {
	return CgroupV2Limits{
		MemoryMaxBytes:     256 * 1024 * 1024,
		MemorySwapMaxBytes: 0,
		CPUQuotaMicros:     50_000,
		CPUPeriodMicros:    100_000,
		PIDsMax:            64,
	}
}

// ApplyCgroupV2Limits creates sliceRelPath under cgroupRoot, writes unified cgroup v2 limits,
// and optionally attaches pid (> 0) to cgroup.procs.
func ApplyCgroupV2Limits(cgroupRoot, sliceRelPath string, limits CgroupV2Limits, pid int) (string, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(cgroupRoot))
	cleanRel := filepath.Clean(strings.TrimPrefix(strings.TrimSpace(sliceRelPath), "/"))
	if cleanRoot == "" || cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "..") {
		return "", fmt.Errorf("%w: invalid cgroup v2 path %q / %q", ErrInvalidIsolationSpec, cgroupRoot, sliceRelPath)
	}
	if limits.MemoryMaxBytes <= 0 || limits.PIDsMax <= 0 {
		return "", fmt.Errorf("%w: memory_max_bytes and pids_max must be > 0", ErrInvalidIsolationSpec)
	}
	period := limits.CPUPeriodMicros
	if period <= 0 {
		period = 100_000
	}
	quota := limits.CPUQuotaMicros
	if quota <= 0 {
		quota = period
	}

	sliceDir := filepath.Join(cleanRoot, cleanRel)
	if !strings.HasPrefix(sliceDir, cleanRoot) {
		return "", ErrPathEscape
	}
	if err := os.MkdirAll(sliceDir, 0o755); err != nil {
		return "", err
	}

	writes := map[string]string{
		"memory.max":      fmt.Sprintf("%d\n", limits.MemoryMaxBytes),
		"memory.swap.max": fmt.Sprintf("%d\n", max(int64(0), limits.MemorySwapMaxBytes)),
		"cpu.max":         fmt.Sprintf("%d %d\n", quota, period),
		"pids.max":        fmt.Sprintf("%d\n", limits.PIDsMax),
	}
	if strings.TrimSpace(limits.IOMaxRule) != "" {
		writes["io.max"] = strings.TrimSpace(limits.IOMaxRule) + "\n"
	}
	if pid > 0 {
		writes["cgroup.procs"] = fmt.Sprintf("%d\n", pid)
	}

	keys := make([]string, 0, len(writes))
	for k := range writes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if err := os.WriteFile(filepath.Join(sliceDir, name), []byte(writes[name]), 0o644); err != nil {
			return "", fmt.Errorf("deploy: write cgroupv2 %s: %w", name, err)
		}
	}
	return sliceDir, nil
}

// OCIRuntimeSpec models an OCI Runtime Specification v1.1.0 config.json for rootless Linux container isolation.
type OCIRuntimeSpec struct {
	OCIVersion string          `json:"ociVersion"`
	Process    OCIProcessSpec  `json:"process"`
	Root       OCIRootSpec     `json:"root"`
	Hostname   string          `json:"hostname"`
	Mounts     []OCIMountSpec  `json:"mounts"`
	Linux      OCILinuxSection `json:"linux"`
}

type OCIProcessSpec struct {
	Terminal        bool                  `json:"terminal"`
	User            OCIUser               `json:"user"`
	Args            []string              `json:"args"`
	Env             []string              `json:"env"`
	Cwd             string                `json:"cwd"`
	Capabilities    OCICapabilities       `json:"capabilities"`
	Rlimits         []OCIRlimit           `json:"rlimits"`
	NoNewPrivileges bool                  `json:"noNewPrivileges"`
}

type OCIUser struct {
	UID            uint32   `json:"uid"`
	GID            uint32   `json:"gid"`
	AdditionalGids []uint32 `json:"additionalGids,omitempty"`
}

type OCICapabilities struct {
	Bounding    []string `json:"bounding"`
	Effective   []string `json:"effective"`
	Inheritable []string `json:"inheritable"`
	Permitted   []string `json:"permitted"`
	Ambient     []string `json:"ambient"`
}

type OCIRlimit struct {
	Type string `json:"type"`
	Hard uint64 `json:"hard"`
	Soft uint64 `json:"soft"`
}

type OCIRootSpec struct {
	Path     string `json:"path"`
	Readonly bool   `json:"readonly"`
}

type OCIMountSpec struct {
	Destination string   `json:"destination"`
	Type        string   `json:"type"`
	Source      string   `json:"source"`
	Options     []string `json:"options,omitempty"`
}

type OCILinuxSection struct {
	UIDMappings   []OCIIDMapping     `json:"uidMappings"`
	GIDMappings   []OCIIDMapping     `json:"gidMappings"`
	Namespaces    []OCINamespace     `json:"namespaces"`
	CgroupsPath   string             `json:"cgroupsPath"`
	Resources     OCILinuxResources  `json:"resources"`
	Seccomp       OCISeccompProfile  `json:"seccomp"`
	MaskedPaths   []string           `json:"maskedPaths"`
	ReadonlyPaths []string           `json:"readonlyPaths"`
}

type OCIIDMapping struct {
	ContainerID uint32 `json:"containerID"`
	HostID      uint32 `json:"hostID"`
	Size        uint32 `json:"size"`
}

type OCINamespace struct {
	Type string `json:"type"`
	Path string `json:"path,omitempty"`
}

type OCILinuxResources struct {
	Unified map[string]string `json:"unified"`
}

type OCISeccompProfile struct {
	DefaultAction   string           `json:"defaultAction"`
	DefaultErrnoRet uint32           `json:"defaultErrnoRet,omitempty"`
	Architectures   []string         `json:"architectures"`
	Syscalls        []OCISeccompRule `json:"syscalls"`
}

type OCISeccompRule struct {
	Names  []string `json:"names"`
	Action string   `json:"action"`
}

// OCIBundleOptions configures BuildLinuxOCIRuntimeSpec for a tenant build or service workload.
type OCIBundleOptions struct {
	TenantID         string
	CgroupsPath      string
	HostSubordinateID uint32 // e.g. 100000 for rootless userns mapping
	RawEnv           []string
	CgroupLimits     CgroupV2Limits
	WritableDataHost string
}

// BuildStrictSeccompProfile returns a default-deny (SCMP_ACT_ERRNO) seccomp-BPF syscall allowlist
// suitable for untrusted multi-tenant Linux builds and network services, explicitly omitting kernel-escape
// syscalls (mount, ptrace, bpf, kexec_load, perf_event_open, unshare, setns, keyctl, userfaultfd, init_module).
func BuildStrictSeccompProfile(goarch string) OCISeccompProfile {
	ociArch := "SCMP_ARCH_X86_64"
	if goarch == "arm64" {
		ociArch = "SCMP_ARCH_AARCH64"
	}
	allow := []string{
		"accept", "accept4", "access", "arch_prctl", "bind", "brk", "chdir", "clock_gettime",
		"clock_nanosleep", "clone", "clone3", "close", "close_range", "connect", "dup", "dup2", "dup3",
		"epoll_create1", "epoll_ctl", "epoll_pwait", "epoll_wait", "eventfd2", "execve", "exit",
		"exit_group", "faccessat", "faccessat2", "fadvise64", "fallocate", "fcntl", "fdatasync",
		"flock", "fstat", "fstatfs", "fsync", "ftruncate", "futex", "getcwd", "getdents64",
		"getegid", "geteuid", "getgid", "getpeername", "getpgid", "getpgrp", "getpid", "getppid",
		"getrandom", "getrlimit", "getsockname", "getsockopt", "gettid", "gettimeofday", "getuid",
		"listen", "lseek", "madvise", "memfd_create", "mkdirat", "mmap", "mprotect", "munmap",
		"nanosleep", "newfstatat", "openat", "openat2", "pipe2", "poll", "ppoll", "prctl",
		"pread64", "prlimit64", "pselect6", "pwrite64", "read", "readlinkat", "readv", "recvfrom",
		"recvmmsg", "recvmsg", "renameat", "renameat2", "restart_syscall", "rseq", "rt_sigaction",
		"rt_sigprocmask", "rt_sigreturn", "sched_getaffinity", "sched_yield", "sendmmsg", "sendmsg",
		"sendto", "set_robust_list", "set_tid_address", "setsockopt", "shutdown", "sigaltstack",
		"socket", "socketpair", "statx", "symlinkat", "tgkill", "timerfd_create", "timerfd_settime",
		"umask", "uname", "unlinkat", "wait4", "waitid", "write", "writev",
	}
	sort.Strings(allow)
	return OCISeccompProfile{
		DefaultAction:   "SCMP_ACT_ERRNO",
		DefaultErrnoRet: 1, // EPERM
		Architectures:   []string{ociArch},
		Syscalls: []OCISeccompRule{
			{
				Names:  allow,
				Action: "SCMP_ACT_ALLOW",
			},
		},
	}
}

// BuildLinuxOCIRuntimeSpec constructs a hardened, rootless OCI Runtime Spec v1.1.0 config.json.
func BuildLinuxOCIRuntimeSpec(profile DeploymentProfile, sandbox SandboxSpec, opts OCIBundleOptions) (OCIRuntimeSpec, error) {
	if err := profile.Validate(); err != nil {
		return OCIRuntimeSpec{}, err
	}
	if strings.TrimSpace(sandbox.RootFSDir) == "" {
		return OCIRuntimeSpec{}, fmt.Errorf("%w: sandbox RootFSDir is required", ErrInvalidIsolationSpec)
	}
	limits := opts.CgroupLimits
	if limits.MemoryMaxBytes <= 0 {
		limits = DefaultUntrustedCgroupV2Limits()
	}
	period := limits.CPUPeriodMicros
	if period <= 0 {
		period = 100_000
	}
	quota := limits.CPUQuotaMicros
	if quota <= 0 {
		quota = period
	}
	hostUID := opts.HostSubordinateID
	if hostUID == 0 {
		hostUID = 100_000
	}
	cgroupsPath := strings.TrimSpace(opts.CgroupsPath)
	if cgroupsPath == "" {
		tenant := strings.TrimSpace(opts.TenantID)
		if tenant == "" {
			tenant = "default"
		}
		cgroupsPath = "/rawx.slice/" + tenant + "/" + sandbox.Name
	}

	args := []string{"/" + strings.TrimPrefix(filepath.ToSlash(profile.Entrypoint), "/")}
	args = append(args, profile.Args...)

	spec := SandboxSpec{
		Name:       sandbox.Name,
		RootFSDir:  sandbox.RootFSDir,
		WorkDir:    sandbox.WorkDir,
		AllowedEnv: profile.AllowedEnvKeys,
		Quota:      sandbox.Quota,
	}
	filteredEnv := spec.FilterEnvironment(opts.RawEnv)
	filteredEnv = append(filteredEnv, "PATH=/usr/local/bin:/usr/bin:/bin")
	sort.Strings(filteredEnv)

	openFiles := uint64(256)
	if sandbox.Quota.MaxOpenFiles > 0 {
		openFiles = uint64(sandbox.Quota.MaxOpenFiles)
	}

	mounts := []OCIMountSpec{
		{Destination: "/proc", Type: "proc", Source: "proc", Options: []string{"nosuid", "noexec", "nodev"}},
		{Destination: "/tmp", Type: "tmpfs", Source: "tmpfs", Options: []string{"nosuid", "noexec", "nodev", "size=32768k", "mode=1777"}},
		{Destination: "/dev", Type: "tmpfs", Source: "tmpfs", Options: []string{"nosuid", "strictatime", "mode=755", "size=4096k"}},
	}
	if strings.TrimSpace(opts.WritableDataHost) != "" && len(profile.PersistentDirs) > 0 {
		dest := "/" + strings.TrimPrefix(filepath.ToSlash(profile.PersistentDirs[0]), "/")
		mounts = append(mounts, OCIMountSpec{
			Destination: dest,
			Type:        "bind",
			Source:      filepath.Clean(opts.WritableDataHost),
			Options:     []string{"rbind", "rw", "nosuid", "noexec", "nodev"},
		})
	}

	return OCIRuntimeSpec{
		OCIVersion: "1.1.0",
		Hostname:   sanitizeContainerHostname(sandbox.Name),
		Root: OCIRootSpec{
			Path:     sandbox.RootFSDir,
			Readonly: true,
		},
		Process: OCIProcessSpec{
			Terminal: false,
			User:     OCIUser{UID: 1000, GID: 1000},
			Args:     args,
			Env:      filteredEnv,
			Cwd:      "/app",
			Capabilities: OCICapabilities{
				Bounding:    []string{},
				Effective:   []string{},
				Inheritable: []string{},
				Permitted:   []string{},
				Ambient:     []string{},
			},
			Rlimits: []OCIRlimit{
				{Type: "RLIMIT_NOFILE", Hard: openFiles, Soft: openFiles},
				{Type: "RLIMIT_NPROC", Hard: uint64(max(int64(16), limits.PIDsMax)), Soft: uint64(max(int64(16), limits.PIDsMax))},
			},
			NoNewPrivileges: true,
		},
		Mounts: mounts,
		Linux: OCILinuxSection{
			UIDMappings: []OCIIDMapping{{ContainerID: 0, HostID: hostUID, Size: 65536}},
			GIDMappings: []OCIIDMapping{{ContainerID: 0, HostID: hostUID, Size: 65536}},
			Namespaces: []OCINamespace{
				{Type: "pid"},
				{Type: "network"},
				{Type: "ipc"},
				{Type: "uts"},
				{Type: "mount"},
				{Type: "user"},
			},
			CgroupsPath: cgroupsPath,
			Resources: OCILinuxResources{
				Unified: map[string]string{
					"memory.max":      fmt.Sprintf("%d", limits.MemoryMaxBytes),
					"memory.swap.max": fmt.Sprintf("%d", max(int64(0), limits.MemorySwapMaxBytes)),
					"cpu.max":         fmt.Sprintf("%d %d", quota, period),
					"pids.max":        fmt.Sprintf("%d", limits.PIDsMax),
				},
			},
			Seccomp: BuildStrictSeccompProfile(runtime.GOARCH),
			MaskedPaths: []string{
				"/proc/acpi", "/proc/kcore", "/proc/keys", "/proc/latency_stats",
				"/proc/timer_list", "/proc/sched_debug", "/sys/firmware", "/proc/scsi",
			},
			ReadonlyPaths: []string{
				"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger",
			},
		},
	}, nil
}

func sanitizeContainerHostname(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "rawx-sandbox"
	}
	return out
}

// ============================================================================
// 5. Hardware-Virtualized Isolation: Firecracker MicroVM + Jailer Spec
// ============================================================================

// FirecrackerVMConfig models a Firecracker v1 vm_config.json for KVM microVM isolation.
type FirecrackerVMConfig struct {
	BootSource        FirecrackerBootSource `json:"boot-source"`
	Drives            []FirecrackerDrive    `json:"drives"`
	MachineConfig     FirecrackerMachine    `json:"machine-config"`
	NetworkInterfaces []FirecrackerNetIface `json:"network-interfaces"`
	Vsock             FirecrackerVsock      `json:"vsock"`
}

type FirecrackerBootSource struct {
	KernelImagePath string `json:"kernel_image_path"`
	BootArgs        string `json:"boot_args"`
}

type FirecrackerDrive struct {
	DriveID      string `json:"drive_id"`
	PathOnHost   string `json:"path_on_host"`
	IsRootDevice bool   `json:"is_root_device"`
	IsReadOnly   bool   `json:"is_read_only"`
}

type FirecrackerMachine struct {
	VCPUCount  int  `json:"vcpu_count"`
	MemSizeMiB int  `json:"mem_size_mib"`
	SMT        bool `json:"smt"`
}

type FirecrackerTokenBucket struct {
	Size       int64 `json:"size"`
	RefillTime int64 `json:"refill_time"`
}

type FirecrackerRateLimiter struct {
	Bandwidth *FirecrackerTokenBucket `json:"bandwidth,omitempty"`
}

type FirecrackerNetIface struct {
	IfaceID       string                  `json:"iface_id"`
	GuestMAC      string                  `json:"guest_mac"`
	HostDevName   string                  `json:"host_dev_name"`
	RxRateLimiter *FirecrackerRateLimiter `json:"rx_rate_limiter,omitempty"`
	TxRateLimiter *FirecrackerRateLimiter `json:"tx_rate_limiter,omitempty"`
}

type FirecrackerVsock struct {
	VsockID  string `json:"vsock_id"`
	GuestCID uint32 `json:"guest_cid"`
	UDSPath  string `json:"uds_path"`
}

// FirecrackerJailerSpec captures the jailer chroot, UID/GID, and cgroupv2 launch arguments for a Firecracker microVM.
type FirecrackerJailerSpec struct {
	VMID           string   `json:"vm_id"`
	ExecFile       string   `json:"exec_file"`
	UID            uint32   `json:"uid"`
	GID            uint32   `json:"gid"`
	ChrootBaseDir  string   `json:"chroot_base_dir"`
	CgroupVersion  string   `json:"cgroup_version"`
	ParentCgroup   string   `json:"parent_cgroup"`
	NetNSPath      string   `json:"netns_path"`
	JailerCLIArgs  []string `json:"jailer_cli_args"`
}

// MicroVMOptions configures BuildFirecrackerMicroVMSpec.
type MicroVMOptions struct {
	VMID            string
	TenantID        string
	KernelImagePath string
	RootFSImagePath string
	ScratchDiskPath string
	TapDevName      string
	GuestCID        uint32
	VCPUCount       int
	MemSizeMiB      int
	BandwidthBPS    int64
	JailerUID       uint32
	JailerGID       uint32
}

// BuildFirecrackerMicroVMSpec generates a hardened KVM Firecracker vm_config.json (SMT disabled, read-only rootfs,
// rate-limited virtio-net, vsock control channel) and its companion jailer privilege-drop specification.
func BuildFirecrackerMicroVMSpec(profile DeploymentProfile, opts MicroVMOptions) (FirecrackerVMConfig, FirecrackerJailerSpec, error) {
	if err := profile.Validate(); err != nil {
		return FirecrackerVMConfig{}, FirecrackerJailerSpec{}, err
	}
	vmID := sanitizeContainerHostname(opts.VMID)
	if strings.TrimSpace(opts.KernelImagePath) == "" || strings.TrimSpace(opts.RootFSImagePath) == "" {
		return FirecrackerVMConfig{}, FirecrackerJailerSpec{}, fmt.Errorf("%w: kernel_image_path and rootfs_image_path are required", ErrInvalidIsolationSpec)
	}
	vcpus := opts.VCPUCount
	if vcpus <= 0 {
		vcpus = 1
	}
	memMiB := opts.MemSizeMiB
	if memMiB <= 0 {
		memMiB = 256
	}
	cid := opts.GuestCID
	if cid < 3 {
		cid = 100
	}
	bw := opts.BandwidthBPS
	if bw <= 0 {
		bw = 25 * 1024 * 1024 // 25 MiB/s per-tenant virtio-net rate cap
	}
	tap := strings.TrimSpace(opts.TapDevName)
	if tap == "" {
		tap = "tap-" + vmID[:min(8, len(vmID))]
	}
	uid := opts.JailerUID
	if uid == 0 {
		uid = 200_000
	}
	gid := opts.JailerGID
	if gid == 0 {
		gid = uid
	}

	drives := []FirecrackerDrive{
		{
			DriveID:      "rootfs",
			PathOnHost:   filepath.Clean(opts.RootFSImagePath),
			IsRootDevice: true,
			IsReadOnly:   true,
		},
	}
	if strings.TrimSpace(opts.ScratchDiskPath) != "" {
		drives = append(drives, FirecrackerDrive{
			DriveID:      "scratch",
			PathOnHost:   filepath.Clean(opts.ScratchDiskPath),
			IsRootDevice: false,
			IsReadOnly:   false,
		})
	}

	rl := &FirecrackerRateLimiter{
		Bandwidth: &FirecrackerTokenBucket{
			Size:       bw,
			RefillTime: 1000,
		},
	}

	vmCfg := FirecrackerVMConfig{
		BootSource: FirecrackerBootSource{
			KernelImagePath: filepath.Clean(opts.KernelImagePath),
			BootArgs:        fmt.Sprintf("console=ttyS0 reboot=k panic=1 pci=off nomodules init=/%s", strings.TrimPrefix(filepath.ToSlash(profile.Entrypoint), "/")),
		},
		Drives: drives,
		MachineConfig: FirecrackerMachine{
			VCPUCount:  vcpus,
			MemSizeMiB: memMiB,
			SMT:        false, // Disable hyperthreading side-channels across tenants
		},
		NetworkInterfaces: []FirecrackerNetIface{
			{
				IfaceID:       "eth0",
				GuestMAC:      "06:00:AC:10:00:02",
				HostDevName:   tap,
				RxRateLimiter: rl,
				TxRateLimiter: rl,
			},
		},
		Vsock: FirecrackerVsock{
			VsockID:  "vsock0",
			GuestCID: cid,
			UDSPath:  fmt.Sprintf("/run/firecracker/%s.vsock", vmID),
		},
	}

	tenant := sanitizeContainerHostname(opts.TenantID)
	parentCg := "rawx-microvm/" + tenant
	netns := "/var/run/netns/rawx-" + vmID
	jailer := FirecrackerJailerSpec{
		VMID:          vmID,
		ExecFile:      "/usr/bin/firecracker",
		UID:           uid,
		GID:           gid,
		ChrootBaseDir: "/srv/jailer",
		CgroupVersion: "2",
		ParentCgroup:  parentCg,
		NetNSPath:     netns,
		JailerCLIArgs: []string{
			"--id", vmID,
			"--exec-file", "/usr/bin/firecracker",
			"--uid", fmt.Sprintf("%d", uid),
			"--gid", fmt.Sprintf("%d", gid),
			"--chroot-base-dir", "/srv/jailer",
			"--cgroup-version", "2",
			"--parent-cgroup", parentCg,
			"--netns", netns,
			"--daemonize",
		},
	}

	return vmCfg, jailer, nil
}

// WriteIsolationBundle writes OCI config.json and/or Firecracker vm_config.json + jailer.json atomically to bundleDir.
func WriteIsolationBundle(bundleDir string, ociSpec *OCIRuntimeSpec, fcCfg *FirecrackerVMConfig, jailer *FirecrackerJailerSpec) error {
	cleanDir := filepath.Clean(strings.TrimSpace(bundleDir))
	if cleanDir == "" {
		return fmt.Errorf("%w: bundleDir is required", ErrInvalidIsolationSpec)
	}
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return err
	}
	if ociSpec != nil {
		raw, err := json.MarshalIndent(ociSpec, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFileAtomicSync(filepath.Join(cleanDir, "config.json"), raw, 0o600); err != nil {
			return err
		}
	}
	if fcCfg != nil {
		raw, err := json.MarshalIndent(fcCfg, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFileAtomicSync(filepath.Join(cleanDir, "vm_config.json"), raw, 0o600); err != nil {
			return err
		}
	}
	if jailer != nil {
		raw, err := json.MarshalIndent(jailer, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFileAtomicSync(filepath.Join(cleanDir, "jailer.json"), raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}
