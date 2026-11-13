package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/ot"
)

// OTManager integrates the standalone github.com/ericsonweah/rawgo/primitives/ot optimal transport &
// information geometry subsystem into the RawGo MVC application container.
type OTManager struct {
	app            *App
	sinkhornSolves atomic.Uint64
}

func (a *App) configureOTIntegration() error {
	a.OT = newOTManager(a)
	return nil
}

func newOTManager(app *App) *OTManager {
	m := &OTManager{app: app}
	m.registerRoutes()
	return m
}

// SolveSinkhorn runs Sinkhorn-Knopp entropic Optimal Transport through the MVC manager.
func (m *OTManager) SolveSinkhorn(a, b []float64, cost [][]float64, epsilon float64, maxIter int, tol float64) (ot.SinkhornResult, error) {
	res, err := ot.SinkhornOptimalTransport(a, b, cost, epsilon, maxIter, tol)
	if err == nil {
		m.sinkhornSolves.Add(1)
	}
	return res, err
}

func (m *OTManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/ot/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cost := ot.CostMatrix1D(4, 4, 1.0)
		res, _ := m.SolveSinkhorn(
			[]float64{0.5, 0.5, 0, 0},
			[]float64{0, 0, 0.5, 0.5},
			cost,
			0.01, 2000, 1e-10,
		)
		fr, _ := ot.FisherRaoGeodesicDistance([]float64{1, 0}, []float64{0, 1})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":         "github.com/ericsonweah/rawgo/primitives/ot",
			"status":            "ready",
			"sinkhorn_solves":   m.sinkhornSolves.Load(),
			"sample_w1_cost":    res.TransportCost,
			"sample_marg_error": res.MarginalError,
			"fisher_rao_orthog": fr,
		})
	}))

	m.app.Router.Post("/api/ot/sinkhorn", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			A       []float64   `json:"a"`
			B       []float64   `json:"b"`
			Cost    [][]float64 `json:"cost"`
			Epsilon float64     `json:"epsilon"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Cost) == 0 && len(req.A) > 0 && len(req.B) > 0 {
			req.Cost = ot.CostMatrix1D(len(req.A), len(req.B), 1.0)
		}
		res, err := m.SolveSinkhorn(req.A, req.B, req.Cost, req.Epsilon, 2000, 1e-9)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
}
