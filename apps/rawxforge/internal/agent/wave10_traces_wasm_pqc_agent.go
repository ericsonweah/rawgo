package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func (ha *HostAgent) rpcConfigureTracePolicy(_ context.Context, req ConfigureTracePolicyReq) (ConfigureTracePolicyResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureTracePolicyResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	for _, h := range hosts {
		if !req.Enabled {
			ha.TraceRegistry.ClearPolicy(h)
			continue
		}
		ha.TraceRegistry.SetPolicy(telemetry.HostTracePolicy{
			Host:               h,
			Enabled:            true,
			SampleRatePct:      req.SampleRatePct,
			AlwaysSampleErrors: req.AlwaysSampleErrors,
			SlowThresholdMS:    req.SlowThresholdMS,
		})
	}

	ha.shadowMu.Lock()
	if req.Enabled {
		ha.tracePolicies[req.EnvID] = req
	} else {
		delete(ha.tracePolicies, req.EnvID)
	}
	ha.persistTracePoliciesLocked()
	ha.shadowMu.Unlock()

	return ConfigureTracePolicyResp{
		EnvID:   req.EnvID,
		Metrics: ha.TraceRegistry.HostMetrics(hosts[0]),
	}, nil
}

func (ha *HostAgent) rpcGetTraceMetrics(_ context.Context, req GetTraceMetricsReq) (GetTraceMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetTraceMetricsResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var agg telemetry.HostTraceMetrics
	for i, h := range hosts {
		m := ha.TraceRegistry.HostMetrics(h)
		if i == 0 {
			agg = m
			continue
		}
		agg.TotalRequests += m.TotalRequests
		agg.SampledTraces += m.SampledTraces
		agg.SlowTraces += m.SlowTraces
		agg.ErrorTraces += m.ErrorTraces
		for _, tr := range m.RecentTraces {
			if len(agg.RecentTraces) < 24 {
				agg.RecentTraces = append(agg.RecentTraces, tr)
			}
		}
	}
	return GetTraceMetricsResp{
		EnvID:   req.EnvID,
		Metrics: agg,
	}, nil
}

func (ha *HostAgent) persistTracePoliciesLocked() {
	raw, err := json.MarshalIndent(ha.tracePolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_trace_policies.json"), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedTracePolicies() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_trace_policies.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureTracePolicyReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	for envID, pol := range saved {
		if !pol.Enabled {
			continue
		}
		ha.tracePolicies[envID] = pol
		for _, d := range pol.Domains {
			if nd := normalizeAgentLookupHost(d); nd != "" {
				ha.TraceRegistry.SetPolicy(telemetry.HostTracePolicy{
					Host:               nd,
					Enabled:            true,
					SampleRatePct:      pol.SampleRatePct,
					AlwaysSampleErrors: pol.AlwaysSampleErrors,
					SlowThresholdMS:    pol.SlowThresholdMS,
				})
			}
		}
	}
}

func (ha *HostAgent) rpcDeployEdgeWasmPlugin(_ context.Context, req DeployEdgeWasmPluginReq) (DeployEdgeWasmPluginResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return DeployEdgeWasmPluginResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var firstMetrics wasm.HostWasmPluginMetrics
	for i, h := range hosts {
		if !req.Enabled {
			ha.WasmRegistry.ClearHostPlugin(h)
			continue
		}
		m, err := ha.WasmRegistry.DeployHostPlugin(wasm.HostWasmPluginPolicy{
			Host:             h,
			Enabled:          true,
			PluginName:       req.PluginName,
			Preset:           req.Preset,
			WasmBytes:        req.WasmBytes,
			MaxFuel:          req.MaxFuel,
			MaxMemoryPages:   req.MaxMemoryPages,
			FailOpen:         req.FailOpen,
			GateHeaderName:   req.GateHeaderName,
			GateHeaderValue:  req.GateHeaderValue,
			ResponseHeaders:  req.ResponseHeaders,
			RedirectLocation: req.RedirectLocation,
		})
		if err != nil {
			return DeployEdgeWasmPluginResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "failed to deploy edge Wasm plugin", err)
		}
		if i == 0 {
			firstMetrics = m
		}
	}

	ha.shadowMu.Lock()
	if req.Enabled {
		ha.wasmPolicies[req.EnvID] = req
	} else {
		delete(ha.wasmPolicies, req.EnvID)
	}
	ha.persistWasmPluginsLocked()
	ha.shadowMu.Unlock()

	return DeployEdgeWasmPluginResp{
		EnvID:   req.EnvID,
		Metrics: firstMetrics,
	}, nil
}

func (ha *HostAgent) rpcGetEdgeWasmMetrics(_ context.Context, req GetEdgeWasmMetricsReq) (GetEdgeWasmMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetEdgeWasmMetricsResp{}, err
	}
	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	var agg wasm.HostWasmPluginMetrics
	for i, h := range hosts {
		m := ha.WasmRegistry.HostMetrics(h)
		if i == 0 {
			agg = m
			continue
		}
		agg.Invocations += m.Invocations
		agg.AllowedCount += m.AllowedCount
		agg.DeniedCount += m.DeniedCount
		agg.RedirectedCount += m.RedirectedCount
		agg.FuelExhaustions += m.FuelExhaustions
		if m.LastFuelUsed > agg.LastFuelUsed {
			agg.LastFuelUsed = m.LastFuelUsed
		}
	}
	return GetEdgeWasmMetricsResp{
		EnvID:   req.EnvID,
		Metrics: agg,
	}, nil
}

