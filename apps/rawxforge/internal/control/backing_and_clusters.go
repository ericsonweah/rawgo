package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Managed Customer-Host Backing Services (SQLite & Redis MiniServer)
// ============================================================================

// ProvisionBackingServiceInput configures a managed backing service on an enrolled customer host.
type ProvisionBackingServiceInput struct {
	OrgID       string `json:"org_id"`
	ProjectID   string `json:"project_id,omitempty"`
	LinkedEnvID string `json:"linked_env_id,omitempty"`
	ServerID    string `json:"server_id"`
	Name        string `json:"name"`
	Engine      string `json:"engine"` // "redis", "sqlite"
}

// ProvisionBackingService provisions an isolated customer-host Redis (RESP2/RESP3 MiniServer with AOF)
// or SQLite (AES-256-GCM page-encrypted) instance, seals its credentials in Vault, and automatically
// injects connection secrets into LinkedEnvID when specified.
func (s *Service) ProvisionBackingService(ctx context.Context, actor *domain.User, in ProvisionBackingServiceInput) (domain.BackingServiceRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "backing.provision")
	if err != nil {
		return domain.BackingServiceRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.BackingServiceRecord{}, err
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return domain.BackingServiceRecord{}, fmt.Errorf("%w: backing service name is required", ErrInvalidInput)
	}
	engine := strings.ToLower(strings.TrimSpace(in.Engine))
	if engine != "redis" && engine != "sqlite" {
		return domain.BackingServiceRecord{}, fmt.Errorf("%w: engine must be \"redis\" or \"sqlite\"", ErrInvalidInput)
	}

	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.ServerID), org.OrgID)
	if err != nil {
		return domain.BackingServiceRecord{}, ErrNotFound
	}

	var linkedEnv domain.Environment
	if strings.TrimSpace(in.LinkedEnvID) != "" {
		linkedEnv, err = getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.LinkedEnvID), org.OrgID)
		if err != nil {
			return domain.BackingServiceRecord{}, ErrNotFound
		}
		if in.ProjectID == "" {
			in.ProjectID = linkedEnv.ProjectID
		}
	}

	backingID := genID("bvc")
	slug := slugify(name)
	var username, secret, connEnvKey, authSecretKey string

	switch engine {
	case "redis":
		var raw [24]byte
		_, _ = rand.Read(raw[:])
		username = "rf_" + strings.ReplaceAll(slug, "-", "_")
		secret = "rfkv_" + hex.EncodeToString(raw[:])
		connEnvKey = "REDIS_URL"
		authSecretKey = "REDIS_PASSWORD"
	case "sqlite":
		var raw [32]byte
		_, _ = rand.Read(raw[:])
		secret = hex.EncodeToString(raw[:]) // 64-char hex AES-256-GCM key
		connEnvKey = "DATABASE_URL"
		authSecretKey = "SQLITE_HEXKEY"
	}

	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.BackingServiceRecord{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	var provResp agent.ProvisionBackingServiceResp
	if err := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ProvisionBackingService", agent.ProvisionBackingServiceReq{
		BackingID: backingID,
		Engine:    engine,
		Username:  username,
		Secret:    secret,
	}, &provResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: "provision-backing:" + backingID,
	}); err != nil {
		return domain.BackingServiceRecord{}, err
	}

	endpoint := provResp.EndpointAddr
	if engine == "redis" {
		endpoint = normalizeEdgeAddrForRPC(srv.RPCAddr, provResp.EndpointAddr)
	}

	vaultPath := "backing/" + backingID
	connURL := buildBackingConnectionURL(engine, username, secret, endpoint)
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, vaultPath, map[string]string{
		"engine":         engine,
		"username":       username,
		"secret":         secret,
		"endpoint":       endpoint,
		"connection_url": connURL,
	}); err != nil {
		return domain.BackingServiceRecord{}, err
	}
	s.registerRedactionValue(org.OrgID, secret)
	s.registerRedactionValue(org.OrgID, connURL)

	now := time.Now().UTC()
	rec := domain.BackingServiceRecord{
		BackingID:         backingID,
		OrgID:             org.OrgID,
		ProjectID:         strings.TrimSpace(in.ProjectID),
		LinkedEnvID:       linkedEnv.EnvID,
		ServerID:          srv.ServerID,
		Name:              name,
		Slug:              slug,
		Engine:            engine,
		Status:            "running",
		EndpointAddr:      endpoint,
		ConnectionEnvKey:  connEnvKey,
		AuthSecretKey:     authSecretKey,
		VaultSecretPath:   vaultPath,
		CredentialVersion: 1,
		CreatedBy:         actor.UserID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	rawJSON, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackingServices, rec.BackingID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"engine":      rec.Engine,
			"record_json": string(rawJSON),
		})
	}); err != nil {
		return domain.BackingServiceRecord{}, err
	}

	if linkedEnv.EnvID != "" {
		_, _ = s.PutEnvSecret(ctx, actor, org.OrgID, linkedEnv.EnvID, connEnvKey, connURL)
		_, _ = s.PutEnvSecret(ctx, actor, org.OrgID, linkedEnv.EnvID, authSecretKey, secret)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "backing_service", rec.BackingID, "backing.provision", "allow",
		fmt.Sprintf("provisioned managed %s backing service %s on %s", engine, rec.Name, srv.Name))
	return rec, nil
}

