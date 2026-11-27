// Package agent implements the versioned control-to-agent RPC contract (rawx.agent/v2)
// and the autonomous Customer-Host Agent for RawXForge.
package agent

import (
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
	"github.com/ericsonweah/rawgo/primitives/commentzwalter"
	"github.com/ericsonweah/rawgo/primitives/kleincyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
	"github.com/ericsonweah/rawgo/primitives/outofkilter"
	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/wumanber"
	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/byzquorum"
	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/chanhull"
	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/choreography"
	"github.com/ericsonweah/rawgo/primitives/cmdp"
	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/ddl"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/gabowscc"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
	"github.com/ericsonweah/rawgo/primitives/garbled"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
	"github.com/ericsonweah/rawgo/primitives/hinfinity"
	"github.com/ericsonweah/rawgo/primitives/hjireach"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/intervalode"
	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
	"github.com/ericsonweah/rawgo/primitives/aatree"
	"github.com/ericsonweah/rawgo/primitives/bndm"
	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
	"github.com/ericsonweah/rawgo/primitives/nagamochi"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
	"github.com/ericsonweah/rawgo/primitives/turbobm"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/kmp"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/maxplus"
	"github.com/ericsonweah/rawgo/primitives/meanfield"
	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/paritygame"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/prismmdp"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/ramadge"
	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
	"github.com/ericsonweah/rawgo/primitives/spfa"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/rhmpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/simplex"
	"github.com/ericsonweah/rawgo/primitives/sketch"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
	"github.com/ericsonweah/rawgo/primitives/sncbounds"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/treap"
	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/raita"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
	"github.com/ericsonweah/rawgo/primitives/waf"
	"github.com/ericsonweah/rawgo/primitives/wasm"
	"github.com/ericsonweah/rawgo/primitives/workflow"
	"github.com/ericsonweah/rawgo/primitives/zonotope"
	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/coleduel"
	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
	"github.com/ericsonweah/rawgo/primitives/colussihancart"
	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix"
	"github.com/ericsonweah/rawgo/primitives/galilpark"
	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
	"github.com/ericsonweah/rawgo/primitives/crochemoregalil"
	"github.com/ericsonweah/rawgo/primitives/sleatortarjanflow"
	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
	"github.com/ericsonweah/rawgo/primitives/karppratt"
	"github.com/ericsonweah/rawgo/primitives/cherkasskyblocking"
	"github.com/ericsonweah/rawgo/primitives/simonautomaton"
	"github.com/ericsonweah/rawgo/primitives/orlinscaling"
	"github.com/ericsonweah/rawgo/primitives/reversefactor"
	"github.com/ericsonweah/rawgo/primitives/allauzenraffinot"
	"github.com/ericsonweah/rawgo/primitives/tardosmincost"
	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
)

const (
	AgentServiceName    = "rawx.agent"
	AgentContractV1     = "v1"
	AgentContractV2     = "v2"
	AgentVersionString  = "rawxforge-agent/1.0.0"
	MetadataAgentToken  = "x-rawx-agent-token"
	MetadataHostScope   = "x-rawx-host-scope"
	MetadataContractVer = "x-rawx-contract-version"
)

// AgentVersionOverride may be injected at link time via -ldflags "-X .../agent.AgentVersionOverride=rawxforge-agent/1.1.0".
var AgentVersionOverride string

// EffectiveAgentVersion returns AgentVersionOverride when set, otherwise AgentVersionString.
func EffectiveAgentVersion() string {
	if AgentVersionOverride != "" {
		return AgentVersionOverride
	}
	return AgentVersionString
}

// SupportedContractVersions returns all agent contract versions accepted by this build.
func SupportedContractVersions() []string {
	return []string{AgentContractV1, AgentContractV2}
}

// NegotiateCapabilitiesReq checks contract compatibility and queries host capabilities.
type NegotiateCapabilitiesReq struct {
	ClientVersion          string `json:"client_version"`
	DesiredContractVersion string `json:"desired_contract_version"`
}

// NegotiateCapabilitiesResp reports negotiated contract version and host capabilities.
type NegotiateCapabilitiesResp struct {
	Accepted                  bool                    `json:"accepted"`
	NegotiatedContractVersion string                  `json:"negotiated_contract_version"`
	SupportedVersions         []string                `json:"supported_versions"`
	AgentVersion              string                  `json:"agent_version"`
	HostID                    string                  `json:"host_id"`
	HostCapabilities          deploy.HostCapabilities `json:"host_capabilities"`
	RejectReason              string                  `json:"reject_reason,omitempty"`
}

// InspectHostReq queries host readiness, OS/arch, edge listeners, and active environments.
type InspectHostReq struct {
	HostID string `json:"host_id"`
}

// InspectHostResp reports host agent status and running environments.
type InspectHostResp struct {
	HostID            string   `json:"host_id"`
	GOOS              string   `json:"goos"`
	GOARCH            string   `json:"goarch"`
	OSDistro          string   `json:"os_distro,omitempty"`
	AgentVersion      string   `json:"agent_version"`
	ContractVersion   string   `json:"contract_version"`
	TLSFingerprintSHA string   `json:"tls_fingerprint_sha256"`
	RPCAddr           string   `json:"rpc_addr"`
	HTTPAddr          string   `json:"http_addr"`
	HTTPSAddr         string   `json:"https_addr"`
	TCPEdgeAddr       string   `json:"tcp_edge_addr"`
	UDPEdgeAddr       string   `json:"udp_edge_addr"`
	ActiveEnvs        []string `json:"active_envs"`
	ManagedProcessCnt int      `json:"managed_process_cnt"`
	UptimeSec         int64    `json:"uptime_sec,omitempty"`
	Goroutines        int      `json:"goroutines,omitempty"`
	HeapAllocBytes    uint64   `json:"heap_alloc_bytes,omitempty"`
	DiskFreeBytes     uint64   `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes    uint64   `json:"disk_total_bytes,omitempty"`
	SNICertCount      int      `json:"sni_cert_count,omitempty"`
	WorkerCount       int      `json:"worker_count,omitempty"`
	DriftSummary      string   `json:"drift_summary,omitempty"`
}

// StageAndVerifyReq transfers a signed OCI artifact bundle to the host, stages it into
// an immutable releases/<id> directory, launches a candidate process, and verifies
// multi-protocol pre-cutover readiness before any live traffic switches.
type StageAndVerifyReq struct {
	EnvID                     string                     `json:"env_id"`
	Domain                    string                     `json:"domain"`
	ReleaseID                 string                     `json:"release_id"`
	Epoch                     uint64                     `json:"epoch"`
	ManifestDigest            string                     `json:"manifest_digest"`
	Files                     map[string][]byte          `json:"files"`
	ImageConfig               deploy.OCIImageConfig      `json:"image_config"`
	Annotations               map[string]string          `json:"annotations,omitempty"`
	Profile                   deploy.DeploymentProfile   `json:"profile"`
	Attestation               deploy.ArtifactAttestation `json:"attestation"`
	SLSAEnvelope              *sbom.DSSEEnvelope         `json:"slsa_envelope,omitempty"`
	SBOMInventory             *sbom.Inventory            `json:"sbom_inventory,omitempty"`
	RequireSignedSBOM         bool                       `json:"require_signed_sbom,omitempty"`
	RequireZeroThirdPartySBOM bool                       `json:"require_zero_third_party_sbom,omitempty"`
	EnvVars                   map[string]string          `json:"env_vars,omitempty"`
	SecretKeys                []string                   `json:"secret_keys,omitempty"`
	ResourceBounds            domain.ResourceBounds      `json:"resource_bounds"`
	AllowRoot                 bool                       `json:"allow_root"`
	RuntimeUser               string                     `json:"runtime_user,omitempty"`
}

// StageAndVerifyResp confirms candidate readiness across profile-declared protocols.
type StageAndVerifyResp struct {
	EnvID               string `json:"env_id"`
	ReleaseID           string `json:"release_id"`
	Epoch               uint64 `json:"epoch"`
	CandidateHTTP       string `json:"candidate_http"`
	CandidateTCP        string `json:"candidate_tcp"`
	CandidateUDP        string `json:"candidate_udp"`
	HealthSummary       string `json:"health_summary"`
	SupplyChainAdmitted bool   `json:"supply_chain_admitted,omitempty"`
}

// ActivateCutoverReq atomically switches current symlink, HTTP/HTTPS/WS proxy pool,
// and L4 TCP/UDP forwarders to a verified candidate release.
type ActivateCutoverReq struct {
	EnvID            string `json:"env_id"`
	Domain           string `json:"domain"`
	ReleaseID        string `json:"release_id"`
	Epoch            uint64 `json:"epoch"`
	RetainedReleases int    `json:"retained_releases"`
}

// ActivateCutoverResp reports live serving state after atomic cutover.
type ActivateCutoverResp struct {
	EnvID            string    `json:"env_id"`
	ActiveReleaseID  string    `json:"active_release_id"`
	Epoch            uint64    `json:"epoch"`
	CurrentSchemaVer int       `json:"current_schema_ver"`
	HTTPAddr         string    `json:"http_addr"`
	HTTPSAddr        string    `json:"https_addr"`
	TCPEdgeAddr      string    `json:"tcp_edge_addr"`
	UDPEdgeAddr      string    `json:"udp_edge_addr"`
	ElapsedMillis    int64     `json:"elapsed_millis"`
	ActivatedAt      time.Time `json:"activated_at"`
}

// RollbackCutoverReq switches live serving back to an immutable previous release.
type RollbackCutoverReq struct {
	EnvID                   string `json:"env_id"`
	Domain                  string `json:"domain"`
	TargetReleaseID         string `json:"target_release_id"`
	Epoch                   uint64 `json:"epoch"`
	AllowIncompatibleSchema bool   `json:"allow_incompatible_schema"`
}

// RollbackCutoverResp reports recovered live serving release and elapsed rollback latency.
type RollbackCutoverResp struct {
	EnvID            string    `json:"env_id"`
	ActiveReleaseID  string    `json:"active_release_id"`
	Epoch            uint64    `json:"epoch"`
	CurrentSchemaVer int       `json:"current_schema_ver"`
	ElapsedMillis    int64     `json:"elapsed_millis"`
	RecoveredAt      time.Time `json:"recovered_at"`
}

// InspectEnvironmentReq queries authoritative observed state of an environment on the host.
type InspectEnvironmentReq struct {
	EnvID    string `json:"env_id"`
	LogLines int    `json:"log_lines,omitempty"`
}

// InspectEnvironmentResp returns observed host state, drift checks, and scrubbed logs.
type InspectEnvironmentResp struct {
	EnvID            string                        `json:"env_id"`
	ActiveReleaseID  string                        `json:"active_release_id"`
	CanaryReleaseID  string                        `json:"canary_release_id,omitempty"`
	CanaryWeightPct  int                           `json:"canary_weight_pct,omitempty"`
	LastEpoch        uint64                        `json:"last_epoch"`
	CurrentSchemaVer int                           `json:"current_schema_ver"`
	SharedDataDir    string                        `json:"shared_data_dir"`
	LiveHealthy      bool                          `json:"live_healthy"`
	DriftDetected    bool                          `json:"drift_detected"`
	DriftNotes       string                        `json:"drift_notes,omitempty"`
	HTTPAddr         string                        `json:"http_addr"`
	HTTPSAddr        string                        `json:"https_addr"`
	TCPEdgeAddr      string                        `json:"tcp_edge_addr"`
	UDPEdgeAddr      string                        `json:"udp_edge_addr"`
	Workers          []domain.SupervisedWorkerSpec `json:"workers,omitempty"`
	RecentLogs       []string                      `json:"recent_logs,omitempty"`
}

// CreateBackupReq captures a consistent stateful backup of an environment's persistent data.
type CreateBackupReq struct {
	EnvID                   string `json:"env_id"`
	Epoch                   uint64 `json:"epoch"`
	VerifyDisposableRestore bool   `json:"verify_disposable_restore"`
}

// CreateBackupResp returns the backup archive bytes, SHA-256 digest, and disposable restore verification result.
type CreateBackupResp struct {
	EnvID               string `json:"env_id"`
	ActiveReleaseID     string `json:"active_release_id"`
	SchemaVersion       int    `json:"schema_version"`
	Engine              string `json:"engine"`
	ArchiveBytes        []byte `json:"archive_bytes"`
	SHA256              string `json:"sha256"`
	SizeBytes           int64  `json:"size_bytes"`
	IntegrityVerified   bool   `json:"integrity_verified"`
	DisposableRestored  bool   `json:"disposable_restored"`
	RestoreDurationMS   int64  `json:"restore_duration_ms"`
	VerificationSummary string `json:"verification_summary"`
}

// RestoreBackupReq restores a verified backup archive into targetEnvID's shared/ persistent directory.
type RestoreBackupReq struct {
	TargetEnvID    string `json:"target_env_id"`
	Epoch          uint64 `json:"epoch"`
	SchemaVersion  int    `json:"schema_version"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ArchiveBytes   []byte `json:"archive_bytes"`
}

// RestoreBackupResp confirms persistent restoration and updated schema version.
type RestoreBackupResp struct {
	TargetEnvID       string `json:"target_env_id"`
	RestoredFiles     int    `json:"restored_files"`
	CurrentSchemaVer  int    `json:"current_schema_ver"`
	RestoreDurationMS int64  `json:"restore_duration_ms"`
	HealthyAfter      bool   `json:"healthy_after"`
}

// UpdateTLSConfigReq installs or rotates an SNI X.509 certificate for Domain on the host edge.
type UpdateTLSConfigReq struct {
	EnvID   string `json:"env_id"`
	Domain  string `json:"domain"`
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}

// UpdateTLSConfigResp confirms certificate installation on the HTTPS SNI listener.
type UpdateTLSConfigResp struct {
	Domain     string    `json:"domain"`
	Thumbprint string    `json:"thumbprint"`
	NotAfter   time.Time `json:"not_after"`
	HTTPSAddr  string    `json:"https_addr"`
}

// SyncWorkersReq reconciles supervised background workers and cron tasks for an Environment.
type SyncWorkersReq struct {
	EnvID     string                        `json:"env_id"`
	Epoch     uint64                        `json:"epoch"`
	EnvVars   map[string]string             `json:"env_vars,omitempty"`
	SecretKey []string                      `json:"secret_keys,omitempty"`
	Workers   []domain.SupervisedWorkerSpec `json:"workers"`
	Schedules []domain.ScheduledTaskSpec    `json:"schedules"`
}

// SyncWorkersResp reports reconciled worker PIDs and states.
type SyncWorkersResp struct {
	EnvID   string                        `json:"env_id"`
	Workers []domain.SupervisedWorkerSpec `json:"workers"`
}

// ExportEnvironmentReq builds a non-platform-locked export bundle for independent customer operation.
type ExportEnvironmentReq struct {
	EnvID string `json:"env_id"`
}

// ExportEnvironmentResp returns standalone systemd/runner/proxy configs, immutable release archive, and persistent data archive.
type ExportEnvironmentResp struct {
	EnvID             string                   `json:"env_id"`
	ActiveReleaseID   string                   `json:"active_release_id"`
	StandaloneFiles   map[string]string        `json:"standalone_files"`
	ReleaseArchive    []byte                   `json:"release_archive,omitempty"`
	ReleaseSHA256     string                   `json:"release_sha256,omitempty"`
	ReleaseProfile    deploy.DeploymentProfile `json:"release_profile,omitempty"`
	PersistentArchive []byte                   `json:"persistent_archive,omitempty"`
	PersistentSHA256  string                   `json:"persistent_sha256,omitempty"`
}

// UpdateAuthorizedTokensReq atomically updates accepted SHA-256 token digests on a Customer-Host Agent
// (supporting rotation grace windows, post-grace cleanup, and immediate token revocation).
type UpdateAuthorizedTokensReq struct {
	TokenHashesSHA256 []string `json:"token_hashes_sha256"`
	Reason            string   `json:"reason,omitempty"`
}

