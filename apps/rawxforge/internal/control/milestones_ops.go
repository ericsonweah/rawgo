package control

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
)

var (
	ErrMFARequired    = errors.New("control: two-factor authentication verification required")
	ErrInvalidMFACode = errors.New("control: invalid or replayed two-factor authentication code")
)

var safeEnvVarKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

var reservedOrUnsafeEnvKeys = map[string]bool{
	"PATH":                  true,
	"HOME":                  true,
	"LD_PRELOAD":            true,
	"LD_LIBRARY_PATH":       true,
	"DYLD_INSERT_LIBRARIES": true,
	"DYLD_LIBRARY_PATH":     true,
	"PORT":                  true,
	"TCP_PORT":              true,
	"UDP_PORT":              true,
	"DATA_DIR":              true,
	"PYTHONPATH":            true,
	"NODE_OPTIONS":          true,
	"IFS":                   true,
	"SHELL":                 true,
	"USER":                  true,
}

// ============================================================================
// Milestone 1: Runtime EnvVars, Live Workload Logs & Zero-Rebuild Graceful Restart
// ============================================================================

// ValidateEnvVarKey validates non-secret runtime environment variable names and blocks reserved/unsafe process keys.
func ValidateEnvVarKey(key string) error {
	clean := strings.TrimSpace(key)
	if !safeEnvVarKeyRe.MatchString(clean) {
		return fmt.Errorf("%w: environment variable key %q must match [A-Za-z_][A-Za-z0-9_]*", ErrInvalidInput, key)
	}
	if reservedOrUnsafeEnvKeys[strings.ToUpper(clean)] {
		return fmt.Errorf("%w: environment variable key %q is managed or restricted by RawXForge runtime supervision", ErrInvalidInput, clean)
	}
	return nil
}

// UpsertEnvironmentVar sets or updates a non-secret configuration variable on envID and optionally triggers a graceful restart.
func (s *Service) UpsertEnvironmentVar(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, key, value string,
	restartNow bool,
) (domain.Environment, *agent.RestartEnvironmentResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "env.var_upsert")
	if err != nil {
		return domain.Environment{}, nil, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, nil, err
	}
	cleanKey := strings.TrimSpace(key)
	if err := ValidateEnvVarKey(cleanKey); err != nil {
		return domain.Environment{}, nil, err
	}
	if strings.ContainsRune(value, '\x00') || len(value) > 8192 {
		return domain.Environment{}, nil, fmt.Errorf("%w: environment variable value contains NUL byte or exceeds 8 KiB", ErrInvalidInput)
	}

	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Environment{}, nil, err
	}
	if slices.Contains(env.SecretKeys, cleanKey) {
		return domain.Environment{}, nil, fmt.Errorf("%w: %s is already registered as a Vault secret; rotate it in Profiles & Vault Secrets instead", ErrInvalidInput, cleanKey)
	}
	if env.EnvVars == nil {
		env.EnvVars = make(map[string]string)
	}
	env.EnvVars[cleanKey] = value
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "env.var_upsert", "allow",
		fmt.Sprintf("set non-secret env var %s on %s", cleanKey, env.Name))

	var restartOut *agent.RestartEnvironmentResp
	if restartNow && env.ActiveReleaseID != "" {
		res, rerr := s.RestartEnvironment(ctx, actor, orgID, envID)
		if rerr != nil {
			return env, nil, rerr
		}
		restartOut = &res
	}
	return env, restartOut, nil
}

// DeleteEnvironmentVar removes a non-secret configuration variable from envID and optionally triggers a graceful restart.
func (s *Service) DeleteEnvironmentVar(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, key string,
	restartNow bool,
) (domain.Environment, *agent.RestartEnvironmentResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "env.var_delete")
	if err != nil {
		return domain.Environment{}, nil, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, nil, err
	}
	cleanKey := strings.TrimSpace(key)
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Environment{}, nil, err
	}
	delete(env.EnvVars, cleanKey)
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "env.var_delete", "allow",
		fmt.Sprintf("removed non-secret env var %s from %s", cleanKey, env.Name))

	var restartOut *agent.RestartEnvironmentResp
	if restartNow && env.ActiveReleaseID != "" {
		res, rerr := s.RestartEnvironment(ctx, actor, orgID, envID)
		if rerr != nil {
			return env, nil, rerr
		}
		restartOut = &res
	}
	return env, restartOut, nil
}

