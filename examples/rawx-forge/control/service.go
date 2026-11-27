// Package control implements the RawXForge Management Control Plane on top of mvc.App.
// It orchestrates host enrollment, scoped Vault credentials, RBAC policies, Ed25519-attested
// OCI release artifacts, HMAC-verified Git repository webhooks, durable queue deployments
// with crash reconciliation, schema-aware rollbacks, and separate persistent-data recovery.
package control

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-forge/contracts"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

const (
	JobTypeDeploy   = "forge.deploy"
	JobTypeRollback = "forge.rollback"
)

// Options configures a RawXForge management control plane rooted at DataDir.
type Options struct {
	DataDir             string
	TrustedBuilderPub   ed25519.PublicKey
	BuilderPriv         ed25519.PrivateKey
	WebhookSecret       []byte
	LeaseDuration       time.Duration
	FaultAfterActivate  func(jobID, envID, releaseID string) error
}

// HostRecord describes an enrolled customer host.
type HostRecord struct {
	HostID    string    `json:"host_id"`
	TenantID  string    `json:"tenant_id"`
	RPCAddr   string    `json:"rpc_addr"`
	TokenID   string    `json:"token_id"`
	GOOS      string    `json:"goos"`
	GOARCH    string    `json:"goarch"`
	CreatedAt time.Time `json:"created_at"`
}

// EnvironmentRecord describes a registered project environment bound to an enrolled host.
type EnvironmentRecord struct {
	EnvID           string    `json:"env_id"`
	TenantID        string    `json:"tenant_id"`
	ProjectID       string    `json:"project_id"`
	HostID          string    `json:"host_id"`
	Domain          string    `json:"domain"`
	ActiveReleaseID string    `json:"active_release_id"`
	CreatedAt       time.Time `json:"created_at"`
}

// ReleaseArtifact holds the immutable OCI artifact bundle, build provenance, and Ed25519 attestation.
type ReleaseArtifact struct {
	ReleaseID      string                     `json:"release_id"`
	TenantID       string                     `json:"tenant_id"`
	ProjectID      string                     `json:"project_id"`
	ManifestDigest string                     `json:"manifest_digest"`
	Files          map[string][]byte          `json:"files"`
	ImageConfig    deploy.OCIImageConfig      `json:"image_config"`
	Annotations    map[string]string          `json:"annotations"`
	Profile        deploy.DeploymentProfile   `json:"profile"`
	Attestation    deploy.ArtifactAttestation `json:"attestation"`
	EnvVars        map[string]string          `json:"env_vars,omitempty"`
}

// BuildReleaseRequest describes inputs for building and signing an attested OCI release.
type BuildReleaseRequest struct {
	TenantID         string
	ActorID          string
	ProjectID        string
	ReleaseID        string
	SourceRevision   string
	WorkloadBinBytes []byte
	AppSchemaVersion int
	MinSchemaVersion int
	FailHealth       bool
	SigningPrivKey   ed25519.PrivateKey
}

// DeployRequest submits a release deployment to an environment.
type DeployRequest struct {
	TenantID       string
	ActorID        string
	EnvID          string
	ReleaseID      string
	IdempotencyKey string
}

// RollbackRequest submits an operator rollback on an environment.
type RollbackRequest struct {
	TenantID                string
	ActorID                 string
	EnvID                   string
	TargetReleaseID         string
	AllowIncompatibleSchema bool
}

// Service is the RawXForge Management Control Plane.
type Service struct {
	App               *mvc.App
	DataDir           string
	TrustedBuilderPub ed25519.PublicKey
	BuilderPriv       ed25519.PrivateKey
	WebhookVerifier   *security.WebhookVerifier
	WebhookSigner     *security.WebhookSigner

	mu              sync.RWMutex
	hostCAPools     map[string]*x509.CertPool
	cachedBinLayers map[string]deploy.OCIDescriptor
	faultAfterAct   func(jobID, envID, releaseID string) error
	stageCallCount  int
	cutoverCount    int
}

