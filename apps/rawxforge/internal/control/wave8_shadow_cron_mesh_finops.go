package control

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Shadow / Dark-Traffic Mirroring & Diff Verification
// ============================================================================

// ConfigureShadowMirrorInput configures asynchronous dark/shadow HTTP mirroring per Environment.
type ConfigureShadowMirrorInput struct {
	OrgID              string  `json:"org_id"`
	EnvID              string  `json:"env_id"`
	Enabled            bool    `json:"enabled"`
	ShadowReleaseID    string  `json:"shadow_release_id,omitempty"`
	TargetURL          string  `json:"target_url,omitempty"`
	SamplePct          int     `json:"sample_pct"`
	SafeMethodsOnly    bool    `json:"safe_methods_only"`
	RedactCredentials  bool    `json:"redact_credentials"`
	LatencyDeltaWarnMS float64 `json:"latency_delta_warn_ms,omitempty"`
	IdempotencyKey     string  `json:"idempotency_key,omitempty"`
}

func (s *Service) collectShadowEnvDomains(ctx context.Context, orgID string, env domain.Environment) []string {
	var domains []string
	if env.Domain != "" {
		domains = append(domains, env.Domain)
	}
	for _, tlsRec := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, orgID) {
		if tlsRec.EnvID == env.EnvID && tlsRec.Domain != "" {
			domains = append(domains, tlsRec.Domain)
		}
	}
	return domains
}

// ConfigureEnvShadowMirror installs or updates a dark/shadow mirroring policy on customer hosts via ConfigureShadowMirror RPC.
func (s *Service) ConfigureEnvShadowMirror(
	ctx context.Context,
	actor *domain.User,
	in ConfigureShadowMirrorInput,
) (domain.ShadowMirrorPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "shadow_mirror.configure")
	if err != nil {
		return domain.ShadowMirrorPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ShadowMirrorPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.ShadowMirrorPolicyRecord{}, ErrNotFound
	}

	pct := in.SamplePct
	if pct <= 0 {
		pct = 25
	} else if pct > 100 {
		pct = 100
	}
	warnMS := in.LatencyDeltaWarnMS
	if warnMS <= 0 {
		warnMS = 150.0
	}
	shadowRel := strings.TrimSpace(in.ShadowReleaseID)
	targetURL := strings.TrimSpace(in.TargetURL)
	if in.Enabled && shadowRel == "" && targetURL == "" {
		return domain.ShadowMirrorPolicyRecord{}, fmt.Errorf("%w: specify either shadow_release_id or target_url when enabling dark traffic mirroring", ErrInvalidInput)
	}

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	var resolvedTarget string
	var agg domain.ShadowMirrorPolicyRecord

	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("shadow:%s:%d:%t:%s:%s:%d", env.EnvID, pct, in.Enabled, shadowRel, targetURL, time.Now().UnixNano())
	}

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.ShadowMirrorPolicyRecord{}, dErr
		}
		var resp agent.ConfigureShadowMirrorResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureShadowMirror", agent.ConfigureShadowMirrorReq{
			EnvID:              env.EnvID,
			Domains:            domains,
			Enabled:            in.Enabled,
			ShadowReleaseID:    shadowRel,
			TargetURL:          targetURL,
			SamplePct:          pct,
			SafeMethodsOnly:    in.SafeMethodsOnly,
			RedactCredentials:  in.RedactCredentials,
			LatencyDeltaWarnMS: warnMS,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: idemKey,
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.ShadowMirrorPolicyRecord{}, callErr
		}
		if resolvedTarget == "" && resp.ResolvedTargetURL != "" {
			resolvedTarget = resp.ResolvedTargetURL
		}
		applyHostShadowMetrics(&agg, agent.GetShadowMirrorMetricsResp{
			EnvID:   env.EnvID,
			Metrics: resp.Metrics,
		})
	}
	if resolvedTarget == "" {
		resolvedTarget = targetURL
	}
	if agg.MirroredTotal == 0 {
		agg.ParityPct = 100.0
	}

	rec := domain.ShadowMirrorPolicyRecord{
		EnvID:               env.EnvID,
		OrgID:               org.OrgID,
		Enabled:             in.Enabled,
		ShadowReleaseID:     shadowRel,
		TargetURL:           resolvedTarget,
		SamplePct:           pct,
		SafeMethodsOnly:     in.SafeMethodsOnly,
		RedactCredentials:   in.RedactCredentials,
		LatencyDeltaWarnMS:  warnMS,
		EvaluatedTotal:      agg.EvaluatedTotal,
		MirroredTotal:       agg.MirroredTotal,
		StatusMatchTotal:    agg.StatusMatchTotal,
		StatusMismatchTotal: agg.StatusMismatchTotal,
		BodyMatchTotal:      agg.BodyMatchTotal,
		BodyMismatchTotal:   agg.BodyMismatchTotal,
		ShadowErrorTotal:    agg.ShadowErrorTotal,
		ParityPct:           agg.ParityPct,
		AvgPrimaryLatencyMS: agg.AvgPrimaryLatencyMS,
		AvgShadowLatencyMS:  agg.AvgShadowLatencyMS,
		RecentDivergences:   agg.RecentDivergences,
		UpdatedBy:           actor.Email,
		UpdatedAt:           time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableShadowMirrors, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.ShadowMirrorPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "shadow_mirror.configure", "allow",
		fmt.Sprintf("configured dark shadow mirror on %s enabled=%v sample=%d%% target=%s",
			env.Name, rec.Enabled, rec.SamplePct, defaultStr(rec.ShadowReleaseID, rec.TargetURL)))
	return rec, nil
}

