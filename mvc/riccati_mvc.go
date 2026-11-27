package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/riccati"
)

// RiccatiManager exposes Continuous-Time CARE (Roberts Hamiltonian Matrix Sign-Function + Kleinman
// Newton-Lyapunov) and Discrete-Time DARE (Symplectic Doubling SDA + Hewer Stein) Algebraic Riccati
// Equations and Infinite-Horizon LQR synthesis to RawGo MVC.
type RiccatiManager struct {
	runs             atomic.Uint64
	lastResidualBits atomic.Uint64
}

func (a *App) configureRiccatiIntegration() error {
	m := &RiccatiManager{}
	a.Riccati = m

	a.Router.Post("/api/riccati/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req riccati.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.A) == 0 {
			req = riccati.BuildInvertedPendulumCAREBenchmark()
		}
		res, err := riccati.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastResidualBits.Store(math.Float64bits(res.RiccatiResidualFrobenius))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/riccati/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := riccati.Solve(riccati.BuildInvertedPendulumCAREBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                      "github.com/ericsonweah/rawgo/primitives/riccati",
			"runs_served":                    m.runs.Load(),
			"last_riccati_residual":          math.Float64frombits(m.lastResidualBits.Load()),
			"riccati_residual_verified":      err == nil && bench.RiccatiResidualVerified,
			"closed_loop_stability_verified": err == nil && bench.ClosedLoopStabilityVerified,
			"bellman_cost_identity_verified": err == nil && bench.BellmanCostIdentityVerified,
		})
	}))
	return nil
}
