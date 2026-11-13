package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dg"
)

// DGManager exposes Hesthaven-Warburton & Cockburn-Shu High-Order Nodal Discontinuous Galerkin
// (LGL Vandermonde LIFT + Rusanov + TVB Minmod + SSP-RK3) solvers to RawGo MVC.
type DGManager struct {
	simulations atomic.Uint64
	lastSteps   atomic.Int64
}

func (a *App) configureDGIntegration() error {
	m := &DGManager{}
	a.DG = m

	a.Router.Post("/api/dg/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg dg.Config
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if cfg.NumElements == 0 {
			cfg = dg.Config{
				NumElements:    16,
				DegreeP:        3,
				DomainA:        0.0,
				DomainB:        1.0,
				FinalTime:      0.5,
				Flux:           dg.LinearAdvectionFlux,
				AdvectionSpeed: 1.0,
			}
		}
		res, err := dg.Simulate(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.simulations.Add(1)
		m.lastSteps.Store(int64(res.Steps))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/dg/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conv, err := dg.BuildSmoothAdvectionHighOrderDGBenchmark()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":               "github.com/ericsonweah/rawgo/primitives/dg",
			"simulations_served":      m.simulations.Load(),
			"last_steps":              m.lastSteps.Load(),
			"high_order_verified":     err == nil && conv.HighOrderVerified,
			"operators_exact_verified": err == nil && conv.OperatorsExactVerified,
		})
	}))
	return nil
}