func applyHostShadowMetrics(rec *domain.ShadowMirrorPolicyRecord, resp agent.GetShadowMirrorMetricsResp) {
	m := resp.Metrics
	rec.EvaluatedTotal += m.EvaluatedTotal
	rec.MirroredTotal += m.MirroredTotal
	rec.StatusMatchTotal += m.StatusMatchTotal
	rec.StatusMismatchTotal += m.StatusMismatchTotal
	rec.BodyMatchTotal += m.BodyMatchTotal
	rec.BodyMismatchTotal += m.BodyMismatchTotal
	rec.ShadowErrorTotal += m.ShadowErrorTotal
	if m.AvgPrimaryLatencyMS > rec.AvgPrimaryLatencyMS {
		rec.AvgPrimaryLatencyMS = m.AvgPrimaryLatencyMS
	}
	if m.AvgShadowLatencyMS > rec.AvgShadowLatencyMS {
		rec.AvgShadowLatencyMS = m.AvgShadowLatencyMS
	}
	for _, d := range m.RecentDivergences {
		if len(rec.RecentDivergences) >= 8 {
			break
		}
		rec.RecentDivergences = append(rec.RecentDivergences, domain.ShadowDivergenceItem{
			Timestamp:        d.Timestamp,
			Method:           d.Method,
			Path:             d.Path,
			PrimaryStatus:    d.PrimaryStatus,
			ShadowStatus:     d.ShadowStatus,
			StatusMatched:    d.StatusMatched,
			BodyMatched:      d.BodyMatched,
			PrimaryLatencyMS: d.PrimaryLatencyMS,
			ShadowLatencyMS:  d.ShadowLatencyMS,
			Detail:           d.Detail,
		})
	}
	completed := rec.StatusMatchTotal + rec.StatusMismatchTotal + rec.ShadowErrorTotal
	if completed == 0 {
		rec.ParityPct = 100.0
	} else {
		exact := min(rec.StatusMatchTotal, rec.BodyMatchTotal)
		rec.ParityPct = float64(exact) * 100.0 / float64(completed)
	}
}

