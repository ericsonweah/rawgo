// Package contracts defines the versioned control-to-agent RPC contracts (rawx.agent/v1)
// and the supported RawGo deployment profile (rawgo-service/v1) for RawXForge.
package contracts

import (
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

const (
	AgentServiceName    = "rawx.agent"
	AgentContractV1     = "v1"
	DefaultProfileName  = "rawgo-service/v1"
	MetadataAgentSecret = "x-rawx-agent-token"
)

// RawGoServiceProfileV1 returns the versioned deployment profile for multi-protocol
// RawGo services running on Unix hosts (darwin/amd64, darwin/arm64, linux/amd64, linux/arm64).
func RawGoServiceProfileV1(appSchemaVersion, minSchemaVersion int) deploy.DeploymentProfile {
	if appSchemaVersion <= 0 {
		appSchemaVersion = 1
	}
	if minSchemaVersion <= 0 {
		minSchemaVersion = 1
	}
	return deploy.DeploymentProfile{
		SchemaVersion:    deploy.ProfileSchemaV1,
		Name:             DefaultProfileName,
		Ecosystem:        "rawgo",
		BuildCommand:     []string{"go", "build", "-trimpath", "-o", "bin/forge-workload", "./cmd/forge-workload"},
		Entrypoint:       "bin/forge-workload",
		HealthPath:       "/healthz",
		HealthTimeout:    4 * time.Second,
		PersistentDirs:   []string{"data"},
		NetworkProtocols: []string{"http", "https", "ws", "tcp", "udp"},
		AppSchemaVersion: appSchemaVersion,
		MinSchemaVersion: minSchemaVersion,
		AllowedEnvKeys: []string{
			"WORKLOAD_RELEASE_VERSION",
			"WORKLOAD_SCHEMA_VERSION",
			"WORKLOAD_MIN_SCHEMA_VERSION",
			"WORKLOAD_FAIL_HEALTH",
			"WORKLOAD_SECRET_KEY",
		},
		RequiredHostOS: []string{"darwin", "linux"},
		Metadata: map[string]string{
			"toolchain": "go1.27",
		},
	}
}

// InspectHostReq queries host readiness, OS/arch, and active environments.
type InspectHostReq struct {
	HostID string `json:"host_id"`
}

// InspectHostResp reports host agent status and running environments.
type InspectHostResp struct {
	HostID            string   `json:"host_id"`
	GOOS              string   `json:"goos"`
	GOARCH            string   `json:"goarch"`
	ContractVersion   string   `json:"contract_version"`
	HTTPAddr          string   `json:"http_addr"`
	HTTPSAddr         string   `json:"https_addr"`
	ActiveEnvs        []string `json:"active_envs"`
	ManagedProcessCnt int      `json:"managed_process_cnt"`
}

// StageAndVerifyReq transfers an OCI artifact bundle + Ed25519 attestation to the host,
// stages it into an immutable releases/<id> directory, launches a candidate instance,
// and executes multi-protocol pre-cutover health checks BEFORE any live traffic switches.
type StageAndVerifyReq struct {
	EnvID          string                     `json:"env_id"`
	Domain         string                     `json:"domain"`
	ReleaseID      string                     `json:"release_id"`
	Epoch          uint64                     `json:"epoch"`
	ManifestDigest string                     `json:"manifest_digest"`
	Files          map[string][]byte          `json:"files"`
	ImageConfig    deploy.OCIImageConfig      `json:"image_config"`
	Annotations    map[string]string          `json:"annotations,omitempty"`
	Profile        deploy.DeploymentProfile   `json:"profile"`
	Attestation    deploy.ArtifactAttestation `json:"attestation"`
	EnvVars        map[string]string          `json:"env_vars,omitempty"`
	SecretKeys     []string                   `json:"secret_keys,omitempty"`
}

// StageAndVerifyResp confirms candidate readiness across HTTP, WS, TCP, and UDP.
type StageAndVerifyResp struct {
	EnvID         string `json:"env_id"`
	ReleaseID     string `json:"release_id"`
	Epoch         uint64 `json:"epoch"`
	CandidateHTTP string `json:"candidate_http"`
	CandidateTCP  string `json:"candidate_tcp"`
	CandidateUDP  string `json:"candidate_udp"`
	HealthSummary string `json:"health_summary"`
}

// ActivateCutoverReq atomically switches the environment's `current` symlink,
// HTTP/HTTPS/WS proxy backend pool, and TCP/UDP forwarders to a verified candidate release.
type ActivateCutoverReq struct {
	EnvID     string `json:"env_id"`
	Domain    string `json:"domain"`
	ReleaseID string `json:"release_id"`
	Epoch     uint64 `json:"epoch"`
}

// ActivateCutoverResp reports the live serving state after atomic cutover.
type ActivateCutoverResp struct {
	EnvID            string    `json:"env_id"`
	ActiveReleaseID  string    `json:"active_release_id"`
	Epoch            uint64    `json:"epoch"`
	CurrentSchemaVer int       `json:"current_schema_ver"`
	HTTPAddr         string    `json:"http_addr"`
	HTTPSAddr        string    `json:"https_addr"`
	TCPEdgeAddr      string    `json:"tcp_edge_addr"`
	UDPEdgeAddr      string    `json:"udp_edge_addr"`
	ActivatedAt      time.Time `json:"activated_at"`
}

// RollbackCutoverReq switches live serving back to an immutable previous release,
// enforcing schema compatibility unless persistent data was restored first.
type RollbackCutoverReq struct {
	EnvID                   string `json:"env_id"`
	Domain                  string `json:"domain"`
	TargetReleaseID         string `json:"target_release_id"`
	Epoch                   uint64 `json:"epoch"`
	AllowIncompatibleSchema bool   `json:"allow_incompatible_schema"`
}

// RollbackCutoverResp reports the recovered live serving release and elapsed cutover latency.
type RollbackCutoverResp struct {
	EnvID            string    `json:"env_id"`
	ActiveReleaseID  string    `json:"active_release_id"`
	Epoch            uint64    `json:"epoch"`
	CurrentSchemaVer int       `json:"current_schema_ver"`
	ElapsedMillis    int64     `json:"elapsed_millis"`
	RecoveredAt      time.Time `json:"recovered_at"`
}

// RecordRestoredSchemaReq updates the release layout's recorded persistent schema version
// after an operator restores persistent data from a verified backup.
type RecordRestoredSchemaReq struct {
	EnvID         string `json:"env_id"`
	SchemaVersion int    `json:"schema_version"`
}

// RecordRestoredSchemaResp confirms the updated persistent schema version.
type RecordRestoredSchemaResp struct {
	EnvID            string `json:"env_id"`
	CurrentSchemaVer int    `json:"current_schema_ver"`
}

// InspectEnvironmentReq queries the live observed state of an environment on the host
// (used both by operators and by crash-reconciliation of StatusUncertain deployments).
type InspectEnvironmentReq struct {
	EnvID string `json:"env_id"`
}

// InspectEnvironmentResp returns the authoritative observed host state for env_id.
type InspectEnvironmentResp struct {
	EnvID            string   `json:"env_id"`
	ActiveReleaseID  string   `json:"active_release_id"`
	LastEpoch        uint64   `json:"last_epoch"`
	CurrentSchemaVer int      `json:"current_schema_ver"`
	SharedDataDir    string   `json:"shared_data_dir"`
	HTTPAddr         string   `json:"http_addr"`
	HTTPSAddr        string   `json:"https_addr"`
	TCPEdgeAddr      string   `json:"tcp_edge_addr"`
	UDPEdgeAddr      string   `json:"udp_edge_addr"`
	RecentLogs       []string `json:"recent_logs,omitempty"`
}
