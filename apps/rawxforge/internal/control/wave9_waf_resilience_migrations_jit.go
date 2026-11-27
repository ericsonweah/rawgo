package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Edge OWASP-Core WAF & Threat Forensics
// ============================================================================

// ConfigureEdgeWAFInput configures per-environment OWASP-core WAF inspection and exclusions.
type ConfigureEdgeWAFInput struct {
	OrgID                  string   `json:"org_id"`
	EnvID                  string   `json:"env_id"`
	Enabled                bool     `json:"enabled"`
	Mode                   string   `json:"mode"` // "monitor" or "enforce"
	ParanoiaScoreThreshold int      `json:"paranoia_score_threshold"`
	BlockCloudMetadataSSRF bool     `json:"block_cloud_metadata_ssrf"`
	ExcludedCategories     []string `json:"excluded_categories,omitempty"`
	AllowlistIPs           []string `json:"allowlist_ips,omitempty"`
	BypassPathPrefixes     []string `json:"bypass_path_prefixes,omitempty"`
}

// ConfigureEnvEdgeWAF installs or updates an OWASP-core WAF policy on customer hosts via ConfigureEdgeWAF RPC.
func (s *Service) ConfigureEnvEdgeWAF(
	ctx context.Context,
	actor *domain.User,
	in ConfigureEdgeWAFInput,
) (domain.EdgeWAFPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "edge_waf.configure")
	if err != nil {
		return domain.EdgeWAFPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.EdgeWAFPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.EdgeWAFPolicyRecord{}, ErrNotFound
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "monitor" && mode != "enforce" {
		mode = "enforce"
	}
	threshold := in.ParanoiaScoreThreshold
	if threshold <= 0 {
		threshold = 40
	}

	var excl []string
	for _, c := range in.ExcludedCategories {
		u := strings.ToUpper(strings.TrimSpace(c))
		if u != "" {
			excl = append(excl, u)
		}
	}
	var allowIPs []string
	for _, ip := range in.AllowlistIPs {
		if trimmed := strings.TrimSpace(ip); trimmed != "" {
			allowIPs = append(allowIPs, trimmed)
		}
	}
	var bypassPrefixes []string
	for _, p := range in.BypassPathPrefixes {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			bypassPrefixes = append(bypassPrefixes, trimmed)
		}
	}

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	var agg domain.EdgeWAFPolicyRecord
	opKey := genID("wafop")

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.EdgeWAFPolicyRecord{}, dErr
		}
		var resp agent.ConfigureEdgeWAFResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureEdgeWAF", agent.ConfigureEdgeWAFReq{
			EnvID:                  env.EnvID,
			Domains:                domains,
			Enabled:                in.Enabled,
			Mode:                   mode,
			ParanoiaScoreThreshold: threshold,
			BlockCloudMetadataSSRF: in.BlockCloudMetadataSSRF,
			ExcludedCategories:     excl,
			AllowlistIPs:           allowIPs,
			BypassPathPrefixes:     bypassPrefixes,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("waf:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.EdgeWAFPolicyRecord{}, callErr
		}
		mergeHostWAFMetrics(&agg, agent.GetEdgeWAFMetricsResp{EnvID: env.EnvID, Metrics: resp.Metrics})
	}

	rec := domain.EdgeWAFPolicyRecord{
		PolicyID:               "wafpol_" + env.EnvID,
		OrgID:                  org.OrgID,
		EnvID:                  env.EnvID,
		Enabled:                in.Enabled,
		Mode:                   mode,
		ParanoiaScoreThreshold: threshold,
		BlockCloudMetadataSSRF: in.BlockCloudMetadataSSRF,
		ExcludedCategories:     excl,
		AllowlistIPs:           allowIPs,
		BypassPathPrefixes:     bypassPrefixes,
		InspectedRequests:      agg.InspectedRequests,
		AllowedRequests:        agg.AllowedRequests,
		BlockedRequests:        agg.BlockedRequests,
		MonitoredHits:          agg.MonitoredHits,
		SQLiHits:               agg.SQLiHits,
		XSSHits:                agg.XSSHits,
		SSRFHits:               agg.SSRFHits,
		TraversalHits:          agg.TraversalHits,
		RecentEvents:           agg.RecentEvents,
		UpdatedBy:              actor.Email,
		UpdatedAt:              time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableEdgeWAFPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.EdgeWAFPolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "edge_waf.configure", "allow",
		fmt.Sprintf("configured Edge WAF enabled=%t mode=%s threshold=%d", rec.Enabled, rec.Mode, rec.ParanoiaScoreThreshold))
	return rec, nil
}

func mergeHostWAFMetrics(rec *domain.EdgeWAFPolicyRecord, resp agent.GetEdgeWAFMetricsResp) {
	m := resp.Metrics
	rec.InspectedRequests += m.InspectedRequests
	rec.AllowedRequests += m.AllowedRequests
	rec.BlockedRequests += m.BlockedRequests
	rec.MonitoredHits += m.MonitoredHits
	rec.SQLiHits += m.SQLiHits
	rec.XSSHits += m.XSSHits
	rec.SSRFHits += m.SSRFHits
	rec.TraversalHits += m.TraversalHits
	for _, ev := range m.RecentEvents {
		if len(rec.RecentEvents) >= 12 {
			break
		}
		rec.RecentEvents = append(rec.RecentEvents, domain.WAFForensicItem{
			EventID:           ev.EventID,
			Host:              ev.Host,
			ClientIP:          ev.ClientIP,
			Method:            ev.Method,
			Path:              ev.Path,
			Action:            ev.Action,
			Score:             ev.Score,
			MatchedCategories: ev.MatchedCategories,
			MatchedSummary:    ev.MatchedSummary,
			RecordedAt:        ev.RecordedAt,
		})
	}
}

