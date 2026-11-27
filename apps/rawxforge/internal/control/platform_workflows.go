package control

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

type apiTokenCtxKey struct{}

// WithAPITokenScope binds a verified scoped API token to ctx so AuthorizeOrg enforces
// both tenant org isolation and role capping.
func WithAPITokenScope(ctx context.Context, tok *domain.APITokenRecord) context.Context {
	if tok == nil {
		return ctx
	}
	return context.WithValue(ctx, apiTokenCtxKey{}, tok)
}

func apiTokenFromContext(ctx context.Context) *domain.APITokenRecord {
	if ctx == nil {
		return nil
	}
	tok, _ := ctx.Value(apiTokenCtxKey{}).(*domain.APITokenRecord)
	return tok
}

// ============================================================================
// 1. Scoped API Tokens (SHA-256 at rest, Tenant-Bound, Privilege-Capped)
// ============================================================================

// MintAPIToken creates a scoped API token ("rft_<id>_<secret>") for orgID.
// The raw token is returned once and never persisted in store.DB or audit logs.
func (s *Service) MintAPIToken(
	ctx context.Context,
	actor *domain.User,
	orgID, name, scopedRole string,
	ttlDays int,
) (domain.APITokenRecord, string, error) {
	_, mem, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "api_token.mint")
	if err != nil {
		return domain.APITokenRecord{}, "", err
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return domain.APITokenRecord{}, "", fmt.Errorf("%w: token name is required", ErrInvalidInput)
	}
	wantRole := strings.ToLower(strings.TrimSpace(scopedRole))
	if wantRole == "" {
		wantRole = mem.Role
	}
	if RoleRank(wantRole) == 0 {
		return domain.APITokenRecord{}, "", fmt.Errorf("%w: invalid scoped role %q", ErrInvalidInput, scopedRole)
	}
	// Privilege non-escalation: an actor can never mint a token exceeding their own membership role
	// (billing role is only allowed if actor is billing or admin/owner).
	if wantRole == domain.RoleBilling {
		if mem.Role != domain.RoleBilling && RoleRank(mem.Role) < RoleRank(domain.RoleAdmin) {
			return domain.APITokenRecord{}, "", fmt.Errorf("%w: cannot mint %s token from %s membership", ErrInsufficientRole, wantRole, mem.Role)
		}
	} else if RoleRank(wantRole) > RoleRank(mem.Role) {
		return domain.APITokenRecord{}, "", fmt.Errorf("%w: cannot mint %s token from %s membership", ErrInsufficientRole, wantRole, mem.Role)
	}

	var randBytes [24]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return domain.APITokenRecord{}, "", err
	}
	tokID := genID("tok")
	shortHex := hex.EncodeToString(randBytes[:])
	rawToken := "rft_" + strings.TrimPrefix(tokID, "tok_") + "_" + shortHex
	sum := sha256.Sum256([]byte(rawToken))
	shaHex := hex.EncodeToString(sum[:])

	if ttlDays <= 0 || ttlDays > 365 {
		ttlDays = 30
	}
	now := time.Now().UTC()
	exp := now.Add(time.Duration(ttlDays) * 24 * time.Hour)
	prefix := rawToken
	if len(prefix) > 14 {
		prefix = prefix[:14]
	}

	rec := domain.APITokenRecord{
		TokenID:     tokID,
		OrgID:       orgID,
		UserID:      actor.UserID,
		UserEmail:   actor.Email,
		Name:        cleanName,
		TokenPrefix: prefix,
		TokenSHA256: shaHex,
		ScopedRole:  wantRole,
		ExpiresAt:   &exp,
		CreatedAt:   now,
	}
	rawJSON, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAPITokens, rec.TokenID, map[string]string{
			"org_id":       rec.OrgID,
			"user_id":      rec.UserID,
			"token_sha256": rec.TokenSHA256,
			"record_json":  string(rawJSON),
		})
	}); err != nil {
		return domain.APITokenRecord{}, "", err
	}
	s.registerRedactionValue(orgID, rawToken)
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "api_token", rec.TokenID, "api_token.mint", "allow",
		fmt.Sprintf("minted scoped API token %s (%s, role=%s)", rec.Name, rec.TokenPrefix+"...", rec.ScopedRole))
	return rec, rawToken, nil
}

// ListAPITokens returns organization-scoped API token metadata sorted newest-first.
func (s *Service) ListAPITokens(ctx context.Context, actor *domain.User, orgID string) ([]domain.APITokenRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "api_token.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.APITokenRecord](ctx, s.Core.DB, domain.TableAPITokens, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items, nil
}