// UpdateAuthorizedTokensResp confirms the updated token count on the host agent.
type UpdateAuthorizedTokensResp struct {
	HostID           string    `json:"host_id"`
	ActiveTokenCount int       `json:"active_token_count"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// DetachHostReq disconnects a Customer-Host Agent from RawXForge management while keeping all active
// customer releases, edge listeners, TLS certificates, and shared persistent data running untouched.
type DetachHostReq struct {
	Reason string `json:"reason,omitempty"`
}

// DetachHostResp confirms host credential wipe and preserved workload inventory.
type DetachHostResp struct {
	HostID            string    `json:"host_id"`
	Detached          bool      `json:"detached"`
	ActiveEnvs        []string  `json:"active_envs"`
	ManagedProcessCnt int       `json:"managed_process_cnt"`
	DetachedAt        time.Time `json:"detached_at"`
}

// RunScheduledTaskReq executes a scheduled task command immediately on the host inside the environment's directory.
type RunScheduledTaskReq struct {
	EnvID      string            `json:"env_id"`
	TaskID     string            `json:"task_id"`
	Command    string            `json:"command"`
	Args       []string          `json:"args,omitempty"`
	EnvVars    map[string]string `json:"env_vars,omitempty"`
	SecretKeys []string          `json:"secret_keys,omitempty"`
	TimeoutSec int               `json:"timeout_sec,omitempty"`
}

// RunScheduledTaskResp reports execution status, exit code, and bounded output summary.
type RunScheduledTaskResp struct {
	EnvID         string `json:"env_id"`
	TaskID        string `json:"task_id"`
	ExitCode      int    `json:"exit_code"`
	DurationMS    int64  `json:"duration_ms"`
	OutputSummary string `json:"output_summary,omitempty"`
}

// TeardownEnvironmentReq stops processes, removes edge routes, and optionally purges ephemeral preview files.
type TeardownEnvironmentReq struct {
	EnvID      string `json:"env_id"`
	Epoch      uint64 `json:"epoch"`
	PurgeFiles bool   `json:"purge_files"`
}

// TeardownEnvironmentResp confirms environment stop and cleanup.
type TeardownEnvironmentResp struct {
	EnvID            string `json:"env_id"`
	StoppedProcesses int    `json:"stopped_processes"`
	Removed          bool   `json:"removed"`
}

// RestartEnvironmentReq triggers a zero-rebuild graceful restart of the active release
// with updated runtime EnvVars and Vault secrets, verifying health before draining the old process.
type RestartEnvironmentReq struct {
	EnvID      string            `json:"env_id"`
	Domain     string            `json:"domain"`
	Epoch      uint64            `json:"epoch"`
	EnvVars     map[string]string `json:"env_vars,omitempty"`
	SecretKeys  []string          `json:"secret_keys,omitempty"`
	AllowRoot   bool              `json:"allow_root"`
	RuntimeUser string            `json:"runtime_user,omitempty"`
}

// RestartEnvironmentResp confirms zero-downtime replacement of the active workload process.
type RestartEnvironmentResp struct {
	EnvID           string    `json:"env_id"`
	ActiveReleaseID string    `json:"active_release_id"`
	Epoch           uint64    `json:"epoch"`
	HTTPAddr        string    `json:"http_addr"`
	HTTPSAddr       string    `json:"https_addr"`
	ElapsedMillis   int64     `json:"elapsed_millis"`
	HealthSummary   string    `json:"health_summary"`
	RestartedAt     time.Time `json:"restarted_at"`
}

// SetCanaryTrafficReq splits live EdgeProxy traffic between the active release (100 - WeightPct)
// and a verified staged canary release (WeightPct) using Smooth Weighted Round-Robin.
type SetCanaryTrafficReq struct {
	EnvID           string `json:"env_id"`
	Domain          string `json:"domain"`
	CanaryReleaseID string `json:"canary_release_id"`
	WeightPct       int    `json:"weight_pct"`
	Epoch           uint64 `json:"epoch"`
}

// SetCanaryTrafficResp reports the configured weighted traffic split.
type SetCanaryTrafficResp struct {
	EnvID           string `json:"env_id"`
	ActiveReleaseID string `json:"active_release_id"`
	CanaryReleaseID string `json:"canary_release_id"`
	ActiveWeightPct int    `json:"active_weight_pct"`
	CanaryWeightPct int    `json:"canary_weight_pct"`
	HTTPAddr        string `json:"http_addr"`
	HTTPSAddr       string `json:"https_addr"`
}

// PromoteCanaryReq promotes the active canary release to 100% live traffic and current symlink.
type PromoteCanaryReq struct {
	EnvID  string `json:"env_id"`
	Domain string `json:"domain"`
	Epoch  uint64 `json:"epoch"`
}

// PromoteCanaryResp confirms promotion of the canary release to 100% serving.
type PromoteCanaryResp struct {
	EnvID            string    `json:"env_id"`
	ActiveReleaseID  string    `json:"active_release_id"`
	Epoch            uint64    `json:"epoch"`
	CurrentSchemaVer int       `json:"current_schema_ver"`
	HTTPAddr         string    `json:"http_addr"`
	HTTPSAddr        string    `json:"https_addr"`
	TCPEdgeAddr      string    `json:"tcp_edge_addr"`
	UDPEdgeAddr      string    `json:"udp_edge_addr"`
	ElapsedMillis    int64     `json:"elapsed_millis"`
	PromotedAt       time.Time `json:"promoted_at"`
}

// AbortCanaryReq immediately routes 100% traffic back to the stable release and stops the canary process.
type AbortCanaryReq struct {
	EnvID  string `json:"env_id"`
	Domain string `json:"domain"`
	Epoch  uint64 `json:"epoch"`
}

// AbortCanaryResp confirms canary abort and restoration of 100% stable serving.
type AbortCanaryResp struct {
	EnvID           string    `json:"env_id"`
	ActiveReleaseID string    `json:"active_release_id"`
	AbortedCanaryID string    `json:"aborted_canary_id"`
	ElapsedMillis   int64     `json:"elapsed_millis"`
	AbortedAt       time.Time `json:"aborted_at"`
}

// ProvisionBackingServiceReq provisions an isolated managed SQLite (AES-256-GCM page-encrypted)
// or Redis-compatible RESP2/RESP3 MiniServer instance on the customer host.
type ProvisionBackingServiceReq struct {
	BackingID string `json:"backing_id"`
	Engine    string `json:"engine"` // "redis", "sqlite"
	Username  string `json:"username,omitempty"`
	Secret    string `json:"secret"` // Redis ACL password or 64-char hex SQLite cipher key
}

// ProvisionBackingServiceResp reports the provisioned backing service endpoint and status.
type ProvisionBackingServiceResp struct {
	BackingID    string    `json:"backing_id"`
	Engine       string    `json:"engine"`
	Status       string    `json:"status"`
	EndpointAddr string    `json:"endpoint_addr"`
	CreatedAt    time.Time `json:"created_at"`
}

// SnapshotBackingServiceReq captures an online point-in-time snapshot of a managed backing service.
type SnapshotBackingServiceReq struct {
	BackingID string `json:"backing_id"`
	Secret    string `json:"secret,omitempty"` // Active 64-char hex key when snapshotting encrypted SQLite
}

// SnapshotBackingServiceResp returns the verified snapshot archive bytes and SHA-256 digest.
type SnapshotBackingServiceResp struct {
	BackingID     string    `json:"backing_id"`
	Engine        string    `json:"engine"`
	SnapshotBytes []byte    `json:"snapshot_bytes"`
	SHA256        string    `json:"sha256"`
	SizeBytes     int64     `json:"size_bytes"`
	CapturedAt    time.Time `json:"captured_at"`
}

// RotateBackingCredentialsReq performs hot credential rotation on a managed backing service
// (MiniServer ACL overlap grace window for "redis"; online PRAGMA rekey for encrypted "sqlite").
type RotateBackingCredentialsReq struct {
	BackingID    string `json:"backing_id"`
	Username     string `json:"username,omitempty"`
	PrevSecret   string `json:"prev_secret,omitempty"`
	NewSecret    string `json:"new_secret"`
	GraceSeconds int    `json:"grace_seconds,omitempty"`
}

// RotateBackingCredentialsResp confirms credential rotation on the customer host.
type RotateBackingCredentialsResp struct {
	BackingID         string    `json:"backing_id"`
	CredentialVersion int       `json:"credential_version"`
	GraceActive       bool      `json:"grace_active"`
	RotatedAt         time.Time `json:"rotated_at"`
}

// TeardownBackingServiceReq stops and removes a managed backing service on the customer host.
type TeardownBackingServiceReq struct {
	BackingID string `json:"backing_id"`
}

// TeardownBackingServiceResp confirms backing service teardown.
type TeardownBackingServiceResp struct {
	BackingID string    `json:"backing_id"`
	StoppedAt time.Time `json:"stopped_at"`
}

// PresentACMEChallengeReq stages an RFC 8555 HTTP-01 or RFC 8737 TLS-ALPN-01 challenge on the customer host edge.
type PresentACMEChallengeReq struct {
	ChallengeType string `json:"challenge_type"` // "http-01", "tls-alpn-01"
	Domain        string `json:"domain"`
	Token         string `json:"token,omitempty"`
	KeyAuth       string `json:"key_auth"`
	CertPEM       string `json:"cert_pem,omitempty"`
	KeyPEM        string `json:"key_pem,omitempty"`
}

// PresentACMEChallengeResp confirms challenge presentation on the customer host edge listeners.
type PresentACMEChallengeResp struct {
	ChallengeType string `json:"challenge_type"`
	Domain        string `json:"domain"`
	HTTPAddr      string `json:"http_addr"`
	HTTPSAddr     string `json:"https_addr"`
}

// ClearACMEChallengeReq removes a completed or aborted ACME challenge from the customer host edge.
type ClearACMEChallengeReq struct {
	ChallengeType string `json:"challenge_type"` // "http-01", "tls-alpn-01"
	Domain        string `json:"domain,omitempty"`
	Token         string `json:"token,omitempty"`
}

// ClearACMEChallengeResp confirms challenge cleanup on the customer host edge.
type ClearACMEChallengeResp struct {
	Cleaned bool `json:"cleaned"`
}

// ConfigureEdgeShieldReq installs or updates an HTTP EdgeShield policy for Domains on the customer host edge.
type ConfigureEdgeShieldReq struct {
	EnvID                    string   `json:"env_id"`
	Domains                  []string `json:"domains"`
	Enabled                  bool     `json:"enabled"`
	RequestsPerSec           float64  `json:"requests_per_sec"`
	Burst                    int      `json:"burst"`
	AllowedCIDRs             []string `json:"allowed_cidrs,omitempty"`
	DeniedCIDRs              []string `json:"denied_cidrs,omitempty"`
	MaxBodyBytes             int64    `json:"max_body_bytes,omitempty"`
	BlockSQLiXSS             bool     `json:"block_sqli_xss"`
	MaintenanceMode          bool     `json:"maintenance_mode,omitempty"`
	MaintenanceTitle         string   `json:"maintenance_title,omitempty"`
	MaintenanceMessage       string   `json:"maintenance_message,omitempty"`
	MaintenanceRetryAfterSec int      `json:"maintenance_retry_after_sec,omitempty"`
	MaintenanceBypassCIDRs   []string `json:"maintenance_bypass_cidrs,omitempty"`
	MaintenanceStatusURL     string   `json:"maintenance_status_url,omitempty"`
}

// ConfigureEdgeShieldResp confirms policy installation and returns cumulative shield counters.
type ConfigureEdgeShieldResp struct {
	EnvID                    string `json:"env_id"`
	AllowedTotal             uint64 `json:"allowed_total"`
	RateLimitedTotal         uint64 `json:"rate_limited_total"`
	CIDRBlockedTotal         uint64 `json:"cidr_blocked_total"`
	OversizedBodyTotal       uint64 `json:"oversized_body_total"`
	WAFBlockedTotal          uint64 `json:"waf_blocked_total"`
	MaintenanceServedTotal   uint64 `json:"maintenance_served_total"`
	MaintenanceBypassedTotal uint64 `json:"maintenance_bypassed_total"`
}

// UpsertL4RouteReq binds or updates a managed TCP or UDP stream listener on the customer host.
type UpsertL4RouteReq struct {
	RouteID    string `json:"route_id"`
	EnvID      string `json:"env_id"`
	Protocol   string `json:"protocol"`    // "tcp", "udp"
	ListenAddr string `json:"listen_addr"` // e.g. "127.0.0.1:0" or "0.0.0.0:19000"
	TargetAddr string `json:"target_addr"` // Optional explicit host:port; defaults to environment active upstream
}

// UpsertL4RouteResp reports the bound L4 edge listener address and resolved upstream target.
type UpsertL4RouteResp struct {
	RouteID    string `json:"route_id"`
	Protocol   string `json:"protocol"`
	BoundAddr  string `json:"bound_addr"`
	TargetAddr string `json:"target_addr"`
}

// RemoveL4RouteReq closes and removes a managed L4 stream listener on the customer host.
type RemoveL4RouteReq struct {
	RouteID string `json:"route_id"`
}

// RemoveL4RouteResp confirms removal of a managed L4 stream listener.
type RemoveL4RouteResp struct {
	RouteID string `json:"route_id"`
	Removed bool   `json:"removed"`
}

// RunReleaseTaskReq executes a bounded, non-shell one-off release command inside the active release directory.
type RunReleaseTaskReq struct {
	EnvID       string            `json:"env_id"`
	TaskExecID  string            `json:"task_exec_id"`
	Command     string            `json:"command"`
	Args        []string          `json:"args,omitempty"`
	EnvVars     map[string]string `json:"env_vars,omitempty"`
	SecretKeys  []string          `json:"secret_keys,omitempty"`
	TimeoutSec  int               `json:"timeout_sec,omitempty"`
	AllowRoot   bool              `json:"allow_root,omitempty"`
	RuntimeUser string            `json:"runtime_user,omitempty"`
}

// RunReleaseTaskResp returns the exit code, timing, redacted output, and release ID for a one-off task.
type RunReleaseTaskResp struct {
	EnvID      string `json:"env_id"`
	TaskExecID string `json:"task_exec_id"`
	ReleaseID  string `json:"release_id"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Output     string `json:"output"`
}

// ConfigureEdgeCacheReq installs or updates an HTTP EdgeMicrocache policy on the customer host edge.
type ConfigureEdgeCacheReq struct {
	EnvID                   string   `json:"env_id"`
	Domains                 []string `json:"domains"`
	Enabled                 bool     `json:"enabled"`
	FreshTTLSec             int      `json:"fresh_ttl_sec"`
	StaleWhileRevalidateSec int      `json:"stale_while_revalidate_sec,omitempty"`
	StaleIfErrorSec         int      `json:"stale_if_error_sec,omitempty"`
	PathPrefixes            []string `json:"path_prefixes,omitempty"`
	PurgeOnCutover          bool     `json:"purge_on_cutover"`
}

// ConfigureEdgeCacheResp confirms policy installation and returns cumulative edge cache counters.
type ConfigureEdgeCacheResp struct {
	EnvID            string `json:"env_id"`
	HitsTotal        uint64 `json:"hits_total"`
	MissesTotal      uint64 `json:"misses_total"`
	StaleServedTotal uint64 `json:"stale_served_total"`
	BypassedTotal    uint64 `json:"bypassed_total"`
	PurgedTotal      uint64 `json:"purged_total"`
	EntriesCurrent   int    `json:"entries_current"`
}

// PurgeEdgeCacheReq immediately evicts cached HTTP responses for EnvID (optionally filtered by PathPrefix).
type PurgeEdgeCacheReq struct {
	EnvID      string `json:"env_id"`
	Domains    []string `json:"domains,omitempty"`
	PathPrefix string `json:"path_prefix,omitempty"`
}

// PurgeEdgeCacheResp reports the number of evicted cache entries on the customer host.
type PurgeEdgeCacheResp struct {
	EnvID        string `json:"env_id"`
	EvictedCount int    `json:"evicted_count"`
}


// GetEdgeCacheMetricsReq queries read-only cumulative EdgeMicrocache counters without mutating cached entries.
type GetEdgeCacheMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}


// SyncFeatureFlagBundleReq pushes an Ed25519-signed FeatureFlag bundle to a customer HostAgent.
type SyncFeatureFlagBundleReq struct {
	EnvID   string             `json:"env_id"`
	Domains []string           `json:"domains,omitempty"`
	Bundle  feature.FlagBundle `json:"bundle"`
}

// SyncFeatureFlagBundleResp confirms signature verification and atomic bundle installation on the host.
type SyncFeatureFlagBundleResp struct {
	EnvID     string `json:"env_id"`
	Revision  uint64 `json:"revision"`
	FlagCount int    `json:"flag_count"`
}

// SetHostDrainStateReq cordons or uncordons a customer host and optionally waits for active edge requests to drain.
type SetHostDrainStateReq struct {
	Cordoned    bool   `json:"cordoned"`
	Reason      string `json:"reason,omitempty"`
	WaitDrainMS int    `json:"wait_drain_ms,omitempty"`
}

// SetHostDrainStateResp reports current maintenance cordoning, active in-flight HTTP requests, and drain status.
type SetHostDrainStateResp struct {
	HostID         string `json:"host_id"`
	Cordoned       bool   `json:"cordoned"`
	CordonedReason string `json:"cordoned_reason,omitempty"`
	ActiveInFlight int64  `json:"active_in_flight"`
	Drained        bool   `json:"drained"`
}


// ConfigureShadowMirrorReq configures asynchronous dark/shadow HTTP traffic mirroring for an environment on HostAgent.
type ConfigureShadowMirrorReq struct {
	EnvID              string   `json:"env_id"`
	Domains            []string `json:"domains,omitempty"`
	Enabled            bool     `json:"enabled"`
	ShadowReleaseID    string   `json:"shadow_release_id,omitempty"`
	TargetURL          string   `json:"target_url,omitempty"`
	SamplePct          int      `json:"sample_pct"` // 1..100
	SafeMethodsOnly    bool     `json:"safe_methods_only"`
	RedactCredentials  bool     `json:"redact_credentials"`
	LatencyDeltaWarnMS float64  `json:"latency_delta_warn_ms,omitempty"`
}

// ConfigureShadowMirrorResp reports the resolved dark upstream URL and cumulative shadow parity telemetry.
type ConfigureShadowMirrorResp struct {
	EnvID             string                  `json:"env_id"`
	ResolvedTargetURL string                  `json:"resolved_target_url"`
	ShadowProcRunning bool                    `json:"shadow_proc_running"`
	Metrics           proxy.ShadowDiffMetrics `json:"metrics"`
}

// GetShadowMirrorMetricsReq queries read-only shadow parity and divergence metrics for an environment.
type GetShadowMirrorMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// GetShadowMirrorMetricsResp returns read-only shadow parity and divergence metrics for an environment.
type GetShadowMirrorMetricsResp struct {
	EnvID   string                  `json:"env_id"`
	Metrics proxy.ShadowDiffMetrics `json:"metrics"`
}

// ProvisionWorkloadMeshCertReq installs a short-lived SPIFFE X.509v3 workload SVID on HostAgent and verifies mTLS.
type ProvisionWorkloadMeshCertReq struct {
	EnvID string                   `json:"env_id"`
	SVID  servicemesh.WorkloadSVID `json:"svid"`
}

// ProvisionWorkloadMeshCertResp confirms atomic disk installation and live TLS 1.3 mTLS peer verification on HostAgent.
type ProvisionWorkloadMeshCertResp struct {
	EnvID             string    `json:"env_id"`
	SPIFFEID          string    `json:"spiffe_id"`
	SerialHex         string    `json:"serial_hex"`
	CertPath          string    `json:"cert_path"`
	KeyPath           string    `json:"key_path"`
	BundlePath        string    `json:"bundle_path"`
	VerifiedHandshake bool      `json:"verified_handshake"`
	ExpiresAt         time.Time `json:"expires_at"`
}

// ConfigureEdgeWAFReq installs or updates an OWASP-core WAF policy on HostAgent for an environment's domains.
type ConfigureEdgeWAFReq struct {
	EnvID                  string   `json:"env_id"`
	Domains                []string `json:"domains,omitempty"`
	Enabled                bool     `json:"enabled"`
	Mode                   string   `json:"mode"` // "monitor" or "enforce"
	ParanoiaScoreThreshold int      `json:"paranoia_score_threshold"`
	BlockCloudMetadataSSRF bool     `json:"block_cloud_metadata_ssrf"`
	ExcludedCategories     []string `json:"excluded_categories,omitempty"`
	AllowlistIPs           []string `json:"allowlist_ips,omitempty"`
	BypassPathPrefixes     []string `json:"bypass_path_prefixes,omitempty"`
}

// ConfigureEdgeWAFResp confirms policy installation and returns cumulative WAF metrics and forensics.
type ConfigureEdgeWAFResp struct {
	EnvID   string             `json:"env_id"`
	Metrics waf.HostWAFMetrics `json:"metrics"`
}

// GetEdgeWAFMetricsReq queries read-only WAF counters and forensic threat events for an environment.
type GetEdgeWAFMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// GetEdgeWAFMetricsResp returns read-only WAF counters and forensic threat events for an environment.
type GetEdgeWAFMetricsResp struct {
	EnvID   string             `json:"env_id"`
	Metrics waf.HostWAFMetrics `json:"metrics"`
}

// ConfigureResiliencePolicyReq configures bulkhead concurrency isolation, circuit breaking, and outlier ejection on HostAgent.
type ConfigureResiliencePolicyReq struct {
	EnvID                 string `json:"env_id"`
	Domains               []string `json:"domains,omitempty"`
	Enabled               bool   `json:"enabled"`
	MaxInFlight           int    `json:"max_in_flight"`
	MaxWaiters            int    `json:"max_waiters"`
	MaxQueueWaitMS        int    `json:"max_queue_wait_ms"`
	ConsecutiveFailures   int    `json:"consecutive_failures"`
	OpenCooldownMS        int    `json:"open_cooldown_ms"`
	HalfOpenMaxProbes     int    `json:"half_open_max_probes"`
	OutlierConsecutive5xx int    `json:"outlier_consecutive_5xx"`
	OutlierEjectMS        int    `json:"outlier_eject_ms"`
	RetryAfterSeconds     int    `json:"retry_after_seconds"`
}

// ConfigureResiliencePolicyResp confirms installation and returns live circuit/bulkhead telemetry.
type ConfigureResiliencePolicyResp struct {
	EnvID   string                           `json:"env_id"`
	Metrics resilience.HostResilienceMetrics `json:"metrics"`
}

// GetResilienceMetricsReq queries read-only circuit breaker, bulkhead, and outlier telemetry for an environment.
type GetResilienceMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// GetResilienceMetricsResp returns read-only circuit breaker, bulkhead, and outlier telemetry for an environment.
type GetResilienceMetricsResp struct {
	EnvID   string                           `json:"env_id"`
	Metrics resilience.HostResilienceMetrics `json:"metrics"`
}

// ConfigureTracePolicyReq configures W3C traceparent propagation and slow/5xx tail sampling on HostAgent.
type ConfigureTracePolicyReq struct {
	EnvID              string   `json:"env_id"`
	Domains            []string `json:"domains,omitempty"`
	Enabled            bool     `json:"enabled"`
	SampleRatePct      int      `json:"sample_rate_pct"`
	AlwaysSampleErrors bool     `json:"always_sample_errors"`
	SlowThresholdMS    float64  `json:"slow_threshold_ms"`
}

// ConfigureTracePolicyResp confirms installation and returns live W3C trace waterfalls.
type ConfigureTracePolicyResp struct {
	EnvID   string                     `json:"env_id"`
	Metrics telemetry.HostTraceMetrics `json:"metrics"`
}

// GetTraceMetricsReq queries read-only W3C trace counters and recent critical-path waterfalls.
type GetTraceMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// GetTraceMetricsResp returns read-only W3C trace counters and recent critical-path waterfalls.
type GetTraceMetricsResp struct {
	EnvID   string                     `json:"env_id"`
	Metrics telemetry.HostTraceMetrics `json:"metrics"`
}

// DeployEdgeWasmPluginReq validates and deploys a fuel-metered WebAssembly HTTP edge plugin on HostAgent.
type DeployEdgeWasmPluginReq struct {
	EnvID            string            `json:"env_id"`
	Domains          []string          `json:"domains,omitempty"`
	Enabled          bool              `json:"enabled"`
	PluginName       string            `json:"plugin_name"`
	Preset           string            `json:"preset,omitempty"`
	WasmBytes        []byte            `json:"wasm_bytes,omitempty"`
	MaxFuel          uint64            `json:"max_fuel"`
	MaxMemoryPages   uint32            `json:"max_memory_pages"`
	FailOpen         bool              `json:"fail_open"`
	GateHeaderName   string            `json:"gate_header_name,omitempty"`
	GateHeaderValue  string            `json:"gate_header_value,omitempty"`
	ResponseHeaders  map[string]string `json:"response_headers,omitempty"`
	RedirectLocation string            `json:"redirect_location,omitempty"`
}

// DeployEdgeWasmPluginResp returns the verified SHA-256 digest and fuel metrics of the deployed Wasm plugin.
type DeployEdgeWasmPluginResp struct {
	EnvID   string                     `json:"env_id"`
	Metrics wasm.HostWasmPluginMetrics `json:"metrics"`
}

// GetEdgeWasmMetricsReq queries read-only execution and fuel telemetry for an environment's Wasm plugin.
type GetEdgeWasmMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// GetEdgeWasmMetricsResp returns read-only execution and fuel telemetry for an environment's Wasm plugin.
type GetEdgeWasmMetricsResp struct {
	EnvID   string                     `json:"env_id"`
	Metrics wasm.HostWasmPluginMetrics `json:"metrics"`
}

// VerifyHybridPQCReleaseReq verifies a hybrid Ed25519 + NIST FIPS 204 ML-DSA release attestation on HostAgent.
type VerifyHybridPQCReleaseReq struct {
	EnvID          string                   `json:"env_id"`
	ReleaseID      string                   `json:"release_id"`
	Attestation    pqc.HybridPQCAttestation `json:"attestation"`
	Ed25519PubHex  string                   `json:"ed25519_pub_hex"`
	MLDSAPubBase64 string                   `json:"mldsa_pub_base64"`
}

// VerifyHybridPQCReleaseResp confirms dual classical + post-quantum signature verification and durable host receipt.
type VerifyHybridPQCReleaseResp struct {
	EnvID       string `json:"env_id"`
	ReleaseID   string `json:"release_id"`
	Verified    bool   `json:"verified"`
	Level       string `json:"level"`
	ReceiptPath string `json:"receipt_path"`
}

// InspectEnvDesiredStateReq queries live observed release, WAF, resilience, and Wasm digests for an environment on HostAgent.
type InspectEnvDesiredStateReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// InspectEnvDesiredStateResp returns observed runtime state on HostAgent for desired-state drift reconciliation.
type InspectEnvDesiredStateResp struct {
	EnvID             string `json:"env_id"`
	ActiveReleaseID   string `json:"active_release_id"`
	ProcessHealthy    bool   `json:"process_healthy"`
	WAFDigest         string `json:"waf_digest"`
	ResilienceDigest  string `json:"resilience_digest"`
	WasmModuleSHA256  string `json:"wasm_module_sha256"`
}

