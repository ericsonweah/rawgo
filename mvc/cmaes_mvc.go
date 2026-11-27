package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/cmaes"
)

// CMAESManager exposes Nikolaus Hansen's (mu/mu_W, lambda)-CMA-ES derivative-free
// covariance matrix adaptation optimizer to RawGo MVC.
type CMAESManager struct {
	solves          atomic.Uint64
	lastBestBits    atomic.Uint64
}

func (a *App) configureCMAESIntegration() error {
	m := &CMAESManager{}
	a.CMAES = m

	a.Router.Post("/api/cmaes/minimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cmaes.MinimizeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Dimension == 0 && len(req.InitialMean) == 0 {
			req = cmaes.BuildRotatedRosenbrockCMAESBenchmark()
		}
		res, err := cmaes.Minimize(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastBestBits.Store(math.Float64bits(res.BestFitness))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/cmaes/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := cmaes.Minimize(cmaes.BuildRotatedEllipsoidMetricBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                       "github.com/ericsonweah/rawgo/primitives/cmaes",
			"solves_served":                   m.solves.Load(),
			"last_best_fitness":               math.Float64frombits(m.lastBestBits.Load()),
			"covariance_spd_verified":         err == nil && bench.CovarianceSPDVerified,
			"inverse_metric_adapted_verified": err == nil && bench.InverseMetricAdaptedVerified,
		})
	}))
	return nil
}
