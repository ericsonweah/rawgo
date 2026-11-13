package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/arnoldi"
)

// ArnoldiManager exposes Walter Edwin Arnoldi Hessenberg Krylov reduction, Saad-Schultz
// restarted GMRES(m), and Real-Schur complex Ritz spectrum verification to RawGo MVC.
type ArnoldiManager struct {
	solves         atomic.Uint64
	lastRelResBits atomic.Uint64
}

func (a *App) configureArnoldiIntegration() error {
	m := &ArnoldiManager{}
	a.Arnoldi = m

	a.Router.Post("/api/arnoldi/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req arnoldi.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Matrix) == 0 {
			req = arnoldi.BuildConvectionDiffusionGMRESBenchmark()
		}
		res, err := arnoldi.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastRelResBits.Store(math.Float64bits(res.RelativeResidual))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/arnoldi/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := arnoldi.Solve(arnoldi.BuildConvectionDiffusionGMRESBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/arnoldi",
			"solves_served":              m.solves.Load(),
			"last_relative_residual":     math.Float64frombits(m.lastRelResBits.Load()),
			"arnoldi_relation_verified":  err == nil && bench.ArnoldiRelationVerified,
			"gmres_convergence_verified": err == nil && bench.LinearSystemConvergedVerified,
		})
	}))
	return nil
}
