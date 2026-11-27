package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/bronkerbosch"
)

// BronKerboschManager exposes Bron-Kerbosch / Tomita Pivoted & Eppstein-Löffler-Strash Degeneracy-Ordered
// Maximal Clique Enumeration and Östergård Branch-and-Bound Maximum-Weight Clique to RawGo MVC.
type BronKerboschManager struct {
	solves     atomic.Uint64
	lastMaxCnt atomic.Int64
}

func (a *App) configureBronKerboschIntegration() error {
	m := &BronKerboschManager{}
	a.BronKerbosch = m

	a.Router.Post("/api/bronkerbosch/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req bronkerbosch.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 {
			req = bronkerbosch.BuildMoonMoser3n3Benchmark()
		}
		res, err := bronkerbosch.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastMaxCnt.Store(int64(res.MaximalCliqueCount))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/bronkerbosch/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mm, errMM := bronkerbosch.Solve(bronkerbosch.BuildMoonMoser3n3Benchmark())
		wt, errWt := bronkerbosch.Solve(bronkerbosch.BuildWeightedComplementIndependentSetBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                          "github.com/ericsonweah/rawgo/primitives/bronkerbosch",
			"solves_served":                      m.solves.Load(),
			"last_maximal_clique_count":          m.lastMaxCnt.Load(),
			"moon_moser_k333_clique_count":       mm.MaximalCliqueCount,
			"all_cliques_complete_verified":      errMM == nil && mm.AllCliquesCompleteVerified,
			"all_cliques_maximal_verified":       errMM == nil && mm.AllCliquesMaximalVerified,
			"degeneracy_bound_verified":          errMM == nil && mm.DegeneracyBoundVerified,
			"max_weight_global_optimum_verified": errWt == nil && wt.MaxWeightGlobalOptimumVerified,
		})
	}))
	return nil
}
