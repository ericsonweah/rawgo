package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/bicgstab"
)

// BiCGSTABManager exposes Henk van der Vorst ILU(0)-BiCGSTAB and Hestenes-Stiefel IC(0)-PCG
// short-recurrence Krylov linear solvers to RawGo MVC.
type BiCGSTABManager struct {
	solves         atomic.Uint64
	lastRelResBits atomic.Uint64
}

func (a *App) configureBiCGSTABIntegration() error {
	m := &BiCGSTABManager{}
	a.BiCGSTAB = m

	a.Router.Post("/api/bicgstab/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req bicgstab.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Matrix) == 0 {
			req = bicgstab.Build2DAdvectionDiffusionBiCGSTABBenchmark()
		}
		res, err := bicgstab.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastRelResBits.Store(math.Float64bits(res.RelativeResidual))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/bicgstab/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := bicgstab.Solve(bicgstab.Build2DAdvectionDiffusionBiCGSTABBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/bicgstab",
			"solves_served":              m.solves.Load(),
			"last_relative_residual":     math.Float64frombits(m.lastRelResBits.Load()),
			"zero_fill_sparsity_verified": err == nil && bench.ZeroFillSparsityVerified,
			"converged_verified":         err == nil && bench.LinearSystemConvergedVerified,
		})
	}))
	return nil
}