// ConfigureChaosGameDayReq installs, updates, or aborts a bounded Chaos GameDay fault-injection experiment on HostAgent.
type ConfigureChaosGameDayReq struct {
	EnvID             string   `json:"env_id"`
	Domains           []string `json:"domains,omitempty"`
	GameDayID         string   `json:"gameday_id"`
	Name              string   `json:"name"`
	Enabled           bool     `json:"enabled"`
	Seed              uint64   `json:"seed"`
	FaultType         string   `json:"fault_type"`
	RoutePattern      string   `json:"route_pattern,omitempty"`
	Probability       float64  `json:"probability"`
	LatencyMS         int64    `json:"latency_ms,omitempty"`
	JitterMS          int64    `json:"jitter_ms,omitempty"`
	HTTPStatus        int      `json:"http_status,omitempty"`
	DurationSeconds   int      `json:"duration_seconds"`
	MaxInjectedFaults int64    `json:"max_injected_faults"`
}

// ConfigureChaosGameDayResp confirms installation/abort and returns live Chaos GameDay telemetry.
type ConfigureChaosGameDayResp struct {
	EnvID   string                             `json:"env_id"`
	Metrics resilience.HostChaosGameDayMetrics `json:"metrics"`
}

// GetChaosGameDayMetricsReq queries read-only Chaos GameDay telemetry and recent fault events for an environment.
type GetChaosGameDayMetricsReq struct {
	EnvID   string   `json:"env_id"`
	Domains []string `json:"domains,omitempty"`
}

// GetChaosGameDayMetricsResp returns read-only Chaos GameDay telemetry and recent fault events.
type GetChaosGameDayMetricsResp struct {
	EnvID   string                             `json:"env_id"`
	Metrics resilience.HostChaosGameDayMetrics `json:"metrics"`
}

// ConfigureEgressFirewallReq installs or updates a Zero-Trust Outbound Egress & DNS Allowlist policy on HostAgent.
type ConfigureEgressFirewallReq struct {
	EnvID                string   `json:"env_id"`
	Enabled              bool     `json:"enabled"`
	Mode                 string   `json:"mode"` // "enforce" or "audit_only"
	AllowedDomains       []string `json:"allowed_domains,omitempty"`
	AllowedPorts         []int    `json:"allowed_ports,omitempty"`
	AllowedCIDRs         []string `json:"allowed_cidrs,omitempty"`
	DeniedCIDRs          []string `json:"denied_cidrs,omitempty"`
	BlockPrivateMetadata bool     `json:"block_private_metadata"`
}

// ConfigureEgressFirewallResp confirms installation and returns live outbound egress firewall telemetry.
type ConfigureEgressFirewallResp struct {
	EnvID   string                     `json:"env_id"`
	Metrics security.HostEgressMetrics `json:"metrics"`
}

// VerifyEgressDestinationReq evaluates a candidate outbound URL or host:port against the environment's egress firewall on HostAgent.
type VerifyEgressDestinationReq struct {
	EnvID      string `json:"env_id"`
	TargetURL  string `json:"target_url"`
	ResolveDNS bool   `json:"resolve_dns"`
}

// VerifyEgressDestinationResp returns the egress verdict and updated metrics on HostAgent.
type VerifyEgressDestinationResp struct {
	EnvID    string                      `json:"env_id"`
	Decision security.EgressDecision     `json:"decision"`
	Metrics  security.HostEgressMetrics  `json:"metrics"`
}

// GetEgressFirewallMetricsReq queries read-only outbound egress telemetry and audit events for an environment.
type GetEgressFirewallMetricsReq struct {
	EnvID string `json:"env_id"`
}

// GetEgressFirewallMetricsResp returns read-only outbound egress telemetry and audit events.
type GetEgressFirewallMetricsResp struct {
	EnvID   string                     `json:"env_id"`
	Metrics security.HostEgressMetrics `json:"metrics"`
}

// CaptureHostRuntimeProfileReq requests a live CPU/Heap/Goroutine flamegraph and goroutine state snapshot from HostAgent.
type CaptureHostRuntimeProfileReq struct {
	Focus           string `json:"focus"` // "goroutine", "heap", "cpu"
	CPUSampleMS     int    `json:"cpu_sample_ms,omitempty"`
	MaxDepth        int    `json:"max_depth,omitempty"`
}

// CaptureHostRuntimeProfileResp returns the captured folded flamegraph and goroutine breakdown from HostAgent.
type CaptureHostRuntimeProfileResp struct {
	HostID   string                             `json:"host_id"`
	Snapshot observe.LiveRuntimeProfileSnapshot `json:"snapshot"`
}

// AttestHostEnclaveReq requests a challenge-bound TPM/TEE PCR measurement quote from HostAgent.
type AttestHostEnclaveReq struct {
	ChallengeNonceHex    string `json:"challenge_nonce_hex"`
	EnclaveProfile       string `json:"enclave_profile,omitempty"`
	SimulateBinaryTamper bool   `json:"simulate_binary_tamper,omitempty"`
}

// AttestHostEnclaveResp returns the Ed25519-signed PCR quote measured live on HostAgent.
type AttestHostEnclaveResp struct {
	HostID string                        `json:"host_id"`
	Quote  crypto.SignedAttestationQuote `json:"quote"`
}

// UnsealHostPCRBundleReq delivers a PCR-bound AES-256-GCM secret bundle that only unseals when live host PCRs match.
type UnsealHostPCRBundleReq struct {
	EnvID             string                           `json:"env_id"`
	ChallengeNonceHex string                           `json:"challenge_nonce_hex"`
	WrappingKeyHex    string                           `json:"wrapping_key_hex"`
	Envelope          crypto.PCRSealedEnvelope         `json:"envelope"`
	Policy            crypto.AttestationBaselinePolicy `json:"policy"`
}

// UnsealHostPCRBundleResp confirms whether HostAgent's live PCR measurements satisfied cryptographic unsealing.
type UnsealHostPCRBundleResp struct {
	HostID          string                        `json:"host_id"`
	Unsealed        bool                          `json:"unsealed"`
	UnsealedKeysCnt int                           `json:"unsealed_keys_count"`
	ReceiptPath     string                        `json:"receipt_path,omitempty"`
	Quote           crypto.SignedAttestationQuote `json:"quote"`
}

// ConfigureHostAutoscalerReq installs or updates a PID + cooldown-stabilized horizontal replica policy on HostAgent.
type ConfigureHostAutoscalerReq struct {
	EnvID   string                      `json:"env_id"`
	Domains []string                    `json:"domains,omitempty"`
	Policy  pidcontrol.AutoscalerPolicy `json:"policy"`
}

// ConfigureHostAutoscalerResp confirms installation and returns the current replica count.
type ConfigureHostAutoscalerResp struct {
	EnvID           string `json:"env_id"`
	CurrentReplicas int    `json:"current_replicas"`
}

// EvaluateHostAutoscalerReq runs a closed-loop PID evaluation on HostAgent using live/observed load telemetry.
type EvaluateHostAutoscalerReq struct {
	EnvID            string  `json:"env_id"`
	Domains          []string `json:"domains,omitempty"`
	ObservedP95MS    float64 `json:"observed_p95_ms"`
	ObservedInFlight int64   `json:"observed_in_flight"`
	ObservedQueueLag int64   `json:"observed_queue_lag"`
}

// EvaluateHostAutoscalerResp returns the closed-loop PID scaling decision and updated replica history from HostAgent.
type EvaluateHostAutoscalerResp struct {
	EnvID           string                         `json:"env_id"`
	CurrentReplicas int                            `json:"current_replicas"`
	Decision        pidcontrol.AutoscaleDecision   `json:"decision"`
	History         []pidcontrol.AutoscaleDecision `json:"history,omitempty"`
}

// ConfigureHostPrivacyPipelineReq installs or updates a Zero-Knowledge PII & DP redaction pipeline on HostAgent.
type ConfigureHostPrivacyPipelineReq struct {
	ScopeID string                     `json:"scope_id"`
	Policy  privacy.PIIRedactionPolicy `json:"policy"`
}

// ConfigureHostPrivacyPipelineResp returns cumulative privacy redaction metrics from HostAgent.
type ConfigureHostPrivacyPipelineResp struct {
	HostID  string                         `json:"host_id"`
	Metrics privacy.PrivacyPipelineMetrics `json:"metrics"`
}

// ScrubHostTelemetryPayloadReq scrubs PII/secrets and computes k-anonymity + Laplace DP metrics on HostAgent.
type ScrubHostTelemetryPayloadReq struct {
	ScopeID     string  `json:"scope_id"`
	Payload     string  `json:"payload"`
	RawMetric   float64 `json:"raw_metric"`
	CohortCount int     `json:"cohort_count"`
}

// ScrubHostTelemetryPayloadResp returns the signed HMAC-SHA256 RedactionReceipt and updated budget metrics from HostAgent.
type ScrubHostTelemetryPayloadResp struct {
	HostID          string                         `json:"host_id"`
	VerifiedReceipt bool                           `json:"verified_receipt"`
	Receipt         privacy.RedactionReceipt       `json:"receipt"`
	Metrics         privacy.PrivacyPipelineMetrics `json:"metrics"`
}

// MutateHostCRDTStateReq applies a local LWWRegister, ORSet, or PNCounter write on HostAgent's edge CRDT replica.
type MutateHostCRDTStateReq struct {
	EnvID       string                `json:"env_id"`
	Region      string                `json:"region,omitempty"`
	Partitioned *bool                 `json:"partitioned,omitempty"`
	Mutation    *crdt.EdgeMeshMutation `json:"mutation,omitempty"`
}

// MutateHostCRDTStateResp returns the updated CRDT replica status and causal delta batch JSON from HostAgent.
type MutateHostCRDTStateResp struct {
	HostID        string                 `json:"host_id"`
	ReplicaStatus crdt.EdgeReplicaStatus `json:"replica_status"`
	DeltaJSON     string                 `json:"delta_json"`
}

// SyncHostCRDTDeltaReq exchanges causal CRDT DeltaBatches (as JSON) between control-plane/peer replicas and HostAgent.
type SyncHostCRDTDeltaReq struct {
	EnvID            string           `json:"env_id"`
	Region           string           `json:"region,omitempty"`
	InboundDeltaJSON string           `json:"inbound_delta_json,omitempty"`
	CallerClock      crdt.VectorClock `json:"caller_clock,omitempty"`
}

// SyncHostCRDTDeltaResp returns applied operation counts, updated host replica status, and outbound unseen deltas JSON.
type SyncHostCRDTDeltaResp struct {
	HostID            string                 `json:"host_id"`
	AppliedOps        int                    `json:"applied_ops"`
	ReplicaStatus     crdt.EdgeReplicaStatus `json:"replica_status"`
	OutboundDeltaJSON string                 `json:"outbound_delta_json"`
}

// ConfigureHostSandboxProfileReq installs or updates an eBPF/seccomp-style BehavioralSandboxProfile on HostAgent.
type ConfigureHostSandboxProfileReq struct {
	ScopeID           string                            `json:"scope_id"`
	Profile           security.BehavioralSandboxProfile `json:"profile"`
	ReleaseQuarantine bool                              `json:"release_quarantine,omitempty"`
	WorkloadID        string                            `json:"workload_id,omitempty"`
}

// ConfigureHostSandboxProfileResp returns live sandbox capability enforcement and quarantine metrics from HostAgent.
type ConfigureHostSandboxProfileResp struct {
	HostID  string                            `json:"host_id"`
	Metrics security.BehavioralSandboxMetrics `json:"metrics"`
}

// AuditHostSandboxEventReq evaluates a syscall, binary exec, file write, or network connect event on HostAgent.
type AuditHostSandboxEventReq struct {
	ScopeID string                   `json:"scope_id"`
	Event   security.BehavioralEvent `json:"event"`
}

// AuditHostSandboxEventResp returns the behavioral verdict (including auto-quarantine) and live metrics from HostAgent.
type AuditHostSandboxEventResp struct {
	HostID  string                            `json:"host_id"`
	Verdict security.BehavioralVerdict        `json:"verdict"`
	Metrics security.BehavioralSandboxMetrics `json:"metrics"`
}

// StoreHostThresholdShareReq provisions a sealed t-of-n Feldman VSS custodian share onto HostAgent.
type StoreHostThresholdShareReq struct {
	Share mpc.CustodianPrivateShare `json:"share"`
}

// StoreHostThresholdShareResp confirms durable custody of the threshold share on HostAgent.
type StoreHostThresholdShareResp struct {
	HostID      string `json:"host_id"`
	CeremonyID  string `json:"ceremony_id"`
	CustodianID string `json:"custodian_id"`
	Index       int    `json:"index"`
	Stored      bool   `json:"stored"`
}

// EvaluateHostThresholdShareReq requests a zero-knowledge Chaum-Pedersen DLEQ partial evaluation D_i = s_i * Q from HostAgent.
type EvaluateHostThresholdShareReq struct {
	CeremonyID   string `json:"ceremony_id"`
	CustodianID  string `json:"custodian_id,omitempty"`
	ChallengeTag string `json:"challenge_tag"`
}

// EvaluateHostThresholdShareResp returns the DLEQ-verified PartialCeremonyShare without exposing s_i.
type EvaluateHostThresholdShareResp struct {
	HostID  string                   `json:"host_id"`
	Partial mpc.PartialCeremonyShare `json:"partial"`
}

// ExecuteHostWorkflowSagaReq runs a multi-step deployment/provisioning saga with reverse compensation on HostAgent.
type ExecuteHostWorkflowSagaReq struct {
	RunID     string                  `json:"run_id"`
	SagaName  string                  `json:"saga_name"`
	TenantID  string                  `json:"tenant_id"`
	StepsJSON string                  `json:"steps_json"`
}

// ExecuteHostWorkflowSagaResp returns the checkpointed SagaExecutionSummary from HostAgent.
type ExecuteHostWorkflowSagaResp struct {
	HostID  string                        `json:"host_id"`
	Summary workflow.SagaExecutionSummary `json:"summary"`
}

// ReplayHostWorkflowSagaReq deterministically replays a checkpointed saga journal on HostAgent.
type ReplayHostWorkflowSagaReq struct {
	RunID string `json:"run_id"`
}

// IngestHostOLAPLakehouseReq ingests structured or synthetic span telemetry into HostAgent's columnar RLE lakehouse.
type IngestHostOLAPLakehouseReq struct {
	ScopeID        string                     `json:"scope_id"`
	SyntheticCount int                        `json:"synthetic_count,omitempty"`
	Spans          []olap.TelemetrySpanRecord `json:"spans,omitempty"`
}

// IngestHostOLAPLakehouseResp returns compression ratio and zone-map bounds for the newly sealed columnar block.
type IngestHostOLAPLakehouseResp struct {
	HostID string                     `json:"host_id"`
	Block  olap.LakehouseBlockSummary `json:"block"`
}

// QueryHostOLAPLakehouseReq executes a zone-map-pruned vectorized GROUP BY + DDSketch/HLL rollup on HostAgent.
type QueryHostOLAPLakehouseReq struct {
	ScopeID string                    `json:"scope_id"`
	Query   olap.LakehouseRollupQuery `json:"query"`
}

// QueryHostOLAPLakehouseResp returns sub-millisecond vectorized rollup cells and block pruning stats from HostAgent.
type QueryHostOLAPLakehouseResp struct {
	HostID string                     `json:"host_id"`
	Result olap.LakehouseRollupResult `json:"result"`
}

// ============================================================================
// Wave 15 HostAgent RPC Contracts (FHE Blind Metering & WIT Wasm Component Host)
// ============================================================================

// SealHostFHEUsageEnvelopeReq instructs HostAgent to encrypt local host resource counters under the tenant's Paillier modulus N.
type SealHostFHEUsageEnvelopeReq struct {
	TenantID        string `json:"tenant_id"`
	EpochID         string `json:"epoch_id"`
	ModulusNHex     string `json:"modulus_n_hex"`
	BitLen          int    `json:"bit_len"`
	ComputeMinutes  int64  `json:"compute_minutes"`
	EgressGB        int64  `json:"egress_gb"`
	TenThousandReqs int64  `json:"ten_thousand_reqs"`
}

// SealHostFHEUsageEnvelopeResp returns ONLY Paillier Z_{N^2}* ciphertexts without exposing plaintext counters.
type SealHostFHEUsageEnvelopeResp struct {
	HostID   string                         `json:"host_id"`
	Envelope fhe.EncryptedHostUsageEnvelope `json:"envelope"`
}

// DeployHostWasmComponentReq compiles, validates, and snapshots a capability-attenuated Wasm component on HostAgent.
type DeployHostWasmComponentReq struct {
	Spec wasm.WitCapabilitySpec `json:"spec"`
}

// DeployHostWasmComponentResp returns the validated module digest and golden baseline snapshot SHA-256 from HostAgent.
type DeployHostWasmComponentResp struct {
	HostID  string                       `json:"host_id"`
	Summary wasm.ComponentSandboxSummary `json:"summary"`
}

// InvokeHostWasmComponentReq executes an isolated, fuel-metered, WIT-capability-checked Wasm component call on HostAgent.
type InvokeHostWasmComponentReq struct {
	SandboxID string                        `json:"sandbox_id"`
	Input     wasm.ComponentInvocationInput `json:"input"`
}

// InvokeHostWasmComponentResp returns the deterministic execution receipt and updated sandbox summary from HostAgent.
type InvokeHostWasmComponentResp struct {
	HostID  string                          `json:"host_id"`
	Receipt wasm.ComponentInvocationReceipt `json:"receipt"`
	Summary wasm.ComponentSandboxSummary    `json:"summary"`
}

// ============================================================================
// Wave 16 HostAgent RPC Contracts (Erasure Shard Custody & Live Spot Capacity)
// ============================================================================

// StoreHostErasureShardReq writes an erasure-coded data or parity shard onto HostAgent's durable vault store.
type StoreHostErasureShardReq struct {
	VaultID    string `json:"vault_id"`
	ShardIndex int    `json:"shard_index"`
	IsParity   bool   `json:"is_parity"`
	Data       []byte `json:"data"`
	CRC32      uint32 `json:"crc32"`
	SHA256Hex  string `json:"sha256_hex"`
}

// StoreHostErasureShardResp confirms durable shard persistence and CRC32 + SHA-256 verification on HostAgent.
type StoreHostErasureShardResp struct {
	HostID      string `json:"host_id"`
	VaultID     string `json:"vault_id"`
	ShardIndex  int    `json:"shard_index"`
	ByteLength  int    `json:"byte_length"`
	VerifiedCRC bool   `json:"verified_crc"`
	ShardPath   string `json:"shard_path"`
}

// ScrubHostErasureShardReq verifies (and optionally overwrites with healed bytes) an on-disk erasure shard on HostAgent.
type ScrubHostErasureShardReq struct {
	VaultID        string `json:"vault_id"`
	ShardIndex     int    `json:"shard_index"`
	ExpectedSize   int    `json:"expected_size"`
	ExpectedCRC32  uint32 `json:"expected_crc32"`
	ExpectedSHA256 string `json:"expected_sha256"`
	HealData       []byte `json:"heal_data,omitempty"`
}

// ScrubHostErasureShardResp reports live bitrot integrity and optional self-heal restoration on HostAgent.
type ScrubHostErasureShardResp struct {
	HostID      string `json:"host_id"`
	VaultID     string `json:"vault_id"`
	ShardIndex  int    `json:"shard_index"`
	Healthy     bool   `json:"healthy"`
	HealedOnDisk bool  `json:"healed_on_disk"`
	ObservedSHA string `json:"observed_sha256"`
}

// MeasureHostSpotCapacityReq queries live allocatable spot compute capacity on HostAgent.
type MeasureHostSpotCapacityReq struct {
	DefaultZone string `json:"default_zone,omitempty"`
}

// MeasureHostSpotCapacityResp returns live CPU/memory telemetry and suggested spot slot parameters from HostAgent.
type MeasureHostSpotCapacityResp struct {
	HostID           string  `json:"host_id"`
	Zone             string  `json:"zone"`
	CPUCores         int     `json:"cpu_cores"`
	MemoryGB         int     `json:"memory_gb"`
	ActiveProcesses  int     `json:"active_processes"`
	ReserveHourlyUSD float64 `json:"reserve_hourly_usd"`
}

// ============================================================================
// Wave 17 HostAgent RPC Contracts (Transparency Witness & Binary Reproducibility)
// ============================================================================

// SignHostWitnessCheckpointReq asks HostAgent to validate an Ed25519 SignedTreeHead and countersign it as a regional witness.
type SignHostWitnessCheckpointReq struct {
	Region string                `json:"region,omitempty"`
	STH    merkle.SignedTreeHead `json:"sth"`
}

// SignHostWitnessCheckpointResp returns the HostAgent's Ed25519 WitnessCosignature over the SignedTreeHead.
type SignHostWitnessCheckpointResp struct {
	HostID      string                    `json:"host_id"`
	Cosignature merkle.WitnessCosignature `json:"cosignature"`
}

// VerifyHostArtifactReproducibilityReq asks HostAgent to execute dual-pass canonical tar synthesis and ELF/Mach-O symbol checks.
type VerifyHostArtifactReproducibilityReq struct {
	EnvID                  string `json:"env_id,omitempty"`
	ArtifactLabel          string `json:"artifact_label,omitempty"`
	SourcePath             string `json:"source_path,omitempty"`
	RequireStrippedSymbols bool   `json:"require_stripped_symbols"`
	InjectTimestampDrift   bool   `json:"inject_timestamp_drift"`
}

// VerifyHostArtifactReproducibilityResp returns the Ed25519-signed reproducibility attestation receipt from HostAgent.
type VerifyHostArtifactReproducibilityResp struct {
	HostID      string                                 `json:"host_id"`
	ReceiptPath string                                 `json:"receipt_path"`
	Report      sbom.ReproducibilityVerificationReport `json:"report"`
}

// ============================================================================
// Wave 18 HostAgent RPC Contracts (Petri-Net Runbook Verifier & Latency Histogram)
// ============================================================================