// ListOrgEdgeWAFPolicies returns WAF policies for orgID enriched with live host counters & threat forensics,
// dispatching signed waf.threat_spike incident webhooks when new blocked attacks are observed.
func (s *Service) ListOrgEdgeWAFPolicies(ctx context.Context, orgID string) []domain.EdgeWAFPolicyRecord {
	items := queryByOrg[domain.EdgeWAFPolicyRecord](ctx, s.Core.DB, domain.TableEdgeWAFPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	for i := range items {
		rec := &items[i]
		prevBlocked := rec.BlockedRequests
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectShadowEnvDomains(ctx, orgID, env)
		var live domain.EdgeWAFPolicyRecord
		polledAny := false
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var mResp agent.GetEdgeWAFMetricsResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetEdgeWAFMetrics", agent.GetEdgeWAFMetricsReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &mResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr == nil {
				polledAny = true
				mergeHostWAFMetrics(&live, mResp)
			}
		}
		if polledAny {
			rec.InspectedRequests = live.InspectedRequests
			rec.AllowedRequests = live.AllowedRequests
			rec.BlockedRequests = live.BlockedRequests
			rec.MonitoredHits = live.MonitoredHits
			rec.SQLiHits = live.SQLiHits
			rec.XSSHits = live.XSSHits
			rec.SSRFHits = live.SSRFHits
			rec.TraversalHits = live.TraversalHits
			rec.RecentEvents = live.RecentEvents
			if rec.BlockedRequests > prevBlocked {
				raw, _ := json.Marshal(*rec)
				_ = upsertRow(ctx, s.Core.DB, domain.TableEdgeWAFPolicies, rec.EnvID, map[string]string{
					"env_id":      rec.EnvID,
					"org_id":      rec.OrgID,
					"record_json": string(raw),
				})
				s.DispatchAlertWebhooks(ctx, orgID, "waf.threat_spike", map[string]any{
					"env_id":           env.EnvID,
					"env_name":         env.Name,
					"mode":             rec.Mode,
					"blocked_requests": rec.BlockedRequests,
					"sqli_hits":        rec.SQLiHits,
					"xss_hits":         rec.XSSHits,
					"ssrf_hits":        rec.SSRFHits,
				})
			}
		}
	}
	return items
}

// ============================================================================
// Pillar 2: Adaptive Circuit Breakers, Outlier Ejection & Bulkhead Shedding
// ============================================================================

// ConfigureResiliencePolicyInput configures edge bulkhead concurrency, circuit breaking, and outlier ejection.
type ConfigureResiliencePolicyInput struct {
	OrgID                 string `json:"org_id"`
	EnvID                 string `json:"env_id"`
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

// ConfigureEnvResiliencePolicy installs or updates bulkhead and circuit-breaker guards on customer hosts.
func (s *Service) ConfigureEnvResiliencePolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureResiliencePolicyInput,
) (domain.ResiliencePolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "resilience.configure")
	if err != nil {
		return domain.ResiliencePolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ResiliencePolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.ResiliencePolicyRecord{}, ErrNotFound
	}

	maxInFlight := in.MaxInFlight
	if maxInFlight <= 0 {
		maxInFlight = 64
	}
	consecFail := in.ConsecutiveFailures
	if consecFail <= 0 {
		consecFail = 5
	}
	openCooldown := in.OpenCooldownMS
	if openCooldown <= 0 {
		openCooldown = 10000
	}
	halfOpenProbes := in.HalfOpenMaxProbes
	if halfOpenProbes <= 0 {
		halfOpenProbes = 2
	}
	outlier5xx := in.OutlierConsecutive5xx
	if outlier5xx <= 0 {
		outlier5xx = 3
	}
	outlierEject := in.OutlierEjectMS
	if outlierEject <= 0 {
		outlierEject = 15000
	}
	retryAfter := in.RetryAfterSeconds
	if retryAfter <= 0 {
		retryAfter = 5
	}

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	var agg domain.ResiliencePolicyRecord
	agg.BreakerState = "closed"
	opKey := genID("resop")

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.ResiliencePolicyRecord{}, dErr
		}
		var resp agent.ConfigureResiliencePolicyResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureResiliencePolicy", agent.ConfigureResiliencePolicyReq{
			EnvID:                 env.EnvID,
			Domains:               domains,
			Enabled:               in.Enabled,
			MaxInFlight:           maxInFlight,
			MaxWaiters:            max(0, in.MaxWaiters),
			MaxQueueWaitMS:        max(0, in.MaxQueueWaitMS),
			ConsecutiveFailures:   consecFail,
			OpenCooldownMS:        openCooldown,
			HalfOpenMaxProbes:     halfOpenProbes,
			OutlierConsecutive5xx: outlier5xx,
			OutlierEjectMS:        outlierEject,
			RetryAfterSeconds:     retryAfter,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("res:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.ResiliencePolicyRecord{}, callErr
		}
		mergeHostResilienceMetrics(&agg, agent.GetResilienceMetricsResp{EnvID: env.EnvID, Metrics: resp.Metrics})
	}

	rec := domain.ResiliencePolicyRecord{
		PolicyID:               "respol_" + env.EnvID,
		OrgID:                  org.OrgID,
		EnvID:                  env.EnvID,
		Enabled:                in.Enabled,
		MaxInFlight:            maxInFlight,
		MaxWaiters:             max(0, in.MaxWaiters),
		MaxQueueWaitMS:         max(0, in.MaxQueueWaitMS),
		ConsecutiveFailures:    consecFail,
		OpenCooldownMS:         openCooldown,
		HalfOpenMaxProbes:      halfOpenProbes,
		OutlierConsecutive5xx:  outlier5xx,
		OutlierEjectMS:         outlierEject,
		RetryAfterSeconds:      retryAfter,
		BreakerState:           defaultStr(agg.BreakerState, "closed"),
		CurrentInFlight:        agg.CurrentInFlight,
		TotalAdmitted:          agg.TotalAdmitted,
		BulkheadRejected:       agg.BulkheadRejected,
		CircuitRejected:        agg.CircuitRejected,
		Upstream5xxCount:       agg.Upstream5xxCount,
		BreakerTrips:           agg.BreakerTrips,
		OutlierEjections:       agg.OutlierEjections,
		ActiveEjectedUpstreams: agg.ActiveEjectedUpstreams,
		UpdatedBy:              actor.Email,
		UpdatedAt:              time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableResiliencePolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.ResiliencePolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "resilience.configure", "allow",
		fmt.Sprintf("configured resilience bulkhead=%d consecutive_failures=%d cooldown_ms=%d", rec.MaxInFlight, rec.ConsecutiveFailures, rec.OpenCooldownMS))
	return rec, nil
}

