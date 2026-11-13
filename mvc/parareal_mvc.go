package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/parareal"
)

// PararealManager exposes Lions-Maday-Turinici Parallel-in-Time (PinT) Coarse-Fine Predictor-Corrector
// ODE/PDE Time Integration (Primitive #300 Tercentennial Milestone) to RawGo MVC.
type PararealManager struct {
	solves     atomic.Uint64
	lastSlices atomic.Int64
}

func (a *App) configurePararealIntegration() error {
	m := &PararealManager{}
	a.Parareal = m

	a.Router.Post("/api/parareal/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var overrides struct {
			NumSlicesP    int `json:"num_slices_p"`
			MaxIterations int `json:"max_iterations"`
		}
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&overrides); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		req := parareal.BuildViscousHeatPararealBenchmark()
		if overrides.NumSlicesP > 0 {
			req.NumSlicesP = overrides.NumSlicesP
		}
		if overrides.MaxIterations > 0 {
			req.MaxIterations = overrides.MaxIterations
		}
		res, err := parareal.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastSlices.Store(int64(res.NumSlicesP))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/parareal/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := parareal.Solve(parareal.BuildViscousHeatPararealBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                                   "github.com/ericsonweah/rawgo/primitives/parareal",
			"tercentennial_primitive_number":              300,
			"solves_served":                               m.solves.Load(),
			"last_num_slices":                             m.lastSlices.Load(),
			"superlinear_defect_contraction_verified":     err == nil && bench.SuperlinearDefectContractionVerified,
			"exact_finite_termination_at_k_eq_p_verified": err == nil && bench.ExactFiniteStepTerminationAtKeqPVerified,
			"parallel_fine_slice_determinism_verified":    err == nil && bench.ParallelFineSliceDeterminismVerified,
			"analytical_reference_error_verified":         err == nil && bench.AnalyticalReferenceErrorVerified,
		})
	}))
	return nil
}