// VerifyHostRunbookPetriNetReq asks HostAgent to certify a multi-service runbook Petri-Net against live supervised services.
type VerifyHostRunbookPetriNetReq struct {
	Spec petri.RunbookTopologySpec `json:"spec"`
}

// VerifyHostRunbookPetriNetResp returns the certified Petri-Net liveness/deadlock report and durable host receipt.
type VerifyHostRunbookPetriNetResp struct {
	HostID            string                           `json:"host_id"`
	SupervisedProcs   int                              `json:"supervised_procs"`
	CertPath          string                           `json:"cert_path"`
	Report            petri.RunbookVerificationReport  `json:"report"`
}

// MeasureHostLatencyHistogramReq queries HostAgent for live edge latency histogram counts across canonical bins.
type MeasureHostLatencyHistogramReq struct {
	EnvID string `json:"env_id,omitempty"`
}

// MeasureHostLatencyHistogramResp returns HostAgent's observed baseline latency bin counts.
type MeasureHostLatencyHistogramResp struct {
	HostID         string    `json:"host_id"`
	ActiveProcs    int       `json:"active_procs"`
	InFlightEdge   int64     `json:"in_flight_edge"`
	BaselineCounts []float64 `json:"baseline_counts"`
}

// ============================================================================
// Wave 19 HostAgent RPC Contracts (Streaming DDoS Sketches & Garbled SLA Circuit)
// ============================================================================

// InspectHostDDoSSketchWindowReq asks HostAgent to execute sub-linear Count-Min / HyperLogLog / AMS / TDigest DDoS analysis.
type InspectHostDDoSSketchWindowReq struct {
	Spec sketch.DDoSSketchTelemetrySpec `json:"spec"`
}

// InspectHostDDoSSketchWindowResp returns HostAgent's sub-linear DDoS sketch report and host process telemetry.
type InspectHostDDoSSketchWindowResp struct {
	HostID          string                           `json:"host_id"`
	SupervisedProcs int                              `json:"supervised_procs"`
	ReceiptPath     string                           `json:"receipt_path"`
	Report          sketch.DDoSSketchTelemetryReport `json:"report"`
}

// VerifyHostGarbledSLACircuitReq asks HostAgent to co-evaluate a Yao Garbled Circuit SLA Reserve-Price auction.
type VerifyHostGarbledSLACircuitReq struct {
	Spec garbled.SLAReserveAuctionSpec `json:"spec"`
}

// VerifyHostGarbledSLACircuitResp returns the authenticated garbled circuit clearing report from HostAgent.
type VerifyHostGarbledSLACircuitResp struct {
	HostID      string                          `json:"host_id"`
	ReceiptPath string                          `json:"receipt_path"`
	Report      garbled.SLAReserveAuctionReport `json:"report"`
}

// ============================================================================
// Wave 20 HostAgent RPC Contracts (Timed Automata Lease & Session Fidelity)
// ============================================================================

// VerifyHostTimedLeaseAutomatonReq asks HostAgent to verify lease/heartbeat/fencing DBM clock zones.
type VerifyHostTimedLeaseAutomatonReq struct {
	Spec timedauto.LeaseFencingProtocolSpec `json:"spec"`
}

// VerifyHostTimedLeaseAutomatonResp returns HostAgent's timed automaton reachability report and durable receipt.
type VerifyHostTimedLeaseAutomatonResp struct {
	HostID          string                                    `json:"host_id"`
	SupervisedProcs int                                       `json:"supervised_procs"`
	ReceiptPath     string                                    `json:"receipt_path"`
	Report          timedauto.LeaseFencingVerificationReport  `json:"report"`
}

// VerifyHostCutoverSessionFidelityReq asks HostAgent to check multiparty cutover session projection and duality.
type VerifyHostCutoverSessionFidelityReq struct {
	Spec sessiontype.CutoverProtocolSpec `json:"spec"`
}

// VerifyHostCutoverSessionFidelityResp returns HostAgent's multiparty session type and linear fencing check report.
type VerifyHostCutoverSessionFidelityResp struct {
	HostID      string                                    `json:"host_id"`
	ReceiptPath string                                    `json:"receipt_path"`
	Report      sessiontype.CutoverProtocolFidelityReport `json:"report"`
}

// ============================================================================
// Wave 21 HostAgent RPC Contracts (dL Hybrid Safety & Separation Logic Frames)
// ============================================================================

// VerifyHostDDLHybridSafetyReq asks HostAgent to certify dL thermal/power hybrid ODE safety.
type VerifyHostDDLHybridSafetyReq struct {
	Spec ddl.HybridThermalSafetySpec `json:"spec"`
}

// VerifyHostDDLHybridSafetyResp returns HostAgent's dL hybrid invariant report and durable receipt.
type VerifyHostDDLHybridSafetyResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          ddl.HybridSafetyProofReport `json:"report"`
}

// VerifyHostSepLogicFrameReq asks HostAgent to certify Separation Logic disjoint resource frames.
type VerifyHostSepLogicFrameReq struct {
	Spec seplogic.WorkloadSeparationSpec `json:"spec"`
}

// VerifyHostSepLogicFrameResp returns HostAgent's Separation Logic heap-frame report and durable receipt.
type VerifyHostSepLogicFrameResp struct {
	HostID      string                         `json:"host_id"`
	ReceiptPath string                         `json:"receipt_path"`
	Report      seplogic.SeparationProofReport `json:"report"`
}

// ============================================================================
// Wave 22 HostAgent RPC Contracts (CBF-CLF-QP Safety Filter & Rely-Guarantee)
// ============================================================================

// EvaluateHostCBFSafetyFilterReq asks HostAgent to project nominal actuation through a real-time CBF-CLF-QP.
type EvaluateHostCBFSafetyFilterReq struct {
	Spec cbf.HostCBFSafetySpec `json:"spec"`
}

// EvaluateHostCBFSafetyFilterResp returns HostAgent's KKT-verified CBF-CLF-QP projection and receipt.
type EvaluateHostCBFSafetyFilterResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          cbf.HostCBFSafetyReport   `json:"report"`
}

// VerifyHostRelyGuaranteeReq asks HostAgent to verify compositional Rely-Guarantee non-interference.
type VerifyHostRelyGuaranteeReq struct {
	Spec relyguarantee.RelyGuaranteeSpec `json:"spec"`
}

// VerifyHostRelyGuaranteeResp returns HostAgent's Rely-Guarantee & CKA exchange verification report.
type VerifyHostRelyGuaranteeResp struct {
	HostID      string                              `json:"host_id"`
	ReceiptPath string                              `json:"receipt_path"`
	Report      relyguarantee.RelyGuaranteeReport   `json:"report"`
}

// ============================================================================
// Wave 23 HostAgent RPC Contracts (Receding-Horizon MPC & MPST Choreography)
// ============================================================================

// OptimizeHostRHMPCReq asks HostAgent to compute a Receding-Horizon Riccati+ADMM trajectory.
type OptimizeHostRHMPCReq struct {
	Spec rhmpc.HostMPCSpec `json:"spec"`
}

// OptimizeHostRHMPCResp returns HostAgent's receding-horizon MPC trajectory report and receipt.
type OptimizeHostRHMPCResp struct {
	HostID          string              `json:"host_id"`
	SupervisedProcs int                 `json:"supervised_procs"`
	ReceiptPath     string              `json:"receipt_path"`
	Report          rhmpc.HostMPCReport `json:"report"`
}

// CompileHostChoreographyReq asks HostAgent to project & model-check a multiparty choreography.
type CompileHostChoreographyReq struct {
	Spec choreography.ChoreographySpec `json:"spec"`
}

// CompileHostChoreographyResp returns HostAgent's projected CFSMs & asynchronous FIFO check.
type CompileHostChoreographyResp struct {
	HostID      string                          `json:"host_id"`
	ReceiptPath string                          `json:"receipt_path"`
	Report      choreography.ChoreographyReport `json:"report"`
}

// ============================================================================
// Wave 24 HostAgent RPC Contracts (H-Infinity Minimax Disturbance Controller)
// ============================================================================

// SynthesizeHostHInfinityReq asks HostAgent to synthesize a minimax H-infinity GARE controller.
type SynthesizeHostHInfinityReq struct {
	Spec hinfinity.HostHInfinitySpec `json:"spec"`
}

// SynthesizeHostHInfinityResp returns HostAgent's GARE minimax synthesis report and receipt.
type SynthesizeHostHInfinityResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          hinfinity.HostHInfinityReport `json:"report"`
}

// ============================================================================
// Wave 25 HostAgent RPC Contracts (HJI Differential-Game Reachability Tube)
// ============================================================================

// VerifyHostHJIReachabilityReq asks HostAgent to solve the upwind Lax-Friedrichs HJI PDE.
type VerifyHostHJIReachabilityReq struct {
	Spec hjireach.HostHJISpec `json:"spec"`
}

// VerifyHostHJIReachabilityResp returns HostAgent's backward reachability tube proof and receipt.
type VerifyHostHJIReachabilityResp struct {
	HostID          string                 `json:"host_id"`
	SupervisedProcs int                    `json:"supervised_procs"`
	ReceiptPath     string                 `json:"receipt_path"`
	Report          hjireach.HostHJIReport `json:"report"`
}

// ============================================================================
// Wave 26 HostAgent RPC Contracts (Asymmetric Byzantine Quorum B^3 Verifier)
// ============================================================================

// VerifyHostByzantineQuorumReq asks HostAgent to verify Cachin-Tackmann B^3 quorum intersection.
type VerifyHostByzantineQuorumReq struct {
	Spec byzquorum.AsymmetricQuorumSpec `json:"spec"`
}

// VerifyHostByzantineQuorumResp returns HostAgent's asymmetric quorum report and receipt.
type VerifyHostByzantineQuorumResp struct {
	HostID          string                           `json:"host_id"`
	SupervisedProcs int                              `json:"supervised_procs"`
	ReceiptPath     string                           `json:"receipt_path"`
	Report          byzquorum.AsymmetricQuorumReport `json:"report"`
}

// ============================================================================
// Wave 27 HostAgent RPC Contracts (Ramadge-Wonham Supervisory Control)
// ============================================================================

// SynthesizeHostRamadgeSupervisorReq asks HostAgent to compute sup C(K,G) for a rollout plant.
type SynthesizeHostRamadgeSupervisorReq struct {
	Spec ramadge.PlantSpec `json:"spec"`
}

// SynthesizeHostRamadgeSupervisorResp returns HostAgent's supremal supervisor report and receipt.
type SynthesizeHostRamadgeSupervisorResp struct {
	HostID          string                   `json:"host_id"`
	SupervisedProcs int                      `json:"supervised_procs"`
	ReceiptPath     string                   `json:"receipt_path"`
	Report          ramadge.SupervisorReport `json:"report"`
}

// ============================================================================
// Wave 28 HostAgent RPC Contracts (PRISM PCTL MDP & Hawkes Cascade Forecaster)
// ============================================================================

// VerifyHostPRISMMDPReq asks HostAgent to model-check a bounded PCTL MDP specification.
type VerifyHostPRISMMDPReq struct {
	Spec prismmdp.MDPSpec `json:"spec"`
}

// VerifyHostPRISMMDPResp returns HostAgent's Bellman minimax PCTL report and receipt.
type VerifyHostPRISMMDPResp struct {
	HostID          string             `json:"host_id"`
	SupervisedProcs int                `json:"supervised_procs"`
	ReceiptPath     string             `json:"receipt_path"`
	Report          prismmdp.MDPReport `json:"report"`
}

// AnalyzeHostHawkesCascadeReq asks HostAgent to evaluate multivariate Hawkes spectral stability.
type AnalyzeHostHawkesCascadeReq struct {
	Spec hawkesproc.HawkesSpec `json:"spec"`
}

// AnalyzeHostHawkesCascadeResp returns HostAgent's Perron-Frobenius Hawkes report and receipt.
type AnalyzeHostHawkesCascadeResp struct {
	HostID          string                         `json:"host_id"`
	SupervisedProcs int                            `json:"supervised_procs"`
	ReceiptPath     string                         `json:"receipt_path"`
	Report          hawkesproc.HawkesCascadeReport `json:"report"`
}

// ============================================================================
// Wave 29 HostAgent RPC Contracts (Mean-Field Game & SNC MGF Delay Certifier)
// ============================================================================

// SolveHostMeanFieldEquilibriumReq asks HostAgent to solve a coupled Fokker-Planck-HJB Mean-Field Game.
type SolveHostMeanFieldEquilibriumReq struct {
	Spec meanfield.MeanFieldSpec `json:"spec"`
}

// SolveHostMeanFieldEquilibriumResp returns HostAgent's damped Mann MFNE report and receipt.
type SolveHostMeanFieldEquilibriumResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          meanfield.MeanFieldReport `json:"report"`
}

// CertifyHostSNCDelayBoundReq asks HostAgent to optimize Chernoff theta* over the MGF stability cone.
type CertifyHostSNCDelayBoundReq struct {
	Spec sncbounds.SNCSpec `json:"spec"`
}

// CertifyHostSNCDelayBoundResp returns HostAgent's non-asymptotic SNC MGF delay/backlog report and receipt.
type CertifyHostSNCDelayBoundResp struct {
	HostID          string              `json:"host_id"`
	SupervisedProcs int                 `json:"supervised_procs"`
	ReceiptPath     string              `json:"receipt_path"`
	Report          sncbounds.SNCReport `json:"report"`
}

// ============================================================================
// Wave 30 HostAgent RPC Contracts (Zonotope Reachability & POMDP PBVI Planner)
// ============================================================================

// VerifyHostZonotopeReachabilityReq asks HostAgent to propagate a Girard-reduced affine zonotope tube.
type VerifyHostZonotopeReachabilityReq struct {
	Spec zonotope.ZonotopeSpec `json:"spec"`
}

// VerifyHostZonotopeReachabilityResp returns HostAgent's zonotope support-function safety report and receipt.
type VerifyHostZonotopeReachabilityResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          zonotope.ZonotopeReport `json:"report"`
}

// PlanHostPOMDPCanaryReq asks HostAgent to solve a PBVI belief-simplex POMDP canary policy.
type PlanHostPOMDPCanaryReq struct {
	Spec pomdp.POMDPSpec `json:"spec"`
}

// PlanHostPOMDPCanaryResp returns HostAgent's PBVI alpha-vector canary plan and receipt.
type PlanHostPOMDPCanaryResp struct {
	HostID          string            `json:"host_id"`
	SupervisedProcs int               `json:"supervised_procs"`
	ReceiptPath     string            `json:"receipt_path"`
	Report          pomdp.POMDPReport `json:"report"`
}

// ============================================================================
// Wave 31 HostAgent RPC Contracts (Max-Plus TEG & Altman CMDP Controller)
// ============================================================================

// AnalyzeHostTropicalEventGraphReq asks HostAgent to analyze a (max, +) Timed Event-Graph.
type AnalyzeHostTropicalEventGraphReq struct {
	Spec maxplus.MaxPlusSpec `json:"spec"`
}

// AnalyzeHostTropicalEventGraphResp returns HostAgent's Karp cycle-mean & Kleene-star TEG report.
type AnalyzeHostTropicalEventGraphResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          maxplus.MaxPlusReport `json:"report"`
}

// SolveHostCMDPControllerReq asks HostAgent to solve an Altman occupation-measure CMDP.
type SolveHostCMDPControllerReq struct {
	Spec cmdp.CMDPSpec `json:"spec"`
}

// SolveHostCMDPControllerResp returns HostAgent's primal-dual CMDP controller report and receipt.
type SolveHostCMDPControllerResp struct {
	HostID          string          `json:"host_id"`
	SupervisedProcs int             `json:"supervised_procs"`
	ReceiptPath     string          `json:"receipt_path"`
	Report          cmdp.CMDPReport `json:"report"`
}

// ============================================================================
// Wave 32 HostAgent RPC Contracts (Lyapunov Drift-Penalty & Zielonka Parity Game)
// ============================================================================

// EvaluateHostDriftPenaltyReq asks HostAgent to evaluate Neely's Drift-Plus-Penalty controller.
type EvaluateHostDriftPenaltyReq struct {
	Spec driftpenalty.DriftPenaltySpec `json:"spec"`
}

// EvaluateHostDriftPenaltyResp returns HostAgent's Drift-Plus-Penalty stability report.
type EvaluateHostDriftPenaltyResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          driftpenalty.DriftPenaltyReport `json:"report"`
}

// SynthesizeHostParityGameReq asks HostAgent to synthesize a Zielonka parity-game reactive controller.
type SynthesizeHostParityGameReq struct {
	Spec paritygame.ParityGameSpec `json:"spec"`
}

// SynthesizeHostParityGameResp returns HostAgent's memoryless parity-game controller synthesis proof.
type SynthesizeHostParityGameResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          paritygame.ParityGameReport `json:"report"`
}

// ============================================================================
// Wave 33 HostAgent RPC Contracts (Zwick-Paterson MeanPayoff & Lohner IntervalODE)
// ============================================================================

// SynthesizeHostMeanPayoffReq asks HostAgent to solve a quantitative Mean-Payoff Game.
type SynthesizeHostMeanPayoffReq struct {
	Spec meanpayoff.MeanPayoffSpec `json:"spec"`
}

// SynthesizeHostMeanPayoffResp returns HostAgent's Zwick-Paterson mean-payoff report.
type SynthesizeHostMeanPayoffResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          meanpayoff.MeanPayoffReport `json:"report"`
}

// VerifyHostIntervalODEReq asks HostAgent to propagate a Lohner QR Interval ODE flowpipe.
type VerifyHostIntervalODEReq struct {
	Spec intervalode.IntervalODESpec `json:"spec"`
}

// VerifyHostIntervalODEResp returns HostAgent's validated Picard-Lindelof & Lohner QR flowpipe report.
type VerifyHostIntervalODEResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          intervalode.IntervalODEReport `json:"report"`
}

// ============================================================================
// Wave 34 HostAgent RPC Contracts (Dantzig-Wolfe Column Gen & Aumann CEP)
// ============================================================================

// OptimizeHostDantzigWolfeReq asks HostAgent to solve a 2D Dantzig-Wolfe column-generation packing instance.
type OptimizeHostDantzigWolfeReq struct {
	Spec dantzigwolfe.DantzigWolfeSpec `json:"spec"`
}

// OptimizeHostDantzigWolfeResp returns HostAgent's delayed column-generation & Farley bound report.
type OptimizeHostDantzigWolfeResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          dantzigwolfe.DantzigWolfeReport `json:"report"`
}

// CoordinateHostAumannCEPReq asks HostAgent to synthesize a multi-tenant Aumann correlated equilibrium.
type CoordinateHostAumannCEPReq struct {
	Spec aumanncep.AumannCEPSpec `json:"spec"`
}

// CoordinateHostAumannCEPResp returns HostAgent's correlated equilibrium & Hart-Mas-Colell swap-regret report.
type CoordinateHostAumannCEPResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          aumanncep.AumannCEPReport `json:"report"`
}

// ============================================================================
// Wave 35 HostAgent RPC Contracts (Land-Doig BranchBound & Pontryagin PMP)
// ============================================================================

// SolveHostBranchBoundReq asks HostAgent to solve a 0-1 MILP placement problem via Branch-and-Bound.
type SolveHostBranchBoundReq struct {
	Spec branchbound.BranchBoundSpec `json:"spec"`
}

// SolveHostBranchBoundResp returns HostAgent's Land-Doig Branch-and-Bound zero-gap report.
type SolveHostBranchBoundResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          branchbound.BranchBoundReport `json:"report"`
}

// SynthesizeHostPontryaginReq asks HostAgent to solve a Pontryagin Maximum Principle TPBVP autoscaling problem.
type SynthesizeHostPontryaginReq struct {
	Spec pontryagin.PontryaginSpec `json:"spec"`
}

// SynthesizeHostPontryaginResp returns HostAgent's Hamiltonian state-costate TPBVP synthesis report.
type SynthesizeHostPontryaginResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          pontryagin.PontryaginReport `json:"report"`
}

// ============================================================================
// Wave 36 HostAgent RPC Contracts (Gittins/Whittle Bandit & Birkhoff-von Neumann Switch)
// ============================================================================

// ScheduleHostGittinsIndexReq asks HostAgent to solve a Gittins & Whittle Restless Bandit canary schedule.
type ScheduleHostGittinsIndexReq struct {
	Spec gittinsindex.GittinsIndexSpec `json:"spec"`
}

// ScheduleHostGittinsIndexResp returns HostAgent's Gittins/Whittle restless bandit report.
type ScheduleHostGittinsIndexResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          gittinsindex.GittinsIndexReport `json:"report"`
}

// DecomposeHostBirkhoffSwitchReq asks HostAgent to compute a Birkhoff-von Neumann crossbar decomposition.
type DecomposeHostBirkhoffSwitchReq struct {
	Spec birkhoffvon.BirkhoffSwitchSpec `json:"spec"`
}

// DecomposeHostBirkhoffSwitchResp returns HostAgent's exact doubly-stochastic permutation schedule report.
type DecomposeHostBirkhoffSwitchResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          birkhoffvon.BirkhoffSwitchReport `json:"report"`
}

// ============================================================================
// Wave 37 HostAgent RPC Contracts (Kuhn-Munkres Hungarian & Lagrangian Dual)
// ============================================================================

// SolveHostHungarianAssignmentReq asks HostAgent to solve an O(n^3) Kuhn-Munkres bipartite assignment.
type SolveHostHungarianAssignmentReq struct {
	Spec hungarian.HungarianSpec `json:"spec"`
}

// SolveHostHungarianAssignmentResp returns HostAgent's Kuhn-Munkres primal-dual zero-gap report.
type SolveHostHungarianAssignmentResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          hungarian.HungarianReport `json:"report"`
}

