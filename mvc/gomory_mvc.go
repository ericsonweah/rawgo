package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/gomory"
)

// GomoryManager exposes Ralph E. Gomory Fractional & Mixed-Integer (GMI) Cutting-Plane
// and Dual-Simplex Branch-and-Cut ILP/MILP solvers to RawGo MVC.
type GomoryManager struct {
	solves   atomic.Uint64
	lastCuts atomic.Int64
}

func (a *App) configureGomoryIntegration() error {
	m := &GomoryManager{}
	a.Gomory = m

	a.Router.Post("/api/gomory/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gomory.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVars == 0 {
			req = gomory.BuildChvatalGomoryPolytopeBenchmark()
		}
		res, err := gomory.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastCuts.Store(int64(res.TotalCutsGenerated))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/gomory/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := gomory.Solve(gomory.BuildChvatalGomoryPolytopeBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                           "github.com/ericsonweah/rawgo/primitives/gomory",
			"solves_served":                       m.solves.Load(),
			"last_cuts_generated":                 m.lastCuts.Load(),
			"solved_purely_by_root_cuts_verified": err == nil && bench.SolvedPurelyByRootCuts,
			"all_cuts_valid_verified":             err == nil && bench.AllCutsValidForOptimumVerified,
			"global_integer_optimum_verified":     err == nil && bench.GlobalIntegerOptimumVerified,
		})
	}))
	return nil
}