// RestartEnvironment performs a zero-rebuild graceful restart of the currently active release on envID,
// injecting updated runtime EnvVars and rotated Vault secrets while verifying readiness before draining the prior process.
func (s *Service) RestartEnvironment(ctx context.Context, actor *domain.User, orgID, envID string) (agent.RestartEnvironmentResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "env.restart")
	if err != nil {
		return agent.RestartEnvironmentResp{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return agent.RestartEnvironmentResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return agent.RestartEnvironmentResp{}, err
	}
	if env.ActiveReleaseID == "" {
		return agent.RestartEnvironmentResp{}, fmt.Errorf("%w: environment %s has no active release to restart", ErrInvalidInput, env.Name)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return agent.RestartEnvironmentResp{}, err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return agent.RestartEnvironmentResp{}, err
	}
	defer func() { _ = cli.Close() }()

	mergedEnv, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, orgID, env)
	if rel, rerr := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, env.ActiveReleaseID, orgID); rerr == nil && rel.VersionNumber > 0 {
		mergedEnv["RELEASE_VERSION"] = fmt.Sprintf("v%d.0.0", rel.VersionNumber)
	}

	var resp agent.RestartEnvironmentResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "RestartEnvironment", agent.RestartEnvironmentReq{
		EnvID:       env.EnvID,
		Domain:      env.Domain,
		Epoch:       s.nextEpoch(),
		EnvVars:     mergedEnv,
		SecretKeys:  secretKeys,
		AllowRoot:   env.AllowRootFixture,
		RuntimeUser: strings.TrimSpace(env.RuntimeUser),
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "env.restart", "error", err.Error())
		return agent.RestartEnvironmentResp{}, err
	}
	for _, extraID := range env.ClusterServerIDs {
		if extraID == "" || extraID == env.ServerID {
			continue
		}
		if extraSrv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, extraID, orgID); serr == nil && !extraSrv.Cordoned {
			if eCli, derr := s.dialServerAgent(ctx, orgID, extraSrv); derr == nil {
				var eResp agent.RestartEnvironmentResp
				_ = invokeAgentRPC(ctx, eCli, agent.AgentServiceName, "RestartEnvironment", agent.RestartEnvironmentReq{
					EnvID:       env.EnvID,
					Domain:      env.Domain,
					Epoch:       s.nextEpoch(),
					EnvVars:     mergedEnv,
					SecretKeys:  secretKeys,
					AllowRoot:   env.AllowRootFixture,
					RuntimeUser: strings.TrimSpace(env.RuntimeUser),
				}, &eResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = eCli.Close()
			}
		}
	}

	env.ObservedState = "healthy"
	env.ObservedHTTPAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, resp.HTTPAddr)
	env.ObservedHTTPSAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, resp.HTTPSAddr)
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)
	_ = s.syncEnvWorkersToAgent(ctx, orgID, env)

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "env.restart", "allow",
		fmt.Sprintf("restarted %s (%s) in %d ms (%s)", env.Name, resp.ActiveReleaseID, resp.ElapsedMillis, resp.HealthSummary))
	return resp, nil
}

// InspectLiveEnvironment queries scrubbed live workload stdout/stderr logs and observed state from the Customer-Host Agent.
func (s *Service) InspectLiveEnvironment(ctx context.Context, actor *domain.User, orgID, envID string, logLines int) (agent.InspectEnvironmentResp, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "env.inspect_logs"); err != nil {
		return agent.InspectEnvironmentResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return agent.InspectEnvironmentResp{}, err
	}
	if env.ServerID == "" {
		return agent.InspectEnvironmentResp{EnvID: env.EnvID}, nil
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return agent.InspectEnvironmentResp{}, err
	}
	if logLines <= 0 {
		logLines = 80
	} else if logLines > 200 {
		logLines = 200
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return agent.InspectEnvironmentResp{}, err
	}
	defer func() { _ = cli.Close() }()

	// Ensure Vault redaction cache is populated for this environment before scrubbing returned log lines
	_, _ = s.assembleRuntimeEnvAndSecrets(ctx, orgID, env)

	var resp agent.InspectEnvironmentResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectEnvironment", agent.InspectEnvironmentReq{
		EnvID:    env.EnvID,
		LogLines: logLines,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return agent.InspectEnvironmentResp{}, err
	}
	for i := range resp.RecentLogs {
		resp.RecentLogs[i] = s.scrubKnownSecrets(orgID, env.EnvID, resp.RecentLogs[i])
	}
	return resp, nil
}

func (s *Service) persistEnvironmentRecord(ctx context.Context, env domain.Environment) {
	eRaw, _ := json.Marshal(env)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
			"org_id":      env.OrgID,
			"project_id":  env.ProjectID,
			"service_id":  env.ServiceID,
			"server_id":   env.ServerID,
			"domain":      env.Domain,
			"record_json": string(eRaw),
		})
	})
}

