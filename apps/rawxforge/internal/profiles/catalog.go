// Package profiles defines the versioned deployment profile contracts (rawx.profile/v1 +
// rawx.profile.ext/v2), host toolchain/source discovery, and isolated artifact builders
// for all eight First Principle Lab target frameworks.
package profiles

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/deploy"
)

const (
	ProfileExtensionSchemaV2 = "rawx.profile.ext/v2"

	ProfileNexosJSV1  = "nexosjs/v1"
	ProfileRawNodeV1  = "rawnode/v1"
	ProfileRawGoV1    = "rawgo/v1"
	ProfileRawPyV1    = "rawpy/v1"
	ProfileRawPHPV1   = "rawphp/v1"
	ProfileRawPressV1 = "rawpress/v1"
	ProfileRawRustV1  = "rawrust/v1"
	ProfileRawCPPV1   = "rawcpp/v1"
)

var (
	ErrUnsupportedFramework       = errors.New("profiles: unsupported target framework")
	ErrProfileValidationFailed    = errors.New("profiles: deployment profile validation failed")
	ErrUntrustedIsolationRequired = errors.New("profiles: untrusted build/workload requires verified Linux OCI/microVM kernel isolation")
	ErrPrerequisiteUnavailable    = errors.New("profiles: required runtime toolchain or framework source unavailable on host")
	ErrUnsafeCommandFragment      = errors.New("profiles: rejected unsafe shell fragment or traversal in profile field")
)

// FrameworkContract specifies the complete lifecycle, transport, persistence, security,
// and operational contract for a supported First Principle Lab framework profile.
type FrameworkContract struct {
	ExtensionSchema       string                   `json:"extension_schema"`
	Framework             string                   `json:"framework"`
	DisplayName           string                   `json:"display_name"`
	LaunchPriority        string                   `json:"launch_priority"` // "initial_public_launch" or "supported_family"
	FrameworkVersionRange string                   `json:"framework_version_range"`
	RuntimeName           string                   `json:"runtime_name"`
	RuntimeVersionRange   string                   `json:"runtime_version_range"`
	ToolchainBinaries     []string                 `json:"toolchain_binaries"`
	SupportedTargetOS     []string                 `json:"supported_target_os"`
	SupportedTargetArch   []string                 `json:"supported_target_arch"`
	CompositionModes      []string                 `json:"composition_modes"`
	ProcessModel          string                   `json:"process_model"`
	DefaultMemoryMB       int64                    `json:"default_memory_mb"`
	DefaultMaxProcs       int                      `json:"default_max_procs"`
	DependencyPolicy      string                   `json:"dependency_policy"`
	LockfileCandidates    []string                 `json:"lockfile_candidates"`
	PublicAssetsDir       string                   `json:"public_assets_dir"`
	WorkingDirPolicy      string                   `json:"working_dir_policy"`
	StartStopSignal       string                   `json:"start_stop_signal"`
	DrainTimeout          time.Duration            `json:"drain_timeout"`
	CutoverSemantics      string                   `json:"cutover_semantics"`
	RequiredHostServices  []string                 `json:"required_host_services"`
	StorageOwnership      string                   `json:"storage_ownership"`
	MigrationHookDesc     string                   `json:"migration_hook_desc"`
	BackupEngine          string                   `json:"backup_engine"`
	LogCollectionMode     string                   `json:"log_collection_mode"`
	MetricCollectionMode  string                   `json:"metric_collection_mode"`
	CapabilityLimits      []string                 `json:"capability_limits"`
	BaseProfile           deploy.DeploymentProfile `json:"base_profile"`
}