func (ha *HostAgent) persistWasmPluginsLocked() {
	raw, err := json.MarshalIndent(ha.wasmPolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_wasm_plugins.json"), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedWasmPlugins() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_wasm_plugins.json"))
	if err != nil {
		return
	}
	var saved map[string]DeployEdgeWasmPluginReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	for envID, pol := range saved {
		if !pol.Enabled {
			continue
		}
		ha.wasmPolicies[envID] = pol
		for _, d := range pol.Domains {
			if nd := normalizeAgentLookupHost(d); nd != "" {
				_, _ = ha.WasmRegistry.DeployHostPlugin(wasm.HostWasmPluginPolicy{
					Host:             nd,
					Enabled:          true,
					PluginName:       pol.PluginName,
					Preset:           pol.Preset,
					WasmBytes:        pol.WasmBytes,
					MaxFuel:          pol.MaxFuel,
					MaxMemoryPages:   pol.MaxMemoryPages,
					FailOpen:         pol.FailOpen,
					GateHeaderName:   pol.GateHeaderName,
					GateHeaderValue:  pol.GateHeaderValue,
					ResponseHeaders:  pol.ResponseHeaders,
					RedirectLocation: pol.RedirectLocation,
				})
			}
		}
	}
}

func (ha *HostAgent) rpcVerifyHybridPQCRelease(_ context.Context, req VerifyHybridPQCReleaseReq) (VerifyHybridPQCReleaseResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return VerifyHybridPQCReleaseResp{}, err
	}
	if err := validateSafeAgentID(req.ReleaseID, "release_id"); err != nil {
		return VerifyHybridPQCReleaseResp{}, err
	}
	if err := pqc.VerifyHybridPQCArtifact(req.Attestation, req.Ed25519PubHex, req.MLDSAPubBase64); err != nil {
		return VerifyHybridPQCReleaseResp{}, rpc.WrapError(rpc.CodePermissionDenied, "hybrid Ed25519 + ML-DSA release verification failed on host", err)
	}

	dir := filepath.Join(ha.HostDir, "pqc", req.EnvID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return VerifyHybridPQCReleaseResp{}, rpc.WrapError(rpc.CodeInternal, "mkdir pqc receipt dir failed", err)
	}
	receiptPath := filepath.Join(dir, req.ReleaseID+".pqc.json")
	raw, _ := json.MarshalIndent(req.Attestation, "", "  ")
	if err := os.WriteFile(receiptPath, raw, 0o600); err != nil {
		return VerifyHybridPQCReleaseResp{}, err
	}
	return VerifyHybridPQCReleaseResp{
		EnvID:       req.EnvID,
		ReleaseID:   req.ReleaseID,
		Verified:    true,
		Level:       string(req.Attestation.Level),
		ReceiptPath: receiptPath,
	}, nil
}

func (ha *HostAgent) rpcInspectEnvDesiredState(_ context.Context, req InspectEnvDesiredStateReq) (InspectEnvDesiredStateResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return InspectEnvDesiredStateResp{}, err
	}
	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, "")
	activeRel := es.ActiveReleaseID
	procName := es.ActiveProcName
	ha.mu.Unlock()

	procHealthy := false
	if procName != "" {
		if pst, err := ha.Supervisor.Status(procName); err == nil && (pst.State == pm.StateRunning || pst.State == pm.StateReady) {
			procHealthy = true
		}
	}

	hosts := ha.resolveEnvLookupHosts(req.EnvID, req.Domains)
	h0 := hosts[0]

	wafM := ha.WAFRegistry.HostMetrics(h0)
	var wafDigest string
	if wafM.Enabled {
		ha.shadowMu.Lock()
		wp := ha.wafPolicies[req.EnvID]
		ha.shadowMu.Unlock()
		wafDigest = fmt.Sprintf("%s:%d:%t", wafM.Mode, wp.ParanoiaScoreThreshold, wp.BlockCloudMetadataSSRF)
	}

	resM := ha.ResilienceRegistry.HostMetrics(h0)
	var resDigest string
	if resM.Enabled {
		ha.shadowMu.Lock()
		rp := ha.resiliencePolicies[req.EnvID]
		ha.shadowMu.Unlock()
		resDigest = fmt.Sprintf("bh:%d:cb:%d:cd:%d", resM.MaxInFlight, rp.ConsecutiveFailures, rp.OpenCooldownMS)
	}

	wasmM := ha.WasmRegistry.HostMetrics(h0)
	var wasmDigest string
	if wasmM.Enabled {
		wasmDigest = wasmM.ModuleSHA256
	}

	return InspectEnvDesiredStateResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  activeRel,
		ProcessHealthy:   procHealthy,
		WAFDigest:        wafDigest,
		ResilienceDigest: resDigest,
		WasmModuleSHA256: wasmDigest,
	}, nil
}
