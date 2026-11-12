package main

const (
	// DemoSREEmail is the seeded SRE administrator account with full Vault KMS, Rollout, Runbook, and Compliance permissions.
	DemoSREEmail = "sre@rawcloud.local"
	// DemoSREPass is the seeded SRE administrator password for local verification.
	DemoSREPass = "sre-admin-2026"

	// DemoAuditorEmail is the seeded compliance auditor account with read/search/PDF permissions only.
	DemoAuditorEmail = "auditor@rawcloud.local"
	// DemoAuditorPass is the seeded compliance auditor password for local verification.
	DemoAuditorPass = "auditor-ro-2026"

	// DefaultKEKName is the primary KMS Key-Encryption-Key ring managed in Ops.Vault.
	DefaultKEKName = "default-ops-kek"

	// ZeroTrustCanaryFlagKey is the progressive blast-radius feature gate in Commerce.Features.
	ZeroTrustCanaryFlagKey = "zero-trust-canary-gate"
)

// LoginInput validates interactive control-plane sign-in credentials.
type LoginInput struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required,min=8"`
}

// CreateSecretInput validates creating or updating an envelope-encrypted Vault KMS secret.
type CreateSecretInput struct {
	Name      string `json:"name" validate:"required,min=3,max=64"`
	Plaintext string `json:"plaintext" validate:"required,min=4,max=4096"`
}

// RotateSecretInput validates a KMS KEK rotation and envelope re-wrap operation.
type RotateSecretInput struct {
	Name string `json:"name" validate:"required,min=3,max=64"`
}

// StartRolloutInput validates initiating a progressive Blue/Green + Canary service deployment.
type StartRolloutInput struct {
	ServiceName string `json:"service_name" validate:"required,min=3,max=64"`
	VersionTag  string `json:"version_tag" validate:"required,min=2,max=48"`
}

// AdvanceRolloutInput validates advancing or promoting an active canary rollout wave.
type AdvanceRolloutInput struct {
	ServiceName string `json:"service_name" validate:"required,min=3,max=64"`
}

// RollbackRolloutInput validates an immediate SLO or operator-triggered canary rollback.
type RollbackRolloutInput struct {
	ServiceName string `json:"service_name" validate:"required,min=3,max=64"`
	Reason      string `json:"reason" validate:"required,min=4,max=240"`
}

// CreateRunbookInput validates publishing a new SRE incident runbook indexed into FTS5 + HNSW.
type CreateRunbookInput struct {
	Code        string `json:"code" validate:"required,min=4,max=24"`
	Title       string `json:"title" validate:"required,min=6,max=140"`
	Severity    string `json:"severity" validate:"required,oneof=low medium high critical"`
	Summary     string `json:"summary" validate:"required,min=10,max=320"`
	Remediation string `json:"remediation" validate:"required,min=16,max=8000"`
}

// SearchRunbookInput validates a hybrid SQLite FTS5 + HNSW vector runbook remediation query.
type SearchRunbookInput struct {
	Query string `json:"query" validate:"required,min=2,max=200"`
	Limit int    `json:"limit,omitempty"`
}

// ManagedSecretRecord represents an envelope-encrypted secret stored in SQLite managed_secrets.
type ManagedSecretRecord struct {
	ID            int64  `json:"id" db:"id"`
	Name          string `json:"name" db:"name"`
	KEKName       string `json:"kek_name" db:"kek_name"`
	KeyVersion    int    `json:"key_version" db:"key_version"`
	CiphertextB64 string `json:"ciphertext_b64" db:"ciphertext_b64"`
	RotatedBy     string `json:"rotated_by" db:"rotated_by"`
	UpdatedAt     string `json:"updated_at" db:"updated_at"`
}

// DecryptedSecretView represents an authorized in-memory envelope decryption result (never persisted in plaintext).
type DecryptedSecretView struct {
	Name       string `json:"name"`
	KEKName    string `json:"kek_name"`
	KeyVersion int    `json:"key_version"`
	Plaintext  string `json:"plaintext"`
	RotatedBy  string `json:"rotated_by"`
	UpdatedAt  string `json:"updated_at"`
}

