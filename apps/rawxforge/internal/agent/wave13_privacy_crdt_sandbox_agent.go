package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) privacyPoliciesPath() string {
	return filepath.Join(ha.HostDir, "privacy_pipelines.json")
}

func (ha *HostAgent) sandboxProfilesPath() string {
	return filepath.Join(ha.HostDir, "sandbox_profiles.json")
}

func (ha *HostAgent) loadPersistedPrivacyPipelines() {
	raw, err := os.ReadFile(ha.privacyPoliciesPath())
	if err != nil || len(raw) == 0 {
		return
	}
	var saved map[string]ConfigureHostPrivacyPipelineReq
	if err := json.Unmarshal(raw, &saved); err != nil {
		return
	}
	ha.shadowMu.Lock()
	defer ha.shadowMu.Unlock()
	for k, req := range saved {
		ha.privacyPolicies[k] = req
		_, _ = ha.PrivacyRegistry.SetPolicy(req.Policy)
	}
}

func (ha *HostAgent) persistPrivacyPipelinesLocked() {
	raw, err := json.MarshalIndent(ha.privacyPolicies, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(ha.privacyPoliciesPath(), raw, 0o600)
}

func (ha *HostAgent) loadPersistedSandboxProfiles() {
	raw, err := os.ReadFile(ha.sandboxProfilesPath())
	if err != nil || len(raw) == 0 {
		return
	}
	var saved map[string]ConfigureHostSandboxProfileReq
	if err := json.Unmarshal(raw, &saved); err != nil {
		return
	}
	ha.shadowMu.Lock()
	defer ha.shadowMu.Unlock()
	for k, req := range saved {
		ha.sandboxPolicies[k] = req
		_, _ = ha.SandboxRegistry.SetProfile(req.Profile)
	}
}

func (ha *HostAgent) persistSandboxProfilesLocked() {
	raw, err := json.MarshalIndent(ha.sandboxPolicies, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(ha.sandboxProfilesPath(), raw, 0o600)
}

func (ha *HostAgent) rpcConfigureHostPrivacyPipeline(_ context.Context, req ConfigureHostPrivacyPipelineReq) (ConfigureHostPrivacyPipelineResp, error) {
	scope := strings.TrimSpace(req.ScopeID)
	if scope == "" {
		scope = strings.TrimSpace(req.Policy.ScopeID)
	}
	if scope == "" {
		return ConfigureHostPrivacyPipelineResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "missing privacy scope_id")
	}
	req.ScopeID = scope
	req.Policy.ScopeID = scope

	metrics, err := ha.PrivacyRegistry.SetPolicy(req.Policy)
	if err != nil {
		return ConfigureHostPrivacyPipelineResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid privacy policy: %v", err)
	}

	ha.shadowMu.Lock()
	if req.Policy.Enabled {
		ha.privacyPolicies[scope] = req
	} else {
		delete(ha.privacyPolicies, scope)
	}
	ha.persistPrivacyPipelinesLocked()
	ha.shadowMu.Unlock()

	return ConfigureHostPrivacyPipelineResp{
		HostID:  ha.HostID,
		Metrics: metrics,
	}, nil
}

func (ha *HostAgent) rpcScrubHostTelemetryPayload(_ context.Context, req ScrubHostTelemetryPayloadReq) (ScrubHostTelemetryPayloadResp, error) {
	scope := strings.TrimSpace(req.ScopeID)
	if scope == "" {
		return ScrubHostTelemetryPayloadResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "missing privacy scope_id")
	}
	rcpt, err := ha.PrivacyRegistry.ScrubAndAggregate(scope, req.Payload, req.RawMetric, req.CohortCount)
	if err != nil {
		return ScrubHostTelemetryPayloadResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "privacy scrub failed: %v", err)
	}
	verified := ha.PrivacyRegistry.VerifyReceipt(rcpt)
	return ScrubHostTelemetryPayloadResp{
		HostID:          ha.HostID,
		VerifiedReceipt: verified,
		Receipt:         rcpt,
		Metrics:         ha.PrivacyRegistry.Metrics(scope),
	}, nil
}

