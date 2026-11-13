package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/vortex"
)

// VortexManager exposes primitives/vortex through the MVC application layer.
type VortexManager struct {
	app          *App
	simulations  atomic.Uint64
	lastVortices atomic.Int64
}

func (a *App) configureVortexIntegration() error {
	mgr := &VortexManager{app: a}
	a.Vortex = mgr

	if a.Router != nil {
		a.Router.Post("/api/vortex/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req vortex.SimulationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := vortex.SimulatePointVortices2D(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.simulations.Add(1)
			mgr.lastVortices.Store(int64(res.NumVortices))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/vortex/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":     "github.com/ericsonweah/rawgo/primitives/vortex",
				"status":        "ready",
				"simulations":   mgr.simulations.Load(),
				"last_vortices": mgr.lastVortices.Load(),
			})
		}))
	}
	return nil
}