// ============================================================================
// Milestone 2: Weighted Canary Rollouts (10% / 25% / 50% / Promote 100% / Abort 0%)
// ============================================================================

func (s *Service) finalizeCanaryRelease(
	ctx context.Context,
	op *domain.Operation,
	env *domain.Environment,
	relRec *domain.Release,
	healthSummary string,
	splitResp agent.SetCanaryTrafficResp,
) {
	fin := time.Now().UTC()
	priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, op.OrgID)
	for _, pr := range priorRels {
		if pr.EnvID == env.EnvID && pr.Status == "canary" && pr.ReleaseID != relRec.ReleaseID {
			pr.Status = "superseded"
			pRaw, _ := json.Marshal(pr)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableReleases, pr.ReleaseID, map[string]string{
					"org_id":      op.OrgID,
					"env_id":      env.EnvID,
					"status":      pr.Status,
					"record_json": string(pRaw),
				})
			})
		}
	}

	relRec.Status = "canary"
	relRec.HealthSummary = healthSummary
	rRaw, _ := json.Marshal(relRec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableReleases, relRec.ReleaseID, map[string]string{
			"org_id":      op.OrgID,
			"env_id":      env.EnvID,
			"status":      relRec.Status,
			"record_json": string(rRaw),
		})
	})

	var srvHost string
	if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, op.OrgID); serr == nil {
		srvHost = srv.RPCAddr
	}
	env.CanaryReleaseID = relRec.ReleaseID
	env.CanaryWeightPct = splitResp.CanaryWeightPct
	env.CanaryCommitSHA = relRec.SourceCommit
	env.ObservedHTTPAddr = normalizeEdgeAddrForRPC(srvHost, splitResp.HTTPAddr)
	env.ObservedHTTPSAddr = normalizeEdgeAddrForRPC(srvHost, splitResp.HTTPSAddr)
	env.ObservedState = "healthy"
	env.UpdatedAt = fin
	s.persistEnvironmentRecord(ctx, *env)

	op.State = domain.OpSucceeded
	op.ProgressPct = 100
	op.CurrentStep = "completed"
	op.CompletedAt = &fin
	op.ResultSummary = map[string]any{
		"active_release_id": splitResp.ActiveReleaseID,
		"canary_release_id": splitResp.CanaryReleaseID,
		"canary_weight_pct": splitResp.CanaryWeightPct,
		"active_weight_pct": splitResp.ActiveWeightPct,
	}
	s.AppendOperationLog(ctx, op.OperationID, op.OrgID, "info", "completed",
		fmt.Sprintf("Activated %d%% weighted canary split -> %s (stable %s retains %d%%)",
			splitResp.CanaryWeightPct, splitResp.CanaryReleaseID, splitResp.ActiveReleaseID, splitResp.ActiveWeightPct))
	_ = s.updateOperationState(ctx, op)
}

// UpdateCanaryWeight adjusts the live traffic weight of an active canary release (1..99%),
// promotes to 100% when weightPct == 100, or aborts to 0% when weightPct == 0.
func (s *Service) UpdateCanaryWeight(ctx context.Context, actor *domain.User, orgID, envID string, weightPct int) (domain.Environment, error) {
	if weightPct == 100 {
		return s.PromoteCanaryRelease(ctx, actor, orgID, envID)
	}
	if weightPct == 0 {
		return s.AbortCanaryRelease(ctx, actor, orgID, envID)
	}
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "deploy.canary_weight")
	if err != nil {
		return domain.Environment{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, err
	}
	if weightPct < 1 || weightPct > 99 {
		return domain.Environment{}, fmt.Errorf("%w: canary weight must be between 0 and 100 (got %d)", ErrInvalidInput, weightPct)
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	if env.CanaryReleaseID == "" {
		return domain.Environment{}, fmt.Errorf("%w: environment %s does not have an active canary release", ErrInvalidInput, env.Name)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return domain.Environment{}, err
	}
	defer func() { _ = cli.Close() }()

	var splitResp agent.SetCanaryTrafficResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SetCanaryTraffic", agent.SetCanaryTrafficReq{
		EnvID:           env.EnvID,
		Domain:          env.Domain,
		CanaryReleaseID: env.CanaryReleaseID,
		WeightPct:       weightPct,
		Epoch:           s.nextEpoch(),
	}, &splitResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return domain.Environment{}, err
	}
	for _, extraID := range env.ClusterServerIDs {
		if extraID == "" || extraID == env.ServerID {
			continue
		}
		if extraSrv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, extraID, orgID); serr == nil && !extraSrv.Cordoned {
			if eCli, derr := s.dialServerAgent(ctx, orgID, extraSrv); derr == nil {
				var eResp agent.SetCanaryTrafficResp
				_ = invokeAgentRPC(ctx, eCli, agent.AgentServiceName, "SetCanaryTraffic", agent.SetCanaryTrafficReq{
					EnvID:           env.EnvID,
					Domain:          env.Domain,
					CanaryReleaseID: env.CanaryReleaseID,
					WeightPct:       weightPct,
					Epoch:           s.nextEpoch(),
				}, &eResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = eCli.Close()
			}
		}
	}

	env.CanaryWeightPct = splitResp.CanaryWeightPct
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "deploy.canary_weight", "allow",
		fmt.Sprintf("adjusted canary %s traffic split to %d%% on %s", env.CanaryReleaseID, weightPct, env.Name))
	return env, nil
}

