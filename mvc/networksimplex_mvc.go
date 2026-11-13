package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/networksimplex"
)

// NetworkSimplexManager exposes Cunningham's Strongly-Feasible Spanning-Tree Network Simplex
// minimum-cost circulation solver to RawGo MVC.
type NetworkSimplexManager struct {
	solves      atomic.Uint64
	lastMinCost atomic.Int64
}

func (a *App) configureNetworkSimplexIntegration() error {
	m := &NetworkSimplexManager{}
	a.NetworkSimplex = m

	a.Router.Post("/api/networksimplex/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req networksimplex.CirculationRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 {
			req = networksimplex.BuildGlobalSupplyChainCirculationBenchmark()
		}
		res, err := networksimplex.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastMinCost.Store(res.PrimalMinCost)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/networksimplex/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := networksimplex.Solve(networksimplex.BuildGlobalSupplyChainCirculationBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/networksimplex",
			"solves_served":                    m.solves.Load(),
			"last_primal_min_cost":             m.lastMinCost.Load(),
			"spanning_tree_basis_verified":     err == nil && bench.SpanningTreeBasisVerified,
			"strong_duality_zero_gap_verified": err == nil && bench.StrongDualityZeroGapVerified,
		})
	}))
	return nil
}
