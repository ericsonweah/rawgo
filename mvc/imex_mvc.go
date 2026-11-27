package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/imex"
)

// IMEXManager exposes ARS(4,4,3) and ARS(2,3,2) Implicit-Explicit Additive Runge-Kutta (IMEX-ARK)
// partitioned stiff PDE/ODE integrators (1 shared real n x n LU per step) to RawGo MVC.
type IMEXManager struct {
	integrations atomic.Uint64
	lastAccepted atomic.Int64
}

func (a *App) configureIMEXIntegration() error {
	m := &IMEXManager{}
	a.IMEX = m

	a.Router.Post("/api/imex/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req imex.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.TEnd <= req.T0 {
			req = imex.BuildAdvectionDiffusionBurgersIMEXBenchmark()
		}
		res, err := imex.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.integrations.Add(1)
		m.lastAccepted.Store(int64(res.AcceptedSteps))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/imex/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := imex.Integrate(imex.BuildAdvectionDiffusionBurgersIMEXBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                      "github.com/ericsonweah/rawgo/primitives/imex",
			"integrations_served":            m.integrations.Load(),
			"last_accepted_steps":            m.lastAccepted.Load(),
			"coupled_tableau_order_verified": err == nil && bench.CoupledTableauOrderVerified,
			"implicit_l_stability_verified":  err == nil && bench.ImplicitLStabilityVerified,
			"shared_stage_lu_verified":       err == nil && bench.SharedStageLUVerified,
		})
	}))
	return nil
}