// RevokeAPIToken revokes an API token immediately. Actors may revoke their own tokens; admins/owners may revoke any org token.
func (s *Service) RevokeAPIToken(ctx context.Context, actor *domain.User, orgID, tokenID string) error {
	_, mem, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "api_token.revoke")
	if err != nil {
		return err
	}
	rec, err := getScopedByID[domain.APITokenRecord](ctx, s.Core.DB, domain.TableAPITokens, tokenID, orgID)
	if err != nil {
		return err
	}
	if rec.UserID != actor.UserID && RoleRank(mem.Role) < RoleRank(domain.RoleAdmin) {
		return fmt.Errorf("%w: revoking another member's API token requires admin or owner role", ErrInsufficientRole)
	}
	now := time.Now().UTC()
	rec.RevokedAt = &now
	rawJSON, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAPITokens, rec.TokenID, map[string]string{
			"org_id":       rec.OrgID,
			"user_id":      rec.UserID,
			"token_sha256": rec.TokenSHA256,
			"record_json":  string(rawJSON),
		})
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "api_token", rec.TokenID, "api_token.revoke", "allow",
		fmt.Sprintf("revoked API token %s (%s...)", rec.Name, rec.TokenPrefix))
	return nil
}

// AuthenticateAPIToken verifies a raw "rft_..." bearer token in constant time, enforces revocation and expiry,
// updates LastUsedAt, and returns the owning User plus the scoped APITokenRecord.
func (s *Service) AuthenticateAPIToken(ctx context.Context, rawToken string) (*domain.User, *domain.APITokenRecord, error) {
	clean := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(clean, "rft_") || len(clean) < 20 {
		return nil, nil, ErrUnauthenticated
	}
	sum := sha256.Sum256([]byte(clean))
	wantHex := hex.EncodeToString(sum[:])

	var matched *domain.APITokenRecord
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := tx.FindByIndex(domain.TableAPITokens, "token_sha256", wantHex)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var candidate domain.APITokenRecord
			if json.Unmarshal([]byte(r.String("record_json")), &candidate) == nil {
				if len(candidate.TokenSHA256) == len(wantHex) &&
					subtle.ConstantTimeCompare([]byte(candidate.TokenSHA256), []byte(wantHex)) == 1 {
					matched = &candidate
					break
				}
			}
		}
		return nil
	})
	if matched == nil {
		return nil, nil, ErrUnauthenticated
	}
	now := time.Now().UTC()
	if matched.RevokedAt != nil {
		return nil, nil, ErrUnauthenticated
	}
	if matched.ExpiresAt != nil && !now.Before(*matched.ExpiresAt) {
		return nil, nil, ErrUnauthenticated
	}
	u, err := s.getUserByID(ctx, matched.UserID)
	if err != nil {
		return nil, nil, ErrUnauthenticated
	}
	// Best-effort LastUsedAt update if > 30s stale
	if matched.LastUsedAt == nil || now.Sub(*matched.LastUsedAt) > 30*time.Second {
		cp := *matched
		cp.LastUsedAt = &now
		if rawJSON, merr := json.Marshal(cp); merr == nil {
			_ = upsertRow(ctx, s.Core.DB, domain.TableAPITokens, cp.TokenID, map[string]string{
				"org_id":       cp.OrgID,
				"user_id":      cp.UserID,
				"token_sha256": cp.TokenSHA256,
				"record_json":  string(rawJSON),
			})
		}
		matched = &cp
	}
	return u, matched, nil
}

// ============================================================================
// 2. Workers, Cron Schedules & Immediate Schedule Execution (/networking)
// ============================================================================

// StopOrDeleteWorker stops a supervised background worker on the Customer-Host Agent and removes its spec.
func (s *Service) StopOrDeleteWorker(ctx context.Context, actor *domain.User, orgID, workerID string) error {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "worker.delete"); err != nil {
		return err
	}
	wk, err := getScopedByID[domain.SupervisedWorkerSpec](ctx, s.Core.DB, domain.TableWorkers, workerID, orgID)
	if err != nil {
		return err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableWorkers, wk.WorkerID)
	}); err != nil {
		return err
	}
	if env, eerr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, wk.EnvID, orgID); eerr == nil {
		_ = s.syncEnvWorkersToAgent(ctx, orgID, env)
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "worker", wk.WorkerID, "worker.delete", "allow", "stopped and removed supervised worker "+wk.Name)
	return nil
}

