package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/chuliu"
)

// ChuLiuManager exposes Yoeng-Jin Chu & Tseng-Hong Liu (1965) / Jack Edmonds (1967)
// Minimum-Weight Rooted Directed Spanning Arborescence and Fulkerson Dual Cut-Packing Strong
// Duality verification to RawGo MVC.
type ChuLiuManager struct {
	runs           atomic.Uint64
	lastWeightBits atomic.Uint64
}

func (a *App) configureChuLiuIntegration() error {
	m := &ChuLiuManager{}
	a.ChuLiu = m

	a.Router.Post("/api/chuliu/arborescence", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chuliu.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 && len(req.Arcs) == 0 {
			req = chuliu.BuildNestedCycleArborescenceBenchmark()
		}
		res, err := chuliu.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastWeightBits.Store(math.Float64bits(res.TotalWeight))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/chuliu/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := chuliu.Solve(chuliu.BuildNestedCycleArborescenceBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                       "github.com/ericsonweah/rawgo/primitives/chuliu",
			"runs_served":                     m.runs.Load(),
			"last_arborescence_weight":        math.Float64frombits(m.lastWeightBits.Load()),
			"spanning_arborescence_verified":  err == nil && bench.SpanningArborescenceVerified,
			"fulkerson_strong_duality_ok":     err == nil && bench.FulkersonStrongDualityVerified,
		})
	}))
	return nil
}
