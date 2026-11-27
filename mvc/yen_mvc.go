package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/yen"
)

// YenManager exposes Jin Y. Yen's O(K*V*(E + V log V)) loop-free K-shortest simple paths
// and David Eppstein's sidetrack K-shortest walks to RawGo MVC.
type YenManager struct {
	solves          atomic.Uint64
	lastPathsServed atomic.Int64
}

func (a *App) configureYenIntegration() error {
	m := &YenManager{}
	a.Yen = m

	a.Router.Post("/api/yen/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req yen.KShortestRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 {
			req = yen.BuildOpticalMeshKShortestBenchmark()
		}
		res, err := yen.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastPathsServed.Store(int64(len(res.SimplePaths)))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/yen/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := yen.Solve(yen.BuildOpticalMeshKShortestBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                      "github.com/ericsonweah/rawgo/primitives/yen",
			"solves_served":                  m.solves.Load(),
			"last_paths_served":              m.lastPathsServed.Load(),
			"loop_free_simple_verified":      err == nil && bench.LoopFreeSimpleVerified,
			"sidetrack_telescoping_verified": err == nil && bench.SidetrackTelescopingVerified,
			"exhaustive_oracle_verified":     err == nil && bench.ExhaustiveOracleVerified,
		})
	}))
	return nil
}