// PromoteCanaryRelease atomically promotes the environment's canary release to 100% live serving.
func (s *Service) PromoteCanaryRelease(ctx context.Context, actor *domain.User, orgID, envID string) (domain.Environment, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "deploy.canary_promote")
	if err != nil {
		return domain.Environment{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	if env.CanaryReleaseID == "" {
		return domain.Environment{}, fmt.Errorf("%w: environment %s has no canary release to promote", ErrInvalidInput, env.Name)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return domain.Environment{}, err
	}
	defer func() { _ = cli.Close() }()

	canaryID := env.CanaryReleaseID
	var promResp agent.PromoteCanaryResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "PromoteCanary", agent.PromoteCanaryReq{
		EnvID:  env.EnvID,
		Domain: env.Domain,
		Epoch:  s.nextEpoch(),
	}, &promResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return domain.Environment{}, err
	}
	for _, extraID := range env.ClusterServerIDs {
		if extraID == "" || extraID == env.ServerID {
			continue
		}
		if extraSrv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, extraID, orgID); serr == nil && !extraSrv.Cordoned {
			if eCli, derr := s.dialServerAgent(ctx, orgID, extraSrv); derr == nil {
				var eResp agent.PromoteCanaryResp
				_ = invokeAgentRPC(ctx, eCli, agent.AgentServiceName, "PromoteCanary", agent.PromoteCanaryReq{
					EnvID:  env.EnvID,
					Domain: env.Domain,
					Epoch:  s.nextEpoch(),
				}, &eResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = eCli.Close()
			}
		}
	}

	now := time.Now().UTC()
	priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, orgID)
	for _, pr := range priorRels {
		if pr.EnvID != env.EnvID {
			continue
		}
		if pr.ReleaseID == canaryID {
			pr.Status = "active"
			pr.ActivatedAt = &now
		} else if pr.Status == "active" || pr.Status == "canary" {
			pr.Status = "superseded"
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

	env.ActiveReleaseID = promResp.ActiveReleaseID
	env.CanaryReleaseID = ""
	env.CanaryWeightPct = 0
	env.CanaryCommitSHA = ""
	env.CurrentSchemaVersion = max(1, promResp.CurrentSchemaVer)
	env.ObservedHTTPAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, promResp.HTTPAddr)
	env.ObservedHTTPSAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, promResp.HTTPSAddr)
	env.ObservedTCPAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, promResp.TCPEdgeAddr)
	env.ObservedUDPAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, promResp.UDPEdgeAddr)
	env.ObservedState = "healthy"
	env.UpdatedAt = now
	s.persistEnvironmentRecord(ctx, env)

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "deploy.canary_promote", "allow",
		fmt.Sprintf("promoted canary release %s to 100%% serving on %s (%d ms)", canaryID, env.Name, promResp.ElapsedMillis))
	return env, nil
}

