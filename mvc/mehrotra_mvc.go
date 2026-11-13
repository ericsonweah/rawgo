package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/mehrotra"
)

// MehrotraManager exposes Sanjay Mehrotra's Predictor-Corrector Primal-Dual Path-Following
// Interior-Point LP/QP solver and KKT strong-duality certification to RawGo MVC.
type MehrotraManager struct {
	runs        atomic.Uint64
	lastObjBits atomic.Uint64
}

func (a *App) configureMehrotraIntegration() error {
	m := &MehrotraManager{}
	a.Mehrotra = m

	a.Router.Post("/api/mehrotra/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mehrotra.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.C) == 0 {
			req = mehrotra.BuildKleeMintyAndResourceAllocationBenchmark()
		}
		res, err := mehrotra.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastObjBits.Store(math.Float64bits(res.PrimalObjective))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/mehrotra/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := mehrotra.Solve(mehrotra.BuildKleeMintyAndResourceAllocationBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/mehrotra",
			"runs_served":                      m.runs.Load(),
			"last_primal_objective":            math.Float64frombits(m.lastObjBits.Load()),
			"complementary_slackness_verified": err == nil && bench.ComplementarySlacknessVerified,
			"strong_duality_zero_gap_verified": err == nil && bench.StrongDualityZeroGapVerified,
		})
	}))
	return nil
}