func buildBackingConnectionURL(engine, username, secret, endpoint string) string {
	if engine == "redis" {
		if username != "" {
			return fmt.Sprintf("redis://%s:%s@%s/0", username, secret, endpoint)
		}
		return fmt.Sprintf("redis://:%s@%s/0", secret, endpoint)
	}
	return fmt.Sprintf("file:%s?hexkey=%s", endpoint, secret)
}

// ListBackingServices returns all managed backing services for orgID sorted newest-first.
func (s *Service) ListBackingServices(ctx context.Context, orgID string) []domain.BackingServiceRecord {
	items := queryByOrg[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// SnapshotBackingService captures a SHA-256-verified online snapshot of a managed backing service
// and registers it in both BackingServiceRecord and TableBackups.
func (s *Service) SnapshotBackingService(ctx context.Context, actor *domain.User, orgID, backingID string) (domain.BackingServiceRecord, domain.BackupRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "backing.snapshot")
	if err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, err
	}

	rec, err := getScopedByID[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, strings.TrimSpace(backingID), org.OrgID)
	if err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, ErrNotFound
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, rec.ServerID, org.OrgID)
	if err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, ErrNotFound
	}

	var curSecret string
	if secMap, serr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rec.VaultSecretPath); serr == nil {
		curSecret = secMap["secret"]
	}

	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	var snapResp agent.SnapshotBackingServiceResp
	if err := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "SnapshotBackingService", agent.SnapshotBackingServiceReq{
		BackingID: rec.BackingID,
		Secret:    curSecret,
	}, &snapResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, err
	}

	backupsDir := filepath.Join(s.DataDir, "backups")
	_ = os.MkdirAll(backupsDir, 0o700)
	now := time.Now().UTC()
	archivePath := filepath.Join(backupsDir, fmt.Sprintf("backing_%s_%d.snap", rec.BackingID, now.UnixNano()))
	if err := os.WriteFile(archivePath, snapResp.SnapshotBytes, 0o600); err != nil {
		return domain.BackingServiceRecord{}, domain.BackupRecord{}, err
	}

	rec.LastSnapshotSHA = snapResp.SHA256
	rec.LastSnapshotBytes = snapResp.SizeBytes
	rec.LastSnapshotAt = &now
	rec.UpdatedAt = now
	rawRec, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackingServices, rec.BackingID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"engine":      rec.Engine,
			"record_json": string(rawRec),
		})
	})

	bkp := domain.BackupRecord{
		BackupID:          genID("bkp"),
		OrgID:             org.OrgID,
		EnvID:             defaultStr(rec.LinkedEnvID, rec.BackingID),
		ReleaseID:         fmt.Sprintf("backing-v%d", rec.CredentialVersion),
		SchemaVersion:     1,
		Engine:            "backing_" + rec.Engine,
		ArchivePath:       archivePath,
		SHA256:            snapResp.SHA256,
		SizeBytes:         snapResp.SizeBytes,
		IntegrityVerified: true,
		Notes:             fmt.Sprintf("Managed %s backing snapshot (%s)", rec.Engine, rec.Name),
		CreatedBy:         actor.UserID,
		CreatedAt:         now,
	}
	rawBkp, _ := json.Marshal(bkp)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackups, bkp.BackupID, map[string]string{
			"org_id":      bkp.OrgID,
			"env_id":      bkp.EnvID,
			"record_json": string(rawBkp),
		})
	})

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "backing_service", rec.BackingID, "backing.snapshot", "allow",
		fmt.Sprintf("captured %d-byte snapshot (%s) for %s", snapResp.SizeBytes, shortSHA(snapResp.SHA256), rec.Name))
	bkp = s.maybeAutoReplicateBackup(ctx, actor.UserID, actor.Email, org.OrgID, bkp)
	return rec, bkp, nil
}

// RotateBackingServiceCredentials rotates credentials live on the customer host (MiniServer grace window
// for Redis; online PRAGMA rekey for encrypted SQLite), updates Vault and any linked environment secrets,
// and optionally restarts the linked environment's active workload.
func (s *Service) RotateBackingServiceCredentials(ctx context.Context, actor *domain.User, orgID, backingID string, restartLinkedEnv bool) (domain.BackingServiceRecord, error) {
	return s.RotateBackingServiceCredentialsWithGrace(ctx, actor, orgID, backingID, 300, restartLinkedEnv)
}