// AbortCanaryRelease immediately restores 100% traffic to the stable release and stops the canary candidate.
func (s *Service) AbortCanaryRelease(ctx context.Context, actor *domain.User, orgID, envID string) (domain.Environment, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "deploy.canary_abort")
	if err != nil {
		return domain.Environment{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	if env.CanaryReleaseID == "" {
		return domain.Environment{}, fmt.Errorf("%w: environment %s has no active canary release to abort", ErrInvalidInput, env.Name)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return domain.Environment{}, err
	}
	defer func() { _ = cli.Close() }()

	abortedID := env.CanaryReleaseID
	var abortResp agent.AbortCanaryResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "AbortCanary", agent.AbortCanaryReq{
		EnvID:  env.EnvID,
		Domain: env.Domain,
		Epoch:  s.nextEpoch(),
	}, &abortResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return domain.Environment{}, err
	}
	for _, extraID := range env.ClusterServerIDs {
		if extraID == "" || extraID == env.ServerID {
			continue
		}
		if extraSrv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, extraID, orgID); serr == nil && !extraSrv.Cordoned {
			if eCli, derr := s.dialServerAgent(ctx, orgID, extraSrv); derr == nil {
				var eResp agent.AbortCanaryResp
				_ = invokeAgentRPC(ctx, eCli, agent.AgentServiceName, "AbortCanary", agent.AbortCanaryReq{
					EnvID:  env.EnvID,
					Domain: env.Domain,
					Epoch:  s.nextEpoch(),
				}, &eResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = eCli.Close()
			}
		}
	}

	priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, orgID)
	for _, pr := range priorRels {
		if pr.EnvID == env.EnvID && pr.ReleaseID == abortedID {
			pr.Status = "rolled_back"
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

	env.CanaryReleaseID = ""
	env.CanaryWeightPct = 0
	env.CanaryCommitSHA = ""
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "deploy.canary_abort", "allow",
		fmt.Sprintf("aborted canary release %s on %s; restored 100%% traffic to %s", abortedID, env.Name, env.ActiveReleaseID))
	return env, nil
}

// ============================================================================
// Milestone 3: RFC 6238 TOTP 2FA (Pure-Go QR SVG), Recovery Codes, Member Lifecycle & Session Revocation
// ============================================================================

// TOTPSetupView holds the one-time provisioning secret, otpauth URI, and Base64 SVG QR data URI.
type TOTPSetupView struct {
	Secret     string       `json:"secret"`
	OTPAuthURI string       `json:"otpauth_uri"`
	QRDataURI  string       `json:"qr_data_uri"`
	QRImageSrc template.URL `json:"-"`
	Account    string       `json:"account"`
}

func userTOTPVaultPath(userID string) string {
	return "users/" + strings.TrimSpace(userID) + "/totp"
}

// BeginTOTPSetup generates a fresh 160-bit RFC 6238 Base32 secret and pure-Go SVG QR code for actor.
// Any previously confirmed TOTP secret remains active until ConfirmTOTPSetup succeeds.
func (s *Service) BeginTOTPSetup(ctx context.Context, actor *domain.User) (TOTPSetupView, error) {
	if actor == nil || actor.UserID == "" {
		return TOTPSetupView{}, ErrUnauthenticated
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		return TOTPSetupView{}, err
	}
	fullURI := auth.FormatOTPAuthURI("RawXForge", actor.Email, secret, 6, 30)
	acctLabel := actor.Email
	if len(acctLabel) > 40 {
		acctLabel = acctLabel[:40]
	}
	compactQRURI := "otpauth://totp/" + url.PathEscape("RawXForge:"+acctLabel) + "?issuer=RawXForge&secret=" + secret
	qrDataURI, err := EncodeQRSVGDataURI(compactQRURI)
	if err != nil {
		return TOTPSetupView{}, err
	}

	existing := make(map[string]string)
	if cur, gerr := s.Vault.GetTenantSecret("platform", "platform", userTOTPVaultPath(actor.UserID)); gerr == nil {
		for k, v := range cur {
			existing[k] = v
		}
	}
	existing["pending_secret"] = secret
	if err := s.Vault.PutTenantSecret("platform", "platform", userTOTPVaultPath(actor.UserID), existing); err != nil {
		return TOTPSetupView{}, err
	}
	s.registerRedactionValue("platform", secret)
	s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "user", actor.UserID, "auth.mfa_setup_begin", "allow", "initiated RFC 6238 TOTP setup")

	return TOTPSetupView{
		Secret:     secret,
		OTPAuthURI: fullURI,
		QRDataURI:  qrDataURI,
		QRImageSrc: template.URL(qrDataURI),
		Account:    actor.Email,
	}, nil
}

