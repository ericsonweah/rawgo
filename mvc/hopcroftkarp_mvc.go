package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/hopcroftkarp"
)

// HopcroftKarpManager exposes Hopcroft-Karp O(E*sqrt(V)) bipartite matching, Hall deficiency
// witnesses, and Dulmage-Mendelsohn block-triangularization to RawGo MVC.
type HopcroftKarpManager struct {
	solves          atomic.Uint64
	lastCardinality atomic.Int64
}

func (a *App) configureHopcroftKarpIntegration() error {
	m := &HopcroftKarpManager{}
	a.HopcroftKarp = m

	a.Router.Post("/api/hopcroftkarp/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req hopcroftkarp.MatchingRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.LeftSize == 0 && req.RightSize == 0 {
			req = hopcroftkarp.BuildSparseDAEBlockTriangularBenchmark()
		}
		res, err := hopcroftkarp.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastCardinality.Store(int64(res.Cardinality))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/hopcroftkarp/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := hopcroftkarp.Solve(hopcroftkarp.BuildSparseDAEBlockTriangularBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/hopcroftkarp",
			"solves_served":              m.solves.Load(),
			"last_cardinality":           m.lastCardinality.Load(),
			"konig_duality_verified":     err == nil && bench.KonigStrongDualityVerified,
			"dm_block_triangular_verified": err == nil && bench.DMBlockUpperTriangularVerified,
		})
	}))
	return nil
}
