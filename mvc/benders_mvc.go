package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/benders"
)

// BendersManager exposes Jacques F. Benders Two-Stage Stochastic & Mixed-Integer Decomposition
// (Farkas dual-ray feasibility cuts + Magnanti-Wong Pareto optimality cuts) to RawGo MVC.
type BendersManager struct {
	solves    atomic.Uint64
	lastIters atomic.Int64
}

func (a *App) configureBendersIntegration() error {
	m := &BendersManager{}
	a.Benders = m

	a.Router.Post("/api/benders/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req benders.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumMaster == 0 || len(req.Scenarios) == 0 {
			req = benders.BuildStochasticCapacitatedFacilityBenchmark()
		}
		res, err := benders.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastIters.Store(int64(res.Iterations))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/benders/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := benders.Solve(benders.BuildStochasticCapacitatedFacilityBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                       "github.com/ericsonweah/rawgo/primitives/benders",
			"solves_served":                   m.solves.Load(),
			"last_iterations":                 m.lastIters.Load(),
			"monotone_lower_bounds_verified":  err == nil && bench.MonotoneLowerBoundsVerified,
			"zero_optimality_gap_verified":    err == nil && bench.ZeroOptimalityGapVerified,
			"monolithic_equivalence_verified": err == nil && bench.MonolithicEquivalenceVerified,
		})
	}))
	return nil
}