// RotateBackingServiceCredentialsWithGrace rotates credentials live on the customer host with an explicit
// overlap grace window (seconds) for Redis MiniServer ACL connections or online PRAGMA rekey for SQLite.
func (s *Service) RotateBackingServiceCredentialsWithGrace(ctx context.Context, actor *domain.User, orgID, backingID string, graceSeconds int, restartLinkedEnv bool) (domain.BackingServiceRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "backing.rotate")
	if err != nil {
		return domain.BackingServiceRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.BackingServiceRecord{}, err
	}

	rec, err := getScopedByID[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, strings.TrimSpace(backingID), org.OrgID)
	if err != nil {
		return domain.BackingServiceRecord{}, ErrNotFound
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, rec.ServerID, org.OrgID)
	if err != nil {
		return domain.BackingServiceRecord{}, ErrNotFound
	}

	secMap, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rec.VaultSecretPath)
	if err != nil {
		return domain.BackingServiceRecord{}, err
	}
	username := secMap["username"]
	prevSecret := secMap["secret"]

	var newSecret string
	switch rec.Engine {
	case "redis":
		var raw [24]byte
		_, _ = rand.Read(raw[:])
		newSecret = "rfkv_" + hex.EncodeToString(raw[:])
	case "sqlite":
		var raw [32]byte
		_, _ = rand.Read(raw[:])
		newSecret = hex.EncodeToString(raw[:])
	}

	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.BackingServiceRecord{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	if graceSeconds <= 0 {
		graceSeconds = 300
	}
	var rotResp agent.RotateBackingCredentialsResp
	if err := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RotateBackingCredentials", agent.RotateBackingCredentialsReq{
		BackingID:    rec.BackingID,
		Username:     username,
		PrevSecret:   prevSecret,
		NewSecret:    newSecret,
		GraceSeconds: graceSeconds,
	}, &rotResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return domain.BackingServiceRecord{}, err
	}

	newConnURL := buildBackingConnectionURL(rec.Engine, username, newSecret, rec.EndpointAddr)
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rec.VaultSecretPath, map[string]string{
		"engine":         rec.Engine,
		"username":       username,
		"secret":         newSecret,
		"prev_secret":    prevSecret,
		"endpoint":       rec.EndpointAddr,
		"connection_url": newConnURL,
	}); err != nil {
		return domain.BackingServiceRecord{}, err
	}
	s.registerRedactionValue(org.OrgID, newSecret)
	s.registerRedactionValue(org.OrgID, newConnURL)

	now := time.Now().UTC()
	rec.CredentialVersion = max(rec.CredentialVersion+1, rotResp.CredentialVersion)
	rec.UpdatedAt = now
	rawRec, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackingServices, rec.BackingID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"engine":      rec.Engine,
			"record_json": string(rawRec),
		})
	})

	if rec.LinkedEnvID != "" {
		_, _ = s.PutEnvSecret(ctx, actor, org.OrgID, rec.LinkedEnvID, rec.ConnectionEnvKey, newConnURL)
		if rec.AuthSecretKey != "" {
			_, _ = s.PutEnvSecret(ctx, actor, org.OrgID, rec.LinkedEnvID, rec.AuthSecretKey, newSecret)
		}
		if restartLinkedEnv {
			if linkedEnv, lerr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.LinkedEnvID, org.OrgID); lerr == nil && linkedEnv.ActiveReleaseID != "" {
				_, _ = s.RestartEnvironment(ctx, actor, org.OrgID, linkedEnv.EnvID)
			}
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "backing_service", rec.BackingID, "backing.rotate", "allow",
		fmt.Sprintf("rotated credentials for %s to version v%d", rec.Name, rec.CredentialVersion))
	return rec, nil
}

// RestoreBackingServiceSnapshot restores a verified point-in-time backing-service snapshot directly onto the
// live customer-host Redis MiniServer or encrypted SQLite instance (rekeying to the active credential if rotated).
func (s *Service) RestoreBackingServiceSnapshot(ctx context.Context, actor *domain.User, orgID, backingID, backupID string, snapshotSecret string, restartLinkedEnv bool) (agent.RestoreBackingServiceSnapshotResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "backing.restore")
	if err != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, err
	}
	rec, err := getScopedByID[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, strings.TrimSpace(backingID), org.OrgID)
	if err != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, ErrNotFound
	}
	bkp, err := getScopedByID[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, strings.TrimSpace(backupID), org.OrgID)
	if err != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, ErrNotFound
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, rec.ServerID, org.OrgID)
	if err != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, ErrNotFound
	}

	snapBytes, rErr := os.ReadFile(bkp.ArchivePath)
	if rErr != nil {
		snapBytes, rErr = os.ReadFile(filepath.Join(s.DataDir, "backups", filepath.Base(bkp.ArchivePath)))
	}
	if rErr != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, rErr
	}

	if strings.TrimSpace(snapshotSecret) == "" {
		if secMap, serr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rec.VaultSecretPath); serr == nil {
			snapshotSecret = secMap["secret"]
		}
	}

	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	var resp agent.RestoreBackingServiceSnapshotResp
	if err := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RestoreBackingServiceSnapshot", agent.RestoreBackingServiceSnapshotReq{
		BackingID:      rec.BackingID,
		ExpectedSHA256: bkp.SHA256,
		SnapshotSecret: snapshotSecret,
		SnapshotBytes:  snapBytes,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return agent.RestoreBackingServiceSnapshotResp{}, err
	}

	if restartLinkedEnv && rec.LinkedEnvID != "" {
		if linkedEnv, lerr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.LinkedEnvID, org.OrgID); lerr == nil && linkedEnv.ActiveReleaseID != "" {
			_, _ = s.RestartEnvironment(ctx, actor, org.OrgID, linkedEnv.EnvID)
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "backing_service", rec.BackingID, "backing.restore", "allow",
		fmt.Sprintf("restored point-in-time snapshot %s (%d bytes) onto %s", bkp.BackupID, resp.RestoredBytes, rec.Name))
	return resp, nil
}

// ============================================================================
// Pillar 2: Multi-Host Service Pools & Zero-Downtime Rolling Clusters
// ============================================================================