// RunScheduleNow triggers immediate execution of a scheduled cron task on its target Customer-Host Agent.
func (s *Service) RunScheduleNow(ctx context.Context, actor *domain.User, orgID, taskID string) (domain.ScheduledTaskSpec, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "schedule.run"); err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	task, err := getScopedByID[domain.ScheduledTaskSpec](ctx, s.Core.DB, domain.TableSchedules, taskID, orgID)
	if err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, task.EnvID, orgID)
	if err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	defer func() { _ = cli.Close() }()

	envVars, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, orgID, env)
	var resp agent.RunScheduledTaskResp
	callErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "RunScheduledTask", agent.RunScheduledTaskReq{
		EnvID:      env.EnvID,
		TaskID:     task.TaskID,
		Command:    task.Command,
		Args:       task.Args,
		EnvVars:    envVars,
		SecretKeys: secretKeys,
		TimeoutSec: task.TimeoutSec,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})

	now := time.Now().UTC()
	task.LastRunAt = &now
	if callErr != nil {
		task.LastStatus = "error: " + s.scrubKnownSecrets(orgID, env.EnvID, callErr.Error())
	} else if resp.ExitCode != 0 {
		task.LastStatus = fmt.Sprintf("failed (exit %d, %d ms)", resp.ExitCode, resp.DurationMS)
		callErr = fmt.Errorf("scheduled task %s exited with code %d", task.Name, resp.ExitCode)
	} else {
		task.LastStatus = fmt.Sprintf("succeeded (%d ms)", resp.DurationMS)
	}
	rawJSON, _ := json.Marshal(task)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSchedules, task.TaskID, map[string]string{
			"org_id":      orgID,
			"env_id":      task.EnvID,
			"record_json": string(rawJSON),
		})
	})
	outcome := "allow"
	if callErr != nil {
		outcome = "error"
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "schedule", task.TaskID, "schedule.run", outcome,
		fmt.Sprintf("executed schedule %s: %s", task.Name, task.LastStatus))
	return task, callErr
}

// DeleteSchedule removes a scheduled task from store.DB and syncs the updated schedule list to the host agent.
func (s *Service) DeleteSchedule(ctx context.Context, actor *domain.User, orgID, taskID string) error {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "schedule.delete"); err != nil {
		return err
	}
	task, err := getScopedByID[domain.ScheduledTaskSpec](ctx, s.Core.DB, domain.TableSchedules, taskID, orgID)
	if err != nil {
		return err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableSchedules, task.TaskID)
	}); err != nil {
		return err
	}
	if env, eerr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, task.EnvID, orgID); eerr == nil {
		_ = s.syncEnvWorkersToAgent(ctx, orgID, env)
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "schedule", task.TaskID, "schedule.delete", "allow", "removed schedule "+task.Name)
	return nil
}

// ============================================================================
// 3. Pull-Request Ephemeral Preview Environments (UI, CLI & GitHub Webhooks)
// ============================================================================

