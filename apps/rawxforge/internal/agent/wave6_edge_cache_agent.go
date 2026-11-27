package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcConfigureEdgeCache(_ context.Context, req ConfigureEdgeCacheReq) (ConfigureEdgeCacheResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureEdgeCacheResp{}, err
	}
	pol := proxy.EdgeCachePolicy{
		Enabled:                 req.Enabled,
		FreshTTLSec:             req.FreshTTLSec,
		StaleWhileRevalidateSec: req.StaleWhileRevalidateSec,
		StaleIfErrorSec:         req.StaleIfErrorSec,
		PathPrefixes:            req.PathPrefixes,
	}

	var domains []string
	for _, d := range req.Domains {
		if clean := strings.ToLower(strings.TrimSpace(d)); clean != "" {
			domains = append(domains, clean)
		}
	}
	for _, h := range ha.routeHostsForEnv(req.EnvID, "") {
		domains = append(domains, h)
	}
	if len(domains) == 0 {
		domains = []string{req.EnvID + ".local"}
	}

	ha.mu.Lock()
	if ha.cachePolicies == nil {
		ha.cachePolicies = make(map[string]ConfigureEdgeCacheReq)
	}
	req.Domains = domains
	ha.cachePolicies[req.EnvID] = req
	raw, _ := json.MarshalIndent(ha.cachePolicies, "", "  ")
	_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_caches.json"), raw, 0o600)
	ha.mu.Unlock()

	if err := ha.EdgeCache.SetHostPolicy(pol, domains...); err != nil {
		return ConfigureEdgeCacheResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "invalid edge cache policy", err)
	}
	m := ha.EdgeCache.Metrics(domains[0])
	return ConfigureEdgeCacheResp{
		EnvID:            req.EnvID,
		HitsTotal:        m.HitsTotal,
		MissesTotal:      m.MissesTotal,
		StaleServedTotal: m.StaleServedTotal,
		BypassedTotal:    m.BypassedTotal,
		PurgedTotal:      m.PurgedTotal,
		EntriesCurrent:   m.EntriesCurrent,
	}, nil
}

func (ha *HostAgent) rpcPurgeEdgeCache(_ context.Context, req PurgeEdgeCacheReq) (PurgeEdgeCacheResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return PurgeEdgeCacheResp{}, err
	}
	var domains []string
	for _, d := range req.Domains {
		if clean := strings.ToLower(strings.TrimSpace(d)); clean != "" {
			domains = append(domains, clean)
		}
	}
	for _, h := range ha.routeHostsForEnv(req.EnvID, "") {
		domains = append(domains, h)
	}
	ha.mu.Lock()
	if saved, ok := ha.cachePolicies[req.EnvID]; ok {
		domains = append(domains, saved.Domains...)
	}
	ha.mu.Unlock()

	seen := make(map[string]bool)
	total := 0
	for _, d := range domains {
		nd := strings.ToLower(strings.TrimSpace(d))
		if nd == "" || seen[nd] {
			continue
		}
		seen[nd] = true
		total += ha.EdgeCache.Purge(nd, req.PathPrefix)
	}
	return PurgeEdgeCacheResp{
		EnvID:        req.EnvID,
		EvictedCount: total,
	}, nil
}

func (ha *HostAgent) loadPersistedEdgeCaches() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_caches.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureEdgeCacheReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	ha.cachePolicies = saved
	for _, req := range saved {
		_ = ha.EdgeCache.SetHostPolicy(proxy.EdgeCachePolicy{
			Enabled:                 req.Enabled,
			FreshTTLSec:             req.FreshTTLSec,
			StaleWhileRevalidateSec: req.StaleWhileRevalidateSec,
			StaleIfErrorSec:         req.StaleIfErrorSec,
			PathPrefixes:            req.PathPrefixes,
		}, req.Domains...)
	}
}

func (ha *HostAgent) maybePurgeEdgeCacheOnCutover(envID, dom string) {
	if ha.EdgeCache == nil {
		return
	}
	ha.mu.Lock()
	pol, ok := ha.cachePolicies[envID]
	ha.mu.Unlock()
	if !ok || !pol.PurgeOnCutover {
		return
	}
	hosts := append([]string{}, pol.Domains...)
	hosts = append(hosts, ha.routeHostsForEnv(envID, dom)...)
	seen := make(map[string]bool)
	for _, h := range hosts {
		nh := strings.ToLower(strings.TrimSpace(h))
		if nh != "" && !seen[nh] {
			seen[nh] = true
			ha.EdgeCache.Purge(nh, "")
		}
	}
}


func (ha *HostAgent) rpcGetEdgeCacheMetrics(_ context.Context, req GetEdgeCacheMetricsReq) (ConfigureEdgeCacheResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureEdgeCacheResp{}, err
	}
	var domains []string
	for _, d := range req.Domains {
		if clean := strings.ToLower(strings.TrimSpace(d)); clean != "" {
			domains = append(domains, clean)
		}
	}
	for _, h := range ha.routeHostsForEnv(req.EnvID, "") {
		domains = append(domains, h)
	}
	ha.mu.Lock()
	if saved, ok := ha.cachePolicies[req.EnvID]; ok {
		domains = append(domains, saved.Domains...)
	}
	ha.mu.Unlock()
	if len(domains) == 0 {
		return ConfigureEdgeCacheResp{EnvID: req.EnvID}, nil
	}
	m := ha.EdgeCache.Metrics(domains[0])
	return ConfigureEdgeCacheResp{
		EnvID:            req.EnvID,
		HitsTotal:        m.HitsTotal,
		MissesTotal:      m.MissesTotal,
		StaleServedTotal: m.StaleServedTotal,
		BypassedTotal:    m.BypassedTotal,
		PurgedTotal:      m.PurgedTotal,
		EntriesCurrent:   m.EntriesCurrent,
	}, nil
}