// UpdateEnvironmentClusterPool attaches an environment across 1..N enrolled hosts with a configurable
// rolling batch size (1 = strict one-host-at-a-time health-fenced rolling rollout).
func (s *Service) UpdateEnvironmentClusterPool(
	ctx context.Context,
	actor *domain.User,
	orgID, envID string,
	additionalServerIDs []string,
	rollingBatchSize int,
) (domain.Environment, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "env.cluster_pool")
	if err != nil {
		return domain.Environment{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, err
	}

	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.Environment{}, ErrNotFound
	}

	var extraIDs []string
	for _, rawID := range additionalServerIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || id == env.ServerID || slices.Contains(extraIDs, id) {
			continue
		}
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, id, org.OrgID)
		if serr != nil {
			return domain.Environment{}, fmt.Errorf("%w: server %s not found in organization", ErrInvalidInput, id)
		}
		if srv.State == domain.ServerRevoked || srv.State == domain.ServerDetached {
			return domain.Environment{}, fmt.Errorf("%w: server %s is %s", ErrInvalidInput, srv.Name, srv.State)
		}
		extraIDs = append(extraIDs, id)
	}

	totalHosts := 1 + len(extraIDs)
	if rollingBatchSize <= 0 {
		rollingBatchSize = 1
	}
	if rollingBatchSize > totalHosts {
		rollingBatchSize = totalHosts
	}

	env.ClusterServerIDs = extraIDs
	env.RollingBatchSize = rollingBatchSize
	if env.HostStatuses != nil {
		allowed := env.EffectiveServerIDs()
		for k := range env.HostStatuses {
			if !slices.Contains(allowed, k) {
				delete(env.HostStatuses, k)
			}
		}
	}
	env.UpdatedAt = time.Now().UTC()

	rawEnv, _ := json.Marshal(env)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
			"org_id":      env.OrgID,
			"project_id":  env.ProjectID,
			"service_id":  env.ServiceID,
			"server_id":   env.ServerID,
			"domain":      env.Domain,
			"record_json": string(rawEnv),
		})
	}); err != nil {
		return domain.Environment{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.cluster_pool", "allow",
		fmt.Sprintf("configured %d-host cluster pool on %s (rolling_batch_size=%d)", totalHosts, env.Name, rollingBatchSize))
	return env, nil
}

// ProbeEnvironmentCluster inspects every host in an environment's cluster pool, runs live HTTP edge probes,
// flags unhealthy nodes as "outlier_ejected", and triggers incident webhooks + outbound alerts on degradation.
func (s *Service) ProbeEnvironmentCluster(ctx context.Context, actor *domain.User, orgID, envID string) (domain.Environment, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "env.cluster_probe")
	if err != nil {
		return domain.Environment{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.Environment{}, ErrNotFound
	}
	svcRec, _ := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, org.OrgID)
	healthPath := defaultStr(svcRec.HealthPath, "/healthz")
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}

	hostIDs := env.EffectiveServerIDs()
	statuses := make(map[string]domain.ClusterHostStatus, len(hostIDs))
	healthyCnt := 0
	outlierCnt := 0
	var maxLatency int64
	now := time.Now().UTC()

	httpCli := &http.Client{Timeout: 3 * time.Second}

	for _, srvID := range hostIDs {
		st := domain.ClusterHostStatus{
			ServerID:      srvID,
			HealthState:   "outlier_ejected",
			LastCheckedAt: now,
		}
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if serr != nil {
			st.ErrorDetail = "server record missing"
			outlierCnt++
			statuses[srvID] = st
			continue
		}
		st.ServerName = srv.Name
		if srv.Cordoned {
			st.HealthState = "draining"
			st.ErrorDetail = defaultStr(srv.CordonedReason, "cordoned for host maintenance")
			statuses[srvID] = st
			continue
		}

		start := time.Now()
		rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			st.ErrorDetail = derr.Error()
			outlierCnt++
			statuses[srvID] = st
			continue
		}
		var insp agent.InspectEnvironmentResp
		ierr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "InspectEnvironment", agent.InspectEnvironmentReq{
			EnvID: env.EnvID,
		}, &insp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rpcCli.Close()
		if ierr != nil {
			st.ErrorDetail = ierr.Error()
			outlierCnt++
			statuses[srvID] = st
			continue
		}

		edgeHTTP := normalizeEdgeAddrForRPC(srv.RPCAddr, defaultStr(insp.HTTPAddr, srv.HTTPAddr))
		edgeHTTPS := normalizeEdgeAddrForRPC(srv.RPCAddr, defaultStr(insp.HTTPSAddr, srv.HTTPSAddr))
		st.ActiveReleaseID = insp.ActiveReleaseID
		st.HTTPAddr = edgeHTTP
		st.HTTPSAddr = edgeHTTPS

		if !insp.LiveHealthy || insp.DriftDetected || insp.ActiveReleaseID == "" {
			st.ErrorDetail = defaultStr(insp.DriftNotes, "environment not healthy on host")
			outlierCnt++
			statuses[srvID] = st
			continue
		}

		// Live HTTP edge probe against this specific host's EdgeProxy
		if edgeHTTP != "" && slices.Contains(svcRec.Protocols, "http") {
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+edgeHTTP+healthPath, nil)
			if rerr == nil {
				req.Host = env.Domain
				resp, perr := httpCli.Do(req)
				if perr != nil {
					st.ErrorDetail = perr.Error()
					outlierCnt++
					statuses[srvID] = st
					continue
				}
				_ = resp.Body.Close()
				if resp.StatusCode >= 500 {
					st.ErrorDetail = fmt.Sprintf("HTTP %d on %s", resp.StatusCode, healthPath)
					outlierCnt++
					statuses[srvID] = st
					continue
				}
			}
		}

		lat := time.Since(start).Milliseconds()
		if lat > maxLatency {
			maxLatency = lat
		}
		st.LatencyMS = lat
		st.HealthState = "healthy"
		healthyCnt++
		statuses[srvID] = st
	}

	env.HostStatuses = statuses
	env.LastProbedAt = &now
	env.LastProbeLatencyMS = maxLatency
	switch {
	case healthyCnt > 0 && outlierCnt == 0:
		env.ObservedState = "healthy"
		env.DriftNotes = ""
	case healthyCnt > 0 && outlierCnt > 0:
		env.ObservedState = "degraded"
		env.DriftNotes = fmt.Sprintf("%d/%d cluster hosts ejected as unhealthy outliers", outlierCnt, len(hostIDs))
	default:
		env.ObservedState = "degraded"
		env.DriftNotes = "all cluster hosts unreachable or unhealthy"
	}
	env.UpdatedAt = now

	rawEnv, _ := json.Marshal(env)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
			"org_id":      env.OrgID,
			"project_id":  env.ProjectID,
			"service_id":  env.ServiceID,
			"server_id":   env.ServerID,
			"domain":      env.Domain,
			"record_json": string(rawEnv),
		})
	})

	if outlierCnt > 0 {
		go s.DispatchAlertWebhooks(context.Background(), org.OrgID, "environment.unhealthy", map[string]any{
			"env_id":        env.EnvID,
			"env_name":      env.Name,
			"healthy_hosts": healthyCnt,
			"outlier_hosts": outlierCnt,
			"total_hosts":   len(hostIDs),
		})
	}
	return env, nil
}

