package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/causal"
)

// CausalManager integrates primitives/causal (Structural Causal Models, Pearl's Backdoor/Frontdoor & Propensity ATE) and primitives/analytics into MVC.
type CausalManager struct {
	mu               sync.RWMutex
	EstimationsTotal int
}

func (app *App) configureCausalIntegration() error {
	mgr := &CausalManager{}
	app.Causal = mgr

	app.Router.Post("/api/causal/estimate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dag := causal.NewCausalDAG()
		dag.AddEdge("Z", "T")
		dag.AddEdge("Z", "Y")
		dag.AddEdge("T", "M")
		dag.AddEdge("M", "Y")
		backdoorValid := dag.VerifyBackdoorCriterion("T", "Y", []string{"Z"})

		var records []causal.DiscreteRecord
		var analyticsObs []analytics.ConfoundedObservation
		for i := 0; i < 40; i++ {
			records = append(records, causal.DiscreteRecord{Stratum: "mild", Treatment: 0, Mediator: 0, Outcome: 0.70})
			analyticsObs = append(analyticsObs, analytics.ConfoundedObservation{Stratum: "mild", Treatment: 0, Outcome: 0.70})
		}
		for i := 0; i < 10; i++ {
			records = append(records, causal.DiscreteRecord{Stratum: "mild", Treatment: 1, Mediator: 1, Outcome: 0.90})
			analyticsObs = append(analyticsObs, analytics.ConfoundedObservation{Stratum: "mild", Treatment: 1, Outcome: 0.90})
		}
		for i := 0; i < 10; i++ {
			records = append(records, causal.DiscreteRecord{Stratum: "severe", Treatment: 0, Mediator: 0, Outcome: 0.20})
			analyticsObs = append(analyticsObs, analytics.ConfoundedObservation{Stratum: "severe", Treatment: 0, Outcome: 0.20})
		}
		for i := 0; i < 40; i++ {
			records = append(records, causal.DiscreteRecord{Stratum: "severe", Treatment: 1, Mediator: 1, Outcome: 0.40})
			analyticsObs = append(analyticsObs, analytics.ConfoundedObservation{Stratum: "severe", Treatment: 1, Outcome: 0.40})
		}

		bdRes, err := causal.EstimateBackdoorATE(records)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		analyticsRep, err := analytics.ComputeBackdoorCausalAttribution(analyticsObs)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mgr.mu.Lock()
		mgr.EstimationsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"backdoor_z_valid":      backdoorValid,
			"backdoor_ate_result":   bdRes,
			"analytics_attribution": analyticsRep,
		})
	}))

	app.Router.Get("/_rawgo/causal/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.EstimationsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":            "rawgo-causal",
			"estimations_total": total,
		})
	}))

	return nil
}