// OptimizeHostLagrangianDualReq asks HostAgent to solve a coupled multi-region Lagrangian dual problem.
type OptimizeHostLagrangianDualReq struct {
	Spec lagrangiandual.LagrangianDualSpec `json:"spec"`
}

// OptimizeHostLagrangianDualResp returns HostAgent's coupled Lagrangian strong-duality report.
type OptimizeHostLagrangianDualResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          lagrangiandual.LagrangianDualReport `json:"report"`
}

// ============================================================================
// Wave 38 HostAgent RPC Contracts (ADMM Convex Consensus & Edmonds-Karp MinCut)
// ============================================================================

// SolveHostADMMConvexReq asks HostAgent to solve an ADMM multi-tenant power/IOPS sharing plan.
type SolveHostADMMConvexReq struct {
	Spec admmconvex.ADMMConvexSpec `json:"spec"`
}

// SolveHostADMMConvexResp returns HostAgent's ADMM primal-dual consensus report.
type SolveHostADMMConvexResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          admmconvex.ADMMConvexReport `json:"report"`
}

// CertifyHostEdmondsKarpMaxFlowReq asks HostAgent to certify Max-Flow = Min-Cut strong duality.
type CertifyHostEdmondsKarpMaxFlowReq struct {
	Spec edmondskarp.EdmondsKarpSpec `json:"spec"`
}

// CertifyHostEdmondsKarpMaxFlowResp returns HostAgent's Edmonds-Karp & Dinic s-t min-cut report.
type CertifyHostEdmondsKarpMaxFlowResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          edmondskarp.EdmondsKarpReport `json:"report"`
}

// ============================================================================
// Wave 39 HostAgent RPC Contracts (Bellman-Ford Negative-Cycle & Tarjan SCC/2-SAT)
// ============================================================================

// DetectHostBellmanFordCycleReq asks HostAgent to run Bellman-Ford + Karp min-mean-cycle verification.
type DetectHostBellmanFordCycleReq struct {
	Spec bellmanford.BellmanFordSpec `json:"spec"`
}

// DetectHostBellmanFordCycleResp returns HostAgent's Bellman-Ford potential/cycle report.
type DetectHostBellmanFordCycleResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          bellmanford.BellmanFordReport `json:"report"`
}

// CondenseHostTarjanSCCReq asks HostAgent to run Tarjan O(V+E) SCC condensation + 2-SAT verification.
type CondenseHostTarjanSCCReq struct {
	Spec tarjanscc.TarjanSCCSpec `json:"spec"`
}

// CondenseHostTarjanSCCResp returns HostAgent's Tarjan SCC quotient DAG & 2-SAT report.
type CondenseHostTarjanSCCResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          tarjanscc.TarjanSCCReport `json:"report"`
}

// ============================================================================
// Wave 40 HostAgent RPC Contracts (Floyd-Warshall Closure & Boruvka MST Forest)
// ============================================================================

// ComputeHostFloydWarshallClosureReq asks HostAgent to compute all-pairs tropical closure.
type ComputeHostFloydWarshallClosureReq struct {
	Spec floydwarshall.FloydWarshallSpec `json:"spec"`
}

// ComputeHostFloydWarshallClosureResp returns HostAgent's Floyd-Warshall tropical closure report.
type ComputeHostFloydWarshallClosureResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          floydwarshall.FloydWarshallReport `json:"report"`
}

// SynthesizeHostBoruvkaForestReq asks HostAgent to synthesize a Boruvka-Sollin parallel MST forest.
type SynthesizeHostBoruvkaForestReq struct {
	Spec boruvka.BoruvkaSpec `json:"spec"`
}

// SynthesizeHostBoruvkaForestResp returns HostAgent's Boruvka MST & cut-optimality report.
type SynthesizeHostBoruvkaForestResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          boruvka.BoruvkaReport `json:"report"`
}

// ============================================================================
// Wave 41 HostAgent RPC Contracts (A* Failover Planner & Kruskal Matroid Basis)
// ============================================================================

// PlanHostAStarFailoverReq asks HostAgent to plan a consistent-heuristic A* failover path.
type PlanHostAStarFailoverReq struct {
	Spec astar.AStarSpec `json:"spec"`
}

// PlanHostAStarFailoverResp returns HostAgent's A* admissibility & consistency report.
type PlanHostAStarFailoverResp struct {
	HostID          string            `json:"host_id"`
	SupervisedProcs int               `json:"supervised_procs"`
	ReceiptPath     string            `json:"receipt_path"`
	Report          astar.AStarReport `json:"report"`
}

// CertifyHostKruskalMatroidReq asks HostAgent to certify a Kruskal graphic-matroid basis.
type CertifyHostKruskalMatroidReq struct {
	Spec kruskal.KruskalSpec `json:"spec"`
}

// CertifyHostKruskalMatroidResp returns HostAgent's Kruskal matroid & Betti-1 cycle report.
type CertifyHostKruskalMatroidResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          kruskal.KruskalReport `json:"report"`
}

// ============================================================================
// Wave 42 HostAgent RPC Contracts (Dijkstra Shortest-Path Tree & Prim Broadcast MST)
// ============================================================================

// CertifyHostDijkstraShortestTreeReq asks HostAgent to certify a Pairing-Heap Dijkstra shortest-path arborescence.
type CertifyHostDijkstraShortestTreeReq struct {
	Spec dijkstra.DijkstraSpec `json:"spec"`
}

// CertifyHostDijkstraShortestTreeResp returns HostAgent's Dijkstra arborescence & LP dual report.
type CertifyHostDijkstraShortestTreeResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          dijkstra.DijkstraReport `json:"report"`
}

// SynthesizeHostPrimBroadcastTreeReq asks HostAgent to synthesize a Prim-Jarnik priority-cut broadcast MST.
type SynthesizeHostPrimBroadcastTreeReq struct {
	Spec prim.PrimSpec `json:"spec"`
}

// SynthesizeHostPrimBroadcastTreeResp returns HostAgent's Prim MST & minimax bottleneck report.
type SynthesizeHostPrimBroadcastTreeResp struct {
	HostID          string          `json:"host_id"`
	SupervisedProcs int             `json:"supervised_procs"`
	ReceiptPath     string          `json:"receipt_path"`
	Report          prim.PrimReport `json:"report"`
}

// ============================================================================
// Wave 43 HostAgent RPC Contracts (Simplex Placement & PageRank Centrality)
// ============================================================================

// CertifyHostSimplexPlacementReq asks HostAgent to certify a Two-Phase Revised Simplex placement LP.
type CertifyHostSimplexPlacementReq struct {
	Spec simplex.SimplexSpec `json:"spec"`
}

// CertifyHostSimplexPlacementResp returns HostAgent's Simplex vertex & Farkas/Bland report.
type CertifyHostSimplexPlacementResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          simplex.SimplexReport `json:"report"`
}

// AuditHostPageRankCentralityReq asks HostAgent to audit service-mesh PageRank centrality.
type AuditHostPageRankCentralityReq struct {
	Spec pagerank.PageRankSpec `json:"spec"`
}

// AuditHostPageRankCentralityResp returns HostAgent's Perron-Frobenius PageRank centrality report.
type AuditHostPageRankCentralityResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          pagerank.PageRankReport `json:"report"`
}

// ============================================================================
// Wave 44 HostAgent RPC Contracts (Cholesky Inertia & Ford-Fulkerson Scaling)
// ============================================================================

// CertifyHostCholeskyInertiaReq asks HostAgent to certify Banachiewicz-Cholesky L*L^T & Sylvester inertia.
type CertifyHostCholeskyInertiaReq struct {
	Spec cholesky.CholeskySpec `json:"spec"`
}

// CertifyHostCholeskyInertiaResp returns HostAgent's Cholesky SPD & Sylvester inertia report.
type CertifyHostCholeskyInertiaResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          cholesky.CholeskyReport `json:"report"`
}

// CertifyHostFordFulkersonScalingFlowReq asks HostAgent to certify Gabow Delta-scaling max-flow & min-cut.
type CertifyHostFordFulkersonScalingFlowReq struct {
	Spec fordfulkerson.FordFulkersonSpec `json:"spec"`
}

// CertifyHostFordFulkersonScalingFlowResp returns HostAgent's Gabow Delta-scaling max-flow & min-cut report.
type CertifyHostFordFulkersonScalingFlowResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          fordfulkerson.FordFulkersonReport `json:"report"`
}

// ============================================================================
// Wave 45 HostAgent RPC Contracts (Edmonds Blossom & Johnson APSP)
// ============================================================================

// CertifyHostEdmondsBlossomMatchingReq asks HostAgent to certify Edmonds shrinking-blossom failover matching.
type CertifyHostEdmondsBlossomMatchingReq struct {
	Spec edmondsblossom.EdmondsBlossomSpec `json:"spec"`
}

// CertifyHostEdmondsBlossomMatchingResp returns HostAgent's Edmonds blossom & Tutte-Berge report.
type CertifyHostEdmondsBlossomMatchingResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          edmondsblossom.EdmondsBlossomReport `json:"report"`
}

// CertifyHostJohnsonsAPSPReq asks HostAgent to certify Johnson potential-reweighted all-pairs shortest paths.
type CertifyHostJohnsonsAPSPReq struct {
	Spec johnsonsapsp.JohnsonsAPSPSpec `json:"spec"`
}

// CertifyHostJohnsonsAPSPResp returns HostAgent's Johnson APSP report.
type CertifyHostJohnsonsAPSPResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          johnsonsapsp.JohnsonsAPSPReport `json:"report"`
}

// ============================================================================
// Wave 46 HostAgent RPC Contracts (Kuhn-Munkres Bijection & Graham Scan Hull)
// ============================================================================

// CertifyHostKuhnMunkresAssignmentReq asks HostAgent to certify Kuhn-Munkres O(n^3) primal-dual assignment.
type CertifyHostKuhnMunkresAssignmentReq struct {
	Spec kuhnmunkres.KuhnMunkresSpec `json:"spec"`
}

// CertifyHostKuhnMunkresAssignmentResp returns HostAgent's Kuhn-Munkres primal-dual assignment report.
type CertifyHostKuhnMunkresAssignmentResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          kuhnmunkres.KuhnMunkresReport `json:"report"`
}

// CertifyHostGrahamScanHullReq asks HostAgent to certify Graham Scan CCW convex hull & Pareto frontier.
type CertifyHostGrahamScanHullReq struct {
	Spec grahamscan.GrahamScanSpec `json:"spec"`
}

// CertifyHostGrahamScanHullResp returns HostAgent's Graham Scan convex hull & Pareto envelope report.
type CertifyHostGrahamScanHullResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          grahamscan.GrahamScanReport `json:"report"`
}

// ============================================================================
// Wave 47 HostAgent RPC Contracts (Tarjan Bridge & Stoer-Wagner/Karger Min-Cut)
// ============================================================================

// CertifyHostTarjanBridgeResilienceReq asks HostAgent to certify Tarjan O(V + E) lowlink SPOF & bridges.
type CertifyHostTarjanBridgeResilienceReq struct {
	Spec tarjanbridge.TarjanBridgeSpec `json:"spec"`
}

// CertifyHostTarjanBridgeResilienceResp returns HostAgent's Tarjan lowlink bridge & 2-ECC report.
type CertifyHostTarjanBridgeResilienceResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          tarjanbridge.TarjanBridgeReport `json:"report"`
}

// CertifyHostGlobalMinCutReq asks HostAgent to certify Stoer-Wagner + Karger-Stein global minimum cut.
type CertifyHostGlobalMinCutReq struct {
	Spec kargermincut.KargerMinCutSpec `json:"spec"`
}

// CertifyHostGlobalMinCutResp returns HostAgent's Stoer-Wagner + Karger-Stein global min-cut report.
type CertifyHostGlobalMinCutResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          kargermincut.KargerMinCutReport `json:"report"`
}

// ============================================================================
// Wave 48 HostAgent RPC Contracts (Kosaraju-Sharir SCC & Jarvis March Hull)
// ============================================================================

// CertifyHostKosarajuSCCReq asks HostAgent to certify Kosaraju-Sharir two-pass transpose-DFS SCCs.
type CertifyHostKosarajuSCCReq struct {
	Spec kosarajuscc.KosarajuSCCSpec `json:"spec"`
}

// CertifyHostKosarajuSCCResp returns HostAgent's Kosaraju-Sharir SCC & condensation DAG report.
type CertifyHostKosarajuSCCResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          kosarajuscc.KosarajuSCCReport `json:"report"`
}

// CertifyHostJarvisMarchHullReq asks HostAgent to certify O(nh) Jarvis March gift-wrapping peering hull.
type CertifyHostJarvisMarchHullReq struct {
	Spec jarvismarch.JarvisMarchSpec `json:"spec"`
}

// CertifyHostJarvisMarchHullResp returns HostAgent's Jarvis March O(nh) gift-wrapping hull report.
type CertifyHostJarvisMarchHullResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          jarvismarch.JarvisMarchReport `json:"report"`
}

// ============================================================================
// Wave 49 HostAgent RPC Contracts (Chu-Liu/Edmonds Branching & Monotone Chain)
// ============================================================================

// CertifyHostEdmondsBranchingReq asks HostAgent to certify Chu-Liu / Edmonds minimum spanning arborescence.
type CertifyHostEdmondsBranchingReq struct {
	Spec edmondsbranching.EdmondsBranchingSpec `json:"spec"`
}

// CertifyHostEdmondsBranchingResp returns HostAgent's Chu-Liu / Edmonds arborescence report.
type CertifyHostEdmondsBranchingResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          edmondsbranching.EdmondsBranchingReport `json:"report"`
}

// CertifyHostMonotoneChainEnvelopeReq asks HostAgent to certify Andrew's O(n log n) Monotone Chain envelope.
type CertifyHostMonotoneChainEnvelopeReq struct {
	Spec monotonechain.MonotoneChainSpec `json:"spec"`
}

// CertifyHostMonotoneChainEnvelopeResp returns HostAgent's Andrew Monotone Chain envelope report.
type CertifyHostMonotoneChainEnvelopeResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          monotonechain.MonotoneChainReport `json:"report"`
}

// ============================================================================
// Wave 50 HostAgent RPC Contracts (Gabow Two-Stack SCC & Chan O(n log h) Hull)
// ============================================================================

// CertifyHostGabowSCCReq asks HostAgent to certify Gabow path-based two-stack SCCs.
type CertifyHostGabowSCCReq struct {
	Spec gabowscc.GabowSCCSpec `json:"spec"`
}

// CertifyHostGabowSCCResp returns HostAgent's Gabow two-stack SCC report.
type CertifyHostGabowSCCResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          gabowscc.GabowSCCReport `json:"report"`
}

// CertifyHostChanHullReq asks HostAgent to certify Timothy Chan's O(n log h) shattered-subhull envelope.
type CertifyHostChanHullReq struct {
	Spec chanhull.ChanHullSpec `json:"spec"`
}

// CertifyHostChanHullResp returns HostAgent's Chan O(n log h) shattered-subhull report.
type CertifyHostChanHullResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          chanhull.ChanHullReport `json:"report"`
}

// ============================================================================
// Wave 51 HostAgent RPC Contracts (Tarjan Offline LCA & Kirkpatrick-Seidel Hull)
// ============================================================================

// CertifyHostTarjanLCAReq asks HostAgent to certify Tarjan offline Union-Find LCA & blast containment.
type CertifyHostTarjanLCAReq struct {
	Spec tarjanlca.TarjanLCASpec `json:"spec"`
}

// CertifyHostTarjanLCAResp returns HostAgent's Tarjan offline LCA report.
type CertifyHostTarjanLCAResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          tarjanlca.TarjanLCAReport `json:"report"`
}

// CertifyHostKirkpatrickSeidelReq asks HostAgent to certify Kirkpatrick-Seidel O(n log h) bridge hull.
type CertifyHostKirkpatrickSeidelReq struct {
	Spec kirkpatrickseidel.KirkpatrickSeidelSpec `json:"spec"`
}

// CertifyHostKirkpatrickSeidelResp returns HostAgent's Kirkpatrick-Seidel O(n log h) bridge hull report.
type CertifyHostKirkpatrickSeidelResp struct {
	HostID          string                                    `json:"host_id"`
	SupervisedProcs int                                       `json:"supervised_procs"`
	ReceiptPath     string                                    `json:"receipt_path"`
	Report          kirkpatrickseidel.KirkpatrickSeidelReport `json:"report"`
}

// ============================================================================
// Wave 52 HostAgent RPC Contracts (Hopcroft-Tarjan Biconnected & Quickhull)
// ============================================================================

// CertifyHostBiconnectedReq asks HostAgent to certify Hopcroft-Tarjan O(V + E) biconnected components & cut-vertices.
type CertifyHostBiconnectedReq struct {
	Spec biconnected.BiconnectedSpec `json:"spec"`
}

// CertifyHostBiconnectedResp returns HostAgent's Hopcroft-Tarjan biconnected report.
type CertifyHostBiconnectedResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          biconnected.BiconnectedReport `json:"report"`
}

// CertifyHostQuickhullReq asks HostAgent to certify Barber-Dobkin-Huhdanpaa Quickhull peering envelope.
type CertifyHostQuickhullReq struct {
	Spec quickhull.QuickhullSpec `json:"spec"`
}

// CertifyHostQuickhullResp returns HostAgent's Quickhull peering envelope report.
type CertifyHostQuickhullResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          quickhull.QuickhullReport `json:"report"`
}

// ============================================================================
// Wave 53 HostAgent RPC Contracts (Hierholzer Eulerian & SPFA SLF/LLL)
// ============================================================================

// CertifyHostEulerianReq asks HostAgent to certify Hierholzer O(E) Eulerian circuit/trail sweeps.
type CertifyHostEulerianReq struct {
	Spec eulerian.EulerianSpec `json:"spec"`
}

// CertifyHostEulerianResp returns HostAgent's Hierholzer Eulerian sweep report.
type CertifyHostEulerianResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          eulerian.EulerianReport `json:"report"`
}

// CertifyHostSPFAReq asks HostAgent to certify SPFA SLF/LLL peering routes & negative-cycle absence.
type CertifyHostSPFAReq struct {
	Spec spfa.SPFASpec `json:"spec"`
}

// CertifyHostSPFAResp returns HostAgent's SPFA SLF/LLL peering report.
type CertifyHostSPFAResp struct {
	HostID          string          `json:"host_id"`
	SupervisedProcs int             `json:"supervised_procs"`
	ReceiptPath     string          `json:"receipt_path"`
	Report          spfa.SPFAReport `json:"report"`
}

// ============================================================================
// Wave 54 HostAgent RPC Contracts (Brent-Floyd Cycle & Dial Modulo-Bucket)
// ============================================================================

// CertifyHostFloydCycleReq asks HostAgent to certify Brent-Floyd O(1)-space state-machine orbits.
type CertifyHostFloydCycleReq struct {
	Spec floydcycle.FloydCycleSpec `json:"spec"`
}

// CertifyHostFloydCycleResp returns HostAgent's Brent-Floyd state-machine orbit report.
type CertifyHostFloydCycleResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          floydcycle.FloydCycleReport `json:"report"`
}

// CertifyHostDialShortestReq asks HostAgent to certify Dial's O(V + E + C) modulo-bucket peering routes.
type CertifyHostDialShortestReq struct {
	Spec dialshortest.DialShortestSpec `json:"spec"`
}

// CertifyHostDialShortestResp returns HostAgent's Dial modulo-bucket peering report.
type CertifyHostDialShortestResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          dialshortest.DialShortestReport `json:"report"`
}

// ============================================================================
// Wave 55 HostAgent RPC Contracts (Aho-Corasick Automaton & Sleator-Tarjan SplayTree)
// ============================================================================

// CertifyHostAhoCorasickReq asks HostAgent to certify an Aho-Corasick O(N+M+Z) failure-link stream scan.
type CertifyHostAhoCorasickReq struct {
	Spec ahocorasick.AhoCorasickSpec `json:"spec"`
}

// CertifyHostAhoCorasickResp returns HostAgent's Aho-Corasick failure-link stream report.
type CertifyHostAhoCorasickResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          ahocorasick.AhoCorasickReport `json:"report"`
}

// CertifyHostSplayTreeReq asks HostAgent to certify a Sleator-Tarjan SplayTree working-set run.
type CertifyHostSplayTreeReq struct {
	Spec splaytree.SplayTreeSpec `json:"spec"`
}

// CertifyHostSplayTreeResp returns HostAgent's Sleator-Tarjan SplayTree working-set report.
type CertifyHostSplayTreeResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          splaytree.SplayTreeReport `json:"report"`
}

// ============================================================================
// Wave 56 HostAgent RPC Contracts (Knuth-Morris-Pratt Border & Seidel-Aragon Treap)
// ============================================================================

// CertifyHostKMPReq asks HostAgent to certify a Knuth-Morris-Pratt O(N+M) prefix-border stream scan.
type CertifyHostKMPReq struct {
	Spec kmp.KMPSpec `json:"spec"`
}

// CertifyHostKMPResp returns HostAgent's KMP prefix-border stream report.
type CertifyHostKMPResp struct {
	HostID          string        `json:"host_id"`
	SupervisedProcs int           `json:"supervised_procs"`
	ReceiptPath     string        `json:"receipt_path"`
	Report          kmp.KMPReport `json:"report"`
}

// CertifyHostTreapReq asks HostAgent to certify a Seidel-Aragon Randomized Treap flow table.
type CertifyHostTreapReq struct {
	Spec treap.TreapSpec `json:"spec"`
}

// CertifyHostTreapResp returns HostAgent's Seidel-Aragon Treap heap-BST & canonicality report.
type CertifyHostTreapResp struct {
	HostID          string            `json:"host_id"`
	SupervisedProcs int               `json:"supervised_procs"`
	ReceiptPath     string            `json:"receipt_path"`
	Report          treap.TreapReport `json:"report"`
}

