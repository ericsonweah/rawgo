package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/evt"
)

// EVTManager exposes Peaks-Over-Threshold Generalized Pareto (GPD), Hill tail-index, and
// Block-Maxima GEV extreme value analysis endpoints in MVC.
type EVTManager struct {
	app            *App
	mu             sync.RWMutex
	gpdFitsRun     int
	gevFitsRun     int
	lastES         float64
}

func (a *App) configureEVTIntegration() error {
	a.EVT = NewEVTManager(a)
	a.EVT.MountEVT()
	return nil
}

// NewEVTManager creates a new EVTManager attached to the MVC application.
func NewEVTManager(app *App) *EVTManager {
	return &EVTManager{app: app}
}

// MountEVT registers the MVC routes for Extreme Value Theory tail risk analysis.
func (m *EVTManager) MountEVT() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/evt/pot", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Samples         []float64 `json:"samples"`
			Threshold       float64   `json:"threshold"`
			ConfidenceLevel float64   `json:"confidence_level"`
			HillK           int       `json:"hill_k,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gpd, err := evt.FitPeaksOverThresholdGPD(req.Samples, req.Threshold, req.ConfidenceLevel)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var hill *evt.HillResult
		if req.HillK >= 2 {
			hill, _ = evt.EstimateHillTailIndex(req.Samples, req.HillK)
		}
		m.mu.Lock()
		m.gpdFitsRun++
		m.lastES = gpd.ExpectedShortfall
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"gpd":  gpd,
			"hill": hill,
		})
	}))

	m.app.Router.Post("/api/evt/gev", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BlockMaxima  []float64 `json:"block_maxima"`
			ReturnPeriod float64   `json:"return_period"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gev, err := evt.FitGEVBlockMaxima(req.BlockMaxima, req.ReturnPeriod)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.gevFitsRun++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(gev)
	}))

	m.app.Router.Get("/_rawgo/evt/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":    "evt",
			"status":       "ready",
			"gpd_fits_run": m.gpdFitsRun,
			"gev_fits_run": m.gevFitsRun,
			"last_es":      m.lastES,
		})
	}))
}