func mergeHostResilienceMetrics(rec *domain.ResiliencePolicyRecord, resp agent.GetResilienceMetricsResp) {
	m := resp.Metrics
	if rec.BreakerState == "" {
		rec.BreakerState = defaultStr(m.BreakerState, "closed")
	}
	if m.BreakerState == "open" {
		rec.BreakerState = "open"
	} else if m.BreakerState == "half_open" && rec.BreakerState != "open" {
		rec.BreakerState = "half_open"
	}
	rec.CurrentInFlight += m.CurrentInFlight
	rec.TotalAdmitted += m.TotalAdmitted
	rec.BulkheadRejected += m.BulkheadRejected
	rec.CircuitRejected += m.CircuitRejected
	rec.Upstream5xxCount += m.Upstream5xxCount
	rec.BreakerTrips += m.BreakerTrips
	rec.OutlierEjections += m.OutlierEjections
	for _, ej := range m.ActiveEjectedUpstreams {
		exists := false
		for _, cur := range rec.ActiveEjectedUpstreams {
			if cur == ej {
				exists = true
				break
			}
		}
		if !exists {
			rec.ActiveEjectedUpstreams = append(rec.ActiveEjectedUpstreams, ej)
		}
	}
}

// ListOrgResiliencePolicies returns resilience policies enriched with live host circuit-breaker & bulkhead telemetry.
func (s *Service) ListOrgResiliencePolicies(ctx context.Context, orgID string) []domain.ResiliencePolicyRecord {
	items := queryByOrg[domain.ResiliencePolicyRecord](ctx, s.Core.DB, domain.TableResiliencePolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	for i := range items {
		rec := &items[i]
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectShadowEnvDomains(ctx, orgID, env)
		var live domain.ResiliencePolicyRecord
		polledAny := false
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var mResp agent.GetResilienceMetricsResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetResilienceMetrics", agent.GetResilienceMetricsReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &mResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr == nil {
				polledAny = true
				mergeHostResilienceMetrics(&live, mResp)
			}
		}
		if polledAny {
			rec.BreakerState = defaultStr(live.BreakerState, "closed")
			rec.CurrentInFlight = live.CurrentInFlight
			rec.TotalAdmitted = live.TotalAdmitted
			rec.BulkheadRejected = live.BulkheadRejected
			rec.CircuitRejected = live.CircuitRejected
			rec.Upstream5xxCount = live.Upstream5xxCount
			rec.BreakerTrips = live.BreakerTrips
			rec.OutlierEjections = live.OutlierEjections
			rec.ActiveEjectedUpstreams = live.ActiveEjectedUpstreams
		}
	}
	return items
}

// ============================================================================
// Pillar 3: Fenced Pre-Cutover Schema Migration Gate & Checksum Drift Guard
// ============================================================================

// RegisterSchemaMigrationInput registers or updates a versioned SQL migration and optionally runs it on a fenced host.
type RegisterSchemaMigrationInput struct {
	OrgID            string   `json:"org_id"`
	EnvID            string   `json:"env_id"`
	Version          string   `json:"version"`
	Name             string   `json:"name"`
	UpSQL            string   `json:"up_sql"`
	DownSQL          string   `json:"down_sql,omitempty"`
	AllowDestructive bool     `json:"allow_destructive"`
	Command          string   `json:"command,omitempty"`
	Args             []string `json:"args,omitempty"`
	ExecuteNow       bool     `json:"execute_now"`
}