// ConfirmTOTPSetup verifies a 6-digit authenticator code against the pending TOTP secret,
// activates MFA on the user record, and returns 8 single-use recovery codes once.
func (s *Service) ConfirmTOTPSetup(ctx context.Context, actor *domain.User, code string) ([]string, error) {
	if actor == nil || actor.UserID == "" {
		return nil, ErrUnauthenticated
	}
	u, err := s.getUserByID(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	secMap, err := s.Vault.GetTenantSecret("platform", "platform", userTOTPVaultPath(u.UserID))
	if err != nil || strings.TrimSpace(secMap["pending_secret"]) == "" {
		return nil, fmt.Errorf("%w: start two-factor setup before confirming a verification code", ErrInvalidInput)
	}
	pendingSecret := strings.TrimSpace(secMap["pending_secret"])
	cleanCode := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	matched, matchedStep := auth.VerifyTOTPCode(pendingSecret, cleanCode, time.Now().UTC(), 30, 1, 6)
	if !matched {
		s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_confirm", "deny", "invalid 6-digit TOTP verification code")
		return nil, ErrInvalidMFACode
	}

	plainCodes, codeHashes, err := auth.GenerateRecoveryCodes(8)
	if err != nil {
		return nil, err
	}
	if err := s.Vault.PutTenantSecret("platform", "platform", userTOTPVaultPath(u.UserID), map[string]string{
		"secret":          pendingSecret,
		"recovery_hashes": strings.Join(codeHashes, ","),
		"confirmed_at":    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return nil, err
	}

	u.MFAEnabled = true
	u.MFARecoveryHashes = codeHashes
	u.MFAUsedStep = matchedStep
	if err := s.persistUserRecord(ctx, u); err != nil {
		return nil, err
	}
	s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_enabled", "allow", "enabled RFC 6238 TOTP 2FA with 8 single-use recovery codes")
	for _, org := range s.ListUserOrganizations(ctx, u.UserID) {
		_, _ = s.DispatchTransactionalEmail(ctx, org.OrgID, "security.mfa", u.Email, "[RawXForge] Two-Factor Authentication Enabled", "RFC 6238 TOTP two-factor authentication was enabled on your RawXForge account.")
	}
	return plainCodes, nil
}

// VerifyUserMFA verifies either a 6-digit RFC 6238 TOTP code (with time-step anti-replay)
// or a single-use recovery code, returning the updated User and a signed access JWT.
func (s *Service) VerifyUserMFA(ctx context.Context, userID, codeOrRecovery string) (*domain.User, string, error) {
	u, err := s.getUserByID(ctx, userID)
	if err != nil {
		return nil, "", ErrUnauthenticated
	}
	if !u.MFAEnabled {
		return nil, "", fmt.Errorf("%w: MFA is not enabled on this account", ErrInvalidInput)
	}
	secMap, gerr := s.Vault.GetTenantSecret("platform", "platform", userTOTPVaultPath(u.UserID))
	if gerr != nil || secMap["secret"] == "" {
		return nil, "", ErrUnauthenticated
	}

	clean := strings.TrimSpace(codeOrRecovery)
	compactDigits := strings.ReplaceAll(clean, " ", "")
	isSixDigits := len(compactDigits) == 6
	for i := 0; isSixDigits && i < len(compactDigits); i++ {
		if compactDigits[i] < '0' || compactDigits[i] > '9' {
			isSixDigits = false
		}
	}

	if isSixDigits {
		matched, step := auth.VerifyTOTPCode(secMap["secret"], compactDigits, time.Now().UTC(), 30, 1, 6)
		if !matched || step <= u.MFAUsedStep {
			s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_verify", "deny", "invalid or replayed TOTP code")
			return nil, "", ErrInvalidMFACode
		}
		u.MFAUsedStep = step
		u.LastLoginAt = time.Now().UTC()
		_ = s.persistUserRecord(ctx, u)
		tok, terr := s.issueUserJWT(u)
		if terr != nil {
			return u, "", terr
		}
		s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_verify", "allow", "verified RFC 6238 TOTP step-up login")
		return u, tok, nil
	}

	// Single-use recovery code verification (hashes stored in Vault)
	var storedHashes []string
	for _, h := range strings.Split(secMap["recovery_hashes"], ",") {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			storedHashes = append(storedHashes, trimmed)
		}
	}
	candHash := auth.HashRecoveryCode(clean)
	matchedIdx := -1
	for idx, storedHash := range storedHashes {
		if len(storedHash) == len(candHash) && subtle.ConstantTimeCompare([]byte(storedHash), []byte(candHash)) == 1 {
			matchedIdx = idx
		}
	}
	if matchedIdx < 0 {
		s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_verify", "deny", "invalid recovery code")
		return nil, "", ErrInvalidMFACode
	}

	storedHashes = slices.Delete(storedHashes, matchedIdx, matchedIdx+1)
	secUpdate := make(map[string]string, len(secMap))
	for k, v := range secMap {
		secUpdate[k] = v
	}
	secUpdate["recovery_hashes"] = strings.Join(storedHashes, ",")
	if err := s.Vault.PutTenantSecret("platform", "platform", userTOTPVaultPath(u.UserID), secUpdate); err != nil {
		return nil, "", err
	}
	u.MFARecoveryHashes = storedHashes
	u.LastLoginAt = time.Now().UTC()
	_ = s.persistUserRecord(ctx, u)
	tok, terr := s.issueUserJWT(u)
	if terr != nil {
		return u, "", terr
	}
	s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_recovery_used", "allow",
		fmt.Sprintf("authenticated via single-use recovery code (%d remaining)", len(storedHashes)))
	return u, tok, nil
}

