package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/fmm"
)

// FMMManager exposes Greengard-Rokhlin 2D Hierarchical Fast Multipole Method (O(N) Quadtree
// P2M -> M2M -> M2L -> L2L -> L2P + P2P) to RawGo MVC.
type FMMManager struct {
	solves        atomic.Uint64
	lastParticles atomic.Int64
}

func (a *App) configureFMMIntegration() error {
	m := &FMMManager{}
	a.FMM = m

	a.Router.Post("/api/fmm/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fmm.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Particles) == 0 {
			req = fmm.BuildClusteredDipolePlumeFMMBenchmark()
		}
		res, err := fmm.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastParticles.Store(int64(res.NumParticles))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/fmm/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conv, err := fmm.BuildOrderPConvergenceFMMBenchmark()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                                   "github.com/ericsonweah/rawgo/primitives/fmm",
			"solves_served":                               m.solves.Load(),
			"last_particles":                              m.lastParticles.Load(),
			"well_separated_criterion_verified":           err == nil && conv.WellSeparatedCriterionVerified,
			"spectral_exponential_truncation_verified":    err == nil && conv.SpectralExponentialTruncationDecayVerified,
			"direct_nbody_relative_error_verified":        err == nil && conv.DirectNBodyRelativeErrorVerified,
			"zero_net_force_newton_third_law_verified":    err == nil && conv.ZeroNetForceNewtonThirdLawVerified,
		})
	}))
	return nil
}
