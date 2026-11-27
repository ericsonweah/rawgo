package control

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// ============================================================================
// Pillar 1: W3C Distributed Trace Spans & Critical-Path Waterfall Inspector
// ============================================================================

// ConfigureTracePolicyInput configures W3C traceparent propagation and slow/5xx tail sampling per Environment.
type ConfigureTracePolicyInput struct {
	OrgID              string  `json:"org_id"`
	EnvID              string  `json:"env_id"`
	Enabled            bool    `json:"enabled"`
	SampleRatePct      int     `json:"sample_rate_pct"`
	AlwaysSampleErrors bool    `json:"always_sample_errors"`
	SlowThresholdMS    float64 `json:"slow_threshold_ms"`
}

// ConfigureEnvTracePolicy installs or updates W3C trace sampling on customer hosts via ConfigureTracePolicy RPC.
func (s *Service) ConfigureEnvTracePolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureTracePolicyInput,
) (domain.TracePolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "trace_policy.configure")
	if err != nil {
		return domain.TracePolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.TracePolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.TracePolicyRecord{}, ErrNotFound
	}

	rate := in.SampleRatePct
	if rate <= 0 {
		rate = 25
	} else if rate > 100 {
		rate = 100
	}
	slowMS := in.SlowThresholdMS
	if slowMS <= 0 {
		slowMS = 120.0
	}

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	var agg domain.TracePolicyRecord
	opKey := genID("trop")

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.TracePolicyRecord{}, dErr
		}
		var resp agent.ConfigureTracePolicyResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureTracePolicy", agent.ConfigureTracePolicyReq{
			EnvID:              env.EnvID,
			Domains:            domains,
			Enabled:            in.Enabled,
			SampleRatePct:      rate,
			AlwaysSampleErrors: in.AlwaysSampleErrors,
			SlowThresholdMS:    slowMS,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("trace:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.TracePolicyRecord{}, callErr
		}
		mergeHostTraceMetrics(&agg, agent.GetTraceMetricsResp{EnvID: env.EnvID, Metrics: resp.Metrics})
	}

	rec := domain.TracePolicyRecord{
		PolicyID:           "trpol_" + env.EnvID,
		OrgID:              org.OrgID,
		EnvID:              env.EnvID,
		Enabled:            in.Enabled,
		SampleRatePct:      rate,
		AlwaysSampleErrors: in.AlwaysSampleErrors,
		SlowThresholdMS:    slowMS,
		TotalRequests:      agg.TotalRequests,
		SampledTraces:      agg.SampledTraces,
		SlowTraces:         agg.SlowTraces,
		ErrorTraces:        agg.ErrorTraces,
		RecentTraces:       agg.RecentTraces,
		UpdatedBy:          actor.Email,
		UpdatedAt:          time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableTracePolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.TracePolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "trace_policy.configure", "allow",
		fmt.Sprintf("configured W3C tracing enabled=%t sample=%d%% slow_ms=%.0f", rec.Enabled, rec.SampleRatePct, rec.SlowThresholdMS))
	return rec, nil
}

func mergeHostTraceMetrics(rec *domain.TracePolicyRecord, resp agent.GetTraceMetricsResp) {
	m := resp.Metrics
	rec.TotalRequests += m.TotalRequests
	rec.SampledTraces += m.SampledTraces
	rec.SlowTraces += m.SlowTraces
	rec.ErrorTraces += m.ErrorTraces
	for _, tr := range m.RecentTraces {
		if len(rec.RecentTraces) >= 16 {
			break
		}
		stages := make([]domain.TraceWaterfallStageItem, 0, len(tr.Stages))
		for _, st := range tr.Stages {
			stages = append(stages, domain.TraceWaterfallStageItem{
				Stage:      st.Stage,
				SpanID:     st.SpanID,
				OffsetMS:   st.OffsetMS,
				DurationMS: st.DurationMS,
				OffsetPct:  st.OffsetPct,
				WidthPct:   st.WidthPct,
				Status:     st.Status,
			})
		}
		rec.RecentTraces = append(rec.RecentTraces, domain.TraceWaterfallItem{
			TraceID:         tr.TraceID,
			RootSpanID:      tr.RootSpanID,
			Host:            tr.Host,
			Method:          tr.Method,
			Path:            tr.Path,
			StatusCode:      tr.StatusCode,
			TotalDurationMS: tr.TotalDurationMS,
			TailReason:      tr.TailReason,
			Stages:          stages,
			RecordedAt:      tr.RecordedAt,
		})
	}
}