func (ha *HostAgent) rpcMutateHostCRDTState(_ context.Context, req MutateHostCRDTStateReq) (MutateHostCRDTStateResp, error) {
	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		return MutateHostCRDTStateResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "missing crdt env_id")
	}
	repID := ha.HostID
	st, err := ha.CRDTMesh.EnsureReplica(envID, repID, req.Region)
	if err != nil {
		return MutateHostCRDTStateResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ensure replica failed: %v", err)
	}
	if req.Partitioned != nil {
		st, err = ha.CRDTMesh.SetPartitioned(envID, repID, *req.Partitioned)
		if err != nil {
			return MutateHostCRDTStateResp{}, rpc.NewErrorf(rpc.CodeInternal, "set partitioned failed: %v", err)
		}
	}
	if req.Mutation != nil {
		mut := *req.Mutation
		mut.MeshID = envID
		mut.ReplicaID = repID
		if mut.Region == "" {
			mut.Region = req.Region
		}
		st, err = ha.CRDTMesh.ApplyMutation(mut)
		if err != nil {
			return MutateHostCRDTStateResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "crdt mutation failed: %v", err)
		}
	}
	delta, _ := ha.CRDTMesh.ExportDelta(envID, repID, nil)
	deltaRaw, _ := json.Marshal(delta)
	return MutateHostCRDTStateResp{
		HostID:        ha.HostID,
		ReplicaStatus: st,
		DeltaJSON:     string(deltaRaw),
	}, nil
}

func (ha *HostAgent) rpcSyncHostCRDTDelta(_ context.Context, req SyncHostCRDTDeltaReq) (SyncHostCRDTDeltaResp, error) {
	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		return SyncHostCRDTDeltaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "missing crdt env_id")
	}
	repID := ha.HostID
	st, err := ha.CRDTMesh.EnsureReplica(envID, repID, req.Region)
	if err != nil {
		return SyncHostCRDTDeltaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ensure replica failed: %v", err)
	}
	applied := 0
	if strings.TrimSpace(req.InboundDeltaJSON) != "" {
		var inDelta crdt.DeltaBatch
		if err := json.Unmarshal([]byte(req.InboundDeltaJSON), &inDelta); err != nil {
			return SyncHostCRDTDeltaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid inbound_delta_json: %v", err)
		}
		n, updated, impErr := ha.CRDTMesh.ImportDelta(envID, repID, req.Region, inDelta)
		if impErr != nil {
			return SyncHostCRDTDeltaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "import crdt delta failed: %v", impErr)
		}
		applied = n
		st = updated
	}
	var peerClock crdt.VectorClock
	if len(req.CallerClock) > 0 {
		peerClock = req.CallerClock
	}
	outbound, _ := ha.CRDTMesh.ExportDelta(envID, repID, peerClock)
	outRaw, _ := json.Marshal(outbound)
	return SyncHostCRDTDeltaResp{
		HostID:            ha.HostID,
		AppliedOps:        applied,
		ReplicaStatus:     st,
		OutboundDeltaJSON: string(outRaw),
	}, nil
}

func (ha *HostAgent) rpcConfigureHostSandboxProfile(_ context.Context, req ConfigureHostSandboxProfileReq) (ConfigureHostSandboxProfileResp, error) {
	scope := strings.TrimSpace(req.ScopeID)
	if scope == "" {
		scope = strings.TrimSpace(req.Profile.ScopeID)
	}
	if scope == "" {
		scope = ha.HostID
	}
	req.ScopeID = scope
	req.Profile.ScopeID = scope

	if req.ReleaseQuarantine {
		m := ha.SandboxRegistry.ReleaseQuarantine(scope, req.WorkloadID)
		return ConfigureHostSandboxProfileResp{
			HostID:  ha.HostID,
			Metrics: m,
		}, nil
	}

	m, err := ha.SandboxRegistry.SetProfile(req.Profile)
	if err != nil {
		return ConfigureHostSandboxProfileResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid sandbox profile: %v", err)
	}

	ha.shadowMu.Lock()
	if req.Profile.Enabled {
		ha.sandboxPolicies[scope] = req
	} else {
		delete(ha.sandboxPolicies, scope)
	}
	ha.persistSandboxProfilesLocked()
	ha.shadowMu.Unlock()

	return ConfigureHostSandboxProfileResp{
		HostID:  ha.HostID,
		Metrics: m,
	}, nil
}

func (ha *HostAgent) rpcAuditHostSandboxEvent(_ context.Context, req AuditHostSandboxEventReq) (AuditHostSandboxEventResp, error) {
	scope := strings.TrimSpace(req.ScopeID)
	if scope == "" {
		scope = ha.HostID
	}
	verdict := ha.SandboxRegistry.EvaluateEvent(scope, req.Event)
	return AuditHostSandboxEventResp{
		HostID:  ha.HostID,
		Verdict: verdict,
		Metrics: ha.SandboxRegistry.Metrics(scope),
	}, nil
}
