package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
)

// RosenbrockManager exposes Hairer-Wanner stiffly-accurate 4th-order L-stable linearly-implicit
// Rosenbrock-Wanner (RODAS4 / ROS3P) stiff ODE and Index-1 DAE integration to RawGo MVC.
type RosenbrockManager struct {
	runs        atomic.Uint64
	lastErrBits atomic.Uint64
}

func (a *App) configureRosenbrockIntegration() error {
	m := &RosenbrockManager{}
	a.Rosenbrock = m

	a.Router.Post("/api/rosenbrock/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rosenbrock.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Preset == "" && req.TEnd <= req.T0 {
			req = rosenbrock.BuildRobertsonRosenbrockDAEBenchmark()
		}
		res, err := rosenbrock.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastErrBits.Store(math.Float64bits(res.MaxAlgebraicOrExactError))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/rosenbrock/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/rosenbrock",
			"runs_served":                m.runs.Load(),
			"last_algebraic_or_exact_err": math.Float64frombits(m.lastErrBits.Load()),
			"single_lu_per_step_verified": err == nil && bench.SingleLUPerStepVerified,
			"l_stable_dae_verified":       err == nil && bench.StabilityVerified && bench.DAEOrAnalyticalTargetVerified,
		})
	}))
	return nil
}