// runMultiHostRollingDeploy orchestrates batch-by-batch StageAndVerify + ActivateCutover (or SetCanaryTraffic)
// across all hosts in env.EffectiveServerIDs(), automatically rolling back already-updated hosts if any
// host in a later batch fails verification or cutover.
func (s *Service) runMultiHostRollingDeploy(
	ctx context.Context,
	op *domain.Operation,
	env *domain.Environment,
	svcRec domain.Service,
	srcDir, branch, resolvedCommit string,
	appSchema, minSchema, canaryWeight int,
	primaryBuild profiles.BuildResult,
	relRec *domain.Release,
	mergedEnv map[string]string,
	activeSecretKeys []string,
	failOp func(code, msg string, cause error) error,
) error {
	orgID := op.OrgID
	envID := env.EnvID
	relID := relRec.ReleaseID
	priorReleaseID := env.ActiveReleaseID

	hostIDs := env.EffectiveServerIDs()
	allServers := make([]domain.Server, 0, len(hostIDs))
	servers := make([]domain.Server, 0, len(hostIDs))
	var cordonedServers []domain.Server
	for _, id := range hostIDs {
		srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, id, orgID)
		if err != nil {
			return failOp("server_not_found", fmt.Sprintf("cluster host %s not found: %v", id, err), err)
		}
		allServers = append(allServers, srv)
		if srv.Cordoned {
			cordonedServers = append(cordonedServers, srv)
		} else {
			servers = append(servers, srv)
		}
	}
	if len(servers) == 0 {
		servers = allServers
		cordonedServers = nil
	}

	batchSize := env.RollingBatchSize
	if batchSize <= 0 {
		batchSize = 1
	}

	buildsByTarget := map[string]profiles.BuildResult{
		strings.ToLower(primaryBuild.Artifact.TargetOS + "/" + primaryBuild.Artifact.TargetArch): primaryBuild,
	}

	if env.HostStatuses == nil {
		env.HostStatuses = make(map[string]domain.ClusterHostStatus, len(allServers))
	}
	for _, cSrv := range cordonedServers {
		prev := env.HostStatuses[cSrv.ServerID]
		env.HostStatuses[cSrv.ServerID] = domain.ClusterHostStatus{
			ServerID:        cSrv.ServerID,
			ServerName:      cSrv.Name,
			ActiveReleaseID: defaultStr(prev.ActiveReleaseID, priorReleaseID),
			HTTPAddr:        normalizeEdgeAddrForRPC(cSrv.RPCAddr, cSrv.HTTPAddr),
			HTTPSAddr:       normalizeEdgeAddrForRPC(cSrv.RPCAddr, cSrv.HTTPSAddr),
			HealthState:     "draining",
			ErrorDetail:     defaultStr(cSrv.CordonedReason, "cordoned for host maintenance"),
			LastCheckedAt:   time.Now().UTC(),
		}
		s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "rolling_skip_cordoned",
			fmt.Sprintf("Skipping cordoned cluster host %s (%s) while rolling out %s to active pool", cSrv.Name, cSrv.CordonedReason, relID))
	}

	var updatedServers []domain.Server
	var primaryActResp agent.ActivateCutoverResp
	var primarySplitResp agent.SetCanaryTrafficResp
	var lastHealthSummary string

	rollbackUpdated := func(reason string) {
		if priorReleaseID == "" || len(updatedServers) == 0 {
			return
		}
		s.AppendOperationLog(context.Background(), op.OperationID, orgID, "warn", "cluster_fenced_rollback",
			fmt.Sprintf("Rolling back %d already-updated cluster host(s) to %s after failure: %s", len(updatedServers), priorReleaseID, reason))
		for _, prevSrv := range updatedServers {
			cli, derr := s.dialServerAgent(context.Background(), orgID, prevSrv)
			if derr != nil {
				continue
			}
			if canaryWeight > 0 && canaryWeight < 100 {
				var abResp agent.AbortCanaryResp
				_ = invokeAgentRPC(context.Background(), cli, agent.AgentServiceName, "AbortCanary", agent.AbortCanaryReq{
					EnvID:  envID,
					Domain: env.Domain,
					Epoch:  s.nextEpoch(),
				}, &abResp, rpc.CallOptions{Version: agent.AgentContractV2})
			} else {
				var rbResp agent.RollbackCutoverResp
				_ = invokeAgentRPC(context.Background(), cli, agent.AgentServiceName, "RollbackCutover", agent.RollbackCutoverReq{
					EnvID:           envID,
					Domain:          env.Domain,
					TargetReleaseID: priorReleaseID,
					Epoch:           s.nextEpoch(),
				}, &rbResp, rpc.CallOptions{Version: agent.AgentContractV2})
			}
			_ = cli.Close()
			st := env.HostStatuses[prevSrv.ServerID]
			st.ServerID = prevSrv.ServerID
			st.ServerName = prevSrv.Name
			st.ActiveReleaseID = priorReleaseID
			st.HealthState = "healthy"
			st.LastCheckedAt = time.Now().UTC()
			env.HostStatuses[prevSrv.ServerID] = st
		}
	}

	totalBatches := (len(servers) + batchSize - 1) / batchSize
	for bIdx := 0; bIdx < len(servers); bIdx += batchSize {
		end := min(len(servers), bIdx+batchSize)
		batch := servers[bIdx:end]
		batchNum := (bIdx / batchSize) + 1

		op.ProgressPct = 65 + (25*batchNum)/max(1, totalBatches)
		op.CurrentStep = fmt.Sprintf("rolling_batch_%d_of_%d", batchNum, totalBatches)
		_ = s.updateOperationState(ctx, op)

		for _, srv := range batch {
			targetKey := strings.ToLower(defaultStr(srv.OSName, s.hostReport.GOOS) + "/" + defaultStr(srv.Arch, s.hostReport.GOARCH))
			bOut, ok := buildsByTarget[targetKey]
			if !ok {
				_, curBuilderPriv := s.currentBuilderKeypair()
				built, berr := profiles.ExecuteIsolatedBuild(ctx, profiles.BuildInput{
					OrgID:            orgID,
					ProjectID:        env.ProjectID,
					Service:          svcRec,
					SourceDir:        srcDir,
					SourceBranch:     branch,
					SourceCommit:     resolvedCommit,
					TargetOS:         srv.OSName,
					TargetArch:       srv.Arch,
					AppSchemaVersion: appSchema,
					MinSchemaVersion: minSchema,
					LayerStore:       s.LayerStore,
					ArchiveDir:       filepath.Join(s.DataDir, "artifacts", "archives"),
					WorkBaseDir:      filepath.Join(s.DataDir, "work"),
					SigningKey:       curBuilderPriv,
					HostReport:       s.hostReport,
					RequestedBy:      op.RequestedBy,
				})
				if berr != nil {
					rollbackUpdated(berr.Error())
					return failOp("build_failed", berr.Error(), berr)
				}
				buildsByTarget[targetKey] = built
				bOut = built
			}

			env.HostStatuses[srv.ServerID] = domain.ClusterHostStatus{
				ServerID:        srv.ServerID,
				ServerName:      srv.Name,
				ActiveReleaseID: env.ActiveReleaseID,
				HealthState:     "draining",
				LastCheckedAt:   time.Now().UTC(),
			}

			startHost := time.Now()
			rpcCli, derr := s.dialServerAgent(ctx, orgID, srv)
			if derr != nil {
				env.HostStatuses[srv.ServerID] = domain.ClusterHostStatus{
					ServerID:      srv.ServerID,
					ServerName:    srv.Name,
					HealthState:   "failed",
					ErrorDetail:   derr.Error(),
					LastCheckedAt: time.Now().UTC(),
				}
				rollbackUpdated(derr.Error())
				s.persistEnvironmentRecord(context.Background(), *env)
				return failOp("agent_unreachable", fmt.Sprintf("host %s: %v", srv.Name, derr), derr)
			}

			var slsaEnvPtr *sbom.DSSEEnvelope
			var sbomInvPtr *sbom.Inventory
			if attRec, aErr := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, relID, orgID); aErr == nil {
				var e sbom.DSSEEnvelope
				var inv sbom.Inventory
				if json.Unmarshal([]byte(attRec.DSSEEnvelopeJSON), &e) == nil && json.Unmarshal([]byte(attRec.InventoryJSON), &inv) == nil {
					slsaEnvPtr = &e
					sbomInvPtr = &inv
				}
			}

			var stageResp agent.StageAndVerifyResp
			stageErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
				EnvID:                     envID,
				Domain:                    env.Domain,
				ReleaseID:                 relID,
				Epoch:                     s.nextEpoch(),
				ManifestDigest:            bOut.Artifact.ManifestDigest,
				Files:                     bOut.Files,
				ImageConfig:               bOut.Artifact.ImageConfig,
				Annotations:               bOut.Artifact.Annotations,
				Profile:                   bOut.Artifact.ProfileSnapshot,
				Attestation:               bOut.Artifact.Attestation,
				SLSAEnvelope:              slsaEnvPtr,
				SBOMInventory:             sbomInvPtr,
				RequireSignedSBOM:         env.RequireSignedSBOM,
				RequireZeroThirdPartySBOM: env.RequireZeroThirdPartySBOM,
				EnvVars:                   mergedEnv,
				SecretKeys:                activeSecretKeys,
				ResourceBounds:            env.ResourceBounds,
				AllowRoot:                 env.AllowRootFixture,
				RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
			}, &stageResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("stage:%s:%s", op.OperationID, srv.ServerID),
			})
			if stageErr != nil {
				_ = rpcCli.Close()
				env.HostStatuses[srv.ServerID] = domain.ClusterHostStatus{
					ServerID:      srv.ServerID,
					ServerName:    srv.Name,
					HealthState:   "failed",
					ErrorDetail:   s.scrubKnownSecrets(orgID, envID, stageErr.Error()),
					LastCheckedAt: time.Now().UTC(),
				}
				relRec.Status = "rejected_unhealthy"
				relRec.HealthSummary = fmt.Sprintf("host %s rejected candidate: %s", srv.Name, s.scrubKnownSecrets(orgID, envID, stageErr.Error()))
				rRaw, _ := json.Marshal(relRec)
				_ = s.Core.DB.WithTx(context.Background(), func(tx *store.Tx) error {
					return txUpsertMap(tx, domain.TableReleases, relRec.ReleaseID, map[string]string{
						"org_id":      orgID,
						"env_id":      envID,
						"status":      relRec.Status,
						"record_json": string(rRaw),
					})
				})
				rollbackUpdated(stageErr.Error())
				s.persistEnvironmentRecord(context.Background(), *env)
				return failOp("health_rejected", fmt.Sprintf("cluster host %s rejected candidate: %v", srv.Name, stageErr), stageErr)
			}
			if stageResp.SupplyChainAdmitted {
				s.markReleaseAttestationHostVerified(ctx, orgID, relID)
			}
			lastHealthSummary = stageResp.HealthSummary

			if canaryWeight > 0 && canaryWeight < 100 && priorReleaseID != "" {
				var splitResp agent.SetCanaryTrafficResp
				splitErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "SetCanaryTraffic", agent.SetCanaryTrafficReq{
					EnvID:           envID,
					Domain:          env.Domain,
					CanaryReleaseID: relID,
					WeightPct:       canaryWeight,
					Epoch:           s.nextEpoch(),
				}, &splitResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: fmt.Sprintf("canary:%s:%s", op.OperationID, srv.ServerID),
				})
				_ = rpcCli.Close()
				if splitErr != nil {
					rollbackUpdated(splitErr.Error())
					s.persistEnvironmentRecord(context.Background(), *env)
					return failOp("canary_split_failed", fmt.Sprintf("host %s: %v", srv.Name, splitErr), splitErr)
				}
				if srv.ServerID == env.ServerID {
					primarySplitResp = splitResp
				}
				env.HostStatuses[srv.ServerID] = domain.ClusterHostStatus{
					ServerID:        srv.ServerID,
					ServerName:      srv.Name,
					ActiveReleaseID: priorReleaseID,
					HTTPAddr:        normalizeEdgeAddrForRPC(srv.RPCAddr, splitResp.HTTPAddr),
					HTTPSAddr:       normalizeEdgeAddrForRPC(srv.RPCAddr, splitResp.HTTPSAddr),
					HealthState:     "healthy",
					LatencyMS:       time.Since(startHost).Milliseconds(),
					LastCheckedAt:   time.Now().UTC(),
				}
			} else {
				var actResp agent.ActivateCutoverResp
				actErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
					EnvID:            envID,
					Domain:           env.Domain,
					ReleaseID:        relID,
					Epoch:            s.nextEpoch(),
					RetainedReleases: env.ResourceBounds.RetainedReleases,
				}, &actResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: fmt.Sprintf("cutover:%s:%s", op.OperationID, srv.ServerID),
				})
				_ = rpcCli.Close()
				if actErr != nil {
					env.HostStatuses[srv.ServerID] = domain.ClusterHostStatus{
						ServerID:      srv.ServerID,
						ServerName:    srv.Name,
						HealthState:   "failed",
						ErrorDetail:   actErr.Error(),
						LastCheckedAt: time.Now().UTC(),
					}
					rollbackUpdated(actErr.Error())
					s.persistEnvironmentRecord(context.Background(), *env)
					return failOp("cutover_failed", fmt.Sprintf("host %s: %v", srv.Name, actErr), actErr)
				}
				if srv.ServerID == env.ServerID || primaryActResp.ActiveReleaseID == "" {
					primaryActResp = actResp
				}
				env.HostStatuses[srv.ServerID] = domain.ClusterHostStatus{
					ServerID:        srv.ServerID,
					ServerName:      srv.Name,
					ActiveReleaseID: actResp.ActiveReleaseID,
					HTTPAddr:        normalizeEdgeAddrForRPC(srv.RPCAddr, actResp.HTTPAddr),
					HTTPSAddr:       normalizeEdgeAddrForRPC(srv.RPCAddr, actResp.HTTPSAddr),
					HealthState:     "healthy",
					LatencyMS:       time.Since(startHost).Milliseconds(),
					LastCheckedAt:   time.Now().UTC(),
				}
			}

			updatedServers = append(updatedServers, srv)
			s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "rolling_cluster_cutover",
				fmt.Sprintf("[batch %d/%d] Host %s healthy on %s (%s)", batchNum, totalBatches, srv.Name, relID, stageResp.HealthSummary))
		}
	}

	if canaryWeight > 0 && canaryWeight < 100 && priorReleaseID != "" {
		s.finalizeCanaryRelease(ctx, op, env, relRec, lastHealthSummary, primarySplitResp)
		return nil
	}
	_ = queue.CompleteExternalEffect(ctx, "activate_cutover", relID, map[string]string{"env_id": envID})
	s.finalizeActivatedRelease(ctx, op, env, relRec, lastHealthSummary, primaryActResp)
	if len(cordonedServers) > 0 && len(updatedServers) > 0 {
		primaryCordoned := false
		for _, cSrv := range cordonedServers {
			if cSrv.ServerID == env.ServerID {
				primaryCordoned = true
				break
			}
		}
		if primaryCordoned {
			activeSrv := updatedServers[0]
			if st, ok := env.HostStatuses[activeSrv.ServerID]; ok {
				env.ObservedHTTPAddr = st.HTTPAddr
				env.ObservedHTTPSAddr = st.HTTPSAddr
			} else {
				env.ObservedHTTPAddr = normalizeEdgeAddrForRPC(activeSrv.RPCAddr, activeSrv.HTTPAddr)
				env.ObservedHTTPSAddr = normalizeEdgeAddrForRPC(activeSrv.RPCAddr, activeSrv.HTTPSAddr)
			}
			s.persistEnvironmentRecord(ctx, *env)
		}
	}
	return nil
}