// ServiceRolloutRecord represents a persisted service deployment state synchronized with Ops.Rollouts & Ops.SlotTracker.
type ServiceRolloutRecord struct {
	ID           int64  `json:"id" db:"id"`
	ServiceName  string `json:"service_name" db:"service_name"`
	VersionTag   string `json:"version_tag" db:"version_tag"`
	Phase        string `json:"phase" db:"phase"`
	CanaryWeight int    `json:"canary_weight" db:"canary_weight"`
	StableWeight int    `json:"stable_weight"`
	ActiveSlot   string `json:"active_slot,omitempty"`
	UpdatedAt    string `json:"updated_at" db:"updated_at"`
}

// RunbookRecord represents an SRE incident remediation runbook stored in SQLite and synced to FTS5 + HNSW.
type RunbookRecord struct {
	ID          int64  `json:"id" db:"id"`
	Code        string `json:"code" db:"code"`
	Title       string `json:"title" db:"title"`
	Severity    string `json:"severity" db:"severity"`
	Summary     string `json:"summary" db:"summary"`
	Remediation string `json:"remediation" db:"remediation"`
}

// HybridRunbookHit represents a Reciprocal Rank Fusion hit combining SQLite v0.3.0 FTS5 (BM25 + <mark> snippet) and AI.Vectors HNSW.
type HybridRunbookHit struct {
	Code        string  `json:"code"`
	Title       string  `json:"title"`
	Severity    string  `json:"severity"`
	Summary     string  `json:"summary"`
	Remediation string  `json:"remediation"`
	Snippet     string  `json:"snippet"`
	FTSBM25     float64 `json:"fts_bm25"`
	VectorScore float64 `json:"vector_score"`
	HybridScore float64 `json:"hybrid_score"`
	FTSRank     int     `json:"fts_rank"`
	VectorRank  int     `json:"vector_rank"`
}

// ComplianceEventRecord represents an append-only immutable compliance ledger entry protected by SQLite BEFORE UPDATE/DELETE RAISE(ABORT) triggers.
type ComplianceEventRecord struct {
	ID        int64  `json:"id" db:"id"`
	Actor     string `json:"actor" db:"actor"`
	EventKind string `json:"event_kind" db:"event_kind"`
	Target    string `json:"target" db:"target"`
	Detail    string `json:"detail" db:"detail"`
	CreatedAt string `json:"created_at" db:"created_at"`
}

// ColdComplianceSnapshotReport summarizes a cross-database ATTACH DATABASE cold compliance archive operation.
type ColdComplianceSnapshotReport struct {
	ColdDatabasePath  string `json:"cold_database_path"`
	MainEventCount    int    `json:"main_event_count"`
	ColdArchivedCount int    `json:"cold_archived_count"`
	JoinedParityCount int    `json:"joined_parity_count"`
	ParityVerified    bool   `json:"parity_verified"`
	SnapshottedAt     string `json:"snapshotted_at"`
}

// CloudStats summarizes live telemetry across Core MVC + all 6 domain packs (41 active primitives).
type CloudStats struct {
	AppName             string   `json:"app_name"`
	Kernel              string   `json:"kernel"`
	ActivePrimitives    int      `json:"active_primitives"`
	Extensions          []string `json:"extensions"`
	ExtensionCSV        string   `json:"extension_csv"`
	ManagedSecrets      int      `json:"managed_secrets"`
	LatestKEKVersion    int      `json:"latest_kek_version"`
	VaultInitialized    bool     `json:"vault_initialized"`
	VaultSealed         bool     `json:"vault_sealed"`
	ACMEConfigured      bool     `json:"acme_configured"`
	ActiveRollouts      int      `json:"active_rollouts"`
	PromotedRollouts    int      `json:"promoted_rollouts"`
	IncidentRunbooks    int      `json:"incident_runbooks"`
	VectorCount         int      `json:"vector_count"`
	ComplianceEvents    int      `json:"compliance_events"`
	ColdArchivedEvents  int      `json:"cold_archived_events"`
	CanaryGateEnabled   bool     `json:"canary_gate_enabled"`
	StoredSpans         int      `json:"stored_spans"`
	WAFBlockedEvents    int      `json:"waf_blocked_events"`
	SLOAvailabilitySLI  float64  `json:"slo_availability_sli"`
	SLOBurnRate         float64  `json:"slo_burn_rate"`
	HTTP3Addr           string   `json:"http3_addr,omitempty"`
}

// LiveCloudEvent is broadcast in real time over SSE (/events/stream) and TLS 1.3 HTTP/3 WebTransport (/wt/events).
type LiveCloudEvent struct {
	Kind      string `json:"kind"`
	Target    string `json:"target"`
	Phase     string `json:"phase,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Timestamp string `json:"timestamp"`
}
