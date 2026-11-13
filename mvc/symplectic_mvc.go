package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/symplectic"
)

// SymplecticManager exposes primitives/symplectic through the MVC application layer.
type SymplecticManager struct {
	app           *App
	integrations  atomic.Uint64
	lastDriftBits atomic.Uint64
}

func (a *App) configureSymplecticIntegration() error {
	mgr := &SymplecticManager{app: a}
	a.Symplectic = mgr

	if a.Router != nil {
		a.Router.Post("/api/symplectic/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req symplectic.IntegrateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := symplectic.Integrate(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.integrations.Add(1)
			mgr.lastDriftBits.Store(math.Float64bits(res.MaxEnergyDrift))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/symplectic/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":           "github.com/ericsonweah/rawgo/primitives/symplectic",
				"status":              "ready",
				"integrations":        mgr.integrations.Load(),
				"last_max_energy_err": math.Float64frombits(mgr.lastDriftBits.Load()),
			})
		}))
	}
	return nil
}
