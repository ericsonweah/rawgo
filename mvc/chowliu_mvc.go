package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/chowliu"
)

// ChowLiuManager exposes Chow-Liu Maximum-Weight Mutual-Information Tree structure learning,
// Cayley spanning-tree global minimum KL-divergence verification, and Judea Pearl exact two-pass
// Sum-Product & Max-Product Belief Propagation to RawGo MVC.
type ChowLiuManager struct {
	runs       atomic.Uint64
	lastKLBits atomic.Uint64
}

func (a *App) configureChowLiuIntegration() error {
	m := &ChowLiuManager{}
	a.ChowLiu = m

	a.Router.Post("/api/chowliu/learn", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chowliu.LearnRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Cardinalities) == 0 {
			req = chowliu.BuildClinicalDiagnosticTreeBenchmark()
		}
		res, err := chowliu.Learn(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastKLBits.Store(math.Float64bits(res.DirectKLDivergenceNats))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/chowliu/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := chowliu.Learn(chowliu.BuildClinicalDiagnosticTreeBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/chowliu",
			"runs_served":                      m.runs.Load(),
			"last_direct_kl_divergence_nats":   math.Float64frombits(m.lastKLBits.Load()),
			"global_min_kl_cayley_verified":    err == nil && bench.GlobalMinKLCayleyTreeVerified,
			"exact_pearl_bp_verified":          err == nil && bench.ExactPearlBeliefPropagationVerified,
		})
	}))
	return nil
}