// RegisterOrRunSchemaMigration validates a SQL migration against applied history (SHA-256 checksum drift +
// zero-downtime expand/contract DDL hazards) via primitives/sql and optionally executes it on a single fenced host.
func (s *Service) RegisterOrRunSchemaMigration(
	ctx context.Context,
	actor *domain.User,
	in RegisterSchemaMigrationInput,
) (domain.SchemaMigrationLedgerRecord, rawsql.MigrationGateReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "schema_migration.register")
	if err != nil {
		return domain.SchemaMigrationLedgerRecord{}, rawsql.MigrationGateReport{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.SchemaMigrationLedgerRecord{}, rawsql.MigrationGateReport{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.SchemaMigrationLedgerRecord{}, rawsql.MigrationGateReport{}, ErrNotFound
	}

	version := strings.TrimSpace(in.Version)
	name := strings.TrimSpace(in.Name)
	upSQL := strings.TrimSpace(in.UpSQL)
	if version == "" || upSQL == "" {
		return domain.SchemaMigrationLedgerRecord{}, rawsql.MigrationGateReport{}, fmt.Errorf("%w: migration version and up_sql are required", ErrInvalidInput)
	}
	if name == "" {
		name = "migration_" + version
	}
	cmd := strings.TrimSpace(in.Command)
	if cmd != "" {
		if err := profiles.ValidateCommandTokens(append([]string{cmd}, in.Args...)); err != nil {
			return domain.SchemaMigrationLedgerRecord{}, rawsql.MigrationGateReport{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
	}

	existing := s.ListEnvSchemaMigrations(ctx, org.OrgID, env.EnvID)
	var specs []rawsql.SchemaMigrationSpec
	var applied []rawsql.AppliedMigrationRecord
	var existingID string
	var existingApplied *domain.SchemaMigrationLedgerRecord

	for i := range existing {
		m := existing[i]
		if m.State == "applied" {
			applied = append(applied, rawsql.AppliedMigrationRecord{
				Version:  m.Version,
				Name:     m.Name,
				Checksum: m.ChecksumSHA256,
			})
		}
		if m.Version == version {
			existingID = m.MigrationID
			if m.State == "applied" {
				cp := m
				existingApplied = &cp
			}
			continue
		}
		specs = append(specs, rawsql.SchemaMigrationSpec{
			Version:          m.Version,
			Name:             m.Name,
			UpSQL:            m.UpSQL,
			DownSQL:          m.DownSQL,
			AllowDestructive: m.AllowDestructive,
		})
	}
	specs = append(specs, rawsql.SchemaMigrationSpec{
		Version:          version,
		Name:             name,
		UpSQL:            upSQL,
		DownSQL:          strings.TrimSpace(in.DownSQL),
		AllowDestructive: in.AllowDestructive,
	})

	gate := rawsql.EvaluatePreCutoverMigrationGate(specs, applied)
	checksum := gate.ComputedChecksums[version]
	var hazardNotes []string
	for _, hz := range gate.Hazards {
		if hz.Version == version {
			hazardNotes = append(hazardNotes, fmt.Sprintf("%s: %s", hz.Code, hz.Detail))
		}
	}

	if existingID == "" {
		existingID = genID("smig")
	}
	now := time.Now().UTC()
	state := "verified_pending"
	if len(gate.ChecksumDrifts) > 0 {
		state = "checksum_drift"
	} else if !gate.Ready {
		state = "blocked_hazard"
	} else if existingApplied != nil {
		state = "applied"
	}

	rec := domain.SchemaMigrationLedgerRecord{
		MigrationID:      existingID,
		OrgID:            org.OrgID,
		EnvID:            env.EnvID,
		Version:          version,
		Name:             name,
		UpSQL:            upSQL,
		DownSQL:          strings.TrimSpace(in.DownSQL),
		ChecksumSHA256:   checksum,
		AllowDestructive: in.AllowDestructive,
		Command:          cmd,
		Args:             in.Args,
		State:            state,
		HazardsSummary:   hazardNotes,
		CreatedBy:        actor.Email,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if existingApplied != nil && state == "applied" {
		rec.AppliedAt = existingApplied.AppliedAt
		rec.FencingToken = existingApplied.FencingToken
		rec.ExecutedHost = existingApplied.ExecutedHost
		rec.LastOutput = existingApplied.LastOutput
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableSchemaMigrations, rec.MigrationID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"version":     rec.Version,
		"record_json": string(raw),
	}); err != nil {
		return domain.SchemaMigrationLedgerRecord{}, gate, err
	}

	if !gate.Ready {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "schema_migration", rec.MigrationID, "schema_migration.gate_blocked", "deny", gate.Summary)
		return rec, gate, fmt.Errorf("%w: %s", ErrInvalidInput, gate.Summary)
	}

	if in.ExecuteNow && rec.State != "applied" {
		executed, execErr := s.ExecuteSchemaMigration(ctx, actor, org.OrgID, rec.MigrationID)
		return executed, gate, execErr
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "schema_migration", rec.MigrationID, "schema_migration.register", "allow",
		fmt.Sprintf("registered schema migration %s (%s) checksum=%s", rec.Version, rec.Name, rec.ChecksumSHA256[:12]))
	return rec, gate, nil
}

// ExecuteSchemaMigration claims a monotonic lease via CronDispatcher and executes a verified schema migration on a single online uncordoned host.
func (s *Service) ExecuteSchemaMigration(ctx context.Context, actor *domain.User, orgID, migrationID string) (domain.SchemaMigrationLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "schema_migration.execute")
	if err != nil {
		return domain.SchemaMigrationLedgerRecord{}, err
	}
	rec, err := getScopedByID[domain.SchemaMigrationLedgerRecord](ctx, s.Core.DB, domain.TableSchemaMigrations, strings.TrimSpace(migrationID), org.OrgID)
	if err != nil {
		return domain.SchemaMigrationLedgerRecord{}, ErrNotFound
	}
	if rec.State == "blocked_hazard" || rec.State == "checksum_drift" {
		return rec, fmt.Errorf("%w: cannot execute migration %s in state %s", ErrInvalidInput, rec.Version, rec.State)
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, org.OrgID)
	if err != nil {
		return domain.SchemaMigrationLedgerRecord{}, ErrNotFound
	}

	now := time.Now().UTC()
	tok, claimed, err := s.CronDispatcher.ClaimSlot(ctx, "mig:"+rec.MigrationID, now.Truncate(time.Second), 60*time.Second)
	if err != nil {
		return domain.SchemaMigrationLedgerRecord{}, err
	}
	if !claimed {
		return rec, fmt.Errorf("%w: migration %s is already running under an active fenced lease", ErrInvalidInput, rec.Version)
	}
	defer func() { _ = s.CronDispatcher.CompleteSlot(ctx, tok) }()

	candidates := env.EffectiveServerIDs()
	eligible, _ := s.PoolCoordinator.SelectEligibleNodes(candidates, now)
	var chosenSrv domain.Server
	found := false
	for _, srvID := range append(eligible, candidates...) {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr == nil && srv.State == domain.ServerOnline && !srv.Cordoned {
			chosenSrv = srv
			found = true
			break
		}
	}
	if !found {
		return rec, fmt.Errorf("%w: no online uncordoned cluster host available for migration %s", ErrInvalidInput, rec.Version)
	}

	execCmd := strings.TrimSpace(rec.Command)
	if execCmd == "" {
		execCmd = "/usr/bin/env"
	}
	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, chosenSrv)
	if err != nil {
		return rec, err
	}
	defer func() { _ = rpcCli.Close() }()

	mergedEnv, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)
	mergedEnv["RAWGO_MIGRATION_VERSION"] = rec.Version
	mergedEnv["RAWGO_MIGRATION_NAME"] = rec.Name
	mergedEnv["RAWGO_MIGRATION_CHECKSUM"] = rec.ChecksumSHA256
	mergedEnv["RAWGO_MIGRATION_UP_SQL"] = rec.UpSQL
	mergedEnv["RAWGO_MIGRATION_FENCING_TOKEN"] = fmt.Sprintf("%d", tok.FencingToken)

	var resp agent.RunReleaseTaskResp
	callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RunReleaseTask", agent.RunReleaseTaskReq{
		EnvID:      env.EnvID,
		TaskExecID: genID("mrun"),
		Command:    execCmd,
		Args:       rec.Args,
		EnvVars:    mergedEnv,
		SecretKeys: secretKeys,
		TimeoutSec: 45,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})

	doneAt := time.Now().UTC()
	scrubbed := s.scrubKnownSecrets(org.OrgID, env.EnvID, resp.Output)
	rec.FencingToken = tok.FencingToken
	rec.ExecutedHost = chosenSrv.Name
	rec.LastExitCode = resp.ExitCode
	rec.LastDurationMS = max(1, resp.DurationMS)
	rec.LastOutput = scrubbed
	rec.UpdatedAt = doneAt

	if callErr != nil || resp.TimedOut || resp.ExitCode != 0 {
		rec.State = "failed"
		if callErr != nil {
			rec.LastExitCode = -1
			rec.LastOutput = callErr.Error()
		}
		raw, _ := json.Marshal(rec)
		_ = upsertRow(ctx, s.Core.DB, domain.TableSchemaMigrations, rec.MigrationID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"version":     rec.Version,
			"record_json": string(raw),
		})
		return rec, fmt.Errorf("%w: schema migration %s failed on %s (exit=%d)", ErrInvalidInput, rec.Version, chosenSrv.Name, rec.LastExitCode)
	}

	rec.State = "applied"
	rec.AppliedAt = &doneAt
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableSchemaMigrations, rec.MigrationID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"version":     rec.Version,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "schema_migration", rec.MigrationID, "schema_migration.execute", "allow",
		fmt.Sprintf("applied migration %s (%s) on %s fence=%d", rec.Version, rec.Name, chosenSrv.Name, tok.FencingToken))
	return rec, nil
}