// ============================================================================
// Wave 57 HostAgent RPC Contracts (Karp-Rabin Rolling Hash & Pugh SkipList)
// ============================================================================

// CertifyHostRabinKarpReq asks HostAgent to certify a Karp-Rabin O(N+M) rolling-hash stream scan.
type CertifyHostRabinKarpReq struct {
	Spec rabinkarp.RabinKarpSpec `json:"spec"`
}

// CertifyHostRabinKarpResp returns HostAgent's Karp-Rabin modular rolling-hash & Las Vegas report.
type CertifyHostRabinKarpResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          rabinkarp.RabinKarpReport `json:"report"`
}

// CertifyHostSkipListReq asks HostAgent to certify a Pugh Multi-Level SkipList routing table.
type CertifyHostSkipListReq struct {
	Spec skiplist.SkipListSpec `json:"spec"`
}

// CertifyHostSkipListResp returns HostAgent's Pugh SkipList express-lane & tower-hierarchy report.
type CertifyHostSkipListResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          skiplist.SkipListReport `json:"report"`
}

// ============================================================================
// Wave 58 HostAgent RPC Contracts (Boyer-Moore-Horspool & Adelson-Velsky AVL)
// ============================================================================

// CertifyHostHorspoolReq asks HostAgent to certify a Boyer-Moore-Horspool sublinear stream scan.
type CertifyHostHorspoolReq struct {
	Spec horspool.HorspoolSpec `json:"spec"`
}

// CertifyHostHorspoolResp returns HostAgent's Boyer-Moore-Horspool sublinear shift report.
type CertifyHostHorspoolResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          horspool.HorspoolReport `json:"report"`
}

// CertifyHostAVLTreeReq asks HostAgent to certify an Adelson-Velsky & Landis height-balanced tree.
type CertifyHostAVLTreeReq struct {
	Spec avltree.AVLTreeSpec `json:"spec"`
}

// CertifyHostAVLTreeResp returns HostAgent's Adelson-Velsky & Landis strict height-balance report.
type CertifyHostAVLTreeResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          avltree.AVLTreeReport `json:"report"`
}

// ============================================================================
// Wave 59 HostAgent RPC Contracts (Sunday Quick-Search & Red-Black Tree)
// ============================================================================

// CertifyHostSundaySearchReq asks HostAgent to certify a Sunday Quick-Search m+1 stream scan.
type CertifyHostSundaySearchReq struct {
	Spec sundaysearch.SundaySpec `json:"spec"`
}

// CertifyHostSundaySearchResp returns HostAgent's Sunday Quick-Search m+1 sublinear shift report.
type CertifyHostSundaySearchResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          sundaysearch.SundayReport `json:"report"`
}

// CertifyHostRedBlackReq asks HostAgent to certify a Guibas-Sedgewick / CLRS Red-Black tree.
type CertifyHostRedBlackReq struct {
	Spec redblack.RedBlackSpec `json:"spec"`
}

// CertifyHostRedBlackResp returns HostAgent's Red-Black strict black-height & 2-coloring report.
type CertifyHostRedBlackResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          redblack.RedBlackReport `json:"report"`
}

// ============================================================================
// Wave 60 HostAgent RPC Contracts (Shift-Or 64-Bit & PATRICIA Crit-Bit Trie)
// ============================================================================

// CertifyHostShiftOrReq asks HostAgent to certify a Baeza-Yates & Gonnet Shift-Or stream scan.
type CertifyHostShiftOrReq struct {
	Spec shiftor.ShiftOrSpec `json:"spec"`
}

// CertifyHostShiftOrResp returns HostAgent's Shift-Or 64-bit word-parallel report.
type CertifyHostShiftOrResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          shiftor.ShiftOrReport `json:"report"`
}

// CertifyHostPatriciaTrieReq asks HostAgent to certify a Morrison PATRICIA crit-bit radix trie.
type CertifyHostPatriciaTrieReq struct {
	Spec patriciatrie.PatriciaSpec `json:"spec"`
}

// CertifyHostPatriciaTrieResp returns HostAgent's PATRICIA crit-bit & CIDR LPM report.
type CertifyHostPatriciaTrieResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          patriciatrie.PatriciaReport `json:"report"`
}

// ============================================================================
// Wave 61 HostAgent RPC Contracts (BNDM Sublinear DAWG & Arne Andersson AA Tree)
// ============================================================================

// CertifyHostBNDMReq asks HostAgent to certify a Navarro-Raffinot BNDM stream scan.
type CertifyHostBNDMReq struct {
	Spec bndm.BNDMSpec `json:"spec"`
}

// CertifyHostBNDMResp returns HostAgent's BNDM sublinear backward DAWG report.
type CertifyHostBNDMResp struct {
	HostID          string          `json:"host_id"`
	SupervisedProcs int             `json:"supervised_procs"`
	ReceiptPath     string          `json:"receipt_path"`
	Report          bndm.BNDMReport `json:"report"`
}

// CertifyHostAATreeReq asks HostAgent to certify an Arne Andersson level-balanced AA Tree.
type CertifyHostAATreeReq struct {
	Spec aatree.AATreeSpec `json:"spec"`
}

// CertifyHostAATreeResp returns HostAgent's AA Tree skew/split & level-balance report.
type CertifyHostAATreeResp struct {
	HostID          string              `json:"host_id"`
	SupervisedProcs int                 `json:"supervised_procs"`
	ReceiptPath     string              `json:"receipt_path"`
	Report          aatree.AATreeReport `json:"report"`
}

// ============================================================================
// Wave 62 HostAgent RPC Contracts (Galil-Seiferas O(1) & Scapegoat Tree)
// ============================================================================

// CertifyHostGalilSeiferasReq asks HostAgent to certify a Galil-Seiferas O(1)-space stream scan.
type CertifyHostGalilSeiferasReq struct {
	Spec galilseiferas.GalilSeiferasSpec `json:"spec"`
}

// CertifyHostGalilSeiferasResp returns HostAgent's Galil-Seiferas k-power decomposition report.
type CertifyHostGalilSeiferasResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          galilseiferas.GalilSeiferasReport `json:"report"`
}

// CertifyHostScapegoatTreeReq asks HostAgent to certify a Galperin-Rivest Scapegoat Tree.
type CertifyHostScapegoatTreeReq struct {
	Spec scapegoattree.ScapegoatSpec `json:"spec"`
}

// CertifyHostScapegoatTreeResp returns HostAgent's Scapegoat alpha-balance & zero-metadata report.
type CertifyHostScapegoatTreeResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          scapegoattree.ScapegoatReport `json:"report"`
}

// ============================================================================
// Wave 63 HostAgent RPC Contracts (Apostolico-Crochemore 3N/2 & Weight-Balanced Tree)
// ============================================================================

// CertifyHostApostolicoReq asks HostAgent to certify an Apostolico-Crochemore <= ceil(3N/2) stream scan.
type CertifyHostApostolicoReq struct {
	Spec apostolico.ApostolicoSpec `json:"spec"`
}

// CertifyHostApostolicoResp returns HostAgent's Apostolico-Crochemore tagged-KMP & prefix-skip report.
type CertifyHostApostolicoResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          apostolico.ApostolicoReport `json:"report"`
}

// CertifyHostWBTreeReq asks HostAgent to certify a (Delta=3, Gamma=2) Weight-Balanced Tree.
type CertifyHostWBTreeReq struct {
	Spec wbtree.WBTreeSpec `json:"spec"`
}

// CertifyHostWBTreeResp returns HostAgent's (Delta=3, Gamma=2) weight-ratio & Rank/Select report.
type CertifyHostWBTreeResp struct {
	HostID          string              `json:"host_id"`
	SupervisedProcs int                 `json:"supervised_procs"`
	ReceiptPath     string              `json:"receipt_path"`
	Report          wbtree.WBTreeReport `json:"report"`
}

// ============================================================================
// Wave 64 HostAgent RPC Contracts (Colussi Partitioned & Sleator-Tarjan Link-Cut)
// ============================================================================

// CertifyHostColussiReq asks HostAgent to certify a Colussi partitioned nohole/hole stream scan.
type CertifyHostColussiReq struct {
	Spec colussi.ColussiSpec `json:"spec"`
}

// CertifyHostColussiResp returns HostAgent's Colussi two-phase partition & comparison report.
type CertifyHostColussiResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          colussi.ColussiReport `json:"report"`
}

// CertifyHostLinkCutTreeReq asks HostAgent to certify a Sleator-Tarjan Dynamic Link-Cut Forest.
type CertifyHostLinkCutTreeReq struct {
	Spec linkcuttree.LinkCutSpec `json:"spec"`
}

// CertifyHostLinkCutTreeResp returns HostAgent's Link-Cut preferred-path splay & forest report.
type CertifyHostLinkCutTreeResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          linkcuttree.LinkCutReport `json:"report"`
}

// ============================================================================
// Wave 65 HostAgent RPC Contracts (Crochemore-Perrin [480th] & Henzinger-King Euler-Tour)
// ============================================================================

// CertifyHostCrochemorePerrinReq asks HostAgent to certify a Crochemore-Perrin Two-Way stream scan.
type CertifyHostCrochemorePerrinReq struct {
	Spec crochemoreperrin.CrochemorePerrinSpec `json:"spec"`
}

// CertifyHostCrochemorePerrinResp returns HostAgent's Crochemore-Perrin Two-Way report.
type CertifyHostCrochemorePerrinResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          crochemoreperrin.CrochemorePerrinReport `json:"report"`
}

// CertifyHostEulerTourTreeReq asks HostAgent to certify a Henzinger-King Dynamic Euler-Tour Forest.
type CertifyHostEulerTourTreeReq struct {
	Spec eulertourtree.EulerTourSpec `json:"spec"`
}

// CertifyHostEulerTourTreeResp returns HostAgent's Euler-Tour subtree-aggregate forest report.
type CertifyHostEulerTourTreeResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          eulertourtree.EulerTourReport `json:"report"`
}

// ============================================================================
// Wave 66 HostAgent RPC Contracts (Simon Sparse Automaton [484th] & Heavy-Light Path [485th])
// ============================================================================

// CertifyHostSimonStringsReq asks HostAgent to certify an Imre Simon sparse-automaton stream scan.
type CertifyHostSimonStringsReq struct {
	Spec simonstrings.SimonSpec `json:"spec"`
}

// CertifyHostSimonStringsResp returns HostAgent's Simon sparse-automaton report.
type CertifyHostSimonStringsResp struct {
	HostID          string                   `json:"host_id"`
	SupervisedProcs int                      `json:"supervised_procs"`
	ReceiptPath     string                   `json:"receipt_path"`
	Report          simonstrings.SimonReport `json:"report"`
}

// CertifyHostHeavyEdgePathReq asks HostAgent to certify a Heavy-Light Path Decomposition topology.
type CertifyHostHeavyEdgePathReq struct {
	Spec heavyedgepath.HeavyEdgeSpec `json:"spec"`
}

// CertifyHostHeavyEdgePathResp returns HostAgent's Heavy-Light Path Decomposition report.
type CertifyHostHeavyEdgePathResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          heavyedgepath.HeavyEdgeReport `json:"report"`
}

// ============================================================================
// Wave 67 HostAgent RPC Contracts (Galil-Giancarlo [488th] & Tarjan-Vishkin [489th])
// ============================================================================

// CertifyHostGalilGiancarloReq asks HostAgent to certify a Galil-Giancarlo (4/3)N stream scan.
type CertifyHostGalilGiancarloReq struct {
	Spec galilgiancarlo.GalilGiancarloSpec `json:"spec"`
}

// CertifyHostGalilGiancarloResp returns HostAgent's Galil-Giancarlo (4/3)N report.
type CertifyHostGalilGiancarloResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          galilgiancarlo.GalilGiancarloReport `json:"report"`
}

// CertifyHostTarjanVishkinReq asks HostAgent to certify a Tarjan-Vishkin biconnected ear topology.
type CertifyHostTarjanVishkinReq struct {
	Spec tarjanvishkin.TarjanVishkinSpec `json:"spec"`
}

// CertifyHostTarjanVishkinResp returns HostAgent's Tarjan-Vishkin open ear & Menger report.
type CertifyHostTarjanVishkinResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          tarjanvishkin.TarjanVishkinReport `json:"report"`
}

// ============================================================================
// Wave 68 HostAgent RPC Contracts (Turbo-Boyer-Moore [492nd] & Nagamochi-Ibaraki [493rd])
// ============================================================================

// CertifyHostTurboBMReq asks HostAgent to certify a Turbo-Boyer-Moore <= 2N stream scan.
type CertifyHostTurboBMReq struct {
	Spec turbobm.TurboBMSpec `json:"spec"`
}

// CertifyHostTurboBMResp returns HostAgent's Turbo-Boyer-Moore <= 2N report.
type CertifyHostTurboBMResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          turbobm.TurboBMReport `json:"report"`
}

// CertifyHostNagamochiReq asks HostAgent to certify a Nagamochi-Ibaraki k-forest sparsifier & min-cut topology.
type CertifyHostNagamochiReq struct {
	Spec nagamochi.NagamochiSpec `json:"spec"`
}

// CertifyHostNagamochiResp returns HostAgent's Nagamochi-Ibaraki k-forest & MA min-cut report.
type CertifyHostNagamochiResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          nagamochi.NagamochiReport `json:"report"`
}

// ============================================================================
// Wave 69 HostAgent RPC Contracts (Raita L-F-M [496th] & Hao-Orlin [497th])
// ============================================================================

// CertifyHostRaitaReq asks HostAgent to certify a Raita Three-Guard L-F-M stream scan.
type CertifyHostRaitaReq struct {
	Spec raita.RaitaSpec `json:"spec"`
}

// CertifyHostRaitaResp returns HostAgent's Raita Three-Guard L-F-M report.
type CertifyHostRaitaResp struct {
	HostID          string            `json:"host_id"`
	SupervisedProcs int               `json:"supervised_procs"`
	ReceiptPath     string            `json:"receipt_path"`
	Report          raita.RaitaReport `json:"report"`
}

// CertifyHostHaoOrlinReq asks HostAgent to certify a Hao-Orlin directed global minimum-cut topology.
type CertifyHostHaoOrlinReq struct {
	Spec haoorlin.HaoOrlinSpec `json:"spec"`
}

// CertifyHostHaoOrlinResp returns HostAgent's Hao-Orlin directed global minimum-cut report.
type CertifyHostHaoOrlinResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          haoorlin.HaoOrlinReport `json:"report"`
}

// ============================================================================
// Wave 70 HostAgent RPC Contracts (Smith Dual-Stride [501st] & Karger-Stein [502nd])
// ============================================================================

// CertifyHostSmithSearchReq asks HostAgent to certify a Smith (1991) max(BMH, QS) dual-stride scan.
type CertifyHostSmithSearchReq struct {
	Spec smithsearch.SmithSearchSpec `json:"spec"`
}

// CertifyHostSmithSearchResp returns HostAgent's Smith (1991) dual-stride report.
type CertifyHostSmithSearchResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          smithsearch.SmithSearchReport `json:"report"`
}

// CertifyHostKargerSteinReq asks HostAgent to certify a Karger-Stein (1996) recursive FastCut topology.
type CertifyHostKargerSteinReq struct {
	Spec kargerstein.KargerSteinSpec `json:"spec"`
}

// CertifyHostKargerSteinResp returns HostAgent's Karger-Stein (1996) FastCut min-cut report.
type CertifyHostKargerSteinResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          kargerstein.KargerSteinReport `json:"report"`
}

// ============================================================================
// Wave 71 HostAgent RPC Contracts (Berry-Ravindran [505th] & Gusfield [506th])
// ============================================================================

// CertifyHostBerryRavindranReq asks HostAgent to certify a Berry-Ravindran (1999) 2-char lookahead scan.
type CertifyHostBerryRavindranReq struct {
	Spec berryravindran.BerryRavindranSpec `json:"spec"`
}

// CertifyHostBerryRavindranResp returns HostAgent's Berry-Ravindran (1999) 2-char lookahead report.
type CertifyHostBerryRavindranResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          berryravindran.BerryRavindranReport `json:"report"`
}

// CertifyHostGusfieldReq asks HostAgent to certify a Gusfield (1990) n-1 max-flow all-pairs min-cut tree.
type CertifyHostGusfieldReq struct {
	Spec gusfield.GusfieldSpec `json:"spec"`
}

// CertifyHostGusfieldResp returns HostAgent's Gusfield (1990) all-pairs min-cut tree report.
type CertifyHostGusfieldResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          gusfield.GusfieldReport `json:"report"`
}

// ============================================================================
// Wave 72 HostAgent RPC Contracts (Zhu-Takaoka [509th] & Goldberg-Tarjan [510th])
// ============================================================================

// CertifyHostZhuTakaokaReq asks HostAgent to certify a Zhu-Takaoka (1987) 2-byte Boyer-Moore scan.
type CertifyHostZhuTakaokaReq struct {
	Spec zhutakaoka.ZhuTakaokaSpec `json:"spec"`
}

// CertifyHostZhuTakaokaResp returns HostAgent's Zhu-Takaoka (1987) 2-byte Boyer-Moore report.
type CertifyHostZhuTakaokaResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          zhutakaoka.ZhuTakaokaReport `json:"report"`
}

// CertifyHostGoldbergTarjanReq asks HostAgent to certify a Goldberg-Tarjan (1988) HLPP flow network.
type CertifyHostGoldbergTarjanReq struct {
	Spec goldbergtarjan.GoldbergTarjanSpec `json:"spec"`
}

// CertifyHostGoldbergTarjanResp returns HostAgent's Goldberg-Tarjan (1988) HLPP max-flow report.
type CertifyHostGoldbergTarjanResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          goldbergtarjan.GoldbergTarjanReport `json:"report"`
}

// CertifyHostFJSReq asks HostAgent to certify an FJS (2007) Sunday+KMP hybrid scan.
type CertifyHostFJSReq struct {
	Spec fjs.FJSSpec `json:"spec"`
}

// CertifyHostFJSResp returns HostAgent's FJS (2007) hybrid scan report.
type CertifyHostFJSResp struct {
	HostID          string        `json:"host_id"`
	SupervisedProcs int           `json:"supervised_procs"`
	ReceiptPath     string        `json:"receipt_path"`
	Report          fjs.FJSReport `json:"report"`
}

// CertifyHostNagamochiIbarakiReq asks HostAgent to certify a Nagamochi-Ibaraki (1992) MA global min-cut.
type CertifyHostNagamochiIbarakiReq struct {
	Spec nagamochiibaraki.NagamochiIbarakiSpec `json:"spec"`
}

// CertifyHostNagamochiIbarakiResp returns HostAgent's Nagamochi-Ibaraki (1992) global min-cut report.
type CertifyHostNagamochiIbarakiResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          nagamochiibaraki.NagamochiIbarakiReport `json:"report"`
}

// CertifyHostReverseColussiReq asks HostAgent to certify a Colussi (1994) Reverse Colussi two-phase scan.
type CertifyHostReverseColussiReq struct {
	Spec reversecolussi.ReverseColussiSpec `json:"spec"`
}

// CertifyHostReverseColussiResp returns HostAgent's Reverse Colussi (1994) two-phase scan report.
type CertifyHostReverseColussiResp struct {
	HostID          string                                `json:"host_id"`
	SupervisedProcs int                                   `json:"supervised_procs"`
	ReceiptPath     string                                `json:"receipt_path"`
	Report          reversecolussi.ReverseColussiReport   `json:"report"`
}

// CertifyHostMatulaReq asks HostAgent to certify a Matula (1993) (2+epsilon) edge-connectivity mesh.
type CertifyHostMatulaReq struct {
	Spec matula.MatulaSpec `json:"spec"`
}

// CertifyHostMatulaResp returns HostAgent's Matula (1993) (2+epsilon) edge-connectivity report.
type CertifyHostMatulaResp struct {
	HostID          string              `json:"host_id"`
	SupervisedProcs int                 `json:"supervised_procs"`
	ReceiptPath     string              `json:"receipt_path"`
	Report          matula.MatulaReport `json:"report"`
}

// CertifyHostTunedBMReq asks HostAgent to certify a Hume-Sunday (1991) Tuned Boyer-Moore scan.
type CertifyHostTunedBMReq struct {
	Spec tunedbm.TunedBMSpec `json:"spec"`
}

// CertifyHostTunedBMResp returns HostAgent's Hume-Sunday (1991) Tuned Boyer-Moore report.
type CertifyHostTunedBMResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          tunedbm.TunedBMReport `json:"report"`
}

// CertifyHostGabowMinCutReq asks HostAgent to certify a Gabow (1991) matroid-intersection min-cut.
type CertifyHostGabowMinCutReq struct {
	Spec gabowmincut.GabowMinCutSpec `json:"spec"`
}

// CertifyHostGabowMinCutResp returns HostAgent's Gabow (1991) matroid-intersection min-cut report.
type CertifyHostGabowMinCutResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          gabowmincut.GabowMinCutReport `json:"report"`
}

// CertifyHostApostolicoGiancarloReq asks HostAgent to certify an Apostolico-Giancarlo (1986) scan.
type CertifyHostApostolicoGiancarloReq struct {
	Spec apostolicogiancarlo.ApostolicoGiancarloSpec `json:"spec"`
}

// CertifyHostApostolicoGiancarloResp returns HostAgent's Apostolico-Giancarlo (1986) report.
type CertifyHostApostolicoGiancarloResp struct {
	HostID          string                                        `json:"host_id"`
	SupervisedProcs int                                           `json:"supervised_procs"`
	ReceiptPath     string                                        `json:"receipt_path"`
	Report          apostolicogiancarlo.ApostolicoGiancarloReport `json:"report"`
}

