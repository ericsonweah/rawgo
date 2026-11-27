package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/vf2"
)

// VF2Manager exposes Cordella-Foggia-Sansone-Vento VF2 graph/induced-subgraph isomorphism,
// 1-WL color refinement, and automorphism group enumeration to RawGo MVC.
type VF2Manager struct {
	runs        atomic.Uint64
	lastAutCnt  atomic.Int64
}

func (a *App) configureVF2Integration() error {
	m := &VF2Manager{}
	a.VF2 = m

	a.Router.Post("/api/vf2/match", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req vf2.MatchRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Pattern.NumVertices == 0 {
			req = vf2.BuildPetersenIsomorphismBenchmark()
		}
		res, err := vf2.Match(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastAutCnt.Store(int64(res.PatternAutomorphismCount))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/vf2/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := vf2.Match(vf2.BuildPetersenIsomorphismBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/vf2",
			"runs_served":                      m.runs.Load(),
			"last_automorphism_count":          m.lastAutCnt.Load(),
			"petersen_aut_120_verified":        err == nil && bench.PatternAutomorphismCount == 120 && bench.AutomorphismGroupVerified,
			"bijection_and_adjacency_verified": err == nil && bench.Matched && bench.BijectionAndAdjacencyVerified,
		})
	}))
	return nil
}