// ListOrgTracePolicies returns W3C trace policies enriched with live host critical-path waterfalls.
func (s *Service) ListOrgTracePolicies(ctx context.Context, orgID string) []domain.TracePolicyRecord {
	items := queryByOrg[domain.TracePolicyRecord](ctx, s.Core.DB, domain.TableTracePolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	for i := range items {
		rec := &items[i]
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectShadowEnvDomains(ctx, orgID, env)
		var live domain.TracePolicyRecord
		polled := false
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var mResp agent.GetTraceMetricsResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetTraceMetrics", agent.GetTraceMetricsReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &mResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr == nil {
				polled = true
				mergeHostTraceMetrics(&live, mResp)
			}
		}
		if polled {
			rec.TotalRequests = live.TotalRequests
			rec.SampledTraces = live.SampledTraces
			rec.SlowTraces = live.SlowTraces
			rec.ErrorTraces = live.ErrorTraces
			rec.RecentTraces = live.RecentTraces
		}
	}
	return items
}

// ============================================================================
// Pillar 2: Fuel-Metered WebAssembly (.wasm) Edge Header & Routing Plugins
// ============================================================================

// DeployEdgeWasmPluginInput configures a fuel-metered WebAssembly HTTP edge plugin for an Environment.
type DeployEdgeWasmPluginInput struct {
	OrgID            string            `json:"org_id"`
	EnvID            string            `json:"env_id"`
	Enabled          bool              `json:"enabled"`
	PluginName       string            `json:"plugin_name"`
	Preset           string            `json:"preset,omitempty"`
	WasmBase64       string            `json:"wasm_base64,omitempty"`
	MaxFuel          uint64            `json:"max_fuel"`
	MaxMemoryPages   uint32            `json:"max_memory_pages"`
	FailOpen         bool              `json:"fail_open"`
	GateHeaderName   string            `json:"gate_header_name,omitempty"`
	GateHeaderValue  string            `json:"gate_header_value,omitempty"`
	ResponseHeaders  map[string]string `json:"response_headers,omitempty"`
	RedirectLocation string            `json:"redirect_location,omitempty"`
}

