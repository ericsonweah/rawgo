package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/etdrk4"
)

// ETDRK4Manager exposes Cox-Matthews & Kassam-Trefethen 4th-Order Exponential Time-Differencing
// Runge-Kutta (ETDRK4) semilinear stiff PDE/ODE integrators to RawGo MVC.
type ETDRK4Manager struct {
	integrations  atomic.Uint64
	lastGridModes atomic.Int64
}

func (a *App) configureETDRK4Integration() error {
	m := &ETDRK4Manager{}
	a.ETDRK4 = m

	a.Router.Post("/api/etdrk4/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req etdrk4.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.TEnd <= req.T0 || req.Steps <= 0 {
			req = etdrk4.BuildKuramotoSivashinskyETDRK4Benchmark()
		}
		res, err := etdrk4.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.integrations.Add(1)
		m.lastGridModes.Store(int64(res.GridPoints))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/etdrk4/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := etdrk4.Integrate(etdrk4.BuildManufacturedFourthOrderBiharmonicBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                           "github.com/ericsonweah/rawgo/primitives/etdrk4",
			"integrations_served":                 m.integrations.Load(),
			"last_grid_modes":                     m.lastGridModes.Load(),
			"cancellation_free_contour_verified":  err == nil && bench.CancellationFreeContourOK,
			"fourth_order_convergence_verified":   err == nil && bench.FourthOrderConvergenceVerified,
			"zero_matrix_factorizations_verified": err == nil && bench.ZeroMatrixFactorizationsOK,
		})
	}))
	return nil
}
