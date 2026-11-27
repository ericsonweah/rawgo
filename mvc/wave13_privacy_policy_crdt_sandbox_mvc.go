package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// Wave13RuntimeBundle composes standalone Zero-Knowledge PII & DP Redaction, Datalog Admission Gatekeeper,
// CRDT Multi-Master Edge State Convergence, and eBPF-Style Behavioral Sandboxing onto mvc.App.
type Wave13RuntimeBundle struct {
	Privacy    *privacy.PrivacyPipelineRegistry
	Gatekeeper *policy.AdmissionGatekeeper
	CRDTMesh   *crdt.EdgeStateMeshCoordinator
	Sandbox    *security.BehavioralSandboxRegistry
}

// RegisterWave13PrivacyGatekeeperCRDTAndSandboxRuntime wires the 4 Wave 13 standalone primitives onto mvc.App.
func (a *App) RegisterWave13PrivacyGatekeeperCRDTAndSandboxRuntime(
	priv *privacy.PrivacyPipelineRegistry,
	gk *policy.AdmissionGatekeeper,
	mesh *crdt.EdgeStateMeshCoordinator,
	sandbox *security.BehavioralSandboxRegistry,
) Wave13RuntimeBundle {
	if priv == nil {
		priv = privacy.NewPrivacyPipelineRegistry(nil)
	}
	if gk == nil {
		gk = policy.NewAdmissionGatekeeper(nil)
	}
	if mesh == nil {
		mesh = crdt.NewEdgeStateMeshCoordinator()
	}
	if sandbox == nil {
		sandbox = security.NewBehavioralSandboxRegistry(nil)
	}
	bundle := Wave13RuntimeBundle{
		Privacy:    priv,
		Gatekeeper: gk,
		CRDTMesh:   mesh,
		Sandbox:    sandbox,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/crdt/status", func(w http.ResponseWriter, r *http.Request) {
		meshID := r.URL.Query().Get("mesh_id")
		rep, err := mesh.Status(meshID)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave13.privacy.scrub", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		payload, _ := input["payload"].(string)
		metric, _ := input["raw_metric"].(float64)
		cohort, _ := input["cohort_count"].(int)
		return priv.ScrubAndAggregate(scope, payload, metric, cohort)
	})

	a.RegisterOperation("wave13.policy.admit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		spec, _ := input["spec"].(policy.AdmissionWorkloadSpec)
		return gk.EvaluateAdmission(scope, spec)
	})

	a.RegisterOperation("wave13.sandbox.audit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		ev, _ := input["event"].(security.BehavioralEvent)
		return sandbox.EvaluateEvent(scope, ev), nil
	})

	return bundle
}