// LaunchPRPreviewEnvironment creates or updates an ephemeral PR preview environment for serviceID
// and triggers an immutable deployment for branch / commitSHA.
func (s *Service) LaunchPRPreviewEnvironment(
	ctx context.Context,
	actor *domain.User,
	orgID, serviceID string,
	prNumber int,
	branch, commitSHA, title string,
) (domain.Environment, domain.Operation, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "preview.launch")
	if err != nil {
		return domain.Environment{}, domain.Operation{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, domain.Operation{}, err
	}
	if prNumber <= 0 {
		return domain.Environment{}, domain.Operation{}, fmt.Errorf("%w: pull request number must be >= 1", ErrInvalidInput)
	}
	sv, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, serviceID, orgID)
	if err != nil {
		return domain.Environment{}, domain.Operation{}, err
	}
	cleanBranch := defaultStr(strings.TrimSpace(branch), sv.Branch)
	cleanTitle := defaultStr(strings.TrimSpace(title), fmt.Sprintf("PR #%d (%s)", prNumber, cleanBranch))

	allEnvs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, orgID)
	var previewEnv *domain.Environment
	var targetServerID string
	var clusterIDs []string
	var rollingBatch int
	var baseEnvVars map[string]string
	var baseDomain string
	var baseRuntimeUser string
	var allowRoot bool
	var foundBaseEnv bool
	for i := range allEnvs {
		ev := allEnvs[i]
		if ev.ServiceID == sv.ServiceID && ev.Kind == "preview" && ev.PullRequestNumber == prNumber {
			cp := ev
			previewEnv = &cp
		}
		if ev.ServiceID == sv.ServiceID && ev.Kind != "preview" && ev.ServerID != "" && targetServerID == "" {
			foundBaseEnv = true
			targetServerID = ev.ServerID
			clusterIDs = slices.Clone(ev.ClusterServerIDs)
			rollingBatch = ev.RollingBatchSize
			baseEnvVars = cloneStringMap(ev.EnvVars)
			baseDomain = ev.Domain
			baseRuntimeUser = ev.RuntimeUser
			allowRoot = ev.AllowRootFixture
		}
	}
	if targetServerID == "" {
		servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID)
		for _, srv := range servers {
			if srv.State == domain.ServerOnline {
				targetServerID = srv.ServerID
				break
			}
		}
		if targetServerID == "" && len(servers) > 0 {
			targetServerID = servers[0].ServerID
		}
	}
	if targetServerID == "" {
		return domain.Environment{}, domain.Operation{}, fmt.Errorf("%w: enroll a target server before launching a PR preview environment", ErrInvalidInput)
	}

	dom := formatPreviewDomain(sv.PreviewDomainTemplate, prNumber, sv.Slug, cleanBranch, baseDomain)
	injectedVars := make(map[string]string)
	if sv.PreviewCopyEnvVars && len(baseEnvVars) > 0 {
		for k, v := range baseEnvVars {
			injectedVars[k] = v
		}
	}
	injectedVars["RAWXFORGE_PREVIEW"] = "true"
	injectedVars["RAWXFORGE_PR_NUMBER"] = strconv.Itoa(prNumber)
	injectedVars["RAWXFORGE_PR_BRANCH"] = cleanBranch
	injectedVars["RAWXFORGE_PREVIEW_DOMAIN"] = dom

	if previewEnv == nil {
		effectiveAllowRoot := s.AllowLocalFixtures
		if foundBaseEnv {
			effectiveAllowRoot = allowRoot
		}
		created, cerr := s.CreateEnvironment(ctx, actor, domain.Environment{
			OrgID:             orgID,
			ProjectID:         sv.ProjectID,
			ServiceID:         sv.ServiceID,
			ServerID:          targetServerID,
			ClusterServerIDs:  clusterIDs,
			RollingBatchSize:  rollingBatch,
			Name:              fmt.Sprintf("PR #%d Preview", prNumber),
			Kind:              "preview",
			Domain:            dom,
			EnvVars:           injectedVars,
			RuntimeUser:       baseRuntimeUser,
			AllowRootFixture:  effectiveAllowRoot,
			PullRequestNumber: prNumber,
			PullRequestBranch: cleanBranch,
			PullRequestTitle:  cleanTitle,
		})
		if cerr != nil {
			return domain.Environment{}, domain.Operation{}, cerr
		}
		previewEnv = &created
	} else {
		if previewEnv.EnvVars == nil {
			previewEnv.EnvVars = make(map[string]string)
		}
		for k, v := range injectedVars {
			previewEnv.EnvVars[k] = v
		}
		if previewEnv.RuntimeUser == "" && baseRuntimeUser != "" {
			previewEnv.RuntimeUser = baseRuntimeUser
		}
		previewEnv.PullRequestBranch = cleanBranch
		previewEnv.PullRequestTitle = cleanTitle
		previewEnv.UpdatedAt = time.Now().UTC()
		s.persistEnvironmentRecord(ctx, *previewEnv)
	}

	if sv.PreviewAutoTLS {
		chal := "http-01"
		if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, targetServerID, orgID); serr != nil || srv.HTTPAddr == "" {
			chal = "dns-01"
		}
		if _, tlsErr := s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
			OrgID:         orgID,
			EnvID:         previewEnv.EnvID,
			Domain:        previewEnv.Domain,
			IssuerMode:    "acme_local_ca",
			ChallengeType: chal,
		}); tlsErr == nil {
			previewEnv.HTTPSEnabled = true
		}
	}

	op, derr := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
		OrgID:     orgID,
		EnvID:     previewEnv.EnvID,
		Branch:    cleanBranch,
		CommitSHA: strings.TrimSpace(commitSHA),
	})
	if derr != nil {
		return *previewEnv, domain.Operation{}, derr
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", previewEnv.EnvID, "preview.launch", "allow",
		fmt.Sprintf("launched PR #%d preview environment %s (%s)", prNumber, previewEnv.Domain, cleanBranch))
	return *previewEnv, op, nil
}

// ListOrgEnvironments returns all environments belonging to orgID.
func (s *Service) ListOrgEnvironments(ctx context.Context, orgID string) []domain.Environment {
	return queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(orgID))
}

// TeardownPreviewEnvironment stops running processes & edge routes on the host agent and removes an ephemeral preview environment.
func (s *Service) TeardownPreviewEnvironment(ctx context.Context, actor *domain.User, orgID, envID string) error {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "preview.teardown"); err != nil {
		return err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return err
	}
	if env.Kind != "preview" {
		return fmt.Errorf("%w: only preview environments can be torn down automatically (got kind=%q)", ErrInvalidInput, env.Kind)
	}
	for _, srvID := range env.EffectiveServerIDs() {
		if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID); serr == nil && srv.RPCAddr != "" {
			if cli, cerr := s.dialServerAgent(ctx, orgID, srv); cerr == nil {
				var tdResp agent.TeardownEnvironmentResp
				_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "TeardownEnvironment", agent.TeardownEnvironmentReq{
					EnvID:      env.EnvID,
					Epoch:      s.nextEpoch(),
					PurgeFiles: true,
				}, &tdResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = cli.Close()
			}
		}
	}
	tlsRecs := queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, orgID)
	backingRecs := queryByOrg[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, orgID)
	for _, bvc := range backingRecs {
		if bvc.LinkedEnvID != env.EnvID {
			continue
		}
		if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, bvc.ServerID, orgID); serr == nil && srv.RPCAddr != "" {
			if cli, cerr := s.dialServerAgent(ctx, orgID, srv); cerr == nil {
				var bResp agent.TeardownBackingServiceResp
				_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "TeardownBackingService", agent.TeardownBackingServiceReq{
					BackingID: bvc.BackingID,
				}, &bResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = cli.Close()
			}
		}
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		for _, tr := range tlsRecs {
			if tr.EnvID == env.EnvID {
				_ = tx.Delete(domain.TableDomainsTLS, tr.DomainID)
			}
		}
		for _, bvc := range backingRecs {
			if bvc.LinkedEnvID == env.EnvID {
				_ = tx.Delete(domain.TableBackingServices, bvc.BackingID)
			}
		}
		return tx.Delete(domain.TableEnvironments, env.EnvID)
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", env.EnvID, "preview.teardown", "allow",
		fmt.Sprintf("tore down preview environment %s (%s)", env.Name, env.Domain))
	return nil
}