// DeployEnvWasmPlugin validates `.wasm` bytecode (or builds a deterministic preset module via primitives/wasm)
// and deploys it onto customer hosts via DeployEdgeWasmPlugin RPC.
func (s *Service) DeployEnvWasmPlugin(
	ctx context.Context,
	actor *domain.User,
	in DeployEdgeWasmPluginInput,
) (domain.WasmEdgePluginRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "wasm_plugin.deploy")
	if err != nil {
		return domain.WasmEdgePluginRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.WasmEdgePluginRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.WasmEdgePluginRecord{}, ErrNotFound
	}

	name := defaultStr(strings.TrimSpace(in.PluginName), "edge-wasm-"+env.Slug)
	preset := defaultStr(strings.TrimSpace(in.Preset), "header_stamp")
	var wasmBytes []byte
	if b64 := strings.TrimSpace(in.WasmBase64); b64 != "" {
		decoded, dErr := base64.StdEncoding.DecodeString(b64)
		if dErr != nil {
			return domain.WasmEdgePluginRecord{}, fmt.Errorf("%w: invalid wasm_base64: %v", ErrInvalidInput, dErr)
		}
		wasmBytes = decoded
	} else if in.Enabled {
		built, bErr := wasm.BuildPresetEdgeWasmModule(preset)
		if bErr != nil {
			return domain.WasmEdgePluginRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		wasmBytes = built
	}
	if in.Enabled {
		if _, mErr := wasm.ParseModule(wasmBytes); mErr != nil {
			return domain.WasmEdgePluginRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
	}

	maxFuel := in.MaxFuel
	if maxFuel == 0 {
		maxFuel = 50_000
	}
	memPages := in.MaxMemoryPages
	if memPages == 0 {
		memPages = 4
	}
	sum := sha256.Sum256(wasmBytes)
	modSHA := hex.EncodeToString(sum[:])

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	var agg domain.WasmEdgePluginRecord
	opKey := genID("wasmop")

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.WasmEdgePluginRecord{}, dErr
		}
		var resp agent.DeployEdgeWasmPluginResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "DeployEdgeWasmPlugin", agent.DeployEdgeWasmPluginReq{
			EnvID:            env.EnvID,
			Domains:          domains,
			Enabled:          in.Enabled,
			PluginName:       name,
			Preset:           preset,
			WasmBytes:        wasmBytes,
			MaxFuel:          maxFuel,
			MaxMemoryPages:   memPages,
			FailOpen:         in.FailOpen,
			GateHeaderName:   strings.TrimSpace(in.GateHeaderName),
			GateHeaderValue:  strings.TrimSpace(in.GateHeaderValue),
			ResponseHeaders:  in.ResponseHeaders,
			RedirectLocation: strings.TrimSpace(in.RedirectLocation),
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("wasm:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.WasmEdgePluginRecord{}, callErr
		}
		if resp.Metrics.ModuleSHA256 != "" {
			modSHA = resp.Metrics.ModuleSHA256
		}
		agg.Invocations += resp.Metrics.Invocations
		agg.AllowedCount += resp.Metrics.AllowedCount
		agg.DeniedCount += resp.Metrics.DeniedCount
		agg.RedirectedCount += resp.Metrics.RedirectedCount
		agg.FuelExhaustions += resp.Metrics.FuelExhaustions
	}

	rec := domain.WasmEdgePluginRecord{
		PluginID:         "wasm_" + env.EnvID,
		OrgID:            org.OrgID,
		EnvID:            env.EnvID,
		Enabled:          in.Enabled,
		PluginName:       name,
		Preset:           preset,
		WasmBase64:       base64.StdEncoding.EncodeToString(wasmBytes),
		ModuleSHA256:     modSHA,
		SizeBytes:        len(wasmBytes),
		MaxFuel:          maxFuel,
		MaxMemoryPages:   memPages,
		FailOpen:         in.FailOpen,
		GateHeaderName:   strings.TrimSpace(in.GateHeaderName),
		GateHeaderValue:  strings.TrimSpace(in.GateHeaderValue),
		ResponseHeaders:  in.ResponseHeaders,
		RedirectLocation: strings.TrimSpace(in.RedirectLocation),
		Invocations:      agg.Invocations,
		AllowedCount:     agg.AllowedCount,
		DeniedCount:      agg.DeniedCount,
		RedirectedCount:  agg.RedirectedCount,
		FuelExhaustions:  agg.FuelExhaustions,
		UpdatedBy:        actor.Email,
		UpdatedAt:        time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableWasmPlugins, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.WasmEdgePluginRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "wasm_plugin.deploy", "allow",
		fmt.Sprintf("deployed Wasm plugin %s (sha256=%s max_fuel=%d)", rec.PluginName, shortSHA(rec.ModuleSHA256), rec.MaxFuel))
	return rec, nil
}

// ListOrgWasmPlugins lists deployed Wasm edge plugins enriched with live host fuel & invocation counters.
func (s *Service) ListOrgWasmPlugins(ctx context.Context, orgID string) []domain.WasmEdgePluginRecord {
	items := queryByOrg[domain.WasmEdgePluginRecord](ctx, s.Core.DB, domain.TableWasmPlugins, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	for i := range items {
		rec := &items[i]
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectShadowEnvDomains(ctx, orgID, env)
		var inv, allow, deny, redir, traps int64
		var lastFuel uint64
		var lastDur int64
		polled := false
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var mResp agent.GetEdgeWasmMetricsResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetEdgeWasmMetrics", agent.GetEdgeWasmMetricsReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &mResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr == nil {
				polled = true
				inv += mResp.Metrics.Invocations
				allow += mResp.Metrics.AllowedCount
				deny += mResp.Metrics.DeniedCount
				redir += mResp.Metrics.RedirectedCount
				traps += mResp.Metrics.FuelExhaustions
				if mResp.Metrics.LastFuelUsed > lastFuel {
					lastFuel = mResp.Metrics.LastFuelUsed
					lastDur = mResp.Metrics.LastDurationMicros
				}
			}
		}
		if polled {
			rec.Invocations = inv
			rec.AllowedCount = allow
			rec.DeniedCount = deny
			rec.RedirectedCount = redir
			rec.FuelExhaustions = traps
			rec.LastFuelUsed = lastFuel
			rec.LastDurationMicros = lastDur
		}
	}
	return items
}

// ============================================================================
// Pillar 3: Continuous Desired-State Drift Reconciliation & Self-Healing
// ============================================================================