// ListOrgSchemaMigrations lists all versioned schema migrations across an organization ordered by version descending.
func (s *Service) ListOrgSchemaMigrations(ctx context.Context, orgID string) []domain.SchemaMigrationLedgerRecord {
	items := queryByOrg[domain.SchemaMigrationLedgerRecord](ctx, s.Core.DB, domain.TableSchemaMigrations, orgID)
	sort.Slice(items, func(i, j int) bool {
		if items[i].EnvID != items[j].EnvID {
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		}
		return items[i].Version > items[j].Version
	})
	return items
}

// ListEnvSchemaMigrations lists schema migrations scoped to a single environment ordered ascending by version.
func (s *Service) ListEnvSchemaMigrations(ctx context.Context, orgID, envID string) []domain.SchemaMigrationLedgerRecord {
	all := queryByOrg[domain.SchemaMigrationLedgerRecord](ctx, s.Core.DB, domain.TableSchemaMigrations, orgID)
	var out []domain.SchemaMigrationLedgerRecord
	for _, m := range all {
		if m.EnvID == envID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out
}

func (s *Service) enforcePreCutoverMigrationGate(ctx context.Context, actor *domain.User, org domain.Organization, env domain.Environment) error {
	migs := s.ListEnvSchemaMigrations(ctx, org.OrgID, env.EnvID)
	if len(migs) == 0 {
		return nil
	}
	var specs []rawsql.SchemaMigrationSpec
	var applied []rawsql.AppliedMigrationRecord
	var unapplied []string
	for _, m := range migs {
		specs = append(specs, rawsql.SchemaMigrationSpec{
			Version:          m.Version,
			Name:             m.Name,
			UpSQL:            m.UpSQL,
			DownSQL:          m.DownSQL,
			AllowDestructive: m.AllowDestructive,
		})
		if m.State == "applied" {
			applied = append(applied, rawsql.AppliedMigrationRecord{
				Version:  m.Version,
				Name:     m.Name,
				Checksum: m.ChecksumSHA256,
			})
		} else {
			unapplied = append(unapplied, fmt.Sprintf("%s (%s)", m.Version, m.State))
		}
	}
	rep := rawsql.EvaluatePreCutoverMigrationGate(specs, applied)
	if !rep.Ready {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "deploy.migration_gate", "deny", rep.Summary)
		return fmt.Errorf("%w: pre-cutover schema migration gate blocked rollout: %s", ErrInvalidInput, rep.Summary)
	}
	if len(unapplied) > 0 {
		msg := fmt.Sprintf("pre-cutover schema migration gate requires pending migration(s) to be applied before traffic cutover: %s", strings.Join(unapplied, ", "))
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "deploy.migration_gate", "deny", msg)
		return fmt.Errorf("%w: %s", ErrInvalidInput, msg)
	}
	return nil
}