func (s *Service) handleGitHubPullRequestWebhook(
	ctx context.Context,
	rc domain.RepositoryConnection,
	delID, scopedDelKey string,
	rawBody []byte,
) (domain.WebhookDelivery, error) {
	prEv, err := vcs.ParseGitHubPullRequestPayload(rawBody)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	rec := domain.WebhookDelivery{
		DeliveryID:        delID,
		OrgID:             rc.OrgID,
		RepoID:            rc.RepoID,
		Provider:          "github",
		EventType:         "pull_request",
		Branch:            prEv.HeadBranch,
		CommitSHA:         prEv.HeadSHA,
		CommitTimestamp:   prEv.UpdatedAt,
		SignatureVerified: true,
		ReceivedAt:        time.Now().UTC(),
	}
	sysActor := s.findOrgOwnerUser(ctx, rc.OrgID)
	svcs := queryByOrg[domain.Service](ctx, s.Core.DB, domain.TableServices, rc.OrgID)

	switch prEv.Action {
	case "opened", "synchronize", "reopened":
		rec.Outcome = "recorded"
		for _, sv := range svcs {
			if sv.RepoID == rc.RepoID && sysActor != nil {
				_, op, lerr := s.LaunchPRPreviewEnvironment(ctx, sysActor, rc.OrgID, sv.ServiceID, prEv.Number, prEv.HeadBranch, prEv.HeadSHA, prEv.Title)
				if lerr == nil {
					rec.OperationID = op.OperationID
					rec.Outcome = "preview_deployment_queued"
				}
			}
		}
	case "closed":
		rec.Outcome = "preview_closed_noop"
		envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rc.OrgID)
		for _, ev := range envs {
			if ev.Kind == "preview" && ev.PullRequestNumber == prEv.Number && sysActor != nil {
				for _, sv := range svcs {
					if sv.ServiceID == ev.ServiceID && sv.RepoID == rc.RepoID {
						if terr := s.TeardownPreviewEnvironment(ctx, sysActor, rc.OrgID, ev.EnvID); terr == nil {
							rec.Outcome = "preview_torn_down"
						}
					}
				}
			}
		}
	default:
		rec.Outcome = "ignored_pr_action_" + prEv.Action
	}

	rawRec, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWebhooks, scopedDelKey, map[string]string{
			"org_id":      rc.OrgID,
			"repo_id":     rc.RepoID,
			"record_json": string(rawRec),
		})
	})
	return rec, nil
}

// ============================================================================
// 4. Live Host Telemetry, On-Demand Health Probes & Signed Incident Webhooks
// ============================================================================

// HostTelemetrySnapshot summarizes live RPC telemetry from an enrolled Customer-Host Agent.
type HostTelemetrySnapshot struct {
	ServerID          string `json:"server_id"`
	ServerName        string `json:"server_name"`
	Reachable         bool   `json:"reachable"`
	OSArch            string `json:"os_arch"`
	Distro            string `json:"distro"`
	UptimeLabel       string `json:"uptime_label"`
	MemoryMB          string `json:"memory_mb"`
	Goroutines        int    `json:"goroutines"`
	DiskSummary       string `json:"disk_summary"`
	ManagedProcesses  int    `json:"managed_processes"`
	WorkerCount       int    `json:"worker_count"`
	SNICertCount      int    `json:"sni_cert_count"`
	DriftSummary      string `json:"drift_summary,omitempty"`
}

