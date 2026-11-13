package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/rkc"
)

// RKCManager exposes Sommeijer-Shampine-Verwer RKC2 Damped Chebyshev Explicit Stabilized
// Runge-Kutta PDE/ODE integrators (O(s^2) real-axis stability, 0 LU factorizations) to RawGo MVC.
type RKCManager struct {
	integrations  atomic.Uint64
	lastMaxStages atomic.Int64
}

func (a *App) configureRKCIntegration() error {
	m := &RKCManager{}
	a.RKC = m

	a.Router.Post("/api/rkc/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rkc.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.TEnd <= req.T0 {
			req = rkc.Build2DAnisotropicHeatDiffusionRKCBenchmark()
		}
		res, err := rkc.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.integrations.Add(1)
		m.lastMaxStages.Store(int64(res.MaxStagesUsed))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/rkc/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := rkc.Integrate(rkc.Build2DAnisotropicHeatDiffusionRKCBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                            "github.com/ericsonweah/rawgo/primitives/rkc",
			"integrations_served":                  m.integrations.Load(),
			"last_max_stages_used":                 m.lastMaxStages.Load(),
			"zero_matrix_factorizations_verified":  err == nil && bench.ZeroMatrixFactorizationsVerified,
			"chebyshev_order_and_damping_verified": err == nil && bench.ChebyshevOrderAndDampingVerified,
			"target_accuracy_verified":             err == nil && bench.TargetAccuracyVerified,
		})
	}))
	return nil
}