// ============================================================================
// Pillar 4: Just-In-Time (JIT) Ephemeral Privilege Elevation & Break-Glass
// ============================================================================

// RequestJITGrantInput requests a time-boxed privilege elevation or break-glass lease within an organization.
type RequestJITGrantInput struct {
	OrgID         string `json:"org_id"`
	EnvironmentID string `json:"environment_id,omitempty"`
	ElevatedRole  string `json:"elevated_role"` // "operator" or "admin"
	TicketRef     string `json:"ticket_ref"`
	Justification string `json:"justification"`
	TTLMinutes    int    `json:"ttl_minutes"`
	BreakGlass    bool   `json:"break_glass"`
}

func (s *Service) loadOrCreateOrgJITSigningSecret(orgID string) ([]byte, error) {
	vaultKey := "org-jit-hmac/" + orgID
	if secMap, err := s.Vault.GetTenantSecret(orgID, orgID, vaultKey); err == nil && secMap["secret_hex"] != "" {
		if raw, dErr := hex.DecodeString(secMap["secret_hex"]); dErr == nil && len(raw) >= 32 {
			return raw, nil
		}
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	hexStr := hex.EncodeToString(key[:])
	if err := s.Vault.PutTenantSecret(orgID, orgID, vaultKey, map[string]string{
		"secret_hex": hexStr,
	}); err != nil {
		return nil, err
	}
	s.registerRedactionValue(orgID, hexStr)
	return key[:], nil
}

// RequestJITAccessGrant creates a peer-reviewed JIT privilege elevation request (or mints an audited emergency
// break-glass lease when actor holds at least RoleOperator and BreakGlass is enabled).
func (s *Service) RequestJITAccessGrant(
	ctx context.Context,
	actor *domain.User,
	in RequestJITGrantInput,
) (domain.JITAccessGrantRecord, error) {
	// Any existing org member (including viewer) may request peer-approved JIT elevation!
	org, mem, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleViewer, "jit_access.request")
	if err != nil {
		return domain.JITAccessGrantRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.JITAccessGrantRecord{}, err
	}
	if in.BreakGlass && RoleRank(mem.Role) < RoleRank(domain.RoleOperator) {
		return domain.JITAccessGrantRecord{}, fmt.Errorf("%w: emergency self-issued break-glass requires at least operator membership; viewers must request peer approval", ErrInsufficientRole)
	}

	ttlMin := in.TTLMinutes
	if ttlMin <= 0 {
		ttlMin = 30
	}
	if ttlMin < 5 || ttlMin > 240 {
		return domain.JITAccessGrantRecord{}, fmt.Errorf("%w: JIT lease TTL must be between 5 and 240 minutes", ErrInvalidInput)
	}

	secret, err := s.loadOrCreateOrgJITSigningSecret(org.OrgID)
	if err != nil {
		return domain.JITAccessGrantRecord{}, err
	}

	now := time.Now().UTC()
	lease, err := iam.NewJITGrant(iam.JITGrantSpec{
		GrantID:             genID("jit"),
		OrgID:               org.OrgID,
		EnvironmentID:       defaultStr(strings.TrimSpace(in.EnvironmentID), "*"),
		SubjectUserID:       actor.UserID,
		SubjectEmail:        actor.Email,
		ElevatedRole:        strings.ToLower(strings.TrimSpace(in.ElevatedRole)),
		TicketRef:           strings.TrimSpace(in.TicketRef),
		Justification:       strings.TrimSpace(in.Justification),
		TTL:                 time.Duration(ttlMin) * time.Minute,
		BreakGlass:          in.BreakGlass,
		RequirePeerApproval: true,
	}, secret, now)
	if err != nil {
		return domain.JITAccessGrantRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rec := domain.JITAccessGrantRecord{
		GrantID:       lease.GrantID,
		OrgID:         org.OrgID,
		EnvironmentID: lease.EnvironmentID,
		SubjectUserID: actor.UserID,
		SubjectEmail:  actor.Email,
		ElevatedRole:  lease.ElevatedRole,
		TicketRef:     lease.TicketRef,
		Justification: lease.Justification,
		TTLMinutes:    ttlMin,
		Status:        lease.Status,
		BreakGlass:    lease.BreakGlass,
		RequestedAt:   now,
	}
	if lease.Status == "active" {
		iat := lease.IssuedAt
		exp := lease.ExpiresAt
		rec.ApproverUserID = actor.UserID
		rec.ApproverEmail = actor.Email
		rec.IssuedAt = &iat
		rec.ExpiresAt = &exp
		rec.SignedToken = lease.Token
		rec.TokenSHA256 = lease.TokenSHA256
		rec.RemainingMinutes = ttlMin
		s.registerRedactionValue(org.OrgID, lease.Token)
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableJITGrants, rec.GrantID, map[string]string{
		"org_id":          rec.OrgID,
		"subject_user_id": rec.SubjectUserID,
		"status":          rec.Status,
		"record_json":     string(raw),
	}); err != nil {
		return domain.JITAccessGrantRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "jit_grant", rec.GrantID, "jit_access.request", "allow",
		fmt.Sprintf("requested JIT role=%s ttl=%dm ticket=%s status=%s break_glass=%t", rec.ElevatedRole, rec.TTLMinutes, rec.TicketRef, rec.Status, rec.BreakGlass))

	if rec.Status == "active" {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "iam.jit_granted", map[string]any{
			"grant_id":      rec.GrantID,
			"subject_email": rec.SubjectEmail,
			"elevated_role": rec.ElevatedRole,
			"ttl_minutes":   rec.TTLMinutes,
			"break_glass":   rec.BreakGlass,
			"ticket_ref":    rec.TicketRef,
		})
	}
	return rec, nil
}