// Open initializes or reopens the RawXForge control plane on mvc.App.
func Open(ctx context.Context, opts Options) (*Service, error) {
	dataDir := filepath.Clean(strings.TrimSpace(opts.DataDir))
	if dataDir == "" {
		return nil, errors.New("forge control: DataDir is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}

	pubKey := opts.TrustedBuilderPub
	privKey := opts.BuilderPriv
	if len(pubKey) == 0 && len(privKey) == 0 {
		keyPath := filepath.Join(dataDir, "builder_ed25519.json")
		if raw, err := os.ReadFile(keyPath); err == nil {
			var kp struct {
				PubHex  string `json:"pub_hex"`
				PrivHex string `json:"priv_hex"`
			}
			if json.Unmarshal(raw, &kp) == nil {
				pubKey, _ = hex.DecodeString(kp.PubHex)
				privKey, _ = hex.DecodeString(kp.PrivHex)
			}
		}
		if len(pubKey) == 0 {
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return nil, err
			}
			pubKey, privKey = pub, priv
			raw, _ := json.Marshal(map[string]string{
				"pub_hex":  hex.EncodeToString(pubKey),
				"priv_hex": hex.EncodeToString(privKey),
			})
			_ = os.WriteFile(keyPath, raw, 0o600)
		}
	}

	whSecret := opts.WebhookSecret
	if len(whSecret) == 0 {
		whSecret = []byte("rawx-forge-default-webhook-hmac-secret-32b!")
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawXForge")
	cfg.Set("APP_ENV", "production")
	cfg.Set("APP_SECRET", "rawx-forge-mvc-master-key-32byte!!")
	cfg.Set("QUEUE_WORKERS", "0")
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: dataDir,
	})
	if err != nil {
		return nil, err
	}
	if opts.LeaseDuration > 0 {
		// Reconfigure queue lease duration when fast stale-worker reaping is exercised in tests
		_ = app.Queue.Shutdown(ctx)
		jq, qerr := queue.New(queue.Options{
			StoragePath:            filepath.Join(dataDir, "queue", "jobs.json"),
			MaxPending:             512,
			MaxPendingPerTenant:    64,
			MaxInFlight:            8,
			MaxConcurrentPerTenant: 4,
			DefaultMaxRetries:      2,
			RetryBackoff:           25 * time.Millisecond,
			PollInterval:           15 * time.Millisecond,
			LeaseDuration:          opts.LeaseDuration,
			ShutdownCancelInFlight: true,
		})
		if qerr != nil {
			_ = app.Shutdown(ctx)
			return nil, qerr
		}
		app.Queue = jq
	}

	mig, err := store.NewMigrator(app.DB, store.Migration{
		Version: 1,
		Name:    "forge_control_plane_tables",
		Up: func(tx *store.Tx) error {
			if err := tx.CreateTable(store.TableSchema{
				Name: "forge_hosts",
				Columns: []store.ColumnDef{
					{Name: "tenant_id", Required: true, Index: true},
					{Name: "record_json", Required: true},
				},
			}); err != nil {
				return err
			}
			if err := tx.CreateTable(store.TableSchema{
				Name: "forge_environments",
				Columns: []store.ColumnDef{
					{Name: "tenant_id", Required: true, Index: true},
					{Name: "project_id", Required: true, Index: true},
					{Name: "record_json", Required: true},
				},
			}); err != nil {
				return err
			}
			return tx.CreateTable(store.TableSchema{
				Name: "forge_releases",
				Columns: []store.ColumnDef{
					{Name: "tenant_id", Required: true, Index: true},
					{Name: "project_id", Required: true, Index: true},
					{Name: "manifest_digest", Required: true, Index: true},
				},
			})
		},
	})
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}
	if _, err := mig.Up(ctx); err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}

	whSigner, err := security.NewWebhookSigner(whSecret)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}
	whVerifier, err := security.NewWebhookVerifier(security.WebhookVerifierOptions{
		Secrets:         [][]byte{whSecret},
		Tolerance:       5 * time.Minute,
		MaxBodyBytes:    1 << 20,
		SignatureHeader: "X-RawX-Signature",
		NonceStore:      app.SecurityNonceStore,
	})
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}

	svc := &Service{
		App:               app,
		DataDir:           dataDir,
		TrustedBuilderPub: pubKey,
		BuilderPriv:       privKey,
		WebhookVerifier:   whVerifier,
		WebhookSigner:     whSigner,
		hostCAPools:       make(map[string]*x509.CertPool),
		cachedBinLayers:   make(map[string]deploy.OCIDescriptor),
		faultAfterAct:     opts.FaultAfterActivate,
	}
	svc.registerQueueHandlers()
	svc.registerHTTPRoutes()
	return svc, nil
}

// CompileWorkloadBinary builds cmd/forge-workload into outputBin using only the local Go toolchain
// and returns a deterministic POSIX exec entrypoint wrapper for packaging into OCI release layers.
func CompileWorkloadBinary(ctx context.Context, forgeModuleDir, outputBin string) ([]byte, error) {
	absBin, err := filepath.Abs(outputBin)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags=-s -w", "-o", absBin, "./cmd/forge-workload")
	cmd.Dir = forgeModuleDir
	cmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"CGO_ENABLED=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("compile forge-workload failed: %w: %s", err, string(out))
	}
	return []byte("#!/bin/sh\nexec \"" + absBin + "\" \"$@\"\n"), nil
}

// BootstrapOperator configures tenant RBAC roles for Forge operators.
func (s *Service) BootstrapOperator(ctx context.Context, tenantID, actorID string) error {
	if err := s.App.Access.DefineRole(ctx, access.RoleDefinition{
		TenantID: tenantID,
		Name:     "forge-operator",
		Permissions: []string{
			"host:enroll", "host:credentials", "project:manage",
			"release:build", "release:deploy", "release:rollback", "data:backup",
		},
	}); err != nil {
		return err
	}
	return s.App.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra-" + tenantID + "-" + actorID,
		TenantID:  tenantID,
		SubjectID: actorID,
		Role:      "forge-operator",
	})
}

// RegisterHostCA registers the TLS Root CA pool for an enrolled host agent.
func (s *Service) RegisterHostCA(hostID string, pool *x509.CertPool) {
	s.mu.Lock()
	s.hostCAPools[hostID] = pool
	s.mu.Unlock()
}

