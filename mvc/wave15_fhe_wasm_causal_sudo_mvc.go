package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// Wave15RuntimeBundle composes standalone Paillier Homomorphic Blind Billing Metering,
// Capability-Attenuated WebAssembly Component Sandboxes, Causal Graph + Multi-Window SLO Burn Correlation,
// and Hardware-Backed FIDO2 Sudo + Dual-Control Quorum Approvals onto mvc.App.
type Wave15RuntimeBundle struct {
	BlindBilling  *fhe.BlindBillingEngine
	ComponentHost *wasm.ComponentCapabilityHost
	SudoQuorum    *auth.FIDO2SudoQuorumEngine
	CorrelateRCA  func(pol causal.SLOBurnPolicy, obs causal.SLOBurnWindowObservation, events []causal.IncidentChangeEvent) causal.IncidentCausalReport
}

// RegisterWave15FHEWasmCausalAndSudoQuorumRuntime wires the Wave 15 standalone primitives onto mvc.App.
func (a *App) RegisterWave15FHEWasmCausalAndSudoQuorumRuntime(
	blindBilling *fhe.BlindBillingEngine,
	compHost *wasm.ComponentCapabilityHost,
	sudoQuorum *auth.FIDO2SudoQuorumEngine,
) Wave15RuntimeBundle {
	if blindBilling == nil {
		blindBilling = fhe.NewBlindBillingEngine(512)
	}
	if compHost == nil {
		compHost = wasm.NewComponentCapabilityHost()
	}
	if sudoQuorum == nil {
		sudoQuorum = auth.NewFIDO2SudoQuorumEngine("localhost", "http://localhost:8080", nil)
	}
	bundle := Wave15RuntimeBundle{
		BlindBilling:  blindBilling,
		ComponentHost: compHost,
		SudoQuorum:    sudoQuorum,
		CorrelateRCA:  causal.CorrelateIncidentRootCauses,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/fhe/aggregate", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		agg, err := blindBilling.ComputeBlindAggregate(tenantID)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(agg)
	})

	a.RegisterOperation("wave15.causal.correlate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		pol, _ := input["policy"].(causal.SLOBurnPolicy)
		obs, _ := input["observation"].(causal.SLOBurnWindowObservation)
		events, _ := input["events"].([]causal.IncidentChangeEvent)
		return causal.CorrelateIncidentRootCauses(pol, obs, events), nil
	})

	a.RegisterOperation("wave15.wasm.invoke", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		sandboxID, _ := input["sandbox_id"].(string)
		callIn, _ := input["input"].(wasm.ComponentInvocationInput)
		rc, _, err := compHost.InvokeComponent(ctx, sandboxID, callIn)
		return rc, err
	})

	return bundle
}