// CertifyHostPadbergRaoReq asks HostAgent to certify a Padberg-Rao (1982) T-odd minimum cutset.
type CertifyHostPadbergRaoReq struct {
	Spec padbergrao.PadbergRaoSpec `json:"spec"`
}

// CertifyHostPadbergRaoResp returns HostAgent's Padberg-Rao (1982) T-odd minimum cutset report.
type CertifyHostPadbergRaoResp struct {
	HostID          string                      `json:"host_id"`
	SupervisedProcs int                         `json:"supervised_procs"`
	ReceiptPath     string                      `json:"receipt_path"`
	Report          padbergrao.PadbergRaoReport `json:"report"`
}

// CertifyHostBreslauerColussiMignosiReq asks HostAgent to certify a BCM (1998) constant-space scan.
type CertifyHostBreslauerColussiMignosiReq struct {
	Spec breslauercolussimignosi.BreslauerColussiMignosiSpec `json:"spec"`
}

// CertifyHostBreslauerColussiMignosiResp returns HostAgent's BCM (1998) constant-space report.
type CertifyHostBreslauerColussiMignosiResp struct {
	HostID          string                                                `json:"host_id"`
	SupervisedProcs int                                                   `json:"supervised_procs"`
	ReceiptPath     string                                                `json:"receipt_path"`
	Report          breslauercolussimignosi.BreslauerColussiMignosiReport `json:"report"`
}

// CertifyHostGoldbergRaoReq asks HostAgent to certify a Goldberg-Rao (1998) binary-length s-t min-cut (530th Milestone!).
type CertifyHostGoldbergRaoReq struct {
	Spec goldbergrao.GoldbergRaoSpec `json:"spec"`
}

// CertifyHostGoldbergRaoResp returns HostAgent's Goldberg-Rao (1998) 530th-milestone report.
type CertifyHostGoldbergRaoResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          goldbergrao.GoldbergRaoReport `json:"report"`
}

// CertifyHostColussiGalilReq asks HostAgent to certify a Colussi-Galil (533rd) <= 4/3*N scan.
type CertifyHostColussiGalilReq struct {
	Spec colussigalil.ColussiGalilSpec `json:"spec"`
}

// CertifyHostColussiGalilResp returns HostAgent's Colussi-Galil (533rd) report.
type CertifyHostColussiGalilResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          colussigalil.ColussiGalilReport `json:"report"`
}

// CertifyHostCherkasskyGoldbergReq asks HostAgent to certify a Cherkassky-Goldberg (534th) s-t min-cut.
type CertifyHostCherkasskyGoldbergReq struct {
	Spec cherkasskygoldberg.CherkasskyGoldbergSpec `json:"spec"`
}

// CertifyHostCherkasskyGoldbergResp returns HostAgent's Cherkassky-Goldberg (534th) report.
type CertifyHostCherkasskyGoldbergResp struct {
	HostID          string                                      `json:"host_id"`
	SupervisedProcs int                                         `json:"supervised_procs"`
	ReceiptPath     string                                      `json:"receipt_path"`
	Report          cherkasskygoldberg.CherkasskyGoldbergReport `json:"report"`
}

// CertifyHostCrochemoreRipostaReq asks HostAgent to certify a Crochemore-Riposta (537th) <= 3/2*N scan.
type CertifyHostCrochemoreRipostaReq struct {
	Spec crochemoreriposta.CrochemoreRipostaSpec `json:"spec"`
}

// CertifyHostCrochemoreRipostaResp returns HostAgent's Crochemore-Riposta (537th) report.
type CertifyHostCrochemoreRipostaResp struct {
	HostID          string                                    `json:"host_id"`
	SupervisedProcs int                                       `json:"supervised_procs"`
	ReceiptPath     string                                    `json:"receipt_path"`
	Report          crochemoreriposta.CrochemoreRipostaReport `json:"report"`
}

// CertifyHostOrlinMaxFlowReq asks HostAgent to certify an Orlin (538th) compact-network min-cut.
type CertifyHostOrlinMaxFlowReq struct {
	Spec orlinmaxflow.OrlinMaxFlowSpec `json:"spec"`
}

// CertifyHostOrlinMaxFlowResp returns HostAgent's Orlin (538th) compact-network report.
type CertifyHostOrlinMaxFlowResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          orlinmaxflow.OrlinMaxFlowReport `json:"report"`
}

// CertifyHostTwoAlphabetReq asks HostAgent to certify a Two-Alphabet (541st) constant-space scan.
type CertifyHostTwoAlphabetReq struct {
	Spec twoalphabet.TwoAlphabetSpec `json:"spec"`
}

// CertifyHostTwoAlphabetResp returns HostAgent's Two-Alphabet (541st) report.
type CertifyHostTwoAlphabetResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          twoalphabet.TwoAlphabetReport `json:"report"`
}

// CertifyHostKingRaoReq asks HostAgent to certify a King-Rao-Tarjan (542nd) designated-edge min-cut.
type CertifyHostKingRaoReq struct {
	Spec kingrao.KingRaoSpec `json:"spec"`
}

// CertifyHostKingRaoResp returns HostAgent's King-Rao-Tarjan (542nd) report.
type CertifyHostKingRaoResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          kingrao.KingRaoReport `json:"report"`
}

// CertifyHostCrochemoreRytterReq asks HostAgent to certify a Crochemore-Rytter (545th) prefix-cube scan.
type CertifyHostCrochemoreRytterReq struct {
	Spec crochemorerytter.CrochemoreRytterSpec `json:"spec"`
}

// CertifyHostCrochemoreRytterResp returns HostAgent's Crochemore-Rytter (545th) report.
type CertifyHostCrochemoreRytterResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          crochemorerytter.CrochemoreRytterReport `json:"report"`
}

// CertifyHostPreflowPushReq asks HostAgent to certify an Ahuja-Orlin (546th) excess-scaling min-cut.
type CertifyHostPreflowPushReq struct {
	Spec preflowpush.PreflowPushSpec `json:"spec"`
}

// CertifyHostPreflowPushResp returns HostAgent's Ahuja-Orlin (546th) excess-scaling report.
type CertifyHostPreflowPushResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          preflowpush.PreflowPushReport `json:"report"`
}

// CertifyHostGalilAmirReq asks HostAgent to certify an Amir-Benson-Farach / Galil (549th) witness-duel scan.
type CertifyHostGalilAmirReq struct {
	Spec galilamir.GalilAmirSpec `json:"spec"`
}

// CertifyHostGalilAmirResp returns HostAgent's GalilAmir (549th) report.
type CertifyHostGalilAmirResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          galilamir.GalilAmirReport `json:"report"`
}

// CertifyHostMKMFlowReq asks HostAgent to certify a Malhotra-Kumar-Maheshwari (550th Milestone!) reference-potential min-cut.
type CertifyHostMKMFlowReq struct {
	Spec mkmflow.MKMFlowSpec `json:"spec"`
}

// CertifyHostMKMFlowResp returns HostAgent's MKMFlow (550th Milestone!) report.
type CertifyHostMKMFlowResp struct {
	HostID          string                `json:"host_id"`
	SupervisedProcs int                   `json:"supervised_procs"`
	ReceiptPath     string                `json:"receipt_path"`
	Report          mkmflow.MKMFlowReport `json:"report"`
}

// CertifyHostVishkinWitnessReq asks HostAgent to certify a Vishkin (553rd) deterministic-sampling scan.
type CertifyHostVishkinWitnessReq struct {
	Spec vishkinwitness.VishkinWitnessSpec `json:"spec"`
}

// CertifyHostVishkinWitnessResp returns HostAgent's VishkinWitness (553rd) report.
type CertifyHostVishkinWitnessResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          vishkinwitness.VishkinWitnessReport `json:"report"`
}

// CertifyHostKarzanovFlowReq asks HostAgent to certify a Karzanov (554th) wave-preflow min-cut.
type CertifyHostKarzanovFlowReq struct {
	Spec karzanovflow.KarzanovFlowSpec `json:"spec"`
}

// CertifyHostKarzanovFlowResp returns HostAgent's KarzanovFlow (554th) report.
type CertifyHostKarzanovFlowResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          karzanovflow.KarzanovFlowReport `json:"report"`
}

// CertifyHostColeDuelReq asks HostAgent to certify a Cole (557th) <=3N BM & <=2N witness-duel scan.
type CertifyHostColeDuelReq struct {
	Spec coleduel.ColeDuelSpec `json:"spec"`
}

// CertifyHostColeDuelResp returns HostAgent's ColeDuel (557th) report.
type CertifyHostColeDuelResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          coleduel.ColeDuelReport `json:"report"`
}

// CertifyHostCheriyanFlowReq asks HostAgent to certify a Cheriyan-Maheshwari (558th) highest-label min-cut.
type CertifyHostCheriyanFlowReq struct {
	Spec cheriyanflow.CheriyanFlowSpec `json:"spec"`
}

// CertifyHostCheriyanFlowResp returns HostAgent's CheriyanFlow (558th) report.
type CertifyHostCheriyanFlowResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          cheriyanflow.CheriyanFlowReport `json:"report"`
}

// RestoreBackingServiceSnapshotReq restores a point-in-time Redis RGSNAP1 or encrypted SQLite snapshot onto a live managed backing service.
type RestoreBackingServiceSnapshotReq struct {
	BackingID      string `json:"backing_id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	SnapshotSecret string `json:"snapshot_secret,omitempty"`
	SnapshotBytes  []byte `json:"snapshot_bytes"`
}

// RestoreBackingServiceSnapshotResp confirms point-in-time restoration on the customer host.
type RestoreBackingServiceSnapshotResp struct {
	BackingID     string    `json:"backing_id"`
	Engine        string    `json:"engine"`
	RestoredBytes int64     `json:"restored_bytes"`
	KeysRestored  int       `json:"keys_restored,omitempty"`
	RestoredAt    time.Time `json:"restored_at"`
}

// CertifyHostBreslauerDuelReq asks HostAgent to certify a Breslauer-Galil & Colussi (561st) scan.
type CertifyHostBreslauerDuelReq struct {
	Spec breslauerduel.BreslauerDuelSpec `json:"spec"`
}

// CertifyHostBreslauerDuelResp returns HostAgent's BreslauerDuel (561st) report.
type CertifyHostBreslauerDuelResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          breslauerduel.BreslauerDuelReport `json:"report"`
}

// CertifyHostAhujaOrlinFlowReq asks HostAgent to certify an Ahuja-Orlin (562nd) excess-scaling min-cut.
type CertifyHostAhujaOrlinFlowReq struct {
	Spec ahujaorlinflow.AhujaOrlinFlowSpec `json:"spec"`
}

// CertifyHostAhujaOrlinFlowResp returns HostAgent's AhujaOrlinFlow (562nd) report.
type CertifyHostAhujaOrlinFlowResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          ahujaorlinflow.AhujaOrlinFlowReport `json:"report"`
}

// CertifyHostGalilParkReq asks HostAgent to certify a Galil-Park (565th) witness-free scan.
type CertifyHostGalilParkReq struct {
	Spec galilpark.GalilParkSpec `json:"spec"`
}

// CertifyHostGalilParkResp returns HostAgent's GalilPark (565th) report.
type CertifyHostGalilParkResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          galilpark.GalilParkReport `json:"report"`
}

// CertifyHostGabowScalingReq asks HostAgent to certify a Gabow (566th) bit-scaling min-cut.
type CertifyHostGabowScalingReq struct {
	Spec gabowscaling.GabowScalingSpec `json:"spec"`
}

// CertifyHostGabowScalingResp returns HostAgent's GabowScaling (566th) report.
type CertifyHostGabowScalingResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          gabowscaling.GabowScalingReport `json:"report"`
}

// CertifyHostCrochemoreGalilReq asks HostAgent to certify a Crochemore-Galil (569th) Six-Russian scan.
type CertifyHostCrochemoreGalilReq struct {
	Spec crochemoregalil.CrochemoreGalilSpec `json:"spec"`
}

// CertifyHostCrochemoreGalilResp returns HostAgent's CrochemoreGalil (569th) report.
type CertifyHostCrochemoreGalilResp struct {
	HostID          string                                `json:"host_id"`
	SupervisedProcs int                                   `json:"supervised_procs"`
	ReceiptPath     string                                `json:"receipt_path"`
	Report          crochemoregalil.CrochemoreGalilReport `json:"report"`
}

// CertifyHostSleatorTarjanFlowReq asks HostAgent to certify a Sleator-Tarjan (570th Milestone) dynamic-tree min-cut.
type CertifyHostSleatorTarjanFlowReq struct {
	Spec sleatortarjanflow.SleatorTarjanFlowSpec `json:"spec"`
}

// CertifyHostSleatorTarjanFlowResp returns HostAgent's SleatorTarjanFlow (570th Milestone) report.
type CertifyHostSleatorTarjanFlowResp struct {
	HostID          string                                    `json:"host_id"`
	SupervisedProcs int                                       `json:"supervised_procs"`
	ReceiptPath     string                                    `json:"receipt_path"`
	Report          sleatortarjanflow.SleatorTarjanFlowReport `json:"report"`
}

// CertifyHostGasieniecGalilReq asks HostAgent to certify a Gąsieniec-Galil (573rd) constant-space k-period scan.
type CertifyHostGasieniecGalilReq struct {
	Spec gasieniecgalil.GasieniecGalilSpec `json:"spec"`
}

// CertifyHostGasieniecGalilResp returns HostAgent's GasieniecGalil (573rd) report.
type CertifyHostGasieniecGalilResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          gasieniecgalil.GasieniecGalilReport `json:"report"`
}

// CertifyHostGoldbergBlockingReq asks HostAgent to certify a Goldberg-Rao (574th) binary-length blocking-flow min-cut.
type CertifyHostGoldbergBlockingReq struct {
	Spec goldbergblocking.GoldbergBlockingSpec `json:"spec"`
}

// CertifyHostGoldbergBlockingResp returns HostAgent's GoldbergBlocking (574th) report.
type CertifyHostGoldbergBlockingResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          goldbergblocking.GoldbergBlockingReport `json:"report"`
}










// CertifyHostKarpPrattReq asks HostAgent to certify a Karp-Miller-Rosenberg & Real-Time KMP (577th) scan.
type CertifyHostKarpPrattReq struct {
	Spec karppratt.KarpPrattSpec `json:"spec"`
}

// CertifyHostKarpPrattResp returns HostAgent's KarpPratt (577th) report.
type CertifyHostKarpPrattResp struct {
	HostID          string                    `json:"host_id"`
	SupervisedProcs int                       `json:"supervised_procs"`
	ReceiptPath     string                    `json:"receipt_path"`
	Report          karppratt.KarpPrattReport `json:"report"`
}

// CertifyHostCherkasskyBlockingReq asks HostAgent to certify a Cherkassky-Goldberg (578th) Highest-Label Push-Relabel min-cut.
type CertifyHostCherkasskyBlockingReq struct {
	Spec cherkasskyblocking.CherkasskyBlockingSpec `json:"spec"`
}

// CertifyHostCherkasskyBlockingResp returns HostAgent's CherkasskyBlocking (578th) report.
type CertifyHostCherkasskyBlockingResp struct {
	HostID          string                                      `json:"host_id"`
	SupervisedProcs int                                         `json:"supervised_procs"`
	ReceiptPath     string                                      `json:"receipt_path"`
	Report          cherkasskyblocking.CherkasskyBlockingReport `json:"report"`
}

// ============================================================================
// Wave 90 HostAgent RPC Contracts (581st SimonAutomaton, 582nd OrlinScaling & Builder Key Rotation)
// ============================================================================

// UpdateTrustedBuilderKeysReq atomically updates the accepted Ed25519 builder public keys on HostAgent.
type UpdateTrustedBuilderKeysReq struct {
	TrustedBuilderPubHexes []string `json:"trusted_builder_pub_hexes"`
}

// UpdateTrustedBuilderKeysResp returns the active Ed25519 builder trust-root set persisted on HostAgent.
type UpdateTrustedBuilderKeysResp struct {
	HostID            string    `json:"host_id"`
	ActiveKeyCount    int       `json:"active_key_count"`
	ActivePubKeyHexes []string  `json:"active_pub_key_hexes"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// CertifyHostSimonAutomatonReq asks HostAgent to certify a Simon & Hancart (581st) sparse minimal-delay scan.
type CertifyHostSimonAutomatonReq struct {
	Spec simonautomaton.SimonAutomatonSpec `json:"spec"`
}

// CertifyHostSimonAutomatonResp returns HostAgent's SimonAutomaton (581st) report.
type CertifyHostSimonAutomatonResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          simonautomaton.SimonAutomatonReport `json:"report"`
}

// CertifyHostOrlinScalingReq asks HostAgent to certify an Orlin (582nd) Delta-Scaling & Abundant-Arc min-cut.
type CertifyHostOrlinScalingReq struct {
	Spec orlinscaling.OrlinScalingSpec `json:"spec"`
}

// CertifyHostOrlinScalingResp returns HostAgent's OrlinScaling (582nd) report.
type CertifyHostOrlinScalingResp struct {
	HostID          string                          `json:"host_id"`
	SupervisedProcs int                             `json:"supervised_procs"`
	ReceiptPath     string                          `json:"receipt_path"`
	Report          orlinscaling.OrlinScalingReport `json:"report"`
}

// ============================================================================
// Wave 91 HostAgent RPC Contracts (585th CrochemoreLecroq, 586th AhujaOrlinRadix,
// Cross-Host Weighted Split-Horizon Pool & Zero-Downtime RPC TLS Cert Rotation)
// ============================================================================

// CertifyHostCrochemoreLecroqReq asks HostAgent to certify a Crochemore-Lecroq (585th) Two-Way LSM scan.
type CertifyHostCrochemoreLecroqReq struct {
	Spec crochemorelecroq.CrochemoreLecroqSpec `json:"spec"`
}

// CertifyHostCrochemoreLecroqResp returns HostAgent's CrochemoreLecroq (585th) report.
type CertifyHostCrochemoreLecroqResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          crochemorelecroq.CrochemoreLecroqReport `json:"report"`
}

// CertifyHostAhujaOrlinRadixReq asks HostAgent to certify an Ahuja-Orlin (586th) Excess-Scaling min-cut.
type CertifyHostAhujaOrlinRadixReq struct {
	Spec ahujaorlinradix.AhujaOrlinRadixSpec `json:"spec"`
}

// CertifyHostAhujaOrlinRadixResp returns HostAgent's AhujaOrlinRadix (586th) report.
type CertifyHostAhujaOrlinRadixResp struct {
	HostID          string                                `json:"host_id"`
	SupervisedProcs int                                   `json:"supervised_procs"`
	ReceiptPath     string                                `json:"receipt_path"`
	Report          ahujaorlinradix.AhujaOrlinRadixReport `json:"report"`
}

// ConfigureSplitHorizonPoolReq configures weighted split-horizon HTTP/HTTPS routing on HostAgent
// between the local active release (100 - RemoteWeightPct) and a remote peer target (RemoteWeightPct).
type ConfigureSplitHorizonPoolReq struct {
	EnvID            string `json:"env_id"`
	Domain           string `json:"domain"`
	RemoteTargetURL  string `json:"remote_target_url"`
	RemoteHostHeader string `json:"remote_host_header,omitempty"`
	RemoteWeightPct  int    `json:"remote_weight_pct"` // 0 restores 100% local single-backend pool
}

