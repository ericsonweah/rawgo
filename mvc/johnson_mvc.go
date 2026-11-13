package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/johnson"
)

// JohnsonManager exposes Donald B. Johnson O(V*E + V^2 log V) sparse All-Pairs Shortest Paths,
// negative-cycle witness extraction, and Karp minimum mean cycle verification to RawGo MVC.
type JohnsonManager struct {
	solves      atomic.Uint64
	lastKarpBit atomic.Uint64
}

func (a *App) configureJohnsonIntegration() error {
	m := &JohnsonManager{}
	a.Johnson = m

	a.Router.Post("/api/johnson/apsp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req johnson.APSPRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 && len(req.Edges) == 0 {
			req = johnson.BuildJohnsonSparseNegativeBenchmark()
		}
		res, err := johnson.SolveAPSP(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastKarpBit.Store(math.Float64bits(res.KarpMinMeanCycleWeight))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/johnson/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := johnson.SolveAPSP(johnson.BuildJohnsonSparseNegativeBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                   "github.com/ericsonweah/rawgo/primitives/johnson",
			"solves_served":               m.solves.Load(),
			"last_karp_min_mean_cycle":    math.Float64frombits(m.lastKarpBit.Load()),
			"floyd_warshall_verified":     err == nil && bench.FloydWarshallMatchVerified,
			"reduced_cost_dual_verified":  err == nil && bench.ReducedCostsNonNegativeVerified,
		})
	}))
	return nil
}