// RunOrgDriftReconciliation inspects live HostAgent state across every environment in orgID, evaluates
// desired-vs-observed drift via primitives/reconcile, and optionally executes self-healing convergence.
func (s *Service) RunOrgDriftReconciliation(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	selfHeal bool,
) (domain.DriftReconcileRunRecord, error) {
	minRole := domain.RoleViewer
	if selfHeal {
		minRole = domain.RoleOperator
	}
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, minRole, "reconcile.drift")
	if err != nil {
		return domain.DriftReconcileRunRecord{}, err
	}
	if selfHeal {
		if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
			return domain.DriftReconcileRunRecord{}, err
		}
	}

	envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID)
	wafByEnv := make(map[string]domain.EdgeWAFPolicyRecord)
	for _, w := range queryByOrg[domain.EdgeWAFPolicyRecord](ctx, s.Core.DB, domain.TableEdgeWAFPolicies, org.OrgID) {
		if w.Enabled {
			wafByEnv[w.EnvID] = w
		}
	}
	resByEnv := make(map[string]domain.ResiliencePolicyRecord)
	for _, rp := range queryByOrg[domain.ResiliencePolicyRecord](ctx, s.Core.DB, domain.TableResiliencePolicies, org.OrgID) {
		if rp.Enabled {
			resByEnv[rp.EnvID] = rp
		}
	}
	wasmByEnv := make(map[string]domain.WasmEdgePluginRecord)
	for _, wp := range queryByOrg[domain.WasmEdgePluginRecord](ctx, s.Core.DB, domain.TableWasmPlugins, org.OrgID) {
		if wp.Enabled {
			wasmByEnv[wp.EnvID] = wp
		}
	}

	var specs []reconcile.ResourceSpec
	for _, env := range envs {
		domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
			if dErr != nil {
				continue
			}
			var obs agent.InspectEnvDesiredStateResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "InspectEnvDesiredState", agent.InspectEnvDesiredStateReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &obs, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr != nil {
				continue
			}

			if env.ActiveReleaseID != "" {
				specs = append(specs, reconcile.ResourceSpec{
					Kind:            "release",
					ResourceID:      env.EnvID + "@" + srv.ServerID,
					EnvID:           env.EnvID,
					DesiredHash:     env.ActiveReleaseID,
					DesiredSummary:  fmt.Sprintf("%s active release %s", env.Name, env.ActiveReleaseID),
					ObservedHash:    obs.ActiveReleaseID,
					ObservedSummary: defaultStr(obs.ActiveReleaseID, "none"),
					Healthy:         obs.ProcessHealthy,
				})
			}
			if wp, ok := wafByEnv[env.EnvID]; ok {
				want := fmt.Sprintf("%s:%d:%t", wp.Mode, wp.ParanoiaScoreThreshold, wp.BlockCloudMetadataSSRF)
				specs = append(specs, reconcile.ResourceSpec{
					Kind:            "waf_policy",
					ResourceID:      wp.PolicyID + "@" + srv.ServerID,
					EnvID:           env.EnvID,
					DesiredHash:     want,
					DesiredSummary:  want,
					ObservedHash:    obs.WAFDigest,
					ObservedSummary: defaultStr(obs.WAFDigest, "disabled/missing"),
					Healthy:         obs.WAFDigest == want,
				})
			}
			if rp, ok := resByEnv[env.EnvID]; ok {
				want := fmt.Sprintf("bh:%d:cb:%d:cd:%d", rp.MaxInFlight, rp.ConsecutiveFailures, rp.OpenCooldownMS)
				specs = append(specs, reconcile.ResourceSpec{
					Kind:            "resilience_policy",
					ResourceID:      rp.PolicyID + "@" + srv.ServerID,
					EnvID:           env.EnvID,
					DesiredHash:     want,
					DesiredSummary:  want,
					ObservedHash:    obs.ResilienceDigest,
					ObservedSummary: defaultStr(obs.ResilienceDigest, "disabled/missing"),
					Healthy:         obs.ResilienceDigest == want,
				})
			}
			if wpl, ok := wasmByEnv[env.EnvID]; ok {
				specs = append(specs, reconcile.ResourceSpec{
					Kind:            "wasm_plugin",
					ResourceID:      wpl.PluginID + "@" + srv.ServerID,
					EnvID:           env.EnvID,
					DesiredHash:     wpl.ModuleSHA256,
					DesiredSummary:  shortSHA(wpl.ModuleSHA256),
					ObservedHash:    obs.WasmModuleSHA256,
					ObservedSummary: defaultStr(shortSHA(obs.WasmModuleSHA256), "missing"),
					Healthy:         strings.EqualFold(obs.WasmModuleSHA256, wpl.ModuleSHA256),
				})
			}
		}
	}

	now := time.Now().UTC()
	eval := reconcile.EvaluateDesiredStateDrift(specs, now)
	mode := "dry_run"
	status := eval.Status
	var healedCnt, failedCnt int
	var errMsgs []string

	if selfHeal && len(eval.Findings) > 0 {
		mode = "self_heal"
		healedCnt, failedCnt, errMsgs = reconcile.ExecuteSelfHealPlan(ctx, eval.Findings, func(hctx context.Context, f reconcile.DriftFinding) error {
			switch f.Kind {
			case "waf_policy":
				wp, ok := wafByEnv[f.EnvID]
				if !ok {
					return nil
				}
				_, err := s.ConfigureEnvEdgeWAF(hctx, actor, ConfigureEdgeWAFInput{
					OrgID:                  org.OrgID,
					EnvID:                  f.EnvID,
					Enabled:                true,
					Mode:                   wp.Mode,
					ParanoiaScoreThreshold: wp.ParanoiaScoreThreshold,
					BlockCloudMetadataSSRF: wp.BlockCloudMetadataSSRF,
					ExcludedCategories:     wp.ExcludedCategories,
					AllowlistIPs:           wp.AllowlistIPs,
					BypassPathPrefixes:     wp.BypassPathPrefixes,
				})
				return err
			case "resilience_policy":
				rp, ok := resByEnv[f.EnvID]
				if !ok {
					return nil
				}
				_, err := s.ConfigureEnvResiliencePolicy(hctx, actor, ConfigureResiliencePolicyInput{
					OrgID:                 org.OrgID,
					EnvID:                 f.EnvID,
					Enabled:               true,
					MaxInFlight:           rp.MaxInFlight,
					MaxWaiters:            rp.MaxWaiters,
					MaxQueueWaitMS:        rp.MaxQueueWaitMS,
					ConsecutiveFailures:   rp.ConsecutiveFailures,
					OpenCooldownMS:        rp.OpenCooldownMS,
					HalfOpenMaxProbes:     rp.HalfOpenMaxProbes,
					OutlierConsecutive5xx: rp.OutlierConsecutive5xx,
					OutlierEjectMS:        rp.OutlierEjectMS,
					RetryAfterSeconds:     rp.RetryAfterSeconds,
				})
				return err
			case "wasm_plugin":
				wpl, ok := wasmByEnv[f.EnvID]
				if !ok {
					return nil
				}
				_, err := s.DeployEnvWasmPlugin(hctx, actor, DeployEdgeWasmPluginInput{
					OrgID:            org.OrgID,
					EnvID:            f.EnvID,
					Enabled:          true,
					PluginName:       wpl.PluginName,
					Preset:           wpl.Preset,
					WasmBase64:       wpl.WasmBase64,
					MaxFuel:          wpl.MaxFuel,
					MaxMemoryPages:   wpl.MaxMemoryPages,
					FailOpen:         wpl.FailOpen,
					GateHeaderName:   wpl.GateHeaderName,
					GateHeaderValue:  wpl.GateHeaderValue,
					ResponseHeaders:  wpl.ResponseHeaders,
					RedirectLocation: wpl.RedirectLocation,
				})
				return err
			case "release":
				_, err := s.RestartEnvironment(hctx, actor, org.OrgID, f.EnvID)
				return err
			default:
				return nil
			}
		})
		if failedCnt == 0 {
			status = "healed"
		} else {
			status = "partial_failure"
		}
	}

	findings := make([]domain.DriftFindingItem, 0, len(eval.Findings))
	for _, f := range eval.Findings {
		findings = append(findings, domain.DriftFindingItem{
			DriftID:         f.DriftID,
			Kind:            f.Kind,
			ResourceID:      f.ResourceID,
			EnvID:           f.EnvID,
			Severity:        f.Severity,
			DriftType:       f.DriftType,
			DesiredSummary:  f.DesiredSummary,
			ObservedSummary: f.ObservedSummary,
			HealAction:      f.HealAction,
		})
	}

	rec := domain.DriftReconcileRunRecord{
		RunID:            genID("drf"),
		OrgID:            org.OrgID,
		Mode:             mode,
		Status:           status,
		CheckedResources: eval.CheckedResources,
		InSyncCount:      eval.InSyncCount,
		DriftedCount:     eval.DriftedCount,
		HealedCount:      healedCnt,
		FailedCount:      failedCnt,
		Findings:         findings,
		ErrorMessages:    errMsgs,
		TriggeredBy:      actor.Email,
		ExecutedAt:       now,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableDriftReconciliations, rec.RunID, map[string]string{
		"org_id":      rec.OrgID,
		"status":      rec.Status,
		"record_json": string(raw),
	}); err != nil {
		return domain.DriftReconcileRunRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "reconcile", rec.RunID, "reconcile."+mode, "allow",
		fmt.Sprintf("checked=%d drifted=%d healed=%d status=%s", rec.CheckedResources, rec.DriftedCount, rec.HealedCount, rec.Status))

	if healedCnt > 0 {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "reconcile.drift_healed", map[string]any{
			"run_id":        rec.RunID,
			"drifted_count": rec.DriftedCount,
			"healed_count":  rec.HealedCount,
			"status":        rec.Status,
		})
	}
	return rec, nil
}