// DisableTOTP verifies a live TOTP or recovery code before disabling 2FA on actor.
func (s *Service) DisableTOTP(ctx context.Context, actor *domain.User, codeOrRecovery string) error {
	if actor == nil || actor.UserID == "" {
		return ErrUnauthenticated
	}
	u, _, err := s.VerifyUserMFA(ctx, actor.UserID, codeOrRecovery)
	if err != nil {
		return err
	}
	_ = s.Vault.PutTenantSecret("platform", "platform", userTOTPVaultPath(u.UserID), map[string]string{"revoked": "true"})
	u.MFAEnabled = false
	u.MFARecoveryHashes = nil
	u.MFAUsedStep = 0
	if err := s.persistUserRecord(ctx, u); err != nil {
		return err
	}
	s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.mfa_disabled", "allow", "disabled two-factor authentication")
	for _, org := range s.ListUserOrganizations(ctx, u.UserID) {
		_, _ = s.DispatchTransactionalEmail(ctx, org.OrgID, "security.mfa", u.Email, "[RawXForge] Two-Factor Authentication Disabled", "Two-factor authentication was disabled on your RawXForge account.")
	}
	return nil
}

// VerifyPasswordCredentials verifies email + Argon2id password without bypassing MFA when MFAEnabled is true.
func (s *Service) VerifyPasswordCredentials(ctx context.Context, email, password string) (*domain.User, error) {
	u, err := s.getUserByEmail(ctx, email)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	ok, err := s.Core.Passwords.Verify(u.PasswordHash, password)
	if err != nil || !ok {
		s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.login", "deny", "invalid password")
		return nil, ErrUnauthenticated
	}
	return u, nil
}

// AuthenticateWithMFA verifies email + password and, when MFAEnabled is true, requires a valid TOTP or recovery code.
func (s *Service) AuthenticateWithMFA(ctx context.Context, email, password, mfaCode string) (*domain.User, string, error) {
	u, err := s.VerifyPasswordCredentials(ctx, email, password)
	if err != nil {
		return nil, "", err
	}
	if u.MFAEnabled {
		if strings.TrimSpace(mfaCode) == "" {
			return u, "", ErrMFARequired
		}
		return s.VerifyUserMFA(ctx, u.UserID, mfaCode)
	}
	u.LastLoginAt = time.Now().UTC()
	_ = s.persistUserRecord(ctx, u)
	tok, err := s.issueUserJWT(u)
	if err != nil {
		return u, "", err
	}
	return u, tok, nil
}

// RevokeOtherSessions increments actor.SecurityEpoch so all other browser sessions and previously issued JWTs
// are invalidated immediately while keeping the caller's active session valid when re-stamped.
func (s *Service) RevokeOtherSessions(ctx context.Context, actor *domain.User) (*domain.User, error) {
	if actor == nil || actor.UserID == "" {
		return nil, ErrUnauthenticated
	}
	u, err := s.getUserByID(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	if u.SecurityEpoch < 1 {
		u.SecurityEpoch = 1
	}
	u.SecurityEpoch++
	if err := s.persistUserRecord(ctx, u); err != nil {
		return nil, err
	}
	s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.sessions_revoked", "allow",
		fmt.Sprintf("revoked other sessions by advancing security_epoch to %d", u.SecurityEpoch))
	for _, org := range s.ListUserOrganizations(ctx, u.UserID) {
		_, _ = s.DispatchTransactionalEmail(ctx, org.OrgID, "security.sessions", u.Email, "[RawXForge] Active Sessions & Tokens Revoked", "Other browser sessions and JWT access tokens on your RawXForge account were revoked.")
	}
	return u, nil
}

