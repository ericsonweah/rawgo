package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func (ha *HostAgent) rpcConfigureChaosGameDay(_ context.Context, req ConfigureChaosGameDayReq) (ConfigureChaosGameDayResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureChaosGameDayResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var first resilience.HostChaosGameDayMetrics
	for i, h := range hosts {
		var m resilience.HostChaosGameDayMetrics
		if !req.Enabled {
			m = ha.ChaosRegistry.AbortGameDay(h)
		} else {
			m = ha.ChaosRegistry.StartGameDay(resilience.HostChaosGameDayPolicy{
				Host:              h,
				GameDayID:         req.GameDayID,
				Name:              req.Name,
				Enabled:           true,
				Seed:              req.Seed,
				FaultType:         resilience.ChaosFaultType(req.FaultType),
				RoutePattern:      req.RoutePattern,
				Probability:       req.Probability,
				LatencyMS:         req.LatencyMS,
				JitterMS:          req.JitterMS,
				HTTPStatus:        req.HTTPStatus,
				DurationSeconds:   req.DurationSeconds,
				MaxInjectedFaults: req.MaxInjectedFaults,
			})
		}
		if i == 0 {
			first = m
		}
	}

	ha.shadowMu.Lock()
	if req.Enabled {
		ha.chaosPolicies[req.EnvID] = req
	} else {
		delete(ha.chaosPolicies, req.EnvID)
	}
	ha.persistChaosGameDaysLocked()
	ha.shadowMu.Unlock()

	return ConfigureChaosGameDayResp{
		EnvID:   req.EnvID,
		Metrics: first,
	}, nil
}

func (ha *HostAgent) rpcGetChaosGameDayMetrics(_ context.Context, req GetChaosGameDayMetricsReq) (GetChaosGameDayMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetChaosGameDayMetricsResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var agg resilience.HostChaosGameDayMetrics
	for i, h := range hosts {
		m := ha.ChaosRegistry.HostMetrics(h)
		if i == 0 {
			agg = m
			continue
		}
		agg.TotalRequests += m.TotalRequests
		agg.InjectedFaults += m.InjectedFaults
		agg.LatencyFaults += m.LatencyFaults
		agg.ErrorFaults += m.ErrorFaults
		if m.AutoAbortedSafety {
			agg.AutoAbortedSafety = true
		}
		for _, ev := range m.RecentEvents {
			if len(agg.RecentEvents) < 16 {
				agg.RecentEvents = append(agg.RecentEvents, ev)
			}
		}
	}
	return GetChaosGameDayMetricsResp{
		EnvID:   req.EnvID,
		Metrics: agg,
	}, nil
}

func (ha *HostAgent) persistChaosGameDaysLocked() {
	raw, err := json.MarshalIndent(ha.chaosPolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_chaos_gamedays.json"), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedChaosGameDays() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_chaos_gamedays.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureChaosGameDayReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	for envID, pol := range saved {
		if !pol.Enabled {
			continue
		}
		ha.chaosPolicies[envID] = pol
		for _, d := range pol.Domains {
			if nd := normalizeAgentLookupHost(d); nd != "" {
				ha.ChaosRegistry.StartGameDay(resilience.HostChaosGameDayPolicy{
					Host:              nd,
					GameDayID:         pol.GameDayID,
					Name:              pol.Name,
					Enabled:           true,
					Seed:              pol.Seed,
					FaultType:         resilience.ChaosFaultType(pol.FaultType),
					RoutePattern:      pol.RoutePattern,
					Probability:       pol.Probability,
					LatencyMS:         pol.LatencyMS,
					JitterMS:          pol.JitterMS,
					HTTPStatus:        pol.HTTPStatus,
					DurationSeconds:   pol.DurationSeconds,
					MaxInjectedFaults: pol.MaxInjectedFaults,
				})
			}
		}
	}
}

func (ha *HostAgent) rpcConfigureEgressFirewall(_ context.Context, req ConfigureEgressFirewallReq) (ConfigureEgressFirewallResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureEgressFirewallResp{}, err
	}
	m, err := ha.EgressRegistry.SetPolicy(security.HostEgressFirewallPolicy{
		ScopeID:              req.EnvID,
		Enabled:              req.Enabled,
		Mode:                 req.Mode,
		AllowedDomains:       req.AllowedDomains,
		AllowedPorts:         req.AllowedPorts,
		AllowedCIDRs:         req.AllowedCIDRs,
		DeniedCIDRs:          req.DeniedCIDRs,
		BlockPrivateMetadata: req.BlockPrivateMetadata,
	})
	if err != nil {
		return ConfigureEgressFirewallResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "invalid egress firewall policy", err)
	}

	ha.shadowMu.Lock()
	if req.Enabled {
		ha.egressPolicies[req.EnvID] = req
	} else {
		delete(ha.egressPolicies, req.EnvID)
	}
	ha.persistEgressPoliciesLocked()
	ha.shadowMu.Unlock()

	return ConfigureEgressFirewallResp{
		EnvID:   req.EnvID,
		Metrics: m,
	}, nil
}

func (ha *HostAgent) rpcVerifyEgressDestination(ctx context.Context, req VerifyEgressDestinationReq) (VerifyEgressDestinationResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return VerifyEgressDestinationResp{}, err
	}
	dec := ha.EgressRegistry.EvaluateDestination(ctx, req.EnvID, req.TargetURL, req.ResolveDNS)
	return VerifyEgressDestinationResp{
		EnvID:    req.EnvID,
		Decision: dec,
		Metrics:  ha.EgressRegistry.ScopeMetrics(req.EnvID),
	}, nil
}

func (ha *HostAgent) rpcGetEgressFirewallMetrics(_ context.Context, req GetEgressFirewallMetricsReq) (GetEgressFirewallMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetEgressFirewallMetricsResp{}, err
	}
	return GetEgressFirewallMetricsResp{
		EnvID:   req.EnvID,
		Metrics: ha.EgressRegistry.ScopeMetrics(req.EnvID),
	}, nil
}

func (ha *HostAgent) persistEgressPoliciesLocked() {
	raw, err := json.MarshalIndent(ha.egressPolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_egress_policies.json"), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedEgressPolicies() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_egress_policies.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureEgressFirewallReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	for envID, pol := range saved {
		if !pol.Enabled {
			continue
		}
		ha.egressPolicies[envID] = pol
		_, _ = ha.EgressRegistry.SetPolicy(security.HostEgressFirewallPolicy{
			ScopeID:              envID,
			Enabled:              true,
			Mode:                 pol.Mode,
			AllowedDomains:       pol.AllowedDomains,
			AllowedPorts:         pol.AllowedPorts,
			AllowedCIDRs:         pol.AllowedCIDRs,
			DeniedCIDRs:          pol.DeniedCIDRs,
			BlockPrivateMetadata: pol.BlockPrivateMetadata,
		})
	}
}

func (ha *HostAgent) rpcCaptureHostRuntimeProfile(_ context.Context, req CaptureHostRuntimeProfileReq) (CaptureHostRuntimeProfileResp, error) {
	sampleWindow := time.Duration(max(0, req.CPUSampleMS)) * time.Millisecond
	if sampleWindow == 0 && req.Focus == "cpu" {
		sampleWindow = 25 * time.Millisecond
	}
	snap := observe.CaptureLiveRuntimeProfile(req.Focus, sampleWindow, req.MaxDepth)
	return CaptureHostRuntimeProfileResp{
		HostID:   ha.HostID,
		Snapshot: snap,
	}, nil
}