// ListOrgDriftRuns returns recent desired-state reconciliation runs ordered newest-first.
func (s *Service) ListOrgDriftRuns(ctx context.Context, orgID string) []domain.DriftReconcileRunRecord {
	items := queryByOrg[domain.DriftReconcileRunRecord](ctx, s.Core.DB, domain.TableDriftReconciliations, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ExecutedAt.After(items[j].ExecutedAt) })
	if len(items) > 12 {
		items = items[:12]
	}
	return items
}

// ============================================================================
// Pillar 4: Hybrid Post-Quantum (NIST FIPS 204 ML-DSA + Ed25519) Attestations
// ============================================================================

func (s *Service) loadOrCreateOrgHybridPQCKey(org domain.Organization, rotate bool, now time.Time) (pqc.HybridPQCSigningKey, error) {
	vaultKey := "org-pqc-hybrid-key/" + org.OrgID
	if !rotate {
		if secMap, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, vaultKey); err == nil && secMap["mldsa_seed_hex"] != "" && secMap["ed25519_seed_hex"] != "" {
			return pqc.HybridPQCSigningKey{
				KeyID:                secMap["key_id"],
				Level:                pqc.MLDSALevel(defaultStr(secMap["level"], string(pqc.MLDSA65))),
				Ed25519SeedHex:       secMap["ed25519_seed_hex"],
				Ed25519PubHex:        secMap["ed25519_pub_hex"],
				MLDSASeedHex:         secMap["mldsa_seed_hex"],
				MLDSAPubBase64:       secMap["mldsa_pub_base64"],
				KeyFingerprintSHA256: secMap["key_fingerprint_sha256"],
			}, nil
		}
	}
	key, err := pqc.GenerateHybridPQCSigningKey("pqc-"+org.OrgID, pqc.MLDSA65, now)
	if err != nil {
		return pqc.HybridPQCSigningKey{}, err
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, vaultKey, map[string]string{
		"key_id":                 key.KeyID,
		"level":                  string(key.Level),
		"ed25519_seed_hex":       key.Ed25519SeedHex,
		"ed25519_pub_hex":        key.Ed25519PubHex,
		"mldsa_seed_hex":         key.MLDSASeedHex,
		"mldsa_pub_base64":       key.MLDSAPubBase64,
		"key_fingerprint_sha256": key.KeyFingerprintSHA256,
	}); err != nil {
		return pqc.HybridPQCSigningKey{}, err
	}
	s.registerRedactionValue(org.OrgID, key.Ed25519SeedHex)
	s.registerRedactionValue(org.OrgID, key.MLDSASeedHex)
	return key, nil
}

