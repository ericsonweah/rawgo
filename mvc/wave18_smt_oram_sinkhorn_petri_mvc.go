package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/smt"
)

// Wave18RuntimeBundle composes standalone SMT/CDCL Firewall & IAM Reachability Prover,
// Path-ORAM Access-Pattern-Hidden Secret Store, Optimal Transport (Sinkhorn Wasserstein)
// Canary Latency Drift Gate, and Petri-Net Multi-Service Runbook Deadlock Verifier onto mvc.App.
type Wave18RuntimeBundle struct {
	ORAMVault         *oram.ObliviousSecretVault
	ProvePolicySMT    func(spec smt.PolicyReachabilitySpec) (*smt.PolicyReachabilityReport, error)
	EvaluateCanaryOT  func(spec sinkhorn.CanaryLatencyDriftSpec) (*sinkhorn.CanaryWassersteinReport, error)
	VerifyRunbookPetri func(spec petri.RunbookTopologySpec) (*petri.RunbookVerificationReport, error)
}

// RegisterWave18SMTORAMSinkhornAndPetriRuntime wires the Wave 18 standalone primitives onto mvc.App.
func (a *App) RegisterWave18SMTORAMSinkhornAndPetriRuntime(oramVault *oram.ObliviousSecretVault) Wave18RuntimeBundle {
	if oramVault == nil {
		oramVault, _ = oram.NewObliviousSecretVault(32, nil)
	}
	bundle := Wave18RuntimeBundle{
		ORAMVault:          oramVault,
		ProvePolicySMT:     smt.VerifyFirewallAndIAMReachability,
		EvaluateCanaryOT:   sinkhorn.EvaluateCanaryWassersteinDrift,
		VerifyRunbookPetri: petri.VerifyMultiServiceRunbookTopology,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/oram/labels", func(w http.ResponseWriter, r *http.Request) {
		tenant := r.URL.Query().Get("tenant_id")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(oramVault.ListTenantLabels(tenant))
	})

	a.RegisterOperation("wave18.smt.prove_policy", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(smt.PolicyReachabilitySpec)
		return smt.VerifyFirewallAndIAMReachability(spec)
	})

	a.RegisterOperation("wave18.oram.put_secret", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		label, _ := input["label"].(string)
		secret, _ := input["secret"].([]byte)
		return oramVault.PutObliviousSecret(tenantID, label, secret)
	})

	a.RegisterOperation("wave18.sinkhorn.canary_drift", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(sinkhorn.CanaryLatencyDriftSpec)
		return sinkhorn.EvaluateCanaryWassersteinDrift(spec)
	})

	a.RegisterOperation("wave18.petri.verify_runbook", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(petri.RunbookTopologySpec)
		return petri.VerifyMultiServiceRunbookTopology(spec)
	})

	return bundle
}
