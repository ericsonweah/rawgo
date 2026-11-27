package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/radau"
)

// RadauManager exposes Hairer & Wanner's 3-stage Order-5 L-stable Radau IIA stiff ODE
// and singular-mass-matrix Index-1 DAE integrator to RawGo MVC.
type RadauManager struct {
	runs        atomic.Uint64
	lastErrBits atomic.Uint64
}

func (a *App) configureRadauIntegration() error {
	m := &RadauManager{}
	a.Radau = m

	a.Router.Post("/api/radau/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req radau.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Preset == "" && req.TEnd <= req.T0 {
			req = radau.BuildRobertsonIndex1DAEBenchmark()
		}
		res, err := radau.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastErrBits.Store(math.Float64bits(res.MaxAlgebraicOrExactError))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/radau/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := radau.Integrate(radau.BuildRobertsonIndex1DAEBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/radau",
			"runs_served":                m.runs.Load(),
			"last_algebraic_or_exact_err": math.Float64frombits(m.lastErrBits.Load()),
			"tableau_order5_verified":    err == nil && bench.TableauOrder5Verified,
			"l_stability_dae_verified":   err == nil && bench.LStabilityAndSplitVerified && bench.DAEOrAnalyticalTargetVerified,
		})
	}))
	return nil
}