func (s *Service) runMultiHostRollback(
	ctx context.Context,
	op *domain.Operation,
	env *domain.Environment,
	targetRelID string,
	failOp func(code, msg string, cause error) error,
) error {
	orgID := op.OrgID
	envID := env.EnvID
	hostIDs := env.EffectiveServerIDs()
	if env.HostStatuses == nil {
		env.HostStatuses = make(map[string]domain.ClusterHostStatus, len(hostIDs))
	}

	var primaryRB agent.RollbackCutoverResp
	for _, srvID := range hostIDs {
		srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
		if err != nil {
			return failOp("server_not_found", err.Error(), err)
		}
		rpcCli, err := s.dialServerAgent(ctx, orgID, srv)
		if err != nil {
			return failOp("agent_unreachable", err.Error(), err)
		}
		var rbResp agent.RollbackCutoverResp
		err = invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RollbackCutover", agent.RollbackCutoverReq{
			EnvID:           envID,
			Domain:          env.Domain,
			TargetReleaseID: targetRelID,
			Epoch:           s.nextEpoch(),
		}, &rbResp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rpcCli.Close()
		if err != nil {
			code := "rollback_failed"
			if strings.Contains(err.Error(), "schema") {
				code = "schema_rollback_incompatible"
			}
			return failOp(code, fmt.Sprintf("host %s: %v", srv.Name, err), err)
		}
		if srvID == env.ServerID || primaryRB.ActiveReleaseID == "" {
			primaryRB = rbResp
		}
		st := env.HostStatuses[srvID]
		st.ServerID = srvID
		st.ServerName = srv.Name
		st.ActiveReleaseID = rbResp.ActiveReleaseID
		st.HealthState = "healthy"
		st.ErrorDetail = ""
		st.LastCheckedAt = time.Now().UTC()
		env.HostStatuses[srvID] = st
	}

	fin := time.Now().UTC()
	priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, orgID)
	for _, pr := range priorRels {
		if pr.EnvID == env.EnvID {
			if pr.ReleaseID == primaryRB.ActiveReleaseID {
				pr.Status = "active"
				pr.ActivatedAt = &fin
			} else if pr.Status == "active" || pr.Status == "canary" {
				pr.Status = "rolled_back"
			} else {
				continue
			}
			pRaw, _ := json.Marshal(pr)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableReleases, pr.ReleaseID, map[string]string{
					"org_id":      orgID,
					"env_id":      env.EnvID,
					"status":      pr.Status,
					"record_json": string(pRaw),
				})
			})
		}
	}

	env.ActiveReleaseID = primaryRB.ActiveReleaseID
	env.CanaryReleaseID = ""
	env.CanaryWeightPct = 0
	env.CanaryCommitSHA = ""
	env.CurrentSchemaVersion = primaryRB.CurrentSchemaVer
	env.ObservedState = "healthy"
	env.DriftNotes = ""
	env.UpdatedAt = fin
	s.persistEnvironmentRecord(ctx, *env)

	op.ReleaseID = primaryRB.ActiveReleaseID
	op.State = domain.OpSucceeded
	op.ProgressPct = 100
	op.CurrentStep = "completed"
	op.CompletedAt = &fin
	op.ResultSummary = map[string]any{
		"active_release_id": primaryRB.ActiveReleaseID,
		"cluster_hosts":     len(hostIDs),
		"elapsed_millis":    primaryRB.ElapsedMillis,
	}
	s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "completed",
		fmt.Sprintf("Rolled back %d-host cluster pool to %s", len(hostIDs), primaryRB.ActiveReleaseID))
	_ = s.updateOperationState(ctx, op)
	return nil
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if strings.Contains(h, ":") {
		if splitH, _, err := net.SplitHostPort(h); err == nil {
			h = splitH
		}
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}
