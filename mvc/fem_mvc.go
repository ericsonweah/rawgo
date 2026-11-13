package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/fem"
)

// FEMManager exposes 2D Courant P1 Galerkin Finite Element elliptic PDE solving endpoints in MVC.
type FEMManager struct {
	app        *App
	mu         sync.RWMutex
	solves     int
	lastEnergy float64
}

func (a *App) configureFEMIntegration() error {
	a.FEM = NewFEMManager(a)
	a.FEM.MountFEM()
	return nil
}

// NewFEMManager creates a new FEMManager attached to the MVC application.
func NewFEMManager(app *App) *FEMManager {
	return &FEMManager{app: app}
}

// MountFEM registers the MVC routes for 2D P1 Finite Element PDE solving.
func (m *FEMManager) MountFEM() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/fem/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg fem.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sol, err := fem.SolveEllipticP12D(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.solves++
		m.lastEnergy = sol.EnergyNorm
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sol)
	}))

	m.app.Router.Get("/_rawgo/fem/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":   "fem",
			"status":      "ready",
			"solves":      m.solves,
			"last_energy": m.lastEnergy,
		})
	}))
}
