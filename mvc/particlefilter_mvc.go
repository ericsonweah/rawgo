package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/particlefilter"
)

// ParticleFilterManager exposes Sequential Monte Carlo (SMC) particle filtering endpoints in MVC.
type ParticleFilterManager struct {
	app          *App
	mu           sync.RWMutex
	runs         int
	lastMeanNeff float64
}

func (a *App) configureParticleFilterIntegration() error {
	a.ParticleFilter = NewParticleFilterManager(a)
	a.ParticleFilter.MountParticleFilter()
	return nil
}

// NewParticleFilterManager creates a new ParticleFilterManager attached to the MVC application.
func NewParticleFilterManager(app *App) *ParticleFilterManager {
	return &ParticleFilterManager{app: app}
}

// MountParticleFilter registers the MVC routes for SMC particle filtering.
func (m *ParticleFilterManager) MountParticleFilter() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/particlefilter/run", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg particlefilter.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := particlefilter.RunSMC(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.runs++
		m.lastMeanNeff = res.MeanEffectiveN
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/particlefilter/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":      "particlefilter",
			"status":         "ready",
			"runs":           m.runs,
			"last_mean_neff": m.lastMeanNeff,
		})
	}))
}
