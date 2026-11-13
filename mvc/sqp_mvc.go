package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/sqp"
)

// SQPManager exposes Sequential Quadratic Programming (SQP) nonlinear equality/inequality
// constrained optimization (Active-Set QP, Powell Damped-BFGS, Maratos SOC) to RawGo MVC.
type SQPManager struct {
	solves    atomic.Uint64
	lastIters atomic.Int64
}

func (a *App) configureSQPIntegration() error {
	m := &SQPManager{}
	a.SQP = m

	a.Router.Post("/api/sqp/optimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sqp.OptimizeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.InitialX) == 0 && req.Problem == "" {
			req = sqp.BuildHockSchittkowski71Benchmark()
		}
		res, err := sqp.Optimize(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastIters.Store(int64(res.Iterations))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/sqp/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := sqp.Optimize(sqp.BuildHockSchittkowski71Benchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                     "github.com/ericsonweah/rawgo/primitives/sqp",
			"solves_served":                 m.solves.Load(),
			"last_iterations":               m.lastIters.Load(),
			"hessian_spd_verified":          err == nil && bench.HessianSPDVerified,
			"primal_dual_feasible_verified": err == nil && bench.PrimalDualFeasibleVerified,
			"kkt_stationarity_verified":     err == nil && bench.KKTStationarityVerified,
			"licq_verified":                 err == nil && bench.LICQVerified,
		})
	}))
	return nil
}
