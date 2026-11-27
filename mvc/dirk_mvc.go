package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dirk"
)

// DIRKManager exposes SDIRK4(3) and ESDIRK3(2) stiffly-accurate L-stable singly-diagonally-implicit
// Runge-Kutta ODE/DAE integrators (1 shared real n x n LU per step) to RawGo MVC.
type DIRKManager struct {
	integrations  atomic.Uint64
	lastAccepted  atomic.Int64
}

func (a *App) configureDIRKIntegration() error {
	m := &DIRKManager{}
	a.DIRK = m

	a.Router.Post("/api/dirk/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req dirk.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.TEnd <= req.T0 {
			req = dirk.BuildRobertsonSDIRKDAEBenchmark()
		}
		res, err := dirk.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.integrations.Add(1)
		m.lastAccepted.Store(int64(res.AcceptedSteps))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/dirk/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := dirk.Integrate(dirk.BuildRobertsonSDIRKDAEBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":               "github.com/ericsonweah/rawgo/primitives/dirk",
			"integrations_served":     m.integrations.Load(),
			"last_accepted_steps":     m.lastAccepted.Load(),
			"tableau_order_verified":  err == nil && bench.TableauOrderVerified,
			"l_stability_verified":    err == nil && bench.LStabilityVerified,
			"shared_stage_lu_verified": err == nil && bench.SharedStageLUVerified,
		})
	}))
	return nil
}