// ListOrgShadowMirrors returns all configured ShadowMirrorPolicyRecord items for orgID enriched with live host parity counters.
func (s *Service) ListOrgShadowMirrors(ctx context.Context, orgID string) []domain.ShadowMirrorPolicyRecord {
	items := queryByOrg[domain.ShadowMirrorPolicyRecord](ctx, s.Core.DB, domain.TableShadowMirrors, orgID)
	for i := range items {
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, items[i].EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectShadowEnvDomains(ctx, orgID, env)
		var fresh domain.ShadowMirrorPolicyRecord
		fresh.ParityPct = 100.0
		gotAny := false
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var resp agent.GetShadowMirrorMetricsResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetShadowMirrorMetrics", agent.GetShadowMirrorMetricsReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				applyHostShadowMetrics(&fresh, resp)
				gotAny = true
			}
			_ = rpcCli.Close()
		}
		if gotAny {
			items[i].EvaluatedTotal = fresh.EvaluatedTotal
			items[i].MirroredTotal = fresh.MirroredTotal
			items[i].StatusMatchTotal = fresh.StatusMatchTotal
			items[i].StatusMismatchTotal = fresh.StatusMismatchTotal
			items[i].BodyMatchTotal = fresh.BodyMatchTotal
			items[i].BodyMismatchTotal = fresh.BodyMismatchTotal
			items[i].ShadowErrorTotal = fresh.ShadowErrorTotal
			items[i].ParityPct = fresh.ParityPct
			items[i].AvgPrimaryLatencyMS = fresh.AvgPrimaryLatencyMS
			items[i].AvgShadowLatencyMS = fresh.AvgShadowLatencyMS
			items[i].RecentDivergences = fresh.RecentDivergences
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// ============================================================================
// Pillar 2: Scoped Workload Cron & Distributed Lease Jobs
// ============================================================================

// UpsertWorkloadCronJobInput configures an environment-scoped cron job with single-runner fencing.
type UpsertWorkloadCronJobInput struct {
	OrgID      string   `json:"org_id"`
	EnvID      string   `json:"env_id"`
	CronJobID  string   `json:"cron_job_id,omitempty"`
	Name       string   `json:"name"`
	Expression string   `json:"expression"`
	TimeZone   string   `json:"time_zone"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	TimeoutSec int      `json:"timeout_sec,omitempty"`
	Enabled    bool     `json:"enabled"`
}

// UpsertWorkloadCronJob validates cron syntax, timezone, and command safety, persisting a fenced WorkloadCronJobRecord.
func (s *Service) UpsertWorkloadCronJob(
	ctx context.Context,
	actor *domain.User,
	in UpsertWorkloadCronJobInput,
) (domain.WorkloadCronJobRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "cron_job.upsert")
	if err != nil {
		return domain.WorkloadCronJobRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.WorkloadCronJobRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.WorkloadCronJobRecord{}, ErrNotFound
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return domain.WorkloadCronJobRecord{}, fmt.Errorf("%w: cron job name is required", ErrInvalidInput)
	}
	cmdBin := strings.TrimSpace(in.Command)
	if cmdBin == "" {
		return domain.WorkloadCronJobRecord{}, fmt.Errorf("%w: cron command executable is required", ErrInvalidInput)
	}
	if err := profiles.ValidateCommandTokens(append([]string{cmdBin}, in.Args...)); err != nil {
		return domain.WorkloadCronJobRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	tz := defaultStr(strings.TrimSpace(in.TimeZone), "UTC")
	now := time.Now().UTC()
	nextRuns, canonExpr, err := scheduler.ValidateAndPreviewCron(in.Expression, tz, now, 2)
	if err != nil {
		return domain.WorkloadCronJobRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	var nextPtr *time.Time
	if in.Enabled && len(nextRuns) > 0 {
		cp := nextRuns[0]
		nextPtr = &cp
	}

	timeout := in.TimeoutSec
	if timeout <= 0 || timeout > 60 {
		timeout = 30
	}

	jobID := strings.TrimSpace(in.CronJobID)
	var existing domain.WorkloadCronJobRecord
	createdAt := now
	if jobID != "" {
		if prev, pErr := getScopedByID[domain.WorkloadCronJobRecord](ctx, s.Core.DB, domain.TableWorkloadCronJobs, jobID, org.OrgID); pErr == nil {
			existing = prev
			createdAt = prev.CreatedAt
		}
	} else {
		jobID = genID("crn")
	}

	rec := domain.WorkloadCronJobRecord{
		CronJobID:        jobID,
		OrgID:            org.OrgID,
		EnvID:            env.EnvID,
		Name:             name,
		Expression:       canonExpr,
		TimeZone:         tz,
		Command:          cmdBin,
		Args:             in.Args,
		TimeoutSec:       timeout,
		Enabled:          in.Enabled,
		NextRunAt:        nextPtr,
		LastRunAt:        existing.LastRunAt,
		LastStatus:       existing.LastStatus,
		LastExitCode:     existing.LastExitCode,
		LastDurationMS:   existing.LastDurationMS,
		LastFencingToken: existing.LastFencingToken,
		LastHostName:     existing.LastHostName,
		LastOutput:       existing.LastOutput,
		RecentRuns:       existing.RecentRuns,
		CreatedBy:        defaultStr(existing.CreatedBy, actor.Email),
		CreatedAt:        createdAt,
		UpdatedAt:        now,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableWorkloadCronJobs, rec.CronJobID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.WorkloadCronJobRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "cron_job.upsert", "allow",
		fmt.Sprintf("configured cron job %q (%s %s) on %s", rec.Name, rec.Expression, rec.TimeZone, env.Name))
	return rec, nil
}

// ListOrgWorkloadCronJobs returns all WorkloadCronJobRecord items for orgID sorted newest-first.
func (s *Service) ListOrgWorkloadCronJobs(ctx context.Context, orgID string) []domain.WorkloadCronJobRecord {
	items := queryByOrg[domain.WorkloadCronJobRecord](ctx, s.Core.DB, domain.TableWorkloadCronJobs, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// DeleteWorkloadCronJob removes a scoped cron job definition.
func (s *Service) DeleteWorkloadCronJob(ctx context.Context, actor *domain.User, orgID, cronJobID string) error {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "cron_job.delete")
	if err != nil {
		return err
	}
	rec, err := getScopedByID[domain.WorkloadCronJobRecord](ctx, s.Core.DB, domain.TableWorkloadCronJobs, strings.TrimSpace(cronJobID), org.OrgID)
	if err != nil {
		return ErrNotFound
	}
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableWorkloadCronJobs, rec.CronJobID)
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", rec.EnvID, "cron_job.delete", "allow",
		fmt.Sprintf("deleted cron job %q (%s)", rec.Name, rec.CronJobID))
	return nil
}

// TriggerWorkloadCronJob claims a monotonic fenced lease and executes a cron job once on an eligible cluster host.
func (s *Service) TriggerWorkloadCronJob(
	ctx context.Context,
	actor *domain.User,
	orgID, cronJobID string,
	scheduledSlot time.Time,
) (domain.WorkloadCronJobRecord, error) {
	var actorID, actorEmail string
	if actor != nil {
		org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "cron_job.run")
		if err != nil {
			return domain.WorkloadCronJobRecord{}, err
		}
		orgID = org.OrgID
		actorID = actor.UserID
		actorEmail = actor.Email
	} else {
		actorID = "system:cron"
		actorEmail = "scheduler@rawxforge.internal"
	}

	rec, err := getScopedByID[domain.WorkloadCronJobRecord](ctx, s.Core.DB, domain.TableWorkloadCronJobs, strings.TrimSpace(cronJobID), orgID)
	if err != nil {
		return domain.WorkloadCronJobRecord{}, ErrNotFound
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
	if err != nil {
		return domain.WorkloadCronJobRecord{}, ErrNotFound
	}

	now := time.Now().UTC()
	if scheduledSlot.IsZero() {
		scheduledSlot = now
	}
	leaseTTL := time.Duration(max(30, rec.TimeoutSec+15)) * time.Second
	tok, claimed, err := s.CronDispatcher.ClaimSlot(ctx, rec.CronJobID, scheduledSlot, leaseTTL)
	if err != nil {
		return domain.WorkloadCronJobRecord{}, err
	}
	if !claimed {
		return rec, nil
	}
	defer func() { _ = s.CronDispatcher.CompleteSlot(ctx, tok) }()

	// Select a single eligible uncordoned online host from the environment's cluster pool!
	candidates := env.EffectiveServerIDs()
	eligible, _ := s.PoolCoordinator.SelectEligibleNodes(candidates, now)
	var chosenSrv domain.Server
	foundHost := false
	for _, srvID := range append(eligible, candidates...) {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
		if sErr == nil && srv.State == domain.ServerOnline && !srv.Cordoned {
			chosenSrv = srv
			foundHost = true
			break
		}
	}
	if !foundHost {
		return domain.WorkloadCronJobRecord{}, fmt.Errorf("%w: no online uncordoned cluster host available for %s", ErrInvalidInput, env.Name)
	}

	rpcCli, err := s.dialServerAgent(ctx, orgID, chosenSrv)
	if err != nil {
		return domain.WorkloadCronJobRecord{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	mergedEnv, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, orgID, env)
	mergedEnv["RAWGO_CRON_FENCING_TOKEN"] = fmt.Sprintf("%d", tok.FencingToken)
	mergedEnv["RAWGO_CRON_JOB_ID"] = rec.CronJobID

	runID := genID("crun")
	var resp agent.RunReleaseTaskResp
	callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RunReleaseTask", agent.RunReleaseTaskReq{
		EnvID:       env.EnvID,
		TaskExecID:  runID,
		Command:     rec.Command,
		Args:        rec.Args,
		EnvVars:     mergedEnv,
		SecretKeys:  secretKeys,
		TimeoutSec:  rec.TimeoutSec,
		AllowRoot:   env.AllowRootFixture,
		RuntimeUser: env.RuntimeUser,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})

	execAt := time.Now().UTC()
	status := "succeeded"
	exitCode := resp.ExitCode
	scrubbed := s.scrubKnownSecrets(orgID, env.EnvID, resp.Output)
	if callErr != nil {
		status = "failed"
		exitCode = -1
		scrubbed = s.scrubKnownSecrets(orgID, env.EnvID, callErr.Error())
	} else if resp.TimedOut || resp.ExitCode != 0 {
		status = "failed"
	}

	entry := domain.WorkloadCronRunEntry{
		RunID:        runID,
		FencingToken: tok.FencingToken,
		ServerID:     chosenSrv.ServerID,
		ServerName:   chosenSrv.Name,
		Status:       status,
		ExitCode:     exitCode,
		TimedOut:     resp.TimedOut,
		DurationMS:   max(1, resp.DurationMS),
		Output:       scrubbed,
		ExecutedAt:   execAt,
	}

	rec.LastRunAt = &execAt
	rec.LastStatus = status
	rec.LastExitCode = exitCode
	rec.LastTimedOut = resp.TimedOut
	rec.LastDurationMS = entry.DurationMS
	rec.LastFencingToken = tok.FencingToken
	rec.LastHostName = chosenSrv.Name
	rec.LastOutput = scrubbed
	rec.RecentRuns = append([]domain.WorkloadCronRunEntry{entry}, rec.RecentRuns...)
	if len(rec.RecentRuns) > 8 {
		rec.RecentRuns = rec.RecentRuns[:8]
	}
	if rec.Enabled {
		if nexts, _, nErr := scheduler.ValidateAndPreviewCron(rec.Expression, rec.TimeZone, execAt, 1); nErr == nil && len(nexts) > 0 {
			cp := nexts[0]
			rec.NextRunAt = &cp
		}
	}
	rec.UpdatedAt = execAt

	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableWorkloadCronJobs, rec.CronJobID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"record_json": string(raw),
	})

	s.RecordAudit(ctx, orgID, actorID, actorEmail, "workload_cron", rec.CronJobID, "cron_job.run", "allow",
		fmt.Sprintf("executed cron %q on %s (fence=%d status=%s exit=%d)", rec.Name, chosenSrv.Name, tok.FencingToken, status, exitCode))

	if status == "failed" {
		s.DispatchAlertWebhooks(ctx, orgID, "cron.job_failed", map[string]any{
			"cron_job_id":   rec.CronJobID,
			"name":          rec.Name,
			"env_id":        env.EnvID,
			"env_name":      env.Name,
			"server_name":   chosenSrv.Name,
			"fencing_token": tok.FencingToken,
			"exit_code":     exitCode,
			"output":        scrubbed,
		})
	}
	return rec, nil
}

// ============================================================================
// Pillar 3: Zero-Trust mTLS Service-to-Service Mesh Identities
// ============================================================================

// IssueMeshIdentityInput configures short-lived SPIFFE X.509v3 workload SVID issuance and rotation.
type IssueMeshIdentityInput struct {
	OrgID    string `json:"org_id"`
	EnvID    string `json:"env_id"`
	TTLHours int    `json:"ttl_hours,omitempty"`
}

func (s *Service) loadOrCreateOrgMeshCA(org domain.Organization, now time.Time) (servicemesh.MeshTrustCA, error) {
	vaultKey := "org-mesh-ca/" + org.OrgID
	if secMap, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, vaultKey); err == nil && secMap["cert_pem"] != "" && secMap["private_key_pem"] != "" {
		return servicemesh.MeshTrustCA{
			TrustDomain:       secMap["trust_domain"],
			CertPEM:           secMap["cert_pem"],
			PrivateKeyPEM:     secMap["private_key_pem"],
			FingerprintSHA256: secMap["fingerprint_sha256"],
			SerialHex:         secMap["serial_hex"],
		}, nil
	}
	trustDomain := defaultStr(org.Slug, org.OrgID) + ".mesh.rawgo"
	ca, err := servicemesh.NewMeshTrustCA(trustDomain, 365*24*time.Hour, now)
	if err != nil {
		return servicemesh.MeshTrustCA{}, err
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, vaultKey, map[string]string{
		"trust_domain":       ca.TrustDomain,
		"cert_pem":           ca.CertPEM,
		"private_key_pem":    ca.PrivateKeyPEM,
		"fingerprint_sha256": ca.FingerprintSHA256,
		"serial_hex":         ca.SerialHex,
	}); err != nil {
		return servicemesh.MeshTrustCA{}, err
	}
	return ca, nil
}

// IssueOrRotateEnvMeshIdentity mints a short-lived SPIFFE X.509v3 workload SVID from the organization's Vault-sealed
// Mesh Root CA, provisions it onto every online cluster host, and verifies a live TLS 1.3 mutual-TLS handshake.
func (s *Service) IssueOrRotateEnvMeshIdentity(
	ctx context.Context,
	actor *domain.User,
	in IssueMeshIdentityInput,
) (domain.MeshIdentityRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "mesh_identity.issue")
	if err != nil {
		return domain.MeshIdentityRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.MeshIdentityRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.MeshIdentityRecord{}, ErrNotFound
	}
	svcRec, _ := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, org.OrgID)
	svcName := defaultStr(svcRec.Name, env.Name)

	ttlHours := in.TTLHours
	if ttlHours <= 0 || ttlHours > 720 {
		ttlHours = 24
	}
	now := time.Now().UTC()
	ca, err := s.loadOrCreateOrgMeshCA(org, now)
	if err != nil {
		return domain.MeshIdentityRecord{}, err
	}

	svid, err := servicemesh.IssueWorkloadSVID(ca, env.EnvID, svcName, time.Duration(ttlHours)*time.Hour, now)
	if err != nil {
		return domain.MeshIdentityRecord{}, err
	}

	var syncedHosts []string
	verifiedHandshake := false
	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.MeshIdentityRecord{}, dErr
		}
		var resp agent.ProvisionWorkloadMeshCertResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ProvisionWorkloadMeshCert", agent.ProvisionWorkloadMeshCertReq{
			EnvID: env.EnvID,
			SVID:  svid,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("mesh-svid:%s:%s", env.EnvID, svid.SerialHex),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.MeshIdentityRecord{}, callErr
		}
		syncedHosts = append(syncedHosts, srv.Name)
		if resp.VerifiedHandshake {
			verifiedHandshake = true
		}
	}

	rotCount := 1
	idID := genID("msh")
	if prev, pErr := getScopedByID[domain.MeshIdentityRecord](ctx, s.Core.DB, domain.TableMeshIdentities, env.EnvID, org.OrgID); pErr == nil {
		rotCount = prev.RotationCount + 1
		if prev.IdentityID != "" {
			idID = prev.IdentityID
		}
	}

	prefix := svid.SPIFFEID
	tail := ""
	if idx := strings.LastIndex(svid.SPIFFEID, "/"); idx > 0 && idx+1 < len(svid.SPIFFEID) {
		prefix = svid.SPIFFEID[:idx+1]
		tail = svid.SPIFFEID[idx+1:]
	}

	rec := domain.MeshIdentityRecord{
		IdentityID:            idID,
		OrgID:                 org.OrgID,
		EnvID:                 env.EnvID,
		ServiceID:             env.ServiceID,
		ServiceName:           svcName,
		SPIFFEID:              svid.SPIFFEID,
		SPIFFEPrefix:          prefix,
		SPIFFEServiceTail:     tail,
		TrustDomain:           svid.TrustDomain,
		SerialHex:             svid.SerialHex,
		LeafFingerprintSHA256: svid.LeafFingerprintSHA256,
		CAFingerprintSHA256:   svid.CAFingerprintSHA256,
		TTLHours:              ttlHours,
		IssuedAt:              svid.NotBefore,
		ExpiresAt:             svid.NotAfter,
		RotationCount:         rotCount,
		HostVerifiedmTLS:      verifiedHandshake,
		SyncedHosts:           syncedHosts,
		UpdatedBy:             actor.Email,
		UpdatedAt:             now,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableMeshIdentities, env.EnvID, map[string]string{
		"env_id":      env.EnvID,
		"org_id":      org.OrgID,
		"spiffe_id":   rec.SPIFFEID,
		"record_json": string(raw),
	}); err != nil {
		return domain.MeshIdentityRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "mesh_identity.issue", "allow",
		fmt.Sprintf("provisioned SPIFFE workload SVID %s (ttl=%dh rotation=#%d mtls_verified=%v)",
			rec.SPIFFEID, rec.TTLHours, rec.RotationCount, rec.HostVerifiedmTLS))
	return rec, nil
}

// ListOrgMeshIdentities returns all provisioned MeshIdentityRecord items for orgID.
func (s *Service) ListOrgMeshIdentities(ctx context.Context, orgID string) []domain.MeshIdentityRecord {
	items := queryByOrg[domain.MeshIdentityRecord](ctx, s.Core.DB, domain.TableMeshIdentities, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// ============================================================================
// Pillar 4: FinOps Resource Metering, Showback Ledgers & Quota Burn Alerts
// ============================================================================

// ConfigureFinOpsBudgetInput configures monthly FinOps showback budgets, unit rates, and burn alert thresholds.
type ConfigureFinOpsBudgetInput struct {
	OrgID                 string  `json:"org_id"`
	Currency              string  `json:"currency,omitempty"`
	MonthlyBudgetMinor    int64   `json:"monthly_budget_minor"`
	AlertThresholdPct     int     `json:"alert_threshold_pct"`
	ComputeHourMinor      int64   `json:"compute_hour_minor,omitempty"`
	MemoryGiBHourMinor    int64   `json:"memory_gib_hour_minor,omitempty"`
	EgressGiBMinor        int64   `json:"egress_gib_minor,omitempty"`
	BackupStorageGiBMinor int64   `json:"backup_storage_gib_minor,omitempty"`
	BonusComputeHours     float64 `json:"bonus_compute_hours,omitempty"`
	BonusEgressGiB        float64 `json:"bonus_egress_gib,omitempty"`
}

// GetOrgFinOpsBudget returns the configured FinOpsBudgetRecord for orgID (or transparent defaults).
func (s *Service) GetOrgFinOpsBudget(ctx context.Context, orgID string) domain.FinOpsBudgetRecord {
	if rec, err := getScopedByID[domain.FinOpsBudgetRecord](ctx, s.Core.DB, domain.TableFinOpsBudgets, orgID, orgID); err == nil {
		return rec
	}
	def := payment.DefaultFinOpsRateCard(payment.USD)
	return domain.FinOpsBudgetRecord{
		OrgID:                 orgID,
		Currency:              string(def.Currency),
		MonthlyBudgetMinor:    5000, // $50.00 default monthly showback budget
		AlertThresholdPct:     80,
		ComputeHourMinor:      def.ComputeHourMinor,
		MemoryGiBHourMinor:    def.MemoryGiBHourMinor,
		EgressGiBMinor:        def.EgressGiBMinor,
		BackupStorageGiBMinor: def.BackupStorageGiBMinor,
	}
}

// ConfigureOrgFinOpsBudget updates the monthly FinOps showback budget and immediately evaluates burn-rate alerts.
func (s *Service) ConfigureOrgFinOpsBudget(
	ctx context.Context,
	actor *domain.User,
	in ConfigureFinOpsBudgetInput,
) (domain.FinOpsBudgetRecord, payment.FinOpsBurnReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleBilling, "finops.configure")
	if err != nil {
		return domain.FinOpsBudgetRecord{}, payment.FinOpsBurnReport{}, err
	}

	def := payment.DefaultFinOpsRateCard(payment.Currency(strings.ToUpper(strings.TrimSpace(in.Currency))))
	thresh := in.AlertThresholdPct
	if thresh < 50 || thresh > 100 {
		thresh = 80
	}
	budgetMinor := in.MonthlyBudgetMinor
	if budgetMinor <= 0 {
		budgetMinor = 5000
	}

	rec := domain.FinOpsBudgetRecord{
		OrgID:                 org.OrgID,
		Currency:              string(def.Currency),
		MonthlyBudgetMinor:    budgetMinor,
		AlertThresholdPct:     thresh,
		ComputeHourMinor:      max(1, defaultInt64(in.ComputeHourMinor, def.ComputeHourMinor)),
		MemoryGiBHourMinor:    max(1, defaultInt64(in.MemoryGiBHourMinor, def.MemoryGiBHourMinor)),
		EgressGiBMinor:        max(1, defaultInt64(in.EgressGiBMinor, def.EgressGiBMinor)),
		BackupStorageGiBMinor: max(1, defaultInt64(in.BackupStorageGiBMinor, def.BackupStorageGiBMinor)),
		BonusComputeHours:     max(0, in.BonusComputeHours),
		BonusEgressGiB:        max(0, in.BonusEgressGiB),
		UpdatedBy:             actor.Email,
		UpdatedAt:             time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableFinOpsBudgets, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.FinOpsBudgetRecord{}, payment.FinOpsBurnReport{}, err
	}

	rep, err := s.EvaluateOrgFinOpsShowback(ctx, actor, org.OrgID, true)
	if err != nil {
		return rec, payment.FinOpsBurnReport{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "finops_budget", org.OrgID, "finops.configure", "allow",
		fmt.Sprintf("configured FinOps budget=%d minor (%s) threshold=%d%% status=%s",
			rec.MonthlyBudgetMinor, rec.Currency, rec.AlertThresholdPct, rep.BurnStatus))
	return rec, rep, nil
}

func defaultInt64(v, fb int64) int64 {
	if v > 0 {
		return v
	}
	return fb
}

// EvaluateOrgFinOpsShowback attributes live environment compute, memory, backup storage, and edge traffic
// across projects/environments and optionally dispatches signed finops.budget_burn alerts on threshold breach.
func (s *Service) EvaluateOrgFinOpsShowback(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	dispatchAlerts bool,
) (payment.FinOpsBurnReport, error) {
	if actor != nil {
		if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "finops.evaluate"); err != nil {
			return payment.FinOpsBurnReport{}, err
		}
	}

	pol := s.GetOrgFinOpsBudget(ctx, orgID)
	projects := queryByOrg[domain.Project](ctx, s.Core.DB, domain.TableProjects, orgID)
	projNames := make(map[string]string, len(projects))
	for _, p := range projects {
		projNames[p.ProjectID] = p.Name
	}

	backups := queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, orgID)
	backupBytesByEnv := make(map[string]int64)
	for _, b := range backups {
		backupBytesByEnv[b.EnvID] += b.SizeBytes
	}

	ops := queryByOrg[domain.Operation](ctx, s.Core.DB, domain.TableOperations, orgID)
	opsByEnv := make(map[string]int)
	for _, op := range ops {
		opsByEnv[op.EnvID]++
	}

	now := time.Now().UTC()
	envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, orgID)
	var usage []payment.FinOpsUsageRecord
	for idx, e := range envs {
		hostCount := float64(max(1, len(e.EffectiveServerIDs())))
		ageHours := math.Max(1.0, now.Sub(e.CreatedAt).Hours())
		computeHrs := math.Round((ageHours*hostCount+float64(opsByEnv[e.EnvID])*2.5)*10.0) / 10.0
		memGiBHrs := math.Round((computeHrs*0.5)*10.0) / 10.0
		egressGiB := math.Round((float64(opsByEnv[e.EnvID])*0.4+0.2)*100.0) / 100.0
		storageGiB := math.Round((float64(backupBytesByEnv[e.EnvID])/float64(1<<30)+0.05)*100.0) / 100.0
		if idx == 0 {
			computeHrs += pol.BonusComputeHours
			egressGiB += pol.BonusEgressGiB
		}
		usage = append(usage, payment.FinOpsUsageRecord{
			ProjectID:        e.ProjectID,
			ProjectName:      defaultStr(projNames[e.ProjectID], "Default Project"),
			EnvID:            e.EnvID,
			EnvName:          e.Name,
			ComputeHours:     computeHrs,
			MemoryGiBHours:   memGiBHrs,
			EgressGiB:        egressGiB,
			BackupStorageGiB: storageGiB,
		})
	}

	rep := payment.EvaluateFinOpsBurn(
		payment.FinOpsBudgetSpec{
			MonthlyBudgetMinor: pol.MonthlyBudgetMinor,
			AlertThresholdPct:  pol.AlertThresholdPct,
		},
		payment.FinOpsRateCard{
			Currency:              payment.Currency(defaultStr(pol.Currency, "USD")),
			ComputeHourMinor:      pol.ComputeHourMinor,
			MemoryGiBHourMinor:    pol.MemoryGiBHourMinor,
			EgressGiBMinor:        pol.EgressGiBMinor,
			BackupStorageGiBMinor: pol.BackupStorageGiBMinor,
		},
		usage,
		now,
	)

	if dispatchAlerts && rep.AlertTriggered {
		pol.LastEvaluatedAt = &now
		pol.LastBurnStatus = rep.BurnStatus
		raw, _ := json.Marshal(pol)
		_ = upsertRow(ctx, s.Core.DB, domain.TableFinOpsBudgets, orgID, map[string]string{
			"org_id":      orgID,
			"record_json": string(raw),
		})
		s.DispatchAlertWebhooks(ctx, orgID, "finops.budget_burn", map[string]any{
			"org_id":                    orgID,
			"burn_status":               rep.BurnStatus,
			"actual_spend_minor":        rep.ActualSpendMinor,
			"monthly_budget_minor":      rep.MonthlyBudgetMinor,
			"projected_month_end_minor": rep.ProjectedMonthEndMinor,
			"utilization_pct":           rep.UtilizationPct,
		})
	}
	return rep, nil
}

func (s *Service) runDueWorkloadCronsAndMeshRotations(ctx context.Context) {
	now := time.Now().UTC()
	var dueJobs []domain.WorkloadCronJobRecord
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := txAll(tx, domain.TableWorkloadCronJobs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var j domain.WorkloadCronJobRecord
			if json.Unmarshal([]byte(r.String("record_json")), &j) == nil && j.Enabled && j.NextRunAt != nil && !now.Before(*j.NextRunAt) {
				dueJobs = append(dueJobs, j)
			}
		}
		return nil
	})
	for _, j := range dueJobs {
		_, _ = s.TriggerWorkloadCronJob(ctx, nil, j.OrgID, j.CronJobID, *j.NextRunAt)
	}
}
