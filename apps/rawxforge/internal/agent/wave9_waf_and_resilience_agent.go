package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

func (ha *HostAgent) resolveEnvLookupHosts(envID string, explicitDomains []string) []string {
	ha.mu.Lock()
	envState := ha.envStateLocked(envID, "")
	envDom := envState.Domain
	ha.mu.Unlock()

	var hosts []string
	for _, d := range explicitDomains {
		if nd := normalizeAgentLookupHost(d); nd != "" && !slices.Contains(hosts, nd) {
			hosts = append(hosts, nd)
		}
	}
	if nd := normalizeAgentLookupHost(envDom); nd != "" && !slices.Contains(hosts, nd) {
		hosts = append(hosts, nd)
	}
	for _, h := range ha.routeHostsForEnv(envID, envDom) {
		if nh := normalizeAgentLookupHost(h); nh != "" && !slices.Contains(hosts, nh) {
			hosts = append(hosts, nh)
		}
	}
	if len(hosts) == 0 {
		hosts = []string{"localhost"}
	}
	return hosts
}

func (ha *HostAgent) rpcConfigureEdgeWAF(_ context.Context, req ConfigureEdgeWAFReq) (ConfigureEdgeWAFResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureEdgeWAFResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	for _, h := range hosts {
		if !req.Enabled {
			ha.WAFRegistry.ClearPolicy(h)
			continue
		}
		ha.WAFRegistry.SetPolicy(waf.HostWAFPolicy{
			Host:                   h,
			Enabled:                true,
			Mode:                   req.Mode,
			ParanoiaScoreThreshold: req.ParanoiaScoreThreshold,
			BlockCloudMetadataSSRF: req.BlockCloudMetadataSSRF,
			ExcludedCategories:     req.ExcludedCategories,
			AllowlistIPs:           req.AllowlistIPs,
			BypassPathPrefixes:     req.BypassPathPrefixes,
		})
	}

	ha.shadowMu.Lock()
	if req.Enabled {
		ha.wafPolicies[req.EnvID] = req
	} else {
		delete(ha.wafPolicies, req.EnvID)
	}
	ha.persistEdgeWAFsLocked()
	ha.shadowMu.Unlock()

	return ConfigureEdgeWAFResp{
		EnvID:   req.EnvID,
		Metrics: ha.WAFRegistry.HostMetrics(hosts[0]),
	}, nil
}

func (ha *HostAgent) rpcGetEdgeWAFMetrics(_ context.Context, req GetEdgeWAFMetricsReq) (GetEdgeWAFMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetEdgeWAFMetricsResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var agg waf.HostWAFMetrics
	for i, h := range hosts {
		m := ha.WAFRegistry.HostMetrics(h)
		if i == 0 {
			agg = m
			continue
		}
		agg.InspectedRequests += m.InspectedRequests
		agg.AllowedRequests += m.AllowedRequests
		agg.BlockedRequests += m.BlockedRequests
		agg.MonitoredHits += m.MonitoredHits
		agg.SQLiHits += m.SQLiHits
		agg.XSSHits += m.XSSHits
		agg.SSRFHits += m.SSRFHits
		agg.TraversalHits += m.TraversalHits
		for _, ev := range m.RecentEvents {
			if len(agg.RecentEvents) < 24 {
				agg.RecentEvents = append(agg.RecentEvents, ev)
			}
		}
	}
	return GetEdgeWAFMetricsResp{
		EnvID:   req.EnvID,
		Metrics: agg,
	}, nil
}

func (ha *HostAgent) persistEdgeWAFsLocked() {
	raw, err := json.MarshalIndent(ha.wafPolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_waf_policies.json"), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedEdgeWAFs() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_waf_policies.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureEdgeWAFReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	for envID, pol := range saved {
		if !pol.Enabled {
			continue
		}
		ha.wafPolicies[envID] = pol
		for _, d := range pol.Domains {
			if nd := normalizeAgentLookupHost(d); nd != "" {
				ha.WAFRegistry.SetPolicy(waf.HostWAFPolicy{
					Host:                   nd,
					Enabled:                true,
					Mode:                   pol.Mode,
					ParanoiaScoreThreshold: pol.ParanoiaScoreThreshold,
					BlockCloudMetadataSSRF: pol.BlockCloudMetadataSSRF,
					ExcludedCategories:     pol.ExcludedCategories,
					AllowlistIPs:           pol.AllowlistIPs,
					BypassPathPrefixes:     pol.BypassPathPrefixes,
				})
			}
		}
	}
}

