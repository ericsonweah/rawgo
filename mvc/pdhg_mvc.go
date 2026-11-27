package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/pdhg"
)

// PDHGManager exposes Chambolle-Pock Primal-Dual Hybrid Gradient (PDHG) & Malitsky-Pock Adaptive
// Linesearch Saddle-Point Optimization (ROF / L1-TV / Basis Pursuit) to RawGo MVC.
type PDHGManager struct {
	solves    atomic.Uint64
	lastIters atomic.Int64
}

func (a *App) configurePDHGIntegration() error {
	m := &PDHGManager{}
	a.PDHG = m

	a.Router.Post("/api/pdhg/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req pdhg.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Problem == "" {
			req = pdhg.Build2DRudinOsherFatemiTVBenchmark()
		}
		res, err := pdhg.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastIters.Store(int64(res.Iterations))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/pdhg/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := pdhg.Solve(pdhg.Build2DRudinOsherFatemiTVBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                           "github.com/ericsonweah/rawgo/primitives/pdhg",
			"solves_served":                       m.solves.Load(),
			"last_iterations":                     m.lastIters.Load(),
			"step_size_stability_verified":        err == nil && bench.StepSizeStabilityVerified,
			"primal_dual_gap_verified":            err == nil && bench.PrimalDualGapVerified,
			"ergodic_monotone_sublinear_verified": err == nil && bench.ErgodicMonotoneSublinearVerified,
			"kkt_saddle_point_verified":           err == nil && bench.KKTSaddlePointVerified,
		})
	}))
	return nil
}