// CollectOrgHostTelemetry queries enrolled servers with a short bounded timeout for live observability rendering.
func (s *Service) CollectOrgHostTelemetry(ctx context.Context, orgID string, servers []domain.Server) []HostTelemetrySnapshot {
	out := make([]HostTelemetrySnapshot, 0, len(servers))
	for _, srv := range servers {
		snap := HostTelemetrySnapshot{
			ServerID:         srv.ServerID,
			ServerName:       srv.Name,
			OSArch:           defaultStr(srv.OSName, "linux") + "/" + defaultStr(srv.Arch, "amd64"),
			Distro:           srv.OSVersion,
			ManagedProcesses: srv.ManagedProcessCnt,
			DriftSummary:     srv.DriftSummary,
		}
		if srv.RPCAddr == "" || srv.State == domain.ServerPendingEnrollment || srv.State == domain.ServerRevoked || srv.State == domain.ServerDetached {
			snap.UptimeLabel = "—"
			snap.MemoryMB = "—"
			snap.DiskSummary = "—"
			out = append(out, snap)
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		cli, err := s.dialServerAgent(pctx, orgID, srv)
		if err == nil {
			var resp agent.InspectHostResp
			if ierr := invokeAgentRPC(pctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: srv.AgentHostID}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}); ierr == nil {
				snap.Reachable = true
				snap.OSArch = resp.GOOS + "/" + resp.GOARCH
				snap.Distro = resp.OSDistro
				snap.UptimeLabel = formatDurationCompact(time.Duration(resp.UptimeSec) * time.Second)
				snap.MemoryMB = fmt.Sprintf("%.1f MiB", float64(resp.HeapAllocBytes)/(1024*1024))
				s.ingestOrgTelemetryPoint(orgID, "server", srv.ServerID, srv.Name, "host_heap_mib", float64(resp.HeapAllocBytes)/(1024*1024), time.Now().UTC())
				snap.Goroutines = resp.Goroutines
				if resp.DiskTotalBytes > 0 {
					snap.DiskSummary = fmt.Sprintf("%.1f / %.1f GiB free", float64(resp.DiskFreeBytes)/(1024*1024*1024), float64(resp.DiskTotalBytes)/(1024*1024*1024))
				} else {
					snap.DiskSummary = "—"
				}
				snap.ManagedProcesses = resp.ManagedProcessCnt
				snap.WorkerCount = resp.WorkerCount
				snap.SNICertCount = resp.SNICertCount
				snap.DriftSummary = resp.DriftSummary
			}
			_ = cli.Close()
		}
		cancel()
		if !snap.Reachable {
			snap.UptimeLabel = "unreachable"
			snap.MemoryMB = "—"
			snap.DiskSummary = "—"
		}
		out = append(out, snap)
	}
	return out
}

func formatDurationCompact(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(1, int(d.Seconds())))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// EnvironmentProbeResult reports the outcome of an on-demand environment health check.
type EnvironmentProbeResult struct {
	EnvID       string `json:"env_id"`
	Healthy     bool   `json:"healthy"`
	StatusCode  int    `json:"status_code"`
	LatencyMS   int64  `json:"latency_ms"`
	Summary     string `json:"summary"`
	CheckedAt   string `json:"checked_at"`
}

// ProbeEnvironmentHealth performs an immediate RPC + HTTP edge health check against envID,
// updates ObservedState and LastProbeLatencyMS, and dispatches incident webhooks if unhealthy.
func (s *Service) ProbeEnvironmentHealth(ctx context.Context, actor *domain.User, orgID, envID string) (EnvironmentProbeResult, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "env.health_probe"); err != nil {
		return EnvironmentProbeResult{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return EnvironmentProbeResult{}, err
	}
	sv, _ := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, orgID)
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return EnvironmentProbeResult{}, err
	}

	t0 := time.Now()
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var httpEdgeAddr string
	rpcHealthy := false
	if cli, cerr := s.dialServerAgent(pctx, orgID, srv); cerr == nil {
		var insp agent.InspectEnvironmentResp
		if ierr := invokeAgentRPC(pctx, cli, agent.AgentServiceName, "InspectEnvironment", agent.InspectEnvironmentReq{EnvID: env.EnvID}, &insp, rpc.CallOptions{Version: agent.AgentContractV2}); ierr == nil {
			rpcHealthy = insp.LiveHealthy && !insp.DriftDetected
			httpEdgeAddr = insp.HTTPAddr
		}
		_ = cli.Close()
	}
	if httpEdgeAddr == "" {
		httpEdgeAddr = defaultStr(env.ObservedHTTPAddr, srv.HTTPAddr)
	}

	healthPath := defaultStr(sv.HealthPath, "/healthz")
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}

	statusCode := 0
	httpOK := false
	if httpEdgeAddr != "" && env.ActiveReleaseID != "" {
		req, rerr := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+httpEdgeAddr+healthPath, nil)
		if rerr == nil {
			req.Host = env.Domain
			resp, derr := (&http.Client{Timeout: 3 * time.Second}).Do(req)
			if derr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				statusCode = resp.StatusCode
				httpOK = resp.StatusCode >= 200 && resp.StatusCode < 400
			}
		}
	}

	latMS := max(int64(1), time.Since(t0).Milliseconds())
	now := time.Now().UTC()
	healthy := env.ActiveReleaseID != "" && (httpOK || rpcHealthy)

	var summary string
	if env.ActiveReleaseID == "" {
		env.ObservedState = "uninitialized"
		summary = fmt.Sprintf("no active release deployed yet (%d ms)", latMS)
	} else if healthy {
		env.ObservedState = "healthy"
		summary = fmt.Sprintf("healthy (HTTP %d in %d ms)", max(200, statusCode), latMS)
	} else {
		env.ObservedState = "degraded"
		summary = fmt.Sprintf("unhealthy probe (HTTP %d in %d ms)", statusCode, latMS)
	}
	env.LastProbedAt = &now
	env.LastProbeLatencyMS = latMS
	env.UpdatedAt = now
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

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.health_probe", "allow",
		fmt.Sprintf("probed %s (%s): %s", env.Name, env.Domain, summary))

	if env.ActiveReleaseID != "" && !healthy {
		s.DispatchAlertWebhooks(ctx, orgID, "environment.unhealthy", map[string]any{
			"env_id":      env.EnvID,
			"env_name":    env.Name,
			"domain":      env.Domain,
			"status_code": statusCode,
			"latency_ms":  latMS,
			"summary":     summary,
		})
	}

	return EnvironmentProbeResult{
		EnvID:      env.EnvID,
		Healthy:    healthy,
		StatusCode: statusCode,
		LatencyMS:  latMS,
		Summary:    summary,
		CheckedAt:  now.Format(time.RFC3339),
	}, nil
}