// ConfigureSplitHorizonPoolResp confirms the updated split-horizon pool weights on HostAgent.
type ConfigureSplitHorizonPoolResp struct {
	HostID          string    `json:"host_id"`
	EnvID           string    `json:"env_id"`
	LocalWeightPct  int       `json:"local_weight_pct"`
	RemoteWeightPct int       `json:"remote_weight_pct"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// PrepareAgentRPCCertReq stages a fresh ECDSA P-256 TLS 1.3 RPC certificate on HostAgent
// without activating it yet so the control plane can install a dual-pin overlap first.
type PrepareAgentRPCCertReq struct {
	DomainNames []string `json:"domain_names,omitempty"`
}

// PrepareAgentRPCCertResp returns the staged next RPC TLS certificate PEM and SHA-256 pin.
type PrepareAgentRPCCertResp struct {
	HostID                   string    `json:"host_id"`
	CurrentFingerprintSHA256 string    `json:"current_fingerprint_sha256"`
	NextCertPEM              string    `json:"next_cert_pem"`
	NextFingerprintSHA256    string    `json:"next_fingerprint_sha256"`
	PreparedAt               time.Time `json:"prepared_at"`
}

// ActivateAgentRPCCertReq atomically promotes a prepared RPC TLS certificate into active GetCertificate
// serving and persists agent_cert.pem + agent_key.pem on disk with zero listener downtime.
type ActivateAgentRPCCertReq struct {
	ExpectedNextFingerprintSHA256 string `json:"expected_next_fingerprint_sha256"`
}

// ActivateAgentRPCCertResp confirms the newly activated RPC TLS certificate fingerprint.
type ActivateAgentRPCCertResp struct {
	HostID                    string    `json:"host_id"`
	PreviousFingerprintSHA256 string    `json:"previous_fingerprint_sha256"`
	ActiveFingerprintSHA256   string    `json:"active_fingerprint_sha256"`
	ActiveCertPEM             string    `json:"active_cert_pem"`
	ActivatedAt               time.Time `json:"activated_at"`
}

// ============================================================================
// Wave 92 HostAgent RPC Contracts (589th ColussiHancart, 590th GoldbergTarjanRadix —
// 590-Primitive Milestone! & Multi-Host Active-Active Outlier Ejection Pool)
// ============================================================================

// CertifyHostColussiHancartReq asks HostAgent to certify a Colussi-Hancart (589th) <= 3/2 N LSM scan.
type CertifyHostColussiHancartReq struct {
	Spec colussihancart.ColussiHancartSpec `json:"spec"`
}

// CertifyHostColussiHancartResp returns HostAgent's ColussiHancart (589th) report.
type CertifyHostColussiHancartResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          colussihancart.ColussiHancartReport `json:"report"`
}

// CertifyHostGoldbergTarjanRadixReq asks HostAgent to certify a Goldberg-Tarjan (590th Milestone!) cost-scaling flow.
type CertifyHostGoldbergTarjanRadixReq struct {
	Spec goldbergtarjanradix.GoldbergTarjanRadixSpec `json:"spec"`
}

// CertifyHostGoldbergTarjanRadixResp returns HostAgent's GoldbergTarjanRadix (590th Milestone!) report.
type CertifyHostGoldbergTarjanRadixResp struct {
	HostID          string                                        `json:"host_id"`
	SupervisedProcs int                                           `json:"supervised_procs"`
	ReceiptPath     string                                        `json:"receipt_path"`
	Report          goldbergtarjanradix.GoldbergTarjanRadixReport `json:"report"`
}

// ConfigureActiveActiveOutlierPoolReq configures an active-active multi-host edge pool on HostAgent
// with consecutive-5xx passive outlier ejection, panic-threshold cap, cooldown hold, and retry failover.
type ConfigureActiveActiveOutlierPoolReq struct {
	EnvID                   string `json:"env_id"`
	Domain                  string `json:"domain"`
	PeerEnabled             bool   `json:"peer_enabled"`
	PeerTargetURL           string `json:"peer_target_url,omitempty"`
	PeerHostHeader          string `json:"peer_host_header,omitempty"`
	Consecutive5xxThreshold int    `json:"consecutive_5xx_threshold"`
	CooldownMS              int    `json:"cooldown_ms"`
	MaxEjectionMS           int    `json:"max_ejection_ms"`
	MaxEjectionPercent      int    `json:"max_ejection_percent"`
	RetryMaxAttempts        int    `json:"retry_max_attempts"`
}

// ConfigureActiveActiveOutlierPoolResp confirms active-active outlier pool configuration on HostAgent.
type ConfigureActiveActiveOutlierPoolResp struct {
	HostID        string    `json:"host_id"`
	EnvID         string    `json:"env_id"`
	PoolName      string    `json:"pool_name"`
	TotalBackends int       `json:"total_backends"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// GetActiveActiveOutlierSnapshotReq queries live outlier ejection & backend eligibility metrics for EnvID.
type GetActiveActiveOutlierSnapshotReq struct {
	EnvID string `json:"env_id"`
}

// GetActiveActiveOutlierSnapshotResp returns live per-backend outlier & cooldown state from EdgeProxy.
type GetActiveActiveOutlierSnapshotResp struct {
	HostID                 string                                    `json:"host_id"`
	EnvID                  string                                    `json:"env_id"`
	PoolName               string                                    `json:"pool_name"`
	TotalBackends          int                                       `json:"total_backends"`
	EligibleBackends       int                                       `json:"eligible_backends"`
	HealthyBackends        int                                       `json:"healthy_backends"`
	UnhealthyBackends      int                                       `json:"unhealthy_backends"`
	RetryAttemptsTotal     uint64                                    `json:"retry_attempts_total"`
	HealthTransitionsTotal uint64                                    `json:"health_transitions_total"`
	Backends               []domain.ActiveActiveOutlierBackendStatus `json:"backends"`
}

// ============================================================================
// Wave 93 HostAgent RPC Contracts (ReverseFactor [593rd], OrlinLinMinCost [594th]
// & Session-Affinity ConsistentHash Drain / Rebalance)
// ============================================================================

// CertifyHostReverseFactorReq asks HostAgent to certify a Turbo-Reverse-Factor DAWG(P^R) LSM scan (593rd).
type CertifyHostReverseFactorReq struct {
	Spec reversefactor.ReverseFactorSpec `json:"spec"`
}

// CertifyHostReverseFactorResp returns HostAgent's ReverseFactor (593rd) report.
type CertifyHostReverseFactorResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          reversefactor.ReverseFactorReport `json:"report"`
}

// CertifyHostOrlinLinMinCostReq asks HostAgent to certify an Orlin (1993) strongly polynomial min-cost flow (594th).
type CertifyHostOrlinLinMinCostReq struct {
	Spec orlinlinmincost.OrlinLinMinCostSpec `json:"spec"`
}

// CertifyHostOrlinLinMinCostResp returns HostAgent's OrlinLinMinCost (594th) report.
type CertifyHostOrlinLinMinCostResp struct {
	HostID          string                                `json:"host_id"`
	SupervisedProcs int                                   `json:"supervised_procs"`
	ReceiptPath     string                                `json:"receipt_path"`
	Report          orlinlinmincost.OrlinLinMinCostReport `json:"report"`
}

// ConfigureConsistentHashSessionPoolReq configures a BalancerConsistentHash multi-host edge pool on HostAgent.
type ConfigureConsistentHashSessionPoolReq struct {
	EnvID          string `json:"env_id"`
	Domain         string `json:"domain"`
	PeerEnabled    bool   `json:"peer_enabled"`
	PeerTargetURL  string `json:"peer_target_url,omitempty"`
	PeerHostHeader string `json:"peer_host_header,omitempty"`
	AffinityHeader string `json:"affinity_header,omitempty"`
	AffinityCookie string `json:"affinity_cookie,omitempty"`
}

// ConfigureConsistentHashSessionPoolResp confirms session-affinity pool configuration on HostAgent.
type ConfigureConsistentHashSessionPoolResp struct {
	HostID        string    `json:"host_id"`
	EnvID         string    `json:"env_id"`
	PoolName      string    `json:"pool_name"`
	TotalBackends int       `json:"total_backends"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// SetConsistentHashPeerDrainReq transitions the peer backend in EnvID's pool into or out of BackendDraining.
type SetConsistentHashPeerDrainReq struct {
	EnvID    string `json:"env_id"`
	Draining bool   `json:"draining"`
}

// SetConsistentHashPeerDrainResp reports the updated pool snapshot after DrainBackend / UndrainBackend.
type SetConsistentHashPeerDrainResp struct {
	HostID           string                                    `json:"host_id"`
	EnvID            string                                    `json:"env_id"`
	PoolName         string                                    `json:"pool_name"`
	DrainingBackends int                                       `json:"draining_backends"`
	EligibleBackends int                                       `json:"eligible_backends"`
	Backends         []domain.ActiveActiveOutlierBackendStatus `json:"backends"`
}

// ============================================================================
// Wave 94 HostAgent RPC Contracts (AllauzenRaffinot [597th], TardosMinCost [598th]
// & Multi-Host LeastInFlight Slow-Backend Absorption / MaxInFlight Spillover)
// ============================================================================

// CertifyHostAllauzenRaffinotReq asks HostAgent to certify a Backward Oracle Matching (BOM) scan (597th).
type CertifyHostAllauzenRaffinotReq struct {
	Spec allauzenraffinot.AllauzenRaffinotSpec `json:"spec"`
}

// CertifyHostAllauzenRaffinotResp returns HostAgent's AllauzenRaffinot (597th) report.
type CertifyHostAllauzenRaffinotResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          allauzenraffinot.AllauzenRaffinotReport `json:"report"`
}

// CertifyHostTardosMinCostReq asks HostAgent to certify a Tardos (1985) min-cost circulation (598th).
type CertifyHostTardosMinCostReq struct {
	Spec tardosmincost.TardosMinCostSpec `json:"spec"`
}

// CertifyHostTardosMinCostResp returns HostAgent's TardosMinCost (598th) report.
type CertifyHostTardosMinCostResp struct {
	HostID          string                            `json:"host_id"`
	SupervisedProcs int                               `json:"supervised_procs"`
	ReceiptPath     string                            `json:"receipt_path"`
	Report          tardosmincost.TardosMinCostReport `json:"report"`
}

// ConfigureLeastInFlightPoolReq configures a BalancerLeastInFlight multi-host edge pool on HostAgent
// with optional per-backend MaxInFlight concurrency caps.
type ConfigureLeastInFlightPoolReq struct {
	EnvID              string `json:"env_id"`
	Domain             string `json:"domain"`
	PrimaryMaxInFlight int    `json:"primary_max_in_flight,omitempty"`
	PeerEnabled        bool   `json:"peer_enabled"`
	PeerTargetURL      string `json:"peer_target_url,omitempty"`
	PeerHostHeader     string `json:"peer_host_header,omitempty"`
	PeerMaxInFlight    int    `json:"peer_max_in_flight,omitempty"`
}

// ConfigureLeastInFlightPoolResp confirms LeastInFlight pool configuration on HostAgent.
type ConfigureLeastInFlightPoolResp struct {
	HostID        string    `json:"host_id"`
	EnvID         string    `json:"env_id"`
	PoolName      string    `json:"pool_name"`
	Balancer      string    `json:"balancer"`
	TotalBackends int       `json:"total_backends"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// GetLeastInFlightPoolSnapshotReq inspects live per-backend InFlight / MaxInFlight / RequestsTotal counters.
type GetLeastInFlightPoolSnapshotReq struct {
	EnvID string `json:"env_id"`
}

// GetLeastInFlightPoolSnapshotResp returns live LeastInFlight pool metrics from HostAgent.
type GetLeastInFlightPoolSnapshotResp struct {
	HostID           string                              `json:"host_id"`
	EnvID            string                              `json:"env_id"`
	PoolName         string                              `json:"pool_name"`
	Balancer         string                              `json:"balancer"`
	EligibleBackends int                                 `json:"eligible_backends"`
	Backends         []domain.LeastInFlightBackendStatus `json:"backends"`
}

// ============================================================================
// Wave 95 HostAgent RPC Contracts (WuManber [601st], OutOfKilter [602nd]
// & Google Maglev O(1) Consistent-Table Edge Routing / Minimal-Disruption Remap)
// ============================================================================

// CertifyHostWuManberReq asks HostAgent to certify a Wu-Manber (1994) multi-pattern scan (601st).
type CertifyHostWuManberReq struct {
	Spec wumanber.WuManberSpec `json:"spec"`
}

// CertifyHostWuManberResp returns HostAgent's WuManber (601st) report.
type CertifyHostWuManberResp struct {
	HostID          string                  `json:"host_id"`
	SupervisedProcs int                     `json:"supervised_procs"`
	ReceiptPath     string                  `json:"receipt_path"`
	Report          wumanber.WuManberReport `json:"report"`
}

// CertifyHostOutOfKilterReq asks HostAgent to certify a Minty-Fulkerson Out-of-Kilter circulation (602nd).
type CertifyHostOutOfKilterReq struct {
	Spec outofkilter.OutOfKilterSpec `json:"spec"`
}

// CertifyHostOutOfKilterResp returns HostAgent's OutOfKilter (602nd) report.
type CertifyHostOutOfKilterResp struct {
	HostID          string                        `json:"host_id"`
	SupervisedProcs int                           `json:"supervised_procs"`
	ReceiptPath     string                        `json:"receipt_path"`
	Report          outofkilter.OutOfKilterReport `json:"report"`
}

// MaglevPeerSpec defines one remote peer backend inside a multi-host BalanceMaglev pool.
type MaglevPeerSpec struct {
	PeerID    string `json:"peer_id"`
	TargetURL string `json:"target_url"`
	Weight    int    `json:"weight,omitempty"`
	Draining  bool   `json:"draining,omitempty"`
}

// ConfigureMaglevPoolReq configures a BalanceMaglev O(1) permutation-table pool on HostAgent.
type ConfigureMaglevPoolReq struct {
	EnvID              string           `json:"env_id"`
	Domain             string           `json:"domain"`
	MaglevTableSize    int              `json:"maglev_table_size,omitempty"`
	HashKeyHeader      string           `json:"hash_key_header,omitempty"`
	HashKeyCookie      string           `json:"hash_key_cookie,omitempty"`
	HostHeaderOverride string           `json:"host_header_override,omitempty"`
	Peers              []MaglevPeerSpec `json:"peers,omitempty"`
}

// ConfigureMaglevPoolResp confirms BalanceMaglev pool configuration on HostAgent.
type ConfigureMaglevPoolResp struct {
	HostID          string    `json:"host_id"`
	EnvID           string    `json:"env_id"`
	PoolName        string    `json:"pool_name"`
	Balancer        string    `json:"balancer"`
	MaglevTableSize int       `json:"maglev_table_size"`
	TotalBackends   int       `json:"total_backends"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// SetMaglevBackendDrainReq transitions a named backend inside a BalanceMaglev pool into/out of draining.
type SetMaglevBackendDrainReq struct {
	EnvID     string `json:"env_id"`
	BackendID string `json:"backend_id"`
	Draining  bool   `json:"draining"`
}

// GetMaglevPoolSnapshotReq inspects live per-backend Maglev state and request counters.
type GetMaglevPoolSnapshotReq struct {
	EnvID string `json:"env_id"`
}

// GetMaglevPoolSnapshotResp returns live BalanceMaglev pool state from HostAgent.
type GetMaglevPoolSnapshotResp struct {
	HostID           string                       `json:"host_id"`
	EnvID            string                       `json:"env_id"`
	PoolName         string                       `json:"pool_name"`
	Balancer         string                       `json:"balancer"`
	EligibleBackends int                          `json:"eligible_backends"`
	DrainingBackends int                          `json:"draining_backends"`
	Backends         []domain.MaglevBackendStatus `json:"backends"`
}


// ============================================================================
// Wave 96 HostAgent RPC Contracts (CommentzWalter [605th], KleinCycleCanceling [606th]
// & Cross-Host Smooth Weighted Round-Robin Canary Pool)
// ============================================================================

// CertifyHostCommentzWalterReq asks HostAgent to certify a Commentz-Walter (1979) reversed-trie scan (605th).
type CertifyHostCommentzWalterReq struct {
	Spec commentzwalter.CommentzWalterSpec `json:"spec"`
}

// CertifyHostCommentzWalterResp returns HostAgent's CommentzWalter (605th) report.
type CertifyHostCommentzWalterResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          commentzwalter.CommentzWalterReport `json:"report"`
}

// CertifyHostKleinCycleCancelingReq asks HostAgent to certify a Klein (1967) negative-cycle flow (606th).
type CertifyHostKleinCycleCancelingReq struct {
	Spec kleincyclecanceling.KleinCycleCancelingSpec `json:"spec"`
}

// CertifyHostKleinCycleCancelingResp returns HostAgent's KleinCycleCanceling (606th) report.
type CertifyHostKleinCycleCancelingResp struct {
	HostID          string                                        `json:"host_id"`
	SupervisedProcs int                                           `json:"supervised_procs"`
	ReceiptPath     string                                        `json:"receipt_path"`
	Report          kleincyclecanceling.KleinCycleCancelingReport `json:"report"`
}

// ConfigureWeightedCanaryPoolReq configures a cross-host Smooth Weighted Round-Robin canary pool.
type ConfigureWeightedCanaryPoolReq struct {
	EnvID              string `json:"env_id"`
	Domain             string `json:"domain"`
	CanaryTargetURL    string `json:"canary_target_url,omitempty"`
	CanaryWeightPct    int    `json:"canary_weight_pct"` // 0..100
	HostHeaderOverride string `json:"host_header_override,omitempty"`
}

// ConfigureWeightedCanaryPoolResp confirms cross-host weighted canary pool weights on HostAgent.
type ConfigureWeightedCanaryPoolResp struct {
	HostID          string    `json:"host_id"`
	EnvID           string    `json:"env_id"`
	PoolName        string    `json:"pool_name"`
	Balancer        string    `json:"balancer"`
	StableWeightPct int       `json:"stable_weight_pct"`
	CanaryWeightPct int       `json:"canary_weight_pct"`
	TotalBackends   int       `json:"total_backends"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ============================================================================
// Wave 97 HostAgent RPC Contracts (BaezaYatesGonnet [609th], BarahonaTardos [610th]
// & Cross-Host Blue/Green Active-Standby Evacuation Pool)
// ============================================================================

// CertifyHostBaezaYatesGonnetReq asks HostAgent to certify a Baeza-Yates & Gonnet (1992) Shift-Or / k-mismatch scan (609th).
type CertifyHostBaezaYatesGonnetReq struct {
	Spec baezayatesgonnet.BaezaYatesGonnetSpec `json:"spec"`
}

// CertifyHostBaezaYatesGonnetResp returns HostAgent's BaezaYatesGonnet (609th) report.
type CertifyHostBaezaYatesGonnetResp struct {
	HostID          string                                  `json:"host_id"`
	SupervisedProcs int                                     `json:"supervised_procs"`
	ReceiptPath     string                                  `json:"receipt_path"`
	Report          baezayatesgonnet.BaezaYatesGonnetReport `json:"report"`
}

// CertifyHostBarahonaTardosReq asks HostAgent to certify a Barahona & Tardos (1989) disjoint cycle-canceling flow (610th).
type CertifyHostBarahonaTardosReq struct {
	Spec barahonatardos.BarahonaTardosSpec `json:"spec"`
}

// CertifyHostBarahonaTardosResp returns HostAgent's BarahonaTardos (610th) report.
type CertifyHostBarahonaTardosResp struct {
	HostID          string                              `json:"host_id"`
	SupervisedProcs int                                 `json:"supervised_procs"`
	ReceiptPath     string                              `json:"receipt_path"`
	Report          barahonatardos.BarahonaTardosReport `json:"report"`
}

// ConfigureBlueGreenStandbyPoolReq configures an active-standby cross-host Blue/Green pool with DrainTimeout enforcement.
type ConfigureBlueGreenStandbyPoolReq struct {
	EnvID              string `json:"env_id"`
	Domain             string `json:"domain"`
	StandbyTargetURL   string `json:"standby_target_url"`
	DrainTimeoutMS     int64  `json:"drain_timeout_ms"`
	ActiveSlot         string `json:"active_slot"` // "blue" | "green"
	HostHeaderOverride string `json:"host_header_override,omitempty"`
}

// SwitchBlueGreenActiveBackendReq atomically switches the active serving slot ("blue" | "green") while draining the outgoing slot.
type SwitchBlueGreenActiveBackendReq struct {
	EnvID      string `json:"env_id"`
	TargetSlot string `json:"target_slot"` // "blue" | "green"
}

// BlueGreenStandbyPoolResp reports live per-slot Drain/Healthy states from EdgeProxy.Snapshot().
type BlueGreenStandbyPoolResp struct {
	HostID            string    `json:"host_id"`
	EnvID             string    `json:"env_id"`
	PoolName          string    `json:"pool_name"`
	ActiveSlot        string    `json:"active_slot"`
	BlueBackendState  string    `json:"blue_backend_state"`
	GreenBackendState string    `json:"green_backend_state"`
	DrainTimeoutMS    int64     `json:"drain_timeout_ms"`
	EligibleBackends  int       `json:"eligible_backends"`
	DrainingBackends  int       `json:"draining_backends"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// ============================================================================
// Wave 98 HostAgent RPC Contracts (MyersBitVector [613th], WeintraubCycle [614th]
// & Dual-Protocol L4 TCP + HTTP Atomic Coordinated Cutover)
// ============================================================================

// CertifyHostMyersBitVectorReq asks HostAgent to certify a Gene Myers (1999) bit-vector Levenshtein scan (613th).
type CertifyHostMyersBitVectorReq struct {
	Spec myersbitvector.MyersBitVectorSpec `json:"spec"`
}

// CertifyHostMyersBitVectorResp returns HostAgent's MyersBitVector (613th) report.
type CertifyHostMyersBitVectorResp struct {
	HostID          string                               `json:"host_id"`
	SupervisedProcs int                                  `json:"supervised_procs"`
	ReceiptPath     string                               `json:"receipt_path"`
	Report          myersbitvector.MyersBitVectorReport  `json:"report"`
}

// CertifyHostWeintraubCycleReq asks HostAgent to certify a Weintraub (1974) assignment cycle-canceling flow (614th).
type CertifyHostWeintraubCycleReq struct {
	Spec weintraubcyclecanceling.WeintraubCycleSpec `json:"spec"`
}

// CertifyHostWeintraubCycleResp returns HostAgent's WeintraubCycle (614th) report.
type CertifyHostWeintraubCycleResp struct {
	HostID          string                                       `json:"host_id"`
	SupervisedProcs int                                          `json:"supervised_procs"`
	ReceiptPath     string                                       `json:"receipt_path"`
	Report          weintraubcyclecanceling.WeintraubCycleReport `json:"report"`
}

// ExecuteDualProtocolCutoverReq asks HostAgent to verify BOTH candidate HTTP readiness AND candidate L4 TCP
// readiness before atomically cutting over both protocols in lockstep (aborting both if either fails).
type ExecuteDualProtocolCutoverReq struct {
	EnvID              string `json:"env_id"`
	Domain             string `json:"domain"`
	HTTPTargetURL      string `json:"http_target_url"`
	HTTPReadyPath      string `json:"http_ready_path,omitempty"`
	TCPTargetAddr      string `json:"tcp_target_addr"`
	HostHeaderOverride string `json:"host_header_override,omitempty"`
}

// ExecuteDualProtocolCutoverResp reports dual-protocol readiness, commit/abort status, and active L4 TCP target.
type ExecuteDualProtocolCutoverResp struct {
	HostID              string    `json:"host_id"`
	EnvID               string    `json:"env_id"`
	CandidateHTTPReady  bool      `json:"candidate_http_ready"`
	CandidateTCPReady   bool      `json:"candidate_tcp_ready"`
	Committed           bool      `json:"committed"`
	ActiveTCPTargetAddr string    `json:"active_tcp_target_addr"`
	TCPEdgeListenAddr   string    `json:"tcp_edge_listen_addr"`
	AbortReason         string    `json:"abort_reason,omitempty"`
	UpdatedAt           time.Time `json:"updated_at"`
}