// AttestReleaseHybridPQC dual-signs a deployed/staged release's immutable artifact digest using the org's
// Vault-sealed Ed25519 + NIST FIPS 204 ML-DSA-65 keypair and verifies the hybrid attestation on every online host.
func (s *Service) AttestReleaseHybridPQC(
	ctx context.Context,
	actor *domain.User,
	orgID, releaseID string,
	rotateKey bool,
) (domain.PQCAttestationRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "pqc.attest_release")
	if err != nil {
		return domain.PQCAttestationRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.PQCAttestationRecord{}, err
	}
	rel, err := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, strings.TrimSpace(releaseID), org.OrgID)
	if err != nil {
		return domain.PQCAttestationRecord{}, ErrNotFound
	}
	art, err := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, rel.ArtifactID, org.OrgID)
	if err != nil {
		return domain.PQCAttestationRecord{}, ErrNotFound
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rel.EnvID, org.OrgID)
	if err != nil {
		return domain.PQCAttestationRecord{}, ErrNotFound
	}

	now := time.Now().UTC()
	key, err := s.loadOrCreateOrgHybridPQCKey(org, rotateKey, now)
	if err != nil {
		return domain.PQCAttestationRecord{}, err
	}

	subject := fmt.Sprintf("release:%s:env:%s", rel.ReleaseID, rel.EnvID)
	att, err := pqc.SignHybridPQCArtifact(key, subject, art.ArchiveSHA256, now)
	if err != nil {
		return domain.PQCAttestationRecord{}, err
	}

	var verifiedHosts []string
	hostVerified := false
	opKey := genID("pqcop")
	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.PQCAttestationRecord{}, dErr
		}
		var vResp agent.VerifyHybridPQCReleaseResp
		cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "VerifyHybridPQCRelease", agent.VerifyHybridPQCReleaseReq{
			EnvID:          env.EnvID,
			ReleaseID:      rel.ReleaseID,
			Attestation:    att,
			Ed25519PubHex:  key.Ed25519PubHex,
			MLDSAPubBase64: key.MLDSAPubBase64,
		}, &vResp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("pqc:%s:%s", rel.ReleaseID, opKey),
		})
		_ = rpcCli.Close()
		if cErr != nil {
			return domain.PQCAttestationRecord{}, cErr
		}
		if vResp.Verified {
			hostVerified = true
			if !slices.Contains(verifiedHosts, srv.Name) {
				verifiedHosts = append(verifiedHosts, srv.Name)
			}
		}
	}

	rec := domain.PQCAttestationRecord{
		AttestationID:        "pqcatt_" + rel.ReleaseID,
		OrgID:                org.OrgID,
		EnvID:                env.EnvID,
		ReleaseID:            rel.ReleaseID,
		KeyID:                key.KeyID,
		Level:                string(att.Level),
		Subject:              att.Subject,
		ArtifactSHA256:       att.ArtifactSHA256,
		KeyFingerprintSHA256: key.KeyFingerprintSHA256,
		Ed25519PubHex:        att.Ed25519PubHex,
		MLDSAPubBase64:       att.MLDSAPubBase64,
		Ed25519SigHex:        att.Ed25519SigHex,
		MLDSASigBase64:       att.MLDSASigBase64,
		CanonicalPayload:     att.CanonicalPayload,
		HostVerifiedPQC:      hostVerified,
		VerifiedHosts:        verifiedHosts,
		SignedBy:             actor.Email,
		SignedAt:             now,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TablePQCAttestations, rec.AttestationID, map[string]string{
		"org_id":      rec.OrgID,
		"release_id":  rec.ReleaseID,
		"record_json": string(raw),
	}); err != nil {
		return domain.PQCAttestationRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "release", rel.ReleaseID, "pqc.attest_release", "allow",
		fmt.Sprintf("dual-signed release %s with Ed25519 + %s (host_verified=%t)", rel.ReleaseID, rec.Level, rec.HostVerifiedPQC))

	s.DispatchAlertWebhooks(ctx, org.OrgID, "pqc.release_attested", map[string]any{
		"attestation_id":    rec.AttestationID,
		"release_id":        rec.ReleaseID,
		"env_id":            rec.EnvID,
		"level":             rec.Level,
		"host_verified_pqc": rec.HostVerifiedPQC,
		"verified_hosts":    rec.VerifiedHosts,
	})
	return rec, nil
}

// ListOrgPQCAttestations lists hybrid post-quantum release attestations for an organization.
func (s *Service) ListOrgPQCAttestations(ctx context.Context, orgID string) []domain.PQCAttestationRecord {
	items := queryByOrg[domain.PQCAttestationRecord](ctx, s.Core.DB, domain.TablePQCAttestations, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SignedAt.After(items[j].SignedAt) })
	return items
}