// Catalog returns the authoritative 8-framework deployment profile catalog.
func Catalog() []FrameworkContract {
	return []FrameworkContract{
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkNexosJS,
			DisplayName:           "NexosJs",
			LaunchPriority:        "initial_public_launch",
			FrameworkVersionRange: ">=0.1.0-r1.2",
			RuntimeName:           "node",
			RuntimeVersionRange:   ">=22.0.0",
			ToolchainBinaries:     []string{"node"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"enterprise", "enterprise-manifest", "ssr-unified"},
			ProcessModel:          "long-lived Node.js ESM server via startBuiltApplication (.nexos manifest-only boot, RawNode Unified listener ownership)",
			DefaultMemoryMB:       512,
			DefaultMaxProcs:       8,
			DependencyPolicy:      "zero third-party runtime dependencies by default (nexosjs + 8 first-party rawnode-* packages); explicit customer package.json/package-lock.json recorded when selected",
			LockfileCandidates:    []string{"package-lock.json", ".nexos/manifest.json"},
			PublicAssetsDir:       ".nexos/client",
			WorkingDirPolicy:      "immutable releases/<release_id>",
			StartStopSignal:       "SIGTERM graceful server.close() drain -> SIGKILL after timeout",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "pre-cutover HTTP (/ & /healthz) + protected /internal/nexos/overview + TCP/UDP verification on candidate port before atomic proxy/forwarder switch; active WebSocket/TCP clients reconnect across release cutover",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "optional node migrate.mjs before candidate activation",
			BackupEngine:          "persistent_tar",
			LogCollectionMode:     "supervisor bounded ring stdout/stderr with Vault secret scrubbing",
			MetricCollectionMode:  "HTTP probe latency + /internal/nexos/overview Bearer-authenticated snapshot",
			CapabilityLimits: []string{
				"Manifest-only production boot disables runtime source discovery",
				"WebSocket runtime remains disabled on nexosjs@0.1.0-r1.2 (http, https, tcp, udp enabled)",
				"Browser clients never receive raw TCP/UDP sockets; TCP/UDP are server/device protocols",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileNexosJSV1,
				Ecosystem:        domain.FrameworkNexosJS,
				BuildCommand:     []string{"node", "forge_build.mjs"},
				Entrypoint:       "forge_serve.mjs",
				HealthPath:       "/healthz",
				HealthTimeout:    8 * time.Second,
				PersistentDirs:   []string{"data"},
				NetworkProtocols: []string{"http", "https", "tcp", "udp"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"HOST", "PORT", "TCP_PORT", "UDP_PORT", "DATA_DIR", "NODE_ENV",
					"RELEASE_VERSION", "SCHEMA_VERSION", "MIN_SCHEMA_VERSION",
					"FAIL_HEALTH", "NEXOS_MANAGEMENT_TOKEN", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkNexosJS,
					"runtime_binary":    "node",
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawNode,
			DisplayName:           "RawNode",
			LaunchPriority:        "initial_public_launch",
			FrameworkVersionRange: ">=1.0.0 / @rawnode/http >=2.0.0",
			RuntimeName:           "node",
			RuntimeVersionRange:   ">=20.0.0",
			ToolchainBinaries:     []string{"node"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"standalone", "mvc"},
			ProcessModel:          "long-lived Node.js ESM process composing @rawnode/http + @rawnode/ws (standalone) or rawnode-mvc (#foundation/#http/#websocket)",
			DefaultMemoryMB:       512,
			DefaultMaxProcs:       8,
			DependencyPolicy:      "zero-dependency @rawnode/* primitives in standalone mode; explicit package.json/package-lock.json recorded when MVC or customer modules select packages",
			LockfileCandidates:    []string{"package-lock.json", "yarn.lock"},
			PublicAssetsDir:       "public",
			WorkingDirPolicy:      "immutable releases/<release_id>",
			StartStopSignal:       "SIGTERM SignalManager drain -> SIGKILL after timeout",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "pre-cutover HTTP /healthz + RFC 6455 WebSocket /ws probe on candidate port before atomic proxy switch; existing WS connections drain and reconnect",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "optional node scripts/migrate.mjs against shared/data",
			BackupEngine:          "persistent_tar",
			LogCollectionMode:     "supervisor bounded ring stdout/stderr with Vault secret scrubbing",
			MetricCollectionMode:  "RawNode HttpMetrics & process RSS/CPU supervisor telemetry",
			CapabilityLimits: []string{
				"Accommodates both standalone @rawnode/* composition and rawnode-mvc via explicit CompositionMode",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawNodeV1,
				Ecosystem:        domain.FrameworkRawNode,
				BuildCommand:     []string{"node", "--check", "server.mjs"},
				Entrypoint:       "server.mjs",
				HealthPath:       "/healthz",
				HealthTimeout:    8 * time.Second,
				PersistentDirs:   []string{"data", "storage"},
				NetworkProtocols: []string{"http", "https", "ws"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"HOST", "PORT", "DATA_DIR", "NODE_ENV", "COMPOSITION_MODE",
					"DOCS_VERSION", "DOCS_VIEW_BUILD_ID",
					"RELEASE_VERSION", "SCHEMA_VERSION", "MIN_SCHEMA_VERSION",
					"FAIL_HEALTH", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawNode,
					"runtime_binary":    "node",
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawGo,
			DisplayName:           "RawGo",
			LaunchPriority:        "supported_family",
			FrameworkVersionRange: ">=1.15.0",
			RuntimeName:           "native-go-binary",
			RuntimeVersionRange:   "go >=1.27 (CGO_ENABLED=0)",
			ToolchainBinaries:     []string{"go"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"mvc", "mvc-core", "standalone", "mvc-full"},
			ProcessModel:          "statically linked pure-Go native executable (CGO_ENABLED=0) supervised in dedicated PGID",
			DefaultMemoryMB:       256,
			DefaultMaxProcs:       8,
			DependencyPolicy:      "zero third-party Go dependencies for RawGo primitives/MVC; customer go.mod/go.sum recorded when present",
			LockfileCandidates:    []string{"go.sum", "go.mod"},
			PublicAssetsDir:       "public",
			WorkingDirPolicy:      "immutable releases/<release_id>",
			StartStopSignal:       "SIGTERM graceful http.Server/TCP/UDP Shutdown -> SIGKILL after timeout",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "multi-protocol pre-cutover verification (HTTP /healthz, RFC 6455 WS /ws, TCP Envelope v1, UDP Envelope v1 with cookie challenge) before atomic symlink + edge proxy/L4 switch",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "store.Migrator / sqlite migrations executed against shared/data before readiness",
			BackupEngine:          "store",
			LogCollectionMode:     "observe JSON structured stdout/stderr captured in supervisor ring",
			MetricCollectionMode:  "observe /healthz, /readyz, and supervisor RSS/CPU counters",
			CapabilityLimits: []string{
				"Schema-incompatible code rollback is blocked with deploy.ErrSchemaRollbackIncompatible until verified backup restore",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawGoV1,
				Ecosystem:        domain.FrameworkRawGo,
				BuildCommand:     []string{"go", "build", "-trimpath", "-ldflags=-s -w", "-o", "bin/app", "./cmd/app"},
				Entrypoint:       "bin/app",
				HealthPath:       "/healthz",
				HealthTimeout:    6 * time.Second,
				PersistentDirs:   []string{"data"},
				NetworkProtocols: []string{"http", "https", "ws", "tcp", "udp"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"PORT", "TCP_PORT", "UDP_PORT", "DATA_DIR", "APP_ENV",
					"RELEASE_VERSION", "SCHEMA_VERSION", "MIN_SCHEMA_VERSION",
					"FAIL_HEALTH", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawGo,
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawPy,
			DisplayName:           "RawPy",
			LaunchPriority:        "supported_family",
			FrameworkVersionRange: ">=0.1.0",
			RuntimeName:           "python3",
			RuntimeVersionRange:   ">=3.12",
			ToolchainBinaries:     []string{"python3"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"mvc", "standalone", "rpt1-rpu1-workers"},
			ProcessModel:          "native asyncio Python 3.12 process running RawPyMVCApp.create_server + optional rawpy-tcp (RPT1) / rawpy-udp (RPU1) servers (zero Django/FastAPI/uvicorn)",
			DefaultMemoryMB:       384,
			DefaultMaxProcs:       6,
			DependencyPolicy:      "100% Python standard library + first-party RawPy packages; customer pyproject.toml/requirements.txt recorded if selected",
			LockfileCandidates:    []string{"requirements.lock", "pyproject.toml"},
			PublicAssetsDir:       "public",
			WorkingDirPolicy:      "immutable releases/<release_id> with PYTHONDONTWRITEBYTECODE=1",
			StartStopSignal:       "SIGTERM asyncio stop_event -> server.stop() & app.shutdown()",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "pre-cutover HTTP /healthz + WebSocket /ws + optional RPT1/RPU1 probes on candidate port before atomic edge switch",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "rawpy_db SQLite migrations against shared/data/app.sqlite3",
			BackupEngine:          "sqlite",
			LogCollectionMode:     "rawpy structured log lines captured and secret-scrubbed",
			MetricCollectionMode:  "HTTP readiness + SQLite integrity & supervisor metrics",
			CapabilityLimits: []string{
				"Uses authentic RawPy asyncio HTTP/WS/RPT1/RPU1 servers; never substitutes third-party ASGI servers",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawPyV1,
				Ecosystem:        domain.FrameworkRawPy,
				BuildCommand:     []string{"python3", "-m", "py_compile", "serve_rawpy.py"},
				Entrypoint:       "serve_rawpy.py",
				HealthPath:       "/healthz",
				HealthTimeout:    25 * time.Second,
				PersistentDirs:   []string{"data", "storage"},
				NetworkProtocols: []string{"http", "https", "ws", "tcp", "udp"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"PORT", "TCP_PORT", "UDP_PORT", "DATA_DIR", "PYTHONDONTWRITEBYTECODE",
					"RAWPY_ROOT", "RELEASE_VERSION", "SCHEMA_VERSION", "MIN_SCHEMA_VERSION",
					"FAIL_HEALTH", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawPy,
					"runtime_binary":    "python3",
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawPHP,
			DisplayName:           "RawPHP",
			LaunchPriority:        "supported_family",
			FrameworkVersionRange: ">=1.0.0",
			RuntimeName:           "php",
			RuntimeVersionRange:   ">=8.2 (pcntl recommended)",
			ToolchainBinaries:     []string{"php"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"http-server-daemon", "standalone-packages"},
			ProcessModel:          "long-lived PHP CLI daemon running RawPHP\\HttpServer\\HttpServer + HttpServerKernelBridge::forMvcApplication(sandboxPerRequest: true) (not Laravel, not FPM-only)",
			DefaultMemoryMB:       256,
			DefaultMaxProcs:       6,
			DependencyPolicy:      "zero third-party Composer packages for RawPHP packages/*; customer composer.lock recorded if selected",
			LockfileCandidates:    []string{"composer.lock", "composer.json"},
			PublicAssetsDir:       "public",
			WorkingDirPolicy:      "immutable releases/<release_id> with compiled views in shared/views-cache",
			StartStopSignal:       "SIGTERM pcntl_signal graceful $server->stop() loop exit",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "pre-cutover php -l syntax check during build + HTTP /healthz & /identity verification on candidate port before atomic proxy switch",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "schema/state evolution against shared/data",
			BackupEngine:          "persistent_tar",
			LogCollectionMode:     "PHP STDERR/access logs captured in bounded supervisor ring",
			MetricCollectionMode:  "HTTP probe latency + supervisor RSS/CPU",
			CapabilityLimits: []string{
				"Uses RawPHP's native HttpServerKernelBridge per-request sandbox model",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawPHPV1,
				Ecosystem:        domain.FrameworkRawPHP,
				BuildCommand:     []string{"php", "-l", "serve_rawphp.php"},
				Entrypoint:       "serve_rawphp.php",
				HealthPath:       "/healthz",
				HealthTimeout:    8 * time.Second,
				PersistentDirs:   []string{"data", "views"},
				NetworkProtocols: []string{"http", "https"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"PORT", "DATA_DIR", "RAWPHP_ROOT", "RELEASE_VERSION",
					"SCHEMA_VERSION", "MIN_SCHEMA_VERSION", "FAIL_HEALTH", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawPHP,
					"runtime_binary":    "php",
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawPress,
			DisplayName:           "RawPress",
			LaunchPriority:        "supported_family",
			FrameworkVersionRange: "RawPress >=1.0.0 + WordPress >=6.6",
			RuntimeName:           "php+node+mariadb",
			RuntimeVersionRange:   "PHP >=8.2 + Node >=20 + MariaDB >=10.11 (or SQLite bridge mode)",
			ToolchainBinaries:     []string{"php", "node"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"wordpress-mariadb-bridge", "php-sapi-sqlite"},
			ProcessModel:          "immutable WordPress + RawPress release directory with locked wp-config (DISALLOW_FILE_MODS=true), persistent shared/uploads, private Unix-socket MariaDB (--skip-networking) when mariadbd+wp are configured, and warm PHP OPcache + Node bridge",
			DefaultMemoryMB:       768,
			DefaultMaxProcs:       16,
			DependencyPolicy:      "authoritative WordPress + RawPress plugin/bridge sources; explicit plugin/composer lockfiles recorded; only verified backend combinations enabled",
			LockfileCandidates:    []string{"composer.lock", "package-lock.json"},
			PublicAssetsDir:       "wp-content/uploads",
			WorkingDirPolicy:      "immutable releases/<release_id> symlinked to shared/uploads & shared/wp-config.php (0600)",
			StartStopSignal:       "SIGTERM bridge + PHP worker group retirement",
			DrainTimeout:          8 * time.Second,
			CutoverSemantics:      "pre-migration mariadb-dump/SQLite backup + PHP syntax check + candidate HTTP & WS readiness before atomic cutover; old process group retired cleanly",
			RequiredHostServices:  []string{"mariadb-unix-socket (optional when php-sapi-sqlite selected)"},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "WP-CLI / schema version migration with automatic pre-migration DB dump",
			BackupEngine:          "mariadb_or_sqlite",
			LogCollectionMode:     "PHP + bridge logs captured with RAW_SOCKET_SECRET & DB password redaction",
			MetricCollectionMode:  "authenticated /healthz + MariaDB socket isolation check (@@skip_networking=1, @@port=0)",
			CapabilityLimits: []string{
				"Rejects root execution unless dedicated RuntimeUser or explicit AllowRootFixture is configured",
				"Disables WordPress in-place file self-mutation (DISALLOW_FILE_MODS=true) to preserve immutable releases",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawPressV1,
				Ecosystem:        domain.FrameworkRawPress,
				BuildCommand:     []string{"php", "-l", "serve_rawpress.php"},
				Entrypoint:       "serve_rawpress.php",
				HealthPath:       "/healthz",
				HealthTimeout:    12 * time.Second,
				PersistentDirs:   []string{"uploads", "db", "storage"},
				NetworkProtocols: []string{"http", "https", "ws"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"HOST", "PORT", "DATA_DIR", "RAWPRESS_WP_ROOT", "RAWPRESS_APP_ROOT",
					"RAWPRESS_BACKEND_MODE", "DB_SOCKET", "DB_NAME", "DB_USER", "DB_PASS", "DB_HOST",
					"RELEASE_VERSION", "SCHEMA_VERSION",
					"MIN_SCHEMA_VERSION", "FAIL_HEALTH", "RAW_SOCKET_SECRET", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawPress,
					"runtime_binary":    "php",
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawRust,
			DisplayName:           "RawRust",
			LaunchPriority:        "supported_family",
			FrameworkVersionRange: ">=0.1.0",
			RuntimeName:           "native-rust-binary",
			RuntimeVersionRange:   "rustc / cargo >=1.85",
			ToolchainBinaries:     []string{"cargo", "rustc"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"mvc", "standalone-crates"},
			ProcessModel:          "compiled native Rust executable linking rawrust-mvc / rawrust-* std-only crates, supervised in dedicated PGID",
			DefaultMemoryMB:       256,
			DefaultMaxProcs:       8,
			DependencyPolicy:      "zero third-party Cargo crates across rawrust-*; Cargo.lock recorded for reproducible builds",
			LockfileCandidates:    []string{"Cargo.lock", "Cargo.toml"},
			PublicAssetsDir:       "public",
			WorkingDirPolicy:      "immutable releases/<release_id> with rawrust-db WAL in shared/data",
			StartStopSignal:       "SIGTERM CancellationToken bounded drain -> SIGKILL after timeout",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "isolated cargo build --target-dir -> binary digest attestation -> candidate HTTP /healthz + SSE + UDP verification before atomic cutover",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "rawrust migrate / ops_tracker_migrations against shared/data",
			BackupEngine:          "persistent_tar",
			LogCollectionMode:     "rawrust-telemetry structured redacted logs in supervisor ring",
			MetricCollectionMode:  "rawrust-telemetry HealthStatus + supervisor RSS/CPU",
			CapabilityLimits: []string{
				"Compiles into isolated CARGO_TARGET_DIR without mutating upstream crate checkouts",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawRustV1,
				Ecosystem:        domain.FrameworkRawRust,
				BuildCommand:     []string{"sh", "build_rawrust.sh"},
				Entrypoint:       "bin/forge_rawrust_app",
				HealthPath:       "/healthz",
				HealthTimeout:    10 * time.Second,
				PersistentDirs:   []string{"data"},
				NetworkProtocols: []string{"http", "https", "ws", "udp"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"PORT", "UDP_PORT", "DATA_DIR", "APP_ENV",
					"RELEASE_VERSION", "SCHEMA_VERSION", "MIN_SCHEMA_VERSION",
					"FAIL_HEALTH", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawRust,
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
		{
			ExtensionSchema:       ProfileExtensionSchemaV2,
			Framework:             domain.FrameworkRawCPP,
			DisplayName:           "RawCPP",
			LaunchPriority:        "supported_family",
			FrameworkVersionRange: ">=0.1.0",
			RuntimeName:           "native-cpp20-binary",
			RuntimeVersionRange:   "C++20 compiler (clang++ >=16 / g++ >=12)",
			ToolchainBinaries:     []string{"clang++"},
			SupportedTargetOS:     []string{"linux", "darwin"},
			SupportedTargetArch:   []string{"amd64", "arm64"},
			CompositionModes:      []string{"mvc", "standalone-primitives"},
			ProcessModel:          "compiled native C++20 executable linking raw::mvc / raw::* zero-dependency primitives, supervised in dedicated PGID",
			DefaultMemoryMB:       256,
			DefaultMaxProcs:       8,
			DependencyPolicy:      "100% C++20 standard library + POSIX/OS sockets across rawcpp primitives & MVC; CMakeLists.txt recorded",
			LockfileCandidates:    []string{"CMakeLists.txt"},
			PublicAssetsDir:       "assets",
			WorkingDirPolicy:      "immutable releases/<release_id> with raw::db in shared/data",
			StartStopSignal:       "SIGTERM graceful Application::stop() -> SIGKILL after timeout",
			DrainTimeout:          5 * time.Second,
			CutoverSemantics:      "out-of-source C++/CMake compilation -> binary digest attestation -> candidate HTTP /healthz + RFC 6455 WS /ws + UDP pulse verification before atomic cutover",
			RequiredHostServices:  []string{},
			StorageOwnership:      storageOwnershipNote(),
			MigrationHookDesc:     "raw::mvc Application::migrate_up against shared/data/app.rawdb",
			BackupEngine:          "persistent_tar",
			LogCollectionMode:     "raw::log structured output in supervisor ring with secret scrubbing",
			MetricCollectionMode:  "HTTP readiness + WS/UDP probe latency + supervisor RSS/CPU",
			CapabilityLimits: []string{
				"Builds strictly out-of-source; binary ABI must match target host OS/arch/libc",
			},
			BaseProfile: deploy.DeploymentProfile{
				SchemaVersion:    deploy.ProfileSchemaV1,
				Name:             ProfileRawCPPV1,
				Ecosystem:        domain.FrameworkRawCPP,
				BuildCommand:     []string{"sh", "build_rawcpp.sh"},
				Entrypoint:       "bin/forge_rawcpp_app",
				HealthPath:       "/healthz",
				HealthTimeout:    10 * time.Second,
				PersistentDirs:   []string{"data", "storage"},
				NetworkProtocols: []string{"http", "https", "ws", "udp"},
				MinSchemaVersion: 1,
				AppSchemaVersion: 1,
				AllowedEnvKeys: []string{
					"PORT", "UDP_PORT", "DATA_DIR", "APP_ENV",
					"RELEASE_VERSION", "SCHEMA_VERSION", "MIN_SCHEMA_VERSION",
					"FAIL_HEALTH", "APP_SECRET",
				},
				RequiredHostOS: []string{"linux", "darwin"},
				Metadata: map[string]string{
					"framework":         domain.FrameworkRawCPP,
					"default_isolation": string(deploy.IsolationHostProcess),
					"untrusted_tier":    string(deploy.IsolationLinuxOCI),
				},
			},
		},
	}
}

func storageOwnershipNote() string {
	return "0700 environment root; immutable releases/<id>; persistent shared/<dir> preserved across code rollbacks"
}

// ResolveByFramework returns a deep copy of the FrameworkContract for a framework slug or profile name.
func ResolveByFramework(frameworkOrProfile string) (FrameworkContract, error) {
	key := strings.ToLower(strings.TrimSpace(frameworkOrProfile))
	for _, item := range Catalog() {
		if item.Framework == key || strings.ToLower(item.BaseProfile.Name) == key {
			cp := item
			cp.ToolchainBinaries = slices.Clone(item.ToolchainBinaries)
			cp.SupportedTargetOS = slices.Clone(item.SupportedTargetOS)
			cp.SupportedTargetArch = slices.Clone(item.SupportedTargetArch)
			cp.CompositionModes = slices.Clone(item.CompositionModes)
			cp.RequiredHostServices = slices.Clone(item.RequiredHostServices)
			cp.CapabilityLimits = slices.Clone(item.CapabilityLimits)
			cp.BaseProfile.BuildCommand = slices.Clone(item.BaseProfile.BuildCommand)
			cp.BaseProfile.Args = slices.Clone(item.BaseProfile.Args)
			cp.BaseProfile.PersistentDirs = slices.Clone(item.BaseProfile.PersistentDirs)
			cp.BaseProfile.NetworkProtocols = slices.Clone(item.BaseProfile.NetworkProtocols)
			cp.BaseProfile.AllowedEnvKeys = slices.Clone(item.BaseProfile.AllowedEnvKeys)
			cp.BaseProfile.RequiredHostOS = slices.Clone(item.BaseProfile.RequiredHostOS)
			if item.BaseProfile.Metadata != nil {
				cp.BaseProfile.Metadata = make(map[string]string, len(item.BaseProfile.Metadata))
				for k, v := range item.BaseProfile.Metadata {
					cp.BaseProfile.Metadata[k] = v
				}
			}
			return cp, nil
		}
	}
	return FrameworkContract{}, fmt.Errorf("%w: %q", ErrUnsupportedFramework, frameworkOrProfile)
}

// ValidateCommandTokens rejects shell metacharacters, path traversal, and empty argv0
// so untrusted UI overrides can never become privileged shell fragments.
func ValidateCommandTokens(tokens []string) error {
	if len(tokens) == 0 {
		return nil
	}
	argv0 := strings.TrimSpace(tokens[0])
	if argv0 == "" || strings.Contains(argv0, "..") {
		return fmt.Errorf("%w: invalid executable %q", ErrUnsafeCommandFragment, argv0)
	}
	for _, tok := range tokens {
		if strings.ContainsAny(tok, "\x00\n\r;|&`$<>") {
			return fmt.Errorf("%w: forbidden shell metacharacter in %q", ErrUnsafeCommandFragment, tok)
		}
	}
	return nil
}

// ValidateServiceProfile validates a Service's profile overrides, protocols, and trust tier.
func ValidateServiceProfile(svc domain.Service, hostCaps deploy.HostCapabilities) (FrameworkContract, error) {
	contract, err := ResolveByFramework(svc.Framework)
	if err != nil {
		return FrameworkContract{}, err
	}
	if svc.CompositionMode != "" && !slices.Contains(contract.CompositionModes, svc.CompositionMode) {
		return FrameworkContract{}, fmt.Errorf("%w: composition mode %q not supported for %s (supported: %v)",
			ErrProfileValidationFailed, svc.CompositionMode, svc.Framework, contract.CompositionModes)
	}
	if len(svc.BuildCommandOverride) > 0 {
		if err := ValidateCommandTokens(svc.BuildCommandOverride); err != nil {
			return FrameworkContract{}, err
		}
		contract.BaseProfile.BuildCommand = slices.Clone(svc.BuildCommandOverride)
	}
	if strings.TrimSpace(svc.EntrypointOverride) != "" {
		ep := strings.TrimSpace(svc.EntrypointOverride)
		if strings.HasPrefix(ep, "/") || strings.Contains(ep, "..") || strings.ContainsAny(ep, "\x00\n\r;|&`$") {
			return FrameworkContract{}, fmt.Errorf("%w: unsafe entrypoint override %q", ErrUnsafeCommandFragment, ep)
		}
		contract.BaseProfile.Entrypoint = ep
	}
	if strings.TrimSpace(svc.HealthPath) != "" {
		hp := strings.TrimSpace(svc.HealthPath)
		if !strings.HasPrefix(hp, "/") || strings.ContainsAny(hp, " \t\r\n") {
			return FrameworkContract{}, fmt.Errorf("%w: health_path must start with '/'", ErrProfileValidationFailed)
		}
		contract.BaseProfile.HealthPath = hp
	}
	if len(svc.Protocols) > 0 {
		for _, p := range svc.Protocols {
			lp := strings.ToLower(strings.TrimSpace(p))
			if !slices.Contains(contract.BaseProfile.NetworkProtocols, lp) {
				return FrameworkContract{}, fmt.Errorf("%w: transport %q is not supported by profile %s (supported: %v)",
					ErrProfileValidationFailed, lp, contract.BaseProfile.Name, contract.BaseProfile.NetworkProtocols)
			}
		}
		contract.BaseProfile.NetworkProtocols = slices.Clone(svc.Protocols)
	}
	if svc.TrustTier == domain.TrustTierUntrustedHostile {
		if _, err := deploy.EvaluateUntrustedAdmission(contract.BaseProfile, true, hostCaps); err != nil {
			return FrameworkContract{}, fmt.Errorf("%w: %v", ErrUntrustedIsolationRequired, err)
		}
	}
	if err := contract.BaseProfile.Validate(); err != nil {
		return FrameworkContract{}, fmt.Errorf("%w: %v", ErrProfileValidationFailed, err)
	}
	return contract, nil
}
