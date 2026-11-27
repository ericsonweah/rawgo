package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/weno"
)

// WENOManager exposes Jiang-Shu WENO5-JS / Borges WENO5-Z 5th-order hyperbolic PDE simulation,
// Lax-Friedrichs flux splitting, and Shu-Osher SSP-RK3 shock-capturing verification to RawGo MVC.
type WENOManager struct {
	simulations atomic.Int64
}

func (a *App) configureWENOIntegration() error {
	m := &WENOManager{}
	a.WENO = m

	a.Router.Post("/api/weno/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req weno.SimulateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.InitialState) == 0 {
			req = weno.BuildDefaultWENO5Request()
		}
		res, err := weno.Simulate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.simulations.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/weno/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := weno.RunWENO5ConvergenceAndShockBenchmark("weno5_z")
		status := map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/weno",
			"simulations_served":         m.simulations.Load(),
			"observed_order_l1":          bench.ObservedOrderL1,
			"fifth_order_verified":       err == nil && bench.FifthOrderAccuracyVerified,
			"mass_conservation_verified": err == nil && bench.DiscreteMassConservationVerified,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(status)
	}))
	return nil
}
