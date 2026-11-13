package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/lbm"
)

// LBMManager exposes D2Q9 Lattice Boltzmann BGK fluid dynamics simulation endpoints in MVC.
type LBMManager struct {
	app        *App
	mu         sync.RWMutex
	runs       int
	lastMeanUx float64
}

func (a *App) configureLBMIntegration() error {
	a.LBM = NewLBMManager(a)
	a.LBM.MountLBM()
	return nil
}

// NewLBMManager creates a new LBMManager attached to the MVC application.
func NewLBMManager(app *App) *LBMManager {
	return &LBMManager{app: app}
}

// MountLBM registers the MVC routes for D2Q9 Lattice Boltzmann fluid dynamics.
func (m *LBMManager) MountLBM() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/lbm/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg lbm.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := lbm.SimulateD2Q9(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.runs++
		m.lastMeanUx = res.MeanUx
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/lbm/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":    "lbm",
			"status":       "ready",
			"runs":         m.runs,
			"last_mean_ux": m.lastMeanUx,
		})
	}))
}