// CreateAlertWebhook registers an SSRF-checked, Vault-backed HMAC-SHA256 outbound incident webhook sink.
func (s *Service) CreateAlertWebhook(
	ctx context.Context,
	actor *domain.User,
	orgID, name, targetURL, signingSecret string,
	events []string,
) (domain.AlertWebhookRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "alert_webhook.create"); err != nil {
		return domain.AlertWebhookRecord{}, err
	}
	cleanURL := strings.TrimSpace(targetURL)
	if strings.HasPrefix(cleanURL, "/") || filepath.IsAbs(cleanURL) || strings.HasPrefix(strings.ToLower(cleanURL), "file://") {
		return domain.AlertWebhookRecord{}, fmt.Errorf("%w: alert webhook target must be an HTTP/HTTPS URL", vcs.ErrSSRFDenied)
	}
	if err := vcs.ValidateRepositoryURL(cleanURL, vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures}); err != nil {
		return domain.AlertWebhookRecord{}, err
	}
	sec := strings.TrimSpace(signingSecret)
	if len(sec) < 8 {
		return domain.AlertWebhookRecord{}, fmt.Errorf("%w: signing secret must be at least 8 characters", ErrInvalidInput)
	}
	if len(events) == 0 {
		events = []string{"operation.failed", "environment.unhealthy", "alert.test"}
	}

	whID := genID("awh")
	vaultPath := fmt.Sprintf("orgs/%s/alert_webhooks/%s", orgID, whID)
	if err := s.Vault.PutTenantSecret(orgID, orgID, vaultPath, map[string]string{"signing_secret": sec}); err != nil {
		return domain.AlertWebhookRecord{}, err
	}
	s.registerRedactionValue(orgID, sec)

	rec := domain.AlertWebhookRecord{
		WebhookID:       whID,
		OrgID:           orgID,
		Name:            defaultStr(name, "Incident Webhook"),
		TargetURL:       cleanURL,
		SecretVaultPath: vaultPath,
		Events:          events,
		Enabled:         true,
		LastStatus:      "configured",
		CreatedBy:       actor.UserID,
		CreatedAt:       time.Now().UTC(),
	}
	rawJSON, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAlertWebhooks, rec.WebhookID, map[string]string{
			"org_id":      orgID,
			"record_json": string(rawJSON),
		})
	}); err != nil {
		return domain.AlertWebhookRecord{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "alert_webhook", rec.WebhookID, "alert_webhook.create", "allow",
		fmt.Sprintf("registered signed incident webhook %s (%s)", rec.Name, sanitizeDisplayURL(rec.TargetURL)))
	return rec, nil
}

// DeleteAlertWebhook removes an outbound incident webhook sink and clears its Vault secret.
func (s *Service) DeleteAlertWebhook(ctx context.Context, actor *domain.User, orgID, webhookID string) error {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "alert_webhook.delete"); err != nil {
		return err
	}
	rec, err := getScopedByID[domain.AlertWebhookRecord](ctx, s.Core.DB, domain.TableAlertWebhooks, webhookID, orgID)
	if err != nil {
		return err
	}
	_ = s.Vault.PutTenantSecret(orgID, orgID, rec.SecretVaultPath, map[string]string{"revoked": "true"})
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableAlertWebhooks, rec.WebhookID)
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "alert_webhook", rec.WebhookID, "alert_webhook.delete", "allow", "removed alert webhook "+rec.Name)
	return nil
}