// ApproveJITAccessGrant approves a pending JIT privilege request as a non-initiator Admin/Owner and mints its HMAC-SHA256 lease.
func (s *Service) ApproveJITAccessGrant(ctx context.Context, approver *domain.User, orgID, grantID string) (domain.JITAccessGrantRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, approver, orgID, domain.RoleAdmin, "jit_access.approve")
	if err != nil {
		return domain.JITAccessGrantRecord{}, err
	}
	rec, err := getScopedByID[domain.JITAccessGrantRecord](ctx, s.Core.DB, domain.TableJITGrants, strings.TrimSpace(grantID), org.OrgID)
	if err != nil {
		return domain.JITAccessGrantRecord{}, ErrNotFound
	}
	if rec.Status != "pending_approval" {
		return domain.JITAccessGrantRecord{}, fmt.Errorf("%w: JIT grant %s is in status %s", ErrInvalidInput, rec.GrantID, rec.Status)
	}

	secret, err := s.loadOrCreateOrgJITSigningSecret(org.OrgID)
	if err != nil {
		return domain.JITAccessGrantRecord{}, err
	}
	now := time.Now().UTC()
	minted, err := iam.ApproveAndMintJITLease(iam.JITSignedLease{
		GrantID:       rec.GrantID,
		OrgID:         rec.OrgID,
		EnvironmentID: rec.EnvironmentID,
		SubjectUserID: rec.SubjectUserID,
		SubjectEmail:  rec.SubjectEmail,
		ElevatedRole:  rec.ElevatedRole,
		TicketRef:     rec.TicketRef,
		Justification: rec.Justification,
		TTLSeconds:    rec.TTLMinutes * 60,
		Status:        rec.Status,
		BreakGlass:    rec.BreakGlass,
		RequestedAt:   rec.RequestedAt,
	}, approver.UserID, secret, now)
	if err != nil {
		return domain.JITAccessGrantRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	iat := minted.IssuedAt
	exp := minted.ExpiresAt
	rec.Status = "active"
	rec.ApproverUserID = approver.UserID
	rec.ApproverEmail = approver.Email
	rec.IssuedAt = &iat
	rec.ExpiresAt = &exp
	rec.SignedToken = minted.Token
	rec.TokenSHA256 = minted.TokenSHA256
	rec.RemainingMinutes = rec.TTLMinutes
	s.registerRedactionValue(org.OrgID, minted.Token)

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableJITGrants, rec.GrantID, map[string]string{
		"org_id":          rec.OrgID,
		"subject_user_id": rec.SubjectUserID,
		"status":          rec.Status,
		"record_json":     string(raw),
	}); err != nil {
		return domain.JITAccessGrantRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, approver.UserID, approver.Email, "jit_grant", rec.GrantID, "jit_access.approve", "allow",
		fmt.Sprintf("approved JIT role=%s for %s (expires %s)", rec.ElevatedRole, rec.SubjectEmail, exp.Format(time.RFC3339)))

	s.DispatchAlertWebhooks(ctx, org.OrgID, "iam.jit_granted", map[string]any{
		"grant_id":       rec.GrantID,
		"subject_email":  rec.SubjectEmail,
		"approver_email": approver.Email,
		"elevated_role":  rec.ElevatedRole,
		"ttl_minutes":    rec.TTLMinutes,
		"ticket_ref":     rec.TicketRef,
	})
	return rec, nil
}