// EnrollHost issues a scoped Vault bearer credential, stores it encrypted in Vault,
// returns the SHA-256 hash to install on the disposable host, and verifies connectivity.
func (s *Service) EnrollHost(
	ctx context.Context,
	tenantID, actorID, hostID, rpcAddr string,
	caPool *x509.CertPool,
	applyTokenHashOnHost func(hashes []string) error,
) (HostRecord, error) {
	if err := s.authorize(ctx, tenantID, actorID, "host:enroll", "host", hostID); err != nil {
		return HostRecord{}, err
	}
	s.RegisterHostCA(hostID, caPool)

	issued, err := s.App.Vault.Engine.IssueScopedToken(tenantID, "forge-agent:"+hostID, []string{"host:deploy"}, 2*time.Hour)
	if err != nil {
		return HostRecord{}, err
	}
	rawToken := issued.RawToken
	if err := s.App.Vault.Engine.PutTenantSecret(tenantID, tenantID, "hosts/"+hostID, map[string]string{
		"agent_token": rawToken,
		"token_id":    issued.Record.TokenID,
	}); err != nil {
		return HostRecord{}, err
	}

	sum := sha256.Sum256([]byte(rawToken))
	tokHash := hex.EncodeToString(sum[:])
	if applyTokenHashOnHost != nil {
		if err := applyTokenHashOnHost([]string{tokHash}); err != nil {
			return HostRecord{}, err
		}
	}

	cli, tok, err := s.dialHostRPC(tenantID, hostID, rpcAddr)
	if err != nil {
		return HostRecord{}, err
	}
	defer func() { _ = cli.Close() }()

	insp, err := rpc.CallTyped[contracts.InspectHostReq, contracts.InspectHostResp](
		ctx, cli, contracts.AgentServiceName, "InspectHost",
		contracts.InspectHostReq{HostID: hostID},
		rpc.CallOptions{
			Version:  contracts.AgentContractV1,
			Metadata: rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	)
	if err != nil {
		return HostRecord{}, fmt.Errorf("enroll host inspect failed: %w", err)
	}

	rec := HostRecord{
		HostID:    hostID,
		TenantID:  tenantID,
		RPCAddr:   rpcAddr,
		TokenID:   issued.Record.TokenID,
		GOOS:      insp.GOOS,
		GOARCH:    insp.GOARCH,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.saveRecord(ctx, "forge_hosts", hostID, store.Record{
		"id":          hostID,
		"tenant_id":   tenantID,
		"record_json": mustJSON(rec),
	}); err != nil {
		return HostRecord{}, err
	}
	s.appendAudit(ctx, tenantID, actorID, "", hostID, "host.enrolled", map[string]any{
		"rpc_addr": rpcAddr,
		"goos":     insp.GOOS,
		"goarch":   insp.GOARCH,
		"token_id": issued.Record.TokenID,
	})
	return rec, nil
}

// RotateHostCredential rotates the scoped Vault token for hostID with a grace window,
// updates Vault encrypted storage, and returns both active + grace token hashes for the host.
func (s *Service) RotateHostCredential(ctx context.Context, tenantID, actorID, hostID string, grace time.Duration) (newTokenHash, oldTokenHash, newTokenID string, err error) {
	if err := s.authorize(ctx, tenantID, actorID, "host:credentials", "host", hostID); err != nil {
		return "", "", "", err
	}
	sec, err := s.App.Vault.Engine.GetTenantSecret(tenantID, tenantID, "hosts/"+hostID)
	if err != nil {
		return "", "", "", err
	}
	oldRaw := sec["agent_token"]
	oldID := sec["token_id"]
	oldSum := sha256.Sum256([]byte(oldRaw))
	oldTokenHash = hex.EncodeToString(oldSum[:])

	rotated, err := s.App.Vault.Engine.RotateScopedToken(oldID, 2*time.Hour)
	if err != nil {
		return "", "", "", err
	}
	newRaw := rotated.RawToken
	if err := s.App.Vault.Engine.PutTenantSecret(tenantID, tenantID, "hosts/"+hostID, map[string]string{
		"agent_token": newRaw,
		"token_id":    rotated.Record.TokenID,
	}); err != nil {
		return "", "", "", err
	}
	newSum := sha256.Sum256([]byte(newRaw))
	newTokenHash = hex.EncodeToString(newSum[:])
	s.appendAudit(ctx, tenantID, actorID, "", hostID, "host.credential_rotated", map[string]any{
		"old_token_id": oldID,
		"new_token_id": rotated.Record.TokenID,
		"grace_sec":    int(grace.Seconds()),
	})
	return newTokenHash, oldTokenHash, rotated.Record.TokenID, nil
}

// RevokeHostCredential revokes a scoped Vault token immediately.
func (s *Service) RevokeHostCredential(ctx context.Context, tenantID, actorID, hostID, tokenID string) error {
	if err := s.authorize(ctx, tenantID, actorID, "host:credentials", "host", hostID); err != nil {
		return err
	}
	if err := s.App.Vault.Engine.RevokeScopedToken(tokenID); err != nil {
		return err
	}
	s.appendAudit(ctx, tenantID, actorID, "", hostID, "host.credential_revoked", map[string]any{
		"token_id": tokenID,
	})
	return nil
}

// RegisterEnvironment registers a project environment + domain + scoped runtime secret in Vault.
func (s *Service) RegisterEnvironment(ctx context.Context, tenantID, actorID, projectID, envID, hostID, domain string, envSecrets map[string]string) (EnvironmentRecord, error) {
	if err := s.authorize(ctx, tenantID, actorID, "project:manage", "env", envID); err != nil {
		return EnvironmentRecord{}, err
	}
	if len(envSecrets) > 0 {
		if err := s.App.Vault.Engine.PutTenantSecret(tenantID, tenantID, "envs/"+envID, envSecrets); err != nil {
			return EnvironmentRecord{}, err
		}
	}
	rec := EnvironmentRecord{
		EnvID:     envID,
		TenantID:  tenantID,
		ProjectID: projectID,
		HostID:    hostID,
		Domain:    domain,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.saveRecord(ctx, "forge_environments", envID, store.Record{
		"id":          envID,
		"tenant_id":   tenantID,
		"project_id":  projectID,
		"record_json": mustJSON(rec),
	}); err != nil {
		return EnvironmentRecord{}, err
	}
	s.appendAudit(ctx, tenantID, actorID, "", envID, "environment.registered", map[string]any{
		"project_id": projectID,
		"host_id":    hostID,
		"domain":     domain,
	})
	return rec, nil
}

// BuildAndAttestRelease packages a compiled workload binary into a deterministic OCI manifest,
// signs an Ed25519 ArtifactAttestation, verifies it against the control plane's trusted public key,
// and stores the immutable release artifact on disk.
func (s *Service) BuildAndAttestRelease(ctx context.Context, req BuildReleaseRequest) (ReleaseArtifact, error) {
	if err := s.authorize(ctx, req.TenantID, req.ActorID, "release:build", "project", req.ProjectID); err != nil {
		return ReleaseArtifact{}, err
	}
	prof := contracts.RawGoServiceProfileV1(req.AppSchemaVersion, req.MinSchemaVersion)
	if err := prof.Validate(); err != nil {
		return ReleaseArtifact{}, err
	}

	relMetaJSON, _ := json.Marshal(map[string]any{
		"release_id":      req.ReleaseID,
		"source_revision": req.SourceRevision,
		"schema_version":  prof.AppSchemaVersion,
	})
	files := map[string][]byte{
		"bin/forge-workload": req.WorkloadBinBytes,
		"release.json":       relMetaJSON,
	}
	annotations := map[string]string{
		"org.opencontainers.image.revision": req.SourceRevision,
		"rawx.profile":                      prof.Name,
		"rawx.release_id":                   req.ReleaseID,
	}
	fixedCreated := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	imgCfg := deploy.OCIImageConfig{
		Architecture: "amd64",
		OS:           "darwin",
		Entrypoint:   []string{prof.Entrypoint},
		CreatedAt:    fixedCreated,
	}

	binSum := sha256.Sum256(req.WorkloadBinBytes)
	binKey := hex.EncodeToString(binSum[:])
	s.mu.RLock()
	binLayer, hasBin := s.cachedBinLayers[binKey]
	s.mu.RUnlock()
	if !hasBin {
		var lerr error
		binLayer, lerr = s.App.Deploy.Layers.BuildLayerFromFiles(map[string][]byte{
			"bin/forge-workload": req.WorkloadBinBytes,
		}, nil)
		if lerr != nil {
			return ReleaseArtifact{}, lerr
		}
		s.mu.Lock()
		s.cachedBinLayers[binKey] = binLayer
		s.mu.Unlock()
	}
	metaLayer, err := s.App.Deploy.Layers.BuildLayerFromFiles(map[string][]byte{
		"release.json": relMetaJSON,
	}, annotations)
	if err != nil {
		return ReleaseArtifact{}, err
	}
	manifestDesc, _, err := s.App.Deploy.Layers.BuildManifest(req.ProjectID+":"+req.ReleaseID, imgCfg, []deploy.OCIDescriptor{binLayer, metaLayer}, annotations)
	if err != nil {
		return ReleaseArtifact{}, err
	}

	priv := req.SigningPrivKey
	if len(priv) == 0 {
		priv = s.BuilderPriv
	}
	unsignedAtt := deploy.ArtifactAttestation{
		ManifestDigest: manifestDesc.Digest,
		ProfileName:    prof.Name,
		ProfileSchema:  prof.SchemaVersion,
		SourceRevision: req.SourceRevision,
		BuilderID:      "rawx-forge-builder/v1",
		BuildInputs: map[string]string{
			"go_toolchain": "go1.27.3",
			"profile":      prof.Name,
			"git_sha":      req.SourceRevision,
		},
		SignedAt: fixedCreated,
	}
	signedAtt, err := deploy.SignArtifactEd25519(unsignedAtt, "builder-key-1", priv)
	if err != nil {
		return ReleaseArtifact{}, err
	}

	// Enforce trusted builder verification before accepting the release into Forge!
	if err := deploy.VerifyArtifactEd25519(signedAtt, manifestDesc.Digest, s.TrustedBuilderPub); err != nil {
		s.appendAudit(ctx, req.TenantID, req.ActorID, "", req.ReleaseID, "release.rejected_invalid_signature", map[string]any{
			"manifest_digest": manifestDesc.Digest,
			"error":           err.Error(),
		})
		return ReleaseArtifact{}, err
	}

	envVars := map[string]string{
		"WORKLOAD_RELEASE_VERSION": req.ReleaseID,
	}
	if req.FailHealth {
		envVars["WORKLOAD_FAIL_HEALTH"] = "true"
	}

	art := ReleaseArtifact{
		ReleaseID:      req.ReleaseID,
		TenantID:       req.TenantID,
		ProjectID:      req.ProjectID,
		ManifestDigest: manifestDesc.Digest,
		Files:          files,
		ImageConfig:    imgCfg,
		Annotations:    annotations,
		Profile:        prof,
		Attestation:    signedAtt,
		EnvVars:        envVars,
	}
	artDir := filepath.Join(s.DataDir, "release_bundles")
	_ = os.MkdirAll(artDir, 0o700)
	rawArt, err := json.Marshal(art)
	if err != nil {
		return ReleaseArtifact{}, err
	}
	if err := os.WriteFile(filepath.Join(artDir, req.ReleaseID+".json"), rawArt, 0o600); err != nil {
		return ReleaseArtifact{}, err
	}
	if err := s.saveRecord(ctx, "forge_releases", req.ReleaseID, store.Record{
		"id":              req.ReleaseID,
		"tenant_id":       req.TenantID,
		"project_id":      req.ProjectID,
		"manifest_digest": manifestDesc.Digest,
	}); err != nil {
		return ReleaseArtifact{}, err
	}
	s.appendAudit(ctx, req.TenantID, req.ActorID, "", req.ReleaseID, "release.accepted", map[string]any{
		"manifest_digest": manifestDesc.Digest,
		"source_revision": req.SourceRevision,
		"schema_version":  prof.AppSchemaVersion,
	})
	return art, nil
}

// TriggerDeploy authorizes and enqueues an idempotent, per-environment fenced deployment job.
func (s *Service) TriggerDeploy(ctx context.Context, req DeployRequest) (queue.Job, error) {
	if err := s.authorize(ctx, req.TenantID, req.ActorID, "release:deploy", "env", req.EnvID); err != nil {
		return queue.Job{}, err
	}
	job, err := s.App.Queue.Enqueue(ctx, queue.Job{
		Type:           JobTypeDeploy,
		Queue:          "forge",
		TenantID:       req.TenantID,
		CreatedBy:      req.ActorID,
		ResourceKey:    "env:" + req.EnvID,
		ConflictPolicy: queue.ConflictReject,
		IdempotencyKey: strings.TrimSpace(req.IdempotencyKey),
		MaxAttempts:    1,
		Payload: map[string]string{
			"env_id":     req.EnvID,
			"release_id": req.ReleaseID,
		},
	})
	if err != nil {
		return queue.Job{}, err
	}
	s.appendAudit(ctx, req.TenantID, req.ActorID, job.ID, req.EnvID, "deploy.queued", map[string]any{
		"release_id":      req.ReleaseID,
		"idempotency_key": req.IdempotencyKey,
	})
	return job, nil
}

// TriggerRollback authorizes and enqueues an operator rollback job for envID.
func (s *Service) TriggerRollback(ctx context.Context, req RollbackRequest) (queue.Job, error) {
	if err := s.authorize(ctx, req.TenantID, req.ActorID, "release:rollback", "env", req.EnvID); err != nil {
		return queue.Job{}, err
	}
	allowIncompat := "false"
	if req.AllowIncompatibleSchema {
		allowIncompat = "true"
	}
	job, err := s.App.Queue.Enqueue(ctx, queue.Job{
		Type:           JobTypeRollback,
		Queue:          "forge",
		TenantID:       req.TenantID,
		CreatedBy:      req.ActorID,
		ResourceKey:    "env:" + req.EnvID,
		ConflictPolicy: queue.ConflictReject,
		MaxAttempts:    1,
		Payload: map[string]string{
			"env_id":                    req.EnvID,
			"target_release_id":         req.TargetReleaseID,
			"allow_incompatible_schema": allowIncompat,
		},
	})
	if err != nil {
		return queue.Job{}, err
	}
	s.appendAudit(ctx, req.TenantID, req.ActorID, job.ID, req.EnvID, "rollback.queued", map[string]any{
		"target_release_id": req.TargetReleaseID,
	})
	return job, nil
}

// StartWorkers reconciles any interrupted deployments and starts background queue workers.
func (s *Service) StartWorkers(ctx context.Context, n int) (int, error) {
	rec, err := s.App.Queue.ReconcileUncertainJobs(ctx)
	if err != nil {
		return rec, err
	}
	if n > 0 {
		s.App.Queue.StartWorkers(ctx, n)
	}
	return rec, nil
}

// ReconcileUncertain runs explicit crash/uncertain-outcome reconciliation against enrolled HostAgents.
func (s *Service) ReconcileUncertain(ctx context.Context) (int, error) {
	return s.App.Queue.ReconcileUncertainJobs(ctx)
}

// BackupEnvironmentData captures a verified online store.Backup of the environment's persistent DB.
func (s *Service) BackupEnvironmentData(ctx context.Context, tenantID, actorID, envID, destPath string) (store.BackupManifest, error) {
	if err := s.authorize(ctx, tenantID, actorID, "data:backup", "env", envID); err != nil {
		return store.BackupManifest{}, err
	}
	insp, err := s.InspectRemoteEnvironment(ctx, tenantID, envID)
	if err != nil {
		return store.BackupManifest{}, err
	}
	db, err := store.Open(filepath.Join(insp.SharedDataDir, "db"))
	if err != nil {
		return store.BackupManifest{}, err
	}
	defer func() { _ = db.Close() }()
	mf, err := db.Backup(ctx, destPath)
	if err != nil {
		return store.BackupManifest{}, err
	}
	if _, err := store.VerifyBackup(destPath); err != nil {
		return store.BackupManifest{}, err
	}
	s.appendAudit(ctx, tenantID, actorID, "", envID, "data.backup_completed", map[string]any{
		"backup_path":     destPath,
		"snapshot_sha256": mf.SnapshotSHA256,
	})
	return mf, nil
}

// RestoreEnvironmentData restores persistent data from a verified backup and updates the host's
// recorded persistent schema version so a code rollback to an earlier schema version becomes safe.
func (s *Service) RestoreEnvironmentData(ctx context.Context, tenantID, actorID, envID, backupPath string, restoredSchemaVer int) error {
	if err := s.authorize(ctx, tenantID, actorID, "data:backup", "env", envID); err != nil {
		return err
	}
	insp, err := s.InspectRemoteEnvironment(ctx, tenantID, envID)
	if err != nil {
		return err
	}
	if _, err := store.Restore(ctx, backupPath, filepath.Join(insp.SharedDataDir, "db")); err != nil {
		return err
	}
	envRec, hostRec, err := s.loadEnvAndHost(ctx, envID)
	if err != nil {
		return err
	}
	cli, tok, err := s.dialHostRPC(envRec.TenantID, hostRec.HostID, hostRec.RPCAddr)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()

	if _, err := rpc.CallTyped[contracts.RecordRestoredSchemaReq, contracts.RecordRestoredSchemaResp](
		ctx, cli, contracts.AgentServiceName, "RecordRestoredSchema",
		contracts.RecordRestoredSchemaReq{
			EnvID:         envID,
			SchemaVersion: restoredSchemaVer,
		},
		rpc.CallOptions{
			Version:  contracts.AgentContractV1,
			Metadata: rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	); err != nil {
		return err
	}
	s.appendAudit(ctx, tenantID, actorID, "", envID, "data.restore_completed", map[string]any{
		"backup_path":             backupPath,
		"restored_schema_version": restoredSchemaVer,
	})
	return nil
}

// InspectRemoteEnvironment queries the live HostAgent for observed serving state and logs.
func (s *Service) InspectRemoteEnvironment(ctx context.Context, tenantID, envID string) (contracts.InspectEnvironmentResp, error) {
	envRec, hostRec, err := s.loadEnvAndHost(ctx, envID)
	if err != nil {
		return contracts.InspectEnvironmentResp{}, err
	}
	if envRec.TenantID != tenantID {
		return contracts.InspectEnvironmentResp{}, access.ErrAccessDenied
	}
	cli, tok, err := s.dialHostRPC(tenantID, hostRec.HostID, hostRec.RPCAddr)
	if err != nil {
		return contracts.InspectEnvironmentResp{}, err
	}
	defer func() { _ = cli.Close() }()

	resp, err := rpc.CallTyped[contracts.InspectEnvironmentReq, contracts.InspectEnvironmentResp](
		ctx, cli, contracts.AgentServiceName, "InspectEnvironment",
		contracts.InspectEnvironmentReq{EnvID: envID},
		rpc.CallOptions{
			Version:  contracts.AgentContractV1,
			Metadata: rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	)
	if err != nil {
		return contracts.InspectEnvironmentResp{}, err
	}
	// Scrub any tenant runtime secrets from log lines before surfacing to operators
	if sec, serr := s.App.Vault.Engine.GetTenantSecret(tenantID, tenantID, "envs/"+envID); serr == nil {
		var vals []string
		for _, v := range sec {
			vals = append(vals, v)
		}
		for i := range resp.RecentLogs {
			resp.RecentLogs[i] = vault.ScrubSecretValues(resp.RecentLogs[i], vals...)
		}
	}
	return resp, nil
}

// SimulateStaleWorkerCutoverRPC sends an ActivateCutover RPC carrying an outdated epoch directly
// to the enrolled HostAgent to prove remote epoch fencing rejects late/zombie workers.
func (s *Service) SimulateStaleWorkerCutoverRPC(ctx context.Context, tenantID, envID, releaseID string, staleEpoch uint64) error {
	envRec, hostRec, err := s.loadEnvAndHost(ctx, envID)
	if err != nil {
		return err
	}
	cli, tok, err := s.dialHostRPC(tenantID, hostRec.HostID, hostRec.RPCAddr)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()

	_, err = rpc.CallTyped[contracts.ActivateCutoverReq, contracts.ActivateCutoverResp](
		ctx, cli, contracts.AgentServiceName, "ActivateCutover",
		contracts.ActivateCutoverReq{
			EnvID:     envID,
			Domain:    envRec.Domain,
			ReleaseID: releaseID,
			Epoch:     staleEpoch,
		},
		rpc.CallOptions{
			Version:  contracts.AgentContractV1,
			Metadata: rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	)
	return err
}

// AuditHistory returns durable journal audit entries correlated to resourceID or operationID.
func (s *Service) AuditHistory(ctx context.Context, resourceOrOpID string) ([]map[string]any, error) {
	var out []map[string]any
	_, err := s.App.Journal.Replay(ctx, 1, func(rec journal.Record) error {
		if resourceOrOpID != "" &&
			rec.Headers["resource_id"] != resourceOrOpID &&
			rec.Headers["operation_id"] != resourceOrOpID {
			return nil
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Payload, &body)
		if body == nil {
			body = map[string]any{}
		}
		body["seq"] = rec.Seq
		body["kind"] = rec.Kind
		body["timestamp"] = rec.Timestamp
		out = append(out, body)
		return nil
	})
	return out, err
}

// CallCounters returns how many StageAndVerify and ActivateCutover RPCs this control plane issued.
func (s *Service) CallCounters() (stages int, cutovers int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stageCallCount, s.cutoverCount
}

// Shutdown cleanly shuts down the Forge control plane without disturbing workloads running on remote HostAgents.
func (s *Service) Shutdown(ctx context.Context) error {
	return s.App.Shutdown(ctx)
}

// HTTPHandler returns an http.Handler serving external HMAC-signed webhook endpoints
// alongside the CSRF-protected MVC application router.
func (s *Service) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/webhooks/git" {
			s.handleGitWebhook(w, r)
			return
		}
		s.App.Router.ServeHTTP(w, r)
	})
}

func (s *Service) registerHTTPRoutes() {
	s.App.Router.HandleFunc(http.MethodPost, "/webhooks/git", s.handleGitWebhook)
	_ = s.App.Router.Compile()
}

func (s *Service) handleGitWebhook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	payload, err := s.WebhookVerifier.VerifyRequest(r)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid webhook signature: " + err.Error()})
		return
	}
	var ev struct {
		TenantID   string `json:"tenant_id"`
		ActorID    string `json:"actor_id"`
		EnvID      string `json:"env_id"`
		ReleaseID  string `json:"release_id"`
		DeliveryID string `json:"delivery_id"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid json"})
		return
	}
	job, err := s.TriggerDeploy(r.Context(), DeployRequest{
		TenantID:       ev.TenantID,
		ActorID:        ev.ActorID,
		EnvID:          ev.EnvID,
		ReleaseID:      ev.ReleaseID,
		IdempotencyKey: "webhook:" + ev.DeliveryID,
	})
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	s.appendAudit(r.Context(), ev.TenantID, ev.ActorID, job.ID, ev.EnvID, "webhook.accepted", map[string]any{
		"delivery_id": ev.DeliveryID,
		"release_id":  ev.ReleaseID,
	})
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "job_id": job.ID})
}

func (s *Service) registerQueueHandlers() {
	s.App.Queue.Register(JobTypeDeploy, s.handleDeployJob)
	s.App.Queue.Register(JobTypeRollback, s.handleRollbackJob)
	s.App.Queue.RegisterReconciler(JobTypeDeploy, s.reconcileDeployJob)
}

func (s *Service) handleDeployJob(ctx context.Context, job queue.Job) error {
	envID := job.Payload["env_id"]
	releaseID := job.Payload["release_id"]
	epoch := job.ResourceEpoch
	if epoch == 0 {
		epoch = job.LeaseEpoch
	}

	if ef, ok := queue.GetExternalEffect(ctx, "host.activate_cutover"); ok &&
		(ef.Status == queue.EffectCompleted || ef.Status == queue.EffectReconciledCompleted) {
		_ = s.App.Queue.UpdateProgress(ctx, job.ID, 100, "reconciled cutover complete")
		return nil
	}

	envRec, hostRec, err := s.loadEnvAndHost(ctx, envID)
	if err != nil {
		return queue.PermanentError(err)
	}
	art, err := s.loadReleaseArtifact(releaseID)
	if err != nil {
		return queue.PermanentError(err)
	}

	mergedEnv := make(map[string]string, len(art.EnvVars)+4)
	for k, v := range art.EnvVars {
		mergedEnv[k] = v
	}
	var secretKeys []string
	if sec, serr := s.App.Vault.Engine.GetTenantSecret(job.TenantID, job.TenantID, "envs/"+envID); serr == nil {
		for k, v := range sec {
			mergedEnv[k] = v
			secretKeys = append(secretKeys, k)
		}
	}

	cli, tok, err := s.dialHostRPC(job.TenantID, hostRec.HostID, hostRec.RPCAddr)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()

	_ = queue.RecordStep(ctx, "stage_and_verify", "running", "staging OCI artifact and running pre-cutover health checks")
	_ = s.App.Queue.UpdateProgress(ctx, job.ID, 35, "staging & verifying candidate release")

	s.mu.Lock()
	s.stageCallCount++
	s.mu.Unlock()

	_, err = rpc.CallTyped[contracts.StageAndVerifyReq, contracts.StageAndVerifyResp](
		ctx, cli, contracts.AgentServiceName, "StageAndVerify",
		contracts.StageAndVerifyReq{
			EnvID:          envID,
			Domain:         envRec.Domain,
			ReleaseID:      releaseID,
			Epoch:          epoch,
			ManifestDigest: art.ManifestDigest,
			Files:          art.Files,
			ImageConfig:    art.ImageConfig,
			Annotations:    art.Annotations,
			Profile:        art.Profile,
			Attestation:    art.Attestation,
			EnvVars:        mergedEnv,
			SecretKeys:     secretKeys,
		},
		rpc.CallOptions{
			Version:        contracts.AgentContractV1,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("stage:%s:%s:%d", envID, releaseID, epoch),
			Metadata:       rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	)
	if err != nil {
		s.appendAudit(ctx, job.TenantID, job.CreatedBy, job.ID, envID, "deploy.pre_cutover_failed", map[string]any{
			"release_id": releaseID,
			"epoch":      epoch,
			"error":      err.Error(),
		})
		return queue.PermanentError(err)
	}
	_ = queue.RecordStep(ctx, "stage_and_verify", "completed", "candidate passed HTTP, WS, TCP, and UDP health checks")
	_ = s.App.Queue.UpdateProgress(ctx, job.ID, 70, "activating atomic cutover")

	if err := queue.BeginExternalEffect(ctx, "host.activate_cutover", "switch live traffic on host agent", map[string]string{
		"env_id":     envID,
		"release_id": releaseID,
	}); err != nil {
		return err
	}

	s.mu.Lock()
	s.cutoverCount++
	s.mu.Unlock()

	actResp, err := rpc.CallTyped[contracts.ActivateCutoverReq, contracts.ActivateCutoverResp](
		ctx, cli, contracts.AgentServiceName, "ActivateCutover",
		contracts.ActivateCutoverReq{
			EnvID:     envID,
			Domain:    envRec.Domain,
			ReleaseID: releaseID,
			Epoch:     epoch,
		},
		rpc.CallOptions{
			Version:        contracts.AgentContractV1,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("activate:%s:%s:%d", envID, releaseID, epoch),
			Metadata:       rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	)
	if err != nil {
		return err
	}

	if s.faultAfterAct != nil {
		if ferr := s.faultAfterAct(job.ID, envID, releaseID); ferr != nil {
			return fmt.Errorf("%w: %v", queue.ErrUncertainOutcome, ferr)
		}
	}

	if err := queue.CompleteExternalEffect(ctx, "host.activate_cutover", "release:"+actResp.ActiveReleaseID, map[string]string{
		"active_release_id": actResp.ActiveReleaseID,
	}); err != nil {
		return err
	}

	envRec.ActiveReleaseID = actResp.ActiveReleaseID
	_ = s.saveRecord(ctx, "forge_environments", envID, store.Record{
		"id":          envID,
		"tenant_id":   envRec.TenantID,
		"project_id":  envRec.ProjectID,
		"record_json": mustJSON(envRec),
	})
	_ = s.App.Queue.UpdateProgress(ctx, job.ID, 100, "live serving "+actResp.ActiveReleaseID)
	s.appendAudit(ctx, job.TenantID, job.CreatedBy, job.ID, envID, "deploy.completed", map[string]any{
		"release_id":      actResp.ActiveReleaseID,
		"manifest_digest": art.ManifestDigest,
		"epoch":           epoch,
		"schema_version":  actResp.CurrentSchemaVer,
	})
	return nil
}

func (s *Service) reconcileDeployJob(ctx context.Context, job queue.Job, effect queue.ExternalEffectRecord) (queue.ReconcileResult, error) {
	envID := effect.Metadata["env_id"]
	expectedRel := effect.Metadata["release_id"]
	insp, err := s.InspectRemoteEnvironment(ctx, job.TenantID, envID)
	if err != nil {
		return queue.ReconcileResult{
			Outcome: queue.ReconcileStillUncertain,
			Note:    "unable to inspect remote host: " + err.Error(),
		}, nil
	}
	if insp.ActiveReleaseID == expectedRel {
		if envRec, _, lerr := s.loadEnvAndHost(ctx, envID); lerr == nil {
			envRec.ActiveReleaseID = expectedRel
			_ = s.saveRecord(ctx, "forge_environments", envID, store.Record{
				"id":          envID,
				"tenant_id":   envRec.TenantID,
				"project_id":  envRec.ProjectID,
				"record_json": mustJSON(envRec),
			})
		}
		s.appendAudit(ctx, job.TenantID, "reconciler", job.ID, envID, "deploy.reconciled_completed", map[string]any{
			"release_id": expectedRel,
			"host_epoch": insp.LastEpoch,
		})
		return queue.ReconcileResult{
			Outcome:     queue.ReconcileConfirmedCompleted,
			ExternalRef: "release:" + expectedRel,
			Note:        "host agent confirmed release is already active; reconciled without duplicate cutover",
			CompleteJob: true,
		}, nil
	}
	s.appendAudit(ctx, job.TenantID, "reconciler", job.ID, envID, "deploy.reconciled_absent", map[string]any{
		"observed_release": insp.ActiveReleaseID,
		"expected_release": expectedRel,
	})
	return queue.ReconcileResult{
		Outcome: queue.ReconcileConfirmedAbsent,
		Note:    "release was not activated before worker interruption; safe to retry",
	}, nil
}

func (s *Service) handleRollbackJob(ctx context.Context, job queue.Job) error {
	envID := job.Payload["env_id"]
	targetRel := job.Payload["target_release_id"]
	allowIncompat := job.Payload["allow_incompatible_schema"] == "true"
	epoch := job.ResourceEpoch
	if epoch == 0 {
		epoch = job.LeaseEpoch
	}

	envRec, hostRec, err := s.loadEnvAndHost(ctx, envID)
	if err != nil {
		return queue.PermanentError(err)
	}
	cli, tok, err := s.dialHostRPC(job.TenantID, hostRec.HostID, hostRec.RPCAddr)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()

	rbResp, err := rpc.CallTyped[contracts.RollbackCutoverReq, contracts.RollbackCutoverResp](
		ctx, cli, contracts.AgentServiceName, "RollbackCutover",
		contracts.RollbackCutoverReq{
			EnvID:                   envID,
			Domain:                  envRec.Domain,
			TargetReleaseID:         targetRel,
			Epoch:                   epoch,
			AllowIncompatibleSchema: allowIncompat,
		},
		rpc.CallOptions{
			Version:  contracts.AgentContractV1,
			Metadata: rpc.Metadata{contracts.MetadataAgentSecret: tok},
		},
	)
	if err != nil {
		s.appendAudit(ctx, job.TenantID, job.CreatedBy, job.ID, envID, "rollback.failed", map[string]any{
			"target_release_id": targetRel,
			"error":             err.Error(),
		})
		return queue.PermanentError(err)
	}

	envRec.ActiveReleaseID = rbResp.ActiveReleaseID
	_ = s.saveRecord(ctx, "forge_environments", envID, store.Record{
		"id":          envID,
		"tenant_id":   envRec.TenantID,
		"project_id":  envRec.ProjectID,
		"record_json": mustJSON(envRec),
	})
	_ = s.App.Queue.UpdateProgress(ctx, job.ID, 100, fmt.Sprintf("rolled back to %s in %dms", rbResp.ActiveReleaseID, rbResp.ElapsedMillis))
	s.appendAudit(ctx, job.TenantID, job.CreatedBy, job.ID, envID, "rollback.completed", map[string]any{
		"active_release_id": rbResp.ActiveReleaseID,
		"elapsed_ms":        rbResp.ElapsedMillis,
		"epoch":             epoch,
	})
	return nil
}

func (s *Service) dialHostRPC(tenantID, hostID, rpcAddr string) (*rpc.Client, string, error) {
	sec, err := s.App.Vault.Engine.GetTenantSecret(tenantID, tenantID, "hosts/"+hostID)
	if err != nil {
		return nil, "", fmt.Errorf("load host credential from vault: %w", err)
	}
	tok := sec["agent_token"]
	if tok == "" {
		return nil, "", errors.New("forge control: missing agent_token in vault")
	}
	s.mu.RLock()
	caPool := s.hostCAPools[hostID]
	s.mu.RUnlock()

	tlsCfg := rpc.BuildClientTLSConfig(caPool, nil, hostID+".forge.local")
	cliCfg := rpc.DefaultClientConfig("tls://" + rpcAddr)
	cliCfg.TLSConfig = tlsCfg
	cliCfg.Limits.MaxRequestBytes = 32 << 20
	cliCfg.Limits.MaxResponseBytes = 32 << 20
	cliCfg.Limits.MaxDecompressedBytes = 32 << 20
	cliCfg.Limits.MaxQueuedWriteBytes = 64 << 20
	cliCfg.DefaultVersion = contracts.AgentContractV1
	cliCfg.DefaultTimeout = 20 * time.Second
	cli, err := rpc.NewClient(cliCfg)
	if err != nil {
		return nil, "", err
	}
	return cli, tok, nil
}

func (s *Service) loadEnvAndHost(ctx context.Context, envID string) (EnvironmentRecord, HostRecord, error) {
	var envRec EnvironmentRecord
	var hostRec HostRecord
	err := s.App.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		r, gerr := tx.Get("forge_environments", envID)
		if gerr != nil {
			return gerr
		}
		if uerr := json.Unmarshal([]byte(r.String("record_json")), &envRec); uerr != nil {
			return uerr
		}
		hr, herr := tx.Get("forge_hosts", envRec.HostID)
		if herr != nil {
			return herr
		}
		return json.Unmarshal([]byte(hr.String("record_json")), &hostRec)
	})
	return envRec, hostRec, err
}

func (s *Service) loadReleaseArtifact(releaseID string) (ReleaseArtifact, error) {
	raw, err := os.ReadFile(filepath.Join(s.DataDir, "release_bundles", releaseID+".json"))
	if err != nil {
		return ReleaseArtifact{}, err
	}
	var art ReleaseArtifact
	if err := json.Unmarshal(raw, &art); err != nil {
		return ReleaseArtifact{}, err
	}
	return art, nil
}

func (s *Service) saveRecord(ctx context.Context, table, id string, rec store.Record) error {
	return s.App.DB.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Get(table, id); err == nil {
			upd := make(store.Record, len(rec))
			for k, v := range rec {
				if k != "id" {
					upd[k] = v
				}
			}
			_, uerr := tx.Update(table, id, upd)
			return uerr
		}
		rec["id"] = id
		_, ierr := tx.Insert(table, rec)
		return ierr
	})
}

func (s *Service) authorize(ctx context.Context, tenantID, actorID, action, resType, resID string) error {
	return s.App.Access.Authorize(ctx, access.Request{
		Subject:  access.Subject{ID: actorID, TenantID: tenantID},
		Action:   action,
		Resource: access.Resource{Type: resType, ID: resID, TenantID: tenantID},
	})
}

func (s *Service) appendAudit(ctx context.Context, tenantID, actorID, opID, resID, kind string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["tenant_id"] = tenantID
	data["actor_id"] = actorID
	if opID != "" {
		data["operation_id"] = opID
	}
	if resID != "" {
		data["resource_id"] = resID
	}
	raw, _ := json.Marshal(data)
	_, _ = s.App.Journal.Append(ctx, journal.Entry{
		Kind: kind,
		Key:  []byte(tenantID + ":" + resID),
		Headers: map[string]string{
			"tenant_id":    tenantID,
			"actor_id":     actorID,
			"operation_id": opID,
			"resource_id":  resID,
		},
		Payload: raw,
	})
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