// TestAlertWebhook sends a signed test alert payload synchronously to webhookID and updates its delivery status.
func (s *Service) TestAlertWebhook(ctx context.Context, actor *domain.User, orgID, webhookID string) (domain.AlertWebhookRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "alert_webhook.test"); err != nil {
		return domain.AlertWebhookRecord{}, err
	}
	rec, err := getScopedByID[domain.AlertWebhookRecord](ctx, s.Core.DB, domain.TableAlertWebhooks, webhookID, orgID)
	if err != nil {
		return domain.AlertWebhookRecord{}, err
	}
	updated, derr := s.deliverSingleAlertWebhook(ctx, rec, "alert.test", map[string]any{
		"message":      "RawXForge signed incident webhook verification ping",
		"triggered_by": actor.Email,
	})
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "alert_webhook", rec.WebhookID, "alert_webhook.test", "allow",
		fmt.Sprintf("tested incident webhook %s: %s", rec.Name, updated.LastStatus))
	return updated, derr
}

// DispatchAlertWebhooks delivers signed JSON incident notifications to all enabled sinks subscribed to eventType.
func (s *Service) DispatchAlertWebhooks(ctx context.Context, orgID, eventType string, payload map[string]any) {
	if strings.TrimSpace(orgID) == "" {
		return
	}
	hooks := queryByOrg[domain.AlertWebhookRecord](ctx, s.Core.DB, domain.TableAlertWebhooks, orgID)
	for _, h := range hooks {
		if !h.Enabled || (len(h.Events) > 0 && !slices.Contains(h.Events, eventType)) {
			continue
		}
		_, _ = s.deliverSingleAlertWebhook(ctx, h, eventType, payload)
	}
	if org, err := s.getOrgRaw(ctx, orgID); err == nil && strings.TrimSpace(org.BillingEmail) != "" {
		cfg := s.GetOutboundSMTPConfig(ctx, orgID)
		if cfg.Enabled && cfg.Mode == "smtp" {
			rawSummary, _ := json.Marshal(payload)
			_, _ = s.DispatchTransactionalEmail(
				ctx,
				orgID,
				"ops.alert",
				org.BillingEmail,
				fmt.Sprintf("[RawXForge Alert] %s in %s", eventType, org.Name),
				fmt.Sprintf("Operational alert %q triggered for organization %s: %s", eventType, org.Name, s.scrubKnownSecrets(orgID, "", string(rawSummary))),
			)
		}
	}
}

func (s *Service) deliverSingleAlertWebhook(
	ctx context.Context,
	rec domain.AlertWebhookRecord,
	eventType string,
	payload map[string]any,
) (domain.AlertWebhookRecord, error) {
	if err := vcs.ValidateRepositoryURL(rec.TargetURL, vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures}); err != nil {
		return rec, err
	}
	var secret string
	if secMap, gerr := s.Vault.GetTenantSecret(rec.OrgID, rec.OrgID, rec.SecretVaultPath); gerr == nil {
		secret = secMap["signing_secret"]
	}
	now := time.Now().UTC()
	envelope := map[string]any{
		"delivery_id": genID("alrt"),
		"org_id":      rec.OrgID,
		"event":       eventType,
		"timestamp":   now.Format(time.RFC3339),
		"payload":     payload,
	}
	rawBytes, _ := json.Marshal(envelope)
	scrubbedBytes := []byte(s.scrubKnownSecrets(rec.OrgID, "", string(rawBytes)))

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(scrubbedBytes)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(dctx, http.MethodPost, rec.TargetURL, bytes.NewReader(scrubbedBytes))
	if err != nil {
		return rec, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "RawXForge-AlertWebhook/1.0")
	req.Header.Set("X-RawXForge-Event", eventType)
	req.Header.Set("X-RawXForge-Signature-256", sig)

	resp, callErr := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	rec.LastDeliveryAt = &now
	if callErr != nil {
		rec.LastStatus = "failed: " + sanitizeDisplayURL(s.scrubKnownSecrets(rec.OrgID, "", callErr.Error()))
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		rec.LastStatus = "HTTP " + strconv.Itoa(resp.StatusCode)
		if resp.StatusCode >= 400 {
			callErr = errors.New("webhook target returned " + rec.LastStatus)
		}
	}
	rawRec, _ := json.Marshal(rec)
	_ = upsertRow(context.Background(), s.Core.DB, domain.TableAlertWebhooks, rec.WebhookID, map[string]string{
		"org_id":      rec.OrgID,
		"record_json": string(rawRec),
	})
	return rec, callErr
}