// UpdateMemberRole updates an existing organization membership's RBAC role while enforcing privilege non-escalation and last-owner protection.
func (s *Service) UpdateMemberRole(ctx context.Context, actor *domain.User, orgID, membershipID, newRole string) (domain.Membership, error) {
	_, actorMem, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "org.update_member")
	if err != nil {
		return domain.Membership{}, err
	}
	wantRole := strings.ToLower(strings.TrimSpace(newRole))
	if RoleRank(wantRole) == 0 {
		return domain.Membership{}, fmt.Errorf("%w: invalid role %q", ErrInvalidInput, newRole)
	}
	targetMem, err := getScopedByID[domain.Membership](ctx, s.Core.DB, domain.TableMemberships, membershipID, orgID)
	if err != nil {
		return domain.Membership{}, err
	}
	if (wantRole == domain.RoleOwner || targetMem.Role == domain.RoleOwner) && actorMem.Role != domain.RoleOwner {
		return domain.Membership{}, fmt.Errorf("%w: only an organization owner can assign or modify the owner role", ErrInsufficientRole)
	}
	if targetMem.Role == domain.RoleOwner && wantRole != domain.RoleOwner {
		if s.countOrgOwners(ctx, orgID) <= 1 {
			return domain.Membership{}, fmt.Errorf("%w: cannot demote the sole owner of an organization", ErrInvalidInput)
		}
	}

	prevRole := targetMem.Role
	targetMem.Role = wantRole
	raw, _ := json.Marshal(targetMem)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMemberships, targetMem.MembershipID, map[string]string{
			"org_id":      orgID,
			"user_id":     targetMem.UserID,
			"role":        wantRole,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.Membership{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "membership", targetMem.MembershipID, "org.update_member", "allow",
		fmt.Sprintf("updated %s role from %s to %s", targetMem.UserEmail, prevRole, wantRole))
	return targetMem, nil
}

// RemoveMember removes a membership from orgID while protecting the organization's last owner.
func (s *Service) RemoveMember(ctx context.Context, actor *domain.User, orgID, membershipID string) error {
	_, actorMem, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "org.remove_member")
	if err != nil {
		return err
	}
	targetMem, err := getScopedByID[domain.Membership](ctx, s.Core.DB, domain.TableMemberships, membershipID, orgID)
	if err != nil {
		return err
	}
	if targetMem.Role == domain.RoleOwner && actorMem.Role != domain.RoleOwner {
		return fmt.Errorf("%w: only an organization owner can remove another owner", ErrInsufficientRole)
	}
	if targetMem.Role == domain.RoleOwner && s.countOrgOwners(ctx, orgID) <= 1 {
		return fmt.Errorf("%w: cannot remove the sole owner of an organization", ErrInvalidInput)
	}

	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableMemberships, targetMem.MembershipID)
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "membership", targetMem.MembershipID, "org.remove_member", "allow",
		fmt.Sprintf("removed member %s (%s)", targetMem.UserEmail, targetMem.Role))
	return nil
}

func (s *Service) countOrgOwners(ctx context.Context, orgID string) int {
	mems := queryByOrg[domain.Membership](ctx, s.Core.DB, domain.TableMemberships, orgID)
	owners := 0
	for _, m := range mems {
		if m.Role == domain.RoleOwner {
			owners++
		}
	}
	return owners
}

func (s *Service) persistUserRecord(ctx context.Context, u *domain.User) error {
	uRaw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableUsers, u.UserID, map[string]string{
			"email":         u.Email,
			"password_hash": u.PasswordHash,
			"record_json":   string(uRaw),
		})
	})
}

func (s *Service) issueUserJWT(u *domain.User) (string, error) {
	roles := []string{"user"}
	if u.IsPlatformAdmin {
		roles = append(roles, "admin")
	}
	epoch := max(uint64(1), u.SecurityEpoch)
	pair, err := s.Core.JWTService.IssueTokenPair(u.UserID, roles, []string{
		"epoch:" + strconv.FormatUint(epoch, 10),
	})
	if err != nil {
		return "", err
	}
	return pair.AccessToken, nil
}

func isContextSecurityEpochValid(ctx context.Context, u *domain.User) bool {
	if u == nil {
		return false
	}
	wantEpoch := max(uint64(1), u.SecurityEpoch)
	if sess := session.FromContext(ctx); sess != nil && sess.UserID() == u.UserID {
		gotEpoch, _ := strconv.ParseUint(defaultStr(sess.Get("security_epoch"), "1"), 10, 64)
		return gotEpoch == wantEpoch
	}
	if vt, ok := jwt.ClaimsFromContext(ctx); ok && vt != nil {
		wantScope := "epoch:" + strconv.FormatUint(wantEpoch, 10)
		if len(vt.Claims.Scopes) == 0 {
			return wantEpoch == 1
		}
		return vt.Claims.HasScope(wantScope)
	}
	return true
}