// RevokeJITAccessGrant immediately revokes an active or pending JIT privilege grant, terminating elevated access at once.
func (s *Service) RevokeJITAccessGrant(ctx context.Context, actor *domain.User, orgID, grantID string) (domain.JITAccessGrantRecord, error) {
	org, mem, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "jit_access.revoke")
	if err != nil {
		return domain.JITAccessGrantRecord{}, err
	}
	rec, err := getScopedByID[domain.JITAccessGrantRecord](ctx, s.Core.DB, domain.TableJITGrants, strings.TrimSpace(grantID), org.OrgID)
	if err != nil {
		return domain.JITAccessGrantRecord{}, ErrNotFound
	}
	if actor.UserID != rec.SubjectUserID && RoleRank(mem.Role) < RoleRank(domain.RoleAdmin) {
		return domain.JITAccessGrantRecord{}, ErrInsufficientRole
	}

	now := time.Now().UTC()
	rec.Status = "revoked"
	rec.RevokedByEmail = actor.Email
	rec.RevokedAt = &now
	rec.RemainingMinutes = 0
	rec.SignedToken = ""

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableJITGrants, rec.GrantID, map[string]string{
		"org_id":          rec.OrgID,
		"subject_user_id": rec.SubjectUserID,
		"status":          rec.Status,
		"record_json":     string(raw),
	}); err != nil {
		return domain.JITAccessGrantRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "jit_grant", rec.GrantID, "jit_access.revoke", "allow",
		fmt.Sprintf("revoked JIT grant %s for %s", rec.GrantID, rec.SubjectEmail))

	s.DispatchAlertWebhooks(ctx, org.OrgID, "iam.jit_revoked", map[string]any{
		"grant_id":         rec.GrantID,
		"subject_email":    rec.SubjectEmail,
		"revoked_by_email": actor.Email,
		"elevated_role":    rec.ElevatedRole,
	})
	return rec, nil
}

// ListOrgJITGrants lists JIT privilege requests and active/revoked/expired leases for an organization,
// automatically transitioning expired active leases and masking raw tokens.
func (s *Service) ListOrgJITGrants(ctx context.Context, orgID string) []domain.JITAccessGrantRecord {
	items := queryByOrg[domain.JITAccessGrantRecord](ctx, s.Core.DB, domain.TableJITGrants, orgID)
	now := time.Now().UTC()
	for i := range items {
		rec := &items[i]
		if rec.Status == "active" && rec.ExpiresAt != nil {
			if !now.Before(*rec.ExpiresAt) {
				rec.Status = "expired"
				rec.RemainingMinutes = 0
				rec.SignedToken = ""
				raw, _ := json.Marshal(*rec)
				_ = upsertRow(ctx, s.Core.DB, domain.TableJITGrants, rec.GrantID, map[string]string{
					"org_id":          rec.OrgID,
					"subject_user_id": rec.SubjectUserID,
					"status":          rec.Status,
					"record_json":     string(raw),
				})
			} else {
				rec.RemainingMinutes = max(1, int(math.Ceil(rec.ExpiresAt.Sub(now).Minutes())))
			}
		}
		// Never leak raw HMAC capability token in general list views.
		rec.SignedToken = ""
	}
	sort.Slice(items, func(i, j int) bool { return items[i].RequestedAt.After(items[j].RequestedAt) })
	return items
}

// resolveActiveJITRole returns the highest cryptographically verified active JIT role held by userID in orgID.
func (s *Service) resolveActiveJITRole(ctx context.Context, orgID, userID string, now time.Time) (string, string) {
	var candidates []domain.JITAccessGrantRecord
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := tx.FindByIndex(domain.TableJITGrants, "subject_user_id", userID)
		if err != nil {
			return nil
		}
		for _, r := range recs {
			if r.String("org_id") != orgID || r.String("status") != "active" {
				continue
			}
			var g domain.JITAccessGrantRecord
			if json.Unmarshal([]byte(r.String("record_json")), &g) == nil {
				candidates = append(candidates, g)
			}
		}
		return nil
	})
	if len(candidates) == 0 {
		return "", ""
	}
	secret, err := s.loadOrCreateOrgJITSigningSecret(orgID)
	if err != nil {
		return "", ""
	}
	bestRole := ""
	bestGrantID := ""
	for _, g := range candidates {
		if g.SignedToken == "" {
			continue
		}
		verified, vErr := iam.VerifyJITCapabilityToken(g.SignedToken, secret, nil, now)
		if vErr != nil || verified.OrgID != orgID || verified.SubjectUserID != userID {
			continue
		}
		if RoleRank(verified.ElevatedRole) > RoleRank(bestRole) {
			bestRole = verified.ElevatedRole
			bestGrantID = verified.GrantID
		}
	}
	return bestRole, bestGrantID
}
