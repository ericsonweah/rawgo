package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/suurballe"
)

// SuurballeManager exposes J. W. Suurballe & R. E. Tarjan O(E + V log V) minimum-total-cost
// edge-disjoint and vertex-disjoint 1+1 protection routing to RawGo MVC.
type SuurballeManager struct {
	solves       atomic.Uint64
	lastCostBits atomic.Uint64
}

func (a *App) configureSuurballeIntegration() error {
	m := &SuurballeManager{}
	a.Suurballe = m

	a.Router.Post("/api/suurballe/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req suurballe.DisjointPairRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 && len(req.Edges) == 0 {
			req = suurballe.BuildSuurballeProtectionTrapBenchmark()
		}
		res, err := suurballe.SolveDisjointPair(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastCostBits.Store(math.Float64bits(res.TotalCost))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/suurballe/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := suurballe.SolveDisjointPair(suurballe.BuildSuurballeProtectionTrapBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":            "github.com/ericsonweah/rawgo/primitives/suurballe",
			"solves_served":        m.solves.Load(),
			"last_total_cost":      math.Float64frombits(m.lastCostBits.Load()),
			"disjointness_verified": err == nil && bench.DisjointnessVerified,
			"optimality_verified":  err == nil && bench.MengerOrOptimalityVerified,
		})
	}))
	return nil
}