func (ha *HostAgent) rpcConfigureResiliencePolicy(_ context.Context, req ConfigureResiliencePolicyReq) (ConfigureResiliencePolicyResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureResiliencePolicyResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	for _, h := range hosts {
		if !req.Enabled {
			ha.ResilienceRegistry.ClearPolicy(h)
			continue
		}
		if err := ha.ResilienceRegistry.SetPolicy(resilience.HostResiliencePolicy{
			Host:                  h,
			Enabled:               true,
			MaxInFlight:           req.MaxInFlight,
			MaxWaiters:            req.MaxWaiters,
			MaxQueueWaitMS:        req.MaxQueueWaitMS,
			ConsecutiveFailures:   req.ConsecutiveFailures,
			OpenCooldownMS:        req.OpenCooldownMS,
			HalfOpenMaxProbes:     req.HalfOpenMaxProbes,
			OutlierConsecutive5xx: req.OutlierConsecutive5xx,
			OutlierEjectMS:        req.OutlierEjectMS,
			RetryAfterSeconds:     req.RetryAfterSeconds,
		}); err != nil {
			return ConfigureResiliencePolicyResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "invalid resilience policy", err)
		}
	}

	ha.shadowMu.Lock()
	if req.Enabled {
		ha.resiliencePolicies[req.EnvID] = req
	} else {
		delete(ha.resiliencePolicies, req.EnvID)
	}
	ha.persistResiliencePoliciesLocked()
	ha.shadowMu.Unlock()

	return ConfigureResiliencePolicyResp{
		EnvID:   req.EnvID,
		Metrics: ha.ResilienceRegistry.HostMetrics(hosts[0]),
	}, nil
}

func (ha *HostAgent) rpcGetResilienceMetrics(_ context.Context, req GetResilienceMetricsReq) (GetResilienceMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetResilienceMetricsResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var agg resilience.HostResilienceMetrics
	for i, h := range hosts {
		m := ha.ResilienceRegistry.HostMetrics(h)
		if i == 0 {
			agg = m
			continue
		}
		agg.CurrentInFlight += m.CurrentInFlight
		agg.TotalAdmitted += m.TotalAdmitted
		agg.BulkheadRejected += m.BulkheadRejected
		agg.CircuitRejected += m.CircuitRejected
		agg.Upstream5xxCount += m.Upstream5xxCount
		agg.BreakerTrips += m.BreakerTrips
		agg.OutlierEjections += m.OutlierEjections
		if m.BreakerState == "open" {
			agg.BreakerState = "open"
		}
		for _, ej := range m.ActiveEjectedUpstreams {
			if !slices.Contains(agg.ActiveEjectedUpstreams, ej) {
				agg.ActiveEjectedUpstreams = append(agg.ActiveEjectedUpstreams, ej)
			}
		}
	}
	return GetResilienceMetricsResp{
		EnvID:   req.EnvID,
		Metrics: agg,
	}, nil
}

func (ha *HostAgent) persistResiliencePoliciesLocked() {
	raw, err := json.MarshalIndent(ha.resiliencePolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_resilience_policies.json"), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedResiliencePolicies() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_resilience_policies.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureResiliencePolicyReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	for envID, pol := range saved {
		if !pol.Enabled {
			continue
		}
		ha.resiliencePolicies[envID] = pol
		for _, d := range pol.Domains {
			if nd := normalizeAgentLookupHost(d); nd != "" {
				_ = ha.ResilienceRegistry.SetPolicy(resilience.HostResiliencePolicy{
					Host:                  nd,
					Enabled:               true,
					MaxInFlight:           pol.MaxInFlight,
					MaxWaiters:            pol.MaxWaiters,
					MaxQueueWaitMS:        pol.MaxQueueWaitMS,
					ConsecutiveFailures:   pol.ConsecutiveFailures,
					OpenCooldownMS:        pol.OpenCooldownMS,
					HalfOpenMaxProbes:     pol.HalfOpenMaxProbes,
					OutlierConsecutive5xx: pol.OutlierConsecutive5xx,
					OutlierEjectMS:        pol.OutlierEjectMS,
					RetryAfterSeconds:     pol.RetryAfterSeconds,
				})
			}
		}
	}
}
