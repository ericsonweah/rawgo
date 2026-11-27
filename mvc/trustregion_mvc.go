package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/trustregion"
)

// TrustRegionManager exposes Trond Steihaug & Philippe Toint's Krylov Conjugate-Gradient
// Trust-Region Newton-CG (TR-NCG) and Powell Dogleg second-order optimizers to RawGo MVC.
type TrustRegionManager struct {
	solves      atomic.Uint64
	lastObjBits atomic.Uint64
}

func (a *App) configureTrustRegionIntegration() error {
	m := &TrustRegionManager{}
	a.TrustRegion = m

	a.Router.Post("/api/trustregion/minimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req trustregion.MinimizeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.InitialX) == 0 {
			req = trustregion.BuildSaddleRiddenQuarticBenchmark()
		}
		res, err := trustregion.Minimize(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastObjBits.Store(math.Float64bits(res.FinalObjective))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/trustregion/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := trustregion.Minimize(trustregion.BuildSaddleRiddenQuarticBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                       "github.com/ericsonweah/rawgo/primitives/trustregion",
			"solves_served":                   m.solves.Load(),
			"last_final_objective":            math.Float64frombits(m.lastObjBits.Load()),
			"first_order_stationary_verified": err == nil && bench.FirstOrderStationaryVerified,
			"second_order_curvature_verified": err == nil && bench.SecondOrderCurvatureVerified,
		})
	}))
	return nil
}
